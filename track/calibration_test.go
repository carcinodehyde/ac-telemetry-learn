package track

import (
	"os"
	"testing"
)

// These check the shipped Nordschleife table against the shipped capture. They
// are the guard that would have caught the original table, which was wrong by
// ~1.5 km and put five braking zones inside a 1.6 km straight.
//
// They skip rather than fail when the data files are absent or replaced by a
// capture of somewhere else, since the table is calibration data and a new
// recording is a reason to revalidate, not a build break.

const (
	sectionTable = "../data/nordschleife_touristenfahrten.csv"
	sampleLap    = "../data/lap.csv"
)

func loadCalibration(t *testing.T) ([]Section, [][]Sample) {
	t.Helper()
	for _, p := range []string{sectionTable, sampleLap} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("%s not present", p)
		}
	}
	sections, err := LoadSections(sectionTable)
	if err != nil {
		t.Fatal(err)
	}
	samples, err := LoadTelemetry(sampleLap)
	if err != nil {
		t.Fatal(err)
	}
	laps := SplitLaps(samples)
	if len(laps) == 0 {
		t.Skip("capture has no laps")
	}
	return sections, laps
}

func longestLap(laps [][]Sample) []Sample {
	best := laps[0]
	for _, l := range laps {
		if len(l) > len(best) {
			best = l
		}
	}
	return best
}

// The Karussell is a banked 180 taken far slower than anything around it. If
// the section boundary drifts off it, the minimum speed climbs and the split
// stops describing the corner it is named after.
func TestKarussellBoundaryHoldsTheCorner(t *testing.T) {
	sections, laps := loadCalibration(t)
	for _, st := range Times(longestLap(laps), sections) {
		if st.Section.Name != "Karussell" {
			continue
		}
		if !st.Driven {
			t.Skip("the capture does not cover the Karussell")
		}
		if st.MinSpeed > 80 {
			t.Errorf("Karussell minimum speed %.0f km/h: the boundary has drifted off the corner",
				st.MinSpeed)
		}
		if st.MaxLatG < 1.5 {
			t.Errorf("Karussell peak lateral load %.2f g, too low for the banking", st.MaxLatG)
		}
		return
	}
	t.Skip("no Karussell section in this table")
}

// Dottinger Hohe is 1.6 km of flat-out straight. A braking zone inside it means
// the section is somewhere else entirely.
func TestStraightContainsNoBrakingZones(t *testing.T) {
	sections, laps := loadCalibration(t)
	var straight *Section
	for i, s := range sections {
		if s.Name == "Dottinger Hohe" {
			straight = &sections[i]
		}
	}
	if straight == nil {
		t.Skip("no Dottinger Hohe section in this table")
	}
	for _, lap := range laps {
		for _, c := range FindCorners(lap, 15, 0.8) {
			if c.Distance >= straight.Start && c.Distance < straight.End {
				t.Errorf("braking zone at %.0f m (%.0f km/h, %.2f g) inside %s [%.0f,%.0f)",
					c.Distance, c.MinSpeed, c.PeakLatG, straight.Name, straight.Start, straight.End)
			}
		}
	}
}

// Anchored boundaries are the measured ones. If an anchored section is missing
// or its distances have moved, the table was regenerated without the anchors.
func TestAnchoredSectionsArePresent(t *testing.T) {
	sections, _ := loadCalibration(t)
	want := map[string][2]float64{
		"Breidscheid":    {8050, 0},
		"Karussell":      {11900, 12900},
		"Hohe Acht":      {12900, 0},
		"Dottinger Hohe": {17300, 0},
	}
	seen := map[string]bool{}
	for _, s := range sections {
		w, ok := want[s.Name]
		if !ok {
			continue
		}
		seen[s.Name] = true
		if !s.Anchored {
			t.Errorf("%s is no longer marked anchored", s.Name)
		}
		if s.Start != w[0] {
			t.Errorf("%s starts at %.0f, want the measured %.0f", s.Name, s.Start, w[0])
		}
		if w[1] != 0 && s.End != w[1] {
			t.Errorf("%s ends at %.0f, want the measured %.0f", s.Name, s.End, w[1])
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("anchored section %q missing from the table", name)
		}
	}
}
