// Package proxy describes hosted proxies the way that people use them: by name,
// with the place they come out and URLs that work when pasted.
package proxy

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

const (
	// URnetwork doesn't say where an existing proxy comes out, or whether it is
	// residential only, so ur writes both into the note that it stores with the
	// proxy: "ur: Germany", "ur residential: Germany" or "ur fetch: Germany". The
	// start tells that note apart from what other apps write there.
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
	// The end of the names of proxies that ur keeps for itself, such as
	// "ur-fetch-germany-residential". Those are only for people to read.
	residentialNameSuffix = "-residential"
	minimumIDFragment     = 4
)

// recordedNote matches every note of NoteFor and NewKept.
var recordedNote = regexp.MustCompile(`(?s)^ur(?: fetch| mux(?: [0-9]+)?)?( residential)?: (.*)$`)

// Purpose is what ur keeps a proxy for. The user's own proxies have none.
type Purpose struct{ words string }

// ForFetch is for the proxies of `ur fetch`.
var ForFetch = Purpose{words: "fetch"}

// ForMux is for the proxies of `ur mux`. Several of those that run at once have a
// number each, starting from 1.
func ForMux(number int) Purpose {
	if number == 1 {
		return Purpose{words: "mux"}
	}
	return Purpose{words: "mux " + strconv.Itoa(number)}
}

// Fits reports whether ur keeps a proxy for the purpose, wherever it comes out.
func (purpose Purpose) Fits(record api.ProxyRecord) bool {
	return strings.HasPrefix(record.Note, notePrefix(purpose, false)) || strings.HasPrefix(record.Note, notePrefix(purpose, true))
}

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
	// PrivateHTTPURL is for ur's own connections. It leads to the same proxy as
	// HTTPURL, but has the token as the user name and never in the host name, which
	// the user's own network can see. Many programs can't use such a URL.
	PrivateHTTPURL string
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
	if converted.HTTPURL, err = withToken(record.Access.HTTPSURL, record.Access.Token, "", tokenAnywhere); err != nil {
		return Proxy{}, fmt.Errorf("couldn't read the HTTP address of proxy %s: %w", record.ClientID, err)
	}
	if converted.PrivateHTTPURL, err = withToken(record.Access.HTTPSURL, record.Access.Token, "", tokenAsUserName); err != nil {
		return Proxy{}, fmt.Errorf("couldn't read the HTTP address of proxy %s: %w", record.ClientID, err)
	}
	if converted.SOCKSURL, err = withToken(record.Access.SOCKSURL, record.Access.Token, socksPassword, tokenAsUserName); err != nil {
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

// tokenPlace says where the token can be in the URL of a proxy.
type tokenPlace int

const (
	// tokenAnywhere leaves it in the host name if it is there.
	tokenAnywhere tokenPlace = iota
	tokenAsUserName
)

// withToken adds the access token to a proxy address that lacks it. An HTTPS
// address usually has the token as the first part of its host name already.
// URnetwork takes it from either place, however the proxy was made.
func withToken(address, token, password string, wanted tokenPlace) (string, error) {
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
		if wanted == tokenAnywhere {
			return address, nil
		}
		parsedAddress.Host = host[len(start):]
	}
	parsedAddress.User = url.UserPassword(token, password)
	return parsedAddress.String(), nil
}

// NoteFor returns the note to store with a new proxy, so that ur can show its
// place and whether it is residential only later.
func NoteFor(place *api.Location, residentialOnly bool) string {
	return noteFor(Purpose{}, place, residentialOnly)
}

// noteFor names a place in full. Should that ever be too long, the place's ID
// stands in for it, because a shortened name could be another place's too.
func noteFor(purpose Purpose, place *api.Location, residentialOnly bool) string {
	prefix := notePrefix(purpose, residentialOnly)
	if place == nil {
		return prefix + location.BestAvailable
	}
	if note := prefix + location.Label(*place); len(note) <= api.MaximumProxyNoteLength {
		return note
	}
	return prefix + place.ID
}

// notePrefix returns what comes before the place in a note.
func notePrefix(purpose Purpose, residentialOnly bool) string {
	prefix := noteStart
	if purpose.words != "" {
		prefix += " " + purpose.words
	}
	if residentialOnly {
		prefix += noteResidential
	}
	return prefix + noteSeparator
}

// recordedChoices returns where a proxy comes out and whether it is residential
// only, as far as its record says.
func recordedChoices(record api.ProxyRecord) (place string, residentialOnly bool) {
	if note := recordedNote.FindStringSubmatch(record.Note); note != nil {
		return text.Printable(note[2]), note[1] != ""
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

// FindKept returns the proxies that ur keeps for a purpose and a place, the oldest
// first. There is more than one when urs on different computers made one each.
// They should all choose in the same way, so that the others fall out of use.
func FindKept(records []api.ProxyRecord, purpose Purpose, place *api.Location, residentialOnly bool) []api.ProxyRecord {
	note := noteFor(purpose, place, residentialOnly)
	var kept []api.ProxyRecord
	for _, record := range records {
		if record.Note == note {
			kept = append(kept, record)
		}
	}
	slices.SortFunc(kept, func(first, second api.ProxyRecord) int {
		return cmp.Or(first.CreateTime.Compare(second.CreateTime), cmp.Compare(first.ClientID, second.ClientID))
	})
	return kept
}

// NewKept describes a proxy for ur to keep for a purpose and a place.
func NewKept(purpose Purpose, place *api.Location, residentialOnly bool, existing []Proxy) api.NewProxy {
	name := strings.Join([]string{noteStart, text.Slug(purpose.words), slugFor(place)}, "-")
	if residentialOnly {
		name += residentialNameSuffix
	}
	return api.NewProxy{
		Name:            freeName(name, existing),
		Note:            noteFor(purpose, place, residentialOnly),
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
