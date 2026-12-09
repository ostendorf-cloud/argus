package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func proposalOf(title string) api.ADRProposal {
	return api.ADRProposal{Title: title, Context: "Why " + title, Decision: "Do " + title, Consequences: "Cost of " + title}
}

func recordWrite(number int, slug, title, status string) RecordWrite {
	return RecordWrite{Path: "docs/decisions/" + FileNameOf(number, slug), BlobSHA: "blob-" + slug, ContentSHA256: "sha-" + slug,
		Number: number, Slug: slug, Title: title, Status: status, Date: "2026-12-08", Summary: "summary of " + title, Body: "# " + title + "\n"}
}

// FileNameOf is the name of a record file, as the format has it.
func FileNameOf(number int, slug string) string {
	return fmt.Sprintf("%04d-%s.md", number, slug)
}

func TestAcceptedRecordsAreAttachedToTheSliceThatTheyNameAndTheGateRecordsEveryChoice(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b", "a"))
	first := proposalOf("Use queues")
	second := proposalOf("Use cron")
	p.ADRs = []api.ADRProposal{first, second}
	f.planned(t, p)

	content := "---\nstatus: accepted\ndate: 2026-12-09\n---\n\n# Use queues\n"
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Records: []PlanRecord{
		{Accept: true, Proposal: first, Slice: "b", Slug: "use-queues", Content: content},
		{Proposal: second},
	}})
	if err != nil {
		t.Fatal(err)
	}
	children, err := f.s.ListChildren(ctx, f.item.ID)
	if err != nil || len(children) != 2 {
		t.Fatalf("children: %+v, %v", children, err)
	}
	a, b := children[0], children[1]
	if slices.Contains(a.PlannedPaths, DecisionsPath) || !slices.Contains(b.PlannedPaths, DecisionsPath) || !slices.Contains(b.PlannedPaths, "pkg/b") {
		t.Fatalf("planned paths: %v and %v", a.PlannedPaths, b.PlannedPaths)
	}
	files, err := f.s.WorkItemFiles(ctx, b.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files of b: %+v, %v", files, err)
	}
	// The text is stored exactly as the server rendered it.
	got := files[0]
	if got.Content != content || got.Slug != "use-queues" || got.Target != DecisionsPath || got.State != "pending" || got.Kind != FileKindDecision || got.SHA256 == "" {
		t.Fatalf("file: %+v", got)
	}
	if other, _ := f.s.WorkItemFiles(ctx, a.ID); len(other) != 0 {
		t.Fatalf("files of a: %+v", other)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if len(row.ADRStates) != 2 || row.ADRStates[0].State != "accepted" || row.ADRStates[1].State != "rejected" {
		t.Fatalf("states: %+v", row.ADRStates)
	}
	rejected, err := f.s.RejectedTitles(ctx, f.repo)
	if err != nil || !slices.Equal(rejected, []string{"Use cron"}) {
		t.Fatalf("rejected titles: %v, %v", rejected, err)
	}
	accepted, err := f.s.ProposalTitles(ctx, f.repo, "accepted", 10)
	if err != nil || !slices.Equal(accepted, []string{"Use queues"}) {
		t.Fatalf("accepted titles: %v, %v", accepted, err)
	}
	// The plan of the caller is not changed by the added path.
	if slices.Contains(p.Slices[1].PlannedPaths, DecisionsPath) {
		t.Fatalf("the caller's plan changed: %v", p.Slices[1].PlannedPaths)
	}
}

func TestARecordOfAOneSlicePlanGoesToTheItemItselfAndASlugIsUsedOnce(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("only"))
	one, two := proposalOf("Same title"), proposalOf("Same title")
	p.ADRs = []api.ADRProposal{one, two}
	f.planned(t, p)
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Records: []PlanRecord{
		{Accept: true, Proposal: one, Slice: "only", Slug: "same-title", Content: "one\n"},
		{Accept: true, Proposal: two, Slice: "only", Slug: "same-title", Content: "two\n"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.s.GetWorkItemInfo(ctx, f.item.ID)
	if err != nil || !slices.Contains(info.PlannedPaths, DecisionsPath) {
		t.Fatalf("item: %+v, %v", info, err)
	}
	files, err := f.s.WorkItemFiles(ctx, f.item.ID)
	if err != nil || len(files) != 2 || files[0].Slug != "same-title" || files[1].Slug != "same-title-2" {
		t.Fatalf("files: %+v, %v", files, err)
	}
}

func TestAChoiceThatDoesNotFitTheProposalsRollsTheApprovalBack(t *testing.T) {
	cases := map[string]func(p api.ADRProposal) []PlanRecord{
		"no choice": func(api.ADRProposal) []PlanRecord { return nil },
		"no content": func(p api.ADRProposal) []PlanRecord {
			return []PlanRecord{{Accept: true, Proposal: p, Slice: "a", Slug: "x"}}
		},
		"no slug": func(p api.ADRProposal) []PlanRecord {
			return []PlanRecord{{Accept: true, Proposal: p, Slice: "a", Content: "x"}}
		},
		"unknown slice": func(p api.ADRProposal) []PlanRecord {
			return []PlanRecord{{Accept: true, Proposal: p, Slice: "zz", Slug: "x", Content: "x"}}
		},
		"too many":       func(p api.ADRProposal) []PlanRecord { return []PlanRecord{{Proposal: p}, {Proposal: p}} },
		"none to decide": nil,
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFix(t)
			ctx := context.Background()
			p := planOf(slice("a"), slice("b"))
			if mk != nil {
				p.ADRs = []api.ADRProposal{proposalOf("T")}
			}
			f.planned(t, p)
			var records []PlanRecord
			if mk != nil {
				records = mk(proposalOf("T"))
			} else {
				records = []PlanRecord{{Proposal: proposalOf("T")}}
			}
			_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Records: records})
			if !errors.Is(err, ErrRecordDecision) {
				t.Fatalf("err = %v, want ErrRecordDecision", err)
			}
			children, _ := f.s.ListChildren(ctx, f.item.ID)
			item, _ := f.s.GetWorkItem(ctx, f.item.ID)
			if len(children) != 0 || item.Phase != core.PhaseWaitingOwner {
				t.Fatalf("the approval left %d children and the phase %s", len(children), item.Phase)
			}
		})
	}
}

func TestAPlanSentBackDiscardsItsRecordProposalsAndLeavesNoDecision(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"))
	p.ADRs = []api.ADRProposal{proposalOf("T")}
	f.planned(t, p)
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "split it"); err != nil {
		t.Fatal(err)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if len(row.ADRStates) != 1 || row.ADRStates[0].State != "discarded" {
		t.Fatalf("states: %+v", row.ADRStates)
	}
	if titles, _ := f.s.RejectedTitles(ctx, f.repo); len(titles) != 0 {
		t.Fatalf("rejected titles: %v", titles)
	}
}

func TestTheFilesOfAReadReplaceTheCacheAndTheFileWins(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	first := []RecordWrite{
		recordWrite(1, "one", "One", "accepted"),
		recordWrite(2, "two", "Two", "superseded"),
		{Path: "docs/decisions/0003-broken.md", Number: 3, Slug: "broken", Problem: "the key status is required"},
		recordWrite(4, "four", "Four", "accepted"),
		recordWrite(4, "four-again", "Four again", "accepted"),
	}
	first[1].SupersededBy = 5
	if err := s.ReplaceRecords(ctx, repo, "commit-1", first); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRecords(ctx, RecordFilter{RepositoryID: repo})
	if err != nil || len(rows) != 5 {
		t.Fatalf("rows: %+v, %v", rows, err)
	}
	byPath := map[string]RecordRow{}
	for _, r := range rows {
		byPath[r.Path] = r
	}
	if r := byPath["docs/decisions/0003-broken.md"]; r.Problem == "" || r.Duplicate || r.Number != 3 {
		t.Fatalf("invalid file: %+v", r)
	}
	if a, b := byPath["docs/decisions/0004-four.md"], byPath["docs/decisions/0004-four-again.md"]; !a.Duplicate || !b.Duplicate {
		t.Fatalf("both files of one number must be flagged: %+v %+v", a, b)
	}
	if byPath["docs/decisions/0001-one.md"].Duplicate || byPath["docs/decisions/0001-one.md"].CommitSHA != "commit-1" {
		t.Fatalf("one: %+v", byPath["docs/decisions/0001-one.md"])
	}
	// A usable record that names the newer one gets its id.
	second := []RecordWrite{recordWrite(2, "two", "Two", "superseded"), recordWrite(5, "five", "Five", "accepted")}
	second[0].SupersededBy = 5
	if err := s.ReplaceRecords(ctx, repo, "commit-2", second); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ListRecords(ctx, RecordFilter{RepositoryID: repo})
	if len(rows) != 2 {
		t.Fatalf("the read must replace every row of the repository: %+v", rows)
	}
	var old, newer RecordRow
	for _, r := range rows {
		if r.Number == 2 {
			old = r
		} else {
			newer = r
		}
	}
	if old.SupersededByID != newer.ID || old.Status != "superseded" {
		t.Fatalf("superseded by: %+v, %+v", old, newer)
	}
	taken, err := s.RecordNumbers(ctx, repo)
	if err != nil || !taken[2] || !taken[5] || taken[4] {
		t.Fatalf("numbers: %v, %v", taken, err)
	}
	if _, err := s.RecordByNumber(ctx, repo, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordByNumber(ctx, repo, 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordByNumber of a removed file: %v", err)
	}
	got, err := s.GetRecord(ctx, newer.ID)
	if err != nil || got.Body == "" {
		t.Fatalf("GetRecord: %+v, %v", got, err)
	}
	if byStatus, _ := s.ListRecords(ctx, RecordFilter{RepositoryID: repo, Status: "accepted"}); len(byStatus) != 1 {
		t.Fatalf("status filter: %+v", byStatus)
	}
	if found, _ := s.ListRecords(ctx, RecordFilter{Query: "five:*"}); len(found) != 1 || found[0].Number != 5 {
		t.Fatalf("search: %+v", found)
	}
}

func TestAnAttachedFileTurnsWrittenWhenAFileWithItsHashShowsUp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	item, err := s.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: repo, Title: "Record decision: One", ChangeTitle: "record decision: One",
		Body: "b", Target: DecisionsPath, BranchSlug: "decision-one",
		File: NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "one", Content: "text one\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if item.CommitType != "docs" || item.Next != core.StepImplement || !slices.Equal(item.PlannedPaths, []string{DecisionsPath}) ||
		item.ChangeTitle != "record decision: One" || item.BranchSlug != "decision-one" {
		t.Fatalf("item: %+v", item)
	}
	files, _ := s.PendingWorkItemFiles(ctx, item.ID)
	if len(files) != 1 {
		t.Fatalf("files: %+v", files)
	}
	// Another content with the number does not count.
	other := recordWrite(1, "one", "One", "accepted")
	other.ContentSHA256 = "not-the-hash"
	if err := s.ReplaceRecords(ctx, repo, "c1", []RecordWrite{other}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 1 {
		t.Fatalf("a file with other bytes must not complete the attachment: %+v", pending)
	}
	// The global scope does not complete a file of a repository.
	global := recordWrite(1, "one", "One", "accepted")
	global.Path = "decisions/0001-one.md"
	global.ContentSHA256 = files[0].SHA256
	if err := s.ReplaceRecords(ctx, "", "c1", []RecordWrite{global}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 1 {
		t.Fatalf("a global record must not complete a repository file: %+v", pending)
	}
	same := recordWrite(1, "one", "One", "accepted")
	same.ContentSHA256 = files[0].SHA256
	if err := s.ReplaceRecords(ctx, repo, "c2", []RecordWrite{same}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 0 {
		t.Fatalf("the file must be written: %+v", pending)
	}
	all, _ := s.WorkItemFiles(ctx, item.ID)
	if len(all) != 1 || all[0].State != "written" {
		t.Fatalf("files: %+v", all)
	}
}

func TestACancelledWorkItemDropsItsPendingFilesAndFreesTheDecision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	asked := startedItem(t, s, repo)
	card := openCard(t, s, asked, core.CardQuestion, []core.CardOption{{Label: "SQLite"}, {Label: "PostgreSQL"}})
	if _, err := s.AnswerCard(ctx, card.ID, "PostgreSQL"); err != nil {
		t.Fatal(err)
	}
	decisions, err := s.ListDecisions(ctx, DecisionFilter{})
	if err != nil || len(decisions) != 1 || decisions[0].RecordWorkItemID != "" {
		t.Fatalf("decisions: %+v, %v", decisions, err)
	}
	promote := func() (WorkItemInfo, error) {
		return s.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: repo, Title: "Record decision: Use PostgreSQL", ChangeTitle: "record decision: Use PostgreSQL",
			Body: "b", Target: DecisionsPath, BranchSlug: "decision-use-postgresql",
			File: NewWorkItemFile{Kind: FileKindDecision, Target: DecisionsPath, Slug: "use-postgresql", Content: "x\n", DecisionID: decisions[0].ID}})
	}
	item, err := promote()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promote(); !errors.Is(err, ErrRecordPromoted) {
		t.Fatalf("a second promotion: %v", err)
	}
	decisions, _ = s.ListDecisions(ctx, DecisionFilter{})
	if decisions[0].RecordWorkItemID != item.ID {
		t.Fatalf("the decision must name the work item: %+v", decisions[0])
	}
	if _, err := s.Decide(ctx, item.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 0 {
		t.Fatalf("pending after the cancel: %+v", pending)
	}
	if all, _ := s.WorkItemFiles(ctx, item.ID); len(all) != 0 {
		t.Fatalf("a dropped file is not wanted any more: %+v", all)
	}
	decisions, _ = s.ListDecisions(ctx, DecisionFilter{})
	if decisions[0].RecordWorkItemID != "" {
		t.Fatalf("the decision must be free again: %+v", decisions[0])
	}
	if _, err := promote(); err != nil {
		t.Fatalf("promote again: %v", err)
	}
}

func TestTheGlobalRecordsAreReplacedWithTheActivationAndGoWithTheConfigurationRepository(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	cfgRepo, err := s.CreateRepository(ctx, "org/config")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetConfigRepo(ctx, "org/config", cfgRepo); err != nil {
		t.Fatal(err)
	}
	commit := func(c string) NewConfigState {
		return NewConfigState{CommitSHA: c, RefName: "v-" + c[:4], RefKind: "tag", Refs: []ConfigRef{{Name: "v-" + c[:4], Kind: "tag"}},
			FetchedAt: s.now(), Valid: true, Bundle: []byte(`{"version":1}`), BundleHash: "hash-" + c[:4]}
	}
	one, _, err := s.UpsertConfigState(ctx, "org/config", commit("1111111111111111111111111111111111111111"))
	if err != nil {
		t.Fatal(err)
	}
	two, _, err := s.UpsertConfigState(ctx, "org/config", commit("2222222222222222222222222222222222222222"))
	if err != nil {
		t.Fatal(err)
	}
	globalRecord := func(number int, slug string) RecordWrite {
		w := recordWrite(number, slug, "Global "+slug, "accepted")
		w.Path = "decisions/" + FileNameOf(number, slug)
		return w
	}
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: one.ID, Kind: ConfigActivate, At: s.now(),
		Records: []RecordWrite{globalRecord(1, "a"), globalRecord(2, "b")}}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRecords(ctx, RecordFilter{Scope: "global"})
	if err != nil || len(rows) != 2 || rows[0].RepositoryID != "" || rows[0].Number != 2 || rows[0].CommitSHA != one.CommitSHA {
		t.Fatalf("global records: %+v, %v", rows, err)
	}
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: two.ID, Kind: ConfigActivate, ExpectActive: one.ID, At: s.now(),
		Records: []RecordWrite{globalRecord(3, "c")}}); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ListRecords(ctx, RecordFilter{Scope: "global"})
	if len(rows) != 1 || rows[0].Number != 3 {
		t.Fatalf("the activation must replace the global records: %+v", rows)
	}
	// A rollback brings the records of the earlier state back.
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: one.ID, Kind: ConfigRollback, ExpectActive: two.ID, At: s.now(),
		Records: []RecordWrite{globalRecord(1, "a"), globalRecord(2, "b")}}); err != nil {
		t.Fatal(err)
	}
	if rows, _ = s.ListRecords(ctx, RecordFilter{Scope: "global"}); len(rows) != 2 {
		t.Fatalf("after the rollback: %+v", rows)
	}
	// The own repository of a record is not a scope of the repository filter.
	if rows, _ = s.ListRecords(ctx, RecordFilter{RepositoryID: cfgRepo}); len(rows) != 0 {
		t.Fatalf("the repository filter must leave the global records out: %+v", rows)
	}
	if err := s.ClearConfigRepo(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ = s.ListRecords(ctx, RecordFilter{Scope: "global"}); len(rows) != 0 {
		t.Fatalf("the global records go with the configuration repository: %+v", rows)
	}
}

func TestBriefRecordsNameTheAcceptedRecordsOfTheRepositoryAndTheGlobalOnes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	if err := s.ReplaceRecords(ctx, repo, "c", []RecordWrite{
		recordWrite(1, "a", "A", "accepted"), recordWrite(2, "b", "B", "proposed"), recordWrite(3, "c", "C", "accepted"),
		{Path: "docs/decisions/0004-bad.md", Number: 4, Slug: "bad", Problem: "x"},
	}); err != nil {
		t.Fatal(err)
	}
	global := recordWrite(1, "g", "G", "accepted")
	global.Path = "decisions/0001-g.md"
	if err := s.ReplaceRecords(ctx, "", "c", []RecordWrite{global}); err != nil {
		t.Fatal(err)
	}
	own, glob, more, err := s.BriefRecords(ctx, repo)
	if err != nil || more || len(own) != 2 || own[0].Number != 3 || own[1].Number != 1 || len(glob) != 1 || glob[0].Slug != "g" {
		t.Fatalf("own %+v, global %+v, more %v, err %v", own, glob, more, err)
	}
}
