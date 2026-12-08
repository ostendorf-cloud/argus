package server

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// toWaitingCI drives a new item to waiting_ci with a pull request on the branch of the job.
func (e *env) toWaitingCI(d device, title string) (api.WorkItem, api.Job) {
	e.t.Helper()
	item := e.newItem(title)
	job := e.job(d)
	e.implemented(d, job, sha1)
	e.tick()
	got := e.state(item.ID, "waiting_ci", "precheck")
	if got.PRNumber == 0 {
		e.t.Fatalf("no pull request: %+v", got.WorkItem)
	}
	return item, job
}

func (e *env) usageOfRepo() api.Usage {
	e.t.Helper()
	var report api.UsageReport
	e.must(http.StatusOK, http.MethodGet, "/api/v1/usage?days=7", nil, &report)
	if len(report.ByRepository) != 1 {
		e.t.Fatalf("usage by repository = %+v", report.ByRepository)
	}
	return report.ByRepository[0].Usage
}

func (e *env) deletedAt(id string) bool {
	e.t.Helper()
	var deleted bool
	if err := e.pool.QueryRow(context.Background(), `SELECT deleted_at IS NOT NULL FROM work_item WHERE id = $1`, id).Scan(&deleted); err != nil {
		e.t.Fatal(err)
	}
	return deleted
}

func TestCancelClosesThePullRequestAndDeletesTheBranch(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "Cancel with a pull request")

	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	if d := e.detail(item.ID); !d.CleanupPending || d.Phase != "cancelled" {
		t.Fatalf("after the cancel: %+v", d.WorkItem)
	}
	e.tick()
	d := e.detail(item.ID)
	if audited(d, "cleanup", "pull request #1 closed") != 1 || audited(d, "cleanup", "branch "+job.Branch+" deleted") != 1 {
		t.Fatalf("after the cleanup: audit %+v", d.Audit)
	}
	// One more look at the branch follows on the next pass.
	if !d.CleanupPending {
		t.Fatal("the cleanup ended without the second look")
	}
	if pr := e.gh.pr(1); pr.State != "closed" {
		t.Fatalf("pull request = %+v", pr)
	}
	if !reflect.DeepEqual(e.gh.comments[1], []string{"Closed without merging."}) || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) {
		t.Fatalf("comments = %v, deleted = %v", e.gh.comments, e.gh.deleted)
	}
	// The cleanup runs once.
	e.ticks(2)
	if d = e.detail(item.ID); len(e.gh.deleted) != 1 || d.CleanupPending || d.CleanupFailed {
		t.Fatalf("deleted = %v, detail = %+v", e.gh.deleted, d.WorkItem)
	}
}

func TestCleanupDeletesABranchThatReturns(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "Late push")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.tick()
	// A runner whose run was marked lost pushes late and brings the branch back.
	e.gh.pushed(job.Branch, sha2)
	e.tick()
	d := e.detail(item.ID)
	if !reflect.DeepEqual(e.gh.deleted, []string{job.Branch, job.Branch}) || audited(d, "cleanup_branch_returned", job.Branch) != 1 || d.CleanupPending {
		t.Fatalf("deleted = %v, audit = %+v", e.gh.deleted, d.Audit)
	}
	// The second look is the last one.
	e.gh.pushed(job.Branch, sha2)
	e.ticks(2)
	if len(e.gh.deleted) != 2 {
		t.Fatalf("deleted = %v", e.gh.deleted)
	}
}

func TestNoPushTokenForACancelledItem(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Cancelled while running")
	job := e.job(dev)
	path := "/runner/v1/runs/" + job.RunID + "/token"
	if status := e.runner(dev, path, nil, nil); status != http.StatusOK {
		t.Fatalf("token of a live run = %d", status)
	}
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	if status := e.runner(dev, path, nil, nil); status != http.StatusConflict {
		t.Fatalf("token of a cancelled item = %d, want 409", status)
	}

	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeCancelled})

	// A run that was marked lost gets none either.
	lost := e.newItem("Lost run")
	jobLost := e.job(dev)
	if _, err := e.pool.Exec(context.Background(), `UPDATE run SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, jobLost.RunID); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if got := e.detail(lost.ID); got.Runs[0].Status != "lost" {
		t.Fatalf("run = %+v", got.Runs[0])
	}
	if status := e.runner(dev, "/runner/v1/runs/"+jobLost.RunID+"/token", nil, nil); status != http.StatusConflict {
		t.Fatalf("token of a lost run = %d, want 409", status)
	}
}

func TestCleanupWaitsForTheRunningRun(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Cancel while running")
	job := e.job(dev)

	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.tick()
	if len(e.gh.deleted) != 0 || !e.detail(item.ID).CleanupPending {
		t.Fatalf("the branch was deleted while the runner may still push: %v", e.gh.deleted)
	}
	var beat api.HeartbeatResponse
	if status := e.runner(dev, "/runner/v1/runs/"+job.RunID+"/heartbeat", api.HeartbeatRequest{}, &beat); status != http.StatusOK || !beat.Cancel {
		t.Fatalf("heartbeat = %d, %+v", status, beat)
	}
	// The push of the runner won the race against the cancel and created the branch.
	e.implemented(dev, job, sha1)
	e.ticks(2)
	if !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) || e.detail(item.ID).CleanupPending {
		t.Fatalf("deleted = %v, detail = %+v", e.gh.deleted, e.detail(item.ID).WorkItem)
	}
}

func TestCleanupRetriesAndGivesUp(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "GitHub fails")
	e.gh.set(func(f *fakeGitHub) { f.branchErr = errBoom })

	// The cancel itself does not depend on GitHub.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.tick()
	d := e.detail(item.ID)
	if !d.CleanupPending || audited(d, "cleanup_failed", "try 1 of 5") != 1 || e.gh.pr(1).State != "closed" {
		t.Fatalf("after the first try: %+v, pr %+v", d.Audit, e.gh.pr(1))
	}
	// The pull request is closed already, the next try deletes the branch. It waits one minute.
	e.gh.set(func(f *fakeGitHub) { f.branchErr = nil })
	e.ticks(2)
	if d = e.detail(item.ID); len(e.gh.deleted) != 0 || audited(d, "cleanup_failed", "") != 1 {
		t.Fatalf("a try before its time: %+v", d.Audit)
	}
	e.clock.Add(time.Minute)
	e.ticks(2)
	d = e.detail(item.ID)
	if d.CleanupPending || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) || audited(d, "cleanup_failed", "") != 1 {
		t.Fatalf("after the retry: %+v", d.Audit)
	}

	// A failure that does not end stops after five tries and says so. The waits grow.
	item2 := e.newItem("GitHub keeps failing")
	job2 := e.job(dev)
	e.gh.set(func(f *fakeGitHub) { f.branchErr = errBoom })
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item2.ID+"/cancel", nil, nil)
	e.implemented(dev, job2, sha2)
	e.tick()
	for i, wait := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour} {
		e.clock.Add(wait - time.Second)
		e.tick()
		if n := audited(e.detail(item2.ID), "cleanup_failed", ""); n != i+1 {
			t.Fatalf("a try %v after the failure %d: %d failures", wait-time.Second, i+1, n)
		}
		e.clock.Add(time.Second)
		e.tick()
	}
	d = e.detail(item2.ID)
	if d.CleanupPending || !d.CleanupFailed || audited(d, "cleanup_failed", "") != 5 || audited(d, "cleanup_gave_up", "") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
	e.clock.Add(24 * time.Hour)
	e.tick()
	if n := audited(e.detail(item2.ID), "cleanup_failed", ""); n != 5 {
		t.Fatalf("a failed cleanup tried again: %d", n)
	}

	// The owner can retry: fresh attempts, due at once.
	e.must(http.StatusConflict, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cleanup/retry", nil, nil)
	e.must(http.StatusNotFound, http.MethodPost, "/api/v1/work-items/missing/cleanup/retry", nil, nil)
	e.gh.set(func(f *fakeGitHub) { f.branchErr = nil })
	var retried api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item2.ID+"/cleanup/retry", nil, &retried)
	if !retried.CleanupPending || retried.CleanupFailed {
		t.Fatalf("after the retry request: %+v", retried)
	}
	e.ticks(2)
	if d = e.detail(item2.ID); d.CleanupPending || d.CleanupFailed || !slices.Contains(e.gh.deleted, job2.Branch) {
		t.Fatalf("after the owner retry: %+v, deleted %v", d.WorkItem, e.gh.deleted)
	}
}

func TestDeleteAfterAFailedCleanupNeedsForce(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "Leftover")
	path := "/api/v1/work-items/" + item.ID
	e.gh.set(func(f *fakeGitHub) { f.branchErr = errBoom })
	e.must(http.StatusOK, http.MethodPost, path+"/cancel", nil, nil)
	for range 5 {
		e.tick()
		e.clock.Add(5 * time.Hour)
	}
	if d := e.detail(item.ID); !d.CleanupFailed {
		t.Fatalf("detail = %+v", d.WorkItem)
	}

	// The refusal names what is left.
	// The helper does not decode error bodies, so the request is made by hand.
	var problem map[string]string
	req, err := http.NewRequest(http.MethodDelete, e.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := e.owner.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete = %d, want 409", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(problem["error"], "pull request #1") || !strings.Contains(problem["error"], "branch "+job.Branch) {
		t.Fatalf("error = %q", problem["error"])
	}
	if e.deletedAt(item.ID) {
		t.Fatal("deleted without force")
	}
	// Cancel and delete answers the same.
	e.must(http.StatusConflict, http.MethodDelete, path+"?cancel=1", nil, nil)

	e.must(http.StatusNoContent, http.MethodDelete, path+"?force=1", nil, nil)
	e.must(http.StatusNotFound, http.MethodGet, path, nil, nil)
	if !e.deletedAt(item.ID) {
		t.Fatal("not deleted with force")
	}
}

func TestCleanupLeavesAForkPullRequestOpen(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toWaitingCI(dev, "Fork")
	e.gh.set(func(f *fakeGitHub) { f.prs[1].HeadRepo = "stranger/app" })
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.tick()
	d := e.detail(item.ID)
	if e.gh.pr(1).State != "open" || len(e.gh.deleted) != 0 || audited(d, "cleanup_failed", "stranger/app") != 1 {
		t.Fatalf("pr = %+v, deleted = %v, audit = %+v", e.gh.pr(1), e.gh.deleted, d.Audit)
	}
}

// TestCleanupTouchesOnlyABranchOfItsOwn proves the rule of the cleanup: only a branch that a
// push of Argus created, under the exact stored name, that is no default and no protected
// name, is deleted. Everything else is refused and nothing is touched at GitHub.
func TestCleanupTouchesOnlyABranchOfItsOwn(t *testing.T) {
	const id = "$ID"
	for _, tc := range []struct {
		name, branch string
		created      bool
		defaultName  string // when set, the default branch of the repository
		deleted      bool
		refused      string // part of the reason in the timeline, empty when nothing is refused
	}{
		{"default branch", "main", true, "", false, "default branch or a protected name"},
		{"default branch of another name", "feat/the-default", true, "feat/the-default", false, "default branch or a protected name"},
		{"master", "master", true, "", false, "protected name"},
		{"develop", "develop", true, "", false, "protected name"},
		{"release branch", "release/1.0", true, "", false, "protected name"},
		{"not of the shape of a created branch", "cleanup-me", true, "", false, "not a branch name the work item gets"},
		{"upper case slug", "feat/Cleanup-Me", true, "", false, "not a branch name the work item gets"},
		{"legacy name of another item", "argus/other-item", true, "", false, "not a branch name the work item gets"},
		{"a branch no push created", "feat/cleanup-me", false, "", false, ""},
		{"a default branch no push created", "main", false, "", false, ""},
		{"a branch of its own", "feat/cleanup-me", true, "", true, ""},
		{"a legacy branch of its own", "argus/" + id, true, "", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			item := e.newItem("Foreign branch")
			branch := strings.ReplaceAll(tc.branch, id, item.ID)
			e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
			if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET branch = $2, branch_created = $3 WHERE id = $1`,
				item.ID, branch, tc.created); err != nil {
				t.Fatal(err)
			}
			if tc.defaultName != "" {
				if _, err := e.pool.Exec(context.Background(), `UPDATE repository SET default_branch = $1`, tc.defaultName); err != nil {
					t.Fatal(err)
				}
			}
			e.gh.pushed(branch, sha1)
			e.ticks(2)
			e.clock.Add(time.Minute)
			e.ticks(2)
			d := e.detail(item.ID)
			if got := slices.Contains(e.gh.deleted, branch); got != tc.deleted {
				t.Fatalf("deleted = %v, want the branch deleted: %v, audit = %+v", e.gh.deleted, tc.deleted, d.Audit)
			}
			if tc.refused != "" {
				if audited(d, "cleanup_failed", tc.refused) < 2 || len(e.gh.deleted) != 0 {
					t.Fatalf("deleted = %v, audit = %+v", e.gh.deleted, d.Audit)
				}
				return
			}
			if audited(d, "cleanup_failed", "") != 0 || d.CleanupFailed {
				t.Fatalf("the cleanup failed: %+v", d.Audit)
			}
			if !tc.deleted && len(e.gh.deleted) != 0 {
				t.Fatalf("deleted = %v", e.gh.deleted)
			}
		})
	}
}

// A cancelled item frees its name only once its cleanup is over. Until then no new item gets it.
func TestNameStaysReservedWhileTheCleanupIsPending(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	first, job := e.toWaitingCI(dev, "Reserved name")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+first.ID+"/cancel", nil, nil)
	// The branch is gone at GitHub already (someone deleted it), the cleanup is still open.
	e.gh.set(func(f *fakeGitHub) { delete(f.heads, job.Branch) })
	used, err := e.store.BranchInUse(context.Background(), first.RepositoryID, job.Branch)
	if err != nil || !used {
		t.Fatalf("a name with a pending cleanup is in use: %v, %v", used, err)
	}
	second := e.slice("Reserved name", "feat", "internal/other")
	if got := e.job(dev).Branch; got != job.Branch+"-2" || got == "" {
		t.Fatalf("branch of the second item = %q, want the numbered name", got)
	}
	e.ticks(3)
	if used, err := e.store.BranchInUse(context.Background(), first.RepositoryID, job.Branch); err != nil || used {
		t.Fatalf("a name after its cleanup is free: %v, %v", used, err)
	}
	_ = second
}

// The cleanup and its second look leave a branch alone when another open item holds the name.
func TestCleanupLeavesABranchThatAnotherOpenItemHolds(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "Contested name")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	// Another open item holds the name, as it could after a cleanup that came too late.
	other := e.slice("Other thing", "feat", "internal/other")
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET branch = $2 WHERE id = $1`, other.ID, job.Branch); err != nil {
		t.Fatal(err)
	}
	e.ticks(2)
	d := e.detail(item.ID)
	if len(e.gh.deleted) != 0 || e.gh.pr(1).State != "open" || audited(d, "cleanup_failed", "another open work item") != 1 {
		t.Fatalf("deleted = %v, pr = %+v, audit = %+v", e.gh.deleted, e.gh.pr(1), d.Audit)
	}
	// The second look refuses as well. Make it reach that pass: the first pass ended, the name changed hands.
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET cleanup_state = 'verify', cleanup_next_at = NULL WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	e.tick()
	d = e.detail(item.ID)
	if len(e.gh.deleted) != 0 || audited(d, "cleanup_verify_failed", "another open work item") != 1 {
		t.Fatalf("deleted = %v, audit = %+v", e.gh.deleted, d.Audit)
	}
}

func TestCleanupDoesNotDeleteABranchThatReturnsWithoutARecord(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, job := e.toWaitingCI(dev, "Late push")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.tick()
	// The record goes away: the second look must not delete a branch it cannot attribute.
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET branch_created = false WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	e.gh.pushed(job.Branch, sha2)
	e.tick()
	if !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) {
		t.Fatalf("deleted = %v, want the one delete of the first pass", e.gh.deleted)
	}
}

func TestCancelClosesOpenCards(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Ask then cancel")
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{Question: "Tabs?"}})
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 1 {
		t.Fatalf("cards = %+v", cards)
	}
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 0 {
		t.Fatalf("open cards after the cancel = %+v", cards)
	}
	if d := e.detail(item.ID); len(d.Cards) != 1 || d.Cards[0].WithdrawnAt == nil {
		t.Fatalf("cards of the item = %+v", d.Cards)
	}
}

func TestDeleteNeedsAFinalItem(t *testing.T) {
	e := newEnv(t)
	item := e.newItem("Still open")
	path := "/api/v1/work-items/" + item.ID
	e.must(http.StatusConflict, http.MethodDelete, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodDelete, "/api/v1/work-items/missing", nil, nil)
	if got := e.detail(item.ID); got.Phase != "ready" {
		t.Fatalf("item = %+v", got.WorkItem)
	}

	// Cancelled, the cleanup is still pending: a plain delete waits for it.
	e.must(http.StatusOK, http.MethodPost, path+"/cancel", nil, nil)
	e.must(http.StatusConflict, http.MethodDelete, path, nil, nil)
	e.tick()
	e.must(http.StatusNoContent, http.MethodDelete, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodGet, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodDelete, path, nil, nil)
	if !e.deletedAt(item.ID) {
		t.Fatal("the row is gone, it must stay for the usage statistics")
	}
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items?state=all", nil, &items)
	if len(items) != 0 {
		t.Fatalf("work items = %+v", items)
	}
}

func TestDeleteKeepsTheUsage(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toWaitingCI(dev, "Spent tokens")
	before := e.usageOfRepo()
	if before.InputTokens != 100 {
		t.Fatalf("usage = %+v", before)
	}

	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.ticks(2)
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/work-items/"+item.ID, nil, nil)
	if after := e.usageOfRepo(); after != before {
		t.Fatalf("usage after the delete = %+v, before = %+v", after, before)
	}
	// The list of work items says the item is deleted, so the web app shows no link.
	var report api.UsageReport
	e.must(http.StatusOK, http.MethodGet, "/api/v1/usage?days=7", nil, &report)
	if len(report.ByWorkItem) != 1 || report.ByWorkItem[0].Key != item.ID || !report.ByWorkItem[0].Deleted {
		t.Fatalf("usage by work item = %+v", report.ByWorkItem)
	}
}

func TestDeleteWithCancelCascadesToAnOpenDependant(t *testing.T) {
	e := newEnv(t)
	first := e.newItem("First")
	second := e.newItem("Second")
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id) VALUES ($3, $1, $2)`,
		second.ID, first.ID, e.store.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	// The dependant is open, but the cancel of the first item takes it down, so it no longer blocks.
	e.must(http.StatusAccepted, http.MethodDelete, "/api/v1/work-items/"+first.ID+"?cancel=1", nil, nil)
	if d := e.detail(second.ID); d.Phase != "cancelled" {
		t.Fatalf("dependant = %+v", d.WorkItem)
	}
	e.tick()
	e.must(http.StatusNotFound, http.MethodGet, "/api/v1/work-items/"+first.ID, nil, nil)
	// The dependant stays, cancelled and visible. It is not part of the delete.
	if e.deletedAt(second.ID) {
		t.Fatal("the dependant was deleted too")
	}
}

func TestCancelAndDeleteWaitsForTheCleanup(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Cancel and delete")
	job := e.job(dev)
	path := "/api/v1/work-items/" + item.ID

	var got api.WorkItem
	e.must(http.StatusAccepted, http.MethodDelete, path+"?cancel=1", nil, &got)
	if got.Phase != "cancelled" || !got.DeleteRequested || !got.CleanupPending {
		t.Fatalf("after the request = %+v", got)
	}
	// The run is still open, so nothing is deleted yet.
	e.tick()
	if e.deletedAt(item.ID) || len(e.gh.deleted) != 0 {
		t.Fatal("deleted while the run is open")
	}
	// The push of the runner won the race against the cancel and created the branch.
	e.gh.pushed(job.Branch, sha1)
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, BranchCreated: true, Usage: api.Usage{InputTokens: 7}})
	e.tick()
	// The branch is gone. One more look follows before the delete.
	if e.deletedAt(item.ID) || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) {
		t.Fatalf("deleted row = %v, deleted branches = %v", e.deletedAt(item.ID), e.gh.deleted)
	}
	e.tick()
	e.must(http.StatusNotFound, http.MethodGet, path, nil, nil)
	if !e.deletedAt(item.ID) || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) {
		t.Fatalf("deleted row = %v, deleted branches = %v", e.deletedAt(item.ID), e.gh.deleted)
	}
	if u := e.usageOfRepo(); u.InputTokens != 7 {
		t.Fatalf("usage = %+v", u)
	}

	// Without a run, the delete is immediate.
	other := e.newItem("Idle")
	e.must(http.StatusAccepted, http.MethodDelete, "/api/v1/work-items/"+other.ID+"?cancel=1", nil, nil)
	e.tick()
	e.must(http.StatusNotFound, http.MethodGet, "/api/v1/work-items/"+other.ID, nil, nil)
}

func TestDeleteAParentDeletesItsSlices(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a")))
	e.approve(item.ID, api.PlanApproval{Round: 1})
	parent := e.state(item.ID, "waiting_children", "plan")
	a, b := parent.Children[0], parent.Children[1]
	ja := e.job(dev)

	// A slice of an open parent cannot be deleted alone.
	e.must(http.StatusConflict, http.MethodDelete, "/api/v1/work-items/"+a.ID+"?cancel=1", nil, nil)
	if got := e.detail(a.ID); got.Phase == "cancelled" {
		t.Fatalf("the refused delete cancelled the slice: %+v", got.WorkItem)
	}

	e.must(http.StatusAccepted, http.MethodDelete, "/api/v1/work-items/"+item.ID+"?cancel=1", nil, nil)
	e.state(a.ID, "cancelled", "implement")
	e.state(b.ID, "cancelled", "implement")
	e.tick()
	if !e.detail(item.ID).DeleteRequested {
		t.Fatal("the parent was deleted while a run of a slice is open")
	}
	e.gh.pushed(ja.Branch, sha1)
	e.finish(dev, ja, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, BranchCreated: true})
	e.ticks(2)
	for _, id := range []string{item.ID, a.ID, b.ID} {
		e.must(http.StatusNotFound, http.MethodGet, "/api/v1/work-items/"+id, nil, nil)
		if !e.deletedAt(id) {
			t.Fatalf("%s is not deleted", id)
		}
	}
	if !slices.Contains(e.gh.deleted, ja.Branch) {
		t.Fatalf("deleted branches = %v", e.gh.deleted)
	}
}

func TestDeleteIsRefusedWhileOpenItemsWait(t *testing.T) {
	e := newEnv(t)
	first := e.newItem("First")
	second := e.newItem("Second")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+first.ID+"/cancel", nil, nil)
	e.tick()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id) VALUES ($3, $1, $2)`,
		second.ID, first.ID, e.store.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusConflict, http.MethodDelete, "/api/v1/work-items/"+first.ID, nil, nil)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+second.ID+"/cancel", nil, nil)
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/work-items/"+first.ID, nil, nil)
}
