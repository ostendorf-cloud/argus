package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/github"
)

// slice creates a ready slice of its own paths, so it runs next to another one.
func (e *env) slice(title, typ, path string) api.WorkItem {
	e.t.Helper()
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID,
		Title: title, Body: "b", ReadySlice: true, CommitType: typ, PlannedPaths: []string{path}}, &item)
	return item
}

func TestNumberedSlug(t *testing.T) {
	long := strings.Repeat("a", 50)
	for _, tc := range []struct {
		slug string
		n    int
		want string
	}{
		{"add-it", 0, "add-it"},
		{"add-it", 1, "add-it"},
		{"add-it", 2, "add-it-2"},
		{"add-it", 13, "add-it-13"},
		{long, 2, strings.Repeat("a", 48) + "-2"},
		{long, 10, strings.Repeat("a", 47) + "-10"},
		{strings.Repeat("ab-", 16) + "ab", 3, strings.Repeat("ab-", 15) + "ab-3"},
	} {
		got := numberedSlug(tc.slug, tc.n)
		if got != tc.want || !commitrules.ValidSlug(got) {
			t.Errorf("numberedSlug(%q, %d) = %q, want %q", tc.slug, tc.n, got, tc.want)
		}
	}
}

func TestBranchNameFollowsTheConvention(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID,
		Title: "Fix the CI cache", Body: "b", ReadySlice: true, CommitType: "fix", PlannedPaths: []string{"a"}}, &item)
	job := e.job(dev)
	if job.Branch != "fix/fix-the-ci-cache" || job.CommitType != "fix" || !job.CreateBranch {
		t.Fatalf("job = %+v", job)
	}
	if err := commitrules.CheckBranch(job.Branch); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(job.Branch, item.ID) || commitrules.MentionsTool(job.Branch) {
		t.Fatalf("branch %q holds the id or the tool name", job.Branch)
	}
	if d := e.detail(item.ID); d.Branch != job.Branch || d.CommitType != "fix" || d.BranchSlug != "fix-the-ci-cache" {
		t.Fatalf("detail = %+v", d.WorkItem)
	}
}

func TestBranchNameIsUniqueAmongOpenItemsAndAtGitHub(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")

	// A branch of someone else exists at GitHub. It is never reused: the next free name wins.
	e.gh.pushed("feat/same-title", sha1)
	first := e.newItem("Same title")
	jobFirst := e.job(dev)
	if jobFirst.Branch != "feat/same-title-2" {
		t.Fatalf("first branch = %q, want the numbered name next to the existing branch", jobFirst.Branch)
	}
	if _, ok := e.gh.heads["feat/same-title"]; !ok || e.gh.heads["feat/same-title"] != sha1 {
		t.Fatal("the branch of someone else changed")
	}

	// A second open item with the same title skips the name of the first.
	second := e.slice("Same title", "feat", "internal/bar")
	dev2 := e.enrol("laptop")
	jobSecond := e.job(dev2)
	if jobSecond.Branch != "feat/same-title-3" {
		t.Fatalf("second branch = %q", jobSecond.Branch)
	}
	// The name stays with the item: a later job of the same item reuses its own record.
	e.implemented(dev, jobFirst, sha2)
	e.gh.setCI(sha2, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(first.ID, "ready", "review")
	review := e.job(dev)
	if review.Branch != "feat/same-title-2" || review.CreateBranch {
		t.Fatalf("review job = %+v", review)
	}
	if got := e.detail(second.ID).Branch; got != "feat/same-title-3" {
		t.Fatalf("second item branch = %q", got)
	}

	// A cancelled item frees its name for the next item, once the branch is gone.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+second.ID+"/cancel", nil, nil)
	e.finish(dev2, jobSecond, api.FinishRequest{Outcome: api.OutcomeCancelled})
	e.ticks(3)
	third := e.slice("Same title", "feat", "internal/baz")
	if got := e.job(dev2); got.WorkItemID != third.ID || got.Branch != "feat/same-title-3" {
		t.Fatalf("third job = %+v", got)
	}
}

// branchCreated reads the record that a push of Argus created the branch of the item.
func (e *env) branchCreated(id string) bool {
	e.t.Helper()
	var created bool
	if err := e.pool.QueryRow(context.Background(), `SELECT branch_created FROM work_item WHERE id = $1`, id).Scan(&created); err != nil {
		e.t.Fatal(err)
	}
	return created
}

func TestOnlyASuccessfulPushRecordsTheBranchAsCreated(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Record the push")
	job := e.job(dev)
	if e.branchCreated(item.ID) {
		t.Fatal("the branch counts as created before any push")
	}
	// A failed run created nothing, whatever the runner says. The retry creates the branch.
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeFailed, BranchCreated: true, Error: "x"})
	if e.branchCreated(item.ID) {
		t.Fatal("a failed run recorded the branch as created")
	}
	retry := e.job(dev)
	if retry.Branch != job.Branch || !retry.CreateBranch {
		t.Fatalf("retry job = %+v, first job = %+v", retry, job)
	}
	e.implemented(dev, retry, sha1)
	if !e.branchCreated(item.ID) {
		t.Fatal("the push that created the branch was not recorded")
	}
}

func TestReviewRunCannotRecordABranch(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, review := e.toReview(dev, "Review it", sha1)
	if !e.branchCreated(item.ID) {
		t.Fatal("the implement run did not record its branch")
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET branch_created = false WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, BranchCreated: true,
		Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
	if e.branchCreated(item.ID) {
		t.Fatal("a review run recorded a branch")
	}
}

// A push whose report was lost leaves the branch at GitHub without a record. The next attempt
// takes the next free name, the timeline names the leftover and nothing is deleted.
func TestRefusedCreatePushMovesTheItemToTheNextName(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Lost report")
	first := e.job(dev)
	if first.Branch != "feat/lost-report" {
		t.Fatalf("branch = %q", first.Branch)
	}
	// The branch exists now: the runner pushed, but the report never arrived, or a human made it.
	e.gh.pushed(first.Branch, sha1)
	e.finish(dev, first, api.FinishRequest{Outcome: api.OutcomeFailed,
		Error: `push failed, the branch "feat/lost-report" ` + api.BranchExistsMarker + `: rejected`})
	d := e.detail(item.ID)
	if d.Branch != "feat/lost-report-2" || audited(d, "branch_exists", "feat/lost-report exists at GitHub") != 1 ||
		audited(d, "branch_exists", "The next attempt uses feat/lost-report-2.") != 1 {
		t.Fatalf("branch %q, audit %+v", d.Branch, d.Audit)
	}
	second := e.job(dev)
	if second.Branch != "feat/lost-report-2" || !second.CreateBranch {
		t.Fatalf("second job = %+v", second)
	}
	// The leftover is neither adopted nor deleted.
	if got := e.gh.heads["feat/lost-report"]; got != sha1 || len(e.gh.deleted) != 0 {
		t.Fatalf("leftover = %q, deleted = %v", got, e.gh.deleted)
	}
	e.implemented(dev, second, sha2)
	if !e.branchCreated(item.ID) {
		t.Fatal("the push to the new name was not recorded")
	}
	// A cancel deletes the branch it created and still leaves the leftover alone.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.ticks(3)
	if len(e.gh.deleted) != 1 || e.gh.deleted[0] != "feat/lost-report-2" {
		t.Fatalf("deleted = %v", e.gh.deleted)
	}
}

// The marker in an error text renames nothing by itself: the branch must exist at GitHub.
func TestMarkerRenamesOnlyABranchThatExists(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exists     bool
		existsErr  error
		wantBranch string
		wantRow    int
	}{
		{"branch exists", true, nil, "feat/marker-case-2", 1},
		{"branch does not exist", false, nil, "feat/marker-case", 0},
		{"GitHub cannot say", false, errBoom, "feat/marker-case", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			dev := e.enrol("mac")
			item := e.newItem("Marker case")
			job := e.job(dev)
			if tc.exists {
				e.gh.pushed(job.Branch, sha1)
			}
			e.gh.set(func(f *fakeGitHub) { f.existsErr = tc.existsErr })
			// Session output or a network error can carry the marker text.
			e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeFailed,
				Error: "push failed: dial tcp: i/o timeout " + api.BranchExistsMarker})
			d := e.detail(item.ID)
			if d.Branch != tc.wantBranch || audited(d, "branch_exists", "") != tc.wantRow {
				t.Fatalf("branch %q, audit %+v", d.Branch, d.Audit)
			}
			// The retry works with the name that is stored.
			e.gh.set(func(f *fakeGitHub) { f.existsErr = nil })
			if again := e.job(dev); again.Branch != tc.wantBranch {
				t.Fatalf("retry branch = %q, want %q", again.Branch, tc.wantBranch)
			}
		})
	}
}

func TestSameTitleWithAnotherTypeIsAnotherBranch(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.newItem("Handle the edge")
	e.slice("Handle the edge", "fix", "internal/bar")
	dev2 := e.enrol("laptop")
	first, second := e.job(dev).Branch, e.job(dev2).Branch
	branches := map[string]bool{first: true, second: true}
	if !branches["feat/handle-the-edge"] || !branches["fix/handle-the-edge"] || len(branches) != 2 {
		t.Fatalf("branches = %v", branches)
	}
}

func TestNoFreeBranchNameEndsInACardForTheOwner(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Taken everywhere")
	e.gh.pushed("feat/taken-everywhere", sha1)
	for n := 2; n <= maxBranchTries; n++ {
		e.gh.pushed(fmt.Sprintf("feat/taken-everywhere-%d", n), sha1)
	}
	// Every try fails with the same clear reason until the attempts are used up.
	for range 3 {
		e.noJob(dev)
	}
	d := e.state(item.ID, "waiting_owner", "implement")
	if d.CardReason != "attempts" || audited(d, "step_failed", "no free branch name: feat/taken-everywhere") != 3 || d.Branch != "" {
		t.Fatalf("card %q, branch %q, audit %+v", d.CardReason, d.Branch, d.Audit)
	}
	// The attempts card carries the fixed options, and the failure text of the retries.
	cards := openCards(e)
	if len(cards) != 1 || len(cards[0].Options) != 2 || cards[0].Options[0].Key != "continue" || cards[0].Options[1].Key != "cancel" ||
		!strings.Contains(cards[0].Question, "no free branch name") {
		t.Fatalf("cards = %+v", cards)
	}
	if len(e.gh.heads) != maxBranchTries {
		t.Fatalf("a branch was created or removed at GitHub: %d branches", len(e.gh.heads))
	}
}
