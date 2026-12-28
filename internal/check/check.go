// Package check finds out through URnetwork whether something on the Internet
// answers, and how quickly.
package check

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/websites"
)

const (
	// Tries is how often Run tries a target that answers.
	Tries = 4
	// enoughFailures is how many tries have to fail before that counts, and Run gives up
	// then. A single one can be the fault of the person who carried it.
	enoughFailures = 2
	// longestTry is how long a target gets to answer.
	longestTry = 20 * time.Second
)

// ErrNoAnswer is the failure of a target that took too long.
var ErrNoAnswer = fmt.Errorf("no answer within %d seconds", int(longestTry.Seconds()))

// Try is one attempt to reach a target.
type Try struct {
	// Connect is how long the first connection took, which is about one trip there
	// and back. It can include looking up the name. A ping has none.
	Connect time.Duration
	// Answer is the time from the start until the answer began, with every redirect.
	// It is zero for a kind of target that only connects.
	Answer time.Duration
	// StatusCode is what a website answered with.
	StatusCode int
	// RedirectedTo is the address that answered, if it isn't the one of the target.
	RedirectedTo string
	// Problem is why there was no answer.
	Problem error
}

// Run tries a page or a port several times, each time over a new connection. The first try can
// take longer than the others, because the name isn't known yet. The only error is
// that of the context.
func Run(ctx context.Context, target Target, through websites.Dialer, options ...fetch.Option) (Report, error) {
	report := Report{HasLookup: true}
	for len(report.Tries) < Tries && report.Failures() < enoughFailures {
		limited, cancel := context.WithTimeout(ctx, longestTry)
		try := tryOnce(limited, target, through, options)
		cancel()
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if errors.Is(try.Problem, context.DeadlineExceeded) {
			try.Problem = ErrNoAnswer
			// A connection to a website means that somebody let the port through.
			if target.port != 0 && try.Connect == 0 && websites.IsOftenBlocked(target.port) {
				try.Problem = fmt.Errorf("%w, but URnetwork blocks most ports below 1024", ErrNoAnswer)
			}
		}
		report.Tries = append(report.Tries, try)
	}
	return report, nil
}

func tryOnce(ctx context.Context, target Target, through websites.Dialer, options []fetch.Option) Try {
	dialer := &timedDialer{dialer: through}
	if target.kind == TCP {
		connection, err := dialer.DialContext(ctx, "tcp", target.address)
		if err != nil {
			return Try{Problem: err}
		}
		_ = connection.Close()
		return Try{Connect: dialer.firstConnect()}
	}
	fetcher := fetch.New(dialer, options...)
	defer fetcher.Close()
	started := time.Now()
	page, err := fetcher.Get(ctx, target.page)
	if err != nil {
		// There can have been a connection, such as when the certificate is wrong.
		return Try{Connect: dialer.firstConnect(), Problem: err}
	}
	try := Try{Connect: dialer.firstConnect(), Answer: time.Since(started), StatusCode: page.StatusCode}
	_ = page.Body.Close()
	if page.Address != target.String() {
		try.RedirectedTo = page.Address
	}
	return try
}
