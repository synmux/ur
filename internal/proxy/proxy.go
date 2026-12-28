// Package proxy describes hosted proxies the way that people use them: by name,
// with the place they come out and URLs that work when pasted.
package proxy

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

const (
	// URnetwork doesn't say where an existing proxy comes out, or whether it is
	// residential only, so ur writes both into the note that it stores with the
	// proxy: "ur: Germany" or "ur residential: Germany". The start tells that note
	// apart from what other apps write there.
	noteStart       = "ur"
	noteResidential = " residential"
	noteSeparator   = ": "
	// socksPassword is what ur.io puts in SOCKS URLs. URnetwork reads only the
	// user name, but many programs refuse an empty SOCKS password.
	socksPassword = "x"
	fallbackSlug  = "proxy"
	// longestSlug, in characters, leaves room for what ur puts around the name of a
	// place.
	longestSlug = 100
)

// recordedNote matches every note of NoteFor.
var recordedNote = regexp.MustCompile(`(?s)^ur( residential)?: (.*)$`)

// Proxy is a hosted proxy.
type Proxy struct {
	ID   string
	Name string
	// Location is empty when the proxy was made without ur.
	Location string
	// ResidentialOnly is false when ur can't tell, as for most proxies that
	// were made without it.
	ResidentialOnly bool
	// IsRecorded says that Location and ResidentialOnly are known, from ur's own
	// note or because the proxy has an exit of its own.
	IsRecorded bool
	Created    time.Time
	// HTTPURL and SOCKSURL include the token that gives access to the proxy, so
	// they are as secret as a password. SOCKSURL is empty when the account's
	// plan doesn't include SOCKS.
	HTTPURL  string
	SOCKSURL string
}

// FromRecord converts what the API returns.
func FromRecord(record api.ProxyRecord) (Proxy, error) {
	place, residentialOnly, isRecorded := recordedChoices(record)
	converted := Proxy{
		ID:              record.ClientID,
		Name:            cmp.Or(text.Printable(record.DeviceName), text.Printable(record.Description)),
		Location:        place,
		ResidentialOnly: residentialOnly,
		IsRecorded:      isRecorded,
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
// URnetwork takes it from either place, however the proxy was made.
func withToken(address, token, password string) (string, error) {
	if address == "" {
		return "", nil
	}
	parsedAddress, err := url.Parse(address)
	if err != nil || text.Printable(address) != address {
		// The error of url.Parse would repeat the address, which is a secret.
		return "", fmt.Errorf("URnetwork sent an address that isn't a URL")
	}
	if token == "" {
		return "", fmt.Errorf("URnetwork sent no access token")
	}
	start := token + "."
	if host := parsedAddress.Host; len(host) > len(start) && strings.EqualFold(host[:len(start)], start) {
		return address, nil
	}
	parsedAddress.User = url.UserPassword(token, password)
	return parsedAddress.String(), nil
}

// NoteFor returns the note to store with a new proxy, so that ur can show its
// place and whether it is residential only later. It names the place in full.
// Should that ever be too long, the place's ID stands in for it, because a
// shortened name could be another place's too. For the same reason, the name keeps
// the number that URnetwork may have added.
func NoteFor(place *api.Location, residentialOnly bool) string {
	start := noteStart
	if residentialOnly {
		start += noteResidential
	}
	start += noteSeparator
	if place == nil {
		return start + location.BestAvailable
	}
	if note := start + location.OriginalLabel(*place); len(note) <= api.MaximumProxyNoteLength {
		return note
	}
	return start + place.ID
}

// recordedChoices returns where a proxy comes out and whether it is residential
// only, if its record says so.
func recordedChoices(record api.ProxyRecord) (place string, residentialOnly, isRecorded bool) {
	if note := recordedNote.FindStringSubmatch(record.Note); note != nil {
		return location.WithoutNumber(text.Printable(note[2])), note[1] != "", true
	}
	if record.Exit == nil {
		return "", false, false
	}
	return PlaceOf(*record.Exit), record.Exit.IsResidentialOnly(), true
}

// PlaceOf names the place of an exit that belongs to one proxy or device, as far
// as URnetwork says where that is.
func PlaceOf(exit api.ProxyExit) string {
	var parts []string
	for _, part := range []string{exit.City, exit.Region, strings.ToUpper(exit.CountryCode)} {
		if part = location.WithoutNumber(text.Printable(part)); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, ", ")
}

// DefaultName makes a name from a place that no existing proxy has: "germany",
// then "germany-2".
func DefaultName(place *api.Location, existing []Proxy) string {
	return freeName(slugFor(place), existing)
}

func slugFor(place *api.Location) string {
	base := location.BestAvailable
	if place != nil {
		base = location.WithoutNumber(place.Name)
	}
	slug := []rune(text.Slug(base))
	return cmp.Or(strings.TrimRight(string(slug[:min(len(slug), longestSlug)]), "-"), fallbackSlug)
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

// Find returns the one proxy that has the given ID or name, or a name that looks the
// same without spaces and punctuation, or whose ID starts with the reference. So "new
// york" finds the proxy that DefaultName called "new-york".
func Find(proxies []Proxy, reference string) (Proxy, error) {
	var similar []Proxy
	if slug := text.Slug(reference); slug != "" && !IsNameTaken(reference, proxies) {
		for _, candidate := range proxies {
			if text.Slug(candidate.Name) == slug {
				similar = append(similar, candidate)
			}
		}
	}
	if len(similar) == 1 {
		return similar[0], nil
	}
	matches := text.FindNamed(proxies, reference, func(candidate Proxy) (string, string) { return candidate.ID, candidate.Name })
	if len(matches) == 0 {
		matches = similar
	}
	switch len(matches) {
	case 0:
		return Proxy{}, &NotFoundError{Reference: strings.TrimSpace(reference)}
	case 1:
		return matches[0], nil
	}
	return Proxy{}, &AmbiguousError{Reference: strings.TrimSpace(reference), Matches: matches}
}
