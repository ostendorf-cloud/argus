package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// KnowledgeSearchLimit is the most rows ListKnowledge returns.
const KnowledgeSearchLimit = 200

// ErrOriginOpen means an open work item with the same origin exists in the repository.
var ErrOriginOpen = errors.New("an open work item with this origin exists")

// RepoKnowledge is what the index holds about the agent files of one repository.
type RepoKnowledge struct {
	RepositoryID  string
	HeadSHA       string
	TreeETag      string
	HasAgentsMD   bool
	HasClaudeMD   bool
	HasSkillsLink bool
	// AgentsMDLink and ClaudeMDLink say that the file exists as a link.
	AgentsMDLink  bool
	ClaudeMDLink  bool
	ConceptBlob   string
	ConceptText   string
	DecisionBlobs map[string]string
	Note          string
	// RefreshedAt is nil for a repository that was never read.
	RefreshedAt *time.Time
	Error       string
	// SkillCount and ProblemCount count the indexed skills and those with a problem.
	SkillCount   int
	ProblemCount int
}

// RepoSkill is one skill of a repository. Name is the name of its directory.
type RepoSkill struct {
	Name        string
	Path        string
	BlobSHA     string
	DirSig      string
	Description string
	// Metadata is the JSON object of the metadata.
	Metadata  json.RawMessage
	Tags      []string
	Paths     []string
	CIJob     string
	Body      string
	FileCount int
	Bytes     int
	// Problem is empty for a skill that can be used.
	Problem string
}

// RepoKnowledgeWrite is the outcome of one good read of a repository.
type RepoKnowledgeWrite struct {
	HeadSHA       string
	TreeETag      string
	HasAgentsMD   bool
	HasClaudeMD   bool
	HasSkillsLink bool
	AgentsMDLink  bool
	ClaudeMDLink  bool
	ConceptBlob   string
	ConceptText   string
	DecisionBlobs map[string]string
	Note          string
	At            time.Time
}

// RepoCheck is the outcome of a read that changed nothing: a 304, or a failure.
type RepoCheck struct {
	At time.Time
	// Err is the reason of a failed read, empty after a good one.
	Err string
}

// GetRepoKnowledge returns the index row of a repository, or the zero value with only the id
// set when the repository was never read. A repository that does not exist gets ErrNotFound.
func (s *Store) GetRepoKnowledge(ctx context.Context, repositoryID string) (RepoKnowledge, error) {
	all, err := s.repoKnowledgeRows(ctx, repositoryID)
	if err != nil {
		return RepoKnowledge{}, err
	}
	k, ok := all[repositoryID]
	if !ok {
		return RepoKnowledge{}, fmt.Errorf("get repository knowledge of %s: %w", repositoryID, ErrNotFound)
	}
	return k, nil
}

// ListRepoKnowledge returns the index rows of every repository of the workspace by id. A
// repository that was never read has a row with a nil RefreshedAt.
func (s *Store) ListRepoKnowledge(ctx context.Context) (map[string]RepoKnowledge, error) {
	return s.repoKnowledgeRows(ctx, "")
}

func (s *Store) repoKnowledgeRows(ctx context.Context, only string) (map[string]RepoKnowledge, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, COALESCE(k.head_sha, ''), COALESCE(k.tree_etag, ''),
			COALESCE(k.has_agents_md, false), COALESCE(k.has_claude_md, false), COALESCE(k.has_skills_link, false),
			COALESCE(k.agents_md_link, false), COALESCE(k.claude_md_link, false),
			COALESCE(k.concept_blob, ''), COALESCE(k.concept_text, ''), COALESCE(k.decision_blobs, '{}'::jsonb),
			COALESCE(k.note, ''), k.refreshed_at, COALESCE(k.error, ''),
			(SELECT count(*) FROM repo_skill s WHERE s.repository_id = r.id AND s.workspace_id = r.workspace_id),
			(SELECT count(*) FROM repo_skill s WHERE s.repository_id = r.id AND s.workspace_id = r.workspace_id AND s.problem <> '')
		FROM repository r LEFT JOIN repo_knowledge k ON k.repository_id = r.id AND k.workspace_id = r.workspace_id
		WHERE r.workspace_id = $1 AND r.removed_at IS NULL AND ($2 = '' OR r.id = $2)`, s.workspaceID, only)
	list, err := collect(rows, err, func(row pgx.Row) (RepoKnowledge, error) {
		var k RepoKnowledge
		var blobs []byte
		err := row.Scan(&k.RepositoryID, &k.HeadSHA, &k.TreeETag, &k.HasAgentsMD, &k.HasClaudeMD, &k.HasSkillsLink,
			&k.AgentsMDLink, &k.ClaudeMDLink, &k.ConceptBlob, &k.ConceptText, &blobs, &k.Note, &k.RefreshedAt, &k.Error, &k.SkillCount, &k.ProblemCount)
		if err != nil {
			return k, err
		}
		k.RefreshedAt = utcPtr(k.RefreshedAt)
		k.DecisionBlobs = map[string]string{}
		if len(blobs) > 0 {
			// A bad column is not worth failing the page.
			_ = json.Unmarshal(blobs, &k.DecisionBlobs)
		}
		return k, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read repository knowledge: %w", err)
	}
	out := make(map[string]RepoKnowledge, len(list))
	for _, k := range list {
		out[k.RepositoryID] = k
	}
	return out, nil
}

// RepoSkills returns the skills of a repository by name. A repository of another workspace
// has none.
func (s *Store) RepoSkills(ctx context.Context, repositoryID string) ([]RepoSkill, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, path, blob_sha, dir_sig, description, metadata, tags, paths, ci_job,
			body, file_count, bytes, problem
		FROM repo_skill WHERE repository_id = $1 AND workspace_id = $2 ORDER BY name`, repositoryID, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (RepoSkill, error) {
		var k RepoSkill
		err := row.Scan(&k.Name, &k.Path, &k.BlobSHA, &k.DirSig, &k.Description, &k.Metadata, &k.Tags, &k.Paths, &k.CIJob,
			&k.Body, &k.FileCount, &k.Bytes, &k.Problem)
		return k, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the skills of repository %s: %w", repositoryID, err)
	}
	return out, nil
}

// ReplaceRepoKnowledge stores the outcome of a good read: the index row, the full set of
// skills and the full set of decision record files. Skills and records that are not in the
// sets go. The repository must exist in the workspace.
func (s *Store) ReplaceRepoKnowledge(ctx context.Context, repositoryID string, w RepoKnowledgeWrite, skills []RepoSkill, records []RecordWrite) error {
	blobs := w.DecisionBlobs
	if blobs == nil {
		blobs = map[string]string{}
	}
	raw, err := json.Marshal(blobs)
	if err != nil {
		return err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM repository WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR SHARE`,
			repositoryID, s.workspaceID).Scan(&locked); err != nil {
			return notFound(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO repo_knowledge (workspace_id, repository_id, head_sha, tree_etag, has_agents_md,
				has_claude_md, has_skills_link, agents_md_link, claude_md_link, concept_blob, concept_text, decision_blobs, note,
				refreshed_at, error)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13, $14, '')
			ON CONFLICT (repository_id) DO UPDATE SET head_sha = EXCLUDED.head_sha, tree_etag = EXCLUDED.tree_etag,
				has_agents_md = EXCLUDED.has_agents_md, has_claude_md = EXCLUDED.has_claude_md,
				agents_md_link = EXCLUDED.agents_md_link, claude_md_link = EXCLUDED.claude_md_link,
				has_skills_link = EXCLUDED.has_skills_link, concept_blob = EXCLUDED.concept_blob,
				concept_text = EXCLUDED.concept_text, decision_blobs = EXCLUDED.decision_blobs, note = EXCLUDED.note,
				refreshed_at = EXCLUDED.refreshed_at, error = ''`,
			s.workspaceID, repositoryID, w.HeadSHA, w.TreeETag, w.HasAgentsMD, w.HasClaudeMD, w.HasSkillsLink, w.AgentsMDLink, w.ClaudeMDLink,
			w.ConceptBlob, w.ConceptText, string(raw), w.Note, w.At); err != nil {
			return err
		}
		if err := s.replaceRecordsTx(ctx, tx, repositoryID, w.HeadSHA, records); err != nil {
			return err
		}
		// A concept file that Argus attached turns written when the file of the default branch
		// has its blob.
		if w.ConceptBlob != "" {
			if _, err := tx.Exec(ctx, `UPDATE work_item_file f SET state = 'written'
				FROM work_item i
				WHERE f.workspace_id = $1 AND f.state = 'pending' AND f.kind = 'concept' AND f.blob_sha = $3
					AND i.id = f.work_item_id AND i.workspace_id = f.workspace_id AND i.repository_id = $2`,
				s.workspaceID, repositoryID, w.ConceptBlob); err != nil {
				return err
			}
		}
		names := make([]string, 0, len(skills))
		for _, k := range skills {
			names = append(names, k.Name)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM repo_skill WHERE repository_id = $1 AND workspace_id = $2 AND NOT (name = ANY($3))`,
			repositoryID, s.workspaceID, names); err != nil {
			return err
		}
		var b pgx.Batch
		for _, k := range skills {
			b.Queue(`INSERT INTO repo_skill (workspace_id, repository_id, name, path, blob_sha, dir_sig, description, metadata,
					tags, tag_text, paths, ci_job, body, file_count, bytes, problem)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, array_to_string($9::text[], ' '), $10, $11, $12, $13, $14, $15)
				ON CONFLICT (repository_id, name) DO UPDATE SET path = EXCLUDED.path, blob_sha = EXCLUDED.blob_sha,
					dir_sig = EXCLUDED.dir_sig, description = EXCLUDED.description, metadata = EXCLUDED.metadata,
					tags = EXCLUDED.tags, tag_text = EXCLUDED.tag_text, paths = EXCLUDED.paths, ci_job = EXCLUDED.ci_job,
					body = EXCLUDED.body, file_count = EXCLUDED.file_count, bytes = EXCLUDED.bytes, problem = EXCLUDED.problem`,
				s.workspaceID, repositoryID, k.Name, k.Path, k.BlobSHA, k.DirSig, k.Description, jsonOr(k.Metadata, "{}"),
				nonNil(k.Tags), nonNil(k.Paths), k.CIJob, k.Body, k.FileCount, k.Bytes, k.Problem)
		}
		if b.Len() == 0 {
			return nil
		}
		res := tx.SendBatch(ctx, &b)
		for range b.Len() {
			if _, err := res.Exec(); err != nil {
				_ = res.Close()
				return err
			}
		}
		return res.Close()
	})
	if err != nil {
		return fmt.Errorf("store the knowledge of repository %s: %w", repositoryID, err)
	}
	return nil
}

// RecordRepoCheck stores the outcome of a read that changed nothing. The rows and the ETag
// stay as they were. A failed read sets the error, a good one clears it.
func (s *Store) RecordRepoCheck(ctx context.Context, repositoryID string, c RepoCheck) error {
	tag, err := s.pool.Exec(ctx, `INSERT INTO repo_knowledge (workspace_id, repository_id, refreshed_at, error)
		SELECT $1, r.id, $3, $4 FROM repository r WHERE r.id = $2 AND r.workspace_id = $1 AND r.removed_at IS NULL
		ON CONFLICT (repository_id) DO UPDATE SET refreshed_at = EXCLUDED.refreshed_at, error = EXCLUDED.error`,
		s.workspaceID, repositoryID, c.At, c.Err)
	if err != nil {
		return fmt.Errorf("record the check of repository %s: %w", repositoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("record the check of repository %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// RepositoriesDueForKnowledge returns the repositories whose index was never read or was read
// before the given time, oldest first.
func (s *Store) RepositoriesDueForKnowledge(ctx context.Context, before time.Time) ([]Repository, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+repositoryColumns+` FROM repository
		WHERE workspace_id = $1 AND removed_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM repo_knowledge k WHERE k.repository_id = repository.id AND k.workspace_id = repository.workspace_id
				AND k.refreshed_at IS NOT NULL AND k.refreshed_at >= $2)
		ORDER BY name, id`, s.workspaceID, before)
	out, err := collect(rows, err, scanRepository)
	if err != nil {
		return nil, fmt.Errorf("list repositories due for knowledge: %w", err)
	}
	return out, nil
}

// KnowledgeFilter selects rows of ListKnowledge. Every field is optional.
type KnowledgeFilter struct {
	// Query is a prefix tsquery text such as "review:* & code:*", see the server.
	Query string
	// Scope is "global", "owner" or "repository". Owner is a skill that the configuration
	// repository holds for one target repository.
	Scope        string
	RepositoryID string
	Tag          string
}

// KnowledgeRow is one skill of the search, global or of a repository.
type KnowledgeRow struct {
	Scope          string
	RepositoryID   string
	RepositoryName string
	Name           string
	Description    string
	Tags           []string
	Paths          []string
	CIJob          string
	// Version is the active configuration commit, or the head commit the repository was read at.
	Version string
	// Path is the path of the file in the repository the row comes from.
	Path string
	// SourceRepository is the repository the file lives in: the configuration repository for a
	// global skill, else RepositoryName.
	SourceRepository string
	Problem          string
}

// ListKnowledge searches the skills of the active configuration state and of every repository.
// With a query the best match comes first: a hit in the name weighs more than one in the
// description or the tags, and these more than one in the body. Without a query the rows are
// ordered by scope, repository and name.
func (s *Store) ListKnowledge(ctx context.Context, f KnowledgeFilter) ([]KnowledgeRow, error) {
	rows, err := s.pool.Query(ctx, `
		WITH q AS (SELECT CASE WHEN $1 = '' THEN NULL ELSE to_tsquery('simple', $1) END AS tsq)
		SELECT scope, repository_id, repository_name, name, description, tags, paths, ci_job, version, path, source_repository, problem
		FROM (
			SELECT CASE WHEN k.repository = '' THEN 'global' ELSE 'owner' END AS scope, '' AS repository_id,
				CASE WHEN k.repository = '' THEN cr.repository ELSE k.repository END AS repository_name, k.name AS name,
				k.description AS description, k.tags AS tags, k.paths AS paths, k.ci_job AS ci_job, st.commit_sha AS version,
				COALESCE(NULLIF(k.path, ''), 'skills/' || k.name || '/SKILL.md') AS path, cr.repository AS source_repository, ''::text AS problem,
				CASE WHEN q.tsq IS NULL THEN 0 ELSE ts_rank(k.search, q.tsq) END AS rank,
				(q.tsq IS NULL OR k.search @@ q.tsq) AS hit
			FROM config_repo cr
			JOIN config_state st ON st.id = cr.active_state_id AND st.workspace_id = cr.workspace_id
			JOIN config_skill k ON k.state_id = st.id AND k.workspace_id = st.workspace_id
			CROSS JOIN q
			WHERE cr.workspace_id = $2
			UNION ALL
			SELECT 'repository', r.id, r.name, k.name, k.description, k.tags, k.paths, k.ci_job, COALESCE(rk.head_sha, ''),
				k.path, r.name, k.problem,
				CASE WHEN q.tsq IS NULL THEN 0 ELSE ts_rank(k.search, q.tsq) END,
				(q.tsq IS NULL OR k.search @@ q.tsq)
			FROM repo_skill k
			JOIN repository r ON r.id = k.repository_id AND r.workspace_id = k.workspace_id AND r.removed_at IS NULL
			LEFT JOIN repo_knowledge rk ON rk.repository_id = k.repository_id AND rk.workspace_id = k.workspace_id
			CROSS JOIN q
			WHERE k.workspace_id = $2
		) x
		WHERE hit AND ($3 = '' OR scope = $3) AND ($4 = '' OR repository_id = $4) AND ($5 = '' OR $5 = ANY(tags))
		ORDER BY rank DESC, scope, repository_name, name
		LIMIT $6`, f.Query, s.workspaceID, f.Scope, f.RepositoryID, f.Tag, KnowledgeSearchLimit)
	out, err := collect(rows, err, func(row pgx.Row) (KnowledgeRow, error) {
		var k KnowledgeRow
		err := row.Scan(&k.Scope, &k.RepositoryID, &k.RepositoryName, &k.Name, &k.Description, &k.Tags, &k.Paths, &k.CIJob,
			&k.Version, &k.Path, &k.SourceRepository, &k.Problem)
		return k, err
	})
	if err != nil {
		return nil, fmt.Errorf("search knowledge: %w", err)
	}
	return out, nil
}

// KnowledgeTags returns every tag of the skills that ListKnowledge can show, sorted.
func (s *Store) KnowledgeTags(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT t FROM (
			SELECT unnest(k.tags) AS t FROM config_repo cr
				JOIN config_skill k ON k.state_id = cr.active_state_id AND k.workspace_id = cr.workspace_id
				WHERE cr.workspace_id = $1
			UNION ALL
			SELECT unnest(k.tags) FROM repo_skill k
				JOIN repository r ON r.id = k.repository_id AND r.workspace_id = k.workspace_id AND r.removed_at IS NULL
				WHERE k.workspace_id = $1
		) x ORDER BY t`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var t string
		err := row.Scan(&t)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list knowledge tags: %w", err)
	}
	return out, nil
}

// CreateOriginWorkItem creates a work item that Argus makes by itself, like w, with the body
// and the naming. origin says why. At most one open item per repository holds an origin: a
// second one fails with ErrOriginOpen.
func (s *Store) CreateOriginWorkItem(ctx context.Context, w core.WorkItem, body string, n Naming, origin string) (WorkItemInfo, error) {
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		created, err := s.createWorkItem(ctx, tx, w)
		if err != nil {
			return err
		}
		id = created.ID
		_, err = tx.Exec(ctx, `UPDATE work_item SET body = $2, commit_type = $3, branch_slug = $4, origin = $5
			WHERE id = $1 AND workspace_id = $6`, id, body, n.CommitType, n.BranchSlug, origin, s.workspaceID)
		return err
	})
	if isConstraint(err, "work_item_open_origin_idx") {
		return WorkItemInfo{}, ErrOriginOpen
	}
	if err != nil {
		return WorkItemInfo{}, fmt.Errorf("create work item with origin %s: %w", origin, err)
	}
	return s.GetWorkItemInfo(ctx, id)
}

// OpenOriginRepositories returns the repositories that have an open work item with the origin.
func (s *Store) OpenOriginRepositories(ctx context.Context, origin string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT repository_id FROM work_item
		WHERE workspace_id = $1 AND origin = $2 AND deleted_at IS NULL AND phase NOT IN ('done', 'cancelled')`,
		s.workspaceID, origin)
	list, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	})
	if err != nil {
		return nil, fmt.Errorf("list open work items with origin %s: %w", origin, err)
	}
	out := make(map[string]bool, len(list))
	for _, id := range list {
		out[id] = true
	}
	return out, nil
}

// OpenOriginWorkItemID returns the id of the open work item with the origin in the repository,
// or "" when there is none.
func (s *Store) OpenOriginWorkItemID(ctx context.Context, repositoryID, origin string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT id FROM work_item
		WHERE workspace_id = $1 AND repository_id = $2 AND origin = $3 AND deleted_at IS NULL
			AND phase NOT IN ('done', 'cancelled') LIMIT 1`, s.workspaceID, repositoryID, origin).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find open work item with origin %s: %w", origin, err)
	}
	return id, nil
}

// OpenOriginWorkItem reports whether an open work item with the origin exists in the repository.
func (s *Store) OpenOriginWorkItem(ctx context.Context, repositoryID, origin string) (bool, error) {
	var open bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item
		WHERE workspace_id = $1 AND repository_id = $2 AND origin = $3 AND deleted_at IS NULL
			AND phase NOT IN ('done', 'cancelled'))`, s.workspaceID, repositoryID, origin).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("find open work item with origin %s: %w", origin, err)
	}
	return open, nil
}
