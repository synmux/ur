package credentials_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		test.Errorf("the folder holds %d files, %v, want 1", len(entries), err)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{store.Path(): 0o600, directory: 0o700} {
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
