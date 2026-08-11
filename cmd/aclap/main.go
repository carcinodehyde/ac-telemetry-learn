// Command aclap breaks an aclog telemetry CSV into named track sections.
//
//	aclap -sections data/nordschleife_touristenfahrten.csv data/lap.csv
//	aclap -corners data/lap.csv     list braking zones, to calibrate a table
package main

import (
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"nbg/track"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "aclap:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		sectionFile = flag.String("sections", "data/nordschleife_touristenfahrten.csv", "section table")
		offset      = flag.Float64("offset", 0, "shift every section boundary by this many metres")
		corners     = flag.Bool("corners", false, "list detected braking zones instead of section times")
		prominence  = flag.Float64("prominence", 15, "km/h a speed minimum must stand out by (-corners)")
		latg        = flag.Float64("latg", 0.5, "lateral g a braking zone must reach, to reject traffic (-corners)")
	)
	flag.Parse()
	if flag.NArg() != 1 {
		return fmt.Errorf("usage: aclap [flags] telemetry.csv")
	}

	samples, err := track.LoadTelemetry(flag.Arg(0))
	if err != nil {
		return err
	}
	if len(samples) == 0 {
		return fmt.Errorf("%s has no samples", flag.Arg(0))
	}
	laps := track.SplitLaps(samples)

	if *corners {
		return listCorners(laps, *prominence, *latg)
	}

	sections, err := track.LoadSections(*sectionFile)
	if err != nil {
		return err
	}
	if *offset != 0 {
		sections = track.Shift(sections, *offset)
	}

	for i, lap := range laps {
		reportLap(i+1, len(laps), lap, sections)
	}
	return nil
}

func reportLap(n, total int, lap []track.Sample, sections []track.Section) {
	first, last := lap[0], lap[len(lap)-1]
	fmt.Printf("\nlap %d of %d — %.0f m to %.0f m, %s of running\n",
		n, total, first.Distance, last.Distance,
		track.FormatDuration(msDur(last.Timestamp-first.Timestamp)))

	times := track.Times(lap, sections)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "\nSector / Section\tTime\tmin km/h")

	var driven int
	var total_ int64
	for _, t := range times {
		if !t.Driven {
			continue
		}
		driven++
		total_ += t.Duration.Milliseconds()
		fmt.Fprintf(w, "%s\t%s\t%.0f\n", t.Section.Name,
			track.FormatDuration(t.Duration), t.MinSpeed)
	}
	if driven == 0 {
		fmt.Fprintln(w, "(no section fully driven — check -offset and the section table)\t\t")
	} else {
		fmt.Fprintf(w, "\t\t\n%d of %d sections\t%s\t\n", driven, len(times),
			track.FormatDuration(msDur(int(total_))))
	}
	w.Flush()

	if driven < len(times) {
		fmt.Printf("\n%d section(s) not fully driven, so they are omitted.\n", len(times)-driven)
	}
}

func listCorners(laps [][]track.Sample, prominence, latg float64) error {
	for i, lap := range laps {
		found := track.FindCorners(lap, prominence, latg)
		fmt.Printf("\nlap %d — %d braking zones (prominence >%.0f km/h, peak lat_g >%.1f)\n",
			i+1, len(found), prominence, latg)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		fmt.Fprintln(w, "\ndistance\tmin km/h\tpeak lat_g")
		for _, c := range found {
			fmt.Fprintf(w, "%.0f m\t%.1f\t%.2f\n", c.Distance, c.MinSpeed, c.PeakLatG)
		}
		w.Flush()
	}
	return nil
}

func msDur(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }
