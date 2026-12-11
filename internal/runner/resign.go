package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
)

// The re-sign job signs the commits of a branch again, without a session.
//
// The way it takes: it replays the commits from the merge base with the default branch with
// `git commit-tree -S`, one by one. Alternatives and why they were not taken:
//
//   - `git rebase --exec 'git commit --amend --no-edit -S'` needs a work tree and runs hooks
//     and an editor, and it rewrites merge commits only with --rebase-merges.
//   - `git rebase --signoff` adds the sign-off of whoever the configuration names, and it
//     needs a work tree too.
//
// `commit-tree` keeps the tree of each commit by construction. The runner sets the author
// name, email and date from the commit, so they stay. The committer is the identity of the
// job and the committer date is the time of the re-sign: git has no way to keep the old
// committer date on a commit it signs now. The messages stay as they are. Only a missing
// sign-off of the identity is added. A merge commit or a commit of another author ends the
// job before anything is created. The new head replaces the old one with a force push under
// a lease on the head the server knows. Nothing else is ever force pushed.

// resignAuthor is the author of a commit as the raw form names it.
func resignAuthor(raw string) (name, email string, ok bool) {
	head, _, _ := strings.Cut(raw, "\n\n")
	for line := range strings.SplitSeq(head, "\n") {
		v, found := strings.CutPrefix(line, "author ")
		if !found {
			continue
		}
		lt, gt := strings.LastIndex(v, " <"), strings.LastIndex(v, "> ")
		if lt < 0 || gt < lt {
			return "", "", false
		}
		return v[:lt], v[lt+2 : gt], true
	}
	return "", "", false
}

// withSignOff returns the message with the sign-off of the identity as a trailer, and ends it
// with one newline. A message that has the trailer stays as it is.
func withSignOff(message string, id api.GitIdentity) string {
	message = strings.TrimRight(message, " \t\r\n")
	if commitrules.HasSignOffTrailer(message, id.Name, id.Email) {
		return message + "\n"
	}
	lines := strings.Split(message, "\n")
	inTrailers := len(lines) > 0
	i := len(lines) - 1
	for ; i >= 0 && strings.TrimSpace(lines[i]) != ""; i-- {
		inTrailers = inTrailers && trailerRE.MatchString(lines[i])
	}
	inTrailers = inTrailers && i >= 0
	if message != "" && !inTrailers {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, commitrules.SignOff(id.Name, id.Email)), "\n") + "\n"
}

// validateResign checks the fields only the re-sign job reads. The branch is never the base
// branch: the job never force pushes the default branch.
func validateResign(job api.Job) error {
	switch {
	case !validRef(job.Branch):
		return fmt.Errorf("job has an invalid branch %q", job.Branch)
	case job.Branch == job.BaseBranch:
		return fmt.Errorf("job names the base branch %q as the branch to sign again, which is never rewritten", job.Branch)
	case !fullSHARE.MatchString(job.HeadSHA):
		return fmt.Errorf("re-sign job has an invalid head commit %q", job.HeadSHA)
	}
	return nil
}

// resign runs the job. It returns the finish request. Whatever fails before the push leaves the
// remote as it was.
func (r *Runner) resign(ctx context.Context, job api.Job, fin api.FinishRequest,
	fail func(string, ...any) api.FinishRequest) api.FinishRequest {
	info, err := signingKeyFor(ctx, r.opts.Dir, job.SigningKey)
	if err != nil {
		return fail("%v, so its commits cannot be signed.%s", err, signingFix())
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return fail("ssh-keygen is missing on the device, so its commits cannot be signed: install OpenSSH")
	}
	// The ref of the run keeps the new commits until the run ends.
	defer r.removeClone(job)
	tip, base, err := r.fetchForResign(ctx, job)
	if err != nil {
		return fail("%v", err)
	}
	if tip != job.HeadSHA {
		return fail("the branch moved: the remote has %s, the server expected %s. Nothing was changed", short(tip), short(job.HeadSHA))
	}
	head, n, err := r.replaySigned(ctx, job, info, base, tip)
	if err != nil {
		return fail("%v", err)
	}
	var token api.GitToken
	if err := r.client.post(ctx, "/runner/v1/runs/"+job.RunID+"/token", nil, &token); err != nil {
		return fail("get a push token: %v", err)
	}
	remote, err := r.pushRemote(job)
	if err != nil {
		return fail("%v", err)
	}
	// The one force push of the job: this branch, under a lease on the head it read.
	ref := "refs/heads/" + job.Branch
	_, err = r.git(ctx, gitCall{dir: r.cachePath(job.Repository), token: token.Token},
		"push", "--porcelain", "--force-with-lease="+ref+":"+tip, "--", remote, head+":"+ref)
	if err != nil {
		return fail("the push was refused, the branch moved after the job read it or the remote rejected it. Nothing was changed: %s",
			scrub(err.Error(), token.Token, job.Git.Token))
	}
	fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, head
	fin.Result = api.RunResult{Summary: fmt.Sprintf("Signed %d commits again with the key of the profile. The head %s is now %s.",
		n, short(tip), short(head))}
	return fin
}

// fetchForResign updates the cache with the base branch and the branches of the push target. It
// returns the head of the branch as the remote has it and the merge base with the default
// branch.
func (r *Runner) fetchForResign(ctx context.Context, job api.Job) (tip, base string, err error) {
	remote, err := r.remote(job)
	if err != nil {
		return "", "", err
	}
	cache := r.cachePath(job.Repository)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()
	if _, statErr := os.Stat(filepath.Join(cache, "HEAD")); statErr != nil {
		if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
			return "", "", err
		}
		if _, err := r.git(ctx, gitCall{}, "init", "--quiet", "--bare", cache); err != nil {
			return "", "", err
		}
	}
	fetch := gitCall{dir: cache, token: job.Git.Token}
	if _, err := r.git(ctx, fetch, "fetch", "--quiet", "--prune", "--no-tags", "--", remote, originSpec); err != nil {
		return "", "", err
	}
	if job.PushRepository != "" {
		forkRemote, err := r.pushRemote(job)
		if err != nil {
			return "", "", err
		}
		if _, err := r.git(ctx, fetch, "fetch", "--quiet", "--prune", "--no-tags", "--", forkRemote, forkSpec); err != nil {
			return "", "", err
		}
	}
	inCache := gitCall{dir: cache}
	baseRef := "refs/remotes/origin/" + job.BaseBranch
	if _, err := r.git(ctx, inCache, "rev-parse", "--verify", "--quiet", baseRef); err != nil {
		return "", "", fmt.Errorf("base branch %q does not exist on the remote", job.BaseBranch)
	}
	if tip, err = r.git(ctx, inCache, "rev-parse", "--verify", "--quiet", branchRef(job)+"^{commit}"); err != nil {
		return "", "", fmt.Errorf("the branch %q does not exist on the remote", job.Branch)
	}
	if base, err = r.git(ctx, inCache, "merge-base", baseRef, tip); err != nil {
		return "", "", fmt.Errorf("the branch %q has no common history with %q", job.Branch, job.BaseBranch)
	}
	return tip, base, nil
}

// replaySigned creates the commits from base to tip again in the cache, each signed with the
// key of the job. It returns the new head and the number of commits. It refuses a merge commit
// and a commit whose author is not the identity of the job, and it fails when the result does
// not hold the same trees, the same number of commits and signatures that the key verifies.
func (r *Runner) replaySigned(ctx context.Context, job api.Job, info SigningKeyInfo, base, tip string) (string, int, error) {
	c := gitCall{dir: r.cachePath(job.Repository)}
	if merges, err := r.git(ctx, c, "rev-list", "--merges", "--count", base+".."+tip); err != nil {
		return "", 0, err
	} else if merges != "0" {
		return "", 0, fmt.Errorf("the branch holds %s merge commits. Only a linear branch is signed again: rebase it instead of merging", merges)
	}
	count, err := r.git(ctx, c, "rev-list", "--count", base+".."+tip)
	if err != nil {
		return "", 0, err
	}
	total, convErr := strconv.Atoi(count)
	if convErr != nil || total < 1 || total > maxSessionCommits {
		return "", 0, fmt.Errorf("the branch has %s commits, the job signs 1 to %d", count, maxSessionCommits)
	}
	list, err := r.git(ctx, c, "rev-list", "--reverse", base+".."+tip)
	if err != nil {
		return "", 0, err
	}
	commits := strings.Fields(list)
	if len(commits) != total {
		return "", 0, fmt.Errorf("the branch lists %d commits, expected %d", len(commits), total)
	}
	sign := gitCall{
		dir:    c.dir,
		config: []string{"gpg.format=ssh", "gpg.ssh.program=ssh-keygen", "user.signingkey=" + info.GitKey},
		env: []string{
			"GIT_COMMITTER_NAME=" + job.Identity.Name, "GIT_COMMITTER_EMAIL=" + job.Identity.Email,
			// No editor and no prompt, whatever the device has set.
			"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true", "EDITOR=true", "VISUAL=true",
		},
	}
	if info.Agent {
		sign.env = append(sign.env, sshAuthSockEnv+"="+ProvidedAgentSocket())
	}
	parent, oldParent := base, base
	created := make([]string, 0, len(commits))
	for _, sha := range commits {
		sizeText, err := r.git(ctx, c, "cat-file", "-s", sha)
		if err != nil {
			return "", 0, err
		}
		if size, convErr := strconv.Atoi(sizeText); convErr != nil || size > maxMessageBytes {
			return "", 0, fmt.Errorf("commit %s is %s bytes, the limit is %d", short(sha), sizeText, maxMessageBytes)
		}
		raw, err := r.git(ctx, c, "cat-file", "commit", sha)
		if err != nil {
			return "", 0, err
		}
		commit, err := parseCommit(sha, raw)
		if err != nil {
			return "", 0, err
		}
		if len(commit.parents) != 1 || commit.parents[0] != oldParent {
			return "", 0, fmt.Errorf("commit %s does not follow the commit before it, so the history is not linear", short(sha))
		}
		name, email, ok := resignAuthor(raw)
		if !ok {
			return "", 0, fmt.Errorf("commit %s has no readable author", short(sha))
		}
		if name != job.Identity.Name || !strings.EqualFold(email, job.Identity.Email) {
			return "", 0, fmt.Errorf("commit %s was made by %s <%s>, not by the identity of the profile. Only commits of the profile identity are signed again", short(sha), name, email)
		}
		call := sign
		call.env = append(append([]string{}, sign.env...),
			"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email, "GIT_AUTHOR_DATE="+commit.authorDate)
		call.stdin = withSignOff(commit.message, job.Identity)
		signCtx, cancel := context.WithTimeout(ctx, signTimeout)
		next, err := r.git(signCtx, call, "commit-tree", "-S", "-p", parent, commit.tree)
		timedOut := signCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
		cancel()
		if timedOut {
			return "", 0, fmt.Errorf("signing the commit %s took longer than %s. An agent that asks for each signature needs the owner at the device", short(sha), signTimeout)
		}
		if err != nil {
			return "", 0, fmt.Errorf("sign the commit %s with the key of the profile: %w", short(sha), err)
		}
		if !fullSHARE.MatchString(next) {
			return "", 0, fmt.Errorf("git answered %q instead of a commit", next)
		}
		if tree, err := r.git(ctx, c, "rev-parse", "--verify", next+"^{tree}"); err != nil {
			return "", 0, err
		} else if tree != commit.tree {
			return "", 0, fmt.Errorf("the signed copy of commit %s does not hold its tree", short(sha))
		}
		created = append(created, next)
		parent, oldParent = next, sha
	}
	// Fail closed: the same trees, the same number of commits, a new head, and every signature
	// verifies against the key of the job.
	if _, err := r.git(ctx, c, "update-ref", runRef(job.RunID), parent); err != nil {
		return "", 0, err
	}
	oldTree, err := r.git(ctx, c, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil {
		return "", 0, err
	}
	newTree, err := r.git(ctx, c, "rev-parse", "--verify", parent+"^{tree}")
	if err != nil {
		return "", 0, err
	}
	if oldTree != newTree {
		return "", 0, errors.New("the signed commits do not hold the files of the branch")
	}
	if got, err := r.git(ctx, c, "rev-list", "--count", base+".."+parent); err != nil {
		return "", 0, err
	} else if got != count {
		return "", 0, fmt.Errorf("the signed branch has %s commits, the old one has %s", got, count)
	}
	if parent == tip {
		return "", 0, errors.New("the signed head equals the old head, nothing was replaced")
	}
	signers := r.indexPath(job.RunID) + ".signers"
	if err := os.MkdirAll(filepath.Dir(signers), 0o700); err != nil {
		return "", 0, err
	}
	defer func() { _ = os.Remove(signers) }()
	if err := os.WriteFile(signers, []byte(job.Identity.Email+" namespaces=\"git\" "+info.Pub+"\n"), 0o600); err != nil {
		return "", 0, err
	}
	verify := gitCall{dir: c.dir, config: []string{"gpg.format=ssh", "gpg.ssh.program=ssh-keygen", "gpg.ssh.allowedSignersFile=" + signers}}
	for _, sha := range created {
		if _, err := r.git(ctx, verify, "verify-commit", sha); err != nil {
			return "", 0, fmt.Errorf("the signature of commit %s does not verify against the key of the profile: %w", short(sha), err)
		}
	}
	return parent, len(created), nil
}
