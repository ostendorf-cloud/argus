package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/intake"
)

func TestARepeatedSkillRejectionKeepsOneRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, err := s.CreateRepository(ctx, "acme/api")
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.CreatePlannedWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "t", Phase: core.PhaseDone, Next: core.StepImplement}, "b", nil, Naming{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"passkey-login", "passkey-login", "other"} {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.rememberSkillRejectionTx(ctx, tx, repo, item.ID, name); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RejectedSkillNamesOf(ctx, repo, item.ID, 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("names = %v, %v", got, err)
	}
}

func TestAnIntakeSourceNeverTakesOtherAuthorsOutsideTheModeInbox(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	strangers, _ := json.Marshal(intake.GitHubSettings{Label: "argus", OtherAuthors: true})
	own, _ := json.Marshal(intake.GitHubSettings{Label: "argus"})
	if _, err := s.CreateIntakeSource(ctx, IntakeSource{Kind: intake.KindGitHubIssues, Name: "a", Mode: intake.ModeAuto,
		State: intake.SourceActive, Settings: strangers}, nil, ""); !errors.Is(err, ErrIntakeAutoOtherAuthors) {
		t.Fatalf("create in auto = %v", err)
	}
	src, err := s.CreateIntakeSource(ctx, IntakeSource{Kind: intake.KindGitHubIssues, Name: "b", Mode: intake.ModeInbox,
		State: intake.SourceActive, Settings: strangers}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	auto := intake.ModeAuto
	if _, err := s.UpdateIntakeSource(ctx, src.ID, IntakeSourcePatch{Mode: &auto}); !errors.Is(err, ErrIntakeAutoOtherAuthors) {
		t.Fatalf("mode auto with other authors = %v", err)
	}
	own1, err := s.CreateIntakeSource(ctx, IntakeSource{Kind: intake.KindGitHubIssues, Name: "c", Mode: intake.ModeAuto,
		State: intake.SourceActive, Settings: own}, nil, "")
	if err != nil {
		t.Fatalf("auto with own issues: %v", err)
	}
	if _, err := s.UpdateIntakeSource(ctx, own1.ID, IntakeSourcePatch{Settings: strangers}); !errors.Is(err, ErrIntakeAutoOtherAuthors) {
		t.Fatalf("other authors in auto = %v", err)
	}
	if _, err := s.UpdateIntakeSource(ctx, src.ID, IntakeSourcePatch{Settings: own, Mode: &auto}); err != nil {
		t.Fatalf("own issues in auto: %v", err)
	}
}
