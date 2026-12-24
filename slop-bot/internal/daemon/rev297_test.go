package daemon

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// proxy counts the ticket server's calls by method, and answers those in
// missing as a server too old to have them does.
type zzProxy struct {
	*httptest.Server
	mu      sync.Mutex
	calls   map[string]int
	missing map[string]bool
}

func (p *zzProxy) reset() { p.mu.Lock(); p.calls = map[string]int{}; p.mu.Unlock() }
func (p *zzProxy) seen() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprint(p.calls)
}
func (p *zzProxy) n(m string) int { p.mu.Lock(); defer p.mu.Unlock(); return p.calls[m] }

func zzRemote(t *testing.T, missing ...string) (*Daemon, *control.Client, *zzProxy) {
	t.Helper()
	srv := ticketservertest.New(t)
	to, err := url.Parse(srv.URL())
	require.NoError(t, err)
	rp := httputil.NewSingleHostReverseProxy(to)
	rp.FlushInterval = -1
	p := &zzProxy{calls: map[string]int{}, missing: map[string]bool{}}
	for _, m := range missing {
		p.missing[m] = true
	}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		p.mu.Lock()
		p.calls[m]++
		gone := p.missing[m]
		p.mu.Unlock()
		if gone {
			http.NotFound(w, r)
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(p.CloseClientConnections)
	pt := testPaths(t)
	st, err := state.Open(t.Context(), &state.Options{Path: pt.StateDB(), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	id, err := st.Settings.MachineID(t.Context())
	require.NoError(t, err)
	require.NoError(t, st.Close())
	d := newDaemonWithConfig(t, pt, fmt.Appendf(nil,
		"user: ada\nhost: {name: den}\nharnesses: {claude-code: {}}\nrepos: [{name: app, path: %s, project: Owner/App}]\nticketing: {system: slop-tickets, url: %q, token_file: %q}\n",
		t.TempDir(), p.URL, srv.TokenFile("ada", string(id))))
	d.ghLogin.commands = &gh{login: "Ada-Login"}
	run(t, d, pt)
	return d, userClient(pt), p
}

func zzFinished(t *testing.T, d *Daemon, n int) {
	t.Helper()
	done := tickets.StatusCancelled
	for range n {
		tk, err := d.tickets.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "old"})
		require.NoError(t, err)
		_, err = d.tickets.Update(t.Context(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &done})
		require.NoError(t, err)
	}
}

// Workflow off, 280 finished tickets, none in the workflow.
func TestCallsWithTheWorkflowOff(t *testing.T) {
	d, user, p := zzRemote(t)
	zzFinished(t, d, 280)
	p.reset()
	poll, ok := d.workflowPoll().(*pollerComponent)
	if ok {
		require.NoError(t, poll.Tick(t.Context()))
	}
	t.Log("one poll tick (every 2m):", p.seen())
	assert.LessOrEqual(t, p.n("GetWorkflow"), 1, "poll")
	p.reset()
	d.dispatchGitHub(t.Context(), merged("12"))
	t.Log("one webhook delivery:", p.seen())
	assert.LessOrEqual(t, p.n("GetWorkflow"), 1, "webhook")
	p.reset()
	_, err := control.Call(t.Context(), user, api.ListTicketsRoute, nil)
	require.NoError(t, err)
	t.Log("one ticket list:", p.seen())
	assert.LessOrEqual(t, p.n("GetWorkflow"), 1, "list")
}

// slop-tickets from before the workflow calls; the workflow is off.
func TestAnOlderTicketServerWithTheWorkflowOff(t *testing.T) {
	d, user, _ := zzRemote(t, "GetWorkflow", "ListWorkflows")
	tk, err := d.tickets.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	st := "cancelled"
	_, err = control.Call(t.Context(), user, api.UpdateTicketRoute, &api.TicketChange{Status: &st}, control.Params(string(tk.ID)))
	assert.NoError(t, err, "cancelling a plain ticket")
	title := "x"
	_, err = control.Call(t.Context(), user, api.UpdateTicketRoute, &api.TicketChange{Title: &title}, control.Params(string(tk.ID)))
	assert.NoError(t, err, "renaming a plain ticket")
}

// Only ListWorkflows is missing (main's server of today).
func TestTodaysTicketServer(t *testing.T) {
	d, user, _ := zzRemote(t, "ListWorkflows")
	tk, err := d.tickets.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	st := "cancelled"
	_, err = control.Call(t.Context(), user, api.UpdateTicketRoute, &api.TicketChange{Status: &st}, control.Params(string(tk.ID)))
	assert.NoError(t, err)
}

// A second pull request of the ticket, opened after the submit, is open when
// the approved one merges.
func TestAPullOpenedAfterTheSubmitIsLeftOut(t *testing.T) {
	f, _ := newWorkflowDaemon(t, "")
	ctx := t.Context()
	id := f.workflowTicket("task", &tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask,
		PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}}, Approved: map[string]string{pull12: "h1"}}})
	require.NoError(t, f.state.Reviews.Put(ctx, &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, Head: "h1", State: "merged", Verified: true}))
	require.NoError(t, f.state.Reviews.Put(ctx, &state.Review{Ticket: id, Repo: "lib", URL: "https://github.com/owner/lib/pull/3", Number: 3, Head: "k1", State: "open", Verified: true}))
	require.NoError(t, f.sweepWorkflow(ctx))
	assert.NotEqual(t, "done", f.stage(id), "closed with an open pull request nobody reviewed")
}
