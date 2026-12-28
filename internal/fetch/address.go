package fetch

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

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

// ParseAddress reads a web address the way that people type it, such as
// "example.com/page". Without a scheme, it takes https.
func ParseAddress(typed string) (*url.URL, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, errors.New("the address is empty")
	}
	if !completeAddress.MatchString(typed) {
		if scheme := typedScheme.FindStringSubmatch(typed); scheme != nil {
			return nil, &UnsupportedSchemeError{Scheme: strings.ToLower(scheme[1])}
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
