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
	// maxResponseBytes bounds one response. A poll response carries a whole brief.
	maxResponseBytes = 16 << 20
)

// statusError is an answer of the server with a status that is not 2xx.
type statusError struct {
	Code int
	Text string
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
}

func newClient(base, deviceID string, key ed25519.PrivateKey) *client {
	return &client{
		base:     strings.TrimRight(base, "/"),
		deviceID: deviceID,
		key:      key,
		http:     &http.Client{Timeout: httpTimeout},
	}
}

// post sends in as JSON and decodes the answer into out. Both may be nil.
func (c *client) post(ctx context.Context, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != nil {
		api.Sign(req, c.deviceID, c.key, body, time.Now())
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = shorten(strings.TrimSpace(string(data)), 200)
		}
		return &statusError{Code: resp.StatusCode, Text: e.Error}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// CollectInventory describes the device. A tool that is not found leaves its version empty.
func CollectInventory(ctx context.Context, version, claudePath, stateDir string) api.Inventory {
	inv := api.Inventory{
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		CPUCores:      runtime.NumCPU(),
		RunnerVersion: version,
		Checks:        Doctor(ctx, claudePath, stateDir),
	}
	// An empty key tells the server that the device has none.
	inv.SigningKey, _ = SigningKey(stateDir)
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
