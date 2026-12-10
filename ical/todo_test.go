// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// vtodo wraps content lines in a VTODO with a UID and DTSTAMP.
func vtodo(lines ...string) string {
	return "BEGIN:VTODO\r\nUID:t1\r\nDTSTAMP:20260101T000000Z\r\n" +
		strings.Join(lines, "\r\n") + "\r\nEND:VTODO\r\n"
}

// todosIn builds a VCALENDAR filter for a VTODO in [start, end).
func todosIn(start, end time.Time) *CompFilter {
	return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{
		{Name: "VTODO", TimeRange: &TimeRange{Start: start, End: end}},
	}}
}

// checkTodos runs MatchFilter with todosIn for each window. Matches keeps
// its documented behaviour and matches no VTODO time range at all.
func checkTodos(t *testing.T, c *Calendar, opts MatchOptions, ws ...window) {
	t.Helper()
	for _, w := range ws {
		got, err := c.MatchFilter(todosIn(w.start, w.end), opts)
		if err != nil {
			t.Fatalf("%s: MatchFilter: %v", w.name, err)
		}
		if got != w.want {
			t.Errorf("%s: MatchFilter = %v, want %v", w.name, got, w.want)
		}
		if old, err := c.Matches(todosIn(w.start, w.end), opts.Floating); err != nil || old {
			t.Errorf("%s: Matches = %v, %v; want false as documented", w.name, old, err)
		}
	}
}

var open time.Time

// RFC 4791, section 9.9, VTODO row Y Y N * *:
// (start <= DTSTART+DURATION) AND ((end > DTSTART) OR (end >= DTSTART+DURATION))
func TestTodoTimeRange_StartDuration(t *testing.T) {
	c := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DURATION:PT1H", "COMPLETED:20200101T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at DTSTART", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), false},
		window{"ends just after DTSTART", at(2026, 3, 10, 8, 0), min1(at(2026, 3, 10, 9, 0)), true},
		window{"inside", at(2026, 3, 10, 9, 15), at(2026, 3, 10, 9, 30), true},
		// Unlike a VEVENT, start equal to the end of the task still overlaps.
		window{"starts at DTSTART+DURATION", at(2026, 3, 10, 10, 0), at(2026, 3, 10, 11, 0), true},
		window{"starts after DTSTART+DURATION", min1(at(2026, 3, 10, 10, 0)), at(2026, 3, 10, 11, 0), false},
		window{"open start", open, min1(at(2026, 3, 10, 9, 0)), true},
		window{"open end", at(2026, 3, 10, 10, 0), open, true},
		window{"open end after", min1(at(2026, 3, 10, 10, 0)), open, false},
		window{"both open", open, open, true},
	)
	// With a zero DURATION, (end >= DTSTART+DURATION) lets a range that
	// ends at DTSTART through. A negative one counts as zero.
	zero := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DURATION:PT0S"))
	negative := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DURATION:-PT1H"))
	checkTodos(t, negative, MatchOptions{},
		window{"negative ends at DTSTART", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), true},
		window{"negative an hour before", at(2026, 3, 10, 7, 0), at(2026, 3, 10, 8, 30), false},
	)
	checkTodos(t, zero, MatchOptions{},
		window{"ends at DTSTART", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), true},
		window{"starts at DTSTART", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), true},
		window{"starts after", min1(at(2026, 3, 10, 9, 0)), at(2026, 3, 10, 10, 0), false},
	)
	// Days of the DURATION are nominal (RFC 5545, section 3.3.6): P1D from
	// 10:00 on 28 March in Prague ends at 10:00 on 29 March, 08:00Z.
	dst := pragueCal(t, vtodo("DTSTART;"+prague+":20260328T100000", "DURATION:P1D"))
	checkTodos(t, dst, MatchOptions{},
		window{"nominal end", at(2026, 3, 29, 8, 0), at(2026, 3, 29, 8, 1), true},
		window{"24 hours would be", min1(at(2026, 3, 29, 8, 0)), at(2026, 3, 29, 9, 1), false},
	)
}

// RFC 4791, section 9.9, VTODO row Y N Y * *:
// ((start < DUE) OR (start <= DTSTART)) AND ((end > DTSTART) OR (end >= DUE))
func TestTodoTimeRange_StartDue(t *testing.T) {
	c := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "CREATED:20200101T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at DTSTART", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), false},
		window{"ends just after DTSTART", at(2026, 3, 10, 8, 0), min1(at(2026, 3, 10, 9, 0)), true},
		window{"starts just before DUE", at(2026, 3, 10, 9, 59), at(2026, 3, 10, 11, 0), true},
		window{"starts at DUE", at(2026, 3, 10, 10, 0), at(2026, 3, 10, 11, 0), false},
		window{"open", open, open, true},
	)
	// DUE equal to DTSTART: a range that ends or starts at it overlaps.
	same := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DUE:20260310T090000Z"))
	checkTodos(t, same, MatchOptions{},
		window{"ends at it", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), true},
		window{"starts at it", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), true},
		window{"after it", min1(at(2026, 3, 10, 9, 0)), at(2026, 3, 10, 10, 0), false},
	)
	// RFC 5545, section 3.6.2, forbids DUE together with DURATION; DUE is
	// read and DURATION ignored.
	both := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "DURATION:PT5H"))
	checkTodos(t, both, MatchOptions{},
		window{"within DUE", at(2026, 3, 10, 9, 30), at(2026, 3, 10, 9, 31), true},
		window{"within DURATION only", at(2026, 3, 10, 11, 0), at(2026, 3, 10, 12, 0), false},
	)
	// All-day: DTSTART and DUE as DATE, midnight in the floating zone.
	days := mustCal(t, vtodo("DTSTART;VALUE=DATE:20260310", "DUE;VALUE=DATE:20260312"))
	checkTodos(t, days, MatchOptions{},
		window{"first day", at(2026, 3, 10, 0, 0), at(2026, 3, 11, 0, 0), true},
		window{"second day", at(2026, 3, 11, 0, 0), at(2026, 3, 12, 0, 0), true},
		window{"due day", at(2026, 3, 12, 0, 0), at(2026, 3, 13, 0, 0), false},
		window{"day before", at(2026, 3, 9, 0, 0), at(2026, 3, 10, 0, 0), false},
	)
}

// RFC 4791, section 9.9, VTODO row Y N N * *:
// (start <= DTSTART) AND (end > DTSTART)
func TestTodoTimeRange_Start(t *testing.T) {
	// COMPLETED and CREATED do not count when there is a DTSTART.
	c := mustCal(t, vtodo("DTSTART:20260310T090000Z", "COMPLETED:20200101T000000Z", "CREATED:20200101T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at DTSTART", at(2026, 3, 10, 8, 0), at(2026, 3, 10, 9, 0), false},
		window{"starts at DTSTART", at(2026, 3, 10, 9, 0), min1(at(2026, 3, 10, 9, 0)), true},
		window{"starts after", min1(at(2026, 3, 10, 9, 0)), at(2026, 3, 10, 10, 0), false},
		window{"around COMPLETED", at(2019, 12, 31, 0, 0), at(2020, 1, 2, 0, 0), false},
		window{"open end", at(2026, 3, 10, 9, 0), open, true},
		window{"open start", open, at(2026, 3, 10, 9, 0), false},
	)
	// A DATE DTSTART is an instant, midnight: unlike a VEVENT, a VTODO
	// without DUE or DURATION does not last the day.
	day := mustCal(t, vtodo("DTSTART;VALUE=DATE:20260310"))
	checkTodos(t, day, MatchOptions{},
		window{"midnight", at(2026, 3, 10, 0, 0), min1(at(2026, 3, 10, 0, 0)), true},
		window{"later that day", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), false},
	)
}

// RFC 4791, section 9.9, VTODO row N N Y * *:
// (start < DUE) AND (end >= DUE)
func TestTodoTimeRange_Due(t *testing.T) {
	c := mustCal(t, vtodo("DUE:20260310T100000Z", "COMPLETED:20200101T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at DUE", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), true},
		window{"ends before DUE", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 9, 59), false},
		window{"starts at DUE", at(2026, 3, 10, 10, 0), at(2026, 3, 10, 11, 0), false},
		window{"starts just before DUE", at(2026, 3, 10, 9, 59), at(2026, 3, 10, 11, 0), true},
		window{"open start", open, at(2026, 3, 10, 10, 0), true},
		window{"open end", at(2026, 3, 10, 9, 0), open, true},
		window{"around COMPLETED", at(2019, 12, 31, 0, 0), at(2020, 1, 2, 0, 0), false},
	)
	// A DURATION needs a DTSTART (RFC 5545, section 3.6.2); without one
	// it is ignored.
	dur := mustCal(t, vtodo("DUE:20260310T100000Z", "DURATION:PT1H"))
	checkTodos(t, dur, MatchOptions{},
		window{"ends at DUE", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), true},
		window{"an hour after DUE", at(2026, 3, 10, 10, 30), at(2026, 3, 10, 11, 0), false},
	)
}

// RFC 4791, section 9.9, VTODO row N N N Y Y:
// ((start <= CREATED) OR (start <= COMPLETED)) AND
// ((end >= CREATED) OR (end >= COMPLETED))
func TestTodoTimeRange_CompletedCreated(t *testing.T) {
	c := mustCal(t, vtodo("CREATED:20260301T000000Z", "COMPLETED:20260305T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"between", at(2026, 3, 2, 0, 0), at(2026, 3, 3, 0, 0), true},
		window{"ends at CREATED", at(2026, 2, 1, 0, 0), at(2026, 3, 1, 0, 0), true},
		window{"ends before CREATED", at(2026, 2, 1, 0, 0), at(2026, 2, 28, 0, 0), false},
		window{"starts at COMPLETED", at(2026, 3, 5, 0, 0), at(2026, 4, 1, 0, 0), true},
		window{"starts after COMPLETED", min1(at(2026, 3, 5, 0, 0)), at(2026, 4, 1, 0, 0), false},
		window{"open", open, open, true},
	)
	// The OR makes the order of the two irrelevant.
	rev := mustCal(t, vtodo("CREATED:20260305T000000Z", "COMPLETED:20260301T000000Z"))
	checkTodos(t, rev, MatchOptions{},
		window{"between", at(2026, 3, 2, 0, 0), at(2026, 3, 3, 0, 0), true},
		window{"after both", min1(at(2026, 3, 5, 0, 0)), at(2026, 4, 1, 0, 0), false},
	)
}

// RFC 4791, section 9.9, VTODO row N N N Y N:
// (start <= COMPLETED) AND (end >= COMPLETED)
func TestTodoTimeRange_Completed(t *testing.T) {
	c := mustCal(t, vtodo("COMPLETED:20260305T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at COMPLETED", at(2026, 3, 4, 0, 0), at(2026, 3, 5, 0, 0), true},
		window{"starts at COMPLETED", at(2026, 3, 5, 0, 0), at(2026, 3, 6, 0, 0), true},
		window{"after", min1(at(2026, 3, 5, 0, 0)), at(2026, 3, 6, 0, 0), false},
		window{"before", at(2026, 3, 1, 0, 0), at(2026, 3, 4, 0, 0), false},
	)
}

// RFC 4791, section 9.9, VTODO row N N N N Y: (end > CREATED)
func TestTodoTimeRange_Created(t *testing.T) {
	c := mustCal(t, vtodo("CREATED:20260301T000000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"ends at CREATED", at(2026, 2, 1, 0, 0), at(2026, 3, 1, 0, 0), false},
		window{"ends after CREATED", at(2026, 2, 1, 0, 0), min1(at(2026, 3, 1, 0, 0)), true},
		window{"years later", at(2030, 1, 1, 0, 0), at(2031, 1, 1, 0, 0), true},
		window{"open end", at(2040, 1, 1, 0, 0), open, true},
	)
}

// RFC 4791, section 9.9, VTODO row N N N N N: TRUE
func TestTodoTimeRange_None(t *testing.T) {
	c := mustCal(t, vtodo("SUMMARY:Someday"))
	checkTodos(t, c, MatchOptions{},
		window{"long ago", at(1990, 1, 1, 0, 0), at(1990, 1, 2, 0, 0), true},
		window{"far ahead", at(2090, 1, 1, 0, 0), open, true},
	)
}

// Date-only tasks fall on the right day for users far east
// and far west of UTC. A DATE is midnight in the floating zone (RFC 4791,
// section 9.9).
func TestTodoDateOnlyDueInFarZones(t *testing.T) {
	due := mustCal(t, vtodo("DUE;VALUE=DATE:20261215"))
	span := mustCal(t, vtodo("DTSTART;VALUE=DATE:20261215", "DUE;VALUE=DATE:20261216"))
	for _, z := range []struct {
		name   string
		offset int
	}{{"UTC+13", 13}, {"UTC-10", -10}} {
		loc := time.FixedZone(z.name, z.offset*3600)
		local := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, loc) }
		opts := MatchOptions{Floating: loc}
		utcMidnight := at(2026, 12, 15, 0, 0)
		checkTodos(t, due, opts,
			window{z.name + " week of the due date", local(13), local(20), true},
			window{z.name + " just around local midnight", local(15).Add(-time.Minute), local(15).Add(time.Minute), true},
			window{z.name + " around UTC midnight", utcMidnight.Add(-time.Minute), utcMidnight.Add(time.Minute), false},
			// (start < DUE) AND (end >= DUE): the day that ends at DUE
			// holds it, the day that starts at DUE does not.
			window{z.name + " local day before", local(14), local(15), true},
			window{z.name + " local due day", local(15), local(16), false},
		)
		// With DTSTART and DUE as dates the task covers exactly its day.
		checkTodos(t, span, opts,
			window{z.name + " its day", local(15), local(16), true},
			window{z.name + " day before", local(14), local(15), false},
			window{z.name + " day after", local(16), local(17), false},
		)
		occs, err := due.OccurrencesOf(nil, loc, Range{Start: local(13), End: local(20)}, "VTODO")
		if err != nil || len(occs) != 1 || !occs[0].Start.Equal(local(15)) || !occs[0].End.Equal(local(15)) {
			t.Errorf("%s: OccurrencesOf = %v, %v", z.name, fmtOccs(occs), err)
		}
	}
}

// A task with RRULE and DUE but no DTSTART. RFC 5545, section 3.8.2.4,
// needs DTSTART for a rule, so it is one instance at DUE.
func TestTodoRruleWithoutDtstartMatchesDueOnce(t *testing.T) {
	c := mustCal(t, vtodo("DUE:20260310T100000Z", "RRULE:FREQ=DAILY", "EXDATE:20260310T100000Z", "RDATE:20260312T100000Z"))
	checkTodos(t, c, MatchOptions{},
		window{"the DUE", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), true},
		window{"a day later", at(2026, 3, 11, 9, 0), at(2026, 3, 11, 10, 0), false},
		window{"the RDATE", at(2026, 3, 12, 9, 0), at(2026, 3, 12, 10, 0), false},
		window{"open end after the DUE", at(2026, 3, 10, 10, 0), open, false},
	)
	occs, err := c.OccurrencesOf(nil, nil, Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 4, 1, 0, 0)}, "VTODO")
	want := []Occurrence{{Start: at(2026, 3, 10, 10, 0), End: at(2026, 3, 10, 10, 0)}}
	if err != nil || !sameOccs(occs, want) {
		t.Errorf("OccurrencesOf = %s, %v; want %s", fmtOccs(occs), err, fmtOccs(want))
	}
	// Overrides are still read: each is an instance of its own, and one at
	// DUE replaces the instance there.
	withOverrides := mustCal(t, vtodo("DUE:20260310T100000Z", "RRULE:FREQ=DAILY"),
		vtodo("RECURRENCE-ID:20260311T100000Z", "DUE:20260311T120000Z"))
	occs, err = withOverrides.OccurrencesOf(nil, nil, Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 4, 1, 0, 0)}, "VTODO")
	want = []Occurrence{{Start: at(2026, 3, 10, 10, 0), End: at(2026, 3, 10, 10, 0)},
		{Start: at(2026, 3, 11, 10, 0), End: at(2026, 3, 11, 12, 0), RecurrenceID: at(2026, 3, 11, 10, 0), Override: true}}
	if err != nil || !sameOccs(occs, want) {
		t.Errorf("with an override: %s, %v; want %s", fmtOccs(occs), err, fmtOccs(want))
	}
	replaced := mustCal(t, vtodo("DUE:20260310T100000Z", "RRULE:FREQ=DAILY"),
		vtodo("RECURRENCE-ID:20260310T100000Z", "DUE:20260310T150000Z"))
	occs, err = replaced.OccurrencesOf(nil, nil, Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 4, 1, 0, 0)}, "VTODO")
	if err != nil || len(occs) != 1 || !occs[0].Override {
		t.Errorf("override at DUE: %s, %v", fmtOccs(occs), err)
	}
	out, err := Expand(calOf(vtodo("DUE:20260310T100000Z", "RRULE:FREQ=DAILY")), nil,
		Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 4, 1, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	todos := mustParse(t, out).Comps("VTODO")
	if len(todos) != 1 || todos[0].Prop("RRULE") != nil || todos[0].Prop("RECURRENCE-ID") != nil ||
		propVal(todos[0], "DUE") != "20260310T100000Z" {
		t.Errorf("Expand:\n%s", out)
	}
}

// Recurrence of a VTODO is anchored on DTSTART (RFC 5545, sections 3.8.2.4
// and 3.8.5.3), and each instance keeps the distance from DTSTART to DUE.
func TestTodoRecurrenceFromDtstart(t *testing.T) {
	// Mondays 10:00 to 11:00 in Prague: 09:00Z until 23 March, 08:00Z after.
	master := func(extra ...string) string {
		return vtodo(append([]string{"DTSTART;" + prague + ":20260316T100000", "DUE;" + prague + ":20260316T110000",
			"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=4"}, extra...)...)
	}
	c := pragueCal(t, master("EXDATE;"+prague+":20260323T100000"),
		vtodo("RECURRENCE-ID;"+prague+":20260330T100000", "DTSTART;"+prague+":20260331T140000", "DUE;"+prague+":20260331T150000"))
	occs, err := c.OccurrencesOf(nil, nil, Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 5, 1, 0, 0)}, "VTODO")
	want := []Occurrence{
		occ(at(2026, 3, 16, 9, 0), at(2026, 3, 16, 10, 0)),
		{Start: at(2026, 3, 31, 12, 0), End: at(2026, 3, 31, 13, 0), RecurrenceID: at(2026, 3, 30, 8, 0), Override: true},
		occ(at(2026, 4, 6, 8, 0), at(2026, 4, 6, 9, 0)),
	}
	if err != nil || !sameOccs(occs, want) {
		t.Errorf("OccurrencesOf = %s, %v; want %s", fmtOccs(occs), err, fmtOccs(want))
	}
	// VEVENT asks for the events, which there are none of; Occurrences is
	// unchanged and reads only VEVENTs.
	if ev, err := c.OccurrencesOf(nil, nil, Range{}, "VEVENT"); err != nil || len(ev) != 0 {
		t.Errorf("OccurrencesOf VEVENT = %s, %v", fmtOccs(ev), err)
	}
	if ev, err := c.Occurrences(nil, nil, Range{}); err != nil || len(ev) != 0 {
		t.Errorf("Occurrences = %s, %v", fmtOccs(ev), err)
	}
	if j, err := c.OccurrencesOf(nil, nil, Range{}, "VJOURNAL"); err != nil || len(j) != 0 {
		t.Errorf("OccurrencesOf VJOURNAL = %s, %v", fmtOccs(j), err)
	}
	checkTodos(t, c, MatchOptions{},
		window{"first", at(2026, 3, 16, 9, 30), at(2026, 3, 16, 9, 31), true},
		window{"excluded", at(2026, 3, 23, 9, 30), at(2026, 3, 23, 9, 31), false},
		window{"overridden at its old time", at(2026, 3, 30, 8, 30), at(2026, 3, 30, 8, 31), false},
		window{"override", at(2026, 3, 31, 12, 30), at(2026, 3, 31, 12, 31), true},
		window{"after the change", at(2026, 4, 6, 8, 30), at(2026, 4, 6, 8, 31), true},
		window{"past COUNT", at(2026, 4, 13, 8, 30), at(2026, 4, 13, 8, 31), false},
		// Row Y N Y: a range starting at an instance's DUE does not hold it.
		window{"at a DUE", at(2026, 4, 6, 9, 0), at(2026, 4, 6, 9, 1), false},
	)
	// With DURATION the instances end DTSTART+DURATION, and row Y Y N holds
	// a range that starts at that end.
	dur := pragueCal(t, vtodo("DTSTART;"+prague+":20260316T100000", "DURATION:PT1H", "RRULE:FREQ=WEEKLY"))
	checkTodos(t, dur, MatchOptions{},
		window{"at an end", at(2026, 4, 6, 9, 0), at(2026, 4, 6, 9, 1), true},
		window{"after an end", at(2026, 4, 6, 9, 1), at(2026, 4, 6, 9, 2), false},
		window{"years on", at(2031, 6, 2, 8, 30), at(2031, 6, 2, 8, 31), true},
	)
	// A rule that cannot be expanded matches no time range.
	bad := mustCal(t, vtodo("DTSTART:20260316T100000Z", "RRULE:FREQ=NEVER"))
	checkTodos(t, bad, MatchOptions{}, window{"bad rule", at(2026, 3, 16, 0, 0), at(2026, 3, 17, 0, 0), false})
	if _, err := bad.OccurrencesOf(nil, nil, Range{}, "VTODO"); err == nil {
		t.Error("OccurrencesOf of a bad rule: no error")
	}
}

func TestOccurrencesOfMatchesOccurrencesForEvents(t *testing.T) {
	c := pragueCal(t, vevent("DTSTART;"+prague+":20260316T100000", "DURATION:PT1H", "RRULE:FREQ=WEEKLY;COUNT=3"))
	win := Range{Start: at(2026, 3, 1, 0, 0), End: at(2026, 5, 1, 0, 0)}
	a, err1 := c.Occurrences(nil, nil, win)
	b, err2 := c.OccurrencesOf(nil, nil, win, "vevent")
	if err1 != nil || err2 != nil || len(a) != 3 || !sameOccs(a, b) {
		t.Errorf("Occurrences = %s, %v; OccurrencesOf = %s, %v", fmtOccs(a), err1, fmtOccs(b), err2)
	}
	if todos, err := c.OccurrencesOf(nil, nil, win, "VTODO"); err != nil || len(todos) != 0 {
		t.Errorf("OccurrencesOf VTODO of an event = %s, %v", fmtOccs(todos), err)
	}
}

func TestOccurrencesOfUntimedTodo(t *testing.T) {
	// Without DTSTART and DUE a task has no time of its own: it occurs, with
	// zero Start and End, where the COMPLETED and CREATED rows of RFC 4791,
	// section 9.9, say it overlaps.
	c := mustCal(t, vtodo("CREATED:20260301T000000Z"))
	in, err := c.OccurrencesOf(nil, nil, Range{Start: at(2026, 3, 2, 0, 0), End: at(2026, 3, 3, 0, 0)}, "VTODO")
	if err != nil || len(in) != 1 || !in[0].Start.IsZero() || !in[0].End.IsZero() {
		t.Errorf("in range: %s, %v", fmtOccs(in), err)
	}
	out, err := c.OccurrencesOf(nil, nil, Range{Start: at(2026, 2, 1, 0, 0), End: at(2026, 3, 1, 0, 0)}, "VTODO")
	if err != nil || len(out) != 0 {
		t.Errorf("before CREATED: %s, %v", fmtOccs(out), err)
	}
}

func TestExpandTodo(t *testing.T) {
	daily := vtodo("DTSTART;"+prague+":20260310T090000", "DUE;"+prague+":20260310T100000",
		"RRULE:FREQ=DAILY", "SUMMARY:Water the plants")
	out, err := Expand(calOf(pragueTZ, daily), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	cal := mustParse(t, out)
	if len(cal.Comps("VTIMEZONE")) != 0 {
		t.Errorf("VTIMEZONE kept:\n%s", out)
	}
	todos := cal.Comps("VTODO")
	if len(todos) != 5 {
		t.Fatalf("%d instances:\n%s", len(todos), out)
	}
	for i, td := range todos {
		day := two(10 + i)
		if propVal(td, "DTSTART") != "202603"+day+"T080000Z" || propVal(td, "DUE") != "202603"+day+"T090000Z" ||
			propVal(td, "RECURRENCE-ID") != "202603"+day+"T080000Z" || td.Prop("RRULE") != nil ||
			propVal(td, "SUMMARY") != "Water the plants" {
			t.Errorf("instance %d:\n%s", i, td.Encode())
		}
	}
	// A THISANDFUTURE override without DTSTART: its copies get DTSTART from
	// their RECURRENCE-ID and DUE moved with it.
	future := calOf(vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "RRULE:FREQ=DAILY"),
		vtodo("RECURRENCE-ID;RANGE=THISANDFUTURE:20260312T090000Z", "DUE:20260312T120000Z", "SUMMARY:later"))
	got, err := Expand(future, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	ft := mustParse(t, got).Comps("VTODO")
	if len(ft) != 5 || propVal(ft[3], "DTSTART") != "20260313T090000Z" || propVal(ft[3], "DUE") != "20260313T120000Z" ||
		propVal(ft[3], "RECURRENCE-ID") != "20260313T090000Z" || propVal(ft[3], "SUMMARY") != "later" {
		t.Errorf("THISANDFUTURE copies:\n%s", got)
	}
	// A task that does not recur and needs no conversion comes back as it
	// is when it overlaps, and is left out when it does not.
	plain := calOf(vtodo("DUE:20260311T100000Z"))
	if got, err := Expand(plain, nil, fiveDays); err != nil || string(got) != string(plain) {
		t.Errorf("plain task: %s, %v", got, err)
	}
	later := calOf(vtodo("DUE:20270101T100000Z"))
	got, err = Expand(later, nil, fiveDays)
	if err != nil || len(mustParse(t, got).Comps("VTODO")) != 0 {
		t.Errorf("task outside the range: %s, %v", got, err)
	}
	// A task with neither DTSTART nor DUE overlaps by row N N N N N.
	someday := calOf(vtodo("SUMMARY:Someday"))
	if got, err := Expand(someday, nil, fiveDays); err != nil || string(got) != string(someday) {
		t.Errorf("untimed task: %s, %v", got, err)
	}
	// DURATION with days next to a zoned DTSTART becomes exact.
	dur := calOf(pragueTZ, vtodo("DTSTART;"+prague+":20260328T100000", "DURATION:P1D", "RRULE:FREQ=DAILY;COUNT=2"))
	got, err = Expand(dur, nil, Range{Start: at(2026, 3, 28, 0, 0), End: at(2026, 3, 29, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if td := mustParse(t, got).Comps("VTODO"); len(td) != 1 || propVal(td[0], "DURATION") != "PT23H" {
		t.Errorf("nominal day:\n%s", got)
	}
}

// TestExpandTodoExactTriggers checks that a relative TRIGGER with days in
// a zoned task becomes exact when Expand writes the task in UTC, off DUE
// for RELATED=END, as for events.
func TestExpandTodoExactTriggers(t *testing.T) {
	// DUE 29 March 10:00 Prague (08:00Z, summer time); a nominal day before
	// is 28 March 10:00 (09:00Z, winter time): 23 hours.
	in := calOf(pragueTZ, vtodo("DTSTART;"+prague+":20260327T100000", "DUE;"+prague+":20260329T100000",
		"RRULE:FREQ=WEEKLY;COUNT=2", valarm("TRIGGER;RELATED=END:-P1D"), valarm("TRIGGER:-P1D")))
	out, err := Expand(in, nil, Range{Start: at(2026, 3, 26, 0, 0), End: at(2026, 3, 30, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	todos := mustParse(t, out).Comps("VTODO")
	if len(todos) != 1 {
		t.Fatalf("%d instances:\n%s", len(todos), out)
	}
	alarms := todos[0].Comps("VALARM")
	if len(alarms) != 2 || propVal(alarms[0], "TRIGGER") != "-PT23H" || propVal(alarms[1], "TRIGGER") != "-PT24H" {
		t.Errorf("triggers:\n%s", out)
	}
	// The days count in DUE's zone: in UTC they are exact already, so the
	// END trigger is kept as written.
	utcDue := calOf(pragueTZ, vtodo("DTSTART;"+prague+":20260327T100000", "DUE:20260329T080000Z",
		"RRULE:FREQ=WEEKLY;COUNT=2", valarm("TRIGGER;RELATED=END:-P1D")))
	out, err = Expand(utcDue, nil, Range{Start: at(2026, 3, 26, 0, 0), End: at(2026, 3, 30, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if td := mustParse(t, out).Comps("VTODO"); len(td) != 1 || propVal(td[0].Comps("VALARM")[0], "TRIGGER") != "-P1D" {
		t.Errorf("UTC DUE:\n%s", out)
	}
}

func TestExpandOtherComponentsUnchanged(t *testing.T) {
	in := calOf(pragueTZ, "BEGIN:VJOURNAL\r\nUID:j1\r\nDTSTART;"+prague+":20260310T090000\r\nRRULE:FREQ=DAILY\r\nEND:VJOURNAL\r\n")
	out, err := Expand(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("a journal changed:\n%s", out)
	}
}

func TestLimitRecurrenceSetTodo(t *testing.T) {
	master := vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "RRULE:FREQ=DAILY")
	inside := vtodo("RECURRENCE-ID:20260311T090000Z", "DTSTART:20260311T120000Z", "DUE:20260311T130000Z", "SUMMARY:inside")
	outside := vtodo("RECURRENCE-ID:20260401T090000Z", "DTSTART:20260401T120000Z", "DUE:20260401T130000Z", "SUMMARY:outside")
	out, err := LimitRecurrenceSet(calOf(master, inside, outside), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	todos := mustParse(t, out).Comps("VTODO")
	if len(todos) != 2 || propVal(todos[1], "SUMMARY") != "inside" {
		t.Errorf("LimitRecurrenceSet:\n%s", out)
	}
}

func TestMatchFilterTodoAlarm(t *testing.T) {
	todoAlarms := func(start, end time.Time) *CompFilter {
		return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VTODO", Comps: []CompFilter{
			{Name: "VALARM", TimeRange: &TimeRange{Start: start, End: end}},
		}}}}
	}
	check := func(c *Calendar, ws ...window) {
		t.Helper()
		for _, w := range ws {
			got, err := c.MatchFilter(todoAlarms(w.start, w.end), MatchOptions{})
			if err != nil || got != w.want {
				t.Errorf("%s: MatchFilter = %v, %v; want %v", w.name, got, err, w.want)
			}
		}
	}
	// RFC 5545, section 3.8.6.3: START is DTSTART, END is DUE.
	due := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z",
		valarm("TRIGGER:-PT15M"), valarm("TRIGGER;RELATED=END:-PT5M")))
	check(due,
		window{"before the start", at(2026, 3, 10, 8, 45), at(2026, 3, 10, 8, 46), true},
		window{"before DUE", at(2026, 3, 10, 9, 55), at(2026, 3, 10, 9, 56), true},
		window{"neither", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 9, 30), false},
	)
	// Or DTSTART plus DURATION.
	dur := mustCal(t, vtodo("DTSTART:20260310T090000Z", "DURATION:PT2H", valarm("TRIGGER;RELATED=END:PT0S")))
	check(dur, window{"at the end", at(2026, 3, 10, 11, 0), at(2026, 3, 10, 11, 1), true})
	// A task with only DUE: END triggers off DUE; START has nothing to
	// trigger from.
	only := mustCal(t, vtodo("DUE:20260310T100000Z", valarm("TRIGGER;RELATED=END:-PT15M"), valarm("TRIGGER:-PT30M")))
	check(only,
		window{"before DUE", at(2026, 3, 10, 9, 45), at(2026, 3, 10, 9, 46), true},
		window{"START without DTSTART", at(2026, 3, 10, 9, 30), at(2026, 3, 10, 9, 31), false},
	)
	// Each instance of a repeating task triggers.
	weekly := pragueCal(t, vtodo("DTSTART;"+prague+":20260316T100000", "DUE;"+prague+":20260316T110000",
		"RRULE:FREQ=WEEKLY", valarm("TRIGGER;RELATED=END:-PT10M")))
	check(weekly,
		window{"a later instance", at(2026, 4, 6, 8, 50), at(2026, 4, 6, 8, 51), true},
		window{"a Tuesday", at(2026, 4, 7, 8, 50), at(2026, 4, 7, 8, 51), false},
	)
	// A task with neither DTSTART nor DUE has no relative triggers.
	none := mustCal(t, vtodo(valarm("TRIGGER:-PT15M")))
	check(none, window{"untimed", open, open, false})
}

// todoSamples are tasks of every row of the VTODO table, recurring and not.
var todoSamples = []string{
	vtodo("DTSTART:20260310T090000Z", "DURATION:PT1H"),
	vtodo("DTSTART:20260310T090000Z", "DURATION:PT0S", "RRULE:FREQ=DAILY;COUNT=5"),
	vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "RRULE:FREQ=DAILY", "EXDATE:20260311T090000Z"),
	vtodo("DTSTART:20260310T090000Z", "DUE:20260310T090000Z", "RRULE:FREQ=HOURLY;INTERVAL=7"),
	vtodo("DTSTART;VALUE=DATE:20260310", "RRULE:FREQ=WEEKLY"),
	vtodo("DTSTART;VALUE=DATE:20260310", "DUE;VALUE=DATE:20260311", "RDATE;VALUE=DATE:20260320"),
	vtodo("DUE:20260310T100000Z", "RRULE:FREQ=DAILY"),
	vtodo("CREATED:20260301T000000Z", "COMPLETED:20260305T000000Z"),
	vtodo("COMPLETED:20260305T000000Z"),
	vtodo("CREATED:20260301T000000Z"),
	vtodo("SUMMARY:x"),
	vtodo("DTSTART:20260310T090000Z", "DUE:20260310T100000Z", "RRULE:FREQ=DAILY") +
		vtodo("RECURRENCE-ID:20260312T090000Z", "DUE:20260312T120000Z"),
	vtodo("DTSTART:20260310T090000Z", "DURATION:PT2H", "RRULE:FREQ=DAILY") +
		vtodo("RECURRENCE-ID;RANGE=THISANDFUTURE:20260312T090000Z", "DTSTART:20260312T110000Z", "DUE:20260312T110000Z"),
}

// TestTodoFirstHitAgreesWithOccurrencesOf checks that MatchFilter's
// first-hit walk and the full expansion agree on every row, around each
// boundary of the table.
func TestTodoFirstHitAgreesWithOccurrencesOf(t *testing.T) {
	var points []time.Time
	for _, p := range []time.Time{at(2026, 3, 1, 0, 0), at(2026, 3, 5, 0, 0), at(2026, 3, 10, 0, 0),
		at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), at(2026, 3, 11, 0, 0), at(2026, 3, 12, 9, 0),
		at(2026, 3, 12, 11, 0), at(2026, 3, 12, 12, 0), at(2026, 3, 20, 0, 0)} {
		points = append(points, p.Add(-time.Minute), p, p.Add(time.Minute))
	}
	points = append(points, open)
	for i, data := range todoSamples {
		c := mustCal(t, data)
		for _, lo := range points {
			for _, hi := range points {
				if !lo.IsZero() && !hi.IsZero() && hi.Before(lo) {
					continue
				}
				win := Range{Start: lo, End: hi}
				hit, herr := c.occursIn(nil, nil, win, "VTODO")
				occs, oerr := c.OccurrencesOf(nil, nil, win, "VTODO")
				if (herr == nil && hit) != (oerr == nil && len(occs) > 0) {
					t.Fatalf("sample %d, [%s, %s): occursIn = %v, %v; OccurrencesOf = %s, %v",
						i, lo, hi, hit, herr, fmtOccs(occs), oerr)
				}
			}
		}
	}
}

// FuzzMatchFilterTodos checks that MatchFilter never panics on tasks, that
// widening a VTODO or VALARM range never loses a match, and that the
// first-hit walk agrees with OccurrencesOf.
func FuzzMatchFilterTodos(f *testing.F) {
	for _, s := range todoSamples {
		f.Add(string(calOf(s)), int64(0), int64(86400))
	}
	f.Add(string(calOf(pragueTZ, vtodo("DTSTART;"+prague+":20260328T100000", "DURATION:P1D",
		"RRULE:FREQ=DAILY", valarm("TRIGGER;RELATED=END:-P1D", "REPEAT:2", "DURATION:PT1H")))), int64(86400*17), int64(7200))
	f.Add(string(calOf(vtodo("DUE;VALUE=DATE:20261215", valarm("TRIGGER;RELATED=END:-PT15M")))), int64(86400*279), int64(86400))
	base := at(2026, 3, 1, 0, 0)
	f.Fuzz(func(t *testing.T, data string, offset, length int64) {
		c, err := Parse([]byte(data))
		if err != nil {
			return
		}
		offset %= 400 * 86400
		length = max(1, length%(30*86400))
		start := base.Add(time.Duration(offset) * time.Second)
		end := start.Add(time.Duration(length) * time.Second)
		alarmsOf := func(s, e time.Time) *CompFilter {
			return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VTODO", Comps: []CompFilter{
				{Name: "VALARM", TimeRange: &TimeRange{Start: s, End: e}},
			}}}}
		}
		for _, mk := range []func(s, e time.Time) *CompFilter{todosIn, alarmsOf} {
			narrow, err := c.MatchFilter(mk(start, end), MatchOptions{})
			if errors.Is(err, ErrMatchTooLarge) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			wide, err := c.MatchFilter(mk(start.Add(-time.Hour), end.Add(time.Hour)), MatchOptions{})
			if errors.Is(err, ErrMatchTooLarge) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if narrow && !wide {
				t.Errorf("matches [%s, %s) but not a wider range", start, end)
			}
		}
		win := Range{Start: start, End: end}
		hit, herr := c.occursIn(nil, nil, win, "VTODO")
		occs, oerr := c.OccurrencesOf(nil, nil, win, "VTODO")
		if (herr == nil && hit) != (oerr == nil && len(occs) > 0) {
			t.Errorf("occursIn = %v, %v; OccurrencesOf = %s, %v", hit, herr, fmtOccs(occs), oerr)
		}
	})
}
