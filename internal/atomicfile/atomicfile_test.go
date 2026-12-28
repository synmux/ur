package atomicfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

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

// writeNew starts the next version of a file, with contents.
func writeNew(test *testing.T, path, contents string) *atomicfile.File {
	test.Helper()
	file, err := atomicfile.Create(path, 0o600)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := file.Write([]byte(contents)); err != nil {
		test.Fatal(err)
	}
	return file
}

func TestCommitOrCopy(test *testing.T) {
	busy := func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EBUSY}
	}
	cases := map[string]struct {
		// old is what the file holds before. An empty one means that there is none.
		old       string
		replace   func(from, to string) error
		commit    func(*atomicfile.File) error
		wantError error
		want      string
	}{
		"a file that can be replaced": {old: "old", commit: (*atomicfile.File).CommitOrCopy, want: "new"},
		"a new file":                  {commit: (*atomicfile.File).CommitOrCopy, want: "new"},
		"a file that can only be written to": {
			old: "older and longer", replace: busy, commit: (*atomicfile.File).CommitOrCopy, want: "new",
		},
		"nothing to write to":    {replace: busy, commit: (*atomicfile.File).CommitOrCopy, wantError: syscall.EBUSY},
		"Commit doesn't copy it": {old: "old", replace: busy, commit: (*atomicfile.File).Commit, wantError: syscall.EBUSY, want: "old"},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			path := filepath.Join(test.TempDir(), "page.html")
			var before os.FileInfo
			if testCase.old != "" {
				if err := os.WriteFile(path, []byte(testCase.old), 0o600); err != nil {
					test.Fatal(err)
				}
				var err error
				if before, err = os.Stat(path); err != nil {
					test.Fatal(err)
				}
			}
			file := writeNew(test, path, "new")
			if testCase.replace != nil {
				file.SetReplace(testCase.replace)
			}
			if err := testCase.commit(file); !errors.Is(err, testCase.wantError) {
				test.Errorf("the error is %v, want %v", err, testCase.wantError)
			}
			if err := file.Commit(); !errors.Is(err, fs.ErrClosed) {
				test.Errorf("a second Commit = %v, want ErrClosed", err)
			}
			if err := file.Discard(); err != nil {
				test.Error(err)
			}
			if testCase.want == "" {
				if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 0 {
					test.Errorf("the folder holds %v, %v, want nothing", entries, err)
				}
				return
			}
			expectOnly(test, path, testCase.want)
			if testCase.old == "" || testCase.replace == nil {
				return
			}
			if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
				test.Errorf("the file is another one now, %v", err)
			}
		})
	}
}

func TestCommitOrCopyLeavesAFolder(test *testing.T) {
	path := filepath.Join(test.TempDir(), "folder")
	if err := os.Mkdir(path, 0o700); err != nil {
		test.Fatal(err)
	}
	if err := writeNew(test, path, "new").CommitOrCopy(); err == nil {
		test.Error("CommitOrCopy replaced a folder")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		test.Errorf("the parent holds %v, %v, want only the folder", entries, err)
	}
}

// Somebody else can put a link there while a page arrives, in a folder such as /tmp where
// ur can't replace it.
func TestCommitOrCopyFollowsNoLink(test *testing.T) {
	folder := test.TempDir()
	path, private := filepath.Join(folder, "page.html"), filepath.Join(folder, "private")
	if err := os.WriteFile(private, []byte("old"), 0o600); err != nil {
		test.Fatal(err)
	}
	if err := os.Symlink(private, path); err != nil {
		test.Skip("this user can't make links here")
	}
	file := writeNew(test, path, "new")
	file.SetReplace(func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EPERM}
	})
	if err := file.CommitOrCopy(); !errors.Is(err, syscall.EPERM) {
		test.Errorf("CommitOrCopy onto a link = %v, want EPERM", err)
	}
	if contents, err := os.ReadFile(private); err != nil || string(contents) != "old" {
		test.Errorf("the file behind the link holds %q, %v", contents, err)
	}
}

// A ".." after a linked folder leads to the parent of the folder behind the link.
func TestRemoveAbandonedBehindALinkedFolder(test *testing.T) {
	folder := test.TempDir()
	inside, link := filepath.Join(folder, "elsewhere", "inside"), filepath.Join(folder, "link")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		test.Fatal(err)
	}
	if err := os.Symlink(inside, link); err != nil {
		test.Skip("this user can't make links here")
	}
	if runtime.GOOS == "windows" {
		test.Skip("Windows works out a \"..\" before it follows a link")
	}
	abandoned, other := filepath.Join(folder, "elsewhere", "ur-abandoned.tmp"), filepath.Join(folder, "ur-abandoned.tmp")
	longAgo := time.Now().Add(-2 * time.Hour)
	for _, path := range []string{abandoned, other} {
		if err := errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, longAgo, longAgo)); err != nil {
			test.Fatal(err)
		}
	}
	if err := atomicfile.RemoveAbandoned(link+string(filepath.Separator)+"..", time.Hour); err != nil {
		test.Error(err)
	}
	if _, err := os.Stat(abandoned); !errors.Is(err, fs.ErrNotExist) {
		test.Errorf("the abandoned file is still there: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		test.Errorf("a file in another folder is gone: %v", err)
	}
}

func TestRemoveAbandoned(test *testing.T) {
	folder := test.TempDir()
	const age = time.Hour
	now := time.Now()
	add := func(name string, changed time.Time) {
		path := filepath.Join(folder, name)
		if err := errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, changed, changed)); err != nil {
			test.Fatal(err)
		}
	}
	// What Create itself makes has to go, whatever it calls that.
	for range 20 {
		if err := writeNew(test, filepath.Join(folder, "page.html"), "abandoned").Abandon(); err != nil {
			test.Fatal(err)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 20 {
		test.Fatalf("the folder holds %v, %v, want 20 files", entries, err)
	}
	for _, entry := range entries {
		add(entry.Name(), now.Add(-2*age))
	}
	kept := []string{
		"credentials.json", "ur-.tmp", "ur-0a.tmp", "ur-A.tmp", "ur-a.tmp.txt", "ur-my notes.tmp",
		"ur-zzzzzzzzzzzzzz.tmp", // which is more than 64 bits
		"x-ur-a.tmp",
	}
	for _, name := range kept {
		add(name, now.Add(-2*age))
	}
	add("ur-young.tmp", now.Add(-age/2))
	if err := os.Mkdir(filepath.Join(folder, "ur-folder.tmp"), 0o700); err != nil {
		test.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(folder, "ur-folder.tmp"), now.Add(-2*age), now.Add(-2*age)); err != nil {
		test.Fatal(err)
	}
	kept = append(kept, "ur-young.tmp", "ur-folder.tmp")

	if err := atomicfile.RemoveAbandoned(folder, age); err != nil {
		test.Fatal(err)
	}
	var left []string
	if entries, err = os.ReadDir(folder); err != nil {
		test.Fatal(err)
	}
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	slices.Sort(kept)
	if !slices.Equal(left, kept) {
		test.Errorf("the folder holds %q, want %q", left, kept)
	}
	if err := atomicfile.RemoveAbandoned(filepath.Join(folder, "missing"), age); err != nil {
		test.Errorf("in a missing folder: %v", err)
	}
}
