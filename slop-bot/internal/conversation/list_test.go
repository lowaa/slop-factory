package conversation

import (
	"context"
	"testing"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *fixture) list(filter Filter, after *Cursor, limit int) *Page {
	f.t.Helper()
	p, err := f.List(f.t.Context(), filter, after, limit)
	require.NoError(f.t, err)
	return p
}

func TestScopedSearchAndArchive(t *testing.T) {
	t.Parallel()
	f := setup(t)
	scopes := []Scope{{Global, ""}, {Repository, "a"}, {Repository, "b"}, {Ticket, "a"}, {Ticket, "a:1"}}
	for _, scope := range scopes {
		c := f.create(scope, "one")
		f.send(c.ID, "shared", "100%_Found")
		f.create(scope, "100xxfound")
	}
	all := Filter{AllScopes: true, Search: "%_found"}
	first := f.list(all, nil, 2)
	require.Len(t, first.Items, 2)
	require.NotNil(t, first.Next)
	assert.Len(t, f.list(all, first.Next, 10).Items, len(scopes)-2)
	all.Scope = scopes[0]
	_, err := f.List(t.Context(), all, nil, 2)
	require.ErrorIs(t, err, ErrInvalid)
	all.AllScopes = false
	_, err = f.List(t.Context(), all, first.Next, 2)
	require.ErrorIs(t, err, ErrInvalid)
	for _, scope := range scopes {
		filter := Filter{Scope: scope, Search: "%_found"}
		matches := f.list(filter, nil, 10).Items
		require.Len(t, matches, 1)
		c := matches[0]
		assert.Equal(t, scope.Kind, c.Scope)
		assert.Equal(t, scope.Target, c.Target)
		filter.PinnedOnly = true
		assert.Empty(t, f.list(filter, nil, 10).Items)
		require.NoError(t, f.Update(t.Context(), c.ID, &Change{Pinned: new(true), Title: new("it's ? here")}))
		filter.Search = "'s ?"
		require.Len(t, f.list(filter, nil, 10).Items, 1)
		require.NoError(t, f.Update(t.Context(), c.ID, &Change{Archived: new(true)}))
		filter.PinnedOnly = false
		assert.Empty(t, f.list(filter, nil, 10).Items)
		filter.Archived = true
		found := f.list(filter, nil, 10).Items
		require.Len(t, found, 1)
		assert.True(t, found[0].Pinned)
		assert.Equal(t, c.ID, found[0].ID)
		require.NoError(t, f.Update(t.Context(), c.ID, &Change{Archived: new(false), Pinned: new(false)}))
		assert.Empty(t, f.list(filter, nil, 10).Items)
		assert.False(t, f.get(c.ID).Pinned)
	}
}

func TestPaginationDuringWrites(t *testing.T) {
	t.Parallel()
	f := setup(t)
	filter := Filter{Scope: Scope{Kind: Global}, Search: "find"}
	a := f.create(filter.Scope, "old")
	f.send(a.ID, "1", "find")
	b := f.create(filter.Scope, "other")
	c := f.create(filter.Scope, "find")
	page := f.list(filter, nil, 1)
	require.Len(t, page.Items, 1)
	require.NotNil(t, page.Next)
	assert.Equal(t, c.ID, page.Items[0].ID)
	f.create(filter.Scope, "find")
	f.send(b.ID, "1", "find")
	f.send(a.ID, "2", "another")
	require.NoError(t, f.Close())
	f.open()
	next := f.list(filter, page.Next, 1)
	require.Len(t, next.Items, 1)
	assert.Equal(t, a.ID, next.Items[0].ID)
	assert.Nil(t, next.Next)
	assert.Len(t, f.list(filter, nil, 10).Items, 4)
	_, err := f.List(t.Context(), Filter{Scope: filter.Scope}, page.Next, 1)
	require.ErrorIs(t, err, ErrInvalid)
	f.send(a.ID, "3", "last")
	rows, err := f.History(t.Context(), a.ID, 0, 2)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "another", rows[0].Body)
	assert.Equal(t, "last", rows[1].Body)
	f.send(a.ID, "4", "new")
	older, err := f.History(t.Context(), a.ID, rows[0].ID, 2)
	require.NoError(t, err)
	require.Len(t, older, 1)
	assert.Equal(t, "1", older[0].RequestID)
	assert.Equal(t, a.ID, older[0].ConversationID)
}

func TestInvalidRequests(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	for _, scope := range []Scope{{}, {Ticket, ""}, {Repository, "../bad"}, {Global, "a"}} {
		_, err := f.Create(ctx, &New{Scope: scope, Title: "chat", Settings: Settings{Harness: "fake"}})
		require.ErrorIs(t, err, ErrInvalid)
		_, err = f.List(ctx, Filter{Scope: scope}, nil, 10)
		require.ErrorIs(t, err, ErrInvalid)
	}
	for _, opts := range []Settings{{}, {Harness: "fake", Mode: "other"}, {Harness: "fake", Directory: "a\x00"}, {Harness: "fake", Options: map[string]string{"bad": "\xff"}}} {
		_, err := f.Create(ctx, &New{Scope: Scope{Kind: Global}, Title: "chat", Settings: opts})
		require.ErrorIs(t, err, ErrInvalid)
		require.ErrorIs(t, f.Update(ctx, 1, &Change{Settings: &opts}), ErrInvalid)
	}
	require.ErrorIs(t, f.Update(ctx, 1, &Change{Title: new(" ")}), ErrInvalid)
	require.ErrorIs(t, f.Update(ctx, 1, &Change{Pinned: new(true)}), ErrMissing)
	_, err := f.Get(ctx, 1)
	require.ErrorIs(t, err, ErrMissing)
	for _, m := range []Send{{Role: "other", Body: "x", RequestID: "a"}, {Role: "user", Body: "x"}, {Role: "user", RequestID: "a"}, {Role: "user", RequestID: "a", Artifacts: []ArtifactRef{{RevisionID: "bad"}}}} {
		_, _, err = f.Append(ctx, 1, &m)
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, _, err = f.Append(ctx, 1, &Send{Role: "user", Body: "x", RequestID: "a"})
	require.ErrorIs(t, err, ErrMissing)
	_, err = f.History(ctx, 1, 0, MaxPage+1)
	require.ErrorIs(t, err, ErrInvalid)
	require.NoError(t, f.Close())
	_, err = f.Get(ctx, 1)
	require.Error(t, err)
	_, err = f.Create(ctx, &New{Scope: Scope{Kind: Global}, Title: "chat", Settings: Settings{Harness: "fake"}})
	require.Error(t, err)
	_, err = f.List(ctx, Filter{Scope: Scope{Kind: Global}}, nil, 1)
	require.Error(t, err)
	_, err = Open(ctx, f.p, nil, f.log)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = Open(ctx, f.p, f.clk, nil)
	require.Error(t, err)
}

func TestTheMostRecentlyActiveFirst(t *testing.T) {
	t.Parallel()
	f := setup(t)
	global, ticket := Scope{Kind: Global}, Scope{Kind: Ticket, Target: "7"}
	a, b, c, d := f.create(global, "a"), f.create(ticket, "b"), f.create(global, "c"), f.create(global, "d")
	require.NoError(t, f.db.Write(t.Context(), func(ctx context.Context, tx *sqlitex.Tx) error {
		for id, at := range map[int64]int64{a.ID: 30, b.ID: 40, c.ID: 30, d.ID: 10} {
			if _, err := tx.NewRaw("UPDATE conversations SET activity=? WHERE id=?", at, id).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	}))
	filter := Filter{AllScopes: true, Recent: true}
	var got []int64
	var after *Cursor
	for range 4 {
		page := f.list(filter, after, 1)
		require.Len(t, page.Items, 1)
		got = append(got, page.Items[0].ID)
		after = page.Next
	}
	assert.Nil(t, after)
	assert.Equal(t, []int64{b.ID, c.ID, a.ID, d.ID}, got, "the newest first of two as active")
	_, err := f.List(t.Context(), Filter{AllScopes: true}, f.list(filter, nil, 1).Next, 1)
	require.ErrorIs(t, err, ErrInvalid, "a cursor of the other order")
}
