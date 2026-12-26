package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

const (
	fileName        = "credentials.json"
	directoryMode   = 0o700
	credentialsMode = 0o600
)

// ErrNotSignedIn means that no sign-in is saved.
var ErrNotSignedIn = errors.New("you're not signed in")

// Store keeps the sign-in in a file that only the user can read.
type Store struct {
	directory string
}

type savedCredentials struct {
	Token string `json:"token"`
}

// NewStore returns a store in the given directory, which it creates on the
// first save.
func NewStore(directory string) *Store { return &Store{directory: directory} }

// DefaultDirectory is where ur keeps its files: $XDG_CONFIG_HOME/ur or
// ~/.config/ur, and %AppData%\ur on Windows.
func DefaultDirectory() (string, error) {
	if configured := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(configured) {
		return filepath.Join(configured, "ur"), nil
	}
	if runtime.GOOS == "windows" {
		configDirectory, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("find the settings folder: %w", err)
		}
		return filepath.Join(configDirectory, "ur"), nil
	}
	homeDirectory, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(homeDirectory, ".config", "ur"), nil
}

// Path is the file that holds the sign-in.
func (store *Store) Path() string { return filepath.Join(store.directory, fileName) }

// Load returns the saved sign-in, or ErrNotSignedIn when there is none.
func (store *Store) Load() (Token, error) {
	contents, err := os.ReadFile(store.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return Token{}, ErrNotSignedIn
	}
	if err != nil {
		return Token{}, fmt.Errorf("read your saved sign-in: %w", err)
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

// Save replaces the saved sign-in. It writes a new file and renames it into
// place, so a failure part of the way through keeps the old one.
func (store *Store) Save(token Token) (err error) {
	contents, err := json.Marshal(savedCredentials{Token: token.Secret})
	if err != nil {
		return fmt.Errorf("encode your sign-in: %w", err)
	}
	if err := os.MkdirAll(store.directory, directoryMode); err != nil {
		return fmt.Errorf("create the settings folder: %w", err)
	}
	temporaryFile, err := os.CreateTemp(store.directory, fileName+".*")
	if err != nil {
		return fmt.Errorf("save your sign-in: %w", err)
	}
	defer func() {
		if err != nil {
			_ = temporaryFile.Close()
			_ = os.Remove(temporaryFile.Name())
		}
	}()
	// CreateTemp already uses this mode. Setting it states the requirement.
	if err := temporaryFile.Chmod(credentialsMode); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("protect your sign-in: %w", err)
	}
	if _, err := temporaryFile.Write(append(contents, '\n')); err != nil {
		return fmt.Errorf("save your sign-in: %w", err)
	}
	if err := temporaryFile.Close(); err != nil {
		return fmt.Errorf("save your sign-in: %w", err)
	}
	if err := os.Rename(temporaryFile.Name(), store.Path()); err != nil {
		return fmt.Errorf("save your sign-in: %w", err)
	}
	return nil
}

// Replace saves a renewed sign-in in place of the one that it came from. It
// reports false, and saves nothing, when the user signed in or out in the
// meantime, because their choice is the newer one.
func (store *Store) Replace(old, renewed Token) (bool, error) {
	current, err := store.Load()
	if errors.Is(err, ErrNotSignedIn) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if current.Secret != old.Secret {
		return false, nil
	}
	return true, store.Save(renewed)
}

// Delete forgets the saved sign-in. It reports whether there was one.
func (store *Store) Delete() (bool, error) {
	err := os.Remove(store.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("delete your saved sign-in: %w", err)
	}
	return true, nil
}
