package state_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// Every store write, a single statement included, queues in sqlitex behind
// a write transaction in progress. Left to SQLite's lock, it would poll
// for busy_timeout and then fail with SQLITE_BUSY however soon the
// transaction ends: the daemon's sweeps and tells failed so under load.
func TestEveryWriteQueuesBehindAWriteTransaction(t *testing.T) {
	t.Parallel()
	writes := map[string]func(ctx context.Context, f *fixture) error{
		"Events.Append": func(ctx context.Context, f *fixture) error {
			_, err := f.Events.Append(ctx, &state.NewEvent{Type: "x"})
			return err
		},
		"Agents.SetProgressNote": func(ctx context.Context, f *fixture) error {
			return f.Agents.SetProgressNote(ctx, "a1", "note")
		},
		"Agents.SetState": func(ctx context.Context, f *fixture) error {
			_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateStarting, Run: &state.Run{Nudges: 1}})
			return err
		},
		"Agents.RenewLease": func(ctx context.Context, f *fixture) error {
			err := f.Agents.RenewLease(ctx, "a1", &state.Lease{Holder: "h", ExpiresAt: t0})
			if err != nil && !isConflict(err) {
				return err
			}
			return nil
		},
		"Messages.Enqueue": func(ctx context.Context, f *fixture) error {
			_, err := f.Messages.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "hi"})
			return err
		},
		"Messages.MarkRead": func(ctx context.Context, f *fixture) error {
			_, err := f.Messages.MarkRead(ctx, "a1", []int64{1})
			return err
		},
		"Cursors.Set": func(ctx context.Context, f *fixture) error {
			return f.Cursors.Set(ctx, "local", "1")
		},
		"Settings.SetAutonomy": func(ctx context.Context, f *fixture) error {
			return f.Settings.SetAutonomy(ctx, true)
		},
		"MergeGrants.Grant": func(ctx context.Context, f *fixture) error {
			return f.MergeGrants.Grant(ctx, "1", state.UserParty)
		},
		"Reviews.Put": func(ctx context.Context, f *fixture) error {
			return f.Reviews.Put(ctx, &state.Review{Ticket: "1", Repo: "r", URL: "u", Number: 1, State: "open"})
		},
		"Queue.Remove": func(ctx context.Context, f *fixture) error {
			_, err := f.Queue.Remove(ctx, "1")
			return err
		},
		"Transcripts.Add": func(ctx context.Context, f *fixture) error {
			return f.Transcripts.Add(ctx, &state.NewTranscript{Path: "/t", Agent: "a1", RetainUntil: t0})
		},
		"Pruner.Prune": func(ctx context.Context, f *fixture) error {
			_, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: t0})
			return err
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			queued := make(chan struct{}, 1)
			f := newFixture(t, func(o *sqlitex.Options) {
				o.OnWriteQueued = func() {
					select {
					case queued <- struct{}{}:
					default:
					}
				}
			})
			f.createAgent(t, "a1", "1")
			// A safety net, never a synchronisation: past busy_timeout.
			ctx := testwait.Context(t, "the queued write")

			release, holding := make(chan struct{}), make(chan struct{})
			held := make(chan error, 1)
			go func() {
				held <- f.db.Write(ctx, func(context.Context, *sqlitex.Tx) error {
					close(holding)
					<-release
					return nil
				})
			}()
			<-holding
			done := make(chan error, 1)
			go func() { done <- write(ctx, f) }()
			select {
			case <-queued:
			case err := <-done:
				close(release)
				require.FailNow(t, "the write didn't queue", "it returned %v", err)
			case <-ctx.Done():
				require.FailNow(t, "the write never queued")
			}
			close(release)
			require.NoError(t, <-held)
			require.NoError(t, <-done)
		})
	}
}
