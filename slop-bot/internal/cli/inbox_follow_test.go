package cli

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
)

type noTokens struct{}

func (noTokens) AgentForTokenHash(context.Context, string) (ident.Principal, error) {
	return ident.Principal{}, control.ErrUnknownToken
}

// `inbox --follow` reads the inbox once on connecting and again for each
// event that says a message arrived, and for no other event.
func TestInboxFollowRereadsOnlyForEventsAboutMessages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sock := filepath.Join(h.runtime, "slop-bot", "slop-bot.sock")
	require.NoError(t, os.MkdirAll(filepath.Dir(sock), 0o700))
	l, err := control.Listen(sock, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	var reads atomic.Int32
	s := control.NewServer(&control.ServerOptions{Logger: slog.New(slog.DiscardHandler)})
	control.Handle(s, api.InboxRoute, func(*control.Request, *api.None) (*[]api.Message, error) {
		reads.Add(1)
		return &[]api.Message{}, nil
	})
	control.HandleStream(s, api.EventsRoute, func(_ *control.Request, _ *api.None, out *control.Stream[api.Event]) error {
		// One event of each kind that matters, among ones that don't; the
		// daemon then ends the stream, which ends the follow.
		for _, typ := range []api.EventType{api.EventSpawned, api.EventQueued, "ticket.updated", api.EventUserTold, api.EventAsked} {
			if err := out.Send(&api.Event{Type: typ}); err != nil {
				return err
			}
		}
		return nil
	})
	s.Start(l, noTokens{})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(h.out)
	cmd.SetErr(h.err)
	a := &app{deps: h.deps}
	require.NoError(t, a.followInbox(cmd, false))
	assert.EqualValues(t, 4, reads.Load(), "the first read, then one per message event, none for the others")
}
