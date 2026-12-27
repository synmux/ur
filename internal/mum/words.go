package mum

import (
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// translations are "no u" in the languages, and other things, that have only
// characters of one column.
var translations = []string{
	"no u", "non, toi", "nein, du", "no, tú", "nee, jij", "nej, du", "não, tu", "ei kun sinä", "nie, ty",
	"όχι, εσύ", "нет, ты", "hayır, sen", "nem, te", "na, ti", "immo tu", "ne, vi", "ghobe', SoH",
	"-. ---  ..-", "6e 6f 20 75", "bm8gdQ==", "ab h", "n ou", "sudo no u", "HTTP 406 no u",
}

// setting is how bad it has got.
type setting struct {
	name  string
	after float64 // seconds
	// intensity goes from 0 to 1, and beyond.
	intensity float64
}

// settingEnd is how all the settings end.
const settingEnd = "MUM"

var settings = []setting{
	{"MINIMUM", 0, 0.2},
	{"OPTIMUM", 14, 0.55},
	{"MAXIMUM", 38, 1},
	{"CHRYSANTHEMUM", 70, 1.5},
}

const (
	openingWait  = "Connecting to ur mum. Location: best available."
	openingError = "Error: No u."
	quitHint     = "Press q to admit defeat"
	shortHint    = "q quits"

	settingAnnouncement  = "Setting: "
	reversalAnnouncement = "✦ u on ✦"
	cornerAnnouncement   = "✦ IT HIT THE CORNER ✦"

	statusGap = "   "
	ribbonGap = " ✦ "
	logoText  = "ur mum"
)

// ribbonText is what goes round and round at the top.
func ribbonText() []rune { return []rune(strings.Join(translations, ribbonGap) + ribbonGap) }

// formatCount writes a number the way that people read it.
func formatCount(count int) string {
	return message.NewPrinter(language.BritishEnglish).Sprintf("%d", count)
}
