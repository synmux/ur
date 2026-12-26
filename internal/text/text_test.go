package text_test

import (
	"testing"

	"github.com/synmux/ur/internal/text"
)

func check(test *testing.T, name string, convert func(string) string, cases map[string]string) {
	test.Helper()
	for input, want := range cases {
		if got := convert(input); got != want {
			test.Errorf("%s(%q) = %q, want %q", name, input, got, want)
		}
	}
}

func TestConversions(test *testing.T) {
	check(test, "Fold", text.Fold, map[string]string{
		"  São   Paulo ": "sao paulo", "TÜRKIYE": "turkiye", "": "", "東京": "東京",
		"Peißenberg": "peissenberg", "PEISSENBERG": "peissenberg", "Πάτρας": "πατρασ", "ΠΑΤΡΑΣ": "πατρασ",
		"がか": "がか", "हिन्दी": "हिन्दी", "Е\u0301й": "е\u0301й",
	})
	check(test, "Slug", text.Slug, map[string]string{
		"New York": "new-york", "São Paulo": "sao-paulo", "Bosnia & Herzegovina": "bosnia-herzegovina",
		"-- Best available!": "best-available", "...": "", "東京": "東京",
	})
	check(test, "Printable", text.Printable, map[string]string{
		"plain": "plain", "\x1b[31mred\x07": "[31mred", "two\nlines": "two lines", "a\u202eb": "ab", " café ": "café",
	})
	check(test, "EscapeInJSON", text.EscapeInJSON, map[string]string{
		"{\n  \"name\": \"São Paulo\"\n}": "{\n  \"name\": \"São Paulo\"\n}",
		"\"a\u202eb\u009b2J\"":            `"a\u202eb\u009b2J"`,
		"{\r\n\t\"tabs\": true\r\n}":      "{\r\n\t\"tabs\": true\r\n}",
	})
	check(test, "Truncate", func(long string) string { return text.Truncate(long, 5) }, map[string]string{
		"short": "short", "longer": "long…", "four more": "four…", "ééééé": "ééééé",
	})
	for limit, want := range map[int]string{-1: "", 0: "", 1: "…"} {
		if got := text.Truncate("long", limit); got != want {
			test.Errorf("Truncate to %d = %q, want %q", limit, got, want)
		}
	}
}
