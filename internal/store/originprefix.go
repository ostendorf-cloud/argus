package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// OpenOriginsWithPrefix returns the origins of the open work items of the repository that start
// with the prefix, one entry per item.
func (s *Store) OpenOriginsWithPrefix(ctx context.Context, repositoryID, prefix string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT origin FROM work_item
		WHERE workspace_id = $1 AND repository_id = $2 AND left(origin, length($3::text)) = $3::text
			AND deleted_at IS NULL AND phase NOT IN ('done', 'cancelled') ORDER BY origin`,
		s.workspaceID, repositoryID, prefix)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var o string
		err := row.Scan(&o)
		return o, err
	})
	if err != nil {
		return nil, fmt.Errorf("list open work items with origin prefix %s: %w", prefix, err)
	}
	return out, nil
}
