package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/store"
)

// durationBuckets are the upper bounds in seconds of the duration histograms.
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// tickBuckets are the upper bounds in seconds of the tick duration histogram.
var tickBuckets = []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

// overviewCacheTTL is how long the counts from the database are reused, so a fast scrape
// interval never loads the database.
const overviewCacheTTL = 10 * time.Second

// overviewTimeout bounds the queries of one scrape.
const overviewTimeout = 3 * time.Second

// rateWindow is the length of one bucket of the lowest GitHub rate limit seen.
const rateWindow = 5 * time.Minute

// histogram is a Prometheus histogram with fixed buckets.
type histogram struct {
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

func newHistogram(buckets []float64) *histogram {
	return &histogram{buckets: buckets, counts: make([]uint64, len(buckets))}
}

func (h *histogram) observe(v float64) {
	for i, b := range h.buckets {
		if v <= b {
			h.counts[i]++
		}
	}
	h.sum += v
	h.count++
}

// Metrics holds the counters of the server and writes them in the Prometheus text format.
// It keeps no label with a user, a repository, a work item or any text of those. The zero
// value is not usable, call NewMetrics.
type Metrics struct {
	version string
	start   time.Time

	mu        sync.Mutex
	requests  map[[2]string]uint64 // route, status class
	durations map[string]*histogram
	hooks     map[string]uint64 // outcome
	github    map[string]uint64 // outcome
	tickHist  *histogram
	ticks     uint64
	lastTick  time.Time
	// rateCur and ratePrev hold the lowest remaining GitHub rate limit of the current and of
	// the previous window. A negative value means none was seen.
	rateStart time.Time
	rateCur   int64
	ratePrev  int64

	inFlight atomic.Int64
	ready    atomic.Bool
	// pollsWaiting counts the long polls that wait now. pollWakes counts the waits that ended
	// because a hint said work may be due.
	pollsWaiting atomic.Int64
	pollWakes    atomic.Uint64

	// db is set by the server. A nil db leaves out the gauges that come from the database.
	db        *store.DB
	window    time.Duration
	cacheMu   sync.Mutex
	cacheAt   time.Time
	cache     store.Overview
	cacheOK   bool
	collectEr atomic.Uint64
}

// NewMetrics returns an empty set of metrics for a server of the given version.
func NewMetrics(version string) *Metrics {
	return &Metrics{
		version:   version,
		start:     time.Now(),
		requests:  map[[2]string]uint64{},
		durations: map[string]*histogram{},
		hooks:     map[string]uint64{},
		github:    map[string]uint64{},
		tickHist:  newHistogram(tickBuckets),
		rateCur:   -1,
		ratePrev:  -1,
	}
}

// statusClass maps a status code to "2xx", "3xx" and so on.
func statusClass(code int) string {
	if code < 100 || code > 599 {
		return "other"
	}
	return strconv.Itoa(code/100) + "xx"
}

// observeRequest records one finished request. route is the pattern of the route.
func (m *Metrics) observeRequest(route string, code int, d time.Duration) {
	if route == "" {
		route = "unmatched"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[[2]string{route, statusClass(code)}]++
	h := m.durations[route]
	if h == nil {
		h = newHistogram(durationBuckets)
		m.durations[route] = h
	}
	h.observe(d.Seconds())
	if route == "POST "+hookPath+"{key}" {
		m.hooks[hookOutcome(code)]++
	}
}

// hookOutcome names what became of a webhook delivery, from the status the receiver answered.
func hookOutcome(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "accepted"
	case code == http.StatusTooManyRequests:
		return "rate_limited"
	case code >= 400 && code < 500:
		return "rejected"
	default:
		return "error"
	}
}

// ObserveTick records one pass of the reconcile loop.
func (m *Metrics) ObserveTick(d time.Duration, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ticks++
	m.tickHist.observe(d.Seconds())
	m.lastTick = at
}

// ObserveGitHub records one call to the GitHub API. status is the HTTP status, or 0 when the
// call failed before an answer. remaining is the value of X-RateLimit-Remaining, or -1 when
// the answer had none.
func (m *Metrics) ObserveGitHub(status int, remaining int64) {
	outcome := statusClass(status)
	switch {
	case status == 0:
		outcome = "error"
	case status == http.StatusTooManyRequests || (status == http.StatusForbidden && remaining == 0):
		outcome = "rate_limited"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.github[outcome]++
	if remaining < 0 {
		return
	}
	now := time.Now()
	switch {
	case m.rateStart.IsZero():
		m.rateStart = now
	case now.Sub(m.rateStart) >= 2*rateWindow:
		m.ratePrev, m.rateCur, m.rateStart = -1, -1, now
	case now.Sub(m.rateStart) >= rateWindow:
		m.ratePrev, m.rateCur, m.rateStart = m.rateCur, -1, now
	}
	if m.rateCur < 0 || remaining < m.rateCur {
		m.rateCur = remaining
	}
}

// lowestRate returns the lowest remaining rate limit seen in the last two windows, and false
// when none was seen. The caller holds mu.
func (m *Metrics) lowestRate() (int64, bool) {
	cur, prev := m.rateCur, m.ratePrev
	if time.Since(m.rateStart) >= 2*rateWindow {
		return 0, false
	}
	switch {
	case cur < 0 && prev < 0:
		return 0, false
	case cur < 0:
		return prev, true
	case prev < 0:
		return cur, true
	}
	return min(cur, prev), true
}

// pollWaiting records that a long poll starts (1) or stops (-1) waiting. A nil Metrics ignores it.
func (m *Metrics) pollWaiting(delta int64) {
	if m != nil {
		m.pollsWaiting.Add(delta)
	}
}

// pollWoken records a long poll that a hint woke. A nil Metrics ignores it.
func (m *Metrics) pollWoken() {
	if m != nil {
		m.pollWakes.Add(1)
	}
}

// SetReady marks whether the server is ready, for the gauge argus_ready.
func (m *Metrics) SetReady(ready bool) { m.ready.Store(ready) }

// overview returns the counts of the database. It reuses the last answer for a few seconds.
func (m *Metrics) overview(ctx context.Context) (store.Overview, bool) {
	if m.db == nil {
		return store.Overview{}, false
	}
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	// A failure is cached as long as a success, so a database that is down costs one wait of
	// overviewTimeout in ten seconds and not one per scrape.
	if !m.cacheAt.IsZero() && time.Since(m.cacheAt) < overviewCacheTTL {
		return m.cache, m.cacheOK
	}
	ctx, cancel := context.WithTimeout(ctx, overviewTimeout)
	defer cancel()
	o, err := m.db.Overview(ctx, m.window)
	m.cacheAt = time.Now()
	if err != nil {
		m.collectEr.Add(1)
		m.cache, m.cacheOK = store.Overview{}, false
		return store.Overview{}, false
	}
	m.cache, m.cacheOK = o, true
	return o, true
}

// promWriter writes the text format.
type promWriter struct {
	w   *bufio.Writer
	err error
}

func (p *promWriter) printf(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, args...)
	}
}

func (p *promWriter) head(name, typ, help string) {
	p.printf("# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// labels renders name="value" pairs. pairs holds name and value alternately.
func labels(pairs ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pairs[i] + `="` + labelEscaper.Replace(pairs[i+1]) + `"`)
	}
	return b.String()
}

func (p *promWriter) sample(name, lbls string, v any) {
	if lbls == "" {
		p.printf("%s %v\n", name, v)
		return
	}
	p.printf("%s{%s} %v\n", name, lbls, v)
}

func (p *promWriter) histogram(name string, h *histogram, extra ...string) {
	for i, b := range h.buckets {
		p.sample(name+"_bucket", labels(append(append([]string{}, extra...), "le", strconv.FormatFloat(b, 'g', -1, 64))...), h.counts[i])
	}
	p.sample(name+"_bucket", labels(append(append([]string{}, extra...), "le", "+Inf")...), h.count)
	p.sample(name+"_sum", labels(extra...), strconv.FormatFloat(h.sum, 'g', -1, 64))
	p.sample(name+"_count", labels(extra...), h.count)
}

func sortedKeys[K comparable, V any](m map[K]V, less func(a, b K) bool) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return less(keys[i], keys[j]) })
	return keys
}

func lessString(a, b string) bool { return a < b }

// Write writes every metric in the Prometheus text exposition format.
func (m *Metrics) Write(ctx context.Context, w io.Writer) error {
	p := &promWriter{w: bufio.NewWriter(w)}
	over, haveOver := m.overview(ctx)

	p.head("argus_build_info", "gauge", "The version of the server. The value is always 1.")
	p.sample("argus_build_info", labels("version", m.version, "go_version", runtime.Version()), 1)
	p.head("argus_start_time_seconds", "gauge", "Start time of the server as a Unix time.")
	p.sample("argus_start_time_seconds", "", m.start.Unix())
	p.head("argus_ready", "gauge", "1 while the server is ready for traffic, 0 while it starts or shuts down.")
	ready := 0
	if m.ready.Load() {
		ready = 1
	}
	p.sample("argus_ready", "", ready)

	m.mu.Lock()
	p.head("argus_http_requests_total", "counter", "Requests answered, by route pattern and status class.")
	for _, k := range sortedKeys(m.requests, func(a, b [2]string) bool { return a[0] < b[0] || (a[0] == b[0] && a[1] < b[1]) }) {
		p.sample("argus_http_requests_total", labels("route", k[0], "class", k[1]), m.requests[k])
	}
	p.head("argus_http_request_duration_seconds", "histogram", "Time to answer a request, by route pattern.")
	for _, route := range sortedKeys(m.durations, lessString) {
		p.histogram("argus_http_request_duration_seconds", m.durations[route], "route", route)
	}
	p.head("argus_webhook_deliveries_total", "counter", "Webhook deliveries by outcome: accepted, rate_limited, rejected or error.")
	for _, o := range sortedKeys(m.hooks, lessString) {
		p.sample("argus_webhook_deliveries_total", labels("outcome", o), m.hooks[o])
	}
	p.head("argus_ticks_total", "counter", "Passes of the reconcile loop.")
	p.sample("argus_ticks_total", "", m.ticks)
	p.head("argus_tick_duration_seconds", "histogram", "Duration of one pass of the reconcile loop.")
	p.histogram("argus_tick_duration_seconds", m.tickHist)
	p.head("argus_tick_last_completed_timestamp_seconds", "gauge", "Unix time the last pass of the reconcile loop ended. 0 before the first pass.")
	last := int64(0)
	if !m.lastTick.IsZero() {
		last = m.lastTick.Unix()
	}
	p.sample("argus_tick_last_completed_timestamp_seconds", "", last)
	p.head("argus_github_requests_total", "counter", "Calls to the GitHub API by outcome: 2xx, 3xx, 4xx, 5xx, rate_limited or error.")
	for _, o := range sortedKeys(m.github, lessString) {
		p.sample("argus_github_requests_total", labels("outcome", o), m.github[o])
	}
	if low, ok := m.lowestRate(); ok {
		p.head("argus_github_rate_limit_remaining_lowest", "gauge", "Lowest X-RateLimit-Remaining GitHub reported in the last 5 to 10 minutes, over all tokens.")
		p.sample("argus_github_rate_limit_remaining_lowest", "", low)
	}
	m.mu.Unlock()

	p.head("argus_http_requests_in_flight", "gauge", "Requests being served now.")
	p.sample("argus_http_requests_in_flight", "", m.inFlight.Load())

	p.head("argus_long_polls_waiting", "gauge", "Long polls of runners that wait for work now, over all workspaces.")
	p.sample("argus_long_polls_waiting", "", m.pollsWaiting.Load())
	p.head("argus_long_poll_wakes_total", "counter", "Waits of a long poll that ended because a hint said work may be due.")
	p.sample("argus_long_poll_wakes_total", "", m.pollWakes.Load())

	if haveOver {
		p.head("argus_work_items", "gauge", "Open work items by phase. Done, cancelled and deleted items are not counted.")
		for _, phase := range sortedKeys(over.OpenItems, lessString) {
			p.sample("argus_work_items", labels("phase", phase), over.OpenItems[phase])
		}
		p.head("argus_queue_depth", "gauge", "Work items in the phase ready that are not paused and wait for a device.")
		p.sample("argus_queue_depth", "", over.Queue)
		p.head("argus_devices_online", "gauge", "Devices seen within the online window of 90 seconds.")
		p.sample("argus_devices_online", "", over.DevicesOnline)
		p.head("argus_devices", "gauge", "Devices that are neither revoked nor removed.")
		p.sample("argus_devices", "", over.DevicesTotal)
		p.head("argus_runs", "gauge", "Rows of the run table by step type and status. Running is a run in progress, any other status is an ended run. The value drops when a work item is deleted.")
		runs := over.Runs
		sort.Slice(runs, func(i, j int) bool {
			return runs[i].StepType < runs[j].StepType || (runs[i].StepType == runs[j].StepType && runs[i].Status < runs[j].Status)
		})
		for _, r := range runs {
			p.sample("argus_runs", labels("step_type", r.StepType, "status", r.Status), r.Count)
		}
	}
	if m.db != nil {
		stale := 1
		if haveOver {
			stale = 0
		}
		p.head("argus_overview_stale", "gauge", "1 when the counts from the database could not be read and the gauges argus_work_items, argus_queue_depth, argus_devices_online, argus_devices and argus_runs are left out, otherwise 0.")
		p.sample("argus_overview_stale", "", stale)
	}
	p.head("argus_metrics_collect_errors_total", "counter", "Scrapes in which the counts could not be read from the database.")
	p.sample("argus_metrics_collect_errors_total", "", m.collectEr.Load())

	if m.db != nil {
		m.writePool(p, m.db.PoolStat())
	}
	p.head("argus_go_goroutines", "gauge", "Number of goroutines.")
	p.sample("argus_go_goroutines", "", runtime.NumGoroutine())
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	p.head("argus_go_memstats_alloc_bytes", "gauge", "Bytes of allocated heap objects in use.")
	p.sample("argus_go_memstats_alloc_bytes", "", ms.Alloc)

	if p.err == nil {
		p.err = p.w.Flush()
	}
	return p.err
}

func (m *Metrics) writePool(p *promWriter, s *pgxpool.Stat) {
	p.head("argus_db_pool_connections", "gauge", "Connections of the database pool by state: acquired, idle, total and max.")
	p.sample("argus_db_pool_connections", labels("state", "acquired"), s.AcquiredConns())
	p.sample("argus_db_pool_connections", labels("state", "idle"), s.IdleConns())
	p.sample("argus_db_pool_connections", labels("state", "total"), s.TotalConns())
	p.sample("argus_db_pool_connections", labels("state", "max"), s.MaxConns())
	p.head("argus_db_pool_acquires_total", "counter", "Connections acquired from the pool.")
	p.sample("argus_db_pool_acquires_total", "", s.AcquireCount())
	p.head("argus_db_pool_empty_acquires_total", "counter", "Acquires that had to wait because no connection was idle.")
	p.sample("argus_db_pool_empty_acquires_total", "", s.EmptyAcquireCount())
	p.head("argus_db_pool_acquire_wait_seconds_total", "counter", "Total time spent waiting to acquire a connection.")
	p.sample("argus_db_pool_acquire_wait_seconds_total", "", strconv.FormatFloat(s.AcquireDuration().Seconds(), 'g', -1, 64))
}

// MetricsHandler serves the metrics in the Prometheus text format. It has no authentication:
// serve it on an address that only the monitoring can reach, see ARGUS_METRICS_LISTEN.
func (m *Metrics) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		_ = m.Write(r.Context(), w)
	})
}

// MetricsMux returns the handler of the metrics listener: /metrics and nothing else.
func (m *Metrics) MetricsMux() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", m.MetricsHandler())
	return mux
}
