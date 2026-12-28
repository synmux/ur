package cli_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/settings"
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
	fixture *linkedFixture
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
func startMux(fixture *linkedFixture, arguments ...string) *runningMux {
	fixture.test.Helper()
	ctx, stop := context.WithCancel(context.Background())
	started := &runningMux{fixture: fixture, stop: stop, ended: make(chan int, 1)}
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
			Proxy:           http.ProxyURL(running.localURL()),
			TLSClientConfig: &tls.Config{RootCAs: running.fixture.sites.RootCAs(), MinVersion: tls.VersionTLS12},
		},
	}
	defer client.CloseIdleConnections()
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

// expectOutput waits until `ur mux` has said something.
func (running *runningMux) expectOutput(wanted string) {
	running.fixture.test.Helper()
	running.eventually(fmt.Sprintf("%q", wanted), func() bool { return strings.Contains(running.stderr.String(), wanted) })
}

// usedPlaces returns the sorted names of the places that connections went through.
func (running *runningMux) usedPlaces() []string {
	var names []string
	for _, reached := range running.fixture.sites.Connections() {
		names = append(names, reached.User)
	}
	slices.Sort(names)
	return names
}

// failOnce has a website fail, which makes `ur mux` look for its device.
func (running *runningMux) failOnce() {
	running.fixture.test.Helper()
	if page, err := running.get("https://missing.example"); err == nil {
		running.fixture.test.Errorf("got %q from a website that doesn't exist", page)
	}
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
	}{
		"SOCKS": {nil, "socks5h"},
		"HTTP":  {[]string{"--http"}, "http"},
	} {
		test.Run(kind, func(test *testing.T) {
			fixture := newLinkedFixture(test)
			// Berlin is there twice, and gets one turn.
			running := startMux(fixture, append([]string{
				"--port", freePort(test), "-l", `germany, "berlin, germany" ,,`, "--locations=berlin,best",
			}, options.arguments...)...)
			for range 6 {
				running.mustGet("https://site.example")
			}
			const berlin = "Berlin, State of Berlin, Germany"
			if used, want := running.usedPlaces(), []string{berlin, berlin, "Best available", "Best available", "Germany", "Germany"}; !slices.Equal(used, want) {
				test.Errorf("the connections went through %q, want %q", used, want)
			}
			address := running.localURL()
			if address.Scheme != options.scheme || address.Hostname() != "127.0.0.1" || running.stdout.String() != address.String()+"\n" {
				test.Errorf("stdout = %q", running.stdout.String())
			}
			running.expectOutput("Best available is ready, in Iceland.\n")

			// The account has one device, and a part of it is in each place.
			added := fixture.server.Devices()
			if len(added) != 4 || added[0].Name != "ur mux" || added[0].ParentID != "" {
				test.Fatalf("the account has %+v", added)
			}
			var secrets []string
			for _, part := range added[1:] {
				secrets = append(secrets, part.Secret)
				if part.ParentID != added[0].ClientID {
					test.Errorf("%+v isn't a part of %+v", part, added[0])
				}
			}
			network := fixture.network(1)
			for _, opened := range network.Devices() {
				if !slices.Contains(secrets, opened.Secret) {
					test.Errorf("%s connected with %q, want one of %q", opened.Name, opened.Secret, secrets)
				}
			}
			running.expectEnd(0)
			fixture.expectDevices()
			if !network.IsClosed() {
				test.Error("the connections to URnetwork are still there")
			}
			for _, want := range []string{
				kind + " proxy listening on port " + address.Port() + " of this computer",
				"Locations: Germany; " + berlin + "; Best available, usually your own country.\nPress Ctrl-C to stop.\n",
				"Germany is ready.\n",
				"Stopped after 6 connections, with ",
			} {
				if stderr := running.stderr.String(); !strings.Contains(stderr, want) {
					test.Errorf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

func TestMuxUsesTheNextFreePort(test *testing.T) {
	fixture := newLinkedFixture(test)
	for arguments, lowest := range map[string]int{"--http": 6880, "": 6800} {
		running := startMux(fixture, strings.Fields(arguments)...)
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
	running := startMux(fixture, "--port", strconv.Itoa(taken))
	running.mustGet("https://site.example")
	running.expectEnd(0)
	if want := fmt.Sprintf(" of this computer, because port %d is taken.\n", taken); !strings.Contains(running.stderr.String(), want) {
		test.Errorf("stderr = %q, want %q", running.stderr.String(), want)
	}
}

func TestSeveralMuxesHaveTheirOwnDevices(test *testing.T) {
	fixture := newLinkedFixture(test)
	first := startMux(fixture, "--port", freePort(test))
	second := startMux(fixture, "--port", freePort(test))
	third := startMux(fixture, "--port", freePort(test))
	fixture.expectDevices("ur mux", "ur mux 2", "ur mux 3")
	first.expectEnd(0)
	fixture.expectDevices("ur mux 2", "ur mux 3")
	fourth := startMux(fixture, "--port", freePort(test))
	fixture.expectDevices("ur mux", "ur mux 2", "ur mux 3")
	for _, running := range []*runningMux{second, third, fourth} {
		running.mustGet("https://site.example")
	}
}

func TestMuxExplainsWhatIsWrong(test *testing.T) {
	fixture := newLinkedFixture(test)
	for _, wrong := range []struct {
		want      string
		arguments []string
	}{
		{"ur doesn't know what to do with \"japan\". Give the places as one list, such as `ur mux --locations \"germany, new york\"`.",
			[]string{"--locations", "germany,", "japan"}},
		{"--locations is empty.", []string{"--locations", " , "}},
		{"A quote in --locations has no end.", []string{"--locations", `germany,"new york`}},
		{"--port must be a number from 1 to 65535.", []string{"--port", "0"}},
		{"--port must be a number from 1 to 65535.", []string{"--port", "65536"}},
		{"URnetwork has nowhere called \"atlantis\" right now.", []string{"--locations", "germany,atlantis"}},
		{"\"georgia\" is more than one place. Choose one of \"Georgia, GE\" or \"Georgia, United States\". " +
			"Put double quotes around a name that has a comma in it, such as --locations 'japan,\"atlanta, georgia\"'.",
			[]string{"--locations", "atlanta,georgia"}},
	} {
		fixture.mustFail(wrong.want, append([]string{"mux"}, wrong.arguments...)...)
	}
	if added := len(fixture.server.Requests(apitest.PathCreateDevice)); added != 0 {
		test.Errorf("commands that failed added %d devices", added)
	}
}

func TestMuxOnTheFreePlan(test *testing.T) {
	fixture := newLinkedFixture(test)
	fixture.server.SetBalance("Free", 0, 0, 0)
	fixture.mustFail("More than one location needs URnetwork's Pro plan. ur connects once for each location, "+
		"and the Free plan is for 2 devices at a time. Choose one location, or see https://ur.io/products.", "mux", "--locations", "germany,berlin")
	fixture.expectDevices()
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany,germany")
	running.mustGet("https://site.example")
	running.expectEnd(0)

	fixture.server.Fail(apitest.PathBalance, apitest.Fault{Refusal: "Not today."})
	fixture.mustFail("Couldn't check your plan: Not today.", "mux", "--locations", "germany,berlin")

	// A server that doesn't say which plan it is can't tell whether somebody pays.
	fixture.server.SetBalance("", 0, 0, 0)
	startMux(fixture, "--port", freePort(test), "--locations", "germany,berlin").expectEnd(0)

	// An agent key may not read the plan, so ur can't tell for its account either.
	fixture.server.Fail(apitest.PathBalance, agentKeyRefusal)
	startMux(fixture, "--port", freePort(test), "--locations", "germany,berlin").expectEnd(0)
}

func TestMuxWaitsUntilSomebodyIsThere(test *testing.T) {
	fixture := newLinkedFixture(test)
	fixture.isEmpty = true
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany")
	got := make(chan error, 1)
	go func() {
		page, err := running.get("https://site.example")
		if err == nil && page != "the page" {
			err = fmt.Errorf("the page is %q", page)
		}
		got <- err
	}()
	select {
	case err := <-got:
		test.Fatalf("a page came from nowhere: %v", err)
	case <-time.After(400 * time.Millisecond): // more than one look at the places
	}
	fixture.network(1).Devices()[0].Join(1)
	if err := <-got; err != nil {
		test.Error(err)
	}
}

func TestMuxRemovesWhatTheLastOneLeft(test *testing.T) {
	fixture := newLinkedFixture(test)
	running := startMux(fixture, "--port", freePort(test))
	left := fixture.server.Devices()[0].ClientID
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	running.expectEnd(1)
	fixture.expectDevices("ur mux")
	want := "Error: Couldn't remove `ur mux` from your devices, so the next `ur mux` on this computer does that, " +
		"or URnetwork after about 30 days: Not today.\n"
	if stderr := running.stderr.String(); !strings.HasSuffix(stderr, want) {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}

	running = startMux(fixture, "--port", freePort(test))
	fixture.expectDevices("ur mux")
	if added := fixture.server.Devices()[0].ClientID; added == left {
		test.Error("the old device is still there")
	}
	running.expectEnd(0)
	fixture.expectDevices()
	if left, err := filepath.Glob(filepath.Join(fixture.settingsPath(), "*.device")); err != nil || len(left) != 0 {
		test.Errorf("ur left %q, %v", left, err)
	}
}

func TestMuxSaysThatItStoppedOnceItHas(test *testing.T) {
	fixture := newLinkedFixture(test)
	running := startMux(fixture, "--port", freePort(test))
	const farewell = "Stopped after 0 connections, with 0 B received and 0 B sent.\n"
	var isEarly atomic.Bool
	fixture.server.Before(apitest.PathRemoveDevice, func() { isEarly.Store(strings.Contains(running.stderr.String(), farewell)) })
	running.expectEnd(0)
	if isEarly.Load() {
		test.Error("ur said that it had stopped, and then removed its device")
	}
	if stderr := running.stderr.String(); !strings.HasSuffix(stderr, farewell) {
		test.Errorf("stderr = %q, want %q at the end", stderr, farewell)
	}
}

func TestMuxWithAStrangeRecord(test *testing.T) {
	fixture := newLinkedFixture(test)
	for contents, removals := range map[string]int{
		"":               1,
		"not an ID":      1,
		uuid.NewString(): 2, // which the account doesn't have
	} {
		before := len(fixture.server.Requests(apitest.PathRemoveDevice))
		if err := os.WriteFile(filepath.Join(fixture.settingsPath(), "mux-1.device"), []byte(contents), 0o600); err != nil {
			test.Fatal(err)
		}
		startMux(fixture, "--port", freePort(test)).expectEnd(0)
		if made := len(fixture.server.Requests(apitest.PathRemoveDevice)) - before; made != removals {
			test.Errorf("with %q, ur asked for %d removals, want %d", contents, made, removals)
		}
	}
}

func TestMuxWithoutASettingsFolder(test *testing.T) {
	fixture := newLinkedFixture(test)
	inTheWay := filepath.Join(test.TempDir(), "file")
	if err := os.WriteFile(inTheWay, nil, 0o600); err != nil {
		test.Fatal(err)
	}
	fixture.app.EnvironmentToken = fixture.savedToken()
	fixture.app.Settings = settings.NewDirectory(filepath.Join(inTheWay, "ur"))
	first := startMux(fixture, "--port", freePort(test))
	second := startMux(fixture, "--port", freePort(test))
	fixture.expectDevices("ur mux", "ur mux")
	first.mustGet("https://site.example")
	second.expectEnd(0)
	first.mustGet("https://site.example")
}

func TestMuxLeavesNothingBehindWhenItCannotStart(test *testing.T) {
	fixture := newLinkedFixture(test)
	var requests atomic.Int64
	fixture.server.Before(apitest.PathCreateDevice, func() {
		if requests.Add(1) == 2 { // a part
			fixture.server.Fail(apitest.PathCreateDevice, apitest.Fault{Refusal: "Not today."})
		}
	})
	fixture.mustFail("Couldn't connect to URnetwork: Not today.", "mux", "--locations", "germany")
	fixture.expectDevices()

	fixture.server.Fail(apitest.PathCreateDevice, apitest.Fault{Refusal: "You're using all 2 of your devices."})
	fixture.mustFail("Couldn't add `ur mux` to your devices: You're using all 2 of your devices.", "mux")
	fixture.server.Fail(apitest.PathCreateDevice, apitest.Fault{Status: http.StatusOK, Body: "{}"})
	fixture.mustFail("It isn't clear whether `ur mux` was added to your devices: URnetwork's answer has no device in it. Check with `ur devices`.", "mux")

	fixture.app.OpenNetwork = func(context.Context, string, string) (exit.Network, error) { return nil, errors.New("no luck") }
	fixture.mustFail("No luck.", "mux")
	fixture.expectDevices()
}

func TestStoppingMuxBeforeItListens(test *testing.T) {
	fixture := newLinkedFixture(test)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	fixture.server.Before(apitest.PathCreateDevice, func() {
		if requests.Add(1) == 2 {
			cancel()
		}
	})
	if exitCode := fixture.app.Run(ctx, []string{"mux", "--port", freePort(test)}); exitCode != 130 || fixture.stderr.String() != "Cancelled.\n" {
		test.Errorf("exit %d, stderr = %q", exitCode, fixture.stderr.String())
	}
	if fixture.stdout.String() != "" {
		test.Errorf("stdout = %q", fixture.stdout.String())
	}
	fixture.expectDevices()
}

func TestMuxPrintsFailures(test *testing.T) {
	fixture := newLinkedFixture(test)
	fixture.sites.Refuse("down.example:443")
	running := startMux(fixture, "--http", "--port", freePort(test), "--locations", "germany")
	for range 3 {
		if page, err := running.get("https://down.example"); err == nil {
			test.Errorf("got %q from a website that is down", page)
		}
	}
	running.expectOutput("  Germany: down.example:443 refused the connection")
	running.failOnce()
	running.expectEnd(0) // which prints what has just happened
	stderr := running.stderr.String()
	if want := "  Germany: there's nothing called \"missing.example\" on the Internet. Check the address\n"; !strings.Contains(stderr, want) {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}
	if count := strings.Count(stderr, "refused the connection"); count != 1 {
		test.Errorf("the same failure was printed %d times: %s", count, stderr)
	}
}

func TestMuxSaysWhichPlacesWork(test *testing.T) {
	fixture := newLinkedFixture(test)
	elapsed := fixture.setClock()
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany")
	running.expectOutput("Germany is ready.\n")
	germany := fixture.network(1).Devices()[0]

	germany.Leave(exit.ErrCutOff)
	time.Sleep(400 * time.Millisecond) // which is too short to mention
	elapsed.Add(int64(time.Minute))
	running.expectOutput("Germany is out of use. There is no way to URnetwork at the moment. Check your Internet connection.\n")
	if page, err := running.get("https://site.example"); err == nil {
		test.Errorf("got %q from nowhere", page)
	}
	running.expectOutput("  none of the locations works at the moment\n")

	germany.Join(1)
	running.eventually("a place that is back", func() bool { return strings.Count(running.stderr.String(), "Germany is ready.\n") == 2 })
	running.mustGet("https://site.example")
	germany.SetTrouble(exit.ErrNoData)
	running.expectOutput("Germany is ready, but connections may fail. Your account has no data left. Run `ur account` to see how much it has.\n")
	running.expectEnd(0)
	if stderr := running.stderr.String(); strings.Count(stderr, "Germany is") != 4 {
		test.Errorf("ur repeated itself: %s", stderr)
	}
}

func TestMuxNoticesThatItsDeviceWasRemoved(test *testing.T) {
	fixture := newLinkedFixture(test)
	elapsed := fixture.setClock()
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany")
	running.failOnce()
	running.eventually("a look at the devices", func() bool { return len(fixture.server.Requests(apitest.PathDevices)) == 1 })
	running.mustGet("https://site.example")

	fixture.server.RemoveDevice(fixture.server.Devices()[0].ClientID)
	running.failOnce()
	time.Sleep(600 * time.Millisecond) // for another look, which would be too early
	if asked := len(fixture.server.Requests(apitest.PathDevices)); asked != 1 {
		test.Errorf("ur asked for the devices %d times within 30 seconds", asked)
	}
	elapsed.Add(int64(time.Minute))
	running.expectOutput("Germany is out of use. Somebody removed `ur mux` from your devices. Start `ur mux` again to connect again.\n")
	if page, err := running.get("https://site.example"); err == nil {
		test.Errorf("got %q without a device", page)
	}
	running.eventually("the end of the connection", fixture.network(1).IsClosed)
	running.expectEnd(0)
	if removals := len(fixture.server.Requests(apitest.PathRemoveDevice)); removals != 0 {
		test.Errorf("ur tried to remove its device %d times, but it is gone", removals)
	}
}

func TestMuxStaysWithItsAccount(test *testing.T) {
	fixture := newLinkedFixture(test)
	elapsed := fixture.setClock()
	first := fixture.savedToken()
	renewed := apitest.Token(time.Now().Add(60 * day))
	other := apitest.TokenFor("other-network", time.Now().Add(60*day))
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany")

	// The user signs in to another account. Much later, the first sign-in gets old.
	fixture.saveToken(other)
	fixture.server.RenewWith(first, renewed)
	elapsed.Store(int64(20 * day))
	running.expectEnd(0)
	fixture.expectDevices()
	removals := fixture.server.Requests(apitest.PathRemoveDevice)
	if used := removals[len(removals)-1].Header.Get("Authorization"); used != "Bearer "+renewed {
		test.Errorf("ur mux removed its device with %q, want its own sign-in, renewed", used)
	}
	if fixture.savedToken() != other {
		test.Error("ur mux replaced the sign-in to the other account")
	}
}

// startMuxScreen runs `ur mux` with its display.
func startMuxScreen(fixture *linkedFixture, arguments ...string) *runningMux {
	fixture.test.Helper()
	fixture.test.Setenv("TERM", "xterm-256color")
	fixture.app.Interactive = true
	running := startMux(fixture, append([]string{"--port", freePort(fixture.test)}, arguments...)...)
	running.waitForScreen(" proxy listening on port ")
	return running
}

func TestMuxOnATerminalThatCannotDraw(test *testing.T) {
	fixture := newLinkedFixture(test)
	test.Setenv("TERM", "dumb")
	fixture.app.Interactive, fixture.app.StdoutIsTerminal = true, true
	running := startMux(fixture, "--port", freePort(test), "--locations", "germany")
	running.expectOutput("Press Ctrl-C to stop.\n")
	running.expectOutput("Germany is ready.\n")
	running.mustGet("https://site.example") // from the URL, which is nowhere else
	running.expectEnd(0)
	if drawn := running.stdout.String() + running.stderr.String(); strings.Contains(drawn, "\x1b") {
		test.Errorf("ur sent codes that this terminal doesn't know: %q", drawn)
	}
}

func TestMuxAsksAgainAfterAnOutdatedList(test *testing.T) {
	fixture := newLinkedFixture(test)
	elapsed := fixture.setClock()
	running := startMuxScreen(fixture, "--locations", "germany")
	fixture.server.RemoveDevice(fixture.server.Devices()[0].ClientID)

	// While ur asks for its devices, the user presses n.
	var requests atomic.Int64
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	test.Cleanup(release)
	fixture.server.After(apitest.PathDevices, func() {
		if requests.Add(1) == 1 {
			<-released
		}
	})
	running.failOnce()
	running.eventually("a request for the devices", func() bool { return requests.Load() == 1 })
	running.press("n")
	running.waitForScreen("Connections go through other people since ")
	release()
	time.Sleep(600 * time.Millisecond)
	running.mustGet("https://site.example") // because the list says nothing about now
	elapsed.Add(int64(time.Minute))
	running.waitForScreen("out of use: Somebody removed `ur mux` from your devices.")
}

func TestMuxScreenGetsNewAddresses(test *testing.T) {
	fixture := newLinkedFixture(test)
	fixture.sites.AddServer("server.example:993", "ready ", func(connection net.Conn) { _, _ = io.Copy(io.Discard, connection) })
	running := startMuxScreen(fixture, "--http", "--locations", "germany,berlin,best")
	running.waitForScreen("ready, in Iceland")
	running.mustGet("https://site.example")

	// A long connection doesn't survive the change.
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

	devices := fixture.network(1).Devices()
	var before []exit.Person
	for _, device := range devices {
		before = append(before, device.People()...)
	}
	running.press("n")
	// The other number is the one that Windows uses.
	if _, err := io.ReadAll(connection); err != nil && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.Errno(10054)) {
		test.Errorf("the old connection ended with %v", err)
	}
	running.waitForScreen("Connections go through other people since ")
	for _, device := range devices {
		for _, person := range device.People() {
			if slices.Contains(before, person) {
				test.Errorf("%s still uses %+v", device.Name, person)
			}
		}
	}
	running.mustGet("https://site.example")
	fixture.expectDevices("ur mux")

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
	fixture.expectDevices()
}

func TestMuxScreenConnectsAgain(test *testing.T) {
	fixture := newLinkedFixture(test)
	var isBroken atomic.Bool
	open := fixture.app.OpenNetwork
	fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
		if isBroken.Load() {
			return nil, errors.New("no network today")
		}
		return open(ctx, apiURL, version)
	}
	running := startMuxScreen(fixture, "--locations", "germany,berlin")
	fixture.server.RemoveDevice(fixture.server.Devices()[0].ClientID)
	running.failOnce()
	running.waitForScreen("out of use: Somebody removed `ur mux` from your devices.")
	running.waitForScreen("Press n to connect again.")

	fixture.server.Fail(apitest.PathCreateDevice, apitest.Fault{Refusal: "Not today."})
	running.press("n")
	running.waitForScreen("Couldn't add `ur mux` to your devices: Not today. Press n to try again.")
	running.waitForScreen("out of use: Somebody removed `ur mux` from your devices.")

	// This device stays on the account, until the next attempt removes it.
	isBroken.Store(true)
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	running.press("n")
	running.waitForScreen("No network today.")
	fixture.expectDevices("ur mux")
	left := fixture.server.Devices()[0].ClientID
	isBroken.Store(false)

	running.press("N")
	running.waitForScreen("Connections go through other people since ")
	running.mustGet("https://site.example")
	fixture.expectDevices("ur mux")
	if fixture.server.Devices()[0].ClientID == left {
		test.Error("the device of the attempt that failed is still there")
	}
	if opened := len(fixture.network(2).Devices()); opened != 2 {
		test.Errorf("ur connected to %d places, want 2", opened)
	}
	// After a crash, the next one has to find the new device and not the old one.
	recordPath := filepath.Join(fixture.settingsPath(), "mux-1.device")
	recorded, err := os.ReadFile(recordPath)
	if deviceID, _, _ := strings.Cut(string(recorded), " "); err != nil || deviceID != fixture.server.Devices()[0].ClientID || strings.Count(string(recorded), "\n") != 1 {
		test.Errorf("the record holds %q, %v, want the ID of the new device", recorded, err)
	}
	running.expectEnd(0)
	fixture.expectDevices()
	if _, err := os.Stat(recordPath); !errors.Is(err, os.ErrNotExist) {
		test.Errorf("the record is still there: %v", err)
	}
}

// When the last attempt to connect again left a device behind, quitting is the last chance
// to say so.
func TestQuittingAfterMuxLeftADeviceBehind(test *testing.T) {
	fixture := newLinkedFixture(test)
	var isBroken atomic.Bool
	open := fixture.app.OpenNetwork
	fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
		if isBroken.Load() {
			return nil, errors.New("no network today")
		}
		return open(ctx, apiURL, version)
	}
	running := startMuxScreen(fixture, "--locations", "germany")
	fixture.server.RemoveDevice(fixture.server.Devices()[0].ClientID)
	running.failOnce()
	running.waitForScreen("Press n to connect again.")
	isBroken.Store(true)
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	running.press("n")
	running.waitForScreen("No network today.")
	running.expectEnd(1)
	fixture.expectDevices("ur mux")
	want := "Error: Couldn't remove `ur mux` from your devices, so the next `ur mux` on this computer does that, or URnetwork after about 30 days: Not today.\n"
	if stderr := running.stderr.String(); !strings.HasSuffix(stderr, want) {
		test.Errorf("stderr = %q, want %q at the end", stderr, want)
	}
}

func TestQuittingWhileMuxConnectsAgain(test *testing.T) {
	fixture := newLinkedFixture(test)
	fixture.app.SetLateAnswerWait(10 * time.Millisecond)
	running := startMuxScreen(fixture, "--locations", "germany")
	fixture.server.RemoveDevice(fixture.server.Devices()[0].ClientID)
	running.failOnce()
	running.waitForScreen("Press n to connect again.")
	arrived := make(chan struct{})
	fixture.server.After(apitest.PathCreateDevice, sync.OnceFunc(func() {
		close(arrived)
		time.Sleep(200 * time.Millisecond) // so that nobody waits for the answer any more
	}))
	running.press("n")
	<-arrived
	running.expectEnd(130)
	fixture.expectDevices("ur mux")
	want := "It isn't clear whether `ur mux` was added to your devices: you cancelled before URnetwork answered. Check with `ur devices`.\n"
	if stderr := running.stderr.String(); !strings.HasSuffix(stderr, want) {
		test.Errorf("stderr = %q, want %q at the end", stderr, want)
	}
}
