package server

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/logging"
)

// RequestIDHeader carries the id of a request. An ingress may set it, the server sets it
// on every answer.
const RequestIDHeader = "X-Request-Id"

// hstsValue is sent when HSTS is on: one year, no subdomains.
const hstsValue = "max-age=31536000"

// routeSlot lets a handler below a copy of the request report the route pattern it matched,
// as a nested mux sets the pattern on the copy only.
type routeSlot struct {
	mu      sync.Mutex
	pattern string
	// long is set by a request that waits on purpose, a long poll. It gets its own route label,
	// and it is not counted as in flight, so neither the duration histogram of the other
	// routes nor the slow request view mistakes the wait for a slow answer.
	long bool
}

// longPollSuffix is added to the route of a long poll in the metrics and the access log.
const longPollSuffix = " (long poll)"

// markLongPoll tells the middleware that this request waits on purpose.
func (s *Server) markLongPoll(r *http.Request) {
	slot, _ := r.Context().Value(routeSlotKey{}).(*routeSlot)
	if slot == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if !slot.long {
		slot.long = true
		s.metrics.inFlight.Add(-1)
	}
}

type routeSlotKey struct{}

func contextWithSlot(ctx context.Context, slot *routeSlot) context.Context {
	return context.WithValue(ctx, routeSlotKey{}, slot)
}

// reportRoute stores the pattern of the route that served r. The owner routes use it, because
// the top level pattern of all of them is the same prefix.
func reportRoute(r *http.Request) {
	slot, _ := r.Context().Value(routeSlotKey{}).(*routeSlot)
	if slot == nil || r.Pattern == "" {
		return
	}
	slot.mu.Lock()
	slot.pattern = r.Pattern
	slot.mu.Unlock()
}

// statusWriter notes the status of an answer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// middleware wraps the routes of the server. It gives every request an id, sets the response
// headers of an API behind an ingress, counts the request and writes one access log line.
//
// The id comes from X-Request-Id when it is valid, otherwise the server makes one. It goes
// into the context, into every log line of the request and into the answer.
//
// The access log holds the method, the route pattern, the status, the duration and the id.
// It holds no path and no query: a path carries the key of a webhook, a query carries the
// code of a login.
func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := r.Header.Get(RequestIDHeader)
		if !logging.ValidRequestID(id) {
			id = logging.NewRequestID()
		}
		slot := &routeSlot{}
		ctx := logging.WithRequestID(r.Context(), id)
		ctx = contextWithSlot(ctx, slot)
		r = r.WithContext(ctx)

		h := w.Header()
		h.Set(RequestIDHeader, id)
		h.Set("X-Content-Type-Options", "nosniff")
		// Every answer is JSON, a redirect or empty. None of them needs a script, a style or a frame.
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		// A handler that knows better overrides this. The answers of the API and the runner
		// protocol depend on the session or the device signature, so no cache keeps them.
		h.Set("Cache-Control", "no-store")
		if r.TLS != nil || s.cfg.HSTS {
			h.Set("Strict-Transport-Security", hstsValue)
		}

		sw := &statusWriter{ResponseWriter: w}
		s.metrics.inFlight.Add(1)
		defer func() {
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			route := r.Pattern
			slot.mu.Lock()
			if slot.pattern != "" {
				route = slot.pattern
			}
			long := slot.long
			slot.mu.Unlock()
			if !long {
				s.metrics.inFlight.Add(-1)
			}
			if route == "" {
				route = "unmatched"
			}
			if long {
				route += longPollSuffix
			}
			elapsed := time.Since(start)
			s.metrics.observeRequest(route, status, elapsed)
			if route == "GET /healthz" {
				return
			}
			level := slog.LevelInfo
			if status >= 500 {
				level = slog.LevelError
			}
			attrs := []slog.Attr{slog.String("method", r.Method), slog.String("route", route),
				slog.Int("status", status), slog.Duration("duration", elapsed)}
			if long {
				attrs = append(attrs, slog.Bool("long_poll", true))
			}
			s.log.LogAttrs(ctx, level, "request", attrs...)
		}()
		next.ServeHTTP(sw, r)
	})
}
