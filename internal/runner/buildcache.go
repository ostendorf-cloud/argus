package runner

import (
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
// never leads the runner or a session somewhere else.
func privateDir(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		fi, err = os.Lstat(path)
	}
	switch {
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symbolic link, so the build cache is refused: remove it", path)
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory, so the build cache is refused: remove it", path)
	case fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%s can be changed by other users (mode %o), so the build cache is refused: run chmod 700 on it", path, fi.Mode().Perm())
	}
	return nil
}

// plainSubdir makes sure path is a real directory. A session may have replaced one by a link
// or a file. Removing it unlinks the entry and never touches a link target.
func plainSubdir(path string) error {
	if fi, err := os.Lstat(path); err == nil && (fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir()) {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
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
	l.once.Do(func() {
		now := time.Now()
		_ = os.Chtimes(l.lock.Name(), now, now)
		_ = unlockCache(l.lock)
		_ = l.lock.Close()
	})
}

// openBuildCache creates the cache directory of a repository, refusing links, and takes the
// shared lock on it.
func (r *Runner) openBuildCache(repository string) (*cacheLease, error) {
	name, err := buildCacheName(repository)
	if err != nil {
		return nil, err
	}
	root := BuildCacheRoot(r.opts.Dir)
	for _, d := range []string{root, filepath.Join(root, buildCacheLocks)} {
		if err := privateDir(d); err != nil {
			return nil, err
		}
	}
	lock, err := openCacheLock(lockPath(root, name))
	if err != nil {
		return nil, err
	}
	// Waits only while a removal of this cache runs.
	if _, err := lockCache(lock, false, true); err != nil {
		_ = lock.Close()
		return nil, err
	}
	l := &cacheLease{name: name, dir: filepath.Join(root, name), lock: lock}
	err = privateDir(l.dir)
	for _, sub := range cacheSubdirs {
		if err == nil {
			err = plainSubdir(filepath.Join(l.dir, sub))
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

// listBuildCaches returns the caches below root, with their size. It holds no lock after it
// returns: InUse is a snapshot.
func listBuildCaches(root string) ([]CacheInfo, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []CacheInfo
	for _, e := range entries {
		// A link or a file is not a cache: nothing here follows a link.
		if e.Name() == buildCacheLocks || !e.IsDir() {
			continue
		}
		c := CacheInfo{name: e.Name(), Repository: repositoryOfCacheName(e.Name())}
		c.Size = dirSize(filepath.Join(root, e.Name()))
		if fi, err := os.Stat(lockPath(root, e.Name())); err == nil {
			c.LastUsed = fi.ModTime()
		} else if fi, err := e.Info(); err == nil {
			c.LastUsed = fi.ModTime()
		}
		// A lock that cannot be tested counts as taken: nothing is removed on a doubt.
		if f, ok, err := tryExclusive(root, e.Name()); err == nil && ok {
			_ = unlockCache(f)
			_ = f.Close()
		} else {
			c.InUse = true
		}
		out = append(out, c)
	}
	return out, nil
}

// tryExclusive takes the exclusive lock of a cache without waiting. ok is false while a
// session holds it.
func tryExclusive(root, name string) (*os.File, bool, error) {
	if err := privateDir(filepath.Join(root, buildCacheLocks)); err != nil {
		return nil, false, err
	}
	f, err := openCacheLock(lockPath(root, name))
	if err != nil {
		return nil, false, err
	}
	ok, err := lockCache(f, true, false)
	if err != nil || !ok {
		_ = f.Close()
		return nil, false, err
	}
	return f, true, nil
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
func removeCache(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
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
	caches, err := listBuildCaches(root)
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
		err = removeCache(filepath.Join(root, c.name))
		_ = unlockCache(f)
		_ = f.Close()
		if err != nil {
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
		err = removeCache(dir)
		_ = unlockCache(f)
		_ = f.Close()
		if err != nil {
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
