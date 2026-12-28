package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// ErrSignInRejected means that URnetwork did not accept the token.
var ErrSignInRejected = errors.New("URnetwork didn't accept your sign-in")

// RefusalError is a request that URnetwork understood and turned down. Its
// message is written for people.
type RefusalError struct {
	Message string
	// Reason names the rule behind the refusal, where URnetwork has a name for it.
	Reason string
	// RetryAfter is how long to wait before trying again. It is zero when
	// waiting wouldn't help, or when URnetwork doesn't say.
	RetryAfter time.Duration
}

func (refusal *RefusalError) Error() string { return refusal.Message }

// reasonHostedProxiesNeedPro is the reason of a refusal to make a hosted proxy
// for an account without a Pro plan.
const reasonHostedProxiesNeedPro = "proxy_pro_required"

// HostedProxiesNeedPro reports whether URnetwork refused because hosted proxies
// aren't part of the account's plan.
func (refusal *RefusalError) HostedProxiesNeedPro() bool {
	return refusal.Reason == reasonHostedProxiesNeedPro
}

// StatusError is an HTTP failure.
type StatusError struct {
	StatusCode int
	Code       string
	Message    string
	// RetryAfter is how long URnetwork asks to wait before trying again. It is zero
	// when it doesn't say.
	RetryAfter time.Duration
}

func (statusError *StatusError) Error() string {
	if statusError.Message == "" {
		return fmt.Sprintf("URnetwork answered with an error (HTTP %d)", statusError.StatusCode)
	}
	return fmt.Sprintf("URnetwork answered with an error (HTTP %d): %s", statusError.StatusCode, statusError.Message)
}

// UnknownOutcomeError is a request that reached URnetwork without a clear
// answer, so a change it asked for may or may not have been made.
type UnknownOutcomeError struct {
	Cause error
}

func (unknown *UnknownOutcomeError) Error() string { return unknown.Cause.Error() }

// Unwrap returns the failure that left the outcome in doubt.
func (unknown *UnknownOutcomeError) Unwrap() error { return unknown.Cause }

// transportError is a request that failed before a whole answer arrived.
type transportError struct {
	cause error
}

func (transport *transportError) Error() string {
	cause := transport.cause
	// url.Error repeats the method and address, which says nothing to a person.
	var urlError *url.Error
	if errors.As(cause, &urlError) {
		if urlError.Timeout() {
			return "URnetwork took too long to answer"
		}
		cause = urlError.Err
	}
	return fmt.Sprintf("couldn't reach URnetwork: %v", cause)
}

func (transport *transportError) Unwrap() error { return transport.cause }

// describeFailure turns the last failure of an operation into the error that
// callers see. When any attempt left the outcome in doubt, the error says so.
func describeFailure(callerContext context.Context, err error, inDoubt bool) error {
	var statusError *StatusError
	switch {
	case callerContext.Err() != nil:
		err = callerContext.Err()
	case errors.Is(err, context.DeadlineExceeded):
		err = errors.New("URnetwork took too long to answer")
	case errors.As(err, &statusError) && statusError.StatusCode == http.StatusUnauthorized:
		err = ErrSignInRejected
	}
	return withDoubt(err, inDoubt)
}

// withDoubt marks an error after which a change may have been made anyway. The
// API normally answers a repeated request like the first one, but not when it
// couldn't keep that answer, so even a refusal can leave doubt.
func withDoubt(err error, inDoubt bool) error {
	if inDoubt {
		return &UnknownOutcomeError{Cause: err}
	}
	return err
}

// leavesDoubt reports whether the server may have acted on a request that
// failed. A request that never left did nothing. Neither did one that the
// server turned down before starting on it.
func leavesDoubt(err error, sent bool) bool {
	var statusError *StatusError
	if errors.As(err, &statusError) {
		return statusError.StatusCode >= http.StatusInternalServerError || statusError.StatusCode == http.StatusConflict
	}
	return err != nil && sent
}
