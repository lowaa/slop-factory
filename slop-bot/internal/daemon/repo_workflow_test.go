package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Two sample repos with their own defaults, opposite ways, and one that
// inherits the global default.
const repoDefaults = "repos:\n" +
	"  - {name: trial, path: /src/trial, workflow: {enabled: true}}\n" +
	"  - {name: quiet, path: /src/quiet, workflow: {enabled: false}}\n" +
	"  - {name: plain, path: /src/plain}\n"

// A filing's place in the workflow, as the API answers it.
type placed struct {
	in     bool
	source string
	repo   string
}

func choiceOf(t *testing.T, tk *api.Ticket) placed {
	t.Helper()
	require.NotNil(t, tk.WorkflowChoice, "a filing says what decided its place in the workflow")
	assert.Equal(t, tk.WorkflowChoice.In, tk.Workflow != nil, "the answer's choice is the ticket's row")
	return placed{tk.WorkflowChoice.In, tk.WorkflowChoice.Source, tk.WorkflowChoice.Repo}
}

// The user's filing: an explicit choice wins, then a hint, then the
// primary repo's own default, then the global one, with each global
// default.
func TestAUsersFilingTakesItsPrimaryReposWorkflowDefault(t *testing.T) {
	t.Parallel()
	for _, global := range []bool{false, true} {
		t.Run(map[bool]string{false: "global off", true: "global on"}[global], func(t *testing.T) {
			t.Parallel()
			cfg := workflowOff + repoDefaults
			globalSource := "default"
			if global {
				cfg = workflowOn + repoDefaults
				globalSource = "file"
			}
			p := testPaths(t)
			d := newDaemonWithConfig(t, p, []byte(cfg))
			run(t, d, p)
			ctx := context.Background()
			user := userClient(p)
			file := func(n *api.NewTicket) *api.Ticket {
				t.Helper()
				tk, err := control.Call(ctx, user, api.CreateTicketRoute, n)
				require.NoError(t, err)
				return tk
			}
			for name, tc := range map[string]struct {
				in   *api.NewTicket
				want placed
			}{
				"repo on":                   {&api.NewTicket{Repos: []string{"trial"}}, placed{true, "repo", "trial"}},
				"repo off":                  {&api.NewTicket{Repos: []string{"quiet"}}, placed{false, "repo", "quiet"}},
				"repo inherits":             {&api.NewTicket{Repos: []string{"plain"}}, placed{global, globalSource, ""}},
				"no repo":                   {&api.NewTicket{}, placed{global, globalSource, ""}},
				"mixed, trial primary":      {&api.NewTicket{Repos: []string{"trial", "quiet"}}, placed{true, "repo", "trial"}},
				"mixed, quiet primary":      {&api.NewTicket{Repos: []string{"quiet", "trial"}}, placed{false, "repo", "quiet"}},
				"mixed, plain primary":      {&api.NewTicket{Repos: []string{"plain", "trial"}}, placed{global, globalSource, ""}},
				"explicit out over repo on": {&api.NewTicket{Repos: []string{"trial"}, Workflow: new(false)}, placed{false, "choice", ""}},
				"explicit in over repo off": {&api.NewTicket{Repos: []string{"quiet"}, Workflow: new(true)}, placed{true, "choice", ""}},
				"kind over repo off":        {&api.NewTicket{Repos: []string{"quiet"}, Kind: "task"}, placed{true, "hint", ""}},
			} {
				n := *tc.in
				n.Title = name
				tk := file(&n)
				assert.Equal(t, tc.want, choiceOf(t, tk), name)
			}

			// A user's child of an epic in trial, filed in quiet, is in by its
			// parent; an explicit out with a hint is still refused.
			epic := file(&api.NewTicket{Title: "epic", Repos: []string{"trial"}})
			require.NotNil(t, epic.Workflow)
			assert.Equal(t, "epic", epic.Workflow.Kind)
			child := file(&api.NewTicket{Title: "child", Repos: []string{"quiet"}, Parent: epic.ID, Kind: "task"})
			require.NotNil(t, child.Workflow)
			assert.Equal(t, epic.ID, child.Workflow.EpicID)
			_, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "bad", Repos: []string{"trial"}, Parent: epic.ID, Workflow: new(false)})
			require.ErrorIs(t, err, tickets.ErrInvalid)
		})
	}
}

// An agent's filing follows the ticket it was filed from, whatever the
// repos it names default to: out from a ticket outside, a task under the
// epic from one inside, even in a repo whose own default is off.
func TestAnAgentsFilingIgnoresRepoWorkflowDefaults(t *testing.T) {
	t.Parallel()
	for _, global := range []string{workflowOff, workflowOn} {
		p := testPaths(t)
		d := newDaemonWithConfig(t, p, []byte(global+repoDefaults))
		run(t, d, p)
		ctx := context.Background()
		user := userClient(p)

		plain, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain", Repos: []string{"quiet"}})
		require.NoError(t, err)
		agent := liveAgent(t, d, p, string(plain.ID))
		filed, err := control.Call(ctx, agent, api.CreateTicketRoute, &api.NewTicket{Title: "in trial", Repos: []string{"trial"}})
		require.NoError(t, err)
		assert.Equal(t, placed{false, "parent", ""}, choiceOf(t, filed), "an agent outside files outside, even in trial")
		_, err = control.Call(ctx, agent, api.CreateTicketRoute, &api.NewTicket{Title: "opt in", Repos: []string{"trial"}, Workflow: new(true)})
		require.ErrorIs(t, err, tickets.ErrNotPermitted)

		epic, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "epic", Repos: []string{"trial"}})
		require.NoError(t, err)
		require.NotNil(t, epic.Workflow)
		lead := liveAgentAs(t, d, p, "lead1", epic.ID)
		child, err := control.Call(ctx, lead, api.CreateTicketRoute, &api.NewTicket{Title: "in quiet", Repos: []string{"quiet"}})
		require.NoError(t, err)
		assert.Equal(t, placed{true, "parent", ""}, choiceOf(t, child), "a lead's child stays under its epic across repos")
		assert.Equal(t, epic.ID, child.Workflow.EpicID)
		assert.Equal(t, "task", child.Workflow.Kind)
		_, err = control.Call(ctx, lead, api.CreateTicketRoute, &api.NewTicket{Title: "opt out", Repos: []string{"quiet"}, Workflow: new(false)})
		require.ErrorIs(t, err, tickets.ErrNotPermitted)
	}
}

// The web form files the same way, and the dashboard carries each repo's
// own default for the form to show before filing.
func TestTheWebFormTakesThePrimaryReposWorkflowDefault(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	b := browserWith(t, p, func(d *Daemon, _ *fake.Controller) *registry.Driver {
		d.opts.Config.Repos = []config.Repo{
			{Name: "trial", Path: t.TempDir(), Workflow: config.RepoWorkflow{Enabled: new(true)}},
			{Name: "quiet", Path: t.TempDir(), Workflow: config.RepoWorkflow{Enabled: new(false)}},
			{Name: "plain", Path: t.TempDir()},
		}
		return nil
	})
	dash := b.dashboard(t)
	defaults := map[string]*bool{}
	for _, r := range dash.Repositories {
		defaults[r.Name] = r.WorkflowDefault
	}
	assert.Equal(t, map[string]*bool{"trial": new(true), "quiet": new(false), "plain": nil}, defaults)
	assert.False(t, dash.WorkflowDefault.On)

	row := func(id string) *tickets.Workflow {
		t.Helper()
		wf, err := b.d.agents.Flow().Of(ctx, ident.TicketID(id))
		require.NoError(t, err)
		return wf
	}
	for name, tc := range map[string]struct {
		repos  []string
		choice *bool
		in     bool
	}{
		"trial":                   {repos: []string{"trial", "plain"}, in: true},
		"plain":                   {repos: []string{"plain", "trial"}},
		"quiet, explicit in":      {repos: []string{"quiet"}, choice: new(true), in: true},
		"trial, explicit out":     {repos: []string{"trial"}, choice: new(false)},
		"no repo, global inherit": {},
	} {
		res, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: name, Title: name, Repos: tc.repos, Workflow: tc.choice})
		require.NoError(t, err)
		assert.Equal(t, tc.in, row(res.Id) != nil, name)
	}

	// Under the Settings switch on, plain follows it and quiet keeps its own.
	_, err := b.ChangeWorkflowDefault(ctx, &pb.ChangeWorkflowDefaultRequest{Expected: dash.WorkflowDefault, On: new(true)})
	require.NoError(t, err)
	plain, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "plain on", Title: "plain on", Repos: []string{"plain"}})
	require.NoError(t, err)
	assert.NotNil(t, row(plain.Id))
	quiet, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "quiet on", Title: "quiet on", Repos: []string{"quiet"}})
	require.NoError(t, err)
	assert.Nil(t, row(quiet.Id))
}

// liveAgentAs is liveAgent with the agent's id given, for a second agent.
func liveAgentAs(t *testing.T, d *Daemon, p *paths.Paths, id, ticket string) *control.Client {
	t.Helper()
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: ident.AgentID(id), Ticket: ident.TicketID(ticket), Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	return agentClient(p, token)
}

// Status says a workflow default is on while only a repo's own is, which
// the board goes by for its stage columns.
func TestStatusSaysAWorkflowDefaultIsOnForARepoOfItsOwn(t *testing.T) {
	t.Parallel()
	for cfg, want := range map[string]bool{
		workflowOff + "repos: [{name: quiet, path: /src/quiet, workflow: {enabled: false}}]\n": false,
		workflowOff + repoDefaults: true,
	} {
		p := testPaths(t)
		d := newDaemonWithConfig(t, p, []byte(cfg))
		run(t, d, p)
		st, err := control.Call(context.Background(), userClient(p), api.StatusRoute, nil)
		require.NoError(t, err)
		assert.Equal(t, want, st.Workflow, cfg)
	}
}
