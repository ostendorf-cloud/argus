//go:build unix

package runner

import (
	"errors"
	"os"
	"syscall"
)

// openCacheLock opens the lock file of a cache and creates it when it is missing. It follows
// no link.
func openCacheLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
}

// lockCache takes the lock of a cache, shared or exclusive. Without wait it returns false
// when another holder has it. The lock belongs to the open file, so a second open of the same
// file in this process conflicts as well.
func lockCache(f *os.File, exclusive, wait bool) (bool, error) {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), how)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.EWOULDBLOCK) && !wait:
			return false, nil
		default:
			return false, err
		}
	}
}

func unlockCache(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
