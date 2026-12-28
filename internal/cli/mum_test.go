package cli_test

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/synmux/ur/internal/mum"
)

func TestMumWithoutATerminal(test *testing.T) {
	fixture := newFixture(test)
	for _, arguments := range [][]string{{"mum"}, {"mum", "is", "lovely"}} {
		if stdout, stderr := fixture.mustRun(arguments...); stdout != mum.Plain() || stderr != "" {
			test.Errorf("%q prints %q and %q", arguments, stdout, stderr)
		}
	}
}

// It is only fun if nobody tells you about it.
func TestMumIsASecret(test *testing.T) {
	const secret = "mum"
	fixture := newFixture(test)
	for _, arguments := range [][]string{
		{}, {"--help"}, {"help"}, {"man"}, {"mux", "--help"},
		{"__complete", ""}, {"__complete", "m"}, {"__complete", "mu"}, {"__complete", "help", "m"},
		{"completion", "bash"}, {"completion", "fish"}, {"completion", "powershell"}, {"completion", "zsh"},
	} {
		if stdout, stderr := fixture.mustRun(arguments...); hasWord(stdout+stderr, secret) {
			test.Errorf("ur %s gives it away", strings.Join(arguments, " "))
		}
	}
	for _, typo := range []string{"mun", "mu", "muz", "mumm", "umm"} {
		_, stderr, exitCode := fixture.run(typo)
		if exitCode == 0 || hasWord(stderr, secret) {
			test.Errorf("ur %s exits with %d and gives it away: %s", typo, exitCode, stderr)
		}
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		test.Fatal(err)
	}
	if hasWord(string(readme), secret) {
		test.Error("the README gives it away")
	}
}

// hasWord finds a word whatever is around it, and in small or capital letters.
func hasWord(text, wanted string) bool {
	words := strings.FieldsFunc(text, func(character rune) bool { return !unicode.IsLetter(character) })
	return slices.ContainsFunc(words, func(word string) bool { return strings.EqualFold(word, wanted) })
}

func TestMumRunsUntilTheUserGivesUp(test *testing.T) {
	for name, giveUp := range map[string]func(keys io.Writer, stop func()){
		"q":      func(keys io.Writer, _ func()) { _, _ = io.WriteString(keys, "xq") },
		"Ctrl-C": func(keys io.Writer, _ func()) { _, _ = io.WriteString(keys, "\x03") },
		"signal": func(_ io.Writer, stop func()) { stop() },
	} {
		test.Run(name, func(test *testing.T) {
			test.Setenv("TERM", "xterm-256color")
			fixture := newFixture(test)
			keys, typed := io.Pipe()
			defer func() { _ = keys.Close() }()
			var stderr sharedBuffer
			fixture.app.Stdin, fixture.app.Stderr = keys, &stderr
			fixture.app.Interactive, fixture.app.StdoutIsTerminal = true, true
			fixture.app.ScreenOptions = []tea.ProgramOption{tea.WithWindowSize(80, 24)}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			ended := make(chan int, 1)
			go func() { ended <- fixture.app.Run(ctx, []string{"mum"}) }()

			select {
			case exitCode := <-ended:
				test.Fatalf("it exits with %d by itself: %s", exitCode, stderr.String())
			case <-time.After(300 * time.Millisecond):
			}
			giveUp(typed, stop)
			select {
			case exitCode := <-ended:
				if exitCode != 0 {
					test.Errorf("it exits with %d", exitCode)
				}
			case <-time.After(longestMuxWait):
				test.Fatal("it doesn't stop")
			}
			if want := "Ur mum stays on your account for the next time.\n"; !strings.HasSuffix(stderr.String(), want) {
				test.Errorf("the last words are %q", stderr.String())
			}
		})
	}
}
