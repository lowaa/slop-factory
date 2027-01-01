package agents

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// fakeReviews returns what the test gives it, and records the calls made.
type fakeReviews struct {
	mu       sync.Mutex
	stored   []state.Review
	checked  *state.Review
	checkErr error
	pulls    map[string]*forge.Review
	pullErr  error
	calls    []string
}

func (f *fakeReviews) record(c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeReviews) Check(_ context.Context, ticket ident.TicketID, url string) (*state.Review, error) {
	f.record(fmt.Sprintf("check %s %s", ticket, url))
	return f.checked, f.checkErr
}

func (f *fakeReviews) PullRequest(_ context.Context, ticket ident.TicketID, url string) (*forge.Review, error) {
	f.record(fmt.Sprintf("pull %s %s", ticket, url))
	if f.pullErr != nil {
		return nil, f.pullErr
	}
	return f.pulls[url], nil
}

func (f *fakeReviews) Refresh(_ context.Context, ticket ident.TicketID) []state.Review {
	f.record("refresh " + string(ticket))
	return f.stored
}

func (f *fakeReviews) RefreshSoon(ticket ident.TicketID) { f.record("soon " + string(ticket)) }

func withReviews(t *testing.T, rv *fakeReviews) (*declaring, *[]string) {
	t.Helper()
	x := newDeclaring(t, tickets.StatusInProgress)
	x.v.reviews = rv
	var told []string
	x.v.tellUserOnce = func(_ context.Context, _ ident.AgentID, body string) { told = append(told, body) }
	return x, &told
}

const (
	openPR   = "https://forge.example/o/app/pull/34"
	mergedPR = "https://forge.example/o/lib/pull/3"
	otherPR  = "https://forge.example/o/app/pull/40"
)

func TestReadyToMergeLinksTheReviews(t *testing.T) {
	t.Parallel()
	stored := []state.Review{
		{Repo: "app", URL: openPR, Number: 34, State: "open", Verified: true},
		{Repo: "lib", URL: mergedPR, Number: 3, State: "merged", Verified: true},
	}
	for _, tc := range []struct {
		name    string
		rv      *fakeReviews
		pr      string
		want    string // the links, as the comment ends
		calls   []string
		comment string
	}{
		{
			name: "the stored open ones, with no --pr", rv: &fakeReviews{stored: stored},
			want: " " + openPR, calls: []string{"refresh " + "1"},
		},
		{
			name: "none stored before there was evidence", rv: &fakeReviews{stored: []state.Review{{Repo: "app", URL: openPR, State: "open"}}},
			want: "", calls: []string{"refresh 1"},
		},
		{
			name: "--pr as given over one stored before there was evidence", pr: otherPR,
			rv:   &fakeReviews{stored: []state.Review{{Repo: "app", URL: openPR, State: "open"}}},
			want: " " + otherPR, calls: []string{"refresh 1", "check 1 " + otherPR},
		},
		{
			name: "only the one --pr names, checked", pr: otherPR + "/files",
			rv:   &fakeReviews{stored: stored, checked: &state.Review{URL: otherPR}},
			want: " " + otherPR, calls: []string{"refresh 1", "check 1 " + otherPR + "/files"},
		},
		{
			name: "--pr as given, with no forge to check it", pr: "PR #9", rv: &fakeReviews{},
			want: " PR #9", calls: []string{"refresh 1", "check 1 PR #9"},
		},
		{
			name: "nothing, with no forge and no --pr", rv: &fakeReviews{},
			want: "", calls: []string{"refresh 1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x, told := withReviews(t, tc.rv)
			require.NoError(t, x.v.readyToMerge(context.Background(), x.p, tc.pr))
			assert.Equal(t, []string{"Ready to merge." + tc.want}, x.tk.comments)
			require.Len(t, *told, 1)
			if tc.want != "" {
				assert.Contains(t, (*told)[0], "ready to merge ("+tc.want[1:]+")")
			} else {
				assert.Contains(t, (*told)[0], "ready to merge: ")
			}
			assert.Equal(t, tc.calls, tc.rv.calls, "found first, so the review --pr names is the one kept")
			assert.Equal(t, []string{"ready_to_merge:"}, x.declared)
		})
	}
}

// A --pr that isn't the ticket's review is refused before anything is
// said of it.
func TestReadyToMergeRefusesAnotherTicketsReview(t *testing.T) {
	t.Parallel()
	x, told := withReviews(t, &fakeReviews{checkErr: fmt.Errorf("%w: merges slop-bot/t8/work", reviews.ErrMismatch)})
	err := x.v.readyToMerge(context.Background(), x.p, openPR)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	assert.Empty(t, x.tk.comments)
	assert.Empty(t, *told)
	assert.Empty(t, x.declared)
}

func TestDoneLooksTheReviewsUpLast(t *testing.T) {
	t.Parallel()
	rv := &fakeReviews{}
	x, _ := withReviews(t, rv)
	require.NoError(t, x.v.done(context.Background(), x.p, "shipped"))
	assert.Equal(t, []string{"refresh 1"}, rv.calls)
}

func TestANoteLooksTheReviewsUpInTheBackground(t *testing.T) {
	t.Parallel()
	rv := &fakeReviews{}
	x, _ := withReviews(t, rv)
	require.NoError(t, x.v.setNote(context.Background(), x.p, "PR open"))
	assert.Equal(t, []string{"soon 1"}, rv.calls)
}
