package server

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/logging"
)

// readyTimeout bounds the database check of /readyz.
const readyTimeout = 2 * time.Second

// Gate is the handler the listener serves for the whole life of the process. It answers the
// health routes itself, so the process can listen before the migrations have run and keep
// answering while it shuts down.
//
//	GET /healthz   liveness: 200 while the process runs. It never touches the database.
//	GET /readyz    readiness: 200 when the server serves and the database answers within
//	               2 seconds, otherwise 503. It is 503 while the migrations run and from the
//	               moment a shutdown starts.
//
// Both answer a status word and nothing else, and need no authentication. Every other path
// answers 503 until the server is set with Serve.
type Gate struct {
	handler  atomic.Pointer[http.Handler]
	ping     atomic.Pointer[func(context.Context) error]
	draining atomic.Bool
	metrics  *Metrics
}

// NewGate returns a gate in the state starting. m may be nil.
func NewGate(m *Metrics) *Gate { return &Gate{metrics: m} }

// Serve hands every request that is not a health route to h and uses ping as the database
// check of /readyz. From now on the gate is ready.
func (g *Gate) Serve(h http.Handler, ping func(context.Context) error) {
	g.ping.Store(&ping)
	g.handler.Store(&h)
	if g.metrics != nil {
		g.metrics.SetReady(!g.draining.Load())
	}
}

// Drain makes /readyz answer 503. The server keeps serving. Call it when the shutdown starts,
// so the load balancer stops sending new requests.
func (g *Gate) Drain() {
	g.draining.Store(true)
	if g.metrics != nil {
		g.metrics.SetReady(false)
	}
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch r.URL.Path {
		case "/healthz":
			statusAnswer(w, r, http.StatusOK, "ok")
			return
		case "/readyz":
			g.readyz(w, r)
			return
		}
	}
	h := g.handler.Load()
	if h == nil {
		w.Header().Set("Retry-After", "5")
		statusAnswer(w, r, http.StatusServiceUnavailable, "starting")
		return
	}
	(*h).ServeHTTP(w, r)
}

func (g *Gate) readyz(w http.ResponseWriter, r *http.Request) {
	switch {
	case g.draining.Load():
		statusAnswer(w, r, http.StatusServiceUnavailable, "shutting down")
		return
	case g.handler.Load() == nil:
		statusAnswer(w, r, http.StatusServiceUnavailable, "starting")
		return
	}
	ping := g.ping.Load()
	if ping != nil && *ping != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := (*ping)(ctx); err != nil {
			statusAnswer(w, r, http.StatusServiceUnavailable, "not ready")
			return
		}
	}
	statusAnswer(w, r, http.StatusOK, "ready")
}

// statusAnswer writes the status word. It is the only body of a health route and of the 503
// before the server is set. It carries the headers the middleware sets on every other answer.
func statusAnswer(w http.ResponseWriter, r *http.Request, code int, word string) {
	id := r.Header.Get(RequestIDHeader)
	if !logging.ValidRequestID(id) {
		id = logging.NewRequestID()
	}
	w.Header().Set(RequestIDHeader, id)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(word + "\n"))
}
