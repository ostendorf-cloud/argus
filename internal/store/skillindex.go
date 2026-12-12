package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SkillIndexRow is what a brief shows of one skill: no text of the skill itself.
type SkillIndexRow struct {
	Name        string
	Description string
	Tags        []string
	Paths       []string
}

// RepoSkillIndex returns the skills of a repository that can be used, by name. A skill with
// a problem is left out. A repository of another workspace has none.
func (s *Store) RepoSkillIndex(ctx context.Context, repositoryID string) ([]SkillIndexRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, description, tags, paths
		FROM repo_skill WHERE repository_id = $1 AND workspace_id = $2 AND problem = '' ORDER BY name`,
		repositoryID, s.workspaceID)
	out, err := collect(rows, err, scanSkillIndexRow)
	if err != nil {
		return nil, fmt.Errorf("list the skill index of repository %s: %w", repositoryID, err)
	}
	return out, nil
}

// ActiveSkillIndex returns the skills of the active configuration state for a job of the
// repository, by name: the global skills and the skills that belong to that repository. The
// repository is matched without regard to case, and a skill of another repository is never
// returned. It is empty when no state is active.
func (s *Store) ActiveSkillIndex(ctx context.Context, repository string) ([]SkillIndexRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT k.name, k.description, k.tags, k.paths
		FROM config_repo r
		JOIN config_skill k ON k.workspace_id = r.workspace_id AND k.state_id = r.active_state_id
		WHERE r.workspace_id = $1 AND (k.repository = '' OR k.repository = lower($2)) ORDER BY k.name`,
		s.workspaceID, repository)
	out, err := collect(rows, err, scanSkillIndexRow)
	if err != nil {
		return nil, fmt.Errorf("list the skill index of the active configuration: %w", err)
	}
	return out, nil
}

// takenSkillNames selects the skill names that a new global skill may not take, in the
// column name. A name counts as taken when it is in the active configuration state, in the
// newest valid state that was read, or in a skill file of an open work item. A skill that was
// merged into the configuration repository is not active before the owner activates its state.
const takenSkillNames = `
	SELECT k.name FROM config_skill k
	WHERE k.workspace_id = $1 AND k.state_id IN (
		(SELECT active_state_id FROM config_repo WHERE workspace_id = $1),
		(SELECT id FROM config_state WHERE workspace_id = $1 AND valid ORDER BY fetched_at DESC, id LIMIT 1))
	UNION
	SELECT f.slug FROM work_item_file f
	JOIN work_item w ON w.id = f.work_item_id AND w.workspace_id = f.workspace_id
	WHERE f.workspace_id = $1 AND f.kind = 'skill' AND f.state <> 'dropped'
		AND w.deleted_at IS NULL AND w.phase NOT IN ('done', 'cancelled')`

// ActiveSkillNames returns the names that a new global skill may not take: every skill of the
// active configuration state in any scope (the global skills and the skills kept for each
// repository), the skills of the newest valid state that is not active yet, and the skill files
// of open work items. Skill names are unique across all of them. It is empty when there are none.
func (s *Store) ActiveSkillNames(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT name FROM (`+takenSkillNames+`) t ORDER BY name`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var n string
		return n, row.Scan(&n)
	})
	if err != nil {
		return nil, fmt.Errorf("list the skill names of the active configuration: %w", err)
	}
	return out, nil
}

func scanSkillIndexRow(row pgx.Row) (SkillIndexRow, error) {
	var k SkillIndexRow
	err := row.Scan(&k.Name, &k.Description, &k.Tags, &k.Paths)
	return k, err
}
