package text_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/text"
)

func check[Result comparable](test *testing.T, name string, convert func(string) Result, cases map[string]Result) {
	test.Helper()
	for input, want := range cases {
		if got := convert(input); got != want {
			test.Errorf("%s(%q) = %#v, want %#v", name, input, got, want)
		}
	}
}

func TestConversions(test *testing.T) {
	check(test, "Fold", text.Fold, map[string]string{
		"  São   Paulo ": "sao paulo", "TÜRKIYE": "turkiye", "": "", "東京": "東京",
		"Peißenberg": "peissenberg", "PEISSENBERG": "peissenberg", "Πάτρας": "πατρασ", "ΠΑΤΡΑΣ": "πατρασ",
		"がか": "がか", "हिन्दी": "हिन्दी", "Е\u0301й": "е\u0301й",
		"Wrocław": "wroclaw", "TROMSØ": "tromso", "Đà Nẵng": "da nang", "Ħamrun": "hamrun", "Ŧ": "t", "DIYARBAKIR Diyarbakır": "diyarbakir diyarbakir",
		"Ærø": "aero", "Œuilly": "oeuilly", "Þórshöfn": "thorshofn", "Seyðisfjörður": "seydisfjordur", "Ǿ": "o",
	})
	check(test, "Slug", text.Slug, map[string]string{
		"New York": "new-york", "São Paulo": "sao-paulo", "Bosnia & Herzegovina": "bosnia-herzegovina",
		"-- Best available!": "best-available", "...": "", "東京": "東京", "Łódź": "lodz",
	})
	check(test, "IsVisible", text.IsVisible, map[string]bool{
		"Attic": true, " é ": true, "東京": true, "": false, " \t\u00a0": false, "\u200b\u2060": false, "\u3164": false, "\x1b": false,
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

func TestTerminalWriter(test *testing.T) {
	for original, want := range map[string]string{
		"two\r\nlines\tand a tab\n":              "two\nlines\tand a tab\n",
		"\x1b[2Jcleared\x07 \u009b2J":            "[2Jcleared 2J",
		"right\u202eleft":                        "rightleft",
		"São Paulo 東京 🇩🇪":                        "São Paulo 東京 🇩🇪",
		"Latin-1 caf\xe9 and a cut \xe6\x9d":     "Latin-1 caf\ufffd and a cut \ufffd\ufffd",
		strings.Repeat("\x1b東", 5000) + "\x1b[m": strings.Repeat("東", 5000) + "[m",
	} {
		// The text can arrive in pieces that split a character.
		for _, pieceLength := range []int{1, 2, 4096} {
			var shown strings.Builder
			writer := text.NewTerminalWriter(&shown)
			for piece := range slices.Chunk([]byte(original), pieceLength) {
				if written, err := writer.Write(piece); err != nil || written != len(piece) {
					test.Fatalf("Write = %d, %v, want %d", written, err, len(piece))
				}
			}
			if err := writer.Close(); err != nil {
				test.Fatal(err)
			}
			if shown.String() != want {
				test.Errorf("%.40q in pieces of %d is shown as %.40q, want %.40q", original, pieceLength, shown.String(), want)
			}
		}
	}
}

func TestFindNamed(test *testing.T) {
	type thing struct{ itemID, name string }
	things := []thing{
		{"aaaa1111", "Attic"}, {"aaaa2222", "shed"}, {"bbbb0000", "Shed"}, {"cccc0000", "AAAA1111"}, {"dddd0000", "bbbb"}, {"eeee0000", ""}, {"ffff0000", "ééee0000"},
	}
	for reference, want := range map[string][]string{
		" ATTIC ": {"aaaa1111"}, "shed": {"aaaa2222", "bbbb0000"},
		"aaaa1111": {"aaaa1111"}, // a whole ID wins over a name
		"bbbb":     {"dddd0000"}, // a name wins over part of an ID
		"ééee0000": {"ffff0000"}, // not the ID without the accents
		"Aaaa":     {"aaaa1111", "aaaa2222"},
		"ccc":      nil, // too short
		"":         nil, "barn": nil,
	} {
		var got []string
		for _, found := range text.FindNamed(things, reference, func(item thing) (string, string) { return item.itemID, item.name }) {
			got = append(got, found.itemID)
		}
		if !slices.Equal(got, want) {
			test.Errorf("%q finds %q, want %q", reference, got, want)
		}
	}
}
