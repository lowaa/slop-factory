package githubhook

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// FromMember reports whether the event's text was written by someone the
// repository's owner let in: an owner, member or collaborator. Anyone at all
// can comment on a public repository.
func (e *Event) FromMember() bool {
	return slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, e.Association)
}

// Subject is the number of the issue or pull request the event is about, or
// "" for one about a branch alone.
func (e *Event) Subject() string {
	for _, n := range []string{e.PRNumber, e.IssueNumber, e.Number} {
		if n != "" {
			return n
		}
	}
	return ""
}

// IsPull reports whether raw is the URL of exactly the pull request the event
// is about: the same owner, repository and number.
func (e *Event) IsPull(raw string) bool {
	repo, number, ok := parsePull(raw)
	return ok && e.PRNumber != "" && number == e.PRNumber && strings.EqualFold(repo, e.Repo)
}

// OnBranch reports whether the event is about branch of its own repository.
// It isn't when the payload doesn't say whose branch it is: anyone can name a
// fork's branch as they like.
func (e *Event) OnBranch(branch string) bool {
	return branch != "" && e.Branch == branch && e.HeadRepo != "" && e.HeadRepo == e.Repo
}

// PullKey identifies a pull request URL or page by its host, repository and
// number, lower-cased, so different spellings of the same PR compare equal.
func PullKey(raw string) (string, bool) {
	repo, number, ok := parsePull(raw)
	if !ok {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	return strings.ToLower(u.Host) + "/" + strings.ToLower(repo) + "#" + number, true
}

// parsePull takes https://<host>/<owner>/<name>/pull/<number> apart. A page
// below the pull request (/files), a query and a fragment are the same one.
func parsePull(raw string) (repo, number string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "pull" {
		return "", "", false
	}
	return parts[0] + "/" + parts[1], parts[3], true
}

// Marker is what an agent ends its GitHub comments and reviews with, so
// slop-bot can tell them from its user's: both are usually posted by one
// login. GitHub doesn't show an HTML comment.
func Marker(agent ident.AgentID) string { return "<!-- slop-bot:" + string(agent) + " -->" }

var markerAtEnd = regexp.MustCompile(`<!-- slop-bot:([A-Za-z0-9._~:-]+) -->$`)

// MarkedBy is the agent whose Marker text ends with, or "". A quoted last
// line isn't the author's own: a person may quote an agent's comment, marker
// and all.
func MarkedBy(text string) ident.AgentID {
	text = strings.TrimSpace(text)
	last := text[strings.LastIndex(text, "\n")+1:]
	if m := markerAtEnd.FindStringSubmatch(last); m != nil && !strings.HasPrefix(last, ">") {
		return ident.AgentID(m[1])
	}
	return ""
}
