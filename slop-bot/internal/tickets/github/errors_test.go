package github

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestOriginDetection(t *testing.T) {
	dir := t.TempDir()
	testexec.WriteScript(t, filepath.Join(dir, "git"), `#!/bin/sh
case "$PWD" in
 */missing) exit 2 ;;
 */other) echo git@forge.example:team/other.git ;;
 *) echo git@github.com:Org/Source.git ;;
esac
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	opts, f := fixture(t)
	opts.Config.Repos = []config.Repo{{Name: "app", Path: dir}}
	s := start(t, opts, f)
	assert.Equal(t, "org/source", s.repos["app"].project)
	for _, name := range []string{"missing", "other"} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.Mkdir(path, 0o700))
		opts.Config.Repos[0].Path = path
		_, err := Open(t.Context(), opts)
		require.Error(t, err)
	}
	opts.Config.Repos[0].Forge = "github"
	_, err := Open(t.Context(), opts)
	require.ErrorContains(t, err, "unsupported host")
	opts.Config.Repos = nil
	_, err = Open(t.Context(), opts)
	require.ErrorContains(t, err, "at least one")
}

func TestOpenFailures(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	ctx := t.Context()
	f.reply("GET user", errors.New("login required"))
	_, err := Open(ctx, opts)
	require.ErrorContains(t, err, "login required")
	opts.Store.Path = t.TempDir()
	f.reply("GET user", account{"alice"})
	_, err = Open(ctx, opts)
	require.Error(t, err)
	opts.Config.Repos[0].Name = strings.Repeat("a", 60)
	_, err = Open(ctx, opts)
	require.ErrorContains(t, err, "shorter")
}

func TestRefusedAndPartialFilings(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	ctx := t.Context()
	u := ident.UserPrincipal()
	agent := ident.AgentPrincipal("a", "alpha:42")
	a := example("one/app", 111)
	a.Assignees = nil
	nt := &tickets.NewTicket{Title: "linked", Repos: []string{"alpha"}, Assignee: "alice"}
	_, err := s.Create(ctx, agent, &tickets.NewTicket{Title: "forbidden", AutoMerge: true})
	require.ErrorIs(t, err, tickets.ErrAutoMergeUserOnly)
	f.reply("GET "+left+"/42", errors.New("unavailable"))
	_, err = s.Create(ctx, agent, nt)
	require.ErrorContains(t, err, "unavailable")
	f.reply("GET "+left+"/42", a)
	_, err = s.Create(ctx, agent, nt)
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	f.reply("POST "+left, errors.New("denied"))
	_, err = s.Create(ctx, u, nt)
	require.ErrorContains(t, err, "denied")
	f.reply("POST "+left, example("two/app", 222))
	_, err = s.Create(ctx, u, nt)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	f.reply("POST "+left, a)
	_, err = s.Create(ctx, u, nt)
	require.ErrorContains(t, err, "created alpha:42")
	require.ErrorIs(t, err, ErrPartialWrite)
	nt.BlockedOn = []ident.TicketID{"beta:42"}
	f.reply("GET "+right+"/42", errors.New("missing (HTTP 404)"))
	_, err = s.Create(ctx, u, nt)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	f.reply("GET "+right+"/42", example("two/app", 222))
	f.reply("POST "+left, a)
	f.reply("POST "+left+"/42"+blockedBy, errors.New("cannot block"))
	_, err = s.Create(ctx, u, nt)
	require.ErrorContains(t, err, "cannot block")
	f.reply("GET "+right+"/42", example("two/app", 222))
	f.reply("POST "+left, a)
	f.reply("POST "+left+"/42"+blockedBy, errors.New("missing (HTTP 404)"))
	_, err = s.Create(ctx, u, nt)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	require.ErrorIs(t, err, ErrPartialWrite)
	assert.NotContains(t, strings.Join(f.writes[3:], " "), "assignees")
}

func TestWriteFailuresLeaveCachedTicketIntact(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	const get = "GET " + left + "/42"
	u := ident.UserPrincipal()
	agent := ident.AgentPrincipal("a", "alpha:42")
	_, err := s.Assign(ctx, agent, "alpha:42", "bob")
	require.ErrorIs(t, err, tickets.ErrUserOnly)
	_, err = s.Comment(ctx, u, "alpha:42", "")
	require.ErrorIs(t, err, tickets.ErrInvalid)
	f.reply(get, a)
	f.reply("POST "+left+"/42/comments", errors.New("write refused"))
	_, err = s.Update(ctx, u, "alpha:42", &tickets.TicketChange{Comment: new("question"), Status: new(tickets.StatusDiscussion)})
	require.ErrorContains(t, err, "write refused")
	tk, err := s.Snapshot(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusPreparing, tk.Status)
	_, err = s.Snapshot(ctx, "42")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	f.reply(get, a)
	f.reply("POST "+left+"/42/comments", comment{ID: 1, Body: "question"})
	_, err = s.Update(ctx, u, "alpha:42", &tickets.TicketChange{Comment: new("question"), Status: new(tickets.StatusDiscussion)})
	require.NoError(t, err)
	f.reply(get, a)
	_, err = s.Update(ctx, u, "alpha:42", &tickets.TicketChange{IfVersion: &tk.Version, Title: new("stale")})
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	f.reply(get, a)
	_, err = s.AssignVersion(ctx, u, "alpha:42", "bob", tk.Version)
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	for _, res := range []any{errors.New("refused"), example("two/app", 222), example("one/app", 333)} {
		f.reply(get, a)
		f.reply("PATCH "+left+"/42", res)
		_, err = s.Update(ctx, u, "alpha:42", &tickets.TicketChange{Body: new("private")})
		require.Error(t, err)
	}
	tk, err = s.Snapshot(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Empty(t, tk.Body)
	a.Comments = 1
	f.reply(get, a)
	f.reply(get+"/comments?per_page=100&page=1", errors.New("offline"))
	_, err = s.List(ctx, &tickets.Query{WithComments: true})
	require.ErrorContains(t, err, "offline")
	f.responses[get] = []*execx.Result{{Stdout: "oops"}}
	_, err = s.Get(ctx, tk.ID)
	require.ErrorContains(t, err, "decoding")
}

func TestDependencyFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	u := ident.UserPrincipal()
	_, err := s.AddBlocker(ctx, u, "alpha:42", "alpha:42")
	require.ErrorIs(t, err, tickets.ErrCycle)
	f.reply(get, a)
	f.reply(get+deps, []issue{example("unknown/repo", 22)})
	_, err = s.Claim(ctx, u, "alpha:42", &tickets.Machine{ID: "m"})
	require.ErrorIs(t, err, tickets.ErrBlocked)
	f.reply(get, a)
	f.reply(get+deps, errors.New("not available"))
	_, err = s.Blockers(ctx, "alpha:42")
	require.ErrorContains(t, err, "not available")
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	edges, err := s.Blockers(ctx, "alpha:42")
	require.NoError(t, err)
	require.Len(t, edges.BlockedBy, 1)
	f.reply("GET "+right+"/42", b)
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	change, err := s.AddBlocker(ctx, u, "alpha:42", "beta:42")
	require.NoError(t, err)
	assert.False(t, change.Changed)
	assert.Empty(t, f.writes)
}

// What GitHub can't give, or gives malformed, stops an edit before it writes.
func TestNothingIsWrittenOnAnIssueThatCantBeRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	const get, other = "GET " + left + "/42", "GET " + right + "/42"
	u := ident.UserPrincipal()
	untitled, elsewhere := example("one/app", 111), example("one/app", 111)
	untitled.Title, elsewhere.Repository = "", "https://forge.example/repos/one/app"
	for _, tc := range []struct {
		answer any
		says   string
	}{{errors.New("offline"), "offline"}, {untitled, "invalid issue"}, {elsewhere, "expected an issue"}} {
		f.reply(get, tc.answer)
		_, err := s.Assign(ctx, u, "alpha:42", "bob")
		require.ErrorContains(t, err, tc.says)
		f.reply(get, tc.answer)
		_, err = s.Comment(ctx, u, "alpha:42", "hello")
		require.ErrorContains(t, err, tc.says)
		f.reply(get, tc.answer)
		_, err = s.Blockers(ctx, "alpha:42")
		require.ErrorContains(t, err, tc.says)
		f.reply(other, example("two/app", 222))
		f.reply(get, tc.answer)
		_, err = s.AddBlocker(ctx, u, "alpha:42", "beta:42")
		require.ErrorContains(t, err, tc.says)
	}
	f.reply(other, errors.New("offline"))
	_, err := s.AddBlocker(ctx, u, "alpha:42", "beta:42")
	require.ErrorContains(t, err, "offline")
	assert.Empty(t, f.writes)
}
