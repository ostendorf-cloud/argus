package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// A tsvector holds at most 1 MB. A huge body must not fail the insert or the update of a work
// item, and the title stays searchable.
func TestWorkItemWithAHugeBodyStaysSearchable(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, err := s.CreateRepository(ctx, "acme/api")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; b.Len() < 1<<20; i++ {
		fmt.Fprintf(&b, "word%dx ", i)
	}
	item, err := s.CreatePlannedWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "zebra crossing", Phase: core.PhaseDone,
		Next: core.StepImplement}, b.String(), nil, Naming{})
	if err != nil {
		t.Fatalf("insert with a body of %d bytes: %v", b.Len(), err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET body = $2, pr_number = 3 WHERE id = $1`, item.ID, b.String()+"more"); err != nil {
		t.Fatalf("update with a huge body: %v", err)
	}
	got, err := s.SimilarWork(ctx, "none", "zebra:*", 0, EarlierWorkLimit)
	if err != nil || len(got) != 1 || got[0].ID != item.ID {
		t.Fatalf("search for the title = %+v, %v", got, err)
	}
}

func TestSimilarWorkCountsMergedWorkOfTheWorkspaceOnly(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	repo, err := s.CreateRepository(ctx, "acme/api")
	if err != nil {
		t.Fatal(err)
	}
	gone, err := s.CreateRepository(ctx, "acme/gone")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	add := func(repositoryID, title string, phase core.Phase, pr int, age time.Duration, parent string) core.WorkItem {
		t.Helper()
		w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repositoryID, Title: title, Phase: phase, Next: core.StepImplement,
			CreatedAt: base.Add(-age), ParentID: parent})
		if err != nil {
			t.Fatal(err)
		}
		if pr > 0 {
			if err := s.SetPRNumber(ctx, w.ID, pr); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	old := add(repo, "passkey login old", core.PhaseDone, 1, 3*time.Hour, "")
	newer := add(repo, "passkey login newer", core.PhaseDone, 2, time.Hour, "")
	add(repo, "passkey without a pull request", core.PhaseDone, 0, time.Hour, "")
	add(repo, "passkey still open", core.PhaseRunning, 3, time.Hour, "")
	add(repo, "passkey cancelled", core.PhaseCancelled, 4, time.Hour, "")
	add(gone, "passkey of a removed repository", core.PhaseDone, 5, time.Hour, "")
	if err := s.RemoveRepository(ctx, gone); err != nil {
		t.Fatal(err)
	}

	// The item, its parent and its children never show up, though they match.
	parent := add(repo, "passkey parent", core.PhaseDone, 6, time.Hour, "")
	self := add(repo, "passkey self", core.PhaseDone, 7, time.Hour, parent.ID)
	add(repo, "passkey child", core.PhaseDone, 8, time.Hour, self.ID)

	// Another workspace has a match of its own.
	if err := d.CreateWorkspace(ctx, "other", "other", nil); err != nil {
		t.Fatal(err)
	}
	other := d.Workspace("other")
	otherRepo, err := other.CreateRepository(ctx, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := other.CreateWorkItem(ctx, core.WorkItem{RepositoryID: otherRepo, Title: "passkey of another workspace",
		Phase: core.PhaseDone, Next: core.StepImplement})
	if err != nil {
		t.Fatal(err)
	}
	if err := other.SetPRNumber(ctx, foreign.ID, 9); err != nil {
		t.Fatal(err)
	}

	got, err := s.SimilarWork(ctx, self.ID, "passkey:*", 0, EarlierWorkLimit)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, e := range got {
		titles = append(titles, e.Title)
		if e.RepositoryName != "acme/api" || e.PRNumber == 0 {
			t.Errorf("row %+v has no repository or pull request", e)
		}
	}
	// The ranks are equal, so the newer item comes first.
	want := []string{newer.Title, old.Title}
	if !slices.Equal(titles, want) {
		t.Fatalf("titles = %q, want %q", titles, want)
	}

	// The other workspace sees its own item and none of ours.
	got, err = other.SimilarWork(ctx, self.ID, "passkey:*", 0, EarlierWorkLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != foreign.ID {
		t.Fatalf("other workspace got %+v", got)
	}

	// The limit holds, an empty query finds nothing.
	if got, _ = s.SimilarWork(ctx, self.ID, "passkey:*", 0, 1); len(got) != 1 {
		t.Fatalf("limit 1 gave %d rows", len(got))
	}
	if got, err = s.SimilarWork(ctx, self.ID, "", 0, EarlierWorkLimit); err != nil || len(got) != 0 {
		t.Fatalf("empty query gave %+v, %v", got, err)
	}
}
