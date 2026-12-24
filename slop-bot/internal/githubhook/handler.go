// Package githubhook receives GitHub webhook deliveries and normalizes them
// into a small Event, so the daemon can react to repository activity without
// knowing GitHub's payload shapes.
//
// Deliveries are verified against a shared secret and handed to a Dispatcher.
// Anything unrecognised — an unknown event kind, an action we do not handle, a
// repo we do not follow — is acknowledged with 204 and dropped: a 4xx or 5xx
// would mark the hook as failing on GitHub and tell us nothing. GitHub gives a
// delivery 10 seconds, so the daemon's Dispatcher is a Queue, which works
// through deliveries after they were answered. The Poller is the backstop for
// deliveries that never arrive at all.
package githubhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// defaultMaxBody is the largest webhook body we read. GitHub's biggest
// payloads stay far below this; a larger body is not a delivery worth
// parsing, and reading it whole would let one request eat the daemon's memory.
const defaultMaxBody = 2 << 20 // 2 MiB

// signatureHeader carries GitHub's HMAC of the raw body, as
// "sha256=<lowercase hex>".
const signatureHeader = "X-Hub-Signature-256"

// Event is one normalized webhook delivery. Every field may be empty:
// GitHub omits what an event does not carry, and an empty field means
// "not in this payload", never "zero". Numbers (Number, PRNumber,
// IssueNumber, CommentID) are decimal strings so large GitHub ids survive
// the trip without precision games; "" means absent.
type Event struct {
	Delivery    string // X-GitHub-Delivery, for correlating with GitHub's logs
	Kind        string // X-GitHub-Event, e.g. "pull_request"
	Action      string // the payload's action, e.g. "opened"; "" for push
	Repo        string // "owner/name", lowercased
	Number      string // the issue or pull request number the event is about
	PRNumber    string // same value as Number when the event is on a pull request
	IssueNumber string // ditto; on a pull request the issue number is the PR number
	HeadSHA     string
	// RunID is the check run or workflow run's id, when the payload gives
	// one: a re-run on the same commit is a new run, so notices dedupe by
	// it rather than by check name alone.
	RunID       string
	Branch      string
	BaseBranch  string
	Merged      bool
	HeadRepo    string // "owner/name" the branch is in, lowercased: a fork's is another. "" when the payload doesn't say
	Actor       string // sender login
	ActorIsBot  bool   // an app or another account GitHub calls a bot
	Title       string
	Body        string // description, commit message, or a check run's conclusion
	ReviewState string // pull_request_review state: approved, changes_requested, ...
	CommentID   string
	CommentBody string
	// Author is the login of whoever wrote the event's text (the comment,
	// the review, or else the issue or pull request), who needn't be its
	// Actor; Association is GitHub's author_association for them.
	Author      string
	Association string
	HTMLURL     string
	Timestamp   time.Time // most specific timestamp the payload offers; zero if none
}

// Dispatcher takes every Event the handler decides to dispatch, and must
// return quickly: GitHub is waiting for the answer. An error means the event
// wasn't taken: it is logged, and answered 503, so GitHub lists the delivery
// as failed and a person can redeliver it.
type Dispatcher func(ctx context.Context, ev Event) error

// Options configures NewHandler.
type Options struct {
	// Secret is the webhook secret configured on the repository or
	// organization. Empty means misconfigured: every request is refused
	// with 500 rather than accepted unverified.
	Secret string

	// AllowedRepos limits dispatch to these "owner/name" repos, matched
	// case-insensitively. Empty accepts every repo the signature covers.
	AllowedRepos []string

	// Logger receives warnings and errors. Nil discards them.
	Logger *slog.Logger

	// Dispatcher may be nil, in which case verified deliveries are
	// accepted and dropped — useful while the daemon is still wiring
	// itself up.
	Dispatcher Dispatcher

	// Heard, when set, is told of every verified event of a kind and action
	// that is handled, whichever repo it is about, before AllowedRepos and
	// the Dispatcher. It must return at once.
	Heard func(ev *Event)

	// MaxBodyBytes caps the request body; zero or negative uses
	// defaultMaxBody.
	MaxBodyBytes int64
}

// NewHandler returns an http.Handler for GitHub webhook deliveries. It
// answers POST only:
//
//	204  accepted, dispatched, or deliberately ignored (including ping)
//	401  missing or invalid X-Hub-Signature-256
//	405  not a POST
//	413  body over the limit
//	400  body is not JSON
//	500  no secret configured
//	503  the dispatcher couldn't take the event
//
// Responses carry no body; the status is the whole message.
func NewHandler(o Options) http.Handler {
	h := &webhookHandler{
		secret:     o.Secret,
		allowed:    make(map[string]struct{}, len(o.AllowedRepos)),
		logger:     o.Logger,
		dispatcher: o.Dispatcher,
		heard:      o.Heard,
		limit:      o.MaxBodyBytes,
	}
	if h.logger == nil {
		h.logger = slog.New(slog.DiscardHandler)
	}
	if h.limit <= 0 {
		h.limit = defaultMaxBody
	}
	for _, repo := range o.AllowedRepos {
		if repo = strings.ToLower(strings.TrimSpace(repo)); repo != "" {
			h.allowed[repo] = struct{}{}
		}
	}
	return h
}

type webhookHandler struct {
	secret     string
	allowed    map[string]struct{}
	logger     *slog.Logger
	dispatcher Dispatcher
	heard      func(ev *Event)
	limit      int64
}

func (h *webhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(h.serve(w, r))
}

// serve handles one POST and returns the status to write.
func (h *webhookHandler) serve(w http.ResponseWriter, r *http.Request) int {
	// Checked before reading the body: a missing secret is a
	// misconfiguration, and no delivery is worth parsing until it is fixed.
	if h.secret == "" {
		h.logger.Error("github webhook secret is not configured")
		return http.StatusInternalServerError
	}
	body, status := h.readBody(w, r)
	if status != 0 {
		return status
	}
	if !validSignature(h.secret, body, r.Header.Get(signatureHeader)) {
		h.logger.Warn("github webhook signature missing or invalid", "path", r.URL.Path)
		return http.StatusUnauthorized
	}

	var p webhookPayload
	if err := json.Unmarshal(body, &p); err != nil {
		h.logger.Warn("github webhook payload is not JSON", "err", err)
		return http.StatusBadRequest
	}

	// Includes ping, unknown kinds, and known kinds with an action we do
	// not care about.
	kind := r.Header.Get("X-GitHub-Event")
	if !handled(kind, p.Action) {
		h.logger.Debug("github webhook event ignored", "kind", kind, "action", p.Action)
		return http.StatusNoContent
	}
	ev := normalize(kind, r.Header.Get("X-GitHub-Delivery"), &p)
	if h.heard != nil {
		h.heard(&ev)
	}
	if !h.followed(ev.Repo) {
		h.logger.Debug("github webhook repo not followed", "repo", ev.Repo)
		return http.StatusNoContent
	}
	return h.dispatch(r.Context(), ev)
}

// readBody reads at most h.limit bytes. It returns a non-zero status when
// the body should be refused.
func (h *webhookHandler) readBody(w http.ResponseWriter, r *http.Request) ([]byte, int) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.limit))
	if err == nil {
		return body, 0
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		h.logger.Warn("github webhook body too large", "limit", h.limit)
		return nil, http.StatusRequestEntityTooLarge
	}
	h.logger.Warn("github webhook body unreadable", "err", err)
	return nil, http.StatusBadRequest
}

func (h *webhookHandler) followed(repo string) bool {
	if len(h.allowed) == 0 {
		return true
	}
	_, ok := h.allowed[repo]
	return ok
}

func (h *webhookHandler) dispatch(ctx context.Context, ev Event) int {
	if h.dispatcher == nil {
		return http.StatusNoContent
	}
	if err := h.dispatcher(ctx, ev); err != nil {
		h.logger.Warn("github webhook dispatch failed",
			"kind", ev.Kind, "action", ev.Action,
			"delivery", ev.Delivery, "err", err)
		return http.StatusServiceUnavailable
	}
	return http.StatusNoContent
}

// validSignature reports whether header is "sha256=<hex HMAC>" of body under
// secret. The comparison is constant time; the hex form accepts either case.
func validSignature(secret string, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok || got == "" {
		return false
	}
	want, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), want)
}

// handled reports whether kind and action are one we normalize and dispatch.
// Everything else is acknowledged and dropped, including ping.
func handled(kind, action string) bool {
	switch kind {
	case "pull_request":
		return slices.Contains([]string{
			"opened", "reopened", "synchronize", "ready_for_review",
			"closed", "converted_to_draft", "review_requested",
		}, action)
	case "pull_request_review":
		return slices.Contains([]string{"submitted", "edited", "dismissed"}, action)
	case "pull_request_review_comment":
		return slices.Contains([]string{"created", "edited"}, action)
	case "issue_comment":
		return slices.Contains([]string{"created", "edited", "deleted"}, action)
	case "issues":
		return slices.Contains([]string{
			"opened", "edited", "closed", "reopened", "assigned", "unassigned", "labeled",
		}, action)
	case "check_run", "workflow_run":
		return action == "completed"
	case "push":
		return true
	}
	return false
}

// webhookPayload is the slice of GitHub's webhook JSON this package reads.
// Fields are pointers or omitting so a payload without them leaves them nil
// rather than half-filled.
type webhookPayload struct {
	Action      string      `json:"action"`
	PullRequest *ghPullReq  `json:"pull_request"`
	Review      *ghReview   `json:"review"`
	Comment     *ghComment  `json:"comment"`
	CheckRun    *ghCheckRun `json:"check_run"`
	WorkflowRun *ghWorkflow `json:"workflow_run"`
	Issue       *ghIssue    `json:"issue"`
	Repository  *ghRepo     `json:"repository"`
	Sender      *ghUser     `json:"sender"`

	// Push payloads are flat: the commit and ref sit at the top level
	// and there is no action.
	Ref        string    `json:"ref"`
	After      string    `json:"after"`
	HeadCommit *ghCommit `json:"head_commit"`
}

type ghPullReq struct {
	Number    int64     `json:"number"`
	Merged    bool      `json:"merged"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Head      *ghRef    `json:"head"`
	Base      *ghRef    `json:"base"`
	User      *ghUser   `json:"user"`

	Association string `json:"author_association"`
}

type ghRef struct {
	SHA  string  `json:"sha"`
	Ref  string  `json:"ref"`
	Repo *ghRepo `json:"repo"`
}

type ghReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	SubmittedAt time.Time `json:"submitted_at"`
	User        *ghUser   `json:"user"`
	Association string    `json:"author_association"`
}

type ghComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	User      *ghUser   `json:"user"`

	Association string `json:"author_association"`
}

type ghCheckRun struct {
	ID          int64         `json:"id"`
	Name        string        `json:"name"`
	Conclusion  string        `json:"conclusion"`
	HeadSHA     string        `json:"head_sha"`
	HTMLURL     string        `json:"html_url"`
	CompletedAt time.Time     `json:"completed_at"`
	CheckSuite  *ghCheckSuite `json:"check_suite"`

	PullRequests []ghPRRef `json:"pull_requests"`
}

type ghPRRef struct {
	URL    string `json:"url"` // the API's: .../repos/<owner>/<name>/pulls/<number>
	Number int64  `json:"number"`
}

type ghCheckSuite struct {
	HeadBranch string `json:"head_branch"`
}

type ghWorkflow struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Conclusion   string    `json:"conclusion"`
	HeadBranch   string    `json:"head_branch"`
	HeadSHA      string    `json:"head_sha"`
	HTMLURL      string    `json:"html_url"`
	RunStartedAt time.Time `json:"run_started_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	HeadRepo     *ghRepo   `json:"head_repository"`
}

type ghIssue struct {
	Number      int64     `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	PullRequest *ghPRLink `json:"pull_request"`
	User        *ghUser   `json:"user"`
	Association string    `json:"author_association"`
}

// ghPRLink marks an issue that is really a pull request; GitHub nests an
// object with a url under issue.pull_request for those.
type ghPRLink struct {
	URL string `json:"url"`
}

type ghRepo struct {
	FullName string  `json:"full_name"`
	Name     string  `json:"name"`
	Owner    *ghUser `json:"owner"`
}

type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type ghCommit struct {
	ID        string    `json:"id"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// normalize fills ev from a payload whose kind and action passed handled.
func normalize(kind, delivery string, p *webhookPayload) Event {
	ev := Event{
		Delivery: delivery,
		Kind:     kind,
		Action:   p.Action,
		Repo:     repoName(p.Repository),
		Actor:    login(p.Sender),
	}
	ev.ActorIsBot = p.Sender != nil && p.Sender.Type == "Bot"
	switch kind {
	case "pull_request":
		fillPullRequest(&ev, p.PullRequest)
	case "pull_request_review":
		fillReview(&ev, p)
	case "pull_request_review_comment":
		fillReviewComment(&ev, p)
	case "issue_comment":
		fillIssueComment(&ev, p)
	case "issues":
		fillIssue(&ev, p.Issue)
	case "check_run":
		fillCheckRun(&ev, p.CheckRun)
	case "workflow_run":
		fillWorkflowRun(&ev, p.WorkflowRun)
	case "push":
		fillPush(&ev, p)
	}
	return ev
}

func fillPullRequest(ev *Event, pr *ghPullReq) {
	if pr == nil {
		return
	}
	ev.Number = numberString(pr.Number)
	ev.PRNumber = ev.Number
	ev.Merged = pr.Merged
	ev.Title, ev.Body, ev.HTMLURL = pr.Title, pr.Body, pr.HTMLURL
	ev.Author, ev.Association = login(pr.User), pr.Association
	if pr.Head != nil {
		ev.HeadSHA, ev.Branch, ev.HeadRepo = pr.Head.SHA, pr.Head.Ref, repoName(pr.Head.Repo)
	}
	if pr.Base != nil {
		ev.BaseBranch = pr.Base.Ref
	}
	ev.Timestamp = firstTime(pr.UpdatedAt, pr.CreatedAt)
}

func fillReview(ev *Event, p *webhookPayload) {
	if p.PullRequest != nil {
		ev.PRNumber = numberString(p.PullRequest.Number)
		ev.Number = ev.PRNumber
	}
	if rev := p.Review; rev != nil {
		ev.ReviewState = rev.State
		ev.CommentID = numberString(rev.ID)
		ev.Body, ev.HTMLURL = rev.Body, rev.HTMLURL
		ev.Author, ev.Association = login(rev.User), rev.Association
		ev.Timestamp = firstTime(rev.SubmittedAt)
	}
}

func fillReviewComment(ev *Event, p *webhookPayload) {
	if p.PullRequest != nil {
		ev.PRNumber = numberString(p.PullRequest.Number)
		// On a pull request the issue number is the PR number, so
		// consumers keying on issues still find it.
		ev.IssueNumber = ev.PRNumber
	}
	if c := p.Comment; c != nil {
		ev.CommentID = numberString(c.ID)
		ev.CommentBody, ev.HTMLURL = c.Body, c.HTMLURL
		ev.Author, ev.Association = login(c.User), c.Association
		ev.Timestamp = firstTime(c.UpdatedAt, c.CreatedAt)
	}
}

func fillIssueComment(ev *Event, p *webhookPayload) {
	if iss := p.Issue; iss != nil {
		ev.IssueNumber = numberString(iss.Number)
		ev.Title, ev.Body, ev.HTMLURL = iss.Title, iss.Body, iss.HTMLURL
		if iss.PullRequest != nil {
			ev.PRNumber = ev.IssueNumber
		}
	}
	if c := p.Comment; c != nil {
		ev.CommentID = numberString(c.ID)
		ev.CommentBody = c.Body
		ev.Author, ev.Association = login(c.User), c.Association
		if c.HTMLURL != "" {
			ev.HTMLURL = c.HTMLURL
		}
		ev.Timestamp = firstTime(c.UpdatedAt, c.CreatedAt)
	}
}

func fillIssue(ev *Event, iss *ghIssue) {
	if iss == nil {
		return
	}
	ev.Number = numberString(iss.Number)
	ev.IssueNumber = ev.Number
	if iss.PullRequest != nil {
		ev.PRNumber = ev.Number
	}
	ev.Title, ev.Body, ev.HTMLURL = iss.Title, iss.Body, iss.HTMLURL
	ev.Author, ev.Association = login(iss.User), iss.Association
	ev.Timestamp = firstTime(iss.UpdatedAt, iss.CreatedAt)
}

func fillCheckRun(ev *Event, cr *ghCheckRun) {
	if cr == nil {
		return
	}
	// Action stays GitHub's own "completed"; the conclusion is the
	// useful half of the event, so it goes in Body.
	ev.Title = cr.Name
	ev.RunID = numberString(cr.ID)
	ev.Body = cr.Conclusion
	ev.HeadSHA = cr.HeadSHA
	ev.HTMLURL = cr.HTMLURL
	// The payload doesn't say which repository the branch is in, but lists
	// the commit's pull requests, and none for a fork's.
	for _, pr := range cr.PullRequests {
		if strings.HasSuffix(strings.ToLower(pr.URL), "/repos/"+ev.Repo+"/pulls/"+numberString(pr.Number)) {
			ev.PRNumber = numberString(pr.Number)
			break
		}
	}
	if cr.CheckSuite != nil {
		ev.Branch = cr.CheckSuite.HeadBranch
	}
	ev.Timestamp = firstTime(cr.CompletedAt)
}

func fillWorkflowRun(ev *Event, wr *ghWorkflow) {
	if wr == nil {
		return
	}
	ev.Title = wr.Name
	ev.RunID = numberString(wr.ID)
	ev.Body = wr.Conclusion
	ev.HeadSHA = wr.HeadSHA
	ev.Branch, ev.HeadRepo = wr.HeadBranch, repoName(wr.HeadRepo)
	ev.HTMLURL = wr.HTMLURL
	ev.Timestamp = firstTime(wr.UpdatedAt, wr.RunStartedAt)
}

func fillPush(ev *Event, p *webhookPayload) {
	ev.Branch, ev.HeadRepo = strings.TrimPrefix(p.Ref, "refs/heads/"), ev.Repo
	ev.HeadSHA = p.After
	if p.HeadCommit == nil {
		return
	}
	if ev.HeadSHA == "" {
		ev.HeadSHA = p.HeadCommit.ID
	}
	ev.Body = p.HeadCommit.Message
	ev.Timestamp = firstTime(p.HeadCommit.Timestamp)
}

// repoName returns "owner/name" lowercased, so the AllowedRepos filter is
// case-insensitive in both directions. full_name is normally present; the
// owner/name fallback covers payloads that omit it.
func repoName(r *ghRepo) string {
	if r == nil {
		return ""
	}
	if r.FullName != "" {
		return strings.ToLower(r.FullName)
	}
	if r.Owner != nil && r.Name != "" {
		return strings.ToLower(r.Owner.Login + "/" + r.Name)
	}
	return ""
}

func login(u *ghUser) string {
	if u == nil {
		return ""
	}
	return u.Login
}

// numberString renders a GitHub id or number, or "" when the payload carried
// none (zero is not a GitHub number).
func numberString(n int64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// firstTime returns the first non-zero timestamp, so an event carries the
// most specific one its payload offers and stays zero when it offers none.
func firstTime(ts ...time.Time) time.Time {
	for _, t := range ts {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}
