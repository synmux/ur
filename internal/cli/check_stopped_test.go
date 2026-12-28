package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
)

// changedNetwork is a stand-in for the connection to URnetwork with other devices.
type changedNetwork struct {
	*exittest.Network
	change func(*exittest.Device) exit.Device
}

func (network *changedNetwork) Open(secret string, destination exit.Destination) (exit.Device, error) {
	opened, err := network.Network.Open(secret, destination)
	if err != nil {
		return nil, err
	}
	return network.change(opened.(*exittest.Device)), nil
}

// changeDevices puts a function between ur and every device that it opens.
func (fixture *linkedFixture) changeDevices(change func(*exittest.Device) exit.Device) {
	open := fixture.app.OpenNetwork
	fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
		opened, err := open(ctx, apiURL, version)
		if err != nil {
			return nil, err
		}
		return &changedNetwork{Network: opened.(*exittest.Network), change: change}, nil
	}
}

const wantStoppedTable = "LOCATION  CONNECT  ANSWER  RESULT\nGermany  N ms  N ms  200 OK\n"

// TestCheckKeepsWhatIsDone is about the Free plan, where one place comes after the other.
func TestCheckKeepsWhatIsDone(test *testing.T) {
	const notReached = "ur stopped before it got to this place"
	for name, testCase := range map[string]struct {
		isCancelled bool
		problem     string // of the second place
		stderr      string
		exitCode    int
	}{
		"after a failure": {false, "no more today", "o more today.\n", 1},
		"after Ctrl-C":    {true, "you cancelled", "Cancelled.\n", 130},
	} {
		test.Run(name, func(test *testing.T) {
			run := func(arguments ...string) (stdout, stderr string) {
				fixture, _ := newFetchFixture(test)
				fixture.server.SetBalance("Free", 0, 0, 0)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				open := fixture.app.OpenNetwork
				count := 0
				fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
					count++
					switch {
					case count == 2 && testCase.isCancelled:
						fixture.isEmpty = true
						cancel()
					case count == 2:
						return nil, errors.New("no more today")
					}
					return open(ctx, apiURL, version)
				}
				arguments = append([]string{"check", "site.example", "--locations", "germany,brazil,munich"}, arguments...)
				if exitCode := fixture.app.Run(ctx, arguments); exitCode != testCase.exitCode {
					test.Errorf("exit %d, want %d", exitCode, testCase.exitCode)
				}
				fixture.expectDevices()
				if count != 2 {
					test.Errorf("ur connected %d times, want it to stop at the second", count)
				}
				return fixture.stdout.String(), fixture.stderr.String()
			}

			stdout, stderr := run()
			want := wantStoppedTable + "Brazil  -  -  not checked: " + testCase.problem +
				"\nMunich, Bavaria, Germany  -  -  not checked: " + notReached + "\n"
			if withoutTimes(stdout) != want || !strings.HasSuffix(stderr, testCase.stderr) {
				test.Errorf("stdout = %q, stderr = %q, want %q and %q", stdout, stderr, want, testCase.stderr)
			}

			stdout, _ = run("--json")
			var decoded struct {
				Succeeded bool `json:"succeeded"`
				Locations []struct{ Location, Result, Problem string }
			}
			if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
				test.Fatalf("stdout = %q: %v", stdout, err)
			}
			var results []string
			for _, place := range decoded.Locations {
				results = append(results, place.Location+": "+place.Result+" "+place.Problem)
			}
			wantResults := "Germany: ok |Brazil: not_checked " + testCase.problem + "|Munich, Bavaria, Germany: not_checked " + notReached
			if got := strings.Join(results, "|"); got != wantResults || decoded.Succeeded {
				test.Errorf("succeeded = %v, results = %q, want %q", decoded.Succeeded, got, wantResults)
			}
		})
	}
}

func TestCheckThatStopsAtTheFirstPlaceShowsNothing(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.SetBalance("Free", 0, 0, 0)
	fixture.app.OpenNetwork = func(context.Context, string, string) (exit.Network, error) { return nil, errors.New("not today") }
	fixture.mustFail("ot today.", "check", "site.example", "--locations", "germany,brazil")
	fixture.mustFail("ot today.", "check", "site.example", "--locations", "germany,brazil", "--json")
}

// TestCancelledCheckOfSeveralPlacesAtOnce is about Ctrl-C while ur waits for the last one.
func TestCancelledCheckOfSeveralPlacesAtOnce(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.changeDevices(func(device *exittest.Device) exit.Device {
		if device.Name == "Brazil" {
			device.Leave(nil)
		}
		return device
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int32
	network.AddSite("counted.example", func(http.ResponseWriter, *http.Request) {
		if requests.Add(1) == 4 { // the last one, so all that is left is to read this answer
			time.AfterFunc(500*time.Millisecond, cancel)
		}
	})
	exitCode := fixture.app.Run(ctx, []string{"check", "counted.example", "--locations", "germany,brazil"})
	stdout, stderr := withoutTimes(fixture.stdout.String()), fixture.stderr.String()
	if exitCode != 130 || stdout != wantStoppedTable+"Brazil  -  -  not checked: you cancelled\n" || !strings.HasSuffix(stderr, "\nCancelled.\n") {
		test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout, stderr)
	}
	fixture.expectDevices()
}

// leavingDevice is a place where everybody goes after the first connection.
type leavingDevice struct {
	*exittest.Device
	dials atomic.Int32
}

func (device *leavingDevice) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if device.dials.Add(1) == 1 {
		return device.Device.DialContext(ctx, network, address)
	}
	device.Leave(nil)
	return nil, errors.New("the connection broke")
}

func TestCheckBlamesThePlaceThatPeopleLeft(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.changeDevices(func(device *exittest.Device) exit.Device { return &leavingDevice{Device: device} })
	stdout, stderr, exitCode := fixture.run("check", "site.example", "--locations", "germany")
	want := "LOCATION  CONNECT  ANSWER  RESULT\nGermany  N ms  N ms  not checked to the end: " + exit.ErrNobody.Error() + "\n"
	if exitCode != 1 || withoutTimes(stdout) != want || !strings.HasSuffix(stderr, "couldn't check https://site.example.\n") {
		test.Errorf("exit %d, stdout = %q, stderr = %q, want %q", exitCode, stdout, stderr, want)
	}
	if stdout, _, _ = fixture.run("check", "site.example", "--locations", "germany", "--json"); !strings.Contains(stdout, `"result": "not_checked"`) {
		test.Errorf("stdout = %q", stdout)
	}
}
