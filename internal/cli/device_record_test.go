package cli

import (
	"os"
	"testing"

	"github.com/synmux/ur/internal/settings"
)

// What can't be read can still have the IDs of devices that somebody has to remove.
func TestDeviceRecordThatCannotBeReadStays(test *testing.T) {
	directory := settings.NewDirectory(test.TempDir())
	record, other := newDeviceRecord(directory, "mux", 1), newDeviceRecord(directory, "mux", 2)
	if err := os.Mkdir(other.path, 0o700); err != nil { // which nobody can read as a file
		test.Fatal(err)
	}
	other.drop("0194f5a0-0000-7000-8000-000000000001")
	record.adopt(other)
	if _, err := os.Stat(other.path); err != nil {
		test.Errorf("the record is gone: %v", err)
	}
}
