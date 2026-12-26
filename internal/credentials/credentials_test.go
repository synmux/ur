package credentials_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/credentials"
)

func parse(test *testing.T, secret string) credentials.Token {
	test.Helper()
	token, err := credentials.ParseToken(secret)
	if err != nil {
		test.Fatal(err)
	}
	return token
}

func TestTokenLifetime(test *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	cases := map[string]struct {
		secret       string
		needsRenewal bool
		expired      bool
	}{
		"new":     {secret: apitest.Token(now.Add(30 * day))},
		"old":     {secret: apitest.Token(now.Add(14 * day)), needsRenewal: true},
		"expired": {secret: apitest.Token(now.Add(-time.Second)), needsRenewal: true, expired: true},
		"API key": {secret: "urn_example"},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			token := parse(test, testCase.secret)
			if token.NeedsRenewal(now) != testCase.needsRenewal || token.Expired(now) != testCase.expired {
				test.Errorf("needs renewal = %v, expired = %v", token.NeedsRenewal(now), token.Expired(now))
			}
		})
	}
	if name := parse(test, apitest.Token(now)).NetworkName; name != "example-network" {
		test.Errorf("network name = %q", name)
	}
}

func TestParseTokenRejectsOtherText(test *testing.T) {
	for _, text := range []string{"", "hello", "one.two", "a.%%%.c", "a.aGVsbG8.c", "a.bnVsbA.c", "a.e30.c"} {
		if _, err := credentials.ParseToken(text); !errors.Is(err, credentials.ErrNotAToken) {
			test.Errorf("ParseToken(%q) = %v, want ErrNotAToken", text, err)
		}
	}
}

func TestStoreKeepsTheSignInPrivate(test *testing.T) {
	directory := filepath.Join(test.TempDir(), "config", "ur")
	store := credentials.NewStore(directory)
	if _, err := store.Load(); !errors.Is(err, credentials.ErrNotSignedIn) {
		test.Fatalf("Load before Save = %v, want ErrNotSignedIn", err)
	}
	first := parse(test, "urn_first")
	second := parse(test, "urn_second")
	for _, token := range []credentials.Token{first, second} {
		if err := store.Save(token); err != nil {
			test.Fatal(err)
		}
	}
	if loaded, err := store.Load(); err != nil || loaded != second {
		test.Errorf("Load = %+v, %v, want the last sign-in saved", loaded, err)
	}
	leftovers, err := filepath.Glob(filepath.Join(directory, "credentials.json.*"))
	if err != nil || len(leftovers) != 0 {
		test.Errorf("saving left %q behind, %v", leftovers, err)
	}
	if runtime.GOOS != "windows" {
		lock := filepath.Join(directory, "credentials.lock")
		for path, want := range map[string]os.FileMode{store.Path(): 0o600, lock: 0o600, directory: 0o700} {
			information, err := os.Stat(path)
			if err != nil {
				test.Fatal(err)
			}
			if got := information.Mode().Perm(); got != want {
				test.Errorf("%s has mode %o, want %o", path, got, want)
			}
		}
	}
	for _, want := range []bool{true, false} {
		if deleted, err := store.Delete(); err != nil || deleted != want {
			test.Errorf("Delete = %v, %v, want %v", deleted, err, want)
		}
	}
}

func TestReplaceWaitsForOtherChanges(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(directory)
	old, renewed := parse(test, "urn_old"), parse(test, "urn_renewed")
	if err := store.Save(old); err != nil {
		test.Fatal(err)
	}
	// Another ur is in the middle of signing in.
	otherLock := flock.New(filepath.Join(directory, "credentials.lock"))
	if err := otherLock.Lock(); err != nil {
		test.Fatal(err)
	}
	type outcome struct {
		replaced bool
		err      error
	}
	finished := make(chan outcome, 1)
	go func() {
		replaced, err := store.Replace(old, renewed)
		finished <- outcome{replaced, err}
	}()
	select {
	case early := <-finished:
		test.Fatalf("Replace = %+v while another ur held the lock", early)
	case <-time.After(50 * time.Millisecond):
	}
	if err := os.WriteFile(store.Path(), []byte(`{"token":"urn_newer"}`), 0o600); err != nil {
		test.Fatal(err)
	}
	if err := otherLock.Unlock(); err != nil {
		test.Fatal(err)
	}
	if got := <-finished; got.replaced || got.err != nil {
		test.Errorf("Replace = %+v, want nothing replaced", got)
	}
	if loaded, err := store.Load(); err != nil || loaded.Secret != "urn_newer" {
		test.Errorf("the sign-in is now %q, %v, want the newer one", loaded.Secret, err)
	}
}

func TestChangesGiveUpOnAStuckLock(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(directory)
	store.SetLockWait(20 * time.Millisecond)
	old, other := parse(test, "urn_old"), parse(test, "urn_other")
	if err := store.Save(old); err != nil {
		test.Fatal(err)
	}
	otherLock := flock.New(filepath.Join(directory, "credentials.lock"))
	if err := otherLock.Lock(); err != nil {
		test.Fatal(err)
	}
	defer func() { _ = otherLock.Unlock() }()
	_, replaceError := store.Replace(old, other)
	_, deleteError := store.Delete()
	for action, err := range map[string]error{
		"Prepare": store.Prepare(), "Save": store.Save(other), "Replace": replaceError, "Delete": deleteError,
	} {
		if err == nil || !strings.Contains(err.Error(), "another ur is busy") {
			test.Errorf("%s = %v while another ur held the lock", action, err)
		}
	}
	if loaded, err := store.Load(); err != nil || loaded != old {
		test.Errorf("the sign-in is now %q, %v, want it unchanged", loaded.Secret, err)
	}
}

func TestPrepareNoticesAFolderThatCannotBeWrittenTo(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(directory)
	if err := store.Prepare(); err != nil {
		test.Fatal(err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "credentials.lock" {
		test.Errorf("Prepare left %v, %v, want only the lock", entries, err)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		test.Skip("a folder can't be made read-only for this user")
	}
	if err := os.Chmod(directory, 0o500); err != nil {
		test.Fatal(err)
	}
	defer func() { _ = os.Chmod(directory, 0o700) }() // so that it can be deleted
	if err := store.Prepare(); !errors.Is(err, fs.ErrPermission) {
		test.Errorf("Prepare = %v, want a permission error", err)
	}
}

func TestSigningOutWithoutASignInLeavesNoFolder(test *testing.T) {
	directory := filepath.Join(test.TempDir(), "ur")
	if deleted, err := credentials.NewStore(directory).Delete(); deleted || err != nil {
		test.Errorf("Delete = %v, %v", deleted, err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, fs.ErrNotExist) {
		test.Errorf("Stat = %v, want no folder", err)
	}
}

func TestStoreWithoutAHomeFolder(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("the folder is chosen differently on Windows")
	}
	test.Setenv("HOME", "")
	test.Setenv("XDG_CONFIG_HOME", "")
	store := credentials.DefaultStore()
	_, loadError := store.Load()
	_, deleteError := store.Delete()
	for action, err := range map[string]error{
		"Load": loadError, "Prepare": store.Prepare(), "Save": store.Save(parse(test, "urn_example")), "Delete": deleteError,
	} {
		if err == nil || !strings.Contains(err.Error(), "home folder") {
			test.Errorf("%s = %v, want it to say that there is no home folder", action, err)
		}
	}
}

func TestLoadReportsDamage(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(directory)
	for _, contents := range []string{"not JSON", `{"token":"secret-looking"}`} {
		if err := os.WriteFile(store.Path(), []byte(contents), 0o600); err != nil {
			test.Fatal(err)
		}
		_, err := store.Load()
		if err == nil || !strings.Contains(err.Error(), "damaged") || strings.Contains(err.Error(), "secret-looking") {
			test.Errorf("Load of %q = %v, want a report of damage without the contents", contents, err)
		}
	}
}

func TestDefaultDirectory(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("the folder is chosen differently on Windows")
	}
	home := test.TempDir()
	test.Setenv("HOME", home)
	for configured, want := range map[string]string{
		"":         filepath.Join(home, ".config", "ur"),
		"relative": filepath.Join(home, ".config", "ur"),
		"/custom":  "/custom/ur",
	} {
		test.Setenv("XDG_CONFIG_HOME", configured)
		if got, err := credentials.DefaultDirectory(); err != nil || got != want {
			test.Errorf("with XDG_CONFIG_HOME=%q: %q, %v, want %q", configured, got, err, want)
		}
	}
}
