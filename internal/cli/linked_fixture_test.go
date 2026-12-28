package cli_test

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// linkedFixture is ur with a stand-in for the connection to URnetwork, for the
// commands that connect by themselves.
type linkedFixture struct {
	*fixture
	sites *websitetest.Network
	// isEmpty makes places have nobody at first, for the reason in trouble.
	isEmpty bool
	trouble error
	// pings says what becomes of pings. With pingTrouble, nothing opens for them.
	pings       exittest.Pings
	pingTrouble error

	mutex    sync.Mutex
	networks []*exittest.Network
}

func newLinkedFixture(test *testing.T) *linkedFixture {
	test.Helper()
	created := &linkedFixture{fixture: newSignedInFixture(test), sites: websitetest.New(test)}
	created.sites.AddSite("site.example", respond(http.StatusOK, "the page"))
	created.server.SetBalance("Pro", 0, 0, 0)
	created.app.PingPace = exittest.QuickPingPace
	created.app.OpenNetwork = func(context.Context, string, string) (exit.Network, error) {
		opened := exittest.New(created.sites)
		if created.isEmpty {
			opened.StartEmpty(created.trouble)
		}
		opened.SetPings(created.pings, created.pingTrouble)
		created.mutex.Lock()
		defer created.mutex.Unlock()
		created.networks = append(created.networks, opened)
		return opened, nil
	}
	return created
}

// network returns the latest connection to URnetwork, of how many there were.
func (fixture *linkedFixture) network(count int) *exittest.Network {
	fixture.test.Helper()
	fixture.mutex.Lock()
	defer fixture.mutex.Unlock()
	if len(fixture.networks) != count {
		fixture.test.Fatalf("ur connected %d times, want %d", len(fixture.networks), count)
	}
	return fixture.networks[count-1]
}

// deviceNames returns the sorted names of the devices that ur has on the account.
func (fixture *linkedFixture) deviceNames() []string {
	var names []string
	for _, device := range fixture.server.Devices() {
		if device.ParentID == "" {
			names = append(names, device.Name)
		}
	}
	slices.Sort(names)
	return names
}

func (fixture *linkedFixture) expectDevices(want ...string) {
	fixture.test.Helper()
	if names := fixture.deviceNames(); !slices.Equal(names, want) {
		fixture.test.Errorf("the account has the devices %q, want %q", names, want)
	}
}

// setClock gives ur a clock that is ahead by what the result holds.
func (fixture *linkedFixture) setClock() (elapsed *atomic.Int64) {
	elapsed = &atomic.Int64{}
	fixture.app.Now = func() time.Time { return time.Now().Add(time.Duration(elapsed.Load())) }
	return elapsed
}

func (fixture *linkedFixture) settingsPath() string {
	fixture.test.Helper()
	path, err := fixture.app.Settings.Path()
	if err != nil {
		fixture.test.Fatal(err)
	}
	return path
}
