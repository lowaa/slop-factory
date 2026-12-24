package agents

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// verifyParentIssue checks every pull request a child ticket is submitting
// links its parent epic's GitHub issue with "Part of", without closing it.
// GitHub parses a closing keyword anywhere in the body, even a negated one,
// into closingIssuesReferences, which would auto-close the epic.
func (m *Manager) verifyParentIssue(ctx context.Context, t *tickets.Ticket, prs []tickets.PullRequest) error {
	if len(prs) == 0 {
		return nil
	}
	issue, err := m.parentIssue(ctx, t)
	if err != nil {
		return fmt.Errorf("checking the parent issue of ticket %s: %w", t.ID, err)
	}
	if issue == "" {
		return nil
	}
	project, number, ok := splitIssueRef(issue)
	if !ok {
		return fmt.Errorf("parent epic issue %q of ticket %s isn't in owner/repo#number form", issue, t.ID)
	}
	for _, pr := range prs {
		rv, err := m.opts.Reviews.PullRequest(ctx, t.ID, pr.ID)
		if err != nil {
			return fmt.Errorf("reading pull request %s to verify it links parent epic issue %s: %w", pr.ID, issue, err)
		}
		if rv == nil {
			return fmt.Errorf("could not read pull request %s to verify it links parent epic issue %s: add \"Part of #%d\" (or \"Part of %s\") to the PR body and remove any closing keyword next to it, then retry", pr.ID, issue, number, issue)
		}
		if closesIssue(rv.ClosingIssuesReferences, project, number) {
			return fmt.Errorf("pull request %s closes parent epic issue %s: remove any closing keyword next to it (GitHub treats negated wording as closing too) and use \"Part of #%d\" (or \"Part of %s\") in the PR body", pr.ID, issue, number, issue)
		}
		if !bodyLinksParentIssue(rv.Body, project, number) {
			return fmt.Errorf("pull request %s must link parent epic issue %s without closing it: add \"Part of #%d\" (or \"Part of %s\") to the PR body and remove any closing keyword next to it", pr.ID, issue, number, issue)
		}
	}
	return nil
}

func splitIssueRef(issue string) (string, int, bool) {
	i := strings.LastIndex(issue, "#")
	if i <= 0 || i == len(issue)-1 {
		return "", 0, false
	}
	n, err := strconv.Atoi(issue[i+1:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return issue[:i], n, true
}

func closesIssue(refs []forge.IssueRef, project string, number int) bool {
	for _, ref := range refs {
		if ref.Number == number && (ref.Project == "" || strings.EqualFold(ref.Project, project)) {
			return true
		}
	}
	return false
}

func bodyLinksParentIssue(body, project string, number int) bool {
	pattern := `(?i)\bpart\s+of\s+(?:` + regexp.QuoteMeta(project) + `)?#` + strconv.Itoa(number) + `\b`
	return regexp.MustCompile(pattern).MatchString(body)
}
