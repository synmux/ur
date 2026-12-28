// Package fetch gets web pages through URnetwork, and never in any other way.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/synmux/ur/internal/websites"
)

const (
	maximumRedirects = 10
	handshakeTimeout = 30 * time.Second
	// longestSilence is how long a website can send nothing. The person whose
	// connection carries the page can go away, and nothing says so.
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

// Client fetches pages through one dialer. Its zero value is not usable; call
// New.
type Client struct {
	httpClient     *http.Client
	longestSilence time.Duration
}

// Option changes how New builds a Client.
type Option func(*configuration)

type configuration struct {
	rootCAs        *x509.CertPool
	longestSilence time.Duration
}

// WithRootCAs sets which certificates to trust for websites, instead of the
// system's.
func WithRootCAs(rootCAs *x509.CertPool) Option {
	return func(configured *configuration) { configured.rootCAs = rootCAs }
}

// WithLongestSilence sets how long to wait for a website that sends nothing.
func WithLongestSilence(longestSilence time.Duration) Option {
	return func(configured *configuration) { configured.longestSilence = longestSilence }
}

// New returns a client that reaches every website through a dialer.
func New(through websites.Dialer, options ...Option) *Client {
	configured := configuration{longestSilence: longestSilence}
	for _, option := range options {
		option(&configured)
	}
	// Some websites send a cookie and ask again until it comes back. The list keeps one for
	// all of "co.uk" out. Nothing is kept for longer than the client, and this never fails.
	cookies, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	return &Client{
		longestSilence: configured.longestSilence,
		httpClient: &http.Client{
			CheckRedirect: checkRedirect,
			Jar:           cookies,
			Transport: &redirectSkipper{&http.Transport{
				// Every connection goes through the dialer, so nothing can reach
				// a website from the user's own address.
				DialContext:       through.DialContext,
				TLSClientConfig:   &tls.Config{RootCAs: configured.rootCAs, MinVersion: tls.VersionTLS12},
				ForceAttemptHTTP2: true, // which a DialContext turns off
				// Go would ask for a compressed page and unpack it. That would
				// also unpack a .gz file that some websites label as compressed.
				DisableCompression:    true,
				TLSHandshakeTimeout:   handshakeTimeout,
				ResponseHeaderTimeout: configured.longestSilence,
			}},
		},
	}
}

// redirectSkipper finishes with the page that comes with a redirect before
// net/http sees it. net/http would wait for the start of that page, however long
// it takes.
type redirectSkipper struct{ transport *http.Transport }

// CloseIdleConnections is what http.Client looks for when it has to do the same.
func (skipper *redirectSkipper) CloseIdleConnections() { skipper.transport.CloseIdleConnections() }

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

func (described *describedError) Unwrap() error { return described.cause }

func checkRedirect(next *http.Request, earlier []*http.Request) error {
	if len(earlier) > maximumRedirects {
		return &describedError{message: fmt.Sprintf("the website redirected more than %d times", maximumRedirects)}
	}
	if err := checkAddress(next.URL); err != nil {
		return &describedError{message: "the website redirected to an address that ur can't fetch: " + err.Error(), cause: err}
	}
	next.URL = withASCIIHost(next.URL)
	// A redirect to a part of the website, such as "/page", keeps the name and the password.
	// One to its whole address would lose them.
	if next.URL.User == nil {
		for _, before := range slices.Backward(earlier) {
			if isSameWebsite(before.URL, next.URL) {
				next.URL.User = before.URL.User
				break
			}
		}
	}
	return nil
}

// Page is a website's answer.
type Page struct {
	// Host is the website that answered, and Address the whole address, without a
	// password. Redirects can change both. A name in another script is as it was typed, or
	// in ASCII ("xn--...") when a website sent it.
	Host    string
	Address string
	// LostEncryption means that a redirect led from an https:// address to an http:// one,
	// even if a later one led back. From there, others could read along.
	LostEncryption bool
	StatusCode     int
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
	request, err := http.NewRequestWithContext(fetching, http.MethodGet, withASCIIHost(address).String(), nil)
	if err != nil {
		cancel(nil)
		return nil, errors.New("that isn't a web address")
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", userAgent)
	response, err := client.httpClient.Do(request)
	if err != nil {
		cancel(nil)
		return nil, describeFailure(ctx, address, err)
	}
	host, reached := describeAddress(response.Request.URL, address)
	return &Page{Host: host, Address: reached, LostEncryption: hasLostEncryption(response.Request), StatusCode: response.StatusCode, Body: &pageBody{
		contents:       response.Body,
		callerContext:  ctx,
		fetching:       fetching,
		cancel:         cancel,
		host:           host,
		longestSilence: client.longestSilence,
	}}, nil
}

// hasLostEncryption goes back from the last request to the first one.
func hasLostEncryption(last *http.Request) bool {
	for next := last; next.Response != nil; next = next.Response.Request {
		if next.URL.Scheme == "http" && next.Response.Request.URL.Scheme == "https" {
			return true
		}
	}
	return false
}

// Close ends the connections that are only kept for another page. A page that somebody
// still reads isn't cut short.
func (client *Client) Close() { client.httpClient.CloseIdleConnections() }

// describeFailure says why no answer came from a website.
func describeFailure(callerContext context.Context, typed *url.URL, err error) error {
	if callerContext.Err() != nil {
		return callerContext.Err()
	}
	host, timedOut := typed.Hostname(), false
	var urlError *url.Error // net/http puts one around every error, with the last address
	if errors.As(err, &urlError) {
		if lastAddress, parseError := url.Parse(urlError.URL); parseError == nil && lastAddress.Hostname() != "" {
			host, _ = describeAddress(lastAddress, typed)
		}
		timedOut = urlError.Timeout()
		err = urlError.Err
	}
	var described *describedError
	var notConnected *websites.Error
	var untrusted *tls.CertificateVerificationError
	switch {
	case errors.As(err, &described):
		return described
	case errors.As(err, &notConnected):
		return notConnected
	case errors.As(err, &untrusted):
		return fmt.Errorf("the connection to %s isn't safe, because %w", host, describeCertificate(untrusted.Err))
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

// describeCertificate says what is wrong with a website's certificate.
func describeCertificate(err error) error {
	var invalid x509.CertificateInvalidError
	var wrongName x509.HostnameError
	var unknown x509.UnknownAuthorityError
	switch {
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return &describedError{message: "its certificate has expired, or the clock of this computer is wrong", cause: err}
	case errors.As(err, &wrongName):
		return &describedError{message: "its certificate is for another website", cause: err}
	case errors.As(err, &unknown):
		return &describedError{message: "nobody that this computer trusts has signed its certificate", cause: err}
	}
	return fmt.Errorf("its certificate can't be trusted: %w", err)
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
