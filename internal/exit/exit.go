// Package exit connects this computer to URnetwork itself, as URnetwork's own apps
// do. Each Exit opens connections that come out in one place, through people who
// share their connection there.
package exit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/text"
	"github.com/synmux/ur/internal/websites"
)

const (
	// dialTimeout is how long a website gets to answer.
	dialTimeout = 30 * time.Second
	// longestWait is how long nobody can be there before that is a problem. The
	// first people usually come within 10 seconds.
	longestWait = 30 * time.Second
	// longestWaitForHomes is the same when URnetwork says that nobody shares a home
	// connection. It also says so while ur still tries everybody whom it knows.
	longestWaitForHomes = 10 * time.Second
	// longestSearch is how long to look for other people before the same ones will
	// do.
	longestSearch = 25 * time.Second
	checkInterval = 100 * time.Millisecond

	maximumReasonLength = 200
	saysRefused         = "connection was refused"
)

// What can be in the way of a place. URnetwork keeps trying, so all of them can go
// away by themselves.
var (
	ErrNobody     = errors.New("nobody shares a connection there at the moment")
	ErrNoHomes    = errors.New("nobody shares a home or mobile connection there at the moment")
	ErrNoAnswer   = errors.New("the people who share a connection there don't answer")
	ErrCutOff     = errors.New("there is no way to URnetwork at the moment. Check your Internet connection")
	ErrTooOften   = errors.New("URnetwork limits how often this computer can connect")
	ErrNotAllowed = errors.New("URnetwork doesn't let this computer connect")
	ErrWrongClock = errors.New("the clock of this computer is wrong, and URnetwork needs the right time")
	ErrNoData     = errors.New("your account has no data left. Run `ur account` to see how much it has")
	ErrNeedsPro   = errors.New("using only home and mobile connections needs URnetwork's Pro plan")
)

// Destination is where connections come out.
type Destination struct {
	// Place is nil for the best available.
	Place *api.Location
	// ResidentialOnly leaves out everybody who doesn't share a home or mobile
	// connection. It needs URnetwork's Pro plan.
	ResidentialOnly bool
}

// Person is somebody who shares their connection at a place.
type Person struct {
	ID string
	// Country can be empty.
	Country string
}

// Network makes connections to URnetwork.
type Network interface {
	// Open starts to connect. The secret is that of a device on the account, which
	// only this connection uses.
	Open(secret string, destination Destination) (Device, error)
	// OpenPings starts to connect for pings only. A nil place is the best available.
	// Only this connection uses the access.
	OpenPings(access api.DeviceAccess, place *api.Location) (PingDevice, error)
	// Close ends everything that the network opened.
	Close()
}

// Device is a connection to URnetwork that comes out in one place.
type Device interface {
	// DialContext opens a TCP or UDP connection. It never uses this computer's own
	// way to the Internet.
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	// People returns those who can carry connections now.
	People() []Person
	// Trouble says what is in the way, as one of this package's errors.
	Trouble() error
	// Avoid stops using some people, who don't have to be there, and never uses them
	// again until Reconnect.
	Avoid(people []Person)
	// Reconnect starts over with anybody.
	Reconnect()
}

// Status describes an Exit at one moment.
type Status struct {
	// IsReady says that somebody can carry connections.
	IsReady bool
	// Countries are where those people are, sorted and as far as it is known.
	Countries []string
	// Problem says why nobody can. Without one, somebody probably can soon. An Exit
	// that is ready has a problem only when connections don't work anyway.
	Problem error
}

// Exit opens connections that come out in one place. Its zero value is not usable;
// call New.
type Exit struct {
	device Device
	now    func() time.Time

	mutex sync.Mutex
	// aloneSince is when nobody was there any more, or when Renew last began or ended.
	// Status sets it to zero while somebody is there.
	aloneSince time.Time
	// seen are the people who were there since the latest renewal, by their IDs.
	// Websites can know the addresses of those who have left too, and they can come
	// back.
	seen map[string]Person
}

// New returns an Exit for a device that has just started to connect.
func New(device Device, now func() time.Time) *Exit {
	return &Exit{device: device, now: now, aloneSince: now(), seen: map[string]Person{}}
}

// Status looks at who is there. Call it often, because Renew avoids only the people
// that somebody has noticed.
func (exit *Exit) Status() Status {
	people, trouble := exit.device.People(), exit.device.Trouble()
	exit.mutex.Lock()
	defer exit.mutex.Unlock()
	exit.noticeLocked(people)
	if len(people) > 0 {
		exit.aloneSince = time.Time{}
		status := Status{IsReady: true, Countries: countriesOf(people)}
		if errors.Is(trouble, ErrNoData) { // the others are about finding people
			status.Problem = trouble
		}
		return status
	}
	now := exit.now()
	if exit.aloneSince.IsZero() {
		exit.aloneSince = now
	}
	switch {
	case now.Sub(exit.aloneSince) < patienceWith(trouble):
		return Status{}
	case trouble != nil:
		return Status{Problem: trouble}
	}
	return Status{Problem: ErrNobody}
}

// patienceWith returns how long to wait for people in spite of some trouble.
func patienceWith(trouble error) time.Duration {
	switch {
	case errors.Is(trouble, ErrNoData), errors.Is(trouble, ErrNeedsPro):
		return 0 // nobody will come
	case errors.Is(trouble, ErrNoHomes):
		return longestWaitForHomes
	}
	return longestWait
}

// Wait returns the status when somebody can carry connections. It gives up when
// there is a problem, which is the error then.
func (exit *Exit) Wait(ctx context.Context) (Status, error) {
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		status := exit.Status()
		if status.IsReady || status.Problem != nil {
			return status, status.Problem
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return status, ctx.Err()
		}
	}
}

func (exit *Exit) noticeLocked(people []Person) {
	for _, person := range people {
		exit.seen[person.ID] = person
	}
}

func countriesOf(people []Person) []string {
	var countries []string
	for _, person := range people {
		if country := text.Printable(person.Country); country != "" {
			countries = append(countries, country)
		}
	}
	slices.Sort(countries)
	return slices.Compact(countries)
}

// Renew replaces everybody who carried connections since the last time, so that
// websites see other addresses. It returns when others are there. If there are none,
// anybody will do, and it returns false.
func (exit *Exit) Renew(ctx context.Context) bool {
	exit.mutex.Lock()
	exit.noticeLocked(exit.device.People())
	known := slices.Collect(maps.Values(exit.seen))
	clear(exit.seen)
	exit.aloneSince = exit.now()
	exit.mutex.Unlock()
	exit.device.Avoid(known)
	defer exit.waitAnew() // because those who come next have only just begun

	searching, cancel := context.WithTimeout(ctx, longestSearch)
	defer cancel()
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for len(exit.device.People()) == 0 {
		select {
		case <-ticker.C:
		case <-searching.Done():
			exit.device.Reconnect()
			return false
		}
	}
	return true
}

// waitAnew gives people all the time again before Status calls their absence a problem.
func (exit *Exit) waitAnew() {
	exit.mutex.Lock()
	defer exit.mutex.Unlock()
	exit.aloneSince = exit.now()
}

// DialContext opens a connection to a website, given as a host and port. It refuses
// addresses that would get the account into trouble.
func (exit *Exit) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := websites.CheckAddress(address)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	connection, err := exit.device.DialContext(limited, network, net.JoinHostPort(host, strconv.Itoa(int(port))))
	switch {
	case err == nil:
		return connection, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return nil, explain(host, port, err)
}

// isMissing reports whether a name has no address.
func isMissing(err error) bool {
	var lookup *net.DNSError
	return errors.As(err, &lookup) && lookup.IsNotFound
}

// explain says why there is no connection to a website.
func explain(host string, port uint16, err error) error {
	var waiting net.Error
	switch {
	case isMissing(err):
		return websites.NoWebsite(host, err)
	case errors.As(err, &waiting) && waiting.Timeout():
		return websites.OutOfTime(host, port, err)
	case strings.Contains(err.Error(), saysRefused):
		return websites.RefusedBy(host, port, err)
	}
	reason := text.Truncate(strings.Join(strings.Fields(text.Printable(err.Error())), " "), maximumReasonLength)
	return websites.NewError(
		websites.OtherFailure, fmt.Sprintf("URnetwork couldn't connect to %s: %s", websites.ShortHost(host), strings.TrimRight(reason, ".")), err,
	)
}
