package triggers

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
)

type History interface {
	Head(context.Context, *config.Repo) (string, error)
	Changes(ctx context.Context, repo *config.Repo, base, head string) ([]Change, error)
}

type Change struct {
	PR     int
	Branch string
	Lines  int
	Merge  bool
}

type GitHistory struct{ Git *gitx.Git }

// Head asks origin for its actual default branch. Fetching by object ID keeps
// FETCH_HEAD, tracking branches and the user's current checkout untouched.
func (g GitHistory) Head(ctx context.Context, r *config.Repo) (string, error) {
	out, err := g.Git.Run(ctx, r.Path, "ls-remote", "--exit-code", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	sha, _, ok := strings.Cut(out, "\t")
	if !ok || !objectID.MatchString(sha) {
		return "", errors.New("invalid origin HEAD")
	}
	if _, err = g.Git.Run(ctx, r.Path, "cat-file", "-e", sha+"^{commit}"); err != nil {
		_, err = g.Git.Run(ctx, r.Path, "fetch", "--no-tags", "--no-write-fetch-head", "origin", sha)
	}
	return sha, err
}

var (
	objectID      = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
	mergeSubject  = regexp.MustCompile(`^Merge pull request #([0-9]+) from (?:[^/]+/)?(.+)$`)
	squashSubject = regexp.MustCompile(`\(#([0-9]+)\)$`)
)

func (g GitHistory) Changes(ctx context.Context, r *config.Repo, base, head string) ([]Change, error) {
	if base == head {
		return nil, nil
	}
	if !objectID.MatchString(base) || !objectID.MatchString(head) {
		return nil, errors.New("invalid trigger revision")
	}
	out, err := g.Git.Run(ctx, r.Path, "log", "--first-parent", "--diff-merges=first-parent", "--no-ext-diff", "--no-textconv", "--numstat", "--format=%x00%P%x00%s", base+".."+head, "--")
	if err != nil {
		return nil, err
	}
	// Without -z Git quotes filenames containing newlines. NUL separates
	// the parent list and subject even for empty commits.
	fields := strings.Split(out, "\x00")
	var changes []Change
	var parent string
	for i := 1; i+1 < len(fields); i += 2 {
		var merge bool
		parent, _, merge = strings.Cut(fields[i], " ")
		changes = append(changes, parseChange(fields[i+1], merge))
	}
	if parent != base {
		return nil, errors.New("trigger baseline no longer on the default branch's first-parent history")
	}
	return changes, nil
}

func parseChange(entry string, merge bool) Change {
	subject, stats, _ := strings.Cut(entry, "\n")
	c := Change{Merge: merge}
	if m := mergeSubject.FindStringSubmatch(subject); m != nil {
		c.PR, _ = strconv.Atoi(m[1])
		c.Branch = m[2]
	} else if m := squashSubject.FindStringSubmatch(subject); m != nil {
		c.PR, _ = strconv.Atoi(m[1])
	}
	for line := range strings.SplitSeq(stats, "\n") {
		adds, rest, _ := strings.Cut(line, "\t")
		dels, _, _ := strings.Cut(rest, "\t")
		// Binary files have "-" for both figures.
		a, _ := strconv.Atoi(adds)
		d, _ := strconv.Atoi(dels)
		c.Lines += a + d
	}
	return c
}
