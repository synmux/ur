//go:build unix

package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/settings"
)

// The environment of a program that TestAsProgram becomes.
const (
	programArguments = "UR_TEST_ARGUMENTS"
	programSettings  = "UR_TEST_SETTINGS"
	programMood      = "UR_TEST_MOOD"

	removesSlowly = "removes slowly"
	readsSlowly   = "reads slowly"
)

// TestAsProgram tests nothing by itself. It is ur in a process of its own, with the
// usual stand-ins, for the tests that send signals or need the real standard output.
func TestAsProgram(test *testing.T) {
	arguments := os.Getenv(programArguments)
	if arguments == "" {
		return
	}
	fixture, network := newFetchFixture(test)
	token := fixture.savedToken()
	directory := settings.NewDirectory(os.Getenv(programSettings))
	fixture.app.Settings, fixture.app.Store = directory, credentials.NewStore(directory)
	fixture.app.EnvironmentToken = token
	fixture.app.Stdin, fixture.app.Stdout, fixture.app.Stderr = os.Stdin, os.Stdout, os.Stderr
	network.AddSite("long.example", func(response http.ResponseWriter, _ *http.Request) {
		_, _ = io.Copy(response, io.LimitReader(endless{}, 1<<20))
	})
	switch os.Getenv(programMood) {
	case removesSlowly:
		fixture.server.Before(apitest.PathRemoveDevice, func() { time.Sleep(time.Minute) })
	case readsSlowly:
		network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) {
			_, _ = os.Stderr.WriteString("The page is on its way.\n")
			<-request.Context().Done()
		})
	}
	os.Exit(fixture.app.Run(context.Background(), strings.Fields(arguments)))
}

// endless has as many lines as anybody wants.
type endless struct{}

func (endless) Read(contents []byte) (int, error) {
	for index := range contents {
		contents[index] = "a line\n"[index%7]
	}
	return len(contents), nil
}

// program is ur in a process of its own.
type program struct {
	test     *testing.T
	command  *exec.Cmd
	settings string
	stderr   *os.File
	printed  bytes.Buffer
}

// startProgram starts ur. What it prints to stdout goes to the given file.
func startProgram(test *testing.T, stdout *os.File, mood, arguments string) *program {
	test.Helper()
	stderr, writer, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	started := &program{test: test, command: exec.Command(os.Args[0], "-test.run=^TestAsProgram$"), settings: test.TempDir(), stderr: stderr}
	started.command.Env = append(os.Environ(),
		programArguments+"="+arguments, programSettings+"="+started.settings, programMood+"="+mood)
	started.command.Stdout, started.command.Stderr = stdout, writer
	if err := errors.Join(started.command.Start(), writer.Close()); err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		_ = started.command.Process.Kill() // which does nothing after the end
		_ = stderr.Close()
	})
	return started
}

// waitFor reads what ur prints to stderr until it has said something.
func (started *program) waitFor(message string) {
	started.test.Helper()
	if err := started.stderr.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		started.test.Fatal(err)
	}
	buffer := make([]byte, 4096)
	for !strings.Contains(started.printed.String(), message) {
		count, err := started.stderr.Read(buffer)
		started.printed.Write(buffer[:count])
		if err != nil {
			started.test.Fatalf("stderr = %q, %v, want %q", started.printed.String(), err, message)
		}
	}
}

func (started *program) signal(sent syscall.Signal) {
	started.test.Helper()
	if err := started.command.Process.Signal(sent); err != nil {
		started.test.Fatal(err)
	}
}

// end waits for the end of ur. It returns the rest of what ur printed to stderr too.
func (started *program) end() (stderr string, status syscall.WaitStatus) {
	started.test.Helper()
	if err := started.stderr.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		started.test.Fatal(err)
	}
	if _, err := io.Copy(&started.printed, started.stderr); err != nil {
		started.test.Fatalf("ur is still running, and printed %q: %v", started.printed.String(), err)
	}
	_ = started.command.Wait() // the status says the same
	return started.printed.String(), started.command.ProcessState.Sys().(syscall.WaitStatus)
}

// recorded returns the records of devices that are still there.
func (started *program) recorded() []string {
	started.test.Helper()
	records, err := filepath.Glob(filepath.Join(started.settings, "*.device"))
	if err != nil {
		started.test.Fatal(err)
	}
	return records
}

func TestEverySignalCleansUp(test *testing.T) {
	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if signal.Ignored(sent) {
			continue // because nohup runs the tests
		}
		started := startProgram(test, nil, readsSlowly, "fetch site.example")
		started.waitFor("The page is on its way.\n")
		started.signal(sent)
		if stderr, status := started.end(); status.ExitStatus() != 130 || !strings.HasSuffix(stderr, "\nCancelled.\n") {
			test.Errorf("after %v, ur ended with %v and printed %q", sent, status, stderr)
		}
		if left := started.recorded(); len(left) != 0 {
			test.Errorf("after %v, ur left the records %q", sent, left)
		}
	}
}

func TestSlowRemovalCanBeLeftToTheNextOne(test *testing.T) {
	started := startProgram(test, nil, removesSlowly, "fetch site.example")
	started.waitFor("Fetching site.example")
	time.Sleep(200 * time.Millisecond) // the removal has begun by now
	for range 3 {                      // which people do
		started.signal(syscall.SIGINT)
		time.Sleep(20 * time.Millisecond)
	}
	started.waitFor("Removing `ur fetch` from your devices. Press Ctrl-C to leave that to the next `ur fetch`.\n")
	started.signal(syscall.SIGINT)
	if stderr, status := started.end(); !status.Signaled() || status.Signal() != syscall.SIGINT {
		test.Errorf("ur ended with %v and printed %q, want the signal to end it", status, stderr)
	}
	if left := started.recorded(); len(left) != 1 {
		test.Errorf("ur left the records %q, want one for the next `ur fetch`", left)
	}
}

func TestClosedPipeEndsQuietly(test *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	started := startProgram(test, writer, "", "fetch long.example")
	if _, err := io.ReadFull(reader, make([]byte, 10)); err != nil { // as in `ur fetch long.example | head -c 10`
		test.Fatal(err)
	}
	if err := errors.Join(reader.Close(), writer.Close()); err != nil {
		test.Fatal(err)
	}
	stderr, status := started.end()
	if status.ExitStatus() != 141 || !strings.HasSuffix(stderr, "Fetching long.example from Iceland.\n") {
		test.Errorf("ur ended with %v and printed %q", status, stderr)
	}
	if left := started.recorded(); len(left) != 0 {
		test.Errorf("ur left the records %q", left)
	}
}

func TestEveryCommandSurvivesAClosedPipe(test *testing.T) {
	fixture := newFixture(test)
	reader, writer, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		test.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	fixture.app.Stdout = writer
	for _, arguments := range [][]string{{"locations"}, {"locations", "--json"}, {"--version"}, {"version"}, {"version", "--json"}} {
		if _, stderr, exitCode := fixture.run(arguments...); exitCode != 141 || stderr != "" {
			test.Errorf("ur %q exited with %d and printed %q", arguments, exitCode, stderr)
		}
	}
}
