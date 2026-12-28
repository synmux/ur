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

	"github.com/synmux/ur/internal/tunnel"
	"github.com/synmux/ur/internal/tunnel/tunneltest"
)

const (
	token        = "SecretToken"
	hostProxy    = "https://secrettoken.connect.proxy.example:8443"
	accountProxy = "https://" + token + ":@connect.proxy.example:8443"
)

func newDialer(test *testing.T, network *tunneltest.Network, proxyURL string, options ...tunnel.Option) tunnel.Dialer {
	test.Helper()
	options = append([]tunnel.Option{tunnel.WithRootCAs(network.RootCAs()), tunnel.WithDialContext(network.Dial)}, options...)
	dialer, err := tunnel.NewHTTPS(proxyURL, options...)
	if err != nil {
		test.Fatal(err)
	}
	return dialer
}

func TestServersThatSpeakFirst(test *testing.T) {
	network := tunneltest.New(test)
	network.AddServer("mail.example:993", "* OK ready\r\n", func(client net.Conn) {
		request, _ := io.ReadAll(client)
		_, _ = client.Write(append([]byte("got "), request...))
	})
	for _, proxyURL := range []string{hostProxy, accountProxy} {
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
}

func TestAddressesThatNeverReachTheProxy(test *testing.T) {
	network := tunneltest.New(test)
	var local *tunnel.LocalHostError
	var mail *tunnel.MailPortError
	dialer := newDialer(test, network, hostProxy)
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
	network.Refuse("late.example:993", http.StatusGatewayTimeout, "")
	network.Refuse("exitless.example:443", http.StatusServiceUnavailable, "Proxy device has no exit: network is unreachable")
	network.Refuse("other.example:443", http.StatusForbidden, "Not authorized")
	network.Refuse("free.example:443", http.StatusForbidden, "Hosted proxies need a plan that this network doesn't have.")
	cases := []struct {
		address, want string
		failure       tunnel.Failure
	}{
		{"missing.example:443", `there's no website at "missing.example"`, tunnel.Unreachable},
		{"refused.example:443", "refused.example:443 refused the connection", tunnel.Refused},
		{"gone.example:443", "the proxy doesn't exist any more", tunnel.ProxyGone},
		{"ended.example:443", "the proxy doesn't exist any more", tunnel.ProxyGone},
		{"late.example:22", "URnetwork couldn't reach late.example:22 in time. It blocks most ports below 1024, so port 22 may never work", tunnel.Unreachable},
		{"exitless.example:443", "URnetwork has no connection to use there", tunnel.NoExit},
		{"other.example:443", "URnetwork couldn't connect to other.example (HTTP 403)", tunnel.OtherFailure},
		{"free.example:443", "hosted proxies are part of URnetwork's Pro plan", tunnel.NeedsPro},
		{"late.example:993", "URnetwork couldn't reach late.example in time. Try again in a minute", tunnel.Unreachable},
	}
	for _, testCase := range cases {
		_, err := newDialer(test, network, hostProxy).DialContext(test.Context(), "tcp", testCase.address)
		var failed *tunnel.Error
		if !errors.As(err, &failed) || failed.Failure != testCase.failure || !strings.HasPrefix(err.Error(), testCase.want) {
			test.Errorf("%s = %v, want %q of kind %d", testCase.address, err, testCase.want, testCase.failure)
		}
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
	for _, proxyURL := range []string{hostProxy, accountProxy} {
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
	dialer := newDialer(test, network, hostProxy, tunnel.WithTimeout(200*time.Millisecond))
	if _, err := dialer.DialContext(test.Context(), "tcp", "site.example:443"); err == nil || err.Error() != "the proxy took too long to answer" {
		test.Errorf("error = %v", err)
	}
	ctx, cancel := context.WithCancel(test.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := newDialer(test, network, hostProxy).DialContext(ctx, "tcp", "site.example:443"); !errors.Is(err, context.Canceled) {
		test.Errorf("cancelling = %v, want context.Canceled", err)
	}
}

func TestProxyAddressesAreCheckedWithoutRepeatingThem(test *testing.T) {
	for _, proxyURL := range []string{
		"", "https://", "http://secrettoken.proxy.example", "https://secrettoken.proxy example:%zz", "https://secrettoken.%80.example",
		"socks5h://secrettoken:x@proxy.example:1080",
	} {
		if _, err := tunnel.NewHTTPS(proxyURL); err == nil || strings.Contains(err.Error(), "secrettoken") {
			test.Errorf("NewHTTPS(%q) = %v, want an error without the address", proxyURL, err)
		}
	}
}
