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

	"github.com/synmux/ur/internal/text"
)

// mailPort is where mail servers accept mail from each other. URnetwork blocks
// it, warns the account that tries it, and suspends one that tries again later.
const mailPort = 25

// anyPort is for asking about an address when its port doesn't matter.
const anyPort = 443

// longestShown is how much of a host goes into a text. Any program can ask ur mux for a
// name that would fill the screen.
const longestShown = 80

// numericLabel matches the last part of a host that some systems read as an IP
// address, whether or not it is a good one. No public name ends in a number.
var numericLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)

// translatedPrefix holds IPv4 addresses that a translator wrote as IPv6 ones, such as
// ::ffff:0:127.0.0.1. URnetwork's rule doesn't have it, although it could lead to a
// local address too.
var translatedPrefix = netip.MustParsePrefix("::ffff:0:0:0/96")

var (
	// carrierGrade holds the addresses that providers and some VPNs give to their own
	// customers. Go doesn't call them private.
	carrierGrade = netip.MustParsePrefix("100.64.0.0/10")
	// These hold IPv6 addresses that end with an IPv4 one, or begin with it after 2
	// bytes.
	endWithIPv4      = []netip.Prefix{netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b::/96"), translatedPrefix}
	beginningForIPv4 = netip.MustParsePrefix("2002::/16")
)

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

// isOnOwnNetwork reports whether an address is one that a computer or a local network
// can have. The others that isLocal knows are kept for something else, so nobody has them.
func isOnOwnNetwork(address netip.Addr) bool {
	address = address.Unmap()
	switch {
	case address.IsLoopback(), address.IsPrivate(), address.IsUnspecified(), address.IsLinkLocalUnicast(),
		address.IsLinkLocalMulticast(), address.IsInterfaceLocalMulticast(), carrierGrade.Contains(address):
		return true
	}
	written := address.As16()
	switch {
	case slices.ContainsFunc(endWithIPv4, func(prefix netip.Prefix) bool { return prefix.Contains(address) }):
		return isOnOwnNetwork(netip.AddrFrom4([4]byte(written[12:])))
	case beginningForIPv4.Contains(address):
		return isOnOwnNetwork(netip.AddrFrom4([4]byte(written[2:6])))
	}
	return false
}

// ShortHost returns a host for a text, which isn't the place for a very long one.
func ShortHost(host string) string { return text.Truncate(host, longestShown) }

// LocalHostError is an address on this computer or on a local network, which
// nothing in URnetwork can reach.
type LocalHostError struct {
	Host string
}

func (local *LocalHostError) Error() string {
	return fmt.Sprintf("%q is on this computer or your own network, which URnetwork can't reach", ShortHost(local.Host))
}

// OneWordError is a name without a dot. Only a local network could know such a name, so
// it is a LocalHostError too, but most people who type one have a website in mind.
type OneWordError struct {
	Host string
}

func (word *OneWordError) Error() string {
	shown := ShortHost(word.Host)
	return fmt.Sprintf("%q isn't a whole address. A website's name has a dot in it, such as %s.com", shown, strings.TrimRight(shown, "."))
}

func (word *OneWordError) Unwrap() error { return &LocalHostError{Host: word.Host} }

// ReservedAddressError is an IP address that nobody on the Internet can have, such as one
// for examples. URnetwork treats it like a local one, so it is a LocalHostError too.
type ReservedAddressError struct {
	Host string
}

func (reserved *ReservedAddressError) Error() string {
	return fmt.Sprintf("%q isn't an address that everybody on the Internet can reach. Check the address", ShortHost(reserved.Host))
}

func (reserved *ReservedAddressError) Unwrap() error { return &LocalHostError{Host: reserved.Host} }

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
		return 0, fmt.Errorf("%s isn't a port. Ports go from 1 to 65535", ShortHost(port))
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
		switch isRefused := isLocal(address); {
		case isRefused && isOnOwnNetwork(address):
			return &LocalHostError{Host: host}
		case isRefused:
			return &ReservedAddressError{Host: host}
		case hasZone: // which only local addresses have
			return fmt.Errorf("%q isn't a public IP address", ShortHost(host))
		}
		return nil
	}
	labels := strings.Split(name, ".")
	if numericLabel.MatchString(labels[len(labels)-1]) {
		// Such as "127.1", "127.0.0.08" or "2130706433".
		return fmt.Errorf("%q isn't a complete IP address", ShortHost(host))
	}
	isLocalName := slices.ContainsFunc(localDomains, func(domain string) bool {
		return name == domain || strings.HasSuffix(name, "."+domain)
	})
	// Programs can send anything. URnetwork leaves out white space at both ends, some of
	// which the profile turns into letters.
	isName := name != "" && !strings.ContainsFunc(name, isNeverInAName) && !strings.ContainsFunc(host, isNeverInAName)
	switch {
	case isName && isLocalName:
		return &LocalHostError{Host: host}
	case !isName || hasZone:
		return fmt.Errorf("%q isn't the name of a website", ShortHost(host))
	case len(labels) == 1:
		return &OneWordError{Host: host}
	}
	return nil
}

// isNeverInAName reports whether a character could never be part of a name.
func isNeverInAName(character rune) bool {
	return unicode.IsSpace(character) || unicode.IsControl(character) || strings.ContainsRune("/?#@[]\\:", character)
}
