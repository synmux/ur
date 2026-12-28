package atomicfile_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Go opens files so that Windows doesn't let anybody replace them meanwhile.
func TestCommitWaitsForSomebodyWhoReadsTheFile(test *testing.T) {
	path := filepath.Join(test.TempDir(), "credentials.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		test.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		test.Fatal(err)
	}
	file := writeNew(test, path, "new")
	time.AfterFunc(100*time.Millisecond, func() { _ = reader.Close() })
	if err := file.Commit(); err != nil {
		test.Fatal(err)
	}
	expectOnly(test, path, "new")
}
