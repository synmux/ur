package cli_test

import (
	"net/http"
	"testing"

	"github.com/synmux/ur/internal/api/apitest"
)

func TestErrorsSayWhenToTryAgain(test *testing.T) {
	fixture := newSignedInFixture(test)
	for want, fault := range map[string]apitest.Fault{
		"Error: No more data. Try again in 30 seconds.\n": {Refusal: "No more data.", RetryAfter: 29.5},
		"Error: No more data.\n":                          {Refusal: "No more data."},
		"Error: Too many. Please try again later.\n":      {Refusal: "Too many. Please try again later.", RetryAfter: 30},
		"Error: URnetwork answered with an error (HTTP 429): Slow down. Try again in 5 minutes.\n": {
			Status: http.StatusTooManyRequests, Body: "Slow down.", RetryAfter: 300,
		},
	} {
		fixture.server.Fail(apitest.PathBalance, fault)
		if _, stderr, exitCode := fixture.run("account"); exitCode != 1 || stderr != want {
			test.Errorf("exit %d, stderr = %q, want %q", exitCode, stderr, want)
		}
	}
}
