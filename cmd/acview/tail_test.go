package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nbg/track"
)

const header = "lap_id,timestamp,track_distance,x,y,z,speed,throttle,brake,steering,gear,rpm,lat_g,long_g\n"

func row(t, dist, speed int) string {
	return fmtRow(t, dist, speed)
}

func fmtRow(t, dist, speed int) string {
	return itoa(0) + "," + itoa(t) + "," + itoa(dist) + ".0,0,0,0," + itoa(speed) + ".0,1.0,0.0,0.0,4,7000,0.5,0.1\n"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestTailerMissingFileIsNotAnError(t *testing.T) {
	tl := newTailer(filepath.Join(t.TempDir(), "nope.csv"), false)
	got, err := tl.poll()
	if err != nil || got != nil {
		t.Fatalf("poll on a missing file = %v, %v; want nil, nil", got, err)
	}
}

func TestTailerReadsIncrementally(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lap.csv")
	appendTo(t, path, header+row(0, 100, 50))

	tl := newTailer(path, false)
	got, err := tl.poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Distance != 100 || got[0].Speed != 50 {
		t.Fatalf("first poll = %+v", got)
	}

	// Nothing new.
	if got, _ := tl.poll(); len(got) != 0 {
		t.Fatalf("second poll returned %d rows, want 0", len(got))
	}

	appendTo(t, path, row(20, 200, 60)+row(40, 300, 70))
	got, err = tl.poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Distance != 300 {
		t.Fatalf("third poll = %+v", got)
	}
}

// The recorder flushes in batches, so a poll can land mid-row. A half-written
// row must be held back, not decoded into a garbage sample.
func TestTailerHoldsPartialLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lap.csv")
	appendTo(t, path, header)
	tl := newTailer(path, false)
	tl.poll()

	full := row(20, 200, 60)
	appendTo(t, path, full[:len(full)/2])
	if got, err := tl.poll(); err != nil || len(got) != 0 {
		t.Fatalf("partial row yielded %d samples (%v), want 0", len(got), err)
	}

	appendTo(t, path, full[len(full)/2:])
	got, err := tl.poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Distance != 200 || got[0].Speed != 60 {
		t.Fatalf("completed row = %+v, want distance 200 speed 60", got)
	}
}

// aclog truncates the file when a new recording starts. The tailer must notice
// and re-read the new header rather than carry on at a stale offset.
func TestTailerDetectsReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lap.csv")
	appendTo(t, path, header+row(0, 100, 50)+row(20, 200, 60))
	tl := newTailer(path, false)
	if got, _ := tl.poll(); len(got) != 2 {
		t.Fatalf("setup poll returned %d rows", len(got))
	}

	if err := os.WriteFile(path, []byte(header+row(0, 5, 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tl.poll()
	if err != nil {
		t.Fatal(err)
	}
	if !tl.Restarted {
		t.Error("Restarted = false after the file was replaced")
	}
	if len(got) != 0 {
		t.Errorf("replacement poll returned %d rows, want 0 (it reopens next poll)", len(got))
	}

	got, err = tl.poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Distance != 5 {
		t.Fatalf("after replacement = %+v, want the new file's single row", got)
	}
}

// Following the tail must skip history, but only on the first attach: after a
// restart the new recording should be read from its first row.
func TestTailerFromEndSkipsHistoryOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lap.csv")
	appendTo(t, path, header+row(0, 100, 50)+row(20, 200, 60))

	tl := newTailer(path, true)
	if got, _ := tl.poll(); len(got) != 0 {
		t.Fatalf("attaching at the tail returned %d historic rows, want 0", len(got))
	}
	appendTo(t, path, row(40, 300, 70))
	got, _ := tl.poll()
	if len(got) != 1 || got[0].Distance != 300 {
		t.Fatalf("new row after attach = %+v", got)
	}
}

func sections() []track.Section {
	return []track.Section{
		{ID: 1, Name: "First", Start: 0, End: 1000, Anchored: true},
		{ID: 2, Name: "Second", Start: 1000, End: 2000},
		{ID: 3, Name: "Third", Start: 2000, End: 3000},
	}
}

// drive feeds a straight run from `from` to `to` metres at a steady 10 ms per
// metre and returns everything the state emitted.
func drive(st *state, lapID, t0, from, to int) []event {
	var out []event
	for d := from; d <= to; d += 10 {
		out = append(out, st.add(track.Sample{
			LapID: lapID, Timestamp: t0 + d*10, Distance: float64(d),
			Speed: 100, Throttle: 1, LatG: 1.2,
		})...)
	}
	return out
}

func kinds(evs []event, k eventKind) []event {
	var out []event
	for _, e := range evs {
		if e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}

func TestStateEmitsOneEventPerCompletedSection(t *testing.T) {
	st := newState(sections())
	evs := drive(st, 0, 0, 0, 2500)

	if got := len(kinds(evs, evLapStart)); got != 1 {
		t.Errorf("%d lap starts, want 1", got)
	}
	done := kinds(evs, evSection)
	if len(done) != 2 {
		t.Fatalf("%d sections completed, want 2 (Third was only half driven)", len(done))
	}
	if done[0].Section.Section.Name != "First" || done[1].Section.Section.Name != "Second" {
		t.Errorf("out of order: %s then %s",
			done[0].Section.Section.Name, done[1].Section.Section.Name)
	}
	if d := done[0].Section.Duration; d != 10*time.Second {
		t.Errorf("First took %v, want 10s", d)
	}
	// Stats travel with the event, so the line has everything it needs.
	if s := done[0].Section; s.MaxSpeed != 100 || s.AvgSpeed != 360 || s.FullGas != 1 {
		t.Errorf("stats = max %v avg %v gas %v", s.MaxSpeed, s.AvgSpeed, s.FullGas)
	}
}

// A section must be announced exactly once, however many samples follow it.
func TestStateNeverRepeatsASection(t *testing.T) {
	st := newState(sections())
	evs := drive(st, 0, 0, 0, 2999)
	seen := map[int]int{}
	for _, e := range kinds(evs, evSection) {
		seen[e.Section.Section.ID]++
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("section %d announced %d times, want 1", id, n)
		}
	}
}

func TestStateClosesLapOnWrapAndClockReset(t *testing.T) {
	st := newState(sections())
	drive(st, 0, 0, 0, 2500)

	// Wrapping back past the line ends the lap even with lap_id unchanged.
	evs := st.add(track.Sample{LapID: 0, Timestamp: 30000, Distance: 5})
	if len(kinds(evs, evLapEnd)) != 1 || len(kinds(evs, evLapStart)) != 1 {
		t.Fatalf("wrap produced %v", evs)
	}
	end := kinds(evs, evLapEnd)[0]
	if end.Sections != 2 || end.Total != 20*time.Second {
		t.Errorf("lap summary = %d sections %v, want 2 and 20s", end.Sections, end.Total)
	}

	// So does the clock going backwards, which is what AC does at its own
	// timing line.
	drive(st, 0, 40000, 10, 1500)
	evs = st.add(track.Sample{LapID: 1, Timestamp: 0, Distance: 1600})
	if len(kinds(evs, evLapEnd)) != 1 {
		t.Errorf("clock reset did not close the lap: %v", evs)
	}
}

// Crossing a section's end is the same event as entering the next one, so
// completed sections flush immediately. What finish is actually for is closing
// the final lap, which no later sample will ever do.
func TestStateFinishClosesTheFinalLap(t *testing.T) {
	st := newState(sections())
	evs := drive(st, 0, 0, 0, 1500)
	if got := len(kinds(evs, evSection)); got != 1 {
		t.Fatalf("%d sections during the drive, want 1", got)
	}
	if got := len(kinds(evs, evLapEnd)); got != 0 {
		t.Fatalf("%d lap ends before finish, want 0", got)
	}

	fin := st.finish()
	ends := kinds(fin, evLapEnd)
	if len(ends) != 1 {
		t.Fatalf("finish produced %d lap ends, want 1", len(ends))
	}
	if ends[0].Sections != 1 || ends[0].Total != 10*time.Second {
		t.Errorf("summary = %d sections %v, want 1 and 10s", ends[0].Sections, ends[0].Total)
	}
	if got := len(st.finish()); got != 1 {
		t.Errorf("second finish re-emitted %d events; sections must not repeat", got)
	}
}

func TestFormatProducesOneLinePerEvent(t *testing.T) {
	st := newState(sections())
	evs := drive(st, 0, 0, 0, 2500)
	for _, e := range evs {
		for _, th := range []theme{unicodeTheme, asciiTheme} {
			line := format(th, e)
			if line == "" {
				t.Errorf("event %d produced no line", e.Kind)
			}
			if strings.Count(line, "\n") > 2 {
				t.Errorf("event %d produced %d newlines: %q", e.Kind, strings.Count(line, "\n"), line)
			}
		}
	}
	// Interpolated boundaries are marked so a suspect time is visible as such.
	done := kinds(evs, evSection)
	if !strings.Contains(format(asciiTheme, done[1]), "~Second") {
		t.Errorf("unanchored section not marked: %q", format(asciiTheme, done[1]))
	}
	if strings.Contains(format(asciiTheme, done[0]), "~First") {
		t.Errorf("anchored section wrongly marked: %q", format(asciiTheme, done[0]))
	}
}
