//go:build unix

package credentials_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/settings"
)

func TestSavedSignInCanBeReadWhateverTheUmask(test *testing.T) {
	folder := test.TempDir()
	store := credentials.NewStore(settings.NewDirectory(folder))
	token := parse(test, apitest.Token(time.Now().Add(time.Hour)))
	if err := store.Save(context.Background(), token); err != nil { // which makes the lock too
		test.Fatal(err)
	}
	usual := syscall.Umask(0o477) // no test here runs at the same time as another
	err := store.Save(context.Background(), token)
	syscall.Umask(usual)
	if err != nil {
		test.Fatal(err)
	}
	if information, err := os.Stat(filepath.Join(folder, "credentials.json")); err != nil || information.Mode().Perm() != 0o600 {
		test.Errorf("Stat = %v, %v, want mode 600", information, err)
	}
}
