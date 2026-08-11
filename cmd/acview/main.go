// Command acview follows an aclog CSV while it is being written and prints one
// line per track section as the car completes it.
//
//	acview data/lap.csv                 follow a recording in progress
//	acview -from-start data/lap.csv     print the whole file, then keep following
//	acview -ascii data/lap.csv          no colour, no box characters
//
// aclog flushes once a second, so lines appear up to that long after the car
// leaves a section. Run aclog with a smaller -flush for a tighter loop.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"nbg/track"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "acview:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		sectionFile = flag.String("sections", "data/nordschleife_touristenfahrten.csv", "section table")
		poll        = flag.Duration("poll", 100*time.Millisecond, "how often to check the file for new rows")
		ascii       = flag.Bool("ascii", false, "plain ASCII with no colour")
		fromStart   = flag.Bool("from-start", false, "print the whole file from the beginning, then keep following")
		once        = flag.Bool("once", false, "with -from-start, exit at the end of the file instead of following")
	)
	flag.Parse()
	if flag.NArg() != 1 {
		return fmt.Errorf("usage: acview [flags] telemetry.csv")
	}
	if *poll < 10*time.Millisecond {
		return fmt.Errorf("-poll must be at least 10ms")
	}

	sections, err := track.LoadSections(*sectionFile)
	if err != nil {
		return err
	}

	t := unicodeTheme
	if *ascii {
		t = asciiTheme
	}

	path := flag.Arg(0)
	st := newState(sections)
	tail := newTailer(path, !*fromStart)
	defer tail.close()

	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	enableANSI()
	fmt.Fprintln(out, t.banner(path, !*fromStart))
	out.Flush()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ticker := time.NewTicker(*poll)
	defer ticker.Stop()

	// With -once we stop after the file stops growing, which needs one empty
	// poll to confirm rather than the first one that happens to return nothing.
	sawData := false

	for {
		select {
		case <-ctx.Done():
			emit(out, t, st.finish())
			out.Flush()
			return nil
		case <-ticker.C:
			samples, err := tail.poll()
			if err != nil {
				return err
			}
			if tail.Restarted {
				emit(out, t, st.finish())
				st.reset()
				fmt.Fprintln(out, t.c(aGrey, "-- recording restarted --"))
			}
			for _, s := range samples {
				emit(out, t, st.add(s))
			}
			out.Flush()

			if *once && *fromStart {
				if len(samples) > 0 {
					sawData = true
				} else if sawData {
					emit(out, t, st.finish())
					out.Flush()
					return nil
				}
			}
		}
	}
}

func emit(out *bufio.Writer, t theme, events []event) {
	for _, e := range events {
		if line := format(t, e); line != "" {
			fmt.Fprintln(out, line)
		}
	}
}
