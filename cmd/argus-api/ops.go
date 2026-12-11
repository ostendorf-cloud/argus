package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/server"
)

// healthcheckTimeout bounds the call of the healthcheck command.
const healthcheckTimeout = 4 * time.Second

// meter counts the calls of an HTTP client in the metrics: the status of each answer and
// the rate limit GitHub reports. It reads the status and one header, never a body or a URL.
type meter struct {
	base http.RoundTripper
	m    *server.Metrics
}

func (t meter) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		t.m.ObserveGitHub(0, -1)
		return nil, err
	}
	remaining := int64(-1)
	if v := resp.Header.Get("X-RateLimit-Remaining"); v != "" {
		if n, perr := strconv.ParseInt(v, 10, 64); perr == nil && n >= 0 {
			remaining = n
		}
	}
	t.m.ObserveGitHub(resp.StatusCode, remaining)
	return resp, nil
}

// meteredGitHubClient is githubHTTPClient that counts its calls in m.
func meteredGitHubClient(m *server.Metrics) *http.Client {
	c := githubHTTPClient()
	c.Transport = meter{base: http.DefaultTransport, m: m}
	return c
}

// healthcheckURL is the readiness URL of the server listening on listen. An empty host or a
// wildcard address is reached through the loopback address.
func healthcheckURL(listen string) (string, error) {
	if listen == "" {
		listen = ":8080"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("ARGUS_LISTEN %q: %w", listen, err)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz", nil
}

// healthcheck asks the readiness route of the local server. The image has no shell and no
// curl, so a container health check runs this command: argus-api healthcheck.
func healthcheck(getenv func(string) string) error {
	target, err := healthcheckURL(getenv("ARGUS_LISTEN"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), healthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.New("not ready: " + strings.TrimSpace(resp.Status))
	}
	return nil
}
