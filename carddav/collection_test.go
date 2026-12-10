// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package carddav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/LukasHirt/groupkit/internal/dav"
	"github.com/LukasHirt/groupkit/store"
	"github.com/LukasHirt/groupkit/store/memory"
)

const (
	homeURL = "/dav/addressbooks/alice/"
	newURL  = "/dav/addressbooks/alice/new/"
)

var newRef = store.CollectionRef{Owner: "alice", Kind: store.KindAddressBook, Name: "new"}

// emptyFixture is a handler over an empty store; alice resolves to "alice".
func emptyFixture(t *testing.T, st store.Store) *objFixture {
	t.Helper()
	h, err := New(Config{Store: st, Prefix: "/dav", Resolve: resolveAs("alice"), MaxObjectSize: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return &objFixture{h: h, st: st}
}

func (f *objFixture) getBook(t *testing.T, ref store.CollectionRef) (store.Collection, error) {
	t.Helper()
	return f.st.GetCollection(context.Background(), ref)
}

const mkcolNS = `xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav" xmlns:L="urn:ietf:params:xml:ns:caldav"`

func mkcolBody(props string) []byte {
	return []byte(`<?xml version="1.0"?><D:mkcol ` + mkcolNS + `><D:set><D:prop>` + props + `</D:prop></D:set></D:mkcol>`)
}

func patchBody(blocks string) []byte {
	return []byte(`<?xml version="1.0"?><D:propertyupdate ` + mkcolNS + ` xmlns:X="urn:x">` + blocks + `</D:propertyupdate>`)
}

func eachStore(t *testing.T, fn func(t *testing.T, st store.Store)) {
	t.Helper()
	for name, mk := range storeFactories {
		t.Run(name, func(t *testing.T) { fn(t, mk(t)) })
	}
}

func TestMkcolPlain(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := emptyFixture(t, st)
		rec := f.doPath("MKCOL", newURL, nil, nil)
		wantStatus(t, rec, http.StatusCreated)
		if loc := rec.Header().Get("Location"); loc != newURL {
			t.Errorf("Location = %q", loc)
		}
		if _, err := f.getBook(t, newRef); err != nil {
			t.Fatal(err)
		}
		rec = f.doPath("PROPFIND", homeURL, nil, hdrs{"Depth": "1"})
		r := parseReply(t, rec)
		if len(r.hrefs) != 2 || r.hrefs[1] != newURL {
			t.Errorf("hrefs = %v", r.hrefs)
		}
		rec = f.doPath("PROPFIND", newURL, nil, hdrs{"Depth": "0"})
		wantStatus(t, rec, http.StatusMultiStatus)
	})
}

func TestMkcolNoTrailingSlashAndEscapedLocation(t *testing.T) {
	f := emptyFixture(t, memory.New())
	rec := f.doPath("MKCOL", "/dav/addressbooks/alice/my%20book", nil, nil)
	wantStatus(t, rec, http.StatusCreated)
	if loc := rec.Header().Get("Location"); loc != "/dav/addressbooks/alice/my%20book/" {
		t.Errorf("Location = %q", loc)
	}
}

func TestMkcolExtended(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := emptyFixture(t, st)
		body := mkcolBody(`<D:resourcetype><D:collection/><C:addressbook/></D:resourcetype>` +
			`<D:displayname>Work</D:displayname><C:addressbook-description>Colleagues</C:addressbook-description>`)
		wantStatus(t, f.doPath("MKCOL", newURL, body, nil), http.StatusCreated)
		c, err := f.getBook(t, newRef)
		if err != nil {
			t.Fatal(err)
		}
		if c.Props.DisplayName != "Work" || c.Props.Description != "Colleagues" {
			t.Errorf("props = %+v", c.Props)
		}
	})
}

func TestMkcolResourceTypeOnlyAddressbook(t *testing.T) {
	f := emptyFixture(t, memory.New())
	body := mkcolBody(`<D:resourcetype><C:addressbook/></D:resourcetype>`)
	wantStatus(t, f.doPath("MKCOL", newURL, body, nil), http.StatusCreated)
}

func TestMkcolRejected(t *testing.T) {
	tests := []struct {
		name  string
		props string
		prop  string
		pre   string
	}{
		{"calendar type", `<D:resourcetype><D:collection/><L:calendar/></D:resourcetype>`, "resourcetype", "valid-resourcetype"},
		{"collection only", `<D:resourcetype><D:collection/></D:resourcetype>`, "resourcetype", "valid-resourcetype"},
		{"empty type", `<D:resourcetype/>`, "resourcetype", "valid-resourcetype"},
		{"addressbook and calendar", `<D:resourcetype><C:addressbook/><L:calendar/></D:resourcetype>`, "resourcetype", "valid-resourcetype"},
		{"unknown DAV property", `<D:thing>1</D:thing>`, "thing", "cannot-modify-protected-property"},
		{"protected property", `<D:getetag>"x"</D:getetag>`, "getetag", "cannot-modify-protected-property"},
		{"getctag", `<CS:getctag xmlns:CS="http://calendarserver.org/ns/">1</CS:getctag>`, "getctag", "cannot-modify-protected-property"},
		{"max-resource-size", `<C:max-resource-size>1</C:max-resource-size>`, "max-resource-size", "cannot-modify-protected-property"},
		{"valid beside protected", `<D:displayname>A</D:displayname><D:getetag>"x"</D:getetag>`, "getetag", "cannot-modify-protected-property"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, st store.Store) {
				f := emptyFixture(t, st)
				rec := f.doPath("MKCOL", newURL, mkcolBody(tt.props), nil)
				got := mkcolFailure(t, rec)
				if got[tt.prop] != (propResult{http.StatusForbidden, tt.pre}) {
					t.Errorf("%s: %+v", tt.prop, got[tt.prop])
				}
				if _, err := f.getBook(t, newRef); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("book exists after rejection: %v", err)
				}
			})
		})
	}
}

// Properties the engine does not handle, outside DAV:, are skipped when an
// address book is created.
func TestMkcolSkipsForeignProperties(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := emptyFixture(t, st)
		body := mkcolBody(`<D:resourcetype><D:collection/><C:addressbook/></D:resourcetype>` +
			`<X:thing xmlns:X="urn:x">1</X:thing><L:schedule-calendar-transp xmlns:L="urn:ietf:params:xml:ns:caldav"/>` +
			`<D:displayname>Kept</D:displayname><C:addressbook-description>Desc</C:addressbook-description>`)
		wantStatus(t, f.doPath("MKCOL", newURL, body, nil), http.StatusCreated)
		c, err := f.getBook(t, newRef)
		if err != nil {
			t.Fatal(err)
		}
		if c.Props.DisplayName != "Kept" || c.Props.Description != "Desc" {
			t.Errorf("props = %+v", c.Props)
		}
	})
}

func TestMkcolBadRequests(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		path string
	}{
		{"malformed", []byte("<D:mkcol"), newURL},
		{"wrong root", []byte(`<a xmlns="DAV:"/>`), newURL},
		{"remove", []byte(`<D:mkcol ` + mkcolNS + `><D:remove><D:prop><D:displayname/></D:prop></D:remove></D:mkcol>`), newURL},
		{"dotdot", nil, "/dav/addressbooks/alice/.."},
		{"encoded dotdot", nil, "/dav/addressbooks/alice/%2e%2e/"},
		{"encoded slash", nil, "/dav/addressbooks/alice/a%2Fb/"},
		{"300 bytes", nil, "/dav/addressbooks/alice/" + strings.Repeat("a", 300) + "/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := emptyFixture(t, memory.New())
			wantStatus(t, f.doPath("MKCOL", tt.path, tt.body, nil), http.StatusBadRequest)
			list, _ := f.st.ListCollections(context.Background(), "alice", store.KindAddressBook)
			if len(list) != 0 {
				t.Errorf("created %v", list)
			}
		})
	}
}

func TestMkcolBoundaryLengths(t *testing.T) {
	f := emptyFixture(t, memory.New())
	body := mkcolBody(`<D:displayname>` + strings.Repeat("é", 127) + `x</D:displayname>` +
		`<C:addressbook-description>` + strings.Repeat("d", 4096) + `</C:addressbook-description>`)
	wantStatus(t, f.doPath("MKCOL", newURL, body, nil), http.StatusCreated)
}

func TestMkcolExistsHomeObjectAndTooLarge(t *testing.T) {
	f := memFixture(t)
	rec := f.doPath("MKCOL", objBase, nil, nil)
	wantStatus(t, rec, http.StatusMethodNotAllowed)
	if rec.Header().Get("Allow") == "" {
		t.Error("no Allow header")
	}
	for _, p := range []string{homeURL, objBase + "x.vcf"} {
		rec := f.doPath("MKCOL", p, nil, nil)
		wantStatus(t, rec, http.StatusMethodNotAllowed)
		if a := rec.Header().Get("Allow"); strings.Contains(a, "MKCOL") {
			t.Errorf("%s Allow = %q", p, a)
		}
	}
	big := bytes.Repeat([]byte(" "), dav.MaxXMLBytes+1)
	wantStatus(t, f.doPath("MKCOL", newURL, big, nil), http.StatusRequestEntityTooLarge)
}

func TestMkcolConcurrent(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := emptyFixture(t, st)
		const n = 12
		codes := make([]int, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i] = f.doPath("MKCOL", newURL, nil, nil).Code
			}()
		}
		wg.Wait()
		created := 0
		for _, c := range codes {
			switch c {
			case http.StatusCreated:
				created++
			case http.StatusMethodNotAllowed:
			default:
				t.Errorf("unexpected status %d", c)
			}
		}
		if created != 1 {
			t.Errorf("created = %d, want 1 (%v)", created, codes)
		}
	})
}

func TestMkcolUsesResolvedOwner(t *testing.T) {
	st := memory.New()
	h, err := New(Config{Store: st, Prefix: "/dav", Resolve: func(_ *http.Request, u string) (string, error) {
		return "owner-" + u, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("MKCOL", "/dav/addressbooks/bob/b/", nil))
	wantStatus(t, rec, http.StatusCreated)
	if _, err := st.GetCollection(context.Background(), store.CollectionRef{Owner: "owner-bob", Kind: store.KindAddressBook, Name: "b"}); err != nil {
		t.Errorf("not under the resolved owner: %v", err)
	}
	if _, err := st.GetCollection(context.Background(), store.CollectionRef{Owner: "bob", Kind: store.KindAddressBook, Name: "b"}); err == nil {
		t.Error("created under the URL user")
	}
	// PROPPATCH and DELETE use the resolved owner too.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("PROPPATCH", "/dav/addressbooks/bob/b/", bytes.NewReader(patchBody(`<D:set><D:prop><D:displayname>B</D:displayname></D:prop></D:set>`)))
	h.ServeHTTP(rec, req)
	wantStatus(t, rec, http.StatusMultiStatus)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/dav/addressbooks/bob/b/", nil))
	wantStatus(t, rec, http.StatusNoContent)
}

// patchFixture is a fixture whose book "contacts" has a name and a description.
func patchFixture(t *testing.T, st store.Store) *objFixture {
	t.Helper()
	f := newObjFixture(t, st, 1<<20)
	d, e := "Old", "Old desc"
	if _, err := st.UpdateCollection(context.Background(), objRef, store.PropsUpdate{DisplayName: &d, Description: &e}); err != nil {
		t.Fatal(err)
	}
	return f
}

func ctag(t *testing.T, f *objFixture) string {
	t.Helper()
	rec := f.doPath("PROPFIND", objBase, []byte(propBody(`<CS:getctag/>`)), hdrs{"Depth": "0"})
	r := parseReply(t, rec)
	return r.must(t, 0, dav.GetCTag).Text
}

func TestProppatchSetAndRemove(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := patchFixture(t, st)
		before := ctag(t, f)
		rec := f.doPath("PROPPATCH", objBase, patchBody(
			`<D:set><D:prop><D:displayname>New</D:displayname></D:prop></D:set>`+
				`<D:remove><D:prop><C:addressbook-description/></D:prop></D:remove>`), nil)
		r := parseReply(t, rec)
		if len(r.hrefs) != 1 || r.hrefs[0] != objBase {
			t.Fatalf("hrefs = %v", r.hrefs)
		}
		if len(r.props[0]) != 1 || len(r.props[0][200]) != 2 {
			t.Fatalf("props = %v", r.props)
		}
		if r.find(t, 0, 200, dav.DisplayName) == nil || r.find(t, 0, 200, dav.AddressbookDescription) == nil {
			t.Errorf("missing 200 props: %v", r.props[0])
		}
		c, _ := f.getBook(t, objRef)
		if c.Props.DisplayName != "New" || c.Props.Description != "" {
			t.Errorf("props = %+v", c.Props)
		}
		if after := ctag(t, f); after == before {
			t.Errorf("ctag unchanged: %s", after)
		}
		// PROPFIND shows the new values.
		r = parseReply(t, f.doPath("PROPFIND", objBase, []byte(propBody(`<D:displayname/>`)), hdrs{"Depth": "0"}))
		if got := r.must(t, 0, dav.DisplayName).Text; got != "New" {
			t.Errorf("displayname = %q", got)
		}
	})
}

func TestProppatchRemoveDisplayNameFallsBack(t *testing.T) {
	f := patchFixture(t, memory.New())
	wantStatus(t, f.doPath("PROPPATCH", objBase, patchBody(`<D:remove><D:prop><D:displayname/></D:prop></D:remove>`), nil), 207)
	r := parseReply(t, f.doPath("PROPFIND", objBase, []byte(propBody(`<D:displayname/>`)), hdrs{"Depth": "0"}))
	if got := r.must(t, 0, dav.DisplayName).Text; got != "contacts" {
		t.Errorf("displayname = %q", got)
	}
}

// A PROPPATCH is atomic (RFC 4918 section 9.2): when one property cannot be
// changed, nothing is, and each refused property has its own status (section
// 9.2.1): 403 with cannot-modify-protected-property for a protected one, 403
// for one the server does not store, 409 for a value that does not fit. The
// others are 424 and come last.
func TestProppatchDenied(t *testing.T) {
	protected := propResult{http.StatusForbidden, "cannot-modify-protected-property"}
	tests := []struct {
		name   string
		blocks string
		denied map[string]propResult
		failed []string
	}{
		{"protected beside valid",
			`<D:set><D:prop><D:displayname>X</D:displayname><CS:getctag xmlns:CS="http://calendarserver.org/ns/">9</CS:getctag></D:prop></D:set>`,
			map[string]propResult{"getctag": protected}, []string{"displayname"}},
		{"resourcetype",
			`<D:set><D:prop><D:resourcetype><C:addressbook/></D:resourcetype><C:addressbook-description>X</C:addressbook-description></D:prop></D:set>`,
			map[string]propResult{"resourcetype": protected}, []string{"addressbook-description"}},
		{"supported-address-data",
			`<D:set><D:prop><C:supported-address-data/></D:prop></D:set>`,
			map[string]propResult{"supported-address-data": protected}, nil},
		{"foreign property",
			`<D:set><D:prop><X:thing>1</X:thing><D:displayname>X</D:displayname></D:prop></D:set><D:remove><D:prop><C:addressbook-description/></D:prop></D:remove>`,
			map[string]propResult{"thing": {status: http.StatusForbidden}}, []string{"displayname", "addressbook-description"}},
		{"sync-token",
			`<D:remove><D:prop><D:sync-token/></D:prop></D:remove>`,
			map[string]propResult{"sync-token": protected}, nil},
		{"too long",
			`<D:set><D:prop><D:displayname>` + strings.Repeat("x", 256) + `</D:displayname><C:addressbook-description>ok</C:addressbook-description></D:prop></D:set>`,
			map[string]propResult{"displayname": {status: http.StatusConflict}}, []string{"addressbook-description"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, st store.Store) {
				f := patchFixture(t, st)
				before, _ := f.getBook(t, objRef)
				rec := f.doPath("PROPPATCH", objBase, patchBody(tt.blocks), nil)
				got := proppatchResults(t, rec)
				var dep []string
				for name, res := range got {
					switch {
					case res.status == http.StatusFailedDependency:
						dep = append(dep, name)
					case tt.denied[name] != res:
						t.Errorf("%s: got %+v, want %+v", name, res, tt.denied[name])
					}
				}
				for name := range tt.denied {
					if _, ok := got[name]; !ok {
						t.Errorf("%s missing", name)
					}
				}
				slices.Sort(dep)
				want := slices.Clone(tt.failed)
				slices.Sort(want)
				if !slices.Equal(dep, want) {
					t.Errorf("424 = %v, want %v", dep, want)
				}
				body := rec.Body.String()
				if len(tt.failed) > 0 && strings.LastIndex(body, "HTTP/1.1 4") != strings.Index(body, "HTTP/1.1 424") {
					t.Errorf("424 is not the last propstat: %s", body)
				}
				after, _ := f.getBook(t, objRef)
				if !reflect.DeepEqual(before, after) {
					t.Errorf("store changed:\nbefore %+v\nafter  %+v", before, after)
				}
			})
		})
	}
}

// proppatchResults returns the result of each property of a PROPPATCH 207.
func proppatchResults(t *testing.T, rec *httptest.ResponseRecorder) map[string]propResult {
	t.Helper()
	wantStatus(t, rec, http.StatusMultiStatus)
	root, err := dav.ParseXML(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	resps := root.Kids(dav.ResponseEl)
	if len(resps) != 1 {
		t.Fatalf("%d responses", len(resps))
	}
	return propstatsOf(t, resps[0])
}

// propstatsOf returns the result of each property in the DAV:propstat
// elements under n.
func propstatsOf(t *testing.T, n *dav.Node) map[string]propResult {
	t.Helper()
	out := map[string]propResult{}
	for _, ps := range n.Kids(dav.PropstatEl) {
		var res propResult
		if _, err := fmt.Sscanf(ps.Child(dav.Status).Text, "HTTP/1.1 %d", &res.status); err != nil {
			t.Fatal(err)
		}
		if e := ps.Child(dav.ErrorEl); e != nil && len(e.Children) > 0 {
			res.pre = e.Children[0].Name.Local
		}
		for _, p := range ps.Child(dav.PropEl).Children {
			out[p.Name.Local] = res
		}
	}
	return out
}

func TestProppatchBadRequests(t *testing.T) {
	tests := map[string][]byte{
		"empty body":    nil,
		"malformed":     []byte("<D:propertyupdate"),
		"wrong root":    []byte(`<a xmlns="DAV:"/>`),
		"empty update":  patchBody(``),
		"empty set":     patchBody(`<D:set><D:prop/></D:set>`),
		"set without p": patchBody(`<D:set/>`),
		"doctype":       []byte(`<!DOCTYPE x [<!ENTITY a "b">]><D:propertyupdate xmlns:D="DAV:"/>`),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			f := patchFixture(t, memory.New())
			before, _ := f.getBook(t, objRef)
			wantStatus(t, f.doPath("PROPPATCH", objBase, body, nil), http.StatusBadRequest)
			after, _ := f.getBook(t, objRef)
			if !reflect.DeepEqual(before, after) {
				t.Error("store changed")
			}
		})
	}
}

func TestProppatchMissingHomeObject(t *testing.T) {
	f := patchFixture(t, memory.New())
	body := patchBody(`<D:set><D:prop><D:displayname>X</D:displayname></D:prop></D:set>`)
	wantStatus(t, f.doPath("PROPPATCH", "/dav/addressbooks/alice/nope/", body, nil), http.StatusNotFound)
	// Even a request that would fail is 404 for a missing book.
	bad := patchBody(`<D:set><D:prop><X:y>1</X:y></D:prop></D:set>`)
	wantStatus(t, f.doPath("PROPPATCH", "/dav/addressbooks/alice/nope/", bad, nil), http.StatusNotFound)
	wantStatus(t, f.doPath("PROPPATCH", homeURL, body, nil), http.StatusMethodNotAllowed)
	wantStatus(t, f.doPath("PROPPATCH", objBase+"x.vcf", body, nil), http.StatusMethodNotAllowed)
}

func TestDeleteCollection(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := newObjFixture(t, st, 1<<20)
		wantStatus(t, f.do("PUT", "a.vcf", card("a"), vcType), http.StatusCreated)
		wantStatus(t, f.do("PUT", "b.vcf", card("b"), vcType), http.StatusCreated)
		rec := f.doPath("DELETE", objBase, nil, hdrs{"If-Match": `"nothing"`, "Depth": "0"})
		wantStatus(t, rec, http.StatusNoContent)
		wantStatus(t, f.doPath("PROPFIND", objBase, nil, hdrs{"Depth": "0"}), http.StatusNotFound)
		wantStatus(t, f.do("GET", "a.vcf", nil, nil), http.StatusNotFound)
		if _, err := st.GetObject(context.Background(), objRef, "a.vcf"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GetObject err = %v", err)
		}
		wantStatus(t, f.doPath("DELETE", objBase, nil, nil), http.StatusNotFound)
		// The name can be created again.
		wantStatus(t, f.doPath("MKCOL", objBase, nil, nil), http.StatusCreated)
	})
}

func TestDeleteCollectionHomeIs405(t *testing.T) {
	f := memFixture(t)
	rec := f.doPath("DELETE", homeURL, nil, nil)
	wantStatus(t, rec, http.StatusMethodNotAllowed)
	if strings.Contains(rec.Header().Get("Allow"), "DELETE") {
		t.Errorf("Allow = %q", rec.Header().Get("Allow"))
	}
}

func TestCtagChangesMonotonic(t *testing.T) {
	f := patchFixture(t, memory.New())
	a := ctag(t, f)
	wantStatus(t, f.doPath("PROPPATCH", objBase, patchBody(`<D:set><D:prop><D:displayname>Z</D:displayname></D:prop></D:set>`), nil), 207)
	b := ctag(t, f)
	x, _ := strconv.ParseUint(a, 10, 64)
	y, _ := strconv.ParseUint(b, 10, 64)
	if y <= x {
		t.Errorf("ctag %s -> %s", a, b)
	}
}

type createErrStore struct {
	store.Store
	err error
}

func (c createErrStore) CreateCollection(context.Context, store.CollectionRef, store.Props) (store.Collection, error) {
	return store.Collection{}, c.err
}

// Allow is advertised for an existing name only, not for other failures.
func TestMkcolAllowOnlyForExistingName(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		code int
	}{
		"fault":        {errSecret, http.StatusInternalServerError},
		"invalid name": {store.ErrInvalidName, http.StatusBadRequest},
		"exists":       {store.ErrExists, http.StatusMethodNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			f := emptyFixture(t, createErrStore{Store: memory.New(), err: tt.err})
			rec := f.doPath("MKCOL", newURL, nil, nil)
			wantStatus(t, rec, tt.code)
			a := rec.Header().Get("Allow")
			if tt.err == store.ErrExists && (a == "" || strings.Contains(a, "MKCOL")) {
				t.Errorf("Allow = %q, want the methods of an address book", a)
			}
			if tt.err != store.ErrExists && a != "" {
				t.Errorf("Allow = %q on a failure that is not a clash", a)
			}
		})
	}
}

// propResult is the status of one property in a failed MKCOL, and the local
// name of the precondition in its propstat, if any.
type propResult struct {
	status int
	pre    string
}

// mkcolFailure parses the answer to an extended MKCOL that failed because of
// properties in its body: 403 with a DAV:mkcol-response (RFC 5689 section
// 3). Every property that did not fail itself must be 424.
func mkcolFailure(t *testing.T, rec *httptest.ResponseRecorder) map[string]propResult {
	t.Helper()
	wantStatus(t, rec, http.StatusForbidden)
	root, err := dav.ParseXML(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("body is not XML: %v; %q", err, rec.Body.String())
	}
	if root.Name != dav.N(dav.NSDAV, "mkcol-response") {
		t.Fatalf("root = %v", root.Name)
	}
	out := propstatsOf(t, root)
	failed := 0
	for _, res := range out {
		if res.status != http.StatusFailedDependency {
			failed++
		}
	}
	if failed == 0 {
		t.Errorf("no failed property in %v", out)
	}
	return out
}

// Each property that fails an extended MKCOL gets its own status (RFC 4918
// section 9.2.1): 403 with cannot-modify-protected-property for a protected
// one, 409 for a value that does not fit; the others get 424 (RFC 5689
// section 3).
func TestMkcolFailureStatuses(t *testing.T) {
	long := strings.Repeat("x", 256)
	tests := []struct {
		name  string
		props string
		want  map[string]propResult
	}{
		{"long name", `<D:displayname>` + long + `</D:displayname>`,
			map[string]propResult{"displayname": {status: http.StatusConflict}}},
		{"long description", `<C:addressbook-description>` + strings.Repeat("x", 4097) + `</C:addressbook-description><D:displayname>A</D:displayname>`,
			map[string]propResult{"addressbook-description": {status: http.StatusConflict}, "displayname": {status: http.StatusFailedDependency}}},
		{"several", `<D:resourcetype><D:collection/><C:addressbook/></D:resourcetype><D:displayname>` + long + `</D:displayname>` +
			`<D:getetag>"x"</D:getetag><X:thing xmlns:X="urn:x">1</X:thing><C:addressbook-description>d</C:addressbook-description>`,
			map[string]propResult{
				"displayname":             {status: http.StatusConflict},
				"getetag":                 {http.StatusForbidden, "cannot-modify-protected-property"},
				"resourcetype":            {status: http.StatusFailedDependency},
				"thing":                   {status: http.StatusFailedDependency},
				"addressbook-description": {status: http.StatusFailedDependency},
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, st store.Store) {
				f := emptyFixture(t, st)
				got := mkcolFailure(t, f.doPath("MKCOL", newURL, mkcolBody(tt.props), nil))
				if !maps.Equal(got, tt.want) {
					t.Errorf("got %v\nwant %v", got, tt.want)
				}
				if _, err := f.getBook(t, newRef); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("book exists after rejection: %v", err)
				}
			})
		})
	}
}

// An existing name is a 405 with Allow, whatever property in the body fails.
func TestMkcolFailureOnExistingNameIs405(t *testing.T) {
	for name, props := range map[string]string{
		"protected": `<D:getetag>"x"</D:getetag>`,
		"long name": `<D:displayname>` + strings.Repeat("x", 256) + `</D:displayname>`,
		"type":      `<D:resourcetype><D:collection/></D:resourcetype>`,
	} {
		t.Run(name, func(t *testing.T) {
			f := emptyFixture(t, memory.New())
			wantStatus(t, f.doPath("MKCOL", newURL, nil, nil), http.StatusCreated)
			rec := f.doPath("MKCOL", newURL, mkcolBody(props), nil)
			wantStatus(t, rec, http.StatusMethodNotAllowed)
			if a := rec.Header().Get("Allow"); a == "" || strings.Contains(a, "MKCOL") {
				t.Errorf("Allow = %q", a)
			}
		})
	}
}

// RFC 4918 section 14.23: removing a property that does not exist is not an
// error, so it is 200, and nothing changes. Removing a protected property is
// still 403.
func TestProppatchRemoveAbsentProperty(t *testing.T) {
	eachStore(t, func(t *testing.T, st store.Store) {
		f := patchFixture(t, st)
		before, _ := f.getBook(t, objRef)
		got := proppatchResults(t, f.doPath("PROPPATCH", objBase, patchBody(`<D:remove><D:prop><X:thing/></D:prop></D:remove>`), nil))
		if len(got) != 1 || got["thing"].status != http.StatusOK {
			t.Errorf("results = %v", got)
		}
		if after, _ := f.getBook(t, objRef); !reflect.DeepEqual(before, after) {
			t.Errorf("store changed:\nbefore %+v\nafter  %+v", before, after)
		}
		got = proppatchResults(t, f.doPath("PROPPATCH", objBase, patchBody(`<D:remove><D:prop><X:thing/><D:getetag/></D:prop></D:remove>`), nil))
		if got["getetag"] != (propResult{http.StatusForbidden, "cannot-modify-protected-property"}) || got["thing"].status != http.StatusFailedDependency {
			t.Errorf("results = %v", got)
		}
	})
}

// RFC 4918 section 9.3: MKCOL responses are not cached.
func TestMkcolCacheControl(t *testing.T) {
	f := emptyFixture(t, memory.New())
	for _, rec := range []*httptest.ResponseRecorder{
		f.doPath("MKCOL", newURL, nil, nil),
		f.doPath("MKCOL", newURL, nil, nil),
		f.doPath("MKCOL", "/dav/addressbooks/alice/j/", mkcolBody(`<D:getetag>"x"</D:getetag>`), nil),
		f.doPath("MKCOL", "/dav/addressbooks/alice/%2e%2e/", nil, nil),
	} {
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("status %d: Cache-Control = %q", rec.Code, cc)
		}
	}
}
