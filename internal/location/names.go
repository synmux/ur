package location

import (
	"regexp"
	"strings"

	"github.com/synmux/ur/internal/text"
)

// commonNames are names of countries in everyday use that URnetwork's search doesn't
// know, with the country codes that they stand for. They have no "the" at the start and
// no full stops, as in foldedName.
var commonNames = map[string]string{
	"america":                  "us",
	"bosnia":                   "ba",
	"bosnia & herzegovina":     "ba",
	"brasil":                   "br",
	"britain":                  "gb",
	"burma":                    "mm",
	"cape verde":               "cv",
	"cote d'ivoire":            "ci",
	"czech republic":           "cz",
	"deutschland":              "de",
	"east timor":               "tl",
	"emirates":                 "ae",
	"gambia":                   "gm",
	"great britain":            "gb",
	"holland":                  "nl",
	"ivory coast":              "ci",
	"korea":                    "kr",
	"macau":                    "mo",
	"macedonia":                "mk",
	"republic of korea":        "kr",
	"russian federation":       "ru",
	"swaziland":                "sz",
	"trinidad":                 "tt",
	"trinidad & tobago":        "tt",
	"turkey":                   "tr",
	"uae":                      "ae",
	"uk":                       "gb",
	"united states of america": "us",
	"usa":                      "us",
	"vatican":                  "va",
	"viet nam":                 "vn",
}

// otherCityNames are names of cities that URnetwork spells differently, with its own
// names for them. Only names that URnetwork was seen to use are here, because a wrong
// one is worse than none.
var otherCityNames = map[string]string{
	"bangalore":     "bengaluru",
	"bombay":        "mumbai",
	"kiev":          "kyiv",
	"kobenhavn":     "copenhagen",
	"koln":          "cologne",
	"lisboa":        "lisbon",
	"milano":        "milan",
	"munchen":       "munich",
	"new york city": "new york, new york",
	"nyc":           "new york, new york",
	"praha":         "prague",
	"roma":          "rome",
	"warszawa":      "warsaw",
	"washington dc": "washington, district of columbia",
	"wien":          "vienna",
}

// stateNames are the codes that Americans write after a city, as in "Atlanta, GA". Many
// of them are the codes of countries too.
var stateNames = map[string]string{
	"al": "alabama", "ak": "alaska", "az": "arizona", "ar": "arkansas", "ca": "california",
	"co": "colorado", "ct": "connecticut", "de": "delaware", "dc": "district of columbia",
	"fl": "florida", "ga": "georgia", "hi": "hawaii", "id": "idaho", "il": "illinois",
	"in": "indiana", "ia": "iowa", "ks": "kansas", "ky": "kentucky", "la": "louisiana",
	"me": "maine", "md": "maryland", "ma": "massachusetts", "mi": "michigan",
	"mn": "minnesota", "ms": "mississippi", "mo": "missouri", "mt": "montana",
	"ne": "nebraska", "nv": "nevada", "nh": "new hampshire", "nj": "new jersey",
	"nm": "new mexico", "ny": "new york", "nc": "north carolina", "nd": "north dakota",
	"oh": "ohio", "ok": "oklahoma", "or": "oregon", "pa": "pennsylvania",
	"ri": "rhode island", "sc": "south carolina", "sd": "south dakota", "tn": "tennessee",
	"tx": "texas", "ut": "utah", "vt": "vermont", "va": "virginia", "wa": "washington",
	"wv": "west virginia", "wi": "wisconsin", "wy": "wyoming",
}

// identifyingNumber is what URnetwork adds to the names of some cities, as in "San Jose
// (geoname 5392171)". Those are the numbers of geonames.org.
var identifyingNumber = regexp.MustCompile(` \(geoname \d+\)`)

// WithoutNumber leaves out the number that URnetwork adds to some names of places,
// because nobody would type it or know what it means.
func WithoutNumber(name string) string { return identifyingNumber.ReplaceAllString(name, "") }

// searchName is the form in which ur asks URnetwork for a place. Its search knows
// "philippines" but not "the philippines", and finds "The Netherlands" and "The Hague"
// without their article.
func searchName(name string) string { return strings.TrimPrefix(text.Fold(name), "the ") }

// foldedName is the form in which names of places are compared.
func foldedName(name string) string { return searchName(strings.ReplaceAll(name, ".", "")) }

// isNamed reports whether a typed name is the name of a place, with or without its
// number.
func isNamed(name, typed string) bool {
	typed = foldedName(typed)
	return foldedName(name) == typed || foldedName(WithoutNumber(name)) == typed
}

// countryCodeFor returns the country code that a typed name is or stands for, or
// nothing when it is another name.
func countryCodeFor(typed string) string {
	name := foldedName(typed)
	if countryCode, isCommonName := commonNames[name]; isCommonName {
		return countryCode
	}
	isLetter := func(character byte) bool { return character >= 'a' && character <= 'z' }
	// Folding also makes two letters of one character, such as ß.
	wasTyped := strings.HasSuffix(strings.ToLower(strings.ReplaceAll(typed, ".", "")), name)
	if len(name) == 2 && isLetter(name[0]) && isLetter(name[1]) && wasTyped {
		return name
	}
	return ""
}

// splitQuery returns the names in a query: the place's own, and then those of the places
// around it.
func splitQuery(query string) []string {
	var names []string
	for name := range strings.SplitSeq(query, ",") {
		if foldedName(name) != "" {
			names = append(names, strings.TrimSpace(name))
		}
	}
	return names
}

// readingsOf returns what the names in a query can mean. That is what they say, and also
// URnetwork's own name for a city that has another one.
func readingsOf(names []string) [][]string {
	readings := [][]string{names}
	if ownName, hasAnother := otherCityNames[foldedName(names[0])]; hasAnother {
		readings = append(readings, append(splitQuery(ownName), names[1:]...))
	}
	return readings
}
