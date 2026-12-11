// Package runner connects a device to the Argus server: it enrols the device, polls for
// jobs, runs each job as one session in a git worktree and reports the outcome.
package runner

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

const (
	configFile = "config.json"
	keyFile    = "device.key"
)

// Config is config.json in the state directory.
type Config struct {
	ServerURL string `json:"server_url"`
	DeviceID  string `json:"device_id"`
	Slots     int    `json:"slots"`
}

// StateDir is $ARGUS_HOME, or "argus" in the configuration directory of the user.
func StateDir() (string, error) {
	if dir := os.Getenv("ARGUS_HOME"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the state directory, set ARGUS_HOME: %w", err)
	}
	return filepath.Join(base, "argus"), nil
}

// LoadState reads the enrolment of the device.
func LoadState(dir string) (Config, ed25519.PrivateKey, error) {
	var cfg Config
	b, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		return cfg, nil, fmt.Errorf("device is not enrolled: %w", err)
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, nil, fmt.Errorf("%s: %w", configFile, err)
	}
	if cfg.ServerURL == "" || cfg.DeviceID == "" {
		return cfg, nil, fmt.Errorf("%s: server_url or device_id is missing", configFile)
	}
	if err := CheckServerURL(cfg.ServerURL); err != nil {
		return cfg, nil, fmt.Errorf("%s: %w", configFile, err)
	}
	if cfg.Slots < 1 {
		cfg.Slots = core.DefaultSlots(runtime.NumCPU())
	}
	b, err = os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		return cfg, nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return cfg, nil, fmt.Errorf("%s is not a device key", keyFile)
	}
	return cfg, ed25519.NewKeyFromSeed(seed), nil
}

func saveState(dir string, cfg Config, key ed25519.PrivateKey) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	seed := base64.StdEncoding.EncodeToString(key.Seed()) + "\n"
	keyPath := filepath.Join(dir, keyFile)
	if err := os.WriteFile(keyPath, []byte(seed), 0o600); err != nil {
		return err
	}
	// WriteFile keeps the mode of an existing file.
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, configFile), append(b, '\n'), 0o644)
}

// EnrolOptions are the inputs of Enrol.
type EnrolOptions struct {
	// Dir is the state directory.
	Dir    string
	Server string
	Token  string
	// Name defaults to the hostname.
	Name string
	// Slots defaults to half the CPU cores, at least one.
	Slots int
	// Force overwrites an existing enrolment.
	Force   bool
	Version string
	// ClaudePath is the claude binary for the inventory. Empty means `claude` from PATH.
	ClaudePath string
}

// EnrolAgainCommand is the command that replaces the enrolment of this device at server. An
// empty server gives a placeholder.
func EnrolAgainCommand(server string) string {
	if server == "" {
		server = "<server>"
	}
	return "argus-runner enrol --server " + server + " --force"
}

// CheckNotEnrolled returns an error that says what to run when dir already holds an enrolment.
// server is the URL the person gave, or empty. The error uses the server of the existing
// enrolment in that case.
func CheckNotEnrolled(dir, server string) error {
	b, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		return nil
	}
	var existing Config
	// An unreadable file still counts as an enrolment, and only the server is then unknown.
	_ = json.Unmarshal(b, &existing)
	known := existing.ServerURL
	if server == "" {
		server = known
	}
	where := "This device is already enrolled"
	if known != "" {
		where += " at " + known
	}
	return fmt.Errorf("%s (state directory %s).\nTo enrol it again, run:\n\n  %s\n\nPass the one time token from the web app as --token or in $ARGUS_ENROL_TOKEN",
		where, dir, EnrolAgainCommand(server))
}

// Enrol creates the device key, registers the device and writes the state directory.
func Enrol(ctx context.Context, o EnrolOptions) (Config, error) {
	if !o.Force {
		if err := CheckNotEnrolled(o.Dir, o.Server); err != nil {
			return Config{}, err
		}
	}
	if o.Server == "" || o.Token == "" {
		return Config{}, errors.New("server and token are required")
	}
	if err := CheckServerURL(o.Server); err != nil {
		return Config{}, err
	}
	if o.Name == "" {
		host, err := os.Hostname()
		if err != nil {
			return Config{}, fmt.Errorf("read the hostname, pass --name: %w", err)
		}
		// macOS reports the Bonjour name.
		o.Name = strings.TrimSuffix(host, ".local")
	}
	if o.Slots < 1 {
		o.Slots = core.DefaultSlots(runtime.NumCPU())
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Config{}, err
	}
	// The signing key is kept across enrolments: it is registered at GitHub. A device that
	// cannot create one still enrols, and its inventory says what is missing.
	_, _ = EnsureSigningKey(ctx, o.Dir)
	c := newClient(o.Server, "", nil)
	var resp api.EnrolResponse
	req := api.EnrolRequest{
		Token:     o.Token,
		Name:      o.Name,
		PublicKey: pub,
		Slots:     o.Slots,
		Inventory: CollectInventory(ctx, o.Version, o.ClaudePath, o.Dir),
	}
	if err := c.post(ctx, "/runner/v1/enrol", req, &resp); err != nil {
		return Config{}, fmt.Errorf("enrol: %w", err)
	}
	if resp.DeviceID == "" {
		return Config{}, errors.New("enrol: the server sent no device id")
	}
	cfg := Config{ServerURL: c.base, DeviceID: resp.DeviceID, Slots: o.Slots}
	return cfg, saveState(o.Dir, cfg, key)
}
