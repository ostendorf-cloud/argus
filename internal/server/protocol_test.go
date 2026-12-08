package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// rawPoll sends a signed poll and returns the status and the decoded refusal, if any.
// The test helper keeps error bodies out of its result, so this one reads the body itself.
func rawPoll(e *env, d device, protocol int) (int, api.ProtocolRefusal) {
	e.t.Helper()
	e.clock.Add(time.Second)
	body, err := json.Marshal(api.PollRequest{Inventory: api.Inventory{Protocol: protocol, OS: "darwin", RunnerVersion: "9.9.9"}})
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, e.url+"/runner/v1/poll", bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	api.Sign(req, d.id, d.key, body, e.clock.Now())
	resp, err := e.anon.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var ref api.ProtocolRefusal
	if resp.StatusCode == http.StatusUpgradeRequired {
		if err := json.NewDecoder(resp.Body).Decode(&ref); err != nil {
			e.t.Fatal(err)
		}
	}
	return resp.StatusCode, ref
}

func (e *env) deviceProtocol() api.DeviceProtocol {
	e.t.Helper()
	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	return devices[0].Protocol
}

func TestPollRefusesAProtocolOutsideTheRange(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.newItem("Named sum")

	cases := []struct {
		name     string
		protocol int
		reason   string
		text     string
	}{
		{"missing counts as version 0", 0, api.ProtocolRunnerTooOld, "update the runner"},
		{"too new", api.ProtocolVersion + 1, api.ProtocolServerTooOld, "update the server"},
	}
	for _, c := range cases {
		status, ref := rawPoll(e, dev, c.protocol)
		want := api.ProtocolRefusal{Error: ref.Error, Reason: c.reason, RunnerProtocol: c.protocol,
			MinRunnerProtocol: api.MinRunnerProtocol, ServerProtocol: api.ProtocolVersion, ServerVersion: "1.2.3"}
		if status != http.StatusUpgradeRequired || ref != want || !bytes.Contains([]byte(ref.Error), []byte(c.text)) {
			t.Fatalf("%s: poll = %d %+v, want 426 %+v with %q", c.name, status, ref, want, c.text)
		}
		if p := e.deviceProtocol(); p.State != c.reason || p.Runner != c.protocol || p.ServerVersion != "1.2.3" {
			t.Fatalf("%s: device protocol = %+v", c.name, p)
		}
		// The device shows up with what it sent, although it got no job.
		var devices []api.Device
		e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
		if devices[0].Inventory.RunnerVersion != "9.9.9" || devices[0].LastSeenAt == nil {
			t.Fatalf("%s: device = %+v", c.name, devices[0])
		}
	}

	// In range the same device gets its job, and the state turns ok.
	if job := e.job(dev); job.Step != "implement" {
		t.Fatalf("job = %+v", job)
	}
	if p := e.deviceProtocol(); p.State != api.ProtocolOK {
		t.Fatalf("device protocol = %+v", p)
	}
}

func TestEnrolWorksWithoutAProtocol(t *testing.T) {
	e := newEnv(t)
	var token api.EnrolmentToken
	e.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	if status := e.call(e.anon, http.MethodPost, "/runner/v1/enrol", api.EnrolRequest{Token: token.Token, Name: "old",
		PublicKey: make([]byte, 32), Inventory: api.Inventory{OS: "linux"}}, nil, nil); status != http.StatusOK {
		t.Fatalf("enrol = %d", status)
	}
	if p := e.deviceProtocol(); p.State != api.ProtocolRunnerTooOld || p.Runner != 0 {
		t.Fatalf("device protocol = %+v", p)
	}
}

func TestVersionRouteHoldsNumbersOnly(t *testing.T) {
	e := newEnv(t)
	var v api.ServerVersion
	if status := e.call(e.anon, http.MethodGet, "/runner/v1/version", nil, &v, nil); status != http.StatusOK {
		t.Fatalf("version = %d", status)
	}
	want := api.ServerVersion{Version: "1.2.3", Protocol: api.ProtocolVersion, MinRunnerProtocol: api.MinRunnerProtocol}
	if v != want {
		t.Fatalf("version = %+v, want %+v", v, want)
	}
}

func TestIncompatibleDeviceGetsNoWork(t *testing.T) {
	e := newEnv(t)
	old := e.enrol("old")
	good := e.enrol("good")
	if status, _ := rawPoll(e, old, 0); status != http.StatusUpgradeRequired {
		t.Fatalf("old poll = %d", status)
	}
	e.newItem("Named sum")
	// Without the exclusion the scheduler could give the item to the old device, which
	// never fetches it. The good device must get it.
	if job := e.job(good); job.Step != "implement" {
		t.Fatalf("job = %+v", job)
	}
}
