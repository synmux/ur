package check_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/synmux/ur/internal/check"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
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
	for _, wanted := range []struct {
		read  func(string) (check.Target, error)
		kind  check.Kind
		typed string
		want  string
	}{
		{check.ParsePage, check.Web, "example.com/page", "https://example.com/page"},
		{check.ParsePage, check.Web, " http://example.com:8080 ", "http://example.com:8080"},
		{check.ParsePage, check.Web, "https://somebody:secret@site.com", "https://somebody:xxxxx@site.com"},
		{check.ParseTCP, check.TCP, "example.com:5432", "example.com:5432"},
		{check.ParseTCP, check.TCP, " [2606:4700::1111]:443 ", "[2606:4700::1111]:443"},
		{check.ParsePing, check.Ping, " example.com ", "example.com"},
		{check.ParsePing, check.Ping, "1.1.1.1", "1.1.1.1"},
		{check.ParsePing, check.Ping, "::ffff:1.1.1.1", "1.1.1.1"},
		{check.ParsePing, check.Ping, "[::ffff:1.1.1.1]", "1.1.1.1"},
		// Names in other scripts look the way that somebody typed them.
		{check.ParsePage, check.Web, "münchen.de", "https://münchen.de"},
		{check.ParsePage, check.Web, "https://somebody:secret@münchen.de:8080/ä", "https://somebody:xxxxx@münchen.de:8080/%C3%A4"},
		{check.ParsePage, check.Web, "xn--mnchen-3ya.de", "https://xn--mnchen-3ya.de"},
		{check.ParsePage, check.Web, "https://m%C3%BCnchen.de", "https://xn--mnchen-3ya.de"},
	} {
		if target := parse(test, wanted.read, wanted.typed); target.String() != wanted.want || target.Kind() != wanted.kind {
			test.Errorf("%q is %s, a %s, want %+v", wanted.typed, target, target.Kind(), wanted)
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
	const needsName = "--ping needs only a name or an IP address, such as `ur check --ping example.com`"
	for typed, want := range map[string]string{
		"": needsName, "https://site.com": needsName, "site.com:443": needsName, "site.com/page": needsName,
		"[2606:4700::1111]:443": needsName, "[site.com]": needsName,
		"2606:4700::1111":    "ur can only ping IPv4 addresses",
		"[2606:4700::1111]":  "ur can only ping IPv4 addresses",
		"::ffff:192.168.1.1": `"192.168.1.1" is on this computer or your own network`,
		"127.0.0.1":          `"127.0.0.1" is on this computer or your own network`,
	} {
		if _, err := check.ParsePing(typed); err == nil || !strings.HasPrefix(err.Error(), want) {
			test.Errorf("the name %q gave %v, want %q", typed, err, want)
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
		if typical.Connect != 310*time.Millisecond || typical.Answer != 0 || typical.StatusCode != 0 || typical.RedirectedTo != "" {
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
	const (
		silent  = "no answer within 20 seconds"
		blocked = "no answer within 20 seconds, but URnetwork blocks most ports below 1024"
	)
	for address, want := range map[string]string{
		"site.example:5432": silent, "site.example:443": silent, "site.example:22": blocked,
		"https://site.example": silent, "http://site.example": silent, "http://site.example:8080": silent, "http://site.example:443": silent,
		"http://site.example:81": blocked, "https://site.example:22/page": blocked,
	} {
		read := check.ParseTCP
		if strings.Contains(address, "://") {
			read = check.ParsePage
		}
		synctest.Test(test, func(test *testing.T) {
			started := time.Now()
			report, err := check.Run(test.Context(), parse(test, read, address), waits)
			if err != nil || report.Outcome() != check.Unreachable || len(report.Tries) != 2 || time.Since(started) != 40*time.Second {
				test.Fatalf("%s: report = %+v, %v, after %s", address, report, err, time.Since(started))
			}
			if problem := report.Problem(); !errors.Is(problem, check.ErrNoAnswer) || problem.Error() != want {
				test.Errorf("%s: the problem is %v, want %q", address, problem, want)
			}
		})
	}
}

// Then, somebody did let the port through, and it is the website that is slow.
func TestAWebsiteThatConnectsAndDoesNotAnswer(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		connects := dialerFunc(func(context.Context, string, string) (net.Conn, error) {
			time.Sleep(time.Second)
			near, far := net.Pipe()
			go func() { _, _ = io.Copy(io.Discard, far) }()
			return near, nil
		})
		report, err := check.Run(test.Context(), parse(test, check.ParsePage, "http://site.example:81"), connects)
		if problem := report.Problem(); err != nil || problem == nil || problem.Error() != "no answer within 20 seconds" {
			test.Errorf("the problem is %v, %v", problem, err)
		}
		if typical := report.Typical(); typical.Connect != time.Second {
			test.Errorf("connecting usually took %s", typical.Connect)
		}
	})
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
	network.AddSite("xn--mnchen-3ya.example", site(http.StatusOK))
	network.AddSite("shy.example", func(response http.ResponseWriter, request *http.Request) {
		if _, err := request.Cookie("visited"); err != nil {
			http.SetCookie(response, &http.Cookie{Name: "visited", Value: "yes"})
			http.Redirect(response, request, "/", http.StatusFound)
		}
	})
	network.AddSite("lookalike.example", func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, "https://münchen.example/", http.StatusFound)
	})
	network.Refuse("shut.example:443")
	dialer := dialerFunc(func(ctx context.Context, kind, address string) (net.Conn, error) {
		return network.Dial(ctx, "somebody", kind, address)
	})
	for name, want := range map[string]struct {
		outcome      check.Outcome
		statusCode   int
		wrongAnswers int
		redirectedTo string
		connections  int
	}{
		"good.example":    {check.Works, http.StatusOK, 0, "", 4},
		"empty.example":   {check.Works, http.StatusNoContent, 0, "", 4},
		"missing.example": {check.WrongAnswer, http.StatusNotFound, 4, "", 4},
		"moody.example":   {check.WrongAnswer, http.StatusBadGateway, 1, "", 4},
		"old.example":     {check.Works, http.StatusOK, 0, "https://good.example/", 8},
		"shut.example":    {check.Unreachable, 0, 0, "", 2},
		// The address has changed in none of these but the last one.
		"münchen.example":      {check.Works, http.StatusOK, 0, "", 4},
		"MÜNCHEN.example":      {check.Works, http.StatusOK, 0, "", 4},
		"good.example:":        {check.Works, http.StatusOK, 0, "", 4},
		"https://shy.example/": {check.Works, http.StatusOK, 0, "", 4}, // which wants its cookie back
		"lookalike.example":    {check.Works, http.StatusOK, 0, "https://xn--mnchen-3ya.example/", 8},
	} {
		before := len(network.Connections())
		report, err := check.Run(test.Context(), parse(test, check.ParsePage, name), dialer, fetch.WithRootCAs(network.RootCAs()))
		typical := report.Typical()
		if err != nil || report.Outcome() != want.outcome || typical.StatusCode != want.statusCode ||
			report.WrongAnswers() != want.wrongAnswers || typical.RedirectedTo != want.redirectedTo {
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
	bad := check.Try{Answer: 1, StatusCode: http.StatusNotFound}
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
		"only the first one worked": {check.Report{Tries: []check.Try{good(9), {Problem: broken}, {Problem: broken}}}, check.Unsteady, nil, 9},
		"two wrong and two lost":    {check.Report{Tries: []check.Try{bad, {Problem: broken}, bad, {Problem: broken}}}, check.WrongAnswer, nil, 1},
		"connected each time":       {check.Report{Tries: []check.Try{{Connect: 3, Problem: broken}, {Connect: 5, Problem: broken}}}, check.Unreachable, broken, 0},
		"two in the middle":         {check.Report{HasLookup: true, Tries: []check.Try{good(9), good(4), {Problem: broken}, good(2)}}, check.Works, nil, 3},
		"the first and last were lost": {
			check.Report{HasLookup: true, Tries: []check.Try{{Problem: broken}, good(9), good(4), {Problem: broken}}}, check.Unsteady, nil, 4,
		},
		"nobody was there after a while": {
			check.Report{HasLookup: true, Obstacle: check.ErrNoAnswer, Tries: []check.Try{good(9), good(4), {Problem: broken}, {Problem: broken}}},
			check.Unchecked, check.ErrNoAnswer, 4,
		},
		"without a lookup": {check.Report{Tries: []check.Try{good(1), good(4), good(2), good(6)}}, check.Works, nil, 3},
	} {
		if got := wanted.report; got.Outcome() != wanted.outcome || !errors.Is(got.Problem(), wanted.problem) || got.Typical().Answer != wanted.answer {
			test.Errorf("%s: %s, %v, %d, want %s, %v, %d", name, got.Outcome(), got.Problem(), got.Typical().Answer, wanted.outcome, wanted.problem, wanted.answer)
		}
	}
	// How long it took to connect is still of use when there was no answer after that.
	silent := check.Report{Tries: []check.Try{{Problem: broken}, {Connect: 3, Problem: broken}, {Connect: 5, Problem: broken}}}
	if typical := silent.Typical(); typical.Connect != 4 || !errors.Is(typical.Problem, broken) {
		test.Errorf("the typical try without an answer is %+v", typical)
	}
	// The first connection takes longer then, too.
	silent = check.Report{HasLookup: true, Tries: []check.Try{{Connect: 30, Problem: broken}, {Connect: 5, Problem: broken}}}
	if typical := silent.Typical(); typical.Connect != 5 {
		test.Errorf("connecting usually took %d", typical.Connect)
	}
	// So does the first one that worked.
	silent = check.Report{HasLookup: true, Tries: []check.Try{{Problem: broken}, {Connect: 30, Problem: broken}, {Connect: 5, Problem: broken}}}
	if typical := silent.Typical(); typical.Connect != 5 {
		test.Errorf("connecting usually took %d after a lost one", typical.Connect)
	}
}

func TestRunPings(test *testing.T) {
	const delay = 3 * time.Millisecond
	reached := netip.MustParseAddr(websitetest.NamedUDPServerIP)
	for name, wanted := range map[string]struct {
		target   string
		rules    exittest.Pings
		outcome  check.Outcome
		failures int
		problem  string
	}{
		"answers":      {"site.example", exittest.Pings{}, check.Works, 0, ""},
		"loses one":    {"site.example", exittest.Pings{Lost: []uint16{2}}, check.Works, 1, ""},
		"loses two":    {"site.example", exittest.Pings{Lost: []uint16{0, 2}}, check.Unsteady, 2, ""},
		"is silent":    {"site.example", exittest.Pings{Silent: []netip.Addr{reached}}, check.Unreachable, 4, "no answer within 3 seconds"},
		"has no way":   {"site.example", exittest.Pings{PeopleWithout: 1000}, check.Unchecked, 0, "nobody there carries pings at the moment"},
		"has no name":  {"nobody.example", exittest.Pings{}, check.Unreachable, 1, "there's nothing called \"nobody.example\" on the Internet, or it has no IPv4 address, which pings need. Check the address"},
		"is a machine": {"93.184.215.14", exittest.Pings{}, check.Works, 0, ""},
	} {
		network := websitetest.New(test)
		network.AddUDPServer("site.example:443", func(datagram []byte) []byte { return datagram })
		device := exittest.NewDevice(network, "Iceland")
		device.Join(1)
		wanted.rules.Delay = delay
		pinger := exit.NewPinger(exittest.NewPingDevice(wanted.rules), exittest.QuickPingPace)
		report, err := check.RunPings(test.Context(), parse(test, check.ParsePing, wanted.target), exit.New(device, time.Now), pinger)
		if err != nil || report.Outcome() != wanted.outcome || report.Failures() != wanted.failures {
			test.Errorf("%s: report = %+v, %v, want %+v", name, report, err, wanted)
		}
		if problem := report.Problem(); (problem == nil) != (wanted.problem == "") || problem != nil && problem.Error() != wanted.problem {
			test.Errorf("%s: the problem is %v, want %q", name, problem, wanted.problem)
		}
		if typical := report.Typical(); wanted.outcome == check.Works && (typical.Answer < delay || typical.Connect != 0) {
			test.Errorf("%s: the typical try is %+v", name, typical)
		}
	}
}

func TestCancelledPings(test *testing.T) {
	network := websitetest.New(test)
	network.Ignore("silent.example:443")
	device := exittest.NewDevice(network, "Iceland")
	device.Join(1)
	pinger := exit.NewPinger(exittest.NewPingDevice(exittest.Pings{}), exit.UsualPingPace)
	for _, typed := range []string{"silent.example", "93.184.215.14"} { // during the lookup, and after it
		ctx, cancel := context.WithTimeout(test.Context(), 10*time.Millisecond)
		report, err := check.RunPings(ctx, parse(test, check.ParsePing, typed), exit.New(device, time.Now), pinger)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || len(report.Tries) != 0 {
			test.Errorf("%s: report = %+v, %v", typed, report, err)
		}
	}
}
