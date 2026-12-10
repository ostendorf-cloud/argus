package server

import (
	"reflect"
	"strconv"
	"testing"
)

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
	if got, next := rotatePick(nil, 3, 5); got != nil || next != 0 {
		t.Errorf("empty = %v, %d", got, next)
	}
}
