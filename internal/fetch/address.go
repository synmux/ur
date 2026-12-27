package fetch

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const defaultScheme = "https"

var (
	// completeAddress matches the start of an address that has a scheme. Another
	// address can follow later, such as in "example.com/?next=https://...".
	completeAddress = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// typedScheme matches the start of an address such as "mailto:someone", but
	// not the host and port of "example.com:8080/page".
	typedScheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):(?:[0-9]*[^0-9/?#]|[/?#]|$)`)
	// numericLabel matches the last part of a host that some systems read as an IP
	// address, whether or not it is a good one. No public name ends in a number.
	numericLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)
)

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

func parsePrefixes(texts ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(texts))
	for _, prefix := range texts {
		prefixes = append(prefixes, netip.MustParsePrefix(prefix))
	}
	return prefixes
}

// LocalHostError is an address on this computer or on a local network, which a
// proxy can't reach.
type LocalHostError struct {
	Host string
}

func (local *LocalHostError) Error() string {
	return fmt.Sprintf("%q is on this computer or your own network, which a proxy can't reach", local.Host)
}

// ParseAddress reads a web address the way that people type it, such as
// "example.com/page". Without a scheme, it takes https.
func ParseAddress(typed string) (*url.URL, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, errors.New("the address is empty")
	}
	if !completeAddress.MatchString(typed) {
		if scheme := typedScheme.FindStringSubmatch(typed); scheme != nil {
			return nil, unsupportedSchemeError(scheme[1])
		}
		typed = defaultScheme + "://" + strings.TrimPrefix(typed, "//")
	}
	address, err := url.Parse(typed)
	if err != nil {
		var urlError *url.Error
		if errors.As(err, &urlError) {
			err = urlError.Err // the rest repeats the address, which can hold a password
		}
		return nil, fmt.Errorf("that isn't a web address: %w", err)
	}
	return address, checkAddress(address)
}

func unsupportedSchemeError(scheme string) error {
	return fmt.Errorf("ur can't fetch %s: addresses, only https:// and http:// ones", strings.ToLower(scheme))
}

// checkAddress reports what would stop a fetch of the address through a proxy.
func checkAddress(address *url.URL) error {
	if address.Scheme != "https" && address.Scheme != "http" {
		return unsupportedSchemeError(address.Scheme)
	}
	if address.Hostname() == "" {
		return errors.New("the address has no website in it")
	}
	if port := address.Port(); port != "" {
		if parsedPort, err := strconv.ParseUint(port, 10, 16); err != nil || parsedPort == 0 {
			return fmt.Errorf("%s isn't a port. Ports go from 1 to 65535", port)
		}
	}
	return checkHost(address.Hostname())
}

// checkHost refuses hosts that a proxy can't reach. A public name that points to
// a local address isn't noticed, because looking it up here would tell the
// user's own network what they fetch.
func checkHost(host string) error {
	// net/http reads "１２７.0.0.１" as 127.0.0.1. This finds most such names before
	// ur makes a proxy, and the tunnel checks what net/http made of the rest.
	name, _, _ := strings.Cut(strings.ToLower(norm.NFKC.String(host)), "%") // as in "fe80::1%en0"
	name = strings.TrimRight(name, ".")
	if address, err := netip.ParseAddr(name); err == nil {
		address = address.Unmap()
		if slices.ContainsFunc(localPrefixes, func(prefix netip.Prefix) bool { return prefix.Contains(address) }) {
			return &LocalHostError{Host: host}
		}
		return nil
	}
	labels := strings.Split(name, ".")
	if numericLabel.MatchString(labels[len(labels)-1]) {
		// Such as "127.1", "127.0.0.08" or "2130706433".
		return fmt.Errorf("%q isn't a complete IP address", host)
	}
	isLocal := len(labels) == 1 || slices.ContainsFunc(localDomains, func(domain string) bool {
		return name == domain || strings.HasSuffix(name, "."+domain)
	})
	if isLocal {
		return &LocalHostError{Host: host}
	}
	return nil
}
