// Package proxy describes hosted proxies the way that people use them: by name,
// with the place they come out and URLs that work when pasted.
package proxy

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

const (
	// URnetwork doesn't say where an existing proxy comes out, or whether it is
	// residential only, so ur writes both into the free text that URnetwork
	// stores with the proxy. The prefix tells that text apart from what other
	// apps write there.
	specPrefix            = "ur: "
	residentialSpecPrefix = "ur residential: "
	// socksPassword is what ur.io puts in SOCKS URLs. URnetwork reads only the
	// user name, but many programs refuse an empty SOCKS password.
	socksPassword     = "x"
	fallbackSlug      = "proxy"
	minimumIDFragment = 4
)

// Proxy is a hosted proxy.
type Proxy struct {
	ID   string
	Name string
	// Location is empty when the proxy was made without ur.
	Location string
	// ResidentialOnly is false when ur can't tell, as for most proxies that
	// were made without it.
	ResidentialOnly bool
	Created         time.Time
	// HTTPURL and SOCKSURL include the token that gives access to the proxy, so
	// they are as secret as a password. SOCKSURL is empty when the account's
	// plan doesn't include SOCKS.
	HTTPURL  string
	SOCKSURL string
}

// FromRecord converts what the API returns.
func FromRecord(record api.ProxyRecord) (Proxy, error) {
	place, residentialOnly := recordedChoices(record)
	converted := Proxy{
		ID:              record.ClientID,
		Name:            cmp.Or(text.Printable(record.DeviceName), text.Printable(record.Description)),
		Location:        place,
		ResidentialOnly: residentialOnly,
		Created:         record.CreateTime,
	}
	if record.Access == nil {
		return converted, nil
	}
	var err error
	if converted.HTTPURL, err = withToken(record.Access.HTTPSURL, record.Access.Token, ""); err != nil {
		return Proxy{}, fmt.Errorf("couldn't read the HTTP address of proxy %s: %w", record.ClientID, err)
	}
	if converted.SOCKSURL, err = withToken(record.Access.SOCKSURL, record.Access.Token, socksPassword); err != nil {
		return Proxy{}, fmt.Errorf("couldn't read the SOCKS address of proxy %s: %w", record.ClientID, err)
	}
	return converted, nil
}

// FromRecords converts a whole list, the oldest proxy first.
func FromRecords(records []api.ProxyRecord) ([]Proxy, error) {
	proxies := make([]Proxy, 0, len(records))
	for _, record := range records {
		converted, err := FromRecord(record)
		if err != nil {
			return nil, err
		}
		proxies = append(proxies, converted)
	}
	slices.SortStableFunc(proxies, func(first, second Proxy) int {
		return cmp.Or(first.Created.Compare(second.Created), cmp.Compare(first.ID, second.ID))
	})
	return proxies, nil
}

// withToken adds the access token to a proxy address that lacks it. An HTTPS
// address usually has the token as the first part of its host name already.
func withToken(address, token, password string) (string, error) {
	if address == "" {
		return "", nil
	}
	parsedAddress, err := url.Parse(address)
	if err != nil || text.Printable(address) != address {
		// The error of url.Parse would repeat the address, which is a secret.
		return "", fmt.Errorf("URnetwork sent an address that isn't a URL")
	}
	if strings.HasPrefix(strings.ToLower(parsedAddress.Host), strings.ToLower(token)+".") {
		return address, nil
	}
	if token == "" {
		return "", fmt.Errorf("URnetwork sent no access token")
	}
	parsedAddress.User = url.UserPassword(token, password)
	return parsedAddress.String(), nil
}

// SpecFor returns the text to store with a new proxy, so that ur can show its
// place and whether it is residential only later.
func SpecFor(place *api.Location, residentialOnly bool) string {
	prefix := specPrefix
	if residentialOnly {
		prefix = residentialSpecPrefix
	}
	label := location.BestAvailable
	if place != nil {
		label = location.Label(*place)
		if len([]rune(prefix+label)) > api.MaximumProxySpecLength && place.Country != "" {
			label = text.Printable(place.Name) + ", " + text.Printable(place.Country)
		}
	}
	return text.Truncate(prefix+label, api.MaximumProxySpecLength)
}

// recordedChoices returns where a proxy comes out and whether it is residential
// only, as far as its record says.
func recordedChoices(record api.ProxyRecord) (place string, residentialOnly bool) {
	if label, found := strings.CutPrefix(record.DeviceSpec, residentialSpecPrefix); found {
		return text.Printable(label), true
	}
	if label, found := strings.CutPrefix(record.DeviceSpec, specPrefix); found {
		return text.Printable(label), false
	}
	if record.Exit == nil {
		return "", false
	}
	var parts []string
	for _, part := range []string{record.Exit.City, record.Exit.Region, strings.ToUpper(record.Exit.CountryCode)} {
		if part = text.Printable(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, ", "), record.Exit.IsResidentialOnly()
}

// DefaultName makes a name from a place that no existing proxy has: "germany",
// then "germany-2".
func DefaultName(place *api.Location, existing []Proxy) string {
	base := location.BestAvailable
	if place != nil {
		base = place.Name
	}
	slug := cmp.Or(text.Slug(base), fallbackSlug)
	candidate := slug
	for suffix := 2; IsNameTaken(candidate, existing); suffix++ {
		candidate = fmt.Sprintf("%s-%d", slug, suffix)
	}
	return candidate
}

// IsNameTaken reports whether a proxy already answers to the name. That
// includes its ID, because Find would return that proxy instead of a new one.
func IsNameTaken(name string, existing []Proxy) bool {
	return slices.ContainsFunc(existing, func(candidate Proxy) bool {
		return text.Fold(candidate.Name) == text.Fold(name) || strings.EqualFold(candidate.ID, strings.TrimSpace(name))
	})
}

// NotFoundError is a reference that fits no proxy.
type NotFoundError struct {
	Reference string
}

func (notFound *NotFoundError) Error() string {
	return fmt.Sprintf("you have no proxy called %q. Run `ur proxy list` to see yours", notFound.Reference)
}

// AmbiguousError is a reference that fits several proxies.
type AmbiguousError struct {
	Reference string
	Matches   []Proxy
}

func (ambiguous *AmbiguousError) Error() string {
	identifiers := make([]string, 0, len(ambiguous.Matches))
	for _, match := range ambiguous.Matches {
		identifiers = append(identifiers, match.ID)
	}
	return fmt.Sprintf(
		"%d proxies fit %q. Use an ID instead: %s",
		len(ambiguous.Matches), ambiguous.Reference, strings.Join(identifiers, ", "),
	)
}

// Find returns the one proxy that has the given ID or name, or whose ID starts
// with the reference. A whole ID wins over a name, and a name over part of an
// ID.
func Find(proxies []Proxy, reference string) (Proxy, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return Proxy{}, &NotFoundError{Reference: reference}
	}
	foldedReference := text.Fold(reference)
	rules := []func(Proxy) bool{
		func(candidate Proxy) bool { return strings.EqualFold(candidate.ID, reference) },
		func(candidate Proxy) bool { return text.Fold(candidate.Name) == foldedReference },
		func(candidate Proxy) bool {
			return len(reference) >= minimumIDFragment && strings.HasPrefix(strings.ToLower(candidate.ID), foldedReference)
		},
	}
	for _, fits := range rules {
		var matches []Proxy
		for _, candidate := range proxies {
			if fits(candidate) {
				matches = append(matches, candidate)
			}
		}
		switch len(matches) {
		case 0:
			continue
		case 1:
			return matches[0], nil
		default:
			return Proxy{}, &AmbiguousError{Reference: reference, Matches: matches}
		}
	}
	return Proxy{}, &NotFoundError{Reference: reference}
}
