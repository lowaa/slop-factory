// Package logx is slop-bot's logging vocabulary: the level the daemon logs
// at, and the field names every package logs under, so a search for one
// agent's or one request's lines finds all of them.
package logx

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// LevelEnv overrides the configured log_level for one run.
const LevelEnv = "SLOP_BOT_LOG"

// The field names. A package logging a new kind of field adds it here;
// TestLogFieldsAreRegistered holds every slog call in the module to this
// list, so one thing isn't logged as "err" in one place and "error" in
// another.
const (
	Agent     = "agent"
	Ticket    = "ticket"
	Err       = "err"
	Harness   = "harness"
	RequestID = "request_id"
	Route     = "route"
	Status    = "status"
	Code      = "code"
	Command   = "command"
	Path      = "path"
)

// Fields is every registered field name: the ones above, and those only
// one package logs.
var Fields = []string{
	Agent, Ticket, Err, Harness, RequestID, Route, Status, Code, Command, Path,
	"args", "ask", "backlog", "branch", "branches", "check", "component", "count", "cursor", "detail", "dir",
	"event", "head", "key", "kind", "message", "messages", "method", "model", "now", "parked",
	"peer_uid", "reasons", "ref", "refused_so_far", "remote", "removed", "repo", "retry_in",
	"screen", "session", "socket", "stash", "target", "to", "type", "unsent", "url", "version",
	"was", "why", "outcome", "duration", "primary", "before", "after", "thread", "turn", "thinking", "resume",
	"signal", "overrides", "applied", "pending", "landed", "epic", "lead", "addr", "ui", "action", "limit", "delivery",
	"project", "issue", "parent", "pr", "request", "child", "assignee", "forgotten", "pool",
	"kept_id", "updated",
}

// ParseLevel reads a log level: debug, info, warn or error, any case.
func ParseLevel(s string) (slog.Level, error) {
	var l slog.Level
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		l = slog.LevelDebug
	case "info", "":
		l = slog.LevelInfo
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		return 0, fmt.Errorf("%q isn't debug, info, warn or error", s)
	}
	return l, nil
}

// Level is the daemon's level: LevelEnv when it is set, else configured.
func Level(configured string, lookup func(string) (string, bool)) (slog.Level, error) {
	if v, ok := lookup(LevelEnv); ok && v != "" {
		l, err := ParseLevel(v)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", LevelEnv, err)
		}
		return l, nil
	}
	return ParseLevel(configured)
}

// New is the daemon's logger: text lines to w, at level.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}
