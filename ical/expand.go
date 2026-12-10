// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package ical

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LukasHirt/groupkit/internal/contentline"
)

// ErrExpandTooLarge reports an expansion whose result would be larger than
// Expand allows: 16 MiB of iCalendar text, or more lines than Parse reads.
var ErrExpandTooLarge = errors.New("ical: expanded data too large")

// maxExpandedBytes caps the text Expand writes. Each instance copies the
// master, so a large master times 10,000 instances would otherwise make
// gigabytes out of a small object.
const maxExpandedBytes = 16 << 20

// maxExpandedLines caps the lines Expand writes, so that its result parses
// again: Parse reads at most this many.
var maxExpandedLines = contentline.DefaultLimits.MaxLines

const (
	utcLayout   = "20060102T150405Z"
	localLayout = "20060102T150405"
	dateLayout  = "20060102"
)

// Expand implements CALDAV:expand (RFC 4791, section 9.6.5) for the VEVENTs
// or the VTODOs of one calendar object resource. data is the object as
// stored and win the time range of the expand element; a zero Start or End
// leaves that side open, as in Occurrences. An object with a VEVENT has its
// VEVENTs expanded; one without a VEVENT has its VTODOs expanded. Below, a
// VEVENT stands for either; OccurrencesOf says how a VTODO recurs, how long
// it lasts and when it overlaps a range.
//
// The section's rules, and how they are met:
//
//   - "the server MUST expand the recurrence set into calendar components
//     that define exactly one recurrence instance, and MUST return only those
//     whose scheduled time intersect a specified time range." The instances
//     are those OccurrencesOf returns for win, so the same limits apply (100
//     years, 10,000 occurrences) and an EXDATE removes one. An instance
//     taken from an override is a copy of the override; any other is a copy
//     of the master with DTSTART, and DTEND or, in a VTODO, DUE if it has
//     one, moved to the instance. A DURATION is kept, rewritten only as the
//     next rule says.
//   - "The server MUST use the same logic as defined for CALDAV:time-range
//     to determine if a recurrence instance intersects the specified time
//     range." OccurrencesOf applies the rules of section 9.9, for VEVENT and
//     for VTODO.
//   - "Recurring components, other than the initial instance, MUST include
//     a RECURRENCE-ID property indicating which instance they refer to."
//     Every instance of a recurring event gets one, the first included.
//   - "The returned calendar components MUST NOT use recurrence properties
//     (i.e., EXDATE, EXRULE, RDATE, and RRULE)": they are removed. So is a
//     RANGE parameter on RECURRENCE-ID, since each instance is exactly one.
//   - They "MUST NOT have reference to or include VTIMEZONE components.
//     Date and local time with reference to time zone information MUST be
//     converted into date with UTC time." Every value with a TZID parameter
//     is turned into UTC, using res, and loses the parameter; the VTIMEZONEs
//     are then left out, since nothing refers to them. A DURATION with
//     weeks or days next to such a DTSTART is nominal in the old zone, so
//     it is rewritten as the instance's exact length in hours, minutes and
//     seconds, and the instance read on its own ends where it did. For the
//     same reason a relative TRIGGER with weeks or days in a VALARM, when
//     the time it refers to has a TZID, is rewritten as its exact offset,
//     such as -PT23H for -P1D across a change of offset, so the alarm
//     fires when it did; in a VTODO, RELATED=END refers to DUE. The
//     DURATION between the repetitions of an alarm
//     is kept: with days, its steps across a change of offset differ in
//     length, which one DURATION cannot say. DATE values and floating
//     times have no time zone reference and stay as they are.
//
// A VEVENT that does not recur is its own single instance: it is returned
// only when it overlaps win, with its times converted as above, and
// without a RECURRENCE-ID. When nothing overlaps, the result is the
// VCALENDAR without any VEVENT. When the object has one VEVENT (or VTODO)
// that does not recur, overlaps win and refers to no time zone, data
// itself is returned, byte for byte. Objects with neither VEVENT nor VTODO,
// such as journals, are returned unchanged. A master VEVENT without DTSTART
// has no instance, so the result then holds no VEVENT at all, the same
// answer Matches gives for the object. A VTODO without DTSTART does not
// recur and keeps its DUE; one with neither DTSTART nor DUE is returned as
// it is when the VTODO table of section 9.9 says it overlaps win.
//
// An override with RANGE=THISANDFUTURE reaches the later instances as
// Occurrences describes. Each of them is a copy of that override with
// DTSTART, DTEND or, in a VTODO, DUE if it has one, and RECURRENCE-ID set
// to the instance, so it takes the override's property values (RFC 5545,
// section 3.8.4.4). A copy of an override without DTSTART gets one, taken
// from its RECURRENCE-ID and moved to the instance.
//
// Only the first master is expanded, as in Occurrences; further ones are
// left out. Overrides that miss win are left out.
//
// Values are turned into instants by res, or by NewResolver for the parsed
// data when res is nil. Floating times and dates are read in UTC.
//
// The error wraps ErrInvalid when data does not parse, ErrRecurrence when
// the recurrence cannot be expanded and ErrExpandTooLarge when the result
// would be over 16 MiB or 100,000 lines.
func Expand(data []byte, res *Resolver, win Range) ([]byte, error) {
	cal, err := Parse(data)
	if err != nil {
		return nil, err
	}
	comp, ok := expandedComponent(cal)
	if !ok {
		return data, nil
	}
	if res == nil {
		res = NewResolver(cal)
	}
	var master *Component
	for _, ev := range cal.Comps(comp) {
		if ev.Prop("RECURRENCE-ID") == nil {
			master = ev
			break
		}
	}
	// A single event is a recurrence set of one instance, so it goes
	// through the same overlap test: "MUST return only those whose
	// scheduled time intersect a specified time range" (section 9.6.5).
	// A VEVENT master without DTSTART has no time and so, as in Matches, no
	// instance, nor do its overrides. A VTODO without one is read by the
	// rows of the VTODO table that have none.
	var insts []instance
	if master == nil || master.Prop("DTSTART") != nil || isTodo(master) {
		if insts, err = cal.instances(res, nil, win, comp); err != nil {
			return nil, err
		}
	}
	if len(insts) > 0 && len(cal.Comps(comp)) == 1 && !isRecurring(cal, comp) && !refersToZones(cal) {
		return data, nil
	}

	b := foldLine(nil, "BEGIN:"+cal.Name)
	for _, p := range cal.Props {
		b = foldLine(b, p.line())
	}
	// lines counts the lines written; the closing END line is one more.
	lines := bytes.Count(b, []byte{'\n'}) + 1
	add := func(c *Component) error {
		n := len(b)
		b = c.appendTo(b)
		if len(b) > maxExpandedBytes {
			return fmt.Errorf("%w: more than %d bytes", ErrExpandTooLarge, maxExpandedBytes)
		}
		if lines += bytes.Count(b[n:], []byte{'\n'}); lines > maxExpandedLines {
			return fmt.Errorf("%w: more than %d lines", ErrExpandTooLarge, maxExpandedLines)
		}
		return nil
	}
	done := false
	for _, ch := range cal.Children {
		switch {
		case contentline.EqualFoldASCII(ch.Name, "VTIMEZONE"):
			// RFC 4791, section 9.6.5: no VTIMEZONE in the result.
		case contentline.EqualFoldASCII(ch.Name, comp):
			if done {
				continue
			}
			done = true
			for _, in := range insts {
				c, err := instanceComponent(res, master, in)
				if err != nil {
					return nil, err
				}
				if err := add(c); err != nil {
					return nil, err
				}
			}
		default:
			c := clone(ch)
			zonesToUTC(res, c)
			if err := add(c); err != nil {
				return nil, err
			}
		}
	}
	return foldLine(b, "END:"+cal.Name), nil
}

// expandedComponent returns the component Expand and LimitRecurrenceSet
// work on: VEVENT when cal has one, else VTODO when it has one. RFC 4791,
// section 4.1, puts one type of component in an object.
func expandedComponent(cal *Calendar) (string, bool) {
	for _, name := range []string{"VEVENT", "VTODO"} {
		if len(cal.Comps(name)) > 0 {
			return name, true
		}
	}
	return "", false
}

// isRecurring reports whether the comp components of cal form a recurrence
// set rather than one plain event or task: one has an RRULE, RDATE or
// EXDATE, or there is an override.
func isRecurring(cal *Calendar, comp string) bool {
	for _, ev := range cal.Comps(comp) {
		for _, name := range []string{"RRULE", "RDATE", "EXDATE", "RECURRENCE-ID"} {
			if ev.Prop(name) != nil {
				return true
			}
		}
	}
	return false
}

// refersToZones reports whether cal has a VTIMEZONE or a TZID parameter
// anywhere, so that Expand has something to convert or leave out.
func refersToZones(cal *Calendar) bool {
	var walk func(c *Component) bool
	walk = func(c *Component) bool {
		if contentline.EqualFoldASCII(c.Name, "VTIMEZONE") {
			return true
		}
		for _, p := range c.Props {
			if _, ok := p.Params["TZID"]; ok {
				return true
			}
		}
		return slices.ContainsFunc(c.Children, walk)
	}
	return walk(&cal.Component)
}

// instanceComponent builds the component for one expanded instance: a copy
// of its own override, or a copy of the master or of the THISANDFUTURE
// override that reaches it, moved to the instance.
func instanceComponent(res *Resolver, master *Component, in instance) (*Component, error) {
	var c *Component
	switch {
	case in.override != nil && !in.ranged:
		c = clone(in.override)
		exactDuration(c, in)
		exactTriggers(res, c, in)
		if p := c.Prop("RECURRENCE-ID"); p != nil {
			delete(p.Params, "RANGE")
		}
	case in.override != nil:
		c = clone(in.override)
		exactDuration(c, in)
		exactTriggers(res, c, in)
		if err := moveInstance(c, in); err != nil {
			return nil, err
		}
	case master != nil:
		c = clone(master)
		exactDuration(c, in)
		exactTriggers(res, c, in)
		if err := moveInstance(c, in); err != nil {
			return nil, err
		}
	default:
		return nil, recurErr("instance without a component")
	}
	c.Props = slices.DeleteFunc(c.Props, func(p Property) bool {
		return p.is("RRULE") || p.is("RDATE") || p.is("EXDATE") || p.is("EXRULE")
	})
	zonesToUTC(res, c)
	return c, nil
}

// exactDuration rewrites the DURATION of c, a copy whose DTSTART has a
// TZID and is about to be written in UTC, when it has weeks or days. Those
// are nominal on the wall clock of the zone (RFC 5545, section 3.3.6), so
// read from a UTC DTSTART they would mean 24 hours a day and the instance
// would end elsewhere across a change of offset. The DURATION is kept as
// a property, the form the client stored, and given the instance's exact
// length in hours, minutes and seconds. It must run before DTSTART is
// rewritten.
func exactDuration(c *Component, in instance) {
	start, dur := c.Prop("DTSTART"), c.Prop("DURATION")
	if start == nil || dur == nil || nominalDays(dur.Value) == 0 {
		return
	}
	if v, err := ParseDateTime(start.Value, start.Params); err != nil || v.Date || v.UTC || v.TZID == "" {
		return
	}
	dur.Value = formatExactDuration(in.End.Sub(in.Start))
}

// exactTriggers rewrites the relative TRIGGERs with weeks or days in the
// VALARMs of c, a copy whose times are about to be written in UTC, when
// the time they refer to has a TZID. RFC 5545, section 3.3.6, makes those
// days nominal in that zone; read from a UTC time they would mean 24 hours
// a day, and a client would fire the alarm an hour off across a change of
// offset. Each becomes its exact offset from the instance's start, or end
// for RELATED=END, with its sign, as MatchFilter computes it. It must run
// before the times of c are rewritten.
//
// The DURATION between the repetitions of an alarm is left as it is: with
// days, the steps across a change of offset differ in length, and one
// DURATION cannot say that.
func exactTriggers(res *Resolver, c *Component, in instance) {
	start := zoneOf(c, "DTSTART", zoneOf(c, "RECURRENCE-ID", Value{UTC: true}))
	x := expansion{res: res}
	for _, a := range c.Children {
		if !contentline.EqualFoldASCII(a.Name, "VALARM") {
			continue
		}
		trig, ok := readTrigger(a)
		if !ok || trig.abs || trig.days == 0 {
			continue
		}
		zone, anchor := start, in.Start
		if trig.end {
			zone, anchor = zoneOf(c, endProp(c), start), in.End
		}
		if zone.Date || zone.UTC || zone.TZID == "" {
			continue
		}
		a.Prop("TRIGGER").Value = formatSignedDuration(x.shift(anchor, zone, trig.days, trig.exact).Sub(anchor))
	}
}

// formatSignedDuration writes a length as an accurate DURATION with a
// minus sign when it is negative, such as -PT23H.
func formatSignedDuration(d time.Duration) string {
	if d < 0 {
		return "-" + formatExactDuration(-d)
	}
	return formatExactDuration(d)
}

// formatExactDuration writes a non-negative length as an accurate DURATION,
// such as PT23H30M.
func formatExactDuration(d time.Duration) string {
	d = max(0, d).Truncate(time.Second)
	if d == 0 {
		return "PT0S"
	}
	b := []byte("PT")
	for _, u := range []struct {
		unit time.Duration
		sign byte
	}{{time.Hour, 'H'}, {time.Minute, 'M'}, {time.Second, 'S'}} {
		if n := d / u.unit; n > 0 {
			b = strconv.AppendInt(b, int64(n), 10)
			b = append(b, u.sign)
			d -= n * u.unit
		}
	}
	return string(b)
}

// moveInstance sets DTSTART, DTEND or, in a VTODO, DUE when there is one,
// and RECURRENCE-ID of c, a copy of the master or of a THISANDFUTURE
// override, to the instance.
// RECURRENCE-ID takes the form of DTSTART when c has none (RFC 5545,
// section 3.8.4.4: it "MUST have the same value type as the "DTSTART"
// property") and loses any RANGE.
func moveInstance(c *Component, in instance) error {
	rid := c.Prop("RECURRENCE-ID")
	if c.Prop("DTSTART") == nil {
		// An override may leave DTSTART out; its instance starts at its
		// RECURRENCE-ID. The master always has one, or it would not have
		// been read.
		if rid == nil {
			if isTodo(c) {
				// A VTODO without DTSTART does not recur: it stays at its
				// DUE, if any (RFC 5545, section 3.8.2.4).
				return nil
			}
			return recurErr("VEVENT without DTSTART")
		}
		dt := cloneProps([]Property{*rid})[0]
		dt.Group, dt.Name = "", "DTSTART"
		delete(dt.Params, "RANGE")
		c.Props = append(c.Props, dt)
		rid = c.Prop("RECURRENCE-ID")
	}
	start := c.Prop("DTSTART")
	kind := valueKind(*start)
	setTime(start, kind, in.Start)
	if end := c.Prop(endProp(c)); end != nil {
		setTime(end, valueKind(*end), in.End)
	}
	if in.RecurrenceID.IsZero() {
		return nil
	}
	if rid != nil {
		delete(rid.Params, "RANGE")
		setTime(rid, valueKind(*rid), in.RecurrenceID)
		return nil
	}
	p := Property{Name: "RECURRENCE-ID"}
	if kind == kindDate {
		p.Params = map[string][]string{"VALUE": {"DATE"}}
	}
	setTime(&p, kind, in.RecurrenceID)
	idx := slices.IndexFunc(c.Props, func(p Property) bool { return p.is("DTSTART") })
	c.Props = slices.Insert(c.Props, idx+1, p)
	return nil
}

type timeKind int

const (
	kindUTC timeKind = iota
	kindFloating
	kindDate
)

// valueKind says how a DATE or DATE-TIME property is written. A value with
// a TZID counts as UTC, which it is turned into. The property has been read
// by Occurrences already, so it parses.
func valueKind(p Property) timeKind {
	v, _ := ParseDateTime(p.Value, p.Params)
	switch {
	case v.Date:
		return kindDate
	case v.UTC || v.TZID != "":
		return kindUTC
	}
	return kindFloating
}

// setTime writes the instant t into p in the given form and drops its
// TZID. Floating times and dates are read in UTC by Expand, so their wall
// time is t in UTC.
func setTime(p *Property, kind timeKind, t time.Time) {
	t = t.UTC()
	switch kind {
	case kindDate:
		p.Value = t.Format(dateLayout)
	case kindFloating:
		p.Value = t.Format(localLayout)
	default:
		p.Value = t.Format(utcLayout)
	}
	delete(p.Params, "TZID")
}

// zonesToUTC turns every value with a TZID parameter in c and its children
// into UTC and removes the parameter (RFC 4791, section 9.6.5). Each value
// of a list and both ends of a PERIOD are converted; a part that is not a
// local DATE-TIME, such as a DURATION, is kept as it is.
func zonesToUTC(res *Resolver, c *Component) {
	for i := range c.Props {
		p := &c.Props[i]
		if _, ok := p.Params["TZID"]; !ok {
			continue
		}
		vals := strings.Split(p.Value, ",")
		for j, v := range vals {
			parts := strings.Split(v, "/")
			for k, part := range parts {
				dt, err := ParseDateTime(part, p.Params)
				if err == nil && !dt.Date && !dt.UTC && dt.TZID != "" {
					parts[k] = res.Instant(dt, nil).Format(utcLayout)
				}
			}
			vals[j] = strings.Join(parts, "/")
		}
		p.Value = strings.Join(vals, ",")
		delete(p.Params, "TZID")
	}
	for _, ch := range c.Children {
		zonesToUTC(res, ch)
	}
}

// LimitRecurrenceSet implements CALDAV:limit-recurrence-set (RFC 4791,
// section 9.6.6) for the VEVENTs, or without them the VTODOs, of one
// calendar object resource: it keeps the master and every other component
// and leaves out the overrides that do not affect win. A zero Start or End
// of win leaves that side open. For a VTODO, read VEVENT below as VTODO;
// its times and its overlap are those of OccurrencesOf.
//
// The section's rules, and how they are met:
//
//   - "the server MUST return, in addition to the "master component", only
//     the "overridden components" that impact a specified time range. An
//     overridden component impacts a time range if its current start and
//     end times overlap the time range, or if the original start and end
//     times -- the ones that would have been used if the instance were not
//     overridden -- overlap the time range." The current times are the
//     override's own; the original ones start at its RECURRENCE-ID and last
//     as long as the master's instances, or as the override when there is
//     no master.
//   - "The server MUST use the same logic as defined for CALDAV:time-range"
//     (section 9.9): the overlap rules of OccurrencesOf.
//   - "Overridden components that have a RANGE parameter on their
//     RECURRENCE-ID property ... MUST be included" when "some of those
//     instances may fall within the specified time range or may have
//     originally fallen within the specified time range prior to being
//     overridden". A THISANDFUTURE override is kept when one of the later
//     instances it reaches, as Occurrences describes, overlaps win at its
//     moved times or at its original ones. Other RANGE values are read as
//     the single instance.
//
// The VTIMEZONEs are kept: the result is still a recurrence set in its own
// zones. When no override is left out, data itself is returned, byte for
// byte; otherwise the object is encoded again without them. Objects with
// neither VEVENT nor VTODO are returned unchanged.
//
// Values are turned into instants by res, or by NewResolver for the parsed
// data when res is nil. Floating times and dates are read in UTC.
//
// The error wraps ErrInvalid when data does not parse and ErrRecurrence
// when the master or an override cannot be read.
func LimitRecurrenceSet(data []byte, res *Resolver, win Range) ([]byte, error) {
	cal, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if res == nil {
		res = NewResolver(cal)
	}
	comp, ok := expandedComponent(cal)
	if !ok {
		return data, nil
	}
	x := expansion{res: res, comp: comp}
	var overrides []*Component
	for _, ev := range cal.Comps(comp) {
		if ev.Prop("RECURRENCE-ID") != nil {
			overrides = append(overrides, ev)
		}
	}
	if len(overrides) == 0 {
		return data, nil
	}
	set, err := x.readOverrides(cal)
	if err != nil {
		return nil, err
	}
	var masterLen *length
	// masterRow is the row of the VTODO table the master's instances are
	// tested by; rowEvent for a VEVENT.
	masterRow := rowEvent
	reaches := map[*Component]bool{}
	// A master without DTSTART has no instances anchored on it: a VEVENT
	// has none at all, as in Expand and Matches, and a VTODO does not recur
	// (RFC 5545, section 3.8.2.4). So each override is decided on its own
	// times and length.
	if set.master != nil && set.master.Prop("DTSTART") != nil {
		ms, err := x.readMaster(set.master)
		if err != nil {
			return nil, err
		}
		masterLen, masterRow = &ms.length, ms.row
		if len(set.ranges) > 0 {
			// The later instances a THISANDFUTURE override reaches, at
			// their original times and at their moved ones.
			orig, err := x.expandMaster(ms, win, set.replaced)
			if err != nil {
				return nil, err
			}
			for _, o := range orig {
				if g := set.governing(o.RecurrenceID); g != nil && !o.RecurrenceID.IsZero() {
					reaches[g.comp] = true
				}
			}
			insts, err := cal.instances(res, nil, win, comp)
			if err != nil {
				return nil, err
			}
			for _, in := range insts {
				if in.ranged {
					reaches[in.override] = true
				}
			}
		}
	}
	drop := map[*Component]bool{}
	for _, ev := range overrides {
		if reaches[ev] {
			continue
		}
		cur, err := x.override(ev)
		if err != nil {
			return nil, err
		}
		if (instance{Occurrence: cur, row: rowOf(ev)}).overlapsIn(win.Start, win.End) {
			continue
		}
		p := ev.Prop("RECURRENCE-ID")
		rid, _ := ParseDateTime(p.Value, p.Params) // read by x.override
		l, row := masterLen, masterRow
		if l == nil {
			row = rowOf(ev)
			own, err := x.length(ev, rid)
			if err != nil {
				return nil, err
			}
			l = &own
		}
		orig := instance{Occurrence: Occurrence{Start: cur.RecurrenceID, End: x.end(*l, rid, cur.RecurrenceID)}, row: row}
		if orig.overlapsIn(win.Start, win.End) {
			continue
		}
		drop[ev] = true
	}
	if len(drop) == 0 {
		return data, nil
	}
	cal.Children = slices.DeleteFunc(cal.Children, func(c *Component) bool { return drop[c] })
	return cal.Encode(), nil
}
