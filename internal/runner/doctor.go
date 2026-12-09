package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// Commands the details of failed checks name. The install script uses the same ones.
const (
	claudeInstall = "curl -fsSL https://claude.ai/install.sh | bash"
	miseInstall   = "curl -fsSL https://mise.run | sh"
)

// minGit is the oldest git the runner accepts. The runner fetches from the clone of a
// session, which is an untrusted repository. Git 2.45.1 carries the fixes for running
// code from an untrusted local repository (CVE-2024-32004, CVE-2024-32465, per its release
// notes), and gitBackports lists the maintenance releases those notes name with the same
// fixes. That these releases are enough is the assumption the runner was tested under.
var (
	minGit       = [3]int{2, 45, 1}
	gitBackports = map[int]int{39: 4, 40: 2, 41: 1, 42: 2, 43: 4, 44: 1}
	versionRE    = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)
)

// gitVersionOK reports whether a `git --version` line names an accepted git.
func gitVersionOK(line string) bool {
	m := versionRE.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1]) // a missing patch level counts as zero
	}
	if v[0] != minGit[0] {
		return v[0] > minGit[0]
	}
	if patch, ok := gitBackports[v[1]]; ok {
		return v[2] >= patch
	}
	return v[1] > minGit[1] || v[1] == minGit[1] && v[2] >= minGit[2]
}

// Doctor checks what a device needs to run sessions. The order is the display order.
// stateDir is where the signing key of the device lies, and the default place of the
// configuration directory of the sessions.
func Doctor(ctx context.Context, claudePath, stateDir string) []api.Check {
	return doctor(ctx, runtime.GOOS, claudePath, stateDir)
}

func doctor(ctx context.Context, goos, claudePath, stateDir string) []api.Check {
	if claudePath == "" {
		claudePath = "claude"
	}
	git := api.Check{ID: "git", Required: true, Version: strings.TrimPrefix(toolVersion(ctx, "git"), "git version ")}
	switch {
	case git.Version == "":
		git.Detail = "Install git with the package manager of the system."
	case !gitVersionOK(git.Version):
		git.Detail = fmt.Sprintf("The runner fetches from repositories that sessions wrote and needs the fixes of git %d.%d.%d for that: update git, or start with `argus-runner run --skip-checks` if your distribution backported them (CVE-2024-32004, CVE-2024-32465).",
			minGit[0], minGit[1], minGit[2])
	default:
		git.OK = true
	}

	claude := api.Check{ID: "claude", Required: true, Version: toolVersion(ctx, claudePath)}
	claude.OK = claude.Version != ""
	if !claude.OK {
		claude.Detail = "Install Claude Code with its native installer: " + claudeInstall
	}

	mise := api.Check{ID: "mise", Version: toolVersion(ctx, "mise")}
	mise.OK = mise.Version != ""
	if !mise.OK {
		mise.Detail = "Install mise so that sessions get the tools a repository pins: " + miseInstall
	}

	return []api.Check{git, claude, loginCheck(ctx, claudePath, claude.OK, stateDir), knowledgeCheck(stateDir), sandboxCheck(goos), signingCheck(stateDir), mise, containerCheck(ctx)}
}

// ServerProtocolCheck asks the server of an enrolled device which protocols it serves and
// compares them with this runner. It returns false when the device is not enrolled. It is
// not part of Doctor: it needs the network, and the inventory is built without it.
func ServerProtocolCheck(ctx context.Context, stateDir string) (api.Check, bool) {
	cfg, _, err := LoadState(stateDir)
	if err != nil {
		return api.Check{}, false
	}
	return serverProtocolCheck(ctx, newClient(cfg.ServerURL, cfg.DeviceID, nil)), true
}

func serverProtocolCheck(ctx context.Context, c *client) api.Check {
	check := api.Check{ID: "server_protocol", Required: true}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	v, err := c.serverVersion(ctx)
	if err != nil {
		// The check cannot tell. OK with a detail shows as unknown, as the login check does.
		check.OK = true
		check.Detail = "The server could not be asked: " + err.Error()
		return check
	}
	check.Version = fmt.Sprintf("server %s, protocol %d to %d, runner %d", orUnknown(v.Version), v.MinRunnerProtocol, v.Protocol, api.ProtocolVersion)
	switch api.ProtocolFit(api.ProtocolVersion, v.MinRunnerProtocol, v.Protocol) {
	case api.ProtocolRunnerTooOld:
		check.Detail = "This runner is too old for the server. Update the runner to the release of the server."
	case api.ProtocolServerTooOld:
		check.Detail = "This runner is newer than the server. Update the server, or install the runner release that matches it."
	default:
		check.OK = true
	}
	return check
}

// signingCheck checks that the device can sign commits: git signs with ssh-keygen, and
// the device needs its key. Whether the key is registered at GitHub cannot be seen here.
func signingCheck(stateDir string) api.Check {
	c := api.Check{ID: "signing", Required: true}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		c.Detail = "Install OpenSSH: git signs the commits of the runner with ssh-keygen."
		return c
	}
	keys, err := SigningKeys(stateDir)
	var info SigningKeyInfo
	if err == nil {
		info = keys[0]
	}
	pub := info.Pub
	if signingProvided() {
		if err != nil {
			c.Detail = err.Error()
			return c
		}
		// A detail on a passing check reads as "unknown" in the table, so the origin of the
		// key goes into the found column.
		origin := "provided"
		if info.Agent {
			origin = "agent"
			if len(keys) > 1 {
				origin = fmt.Sprintf("agent, %d keys", len(keys))
			}
		}
		c.OK, c.Version = true, strings.Fields(pub)[0]+" ("+origin+")"
		return c
	}
	if err != nil {
		c.Detail = "Create the signing key with `argus-runner signing-key` and register the printed key at GitHub as a signing key."
		return c
	}
	c.OK, c.Version = true, strings.Fields(pub)[0]+" (generated)"
	return c
}

// loginCheck asks the CLI whether the configuration directory of the sessions holds a
// login. `claude auth status` starts no session and exits 0 when logged in, 1 when not (run
// against 2.1.332 with an empty CLAUDE_CONFIG_DIR). It runs with the environment of a
// session, because that is the login a session will find. The login of ~/.claude does not
// count.
func loginCheck(ctx context.Context, claudePath string, installed bool, stateDir string) api.Check {
	c := api.Check{ID: "claude_login", Required: true}
	if !installed {
		c.Detail = "Install Claude Code, then run `argus-runner login`."
		return c
	}
	dir, err := EnsureClaudeConfigDir(stateDir)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudePath, "auth", "status", "--json")
	cmd.Env = sessionEnv(dir, nil)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // a logged out CLI exits 1 and still prints the status
	var status struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	switch {
	case json.Unmarshal(out, &status) != nil || status.LoggedIn == nil:
		// Not a failure: an older CLI may not have the command. Nothing is guessed.
		c.OK = true
		c.Detail = "The login could not be checked: `claude auth status --json` gave no usable answer."
	case *status.LoggedIn:
		c.OK = true
	default:
		c.Detail = "Sign in with `argus-runner login`. Sessions use a configuration directory of their own, " + dir + "."
	}
	return c
}

// sandboxCheck checks what the sandbox of Claude Code needs. macOS has Seatbelt built in.
// Linux needs bubblewrap and socat (sandboxing page of the Claude Code documentation).
func sandboxCheck(goos string) api.Check {
	c := api.Check{ID: "sandbox", Required: true}
	switch goos {
	case "darwin":
		c.OK = true
	case "linux":
		var missing []string
		for bin, pkg := range map[string]string{"bwrap": "bubblewrap", "socat": "socat"} {
			if _, err := exec.LookPath(bin); err != nil {
				missing = append(missing, pkg)
			}
		}
		c.OK = len(missing) == 0
		if !c.OK {
			c.Detail = "Install bubblewrap and socat, for example `sudo apt-get install bubblewrap socat` or `sudo dnf install bubblewrap socat`."
		}
	default:
		c.Detail = "The session sandbox exists on macOS and Linux only, so this system cannot run sessions."
	}
	return c
}

// containerCheck looks for a container runtime. Only some repositories need one.
func containerCheck(ctx context.Context) api.Check {
	c := api.Check{ID: "container_runtime"}
	for _, bin := range []string{"docker", "podman"} {
		if v := toolVersion(ctx, bin); v != "" {
			c.OK, c.Version = true, v
			return c
		}
	}
	c.Detail = "Install Docker or Podman if a repository needs containers for its tests."
	return c
}

// RequiredFailures lists the required checks that failed.
func RequiredFailures(checks []api.Check) []api.Check {
	var failed []api.Check
	for _, c := range checks {
		if c.Required && !c.OK {
			failed = append(failed, c)
		}
	}
	return failed
}
