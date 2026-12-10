<!--
SPDX-FileCopyrightText: 2026 groupkit contributors

SPDX-License-Identifier: Apache-2.0
-->

# The iCalendar package

`ical` parses and validates calendar object resources and answers calendar
queries against them. A query can ask for time ranges, which means expanding
recurrences, applying overrides and mapping time zones, and it can ask for
text matches. This document lists what the package accepts, how it reads
times, and the limits it puts on untrusted input.

Every limit below comes from a constant in the package. When input goes over
a limit, the package either returns an error or ignores the part that broke
it, and each section says which.

## Validation

`Validate(data, allowed)` checks the rules for a stored calendar object
resource (RFC 4791, section 4.1) and returns its UID and component type.

| Rule | Error it wraps |
|---|---|
| The data is one `BEGIN:VCALENDAR` ... `END:VCALENDAR` block whose BEGIN and END lines nest, with no empty component name and no VCALENDAR inside it | `ErrInvalid` |
| `VERSION:2.0` (surrounding white space ignored) and a `PRODID`, which may be empty | `ErrInvalid` |
| No `METHOD` | `ErrInvalid` and `ErrRestriction` |
| At least one component besides VTIMEZONE, and all of those of one type | `ErrInvalid`, and for mixed types also `ErrRestriction` |
| That type is in `allowed`; an empty or nil list means VEVENT only | `ErrUnsupportedComponent` |
| Every one of those components has the same UID, and none is empty | `ErrUID`, and for differing UIDs also `ErrRestriction` |
| Every VEVENT, master and override alike, has a non-empty `DTSTART`. Other types, such as VTODO, are not checked | `ErrMissingStart`, which also wraps `ErrInvalid` |

<!-- claim: TestValidateRequiresEventStart -->
<!-- claim: TestValidateRestrictionMarker -->
`ErrRestriction` marks data that breaks an RFC 4791 section 4.1 restriction,
and the server answers it with `valid-calendar-object-resource`. The data may
have other faults too. An error without it is an RFC 5545 problem, and the
server answers `valid-calendar-data`. The `ErrMissingStart` message says
whether the master or an override, by its RECURRENCE-ID, lacks the `DTSTART`.

RFC 5545, section 3.6.1, makes `DTSTART` required in a VEVENT unless the object
specifies `METHOD`, and RFC 4791, section 4.1, forbids `METHOD` in a stored
object, so a stored event always needs a start. `Validate` is for writes. It
changes only what a `PUT` accepts: the package reads and queries an object
without it, so an event stored without a `DTSTART` is still served.

Lines are parsed with a limit of 100,000 physical lines and 16 MiB per
unfolded line. The caller has to bound the size of the whole object.

Names of components, properties and parameters may be in any case. Only
ASCII letters are folded. A non-ASCII lookalike such as `ı` (U+0131) or `ſ`
(U+017F) never stands for `I` or `S`, so `BEGIN:VTıMEZONE` is not a
VTIMEZONE. The same rule applies to VALUE parameters and RRULE text.

`Parse` checks the structure only. It does not check the rules in the
table, apart from the first row.

## Encoding

`Encode` on a `Calendar` or a `Component` writes it back as iCalendar text.
Lines end in CRLF and are folded at 75 octets, and a fold never splits a
UTF-8 character. Parameters come out in name order. A parameter value that
holds a comma, a semicolon or a colon is quoted, and a double quote inside a
parameter value is dropped, since the syntax has no way to write one.

Parsing the output of `Encode` gives the same tree. Names are already upper
case after `Parse`, repeated parameters have been merged into one, and the
fold points of the input are forgotten, so the text can differ from the
input while the tree is the same. Input that is already in this form, with
CRLF endings, parameters in name order and no line over 75 octets, comes out
byte for byte.

<!-- claim: TestEncodeKeepsGroups -->
A content line with a group, such as `X.DTSTART`, keeps it in
`Property.Group` and is written back with it. iCalendar has no groups
(RFC 5545, section 3.1), so such a line is not the property of its name.
`Prop`, `PropAll`, filters and recurrence skip it, and it is never read as
a BEGIN or END line.

`Encode` does not check anything. A component built by hand has to keep to
the syntax: names must be tokens, and a value must not contain a line break.

## Splitting a file

A calendar file exported by a client holds many events in one VCALENDAR,
while a collection stores one object per UID. `Split(data)` cuts such a file
into those objects, in the order the UIDs first appear in the file. Each
`Object` has the UID and a `Calendar` to encode and store.

- Components with the same UID go into one object, so a recurring master
  and its overrides stay together.
- Each object gets a copy of every VTIMEZONE whose TZID one of its
  components refers to, in any property and at any depth, with white space
  around the TZID ignored. When a file has several VTIMEZONEs with one TZID,
  all of them are copied, in file order.
- The file's top-level properties are copied to every object, except
  METHOD, which a stored object must not carry.
- A component without a UID becomes an object of its own, with an empty
  UID. `Validate` refuses such an object, and so does one that mixes
  component types under one UID or has a VEVENT without a `DTSTART`.
- Objects share no memory, so one can be changed without touching another.

`Split` checks the structure as `Parse` does and returns `ErrInvalid` for
the same input. It has no limit on the number of lines, since a file of
thousands of events goes past the limit of `Parse`; the caller bounds the
size of the file in bytes. The 16 MiB limit on one unfolded line still
holds.

## Time zones

A `Resolver` turns DATE and DATE-TIME values into instants. It looks up a
TZID in this order:

1. The VTIMEZONEs of the calendar object (see the next section).
2. The Windows zone names from CLDR release 46.1, in any ASCII case, such
   as `W. Europe Standard Time`.
3. The system zone database, with the name as given.
4. The zone database again, with leading path elements removed, trying at
   most the last 8 elements. `/example.org/Tzfile/Europe/Berlin` finds
   `Europe/Berlin`.
5. UTC.

White space around a TZID is ignored. An unknown TZID is read as UTC and is
never an error. Some names never reach the database: those longer than 256
bytes, those that contain `..`, a backslash or NUL, `Local`, and any path
element with a character other than ASCII letters, digits and `_+-`.

Zones loaded from the database are cached for the whole process, up to 1,024
of them. A Resolver stops reading the database after 64 lookups that found
nothing. Once the process cache is full, a lookup that does find a zone also
counts toward those 64, since the next request for it reads the file again. After that, a name resolves only if it is embedded in the object,
is a Windows name, or is already in the process-wide cache; any other name
is read as UTC. A calendar with thousands of made-up TZIDs therefore costs
at most 64 file reads. `Matches` and `Occurrences` without a Resolver create
a new one for each call, so each call gets its own budget.

When clocks go forward, a skipped wall time takes the offset from before the
change. When clocks go back, a repeated wall time means the earlier of its
two instants. Floating times and DATE values are read in the location the
caller passes, or in UTC when it passes nil.

The Windows table is generated. To regenerate it, run `go generate ./ical`.
That needs network access to download `windowsZones.xml` from CLDR.

## Embedded VTIMEZONEs

`NewResolver` reads at most the first 50 VTIMEZONEs. Across all of them, at
most 50 STANDARD and DAYLIGHT blocks may carry an RRULE, because each rule is
expanded again for every stretch of years a query looks at. A VTIMEZONE that
would go over that budget is skipped. When several VTIMEZONEs share a TZID,
the first one that parses wins.

Each VTIMEZONE has to follow these rules:

- At most 100 observances, and at most 1,000 RDATE values in total.
- Each observance has TZOFFSETFROM, TZOFFSETTO and a DATE-TIME DTSTART.
  Offsets are `+hhmm` or `+hhmmss` with either sign. `+hh:mm` is rejected.
- RDATE values are DATE-TIMEs. A PERIOD or a DATE is rejected.
- At most one RRULE per observance, with FREQ=YEARLY or FREQ=MONTHLY.
- At most one BYHOUR, BYMINUTE and BYSECOND value, at most 31 values in
  each other BYxxx list, and at most 25 onsets a year, checked over the
  rule's first two years.
- COUNT is at most 400. The rule is expanded once and COUNT becomes an
  UNTIL at the last onset.
- A rule with no instances at all is dropped, and its observance keeps its
  DTSTART and RDATE onsets.

A VTIMEZONE that breaks any of these rules is ignored as a whole. Its TZID
then goes to the zone database and, failing that, to UTC.

A Resolver also limits the work of evaluating a VTIMEZONE. The rules are
expanded for eight years at a time, and the results for 64 such blocks are
kept. Each block that has to be expanded costs the rule instances it
produces plus the periods it walks. A VTIMEZONE with n rules may spend
20,000 times n. A VTIMEZONE whose rules need more than that in one Resolver
is dropped, and from then on its TZID resolves as if the VTIMEZONE had failed
to parse. A real zone evaluated over two centuries uses a few percent of its
budget.

## Values

A DATE is midnight of its day. DTEND is exclusive, so an all-day event from
`DTSTART;VALUE=DATE:20260410` to `DTEND;VALUE=DATE:20260411` lasts one day.
All-day lengths are counted in calendar days of the floating location. An
all-day event without DTEND or DURATION lasts one day, and so does one whose
DTEND is on or before its DTSTART.

A DURATION has weeks alone or days and time parts in order (`P1W`,
`P1DT2H`, `-PT15M`). `ParseDuration` counts a day as exactly 24 hours. A
value that would overflow is an error.

<!-- claim: TestDurationDaysAreNominal -->
The length of an event is different. Weeks and days in its DURATION are
nominal (RFC 5545, sections 3.3.6 and 3.8.5.3). They are added on the wall
clock of DTSTART's zone, or of the floating location, so `P1D` across a
change of offset lasts 23 or 25 hours. Hours, minutes and seconds are then
added as exact time, so `PT24H` is always 24 hours. A length from DTEND is
exact: every occurrence lasts DTEND minus DTSTART.

TZID is ignored on UTC and DATE values. VALUE=DATE forces a DATE and
VALUE=DATE-TIME rejects one. When a parameter has several values, the first
counts.

## Recurrence

`Occurrences` returns the occurrences of an object's VEVENTs that overlap a
window, sorted by start.

- The VEVENT without RECURRENCE-ID is the master. Only its first RRULE is
  used. Its DTSTART, RDATEs and rule instances make up the recurrence set,
  minus the EXDATEs. A DTSTART that the rule does not generate is still an
  occurrence, and it comes on top of COUNT. COUNT counts from DTSTART,
  before EXDATE removes anything.
- An object may have at most 1,000 RDATE values and 10,000 EXDATE values.
  More is an error. An RDATE PERIOD counts as its start.
- At most 10,000 occurrences are examined. Past that, the result is cut
  short without an error.
- A recurring master is expanded over at most 100 years: from the later of
  the window's start and its DTSTART, and not past the window's end. An open
  start begins at DTSTART and an open end stops 100 years after the
  expansion start. A window longer than 100 years therefore finds a series
  only within those 100 years, but single events and overrides anywhere in
  the window are found, since overlap is tested against the window as
  given.
- A zero `time.Time` bound is open, so year 1 itself cannot be asked for.
- An occurrence overlaps when it starts before the window's end and ends
  after its start. An occurrence without duration overlaps when it starts
  at or after the window's start and before its end.
- The rule runs on wall-clock time in DTSTART's zone, so a weekly 09:00
  meeting stays at 09:00 across a change of offset. A UTC UNTIL is converted
  to that wall time first. A DATE UNTIL covers its whole day.
- HOURLY, MINUTELY and SECONDLY rules are rejected when their BYHOUR,
  BYMINUTE and BYSECOND let them through on fewer than one in 2,000 steps.
  They are also rejected when they filter both times of day and days while
  INTERVAL does not divide a day.
- Overrides match an occurrence by instant, and the first override for an
  instant wins. Overrides with STATUS:CANCELLED are returned, and the
  caller decides what to do with them.
<!-- claim: TestOccurrencesThisAndFuture -->
- An override with RANGE=THISANDFUTURE also reaches every later occurrence,
  counted by RECURRENCE-ID, up to the next such override (RFC 5545,
  section 3.8.4.4). Each one moves by the override's DTSTART minus its
  RECURRENCE-ID, and lasts as long as the override. The difference is
  nominal: whole calendar days and then a time of day, on the wall clock of
  the RECURRENCE-ID's zone, so a series moved from 10:00 stays at 10:00
  across a change of offset. Such an override that moves its own occurrence
  by more than 100 years is an `ErrRecurrence`.
  An occurrence with an override of its own keeps that override. Other
  RANGE values count as the single instance. With such an override,
  `Matches` lists the occurrences instead of stopping at the first one.

`Occurrences` lists every occurrence in the window, up to the caps above.
`Matches` only asks whether there is one, and stops at the first: it tests
the overrides, then DTSTART and the RDATEs, then walks the rule only to its
first instance that overlaps the window and is neither an EXDATE nor
replaced by an override. A time range with an open start on a long series
therefore costs a few instances, not thousands. The answer is the one a
non-empty `Occurrences` result gives, including the broken-recurrence rule
below and the 10,000 cap: instances the walk skips as excluded or replaced
count against it, so a series with 10,000 skipped instances in the window
matches nothing in either. The one difference is the step limit of the rule
library: `Matches` fails only if the walk exceeds it before the first hit,
while `Occurrences` fails if its longer walk exceeds it.

A recurrence that cannot be expanded is an `ErrRecurrence` from
`Occurrences`. In `Matches` it has no occurrences and makes no time range
match.

### Tasks

<!-- claim: TestTodoRecurrenceFromDtstart -->
`OccurrencesOf(res, floating, win, component)` takes `"VEVENT"` or
`"VTODO"`. For VEVENT it returns what `Occurrences` returns. A VTODO is
expanded the same way, with the same limits, overrides and THISANDFUTURE
ranges, and these differences:

- The rule is anchored on DTSTART, which RFC 5545, section 3.8.2.4,
  requires "in all types of recurring calendar components that specify the
  "RRULE" property". Each occurrence starts at DTSTART and ends at DUE, or
  at DTSTART plus DURATION, or at DTSTART when there is neither. A DURATION
  that is zero or negative counts as zero. An instance keeps the
  master's distance from DTSTART to DUE. A DATE DTSTART is midnight in the
  floating location, and a task without DUE or DURATION does not last the
  day as an all-day event does.
<!-- claim: TestTodoRruleWithoutDtstartMatchesDueOnce -->
- A VTODO without DTSTART does not recur. Its RRULE, RDATEs and EXDATEs are
  ignored and it is one occurrence at DUE. Overrides of it are still read:
  each is an occurrence of its own, and one whose RECURRENCE-ID equals DUE
  replaces the occurrence at DUE.
- DUE together with DURATION is not allowed (RFC 5545, section 3.6.2); DUE
  is read. DURATION without DTSTART is ignored.
<!-- claim: TestOccurrencesOfUntimedTodo -->
- A VTODO with neither DTSTART nor DUE has no time of its own. When it
  overlaps the window it is one occurrence with zero times.

<!-- claim: TestTodoTimeRange_StartDue -->
An occurrence overlaps the window by the VTODO table of RFC 4791, section
9.9, picked by which of DTSTART, DURATION, DUE, COMPLETED and CREATED the
component has. `start` and `end` are the window's, and an open side always
holds:

| Has | Overlaps when |
| --- | --- |
| DTSTART, DURATION | `start <= DTSTART+DURATION` and (`end > DTSTART` or `end >= DTSTART+DURATION`) |
| DTSTART, DUE | (`start < DUE` or `start <= DTSTART`) and (`end > DTSTART` or `end >= DUE`) |
| DTSTART | `start <= DTSTART` and `end > DTSTART` |
| DUE | `start < DUE` and `end >= DUE` |
| COMPLETED, CREATED | (`start <= CREATED` or `start <= COMPLETED`) and (`end >= CREATED` or `end >= COMPLETED`) |
| COMPLETED | `start <= COMPLETED` and `end >= COMPLETED` |
| CREATED | `end > CREATED` |
| none of them | always |

<!-- claim: TestTodoDateOnlyDueInFarZones -->
So a task due on a date, `DUE;VALUE=DATE:20261215`, is due at midnight at
the start of 15 December in the floating location. A range for 14 December
holds it and a range for 15 December does not. A task with DTSTART and DUE
both as dates covers exactly the days from DTSTART up to DUE.

## Expanding for CalDAV

<!-- claim: TestExpandDailyEvent -->
<!-- claim: TestExpandNonRecurringUnchanged -->
`Expand(data, res, win)` answers a CalDAV `expand` element (RFC 4791,
section 9.6.5). Each occurrence of the recurring VEVENT that `Occurrences`
finds in `win` becomes a VEVENT of its own, with the same limits and
overlap rule. An object without a VEVENT has its VTODOs expanded the same
way, with the occurrences and overlap rules of `OccurrencesOf`, and DUE is
moved with DTSTART. An occurrence from an override is a copy of the override.
Any other is a copy of the master with DTSTART, and DTEND if there is one,
moved to the occurrence and a RECURRENCE-ID added. RRULE, RDATE, EXDATE and
EXRULE are removed, and so is RANGE on RECURRENCE-ID. Every value with a
TZID is converted to UTC and the VTIMEZONEs are left out. A DURATION with
weeks or days next to such a DTSTART would mean something else in UTC, so
it is rewritten as the occurrence's exact length, such as `PT23H` for `P1D`
across a change of offset.
<!-- claim: TestExpandAlarmsMatchStored -->
A relative TRIGGER with weeks or days, in a VALARM whose time it refers to
has a TZID, is rewritten the same way as its exact offset, such as `-PT23H`
for `-P1D`, so the alarm fires when it did.
<!-- claim: TestExpandTodoExactTriggers -->
In a task, `RELATED=END` refers to DUE's zone and time. The DURATION between the
repetitions of an alarm is kept: with days, its steps across a change of
offset differ in length, which one DURATION cannot say. DATE values and
floating times stay as they are, since they have no zone.

A VEVENT that does not recur is a single occurrence. It is returned only
when it overlaps the window, with its zoned times in UTC and no
RECURRENCE-ID. If nothing overlaps, the result is the VCALENDAR with no
VEVENT. An object with one VEVENT that does not recur, overlaps the
window and has no time zones comes back as the stored bytes; a second
master is left out, as everywhere. Objects with neither VEVENT nor VTODO
are returned unchanged. A VTODO without DTSTART keeps its DUE and loses its
RRULE. An occurrence that a THISANDFUTURE override reaches is a copy
of that override, moved to the occurrence: DTSTART, and DTEND or in a task
DUE. An override without DTSTART gets one from its RECURRENCE-ID.
<!-- claim: TestExpandTooLarge -->
The result is at most 16 MiB, whatever the server's object size limit, and
at most 100,000 lines, so that `Parse` reads it back; a larger one is an
`ErrExpandTooLarge`. A recurrence that cannot be expanded is an
`ErrRecurrence`.

<!-- claim: TestLimitRecurrenceSetMasterWithoutStart -->
Older clients sometimes stored events without DTSTART. Such an event is
served as stored. When the master or single VEVENT has no DTSTART, it has no
occurrences (`Occurrences` reports an `ErrRecurrence`, `Matches` matches no
time range) and expands to no VEVENT. `LimitRecurrenceSet` keeps each of its
overrides by the override's own times, or by its RECURRENCE-ID plus its own
length when it has no DTSTART either. A VTODO without DTSTART is no such
case: it has its occurrence at DUE, or by COMPLETED and CREATED.

<!-- claim: TestLimitRecurrenceSetDropsOutsideOverrides -->
`LimitRecurrenceSet(data, res, win)` answers `limit-recurrence-set`
(section 9.6.6). It keeps the master, the VTIMEZONEs and every override
whose own times or original times overlap `win`. The original times start
at the RECURRENCE-ID and last as long as the master's occurrences. An
override with RANGE=THISANDFUTURE is also kept when a later occurrence it
reaches overlaps the window, either at its moved times or at its original
ones. If nothing is left out, the stored bytes come back as they are.

Both read floating times and dates in UTC, and a nil `res` means
`NewResolver` for the parsed data.

## Queries

`Calendar.Matches` evaluates a calendar-query filter (RFC 4791, section
9.7). Only an invalid filter is an error; nothing in the calendar data is.
`Calendar.MatchFilter(f, MatchOptions{Floating, Resolver})` gives the same
answers, and also tests a time range on a top-level VTODO (see Tasks above)
and on a VALARM (see Alarms below). The CalDAV handler uses `MatchFilter`.

A filter may nest comp-filters at most 16 deep, have at most 1,000 comp-,
prop- and param-filters together, and at most 16 comp-filter time ranges.

A comp-filter time range applies only to VEVENTs at the top level of the
object. It stops at the first occurrence that overlaps (see Recurrence).
It tests the recurrence set of the whole object, overrides
included, so with a master and overrides the filter's properties may be
satisfied by a different VEVENT than the occurrence in the range. A range
with both sides open matches every VEVENT. In `MatchFilter` a time range on
a top-level VTODO works the same way, by the table under Tasks. In
`Matches` a time range on a VTODO or a VALARM matches nothing, and in both a
time range on any other nested component matches nothing.

A prop-filter time range works on DTSTART, DTEND, DUE, DTSTAMP, CREATED,
LAST-MODIFIED, COMPLETED, RECURRENCE-ID and ACKNOWLEDGED. It tests the
property's instant against `[start, end)`. Other properties, and values that
do not parse, never match.

### Alarms

<!-- claim: TestMatchFilterAlarmRelativeToStart -->
In `MatchFilter`, a VALARM overlaps a time range when one of its trigger
times lies in `[start, end)` (RFC 4791, section 9.9). The trigger times
follow RFC 5545, sections 3.6.6 and 3.8.6.3:

- A TRIGGER with `VALUE=DATE-TIME` fires once at that time, even in a
  recurring event. A date-time without `VALUE` is read the same way. A DATE
  never fires.
- A duration fires relative to the start of each instance of the event or
  task, or to its end with `RELATED=END`. The start is DTSTART. The end of
  an event is DTEND, or DTSTART plus DURATION; of a task, DUE, or DTSTART
  plus DURATION. RFC 5545, section 3.8.6.3, requires them. An event without
  an end is read leniently with the effective end of RFC 4791, section 9.9:
  DTSTART for a date-time, the next day for a DATE. A task without an end
  ends at DTSTART. A task without DTSTART fires only `RELATED=END` alarms,
  off its DUE, and a task with neither fires no relative alarm. An all-day
  event fires relative to midnight in the floating location.
- Weeks and days in the duration are nominal (RFC 5545, section 3.3.6).
  They are added on the wall clock of DTSTART's zone, or for `RELATED=END`
  DTEND's (DUE's in a task), and hours, minutes and seconds come after them
  as exact time. `TRIGGER:-P1D` on an event at 10:00 fires at 10:00 the day before,
  even when the clocks changed in between.
- With both REPEAT and DURATION the alarm fires REPEAT more times, one
  DURATION apart, with days counted the same way. Without one of them it
  fires once.

The instances are those of `OccurrencesOf`. An override replaces the alarms
of its instance, and a THISANDFUTURE override passes its alarms to the
later instances it reaches. A recurrence that cannot be expanded has no
relative triggers.

<!-- claim: TestMatchFilterAlarmRepeat -->
Repetitions more than 100 years after the first trigger are not counted.
The first repetition in the range is found by binary search, so a huge
REPEAT costs little.

<!-- claim: TestMatchFilterAlarmLookBack -->
The instances for relative alarms are expanded per time range, per
component (VEVENT or VTODO) and per class of look-back: how far before the range an alarm's instances may
start, which is its trigger offset plus the span of its repetitions.
Alarms whose look-backs are within a factor of two share a class and one
expansion, over the union of their ranges. Each expansion has the limits
of `Occurrences`: 100 years and 10,000 instances, the earliest of its
range. So an alarm that looks back years, such as one with a long REPEAT,
does not use up the instances that an alarm 15 minutes before the event
needs.
<!-- claim: TestMatchFilterAlarmCost -->
One time range makes at most 16 expansions per component, however many
alarms the object has; past 16 classes, the closest ones are merged.

<!-- claim: TestMatchFilterAlarmBudget -->
Repetitions with exact steps are found by division, and with steps of whole
days by a binary search over a few candidates, so each instance costs a few
trigger times. Absolute and non-repeating alarms are tried before
repeating ones.
<!-- claim: TestMatchFilterAlarmTooLarge -->
One call spends at most 1,048,576 units of work on trigger times: an exact
shift costs 1 and a shift by days on a zone's wall clock costs 16. If that
runs out before a match is found, `MatchFilter` returns an error wrapping
`ErrMatchTooLarge` instead of a silent miss. A match found earlier stands.

<!-- claim: TestMatchFilterStrayAlarm -->
Only a VALARM in a VEVENT or a VTODO matches a time range (RFC 5545,
section 3.6.6). Relative triggers are read in a VEVENT or a VTODO at the
top level of the object.
<!-- claim: TestMatchFilterTodoAlarm -->

Text matches compare a property value with its backslash escapes resolved,
so `SUMMARY:Team\, meeting` contains `Team, meeting`. Parameter values are
compared as written. Negation applies to each property instance on its own.
The collations are `i;octet`, `i;ascii-casemap` and `i;unicode-casemap`,
which is the default. The match types are `equals`, `contains` (the
default), `starts-with` and `ends-with`. Each value is folded once per call
and collation. One call folds at most 64 MiB of text, and past that no text
match holds, negated or not.

## Concurrency

A `Calendar` is not changed after `Parse`. A `Resolver` is safe for
concurrent use, and so are `Matches`, `MatchFilter`, `Occurrences` and
`OccurrencesOf` on one Calendar.
