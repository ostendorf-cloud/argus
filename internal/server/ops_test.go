package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/logging"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// opsServer is a Server with what the middleware and the loop need and no database.
func opsServer(t *testing.T, cfg Config) (*Server, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	log, err := logging.New(&buf, func(string) string { return "" }, logging.JSON)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{cfg: cfg, log: log, now: time.Now, metrics: NewMetrics("test")}, &buf
}

func TestGateHealthAndReadiness(t *testing.T) {
	g := NewGate(NewMetrics("test"))
	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	// Starting, as while the migrations run: alive, not ready, nothing else served.
	if code, body := get("/healthz"); code != 200 || body != "ok" {
		t.Fatalf("healthz while starting = %d %q", code, body)
	}
	if code, body := get("/readyz"); code != 503 || body != "starting" {
		t.Fatalf("readyz while starting = %d %q", code, body)
	}
	if code, _ := get("/api/v1/config"); code != 503 {
		t.Fatalf("api while starting = %d, want 503", code)
	}

	var pingErr atomic.Pointer[error]
	g.Serve(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }),
		func(context.Context) error {
			if e := pingErr.Load(); e != nil {
				return *e
			}
			return nil
		})
	if code, body := get("/readyz"); code != 200 || body != "ready" {
		t.Fatalf("readyz when ready = %d %q", code, body)
	}
	if code, _ := get("/anything"); code != 204 {
		t.Fatalf("a normal route = %d, want the handler", code)
	}
	// The database fails: not ready, and the body says nothing more. Liveness is unchanged.
	e := errors.New("connection refused to 10.0.0.1")
	pingErr.Store(&e)
	code, body := get("/readyz")
	if code != 503 || body != "not ready" {
		t.Fatalf("readyz with a dead database = %d %q", code, body)
	}
	if code, _ := get("/healthz"); code != 200 {
		t.Fatalf("healthz with a dead database = %d, liveness must not touch the database", code)
	}
	// Shutdown: not ready even though the database is fine, and the server keeps serving.
	pingErr.Store(nil)
	g.Drain()
	if code, body := get("/readyz"); code != 503 || body != "shutting down" {
		t.Fatalf("readyz while draining = %d %q", code, body)
	}
	if code, _ := get("/anything"); code != 204 {
		t.Fatalf("a normal route while draining = %d, want it served", code)
	}
}

func TestGateAnswersCarryTheSecurityHeadersAndAnID(t *testing.T) {
	g := NewGate(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	req.Header.Set(RequestIDHeader, "from-ingress")
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != 503 || rec.Header().Get(RequestIDHeader) != "from-ingress" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("503 of the gate: %d %v", rec.Code, rec.Header())
	}
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if len(rec.Header().Get(RequestIDHeader)) != 16 {
		t.Errorf("no made request id on /healthz: %v", rec.Header())
	}
}

func TestMetricsCachesAFailedOverview(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	m := NewMetrics("test")
	m.db = store.NewDB(pool)
	m.window = time.Minute
	var out bytes.Buffer
	for i := 0; i < 3; i++ {
		out.Reset()
		if err := m.Write(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.collectEr.Load(); n != 1 {
		t.Errorf("the database was asked %d times in three scrapes, want 1", n)
	}
	text := out.String()
	if !strings.Contains(text, "argus_overview_stale 1") || strings.Contains(text, "# TYPE argus_queue_depth") {
		t.Errorf("stale gauge or leftover gauges wrong:\n%s", text)
	}
}

func TestReadyzGivesUpOnASlowDatabase(t *testing.T) {
	g := NewGate(nil)
	g.Serve(http.NotFoundHandler(), func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	start := time.Now()
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != 503 {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if took := time.Since(start); took > readyTimeout+time.Second {
		t.Fatalf("the check took %v, want about %v", took, readyTimeout)
	}
}

func TestMiddlewareRequestIDAndHeaders(t *testing.T) {
	s, logs := opsServer(t, Config{})
	var seen string
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = w.Header().Get(RequestIDHeader)
		w.WriteHeader(http.StatusCreated)
	}))

	// An id from the ingress is kept.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/x?code=secretcode", nil)
	req.Header.Set(RequestIDHeader, "ingress-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get(RequestIDHeader); got != "ingress-123" || seen != got {
		t.Fatalf("response id = %q, handler saw %q", got, seen)
	}
	for name, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'; base-uri 'none'",
		"Cache-Control":           "no-store",
		"Referrer-Policy":         "no-referrer",
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS sent for a plain request without the setting")
	}
	line := logs.String()
	if !strings.Contains(line, `"request_id":"ingress-123"`) || !strings.Contains(line, `"status":201`) {
		t.Errorf("access log line lacks the id or the status: %s", line)
	}
	if strings.Contains(line, "secretcode") || strings.Contains(line, "/api/v1/x") {
		t.Errorf("access log holds the path or the query: %s", line)
	}

	// A bad id is replaced, a missing one is made.
	for _, bad := range []string{"", "has space", "new\nline", strings.Repeat("a", 65)} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if bad != "" {
			req.Header.Set(RequestIDHeader, bad)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		got := rec.Header().Get(RequestIDHeader)
		if got == bad || len(got) != 16 {
			t.Errorf("id for %q = %q, want a made 16 character id", bad, got)
		}
	}
}

func TestMiddlewareHSTSOnlyOverTLSOrByConfig(t *testing.T) {
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	s, _ := opsServer(t, Config{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	s.middleware(ok).ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS follows X-Forwarded-Proto, it must not")
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "https://example.test/", nil) // sets r.TLS
	s.middleware(ok).ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("no HSTS over TLS")
	}
	s, _ = opsServer(t, Config{HSTS: true})
	rec = httptest.NewRecorder()
	s.middleware(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("no HSTS with the setting")
	}
}

func TestMiddlewareKeepsTheCacheHeaderOfAHandler(t *testing.T) {
	s, _ := opsServer(t, Config{})
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, the handler value must win", got)
	}
}

func TestMetricsByRouteAndClass(t *testing.T) {
	s, _ := opsServer(t, Config{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /things/{id}", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("POST "+hookPath+"{key}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	h := s.middleware(mux)
	for _, target := range []string{"/things/1", "/things/2"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, hookPath+"super-secret-key", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nowhere", nil))

	var out bytes.Buffer
	if err := s.metrics.Write(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		`argus_http_requests_total{route="GET /things/{id}",class="2xx"} 2`,
		`argus_webhook_deliveries_total{outcome="rate_limited"} 1`,
		`argus_http_request_duration_seconds_count{route="GET /things/{id}"} 2`,
		`argus_http_request_duration_seconds_bucket{route="GET /things/{id}",le="+Inf"} 2`,
		`argus_ready 0`,
		"# TYPE argus_http_request_duration_seconds histogram",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	if strings.Contains(text, "super-secret-key") || strings.Contains(text, "/things/1") {
		t.Error("a path or a key reached a label")
	}
}

func TestGitHubMetricsAndLowestRate(t *testing.T) {
	m := NewMetrics("test")
	m.ObserveGitHub(200, 4000)
	m.ObserveGitHub(200, 3500)
	m.ObserveGitHub(403, 0)
	m.ObserveGitHub(404, -1)
	m.ObserveGitHub(0, -1)
	var out bytes.Buffer
	if err := m.Write(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`argus_github_requests_total{outcome="2xx"} 2`,
		`argus_github_requests_total{outcome="4xx"} 1`,
		`argus_github_requests_total{outcome="rate_limited"} 1`,
		`argus_github_requests_total{outcome="error"} 1`,
		"argus_github_rate_limit_remaining_lowest 0",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics lack %q\n%s", want, out.String())
		}
	}
}

func TestMetricsHandlerFormat(t *testing.T) {
	m := NewMetrics("1.2.3")
	m.ObserveTick(2*time.Second, time.Unix(1700000000, 0))
	rec := httptest.NewRecorder()
	m.MetricsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	for _, want := range []string{
		`argus_build_info{version="1.2.3"`,
		"argus_ticks_total 1",
		`argus_tick_duration_seconds_bucket{le="2.5"} 1`,
		"argus_tick_last_completed_timestamp_seconds 1700000000",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	// The metrics listener serves /metrics only.
	rec = httptest.NewRecorder()
	m.MetricsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if rec.Code != 404 {
		t.Errorf("other path on the metrics listener = %d, want 404", rec.Code)
	}
}

func TestRunUntilLetsThePassFinish(t *testing.T) {
	s, _ := opsServer(t, Config{Tick: 5 * time.Millisecond})
	started := make(chan struct{})
	var finished atomic.Bool
	tick := func(ctx context.Context) {
		close(started)
		select {
		case <-time.After(150 * time.Millisecond):
			finished.Store(true)
		case <-ctx.Done():
		}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.runUntil(stop, 5*time.Second, tick); err != nil {
			t.Errorf("runUntil = %v", err)
		}
	}()
	<-started
	close(stop)
	<-done
	if !finished.Load() {
		t.Fatal("the pass was cut although the grace period was long")
	}
}

func TestRunUntilGivesUpOnAPassThatIgnoresItsContext(t *testing.T) {
	s, _ := opsServer(t, Config{Tick: 5 * time.Millisecond})
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	tick := func(context.Context) {
		close(started)
		<-release
	}
	stop := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- s.runUntil(stop, 50*time.Millisecond, tick) }()
	<-started
	close(stop)
	select {
	case err := <-result:
		if !errors.Is(err, ErrTickStuck) {
			t.Fatalf("runUntil = %v, want ErrTickStuck", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the loop waits for a stuck pass without a bound")
	}
}

func TestRunUntilStartsNoPassAfterStop(t *testing.T) {
	s, _ := opsServer(t, Config{Tick: time.Millisecond})
	stop := make(chan struct{})
	close(stop)
	var runs atomic.Int32
	for i := 0; i < 50; i++ {
		if err := s.runUntil(stop, time.Second, func(context.Context) { runs.Add(1) }); err != nil {
			t.Fatal(err)
		}
	}
	if n := runs.Load(); n != 0 {
		t.Fatalf("%d passes started after stop", n)
	}
}

func TestRunUntilCancelsAPassAfterTheGrace(t *testing.T) {
	s, _ := opsServer(t, Config{Tick: 5 * time.Millisecond})
	started := make(chan struct{})
	var cancelled atomic.Bool
	tick := func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		cancelled.Store(true)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.runUntil(stop, 50*time.Millisecond, tick); err != nil {
			t.Errorf("runUntil = %v", err)
		}
	}()
	<-started
	close(stop)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not end")
	}
	if !cancelled.Load() {
		t.Fatal("the pass was not cancelled after the grace period")
	}
}
