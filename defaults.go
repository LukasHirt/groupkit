// SPDX-FileCopyrightText: 2026 groupkit contributors
//
// SPDX-License-Identifier: Apache-2.0

package groupkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/LukasHirt/groupkit/internal/contentline"
	"github.com/LukasHirt/groupkit/store"
)

// EnsureDefaultCollections gives owner an address book named "contacts"
// (display name "Contacts") unless the owner has an address book, and a
// calendar named "personal" (display name "Personal", for events) unless the
// owner has a calendar that takes events. A calendar takes events when its
// advertised supported-calendar-component-set holds VEVENT (RFC 4791 section
// 5.2.3), the same rule PUT applies: its stored set holds VEVENT, or holds
// neither VEVENT nor VTODO, or there is none. Names do not matter, so it is
// safe to call again and from several goroutines at once. An owner who
// deleted every address book or events calendar gets the default back the
// next time the application calls it.
//
// Before the server stored tasks every calendar took events, so for data
// written then the result is the same as it always was. A task list, a
// calendar whose set holds VTODO and not VEVENT, does not count: an owner
// whose only calendar is a task list gets "personal". It creates no task
// list; EnsureDefaultTaskList does that, and the two can run in either order.
//
// It creates both kinds. A program that disables a protocol calls
// Server.EnsureDefaultCollections instead.
//
// Applications call it when they provision a user, so that clients find a
// collection to save contacts and events in. The server never calls it.
func EnsureDefaultCollections(ctx context.Context, st store.Store, owner string) error {
	return ensureDefaults(ctx, st, owner, true, true)
}

// EnsureDefaultCollections is the package function of the same name for the
// protocols this server has enabled: it skips the address book when
// Config.DisableAddressBooks is set and the calendar when
// Config.DisableCalendars is set. The store is the one in the Config.
func (s *Server) EnsureDefaultCollections(ctx context.Context, owner string) error {
	return ensureDefaults(ctx, s.store, owner, !s.disableBooks, !s.disableCalendars)
}

func ensureDefaults(ctx context.Context, st store.Store, owner string, books, calendars bool) error {
	if st == nil {
		return errors.New("groupkit: store is nil")
	}
	if owner == "" {
		return errors.New("groupkit: owner is empty")
	}
	if books {
		err := ensureCollection(ctx, st, owner, store.KindAddressBook, "contacts", store.Props{DisplayName: "Contacts"},
			func(store.Collection) bool { return true })
		if err != nil {
			return err
		}
	}
	if calendars {
		return ensureCollection(ctx, st, owner, store.KindCalendar, "personal",
			store.Props{DisplayName: "Personal", Components: []string{"VEVENT"}}, takesEvents)
	}
	return nil
}

// ensureCollection creates the named collection unless owner has one of the
// kind for which counts is true. Losing a race to another caller is not an
// error.
func ensureCollection(ctx context.Context, st store.Store, owner string, kind store.Kind, name string, props store.Props,
	counts func(store.Collection) bool) error {
	existing, err := st.ListCollections(ctx, owner, kind)
	if err != nil {
		return fmt.Errorf("groupkit: list %ss: %w", kind, err)
	}
	if slices.ContainsFunc(existing, counts) {
		return nil
	}
	ref := store.CollectionRef{Owner: owner, Kind: kind, Name: name}
	if _, err := st.CreateCollection(ctx, ref, props); err != nil && !errors.Is(err, store.ErrExists) {
		return fmt.Errorf("groupkit: create %s: %w", kind, err)
	}
	return nil
}

// taskListNames are the names EnsureDefaultTaskList tries in turn, so that an
// events calendar the owner already called "tasks" does not stop it.
var taskListNames = []string{"tasks", "tasks-2", "tasks-3", "tasks-4", "tasks-5"}

// EnsureDefaultTaskList gives owner a task list: a calendar named "tasks"
// (display name "Tasks") whose supported-calendar-component-set is VTODO
// alone (RFC 4791 section 5.2.3). It does nothing when the owner already has a
// calendar whose stored component set holds VTODO, compared case-insensitively
// (RFC 5545 section 2), whatever the calendar is called. Calendars stored
// without a set take events only and do not count. When an events calendar is
// already called "tasks", the list is created as "tasks-2", and so on up to
// "tasks-5".
//
// Like EnsureDefaultCollections it is safe to call again and from several
// goroutines at once, and an owner who deleted every task list gets the
// default back the next time the application calls it. It creates no address
// book and no events calendar, and EnsureDefaultCollections creates no task
// list. The two are independent: a task list does not stop
// EnsureDefaultCollections creating "personal", so they can be called in
// either order.
func EnsureDefaultTaskList(ctx context.Context, st store.Store, owner string) error {
	if st == nil {
		return errors.New("groupkit: store is nil")
	}
	if owner == "" {
		return errors.New("groupkit: owner is empty")
	}
	for _, name := range taskListNames {
		has, err := hasTaskList(ctx, st, owner)
		if err != nil || has {
			return err
		}
		ref := store.CollectionRef{Owner: owner, Kind: store.KindCalendar, Name: name}
		_, err = st.CreateCollection(ctx, ref, store.Props{DisplayName: "Tasks", Components: []string{"VTODO"}})
		if err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrExists) {
			return fmt.Errorf("groupkit: create task list: %w", err)
		}
		// Another caller created the list first, or a calendar of the owner's
		// has the name: look again before trying the next name.
	}
	has, err := hasTaskList(ctx, st, owner)
	if err != nil || has {
		return err
	}
	last := len(taskListNames) - 1
	return fmt.Errorf("groupkit: create task list: calendars %s and %s exist and take no tasks",
		strings.Join(taskListNames[:last], ", "), taskListNames[last])
}

// EnsureDefaultTaskList is the package function of the same name, using the
// store in the Config. It does nothing when Config.DisableCalendars is set.
func (s *Server) EnsureDefaultTaskList(ctx context.Context, owner string) error {
	if s.disableCalendars {
		if owner == "" {
			return errors.New("groupkit: owner is empty")
		}
		return nil
	}
	return EnsureDefaultTaskList(ctx, s.store, owner)
}

// hasTaskList reports whether owner has a calendar whose stored component set
// holds VTODO.
func hasTaskList(ctx context.Context, st store.Store, owner string) (bool, error) {
	cals, err := st.ListCollections(ctx, owner, store.KindCalendar)
	if err != nil {
		return false, fmt.Errorf("groupkit: list %ss: %w", store.KindCalendar, err)
	}
	for _, c := range cals {
		for _, comp := range c.Props.Components {
			if contentline.EqualFoldASCII(comp, "VTODO") {
				return true, nil
			}
		}
	}
	return false, nil
}

// takesEvents reports whether c takes events: whether VEVENT is in its
// advertised component set, which is its stored set limited to VEVENT and
// VTODO, or VEVENT when that leaves nothing (the rule caldav's PUT applies,
// RFC 4791 section 5.3.2.1). Names compare case-insensitively (RFC 5545
// section 2).
func takesEvents(c store.Collection) bool {
	served := false
	for _, comp := range c.Props.Components {
		if contentline.EqualFoldASCII(comp, "VEVENT") {
			return true
		}
		if contentline.EqualFoldASCII(comp, "VTODO") {
			served = true
		}
	}
	return !served
}
