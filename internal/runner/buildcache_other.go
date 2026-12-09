//go:build !unix

package runner

import (
	"errors"
	"os"
)

var errNoCacheLock = errors.New("build caches need file locks, which this system does not support")

func openCacheLock(string) (*os.File, error)       { return nil, errNoCacheLock }
func lockCache(*os.File, bool, bool) (bool, error) { return false, errNoCacheLock }
func unlockCache(*os.File) error                   { return errNoCacheLock }
