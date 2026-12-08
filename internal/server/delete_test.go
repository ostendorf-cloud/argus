package server

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"testing"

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
	if d.CleanupPending || audited(d, "cleanup", "pull request #1 closed") != 1 || audited(d, "cleanup", "branch "+job.Branch+" deleted") != 1 {
		t.Fatalf("after the cleanup: pending %v, audit %+v", d.CleanupPending, d.Audit)
	}
	if pr := e.gh.pr(1); pr.State != "closed" {
		t.Fatalf("pull request = %+v", pr)
	}
	if !reflect.DeepEqual(e.gh.comments[1], []string{"Cancelled in Argus."}) || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) {
		t.Fatalf("comments = %v, deleted = %v", e.gh.comments, e.gh.deleted)
	}
	// The cleanup runs once.
	e.tick()
	if len(e.gh.deleted) != 1 {
		t.Fatalf("deleted = %v", e.gh.deleted)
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
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeCancelled})
	e.tick()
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
	// The pull request is closed already, the next try deletes the branch.
	e.gh.set(func(f *fakeGitHub) { f.branchErr = nil })
	e.tick()
	d = e.detail(item.ID)
	if d.CleanupPending || !reflect.DeepEqual(e.gh.deleted, []string{job.Branch}) || audited(d, "cleanup_failed", "") != 1 {
		t.Fatalf("after the retry: %+v", d.Audit)
	}

	// A failure that does not end stops after five tries and says so.
	item2 := e.newItem("GitHub keeps failing")
	job2 := e.job(dev)
	e.gh.set(func(f *fakeGitHub) { f.branchErr = errBoom })
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item2.ID+"/cancel", nil, nil)
	e.finish(dev, job2, api.FinishRequest{Outcome: api.OutcomeCancelled})
	e.ticks(8)
	d = e.detail(item2.ID)
	if d.CleanupPending || audited(d, "cleanup_failed", "") != 5 || audited(d, "cleanup_gave_up", "") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestCleanupTouchesOnlyTheBranchOfTheItem(t *testing.T) {
	e := newEnv(t)
	item := e.newItem("Foreign branch")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	// The stored branch is the default branch, which must never be deleted.
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET branch = 'main' WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	e.ticks(2)
	d := e.detail(item.ID)
	if len(e.gh.deleted) != 0 || audited(d, "cleanup_failed", "is not the branch of the work item") != 2 {
		t.Fatalf("deleted = %v, audit = %+v", e.gh.deleted, d.Audit)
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
	e.tick()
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
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO work_item_dependency (work_item_id, depends_on_id) VALUES ($1, $2)`,
		second.ID, first.ID); err != nil {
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
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeCancelled, Usage: api.Usage{InputTokens: 7}})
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
	e.finish(dev, ja, api.FinishRequest{Outcome: api.OutcomeCancelled})
	e.tick()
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
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO work_item_dependency (work_item_id, depends_on_id) VALUES ($1, $2)`,
		second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusConflict, http.MethodDelete, "/api/v1/work-items/"+first.ID, nil, nil)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+second.ID+"/cancel", nil, nil)
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/work-items/"+first.ID, nil, nil)
}
