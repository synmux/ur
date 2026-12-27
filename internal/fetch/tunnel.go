package fetch

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/synmux/ur/internal/text"
)

const (
	defaultProxyPort = "443"
	// The proxy gives up on a website after 30 seconds and says so. This leaves
	// time for that answer to arrive.
	tunnelTimeout        = 45 * time.Second
	maximumProxyMessage  = 4 << 10
	maximumMessageLength = 200
	noSuchHost           = "no such host" // how Go, and so the proxy, says it
	outOfTime            = "deadline exceeded"
	hiddenProxy          = "the proxy"
)

// dialFunction opens a connection, like net.Dialer.DialContext.
type dialFunction func(ctx context.Context, network, address string) (net.Conn, error)

// tunneller opens connections to websites through an HTTP proxy.
//
// It is used instead of the proxy support of net/http, which sends requests for
// http:// pages to the proxy itself. The proxy answers its own failures there
// with a page that looks like the website's.
type tunneller struct {
	address       string
	hostname      string
	authorization string
	secrets       *regexp.Regexp
	tlsConfig     *tls.Config
	dial          dialFunction
	timeout       time.Duration
}

// newTunneller reads the URL of a proxy. The URL is a secret, so errors leave it
// out.
func newTunneller(proxyURL string) (*tunneller, error) {
	parsedURL, err := url.Parse(proxyURL)
	if err != nil || parsedURL.Hostname() == "" {
		return nil, errors.New("URnetwork sent a proxy address that ur can't read")
	}
	if parsedURL.Scheme != "https" {
		return nil, errors.New("URnetwork sent a proxy address that isn't encrypted")
	}
	created := &tunneller{
		address:  net.JoinHostPort(parsedURL.Hostname(), cmp.Or(parsedURL.Port(), defaultProxyPort)),
		hostname: parsedURL.Hostname(),
		dial:     (&net.Dialer{}).DialContext,
	}
	// The access token is in the host name or in the user name.
	secrets := []string{regexp.QuoteMeta(parsedURL.Hostname())}
	if token := parsedURL.User.Username(); token != "" {
		password, _ := parsedURL.User.Password()
		credentials := base64.StdEncoding.EncodeToString([]byte(token + ":" + password))
		created.authorization = "Basic " + credentials
		secrets = append(secrets, regexp.QuoteMeta(token), regexp.QuoteMeta(credentials))
		if password != "" {
			secrets = append(secrets, regexp.QuoteMeta(password))
		}
	} else if token, _, found := strings.Cut(parsedURL.Hostname(), "."); found {
		secrets = append(secrets, regexp.QuoteMeta(token))
	}
	created.secrets, err = regexp.Compile("(?i)" + strings.Join(secrets, "|"))
	if err != nil { // it repeats the secrets
		return nil, errors.New("URnetwork sent a proxy address that ur can't read")
	}
	created.secrets.Longest() // or the rest of a secret would show when another one is its start
	return created, nil
}

// DialContext opens a connection to a website, given as a host and port.
func (tunnel *tunneller) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the website's address: %w", err)
	}
	// net/http can turn an unusual way to write an address into an ordinary one.
	if err := checkHost(host); err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, tunnel.timeout)
	defer cancel()
	connection, err := tunnel.connect(limited, network)
	if err != nil {
		return nil, tunnel.failure(ctx, limited, "couldn't connect to the proxy", err)
	}
	// The exchange doesn't know about the context, so its end closes the
	// connection.
	stop := context.AfterFunc(limited, func() { _ = connection.Close() })
	answer, err := tunnel.request(connection, address)
	if stop() && err == nil && answer == nil {
		return connection, nil
	}
	_ = connection.Close()
	if err != nil {
		return nil, tunnel.failure(ctx, limited, "the proxy didn't answer properly", err)
	}
	if answer == nil {
		return nil, tunnel.failure(ctx, limited, "the proxy didn't answer properly", context.Cause(limited))
	}
	return nil, tunnel.explain(host, answer)
}

// connect opens an encrypted connection to the proxy.
func (tunnel *tunneller) connect(ctx context.Context, network string) (net.Conn, error) {
	plainConnection, err := tunnel.dial(ctx, network, tunnel.address)
	if err != nil {
		return nil, err
	}
	config := tunnel.tlsConfig.Clone()
	if config == nil {
		config = &tls.Config{}
	}
	config.ServerName = tunnel.hostname
	config.MinVersion = tls.VersionTLS12
	config.NextProtos = []string{"http/1.1"}
	connection := tls.Client(plainConnection, config)
	if err := connection.HandshakeContext(ctx); err != nil {
		_ = plainConnection.Close()
		return nil, err
	}
	return connection, nil
}

// refusal is the proxy's answer when it doesn't open a tunnel.
type refusal struct {
	statusCode int
	message    string
}

// request asks the proxy for a tunnel to the website. It returns nil when the
// connection is one.
func (tunnel *tunneller) request(connection net.Conn, address string) (*refusal, error) {
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: address},
		Host:   address,
		Header: http.Header{"User-Agent": nil}, // or it would name Go
	}
	if tunnel.authorization != "" {
		request.Header.Set("Proxy-Authorization", tunnel.authorization)
	}
	if err := request.Write(connection); err != nil {
		return nil, err
	}
	// Nothing after the answer can get lost in this reader, because a website
	// waits for the first request.
	response, err := http.ReadResponse(bufio.NewReader(connection), request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode <= 299 {
		return nil, nil
	}
	// Closing the body would read all of it, however long it is. The caller
	// closes the connection instead.
	message, err := io.ReadAll(io.LimitReader(response.Body, maximumProxyMessage))
	if err != nil {
		message = nil // the status is enough
	}
	return &refusal{statusCode: response.StatusCode, message: string(message)}, nil
}

// explain says why the proxy didn't open a tunnel to a website.
func (tunnel *tunneller) explain(host string, answer *refusal) error {
	message := tunnel.redact(answer.message) // which also shortens it
	if strings.Contains(answer.message, noSuchHost) {
		return &describedError{message: fmt.Sprintf("there's no website at %q. Check the address", host)}
	}
	if answer.statusCode == http.StatusGatewayTimeout && (message == "" || strings.Contains(answer.message, outOfTime)) {
		// The website can be down, or the connection that the proxy came out of.
		return &describedError{message: fmt.Sprintf(
			"URnetwork couldn't reach %s in time. Try again in a minute, or choose another place", host,
		)}
	}
	detail := cmp.Or(message, http.StatusText(answer.statusCode), "no reason given")
	return &describedError{message: fmt.Sprintf(
		"URnetwork couldn't connect to %s (HTTP %d): %s", host, answer.statusCode, strings.TrimRight(detail, "."),
	)}
}

// failure describes a connection to the proxy that failed.
func (tunnel *tunneller) failure(callerContext, limited context.Context, what string, cause error) error {
	switch {
	case callerContext.Err() != nil:
		return callerContext.Err()
	case limited.Err() != nil:
		return &describedError{message: "the proxy took too long to answer", cause: cause}
	}
	return &describedError{message: what + ": " + tunnel.redact(cause.Error()), cause: cause}
}

// redact makes one short line of a message and takes the proxy's token out.
func (tunnel *tunneller) redact(message string) string {
	// Cleaning the message can put a token together, so that comes first.
	message = strings.Join(strings.Fields(text.Printable(message)), " ")
	return text.Truncate(tunnel.secrets.ReplaceAllString(message, hiddenProxy), maximumMessageLength)
}
