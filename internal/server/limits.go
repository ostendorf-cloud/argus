package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/forecast"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// limitSamples holds the samples of the devices, by device and window.
type limitSamples map[string][]forecast.Sample

func sampleKey(deviceID, window string) string { return deviceID + "|" + window }

func (s *Server) loadSamples(ctx context.Context) (limitSamples, error) {
	rows, err := s.store.ListRateSamples(ctx)
	if err != nil {
		return nil, err
	}
	out := limitSamples{}
	for _, r := range rows {
		k := sampleKey(r.DeviceID, r.Window)
		out[k] = append(out[k], forecast.Sample{At: r.At, Utilization: r.Utilization, ResetsAt: r.ResetsAt})
	}
	return out, nil
}

// limitView turns a stored limit into the API form with its forecast.
func limitView(l store.RateLimit, deviceName string, samples []forecast.Sample, now time.Time) api.RateLimit {
	window := forecast.WindowLength(l.Type)
	res := forecast.Compute(forecast.Input{
		Now: now, Window: window, Status: l.Status, Utilization: l.Utilization, ResetsAt: l.ResetsAt, SeenAt: l.SeenAt, Samples: samples,
	})
	return api.RateLimit{
		Type: l.Type, Status: l.Status, Utilization: l.Utilization, ResetsAt: l.ResetsAt, SeenAt: l.SeenAt,
		Model: forecast.Model(l.Type), WindowSeconds: int64(window / time.Second), Verdict: res.Verdict,
		RunsOutFrom: res.RunsOutFrom, RunsOutTo: res.RunsOutTo, LastsUntilReset: res.LastsUntilReset,
		MayRunOut: res.MayRunOut, SeenOn: deviceName, Devices: []string{deviceName},
	}
}

// deviceLimits returns the limits of one device with their forecasts.
func deviceLimits(d store.DeviceInfo, samples limitSamples, now time.Time) []api.RateLimit {
	out := make([]api.RateLimit, 0, len(d.RateLimits))
	for _, l := range d.RateLimits {
		out = append(out, limitView(l, d.Name, samples[sampleKey(d.ID, l.Type)], now))
	}
	return out
}

// groupLimits merges the limits of the devices. Nothing identifies the account, so windows of
// the same type with the same reset time count as one window. The state of the device that saw
// it last shows, the forecast uses the samples of all devices in the group, and the names of all
// devices are listed. A revoked device is left out.
func groupLimits(devices []store.DeviceInfo, samples limitSamples, now time.Time) []api.RateLimit {
	type member struct {
		limit  store.RateLimit
		device store.DeviceInfo
	}
	groups := map[string][]member{}
	for _, d := range devices {
		if d.Revoked {
			continue
		}
		for _, l := range d.RateLimits {
			key := l.Type + "|"
			if l.ResetsAt != nil {
				key += strconv.FormatInt(l.ResetsAt.Truncate(time.Minute).Unix(), 10)
			}
			groups[key] = append(groups[key], member{l, d})
		}
	}
	out := make([]api.RateLimit, 0, len(groups))
	for _, members := range groups {
		freshest := members[0]
		var merged []forecast.Sample
		var names []string
		for _, m := range members {
			if m.limit.SeenAt.After(freshest.limit.SeenAt) {
				freshest = m
			}
			merged = append(merged, samples[sampleKey(m.device.ID, m.limit.Type)]...)
			names = append(names, m.device.Name)
		}
		sort.Strings(names)
		v := limitView(freshest.limit, freshest.device.Name, merged, now)
		v.Devices = names
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		a, b := out[i].ResetsAt, out[j].ResetsAt
		switch {
		case a == nil || b == nil:
			return a == nil && b != nil
		}
		return a.Before(*b)
	})
	return out
}

// listLimits answers the limits of the subscription, one entry per window.
func (s *Server) listLimits(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDeviceInfos(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	samples, err := s.loadSamples(r.Context())
	if err != nil {
		s.fail(w, r, fmt.Errorf("limits: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, groupLimits(devices, samples, s.now().UTC()))
}
