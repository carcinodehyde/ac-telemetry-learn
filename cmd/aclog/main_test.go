package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nbg/acsm"
)

func TestSinkWritesEverySample(t *testing.T) {
	const n = 100

	var buf bytes.Buffer
	// Queue deeper than the batch, so "no drops" is a property of the code
	// rather than of how the goroutine happened to be scheduled.
	s := newSink(csv.NewWriter(&buf), n*2, time.Second)

	for i := 0; i < n; i++ {
		s.send(acsm.Sample{LapID: int32(i), Speed: float32(i)})
	}
	if err := s.close(); err != nil {
		t.Fatal(err)
	}

	if got := s.rows.Load(); got != n {
		t.Errorf("rows = %d, want %d", got, n)
	}
	if got := s.dropped.Load(); got != 0 {
		t.Errorf("dropped = %d, want 0", got)
	}

	// close must flush: the rows have to be in the buffer, not stuck in bufio.
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("wrote %d lines, want %d", len(lines), n)
	}
	if !strings.HasPrefix(lines[0], "0,") || !strings.HasPrefix(lines[n-1], "99,") {
		t.Errorf("rows out of order: first %q last %q", lines[0], lines[n-1])
	}
}

// send must never block, even with nothing draining the queue — that is the
// whole reason the writer is on its own goroutine.
func TestSendDropsInsteadOfBlocking(t *testing.T) {
	s := &sink{
		ch:   make(chan acsm.Sample, 2),
		done: make(chan error, 1),
		dead: make(chan struct{}),
	}
	for i := 0; i < 5; i++ {
		s.send(acsm.Sample{LapID: int32(i)}) // no consumer running
	}
	if got := s.dropped.Load(); got != 3 {
		t.Errorf("dropped = %d, want 3 (queue holds 2 of 5)", got)
	}
	if got := len(s.ch); got != 2 {
		t.Errorf("queued = %d, want 2", got)
	}
}

func TestSinkReportsWriteError(t *testing.T) {
	fw := &failingWriter{err: errors.New("disk full")}
	s := newSink(csv.NewWriter(fw), 16, time.Second)

	for i := 0; i < 10; i++ {
		s.send(acsm.Sample{LapID: int32(i)})
	}
	err := s.close()
	if !errors.Is(err, fw.err) {
		t.Fatalf("close() = %v, want %v", err, fw.err)
	}
	select {
	case <-s.dead:
	default:
		t.Error("dead channel not closed after a write failure")
	}
}

// A failed writer must still drain the queue, or close deadlocks.
func TestSinkDrainsAfterFailure(t *testing.T) {
	s := newSink(csv.NewWriter(&failingWriter{err: errors.New("nope")}), 4, time.Second)
	for i := 0; i < 64; i++ {
		s.send(acsm.Sample{LapID: int32(i)})
	}
	if err := s.close(); err == nil {
		t.Error("close() = nil, want the write error")
	}
}

type failingWriter struct {
	err   error
	calls atomic.Int64
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.calls.Add(1)
	return 0, f.err
}

// The tests above drive the sink from the test goroutine, which leaves the one
// genuinely concurrent handshake in the program unexercised: the writer closing
// dead while the sampler is selecting on it. These mirror the real topology so
// that -race has something to look at.
//
// They also pin the ordering the real code depends on — record returns before
// close is called. Reversing it would send on a closed channel.

func TestSinkCleanShutdownUnderLoad(t *testing.T) {
	var buf bytes.Buffer
	s := newSink(csv.NewWriter(&buf), 8, 10*time.Millisecond)
	sent := driveUntilStopped(t, s, 50*time.Millisecond)

	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	if rows, dropped := s.rows.Load(), s.dropped.Load(); rows+dropped != sent {
		t.Errorf("%d sent but %d written + %d dropped", sent, rows, dropped)
	}
}

func TestSinkFailureUnderLoad(t *testing.T) {
	fw := &failingWriter{err: errors.New("disk full")}
	s := newSink(csv.NewWriter(fw), 8, 10*time.Millisecond)

	// The sampler should notice dead and stop on its own, well inside the
	// timeout, once bufio spills into the failing writer.
	driveUntilStopped(t, s, time.Second)

	if err := s.close(); !errors.Is(err, fw.err) {
		t.Fatalf("close() = %v, want %v", err, fw.err)
	}
}

// maxDriveSends bounds the sampler so a spin loop cannot allocate its way
// through the machine while still generating plenty of contention.
const maxDriveSends = 20000

// driveUntilStopped runs a sampler goroutine against s until the sink dies, the
// send budget is spent, or the timeout elapses, and returns once every
// goroutine it started has exited.
func driveUntilStopped(t *testing.T, s *sink, timeout time.Duration) int64 {
	t.Helper()

	var sent atomic.Int64
	var wg sync.WaitGroup

	// A closed channel, not time.After: every goroutine has to observe the
	// stop, and a timer channel delivers its value to exactly one receiver.
	stop := make(chan struct{})
	timer := time.AfterFunc(timeout, func() { close(stop) })
	defer timer.Stop()

	sampled := make(chan struct{})

	wg.Add(1)
	go func() { // the sampler
		defer wg.Done()
		defer close(sampled)
		for sent.Load() < maxDriveSends {
			select {
			case <-s.dead:
				return
			case <-stop:
				return
			default:
				s.send(acsm.Sample{LapID: 1, Speed: 100})
				sent.Add(1)
			}
		}
	}()

	wg.Add(1)
	go func() { // a reader of the counters, as run() is about to be
		defer wg.Done()
		for {
			select {
			case <-sampled:
				return
			default:
				_, _ = s.rows.Load(), s.dropped.Load()
			}
		}
	}()

	// close must not run until every sender is done, or it sends on a closed
	// channel.
	wg.Wait()
	return sent.Load()
}
