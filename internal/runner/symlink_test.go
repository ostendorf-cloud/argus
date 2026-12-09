//go:build unix

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIn runs git with the cache as git directory, a work tree and an index of its own.
func gitIn(t *testing.T, cache, work, index string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GIT_DIR="+cache, "GIT_WORK_TREE="+work, "GIT_INDEX_FILE="+index)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// The work item "Prepare this repository" asks for a symbolic link: .claude/skills points at
// ../.agents/skills. The commit of the session is re-created and signed, and the work tree is
// compared with the commit. Both must keep the link a link.
func TestACommittedSymlinkSurvivesSigningAndTheWorkTreeCheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	ctx := context.Background()
	e := newEnv(t, "commit")
	job := e.job(stepImplement)
	start, err := e.runner.prepare(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	cache, work := e.runner.cachePath(job.Repository), e.runner.workPath(job.RunID)

	// What a session leaves: the directories, an empty .gitkeep and the link.
	for _, dir := range []string{".agents/skills", ".claude"} {
		if err := os.MkdirAll(filepath.Join(work, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, ".agents/skills/.gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, ".claude/skills")
	if err := os.Symlink("../.agents/skills", link); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(t.TempDir(), "index")
	gitIn(t, cache, work, index, "read-tree", start)
	gitIn(t, cache, work, index, "add", ".agents/skills/.gitkeep", ".claude/skills")
	tree := gitIn(t, cache, work, index, "write-tree")
	if got := gitIn(t, cache, work, index, "ls-tree", tree, ".claude/skills"); !strings.HasPrefix(got, "120000 blob ") {
		t.Fatalf("the session tree holds %q, want a link", got)
	}
	s := sessionCommitter{t: t, cache: cache, tree: tree}
	head := s.commit(start, []byte("chore: add the agent files\n"))

	// The commit is re-created and signed. The link stays a link with its target.
	signed, err := e.runner.signCommits(ctx, job, start, head)
	if err != nil {
		t.Fatalf("signCommits: %v", err)
	}
	entry := gitIn(t, cache, work, index, "ls-tree", signed, ".claude/skills")
	if !strings.HasPrefix(entry, "120000 blob ") {
		t.Fatalf("the signed commit holds %q, want a link", entry)
	}
	blob := strings.Fields(entry)[2]
	if target := gitIn(t, cache, work, index, "cat-file", "blob", blob); target != "../.agents/skills" {
		t.Fatalf("the target of the link = %q", target)
	}

	// The work tree matches the signed commit, the link included.
	differs, err := e.runner.worktreeDiffers(ctx, job, signed, true)
	if err != nil || differs {
		t.Fatalf("worktreeDiffers = %v, %v, want a work tree that matches", differs, err)
	}
	// A link with another target is a difference.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", link); err != nil {
		t.Fatal(err)
	}
	if differs, err = e.runner.worktreeDiffers(ctx, job, signed, true); err != nil || !differs {
		t.Fatalf("worktreeDiffers with another target = %v, %v, want a difference", differs, err)
	}
	// So is a regular file with the text of the target.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("../.agents/skills"), 0o644); err != nil {
		t.Fatal(err)
	}
	if differs, err = e.runner.worktreeDiffers(ctx, job, signed, true); err != nil || !differs {
		t.Fatalf("worktreeDiffers with a file for the link = %v, %v, want a difference", differs, err)
	}
}
