package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Build caches. A session may write below the home directory only inside its work tree, so
// the default caches of the build tools are out of reach. The runner gives every repository
// one cache directory in its state directory, <state>/cache/<owner>+<name>, points the
// variables of the tools at it and allows exactly this directory for writing.
//
//   - The caches of the owner in the home directory stay untouched. A session never writes
//     there.
//   - Sessions of one repository share a cache, also when they run at the same time. Two
//     repositories never share one.
//   - Every session of a repository holds a shared lock on <state>/cache/.locks/<name> for
//     its whole run. Removing a cache needs the exclusive lock, so the size limit and
//     "cache clear" never touch a cache that a session uses, whichever process runs them. The
//     kernel drops the lock when a process dies.
//   - The lock files lie in the cache root, which is unreadable and unwritable for sessions.

const (
	buildCacheDirName = "cache"
	buildCacheLocks   = ".locks"
	// maxCacheNameLen keeps the directory name below the limit of a file name.
	maxCacheNameLen = 200

	// DefaultCacheLimit is the size of all build caches above which the runner removes the
	// least recently used ones at the start of a job.
	DefaultCacheLimit int64 = 20 << 30
	// CacheLimitEnv is the environment variable that sets the limit of the run command.
	CacheLimitEnv = "ARGUS_CACHE_LIMIT"
)

// cacheSubdirs are the directories a repository cache holds, one per tool.
var cacheSubdirs = []string{"go-build", "go-mod", "npm", "pnpm-store", "pnpm-cache", "pip", "cargo"}

// BuildCacheRoot is the directory that holds the build caches of all repositories.
func BuildCacheRoot(stateDir string) string { return filepath.Join(stateDir, buildCacheDirName) }

// buildCacheName derives the directory name of a repository. Both parts must match the
// strict pattern of the job, so no separator, dot segment or option can get through. The
// plus sign cannot occur in a part, so the name is unambiguous, and the lower case makes
// "Acme/Widget" and "acme/widget" one cache, as GitHub does.
func buildCacheName(repository string) (string, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || !nameRE.MatchString(owner) || !nameRE.MatchString(name) || len(repository) > maxCacheNameLen {
		return "", fmt.Errorf("the repository %q has no safe name for a build cache", shorten(repository, 80))
	}
	return strings.ToLower(owner + "+" + name), nil
}

// repositoryOfCacheName reverses buildCacheName for display.
func repositoryOfCacheName(name string) string { return strings.Replace(name, "+", "/", 1) }

// buildCacheEnv returns the variables that move the caches of the build tools into dir. Each
// one is set by the runner and wins over anything the runner process had in its environment.
//
//   - GOCACHE and GOMODCACHE: `go help environment`.
//   - npm_config_cache: the npm documentation, every npm_config_ variable is a config value.
//   - pnpm_config_store_dir and pnpm_config_cache_dir: checked against pnpm 12 with
//     `pnpm store path` and `pnpm config get cache-dir`. The name npm_config_store_dir has no
//     effect there, and npm warns about it. Older pnpm versions are not verified.
//   - PIP_CACHE_DIR: the PIP_<option> rule of the pip documentation, checked with pip.
//   - CARGO_HOME: the only variable of cargo that moves the registry, the git checkouts and
//     the installed binaries. A narrower one does not exist. The cost is that cargo no longer
//     reads ~/.cargo/config.toml.
func buildCacheEnv(dir string) map[string]string {
	at := func(sub string) string { return filepath.Join(dir, sub) }
	return map[string]string{
		"GOCACHE":               at("go-build"),
		"GOMODCACHE":            at("go-mod"),
		"npm_config_cache":      at("npm"),
		"pnpm_config_store_dir": at("pnpm-store"),
		"pnpm_config_cache_dir": at("pnpm-cache"),
		"PIP_CACHE_DIR":         at("pip"),
		"CARGO_HOME":            at("cargo"),
	}
}

// privateDir makes sure path is a plain directory that only its owner can change, and creates
// it when it is missing. A symbolic link is refused, so a path that was swapped for a link
// never leads the runner or a session somewhere else. A directory that others can write is
// refused, or with repair set, which is for the directory of a repository that a session can
// change, set back to mode 0700.
//
// Every call works through an os.Root of the parent directory. A change by path follows a
// link that was swapped in after the check, and a root never resolves a link out of itself.
func privateDir(path string, repair bool) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(path)
	fi, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		fi, err = parent.Lstat(name)
	}
	switch {
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symbolic link, so the build cache is refused: remove it", path)
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory, so the build cache is refused: remove it", path)
	case repair && fi.Mode().Perm() != 0o700:
		return parent.Chmod(name, 0o700)
	case !repair && fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%s can be changed by other users (mode %o), so the build cache is refused: run chmod 700 on it", path, fi.Mode().Perm())
	}
	return nil
}

// plainSubdir makes sure name in the root dir is a real directory. A session may have
// replaced one by a link or a file. Removing it unlinks the entry and never touches a link
// target. A directory whose owner bits a session changed is set back to mode 0700 (the Go
// module cache makes files read only, but never the top directory). The mode is changed
// through the root, so a link that a running session swaps in between the check and the
// change leads nowhere outside the cache: the call fails and the target keeps its mode.
func plainSubdir(dir *os.Root, name string) error {
	if fi, err := dir.Lstat(name); err == nil && (fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir()) {
		if err := dir.Remove(name); err != nil {
			return err
		}
	}
	if err := dir.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s is not a plain directory", name)
	}
	if fi.Mode().Perm()&0o700 != 0o700 {
		return dir.Chmod(name, fi.Mode().Perm()|0o700)
	}
	return nil
}

func lockPath(root, name string) string { return filepath.Join(root, buildCacheLocks, name) }

// cacheLease is the right of one session to use the build cache of its repository. It holds
// the shared lock until release.
type cacheLease struct {
	name string
	// dir is the cache directory of the repository.
	dir  string
	lock *os.File
	once sync.Once
}

// env is the environment that points the build tools at the cache.
func (l *cacheLease) env() map[string]string { return buildCacheEnv(l.dir) }

// release gives the cache up and marks it as used just now.
func (l *cacheLease) release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		now := time.Now()
		_ = os.Chtimes(l.lock.Name(), now, now)
		_ = unlockCache(l.lock)
		_ = l.lock.Close()
	})
}

// openBuildCache creates the cache directory of a repository, refusing links, and takes the
// shared lock on it.
// The wait for the lock ends with ctx. It lasts only while a removal of this cache runs.
func (r *Runner) openBuildCache(ctx context.Context, repository string) (*cacheLease, error) {
	name, err := buildCacheName(repository)
	if err != nil {
		return nil, err
	}
	root := BuildCacheRoot(r.opts.Dir)
	for _, d := range []string{root, filepath.Join(root, buildCacheLocks)} {
		if err := privateDir(d, false); err != nil {
			return nil, err
		}
	}
	lock, _, err := lockCacheFile(ctx, root, name, false, true)
	if err != nil {
		return nil, err
	}
	l := &cacheLease{name: name, dir: filepath.Join(root, name), lock: lock}
	// A session can change the mode of its own directory, so it is repaired, never refused.
	err = privateDir(l.dir, true)
	if err == nil {
		var dir *os.Root
		if dir, err = os.OpenRoot(l.dir); err == nil {
			for _, sub := range cacheSubdirs {
				if err == nil {
					err = plainSubdir(dir, sub)
				}
			}
			_ = dir.Close()
		}
	}
	if err != nil {
		l.release()
		return nil, err
	}
	now := time.Now()
	_ = os.Chtimes(lock.Name(), now, now)
	return l, nil
}

// CacheInfo describes the build cache of one repository.
type CacheInfo struct {
	// Repository is "owner/name" in lower case.
	Repository string
	// Size is the sum of the file sizes in bytes.
	Size int64
	// LastUsed is when a session of the repository last started or ended.
	LastUsed time.Time
	// InUse is true while a session of the repository runs.
	InUse bool

	name string
}

// sizeMemo remembers the size of build caches, so the size limit does not walk every cache at
// each job start. A session writes to a cache only while it holds the lock, and it sets the
// time of the lock file when it starts and when it ends. So a cache that is idle, and whose
// lock file still has the time it had at the measurement, holds the same files: the size is
// exact. A cache in use keeps the size of its last measurement until the session ends, and the
// next pass after that measures it again. The memo lives in the memory of the runner: after a
// restart each cache is measured once.
type sizeMemo struct {
	mu      sync.Mutex
	entries map[string]memoSize
}

type memoSize struct {
	size int64
	// usedAt is the time of the lock file when the cache was measured.
	usedAt time.Time
	// exact is true when no session touched the cache while it was measured.
	exact bool
}

func (m *sizeMemo) get(name string) (memoSize, bool) {
	if m == nil {
		return memoSize{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[name]
	return e, ok
}

func (m *sizeMemo) put(name string, e memoSize) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = map[string]memoSize{}
	}
	m.entries[name] = e
}

// keepOnly drops what the memo holds for caches that are gone.
func (m *sizeMemo) keepOnly(names map[string]bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for name := range m.entries {
		if !names[name] {
			delete(m.entries, name)
		}
	}
}

// measureFn measures a cache directory. A test replaces it to count the walks.
var measureFn = dirSize

// listBuildCaches returns the caches below root, with their size. It holds no lock after it
// returns: InUse is a snapshot.
func listBuildCaches(root string) ([]CacheInfo, error) { return listBuildCachesMemo(root, nil) }

// listBuildCachesMemo is listBuildCaches with a memo of sizes. A cache that is idle and
// unchanged since its last measurement is not walked again.
func listBuildCachesMemo(root string, memo *sizeMemo) ([]CacheInfo, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []CacheInfo
	names := map[string]bool{}
	lockTime := func(name string, e fs.DirEntry) (time.Time, bool) {
		if fi, err := os.Stat(lockPath(root, name)); err == nil {
			return fi.ModTime(), true
		} else if fi, err := e.Info(); err == nil {
			return fi.ModTime(), false
		}
		return time.Time{}, false
	}
	for _, e := range entries {
		// A link or a file is not a cache: nothing here follows a link.
		if e.Name() == buildCacheLocks || !e.IsDir() {
			continue
		}
		names[e.Name()] = true
		c := CacheInfo{name: e.Name(), Repository: repositoryOfCacheName(e.Name())}
		var fromLock bool
		c.LastUsed, fromLock = lockTime(e.Name(), e)
		c.InUse = cacheInUse(root, e.Name())
		dir := filepath.Join(root, e.Name())
		known, hasKnown := memo.get(e.Name())
		switch {
		case hasKnown && !c.InUse && fromLock && known.exact && known.usedAt.Equal(c.LastUsed):
			c.Size = known.size
		case hasKnown && c.InUse:
			// A session writes to this cache now. The last size stands in until it ends.
			c.Size = known.size
		default:
			c.Size = measureFn(dir)
			// The size is exact only when no session touched the cache while it was walked.
			exact := fromLock && !c.InUse
			if exact {
				after, ok := lockTime(e.Name(), e)
				exact = ok && after.Equal(c.LastUsed) && !cacheInUse(root, e.Name())
			}
			memo.put(e.Name(), memoSize{size: c.Size, usedAt: c.LastUsed, exact: exact})
		}
		out = append(out, c)
	}
	memo.keepOnly(names)
	return out, nil
}

// cacheInUse tells whether a session holds the lock of a cache. It creates no lock file and
// leaves the time of the last use alone: a session makes its lock file before it uses the
// cache, so a cache without one is idle. A lock that cannot be tested counts as taken.
func cacheInUse(root, name string) bool {
	f, err := openCacheLock(lockPath(root, name), false)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	ok, err := tryLockCache(f, true)
	if err != nil || !ok {
		return true
	}
	_ = unlockCache(f)
	return false
}

// tryExclusive takes the exclusive lock of a cache without waiting. ok is false while a
// session holds it.
func tryExclusive(root, name string) (*os.File, bool, error) {
	if err := privateDir(filepath.Join(root, buildCacheLocks), false); err != nil {
		return nil, false, err
	}
	return lockCacheFile(context.Background(), root, name, true, false)
}

// lockCacheFile opens the lock file of a cache and locks it. With wait it polls until ctx
// ends, without it ok is false when another holder has the lock. A removal deletes the lock
// file while it holds the exclusive lock. So after the lock is taken, the open file must still
// be the one the path names. If not, the file was removed meanwhile and the call starts over.
// That keeps a new session and a removal from holding two different files.
func lockCacheFile(ctx context.Context, root, name string, exclusive, wait bool) (f *os.File, ok bool, err error) {
	path := lockPath(root, name)
	for {
		if f, err = openCacheLock(path, true); err != nil {
			return nil, false, err
		}
		for {
			if ok, err = tryLockCache(f, exclusive); err != nil {
				_ = f.Close()
				return nil, false, err
			}
			if ok {
				break
			}
			if !wait {
				_ = f.Close()
				return nil, false, nil
			}
			select {
			case <-ctx.Done():
				_ = f.Close()
				return nil, false, ctx.Err()
			case <-time.After(cachePollInterval):
			}
		}
		held, err1 := f.Stat()
		named, err2 := os.Lstat(path)
		if err1 == nil && err2 == nil && os.SameFile(held, named) {
			return f, true, nil
		}
		_ = unlockCache(f)
		_ = f.Close()
	}
}

// cachePollInterval is how often a job that waits for a removal tries the lock again.
const cachePollInterval = 50 * time.Millisecond

// removeLocked removes a cache and its lock file. The caller holds the exclusive lock f,
// which is released and closed here.
func removeLocked(root, name string, f *os.File) error {
	err := removeCache(filepath.Join(root, name))
	if err == nil {
		err = os.Remove(lockPath(root, name))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	_ = unlockCache(f)
	_ = f.Close()
	return err
}

// dirSize adds up the sizes of the regular files below dir. It follows no link.
func dirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

// removeCache deletes a cache directory. Go makes its module cache read only, so every
// directory gets write permission first. The walk lists directories by their own type, so a
// link is never entered, and RemoveAll unlinks a link without touching its target.
// Everything goes through an os.Root, so a link that a leftover process of a session swaps
// in while the walk runs cannot lead a mode change or a removal out of the cache.
func removeCache(dir string) error {
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(dir)
	fi, err := parent.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir():
		return parent.Remove(name)
	}
	_ = parent.Chmod(name, 0o700)
	top, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	_ = fs.WalkDir(top.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = top.Chmod(p, 0o700)
		}
		return nil
	})
	entries, err := fs.ReadDir(top.FS(), ".")
	if err == nil {
		for _, e := range entries {
			if err = top.RemoveAll(e.Name()); err != nil {
				break
			}
		}
	}
	_ = top.Close()
	if err != nil {
		return err
	}
	return parent.Remove(name)
}

// enforceCacheLimit removes the least recently used caches until all of them fit the limit.
// It runs at the start of a job. The cache of that job is pinned, and so is every cache a
// session holds, so no cache shrinks below a running session.
func (r *Runner) enforceCacheLimit(pinned string) {
	limit := r.opts.CacheLimit
	if limit == 0 {
		limit = DefaultCacheLimit
	}
	if limit < 0 {
		return
	}
	root := BuildCacheRoot(r.opts.Dir)
	caches, err := listBuildCachesMemo(root, &r.sizes)
	if err != nil {
		r.log.Warn("list the build caches", "error", err)
		return
	}
	var total int64
	for _, c := range caches {
		total += c.Size
	}
	slices.SortFunc(caches, func(a, b CacheInfo) int { return a.LastUsed.Compare(b.LastUsed) })
	for _, c := range caches {
		if total <= limit {
			return
		}
		if c.name == pinned {
			continue
		}
		f, ok, err := tryExclusive(root, c.name)
		if err != nil || !ok {
			continue
		}
		if err := removeLocked(root, c.name, f); err != nil {
			r.log.Warn("remove a build cache", "repository", c.Repository, "error", err)
			continue
		}
		total -= c.Size
		r.log.Info("removed a build cache over the size limit", "repository", c.Repository, "size", FormatSize(c.Size), "limit", FormatSize(limit))
	}
	if total > limit {
		r.log.Warn("the build caches are over the size limit and no unused cache is left", "size", FormatSize(total), "limit", FormatSize(limit))
	}
}

// ListBuildCaches returns the build caches of a state directory, the most recently used first.
func ListBuildCaches(stateDir string) ([]CacheInfo, error) {
	caches, err := listBuildCaches(BuildCacheRoot(stateDir))
	slices.SortFunc(caches, func(a, b CacheInfo) int { return b.LastUsed.Compare(a.LastUsed) })
	return caches, err
}

// ClearResult is the outcome of ClearBuildCaches.
type ClearResult struct {
	// Cleared are the caches that were removed, with the size they had.
	Cleared []CacheInfo
	// Busy are the caches a running session uses. They are kept.
	Busy []CacheInfo
}

// ClearBuildCaches removes the build caches of a state directory: all of them, or the one of
// repository ("owner/name"). A cache that a session uses is kept and listed as busy.
func ClearBuildCaches(stateDir, repository string) (ClearResult, error) {
	root := BuildCacheRoot(stateDir)
	var res ClearResult
	var names []string
	if repository != "" {
		name, err := buildCacheName(repository)
		if err != nil {
			return res, err
		}
		names = []string{name}
	} else {
		caches, err := listBuildCaches(root)
		if err != nil {
			return res, err
		}
		for _, c := range caches {
			names = append(names, c.name)
		}
	}
	for _, name := range names {
		dir := filepath.Join(root, name)
		fi, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		if !fi.IsDir() {
			continue
		}
		c := CacheInfo{name: name, Repository: repositoryOfCacheName(name), Size: dirSize(dir)}
		f, ok, err := tryExclusive(root, name)
		if err != nil {
			return res, err
		}
		if !ok {
			c.InUse = true
			res.Busy = append(res.Busy, c)
			continue
		}
		if err := removeLocked(root, name, f); err != nil {
			return res, fmt.Errorf("remove the build cache of %s: %w", c.Repository, err)
		}
		res.Cleared = append(res.Cleared, c)
	}
	return res, nil
}

// BuildCacheSummary returns the root, the number of caches and their total size.
func BuildCacheSummary(stateDir string) (root string, count int, size int64, err error) {
	root = BuildCacheRoot(stateDir)
	caches, err := listBuildCaches(root)
	for _, c := range caches {
		size += c.Size
	}
	return root, len(caches), size, err
}

// ParseCacheLimit reads the value of --cache-limit and $ARGUS_CACHE_LIMIT. Empty gives the
// default. "0" and "none" turn the limit off, which is a negative limit in Options.
func ParseCacheLimit(s string) (int64, error) {
	switch s = strings.TrimSpace(s); strings.ToLower(s) {
	case "":
		return DefaultCacheLimit, nil
	case "0", "none":
		return -1, nil
	}
	n, err := ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("the cache limit %q is invalid: %w", s, err)
	}
	return n, nil
}

var sizeUnits = []struct {
	suffix string
	factor int64
}{{"tib", 1 << 40}, {"gib", 1 << 30}, {"mib", 1 << 20}, {"kib", 1 << 10}, {"tb", 1 << 40}, {"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10},
	{"t", 1 << 40}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10}, {"b", 1}}

// ParseSize reads a whole number with an optional unit: B, KiB, MiB, GiB or TiB. KB, MB and
// GB mean the same powers of 1024, as does a single letter. A number alone is bytes.
func ParseSize(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	factor := int64(1)
	for _, u := range sizeUnits {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			s, factor = strings.TrimSpace(num), u.factor
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 || n > (1<<62)/factor {
		return 0, errors.New("want a whole number of at least 1 with an optional unit, for example 20GiB")
	}
	return n * factor, nil
}

// FormatSize prints a size in the largest binary unit that keeps it above 1.
func FormatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
