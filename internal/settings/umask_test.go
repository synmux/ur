//go:build unix

package settings_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/synmux/ur/internal/settings"
)

func TestLockCanBeUsedAgainWhateverTheUmask(test *testing.T) {
	folder := test.TempDir()
	usual := syscall.Umask(0o477) // no test here runs at the same time as another
	err := settings.NewDirectory(folder).WhileLocked(context.Background(), "one.lock", time.Second, func() error { return nil })
	syscall.Umask(usual)
	if err != nil {
		test.Fatal(err)
	}
	if information, err := os.Stat(filepath.Join(folder, "one.lock")); err != nil || information.Mode().Perm() != 0o600 {
		test.Errorf("Stat = %v, %v, want mode 600", information, err)
	}
}
