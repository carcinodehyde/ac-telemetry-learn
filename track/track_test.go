package track

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const goodSections = `# a comment, skipped
id,name,start_distance,end_distance
1,First,0,100
2,Second,100,250
3,Third,250,400
`

func TestLoadSections(t *testing.T) {
	got, err := LoadSections(writeTemp(t, "s.csv", goodSections))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("loaded %d sections, want 3", len(got))
	}
	if got[1].Name != "Second" || got[1].Start != 100 || got[1].End != 250 {
		t.Errorf("second section = %+v", got[1])
	}
	if got[1].Length() != 150 {
		t.Errorf("Length() = %v, want 150", got[1].Length())
	}
}

func TestLoadSectionsRejectsBadTables(t *testing.T) {
	for name, body := range map[string]string{
		"overlap":     "id,name,start_distance,end_distance\n1,A,0,200\n2,B,100,300\n",
		"inverted":    "id,name,start_distance,end_distance\n1,A,300,100\n",
		"bad number":  "id,name,start_distance,end_distance\n1,A,zero,100\n",
		"header only": "id,name,start_distance,end_distance\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadSections(writeTemp(t, "s.csv", body)); err == nil {
				t.Fatal("loaded a table that should have been rejected")
			}
		})
	}
}

// Sections are read unsorted but must come back ordered, since Times and the
// overlap check both assume it.
func TestLoadSectionsSorts(t *testing.T) {
	got, err := LoadSections(writeTemp(t, "s.csv",
		"id,name,start_distance,end_distance\n3,C,250,400\n1,A,0,100\n2,B,100,250\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Name != "A" || got[2].Name != "C" {
		t.Errorf("not sorted by start: %v %v %v", got[0].Name, got[1].Name, got[2].Name)
	}
}

// A lap that never increments lap_id but crosses the line must still split.
// This is the real behaviour observed on the tourist layout.
func TestSplitLapsOnWrap(t *testing.T) {
	samples := []Sample{
		{LapID: 0, Distance: 19000}, {LapID: 0, Distance: 20600},
		{LapID: 0, Distance: 5}, {LapID: 0, Distance: 900},
	}
	laps := SplitLaps(samples)
	if len(laps) != 2 {
		t.Fatalf("split into %d laps, want 2", len(laps))
	}
	if len(laps[0]) != 2 || len(laps[1]) != 2 {
		t.Errorf("lap lengths %d and %d, want 2 and 2", len(laps[0]), len(laps[1]))
	}
}

func TestSplitLapsOnLapID(t *testing.T) {
	samples := []Sample{
		{LapID: 0, Distance: 100}, {LapID: 0, Distance: 200},
		{LapID: 1, Distance: 300},
	}
	if laps := SplitLaps(samples); len(laps) != 2 {
		t.Fatalf("split into %d laps, want 2", len(laps))
	}
	if laps := SplitLaps(nil); laps != nil {
		t.Errorf("SplitLaps(nil) = %v, want nil", laps)
	}
}

// synthLap runs from 0 to n metres at a steady 10 ms per metre.
func synthLap(n int) []Sample {
	lap := make([]Sample, 0, n+1)
	for d := 0; d <= n; d++ {
		lap = append(lap, Sample{Timestamp: d * 10, Distance: float64(d), Speed: 100})
	}
	return lap
}

func TestTimes(t *testing.T) {
	sections := []Section{
		{ID: 1, Name: "A", Start: 0, End: 100},
		{ID: 2, Name: "B", Start: 100, End: 250},
		{ID: 3, Name: "Beyond", Start: 400, End: 500},
	}
	got := Times(synthLap(300), sections)

	if !got[0].Driven || got[0].Duration != time.Second {
		t.Errorf("A = %v driven=%v, want 1s", got[0].Duration, got[0].Driven)
	}
	if !got[1].Driven || got[1].Duration != 1500*time.Millisecond {
		t.Errorf("B = %v, want 1.5s", got[1].Duration)
	}
	// A section the lap never reached must be reported, not silently dropped.
	if got[2].Driven || got[2].Duration != 0 {
		t.Errorf("Beyond = %v driven=%v, want zero and not driven", got[2].Duration, got[2].Driven)
	}
}

// Boundaries that fall between samples are interpolated, not snapped.
func TestTimesInterpolatesBoundaries(t *testing.T) {
	lap := []Sample{
		{Timestamp: 0, Distance: 0},
		{Timestamp: 1000, Distance: 100},
	}
	got := Times(lap, []Section{{Name: "half", Start: 25, End: 75}})
	if !got[0].Driven {
		t.Fatal("section not driven")
	}
	if want := 500 * time.Millisecond; got[0].Duration != want {
		t.Errorf("Duration = %v, want %v — boundary was snapped, not interpolated", got[0].Duration, want)
	}
}

// A lap starting mid-section must not report that section as driven; its entry
// time is unknown, and guessing it would silently understate the time.
func TestTimesPartialLap(t *testing.T) {
	lap := synthLap(300)[150:] // starts at 150 m
	got := Times(lap, []Section{{Name: "spans the start", Start: 100, End: 200}})
	if got[0].Driven {
		t.Error("a section the lap only partly covers was reported as driven")
	}
}

// AC leaves iCurrentTime at 0 once a tourist lap ends, so a segment can cover
// real distance with a frozen clock. Reporting "0:00.000" for those sections
// would state a wrong time as fact.
func TestTimesRejectsFrozenClock(t *testing.T) {
	lap := []Sample{
		{Timestamp: 0, Distance: 0},
		{Timestamp: 0, Distance: 500},
		{Timestamp: 0, Distance: 1000},
	}
	got := Times(lap, []Section{{Name: "covered but untimed", Start: 100, End: 900}})
	if got[0].Driven {
		t.Error("a section timed with a frozen lap clock was reported as driven")
	}
}

func TestShift(t *testing.T) {
	in := []Section{{Start: 0, End: 100}}
	out := Shift(in, 250)
	if out[0].Start != 250 || out[0].End != 350 {
		t.Errorf("Shift = %+v, want 250..350", out[0])
	}
	if in[0].Start != 0 {
		t.Error("Shift mutated its input")
	}
}

func TestReadTelemetry(t *testing.T) {
	// Column order deliberately differs from aclog's, and an unknown column is
	// present: lookup is by name.
	csv := "timestamp,track_distance,lap_id,extra,speed,lat_g\n" +
		"100,50.5,2,zzz,180.25,1.5\n" +
		"120,60.5,2,zzz,175.0,-1.25\n"
	got, err := ReadTelemetry(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read %d samples, want 2", len(got))
	}
	want := Sample{LapID: 2, Timestamp: 100, Distance: 50.5, Speed: 180.25, LatG: 1.5}
	if got[0] != want {
		t.Errorf("first sample = %+v, want %+v", got[0], want)
	}
}

func TestReadTelemetryRequiresColumns(t *testing.T) {
	_, err := ReadTelemetry(strings.NewReader("lap_id,timestamp,speed\n0,1,2\n"))
	if err == nil || !strings.Contains(err.Error(), "track_distance") {
		t.Fatalf("err = %v, want a complaint about track_distance", err)
	}
}

// A speed dip with no lateral load is traffic, not a corner. Rejecting it is
// the whole reason FindCorners looks at lat_g.
func TestFindCornersRejectsLiftsWithoutLoad(t *testing.T) {
	build := func(latG float64) []Sample {
		var lap []Sample
		for i := 0; i < 400; i++ {
			speed, g := 200.0, 0.0
			if d := i - 200; d > -60 && d < 60 {
				speed = 200 - 100*(1-float64(abs(float64(d)))/60)
				g = latG
			}
			lap = append(lap, Sample{Distance: float64(i) * 5, Speed: speed, LatG: g})
		}
		return lap
	}

	if got := FindCorners(build(1.4), 15, 0.5); len(got) != 1 {
		t.Fatalf("cornering dip: found %d corners, want 1", len(got))
	}
	if got := FindCorners(build(0.05), 15, 0.5); len(got) != 0 {
		t.Errorf("straight-line lift: found %d corners, want 0", len(got))
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                         "0:00.000",
		1500 * time.Millisecond:   "0:01.500",
		60 * time.Second:          "1:00.000",
		91234 * time.Millisecond:  "1:31.234",
		600123 * time.Millisecond: "10:00.123",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

// A clock that stalls part-way through a section produces a duration far too
// short for the distance covered. AC leaves iCurrentTime at 0 until a lap is
// properly underway, so a car leaving the pits drives real sections against a
// frozen clock; the resulting time looks plausible but implies an impossible
// average speed.
func TestTimesRejectsImpossibleAverageSpeed(t *testing.T) {
	// 500 m covered, but the clock only moves for the last 100 ms of it.
	lap := []Sample{
		{Timestamp: 0, Distance: 0, Speed: 90},
		{Timestamp: 0, Distance: 400, Speed: 90},
		{Timestamp: 100, Distance: 500, Speed: 90},
	}
	got := Times(lap, []Section{{Name: "frozen", Start: 0, End: 500}})
	if got[0].Driven {
		t.Errorf("reported %v for 500 m (%.0f km/h average), want not driven",
			got[0].Duration, got[0].AvgSpeed)
	}

	// The same section at a believable pace stays.
	lap = []Sample{
		{Timestamp: 0, Distance: 0, Speed: 150},
		{Timestamp: 12000, Distance: 500, Speed: 150},
	}
	got = Times(lap, []Section{{Name: "real", Start: 0, End: 500}})
	if !got[0].Driven {
		t.Fatal("a 150 km/h section was rejected")
	}
	if got[0].AvgSpeed < 100 || got[0].AvgSpeed > 200 {
		t.Errorf("AvgSpeed = %.0f km/h, want ~150", got[0].AvgSpeed)
	}
}

func TestTimesCollectsStats(t *testing.T) {
	// Sections are half-open, so the sample sitting exactly on End is outside:
	// the three inside are at 0, 200 and 400.
	lap := []Sample{
		{Timestamp: 0, Distance: 0, Speed: 100, Throttle: 1, LatG: 0.5},
		{Timestamp: 5000, Distance: 200, Speed: 80, Throttle: 1, LatG: -1.8},
		{Timestamp: 10000, Distance: 400, Speed: 160, Throttle: 0.5, LatG: 0.2},
		{Timestamp: 12000, Distance: 500, Speed: 150, Throttle: 0, LatG: 0},
	}
	got := Times(lap, []Section{{Name: "s", Start: 0, End: 500}})[0]
	if !got.Driven {
		t.Fatal("section not driven")
	}
	if got.MinSpeed != 80 || got.MaxSpeed != 160 {
		t.Errorf("min/max = %v/%v, want 80/160", got.MinSpeed, got.MaxSpeed)
	}
	if got.MaxLatG != 1.8 {
		t.Errorf("MaxLatG = %v, want 1.8 (absolute value)", got.MaxLatG)
	}
	if got.FullGas < 0.66 || got.FullGas > 0.67 {
		t.Errorf("FullGas = %v, want 2 of 3 samples", got.FullGas)
	}
}
