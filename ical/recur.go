// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/teambition/rrule-go"

	"github.com/LukasHirt/groupkit/internal/contentline"
)

// ErrRecurrence reports a VEVENT or VTODO whose recurrence cannot be
// expanded: a malformed RRULE, RDATE, EXDATE, RECURRENCE-ID, DTSTART, DUE
// or DURATION, a VEVENT without DTSTART, or a rule beyond the limits below.
var ErrRecurrence = errors.New("ical: invalid recurrence")

// Limits on what one calendar object may ask for. Its recurrence comes from
// untrusted data.
const (
	// maxOccurrences caps the occurrences examined per object: DTSTART,
	// RDATEs and rule instances together, and separately the overrides.
	maxOccurrences = 10_000
	// maxExDates caps EXDATE values. Removing more occurrences than can be
	// examined has no use. RDATE values are capped at maxRDates.
	maxExDates = maxOccurrences
	// maxWindowYears caps the length of a window.
	maxWindowYears = 100
	// maxEventRuleList caps each BYxxx list of an RRULE. It allows every
	// distinct BYMONTHDAY, positive and negative.
	maxEventRuleList = 62
	// maxPeriodInstances caps the candidates an RRULE has in one period:
	// the days of a period times the times of a day. The rule library
	// builds them all at once.
	maxPeriodInstances = 100_000
	// maxStepsPerInstance caps how many INTERVAL steps an HOURLY, MINUTELY
	// or SECONDLY rule takes, on average, per time of day its BYHOUR,
	// BYMINUTE and BYSECOND allow. With maxOccurrences that bounds the
	// library's stepping to 20,000,000 cheap steps per expansion.
	maxStepsPerInstance = 2_000
	// wallMargin widens the wall-clock range a rule is expanded over. A
	// wall time that occurs twice when clocks go back means its earlier
	// instant, so an occurrence just before a window that starts or ends
	// after the change can have a later wall time than the window's own.
	// Clocks have gone back by up to about a day (Pacific/Kwajalein in
	// 1969, America/Sitka in 1867). Instances in the margin that miss the
	// window do not count towards maxOccurrences.
	wallMargin = 26 * time.Hour
)

func recurErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRecurrence}, a...)...)
}

// Range is a time range. A zero Start or End leaves that side open.
type Range struct {
	// Start and End bound the range. A zero value leaves that side open.
	Start, End time.Time
}

// Occurrence is one instance of an event.
type Occurrence struct {
	// Start and End are instants in UTC. End is exclusive and equals Start
	// for an event without duration.
	Start, End time.Time
	// RecurrenceID is the instant of the instance in the recurrence set,
	// which is where an override was moved from. It is zero for an event
	// that does not recur.
	RecurrenceID time.Time
	// Override is true for an instance taken from a component with a
	// RECURRENCE-ID.
	Override bool
}

// Occurrences returns the occurrences of the calendar's VEVENT that overlap
// win, sorted by start. Other components have none.
//
// An occurrence overlaps when it starts before win.End and ends after
// win.Start; one without duration overlaps when it starts at or after
// win.Start and before win.End. A zero Start or End leaves that side open.
// A recurring event is expanded over at most 100 years, from the later of
// win.Start and its DTSTART, and not past win.End. A window that is wider,
// or open, therefore finds a series only within those 100 years, while
// single events and overrides anywhere in the window are found. A bound at
// the zero time.Time cannot be told from an open side.
//
// At most 10,000 occurrences are examined; past that the result is cut
// short without an error, so a window with more occurrences than that
// returns only its first 10,000. An RRULE with COUNT is expanded from
// DTSTART and every instance counts, so if its DTSTART lies far before the
// window, those 10,000 can run out before it. An HOURLY, MINUTELY or
// SECONDLY rule whose BYHOUR, BYMINUTE and BYSECOND let it through on
// fewer than one in 2,000 of its steps is rejected, since the rule library
// would spend that many steps per instance. So is such a rule that filters
// both times of day and days while its INTERVAL does not divide a day.
//
// The component without RECURRENCE-ID is the master; further ones are
// ignored. Its DTSTART, RDATEs and the instances of its first RRULE make
// the recurrence set, less its EXDATEs; RFC 5545 leaves a DTSTART that the
// rule does not match undefined, and here it is an instance. COUNT counts
// the instances the rule generates, before EXDATE removes any, so such a
// DTSTART comes on top of COUNT.
//
// The rule runs on wall-clock time in DTSTART's zone, so an occurrence
// keeps its local time across a change of offset. For HOURLY and finer
// rules this means the wall times in an hour skipped when clocks go
// forward map to the same instants as those of the next hour and are
// merged with them, and an hour repeated when clocks go back is expanded
// once.
//
// Each occurrence lasts as long as the master: DTEND minus DTSTART as
// instants, else DURATION, else nothing, except that an all-day event
// lasts at least one day when its DTEND is not after DTSTART or it has
// neither, and all-day lengths are counted in days. The weeks and days of
// a DURATION are nominal: they are added on the wall clock of DTSTART's
// zone, so P1D across a change of offset lasts 23 or 25 hours, and the
// hours, minutes and seconds are added after them as exact time (RFC 5545,
// sections 3.3.6 and 3.8.5.3).
//
// A component with RECURRENCE-ID overrides the occurrence at that instant
// with its own DTSTART and length; one that matches no occurrence is
// returned anyway. An override with STATUS:CANCELLED is still returned;
// callers decide what to do with it.
//
// An override whose RECURRENCE-ID has RANGE=THISANDFUTURE also reaches every
// later instance, by RECURRENCE-ID, up to the next such override (RFC 5545,
// sections 3.2.13 and 3.8.4.4): each is moved by the override's DTSTART less
// its RECURRENCE-ID, taken nominally as calendar days and a time of day on
// the wall clock of the RECURRENCE-ID's zone, lasts as long as the override
// and is reported with Override set. Such an override that moves its own
// instance by more than 100 years is an error. An instance that has an
// override of its own keeps that one. Other RANGE values are read as the
// single instance.
//
// To find the instances such an override moves into win, the master is
// expanded over win widened by the override's shift. A large shift, up to
// the 100 years allowed, widens it a lot, and the 10,000 occurrences
// examined then count from the widened start: with a dense series, those
// can run out before the instances that land in win are reached. A shift
// of decades on a daily series is needed for that.
//
// Values are turned into instants by res, or by NewResolver(c) when res is
// nil; floating times and dates use floating, UTC when nil. Occurrences
// only reads c and res, so concurrent calls are safe.
func (c *Calendar) Occurrences(res *Resolver, floating *time.Location, win Range) ([]Occurrence, error) {
	insts, err := c.instances(res, floating, win, "VEVENT")
	if err != nil || len(insts) == 0 {
		return nil, err
	}
	out := make([]Occurrence, len(insts))
	for i, in := range insts {
		out[i] = in.Occurrence
	}
	return out, nil
}

// instance is an occurrence together with the override it comes from, nil
// for one of the master's.
type instance struct {
	Occurrence
	// override is the component the instance is taken from. ranged is true
	// when that is a THISANDFUTURE override reaching a later instance, whose
	// times are moved as RFC 5545, section 3.8.4.4, says.
	override *Component
	ranged   bool
	// row is the row of the VTODO table of RFC 4791, section 9.9, the
	// instance is tested by, rowEvent for a VEVENT. created and completed
	// are the instants of CREATED and COMPLETED, read for the rows without
	// DTSTART and DUE.
	row                todoRow
	created, completed time.Time
}

// rangeOverride is an override whose RECURRENCE-ID has RANGE=THISANDFUTURE
// (RFC 5545, section 3.2.13): it stands for its instance "and all
// subsequent recurrence instances".
type rangeOverride struct {
	comp *Component
	rid  time.Time
	// ridValue is the RECURRENCE-ID as written; the shift is measured in
	// its zone.
	ridValue Value
	// days and exact are how far the override moves its instance: the
	// difference of the calendar dates of RECURRENCE-ID and DTSTART on the
	// wall clock of ridValue's zone, then the rest of the time of day.
	days  int
	exact time.Duration
	// length is how long the override lasts, read as for the master, and
	// startDate whether its DTSTART is a DATE.
	length    length
	startDate bool
	row       todoRow
}

// overrideSet is what the components of a recurring VEVENT or VTODO say: the master,
// the first override of each instance, and the THISANDFUTURE ones among
// them sorted by RECURRENCE-ID.
type overrideSet struct {
	master    *Component
	overrides []instance
	replaced  map[int64]bool
	ranges    []rangeOverride
}

// isThisAndFuture reports whether the RECURRENCE-ID of c has
// RANGE=THISANDFUTURE. THISANDPRIOR, which RFC 5545 deprecates, and any
// other value are read as the default, the single instance.
func isThisAndFuture(c *Component) bool {
	p := c.Prop("RECURRENCE-ID")
	if p == nil {
		return false
	}
	r := p.Params["RANGE"]
	return len(r) > 0 && upperASCII(strings.TrimSpace(r[0])) == "THISANDFUTURE"
}

// readOverrides reads the components of c that x expands into an
// overrideSet. A second override of the same instance is ignored; past
// maxOccurrences overrides the rest are.
func (x expansion) readOverrides(c *Calendar) (overrideSet, error) {
	set := overrideSet{replaced: map[int64]bool{}}
	for _, ev := range c.Comps(x.name()) {
		if ev.Prop("RECURRENCE-ID") == nil {
			if set.master == nil {
				set.master = ev
			}
			continue
		}
		if len(set.replaced) == maxOccurrences {
			continue
		}
		o, err := x.override(ev)
		if err != nil {
			return overrideSet{}, err
		}
		if key := o.RecurrenceID.Unix(); !set.replaced[key] {
			set.replaced[key] = true
			set.overrides = append(set.overrides, instance{Occurrence: o, override: ev, row: rowOf(ev)})
			if isThisAndFuture(ev) {
				r, err := x.rangeOverride(ev, o)
				if err != nil {
					return overrideSet{}, err
				}
				set.ranges = append(set.ranges, r)
			}
		}
	}
	slices.SortStableFunc(set.ranges, func(a, b rangeOverride) int { return a.rid.Compare(b.rid) })
	return set, nil
}

// rangeOverride reads a THISANDFUTURE override whose occurrence is o.
//
// RFC 5545, section 3.8.4.4, moves later instances "by the same time
// difference". The difference is nominal, as recurrence in section 3.3.10
// runs on local time and durations of days in section 3.3.6 are nominal:
// whole calendar days on the wall clock of the RECURRENCE-ID's zone, then
// the rest of the time of day. A daily 10:00 series moved by three days
// stays at 10:00 across a change of offset. An override that moves its
// instance by more than the 100 years a series is expanded over is
// refused.
func (x expansion) rangeOverride(ev *Component, o Occurrence) (rangeOverride, error) {
	if o.Start.After(o.RecurrenceID.AddDate(maxWindowYears, 0, 0)) ||
		o.Start.Before(o.RecurrenceID.AddDate(-maxWindowYears, 0, 0)) {
		return rangeOverride{}, recurErr("THISANDFUTURE override moves more than %d years", maxWindowYears)
	}
	// x.override has read both values already.
	p := ev.Prop("RECURRENCE-ID")
	rid, _ := ParseDateTime(p.Value, p.Params)
	start := rid
	if dt := ev.Prop("DTSTART"); dt != nil {
		start, _ = ParseDateTime(dt.Value, dt.Params)
	}
	l, err := x.length(ev, start)
	if err != nil {
		return rangeOverride{}, err
	}
	from, to := rid.Wall, x.wallIn(rid, o.Start)
	days := int(civilDay(to) - civilDay(from))
	return rangeOverride{comp: ev, rid: o.RecurrenceID, ridValue: rid, days: days,
		exact: to.Sub(from.AddDate(0, 0, days)), length: l, startDate: start.Date, row: rowOf(ev)}, nil
}

// civilDay numbers the calendar day of a wall time labelled UTC.
func civilDay(w time.Time) int64 {
	return time.Date(w.Year(), w.Month(), w.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400
}

// wallIn returns the wall time of instant t in the zone v is written in:
// UTC, its TZID, or the floating location for a DATE or a floating time.
func (x expansion) wallIn(v Value, t time.Time) time.Time {
	if v.UTC {
		return t.UTC()
	}
	return x.res.WallOf(t, v.TZID, x.floating)
}

// moved returns the times of the instance with recurrence instant rid when
// the THISANDFUTURE override g reaches it: rid's wall time moved by g's
// days and time, and g's length from there.
func (x expansion) moved(g *rangeOverride, rid time.Time) (start, end time.Time) {
	v := g.ridValue
	v.Wall = x.wallIn(v, rid).AddDate(0, 0, g.days).Add(g.exact)
	start = x.instant(v)
	v.Date = g.startDate
	return start, x.end(g.length, v, start)
}

// governing returns the THISANDFUTURE override that reaches the instance
// with the given RECURRENCE-ID, or nil. "Subsequent instances are
// determined by their "RECURRENCE-ID" value and not their current
// scheduled start time" (RFC 5545, section 3.8.4.4). Of several, the one
// with the latest RECURRENCE-ID before the instance wins: it redefines the
// rest of the series from its own instance on.
func (s overrideSet) governing(rid time.Time) *rangeOverride {
	i := sort.Search(len(s.ranges), func(i int) bool { return !s.ranges[i].rid.Before(rid) })
	if i == 0 {
		return nil
	}
	return &s.ranges[i-1]
}

// widen returns the window over which the master must be expanded so that
// every instance a THISANDFUTURE override moves into win is found. The
// nominal shifts and lengths are bounded by their exact sizes give or take
// a day of offset changes (wallMargin); sums saturate. A large shift
// widens the window by as much, and the cap on occurrences then counts
// from its widened start (see Occurrences).
func (s overrideSet) widen(win Range) Range {
	var before, after time.Duration
	for _, r := range s.ranges {
		shift := satAdd(time.Duration(r.days)*24*time.Hour, r.exact)
		length := satAdd(satMul(time.Duration(r.length.days), 24*time.Hour), r.length.exact)
		before = max(before, satAdd(satAdd(shift, length), wallMargin))
		after = max(after, satAdd(-shift, wallMargin))
	}
	if !win.Start.IsZero() {
		if win.Start = win.Start.Add(-before); win.Start.IsZero() {
			win.Start = win.Start.Add(-time.Nanosecond)
		}
	}
	if !win.End.IsZero() {
		win.End = win.End.Add(after)
	}
	return win
}

// instances does the work of OccurrencesOf for comp, VEVENT or VTODO, and
// also says which override each occurrence comes from, for Expand.
func (c *Calendar) instances(res *Resolver, floating *time.Location, win Range, comp string) ([]instance, error) {
	if res == nil {
		res = NewResolver(c)
	}
	x := expansion{res: res, floating: floating, comp: comp}
	set, err := x.readOverrides(c)
	if err != nil {
		return nil, err
	}
	out := set.overrides
	if set.master != nil {
		occs, err := x.master(set.master, set.widen(win), set.replaced)
		if err != nil {
			return nil, err
		}
		for _, in := range occs {
			// RFC 5545, section 3.8.4.4: "When the given recurrence
			// instance is rescheduled, all subsequent instances are also
			// rescheduled by the same time difference" and "if the
			// duration of the given recurrence instance is modified, then
			// all subsequence instances are also modified to have this
			// same duration." See rangeOverride for how the difference
			// is measured.
			if g := set.governing(in.RecurrenceID); g != nil && !in.RecurrenceID.IsZero() {
				in.Start, in.End = x.moved(g, in.RecurrenceID)
				in.Override, in.override, in.ranged, in.row = true, g.comp, true, g.row
			}
			out = append(out, in)
		}
	}
	out = slices.DeleteFunc(out, func(in instance) bool { return !in.overlapsIn(win.Start, win.End) })
	slices.SortStableFunc(out, func(a, b instance) int { return a.Start.Compare(b.Start) })
	return out, nil
}

// expansionRange returns the range a recurring master is expanded over: at
// most maxWindowYears from a, the later of the window's start and the
// master's DTSTART, and never past the window's end. A window that starts
// before DTSTART, or leaves its start open, begins at DTSTART; one that
// leaves its end open ends at a plus maxWindowYears.
func expansionRange(win Range, dtstart time.Time) (lo, hi time.Time) {
	lo = dtstart
	if win.Start.After(lo) {
		lo = win.Start
	}
	hi = lo.AddDate(maxWindowYears, 0, 0)
	if !win.End.IsZero() && win.End.Before(hi) {
		hi = win.End
	}
	return lo, hi
}

func overlaps(o Occurrence, lo, hi time.Time) bool {
	if !hi.IsZero() && !o.Start.Before(hi) {
		return false
	}
	if lo.IsZero() {
		return true
	}
	if o.End.After(o.Start) {
		return o.End.After(lo)
	}
	return !o.Start.Before(lo)
}

type expansion struct {
	res      *Resolver
	floating *time.Location
	// comp is the component expanded, VEVENT or VTODO; empty means VEVENT.
	comp string
	// first stops the expansion of the master at its first occurrence that
	// counts, for callers that only ask whether there is one.
	first bool
}

// name returns the component x expands.
func (x expansion) name() string {
	if x.comp == "" {
		return "VEVENT"
	}
	return x.comp
}

// occursIn reports whether any occurrence of the calendar's comp, VEVENT or
// VTODO, overlaps win. It follows the rules of OccurrencesOf but stops at
// the first occurrence that does, so the cost of a hit does not depend on how many
// occurrences the window holds: overrides are tested first, then DTSTART
// and the RDATEs, then the rule is walked only up to its first instance
// that overlaps the window and is neither excluded nor replaced.
func (c *Calendar) occursIn(res *Resolver, floating *time.Location, win Range, comp string) (bool, error) {
	if res == nil {
		res = NewResolver(c)
	}
	x := expansion{res: res, floating: floating, first: true, comp: comp}
	var master *Component
	var overrides []*Component
	for _, ev := range c.Comps(comp) {
		if ev.Prop("RECURRENCE-ID") != nil {
			overrides = append(overrides, ev)
		} else if master == nil {
			master = ev
		}
	}
	// A THISANDFUTURE override moves later instances, so the first-hit walk
	// below, which tests instances at their original times, does not apply.
	if slices.ContainsFunc(overrides, isThisAndFuture) {
		insts, err := c.instances(res, floating, win, comp)
		return len(insts) > 0, err
	}
	// A master that cannot be read makes the whole recurrence unexpandable,
	// whatever its overrides say, so it is read before they are tried.
	var set masterSet
	if master != nil {
		var err error
		if set, err = x.readMaster(master); err != nil {
			return false, err
		}
	}
	replaced := map[int64]bool{}
	hit := false
	for _, ev := range overrides {
		if len(replaced) == maxOccurrences {
			break
		}
		o, err := x.override(ev)
		if err != nil {
			return false, err
		}
		// A second override of the same instance is ignored, as in
		// Occurrences: it neither replaces nor matches.
		if key := o.RecurrenceID.Unix(); !replaced[key] {
			replaced[key] = true
			hit = hit || instance{Occurrence: o, row: rowOf(ev)}.overlapsIn(win.Start, win.End)
		}
	}
	if hit || master == nil {
		return hit, nil
	}
	occs, err := x.expandMaster(set, win, replaced)
	return len(occs) > 0, err
}

func (x expansion) instant(v Value) time.Time {
	return x.res.Instant(v, x.floating)
}

// length is how long each occurrence of a component lasts: whole days on
// the calendar, then an exact duration.
type length struct {
	days  int
	exact time.Duration
}

// length reads how long c lasts from start: DTEND or DURATION for a
// VEVENT, DUE or DURATION for a VTODO.
func (x expansion) length(c *Component, start Value) (length, error) {
	if isTodo(c) {
		return x.todoLength(c, start)
	}
	if p := c.Prop("DTEND"); p != nil {
		end, err := ParseDateTime(p.Value, p.Params)
		if err != nil {
			return length{}, recurErr("DTEND: %w", err)
		}
		if start.Date && end.Date {
			// An all-day DTEND on or before DTSTART is a mistake; the
			// event is read as lasting one day, as without DTEND.
			return length{days: max(1, int((end.Wall.Unix()-start.Wall.Unix())/86400))}, nil
		}
		return length{exact: max(0, x.instant(end).Sub(x.instant(start)))}, nil
	}
	if p := c.Prop("DURATION"); p != nil {
		return durationLength(p)
	}
	if start.Date {
		return length{days: 1}, nil
	}
	return length{}, nil
}

// todoLength reads how long a VTODO lasts from start: to DUE, else for its
// DURATION, else not at all. A VTODO has no default length; a DATE start
// is an instant, unlike an all-day VEVENT. DUE comes first, as in rowOf; a
// DUE before start is read as start.
func (x expansion) todoLength(c *Component, start Value) (length, error) {
	if p := c.Prop("DUE"); p != nil {
		due, err := ParseDateTime(p.Value, p.Params)
		if err != nil {
			return length{}, recurErr("DUE: %w", err)
		}
		if start.Date && due.Date {
			return length{days: max(0, int((due.Wall.Unix()-start.Wall.Unix())/86400))}, nil
		}
		return length{exact: max(0, x.instant(due).Sub(x.instant(start)))}, nil
	}
	if p := c.Prop("DURATION"); p != nil {
		return durationLength(p)
	}
	return length{}, nil
}

// durationLength reads a DURATION property as a length. A duration that is
// not positive is none.
func durationLength(p *Property) (length, error) {
	d, err := ParseDuration(p.Value)
	if err != nil {
		return length{}, recurErr("DURATION: %w", err)
	}
	if d <= 0 {
		return length{}, nil
	}
	// RFC 5545, section 3.3.6: weeks and days are nominal, "The duration
	// of a week or a day depends on its position in the calendar", while
	// hours, minutes and seconds are exact, and "the number of days MUST be
	// added first".
	days := nominalDays(p.Value)
	return length{days: days, exact: d - time.Duration(days)*24*time.Hour}, nil
}

// end returns the end of an occurrence that starts at v, whose instant is
// start. Its days are added to the wall time of v, in v's zone or the
// floating location, and the exact rest to the instant that gives, so a day
// across a change of offset is 23 or 25 hours (RFC 5545, sections 3.3.6
// and 3.8.5.3).
func (x expansion) end(l length, v Value, start time.Time) time.Time {
	if l.days == 0 {
		return start.Add(l.exact)
	}
	v.Wall = v.Wall.AddDate(0, 0, l.days)
	return x.instant(v).Add(l.exact)
}

// nominalDays returns the weeks and days of a DURATION that ParseDuration
// accepts, as days. A negative duration has none.
func nominalDays(raw string) int {
	if strings.HasPrefix(raw, "-") {
		return 0
	}
	days, n := 0, 0
	for i := 0; i < len(raw) && raw[i] != 'T'; i++ {
		switch c := raw[i]; {
		case c >= '0' && c <= '9':
			n = n*10 + int(c-'0')
		case c == 'W':
			days, n = days+7*n, 0
		case c == 'D':
			days, n = days+n, 0
		}
	}
	return days
}

func (x expansion) override(c *Component) (Occurrence, error) {
	p := c.Prop("RECURRENCE-ID")
	rid, err := ParseDateTime(p.Value, p.Params)
	if err != nil {
		return Occurrence{}, recurErr("RECURRENCE-ID: %w", err)
	}
	start := rid
	if p := c.Prop("DTSTART"); p != nil {
		if start, err = ParseDateTime(p.Value, p.Params); err != nil {
			return Occurrence{}, recurErr("DTSTART: %w", err)
		}
	}
	l, err := x.length(c, start)
	if err != nil {
		return Occurrence{}, err
	}
	s := x.instant(start)
	return Occurrence{Start: s, End: x.end(l, start, s), RecurrenceID: x.instant(rid), Override: true}, nil
}

// masterSet is a master component read and checked, ready to be expanded.
// row is its row of the VTODO table, rowEvent for a VEVENT; a VTODO master
// without DTSTART and DUE has no start and only created and completed.
type masterSet struct {
	start              Value
	length             length
	rule               *rrule.ROption
	rdates             []Value
	excluded           map[int64]bool
	row                todoRow
	created, completed time.Time
}

// readMaster reads DTSTART, the length, the first RRULE, the RDATEs and the
// EXDATEs of the master, and fails on any that is not valid.
//
// A VTODO without DTSTART does not recur: RFC 5545, section 3.8.2.4,
// requires DTSTART in "all types of recurring calendar components that
// specify the "RRULE" property", and by section 3.8.5.3 "The "DTSTART"
// property defines the first instance in the recurrence set", which the
// RDATEs and EXDATEs belong to as well. It is one instance
// at DUE, or, without DUE, has no time and is read by untimedMaster.
func (x expansion) readMaster(c *Component) (masterSet, error) {
	row := rowOf(c)
	p := c.Prop("DTSTART")
	switch {
	case p != nil:
	case row == rowEvent:
		return masterSet{}, recurErr("VEVENT without DTSTART")
	case row == rowDue:
		d := c.Prop("DUE")
		due, err := ParseDateTime(d.Value, d.Params)
		if err != nil {
			return masterSet{}, recurErr("DUE: %w", err)
		}
		return masterSet{start: due, row: row}, nil
	default:
		return x.untimedMaster(c, row)
	}
	start, err := ParseDateTime(p.Value, p.Params)
	if err != nil {
		return masterSet{}, recurErr("DTSTART: %w", err)
	}
	l, err := x.length(c, start)
	if err != nil {
		return masterSet{}, err
	}
	var rule *rrule.ROption
	if rules := c.PropAll("RRULE"); len(rules) > 0 {
		// RFC 5545 deprecates more than one RRULE; only the first is used.
		if rule, err = x.parseRule(rules[0].Value, start); err != nil {
			return masterSet{}, err
		}
	}
	rdates, err := dateList(c, "RDATE", maxRDates)
	if err != nil {
		return masterSet{}, err
	}
	exVals, err := dateList(c, "EXDATE", maxExDates)
	if err != nil {
		return masterSet{}, err
	}
	excluded := make(map[int64]bool, len(exVals))
	for _, v := range exVals {
		excluded[x.instant(v).Unix()] = true
	}
	return masterSet{start: start, length: l, rule: rule, rdates: rdates, excluded: excluded, row: row}, nil
}

// master expands the master component and returns its occurrences that
// overlap win, leaving out those in replaced.
func (x expansion) master(c *Component, win Range, replaced map[int64]bool) ([]instance, error) {
	set, err := x.readMaster(c)
	if err != nil {
		return nil, err
	}
	return x.expandMaster(set, win, replaced)
}

func (x expansion) expandMaster(set masterSet, win Range, replaced map[int64]bool) ([]instance, error) {
	if set.row.untimed() {
		// No time of its own: COMPLETED and CREATED decide.
		in := instance{row: set.row, created: set.created, completed: set.completed}
		if in.overlapsIn(win.Start, win.End) {
			return []instance{in}, nil
		}
		return nil, nil
	}
	start, l, rule, rdates, excluded, row := set.start, set.length, set.rule, set.rdates, set.excluded, set.row
	anchor := x.instant(start)
	lo, hi := expansionRange(win, anchor)
	cands := append([]Value{start}, rdates...)
	if x.first {
		// DTSTART or an RDATE inside the window settles it without
		// touching the rule.
		for _, v := range cands {
			s := x.instant(v)
			if key := s.Unix(); excluded[key] || replaced[key] {
				continue
			}
			in := instance{Occurrence: Occurrence{Start: s, End: x.end(l, v, s), RecurrenceID: s}, row: row}
			if inHorizon(s, hi, row) && in.overlapsIn(win.Start, win.End) {
				return []instance{in}, nil
			}
		}
	}
	if rule != nil {
		// The rule runs on wall time in DTSTART's zone. An occurrence
		// that ends after lo starts after lo less its length.
		wallOf := func(t time.Time) time.Time {
			if start.UTC {
				return t.UTC()
			}
			return x.res.WallOf(t, start.TZID, x.floating)
		}
		genLo := start.Wall
		from := lo.AddDate(0, 0, -l.days).Add(-l.exact)
		if g := wallOf(from).Add(-wallMargin); g.After(genLo) {
			genLo = g
		}
		genHi := wallOf(hi).Add(wallMargin)
		keep := func(w time.Time) bool {
			v := start
			v.Wall = w
			s := x.instant(v)
			in := instance{Occurrence: Occurrence{Start: s, End: x.end(l, v, s)}, row: row}
			return inHorizon(s, hi, row) && in.overlapsIn(win.Start, win.End)
		}
		// Excluded and replaced instances count against the cap like any
		// other, as in the full expansion, but only a reported one ends a
		// first-hit walk.
		var stop func(time.Time) bool
		if x.first {
			stop = func(w time.Time) bool {
				v := start
				v.Wall = w
				key := x.instant(v).Unix()
				return !excluded[key] && !replaced[key]
			}
		}
		walls, err := expandWalls(*rule, genLo, genHi, maxOccurrences-len(cands), keep, stop)
		if err != nil {
			return nil, err
		}
		for _, w := range walls {
			v := start
			v.Wall = w
			cands = append(cands, v)
		}
	}

	recurring := rule != nil || len(rdates) > 0
	seen := make(map[int64]bool, len(cands))
	var out []instance
	for _, v := range cands {
		s := x.instant(v)
		key := s.Unix()
		if seen[key] || excluded[key] || replaced[key] {
			continue
		}
		seen[key] = true
		in := instance{Occurrence: Occurrence{Start: s, End: x.end(l, v, s)}, row: row}
		if recurring {
			in.RecurrenceID = s
		}
		if inHorizon(s, hi, row) && in.overlapsIn(win.Start, win.End) {
			out = append(out, in)
		}
	}
	return out, nil
}

// dateList parses the comma-separated DATE and DATE-TIME values of every
// name property, at most limit of them. A PERIOD value gives its start.
func dateList(c *Component, name string, limit int) ([]Value, error) {
	var out []Value
	for _, p := range c.PropAll(name) {
		for raw := range strings.SplitSeq(p.Value, ",") {
			if len(out) == limit {
				return nil, recurErr("more than %d %s values", limit, name)
			}
			raw, _, _ = strings.Cut(raw, "/")
			v, err := ParseDateTime(raw, p.Params)
			if err != nil {
				return nil, recurErr("%s: %w", name, err)
			}
			out = append(out, v)
		}
	}
	return out, nil
}

// maxInterval holds, per frequency, an INTERVAL whose period is longer
// than the years the rule library covers. Larger ones change nothing and
// are cut to it, so the library's arithmetic cannot overflow.
var maxInterval = [...]int64{
	rrule.YEARLY:   10_000,
	rrule.MONTHLY:  120_000,
	rrule.WEEKLY:   530_000,
	rrule.DAILY:    3_700_000,
	rrule.HOURLY:   88_000_000,
	rrule.MINUTELY: 5_300_000_000,
	rrule.SECONDLY: 320_000_000_000,
}

// parseRule parses an RRULE for a component that starts at start. The
// rule runs on wall-clock time labelled UTC. A UTC UNTIL is turned into
// the wall time of DTSTART's zone, and a DATE UNTIL covers its whole day.
func (x expansion) parseRule(raw string, start Value) (*rrule.ROption, error) {
	raw = upperASCII(strings.TrimSpace(raw))
	hasFreq := false
	until := ""
	for part := range strings.SplitSeq(raw, ";") {
		name, val, _ := strings.Cut(part, "=")
		switch name {
		case "FREQ":
			hasFreq = true
		case "UNTIL":
			until = val
		case "DTSTART", "BYEASTER":
			// The rule library knows these; iCalendar does not.
			return nil, recurErr("RRULE: unknown part %s", name)
		}
	}
	if !hasFreq {
		return nil, recurErr("RRULE without FREQ")
	}
	opt, err := rrule.StrToROption(raw)
	if err != nil {
		return nil, recurErr("RRULE: %s", contentline.Clip(err.Error()))
	}
	if opt.Freq < rrule.YEARLY || int(opt.Freq) >= len(maxInterval) {
		return nil, recurErr("RRULE: bad FREQ")
	}
	for _, l := range [][]int{opt.Bysetpos, opt.Bymonth, opt.Bymonthday, opt.Byyearday,
		opt.Byweekno, opt.Byhour, opt.Byminute, opt.Bysecond} {
		if len(l) > maxEventRuleList {
			return nil, recurErr("RRULE list longer than %d", maxEventRuleList)
		}
	}
	if len(opt.Byweekday) > maxEventRuleList {
		return nil, recurErr("RRULE list longer than %d", maxEventRuleList)
	}
	opt.Dtstart = start.Wall
	opt.Interval = max(opt.Interval, 1)
	if lim := maxInterval[opt.Freq]; int64(opt.Interval) > lim {
		opt.Interval = int(lim)
	}
	opt.Count = max(opt.Count, 0)
	opt.Until = time.Time{}
	if until != "" {
		v, err := ParseDateTime(until, nil)
		if err != nil {
			return nil, recurErr("UNTIL: %w", err)
		}
		opt.Until = v.Wall
		switch {
		case v.Date:
			opt.Until = v.Wall.Add(24*time.Hour - time.Second)
		case v.UTC && start.TZID != "":
			opt.Until = x.res.WallOf(v.Wall, start.TZID, x.floating)
		}
	}
	if driftingTimeOfDay(*opt) {
		return nil, recurErr("RRULE: a sub-daily INTERVAL that does not divide a day " +
			"cannot be combined with both time and day filters")
	}
	explicitDefaults(opt)
	if err := checkRule(*opt); err != nil {
		return nil, recurErr("RRULE: %s", contentline.Clip(err.Error()))
	}
	if n := periodInstances(*opt); n > maxPeriodInstances {
		return nil, recurErr("RRULE has more than %d instances in a period", maxPeriodInstances)
	}
	if cycle, hits := stepCost(*opt); hits > 0 && cycle > maxStepsPerInstance*hits {
		return nil, recurErr("RRULE takes more than %d steps per instance", maxStepsPerInstance)
	}
	return opt, nil
}

// checkRule lets the rule library check the bounds of a rule, turning a
// panic into an error.
func checkRule(opt rrule.ROption) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("rule rejected: %v", r)
		}
	}()
	_, err = rrule.NewRRule(opt)
	return err
}

// periodInstances returns how many candidates a rule that went through
// explicitDefaults has in one period: days of the period times times of
// the day.
func periodInstances(opt rrule.ROption) int {
	n := 1
	switch opt.Freq {
	case rrule.YEARLY:
		n = 366
	case rrule.MONTHLY:
		n = 31
	case rrule.WEEKLY:
		n = 7
	}
	for _, l := range [][]int{opt.Byhour, opt.Byminute, opt.Bysecond} {
		n *= max(len(l), 1)
	}
	return n
}

// driftingTimeOfDay reports an HOURLY, MINUTELY or SECONDLY rule, as
// written and before explicitDefaults, that stepCost cannot vouch for.
// When the step does not divide a day, the times of day the steps reach
// differ from one day to the next. If the rule also filters days, the
// library may step through most of every allowed day before it finds an
// allowed time, or find none, until its last year; stepCost averages over
// all days and does not see that. Only the lists the library's stepping
// loop checks count as time filters: BYHOUR for HOURLY, BYHOUR and
// BYMINUTE for MINUTELY, all three for SECONDLY.
func driftingTimeOfDay(opt rrule.ROption) bool {
	if opt.Freq < rrule.HOURLY || 86400%(int64(opt.Interval)*secondsPer(opt.Freq)) == 0 {
		return false
	}
	timeFilter := len(opt.Byhour) > 0 ||
		opt.Freq >= rrule.MINUTELY && len(opt.Byminute) > 0 ||
		opt.Freq == rrule.SECONDLY && len(opt.Bysecond) > 0
	dayFilter := len(opt.Byweekday) > 0 || len(opt.Bymonth) > 0 || len(opt.Bymonthday) > 0 ||
		len(opt.Byyearday) > 0 || len(opt.Byweekno) > 0
	return timeFilter && dayFilter
}

// stepCost describes how an HOURLY, MINUTELY or SECONDLY rule walks
// through the day. The rule library steps by INTERVAL until the time of day
// is one that BYHOUR, BYMINUTE and BYSECOND allow, so it takes cycle steps
// to come back to the same time of day, and hits of those are allowed.
// With no hits it would step for ever. Coarser rules step once a period
// and give (1, 1).
func stepCost(opt rrule.ROption) (cycle, hits int64) {
	if opt.Freq < rrule.HOURLY {
		return 1, 1
	}
	d := opt.Dtstart
	// The steps take the time of day through one residue class modulo g,
	// which has 86400/g members.
	g := gcd(int64(opt.Interval)*secondsPer(opt.Freq), 86400)
	t0 := int64(d.Hour()*3600 + d.Minute()*60 + d.Second())
	// Only the parts finer than the frequency stay fixed at DTSTART's.
	hours, minutes, seconds := allOr(opt.Byhour, 24), allOr(opt.Byminute, 60), allOr(opt.Bysecond, 60)
	if opt.Freq == rrule.HOURLY {
		minutes = []int{d.Minute()}
	}
	if opt.Freq != rrule.SECONDLY {
		seconds = []int{d.Second()}
	}
	// A list may repeat a value; count each time of day once.
	seen := map[int64]bool{}
	for _, h := range hours {
		for _, m := range minutes {
			for _, s := range seconds {
				tod := int64(h*3600 + m*60 + s)
				if (tod-t0)%g == 0 && !seen[tod] {
					seen[tod] = true
					hits++
				}
			}
		}
	}
	return 86400 / g, hits
}

func allOr(l []int, n int) []int {
	if len(l) > 0 {
		return l
	}
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	return all
}

func gcd(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// expandWalls returns the instances of a rule that are wall times in
// [lo, hi) and that keep accepts, at most limit of them. The rule must
// have gone through parseRule.
//
// A rule without COUNT starts at the last of its periods that begins by
// lo, and only instances that keep accepts count towards limit, so the
// margins around a window do not use it up. A rule with COUNT is expanded
// from DTSTART and every instance counts. With stop set, the walk ends at
// the first instance that keep accepts and stop approves.
func expandWalls(opt rrule.ROption, lo, hi time.Time, limit int, keep func(time.Time) bool, stop func(time.Time) bool) ([]time.Time, error) {
	if _, hits := stepCost(opt); limit <= 0 || hits == 0 || !opt.Dtstart.Before(hi) {
		return nil, nil
	}
	counted := opt.Count > 0
	if !counted {
		opt = shiftStart(opt, lo)
	}
	years := cycleYears(hi)
	opt.Dtstart = opt.Dtstart.AddDate(years, 0, 0)
	if opt.Dtstart.IsZero() {
		// The rule library reads a zero DTSTART as "now", but truncates
		// it to the second only after that check.
		opt.Dtstart = opt.Dtstart.Add(time.Nanosecond)
	}
	if opt.Until.IsZero() || opt.Until.After(hi) {
		opt.Until = hi
	}
	opt.Until = opt.Until.AddDate(years, 0, 0)
	lo, hi = lo.AddDate(years, 0, 0), hi.AddDate(years, 0, 0)

	var out []time.Time
	n := 0
	_, err := expandRule(opt, hi, func(t time.Time) bool {
		kept, done := false, false
		if !t.Before(lo) {
			w := t.AddDate(-years, 0, 0)
			if kept = keep(w); kept {
				out = append(out, w)
				done = stop != nil && stop(w)
			}
		}
		if kept || counted {
			n++
		}
		return n < limit && !done
	})
	if err != nil {
		return nil, recurErr("RRULE: %s", contentline.Clip(err.Error()))
	}
	return out, nil
}

// cycleYears returns how many years to move a rule expanded up to hi.
// The rule library looks for a rule's next instance up to its last year,
// however far that is. Moving every time by whole 400-year cycles of the
// Gregorian calendar, which keeps weekdays and leap days in place, brings
// hi within 400 years of that year, so no search runs much past hi.
func cycleYears(hi time.Time) int {
	if y := hi.Year(); y < rrule.MAXYEAR {
		return (rrule.MAXYEAR - y) / 400 * 400
	}
	return 0
}

// shiftStart moves the start of a rule without COUNT forward by whole
// periods, to the latest start of one of its periods at or before lo,
// which leaves its instances from there on unchanged. The rule must have
// gone through explicitDefaults. A YEARLY or MONTHLY rule starts on the
// first of a month, so moving it by months cannot overflow the day; a
// WEEKLY one at the start of its week, so that week is whole.
func shiftStart(opt rrule.ROption, lo time.Time) rrule.ROption {
	d := opt.Dtstart
	if !d.Before(lo) {
		return opt
	}
	interval := int64(opt.Interval)
	switch opt.Freq {
	case rrule.YEARLY, rrule.MONTHLY:
		opt = shiftMonths(opt, monthIndex(lo))
	case rrule.WEEKLY:
		back := (mondayFirst(d.Weekday()) - opt.Wkst.Day() + 7) % 7
		week := time.Date(d.Year(), d.Month(), d.Day()-back, 0, 0, 0, 0, time.UTC)
		if t, ok := advance(week, lo, interval*7*86400); ok {
			opt.Dtstart = t
		}
	default:
		if t, ok := advance(d, lo, interval*secondsPer(opt.Freq)); ok {
			opt.Dtstart = t
		}
	}
	return opt
}

// secondsPer returns the seconds in one period of a DAILY or finer rule.
func secondsPer(f rrule.Frequency) int64 {
	switch f {
	case rrule.DAILY:
		return 86400
	case rrule.HOURLY:
		return 3600
	case rrule.MINUTELY:
		return 60
	}
	return 1
}

// advance returns base moved forward by the most whole periods of the
// given seconds that keep it at or before lo, and false if that is none.
func advance(base, lo time.Time, period int64) (time.Time, bool) {
	k := (lo.Unix() - base.Unix()) / period
	if k <= 0 {
		return base, false
	}
	return time.Unix(base.Unix()+k*period, 0).UTC(), true
}

// satAdd adds two durations, saturating instead of overflowing.
func satAdd(a, b time.Duration) time.Duration {
	c := a + b
	switch {
	case a > 0 && b > 0 && c < 0:
		return math.MaxInt64
	case a < 0 && b < 0 && c >= 0:
		return math.MinInt64
	}
	return c
}

// satMul multiplies a non-negative duration by a positive one, saturating.
func satMul(a, b time.Duration) time.Duration {
	if a != 0 && b != 0 && a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}
