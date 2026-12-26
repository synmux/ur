// Package api is a small client for the parts of the URnetwork API that ur
// uses: signing in, finding locations and managing hosted proxies.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// DefaultBaseURL is URnetwork's public API.
const DefaultBaseURL = "https://api.bringyour.com"

const (
	maximumAttempts = 3
	// The API asks for one operation, retries included, to end within about a
	// minute, which is well inside the time that it remembers a request.
	operationTimeout = time.Minute
	attemptTimeout   = 30 * time.Second
	firstRetryDelay  = 500 * time.Millisecond
	longestRetryWait = 5 * time.Second
	// An account can hold 1,000 proxies at a few kilobytes each.
	maximumResponseBytes = 64 << 20
	maximumErrorLength   = 300
)

// Client calls the URnetwork API. Its zero value is not usable; call New.
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	retryDelay time.Duration
	httpClient *http.Client
}

// Option changes how New builds a Client.
type Option func(*Client)

// WithRetryDelay sets the wait before the first retry. Each later wait doubles.
func WithRetryDelay(delay time.Duration) Option {
	return func(client *Client) { client.retryDelay = delay }
}

// WithUserAgent sets the User-Agent header.
func WithUserAgent(userAgent string) Option {
	return func(client *Client) { client.userAgent = userAgent }
}

// New returns a client for the API at baseURL. The token may be empty for calls
// that need no sign-in. Plain HTTP is refused except to this machine, because
// every other request would send the token unencrypted.
func New(baseURL, token string, options ...Option) (*Client, error) {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("read the API address: %w", err)
	}
	if parsedURL.Host == "" {
		return nil, fmt.Errorf("the API address %q has no host", baseURL)
	}
	if parsedURL.Scheme != "https" && (parsedURL.Scheme != "http" || !isLoopback(parsedURL.Hostname())) {
		return nil, fmt.Errorf("the API address %q must start with https://", baseURL)
	}
	client := &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		userAgent:  "ur",
		retryDelay: firstRetryDelay,
		httpClient: &http.Client{
			Timeout: attemptTimeout,
			// A redirect is never expected. Following one could hand the token
			// or an auth code to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, option := range options {
		option(client)
	}
	return client, nil
}

func isLoopback(hostname string) bool {
	if hostname == "localhost" {
		return true
	}
	address := net.ParseIP(hostname)
	return address != nil && address.IsLoopback()
}

// call describes one API operation.
type call struct {
	method string
	path   string
	body   any
	// repeatable says that sending the request twice does no more than sending
	// it once, so a failure in transit can be retried.
	repeatable bool
	// idempotencyKey makes a request repeatable on routes that support it.
	idempotencyKey string
}

// do runs an operation and decodes its answer into result.
func (client *Client) do(ctx context.Context, operation call, result any) error {
	var encodedBody []byte
	if operation.body != nil {
		var err error
		if encodedBody, err = json.Marshal(operation.body); err != nil {
			return fmt.Errorf("encode the request: %w", err)
		}
	}
	operationContext, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	wait := client.retryDelay
	everSent := false
	for attempt := 1; ; attempt++ {
		answer, sent, err := client.attempt(operationContext, operation, encodedBody)
		everSent = everSent || sent
		if err == nil {
			if err := refusalIn(answer); err != nil {
				return err
			}
			if err := json.Unmarshal(answer, result); err != nil {
				return &UnknownOutcomeError{Cause: fmt.Errorf("URnetwork sent an answer that ur can't read: %w", err)}
			}
			return nil
		}
		retryAfter, temporary := temporaryFailure(err)
		if !temporary || !operation.repeatable || attempt == maximumAttempts || operationContext.Err() != nil {
			return describeFailure(ctx, err, everSent)
		}
		if err := sleep(operationContext, min(max(wait, retryAfter), longestRetryWait)); err != nil {
			return describeFailure(ctx, err, everSent)
		}
		wait *= 2
	}
}

// attempt sends the request once. It reports whether the request reached the
// server, which decides whether a failure leaves the outcome in doubt.
func (client *Client) attempt(ctx context.Context, operation call, body []byte) (answer []byte, sent bool, err error) {
	var wroteHeaders atomic.Bool // the hook can run at the same time as this function
	trace := &httptrace.ClientTrace{WroteHeaders: func() { wroteHeaders.Store(true) }}
	request, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(ctx, trace), operation.method, client.baseURL+operation.path, bytes.NewReader(body),
	)
	if err != nil {
		return nil, false, fmt.Errorf("build the request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", client.userAgent)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if client.token != "" {
		request.Header.Set("Authorization", "Bearer "+client.token)
	}
	if operation.idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", operation.idempotencyKey)
	}

	response, err := client.httpClient.Do(request)
	if err != nil {
		return nil, wroteHeaders.Load(), &transportError{cause: err}
	}
	defer func() { _ = response.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(response.Body, maximumResponseBytes+1))
	if err != nil {
		return nil, true, &transportError{cause: err}
	}
	if len(answer) > maximumResponseBytes {
		return nil, true, errors.New("URnetwork sent an answer that is too large to read")
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, true, newStatusError(response, answer)
	}
	return answer, true, nil
}

// refusalIn returns the refusal that URnetwork can put in an otherwise
// successful answer, or nil when there is none.
func refusalIn(answer []byte) error {
	var refused struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(answer, &refused); err != nil || refused.Error == nil {
		return nil // an answer that can't be read is reported when it is decoded
	}
	if refused.Error.Message == "" {
		return &RefusalError{Message: "URnetwork refused the request without saying why"}
	}
	return &RefusalError{Message: refused.Error.Message}
}

func newStatusError(response *http.Response, body []byte) *StatusError {
	statusError := &StatusError{StatusCode: response.StatusCode}
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		statusError.RetryAfter = time.Duration(seconds) * time.Second
	}
	message := strings.Join(strings.Fields(string(body)), " ")
	// Failures are plain text, except those about an idempotency key, which are
	// an IdempotencyRefusal.
	var refusal struct {
		Code    string `json:"code"`
		Message string `json:"error"`
	}
	if json.Unmarshal(body, &refusal) == nil && refusal.Message != "" {
		statusError.Code = refusal.Code
		message = refusal.Message
	}
	if strings.HasPrefix(message, "<") {
		message = "" // a web page from something in between, not from the API
	}
	if runes := []rune(message); len(runes) > maximumErrorLength {
		message = string(runes[:maximumErrorLength]) + "…"
	}
	statusError.Message = message
	return statusError
}

// temporaryFailure reports whether a failure can pass by itself, and how long
// the server asked to be left alone.
func temporaryFailure(err error) (retryAfter time.Duration, temporary bool) {
	var statusError *StatusError
	if errors.As(err, &statusError) {
		switch statusError.StatusCode {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return statusError.RetryAfter, true
		case http.StatusConflict:
			return statusError.RetryAfter, statusError.Code == "idempotency_in_progress"
		}
		return 0, false
	}
	var transport *transportError
	return 0, errors.As(err, &transport)
}

func sleep(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newIdempotencyKey() string { return uuid.NewString() }
