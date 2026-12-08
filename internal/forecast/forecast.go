// Package forecast tells when a subscription limit window runs out at the current pace.
//
// The input is the latest state of one window and the utilisation samples taken over time.
// The package is pure: it reads no clock and no database, so every client shows the same result.
package forecast

import (
	"sort"
	"strings"
	"time"
)

// Verdicts.
const (
	// OK means the limit lasts until the reset at the current pace.
	OK = "ok"
	// Warning means the limit runs out before the reset at the current pace.
	Warning = "warning"
	// Reached means the window is full or the stream said rejected.
	Reached = "reached"
	// Unknown means there is no forecast.
	Unknown = "unknown"
)

const (
	// MinSamples is the least number of points a forecast needs.
	MinSamples = 3
	// MinSpan is the least time between the first and the last point of a forecast.
	MinSpan = time.Hour
	// RecentSpan is how far back the recent rate looks, counted from the last point.
	RecentSpan = 24 * time.Hour

	// resetTolerance is how far two reset times of one window may differ. A new window moves the
	// reset time by the length of the window, which is far more.
	resetTolerance = 10 * time.Minute
	// dropTolerance is the fall of the utilisation that still counts as noise, not as a reset.
	dropTolerance = 0.001
)

// Sample is one utilisation reading.
type Sample struct {
	At          time.Time
	Utilization float64
	ResetsAt    *time.Time
}

// Input is everything the forecast needs. Now is the time of the forecast.
type Input struct {
	Now time.Time
	// Window is the length of the window, zero when unknown.
	Window time.Duration
	// Status is the raw status of the stream.
	Status      string
	Utilization *float64
	ResetsAt    *time.Time
	// SeenAt is when the state was seen. The live state is a point at this time. The zero
	// value and a time after Now mean Now.
	SeenAt  time.Time
	Samples []Sample
}

// Result is the forecast of one window.
type Result struct {
	Verdict string
	// RunsOutFrom is the earlier and RunsOutTo the later time at which the window is full.
	// Both are nil when the pace is zero or there is not enough data.
	RunsOutFrom *time.Time
	RunsOutTo   *time.Time
	// LastsUntilReset is nil without a forecast or without a reset time.
	LastsUntilReset *bool
	// MayRunOut is true on a warning when only the faster estimate is full before the reset.
	// RunsOutTo is then the reset time, the latest the window can be full inside this window.
	MayRunOut bool
}

// maxRunsOut bounds a forecast. A pace that needs longer to fill the window counts as zero.
const maxRunsOut = 10 * 365 * 24 * time.Hour

// WindowLength returns the length of a window by its name, zero for a name it does not know.
// Only the names five_hour and seven_day come from a real stream. A name that starts with
// seven_day_ is taken as a weekly window for one model.
func WindowLength(window string) time.Duration {
	switch {
	case window == "five_hour":
		return 5 * time.Hour
	case window == "seven_day", strings.HasPrefix(window, "seven_day_"):
		return 7 * 24 * time.Hour
	}
	return 0
}

// Model returns the model token of a model specific window, such as "opus" for seven_day_opus.
// It returns "" for any other window.
func Model(window string) string {
	if rest, ok := strings.CutPrefix(window, "seven_day_"); ok {
		return rest
	}
	return ""
}

// Retention is how long samples of a window stay: the current window plus the one before.
// A window of unknown length keeps two weeks.
func Retention(window string) time.Duration {
	if d := WindowLength(window); d > 0 {
		return 2 * d
	}
	return 14 * 24 * time.Hour
}

// Compute returns the forecast.
func Compute(in Input) Result {
	// A reset time in the past means the window rolled over and the state is stale. This holds
	// for a rejected status too.
	if in.ResetsAt != nil && !in.ResetsAt.After(in.Now) {
		return Result{Verdict: Unknown}
	}
	if in.Status == "rejected" || (in.Utilization != nil && *in.Utilization >= 1) {
		return Result{Verdict: Reached}
	}
	pts := currentWindow(in)
	if len(pts) < MinSamples || pts[len(pts)-1].At.Sub(pts[0].At) < MinSpan {
		return Result{Verdict: Unknown}
	}
	last := pts[len(pts)-1]
	if last.Utilization >= 1 {
		return Result{Verdict: Reached}
	}

	// The whole window so far. The window starts at zero when the reset time and the length
	// are known and the first point lies inside.
	startAt, startUtil := pts[0].At, pts[0].Utilization
	if in.ResetsAt != nil && in.Window > 0 {
		if ws := in.ResetsAt.Add(-in.Window); ws.Before(startAt) {
			startAt, startUtil = ws, 0
		}
	}
	rates := []float64{rate(startAt, startUtil, last)}

	// The last 24 hours of activity, counted back from the last point.
	from := pts[0]
	for _, p := range pts {
		if !p.At.Before(last.At.Add(-RecentSpan)) {
			from = p
			break
		}
	}
	if last.At.Sub(from.At) >= MinSpan {
		rates = append(rates, rate(from.At, from.Utilization, last))
	} else {
		rates = append(rates, rates[0])
	}

	// A pace so small that the window needs more than maxRunsOut to fill counts as zero. This
	// also keeps the conversion to a duration far from overflow.
	remaining := 1 - last.Utilization
	for i, r := range rates {
		if r <= 0 || remaining/r > maxRunsOut.Seconds() {
			rates[i] = 0
		}
	}
	fastest, slowest := rates[0], rates[0]
	for _, r := range rates {
		fastest, slowest = max(fastest, r), min(slowest, r)
	}
	if fastest <= 0 {
		// Nothing was used over the span: the limit lasts.
		res := Result{Verdict: OK}
		if in.ResetsAt != nil {
			yes := true
			res.LastsUntilReset = &yes
		}
		return res
	}

	reach := func(r float64) time.Time {
		t := last.At.Add(time.Duration(remaining / r * float64(time.Second)))
		if t.Before(in.Now) {
			t = in.Now
		}
		return t.UTC()
	}
	runsFrom := reach(fastest)
	res := Result{Verdict: Unknown, RunsOutFrom: &runsFrom}
	runsTo := runsFrom
	slowerReaches := slowest > 0
	if slowerReaches {
		runsTo = reach(slowest)
	}
	res.RunsOutTo = &runsTo
	if in.ResetsAt == nil {
		return res
	}
	lasts := runsFrom.After(*in.ResetsAt)
	res.LastsUntilReset = &lasts
	if lasts {
		res.Verdict = OK
		return res
	}
	res.Verdict = Warning
	// Only the faster end is certain when the slower estimate lasts beyond the reset or never
	// runs out. The range then ends at the reset.
	if !slowerReaches || runsTo.After(*in.ResetsAt) {
		reset := in.ResetsAt.UTC()
		res.RunsOutTo = &reset
		res.MayRunOut = true
	}
	return res
}

// rate is the gain of utilisation per second from the start point to the last point.
func rate(at time.Time, util float64, last Sample) float64 {
	secs := last.At.Sub(at).Seconds()
	if secs <= 0 {
		return 0
	}
	return (last.Utilization - util) / secs
}

// currentWindow returns the points of the current window in time order. The live state counts as
// the newest point. Points from the future of Now (a clock that jumped) and duplicates of one
// time are dropped. A fall of the utilisation or a moved reset time starts a new window.
func currentWindow(in Input) []Sample {
	pts := make([]Sample, 0, len(in.Samples)+1)
	for _, s := range in.Samples {
		if s.At.After(in.Now) {
			continue
		}
		pts = append(pts, s)
	}
	if in.Utilization != nil {
		// The live state belongs at the time it was seen, so a stale state does not dilute the pace.
		at := in.SeenAt
		if at.IsZero() || at.After(in.Now) {
			at = in.Now
		}
		pts = append(pts, Sample{At: at, Utilization: *in.Utilization, ResetsAt: in.ResetsAt})
	}
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
	// One point per time: the later one in the input wins, which is the live state for Now.
	uniq := pts[:0]
	for _, p := range pts {
		if n := len(uniq); n > 0 && uniq[n-1].At.Equal(p.At) {
			uniq[n-1] = p
			continue
		}
		uniq = append(uniq, p)
	}
	pts = uniq
	// Walk back from the newest point until the window ends.
	start := 0
	for i := len(pts) - 1; i > 0; i-- {
		a, b := pts[i-1], pts[i]
		if b.Utilization < a.Utilization-dropTolerance || resetMoved(a.ResetsAt, b.ResetsAt) {
			start = i
			break
		}
	}
	pts = pts[start:]
	// A point before the start of the window belongs to the one before.
	if in.ResetsAt != nil && in.Window > 0 {
		ws := in.ResetsAt.Add(-in.Window)
		i := 0
		for i < len(pts)-1 && pts[i].At.Before(ws.Add(-resetTolerance)) {
			i++
		}
		pts = pts[i:]
	}
	return pts
}

func resetMoved(a, b *time.Time) bool {
	if a == nil || b == nil {
		return false
	}
	d := b.Sub(*a)
	return d > resetTolerance || d < -resetTolerance
}
