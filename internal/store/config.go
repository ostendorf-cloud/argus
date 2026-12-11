package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrConfigRepoChanged means the configuration repository of the workspace is not the one the
	// caller worked on: the user removed it or named another one meanwhile.
	ErrConfigRepoChanged = errors.New("the configuration repository changed")
	// ErrConfigStateInvalid means the state has an error in a file and cannot be activated.
	ErrConfigStateInvalid = errors.New("the configuration state is not valid")
	// ErrConfigAlreadyActive means the state is the active one.
	ErrConfigAlreadyActive = errors.New("the configuration state is active already")
	// ErrConfigNoPrevious means there is no previous state to go back to.
	ErrConfigNoPrevious = errors.New("there is no previous configuration state")
	// ErrConfigActiveMoved means the active or the previous state is not the one the caller
	// compared with: another activation came first.
	ErrConfigActiveMoved = errors.New("the active configuration state moved")
)

// Activation kinds.
const (
	ConfigActivate = "activate"
	ConfigRollback = "rollback"
)

// ConfigKeepNewest is how many states without a ref the pruning keeps, besides the active
// state, the previous one and every state that a tag or the head names now.
const ConfigKeepNewest = 10

// ConfigRepo is the configuration repository of a workspace and its pointers.
type ConfigRepo struct {
	Repository      string
	RepositoryID    string
	ActiveStateID   string
	PreviousStateID string
	TagsETag        string
	TagsTruncated   bool
	CheckedAt       *time.Time
	CheckError      string
	CheckErrorKind  string
}

// ConfigRef is a ref that names a commit.
type ConfigRef struct {
	Name string `json:"name"`
	// Kind is "tag" or "head".
	Kind string `json:"kind"`
}

// ConfigState is a state without its bundle and its files.
type ConfigState struct {
	ID        string
	CommitSHA string
	RefName   string
	RefKind   string
	Refs      []ConfigRef
	FetchedAt time.Time
	Valid     bool
	// Problems is the JSON list of the problems.
	Problems        json.RawMessage
	Description     string
	HasInstructions bool
	SkillCount      int
	HookCount       int
	BundleHash      string
	BundleSize      int
}

// NewConfigFile is a file of a state. Content is nil for a binary file and for one above the
// cap of the diff.
type NewConfigFile struct {
	Path    string
	SHA256  string
	Size    int
	Binary  bool
	Content []byte
}

// ConfigSkill is a skill of a state.
type ConfigSkill struct {
	Name string
	// Repository is the lower case owner/name the skill belongs to, empty for a global skill.
	Repository string
	// Path is the path of the SKILL.md in the configuration repository.
	Path          string
	Description   string
	License       string
	Compatibility string
	// Metadata is the JSON object of the metadata.
	Metadata  json.RawMessage
	Tags      []string
	Paths     []string
	CIJob     string
	Body      string
	FileCount int
	Bytes     int
}

// NewConfigState is a state to store. Bundle is nil for an invalid state.
type NewConfigState struct {
	CommitSHA    string
	RefName      string
	RefKind      string
	Refs         []ConfigRef
	FetchedAt    time.Time
	Valid        bool
	Problems     json.RawMessage
	Manifest     json.RawMessage
	Instructions string
	Settings     json.RawMessage
	Bundle       []byte
	BundleHash   string
	Files        []NewConfigFile
	Skills       []ConfigSkill
	Pipelines    []ConfigPipeline
}

// ConfigPipeline is one pipeline definition of a state. Definition is the JSON of the checked
// definition.
type ConfigPipeline struct {
	Name        string
	Kind        string
	Description string
	Path        string
	Definition  json.RawMessage
}

// ConfigActivationRow is one activation or rollback.
type ConfigActivationRow struct {
	ID            string
	Kind          string
	CommitSHA     string
	RefName       string
	FromCommitSHA string
	At            time.Time
	UserID        string
	// Loosening is the JSON list the user confirmed.
	Loosening json.RawMessage
}

// ConfigCheck is the outcome of one check of the configuration repository.
type ConfigCheck struct {
	At time.Time
	// ETag is the new ETag of the tags. Nil keeps the stored one.
	ETag *string
	// TagsTruncated says whether the repository has more tags than Argus reads. Nil keeps the stored value.
	TagsTruncated *bool
	// Err is the reason of a failed check, empty after a good one. Kind says what kind it is.
	Err  string
	Kind string
}

// ConfigActivateParams describes an activation or a rollback.
type ConfigActivateParams struct {
	// StateID is the state to activate. For a rollback it is the previous state the caller saw.
	StateID string
	Kind    string
	// ExpectActive is the active state the caller compared with, empty for none.
	ExpectActive string
	// Loosening is the JSON list the user confirmed.
	Loosening json.RawMessage
	UserID    string
	At        time.Time
	// Records are the global decision records of the state, read from its files. The
	// activation replaces the global records with them in the same transaction.
	Records []RecordWrite
}

// GetConfigRepo returns the configuration repository of the workspace, or ErrNotFound.
func (s *Store) GetConfigRepo(ctx context.Context) (ConfigRepo, error) {
	var r ConfigRepo
	var repoID, active, previous *string
	err := s.pool.QueryRow(ctx, `SELECT repository, repository_id, active_state_id, previous_state_id, tags_etag, tags_truncated,
			checked_at, check_error, check_error_kind
		FROM config_repo WHERE workspace_id = $1`, s.workspaceID).
		Scan(&r.Repository, &repoID, &active, &previous, &r.TagsETag, &r.TagsTruncated, &r.CheckedAt, &r.CheckError, &r.CheckErrorKind)
	if err != nil {
		return ConfigRepo{}, fmt.Errorf("get the configuration repository: %w", notFound(err))
	}
	r.RepositoryID, r.ActiveStateID, r.PreviousStateID = deref(repoID), deref(active), deref(previous)
	r.CheckedAt = utcPtr(r.CheckedAt)
	return r, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// SetConfigRepo names the configuration repository. Naming the repository it is already
// changes only the row of the repository. Naming another one removes every state of the old
// one and the pointers. The history stays and shows only the rows of the current repository.
func (s *Store) SetConfigRepo(ctx context.Context, repository, repositoryID string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var current string
		err := tx.QueryRow(ctx, `SELECT repository FROM config_repo WHERE workspace_id = $1 FOR UPDATE`, s.workspaceID).Scan(&current)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case current == repository:
			_, err := tx.Exec(ctx, `UPDATE config_repo SET repository_id = NULLIF($2, ''), updated_at = now()
				WHERE workspace_id = $1`, s.workspaceID, repositoryID)
			return err
		default:
			if err := s.clearConfig(ctx, tx); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO config_repo (workspace_id, repository, repository_id)
			VALUES ($1, $2, NULLIF($3, ''))`, s.workspaceID, repository, repositoryID)
		return err
	})
	if err != nil {
		return fmt.Errorf("set the configuration repository: %w", err)
	}
	return nil
}

// ClearConfigRepo forgets the configuration repository, its pointers and its states. The
// history stays. It is no error when none is set.
func (s *Store) ClearConfigRepo(ctx context.Context) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM config_repo WHERE workspace_id = $1 FOR UPDATE`, s.workspaceID); err != nil {
			return err
		}
		return s.clearConfig(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("clear the configuration repository: %w", err)
	}
	return nil
}

// clearConfig deletes the pointers first, as they name states.
func (s *Store) clearConfig(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `DELETE FROM config_repo WHERE workspace_id = $1`, s.workspaceID); err != nil {
		return err
	}
	// The global records came from a state that is gone now.
	if _, err := tx.Exec(ctx, `DELETE FROM decision_record WHERE workspace_id = $1 AND repository_id IS NULL`, s.workspaceID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM config_state WHERE workspace_id = $1`, s.workspaceID)
	return err
}

// lockConfigRepo locks the row of the repository in share mode and checks that it still names
// repository. Clearing and switching take the row for update, so they wait for a writer here.
func (s *Store) lockConfigRepo(ctx context.Context, tx pgx.Tx, repository string) error {
	var current string
	err := tx.QueryRow(ctx, `SELECT repository FROM config_repo WHERE workspace_id = $1 FOR SHARE`, s.workspaceID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && current != repository) {
		return ErrConfigRepoChanged
	}
	return err
}

// RecordConfigCheck stores the outcome of a check of repository. The workspace must still name
// that repository, otherwise the call fails with ErrConfigRepoChanged.
func (s *Store) RecordConfigCheck(ctx context.Context, repository string, c ConfigCheck) error {
	tag, err := s.pool.Exec(ctx, `UPDATE config_repo SET checked_at = $3, check_error = $4, check_error_kind = $5,
			tags_etag = COALESCE($6, tags_etag), tags_truncated = COALESCE($7, tags_truncated)
		WHERE workspace_id = $1 AND repository = $2`,
		s.workspaceID, repository, c.At, c.Err, c.Kind, c.ETag, c.TagsTruncated)
	if err != nil {
		return fmt.Errorf("record the check of the configuration repository: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConfigRepoChanged
	}
	return nil
}

const configStateColumns = `s.id, s.commit_sha, s.ref_name, s.ref_kind, s.refs, s.fetched_at, s.valid, s.problems,
	COALESCE(s.manifest ->> 'description', ''), s.instructions <> '',
	(SELECT count(*) FROM config_skill k WHERE k.state_id = s.id),
	(SELECT count(*) FROM config_file f WHERE f.state_id = s.id AND f.path LIKE 'tools/claude/hooks/%'),
	s.bundle_hash, s.bundle_size`

func scanConfigState(row pgx.Row) (ConfigState, error) {
	var st ConfigState
	var refs []byte
	err := row.Scan(&st.ID, &st.CommitSHA, &st.RefName, &st.RefKind, &refs, &st.FetchedAt, &st.Valid, &st.Problems,
		&st.Description, &st.HasInstructions, &st.SkillCount, &st.HookCount, &st.BundleHash, &st.BundleSize)
	if err != nil {
		return ConfigState{}, err
	}
	st.FetchedAt = st.FetchedAt.UTC()
	if err := json.Unmarshal(refs, &st.Refs); err != nil {
		return ConfigState{}, fmt.Errorf("decode the refs of a state: %w", err)
	}
	return st, nil
}

// ListConfigStates returns every stored state, newest first.
func (s *Store) ListConfigStates(ctx context.Context) ([]ConfigState, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+configStateColumns+` FROM config_state s
		WHERE s.workspace_id = $1 ORDER BY s.fetched_at DESC, s.id`, s.workspaceID)
	out, err := collect(rows, err, scanConfigState)
	if err != nil {
		return nil, fmt.Errorf("list configuration states: %w", err)
	}
	return out, nil
}

// GetConfigState returns one state, or ErrNotFound.
func (s *Store) GetConfigState(ctx context.Context, id string) (ConfigState, error) {
	st, err := scanConfigState(s.pool.QueryRow(ctx, `SELECT `+configStateColumns+` FROM config_state s
		WHERE s.id = $1 AND s.workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return ConfigState{}, fmt.Errorf("get configuration state %s: %w", id, notFound(err))
	}
	return st, nil
}

// UpsertConfigState stores a state of repository with its files and skills in one
// transaction. A commit that is stored already is left as it is and reported with created
// false: a state never changes. The workspace must still name repository, otherwise the call
// fails with ErrConfigRepoChanged.
func (s *Store) UpsertConfigState(ctx context.Context, repository string, n NewConfigState) (ConfigState, bool, error) {
	var out ConfigState
	created := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.lockConfigRepo(ctx, tx, repository); err != nil {
			return err
		}
		refs, err := json.Marshal(nonNilRefs(n.Refs))
		if err != nil {
			return err
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO config_state (workspace_id, commit_sha, ref_name, ref_kind, refs, fetched_at,
				valid, problems, manifest, instructions, settings, bundle, bundle_hash, bundle_size)
			VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8::jsonb, $9::jsonb, $10, $11::jsonb, $12, $13, $14)
			ON CONFLICT (workspace_id, commit_sha) DO NOTHING RETURNING id`,
			s.workspaceID, n.CommitSHA, n.RefName, n.RefKind, string(refs), n.FetchedAt, n.Valid,
			jsonOr(n.Problems, "[]"), jsonOr(n.Manifest, "{}"), n.Instructions, jsonOr(n.Settings, "{}"),
			n.Bundle, n.BundleHash, len(n.Bundle)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		created = true
		var b pgx.Batch
		for _, f := range n.Files {
			b.Queue(`INSERT INTO config_file (workspace_id, state_id, path, sha256, size, is_binary, content)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, s.workspaceID, id, f.Path, f.SHA256, f.Size, f.Binary, f.Content)
		}
		for _, k := range n.Skills {
			b.Queue(`INSERT INTO config_skill (workspace_id, state_id, name, description, license, compatibility, metadata,
					tags, tag_text, paths, ci_job, body, file_count, bytes, repository, path)
				VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, array_to_string($8::text[], ' '), $9, $10, $11, $12, $13, $14, $15)`,
				s.workspaceID, id, k.Name, k.Description, k.License, k.Compatibility, jsonOr(k.Metadata, "{}"),
				nonNil(k.Tags), nonNil(k.Paths), k.CIJob, k.Body, k.FileCount, k.Bytes, k.Repository, k.Path)
		}
		for _, p := range n.Pipelines {
			b.Queue(`INSERT INTO config_pipeline (workspace_id, state_id, name, kind, description, path, definition)
				VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb)`,
				s.workspaceID, id, p.Name, p.Kind, p.Description, p.Path, jsonOr(p.Definition, "{}"))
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
		return ConfigState{}, false, fmt.Errorf("store the configuration state %s: %w", n.CommitSHA, err)
	}
	out, err = s.stateByCommit(ctx, n.CommitSHA)
	if err != nil {
		return ConfigState{}, false, err
	}
	return out, created, nil
}

func (s *Store) stateByCommit(ctx context.Context, commit string) (ConfigState, error) {
	st, err := scanConfigState(s.pool.QueryRow(ctx, `SELECT `+configStateColumns+` FROM config_state s
		WHERE s.commit_sha = $1 AND s.workspace_id = $2`, commit, s.workspaceID))
	if err != nil {
		return ConfigState{}, fmt.Errorf("get configuration state of commit %s: %w", commit, notFound(err))
	}
	return st, nil
}

func nonNilRefs(r []ConfigRef) []ConfigRef {
	if r == nil {
		return []ConfigRef{}
	}
	return r
}

// jsonOr returns the text of raw, or def when raw is empty.
func jsonOr(raw json.RawMessage, def string) string {
	if len(raw) == 0 {
		return def
	}
	return string(raw)
}

// SetConfigRefs stores which refs name which commit now. A state that no ref names gets an
// empty list. The workspace must still name repository.
func (s *Store) SetConfigRefs(ctx context.Context, repository string, refs map[string][]ConfigRef) error {
	for k, v := range refs {
		refs[k] = nonNilRefs(v)
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.lockConfigRepo(ctx, tx, repository); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE config_state SET refs = COALESCE($2::jsonb -> commit_sha, '[]'::jsonb)
			WHERE workspace_id = $1`, s.workspaceID, string(raw))
		return err
	})
	if err != nil {
		return fmt.Errorf("store the refs of the configuration states: %w", err)
	}
	return nil
}

// ConfigFileRow is a file of a state as stored.
type ConfigFileRow struct {
	Path    string
	SHA256  string
	Size    int
	Binary  bool
	Content []byte
}

// ConfigFiles returns the files of a state by path. The state must exist in the workspace,
// otherwise the call gets ErrNotFound.
func (s *Store) ConfigFiles(ctx context.Context, stateID string) ([]ConfigFileRow, error) {
	if _, err := s.GetConfigState(ctx, stateID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT path, sha256, size, is_binary, content FROM config_file
		WHERE state_id = $1 AND workspace_id = $2 ORDER BY path`, stateID, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (ConfigFileRow, error) {
		var f ConfigFileRow
		err := row.Scan(&f.Path, &f.SHA256, &f.Size, &f.Binary, &f.Content)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the files of configuration state %s: %w", stateID, err)
	}
	return out, nil
}

// ActiveConfigFile returns one file of the active state. found is false when no state is
// active or the state holds no such file.
func (s *Store) ActiveConfigFile(ctx context.Context, path string) (f ConfigFileRow, found bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT f.path, f.sha256, f.size, f.is_binary, f.content
		FROM config_file f JOIN config_repo r ON r.active_state_id = f.state_id AND r.workspace_id = f.workspace_id
		WHERE r.workspace_id = $1 AND f.path = $2`, s.workspaceID, path).
		Scan(&f.Path, &f.SHA256, &f.Size, &f.Binary, &f.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConfigFileRow{}, false, nil
	}
	if err != nil {
		return ConfigFileRow{}, false, fmt.Errorf("read the file %s of the active configuration state: %w", path, err)
	}
	return f, true, nil
}

// ConfigSkills returns the skills of a state by name. The state must exist in the workspace.
func (s *Store) ConfigSkills(ctx context.Context, stateID string) ([]ConfigSkill, error) {
	if _, err := s.GetConfigState(ctx, stateID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT name, description, license, compatibility, metadata, tags, paths, ci_job,
			body, file_count, bytes, repository, path
		FROM config_skill WHERE state_id = $1 AND workspace_id = $2 ORDER BY name`, stateID, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (ConfigSkill, error) {
		var k ConfigSkill
		err := row.Scan(&k.Name, &k.Description, &k.License, &k.Compatibility, &k.Metadata, &k.Tags, &k.Paths,
			&k.CIJob, &k.Body, &k.FileCount, &k.Bytes, &k.Repository, &k.Path)
		return k, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the skills of configuration state %s: %w", stateID, err)
	}
	return out, nil
}

// ConfigPipelines returns the pipelines of a state by name. The state must exist in the workspace.
func (s *Store) ConfigPipelines(ctx context.Context, stateID string) ([]ConfigPipeline, error) {
	if _, err := s.GetConfigState(ctx, stateID); err != nil {
		return nil, err
	}
	return s.pipelinesOf(ctx, stateID)
}

// ActiveConfigPipelines returns the pipelines of the active state by name. It is empty when
// no state is active.
func (s *Store) ActiveConfigPipelines(ctx context.Context) ([]ConfigPipeline, error) {
	var active *string
	err := s.pool.QueryRow(ctx, `SELECT active_state_id FROM config_repo WHERE workspace_id = $1`, s.workspaceID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && active == nil) {
		return []ConfigPipeline{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the active configuration state: %w", err)
	}
	return s.pipelinesOf(ctx, *active)
}

func (s *Store) pipelinesOf(ctx context.Context, stateID string) ([]ConfigPipeline, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, kind, description, path, definition
		FROM config_pipeline WHERE state_id = $1 AND workspace_id = $2 ORDER BY name`, stateID, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (ConfigPipeline, error) {
		var p ConfigPipeline
		err := row.Scan(&p.Name, &p.Kind, &p.Description, &p.Path, &p.Definition)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the pipelines of configuration state %s: %w", stateID, err)
	}
	if out == nil {
		out = []ConfigPipeline{}
	}
	return out, nil
}

// ConfigBundle returns the exact bytes of the bundle of a valid state. An invalid state, or
// one of another workspace, gets ErrNotFound.
func (s *Store) ConfigBundle(ctx context.Context, stateID string) ([]byte, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, `SELECT bundle FROM config_state
		WHERE id = $1 AND workspace_id = $2 AND valid`, stateID, s.workspaceID).Scan(&b)
	if err != nil {
		return nil, fmt.Errorf("get the bundle of configuration state %s: %w", stateID, notFound(err))
	}
	return b, nil
}

// ConfigBundleByHash returns the exact bytes of the bundle with this hash, from a valid state
// of this workspace. Another workspace's state, an invalid state and an unknown hash get
// ErrNotFound. Equal bundles of two states are the same bytes, so any row will do.
func (s *Store) ConfigBundleByHash(ctx context.Context, hash string) ([]byte, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, `SELECT bundle FROM config_state
		WHERE workspace_id = $1 AND bundle_hash = $2 AND valid ORDER BY fetched_at DESC LIMIT 1`,
		s.workspaceID, hash).Scan(&b)
	if err != nil {
		return nil, fmt.Errorf("get the bundle %s: %w", hash, notFound(err))
	}
	return b, nil
}

// ActivateConfigState moves the pointers. Activation makes the state active and the old active
// state the previous one. A rollback makes the previous state active and the old active state
// the previous one. The move, the check of what the caller compared with and the history row
// happen under one lock on the row of the repository.
func (s *Store) ActivateConfigState(ctx context.Context, p ConfigActivateParams) (ConfigRepo, error) {
	if p.Kind != ConfigActivate && p.Kind != ConfigRollback {
		return ConfigRepo{}, fmt.Errorf("activate a configuration state: unknown kind %q", p.Kind)
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var repository string
		var active, previous *string
		err := tx.QueryRow(ctx, `SELECT repository, active_state_id, previous_state_id FROM config_repo
			WHERE workspace_id = $1 FOR UPDATE`, s.workspaceID).Scan(&repository, &active, &previous)
		if err != nil {
			return notFound(err)
		}
		if deref(active) != p.ExpectActive {
			return ErrConfigActiveMoved
		}
		target := p.StateID
		switch p.Kind {
		case ConfigActivate:
			if target == deref(active) {
				return ErrConfigAlreadyActive
			}
		case ConfigRollback:
			if previous == nil {
				return ErrConfigNoPrevious
			}
			if target != *previous {
				return ErrConfigActiveMoved
			}
		}
		var valid bool
		var commit, refName string
		err = tx.QueryRow(ctx, `SELECT valid, commit_sha, ref_name FROM config_state WHERE id = $1 AND workspace_id = $2`,
			target, s.workspaceID).Scan(&valid, &commit, &refName)
		if err != nil {
			return notFound(err)
		}
		if !valid {
			return ErrConfigStateInvalid
		}
		var from string
		if active != nil {
			if err := tx.QueryRow(ctx, `SELECT commit_sha FROM config_state WHERE id = $1 AND workspace_id = $2`,
				*active, s.workspaceID).Scan(&from); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE config_repo SET active_state_id = $2, previous_state_id = $3, updated_at = now()
			WHERE workspace_id = $1`, s.workspaceID, target, active); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO config_activation (workspace_id, repository, commit_sha, ref_name, from_commit_sha,
				kind, loosening, user_id, at)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)`,
			s.workspaceID, repository, commit, refName, from, p.Kind, jsonOr(p.Loosening, "[]"), p.UserID, p.At); err != nil {
			return err
		}
		// The files always win: the global records are the records of the active state.
		if err := s.replaceRecordsTx(ctx, tx, "", commit, p.Records); err != nil {
			return err
		}
		// A skill file of an accepted skill and a pipeline file of the editor turn written when
		// the active state holds the file unchanged, like a global record.
		_, err = tx.Exec(ctx, `UPDATE work_item_file f SET state = 'written'
			FROM work_item w, config_file c
			WHERE f.workspace_id = $1 AND f.state = 'pending' AND f.kind IN ('skill', 'pipeline')
				AND c.workspace_id = $1 AND c.state_id = $2 AND c.path = f.target AND c.sha256 = f.sha256
				AND w.id = f.work_item_id AND w.workspace_id = f.workspace_id
				AND w.repository_id = (SELECT repository_id FROM config_repo WHERE workspace_id = $1)`,
			s.workspaceID, target)
		return err
	})
	if err != nil {
		return ConfigRepo{}, fmt.Errorf("activate a configuration state: %w", err)
	}
	return s.GetConfigRepo(ctx)
}

// ConfigHistory returns the activations and rollbacks of the current configuration repository,
// newest first.
func (s *Store) ConfigHistory(ctx context.Context, limit int) ([]ConfigActivationRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.id, a.kind, a.commit_sha, a.ref_name, a.from_commit_sha, a.at, a.user_id, a.loosening
		FROM config_activation a
		JOIN config_repo r ON r.workspace_id = a.workspace_id AND r.repository = a.repository
		WHERE a.workspace_id = $1 ORDER BY a.seq DESC LIMIT $2`, s.workspaceID, limit)
	out, err := collect(rows, err, func(row pgx.Row) (ConfigActivationRow, error) {
		var a ConfigActivationRow
		err := row.Scan(&a.ID, &a.Kind, &a.CommitSHA, &a.RefName, &a.FromCommitSHA, &a.At, &a.UserID, &a.Loosening)
		a.At = a.At.UTC()
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the configuration history: %w", err)
	}
	return out, nil
}

// ActiveKnowledge returns the commit, the bundle hash and the bundle size of the active
// configuration state. All are empty or zero when none is active.
func (s *Store) ActiveKnowledge(ctx context.Context) (commit, hash string, size int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT st.commit_sha, st.bundle_hash, st.bundle_size
		FROM config_repo r JOIN config_state st ON st.workspace_id = r.workspace_id AND st.id = r.active_state_id
		WHERE r.workspace_id = $1`, s.workspaceID).Scan(&commit, &hash, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", 0, nil
	}
	if err != nil {
		return "", "", 0, fmt.Errorf("read the active configuration: %w", err)
	}
	return commit, hash, size, nil
}

// SetRunKnowledge records the configuration state a run started with.
func (s *Store) SetRunKnowledge(ctx context.Context, runID, commit, hash string) error {
	_, err := s.pool.Exec(ctx, `UPDATE run SET config_commit = $3, knowledge_hash = $4 WHERE id = $1 AND workspace_id = $2`,
		runID, s.workspaceID, commit, hash)
	if err != nil {
		return fmt.Errorf("set the configuration of run %s: %w", runID, err)
	}
	return nil
}

// PruneConfigStates deletes old states. It keeps the active state, the previous one, every
// state that a tag or the head names now and the ConfigKeepNewest newest of the others. It
// returns how many it deleted.
func (s *Store) PruneConfigStates(ctx context.Context) (int, error) {
	var n int
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var active, previous *string
		err := tx.QueryRow(ctx, `SELECT active_state_id, previous_state_id FROM config_repo
			WHERE workspace_id = $1 FOR UPDATE`, s.workspaceID).Scan(&active, &previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM config_state WHERE workspace_id = $1
			AND id <> COALESCE($2, '') AND id <> COALESCE($3, '')
			AND jsonb_array_length(refs) = 0
			AND id NOT IN (SELECT id FROM config_state WHERE workspace_id = $1 AND jsonb_array_length(refs) = 0
				AND id <> COALESCE($2, '') AND id <> COALESCE($3, '')
				ORDER BY fetched_at DESC, id LIMIT $4)`,
			s.workspaceID, active, previous, ConfigKeepNewest)
		n = int(tag.RowsAffected())
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("prune configuration states: %w", err)
	}
	return n, nil
}
