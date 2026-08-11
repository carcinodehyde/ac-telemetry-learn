package main

import (
	"time"

	"nbg/track"
)

type eventKind int

const (
	evLapStart eventKind = iota
	evSection
	evLapEnd
)

// An event is something worth printing a line about.
type event struct {
	Kind eventKind
	Seq  int // 1-based segment counter, since lap_id repeats across a wrap
	Lap  int // AC's own lap_id

	Section track.SectionTime // evSection

	Sections int           // evLapEnd: how many completed
	Total    time.Duration // evLapEnd: their sum
}

// state folds samples into the stream of completed sections.
type state struct {
	sections []track.Section

	lap     []track.Sample // samples of the current lap only
	last    track.Sample
	started bool

	lapID     int
	lapSeq    int
	emitted   map[int]bool // section IDs already printed this lap
	lastIndex int          // section the car was in at the previous sample

	// Totals for the lap in progress, so evLapEnd can summarise it.
	count int
	total time.Duration
}

func newState(sections []track.Section) *state {
	return &state{sections: sections, emitted: map[int]bool{}, lastIndex: -1}
}

// reset clears per-recording state, for when the file is replaced.
func (st *state) reset() {
	st.lap = nil
	st.started = false
	st.emitted = map[int]bool{}
	st.lastIndex = -1
	st.count, st.total = 0, 0
	st.lapSeq = 0
}

// add folds in one sample and returns whatever became printable.
func (st *state) add(s track.Sample) []event {
	var out []event

	if !st.started {
		st.started = true
		st.lapID = s.LapID
		st.lapSeq++
		out = append(out, event{Kind: evLapStart, Seq: st.lapSeq, Lap: s.LapID})
	} else if st.isLapBoundary(s) {
		// Recompute once more before closing the lap: the last sections to
		// complete would otherwise never be flushed, because flushing is
		// triggered by entering the next section.
		out = append(out, st.flush()...)
		out = append(out, event{Kind: evLapEnd, Seq: st.lapSeq, Lap: st.lapID, Sections: st.count, Total: st.total})

		st.lap = nil
		st.emitted = map[int]bool{}
		st.lastIndex = -1
		st.count, st.total = 0, 0
		st.lapID = s.LapID
		st.lapSeq++
		out = append(out, event{Kind: evLapStart, Seq: st.lapSeq, Lap: s.LapID})
	}

	st.lap = append(st.lap, s)
	st.last = s

	if idx := st.sectionIndex(s.Distance); idx != st.lastIndex {
		st.lastIndex = idx
		out = append(out, st.flush()...)
	}
	return out
}

// finish closes out whatever the recording ended mid-way through.
func (st *state) finish() []event {
	if !st.started {
		return nil
	}
	out := st.flush()
	return append(out, event{Kind: evLapEnd, Seq: st.lapSeq, Lap: st.lapID, Sections: st.count, Total: st.total})
}

// isLapBoundary uses the same rule as track.SplitLaps, plus a clock reset: AC
// restarts iCurrentTime at its own timing line, which on the tourist layout is
// not where the distance axis wraps.
func (st *state) isLapBoundary(s track.Sample) bool {
	return s.Distance < st.last.Distance-1000 ||
		s.LapID != st.last.LapID ||
		s.Timestamp < st.last.Timestamp
}

// flush emits any section that has become complete since the last call.
//
// Times is recomputed over the whole lap rather than tracked incrementally so
// that the viewer and aclap cannot disagree about the same file.
func (st *state) flush() []event {
	var out []event
	for _, t := range track.Times(st.lap, st.sections) {
		if !t.Driven || st.emitted[t.Section.ID] {
			continue
		}
		st.emitted[t.Section.ID] = true
		st.count++
		st.total += t.Duration
		out = append(out, event{Kind: evSection, Seq: st.lapSeq, Lap: st.lapID, Section: t})
	}
	return out
}

func (st *state) sectionIndex(d float64) int {
	for i, s := range st.sections {
		if d >= s.Start && d < s.End {
			return i
		}
	}
	return -1
}
