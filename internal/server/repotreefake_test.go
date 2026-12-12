package server

import (
	"context"
	gitsha "crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/github"
)

// linkPrefix in the content of a fake file makes it a symbolic link. The rest is its target.
const linkPrefix = "@link "

// fakeRepoTree is the tree of a target repository in the fake GitHub. It holds no host state.
type fakeRepoTree struct {
	// files maps a path to its content. A content that starts with linkPrefix is a link.
	files map[string]string
	// refFiles gives a ref, such as a commit sha, a tree of its own.
	refFiles map[string]map[string]string
	head     string
	// truncated makes the tree answer carry the truncated flag.
	truncated bool
	// treeErr fails Tree, blobErr fails Blob.
	treeErr, blobErr error
	// block holds Tree until it is closed or the context ends. entered is told when a call blocks.
	block   chan struct{}
	entered chan struct{}
	// panicInTree makes Tree panic.
	panicInTree bool

	// The counters of the calls.
	treeCalls     int
	treeETagsSeen []string
	blobCalls     []string
}

func blobSHAOf(content string) string {
	sum := gitsha.Sum([]byte("blob " + fmt.Sprint(len(content)) + "\x00" + content))
	return hex.EncodeToString(sum[:])
}

// treeETag is the ETag of the tree answer: it changes when any path, mode or content does.
func (t *fakeRepoTree) treeETag() string {
	paths := make([]string, 0, len(t.files))
	for p := range t.files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := gitsha.New()
	for _, p := range paths {
		_, _ = fmt.Fprintf(h, "%s\x00%s\n", p, blobSHAOf(t.files[p]))
	}
	return `"` + hex.EncodeToString(h.Sum(nil)) + `"`
}

// repoTree returns the fake tree of a repository and makes it on first use.
func (f *fakeGitHub) repoTree(name string) *fakeRepoTree {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repoTrees == nil {
		f.repoTrees = map[string]*fakeRepoTree{}
	}
	t, ok := f.repoTrees[name]
	if !ok {
		t = &fakeRepoTree{files: map[string]string{}, head: fakeSHA(1000)}
		f.repoTrees[name] = t
	}
	return t
}

// editTree changes a fake tree under the lock of the fake.
func (f *fakeGitHub) editTree(name string, change func(t *fakeRepoTree)) {
	t := f.repoTree(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	change(t)
}

func (f *fakeGitHub) Tree(ctx context.Context, repo, ref, etag string) (github.TreeResult, error) {
	f.mu.Lock()
	t, ok := f.repoTrees[repo]
	if !ok {
		// A configuration repository shows the files of the commit.
		cfg, isConfig := f.configs[repo]
		if !isConfig || cfg.hidden {
			f.mu.Unlock()
			return github.TreeResult{}, github.ErrNotFound
		}
		files, ok := cfg.trees[ref]
		f.mu.Unlock()
		if !ok {
			return github.TreeResult{}, github.ErrNotFound
		}
		out := github.TreeResult{SHA: ref}
		for p, content := range files {
			out.Entries = append(out.Entries, github.TreeEntry{Path: p, Mode: github.ModeFile, Type: "blob", SHA: blobSHAOf(content), Size: int64(len(content))})
		}
		return out, nil
	}
	t.treeCalls++
	t.treeETagsSeen = append(t.treeETagsSeen, etag)
	block, entered, doPanic, failure := t.block, t.entered, t.panicInTree, t.treeErr
	f.mu.Unlock()
	if doPanic {
		panic("secret content of a repository")
	}
	if failure != nil {
		return github.TreeResult{}, failure
	}
	if block != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-block:
		case <-ctx.Done():
			return github.TreeResult{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	current := t.treeETag()
	if etag != "" && etag == current {
		return github.TreeResult{ETag: etag, NotModified: true}, nil
	}
	out := github.TreeResult{SHA: fakeSHA(7), ETag: current, Truncated: t.truncated}
	// A ref with a tree of its own, for example the head commit of a branch, shows that tree.
	files := t.files
	if own, ok := t.refFiles[ref]; ok {
		files = own
	}
	dirs := map[string]bool{}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		content := files[p]
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if !dirs[dir] {
				dirs[dir] = true
				out.Entries = append(out.Entries, github.TreeEntry{Path: dir, Mode: github.ModeTree, Type: "tree", SHA: fakeSHA(8)})
			}
		}
		mode := github.ModeFile
		if strings.HasPrefix(content, linkPrefix) {
			mode, content = github.ModeSymlink, strings.TrimPrefix(content, linkPrefix)
		}
		out.Entries = append(out.Entries, github.TreeEntry{Path: p, Mode: mode, Type: "blob", SHA: blobSHAOf(files[p]), Size: int64(len(content))})
	}
	return out, nil
}

func (f *fakeGitHub) Blob(_ context.Context, repo, sha string, limit int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.repoTrees[repo]
	if !ok {
		if cfg, isConfig := f.configs[repo]; isConfig && !cfg.hidden {
			for _, files := range cfg.trees {
				for _, content := range files {
					if blobSHAOf(content) == sha && int64(len(content)) <= limit {
						return []byte(content), nil
					}
				}
			}
		}
		return nil, github.ErrNotFound
	}
	t.blobCalls = append(t.blobCalls, sha)
	if t.blobErr != nil {
		return nil, t.blobErr
	}
	for _, content := range t.files {
		if blobSHAOf(content) == sha {
			content = strings.TrimPrefix(content, linkPrefix)
			if int64(len(content)) > limit {
				return nil, github.ErrTooLarge
			}
			return []byte(content), nil
		}
	}
	return nil, github.ErrNotFound
}
