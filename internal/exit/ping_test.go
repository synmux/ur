package exit_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

var (
	pinged     = netip.MustParseAddr("93.184.215.14")
	cloudflare = netip.MustParseAddr("1.1.1.1")
)

func TestPings(test *testing.T) {
	const delay = 245 * time.Millisecond // which it notices after 250
	for name, wanted := range map[string]struct {
		rules   exittest.Pings
		address netip.Addr
		times   []time.Duration
		problem error
		// took is how long all of it takes, with 2 seconds for each group of people.
		took time.Duration
		sent int
	}{
		"everybody answers": {exittest.Pings{}, pinged, []time.Duration{delay, delay, delay}, nil, 4250 * time.Millisecond, 9},
		"one is lost":       {exittest.Pings{Lost: []uint16{1}}, pinged, []time.Duration{delay, 0, delay}, nil, 7 * time.Second, 9},
		"to a reference":    {exittest.Pings{}, cloudflare, []time.Duration{delay, delay, delay}, nil, 4250 * time.Millisecond, 6},
		// The references answer, so it is the address that doesn't.
		"the address is silent": {exittest.Pings{Silent: []netip.Addr{pinged}}, pinged, []time.Duration{0, 0, 0}, nil, 7 * time.Second, 9},
		// The first group gets 2 seconds, and then 5 seconds for its answers.
		"others have to come": {exittest.Pings{PeopleWithout: 2}, pinged, []time.Duration{delay, delay, delay}, nil, 11250 * time.Millisecond, 18},
		// It has 40 seconds, and lets the group that is there finish.
		"nobody carries pings": {exittest.Pings{PeopleWithout: 1000}, pinged, nil, exit.ErrNoPings, 42 * time.Second, 54},
	} {
		synctest.Test(test, func(test *testing.T) {
			wanted.rules.Delay = delay
			device := exittest.NewPingDevice(wanted.rules)
			started := time.Now()
			times, err := exit.NewPinger(device, exit.UsualPingPace).Ping(test.Context(), wanted.address, 3)
			if !slices.Equal(times, wanted.times) || !errors.Is(err, wanted.problem) {
				test.Errorf("%s: the times are %v, %v, want %v, %v", name, times, err, wanted.times, wanted.problem)
			}
			if took, sent := time.Since(started), len(device.Sent()); took != wanted.took || sent != wanted.sent {
				test.Errorf("%s: it took %s and %d pings, want %s and %d", name, took, sent, wanted.took, wanted.sent)
			}
			synctest.Wait()
		})
	}
}

// TestPingsGiveUpEarly is about more pings than anybody has to wait for.
func TestPingsGiveUpEarly(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewPingDevice(exittest.Pings{PeopleWithout: 2, Delay: time.Millisecond})
		times, err := exit.NewPinger(device, exit.UsualPingPace).Ping(test.Context(), pinged, 10)
		// The first group gets the pings of three seconds, and the second one all of them.
		if sent := len(device.Sent()); err != nil || slices.Contains(times, 0) || sent != 3*3+10*3 {
			test.Errorf("%v, %v after %d pings", times, err, sent)
		}
	})
}

func TestPingsThatCannotBeSent(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		device := exittest.NewPingDevice(exittest.Pings{PeopleWithout: 1000})
		pinger := exit.NewPinger(device, exit.UsualPingPace)
		var local *websites.LocalHostError
		if _, err := pinger.Ping(test.Context(), netip.MustParseAddr("192.168.1.1"), 3); !errors.As(err, &local) || len(device.Sent()) != 0 {
			test.Errorf("a ping to a local network gave %v, after %d pings", err, len(device.Sent()))
		}
		for _, patience := range []time.Duration{time.Second, 3 * time.Second} { // before and after the first ping
			ctx, cancel := context.WithTimeout(test.Context(), patience)
			if _, err := pinger.Ping(ctx, pinged, 3); !errors.Is(err, context.DeadlineExceeded) {
				test.Errorf("a ping with %s of patience gave %v", patience, err)
			}
			cancel()
		}
	})
}

func TestLookup(test *testing.T) {
	network := websitetest.New(test)
	network.AddUDPServer("site.example:443", func(datagram []byte) []byte { return datagram })
	device := exittest.NewDevice(network, "Iceland")
	device.Join(1)
	current := exit.New(device, time.Now)
	for host, want := range map[string]string{"site.example": websitetest.NamedUDPServerIP, "93.184.215.14": "93.184.215.14", "::ffff:1.1.1.1": "1.1.1.1"} {
		if address, err := current.Lookup(test.Context(), host); err != nil || address.String() != want {
			test.Errorf("%s is at %s, %v, want %s", host, address, err, want)
		}
	}
	var missing *websites.Error
	if address, err := current.Lookup(test.Context(), "nobody.example"); !errors.As(err, &missing) {
		test.Errorf("nobody.example is at %s, %v", address, err)
	}
}
