//go:build unix

package runner

import (
	"errors"
	"os"
	"syscall"
)

// cacheLocksSupported is true where file locks exist, so the build caches can be used.
const cacheLocksSupported = true

// openCacheLock opens the lock file of a cache. With create it makes the file when it is
// missing. It follows no link.
func openCacheLock(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR | syscall.O_NOFOLLOW
	if create {
		flags |= os.O_CREATE
	}
	return os.OpenFile(path, flags, 0o600)
}

// tryLockCache takes the lock of a cache, shared or exclusive, without waiting. It returns
// false when another holder has it. The lock belongs to the open file, so a second open of
// the same file in this process conflicts as well.
func tryLockCache(f *os.File, exclusive bool) (bool, error) {
	how := syscall.LOCK_SH | syscall.LOCK_NB
	if exclusive {
		how = syscall.LOCK_EX | syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), how)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		default:
			return false, err
		}
	}
}

func unlockCache(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
