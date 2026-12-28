package cli

import (
	"testing"
	"time"
)

func TestSentence(test *testing.T) {
	for message, want := range map[string]string{
		"couldn't do it":                     "Couldn't do it.",
		"couldn't do it.":                    "Couldn't do it.",
		"did you mean this?":                 "Did you mean this?",
		"wait…":                              "Wait…",
		"voilà":                              "Voilà.",
		"été":                                "Été.",
		"ur can't do that":                   "ur can't do that.",
		"ur's folder is full":                "ur's folder is full.",
		"urgent":                             "Urgent.",
		"`ur mux` stopped":                   "`ur mux` stopped.",
		"--out is empty":                     "--out is empty.",
		"example.com refused the connection": "example.com refused the connection.",
		"example.com: no answer":             "example.com: no answer.",
		"unknown flag: --nonsense":           "Unknown flag: --nonsense.",
		" a message\nwith\x1b[2J more \n":    "A message with[2J more.",
		"":                                   "",
	} {
		if got := sentence(message); got != want {
			test.Errorf("sentence(%q) = %q, want %q", message, got, want)
		}
	}
}

func TestDescribeWait(test *testing.T) {
	for wait, want := range map[time.Duration]string{
		time.Millisecond: "1 second", 29500 * time.Millisecond: "30 seconds", 90 * time.Second: "90 seconds",
		91 * time.Second: "2 minutes", 90 * time.Minute: "90 minutes", 24 * time.Hour: "24 hours",
	} {
		if got := describeWait(wait); got != want {
			test.Errorf("describeWait(%v) = %q, want %q", wait, got, want)
		}
	}
}
