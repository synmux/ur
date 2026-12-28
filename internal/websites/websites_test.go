package websites_test

import (
	"errors"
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
		"site.example\r\nHost: other.example:80", "site.example/:80", "127.1:80", "site.example%lo:80",
	} {
		if _, _, err := websites.CheckAddress(address); err == nil {
			test.Errorf("%q was accepted", address)
		}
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
