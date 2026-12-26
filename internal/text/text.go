// Package text prepares names for comparing and for showing in a terminal.
package text

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Fold reduces a name to the form that ur compares: no capitals, no accents and
// single spaces, so that "sao paulo" finds "São Paulo" and "giessen" finds
// "Gießen".
func Fold(name string) string {
	withoutAccents, _, err := transform.String(
		transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), name,
	)
	if err != nil {
		withoutAccents = name
	}
	return strings.Join(strings.Fields(cases.Fold().String(withoutAccents)), " ")
}

// Slug turns a name into one that is easy to type: "New York" becomes
// "new-york".
func Slug(name string) string {
	var slug strings.Builder
	pendingHyphen := false
	for _, character := range Fold(name) {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			pendingHyphen = slug.Len() > 0
			continue
		}
		if pendingHyphen {
			slug.WriteRune('-')
			pendingHyphen = false
		}
		slug.WriteRune(character)
	}
	return slug.String()
}

// Printable removes what could disturb a terminal from text that others may
// have written: control characters and marks that reverse the text direction.
func Printable(untrusted string) string {
	cleaned := strings.Map(func(character rune) rune {
		switch {
		case unicode.IsSpace(character):
			return ' '
		case disturbsTerminals(character), character == unicode.ReplacementChar:
			return -1
		}
		return character
	}, untrusted)
	return strings.TrimSpace(cleaned)
}

// EscapeInJSON replaces the characters that Printable removes with JSON escapes.
// The JSON still means the same, but is safe to show in a terminal. The JSON
// encoder does this only for the oldest control characters.
func EscapeInJSON(encoded string) string {
	var escaped strings.Builder
	for _, character := range encoded {
		if character != '\n' && disturbsTerminals(character) {
			fmt.Fprintf(&escaped, `\u%04x`, character)
			continue
		}
		escaped.WriteRune(character)
	}
	return escaped.String()
}

func disturbsTerminals(character rune) bool {
	return unicode.IsControl(character) || unicode.Is(unicode.Bidi_Control, character)
}

// Truncate shortens text to at most limit characters.
func Truncate(long string, limit int) string {
	characters := []rune(long)
	if len(characters) <= limit {
		return long
	}
	if limit <= 0 {
		return ""
	}
	return strings.TrimSpace(string(characters[:limit-1])) + "…"
}
