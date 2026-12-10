// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package carddav

import (
	"encoding/xml"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/LukasHirt/groupkit/internal/dav"
	"github.com/LukasHirt/groupkit/store"
)

// Limits on the text properties of an address book.
const (
	maxDisplayNameBytes = 255
	maxDescriptionBytes = 4096
)

// textValue returns the value of a settable property element: its text with
// surrounding whitespace removed. A blank value is the same as no value; the
// property is then unset (the display name falls back to the book name). An
// element with child elements has no text value and is refused, as is a value
// that is too long or not valid UTF-8.
func textValue(name xml.Name, n *dav.Node) (string, *dav.Error) {
	limit := maxDisplayNameBytes
	if name == dav.AddressbookDescription {
		limit = maxDescriptionBytes
	}
	if len(n.Children) > 0 {
		return "", dav.BadRequest("property value has child elements")
	}
	s := n.Text
	if !utf8.ValidString(s) {
		return "", dav.BadRequest("property value is not valid UTF-8")
	}
	s = strings.TrimSpace(s)
	if len(s) > limit {
		return "", dav.BadRequest("property value is too long")
	}
	return s, nil
}

// settable reports whether an address book property can be set by clients.
func settable(name xml.Name) bool {
	return name == dav.DisplayName || name == dav.AddressbookDescription
}

// protectedOnCreate lists the CardDAV and CalendarServer properties that the
// server computes.
var protectedOnCreate = map[xml.Name]bool{
	dav.GetCTag: true,
	dav.N(dav.NSCardDAV, "supported-address-data"):    true,
	dav.N(dav.NSCardDAV, "max-resource-size"):         true,
	dav.N(dav.NSCardDAV, "supported-collation-set"):   true,
	dav.N(dav.NSCardDAV, "addressbook-home-set"):      true,
	dav.N(dav.NSCardDAV, "supported-address-data-v4"): true,
}

// refusedOnCreate reports whether a property that the engine does not handle
// fails the creation: a DAV: property (live or protected) or a computed
// CardDAV one. Any other property is skipped, as clients send extras with a
// new collection.
func refusedOnCreate(name xml.Name) bool {
	return name.Space == dav.NSDAV || protectedOnCreate[name]
}

// mkcol creates an address book. The body is optional; an extended body may
// set the display name and description.
func (h *Handler) mkcol(w http.ResponseWriter, r *http.Request, t target, owner string) {
	body, err := dav.ReadBody(w, r, dav.MaxXMLBytes)
	if err != nil {
		dav.WriteErr(w, err)
		return
	}
	cr, err := dav.ParseMkcol(body)
	if err != nil {
		dav.WriteErr(w, err)
		return
	}

	// Every property is checked, so that each one that cannot be set gets
	// its own status in the DAV:mkcol-response (RFC 5689 section 3, RFC 4918
	// section 9.2.1).
	var props store.Props
	var failed []dav.PropFailure
	hasType := false
	for _, p := range cr.Props {
		switch p.Name {
		case dav.ResourceType:
			hasType = true
		case dav.DisplayName, dav.AddressbookDescription:
			v, verr := textValue(p.Name, p.Node)
			if verr != nil {
				// A value that does not fit the property is 409.
				failed = append(failed, dav.PropFailure{Name: p.Name, Status: http.StatusConflict})
				continue
			}
			if p.Name == dav.DisplayName {
				props.DisplayName = v
			} else {
				props.Description = v
			}
		default:
			if refusedOnCreate(p.Name) {
				// 403, and the server SHOULD name this precondition.
				failed = append(failed, dav.PropFailure{Name: p.Name, Status: http.StatusForbidden,
					Precondition: dav.CannotModifyProtectedProperty})
			}
			// Other properties are skipped.
		}
	}
	if hasType && !bookType(cr.ResourceTypes) {
		// RFC 5689 section 3.3, reported in the propstat as in section 3.5.
		failed = append(failed, dav.PropFailure{Name: dav.ResourceType, Status: http.StatusForbidden,
			Precondition: dav.ValidResourceType})
	}
	if len(failed) > 0 {
		// MKCOL on something that exists stays a 405 whatever the body says.
		if _, gerr := h.store.GetCollection(r.Context(), h.bookRef(owner, t.book)); gerr == nil {
			h.mkcolExists(w, r, t)
			return
		}
		if err := dav.WriteCreationFailure(w, r.Method, h.bookHref(t.user, t.book), cr.Props, failed); err != nil {
			h.log.Warn("cannot write MKCOL response", "collection", t.book, "error", err)
		}
		return
	}

	_, err = h.store.CreateCollection(r.Context(), h.bookRef(owner, t.book), props)
	if errors.Is(err, store.ErrExists) {
		h.mkcolExists(w, r, t)
		return
	}
	if err != nil {
		h.fail(w, r, t, err)
		return
	}
	w.Header().Set("Location", h.bookHref(t.user, t.book))
	w.WriteHeader(http.StatusCreated)
}

// bookType reports whether a resourcetype names an address book:
// CR:addressbook, with or without DAV:collection, and nothing else.
func bookType(types []xml.Name) bool {
	ok := slices.Contains(types, dav.Addressbook)
	for _, rt := range types {
		if rt != dav.Addressbook && rt != dav.Collection {
			ok = false
		}
	}
	return ok
}

// mkcolExists answers MKCOL on a name that exists: 405, advertising what it
// does allow.
func (h *Handler) mkcolExists(w http.ResponseWriter, r *http.Request, t target) {
	w.Header().Set("Allow", strings.Join(slices.DeleteFunc(allowed(t.kind), func(m string) bool { return m == "MKCOL" }), ", "))
	h.fail(w, r, t, store.ErrExists)
}

// proppatch sets or removes the display name and description. It is atomic
// (RFC 4918 section 9.2): if any property cannot be changed, none is. Each
// refused property gets its own status and the others 424. Removing a
// property the engine does not store is a no-op answered 200 (RFC 4918
// section 14.23).
func (h *Handler) proppatch(w http.ResponseWriter, r *http.Request, t target, owner string) {
	body, err := dav.ReadBody(w, r, dav.MaxXMLBytes)
	if err != nil {
		dav.WriteErr(w, err)
		return
	}
	updates, err := dav.ParsePropPatch(body)
	if err != nil {
		dav.WriteErr(w, err)
		return
	}
	ref := h.bookRef(owner, t.book)
	if _, err := h.store.GetCollection(r.Context(), ref); err != nil {
		h.fail(w, r, t, err)
		return
	}

	// The update is atomic (RFC 4918 section 9.2): if any property cannot be
	// changed, none is. A property named twice is applied last-wins and
	// answered once. Each refused property has its own status (section
	// 9.2.1): 403 with cannot-modify-protected-property for a protected one,
	// 403 for one the engine does not store, 409 for a value that does not
	// fit. RFC 6352 names no precondition for these values.
	var upd store.PropsUpdate
	var failed []dav.PropFailure
	var changed []dav.Prop
	seen := map[xml.Name]bool{}
	for _, u := range updates {
		if !seen[u.Name] {
			seen[u.Name] = true
			changed = append(changed, dav.EmptyProp(u.Name))
		}
		if !settable(u.Name) {
			protected := refusedOnCreate(u.Name)
			if u.Remove && !protected {
				// Removing a property that does not exist is not an error.
				continue
			}
			f := dav.PropFailure{Name: u.Name, Status: http.StatusForbidden}
			if protected {
				f.Precondition = dav.CannotModifyProtectedProperty
			}
			failed = append(failed, f)
			continue
		}
		value := ""
		if !u.Remove {
			var verr *dav.Error
			if value, verr = textValue(u.Name, u.Node); verr != nil {
				failed = append(failed, dav.PropFailure{Name: u.Name, Status: http.StatusConflict})
				continue
			}
		}
		if u.Name == dav.DisplayName {
			upd.DisplayName = &value
		} else {
			upd.Description = &value
		}
	}

	var stats []dav.Propstat
	if len(failed) == 0 {
		// Removing only properties that do not exist changes nothing, and
		// the change tag stays.
		if upd != (store.PropsUpdate{}) {
			if _, err := h.store.UpdateCollection(r.Context(), ref, upd); err != nil {
				h.fail(w, r, t, err)
				return
			}
		}
		stats = []dav.Propstat{{Status: http.StatusOK, Props: changed}}
	} else {
		stats = dav.FailurePropstats(updates, failed)
	}
	resp := dav.Response{Href: h.bookHref(t.user, t.book), Propstats: stats}
	if err := dav.WriteMultiStatus(w, slices.Values([]dav.Response{resp}), ""); err != nil {
		h.log.Warn("cannot write PROPPATCH response", "collection", t.book, "error", err)
	}
}

// deleteCollection removes an address book with its objects. Conditional
// headers and Depth are ignored.
func (h *Handler) deleteCollection(w http.ResponseWriter, r *http.Request, t target, owner string) {
	if err := h.store.DeleteCollection(r.Context(), h.bookRef(owner, t.book)); err != nil {
		h.fail(w, r, t, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
