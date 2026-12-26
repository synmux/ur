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
}

func (refusal *RefusalError) Error() string { return refusal.Message }

// StatusError is an HTTP failure.
type StatusError struct {
	StatusCode int
	Code       string
	Message    string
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
// callers see.
func describeFailure(callerContext context.Context, err error, sent bool) error {
	if callerContext.Err() != nil {
		err = callerContext.Err()
	} else if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("URnetwork took too long to answer")
	}
	var statusError *StatusError
	if errors.As(err, &statusError) {
		if statusError.StatusCode == http.StatusUnauthorized {
			return ErrSignInRejected
		}
		if !leavesDoubt(statusError) {
			return err
		}
	}
	if sent {
		return &UnknownOutcomeError{Cause: err}
	}
	return err
}

// leavesDoubt reports whether the server may have acted before it failed.
func leavesDoubt(statusError *StatusError) bool {
	return statusError.StatusCode >= http.StatusInternalServerError || statusError.StatusCode == http.StatusConflict
}
