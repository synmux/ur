package tunnel

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// mailPort is where mail servers accept mail from each other. URnetwork blocks
// it, warns the account that tries it, and suspends one that tries again later.
const mailPort = 25

// numericLabel matches the last part of a host that some systems read as an IP
// address, whether or not it is a good one. No public name ends in a number.
var numericLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)

// localPrefixes are the addresses that mean something only inside one network
// or one computer. URnetwork treats a connection to one as an attack on the
// person whose connection the proxy uses. The list follows docs/IP_SECURITY.md
// in urnetwork/connect, which has the reason for each.
var localPrefixes = parsePrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
	"192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
	"::/96", "::ffff:0:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "100:0:0:1::/64", "2001::/32", "2001:2::/48", "2001:db8::/32",
	"2002::/16", "3fff::/20", "5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
)

// localDomains hold names that exist only inside one network or one computer.
var localDomains = []string{
	"localhost", "local", "internal", "home.arpa",
	"localdomain", "localdomain4", "localdomain6", // "localhost.localdomain" is this computer on many Linux systems
}

// lookupProfile reads names as URnetwork does before it looks them up, such as
// "printer。ｌocal" as "printer.local". So does net/http, more or less.
var lookupProfile = idna.New(idna.MapForLookup(), idna.Transitional(true), idna.StrictDomainName(false))

func parsePrefixes(texts ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(texts))
	for _, prefix := range texts {
		prefixes = append(prefixes, netip.MustParsePrefix(prefix))
	}
	return prefixes
}

// isLocal reports whether an address is one of those, also when it is written as
// an IPv6 one, such as ::ffff:10.0.0.1.
func isLocal(address netip.Addr) bool {
	address = address.Unmap() // or no IPv4 prefix contains it
	return slices.ContainsFunc(localPrefixes, func(prefix netip.Prefix) bool { return prefix.Contains(address) })
}

// LocalHostError is an address on this computer or on a local network, which a
// proxy can't reach.
type LocalHostError struct {
	Host string
}

func (local *LocalHostError) Error() string {
	return fmt.Sprintf("%q is on this computer or your own network, which a proxy can't reach", local.Host)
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

// CheckHost refuses hosts that a proxy can't reach. A public name that points to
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

// isNeverInAName reports whether a character could change what a request to the
// proxy asks for.
func isNeverInAName(character rune) bool {
	return unicode.IsSpace(character) || unicode.IsControl(character) || strings.ContainsRune("/?#@[]\\:", character)
}
