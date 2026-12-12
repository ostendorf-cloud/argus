package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/precheck"
)

var (
	// ErrRecordSupersedes means the record to replace does not exist in the scope, or is not
	// an accepted record.
	ErrRecordSupersedes = errors.New("the record to replace is not an accepted record of the scope")
	// ErrRecordPromoted means the owner decision is the source of a record that is still wanted.
	ErrRecordPromoted = errors.New("the decision is already promoted to a record")
	// ErrRecordDecision means the choices of the owner do not fit the record proposals of the plan.
	ErrRecordDecision = errors.New("the record decisions do not fit the plan")
)

// RecordInvalid wraps the validation error of a record that cannot be written as a file.
type RecordInvalid struct{ Err error }

func (e *RecordInvalid) Error() string { return e.Err.Error() }
func (e *RecordInvalid) Unwrap() error { return e.Err }

// RecordRow is one decision record file of the cache. RepositoryID is empty for a record of
// the configuration repository.
type RecordRow struct {
	ID             string
	RepositoryID   string
	RepositoryName string
	// SourceRepository is the repository the file lives in.
	SourceRepository string
	CommitSHA        string
	Path             string
	BlobSHA          string
	ContentSHA256    string
	Number           int
	Slug             string
	Title            string
	Status           string
	SupersededBy     int
	SupersededByID   string
	Date             string
	Summary          string
	// Body is the text after the front matter. The list leaves it out.
	Body      string
	Problem   string
	Duplicate bool
	// RuleKey is the lower case owner/name of the repository of other people that the record
	// belongs to, for a record that lives in repositories/<owner>/<name>/decisions of the
	// configuration repository. RepositoryID is then the registered repository of that name.
	RuleKey string
}

// RecordWrite is a record file to store.
type RecordWrite struct {
	Path          string
	BlobSHA       string
	ContentSHA256 string
	Number        int
	Slug          string
	Title         string
	Status        string
	SupersededBy  int
	Date          string
	Summary       string
	Body          string
	// Problem is set for a file that does not parse. The other fields then hold what the file
	// name gives.
	Problem string
	// RuleKey is set for a record of a repository of other people in the configuration
	// repository, see RecordRow.
	RuleKey string
}

// RecordFilter narrows ListRecords.
type RecordFilter struct {
	// Scope is repository, global or empty for both.
	Scope string
	// RepositoryID narrows the list to the records of one repository. The global records stay
	// out unless WithGlobal is set.
	RepositoryID string
	WithGlobal   bool
	// Status is a status or empty for every status.
	Status string
	// Query is a prefix tsquery text such as "queue:* & retry:*", see the server.
	Query string
	// OnlyUsable leaves out a file with a problem or with a duplicate number.
	OnlyUsable bool
}

// RecordListLimit is the most rows ListRecords returns.
const RecordListLimit = 200

// A record of the configuration repository for a repository of other people has no
// repository_id and a rule_key. Its repository is the one with that name, so the join reads the
// repository by name for such a row. r.id is then the repository the record belongs to.
const recordSelect = `SELECT d.id, COALESCE(d.repository_id, r.id, ''), COALESCE(r.name, ''),
		CASE WHEN d.rule_key <> '' THEN COALESCE(cr.repository, '') ELSE COALESCE(r.name, cr.repository, '') END,
		d.commit_sha, d.path, d.blob_sha, d.content_sha256, d.number, d.slug, d.title, d.status, d.superseded_by,
		COALESCE((SELECT n.id FROM decision_record n
			WHERE n.workspace_id = d.workspace_id AND n.repository_id IS NOT DISTINCT FROM d.repository_id AND n.rule_key = d.rule_key
				AND d.superseded_by > 0 AND n.number = d.superseded_by AND n.problem = '' ORDER BY n.path LIMIT 1), ''),
		d.date, d.summary, %s, d.problem, d.duplicate, d.rule_key
	FROM decision_record d
	LEFT JOIN repository r ON r.workspace_id = d.workspace_id
		AND ((d.rule_key = '' AND r.id = d.repository_id) OR (d.rule_key <> '' AND r.removed_at IS NULL AND lower(r.name) = d.rule_key))
	LEFT JOIN config_repo cr ON cr.workspace_id = d.workspace_id AND d.repository_id IS NULL`

// recordVisible keeps the global records and the records of a repository that is not removed.
// A record for a repository of other people stays out while no such repository is registered.
const recordVisible = `((d.repository_id IS NULL AND d.rule_key = '') OR (r.id IS NOT NULL AND r.removed_at IS NULL))`

func scanRecord(row pgx.Row) (RecordRow, error) {
	var r RecordRow
	err := row.Scan(&r.ID, &r.RepositoryID, &r.RepositoryName, &r.SourceRepository, &r.CommitSHA, &r.Path, &r.BlobSHA,
		&r.ContentSHA256, &r.Number, &r.Slug, &r.Title, &r.Status, &r.SupersededBy, &r.SupersededByID, &r.Date, &r.Summary,
		&r.Body, &r.Problem, &r.Duplicate, &r.RuleKey)
	return r, err
}

// ListRecords returns the newest 200 records that match the filter, without their text. The
// records of the configuration repository come first, then those of each repository by name,
// the highest number first.
func (s *Store) ListRecords(ctx context.Context, f RecordFilter) ([]RecordRow, error) {
	rows, err := s.pool.Query(ctx, fmt.Sprintf(recordSelect, "''")+`
		WHERE d.workspace_id = $1 AND `+recordVisible+`
			AND ($2 = '' OR ($2 = 'global' AND d.repository_id IS NULL AND d.rule_key = '')
				OR ($2 = 'repository' AND (d.repository_id IS NOT NULL OR d.rule_key <> '')))
			AND ($3 = '' OR r.id = $3 OR ($4 AND d.repository_id IS NULL AND d.rule_key = ''))
			AND ($5 = '' OR d.status = $5)
			AND ($6 = '' OR d.search @@ to_tsquery('simple', $6))
			AND (NOT $7 OR (d.problem = '' AND NOT d.duplicate))
		ORDER BY (d.repository_id IS NULL AND d.rule_key = '') DESC, COALESCE(r.name, ''), (d.rule_key <> ''), d.number DESC, d.path
		LIMIT $8`,
		s.workspaceID, f.Scope, f.RepositoryID, f.WithGlobal, f.Status, f.Query, f.OnlyUsable, RecordListLimit)
	out, err := collect(rows, err, scanRecord)
	if err != nil {
		return nil, fmt.Errorf("list decision records: %w", err)
	}
	return out, nil
}

// GetRecord returns one record with its text, or ErrNotFound.
func (s *Store) GetRecord(ctx context.Context, id string) (RecordRow, error) {
	r, err := scanRecord(s.pool.QueryRow(ctx, fmt.Sprintf(recordSelect, "d.body")+`
		WHERE d.id = $1 AND d.workspace_id = $2 AND `+recordVisible, id, s.workspaceID))
	if err != nil {
		return RecordRow{}, fmt.Errorf("get decision record %s: %w", id, notFound(err))
	}
	return r, nil
}

// RecordByNumber returns the usable record of the scope with the number, or ErrNotFound. An
// empty repositoryID means the records of the configuration repository.
func (s *Store) RecordByNumber(ctx context.Context, repositoryID string, number int) (RecordRow, error) {
	return s.RecordByNumberIn(ctx, repositoryID, "", number)
}

// RecordByNumberIn is RecordByNumber for a scope that may be the records that the
// configuration repository keeps for a repository of other people. Then repositoryID is empty
// and ruleKey is the lower case owner/name.
func (s *Store) RecordByNumberIn(ctx context.Context, repositoryID, ruleKey string, number int) (RecordRow, error) {
	r, err := scanRecord(s.pool.QueryRow(ctx, fmt.Sprintf(recordSelect, "''")+`
		WHERE d.workspace_id = $1 AND d.repository_id IS NOT DISTINCT FROM $2 AND d.rule_key = $4 AND d.number = $3
			AND d.problem = '' AND NOT d.duplicate`, s.workspaceID, nilIfEmpty(repositoryID), number, ruleKey))
	if err != nil {
		return RecordRow{}, fmt.Errorf("get decision record %d: %w", number, notFound(err))
	}
	return r, nil
}

// RecordFiles returns the record rows of one repository by path, with their text, so a read
// can keep a row whose blob did not change.
func (s *Store) RecordFiles(ctx context.Context, repositoryID string) (map[string]RecordRow, error) {
	rows, err := s.pool.Query(ctx, fmt.Sprintf(recordSelect, "d.body")+`
		WHERE d.workspace_id = $1 AND d.repository_id = $2 AND d.rule_key = ''`, s.workspaceID, repositoryID)
	list, err := collect(rows, err, scanRecord)
	if err != nil {
		return nil, fmt.Errorf("list the record files of %s: %w", repositoryID, err)
	}
	out := make(map[string]RecordRow, len(list))
	for _, r := range list {
		out[r.Path] = r
	}
	return out, nil
}

// RecordNumbers returns every number that a file of the scope holds, usable or not. An empty
// repositoryID means the records of the configuration repository.
func (s *Store) RecordNumbers(ctx context.Context, repositoryID string) (map[int]bool, error) {
	return s.RecordNumbersIn(ctx, repositoryID, "")
}

// RecordNumbersIn is RecordNumbers for a scope that may be the records that the configuration
// repository keeps for a repository of other people, see RecordByNumberIn.
func (s *Store) RecordNumbersIn(ctx context.Context, repositoryID, ruleKey string) (map[int]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT number FROM decision_record
		WHERE workspace_id = $1 AND repository_id IS NOT DISTINCT FROM $2 AND rule_key = $3 AND number > 0`,
		s.workspaceID, nilIfEmpty(repositoryID), ruleKey)
	list, err := collect(rows, err, func(row pgx.Row) (int, error) {
		var n int
		err := row.Scan(&n)
		return n, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the record numbers: %w", err)
	}
	out := make(map[int]bool, len(list))
	for _, n := range list {
		out[n] = true
	}
	return out, nil
}

// ReplaceRecords replaces the records of one scope with the files of a read, in one
// transaction. An empty repositoryID means the records of the configuration repository.
func (s *Store) ReplaceRecords(ctx context.Context, repositoryID, commit string, recs []RecordWrite) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if repositoryID != "" {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id FROM repository WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR SHARE`,
				repositoryID, s.workspaceID).Scan(&locked); err != nil {
				return notFound(err)
			}
		}
		return s.replaceRecordsTx(ctx, tx, repositoryID, commit, recs)
	})
	if err != nil {
		return fmt.Errorf("store the decision records: %w", err)
	}
	return nil
}

// replaceRecordsTx replaces the rows of the scope. The file always wins. A file that does not
// parse is kept with its problem. Files that share a number are all kept and flagged. A file
// that Argus attached to a work item turns written when the same bytes show up in a record.
func (s *Store) replaceRecordsTx(ctx context.Context, tx pgx.Tx, repositoryID, commit string, recs []RecordWrite) error {
	repo := nilIfEmpty(repositoryID)
	if _, err := tx.Exec(ctx, `DELETE FROM decision_record WHERE workspace_id = $1 AND repository_id IS NOT DISTINCT FROM $2`,
		s.workspaceID, repo); err != nil {
		return err
	}
	// Numbers count per directory: the global records and the records of each repository of
	// other people number apart.
	type numbered struct {
		key    string
		number int
	}
	count := map[numbered]int{}
	for _, r := range recs {
		if r.Problem == "" {
			count[numbered{r.RuleKey, r.Number}]++
		}
	}
	var b pgx.Batch
	// shas groups the content hashes by the directory a work item file must have as its target.
	shas := map[string][]string{}
	for _, r := range recs {
		b.Queue(`INSERT INTO decision_record (workspace_id, repository_id, commit_sha, path, blob_sha, content_sha256, number,
				slug, title, status, superseded_by, date, summary, body, problem, duplicate, rule_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
			s.workspaceID, repo, commit, r.Path, r.BlobSHA, r.ContentSHA256, r.Number, r.Slug, r.Title, r.Status, r.SupersededBy,
			r.Date, r.Summary, r.Body, r.Problem, r.Problem == "" && count[numbered{r.RuleKey, r.Number}] > 1, r.RuleKey)
		if r.Problem == "" && r.ContentSHA256 != "" {
			// Only the work items of this scope can have written the file.
			target := DecisionsPath
			switch {
			case r.RuleKey != "":
				target = RuleDecisionsPath(r.RuleKey)
			case repositoryID == "":
				target = GlobalDecisionsPath
			}
			shas[target] = append(shas[target], r.ContentSHA256)
		}
	}
	if b.Len() > 0 {
		res := tx.SendBatch(ctx, &b)
		for range b.Len() {
			if _, err := res.Exec(); err != nil {
				_ = res.Close()
				return err
			}
		}
		if err := res.Close(); err != nil {
			return err
		}
	}
	for target, list := range shas {
		if _, err := tx.Exec(ctx, `UPDATE work_item_file f SET state = 'written'
			FROM work_item w
			WHERE f.workspace_id = $1 AND f.state = 'pending' AND f.kind = 'decision' AND f.sha256 = ANY($3) AND f.target = $4
				AND w.id = f.work_item_id AND w.workspace_id = f.workspace_id
				AND ((w.repository_id = $2 AND $2 IS NOT NULL)
					OR ($2 IS NULL AND w.repository_id = (SELECT repository_id FROM config_repo WHERE workspace_id = $1)))`,
			s.workspaceID, repo, list, target); err != nil {
			return err
		}
	}
	return nil
}

// WorkItemFile is a file that the session of a work item must add to its branch unchanged.
type WorkItemFile struct {
	ID         string
	WorkItemID string
	// Kind is decision, concept or skill.
	Kind string
	// Target is the directory of a decision record, or the path of the concept.
	Target  string
	Slug    string
	Content string
	SHA256  string
	// State is pending, written or dropped.
	State string
	// Supersedes is the number of the record that a new record replaces, 0 for none.
	Supersedes int
	// DecisionID is the owner decision that was promoted to the record, empty otherwise.
	DecisionID string
	// BaseBlob is the blob of docs/concept.md that a concept file was decided against. Empty
	// for a decision file and for a concept that did not exist. BlobSHA is the git blob sha
	// of Content.
	BaseBlob  string
	BlobSHA   string
	CreatedAt time.Time
}

// File kinds of a work item file.
const (
	FileKindDecision = "decision"
	FileKindConcept  = "concept"
	// FileKindSkill is the SKILL.md of a global skill. Its target is the full path
	// skills/<name>/SKILL.md and its slug is the name.
	FileKindSkill = "skill"
	// FileKindPipeline is a pipeline file of the configuration repository. Its target is the
	// full path pipeline/<name>.yaml and its slug is the name. The file may be new or a change
	// of an existing file.
	FileKindPipeline = "pipeline"
)

// NewWorkItemFile is a file to attach.
type NewWorkItemFile struct {
	Kind       string
	Target     string
	Slug       string
	Content    string
	Supersedes int
	DecisionID string
	BaseBlob   string
	// PathAdded says that attaching the file added its target to the planned paths.
	PathAdded bool
}

const workItemFileColumns = `id, work_item_id, kind, target, slug, content, sha256, state, supersedes, COALESCE(decision_id, ''), base_blob, blob_sha, created_at`

func scanWorkItemFile(row pgx.Row) (WorkItemFile, error) {
	var f WorkItemFile
	err := row.Scan(&f.ID, &f.WorkItemID, &f.Kind, &f.Target, &f.Slug, &f.Content, &f.SHA256, &f.State, &f.Supersedes, &f.DecisionID,
		&f.BaseBlob, &f.BlobSHA, &f.CreatedAt)
	f.CreatedAt = f.CreatedAt.UTC()
	return f, err
}

// AddWorkItemFile attaches a file to a work item of the workspace. A slug that the work item
// holds already gets a numeric suffix, so a job names each file once.
func (s *Store) AddWorkItemFile(ctx context.Context, workItemID string, n NewWorkItemFile) (WorkItemFile, error) {
	var out WorkItemFile
	err := s.inTx(ctx, func(tx pgx.Tx) (err error) {
		out, err = s.addWorkItemFile(ctx, tx, workItemID, n)
		return err
	})
	if err != nil {
		return WorkItemFile{}, err
	}
	return out, nil
}

func (s *Store) addWorkItemFile(ctx context.Context, tx pgx.Tx, workItemID string, n NewWorkItemFile) (WorkItemFile, error) {
	if n.Kind != FileKindDecision && n.Kind != FileKindConcept && n.Kind != FileKindSkill && n.Kind != FileKindPipeline {
		return WorkItemFile{}, fmt.Errorf("attach a file: unknown kind %q", n.Kind)
	}
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL FOR UPDATE`,
		workItemID, s.workspaceID).Scan(&locked); err != nil {
		return WorkItemFile{}, notFound(err)
	}
	// A job names each file by its slug whatever its kind, so the slugs of all kinds are one set.
	rows, err := tx.Query(ctx, `SELECT slug FROM work_item_file WHERE work_item_id = $1 AND workspace_id = $2 AND state <> 'dropped'`,
		workItemID, s.workspaceID)
	taken, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var v string
		err := row.Scan(&v)
		return v, err
	})
	if err != nil {
		return WorkItemFile{}, err
	}
	slug := n.Slug
	for i := 2; contains(taken, slug); i++ {
		suffix := "-" + strconv.Itoa(i)
		base := n.Slug
		if len(base)+len(suffix) > 60 {
			base = base[:60-len(suffix)]
		}
		slug = base + suffix
	}
	sum := sha256.Sum256([]byte(n.Content))
	f, err := scanWorkItemFile(tx.QueryRow(ctx, `INSERT INTO work_item_file (workspace_id, work_item_id, kind, target, slug, content, sha256,
			supersedes, decision_id, base_blob, blob_sha, path_added)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+workItemFileColumns,
		s.workspaceID, workItemID, n.Kind, n.Target, slug, n.Content, hex.EncodeToString(sum[:]), n.Supersedes, nilIfEmpty(n.DecisionID),
		n.BaseBlob, precheck.GitBlobSHA(n.Content), n.PathAdded))
	if err != nil {
		return WorkItemFile{}, err
	}
	return f, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// WorkItemFiles returns the files of a work item that are still wanted (pending or written),
// oldest first.
func (s *Store) WorkItemFiles(ctx context.Context, workItemID string) ([]WorkItemFile, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+workItemFileColumns+` FROM work_item_file
		WHERE work_item_id = $1 AND workspace_id = $2 AND state <> 'dropped' ORDER BY seq`, workItemID, s.workspaceID)
	out, err := collect(rows, err, scanWorkItemFile)
	if err != nil {
		return nil, fmt.Errorf("list the files of work item %s: %w", workItemID, err)
	}
	return out, nil
}

// PendingWorkItemFiles returns the files of a work item that the branch must still add.
func (s *Store) PendingWorkItemFiles(ctx context.Context, workItemID string) ([]WorkItemFile, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+workItemFileColumns+` FROM work_item_file
		WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'pending' ORDER BY seq`, workItemID, s.workspaceID)
	out, err := collect(rows, err, scanWorkItemFile)
	if err != nil {
		return nil, fmt.Errorf("list the pending files of work item %s: %w", workItemID, err)
	}
	return out, nil
}

// EarlierPendingRecordFiles counts the decision files that other open work items of the same
// repository still have to add to the same directory and that were attached before the file
// with the id. Such a file takes a number before this one, so two records of one approval
// never get the same number.
func (s *Store) EarlierPendingRecordFiles(ctx context.Context, f WorkItemFile) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM work_item_file o
		JOIN work_item ow ON ow.id = o.work_item_id AND ow.workspace_id = o.workspace_id
		JOIN work_item tw ON tw.id = $1 AND tw.workspace_id = o.workspace_id
		WHERE o.workspace_id = $2 AND o.kind = 'decision' AND o.state = 'pending' AND o.target = $3
		  AND o.work_item_id <> $1 AND ow.repository_id = tw.repository_id
		  AND ow.deleted_at IS NULL AND ow.phase NOT IN ('done', 'cancelled')
		  AND o.seq < (SELECT seq FROM work_item_file WHERE id = $4)`,
		f.WorkItemID, s.workspaceID, f.Target, f.ID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count the earlier record files of %s: %w", f.Target, err)
	}
	return n, nil
}

// OpenFileClash reports whether an open work item of the repository holds a file of the kind
// with the target and the slug that is wanted still.
func (s *Store) OpenFileClash(ctx context.Context, repositoryID, kind, target, slug string) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM work_item_file f
			JOIN work_item w ON w.id = f.work_item_id AND w.workspace_id = f.workspace_id
			WHERE f.workspace_id = $1 AND w.repository_id = $2 AND f.kind = $3 AND f.target = $4 AND f.slug = $5
			  AND f.state <> 'dropped' AND w.deleted_at IS NULL AND w.phase NOT IN ('done', 'cancelled'))`,
		s.workspaceID, repositoryID, kind, target, slug).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("look for an open file %s: %w", target, err)
	}
	return found, nil
}

// RebasePipelineFiles sets the base blob of the pending pipeline files of a work item to blob.
// The owner chose to replace the newer file, so the file is decided against that version now.
func (s *Store) RebasePipelineFiles(ctx context.Context, itemID, blob string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE work_item_file SET base_blob = $3
		WHERE work_item_id = $1 AND workspace_id = $2 AND kind = 'pipeline' AND state = 'pending'`,
		itemID, s.workspaceID, blob); err != nil {
		return fmt.Errorf("rebase the pipeline files of work item %s: %w", itemID, err)
	}
	return nil
}

// dropFiles marks the pending files of a work item as dropped. The caller holds the lock of
// the work item.
func (s *Store) dropFiles(ctx context.Context, tx pgx.Tx, workItemID string) error {
	_, err := tx.Exec(ctx, `UPDATE work_item_file SET state = 'dropped'
		WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'pending'`, workItemID, s.workspaceID)
	return err
}

// Bounds of what a plan brief carries of the records.
const (
	// BriefRecordLimit is the number of accepted records a brief reads.
	BriefRecordLimit = 60
	// BriefRejectedLimit is the number of rejected titles a brief reads.
	BriefRejectedLimit = 20
)

// ProposalTitles returns the titles of the record proposals of a repository that the owner
// decided with the state accepted or rejected, newest first.
func (s *Store) ProposalTitles(ctx context.Context, repositoryID, state string, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT title FROM decision_proposal
		WHERE workspace_id = $1 AND repository_id = $2 AND state = $3 ORDER BY created_at DESC, id LIMIT $4`,
		s.workspaceID, repositoryID, state, limit)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var t string
		err := row.Scan(&t)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the %s record proposals: %w", state, err)
	}
	return out, nil
}

// RejectedTitles returns the titles of the proposals the owner rejected for the repository,
// newest first and at most BriefRejectedLimit.
func (s *Store) RejectedTitles(ctx context.Context, repositoryID string) ([]string, error) {
	return s.ProposalTitles(ctx, repositoryID, "rejected", BriefRejectedLimit)
}

// BriefRecords returns what a brief says of the records of a repository: its accepted records
// and the global accepted ones, the highest number first and at most BriefRecordLimit, the
// global ones last. More says that further accepted records were left out.
func (s *Store) BriefRecords(ctx context.Context, repositoryID string) (own, global []RecordRow, more bool, err error) {
	rows, err := s.pool.Query(ctx, fmt.Sprintf(recordSelect, "''")+`
		WHERE d.workspace_id = $1 AND d.status = 'accepted' AND d.problem = '' AND NOT d.duplicate
			AND (r.id = $2 OR (d.repository_id IS NULL AND d.rule_key = ''))
		ORDER BY (d.repository_id IS NULL AND d.rule_key = ''), (d.rule_key <> ''), d.number DESC, d.path LIMIT $3`,
		s.workspaceID, repositoryID, BriefRecordLimit+1)
	list, err := collect(rows, err, scanRecord)
	if err != nil {
		return nil, nil, false, fmt.Errorf("list the records of a brief: %w", err)
	}
	if len(list) > BriefRecordLimit {
		list, more = list[:BriefRecordLimit], true
	}
	for _, r := range list {
		if r.RepositoryID == "" {
			global = append(global, r)
		} else {
			own = append(own, r)
		}
	}
	return own, global, more, nil
}

// RecordWorkItem describes the work item that adds one record as a file.
type RecordWorkItem struct {
	// RepositoryID is the repository the pull request goes to: the repository of a repository
	// record, or the configuration repository for a global one.
	RepositoryID string
	Title        string
	ChangeTitle  string
	Body         string
	// Target is the directory of the record, which is also the planned path.
	Target     string
	BranchSlug string
	File       NewWorkItemFile
	// CommitType is the type of the commit, docs when empty.
	CommitType string
	// Origin marks a work item that Argus makes by itself. At most one open item per repository
	// holds an origin: a second one fails with ErrOriginOpen.
	Origin string
}

// CreateRecordWorkItem creates a ready work item of type docs that adds one record file, with
// the file attached, in one transaction. When the file promotes an owner decision, that
// decision must not feed another record that is still wanted.
func (s *Store) CreateRecordWorkItem(ctx context.Context, w RecordWorkItem) (WorkItemInfo, error) {
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		created, _, err := s.createRecordWorkItemTx(ctx, tx, w)
		id = created
		return err
	})
	if isConstraint(err, "work_item_open_origin_idx") {
		return WorkItemInfo{}, ErrOriginOpen
	}
	if err != nil {
		return WorkItemInfo{}, fmt.Errorf("create the work item of a record: %w", err)
	}
	return s.GetWorkItemInfo(ctx, id)
}

// createRecordWorkItemTx is CreateRecordWorkItem inside a transaction. It returns the id of the
// work item and its file.
func (s *Store) createRecordWorkItemTx(ctx context.Context, tx pgx.Tx, w RecordWorkItem) (string, WorkItemFile, error) {
	if w.File.DecisionID != "" {
		var repo string
		if err := tx.QueryRow(ctx, `SELECT repository_id FROM decision WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			w.File.DecisionID, s.workspaceID).Scan(&repo); err != nil {
			return "", WorkItemFile{}, notFound(err)
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_file f JOIN work_item i ON i.id = f.work_item_id
				AND i.workspace_id = f.workspace_id
			WHERE f.decision_id = $1 AND f.workspace_id = $2 AND f.state <> 'dropped' AND i.deleted_at IS NULL)`,
			w.File.DecisionID, s.workspaceID).Scan(&taken); err != nil {
			return "", WorkItemFile{}, err
		}
		if taken {
			return "", WorkItemFile{}, ErrRecordPromoted
		}
	}
	created, err := s.createWorkItem(ctx, tx, core.WorkItem{
		RepositoryID: w.RepositoryID, Title: w.Title, Priority: core.PriorityNormal, Phase: core.PhaseReady,
		Next: core.StepImplement, PlannedPaths: []string{w.Target}, Limits: core.DefaultLimits(),
	})
	if err != nil {
		return "", WorkItemFile{}, err
	}
	commitType := w.CommitType
	if commitType == "" {
		commitType = "docs"
	}
	if _, err := tx.Exec(ctx, `UPDATE work_item SET body = $2, commit_type = $6, branch_slug = $3, change_title = $4, origin = $7
		WHERE id = $1 AND workspace_id = $5`, created.ID, w.Body, w.BranchSlug, w.ChangeTitle, s.workspaceID, commitType, w.Origin); err != nil {
		return "", WorkItemFile{}, err
	}
	file, err := s.addWorkItemFile(ctx, tx, created.ID, w.File)
	return created.ID, file, err
}

// recordSlot is one proposal of a plan as the plan row stores it.
type recordSlot struct {
	api.ADRProposal
	State  string `json:"state"`
	FileID string `json:"file_id,omitempty"`
}

// States of a proposal of a plan.
const (
	recordSlotProposed = "proposed"
	// recordSlotDiscarded marks a proposal that went away with a plan sent back.
	recordSlotDiscarded = "discarded"
)

// PlanRecord is the decision of the owner on one record proposal of a plan, with the file of
// an accepted one. The server renders the file, so that the text is the one the owner saw.
type PlanRecord struct {
	Accept bool
	// Proposal is the text the owner accepted, or the stored proposal for a rejected one.
	Proposal api.ADRProposal
	// Slice is the key of the slice that carries the file. Only for an accepted proposal.
	Slice string
	Slug  string
	// Content is the exact file. Only for an accepted proposal.
	Content string
	// Item is set for a record of a repository whose settings keep records out of it. The record
	// gets a work item of its own in the configuration repository, and no slice carries it.
	Item *RecordWorkItem
}

// attachment is a file to add to the work item of a slice once the slices exist.
type attachment struct {
	slot int
	rec  PlanRecord
}

// decideRecords applies the owner's choices on the record proposals of a plan. It returns the
// new slots and the files to attach after the slices are created, and it adds docs/decisions
// to the planned paths of the slice of an accepted record, so that slices with records run
// one after the other. The caller holds the work item lock.
func (s *Store) decideRecords(ctx context.Context, tx pgx.Tx, item core.WorkItem, stored PlanRow, a *PlanDecision) ([]recordSlot, []attachment, error) {
	if len(stored.Plan.ADRs) == 0 {
		if len(a.Records) != 0 {
			return nil, nil, ErrRecordDecision
		}
		return nil, nil, nil
	}
	if len(a.Records) != len(stored.Plan.ADRs) {
		return nil, nil, ErrRecordDecision
	}
	slots := make([]recordSlot, len(stored.Plan.ADRs))
	var files []attachment
	for i, p := range stored.Plan.ADRs {
		c := a.Records[i]
		state := "rejected"
		if c.Accept {
			state = "accepted"
			p = c.Proposal
			if c.Content == "" || c.Slug == "" {
				return nil, nil, ErrRecordDecision
			}
			if c.Item == nil && !a.addRecordPath(c.Slice) {
				return nil, nil, ErrRecordDecision
			}
			files = append(files, attachment{slot: i, rec: c})
		}
		key, event := "audit.adrAccepted", "adr_accepted"
		if !c.Accept {
			key, event = "audit.adrRejected", "adr_rejected"
		}
		if err := appendAudit(ctx, tx, s.workspaceID, item.ID, event, "",
			"the owner "+state+" the record proposal: "+p.Title, core.NewMsg(key, "title", p.Title), nil); err != nil {
			return nil, nil, err
		}
		slots[i] = recordSlot{ADRProposal: p, State: state}
	}
	return slots, files, nil
}

// The directories of the decision records: DecisionsPath in a repository, and
// GlobalDecisionsPath in the configuration repository for a record that holds everywhere.
// A slice with a record gets its directory as a planned path.
const (
	DecisionsPath       = "docs/decisions"
	GlobalDecisionsPath = "decisions"
)

// RuleDecisionsPath is the directory in the configuration repository for the records of one
// repository of other people. key is the lower case owner/name.
func RuleDecisionsPath(key string) string { return "repositories/" + key + "/decisions" }

// addRecordPath appends docs/decisions to the planned paths of the slice with the key. It
// reports false when the plan has no such slice.
func (a *PlanDecision) addRecordPath(key string) bool {
	// The slices are copied, so the plan of the caller stays as it was.
	slices := append([]api.Slice{}, a.Plan.Slices...)
	a.Plan.Slices = slices
	for i := range slices {
		if slices[i].Key != key {
			continue
		}
		paths := append([]string{}, slices[i].PlannedPaths...)
		have := false
		for _, p := range paths {
			if p == DecisionsPath {
				have = true
			}
		}
		if !have {
			paths = append(paths, DecisionsPath)
		}
		slices[i].PlannedPaths = paths
		return true
	}
	return false
}

// attachRecords stores the accepted files with the work items of their slices, and the
// decision of the owner on each proposal. ids maps a slice key to its work item.
func (s *Store) attachRecords(ctx context.Context, tx pgx.Tx, item core.WorkItem, slots []recordSlot, files []attachment, ids map[string]string) error {
	fileOf := map[int]string{}
	for _, f := range files {
		if f.rec.Item != nil {
			// The record leaves the repository: a work item of its own in the configuration repository.
			_, file, err := s.createRecordWorkItemTx(ctx, tx, *f.rec.Item)
			if err != nil {
				return err
			}
			fileOf[f.slot] = file.ID
			slots[f.slot].FileID = file.ID
			continue
		}
		id, ok := ids[f.rec.Slice]
		if !ok {
			return ErrRecordDecision
		}
		file, err := s.addWorkItemFile(ctx, tx, id, NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: f.rec.Slug, Content: f.rec.Content})
		if err != nil {
			return err
		}
		fileOf[f.slot] = file.ID
		slots[f.slot].FileID = file.ID
	}
	for i, sl := range slots {
		var file any
		if id, ok := fileOf[i]; ok {
			file = id
		}
		if _, err := tx.Exec(ctx, `INSERT INTO decision_proposal (workspace_id, repository_id, plan_work_item_id, title, state, work_item_file_id)
			VALUES ($1, $2, $3, $4, $5, $6)`, s.workspaceID, item.RepositoryID, item.ID, sl.Title, sl.State, file); err != nil {
			return err
		}
	}
	return nil
}
