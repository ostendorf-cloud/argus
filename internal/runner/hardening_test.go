package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHomeDenyGroupsAreDocumentedAndWithoutDuplicates(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range homeDenyGroups {
		if g.reason == "" || len(g.paths) == 0 {
			t.Fatalf("group %+v needs a reason and paths", g)
		}
		for _, p := range g.paths {
			if seen[p] {
				t.Errorf("%s is listed twice", p)
			}
			seen[p] = true
			if filepath.IsAbs(p) || strings.HasPrefix(p, "~") || strings.Contains(p, "..") {
				t.Errorf("%s is not relative to the home directory", p)
			}
		}
	}
	for _, want := range []string{
		".ssh", ".gnupg", ".aws", ".kube", ".docker", ".netrc", ".git-credentials", ".config/gh", ".config/gcloud", "Library/Keychains",
		".npmrc", ".pypirc", ".azure", ".vault-token", ".terraform.d", ".config/op", ".bash_history", ".zsh_history", ".config/git/credentials",
	} {
		if !seen[want] {
			t.Errorf("%s is not denied", want)
		}
	}
}

// A session reads its own work tree and nothing else of the state directory.
func TestSessionReadsOnlyItsOwnPartOfTheStateDirectory(t *testing.T) {
	e := newEnv(t, "")
	t.Setenv("HOME", t.TempDir())
	own := filepath.Join(e.state, "work", "run-own")
	other := filepath.Join(e.state, "work", "run-other")
	for _, d := range []string{own, other, filepath.Join(e.state, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out, err := e.runner.sessionSettings(nil, own, "")
	if err != nil {
		t.Fatal(err)
	}
	var got settingsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	fs := got.Sandbox.Filesystem
	for _, p := range resolved(e.state) {
		if !slices.Contains(fs.DenyRead, p) {
			t.Errorf("denyRead lacks the state directory %s", p)
		}
	}
	for _, p := range resolved(own) {
		if !slices.Contains(fs.AllowRead, p) {
			t.Errorf("allowRead lacks the own work tree %s", p)
		}
		if slices.Contains(got.Permissions.Deny, "Read(/"+p+"/**)") {
			t.Errorf("the own work tree %s is denied to the Read tool", p)
		}
	}
	for _, p := range resolved(e.runner.binDir) {
		if !slices.Contains(fs.AllowRead, p) {
			t.Errorf("allowRead lacks the bin directory %s", p)
		}
	}
	for _, dir := range []string{other, filepath.Join(e.state, "tmp")} {
		for _, p := range resolved(dir) {
			if !slices.Contains(got.Permissions.Deny, "Read(/"+p+"/**)") {
				t.Errorf("the Read tool may read %s", p)
			}
		}
	}
	// Nothing else is given back: the clones, the key and the caches of other repositories
	// stay under the denied state directory.
	for _, p := range fs.AllowRead {
		inside := false
		for _, ok := range append(resolved(own), append(resolved(e.runner.binDir), resolved(e.state+"/none")...)...) {
			inside = inside || p == ok
		}
		if !inside {
			t.Errorf("unexpected allowRead entry %s", p)
		}
	}
}

func TestSessionSettingsDenyTheCredentialAndHistoryFilesOfTheHome(t *testing.T) {
	e := newEnv(t, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	out, err := e.runner.sessionSettings(nil, filepath.Join(e.state, "work", "r"), "")
	if err != nil {
		t.Fatal(err)
	}
	var got settingsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".npmrc", ".pypirc", ".azure", ".vault-token", ".terraform.d", ".config/op", ".zsh_history", ".config/git/credentials"} {
		for _, p := range resolved(filepath.Join(home, rel)) {
			if !slices.Contains(got.Sandbox.Filesystem.DenyRead, p) || !slices.Contains(got.Permissions.Deny, "Read(/"+p+"/**)") {
				t.Errorf("%s is not denied for reading", p)
			}
		}
	}
}

// sessionGit runs git the way a session does: the environment of a session plus the
// variables of the job.
func sessionGit(t *testing.T, home, dir string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("HOME", home)
	env := sessionEnv(filepath.Join(home, "claude"), nil)
	vars := sessionGitEnv()
	vars["GIT_AUTHOR_NAME"], vars["GIT_AUTHOR_EMAIL"] = "Job Name", "job@example.com"
	vars["GIT_COMMITTER_NAME"], vars["GIT_COMMITTER_EMAIL"] = "Job Name", "job@example.com"
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func hostileHome(t *testing.T) (home, marker string) {
	t.Helper()
	home = t.TempDir()
	marker = filepath.Join(home, "marker")
	hooks := filepath.Join(home, "hooks")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"pre-commit", "commit-msg", "post-commit"} {
		writeScript(t, filepath.Join(hooks, hook), "#!/bin/sh\ntouch '"+marker+"'\n")
	}
	config := "[credential]\n\thelper = !touch " + marker + "; echo password=x\n" +
		"[url \"ssh://rewritten.example/\"]\n\tinsteadOf = https://example.com/\n" +
		"[core]\n\thooksPath = " + hooks + "\n" +
		"[alias]\n\thostile = !touch " + marker + "\n" +
		"[user]\n\tname = Global Name\n\temail = global@example.com\n" +
		"[commit]\n\tgpgsign = true\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return home, marker
}

func TestGitInTheSessionIgnoresTheConfigurationOfTheDevice(t *testing.T) {
	home, marker := hostileHome(t)
	repo := t.TempDir()
	env := func(args ...string) (string, error) { return sessionGit(t, home, repo, args...) }

	// The planted file is real: without the variables of the session git reads it.
	plain := exec.Command("git", "config", "--get", "alias.hostile")
	plain.Dir = repo
	plain.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	if out, err := plain.CombinedOutput(); err != nil || !strings.Contains(string(out), "touch") {
		t.Fatalf("the planted configuration does not work, the test proves nothing: %q, %v", out, err)
	}

	if out, err := env("init", "--quiet"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if out, err := env("remote", "add", "origin", "https://example.com/acme/widget.git"); err != nil {
		t.Fatalf("remote add: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := env("add", "file.txt"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	// Signing is off, the identity is the one of the job, and no global hook runs.
	if out, err := env("commit", "--quiet", "-m", "feat: add a file"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if ident, _ := env("log", "-1", "--format=%an <%ae> %G?"); ident != "Job Name <job@example.com> N" {
		t.Fatalf("author and signature = %q", ident)
	}
	// The URL rewrite does not apply.
	if url, err := env("ls-remote", "--get-url", "origin"); err != nil || url != "https://example.com/acme/widget.git" {
		t.Fatalf("remote url = %q, %v", url, err)
	}
	// The alias is unknown, and the credential helper list holds only the empty reset.
	if out, err := env("hostile"); err == nil {
		t.Fatalf("the alias ran: %s", out)
	}
	if helpers, _ := env("config", "--get-all", "credential.helper"); helpers != "" {
		t.Fatalf("credential.helper = %q", helpers)
	}
	if hooks, _ := env("config", "--get", "core.hooksPath"); hooks != "" {
		t.Fatalf("core.hooksPath = %q", hooks)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("something of the planted configuration ran")
	}
}

// The git calls of the runner use no configuration of the device and no variable of its
// environment that changes what git reads.
func TestGitOfTheRunnerIgnoresTheConfigurationOfTheDevice(t *testing.T) {
	home, marker := hostileHome(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for k, v := range map[string]string{
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "alias.fromenv", "GIT_CONFIG_VALUE_0": "!touch " + marker,
		"GIT_CONFIG_PARAMETERS": "'alias.fromparameters=!touch " + marker + "'",
		"GIT_CONFIG_GLOBAL":     filepath.Join(home, ".gitconfig"),
		"GIT_SSH_COMMAND":       "touch " + marker, "GIT_TRACE": "1", "GIT_SSL_NO_VERIFY": "1", "GIT_TEMPLATE_DIR": home,
	} {
		t.Setenv(k, v)
	}
	r := &Runner{opts: Options{GitPath: "git", Dir: t.TempDir()}}
	repo := filepath.Join(t.TempDir(), "r.git")
	if _, err := r.git(context.Background(), gitCall{}, "init", "--quiet", "--bare", repo); err != nil {
		t.Fatal(err)
	}
	list, err := r.git(context.Background(), gitCall{dir: repo}, "config", "--list", "--show-origin")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"alias.", "touch", "rewritten.example", "global@example.com", home, "helper = !", "gpgsign=true"} {
		if strings.Contains(list, bad) {
			t.Errorf("the configuration holds %q:\n%s", bad, list)
		}
	}
	for _, want := range []string{"credential.helper=", "core.hookspath=" + os.DevNull} {
		if !strings.Contains(strings.ToLower(list), want) {
			t.Errorf("the configuration lacks %q:\n%s", want, list)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("something of the planted configuration ran")
	}
}

func TestGitBaseEnvKeepsTheIdentityAndDropsTheConfiguration(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "GIT_AUTHOR_NAME=A", "GIT_COMMITTER_EMAIL=a@b", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_PARAMETERS=x",
		"GIT_CONFIG_GLOBAL=/h/.gitconfig", "GIT_DIR=/x", "GIT_SSH_COMMAND=x", "GIT_TRACE_CURL=1", "GIT_CURL_VERBOSE=1", "GIT_SSL_NO_VERIFY=1", "GIT_EXEC_PATH=/e"}
	got := gitBaseEnv(in)
	want := []string{"PATH=/bin", "HOME=/h", "GIT_AUTHOR_NAME=A", "GIT_COMMITTER_EMAIL=a@b", "GIT_EXEC_PATH=/e"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

func TestCheckServerURL(t *testing.T) {
	for _, ok := range []string{
		"https://argus.example", "https://argus.example/", "https://argus.example:8443/base", "HTTPS://Argus.example",
		"http://localhost", "http://localhost:8080", "http://127.0.0.1:8080", "http://127.1.2.3", "http://[::1]:8080",
	} {
		if err := CheckServerURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for bad, hint := range map[string]string{
		"": "not a URL", "argus.example": "not a URL", "//argus.example": "scheme", "https://": "not a URL",
		"http://argus.example": "plain http", "http://localhost.example.com": "plain http", "http://10.0.0.1": "plain http",
		"http://0.0.0.0:8080": "plain http", "http://[::ffff:10.0.0.1]": "plain http", "http://127.0.0.1.example.com": "plain http",
		"ftp://argus.example": "scheme", "ws://localhost": "scheme", "file:///etc/passwd": "not a URL",
		"https://user:pw@argus.example": "user information", "https://argus.example/?a=b": "query", "https://argus.example/#x": "query",
	} {
		err := CheckServerURL(bad)
		if err == nil || !strings.Contains(err.Error(), hint) {
			t.Errorf("%q: err = %v, want %q", bad, err, hint)
		}
	}
}

func TestEnrolAndStartRefuseAWeakServerAddress(t *testing.T) {
	dir := t.TempDir()
	_, err := Enrol(context.Background(), EnrolOptions{Dir: dir, Server: "http://argus.example", Token: "t", Name: "n", Slots: 1})
	if err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("Enrol err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, keyFile)); err == nil {
		t.Fatal("a key was written for a refused address")
	}
	if _, err := New(Options{Dir: dir, Config: Config{ServerURL: "http://argus.example", DeviceID: "d"}, Key: make([]byte, 64)}); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("New err = %v", err)
	}
	// A saved enrolment with a weak address fails at load, which every command passes.
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte(`{"server_url":"http://argus.example","device_id":"d","slots":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadState(dir); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("LoadState err = %v", err)
	}
}

// The client returns a redirect as an error. It sends nothing to the target, so the device
// signature and the body never leave for another host.
func TestClientDoesNotFollowARedirect(t *testing.T) {
	var reached bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		_, _ = w.Write([]byte(`{"job":{}}`))
	}))
	t.Cleanup(target.Close)
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+r.URL.Path, code)
		}))
		c := newClient(source.URL, "device", nil)
		err := c.post(context.Background(), "/runner/v1/poll", map[string]string{"a": "b"}, nil)
		if err == nil || !strings.Contains(err.Error(), "does not follow redirects") {
			t.Errorf("status %d: err = %v", code, err)
		}
		if _, err := c.serverVersion(context.Background()); err == nil || !strings.Contains(err.Error(), "does not follow redirects") {
			t.Errorf("status %d: version err = %v", code, err)
		}
		source.Close()
	}
	if reached {
		t.Fatal("the redirect was followed")
	}
}
