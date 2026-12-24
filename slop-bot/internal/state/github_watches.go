package state

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// GitHubItem is something written on GitHub.
type GitHubItem struct {
	// Key is its kind and GitHub's id.
	Key     string
	Written time.Time
}

// GitHubNews is a note for the user's inbox on items of one project.
type GitHubNews struct {
	Items []GitHubItem
	// Note writes the note about those of Items that are new.
	Note func(fresh []GitHubItem) *GitHubNote
}

// GitHubNote is what the user is told.
type GitHubNote struct {
	Body  string
	Links []MessageLink
	// QuotesStrangers is Message.QuotesStrangers.
	QuotesStrangers bool
}

// GitHubLook is what one look at a project found.
type GitHubLook struct {
	Project string
	News    []GitHubNews
	// Since is where the next look reads from.
	Since time.Time
	// Heads are the open pull requests' head commits, by number: all of
	// them, as those not here are forgotten.
	Heads map[int]string
}

// GitHubFrom is where to read a project from.
type GitHubFrom struct {
	// Since is the time after which it may hold something not yet told.
	Since time.Time
	// Widened is when the watch began telling of new issues, pull requests,
	// their events and commits, the kinds added after comments.
	Widened time.Time
	Heard   GitHubHeard
}

// GitHubHeard is how a project's webhook has done. A time is zero for never.
type GitHubHeard struct {
	// Delivered is when its last delivery about something watched came.
	Delivered time.Time
	// Missed is when a poll last found what no delivery had announced.
	Missed time.Time
}

type githubWatchRow struct {
	bun.BaseModel `bun:"table:github_watches"`

	Project string `bun:"project,pk"`
	Repo    string `bun:"repo"`
	Since   int64  `bun:"since"`
	Widened int64  `bun:"widened"`

	DeliveredAt int64 `bun:"delivered_at"`
	MissedAt    int64 `bun:"missed_at"`
}

type githubHeadRow struct {
	bun.BaseModel `bun:"table:github_heads"`

	Project string `bun:"project,pk"`
	Number  int    `bun:"number,pk"`
	SHA     string `bun:"sha"`
}

type githubSeenRow struct {
	bun.BaseModel `bun:"table:github_seen"`

	Project   string `bun:"project,pk"`
	Item      string `bun:"item,pk"`
	WrittenAt int64  `bun:"written_at"`
}

func (r *githubWatchRow) heard() GitHubHeard {
	return GitHubHeard{Delivered: timeOrNever(r.DeliveredAt), Missed: timeOrNever(r.MissedAt)}
}

func timeOrNever(at int64) time.Time {
	if at == 0 {
		return time.Time{}
	}
	return ms.Decode(at)
}

func neverOrTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return ms.Encode(t)
}

// GitHubWatches keeps how far each watched project has been read.
type GitHubWatches struct {
	db       *sqlitex.DB
	messages *Messages
}

// GitHubWatch is a project that is watched, as the config's repo of that name.
type GitHubWatch struct {
	Repo string
	// Project is blank when it can't be told for now.
	Project string
}

// Keep forgets every watch but these: one turned on again later starts
// afresh, not with all that was written meanwhile.
func (g *GitHubWatches) Keep(ctx context.Context, watches []GitHubWatch) error {
	var projects, repos []string
	for _, w := range watches {
		if w.Project == "" {
			repos = append(repos, w.Repo)
		} else {
			projects = append(projects, w.Project)
		}
	}
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		q := tx.NewDelete().Model((*githubWatchRow)(nil)).Where("1 = 1")
		if len(projects) > 0 {
			q = q.Where("project NOT IN (?)", bun.List(projects))
		}
		if len(repos) > 0 {
			q = q.Where("repo NOT IN (?)", bun.List(repos))
		}
		_, err := q.Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: forgetting GitHub watches: %w", err)
	}
	return nil
}

// Since is where to read w's project from: now, when it wasn't watched before.
// A watch from before the widening is widened now.
func (g *GitHubWatches) Since(ctx context.Context, w GitHubWatch, now time.Time) (*GitHubFrom, error) {
	at := ms.Encode(now)
	row := &githubWatchRow{Project: w.Project, Repo: w.Repo, Since: at, Widened: at}
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewInsert().Model(row).On("CONFLICT (project) DO UPDATE").Set("repo = EXCLUDED.repo").
			Set("widened = CASE WHEN github_watch_row.widened = 0 THEN EXCLUDED.widened ELSE github_watch_row.widened END").Exec(ctx)
		if err != nil {
			return err
		}
		return tx.NewSelect().Model(row).WherePK().Scan(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("state: reading the watch of %s: %w", w.Project, err)
	}
	return &GitHubFrom{Since: ms.Decode(row.Since), Widened: ms.Decode(row.Widened), Heard: row.heard()}, nil
}

// Heard keeps how project's webhook has done.
func (g *GitHubWatches) Heard(ctx context.Context, project string, h *GitHubHeard) error {
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewUpdate().Model((*githubWatchRow)(nil)).Set("delivered_at = ?", neverOrTime(h.Delivered)).
			Set("missed_at = ?", neverOrTime(h.Missed)).Where("project = ?", project).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: keeping how %s is heard: %w", project, err)
	}
	return nil
}

// ReadGitHubHeard is how each watched repo's webhook has done, by the repo's
// name, from the state database at path, which it neither creates nor
// migrates. A repo not read yet isn't in it.
func ReadGitHubHeard(ctx context.Context, path string) (map[string]GitHubHeard, error) {
	out := map[string]GitHubHeard{}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	err := sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		var rows []githubWatchRow
		if err := q.NewSelect().Model(&rows).Scan(ctx); err != nil {
			return err
		}
		for i := range rows {
			out[rows[i].Repo] = rows[i].heard()
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("state: reading how GitHub repos are heard: %w", err)
	}
	return out, nil
}

// Heads are project's open pull requests' heads, as the last look found
// them.
func (g *GitHubWatches) Heads(ctx context.Context, project string) (map[int]string, error) {
	var rows []githubHeadRow
	if err := g.db.Reader().NewSelect().Model(&rows).Where("project = ?", project).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading the pull requests' heads of %s: %w", project, err)
	}
	out := make(map[int]string, len(rows))
	for _, r := range rows {
		out[r.Number] = r.SHA
	}
	return out, nil
}

// Tell puts a look's news in the user's inbox, each item once, and moves
// its project's watch on: in one write, so that a daemon stopped at any
// point neither repeats an item nor loses one. It returns the notes.
func (g *GitHubWatches) Tell(ctx context.Context, look *GitHubLook) ([]string, error) {
	project := look.Project
	var told []string
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		for i := range look.News {
			note, err := g.tell(ctx, tx, project, &look.News[i])
			if err != nil {
				return err
			}
			if note != "" {
				told = append(told, note)
			}
		}
		since := ms.Encode(look.Since)
		if _, err := tx.NewUpdate().Model((*githubWatchRow)(nil)).Set("since = ?", since).Where("project = ?", project).Exec(ctx); err != nil {
			return err
		}
		// Older ones are told from new ones by their time.
		if _, err := tx.NewDelete().Model((*githubSeenRow)(nil)).Where("project = ? AND written_at < ?", project, since).Exec(ctx); err != nil {
			return err
		}
		return g.keepHeads(ctx, tx, project, look.Heads)
	})
	if err != nil {
		return nil, fmt.Errorf("state: telling the user of %s: %w", project, err)
	}
	return told, nil
}

func (g *GitHubWatches) keepHeads(ctx context.Context, tx *sqlitex.Tx, project string, heads map[int]string) error {
	if _, err := tx.NewDelete().Model((*githubHeadRow)(nil)).Where("project = ?", project).Exec(ctx); err != nil {
		return err
	}
	if len(heads) == 0 {
		return nil
	}
	rows := make([]githubHeadRow, 0, len(heads))
	for n, sha := range heads {
		rows = append(rows, githubHeadRow{Project: project, Number: n, SHA: sha})
	}
	_, err := tx.NewInsert().Model(&rows).Exec(ctx)
	return err
}

func (g *GitHubWatches) tell(ctx context.Context, tx *sqlitex.Tx, project string, n *GitHubNews) (string, error) {
	var fresh []GitHubItem
	for _, item := range n.Items {
		res, err := tx.NewInsert().Model(&githubSeenRow{Project: project, Item: item.Key, WrittenAt: ms.Encode(item.Written)}).
			On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return "", err
		}
		if rows, err := res.RowsAffected(); err != nil {
			return "", err
		} else if rows > 0 {
			fresh = append(fresh, item)
		}
	}
	if len(fresh) == 0 {
		return "", nil
	}
	note := n.Note(fresh)
	_, err := g.messages.insert(ctx, tx, &NewMessage{From: UserParty, To: UserParty, Kind: KindSystem, Body: note.Body, Links: note.Links, QuotesStrangers: note.QuotesStrangers})
	return note.Body, err
}
