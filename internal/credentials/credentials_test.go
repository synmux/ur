package credentials_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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
	"github.com/synmux/ur/internal/settings"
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

func TestTokenSaysWhoseItIs(test *testing.T) {
	const expires = 1_800_000_000
	for claims, want := range map[string]credentials.Token{
		`{"network_id":"0195-id","network_name":"home","exp":1800000000}`: {NetworkID: "0195-id", NetworkName: "home"},
		`{"network_name":"home","exp":1800000000}`:                        {NetworkName: "home"},
		`{"network_id":null,"exp":1800000000}`:                            {},
		`{"network_id":7,"network_name":"home","exp":1800000000}`:         {NetworkName: "home"},
	} {
		want.Secret = "header." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
		want.Expires = time.Unix(expires, 0)
		if got := parse(test, want.Secret); got != want {
			test.Errorf("%s gives %+v, want %+v", claims, got, want)
		}
	}
	if key := parse(test, "urn_example"); key.NetworkID != "" {
		test.Errorf("an API key has the network ID %q", key.NetworkID)
	}
}

func TestClean(test *testing.T) {
	for secret, want := range map[string]string{
		"urn_example": "urn_example", " urn_exam\r\nple\n": "urn_example", "one.\ttwo.\u00a0three": "one.two.three", " \n": "",
	} {
		if got := credentials.Clean(secret); got != want {
			test.Errorf("Clean(%q) = %q, want %q", secret, got, want)
		}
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
	store := credentials.NewStore(settings.NewDirectory(directory))
	if _, err := store.Load(); !errors.Is(err, credentials.ErrNotSignedIn) {
		test.Fatalf("Load before Save = %v, want ErrNotSignedIn", err)
	}
	first := parse(test, "urn_first")
	second := parse(test, "urn_second")
	for _, token := range []credentials.Token{first, second} {
		if err := store.Save(context.Background(), token); err != nil {
			test.Fatal(err)
		}
	}
	if loaded, err := store.Load(); err != nil || loaded != second {
		test.Errorf("Load = %+v, %v, want the last sign-in saved", loaded, err)
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 2 {
		test.Errorf("the folder holds %v, %v, want only the sign-in and its lock", entries, err)
	}
	if runtime.GOOS != "windows" {
		lock := filepath.Join(directory, "credentials.lock")
		for path, want := range map[string]os.FileMode{filepath.Join(directory, "credentials.json"): 0o600, lock: 0o600, directory: 0o700} {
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
		if deleted, err := store.Delete(context.Background()); err != nil || deleted != want {
			test.Errorf("Delete = %v, %v, want %v", deleted, err, want)
		}
	}
}

func TestReplaceWaitsForOtherChanges(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(settings.NewDirectory(directory))
	old, renewed := parse(test, "urn_old"), parse(test, "urn_renewed")
	if err := store.Save(context.Background(), old); err != nil {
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
		replaced, err := store.Replace(context.Background(), old, renewed)
		finished <- outcome{replaced, err}
	}()
	select {
	case early := <-finished:
		test.Fatalf("Replace = %+v while another ur held the lock", early)
	case <-time.After(50 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(directory, "credentials.json"), []byte(`{"token":"urn_newer"}`), 0o600); err != nil {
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
	store := credentials.NewStore(settings.NewDirectory(directory))
	store.SetLockWait(20 * time.Millisecond)
	old, other := parse(test, "urn_old"), parse(test, "urn_other")
	if err := store.Save(context.Background(), old); err != nil {
		test.Fatal(err)
	}
	otherLock := flock.New(filepath.Join(directory, "credentials.lock"))
	if err := otherLock.Lock(); err != nil {
		test.Fatal(err)
	}
	defer func() { _ = otherLock.Unlock() }()
	_, replaceError := store.Replace(context.Background(), old, other)
	_, deleteError := store.Delete(context.Background())
	for action, err := range map[string]error{
		"Prepare": store.Prepare(context.Background()), "Save": store.Save(context.Background(), other), "Replace": replaceError, "Delete": deleteError,
	} {
		if err == nil || !strings.Contains(err.Error(), "another ur is busy") {
			test.Errorf("%s = %v while another ur held the lock", action, err)
		}
	}
	if loaded, err := store.Load(); err != nil || loaded != old {
		test.Errorf("the sign-in is now %q, %v, want it unchanged", loaded.Secret, err)
	}
}

func TestCancellingEndsTheWaitForTheLock(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(settings.NewDirectory(directory))
	store.SetLockWait(time.Minute)
	old, other := parse(test, "urn_old"), parse(test, "urn_other")
	if err := store.Save(context.Background(), old); err != nil {
		test.Fatal(err)
	}
	changes := map[string]func(context.Context) error{
		"Prepare": store.Prepare,
		"Save":    func(ctx context.Context) error { return store.Save(ctx, other) },
		"Replace": func(ctx context.Context) error { _, err := store.Replace(ctx, old, other); return err },
		"Delete":  func(ctx context.Context) error { _, err := store.Delete(ctx); return err },
	}
	otherLock := flock.New(filepath.Join(directory, "credentials.lock"))
	for _, isLocked := range []bool{true, false} {
		if isLocked {
			if err := otherLock.Lock(); err != nil {
				test.Fatal(err)
			}
		} else if err := otherLock.Unlock(); err != nil {
			test.Fatal(err)
		}
		for action, change := range changes {
			ctx, cancel := context.WithCancel(context.Background())
			if isLocked {
				time.AfterFunc(20*time.Millisecond, cancel)
			} else {
				cancel()
			}
			started := time.Now()
			if err := change(ctx); !errors.Is(err, context.Canceled) {
				test.Errorf("%s = %v, want context.Canceled", action, err)
			}
			if waited := time.Since(started); waited > 10*time.Second {
				test.Errorf("%s went on for %v", action, waited)
			}
			cancel()
		}
	}
	if loaded, err := store.Load(); err != nil || loaded != old {
		test.Errorf("the sign-in is now %q, %v, want it unchanged", loaded.Secret, err)
	}
}

func TestPrepareNoticesAFolderThatCannotBeWrittenTo(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(settings.NewDirectory(directory))
	if err := store.Prepare(context.Background()); err != nil {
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
	if err := store.Prepare(context.Background()); !errors.Is(err, fs.ErrPermission) {
		test.Errorf("Prepare = %v, want a permission error", err)
	}
}

func TestSigningOutWithoutASignInLeavesNoFolder(test *testing.T) {
	directory := filepath.Join(test.TempDir(), "ur")
	if deleted, err := credentials.NewStore(settings.NewDirectory(directory)).Delete(context.Background()); deleted || err != nil {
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
	store := credentials.NewStore(settings.DefaultDirectory())
	_, loadError := store.Load()
	_, deleteError := store.Delete(context.Background())
	for action, err := range map[string]error{
		"Load": loadError, "Prepare": store.Prepare(context.Background()), "Save": store.Save(context.Background(), parse(test, "urn_example")), "Delete": deleteError,
	} {
		if err == nil || !strings.Contains(err.Error(), "home folder") {
			test.Errorf("%s = %v, want it to say that there is no home folder", action, err)
		}
	}
}

func TestLoadReportsDamage(test *testing.T) {
	directory := test.TempDir()
	store := credentials.NewStore(settings.NewDirectory(directory))
	for _, contents := range []string{"not JSON", `{"token":"secret-looking"}`} {
		if err := os.WriteFile(filepath.Join(directory, "credentials.json"), []byte(contents), 0o600); err != nil {
			test.Fatal(err)
		}
		_, err := store.Load()
		want := "your saved sign-in at " + filepath.Join(directory, "credentials.json") + " is damaged. Run `ur login` to sign in again"
		if err == nil || err.Error() != want {
			test.Errorf("Load of %q = %v, want %q", contents, err, want)
		}
	}
}

func TestCopiesOfTheSignInThatACrashLeft(test *testing.T) {
	token := parse(test, "urn_example")
	for name, testCase := range map[string]struct{ isSignedIn, isSaving bool }{
		"Save": {isSaving: true}, "Delete": {isSignedIn: true}, "Delete after a crash of the first sign-in": {},
	} {
		test.Run(name, func(test *testing.T) {
			directory := test.TempDir()
			store := credentials.NewStore(settings.NewDirectory(directory))
			if testCase.isSignedIn {
				if err := store.Save(context.Background(), token); err != nil {
					test.Fatal(err)
				}
			}
			old, young := filepath.Join(directory, "ur-abandoned.tmp"), filepath.Join(directory, "ur-running.tmp")
			for path, age := range map[string]time.Duration{old: 61 * time.Minute, young: 59 * time.Minute} {
				changed := time.Now().Add(-age)
				if err := errors.Join(os.WriteFile(path, []byte("urn_example"), 0o600), os.Chtimes(path, changed, changed)); err != nil {
					test.Fatal(err)
				}
			}
			if testCase.isSaving {
				if err := store.Save(context.Background(), token); err != nil {
					test.Fatal(err)
				}
			} else if deleted, err := store.Delete(context.Background()); err != nil || deleted != testCase.isSignedIn {
				test.Errorf("Delete = %v, %v, want %v", deleted, err, testCase.isSignedIn)
			}
			if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
				test.Errorf("the old copy is still there: %v", err)
			}
			if _, err := os.Stat(young); err != nil {
				test.Errorf("a file that can still be in use is gone: %v", err)
			}
		})
	}
}

func TestSignInBehindALink(test *testing.T) {
	folder := test.TempDir()
	directory, elsewhere := filepath.Join(folder, "ur"), filepath.Join(folder, "elsewhere")
	if err := errors.Join(os.Mkdir(directory, 0o700), os.Mkdir(elsewhere, 0o700)); err != nil {
		test.Fatal(err)
	}
	link, file := filepath.Join(directory, "credentials.json"), filepath.Join(elsewhere, "sign-in.json")
	store := credentials.NewStore(settings.NewDirectory(directory))
	first, second := parse(test, "urn_first"), parse(test, "urn_second")
	for name, target := range map[string]string{"absolute": file, "relative": filepath.Join("..", "elsewhere", "sign-in.json")} {
		test.Run(name, func(test *testing.T) {
			if err := os.Symlink(target, link); err != nil {
				test.Skip("this user can't make links here")
			}
			if deleted, err := store.Delete(context.Background()); deleted || err != nil {
				test.Errorf("Delete before there is a sign-in = %v, %v", deleted, err)
			}
			for _, token := range []credentials.Token{first, second} { // the first makes the file
				if err := errors.Join(store.Prepare(context.Background()), store.Save(context.Background(), token)); err != nil {
					test.Fatal(err)
				}
				if information, err := os.Lstat(link); err != nil || information.Mode()&fs.ModeSymlink == 0 {
					test.Errorf("Lstat = %v, %v, want the link", information, err)
				}
				if contents, err := os.ReadFile(file); err != nil || !strings.Contains(string(contents), token.Secret) {
					test.Errorf("the file behind the link holds %q, %v, want %q", contents, err, token.Secret)
				}
			}
			if replaced, err := store.Replace(context.Background(), second, first); !replaced || err != nil {
				test.Errorf("Replace = %v, %v", replaced, err)
			}
			if loaded, err := store.Load(); err != nil || loaded != first {
				test.Errorf("Load = %+v, %v, want the last sign-in saved", loaded, err)
			}
			abandoned := filepath.Join(elsewhere, "ur-abandoned.tmp")
			if err := errors.Join(os.WriteFile(abandoned, nil, 0o600), os.Chtimes(abandoned, time.Unix(0, 0), time.Unix(0, 0))); err != nil {
				test.Fatal(err)
			}
			if deleted, err := store.Delete(context.Background()); !deleted || err != nil {
				test.Errorf("Delete = %v, %v", deleted, err)
			}
			for _, path := range []string{link, file, abandoned} {
				if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
					test.Errorf("%s is still there: %v", path, err)
				}
			}
		})
	}
}

// Linux follows 40 links, so what ur can read it can save too.
func TestAsManyLinksAsLinuxFollows(test *testing.T) {
	directory := test.TempDir()
	const count = 40
	next := "sign-in.json"
	for number := range count {
		name := fmt.Sprintf("link-%d", number)
		if number == count-1 {
			name = "credentials.json"
		}
		if err := os.Symlink(next, filepath.Join(directory, name)); err != nil {
			test.Skip("this user can't make links here")
		}
		next = name
	}
	store := credentials.NewStore(settings.NewDirectory(directory))
	if err := store.Save(context.Background(), parse(test, "urn_example")); err != nil {
		test.Fatal(err)
	}
	if contents, err := os.ReadFile(filepath.Join(directory, "sign-in.json")); err != nil || !strings.Contains(string(contents), "urn_example") {
		test.Errorf("the file behind the links holds %q, %v", contents, err)
	}
}

func TestLinksThatLeadNowhere(test *testing.T) {
	directory := test.TempDir()
	link := filepath.Join(directory, "credentials.json")
	if err := os.Symlink("credentials.json", link); err != nil {
		test.Skip("this user can't make links here")
	}
	store := credentials.NewStore(settings.NewDirectory(directory))
	if err := store.Save(context.Background(), parse(test, "urn_example")); err == nil || !strings.Contains(err.Error(), "too many links") {
		test.Errorf("Save through a link to itself = %v", err)
	}
	if err := errors.Join(os.Remove(link), os.Symlink(filepath.Join(directory, "missing", "file"), link)); err != nil {
		test.Fatal(err)
	}
	if err := store.Prepare(context.Background()); !errors.Is(err, fs.ErrNotExist) {
		test.Errorf("Prepare for a file in a missing folder = %v, want ErrNotExist", err)
	}
	if deleted, err := store.Delete(context.Background()); deleted || err != nil {
		test.Errorf("Delete = %v, %v", deleted, err)
	}
}
