package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/server"
)

// A request that is running when the shutdown starts completes, /readyz fails from the start
// of the shutdown, and the shutdown returns nil, which is exit code zero.
func TestShutdownLetsARequestInFlightComplete(t *testing.T) {
	gate := server.NewGate(nil)
	inHandler := make(chan struct{})
	release := make(chan struct{})
	gate.Serve(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inHandler)
		<-release
		_, _ = w.Write([]byte("finished"))
	}), func(context.Context) error { return nil })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: gate}
	go func() { _ = srv.Serve(ln) }()
	base := "http://" + ln.Addr().String()

	type result struct {
		body string
		code int
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get(base + "/slow")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		got <- result{body: string(b), code: resp.StatusCode, err: err}
	}()
	<-inHandler

	stopLoop := make(chan struct{})
	loopDone := make(chan error, 1)
	go func() { <-stopLoop; loopDone <- nil }()
	cfg := config{shutdownDelay: time.Second, shutdownTimeout: 10 * time.Second}
	waited := false
	shutdownErr := make(chan error, 1)
	go func() {
		shutdownErr <- shutdown(slog.New(slog.DiscardHandler), cfg, gate, srv, nil, stopLoop, loopDone, func() { waited = true })
	}()

	// During the delay the server is not ready but still serves. Poll until /readyz says so.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get(base + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusServiceUnavailable {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("readyz did not turn 503 (last error %v)", err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// After the delay the listener closes while the request in flight is still held.
	for {
		c, err := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond)
		if err != nil {
			break
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the server still accepts connections")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	r := <-got
	if r.err != nil || r.code != 200 || r.body != "finished" {
		t.Fatalf("the request in flight = %+v, want it to complete", r)
	}
	select {
	case err := <-shutdownErr:
		if err != nil {
			t.Fatalf("shutdown = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return")
	}
	if !waited {
		t.Error("shutdown did not wait for the background work")
	}
}

func TestShutdownFailsWhenTheLoopIsStuck(t *testing.T) {
	gate := server.NewGate(nil)
	gate.Serve(http.NotFoundHandler(), func(context.Context) error { return nil })
	stopLoop := make(chan struct{})
	loopDone := make(chan error, 1)
	loopDone <- server.ErrTickStuck
	cfg := config{shutdownTimeout: time.Second}
	err := shutdown(slog.New(slog.DiscardHandler), cfg, gate, &http.Server{Handler: gate}, nil, stopLoop, loopDone, func() {})
	if !errors.Is(err, server.ErrTickStuck) {
		t.Fatalf("shutdown = %v, want ErrTickStuck", err)
	}
}

func TestHealthcheckURL(t *testing.T) {
	for listen, want := range map[string]string{
		"":               "http://127.0.0.1:8080/readyz",
		":9000":          "http://127.0.0.1:9000/readyz",
		"0.0.0.0:8080":   "http://127.0.0.1:8080/readyz",
		"[::]:8080":      "http://127.0.0.1:8080/readyz",
		"10.1.2.3:8080":  "http://10.1.2.3:8080/readyz",
		"localhost:7000": "http://localhost:7000/readyz",
	} {
		got, err := healthcheckURL(listen)
		if err != nil || got != want {
			t.Errorf("healthcheckURL(%q) = %q, %v, want %q", listen, got, err, want)
		}
	}
	if _, err := healthcheckURL("no-port"); err == nil {
		t.Error("an address without a port must fail")
	}
}

func TestLoadConfigOperationVariables(t *testing.T) {
	base := map[string]string{"ARGUS_DATABASE_URL": "postgres://x", "ARGUS_PUBLIC_URL": "https://a.example",
		"ARGUS_TOKEN_KEY": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "ARGUS_OWNER_TOKEN": "0123456789012345678901234567890123456789"}
	with := func(extra map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := extra[k]; ok {
				return v
			}
			return base[k]
		}
	}
	c, err := loadConfig(with(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.metricsListen != "" || c.shutdownDelay != 3*time.Second || c.shutdownTimeout != 20*time.Second || c.server.HSTS {
		t.Errorf("defaults wrong: %+v", c)
	}
	c, err = loadConfig(with(map[string]string{"ARGUS_METRICS_LISTEN": ":9090", "ARGUS_SHUTDOWN_DELAY": "0s", "ARGUS_SHUTDOWN_TIMEOUT": "40s", "ARGUS_HSTS": "true"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.metricsListen != ":9090" || c.shutdownDelay != 0 || c.shutdownTimeout != 40*time.Second || !c.server.HSTS {
		t.Errorf("values not read: %+v", c)
	}
	for _, bad := range []map[string]string{
		{"ARGUS_METRICS_LISTEN": ":8080"},
		{"ARGUS_SHUTDOWN_DELAY": "-1s"},
		{"ARGUS_SHUTDOWN_TIMEOUT": "0s"},
		{"ARGUS_HSTS": "maybe"},
	} {
		if _, err := loadConfig(with(bad)); err == nil {
			t.Errorf("%v must fail", bad)
		}
	}
}
