// Package api is a small client for the parts of the URnetwork API that ur
// uses: signing in, reading the balance, finding locations and managing hosted
// proxies.
package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/synmux/ur/internal/text"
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
	// longestRetryAfter is where a delay that the server asks for is cut off. It is
	// far longer than anybody waits.
	longestRetryAfter = 24 * time.Hour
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
		return nil, fmt.Errorf("couldn't read the API address: %w", err)
	}
	if parsedURL.Hostname() == "" {
		return nil, fmt.Errorf("the API address %q has no host", baseURL)
	}
	// The path of each operation goes at the end.
	if parsedURL.RawQuery != "" || parsedURL.ForceQuery || parsedURL.Fragment != "" || parsedURL.User != nil {
		return nil, errors.New("the API address can only have a host and a path, such as " + DefaultBaseURL)
	}
	if parsedURL.Scheme != "https" && (parsedURL.Scheme != "http" || !isLoopback(parsedURL.Hostname())) {
		return nil, fmt.Errorf("the API address %q must start with https://", baseURL)
	}
	client := &Client{
		baseURL:    strings.TrimRight(parsedURL.String(), "/"),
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
			return fmt.Errorf("couldn't encode the request: %w", err)
		}
	}
	operationContext, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	wait := client.retryDelay
	// One attempt that may have made the change is enough for doubt, whatever a
	// later one is told.
	inDoubt := false
	for attempt := 1; ; attempt++ {
		answer, mayHaveActed, err := client.attempt(operationContext, operation, encodedBody)
		inDoubt = inDoubt || mayHaveActed
		if err == nil {
			if err := refusalIn(answer); err != nil {
				return withDoubt(err, inDoubt)
			}
			if err := json.Unmarshal(answer, result); err != nil {
				return &UnknownOutcomeError{Cause: fmt.Errorf("URnetwork sent an answer that ur can't read: %w", err)}
			}
			return nil
		}
		retryAfter, temporary := temporaryFailure(err)
		if !temporary || !operation.repeatable || attempt == maximumAttempts || operationContext.Err() != nil {
			return describeFailure(ctx, err, inDoubt)
		}
		if err := sleep(operationContext, min(max(wait, retryAfter), longestRetryWait)); err != nil {
			return describeFailure(ctx, err, inDoubt)
		}
		wait *= 2
	}
}

// attempt sends the request and returns the answer. It also reports whether the
// server may have acted on the request without this answer saying so.
func (client *Client) attempt(
	ctx context.Context, operation call, body []byte,
) (answer []byte, mayHaveActed bool, err error) {
	var timesSent atomic.Int32 // the hook can run at the same time as this function
	trace := &httptrace.ClientTrace{WroteHeaders: func() { timesSent.Add(1) }}
	answer, err = client.send(httptrace.WithClientTrace(ctx, trace), operation, body)
	// net/http by itself resends a request that has an idempotency key when a
	// connection that it was reusing breaks. The answer is then only about the
	// last time.
	resent := timesSent.Load() > 1
	return answer, resent || leavesDoubt(err, timesSent.Load() > 0), err
}

func (client *Client) send(ctx context.Context, operation call, body []byte) ([]byte, error) {
	request, err := http.NewRequestWithContext(
		ctx, operation.method, client.baseURL+operation.path, bytes.NewReader(body),
	)
	if err != nil {
		return nil, fmt.Errorf("couldn't build the request: %w", err)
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
		return nil, &transportError{cause: err}
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, maximumResponseBytes+1))
	if err != nil {
		return nil, &transportError{cause: err}
	}
	if len(answer) > maximumResponseBytes {
		return nil, errors.New("URnetwork sent an answer that is too large to read")
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, newStatusError(response, answer)
	}
	return answer, nil
}

// refusalIn returns the refusal that URnetwork can put in an otherwise
// successful answer, or nil when there is none.
func refusalIn(answer []byte) error {
	var refused struct {
		Error *struct {
			Message           string          `json:"message"`
			Reason            string          `json:"reason"`
			RetryAfterSeconds json.RawMessage `json:"retry_after_seconds"`
		} `json:"error"`
	}
	if err := json.Unmarshal(answer, &refused); err != nil || refused.Error == nil {
		return nil // an answer that can't be read is reported when it is decoded
	}
	return &RefusalError{
		Message:    cmp.Or(tidyMessage(refused.Error.Message), "URnetwork refused the request without saying why"),
		Reason:     refused.Error.Reason,
		RetryAfter: retryDelay(refused.Error.RetryAfterSeconds),
	}
}

// retryDelay reads how many seconds to wait. An unreadable number counts as none,
// because the refusal matters more.
func retryDelay(sent json.RawMessage) time.Duration {
	seconds, _ := strconv.ParseFloat(strings.Trim(string(sent), `"`), 64)
	if math.IsNaN(seconds) {
		return 0
	}
	return time.Duration(min(max(seconds, 0), longestRetryAfter.Seconds()) * float64(time.Second))
}

func newStatusError(response *http.Response, body []byte) *StatusError {
	statusError := &StatusError{StatusCode: response.StatusCode}
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		statusError.RetryAfter = time.Duration(seconds) * time.Second
	}
	message := string(body)
	// Failures are plain text, except those about an idempotency key, which are
	// an IdempotencyRefusal, and those of the ledger, which are problem details
	// (RFC 9457).
	var refusal struct {
		Code    string `json:"code"`
		Message string `json:"error"`
		Title   string `json:"title"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(body, &refusal) == nil {
		statusError.Code = refusal.Code
		message = cmp.Or(refusal.Message, refusal.Detail, refusal.Title, message)
	}
	statusError.Message = tidyMessage(message)
	return statusError
}

// tidyMessage makes one short line of a message from the server. A web page
// comes from something in between, not from the API, and says nothing useful.
func tidyMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if strings.HasPrefix(message, "<") {
		return ""
	}
	return text.Truncate(message, maximumErrorLength)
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
