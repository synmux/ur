// Package fetch gets web pages through a hosted proxy, and never in any other
// way.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	maximumRedirects = 10
	handshakeTimeout = 30 * time.Second
	// The proxy closes a connection that is quiet for 30 seconds, so a longer
	// silence means that the end of it got lost on the way.
	longestSilence = time.Minute
	// How much of the page that comes with a redirect to wait for, and how long.
	// Nobody sees it, but a connection can only be used again after all of it.
	redirectPageBytes   = 2 << 10
	longestRedirectPage = time.Second
	// Some websites, such as Wikipedia, refuse the name that Go gives. This one
	// only says that a program is asking, because a name of ur's own would tell
	// every website that the visitor uses URnetwork.
	userAgent = "fetch/1.0"
)

var errSilence = errors.New("the website stopped sending")

// Client fetches pages through one proxy. Its zero value is not usable; call
// New.
type Client struct {
	httpClient     *http.Client
	longestSilence time.Duration
}

// Option changes how New builds a Client.
type Option func(*configuration)

type configuration struct {
	rootCAs        *x509.CertPool
	dial           dialFunction
	tunnelTimeout  time.Duration
	longestSilence time.Duration
}

// WithRootCAs sets which certificates to trust, instead of the system's.
func WithRootCAs(rootCAs *x509.CertPool) Option {
	return func(configured *configuration) { configured.rootCAs = rootCAs }
}

// WithDialContext sets how to open a connection to the proxy.
func WithDialContext(dial dialFunction) Option {
	return func(configured *configuration) { configured.dial = dial }
}

// WithTimeouts sets how long the proxy gets to connect to a website, and how
// long to wait for a website that sends nothing.
func WithTimeouts(tunnelTimeout, longestSilence time.Duration) Option {
	return func(configured *configuration) {
		configured.tunnelTimeout = tunnelTimeout
		configured.longestSilence = longestSilence
	}
}

// New returns a client that uses the proxy at an https:// URL.
func New(proxyURL string, options ...Option) (*Client, error) {
	configured := configuration{tunnelTimeout: tunnelTimeout, longestSilence: longestSilence}
	for _, option := range options {
		option(&configured)
	}
	tunnel, err := newTunneller(proxyURL)
	if err != nil {
		return nil, err
	}
	tunnel.timeout = configured.tunnelTimeout
	tunnel.tlsConfig = &tls.Config{RootCAs: configured.rootCAs, MinVersion: tls.VersionTLS12}
	if configured.dial != nil {
		tunnel.dial = configured.dial
	}
	return &Client{
		longestSilence: configured.longestSilence,
		httpClient: &http.Client{
			CheckRedirect: checkRedirect,
			Transport: &redirectSkipper{&http.Transport{
				// Every connection goes through the tunnel, so nothing can reach
				// a website from the user's own address.
				DialContext:       tunnel.DialContext,
				TLSClientConfig:   &tls.Config{RootCAs: configured.rootCAs, MinVersion: tls.VersionTLS12},
				ForceAttemptHTTP2: true, // which a DialContext turns off
				// Go would ask for a compressed page and unpack it. That would
				// also unpack a .gz file that some websites label as compressed.
				DisableCompression:    true,
				TLSHandshakeTimeout:   handshakeTimeout,
				ResponseHeaderTimeout: configured.longestSilence,
			}},
		},
	}, nil
}

// redirectSkipper finishes with the page that comes with a redirect before
// net/http sees it. net/http would wait for the start of that page, however long
// it takes.
type redirectSkipper struct{ transport http.RoundTripper }

// RoundTrip sends one request.
func (skipper *redirectSkipper) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := skipper.transport.RoundTrip(request)
	if err != nil || !isRedirect(response) {
		return response, err
	}
	page := response.Body
	response.Body = http.NoBody
	enough := time.AfterFunc(longestRedirectPage, func() { _ = page.Close() })
	defer enough.Stop()
	_, _ = io.CopyN(io.Discard, page, redirectPageBytes) // without all of it, the next request makes a connection
	_ = page.Close()
	return response, nil
}

// isRedirect reports whether net/http follows an answer to another address. A
// redirect to nowhere is an ordinary page.
func isRedirect(response *http.Response) bool {
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return response.Header.Get("Location") != ""
	}
	return false
}

// describedError is an error that needs nothing added to it.
type describedError struct {
	message string
	cause   error
}

func (described *describedError) Error() string { return described.message }

// Unwrap returns the cause for comparing. Its text can hold the proxy's token.
func (described *describedError) Unwrap() error { return described.cause }

func checkRedirect(next *http.Request, earlier []*http.Request) error {
	if len(earlier) > maximumRedirects {
		return &describedError{message: fmt.Sprintf("the website redirected more than %d times", maximumRedirects)}
	}
	if err := checkAddress(next.URL); err != nil {
		return &describedError{message: "the website redirected to an address that ur can't fetch: " + err.Error(), cause: err}
	}
	return nil
}

// Page is a website's answer.
type Page struct {
	// Host is the website that answered, which redirects can change.
	Host       string
	StatusCode int
	// Body is the content. Close it when done. Its errors are written for
	// people, and a page that ends early is one.
	Body io.ReadCloser
}

// Succeeded reports whether the website sent what was asked for, instead of a
// page about a problem.
func (page *Page) Succeeded() bool { return page.StatusCode >= 200 && page.StatusCode <= 299 }

// Get fetches an address, following redirects.
func (client *Client) Get(ctx context.Context, address *url.URL) (*Page, error) {
	if err := checkAddress(address); err != nil {
		return nil, err
	}
	fetching, cancel := context.WithCancelCause(ctx)
	request, err := http.NewRequestWithContext(fetching, http.MethodGet, address.String(), nil)
	if err != nil {
		cancel(nil)
		return nil, errors.New("that isn't a web address")
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", userAgent)
	response, err := client.httpClient.Do(request)
	if err != nil {
		cancel(nil)
		return nil, describeFailure(ctx, address.Hostname(), err)
	}
	host := response.Request.URL.Hostname()
	return &Page{Host: host, StatusCode: response.StatusCode, Body: &pageBody{
		contents:       response.Body,
		callerContext:  ctx,
		fetching:       fetching,
		cancel:         cancel,
		host:           host,
		longestSilence: client.longestSilence,
	}}, nil
}

// describeFailure says why no answer came from a website.
func describeFailure(callerContext context.Context, host string, err error) error {
	if callerContext.Err() != nil {
		return callerContext.Err()
	}
	timedOut := false
	var urlError *url.Error // net/http puts one around every error, with the last address
	if errors.As(err, &urlError) {
		if lastAddress, parseError := url.Parse(urlError.URL); parseError == nil && lastAddress.Hostname() != "" {
			host = lastAddress.Hostname()
		}
		timedOut = urlError.Timeout()
		err = urlError.Err
	}
	var described *describedError
	var untrusted *tls.CertificateVerificationError
	switch {
	case errors.As(err, &described):
		return described
	case errors.As(err, &untrusted):
		return fmt.Errorf("the connection to %s isn't safe, because its certificate can't be trusted: %w", host, untrusted.Err)
	case errors.Is(err, http.ErrSchemeMismatch):
		return fmt.Errorf(
			"the website at %s doesn't encrypt its pages there. To fetch one that others can read on the way, start the address with http://", host,
		)
	case timedOut:
		return fmt.Errorf("the website at %s took too long to answer", host)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Errorf("the connection to %s ended before there was an answer", host)
	}
	return fmt.Errorf("couldn't fetch the page from %s: %w", host, err)
}

// pageBody reads a page and gives up on a website that goes quiet.
type pageBody struct {
	contents       io.ReadCloser
	callerContext  context.Context
	fetching       context.Context
	cancel         context.CancelCauseFunc
	host           string
	longestSilence time.Duration
}

func (body *pageBody) Read(buffer []byte) (int, error) {
	// Only the wait for the website counts, not what the caller does between
	// two reads.
	silence := time.AfterFunc(body.longestSilence, func() { body.cancel(errSilence) })
	count, err := body.contents.Read(buffer)
	silence.Stop()
	if err == nil || errors.Is(err, io.EOF) {
		return count, err
	}
	switch {
	case body.callerContext.Err() != nil:
		return count, body.callerContext.Err()
	case errors.Is(context.Cause(body.fetching), errSilence):
		return count, fmt.Errorf("the website at %s stopped sending before the page was complete", body.host)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return count, fmt.Errorf("the connection to %s ended before the page was complete", body.host)
	}
	return count, fmt.Errorf("the page from %s couldn't be read to the end: %w", body.host, err)
}

func (body *pageBody) Close() error {
	defer body.cancel(nil)
	return body.contents.Close()
}
