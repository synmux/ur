// Package text prepares names for comparing and for showing in a terminal.
package text

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// plainLetters are what people type for the Latin letters that have no accent to
// remove, such as those with a stroke.
var plainLetters = strings.NewReplacer(
	"ł", "l", "ø", "o", "đ", "d", "ħ", "h", "ŧ", "t", "ı", "i", "æ", "ae", "œ", "oe", "þ", "th", "ð", "d",
)

// Fold reduces a name to the form that ur compares: no capitals, only plain Latin
// letters and single spaces, so that "sao paulo" finds "São Paulo", "giessen" finds
// "Gießen" and "wroclaw" finds "Wrocław".
func Fold(name string) string {
	folded := plainLetters.Replace(cases.Fold().String(withoutAccents(name)))
	return strings.Join(strings.Fields(folded), " ")
}

// IsVisible reports whether there is something to see in a name. Some characters
// take no room, and others are as good as a space.
func IsVisible(name string) bool {
	return strings.ContainsFunc(name, func(character rune) bool {
		return !unicode.IsSpace(character) && !unicode.IsControl(character) &&
			!unicode.In(character, unicode.Cf, unicode.Mn, unicode.Other_Default_Ignorable_Code_Point)
	})
}

// minimumIDFragment is how much of an ID is enough to name something by it.
const minimumIDFragment = 4

// FindNamed returns the items that a person means by a reference: the one that has
// it as its ID, or else all that have it as their name, or else all whose ID starts
// with it. The function returns the ID and the name of an item.
func FindNamed[Item any](items []Item, reference string, identify func(Item) (itemID, name string)) []Item {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return nil
	}
	foldedReference := Fold(reference)
	for _, fits := range []func(itemID, name string) bool{
		// Only capitals are the same here, because a name that differs from an ID by
		// an accent is still the name of something else.
		func(itemID, _ string) bool { return strings.EqualFold(itemID, reference) },
		func(_, name string) bool { return Fold(name) == foldedReference },
		func(itemID, _ string) bool {
			return len(reference) >= minimumIDFragment && strings.HasPrefix(strings.ToLower(itemID), strings.ToLower(reference))
		},
	} {
		var matches []Item
		for _, item := range items {
			if fits(identify(item)) {
				matches = append(matches, item)
			}
		}
		if len(matches) > 0 {
			return matches
		}
	}
	return nil
}

// withoutAccents removes the accents from Latin and Greek letters. In other
// scripts such a mark can make another letter, as it does for か and が.
func withoutAccents(name string) string {
	var plain strings.Builder
	accentsAreOptional := false
	for _, character := range norm.NFD.String(name) {
		if !unicode.Is(unicode.Mn, character) {
			accentsAreOptional = unicode.In(character, unicode.Latin, unicode.Greek)
		} else if accentsAreOptional {
			continue
		}
		plain.WriteRune(character)
	}
	return norm.NFC.String(plain.String())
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
		isWhitespace := strings.ContainsRune("\n\r\t", character) // which JSON allows only between values
		if !isWhitespace && disturbsTerminals(character) {
			fmt.Fprintf(&escaped, `\u%04x`, character)
			continue
		}
		escaped.WriteRune(character)
	}
	return escaped.String()
}

// NewTerminalWriter returns a writer that shows a stream of text from a stranger
// in a terminal. Like Printable, it removes what could disturb the terminal, but
// it keeps the line breaks and tabs. Close it to write the last character of a
// text that was cut short. That doesn't close the output.
func NewTerminalWriter(output io.Writer) io.WriteCloser {
	return transform.NewWriter(output, runes.Remove(runes.Predicate(func(character rune) bool {
		return character != '\n' && character != '\t' && disturbsTerminals(character)
	})))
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
