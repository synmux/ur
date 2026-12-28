package exit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/synmux/ur/internal/websites"
)

const (
	// firstFlow is the first number for a series of pings. URnetwork handles these
	// numbers like ports, and is strict about low ones.
	firstFlow = 1024
	// answerCheckInterval is how often to look whether the last answers are there. They
	// have their own times, so it only decides how soon a series ends.
	answerCheckInterval = 10 * time.Millisecond
	// lookupPort is only there because a connection needs one.
	lookupPort = "443"
)

// PingPace is how patient a Pinger is.
type PingPace struct {
	// Interval is the time between two pings to one address.
	Interval time.Duration
	// LongestAnswer is how long an answer can take.
	LongestAnswer time.Duration
	// Company is how long to wait for more people after the first one. Everybody who is
	// there gets the first ping, so an answer is more likely with more of them.
	Company time.Duration
	// Search is how long to look for somebody whose connection carries pings.
	Search time.Duration
}

// UsualPingPace suits URnetwork. The slowest answer in a test from eight countries took 2
// seconds.
var UsualPingPace = PingPace{Interval: time.Second, LongestAnswer: 3 * time.Second, Company: 2 * time.Second, Search: 40 * time.Second}

// ErrNoPings means that nobody passes pings on, which says nothing about the address.
// Many people share their connection from a system or with a version that can't.
var ErrNoPings = errors.New("nobody there carries pings at the moment")

// pingReferences are servers that always answer pings. When they do and another one
// doesn't, that isn't the fault of the way there.
var pingReferences = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("8.8.8.8")}

// Ping is an ICMP echo request, or the answer to one, which has the same numbers.
type Ping struct {
	Address netip.Addr
	// Flow is the same for a series of pings.
	Flow     uint16
	Sequence uint16
}

// PingDevice is a connection to URnetwork that comes out in one place and only carries
// pings.
type PingDevice interface {
	// Listen sets what to call with every answer. It comes before the first Send.
	Listen(answered func(Ping))
	// Send sends a ping. One that can't leave is lost, as in any network.
	Send(ping Ping)
	// People returns those who can be asked to pass on pings now.
	People() []Person
	// Avoid stops using some people, and looks for others.
	Avoid(people []Person)
}

// Pinger sends pings that come out in one place. Its zero value is not usable; call
// NewPinger.
type Pinger struct {
	device PingDevice
	pace   PingPace

	mutex sync.Mutex
	// flow is the number of the latest series, and answers has when its answers came.
	flow    uint16
	answers map[Ping]time.Time
}

// NewPinger returns a Pinger for a device that has just started to connect.
func NewPinger(device PingDevice, pace PingPace) *Pinger {
	pinger := &Pinger{device: device, pace: pace, flow: firstFlow, answers: map[Ping]time.Time{}}
	device.Listen(pinger.hear)
	return pinger
}

// hear notes an answer, unless it is an old one or a second one.
func (pinger *Pinger) hear(ping Ping) {
	pinger.mutex.Lock()
	defer pinger.mutex.Unlock()
	if _, isKnown := pinger.answers[ping]; ping.Flow == pinger.flow && !isKnown {
		pinger.answers[ping] = time.Now()
	}
}

// Ping sends some pings to an IPv4 address, at a steady pace. It returns how long each
// answer took, or zero for one that didn't come. If nobody at the place carries pings,
// it looks for others, and gives up with ErrNoPings after a while.
func (pinger *Pinger) Ping(ctx context.Context, address netip.Addr, count int) ([]time.Duration, error) {
	// URnetwork takes a ping to a local address for an attack, as any other connection.
	if err := websites.CheckHost(address.String()); err != nil {
		return nil, err
	}
	searching, cancel := context.WithTimeout(ctx, pinger.pace.Search)
	defer cancel()
	for {
		people, err := pinger.waitForPeople(searching)
		if err == nil {
			var times []time.Duration
			var isCarried bool
			// A series that has begun may take as long as it needs.
			if times, isCarried, err = pinger.series(ctx, address, count); isCarried {
				return times, nil
			}
		}
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case searching.Err() != nil:
			return nil, ErrNoPings
		case err != nil:
			return nil, err
		}
		pinger.device.Avoid(people)
	}
}

// waitForPeople returns those who are there, a moment after the first one came.
func (pinger *Pinger) waitForPeople(ctx context.Context) ([]Person, error) {
	for len(pinger.device.People()) == 0 {
		if err := pause(ctx, checkInterval); err != nil {
			return nil, err
		}
	}
	if err := pause(ctx, pinger.pace.Company); err != nil {
		return nil, err
	}
	return pinger.device.People(), nil
}

// series sends pings to an address, and as many to the references. If nobody answered
// any of them, they weren't carried.
func (pinger *Pinger) series(ctx context.Context, address netip.Addr, count int) (times []time.Duration, isCarried bool, err error) {
	pinger.mutex.Lock()
	pinger.flow++
	flow := pinger.flow
	clear(pinger.answers)
	pinger.mutex.Unlock()

	targets := append([]netip.Addr{address}, slices.DeleteFunc(slices.Clone(pingReferences), func(reference netip.Addr) bool {
		return reference == address
	})...)
	sent := make([]time.Time, count)
	for index := range sent {
		if index > 0 {
			if err := pause(ctx, time.Until(sent[index-1].Add(pinger.pace.Interval))); err != nil {
				return nil, false, err
			}
		}
		sent[index] = time.Now()
		for _, target := range targets {
			pinger.device.Send(Ping{Address: target, Flow: flow, Sequence: uint16(index)})
		}
	}
	for pinger.countAnswers(address) < count && time.Since(sent[count-1]) < pinger.pace.LongestAnswer {
		if err := pause(ctx, answerCheckInterval); err != nil {
			return nil, false, err
		}
	}
	// One that comes too late counts here, because somebody did carry it.
	isCarried = pinger.countAnswers(targets...) > 0

	pinger.mutex.Lock()
	defer pinger.mutex.Unlock()
	times = make([]time.Duration, count)
	for index := range times {
		came, hasCome := pinger.answers[Ping{Address: address, Flow: flow, Sequence: uint16(index)}]
		if took := came.Sub(sent[index]); hasCome && took <= pinger.pace.LongestAnswer {
			// The clock of Windows can stand still for a moment, and zero means that nothing came.
			times[index] = max(took, 1)
		}
	}
	return times, isCarried, nil
}

// countAnswers returns how many answers of the latest series came from some addresses.
func (pinger *Pinger) countAnswers(from ...netip.Addr) int {
	pinger.mutex.Lock()
	defer pinger.mutex.Unlock()
	count := 0
	for answer := range pinger.answers {
		if slices.Contains(from, answer.Address) {
			count++
		}
	}
	return count
}

// pause waits, unless the context ends before.
func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Lookup returns the IPv4 address of a website, as somebody at this place finds it. The
// website gets nothing from that.
func (exit *Exit) Lookup(ctx context.Context, host string) (netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.Unmap(), nil
	}
	// A connection for UDP begins with a lookup, and nothing else until there is
	// something to send.
	connection, err := exit.DialContext(ctx, "udp4", net.JoinHostPort(host, lookupPort))
	switch {
	case isMissing(err): // URnetwork says the same about a website that is only on IPv6
		return netip.Addr{}, websites.NewError(websites.Unreachable, fmt.Sprintf(
			"there's nothing called %q on the Internet, or it has no IPv4 address, which pings need. Check the address", websites.ShortHost(host),
		), err)
	case err != nil:
		return netip.Addr{}, err
	}
	defer func() { _ = connection.Close() }()
	found, isUDP := connection.RemoteAddr().(*net.UDPAddr)
	if !isUDP {
		return netip.Addr{}, fmt.Errorf("URnetwork didn't say which address %s has", websites.ShortHost(host))
	}
	return found.AddrPort().Addr().Unmap(), nil
}
