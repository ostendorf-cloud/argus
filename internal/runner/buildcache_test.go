//go:build unix

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

var bg = context.Background()

func newCacheRunner(t *testing.T) *Runner {
	t.Helper()
	return &Runner{opts: Options{Dir: t.TempDir()}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestBuildCacheNameIsSafeAndUnambiguous(t *testing.T) {
	good := map[string]string{
		"acme/widget":    "acme+widget",
		"Acme/Widget":    "acme+widget",
		"a-b/c_d.e":      "a-b+c_d.e",
		"acme/widget.go": "acme+widget.go",
	}
	for in, want := range good {
		got, err := buildCacheName(in)
		if err != nil || got != want {
			t.Errorf("buildCacheName(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "acme", "/widget", "acme/", "acme/widget/x", "../widget", "acme/..", "acme/.hidden", ".acme/widget",
		"-acme/widget", "acme/-widget", "acme/wid get", "acme/wid\nget", "acme/wid\x00get", "acme/wid+get", "acme+x/widget",
		"acme\\widget/x", "acme/" + strings.Repeat("a", 250),
	} {
		if got, err := buildCacheName(in); err == nil {
			t.Errorf("buildCacheName(%q) = %q, want an error", in, got)
		}
	}
	// A name never holds a separator, so it cannot leave the cache root.
	for in := range good {
		got, _ := buildCacheName(in)
		if got != filepath.Base(got) || got == "." || got == ".." || strings.HasPrefix(got, ".") {
			t.Errorf("name %q is not a plain file name", got)
		}
	}
	// "a+b/c" and "a/b+c" would clash with a plain join, and both are refused or distinct.
	x, _ := buildCacheName("a/b-c")
	y, _ := buildCacheName("a-b/c")
	if x == y {
		t.Fatalf("two repositories share the name %q", x)
	}
}

func TestBuildCacheEnvPointsEveryToolIntoTheCache(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache", "acme+widget")
	env := buildCacheEnv(dir)
	want := map[string]string{
		"GOCACHE":               "go-build",
		"GOMODCACHE":            "go-mod",
		"npm_config_cache":      "npm",
		"pnpm_config_store_dir": "pnpm-store",
		"pnpm_config_cache_dir": "pnpm-cache",
		"PIP_CACHE_DIR":         "pip",
		"CARGO_HOME":            "cargo",
	}
	if len(env) != len(want) {
		t.Fatalf("env = %v", env)
	}
	for name, sub := range want {
		if env[name] != filepath.Join(dir, sub) || !filepath.IsAbs(env[name]) {
			t.Errorf("%s = %q, want %q", name, env[name], filepath.Join(dir, sub))
		}
		if !slices.Contains(cacheSubdirs, sub) {
			t.Errorf("%s is not created for %s", sub, name)
		}
	}
}

func TestOpenBuildCacheCreatesPrivateDirectories(t *testing.T) {
	r := newCacheRunner(t)
	l, err := r.openBuildCache(bg, "Acme/Widget")
	if err != nil {
		t.Fatal(err)
	}
	defer l.release()
	root := BuildCacheRoot(r.opts.Dir)
	if l.dir != filepath.Join(root, "acme+widget") {
		t.Fatalf("dir = %s", l.dir)
	}
	for _, d := range []string{root, filepath.Join(root, buildCacheLocks), l.dir} {
		if fi, err := os.Lstat(d); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v, %v", d, fi, err)
		}
	}
	for _, sub := range cacheSubdirs {
		if fi, err := os.Lstat(filepath.Join(l.dir, sub)); err != nil || !fi.IsDir() {
			t.Fatalf("%s: %v, %v", sub, fi, err)
		}
	}
	// Another session of the same repository shares the cache, also at the same time.
	l2, err := r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	defer l2.release()
	if l2.dir != l.dir {
		t.Fatalf("two sessions of one repository got %s and %s", l.dir, l2.dir)
	}
	// Another repository gets its own.
	l3, err := r.openBuildCache(bg, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	defer l3.release()
	if l3.dir == l.dir {
		t.Fatal("two repositories share a cache")
	}
	if _, err := r.openBuildCache(bg, "../etc/passwd"); err == nil {
		t.Fatal("a hostile repository name was accepted")
	}
}

func TestOpenBuildCacheRefusesLinksAndOpenModes(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("the cache root is a link", func(t *testing.T) {
		r := newCacheRunner(t)
		if err := os.Symlink(outside, BuildCacheRoot(r.opts.Dir)); err != nil {
			t.Fatal(err)
		}
		_, err := r.openBuildCache(bg, "acme/widget")
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("err = %v, want a refusal of the link", err)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 1 {
			t.Fatalf("the runner wrote through the link: %v", entries)
		}
	})
	t.Run("the repository directory is a link", func(t *testing.T) {
		r := newCacheRunner(t)
		root := BuildCacheRoot(r.opts.Dir)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "acme+widget")); err != nil {
			t.Fatal(err)
		}
		_, err := r.openBuildCache(bg, "acme/widget")
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("err = %v, want a refusal of the link", err)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 1 {
			t.Fatalf("the runner wrote through the link: %v", entries)
		}
		// The refused job holds no lock: a removal of the cache is not blocked.
		if _, ok, err := tryExclusive(root, "acme+widget"); err != nil || !ok {
			t.Fatalf("the lock is still held: %v, %v", ok, err)
		}
	})
	t.Run("the lock file is a link", func(t *testing.T) {
		r := newCacheRunner(t)
		locks := filepath.Join(BuildCacheRoot(r.opts.Dir), buildCacheLocks)
		if err := os.MkdirAll(locks, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "keep"), filepath.Join(locks, "acme+widget")); err != nil {
			t.Fatal(err)
		}
		if _, err := r.openBuildCache(bg, "acme/widget"); err == nil {
			t.Fatal("a link as lock file was followed")
		}
	})
	t.Run("a directory others can write to", func(t *testing.T) {
		r := newCacheRunner(t)
		root := BuildCacheRoot(r.opts.Dir)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root, 0o777); err != nil {
			t.Fatal(err)
		}
		if _, err := r.openBuildCache(bg, "acme/widget"); err == nil || !strings.Contains(err.Error(), "other users") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a link or a file in place of a tool directory is replaced", func(t *testing.T) {
		r := newCacheRunner(t)
		l, err := r.openBuildCache(bg, "acme/widget")
		if err != nil {
			t.Fatal(err)
		}
		l.release()
		goBuild, npm := filepath.Join(l.dir, "go-build"), filepath.Join(l.dir, "npm")
		for _, p := range []string{goBuild, npm} {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outside, goBuild); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(npm, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		l, err = r.openBuildCache(bg, "acme/widget")
		if err != nil {
			t.Fatal(err)
		}
		defer l.release()
		for _, p := range []string{goBuild, npm} {
			if fi, err := os.Lstat(p); err != nil || !fi.IsDir() {
				t.Fatalf("%s: %v, %v", p, fi, err)
			}
		}
		if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
			t.Fatalf("the target of the link was touched: %v", err)
		}
	})
}

// cacheFixture lays out a state directory with caches of known size and age.
type cacheFixture struct{ r *Runner }

func (f cacheFixture) add(t *testing.T, repository string, size int, age time.Duration) {
	t.Helper()
	name, err := buildCacheName(repository)
	if err != nil {
		t.Fatal(err)
	}
	root := BuildCacheRoot(f.r.opts.Dir)
	for _, d := range []string{filepath.Join(root, buildCacheLocks), filepath.Join(root, name, "go-build")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, name, "go-build", "blob"), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	f.age(t, name, age)
}

func (f cacheFixture) age(t *testing.T, name string, age time.Duration) {
	t.Helper()
	lock := lockPath(BuildCacheRoot(f.r.opts.Dir), name)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(lock, when, when); err != nil {
		t.Fatal(err)
	}
}

func (f cacheFixture) has(name string) bool {
	_, err := os.Lstat(filepath.Join(BuildCacheRoot(f.r.opts.Dir), name))
	return err == nil
}

func TestSizeLimitRemovesTheLeastRecentlyUsedCachesButNeverAPinnedOrBusyOne(t *testing.T) {
	r := newCacheRunner(t)
	r.opts.CacheLimit = 250
	f := cacheFixture{r}
	f.add(t, "acme/oldest-idle", 100, 3*time.Hour)
	f.add(t, "acme/newest-idle", 100, 1*time.Hour)
	f.add(t, "acme/middle-idle", 100, 2*time.Hour)
	f.add(t, "acme/pinned", 100, 4*time.Hour)
	// A running session of this repository holds the shared lock. Its cache is the least
	// recently used one of all.
	busy, err := r.openBuildCache(bg, "acme/busy")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.release()
	if err := os.WriteFile(filepath.Join(busy.dir, "go-build", "blob"), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	f.age(t, busy.name, 5*time.Hour)

	r.enforceCacheLimit("acme+pinned")

	// 600 bytes, limit 250: the busy and the pinned cache stay, then the oldest idle ones go
	// until the rest fits or only protected ones are left.
	if !f.has("acme+busy") || !f.has("acme+pinned") {
		t.Fatal("a cache in use or pinned was removed")
	}
	if f.has("acme+oldest-idle") || f.has("acme+middle-idle") || f.has("acme+newest-idle") {
		t.Fatal("an idle cache is left although the total is above the limit")
	}

	// Under the limit nothing is removed.
	r.opts.CacheLimit = 1 << 20
	f.add(t, "acme/again", 100, time.Hour)
	r.enforceCacheLimit("acme+pinned")
	if !f.has("acme+again") {
		t.Fatal("a cache below the limit was removed")
	}
	// A negative limit means none.
	r.opts.CacheLimit = -1
	r.enforceCacheLimit("acme+pinned")
	if !f.has("acme+again") || !f.has("acme+pinned") {
		t.Fatal("caches were removed without a limit")
	}
}

func TestSizeLimitWalksAnIdleCacheOnlyOnceUntilASessionUsesIt(t *testing.T) {
	r := newCacheRunner(t)
	r.opts.CacheLimit = 1 << 20
	f := cacheFixture{r}
	f.add(t, "acme/a", 100, 3*time.Hour)
	f.add(t, "acme/b", 100, 2*time.Hour)

	walks := map[string]int{}
	old := measureFn
	measureFn = func(dir string) int64 {
		walks[filepath.Base(dir)]++
		return old(dir)
	}
	t.Cleanup(func() { measureFn = old })

	r.enforceCacheLimit("acme+b")
	r.enforceCacheLimit("acme+b")
	r.enforceCacheLimit("acme+b")
	if walks["acme+a"] != 1 || walks["acme+b"] != 1 {
		t.Fatalf("walks after three passes = %v, want one each", walks)
	}

	// A session uses the cache of a and ends. The lock file has a new time, so the next pass
	// measures a again and sees the files the session wrote.
	lease, err := r.openBuildCache(bg, "acme/a")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lease.dir, "go-build", "more"), make([]byte, 400), 0o600); err != nil {
		t.Fatal(err)
	}
	r.enforceCacheLimit("acme+b")
	// While it runs, the pass reuses the last size and does not walk.
	if walks["acme+a"] != 1 {
		t.Fatalf("a cache in use was walked: %v", walks)
	}
	lease.release()
	r.opts.CacheLimit = 450
	r.enforceCacheLimit("acme+b")
	if walks["acme+a"] != 2 {
		t.Fatalf("a cache that a session used was not measured again: %v", walks)
	}
	// 500 bytes in a and 100 in b with the limit 450: b is pinned, so a goes.
	if f.has("acme+a") {
		t.Fatal("the size that the session added was not counted")
	}
	r.enforceCacheLimit("acme+b")
	if walks["acme+b"] != 1 {
		t.Fatalf("the pinned cache was walked again: %v", walks)
	}
}

func TestSizeLimitStopsWhenTheTotalFits(t *testing.T) {
	r := newCacheRunner(t)
	r.opts.CacheLimit = 250
	f := cacheFixture{r}
	f.add(t, "acme/a", 100, 4*time.Hour)
	f.add(t, "acme/b", 100, 3*time.Hour)
	f.add(t, "acme/c", 100, 2*time.Hour)
	f.add(t, "acme/d", 100, 1*time.Hour)
	r.enforceCacheLimit("acme+d")
	if f.has("acme+a") || f.has("acme+b") || !f.has("acme+c") || !f.has("acme+d") {
		t.Fatalf("a=%v b=%v c=%v d=%v, want the two oldest removed and no more", f.has("acme+a"), f.has("acme+b"), f.has("acme+c"), f.has("acme+d"))
	}
}

// makeReadOnlyTree builds what the Go module cache looks like: read only files in read only
// directories, and a link to a directory outside the cache.
func makeReadOnlyTree(t *testing.T, dir, outside string) {
	t.Helper()
	pkg := filepath.Join(dir, "go-mod", "example.com", "mod@v1.0.0", "sub")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "file.go"), []byte("package sub\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "go-mod", "example.com", "mod@v1.0.0", "escape")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{pkg, filepath.Dir(pkg), filepath.Join(dir, "go-mod", "example.com")} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClearRemovesReadOnlyTreesWithoutFollowingLinks(t *testing.T) {
	r := newCacheRunner(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	f := cacheFixture{r}
	f.add(t, "acme/widget", 10, time.Hour)
	f.add(t, "acme/other", 10, time.Hour)
	makeReadOnlyTree(t, filepath.Join(BuildCacheRoot(r.opts.Dir), "acme+widget"), outside)

	res, err := ClearBuildCaches(r.opts.Dir, "Acme/Widget")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cleared) != 1 || res.Cleared[0].Repository != "acme/widget" || len(res.Busy) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if f.has("acme+widget") || !f.has("acme+other") {
		t.Fatal("clear removed the wrong caches")
	}
	if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o750 {
		t.Fatalf("the directory behind the link changed: %v, %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatalf("the target of the link was removed: %v", err)
	}

	// All of them.
	makeReadOnlyTree(t, filepath.Join(BuildCacheRoot(r.opts.Dir), "acme+other"), outside)
	res, err = ClearBuildCaches(r.opts.Dir, "")
	if err != nil || len(res.Cleared) != 1 || f.has("acme+other") {
		t.Fatalf("clear all: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatalf("the target of the link was removed: %v", err)
	}
	// Nothing left, and a state directory without caches is no error.
	if res, err := ClearBuildCaches(r.opts.Dir, ""); err != nil || len(res.Cleared) != 0 {
		t.Fatalf("clear again: %+v, %v", res, err)
	}
	if res, err := ClearBuildCaches(t.TempDir(), "acme/widget"); err != nil || len(res.Cleared) != 0 {
		t.Fatalf("clear without a cache root: %+v, %v", res, err)
	}
	if _, err := ClearBuildCaches(r.opts.Dir, "../x/y"); err == nil {
		t.Fatal("a hostile name was accepted")
	}
}

func TestClearRefusesACacheThatASessionUses(t *testing.T) {
	r := newCacheRunner(t)
	l, err := r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	f := cacheFixture{r}
	f.add(t, "acme/idle", 10, time.Hour)
	if err := os.WriteFile(filepath.Join(l.dir, "go-build", "blob"), make([]byte, 10), 0o600); err != nil {
		t.Fatal(err)
	}

	caches, err := ListBuildCaches(r.opts.Dir)
	if err != nil || len(caches) != 2 {
		t.Fatalf("list = %+v, %v", caches, err)
	}
	for _, c := range caches {
		if c.InUse != (c.Repository == "acme/widget") || c.Size != 10 {
			t.Fatalf("cache = %+v", c)
		}
	}

	res, err := ClearBuildCaches(r.opts.Dir, "acme/widget")
	if err != nil || len(res.Cleared) != 0 || len(res.Busy) != 1 {
		t.Fatalf("clear of a busy cache: %+v, %v", res, err)
	}
	res, err = ClearBuildCaches(r.opts.Dir, "")
	if err != nil || len(res.Cleared) != 1 || res.Cleared[0].Repository != "acme/idle" || len(res.Busy) != 1 {
		t.Fatalf("clear all: %+v, %v", res, err)
	}
	if !f.has("acme+widget") {
		t.Fatal("the cache of a running session was removed")
	}

	l.release()
	res, err = ClearBuildCaches(r.opts.Dir, "acme/widget")
	if err != nil || len(res.Cleared) != 1 || f.has("acme+widget") {
		t.Fatalf("clear after the session: %+v, %v", res, err)
	}
	// The lock file goes with the cache. A later session creates a new one and takes the lock
	// on that file.
	if _, err := os.Stat(lockPath(BuildCacheRoot(r.opts.Dir), "acme+widget")); !os.IsNotExist(err) {
		t.Fatalf("the lock file is still there: %v", err)
	}
	l, err = r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	defer l.release()
	if res, err := ClearBuildCaches(r.opts.Dir, "acme/widget"); err != nil || len(res.Busy) != 1 {
		t.Fatalf("clear of the new session's cache: %+v, %v", res, err)
	}
}

func TestEvictionRemovesTheLockFileToo(t *testing.T) {
	r := newCacheRunner(t)
	r.opts.CacheLimit = 50
	f := cacheFixture{r}
	f.add(t, "acme/old", 100, 2*time.Hour)
	f.add(t, "acme/new", 10, time.Hour)
	r.enforceCacheLimit("acme+new")
	if f.has("acme+old") {
		t.Fatal("the old cache is still there")
	}
	if _, err := os.Stat(lockPath(BuildCacheRoot(r.opts.Dir), "acme+old")); !os.IsNotExist(err) {
		t.Fatalf("the lock file of the evicted cache is still there: %v", err)
	}
}

// A session that waits for a removal and gets the lock after the lock file is gone must
// lock the new file, or a later removal would not see the session.
func TestASessionThatWaitedForARemovalLocksTheNewLockFile(t *testing.T) {
	r := newCacheRunner(t)
	f := cacheFixture{r}
	f.add(t, "acme/widget", 10, time.Hour)
	root := BuildCacheRoot(r.opts.Dir)
	ex, ok, err := tryExclusive(root, "acme+widget")
	if err != nil || !ok {
		t.Fatalf("exclusive lock: %v, %v", ok, err)
	}
	type result struct {
		l   *cacheLease
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := r.openBuildCache(bg, "acme/widget")
		done <- result{l, err}
	}()
	// The session is waiting behind the removal.
	select {
	case <-done:
		t.Fatal("the session did not wait for the exclusive lock")
	case <-time.After(200 * time.Millisecond):
	}
	if err := removeLocked(root, "acme+widget", ex); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	defer res.l.release()
	// A removal now meets the session on the same file.
	if res, err := ClearBuildCaches(r.opts.Dir, "acme/widget"); err != nil || len(res.Busy) != 1 || len(res.Cleared) != 0 {
		t.Fatalf("clear: %+v, %v", res, err)
	}
}

func TestTheWaitForTheLockEndsWithTheJobContext(t *testing.T) {
	r := newCacheRunner(t)
	f := cacheFixture{r}
	f.add(t, "acme/widget", 10, time.Hour)
	root := BuildCacheRoot(r.opts.Dir)
	ex, ok, err := tryExclusive(root, "acme+widget")
	if err != nil || !ok {
		t.Fatalf("exclusive lock: %v, %v", ok, err)
	}
	defer func() { _ = unlockCache(ex); _ = ex.Close() }()
	ctx, cancel := context.WithTimeout(bg, 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	l, err := r.openBuildCache(ctx, "acme/widget")
	if err == nil {
		l.release()
		t.Fatal("the job got the cache while it was locked")
	}
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

func TestASessionCanNotLockOutTheNextOneByChangingModes(t *testing.T) {
	r := newCacheRunner(t)
	l, err := r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	l.release()
	// What a session can do to its own cache.
	for _, p := range []string{filepath.Join(l.dir, "go-build"), filepath.Join(l.dir, "npm"), l.dir} {
		if err := os.Chmod(p, 0o000); err != nil {
			t.Fatal(err)
		}
	}
	l, err = r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatalf("the next job fails: %v", err)
	}
	defer l.release()
	for _, p := range []string{l.dir, filepath.Join(l.dir, "go-build"), filepath.Join(l.dir, "npm")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o700 != 0o700 {
			t.Fatalf("%s: %v, %v", p, fi, err)
		}
	}
	if fi, _ := os.Stat(l.dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("the cache directory has mode %o, want 700", fi.Mode().Perm())
	}
	// A directory that others can write is repaired the same way, but the root is refused.
	if err := os.Chmod(l.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	l.release()
	if l, err = r.openBuildCache(bg, "acme/widget"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(l.dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("the cache directory has mode %o, want 700", fi.Mode().Perm())
	}
	l.release()
}

func TestTheFileToolsAreDeniedTheCacheRoot(t *testing.T) {
	f := newFloorFixture(t)
	r := &Runner{opts: Options{Dir: f.state}, configDir: f.config}
	t.Setenv("HOME", f.home)
	got, err := settingsWithCache(t, f, "", filepath.Join(f.state, "cache", "acme+widget"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range resolved(BuildCacheRoot(r.opts.Dir)) {
		for _, rule := range []string{"Read(/" + p + "/**)", "Edit(/" + p + "/**)"} {
			if !slices.Contains(got.Permissions.Deny, rule) {
				t.Fatalf("the deny rules lack %s: %v", rule, got.Permissions.Deny)
			}
		}
	}
}

func TestBuildCacheSummary(t *testing.T) {
	r := newCacheRunner(t)
	f := cacheFixture{r}
	f.add(t, "acme/a", 100, time.Hour)
	f.add(t, "acme/b", 50, time.Hour)
	root, n, size, err := BuildCacheSummary(r.opts.Dir)
	if err != nil || root != BuildCacheRoot(r.opts.Dir) || n != 2 || size != 150 {
		t.Fatalf("summary = %s, %d, %d, %v", root, n, size, err)
	}
	if _, n, size, err := BuildCacheSummary(t.TempDir()); err != nil || n != 0 || size != 0 {
		t.Fatalf("empty summary = %d, %d, %v", n, size, err)
	}
}

func TestParseAndFormatSizes(t *testing.T) {
	for in, want := range map[string]int64{"1": 1, "512B": 512, "1KiB": 1024, "20GiB": 20 << 30, "20gb": 20 << 30, "2 G": 2 << 30, "1TiB": 1 << 40, "300m": 300 << 20} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "GiB", "1.5GiB", "abc", "1XiB", "99999999999999TiB"} {
		if got, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) = %d, want an error", in, got)
		}
	}
	for in, want := range map[string]int64{"": DefaultCacheLimit, "0": -1, "none": -1, "None": -1, "5GiB": 5 << 30} {
		if got, err := ParseCacheLimit(in); err != nil || got != want {
			t.Errorf("ParseCacheLimit(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	if _, err := ParseCacheLimit("lots"); err == nil || !strings.Contains(err.Error(), "lots") {
		t.Errorf("err = %v", err)
	}
	for in, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB"} {
		if got := FormatSize(in); got != want {
			t.Errorf("FormatSize(%d) = %q, want %q", in, got, want)
		}
	}
}

// settingsWithCache builds the session settings of the floor fixture for a repository.
func settingsWithCache(t *testing.T, f floorFixture, repoSettings, cacheDir string) (settingsOut, error) {
	t.Helper()
	r := &Runner{opts: Options{Dir: f.state}, configDir: f.config}
	t.Setenv("HOME", f.home)
	var l *loadedBundle
	if repoSettings != "" {
		l = &loadedBundle{dir: filepath.Join(f.state, "knowledge", strings.Repeat("c", 64))}
		l.b.Settings = json.RawMessage(repoSettings)
	}
	out, err := r.sessionSettings(l, f.work, cacheDir)
	if err != nil {
		return settingsOut{}, err
	}
	var got settingsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	return got, nil
}

func TestF10TheRunnerAllowsExactlyTheCacheOfTheRepository(t *testing.T) {
	f := newFloorFixture(t)
	mine := filepath.Join(f.state, "cache", "acme+widget")
	theirs := filepath.Join(f.state, "cache", "acme+other")
	for _, d := range []string{mine, theirs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got, err := settingsWithCache(t, f, "", mine)
	if err != nil {
		t.Fatal(err)
	}
	fs := got.Sandbox.Filesystem
	for _, form := range resolved(mine) {
		if !slices.Contains(fs.AllowWrite, form) || !slices.Contains(fs.AllowRead, form) {
			t.Fatalf("the cache %s is not allowed:\n%+v", form, fs)
		}
	}
	for _, list := range [][]string{fs.AllowWrite, fs.AllowRead} {
		for _, p := range list {
			// The work tree of the run is readable, see restrictState.
			if slices.Contains(resolved(f.work), p) {
				continue
			}
			if within(theirs, p) || within(p, f.state) && !within(p, mine) {
				t.Fatalf("entry %s reaches beyond the cache of the repository", p)
			}
		}
	}
	// The rest of the cache root is unreadable and not writable.
	for _, form := range resolved(filepath.Join(f.state, "cache")) {
		if !slices.Contains(fs.DenyRead, form) {
			t.Fatalf("denyRead lacks the cache root %s:\n%+v", form, fs)
		}
		if slices.Contains(fs.AllowWrite, form) {
			t.Fatalf("the cache root is writable:\n%+v", fs)
		}
	}

	// Without a cache directory nothing below the state directory is allowed.
	got, err = settingsWithCache(t, f, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Only the work tree of the run is given back for reading.
	if len(got.Sandbox.Filesystem.AllowWrite) != 0 || !slices.Equal(got.Sandbox.Filesystem.AllowRead, resolved(f.work)) {
		t.Fatalf("filesystem = %+v", got.Sandbox.Filesystem)
	}
}

func TestF10TheConfigurationRepositoryCannotReachTheCache(t *testing.T) {
	f := newFloorFixture(t)
	mine := filepath.Join(f.state, "cache", "acme+widget")
	theirs := filepath.Join(f.state, "cache", "acme+other")
	for _, d := range []string{mine, theirs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, entry := range map[string]string{
		"its own cache":        mine,
		"the cache of another": theirs,
		"the cache root":       filepath.Join(f.state, "cache"),
		"a file in the cache":  filepath.Join(mine, "go-build"),
		"the state directory":  f.state,
	} {
		raw, _ := json.Marshal(map[string]any{"sandbox": map[string]any{"filesystem": map[string]any{"allowWrite": []string{entry}}}})
		_, err := settingsWithCache(t, f, string(raw), mine)
		if err == nil {
			t.Errorf("%s: the floor let the entry %s pass", name, entry)
			continue
		}
		wantViolation(t, err, "(F4)")
	}
	// The typed settings have no allowRead, so a bundle cannot re-open what the runner denied.
	_, err := settingsWithCache(t, f, `{"sandbox":{"filesystem":{"allowRead":["`+theirs+`"]}}}`, mine)
	wantViolation(t, err, "(F2)")
}

func TestF10TheResultCheckRefusesALostCacheEntry(t *testing.T) {
	f := newFloorFixture(t)
	mine := filepath.Join(f.state, "cache", "acme+widget")
	f.base.AllowWrite, f.base.AllowRead = []string{mine}, []string{mine}
	out, err := mergeSettings(f.base, knowledge.ToolSettings{}, f.paths)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(s *settingsOut){
		"allowWrite gone": func(s *settingsOut) { s.Sandbox.Filesystem.AllowWrite = nil },
		"allowRead gone":  func(s *settingsOut) { s.Sandbox.Filesystem.AllowRead = nil },
	} {
		var s settingsOut
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			t.Fatal(err)
		}
		change(&s)
		b, _ := json.Marshal(s)
		wantViolation(t, checkFloorResult(b, f.base, f.paths), "(F10)")
		_ = name
	}
}

func TestAJobGetsItsCacheInTheEnvironmentAndTheSettings(t *testing.T) {
	e := newEnv(t, "commit")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	dir := filepath.Join(BuildCacheRoot(e.state), "acme+widget")
	sessionEnv := e.read(filepath.Join(e.fakeDir, "env"))
	for name, value := range buildCacheEnv(dir) {
		if !strings.Contains("\n"+sessionEnv, "\n"+name+"="+value+"\n") {
			t.Errorf("the session environment lacks %s=%s", name, value)
		}
	}
	// What the runner process had in its environment does not win.
	args := e.read(filepath.Join(e.fakeDir, "args"))
	_, after, _ := strings.Cut(args, "--settings\n")
	line, _, _ := strings.Cut(after, "\n")
	var settings settingsOut
	if err := json.Unmarshal([]byte(line), &settings); err != nil {
		t.Fatal(err)
	}
	fs := settings.Sandbox.Filesystem
	if !slices.Contains(fs.AllowWrite, dir) || !slices.Contains(fs.AllowRead, dir) {
		t.Fatalf("the settings do not allow the cache %s:\n%s", dir, line)
	}
	if !slices.Contains(fs.DenyRead, BuildCacheRoot(e.state)) {
		t.Fatalf("the settings do not deny the cache root:\n%s", line)
	}
	for _, p := range fs.AllowWrite {
		if filepath.Base(p) != "acme+widget" {
			t.Fatalf("unexpected write path %s", p)
		}
	}
	// The cache outlives the job and is free again.
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("cache dir: %v, %v", fi, err)
	}
	f, ok, err := tryExclusive(BuildCacheRoot(e.state), "acme+widget")
	if err != nil || !ok {
		t.Fatalf("the lock is still held after the session: %v, %v", ok, err)
	}
	_ = unlockCache(f)
	_ = f.Close()
}

func TestAJobFailsWhenTheCacheRootIsALink(t *testing.T) {
	e := newEnv(t, "commit")
	outside := t.TempDir()
	if err := os.Symlink(outside, BuildCacheRoot(e.state)); err != nil {
		t.Fatal(err)
	}
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "build cache") || !strings.Contains(fin.Error, "symbolic link") {
		t.Fatalf("finish = %+v", fin)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("the runner wrote through the link: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "env")); err == nil {
		t.Fatal("a session started without its cache")
	}
}

// A running session of the repository can swap a tool directory for a link while the runner
// repairs the mode of that directory. The change must never reach the target of the link.
func TestARepairNeverChangesTheModeBehindASwappedLink(t *testing.T) {
	r := newCacheRunner(t)
	l, err := r.openBuildCache(bg, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	defer l.release()
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(l.dir, "go-build")

	// The primitive: a root never resolves a link out of itself.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(l.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := dir.Chmod("go-build", 0o700); err == nil {
		t.Fatal("the mode change followed a link out of the cache")
	}
	if fi, _ := os.Stat(outside); fi.Mode().Perm() != 0o750 {
		t.Fatalf("the target has mode %o", fi.Mode().Perm())
	}

	// The race: the entry flips between a directory that needs repair and a link.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.RemoveAll(target)
			if os.Mkdir(target, 0o500) == nil {
				_ = os.Chmod(target, 0o500)
			}
			_ = os.RemoveAll(target)
			_ = os.Symlink(outside, target)
		}
	}()
	for range 300 {
		_ = plainSubdir(dir, "go-build")
		if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o750 {
			close(stop)
			<-done
			t.Fatalf("the target changed: %v, %v", fi, err)
		}
	}
	close(stop)
	<-done
}

func TestListingCreatesNoLockFileAndKeepsTheLastUsedTime(t *testing.T) {
	r := newCacheRunner(t)
	f := cacheFixture{r}
	f.add(t, "acme/widget", 10, 3*time.Hour)
	f.add(t, "acme/nolock", 10, time.Hour)
	root := BuildCacheRoot(r.opts.Dir)
	// A cache that has no lock file yet, as one from an older runner.
	if err := os.Remove(lockPath(root, "acme+nolock")); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(lockPath(root, "acme+widget"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		caches, err := ListBuildCaches(r.opts.Dir)
		if err != nil || len(caches) != 2 {
			t.Fatalf("list = %+v, %v", caches, err)
		}
		for _, c := range caches {
			if c.InUse {
				t.Fatalf("%s reads as in use", c.Repository)
			}
		}
	}
	if _, err := os.Stat(lockPath(root, "acme+nolock")); !os.IsNotExist(err) {
		t.Fatalf("listing created a lock file: %v", err)
	}
	after, err := os.Stat(lockPath(root, "acme+widget"))
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("listing changed the last used time: %v, %v", after, err)
	}
	if _, _, _, err := BuildCacheSummary(r.opts.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath(root, "acme+nolock")); !os.IsNotExist(err) {
		t.Fatalf("the summary created a lock file: %v", err)
	}
}
