package knowledge

import (
	"strconv"
	"strings"
	"testing"
)

func TestReadTarballPipelines(t *testing.T) {
	entries := []entry{
		dir(wrap),
		dir(wrap + "pipeline/"),
		file(wrap+"pipeline/docs.yaml", docsPipeline),
		file(wrap+"pipeline/notes.txt", "x"),
	}
	tree, ps, err := read(t, entries...)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tree.Files["pipeline/docs.yaml"]; !ok {
		t.Fatalf("files = %v", keys(tree.Files))
	}
	if _, ok := tree.Files["pipeline/notes.txt"]; ok || !hasMessage(ps, "a pipeline is pipeline/<name>.yaml") {
		t.Fatalf("notes.txt kept or no warning: %v", ps)
	}
	for _, p := range ps {
		if !p.Warning {
			t.Fatalf("unexpected error problem %v", p)
		}
	}
}

func TestReadTarballPipelineCaps(t *testing.T) {
	_, ps, err := read(t, dir(wrap), dir(wrap+"pipeline/"),
		file(wrap+"pipeline/big.yaml", strings.Repeat("a", MaxPipelineFile+1)))
	if err != nil || !hasMessage(ps, "larger than 64 KiB") {
		t.Fatalf("err = %v, problems = %v", err, ps)
	}
	entries := []entry{dir(wrap), dir(wrap + "pipeline/")}
	for i := range MaxPipelines + 1 {
		entries = append(entries, file(wrap+"pipeline/p"+strconv.Itoa(i)+".yaml", "version: 1\n"))
	}
	_, ps, err = read(t, entries...)
	if err != nil || !hasMessage(ps, "more than 20 pipelines") {
		t.Fatalf("err = %v, problems = %v", err, ps)
	}
}
