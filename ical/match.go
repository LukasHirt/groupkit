// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// MatchOptions are the settings of Calendar.MatchFilter.
type MatchOptions struct {
	// Floating is the location of floating times and dates. Nil means UTC.
	Floating *time.Location
	// Resolver turns values into instants. Nil means NewResolver for the
	// calendar. All the time ranges of one call share it.
	Resolver *Resolver
}

// maxAlarmSpan bounds how far after its first trigger the repetitions of
// an alarm are considered: the 100 years a recurring event is expanded
// over.
const maxAlarmSpan = time.Duration(maxWindowYears) * 8766 * time.Hour

// MatchFilter reports whether the calendar object satisfies the
// calendar-query filter f, whose outer element names VCALENDAR. It answers
// as Matches does, with the same errors, limits and reading of values,
// except that a time range on a VTODO or a VALARM is tested as RFC 4791,
// section 9.9, asks, and that the work alarms take is bounded by an error
// wrapping ErrMatchTooLarge (see below).
//
// A time range on a VTODO at the top level of the object holds when one of
// its instances overlaps the range by the VTODO table of section 9.9, as
// OccurrencesOf describes: a property of the whole object, as for a VEVENT.
// A VTODO whose recurrence cannot be expanded (see ErrRecurrence) matches
// no time range but one with both sides open. Matches still matches no
// VTODO time range.
//
// A time range on a VALARM is tested against the alarm's trigger times:
//
//	A VALARM component is said to overlap a given time range if the
//	following condition holds:
//	   (start <= trigger-time) AND (end > trigger-time)
//
// and an alarm that repeats overlaps when one of its triggers does.
//
// The trigger times follow RFC 5545, sections 3.6.6 and 3.8.6.3:
//
//   - A TRIGGER with VALUE=DATE-TIME triggers once at that time, whatever
//     the event or to-do, recurring or not. A TRIGGER without VALUE that is not a
//     duration but a date-time is read the same way. A DATE, or a value
//     that does not parse, never triggers.
//   - A duration triggers relative to the start of each instance of the
//     event or to-do, or to its end with RELATED=END. The instances are
//     those of OccurrencesOf, so every instance counts, overrides replace
//     the alarms of the instances they override, and a THISANDFUTURE
//     override gives its alarms to the later instances it reaches. The
//     start is DTSTART. The end of an event is DTEND, or DTSTART plus
//     DURATION; of a to-do, DUE, or DTSTART plus DURATION (RFC 5545,
//     section 3.8.6.3). That section requires them; an event without an
//     end is read leniently with the effective end of RFC 4791, section
//     9.9: DTSTART for a date-time, the next day for a DATE. A to-do
//     without an end ends at DTSTART. A to-do without DTSTART triggers
//     only RELATED=END alarms, off its DUE, and one with neither DTSTART
//     nor DUE triggers no relative alarm. An all-day event or a DATE
//     to-do triggers relative to midnight in Floating.
//   - The weeks and days of the duration are nominal (RFC 5545, section
//     3.3.6): they are added on the wall clock of the zone of the time
//     the alarm is relative to, DTSTART's, or DTEND's (DUE's in a to-do),
//     and the hours, minutes and seconds after them as exact time.
//     TRIGGER:-P1D on an event at 10:00 triggers at 10:00 the day before,
//     also across a change of offset.
//   - With both REPEAT and DURATION, the alarm triggers REPEAT more times,
//     each DURATION after the first trigger times the repetition, the
//     days again nominal. Without one of them, or with a DURATION that is
//     not positive, it triggers once. Repetitions more than 100 years after
//     the first trigger are not considered.
//
// Only a VALARM in a VEVENT or a VTODO matches a time range (RFC 5545,
// section 3.6.6). Relative triggers are read for a VALARM in a VEVENT or a
// VTODO at the top level of the object. A VEVENT or VTODO whose recurrence
// cannot be expanded (see ErrRecurrence) has no relative triggers.
//
// The instances for relative alarms are expanded per time range, per
// component (VEVENT or VTODO) and per class of look-back (see
// alarmCluster), at most 16 times for each, each with the limits of
// OccurrencesOf: at most 100 years and 10,000 instances. Absolute
// and non-repeating alarms are tried before repeating ones. One call
// spends at most 1,048,576 units of work on trigger times, an exact shift
// costing 1 and a shift by nominal days 16; if that runs out before a
// match is found, the error wraps ErrMatchTooLarge. A match found earlier
// stands.
//
// MatchFilter only reads c, so concurrent calls on one Calendar are safe.
// A nil Calendar matches nothing.
func (c *Calendar) MatchFilter(f *CompFilter, opts MatchOptions) (bool, error) {
	if err := f.Validate(); err != nil {
		return false, err
	}
	if c == nil || f.IsNotDefined {
		return false, nil
	}
	res := opts.Resolver
	if res == nil {
		res = NewResolver(c)
	}
	m := &matcher{cal: c, res: res, floating: opts.Floating, alarms: true}
	// A spent budget only turns alarm matches into misses, and no filter
	// condition is the negation of a time range, so a match found stands.
	if ok := m.component(&c.Component, nil, f); ok || !m.exhausted {
		return ok, nil
	}
	return false, fmt.Errorf("%w: more than %d units of work on trigger times", ErrMatchTooLarge, maxAlarmFires)
}

// ErrMatchTooLarge is wrapped by the error MatchFilter returns when the
// alarms of an object would take more work to evaluate than one call
// allows, and no match was found before that. The object may or may not
// match; callers report that the answer is incomplete.
var ErrMatchTooLarge = errors.New("ical: too much work to match alarms")

// maxAlarmFires bounds the work of one MatchFilter call on alarm trigger
// times, in units: an exact shift of a time costs 1, a shift by nominal
// days, which converts to and from a zone's wall clock, costs
// nominalShiftCost. An object can hold many alarms, each repeating, over
// many instances. It is a variable so tests can lower it.
var maxAlarmFires = 1 << 20

const nominalShiftCost = 16

// maxAlarmClusters bounds the expansions of instances for the relative
// alarms of an object, per time range.
const maxAlarmClusters = 16

// alarmEventScans counts the scans of the top-level VEVENTs for alarms,
// for tests that check how much work a query does.
var alarmEventScans atomic.Int64

// alarmExpansions counts the expansions of instances for alarms, for tests
// that check how much work a query does.
var alarmExpansions atomic.Int64

// alarmPlan says, for one time range and one component, VEVENT or VTODO,
// which cluster each relative alarm of the top-level components of that
// name belongs to.
type alarmPlan struct {
	cluster  map[*Component]int
	clusters []*alarmCluster
}

// alarmCluster is a group of alarms whose look-back, how long before the
// range their instances may start, is of the same order of magnitude.
// Their instances are expanded once, over the union of their ranges, and
// grouped by the component they come from: nil for the master's own.
type alarmCluster struct {
	comp     string
	win      Range
	expanded bool
	err      error
	by       map[*Component][]instance
	// longest is the longest instance in by, so that a search by start
	// also finds the instances whose end is in a range.
	longest time.Duration
}

// trigger is the TRIGGER of an alarm: an absolute instant, or a duration
// relative to the start or the end of the component.
type trigger struct {
	abs bool
	// at is the absolute trigger.
	at Value
	// end is true for RELATED=END. days and exact are the duration: whole
	// days on the calendar, then exact time.
	end   bool
	days  int
	exact time.Duration
	// total is the duration with days of 24 hours.
	total time.Duration
}

// repetition is what REPEAT and DURATION of an alarm say: count more
// triggers, each one step after the previous.
type repetition struct {
	count int
	days  int
	exact time.Duration
}

// readTrigger reads the TRIGGER of an alarm (RFC 5545, section 3.8.6.3).
func readTrigger(alarm *Component) (trigger, bool) {
	p := alarm.Prop("TRIGGER")
	if p == nil {
		return trigger{}, false
	}
	kind := ""
	if v := p.Params["VALUE"]; len(v) > 0 {
		kind = upperASCII(strings.TrimSpace(v[0]))
	}
	absolute := func() (trigger, bool) {
		v, err := ParseDateTime(p.Value, p.Params)
		if err != nil || v.Date {
			return trigger{}, false
		}
		return trigger{abs: true, at: v}, true
	}
	switch kind {
	case "DATE-TIME":
		return absolute()
	case "", "DURATION":
		days, exact, total, err := splitDuration(p.Value)
		if err != nil {
			if kind == "" {
				return absolute()
			}
			return trigger{}, false
		}
		end := false
		if r := p.Params["RELATED"]; len(r) > 0 {
			end = upperASCII(strings.TrimSpace(r[0])) == "END"
		}
		return trigger{end: end, days: days, exact: exact, total: total}, true
	}
	return trigger{}, false
}

// splitDuration parses a DURATION into its nominal days, the exact rest,
// and the whole with days of 24 hours. A negative duration has negative
// parts.
func splitDuration(raw string) (days int, exact, total time.Duration, err error) {
	total, err = ParseDuration(raw)
	if err != nil {
		return 0, 0, 0, err
	}
	days = nominalDays(strings.TrimLeft(raw, "+-"))
	if strings.HasPrefix(raw, "-") {
		days = -days
	}
	return days, total - time.Duration(days)*24*time.Hour, total, nil
}

// readRepetition reads REPEAT and DURATION of an alarm (RFC 5545, sections
// 3.6.6 and 3.8.6.2). Both must be present, REPEAT positive and DURATION
// positive; otherwise the alarm does not repeat. The count is cut to the
// repetitions within maxAlarmSpan of the first trigger, and to MaxInt32.
func readRepetition(alarm *Component) repetition {
	rp, dp := alarm.Prop("REPEAT"), alarm.Prop("DURATION")
	if rp == nil || dp == nil {
		return repetition{}
	}
	// Parsed as 32 bits, so the count fits an int on every platform. A larger
	// count is cut to the span limit below anyway.
	n, err := strconv.ParseInt(strings.TrimSpace(rp.Value), 10, 32)
	if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(strings.TrimSpace(rp.Value), "-") {
		n, err = math.MaxInt32, nil
	}
	if err != nil || n <= 0 {
		return repetition{}
	}
	days, exact, total, err := splitDuration(dp.Value)
	if err != nil || total <= 0 {
		return repetition{}
	}
	n = min(n, int64(maxAlarmSpan/total))
	return repetition{count: int(n), days: days, exact: exact}
}

// span is how far the last repetition comes after the first trigger,
// with days of 24 hours.
func (r repetition) span() time.Duration {
	step := time.Duration(r.days)*24*time.Hour + r.exact
	return satMul(step, time.Duration(r.count))
}

// alarmIn reports whether the alarm, a child of parent, triggers in tr.
func (m *matcher) alarmIn(alarm, parent *Component, tr TimeRange) bool {
	if m.exhausted {
		return false
	}
	trig, ok := readTrigger(alarm)
	if !ok {
		return false
	}
	rep := readRepetition(alarm)
	if trig.abs {
		// RFC 5545, section 3.8.6.3: "If an absolute trigger is specified
		// on an alarm for a recurring event or to-do, then the alarm will
		// only trigger for the specified absolute DATE-TIME, along with
		// any specified repeating instances."
		return m.firesIn(m.res.Instant(trig.at, m.floating), trig.at, rep, tr)
	}
	comp, ok := timedComponent(parent.Name)
	if !ok {
		return false
	}
	events := m.eventsForAlarms(comp)
	if !events.set[parent] {
		return false
	}
	master := parent.Prop("RECURRENCE-ID") == nil
	if master && events.master != parent {
		// A second master is ignored, as in Occurrences.
		return false
	}
	cl := m.alarmCluster(alarm, comp, tr)
	if cl == nil || cl.err != nil {
		return false
	}
	key := parent
	if master {
		key = nil
	}
	insts := cl.by[key]
	// Only the instances whose start, or end, lies where it could make
	// this alarm trigger in tr. insts is sorted by start.
	win := m.anchorRange(trig, rep, tr)
	lo, hi := 0, len(insts)
	if !win.Start.IsZero() {
		from := win.Start.Add(-cl.longest)
		lo = sort.Search(len(insts), func(i int) bool { return !insts[i].Start.Before(from) })
	}
	if !win.End.IsZero() {
		hi = sort.Search(len(insts), func(i int) bool { return insts[i].Start.After(win.End) })
	}
	// An override without DTSTART starts at its RECURRENCE-ID.
	startZone := zoneOf(parent, "DTSTART", zoneOf(parent, "RECURRENCE-ID", Value{UTC: true}))
	zone := startZone
	if trig.end {
		zone = zoneOf(parent, endProp(parent), startZone)
	}
	for _, in := range insts[lo:max(lo, hi)] {
		// A to-do without DTSTART has no start to trigger from, only its
		// DUE as end; one with neither has no time at all.
		if in.row.untimed() || in.row == rowDue && !trig.end {
			continue
		}
		if !m.charge(shiftCost(trig.days)) {
			return false
		}
		// RFC 5545, section 3.8.6.3: "A value of START will set the alarm
		// to trigger off the start of the associated event or to-do. A
		// value of END will set the alarm to trigger off the end".
		anchor := in.Start
		if trig.end {
			anchor = in.End
		}
		if m.firesIn(m.shift(anchor, zone, trig.days, trig.exact), zone, rep, tr) {
			return true
		}
	}
	return false
}

// shiftCost is what a shift by days and an exact duration costs against
// maxAlarmFires.
func shiftCost(days int) int {
	if days != 0 {
		return nominalShiftCost
	}
	return 1
}

// charge spends units of the call's budget, and reports false, marking the
// call as cut short, once it is spent.
func (m *matcher) charge(units int) bool {
	if m.fires += units; m.fires > maxAlarmFires {
		m.exhausted = true
		return false
	}
	return true
}

// lookBackClass sorts a look-back into a class by its order of magnitude
// in seconds, with the sign kept: alarms whose look-backs are within a
// factor of two share a class.
func lookBackClass(d time.Duration) int {
	s := int64(d / time.Second)
	switch {
	case s > 0:
		return bits.Len64(uint64(s))
	case s < 0:
		return -bits.Len64(uint64(-s))
	}
	return 0
}

// alarmCluster returns the expanded cluster of a relative alarm of a
// top-level comp, VEVENT or VTODO, for tr, or nil when the alarm is not one
// of theirs.
//
// The instances of a cluster are expanded over the union of the ranges of
// its alarms, and an expansion keeps the earliest 10,000 instances of its
// range. One expansion for all alarms would let an alarm that looks far
// back, with a large positive offset or a long REPEAT, use up those
// 10,000 before the instances that an alarm with a short offset needs.
// So alarms are grouped by look-back: the offset of the trigger plus the
// span of the repetitions, in classes of a factor of two. Of more than
// maxAlarmClusters classes, the closest neighbours are merged.
func (m *matcher) alarmCluster(alarm *Component, comp string, tr TimeRange) *alarmCluster {
	key := occursKey{comp, TimeRange{Start: tr.Start.Round(0).UTC(), End: tr.End.Round(0).UTC()}}
	plan, ok := m.alarmPlans[key]
	if !ok {
		plan = m.planAlarms(comp, key.tr)
		if m.alarmPlans == nil {
			m.alarmPlans = map[occursKey]*alarmPlan{}
		}
		m.alarmPlans[key] = plan
	}
	i, ok := plan.cluster[alarm]
	if !ok {
		return nil
	}
	cl := plan.clusters[i]
	if !cl.expanded {
		cl.expanded = true
		alarmExpansions.Add(1)
		var insts []instance
		insts, cl.err = m.cal.instances(m.res, m.floating, cl.win, cl.comp)
		cl.by = map[*Component][]instance{}
		for _, in := range insts {
			cl.by[in.override] = append(cl.by[in.override], in)
			cl.longest = max(cl.longest, in.End.Sub(in.Start))
		}
	}
	return cl
}

// planAlarms groups the relative alarms of the top-level components named
// comp for tr; see alarmCluster.
func (m *matcher) planAlarms(comp string, tr TimeRange) *alarmPlan {
	type class struct {
		key    int
		win    Range
		alarms []*Component
	}
	var classes []*class
	byKey := map[int]*class{}
	for _, ev := range m.eventsForAlarms(comp).list {
		for _, a := range ev.Comps("VALARM") {
			trig, ok := readTrigger(a)
			if !ok || trig.abs {
				continue
			}
			rep := readRepetition(a)
			w := m.anchorRange(trig, rep, tr)
			k := lookBackClass(satAdd(trig.total, rep.span()))
			c := byKey[k]
			if c == nil {
				c = &class{key: k, win: w}
				byKey[k] = c
				classes = append(classes, c)
			}
			c.win = unionRange(c.win, w)
			c.alarms = append(c.alarms, a)
		}
	}
	slices.SortFunc(classes, func(a, b *class) int { return a.key - b.key })
	for len(classes) > maxAlarmClusters {
		// Merge the two neighbours whose classes are closest.
		best := 0
		for i := 1; i+1 < len(classes); i++ {
			if classes[i+1].key-classes[i].key < classes[best+1].key-classes[best].key {
				best = i
			}
		}
		a, b := classes[best], classes[best+1]
		a.win = unionRange(a.win, b.win)
		a.alarms = append(a.alarms, b.alarms...)
		classes = slices.Delete(classes, best+1, best+2)
	}
	plan := &alarmPlan{cluster: map[*Component]int{}}
	for i, c := range classes {
		plan.clusters = append(plan.clusters, &alarmCluster{comp: comp, win: c.win})
		for _, a := range c.alarms {
			plan.cluster[a] = i
		}
	}
	return plan
}

// unionRange returns the smallest range that holds a and b, a zero side
// being open.
func unionRange(a, b Range) Range {
	if a.Start.IsZero() || b.Start.IsZero() {
		a.Start = time.Time{}
	} else if b.Start.Before(a.Start) {
		a.Start = b.Start
	}
	if a.End.IsZero() || b.End.IsZero() {
		a.End = time.Time{}
	} else if b.End.After(a.End) {
		a.End = b.End
	}
	return a
}

// eventsForAlarms returns the top-level components named comp, VEVENT or
// VTODO, as a list and as a set, and the master among them: the first
// without RECURRENCE-ID. They are found once per call and component,
// however many alarms ask.
func (m *matcher) eventsForAlarms(comp string) *alarmEvents {
	if m.alarmEvents[comp] == nil {
		alarmEventScans.Add(1)
		e := &alarmEvents{list: m.cal.Comps(comp), set: map[*Component]bool{}}
		for _, ev := range e.list {
			e.set[ev] = true
			if e.master == nil && ev.Prop("RECURRENCE-ID") == nil {
				e.master = ev
			}
		}
		if m.alarmEvents == nil {
			m.alarmEvents = map[string]*alarmEvents{}
		}
		m.alarmEvents[comp] = e
	}
	return m.alarmEvents[comp]
}

// alarmEvents are the top-level VEVENTs, or VTODOs, of a calendar and
// their master.
type alarmEvents struct {
	list   []*Component
	set    map[*Component]bool
	master *Component
}

// zoneOf returns the value of the named property of c, whose zone nominal
// days are counted in, or def when it is absent or does not parse.
func zoneOf(c *Component, name string, def Value) Value {
	p := c.Prop(name)
	if p == nil {
		return def
	}
	v, err := ParseDateTime(p.Value, p.Params)
	if err != nil {
		return def
	}
	return v
}

// anchorRange returns a range that holds every instance whose start, or
// end with RELATED=END, could make the alarm trigger in tr. It is widened
// by two days of offset changes, for the nominal days of the trigger and
// of its repetitions.
func (m *matcher) anchorRange(trig trigger, rep repetition, tr TimeRange) Range {
	margin := 2 * wallMargin
	var win Range
	if !tr.Start.IsZero() {
		// The last trigger is at the anchor plus the trigger plus the span
		// of the repetitions; it must not be before tr.Start.
		last := satAdd(satAdd(trig.total, rep.span()), margin)
		if win.Start = tr.Start.Add(-last); win.Start.IsZero() {
			win.Start = win.Start.Add(-time.Nanosecond)
		}
	}
	if !tr.End.IsZero() {
		// The first trigger, at the anchor plus the trigger, must be
		// before tr.End.
		win.End = tr.End.Add(satAdd(-trig.total, margin))
	}
	return win
}

// shift returns t moved by days on the wall clock of zone, then by exact
// (RFC 5545, section 3.3.6: "the number of days MUST be added first").
func (m *matcher) shift(t time.Time, zone Value, days int, exact time.Duration) time.Time {
	return expansion{res: m.res, floating: m.floating}.shift(t, zone, days, exact)
}

// shift returns t moved by days on the wall clock of zone, then by exact
// (RFC 5545, section 3.3.6: "the number of days MUST be added first").
func (x expansion) shift(t time.Time, zone Value, days int, exact time.Duration) time.Time {
	if days == 0 {
		return t.Add(exact)
	}
	zone.Date = false
	zone.Wall = x.wallIn(zone, t).AddDate(0, 0, days)
	return x.instant(zone).Add(exact)
}

// firesIn reports whether an alarm that first triggers at first, with the
// repetitions rep counted on the wall clock of zone, triggers in tr.
//
// The repetition at or after tr.Start is found without walking them all.
// With exact steps it is found by division. With nominal days, the
// repetition k lies within 2*wallMargin of first plus k steps of 24-hour
// days, since a wall clock moves from exact time by no more than its
// offsets differ, under 48 hours (a TZOFFSETTO is at most 23:59:59 either
// way); so a binary search over the few candidates that leaves
// decides. Each computed trigger time is charged to the call's budget; once
// that is spent, nothing fires and the call is marked as cut short.
func (m *matcher) firesIn(first time.Time, zone Value, rep repetition, tr TimeRange) bool {
	at := first
	if !tr.Start.IsZero() && first.Before(tr.Start) {
		if rep.count == 0 {
			return false
		}
		step := time.Duration(rep.days)*24*time.Hour + rep.exact
		gap := tr.Start.Sub(first)
		k0 := int64(gap / step)
		if gap%step != 0 {
			k0++
		}
		spread := int64(1)
		if rep.days != 0 {
			spread = int64(2*wallMargin/step) + 2
		}
		if k0-spread > int64(rep.count) {
			return false
		}
		lo, hi := max(1, k0-spread), min(int64(rep.count), k0+spread)
		found := false
		for lo <= hi {
			mid := lo + (hi-lo)/2
			if !m.charge(shiftCost(rep.days)) {
				return false
			}
			t := m.shift(first, zone, int(mid)*rep.days, time.Duration(mid)*rep.exact)
			if t.Before(tr.Start) {
				lo = mid + 1
			} else {
				at, found = t, true
				hi = mid - 1
			}
		}
		if !found {
			return false
		}
	}
	return tr.End.IsZero() || at.Before(tr.End)
}

// alarmCost ranks an alarm by the work its triggers take: an absolute
// trigger that does not repeat, a relative one that does not, then
// repeating ones. Alarms are tried in that order, so cheap ones are not
// kept from matching by the budget the others spend.
func alarmCost(a *Component) int {
	trig, ok := readTrigger(a)
	switch {
	case !ok:
		return 0
	case readRepetition(a).count > 0:
		return 2
	case trig.abs:
		return 0
	}
	return 1
}
