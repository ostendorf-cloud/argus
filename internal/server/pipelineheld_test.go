package server

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// An item whose pipeline file cannot be read is held back for the poll. The items behind it still
// get their job, and the held item stays first in the queue.
func TestAHeldPipelineItemDoesNotBlockTheItemsBehindIt(t *testing.T) {
	e := editEnv(t)
	dev := e.enrol("mac")
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("docs"), &created)
	second := e.newItem("Name the sum")
	e.gh.set(func(f *fakeGitHub) { f.headErr = errors.New("GitHub is down") })

	job := e.job(dev)
	if job.WorkItemID != second.ID {
		t.Fatalf("the job is for %s, want the item behind the held one (%s)", job.WorkItemID, second.ID)
	}
	if d := e.detail(created.WorkItemID); d.Phase != "ready" || len(d.Runs) != 0 {
		t.Fatalf("the held item = %s, runs %+v", d.Phase, d.Runs)
	}
}

// After the bound without a read the owner gets a card that says the file could not be read. The
// answer to try again makes the item ready, and a read that works lets it start.
func TestAPipelineFileThatStaysUnreadableCallsTheOwner(t *testing.T) {
	e := editEnv(t)
	dev := e.enrol("mac")
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("docs"), &created)
	e.gh.set(func(f *fakeGitHub) { f.headErr = errors.New("GitHub is down") })

	// Inside the bound the item waits without a card.
	e.noJob(dev)
	if d := e.detail(created.WorkItemID); d.Phase != "ready" {
		t.Fatalf("inside the bound the item is %s", d.Phase)
	}
	e.clock.Add(pipelineUnreadableAfter + time.Minute)
	e.noJob(dev)
	d := e.detail(created.WorkItemID)
	if d.Phase != "waiting_owner" || d.CardReason != "unavailable" {
		t.Fatalf("after the bound: %s, reason %q", d.Phase, d.CardReason)
	}
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	var card *api.Card
	for i := range cards {
		if cards[i].WorkItemID == created.WorkItemID {
			card = &cards[i]
		}
	}
	if card == nil || card.Msg == nil || card.Msg.Key != "card.fileUnreadable" || len(card.Options) != 2 ||
		card.Options[0].Key != core.OptionContinue || card.Options[1].Key != core.OptionCancel {
		t.Fatalf("card = %+v", card)
	}
	// GitHub is back and the owner tries again: the item starts.
	e.gh.set(func(f *fakeGitHub) { f.headErr = nil })
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+card.ID+"/answer", api.Answer{Answer: card.Options[0].Label}, nil)
	if job := e.job(dev); job.WorkItemID != created.WorkItemID {
		t.Fatalf("the job is for %s, want %s", job.WorkItemID, created.WorkItemID)
	}
}

// A job that is released again and again counts as a failed attempt at the third release.
func TestTheThirdReleaseInARowCountsAsAFailedAttempt(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	ctx := context.Background()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := e.srv.bind(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		job := e.job(d)
		ws.releaseHandout(&job)
		got := e.detail(item.ID)
		want := 0
		if i == 3 {
			want = 1
		}
		if got.Attempts != want {
			t.Fatalf("after release %d: attempts %d, want %d (phase %s)", i, got.Attempts, want, got.Phase)
		}
	}
}

// The card of a stale pipeline file carries its own reason in the item, the card and the list of
// decisions, and a stale concept keeps its reason.
func TestTheReasonOfAStalePipelineCardFollowsTheAttachedFile(t *testing.T) {
	if got := publicCardReason(string(core.CardConceptStale), true); got != pipelineStaleReason {
		t.Fatalf("pipeline file: %q", got)
	}
	if got := publicCardReason(string(core.CardConceptStale), false); got != string(core.CardConceptStale) {
		t.Fatalf("concept: %q", got)
	}
	if got := publicCardReason(string(core.CardUnavailable), true); got != string(core.CardUnavailable) {
		t.Fatalf("other reason: %q", got)
	}
}
