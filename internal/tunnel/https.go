package tunnel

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

	"github.com/synmux/ur/internal/text"
)

const (
	defaultHTTPSPort    = "443"
	maximumProxyMessage = 4 << 10
)

// What the proxy says about failures that ur can explain better.
const (
	saysNoSuchHost = "no such host" // how Go puts it
	saysOutOfTime  = "deadline exceeded"
	saysRefused    = "connection refused"
	saysGone       = "Proxy device does not exist"
	saysEnded      = "Signed token is no longer active" // soon after the proxy was removed
	saysNoExit     = "Proxy device has no exit"
	saysNoRoute    = "Proxy device has no route"
	saysNeedsPro   = "Hosted proxies need a plan"
)

// HTTPS opens connections to websites through an HTTP proxy, over an encrypted
// connection to it. Its zero value is not usable; call NewHTTPS.
//
// It is used instead of the proxy support of net/http, which sends requests for
// http:// pages to the proxy itself. The proxy answers its own failures there
// with a page that looks like the website's.
type HTTPS struct {
	settings
	hostname      string
	address       string
	authorization string
	// secrets matches everything that an error must not show.
	secrets *regexp.Regexp
}

// NewHTTPS reads the https:// URL of a proxy. The URL is a secret, so errors
// leave it out.
func NewHTTPS(proxyURL string, options ...Option) (*HTTPS, error) {
	parsedURL, err := url.Parse(proxyURL)
	if err != nil || parsedURL.Hostname() == "" {
		return nil, errUnreadableProxy
	}
	if parsedURL.Scheme != "https" {
		return nil, errors.New("URnetwork sent a proxy address that isn't encrypted")
	}
	created := &HTTPS{
		settings: settings{dial: (&net.Dialer{}).DialContext, timeout: defaultTimeout},
		hostname: parsedURL.Hostname(),
		address:  net.JoinHostPort(parsedURL.Hostname(), cmp.Or(parsedURL.Port(), defaultHTTPSPort)),
	}
	for _, option := range options {
		option(&created.settings)
	}
	// The access token is in the host name or in the user name.
	secrets := []string{parsedURL.Hostname()}
	if token := parsedURL.User.Username(); token != "" {
		password, _ := parsedURL.User.Password()
		credentials := base64.StdEncoding.EncodeToString([]byte(token + ":" + password))
		created.authorization = "Basic " + credentials
		secrets = append(secrets, token, credentials, password)
	} else if token, _, found := strings.Cut(parsedURL.Hostname(), "."); found {
		secrets = append(secrets, token)
	}
	created.secrets, err = anyOf(secrets)
	if err != nil { // it repeats the secrets
		return nil, errUnreadableProxy
	}
	return created, nil
}

// anyOf matches some texts, whatever their case.
func anyOf(secrets []string) (*regexp.Regexp, error) {
	quoted := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			quoted = append(quoted, regexp.QuoteMeta(secret))
		}
	}
	pattern, err := regexp.Compile("(?i)" + strings.Join(quoted, "|"))
	if err == nil {
		pattern.Longest() // or the rest of a secret would show when another one is its start
	}
	return pattern, err
}

// DialContext opens a connection to a website, given as a host and port.
func (proxy *HTTPS) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := CheckAddress(address)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, proxy.timeout)
	defer cancel()
	connection, err := proxy.connect(limited, network)
	if err != nil {
		return nil, proxy.failure(ctx, limited, "couldn't connect to the proxy", err)
	}
	// The exchange doesn't know about the context, so its end closes the
	// connection.
	stop := context.AfterFunc(limited, func() { _ = connection.Close() })
	opened, answer, err := proxy.request(connection, joinAddress(host, port))
	if stop() && err == nil && answer == nil {
		return opened, nil
	}
	_ = connection.Close()
	if err != nil {
		return nil, proxy.failure(ctx, limited, "the proxy didn't answer properly", err)
	}
	if answer == nil {
		return nil, proxy.failure(ctx, limited, "the proxy didn't answer properly", context.Cause(limited))
	}
	return nil, proxy.explain(host, port, answer)
}

// connect opens an encrypted connection to the proxy.
func (proxy *HTTPS) connect(ctx context.Context, network string) (*tls.Conn, error) {
	plainConnection, err := proxy.dial(ctx, network, proxy.address)
	if err != nil {
		return nil, err
	}
	connection := tls.Client(plainConnection, &tls.Config{
		RootCAs:    proxy.rootCAs,
		ServerName: proxy.hostname,
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
	})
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

// earlyConnection is a tunnel whose first bytes arrived with the proxy's answer.
type earlyConnection struct {
	*tls.Conn
	reader *bufio.Reader
}

func (connection *earlyConnection) Read(buffer []byte) (int, error) {
	return connection.reader.Read(buffer)
}

// request asks the proxy for a tunnel to the website. It returns the tunnel, or
// the proxy's reason not to open one.
func (proxy *HTTPS) request(connection *tls.Conn, address string) (net.Conn, *refusal, error) {
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: address},
		Host:   address,
		Header: http.Header{"User-Agent": nil}, // or it would name Go
	}
	if proxy.authorization != "" {
		request.Header.Set("Proxy-Authorization", proxy.authorization)
	}
	if err := request.Write(connection); err != nil {
		return nil, nil, err
	}
	reader := bufio.NewReader(connection)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode <= 299 {
		if reader.Buffered() == 0 {
			return connection, nil, nil
		}
		// Some servers, such as the ones for mail, speak first.
		return &earlyConnection{Conn: connection, reader: reader}, nil, nil
	}
	// Closing the body would read all of it, however long it is. The caller
	// closes the connection instead.
	message, err := io.ReadAll(io.LimitReader(response.Body, maximumProxyMessage))
	if err != nil {
		message = nil // the status is enough
	}
	return nil, &refusal{statusCode: response.StatusCode, message: string(message)}, nil
}

// explain says why the proxy didn't open a tunnel to a website.
func (proxy *HTTPS) explain(host string, port uint16, answer *refusal) error {
	message := proxy.redact(answer.message) // which also shortens it
	switch {
	case strings.Contains(answer.message, saysNoSuchHost):
		return NoWebsite(host, nil)
	case strings.Contains(answer.message, saysRefused):
		return RefusedBy(host, port, nil)
	case strings.Contains(answer.message, saysGone), strings.Contains(answer.message, saysEnded):
		return NewError(ProxyGone, "the proxy doesn't exist any more", nil)
	case strings.Contains(answer.message, saysNoExit), strings.Contains(answer.message, saysNoRoute):
		return NewError(NoExit, "URnetwork has no connection to use there at the moment. Try again in a minute, or choose another place", nil)
	case strings.Contains(answer.message, saysNeedsPro):
		return NewError(NeedsPro, "hosted proxies are part of URnetwork's Pro plan", nil)
	case answer.statusCode == http.StatusGatewayTimeout && (message == "" || strings.Contains(answer.message, saysOutOfTime)):
		return OutOfTime(host, port, nil)
	}
	detail := cmp.Or(message, http.StatusText(answer.statusCode), "no reason given")
	return NewError(OtherFailure, fmt.Sprintf(
		"URnetwork couldn't connect to %s (HTTP %d): %s", host, answer.statusCode, strings.TrimRight(detail, "."),
	), nil)
}

// failure describes a connection to the proxy that failed.
func (proxy *HTTPS) failure(callerContext, limited context.Context, what string, cause error) error {
	switch {
	case callerContext.Err() != nil:
		return callerContext.Err()
	case limited.Err() != nil:
		return NewError(OtherFailure, "the proxy took too long to answer", cause)
	}
	return NewError(OtherFailure, what+": "+proxy.redact(cause.Error()), cause)
}

// redact makes one short line of a message and takes the proxy's token out.
func (proxy *HTTPS) redact(message string) string {
	// Cleaning the message can put a token together, so that comes first.
	message = strings.Join(strings.Fields(text.Printable(message)), " ")
	return text.Truncate(proxy.secrets.ReplaceAllString(message, hiddenProxy), maximumMessageLength)
}
