package mergeguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// fakeTickets returns the ticket it holds, or its error.
type fakeTickets struct {
	t   *tickets.Ticket
	err error
}

func (f *fakeTickets) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.t == nil || f.t.ID != id {
		return nil, tickets.ErrNotFound
	}
	return f.t, nil
}

// fakeGrants answers what it's given.
type fakeGrants struct {
	grant *state.MergeGrant
	err   error
}

func (f *fakeGrants) Lookup(context.Context, ident.TicketID) (*state.MergeGrant, error) {
	return f.grant, f.err
}

// fakeLinks answers what it's given.
type fakeLinks struct {
	links []state.Review
	err   error
}

func (f *fakeLinks) ForTicket(context.Context, ident.TicketID) ([]state.Review, error) {
	return f.links, f.err
}

var agent = ident.AgentPrincipal("a1", "7")

const (
	ownPR      = "https://github.com/o/app/pull/3"
	unprovenPR = "https://github.com/o/lib/pull/4"
	ownBranch  = "slop-bot/s1a2b3c4d5e/t7/work"
)

// ticketLinks are ticket 7's: its own PR, and one linked before there was
// evidence, which may be another slop-bot's.
func ticketLinks() *fakeLinks {
	return &fakeLinks{links: []state.Review{
		{Ticket: "7", Repo: "app", URL: ownPR, Number: 3, Branch: ownBranch, Verified: true},
		{Ticket: "7", Repo: "lib", URL: unprovenPR, Number: 4, Branch: "slop-bot/t7/work"},
	}}
}

// inClone is /wt, a clone of o/app on the ticket's branch.
func inClone() *fakeGit {
	g := onBranch(ownBranch, "")
	g.answers["/wt: remote get-url origin"] = "git@github.com:o/app.git"
	return g
}

func newGuard(t *tickets.Ticket, g *fakeGrants, terr error) *mergeguard.Guard {
	return newGuardWith(t, g, terr, ticketLinks())
}

func newGuardWith(t *tickets.Ticket, g *fakeGrants, terr error, links mergeguard.Links) *mergeguard.Guard {
	return mergeguard.New(&mergeguard.Options{
		Classifier: mergeguard.NewClassifier(inClone()),
		Tickets:    &fakeTickets{t: t, err: terr},
		Grants:     g,
		Links:      links,
		Logger:     slog.New(slog.DiscardHandler),
	})
}

func shell(command string) *harness.Call {
	return &harness.Call{Kind: harness.CallShell, Tool: "Bash", Command: command, Cwd: "/wt"}
}

var (
	merge = shell("gh pr merge 3")
	build = shell("go build ./...")
	// named is a go-ahead for the ticket's own PR, legacy one from before
	// go-aheads named theirs.
	named  = &fakeGrants{grant: &state.MergeGrant{Named: true, PRs: []string{ownPR}}}
	legacy = &fakeGrants{grant: &state.MergeGrant{}}
)

func TestGuardChecks(t *testing.T) {
	t.Parallel()
	open := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress}
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	done := &tickets.Ticket{ID: "7", Status: tickets.StatusDone}
	cases := []struct {
		name   string
		ticket *tickets.Ticket
		grants *fakeGrants
		terr   error
		by     ident.Principal
		call   *harness.Call
		allow  bool
		reason string
	}{
		{name: "not a merge", ticket: open, grants: &fakeGrants{}, by: agent, call: build, allow: true},
		{name: "a merge, not authorised", ticket: open, grants: &fakeGrants{}, by: agent, call: merge,
			reason: "ticket 7 has no AutoMerge, and the user hasn't authorised a merge"},
		{name: "a merge, authorised", ticket: open, grants: named, by: agent, call: merge, allow: true},
		{name: "a merge, authorised before go-aheads named their PRs", ticket: open, grants: legacy, by: agent, call: merge, allow: true},
		{name: "a merge on an AutoMerge ticket", ticket: auto, grants: &fakeGrants{}, by: agent, call: merge, allow: true},
		{name: "a merge on an ended ticket, even authorised", ticket: done, grants: named, by: agent, call: merge,
			reason: "ticket 7 is done"},
		{name: "the ticket can't be read", terr: errors.New("db gone"), grants: named, by: agent, call: merge,
			reason: "couldn't read ticket 7"},
		{name: "the ticket can't be read, not a merge", terr: errors.New("db gone"), grants: &fakeGrants{}, by: agent, call: build, allow: true},
		{name: "the grant can't be read", ticket: open, grants: &fakeGrants{grant: named.grant, err: errors.New("locked")}, by: agent, call: merge,
			reason: "couldn't read whether the user authorised it"},
		{name: "the user's own session", ticket: open, grants: &fakeGrants{}, by: ident.UserPrincipal(), call: merge, allow: true},
		{name: "a push to the default branch on a go-ahead that named no PR", ticket: open,
			grants: &fakeGrants{grant: &state.MergeGrant{Named: true}}, by: agent, call: shell("git push origin HEAD:develop"), allow: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := newGuard(tc.ticket, tc.grants, tc.terr).Check(context.Background(), tc.by, tc.call)
			assert.Equal(t, tc.allow, v.Allow)
			if tc.allow {
				return
			}
			require.NotNil(t, v.Finding)
			assert.Contains(t, v.Reason, tc.reason)
			assert.Contains(t, v.Reason, "slop-bot ready-to-merge", "a refusal says what to do instead")
			assert.Contains(t, v.Reason, "slop-bot tell a1 --merge")
		})
	}
}

// A pull request merge must be of one of the ticket's own pull requests, as
// the command names it, and on a go-ahead one it named: a PR of another
// slop-bot's ticket of the same number is never merged.
func TestGuardHoldsAPullRequestMergeToItsTicketsOwn(t *testing.T) {
	t.Parallel()
	open := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress}
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	cases := []struct {
		name    string
		ticket  *tickets.Ticket
		grants  *fakeGrants
		links   mergeguard.Links
		command string
		reason  string
	}{
		{name: "by number", ticket: auto, command: "gh pr merge 3 --squash"},
		{name: "by URL", ticket: auto, command: "gh pr merge " + ownPR},
		{name: "by URL, spelt otherwise", ticket: auto, command: "gh pr merge https://github.com/O/App/pull/3/"},
		{name: "the branch the clone is on", ticket: auto, command: "gh pr merge --merge"},
		{name: "by branch", ticket: auto, command: "gh pr merge " + ownBranch},
		{name: "in its repo, with its host", ticket: auto, command: "gh -R github.com/o/app pr merge 3"},
		{name: "by REST", ticket: auto, command: "gh api -X PUT repos/o/app/pulls/3/merge"},
		{name: "by REST, in the clone's repo", ticket: auto, command: "gh api -X PUT repos/{owner}/{repo}/pulls/3/merge"},
		{name: "by curl", ticket: auto, command: "curl -X PUT https://api.github.com/repos/o/app/pulls/3/merge"},
		{name: "on the go-ahead that named it", ticket: open, grants: named, command: "gh pr merge 3"},
		{name: "on a go-ahead that spelt it otherwise", ticket: open,
			grants: &fakeGrants{grant: &state.MergeGrant{Named: true, PRs: []string{"https://github.com/O/App/pull/3/"}}}, command: "gh pr merge 3"},

		{name: "another PR", ticket: auto, command: "gh pr merge 9", reason: "a pull request slop-bot doesn't link to ticket 7"},
		{name: "another repo's PR of the number", ticket: auto, command: "gh pr merge -R o/lib 3", reason: "a pull request slop-bot doesn't link"},
		{name: "a link that may be another slop-bot's", ticket: auto, command: "gh pr merge " + unprovenPR, reason: "a pull request slop-bot doesn't link"},
		{name: "another branch", ticket: auto, command: "gh pr merge slop-bot/t7/work", reason: "a pull request slop-bot doesn't link"},
		{name: "its branch's name in another repo", ticket: auto, command: "gh pr merge -R o/lib " + ownBranch,
			reason: "a pull request slop-bot doesn't link"},
		{name: "its branch's name on another host", ticket: auto, command: "gh pr merge -R ghe.example/o/app " + ownBranch,
			reason: "a pull request slop-bot doesn't link"},
		{name: "a computed PR", ticket: auto, command: `gh pr merge "$PR"`, reason: "the pull request it merges is computed"},
		{name: "a computed repo", ticket: auto, command: `gh pr merge -R "$R" 3`, reason: "the repository it merges in is computed"},
		{name: "after a checkout", ticket: auto, command: "git checkout other && gh pr merge", reason: "after a checkout"},
		{name: "GraphQL", ticket: auto, command: `gh api graphql -f query='mutation { mergePullRequest(input: {pullRequestId: "X"}) { clientMutationId } }'`,
			reason: "GraphQL merge"},
		{name: "a branch merge", ticket: auto, command: "gh api -X POST repos/o/app/merges -f base=main -f head=x", reason: "merges a branch"},
		{name: "a GitLab project by id", ticket: auto, command: "glab api -X PUT projects/42/merge_requests/3/merge", reason: "by its id"},
		{name: "a second merge of another PR", ticket: auto, command: "gh pr merge 3 && gh pr merge 9", reason: "a pull request slop-bot doesn't link"},
		{name: "a PR merge after a push", ticket: auto, command: "git push origin HEAD:develop; gh pr merge 9", reason: "a pull request slop-bot doesn't link"},
		{name: "a PR merge in a nested shell", ticket: auto, command: `gh pr merge 3; bash -c "gh pr merge 9"`, reason: "a pull request slop-bot doesn't link"},
		{name: "a computed REST merge", ticket: auto, command: "gh api -X PUT repos/o/app/pulls/$N/merge", reason: "gh api's endpoint is computed"},
		{name: "a computed merge after its own", ticket: auto, command: "gh pr merge 3 && gh api -X PUT repos/o/app/pulls/$N/merge",
			reason: "gh api's endpoint is computed"},
		{name: "a merge in an eval", ticket: auto, command: `eval "gh pr merge $N"`, reason: "eval runs a computed command"},
		{name: "gh's -m is a switch", ticket: auto, command: "gh pr merge -m 9", reason: "a pull request slop-bot doesn't link"},
		{name: "an attached -R", ticket: auto, command: "gh pr merge -R=o/lib 3", reason: "a pull request slop-bot doesn't link"},
		{name: "GH_REPO", ticket: auto, command: "GH_REPO=o/lib gh pr merge 3", reason: "the command sets GH_REPO"},
		{name: "the same path on another host", ticket: auto, command: "gh pr merge https://ghe.example/o/app/pull/3",
			reason: "a pull request slop-bot doesn't link"},
		{name: "the same path on another host, by REST", ticket: auto,
			command: "gh api --hostname ghe.example -X PUT repos/o/app/pulls/3/merge", reason: "a pull request slop-bot doesn't link"},
		{name: "a go-ahead for one of two", ticket: open, grants: named, command: "gh pr merge 3; gh api -X PUT repos/o/lib/pulls/4/merge",
			reason: "a pull request slop-bot doesn't link"},
		{name: "the links can't be read", ticket: auto, links: &fakeLinks{err: errors.New("locked")}, command: "gh pr merge 3",
			reason: "couldn't read ticket 7's pull requests"},
		{name: "no links to read", ticket: auto, links: mergeguard.Links(nil), command: "gh pr merge 3", reason: "can't read ticket 7's pull requests"},
		{name: "a go-ahead for another PR: the link changed", ticket: open,
			grants:  &fakeGrants{grant: &state.MergeGrant{Named: true, PRs: []string{"https://github.com/o/app/pull/2"}}},
			command: "gh pr merge 3", reason: "the user's go-ahead for ticket 7 isn't for " + ownPR + " (it was for https://github.com/o/app/pull/2)"},
		{name: "a go-ahead for another repo's PR of the number", ticket: open,
			grants:  &fakeGrants{grant: &state.MergeGrant{Named: true, PRs: []string{"https://github.com/o/lib/pull/3"}}},
			command: "gh pr merge 3", reason: "the user's go-ahead for ticket 7 isn't for " + ownPR},
		{name: "a go-ahead for another host's PR of the number", ticket: open,
			grants:  &fakeGrants{grant: &state.MergeGrant{Named: true, PRs: []string{"https://ghe.example/o/app/pull/3"}}},
			command: "gh pr merge 3", reason: "the user's go-ahead for ticket 7 isn't for " + ownPR},
		{name: "a go-ahead given before the link", ticket: open, grants: &fakeGrants{grant: &state.MergeGrant{Named: true}},
			command: "gh pr merge 3"},
		{name: "a go-ahead given before the link, another PR", ticket: open, grants: &fakeGrants{grant: &state.MergeGrant{Named: true}},
			command: "gh pr merge 9", reason: "a pull request slop-bot doesn't link"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			links := tc.links
			if links == nil && tc.name != "no links to read" {
				links = ticketLinks()
			}
			grants := tc.grants
			if grants == nil {
				grants = &fakeGrants{}
			}
			v := newGuardWith(tc.ticket, grants, nil, links).Check(context.Background(), agent, shell(tc.command))
			if tc.reason == "" {
				assert.True(t, v.Allow, v.Reason)
				return
			}
			assert.False(t, v.Allow)
			assert.Contains(t, v.Reason, tc.reason)
			assert.Regexp(t, "by its URL|slop-bot ready-to-merge|isn't yours to merge", v.Reason, "a refusal says what to do instead")
		})
	}
}

// A ticket with no pull request proven its own (slop-bot couldn't link it,
// or linked it before there was evidence) has nothing to hold a merge to:
// the user's plain go-ahead, or AutoMerge, lets it merge, as before links
// were proven. With one proven, a merge of anything else is refused.
func TestAPlainGoAheadMergesATicketWithNoProvenLink(t *testing.T) {
	t.Parallel()
	open := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress}
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	noneNamed := &fakeGrants{grant: &state.MergeGrant{Named: true}}
	unlinked := &fakeLinks{}
	unproven := &fakeLinks{links: []state.Review{{Ticket: "7", Repo: "app", URL: ownPR, Number: 3, Branch: ownBranch}}}
	for _, tc := range []struct {
		name    string
		ticket  *tickets.Ticket
		grants  *fakeGrants
		links   *fakeLinks
		command string
		reason  string
	}{
		{name: "a go-ahead given with no link", ticket: open, grants: noneNamed, links: unlinked, command: "gh pr merge 7 --squash"},
		{name: "a go-ahead, an unproven link", ticket: open, grants: noneNamed, links: unproven, command: "gh pr merge 3"},
		{name: "AutoMerge, no link", ticket: auto, links: unlinked, command: "gh pr merge 7"},
		{name: "AutoMerge, no link, by REST", ticket: auto, links: unlinked, command: "gh api -X PUT repos/o/app/pulls/7/merge"},
		{name: "no go-ahead, no link", ticket: open, links: unlinked, command: "gh pr merge 7", reason: "hasn't authorised a merge"},
		{name: "a proven link, another PR", ticket: auto, links: ticketLinks(), command: "gh pr merge 7", reason: "a pull request slop-bot doesn't link"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grants := tc.grants
			if grants == nil {
				grants = &fakeGrants{}
			}
			v := newGuardWith(tc.ticket, grants, nil, tc.links).Check(context.Background(), agent, shell(tc.command))
			if tc.reason == "" {
				assert.True(t, v.Allow, v.Reason)
				return
			}
			assert.False(t, v.Allow)
			assert.Contains(t, v.Reason, tc.reason)
		})
	}
}

// runHook runs the hook on a Claude Code PreToolUse payload and returns
// what it wrote.
func runHook(t *testing.T, ask func(context.Context, *api.PreTool) (*api.PreToolVerdict, error), in string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	require.NoError(t, mergeguard.RunHook(context.Background(), &mergeguard.HookOptions{
		Ask: ask, Classifier: mergeguard.NewClassifier(&fakeGit{}), Call: hookCall,
		Stdin: strings.NewReader(in), Stdout: &out, Stderr: &errOut,
	}))
	return out.String()
}

// hookCall reads a tool call by Claude Code's and Codex's shell names, as
// their descriptors would: the hook takes the harness's reading as given.
func hookCall(tool, command, cwd string) *harness.Call {
	if tool == "Bash" || tool == "shell" {
		return &harness.Call{Kind: harness.CallShell, Tool: tool, Command: command, Cwd: cwd}
	}
	if server, name, ok := harness.MCPUnderscored(tool); ok {
		return &harness.Call{Kind: harness.CallMCP, Server: server, Tool: name, Cwd: cwd}
	}
	return &harness.Call{Kind: harness.CallOther, Tool: tool, Cwd: cwd}
}

func bashPayload(cmd string) string {
	b, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": "/wt",
		"tool_input": map[string]any{"command": cmd, "description": "d"},
	})
	return string(b)
}

func decision(t *testing.T, out string) (string, string) {
	t.Helper()
	var v struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &v), out)
	assert.Equal(t, "PreToolUse", v.HookSpecificOutput.HookEventName)
	return v.HookSpecificOutput.PermissionDecision, v.HookSpecificOutput.PermissionDecisionReason
}

func TestHookAsksTheDaemon(t *testing.T) {
	t.Parallel()
	var asked *api.PreTool
	verdict := &api.PreToolVerdict{Reason: "no merges here"}
	ask := func(_ context.Context, c *api.PreTool) (*api.PreToolVerdict, error) {
		asked = c
		return verdict, nil
	}
	d, reason := decision(t, runHook(t, ask, bashPayload("gh pr merge")))
	assert.Equal(t, "deny", d)
	assert.Equal(t, "no merges here", reason)
	assert.Equal(t, &api.PreTool{Kind: "shell", Tool: "Bash", Command: "gh pr merge", Cwd: "/wt"}, asked, "the call goes to the daemon read")

	verdict = &api.PreToolVerdict{Allow: true}
	assert.Empty(t, runHook(t, ask, bashPayload("gh pr merge")),
		"an allow writes nothing, so the harness's own permission rules still apply")
}

func TestHookFailsSafeWithoutTheDaemon(t *testing.T) {
	t.Parallel()
	down := func(context.Context, *api.PreTool) (*api.PreToolVerdict, error) {
		return nil, errors.New("slop-bot isn't running")
	}
	d, reason := decision(t, runHook(t, down, bashPayload("git push origin HEAD:main")))
	assert.Equal(t, "deny", d, "a merge is refused")
	assert.Contains(t, reason, "slop-bot isn't running")
	assert.Empty(t, runHook(t, down, bashPayload("go test ./...")), "anything else runs")
}

func TestHookReadsCodexArgvCommands(t *testing.T) {
	t.Parallel()
	var asked *api.PreTool
	ask := func(_ context.Context, c *api.PreTool) (*api.PreToolVerdict, error) {
		asked = c
		return &api.PreToolVerdict{Allow: true}, nil
	}
	runHook(t, ask, `{"tool_name":"shell","cwd":"/wt","tool_input":{"command":["bash","-lc","gh pr merge 'x y'"]}}`)
	require.NotNil(t, asked)
	assert.Equal(t, `bash -lc "gh pr merge 'x y'"`, asked.Command)
	assert.NotNil(t, mergeguard.NewClassifier(&fakeGit{}).Command(context.Background(), "/wt", asked.Command),
		"the quoted argv still classifies as the merge it is")
}

func TestHookAllowsWhatItCantRead(t *testing.T) {
	t.Parallel()
	ask := func(context.Context, *api.PreTool) (*api.PreToolVerdict, error) {
		require.FailNow(t, "nothing to ask about")
		return nil, nil
	}
	assert.Empty(t, runHook(t, ask, "not json"))
}

// A ticket no longer the user's is someone else's work: neither AutoMerge
// nor the user's go-ahead lets its agent merge it, unassigned or given to
// another, and the agent is told to stop, not to ask for a go-ahead.
func TestAssigneeCheckPrecedesBothMergeGrants(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		auto, granted bool
	}{"auto-merge": {auto: true}, "go-ahead": {granted: true}, "both": {auto: true, granted: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ticket := &tickets.Ticket{ID: "7", AutoMerge: tc.auto, Status: tickets.StatusInProgress}
			grants := &fakeGrants{}
			if tc.granted {
				grants = named
			}
			guard := mergeguard.New(&mergeguard.Options{Classifier: mergeguard.NewClassifier(inClone()), RequiredAssignee: "alice",
				Tickets: &fakeTickets{t: ticket}, Grants: grants, Links: ticketLinks(), Logger: slog.New(slog.DiscardHandler)})
			for _, other := range []tickets.UserID{"", "bob"} {
				ticket.AssigneeID = other
				v := guard.Check(t.Context(), agent, merge)
				assert.False(t, v.Allow, "assigned to %q", other)
				assert.Contains(t, v.Reason, "ticket 7 isn't assigned to alice any more")
				assert.Contains(t, v.Reason, "end your turn")
				assert.NotContains(t, v.Reason, "ready-to-merge")
			}
			ticket.AssigneeID = "alice"
			assert.True(t, guard.Check(t.Context(), agent, merge).Allow)
		})
	}
}

func TestGuardOfSharedTickets(t *testing.T) {
	t.Parallel()
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true, ClaimedBy: "m-attic", ClaimedHost: "attic"}
	guard := func(tk *tickets.Ticket, err error) *mergeguard.Guard {
		return mergeguard.New(&mergeguard.Options{Machine: "m-den", Classifier: mergeguard.NewClassifier(inClone()),
			Tickets: &fakeTickets{t: tk, err: err}, Grants: named, Links: ticketLinks(), Logger: slog.New(slog.DiscardHandler)})
	}
	v := guard(auto, nil).Check(t.Context(), agent, merge)
	assert.False(t, v.Allow)
	assert.Contains(t, v.Reason, "ticket 7 is worked on attic now")

	mine := *auto
	mine.ClaimedBy = "m-den"
	assert.True(t, guard(&mine, nil).Check(t.Context(), agent, merge).Allow)

	v = guard(nil, fmt.Errorf("%w: refused", tickets.ErrUnreachable)).Check(t.Context(), agent, merge)
	assert.False(t, v.Allow)
	assert.Contains(t, v.Reason, "try again once the server is back")
	assert.NotContains(t, v.Reason, "ready-to-merge", "it needs no one's go-ahead")
	assert.True(t, guard(nil, tickets.ErrUnreachable).Check(t.Context(), agent, build).Allow)
}
