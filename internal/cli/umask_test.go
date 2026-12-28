//go:build unix

package cli

import (
	"os"
	"slices"
	"syscall"
	"testing"

	"github.com/synmux/ur/internal/settings"
)

func TestDeviceRecordCanBeReadWhateverTheUmask(test *testing.T) {
	const deviceID = "0194f5a0-0000-7000-8000-000000000001"
	record := newDeviceRecord(settings.NewDirectory(test.TempDir()), "fetch", 1)
	usual := syscall.Umask(0o477) // no test here runs at the same time as another
	err := record.keep([]string{deviceID})
	syscall.Umask(usual)
	if err != nil {
		test.Fatal(err)
	}
	if information, err := os.Stat(record.path); err != nil || information.Mode().Perm() != recordMode {
		test.Errorf("Stat = %v, %v, want mode 600", information, err)
	}
	if kept, err := record.devices(); err != nil || !slices.Equal(kept, []string{deviceID}) {
		test.Errorf("devices = %q, %v, want %q", kept, err, deviceID)
	}
}
