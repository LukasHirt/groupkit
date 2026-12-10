// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

// Package caldav serves calendars over CalDAV (RFC 4791) from a store.
//
// The engine stores events (VEVENT) and tasks (VTODO). A calendar advertises
// as its supported-calendar-component-set (RFC 4791 section 5.2.3) the set
// stored for it, limited to those two. A calendar stored without a set, or
// with a set that holds neither, advertises VEVENT, as it always has. A PUT
// of a component outside the advertised set is refused with 403 and the
// supported-calendar-component precondition (section 5.3.2.1).
//
// MKCALENDAR and extended MKCOL store the component set as sent when it holds
// VEVENT or VTODO, so a client can create a task list. A set that holds
// neither cannot be set. Component names are compared case-insensitively.
//
// When a property in a MKCALENDAR or extended MKCOL body cannot be set,
// nothing is created. MKCALENDAR answers 207 Multi-Status (RFC 4791 section
// 5.3.1.1) and extended MKCOL 403 with a DAV:mkcol-response (RFC 5689
// section 3). Each property that failed has its own status (RFC 4918 section
// 9.2.1): 403 with cannot-modify-protected-property for a protected one, 409
// for a value that does not fit (with CALDAV:valid-calendar-data for a time
// zone that is not one VTIMEZONE), 403 for a component set the engine does
// not serve, 403 with valid-resourcetype for a resourcetype that is not a
// calendar. Every other property in the body is 424 Failed Dependency. A
// name that exists stays a 405.
//
// A calendar-query time-range on VTODO is evaluated by the VTODO table of
// RFC 4791 section 9.9, against every instance of a repeating task (see
// ical.Calendar.OccurrencesOf). Filters by component, property and text, and
// calendar-data expand and limit-recurrence-set, work on tasks as on events.
package caldav

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/LukasHirt/groupkit/access"
	"github.com/LukasHirt/groupkit/internal/dav"
	"github.com/LukasHirt/groupkit/store"
)

// defaultMaxObjectSize is the object size limit when Config leaves it zero.
const defaultMaxObjectSize = 10 << 20

// Config configures a Handler.
type Config struct {
	// Store holds the calendars. Required.
	Store store.Store

	// Prefix is the URL path the handler is mounted at, such as "/dav". It is
	// empty or starts with "/", has no trailing slash and consists of plain
	// ASCII segments (letters, digits and "-._~"). Calendars live
	// under Prefix + "/calendars/".
	Prefix string

	// UsersSegment puts a "users" segment below the principal root, as some
	// older servers lay it out: the principal of a user is
	// Prefix + "/principals/users/{user}/" instead of
	// Prefix + "/principals/{user}/". Calendars stay under
	// Prefix + "/calendars/" either way. The default is false.
	UsersSegment bool

	// Resolve maps the user named in a URL (already percent-decoded) to the
	// store owner, or refuses the request with an error wrapping one of the
	// errors of package access. Any other error answers 500. It is called on
	// every request. Required.
	Resolve func(r *http.Request, urlUser string) (owner string, err error)

	// MaxObjectSize is the largest accepted object in bytes. Zero means 10 MiB.
	MaxObjectSize int64

	// Logger receives warnings and server faults, never object data. Nil
	// discards them.
	Logger *slog.Logger
}

// Handler is an http.Handler for the calendars under a prefix. It is safe
// for concurrent use.
type Handler struct {
	store  store.Store
	prefix string
	// principalsRoot is the escaped path the principals live under, with a
	// trailing slash.
	principalsRoot string
	resolve        func(r *http.Request, urlUser string) (string, error)
	maxSize        int64
	log            *slog.Logger
}

// New checks cfg, applies defaults and returns a Handler. The Config is
// copied.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("caldav: Config.Store is nil")
	}
	if cfg.Resolve == nil {
		return nil, errors.New("caldav: Config.Resolve is nil")
	}
	if err := dav.ValidPrefix(cfg.Prefix); err != nil {
		return nil, fmt.Errorf("caldav: invalid Config.Prefix: %w", err)
	}
	if cfg.MaxObjectSize < 0 {
		return nil, fmt.Errorf("caldav: Config.MaxObjectSize %d is negative", cfg.MaxObjectSize)
	}
	h := &Handler{
		store:          cfg.Store,
		prefix:         cfg.Prefix,
		principalsRoot: cfg.Prefix + "/principals/",
		resolve:        cfg.Resolve,
		maxSize:        cfg.MaxObjectSize,
		log:            cfg.Logger,
	}
	if cfg.UsersSegment {
		h.principalsRoot += "users/"
	}
	if h.maxSize == 0 {
		h.maxSize = defaultMaxObjectSize
	}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	return h, nil
}

// HomeHref returns the escaped URL path of a user's calendar home,
// Prefix + "/calendars/" + user + "/".
func (h *Handler) HomeHref(urlUser string) string {
	return h.prefix + "/calendars/" + dav.EscapeHref(urlUser) + "/"
}

// allowed returns the methods valid for a kind of target.
func allowed(k targetKind) []string {
	switch k {
	case kindHome:
		return []string{"OPTIONS", "PROPFIND"}
	case kindCollection:
		return []string{"OPTIONS", "PROPFIND", "PROPPATCH", "MKCALENDAR", "MKCOL", "DELETE", "REPORT"}
	default:
		return []string{"OPTIONS", "HEAD", "GET", "PUT", "DELETE", "PROPFIND"}
	}
}

// allowHeader is the Allow header value for a kind of target.
func allowHeader(k targetKind) string { return strings.Join(allowed(k), ", ") }

func isAllowed(k targetKind, method string) bool {
	for _, m := range allowed(k) {
		if m == method {
			return true
		}
	}
	return false
}

// davHeader is the DAV compliance header.
var davHeader = dav.ComplianceHeader(dav.CalDAVClasses()...)

// ServeHTTP parses the path, asks Resolve for the store owner and dispatches
// on method and target kind.
//
// A 401 carries no WWW-Authenticate header: the server that composes this
// handler adds the challenge.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "MKCALENDAR" || r.Method == "MKCOL" {
		// Every answer to these is uncacheable: RFC 4791 section 5.3.1 makes
		// the header a MUST for MKCALENDAR, and RFC 4918 section 9.3 says
		// MKCOL responses are not cacheable.
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.Method == http.MethodOptions && r.URL.Path == "*" {
		w.Header().Set("DAV", davHeader)
		w.WriteHeader(http.StatusOK)
		return
	}
	t, derr := h.parsePath(r.URL.EscapedPath())
	if derr != nil {
		dav.WriteError(w, derr)
		return
	}
	owner, err := h.resolve(r, t.user)
	if err != nil {
		h.writeResolveError(w, r, err)
		return
	}
	if owner == "" {
		h.log.Error("resolve returned an empty owner", "method", r.Method, "path", r.URL.EscapedPath())
		dav.WriteError(w, &dav.Error{Status: http.StatusInternalServerError, Message: "internal error"})
		return
	}
	if !isAllowed(t.kind, r.Method) {
		methodNotAllowed(w, t.kind)
		return
	}

	switch r.Method {
	case http.MethodOptions:
		h.options(w, t)
	case "PROPFIND":
		h.propfind(w, r, t, owner)
	case http.MethodGet, http.MethodHead:
		h.getObject(w, r, t, owner)
	case http.MethodPut:
		h.putObject(w, r, t, owner)
	case http.MethodDelete:
		if t.kind == kindCollection {
			h.deleteCollection(w, r, t, owner)
			return
		}
		h.deleteObject(w, r, t, owner)
	case "MKCALENDAR", "MKCOL":
		h.create(w, r, t, owner)
	case "PROPPATCH":
		h.proppatch(w, r, t, owner)
	case "REPORT":
		h.report(w, r, t, owner)
	default:
		// Valid for the kind but not implemented yet.
		methodNotAllowed(w, t.kind)
	}
}

func (h *Handler) writeResolveError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, access.ErrUnauthenticated):
		dav.WriteError(w, &dav.Error{Status: http.StatusUnauthorized, Message: "authentication required"})
	case errors.Is(err, access.ErrForbidden):
		dav.WriteError(w, &dav.Error{Status: http.StatusForbidden, Message: "forbidden"})
	case errors.Is(err, access.ErrUserNotFound):
		dav.WriteError(w, dav.NotFound("user not found"))
	default:
		h.log.Error("resolve failed", "method", r.Method, "path", r.URL.EscapedPath(), "error", err)
		dav.WriteError(w, &dav.Error{Status: http.StatusInternalServerError, Message: "internal error"})
	}
}

func (h *Handler) options(w http.ResponseWriter, t target) {
	hd := w.Header()
	hd.Set("DAV", davHeader)
	hd.Set("Allow", allowHeader(t.kind))
	w.WriteHeader(http.StatusOK)
}

func methodNotAllowed(w http.ResponseWriter, k targetKind) {
	w.Header().Set("Allow", allowHeader(k))
	dav.WriteError(w, &dav.Error{Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
}
