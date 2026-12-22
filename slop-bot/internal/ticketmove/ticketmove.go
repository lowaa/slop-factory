// Package ticketmove checks that tickets moved from one store to another,
// in either direction, arrived whole.
package ticketmove

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Reader is what of a ticketing system is compared.
type Reader interface {
	tickets.Lister
	Blockers(ctx context.Context, ticket ident.TicketID) (*tickets.BlockerSet, error)
}

// Report is what a comparison read and found.
type Report struct {
	Tickets  int `json:"tickets"`
	Comments int `json:"comments"`
	Blockers int `json:"blockers"`
	Claims   int `json:"claims"`
	Agents   int `json:"agents"`
	// Differences are one line each; none when everything is the same.
	Differences []string `json:"differences"`
}

func (r *Report) differ(format string, args ...any) {
	r.Differences = append(r.Differences, fmt.Sprintf(format, args...))
}

// Compare compares every ticket in file with the server's, with their
// comments, blockers and claims.
func Compare(ctx context.Context, file, server Reader) (*Report, error) {
	all := &tickets.Query{WithComments: true}
	was, err := tickets.ListAll(ctx, file, all)
	if err != nil {
		return nil, fmt.Errorf("reading the file: %w", err)
	}
	is, err := tickets.ListAll(ctx, server, all)
	if err != nil {
		return nil, fmt.Errorf("reading the server: %w", err)
	}
	there := make(map[ident.TicketID]*tickets.Ticket, len(is))
	for _, t := range is {
		there[t.ID] = t
	}
	r := &Report{Tickets: len(was), Differences: []string{}}
	for _, t := range was {
		r.Comments += len(t.Comments)
		if t.ClaimedBy != "" {
			r.Claims++
		}
		other := there[t.ID]
		if other == nil {
			r.differ("ticket %s is only in the file", t.ID)
			continue
		}
		delete(there, t.ID)
		if fields := differing(t, other); len(fields) > 0 {
			r.differ("ticket %s differs in %s", t.ID, strings.Join(fields, ", "))
		}
		if err := r.blockers(ctx, t.ID, file, server); err != nil {
			return nil, err
		}
	}
	for _, t := range is {
		if there[t.ID] != nil {
			r.differ("ticket %s is only on the server", t.ID)
		}
	}
	return r, nil
}

func (r *Report) blockers(ctx context.Context, id ident.TicketID, file, server Reader) error {
	was, err := file.Blockers(ctx, id)
	if err != nil {
		return fmt.Errorf("reading the file: %w", err)
	}
	is, err := server.Blockers(ctx, id)
	if err != nil {
		return fmt.Errorf("reading the server: %w", err)
	}
	r.Blockers += len(was.BlockedBy)
	if fields := differing(was, is); len(fields) > 0 {
		r.differ("ticket %s's blockers differ in %s", id, strings.Join(fields, ", "))
	}
	return nil
}

// CheckAgents checks that each live agent's ticket is on the server, and that no
// other host has it. One nobody has claimed is claimed when slop-bot starts.
func (r *Report) CheckAgents(ctx context.Context, live []*state.Agent, server Reader, machine ident.MachineID) error {
	r.Agents = len(live)
	if len(live) == 0 {
		return nil
	}
	q := &tickets.Query{}
	for _, a := range live {
		q.IDs = append(q.IDs, a.Ticket)
	}
	found, err := tickets.ListAll(ctx, server, q)
	if err != nil {
		return fmt.Errorf("reading the server: %w", err)
	}
	for _, a := range live {
		i := slices.IndexFunc(found, func(t *tickets.Ticket) bool { return t.ID == a.Ticket })
		if i < 0 {
			r.differ("agent %s's ticket %s isn't on the server", a.ID, a.Ticket)
			continue
		}
		if host := hosts.Other(found[i], machine); host != "" {
			r.differ("agent %s's ticket %s is claimed by %s", a.ID, a.Ticket, host)
		}
	}
	return nil
}

// differing names the fields two structs of one type differ in. It walks the
// type, so a field added to a ticket is compared without being listed here.
func differing[T any](a, b *T) []string {
	av, bv := reflect.ValueOf(a).Elem(), reflect.ValueOf(b).Elem()
	var names []string
	for i := range av.NumField() {
		if canon(av.Field(i).Interface()) != canon(bv.Field(i).Interface()) {
			names = append(names, av.Type().Field(i).Name)
		}
	}
	return names
}

// canon is v as text that is the same for equal values: no list and an empty
// one are, and so is a time in any zone.
func canon(v any) string {
	switch v := v.(type) {
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	case []tickets.Comment:
		v = slices.Clone(v)
		for i := range v {
			v[i].CreatedAt = v[i].CreatedAt.UTC()
		}
		return text(v)
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice && rv.Len() == 0 {
		return ""
	}
	return text(v)
}

func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(b)
}
