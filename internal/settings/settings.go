// Package settings is the folder where ur keeps its files, and the locks that
// stop two urs from changing the same thing at once.
package settings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

const (
	folderName     = "ur"
	lockRetryDelay = 10 * time.Millisecond
	directoryMode  = 0o700
	lockMode       = 0o600
)

// ErrBusy means that another ur kept a lock for too long.
var ErrBusy = errors.New("another ur is busy")

// LockError is a lock that couldn't be made, such as for want of a folder to
// put it in. What it was for has not been done.
type LockError struct {
	Cause error
}

func (lockError *LockError) Error() string { return lockError.Cause.Error() }

// Unwrap returns why there is no lock.
func (lockError *LockError) Unwrap() error { return lockError.Cause }

// Directory is a folder for ur's files. It is made when something is first
// locked.
type Directory struct {
	path string
	// unavailable says why there is no folder to use.
	unavailable error
}

// NewDirectory returns the folder at a path, which doesn't have to exist.
func NewDirectory(path string) Directory { return Directory{path: path} }

// DefaultDirectory returns $XDG_CONFIG_HOME/ur or ~/.config/ur, and
// %AppData%\ur on Windows. Not every command needs the folder, so a missing
// home folder is reported when it is first used.
func DefaultDirectory() Directory {
	path, err := defaultPath()
	return Directory{path: path, unavailable: err}
}

func defaultPath() (string, error) {
	if configured := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(configured) {
		return filepath.Join(configured, folderName), nil
	}
	if runtime.GOOS == "windows" {
		configDirectory, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("couldn't find your settings folder: %w", err)
		}
		return filepath.Join(configDirectory, folderName), nil
	}
	homeDirectory, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("couldn't find your home folder: %w", err)
	}
	return filepath.Join(homeDirectory, ".config", folderName), nil
}

// Path is where the folder is. It is an error when there is nowhere for it.
func (directory Directory) Path() (string, error) { return directory.path, directory.unavailable }

// WhileLocked runs an action while no other ur can run one under a lock of the
// same name. It returns ErrBusy when it can't start in time, and a LockError
// when there can't be a lock.
func (directory Directory) WhileLocked(
	ctx context.Context, lockName string, longestWait time.Duration, action func() error,
) error {
	if directory.unavailable != nil {
		return &LockError{Cause: directory.unavailable}
	}
	if err := os.MkdirAll(directory.path, directoryMode); err != nil {
		return &LockError{Cause: fmt.Errorf("couldn't create the settings folder: %w", err)}
	}
	waiting, cancel := context.WithTimeout(ctx, longestWait)
	defer cancel()
	lock := flock.New(filepath.Join(directory.path, lockName), flock.SetPermissions(lockMode))
	_, err := lock.TryLockContext(waiting, lockRetryDelay)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return ErrBusy
	default:
		return &LockError{Cause: fmt.Errorf("couldn't lock %s: %w", lockName, err)}
	}
	defer func() { _ = lock.Unlock() }() // the lock also ends with the program
	// A strict umask can take away the permission to open the file again. If this
	// fails, the lock still holds.
	_ = os.Chmod(lock.Path(), lockMode)
	return action()
}
