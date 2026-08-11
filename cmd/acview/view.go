package main

import (
	"fmt"
	"strings"

	"nbg/track"
)

// ANSI attributes. Plain 16-colour codes only, so the output survives conhost,
// Windows Terminal and any Unix terminal alike.
const (
	aReset = "\x1b[0m"
	aBold  = "\x1b[1m"
	aDim   = "\x1b[2m"
	aCyan  = "\x1b[36m"
	aGreen = "\x1b[32m"
	aYell  = "\x1b[33m"
	aRed   = "\x1b[31m"
	aWhite = "\x1b[97m"
	aGrey  = "\x1b[90m"
)

type theme struct {
	rule  string
	mark  string
	color bool
}

var unicodeTheme = theme{rule: "═", mark: "▸", color: true}
var asciiTheme = theme{rule: "=", mark: ">", color: false}

func (t theme) c(code, s string) string {
	if !t.color {
		return s
	}
	return code + s + aReset
}

const lineWidth = 92

// banner is printed once at startup.
func (t theme) banner(path string, following bool) string {
	mode := "replaying from the start"
	if following {
		mode = "following"
	}
	return fmt.Sprintf("%s\n %s %s   %s\n%s",
		t.c(aCyan, strings.Repeat(t.rule, lineWidth)),
		t.c(aBold+aCyan, "ACVIEW "+t.mark),
		t.c(aBold+aWhite, path),
		t.c(aGrey, mode),
		t.c(aCyan, strings.Repeat(t.rule, lineWidth)))
}

func (t theme) header() string {
	return t.c(aGrey, fmt.Sprintf("  %-3s %-22s %10s %6s %6s %6s %7s %6s",
		"#", "SECTION", "TIME", "MIN", "MAX", "AVG", "maxG", "GAS"))
}

func (t theme) lapStart(seq, lap int) string {
	label := fmt.Sprintf(" LAP %d  (ac lap_id %d) ", seq, lap)
	pad := lineWidth - len(label) - 3
	return fmt.Sprintf("\n%s%s%s\n%s",
		t.c(aCyan, strings.Repeat(t.rule, 3)),
		t.c(aBold+aYell, label),
		t.c(aCyan, strings.Repeat(t.rule, max(pad, 0))),
		t.header())
}

func (t theme) lapEnd(seq, sections int, total string) string {
	label := fmt.Sprintf(" LAP %d END  %d sections  %s ", seq, sections, total)
	pad := lineWidth - len(label) - 3
	return fmt.Sprintf("%s%s%s",
		t.c(aCyan, strings.Repeat(t.rule, 3)),
		t.c(aBold+aGreen, label),
		t.c(aCyan, strings.Repeat(t.rule, max(pad, 0))))
}

// section renders one completed section as a single line.
func (t theme) section(s track.SectionTime) string {
	name := s.Section.Name
	if !s.Section.Anchored {
		// The boundary was interpolated rather than measured, so the time is
		// only as good as the guess behind it.
		name = "~" + name
	}
	return fmt.Sprintf("  %-3d %-22s %10s %6s %6s %6s %7s %6s",
		s.Section.ID,
		t.c(aBold+aWhite, pad(name, 22)),
		t.c(aBold+aCyan, track.FormatDuration(s.Duration)),
		t.c(speedColour(s.MinSpeed), fmt.Sprintf("%6.0f", s.MinSpeed)),
		fmt.Sprintf("%6.0f", s.MaxSpeed),
		fmt.Sprintf("%6.0f", s.AvgSpeed),
		t.c(gColour(s.MaxLatG), fmt.Sprintf("%7.2f", s.MaxLatG)),
		t.c(aGreen, fmt.Sprintf("%5.0f%%", s.FullGas*100)))
}

// pad right-pads to width without counting escape codes, since the caller
// colours the result afterwards.
func pad(s string, w int) string {
	if len(s) >= w {
		return s[:w]
	}
	return s + strings.Repeat(" ", w-len(s))
}

func speedColour(kmh float64) string {
	switch {
	case kmh < 80:
		return aRed
	case kmh < 140:
		return aYell
	default:
		return aGreen
	}
}

func gColour(g float64) string {
	switch {
	case g > 1.6:
		return aRed
	case g > 1.0:
		return aYell
	default:
		return aWhite
	}
}

// format turns an event into its printable line, or "" for nothing to print.
func format(t theme, e event) string {
	switch e.Kind {
	case evLapStart:
		return t.lapStart(e.Seq, e.Lap)
	case evSection:
		return t.section(e.Section)
	case evLapEnd:
		if e.Sections == 0 {
			return t.c(aGrey, fmt.Sprintf("%s no section completed on lap %d",
				strings.Repeat(t.rule, 3), e.Seq))
		}
		return t.lapEnd(e.Seq, e.Sections, track.FormatDuration(e.Total))
	}
	return ""
}
