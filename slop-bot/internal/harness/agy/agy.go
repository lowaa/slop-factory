// Package agy is the agy/tui harness: Google's Antigravity CLI, its own TUI
// run in tmux under the tuidriver kit.
//
// It runs on the user's own agy login and settings (~/.gemini), adding only
// session-only flags and a sidecar folder beside the worktree for the
// session's hooks and briefing (see sidecar). On a consumer Google sign-in,
// driving agy from another program is against Google's terms; that is the
// user's call, for doctor to raise (see the design doc's terms caveat). With
// the API key opted in (api_key_opt_in, GEMINI_API_KEY), the session runs on
// the key instead, through a session-only modelProvider (see HasAPIKey).
package agy

import (
	"context"
	"log/slog"
	"os"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Name is the harness, as the config and tickets spell it.
const Name = "agy"

// SessionPrefix starts the names of agy's sessions on the host: an
// agent's is SessionPrefix and its id (tuidriver.SessionName).
const SessionPrefix = "agy-"

// Harness runs agy. Its Base's Logger and Clock are the TUI kit's: a
// harness under the kit logs and times through its Sessions.
type Harness struct {
	tuidriver.Sessions
	adapter.Base
}

// Name implements harness.AIHarness.
func (h *Harness) Name() string { return Name }

// Driver implements harness.AIHarness.
func (h *Harness) Driver() string { return tuidriver.Driver }

// Capabilities implements harness.AIHarness: PreInvocation injects before
// every model call. agy picks its own conversation ids.
func (h *Harness) Capabilities() harness.Capabilities {
	return harness.Capabilities{MidTurnSteer: true, TurnScopedSteer: true, OutlivesDaemon: true, Joinable: true}
}

// Features implements harness.AIHarness: its sessions outlive the daemon,
// and its sidecar folder the agent.
func (h *Harness) Features() *harness.Features {
	return &harness.Features{Adopt: h.adoptAgent, Forget: h.forgetWorkspace, Transcripts: h.Transcripts}
}

// Start implements harness.AIHarness.
func (h *Harness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	return h.Sessions.Start(ctx, h.Profile(), SessionPrefix, ws, resume)
}

// adoptAgent is Features' Adopt.
func (h *Harness) adoptAgent(ctx context.Context, agent ident.AgentID, known string) (harness.Conversation, error) {
	return h.Adopt(ctx, h.Profile(), SessionPrefix, agent, known)
}

// forgetWorkspace is Features' Forget: it removes what Start wrote for ws,
// its sidecar folder, once the agent is done with the workspace.
func (h *Harness) forgetWorkspace(ws *harness.Workspace) error {
	return os.RemoveAll(sidecar(ws))
}

func (h *Harness) logger() *slog.Logger {
	if h.Sessions.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return h.Sessions.Logger
}
