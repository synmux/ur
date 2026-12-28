package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/exit"
)

const connectingBest = "Connecting to URnetwork. Location: Best available, usually your own country.\n"

// cancelDuring returns a context that ends when a request to a path has arrived for the
// given time. URnetwork then takes a little longer to answer.
func (fixture *linkedFixture) cancelDuring(path string, count int) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	fixture.test.Cleanup(cancel)
	requests := 0
	fixture.server.After(path, func() {
		if requests++; requests == count {
			cancel()
			time.Sleep(20 * time.Millisecond)
		}
	})
	return ctx
}

// writeRecord replaces the record of the first `ur fetch`.
func (fixture *linkedFixture) writeRecord(contents string) (path string) {
	fixture.test.Helper()
	path = filepath.Join(fixture.settingsPath(), "fetch-1.device")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		fixture.test.Fatal(err)
	}
	return path
}

// Without the answer, nobody would know which device to remove.
func TestCancellingWhileTheDeviceIsMadeRemovesIt(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	ctx := fixture.cancelDuring(apitest.PathCreateDevice, 1)
	exitCode := fixture.app.Run(ctx, []string{"fetch", "site.example"})
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != connectingBest+"Cancelled.\n" {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
	if removals := len(fixture.server.Requests(apitest.PathRemoveDevice)); removals != 1 {
		test.Errorf("ur asked to remove %d devices, want 1", removals)
	}
	fixture.expectDevices()
}

func TestCancellingWhenURnetworkDoesNotSayWhatItMade(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.app.SetLateAnswerWait(10 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	answers := make(chan struct{})
	fixture.server.After(apitest.PathCreateDevice, func() {
		cancel()
		<-answers
	})
	exitCode := fixture.app.Run(ctx, []string{"fetch", "site.example"})
	close(answers)
	want := connectingBest + "It isn't clear whether `ur fetch` was added to your devices: you cancelled before URnetwork answered. Check with `ur devices`.\n"
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != want {
		test.Errorf("exit %d, stderr = %q, want %q", exitCode, stderr, want)
	}
}

func TestCancellingBeforeTheDeviceIsMadeMakesNone(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	left := "0194f5a0-0000-7000-8000-000000000001"
	fixture.writeRecord(left + "\n")
	ctx := fixture.cancelDuring(apitest.PathRemoveDevice, 1)
	if exitCode := fixture.app.Run(ctx, []string{"fetch", "site.example"}); exitCode != 130 {
		test.Errorf("exit %d, stderr = %q", exitCode, fixture.stderr.String())
	}
	if made := len(fixture.server.Requests(apitest.PathCreateDevice)); made != 0 {
		test.Errorf("ur added %d devices after it was cancelled", made)
	}
}

func TestCancellingDoesNotHideADeviceThatIsLeft(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	ctx := fixture.cancelDuring(apitest.PathCreateDevice, 2) // the part for the place
	exitCode := fixture.app.Run(ctx, []string{"fetch", "site.example"})
	want := connectingBest + "Cancelled.\nCouldn't remove `ur fetch` from your devices, so the next `ur fetch` on this computer does that, " +
		"or URnetwork after about 30 days: Not today.\n"
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != want {
		test.Errorf("exit %d, stderr = %q, want %q", exitCode, stderr, want)
	}
	fixture.expectDevices("ur fetch")
}

// Another account would say that there is no such device, and ur would forget it.
func TestDevicesOfAnotherAccountStayInTheRecord(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	first := fixture.savedToken()
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	fixture.mustRun("fetch", "site.example")
	left := fixture.server.Devices()[0].ClientID

	fixture.saveToken(apitest.TokenFor("other-network", time.Now().Add(30*day)))
	fixture.mustRun("fetch", "site.example")
	fixture.app.EnvironmentToken = apitest.TokenFor("third-network", time.Now().Add(30*day))
	fixture.server.Accept(fixture.app.EnvironmentToken)
	fixture.mustRun("fetch", "site.example")
	fixture.app.EnvironmentToken = ""
	asked := 0
	for _, removal := range fixture.server.Requests(apitest.PathRemoveDevice) {
		if strings.Contains(removal.Body, left) {
			asked++
		}
	}
	if asked != 1 {
		test.Errorf("ur asked %d times to remove the first account's device, want only once", asked)
	}
	fixture.expectDevices("ur fetch")

	fixture.saveToken(first)
	fixture.mustRun("fetch", "site.example")
	fixture.expectDevices()
	if left, err := filepath.Glob(filepath.Join(fixture.settingsPath(), "*.device")); err != nil || len(left) != 0 {
		test.Errorf("ur left %q, %v", left, err)
	}
}

// An API key doesn't say whose it is.
func TestDevicesOfAnUnknownAccountAreRemoved(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.Accept("urn_key")
	refusal := apitest.Fault{Refusal: "Not today."}
	for _, tokens := range [][2]string{{"urn_key", ""}, {"", "urn_key"}} {
		fixture.server.Fail(apitest.PathRemoveDevice, refusal)
		fixture.app.EnvironmentToken = tokens[0]
		fixture.mustRun("fetch", "site.example")
		fixture.expectDevices("ur fetch")
		fixture.app.EnvironmentToken = tokens[1]
		fixture.mustRun("fetch", "site.example")
		fixture.expectDevices()
	}
}

func TestDeviceThatCannotBeRecorded(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	path := fixture.writeRecord("")
	if err := os.Remove(path); err != nil {
		test.Fatal(err)
	}
	// Nobody can read a link that leads to itself, but ur could replace it.
	if err := os.Symlink(path, path); err != nil {
		test.Fatal(err)
	}
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	want := fetchingBest + "Warning: couldn't remove `ur fetch` from your devices, so URnetwork does that after about 30 days: Not today.\n"
	if stdout, stderr := fixture.mustRun("fetch", "site.example"); stdout != "the page" || stderr != want {
		test.Errorf("stdout = %q, stderr = %q, want %q", stdout, stderr, want)
	}
	if target, err := os.Readlink(path); target != path {
		test.Errorf("Readlink = %q, %v, so ur replaced what it couldn't read", target, err)
	}
}

// A part of a session that connects again has a display, which a note would disturb.
func TestRemovalIsQuietUntilTheUserCancels(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.app.OpenNetwork = func(context.Context, string, string) (exit.Network, error) { return nil, os.ErrPermission }
	fixture.server.Before(apitest.PathRemoveDevice, func() { time.Sleep(1200 * time.Millisecond) })
	if _, stderr, _ := fixture.run("fetch", "site.example"); strings.Contains(stderr, "Removing") {
		test.Errorf("stderr = %q", stderr)
	}
	fixture.expectDevices()
}
