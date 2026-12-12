//go:build unix

package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// spare is a development pipeline file of a name, for the editor scenarios.
func spare(name string) string {
	return "version: 1\nname: " + name + "\ndescription: Spare pipeline " + name + ".\nkind: development\nsteps:\n" +
		"  - id: implement\n    kind: implement\n  - id: checks\n    kind: precheck\n  - id: review\n    kind: review\n  - id: merge\n    kind: merge\n"
}

// editFor is the editor definition of a spare pipeline.
func editFor(name, description string) api.PipelineEdit {
	return api.PipelineEdit{Name: name, Kind: "development", Description: description, Steps: []api.PipelineStep{
		{ID: "implement", Kind: "implement"}, {ID: "checks", Kind: "precheck"}, {ID: "review", Kind: "review"}, {ID: "merge", Kind: "merge"}}}
}

// TestPipelineEditor saves a new pipeline through the editor and removes two. The work item
// carries the rendered file. A session that changes one byte of the copy fails the pre-check, a
// session that edits a file it must delete fails it too, and the exact work passes.
func TestPipelineEditor(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	s.useConfigRepository(configFiles(map[string]string{
		"pipeline/spare-a.yaml": spare("spare-a"), "pipeline/spare-b.yaml": spare("spare-b")}))
	s.start(dev)

	// A new pipeline. The first session changes one byte of the file the server attached.
	setBehaviour(t, s.fakeDir, behaviour{Tamper: true})
	var preview api.PipelinePreview
	s.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", editFor("added", "Added by the editor."), &preview)
	if len(preview.Problems) != 0 || preview.Text == "" {
		t.Fatalf("preview = %+v", preview)
	}
	var created api.PipelineChangeCreated
	s.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editFor("added", "Added by the editor."), &created)
	d := s.awaitDone(created.WorkItemID)
	if d.ReworkRounds != 1 || audited(d, "precheck", "pipeline/added.yaml") == 0 {
		t.Fatalf("rework rounds = %d, audit = %+v", d.ReworkRounds, d.Audit)
	}
	body, ok := show(t, s.gh.configBare, "main", "pipeline/added.yaml")
	if !ok || strings.TrimSpace(body) != strings.TrimSpace(preview.Text) {
		t.Fatalf("the file on main: %v\n%s\nthe preview\n%s", ok, body, preview.Text)
	}

	// Another new pipeline, copied exactly: the pre-check passes in the first round.
	setBehaviour(t, s.fakeDir, behaviour{})
	s.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editFor("second", "Second one."), &created)
	if d = s.awaitDone(created.WorkItemID); d.ReworkRounds != 0 {
		t.Fatalf("rework rounds = %d, audit = %+v", d.ReworkRounds, d.Audit)
	}

	// A pipeline of the active state is removed. The first session edits the file instead of
	// deleting it. The pre-check says so, and the second session deletes it.
	remove := func(name string) api.WorkItemDetail {
		t.Helper()
		var src api.PipelineSource
		s.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/"+name+"/source", nil, &src)
		if src.Base == "" {
			t.Fatalf("source of %s = %+v", name, src)
		}
		s.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/"+name+"/remove", api.PipelineRemove{Base: src.Base}, &created)
		return s.awaitDone(created.WorkItemID)
	}
	setBehaviour(t, s.fakeDir, behaviour{RemoveByEdit: true})
	d = remove("spare-a")
	if d.ReworkRounds != 1 || audited(d, "precheck", "pipeline/spare-a.yaml") == 0 {
		t.Fatalf("rework rounds = %d, audit = %+v", d.ReworkRounds, d.Audit)
	}
	if _, still := show(t, s.gh.configBare, "main", "pipeline/spare-a.yaml"); still {
		t.Fatal("the file of the removed pipeline is still on main")
	}
	// A session that deletes the file passes at once.
	setBehaviour(t, s.fakeDir, behaviour{})
	if d = remove("spare-b"); d.ReworkRounds != 0 {
		t.Fatalf("rework rounds = %d, audit = %+v", d.ReworkRounds, d.Audit)
	}
	if _, still := show(t, s.gh.configBare, "main", "pipeline/spare-b.yaml"); still {
		t.Fatal("the file of the removed pipeline is still on main")
	}
	s.noAgentErrors()
}

// TestStalePipelineFile saves two edits, lets somebody else change both files on the default
// branch before a job starts, and answers the card once with each choice. Replacing the newer
// file writes the edit. Cancelling keeps the newer file and ends the work item.
func TestStalePipelineFile(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	s.useConfigRepository(configFiles(map[string]string{
		"pipeline/spare-a.yaml": spare("spare-a"), "pipeline/spare-b.yaml": spare("spare-b")}))

	// No runner takes a job while the edits are saved and the files change.
	save := func(name string) (string, string) {
		t.Helper()
		var src api.PipelineSource
		s.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/"+name+"/source", nil, &src)
		edit := editFor(name, "Edited by the owner.")
		edit.Base = src.Base
		var preview api.PipelinePreview
		s.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", edit, &preview)
		var created api.PipelineChangeCreated
		s.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", edit, &created)
		return created.WorkItemID, preview.Text
	}
	idA, textA := save("spare-a")
	idB, _ := save("spare-b")
	s.gh.pushToConfigMain(map[string]string{
		"pipeline/spare-a.yaml": strings.Replace(spare("spare-a"), "Spare pipeline spare-a.", "Changed by somebody else.", 1),
		"pipeline/spare-b.yaml": strings.Replace(spare("spare-b"), "Spare pipeline spare-b.", "Changed by somebody else.", 1),
	}, "feat: change two pipelines")
	s.start(dev)

	// The first item continues and replaces the newer file.
	cardA := s.awaitCard(idA, "pipeline_stale")
	if keys := optionKeys(cardA); keys != core.OptionReplacePipeline+","+core.OptionCancel {
		t.Fatalf("options = %s", keys)
	}
	if got := s.api(http.MethodPost, "/api/v1/cards/"+cardA.ID+"/answer", api.Answer{Answer: core.DropConceptLabel}, nil); got != http.StatusBadRequest {
		t.Fatalf("a made up answer = %d, want 400", got)
	}
	s.answer(cardA.ID, core.ReplacePipelineLabel)
	s.awaitDone(idA)
	body, ok := show(t, s.gh.configBare, "main", "pipeline/spare-a.yaml")
	if !ok || strings.TrimSpace(body) != strings.TrimSpace(textA) {
		t.Fatalf("the file on main: %v\n%s\nthe edit\n%s", ok, body, textA)
	}

	// The second item is cancelled and the newer file stays.
	cardB := s.awaitCard(idB, "pipeline_stale")
	if d := s.detail(idB); d.CardReason != "pipeline_stale" {
		t.Fatalf("card reason of the item = %q", d.CardReason)
	}
	s.answer(cardB.ID, core.CancelLabel)
	if d := s.detail(idB); d.Phase != "cancelled" {
		t.Fatalf("phase = %s, want cancelled", d.Phase)
	}
	body, ok = show(t, s.gh.configBare, "main", "pipeline/spare-b.yaml")
	if !ok || !strings.Contains(body, "Changed by somebody else.") {
		t.Fatalf("the file on main: %v\n%s", ok, body)
	}
	s.noAgentErrors()
}
