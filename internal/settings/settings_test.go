package settings_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/synmux/ur/internal/settings"
)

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
		if got, err := settings.DefaultDirectory().Path(); err != nil || got != want {
			test.Errorf("with XDG_CONFIG_HOME=%q: %q, %v, want %q", configured, got, err, want)
		}
	}
}

func TestOnlyOneActionRunsUnderALock(test *testing.T) {
	directory := settings.NewDirectory(filepath.Join(test.TempDir(), "ur"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	unwanted := func() error {
		test.Error("an action ran while another held the lock")
		return nil
	}
	err := directory.WhileLocked(ctx, "one.lock", time.Second, func() error {
		if err := directory.WhileLocked(ctx, "one.lock", 20*time.Millisecond, unwanted); !errors.Is(err, settings.ErrBusy) {
			test.Errorf("a second action under the lock = %v, want ErrBusy", err)
		}
		if err := directory.WhileLocked(ctx, "two.lock", time.Second, func() error { return fs.ErrInvalid }); !errors.Is(err, fs.ErrInvalid) {
			test.Errorf("an action under another lock = %v, want its own error", err)
		}
		cancel()
		if err := directory.WhileLocked(ctx, "one.lock", time.Minute, unwanted); !errors.Is(err, context.Canceled) {
			test.Errorf("a cancelled wait = %v, want context.Canceled", err)
		}
		return nil
	})
	if err != nil {
		test.Error(err)
	}
	if err := directory.WhileLocked(context.Background(), "one.lock", time.Second, func() error { return nil }); err != nil {
		test.Errorf("the lock wasn't released: %v", err)
	}
}

func TestACancelledActionMakesNoFolder(test *testing.T) {
	path := filepath.Join(test.TempDir(), "ur")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	err := settings.NewDirectory(path).WhileLocked(cancelled, "one.lock", time.Second, func() error {
		test.Error("the action ran")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		test.Errorf("WhileLocked = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		test.Errorf("Stat = %v, want no folder", err)
	}
}

func TestAClaimLastsUntilItIsReleased(test *testing.T) {
	directory := settings.NewDirectory(filepath.Join(test.TempDir(), "ur"))
	release, err := directory.Claim("one.lock")
	if err != nil {
		test.Fatal(err)
	}
	if _, err := directory.Claim("one.lock"); !errors.Is(err, settings.ErrBusy) {
		test.Errorf("a second claim = %v, want ErrBusy", err)
	}
	releaseOther, err := directory.Claim("two.lock")
	if err != nil {
		test.Fatalf("a claim to another lock = %v", err)
	}
	releaseOther()
	release()
	releaseAgain, err := directory.Claim("one.lock")
	if err != nil {
		test.Fatalf("the claim wasn't released: %v", err)
	}
	releaseAgain()
}

func TestWithoutAFolderThereIsNoLock(test *testing.T) {
	file := filepath.Join(test.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		test.Fatal(err)
	}
	directories := map[string]settings.Directory{"inside a file": settings.NewDirectory(filepath.Join(file, "ur"))}
	if runtime.GOOS != "windows" {
		test.Setenv("HOME", "")
		test.Setenv("XDG_CONFIG_HOME", "")
		directories["no home folder"] = settings.DefaultDirectory()
	}
	for name, directory := range directories {
		err := directory.WhileLocked(context.Background(), "one.lock", time.Second, func() error {
			test.Errorf("%s: the action ran without a lock", name)
			return nil
		})
		var lockError *settings.LockError
		if !errors.As(err, &lockError) {
			test.Errorf("%s: WhileLocked = %v, want a LockError", name, err)
		}
		if _, err := directory.Claim("one.lock"); !errors.As(err, &lockError) {
			test.Errorf("%s: Claim = %v, want a LockError", name, err)
		}
	}
}
