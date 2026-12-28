package fetch

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/idna"

	"github.com/synmux/ur/internal/text"
	"github.com/synmux/ur/internal/websites"
)

const defaultScheme = "https"

var (
	// completeAddress matches the start of an address that has a scheme. Another
	// address can follow later, such as in "example.com/?next=https://...".
	completeAddress = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// typedScheme matches the start of an address such as "mailto:someone", but
	// not the host and port of "example.com:8080/page".
	typedScheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):(?:[0-9]*[^0-9/?#]|[/?#]|$)`)
)

// What people get wrong most often. None of these says what ur took for which part,
// because that can be a piece of a password.
var (
	errStart    = errors.New("the start of the address isn't right. Write https:// or http:// once, such as in https://example.com")
	errSignIn   = errors.New("an address with a name and a password has to start with https:// or http://, such as https://name:password@example.com")
	errPassword = errors.New("that isn't a web address. If there is a password in it, write % as %25, # as %23, / as %2F and ? as %3F there")
)

// ParseAddress reads a web address the way that people type it, such as
// "example.com/page". Without a scheme, it takes https.
func ParseAddress(typed string) (*url.URL, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, errors.New("the address is empty")
	}
	if !completeAddress.MatchString(typed) {
		if scheme := typedScheme.FindStringSubmatch(typed); scheme != nil {
			if err := checkTypedScheme(strings.ToLower(scheme[1]), typed); err != nil {
				return nil, err
			}
		}
		typed = defaultScheme + "://" + strings.TrimPrefix(typed, "//")
	}
	address, err := url.Parse(typed)
	if err != nil {
		if strings.Contains(typed, "@") {
			return nil, errPassword
		}
		var urlError *url.Error
		if errors.As(err, &urlError) {
			err = urlError.Err // the rest repeats the address
		}
		return nil, fmt.Errorf("that isn't a web address: %w", err)
	}
	address.Host = strings.TrimSuffix(address.Host, ":") // which means the usual port
	typedWebsite, rest := cutWebsite(typed)
	if !strings.Contains(typedWebsite, address.Hostname()) {
		address = withASCIIHost(address) // it was typed with escapes, so nobody has seen the name
	}
	if website := strings.ToLower(address.Hostname()); website == "https" || website == "http" {
		return nil, errStart
	}
	if err := checkAddress(address); err != nil {
		if strings.Contains(rest, "@") && mayShowPassword(address, err) {
			return nil, errPassword
		}
		return nil, err
	}
	return address, nil
}

// checkTypedScheme says what is wrong with an address that starts like "scheme:", in lower
// case, but not like "scheme://".
func checkTypedScheme(scheme, typed string) error {
	switch {
	case scheme == "https", scheme == "http":
		return errStart
	case scheme != "mailto" && strings.Contains(typed, "@") && !strings.Contains(typed, "://"):
		return errSignIn
	case strings.Contains(scheme, "."):
		return nil // it is the name of a website, such as in "example.com:"
	}
	return &UnsupportedSchemeError{Scheme: scheme}
}

// cutWebsite splits a whole address after its website, which is where a "/", "?" or "#"
// comes, even inside a password.
func cutWebsite(typed string) (website, rest string) {
	_, website, _ = strings.Cut(typed, "://")
	if end := strings.IndexAny(website, "/?#"); end >= 0 {
		return website[:end], website[end:]
	}
	return website, ""
}

// mayShowPassword reports whether a problem with an address that has an "@" after its
// website can be about a part of a password. In "https://name:12#34@example.com", the port
// is 12, and in "https://name:12@34#56@example.com", the website is 34.
func mayShowPassword(address *url.URL, problem error) bool {
	if address.User != nil || address.Port() == "" {
		return address.User != nil
	}
	_, portProblem := websites.CheckPort(address.Port())
	var word *websites.OneWordError // which is the name before the password then
	return portProblem != nil || errors.As(problem, &word)
}

// Readable returns an address as text for people, without a password that is in it. A name
// in another script looks the way that somebody typed it, instead of like
// "m%C3%BCnchen.de". So this isn't for an address that a website sent, because such a
// name can look like another one.
func Readable(typed *url.URL) string {
	if text.Printable(typed.Host) != typed.Host {
		return typed.Redacted()
	}
	before := "//"
	if typed.User != nil {
		before = "@" // which is escaped everywhere before that
	}
	escaped := strings.TrimPrefix((&url.URL{Host: typed.Host}).String(), "//")
	return strings.Replace(typed.Redacted(), before+escaped, before+typed.Host, 1)
}

// asciiProfile turns the name of a website into the one that computers use, as net/http
// does. It also takes names with "_".
var asciiProfile = idna.New(idna.MapForLookup(), idna.StrictDomainName(false))

// withASCIIHost returns an address with the name that computers use for its website, such
// as "xn--mnchen-3ya.de". net/http needs it. With "MÜNCHEN.de", it doesn't recognise its
// own connection over HTTP/2, and makes another one, without an end.
func withASCIIHost(address *url.URL) *url.URL {
	converted, name := *address, address.Hostname()
	if strings.ContainsFunc(name, func(character rune) bool { return character > unicode.MaxASCII }) {
		ascii, _ := asciiProfile.ToASCII(name) // which does what it can with a bad name
		converted.Host = strings.Replace(address.Host, name, ascii, 1)
	}
	return &converted
}

// describeAddress returns the website and the whole address that a request went to, for
// people.
func describeAddress(reached, typed *url.URL) (host, address string) {
	if reached.Host != withASCIIHost(typed).Host {
		return reached.Hostname(), reached.Redacted()
	}
	shown := *reached
	shown.Host = typed.Host
	return shown.Hostname(), Readable(&shown)
}

// usualPorts are those that an address leaves out.
var usualPorts = map[string]string{"https": "443", "http": "80"}

// isSameWebsite reports whether two addresses, with ASCII hosts, lead to the same website in
// the same way.
func isSameWebsite(one, other *url.URL) bool {
	return one.Scheme == other.Scheme &&
		cmp.Or(one.Port(), usualPorts[one.Scheme]) == cmp.Or(other.Port(), usualPorts[other.Scheme]) &&
		strings.EqualFold(one.Hostname(), other.Hostname())
}

// UnsupportedSchemeError is an address that isn't one of a web page.
type UnsupportedSchemeError struct {
	// Scheme is the part before the colon, in lower case.
	Scheme string
}

func (unsupported *UnsupportedSchemeError) Error() string {
	return fmt.Sprintf("ur can't fetch %s: addresses, only https:// and http:// ones", unsupported.Scheme)
}

// checkAddress reports what would stop a fetch of the address.
func checkAddress(address *url.URL) error {
	if address.Scheme != "https" && address.Scheme != "http" {
		return &UnsupportedSchemeError{Scheme: strings.ToLower(address.Scheme)}
	}
	if address.Hostname() == "" {
		return errors.New("the address has no website in it")
	}
	if port := address.Port(); port != "" {
		if _, err := websites.CheckPort(port); err != nil {
			return err
		}
	}
	return websites.CheckHost(address.Hostname())
}
