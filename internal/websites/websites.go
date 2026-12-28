// Package websites says which websites ur may connect to, and why a connection to
// one failed.
package websites

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
)

// Dialer opens connections to websites, given as a host and port.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Failure is a kind of Error.
type Failure int

// The failures that a caller can do something about.
const (
	// OtherFailure is anything else.
	OtherFailure Failure = iota
	// Unreachable means that the website doesn't exist or didn't answer.
	Unreachable
	// Refused means that there is nothing at that port of the website.
	Refused
)

// Error is a connection that URnetwork didn't make. Its text is written for
// people.
type Error struct {
	Failure Failure
	message string
	cause   error
}

func (failed *Error) Error() string { return failed.message }

func (failed *Error) Unwrap() error { return failed.cause }

// CheckAddress returns the host and port of a website's address, or what would
// stop a connection to it.
func CheckAddress(address string) (host string, port uint16, err error) {
	host, typedPort, err := net.SplitHostPort(address)
	if err != nil {
		reason := err
		var unread *net.AddrError
		if errors.As(err, &unread) {
			reason = errors.New(unread.Err) // the rest repeats the address, however long it is
		}
		return "", 0, fmt.Errorf("couldn't read the website's address %q: %w", ShortHost(address), reason)
	}
	// net/http can turn an unusual way to write an address into an ordinary one.
	if err := CheckHost(host); err != nil {
		return "", 0, err
	}
	port, err = CheckPort(typedPort)
	return host, port, err
}

func joinAddress(host string, port uint16) string {
	return net.JoinHostPort(ShortHost(host), strconv.Itoa(int(port)))
}

// NewError returns an Error for a reason that this package has no text for.
func NewError(failure Failure, message string, cause error) *Error {
	return &Error{Failure: failure, message: message, cause: cause}
}

// NoWebsite is the failure of a name that nobody has.
func NoWebsite(host string, cause error) *Error {
	return NewError(Unreachable, fmt.Sprintf("there's nothing called %q on the Internet. Check the address", ShortHost(host)), cause)
}

// RefusedBy is the failure of a website that has nothing at a port.
func RefusedBy(host string, port uint16, cause error) *Error {
	return NewError(Refused, joinAddress(host, port)+" refused the connection", cause)
}

// OutOfTime is the failure of a website that didn't answer. It can be down, or the
// person whose connection ur used is, or that connection blocks the port.
func OutOfTime(host string, port uint16, cause error) *Error {
	message := fmt.Sprintf("URnetwork couldn't reach %s in time. Try again in a minute, or choose another place", ShortHost(host))
	if IsOftenBlocked(port) {
		message = fmt.Sprintf(
			"URnetwork couldn't reach %s in time. It blocks most ports below %d, so port %d may never work",
			joinAddress(host, port), firstOpenPort, port,
		)
	}
	return NewError(Unreachable, message, cause)
}
