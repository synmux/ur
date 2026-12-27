// Package proxy describes hosted proxies the way that people use them: by name,
// with the place they come out and URLs that work when pasted.
package proxy

import (
	"cmp"
	"fmt"
	"hash/crc32"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

const (
	// URnetwork doesn't say where an existing proxy comes out, or whether it is
	// residential only, so ur writes both into the free text that URnetwork
	// stores with the proxy. The prefix tells that text apart from what other
	// apps write there.
	specPrefix                 = "ur: "
	residentialSpecPrefix      = "ur residential: "
	fetchSpecPrefix            = "ur fetch: "
	residentialFetchSpecPrefix = "ur fetch residential: "
	// socksPassword is what ur.io puts in SOCKS URLs. URnetwork reads only the
	// user name, but many programs refuse an empty SOCKS password.
	socksPassword = "x"
	fallbackSlug  = "proxy"
	// The names of the proxies that `ur fetch` keeps, such as
	// "ur-fetch-germany-residential". They are only for people to read.
	fetchNamePrefix       = "ur-fetch-"
	residentialNameSuffix = "-residential"
	minimumIDFragment     = 4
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
	return prefix + labelWithin(place, api.MaximumProxySpecLength-len(prefix))
}

// fetchSpecFor returns the text to store with the proxy that `ur fetch` keeps
// for a place. No two places have the same text.
func fetchSpecFor(place *api.Location, residentialOnly bool) string {
	prefix := fetchSpecPrefix
	if residentialOnly {
		prefix = residentialFetchSpecPrefix
	}
	room := api.MaximumProxySpecLength - len(prefix)
	label := labelWithin(place, room)
	if place == nil || label == location.Label(*place) {
		return prefix + label
	}
	// Two places can have the same shortened label.
	mark := fmt.Sprintf(" #%08x", crc32.ChecksumIEEE([]byte(place.ID)))
	return prefix + labelWithin(place, room-len(mark)) + mark
}

// labelWithin names a place in at most limit characters. A nil place is the
// best available.
func labelWithin(place *api.Location, limit int) string {
	if place == nil {
		return location.BestAvailable
	}
	label := location.Label(*place)
	if utf8.RuneCountInString(label) > limit && place.Country != "" {
		label = text.Printable(place.Name) + ", " + text.Printable(place.Country)
	}
	return text.Truncate(label, limit)
}

// recordedChoices returns where a proxy comes out and whether it is residential
// only, as far as its record says.
func recordedChoices(record api.ProxyRecord) (place string, residentialOnly bool) {
	for prefix, residentialOnly := range map[string]bool{
		specPrefix: false, residentialSpecPrefix: true, fetchSpecPrefix: false, residentialFetchSpecPrefix: true,
	} {
		if label, found := strings.CutPrefix(record.DeviceSpec, prefix); found {
			return text.Printable(label), residentialOnly
		}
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

// FindForFetch returns the proxy that `ur fetch` keeps for a place, if there is
// one. Should two urs on different computers have made one each, both use the
// older.
func FindForFetch(records []api.ProxyRecord, place *api.Location, residentialOnly bool) (api.ProxyRecord, bool) {
	spec := fetchSpecFor(place, residentialOnly)
	var kept []api.ProxyRecord
	for _, record := range records {
		if record.DeviceSpec == spec {
			kept = append(kept, record)
		}
	}
	if len(kept) == 0 {
		return api.ProxyRecord{}, false
	}
	return slices.MinFunc(kept, func(first, second api.ProxyRecord) int {
		return cmp.Or(first.CreateTime.Compare(second.CreateTime), cmp.Compare(first.ClientID, second.ClientID))
	}), true
}

// NewForFetch describes the proxy for `ur fetch` to keep for a place.
func NewForFetch(place *api.Location, residentialOnly bool, existing []Proxy) api.NewProxy {
	name := fetchNamePrefix + slugFor(place)
	if residentialOnly {
		name += residentialNameSuffix
	}
	return api.NewProxy{
		Name:            freeName(name, existing),
		Spec:            fetchSpecFor(place, residentialOnly),
		Location:        place,
		ResidentialOnly: residentialOnly,
	}
}

// DefaultName makes a name from a place that no existing proxy has: "germany",
// then "germany-2".
func DefaultName(place *api.Location, existing []Proxy) string {
	return freeName(slugFor(place), existing)
}

func slugFor(place *api.Location) string {
	base := location.BestAvailable
	if place != nil {
		base = place.Name
	}
	return cmp.Or(text.Slug(base), fallbackSlug)
}

// freeName returns the name, with a number after it if a proxy already has it.
func freeName(name string, existing []Proxy) string {
	candidate := name
	for suffix := 2; IsNameTaken(candidate, existing); suffix++ {
		candidate = fmt.Sprintf("%s-%d", name, suffix)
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
