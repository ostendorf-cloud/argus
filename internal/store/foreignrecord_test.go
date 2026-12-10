package store

import (
	"context"
	"slices"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func ruleRecordWrite(key string, number int, slug, status string) RecordWrite {
	w := recordWrite(number, slug, "Title "+slug, status)
	w.Path = RuleDecisionsPath(key) + "/" + FileNameOf(number, slug)
	w.RuleKey = key
	return w
}

func TestTheRecordsOfTheConfigurationForARepositoryNumberApartAndStayInTheirRepository(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	other, err := s.CreateRepository(ctx, "ostendorf-cloud/other")
	if err != nil {
		t.Fatal(err)
	}
	global := recordWrite(1, "global", "Global", "accepted")
	global.Path = "decisions/" + FileNameOf(1, "global")
	// The same number in three directories is no duplicate.
	recs := []RecordWrite{
		global,
		ruleRecordWrite("ostendorf-cloud/argus", 1, "queue", "accepted"),
		ruleRecordWrite("ostendorf-cloud/argus", 2, "cache", "rejected"),
		ruleRecordWrite("ostendorf-cloud/other", 1, "mail", "accepted"),
		ruleRecordWrite("nobody/unregistered", 1, "ghost", "accepted"),
	}
	if err := s.ReplaceRecords(ctx, "", "c1", recs); err != nil {
		t.Fatal(err)
	}
	// The files of the repository itself are another scope and keep their own numbering.
	if err := s.ReplaceRecords(ctx, repo, "c1", []RecordWrite{recordWrite(1, "own", "Own", "accepted")}); err != nil {
		t.Fatal(err)
	}

	all, err := s.ListRecords(ctx, RecordFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, r := range all {
		if r.Duplicate || r.Problem != "" {
			t.Fatalf("record %+v is flagged", r)
		}
		titles = append(titles, r.Title)
	}
	slices.Sort(titles)
	// The record of a repository that is not registered stays out.
	if !slices.Equal(titles, []string{"Global", "Own", "Title cache", "Title mail", "Title queue"}) {
		t.Fatalf("titles = %v", titles)
	}

	own, glob, _, err := s.BriefRecords(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var ownTitles []string
	for _, r := range own {
		ownTitles = append(ownTitles, r.Title+"|"+r.RuleKey+"|"+r.RepositoryID)
	}
	slices.Sort(ownTitles)
	if !slices.Equal(ownTitles, []string{"Own||" + repo, "Title queue|ostendorf-cloud/argus|" + repo}) || len(glob) != 1 {
		t.Fatalf("brief records = %v and %d global", ownTitles, len(glob))
	}
	otherOwn, _, _, err := s.BriefRecords(ctx, other)
	if err != nil || len(otherOwn) != 1 || otherOwn[0].Title != "Title mail" {
		t.Fatalf("brief records of the other repository = %+v, %v", otherOwn, err)
	}

	// Numbers and lookups are per directory.
	numbers, err := s.RecordNumbersIn(ctx, "", "ostendorf-cloud/argus")
	if err != nil || !numbers[1] || !numbers[2] || len(numbers) != 2 {
		t.Fatalf("numbers = %v, %v", numbers, err)
	}
	if n, _ := s.RecordNumbers(ctx, ""); len(n) != 1 || !n[1] {
		t.Fatalf("global numbers = %v", n)
	}
	if n, _ := s.RecordNumbers(ctx, repo); len(n) != 1 || !n[1] {
		t.Fatalf("numbers of the repository = %v", n)
	}
	got, err := s.RecordByNumberIn(ctx, "", "ostendorf-cloud/argus", 1)
	if err != nil || got.Title != "Title queue" {
		t.Fatalf("lookup = %+v, %v", got, err)
	}
	if g, err := s.RecordByNumber(ctx, "", 1); err != nil || g.Title != "Global" {
		t.Fatalf("global lookup = %+v, %v", g, err)
	}

	// A read of the repository replaces its own files and leaves the records of the configuration.
	if err := s.ReplaceRecords(ctx, repo, "c2", nil); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.ListRecords(ctx, RecordFilter{RepositoryID: repo}); len(rows) != 2 {
		t.Fatalf("records of the repository = %+v", rows)
	}
	// A new activation replaces all records of the configuration, global and per repository.
	if err := s.ReplaceRecords(ctx, "", "c3", []RecordWrite{global}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.ListRecords(ctx, RecordFilter{RepositoryID: repo}); len(rows) != 0 {
		t.Fatalf("records of the repository after the new state = %+v", rows)
	}
}

func TestADuplicateNumberInOneDirectoryOfTheConfigurationIsFlagged(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	recs := []RecordWrite{
		ruleRecordWrite("ostendorf-cloud/argus", 1, "one", "accepted"),
		ruleRecordWrite("ostendorf-cloud/argus", 1, "uno", "accepted"),
	}
	if err := s.ReplaceRecords(ctx, "", "c1", recs); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRecords(ctx, RecordFilter{RepositoryID: repo})
	if err != nil || len(rows) != 2 || !rows[0].Duplicate || !rows[1].Duplicate {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestARecordFileOfTheConfigurationForARepositoryTurnsWrittenWhenItShowsUp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	cfgRepo, err := s.CreateRepository(ctx, "ostendorf-cloud/config")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO config_repo (workspace_id, repository, repository_id) VALUES ($1, 'ostendorf-cloud/config', $2)`,
		s.workspaceID, cfgRepo); err != nil {
		t.Fatal(err)
	}
	dir := RuleDecisionsPath("ostendorf-cloud/argus")
	item, err := s.CreateRecordWorkItem(ctx, RecordWorkItem{RepositoryID: cfgRepo, Title: "Record decision: One", ChangeTitle: "record decision: One",
		Body: "b", Target: dir, BranchSlug: "decision-one",
		File: NewWorkItemFile{Kind: FileKindDecision, Target: dir, Slug: "one", Content: "text one\n"}})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := s.PendingWorkItemFiles(ctx, item.ID)
	if len(files) != 1 {
		t.Fatalf("files: %+v", files)
	}
	// The global directory does not complete a file of another directory.
	global := recordWrite(1, "one", "One", "accepted")
	global.Path = "decisions/0001-one.md"
	global.ContentSHA256 = files[0].SHA256
	if err := s.ReplaceRecords(ctx, "", "c1", []RecordWrite{global}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 1 {
		t.Fatalf("a global record must not complete the file: %+v", pending)
	}
	w := ruleRecordWrite("ostendorf-cloud/argus", 1, "one", "accepted")
	w.ContentSHA256 = files[0].SHA256
	if err := s.ReplaceRecords(ctx, "", "c2", []RecordWrite{w}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := s.PendingWorkItemFiles(ctx, item.ID); len(pending) != 0 {
		t.Fatalf("the file must be written: %+v", pending)
	}
	_ = repo
}

func TestAnAcceptedRecordWithAnItemGetsAWorkItemOfItsOwnAndNoPlannedPath(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	cfgRepo, err := f.s.CreateRepository(ctx, "ostendorf-cloud/config")
	if err != nil {
		t.Fatal(err)
	}
	p := planOf(slice("a"))
	first := proposalOf("Use queues")
	p.ADRs = []api.ADRProposal{first}
	f.planned(t, p)

	dir := RuleDecisionsPath("ostendorf-cloud/argus")
	content := "---\nstatus: accepted\ndate: 2026-12-09\n---\n\n# Use queues\n"
	rec := PlanRecord{Accept: true, Proposal: first, Slice: "a", Slug: "use-queues", Content: content, Item: &RecordWorkItem{
		RepositoryID: cfgRepo, Title: "Record decision: Use queues", ChangeTitle: "record decision: use queues", Body: "b",
		Target: dir, BranchSlug: "decision-use-queues",
		File: NewWorkItemFile{Kind: FileKindDecision, Target: dir, Slug: "use-queues", Content: content}}}
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Records: []PlanRecord{rec}}); err != nil {
		t.Fatal(err)
	}
	// The slice of the repository carries no file and no path of a record.
	slice0, err := f.s.GetWorkItemInfo(ctx, f.item.ID)
	if err != nil || slices.Contains(slice0.PlannedPaths, DecisionsPath) || slices.Contains(slice0.PlannedPaths, dir) {
		t.Fatalf("planned paths = %v, %v", slice0.PlannedPaths, err)
	}
	if files, _ := f.s.WorkItemFiles(ctx, f.item.ID); len(files) != 0 {
		t.Fatalf("files of the slice = %+v", files)
	}
	var id string
	if err := f.s.pool.QueryRow(ctx, `SELECT id FROM work_item WHERE repository_id = $1`, cfgRepo).Scan(&id); err != nil {
		t.Fatal(err)
	}
	files, _ := f.s.WorkItemFiles(ctx, id)
	if len(files) != 1 || files[0].Target != dir || files[0].Content != content {
		t.Fatalf("files of the work item of the configuration repository = %+v", files)
	}
	// The decision of the owner is kept and points at the file.
	titles, err := f.s.ProposalTitles(ctx, f.repo, "accepted", 10)
	if err != nil || len(titles) != 1 || titles[0] != "Use queues" {
		t.Fatalf("accepted titles = %v, %v", titles, err)
	}
}
