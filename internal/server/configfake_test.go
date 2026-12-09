package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/github"
)

// fakeConfigRepo is one configuration repository of the fake GitHub. A test sets the fields
// through fakeGitHub.config. It holds no host state: the archives are built in memory.
type fakeConfigRepo struct {
	defaultBranch string
	// tags are listed in this order. tagsETag is the ETag of the list: a request that sends it
	// gets a 304.
	tags     []github.Tag
	tagsETag string
	head     string
	// trees maps a commit to its files. A file with the prefix "exec:" in the name is not special.
	trees map[string]map[string]string
	// hidden makes the repository invisible to the token: every call gives ErrNotFound.
	hidden bool
	// failTarball fails every download of an archive.
	failTarball error
	// block holds Repo until it is closed or the context ends. entered is told when a call blocks.
	block   chan struct{}
	entered chan struct{}
	// panicInRepo makes Repo panic. repoErr makes it fail with that error.
	panicInRepo bool
	repoErr     error
	// parent makes the repository a fork of that repository. noPush withholds the push permission.
	parent string
	noPush bool

	// The counters of the calls.
	repoCalls     int
	tagsETagsSeen []string
	tarballs      []string
}

// config returns the fake repository of a name and makes it on first use.
func (f *fakeGitHub) config(name string) *fakeConfigRepo {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configs == nil {
		f.configs = map[string]*fakeConfigRepo{}
	}
	r, ok := f.configs[name]
	if !ok {
		r = &fakeConfigRepo{defaultBranch: "main", trees: map[string]map[string]string{}}
		f.configs[name] = r
	}
	return r
}

// editConfig changes a fake repository under the lock of the fake.
func (f *fakeGitHub) editConfig(name string, change func(r *fakeConfigRepo)) {
	r := f.config(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	change(r)
}

// seenConfig reads a fake repository under the lock of the fake.
func (f *fakeGitHub) seenConfig(name string, read func(r *fakeConfigRepo)) {
	f.editConfig(name, read)
}

// fakeSHA is a commit id for a number.
func fakeSHA(n int) string { return fmt.Sprintf("%040x", n) }

// validConfigFiles is the smallest valid configuration repository, plus extra files.
func validConfigFiles(extra map[string]string) map[string]string {
	files := map[string]string{
		"argus.yaml":             "version: 1\n",
		"AGENTS.md":              "# Rules\n\nWrite tests.\n",
		"skills/review/SKILL.md": "---\nname: review\ndescription: How to review a change\nmetadata:\n  argus-tags: review\n---\n\nRead the diff first.\n",
	}
	for k, v := range extra {
		if v == "" {
			delete(files, k)
			continue
		}
		files[k] = v
	}
	return files
}

func (f *fakeGitHub) lookupConfig(repo string) (*fakeConfigRepo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.configs[repo]
	if !ok || r.hidden {
		return nil, github.ErrNotFound
	}
	return r, nil
}

func (f *fakeGitHub) Repo(ctx context.Context, repo string) (github.RepoInfo, error) {
	r, err := f.lookupConfig(repo)
	if err != nil {
		return github.RepoInfo{}, err
	}
	f.mu.Lock()
	r.repoCalls++
	block, entered, branch := r.block, r.entered, r.defaultBranch
	parent, noPush := r.parent, r.noPush
	doPanic, failure := r.panicInRepo, r.repoErr
	f.mu.Unlock()
	if doPanic {
		panic("secret content of a repository")
	}
	if failure != nil {
		return github.RepoInfo{}, failure
	}
	if block != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-block:
		case <-ctx.Done():
			return github.RepoInfo{}, ctx.Err()
		}
	}
	return github.RepoInfo{FullName: repo, DefaultBranch: branch, Fork: parent != "", Parent: parent, CanPush: !noPush}, nil
}

func (f *fakeGitHub) Tags(_ context.Context, repo, etag string) (github.TagList, error) {
	r, err := f.lookupConfig(repo)
	if err != nil {
		return github.TagList{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r.tagsETagsSeen = append(r.tagsETagsSeen, etag)
	if etag != "" && etag == r.tagsETag {
		return github.TagList{ETag: etag, NotModified: true}, nil
	}
	tags := append([]github.Tag(nil), r.tags...)
	truncated := len(tags) > github.MaxTags
	if truncated {
		tags = tags[:github.MaxTags]
	}
	return github.TagList{Tags: tags, ETag: r.tagsETag, Truncated: truncated}, nil
}

func (f *fakeGitHub) BranchHead(_ context.Context, repo, branch string) (string, error) {
	f.mu.Lock()
	// A branch a session pushed. The fake keeps one head per branch name, whatever the repository.
	if sha, ok := f.heads[branch]; ok && f.headErr == nil {
		f.mu.Unlock()
		return sha, nil
	}
	if f.headErr != nil {
		err := f.headErr
		f.mu.Unlock()
		return "", err
	}
	t, isTarget := f.repoTrees[repo]
	f.mu.Unlock()
	if isTarget {
		f.mu.Lock()
		defer f.mu.Unlock()
		return t.head, nil
	}
	r, err := f.lookupConfig(repo)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.head == "" {
		return "", github.ErrNotFound
	}
	return r.head, nil
}

func (f *fakeGitHub) Tarball(_ context.Context, repo, sha string, _ int64) (io.ReadCloser, error) {
	r, err := f.lookupConfig(repo)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r.tarballs = append(r.tarballs, sha)
	if r.failTarball != nil {
		return nil, r.failTarball
	}
	files, ok := r.trees[sha]
	if !ok {
		return nil, github.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(buildTarball(sha, files))), nil
}

// buildTarball makes the archive GitHub serves: a gzip compressed tar with one wrapping directory.
func buildTarball(sha string, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	wrap := "acme-config-" + sha[:7]
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	_ = tw.WriteHeader(&tar.Header{Name: wrap + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	made := map[string]bool{}
	for _, n := range names {
		parts := strings.Split(n, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if !made[dir] {
				made[dir] = true
				_ = tw.WriteHeader(&tar.Header{Name: wrap + "/" + dir + "/", Typeflag: tar.TypeDir, Mode: 0o755})
			}
		}
		_ = tw.WriteHeader(&tar.Header{Name: wrap + "/" + n, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[n]))})
		_, _ = tw.Write([]byte(files[n]))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}
