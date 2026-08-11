// Package track turns an aclog telemetry CSV into per-section times.
//
// A section table maps distance ranges along the lap to names, so a run of
// samples becomes the sector breakdown you would see on a timing screen.
// Distances are metres in the same frame as aclog's track_distance column:
// zero at the start/finish line, wrapping at the track's spline length.
package track

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"time"
)

// A Section is one named stretch of track, half-open as [Start, End).
type Section struct {
	ID    int
	Name  string
	Start float64 // metres
	End   float64 // metres

	// Anchored records whether the boundary was measured against a landmark in
	// real telemetry or interpolated between anchors. Interpolated boundaries
	// are the ones to suspect when a section time looks wrong.
	Anchored bool
}

// Length is the section's extent in metres.
func (s Section) Length() float64 { return s.End - s.Start }

// LoadSections reads a section table. Lines beginning with '#' are comments,
// and the first record must be the header.
func LoadSections(path string) ([]Section, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.Comment = '#'

	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("%s: no sections", path)
	}

	// Columns are located by name so the table can carry extra ones.
	col := map[string]int{}
	for i, name := range records[0] {
		col[name] = i
	}
	for _, need := range []string{"id", "name", "start_distance", "end_distance"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("%s: missing the %s column", path, need)
		}
	}
	field := func(rec []string, name string) string {
		i, ok := col[name]
		if !ok || i >= len(rec) {
			return ""
		}
		return rec[i]
	}

	var out []Section
	for i, rec := range records[1:] { // skip header
		line := i + 2
		id, err := strconv.Atoi(field(rec, "id"))
		if err != nil {
			return nil, fmt.Errorf("%s line %d: bad id %q", path, line, field(rec, "id"))
		}
		start, err := strconv.ParseFloat(field(rec, "start_distance"), 64)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: bad start_distance %q", path, line, field(rec, "start_distance"))
		}
		end, err := strconv.ParseFloat(field(rec, "end_distance"), 64)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: bad end_distance %q", path, line, field(rec, "end_distance"))
		}
		if end <= start {
			return nil, fmt.Errorf("%s line %d: %s ends at %.0f before it starts at %.0f",
				path, line, field(rec, "name"), end, start)
		}
		out = append(out, Section{
			ID:       id,
			Name:     field(rec, "name"),
			Start:    start,
			End:      end,
			Anchored: field(rec, "anchored") == "yes",
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	for i := 1; i < len(out); i++ {
		if out[i].Start < out[i-1].End {
			return nil, fmt.Errorf("%s: %s [%.0f,%.0f) overlaps %s [%.0f,%.0f)",
				path, out[i-1].Name, out[i-1].Start, out[i-1].End,
				out[i].Name, out[i].Start, out[i].End)
		}
	}
	return out, nil
}

// Shift moves every boundary by delta metres. Use it to correct a table whose
// origin is offset from the sim's, without editing the file.
func Shift(sections []Section, delta float64) []Section {
	out := make([]Section, len(sections))
	for i, s := range sections {
		s.Start += delta
		s.End += delta
		out[i] = s
	}
	return out
}

// A Sample is one row of an aclog CSV.
type Sample struct {
	LapID     int
	Timestamp int     // ms, monotonic within a lap
	Distance  float64 // metres around the lap
	Speed     float64 // km/h
	Throttle  float64 // 0..1
	Brake     float64 // 0..1
	Steering  float64
	Gear      int // -1 reverse, 0 neutral, 1..n forward
	RPM       int
	LatG      float64
	LongG     float64
}

// LoadTelemetry reads an aclog CSV. Columns are located by header name, so
// extra columns and reordering are tolerated.
func LoadTelemetry(path string) ([]Sample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadTelemetry(f)
}

// A RowDecoder turns aclog CSV records into Samples. It exists so that a
// process following the file as it is written decodes rows exactly the way a
// batch read of the finished file would.
type RowDecoder struct {
	col map[string]int
}

// NewRowDecoder prepares a decoder for a CSV header.
func NewRowDecoder(header []string) (*RowDecoder, error) {
	col := make(map[string]int, len(header))
	for i, name := range header {
		col[name] = i
	}
	for _, need := range []string{"lap_id", "timestamp", "track_distance"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("telemetry is missing the %s column", need)
		}
	}
	return &RowDecoder{col: col}, nil
}

// Decode reads one record. Missing or unparseable fields become zero, so a
// truncated final row degrades instead of failing the whole read.
func (d *RowDecoder) Decode(rec []string) Sample {
	num := func(name string) float64 {
		i, ok := d.col[name]
		if !ok || i >= len(rec) {
			return 0
		}
		v, _ := strconv.ParseFloat(rec[i], 64)
		return v
	}
	return Sample{
		LapID:     int(num("lap_id")),
		Timestamp: int(num("timestamp")),
		Distance:  num("track_distance"),
		Speed:     num("speed"),
		Throttle:  num("throttle"),
		Brake:     num("brake"),
		Steering:  num("steering"),
		Gear:      int(num("gear")),
		RPM:       int(num("rpm")),
		LatG:      num("lat_g"),
		LongG:     num("long_g"),
	}
}

// ReadTelemetry decodes an aclog CSV from r.
func ReadTelemetry(r io.Reader) ([]Sample, error) {
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("reading header: %w", err)
	}
	dec, err := NewRowDecoder(header)
	if err != nil {
		return nil, err
	}

	var out []Sample
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		out = append(out, dec.Decode(rec))
	}
	return out, nil
}

// SplitLaps divides samples into laps. A lap ends when lap_id changes or when
// distance jumps backwards past the start/finish line — the latter matters
// because AC does not always increment the lap counter on a tourist layout, so
// lap_id alone would merge two laps into one.
func SplitLaps(samples []Sample) [][]Sample {
	if len(samples) == 0 {
		return nil
	}
	var laps [][]Sample
	start := 0
	for i := 1; i < len(samples); i++ {
		wrapped := samples[i].Distance < samples[i-1].Distance-1000
		if wrapped || samples[i].LapID != samples[i-1].LapID {
			laps = append(laps, samples[start:i])
			start = i
		}
	}
	return append(laps, samples[start:])
}

// A SectionTime is one row of the breakdown.
type SectionTime struct {
	Section  Section
	Duration time.Duration
	Driven   bool // false when the lap does not span the whole section

	MinSpeed float64 // km/h
	MaxSpeed float64 // km/h
	AvgSpeed float64 // km/h, from section length over duration
	MaxLatG  float64 // peak absolute lateral load
	FullGas  float64 // fraction of the section spent above 99% throttle
}

// maxPlausibleSpeedKmh is the average speed above which a section time is
// treated as evidence of a broken clock rather than of a fast lap. No road or
// GT car in AC averages anywhere near it; the fastest instantaneous speed in
// the sample capture is 253 km/h.
const maxPlausibleSpeedKmh = 400

// Times computes the time spent in each section.
//
// Boundary crossings are interpolated between the two samples that straddle
// them rather than snapped to the nearest sample. At 50 Hz and 200 km/h,
// samples are about a metre apart, so snapping would add its own error to
// every boundary — small per section, but it accumulates across a table of
// thirty.
func Times(lap []Sample, sections []Section) []SectionTime {
	out := make([]SectionTime, 0, len(sections))
	for _, s := range sections {
		st := SectionTime{Section: s}
		enter, okIn := timeAt(lap, s.Start)
		exit, okOut := timeAt(lap, s.End)
		// Strictly greater, not >=: a car covering real distance always takes
		// real time, so a zero span means the lap clock was not running. AC
		// leaves iCurrentTime at 0 after a tourist lap ends, and reporting
		// those samples as "0:00.000" would state a wrong time as fact.
		if okIn && okOut && exit > enter {
			st.Driven = true
			st.Duration = time.Duration((exit - enter) * float64(time.Millisecond))
			addStats(&st, lap)

			// A clock that stalls part-way through a section yields a duration
			// far too short for the distance covered. AC does this: it leaves
			// iCurrentTime at 0 until a lap is properly underway, so a car
			// leaving the pits crosses real sections against a frozen clock.
			// The fully-frozen case is caught by exit > enter above; this
			// catches the partial one, which otherwise reports a plausible
			// looking time at an impossible average speed.
			if st.AvgSpeed > maxPlausibleSpeedKmh {
				st = SectionTime{Section: s}
			}
		}
		out = append(out, st)
	}
	return out
}

// addStats summarises the samples inside a driven section. Average speed comes
// from length over duration rather than from averaging the samples, because
// the samples are evenly spaced in time only if nothing was dropped.
func addStats(st *SectionTime, lap []Sample) {
	var n, gas int
	first := true
	for _, s := range lap {
		if s.Distance < st.Section.Start || s.Distance >= st.Section.End {
			continue
		}
		n++
		if first || s.Speed < st.MinSpeed {
			st.MinSpeed = s.Speed
		}
		if first || s.Speed > st.MaxSpeed {
			st.MaxSpeed = s.Speed
		}
		if g := abs(s.LatG); g > st.MaxLatG {
			st.MaxLatG = g
		}
		if s.Throttle > 0.99 {
			gas++
		}
		first = false
	}
	if n > 0 {
		st.FullGas = float64(gas) / float64(n)
	}
	if secs := st.Duration.Seconds(); secs > 0 {
		st.AvgSpeed = st.Section.Length() / secs * 3.6
	}
}

// timeAt interpolates the timestamp at which the lap crosses distance d.
func timeAt(lap []Sample, d float64) (float64, bool) {
	for i := 1; i < len(lap); i++ {
		prev, cur := lap[i-1], lap[i]
		if prev.Distance <= d && d <= cur.Distance {
			span := cur.Distance - prev.Distance
			if span <= 0 {
				return float64(prev.Timestamp), true
			}
			f := (d - prev.Distance) / span
			return float64(prev.Timestamp) + f*float64(cur.Timestamp-prev.Timestamp), true
		}
	}
	return 0, false
}

// FormatDuration renders a section time as m:ss.mmm.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		return "-"
	}
	ms := d.Milliseconds()
	return fmt.Sprintf("%d:%02d.%03d", ms/60000, (ms/1000)%60, ms%1000)
}

// A Corner is a detected speed minimum, used to calibrate a section table
// against a real lap.
type Corner struct {
	Distance float64
	MinSpeed float64
	PeakLatG float64
}

// FindCorners locates braking zones: local speed minima that both stand out
// from the surrounding speed and carry real lateral load.
//
// The lateral-load condition is what separates a corner from traffic. Lifting
// for a slower car produces a speed minimum indistinguishable from a corner on
// the speed trace alone, but it does not load the car sideways.
func FindCorners(lap []Sample, minProminence, minLatG float64) []Corner {
	const window = 25
	var out []Corner
	for i := window; i < len(lap)-window; i++ {
		if lap[i].Speed > lap[i+1].Speed {
			continue
		}
		local := true
		for j := i - window; j <= i+window; j++ {
			if lap[j].Speed < lap[i].Speed {
				local = false
				break
			}
		}
		if !local {
			continue
		}

		before, after := lap[i].Speed, lap[i].Speed
		peak := 0.0
		for j := max(0, i-150); j < min(len(lap), i+150); j++ {
			if j < i && lap[j].Speed > before {
				before = lap[j].Speed
			}
			if j > i && lap[j].Speed > after {
				after = lap[j].Speed
			}
			if g := abs(lap[j].LatG); j > i-40 && j < i+40 && g > peak {
				peak = g
			}
		}
		if min(before, after)-lap[i].Speed < minProminence || peak < minLatG {
			continue
		}

		c := Corner{Distance: lap[i].Distance, MinSpeed: lap[i].Speed, PeakLatG: peak}
		if n := len(out); n > 0 && c.Distance-out[n-1].Distance < 80 {
			if c.MinSpeed < out[n-1].MinSpeed {
				out[n-1] = c
			}
			continue
		}
		out = append(out, c)
	}
	return out
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
