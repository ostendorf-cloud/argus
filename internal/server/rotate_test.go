package server

import (
	"reflect"
	"strconv"
	"sync"
	"testing"
)

func TestConcurrentPollsShareTheConceptCursorWithoutARace(t *testing.T) {
	m := &wsMemory{}
	ids := []string{"a", "b", "c", "d", "e", "f", "g"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if pick := m.nextConceptReads(ids, 3); len(pick) != 3 {
					t.Errorf("picked %d", len(pick))
					return
				}
			}
		}()
	}
	wg.Wait()
	// 800 passes of 3 over 7 ids: the cursor ends where the total says, whatever the order.
	if want := 2400 % len(ids); m.conceptCursor != want {
		t.Errorf("cursor = %d, want %d", m.conceptCursor, want)
	}
}

func TestTheConceptReadsRotateSoNoRepositoryStarvesTheOthers(t *testing.T) {
	var ids []string
	for i := 0; i < 12; i++ {
		ids = append(ids, "r"+strconv.Itoa(i))
	}
	seen := map[string]int{}
	cursor := 0
	// The first repository always sorts first, as one whose read always times out would.
	for pass := 0; pass < 3; pass++ {
		var pick []string
		pick, cursor = rotatePick(ids, cursor, maxConceptReads)
		if len(pick) != maxConceptReads {
			t.Fatalf("pass %d picked %d", pass, len(pick))
		}
		for _, id := range pick {
			seen[id]++
		}
	}
	for _, id := range ids {
		if seen[id] == 0 {
			t.Errorf("%s was never read in three passes: %v", id, seen)
		}
	}

	if got, next := rotatePick([]string{"a", "b", "c"}, 2, 5); !reflect.DeepEqual(got, []string{"c", "a", "b"}) || next != 2 {
		t.Errorf("wrap = %v, %d", got, next)
	}
	if got, next := rotatePick([]string{"a", "b"}, 7, 1); !reflect.DeepEqual(got, []string{"b"}) || next != 0 {
		t.Errorf("cursor past the end = %v, %d", got, next)
	}
	if got, next := rotatePick[string](nil, 3, 5); got != nil || next != 0 {
		t.Errorf("empty = %v, %d", got, next)
	}
}
