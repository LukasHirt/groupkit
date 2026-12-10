<!--
SPDX-FileCopyrightText: 2026 groupkit contributors

SPDX-License-Identifier: Apache-2.0
-->

# The server

`groupkit.NewServer` builds an HTTP handler that serves CalDAV and CardDAV
from a `store.Store`. This document is for the program that embeds it. It
covers the configuration, the two functions that tie requests to your users,
the URL layout, how to mount the handlers, the limits, and what the server
does not do.

## Configuration

`NewServer(Config)` checks the configuration and returns a `*Server`, or an
error. It copies the `Config`.

| Field | Meaning |
|---|---|
| `Store` | The `store.Store` that holds the calendars and address books. Required |
| `Prefix` | The URL path the server is mounted at, such as `/dav`. Empty, or segments of letters, digits and `-._~` that start with `/`, with no trailing slash |
| `CurrentUser` | Names the user making a request to the root or a principal. Required |
| `Authorize` | Maps the user in a calendar or address book URL to the store owner, or refuses the request. Required |
| `Challenge` | The `WWW-Authenticate` value sent with a 401, such as `Basic realm="example"`. Empty sends no header. Control characters are an error |
| `MaxObjectSize` | The largest object a client may store, in bytes. Zero means the default given under Limits |
| `DisableAddressBooks` | Turns CardDAV off |
| `DisableCalendars` | Turns CalDAV off. Turning both off is an error |
| `UsersSegment` | Puts a `users` segment below the principal and address book roots. See the URL layout |
| `Logger` | An `*slog.Logger` for server faults. Nil discards them |

<!-- claim: TestNewServerErrors -->
<!-- claim: TestMountsFollowDisableFlags -->
<!-- claim: TestBothDisabledIsAnError -->
`DisableCalendars` makes everything under `{prefix}/calendars/` answer 404 and
removes `calendar-home-set` and the `calendar-access` class from the
responses. `DisableAddressBooks` does the same for `{prefix}/addressbooks/`.

## Who is asking: CurrentUser and Authorize

The library does not authenticate anyone. It asks your two functions.
Authenticate the request first, in your own middleware or inside these
functions, and answer from what you know about the caller.

`CurrentUser(r)` is called for requests to the root (`{prefix}/`) and to a
principal (`{prefix}/principals/{user}/`). It returns the name of the signed-in
user. That name must be the name that appears in the user's own URLs, because
a principal can only be read by the user it belongs to: a request for
another user's principal gets 403, whether or not that user exists.

`Authorize(r, urlUser)` is called for every calendar and address book
request, including requests for the user's own data. `urlUser` is the user
segment of the URL, already percent-decoded. The function returns the store
owner whose data that URL refers to, or refuses the request. This is where
you decide that `alice` may read her own calendars and nobody else's, or that
a colleague may read hers.

The owner and the URL user can differ. The owner is the opaque string the
store files the data under: it can contain slashes and dots, can be up to 1024
bytes long, and can be any UTF-8 text without control characters, for example
the subject of an identity token. Links in responses always use the URL user,
never the owner. The file store encodes the owner, so an owner such as
`../x` cannot reach outside the data directory.

Both functions return an error to refuse. The server maps it like this:

| Error (or an error wrapping it) | Answer |
|---|---|
| `groupkit.ErrUnauthenticated` | 401, with `WWW-Authenticate: <Challenge>` when `Challenge` is set |
| `groupkit.ErrForbidden` | 403 |
| `groupkit.ErrUserNotFound` | 404 |
| any other error | 500. The error is logged and no detail is sent to the client |

<!-- claim: TestCurrentUserErrorMapping -->
<!-- claim: TestAuthorizeErrorsReachAddressBooks -->
<!-- claim: TestEmptyCurrentUserIs500 -->
An empty user name from `CurrentUser`, or an empty owner from `Authorize`, is
also a 500. The `Challenge` is added to every 401 the server sends, including
the ones from the CalDAV and CardDAV handlers.

The same errors exist in package `access`, and `groupkit` re-exports them, so
a function can return either.

## Access levels

`Authorize` decides whose data a URL reaches. What the caller may then do
with a collection is the store's say. Every `store.Collection` carries an
`Access` level, and the server reads it. The stores in this module serve each
collection to its owner with `store.AccessFull`. A store that serves a
collection to someone else, under whatever rules your program has, reports a
narrower level there and refuses writes beyond it with `store.ErrPermission`.
The server does not need to know why.

<!-- claim: TestPrivilegesByAccessLevel -->
| Level | The caller may | `current-user-privilege-set` on the collection | On an object |
|---|---|---|---|
| `AccessFull` | Read and write objects, change the collection's properties, delete it | `read`, `write`, `write-properties`, `write-content`, `bind`, `unbind`. An address book also lists `all` | `read`, `write`, `write-content` |
| `AccessObjects` | Read and write objects | `read`, `write-content`, `bind`, `unbind` | `read`, `write`, `write-content` |
| `AccessRead` | Read | `read` | `read` |

<!-- claim: TestMethodsByAccessLevel -->
<!-- claim: TestPermissionErrorIs403 -->
A request the level does not allow gets 403 with a `DAV:error` body naming
`need-privileges`: `PUT` and `DELETE` of an object below `AccessObjects`, and
`PROPPATCH`, `MKCALENDAR`, `MKCOL` and `DELETE` of a collection below
`AccessFull`. A `PUT` is refused before its body is read. The same answer is
given to `store.ErrPermission` from any store call, so a store may also refuse
on its own, for example to accept some property changes on a read-only
collection and refuse the rest. A user's home is always their own and keeps
its privileges.

<!-- claim: TestReadOnlySyncCollection -->
<!-- claim: TestClientSeesReadOnlyCollections -->
`GET`, `PROPFIND`, the reports and `sync-collection` work at every level.
`storetest.WithAccess` wraps a store so that every collection reports one
level; that is how these answers are tested.

## URL layout

With the prefix `/dav`:

| URL | What it is |
|---|---|
| `/dav/` | The root. `PROPFIND` returns `current-user-principal` |
| `/dav/principals/{user}/` | The principal of a user. It carries `calendar-home-set` and `addressbook-home-set` |
| `/dav/calendars/{user}/` | The user's calendar home. `PROPFIND` only |
| `/dav/calendars/{user}/{calendar}/` | A calendar |
| `/dav/calendars/{user}/{calendar}/{name}` | An event |
| `/dav/addressbooks/{user}/` | The user's address book home. `PROPFIND` only |
| `/dav/addressbooks/{user}/{book}/` | An address book |
| `/dav/addressbooks/{user}/{book}/{name}` | A contact |

A request for a collection works with or without the trailing slash. Links in
responses always have it. `REPORT` on a home or a principal answers 405.

<!-- claim: TestUsersSegmentPrincipalPaths -->
<!-- claim: TestUsersSegmentAddressBooks -->
<!-- claim: TestUsersSegmentCalendars -->
`UsersSegment` changes where principals and address book homes live. Some
older servers put a `users` segment below those two roots, and clients that
were set up against such a server keep the URLs they learnt. With the option
on, and the prefix `/dav`:

| URL | What it is |
|---|---|
| `/dav/principals/users/{user}/` | The principal of a user |
| `/dav/addressbooks/users/{user}/` | The user's address book home |
| `/dav/addressbooks/users/{user}/{book}/` | An address book |
| `/dav/addressbooks/users/{user}/{book}/{name}` | A contact |

Calendars stay at `/dav/calendars/{user}/`, which is where those servers had
them too. Every link the server sends follows the chosen layout: the
`current-user-principal` of the root, the home sets of the principal, the
`owner` of a collection, and the hrefs in multiget, query and sync
responses. The other layout's paths answer 404. The option is off by default,
so an existing deployment keeps its URLs.

A program that serves both layouts, for example to keep old client
configurations working next to the default ones, creates two servers over the
same store with different prefixes and mounts each under its own prefix.

Calendars are created with `MKCALENDAR`, or with an extended `MKCOL` whose
`resourcetype` names `calendar`. Address books are created with an extended
`MKCOL` that names `addressbook`. Both answer 201 with a `Location` header.
Creating a name that exists answers 405 with an `Allow` header.

When a property in the request body cannot be set, nothing is created and
each property is reported. `MKCALENDAR` answers 207 with a `multistatus`
(RFC 4791 section 5.3.1.1), extended `MKCOL` answers 403 with a
`mkcol-response` (RFC 5689 section 3). The statuses are those of RFC 4918
section 9.2.1:

| Property | Status |
|---|---|
| A protected or computed property, such as `getetag`, `getctag` or any unknown `DAV:` property | 403 with `cannot-modify-protected-property` |
| A value that does not fit: a bad colour, an order that is not a number in range, a name or description over its limit, a malformed component set | 409 |
| A `calendar-timezone` that is not one `VTIMEZONE` in an iCalendar object | 409 with `valid-calendar-data` |
| A component set that holds neither `VEVENT` nor `VTODO` | 403 |
| A `resourcetype` that is not a calendar (or, for `MKCOL` under address books, not an address book) | 403 with `valid-resourcetype` |
| Every other property in the body | 424 |

<!-- claim: TestCreateFailureStatuses -->
<!-- claim: TestMkcolFailureStatuses -->
<!-- claim: TestCreateFailureOnExistingNameIs405 -->
A name that exists still answers 405, whatever the body holds.

`PROPPATCH` is atomic (RFC 4918 section 9.2). If one property cannot be changed,
nothing is, and the 207 reports each property with the statuses above. Setting
a property the server does not store, such as one from another namespace, gets
403 without a precondition. Removing one is not an error (RFC 4918 section
14.23): it is answered 200 and changes nothing. `supported-calendar-component-set` and every `DAV:`
property except `displayname` are protected. The other properties get 424.

<!-- claim: TestProppatchDenied -->
<!-- claim: TestProppatchRemoveAbsentProperty -->
These rules cover calendars and address books alike.

Client-visible properties of a collection: the display name (up to 255
bytes) and the description (up to 4096 bytes) for both kinds, and for
calendars also the Apple calendar colour, the order, a time zone and the set of
components. The component set can be given when the calendar is created and
cannot be changed afterwards. The server stores events (`VEVENT`) and tasks
(`VTODO`): a calendar created with `VTODO` alone is a task list, one with both
takes both, and one created without a set takes events only. Before v1.1.0 the
server served events only, so a calendar a client created earlier with `VEVENT`
and `VTODO` advertised `VEVENT` alone. From v1.1.0 it advertises both and takes
tasks, and clients start syncing the tasks in it.

## Mounting the handlers

`Server.Handler()` serves everything under the prefix. It does not strip the
prefix: mount it so the full request path reaches it. With a `net/http`
`ServeMux`, mount it twice, because the mux would otherwise answer `/dav`
with a redirect to `/dav/`, and the handler can answer both itself:

```go
mux.Handle("/dav/", srv.Handler())
mux.Handle("/dav", srv.Handler())
```

`Server.WellKnown()` serves the discovery URLs. Mount it at
`/.well-known/caldav` and `/.well-known/carddav`:

```go
mux.Handle("/.well-known/caldav", srv.WellKnown())
mux.Handle("/.well-known/carddav", srv.WellKnown())
```

<!-- claim: TestWellKnown -->
It ignores the request path, needs no authentication, and answers `GET`,
`HEAD` and `PROPFIND` with 301 and `Location: {prefix}/`. `OPTIONS` gets 200
with an `Allow` header, and any other method gets 405. Clients that look
for the service this way then continue at the prefix and authenticate there.

An empty prefix is allowed. Then the handler serves from `/`.

The CalDAV and CardDAV handlers are also available on their own, as
`caldav.New` and `carddav.New`, for a program that wants only one protocol
or its own discovery. `groupkit.Server` is the way to get both with
discovery, and is what this document describes.

## Behind a reverse proxy

A proxy in front of the program usually terminates TLS. For this server it
has to:

- Send the prefix and the two well-known paths to the program. With the prefix
  `/dav`, that is `/dav`, everything below `/dav/`, `/.well-known/caldav` and
  `/.well-known/carddav`.
- Pass the path on unchanged. The server builds links from its prefix and
  does not rewrite them, so a proxy that maps a public path to another path
  inside gives clients links that do not exist.
- Pass the methods and headers of WebDAV unchanged. That includes `PROPFIND`,
  `PROPPATCH`, `REPORT`, `MKCALENDAR` and `MKCOL`, and the `Depth`,
  `If-Match` and `If-None-Match` headers.
- Allow request bodies as large as `MaxObjectSize`. Many proxies refuse bodies
  above a small default size unless told otherwise.

Forward the `Authorization` header if the program does the authentication.
If the proxy does the authentication, have it pass the user in a header that
the program's own `CurrentUser` reads, and make sure clients cannot set that
header themselves.

## Timeouts and TLS

The library sets no read, write or idle timeouts, no header size limit, no TLS
and no rate limits. Those belong to the `http.Server` of the embedding
program. Set `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`,
`IdleTimeout` and `MaxHeaderBytes`, and terminate TLS in the program or in a
proxy in front of it. The store receives `r.Context()` on each call, so a client
that disconnects cancels its request.

## Setting up users

`groupkit.EnsureDefaultCollections(ctx, store, owner)` creates an address
book named `contacts` (display name "Contacts") and a calendar named
`personal` (display name "Personal", for events). It creates the address book
only if the owner has none, and the calendar only if the owner has no calendar
that takes events, by the same rule `PUT` applies: the calendar's component set
holds `VEVENT`, or holds neither `VEVENT` nor `VTODO`, or there is none. A
task list, whose set holds `VTODO` without `VEVENT`, does not count. Before
v1.1.0 every calendar took events, so for data from then the result is the
same. The check does not look at names: an owner who has only an address book
called `family` gets no `contacts`. It is safe to call
repeatedly and from several goroutines. The `owner` argument is the store
owner, not the name in the URL.

`Server.EnsureDefaultCollections(ctx, owner)` does the same for the protocols
the server has enabled, using the store from the `Config`. It skips the address
book when `DisableAddressBooks` is set and the calendar when
`DisableCalendars` is set.

<!-- claim: TestEnsureDefaultCollectionsBothKinds -->
<!-- claim: TestServerEnsureDefaultCollectionsRespectsFlags -->
The server never calls either function itself. Call one when you create a
user, so that clients find a place to save their first event or contact. A
user who deletes every events calendar gets `personal` back the next time the
program calls it.

`groupkit.EnsureDefaultTaskList(ctx, store, owner)` creates a task list: a
calendar named `tasks` (display name "Tasks") with the component set `VTODO`.
It does nothing when the owner already has a calendar whose stored component
set holds `VTODO`, whatever it is called, so a calendar that takes events and
tasks counts. A calendar stored without a set takes events only and does not.
If an events calendar is already called `tasks`, the list is created as
`tasks-2` (up to `tasks-5`). Like `EnsureDefaultCollections`, it is safe to call
repeatedly and from several goroutines, and a user who deletes every task list
gets one back the next time the program calls it. A program that does not want
that has to remember on its side that the list was created once.

<!-- claim: TestEnsureDefaultTaskListCreates -->
<!-- claim: TestEnsureDefaultTaskListSkipsWhenTodoCalendarExists -->
<!-- claim: TestEnsureDefaultCollectionsUnchanged -->
<!-- claim: TestServerEnsureDefaultTaskList -->
The two functions are independent. `EnsureDefaultCollections` creates no task
list, `EnsureDefaultTaskList` creates no events calendar, and neither one's
collection stops the other from creating its own, so a program can call them
in either order and an owner with only a task list still gets `personal`.
`Server.EnsureDefaultTaskList(ctx, owner)` uses the store from the `Config` and
does nothing when `DisableCalendars` is set.

## Limits

These limits bound what one client can make the server do.

<!-- claim: TestNewDefaults -->
<!-- claim: TestPutTwelveMiB -->
- Objects: at most `MaxObjectSize`, 10 MiB by default. A larger `PUT` gets 413
  with the `max-resource-size` condition.
<!-- claim: TestParseXMLSizeLimit -->
- XML request bodies: at most 1 MiB.
<!-- claim: TestParseXMLDepth -->
- XML nesting: at most 64 levels.
<!-- claim: TestParseXMLElementCount -->
<!-- claim: TestParseXMLAttributeCount -->
- XML elements and attributes: at most 100,000 of each in one body.
<!-- claim: TestReportTooManyDistinctProperties -->
- Property names: at most 1000 in one `PROPFIND`, `PROPPATCH` or `REPORT`.
<!-- claim: TestPropfindDepth -->
- `Depth: infinity`, and a missing `Depth` header, are served as `Depth: 1`.
  `REPORT` ignores `Depth`.
<!-- claim: TestCreateBoundaryLengths -->
<!-- claim: TestCreateOneByteOverTheLengthLimitsIsRefused -->
- Display name: at most 255 bytes. Description: at most 4096 bytes.
<!-- claim: TestMultigetTooManyHrefs -->
- `calendar-multiget` and `addressbook-multiget`: at most 1000 hrefs, else 400.
<!-- claim: TestQueryObjectCap -->
- A query looks at most 100,000 objects of a collection. If there are more, the
  answer ends with a 507 `number-of-matches-within-limits` response for the
  collection.
<!-- claim: TestSyncCap -->
- A sync delta is at most 100,000 changes. A larger one gets 403
  `valid-sync-token` and the client syncs from scratch. An initial sync is never
  cut short.
<!-- claim: TestTextMatchSizeLimits -->
- Filters: at most 100 `prop-filter`, 100 `text-match` and 100 `param-filter`
  elements. A `text-match` is at most 8 KiB, and all of them together at most
  64 KiB. A calendar query also allows 16 levels of `comp-filter`, 1000 filter
  elements and 16 time ranges. Filters over these limits get 403
  `valid-filter`.
<!-- claim: TestWideWindowExpandsHundredYears -->
- Recurrence: a time-range query expands at most 100 years from the later of
  the window start and the event start, and at most 10,000 occurrences per
  object. See [ical.md](ical.md).
<!-- claim: TestValidateName -->
- Names: collection and object names up to 255 bytes, owners up to 1024 bytes.

An object that the server cannot read or parse is skipped in listings, queries
and sync, and logged as a warning. In a multiget it is a 500 response for that
one href.

## What is not supported

| Request | Answer |
|---|---|
| `PUT` of a component the calendar does not take (a task into an events-only calendar, an event into a task list, a journal `VJOURNAL` anywhere) | 403 `supported-calendar-component` |
| `MKCALENDAR` or extended `MKCOL` with a property that cannot be set | 207 or 403 with a status per property; see URL layout above |
| `PUT` of data that is not valid iCalendar, including an object without a UID and an event, a recurring master or an override, without a `DTSTART` | 403 `valid-calendar-data` |
| `PUT` of an iCalendar object with a `METHOD` property, with several UIDs, or with several component types | 403 `valid-calendar-object-resource` |
| `PUT` of a vCard 2.1 card | 403 `supported-address-data` |
| `PUT` of an object whose UID another object in the collection already uses | 409 `no-uid-conflict`, with the other object's href |
| `PUT` with a `Content-Type` that is not a calendar or contact type | 415 |
| `free-busy-query` and any other unknown `REPORT` | 403 `supported-report` |
| A text match with an unknown collation | 403 `supported-collation` |
| A `sync-collection` with `sync-level` other than 1 | 400 |
| Scheduling: `PROPPATCH` setting `schedule-calendar-transp` and other scheduling properties | 207, with status 403 for those properties; nothing is stored. Removing them is answered 200, as they do not exist. Reading them gives a 404 property status |
| `MOVE`, `COPY`, `LOCK`, `UNLOCK`, `ACL` | 405 with an `Allow` header |
| `GET` of a collection | 405 |
| `REPORT` on a home, a principal or an object | 405 |

<!-- claim: TestMoveCopyLockAndACLAre405 -->
<!-- claim: TestFreeBusyQueryIsUnsupported -->
<!-- claim: TestCreateWithoutServedComponentIsRefused -->
<!-- claim: TestCreateComponentSetFailureResponse -->
<!-- claim: TestPutEventIntoTaskListRefused -->
<!-- claim: TestPutUIDConflict -->
<!-- claim: TestReportDispatch -->
<!-- claim: TestPutEventWithoutStart -->
<!-- claim: TestStoredEventWithoutStartIsStillServed -->
A `PUT` that breaks several of these rules gets the answer for the first
check it fails, in this order. Data that does not parse, or has no
`VERSION:2.0` or `PRODID`, is `valid-calendar-data`. A `METHOD` property
is `valid-calendar-object-resource`, and so are components of more than one
type. A component the calendar does not take is then
`supported-calendar-component`. After that, a component without a UID is
`valid-calendar-data` and several UIDs are `valid-calendar-object-resource`.
An event without `DTSTART` is checked last, as `valid-calendar-data`.

Sharing, invitations, free-busy lookups, quotas and push notifications are not
implemented, and their properties are reported as absent. A store can still
hand a collection to a caller with less than full access; see Access levels
above. Stored objects are
served byte for byte; the server does not convert between vCard versions or
between iCalendar dialects, and ignores requests for property subsets
(`comp`, `prop`) and `limit-freebusy-set`. It returns the whole object.

<!-- claim: TestReportExpandReturnsInstances -->
<!-- claim: TestReportLimitRecurrenceSet -->
<!-- claim: TestReportExpandBadRange -->
In a `calendar-query` or `calendar-multiget`, `calendar-data` may hold an
`expand` or a `limit-recurrence-set` element (RFC 4791, sections 9.6.5 and
9.6.6). `expand` returns each instance of a recurring event in its range as
its own `VEVENT` with a `RECURRENCE-ID` and no `RRULE`, `RDATE` or `EXDATE`,
with times in UTC and no `VTIMEZONE`. A single event comes back only when
it overlaps the range. A task works the same way: each instance is its own
`VTODO`, with `DUE` moved along with `DTSTART`. `limit-recurrence-set` returns the
master and only the overrides that affect its range. Both follow
`ical.Expand` and `ical.LimitRecurrenceSet`; see [ical.md](ical.md). An
element without `start` and `end` as UTC date-times, one whose `end` is not
after its `start`, or both elements at once get 400. An event whose
recurrence cannot be expanded gets a 500 status for its `calendar-data`
property only.
<!-- claim: TestExpandTooLarge -->
So does one whose expanded form would be over 16 MiB or over 100,000 lines,
the most `ical.Parse` reads (`ical.ErrExpandTooLarge`).
That cap is fixed and does not follow `MaxObjectSize`: with a limit near or
above 16 MiB, a stored object can be too large to expand.
`sync-collection` ignores these elements and returns the stored object.

<!-- claim: TestCalendarQueryAlarmTimeRange -->
A `time-range` inside a `VALARM` `comp-filter` matches alarms that trigger
in the range (RFC 4791, section 9.9), at their trigger times for every
instance of the event or task and every repetition. The handler matches with
`ical.Calendar.MatchFilter`; see [ical.md](ical.md).
<!-- claim: TestCalendarQueryAlarmTooLarge -->
An object whose alarms take more work than `MatchFilter` allows is left out
and the answer ends with a 507 `number-of-matches-within-limits` response for
the collection, as when a query reaches its object limit.

<!-- claim: TestCalendarQueryTodoTimeRange -->
A `time-range` inside a `VTODO` `comp-filter` follows the VTODO table of
RFC 4791, section 9.9. Which row applies depends on whether the task has
`DTSTART`, `DURATION`, `DUE`, `COMPLETED` and `CREATED`, and a repeating
task matches when one of its instances does. See "Tasks" in
[ical.md](ical.md). One limitation applies to this and to every other time
range: the handler reads floating times and `DATE` values in UTC. Section
9.9 says to read them in the zone of the request's `timezone` element or
the calendar's `calendar-timezone`, and the handler does not do that yet.
A task due on a date can therefore match a range a few hours away from the
day a client in another zone expects.

## Sync tokens and change tags

A `sync-collection` token looks like `urn:groupkit:sync:{collection-id}:{revision}`.
The revision is the collection's revision when the answer was made. The
collection ID is a random value that a collection gets when it is created,
so a token from a deleted and re-created collection of the same name does
not match.

The `getctag` property is the collection's revision as a number. It changes
whenever the collection's contents or properties change, and it never goes
back, so a client that polls can compare it to the value it saw last.
Reading `getctag` or `sync-token` with `Depth: 0` reads no objects.

<!-- claim: TestSyncInvalidTokens -->
<!-- claim: TestSyncCTagEqualsTokenRevision -->
A token that is empty means "give me everything". A token from another
collection, from a collection that was re-created, from a revision the
collection has not reached, that is garbage, or that is older than the store's
change journal gets 403 `valid-sync-token`. Clients answer that by syncing
from scratch. The file store's journal size is set with `WithMaxJournal`; see
[filestore.md](filestore.md).

Deleted objects appear in a delta as responses with status 404 and no
properties.

## Conditional requests

<!-- claim: TestPutConditions -->
<!-- claim: TestGetIfNoneMatch -->
Every object has a strong `ETag`, derived from its content. `PUT` and `DELETE`
on an object honour `If-Match` and `If-None-Match`, including `*`. The store
checks the condition and writes in one step, so two clients that race get one
success and one 412. A malformed header also gets 412. `GET` and `HEAD`
honour `If-None-Match` with 304. A `PUT` answers 201 for a new object and 204
for a replaced one. `DELETE` on a collection ignores conditional headers.

## Logging

When `Config.Logger` is set, the server logs faults and warnings: an error from
`CurrentUser` or `Authorize` that is not one of the three above, a store
failure, an object that could not be read, a response that was cut short. A
log entry has the request method or the collection name, the resource path or
the object name where there is one, and the error. Collection and object names
are chosen by clients and can contain personal data. It never has bodies,
credentials, headers or query strings.

## The example server

`examples/server` is a complete program built from these pieces. Its source shows a
working `CurrentUser`, `Authorize` and mux setup.

- It opens a file store in the directory given by `-data` (default `./data`).
- It authenticates one account with HTTP Basic. The user name is the `-user`
  flag (default `demo`). The password is read from the environment variable
  `GROUPKIT_PASSWORD`, never from a flag, and must have at least 12
  characters and at most 256 bytes. A missing, short or overlong password stops the program before it listens, and so
  does an empty user name, one longer than 64 bytes, one containing `/`, `:`
  or control characters, one with surrounding spaces, or one equal to `.` or
  `..`.
- A middleware in front of the DAV handler checks the credentials in constant
  time. A request without the right credentials gets 401 with a challenge and
  never reaches the server. `CurrentUser` then reads the user from the request
  context, and `Authorize` allows that user to reach their own URLs and nobody
  else's.
- It creates the default address book and calendar for the account with
  `groupkit.EnsureDefaultCollections`.
- It mounts the handler at `/dav` (with and without the trailing slash), the
  well-known URLs, and a plain text answer at `/`.
- It listens on `127.0.0.1:8080` by default (`-addr`), with read-header, read,
  write and idle timeouts and a header size limit set on its `http.Server`.
- It speaks plain HTTP. Put a reverse proxy with TLS in front of it before
  exposing it beyond the local machine.
- On `SIGINT` or `SIGTERM` it stops accepting requests, lets running ones
  finish, and then closes the store.

<!-- claim: TestConfigValidation -->
<!-- claim: TestRejectedRequestsNeverReachTheServer -->
<!-- claim: TestOtherUsersAreForbidden -->
<!-- claim: TestRestartKeepsData -->
<!-- claim: TestOneProcessPerDirectory -->
The tests in `examples/server` cover the refusals above, the isolation between
users, restarts and the single-process lock.
