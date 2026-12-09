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
	"github.com/ostendorf-cloud/argus/internal/sshkey"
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

// The owner chooses one of three ways to sign. Like ARGUS_HOME the settings come from the
// environment, and `service install` carries them into the service definition.
//
//  1. Nothing set: the runner creates its own key.
//  2. SigningKeyFileEnv: a private key file.
//  3. AgentSocketEnv: an SSH agent signs, and the private key never exists as a file.
//     The device offers every key the agent holds. SigningKeyEnv limits the offer to one key.

// SigningKeyFileEnv names the private SSH key file the owner provides instead of the key
// the runner creates.
const SigningKeyFileEnv = "ARGUS_SIGNING_KEY_FILE"

// AgentSocketEnv names the socket of the SSH agent that signs. No session inherits it.
const AgentSocketEnv = "ARGUS_SIGNING_AGENT_SOCKET"

// SigningKeyEnv names the public key, in the one line form, that limits the offer of the agent
// to this one key. It is optional: without it the device offers every key the agent holds.
const SigningKeyEnv = "ARGUS_SIGNING_KEY"

// sshAuthSockEnv is the variable ssh-keygen and ssh-add read to find an agent. The runner
// sets it for a signing call only and never reads it.
const sshAuthSockEnv = "SSH_AUTH_SOCK"

// signTimeout bounds one signature. An agent may ask the owner to approve each one, and
// nobody may be there. Tests shorten it.
var signTimeout = 2 * time.Minute

// patternChars cannot be part of the path of a provided key: the path goes into a `Read(...)`
// deny rule of the session settings, where they would change what the rule matches.
const patternChars = "*?[]()"

// publicKeyTypes are the prefixes of the key types in the one line public key form.
var publicKeyTypes = []string{"ssh-", "ecdsa-sha2-", "sk-ssh-", "sk-ecdsa-"}

// ProvidedSigningKeyFile is the path of the provided private key file, or empty when none is set.
func ProvidedSigningKeyFile() string { return strings.TrimSpace(os.Getenv(SigningKeyFileEnv)) }

// ProvidedAgentSocket is the socket of the signing agent, or empty when none is set.
func ProvidedAgentSocket() string { return strings.TrimSpace(os.Getenv(AgentSocketEnv)) }

// ProvidedAgentKey is the public key the agent signs with, or empty when none is set.
func ProvidedAgentKey() string { return strings.TrimSpace(os.Getenv(SigningKeyEnv)) }

// signingProvided reports whether the owner sets any of the three variables. The runner then
// never falls back to a key of its own.
func signingProvided() bool {
	return ProvidedSigningKeyFile() != "" || ProvidedAgentSocket() != "" || ProvidedAgentKey() != ""
}

// checkSigningSettings allows exactly one way at a time.
func checkSigningSettings() error {
	file, sock, key := ProvidedSigningKeyFile(), ProvidedAgentSocket(), ProvidedAgentKey()
	switch {
	case file != "" && sock != "":
		return fmt.Errorf("%s and %s are both set: use one, a private key file or an SSH agent", SigningKeyFileEnv, AgentSocketEnv)
	case key != "" && sock == "":
		return fmt.Errorf("%s is set without %s: the key picks a key of an SSH agent, so set the socket as well or unset it", SigningKeyEnv, AgentSocketEnv)
	}
	return nil
}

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

// SigningKeyInfo describes the signing key in use.
type SigningKeyInfo struct {
	// Pub is the public key in the one line form.
	Pub string
	// Provided is true for a key the owner names. Agent is true when an SSH agent signs.
	Provided, Agent bool
	// GitKey is the value of user.signingkey for the signing call.
	GitKey string
}

// signingFix is the sentence that follows "cannot be signed".
func signingFix() string {
	if signingProvided() {
		return " Fix the settings " + SigningKeyFileEnv + ", " + AgentSocketEnv + " and " + SigningKeyEnv + " or unset them"
	}
	return " Run `argus-runner signing-key` on the device"
}

// agentKeys lists the keys of the agent behind the socket that the device offers: all of them,
// or only the one ARGUS_SIGNING_KEY names. `ssh-add -L` only lists the public keys and signs
// nothing, so an agent that asks for approval stays quiet.
func agentKeys(ctx context.Context) ([]string, error) {
	sock := ProvidedAgentSocket()
	fail := func(format string, args ...any) ([]string, error) {
		return nil, fmt.Errorf("%s=%s: %s", AgentSocketEnv, sock, fmt.Sprintf(format, args...))
	}
	if !filepath.IsAbs(sock) {
		return fail("the path must be absolute")
	}
	// The path goes into a Read rule of the session settings, also as its symlink target.
	if strings.ContainsAny(sock, patternChars) {
		return fail("the path must not contain any of %s", patternChars)
	}
	if resolved, err := filepath.EvalSymlinks(sock); err == nil && strings.ContainsAny(resolved, patternChars) {
		return fail("the target of the symlink, %s, must not contain any of %s", resolved, patternChars)
	}
	fi, err := os.Stat(sock)
	if err != nil {
		return fail("%v", err)
	}
	if fi.Mode().Type()&os.ModeSocket == 0 {
		return fail("not a socket")
	}
	var want []string
	if k := ProvidedAgentKey(); k != "" {
		pub, ok := publicKeyLine([]byte(k))
		if !ok {
			return nil, fmt.Errorf("%s: not an OpenSSH public key in the one line form, such as \"ssh-ed25519 AAAA...\"", SigningKeyEnv)
		}
		want = strings.Fields(pub)
	}
	if _, err := exec.LookPath("ssh-add"); err != nil {
		return fail("ssh-add is missing: install OpenSSH to check the agent")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh-add", "-L")
	cmd.Env = []string{sshAuthSockEnv + "=" + sock, "PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output() // exit 1 means an agent without keys, and the list is empty then
	var held []string
	for _, line := range strings.Split(string(out), "\n") {
		if pub, ok := publicKeyLine([]byte(line)); ok {
			held = append(held, pub)
		}
	}
	var exit *exec.ExitError
	if err != nil && len(held) == 0 && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return fail("`ssh-add -L` failed: %v", err)
	}
	if want != nil {
		for _, pub := range held {
			if f := strings.Fields(pub); f[0] == want[0] && f[1] == want[1] {
				return []string{want[0] + " " + want[1]}, nil
			}
		}
		return fail("the agent does not hold the key of %s: unlock the agent or add the key, `ssh-add -L` must list it", SigningKeyEnv)
	}
	if len(held) == 0 {
		return fail("the agent holds no key: unlock the agent or add a key")
	}
	// Every key the agent holds is offered, without its comment, once, up to the limit.
	var keys []string
	for _, pub := range held {
		f := strings.Fields(pub)
		k := f[0] + " " + f[1]
		if len(keys) == api.MaxSigningKeys {
			break
		}
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

// agentSigningKeys checks the agent and returns the info of each key it offers.
func agentSigningKeys(ctx context.Context) ([]SigningKeyInfo, error) {
	keys, err := agentKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SigningKeyInfo, 0, len(keys))
	for _, pub := range keys {
		// git takes a literal key and asks the agent to sign with it: no key file exists.
		out = append(out, SigningKeyInfo{Pub: pub, Provided: true, Agent: true, GitKey: "key::" + pub})
	}
	return out, nil
}

// providedSigningKey checks the provided private key file and returns its public key. The
// runner never writes to the file: `ssh-keygen -y` only reads it. An empty passphrase makes a
// protected key fail instead of prompting.
func providedSigningKey(ctx context.Context, path string) (SigningKeyInfo, error) {
	fail := func(format string, args ...any) (SigningKeyInfo, error) {
		return SigningKeyInfo{}, fmt.Errorf("%s=%s: %s", SigningKeyFileEnv, path, fmt.Sprintf(format, args...))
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
	if _, ok := publicKeyLine(head); ok {
		return fail("the file holds a public key. To sign through an SSH agent, set %s (and %s) instead. This variable takes a private key file", AgentSocketEnv, SigningKeyEnv)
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
		return fail("ssh-keygen cannot read it without a passphrase: the file is no OpenSSH private key, or it is passphrase protected. The runner signs unattended and needs an unencrypted key. A key that an SSH agent holds goes through %s", AgentSocketEnv)
	}
	pub := strings.TrimSpace(string(out))
	if fields := strings.Fields(pub); len(fields) < 2 || !strings.HasPrefix(fields[0], "ssh-") {
		return fail("the key is not an OpenSSH key of type ssh-*")
	}
	return SigningKeyInfo{Pub: pub, Provided: true, GitKey: path}, nil
}

// EnsureSigningKey creates the signing key of the device when it is missing and returns
// the public key in the OpenSSH one line form. The key has no passphrase: the runner signs
// unattended, and the file is readable for the user only. A provided key is only checked:
// it is never created, written or removed, and a bad one is no reason to create another.
func EnsureSigningKey(ctx context.Context, dir string) (string, error) {
	if signingProvided() {
		info, err := signingKeyDetails(ctx, dir)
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

// SigningKeyDetails is SigningKey with where the key comes from. With an agent it also
// checks that the agent holds the key.
func SigningKeyDetails(dir string) (SigningKeyInfo, error) {
	return signingKeyDetails(context.Background(), dir)
}

func signingKeyDetails(ctx context.Context, dir string) (SigningKeyInfo, error) {
	keys, err := signingKeys(ctx, dir)
	if err != nil {
		return SigningKeyInfo{}, err
	}
	return keys[0], nil
}

// SigningKeys lists every key the device offers, the first one is the default. A key file and
// the generated key give one key, an SSH agent gives all keys it holds, or the one that
// ARGUS_SIGNING_KEY names. It fails when the device cannot sign.
func SigningKeys(dir string) ([]SigningKeyInfo, error) {
	return signingKeys(context.Background(), dir)
}

// signingKeyFor returns the key the job names. An empty want is the first key of the device. A
// key the device does not offer is an error that says so.
func signingKeyFor(ctx context.Context, dir, want string) (SigningKeyInfo, error) {
	keys, err := signingKeys(ctx, dir)
	if err != nil {
		return SigningKeyInfo{}, err
	}
	if want == "" {
		return keys[0], nil
	}
	for _, k := range keys {
		if sshkey.Same(k.Pub, want) {
			return k, nil
		}
	}
	return SigningKeyInfo{}, fmt.Errorf("the device does not offer the signing key %s of the job", sshkey.Fingerprint(want))
}

func signingKeys(ctx context.Context, dir string) ([]SigningKeyInfo, error) {
	one := func(info SigningKeyInfo, err error) ([]SigningKeyInfo, error) {
		if err != nil {
			return nil, err
		}
		return []SigningKeyInfo{info}, nil
	}
	if err := checkSigningSettings(); err != nil {
		return nil, err
	}
	if path := ProvidedSigningKeyFile(); path != "" {
		return one(providedSigningKey(ctx, path))
	}
	if ProvidedAgentSocket() != "" {
		return agentSigningKeys(ctx)
	}
	return one(generatedSigningKey(dir))
}

// generatedSigningKey reads the key the runner made in its state directory.
func generatedSigningKey(dir string) (SigningKeyInfo, error) {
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
	return SigningKeyInfo{Pub: pub, GitKey: key}, nil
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
	info, err := signingKeyFor(ctx, r.opts.Dir, job.SigningKey)
	if err != nil {
		return "", fmt.Errorf("%w, so its commits cannot be signed.%s", err, signingFix())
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
		config: []string{"gpg.format=ssh", "gpg.ssh.program=ssh-keygen", "user.signingkey=" + info.GitKey},
		env: []string{
			"GIT_AUTHOR_NAME=" + job.Identity.Name, "GIT_AUTHOR_EMAIL=" + job.Identity.Email,
			"GIT_COMMITTER_NAME=" + job.Identity.Name, "GIT_COMMITTER_EMAIL=" + job.Identity.Email,
		},
	}
	if info.Agent {
		// git calls reset the socket. Only the signature of an agent key gets it back.
		sign.env = append(sign.env, sshAuthSockEnv+"="+ProvidedAgentSocket())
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
		if p := commitrules.Check(message, job.Identity.Name, job.Identity.Email); p.Subject != "" {
			return "", fmt.Errorf("commit %s has a subject that is no Conventional Commit: %s. Nothing is pushed. Write every commit subject as `type(scope): subject`", short(sha), p.Subject)
		} else if p.Any() {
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
