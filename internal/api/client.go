// Package api is a small client for the parts of the URnetwork API that ur
// uses: signing in, reading the balance, finding locations, managing hosted
// proxies and devices, and reading what the devices shared and earned.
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
	userAgent       = "ur"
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
	// A Pro account can hold 20 proxies, and a Pro (Founder) account 1,000, at a
	// few kilobytes each.
	maximumResponseBytes = 64 << 20
	maximumErrorLength   = 300
)

// Client calls the URnetwork API. Its zero value is not usable; call New.
type Client struct {
	baseURL    string
	token      string
	retryDelay time.Duration
	httpClient *http.Client
	// These two are limits that a test can't wait for.
	operationTimeout     time.Duration
	maximumResponseBytes int64
}

// Option changes how New builds a Client.
type Option func(*Client)

// WithRetryDelay sets the wait before the first retry. Each later wait doubles.
func WithRetryDelay(delay time.Duration) Option {
	return func(client *Client) { client.retryDelay = delay }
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
	if strings.ContainsFunc(token, isNoTokenCharacter) {
		return nil, errors.New("your sign-in has a character in it that a token or an API key never has. " +
			"Copy it again, without anything around it")
	}
	client := &Client{
		baseURL:    strings.TrimRight(parsedURL.String(), "/"),
		token:      token,
		retryDelay: firstRetryDelay,
		httpClient: &http.Client{
			Timeout: attemptTimeout,
			// A redirect is never expected. Following one could hand the token
			// or an auth code to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		operationTimeout:     operationTimeout,
		maximumResponseBytes: maximumResponseBytes,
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

// isNoTokenCharacter reports whether a character can't be in a token. Some would
// break the header that it goes in, and others would arrive as something else.
func isNoTokenCharacter(character rune) bool { return character <= ' ' || character > '~' }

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
	operationContext, cancel := context.WithTimeout(ctx, client.operationTimeout)
	defer cancel()

	wait := client.retryDelay
	// One attempt that may have made the change is enough for doubt, whatever a
	// later one is told.
	inDoubt := false
	attempts := 0
	for {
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
		pause, longestPause := max(wait, retryAfter), longestRetryWait
		if isStillRunning(err) {
			// The answer to an earlier try is still to come. So this isn't a failure
			// that counts, and it is worth waiting for as long as there is time.
			pause, longestPause = cmp.Or(retryAfter, client.retryDelay), client.operationTimeout
			if operationContext.Err() != nil {
				err = operationContext.Err()
			}
		} else {
			attempts++
			wait *= 2
		}
		// Asking again before the server wants to be asked would be no use.
		if !temporary || !operation.repeatable || attempts == maximumAttempts || operationContext.Err() != nil ||
			retryAfter > longestPause {
			return describeFailure(ctx, err, inDoubt)
		}
		if err := sleep(operationContext, pause); err != nil {
			return describeFailure(ctx, err, inDoubt)
		}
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
	request.Header.Set("User-Agent", userAgent)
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
	answer, err := io.ReadAll(io.LimitReader(response.Body, client.maximumResponseBytes+1))
	if err != nil {
		return nil, &transportError{cause: err}
	}
	if int64(len(answer)) > client.maximumResponseBytes {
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
		Error json.RawMessage `json:"error"`
	}
	// An answer that can't be read is reported when it is decoded.
	if json.Unmarshal(answer, &refused) != nil || refused.Error == nil || string(refused.Error) == "null" {
		return nil
	}
	var refusal struct {
		Message           string          `json:"message"`
		Reason            string          `json:"reason"`
		RetryAfterSeconds json.RawMessage `json:"retry_after_seconds"`
	}
	// It is a refusal whatever it looks like. What can't be read is only left out.
	if json.Unmarshal(refused.Error, &refusal.Message) != nil {
		_ = json.Unmarshal(refused.Error, &refusal)
	}
	return &RefusalError{
		Message:    cmp.Or(tidyMessage(refusal.Message), "URnetwork refused the request without saying why"),
		Reason:     refusal.Reason,
		RetryAfter: secondsToWait(strings.Trim(string(refusal.RetryAfterSeconds), `"`)),
	}
}

// secondsToWait reads how many seconds the server asks to wait. An unreadable
// number counts as none, because what it comes with matters more.
func secondsToWait(sent string) time.Duration {
	seconds, _ := strconv.ParseFloat(sent, 64)
	if math.IsNaN(seconds) {
		return 0
	}
	return time.Duration(min(max(seconds, 0), longestRetryAfter.Seconds()) * float64(time.Second))
}

// retryAfterIn reads the header that says how long to wait, which has a number of
// seconds or a date.
func retryAfterIn(header http.Header) time.Duration {
	sent := header.Get("Retry-After")
	date, err := http.ParseTime(sent)
	if err != nil {
		return secondsToWait(sent)
	}
	now, err := http.ParseTime(header.Get("Date")) // because this computer's clock can be wrong
	if err != nil {
		now = time.Now()
	}
	return min(max(date.Sub(now), 0), longestRetryAfter)
}

func newStatusError(response *http.Response, body []byte) *StatusError {
	statusError := &StatusError{StatusCode: response.StatusCode, RetryAfter: retryAfterIn(response.Header)}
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
		}
		return statusError.RetryAfter, isStillRunning(err)
	}
	var transport *transportError
	return 0, errors.As(err, &transport)
}

// codeStillRunning is how URnetwork answers a repeated request while it still works
// on the first one.
const codeStillRunning = "idempotency_in_progress"

func isStillRunning(err error) bool {
	var statusError *StatusError
	return errors.As(err, &statusError) && statusError.StatusCode == http.StatusConflict && statusError.Code == codeStillRunning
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
