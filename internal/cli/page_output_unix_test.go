//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
)

// openAgain returns the number of a descriptor for a file, as a shell opens one. ur closes
// it.
func openAgain(test *testing.T, path string, flags int) int {
	test.Helper()
	descriptor, err := syscall.Open(path, flags, 0)
	if err != nil {
		test.Fatal(err)
	}
	return descriptor
}

func TestFetchToADescriptorAddsToItsFile(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	folders := []string{"/dev/fd"}
	if runtime.GOOS == "linux" {
		folders = append(folders, "/proc/self/fd")
	}
	for _, folder := range folders {
		path := filepath.Join(test.TempDir(), "log.txt")
		if err := os.WriteFile(path, []byte("earlier "), 0o600); err != nil {
			test.Fatal(err)
		}
		descriptor := openAgain(test, path, syscall.O_WRONLY|syscall.O_APPEND) // as with "3>> log.txt"
		fixture.mustRun("fetch", "site.example", "--out", fmt.Sprintf("%s/%d", folder, descriptor))
		expectFile(test, path, "earlier the page")
	}
}

func TestFetchToADescriptorThatCannotBeWrittenTo(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	path := filepath.Join(test.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		test.Fatal(err)
	}
	name := fmt.Sprintf("/dev/fd/%d", openAgain(test, path, syscall.O_RDONLY))
	fixture.mustFail("Couldn't save to "+name+": bad file descriptor.", "fetch", "site.example", "--out", name)
	expectFile(test, path, "keep")
	if added := len(fixture.server.Requests(apitest.PathCreateDevice)); added != 0 {
		test.Errorf("ur added %d devices before it checked the file", added)
	}
}

func TestFetchToAPipeThatNobodyReadsCanBeCancelled(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	path := filepath.Join(test.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(20*time.Millisecond, cancel)
	ended := make(chan int, 1)
	go func() { ended <- fixture.app.Run(ctx, []string{"fetch", "site.example", "--out", path}) }()
	select {
	case exitCode := <-ended:
		if stderr := fixture.stderr.String(); exitCode != 130 || stderr != "Cancelled.\n" {
			test.Errorf("exit %d, stderr = %q", exitCode, stderr)
		}
	case <-time.After(10 * time.Second):
		test.Error("ur still waits for somebody to read the pipe")
	}
}
