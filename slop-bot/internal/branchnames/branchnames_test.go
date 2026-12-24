package branchnames_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/branchnames"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type erroringStores struct{ err error }

func (e erroringStores) StoreOf(context.Context, ident.TicketID) (ident.StoreID, error) {
	return "", e.err
}

// failingStore fails the reads and the choice it is given errors for, and
// otherwise answers as a store with nothing recorded, noting what was chosen.
type failingStore struct {
	namesErr, ofErr, cutErr, chooseErr error
	names                              *state.BranchNames
	chosen                             []ident.StoreID
}

func (f *failingStore) Record(context.Context, ident.TicketID, string, string, state.How) error {
	return nil
}

func (f *failingStore) Of(context.Context, ident.TicketID) ([]state.TicketBranch, error) {
	return nil, f.ofErr
}

func (f *failingStore) CutIn(context.Context, string) ([]state.TicketBranch, error) {
	return nil, f.cutErr
}

func (f *failingStore) Names(context.Context, ident.TicketID) (*state.BranchNames, bool, error) {
	return f.names, f.names != nil, f.namesErr
}

func (f *failingStore) ChooseNames(_ context.Context, _ ident.TicketID, s ident.StoreID) (*state.BranchNames, error) {
	f.chosen = append(f.chosen, s)
	if f.chooseErr != nil {
		return nil, f.chooseErr
	}
	return &state.BranchNames{Store: s}, nil
}

func service(st branchnames.Store, stores ticketStores, log *bytes.Buffer) *branchnames.Service {
	o := &branchnames.Options{Store: st, Logger: slog.New(slog.NewTextHandler(log, nil))}
	if stores != nil {
		o.Stores = stores
	}
	return branchnames.New(o)
}

type ticketStores interface {
	StoreOf(context.Context, ident.TicketID) (ident.StoreID, error)
}

func TestPrefixRefusesAStoreIDItCouldNotNameBranchesWith(t *testing.T) {
	t.Parallel()
	boom := errors.New("ticket server down")
	for name, tc := range map[string]struct {
		st     *failingStore
		stores ticketStores
		want   string
	}{
		"names unreadable": {&failingStore{namesErr: boom}, fixedStore("sab12cd34ef"), "ticket server down"},
		"store unknown":    {&failingStore{}, erroringStores{boom}, "which store ticket 3 is in: ticket server down"},
		"invalid store id": {&failingStore{}, fixedStore("t123456"), "t123456"},
		"choosing failed":  {&failingStore{chooseErr: boom}, fixedStore("sab12cd34ef"), "ticket server down"},
		"choosing legacy":  {&failingStore{chooseErr: boom}, nil, "ticket server down"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := service(tc.st, tc.stores, &bytes.Buffer{}).Prefix(t.Context(), "3")
			require.ErrorContains(t, err, tc.want)
			if tc.st.chooseErr == nil {
				assert.Empty(t, tc.st.chosen, "nothing is recorded for a ticket whose store couldn't be told")
			}
		})
	}
}

func TestPrefixWithNoTicketSystemStoresNamesAsBeforeStoreIDsAndSaysSo(t *testing.T) {
	t.Parallel()
	st, err := state.Open(t.Context(), &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	var log bytes.Buffer
	s := service(st.TicketBranches, nil, &log)

	got, err := s.Prefix(t.Context(), "3")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t3/", got)
	assert.Contains(t, log.String(), "upgrade the ticket server")
	names, ok, err := st.TicketBranches.Names(t.Context(), "3")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, names.Store, "the legacy names are kept for the ticket")
	assert.False(t, names.Upgraded)

	log.Reset()
	_, err = s.Prefix(t.Context(), "3")
	require.NoError(t, err)
	assert.Empty(t, log.String(), "chosen names aren't chosen, or warned of, again")
}

func TestBranchesReportsAStoreItCouldNotRead(t *testing.T) {
	t.Parallel()
	boom := errors.New("state unreadable")
	_, err := service(&failingStore{namesErr: boom}, nil, &bytes.Buffer{}).Branches(t.Context(), "3", "app")
	require.ErrorIs(t, err, boom)
	_, err = service(&failingStore{ofErr: boom}, nil, &bytes.Buffer{}).Branches(t.Context(), "3", "app")
	require.ErrorIs(t, err, boom)
	_, err = service(&failingStore{cutErr: boom}, nil, &bytes.Buffer{}).Branches(t.Context(), "3", "app")
	require.ErrorIs(t, err, boom)
}

// A ticket's branches in a repo are what it was recorded on there, of which
// those cut for it are its own; those cut for other tickets there are
// theirs, whichever this ticket's worktrees were on.
func TestBranchesTellsTheTicketsOwnFromOnesItWasOn(t *testing.T) {
	t.Parallel()
	st, err := state.Open(t.Context(), &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	for _, r := range []struct {
		ticket       ident.TicketID
		repo, branch string
		how          state.How
	}{
		{"5", "app", "slop-bot/t5/work", state.HowCut},
		{"5", "app", "feature", state.HowWorktree},
		{"5", "lib", "slop-bot/t5/lib", state.HowCut},
		{"3", "app", "feature", state.HowCut},
		{"3", "lib", "other", state.HowCut},
	} {
		require.NoError(t, st.TicketBranches.Record(ctx, r.ticket, r.repo, r.branch, r.how))
	}

	got, err := service(st.TicketBranches, nil, &bytes.Buffer{}).Branches(ctx, "5", "app")
	require.NoError(t, err)
	assert.Equal(t, []string{"feature", "slop-bot/t5/work"}, got.Recorded)
	assert.Equal(t, []string{"slop-bot/t5/work"}, got.Cut)
	assert.Equal(t, []string{"feature"}, got.Foreign)
}

// A branch a worktree is attached to is recorded as seen; a later cut of
// the same name doesn't make it cut for the ticket.
func TestAnAttachedBranchIsRecordedAsSeen(t *testing.T) {
	t.Parallel()
	st, err := state.Open(t.Context(), &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	s := service(st.TicketBranches, nil, &bytes.Buffer{})
	require.NoError(t, s.RecordSeen(t.Context(), "5", "app", "slop-bot/t3/work"))
	require.NoError(t, s.Record(t.Context(), "5", "app", "slop-bot/t3/work"))

	got, err := s.Branches(t.Context(), "5", "app")
	require.NoError(t, err)
	assert.Equal(t, []string{"slop-bot/t3/work"}, got.Recorded)
	assert.Empty(t, got.Cut)
}
