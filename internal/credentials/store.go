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
	mostLinks       = 40 // as on Linux
	// abandonedAge is far longer than any change takes.
	abandonedAge = time.Hour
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
	// Without JSON there is no token either.
	_ = json.Unmarshal(contents, &saved)
	token, err := ParseToken(saved.Token)
	if err != nil {
		return Token{}, fmt.Errorf("your saved sign-in at %s is damaged. Run `ur login` to sign in again", path)
	}
	return token, nil
}

// Save replaces the saved sign-in.
func (store *Store) Save(ctx context.Context, token Token) error {
	return store.whileLocked(ctx, func(path string) error {
		if err := write(path, token); err != nil {
			return err
		}
		// The sign-in is saved, so this can wait for the next time.
		_ = store.removeAbandoned(path)
		return nil
	})
}

// Prepare reports what would stop Save. An auth code works only once, so it is
// worth checking before using one.
func (store *Store) Prepare(ctx context.Context) error {
	return store.whileLocked(ctx, func(path string) error {
		trial, err := atomicfile.Create(path, credentialsMode)
		if err != nil {
			return fmt.Errorf("couldn't save a sign-in: %w", err)
		}
		return trial.Discard()
	})
}

// whileLocked makes a change to the saved sign-in while no other ur can. The
// change gets the path of the file, or of the one behind it when it is a link. The
// end of the context ends the wait for the other ur, and then nothing is changed.
func (store *Store) whileLocked(ctx context.Context, change func(path string) error) error {
	path, err := store.path()
	if err != nil {
		return err
	}
	err = store.directory.WhileLocked(ctx, lockName, store.lockWait, func() error {
		target, err := behindLinks(path)
		if err != nil {
			return fmt.Errorf("couldn't follow the link at %s: %w", path, err)
		}
		return change(target)
	})
	if errors.Is(err, settings.ErrBusy) {
		return errors.New("another ur is busy with your saved sign-in. Try again in a moment")
	}
	return err
}

// behindLinks returns the file that a path leads to, whether or not it exists.
// Replacing a link instead would leave an old sign-in in the file behind it.
func behindLinks(path string) (string, error) {
	for range mostLinks + 1 { // the last one looks at what the last link leads to
		next, err := os.Readlink(path)
		if err != nil {
			return path, nil // it isn't a link, or there is nothing yet
		}
		if !filepath.IsAbs(next) {
			// Split and "+" keep a ".." that follows a link to a folder, which
			// filepath.Join would work out as if that were an ordinary one.
			folder, _ := filepath.Split(path)
			next = folder + next
		}
		path = next
	}
	return "", errors.New("it leads through too many links")
}

// removeAbandoned deletes what an ur that ended in the middle of a change left,
// because there can be a sign-in in it. It looks beside the file, and beside the
// link when there is one.
func (store *Store) removeAbandoned(path string) error {
	link, err := store.path()
	if err != nil {
		return err
	}
	err = atomicfile.RemoveAbandoned(filepath.Dir(link), abandonedAge)
	if path != link {
		folder, _ := filepath.Split(path)
		err = errors.Join(err, atomicfile.RemoveAbandoned(folder, abandonedAge))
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
func (store *Store) Replace(ctx context.Context, old, renewed Token) (replaced bool, err error) {
	err = store.whileLocked(ctx, func(path string) error {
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
func (store *Store) Delete(ctx context.Context) (deleted bool, err error) {
	link, err := store.path()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Dir(link)); errors.Is(err, fs.ErrNotExist) {
		return false, nil // without making a folder only to lock it
	}
	err = store.whileLocked(ctx, func(path string) error {
		err := os.Remove(path)
		deleted = err == nil
		if deleted && path != link {
			err = os.Remove(link)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("couldn't delete your saved sign-in: %w", err)
		}
		if err := store.removeAbandoned(path); err != nil {
			return fmt.Errorf("couldn't delete an old copy of your sign-in: %w", err)
		}
		return nil
	})
	return deleted, err
}
