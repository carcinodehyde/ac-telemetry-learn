// Command aclog records Assetto Corsa telemetry to CSV while you drive.
//
// Run it on the same Windows session as the game:
//
//	aclog -verify              check the struct offsets against a live session
//	aclog -out nords.csv       record until Ctrl+C
package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync/atomic"
	"time"

	"nbg/acsm"
)

// sampleBuffer is how many samples may queue up for the writer, about 80
// seconds at 50 Hz. Sized to ride out a filesystem stall rather than to bound
// memory: a Sample is well under 100 bytes.
const sampleBuffer = 4096

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "aclog:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		out         = flag.String("out", "telemetry.csv", "CSV file to write")
		hz          = flag.Int("hz", 50, "samples per second")
		includePit  = flag.Bool("pit", false, "also record while in the pits")
		verify      = flag.Bool("verify", false, "print one live sample with a sanity check, then exit")
		trackLength = flag.Float64("track-length", 0, "override track length in metres (default: read from the sim)")
		flushEvery  = flag.Duration("flush", time.Second, "how often to flush the CSV; lower it when acview is following the file")
	)
	flag.Parse()

	if *hz < 1 || *hz > 1000 {
		return fmt.Errorf("-hz must be between 1 and 1000, got %d", *hz)
	}

	reader, err := acsm.Open()
	if err != nil {
		return err
	}
	defer reader.Close()

	static := reader.Static()
	fmt.Printf("connected to Assetto Corsa (shared memory %s)\n", static.SharedMemVersion())
	fmt.Printf("  driver %s\n  car    %s\n  track  %s (%s)\n  length %.1f m\n",
		static.DriverName(), static.CarModelName(), static.TrackName(),
		static.LayoutName(), static.TrackSPlineLength)

	length := float32(*trackLength)
	if length == 0 {
		length = static.TrackSPlineLength
	}

	if *verify {
		return runVerify(reader, &static, length)
	}
	if problems := acsm.Problems(&acsm.Physics{}, &acsm.Graphics{}, &static); len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "warning: static page looks wrong, run -verify:")
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "  -", p)
		}
	}

	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if err := w.Write(acsm.Columns); err != nil {
		f.Close()
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fmt.Printf("\nrecording to %s at %d Hz — Ctrl+C to stop\n", *out, *hz)
	sink := newSink(w, sampleBuffer, *flushEvery)
	laps := record(ctx, reader, sink, length, *hz, *includePit)

	// Drain and flush before reporting: a half-written file that claims
	// success is worse than a clear error.
	err = sink.close()
	if cerr := f.Close(); cerr != nil && err == nil {
		err = cerr
	}

	fmt.Printf("\nwrote %d rows across %d lap(s) to %s\n", sink.rows.Load(), laps, *out)
	if dropped := sink.dropped.Load(); dropped > 0 {
		fmt.Fprintf(os.Stderr, "warning: dropped %d samples — the writer could not keep up, "+
			"so the series has gaps. Write to a local disk rather than a network or WSL path.\n", dropped)
	}
	return err
}

// A sink writes samples to CSV on its own goroutine.
//
// Sampling and disk I/O are separated because they fail differently: a stalled
// filesystem (a \\wsl.localhost path, a network drive, a busy disk) can block a
// write for hundreds of milliseconds, and time.Ticker discards ticks that
// nobody is waiting on. Writing inline would turn a disk hiccup into silent
// holes in the time series. Here a stall only consumes queue depth, and if the
// queue does fill, send drops the sample and counts it rather than blocking the
// sampler.
type sink struct {
	ch   chan acsm.Sample
	done chan error
	dead chan struct{} // closed once the writer has failed

	rows    atomic.Int64
	dropped atomic.Int64
}

func newSink(w *csv.Writer, buffer int, flushEvery time.Duration) *sink {
	if flushEvery <= 0 {
		flushEvery = time.Second
	}
	s := &sink{
		ch:   make(chan acsm.Sample, buffer),
		done: make(chan error, 1),
		dead: make(chan struct{}),
	}
	go s.loop(w, flushEvery)
	return s
}

func (s *sink) loop(w *csv.Writer, flushEvery time.Duration) {
	// Flush on a timer so a crash or alt-F4 costs at most one interval of data,
	// and so a follower like acview sees rows promptly.
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()

	var err error
	fail := func(e error) {
		if err == nil && e != nil {
			err = e
			close(s.dead)
		}
	}

	for {
		select {
		case sample, ok := <-s.ch:
			if !ok {
				w.Flush()
				fail(w.Error())
				s.done <- err
				return
			}
			if err != nil {
				continue // keep draining so close cannot deadlock
			}
			if werr := w.Write(sample.Record()); werr != nil {
				fail(werr)
				continue
			}
			s.rows.Add(1)
		case <-flush.C:
			if err == nil {
				w.Flush()
				fail(w.Error())
			}
		}
	}
}

// send queues a sample, or counts a drop if the writer has fallen behind. It
// never blocks.
func (s *sink) send(sample acsm.Sample) {
	select {
	case s.ch <- sample:
	default:
		s.dropped.Add(1)
	}
}

// close stops the writer, waits for the queue to drain, and reports the first
// write error.
func (s *sink) close() error {
	close(s.ch)
	return <-s.done
}

// record polls until the context is cancelled or the writer dies. Samples are
// skipped unless the session is live, so pausing or dropping to the menus
// leaves a gap rather than a run of frozen rows.
func record(ctx context.Context, reader *acsm.Reader, out *sink, length float32, hz int, includePit bool) (laps int) {
	ticker := time.NewTicker(time.Second / time.Duration(hz))
	defer ticker.Stop()

	lastLap := int32(-1)
	for {
		select {
		case <-ctx.Done():
			return laps
		case <-out.dead:
			return laps // close() surfaces the actual error
		case <-ticker.C:
			p, g, err := reader.Read()
			if err != nil {
				fmt.Fprintln(os.Stderr, "read:", err)
				return laps
			}
			if g.Status != acsm.StatusLive {
				continue
			}
			if g.IsInPit != 0 && !includePit {
				continue
			}
			if g.CompletedLaps != lastLap {
				if lastLap >= 0 {
					laps++
				}
				lastLap = g.CompletedLaps
				fmt.Printf("  lap %d\n", g.CompletedLaps)
			}
			out.send(acsm.NewSample(&p, &g, length))
		}
	}
}

// runVerify samples briefly and reports whether the values look like real
// telemetry. A wrong struct offset produces numbers, not errors, so this is the
// check that catches it.
func runVerify(reader *acsm.Reader, static *acsm.Static, length float32) error {
	fmt.Println("\nsampling for 2s — drive, or at least sit in the car with the engine on")

	var worst []string
	var last acsm.Sample
	var live int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p, g, err := reader.Read()
		if err != nil {
			return err
		}
		if g.Status == acsm.StatusLive {
			live++
			last = acsm.NewSample(&p, &g, length)
			if problems := acsm.Problems(&p, &g, static); len(problems) > len(worst) {
				worst = problems
			}
		}
		time.Sleep(20 * time.Millisecond)
	}

	if live == 0 {
		return fmt.Errorf("no live samples: the session status was never AC_LIVE (in a session and unpaused?)")
	}

	fmt.Printf("\n%d live samples. Most recent:\n", live)
	for i, col := range acsm.Columns {
		fmt.Printf("  %-15s %s\n", col, last.Record()[i])
	}

	if len(worst) == 0 {
		fmt.Println("\nall values within physical range — offsets look right")
		return nil
	}
	fmt.Println("\nsuspect values — a struct offset is probably wrong for your AC version:")
	for _, p := range worst {
		fmt.Println("  -", p)
	}
	return fmt.Errorf("verification failed")
}
