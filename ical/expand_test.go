// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// calOf wraps blocks in a minimal VCALENDAR.
func calOf(blocks ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//x//y//EN\r\n" +
		strings.Join(blocks, "") + "END:VCALENDAR\r\n")
}

// dailyPrague is a daily 09:00-10:00 Prague event from 10 March 2026, while
// Prague is at +01:00, so each instance is 08:00-09:00 UTC.
var dailyPrague = []string{
	"DTSTART;" + prague + ":20260310T090000",
	"DTEND;" + prague + ":20260310T100000",
	"RRULE:FREQ=DAILY",
	"SUMMARY:Daily",
}

// fiveDays is 10 to 15 March 2026 in UTC.
var fiveDays = Range{Start: at(2026, 3, 10, 0, 0), End: at(2026, 3, 15, 0, 0)}

func mustParse(t *testing.T, data []byte) *Calendar {
	t.Helper()
	c, err := Parse(data)
	if err != nil {
		t.Fatalf("output does not parse: %v\n%s", err, data)
	}
	return c
}

func propVal(c *Component, name string) string {
	if p := c.Prop(name); p != nil {
		return p.Value
	}
	return ""
}

// checkExpanded checks the rules RFC 4791 section 9.6.5 sets for every
// returned component: no recurrence properties, no VTIMEZONE and no TZID.
// The properties of the VCALENDAR itself are not components and are copied
// as they are.
func checkExpanded(t *testing.T, c *Calendar) {
	t.Helper()
	if len(c.Comps("VTIMEZONE")) > 0 {
		t.Error("expanded data still has a VTIMEZONE")
	}
	var walk func(*Component)
	walk = func(comp *Component) {
		for _, p := range comp.Props {
			switch p.Name {
			case "RRULE", "RDATE", "EXDATE", "EXRULE":
				t.Errorf("%s still has %s", comp.Name, p.Name)
			}
			if _, ok := p.Params["TZID"]; ok {
				t.Errorf("%s %s still has a TZID", comp.Name, p.Name)
			}
		}
		for _, ch := range comp.Children {
			walk(ch)
		}
	}
	for _, ch := range c.Children {
		walk(ch)
	}
}

func TestExpandDailyEvent(t *testing.T) {
	out, err := Expand(calOf(pragueTZ, vevent(dailyPrague...)), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	checkExpanded(t, c)
	evs := c.Comps("VEVENT")
	if len(evs) != 5 {
		t.Fatalf("%d instances, want 5:\n%s", len(evs), out)
	}
	for i, ev := range evs {
		day := 10 + i
		start := stamp(at(2026, 3, day, 8, 0))
		if got := propVal(ev, "DTSTART"); got != start {
			t.Errorf("instance %d DTSTART = %q, want %q", i, got, start)
		}
		if got := propVal(ev, "DTEND"); got != stamp(at(2026, 3, day, 9, 0)) {
			t.Errorf("instance %d DTEND = %q", i, got)
		}
		if got := propVal(ev, "RECURRENCE-ID"); got != start {
			t.Errorf("instance %d RECURRENCE-ID = %q, want %q", i, got, start)
		}
		if propVal(ev, "UID") != "e1" || propVal(ev, "SUMMARY") != "Daily" {
			t.Errorf("instance %d lost the master's properties:\n%s", i, ev.Encode())
		}
	}
	if propVal(&c.Component, "PRODID") != "-//x//y//EN" {
		t.Error("calendar properties lost")
	}
}

func TestExpandKeepsOverride(t *testing.T) {
	override := vevent(
		"RECURRENCE-ID;"+prague+":20260312T090000",
		"DTSTART;"+prague+":20260312T140000",
		"DTEND;"+prague+":20260312T150000",
		"SUMMARY:Moved",
	)
	out, err := Expand(calOf(pragueTZ, vevent(dailyPrague...), override), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	checkExpanded(t, c)
	evs := c.Comps("VEVENT")
	if len(evs) != 5 {
		t.Fatalf("%d instances, want 5:\n%s", len(evs), out)
	}
	var moved *Component
	for _, ev := range evs {
		if propVal(ev, "RECURRENCE-ID") == stamp(at(2026, 3, 12, 8, 0)) {
			if moved != nil {
				t.Fatal("the overridden instance appears twice")
			}
			moved = ev
		}
	}
	if moved == nil {
		t.Fatalf("no instance for 12 March:\n%s", out)
	}
	if propVal(moved, "SUMMARY") != "Moved" || propVal(moved, "DTSTART") != stamp(at(2026, 3, 12, 13, 0)) ||
		propVal(moved, "DTEND") != stamp(at(2026, 3, 12, 14, 0)) {
		t.Errorf("12 March does not come from the override:\n%s", moved.Encode())
	}
}

func TestExpandAppliesExdate(t *testing.T) {
	master := vevent(append(slices.Clone(dailyPrague), "EXDATE;"+prague+":20260311T090000")...)
	out, err := Expand(calOf(pragueTZ, master), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	checkExpanded(t, c)
	var rids []string
	for _, ev := range c.Comps("VEVENT") {
		rids = append(rids, propVal(ev, "RECURRENCE-ID"))
	}
	want := []string{stamp(at(2026, 3, 10, 8, 0)), stamp(at(2026, 3, 12, 8, 0)),
		stamp(at(2026, 3, 13, 8, 0)), stamp(at(2026, 3, 14, 8, 0))}
	if !slices.Equal(rids, want) {
		t.Errorf("instances %v, want %v", rids, want)
	}
}

func TestExpandNonRecurringUnchanged(t *testing.T) {
	t.Run("UTC is returned byte for byte", func(t *testing.T) {
		in := calOf(vevent("DTSTART:20260311T080000Z", "DTEND:20260311T090000Z", "X-FOO;A=b:keep me"))
		out, err := Expand(in, nil, fiveDays)
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != string(in) {
			t.Errorf("data changed:\n%s", out)
		}
	})
	t.Run("outside the window is left out", func(t *testing.T) {
		for _, ev := range []string{
			vevent("DTSTART:20270311T080000Z"),
			vevent("DTSTART;"+prague+":20270311T090000", "DTEND;"+prague+":20270311T100000"),
		} {
			out, err := Expand(calOf(pragueTZ, ev), nil, fiveDays)
			if err != nil {
				t.Fatal(err)
			}
			c := mustParse(t, out)
			checkExpanded(t, c)
			if n := len(c.Comps("VEVENT")); n != 0 {
				t.Errorf("%d events outside the window:\n%s", n, out)
			}
			if propVal(&c.Component, "PRODID") != "-//x//y//EN" {
				t.Errorf("calendar properties lost:\n%s", out)
			}
		}
	})
	t.Run("ending at the window start is left out", func(t *testing.T) {
		out, err := Expand(calOf(vevent("DTSTART:20260309T230000Z", "DTEND:20260310T000000Z")), nil, fiveDays)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(mustParse(t, out).Comps("VEVENT")); n != 0 {
			t.Errorf("%d events, want none:\n%s", n, out)
		}
	})
	t.Run("local time becomes UTC", func(t *testing.T) {
		in := calOf(pragueTZ, vevent("DTSTART;"+prague+":20260311T090000", "DTEND;"+prague+":20260311T100000"))
		out, err := Expand(in, nil, fiveDays)
		if err != nil {
			t.Fatal(err)
		}
		c := mustParse(t, out)
		checkExpanded(t, c)
		evs := c.Comps("VEVENT")
		if len(evs) != 1 {
			t.Fatalf("%d events:\n%s", len(evs), out)
		}
		if propVal(evs[0], "DTSTART") != "20260311T080000Z" || propVal(evs[0], "DTEND") != "20260311T090000Z" {
			t.Errorf("times not in UTC:\n%s", out)
		}
		if evs[0].Prop("RECURRENCE-ID") != nil {
			t.Error("a single event got a RECURRENCE-ID")
		}
	})
}

func TestExpandAllDayKeepsDates(t *testing.T) {
	in := calOf(vevent("DTSTART;VALUE=DATE:20260310", "DTEND;VALUE=DATE:20260311", "RRULE:FREQ=DAILY;COUNT=3"))
	out, err := Expand(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	checkExpanded(t, c)
	evs := c.Comps("VEVENT")
	if len(evs) != 3 {
		t.Fatalf("%d instances, want 3:\n%s", len(evs), out)
	}
	for i, ev := range evs {
		day := "2026031" + string(rune('0'+i))
		next := "2026031" + string(rune('1'+i))
		if p := ev.Prop("DTSTART"); p.Value != day || p.Params["VALUE"][0] != "DATE" {
			t.Errorf("instance %d DTSTART = %+v", i, *p)
		}
		if p := ev.Prop("DTEND"); p.Value != next {
			t.Errorf("instance %d DTEND = %+v", i, *p)
		}
		if p := ev.Prop("RECURRENCE-ID"); p == nil || p.Value != day || p.Params["VALUE"][0] != "DATE" {
			t.Errorf("instance %d RECURRENCE-ID = %v", i, p)
		}
	}
}

func TestExpandFloatingStaysFloating(t *testing.T) {
	in := calOf(vevent("DTSTART:20260310T090000", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=2"))
	out, err := Expand(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	evs := mustParse(t, out).Comps("VEVENT")
	if len(evs) != 2 {
		t.Fatalf("%d instances:\n%s", len(evs), out)
	}
	if propVal(evs[1], "DTSTART") != "20260311T090000" || propVal(evs[1], "RECURRENCE-ID") != "20260311T090000" ||
		propVal(evs[1], "DURATION") != "PT1H" {
		t.Errorf("floating instance:\n%s", evs[1].Encode())
	}
}

func TestExpandBadRecurrence(t *testing.T) {
	in := calOf(vevent("DTSTART:20260310T090000Z", "RRULE:FREQ=SOMETIMES"))
	if _, err := Expand(in, nil, fiveDays); !errors.Is(err, ErrRecurrence) {
		t.Errorf("err = %v, want ErrRecurrence", err)
	}
	if _, err := Expand([]byte("garbage"), nil, fiveDays); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

func TestExpandTooLarge(t *testing.T) {
	big := "DESCRIPTION:" + strings.Repeat("x", 100_000)
	in := calOf(vevent("DTSTART:20260101T090000Z", "RRULE:FREQ=DAILY", big))
	_, err := Expand(in, nil, Range{Start: at(2026, 1, 1, 0, 0), End: at(2027, 1, 1, 0, 0)})
	if !errors.Is(err, ErrExpandTooLarge) {
		t.Errorf("err = %v, want ErrExpandTooLarge", err)
	}
}

// TestExpandTooManyLines checks that Expand does not write more lines than
// Parse reads back: 10,000 instances of a short event with many properties
// fit in 16 MiB but not in 100,000 lines.
func TestExpandTooManyLines(t *testing.T) {
	lines := []string{"DTSTART:20000101T090000Z", "RRULE:FREQ=DAILY"}
	for i := range 10 {
		lines = append(lines, fmt.Sprintf("X-P%d:%d", i, i))
	}
	_, err := Expand(calOf(vevent(lines...)), nil, Range{Start: at(2000, 1, 1, 0, 0), End: at(2040, 1, 1, 0, 0)})
	if !errors.Is(err, ErrExpandTooLarge) {
		t.Errorf("err = %v, want ErrExpandTooLarge", err)
	}
}

// overrideAt is an override of the daily Prague event that moves the
// instance of day to the given local start, lasting an hour.
func overrideAt(ridDay, startDay, startHour int, summary string) string {
	two := func(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }
	return vevent(
		"RECURRENCE-ID;"+prague+":202603"+two(ridDay)+"T090000",
		"DTSTART;"+prague+":202603"+two(startDay)+"T"+two(startHour)+"0000",
		"DTEND;"+prague+":202603"+two(startDay)+"T"+two(startHour+1)+"0000",
		"SUMMARY:"+summary,
	)
}

func TestLimitRecurrenceSetDropsOutsideOverrides(t *testing.T) {
	in := calOf(pragueTZ, vevent(dailyPrague...),
		overrideAt(12, 12, 14, "inside"),
		overrideAt(20, 20, 14, "outside"),
		overrideAt(25, 13, 14, "moved in"),
		overrideAt(14, 28, 14, "moved out"),
	)
	out, err := LimitRecurrenceSet(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	if len(c.Comps("VTIMEZONE")) != 1 {
		t.Error("the VTIMEZONE was dropped")
	}
	var got []string
	for _, ev := range c.Comps("VEVENT") {
		got = append(got, propVal(ev, "SUMMARY"))
	}
	want := []string{"Daily", "inside", "moved in", "moved out"}
	if !slices.Equal(got, want) {
		t.Errorf("components %v, want %v", got, want)
	}
	if c.Comps("VEVENT")[0].Prop("RRULE") == nil {
		t.Error("the master lost its RRULE")
	}
}

func TestLimitRecurrenceSetKeepsRange(t *testing.T) {
	rangeOverride := vevent(
		"RECURRENCE-ID;RANGE=THISANDFUTURE;"+prague+":20260301T090000",
		"DTSTART;"+prague+":20260301T100000",
		"DTEND;"+prague+":20260301T110000",
		"SUMMARY:from now on",
	)
	in := calOf(pragueTZ, vevent(dailyPrague...), rangeOverride)
	out, err := LimitRecurrenceSet(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("a THISANDFUTURE override before the window was dropped:\n%s", out)
	}
	// One that starts after the window cannot affect it.
	late := strings.ReplaceAll(rangeOverride, "202603", "202604")
	out, err = LimitRecurrenceSet(calOf(pragueTZ, vevent(dailyPrague...), late), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(mustParse(t, out).Comps("VEVENT")); n != 1 {
		t.Errorf("%d components, want the master alone", n)
	}
}

func TestLimitRecurrenceSetUnchangedWhenNothingDropped(t *testing.T) {
	in := calOf(pragueTZ, vevent(dailyPrague...), overrideAt(12, 12, 14, "inside"))
	out, err := LimitRecurrenceSet(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("data changed:\n%s", out)
	}
	if _, err := LimitRecurrenceSet(calOf(vevent("RECURRENCE-ID:bogus")), nil, fiveDays); !errors.Is(err, ErrRecurrence) {
		t.Errorf("err = %v, want ErrRecurrence", err)
	}
}

// TestExpandKeepsGroupedLines checks that a content line with a group,
// which is not the property of the same name (RFC 5545, section 3.1), is
// copied as it is and does not drive the recurrence.
func TestExpandKeepsGroupedLines(t *testing.T) {
	in := calOf(vevent("DTSTART:20260310T090000Z", "DTEND:20260310T100000Z", "RRULE:FREQ=DAILY;COUNT=2",
		"X.END:VEVENT", "FOO.DTSTART:20260312T090000Z", "FOO.RRULE:FREQ=HOURLY"))
	out, err := Expand(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	evs := mustParse(t, out).Comps("VEVENT")
	if len(evs) != 2 {
		t.Fatalf("%d instances, want 2:\n%s", len(evs), out)
	}
	for _, ev := range evs {
		for _, want := range []string{"X.END:VEVENT", "FOO.DTSTART:20260312T090000Z", "FOO.RRULE:FREQ=HOURLY"} {
			if !strings.Contains(string(ev.Encode()), want+"\r\n") {
				t.Errorf("instance lost %q:\n%s", want, ev.Encode())
			}
		}
	}
	lim, err := LimitRecurrenceSet(in, nil, fiveDays)
	if err != nil || string(lim) != string(in) {
		t.Errorf("LimitRecurrenceSet = %q, %v", lim, err)
	}
}

// FuzzExpand checks that Expand and LimitRecurrenceSet never panic, and that
// what Expand returns parses and keeps to RFC 4791, section 9.6.5, whenever
// it had something to change.
func FuzzExpand(f *testing.F) {
	f.Add(string(calOf(pragueTZ, vevent(dailyPrague...), overrideAt(12, 12, 14, "x"))))
	f.Add(string(calOf(vevent("DTSTART;VALUE=DATE:20260310", "RDATE;"+prague+":20260311T090000,20260312T090000/PT1H"))))
	f.Add(string(calOf(vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260311T090000Z"))))
	f.Add(string(calOf(vevent("DTSTART;"+prague+":20260310T070000", "X.END:VEVENT"))))
	f.Add("BEGIN:VCALENDAR\nRRULE:\nBEGIN:VEVENT\nRECURRENCE-ID:00000110\nEND:VEVENT\nEND:VCALENDAR")
	f.Add(string(calOf(vevent("DTSTART:20260310T090000Z", "RRULE:FREQ=DAILY"),
		vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260312T090000Z", "DTSTART:20260312T110000Z"))))
	f.Add(string(calOf(pragueTZ, vtodo("DTSTART;"+prague+":20260310T090000", "DUE;"+prague+":20260310T100000", "RRULE:FREQ=DAILY"),
		vtodo("RECURRENCE-ID;RANGE=THISANDFUTURE;"+prague+":20260312T090000", "DUE;"+prague+":20260312T120000"))))
	f.Add(string(calOf(vtodo("DUE:20260311T100000Z", "RRULE:FREQ=DAILY", "COMPLETED:20260312T000000Z"))))
	f.Add(string(calOf(vtodo("CREATED:20260301T000000Z"), vtodo("RECURRENCE-ID:20260311T090000Z"))))
	f.Fuzz(func(t *testing.T, data string) {
		out, err := Expand([]byte(data), nil, fiveDays)
		if err == nil && out != nil && isRecurringData(data) {
			checkExpanded(t, mustParse(t, out))
		}
		_, _ = LimitRecurrenceSet([]byte(data), nil, fiveDays)
	})
}

// isRecurringData reports whether data parses and holds a recurring VEVENT
// or VTODO, and not both: Expand leaves the other kind as it is.
func isRecurringData(data string) bool {
	c, err := Parse([]byte(data))
	if err != nil || len(c.Comps("VEVENT")) > 0 && len(c.Comps("VTODO")) > 0 {
		return false
	}
	comp, ok := expandedComponent(c)
	return ok && isRecurring(c, comp)
}

// dailyUTC is a daily 09:00-10:00 UTC event from 10 March 2026.
var dailyUTC = vevent("DTSTART:20260310T090000Z", "DTEND:20260310T100000Z", "RRULE:FREQ=DAILY", "SUMMARY:Daily")

// thisAndFuture overrides the instance of the given day and all later ones
// (RFC 5545, section 3.8.4.4), moving it to the given UTC times.
func thisAndFuture(ridDay int, start, end, summary string) string {
	return vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:202603"+two(ridDay)+"T090000Z",
		"DTSTART:"+start, "DTEND:"+end, "SUMMARY:"+summary)
}

func two(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

// taf returns an occurrence taken from an override.
func taf(rid, start, end time.Time) Occurrence {
	return Occurrence{Start: start, End: end, RecurrenceID: rid, Override: true}
}

func TestOccurrencesThisAndFuture(t *testing.T) {
	d := func(day, h, m int) time.Time { return at(2026, 3, day, h, m) }
	plain := func(day int) Occurrence { return occ(d(day, 9, 0), d(day, 10, 0)) }
	moved := func(day int) Occurrence { return taf(d(day, 9, 0), d(day, 11, 0), d(day, 13, 0)) }
	first := thisAndFuture(12, "20260312T110000Z", "20260312T130000Z", "Later")
	week := Range{Start: d(10, 0, 0), End: d(17, 0, 0)}
	tests := []struct {
		name   string
		events []string
		win    Range
		want   []Occurrence
	}{
		{
			name:   "later instances move and take the new length",
			events: []string{dailyUTC, first},
			win:    week,
			want:   []Occurrence{plain(10), plain(11), moved(12), moved(13), moved(14), moved(15), moved(16)},
		},
		{
			name: "a second THISANDFUTURE takes over from its instance",
			events: []string{dailyUTC, first,
				thisAndFuture(14, "20260314T080000Z", "20260314T083000Z", "Early")},
			win: week,
			want: []Occurrence{plain(10), plain(11), moved(12), moved(13),
				taf(d(14, 9, 0), d(14, 8, 0), d(14, 8, 30)), taf(d(15, 9, 0), d(15, 8, 0), d(15, 8, 30)),
				taf(d(16, 9, 0), d(16, 8, 0), d(16, 8, 30))},
		},
		{
			name: "a single override after it is not moved again",
			events: []string{dailyUTC, first,
				vevent("RECURRENCE-ID:20260313T090000Z", "DTSTART:20260313T150000Z", "DTEND:20260313T160000Z")},
			win: week,
			want: []Occurrence{plain(10), plain(11), moved(12),
				taf(d(13, 9, 0), d(13, 15, 0), d(13, 16, 0)), moved(14), moved(15), moved(16)},
		},
		{
			name:   "an instance moved into the window",
			events: []string{dailyUTC, first},
			win:    Range{Start: d(13, 12, 0), End: d(13, 12, 30)},
			want:   []Occurrence{moved(13)},
		},
		{
			name:   "an instance moved out of the window",
			events: []string{dailyUTC, first},
			win:    Range{Start: d(13, 9, 0), End: d(13, 9, 30)},
			want:   nil,
		},
		{
			name: "an earlier move",
			events: []string{dailyUTC,
				thisAndFuture(12, "20260311T210000Z", "20260311T220000Z", "Eve")},
			win:  Range{Start: d(13, 20, 0), End: d(14, 0, 0)},
			want: []Occurrence{taf(d(14, 9, 0), d(13, 21, 0), d(13, 22, 0))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := mustParse(t, calOf(tt.events...))
			got, err := c.Occurrences(nil, nil, tt.win)
			if err != nil {
				t.Fatal(err)
			}
			if !sameOccs(got, tt.want) {
				t.Errorf("got%s\nwant%s", fmtOccs(got), fmtOccs(tt.want))
			}
			ok, err := c.Matches(&CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT",
				TimeRange: &TimeRange{Start: tt.win.Start, End: tt.win.End}}}}, nil)
			if err != nil || ok != (len(tt.want) > 0) {
				t.Errorf("Matches = %v, %v; want %v", ok, err, len(tt.want) > 0)
			}
		})
	}
}

func TestExpandThisAndFuture(t *testing.T) {
	in := calOf(dailyUTC, thisAndFuture(12, "20260312T110000Z", "20260312T130000Z", "Later"))
	out, err := Expand(in, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, out)
	checkExpanded(t, c)
	evs := c.Comps("VEVENT")
	if len(evs) != 5 {
		t.Fatalf("%d instances, want 5:\n%s", len(evs), out)
	}
	for i, ev := range evs {
		day := 10 + i
		rid := stamp(at(2026, 3, day, 9, 0))
		summary, start, end := "Daily", rid, stamp(at(2026, 3, day, 10, 0))
		if day >= 12 {
			summary, start, end = "Later", stamp(at(2026, 3, day, 11, 0)), stamp(at(2026, 3, day, 13, 0))
		}
		if propVal(ev, "SUMMARY") != summary || propVal(ev, "DTSTART") != start ||
			propVal(ev, "DTEND") != end || propVal(ev, "RECURRENCE-ID") != rid {
			t.Errorf("instance %d:\n%s", i, ev.Encode())
		}
		if p := ev.Prop("RECURRENCE-ID"); p.Params["RANGE"] != nil {
			t.Errorf("instance %d keeps RANGE", i)
		}
	}
}

func TestLimitRecurrenceSetSupersededThisAndFuture(t *testing.T) {
	early := vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260301T090000Z", "DTSTART:20260301T100000Z",
		"DTEND:20260301T110000Z", "SUMMARY:first")
	later := vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260305T090000Z", "DTSTART:20260305T120000Z",
		"DTEND:20260305T130000Z", "SUMMARY:second")
	master := vevent("DTSTART:20260301T090000Z", "DTEND:20260301T100000Z", "RRULE:FREQ=DAILY", "SUMMARY:Daily")
	out, err := LimitRecurrenceSet(calOf(master, early, later), nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range mustParse(t, out).Comps("VEVENT") {
		got = append(got, propVal(ev, "SUMMARY"))
	}
	if want := []string{"Daily", "second"}; !slices.Equal(got, want) {
		t.Errorf("components %v, want %v", got, want)
	}
}

// pragueDaily10 is a daily 10:00 Prague event from 20 March 2026; clocks
// go forward on 29 March, so 10:00 is 09:00 UTC before and 08:00 after.
var pragueDaily10 = vevent("DTSTART;"+prague+":20260320T100000", "DTEND;"+prague+":20260320T110000",
	"RRULE:FREQ=DAILY", "SUMMARY:Daily")

// pragueTAF moves the instance of 27 March and all later ones to the
// given local day and time, for an hour.
func pragueTAF(day, hour int) string {
	return vevent("RECURRENCE-ID;RANGE=THISANDFUTURE;"+prague+":20260327T100000",
		"DTSTART;"+prague+":202603"+two(day)+"T"+two(hour)+"0000",
		"DTEND;"+prague+":202603"+two(day)+"T"+two(hour+1)+"0000", "SUMMARY:Moved")
}

// TestThisAndFutureShiftIsNominal checks that the time difference of a
// THISANDFUTURE override is applied in local time (RFC 5545, sections
// 3.3.10 and 3.3.6), so the moved series keeps its wall-clock time across
// a change of offset.
func TestThisAndFutureShiftIsNominal(t *testing.T) {
	c := mustParse(t, calOf(pragueTZ, pragueDaily10, pragueTAF(30, 10)))
	got, err := c.Occurrences(nil, nil, Range{Start: at(2026, 4, 2, 0, 0), End: at(2026, 4, 3, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	// RECURRENCE-ID 30 March 10:00 CEST, moved three days, at 10:00 CEST.
	want := []Occurrence{taf(at(2026, 3, 30, 8, 0), at(2026, 4, 2, 8, 0), at(2026, 4, 2, 9, 0))}
	if !sameOccs(got, want) {
		t.Errorf("got%s\nwant%s", fmtOccs(got), fmtOccs(want))
	}
}

func TestThisAndFutureAllDayFloating(t *testing.T) {
	berlin := needZone(t, "Europe/Berlin")
	c := mustParse(t, calOf(
		vevent("DTSTART;VALUE=DATE:20260320", "DTEND;VALUE=DATE:20260321", "RRULE:FREQ=DAILY"),
		vevent("RECURRENCE-ID;RANGE=THISANDFUTURE;VALUE=DATE:20260327",
			"DTSTART;VALUE=DATE:20260330", "DTEND;VALUE=DATE:20260331"),
	))
	got, err := c.Occurrences(nil, berlin, Range{Start: at(2026, 4, 1, 23, 0), End: at(2026, 4, 2, 1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	// RECURRENCE-ID 30 March, moved to 2 April: midnight to midnight in
	// Berlin, 22:00 UTC, not 23:00.
	want := []Occurrence{taf(at(2026, 3, 29, 22, 0), at(2026, 4, 1, 22, 0), at(2026, 4, 2, 22, 0))}
	if !sameOccs(got, want) {
		t.Errorf("got%s\nwant%s", fmtOccs(got), fmtOccs(want))
	}
}

func TestLimitRecurrenceSetNominalShift(t *testing.T) {
	// 27 March 10:00 CET moves to 30 March 14:00 CEST. The instance of 31
	// March moves to 3 April 14:00 CEST, 12:00 UTC; no instance is in the
	// window at its original time.
	in := calOf(pragueTZ, pragueDaily10, pragueTAF(30, 14))
	out, err := LimitRecurrenceSet(in, nil, Range{Start: at(2026, 4, 3, 12, 0), End: at(2026, 4, 3, 12, 30)})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("the THISANDFUTURE override was dropped:\n%s", out)
	}
}

func TestThisAndFutureTooFar(t *testing.T) {
	for _, start := range []string{"24260312T090000Z", "16260312T090000Z"} {
		in := calOf(dailyUTC, vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260312T090000Z", "DTSTART:"+start))
		c := mustParse(t, in)
		if _, err := c.Occurrences(nil, nil, fiveDays); !errors.Is(err, ErrRecurrence) {
			t.Errorf("%s: Occurrences err = %v, want ErrRecurrence", start, err)
		}
		if _, err := Expand(in, nil, fiveDays); !errors.Is(err, ErrRecurrence) {
			t.Errorf("%s: Expand err = %v, want ErrRecurrence", start, err)
		}
	}
	// A single-instance override may still move that far.
	in := calOf(dailyUTC, vevent("RECURRENCE-ID:20260312T090000Z", "DTSTART:24260312T090000Z"))
	if _, err := mustParse(t, in).Occurrences(nil, nil, fiveDays); err != nil {
		t.Errorf("single override: %v", err)
	}
}

func TestExpandWithoutDTSTARTHasNoInstances(t *testing.T) {
	for _, ev := range []string{
		vevent("SUMMARY:no start"),
		vevent("RRULE:FREQ=DAILY"),
	} {
		in := calOf(ev)
		out, err := Expand(in, nil, fiveDays)
		if err != nil {
			t.Fatal(err)
		}
		c := mustParse(t, out)
		if n := len(c.Comps("VEVENT")); n != 0 {
			t.Errorf("%d events:\n%s", n, out)
		}
		ok, err := mustParse(t, in).Matches(&CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT",
			TimeRange: &TimeRange{Start: fiveDays.Start, End: fiveDays.End}}}}, nil)
		if err != nil || ok {
			t.Errorf("Matches = %v, %v", ok, err)
		}
	}
}

// TestDurationDaysAreNominal checks that the days and weeks of a DURATION
// are counted on the wall clock of DTSTART's zone, and hours, minutes and
// seconds as exact time after them (RFC 5545, sections 3.3.6 and 3.8.5.3),
// while DTEND and UTC values keep an exact length.
func TestDurationDaysAreNominal(t *testing.T) {
	// Prague moves its clocks forward on 29 March 2026: noon is 11:00 UTC
	// before and 10:00 UTC after.
	win := Range{Start: at(2026, 3, 20, 0, 0), End: at(2026, 4, 10, 0, 0)}
	tests := []struct {
		name   string
		events []string
		want   []Occurrence
	}{
		{
			name:   "P1D across the change lasts 23 hours",
			events: []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:P1D", "RRULE:FREQ=DAILY;COUNT=2")},
			want: []Occurrence{occ(at(2026, 3, 28, 11, 0), at(2026, 3, 29, 10, 0)),
				occ(at(2026, 3, 29, 10, 0), at(2026, 3, 30, 10, 0))},
		},
		{
			name:   "P1W ends at the same local time",
			events: []string{vevent("DTSTART;"+prague+":20260325T120000", "DURATION:P1W")},
			want:   []Occurrence{{Start: at(2026, 3, 25, 11, 0), End: at(2026, 4, 1, 10, 0)}},
		},
		{
			name:   "P1DT2H adds the day first",
			events: []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:P1DT2H")},
			want:   []Occurrence{{Start: at(2026, 3, 28, 11, 0), End: at(2026, 3, 29, 12, 0)}},
		},
		{
			name:   "PT24H is exact",
			events: []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:PT24H")},
			want:   []Occurrence{{Start: at(2026, 3, 28, 11, 0), End: at(2026, 3, 29, 11, 0)}},
		},
		{
			name:   "UTC P1D is 24 hours",
			events: []string{vevent("DTSTART:20260328T110000Z", "DURATION:P1D")},
			want:   []Occurrence{{Start: at(2026, 3, 28, 11, 0), End: at(2026, 3, 29, 11, 0)}},
		},
		{
			name: "DTEND gives every instance the same exact length",
			events: []string{vevent("DTSTART;"+prague+":20260328T120000", "DTEND;"+prague+":20260329T120000",
				"RRULE:FREQ=DAILY;COUNT=2")},
			want: []Occurrence{occ(at(2026, 3, 28, 11, 0), at(2026, 3, 29, 10, 0)),
				occ(at(2026, 3, 29, 10, 0), at(2026, 3, 30, 9, 0))},
		},
		{
			name: "an override with P1D",
			events: []string{vevent("DTSTART:20260327T110000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=1"),
				vevent("RECURRENCE-ID:20260327T110000Z", "DTSTART;"+prague+":20260328T120000", "DURATION:P1D")},
			want: []Occurrence{taf(at(2026, 3, 27, 11, 0), at(2026, 3, 28, 11, 0), at(2026, 3, 29, 10, 0))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mustParse(t, calOf(append([]string{pragueTZ}, tt.events...)...)).Occurrences(nil, nil, win)
			if err != nil {
				t.Fatal(err)
			}
			if !sameOccs(got, tt.want) {
				t.Errorf("got%s\nwant%s", fmtOccs(got), fmtOccs(tt.want))
			}
		})
	}
	// Matches sees the nominal end: the event is over at 10:00 UTC.
	c := mustParse(t, calOf(pragueTZ, vevent("DTSTART;"+prague+":20260328T120000", "DURATION:P1D")))
	ok, err := c.Matches(&CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT",
		TimeRange: &TimeRange{Start: at(2026, 3, 29, 10, 30), End: at(2026, 3, 29, 11, 0)}}}}, nil)
	if err != nil || ok {
		t.Errorf("Matches after the nominal end = %v, %v", ok, err)
	}
}

// TestExpandDurationMatchesOccurrences checks that an expanded instance
// read on its own, with its DTSTART now in UTC, ends where Occurrences says
// it does: a nominal DURATION of days in the old zone is written as the
// exact length.
func TestExpandDurationMatchesOccurrences(t *testing.T) {
	win := Range{Start: at(2026, 3, 20, 0, 0), End: at(2026, 4, 10, 0, 0)}
	tests := []struct {
		name     string
		events   []string
		duration []string // the DURATION each instance should have
	}{
		{
			name:     "P1D across the change",
			events:   []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:P1D", "RRULE:FREQ=DAILY;COUNT=2")},
			duration: []string{"PT23H", "PT24H"},
		},
		{
			name:     "a single event",
			events:   []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:P1DT30M")},
			duration: []string{"PT23H30M"},
		},
		{
			name: "an override",
			events: []string{vevent("DTSTART:20260327T110000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=1"),
				vevent("RECURRENCE-ID:20260327T110000Z", "DTSTART;"+prague+":20260328T120000", "DURATION:P1D")},
			duration: []string{"PT23H"},
		},
		{
			name: "a THISANDFUTURE copy",
			events: []string{vevent("DTSTART;"+prague+":20260326T120000", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=3"),
				vevent("RECURRENCE-ID;RANGE=THISANDFUTURE;"+prague+":20260327T120000",
					"DTSTART;"+prague+":20260327T120000", "DURATION:P1D")},
			duration: []string{"PT1H", "PT24H", "PT23H"},
		},
		{
			name:     "UTC keeps its DURATION",
			events:   []string{vevent("DTSTART:20260328T110000Z", "DURATION:P1D")},
			duration: []string{"P1D"},
		},
		{
			name:     "floating keeps its DURATION",
			events:   []string{vevent("DTSTART:20260328T120000", "DURATION:P1D")},
			duration: []string{"P1D"},
		},
		{
			name:     "an exact DURATION is kept",
			events:   []string{vevent("DTSTART;"+prague+":20260328T120000", "DURATION:PT24H")},
			duration: []string{"PT24H"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := calOf(append([]string{pragueTZ}, tt.events...)...)
			occs, err := mustParse(t, in).Occurrences(nil, nil, win)
			if err != nil {
				t.Fatal(err)
			}
			out, err := Expand(in, nil, win)
			if err != nil {
				t.Fatal(err)
			}
			evs := mustParse(t, out).Comps("VEVENT")
			if len(evs) != len(occs) || len(evs) != len(tt.duration) {
				t.Fatalf("%d instances, %d occurrences:\n%s", len(evs), len(occs), out)
			}
			for i, ev := range evs {
				if got := propVal(ev, "DURATION"); got != tt.duration[i] {
					t.Errorf("instance %d DURATION = %q, want %q", i, got, tt.duration[i])
				}
				// Read on its own, as a client would.
				alone, err := mustParse(t, calOf(string(ev.Encode()))).Occurrences(nil, nil, Range{})
				if err != nil || len(alone) != 1 {
					t.Fatalf("instance %d alone: %v %v", i, alone, err)
				}
				if !alone[0].Start.Equal(occs[i].Start) || !alone[0].End.Equal(occs[i].End) {
					t.Errorf("instance %d reads as%s\nwant%s", i, fmtOccs(alone), fmtOccs(occs[i:i+1]))
				}
			}
		})
	}
}

// TestExpandAlarmsMatchStored checks that the alarms of an expanded
// instance trigger when the stored ones do. A relative TRIGGER with days
// is nominal in the zone of the time it refers to (RFC 5545, section
// 3.3.6), so once that time is written in UTC it is rewritten as its exact
// offset.
func TestExpandAlarmsMatchStored(t *testing.T) {
	win := Range{Start: at(2026, 3, 20, 0, 0), End: at(2026, 4, 10, 0, 0)}
	daily := []string{"DTSTART;" + prague + ":20260329T100000", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=3"}
	tests := []struct {
		name    string
		events  []string
		trigger []string // the TRIGGER values of the expanded instances
	}{
		{"one day before, across the change", []string{vevent(append(slices.Clone(daily), valarm("TRIGGER:-P1D"))...)},
			[]string{"-PT23H", "-PT24H", "-PT24H"}},
		{"a week before", []string{vevent(append(slices.Clone(daily), valarm("TRIGGER:-P1W"))...)},
			[]string{"-PT167H", "-PT167H", "-PT167H"}},
		{"days then hours", []string{vevent(append(slices.Clone(daily), valarm("TRIGGER:-P1DT2H"))...)},
			[]string{"-PT25H", "-PT26H", "-PT26H"}},
		{"related to the end", []string{vevent("DTSTART;"+prague+":20260328T100000", "DTEND;"+prague+":20260329T100000",
			valarm("TRIGGER;RELATED=END:-P1D"))}, []string{"-PT23H"}},
		{"after the start", []string{vevent("DTSTART;"+prague+":20260328T100000", "DURATION:PT1H",
			valarm("TRIGGER:P1D"))}, []string{"PT23H"}},
		{"exact triggers are kept", []string{vevent(append(slices.Clone(daily), valarm("TRIGGER:-PT15M"))...)},
			[]string{"-PT15M", "-PT15M", "-PT15M"}},
		{"UTC keeps its trigger", []string{vevent("DTSTART:20260329T080000Z", valarm("TRIGGER:-P1D"))}, []string{"-P1D"}},
		{"floating keeps its trigger", []string{vevent("DTSTART:20260329T100000", valarm("TRIGGER:-P1D"))}, []string{"-P1D"}},
		{"an override's alarm", []string{vevent(append(slices.Clone(daily), valarm("TRIGGER:-PT15M"))...),
			vevent("RECURRENCE-ID;"+prague+":20260330T100000", "DTSTART;"+prague+":20260330T120000", "DURATION:PT1H",
				valarm("TRIGGER:-P2D"))}, []string{"-PT15M", "-PT47H", "-PT15M"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := calOf(append([]string{pragueTZ}, tt.events...)...)
			out, err := Expand(data, nil, win)
			if err != nil {
				t.Fatal(err)
			}
			stored, expanded := mustParse(t, data), mustParse(t, out)
			var got []string
			for _, ev := range expanded.Comps("VEVENT") {
				for _, a := range ev.Comps("VALARM") {
					got = append(got, a.Prop("TRIGGER").Value)
				}
			}
			if !slices.Equal(got, tt.trigger) {
				t.Errorf("TRIGGERs = %v, want %v\n%s", got, tt.trigger, out)
			}
			for h := win.Start; h.Before(win.End); h = h.Add(time.Hour) {
				f := alarmsIn(h, h.Add(time.Hour))
				want, err1 := stored.MatchFilter(f, MatchOptions{})
				got, err2 := expanded.MatchFilter(f, MatchOptions{})
				if err1 != nil || err2 != nil || got != want {
					t.Fatalf("hour %s: expanded %v, %v; stored %v, %v", h.Format(time.RFC3339), got, err2, want, err1)
				}
			}
		})
	}
}

// TestLimitRecurrenceSetMasterWithoutStart checks that a master without
// DTSTART, which has no instances, leaves each override to be decided on
// its own times instead of failing.
func TestLimitRecurrenceSetMasterWithoutStart(t *testing.T) {
	data := calOf(vevent("SUMMARY:legacy", "RRULE:FREQ=DAILY"),
		vevent("RECURRENCE-ID:20260311T090000Z", "DTSTART:20260311T100000Z", "SUMMARY:in"),
		vevent("RECURRENCE-ID:20260401T090000Z", "DTSTART:20260401T100000Z", "SUMMARY:out"))
	out, err := LimitRecurrenceSet(data, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out); !strings.Contains(s, "SUMMARY:legacy") || !strings.Contains(s, "SUMMARY:in") || strings.Contains(s, "SUMMARY:out") {
		t.Errorf("result:\n%s", out)
	}
}

// TestExpandSecondMasterLeftOut checks that a second master is left out
// even when the object does not recur and needs no conversion, as when it
// does.
func TestExpandSecondMasterLeftOut(t *testing.T) {
	data := calOf(vevent("DTSTART:20260311T090000Z", "SUMMARY:one"), vevent("DTSTART:20260311T100000Z", "SUMMARY:two"))
	out, err := Expand(data, nil, fiveDays)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out); !strings.Contains(s, "SUMMARY:one") || strings.Contains(s, "SUMMARY:two") {
		t.Errorf("result:\n%s", out)
	}
}
