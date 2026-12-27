package cli_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/tunnel/tunneltest"
)

const longestMuxWait = 10 * time.Second

// sharedBuffer is a buffer that can be read while a command writes to it.
type sharedBuffer struct {
	mutex    sync.Mutex
	contents bytes.Buffer
}

func (buffer *sharedBuffer) Write(contents []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.contents.Write(contents)
}

func (buffer *sharedBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.contents.String()
}

// runningMux is a `ur mux` that a test talks to.
type runningMux struct {
	fixture *fixture
	network *tunneltest.Network
	stdout  sharedBuffer
	stderr  sharedBuffer
	keys    *io.PipeWriter
	// screen is what the display showed before its latest change.
	screen  atomic.Value
	stop    context.CancelFunc
	ended   chan int
	hasQuit bool
}

// startMux runs `ur mux` and waits until it listens.
func startMux(fixture *fixture, network *tunneltest.Network, arguments ...string) *runningMux {
	fixture.test.Helper()
	ctx, stop := context.WithCancel(context.Background())
	started := &runningMux{fixture: fixture, network: network, stop: stop, ended: make(chan int, 1)}
	app := *fixture.app
	var keys *io.PipeReader
	keys, started.keys = io.Pipe()
	app.Stdin, app.Stdout, app.Stderr = keys, &started.stdout, &started.stderr
	started.screen.Store("")
	app.ScreenOptions = []tea.ProgramOption{
		tea.WithWindowSize(120, 40),
		// The output has only the differences between one picture and the next.
		tea.WithFilter(func(model tea.Model, message tea.Msg) tea.Msg {
			started.screen.Store(ansi.Strip(model.View().Content))
			return message
		}),
	}
	go func() {
		started.ended <- app.Run(ctx, append([]string{"mux"}, arguments...))
		_ = keys.Close()
	}()
	fixture.test.Cleanup(func() { started.expectEnd(0) })
	started.eventually("the URL", func() bool {
		select {
		case exitCode := <-started.ended:
			started.hasQuit = true
			fixture.test.Fatalf("ur mux %q exited with %d: %s", arguments, exitCode, started.stderr.String())
		default:
		}
		return strings.HasSuffix(started.stdout.String(), "\n")
	})
	return started
}

func (running *runningMux) eventually(what string, happened func() bool) {
	running.fixture.test.Helper()
	for deadline := time.Now().Add(longestMuxWait); !happened(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			running.fixture.test.Fatalf("no sign of %s\nstdout: %s\nstderr: %q", what, running.stdout.String(), running.stderr.String())
		}
	}
}

// waitForScreen waits until the display shows a text.
func (running *runningMux) waitForScreen(wanted string) {
	running.fixture.test.Helper()
	running.eventually(fmt.Sprintf("%q on the display", wanted), func() bool {
		return strings.Contains(running.screen.Load().(string), wanted)
	})
}

func (running *runningMux) press(key string) {
	running.fixture.test.Helper()
	if _, err := io.WriteString(running.keys, key); err != nil {
		running.fixture.test.Fatalf("pressing %q: %v", key, err)
	}
}

// expectEnd stops `ur mux`, unless it has already ended.
func (running *runningMux) expectEnd(want int) {
	running.fixture.test.Helper()
	running.stop()
	if running.hasQuit {
		return
	}
	running.hasQuit = true
	select {
	case exitCode := <-running.ended:
		if exitCode != want {
			running.fixture.test.Errorf("ur mux exited with %d, want %d: %s", exitCode, want, running.stderr.String())
		}
	case <-time.After(longestMuxWait):
		running.fixture.test.Error("ur mux didn't stop")
	}
}

func (running *runningMux) localURL() *url.URL {
	running.fixture.test.Helper()
	address, err := url.Parse(strings.TrimSpace(running.stdout.String()))
	if err != nil {
		running.fixture.test.Fatal(err)
	}
	return address
}

// get fetches a page through `ur mux`, over a new connection.
func (running *runningMux) get(address string) (string, error) {
	running.fixture.test.Helper()
	client := &http.Client{
		Timeout: longestMuxWait,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(running.localURL()),
			TLSClientConfig:   &tls.Config{RootCAs: running.network.RootCAs(), MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
	}
	response, err := client.Get(address)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	page, err := io.ReadAll(response.Body)
	return string(page), err
}

func (running *runningMux) mustGet(address string) {
	running.fixture.test.Helper()
	if page, err := running.get(address); err != nil || page != "the page" {
		running.fixture.test.Fatalf("got %q, %v\nstderr: %s", page, err, running.stderr.String())
	}
}

// isThrough reports whether a connection went through a proxy, with the token
// where the user's own network can't see it, as far as that is possible.
func isThrough(reached tunneltest.Tunnel, record api.ProxyRecord) bool {
	token := record.Access.Token
	if reached.Authorization == "" {
		return reached.User == token // SOCKS has no other way
	}
	credentials := base64.StdEncoding.EncodeToString([]byte(token + ":"))
	return reached.Authorization == "Basic "+credentials && !strings.Contains(strings.ToLower(reached.Proxy), strings.ToLower(token))
}

// usedProxies returns the sorted names of the proxies that connections went
// through.
func (running *runningMux) usedProxies() []string {
	var names []string
	for _, reached := range running.network.Tunnels() {
		for _, record := range running.fixture.server.Proxies() {
			if isThrough(reached, record) {
				names = append(names, record.DeviceName)
			}
		}
	}
	slices.Sort(names)
	return names
}

func (fixture *fixture) proxyIDs() []string {
	var identifiers []string
	for _, record := range fixture.server.Proxies() {
		identifiers = append(identifiers, record.ClientID)
	}
	return identifiers
}

// freePort returns a port that was free a moment ago. Another program may take
// it, and then `ur mux` uses the next one.
func freePort(test *testing.T) string {
	test.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

func TestMuxTakesTurnsBetweenPlaces(test *testing.T) {
	for kind, options := range map[string]struct {
		arguments []string
		scheme    string
		note      string
	}{
		"SOCKS": {nil, "socks5h", "The connection to URnetwork isn't encrypted, so your own network can see which websites you visit. With --http, it is encrypted.\n"},
		"HTTP":  {[]string{"--http"}, "http", ""},
	} {
		test.Run(kind, func(test *testing.T) {
			fixture, network := newFetchFixture(test)
			fixture.server.AddProxy("mine", "ur: Germany", time.Now().Add(-day))
			// Berlin is there twice, and gets one proxy.
			arguments := append([]string{"--port", freePort(test), "-l", `germany, "berlin, germany" ,,`, "--locations=berlin,best"}, options.arguments...)
			want := []string{"mine", "ur-mux-germany", "ur-mux-berlin", "ur-mux-best-available"}

			running := startMux(fixture, network, arguments...)
			for range 6 {
				running.mustGet("https://site.example")
			}
			if names := fixture.proxyNames(); !slices.Equal(names, want) {
				test.Errorf("the account has %q, want %q", names, want)
			}
			used := running.usedProxies()
			if want := []string{
				"ur-mux-berlin", "ur-mux-berlin", "ur-mux-best-available", "ur-mux-best-available", "ur-mux-germany", "ur-mux-germany",
			}; !slices.Equal(used, want) {
				test.Errorf("the connections went through %q, want %q", used, want)
			}
			address := running.localURL()
			if address.Scheme != options.scheme || address.Hostname() != "127.0.0.1" || running.stdout.String() != address.String()+"\n" {
				test.Errorf("stdout = %q", running.stdout.String())
			}
			running.expectEnd(0)
			report := kind + " proxy listening on port " + address.Port() + " of this computer"
			places := "Locations: Germany; Berlin, State of Berlin, Germany; Best available, usually the United States.\n" + options.note + "Press Ctrl-C to stop.\n"
			stderr := running.stderr.String()
			if !strings.HasPrefix(stderr, "Created the proxy \"ur-mux-germany\", which `ur mux` will use again the next time.\n") ||
				!strings.Contains(stderr, report) || !strings.Contains(stderr, places) || !strings.Contains(stderr, "Stopped after 6 connections, with ") {
				test.Errorf("stderr = %q", stderr)
			}

			before := fixture.proxyIDs()
			running = startMux(fixture, network, arguments...)
			running.mustGet("https://site.example")
			running.expectEnd(0)
			if after := fixture.proxyIDs(); !slices.Equal(after, before) || strings.Contains(running.stderr.String(), "Created") {
				test.Errorf("the second time, the proxies changed from %q to %q", before, after)
			}

			startMux(fixture, network, append(arguments, "--fresh")...).expectEnd(0)
			after := fixture.proxyIDs()
			if names := fixture.proxyNames(); !slices.Equal(names, want) || after[0] != before[0] {
				test.Errorf("with --fresh, the account has %q, want %q", names, want)
			}
			for _, old := range before[1:] {
				if slices.Contains(after, old) {
					test.Errorf("--fresh kept the proxy %q of %q", old, before)
				}
			}
		})
	}
}

func TestMuxUsesTheNextFreePort(test *testing.T) {
	fixture, network := newFetchFixture(test)
	for arguments, lowest := range map[string]int{"--http": 6880, "": 6800} {
		running := startMux(fixture, network, strings.Fields(arguments)...)
		if port, err := strconv.Atoi(running.localURL().Port()); err != nil || port < lowest || port > lowest+50 {
			test.Errorf("with %q, the port is %d, %v, want %d or a bit more", arguments, port, err, lowest)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	taken := listener.Addr().(*net.TCPAddr).Port
	running := startMux(fixture, network, "--port", strconv.Itoa(taken))
	running.mustGet("https://site.example")
	running.expectEnd(0)
	if want := fmt.Sprintf(" of this computer, because port %d is taken.\n", taken); !strings.Contains(running.stderr.String(), want) {
		test.Errorf("stderr = %q, want %q", running.stderr.String(), want)
	}
}

func TestSeveralMuxesHaveTheirOwnProxies(test *testing.T) {
	fixture, network := newFetchFixture(test)
	first := startMux(fixture, network, "--port", freePort(test))
	second := startMux(fixture, network, "--port", freePort(test))
	third := startMux(fixture, network, "--port", freePort(test))
	first.expectEnd(0)
	fourth := startMux(fixture, network, "--port", freePort(test), "--fresh")
	for _, running := range []*runningMux{second, third, fourth} {
		running.mustGet("https://site.example")
	}
	names := fixture.proxyNames()
	if want := []string{"ur-mux-2-best-available", "ur-mux-3-best-available", "ur-mux-best-available"}; !slices.Equal(names, want) {
		test.Errorf("the proxies are %q, want %q", names, want)
	}
}

func TestMuxExplainsWhatIsWrong(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	for _, wrong := range []struct {
		want      string
		arguments []string
	}{
		{"Ur doesn't know what to do with \"japan\". Give the places as one list, such as `ur mux --locations \"germany, new york\"`.",
			[]string{"--locations", "germany,", "japan"}},
		{"--locations is empty.", []string{"--locations", " , "}},
		{"A quote in --locations has no end.", []string{"--locations", `germany,"new york`}},
		{"--port must be a number from 1 to 65535.", []string{"--port", "0"}},
		{"--port must be a number from 1 to 65535.", []string{"--port", "65536"}},
		{"URnetwork has nowhere called \"atlantis\" right now.", []string{"--locations", "germany,atlantis"}},
		{"\"georgia\" is more than one place. Choose one of \"Georgia\" or \"Georgia, United States\". " +
			"Put double quotes around a name that has a comma in it, such as --locations 'japan,\"atlanta, georgia\"'.",
			[]string{"--locations", "atlanta,georgia"}},
	} {
		fixture.mustFail(wrong.want, append([]string{"mux"}, wrong.arguments...)...)
	}
	if names := fixture.proxyNames(); len(names) != 0 {
		test.Errorf("commands that failed made the proxies %q", names)
	}
}

func TestMuxWithoutSOCKSInThePlan(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.server.WithoutSOCKS()
	fixture.mustFail("Your plan doesn't include SOCKS. Use `ur mux --http`, which works with every plan.", "mux", "--locations", "germany,berlin")
	if names := fixture.proxyNames(); !slices.Equal(names, []string{"ur-mux-germany"}) {
		test.Errorf("made %q before it noticed, want only the first proxy", names)
	}
	startMux(fixture, network, "--http", "--port", freePort(test), "--locations", "germany").mustGet("https://site.example")
	if made := len(fixture.server.Requests(apitest.PathCreateProxy)); made != 1 {
		test.Errorf("made %d proxies, want the first one to be used again", made)
	}
}

func TestMuxWaitsWhenItMakesTooManyProxies(test *testing.T) {
	fixture, network := newFetchFixture(test)
	tooMany := apitest.Fault{Refusal: "Your plan allows 5 new proxies a minute.", RetryAfter: 0.01}
	fixture.server.Fail(apitest.PathCreateProxy, tooMany, tooMany)
	running := startMux(fixture, network, "--port", freePort(test))
	running.expectEnd(0)
	want := strings.Repeat("URnetwork limits how many proxies you can make in a minute. Trying again in 1 second.\n", 2) + "Created the proxy "
	if stderr := running.stderr.String(); !strings.HasPrefix(stderr, want) {
		test.Errorf("stderr = %q, want %q first", stderr, want)
	}

	fixture.server.Fail(apitest.PathCreateProxy, tooMany, tooMany, tooMany, tooMany)
	fixture.mustFail("Couldn't create the proxy \"ur-mux-germany\": Your plan allows 5 new proxies a minute.", "mux", "--locations", "germany")
	tooMany.RetryAfter = 3600
	fixture.server.Fail(apitest.PathCreateProxy, tooMany)
	fixture.mustFail("Couldn't create the proxy \"ur-mux-germany\": Your plan allows 5 new proxies a minute.", "mux", "--locations", "germany")
}

func TestStoppingMuxBeforeItListens(test *testing.T) {
	fixture, network := newFetchFixture(test)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture.server.Before(apitest.PathListProxies, cancel)
	if exitCode := fixture.app.Run(ctx, []string{"mux", "--port", freePort(test)}); exitCode != 130 || fixture.stderr.String() != "Cancelled.\n" {
		test.Errorf("exit %d, stderr = %q", exitCode, fixture.stderr.String())
	}
	if len(network.Tunnels()) != 0 || fixture.stdout.String() != "" {
		test.Errorf("stdout = %q", fixture.stdout.String())
	}
}

func TestMuxPrintsFailures(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.Refuse("down.example:443", http.StatusBadGateway, "dial tcp: connection refused")
	network.Refuse("gone.example:443", http.StatusBadGateway, "Proxy device does not exist.")
	running := startMux(fixture, network, "--http", "--port", freePort(test), "--locations", "germany")
	for range 3 {
		if page, err := running.get("https://down.example"); err == nil {
			test.Errorf("got %q from a website that is down", page)
		}
	}
	running.eventually("the failure", func() bool { return strings.Contains(running.stderr.String(), "down.example") })
	if page, err := running.get("https://gone.example"); err == nil {
		test.Errorf("got %q through a proxy that is gone", page)
	}
	running.eventually("the place that is out of use", func() bool {
		return strings.Contains(running.stderr.String(), "  Germany: the proxy doesn't exist any more\n") &&
			strings.Contains(running.stderr.String(), "  none of the locations has a working proxy\n") &&
			strings.Contains(running.stderr.String(), "\nGermany is out of use. The proxy doesn't exist any more. Start `ur mux` again to make a new one.\n")
	})
	running.expectEnd(0)
	if count := strings.Count(running.stderr.String(), "  Germany: down.example:443 refused the connection"); count != 1 {
		test.Errorf("the same failure was printed %d times: %s", count, running.stderr.String())
	}
}

func TestMuxPrintsAFailureJustBeforeTheEnd(test *testing.T) {
	fixture, network := newFetchFixture(test)
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany")
	running.failOnce()
	running.expectEnd(0)
	if want := "  Germany: URnetwork couldn't reach missing.example:443."; !strings.Contains(running.stderr.String(), want) {
		test.Errorf("stderr = %q, want %q", running.stderr.String(), want)
	}
}

func TestMuxNoticesAProxyThatWasRemoved(test *testing.T) {
	fixture, network := newFetchFixture(test)
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany,berlin")
	fixture.mustRun("proxy", "remove", "ur-mux-germany", "--yes")
	// URnetwork's SOCKS proxy gives this answer for a proxy that is gone too.
	for range 2 {
		if page, err := running.get("https://missing.example"); err == nil {
			test.Errorf("got %q from a website that doesn't exist", page)
		}
	}
	running.eventually("the place that is out of use", func() bool {
		return strings.Contains(running.stderr.String(), "\nGermany is out of use. Somebody removed its proxy. Start `ur mux` again to make a new one.\n")
	})
	for range 3 {
		running.mustGet("https://site.example")
	}
	running.expectEnd(0)
	if strings.Contains(running.stderr.String(), "Berlin, State of Berlin, Germany is out of use") {
		test.Errorf("a proxy that is still there went out of use: %s", running.stderr.String())
	}
}

func TestFreshRemovesTheProxiesOfOtherPlaces(test *testing.T) {
	fixture, network := newFetchFixture(test)
	for name, note := range map[string]string{
		"mine": "ur: Japan", "ur-fetch-japan": "ur fetch: Japan", "ur-mux-2-japan": "ur mux 2: Japan", "ur-mux-japan": "ur mux: Japan",
	} {
		fixture.server.AddProxy(name, note, time.Now().Add(-day))
	}
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany", "--fresh")
	names := fixture.proxyNames()
	slices.Sort(names)
	if want := []string{"mine", "ur-fetch-japan", "ur-mux-2-japan", "ur-mux-germany"}; !slices.Equal(names, want) {
		test.Errorf("the account has %q, want %q", names, want)
	}
	// A plan can have room for only one proxy.
	if want := "Removed the old proxy \"ur-mux-japan\".\nCreated the proxy \"ur-mux-germany\""; !strings.Contains(running.stderr.String(), want) {
		test.Errorf("stderr = %q, want %q", running.stderr.String(), want)
	}
}

func TestMuxPrefersTheNewestProxy(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.server.AddProxy("newer", "ur mux: Germany", time.Now().Add(-time.Hour))
	fixture.server.AddProxy("older", "ur mux: Germany", time.Now().Add(-day))
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany")
	running.mustGet("https://site.example")
	if used := running.usedProxies(); !slices.Equal(used, []string{"newer"}) {
		test.Errorf("the connection went through %q", used)
	}
}

func TestMuxStaysWithItsAccount(test *testing.T) {
	fixture, network := newFetchFixture(test)
	var elapsed atomic.Int64
	fixture.app.Now = func() time.Time { return time.Now().Add(time.Duration(elapsed.Load())) }
	first := fixture.savedToken()
	renewed := apitest.Token(time.Now().Add(60 * day))
	other := apitest.TokenFor("other-network", time.Now().Add(60*day))
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany")
	fixture.mustRun("proxy", "remove", "ur-mux-germany", "--yes")

	// The user signs in to another account. Much later, the first sign-in gets old.
	fixture.saveToken(other)
	fixture.server.RenewWith(first, renewed)
	elapsed.Store(int64(20 * day))
	if page, err := running.get("https://missing.example"); err == nil {
		test.Errorf("got %q from a website that doesn't exist", page)
	}
	running.eventually("the place that is out of use", func() bool { return strings.Contains(running.stderr.String(), "Germany is out of use.") })
	requests := fixture.server.Requests(apitest.PathListProxies)
	if used := requests[len(requests)-1].Header.Get("Authorization"); used != "Bearer "+renewed {
		test.Errorf("ur mux asked for the proxies with %q, want its own sign-in, renewed", used)
	}
	if fixture.savedToken() != other {
		test.Error("ur mux replaced the sign-in to the other account")
	}
}

// startMuxWithClock runs `ur mux` with its display, and with a clock that is ahead
// by what elapsed holds.
func startMuxWithClock(test *testing.T, elapsed *atomic.Int64) *runningMux {
	test.Helper()
	fixture, network := newFetchFixture(test)
	fixture.app.Interactive = true
	fixture.app.Now = func() time.Time { return time.Now().Add(time.Duration(elapsed.Load())) }
	running := startMux(fixture, network, "--port", freePort(test), "--locations", "germany")
	running.waitForScreen("SOCKS proxy listening on port ")
	return running
}

// failOnce has a website fail, which makes `ur mux` look at the account's proxies.
func (running *runningMux) failOnce() {
	running.fixture.test.Helper()
	if page, err := running.get("https://missing.example"); err == nil {
		running.fixture.test.Errorf("got %q from a website that doesn't exist", page)
	}
}

// holdNext holds back the answer to the next request to a path. It returns
// whether there is one, and a function that lets it go.
func (running *runningMux) holdNext(path string) (isHeld func() bool, release func()) {
	var requests atomic.Int64
	released := make(chan struct{})
	release = sync.OnceFunc(func() { close(released) })
	running.fixture.test.Cleanup(release)
	running.fixture.server.After(path, func() {
		if requests.Add(1) == 1 {
			<-released
		}
	})
	return func() bool { return requests.Load() > 0 }, release
}

func TestMuxAsksAgainAfterAnOutdatedList(test *testing.T) {
	var elapsed atomic.Int64
	running := startMuxWithClock(test, &elapsed)
	isHeld, release := running.holdNext(apitest.PathListProxies)
	running.failOnce()
	running.eventually("a request for the proxies", isHeld)
	running.press("n")
	running.waitForScreen("The proxies are new since ")
	asked := len(running.fixture.server.Requests(apitest.PathListProxies))
	elapsed.Store(int64(time.Minute))
	release()
	running.eventually("another request for the proxies", func() bool {
		return len(running.fixture.server.Requests(apitest.PathListProxies)) > asked
	})
	running.mustGet("https://site.example") // the new proxy is still in use
}

func TestMuxRenewsItsSignInOnce(test *testing.T) {
	var elapsed atomic.Int64
	running := startMuxWithClock(test, &elapsed)
	running.fixture.server.RenewWith(running.fixture.savedToken(), apitest.Token(time.Now().Add(60*day)))
	isHeld, release := running.holdNext(apitest.PathRenew)
	elapsed.Store(int64(20 * day))
	running.failOnce()
	running.eventually("a renewal", isHeld)
	running.press("n")
	running.waitForScreen("Making new proxies")
	time.Sleep(100 * time.Millisecond) // for a second renewal, which mustn't come
	release()
	running.waitForScreen("The proxies are new since ")
	if count := len(running.fixture.server.Requests(apitest.PathRenew)); count != 1 {
		test.Errorf("ur mux renewed its sign-in %d times", count)
	}
}

func TestMuxScreenMakesNewProxies(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.app.Interactive = true
	network.AddServer("server.example:993", "ready ", func(connection net.Conn) { _, _ = io.Copy(io.Discard, connection) })
	running := startMux(fixture, network, "--http", "--port", freePort(test), "--locations", "germany,berlin")
	running.waitForScreen("HTTP proxy listening on port ")
	running.mustGet("https://site.example")

	// A long connection doesn't survive its proxy.
	connection, err := net.Dial("tcp", running.localURL().Host)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	_ = connection.SetDeadline(time.Now().Add(longestMuxWait))
	_, _ = io.WriteString(connection, "CONNECT server.example:993 HTTP/1.1\r\nHost: server.example:993\r\n\r\n")
	greeting := make([]byte, 4096)
	for received := ""; !strings.HasSuffix(received, "ready "); {
		count, err := connection.Read(greeting)
		if err != nil {
			test.Fatalf("got %q, %v", received, err)
		}
		received += string(greeting[:count])
	}

	before := fixture.proxyIDs()
	running.press("n")
	if _, err := io.ReadAll(connection); err != nil && !strings.Contains(err.Error(), "reset") {
		test.Errorf("the old connection ended with %v", err)
	}
	isReplaced := func() bool {
		after := fixture.proxyIDs()
		return len(after) == 2 && !slices.ContainsFunc(after, func(identifier string) bool { return slices.Contains(before, identifier) })
	}
	running.eventually("two new proxies", isReplaced)
	running.mustGet("https://site.example")
	names := fixture.proxyNames()
	slices.Sort(names)
	if want := []string{"ur-mux-berlin", "ur-mux-germany"}; !slices.Equal(names, want) {
		test.Errorf("the new proxies are %q, want %q", names, want)
	}

	running.waitForScreen("The proxies are new since")

	// When the old proxies can't be removed, they stay in use.
	before = fixture.proxyIDs()
	refusal := apitest.Fault{Refusal: "Not today."}
	fixture.server.Fail(apitest.PathRemoveProxy, refusal, refusal)
	running.press("n")
	running.waitForScreen("Some proxies are still the old ones. Couldn't remove the old proxy \"ur-mux-germany\": Not today. Press n")
	running.mustGet("https://site.example")
	if after := fixture.proxyIDs(); !slices.Equal(after, before) {
		test.Errorf("the proxies changed from %q to %q", before, after)
	}

	// When it goes wrong later, another press repairs it.
	fixture.server.Fail(apitest.PathCreateProxy, refusal, refusal)
	running.press("n")
	running.waitForScreen("A location is out of use.")
	if page, err := running.get("https://site.example"); err == nil || len(fixture.proxyIDs()) != 0 {
		test.Errorf("got %q without a proxy, and the account has %q", page, fixture.proxyNames())
	}
	running.press("N")
	running.eventually("two proxies again", func() bool { return len(fixture.proxyIDs()) == 2 })
	running.mustGet("https://site.example")

	running.press("q")
	select {
	case exitCode := <-running.ended:
		running.hasQuit = true
		if stderr := running.stderr.String(); exitCode != 0 || !strings.Contains(stderr, "Stopped after ") {
			test.Errorf("exit %d, stderr = %q", exitCode, stderr)
		}
	case <-time.After(longestMuxWait):
		test.Error("q didn't stop ur mux")
	}
}
