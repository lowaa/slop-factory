package state

import (
	"context"
	"fmt"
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
	// Body writes the note about those of Items that are new.
	Body func(fresh []GitHubItem) string
}

type githubWatchRow struct {
	bun.BaseModel `bun:"table:github_watches"`

	Project string `bun:"project,pk"`
	Repo    string `bun:"repo"`
	Since   int64  `bun:"since"`
}

type githubSeenRow struct {
	bun.BaseModel `bun:"table:github_seen"`

	Project   string `bun:"project,pk"`
	Item      string `bun:"item,pk"`
	WrittenAt int64  `bun:"written_at"`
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
func (g *GitHubWatches) Since(ctx context.Context, w GitHubWatch, now time.Time) (time.Time, error) {
	row := &githubWatchRow{Project: w.Project, Repo: w.Repo, Since: ms.Encode(now)}
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := tx.NewInsert().Model(row).On("CONFLICT (project) DO UPDATE").Set("repo = EXCLUDED.repo").Exec(ctx); err != nil {
			return err
		}
		return tx.NewSelect().Model(row).WherePK().Scan(ctx)
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("state: reading the watch of %s: %w", w.Project, err)
	}
	return ms.Decode(row.Since), nil
}

// Tell puts news in the user's inbox, each item once, and moves project's
// watch on to since: in one write, so that a daemon stopped at any point
// neither repeats an item nor loses one. It returns the notes.
func (g *GitHubWatches) Tell(ctx context.Context, project string, news []GitHubNews, since time.Time) ([]string, error) {
	var told []string
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		for i := range news {
			note, err := g.tell(ctx, tx, project, &news[i])
			if err != nil {
				return err
			}
			if note != "" {
				told = append(told, note)
			}
		}
		if _, err := tx.NewUpdate().Model((*githubWatchRow)(nil)).Set("since = ?", ms.Encode(since)).Where("project = ?", project).Exec(ctx); err != nil {
			return err
		}
		// Older ones are told from new ones by their time.
		_, err := tx.NewDelete().Model((*githubSeenRow)(nil)).Where("project = ? AND written_at < ?", project, ms.Encode(since)).Exec(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("state: telling the user of %s: %w", project, err)
	}
	return told, nil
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
	note := n.Body(fresh)
	_, err := g.messages.insert(ctx, tx, &NewMessage{From: UserParty, To: UserParty, Kind: KindSystem, Body: note})
	return note, err
}
