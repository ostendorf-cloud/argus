package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// repoKnowledgeEvery is how often the loop reads the index of a repository again.
	repoKnowledgeEvery = 15 * time.Minute
	// repoKnowledgeTimeout bounds one read of one repository, GitHub calls included.
	repoKnowledgeTimeout = 3 * time.Minute
	// maxConceptFile is the largest docs/concept.md whose text is stored, in bytes.
	maxConceptFile = 128 << 10
	// maxDecisionFiles is how many decision record paths are remembered.
	maxDecisionFiles = knowledge.MaxRecordFiles
	// maxDescriptionRunes and maxProblemRunes cap the text that a repository can put into the index.
	maxDescriptionRunes = knowledge.MaxSkillDescription
	maxProblemRunes     = 300
	// prepareOrigin marks the work item that adds the agent files.
	prepareOrigin = "prepare"
)

// preparePaths are the planned paths of the work item "Prepare this repository". They are the
// files and directories its brief names, and the pre-check for agent configuration accepts
// exactly these.
var preparePaths = []string{"AGENTS.md", "CLAUDE.md", ".claude/skills", ".agents/skills"}

// prepareBrief is the fixed text of the work item that adds the agent files. It is written in
// English because it goes to GitHub with the pull request. The text never depends on the
// repository.
const prepareBrief = `Add the files that tell coding agents how this repository works. Keep every file that exists and add only what is missing.

1. ` + "`AGENTS.md`" + ` in the repository root. Write it from what the repository shows: the commands to build, test and lint, the layout of the directories, and the conventions you find in the code and in the existing documentation. Keep it at most 150 lines. Do not invent a rule. When you are unsure, leave the point out.
2. ` + "`CLAUDE.md`" + ` in the repository root with the single line ` + "`@AGENTS.md`" + `.
3. The directory ` + "`.agents/skills/`" + ` with an empty file ` + "`.gitkeep`" + ` in it.
4. A relative symbolic link ` + "`.claude/skills`" + ` that points at ` + "`../.agents/skills`" + `. Create it with ` + "`ln -s ../.agents/skills .claude/skills`" + ` after you made the directory ` + "`.claude`" + `.

Change no other file.
`

// ---- the flags ----------------------------------------------------------------------

// claimRepo marks the repository as being read. It reports false when a read runs already.
func (s *wsCtx) claimRepo(id string) bool {
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	if s.repoBusy[id] {
		return false
	}
	s.repoBusy[id] = true
	return true
}

func (s *wsCtx) releaseRepo(id string) {
	s.repoMu.Lock()
	delete(s.repoBusy, id)
	s.repoMu.Unlock()
}

func (s *wsCtx) repoRefreshing(id string) bool {
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	return s.repoBusy[id]
}

// ---- the refresh --------------------------------------------------------------------

// startRepoKnowledgeSweep reads, in the background, the index of every repository whose last
// read is older than repoKnowledgeEvery. It returns at once: a slow or failing GitHub holds up
// neither the pass of this workspace nor the pass of another one, and no lock or transaction
// is held while GitHub is called. One sweep runs per workspace at a time.
func (s *wsCtx) startRepoKnowledgeSweep(ctx context.Context) {
	if !s.repoSweeping.CompareAndSwap(false, true) {
		return
	}
	due, err := s.store.RepositoriesDueForKnowledge(ctx, s.now().Add(-repoKnowledgeEvery))
	if err != nil || len(due) == 0 {
		if err != nil {
			s.logger().Error("tick: list the repositories due for a read of their files", "workspace", s.id, "error", err)
		}
		s.repoSweeping.Store(false)
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer s.repoSweeping.Store(false)
		for _, repo := range due {
			if ctx.Err() != nil {
				return
			}
			if !s.claimRepo(repo.ID) {
				continue
			}
			s.refreshClaimed(ctx, repo, false)
			s.releaseRepo(repo.ID)
		}
	}()
}

// startRepoRefresh reads the index of one repository in the background, for an event: the
// repository was added, or Argus merged a pull request there. A read that runs already is
// enough, so the call then does nothing.
func (s *wsCtx) startRepoRefresh(ctx context.Context, repo store.Repository, force bool) {
	if !s.claimRepo(repo.ID) {
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer s.releaseRepo(repo.ID)
		s.refreshClaimed(ctx, repo, force)
	}()
}

// refreshRepoNow reads the index in the calling goroutine, for the button. It reports false
// without reading when another read of the repository runs already.
func (s *wsCtx) refreshRepoNow(ctx context.Context, repo store.Repository) (ran bool) {
	if !s.claimRepo(repo.ID) {
		return false
	}
	defer s.releaseRepo(repo.ID)
	s.refreshClaimed(ctx, repo, true)
	return true
}

// refreshClaimed reads the repository once and stores the outcome. The caller holds the flag
// of the repository. The files come from a repository that other people can write to, so a
// panic in the reading must not end the server.
func (s *wsCtx) refreshClaimed(ctx context.Context, repo store.Repository, force bool) {
	ctx, cancel := context.WithTimeout(ctx, repoKnowledgeTimeout)
	defer cancel()
	record := func(msg string) {
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer rcancel()
		err := s.store.RecordRepoCheck(rctx, repo.ID, store.RepoCheck{At: s.now(), Err: msg})
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.logger().Error("store the read of a repository", "workspace", s.id, "repository", repo.Name, "error", err)
		}
	}
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		// The log gets the type of the value and the stack, never its content.
		s.logger().Error("the read of the files of a repository panicked", "workspace", s.id, "repository", repo.Name,
			"type", fmt.Sprintf("%T", rec), "stack", string(debug.Stack()))
		record(api.RepoErrUnexpected)
	}()
	if err := s.indexRepository(ctx, repo, force); err != nil {
		s.logger().Warn("read the files of a repository failed", "workspace", s.id, "repository", repo.Name, "error", err)
		record(repoErrorCode(err))
	}
}

// repoErrorCode names the cause of a failed read. Only the code is stored and shown, and the
// web app has a text for each code. What GitHub said stays in the log.
func repoErrorCode(err error) string {
	switch {
	case errors.Is(err, errTreeTruncated):
		return api.RepoErrTruncated
	case errors.Is(err, ErrNoGitHubToken):
		return api.RepoErrToken
	case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrUnauthorized):
		return api.RepoErrNotFound
	case errors.Is(err, github.ErrRateLimited):
		return api.RepoErrRateLimited
	}
	return api.RepoErrFailed
}

var errTreeTruncated = errors.New("the repository has too many files for GitHub to list them in one answer")

// treeFinds is what one pass over the tree found.
type treeFinds struct {
	agents, claude, link bool
	agentsLink           bool
	claudeLink           bool
	concept              *github.TreeEntry
	// decisions are the files of docs/decisions and the links in it, by path.
	decisions map[string]github.TreeEntry
	dirs      map[string]*skillDir
}

// skillDir is a directory under .agents/skills.
type skillDir struct {
	name  string
	skill *github.TreeEntry
	// files are the entries below the directory, by path relative to it, SKILL.md included.
	files map[string]github.TreeEntry
	links int
}

func regular(e github.TreeEntry) bool {
	return e.Type == "blob" && (e.Mode == github.ModeFile || e.Mode == github.ModeExecutable)
}

func link(e github.TreeEntry) bool { return e.Type == "blob" && e.Mode == github.ModeSymlink }

const skillsDir = ".agents/skills/"

// findInTree sorts the entries of a tree into what the index cares about. A SKILL.md that is
// not a regular file, a link for example, is not a skill, so a link is never followed.
func findInTree(entries []github.TreeEntry) treeFinds {
	f := treeFinds{decisions: map[string]github.TreeEntry{}, dirs: map[string]*skillDir{}}
	for i := range entries {
		e := entries[i]
		switch {
		case e.Path == "AGENTS.md" && (regular(e) || link(e)):
			f.agents, f.agentsLink = true, link(e)
		case e.Path == "CLAUDE.md" && (regular(e) || link(e)):
			f.claude, f.claudeLink = true, link(e)
		case e.Path == ".claude/skills" && link(e):
			f.link = true
		case e.Path == "docs/concept.md" && regular(e):
			f.concept = &entries[i]
		case (regular(e) || link(e)) && path.Dir(e.Path) == knowledge.RecordDir && strings.HasSuffix(e.Path, ".md"):
			if len(f.decisions) < maxDecisionFiles {
				f.decisions[e.Path] = e
			}
		case strings.HasPrefix(e.Path, skillsDir):
			rel := strings.TrimPrefix(e.Path, skillsDir)
			name, inner, ok := strings.Cut(rel, "/")
			if !ok || name == "" || len(name) > 255 || !utf8.ValidString(name) {
				continue
			}
			d := f.dirs[name]
			if d == nil {
				d = &skillDir{name: name, files: map[string]github.TreeEntry{}}
				f.dirs[name] = d
			}
			switch {
			case e.Type == "tree":
			case regular(e):
				d.files[inner] = e
				if inner == knowledge.SkillFile {
					d.skill = &entries[i]
				}
			default:
				// A link, or a submodule. Neither is followed.
				d.links++
			}
		}
	}
	return f
}

// dirProblem says what is wrong with a skill directory by its entries alone.
func dirProblem(d *skillDir) string {
	total := int64(0)
	for rel, e := range d.files {
		total += e.Size
		if strings.Count(rel, "/")+1 > knowledge.MaxSkillDepth {
			return fmt.Sprintf("a file is nested deeper than %d levels", knowledge.MaxSkillDepth)
		}
	}
	switch {
	case d.links > 0:
		return "the skill directory holds a link, links are not followed"
	case len(d.files) > knowledge.MaxSkillDirFiles:
		return fmt.Sprintf("the skill has %d files, the limit is %d", len(d.files), knowledge.MaxSkillDirFiles)
	case total > knowledge.MaxSkillDirBytes:
		return fmt.Sprintf("the skill is larger than %d KiB", knowledge.MaxSkillDirBytes>>10)
	}
	return ""
}

// dirSignature is a digest of the entries of a skill directory, so a change in a file next to
// SKILL.md shows although the blob of SKILL.md is the same.
func dirSignature(d *skillDir) string {
	names := make([]string, 0, len(d.files))
	for rel := range d.files {
		names = append(names, rel)
	}
	sort.Strings(names)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "links=%d\n", d.links)
	for _, rel := range names {
		e := d.files[rel]
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\n", rel, e.Mode, e.SHA, e.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// indexRepository reads the tree of the default branch and stores what it finds. A tree that
// did not change costs one call and no blob. A blob is read only when its sha differs from the
// stored one. Nothing is stored when a call fails or the tree is truncated, so the old rows stay.
func (s *wsCtx) indexRepository(ctx context.Context, repo store.Repository, force bool) error {
	prev, err := s.store.GetRepoKnowledge(ctx, repo.ID)
	if err != nil {
		return err
	}
	etag := prev.TreeETag
	if force {
		etag = ""
	}
	tree, err := s.gh.Tree(ctx, repo.Name, repo.DefaultBranch, etag)
	if err != nil {
		return err
	}
	if tree.NotModified {
		return s.store.RecordRepoCheck(ctx, repo.ID, store.RepoCheck{At: s.now()})
	}
	if tree.Truncated {
		return errTreeTruncated
	}
	// The head is read right after the tree. A push in between makes the links point at a
	// slightly newer commit, which is harmless.
	head, err := s.gh.BranchHead(ctx, repo.Name, repo.DefaultBranch)
	if err != nil {
		return err
	}
	finds := findInTree(tree.Entries)

	old, err := s.store.RepoSkills(ctx, repo.ID)
	if err != nil {
		return err
	}
	oldByName := make(map[string]store.RepoSkill, len(old))
	for _, k := range old {
		oldByName[k.Name] = k
	}

	w := store.RepoKnowledgeWrite{HeadSHA: head, TreeETag: tree.ETag, HasAgentsMD: finds.agents, HasClaudeMD: finds.claude, AgentsMDLink: finds.agentsLink, ClaudeMDLink: finds.claudeLink,
		HasSkillsLink: finds.link, DecisionBlobs: map[string]string{}, At: s.now()}
	for p, e := range finds.decisions {
		w.DecisionBlobs[p] = e.SHA
	}
	records, err := s.indexRecords(ctx, repo, finds.decisions)
	if err != nil {
		return err
	}

	names := make([]string, 0, len(finds.dirs))
	for name, d := range finds.dirs {
		if d.skill != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) > knowledge.MaxSkillsPerRepository {
		w.Note = fmt.Sprintf("%d skills found, only the first %d by name are indexed", len(names), knowledge.MaxSkillsPerRepository)
		names = names[:knowledge.MaxSkillsPerRepository]
	}
	skills := make([]store.RepoSkill, 0, len(names))
	for _, name := range names {
		k, err := s.indexSkill(ctx, repo.Name, finds.dirs[name], oldByName)
		if err != nil {
			return err
		}
		skills = append(skills, k)
	}

	if c := finds.concept; c != nil {
		w.ConceptBlob = c.SHA
		switch {
		case prev.ConceptBlob == c.SHA:
			w.ConceptText = prev.ConceptText
		case c.Size > maxConceptFile:
			// Too large to keep. The blob stays, so a later change of it is seen.
		default:
			b, err := s.gh.Blob(ctx, repo.Name, c.SHA, maxConceptFile)
			switch {
			case errors.Is(err, github.ErrTooLarge):
			case err != nil:
				return err
			default:
				w.ConceptText = cleanText(string(b))
			}
		}
	}
	// The write is one transaction. A repository removed meanwhile has no row any more.
	err = s.store.ReplaceRepoKnowledge(ctx, repo.ID, w, skills, records)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// indexSkill reads one skill. A skill whose SKILL.md blob and directory are as stored needs no
// call. A skill with an error is indexed with its problem, never with its body, and is never used.
func (s *wsCtx) indexSkill(ctx context.Context, repo string, d *skillDir, old map[string]store.RepoSkill) (store.RepoSkill, error) {
	sig := dirSignature(d)
	k := store.RepoSkill{Name: cleanText(d.name), Path: skillsDir + d.name + "/" + knowledge.SkillFile, BlobSHA: d.skill.SHA,
		DirSig: sig, FileCount: len(d.files), Metadata: json.RawMessage("{}")}
	for _, e := range d.files {
		k.Bytes += int(e.Size)
	}
	if o, ok := old[k.Name]; ok && o.BlobSHA == k.BlobSHA && o.DirSig == sig {
		o.Path, o.FileCount, o.Bytes = k.Path, k.FileCount, k.Bytes
		return o, nil
	}
	tree := dirProblem(d)
	if d.skill.Size > knowledge.MaxSkillFile {
		k.Problem = fmt.Sprintf("the file is larger than %d KiB", knowledge.MaxSkillFile>>10)
		return k, nil
	}
	b, err := s.gh.Blob(ctx, repo, d.skill.SHA, knowledge.MaxSkillFile)
	if errors.Is(err, github.ErrTooLarge) {
		k.Problem = fmt.Sprintf("the file is larger than %d KiB", knowledge.MaxSkillFile>>10)
		return k, nil
	}
	if err != nil {
		return k, err
	}
	sk, problems := knowledge.ParseSkill(d.name, map[string][]byte{knowledge.SkillFile: b}, false)
	problem := ""
	if len(problems) > 0 {
		problem = problems[0].Message
		if problems[0].Line > 0 {
			problem = fmt.Sprintf("line %d: %s", problems[0].Line, problem)
		}
	}
	if problem == "" {
		problem = tree
	}
	k.Description = capRunes(cleanText(sk.Description), maxDescriptionRunes)
	k.Problem = capRunes(cleanText(problem), maxProblemRunes)
	if k.Problem != "" {
		// A skill that is never used keeps no body and no metadata in the index.
		return k, nil
	}
	md, err := json.Marshal(nonNilMap(cleanMap(sk.Metadata)))
	if err != nil {
		return k, err
	}
	k.Metadata = md
	k.Tags, k.Paths, k.CIJob = sk.Meta.Tags, sk.Meta.Paths, cleanText(sk.Meta.CIJob)
	k.Body = cleanText(string(sk.Body))
	return k, nil
}

// cleanText makes text safe to store: valid UTF-8 without NUL bytes.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.ReplaceAll(s, "\x00", "")
}

func cleanMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[cleanText(k)] = cleanText(v)
	}
	return out
}

func capRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---- the owner API ------------------------------------------------------------------

// sourceURL is the GitHub URL of a file at a commit. It is empty without a commit.
func sourceURL(repository, commit, file string) string {
	if commit == "" || repository == "" {
		return ""
	}
	segs := strings.Split(file, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "https://github.com/" + repository + "/blob/" + commit + "/" + strings.Join(segs, "/")
}

func toRepoKnowledge(k store.RepoKnowledge, refreshing, prepareOpen bool) api.RepoKnowledge {
	return api.RepoKnowledge{Indexed: k.RefreshedAt != nil, RefreshedAt: k.RefreshedAt, Error: k.Error, Note: k.Note,
		HasAgents: k.HasAgentsMD, HasClaude: k.HasClaudeMD, HasLink: k.HasSkillsLink, InstructionLink: k.AgentsMDLink || k.ClaudeMDLink, SkillCount: k.SkillCount,
		SkillIssues: k.ProblemCount, HasConcept: k.ConceptBlob != "", HeadSHA: k.HeadSHA, Refreshing: refreshing, PrepareOpen: prepareOpen}
}

// repoKnowledgeDetail reads everything the knowledge view of one repository shows.
func (s *wsCtx) repoKnowledgeDetail(ctx context.Context, repo store.Repository) (api.RepoKnowledgeDetail, error) {
	k, err := s.store.GetRepoKnowledge(ctx, repo.ID)
	if err != nil {
		return api.RepoKnowledgeDetail{}, err
	}
	open, err := s.store.OpenOriginWorkItem(ctx, repo.ID, prepareOrigin)
	if err != nil {
		return api.RepoKnowledgeDetail{}, err
	}
	skills, err := s.store.RepoSkills(ctx, repo.ID)
	if err != nil {
		return api.RepoKnowledgeDetail{}, err
	}
	out := api.RepoKnowledgeDetail{RepoKnowledge: toRepoKnowledge(k, s.repoRefreshing(repo.ID), open), Skills: []api.RepoSkill{}}
	for _, sk := range skills {
		out.Skills = append(out.Skills, api.RepoSkill{Name: sk.Name, Path: sk.Path, Description: sk.Description, Tags: nonNil(sk.Tags),
			Paths: nonNil(sk.Paths), CIJob: sk.CIJob, Problem: sk.Problem, SourceURL: sourceURL(repo.Name, k.HeadSHA, sk.Path)})
	}
	return out, nil
}

func (s *wsCtx) getRepoKnowledge(w http.ResponseWriter, r *http.Request) {
	repo, err := s.store.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out, err := s.repoKnowledgeDetail(r.Context(), repo)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// refreshRepoKnowledge is the button "Refresh". It reads the repository now, and answers the
// result. A read that runs already is not started twice: the answer then shows refreshing.
func (s *wsCtx) refreshRepoKnowledge(w http.ResponseWriter, r *http.Request) {
	repo, err := s.store.GetRepository(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.refreshRepoNow(r.Context(), repo)
	out, err := s.repoKnowledgeDetail(r.Context(), repo)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// prepareRepository is the button "Prepare this repository". It makes a work item that adds
// the agent files. Argus does nothing of the kind by itself.
func (s *wsCtx) prepareRepository(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	ctx := r.Context()
	repo, err := s.store.GetRepository(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The item adds AGENTS.md, CLAUDE.md and the folder of the skills. A repository that does
	// not allow one of them gets none.
	if !repo.Policy.WriteAgentFiles || !repo.Policy.WriteSkills {
		writeErrorMsg(w, http.StatusConflict, "the settings of the repository do not allow Argus to write agent files",
			core.NewMsg("err.prepareOff"))
		return
	}
	k, err := s.store.GetRepoKnowledge(ctx, repo.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if k.RefreshedAt != nil && k.Error == "" && k.HasAgentsMD && k.HasClaudeMD && k.HasSkillsLink {
		writeErrorMsg(w, http.StatusConflict, "the repository carries the agent files already", core.NewMsg("err.prepareComplete"))
		return
	}
	item, err := s.store.CreateOriginWorkItem(ctx, core.WorkItem{
		RepositoryID: repo.ID, Title: "Add the agent files", Priority: core.PriorityNormal, Phase: core.PhaseReady,
		Next: core.StepImplement, PlannedPaths: append([]string{}, preparePaths...), Limits: core.DefaultLimits(),
	}, prepareBrief, store.Naming{CommitType: "chore", BranchSlug: "agent-files"}, prepareOrigin)
	if errors.Is(err, store.ErrOriginOpen) {
		writeErrorMsg(w, http.StatusConflict, "a work item that adds the agent files is open already", core.NewMsg("err.prepareOpen"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toWorkItem(item))
}

// conceptOrigin marks the work item that writes the concept file.
const conceptOrigin = "concept"

// conceptBrief is the fixed text of the work item that writes docs/concept.md. It is written in
// English because it goes to GitHub with the pull request. The text never depends on the
// repository.
const conceptBrief = `Write the concept of this repository as the file ` + "`docs/concept.md`" + `.

Describe the goal, the non-goals, the architecture, the main flows and the open points. Write it from the code and the existing documentation only. Do not invent a fact. Mark anything you are unsure of as a question.

Keep the file at most 300 lines. Change no other file.
`

// getConcept answers the concept file as the index shows it. The text is data of the
// repository. Nothing here changes the file: a change goes through a work item.
func (s *wsCtx) getConcept(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, err := s.store.GetRepository(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	k, err := s.store.GetRepoKnowledge(ctx, repo.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.Concept{Text: k.ConceptText, HeadSHA: k.HeadSHA, Exists: k.ConceptBlob != ""}
	if out.Exists {
		out.SourceURL = sourceURL(repo.Name, k.HeadSHA, store.ConceptPath)
	}
	writeJSON(w, http.StatusOK, out)
}

// generateConcept is the button "Generate a concept". It makes a work item that writes
// docs/concept.md from the code. The owner reads the pull request like any other.
func (s *wsCtx) generateConcept(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	ctx := r.Context()
	repo, err := s.store.GetRepository(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !repo.Policy.WriteConcept {
		writeErrorMsg(w, http.StatusConflict, "the settings of the repository do not allow a concept file", core.NewMsg("err.conceptOff"))
		return
	}
	// The file is read again, so a concept that was added a minute ago is seen.
	k, err := s.freshConcept(ctx, repo.ID)
	if err != nil {
		s.logger().Warn("read the concept file before it is generated", "repository", repo.Name, "error", err)
		if k, err = s.store.GetRepoKnowledge(ctx, repo.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if k.ConceptBlob != "" {
		writeErrorMsg(w, http.StatusConflict, "docs/concept.md exists already", core.NewMsg("err.conceptExists"))
		return
	}
	item, err := s.store.CreateOriginWorkItem(ctx, core.WorkItem{
		RepositoryID: repo.ID, Title: "Write the concept", Priority: core.PriorityNormal, Phase: core.PhaseReady,
		Next: core.StepImplement, PlannedPaths: []string{store.ConceptPath}, Limits: core.DefaultLimits(),
	}, conceptBrief, store.Naming{CommitType: "docs", BranchSlug: "concept"}, conceptOrigin)
	if errors.Is(err, store.ErrOriginOpen) {
		writeErrorMsg(w, http.StatusConflict, "a work item that writes the concept is open already", core.NewMsg("err.conceptExists"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toWorkItem(item))
}

var searchToken = regexp.MustCompile(`[\p{L}\p{N}]+`)

// searchQuery turns what the owner typed into a prefix query for to_tsquery: every word must
// match as the start of a word. Only letters and digits survive, so the text cannot be query
// syntax. At most eight words of 64 characters count.
func searchQuery(q string) string {
	var parts []string
	for _, t := range searchToken.FindAllString(strings.ToLower(q), -1) {
		if len(parts) == 8 {
			break
		}
		if utf8.RuneCountInString(t) > 64 {
			t = string([]rune(t)[:64])
		}
		parts = append(parts, t+":*")
	}
	return strings.Join(parts, " & ")
}

// listKnowledge is the search over the skills and the decision records of the active
// configuration state and of every repository. The kind filter allows skill and decision. A
// tag belongs to a skill, so a tag filter leaves the records out.
func (s *wsCtx) listKnowledge(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.KnowledgeFilter{Query: searchQuery(q.Get("q")), Scope: q.Get("scope"), RepositoryID: q.Get("repository_id"), Tag: q.Get("tag")}
	kind := q.Get("kind")
	if kind != "" && kind != api.KnowledgeKindSkill && kind != api.KnowledgeKindDecision {
		writeError(w, http.StatusBadRequest, "kind must be skill or decision")
		return
	}
	if f.Scope != "" && f.Scope != api.KnowledgeGlobal && f.Scope != api.KnowledgeRepository && f.Scope != api.KnowledgeOwner {
		writeError(w, http.StatusBadRequest, "scope must be global, owner or repository")
		return
	}
	ctx := r.Context()
	out := api.KnowledgeList{Items: []api.KnowledgeItem{}}
	if kind != api.KnowledgeKindDecision {
		rows, err := s.store.ListKnowledge(ctx, f)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, k := range rows {
			out.Items = append(out.Items, api.KnowledgeItem{Kind: api.KnowledgeKindSkill, Scope: k.Scope, RepositoryID: k.RepositoryID,
				RepositoryName: k.RepositoryName, Name: k.Name, Description: k.Description, Tags: nonNil(k.Tags), Paths: nonNil(k.Paths),
				CIJob: k.CIJob, SourceURL: sourceURL(k.SourceRepository, k.Version, k.Path), Version: k.Version, Problem: k.Problem})
		}
	}
	// A decision record has no owner scope.
	if kind != api.KnowledgeKindSkill && f.Tag == "" && f.Scope != api.KnowledgeOwner {
		recs, err := s.store.ListRecords(ctx, store.RecordFilter{Scope: f.Scope, RepositoryID: f.RepositoryID, Query: f.Query})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, d := range recs {
			rec := toDecisionRecord(d, false)
			out.Items = append(out.Items, api.KnowledgeItem{Kind: api.KnowledgeKindDecision, Scope: rec.Scope, RepositoryID: rec.RepositoryID,
				RepositoryName: rec.RepositoryName, Name: recordRefOf(rec.Number, rec.Scope == api.RecordScopeGlobal, rec.FromConfig), Description: rec.Summary,
				Tags: []string{}, Paths: []string{}, SourceURL: rec.SourceURL, Version: rec.Version, Problem: rec.Problem,
				ID: rec.ID, Number: rec.Number, Title: rec.Title, Status: rec.Status, Duplicate: rec.Duplicate, FromConfig: rec.FromConfig})
		}
	}
	tags, err := s.store.KnowledgeTags(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out.Tags = nonNil(tags)
	writeJSON(w, http.StatusOK, out)
}
