package server

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func TestRenameDevice(t *testing.T) {
	e := newEnv(t)
	mac := e.enrol("mac")
	linux := e.enrol("linux")
	path := "/api/v1/devices/" + mac.id

	var got api.Device
	e.must(http.StatusOK, http.MethodPatch, path, map[string]any{"name": "  Büro Mac  "}, &got)
	if got.Name != "Büro Mac" || got.Slots != 1 {
		t.Fatalf("renamed device = %+v", got)
	}
	// Name and slots come together.
	e.must(http.StatusOK, http.MethodPatch, path, map[string]any{"name": "studio", "slots": 4}, &got)
	if got.Name != "studio" || got.Slots != 4 {
		t.Fatalf("device after name and slots = %+v", got)
	}
	// The own name is not taken, 64 characters fit, and they count as characters, not bytes.
	e.must(http.StatusOK, http.MethodPatch, path, map[string]any{"name": "studio"}, nil)
	e.must(http.StatusOK, http.MethodPatch, path, map[string]any{"name": strings.Repeat("ü", 64)}, &got)
	if got.Name != strings.Repeat("ü", 64) {
		t.Fatalf("long name = %q", got.Name)
	}

	for name, value := range map[string]string{
		"empty": "", "only spaces": "   ", "too long": strings.Repeat("a", 65),
		"a line break": "mac\nmini", "a tab": "mac\tmini", "an escape": "mac\x1bmini", "a delete": "mac\x7f",
	} {
		if status := e.api(http.MethodPatch, path, map[string]any{"name": value}, nil); status != http.StatusBadRequest {
			t.Errorf("name with %s = %d, want 400", name, status)
		}
	}
	// A taken name is a conflict and changes nothing, also not the slots sent with it.
	e.must(http.StatusConflict, http.MethodPatch, path, map[string]any{"name": "linux", "slots": 9}, nil)
	// An invalid field refuses the whole patch.
	e.must(http.StatusBadRequest, http.MethodPatch, path, map[string]any{"name": "fine", "slots": 0}, nil)
	e.must(http.StatusBadRequest, http.MethodPatch, path, map[string]any{"name": "", "slots": 2}, nil)
	e.must(http.StatusNotFound, http.MethodPatch, "/api/v1/devices/missing", map[string]any{"name": "ghost"}, nil)

	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	names := map[string]int{}
	for _, d := range devices {
		names[d.Name] = d.Slots
	}
	if len(devices) != 2 || names["linux"] != 1 || names[strings.Repeat("ü", 64)] != 4 {
		t.Fatalf("devices = %v", names)
	}
	// The renamed device still signs with its id.
	e.noJob(mac)
	e.noJob(linux)
}

func TestRemoveRevokedDevice(t *testing.T) {
	e := newEnv(t)
	mac := e.enrol("mac")
	e.enrol("linux")
	path := "/api/v1/devices/" + mac.id

	// A device that is not revoked cannot be removed.
	e.must(http.StatusConflict, http.MethodDelete, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodDelete, "/api/v1/devices/missing", nil, nil)

	var revoked api.Device
	e.must(http.StatusOK, http.MethodPost, path+"/revoke", nil, &revoked)
	if !revoked.Revoked || revoked.RevokedAt == nil {
		t.Fatalf("revoked device = %+v", revoked)
	}
	e.must(http.StatusNoContent, http.MethodDelete, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodDelete, path, nil, nil)
	e.must(http.StatusNotFound, http.MethodPatch, path, map[string]any{"name": "again"}, nil)

	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	if len(devices) != 1 || devices[0].Name != "linux" {
		t.Fatalf("devices after the removal = %+v", devices)
	}
	// The old key stays refused, and the name can enrol again.
	if status := e.runner(mac, "/runner/v1/poll", currentPoll, nil); status != http.StatusForbidden {
		t.Fatalf("poll of a removed device = %d, want 403", status)
	}
	again := e.enrol("mac")
	if again.id == mac.id {
		t.Fatal("the machine enrolled again must be a new device")
	}
}

func TestRateLimitsAreStoredPerDevice(t *testing.T) {
	e := newEnv(t)
	mac := e.enrol("mac")
	e.enrol("linux")
	e.newItem("Limits")
	job := e.job(mac)
	devices := func() map[string]api.Device {
		t.Helper()
		var list []api.Device
		e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &list)
		out := map[string]api.Device{}
		for _, d := range list {
			out[d.Name] = d
		}
		return out
	}
	if got := devices(); got["mac"].RateLimits == nil || len(got["mac"].RateLimits) != 0 {
		t.Fatalf("a device without limits must list an empty array, got %#v", got["mac"].RateLimits)
	}

	util := 0.24
	resets := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	if status := e.runner(mac, "/runner/v1/runs/"+job.RunID+"/heartbeat", api.HeartbeatRequest{
		RateLimits: []api.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: &util, ResetsAt: &resets},
			{Type: "", Status: "allowed"},
			{Type: strings.Repeat("x", 100), Status: "allowed"},
		}}, nil); status != http.StatusOK {
		t.Fatalf("heartbeat = %d", status)
	}
	got := devices()
	limits := got["mac"].RateLimits
	if len(limits) != 1 || limits[0].Type != "seven_day" || limits[0].Status != "allowed" ||
		limits[0].Utilization == nil || *limits[0].Utilization != 0.24 ||
		limits[0].ResetsAt == nil || !limits[0].ResetsAt.Equal(resets) || limits[0].SeenAt.IsZero() {
		t.Fatalf("limits = %+v", limits)
	}
	if len(got["linux"].RateLimits) != 0 {
		t.Fatalf("limits of another device = %+v", got["linux"].RateLimits)
	}

	// The finish request carries the final state.
	util = 0.9
	e.finish(mac, job, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "x",
		RateLimits: []api.RateLimit{{Type: "seven_day", Status: "allowed_warning", Utilization: &util}}})
	limits = devices()["mac"].RateLimits
	if len(limits) != 1 || limits[0].Status != "allowed_warning" || *limits[0].Utilization != 0.9 || limits[0].ResetsAt != nil {
		t.Fatalf("limits after finish = %+v", limits)
	}
}

func TestInventoryChecksAreStoredAndBounded(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	poll := func(inv api.Inventory) api.Inventory {
		t.Helper()
		if status := e.runner(dev, "/runner/v1/poll", api.PollRequest{Inventory: inv}, nil); status != http.StatusOK {
			t.Fatalf("poll = %d", status)
		}
		var devices []api.Device
		e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
		return devices[0].Inventory
	}

	// What a runner reports comes back unchanged and in order.
	sent := api.Inventory{
		Protocol: api.ProtocolVersion,
		OS:       "darwin", Arch: "arm64", CPUCores: 10, RunnerVersion: "1.2.3", ClaudeVersion: "2.0.1 (Claude Code)",
		GitVersion: "git version 2.47.0", MiseVersion: "2026.12.0",
		Checks: []api.Check{
			{ID: "git", Required: true, OK: true, Version: "2.47.0"},
			{ID: "claude_login", Required: true, OK: false, Detail: "Run `claude` once and log in."},
			{ID: "container_runtime", Required: false, OK: false, Detail: "No container runtime found."},
			{ID: "sandbox", Required: true, OK: true},
		},
	}
	if got := poll(sent); !reflect.DeepEqual(got, sent) {
		t.Fatalf("inventory = %+v\nwant        %+v", got, sent)
	}
	// A runner that predates the checks sends none, and the old ones go.
	if got := poll(api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin"}); got.Checks != nil || got.OS != "darwin" || got.Arch != "" {
		t.Fatalf("inventory without checks = %+v", got)
	}

	// A device cannot store megabytes: the list and every string are cut.
	huge := api.Inventory{Protocol: api.ProtocolVersion, OS: strings.Repeat("o", 5000), GitVersion: strings.Repeat("ü", 5000), CPUCores: -4}
	for i := range 100 {
		huge.Checks = append(huge.Checks, api.Check{ID: fmt.Sprintf("check-%03d-%s", i, strings.Repeat("i", 1000)),
			OK: true, Version: strings.Repeat("v", 3000), Detail: strings.Repeat("d", 3000)})
	}
	got := poll(huge)
	if len(got.Checks) != maxChecks || !strings.HasPrefix(got.Checks[31].ID, "check-031-") || !got.Checks[0].OK {
		t.Fatalf("%d checks stored, last id %q", len(got.Checks), got.Checks[len(got.Checks)-1].ID)
	}
	runes := func(s string) int { return len([]rune(s)) }
	if runes(got.OS) != maxInventoryField || runes(got.GitVersion) != maxInventoryField || got.CPUCores != 0 ||
		runes(got.Checks[0].ID) != maxInventoryField || runes(got.Checks[0].Version) != maxInventoryField ||
		runes(got.Checks[0].Detail) != maxInventoryDetail || !strings.HasSuffix(got.Checks[0].Detail, "...") {
		t.Fatalf("fields are not cut: os %d, git %d, cores %d, check %d/%d/%d", runes(got.OS), runes(got.GitVersion),
			got.CPUCores, runes(got.Checks[0].ID), runes(got.Checks[0].Version), runes(got.Checks[0].Detail))
	}
	var size int
	if err := e.pool.QueryRow(t.Context(), `SELECT octet_length(inventory::text) FROM device WHERE id = $1`, dev.id).Scan(&size); err != nil {
		t.Fatal(err)
	}
	if size > 32<<10 {
		t.Fatalf("stored inventory has %d bytes, want at most 32 KiB", size)
	}
}

func TestEnrolStoresTheBoundedInventory(t *testing.T) {
	e := newEnv(t)
	var token api.EnrolmentToken
	e.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	checks := make([]api.Check, 40)
	for i := range checks {
		checks[i] = api.Check{ID: fmt.Sprintf("c%d", i), Required: true, OK: true}
	}
	if status := e.call(e.anon, http.MethodPost, "/runner/v1/enrol", api.EnrolRequest{Token: token.Token, Name: "mac",
		PublicKey: make([]byte, 32), Inventory: api.Inventory{OS: "linux", Checks: checks}}, nil, nil); status != http.StatusOK {
		t.Fatalf("enrol = %d", status)
	}
	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	if inv := devices[0].Inventory; inv.OS != "linux" || len(inv.Checks) != maxChecks || inv.Checks[3].ID != "c3" || !inv.Checks[3].Required {
		t.Fatalf("inventory after enrol = %+v", inv)
	}
}
