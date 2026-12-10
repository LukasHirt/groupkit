// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"time"

	"github.com/LukasHirt/groupkit/internal/contentline"
)

// OccurrencesOf returns the occurrences of the calendar's VEVENT, when
// component is "VEVENT", or of its VTODO, when it is "VTODO", that overlap
// win, sorted by start. Names are compared case-insensitively; any other
// component has no occurrences. For VEVENT it returns what Occurrences
// returns.
//
// A VTODO is expanded as Occurrences expands a VEVENT, with the same
// limits, overrides, THISANDFUTURE ranges and nominal days, and with these
// differences:
//
//   - Its recurrence is anchored on DTSTART. RFC 5545, section 3.8.2.4: "This
//     property is REQUIRED in all types of recurring calendar components
//     that specify the "RRULE" property"; section 3.8.5.3: "The "DTSTART"
//     property defines the first instance in the recurrence set." A VTODO
//     without DTSTART does not recur: its RRULE, RDATEs and EXDATEs are
//     ignored and it is one instance at DUE, with a zero RecurrenceID. Its
//     overrides, if any, are still read as overrides are for a VEVENT: each
//     is an instance of its own, and the one whose RECURRENCE-ID equals DUE
//     replaces the instance at DUE.
//
//   - Each occurrence starts at DTSTART and ends at DUE, else at DTSTART plus
//     DURATION, else at DTSTART. A DURATION that is zero or negative counts
//     as zero, so the task is read by the DTSTART and DURATION row with
//     DTSTART+DURATION equal to DTSTART. An instance of a recurring VTODO
//     keeps the
//     master's distance from DTSTART to DUE. A DATE DTSTART is an instant,
//     midnight in floating, so a VTODO does not last a day the way an all-day
//     VEVENT does. RFC 5545, section 3.6.2, forbids DUE together with
//     DURATION; then DUE is read. DURATION without DTSTART is ignored, and a
//     DUE before DTSTART is read as DTSTART.
//
//   - Whether an occurrence overlaps win follows the VTODO table of RFC 4791,
//     section 9.9, by which of DTSTART, DURATION, DUE, COMPLETED and CREATED
//     the component has:
//
//     DTSTART, DURATION: (start <= DTSTART+DURATION) AND
//     ((end > DTSTART) OR (end >= DTSTART+DURATION))
//     DTSTART, DUE: ((start < DUE) OR (start <= DTSTART)) AND
//     ((end > DTSTART) OR (end >= DUE))
//     DTSTART only: (start <= DTSTART) AND (end > DTSTART)
//     DUE only: (start < DUE) AND (end >= DUE)
//     COMPLETED, CREATED: ((start <= CREATED) OR (start <= COMPLETED)) AND
//     ((end >= CREATED) OR (end >= COMPLETED))
//     COMPLETED only: (start <= COMPLETED) AND (end >= COMPLETED)
//     CREATED only: (end > CREATED)
//     none of them: TRUE
//
//     where start and end are win's, a zero side being open, so its
//     condition holds.
//
//   - A VTODO with neither DTSTART nor DUE has no time of its own: when the
//     table says it overlaps, it is one occurrence with zero Start, End and
//     RecurrenceID.
//
// A VTODO without DTSTART and DUE whose COMPLETED or CREATED does not
// parse, like a malformed DTSTART or DUE, gives an error wrapping
// ErrRecurrence.
//
// OccurrencesOf only reads c and res, so concurrent calls are safe.
func (c *Calendar) OccurrencesOf(res *Resolver, floating *time.Location, win Range, component string) ([]Occurrence, error) {
	comp, ok := timedComponent(component)
	if !ok {
		return nil, nil
	}
	insts, err := c.instances(res, floating, win, comp)
	if err != nil || len(insts) == 0 {
		return nil, err
	}
	out := make([]Occurrence, len(insts))
	for i, in := range insts {
		out[i] = in.Occurrence
	}
	return out, nil
}

// timedComponent returns the canonical name of a component that has
// occurrences, VEVENT or VTODO, and false for any other.
func timedComponent(name string) (string, bool) {
	for _, n := range []string{"VEVENT", "VTODO"} {
		if contentline.EqualFoldASCII(name, n) {
			return n, true
		}
	}
	return "", false
}

// todoRow is the row of the VTODO table of RFC 4791, section 9.9, that a
// component falls in, by which of DTSTART, DURATION, DUE, COMPLETED and
// CREATED it has. rowEvent stands for a VEVENT, which overlaps a range by
// the rule of Occurrences.
type todoRow uint8

const (
	rowEvent            todoRow = iota
	rowStartDuration            // Y Y N * *
	rowStartDue                 // Y N Y * *
	rowStart                    // Y N N * *
	rowDue                      // N N Y * *
	rowCompletedCreated         // N N N Y Y
	rowCompleted                // N N N Y N
	rowCreated                  // N N N N Y
	rowNone                     // N N N N N
)

// untimed reports a row that has neither DTSTART nor DUE: the VTODO has no
// time of its own.
func (r todoRow) untimed() bool { return r >= rowCompletedCreated }

// endProp names the property that ends c: DUE for a VTODO, DTEND for a
// VEVENT (RFC 5545, section 3.8.6.3, on RELATED=END).
func endProp(c *Component) string {
	if isTodo(c) {
		return "DUE"
	}
	return "DTEND"
}

// isTodo reports whether c is a VTODO.
func isTodo(c *Component) bool { return contentline.EqualFoldASCII(c.Name, "VTODO") }

// rowOf returns the row of c. An override without DTSTART starts at its
// RECURRENCE-ID, so it counts as having one. The table has no row for DUE
// with DURATION, which RFC 5545, section 3.6.2, forbids: DUE is read. Nor
// for DURATION without DTSTART, which RFC 5545, section 3.6.2, does not
// allow ("If 'duration' appear in a 'todoprop', then 'dtstart' MUST also
// appear"): it is ignored.
func rowOf(c *Component) todoRow {
	if !isTodo(c) {
		return rowEvent
	}
	start := c.Prop("DTSTART") != nil || c.Prop("RECURRENCE-ID") != nil
	due, dur := c.Prop("DUE") != nil, c.Prop("DURATION") != nil
	completed, created := c.Prop("COMPLETED") != nil, c.Prop("CREATED") != nil
	switch {
	case start && due:
		return rowStartDue
	case start && dur:
		return rowStartDuration
	case start:
		return rowStart
	case due:
		return rowDue
	case completed && created:
		return rowCompletedCreated
	case completed:
		return rowCompleted
	case created:
		return rowCreated
	}
	return rowNone
}

// overlapsIn reports whether the instance overlaps [lo, hi), a zero side
// being open: the rule of Occurrences for a VEVENT, the condition of its
// row of the VTODO table of RFC 4791, section 9.9, for a VTODO. Start is
// DTSTART, or DUE for rowDue, and End is DUE or DTSTART+DURATION.
func (in instance) overlapsIn(lo, hi time.Time) bool {
	// The conditions on the range's start and end; an open side holds.
	startLE := func(t time.Time) bool { return lo.IsZero() || !lo.After(t) }
	startLT := func(t time.Time) bool { return lo.IsZero() || lo.Before(t) }
	endGT := func(t time.Time) bool { return hi.IsZero() || hi.After(t) }
	endGE := func(t time.Time) bool { return hi.IsZero() || !hi.Before(t) }
	s, e := in.Start, in.End
	switch in.row {
	case rowStartDuration:
		return startLE(e) && (endGT(s) || endGE(e))
	case rowStartDue:
		return (startLT(e) || startLE(s)) && (endGT(s) || endGE(e))
	case rowStart:
		return startLE(s) && endGT(s)
	case rowDue:
		return startLT(e) && endGE(e)
	case rowCompletedCreated:
		return (startLE(in.created) || startLE(in.completed)) && (endGE(in.created) || endGE(in.completed))
	case rowCompleted:
		return startLE(in.completed) && endGE(in.completed)
	case rowCreated:
		return endGT(in.created)
	case rowNone:
		return true
	}
	return overlaps(in.Occurrence, lo, hi)
}

// inHorizon reports whether an instance that starts at s lies before hi,
// the end of the range a master is expanded over. The VTODO rows that test
// (end >= DUE) or (end >= DTSTART+DURATION) also hold an instance that
// starts at the end of the range.
func inHorizon(s, hi time.Time, row todoRow) bool {
	return s.Before(hi) || row != rowEvent && s.Equal(hi)
}

// untimedMaster reads a VTODO master without DTSTART and DUE: the instants
// of its COMPLETED and CREATED, which decide whether it overlaps a range.
func (x expansion) untimedMaster(c *Component, row todoRow) (masterSet, error) {
	set := masterSet{row: row}
	for _, f := range []struct {
		name string
		dst  *time.Time
	}{{"COMPLETED", &set.completed}, {"CREATED", &set.created}} {
		p := c.Prop(f.name)
		if p == nil {
			continue
		}
		v, err := ParseDateTime(p.Value, p.Params)
		if err != nil {
			return masterSet{}, recurErr("%s: %w", f.name, err)
		}
		*f.dst = x.instant(v)
	}
	return set, nil
}
