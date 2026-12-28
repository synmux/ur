// Package tunnel opens connections to websites through a hosted proxy, and
// refuses the ones that could get the account into trouble.
package tunnel

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"
)

const (
	// The proxy gives up on a website after 30 seconds and says so. This leaves
	// time for that answer to arrive.
	defaultTimeout       = 45 * time.Second
	maximumMessageLength = 200
	hiddenProxy          = "the proxy"
)

var errUnreadableProxy = errors.New("URnetwork sent a proxy address that ur can't read")

// DialFunction opens a connection, like net.Dialer.DialContext.
type DialFunction func(ctx context.Context, network, address string) (net.Conn, error)

// Dialer opens connections to websites, given as a host and port. HTTPS is one
// that goes through a hosted proxy.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Option changes how NewHTTPS builds a Dialer.
type Option func(*settings)

type settings struct {
	rootCAs *x509.CertPool
	dial    DialFunction
	timeout time.Duration
}

// WithRootCAs sets which certificates to trust for the proxy, instead of the
// system's.
func WithRootCAs(rootCAs *x509.CertPool) Option {
	return func(configured *settings) { configured.rootCAs = rootCAs }
}

// WithDialContext sets how to open a connection to the proxy.
func WithDialContext(dial DialFunction) Option {
	return func(configured *settings) { configured.dial = dial }
}

// WithTimeout sets how long the proxy gets to connect to a website.
func WithTimeout(timeout time.Duration) Option {
	return func(configured *settings) { configured.timeout = timeout }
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
	// NoExit means that nobody shares a connection at the proxy's place now.
	NoExit
	// ProxyGone means that the proxy was removed, so it never works again.
	ProxyGone
	// NeedsPro means that the account's plan has no hosted proxies. The proxy
	// works again when it does.
	NeedsPro
)

// Error is a connection that URnetwork didn't make. Its text is written for
// people and has no secrets in it.
type Error struct {
	Failure Failure
	message string
	cause   error
}

func (failed *Error) Error() string { return failed.message }

// Unwrap returns the cause for comparing. Its text can hold the proxy's token.
func (failed *Error) Unwrap() error { return failed.cause }

// CheckAddress returns the host and port of a website's address, or what would
// stop a connection to it.
func CheckAddress(address string) (host string, port uint16, err error) {
	host, typedPort, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, fmt.Errorf("couldn't read the website's address: %w", err)
	}
	// net/http can turn an unusual way to write an address into an ordinary one.
	if err := CheckHost(host); err != nil {
		return "", 0, err
	}
	port, err = CheckPort(typedPort)
	return host, port, err
}

func joinAddress(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

// NewError returns an Error for a reason that this package has no text for.
func NewError(failure Failure, message string, cause error) *Error {
	return &Error{Failure: failure, message: message, cause: cause}
}

// NoWebsite is the failure of a name that nobody has.
func NoWebsite(host string, cause error) *Error {
	return NewError(Unreachable, fmt.Sprintf("there's no website at %q. Check the address", host), cause)
}

// RefusedBy is the failure of a website that has nothing at a port.
func RefusedBy(host string, port uint16, cause error) *Error {
	return NewError(Refused, joinAddress(host, port)+" refused the connection", cause)
}

// OutOfTime is the failure of a website that didn't answer. It can be down, or the
// connection that the proxy came out of, or that connection blocks the port.
func OutOfTime(host string, port uint16, cause error) *Error {
	message := fmt.Sprintf("URnetwork couldn't reach %s in time. Try again in a minute, or choose another place", host)
	if port < firstOpenPort && !slices.Contains(openLowPorts, port) {
		message = fmt.Sprintf(
			"URnetwork couldn't reach %s in time. It blocks most ports below %d, so port %d may never work",
			joinAddress(host, port), firstOpenPort, port,
		)
	}
	return NewError(Unreachable, message, cause)
}
