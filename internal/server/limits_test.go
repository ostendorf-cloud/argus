package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/forecast"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestGroupLimitsMergesSameWindow(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	resets := now.Add(3 * 24 * time.Hour)
	other := now.Add(5 * time.Hour)
	devices := []store.DeviceInfo{
		{ID: "a", Name: "mac", RateLimits: []store.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: ptr(0.3), ResetsAt: &resets, SeenAt: now.Add(-time.Hour)},
			{Type: "five_hour", Status: "allowed", Utilization: ptr(0.1), ResetsAt: &other, SeenAt: now.Add(-time.Hour)},
		}},
		{ID: "b", Name: "linux", RateLimits: []store.RateLimit{
			// Same window, a few seconds apart in the reset time, seen later.
			{Type: "seven_day", Status: "allowed", Utilization: ptr(0.31), ResetsAt: ptr(resets.Add(2 * time.Second)), SeenAt: now.Add(-time.Minute)},
		}},
		{ID: "c", Name: "gone", Revoked: true, RateLimits: []store.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: ptr(0.9), ResetsAt: &resets, SeenAt: now},
		}},
		{ID: "d", Name: "other account", RateLimits: []store.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: ptr(0.05), ResetsAt: ptr(resets.Add(24 * time.Hour)), SeenAt: now.Add(-time.Minute)},
		}},
	}
	got := groupLimits(devices, limitSamples{}, now)
	if len(got) != 3 {
		t.Fatalf("groups = %+v", got)
	}
	if got[0].Type != "five_hour" || got[1].Type != "seven_day" || got[2].Type != "seven_day" {
		t.Fatalf("order = %s %s %s", got[0].Type, got[1].Type, got[2].Type)
	}
	week := got[1]
	if len(week.Devices) != 2 || week.Devices[0] != "linux" || week.Devices[1] != "mac" || week.SeenOn != "linux" || *week.Utilization != 0.31 {
		t.Fatalf("merged window = %+v", week)
	}
	if week.WindowSeconds != 7*24*3600 || week.Verdict != forecast.Unknown {
		t.Fatalf("window = %+v", week)
	}
	if len(got[2].Devices) != 1 || got[2].Devices[0] != "other account" {
		t.Fatalf("second window = %+v", got[2])
	}
}

func TestGroupLimitsUsesTheSamplesOfAllDevices(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	start := now.Add(-48 * time.Hour)
	resets := start.Add(7 * 24 * time.Hour)
	mk := func(id, name string) store.DeviceInfo {
		return store.DeviceInfo{ID: id, Name: name, RateLimits: []store.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: ptr(0.48), ResetsAt: &resets, SeenAt: now},
		}}
	}
	// Each device alone has two samples, which is too few. Together they have four.
	samples := limitSamples{
		sampleKey("a", "seven_day"): {{At: start.Add(10 * time.Hour), Utilization: 0.1, ResetsAt: &resets}, {At: start.Add(30 * time.Hour), Utilization: 0.3, ResetsAt: &resets}},
		sampleKey("b", "seven_day"): {{At: start.Add(20 * time.Hour), Utilization: 0.2, ResetsAt: &resets}, {At: start.Add(40 * time.Hour), Utilization: 0.4, ResetsAt: &resets}},
	}
	devices := []store.DeviceInfo{mk("a", "mac"), mk("b", "linux")}
	got := groupLimits(devices, samples, now)
	if len(got) != 1 || got[0].Verdict != forecast.Warning || got[0].RunsOutFrom == nil || got[0].LastsUntilReset == nil || *got[0].LastsUntilReset {
		t.Fatalf("group = %+v", got)
	}
}

func TestLimitsEndpointCarriesForecastAndGroups(t *testing.T) {
	e := newEnv(t)
	mac := e.enrol("mac")
	linux := e.enrol("linux")
	e.slice("One", "feat", "internal/foo")
	jobMac := e.job(mac)
	e.slice("Two", "feat", "internal/bar")
	jobLinux := e.job(linux)

	resets := e.clock.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	beat := func(d device, job api.Job, util float64) {
		t.Helper()
		u := util
		limits := []api.RateLimit{
			{Type: "seven_day", Status: "allowed", Utilization: &u, ResetsAt: &resets},
			{Type: "seven_day_opus", Status: "allowed", Utilization: &u, ResetsAt: &resets},
		}
		if status := e.runner(d, "/runner/v1/runs/"+job.RunID+"/heartbeat", api.HeartbeatRequest{RateLimits: limits}, nil); status != http.StatusOK {
			t.Fatalf("heartbeat = %d", status)
		}
	}
	beat(mac, jobMac, 0.2)
	e.clock.Add(10 * time.Minute)
	beat(linux, jobLinux, 0.21)

	var limits []api.RateLimit
	e.must(http.StatusOK, http.MethodGet, "/api/v1/limits", nil, &limits)
	if len(limits) != 2 || limits[0].Type != "seven_day" || limits[1].Type != "seven_day_opus" {
		t.Fatalf("limits = %+v", limits)
	}
	week := limits[0]
	if len(week.Devices) != 2 || week.SeenOn != "linux" || week.Verdict != forecast.Unknown || week.WindowSeconds != 7*24*3600 || week.Model != "" {
		t.Fatalf("week = %+v", week)
	}
	if limits[1].Model != "opus" {
		t.Fatalf("model = %q", limits[1].Model)
	}

	// The device list carries the verdict too.
	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	for _, d := range devices {
		if len(d.RateLimits) != 2 || d.RateLimits[0].Verdict == "" || d.RateLimits[0].SeenOn != d.Name {
			t.Fatalf("device %s limits = %+v", d.Name, d.RateLimits)
		}
	}

	// A rejected status is reached whatever the samples say.
	u := 0.4
	if status := e.runner(mac, "/runner/v1/runs/"+jobMac.RunID+"/heartbeat", api.HeartbeatRequest{RateLimits: []api.RateLimit{
		{Type: "seven_day", Status: "rejected", Utilization: &u, ResetsAt: &resets}}}, nil); status != http.StatusOK {
		t.Fatalf("heartbeat = %d", status)
	}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/limits", nil, &limits)
	if limits[0].SeenOn != "mac" || limits[0].Verdict != forecast.Reached {
		t.Fatalf("after rejection = %+v", limits[0])
	}
}
