package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/mum"
)

// mumCommand is a joke that people have to find by themselves. Keep it out of
// the help, the completions and the documentation.
func (app *App) mumCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "mum",
		Hidden: true,
		Short:  "no u",
		// Whatever you say about her.
		Args: cobra.ArbitraryArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return app.showMum(command.Context())
		},
	}
}

func (app *App) showMum(ctx context.Context) error {
	if !app.Interactive || !app.StdoutIsTerminal || !canDrawScreens() {
		if _, err := fmt.Fprint(app.Stdout, mum.Plain()); err != nil {
			return fmt.Errorf("couldn't print the answer: %w", err)
		}
		return nil
	}
	watched, stop := context.WithCancel(ctx)
	defer stop() // the screen waits for this
	screen := mum.NewScreen(watched.Done())
	if err := app.runScreen(screen); err != nil {
		return fmt.Errorf("couldn't show the answer: %w", err)
	}
	app.note("Stopped after %s. Ur mum stays on your account for the next time.", countOf(screen.Comebacks(), "comeback"))
	return nil
}
