<!--
SPDX-FileCopyrightText: 2026 groupkit contributors

SPDX-License-Identifier: Apache-2.0
-->

# groupkit

[![Go Reference](https://pkg.go.dev/badge/github.com/LukasHirt/groupkit.svg)](https://pkg.go.dev/github.com/LukasHirt/groupkit)
[![CI](https://github.com/LukasHirt/groupkit/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/LukasHirt/groupkit/actions/workflows/ci.yml)
[![DAVx5](https://github.com/LukasHirt/groupkit/actions/workflows/davx5.yml/badge.svg?branch=main)](https://github.com/LukasHirt/groupkit/actions/workflows/davx5.yml)
[![Release](https://img.shields.io/github/v/release/LukasHirt/groupkit)](https://github.com/LukasHirt/groupkit/releases)
[![License](https://img.shields.io/github/license/LukasHirt/groupkit)](LICENSE)
[![REUSE status](https://api.reuse.software/badge/github.com/LukasHirt/groupkit)](https://api.reuse.software/info/github.com/LukasHirt/groupkit)

groupkit is a Go library that serves calendars and contacts over CalDAV and
CardDAV. You give it a store, a URL prefix and two functions that
say who is asking, and it returns HTTP handlers for your own program to mount.
Objects are kept as the bytes the client sent. The library knows nothing about
accounts or identity systems: it works with owners, collections and objects,
and your program decides who may see what.

The public API is covered by a compatibility promise, described under
[Stability](#stability).

## What works

- CalDAV and CardDAV discovery, including the well-known URLs.
- Creating and deleting calendars and address books from a client, and
  changing their display name, colour and description.
- Events and contacts: create, read, replace and delete, with `ETag` and
  conditional requests.
- Tasks (`VTODO`) in calendars created to hold them, including repeating
  tasks.
- Recurring events, overrides and time zones, including Windows zone names, in
  time-range queries.
- Queries (`calendar-query`, `addressbook-query`), `calendar-multiget` and
  `addressbook-multiget`, with time ranges on events, tasks and alarms.
- Incremental sync with `sync-collection`, and `getctag` for clients that poll.
- A file-backed store that survives restarts and crashes, and an in-memory
  store for tests.

## What does not work

- Scheduling and invitations. Attendees are kept as data and nothing is sent.
- Sharing and access control lists. A store can say how much a caller may do
  with a collection, and the server shows that as privileges and refuses
  writes beyond it, but nothing in the library grants one user another's
  data. See [docs/server.md](docs/server.md).
- `MOVE`, `COPY`, `LOCK` and `UNLOCK`.
- JMAP.
- Authentication. The library asks two functions you supply who is calling
  and what they may reach.

## Mounting it

```go
package main

import (
	"log"
	"net/http"

	"github.com/LukasHirt/groupkit"
	"github.com/LukasHirt/groupkit/store/filestore"
)

func main() {
	st, err := filestore.Open("./data")
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	// Replace these two functions with your own authentication.
	currentUser := func(r *http.Request) (string, error) {
		if user, _, ok := r.BasicAuth(); ok {
			return user, nil
		}
		return "", groupkit.ErrUnauthenticated
	}
	authorize := func(r *http.Request, urlUser string) (string, error) {
		user, err := currentUser(r)
		if err != nil {
			return "", err
		}
		if user != urlUser {
			return "", groupkit.ErrForbidden
		}
		return user, nil
	}

	srv, err := groupkit.NewServer(groupkit.Config{
		Store: st, Prefix: "/dav", CurrentUser: currentUser, Authorize: authorize,
		Challenge: `Basic realm="example"`,
	})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/dav/", srv.Handler())
	mux.Handle("/dav", srv.Handler())
	mux.Handle("/.well-known/caldav", srv.WellKnown())
	mux.Handle("/.well-known/carddav", srv.WellKnown())
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", mux))
}
```

This snippet accepts any password. It only shows the wiring. `CurrentUser`
and `Authorize` are where your program checks credentials and maps the user
in the URL to the owner of the data. [docs/server.md](docs/server.md)
describes both, the URL layout, the limits and how to run the handlers
behind a reverse proxy. Call `groupkit.EnsureDefaultCollections` when you
create a user so that clients find a calendar and an address book, and
`groupkit.EnsureDefaultTaskList` if they should also find a task list.

## Try it

`examples/server` is a small program that serves one account from a data
directory, with HTTP Basic authentication. The password comes from the
environment and must have at least 12 characters and at most 256 bytes. The server refuses to start
without one.

```sh
go build -o bin/groupkit-example ./examples/server
GROUPKIT_PASSWORD='choose a long password' bin/groupkit-example -user demo -data /tmp/groupkit-data
```

It listens on `127.0.0.1:8080` and speaks plain HTTP. Run `bin/groupkit-example
-help` for the flags. In a second terminal:

```sh
curl -u demo:'choose a long password' -X PROPFIND -H 'Depth: 1' \
  http://127.0.0.1:8080/dav/calendars/demo/
```

The answer lists the default calendar `personal`. The address book is at
`/dav/addressbooks/demo/contacts/`. [docs/clients.md](docs/clients.md) shows
how to point desktop and phone clients at it and has more `curl` examples.

## Packages

| Package | Purpose |
|---|---|
| `groupkit` | `NewServer`, `Config`, `EnsureDefaultCollections` and `EnsureDefaultTaskList`: the entry point that serves both protocols |
| `access` | The errors that `CurrentUser` and `Authorize` return to refuse a request |
| `store` | The storage interface: collections, objects and a change journal |
| `store/memory` | An in-memory store |
| `store/filestore` | A store that keeps plain files in one directory |
| `store/storetest` | A conformance suite that any `store.Store` can run, and a wrapper that fixes the access level of a store for tests |
| `vcard` | vCard validation, splitting a file into cards and `addressbook-query` matching |
| `ical` | iCalendar parsing, encoding, validation, splitting a file into objects, recurrence expansion, time zones and `calendar-query` matching |
| `caldav`, `carddav` | The protocol handlers, for programs that want only one of them or their own discovery |

The packages under `internal/` are not importable.

## Documentation

- [docs/server.md](docs/server.md): configuration, the URL layout, mounting,
  limits and what is not supported.
- [docs/filestore.md](docs/filestore.md): the file store's layout, crash
  recovery and operations.
- [docs/clients.md](docs/clients.md): connecting clients, and `curl` examples.
- [docs/ical.md](docs/ical.md): what the iCalendar package accepts, how it
  writes it back, how it reads times and time zones, and its limits.
- [docs/api.md](docs/api.md): the compatibility promise, versioning and the
  supported sizes.

## Client compatibility

The go-webdav CardDAV and CalDAV clients have been run against the server by
tests in this repository (`interop_test.go` and `interop_calendar_test.go`).
They cover discovery, reading, writing, deleting and sync, for events and for
tasks with subtasks and alarms in the list `EnsureDefaultTaskList` creates. The Python `caldav`
client (version 3.7.0) runs against the example server in CI
(`test/pyclient/accept.py`): principal discovery, calendar creation and
deletion, saving, editing and deleting events, time-range search, recurrence
expansion and sync-collection. Thunderbird 159 was run against the example server by
the scripts in `test/thunderbird`, which drive Thunderbird's own account setup and sync
code and check the server in both directions. Contacts and calendar events work,
including recurrence, time zones, alarms and attendees. Tasks were not tried: the server
stored events only at the time. That run needs the application, so it is not part of CI. Apple
Contacts and Apple Calendar on macOS 26.6 were tried by hand against a server built on
this package, behind HTTPS with a certificate the Mac trusts. Contacts can be created,
renamed and deleted, and each change reaches Thunderbird. Calendar syncs, and creating and
editing events works. The other clients in the table send the same standard requests and
should work, but nobody has run them against it yet.

| Client | Verified | Expected, not yet verified |
|---|---|---|
| go-webdav CardDAV client | yes | |
| go-webdav CalDAV client | yes | |
| Python `caldav` client (3.7.0) | yes | |
| Thunderbird 159 (calendars and contacts, not tasks) | yes | |
| Apple Contacts 26.6 | yes | |
| Apple Calendar 26.6 (sync, creating and editing events) | yes | |
| DAVx5 | | yes |
| Evolution | | yes |

<!-- claim: TestInteropDiscovery -->
<!-- claim: TestInteropReadWrite -->
<!-- claim: TestInteropSync -->
<!-- claim: TestInteropCalendarReadWrite -->
<!-- claim: TestInteropCalendarSync -->

## Security notes

- The library does not authenticate. Put your own authentication in
  `CurrentUser` and `Authorize`.
- `Authorize` is the access check: return the owner whose data the URL user
  may reach. The owner is an opaque store key and can differ from the name in
  the URL ([docs/server.md](docs/server.md)).
- Logs can contain collection and object names, which clients choose.
- Put TLS in front. The handlers speak plain HTTP, and Basic authentication
  sends the password with every request.
- Set the timeouts on your `http.Server` (`ReadHeaderTimeout`, `ReadTimeout`,
  `WriteTimeout`, `IdleTimeout`) and `MaxHeaderBytes`. The library sets none.
  The `net/http` default has no timeouts at all, and the snippet above does
  not set them either.
- The file store creates its directories with mode `0700` and its files with
  `0600`. Run the program as a user that owns the data directory.
- Use one process per data directory. A second store on the same directory
  fails with `ErrLocked`.

## Stability

The exported API of the packages in the table above follows semantic
versioning: a program that builds against a 1.x release builds and behaves the
same against every later 1.x release, and so does a file store directory.
[docs/api.md](docs/api.md) lists what the promise covers and what it leaves
out, the versioning policy, and the sizes the library has been measured at. On
one 14-core machine with 30,000 events in a calendar, a range query had a p95
of about 0.6 s, a cold start took under 1 s, and memory stayed between 55 and
78 MB.

## Development

Requires Go 1.26.10 and [go-task](https://taskfile.dev).

```sh
task build
task test
task check   # fmt, vet, lint and test
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Please also read the
[Code of Conduct](CODE_OF_CONDUCT.md).

## Security

See [SECURITY.md](SECURITY.md) for how to report vulnerabilities.

## License

[Apache License 2.0](LICENSE).
