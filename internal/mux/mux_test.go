package mux_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/mux"
	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// longestWait is how long a test waits for something that takes no time.
const longestWait = 10 * time.Second

var places = []string{"Germany", "Japan", "Brazil"}

// fixture is a running proxy with a stand-in for URnetwork behind it.
type fixture struct {
	test     *testing.T
	network  *websitetest.Network
	rotation *mux.Rotation
	monitor  *mux.Monitor
	address  string
	useHTTP  bool
}

// newFixture starts a proxy whose places are all ready.
func newFixture(test *testing.T, useHTTP bool, places ...string) *fixture {
	test.Helper()
	return newFixtureBehind(test, func(listener net.Listener) net.Listener { return listener }, useHTTP, places...)
}

// newFixtureBehind is newFixture with something around the listener.
func newFixtureBehind(test *testing.T, wrap func(net.Listener) net.Listener, useHTTP bool, places ...string) *fixture {
	test.Helper()
	ctx, cancel := context.WithCancel(test.Context())
	fixture := &fixture{
		test: test, network: websitetest.New(test), useHTTP: useHTTP,
		rotation: mux.NewRotation(ctx, places), monitor: mux.NewMonitor(time.Now),
	}
	server := mux.NewSOCKS(fixture.rotation, fixture.monitor)
	if useHTTP {
		server = mux.NewHTTP(fixture.rotation, fixture.monitor)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	fixture.address = listener.Addr().String()
	ended := make(chan error, 1)
	go func() { ended <- server.Serve(ctx, []net.Listener{wrap(listener)}) }()
	test.Cleanup(func() {
		cancel()
		select {
		case err := <-ended:
			if err != nil {
				test.Errorf("Serve = %v", err)
			}
		case <-time.After(longestWait):
			test.Error("the server didn't stop")
		}
	})
	for index := range places {
		fixture.use(index)
	}
	return fixture
}

// use makes a place ready, with a device that has the place's name.
func (fixture *fixture) use(index int) {
	fixture.rotation.Use(index, fixture.exit(fixture.rotation.Status()[index].Name))
}

func (fixture *fixture) exit(device string) *exit.Exit {
	opened := exittest.NewDevice(fixture.network, device)
	opened.Join(1)
	return exit.New(opened, time.Now)
}

// client is a web browser, more or less, that is set to use the proxy. It keeps its
// connections until CloseIdleConnections.
func (fixture *fixture) client() *http.Client {
	proxyURL := &url.URL{Scheme: "socks5h", Host: fixture.address}
	if fixture.useHTTP {
		proxyURL.Scheme = "http"
	}
	return &http.Client{
		Timeout: longestWait,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: fixture.network.RootCAs(), MinVersion: tls.VersionTLS12},
		},
	}
}

// get fetches a page over a new connection.
func (fixture *fixture) get(address string) (contents string, statusCode int, err error) {
	client := fixture.client()
	defer client.CloseIdleConnections()
	response, err := client.Get(address)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = response.Body.Close() }()
	read, err := io.ReadAll(response.Body)
	return string(read), response.StatusCode, err
}

// connect is a program that talks to the proxy itself.
func (fixture *fixture) connect() net.Conn {
	fixture.test.Helper()
	connection, err := net.Dial("tcp", fixture.address)
	if err != nil {
		fixture.test.Fatal(err)
	}
	_ = connection.SetDeadline(time.Now().Add(longestWait))
	fixture.test.Cleanup(func() { _ = connection.Close() })
	return connection
}

// ask sends a SOCKS command and returns the connection with the reply.
func (fixture *fixture) ask(command socks5.Command, address socks5.Address) (net.Conn, socks5.Reply, socks5.Address) {
	fixture.test.Helper()
	connection := fixture.connect()
	if err := errors.Join(
		socks5.WriteMethods(connection, socks5.NoSignIn),
		expectMethod(connection, socks5.NoSignIn),
		socks5.WriteCommand(connection, command, address),
	); err != nil {
		fixture.test.Fatal(err)
	}
	reply, relay, err := socks5.ReadReply(connection)
	if err != nil {
		fixture.test.Fatal(err)
	}
	return connection, reply, relay
}

func expectMethod(connection net.Conn, want socks5.Method) error {
	method, err := socks5.ReadMethod(connection)
	if err == nil && method != want {
		err = fmt.Errorf("the proxy chose method %d, not %d", method, want)
	}
	return err
}

// failures returns what the monitor shows, without the times.
func (fixture *fixture) failures() []string {
	var described []string
	for _, failure := range fixture.monitor.Status().Failures {
		described = append(described, fmt.Sprintf("%s: %s (%d)", failure.Place, failure.Message, failure.Count))
	}
	return described
}

func (fixture *fixture) expectFailures(want ...string) {
	fixture.test.Helper()
	fixture.eventually("the failures", func() bool { return slices.Equal(fixture.failures(), want) }, func() any {
		return fmt.Sprintf("%q, want %q", fixture.failures(), want)
	})
}

// eventually waits for something that happens in another goroutine.
func (fixture *fixture) eventually(what string, happened func() bool, describe func() any) {
	fixture.test.Helper()
	for deadline := time.Now().Add(longestWait); !happened(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			fixture.test.Fatalf("%s: %v", what, describe())
		}
	}
}

func (fixture *fixture) expectConnections(count int) {
	fixture.test.Helper()
	fixture.eventually("live connections", func() bool { return len(fixture.monitor.Status().Connections) == count }, func() any {
		return fixture.monitor.Status().Connections
	})
}

// usedPlaces returns the place of each connection that reached URnetwork.
func (fixture *fixture) usedPlaces() []string {
	var used []string
	for _, reached := range fixture.network.Connections() {
		used = append(used, reached.User)
	}
	return used
}

func echo(connection net.Conn) { _, _ = io.Copy(connection, connection) }

func forBothKinds(test *testing.T, run func(test *testing.T, useHTTP bool)) {
	test.Helper()
	for name, useHTTP := range map[string]bool{"SOCKS": false, "HTTP": true} {
		test.Run(name, func(test *testing.T) { run(test, useHTTP) })
	}
}

func TestConnectionsTakeTurns(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, places...)
		fixture.network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
			_, _ = fmt.Fprintf(response, "%s %s %s", request.Host, request.URL, request.Header.Get("X-Forwarded-For"))
		})
		for number := range 6 {
			address := []string{"https", "http"}[number%2] + "://site.example/page?q=1;2&%zz"
			contents, statusCode, err := fixture.get(address)
			if err != nil || statusCode != http.StatusOK || contents != "site.example /page?q=1;2&%zz " {
				test.Fatalf("%s = %q, %d, %v", address, contents, statusCode, err)
			}
		}
		used := fixture.usedPlaces()
		if len(used) != 6 {
			test.Fatalf("the places in use were %q, want 6", used)
		}
		for _, round := range [][]string{used[:3], used[3:]} {
			for _, want := range places {
				if !slices.Contains(round, want) {
					test.Errorf("a round went through %q, without %s", round, want)
				}
			}
		}
		fixture.expectConnections(0)
		if status := fixture.monitor.Status(); status.Total != 6 || status.Received == 0 || status.Sent == 0 || len(status.Failures) != 0 {
			test.Errorf("status = %+v", status)
		}
	})
}

func TestThePlaceOfTheLatestConnectionWaits(test *testing.T) {
	for name, testCase := range map[string]struct {
		places []string
		// outOfUse is one that new rounds can begin with too, but not use.
		outOfUse int
		round    int
	}{
		"two places":                 {[]string{"Germany", "Japan"}, -1, 2},
		"three places":               {places, -1, 3},
		"with a place out of use":    {places, 1, 2},
		"with only one that is left": {[]string{"Germany", "Japan"}, 1, 1},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, false, testCase.places...)
			fixture.network.AddServer("echo.example:7", "", echo)
			if testCase.outOfUse >= 0 {
				fixture.rotation.Pause(testCase.outOfUse, errors.New("no luck"))
			}
			const rounds = 30
			for range rounds * testCase.round {
				program, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "echo.example", Port: 7})
				if reply != socks5.Succeeded {
					test.Fatalf("reply = %d", reply)
				}
				_ = program.Close()
			}
			used := fixture.usedPlaces()
			for index := range used[1:] {
				if testCase.round > 1 && used[index] == used[index+1] {
					test.Fatalf("%s had two turns in a row: %q", used[index], used)
				}
			}
			orders := map[string]bool{}
			for round := range slices.Chunk(used, testCase.round) {
				orders[strings.Join(round, ", ")] = true
				if distinct := slices.Compact(slices.Sorted(slices.Values(round))); len(distinct) != testCase.round {
					test.Errorf("a round went through %q, want every place once", round)
				}
			}
			if testCase.round > 2 && len(orders) < 3 {
				test.Errorf("the order is always the same: %v", orders)
			}
		})
	}
}

// exhaustedListener can't accept anything until it has no problems left.
type exhaustedListener struct {
	net.Listener
	problems []error
}

func (exhausted *exhaustedListener) Accept() (net.Conn, error) {
	if len(exhausted.problems) == 0 {
		return exhausted.Listener.Accept()
	}
	problem := exhausted.problems[0]
	exhausted.problems = exhausted.problems[1:]
	return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: exhausted.Addr(), Err: os.NewSyscallError("accept4", problem)}
}

func TestTooManyConnectionsOnThisComputer(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		// net/http tries again only after the first of these.
		problems := []error{syscall.EMFILE, syscall.ENOBUFS}
		fixture := newFixtureBehind(test, func(listener net.Listener) net.Listener {
			return &exhaustedListener{Listener: listener, problems: problems}
		}, useHTTP, "Germany")
		fixture.network.AddSite("site.example", func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, "the page") })
		if page, _, err := fixture.get("http://site.example/"); err != nil || page != "the page" {
			test.Errorf("after the trouble, got %q, %v", page, err)
		}
		fixture.expectFailures(": too many connections are open on this computer for ur to take another one. Close some programs (2)")
	})
}

func TestStoppingWhileThereIsNoRoom(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixtureBehind(test, func(listener net.Listener) net.Listener {
			return &exhaustedListener{Listener: listener, problems: slices.Repeat([]error{syscall.EMFILE}, 1000)}
		}, useHTTP, "Germany")
		fixture.eventually("a failure", func() bool { return len(fixture.failures()) > 0 }, func() any { return "none" })
		// The end of the test stops the server, and wants no error from it.
	})
}

// net/http hands on that a listener has ended, and that can be the first thing that the
// server hears about its own end.
func TestStoppingBeforeItServes(test *testing.T) {
	ctx, cancel := context.WithCancel(test.Context())
	cancel()
	for range 20 {
		var listeners []net.Listener
		for range 100 { // so that the first has ended before the last one starts
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				test.Fatal(err)
			}
			if err := listener.Close(); err != nil {
				test.Fatal(err)
			}
			listeners = append(listeners, listener)
		}
		if err := mux.NewHTTP(mux.NewRotation(ctx, []string{"Germany"}), mux.NewMonitor(time.Now)).Serve(ctx, listeners); err != nil {
			test.Fatalf("Serve = %v", err)
		}
	}
}

func TestAClosedListenerIsNoFailure(test *testing.T) {
	tried := make(chan struct{})
	fixture := newFixtureBehind(test, func(listener net.Listener) net.Listener {
		_ = listener.Close()
		return &closedListener{Listener: listener, tried: sync.OnceFunc(func() { close(tried) })}
	}, false, "Germany")
	<-tried
	time.Sleep(50 * time.Millisecond) // for what could be said about it
	fixture.expectFailures()
}

// closedListener says when somebody has tried it.
type closedListener struct {
	net.Listener
	tried func()
}

func (closed *closedListener) Accept() (net.Conn, error) {
	defer closed.tried()
	return closed.Listener.Accept()
}

func TestBothDirectionsEndByThemselves(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		// It speaks first, and answers only after the program has finished.
		fixture.network.AddServer("server.example:993", "ready ", func(connection net.Conn) {
			received, _ := io.ReadAll(connection)
			_, _ = fmt.Fprintf(connection, "got %s", received)
		})
		program := fixture.connect()
		reader := bufio.NewReader(program)
		const early = "sent before the answer, "
		if useHTTP {
			_, _ = io.WriteString(program, "CONNECT server.example:993 HTTP/1.1\r\nHost: server.example:993\r\n\r\n"+early)
			response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
			if err != nil || response.StatusCode != http.StatusOK {
				test.Fatalf("CONNECT = %v, %v", response, err)
			}
		} else {
			_ = socks5.WriteMethods(program, socks5.NoSignIn)
			_ = socks5.WriteCommand(program, socks5.Connect, socks5.Address{Host: "server.example", Port: 993})
			_, _ = io.WriteString(program, early)
			if err := expectMethod(program, socks5.NoSignIn); err != nil {
				test.Fatal(err)
			}
			if reply, _, err := socks5.ReadReply(reader); err != nil || reply != socks5.Succeeded {
				test.Fatalf("reply = %d, %v", reply, err)
			}
		}
		live := fixture.monitor.Status().Connections
		if len(live) != 1 || live[0].Target != "server.example:993" || live[0].Place != "Germany" || !live[0].Open {
			test.Errorf("connections = %+v", live)
		}
		_, _ = io.WriteString(program, "and after it")
		_ = program.(*net.TCPConn).CloseWrite()
		received, err := io.ReadAll(reader)
		if err != nil || string(received) != "ready got "+early+"and after it" {
			test.Errorf("received %q, %v", received, err)
		}
		fixture.expectConnections(0)
		fixture.expectFailures()
	})
}

func TestAWebsiteThatHangsUpOnAProgramThatHasFinished(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	fixture.network.AddServer("server.example:993", "", func(connection net.Conn) {
		_, _ = io.Copy(io.Discard, connection)
		_ = connection.(*net.TCPConn).SetLinger(0) // so that it ends with a reset
	})
	program, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "server.example", Port: 993})
	if reply != socks5.Succeeded {
		test.Fatalf("reply = %d", reply)
	}
	_ = program.(*net.TCPConn).CloseWrite()
	if _, err := io.ReadAll(program); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		test.Errorf("the program saw %v, want a sign that the connection broke off", err)
	}
	fixture.expectConnections(0)
	fixture.expectFailures()
}

// openTo is a program that asks for a server and gets a connection to it.
func (fixture *fixture) openTo(host string, port uint16) (net.Conn, *bufio.Reader) {
	fixture.test.Helper()
	if !fixture.useHTTP {
		program, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: host, Port: port})
		if reply != socks5.Succeeded {
			fixture.test.Fatalf("reply = %d", reply)
		}
		return program, bufio.NewReader(program)
	}
	program := fixture.connect()
	_, _ = fmt.Fprintf(program, "CONNECT %[1]s:%[2]d HTTP/1.1\r\nHost: %[1]s:%[2]d\r\n\r\n", host, port)
	reader := bufio.NewReader(program)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil || response.StatusCode != http.StatusOK {
		fixture.test.Fatalf("CONNECT = %v, %v", response, err)
	}
	return program, reader
}

func TestAProgramThatHasFinishedWithASilentWebsite(test *testing.T) {
	test.Cleanup(mux.SetLongestSilence(100 * time.Millisecond))
	addSilentServer := func(fixture *fixture, address string, begin func(net.Conn)) {
		silent := make(chan struct{})
		fixture.network.AddServer(address, "", func(connection net.Conn) {
			begin(connection)
			_, _ = io.Copy(io.Discard, connection)
			<-silent
		})
		fixture.test.Cleanup(func() { close(silent) }) // before the network waits for this server
	}
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		addSilentServer(fixture, "silent.example:993", func(net.Conn) {})
		program, reader := fixture.openTo("silent.example", 993)
		time.Sleep(300 * time.Millisecond) // which is fine for as long as the program can say something
		fixture.expectConnections(1)
		_ = program.(*net.TCPConn).CloseWrite()
		fixture.expectConnections(0)
		if _, err := io.ReadAll(reader); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			test.Errorf("the program saw %v, want a sign that the connection broke off", err)
		}
		fixture.expectFailures()
	})
	test.Run("WebSocket", func(test *testing.T) {
		fixture := newFixture(test, true, "Germany")
		addSilentServer(fixture, "chat.example:80", func(connection net.Conn) {
			_, _ = http.ReadRequest(bufio.NewReader(connection))
			_, _ = io.WriteString(connection, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		})
		program := fixture.connect()
		_, _ = io.WriteString(program, "GET http://chat.example/ HTTP/1.1\r\nHost: chat.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		if response, err := http.ReadResponse(bufio.NewReader(program), nil); err != nil || response.StatusCode != http.StatusSwitchingProtocols {
			test.Fatalf("response = %v, %v", response, err)
		}
		_ = program.Close()
		fixture.expectConnections(0)
		fixture.expectFailures()
	})
}

func TestALongAnswerAfterAProgramHasFinished(test *testing.T) {
	const limit = 500 * time.Millisecond
	test.Cleanup(mux.SetLongestSilence(limit))
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		const parts = 30
		fixture.network.AddServer("slow.example:993", "", func(connection net.Conn) {
			_, _ = io.Copy(io.Discard, connection)
			for range parts {
				time.Sleep(2 * limit / parts)
				_, _ = io.WriteString(connection, ".")
			}
		})
		program, reader := fixture.openTo("slow.example", 993)
		_ = program.(*net.TCPConn).CloseWrite()
		if received, err := io.ReadAll(reader); err != nil || string(received) != strings.Repeat(".", parts) {
			test.Errorf("received %q, %v, want %d parts", received, err, parts)
		}
		fixture.expectFailures()
	})
}

func TestWebSocketsThroughAnHTTPProxy(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	fixture.network.AddSite("chat.example", func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Connection", "Upgrade")
		response.Header().Set("Upgrade", "websocket")
		response.WriteHeader(http.StatusSwitchingProtocols)
		connection, buffers, err := http.NewResponseController(response).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = connection.Close() }()
		line, _ := buffers.ReadString('\n')
		_, _ = io.WriteString(connection, "heard "+line)
	})
	program := fixture.connect()
	_, _ = io.WriteString(program, "GET http://chat.example/ HTTP/1.1\r\nHost: chat.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(program)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		test.Fatalf("response = %v, %v", response, err)
	}
	_, _ = io.WriteString(program, "hello\n")
	if heard, err := reader.ReadString('\n'); err != nil || heard != "heard hello\n" {
		test.Errorf("received %q, %v", heard, err)
	}
}

func TestFailuresReachTheProgramAndTheMonitor(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	fixture.network.Refuse("refused.example:443")
	for _, testCase := range []struct {
		address socks5.Address
		want    socks5.Reply
	}{
		{socks5.Address{Host: "missing.example", Port: 443}, socks5.HostUnreachable},
		{socks5.Address{Host: "missing.example", Port: 443}, socks5.HostUnreachable},
		{socks5.Address{Host: "refused.example", Port: 443}, socks5.ConnectionRefused},
		{socks5.Address{Host: "127.0.0.1", Port: 80}, socks5.NotAllowed},
		{socks5.Address{Host: "mail.example", Port: 25}, socks5.NotAllowed},
		{socks5.Address{Host: "bad\x1bname", Port: 80}, socks5.GeneralFailure},
	} {
		if _, reply, _ := fixture.ask(socks5.Connect, testCase.address); reply != testCase.want {
			test.Errorf("%v = %d, want %d", testCase.address, reply, testCase.want)
		}
	}
	if _, reply, _ := fixture.ask(socks5.Bind, socks5.Address{}); reply != socks5.CommandNotSupported {
		test.Errorf("BIND = %d", reply)
	}
	const resolve = 0xf0 // which Tor adds to SOCKS
	if _, reply, _ := fixture.ask(resolve, socks5.Address{Host: "site.example"}); reply != socks5.CommandNotSupported {
		test.Errorf("RESOLVE = %d", reply)
	}
	fixture.expectFailures(
		`Germany: there's nothing called "missing.example" on the Internet. Check the address (2)`,
		"Germany: refused.example:443 refused the connection (1)",
		`: "127.0.0.1" is on this computer or your own network, which URnetwork can't reach (1)`,
		": ur doesn't connect to port 25, because URnetwork suspends accounts that send mail through it (1)",
		`: "bad\x1bname" isn't the name of a website (1)`,
		": a program asked to receive connections from the Internet, which URnetwork doesn't offer (1)",
		": a program asked for something that this proxy doesn't do (1)",
	)
	if reached := len(fixture.network.Connections()); reached != 3 {
		test.Errorf("%d connections reached URnetwork, want only the 3 that ur allows", reached)
	}
}

func TestFailuresOverHTTP(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	fixture.network.AddServer("silent.example:80", "", func(connection net.Conn) { _, _ = connection.Read(make([]byte, 1<<10)) })
	for address, want := range map[string]struct {
		statusCode int
		message    string
	}{
		"http://missing.example/":   {http.StatusBadGateway, `ur: there's nothing called "missing.example" on the Internet. Check the address.`},
		"http://localhost/":         {http.StatusForbidden, `ur: "localhost" is on this computer or your own network, which URnetwork can't reach.`},
		"http://mail.example:25/":   {http.StatusForbidden, "ur doesn't connect to port 25, because"},
		"http://silent.example/":    {http.StatusBadGateway, "ur: silent.example gave no proper answer."},
		"http://" + fixture.address: {http.StatusForbidden, `ur: "127.0.0.1" is on this computer`},
	} {
		contents, statusCode, err := fixture.get(address)
		if err != nil || statusCode != want.statusCode || !strings.HasPrefix(contents, want.message) {
			test.Errorf("%s = %q, %d, %v, want %q, %d", address, contents, statusCode, err, want.message, want.statusCode)
		}
	}
	if _, _, err := fixture.get("https://missing.example/"); err == nil || !strings.Contains(err.Error(), "Bad Gateway") {
		test.Errorf("CONNECT to a missing website = %v", err)
	}
	for request, want := range map[string]string{
		"GET / HTTP/1.1\r\nHost: localhost\r\n\r\n":                        "This is a proxy, not a website.",
		"GET https://site.example/ HTTP/1.1\r\nHost: site.example\r\n\r\n": "This proxy needs a CONNECT request",
	} {
		program := fixture.connect()
		_, _ = io.WriteString(program, request)
		response, err := http.ReadResponse(bufio.NewReader(program), nil)
		if err != nil {
			test.Fatal(err)
		}
		contents, _ := io.ReadAll(response.Body)
		if response.StatusCode != http.StatusBadRequest || !strings.HasPrefix(string(contents), want) {
			test.Errorf("%q = %d, %q", request, response.StatusCode, contents)
		}
	}
}

func TestProgramsThatAreSetUpWrongly(test *testing.T) {
	const socksToHTTP = ": a program used this HTTP proxy as a SOCKS proxy. Set it to HTTP, or start `ur mux` without --http (1)"
	const encrypted = ": a program tried to encrypt its connection to this proxy, which stays on this computer. Turn that off in the program (1)"
	for name, testCase := range map[string]struct {
		useHTTP             bool
		sends, answer, want string
	}{
		"SOCKS 4":            {false, "\x04\x01\x00\x50\x01\x02\x03\x04\x00", "\x00\x5b", ": a program used SOCKS 4. Set it to SOCKS 5 (1)"},
		"HTTP to SOCKS":      {false, "CONNECT site.example:443 HTTP/1.1\r\n\r\n", "HTTP/1.1 400 ", ": a program used this SOCKS proxy as an HTTP proxy. Set it to SOCKS 5, or start `ur mux --http` (1)"},
		"encrypted SOCKS":    {false, "\x16\x03\x01", "", encrypted},
		"nonsense to SOCKS":  {false, "hello", "", ": a program sent something that isn't SOCKS 5 (1)"},
		"an unknown sign-in": {false, "\x05\x01\x01", "\x05\xff", ": a program wants to sign in to this proxy in a way that ur doesn't know. It needs no sign-in (1)"},
		"SOCKS 5 to HTTP":    {true, "\x05\x01\x00", "", socksToHTTP},
		"SOCKS 4 to HTTP":    {true, "\x04\x01\x00\x50", "", socksToHTTP},
		"encrypted HTTP":     {true, "\x16\x03\x01", "", encrypted},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, testCase.useHTTP, "Germany")
			program := fixture.connect()
			_, _ = io.WriteString(program, testCase.sends)
			answer, _ := io.ReadAll(program) // which can end with a reset
			if !strings.HasPrefix(string(answer), testCase.answer) || (testCase.answer == "" && len(answer) > 0) {
				test.Errorf("answer = %q, want %q", answer, testCase.answer)
			}
			fixture.expectFailures(testCase.want)
		})
	}
}

func TestProgramsThatInsistOnAPassword(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	fixture.network.AddServer("echo.example:7", "", echo)
	program := fixture.connect()
	_ = socks5.WriteMethods(program, socks5.Password)
	if err := expectMethod(program, socks5.Password); err != nil {
		test.Fatal(err)
	}
	_ = socks5.WriteSignIn(program, "anyone", "anything")
	if worked, err := socks5.ReadSignInResult(program); err != nil || !worked {
		test.Fatalf("signing in = %v, %v", worked, err)
	}
	_ = socks5.WriteCommand(program, socks5.Connect, socks5.Address{Host: "echo.example", Port: 7})
	if reply, _, err := socks5.ReadReply(program); err != nil || reply != socks5.Succeeded {
		test.Errorf("reply = %d, %v", reply, err)
	}
}

func TestSuspendingEndsConnections(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		fixture.network.AddServer("echo.example:80", "", echo)
		open := func() (net.Conn, error) {
			program := fixture.connect()
			if useHTTP {
				_, _ = io.WriteString(program, "CONNECT echo.example:80 HTTP/1.1\r\nHost: echo.example:80\r\n\r\n")
				response, err := http.ReadResponse(bufio.NewReader(program), &http.Request{Method: http.MethodConnect})
				if err == nil && response.StatusCode != http.StatusOK {
					err = errors.New(response.Status)
				}
				return program, err
			}
			program, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "echo.example", Port: 80})
			if reply != socks5.Succeeded {
				return program, fmt.Errorf("reply %d", reply)
			}
			return program, nil
		}
		old, err := open()
		if err != nil {
			test.Fatal(err)
		}
		fixture.rotation.Suspend()
		if _, err := old.Read(make([]byte, 1)); err == nil || errors.Is(err, io.EOF) {
			test.Errorf("reading from the old connection = %v, want a sign that it broke off", err)
		}
		fixture.expectConnections(0)

		opened := make(chan error, 1)
		go func() {
			_, err := open()
			opened <- err
		}()
		fixture.expectConnections(1)
		select {
		case err := <-opened:
			test.Fatalf("a connection didn't wait for a place: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		fixture.rotation.Use(0, fixture.exit("fresh"))
		if err := <-opened; err != nil {
			test.Fatal(err)
		}
		if used := fixture.usedPlaces(); !slices.Equal(used, []string{"Germany", "fresh"}) {
			test.Errorf("the connections went through %q", used)
		}
		fixture.expectFailures() // because nothing went wrong
	})
}

// stuckDialer never connects.
type stuckDialer struct{ dials chan struct{} }

func (stuck stuckDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	stuck.dials <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSuspendingInterruptsAPage(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	arrived := make(chan struct{})
	fixture.network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) {
		close(arrived)
		<-request.Context().Done()
	})
	go func() {
		<-arrived
		fixture.rotation.Suspend()
	}()
	contents, statusCode, err := fixture.get("http://site.example/")
	if want := "ur: the connection ended because its location is connecting again.\n"; statusCode != http.StatusBadGateway || contents != want {
		test.Errorf("got %d %q, %v, want %q", statusCode, contents, err, want)
	}
	fixture.expectConnections(0)
	fixture.expectFailures()
}

func TestSuspendingInterruptsAnUpload(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	arrived, finished := make(chan struct{}), make(chan struct{})
	defer close(finished)
	fixture.network.AddSite("site.example", func(http.ResponseWriter, *http.Request) {
		close(arrived) // without reading, so that sending gets stuck
		<-finished     // the request's context doesn't end while there is something to read
	})
	go func() {
		<-arrived
		time.Sleep(50 * time.Millisecond) // until the buffers are full
		fixture.rotation.Suspend()
	}()
	endless, sending := io.Pipe()
	go func() {
		for {
			if _, err := sending.Write(make([]byte, 1<<20)); err != nil {
				return
			}
		}
	}()
	defer func() { _ = endless.Close() }()
	response, err := fixture.client().Post("http://site.example/", "application/octet-stream", endless)
	if err == nil {
		contents, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if want := "ur: the connection ended because its location is connecting again.\n"; string(contents) != want {
			test.Errorf("got %q, want %q", contents, want)
		}
	}
	fixture.expectConnections(0)
	fixture.expectFailures()
}

func TestAWebsiteThatFinishesAndStopsReading(test *testing.T) {
	test.Cleanup(mux.SetLongestGoodbye(100 * time.Millisecond))
	connect := func() (inside, outside *net.TCPConn) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			test.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		dialled, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			test.Fatal(err)
		}
		accepted, err := listener.Accept()
		if err != nil {
			test.Fatal(err)
		}
		test.Cleanup(func() { _, _ = dialled.Close(), accepted.Close() })
		return accepted.(*net.TCPConn), dialled.(*net.TCPConn)
	}
	client, program := connect()
	towardsWebsite, website := connect()
	go func() {
		for {
			if _, err := program.Write(make([]byte, 1<<20)); err != nil {
				return
			}
		}
	}()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		mux.Relay(test.Context(), client, towardsWebsite)
	}()
	time.Sleep(50 * time.Millisecond) // until the buffers are full
	_ = website.CloseWrite()
	select {
	case <-ended:
	case <-time.After(longestWait):
		test.Error("the connection never ended")
	}
}

func TestAConnectionBeingMadeMovesOn(test *testing.T) {
	for name, takeOutOfUse := range map[string]func(*mux.Rotation){
		"when everything starts again":  (*mux.Rotation).Suspend,
		"when nobody is there any more": func(rotation *mux.Rotation) { rotation.Pause(0, nil) },
		"when its place doesn't work":   func(rotation *mux.Rotation) { rotation.Pause(0, errors.New("no luck")) },
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, false, "Germany", "Japan")
			fixture.network.AddServer("echo.example:7", "", echo)
			fixture.rotation.Pause(1, nil)
			stuck := stuckDialer{dials: make(chan struct{}, 1)}
			fixture.rotation.Use(0, stuck)
			go func() {
				<-stuck.dials
				takeOutOfUse(fixture.rotation)
				fixture.use(1)
			}()
			if _, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "echo.example", Port: 7}); reply != socks5.Succeeded {
				test.Errorf("reply = %d", reply)
			}
			if used := fixture.usedPlaces(); !slices.Equal(used, []string{"Japan"}) {
				test.Errorf("the connection went through %q", used)
			}
			fixture.expectFailures()
		})
	}
}

func TestAPausedPlaceKeepsItsConnections(test *testing.T) {
	fixture := newFixture(test, false, "Germany", "Japan")
	fixture.network.AddServer("echo.example:7", "", echo)
	open := func() net.Conn {
		program, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "echo.example", Port: 7})
		if reply != socks5.Succeeded {
			test.Fatalf("reply = %d", reply)
		}
		return program
	}
	expectEcho := func(program net.Conn) {
		buffer := make([]byte, len("hello"))
		_, _ = io.WriteString(program, "hello")
		if _, err := io.ReadFull(program, buffer); err != nil || string(buffer) != "hello" {
			test.Errorf("received %q, %v", buffer, err)
		}
	}
	germany := fixture.exit("Germany")
	fixture.rotation.Use(0, germany)
	fixture.rotation.Pause(1, nil)
	old := open()

	problem := errors.New("no luck")
	fixture.rotation.Pause(0, problem)
	fixture.use(1)
	expectEcho(old)
	want := []mux.PlaceStatus{{Name: "Germany", State: mux.Failed, Problem: problem}, {Name: "Japan", State: mux.Ready}}
	if statuses := fixture.rotation.Status(); !slices.Equal(statuses, want) {
		test.Errorf("places = %+v, want %+v", statuses, want)
	}
	for range 3 {
		open()
	}
	if used := fixture.usedPlaces(); !slices.Equal(used, []string{"Germany", "Japan", "Japan", "Japan"}) {
		test.Errorf("the connections went through %q", used)
	}

	fixture.rotation.Use(0, germany)
	expectEcho(old)
	fixture.rotation.Use(0, fixture.exit("Germany"))
	if _, err := old.Read(make([]byte, 1)); err == nil || errors.Is(err, io.EOF) || errors.Is(err, os.ErrDeadlineExceeded) {
		test.Errorf("reading from a connection of the old device = %v, want a sign that it broke off", err)
	}
	fixture.expectFailures()
}

func TestWithoutAnyPlace(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany", "Japan")
		fixture.rotation.Pause(0, errors.New("no luck"))
		fixture.rotation.Pause(1, errors.New("no luck either"))
		if useHTTP {
			if _, _, err := fixture.get("https://site.example/"); err == nil || !strings.Contains(err.Error(), "Service Unavailable") {
				test.Errorf("a page = %v", err)
			}
		} else if _, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "site.example", Port: 443}); reply != socks5.NetworkUnreachable {
			test.Errorf("reply = %d", reply)
		}
		fixture.expectFailures(": none of the locations works at the moment (1)")
	})
}

func TestAProgramThatSendsEverythingAtOnce(test *testing.T) {
	// Go's HTTP server doesn't allow this, so it is only for SOCKS.
	fixture := newFixture(test, false, "Germany")
	fixture.network.AddServer("server.example:993", "", func(connection net.Conn) {
		received, _ := io.ReadAll(connection)
		_, _ = fmt.Fprintf(connection, "got %s", received)
	})
	program := fixture.connect()
	_ = socks5.WriteMethods(program, socks5.NoSignIn)
	_ = socks5.WriteCommand(program, socks5.Connect, socks5.Address{Host: "server.example", Port: 993})
	_, _ = io.WriteString(program, "everything")
	_ = program.(*net.TCPConn).CloseWrite() // but it still waits for the answer
	if received, err := io.ReadAll(program); err != nil || !strings.HasSuffix(string(received), "got everything") {
		test.Errorf("received %q, %v", received, err)
	}
	fixture.expectFailures()
}

func TestTheServerEndsItsConnections(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		finished, silent := make(chan struct{}), make(chan struct{})
		defer close(silent)
		fixture.network.AddServer("silent.example:7", "", func(connection net.Conn) {
			_, _ = io.Copy(io.Discard, connection)
			close(finished)
			<-silent
		})
		server := mux.NewSOCKS(fixture.rotation, fixture.monitor)
		if useHTTP {
			server = mux.NewHTTP(fixture.rotation, fixture.monitor)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			test.Fatal(err)
		}
		fixture.address = listener.Addr().String()
		// The places outlast this server.
		ctx, stop := context.WithCancel(test.Context())
		defer stop()
		ended := make(chan error, 1)
		go func() { ended <- server.Serve(ctx, []net.Listener{listener}) }()
		program := fixture.connect()
		if useHTTP {
			_, _ = io.WriteString(program, "CONNECT silent.example:7 HTTP/1.1\r\nHost: silent.example:7\r\n\r\n")
		} else {
			_ = socks5.WriteMethods(program, socks5.NoSignIn)
			_ = socks5.WriteCommand(program, socks5.Connect, socks5.Address{Host: "silent.example", Port: 7})
		}
		fixture.eventually("an open connection", func() bool {
			live := fixture.monitor.Status().Connections
			return len(live) == 1 && live[0].Open
		}, func() any { return fixture.monitor.Status().Connections })
		// Then only the website can say something, which this one never does.
		_ = program.(*net.TCPConn).CloseWrite()
		<-finished
		stop()
		select {
		case err := <-ended:
			if err != nil {
				test.Errorf("Serve = %v", err)
			}
		case <-time.After(longestWait):
			test.Fatal("the server didn't stop")
		}
		if live := fixture.monitor.Status().Connections; len(live) != 0 {
			test.Errorf("%+v outlasted the server", live)
		}
		if _, err := io.ReadAll(program); errors.Is(err, os.ErrDeadlineExceeded) {
			test.Error("the program still has its connection")
		}
	})
}

func TestAProgramThatGivesUp(test *testing.T) {
	ask := map[string]func(io.Writer){
		"SOCKS": func(program io.Writer) {
			_ = socks5.WriteMethods(program, socks5.NoSignIn)
			_ = socks5.WriteCommand(program, socks5.Connect, socks5.Address{Host: "site.example", Port: 443})
		},
		"HTTP": func(program io.Writer) {
			_, _ = io.WriteString(program, "CONNECT site.example:443 HTTP/1.1\r\nHost: site.example:443\r\n\r\n")
		},
		"HTTP without encryption": func(program io.Writer) {
			_, _ = io.WriteString(program, "GET http://site.example/ HTTP/1.1\r\nHost: site.example\r\n\r\n")
		},
	}
	for name, send := range ask {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, name != "SOCKS", "Germany")
			stuck := stuckDialer{dials: make(chan struct{}, 1)}
			fixture.rotation.Use(0, stuck)
			program := fixture.connect()
			send(program)
			<-stuck.dials
			_ = program.Close()
			fixture.expectConnections(0)
			fixture.expectFailures()
		})
	}
}

// watchedDialer hands on every connection that it makes.
type watchedDialer struct {
	websites.Dialer
	made chan net.Conn
}

func (watched watchedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	connection, err := watched.Dialer.DialContext(ctx, network, address)
	if err == nil {
		watched.made <- connection
	}
	return connection, err
}

func TestAConnectionThatBreaksOff(test *testing.T) {
	forBothKinds(test, func(test *testing.T, useHTTP bool) {
		fixture := newFixture(test, useHTTP, "Germany")
		watched := watchedDialer{Dialer: fixture.exit("Germany"), made: make(chan net.Conn, 1)}
		fixture.rotation.Use(0, watched)
		fixture.network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
			_ = http.NewResponseController(response).Flush()
			<-request.Context().Done()
		})
		response, err := fixture.client().Get("http://site.example/")
		if err != nil {
			test.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		_ = (<-watched.made).SetReadDeadline(time.Unix(1, 0)) // which looks like any other failure
		if _, err := io.ReadAll(response.Body); err == nil {
			test.Error("half a page was taken for all of it")
		}
		fixture.expectFailures("Germany: the connection to site.example:80 broke off (1)")
	})
}

func TestUDP(test *testing.T) {
	fixture := newFixture(test, false, places...)
	server := socks5.Address{Host: "9.9.9.9", Port: 53}
	fixture.network.AddUDPServer(server.String(), func(question []byte) []byte { return append([]byte("answer to "), question...) })
	program, reply, relay := fixture.ask(socks5.Associate, socks5.Address{})
	if reply != socks5.Succeeded || relay.Host != "127.0.0.1" {
		test.Fatalf("reply = %d, %v", reply, relay)
	}
	packets, err := net.Dial("udp", relay.String())
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = packets.Close() }()
	stranger, err := net.Dial("udp", relay.String())
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = stranger.Close() }()
	_ = packets.SetDeadline(time.Now().Add(longestWait))
	exchange := func(question string) string {
		datagram, err := socks5.AppendDatagram(nil, server, []byte(question))
		if err != nil {
			test.Fatal(err)
		}
		if _, err := packets.Write(datagram); err != nil {
			test.Fatal(err)
		}
		buffer := make([]byte, 1<<10)
		length, err := packets.Read(buffer)
		if err != nil {
			test.Fatal(err)
		}
		source, contents, err := socks5.ParseDatagram(buffer[:length])
		if err != nil || source != server {
			test.Errorf("received from %v, %v", source, err)
		}
		return string(contents)
	}
	if answer := exchange("first"); answer != "answer to first" {
		test.Errorf("received %q", answer)
	}
	foreign, _ := socks5.AppendDatagram(nil, server, []byte("from someone else"))
	_, _ = stranger.Write(foreign)
	local, _ := socks5.AppendDatagram(nil, socks5.Address{Host: "192.168.1.1", Port: 53}, []byte("question"))
	_, _ = packets.Write(local)
	if answer := exchange("second"); answer != "answer to second" {
		test.Errorf("received %q", answer)
	}
	fixture.expectFailures(fixture.monitor.Status().Connections[0].Place +
		`: "192.168.1.1" is on this computer or your own network, which URnetwork can't reach (1)`)
	if live := fixture.monitor.Status().Connections; len(live) != 1 || live[0].Target != "9.9.9.9:53 (UDP)" {
		test.Errorf("connections = %+v", live)
	}
	fixture.rotation.Suspend()
	if _, err := program.Read(make([]byte, 1)); err == nil {
		test.Error("the relay outlived its place")
	}
	fixture.expectConnections(0)
}

func TestUDPOnlyFromTheAnnouncedPort(test *testing.T) {
	server := socks5.Address{Host: "9.9.9.9", Port: 53}
	question, err := socks5.AppendDatagram(nil, server, []byte("question"))
	if err != nil {
		test.Fatal(err)
	}
	for name, testCase := range map[string]struct {
		announce      func(port uint16) socks5.Address
		strangerFirst bool
	}{
		"its address":         {func(port uint16) socks5.Address { return socks5.Address{Host: "127.0.0.1", Port: port} }, true},
		"only its port":       {func(port uint16) socks5.Address { return socks5.Address{Port: port} }, true},
		"nothing":             {func(uint16) socks5.Address { return socks5.Address{} }, false},
		"a website's address": {func(uint16) socks5.Address { return server }, false},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, false, "Germany")
			fixture.network.AddUDPServer(server.String(), func(question []byte) []byte { return question })
			open := func() *net.UDPConn {
				packets, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					test.Fatal(err)
				}
				test.Cleanup(func() { _ = packets.Close() })
				_ = packets.SetDeadline(time.Now().Add(longestWait))
				return packets
			}
			program, stranger := open(), open()
			_, reply, relay := fixture.ask(socks5.Associate, testCase.announce(program.LocalAddr().(*net.UDPAddr).AddrPort().Port()))
			if reply != socks5.Succeeded {
				test.Fatalf("reply = %d", reply)
			}
			target := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(relay.String()))
			senders := []*net.UDPConn{program}
			if testCase.strangerFirst {
				senders = []*net.UDPConn{stranger, program}
			}
			for _, sender := range senders {
				if _, err := sender.WriteTo(question, target); err != nil {
					test.Fatal(err)
				}
			}
			if _, _, err := program.ReadFrom(make([]byte, 1<<10)); err != nil {
				test.Errorf("the program got no answer: %v", err)
			}
		})
	}
}

func TestRubbishBeforeTheFirstDatagram(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	server := socks5.Address{Host: "9.9.9.9", Port: 53}
	fixture.network.AddUDPServer(server.String(), func(question []byte) []byte { return question })
	_, _, relay := fixture.ask(socks5.Associate, socks5.Address{})
	question, err := socks5.AppendDatagram(nil, server, []byte("question"))
	if err != nil {
		test.Fatal(err)
	}
	for _, contents := range [][]byte{[]byte("x"), question} {
		packets, err := net.Dial("udp", relay.String())
		if err != nil {
			test.Fatal(err)
		}
		defer func() { _ = packets.Close() }()
		_ = packets.SetDeadline(time.Now().Add(longestWait))
		if _, err := packets.Write(contents); err != nil {
			test.Fatal(err)
		}
		if len(contents) < len(question) {
			continue // because that is another program
		}
		if _, err := packets.Read(make([]byte, 1<<10)); err != nil {
			test.Errorf("the program got no answer: %v", err)
		}
	}
}

func TestUDPEndsWithTheProgram(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	program, reply, _ := fixture.ask(socks5.Associate, socks5.Address{})
	if reply != socks5.Succeeded {
		test.Fatalf("reply = %d", reply)
	}
	fixture.expectConnections(1)
	_ = program.Close()
	fixture.expectConnections(0)
	fixture.expectFailures()
}

func TestNamesFromProgramsCannotDisturbTheTerminal(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	evil := socks5.Address{Host: "evil\x1b[2J.example", Port: 80}
	fixture.ask(socks5.Connect, evil)
	_, _, relay := fixture.ask(socks5.Associate, socks5.Address{})
	packets, err := net.Dial("udp", relay.String())
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = packets.Close() }()
	datagram, err := socks5.AppendDatagram(nil, evil, nil)
	if err != nil {
		test.Fatal(err)
	}
	_, _ = packets.Write(datagram)
	fixture.eventually("the name", func() bool {
		live := fixture.monitor.Status().Connections
		return len(live) == 1 && live[0].Target == "evil[2J.example:80 (UDP)"
	}, func() any { return fmt.Sprintf("%+v", fixture.monitor.Status().Connections) })
	if failures := strings.Join(fixture.failures(), "\n"); failures == "" || strings.Contains(failures, "\x1b") {
		test.Errorf("failures = %q", failures)
	}
}

func TestPlacesWithoutUDP(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	fixture.rotation.Use(0, stuckDialer{})
	if _, reply, _ := fixture.ask(socks5.Associate, socks5.Address{}); reply != socks5.CommandNotSupported {
		test.Errorf("reply = %d", reply)
	}
}

func TestTheSameFailureIsCounted(test *testing.T) {
	fixture := newFixture(test, false, "Germany")
	for range 3 {
		if _, reply, _ := fixture.ask(socks5.Connect, socks5.Address{Host: "missing.example", Port: 80}); reply != socks5.HostUnreachable {
			test.Errorf("reply = %d", reply)
		}
	}
	fixture.expectFailures(`Germany: there's nothing called "missing.example" on the Internet. Check the address (3)`)
}

func TestListenSkipsTakenPorts(test *testing.T) {
	first, port, err := mux.Listen(test.Context(), 20000)
	if err != nil {
		test.Fatal(err)
	}
	defer closeListeners(first)
	second, nextPort, err := mux.Listen(test.Context(), port)
	if err != nil {
		test.Fatal(err)
	}
	defer closeListeners(second)
	if nextPort <= port {
		test.Errorf("two proxies share port %d", port)
	}
	for _, listener := range first {
		address := listener.Addr().(*net.TCPAddr)
		if !address.IP.IsLoopback() || address.Port != port {
			test.Errorf("listening on %v, want only this computer at port %d", address, port)
		}
	}
}

func closeListeners(listeners []net.Listener) {
	for _, listener := range listeners {
		_ = listener.Close()
	}
}

func TestWhyAPortCannotBeUsed(test *testing.T) {
	refused := func(problem error) error {
		return &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", problem)}
	}
	for _, testCase := range []struct {
		port    int
		problem error
		want    string
	}{
		{80, refused(syscall.EACCES), "couldn't listen on port 80, because this computer keeps the ports below 1024 for administrators. " +
			"Choose a higher one, such as `--port 1080`"},
		{8080, refused(syscall.EACCES), "couldn't listen on port 8080: listen tcp: bind: " + syscall.EACCES.Error()},
		{80, refused(syscall.EADDRNOTAVAIL), "couldn't listen on port 80: listen tcp: bind: " + syscall.EADDRNOTAVAIL.Error()},
	} {
		if err := mux.ExplainPort(testCase.port, testCase.problem); err.Error() != testCase.want {
			test.Errorf("port %d: %v, want %s", testCase.port, err, testCase.want)
		}
	}
}

func TestListenStopsWithItsContext(test *testing.T) {
	ctx, cancel := context.WithCancel(test.Context())
	cancel()
	if listeners, _, err := mux.Listen(ctx, 20000); !errors.Is(err, context.Canceled) || len(listeners) != 0 {
		closeListeners(listeners)
		test.Errorf("Listen = %v, %v, want no listeners", listeners, err)
	}
}

func TestListenStopsAtTheLastPort(test *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:65535")
	if err != nil {
		test.Skip("something else has the last port")
	}
	defer func() { _ = taken.Close() }()
	if _, _, err := mux.Listen(test.Context(), 65535); err == nil || err.Error() != "every port from 65535 up is taken" {
		test.Errorf("error = %v", err)
	}
}
