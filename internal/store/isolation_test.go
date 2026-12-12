package store

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/intake"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

// isoWS is one workspace with one row of everything. The tag is in every name, so a leak of a
// row shows in the text of a result.
type isoWS struct {
	s      *Store
	id     string
	tag    string
	locale string

	// email, login and pat are the profile email, the GitHub login and the token of the user.
	email, login, pat string
	// profile is a second profile of the user, with a signing key, used by the repository.
	profile    string
	profileKey string

	repo, device string
	token        []byte
	endpoint     string

	// The configuration repository, its active state, the commit and the hash of its bundle.
	cfgRepo, cfgState, cfgCommit, cfgHash string
	// The index of the repository: its head commit, a skill and the tag of that skill. prepare
	// is an open work item with an origin.
	repoHead, repoSkill, repoTag string
	prepare                      WorkItemInfo

	// item has a running run, planItem a proposed plan and an open plan gate card.
	item, planItem core.WorkItem
	run, planRun   Run
	plan           PlanRow
	card           CardInfo
	// parent was sliced into child1 and child2, which waits for child1.
	parent, child1, child2 core.WorkItem
	decision               DecisionInfo
	// repoRecord is a record file of the repository, globalRecord one of the configuration
	// repository. recItem is the work item that adds a record file, recFile the file.
	repoRecord, globalRecord RecordRow
	recItem                  WorkItemInfo
	recFile                  WorkItemFile
	// cancelled has a pending cleanup, done a finished run.
	cancelled, done core.WorkItem
	doneRun         Run
	// earlier is a done item with a merged pull request.
	earlier core.WorkItem
	// branch is held by item. expiredRun has an expired lease. strandedItem runs a step without
	// a run. done has a delete request.
	branch string
	// hookKey is the key of the webhook of repo, delivery a remembered delivery id.
	hookKey, delivery string
	// intakeSource is an api source, intakeItem a new item of it.
	intakeSource, intakeItem string
	expiredItem              core.WorkItem
	expiredRun               Run
	strandedItem             core.WorkItem
}

func ptr[T any](v T) *T { return &v }

// newIsoWS creates the workspace and fills every table of it. The default workspace exists.
func newIsoWS(t *testing.T, d *DB, id, tag, locale string) *isoWS {
	t.Helper()
	ctx := context.Background()
	if id != DefaultWorkspaceID {
		if err := d.CreateWorkspace(ctx, id, "workspace "+tag, nil); err != nil {
			t.Fatal(err)
		}
	}
	w := &isoWS{s: d.Workspace(id), id: id, tag: tag, locale: locale}
	s := w.s
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("workspace %s: %v", id, err)
		}
	}
	now := time.Now().UTC()

	var err error
	w.repo, err = s.CreateRepository(ctx, "org/"+tag)
	must(err)
	concept := "# Concept of " + tag
	must(s.SetRepositoryPause(ctx, w.repo, true))
	// The index of its agent files, and an open item that adds them.
	w.repoHead = fmt.Sprintf("%x", sha1.Sum([]byte("head-"+tag)))
	w.repoSkill, w.repoTag = "skill-repo-"+tag, "tag-"+tag
	must(s.ReplaceRepoKnowledge(ctx, w.repo, RepoKnowledgeWrite{HeadSHA: w.repoHead, TreeETag: `"etag-` + tag + `"`, HasAgentsMD: true,
		ConceptBlob: precheck.GitBlobSHA(concept), ConceptText: concept,
		DecisionBlobs: map[string]string{"docs/decisions/0001-" + tag + ".md": w.repoHead}, At: now},
		[]RepoSkill{{Name: w.repoSkill, Path: ".agents/skills/" + w.repoSkill + "/SKILL.md", BlobSHA: w.repoHead,
			Description: "description of " + tag, Tags: []string{w.repoTag}, Body: "body of " + tag}},
		[]RecordWrite{{Path: "docs/decisions/0001-record-" + tag + ".md", BlobSHA: w.repoHead, ContentSHA256: "sha-record-" + tag, Number: 1,
			Slug: "record-" + tag, Title: "Record of " + tag, Status: "accepted", Date: "2026-12-08", Summary: "summary of " + tag, Body: "body of record " + tag}}))
	var err2 error
	w.prepare, err2 = s.CreateOriginWorkItem(ctx, core.WorkItem{RepositoryID: w.repo, Title: "prepare " + tag, Phase: core.PhaseReady,
		Next: core.StepImplement}, "brief", Naming{CommitType: "chore", BranchSlug: "agent-files"}, "prepare")
	must(err2)

	// A configuration repository with one active state.
	w.cfgRepo = "org/cfg-" + tag
	w.cfgCommit = fmt.Sprintf("%x", sha1.Sum([]byte(tag)))
	w.cfgHash = "bundlehash-" + tag
	cfgRepoID, err := s.CreateRepository(ctx, w.cfgRepo)
	must(err)
	must(s.SetConfigRepo(ctx, w.cfgRepo, cfgRepoID))
	cfg, _, err := s.UpsertConfigState(ctx, w.cfgRepo, NewConfigState{CommitSHA: w.cfgCommit, RefName: "v1-" + tag, RefKind: "tag",
		Refs: []ConfigRef{{Name: "v1-" + tag, Kind: "tag"}}, FetchedAt: now, Valid: true, Bundle: []byte(`{"version":1}`),
		BundleHash: w.cfgHash, Instructions: "rules of " + tag,
		Files: []NewConfigFile{{Path: "AGENTS.md", SHA256: "sha-" + tag, Size: 5, Content: []byte("rules")}},
		Skills: []ConfigSkill{{Name: "skill-" + tag, Description: "a skill", Tags: []string{"t"}, Paths: []string{"a/**"}},
			// A skill that the configuration repository keeps for the repository "org/<tag>".
			{Name: "rule-" + tag, Repository: strings.ToLower("org/" + tag), Path: "repositories/org/" + tag + "/skills/rule-" + tag + "/SKILL.md",
				Description: "a rule", Tags: []string{"t"}}},
		Pipelines: []ConfigPipeline{{Name: "pipe-" + tag, Kind: "development", Description: "pipeline of " + tag,
			Path: "pipeline/pipe-" + tag + ".yaml", Definition: []byte(`{"name":"pipe-` + tag + `"}`)}}})
	must(err)
	w.cfgState = cfg.ID
	_, err = s.ActivateConfigState(ctx, ConfigActivateParams{StateID: cfg.ID, Kind: ConfigActivate, UserID: "user-" + tag, At: now,
		Records: []RecordWrite{{Path: "decisions/0001-global-" + tag + ".md", ContentSHA256: "sha-global-" + tag, Number: 1,
			Slug: "global-" + tag, Title: "Global record of " + tag, Status: "accepted", Date: "2026-12-08", Summary: "global summary of " + tag,
			Body: "global body of " + tag}}})
	must(err)
	records, err := s.ListRecords(ctx, RecordFilter{WithGlobal: true})
	must(err)
	for _, r := range records {
		if r.RepositoryID == "" {
			w.globalRecord = r
		} else {
			w.repoRecord = r
		}
	}
	if w.globalRecord.ID == "" || w.repoRecord.ID == "" {
		t.Fatalf("workspace %s: the record files are missing: %+v", id, records)
	}
	w.device, err = s.CreateDevice(ctx, NewDevice{Name: "device-" + tag, PublicKey: bytes.Repeat([]byte(tag[3:]), 32), Slots: 16})
	must(err)
	w.token = []byte("token-" + tag)
	must(s.CreateEnrolmentToken(ctx, w.token, now.Add(time.Hour)))
	w.endpoint = "https://push.example/" + tag
	must(s.SavePushSubscription(ctx, PushSubscription{Endpoint: w.endpoint, P256dh: "k", Auth: "a"}))
	// A workspace without a locale lets the check of SetOwnerLocaleIfUnset see a write that
	// leaves its own workspace.
	if locale != "" {
		must(s.SetOwnerLocale(ctx, locale))
	}
	must(s.RecordRateLimitsAt(ctx, w.device, []RateLimit{{Type: "seven_day", Status: "allowed", Utilization: ptr(0.4)}}, now))

	newItem := func(title string, phase core.Phase, next core.StepType) core.WorkItem {
		t.Helper()
		started := now
		item, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: w.repo, Title: title + " " + tag, Phase: phase,
			Next: next, StartedAt: &started, Limits: core.DefaultLimits()})
		must(err)
		return item
	}
	startRun := func(item core.WorkItem, step core.StepType) Run {
		t.Helper()
		run, err := s.CreateRun(ctx, item.ID, step, w.device, "", time.Hour)
		must(err)
		return run
	}
	planned := func(item core.WorkItem, run Run, p api.Plan) {
		t.Helper()
		e := scheduler.Event{Kind: scheduler.EventPlanned, Slices: len(p.Slices), Reason: "summary", SHA: "base"}
		_, err := s.DecidePlanned(ctx, item.ID, run.ID, "base", precheck.GitBlobSHA(concept), e, p)
		must(err)
	}

	w.item = newItem("run item", core.PhaseRunning, core.StepImplement)
	w.run = startRun(w.item, core.StepImplement)

	w.planItem = newItem("plan item", core.PhaseRunning, core.StepPlan)
	w.planRun = startRun(w.planItem, core.StepPlan)
	planned(w.planItem, w.planRun, planOf(slice("a")))
	w.plan, err = s.LatestPlan(ctx, w.planItem.ID)
	must(err)
	cards, err := s.ListCardsOf(ctx, w.planItem.ID)
	must(err)
	if len(cards) != 1 {
		t.Fatalf("workspace %s: want one plan gate card, got %d", id, len(cards))
	}
	w.card = cards[0]

	// The user of the workspace, with a profile and a token in the vault.
	for _, q := range []string{
		`INSERT INTO app_user (id, kind, issuer, subject) VALUES ('user-` + tag + `', 'oidc', 'https://issuer.example', 'sub-` + tag + `')`,
		`INSERT INTO user_workspace (user_id, workspace_id) VALUES ('user-` + tag + `', '` + id + `')`,
		`INSERT INTO profile (user_id, is_default) VALUES ('user-` + tag + `', true)`,
	} {
		_, err := d.pool.Exec(ctx, q)
		must(err)
	}
	w.email = "mail-" + tag + "@example.com"
	w.login = "login-" + tag
	w.pat = "ghp_fake_" + tag
	must(s.SetProfile(ctx, "Name "+tag, w.email))
	must(s.SaveToken(ctx, w.pat, TokenRecord{Kind: "classic", GitHubLogin: w.login, GitHubID: 42, Scopes: []string{"repo"}, Repositories: 3}))
	// A second profile with a key, and the repository uses it.
	w.profileKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA" + tag + "KeyKeyKeyKeyKeyKeyKeyKeyKeyKeyKeyKeyKey"
	w.profile, err = s.CreateProfile(ctx, ProfileFields{Label: "Label " + tag, GitName: "Alt " + tag, GitEmail: "alt-" + tag + "@example.com", SigningKey: w.profileKey})
	must(err)
	must(s.SetRepositoryProfile(ctx, w.repo, w.profile))

	w.parent = newItem("parent", core.PhaseRunning, core.StepPlan)
	parentRun := startRun(w.parent, core.StepPlan)
	two := planOf(slice("a"), slice("b", "a"))
	planned(w.parent, parentRun, two)
	_, err = s.ApprovePlan(ctx, w.parent.ID, PlanDecision{Round: 1, Plan: two, Bodies: bodiesOf(two)})
	must(err)
	children, err := s.ListChildren(ctx, w.parent.ID)
	must(err)
	if len(children) != 2 {
		t.Fatalf("workspace %s: want two slices, got %d", id, len(children))
	}
	w.child1, w.child2 = children[0].WorkItem, children[1].WorkItem

	asked := newItem("asked item", core.PhaseRunning, core.StepImplement)
	_, err = s.Decide(ctx, asked.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "Which database?"})
	must(err)
	askedCards, err := s.ListCardsOf(ctx, asked.ID)
	must(err)
	_, err = s.AnswerCard(ctx, askedCards[0].ID, "Use SQLite "+tag)
	must(err)
	decisions, err := s.ListDecisions(ctx, DecisionFilter{})
	must(err)
	for _, dc := range decisions {
		if dc.Answer == "Use SQLite "+tag {
			w.decision = dc
		}
	}
	if w.decision.ID == "" {
		t.Fatalf("workspace %s: the decision is missing", id)
	}
	w.recItem, err = s.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: w.repo, Title: "Record decision: Use SQLite " + tag,
		ChangeTitle: "record decision: Use SQLite", Body: "add the record", Target: DecisionsPath, BranchSlug: "decision-sqlite",
		File: NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "use-sqlite-" + tag, Content: "text of " + tag,
			DecisionID: w.decision.ID}})
	must(err)
	files, err := s.WorkItemFiles(ctx, w.recItem.ID)
	must(err)
	if len(files) != 1 {
		t.Fatalf("workspace %s: want one attached file, got %d", id, len(files))
	}
	w.recFile = files[0]

	w.cancelled = newItem("cancelled item", core.PhaseCancelled, core.StepImplement)
	must(s.RequestCleanup(ctx, w.cancelled.ID))
	// Finished work with a merged pull request, which the search of earlier work finds.
	w.earlier = newItem("passkey login", core.PhaseDone, core.StepImplement)
	must(s.SetPRNumber(ctx, w.earlier.ID, 7))
	// Its learnings step waits for a runner.
	_, err = s.CreateLearning(ctx, w.earlier.ID, api.LearningPending, "", "learnings_queued", core.NewMsg("audit.learningsQueued"))
	must(err)
	w.done = newItem("done item", core.PhaseDone, core.StepImplement)
	w.doneRun = startRun(w.done, core.StepImplement)
	must(s.FinishRunWith(ctx, w.doneRun.ID, RunSucceeded, RunOutcome{Usage: Usage{InputTokens: 10}}))

	// What the checks of the other workspace must not find. An open item holds a branch, the
	// done item has a delete request, one run has an expired lease and one item is stranded.
	w.branch = "feature/" + tag
	must(s.SetBranch(ctx, w.item.ID, w.branch))
	must(s.RequestDelete(ctx, w.done.ID))
	w.expiredItem = newItem("expired item", core.PhaseRunning, core.StepImplement)
	run, err := s.CreateRun(ctx, w.expiredItem.ID, core.StepImplement, w.device, "", time.Millisecond)
	must(err)
	w.expiredRun = run
	w.strandedItem = newItem("stranded item", core.PhaseRunning, core.StepImplement)
	// A webhook of the repository and one remembered delivery.
	hook, _, err := s.CreateWebhook(ctx, w.repo)
	must(err)
	w.hookKey = hook.Key
	must(s.SetWebhookCreated(ctx, w.repo, 1000))
	w.delivery = "delivery-" + tag
	fresh, err := s.RecordWebhookDelivery(ctx, w.delivery, now)
	must(err)
	if !fresh {
		t.Fatalf("workspace %s: the first delivery is a repeat", id)
	}
	// An intake source with a new item.
	src, err := s.CreateIntakeSource(ctx, IntakeSource{Kind: intake.KindAPI, Name: "intake " + tag, RepositoryID: w.repo,
		Mode: intake.ModeInbox, State: intake.SourceActive}, intake.HashKey("key-"+tag), "hint")
	must(err)
	w.intakeSource = src.ID
	_, in, err := s.ReceiveIntake(ctx, src.ID, w.repo, intake.Incoming{ExternalID: "ext-" + tag, Title: "intake item " + tag}, false)
	must(err)
	w.intakeItem = in.ID
	time.Sleep(20 * time.Millisecond)
	return w
}

// markers are the strings that tell a row of this workspace in the text of a result.
func (w *isoWS) markers() []string {
	out := []string{w.repoHead, w.repoSkill, w.repoTag, w.prepare.ID, w.cfgRepo, w.cfgState, w.cfgCommit, w.cfgHash, w.email, w.login, w.pat, w.profile, w.profileKey, "alt-" + w.tag + "@example.com",
		w.repo, w.device, w.endpoint, w.plan.ID, w.branch,
		w.item.ID, w.run.ID, w.planItem.ID, w.planRun.ID, w.card.ID, w.parent.ID, w.child1.ID, w.child2.ID,
		w.decision.ID, w.repoRecord.ID, w.globalRecord.ID, w.recItem.ID, w.recFile.ID, "record-" + w.tag, "global-" + w.tag, "use-sqlite-" + w.tag, w.cancelled.ID, w.done.ID, w.doneRun.ID, w.earlier.ID,
		w.expiredItem.ID, w.expiredRun.ID, w.strandedItem.ID, w.hookKey, w.delivery, "rule-" + w.tag,
		w.intakeSource, w.intakeItem, "ext-" + w.tag, "intake item " + w.tag}
	if w.locale != "" {
		out = append(out, w.locale)
	}
	for _, m := range out {
		if m == "" {
			panic("isolation fixture: an empty marker")
		}
	}
	return out
}

// render is the text of a result for the leak check.
func render(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%+v", v)
	}
	return string(b)
}

// snapshot reads everything the workspace holds, for the check that a call of another
// workspace changed nothing.
func (w *isoWS) snapshot(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	s := w.s
	var parts []any
	add := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("snapshot of %s: %v", w.id, err)
		}
		parts = append(parts, v)
	}
	add(s.ListWorkItemInfos(ctx, true))
	add(s.ListCards(ctx, true))
	add(s.ListDecisions(ctx, DecisionFilter{}))
	add(s.ListRecords(ctx, RecordFilter{}))
	add(s.ListRepositories(ctx))
	add(s.ListDeviceInfos(ctx))
	add(s.ListPushSubscriptions(ctx))
	add(s.ListRateSamples(ctx))
	add(s.StepSettings(ctx))
	add(s.Pauses(ctx))
	add(s.OwnerLocale(ctx))
	add(s.ConceptBlob(ctx, w.repo))
	add(s.LatestPlan(ctx, w.planItem.ID))
	add(s.ListCleanups(ctx, time.Now().Add(24*time.Hour)))
	add(s.ListDeleteRequests(ctx))
	add(s.UsageSince(ctx, time.Time{}))
	add(s.RecentRuns(ctx, 100))
	add(s.ListOpenWorkItems(ctx))
	add(s.Profile(ctx))
	add(s.ListProfiles(ctx))
	add(s.RepositoryProfiles(ctx))
	add(s.TokenRecord(ctx))
	add(s.Token(ctx))
	add(s.SetupComplete(ctx))
	// A workspace may have cleared its own configuration repository during the calls, which
	// is no change of the other one.
	addConfig := func(v any, err error) {
		t.Helper()
		if errors.Is(err, ErrNotFound) {
			parts = append(parts, "not found")
			return
		}
		add(v, err)
	}
	addConfig(s.GetConfigRepo(ctx))
	add(s.ListConfigStates(ctx))
	add(s.ConfigHistory(ctx, 100))
	addConfig(s.ConfigFiles(ctx, w.cfgState))
	addConfig(s.ConfigSkills(ctx, w.cfgState))
	addConfig(s.ConfigPipelines(ctx, w.cfgState))
	add(s.ActiveConfigPipelines(ctx))
	add(func() (any, error) {
		f, found, err := s.ActiveConfigFile(ctx, "AGENTS.md")
		return []any{f, found}, err
	}())
	addConfig(s.ConfigBundle(ctx, w.cfgState))
	addConfig(s.ConfigBundleByHash(ctx, w.cfgHash))
	add(func() (any, error) {
		c, h, n, err := s.ActiveKnowledge(ctx)
		return []any{c, h, n}, err
	}())
	add(s.ListWebhooks(ctx))
	add(s.ListIntakeSources(ctx))
	add(s.ListIntakeItems(ctx, true))
	add(s.ListRepoKnowledge(ctx))
	add(s.RepoSkills(ctx, w.repo))
	add(s.RepoSkillIndex(ctx, w.repo))
	add(s.ActiveSkillIndex(ctx, "org/"+w.tag))
	add(s.ActiveSkillNames(ctx))
	add(s.ListKnowledge(ctx, KnowledgeFilter{}))
	add(s.KnowledgeTags(ctx))
	add(s.OpenOriginRepositories(ctx, "prepare"))
	// The sealed secret and the delivery ids no read method returns.
	hookRows, err := s.pool.Query(ctx, `SELECT repository_id, hook_key, sealed_secret FROM repository_webhook WHERE workspace_id = $1 ORDER BY repository_id`, w.id)
	add(collect(hookRows, err, func(row pgx.Row) ([]any, error) {
		var repo, key string
		var sealed []byte
		err := row.Scan(&repo, &key, &sealed)
		return []any{repo, key, sealed}, err
	}))
	deliveryRows, err := s.pool.Query(ctx, `SELECT delivery_id FROM webhook_delivery WHERE workspace_id = $1 ORDER BY delivery_id`, w.id)
	add(collect(deliveryRows, err, func(row pgx.Row) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	}))
	for _, id := range []string{w.item.ID, w.planItem.ID, w.parent.ID, w.child1.ID, w.child2.ID, w.cancelled.ID, w.done.ID} {
		add(s.ListRuns(ctx, id))
		add(s.ListAudit(ctx, id))
		add(s.ListCardsOf(ctx, id))
	}
	add(s.GetRecord(ctx, w.repoRecord.ID))
	// The global record goes with the configuration repository, which a workspace may clear.
	addConfig(s.GetRecord(ctx, w.globalRecord.ID))
	add(s.RecordFiles(ctx, w.repo))
	add(s.RecordNumbers(ctx, w.repo))
	add(s.RecordNumbers(ctx, ""))
	add(s.WorkItemFiles(ctx, w.recItem.ID))
	add(s.PendingWorkItemFiles(ctx, w.recItem.ID))
	add(s.ProposalTitles(ctx, w.repo, "accepted", 10))
	add(s.GetLearning(ctx, w.earlier.ID))
	add(s.RejectedSkillNames(ctx, 10))
	add(s.RejectedSkillNamesOf(ctx, w.repo, w.earlier.ID, 10))
	add(s.ListLearningProposals(ctx))
	add(s.ProposeLearnings(ctx))
	own, global, more, err := s.BriefRecords(ctx, w.repo)
	add(multi{own, global, more}, err)
	// The state and the hash of the attached files, which no read method returns.
	filesRows, err := s.pool.Query(ctx, `SELECT id, state, sha256, decision_id FROM work_item_file WHERE workspace_id = $1 ORDER BY id`, w.id)
	add(collect(filesRows, err, func(row pgx.Row) ([]any, error) {
		var id, state, sum string
		var decision *string
		err := row.Scan(&id, &state, &sum, &decision)
		return []any{id, state, sum, decision}, err
	}))
	add(s.GetRunInfo(ctx, w.run.ID))
	add(s.ExpiredRuns(ctx))
	add(s.StrandedWorkItems(ctx, 0))
	// Columns no read method returns.
	rows, err := s.pool.Query(ctx, `SELECT id, model, effort, model_used, cancel_requested, session_id
		FROM run WHERE workspace_id = $1 ORDER BY id`, w.id)
	add(collect(rows, err, func(row pgx.Row) ([]any, error) {
		var id, model, effort, used, session string
		var cancel bool
		err := row.Scan(&id, &model, &effort, &used, &cancel, &session)
		return []any{id, model, effort, used, cancel, session}, err
	}))
	return render(parts)
}

// firstDifference shows the text around the first byte where two snapshots differ.
func firstDifference(before, after string) string {
	i := 0
	for i < len(before) && i < len(after) && before[i] == after[i] {
		i++
	}
	from := max(i-150, 0)
	cut := func(s string) string { return s[from:min(i+250, len(s))] }
	return "before: ..." + cut(before) + "\nafter:  ..." + cut(after)
}

// isoWant says what a call of workspace B with ids of workspace A must answer.
type isoWant int

const (
	// wantMissing is an error that says the row does not exist or the run does not run.
	wantMissing isoWant = iota
	// wantEmpty is no error and an empty or zero result.
	wantEmpty
	// wantOwn is no error and a result with no trace of workspace A. It holds rows of B.
	wantOwn
	// wantRefused is any error, as for a row that would point into another workspace.
	wantRefused
)

// isoCall calls one Store method of workspace B. a is the other workspace.
type isoCall func(ctx context.Context, b *Store, a *isoWS) (any, error)

type isoCase struct {
	call isoCall
	want isoWant
}

// multi is the result of a method with several values.
type multi []any

func errOnly(f func(context.Context, *Store, *isoWS) error) isoCall {
	return func(ctx context.Context, b *Store, a *isoWS) (any, error) { return nil, f(ctx, b, a) }
}

func val[T any](f func(context.Context, *Store, *isoWS) (T, error)) isoCall {
	return func(ctx context.Context, b *Store, a *isoWS) (any, error) { return f(ctx, b, a) }
}

// plain wraps a method that takes no id.
func plain[T any](f func(*Store, context.Context) (T, error)) isoCall {
	return func(ctx context.Context, b *Store, _ *isoWS) (any, error) { return f(b, ctx) }
}

// empty reports whether a result holds nothing.
func empty(v any) bool {
	if v == nil {
		return true
	}
	if m, ok := v.(multi); ok {
		return slices.IndexFunc(m, func(e any) bool { return !empty(e) }) < 0
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map:
		return rv.Len() == 0
	}
	return rv.IsZero()
}

func (c isoCase) judge(a *isoWS, res any, err error) string {
	switch c.want {
	case wantMissing:
		if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNotRunning) {
			return fmt.Sprintf("want not found or not running, got %v with %s", err, render(res))
		}
	case wantRefused:
		if err == nil {
			return fmt.Sprintf("want an error, got %s", render(res))
		}
	case wantEmpty:
		if err != nil || !empty(res) {
			return fmt.Sprintf("want an empty result, got %v with %s", err, render(res))
		}
	case wantOwn:
		if err != nil {
			return fmt.Sprintf("want no error, got %v", err)
		}
	}
	if err == nil {
		text := render(res)
		for _, m := range a.markers() {
			if strings.Contains(text, m) {
				return fmt.Sprintf("the result holds %q of the other workspace: %s", m, text)
			}
		}
	}
	return ""
}

// isolationCases lists every exported method of Store with the calls that hand it ids of the
// other workspace. TestIsolationTableCoversEveryStoreMethod fails for a method that is missing.
func isolationCases() map[string][]isoCase {
	now := time.Now()
	oneSlice := planOf(slice("z"))
	decision := PlanDecision{Round: 1, Plan: oneSlice, Bodies: bodiesOf(oneSlice)}
	missing := func(f func(context.Context, *Store, *isoWS) error) []isoCase {
		return []isoCase{{errOnly(f), wantMissing}}
	}
	lookup := func(f func(context.Context, *Store, *isoWS) (any, error)) []isoCase {
		return []isoCase{{f, wantMissing}}
	}
	return map[string][]isoCase{
		"AnswerCard": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.AnswerCard(ctx, a.card.ID, "answer")
			return err
		}),
		"AppendAudit": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.AppendAudit(ctx, a.item.ID, "event", "", "reason", core.Msg{})
		}), wantRefused}},
		"ApprovePlan": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.ApprovePlan(ctx, a.planItem.ID, decision)
			return err
		}),
		"BranchHeldByOther": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			// The branch is held by an open item of A.
			return b.BranchHeldByOther(ctx, a.repo, a.branch, "x")
		}), wantEmpty}},
		"BranchInUse": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			// The branch is in use by an open item of A.
			return b.BranchInUse(ctx, a.repo, a.branch)
		}), wantEmpty}},
		"BriefRecords": {{func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			// B has global records of its own, so the answer is not empty.
			own, global, more, err := b.BriefRecords(ctx, a.repo)
			return multi{own, global, more}, err
		}, wantOwn}},
		"AddWorkItemFile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.AddWorkItemFile(ctx, a.item.ID, NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "x", Content: "x"})
			return err
		}),
		"WorkItemFiles": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemFile, error) {
			return b.WorkItemFiles(ctx, a.recItem.ID)
		}), wantEmpty}},
		"PendingWorkItemFiles": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemFile, error) {
			return b.PendingWorkItemFiles(ctx, a.recItem.ID)
		}), wantEmpty}},
		"EarlierPendingRecordFiles": {{val(func(ctx context.Context, b *Store, a *isoWS) (int, error) {
			return b.EarlierPendingRecordFiles(ctx, a.recFile)
		}), wantEmpty}},
		"OpenFileClash": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.OpenFileClash(ctx, a.repo, FileKindDecision, a.recFile.Target, a.recFile.Slug)
		}), wantEmpty}},
		"ProposalTitles": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.ProposalTitles(ctx, a.repo, "accepted", 10)
		}), wantEmpty}},
		"CreateLearning": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.CreateLearning(ctx, a.done.ID, api.LearningPending, "", "learnings_queued", core.NewMsg("audit.learningsQueued"))
		}), wantEmpty}},
		"DecideLearning": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DecideLearning(ctx, a.earlier.ID, nil, nil)
		}),
		"FailLearningOfRun": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FailLearningOfRun(ctx, a.doneRun.ID, "lost")
		}), wantEmpty}},
		"FinishLearning": {{val(func(ctx context.Context, b *Store, a *isoWS) (string, error) {
			return b.FinishLearning(ctx, a.earlier.ID, a.doneRun.ID, LearningOutcome{Summary: "nothing"})
		}), wantRefused}},
		"OrphanLearnings": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]LearningRow, error) {
			return b.OrphanLearnings(ctx, 0)
		}), wantEmpty}},
		"OverdueLearningRuns": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]Run, error) {
			return b.OverdueLearningRuns(ctx, 0)
		}), wantEmpty}},
		"LearningCandidates": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.LearningCandidates(ctx, time.Time{}, 10)
		}), wantOwn}},
		"FailPendingLearning": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FailPendingLearning(ctx, a.earlier.ID, "x")
		}), wantEmpty}},
		"GetLearning": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetLearning(ctx, a.earlier.ID)
		}),
		// The repository of the fixture is paused, so no step is due.
		"NextPendingLearning": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.NextPendingLearning(ctx)
		}),
		"ProposeLearnings": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.ProposeLearnings(ctx)
		}), wantOwn}},
		"PlanReadsEarlierWork": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.PlanReadsEarlierWork(ctx)
		}), wantOwn}},
		"SetPlanReadsEarlierWork": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetPlanReadsEarlierWork(ctx, false)
		}), wantOwn}},
		"SetPlanReferences": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.SetPlanReferences(ctx, a.item.ID, nil)
		}), wantEmpty}},
		"CreatePlannedWorkItemWith": {{val(func(ctx context.Context, b *Store, a *isoWS) (WorkItemInfo, error) {
			return b.CreatePlannedWorkItemWith(ctx, core.WorkItem{RepositoryID: a.repo, Title: "x", Phase: core.PhaseReady,
				Next: core.StepPlan}, "body", nil, Naming{}, nil)
		}), wantRefused}},
		"RejectedSkillNames": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.RejectedSkillNames(ctx, 10)
		}), wantEmpty}},
		"RejectedSkillNamesOf": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.RejectedSkillNamesOf(ctx, a.repo, a.earlier.ID, 10)
		}), wantEmpty}},
		"ListLearningProposals": {{plain((*Store).ListLearningProposals), wantOwn}},
		"SetProposeLearnings": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetProposeLearnings(ctx, false)
		}), wantOwn}},
		"ReleaseLearning": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.ReleaseLearning(ctx, a.earlier.ID, a.doneRun.ID)
		}), wantRefused}},
		"RebasePipelineFiles": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RebasePipelineFiles(ctx, a.recItem.ID, "abc")
		}), wantEmpty}},
		"StartLearning": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.StartLearning(ctx, a.earlier.ID, a.doneRun.ID)
		}), wantRefused}},
		"RejectedTitles": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.RejectedTitles(ctx, a.repo)
		}), wantEmpty}},
		"RecordByNumber": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.RecordByNumber(ctx, a.repo, 1)
		}),
		"RecordByNumberIn": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.RecordByNumberIn(ctx, "", "acme/app", 1)
		}),
		"RecordNumbersIn": {{val(func(ctx context.Context, b *Store, a *isoWS) (map[int]bool, error) {
			return b.RecordNumbersIn(ctx, "", "acme/app")
		}), wantEmpty}},
		"RecordFiles": {{val(func(ctx context.Context, b *Store, a *isoWS) (map[string]RecordRow, error) {
			return b.RecordFiles(ctx, a.repo)
		}), wantEmpty}},
		"SimilarWork": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]EarlierWork, error) {
			// B has finished work of its own that matches, so the answer is not empty. The title
			// carries the tag of the workspace, so a row of A would show in the text.
			return b.SimilarWork(ctx, a.item.ID, "passkey:*", 0, EarlierWorkLimit)
		}), wantOwn}},
		"RecordNumbers": {{val(func(ctx context.Context, b *Store, a *isoWS) (map[int]bool, error) {
			return b.RecordNumbers(ctx, a.repo)
		}), wantEmpty}},
		"ReplaceRecords": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.ReplaceRecords(ctx, a.repo, "x", []RecordWrite{{Path: "docs/decisions/0001-x.md", Number: 1, Slug: "x"}})
		}),
		"GetRecord": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetRecord(ctx, a.repoRecord.ID)
		}),
		"ListRecords": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]RecordRow, error) {
			return b.ListRecords(ctx, RecordFilter{RepositoryID: a.repo, WithGlobal: true})
		}), wantOwn}},
		"CreateRecordWorkItem": {
			{val(func(ctx context.Context, b *Store, a *isoWS) (WorkItemInfo, error) {
				return b.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: a.repo, Title: "x", Target: DecisionsPath, BranchSlug: "decision-x",
					File: NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "x", Content: "x"}})
			}), wantRefused},
			{val(func(ctx context.Context, b *Store, a *isoWS) (WorkItemInfo, error) {
				// The decision of A must not be promotable from B, even into a repository of B.
				repos, err := b.ListRepositories(ctx)
				if err != nil || len(repos) == 0 {
					return WorkItemInfo{}, fmt.Errorf("workspace %s has no repository: %v", b.WorkspaceID(), err)
				}
				return b.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: repos[0].ID, Title: "x", Target: DecisionsPath, BranchSlug: "decision-x",
					File: NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "x", Content: "x", DecisionID: a.decision.ID}})
			}), wantMissing},
		},
		"ClaimBranch": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.ClaimBranch(ctx, a.item.ID, "branch")
		}), wantEmpty}},
		"ClearDeleteRequest": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.ClearDeleteRequest(ctx, a.item.ID)
		}),
		"CreateDevice": {{val(func(ctx context.Context, b *Store, a *isoWS) (string, error) {
			return b.CreateDevice(ctx, NewDevice{Name: "created", PublicKey: []byte("created-key-" + b.WorkspaceID())})
		}), wantOwn}},
		"CreateEnrolmentToken": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.CreateEnrolmentToken(ctx, []byte("another-token-"+b.WorkspaceID()), now.Add(time.Hour))
		}), wantOwn}},
		"CreatePlannedWorkItem": {{val(func(ctx context.Context, b *Store, a *isoWS) (WorkItemInfo, error) {
			return b.CreatePlannedWorkItem(ctx, core.WorkItem{RepositoryID: a.repo, Title: "x", Phase: core.PhaseReady,
				Next: core.StepImplement}, "body", nil, Naming{})
		}), wantRefused}},
		"CreateOriginWorkItem": {{val(func(ctx context.Context, b *Store, a *isoWS) (WorkItemInfo, error) {
			return b.CreateOriginWorkItem(ctx, core.WorkItem{RepositoryID: a.repo, Title: "x", Phase: core.PhaseReady,
				Next: core.StepImplement}, "body", Naming{CommitType: "chore", BranchSlug: "other-files"}, "other")
		}), wantRefused}},
		"GetRepoKnowledge": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetRepoKnowledge(ctx, a.repo)
		}),
		"KnowledgeTags": {{plain((*Store).KnowledgeTags), wantOwn}},
		"ListKnowledge": {
			{val(func(ctx context.Context, b *Store, a *isoWS) ([]KnowledgeRow, error) {
				return b.ListKnowledge(ctx, KnowledgeFilter{})
			}), wantOwn},
			{val(func(ctx context.Context, b *Store, a *isoWS) ([]KnowledgeRow, error) {
				return b.ListKnowledge(ctx, KnowledgeFilter{RepositoryID: a.repo, Tag: a.repoTag})
			}), wantEmpty},
		},
		"ListRepoKnowledge": {{plain((*Store).ListRepoKnowledge), wantOwn}},
		"OpenOriginRepositories": {{val(func(ctx context.Context, b *Store, a *isoWS) (map[string]bool, error) {
			return b.OpenOriginRepositories(ctx, "prepare")
		}), wantOwn}},
		"OpenOriginWorkItem": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			// A has an open prepare item in its repository. For B the repository does not exist.
			return b.OpenOriginWorkItem(ctx, a.repo, "prepare")
		}), wantEmpty}},
		"OpenOriginWorkItemID": {{val(func(ctx context.Context, b *Store, a *isoWS) (string, error) {
			// The same as above: for B the repository of A does not exist.
			return b.OpenOriginWorkItemID(ctx, a.repo, "prepare")
		}), wantEmpty}},
		"OpenOriginsWithPrefix": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.OpenOriginsWithPrefix(ctx, a.repo, "prepare")
		}), wantEmpty}},
		"RecordRepoCheck": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RecordRepoCheck(ctx, a.repo, RepoCheck{At: now, Err: "x"})
		}),
		"RepoSkillIndex": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]SkillIndexRow, error) {
			return b.RepoSkillIndex(ctx, a.repo)
		}), wantEmpty}},
		// B asks with the repository name of A: A's rule skill must not show.
		"ActiveSkillIndex": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]SkillIndexRow, error) {
			return b.ActiveSkillIndex(ctx, "org/"+a.tag)
		}), wantOwn}},
		"ActiveSkillNames": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.ActiveSkillNames(ctx)
		}), wantOwn}},
		"RepoSkills": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]RepoSkill, error) {
			return b.RepoSkills(ctx, a.repo)
		}), wantEmpty}},
		"RepositoriesDueForKnowledge": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]Repository, error) {
			return b.RepositoriesDueForKnowledge(ctx, now.Add(time.Hour))
		}), wantOwn}},
		"ReplaceRepoKnowledge": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.ReplaceRepoKnowledge(ctx, a.repo, RepoKnowledgeWrite{HeadSHA: "x", At: now}, []RepoSkill{{Name: "x", Path: "x", BlobSHA: "x"}},
				[]RecordWrite{{Path: "docs/decisions/0001-x.md", Number: 1, Slug: "x"}})
		}),
		"CreateRepository": {{val(func(ctx context.Context, b *Store, a *isoWS) (string, error) {
			// The name of A is free in B: names are unique per workspace.
			return b.CreateRepository(ctx, "org/"+a.tag)
		}), wantOwn}},
		"CreateRun": {
			{val(func(ctx context.Context, b *Store, a *isoWS) (Run, error) {
				return b.CreateRun(ctx, a.item.ID, core.StepImplement, "", "", time.Minute)
			}), wantMissing},
			{val(func(ctx context.Context, b *Store, a *isoWS) (Run, error) {
				items, err := b.ListOpenWorkItems(ctx)
				if err != nil || len(items) == 0 {
					return Run{}, errors.New("no work item in B")
				}
				return b.CreateRun(ctx, items[0].ID, core.StepImplement, a.device, "", time.Minute)
			}), wantMissing},
		},
		"CreateWebhook": {{val(func(ctx context.Context, b *Store, a *isoWS) (Webhook, error) {
			hook, _, err := b.CreateWebhook(ctx, a.repo)
			return hook, err
		}), wantMissing}},
		"DeleteWebhook": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeleteWebhook(ctx, a.repo)
		}),
		"GetWebhook": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetWebhook(ctx, a.repo)
		}),
		"ListWebhooks": {{plain((*Store).ListWebhooks), wantOwn}},
		"CreateIntakeSource": {{val(func(ctx context.Context, b *Store, a *isoWS) (IntakeSource, error) {
			// The name of A is free in B: names are unique per workspace.
			return b.CreateIntakeSource(ctx, IntakeSource{Kind: intake.KindAPI, Name: "intake " + a.tag, Mode: intake.ModeInbox,
				State: intake.SourceActive}, nil, "")
		}), wantOwn}},
		"GetIntakeSource": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetIntakeSource(ctx, a.intakeSource)
		}),
		"GetIntakeItem": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetIntakeItem(ctx, a.intakeItem)
		}),
		"IntakeItemOfWorkItem": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.IntakeItemOfWorkItem(ctx, a.item.ID)
		}),
		"ListIntakeSources": {{plain((*Store).ListIntakeSources), wantOwn}},
		"ListIntakeItems": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]IntakeItem, error) {
			return b.ListIntakeItems(ctx, true)
		}), wantOwn}},
		"CountNewIntakeItems": {{val(func(ctx context.Context, b *Store, a *isoWS) (int, error) {
			return b.CountNewIntakeItems(ctx)
		}), wantOwn}},
		"IntakeToCheck": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]IntakeItem, error) {
			return b.IntakeToCheck(ctx, now.Add(time.Hour), 10)
		}), wantOwn}},
		"UpdateIntakeSource": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.UpdateIntakeSource(ctx, a.intakeSource, IntakeSourcePatch{Name: ptr("changed")})
			return err
		}),
		"DeleteIntakeSource": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeleteIntakeSource(ctx, a.intakeSource)
		}),
		"SetIntakeKey": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.SetIntakeKey(ctx, a.intakeSource, nil, "")
			return err
		}),
		"ReceiveIntake": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, _, err := b.ReceiveIntake(ctx, a.intakeSource, "", intake.Incoming{ExternalID: "x", Title: "x"}, false)
			return err
		}),
		"AcceptIntakeItem": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, _, err := b.AcceptIntakeItem(ctx, a.intakeItem, core.PriorityNormal, 0)
			return err
		}),
		"RejectIntakeItem": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.RejectIntakeItem(ctx, a.intakeItem)
			return err
		}),
		"SupersedeIntake": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.SupersedeIntake(ctx, a.intakeSource, "ext-"+a.tag)
		}), wantEmpty}},
		"GetIntakePoll": {{val(func(ctx context.Context, b *Store, a *isoWS) (IntakePoll, error) {
			return b.GetIntakePoll(ctx, a.intakeSource, a.repo)
		}), wantEmpty}},
		"SetIntakePoll": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetIntakePoll(ctx, a.intakeSource, a.repo, IntakePoll{Cursor: &now, PolledAt: &now})
		}), wantEmpty}},
		"AddIntakeSkip": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.AddIntakeSkip(ctx, a.intakeSource, a.repo, 1, "reason", "", now)
		}), wantEmpty}},
		"TouchIntakeChecked": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.TouchIntakeChecked(ctx, a.intakeItem, now)
		}), wantEmpty}},
		"WebhookIssuesEvent": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			return b.WebhookIssuesEvent(ctx, a.repo)
		}), wantEmpty}},
		"RecordWebhookDelivery": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			// The id is known to A. Delivery ids are kept per workspace, so B records it as a
			// new delivery of its own and A keeps its row.
			return b.RecordWebhookDelivery(ctx, a.delivery, now)
		}), wantOwn}},
		"SetWebhookCreated": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetWebhookCreated(ctx, a.repo, 7)
		}),
		"SetWebhookFailed": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetWebhookFailed(ctx, a.repo, WebhookReasonError, "changed")
		}),
		"TouchWebhook": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.TouchWebhook(ctx, a.repo, now)
		}),
		"CreateWorkItem": {{val(func(ctx context.Context, b *Store, a *isoWS) (core.WorkItem, error) {
			return b.CreateWorkItem(ctx, core.WorkItem{RepositoryID: a.repo, Title: "x"})
		}), wantRefused}},
		"Decide": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.Decide(ctx, a.item.ID, scheduler.Event{Kind: scheduler.EventCancelled})
			return err
		}),
		"DecidePlanned": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			e := scheduler.Event{Kind: scheduler.EventPlanned, Slices: 1, Reason: "summary", SHA: "base"}
			_, err := b.DecidePlanned(ctx, a.planItem.ID, a.planRun.ID, "base", "", e, oneSlice)
			return err
		}),
		"DeletePushSubscription": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeletePushSubscription(ctx, a.endpoint)
		}), wantOwn}},
		"DeleteWorkItem": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeleteWorkItem(ctx, a.done.ID, true)
		}),
		"ExpiredRuns": {{plain((*Store).ExpiredRuns), wantOwn}},
		"FailCleanup": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.FailCleanup(ctx, a.cancelled.ID, 3, now)
			return err
		}),
		"FinishCleanup": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FinishCleanup(ctx, a.cancelled.ID)
		}),
		"FinishRun": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FinishRun(ctx, a.run.ID, RunSucceeded, Usage{})
		}),
		"FinishRunWith": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FinishRunWith(ctx, a.run.ID, RunSucceeded, RunOutcome{})
		}),
		"FinishVerify": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.FinishVerify(ctx, a.cancelled.ID)
		}),
		"GetCard": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) { return b.GetCard(ctx, a.card.ID) }),
		"ConceptBlob": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConceptBlob(ctx, a.repo)
		}),
		"RepositoriesWithPendingConcept": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.RepositoriesWithPendingConcept(ctx)
		}), wantEmpty}},
		"PendingPipelineFiles": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]PendingPipelineFileRef, error) {
			return b.PendingPipelineFiles(ctx)
		}), wantEmpty}},
		"DropConceptFiles": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.DropConceptFiles(ctx, a.recItem.ID)
			return err
		}),
		"GetDecision": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetDecision(ctx, a.decision.ID)
		}),
		"GetDeviceInfo": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetDeviceInfo(ctx, a.device)
		}),
		"GetRepository": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetRepository(ctx, a.repo)
		}),
		"GetRun":     lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) { return b.GetRun(ctx, a.run.ID) }),
		"GetRunInfo": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) { return b.GetRunInfo(ctx, a.run.ID) }),
		"GetWorkItem": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetWorkItem(ctx, a.item.ID)
		}),
		"GetWorkItemInfo": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetWorkItemInfo(ctx, a.item.ID)
		}),
		"GetWorkItemRef": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetWorkItemRef(ctx, a.item.ID)
		}),
		// The run and the device are right, so only the workspace says no.
		"Heartbeat": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.Heartbeat(ctx, a.run.ID, a.device, "", time.Minute)
		}),
		"LatestPlan": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.LatestPlan(ctx, a.planItem.ID)
		}),
		"ListAudit": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]AuditEntry, error) {
			return b.ListAudit(ctx, a.item.ID)
		}), wantEmpty}},
		"ListCards": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]CardInfo, error) {
			return b.ListCards(ctx, true)
		}), wantOwn}},
		"ListCardsOf": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]CardInfo, error) {
			return b.ListCardsOf(ctx, a.planItem.ID)
		}), wantEmpty}},
		"CompareTargets": {{val(func(ctx context.Context, b *Store, a *isoWS) (map[string]CompareTarget, error) {
			return b.CompareTargets(ctx, []string{a.item.ID})
		}), wantEmpty}},
		"ListChildren": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemInfo, error) {
			return b.ListChildren(ctx, a.parent.ID)
		}), wantEmpty}},
		"ListCleanups": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]CleanupJob, error) {
			return b.ListCleanups(ctx, now.Add(24*time.Hour))
		}), wantOwn}},
		"ListDecisions": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]DecisionInfo, error) {
			return b.ListDecisions(ctx, DecisionFilter{RepositoryID: a.repo})
		}), wantEmpty}},
		"ListDeleteRequests": {{plain((*Store).ListDeleteRequests), wantOwn}},
		"ListDependants": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.ListDependants(ctx, a.child1.ID)
		}), wantEmpty}},
		"ListDependencies": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemRef, error) {
			return b.ListDependencies(ctx, a.child2.ID)
		}), wantEmpty}},
		"ListDeviceInfos":       {{plain((*Store).ListDeviceInfos), wantOwn}},
		"ListDevices":           {{plain((*Store).ListDevices), wantOwn}},
		"ListOpenWorkItems":     {{plain((*Store).ListOpenWorkItems), wantOwn}},
		"ListPushSubscriptions": {{plain((*Store).ListPushSubscriptions), wantOwn}},
		"ListRateSamples":       {{plain((*Store).ListRateSamples), wantOwn}},
		"ListRepositories":      {{plain((*Store).ListRepositories), wantOwn}},
		"ListRuns": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]RunInfo, error) {
			return b.ListRuns(ctx, a.item.ID)
		}), wantEmpty}},
		"ListWorkItemInfos": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemInfo, error) {
			return b.ListWorkItemInfos(ctx, true)
		}), wantOwn}},
		"ListWorkItemInfosForOwner": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]WorkItemInfo, error) {
			return b.ListWorkItemInfosForOwner(ctx, true)
		}), wantOwn}},
		"MarkBranchCreated": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.MarkBranchCreated(ctx, a.item.ID)
		}),
		"MarkRunLost": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.MarkRunLost(ctx, a.run.ID, "lost")
		}),
		"OwnerLocale":  {{plain((*Store).OwnerLocale), wantOwn}},
		"Pauses":       {{plain((*Store).Pauses), wantOwn}},
		"Profile":      {{plain((*Store).Profile), wantOwn}},
		"ListProfiles": {{plain((*Store).ListProfiles), wantOwn}},
		"GetProfile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.GetProfile(ctx, a.profile)
			return err
		}),
		"CreateProfile": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			// The new profile belongs to the user of B, whatever the label of A says.
			_, err := b.CreateProfile(ctx, ProfileFields{Label: "Label " + a.tag + " copy", GitName: "Copy", GitEmail: "copy@example.com"})
			return err
		}), wantOwn}},
		"UpdateProfile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.UpdateProfile(ctx, a.profile, ProfileFields{Label: "Changed", GitName: "Changed", GitEmail: "changed@example.com"})
		}),
		"DeleteProfile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeleteProfile(ctx, a.profile)
		}),
		"SetDefaultProfile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetDefaultProfile(ctx, a.profile)
		}),
		// B gives its own repository the profile of A, or the repository of A a profile of B.
		"SetRepositoryProfile": {
			{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
				return b.SetRepositoryProfile(ctx, a.repo, "")
			}), wantMissing},
			{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
				// The profile of A is no profile of the user of B, for a repository of B.
				repos, err := b.ListRepositories(ctx)
				if err != nil || len(repos) == 0 {
					return fmt.Errorf("the workspace has no repository: %v", err)
				}
				return b.SetRepositoryProfile(ctx, repos[0].ID, a.profile)
			}), wantMissing},
		},
		"RepositoryProfile": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.RepositoryProfile(ctx, a.repo)
			return err
		}),
		"RepositoryProfiles": {{plain((*Store).RepositoryProfiles), wantOwn}},
		"RepositoryPolicy": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.RepositoryPolicy(ctx, a.repo)
			return err
		}),
		"SetRepositoryPolicy": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRepositoryPolicy(ctx, a.repo, core.DefaultPolicy())
		}),
		"DeleteToken": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.DeleteToken(ctx)
		}), wantOwn}},
		"SaveToken": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SaveToken(ctx, "ghp_fake_replaced", TokenRecord{Kind: "fine_grained", GitHubLogin: "replaced", GitHubID: 7})
		}), wantOwn}},
		"SetProfile": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetProfile(ctx, "Changed", "changed@example.com")
		}), wantOwn}},
		"SetupComplete": {{plain((*Store).SetupComplete), wantOwn}},
		// The users of the isolation workspaces hold a personal access token, so neither call
		// finds an OAuth token. The refresh function must never run.
		"OAuthState": {{plain((*Store).OAuthState), wantMissing}},
		"RefreshOAuth": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RefreshOAuth(ctx, func(OAuthToken, int64) (*OAuthToken, error) {
				return &OAuthToken{Access: "stolen-from-" + a.tag}, nil
			})
		}),
		"Token":        {{plain((*Store).Token), wantOwn}},
		"TokenVersion": {{plain((*Store).TokenVersion), wantOwn}},
		"TokenRecord":  {{plain((*Store).TokenRecord), wantOwn}},
		"RecentRuns": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]RunInfo, error) {
			return b.RecentRuns(ctx, 100)
		}), wantOwn}},
		"RecordProgress": {{func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			cancel, err := b.RecordProgress(ctx, a.run.ID, Usage{InputTokens: 1}, 1)
			return cancel, err
		}, wantMissing}},
		"RecordRateLimits": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RecordRateLimits(ctx, a.device, []RateLimit{{Type: "seven_day", Status: "allowed", Utilization: ptr(0.9)}})
		}),
		"RecordRateLimitsAt": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RecordRateLimitsAt(ctx, a.device, []RateLimit{{Type: "five_hour", Status: "allowed", Utilization: ptr(0.9)}}, now)
		}),
		"RejectPlan": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			_, err := b.RejectPlan(ctx, a.planItem.ID, 1, "no")
			return err
		}),
		"RemoveDevice": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RemoveDevice(ctx, a.device)
		}),
		"RemoveRepository": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RemoveRepository(ctx, a.repo)
		}),
		"RequestCancel": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RequestCancel(ctx, a.item.ID)
		}), wantOwn}},
		"RequestCleanup": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RequestCleanup(ctx, a.cancelled.ID)
		}),
		"RequestDelete": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RequestDelete(ctx, a.done.ID)
		}),
		"RetryCleanup": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RetryCleanup(ctx, a.cancelled.ID)
		}),
		"RevokeDevice": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.RevokeDevice(ctx, a.device)
		}),
		"SavePushSubscription": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			// A new endpoint. The move of a known endpoint has its own test.
			return b.SavePushSubscription(ctx, PushSubscription{Endpoint: "https://push.example/new-" + b.WorkspaceID(), P256dh: "k", Auth: "a"})
		}), wantOwn}},
		"SeedStepSettings": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SeedStepSettings(ctx, nil)
		}), wantOwn}},
		"SeenDevice": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SeenDevice(ctx, a.device, []byte("{}"))
		}),
		"SetBranch": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetBranch(ctx, a.item.ID, "branch")
		}),
		"SetCIWaitSince": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetCIWaitSince(ctx, a.item.ID, now)
		}),
		"SetDeviceSlots": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetDeviceSlots(ctx, a.device, 2)
		}),
		"SetFeedback": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetFeedback(ctx, a.item.ID, "changed")
		}),
		"SetGlobalPause": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetGlobalPause(ctx, true)
		}), wantOwn}},
		"SetOwnerLocale": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetOwnerLocale(ctx, "fr-FR")
		}), wantOwn}},
		"SetOwnerLocaleIfUnset": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			// Workspace A has no locale. A write that leaves the own workspace sets it, and the
			// snapshot of A shows it.
			return b.SetOwnerLocaleIfUnset(ctx, "it-IT")
		}), wantOwn}},
		"SetPRNumber": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetPRNumber(ctx, a.item.ID, 7)
		}),
		"SetRepositoryDefaultBranch": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRepositoryDefaultBranch(ctx, a.repo, "changed")
		}),
		"SetRepositoryPause": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRepositoryPause(ctx, a.repo, false)
		}),
		"SetReviewNotes": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetReviewNotes(ctx, a.item.ID, "changed")
		}),
		"ActivateConfigState": {
			{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
				// The caller compares with the real active state of its own workspace, so only the
				// state of the other workspace is wrong.
				expect := ""
				if r, err := b.GetConfigRepo(ctx); err == nil {
					expect = r.ActiveStateID
				}
				_, err := b.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.cfgState, Kind: ConfigActivate,
					ExpectActive: expect, At: time.Now()})
				return err
			}), wantMissing},
			{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
				_, err := b.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.cfgState, Kind: ConfigRollback, At: time.Now()})
				return err
			}), wantRefused},
		},
		"ActiveKnowledge": {{func(ctx context.Context, b *Store, _ *isoWS) (any, error) {
			c, h, n, err := b.ActiveKnowledge(ctx)
			return multi{c, h, n}, err
		}, wantOwn}},
		"ClearConfigRepo": {{errOnly(func(ctx context.Context, b *Store, _ *isoWS) error {
			// It clears the own repository only. The name comes back at once, so the calls after
			// this one still find a repository to work on.
			r, err := b.GetConfigRepo(ctx)
			if err != nil {
				return err
			}
			if err := b.ClearConfigRepo(ctx); err != nil {
				return err
			}
			return b.SetConfigRepo(ctx, r.Repository, "")
		}), wantOwn}},
		"ConfigBundle": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConfigBundle(ctx, a.cfgState)
		}),
		"ConfigBundleByHash": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConfigBundleByHash(ctx, a.cfgHash)
		}),
		"ConfigFiles": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConfigFiles(ctx, a.cfgState)
		}),
		"ConfigHistory": {{func(ctx context.Context, b *Store, _ *isoWS) (any, error) {
			return b.ConfigHistory(ctx, 100)
		}, wantOwn}},
		"ConfigSkills": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConfigSkills(ctx, a.cfgState)
		}),
		"ConfigPipelines": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.ConfigPipelines(ctx, a.cfgState)
		}),
		"ActiveConfigPipelines": {{plain((*Store).ActiveConfigPipelines), wantOwn}},
		"ActiveConfigFile": {{func(ctx context.Context, b *Store, _ *isoWS) (any, error) {
			f, found, err := b.ActiveConfigFile(ctx, "AGENTS.md")
			return multi{f, found}, err
		}, wantOwn}},
		"GetConfigRepo":    {{plain((*Store).GetConfigRepo), wantOwn}},
		"GetConfigState":   lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) { return b.GetConfigState(ctx, a.cfgState) }),
		"ListConfigStates": {{plain((*Store).ListConfigStates), wantOwn}},
		"PruneConfigStates": {{val(func(ctx context.Context, b *Store, _ *isoWS) (int, error) {
			return b.PruneConfigStates(ctx)
		}), wantOwn}},
		"RecordConfigCheck": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			// The name of the other workspace is not the one this workspace works on.
			return b.RecordConfigCheck(ctx, a.cfgRepo, ConfigCheck{At: time.Now(), Err: "changed", Kind: "failed"})
		}), wantRefused}},
		"SetConfigRefs": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetConfigRefs(ctx, a.cfgRepo, map[string][]ConfigRef{a.cfgCommit: {{Name: "changed", Kind: "tag"}}})
		}), wantRefused}},
		"SetConfigRepo": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			// The id of a repository of the other workspace is refused, and the own repository stays.
			return b.SetConfigRepo(ctx, a.cfgRepo, a.repo)
		}), wantRefused}},
		"SetRunKnowledge": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRunKnowledge(ctx, a.run.ID, "changed", "changed")
		}), wantOwn}},
		"UpsertConfigState": {{val(func(ctx context.Context, b *Store, a *isoWS) (bool, error) {
			_, created, err := b.UpsertConfigState(ctx, a.cfgRepo, NewConfigState{CommitSHA: a.cfgCommit, Valid: true, Bundle: []byte("{}")})
			return created, err
		}), wantRefused}},
		"GetPipeline": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetPipeline(ctx, a.item.ID)
		}),
		"SetPipeline": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetPipeline(ctx, a.item.ID, PipelineSnapshot{Name: "changed", Definition: []byte(`{}`)})
		}),
		"GetRefinement": lookup(func(ctx context.Context, b *Store, a *isoWS) (any, error) {
			return b.GetRefinement(ctx, a.item.ID)
		}),
		"SetRefinement": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRefinement(ctx, a.item.ID, PipelineSnapshot{Name: "changed", Definition: []byte(`{}`)})
		}),
		"SetRunStepID": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRunStepID(ctx, a.run.ID, "changed")
		}), wantOwn}},
		"SetRunModel": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRunModel(ctx, a.run.ID, "changed", "low")
		}), wantOwn}},
		"SetRunModelUsed": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetRunModelUsed(ctx, a.run.ID, "changed")
		}), wantOwn}},
		"SetStepSettings": {{errOnly(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetStepSettings(ctx, map[core.StepType]core.StepSetting{core.StepPlan: {Model: "changed", Effort: "low"}})
		}), wantOwn}},
		"SetWorkItemPause": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.SetWorkItemPause(ctx, a.parent.ID, true)
		}),
		"StepSettings": {{plain((*Store).StepSettings), wantOwn}},
		"StrandedWorkItems": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]string, error) {
			return b.StrandedWorkItems(ctx, 0)
		}), wantOwn}},
		"TouchDevice": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.TouchDevice(ctx, a.device)
		}),
		"UpdateDevice": missing(func(ctx context.Context, b *Store, a *isoWS) error {
			return b.UpdateDevice(ctx, a.device, ptr("renamed"), ptr(3))
		}),
		"UsageSince": {{val(func(ctx context.Context, b *Store, a *isoWS) ([]UsageRow, error) {
			return b.UsageSince(ctx, time.Time{})
		}), wantOwn}},
		"WorkspaceID": {{val(func(ctx context.Context, b *Store, a *isoWS) (string, error) {
			return b.WorkspaceID(), nil
		}), wantOwn}},
	}
}

func TestIsolationTableCoversEveryStoreMethod(t *testing.T) {
	cases := isolationCases()
	typ := reflect.TypeOf(&Store{})
	seen := map[string]bool{}
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		seen[name] = true
		if len(cases[name]) == 0 {
			t.Errorf("the isolation table has no call for the exported method Store.%s: add one in isolation_test.go", name)
		}
	}
	for name := range cases {
		if !seen[name] {
			t.Errorf("the isolation table names Store.%s, which does not exist", name)
		}
	}
}

func TestOtherWorkspaceSeesNothingOfThisOne(t *testing.T) {
	d := newTestDB(t)
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "")
	b := newIsoWS(t, d, "other", "isob", "en-GB")
	ctx := context.Background()
	beforeA := a.snapshot(t)

	cases := isolationCases()
	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for i, c := range cases[name] {
			res, err := c.call(ctx, b.s, a)
			if msg := c.judge(a, res, err); msg != "" {
				t.Errorf("%s (call %d) of workspace B with ids of workspace A: %s", name, i+1, msg)
			}
		}
	}
	if t.Failed() {
		return
	}
	if after := a.snapshot(t); after != beforeA {
		t.Fatalf("calls of workspace B changed workspace A:\n%s", firstDifference(beforeA, after))
	}

	// The same table the other way round, so neither side is special.
	beforeB := b.snapshot(t)
	for _, name := range names {
		for i, c := range cases[name] {
			res, err := c.call(ctx, a.s, b)
			if msg := c.judge(b, res, err); msg != "" {
				t.Errorf("%s (call %d) of workspace A with ids of workspace B: %s", name, i+1, msg)
			}
		}
	}
	if t.Failed() {
		return
	}
	if after := b.snapshot(t); after != beforeB {
		t.Fatalf("calls of workspace A changed workspace B:\n%s", firstDifference(beforeB, after))
	}
}

func TestAStoreWithoutAWorkspaceIdPanics(t *testing.T) {
	d := NewDB(nil)
	defer func() {
		if recover() == nil {
			t.Fatal("DB.Workspace with an empty id must panic, not fall back to the default workspace")
		}
	}()
	d.Workspace("")
}

func TestAStoreOfAMissingWorkspaceFindsNothing(t *testing.T) {
	d := newTestDB(t)
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "")
	ghost := d.Workspace("ghost")
	ctx := context.Background()
	if _, err := ghost.GetWorkItem(ctx, a.item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("work item: %v", err)
	}
	items, err := ghost.ListWorkItemInfos(ctx, true)
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %d, err = %v", len(items), err)
	}
	if _, err := d.GetWorkspace(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("workspace: %v", err)
	}
}

func TestPushSubscriptionMovesWithTheWorkspace(t *testing.T) {
	d := newTestDB(t)
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "")
	b := newIsoWS(t, d, "other", "isob", "en-GB")
	ctx := context.Background()
	// The browser of A signs in to B: the endpoint stays, the keys change.
	if err := b.s.SavePushSubscription(ctx, PushSubscription{Endpoint: a.endpoint, P256dh: "k2", Auth: "a2"}); err != nil {
		t.Fatal(err)
	}
	inA, err := a.s.ListPushSubscriptions(ctx)
	if err != nil || len(inA) != 0 {
		t.Fatalf("workspace A keeps %+v, err = %v", inA, err)
	}
	inB, err := b.s.ListPushSubscriptions(ctx)
	if err != nil || len(inB) != 2 {
		t.Fatalf("workspace B has %+v, err = %v", inB, err)
	}
	var moved PushSubscription
	for _, p := range inB {
		if p.Endpoint == a.endpoint {
			moved = p
		}
	}
	if moved.P256dh != "k2" || moved.Auth != "a2" {
		t.Fatalf("the moved subscription has %+v, want the new keys", moved)
	}
	// B may remove it, A may not.
	if err := a.s.DeletePushSubscription(ctx, a.endpoint); err != nil {
		t.Fatal(err)
	}
	if inB, _ = b.s.ListPushSubscriptions(ctx); len(inB) != 2 {
		t.Fatalf("A deleted a subscription of B: %+v", inB)
	}
}

func TestWorkspacesOfTheDatabase(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	if err := d.CreateWorkspace(ctx, "other", "Other", map[core.StepType]core.StepSetting{
		core.StepPlan: {Model: "model-x", Effort: "low"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateWorkspace(ctx, "other", "Again", nil); !errors.Is(err, ErrExists) {
		t.Fatalf("a second workspace with the id: %v", err)
	}
	list, err := d.Workspaces(ctx)
	if err != nil || len(list) != 2 || list[0].ID != DefaultWorkspaceID || list[1].ID != "other" ||
		list[1].State != WorkspaceActive || list[1].StateReason != "" {
		t.Fatalf("workspaces = %+v, err = %v", list, err)
	}
	steps, err := d.Workspace("other").StepSettings(ctx)
	if err != nil || steps[core.StepPlan].Model != "model-x" {
		t.Fatalf("seeded steps = %+v, err = %v", steps, err)
	}
	if _, err := d.Workspace("other").OwnerLocale(ctx); err != nil {
		t.Fatalf("the settings row of the new workspace: %v", err)
	}

	if err := d.SetWorkspaceState(ctx, "other", WorkspaceReauth, "sign in again"); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetWorkspace(ctx, "other")
	if err != nil || got.State != WorkspaceReauth || got.StateReason != "sign in again" {
		t.Fatalf("state = %+v, err = %v", got, err)
	}
	if err := d.SetWorkspaceState(ctx, "other", "gone", ""); err == nil {
		t.Fatal("the database must refuse an unknown state")
	}
	if err := d.SetWorkspaceState(ctx, "missing", WorkspaceActive, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("state of a missing workspace: %v", err)
	}
}

func TestDeviceByIDAndEnrolmentFollowTheTokenWorkspace(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	if err := d.CreateWorkspace(ctx, "other", "Other", nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := d.Workspace("other").CreateEnrolmentToken(ctx, []byte("hash-other"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.Workspace(DefaultWorkspaceID).CreateEnrolmentToken(ctx, []byte("hash-default"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	idOther, err := d.Enrol(ctx, []byte("hash-other"), NewDevice{Name: "mac", PublicKey: bytes.Repeat([]byte{1}, 32)}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	idDefault, err := d.Enrol(ctx, []byte("hash-default"), NewDevice{Name: "mac", PublicKey: bytes.Repeat([]byte{2}, 32)}, nil, now)
	if err != nil {
		t.Fatalf("the same device name in another workspace: %v", err)
	}
	for id, want := range map[string]string{idOther: "other", idDefault: DefaultWorkspaceID} {
		info, workspaceID, err := d.DeviceByID(ctx, id)
		if err != nil || workspaceID != want || info.ID != id {
			t.Fatalf("device %s: workspace %q, err = %v, want %q", id, workspaceID, err, want)
		}
	}
	if _, _, err := d.DeviceByID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing device: %v", err)
	}
	// A token of one workspace does not open the device list of the other.
	if _, err := d.Workspace(DefaultWorkspaceID).GetDeviceInfo(ctx, idOther); !errors.Is(err, ErrNotFound) {
		t.Fatalf("device of the other workspace: %v", err)
	}
}
