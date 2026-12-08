package core

import "testing"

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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.d.Free(); got != c.want {
				t.Fatalf("got %d, want %d", got, c.want)
			}
		})
	}
}

func TestNeedsSession(t *testing.T) {
	for step, want := range map[StepType]bool{
		StepPlan: true, StepImplement: true, StepRework: true, StepReview: true, StepPrecheck: false, StepMerge: false,
	} {
		if got := step.NeedsSession(); got != want {
			t.Fatalf("%s: got %v, want %v", step, got, want)
		}
	}
}

func TestPushes(t *testing.T) {
	for step, want := range map[StepType]bool{
		StepImplement: true, StepRework: true, StepPlan: false, StepReview: false, StepPrecheck: false, StepMerge: false,
	} {
		if got := step.Pushes(); got != want {
			t.Fatalf("%s: got %v, want %v", step, got, want)
		}
	}
}
