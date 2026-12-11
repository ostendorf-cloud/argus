package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// rawKnowledge sends a signed request to the bundle route and returns the status, the
// headers and the raw answer.
func rawKnowledge(e *env, d device, hash string, sign bool) (int, http.Header, []byte) {
	e.t.Helper()
	body, err := json.Marshal(api.KnowledgeRequest{Hash: hash})
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, e.url+"/runner/v1/knowledge", bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if sign {
		e.clock.Add(1)
		api.Sign(req, d.id, d.key, body, e.clock.Now())
	}
	resp, err := e.anon.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, out
}

// activeJob activates the state of commit 1 and returns the next job.
func (e *env) activeJob(d device) api.Job {
	e.t.Helper()
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		e.t.Fatal("activate failed")
	}
	e.newItem("Work with knowledge")
	return e.job(d)
}

func TestTheJobNamesTheActiveStateAndTheRouteHandsOutItsExactBytes(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("mac")

	// Without an active state the job carries no reference and the runner installs the empty set.
	e.newItem("Plain work")
	plain := e.job(d)
	if plain.Knowledge != nil {
		t.Fatalf("a job without an active state names knowledge: %+v", plain.Knowledge)
	}
	e.finish(d, plain, api.FinishRequest{Outcome: api.OutcomeCancelled})

	job := e.activeJob(d)
	ref := job.Knowledge
	if ref == nil || ref.Commit != fakeSHA(1) || len(ref.Hash) != 64 || ref.Size <= 0 {
		t.Fatalf("knowledge = %+v, want the active commit with a hash and a size", ref)
	}
	// The run records what the job names.
	for _, r := range e.runs() {
		if r.ID == job.RunID && r.ConfigCommit != fakeSHA(1) {
			t.Fatalf("run config commit = %q", r.ConfigCommit)
		}
	}

	status, header, body := rawKnowledge(e, d, ref.Hash, true)
	if status != http.StatusOK || header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("download = %d %v", status, header)
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != ref.Hash || len(body) != ref.Size || len(body) > knowledge.MaxBundle {
		t.Fatalf("the answer is not the exact bundle: %d bytes, hash %x, want %d bytes and %s", len(body), sum, ref.Size, ref.Hash)
	}
	var bundle api.KnowledgeBundle
	if err := json.Unmarshal(body, &bundle); err != nil || bundle.Commit != fakeSHA(1) || len(bundle.Skills) != 1 {
		t.Fatalf("bundle = %+v, %v", bundle, err)
	}
}

func TestTheBundleRouteAnswersTheOwnWorkspaceOnly(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("mac")
	job := e.activeJob(d)
	hash := job.Knowledge.Hash
	foreign, _ := e.otherWorkspace()

	cases := []struct {
		name string
		dev  device
		hash string
		sign bool
		want int
	}{
		{"own state", d, hash, true, http.StatusOK},
		{"a device of another workspace", foreign, hash, true, http.StatusNotFound},
		{"an unknown hash", d, hex.EncodeToString(make([]byte, 32)), true, http.StatusNotFound},
		{"a hash that is no hash", d, "../../etc/passwd", true, http.StatusBadRequest},
		{"an empty hash", d, "", true, http.StatusBadRequest},
		{"no signature", d, hash, false, http.StatusUnauthorized},
	}
	for _, c := range cases {
		status, _, body := rawKnowledge(e, c.dev, c.hash, c.sign)
		if status != c.want {
			t.Errorf("%s: status %d, want %d", c.name, status, c.want)
		}
		if c.want != http.StatusOK && bytes.Contains(body, []byte(`"commit"`)) {
			t.Errorf("%s: the answer holds bundle content", c.name)
		}
	}
}

func TestARunnerOfAnOlderProtocolIsRefusedBecauseItWouldRunWithoutTheKnowledgeOrItsRules(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("old")
	e.newItem("Work")
	// Protocol 2 is the one before the knowledge reference. It would run a session without
	// the knowledge that the run claims. Protocol 3 would run one without the files of the job.
	// Protocol 4 would run one without the rules of the owner for the repository. Protocol 5
	// would push the branch to the repository and not to its fork. Protocol 6 would run one
	// without the reference repositories that its instructions promise. Protocol 7 would refuse
	// the job of the learnings step as an unknown step. Protocol 8 would refuse the plan of a slice
	// that names a pipeline and fail an own step that changes nothing. Protocol 9 would refuse
	// the job of the re-sign step as an unknown step. Protocol 10 would refuse the references of
	// a plan job.
	for _, protocol := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10} {
		status, ref := rawPoll(e, d, protocol)
		if status != http.StatusUpgradeRequired || ref.Reason != api.ProtocolRunnerTooOld || ref.MinRunnerProtocol != api.MinRunnerProtocol {
			t.Fatalf("poll of protocol %d = %d %+v", protocol, status, ref)
		}
	}
	if api.MinRunnerProtocol != 11 || api.ProtocolVersion != 11 {
		t.Fatalf("protocol %d, minimum %d, want 11 and 11", api.ProtocolVersion, api.MinRunnerProtocol)
	}
	// No job went out to the device, and none is waiting for it in a run.
	if runs := e.runs(); len(runs) != 0 {
		t.Fatalf("runs = %+v", runs)
	}
}
