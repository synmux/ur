package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

// quick is far longer than anything that a test expects to happen at once, and far
// shorter than the limits that it would run into otherwise.
const quick = 3 * time.Second

func leavesDoubt(err error) bool {
	var unknown *api.UnknownOutcomeError
	return errors.As(err, &unknown)
}

// newHandlerAndClient returns a client for a server that does what a test wants.
func newHandlerAndClient(test *testing.T, handler http.HandlerFunc) *api.Client {
	test.Helper()
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)
	client, err := api.New(server.URL, goodToken, api.WithRetryDelay(time.Millisecond))
	if err != nil {
		test.Fatal(err)
	}
	return client
}

func TestACreationThatIsStillRunning(test *testing.T) {
	server, client := newServerAndClient(test)
	// The two lost answers and the last one are as many as ur puts up with.
	server.Fail(apitest.PathCreateDevice, apitest.Fault{Drop: true, AfterActing: true})
	server.StillRunning(apitest.PathCreateDevice, 6, 0)
	server.Fail(apitest.PathCreateDevice, apitest.Fault{Drop: true})
	server.StillRunning(apitest.PathCreateDevice, 6, 0)
	device, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"})
	if err != nil {
		test.Fatal(err)
	}
	if made := server.Devices(); len(made) != 1 || made[0].ClientID != device.ClientID {
		test.Errorf("the account has %+v, want only the device that was returned", made)
	}
}

func TestACreationThatNeverEnds(test *testing.T) {
	server, client := newServerAndClient(test)
	client.SetOperationTimeout(200 * time.Millisecond)
	server.StillRunning(apitest.PathCreateDevice, 100_000, 0)
	started := time.Now()
	_, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"})
	if !leavesDoubt(err) || !strings.Contains(err.Error(), "took too long") {
		test.Errorf("the error is %v, want doubt after too long", err)
	}
	if waited := time.Since(started); waited < 200*time.Millisecond || waited > quick {
		test.Errorf("ur gave up after %v, want the time limit of the operation", waited)
	}
}

func TestWaitsAsLongAsTheServerAsks(test *testing.T) {
	for name, fault := range map[string]apitest.Fault{
		"still running": {Status: http.StatusConflict, Body: `{"error":"Still running.","code":"idempotency_in_progress"}`, RetryAfter: 1},
		"busy":          {Status: http.StatusServiceUnavailable, Body: "Busy.", RetryAfter: 1},
	} {
		test.Run(name, func(test *testing.T) {
			test.Parallel()
			server, client := newServerAndClient(test)
			server.Fail(apitest.PathCreateDevice, fault)
			started := time.Now()
			if _, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"}); err != nil {
				test.Fatal(err)
			}
			if waited := time.Since(started); waited < time.Second || waited > time.Second+quick {
				test.Errorf("ur tried again after %v, want 1 second", waited)
			}
		})
	}
}

func TestDoesNotAskAgainTooEarly(test *testing.T) {
	const date = "Mon, 28 Dec 2026 12:00:00 GMT"
	for name, testCase := range map[string]struct {
		status int
		body   string
		header http.Header
		want   time.Duration
	}{
		"seconds":       {status: 503, header: http.Header{"Retry-After": {"30"}}, want: 30 * time.Second},
		"a date":        {status: 503, header: http.Header{"Retry-After": {"Mon, 28 Dec 2026 12:02:00 GMT"}, "Date": {date}}, want: 2 * time.Minute},
		"a year":        {status: 503, header: http.Header{"Retry-After": {"Tue, 28 Dec 2027 12:00:00 GMT"}, "Date": {date}}, want: 24 * time.Hour},
		"absurd":        {status: 503, header: http.Header{"Retry-After": {"99999999999999999999"}}, want: 24 * time.Hour},
		"never retried": {status: 429, header: http.Header{"Retry-After": {"7"}}, want: 7 * time.Second},
		"a creation that is still running": {
			status: 409, body: `{"error":"Still running.","code":"idempotency_in_progress"}`,
			header: http.Header{"Retry-After": {"120"}}, want: 2 * time.Minute,
		},
	} {
		test.Run(name, func(test *testing.T) {
			server, client := newServerAndClient(test)
			fault := apitest.Fault{Status: testCase.status, Body: testCase.body, Header: testCase.header}
			server.Fail(apitest.PathCreateDevice, fault)
			started := time.Now()
			_, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"})
			var statusError *api.StatusError
			if !errors.As(err, &statusError) || statusError.StatusCode != testCase.status || statusError.RetryAfter != testCase.want {
				test.Errorf("the error is %#v, want HTTP %d with a wait of %v", err, testCase.status, testCase.want)
			}
			if sent := len(server.Requests(apitest.PathCreateDevice)); sent != 1 || time.Since(started) > quick {
				test.Errorf("sent %d requests in %v, want one and no wait", sent, time.Since(started))
			}
		})
	}
}

func TestWaitsThatMeanNothing(test *testing.T) {
	const date = "Mon, 28 Dec 2026 12:00:00 GMT"
	for _, sent := range []string{"", "0", "-5", "soon", "NaN", "Mon, 28 Dec 2026 11:00:00 GMT"} {
		server, client := newServerAndClient(test)
		server.Fail(apitest.PathListProxies, apitest.Fault{
			Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {sent}, "Date": {date}},
		})
		_, err := client.ListProxies(context.Background())
		var statusError *api.StatusError
		if !errors.As(err, &statusError) || statusError.RetryAfter != 0 {
			test.Errorf("Retry-After: %q gives %#v, want no wait", sent, err)
		}
	}
	// This date is only over for a server whose clock is right.
	server, client := newServerAndClient(test)
	inAnHour := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	server.Fail(apitest.PathListProxies, apitest.Fault{
		Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {inAnHour}, "Date": {"no date"}},
	})
	_, err := client.ListProxies(context.Background())
	var statusError *api.StatusError
	if !errors.As(err, &statusError) || statusError.RetryAfter < 59*time.Minute || statusError.RetryAfter > time.Hour {
		test.Errorf("a date in an hour gives %#v", err)
	}
}

func TestCancellingIsQuick(test *testing.T) {
	// A server only notices that a client is gone once it has read the request.
	hang := func(request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		<-request.Context().Done()
	}
	for name, handler := range map[string]http.HandlerFunc{
		"between two tries": func(response http.ResponseWriter, _ *http.Request) {
			response.Header().Set("Retry-After", "5")
			http.Error(response, "Busy.", http.StatusServiceUnavailable)
		},
		"while an earlier try is running": func(response http.ResponseWriter, _ *http.Request) {
			response.Header().Set("Retry-After", "30")
			http.Error(response, `{"error":"Still running.","code":"idempotency_in_progress"}`, http.StatusConflict)
		},
		"before the answer": func(_ http.ResponseWriter, request *http.Request) { hang(request) },
		"during the answer": func(response http.ResponseWriter, request *http.Request) {
			_, _ = io.WriteString(response, `{"client_id":`)
			_ = http.NewResponseController(response).Flush()
			hang(request)
		},
	} {
		test.Run(name, func(test *testing.T) {
			client := newHandlerAndClient(test, handler)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := time.Now() // before the timer starts, or its 100 ms can look like less
			time.AfterFunc(100*time.Millisecond, cancel)
			_, err := client.CreateDevice(ctx, api.NewDevice{Name: "ur mux"})
			if !errors.Is(err, context.Canceled) || !leavesDoubt(err) {
				test.Errorf("the error is %v, want context.Canceled with doubt", err)
			}
			if waited := time.Since(started); waited < 100*time.Millisecond || waited > quick {
				test.Errorf("ur stopped after %v, want it at once", waited)
			}
		})
	}
}

func TestTimeLimits(test *testing.T) {
	const short, long = 100 * time.Millisecond, time.Minute
	for name, testCase := range map[string]struct {
		attempt, operation time.Duration
		isSlowBody         bool
		requests           int
	}{
		"for one try":                     {attempt: short, operation: long, requests: 3},
		"for one try, during the answer":  {attempt: short, operation: long, isSlowBody: true, requests: 3},
		"for the operation":               {attempt: long, operation: short, requests: 1},
		"for the operation, in an answer": {attempt: long, operation: short, isSlowBody: true, requests: 1},
	} {
		test.Run(name, func(test *testing.T) {
			arrived := make(chan struct{}, 10)
			client := newHandlerAndClient(test, func(response http.ResponseWriter, request *http.Request) {
				arrived <- struct{}{}
				if testCase.isSlowBody {
					_, _ = io.WriteString(response, `{"clients":[`)
					_ = http.NewResponseController(response).Flush()
				}
				<-request.Context().Done()
			})
			client.SetAttemptTimeout(testCase.attempt)
			client.SetOperationTimeout(testCase.operation)
			started := time.Now()
			_, err := client.ListProxies(context.Background())
			if err == nil || !strings.Contains(err.Error(), "URnetwork took too long to answer") {
				test.Errorf("the error is %v, want that it took too long", err)
			}
			if waited := time.Since(started); waited < short || waited > quick {
				test.Errorf("ur gave up after %v, want about %v", waited, short)
			}
			if len(arrived) != testCase.requests {
				test.Errorf("sent %d requests, want %d", len(arrived), testCase.requests)
			}
		})
	}
}

func TestLongestAnswer(test *testing.T) {
	const answer = `{"clients":[]}`
	for limit, isTooLong := range map[int64]bool{int64(len(answer)): false, int64(len(answer)) - 1: true} {
		requests := 0
		client := newHandlerAndClient(test, func(response http.ResponseWriter, _ *http.Request) {
			requests++
			_, _ = io.WriteString(response, answer)
		})
		client.SetMaximumResponseBytes(limit)
		_, err := client.ListProxies(context.Background())
		if isTooLong != (err != nil && strings.Contains(err.Error(), "too large to read")) || (!isTooLong && err != nil) {
			test.Errorf("with a limit of %d bytes: %v", limit, err)
		}
		if requests != 1 {
			test.Errorf("sent %d requests, want 1", requests)
		}
	}
}
