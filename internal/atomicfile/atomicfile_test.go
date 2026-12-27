package atomicfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/atomicfile"
)

// expectOnly checks that the folder holds one file with the contents.
func expectOnly(test *testing.T, path, want string) {
	test.Helper()
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != want {
		test.Errorf("the file holds %q, %v, want %q", contents, err, want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		test.Errorf("the folder holds %v, %v, want only the file", entries, err)
	}
}

func TestOnlyCommitReplacesTheFile(test *testing.T) {
	path := filepath.Join(test.TempDir(), "page.html")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		test.Fatal(err)
	}
	for _, commit := range []bool{false, true} {
		file, err := atomicfile.Create(path, 0o640)
		if err != nil {
			test.Fatal(err)
		}
		if _, err := file.Write([]byte("new")); err != nil {
			test.Fatal(err)
		}
		if contents, _ := os.ReadFile(path); string(contents) != "old" {
			test.Errorf("the file already holds %q", contents)
		}
		want := "old"
		if commit {
			want = "new"
			if err := file.Commit(); err != nil {
				test.Fatal(err)
			}
			if err := file.Commit(); !errors.Is(err, fs.ErrClosed) {
				test.Errorf("a second Commit = %v, want ErrClosed", err)
			}
		}
		if err := file.Discard(); err != nil {
			test.Fatal(err)
		}
		expectOnly(test, path, want)
	}
}

func TestLongestName(test *testing.T) {
	path := filepath.Join(test.TempDir(), strings.Repeat("n", 255)) // which is as long as most systems allow
	file, err := atomicfile.Create(path, 0o600)
	if err != nil {
		test.Fatal(err)
	}
	if err := file.Commit(); err != nil {
		test.Fatal(err)
	}
	expectOnly(test, path, "")
}

func TestChmodIgnoresTheUmask(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("Windows has no such modes")
	}
	path := filepath.Join(test.TempDir(), "page.html")
	file, err := atomicfile.Create(path, 0o600)
	if err != nil {
		test.Fatal(err)
	}
	if err := errors.Join(file.Chmod(0o666), file.Commit()); err != nil {
		test.Fatal(err)
	}
	if information, err := os.Stat(path); err != nil || information.Mode().Perm() != 0o666 {
		test.Errorf("Stat = %v, %v, want mode 666", information, err)
	}
}

func TestFailedCommitLeavesNothingBehind(test *testing.T) {
	path := filepath.Join(test.TempDir(), "folder")
	if err := os.Mkdir(path, 0o700); err != nil {
		test.Fatal(err)
	}
	file, err := atomicfile.Create(path, 0o600) // which can't replace a folder
	if err != nil {
		test.Fatal(err)
	}
	if err := file.Commit(); err == nil {
		test.Error("Commit replaced a folder")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		test.Errorf("the parent holds %v, %v, want only the folder", entries, err)
	}
	if _, err := atomicfile.Create(filepath.Join(path, "missing", "page.html"), 0o600); !errors.Is(err, fs.ErrNotExist) {
		test.Errorf("Create in a missing folder = %v, want ErrNotExist", err)
	}
}
