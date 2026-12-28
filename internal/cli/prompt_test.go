package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// newPlainPrompter returns a prompter for a terminal that can't draw, what types into it,
// and what reads everything that it has shown.
func newPlainPrompter(test *testing.T) (prompter *terminalPrompter, typing *os.File, shown func() string) {
	test.Helper()
	input, typing, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	reading, output, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		for _, file := range []*os.File{input, typing, reading, output} {
			_ = file.Close()
		}
	})
	return &terminalPrompter{input: input, output: output, isPlain: true}, typing, func() string {
		if err := output.Close(); err != nil {
			test.Fatal(err)
		}
		contents, err := io.ReadAll(reading)
		if err != nil {
			test.Fatal(err)
		}
		return string(contents)
	}
}

func TestPlainPrompts(test *testing.T) {
	choices := []string{"Germany", "Iceland", "Japan"}
	prompter, typing, shown := newPlainPrompter(test)
	if _, err := io.WriteString(typing, "2\n"); err != nil {
		test.Fatal(err)
	}
	if chosen, err := prompter.ChooseOne(test.Context(), "Where?", "Somewhere.", choices); chosen != 1 || err != nil {
		test.Errorf("ChooseOne = %d, %v, want 1", chosen, err)
	}
	text := shown()
	for _, want := range []string{"Somewhere. Press Ctrl-C to cancel.\n", "Where?", "2. Iceland\n"} {
		if !strings.Contains(text, want) {
			test.Errorf("the prompt is %q, want %q in it", text, want)
		}
	}
	if strings.Contains(text, "\x1b") {
		test.Errorf("the prompt has codes in it that the terminal doesn't understand: %q", text)
	}
}

func TestPlainPromptsKeepAListApart(test *testing.T) {
	prompter, typing, shown := newPlainPrompter(test)
	if _, err := io.WriteString(typing, "y\n"); err != nil {
		test.Fatal(err)
	}
	agreed, err := prompter.Confirm(test.Context(), "Remove 2 proxies?", "They will stop working:\nblue\ngreen", "Remove")
	if !agreed || err != nil {
		test.Errorf("Confirm = %v, %v, want true", agreed, err)
	}
	if text, want := shown(), "\ngreen\nPress Ctrl-C to cancel.\n"; !strings.Contains(text, want) {
		test.Errorf("the prompt is %q, want %q in it", text, want)
	}
}

// huh would go on with the first choice, or with no.
func TestPlainPromptsCanBeCancelled(test *testing.T) {
	choices := []string{"Germany", "Iceland"}
	ask := map[string]func(context.Context, *terminalPrompter) error{
		"one": func(ctx context.Context, prompter *terminalPrompter) error {
			_, err := prompter.ChooseOne(ctx, "Where?", "", choices)
			return err
		},
		"several": func(ctx context.Context, prompter *terminalPrompter) error {
			_, err := prompter.ChooseSeveral(ctx, "Where?", "", choices)
			return err
		},
		"yes or no": func(ctx context.Context, prompter *terminalPrompter) error {
			_, err := prompter.Confirm(ctx, "Remove it?", "", "Remove")
			return err
		},
	}
	for name, question := range ask {
		prompter, typing, _ := newPlainPrompter(test)
		if err := typing.Close(); err != nil { // as Ctrl-D does
			test.Fatal(err)
		}
		if err := question(test.Context(), prompter); !errors.Is(err, errCancelled) {
			test.Errorf("%s = %v at the end of the input, want it to be cancelled", name, err)
		}

		prompter, _, _ = newPlainPrompter(test)
		ctx, cancel := context.WithCancel(test.Context())
		time.AfterFunc(10*time.Millisecond, cancel)
		if err := question(ctx, prompter); !errors.Is(err, errCancelled) {
			test.Errorf("%s = %v after Ctrl-C, want it to be cancelled", name, err)
		}
	}
}

func TestEscapeCancels(test *testing.T) {
	type press = tea.KeyPressMsg
	escape, letter, slash := press{Code: tea.KeyEscape}, press{Code: 'e', Text: "e"}, press{Code: '/', Text: "/"}
	options := indexedOptions([]string{"Germany", "Iceland"})
	for _, testCase := range []struct {
		name  string
		field huh.Field
		keys  []tea.Msg
		// cancels says which of the keys do so.
		cancels []bool
	}{
		{"a secret", huh.NewInput(), []tea.Msg{letter, escape}, []bool{false, true}},
		{"a question", huh.NewConfirm(), []tea.Msg{escape}, []bool{true}},
		{"a list", huh.NewSelect[int]().Options(options...), []tea.Msg{letter, escape}, []bool{false, true}},
		{"a search", huh.NewSelect[int]().Options(options...), []tea.Msg{slash, letter, escape, escape, escape}, []bool{false, false, false, false, true}},
		{"a search for several", huh.NewMultiSelect[int]().Options(options...), []tea.Msg{slash, tea.PasteMsg{Content: "e"}, escape, escape, escape}, []bool{false, false, false, false, true}},
	} {
		field := &cancellableField{Field: testCase.field.WithKeyMap(huh.NewDefaultKeyMap())}
		field.Focus()
		var cancels []bool
		for _, pressed := range testCase.keys {
			saysSo := slices.ContainsFunc(field.KeyBinds(), func(binding key.Binding) bool { return binding.Help().Desc == "cancel" })
			_, command := field.Update(pressed)
			isCancelled := false
			if command != nil && pressed == tea.Msg(escape) {
				message, isKey := command().(tea.KeyPressMsg)
				isCancelled = isKey && message.String() == "ctrl+c"
			}
			if pressed == tea.Msg(escape) && saysSo != isCancelled {
				test.Errorf("%s: the line with the keys says that Esc cancels: %v, but it does: %v", testCase.name, saysSo, isCancelled)
			}
			cancels = append(cancels, isCancelled)
		}
		if !slices.Equal(cancels, testCase.cancels) {
			test.Errorf("%s: the keys cancel as in %v, want %v", testCase.name, cancels, testCase.cancels)
		}
	}
}
