package exit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

const longestAnswer = 10 * time.Second

func associate(test *testing.T, current *exit.Exit) net.Conn {
	test.Helper()
	relay, err := current.Associate(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = relay.Close() })
	return relay
}

func datagramFor(test *testing.T, server socks5.Address, contents string) []byte {
	test.Helper()
	datagram, err := socks5.AppendDatagram(nil, server, []byte(contents))
	if err != nil {
		test.Fatal(err)
	}
	return datagram
}

func send(test *testing.T, relay net.Conn, server socks5.Address, contents string) {
	test.Helper()
	if _, err := relay.Write(datagramFor(test, server, contents)); err != nil {
		test.Fatalf("sending to %v: %v", server, err)
	}
}

func receive(test *testing.T, relay net.Conn) (source socks5.Address, contents string) {
	test.Helper()
	buffer := make([]byte, 1<<16)
	length, err := relay.Read(buffer)
	if err != nil {
		test.Fatal(err)
	}
	source, received, err := socks5.ParseDatagram(buffer[:length])
	if err != nil {
		test.Fatal(err)
	}
	return source, string(received)
}

// waitForFailure sends to a server until ur says why that doesn't work.
func waitForFailure(test *testing.T, relay net.Conn, server socks5.Address) error {
	test.Helper()
	for deadline := time.Now().Add(longestAnswer); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if _, err := relay.Write(datagramFor(test, server, "question")); err != nil {
			return err
		}
	}
	test.Fatalf("sending to %v never failed", server)
	return nil
}

func TestUDPReachesSeveralServers(test *testing.T) {
	current, sites := newExit(test)
	answerFrom := func(name string) func([]byte) []byte {
		return func(question []byte) []byte { return append([]byte(name+" got "), question...) }
	}
	servers := map[socks5.Address]string{
		{Host: "9.9.9.9", Port: 53}:             "9.9.9.9",
		{Host: "2620:fe::fe", Port: 53}:         "2620:fe::fe",
		{Host: "time.example", Port: 123}:       websitetest.NamedUDPServerIP, // as programs expect
		{Host: "other-time.example", Port: 124}: websitetest.NamedUDPServerIP,
	}
	relay := associate(test, current)
	want := map[string]bool{}
	for server, address := range servers {
		sites.AddUDPServer(server.String(), answerFrom(server.Host))
		send(test, relay, server, "a question")
		want[fmt.Sprintf("%s: %s got a question", socks5.Address{Host: address, Port: server.Port}, server.Host)] = true
	}
	for range servers {
		source, contents := receive(test, relay)
		answer := fmt.Sprintf("%s: %s", source, contents)
		if !want[answer] {
			test.Errorf("received %q, want one of %v", answer, want)
		}
		delete(want, answer)
	}

	server := socks5.Address{Host: "time.example", Port: 123}
	send(test, relay, server, "another question")
	if _, contents := receive(test, relay); contents != "time.example got another question" {
		test.Errorf("received %q", contents)
	}
	if reached := sites.Connections(); len(reached) != len(servers) {
		test.Errorf("ur opened %+v, want one way to each server", reached)
	}
}

func TestUDPFailuresComeWithTheNextDatagram(test *testing.T) {
	current, sites := newExit(test)
	relay := associate(test, current)
	missing := socks5.Address{Host: "missing.example", Port: 53}
	refused := socks5.Address{Host: "192.0.2.1", Port: 53}
	sites.Refuse(refused.String())
	for range 2 { // and after that, ur tries again
		if err := waitForFailure(test, relay, missing); !strings.Contains(err.Error(), `there's nothing called "missing.example" on the Internet`) {
			test.Errorf("error = %v", err)
		}
		if err := waitForFailure(test, relay, refused); !strings.Contains(err.Error(), "refused") {
			test.Errorf("error = %v", err)
		}
	}
}

func TestUDPRefusesWhatTCPRefuses(test *testing.T) {
	current, sites := newExit(test)
	relay := associate(test, current)
	var local *websites.LocalHostError
	if _, err := relay.Write(datagramFor(test, socks5.Address{Host: "192.168.1.1", Port: 53}, "question")); !errors.As(err, &local) {
		test.Errorf("a local address = %v", err)
	}
	var mail *websites.MailPortError
	if _, err := relay.Write(datagramFor(test, socks5.Address{Host: "mail.example", Port: 25}, "question")); !errors.As(err, &mail) {
		test.Errorf("port 25 = %v", err)
	}
	if _, err := relay.Write([]byte("nonsense")); err == nil {
		test.Error("ur sent nonsense somewhere")
	}
	if reached := sites.Connections(); len(reached) != 0 {
		test.Errorf("%+v reached URnetwork", reached)
	}
}

func TestUDPToANameWithOnlyIPv6(test *testing.T) {
	_, sites := newExit(test)
	server := socks5.Address{Host: "six.example", Port: 53}
	sites.AddUDPServer(server.String(), bytes.Clone)
	var kinds []string
	device := &dialDevice{dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		kinds = append(kinds, network)
		if network != "udp6" {
			return nil, &net.DNSError{Err: "no such host", Name: "six.example", IsNotFound: true}
		}
		return sites.Dial(ctx, "six", network, address)
	}}
	relay := associate(test, exit.New(device, time.Now))
	send(test, relay, server, "question")
	if _, contents := receive(test, relay); contents != "question" || !slices.Equal(kinds, []string{"udp4", "udp6"}) {
		test.Errorf("received %q over %q", contents, kinds)
	}
}

func TestUDPSaysWhatIPv6Answers(test *testing.T) {
	device := &dialDevice{dial: func(_ context.Context, network, _ string) (net.Conn, error) {
		if network == "udp6" {
			return nil, &net.OpError{Op: "connect", Net: network, Err: errors.New("connection was refused")}
		}
		return nil, &net.DNSError{Err: "no such host", Name: "six.example", IsNotFound: true}
	}}
	relay := associate(test, exit.New(device, time.Now))
	err := waitForFailure(test, relay, socks5.Address{Host: "six.example", Port: 53})
	if err.Error() != "six.example:53 refused the connection" {
		test.Errorf("error = %v", err)
	}
}

// slowClosing is a connection that takes a while to close.
type slowClosing struct {
	net.Conn
	canClose <-chan struct{}
}

func (slow *slowClosing) Close() error {
	<-slow.canClose
	return slow.Conn.Close()
}

func TestUDPDoesNotUseAWayThatIsClosing(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		canClose := make(chan struct{})
		defer close(canClose)
		var servers []net.Conn
		device := &dialDevice{dial: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			servers = append(servers, server)
			return &slowClosing{Conn: client, canClose: canClose}, nil
		}}
		relay := associate(test, exit.New(device, time.Now))
		address := socks5.Address{Host: "9.9.9.9", Port: 53}
		for index := range 2 {
			send(test, relay, address, "question")
			synctest.Wait()
			if len(servers) != index+1 {
				test.Fatalf("ur opened %d ways, want %d", len(servers), index+1)
			}
			if _, err := servers[index].Read(make([]byte, 100)); err != nil {
				test.Fatal(err)
			}
			_ = servers[index].Close()
			synctest.Wait()
		}
	})
}

func TestUDPReplacesAWayThatIsClosingInItsOwnRoom(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		canClose := make(chan struct{})
		defer close(canClose)
		var servers []net.Conn
		device := &dialDevice{dial: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			servers = append(servers, server)
			return &slowClosing{Conn: client, canClose: canClose}, nil
		}}
		relay := associate(test, exit.New(device, time.Now))
		exchange := func(number int) {
			send(test, relay, socks5.Address{Host: "9.9.9.9", Port: uint16(1000 + number)}, "question")
			synctest.Wait()
			time.Sleep(time.Millisecond)
		}
		for number := range 256 {
			exchange(number)
		}
		_ = servers[255].Close()
		synctest.Wait()
		exchange(255)
		if len(servers) != 257 {
			test.Errorf("ur opened %d ways, want 257", len(servers))
		}
		exchange(0) // which was silent for longest
		if len(servers) != 257 {
			test.Error("ur closed the way to another server, although there was room")
		}
	})
}

// echoServers is a device where every server for UDP sends back what it gets. It
// works without a real network, so that a test can turn the clock.
type echoServers struct {
	mutex  sync.Mutex
	opened []string
	open   int
}

func (servers *echoServers) device() *dialDevice {
	return &dialDevice{dial: func(_ context.Context, _, address string) (net.Conn, error) {
		client, server := net.Pipe()
		servers.mutex.Lock()
		defer servers.mutex.Unlock()
		servers.opened = append(servers.opened, address)
		servers.open++
		go func() {
			_, _ = io.Copy(server, server)
			servers.mutex.Lock()
			defer servers.mutex.Unlock()
			servers.open--
		}()
		return client, nil
	}}
}

func (servers *echoServers) counts() (opened, open int) {
	servers.mutex.Lock()
	defer servers.mutex.Unlock()
	return len(servers.opened), servers.open
}

func TestUDPForgetsSilentServers(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		var servers echoServers
		relay := associate(test, exit.New(servers.device(), time.Now))
		server := socks5.Address{Host: "9.9.9.9", Port: 53}
		exchange := func() {
			send(test, relay, server, "question")
			if source, contents := receive(test, relay); source != server || contents != "question" {
				test.Errorf("received %q from %v", contents, source)
			}
		}
		for range 3 {
			exchange()
			time.Sleep(119 * time.Second)
		}
		if opened, open := servers.counts(); opened != 1 || open != 1 {
			test.Errorf("ur opened %d ways to a busy server, and has %d", opened, open)
		}
		time.Sleep(2 * time.Second)
		if _, open := servers.counts(); open != 0 {
			test.Error("ur still has a way to a server that has been silent for 2 minutes")
		}
		exchange()
		if opened, _ := servers.counts(); opened != 2 {
			test.Errorf("ur opened %d ways, want a second one after the silence", opened)
		}
	})
}

func TestUDPMakesRoomForAnotherServer(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		var servers echoServers
		relay := associate(test, exit.New(servers.device(), time.Now))
		server := func(number int) socks5.Address { return socks5.Address{Host: "9.9.9.9", Port: uint16(1000 + number)} }
		exchange := func(number int) {
			send(test, relay, server(number), "question")
			receive(test, relay)
			time.Sleep(time.Millisecond)
		}
		for number := range 256 {
			exchange(number)
		}
		exchange(0) // so that 1 is the one that was silent for longest
		exchange(256)
		if opened, open := servers.counts(); opened != 257 || open != 256 {
			test.Errorf("ur opened %d ways and has %d, want 257 and 256", opened, open)
		}
		exchange(0)
		if opened, _ := servers.counts(); opened != 257 {
			test.Error("ur closed the way to a server that was in use")
		}
		exchange(1)
		if opened, open := servers.counts(); opened != 258 || open != 256 {
			test.Errorf("ur opened %d ways and has %d, want 258 and 256", opened, open)
		}
	})
}

func TestClosingUDPEndsEverything(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		var servers echoServers
		relay := associate(test, exit.New(servers.device(), time.Now))
		send(test, relay, socks5.Address{Host: "9.9.9.9", Port: 53}, "question")
		receive(test, relay)
		reading := make(chan error, 1)
		go func() {
			_, err := relay.Read(make([]byte, 10))
			reading <- err
		}()
		synctest.Wait()
		if err := relay.Close(); err != nil {
			test.Error(err)
		}
		if err := <-reading; !errors.Is(err, net.ErrClosed) {
			test.Errorf("reading = %v", err)
		}
		if _, err := relay.Write(datagramFor(test, socks5.Address{Host: "9.9.9.9", Port: 53}, "question")); !errors.Is(err, net.ErrClosed) {
			test.Errorf("writing = %v", err)
		}
		synctest.Wait()
		if _, open := servers.counts(); open != 0 {
			test.Errorf("%d ways are still open", open)
		}
		if err := relay.SetDeadline(time.Now()); !errors.Is(err, os.ErrNoDeadline) {
			test.Errorf("SetDeadline = %v", err)
		}
	})
}

func TestUDPAfterTheEnd(test *testing.T) {
	current, _ := newExit(test)
	ctx, cancel := context.WithCancel(test.Context())
	cancel()
	if _, err := current.Associate(ctx); !errors.Is(err, context.Canceled) {
		test.Errorf("Associate = %v", err)
	}
}
