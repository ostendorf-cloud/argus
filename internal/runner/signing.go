package runner

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
)

// The owner rules the runner enforces on every commit it pushes: only the configured
// identity as author and committer, no co-author and no generated-with line, a sign-off,
// and a signature of the device. A session cannot be trusted with any of it, and it holds
// no key. So the runner re-creates the commits of a session in its own cache.

// signingKeyFile is the private SSH key of the device in the state directory. The public
// key lies next to it with the suffix ".pub".
const signingKeyFile = "signing_key"

// SigningKeyHint says where the public key belongs. Two sentences, for a stranger.
const SigningKeyHint = "Register this key at GitHub: Settings, SSH and GPG keys, New SSH key, and select the key type signing. " +
	"Use the account whose email the commits of Argus carry, or GitHub shows them as unverified."

// SigningKeyEnv names the SSH key file the owner provides instead of the key the runner
// creates. Like ARGUS_HOME it comes from the environment, and `service install` carries it
// into the service definition. The file holds a private key, or a public key. A public key
// means agent mode: the private key lives in an SSH agent and never exists as a file.
const SigningKeyEnv = "ARGUS_SIGNING_KEY_FILE"

// AgentSocketEnv names the socket of the SSH agent in agent mode. It comes from the
// environment of the runner. No session inherits it.
const AgentSocketEnv = "SSH_AUTH_SOCK"

// signTimeout bounds one signature. An agent may ask the owner to approve each one, and
// nobody may be there. Tests shorten it.
var signTimeout = 2 * time.Minute

// patternChars cannot be part of the path of a provided key: the path goes into a `Read(...)`
// deny rule of the session settings, where they would change what the rule matches.
const patternChars = "*?[]()"

// publicKeyTypes are the prefixes of the key types in the one line public key form.
var publicKeyTypes = []string{"ssh-", "ecdsa-sha2-", "sk-ssh-", "sk-ecdsa-"}

// ProvidedSigningKeyFile is the path of the provided signing key, or empty when the runner
// creates its own key.
func ProvidedSigningKeyFile() string { return strings.TrimSpace(os.Getenv(SigningKeyEnv)) }

// ProvidedAgentSocket is the agent socket of the runner, or empty when none is set.
func ProvidedAgentSocket() string { return strings.TrimSpace(os.Getenv(AgentSocketEnv)) }

// publicKeyLine returns the key when content is exactly one OpenSSH public key line.
func publicKeyLine(content []byte) (string, bool) {
	text := strings.TrimSpace(string(content))
	fields := strings.Fields(text)
	if text == "" || strings.ContainsAny(text, "\r\n") || len(fields) < 2 {
		return "", false
	}
	if !slices.ContainsFunc(publicKeyTypes, func(p string) bool { return strings.HasPrefix(fields[0], p) }) {
		return "", false
	}
	if _, err := base64.StdEncoding.DecodeString(fields[1]); err != nil {
		return "", false
	}
	return text, true
}

// agentModeFile reports whether the file holds a public key. It reads the file only, and
// answers false for a file it cannot read.
func agentModeFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return false
	}
	_, ok := publicKeyLine(head)
	return ok
}

// SigningKeyInfo describes the signing key in use.
type SigningKeyInfo struct {
	// Pub is the public key in the one line form.
	Pub string
	// Provided is true for a key named by ARGUS_SIGNING_KEY_FILE. Agent is true when that file
	// holds a public key and an SSH agent signs.
	Provided, Agent bool
}

// signingKeyPath is the private key git signs with: the provided file, or the key in the
// state directory.
func signingKeyPath(dir string) (path string, provided bool) {
	if p := ProvidedSigningKeyFile(); p != "" {
		return p, true
	}
	return filepath.Join(dir, signingKeyFile), false
}

// signingFix is the sentence that follows "cannot be signed".
func signingFix(provided bool) string {
	if provided {
		return " Fix the key named by " + SigningKeyEnv + " (and the agent named by " + AgentSocketEnv + " when it is a public key) or unset it"
	}
	return " Run `argus-runner signing-key` on the device"
}

// checkAgentHolds checks that the agent behind the socket holds the key. `ssh-add -L` only
// lists the public keys and signs nothing, so an agent that asks for approval stays quiet.
func checkAgentHolds(ctx context.Context, pub string) error {
	sock := ProvidedAgentSocket()
	if sock == "" {
		return fmt.Errorf("the file holds a public key, so an SSH agent signs, and %s is not set in the environment of the runner", AgentSocketEnv)
	}
	if !filepath.IsAbs(sock) {
		return fmt.Errorf("%s=%s: the path must be absolute", AgentSocketEnv, sock)
	}
	if strings.ContainsAny(sock, patternChars) {
		return fmt.Errorf("%s=%s: the path must not contain any of %s", AgentSocketEnv, sock, patternChars)
	}
	fi, err := os.Stat(sock)
	if err != nil {
		return fmt.Errorf("%s=%s: %v", AgentSocketEnv, sock, err)
	}
	if fi.Mode().Type()&os.ModeSocket == 0 {
		return fmt.Errorf("%s=%s: not a socket", AgentSocketEnv, sock)
	}
	if _, err := exec.LookPath("ssh-add"); err != nil {
		return errors.New("ssh-add is missing: install OpenSSH to check the agent")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh-add", "-L")
	cmd.Env = []string{AgentSocketEnv + "=" + sock, "PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // exit 1 means an agent without keys, and the list is empty then
	want := strings.Fields(pub)
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == want[0] && f[1] == want[1] {
			return nil
		}
	}
	return fmt.Errorf("the agent behind %s=%s does not hold the key of the file: unlock the agent or add the key, `ssh-add -L` must list it", AgentSocketEnv, sock)
}

// providedSigningKey checks the provided key file and returns its public key. The runner
// never writes to the file: `ssh-keygen -y` only reads it. An empty passphrase makes a
// protected key fail instead of prompting. A file with a public key means agent mode.
func providedSigningKey(ctx context.Context, path string) (SigningKeyInfo, error) {
	fail := func(format string, args ...any) (SigningKeyInfo, error) {
		return SigningKeyInfo{}, fmt.Errorf("%s=%s: %s", SigningKeyEnv, path, fmt.Sprintf(format, args...))
	}
	if !filepath.IsAbs(path) {
		return fail("the path must be absolute")
	}
	// The path goes into a Read rule of the session settings, also as its symlink target.
	if strings.ContainsAny(path, patternChars) {
		return fail("the path must not contain any of %s", patternChars)
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && strings.ContainsAny(resolved, patternChars) {
		return fail("the target of the symlink, %s, must not contain any of %s", resolved, patternChars)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fail("%v", err)
	}
	if !fi.Mode().IsRegular() {
		return fail("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return fail("%v", err)
	}
	head, err := io.ReadAll(io.LimitReader(f, 64<<10))
	_ = f.Close()
	if err != nil {
		return fail("%v", err)
	}
	// The content decides, not the name: a public key means agent mode.
	if pub, ok := publicKeyLine(head); ok {
		if err := checkAgentHolds(ctx, pub); err != nil {
			return fail("%v", err)
		}
		return SigningKeyInfo{Pub: pub, Provided: true, Agent: true}, nil
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fail("the permissions are %04o, run `chmod 600` on it", fi.Mode().Perm())
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return fail("ssh-keygen is missing: install OpenSSH, git signs commits with it")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-y", "-P", "", "-f", path)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return fail("ssh-keygen cannot read it without a passphrase: the file is no OpenSSH private key or public key, or it is passphrase protected. The runner signs unattended and needs an unencrypted key, or a public key whose private key an SSH agent holds")
	}
	pub := strings.TrimSpace(string(out))
	if fields := strings.Fields(pub); len(fields) < 2 || !strings.HasPrefix(fields[0], "ssh-") {
		return fail("the key is not an OpenSSH key of type ssh-*")
	}
	return SigningKeyInfo{Pub: pub, Provided: true}, nil
}

// EnsureSigningKey creates the signing key of the device when it is missing and returns
// the public key in the OpenSSH one line form. The key has no passphrase: the runner signs
// unattended, and the file is readable for the user only. A provided key is only checked:
// it is never created, written or removed, and a bad one is no reason to create another.
func EnsureSigningKey(ctx context.Context, dir string) (string, error) {
	if path, provided := signingKeyPath(dir); provided {
		info, err := providedSigningKey(ctx, path)
		return info.Pub, err
	}
	key := filepath.Join(dir, signingKeyFile)
	if pub, err := SigningKey(dir); err == nil {
		return pub, nil
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return "", errors.New("ssh-keygen is missing: install OpenSSH, git signs commits with it")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// With an explicit file, an empty passphrase and no standard input, ssh-keygen asks
	// nothing. An existing private key without its public half gets the half back.
	args := []string{"-q", "-t", "ed25519", "-N", "", "-C", "argus-runner", "-f", key}
	_, statErr := os.Stat(key)
	if statErr == nil {
		args = []string{"-y", "-f", key}
	}
	cmd := exec.CommandContext(ctx, "ssh-keygen", args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ssh-keygen: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if statErr == nil {
		if err := os.WriteFile(key+".pub", out, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.Chmod(key, 0o600); err != nil {
		return "", err
	}
	return SigningKey(dir)
}

// SigningKey returns the public signing key of the device. It fails when the device has
// no complete key pair.
func SigningKey(dir string) (string, error) {
	info, err := SigningKeyDetails(dir)
	return info.Pub, err
}

// SigningKeyDetails is SigningKey with where the key comes from. In agent mode it also
// checks that the agent holds the key.
func SigningKeyDetails(dir string) (SigningKeyInfo, error) {
	if path, provided := signingKeyPath(dir); provided {
		return providedSigningKey(context.Background(), path)
	}
	key := filepath.Join(dir, signingKeyFile)
	if fi, err := os.Stat(key); err != nil || !fi.Mode().IsRegular() {
		return SigningKeyInfo{}, errors.New("the device has no signing key")
	}
	b, err := os.ReadFile(key + ".pub")
	if err != nil {
		return SigningKeyInfo{}, errors.New("the device has no public signing key")
	}
	pub := strings.TrimSpace(string(b))
	if fields := strings.Fields(pub); len(fields) < 2 || !strings.HasPrefix(fields[0], "ssh-") {
		return SigningKeyInfo{}, errors.New("the public signing key is not an OpenSSH key")
	}
	return SigningKeyInfo{Pub: pub}, nil
}

var (
	trailerRE = regexp.MustCompile(`^[A-Za-z0-9-]+: \S`)
	rawDateRE = regexp.MustCompile(`^\d+ [+-]\d{4}$`)
)

const (
	// maxMessageBytes is the largest commit object the runner reads into memory.
	maxMessageBytes = 1 << 20
	// maxSessionCommits is the most commits one session may leave.
	maxSessionCommits = 500
)

// dropLines removes the lines for which drop is true. A removed line leaves no double blank
// line behind, and the result starts and ends with text.
func dropLines(lines []string, drop func(string) bool) []string {
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	var out []string
	dropped := false
	for _, line := range lines {
		if drop(line) {
			dropped = true
			continue
		}
		if dropped && blank(line) && len(out) > 0 && blank(out[len(out)-1]) {
			continue
		}
		dropped = false
		out = append(out, line)
	}
	for len(out) > 0 && blank(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && blank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	return out
}

// cleanMessage applies the owner rules to a commit message: no line the shared rules call
// attribution, no sign-off of the identity in a wrong spelling, and the exact sign-off as
// a trailer. Sign-offs of other people and the rest of the message stay as they are.
func cleanMessage(message string, id api.GitIdentity) string {
	signOff := commitrules.SignOff(id.Name, id.Email)
	exact := func(line string) bool { return strings.TrimRightFunc(line, unicode.IsSpace) == signOff }
	lines := strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n")
	lines = dropLines(lines, func(line string) bool {
		return commitrules.IsAttribution(line) ||
			(commitrules.IsSignOffOf(line, id.Name, id.Email) && !exact(line))
	})
	if commitrules.HasSignOffTrailer(strings.Join(lines, "\n"), id.Name, id.Email) {
		return strings.Join(lines, "\n") + "\n"
	}
	// A sign-off elsewhere in the body is no trailer. It goes, and the trailer is appended.
	lines = dropLines(lines, exact)
	// The sign-off joins a trailer block that ends the message. A subject line alone is no
	// trailer block.
	inTrailers := len(lines) > 0
	i := len(lines) - 1
	for ; i >= 0 && strings.TrimSpace(lines[i]) != ""; i-- {
		inTrailers = inTrailers && trailerRE.MatchString(lines[i])
	}
	inTrailers = inTrailers && i >= 0
	if len(lines) > 0 && !inTrailers {
		lines = append(lines, "")
	}
	lines = append(lines, signOff)
	return strings.Join(lines, "\n") + "\n"
}

// sessionCommit is what the runner keeps of a commit a session made.
type sessionCommit struct {
	sha     string
	tree    string
	parents []string
	// authorDate is the date of the author line in the raw form "<seconds> <zone>".
	authorDate string
	message    string
}

// parseCommit reads the raw form of a commit, as `git cat-file commit` prints it.
func parseCommit(sha, raw string) (sessionCommit, error) {
	c := sessionCommit{sha: sha}
	head, message, _ := strings.Cut(raw, "\n\n")
	c.message = message
	for _, line := range strings.Split(head, "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "encoding":
			return c, fmt.Errorf("commit %s declares the encoding %q. Only UTF-8 messages without an encoding header are accepted", short(sha), value)
		case "tree":
			c.tree = value
		case "parent":
			c.parents = append(c.parents, value)
		case "author":
			// "Name <email> 1700000000 +0100": the date is what follows the last ">".
			if i := strings.LastIndex(value, "> "); i >= 0 {
				c.authorDate = value[i+2:]
			}
		}
	}
	if !fullSHARE.MatchString(c.tree) || !rawDateRE.MatchString(c.authorDate) {
		return c, fmt.Errorf("commit %s has no readable tree or author date", sha)
	}
	if !utf8.ValidString(message) {
		return c, fmt.Errorf("the message of commit %s is not valid UTF-8", short(sha))
	}
	return c, nil
}

// signCommits re-creates the commits of a session, from start to head, in the cache: the
// same trees and author dates, the identity of the job as author and committer, cleaned
// messages, each signed with the key of the device. It returns the new head. The history
// of a session must be linear.
func (r *Runner) signCommits(ctx context.Context, job api.Job, start, head string) (string, error) {
	keyFile, provided := signingKeyPath(r.opts.Dir)
	info, err := SigningKeyDetails(r.opts.Dir)
	if err != nil {
		return "", fmt.Errorf("%w, so its commits cannot be signed.%s", err, signingFix(provided))
	}
	pub := info.Pub
	c := gitCall{dir: r.cachePath(job.Repository)}
	// The count comes before any message is read into memory.
	count, err := r.git(ctx, c, "rev-list", "--count", start+".."+head)
	if err != nil {
		return "", err
	}
	if n, convErr := strconv.Atoi(count); convErr != nil || n > maxSessionCommits {
		return "", fmt.Errorf("the session left %s commits, the limit is %d. Squash them or split the work", count, maxSessionCommits)
	}
	list, err := r.git(ctx, c, "rev-list", "--reverse", start+".."+head)
	if err != nil {
		return "", err
	}
	// Nothing in this configuration lies where a session can write. The key is named for
	// this one call only.
	sign := gitCall{
		dir:    c.dir,
		config: []string{"gpg.format=ssh", "gpg.ssh.program=ssh-keygen", "user.signingkey=" + keyFile},
		env: []string{
			"GIT_AUTHOR_NAME=" + job.Identity.Name, "GIT_AUTHOR_EMAIL=" + job.Identity.Email,
			"GIT_COMMITTER_NAME=" + job.Identity.Name, "GIT_COMMITTER_EMAIL=" + job.Identity.Email,
		},
	}
	if info.Agent {
		// git calls reset the socket. Only the signature of an agent key gets it back.
		sign.env = append(sign.env, AgentSocketEnv+"="+ProvidedAgentSocket())
	}
	parent := start
	for _, sha := range strings.Fields(list) {
		sizeText, err := r.git(ctx, c, "cat-file", "-s", sha)
		if err != nil {
			return "", err
		}
		if size, convErr := strconv.Atoi(sizeText); convErr != nil || size > maxMessageBytes {
			return "", fmt.Errorf("commit %s is %s bytes, the limit is %d. Shorten its message", short(sha), sizeText, maxMessageBytes)
		}
		raw, err := r.git(ctx, c, "cat-file", "commit", sha)
		if err != nil {
			return "", err
		}
		commit, err := parseCommit(sha, raw)
		if err != nil {
			return "", err
		}
		if len(commit.parents) != 1 {
			return "", fmt.Errorf("session made the merge commit %s. A session must keep its history linear: rebase instead of merging", short(sha))
		}
		call := sign
		call.env = append(append([]string{}, sign.env...), "GIT_AUTHOR_DATE="+commit.authorDate)
		message := cleanMessage(commit.message, job.Identity)
		// Nothing the server rejects may be pushed: history cannot be rewritten afterwards.
		if p := commitrules.Check(message, job.Identity.Name, job.Identity.Email); p.Any() {
			return "", fmt.Errorf("the cleaned message of commit %s would still fail the owner rules (%s)", short(sha), p)
		}
		call.stdin = message
		signCtx, cancel := context.WithTimeout(ctx, signTimeout)
		parent, err = r.git(signCtx, call, "commit-tree", "-S", "-p", parent, commit.tree)
		timedOut := signCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
		cancel()
		if timedOut {
			return "", fmt.Errorf("signing the commit %s took longer than %s. An agent that asks for each signature needs the owner at the device: approve the request in time, or let the agent sign without a prompt", short(sha), signTimeout)
		}
		if err != nil {
			return "", fmt.Errorf("sign the commit %s with the key of the device: %w", short(sha), err)
		}
		if !fullSHARE.MatchString(parent) {
			return "", fmt.Errorf("git answered %q instead of a commit", parent)
		}
	}

	// Fail closed: the result must hold the tree of the session and a signature that the
	// key of the device verifies.
	oldTree, err := r.git(ctx, c, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", err
	}
	newTree, err := r.git(ctx, c, "rev-parse", "--verify", parent+"^{tree}")
	if err != nil {
		return "", err
	}
	if oldTree != newTree {
		return "", errors.New("the signed commits do not hold the files of the session")
	}
	signers := r.indexPath(job.RunID) + ".signers"
	if err := os.MkdirAll(filepath.Dir(signers), 0o700); err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(signers) }()
	if err := os.WriteFile(signers, []byte(job.Identity.Email+" namespaces=\"git\" "+pub+"\n"), 0o600); err != nil {
		return "", err
	}
	verify := gitCall{dir: c.dir, config: []string{"gpg.format=ssh", "gpg.ssh.program=ssh-keygen", "gpg.ssh.allowedSignersFile=" + signers}}
	if _, err := r.git(ctx, verify, "verify-commit", parent); err != nil {
		return "", fmt.Errorf("the signature of the device does not verify: %w", err)
	}
	return parent, nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
