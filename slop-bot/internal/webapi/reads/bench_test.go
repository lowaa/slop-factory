package reads

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type claude struct {
	harness.AIHarness
	dir string
}

func (c claude) Harness(string) (harness.AIHarness, bool) { return c, true }

func (c claude) Features() *harness.Features {
	return &harness.Features{Transcripts: func() transcript.Reader {
		return &claudecode.TranscriptReader{Environ: func() []string { return []string{"CLAUDE_CONFIG_DIR=" + c.dir} }}
	}}
}

func openState(tb testing.TB) *state.State {
	tb.Helper()
	st, err := state.Open(tb.Context(), &state.Options{Path: filepath.Join(tb.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = st.Close() })
	return st
}

// session writes a Claude Code session of n tool-using turns, each about
// 5 KB: what a long worker conversation averages.
func session(tb testing.TB, dir string, n int) {
	tb.Helper()
	output := strings.Repeat("ok  \texample.invalid/pkg\t0.1s\n", 150)
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"type":"assistant","timestamp":"2026-12-01T00:00:00Z","message":{"id":"m%d","content":[{"type":"tool_use","id":"c%d","name":"Bash","input":{"command":"go test ./..."}}],"usage":{"input_tokens":1,"output_tokens":1}}}`+"\n", i, i)
		fmt.Fprintf(&b, `{"type":"user","timestamp":"2026-12-01T00:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"c%d","content":%q}]}}`+"\n", i, output)
	}
	require.NoError(tb, os.MkdirAll(filepath.Join(dir, "projects", "p"), 0o700))
	require.NoError(tb, os.WriteFile(filepath.Join(dir, "projects", "p", "conversation.jsonl"), []byte(b.String()), 0o600))
}

// A long session's newest page as the daemon first reads it, then the
// pages before it.
func BenchmarkTranscript(b *testing.B) {
	for _, turns := range []int{200, 1600, 10000} {
		b.Run(fmt.Sprintf("%dMB", turns*5/1000), func(b *testing.B) {
			dir := b.TempDir()
			session(b, dir, turns)
			st := openState(b)
			id := ident.AgentID("t1-a")
			_, err := st.Agents.Create(b.Context(), &state.NewAgent{ID: id, Ticket: "1", Harness: "claude-code", Driver: "stream-json", Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("token")})
			require.NoError(b, err)
			require.NoError(b, st.Agents.SetConversation(b.Context(), id, "conversation", dir))
			s := &Service{Agents: st.Agents}
			page := func(b *testing.B, before *pb.TranscriptCursor) *pb.GetTranscriptResponse {
				r, err := s.GetTranscript(b.Context(), connect.NewRequest(&pb.GetTranscriptRequest{Agent: string(id), Before: before}))
				require.NoError(b, err)
				return r.Msg
			}
			b.Run("opening", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					s.Transcripts = store.NewLibrary(claude{dir: dir}, nil)
					page(b, nil)
				}
			})
			b.Run("backscroll", func(b *testing.B) {
				s.Transcripts = store.NewLibrary(claude{dir: dir}, nil)
				before := page(b, nil).Older
				b.ReportAllocs()
				for b.Loop() {
					before = page(b, before).Older
				}
			})
		})
	}
}

// A refresh over an archive of finished work, with twenty tickets open.
func BenchmarkDashboard(b *testing.B) {
	for _, archived := range []int{200, 2000, 20000} {
		b.Run(fmt.Sprintf("%d", archived), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "tickets.db")
			sys, err := local.Open(b.Context(), &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
			require.NoError(b, err)
			b.Cleanup(func() { _ = sys.Close() })
			db, err := sqlitex.Open(b.Context(), &sqlitex.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Migrations: local.Migrations()})
			require.NoError(b, err)
			require.NoError(b, sqlitextest.Exec(b, db, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<%d)
				INSERT INTO tickets(title,body,status,created_at,updated_at) SELECT 'ticket '||i, hex(zeroblob(1500)),
				CASE WHEN i%%%d=0 THEN 'open' WHEN i%%10=0 THEN 'cancelled' ELSE 'done' END, i, i FROM n`, archived, archived/20)))
			require.NoError(b, db.Close())
			st := openState(b)
			s := &Service{
				Agents: st.Agents, Events: st.Events, Messages: st.Messages, Grants: st.MergeGrants, Tickets: sys, Completions: sys,
				Status:    func(context.Context) (*api.Status, error) { return &api.Status{}, nil },
				Debt:      func(context.Context) ([]api.Debt, error) { return nil, nil },
				Summaries: func(_ context.Context, ts []*tickets.Ticket) []api.Ticket { return make([]api.Ticket, len(ts)) },
				Current:   func() *config.Config { return &config.Config{} }, Now: time.Now,
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_, err := s.GetDashboard(b.Context(), connect.NewRequest(&pb.GetDashboardRequest{}))
				require.NoError(b, err)
			}
		})
	}
}
