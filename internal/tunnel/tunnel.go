// Package tunnel opens connections to websites through a hosted proxy, and
// refuses the ones that could get the account into trouble.
package tunnel

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/synmux/ur/internal/text"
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

// Dialer opens connections to websites, given as a host and port. HTTPS and
// SOCKS are the two that go through a hosted proxy.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Option changes how NewHTTPS and NewSOCKS build a Dialer.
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
	// ProxyGone means that the proxy was removed, so it never works again. The
	// SOCKS proxy doesn't always say so.
	ProxyGone
	// NeedsPro means that the account's plan has no hosted proxies. The proxy
	// works again when it does.
	NeedsPro
)

// Error is a connection that the proxy didn't make. Its text is written for
// people and has no secrets in it.
type Error struct {
	Failure Failure
	message string
	cause   error
}

func (failed *Error) Error() string { return failed.message }

// Unwrap returns the cause for comparing. Its text can hold the proxy's token.
func (failed *Error) Unwrap() error { return failed.cause }

// upstream is what a connection to either kind of proxy needs.
type upstream struct {
	settings
	address string
	secrets *regexp.Regexp
}

// newUpstream reads the URL of a proxy. The URL is a secret, so errors leave it
// out.
func newUpstream(proxyURL *url.URL, defaultPort string, secrets []string, options []Option) (upstream, error) {
	port := proxyURL.Port()
	if port == "" {
		port = defaultPort
	}
	created := upstream{
		settings: settings{dial: (&net.Dialer{}).DialContext, timeout: defaultTimeout},
		address:  net.JoinHostPort(proxyURL.Hostname(), port),
	}
	for _, option := range options {
		option(&created.settings)
	}
	quoted := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			quoted = append(quoted, regexp.QuoteMeta(secret))
		}
	}
	var err error
	created.secrets, err = regexp.Compile("(?i)" + strings.Join(quoted, "|"))
	if err != nil { // it repeats the secrets
		return upstream{}, errUnreadableProxy
	}
	created.secrets.Longest() // or the rest of a secret would show when another one is its start
	return created, nil
}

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

// noExit is the failure of a proxy without a connection to use.
func noExit() *Error {
	return &Error{
		Failure: NoExit,
		message: "URnetwork has no connection to use there at the moment. Try again in a minute, or choose another place",
	}
}

func refused(address string) *Error {
	return &Error{Failure: Refused, message: address + " refused the connection"}
}

// outOfTime is the failure of a website that didn't answer. It can be down, or the
// connection that the proxy came out of, or that connection blocks the port.
func outOfTime(host string, port uint16) *Error {
	message := fmt.Sprintf("URnetwork couldn't reach %s in time. Try again in a minute, or choose another place", host)
	if port < firstOpenPort && !slices.Contains(openLowPorts, port) {
		message = fmt.Sprintf(
			"URnetwork couldn't reach %s in time. It blocks most ports below %d, so port %d may never work",
			joinAddress(host, port), firstOpenPort, port,
		)
	}
	return &Error{Failure: Unreachable, message: message}
}

// failure describes a connection to the proxy that failed.
func (proxy *upstream) failure(callerContext, limited context.Context, what string, cause error) error {
	switch {
	case callerContext.Err() != nil:
		return callerContext.Err()
	case limited.Err() != nil:
		return &Error{message: "the proxy took too long to answer", cause: cause}
	}
	return &Error{message: what + ": " + proxy.redact(cause.Error()), cause: cause}
}

// redact makes one short line of a message and takes the proxy's token out.
func (proxy *upstream) redact(message string) string {
	// Cleaning the message can put a token together, so that comes first.
	message = strings.Join(strings.Fields(text.Printable(message)), " ")
	return text.Truncate(proxy.secrets.ReplaceAllString(message, hiddenProxy), maximumMessageLength)
}
