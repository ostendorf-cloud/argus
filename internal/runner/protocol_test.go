//go:build unix

package runner

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// lockedBuffer is a log sink that the runner and the test may touch at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRevokedDeviceLogsHowToEnrolAndBacksOff(t *testing.T) {
	e := newEnv(t, "commit")
	e.server.revoked = true
	logs := &lockedBuffer{}
	e.runner.log = slog.New(slog.NewTextHandler(logs, nil))
	e.runner.revokedWait = 150 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()
	var first time.Time
	deadline := time.Now().Add(60 * time.Second)
	for len(e.server.snapshot().polls) < 4 {
		if first.IsZero() && len(e.server.snapshot().polls) >= 1 {
			first = time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatal("the runner did not poll again")
		}
		time.Sleep(5 * time.Millisecond)
	}
	elapsed := time.Since(first)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if elapsed < 3*150*time.Millisecond*8/10 {
		t.Fatalf("4 polls came within %s, the runner did not back off", elapsed)
	}
	var line string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "revoked this device") {
			line = l
			break
		}
	}
	for _, want := range []string{"enrol --server " + e.server.srv.URL + " --force", "restart the runner", "retry_in=150ms"} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line lacks %q: %q\nlog:\n%s", want, line, logs.String())
		}
	}
	if strings.Contains(logs.String(), "poll failed") {
		t.Fatalf("a revoked device is no plain poll failure:\n%s", logs.String())
	}
}

func TestInventoryCarriesTheProtocol(t *testing.T) {
	e := newEnv(t, "commit")
	if inv := CollectInventory(context.Background(), "test", "", e.state); inv.Protocol != api.ProtocolVersion {
		t.Fatalf("protocol = %d, want %d", inv.Protocol, api.ProtocolVersion)
	}
}

func TestRefusedProtocolLogsOnceAndBacksOff(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		advice string
	}{
		{"runner too old", api.ProtocolRunnerTooOld, "update the runner"},
		{"server too old", api.ProtocolServerTooOld, "update the server"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "commit")
			e.server.refusal = &api.ProtocolRefusal{Error: "no", Reason: c.reason, RunnerProtocol: 1,
				MinRunnerProtocol: 3, ServerProtocol: 4, ServerVersion: "2.0.0"}
			logs := &lockedBuffer{}
			e.runner.log = slog.New(slog.NewTextHandler(logs, nil))
			e.runner.protocolWait = 150 * time.Millisecond

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- e.runner.Run(ctx) }()
			// The first poll comes after the checks of the device, which may take a while
			// under load. Time the three polls from the first one.
			var first time.Time
			deadline := time.Now().Add(60 * time.Second)
			for len(e.server.snapshot().polls) < 4 {
				if first.IsZero() && len(e.server.snapshot().polls) >= 1 {
					first = time.Now()
				}
				if time.Now().After(deadline) {
					t.Fatal("the runner did not poll again")
				}
				time.Sleep(5 * time.Millisecond)
			}
			elapsed := time.Since(first)
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			polls := len(e.server.snapshot().polls)
			// Three waits of 150ms lie between four polls. A tight loop would poll within
			// milliseconds, and the 10 second wait of the server would not apply either.
			if elapsed < 3*150*time.Millisecond*8/10 {
				t.Fatalf("%d polls came within %s, the runner did not back off", polls, elapsed)
			}
			var lines []string
			for _, l := range strings.Split(logs.String(), "\n") {
				if strings.Contains(l, "server refuses this runner") {
					lines = append(lines, l)
				}
			}
			// One line per refused poll. The last poll may end with the cancel before its line.
			if len(lines) < polls-1 || len(lines) > polls {
				t.Fatalf("%d refusal lines for %d polls:\n%s", len(lines), polls, logs.String())
			}
			for _, want := range []string{c.advice, "runner protocol 1", "serves 3 to 4", "2.0.0", "retry_in=150ms"} {
				if !strings.Contains(lines[0], want) {
					t.Fatalf("log line lacks %q: %s", want, lines[0])
				}
			}
		})
	}
}

func TestProtocolRefusalNeedsTheStructuredBody(t *testing.T) {
	// A 426 from a proxy, or a poll error of another kind, keeps the ordinary retry.
	plain := &statusError{Code: 426, Text: "upgrade", Body: []byte(`{"error":"upgrade"}`)}
	if _, ok := protocolRefusal(plain); ok {
		t.Fatal("a 426 without a reason counts as a refusal")
	}
	other := &statusError{Code: 500, Body: []byte(`{"reason":"runner_too_old"}`)}
	if _, ok := protocolRefusal(other); ok {
		t.Fatal("a 500 counts as a refusal")
	}
}

func TestServerProtocolCheck(t *testing.T) {
	cases := []struct {
		name    string
		version *api.ServerVersion
		ok      bool
		detail  string
	}{
		{"in range", &api.ServerVersion{Version: "1.0.0", Protocol: api.ProtocolVersion, MinRunnerProtocol: api.ProtocolVersion}, true, ""},
		{"runner too old", &api.ServerVersion{Version: "9.0.0", Protocol: api.ProtocolVersion + 2, MinRunnerProtocol: api.ProtocolVersion + 1}, false, "Update the runner"},
		{"server too old", &api.ServerVersion{Version: "0.1.0", Protocol: api.ProtocolVersion - 1, MinRunnerProtocol: 0}, false, "Update the server"},
		{"server does not answer", nil, true, "could not be asked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "commit")
			e.server.version = c.version
			check := serverProtocolCheck(context.Background(), newClient(e.server.srv.URL, "dev-1", nil))
			if check.ID != "server_protocol" || !check.Required || check.OK != c.ok || !strings.Contains(check.Detail, c.detail) {
				t.Fatalf("check = %+v, want ok=%v detail %q", check, c.ok, c.detail)
			}
			if c.version != nil && !strings.Contains(check.Version, c.version.Version) {
				t.Fatalf("check version %q lacks the server version", check.Version)
			}
		})
	}
}

func TestServerProtocolCheckNeedsAnEnrolledDevice(t *testing.T) {
	if _, ok := ServerProtocolCheck(context.Background(), t.TempDir()); ok {
		t.Fatal("a device without state got a check")
	}
	e := newEnv(t, "commit")
	e.server.version = &api.ServerVersion{Version: "1.0.0", Protocol: api.ProtocolVersion, MinRunnerProtocol: api.ProtocolVersion}
	// The state of the env is in memory only, so write it as enrol does.
	if err := saveState(e.state, Config{ServerURL: e.server.srv.URL, DeviceID: "dev-1", Slots: 1}, e.runner.opts.Key); err != nil {
		t.Fatal(err)
	}
	if check, ok := ServerProtocolCheck(context.Background(), e.state); !ok || !check.OK {
		t.Fatalf("check = %+v, enrolled = %v", check, ok)
	}
}
