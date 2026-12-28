package check_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/synmux/ur/internal/check"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// dialerFunc is a dialer that is only a function.
type dialerFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (dial dialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return dial(ctx, network, address)
}

// takes returns a dialer whose connections take the given times, one after the other. A
// connection that takes no time fails.
func takes(times ...time.Duration) (dialer websites.Dialer, dialled *atomic.Int32) {
	dialled = &atomic.Int32{}
	return dialerFunc(func(context.Context, string, string) (net.Conn, error) {
		took := times[dialled.Add(1)-1]
		if took == 0 {
			return nil, errors.New("somebody pulled the plug")
		}
		time.Sleep(took)
		connection, _ := net.Pipe()
		return connection, nil
	}), dialled
}

// waits is a dialer that never gets an answer.
var waits = dialerFunc(func(ctx context.Context, _, _ string) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
})

func parse(test *testing.T, read func(string) (check.Target, error), typed string) check.Target {
	test.Helper()
	target, err := read(typed)
	if err != nil {
		test.Fatal(err)
	}
	return target
}

func TestTargets(test *testing.T) {
	for typed, want := range map[string][2]string{
		"example.com/page":                 {"https://example.com/page", "example.com"},
		" http://example.com:8080 ":        {"http://example.com:8080", "example.com"},
		"https://somebody:secret@site.com": {"https://somebody:xxxxx@site.com", "site.com"},
	} {
		target := parse(test, check.ParsePage, typed)
		if target.String() != want[0] || target.Host() != want[1] || target.Kind() != check.Web {
			test.Errorf("%q is %s at %s, a %s, want %q", typed, target, target.Host(), target.Kind(), want)
		}
	}
	for typed, wantHost := range map[string]string{"example.com:5432": "example.com", " [2606:4700::1111]:443 ": "2606:4700::1111"} {
		target := parse(test, check.ParseTCP, typed)
		if target.String() != strings.TrimSpace(typed) || target.Host() != wantHost || target.Kind() != check.TCP {
			test.Errorf("%q is %s at %s, a %s", typed, target, target.Host(), target.Kind())
		}
	}
}

func TestWrongTargets(test *testing.T) {
	const needsPort = "--tcp needs a host and a port, such as `ur check --tcp example.com:5432`"
	for typed, want := range map[string]string{
		"":                 "the address is empty",
		"ftp://site.com":   "ur can't check ftp: addresses, only https:// and http:// ones. To see whether something else can be reached, use --tcp",
		"http://localhost": `"localhost" is on this computer or your own network`,
		"site.com:25":      "ur doesn't connect to port 25",
	} {
		if _, err := check.ParsePage(typed); err == nil || !strings.HasPrefix(err.Error(), want) {
			test.Errorf("the page %q gave %v, want %q", typed, err, want)
		}
	}
	for typed, want := range map[string]string{
		"": needsPort, "site.com": needsPort, "site.com:": needsPort, ":443": needsPort, "https://site.com:443": needsPort, "2606:4700::1111": needsPort,
		"site.com:0":       "0 isn't a port",
		"site.com:https":   "https isn't a port",
		"site.com:25":      "ur doesn't connect to port 25",
		"192.168.1.1:5432": `"192.168.1.1" is on this computer or your own network`,
	} {
		if _, err := check.ParseTCP(typed); err == nil || !strings.HasPrefix(err.Error(), want) {
			test.Errorf("the host and port %q gave %v, want %q", typed, err, want)
		}
	}
}

func TestTheFirstTryIsNotTimed(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		dialer, dialled := takes(3*time.Second, 300*time.Millisecond, 700*time.Millisecond, 310*time.Millisecond)
		report, err := check.Run(test.Context(), parse(test, check.ParseTCP, "site.example:5432"), dialer)
		if err != nil || report.Outcome() != check.Works || report.Problem() != nil || dialled.Load() != check.Tries {
			test.Fatalf("report = %+v, %v, after %d connections", report, err, dialled.Load())
		}
		typical := report.Typical()
		if typical.Connect != 310*time.Millisecond || typical.Answer != 0 || typical.StatusCode != 0 || typical.Host != "site.example" {
			test.Errorf("the typical try is %+v", typical)
		}
	})
}

func TestASingleFailureProvesNothing(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		dialer, _ := takes(0, 200*time.Millisecond, 100*time.Millisecond, 300*time.Millisecond)
		report, err := check.Run(test.Context(), parse(test, check.ParseTCP, "site.example:5432"), dialer)
		if err != nil || report.Outcome() != check.Works || report.Failures() != 1 || len(report.Tries) != check.Tries {
			test.Errorf("report = %+v, %v", report, err)
		}
		if typical := report.Typical(); typical.Connect != 200*time.Millisecond {
			test.Errorf("the typical try is %+v", typical)
		}
	})
}

func TestATargetThatDoesNotAnswer(test *testing.T) {
	const blocked = "no answer within 20 seconds, but URnetwork blocks most ports below 1024"
	for address, want := range map[string]string{
		"site.example:5432": "no answer within 20 seconds",
		"site.example:443":  "no answer within 20 seconds",
		"site.example:22":   blocked,
	} {
		synctest.Test(test, func(test *testing.T) {
			started := time.Now()
			report, err := check.Run(test.Context(), parse(test, check.ParseTCP, address), waits)
			if err != nil || report.Outcome() != check.Unreachable || len(report.Tries) != 2 || time.Since(started) != 40*time.Second {
				test.Fatalf("%s: report = %+v, %v, after %s", address, report, err, time.Since(started))
			}
			if problem := report.Problem(); !errors.Is(problem, check.ErrNoAnswer) || problem.Error() != want {
				test.Errorf("%s: the problem is %v, want %q", address, problem, want)
			}
		})
	}
}

func TestACancelledCheck(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		// A deadline of the caller isn't the fault of the target.
		ctx, cancel := context.WithTimeout(test.Context(), time.Second)
		defer cancel()
		report, err := check.Run(ctx, parse(test, check.ParsePage, "site.example"), waits)
		if !errors.Is(err, context.DeadlineExceeded) || len(report.Tries) != 0 {
			test.Errorf("report = %+v, %v", report, err)
		}
	})
}

// site answers each request with the next of some statuses.
func site(statuses ...int) http.HandlerFunc {
	asked := &atomic.Int32{}
	return func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(statuses[int(asked.Add(1)-1)%len(statuses)])
	}
}

func TestWebsites(test *testing.T) {
	network := websitetest.New(test)
	network.AddSite("good.example", site(http.StatusOK))
	network.AddSite("empty.example", site(http.StatusNoContent))
	network.AddSite("missing.example", site(http.StatusNotFound))
	network.AddSite("moody.example", site(http.StatusOK, http.StatusOK, http.StatusBadGateway, http.StatusOK))
	network.AddSite("old.example", func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, "https://good.example/", http.StatusMovedPermanently)
	})
	network.Refuse("shut.example:443")
	dialer := dialerFunc(func(ctx context.Context, kind, address string) (net.Conn, error) {
		return network.Dial(ctx, "somebody", kind, address)
	})
	for name, want := range map[string]struct {
		outcome      check.Outcome
		statusCode   int
		wrongAnswers int
		host         string
		connections  int
	}{
		"good.example":    {check.Works, http.StatusOK, 0, "good.example", 4},
		"empty.example":   {check.Works, http.StatusNoContent, 0, "empty.example", 4},
		"missing.example": {check.WrongAnswer, http.StatusNotFound, 4, "missing.example", 4},
		"moody.example":   {check.WrongAnswer, http.StatusBadGateway, 1, "moody.example", 4},
		"old.example":     {check.Works, http.StatusOK, 0, "good.example", 8},
		"shut.example":    {check.Unreachable, 0, 0, "", 2},
	} {
		before := len(network.Connections())
		report, err := check.Run(test.Context(), parse(test, check.ParsePage, name), dialer, fetch.WithRootCAs(network.RootCAs()))
		typical := report.Typical()
		if err != nil || report.Outcome() != want.outcome || typical.StatusCode != want.statusCode ||
			report.WrongAnswers() != want.wrongAnswers || typical.Host != want.host {
			test.Errorf("%s: report = %+v, %v, want %+v", name, report, err, want)
		}
		// Every try has a connection of its own, or the times would mean nothing.
		if made := len(network.Connections()) - before; made != want.connections {
			test.Errorf("%s: %d connections, want %d", name, made, want.connections)
		}
		if hasAnswer := want.statusCode != 0; hasAnswer && (typical.Connect <= 0 || typical.Answer <= typical.Connect) {
			test.Errorf("%s: the times are %s and %s", name, typical.Connect, typical.Answer)
		}
	}
}

func TestReports(test *testing.T) {
	broken := errors.New("broken")
	good := func(answer time.Duration) check.Try { return check.Try{Answer: answer, StatusCode: http.StatusOK} }
	for name, wanted := range map[string]struct {
		report  check.Report
		outcome check.Outcome
		problem error
		answer  time.Duration
	}{
		"nobody was there":          {check.Report{Obstacle: broken}, check.Unchecked, broken, 0},
		"nobody was there any more": {check.Report{Obstacle: broken, Tries: []check.Try{{Problem: check.ErrNoAnswer}}}, check.Unchecked, broken, 0},
		"the last problem counts":   {check.Report{Tries: []check.Try{{Problem: check.ErrNoAnswer}, {Problem: broken}}}, check.Unreachable, broken, 0},
		"only the first one worked": {check.Report{Tries: []check.Try{good(9), {Problem: broken}, {Problem: broken}}}, check.Works, nil, 9},
		"two in the middle":         {check.Report{Tries: []check.Try{good(9), good(4), {Problem: broken}, good(2)}}, check.Works, nil, 3},
	} {
		if got := wanted.report; got.Outcome() != wanted.outcome || !errors.Is(got.Problem(), wanted.problem) || got.Typical().Answer != wanted.answer {
			test.Errorf("%s: %s, %v, %d, want %s, %v, %d", name, got.Outcome(), got.Problem(), got.Typical().Answer, wanted.outcome, wanted.problem, wanted.answer)
		}
	}
}
