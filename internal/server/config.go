package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// configCheckEvery is how often the loop checks the configuration repository of a workspace.
	configCheckEvery = 5 * time.Minute
	// configSyncTimeout bounds one check, GitHub calls included.
	configSyncTimeout = 3 * time.Minute
	// configFetchPerSync is the most archives one check downloads. The rest follows in the next check.
	configFetchPerSync = 10
	// configDiffCap is the largest text file whose content is kept for the diff view, in bytes.
	configDiffCap = 100 << 10
	// configHistoryLen is how many lines of the history the overview carries.
	configHistoryLen = 20
)

// ---- the check ----------------------------------------------------------------------

// startConfigSync starts a check of the configuration repository in the background when one is
// due. It returns at once: a slow or failing GitHub holds up neither the pass of this
// workspace nor the pass of another one. The flag of the workspace keeps two checks from
// running at the same time. No lock and no transaction is held while GitHub is called.
func (s *wsCtx) startConfigSync(ctx context.Context) {
	repo, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		s.logger().Error("tick: read the configuration repository", "workspace", s.id, "error", err)
		return
	}
	if repo.CheckedAt != nil && s.now().Sub(*repo.CheckedAt) < configCheckEvery {
		return
	}
	token, ok := s.beginConfigSync(ctx, repo)
	if !ok {
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer s.configSyncStart.CompareAndSwap(token, 0)
		s.syncConfig(ctx, repo, false, token)
	}()
}

// configSyncStuck is how long a check may run before the loop gives it up and says so. It is
// far above configSyncTimeout, which ends a check that waits on GitHub. Tests change it.
var configSyncStuck = 15 * time.Minute

// beginConfigSync takes the flag of the check. It returns the token that the end of the check
// gives back. A check that started more than configSyncStuck ago is given up: its failure is
// stored as the error of the last check, and this check takes its place. The old one may still
// end later and then leaves the flag of the new one alone.
func (s *wsCtx) beginConfigSync(ctx context.Context, repo store.ConfigRepo) (token int64, ok bool) {
	token = time.Now().UnixNano()
	if s.configSyncStart.CompareAndSwap(0, token) {
		return token, true
	}
	cur := s.configSyncStart.Load()
	if cur == 0 || time.Since(time.Unix(0, cur)) < configSyncStuck || !s.configSyncStart.CompareAndSwap(cur, token) {
		return 0, false
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	stuck := store.ConfigCheck{At: s.now(), Kind: api.ConfigErrFailed,
		Err: "the last check did not end within " + configSyncStuck.String() + " and was given up"}
	if err := s.store.RecordConfigCheck(rctx, repo.Repository, stuck); err != nil && !errors.Is(err, store.ErrConfigRepoChanged) {
		s.logger().Error("store the check of the configuration repository", "workspace", s.id, "error", err)
	}
	return token, true
}

// syncConfigNow runs a check in the calling goroutine, for a request of the owner. It reports
// false without checking when another check runs already. The caller sees the result of that
// one in the overview later.
func (s *wsCtx) syncConfigNow(ctx context.Context) (ran bool) {
	repo, err := s.store.GetConfigRepo(ctx)
	if err != nil {
		return false
	}
	token, ok := s.beginConfigSync(ctx, repo)
	if !ok {
		return false
	}
	defer s.configSyncStart.CompareAndSwap(token, 0)
	s.syncConfig(ctx, repo, true, token)
	return true
}

// syncConfig checks the repository once and stores the outcome. The caller holds the flag.
//
// The periodic check sends the ETag of the first page of the tags and reads nothing more when
// it did not change. A tag removed from a later page does not change the first page, so only
// a forced check, the button Check now, reads the whole list and drops such a tag.
//
// The token names this check. A check that was given up, see beginConfigSync, is no longer the
// current one, and its result is dropped, so it never overwrites the result of the new check.
func (s *wsCtx) syncConfig(ctx context.Context, repo store.ConfigRepo, force bool, token int64) {
	ctx, cancel := context.WithTimeout(ctx, configSyncTimeout)
	defer cancel()
	// The check reads files of a repository that other people can write to. A panic in it must
	// not end the server. The log gets the type of the value and the stack, never its content.
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		s.logger().Error("the check of the configuration repository panicked", "workspace", s.id,
			"type", fmt.Sprintf("%T", rec), "stack", string(debug.Stack()))
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer rcancel()
		if s.configSyncStart.Load() != token {
			return
		}
		failed := store.ConfigCheck{At: s.now(), Kind: api.ConfigErrFailed, Err: "the check failed unexpectedly"}
		if err := s.store.RecordConfigCheck(rctx, repo.Repository, failed); err != nil && !errors.Is(err, store.ErrConfigRepoChanged) {
			s.logger().Error("store the check of the configuration repository", "workspace", s.id, "error", err)
		}
	}()
	check, err := s.checkConfigRepo(ctx, repo, force)
	check.At = s.now()
	if err != nil {
		check.ETag, check.TagsTruncated = nil, nil
		check.Kind, check.Err = configErrorOf(err)
		s.logger().Warn("check the configuration repository failed", "workspace", s.id, "repository", repo.Repository, "kind", check.Kind, "error", err)
	}
	// A check that was given up is no longer the current one. Its result is dropped.
	if s.configSyncStart.Load() != token {
		s.logger().Warn("the result of a configuration check that was given up is dropped", "workspace", s.id)
		return
	}
	// The outcome is stored even when the check ran out of time.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer rcancel()
	if err := s.store.RecordConfigCheck(rctx, repo.Repository, check); err != nil {
		if !errors.Is(err, store.ErrConfigRepoChanged) {
			s.logger().Error("store the check of the configuration repository", "workspace", s.id, "error", err)
		}
		return
	}
	if _, err := s.store.PruneConfigStates(rctx); err != nil {
		s.logger().Error("prune the configuration states", "workspace", s.id, "error", err)
	}
}

// configErrorOf says what kind of failure err is and what to tell the owner. The text is fixed
// for each known cause. What GitHub or the archive reader said stays in the log: it can hold
// upstream text, paths and names from a repository that other people write to.
func configErrorOf(err error) (kind, text string) {
	switch {
	case errors.Is(err, ErrNoGitHubToken):
		return api.ConfigErrToken, "the workspace has no usable GitHub token"
	case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrUnauthorized):
		return api.ConfigErrUnreachable, "GitHub does not show the repository to your token"
	case errors.Is(err, context.DeadlineExceeded):
		return api.ConfigErrFailed, "the check ran out of time"
	case errors.Is(err, github.ErrRateLimited):
		return api.ConfigErrFailed, "GitHub limits the requests of your token for now"
	}
	return api.ConfigErrFailed, "GitHub did not answer, or the files could not be read"
}

// refOrder lists the refs of a check in the order their archives are fetched: the head, then
// the tags as GitHub lists them.
type refOrder struct {
	sha string
	ref store.ConfigRef
}

// checkConfigRepo reads the refs of the repository, downloads and checks the archives of the
// commits it does not know and stores the refs. The check it returns holds the ETag and the
// truncation flag to store. The ETag is nil when the stored one must stay because something
// is left for the next check. force makes it ignore the stored ETag.
func (s *wsCtx) checkConfigRepo(ctx context.Context, repo store.ConfigRepo, force bool) (store.ConfigCheck, error) {
	var check store.ConfigCheck
	info, err := s.gh.Repo(ctx, repo.Repository)
	if err != nil {
		return check, err
	}
	etag := repo.TagsETag
	if force {
		etag = ""
	}
	list, err := s.gh.Tags(ctx, repo.Repository, etag)
	if err != nil {
		return check, err
	}
	tags, newETag, notModified := list.Tags, list.ETag, list.NotModified
	if !notModified {
		check.TagsTruncated = &list.Truncated
	}
	head, err := s.gh.BranchHead(ctx, repo.Repository, info.DefaultBranch)
	if err != nil && !errors.Is(err, github.ErrNotFound) {
		return check, err
	}
	states, err := s.store.ListConfigStates(ctx)
	if err != nil {
		return check, err
	}
	known := make(map[string]bool, len(states))
	for _, st := range states {
		known[st.CommitSHA] = true
	}

	var order []refOrder
	if head != "" {
		order = append(order, refOrder{head, store.ConfigRef{Name: info.DefaultBranch, Kind: "head"}})
	}
	if notModified {
		// The list of tags did not change, so the stored states hold it.
		for _, st := range states {
			for _, r := range st.Refs {
				if r.Kind == "tag" {
					order = append(order, refOrder{st.CommitSHA, r})
				}
			}
		}
	} else {
		for _, t := range tags {
			order = append(order, refOrder{t.SHA, store.ConfigRef{Name: t.Name, Kind: "tag"}})
		}
	}
	refs := map[string][]store.ConfigRef{}
	for _, o := range order {
		refs[o.sha] = append(refs[o.sha], o.ref)
	}

	// Each commit is fetched once, with the first ref that names it.
	fetched, left := 0, 0
	var fetchErr error
	for _, o := range order {
		if known[o.sha] {
			continue
		}
		known[o.sha] = true
		if fetchErr != nil || fetched >= configFetchPerSync {
			left++
			continue
		}
		fetched++
		if err := s.fetchConfigState(ctx, repo.Repository, o); err != nil {
			fetchErr = err
			left++
		}
	}
	if err := s.store.SetConfigRefs(ctx, repo.Repository, refs); err != nil {
		return check, err
	}
	if fetchErr != nil {
		return check, fetchErr
	}
	if left == 0 && !notModified {
		check.ETag = &newETag
	}
	return check, nil
}

// fetchConfigState downloads the archive of one commit, checks it and stores the state. No
// transaction is open while GitHub is called. An archive that is too large is stored as an
// invalid state. A failure to download is returned and stores nothing.
func (s *wsCtx) fetchConfigState(ctx context.Context, repository string, o refOrder) error {
	n := store.NewConfigState{CommitSHA: o.sha, RefName: o.ref.Name, RefKind: o.ref.Kind, Refs: []store.ConfigRef{o.ref},
		FetchedAt: s.now()}
	// One byte more than the cap, so the reader of the archive reports the excess itself.
	body, err := s.gh.Tarball(ctx, repository, o.sha, knowledge.MaxTarballCompressed+1)
	switch {
	case errors.Is(err, github.ErrTooLarge):
		return s.storeInvalidState(ctx, repository, n, "the archive of the commit is larger than 5 MiB")
	case err != nil:
		return err
	}
	tree, problems, rerr := knowledge.ReadTarball(body)
	_ = body.Close()
	if errors.Is(rerr, knowledge.ErrLimit) || errors.Is(rerr, github.ErrTooLarge) {
		return s.storeInvalidState(ctx, repository, n, rerr.Error())
	}
	if rerr != nil {
		// A cut connection looks the same as a broken archive. The next check tries again.
		return fmt.Errorf("read the archive of commit %s: %w", o.sha, rerr)
	}
	tree.Commit = o.sha
	st, vproblems := knowledge.Validate(tree)
	problems = append(problems, vproblems...)
	if len(problems) > knowledge.MaxProblems {
		problems = append(problems[:knowledge.MaxProblems], knowledge.Problem{Message: "more problems are left out"})
	}
	n.Valid = !knowledge.HasErrors(problems)
	var bundleBytes []byte
	if n.Valid {
		_, raw, hash, berr := knowledge.Build(tree)
		if berr != nil {
			n.Valid = false
			problems = append(problems, knowledge.Problem{Message: berr.Error()})
		} else {
			bundleBytes, n.BundleHash = raw, hash
		}
	}
	n.Problems = toProblemJSON(problems)
	n.Files = configFiles(tree)
	if n.Valid {
		n.Bundle = bundleBytes
		n.Instructions = st.Instructions
		n.Manifest = mustJSON(st.Manifest)
		n.Settings = json.RawMessage(st.SettingsJSON)
		n.Skills = configSkills(st.Skills)
		n.Pipelines = configPipelines(st.Pipelines)
		for _, rules := range st.Rules {
			n.Skills = append(n.Skills, configSkills(rules.Skills)...)
		}
	}
	return s.storeState(ctx, repository, n)
}

// storeInvalidState stores a state that could not be read at all, with one problem.
func (s *wsCtx) storeInvalidState(ctx context.Context, repository string, n store.NewConfigState, msg string) error {
	n.Valid = false
	n.Problems = toProblemJSON([]knowledge.Problem{{Message: msg}})
	return s.storeState(ctx, repository, n)
}

func (s *wsCtx) storeState(ctx context.Context, repository string, n store.NewConfigState) error {
	_, _, err := s.store.UpsertConfigState(ctx, repository, n)
	return err
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("server: marshal: " + err.Error())
	}
	return b
}

func toProblemJSON(ps []knowledge.Problem) json.RawMessage {
	out := make([]api.ConfigProblem, 0, len(ps))
	for _, p := range ps {
		out = append(out, api.ConfigProblem{Path: p.Path, Line: p.Line, Message: p.Message, Warning: p.Warning})
	}
	return mustJSON(out)
}

// configFiles lists the files of a tree. Text up to the cap keeps its content for the diff view.
func configFiles(tree knowledge.Tree) []store.NewConfigFile {
	paths := make([]string, 0, len(tree.Files))
	for p := range tree.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]store.NewConfigFile, 0, len(paths))
	for _, p := range paths {
		b := tree.Files[p]
		sum := sha256.Sum256(b)
		f := store.NewConfigFile{Path: p, SHA256: hex.EncodeToString(sum[:]), Size: len(b), Binary: !isText(b)}
		if !f.Binary && len(b) <= configDiffCap {
			f.Content = b
			if f.Content == nil {
				f.Content = []byte{}
			}
		}
		out = append(out, f)
	}
	return out
}

// isText reports whether b is valid UTF-8 without a NUL byte.
func isText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return true
}

func configSkills(skills []knowledge.Skill) []store.ConfigSkill {
	out := make([]store.ConfigSkill, 0, len(skills))
	for _, sk := range skills {
		total := 0
		for _, b := range sk.Files {
			total += len(b)
		}
		out = append(out, store.ConfigSkill{Name: sk.Name, Repository: sk.Repository, Path: sk.SourcePath, Description: sk.Description, License: sk.License,
			Compatibility: sk.Compatibility, Metadata: mustJSON(nonNilMap(sk.Metadata)), Tags: sk.Meta.Tags,
			Paths: sk.Meta.Paths, CIJob: sk.Meta.CIJob, Body: string(sk.Body), FileCount: len(sk.Files), Bytes: total})
	}
	return out
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// ---- the owner API ------------------------------------------------------------------

func toConfigState(st store.ConfigState) api.ConfigState {
	out := api.ConfigState{ID: st.ID, CommitSHA: st.CommitSHA, RefName: st.RefName, FetchedAt: st.FetchedAt, Valid: st.Valid,
		Description: st.Description, SkillCount: st.SkillCount, HasInstructions: st.HasInstructions, HookCount: st.HookCount,
		Refs: make([]api.ConfigRef, 0, len(st.Refs)), Problems: []api.ConfigProblem{}, Untagged: true}
	for _, r := range st.Refs {
		out.Refs = append(out.Refs, api.ConfigRef{Name: r.Name, Kind: r.Kind})
		if r.Kind == "tag" {
			out.Untagged = false
		}
	}
	// A bad column is not worth failing the page: the state shows without problems then.
	_ = json.Unmarshal(st.Problems, &out.Problems)
	if out.Problems == nil {
		out.Problems = []api.ConfigProblem{}
	}
	return out
}

// configOverview reads everything the page of the versions shows.
func (s *wsCtx) configOverview(ctx context.Context) (api.ConfigOverview, error) {
	out := api.ConfigOverview{Candidates: []api.ConfigState{}, History: []api.ConfigActivation{}}
	if started := s.configSyncStart.Load(); started != 0 {
		at := time.Unix(0, started).UTC()
		out.Syncing, out.SyncStartedAt = true, &at
	}
	repo, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Repository, out.CheckedAt, out.CheckError, out.CheckErrorKind = repo.Repository, repo.CheckedAt, repo.CheckError, repo.CheckErrorKind
	out.TagsTruncated = repo.TagsTruncated
	states, err := s.store.ListConfigStates(ctx)
	if err != nil {
		return out, err
	}
	for _, st := range states {
		switch {
		case st.ID == repo.ActiveStateID:
			a := toConfigState(st)
			out.Active = &a
		case st.ID == repo.PreviousStateID:
			p := toConfigState(st)
			out.Previous = &p
		case len(st.Refs) > 0:
			out.Candidates = append(out.Candidates, toConfigState(st))
		}
	}
	hist, err := s.store.ConfigHistory(ctx, configHistoryLen)
	if err != nil {
		return out, err
	}
	for _, h := range hist {
		n := 0
		var items []api.LooseItem
		if json.Unmarshal(h.Loosening, &items) == nil {
			n = len(items)
		}
		out.History = append(out.History, api.ConfigActivation{ID: h.ID, Kind: h.Kind, CommitSHA: h.CommitSHA, RefName: h.RefName,
			FromCommitSHA: h.FromCommitSHA, At: h.At, UserID: h.UserID, LooseningCount: n})
	}
	return out, nil
}

func (s *wsCtx) writeConfigOverview(w http.ResponseWriter, r *http.Request) {
	out, err := s.configOverview(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) getConfig(w http.ResponseWriter, r *http.Request) {
	s.writeConfigOverview(w, r)
}

// putConfigRepository names the configuration repository. GitHub must show the repository to
// the token of the user. The repository joins the repositories of the workspace when it is
// not there, because changes of it go through work items like any other repository.
func (s *wsCtx) putConfigRepository(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.ConfigRepositoryUpdate
	if !decode(w, r, &req) {
		return
	}
	if !validRepositoryName(req.Repository) {
		writeError(w, http.StatusBadRequest, "repository must be owner/repo")
		return
	}
	ctx := r.Context()
	info, err := s.gh.Repo(ctx, req.Repository)
	switch {
	case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrUnauthorized):
		writeErrorMsg(w, http.StatusUnprocessableEntity, "GitHub does not show this repository to your token",
			core.NewMsg("err.configRepoUnreachable", "repository", req.Repository))
		return
	case errors.Is(err, ErrNoGitHubToken):
		writeErrorMsg(w, http.StatusConflict, "finish the setup first: the profile needs a GitHub token", core.NewMsg("err.setupIncomplete"))
		return
	case err != nil:
		// The text of GitHub stays in the log. The answer has a fixed text.
		s.logger().Warn("read the configuration repository at GitHub failed", "repository", req.Repository, "error", err)
		if errors.Is(err, github.ErrRateLimited) {
			writeErrorMsg(w, http.StatusServiceUnavailable, "GitHub limits the requests of your token for now, try again later",
				core.NewMsg("err.githubRateLimited"))
			return
		}
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again in a moment", core.NewMsg("err.githubUnreachable"))
		return
	}
	// Use the name as GitHub spells it, so a different case does not make a second repository.
	name := info.FullName
	if name == "" || !validRepositoryName(name) {
		name = req.Repository
	}
	repositoryID, err := s.ensureRepository(ctx, name, info.DefaultBranch)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetConfigRepo(ctx, name, repositoryID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.syncConfigNow(ctx)
	s.writeConfigOverview(w, r)
}

// ensureRepository returns the id of the repository, and adds it first when the workspace
// has none of that name.
func (s *wsCtx) ensureRepository(ctx context.Context, name, defaultBranch string) (string, error) {
	id, err := s.store.CreateRepository(ctx, name)
	if err == nil {
		if defaultBranch != "" && validBranch(defaultBranch) {
			if err := s.store.SetRepositoryDefaultBranch(ctx, id, defaultBranch); err != nil {
				return "", err
			}
		}
		return id, nil
	}
	if !errors.Is(err, store.ErrExists) {
		return "", err
	}
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range repos {
		if r.Name == name {
			return r.ID, nil
		}
	}
	return "", store.ErrNotFound
}

func (s *wsCtx) deleteConfigRepository(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearConfigRepo(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkConfig is the button "Check now".
func (s *wsCtx) checkConfig(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetConfigRepo(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.syncConfigNow(r.Context())
	s.writeConfigOverview(w, r)
}

func (s *wsCtx) getConfigState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.store.GetConfigState(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.ConfigStateDetail{ConfigState: toConfigState(st), Skills: []api.ConfigSkill{}, Files: []api.ConfigFile{}}
	skills, err := s.store.ConfigSkills(ctx, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, k := range skills {
		out.Skills = append(out.Skills, api.ConfigSkill{Name: k.Name, Repository: k.Repository, Description: k.Description, Tags: nonNil(k.Tags), Paths: nonNil(k.Paths),
			CIJob: k.CIJob, FileCount: k.FileCount, Bytes: k.Bytes})
	}
	files, err := s.store.ConfigFiles(ctx, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, f := range files {
		out.Files = append(out.Files, api.ConfigFile{Path: f.Path, Size: f.Size, Binary: f.Binary})
	}
	writeJSON(w, http.StatusOK, out)
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// settingsOfState reads the tool settings and the hook files of the bundle of a state. A
// state that is not active, or none, gives the empty settings.
func (s *wsCtx) settingsOfState(ctx context.Context, stateID string) (knowledge.ToolSettings, map[string]string, error) {
	if stateID == "" {
		return knowledge.ToolSettings{}, nil, nil
	}
	raw, err := s.store.ConfigBundle(ctx, stateID)
	if err != nil {
		return knowledge.ToolSettings{}, nil, err
	}
	var b api.KnowledgeBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return knowledge.ToolSettings{}, nil, fmt.Errorf("decode the bundle of state %s: %w", stateID, err)
	}
	settings := knowledge.ToolSettings{}
	if len(b.Settings) > 0 {
		if settings, err = knowledge.ParseToolSettings(b.Settings); err != nil {
			return knowledge.ToolSettings{}, nil, fmt.Errorf("read the settings of state %s: %w", stateID, err)
		}
	}
	hooks := map[string]string{}
	for _, h := range b.Hooks {
		hooks[h.Path] = string(h.Content)
	}
	return settings, hooks, nil
}

// looseningBetween lists what makes the state next weaker than the state from.
func (s *wsCtx) looseningBetween(ctx context.Context, fromID, nextID string) ([]knowledge.LooseItem, string, error) {
	was, wasHooks, err := s.settingsOfState(ctx, fromID)
	if err != nil {
		return nil, "", err
	}
	now, nowHooks, err := s.settingsOfState(ctx, nextID)
	if err != nil {
		return nil, "", err
	}
	items := knowledge.Loosening(was, now, wasHooks, nowHooks)
	return items, knowledge.LooseningToken(items), nil
}

// pipelinesOfState reads the checked pipelines of a state. An empty id gives none.
func (s *wsCtx) pipelinesOfState(ctx context.Context, stateID string) ([]knowledge.Pipeline, error) {
	if stateID == "" {
		return nil, nil
	}
	rows, err := s.store.ConfigPipelines(ctx, stateID)
	if err != nil {
		return nil, err
	}
	out := make([]knowledge.Pipeline, 0, len(rows))
	for _, row := range rows {
		var p knowledge.Pipeline
		if err := json.Unmarshal(row.Definition, &p); err != nil {
			return nil, fmt.Errorf("decode the pipeline %s of state %s: %w", row.Name, stateID, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// gatesBetween lists the pipeline changes of the state next that can weaken a gate, against the
// state from. An empty from compares with the built-in pipelines.
func (s *wsCtx) gatesBetween(ctx context.Context, fromID, nextID string) ([]knowledge.GateChange, map[string]string, error) {
	was, err := s.pipelinesOfState(ctx, fromID)
	if err != nil {
		return nil, nil, err
	}
	now, err := s.pipelinesOfState(ctx, nextID)
	if err != nil {
		return nil, nil, err
	}
	items := knowledge.GateChanges(was, now)
	return items, knowledge.GateTokens(items), nil
}

func toGateChanges(items []knowledge.GateChange) []api.GateChange {
	out := make([]api.GateChange, 0, len(items))
	for _, i := range items {
		out = append(out, api.GateChange(i))
	}
	return out
}

func toLooseItems(items []knowledge.LooseItem) []api.LooseItem {
	out := make([]api.LooseItem, 0, len(items))
	for _, i := range items {
		out = append(out, api.LooseItem{Kind: i.Kind, Value: i.Value})
	}
	return out
}

// diffConfigState answers what changes when the state replaces the active one.
func (s *wsCtx) diffConfigState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.store.GetConfigState(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repo, err := s.store.GetConfigRepo(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.ConfigDiff{Files: []api.FileDiff{}, Loosening: []api.LooseItem{}, Gates: []api.GateChange{}, GateTokens: map[string]string{}}
	var base map[string]store.ConfigFileRow
	if repo.ActiveStateID != "" {
		active, err := s.store.GetConfigState(ctx, repo.ActiveStateID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out.Against = active.CommitSHA
		rows, err := s.store.ConfigFiles(ctx, active.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		base = indexFiles(rows)
	}
	rows, err := s.store.ConfigFiles(ctx, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out.Files = diffFiles(base, indexFiles(rows))
	if st.Valid {
		items, token, err := s.looseningBetween(ctx, repo.ActiveStateID, st.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out.Loosening, out.LooseningToken = toLooseItems(items), token
		gates, gateTokens, err := s.gatesBetween(ctx, repo.ActiveStateID, st.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out.Gates, out.GateTokens = toGateChanges(gates), gateTokens
	}
	writeJSON(w, http.StatusOK, out)
}

func indexFiles(rows []store.ConfigFileRow) map[string]store.ConfigFileRow {
	m := make(map[string]store.ConfigFileRow, len(rows))
	for _, f := range rows {
		m[f.Path] = f
	}
	return m
}

// diffFiles compares two states by file. A side is shown only for a text file within the cap.
func diffFiles(was, now map[string]store.ConfigFileRow) []api.FileDiff {
	paths := map[string]bool{}
	for p := range was {
		paths[p] = true
	}
	for p := range now {
		paths[p] = true
	}
	names := make([]string, 0, len(paths))
	for p := range paths {
		names = append(names, p)
	}
	sort.Strings(names)
	out := []api.FileDiff{}
	for _, p := range names {
		a, inA := was[p]
		b, inB := now[p]
		d := api.FileDiff{Path: p}
		switch {
		case inA && inB && a.SHA256 == b.SHA256:
			continue
		case !inA:
			d.Status = api.FileAdded
		case !inB:
			d.Status = api.FileRemoved
		default:
			d.Status = api.FileChanged
		}
		show := func(f store.ConfigFileRow) string {
			if f.Binary || f.Content == nil {
				d.Omitted = d.Omitted || f.Size > 0
				d.Binary = d.Binary || f.Binary
				return ""
			}
			return string(f.Content)
		}
		if inA {
			d.Old = show(a)
		}
		if inB {
			d.New = show(b)
		}
		out = append(out, d)
	}
	return out
}

func (s *wsCtx) activateConfigState(w http.ResponseWriter, r *http.Request) {
	s.moveConfigPointer(w, r, store.ConfigActivate)
}

func (s *wsCtx) rollbackConfig(w http.ResponseWriter, r *http.Request) {
	s.moveConfigPointer(w, r, store.ConfigRollback)
}

// moveConfigPointer activates the state of the route, or rolls back to the previous one. The
// loosening list is computed again here from the stored states, never taken from the client.
// The client confirms it with the token of the list it saw. A token for another list, an old
// one included, does not pass.
func (s *wsCtx) moveConfigPointer(w http.ResponseWriter, r *http.Request, kind string) {
	ctx := r.Context()
	var req api.ConfigConfirm
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	repo, err := s.store.GetConfigRepo(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	targetID := r.PathValue("id")
	if kind == store.ConfigRollback {
		targetID = repo.PreviousStateID
		if targetID == "" {
			writeErrorMsg(w, http.StatusConflict, "there is no previous state to go back to", core.NewMsg("err.configNoPrevious"))
			return
		}
	}
	st, err := s.store.GetConfigState(ctx, targetID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !st.Valid {
		writeErrorMsg(w, http.StatusUnprocessableEntity, "the state has errors and cannot be activated", core.NewMsg("err.configStateInvalid"))
		return
	}
	if kind == store.ConfigActivate && st.ID == repo.ActiveStateID {
		writeErrorMsg(w, http.StatusConflict, "the state is active already", core.NewMsg("err.configAlreadyActive"))
		return
	}
	items, token, err := s.looseningBetween(ctx, repo.ActiveStateID, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if token != "" && req.ConfirmLoosening != token {
		writeErrorMsg(w, http.StatusConflict, "the changes that loosen the sandbox, the permissions or the hooks need their own confirmation",
			core.NewMsg("err.configLooseningUnconfirmed"))
		return
	}
	// The pipeline changes that can weaken a gate are computed here again as well. Every group
	// that has changes needs the token of its own list. A rollback goes through the same check.
	_, gateTokens, err := s.gatesBetween(ctx, repo.ActiveStateID, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for group, token := range gateTokens {
		if req.ConfirmGates[group] != token {
			writeErrorMsg(w, http.StatusConflict, "the changes to the review of a pipeline need their own confirmation",
				core.NewMsg("err.configGatesUnconfirmed"))
			return
		}
	}
	// The global records are the records of the state that becomes active. The store replaces
	// them in the same transaction as the move of the pointer.
	files, err := s.store.ConfigFiles(ctx, st.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	user, _ := auth.UserFrom(ctx)
	_, err = s.store.ActivateConfigState(ctx, store.ConfigActivateParams{StateID: st.ID, Kind: kind, ExpectActive: repo.ActiveStateID,
		Loosening: mustJSON(toLooseItems(items)), UserID: user.ID, At: s.now(), Records: configRecordsOf(files)})
	switch {
	case errors.Is(err, store.ErrConfigActiveMoved):
		writeErrorMsg(w, http.StatusConflict, "the active state changed meanwhile, reload the page", core.NewMsg("err.configMoved"))
		return
	case errors.Is(err, store.ErrConfigAlreadyActive):
		writeErrorMsg(w, http.StatusConflict, "the state is active already", core.NewMsg("err.configAlreadyActive"))
		return
	case errors.Is(err, store.ErrConfigNoPrevious):
		writeErrorMsg(w, http.StatusConflict, "there is no previous state to go back to", core.NewMsg("err.configNoPrevious"))
		return
	case errors.Is(err, store.ErrConfigStateInvalid):
		writeErrorMsg(w, http.StatusUnprocessableEntity, "the state has errors and cannot be activated", core.NewMsg("err.configStateInvalid"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.logger().Info("configuration state changed", "workspace", s.id, "kind", kind, "commit", st.CommitSHA, "user", user.ID, "loosening", len(items))
	s.writeConfigOverview(w, r)
}
