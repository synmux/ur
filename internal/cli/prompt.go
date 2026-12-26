package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"charm.land/huh/v2"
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
}

func (prompter *terminalPrompter) ask(ctx context.Context, field huh.Field) error {
	err := huh.NewForm(huh.NewGroup(field)).
		WithInput(prompter.input).
		WithOutput(prompter.output).
		RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) || ctx.Err() != nil {
		return errCancelled
	}
	if err != nil {
		return fmt.Errorf("couldn't show a prompt: %w", err)
	}
	return nil
}

func (prompter *terminalPrompter) Secret(ctx context.Context, title, description string) (string, error) {
	var answer string
	err := prompter.ask(ctx, huh.NewInput().
		Title(title).
		Description(description).
		EchoMode(huh.EchoModePassword).
		Validate(huh.ValidateNotEmpty()).
		Value(&answer))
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
	if len(choices) > tallestPicker {
		// The search box takes the place of the title, so the question moves to
		// the line below it.
		field = field.Description(title + " " + description).Height(tallestPicker + headingLines).Filtering(true)
	}
	err := prompter.ask(ctx, field)
	return answer, err
}

func (prompter *terminalPrompter) ChooseSeveral(
	ctx context.Context, title, description string, choices []string,
) ([]int, error) {
	var answer []int
	// huh shows a rule about the answer as an error before the user has done
	// anything, so an empty answer is dealt with afterwards. Left to choose its
	// own height, it also takes the title's lines away from the choices.
	err := prompter.ask(ctx, huh.NewMultiSelect[int]().
		Title(title).
		Description(description).
		Options(indexedOptions(choices)...).
		Height(min(len(choices), tallestPicker)+headingLines).
		Value(&answer))
	if err == nil && len(answer) == 0 {
		return nil, errors.New("you didn't choose anything. " + description)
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
		Value(&answer))
	return answer, err
}

func indexedOptions(choices []string) []huh.Option[int] {
	options := make([]huh.Option[int], 0, len(choices))
	for index, choice := range choices {
		options = append(options, huh.NewOption(choice, index))
	}
	return options
}
