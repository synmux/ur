package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

const (
	// tallestPicker keeps long lists from filling the terminal.
	tallestPicker = 12
	// headingLines are the title and description above a list.
	headingLines = 2
)

// Prompter asks the user questions. Every method returns errCancelled when the
// user backs out.
type Prompter interface {
	// Secret asks for text that must not be shown.
	Secret(ctx context.Context, title, description string) (string, error)
	// ChooseOne returns the index of the choice that the user picks.
	ChooseOne(ctx context.Context, title, description string, choices []string) (int, error)
	// ChooseSeveral returns the indexes of at least one choice.
	ChooseSeveral(ctx context.Context, title, description string, choices []string) ([]int, error)
	// Confirm asks a yes or no question, with no as the default.
	Confirm(ctx context.Context, question, description, agree string) (bool, error)
}

type terminalPrompter struct {
	input  *os.File
	output *os.File
	// isPlain says that the terminal can't draw anything, so everything is asked in
	// lines of text.
	isPlain bool
}

// ask shows a field until the user has answered. The hint is only for a terminal that is
// plain, where the field shows no description.
func (prompter *terminalPrompter) ask(ctx context.Context, field huh.Field, keys *huh.KeyMap, hint string) error {
	var err error
	if prompter.isPlain {
		err = prompter.askInText(ctx, field, hint)
	} else {
		err = huh.NewForm(huh.NewGroup(&cancellableField{Field: field})).
			WithKeyMap(keys).
			WithInput(prompter.input).
			WithOutput(prompter.output).
			RunWithContext(ctx)
	}
	if errors.Is(err, huh.ErrUserAborted) || ctx.Err() != nil {
		return errCancelled
	}
	if err != nil {
		return fmt.Errorf("couldn't show a prompt: %w", err)
	}
	return nil
}

// askInText asks in lines of text. The field itself would take the end of the input for
// an answer, and wouldn't notice that the user has had enough.
func (prompter *terminalPrompter) askInText(ctx context.Context, field huh.Field, hint string) error {
	output := colorprofile.NewWriter(prompter.output, os.Environ()) // which takes the colours out
	separator := " "
	if strings.Contains(hint, "\n") { // a list, which the sentence isn't a part of
		separator = "\n"
	}
	if _, err := fmt.Fprintln(output, strings.TrimSpace(hint+separator+"Press Ctrl-C to cancel.")); err != nil {
		return err
	}
	// The field stops showing what somebody types when that is a secret.
	if before, err := term.GetState(int(prompter.input.Fd())); err == nil {
		defer func() { _ = term.Restore(int(prompter.input.Fd()), before) }()
	}
	input := &endingInput{File: prompter.input, ended: make(chan struct{})}
	answered := make(chan error, 1)
	go func() {
		field.Init()
		field.Focus()
		answered <- field.RunAccessible(output, input)
	}()
	var err error
	select {
	case err = <-answered:
		if err == nil {
			return nil
		}
	case <-input.ended:
	case <-ctx.Done():
	}
	_, _ = fmt.Fprintln(output) // or the next message would share the line
	if err == nil || errors.Is(err, io.EOF) {
		return errCancelled
	}
	return err
}

// endingInput tells when the input ends, and then never returns, because the field would
// go on with the first choice.
type endingInput struct {
	*os.File
	ended chan struct{}
}

func (input *endingInput) Read(contents []byte) (int, error) {
	count, err := input.File.Read(contents)
	if err != nil {
		close(input.ended)
		select {}
	}
	return count, nil
}

const escape = "esc"

// cancellableField is a field that Esc cancels as Ctrl-C does, and that says so. In the
// search of a list, Esc first ends the search.
type cancellableField struct {
	huh.Field
	hasTyped bool
}

func (field *cancellableField) Update(message tea.Msg) (huh.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyPressMsg:
		if message.String() == escape && field.canCancel() {
			return field, func() tea.Msg { return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl} }
		}
		field.hasTyped = field.hasTyped || message.Text != ""
	case tea.PasteMsg:
		field.hasTyped = true
	}
	updated, command := field.Field.Update(message)
	field.Field = updated.(huh.Field)
	return field, command
}

// canCancel reports whether there is no search that Esc would end.
func (field *cancellableField) canCancel() bool {
	return !field.hasTyped || !slices.ContainsFunc(field.Field.KeyBinds(), usesEscape)
}

func usesEscape(binding key.Binding) bool {
	return binding.Enabled() && slices.Contains(binding.Keys(), escape)
}

// KeyBinds returns the keys for the line below the field.
func (field *cancellableField) KeyBinds() []key.Binding {
	bindings := field.Field.KeyBinds()
	if !field.canCancel() {
		return bindings
	}
	bindings = slices.DeleteFunc(bindings, usesEscape)
	return append(bindings, key.NewBinding(key.WithKeys(escape), key.WithHelp(escape, "cancel")))
}

func (prompter *terminalPrompter) Secret(ctx context.Context, title, description string) (string, error) {
	var answer string
	err := prompter.ask(ctx, huh.NewInput().
		Title(title).
		Description(description).
		EchoMode(huh.EchoModePassword).
		Validate(huh.ValidateNotEmpty()).
		Value(&answer), huh.NewDefaultKeyMap(), description)
	return answer, err
}

func (prompter *terminalPrompter) ChooseOne(
	ctx context.Context, title, description string, choices []string,
) (int, error) {
	var answer int
	field := huh.NewSelect[int]().
		Title(title).
		Description(description).
		Options(indexedOptions(choices)...).
		Value(&answer)
	keys := huh.NewDefaultKeyMap()
	if len(choices) > tallestPicker {
		// The search box takes the place of the title, so the question moves to
		// the line below it.
		searchable := strings.TrimSpace(title + " Type to search. " + description)
		field = field.Description(searchable).Height(tallestPicker + headingLines).Filtering(true)
		// As if the user had started the search. By itself, huh wouldn't let them end it.
		keys.Select.Filter.SetEnabled(false)
		keys.Select.SetFilter.SetEnabled(true)
	}
	err := prompter.ask(ctx, field, keys, description)
	return answer, err
}

func (prompter *terminalPrompter) ChooseSeveral(
	ctx context.Context, title, description string, choices []string,
) ([]int, error) {
	var answer []int
	// huh shows a rule about the answer as an error before the user has done
	// anything, so an empty answer is dealt with afterwards. Left to choose its
	// own height, it also takes the title's lines away from the choices.
	hint := "Enter the number of each one that you want, and then 0."
	err := prompter.ask(ctx, huh.NewMultiSelect[int]().
		Title(title).
		Description(description).
		Options(indexedOptions(choices)...).
		Height(min(len(choices), tallestPicker)+headingLines).
		Value(&answer), huh.NewDefaultKeyMap(), hint)
	if err == nil && len(answer) == 0 {
		if !prompter.isPlain {
			hint = description
		}
		return nil, errors.New(strings.TrimSpace("you didn't choose anything. " + hint))
	}
	return answer, err
}

func (prompter *terminalPrompter) Confirm(
	ctx context.Context, question, description, agree string,
) (bool, error) {
	var answer bool
	err := prompter.ask(ctx, huh.NewConfirm().
		Title(question).
		Description(description).
		Affirmative(agree).
		Negative("Cancel").
		Value(&answer), huh.NewDefaultKeyMap(), description)
	return answer, err
}

func indexedOptions(choices []string) []huh.Option[int] {
	options := make([]huh.Option[int], 0, len(choices))
	for index, choice := range choices {
		options = append(options, huh.NewOption(choice, index))
	}
	return options
}
