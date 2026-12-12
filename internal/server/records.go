package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// recordFilePath matches a file that is a decision record by its name.
var recordFilePath = regexp.MustCompile(`^(?:docs/decisions|decisions|repositories/[^/]+/[^/]+/decisions)/(\d{4})-([a-z0-9]+(?:-[a-z0-9]+)*)\.md$`)

// recordWriteOf indexes one record file. A file that does not parse is kept with its problem.
// The text of the file is data from a repository that other people write to: it is trimmed
// to valid text and capped before it is stored.
func recordWriteOf(path, blob string, src []byte) store.RecordWrite {
	sum := sha256.Sum256(src)
	w := store.RecordWrite{Path: path, BlobSHA: blob, ContentSHA256: hex.EncodeToString(sum[:])}
	if m := recordFilePath.FindStringSubmatch(path); m != nil {
		w.Number, _ = strconv.Atoi(m[1])
		w.Slug = m[2]
	}
	rec, err := knowledge.ParseRecord(path, src)
	if err != nil {
		w.Problem = capRunes(cleanText(err.Error()), maxProblemRunes)
		return w
	}
	w.Title = cleanText(rec.Title)
	w.Status, w.SupersededBy, w.Date = rec.Status, rec.SupersededBy, rec.Date
	w.Summary = cleanText(rec.Summary())
	w.Body = cleanText(knowledge.RecordBody(rec))
	return w
}

// recordProblem is a row for a file that cannot be read at all.
func recordProblem(path, blob, problem string) store.RecordWrite {
	w := store.RecordWrite{Path: path, BlobSHA: blob, Problem: problem}
	if m := recordFilePath.FindStringSubmatch(path); m != nil {
		w.Number, _ = strconv.Atoi(m[1])
		w.Slug = m[2]
	}
	return w
}

// recordWriteOfRow keeps a row of the cache for a file whose blob did not change.
func recordWriteOfRow(r store.RecordRow) store.RecordWrite {
	return store.RecordWrite{Path: r.Path, BlobSHA: r.BlobSHA, ContentSHA256: r.ContentSHA256, Number: r.Number, Slug: r.Slug,
		Title: r.Title, Status: r.Status, SupersededBy: r.SupersededBy, Date: r.Date, Summary: r.Summary, Body: r.Body, Problem: r.Problem}
}

// indexRecords reads the record files of a repository. A file whose blob is as stored needs no
// call. Names in the directory that are no record name are no record and are skipped.
func (s *wsCtx) indexRecords(ctx context.Context, repo store.Repository, finds map[string]github.TreeEntry) ([]store.RecordWrite, error) {
	old, err := s.store.RecordFiles(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(finds))
	for p := range finds {
		if recordFilePath.MatchString(p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	out := make([]store.RecordWrite, 0, len(paths))
	for _, p := range paths {
		e := finds[p]
		if !regular(e) {
			out = append(out, recordProblem(p, e.SHA, "the file is a link, links are not followed"))
			continue
		}
		if o, ok := old[p]; ok && o.BlobSHA == e.SHA {
			out = append(out, recordWriteOfRow(o))
			continue
		}
		if e.Size > knowledge.MaxRecordFile {
			out = append(out, recordProblem(p, e.SHA, fmt.Sprintf("the file is larger than %d KiB", knowledge.MaxRecordFile>>10)))
			continue
		}
		b, err := s.gh.Blob(ctx, repo.Name, e.SHA, knowledge.MaxRecordFile)
		if errors.Is(err, github.ErrTooLarge) {
			out = append(out, recordProblem(p, e.SHA, fmt.Sprintf("the file is larger than %d KiB", knowledge.MaxRecordFile>>10)))
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, recordWriteOf(p, e.SHA, b))
	}
	return out, nil
}

// recordScope names the records a record number is counted in: the records of a repository, the
// global records of the configuration repository (both fields empty) or the records that the
// configuration repository keeps for one repository of other people.
type recordScope struct {
	repositoryID string
	ruleKey      string
}

// fileScope is the scope of an attached record file, from its target directory.
func fileScope(item store.WorkItemInfo, f store.WorkItemFile) recordScope {
	if f.Target == store.GlobalDecisionsPath {
		return recordScope{}
	}
	if key, ok := knowledge.RuleRecordKey(f.Target); ok {
		return recordScope{ruleKey: key}
	}
	return recordScope{repositoryID: item.RepositoryID}
}

// configRecordsOf reads the records of a state of the configuration repository from the files
// that were stored with the state: the global records in decisions, and the records of each
// repository of other people in repositories/<owner>/<name>/decisions.
func configRecordsOf(files []store.ConfigFileRow) []store.RecordWrite {
	var out []store.RecordWrite
	for _, f := range files {
		if !recordFilePath.MatchString(f.Path) {
			continue
		}
		key := ""
		switch {
		case strings.HasPrefix(f.Path, knowledge.GlobalRecordDir+"/"):
		case strings.HasPrefix(f.Path, knowledge.RulesDir+"/"):
			k, ok := knowledge.RuleRecordKey(path.Dir(f.Path))
			if !ok {
				continue
			}
			key = k
		default:
			continue
		}
		var w store.RecordWrite
		if f.Binary || f.Content == nil {
			w = recordProblem(f.Path, "", "the file is not text or is too large to read")
		} else {
			w = recordWriteOf(f.Path, "", f.Content)
		}
		w.RuleKey = key
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ---- the owner API ------------------------------------------------------------------

// toDecisionRecord maps a row of the cache. The text is left out unless withBody is set.
func toDecisionRecord(r store.RecordRow, withBody bool) api.DecisionRecord {
	out := api.DecisionRecord{ID: r.ID, Scope: api.RecordScopeRepository, RepositoryID: r.RepositoryID, RepositoryName: r.RepositoryName,
		Number: r.Number, Title: r.Title, Status: r.Status, SupersededBy: r.SupersededBy, SupersededByID: r.SupersededByID,
		Date: r.Date, Summary: r.Summary, Path: r.Path, SourceURL: sourceURL(r.SourceRepository, r.CommitSHA, r.Path),
		Version: r.CommitSHA, Problem: r.Problem, Duplicate: r.Duplicate, FromConfig: r.RuleKey != ""}
	if r.RepositoryID == "" {
		out.Scope = api.RecordScopeGlobal
		out.RepositoryName = r.SourceRepository
	}
	if withBody {
		out.Body = r.Body
	}
	return out
}

func (s *wsCtx) listDecisionRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.RecordFilter{Scope: q.Get("scope"), RepositoryID: q.Get("repo"), Status: q.Get("status"), Query: searchQuery(q.Get("q"))}
	switch f.Scope {
	case "", api.RecordScopeRepository, api.RecordScopeGlobal:
	default:
		writeError(w, http.StatusBadRequest, "scope must be repository or global")
		return
	}
	switch f.Status {
	case "", knowledge.StatusProposed, knowledge.StatusAccepted, knowledge.StatusSuperseded, knowledge.StatusRejected, knowledge.StatusDeprecated:
	default:
		writeError(w, http.StatusBadRequest, "status must be proposed, accepted, superseded, rejected or deprecated")
		return
	}
	rows, err := s.store.ListRecords(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapSlice(rows, func(x store.RecordRow) api.DecisionRecord { return toDecisionRecord(x, false) }))
}

func (s *wsCtx) getDecisionRecord(w http.ResponseWriter, r *http.Request) {
	row, err := s.store.GetRecord(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDecisionRecord(row, true))
}

// refreshRecords reads the index of a repository again, so that the record numbers of its
// default branch are current. A read that runs already counts, and nothing waits for it.
func (s *wsCtx) refreshRecords(ctx context.Context, repo store.Repository) error {
	if !s.claimRepo(repo.ID) {
		return nil
	}
	defer s.releaseRepo(repo.ID)
	ctx, cancel := context.WithTimeout(ctx, repoKnowledgeTimeout)
	defer cancel()
	return s.indexRepository(ctx, repo, true)
}

// attachedFindings compares the diff of a pull request with the files that the server attached
// to its work item. A file is checked while it is pending. The list of pending files is read
// before the records of the repository are read again, so a file that reached the default
// branch another way, and that the read turns to written, is still checked while its pull
// request is open. The numbers on the base branch come from the cache of the record files,
// which the read has just replaced.
func (s *wsCtx) attachedFindings(ctx context.Context, item store.WorkItemInfo, repo store.Repository, raw string) ([]precheck.Finding, error) {
	files, err := s.store.PendingWorkItemFiles(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return s.pipelineDeleteFindings(ctx, item, repo, raw)
	}
	for _, f := range files {
		if f.Kind == store.FileKindDecision && fileScope(item, f).repositoryID != "" {
			if err := s.refreshRecords(ctx, repo); err != nil {
				return nil, err
			}
			break
		}
	}
	d, err := precheck.Parse(raw)
	if err != nil {
		// CheckRaw reported the diff already.
		return nil, nil
	}
	var out []precheck.Finding
	// The numbers count per directory, so the files of one scope are checked together.
	var scopes []recordScope
	byScope := map[recordScope][]precheck.Attached{}
	var skills []precheck.Attached
	for _, f := range files {
		if f.Kind == store.FileKindSkill {
			// The path is skills/<name>/SKILL.md. The diff must add exactly this file.
			skills = append(skills, precheck.Attached{Target: path.Dir(f.Target), File: path.Base(f.Target), Content: f.Content})
			continue
		}
		if f.Kind != store.FileKindDecision {
			continue
		}
		scope := fileScope(item, f)
		a := precheck.Attached{Target: f.Target, Slug: f.Slug, Content: f.Content, Supersedes: f.Supersedes}
		if f.Supersedes > 0 {
			if old, err := s.store.RecordByNumberIn(ctx, scope.repositoryID, scope.ruleKey, f.Supersedes); err == nil {
				a.OldPath, a.OldStatus = old.Path, old.Status
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		}
		if _, ok := byScope[scope]; !ok {
			scopes = append(scopes, scope)
		}
		byScope[scope] = append(byScope[scope], a)
	}
	for _, scope := range scopes {
		taken, err := s.store.RecordNumbersIn(ctx, scope.repositoryID, scope.ruleKey)
		if err != nil {
			return nil, err
		}
		out = append(out, precheck.CheckAttached(d, byScope[scope], taken)...)
	}
	if len(skills) > 0 {
		out = append(out, precheck.CheckAttached(d, skills, nil)...)
	}
	concept, err := s.conceptFindings(ctx, item, repo, d, files)
	if err != nil {
		return nil, err
	}
	out = append(out, concept...)
	// The default branch may hold a record of the same number that the cache does not know yet.
	numbers, err := s.recordNumberFindings(ctx, repo, d, files)
	if err != nil {
		return nil, err
	}
	return append(out, numbers...), nil
}

// recordNumberFindings checks the number of every attached decision record in the diff against
// the files of the directory at the head of the default branch as it is now, read from GitHub.
// The pre-check of a pull request is bound to its head, so a record that another pull request
// merged since then is not seen by the cache. A record that takes a number which a file of the
// default branch uses is a finding. It returns nothing for a work item without a decision record.
func (s *wsCtx) recordNumberFindings(ctx context.Context, repo store.Repository, d precheck.Diff, files []store.WorkItemFile) ([]precheck.Finding, error) {
	clashes, err := s.recordNumberClashes(ctx, repo, d, files)
	if err != nil {
		return nil, err
	}
	var out []precheck.Finding
	for _, c := range clashes {
		out = append(out, c.finding)
	}
	return out, nil
}

// numberClash is a record file of the diff whose number the default branch uses already.
type numberClash struct {
	// number is the four digits of the number, file the path of the record in the diff.
	number, file string
	finding      precheck.Finding
}

// recordNumberClashes is recordNumberFindings with the number and the file of every clash.
func (s *wsCtx) recordNumberClashes(ctx context.Context, repo store.Repository, d precheck.Diff, files []store.WorkItemFile) ([]numberClash, error) {
	var records []store.WorkItemFile
	for _, f := range files {
		if f.Kind == store.FileKindDecision {
			records = append(records, f)
		}
	}
	if len(records) == 0 {
		return nil, nil
	}
	head, err := s.gh.BranchHead(ctx, repo.Name, repo.DefaultBranch)
	if err != nil {
		return nil, fmt.Errorf("read the head of the default branch of %s: %w", repo.Name, err)
	}
	tree, err := s.gh.Tree(ctx, repo.Name, head, "")
	if err != nil {
		return nil, fmt.Errorf("read the tree of the default branch of %s: %w", repo.Name, err)
	}
	if tree.Truncated {
		return nil, fmt.Errorf("the tree of %s is too large to check the numbers of the records", repo.Name)
	}
	var out []numberClash
	for _, f := range records {
		re := regexp.MustCompile(`^` + regexp.QuoteMeta(f.Target) + `/(\d{4})-` + regexp.QuoteMeta(f.Slug) + `\.md$`)
		for _, df := range d.Files {
			m := re.FindStringSubmatch(df.Path())
			if m == nil || df.Status != precheck.StatusAdded {
				continue
			}
			for _, e := range tree.Entries {
				if e.Type != "blob" || e.Path == df.Path() || path.Dir(e.Path) != f.Target {
					continue
				}
				if len(e.Path) > len(f.Target)+5 && e.Path[len(f.Target)+1:len(f.Target)+5] == m[1] {
					out = append(out, numberClash{number: m[1], file: df.Path(), finding: precheck.Finding{
						Check: precheck.CheckAttachedFile, Severity: precheck.SeverityRed, File: df.Path(),
						Message: fmt.Sprintf("the number %s is taken on the default branch by %s, use the next free number", m[1], e.Path)}})
				}
			}
		}
	}
	return out, nil
}

// pipelineDeleteFindings checks the pull request of a work item that removes one pipeline
// file: the diff must delete exactly that file. The item has no attached file, so it is known
// by its origin and its one planned path.
func (s *wsCtx) pipelineDeleteFindings(ctx context.Context, item store.WorkItemInfo, repo store.Repository, raw string) ([]precheck.Finding, error) {
	if len(item.PlannedPaths) != 1 {
		return nil, nil
	}
	file := item.PlannedPaths[0]
	name := strings.TrimSuffix(strings.TrimPrefix(file, "pipeline/"), ".yaml")
	if !api.PipelineNameRE.MatchString(name) || knowledge.PipelineFile(name) != file {
		return nil, nil
	}
	id, err := s.store.OpenOriginWorkItemID(ctx, repo.ID, pipelineFileOrigin+name)
	if err != nil || id != item.ID {
		return nil, err
	}
	d, err := precheck.Parse(raw)
	if err != nil {
		// CheckRaw reported the diff already.
		return nil, nil
	}
	return precheck.CheckPipelineDelete(d, file), nil
}

// conceptFindings compares the concept file and the pipeline file of the branch with the attached text. The diff
// shows only the changed lines of a replaced file, so the file is read from the tree of the head
// commit and its blob is compared with the blob of the attached text.
func (s *wsCtx) conceptFindings(ctx context.Context, item store.WorkItemInfo, repo store.Repository, d precheck.Diff, files []store.WorkItemFile) ([]precheck.Finding, error) {
	var out []precheck.Finding
	for _, f := range files {
		if f.Kind != store.FileKindConcept && f.Kind != store.FileKindPipeline {
			continue
		}
		if item.HeadSHA == "" {
			return nil, errors.New("the work item has no head commit to read the attached file from")
		}
		tree, err := s.gh.Tree(ctx, repo.Name, item.HeadSHA, "")
		if err != nil {
			return nil, err
		}
		if tree.Truncated {
			out = append(out, precheck.Finding{Check: precheck.CheckAttachedFile, Severity: precheck.SeverityRed, File: f.Target,
				Message: "the tree of the branch is too large to check the attached file"})
			continue
		}
		var head precheck.ConceptFile
		for _, e := range tree.Entries {
			if e.Path == f.Target && e.Type == "blob" {
				head = precheck.ConceptFile{Exists: true, Blob: e.SHA, Mode: e.Mode}
			}
		}
		// The diff and the tree must be of one commit. The pull request must still have the head
		// the tree was read at. When it moved, the check fails and runs again for the new head.
		pr, err := s.gh.GetPR(ctx, repo.Name, item.PRNumber)
		if err != nil {
			return nil, err
		}
		if pr.HeadSHA != item.HeadSHA {
			return nil, fmt.Errorf("the head of the pull request moved from %s to %s during the check", item.HeadSHA, pr.HeadSHA)
		}
		if f.Kind == store.FileKindPipeline {
			out = append(out, precheck.CheckPipelineFile(d, f.Target, f.Content, head)...)
			continue
		}
		out = append(out, precheck.CheckConceptFile(d, f.Target, f.Content, head)...)
	}
	return out, nil
}

// recordTarget is where the records of a repository with its decision records switched off go:
// a directory of the configuration repository.
type recordTarget struct {
	// repositoryID is the configuration repository as a registered repository.
	repositoryID string
	// key is the lower case owner/name of the repository the records are for.
	key string
	// dir is repositories/<key>/decisions.
	dir string
}

// foreignRecordTarget finds the place for the records of a repository whose settings keep
// records out of it. A *recordChoiceError with a message says why there is none. Nothing falls
// back to the repository itself.
func (s *wsCtx) foreignRecordTarget(ctx context.Context, repo store.Repository) (recordTarget, error) {
	noTarget := func() error {
		m := core.NewMsg("err.recordsNoConfigRepo")
		return &recordChoiceError{text: "the settings of the repository keep decision records out of it, and the configuration repository cannot take them: " +
			"set a configuration repository and register it as a repository first", msg: &m}
	}
	key, ok := knowledge.RuleKey(repo.Name)
	if !ok {
		m := core.NewMsg("err.recordsNoKey")
		return recordTarget{}, &recordChoiceError{text: "the name of the repository is no owner/name pair that names a directory of the configuration repository", msg: &m}
	}
	cfg, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && cfg.RepositoryID == "") {
		return recordTarget{}, noTarget()
	}
	if err != nil {
		return recordTarget{}, err
	}
	// The configuration repository takes the work item, so it must be a repository that is not removed.
	if _, err := s.store.GetRepository(ctx, cfg.RepositoryID); errors.Is(err, store.ErrNotFound) {
		return recordTarget{}, noTarget()
	} else if err != nil {
		return recordTarget{}, err
	}
	if cfg.RepositoryID == repo.ID {
		return recordTarget{}, noTarget()
	}
	return recordTarget{repositoryID: cfg.RepositoryID, key: key, dir: knowledge.RuleRecordDir(key)}, nil
}

// globalTarget finds the configuration repository that takes the global proposals of a plan: a
// set configuration repository that is registered and not removed. A *recordChoiceError with a
// message says why there is none. Nothing falls back to another repository.
func (s *wsCtx) globalTarget(ctx context.Context) (string, error) {
	noTarget := func() error {
		m := core.NewMsg("err.globalNoConfigRepo")
		return &recordChoiceError{text: "no usable configuration repository is set, so a global proposal cannot be accepted: " +
			"set a configuration repository and register it as a repository first", msg: &m}
	}
	cfg, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && cfg.RepositoryID == "") {
		return "", noTarget()
	}
	if err != nil {
		return "", err
	}
	if _, err := s.store.GetRepository(ctx, cfg.RepositoryID); errors.Is(err, store.ErrNotFound) {
		return "", noTarget()
	} else if err != nil {
		return "", err
	}
	return cfg.RepositoryID, nil
}

// recordChoiceError is a request that does not fit the record proposals of a plan.
type recordChoiceError struct {
	text string
	msg  *core.Msg
}

func (e *recordChoiceError) Error() string { return e.text }

func needsDecision() *recordChoiceError {
	m := core.NewMsg("err.adrNeedsDecision")
	return &recordChoiceError{text: "decide on every record proposal of the plan", msg: &m}
}

// sameText reports whether two proposals hold the same text. The slice is no text.
func sameText(a, b api.ADRProposal) bool {
	a.Slice, b.Slice = "", ""
	return a == b
}

// planRecords checks the choices of the owner on the record proposals of a plan and renders
// the file of every accepted one. The file holds the text the owner saw, so an edit of the
// owner is in it. rewrote says that the owner changed a text. date is the day of the approval.
//
// target is set for a repository whose settings keep records out of it. An accepted record then
// gets a work item of its own in the configuration repository, and no slice carries it.
//
// A global proposal always gets such a work item, in the configuration repository globalRepo, with
// the file in decisions/. The owner cannot turn a proposal global or local by an edit.
func planRecords(plan api.Plan, stored []api.ADRProposal, choices []api.ADRChoice, date string, target *recordTarget, globalRepo string) (out []store.PlanRecord, rewrote bool, err error) {
	switch {
	case len(stored) == 0 && len(choices) > 0:
		m := core.NewMsg("err.noADRProposals")
		return nil, false, &recordChoiceError{text: "the plan proposes no record", msg: &m}
	case len(stored) > 0 && len(choices) != len(stored):
		return nil, false, needsDecision()
	}
	keys := make(map[string]bool, len(plan.Slices))
	for _, sl := range plan.Slices {
		keys[sl.Key] = true
	}
	for i, c := range choices {
		p := stored[i]
		switch c.Decision {
		case api.ADRAccept:
			if c.Proposal != nil {
				edit := *c.Proposal
				edit.Global = p.Global
				if p.Global {
					edit.Slice = ""
				}
				if err := edit.Validate(); err != nil {
					return nil, false, &recordChoiceError{text: err.Error()}
				}
				if !sameText(edit, p) {
					rewrote = true
				}
				p = edit
			}
			// A plan without a slice, as the learnings step has it, accepts global records only.
			key := p.Slice
			if key == "" && len(plan.Slices) > 0 {
				key = plan.Slices[0].Key
			}
			leaves := p.Global || target != nil
			if !leaves && !keys[key] {
				return nil, false, &recordChoiceError{text: fmt.Sprintf("the slice %q of a record is no slice of the plan", key)}
			}
			slug := knowledge.Slug(p.Title)
			content, err := knowledge.RenderProposal(p, slug, date)
			if err != nil {
				return nil, false, &recordChoiceError{text: err.Error()}
			}
			rec := store.PlanRecord{Accept: true, Proposal: p, Slice: key, Slug: slug, Content: content}
			if leaves {
				repoID, dir := globalRepo, knowledge.GlobalRecordDir
				if !p.Global {
					repoID, dir = target.repositoryID, target.dir
				}
				title := strings.TrimSpace(p.Title)
				rec.Item = &store.RecordWorkItem{
					RepositoryID: repoID, Title: "Record decision: " + title,
					ChangeTitle: "record decision: " + cutWords(oneLine(title), 48),
					Body:        recordWorkItemBody(dir, 0), Target: dir, BranchSlug: recordBranchSlug(slug),
					File: store.NewWorkItemFile{Kind: store.FileKindDecision, Target: dir, Slug: slug, Content: content},
				}
			}
			out = append(out, rec)
		case api.ADRReject:
			if c.Proposal != nil {
				return nil, false, &recordChoiceError{text: "a record proposal that is rejected takes no text"}
			}
			out = append(out, store.PlanRecord{Proposal: p})
		default:
			return nil, false, needsDecision()
		}
	}
	return out, rewrote, nil
}

// recordBranchSlug is the branch slug of the work item of a record.
func recordBranchSlug(slug string) string {
	out := commitrules.CutSlug("decision-"+slug, commitrules.MaxSlug)
	if !commitrules.ValidSlug(out) {
		return "decision-record"
	}
	return out
}

// recordWorkItemBody is the body of the work item of a record. The text of the record itself
// travels as the attached file.
func recordWorkItemBody(dir string, supersedes int) string {
	body := "Add one decision record to `" + dir + "/`. The file is attached to this job and holds the exact text.\n\nChange no other file."
	if supersedes > 0 {
		body += fmt.Sprintf(" The record %04d is replaced: only its status line changes.", supersedes)
	}
	return body + "\n"
}

// createDecisionRecord is the route "New record" and "Promote". It makes a work item that adds
// the record as a file. A global record goes to the configuration repository and takes effect
// when its state is activated.
func (s *wsCtx) createDecisionRecord(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.NewDecisionRecord
	if !decode(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	repositoryID, dir, scopeRepo, scopeKey := req.RepositoryID, knowledge.RecordDir, req.RepositoryID, ""
	// decisionRepo is the repository an owner decision must belong to.
	decisionRepo := req.RepositoryID
	if req.Scope == api.RecordScopeGlobal {
		cfg, err := s.store.GetConfigRepo(ctx)
		if errors.Is(err, store.ErrNotFound) || (err == nil && cfg.RepositoryID == "") {
			writeErrorMsg(w, http.StatusConflict, "no configuration repository is set, so a global record has no place to go", core.NewMsg("err.noConfigRepo"))
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		repositoryID, dir, scopeRepo = cfg.RepositoryID, knowledge.GlobalRecordDir, ""
	} else if repo, err := s.store.GetRepository(ctx, repositoryID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "repository_id names no repository")
			return
		}
		s.fail(w, r, err)
		return
	} else if !repo.Policy.WriteDecisions {
		// The settings keep the record out of the repository. It goes to the configuration
		// repository, into the directory of this repository.
		target, err := s.foreignRecordTarget(ctx, repo)
		var bad *recordChoiceError
		switch {
		case errors.As(err, &bad):
			writeErrorMsg(w, http.StatusConflict, bad.text, *bad.msg)
			return
		case err != nil:
			s.fail(w, r, err)
			return
		}
		repositoryID, dir, scopeRepo, scopeKey = target.repositoryID, target.dir, "", target.key
	}
	if req.DecisionID != "" {
		d, err := s.store.GetDecision(ctx, req.DecisionID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "decision_id names no decision")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if req.Scope != api.RecordScopeGlobal && d.RepositoryID != decisionRepo {
			writeError(w, http.StatusBadRequest, "the decision belongs to another repository than the record")
			return
		}
	}
	if req.Supersedes > 0 {
		old, err := s.store.RecordByNumberIn(ctx, scopeRepo, scopeKey, req.Supersedes)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
		if err != nil || old.Status != knowledge.StatusAccepted {
			writeErrorMsg(w, http.StatusConflict, "the record to replace is not an accepted record of the scope", core.NewMsg("err.recordSupersedes"))
			return
		}
	}
	slug := knowledge.Slug(req.Title)
	content, err := knowledge.RenderProposal(req.ADRProposal, slug, s.now().UTC().Format("2006-01-02"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	title := strings.TrimSpace(req.Title)
	item, err := s.store.CreateRecordWorkItem(ctx, store.RecordWorkItem{
		RepositoryID: repositoryID, Title: "Record decision: " + title, ChangeTitle: "record decision: " + cutWords(oneLine(title), 48),
		Body: recordWorkItemBody(dir, req.Supersedes), Target: dir, BranchSlug: recordBranchSlug(slug),
		File: store.NewWorkItemFile{Kind: store.FileKindDecision, Target: dir, Slug: slug, Content: content,
			Supersedes: req.Supersedes, DecisionID: req.DecisionID},
	})
	switch {
	case errors.Is(err, store.ErrRecordPromoted):
		writeErrorMsg(w, http.StatusConflict, "the decision is already promoted to a record", core.NewMsg("err.recordPromoted"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.DecisionRecordCreated{WorkItemID: item.ID})
}
