package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

// TestEveryMessageKeyOfTheServerHasATextInTheWebApp reads the Go sources for the keys the
// server sends and the English locale of the web app for the keys it renders. A key without
// a text would show the English fallback in every language, so the test names it.
func TestEveryMessageKeyOfTheServerHasATextInTheWebApp(t *testing.T) {
	locale, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "i18n", "locales", "en-US.ts"))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, m := range regexp.MustCompile(`'srv\.([^']+)':`).FindAllStringSubmatch(string(locale), -1) {
		have[m[1]] = true
	}
	if len(have) < 100 {
		t.Fatalf("found %d server texts in the locale, the pattern is wrong", len(have))
	}

	// A key with a part that is computed ends in a dot. The test lists what the code can add.
	dynamic := map[string][]string{
		"step.": {string(core.StepPlan), string(core.StepImplement), string(core.StepRework), string(core.StepReview), string(core.StepPrecheck), string(core.StepMerge),
			string(core.StepSessionRead), string(core.StepSessionWrite), string(core.StepResign)},
		"action.name.": {string(scheduler.ActionMerge), string(scheduler.ActionMarkReady), string(scheduler.ActionRunPrechecks), string(scheduler.ActionRerunCI)},
		"why.":         {string(scheduler.EventStepFailed), string(scheduler.EventLeaseExpired)},
		"err.already.": {string(core.PhaseDone), string(core.PhaseCancelled)},
		"sig.advice.": {"unknown_key", "no_user", "unverified_email", "bad_email", "expired_key", "not_signing_key",
			"unsigned", "unknown_signature_type", "invalid", "none", "other"},
	}

	literal := regexp.MustCompile(`(?:NewMsg|\bmsg)\("([A-Za-z_.]+)"`)
	found := map[string]bool{}
	for _, dir := range []string{".", filepath.Join("..", "scheduler"), filepath.Join("..", "store")} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range literal.FindAllStringSubmatch(string(src), -1) {
				found[m[1]] = true
			}
		}
	}
	if len(found) < 80 {
		t.Fatalf("found %d keys in the sources, the pattern is wrong", len(found))
	}
	for key := range found {
		if !strings.HasSuffix(key, ".") {
			if !have[key] {
				t.Errorf("the server sends the key %q and the web app has no text for it", key)
			}
			continue
		}
		parts, ok := dynamic[key]
		if !ok {
			t.Errorf("the key prefix %q is computed and the test does not list what follows it", key)
		}
		for _, p := range parts {
			if !have[key+p] {
				t.Errorf("the web app has no text for the key %q", key+p)
			}
		}
	}

	// The name of every row of the timeline.
	events := []scheduler.EventKind{scheduler.EventTriaged, scheduler.EventStepStarted, scheduler.EventStepSucceeded,
		scheduler.EventStepFailed, scheduler.EventLeaseExpired, scheduler.EventOverBudget, scheduler.EventAsked,
		scheduler.EventOwnerAnswered, scheduler.EventCI, scheduler.EventPrecheck, scheduler.EventSignatureFailed,
		scheduler.EventSubjectFailed, scheduler.EventConceptStale, scheduler.EventPipelineStale, scheduler.EventFileUnreadable, scheduler.EventReview, scheduler.EventActionFailed, scheduler.EventMarkedReady,
		scheduler.EventHeadMoved, scheduler.EventMerged, scheduler.EventMergeBlocked, scheduler.EventMergeNumberTaken, scheduler.EventCancelled,
		scheduler.EventPlanned, scheduler.EventPlanApproved, scheduler.EventPlanRejected, scheduler.EventChildrenDone,
		scheduler.EventResignFailed}
	names := []string{"action.rerun_ci", "action.run_prechecks", "action.mark_ready", "action.merge", "pull_request_closed",
		"concept_rejected", "concept_updated", "sliced", "deleted", "cleanup", "cleanup_failed", "cleanup_gave_up",
		"cleanup_branch_returned", "cleanup_verify_failed", "delete_stopped", "branch_exists", "resign_requested"}
	for _, e := range events {
		names = append(names, string(e))
	}
	for _, n := range names {
		if !have["event."+n] {
			t.Errorf("the web app has no name for the timeline row %q", n)
		}
	}
}
