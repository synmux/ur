package websites

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/urnetwork/connect/v2026"
	"golang.org/x/net/idna"
)

// mailPort is where mail servers accept mail from each other. URnetwork blocks
// it, warns the account that tries it, and suspends one that tries again later.
const mailPort = 25

// anyPort is for asking about an address when its port doesn't matter.
const anyPort = 443

// numericLabel matches the last part of a host that some systems read as an IP
// address, whether or not it is a good one. No public name ends in a number.
var numericLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)

// translatedPrefix holds IPv4 addresses that a translator wrote as IPv6 ones, such as
// ::ffff:0:127.0.0.1. URnetwork's rule doesn't have it, although it could lead to a
// local address too.
var translatedPrefix = netip.MustParsePrefix("::ffff:0:0:0/96")

// localDomains hold names that exist only inside one network or one computer.
var localDomains = []string{
	"localhost", "local", "internal", "home.arpa",
	"localdomain", "localdomain4", "localdomain6", // "localhost.localdomain" is this computer on many Linux systems
}

// lookupProfile reads names as URnetwork does before it looks them up, such as
// "printer。ｌocal" as "printer.local". So does net/http, more or less.
var lookupProfile = idna.New(idna.MapForLookup(), idna.Transitional(true), idna.StrictDomainName(false))

// isLocal reports whether an address means something only inside one network or one
// computer. URnetwork treats a connection to one as an attack on the person whose
// connection it comes out of, so its own rule decides. That one is for programs
// that share a connection, and also refuses the addresses of this computer that
// everybody can reach. ur doesn't, because they are no attack.
func isLocal(address netip.Addr) bool {
	if translatedPrefix.Contains(address) {
		return true
	}
	return meansLocal(connect.ProviderDialControl("tcp", netip.AddrPortFrom(address, anyPort).String(), nil))
}

// meansLocal reports whether what URnetwork's rule says about an address makes it a
// local one. An answer that ur doesn't know, such as from a later version, does.
func meansLocal(answer error) bool {
	var refused *connect.ProviderDialRefusedError
	if errors.As(answer, &refused) {
		switch refused.Reason {
		case connect.SecurityPolicyReasonProviderLocal, connect.SecurityPolicyReasonProviderLocalUnknown:
			return false // it is this computer's own, or that couldn't be found out
		}
	}
	return answer != nil
}

// LocalHostError is an address on this computer or on a local network, which
// nothing in URnetwork can reach.
type LocalHostError struct {
	Host string
}

func (local *LocalHostError) Error() string {
	return fmt.Sprintf("%q is on this computer or your own network, which URnetwork can't reach", local.Host)
}

// MailPortError is a connection to the port that URnetwork suspends accounts
// for.
type MailPortError struct{}

func (*MailPortError) Error() string {
	return "ur doesn't connect to port 25, because URnetwork suspends accounts that send mail through it"
}

// The ports that the people who share their connection let through, by
// URnetwork's rules.
const firstOpenPort = 1024

var openLowPorts = []uint16{80, 443, 465, 587, 853, 993, 995}

// IsOftenBlocked reports whether most people who share their connection drop TCP
// connections to a port. Such a connection seems to get no answer.
func IsOftenBlocked(port uint16) bool {
	return port < firstOpenPort && !slices.Contains(openLowPorts, port)
}

// CheckPort returns the number of a port, or what would stop a connection to it.
func CheckPort(port string) (uint16, error) {
	parsedPort, err := strconv.ParseUint(port, 10, 16)
	if err != nil || parsedPort == 0 {
		return 0, fmt.Errorf("%s isn't a port. Ports go from 1 to 65535", port)
	}
	if parsedPort == mailPort {
		return 0, &MailPortError{}
	}
	return uint16(parsedPort), nil
}

// CheckHost refuses hosts that URnetwork can't reach. A public name that points to
// a local address isn't noticed, because looking it up here would tell the
// user's own network what they fetch.
func CheckHost(host string) error {
	mapped, _ := lookupProfile.ToASCII(host)     // which does what it can with a bad name
	name, _, hasZone := strings.Cut(mapped, "%") // as in "fe80::1%en0"
	name = strings.TrimRight(name, ".")
	if address, err := netip.ParseAddr(name); err == nil {
		if isLocal(address) {
			return &LocalHostError{Host: host}
		}
		if hasZone { // which only local addresses have
			return fmt.Errorf("%q isn't a public IP address", host)
		}
		return nil
	}
	labels := strings.Split(name, ".")
	if numericLabel.MatchString(labels[len(labels)-1]) {
		// Such as "127.1", "127.0.0.08" or "2130706433".
		return fmt.Errorf("%q isn't a complete IP address", host)
	}
	isLocalName := len(labels) == 1 || slices.ContainsFunc(localDomains, func(domain string) bool {
		return name == domain || strings.HasSuffix(name, "."+domain)
	})
	isName := name != "" && !strings.ContainsFunc(name, isNeverInAName) // programs can send anything
	switch {
	case isName && isLocalName:
		return &LocalHostError{Host: host}
	case !isName || hasZone:
		return fmt.Errorf("%q isn't the name of a website", host)
	}
	return nil
}

// isNeverInAName reports whether a character could never be part of a name.
func isNeverInAName(character rune) bool {
	return unicode.IsSpace(character) || unicode.IsControl(character) || strings.ContainsRune("/?#@[]\\:", character)
}
