package core

import (
	"strings"
	"testing"
)

func TestDefaultSlots(t *testing.T) {
	for cores, want := range map[int]int{0: 1, 1: 1, 2: 1, 3: 1, 8: 4, 13: 6} {
		if got := DefaultSlots(cores); got != want {
			t.Fatalf("%d cores: got %d, want %d", cores, got, want)
		}
	}
}

func TestDeviceFree(t *testing.T) {
	cases := []struct {
		name string
		d    Device
		want int
	}{
		{"idle", Device{Slots: 4, Online: true}, 4},
		{"partly busy", Device{Slots: 4, Busy: 3, Online: true}, 1},
		{"full", Device{Slots: 2, Busy: 2, Online: true}, 0},
		{"over full", Device{Slots: 2, Busy: 3, Online: true}, 0},
		{"offline", Device{Slots: 4, Online: false}, 0},
		{"revoked", Device{Slots: 4, Online: true, Revoked: true}, 0},
		{"protocol does not fit", Device{Slots: 4, Online: true, Incompatible: true}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.d.Free(); got != c.want {
				t.Fatalf("got %d, want %d", got, c.want)
			}
		})
	}
}

func TestValidModel(t *testing.T) {
	for _, ok := range []string{"sonnet", "opus[1m]", "claude-opus-5-5", "a.b_c-d", strings.Repeat("a", 64)} {
		if err := ValidModel(ok); err != nil {
			t.Fatalf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " ", "a b", "a;b", "a/b", "a\nb", "ä", "$(x)", "-x", "--help", ".x", "_x", "[x", strings.Repeat("a", 65)} {
		if ValidModel(bad) == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestValidEffort(t *testing.T) {
	for _, e := range Efforts {
		if err := ValidEffort(e); err != nil {
			t.Fatalf("%q: %v", e, err)
		}
	}
	for _, bad := range []string{"", "default", "ultracode", "HIGH", "auto"} {
		if ValidEffort(bad) == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestDefaultStepSettingsAreValidAndCoverEverySessionStep(t *testing.T) {
	def := DefaultStepSettings()
	for _, step := range SessionSteps {
		if !step.NeedsSession() {
			t.Fatalf("%s is listed but runs no session", step)
		}
		set, ok := def[step]
		if !ok || set.Validate() != nil {
			t.Fatalf("%s: default %+v", step, set)
		}
	}
	if len(def) != len(SessionSteps) {
		t.Fatalf("defaults = %v", def)
	}
}

func TestTheLearningsStepIsCheapByDefault(t *testing.T) {
	set := DefaultStepSettings()[StepLearnings]
	if set.Model != DefaultModelFast || set.Effort != "low" {
		t.Fatalf("learnings default = %+v", set)
	}
}

func TestNeedsSession(t *testing.T) {
	for step, want := range map[StepType]bool{
		StepPlan: true, StepImplement: true, StepRework: true, StepReview: true, StepLearnings: true, StepPrecheck: false, StepMerge: false,
	} {
		if got := step.NeedsSession(); got != want {
			t.Fatalf("%s: got %v, want %v", step, got, want)
		}
	}
}

func TestPushes(t *testing.T) {
	for step, want := range map[StepType]bool{
		StepImplement: true, StepRework: true, StepPlan: false, StepReview: false, StepLearnings: false, StepPrecheck: false, StepMerge: false,
	} {
		if got := step.Pushes(); got != want {
			t.Fatalf("%s: got %v, want %v", step, got, want)
		}
	}
}
