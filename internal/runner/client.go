package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const (
	httpTimeout = 30 * time.Second
	// longPollTimeout is the client timeout of a poll. The server holds a long poll for 25
	// seconds and ends the whole request after 35 seconds at the latest, so this leaves a
	// margin of 5 seconds for the answer and the network. The value lives in api.
	longPollTimeout = api.PollClientTimeout
	// maxResponseBytes bounds one response. A poll response carries a whole brief.
	maxResponseBytes = 16 << 20
)

// statusError is an answer of the server with a status that is not 2xx.
type statusError struct {
	Code int
	Text string
	// Body is the raw answer, for an error that carries more than a text.
	Body []byte
}

func (e *statusError) Error() string {
	text := fmt.Sprintf("server answered %d: %s", e.Code, e.Text)
	if e.Code == http.StatusUnauthorized && api.IsClockSkew(e.Text) {
		text += ". " + clockSkewHint
	}
	return text
}

// clockSkewHint explains a rejected signature time to the person who reads the log.
const clockSkewHint = "The clocks of the device and the server differ. Check both. A server in a container VM " +
	"(podman machine, Docker Desktop) often lags after the host slept: restart the VM"

// isStatus reports whether err is an answer of the server with this status.
func isStatus(err error, code int) bool {
	var se *statusError
	return errors.As(err, &se) && se.Code == code
}

// client speaks the runner protocol. Without a key it sends unsigned requests, for enrol.
type client struct {
	base     string
	deviceID string
	key      ed25519.PrivateKey
	http     *http.Client
	// longHTTP serves the poll, which the server may hold for its long poll bound.
	longHTTP *http.Client
}

func newClient(base, deviceID string, key ed25519.PrivateKey) *client {
	return &client{
		base:     strings.TrimRight(base, "/"),
		deviceID: deviceID,
		key:      key,
		http:     &http.Client{Timeout: httpTimeout, CheckRedirect: refuseRedirect},
		longHTTP: &http.Client{Timeout: longPollTimeout, CheckRedirect: refuseRedirect, Transport: pollTransport()},
	}
}

// post sends in as JSON and decodes the answer into out. Both may be nil.
func (c *client) post(ctx context.Context, path string, in, out any) error {
	data, err := c.postBytes(ctx, path, in, maxResponseBytes)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// postBytes sends in as JSON and returns the answer as it is. It reads at most limit bytes of a
// successful answer and fails when the server sends more.
func (c *client) postBytes(ctx context.Context, path string, in any, limit int64) ([]byte, error) {
	return c.postVia(ctx, c.http, path, in, limit)
}

// postLong is post for a poll that the server may hold. Its client waits longer than the
// bound of the server. The other requests, heartbeats among them, use their own client and
// connections and never wait behind a poll.
func (c *client) postLong(ctx context.Context, path string, in, out any) error {
	data, err := c.postVia(ctx, c.longHTTP, path, in, maxResponseBytes)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (c *client) postVia(ctx context.Context, hc *http.Client, path string, in any, limit int64) ([]byte, error) {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != nil {
		api.Sign(req, c.deviceID, c.key, body, time.Now())
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode <= 399 {
		return nil, redirectError(resp)
	}
	ok := resp.StatusCode >= 200 && resp.StatusCode <= 299
	read := limit
	if !ok {
		// An error text is short. Keep what a poll refusal needs, no more.
		read = min(limit, 1<<20)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, read+1))
	if err != nil {
		return nil, err
	}
	if ok && int64(len(data)) > limit {
		return nil, fmt.Errorf("the answer of the server is larger than %d bytes", limit)
	}
	if !ok {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = shorten(strings.TrimSpace(string(data)), 200)
		}
		return nil, &statusError{Code: resp.StatusCode, Text: e.Error, Body: data}
	}
	return data, nil
}

// pollTransport is a transport of its own for the poll, so a held poll never takes a
// connection of the pool that the heartbeats and the finish of a run use.
func pollTransport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return nil
}

// protocolRefusal returns the structured refusal of a poll, or false for any other error.
func protocolRefusal(err error) (api.ProtocolRefusal, bool) {
	var se *statusError
	var ref api.ProtocolRefusal
	if !errors.As(err, &se) || se.Code != http.StatusUpgradeRequired || json.Unmarshal(se.Body, &ref) != nil {
		return ref, false
	}
	return ref, ref.Reason == api.ProtocolRunnerTooOld || ref.Reason == api.ProtocolServerTooOld
}

// deviceRevokedText is how the server answers every signed call of a revoked device, with 403.
// The server sets it in internal/server/runner.go.
const deviceRevokedText = "device is revoked"

// isRevoked reports whether the server answered that the device is revoked.
func isRevoked(err error) bool {
	var se *statusError
	return errors.As(err, &se) && se.Code == http.StatusForbidden && se.Text == deviceRevokedText
}

// revokedAdvice is the one line the runner logs when the server revoked the device.
func revokedAdvice(server string) string {
	return "the server revoked this device and refuses it. To enrol it again, run: " +
		EnrolAgainCommand(server) + " and then restart the runner. Pass the token from the web app as --token or in $ARGUS_ENROL_TOKEN"
}

// protocolAdvice is the one line the runner logs when the server refuses its protocol.
func protocolAdvice(ref api.ProtocolRefusal) string {
	what := "update the runner: install the release that matches the server and restart it"
	if ref.Reason == api.ProtocolServerTooOld {
		what = "update the server to a release that serves protocol " + fmt.Sprint(ref.RunnerProtocol) + ", or install an older runner"
	}
	return fmt.Sprintf("server refuses this runner: runner protocol %d, server %s serves %d to %d. To fix it, %s. See the Versions page of the documentation",
		ref.RunnerProtocol, orUnknown(ref.ServerVersion), ref.MinRunnerProtocol, ref.ServerProtocol, what)
}

func orUnknown(s string) string {
	if s == "" {
		return "(version unknown)"
	}
	return s
}

// serverVersion asks the server which protocols it serves. The route is unsigned.
func (c *client) serverVersion(ctx context.Context) (api.ServerVersion, error) {
	var v api.ServerVersion
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/runner/v1/version", nil)
	if err != nil {
		return v, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return v, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode <= 399 {
		return v, redirectError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return v, err
	}
	if resp.StatusCode != http.StatusOK {
		return v, &statusError{Code: resp.StatusCode, Text: shorten(strings.TrimSpace(string(data)), 200)}
	}
	return v, json.Unmarshal(data, &v)
}

// CollectInventory describes the device. A tool that is not found leaves its version empty.
func CollectInventory(ctx context.Context, version, claudePath, stateDir string) api.Inventory {
	inv := api.Inventory{
		Protocol:      api.ProtocolVersion,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		CPUCores:      runtime.NumCPU(),
		RunnerVersion: version,
		Checks:        Doctor(ctx, claudePath, stateDir),
	}
	// An empty key tells the server that the device has none.
	// SigningKey stays the first key for servers of protocol 1.
	if keys, err := SigningKeys(stateDir); err == nil {
		for _, k := range keys {
			// A key without comment is what the server stores and compares.
			inv.SigningKeys = append(inv.SigningKeys, strings.Join(strings.Fields(k.Pub)[:2], " "))
		}
		inv.SigningKey = keys[0].Pub
	}
	for _, c := range inv.Checks {
		switch c.ID {
		case "git":
			inv.GitVersion = c.Version
		case "claude":
			inv.ClaudeVersion = c.Version
		case "mise":
			inv.MiseVersion = c.Version
		}
	}
	return inv
}

// toolVersion is the first line of `<bin> --version`, or empty.
func toolVersion(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	// A child that keeps the output open must not hold the check past its timeout.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

// shorten keeps the end of s, at most limit characters. The end of an error output says most.
func shorten(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return "..." + string(r[len(r)-limit+3:])
}
