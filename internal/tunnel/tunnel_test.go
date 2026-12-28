package tunnel_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/tunnel"
	"github.com/synmux/ur/internal/tunnel/tunneltest"
)

const (
	token        = "SecretToken"
	hostProxy    = "https://secrettoken.connect.proxy.example:8443"
	accountProxy = "https://" + token + ":@connect.proxy.example:8443"
	socksProxy   = "socks5h://" + token + ":x@connect.proxy.example:1080"
)

func newDialer(test *testing.T, network *tunneltest.Network, proxyURL string, options ...tunnel.Option) tunnel.Dialer {
	test.Helper()
	options = append([]tunnel.Option{tunnel.WithRootCAs(network.RootCAs()), tunnel.WithDialContext(network.Dial)}, options...)
	var dialer tunnel.Dialer
	var err error
	if strings.HasPrefix(proxyURL, "https:") {
		dialer, err = tunnel.NewHTTPS(proxyURL, options...)
	} else {
		dialer, err = tunnel.NewSOCKS(proxyURL, options...)
	}
	if err != nil {
		test.Fatal(err)
	}
	return dialer
}

func associate(test *testing.T, network *tunneltest.Network) net.Conn {
	test.Helper()
	relay, err := newDialer(test, network, socksProxy).(*tunnel.SOCKS).Associate(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = relay.Close() })
	return relay
}

func TestServersThatSpeakFirst(test *testing.T) {
	network := tunneltest.New(test)
	network.AddServer("mail.example:993", "* OK ready\r\n", func(client net.Conn) {
		request, _ := io.ReadAll(client)
		_, _ = client.Write(append([]byte("got "), request...))
	})
	for _, proxyURL := range []string{hostProxy, accountProxy, socksProxy} {
		connection, err := newDialer(test, network, proxyURL).DialContext(test.Context(), "tcp", "mail.example:993")
		if err != nil {
			test.Fatal(err)
		}
		_, _ = io.WriteString(connection, "hello")
		if err := connection.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
			test.Error(err)
		}
		if received, err := io.ReadAll(connection); err != nil || string(received) != "* OK ready\r\ngot hello" {
			test.Errorf("%.6s received %q, %v", proxyURL, received, err)
		}
		_ = connection.Close()
	}
	tunnels := network.Tunnels()
	if len(tunnels) != 3 || tunnels[2].User != token || tunnels[2].Address != "mail.example:993" {
		test.Errorf("tunnels = %+v", tunnels)
	}
}

func TestAddressesThatNeverReachTheProxy(test *testing.T) {
	network := tunneltest.New(test)
	var local *tunnel.LocalHostError
	var mail *tunnel.MailPortError
	for _, proxyURL := range []string{hostProxy, socksProxy} {
		dialer := newDialer(test, network, proxyURL)
		for _, address := range []string{
			"localhost:80", "127.0.0.1:80", "[::1]:80", "[::ffff:10.0.0.1]:80", "192.168.1.1:443", "printer.local:631", "\uff11\uff12\uff17.0.0.1:80",
			// URnetwork reads other full stops as dots, and leaves out characters that nobody can see.
			"a.printer\u3002local:80", "a.printer\uff61local\u3002:80", "127.0\u30020.1:80", "printer.loc\u00adal:80", "printer.lo\u200bcal:80",
		} {
			if _, err := dialer.DialContext(test.Context(), "tcp", address); !errors.As(err, &local) {
				test.Errorf("%s = %v, want LocalHostError", address, err)
			}
		}
		for _, address := range []string{"mail.example:25", "mail.example:025", "93.184.215.14:25"} {
			if _, err := dialer.DialContext(test.Context(), "tcp", address); !errors.As(err, &mail) {
				test.Errorf("%s = %v, want MailPortError", address, err)
			}
		}
		for _, address := range []string{
			"site.example", "site.example:0", "site.example:65536", "site.example:http", ":80", "a b.example:80",
			"site.example\r\nHost: other.example:80", "site.example/:80", "127.1:80", "site.example%lo:80",
		} {
			if _, err := dialer.DialContext(test.Context(), "tcp", address); err == nil {
				test.Errorf("%q was accepted", address)
			}
		}
	}
	if tunnels := network.Tunnels(); len(tunnels) != 0 {
		test.Errorf("the proxy was asked for %+v", tunnels)
	}
}

func TestFailures(test *testing.T) {
	network := tunneltest.New(test)
	network.Refuse("refused.example:443", http.StatusBadGateway, "dial tcp: connection refused")
	network.Refuse("gone.example:443", http.StatusBadGateway, "Proxy device does not exist.")
	network.Refuse("ended.example:443", http.StatusGatewayTimeout, "Signed token is no longer active.")
	network.Refuse("late.example:22", http.StatusGatewayTimeout, "context deadline exceeded")
	network.HangUp("late.example:80")
	network.HangUp("late.example:993")
	network.HangUp("late.example:23")
	network.Refuse("exitless.example:443", http.StatusServiceUnavailable, "Proxy device has no exit: network is unreachable")
	network.Refuse("other.example:443", http.StatusForbidden, "Not authorized")
	network.Refuse("free.example:443", http.StatusForbidden, "Hosted proxies need a plan that this network doesn't have.")
	network.RefuseOverSOCKS("refused.example:80", socks5.ConnectionRefused)
	network.RefuseOverSOCKS("exitless.example:80", socks5.NetworkUnreachable)
	network.RefuseOverSOCKS("other.example:80", socks5.GeneralFailure)
	cases := []struct {
		proxyURL, address, want string
		failure                 tunnel.Failure
	}{
		{hostProxy, "missing.example:443", `there's no website at "missing.example"`, tunnel.Unreachable},
		{hostProxy, "refused.example:443", "refused.example:443 refused the connection", tunnel.Refused},
		{hostProxy, "gone.example:443", "the proxy doesn't exist any more", tunnel.ProxyGone},
		{hostProxy, "ended.example:443", "the proxy doesn't exist any more", tunnel.ProxyGone},
		{hostProxy, "late.example:22", "URnetwork couldn't reach late.example:22 in time. It blocks most ports below 1024, so port 22 may never work", tunnel.Unreachable},
		{hostProxy, "exitless.example:443", "URnetwork has no connection to use there", tunnel.NoExit},
		{hostProxy, "other.example:443", "URnetwork couldn't connect to other.example (HTTP 403)", tunnel.OtherFailure},
		{hostProxy, "free.example:443", "hosted proxies are part of URnetwork's Pro plan", tunnel.NeedsPro},
		{socksProxy, "missing.example:80", "URnetwork couldn't reach missing.example:80", tunnel.Unreachable},
		{socksProxy, "refused.example:80", "refused.example:80 refused the connection", tunnel.Refused},
		{socksProxy, "late.example:80", "URnetwork couldn't reach late.example in time. Try again in a minute", tunnel.Unreachable},
		{socksProxy, "late.example:993", "URnetwork couldn't reach late.example in time. Try again in a minute", tunnel.Unreachable},
		{socksProxy, "late.example:23", "URnetwork couldn't reach late.example:23 in time. It blocks most ports below 1024, so port 23 may never work", tunnel.Unreachable},
		{socksProxy, "exitless.example:80", "URnetwork has no connection to use there", tunnel.NoExit},
		{socksProxy, "other.example:80", "URnetwork couldn't connect to other.example:80 (SOCKS answer 1)", tunnel.OtherFailure},
	}
	for _, testCase := range cases {
		_, err := newDialer(test, network, testCase.proxyURL).DialContext(test.Context(), "tcp", testCase.address)
		var failed *tunnel.Error
		if !errors.As(err, &failed) || failed.Failure != testCase.failure || !strings.HasPrefix(err.Error(), testCase.want) {
			test.Errorf("%.6s to %s = %v, want %q of kind %d", testCase.proxyURL, testCase.address, err, testCase.want, testCase.failure)
		}
	}
	network.RefuseSignIns()
	_, err := newDialer(test, network, socksProxy).DialContext(test.Context(), "tcp", "site.example:80")
	var failed *tunnel.Error
	if !errors.As(err, &failed) || failed.Failure != tunnel.ProxyGone || !strings.HasPrefix(err.Error(), "URnetwork refused the proxy. ") {
		test.Errorf("a refused sign-in = %v", err)
	}
}

func TestUntrustedProxy(test *testing.T) {
	network := tunneltest.New(test)
	dialer, err := tunnel.NewHTTPS(hostProxy, tunnel.WithDialContext(network.Dial))
	if err != nil {
		test.Fatal(err)
	}
	_, err = dialer.DialContext(test.Context(), "tcp", "site.example:443")
	if err == nil || !strings.HasPrefix(err.Error(), "couldn't connect to the proxy: ") || strings.Contains(err.Error(), "secrettoken") {
		test.Errorf("error = %v, want one about the proxy without its token", err)
	}
	if len(network.Tunnels()) != 0 {
		test.Error("the proxy was used although its certificate can't be trusted")
	}
}

func TestSecretsAreTakenOut(test *testing.T) {
	network := tunneltest.New(test)
	network.Refuse("control.example:443", http.StatusForbidden, "Secret\x1bToken and Secret\u202eToken may not")
	network.Refuse("password.example:443", http.StatusForbidden, "hunter2 may not")
	for address, proxyURL := range map[string]string{
		"control.example:443":  hostProxy,
		"password.example:443": "https://hunter:hunter2@connect.proxy.example:8443",
	} {
		_, err := newDialer(test, network, proxyURL).DialContext(test.Context(), "tcp", address)
		if err == nil || !strings.HasSuffix(err.Error(), "the proxy may not") || strings.Contains(err.Error(), "ecret") {
			test.Errorf("%s = %v, want an error without the secret", address, err)
		}
	}
	network.FailDial(errors.New("no route for secrettoken"))
	for _, proxyURL := range []string{hostProxy, accountProxy, socksProxy} {
		_, err := newDialer(test, network, proxyURL).DialContext(test.Context(), "tcp", "site.example:443")
		if err == nil || err.Error() != "couldn't connect to the proxy: no route for the proxy" {
			test.Errorf("%.6s = %v, want an error without the token", proxyURL, err)
		}
	}
}

func TestEndlessRefusal(test *testing.T) {
	network := tunneltest.New(test)
	network.RefuseEndlessly("site.example:443", http.StatusForbidden, "no ")
	started := time.Now()
	_, err := newDialer(test, network, hostProxy, tunnel.WithTimeout(5*time.Second)).DialContext(test.Context(), "tcp", "site.example:443")
	if err == nil || !strings.HasPrefix(err.Error(), "URnetwork couldn't connect to site.example (HTTP 403): no no ") {
		test.Errorf("error = %v", err)
	}
	if waited := time.Since(started); waited > 3*time.Second {
		test.Errorf("the refusal took %s, so ur read all of it", waited)
	}
}

func TestStuckProxy(test *testing.T) {
	network := tunneltest.New(test)
	network.IgnoreClients()
	for _, proxyURL := range []string{hostProxy, socksProxy} {
		dialer := newDialer(test, network, proxyURL, tunnel.WithTimeout(200*time.Millisecond))
		if _, err := dialer.DialContext(test.Context(), "tcp", "site.example:443"); err == nil || err.Error() != "the proxy took too long to answer" {
			test.Errorf("%.6s = %v", proxyURL, err)
		}
		ctx, cancel := context.WithCancel(test.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		if _, err := newDialer(test, network, proxyURL).DialContext(ctx, "tcp", "site.example:443"); !errors.Is(err, context.Canceled) {
			test.Errorf("cancelling %.6s = %v, want context.Canceled", proxyURL, err)
		}
	}
}

func TestProxyAddressesAreCheckedWithoutRepeatingThem(test *testing.T) {
	for _, proxyURL := range []string{
		"", "https://", "http://secrettoken.proxy.example", "https://secrettoken.proxy example:%zz", "https://secrettoken.%80.example",
		"socks5h://", "socks5h://proxy.example:1080", "socks5h://secrettoken:%zz@proxy.example",
	} {
		if _, err := tunnel.NewHTTPS(proxyURL); err == nil || strings.Contains(err.Error(), "secrettoken") {
			test.Errorf("NewHTTPS(%q) = %v, want an error without the address", proxyURL, err)
		}
		if _, err := tunnel.NewSOCKS(proxyURL); err == nil || strings.Contains(err.Error(), "secrettoken") {
			test.Errorf("NewSOCKS(%q) = %v, want an error without the address", proxyURL, err)
		}
	}
}

func TestUDP(test *testing.T) {
	network := tunneltest.New(test)
	network.AddUDPServer("9.9.9.9:53", func(question []byte) []byte { return append([]byte("answer to "), question...) })
	relay := associate(test, network)
	server := socks5.Address{Host: "9.9.9.9", Port: 53}
	question, err := socks5.AppendDatagram(nil, server, []byte("question"))
	if err != nil {
		test.Fatal(err)
	}
	if _, err := relay.Write(question); err != nil {
		test.Fatal(err)
	}
	buffer := make([]byte, 1<<10)
	_ = relay.SetReadDeadline(time.Now().Add(5 * time.Second))
	length, err := relay.Read(buffer)
	if err != nil {
		test.Fatal(err)
	}
	if source, contents, err := socks5.ParseDatagram(buffer[:length]); err != nil || source != server || string(contents) != "answer to question" {
		test.Errorf("received %v, %q, %v", source, contents, err)
	}
}

func TestWhereDatagramsGo(test *testing.T) {
	proxyAddress := &net.TCPAddr{IP: net.IPv4(203, 0, 113, 7), Port: 1080}
	for answered, want := range map[string]string{
		"198.51.100.9":        "198.51.100.9:5000",
		"::ffff:198.51.100.9": "198.51.100.9:5000",
		"2606:4700::1":        "[2606:4700::1]:5000",
		// These mean nothing outside the proxy's own network.
		"0.0.0.0":          "203.0.113.7:5000",
		"10.0.0.2":         "203.0.113.7:5000",
		"::ffff:10.0.0.2":  "203.0.113.7:5000",
		"::ffff:127.0.0.1": "203.0.113.7:5000",
		"::1":              "203.0.113.7:5000",
		"proxy.example":    "203.0.113.7:5000",
	} {
		if relay := tunnel.RelayAddress(socks5.Address{Host: answered, Port: 5000}, proxyAddress); relay.String() != want {
			test.Errorf("after the answer %s, datagrams go to %s, want %s", answered, relay, want)
		}
	}
}

func TestRelaysThatCannotBeReached(test *testing.T) {
	for name, address := range map[string]socks5.Address{
		"no port":                      {Host: "198.51.100.9"},
		"IPv6 from an IPv4 connection": {Host: "2606:4700::1", Port: 5000},
	} {
		network := tunneltest.New(test)
		network.SetRelayAddress(address)
		relay, err := newDialer(test, network, socksProxy).(*tunnel.SOCKS).Associate(test.Context())
		if err == nil || err.Error() != "couldn't send a UDP datagram to the proxy" {
			test.Errorf("%s: %v, %v, want an error", name, relay, err)
		}
	}
}

func TestDatagramsThatNeverReachTheProxy(test *testing.T) {
	network := tunneltest.New(test)
	relay := associate(test, network)
	var local *tunnel.LocalHostError
	var mail *tunnel.MailPortError
	for name, sending := range map[string]struct {
		address socks5.Address
		length  int
		target  any
	}{
		"local address": {socks5.Address{Host: "192.168.1.1", Port: 53}, 1, &local},
		"mail port":     {socks5.Address{Host: "mail.example", Port: 25}, 1, &mail},
		"too large":     {socks5.Address{Host: "9.9.9.9", Port: 53}, tunnel.MaximumDatagram + 1, nil},
	} {
		datagram, err := socks5.AppendDatagram(nil, sending.address, make([]byte, sending.length))
		if err != nil {
			test.Fatal(err)
		}
		if _, err := relay.Write(datagram); err == nil || (sending.target != nil && !errors.As(err, sending.target)) {
			test.Errorf("%s = %v, want a refusal", name, err)
		}
	}
	if _, err := relay.Write([]byte("nonsense")); err == nil {
		test.Error("a datagram without an address was sent")
	}
	if tunnels := network.Tunnels(); len(tunnels) != 1 { // for the relay itself
		test.Errorf("the proxy was asked for %+v", tunnels)
	}
}

func TestUDPEndsWithTheProxy(test *testing.T) {
	network := tunneltest.New(test)
	proxySide := make(chan net.Conn, 1)
	dial := func(ctx context.Context, kind, address string) (net.Conn, error) {
		connection, err := network.Dial(ctx, kind, address)
		if err == nil {
			proxySide <- connection
		}
		return connection, err
	}
	relay, err := newDialer(test, network, socksProxy, tunnel.WithDialContext(dial)).(*tunnel.SOCKS).Associate(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	_ = (<-proxySide).Close()
	_ = relay.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := relay.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		test.Errorf("reading after the end = %v, want net.ErrClosed", err)
	}
}

func TestProxyWithoutUDP(test *testing.T) {
	network := tunneltest.New(test)
	network.RefuseUDP()
	_, err := newDialer(test, network, socksProxy).(*tunnel.SOCKS).Associate(test.Context())
	if err == nil || err.Error() != "URnetwork's proxy doesn't carry UDP" {
		test.Errorf("error = %v", err)
	}
}
