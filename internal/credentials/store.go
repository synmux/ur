package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

const (
	fileName        = "credentials.json"
	lockName        = "credentials.lock"
	lockRetryDelay  = 10 * time.Millisecond
	longestLockWait = 5 * time.Second // a change takes a few milliseconds
	directoryMode   = 0o700
	credentialsMode = 0o600
)

// ErrNotSignedIn means that no sign-in is saved.
var ErrNotSignedIn = errors.New("you're not signed in")

// Store keeps the sign-in in a file that only the user can read.
type Store struct {
	directory string
	// unavailable says why there is no directory to keep the sign-in in.
	unavailable error
	lockWait    time.Duration
}

type savedCredentials struct {
	Token string `json:"token"`
}

// NewStore returns a store in the given directory, which it creates on the
// first save.
func NewStore(directory string) *Store {
	return &Store{directory: directory, lockWait: longestLockWait}
}

// DefaultStore returns the store in DefaultDirectory. Not every command needs a
// sign-in, so a missing directory is reported when the store is first used.
func DefaultStore() *Store {
	directory, err := DefaultDirectory()
	store := NewStore(directory)
	store.unavailable = err
	return store
}

// DefaultDirectory is where ur keeps its files: $XDG_CONFIG_HOME/ur or
// ~/.config/ur, and %AppData%\ur on Windows.
func DefaultDirectory() (string, error) {
	if configured := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(configured) {
		return filepath.Join(configured, "ur"), nil
	}
	if runtime.GOOS == "windows" {
		configDirectory, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("couldn't find your settings folder: %w", err)
		}
		return filepath.Join(configDirectory, "ur"), nil
	}
	homeDirectory, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("couldn't find your home folder: %w", err)
	}
	return filepath.Join(homeDirectory, ".config", "ur"), nil
}

// Path is the file that holds the sign-in.
func (store *Store) Path() string { return filepath.Join(store.directory, fileName) }

// Load returns the saved sign-in, or ErrNotSignedIn when there is none.
func (store *Store) Load() (Token, error) {
	if store.unavailable != nil {
		return Token{}, store.unavailable
	}
	contents, err := os.ReadFile(store.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return Token{}, ErrNotSignedIn
	}
	if err != nil {
		return Token{}, fmt.Errorf("couldn't read your saved sign-in: %w", err)
	}
	var saved savedCredentials
	if err := json.Unmarshal(contents, &saved); err != nil {
		return Token{}, fmt.Errorf("your saved sign-in at %s is damaged: %w", store.Path(), err)
	}
	token, err := ParseToken(saved.Token)
	if err != nil {
		return Token{}, fmt.Errorf("your saved sign-in at %s is damaged: %w", store.Path(), err)
	}
	return token, nil
}

// Save replaces the saved sign-in.
func (store *Store) Save(token Token) error {
	return store.whileLocked(func() error { return store.write(token) })
}

// Prepare reports what would stop Save. An auth code works only once, so it is
// worth checking before using one.
func (store *Store) Prepare() error {
	return store.whileLocked(func() error {
		trial, err := os.CreateTemp(store.directory, fileName+".*")
		if err != nil {
			return fmt.Errorf("couldn't save a sign-in: %w", err)
		}
		return errors.Join(trial.Close(), os.Remove(trial.Name()))
	})
}

// whileLocked makes a change to the saved sign-in while no other ur can.
func (store *Store) whileLocked(change func() error) error {
	if store.unavailable != nil {
		return store.unavailable
	}
	if err := os.MkdirAll(store.directory, directoryMode); err != nil {
		return fmt.Errorf("couldn't create the settings folder: %w", err)
	}
	waiting, cancel := context.WithTimeout(context.Background(), store.lockWait)
	defer cancel()
	lock := flock.New(filepath.Join(store.directory, lockName), flock.SetPermissions(credentialsMode))
	if _, err := lock.TryLockContext(waiting, lockRetryDelay); errors.Is(err, context.DeadlineExceeded) {
		return errors.New("another ur is busy with your saved sign-in. Try again in a moment")
	} else if err != nil {
		return fmt.Errorf("couldn't lock your saved sign-in: %w", err)
	}
	defer func() { _ = lock.Unlock() }() // the lock also ends with the program
	return change()
}

// write puts a sign-in in a new file and renames it into place, so a failure
// part of the way through keeps the old one.
func (store *Store) write(token Token) (err error) {
	contents, err := json.Marshal(savedCredentials{Token: token.Secret})
	if err != nil {
		return fmt.Errorf("couldn't encode your sign-in: %w", err)
	}
	temporaryFile, err := os.CreateTemp(store.directory, fileName+".*")
	if err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	defer func() {
		if err != nil {
			_ = temporaryFile.Close()
			_ = os.Remove(temporaryFile.Name())
		}
	}()
	// CreateTemp already uses this mode. Setting it states the requirement.
	if err := temporaryFile.Chmod(credentialsMode); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("couldn't protect your sign-in: %w", err)
	}
	if _, err := temporaryFile.Write(append(contents, '\n')); err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	if err := temporaryFile.Close(); err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	if err := os.Rename(temporaryFile.Name(), store.Path()); err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	return nil
}

// Replace saves a renewed sign-in in place of the one that it came from. It
// reports false, and saves nothing, when the user signed in or out in the
// meantime, because their choice is the newer one.
func (store *Store) Replace(old, renewed Token) (replaced bool, err error) {
	err = store.whileLocked(func() error {
		current, err := store.Load()
		switch {
		case errors.Is(err, ErrNotSignedIn):
			return nil
		case err != nil:
			return err
		case current.Secret != old.Secret:
			return nil
		}
		if err := store.write(renewed); err != nil {
			return err
		}
		replaced = true
		return nil
	})
	return replaced, err
}

// Delete forgets the saved sign-in. It reports whether there was one.
func (store *Store) Delete() (deleted bool, err error) {
	if store.unavailable != nil {
		return false, store.unavailable
	}
	if _, err := os.Stat(store.Path()); errors.Is(err, fs.ErrNotExist) {
		return false, nil // without making a folder only to lock it
	}
	err = store.whileLocked(func() error {
		err := os.Remove(store.Path())
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("couldn't delete your saved sign-in: %w", err)
		}
		deleted = true
		return nil
	})
	return deleted, err
}
