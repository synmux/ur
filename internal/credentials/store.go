package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/settings"
)

const (
	fileName        = "credentials.json"
	lockName        = "credentials.lock"
	longestLockWait = 5 * time.Second // a change takes a few milliseconds
	credentialsMode = 0o600
)

// ErrNotSignedIn means that no sign-in is saved.
var ErrNotSignedIn = errors.New("you're not signed in")

// Store keeps the sign-in in a file that only the user can read.
type Store struct {
	directory settings.Directory
	lockWait  time.Duration
}

type savedCredentials struct {
	Token string `json:"token"`
}

// NewStore returns a store in the given folder. Not every command needs a
// sign-in, so a missing folder is reported when the store is first used.
func NewStore(directory settings.Directory) *Store {
	return &Store{directory: directory, lockWait: longestLockWait}
}

// path is the file that holds the sign-in.
func (store *Store) path() (string, error) {
	directory, err := store.directory.Path()
	return filepath.Join(directory, fileName), err
}

// Load returns the saved sign-in, or ErrNotSignedIn when there is none.
func (store *Store) Load() (Token, error) {
	path, err := store.path()
	if err != nil {
		return Token{}, err
	}
	contents, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Token{}, ErrNotSignedIn
	}
	if err != nil {
		return Token{}, fmt.Errorf("couldn't read your saved sign-in: %w", err)
	}
	var saved savedCredentials
	if err := json.Unmarshal(contents, &saved); err != nil {
		return Token{}, fmt.Errorf("your saved sign-in at %s is damaged: %w", path, err)
	}
	token, err := ParseToken(saved.Token)
	if err != nil {
		return Token{}, fmt.Errorf("your saved sign-in at %s is damaged: %w", path, err)
	}
	return token, nil
}

// Save replaces the saved sign-in.
func (store *Store) Save(token Token) error {
	return store.whileLocked(func(path string) error { return write(path, token) })
}

// Prepare reports what would stop Save. An auth code works only once, so it is
// worth checking before using one.
func (store *Store) Prepare() error {
	return store.whileLocked(func(path string) error {
		trial, err := atomicfile.Create(path, credentialsMode)
		if err != nil {
			return fmt.Errorf("couldn't save a sign-in: %w", err)
		}
		return trial.Discard()
	})
}

// whileLocked makes a change to the saved sign-in while no other ur can. The
// change gets the path of the file.
func (store *Store) whileLocked(change func(path string) error) error {
	path, err := store.path()
	if err != nil {
		return err
	}
	err = store.directory.WhileLocked(context.Background(), lockName, store.lockWait, func() error { return change(path) })
	if errors.Is(err, settings.ErrBusy) {
		return errors.New("another ur is busy with your saved sign-in. Try again in a moment")
	}
	return err
}

// write replaces the file that holds the sign-in.
func write(path string, token Token) error {
	contents, err := json.Marshal(savedCredentials{Token: token.Secret})
	if err != nil {
		return fmt.Errorf("couldn't encode your sign-in: %w", err)
	}
	file, err := atomicfile.Create(path, credentialsMode)
	if err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	defer func() { _ = file.Discard() }()
	// An unusual umask could otherwise save a sign-in that can't be read again.
	if err := file.Chmod(credentialsMode); err != nil {
		return fmt.Errorf("couldn't protect your sign-in: %w", err)
	}
	if _, err := file.Write(append(contents, '\n')); err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	if err := file.Commit(); err != nil {
		return fmt.Errorf("couldn't save your sign-in: %w", err)
	}
	return nil
}

// Replace saves a renewed sign-in in place of the one that it came from. It
// reports false, and saves nothing, when the user signed in or out in the
// meantime, because their choice is the newer one.
func (store *Store) Replace(old, renewed Token) (replaced bool, err error) {
	err = store.whileLocked(func(path string) error {
		current, err := store.Load()
		switch {
		case errors.Is(err, ErrNotSignedIn):
			return nil
		case err != nil:
			return err
		case current.Secret != old.Secret:
			return nil
		}
		if err := write(path, renewed); err != nil {
			return err
		}
		replaced = true
		return nil
	})
	return replaced, err
}

// Delete forgets the saved sign-in. It reports whether there was one.
func (store *Store) Delete() (deleted bool, err error) {
	path, err := store.path()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil // without making a folder only to lock it
	}
	err = store.whileLocked(func(path string) error {
		err := os.Remove(path)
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
