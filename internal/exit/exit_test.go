package exit_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// dialDevice is a device with somebody on it, whose connections come from a
// function.
type dialDevice struct {
	exittest.Device
	dial func(ctx context.Context, network, address string) (net.Conn, error)
}

func (device *dialDevice) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return device.dial(ctx, network, address)
}

// crowd is a device with some people on it.
type crowd struct {
	exittest.Device
	people []exit.Person
}

func (device *crowd) People() []exit.Person { return device.people }

func expectStatus(test *testing.T, current *exit.Exit, want exit.Status) {
	test.Helper()
	got := current.Status()
	if got.IsReady != want.IsReady || !errors.Is(got.Problem, want.Problem) || !slices.Equal(got.Countries, want.Countries) {
		test.Errorf("status = %+v, want %+v", got, want)
	}
}

func TestAPlaceGetsSomeTimeBeforeItIsAProblem(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		current := exit.New(device, time.Now)
		time.Sleep(29 * time.Second)
		expectStatus(test, current, exit.Status{})
		device.SetTrouble(exit.ErrNoAnswer)
		expectStatus(test, current, exit.Status{})
		time.Sleep(time.Second)
		expectStatus(test, current, exit.Status{Problem: exit.ErrNoAnswer})
		device.SetTrouble(nil)
		expectStatus(test, current, exit.Status{Problem: exit.ErrNobody})

		device.Join(1)
		expectStatus(test, current, exit.Status{IsReady: true})
		time.Sleep(time.Hour)
		device.Leave(exit.ErrCutOff)
		expectStatus(test, current, exit.Status{})
		time.Sleep(30 * time.Second)
		expectStatus(test, current, exit.Status{Problem: exit.ErrCutOff})
	})
}

func TestAnAccountWithoutData(test *testing.T) {
	device := exittest.NewDevice(nil, "Iceland")
	current := exit.New(device, time.Now)
	device.SetTrouble(exit.ErrNoData)
	expectStatus(test, current, exit.Status{Problem: exit.ErrNoData})
	device.Join(1)
	expectStatus(test, current, exit.Status{IsReady: true, Problem: exit.ErrNoData})
	// The others say why it was hard to find the people who are there now.
	device.SetTrouble(exit.ErrNoAnswer)
	expectStatus(test, current, exit.Status{IsReady: true})
}

func TestHomeConnectionsOnly(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		current := exit.New(device, time.Now)
		device.SetTrouble(exit.ErrNoHomes)
		time.Sleep(9 * time.Second)
		expectStatus(test, current, exit.Status{}) // ur can still be trying people
		time.Sleep(time.Second)
		expectStatus(test, current, exit.Status{Problem: exit.ErrNoHomes})
		device.Join(1)
		expectStatus(test, current, exit.Status{IsReady: true})

		device = exittest.NewDevice(nil, "Iceland")
		device.SetTrouble(exit.ErrNeedsPro)
		expectStatus(test, exit.New(device, time.Now), exit.Status{Problem: exit.ErrNeedsPro})
	})
}

func TestWait(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		current := exit.New(device, time.Now)
		started := time.Now()
		time.AfterFunc(6*time.Second, func() { device.Join(1) })
		if status, err := current.Wait(test.Context()); err != nil || !status.IsReady || time.Since(started) > 7*time.Second {
			test.Errorf("Wait = %+v, %v after %s", status, err, time.Since(started))
		}

		device.Leave(exit.ErrNoAnswer)
		started = time.Now()
		if status, err := current.Wait(test.Context()); !errors.Is(err, exit.ErrNoAnswer) || status.IsReady || time.Since(started) < 30*time.Second {
			test.Errorf("Wait = %+v, %v after %s", status, err, time.Since(started))
		}

		// With somebody there, but no data, connections fail.
		device.SetTrouble(exit.ErrNoData)
		device.Join(1)
		if _, err := current.Wait(test.Context()); !errors.Is(err, exit.ErrNoData) {
			test.Errorf("Wait = %v", err)
		}

		device.Leave(nil)
		ctx, cancel := context.WithTimeout(test.Context(), time.Second)
		defer cancel()
		if _, err := current.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
			test.Errorf("Wait = %v", err)
		}
	})
}

func TestCountriesAreForPeople(test *testing.T) {
	device := &crowd{people: []exit.Person{
		{ID: "one", Country: "Norway"}, {ID: "two"}, {ID: "three", Country: "Ice\x1b[2Jland"}, {ID: "four", Country: "Norway"},
	}}
	expectStatus(test, exit.New(device, time.Now), exit.Status{IsReady: true, Countries: []string{"Ice[2Jland", "Norway"}})
}

func TestRenewWaitsForOtherPeople(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		device.Join(2)
		current := exit.New(device, time.Now)
		before := device.People()
		if !current.Renew(test.Context()) || slices.ContainsFunc(device.People(), func(person exit.Person) bool { return slices.Contains(before, person) }) {
			test.Errorf("%+v are still there of %+v", device.People(), before)
		}

		device.RunOut()
		started := time.Now()
		time.AfterFunc(20*time.Second, func() { device.Join(1) })
		if !current.Renew(test.Context()) || device.Reconnects() != 0 {
			test.Error("Renew didn't wait for somebody new")
		}
		if waited := time.Since(started); waited < 20*time.Second || waited > 21*time.Second {
			test.Errorf("Renew took %s, want 20 s", waited)
		}

		// The old people are better than none.
		time.Sleep(time.Hour)
		started = time.Now()
		if current.Renew(test.Context()) || device.Reconnects() != 1 || time.Since(started) != 25*time.Second {
			test.Errorf("Renew found somebody new after %s, with %d reconnects", time.Since(started), device.Reconnects())
		}

		device.Leave(nil)
		ctx, cancel := context.WithCancel(test.Context())
		time.AfterFunc(time.Second, cancel)
		started = time.Now()
		if current.Renew(ctx) || time.Since(started) != time.Second {
			test.Errorf("Renew went on for %s after nobody wanted it any more", time.Since(started))
		}
	})
}

// Somebody can leave for a moment, such as when their connection is slow.
func TestRenewAvoidsPeopleWhoLeftBefore(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		device.Join(1)
		current := exit.New(device, time.Now)
		current.Status()
		left := device.People()[0]
		device.Leave(nil)
		device.Join(1)
		if !current.Renew(test.Context()) {
			test.Error("Renew found nobody else")
		}
		device.Return(left)
		if slices.Contains(device.People(), left) {
			test.Errorf("%+v came back", left)
		}

		// When nobody else is left, everybody can.
		device.RunOut()
		if current.Renew(test.Context()) {
			test.Error("Renew found somebody new")
		}
		if device.Return(left); !slices.Contains(device.People(), left) {
			test.Errorf("%+v can't come back", left)
		}
	})
}

func TestRenewingIsNoProblemByItself(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		current := exit.New(device, time.Now)
		time.Sleep(time.Minute)
		expectStatus(test, current, exit.Status{Problem: exit.ErrNobody})
		go current.Renew(test.Context())
		synctest.Wait()
		expectStatus(test, current, exit.Status{})
	})
}

// The people who are asked again after a search for nothing need some seconds.
func TestSearchForNothingLeavesTimeToReconnect(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewDevice(nil, "Iceland")
		device.Join(1)
		current := exit.New(device, time.Now)
		device.RunOut()
		if current.Renew(test.Context()) {
			test.Fatal("Renew found somebody new")
		}
		device.Leave(nil)
		time.Sleep(10 * time.Second)
		expectStatus(test, current, exit.Status{})
		time.Sleep(20 * time.Second)
		expectStatus(test, current, exit.Status{Problem: exit.ErrNobody})
	})
}

func newExit(test *testing.T) (*exit.Exit, *websitetest.Network) {
	test.Helper()
	sites := websitetest.New(test)
	device := exittest.NewDevice(sites, "Iceland")
	device.Join(1)
	return exit.New(device, time.Now), sites
}

func TestDialExplainsFailures(test *testing.T) {
	current, sites := newExit(test)
	sites.Refuse("refused.example:443")
	sites.Ignore("silent.example:443")
	for address, want := range map[string]struct {
		failure websites.Failure
		message string
	}{
		"missing.example:443": {websites.Unreachable, `there's nothing called "missing.example" on the Internet`},
		"refused.example:443": {websites.Refused, "refused.example:443 refused the connection"},
		"silent.example:443":  {websites.Unreachable, "URnetwork couldn't reach silent.example in time."},
	} {
		synctest.Test(test, func(test *testing.T) {
			started := time.Now()
			_, err := current.DialContext(test.Context(), "tcp", address)
			var failed *websites.Error
			if !errors.As(err, &failed) || failed.Failure != want.failure || !strings.Contains(err.Error(), want.message) {
				test.Errorf("%s = %v, want %q", address, err, want.message)
			}
			if waited := time.Since(started); waited > 30*time.Second {
				test.Errorf("%s took %s", address, waited)
			}
		})
	}
	synctest.Test(test, func(test *testing.T) {
		ctx, cancel := context.WithCancel(test.Context())
		time.AfterFunc(time.Second, cancel)
		if _, err := current.DialContext(ctx, "tcp", "silent.example:443"); err != context.Canceled { //nolint:errorlint // nothing around it
			test.Errorf("a cancelled connection = %v", err)
		}
	})
}

func TestDialDoesNotTakeANameForAReason(test *testing.T) {
	device := &dialDevice{dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{Err: "server misbehaving", Name: "refused.example"}
	}}
	_, err := exit.New(device, time.Now).DialContext(test.Context(), "tcp", "refused.example:443")
	if want := "URnetwork couldn't connect to refused.example: lookup refused.example: server misbehaving"; err == nil || err.Error() != want {
		test.Errorf("error = %v, want %q", err, want)
	}
}

func TestDialShowsStrangeErrorsInOneShortLine(test *testing.T) {
	device := &dialDevice{dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("evil\x1b[2J\nerror. " + strings.Repeat("x", 1000))
	}}
	_, err := exit.New(device, time.Now).DialContext(test.Context(), "tcp", "site.example:443")
	var failed *websites.Error
	if !errors.As(err, &failed) || failed.Failure != websites.OtherFailure {
		test.Fatalf("error = %v", err)
	}
	if message := err.Error(); !strings.HasPrefix(message, "URnetwork couldn't connect to site.example: evil[2J error. xxx") || len(message) > 300 {
		test.Errorf("error = %q", message)
	}
	_, err = exit.New(device, time.Now).DialContext(test.Context(), "tcp", strings.Repeat("abcdefg.", 31)+"example:443")
	if message := err.Error(); len(message) > 350 {
		test.Errorf("the error for a long name = %q", message)
	}
}

func TestDialRefusesWhatGetsAnAccountIntoTrouble(test *testing.T) {
	current, sites := newExit(test)
	for _, address := range []string{
		"127.0.0.1:80", "192.168.1.1:80", "[::1]:80", "localhost:80", "printer.local:631", "printer。local:631", "mail.example:25", "nonsense",
	} {
		if connection, err := current.DialContext(test.Context(), "tcp", address); err == nil {
			_ = connection.Close()
			test.Errorf("ur connected to %s", address)
		}
	}
	if reached := sites.Connections(); len(reached) != 0 {
		test.Errorf("%+v reached URnetwork", reached)
	}
}
