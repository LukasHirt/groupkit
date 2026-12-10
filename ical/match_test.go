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

// valarm builds a VALARM block from content lines.
func valarm(lines ...string) string {
	return "BEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:Reminder\r\n" +
		strings.Join(lines, "\r\n") + "\r\nEND:VALARM"
}

// alarmsIn builds a VCALENDAR filter for a VEVENT with a VALARM that
// triggers in [start, end).
func alarmsIn(start, end time.Time) *CompFilter {
	return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT", Comps: []CompFilter{
		{Name: "VALARM", TimeRange: &TimeRange{Start: start, End: end}},
	}}}}
}

// window is a named time range and whether an alarm should trigger in it.
type window struct {
	name       string
	start, end time.Time
	want       bool
}

// checkAlarms runs MatchFilter with alarmsIn for each window.
func checkAlarms(t *testing.T, c *Calendar, opts MatchOptions, ws ...window) {
	t.Helper()
	for _, w := range ws {
		got, err := c.MatchFilter(alarmsIn(w.start, w.end), opts)
		if err != nil {
			t.Fatalf("%s: MatchFilter: %v", w.name, err)
		}
		if got != w.want {
			t.Errorf("%s: MatchFilter = %v, want %v", w.name, got, w.want)
		}
	}
}

func min1(t time.Time) time.Time { return t.Add(time.Minute) }

func TestMatchFilterAlarmAbsoluteTrigger(t *testing.T) {
	trig := at(2026, 3, 10, 8, 45)
	abs := valarm("TRIGGER;VALUE=DATE-TIME:20260310T084500Z")
	// The event is far from the trigger: an absolute trigger stands alone
	// (RFC 5545, section 3.8.6.3).
	single := mustCal(t, vevent("DTSTART:20260601T090000Z", "DURATION:PT1H", abs))
	checkAlarms(t, single, MatchOptions{},
		window{"at the trigger", trig, min1(trig), true},
		window{"ending at the trigger", trig.Add(-time.Hour), trig, false},
		window{"just after", min1(trig), min1(min1(trig)), false},
		window{"open start", time.Time{}, min1(trig), true},
		window{"open end", trig, time.Time{}, true},
		window{"open end after", min1(trig), time.Time{}, false},
		window{"both open", time.Time{}, time.Time{}, true},
		window{"around the event only", at(2026, 6, 1, 0, 0), at(2026, 6, 2, 0, 0), false},
	)
	// A recurring event triggers the absolute alarm once, not per instance.
	weekly := mustCal(t, vevent("DTSTART:20260309T090000Z", "DURATION:PT1H", "RRULE:FREQ=WEEKLY", abs))
	checkAlarms(t, weekly, MatchOptions{},
		window{"the trigger", trig, min1(trig), true},
		window{"a week later", trig.AddDate(0, 0, 7), min1(trig.AddDate(0, 0, 7)), false},
	)
	// Without VALUE=DATE-TIME a date-time is read anyway, and a DATE is no
	// trigger.
	bare := mustCal(t, vevent("DTSTART:20260601T090000Z", valarm("TRIGGER:20260310T084500Z")))
	checkAlarms(t, bare, MatchOptions{}, window{"bare date-time", trig, min1(trig), true})
	date := mustCal(t, vevent("DTSTART:20260601T090000Z", valarm("TRIGGER;VALUE=DATE:20260310")))
	checkAlarms(t, date, MatchOptions{}, window{"date", time.Time{}, time.Time{}, false})
	junk := mustCal(t, vevent("DTSTART:20260601T090000Z", valarm("TRIGGER:soon")))
	checkAlarms(t, junk, MatchOptions{}, window{"junk", time.Time{}, time.Time{}, false})
	none := mustCal(t, vevent("DTSTART:20260601T090000Z", valarm()))
	checkAlarms(t, none, MatchOptions{}, window{"no TRIGGER", time.Time{}, time.Time{}, false})
}

func TestMatchFilterAlarmRelativeToStart(t *testing.T) {
	// 10:00 in Prague is 09:00Z in March before the change of offset.
	for _, trig := range []string{"TRIGGER:-PT15M", "TRIGGER;RELATED=START:-PT15M", "TRIGGER;VALUE=DURATION;RELATED=start:-PT15M"} {
		c := pragueCal(t, vevent("DTSTART;"+prague+":20260310T100000", "DURATION:PT1H", valarm(trig)))
		checkAlarms(t, c, MatchOptions{},
			window{trig + " at", at(2026, 3, 10, 8, 45), at(2026, 3, 10, 8, 46), true},
			window{trig + " before", at(2026, 3, 10, 8, 30), at(2026, 3, 10, 8, 45), false},
			window{trig + " during the event", at(2026, 3, 10, 9, 0), at(2026, 3, 10, 10, 0), false},
		)
	}
	// A positive trigger fires after the start.
	after := pragueCal(t, vevent("DTSTART;"+prague+":20260310T100000", valarm("TRIGGER:+PT30M")))
	checkAlarms(t, after, MatchOptions{}, window{"after", at(2026, 3, 10, 9, 30), at(2026, 3, 10, 9, 31), true})

	// The days of a relative trigger are nominal (RFC 5545, section
	// 3.3.6): one day before 10:00 on the first day of summer time is
	// 10:00 the day before, which is still winter time, so 25 hours.
	dst := pragueCal(t, vevent("DTSTART;"+prague+":20260329T100000", valarm("TRIGGER:-P1D")))
	checkAlarms(t, dst, MatchOptions{},
		window{"nominal day", at(2026, 3, 28, 9, 0), at(2026, 3, 28, 9, 1), true},
		window{"exact 24 hours", at(2026, 3, 28, 8, 0), at(2026, 3, 28, 8, 1), false},
	)
	// The same with weeks, and with days and hours: days first.
	week := pragueCal(t, vevent("DTSTART;"+prague+":20260330T100000", valarm("TRIGGER:-P1W")))
	checkAlarms(t, week, MatchOptions{}, window{"nominal week", at(2026, 3, 23, 9, 0), at(2026, 3, 23, 9, 1), true})
	mixed := pragueCal(t, vevent("DTSTART;"+prague+":20260329T100000", valarm("TRIGGER:-P1DT2H")))
	checkAlarms(t, mixed, MatchOptions{}, window{"days then hours", at(2026, 3, 28, 7, 0), at(2026, 3, 28, 7, 1), true})

	// An all-day event triggers relative to midnight in the floating
	// location (RFC 5545, section 3.8.6.3).
	loc := needZone(t, "Europe/Prague")
	allDay := mustCal(t, vevent("DTSTART;VALUE=DATE:20260310", valarm("TRIGGER:-PT15M")))
	checkAlarms(t, allDay, MatchOptions{Floating: loc},
		window{"floating midnight", at(2026, 3, 9, 22, 45), at(2026, 3, 9, 22, 46), true},
		window{"UTC midnight", at(2026, 3, 9, 23, 45), at(2026, 3, 9, 23, 46), false},
	)
	checkAlarms(t, allDay, MatchOptions{}, window{"nil floating is UTC", at(2026, 3, 9, 23, 45), at(2026, 3, 9, 23, 46), true})

	// Without DTSTART there is nothing to trigger from.
	noStart := mustCal(t, "BEGIN:VEVENT\r\nUID:e1\r\nDTSTAMP:20260101T000000Z\r\n"+valarm("TRIGGER:-PT15M")+"\r\nEND:VEVENT\r\n")
	checkAlarms(t, noStart, MatchOptions{}, window{"no DTSTART", time.Time{}, time.Time{}, false})
}

func TestMatchFilterAlarmRelatedEnd(t *testing.T) {
	dtend := mustCal(t, vevent("DTSTART:20260310T090000Z", "DTEND:20260310T100000Z", valarm("TRIGGER;RELATED=END:-PT5M")))
	checkAlarms(t, dtend, MatchOptions{},
		window{"before the end", at(2026, 3, 10, 9, 55), at(2026, 3, 10, 9, 56), true},
		window{"before the start", at(2026, 3, 10, 8, 55), at(2026, 3, 10, 8, 56), false},
	)
	// DTSTART plus DURATION is the end without DTEND, and a trigger may
	// lie after it.
	dur := mustCal(t, vevent("DTSTART:20260310T090000Z", "DURATION:PT2H", valarm("TRIGGER;RELATED=END:PT10M")))
	checkAlarms(t, dur, MatchOptions{},
		window{"after the end", at(2026, 3, 10, 11, 10), at(2026, 3, 10, 11, 11), true},
		window{"the end itself", at(2026, 3, 10, 11, 0), at(2026, 3, 10, 11, 1), false},
	)
	// A zoned DTEND: its days are nominal in its own zone.
	zoned := pragueCal(t, vevent("DTSTART;"+prague+":20260328T100000", "DTEND;"+prague+":20260329T100000",
		valarm("TRIGGER;RELATED=END:-P1D")))
	checkAlarms(t, zoned, MatchOptions{},
		window{"one day before the end", at(2026, 3, 28, 9, 0), at(2026, 3, 28, 9, 1), true},
		window{"24 hours before the end", at(2026, 3, 28, 8, 0), at(2026, 3, 28, 8, 1), false},
	)
	// An all-day event without DTEND ends a day after it starts (RFC 4791,
	// section 9.9).
	allDay := mustCal(t, vevent("DTSTART;VALUE=DATE:20260310", valarm("TRIGGER;RELATED=END:-PT1H")))
	checkAlarms(t, allDay, MatchOptions{}, window{"all-day end", at(2026, 3, 10, 23, 0), at(2026, 3, 10, 23, 1), true})
}

func TestMatchFilterAlarmRepeat(t *testing.T) {
	// Triggers at 08:30, 08:40 and 08:50 (RFC 5545, section 3.6.6).
	c := mustCal(t, vevent("DTSTART:20260310T090000Z", valarm("TRIGGER:-PT30M", "REPEAT:2", "DURATION:PT10M")))
	checkAlarms(t, c, MatchOptions{},
		window{"first", at(2026, 3, 10, 8, 30), at(2026, 3, 10, 8, 31), true},
		window{"between", at(2026, 3, 10, 8, 41), at(2026, 3, 10, 8, 49), false},
		window{"last", at(2026, 3, 10, 8, 49), at(2026, 3, 10, 8, 51), true},
		window{"after the last", at(2026, 3, 10, 8, 51), at(2026, 3, 10, 9, 30), false},
		window{"open end after the first", at(2026, 3, 10, 8, 45), time.Time{}, true},
		window{"open start before the first", time.Time{}, at(2026, 3, 10, 8, 30), false},
	)
	// REPEAT without DURATION, or DURATION without REPEAT, does not repeat.
	for _, lines := range [][]string{{"REPEAT:2"}, {"DURATION:PT10M"}, {"REPEAT:2", "DURATION:-PT10M"}, {"REPEAT:x", "DURATION:PT10M"}} {
		c := mustCal(t, vevent("DTSTART:20260310T090000Z", valarm(append([]string{"TRIGGER:-PT30M"}, lines...)...)))
		checkAlarms(t, c, MatchOptions{},
			window{strings.Join(lines, ",") + " first", at(2026, 3, 10, 8, 30), at(2026, 3, 10, 8, 31), true},
			window{strings.Join(lines, ",") + " second", at(2026, 3, 10, 8, 40), at(2026, 3, 10, 8, 41), false},
		)
	}
	// An absolute trigger repeats too.
	abs := mustCal(t, vevent("DTSTART:20260601T090000Z", valarm("TRIGGER;VALUE=DATE-TIME:20260310T080000Z", "REPEAT:3", "DURATION:PT1H")))
	checkAlarms(t, abs, MatchOptions{},
		window{"third repeat", at(2026, 3, 10, 11, 0), at(2026, 3, 10, 11, 1), true},
		window{"a fourth would be", at(2026, 3, 10, 12, 0), at(2026, 3, 10, 12, 1), false},
	)
	// A huge REPEAT is found without walking every repetition; repetitions
	// past 100 years after the first trigger are not considered.
	huge := mustCal(t, vevent("DTSTART:20260310T090000Z", valarm("TRIGGER:-PT30M", "REPEAT:2000000000", "DURATION:PT1M")))
	start := time.Now()
	checkAlarms(t, huge, MatchOptions{},
		window{"years later", at(2030, 1, 1, 0, 0), at(2030, 1, 1, 0, 1), true},
		window{"between minutes", at(2030, 1, 1, 0, 0).Add(10 * time.Second), at(2030, 1, 1, 0, 0).Add(20 * time.Second), false},
		window{"past 100 years", at(2200, 1, 1, 0, 0), at(2200, 1, 1, 0, 1), false},
	)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("huge REPEAT took %v", d)
	}
	// A REPEAT past 32 or 64 bits counts as the largest one, not as no repeat.
	for _, n := range []string{"9999999999", "99999999999999999999999"} {
		over := mustCal(t, vevent("DTSTART:20260310T090000Z", valarm("TRIGGER:-PT30M", "REPEAT:"+n, "DURATION:PT1M")))
		checkAlarms(t, over, MatchOptions{},
			window{"REPEAT:" + n + " years later", at(2030, 1, 1, 0, 0), at(2030, 1, 1, 0, 1), true},
		)
	}
	// Repeats of whole days are nominal on the trigger's zone.
	daily := pragueCal(t, vevent("DTSTART;"+prague+":20260327T100000", valarm("TRIGGER:PT0S", "REPEAT:3", "DURATION:P1D")))
	checkAlarms(t, daily, MatchOptions{},
		window{"after the change", at(2026, 3, 30, 8, 0), at(2026, 3, 30, 8, 1), true},
		window{"exact days", at(2026, 3, 30, 9, 0), at(2026, 3, 30, 9, 1), false},
	)
}

func TestMatchFilterAlarmOfRecurringInstance(t *testing.T) {
	// Mondays at 10:00 in Prague: 09:00Z until 23 March, 08:00Z from 30
	// March. Each instance triggers 15 minutes before it starts (RFC 4791,
	// section 9.9: "Time range tests MUST consider every recurrence
	// instance").
	master := func(extra ...string) string {
		return vevent(append([]string{"DTSTART;" + prague + ":20260316T100000", "DURATION:PT1H",
			"RRULE:FREQ=WEEKLY;BYDAY=MO", valarm("TRIGGER:-PT15M")}, extra...)...)
	}
	c := pragueCal(t, master())
	checkAlarms(t, c, MatchOptions{},
		window{"first instance", at(2026, 3, 16, 8, 45), at(2026, 3, 16, 8, 46), true},
		window{"after the change", at(2026, 4, 6, 7, 45), at(2026, 4, 6, 7, 46), true},
		window{"old offset after the change", at(2026, 4, 6, 8, 45), at(2026, 4, 6, 8, 46), false},
		window{"years on", at(2031, 6, 2, 7, 45), at(2031, 6, 2, 7, 46), true},
		window{"a Tuesday", at(2026, 4, 7, 7, 45), at(2026, 4, 7, 7, 46), false},
		window{"before the series", at(2026, 3, 9, 8, 45), at(2026, 3, 9, 8, 46), false},
	)
	// An excluded instance has no alarm.
	ex := pragueCal(t, master("EXDATE;"+prague+":20260406T100000"))
	checkAlarms(t, ex, MatchOptions{}, window{"excluded", at(2026, 4, 6, 7, 45), at(2026, 4, 6, 7, 46), false})

	// An override replaces the instance and its alarms: the master's alarm
	// no longer fires for it, the override's own does.
	rid := "RECURRENCE-ID;" + prague + ":20260406T100000"
	moved := pragueCal(t, master(), vevent(rid, "DTSTART;"+prague+":20260407T140000", "DURATION:PT1H", valarm("TRIGGER:-PT1H")))
	checkAlarms(t, moved, MatchOptions{},
		window{"master's at the old time", at(2026, 4, 6, 7, 45), at(2026, 4, 6, 7, 46), false},
		window{"master's at the new time", at(2026, 4, 7, 11, 45), at(2026, 4, 7, 11, 46), false},
		window{"override's", at(2026, 4, 7, 11, 0), at(2026, 4, 7, 11, 1), true},
		window{"other instances keep theirs", at(2026, 4, 13, 7, 45), at(2026, 4, 13, 7, 46), true},
	)
	silent := pragueCal(t, master(), vevent(rid, "DTSTART;"+prague+":20260407T140000", "DURATION:PT1H"))
	checkAlarms(t, silent, MatchOptions{}, window{"override without alarm", at(2026, 4, 7, 11, 45), at(2026, 4, 7, 11, 46), false})

	// A THISANDFUTURE override moves the later instances and gives them
	// its alarms.
	future := pragueCal(t, master(), vevent("RECURRENCE-ID;RANGE=THISANDFUTURE;"+prague+":20260406T100000",
		"DTSTART;"+prague+":20260406T120000", "DURATION:PT1H", valarm("TRIGGER:-PT30M")))
	checkAlarms(t, future, MatchOptions{},
		window{"its own instance", at(2026, 4, 6, 9, 30), at(2026, 4, 6, 9, 31), true},
		window{"a later instance", at(2026, 4, 20, 9, 30), at(2026, 4, 20, 9, 31), true},
		window{"master's at a later instance", at(2026, 4, 20, 7, 45), at(2026, 4, 20, 7, 46), false},
		window{"master's before it", at(2026, 3, 30, 7, 45), at(2026, 3, 30, 7, 46), true},
	)
	// A recurrence that cannot be expanded has no relative alarms.
	bad := pragueCal(t, vevent("DTSTART;"+prague+":20260316T100000", "RRULE:FREQ=NEVER", valarm("TRIGGER:-PT15M")))
	checkAlarms(t, bad, MatchOptions{}, window{"bad rule", time.Time{}, time.Time{}, false})
}

func TestMatchesUnchangedForAlarm(t *testing.T) {
	// Matches keeps its documented behaviour: a VALARM time range matches
	// nothing, even where MatchFilter finds the trigger.
	c := mustCal(t, vevent("DTSTART:20260310T090000Z", valarm("TRIGGER:-PT15M")))
	f := alarmsIn(at(2026, 3, 10, 8, 45), at(2026, 3, 10, 8, 46))
	checkMatch(t, c, f, nil, false)
	if ok, err := c.MatchFilter(f, MatchOptions{}); err != nil || !ok {
		t.Fatalf("MatchFilter = %v, %v; want true", ok, err)
	}
}

func TestMatchFilterBehavesLikeMatches(t *testing.T) {
	// Without a VALARM time range, MatchFilter answers as Matches does.
	c := pragueCal(t, vevent("DTSTART;"+prague+":20260316T100000", "DURATION:PT1H",
		"RRULE:FREQ=WEEKLY", "SUMMARY:Standup", valarm("TRIGGER:-PT15M")))
	filters := []*CompFilter{
		eventsIn(at(2026, 3, 23, 0, 0), at(2026, 3, 24, 0, 0)),
		eventsIn(at(2026, 3, 24, 0, 0), at(2026, 3, 25, 0, 0)),
		{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT", Props: []PropFilter{{Name: "SUMMARY", TextMatch: &TextMatch{Value: "stand"}}}}}},
		{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT", Comps: []CompFilter{{Name: "VALARM", Props: []PropFilter{{Name: "ACTION", TextMatch: &TextMatch{Value: "AUDIO"}}}}}}}},
		{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VTODO", TimeRange: &TimeRange{Start: at(2026, 1, 1, 0, 0)}}}},
	}
	for i, f := range filters {
		want, err := c.Matches(f, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.MatchFilter(f, MatchOptions{Resolver: NewResolver(c)})
		if err != nil || got != want {
			t.Errorf("filter %d: MatchFilter = %v, %v; Matches = %v", i, got, err, want)
		}
	}
	if _, err := c.MatchFilter(&CompFilter{Name: "VEVENT"}, MatchOptions{}); !errors.Is(err, ErrFilter) {
		t.Errorf("invalid filter: err = %v", err)
	}
	var nilCal *Calendar
	if ok, err := nilCal.MatchFilter(alarmsIn(time.Time{}, time.Time{}), MatchOptions{}); ok || err != nil {
		t.Errorf("nil calendar = %v, %v", ok, err)
	}
}

func TestMatchFilterAlarmWithConditions(t *testing.T) {
	// The time range and the other conditions hold for the same VALARM.
	c := mustCal(t, vevent("DTSTART:20260310T090000Z",
		valarm("TRIGGER:-PT15M"),
		"BEGIN:VALARM\r\nACTION:AUDIO\r\nTRIGGER:-PT1H\r\nEND:VALARM"))
	f := func(action string, start time.Time) *CompFilter {
		return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VEVENT", Comps: []CompFilter{{
			Name:      "VALARM",
			TimeRange: &TimeRange{Start: start, End: min1(start)},
			Props:     []PropFilter{{Name: "ACTION", TextMatch: &TextMatch{Value: action, MatchType: MatchEquals}}},
		}}}}}
	}
	for _, tt := range []struct {
		action string
		start  time.Time
		want   bool
	}{
		{"DISPLAY", at(2026, 3, 10, 8, 45), true},
		{"AUDIO", at(2026, 3, 10, 8, 0), true},
		{"AUDIO", at(2026, 3, 10, 8, 45), false},
		{"DISPLAY", at(2026, 3, 10, 8, 0), false},
	} {
		got, err := c.MatchFilter(f(tt.action, tt.start), MatchOptions{})
		if err != nil || got != tt.want {
			t.Errorf("%s at %s = %v, %v; want %v", tt.action, tt.start.Format(time.Kitchen), got, err, tt.want)
		}
	}
	// A VALARM in a top-level VTODO has relative triggers too, off its
	// DTSTART, and absolute ones.
	todo := mustCal(t, "BEGIN:VTODO\r\nUID:t1\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260310T090000Z\r\n"+
		valarm("TRIGGER:-PT15M")+"\r\n"+valarm("TRIGGER;VALUE=DATE-TIME:20260311T080000Z")+"\r\nEND:VTODO\r\n")
	todoAlarms := func(start time.Time) *CompFilter {
		return &CompFilter{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VTODO", Comps: []CompFilter{
			{Name: "VALARM", TimeRange: &TimeRange{Start: start, End: min1(start)}},
		}}}}
	}
	if ok, _ := todo.MatchFilter(todoAlarms(at(2026, 3, 10, 8, 45)), MatchOptions{}); !ok {
		t.Error("VTODO relative alarm did not match")
	}
	if ok, _ := todo.MatchFilter(todoAlarms(at(2026, 3, 11, 8, 0)), MatchOptions{}); !ok {
		t.Error("VTODO absolute alarm did not match")
	}
}

// FuzzMatchFilterAlarms checks that MatchFilter never panics on alarms and
// that widening the range never loses a match.
func FuzzMatchFilterAlarms(f *testing.F) {
	f.Add(string(calOf(pragueTZ, vevent("DTSTART;"+prague+":20260316T100000", "DURATION:PT1H",
		"RRULE:FREQ=WEEKLY", valarm("TRIGGER:-P1DT2H", "REPEAT:3", "DURATION:P1D")))), int64(0), int64(3600))
	f.Add(string(calOf(vevent("DTSTART;VALUE=DATE:20260310", valarm("TRIGGER;RELATED=END:-PT1H")))), int64(-86400), int64(600))
	f.Add(string(calOf(vevent("DTSTART:20260310T090000Z", valarm("TRIGGER;VALUE=DATE-TIME:20260310T084500Z", "REPEAT:2000000000", "DURATION:PT1S")))), int64(1e8), int64(1))
	f.Add(string(calOf(vevent("DTSTART:20260310T090000Z", "RRULE:FREQ=DAILY"),
		vevent("RECURRENCE-ID;RANGE=THISANDFUTURE:20260312T090000Z", "DTSTART:20260312T110000Z", valarm("TRIGGER:PT0S")))), int64(172800), int64(7200))
	base := at(2026, 3, 10, 0, 0)
	f.Fuzz(func(t *testing.T, data string, offset, length int64) {
		c, err := Parse([]byte(data))
		if err != nil {
			return
		}
		offset %= 400 * 86400
		length = max(1, length%(30*86400))
		start := base.Add(time.Duration(offset) * time.Second)
		end := start.Add(time.Duration(length) * time.Second)
		narrow, err := c.MatchFilter(alarmsIn(start, end), MatchOptions{})
		if errors.Is(err, ErrMatchTooLarge) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		wide, err := c.MatchFilter(alarmsIn(start.Add(-time.Hour), end.Add(time.Hour)), MatchOptions{})
		if errors.Is(err, ErrMatchTooLarge) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if narrow && !wide {
			t.Errorf("matches [%s, %s) but not a wider range", start, end)
		}
	})
}

// TestMatchFilterAlarmCost checks that the instances of an object are
// expanded a bounded number of times per time range, however many alarms
// with distinct triggers it has: here a daily series with 2,000 overrides moved to 1990,
// each with its own alarm.
func TestMatchFilterAlarmCost(t *testing.T) {
	blocks := []string{vevent("DTSTART:20100101T090000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY")}
	rid := at(2026, 1, 1, 9, 0)
	for i := range 2000 {
		r := rid.AddDate(0, 0, i)
		blocks = append(blocks, vevent("RECURRENCE-ID:"+r.Format("20060102T150405Z"),
			"DTSTART:"+r.AddDate(-36, 0, 0).Format("20060102T150405Z"), "DURATION:PT1H",
			valarm(fmt.Sprintf("TRIGGER:-PT%dS", i+1))))
	}
	c := mustCal(t, blocks...)
	f := alarmsIn(at(2010, 1, 1, 0, 0), at(2037, 1, 1, 0, 0))
	before := alarmExpansions.Load()
	start := time.Now()
	got, err := c.MatchFilter(f, MatchOptions{})
	elapsed := time.Since(start)
	if err != nil || got {
		t.Fatalf("MatchFilter = %v, %v; want false", got, err)
	}
	if n := alarmExpansions.Load() - before; n > maxAlarmClusters {
		t.Errorf("expanded the instances %d times, want at most %d", n, maxAlarmClusters)
	}
	// Expanding once per alarm took seconds; once takes milliseconds,
	// even under the race detector.
	if elapsed > 3*time.Second {
		t.Errorf("MatchFilter took %v", elapsed)
	}
}

// TestMatchFilterAlarmBudget checks that one call evaluates a bounded
// number of trigger times: past maxAlarmFires, no alarm matches.
func TestMatchFilterAlarmBudget(t *testing.T) {
	// Hourly repetitions over a century, from each of some 9,600 daily
	// instances: the exact steps are found by division, so this costs one
	// trigger time per instance.
	b := valarm("TRIGGER:PT0S", "REPEAT:1000000", "DURATION:PT1H")
	a := valarm("TRIGGER:-PT15M")
	abs := valarm("TRIGGER;VALUE=DATE-TIME:20260601T084500Z")
	series := []string{"DTSTART:20000101T090000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY"}
	f := alarmsIn(at(2026, 6, 1, 8, 45), at(2026, 6, 1, 8, 46))
	for _, tt := range []struct {
		name   string
		alarms []string
		want   bool
	}{
		{"B, B, then A", []string{b, b, a}, true},
		{"A, then B, B", []string{a, b, b}, true},
		{"B, B, then an absolute A", []string{b, b, abs}, true},
		{"B, B alone miss", []string{b, b}, false},
	} {
		c := mustCal(t, vevent(append(slices.Clone(series), tt.alarms...)...))
		got, err := c.MatchFilter(f, MatchOptions{})
		if err != nil || got != tt.want {
			t.Errorf("%s: MatchFilter = %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	// B fires at 09:00 and 10:00; a range between them misses.
	c := mustCal(t, vevent(append(slices.Clone(series), b)...))
	for _, tt := range []struct {
		start, end time.Time
		want       bool
	}{
		{at(2026, 6, 1, 9, 30), at(2026, 6, 1, 10, 1), true},
		{at(2026, 6, 1, 9, 30), at(2026, 6, 1, 9, 31), false},
	} {
		if got, err := c.MatchFilter(alarmsIn(tt.start, tt.end), MatchOptions{}); err != nil || got != tt.want {
			t.Errorf("B in [%s, %s) = %v, %v; want %v", tt.start, tt.end, got, err, tt.want)
		}
	}
}

func TestMatchFilterAlarmTooLarge(t *testing.T) {
	old := maxAlarmFires
	maxAlarmFires = 100
	t.Cleanup(func() { maxAlarmFires = old })
	// Daily repetitions are nominal and searched; past the budget the
	// answer is an error, not a silent miss.
	c := pragueCal(t, vevent("DTSTART;"+prague+":20200101T100000", "RRULE:FREQ=DAILY",
		valarm("TRIGGER:PT0S", "REPEAT:36000", "DURATION:P1D")))
	_, err := c.MatchFilter(alarmsIn(at(2026, 6, 1, 6, 0), at(2026, 6, 1, 6, 1)), MatchOptions{})
	if !errors.Is(err, ErrMatchTooLarge) {
		t.Errorf("err = %v, want ErrMatchTooLarge", err)
	}
	// A match found within the budget stands.
	got, err := c.MatchFilter(alarmsIn(at(2020, 1, 1, 9, 0), at(2020, 1, 1, 9, 1)), MatchOptions{})
	if err != nil || !got {
		t.Errorf("first trigger = %v, %v", got, err)
	}
}

// TestMatchFilterAlarmLookBack checks that an alarm that looks far back
// for its instances does not hide one that looks only a little: the
// instances are expanded per class of look-back, and each expansion keeps
// the earliest 10,000 instances of its range.
func TestMatchFilterAlarmLookBack(t *testing.T) {
	a := valarm("TRIGGER:-PT15M")
	hourly := []string{"DTSTART:20200101T090000Z", "DURATION:PT30M", "RRULE:FREQ=HOURLY"}
	halfHourly := []string{"DTSTART:20260101T090000Z", "RRULE:FREQ=MINUTELY;INTERVAL=30"}
	daily := []string{"DTSTART:19900101T090000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY"}
	in2030 := alarmsIn(at(2030, 6, 1, 8, 45), at(2030, 6, 1, 8, 46))
	inOctober := alarmsIn(at(2026, 10, 1, 8, 45), at(2026, 10, 1, 8, 46))
	for _, tt := range []struct {
		name   string
		series []string
		alarms []string
		f      *CompFilter
	}{
		{"hourly, A then a long REPEAT", hourly, []string{a, valarm("TRIGGER:PT0S", "REPEAT:100000", "DURATION:PT1H")}, in2030},
		{"hourly, a long REPEAT then A", hourly, []string{valarm("TRIGGER:PT0S", "REPEAT:100000", "DURATION:PT1H"), a}, in2030},
		{"half-hourly, a positive offset", halfHourly, []string{a, valarm("TRIGGER:P300D")}, inOctober},
		{"half-hourly, a negative offset", halfHourly, []string{a, valarm("TRIGGER:-P300D")}, inOctober},
		{"half-hourly, RELATED=END with repeats", halfHourly, []string{a, valarm("TRIGGER;RELATED=END:PT0S", "REPEAT:3", "DURATION:P100D")}, inOctober},
		{"daily, a 30-year offset", daily, []string{a, valarm("TRIGGER:P11000D")}, in2030},
	} {
		c := mustCal(t, vevent(append(slices.Clone(tt.series), tt.alarms...)...))
		if got, err := c.MatchFilter(tt.f, MatchOptions{}); err != nil || !got {
			t.Errorf("%s: MatchFilter = %v, %v; want true", tt.name, got, err)
		}
	}
}

func TestMatchFilterStrayAlarm(t *testing.T) {
	// A VALARM belongs in a VEVENT or a VTODO (RFC 5545, section 3.6.6);
	// one anywhere else never matches a time range.
	stray := valarm("TRIGGER;VALUE=DATE-TIME:20260310T084500Z") + "\r\n"
	c := mustCal(t, stray, "BEGIN:VJOURNAL\r\nUID:j1\r\nDTSTAMP:20260101T000000Z\r\n"+stray+"END:VJOURNAL\r\n")
	tr := &TimeRange{Start: at(2026, 3, 10, 8, 45), End: at(2026, 3, 10, 8, 46)}
	for _, f := range []*CompFilter{
		{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VALARM", TimeRange: tr}}},
		{Name: "VCALENDAR", Comps: []CompFilter{{Name: "VJOURNAL", Comps: []CompFilter{{Name: "VALARM", TimeRange: tr}}}}},
	} {
		if ok, err := c.MatchFilter(f, MatchOptions{}); ok || err != nil {
			t.Errorf("%s: MatchFilter = %v, %v", f.Comps[0].Name, ok, err)
		}
		f.Comps = []CompFilter{{Name: f.Comps[0].Name}}
		if ok, _ := c.MatchFilter(f, MatchOptions{}); !ok {
			t.Errorf("%s: the component should be there", f.Comps[0].Name)
		}
	}
}

// FuzzFiresIn checks the search for the repetition in a range against
// walking every repetition, for exact and nominal steps in a zone with
// changes of offset.
func FuzzFiresIn(f *testing.F) {
	f.Add(int64(0), uint16(10), uint8(1), int64(0), int64(86400*3), int64(3600))
	f.Add(int64(86400*80), uint16(200), uint8(0), int64(3600), int64(86400*100), int64(60))
	f.Add(int64(-7200), uint16(3), uint8(7), int64(1800), int64(86400*20), int64(86400))
	c, err := Parse(calOf(pragueTZ, vevent("DTSTART;"+prague+":20260301T100000")))
	if err != nil {
		f.Fatal(err)
	}
	zone := Value{TZID: "Europe/Prague"}
	base := at(2026, 3, 1, 9, 0)
	f.Fuzz(func(t *testing.T, firstOff int64, count uint16, days uint8, exactSec, startOff, length int64) {
		count %= 500
		exact := time.Duration(exactSec%(3*86400)) * time.Second
		if exact < 0 {
			exact = -exact
		}
		days %= 40
		if days == 0 && exact == 0 {
			return
		}
		first := base.Add(time.Duration(firstOff%(400*86400)) * time.Second)
		start := base.Add(time.Duration(startOff%(800*86400)) * time.Second)
		end := start.Add(time.Duration(max(1, length%(30*86400))) * time.Second)
		tr := TimeRange{Start: start, End: end}
		rep := repetition{count: int(count), days: int(days), exact: exact}
		m := &matcher{cal: c, res: NewResolver(c), alarms: true}
		got := m.firesIn(first, zone, rep, tr)
		want := false
		for k := 0; k <= rep.count && !want; k++ {
			at := m.shift(first, zone, k*rep.days, time.Duration(k)*rep.exact)
			want = inRange(at, tr)
		}
		if got != want {
			t.Errorf("firesIn(%s, %+v, [%s, %s)) = %v, walking gives %v", first, rep, start, end, got, want)
		}
	})
}

// TestMatchFilterAlarmsManyOverrides checks that the top-level VEVENTs and
// the master are found once per call, not once per alarm.
func TestMatchFilterAlarmsManyOverrides(t *testing.T) {
	var b strings.Builder
	b.WriteString(vevent("DTSTART:20200101T090000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=5"))
	for i := range 2000 {
		r := at(2030, 1, 1, 9, 0).Add(time.Duration(i) * time.Hour).Format(utcLayout)
		b.WriteString(vevent("RECURRENCE-ID:"+r, "DTSTART:"+r, valarm(fmt.Sprintf("TRIGGER:-PT%dS", i+1))))
	}
	c := mustCal(t, b.String())
	before := alarmEventScans.Load()
	if ok, err := c.MatchFilter(alarmsIn(at(2010, 1, 1, 0, 0), at(2010, 1, 2, 0, 0)), MatchOptions{}); ok || err != nil {
		t.Fatalf("MatchFilter = %v, %v", ok, err)
	}
	if n := alarmEventScans.Load() - before; n != 1 {
		t.Errorf("scanned the VEVENTs %d times, want once", n)
	}
}
