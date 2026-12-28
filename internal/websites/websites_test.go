package websites_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/websites"
)

func TestCheckAddress(test *testing.T) {
	if host, port, err := websites.CheckAddress("site.example:443"); err != nil || host != "site.example" || port != 443 {
		test.Errorf("site.example:443 = %q, %d, %v", host, port, err)
	}
	var local *websites.LocalHostError
	for _, address := range []string{
		"localhost:80", "127.0.0.1:80", "[::1]:80", "[::ffff:10.0.0.1]:80", "192.168.1.1:443", "printer.local:631", "\uff11\uff12\uff17.0.0.1:80",
		// URnetwork reads other full stops as dots, and leaves out characters that nobody can see.
		"a.printer\u3002local:80", "a.printer\uff61local\u3002:80", "127.0\u30020.1:80", "printer.loc\u00adal:80", "printer.lo\u200bcal:80",
		"router:80", "240.0.0.1:80", // which have texts of their own
	} {
		if _, _, err := websites.CheckAddress(address); !errors.As(err, &local) {
			test.Errorf("%s = %v, want LocalHostError", address, err)
		}
	}
	var mail *websites.MailPortError
	for _, address := range []string{"mail.example:25", "mail.example:025", "93.184.215.14:25"} {
		if _, _, err := websites.CheckAddress(address); !errors.As(err, &mail) {
			test.Errorf("%s = %v, want MailPortError", address, err)
		}
	}
	for _, address := range []string{
		"site.example", "site.example:0", "site.example:65536", "site.example:http", ":80", "a b.example:80",
		"site.example\r\nHost: other.example:80", "site.example/:80", "127.1:80", "site.example%lo:80", "router%lo:80",
	} {
		if _, _, err := websites.CheckAddress(address); err == nil {
			test.Errorf("%q was accepted", address)
		}
	}
}

func TestLocalAddresses(test *testing.T) {
	var local *websites.LocalHostError
	for _, address := range []string{
		"0.0.0.0", "10.1.2.3", "100.64.0.1", "100.100.100.100", "127.0.0.1", "169.254.169.254", "172.16.0.1", "172.31.255.255",
		"192.0.0.8", "192.88.99.2", "192.168.1.1", "198.18.0.1", "198.19.255.255", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::127.0.0.1", "::ffff:192.168.1.1", "::ffff:0:127.0.0.1", "64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "100:0:0:1::1",
		"2001::1", "2001:2::1", "2001:10::1", "2001:db8::1", "2002:a00:1::1", "3ffe::1", "3fff::1", "5f00::1", "fc00::1", "fd12:3456::1",
		"fe80::1", "fe80::1%en0", "fec0::1", "ff02::1",
	} {
		if err := websites.CheckHost(address); !errors.As(err, &local) {
			test.Errorf("%s = %v, want LocalHostError", address, err)
		}
	}
	for _, address := range []string{
		"1.1.1.1", "9.255.255.255", "11.0.0.0", "100.63.255.255", "100.128.0.0", "172.15.255.255", "172.32.0.0", "192.167.255.255",
		"223.255.255.255", "::ffff:1.1.1.1", "2606:4700:4700::1111", "2620:fe::fe", "2a00:1450:4001::1",
		"192.0.0.9", // URnetwork doesn't connect to it either, but doesn't hold it against anybody
	} {
		if err := websites.CheckHost(address); err != nil {
			test.Errorf("%s = %v, want no error", address, err)
		}
	}
}

// URnetwork leaves out white space at both ends of a name before it reads it.
func TestWhiteSpaceDoesNotHideAnAddress(test *testing.T) {
	for _, space := range []string{" ", "\t", "\u0085", "\u00a0", "\u1680", "\u2003", "\u2028", "\u2029", "\u3000"} {
		for _, host := range []string{"10.0.0.1", "a.local", "localhost", "::1", "site.example"} {
			for _, spaced := range []string{space + host, host + space} {
				if err := websites.CheckHost(spaced); err == nil {
					test.Errorf("%q was accepted", spaced)
				}
			}
		}
	}
}

func TestWhyAHostIsRefused(test *testing.T) {
	const (
		local    = "%q is on this computer or your own network, which URnetwork can't reach"
		reserved = "%q isn't an address that everybody on the Internet can reach. Check the address"
	)
	for text, hosts := range map[string][]string{
		local: {
			"localhost", "printer.local", "127.0.0.1", "10.1.2.3", "192.168.1.1", "169.254.169.254", "0.0.0.0", "100.64.0.1", "100.127.255.255",
			"::", "::1", "fe80::1", "fe80::1%en0", "fd12:3456::1", "ff02::1", "224.0.0.1",
			// These have an IPv4 address inside.
			"::ffff:192.168.1.1", "::127.0.0.1", "::ffff:0:127.0.0.1", "64:ff9b::a00:1", "2002:a00:1::1", "2002:6440:1::1",
		},
		reserved: {
			"240.0.0.1", "255.255.255.255", "198.18.0.1", "192.0.0.8", "239.1.2.3", "2001:db8::1", "100::1", "3fff::1", "5f00::1",
			"::1.1.1.1", "64:ff9b::101:101", "2002:101:101::1",
		},
	} {
		for _, host := range hosts {
			if err, want := websites.CheckHost(host), fmt.Sprintf(text, host); err == nil || err.Error() != want {
				test.Errorf("%s = %v, want %q", host, err, want)
			}
		}
	}
	var word *websites.OneWordError
	for host, example := range map[string]string{"google": "google.com", "Router.": "Router.com", "münchen": "münchen.com"} {
		want := fmt.Sprintf("%q isn't a whole address. A website's name has a dot in it, such as %s", host, example)
		if err := websites.CheckHost(host); !errors.As(err, &word) || word.Host != host || err.Error() != want {
			test.Errorf("%s = %v, want %q", host, err, want)
		}
	}
}

// ur mux shows these texts in a list, and any program can ask it for any name.
func TestLongNamesAreCutShort(test *testing.T) {
	long := strings.Repeat("abcdefg.", 31) + "example"
	digits := strings.Repeat("9", 255)
	addressOf := func(host string) error {
		_, _, err := websites.CheckAddress(host)
		return err
	}
	for name, err := range map[string]error{
		"local":           websites.CheckHost(long + ".local"),
		"one word":        websites.CheckHost(strings.Repeat("a", 255)),
		"not a name":      websites.CheckHost(long + "/"),
		"no address":      websites.CheckHost(digits),
		"no port":         addressOf(long),
		"not a port":      addressOf("site.example:" + digits),
		"missing":         websites.NoWebsite(long, nil),
		"refused":         websites.RefusedBy(long, 443, nil),
		"late":            websites.OutOfTime(long, 443, nil),
		"late and closed": websites.OutOfTime(long, 22, nil),
	} {
		if err == nil || len([]rune(err.Error())) > 260 || !strings.Contains(err.Error(), "…") {
			test.Errorf("%s = %v", name, err)
		}
	}
	if message := websites.RefusedBy(long, 443, nil).Error(); !strings.HasSuffix(message, "…:443 refused the connection") {
		test.Errorf("the port is missing in %q", message)
	}
}

func TestOutOfTimeKnowsTheBlockedPorts(test *testing.T) {
	for port, want := range map[uint16]string{
		443: "URnetwork couldn't reach late.example in time. Try again in a minute, or choose another place",
		993: "URnetwork couldn't reach late.example in time. Try again in a minute, or choose another place",
		22:  "URnetwork couldn't reach late.example:22 in time. It blocks most ports below 1024, so port 22 may never work",
	} {
		cause := errors.New("too late")
		if err := websites.OutOfTime("late.example", port, cause); err.Error() != want || !errors.Is(err, cause) || err.Failure != websites.Unreachable {
			test.Errorf("port %d = %v, want %q", port, err, want)
		}
	}
	if message := websites.RefusedBy("2620:fe::fe", 53, nil).Error(); !strings.HasPrefix(message, "[2620:fe::fe]:53 refused") {
		test.Errorf("an IPv6 address = %q", message)
	}
}
