//go:build !unix

package runner

import (
	"errors"
	"os"
)

// cacheLocksSupported is false here. Without file locks the runner cannot tell a cache in use
// from an idle one, so it runs sessions without the redirected build caches. The release
// targets of the runner are macOS and Linux, so this only keeps other builds working.
const cacheLocksSupported = false

var errNoCacheLock = errors.New("build caches need file locks, which this system does not support")

func openCacheLock(string, bool) (*os.File, error) { return nil, errNoCacheLock }
func tryLockCache(*os.File, bool) (bool, error)    { return false, errNoCacheLock }
func unlockCache(*os.File) error                   { return errNoCacheLock }
