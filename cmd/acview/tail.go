package main

import (
	"bytes"
	"io"
	"os"
	"strings"

	"nbg/track"
)

// A tailer follows an aclog CSV as it is written.
//
// It has to cope with three things the file does while being followed: it may
// not exist yet (the viewer started first), it is flushed in whole-second
// batches so the tail can stop mid-line, and aclog truncates it on a new
// recording. Only complete newline-terminated lines are decoded; a partial
// line is held until the rest arrives.
type tailer struct {
	path    string
	fromEnd bool

	f       *os.File
	off     int64
	partial []byte
	dec     *track.RowDecoder

	// Restarted reports that the file was replaced since the last poll, so the
	// caller can discard the lap it had accumulated.
	Restarted bool
}

func newTailer(path string, fromEnd bool) *tailer {
	return &tailer{path: path, fromEnd: fromEnd}
}

// poll returns whatever complete rows have appeared since the last call. A
// missing file is not an error: it means the recorder has not started.
func (t *tailer) poll() ([]track.Sample, error) {
	t.Restarted = false

	if t.f == nil {
		f, err := os.Open(t.path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, err
		}
		t.f, t.off, t.partial, t.dec = f, 0, nil, nil
		if t.fromEnd {
			// Only skip history on the first attach. After a restart we want
			// the new recording from its first row.
			t.fromEnd = false
			// The header has to be read before skipping ahead, or the first
			// row to arrive would be parsed as the header and lost. If it
			// cannot be read yet, stay at offset 0 and pick it up normally.
			if dec, err := readHeader(f); err == nil {
				if size, err := f.Seek(0, io.SeekEnd); err == nil {
					t.dec, t.off = dec, size
				}
			}
		}
	}

	fi, err := t.f.Stat()
	if err != nil {
		t.reset()
		return nil, nil
	}
	if fi.Size() < t.off {
		// Shorter than where we were reading: aclog recreated it.
		t.reset()
		t.Restarted = true
		return nil, nil
	}
	if fi.Size() == t.off {
		return nil, nil
	}

	chunk := make([]byte, fi.Size()-t.off)
	n, err := t.f.ReadAt(chunk, t.off)
	if n == 0 {
		if err != nil && err != io.EOF {
			return nil, err
		}
		return nil, nil
	}
	t.off += int64(n)
	t.partial = append(t.partial, chunk[:n]...)

	// Everything up to the last newline is complete; the remainder is a row
	// still being written.
	cut := bytes.LastIndexByte(t.partial, '\n')
	if cut < 0 {
		return nil, nil
	}
	complete := string(t.partial[:cut])
	t.partial = append([]byte(nil), t.partial[cut+1:]...)

	var out []track.Sample
	for _, line := range strings.Split(complete, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		// aclog writes plain numeric fields and a fixed header, so no field
		// ever contains a comma or a quote.
		fields := strings.Split(line, ",")
		if t.dec == nil {
			dec, err := track.NewRowDecoder(fields)
			if err != nil {
				return nil, err
			}
			t.dec = dec
			continue
		}
		out = append(out, t.dec.Decode(fields))
	}
	return out, nil
}

// readHeader decodes the CSV header from the start of f without disturbing
// the caller's idea of the read offset.
func readHeader(f *os.File) (*track.RowDecoder, error) {
	buf := make([]byte, 4096)
	n, err := f.ReadAt(buf, 0)
	if n == 0 {
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
	line := buf[:n]
	cut := bytes.IndexByte(line, '\n')
	if cut < 0 {
		return nil, io.ErrUnexpectedEOF // header not fully written yet
	}
	fields := strings.Split(strings.TrimRight(string(line[:cut]), "\r"), ",")
	return track.NewRowDecoder(fields)
}

func (t *tailer) reset() {
	if t.f != nil {
		t.f.Close()
	}
	t.f, t.off, t.partial, t.dec = nil, 0, nil, nil
}

func (t *tailer) close() { t.reset() }
