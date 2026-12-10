package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// EarlierWorkMinRank is the lowest rank that makes finished work count as similar. The rank
// is ts_rank with normalisation 32, so it lies between 0 and 1. A match of one word of the
// title weighs about 0.10 to 0.13, a match of one word of the description only about 0.01
// to 0.02. The minimum lies between them, so work counts that shares a word with its title
// and a lone word of the description does not. TestEarlierWorkRank holds the examples.
const EarlierWorkMinRank = 0.05

// EarlierWorkLimit is the most items SimilarWork returns.
const EarlierWorkLimit = 5

// EarlierWork is one finished work item that resembles the one being planned.
type EarlierWork struct {
	ID             string
	Title          string
	RepositoryName string
	PRNumber       int
	// Summary is the summary the plan wrote for the slice, empty for an item without one.
	Summary string
	// Excerpt is the start of the description, for an item without a summary.
	Excerpt string
	DoneAt  time.Time
	Rank    float64
}

// SimilarWork returns the finished work items of the workspace that match query, best first,
// at most limit. query is a tsquery text such as "passkey | login", see the server. An item
// counts when it is done with a pull request and its repository was not removed. The item
// itself, its parent and its children are left out. A better rank comes first, then the newer
// item.
func (s *Store) SimilarWork(ctx context.Context, itemID, query string, minRank float64, limit int) ([]EarlierWork, error) {
	if query == "" {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		WITH q AS (SELECT to_tsquery('simple', $3) AS tsq),
		self AS (SELECT id, COALESCE(parent_id, '') AS parent_id FROM work_item WHERE id = $2 AND workspace_id = $1)
		SELECT * FROM (
			SELECT w.id, w.title, r.name, w.pr_number, w.summary, left(w.body, 400), w.created_at,
				ts_rank(w.search, q.tsq, 32) AS rank
			FROM work_item w
			JOIN repository r ON r.id = w.repository_id AND r.workspace_id = w.workspace_id AND r.removed_at IS NULL
			CROSS JOIN q
			WHERE w.workspace_id = $1 AND w.phase = 'done' AND w.pr_number > 0 AND w.deleted_at IS NULL
				AND w.search @@ q.tsq
				AND w.id <> $2
				AND COALESCE(w.parent_id, '') <> $2
				AND w.id NOT IN (SELECT parent_id FROM self WHERE parent_id <> '')
		) x
		WHERE rank >= $4
		ORDER BY rank DESC, created_at DESC, id
		LIMIT $5`, s.workspaceID, itemID, query, minRank, limit)
	out, err := collect(rows, err, func(row pgx.Row) (EarlierWork, error) {
		var e EarlierWork
		err := row.Scan(&e.ID, &e.Title, &e.RepositoryName, &e.PRNumber, &e.Summary, &e.Excerpt, &e.DoneAt, &e.Rank)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("search earlier work for %s: %w", itemID, err)
	}
	return out, nil
}
