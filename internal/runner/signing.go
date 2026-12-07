package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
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

// EnsureSigningKey creates the signing key of the device when it is missing and returns
// the public key in the OpenSSH one line form. The key has no passphrase: the runner signs
// unattended, and the file is readable for the user only.
func EnsureSigningKey(ctx context.Context, dir string) (string, error) {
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
	key := filepath.Join(dir, signingKeyFile)
	if fi, err := os.Stat(key); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("the device has no signing key")
	}
	b, err := os.ReadFile(key + ".pub")
	if err != nil {
		return "", errors.New("the device has no public signing key")
	}
	pub := strings.TrimSpace(string(b))
	if fields := strings.Fields(pub); len(fields) < 2 || !strings.HasPrefix(fields[0], "ssh-") {
		return "", errors.New("the public signing key is not an OpenSSH key")
	}
	return pub, nil
}

var (
	// coAuthorRE matches a co-author trailer in any case.
	coAuthorRE = regexp.MustCompile(`(?i)^\s*co-authored-by\s*:`)
	// generatedRE matches an attribution line such as "Generated with Claude Code" or
	// "🤖 Generated with [Claude Code](https://...)".
	generatedRE = regexp.MustCompile(`(?i)^\s*(\x{1F916}\s*)?generated with\s+\S`)
	trailerRE   = regexp.MustCompile(`^[A-Za-z0-9-]+: \S`)
	rawDateRE   = regexp.MustCompile(`^\d+ [+-]\d{4}$`)
)

// cleanMessage applies the owner rules to a commit message: no co-author trailer, no
// generated-with line, and a sign-off of the identity. The rest stays as it is.
func cleanMessage(message string, id api.GitIdentity) string {
	signOff := "Signed-off-by: " + id.Name + " <" + id.Email + ">"
	var lines []string
	signed, dropped := false, false
	for _, line := range strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n") {
		if coAuthorRE.MatchString(line) || generatedRE.MatchString(line) {
			dropped = true
			continue
		}
		// A removed line leaves no double blank line behind.
		if dropped && line == "" && len(lines) > 0 && lines[len(lines)-1] == "" {
			continue
		}
		dropped = false
		if strings.EqualFold(strings.TrimSpace(line), signOff) {
			signed = true
		}
		lines = append(lines, line)
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if !signed {
		// The sign-off joins a trailer block that ends the message. A subject line alone is
		// no trailer block.
		inTrailers := len(lines) > 0
		i := len(lines) - 1
		for ; i >= 0 && lines[i] != ""; i-- {
			inTrailers = inTrailers && trailerRE.MatchString(lines[i])
		}
		inTrailers = inTrailers && i >= 0
		if len(lines) > 0 && !inTrailers {
			lines = append(lines, "")
		}
		lines = append(lines, signOff)
	}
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
	return c, nil
}

// signCommits re-creates the commits of a session, from start to head, in the cache: the
// same trees and author dates, the identity of the job as author and committer, cleaned
// messages, each signed with the key of the device. It returns the new head. The history
// of a session must be linear.
func (r *Runner) signCommits(ctx context.Context, job api.Job, start, head string) (string, error) {
	keyFile := filepath.Join(r.opts.Dir, signingKeyFile)
	pub, err := SigningKey(r.opts.Dir)
	if err != nil {
		return "", fmt.Errorf("%w, so its commits cannot be signed. Run `argus-runner signing-key` on the device", err)
	}
	c := gitCall{dir: r.cachePath(job.Repository)}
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
	parent := start
	for _, sha := range strings.Fields(list) {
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
		call.stdin = cleanMessage(commit.message, job.Identity)
		parent, err = r.git(ctx, call, "commit-tree", "-S", "-p", parent, commit.tree)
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
