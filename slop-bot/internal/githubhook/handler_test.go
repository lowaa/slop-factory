package githubhook_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
)

const testSecret = "s3cr3t"

type recorder struct {
	mu     sync.Mutex
	events []githubhook.Event
	err    error
}

func (r *recorder) dispatch(_ context.Context, ev githubhook.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return r.err
}

func (r *recorder) got() []githubhook.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]githubhook.Event(nil), r.events...)
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// noSignature tells post to send no signature header at all; an empty sig
// means "sign the body with testSecret".
const noSignature = "\x00"

// post builds a delivery and serves it through h. An empty sig signs the
// body with testSecret; noSignature omits the header.
func post(t *testing.T, h http.Handler, kind, delivery string, payload any, sig string) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	switch p := payload.(type) {
	case []byte:
		body = p
	case string:
		body = []byte(p)
	default:
		var err error
		body, err = json.Marshal(p)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(body))
	req.Header.Set("X-GitHub-Event", kind)
	req.Header.Set("X-GitHub-Delivery", delivery)
	if sig == "" {
		sig = sign(testSecret, body)
	}
	if sig != noSignature {
		req.Header.Set(signatureHeader, sig)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// signatureHeader is copied here rather than imported: the header name is
// GitHub's contract, and a typo in the package would fail these tests.
const signatureHeader = "X-Hub-Signature-256"

func newRecordingHandler(t *testing.T, opts githubhook.Options) (http.Handler, *recorder) {
	t.Helper()
	rec := &recorder{}
	if opts.Secret == "" {
		opts.Secret = testSecret
	}
	if opts.Dispatcher == nil {
		opts.Dispatcher = rec.dispatch
	}
	return githubhook.NewHandler(opts), rec
}

func TestHandlerAcceptsValidSignature(t *testing.T) {
	h, rec := newRecordingHandler(t, githubhook.Options{})
	payload := map[string]any{
		"action": "opened",
		"pull_request": map[string]any{
			"number":     42,
			"title":      "Fix the thing",
			"body":       "body text",
			"merged":     false,
			"html_url":   "https://github.com/Owner/Repo/pull/42",
			"head":       map[string]any{"sha": "abc123", "ref": "feature/x"},
			"base":       map[string]any{"ref": "main"},
			"created_at": "2026-01-02T03:04:05Z",
		},
		"repository": map[string]any{"full_name": "Owner/Repo"},
		"sender":     map[string]any{"login": "alice"},
	}

	res := post(t, h, "pull_request", "del-1", payload, "")
	require.Equal(t, http.StatusNoContent, res.Code)

	got := rec.got()
	require.Len(t, got, 1)
	ev := got[0]
	assert.Equal(t, "del-1", ev.Delivery)
	assert.Equal(t, "pull_request", ev.Kind)
	assert.Equal(t, "opened", ev.Action)
	assert.Equal(t, "owner/repo", ev.Repo)
	assert.Equal(t, "42", ev.Number)
	assert.Equal(t, "42", ev.PRNumber)
	assert.Equal(t, "abc123", ev.HeadSHA)
	assert.Equal(t, "feature/x", ev.Branch)
	assert.Equal(t, "main", ev.BaseBranch)
	assert.False(t, ev.Merged)
	assert.Equal(t, "alice", ev.Actor)
	assert.Equal(t, "Fix the thing", ev.Title)
	assert.Equal(t, "body text", ev.Body)
	assert.Equal(t, "https://github.com/Owner/Repo/pull/42", ev.HTMLURL)
	assert.Equal(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), ev.Timestamp)
}

func TestHandlerSignatureRejections(t *testing.T) {
	payload := map[string]any{
		"action":     "opened",
		"issue":      map[string]any{"number": 1},
		"repository": map[string]any{"full_name": "owner/repo"},
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	cases := []struct {
		name string
		sig  string
	}{
		{"missing", noSignature},
		{"malformed", "not-a-signature"},
		{"wrong prefix", "sha1=" + strings.TrimPrefix(sign(testSecret, body), "sha256=")},
		{"wrong secret", sign("other-secret", body)},
		{"wrong hex", "sha256=" + strings.Repeat("0", 64)},
		{"truncated", sign(testSecret, body)[:20]},
		{"empty hex", "sha256="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, rec := newRecordingHandler(t, githubhook.Options{})
			res := post(t, h, "issues", "del-1", body, tc.sig)
			assert.Equal(t, http.StatusUnauthorized, res.Code)
			assert.Empty(t, rec.got())
		})
	}
}

func TestHandlerSignatureIsCaseInsensitiveHex(t *testing.T) {
	payload := map[string]any{
		"action":     "opened",
		"issue":      map[string]any{"number": 1},
		"repository": map[string]any{"full_name": "owner/repo"},
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	sig := "sha256=" + strings.ToUpper(strings.TrimPrefix(sign(testSecret, body), "sha256="))

	h, rec := newRecordingHandler(t, githubhook.Options{})
	res := post(t, h, "issues", "del-1", body, sig)
	assert.Equal(t, http.StatusNoContent, res.Code)
	assert.Len(t, rec.got(), 1)
}

func TestHandlerMissingSecretIs500(t *testing.T) {
	rec := &recorder{}
	h := githubhook.NewHandler(githubhook.Options{Dispatcher: rec.dispatch})
	res := post(t, h, "issues", "del-1", map[string]any{"action": "opened"}, "sha256=whatever")
	assert.Equal(t, http.StatusInternalServerError, res.Code)
	assert.Empty(t, rec.got())
}

func TestHandlerPing(t *testing.T) {
	h, rec := newRecordingHandler(t, githubhook.Options{})
	res := post(t, h, "ping", "del-ping", map[string]any{"zen": "keep it logically awesome"}, "")
	assert.Equal(t, http.StatusNoContent, res.Code)
	assert.Empty(t, rec.got())
}

func TestHandlerMethodNotAllowed(t *testing.T) {
	h, rec := newRecordingHandler(t, githubhook.Options{})
	req := httptest.NewRequest(http.MethodGet, "/webhooks/github", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	assert.Equal(t, http.MethodPost, recorder.Header().Get("Allow"))
	assert.Empty(t, rec.got())
}

func TestHandlerRejectsNonJSON(t *testing.T) {
	h, rec := newRecordingHandler(t, githubhook.Options{})
	res := post(t, h, "issues", "del-1", []byte("not json"), sign(testSecret, []byte("not json")))
	assert.Equal(t, http.StatusBadRequest, res.Code)
	assert.Empty(t, rec.got())
}

func TestHandlerBodyLimit(t *testing.T) {
	t.Run("default limit", func(t *testing.T) {
		h, rec := newRecordingHandler(t, githubhook.Options{})
		// A valid JSON body just over 2 MiB: the padding is a string
		// value, so the excess is in the raw request, not just decoded.
		big, err := json.Marshal(map[string]any{
			"action":     "opened",
			"issue":      map[string]any{"number": 1},
			"repository": map[string]any{"full_name": "owner/repo"},
			"pad":        strings.Repeat("x", 2<<20),
		})
		require.NoError(t, err)
		require.Greater(t, len(big), 2<<20)

		res := post(t, h, "issues", "del-1", big, sign(testSecret, big))
		assert.Equal(t, http.StatusRequestEntityTooLarge, res.Code)
		assert.Empty(t, rec.got())
	})

	t.Run("custom limit", func(t *testing.T) {
		small, err := json.Marshal(map[string]any{
			"action":     "opened",
			"issue":      map[string]any{"number": 1},
			"repository": map[string]any{"full_name": "owner/repo"},
		})
		require.NoError(t, err)

		h, rec := newRecordingHandler(t, githubhook.Options{MaxBodyBytes: int64(len(small) - 1)})
		res := post(t, h, "issues", "del-1", small, sign(testSecret, small))
		assert.Equal(t, http.StatusRequestEntityTooLarge, res.Code)
		assert.Empty(t, rec.got())
	})
}

func TestHandlerAllowedRepos(t *testing.T) {
	payload := func(repo string) map[string]any {
		return map[string]any{
			"action":     "opened",
			"issue":      map[string]any{"number": 1},
			"repository": map[string]any{"full_name": repo},
		}
	}

	t.Run("empty allows everything", func(t *testing.T) {
		h, rec := newRecordingHandler(t, githubhook.Options{})
		res := post(t, h, "issues", "d", payload("anyone/anything"), "")
		require.Equal(t, http.StatusNoContent, res.Code)
		assert.Len(t, rec.got(), 1)
	})

	t.Run("filters case-insensitively", func(t *testing.T) {
		h, rec := newRecordingHandler(t, githubhook.Options{AllowedRepos: []string{"LowAA/Slop-Factory"}})

		res := post(t, h, "issues", "d1", payload("lowaa/slop-factory"), "")
		require.Equal(t, http.StatusNoContent, res.Code)
		require.Len(t, rec.got(), 1)

		res = post(t, h, "issues", "d2", payload("someone/else"), "")
		require.Equal(t, http.StatusNoContent, res.Code)
		assert.Len(t, rec.got(), 1, "unfollowed repo must be acknowledged and dropped")
	})
}

func TestHandlerHeardIsToldOfVerifiedEventsInAnyRepo(t *testing.T) {
	var heard []string
	h, rec := newRecordingHandler(t, githubhook.Options{
		AllowedRepos: []string{"o/followed"},
		Heard: func(ev *githubhook.Event) {
			heard = append(heard, fmt.Sprint(ev.Kind, " ", ev.Repo, " ", ev.Actor, " ", ev.ActorIsBot))
		},
	})
	payload := map[string]any{"action": "opened", "issue": map[string]any{"number": 1}, "repository": map[string]any{"full_name": "O/Watched"},
		"sender": map[string]any{"login": "Copilot", "type": "Bot"}}
	assert.Equal(t, http.StatusUnauthorized, post(t, h, "issues", "d1", payload, noSignature).Code)
	assert.Equal(t, http.StatusUnauthorized, post(t, h, "issues", "d1", payload, sign("wrong", []byte("{}"))).Code)
	assert.Equal(t, http.StatusNoContent, post(t, h, "ping", "d2", payload, "").Code)
	assert.Empty(t, heard)
	assert.Equal(t, http.StatusNoContent, post(t, h, "issues", "d3", payload, "").Code)
	assert.Equal(t, []string{"issues o/watched Copilot true"}, heard)
	assert.Empty(t, rec.got(), "the workflow doesn't follow it")
}

func TestHandlerUnsupportedEventsIgnored(t *testing.T) {
	cases := []struct {
		name string
		kind string
		body map[string]any
	}{
		{"unknown kind", "star", map[string]any{"action": "created", "repository": map[string]any{"full_name": "owner/repo"}}},
		{"unsupported action", "pull_request", map[string]any{"action": "labeled", "repository": map[string]any{"full_name": "owner/repo"}}},
		{"issue_comment unsupported action", "issue_comment", map[string]any{"action": "minimized", "repository": map[string]any{"full_name": "owner/repo"}}},
		{"check_run not completed", "check_run", map[string]any{"action": "created", "repository": map[string]any{"full_name": "owner/repo"}}},
		{"push with no ref still handled", "push", map[string]any{"repository": map[string]any{"full_name": "owner/repo"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, rec := newRecordingHandler(t, githubhook.Options{})
			res := post(t, h, tc.kind, "d", tc.body, "")
			require.Equal(t, http.StatusNoContent, res.Code)
			if tc.kind == "push" {
				assert.Len(t, rec.got(), 1)
			} else {
				assert.Empty(t, rec.got())
			}
		})
	}
}

func TestHandlerNormalization(t *testing.T) {
	ts := "2026-02-03T04:05:06Z"
	wantTS := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	cases := []struct {
		name  string
		kind  string
		body  map[string]any
		check func(t *testing.T, ev githubhook.Event)
	}{
		{
			name: "pull_request closed merged",
			kind: "pull_request",
			body: map[string]any{
				"action": "closed",
				"pull_request": map[string]any{
					"number": 7, "merged": true, "title": "t", "body": "b",
					"merged_at": ts, "updated_at": ts,
					"head": map[string]any{"sha": "deadbeef", "ref": "branch-a"},
					"base": map[string]any{"ref": "main"},
					"user": map[string]any{"login": "hana"},
				},
				"repository": map[string]any{"full_name": "owner/repo"},
				"sender":     map[string]any{"login": "bob"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "pull_request", ev.Kind)
				assert.Equal(t, "closed", ev.Action)
				assert.True(t, ev.Merged)
				assert.Equal(t, "7", ev.PRNumber)
				assert.Equal(t, "7", ev.Number)
				assert.Equal(t, "deadbeef", ev.HeadSHA)
				assert.Equal(t, "branch-a", ev.Branch)
				assert.Equal(t, "main", ev.BaseBranch)
				assert.Equal(t, "bob", ev.Actor)
				assert.Equal(t, "hana", ev.Author, "who wrote the pull request, not who merged it")
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "pull_request_review submitted",
			kind: "pull_request_review",
			body: map[string]any{
				"action":       "submitted",
				"pull_request": map[string]any{"number": 9},
				"review": map[string]any{
					"id": 555, "state": "approved", "body": "lgtm",
					"html_url":     "https://github.com/owner/repo/pull/9#pullrequestreview-555",
					"submitted_at": ts,
					"user":         map[string]any{"login": "ivan"},
				},
				"repository": map[string]any{"full_name": "owner/repo"},
				"sender":     map[string]any{"login": "carol"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "submitted", ev.Action)
				assert.Equal(t, "9", ev.PRNumber)
				assert.Equal(t, "approved", ev.ReviewState)
				assert.Equal(t, "555", ev.CommentID)
				assert.Equal(t, "lgtm", ev.Body)
				assert.Equal(t, "ivan", ev.Author)
				assert.Equal(t, "https://github.com/owner/repo/pull/9#pullrequestreview-555", ev.HTMLURL)
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "pull_request_review dismissed",
			kind: "pull_request_review",
			body: map[string]any{
				"action":       "dismissed",
				"pull_request": map[string]any{"number": 9},
				"review":       map[string]any{"state": "changes_requested"},
				"repository":   map[string]any{"full_name": "owner/repo"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "dismissed", ev.Action)
				assert.Equal(t, "changes_requested", ev.ReviewState)
			},
		},
		{
			name: "pull_request_review_comment created",
			kind: "pull_request_review_comment",
			body: map[string]any{
				"action":       "created",
				"pull_request": map[string]any{"number": 11},
				"comment": map[string]any{
					"id": 88, "body": "nit: rename", "html_url": "https://example/comment/88",
					"created_at": ts, "user": map[string]any{"login": "frank"},
				},
				"repository": map[string]any{"full_name": "owner/repo"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "created", ev.Action)
				assert.Equal(t, "11", ev.PRNumber)
				assert.Equal(t, "11", ev.IssueNumber)
				assert.Equal(t, "88", ev.CommentID)
				assert.Equal(t, "nit: rename", ev.CommentBody)
				assert.Equal(t, "frank", ev.Author)
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "issue_comment created on a pull request",
			kind: "issue_comment",
			body: map[string]any{
				"action": "created",
				"issue": map[string]any{
					"number": 12, "title": "PR title", "body": "PR body",
					"html_url": "https://example/pull/12", "author_association": "OWNER", "user": map[string]any{"login": "olive"},
					"pull_request": map[string]any{"url": "https://api.github.com/repos/owner/repo/pulls/12"},
				},
				"comment": map[string]any{
					"id": 99, "body": "please rebase", "html_url": "https://example/comment/99", "author_association": "NONE",
					"updated_at": ts, "user": map[string]any{"login": "carol"},
				},
				"repository": map[string]any{"full_name": "owner/repo"},
				"sender":     map[string]any{"login": "dave"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "created", ev.Action)
				assert.Equal(t, "12", ev.IssueNumber)
				assert.Equal(t, "12", ev.PRNumber)
				assert.Equal(t, "99", ev.CommentID)
				assert.Equal(t, "please rebase", ev.CommentBody)
				assert.Equal(t, "PR title", ev.Title)
				assert.Equal(t, "dave", ev.Actor)
				assert.Equal(t, "https://example/comment/99", ev.HTMLURL, "the comment, not the top of the thread")
				assert.Equal(t, "NONE", ev.Association, "the comment's author, not the pull request's")
				assert.Equal(t, "carol", ev.Author, "who wrote the comment, not who sent the event or opened the pull request")
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "issues opened is not a pull request",
			kind: "issues",
			body: map[string]any{
				"action":     "opened",
				"issue":      map[string]any{"number": 3, "title": "bug", "body": "details", "html_url": "https://example/issues/3", "created_at": ts, "user": map[string]any{"login": "gina"}},
				"repository": map[string]any{"full_name": "owner/repo"},
				"sender":     map[string]any{"login": "erin"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "issues", ev.Kind)
				assert.Equal(t, "3", ev.IssueNumber)
				assert.Equal(t, "3", ev.Number)
				assert.Empty(t, ev.PRNumber)
				assert.Equal(t, "bug", ev.Title)
				assert.Equal(t, "details", ev.Body)
				assert.Equal(t, "gina", ev.Author, "the issue's author, not the sender")
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "check_run completed carries conclusion in Body",
			kind: "check_run",
			body: map[string]any{
				"action": "completed",
				"check_run": map[string]any{
					"name": "lint", "conclusion": "success", "head_sha": "cafe",
					"html_url": "https://example/check/1", "completed_at": ts,
					"check_suite": map[string]any{"head_branch": "main"},
				},
				"repository": map[string]any{"full_name": "owner/repo"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "completed", ev.Action)
				assert.Equal(t, "lint", ev.Title)
				assert.Equal(t, "success", ev.Body)
				assert.Equal(t, "cafe", ev.HeadSHA)
				assert.Equal(t, "main", ev.Branch)
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "workflow_run completed",
			kind: "workflow_run",
			body: map[string]any{
				"action": "completed",
				"workflow_run": map[string]any{
					"name": "CI", "conclusion": "failure", "head_branch": "main",
					"head_sha": "beef", "html_url": "https://example/run/1", "updated_at": ts,
				},
				"repository": map[string]any{"full_name": "owner/repo"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "completed", ev.Action)
				assert.Equal(t, "CI", ev.Title)
				assert.Equal(t, "failure", ev.Body)
				assert.Equal(t, "main", ev.Branch)
				assert.Equal(t, "beef", ev.HeadSHA)
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "push",
			kind: "push",
			body: map[string]any{
				"ref":   "refs/heads/main",
				"after": "abc999",
				"head_commit": map[string]any{
					"id": "abc999", "message": "commit msg", "timestamp": ts,
				},
				"repository": map[string]any{"full_name": "owner/repo"},
				"sender":     map[string]any{"login": "frank"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Empty(t, ev.Action)
				assert.Equal(t, "main", ev.Branch)
				assert.Equal(t, "abc999", ev.HeadSHA)
				assert.Equal(t, "commit msg", ev.Body)
				assert.Equal(t, "frank", ev.Actor)
				assert.Equal(t, wantTS, ev.Timestamp)
			},
		},
		{
			name: "push tag ref keeps the ref minus refs/heads",
			kind: "push",
			body: map[string]any{
				"ref":        "refs/tags/v1",
				"after":      "000",
				"repository": map[string]any{"full_name": "owner/repo"},
			},
			check: func(t *testing.T, ev githubhook.Event) {
				assert.Equal(t, "refs/tags/v1", ev.Branch)
				assert.Equal(t, "000", ev.HeadSHA)
				assert.True(t, ev.Timestamp.IsZero())
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, rec := newRecordingHandler(t, githubhook.Options{})
			res := post(t, h, tc.kind, "del-norm", tc.body, "")
			require.Equal(t, http.StatusNoContent, res.Code)
			got := rec.got()
			require.Len(t, got, 1)
			assert.Equal(t, tc.kind, got[0].Kind)
			assert.Equal(t, "owner/repo", got[0].Repo)
			tc.check(t, got[0])
		})
	}
}

// GitHub lists a delivery nobody took as failed, for a person to redeliver.
func TestHandlerSaysWhenAnEventWasntTaken(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	h, rec := newRecordingHandler(t, githubhook.Options{
		Logger: log,
		Dispatcher: func(context.Context, githubhook.Event) error {
			return errors.New("boom")
		},
	})
	res := post(t, h, "issues", "del-1", map[string]any{
		"action":     "opened",
		"issue":      map[string]any{"number": 1},
		"repository": map[string]any{"full_name": "owner/repo"},
	}, "")
	assert.Equal(t, http.StatusServiceUnavailable, res.Code)
	assert.Contains(t, logs.String(), "boom")
	_ = rec
}

func TestHandlerNilDispatcherAndLogger(t *testing.T) {
	h := githubhook.NewHandler(githubhook.Options{Secret: testSecret})
	res := post(t, h, "issues", "del-1", map[string]any{
		"action":     "opened",
		"issue":      map[string]any{"number": 1},
		"repository": map[string]any{"full_name": "owner/repo"},
	}, "")
	assert.Equal(t, http.StatusNoContent, res.Code)
}

// TestHandlerAllHandledActions guards the allow-list: each action named in
// the package documentation must dispatch with a bare payload, so a typo in
// the table shows up here rather than as a silently dropped event.
func TestHandlerAllHandledActions(t *testing.T) {
	handled := map[string][]string{
		"pull_request": {
			"opened", "reopened", "synchronize", "ready_for_review",
			"closed", "converted_to_draft", "review_requested",
		},
		"pull_request_review":         {"submitted", "edited", "dismissed"},
		"pull_request_review_comment": {"created", "edited"},
		"issue_comment":               {"created", "edited", "deleted"},
		"issues":                      {"opened", "edited", "closed", "reopened", "assigned", "unassigned", "labeled"},
		"check_run":                   {"completed"},
		"workflow_run":                {"completed"},
	}
	for kind, actions := range handled {
		for _, action := range actions {
			t.Run(kind+"/"+action, func(t *testing.T) {
				h, rec := newRecordingHandler(t, githubhook.Options{})
				res := post(t, h, kind, "d", map[string]any{
					"action":     action,
					"repository": map[string]any{"full_name": "owner/repo"},
				}, "")
				require.Equal(t, http.StatusNoContent, res.Code)
				got := rec.got()
				require.Len(t, got, 1)
				assert.Equal(t, action, got[0].Action)
			})
		}
	}
}
