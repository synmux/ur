package cli

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/text"
)

const unknownPlan = "unknown"

type accountOutput struct {
	Plan          string `json:"plan,omitempty"`
	TotalBytes    int64  `json:"data_total_bytes"`
	UsedBytes     int64  `json:"data_used_bytes"`
	LeftBytes     int64  `json:"data_left_bytes"`
	ReservedBytes int64  `json:"data_reserved_bytes"`
}

func (app *App) accountCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:     "account",
		Aliases: []string{"stats"},
		Short:   "See your plan, data used and data left",
		Long: "See which plan you're on, how much data you have used and how much is left.\n\n" +
			"This counts the data that you have now: your plan's data, your free data and any that you bought. " +
			"When URnetwork renews some of it, that part starts again from nothing used, " +
			"so this isn't a record of everything you have ever used.\n\n" +
			"URnetwork reserves some data for each open connection. What a connection doesn't use comes back when it closes.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return app.showAccount(command.Context(), asJSON)
		},
	}
	addJSONFlag(command, &asJSON)
	return command
}

func (app *App) showAccount(ctx context.Context, asJSON bool) error {
	client, err := app.signedInClient(ctx)
	if err != nil {
		return err
	}
	balance, err := client.Balance(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(app.Stdout, accountOutput{
			Plan:          balance.Plan,
			TotalBytes:    balance.TotalBytes,
			UsedBytes:     balance.UsedBytes(),
			LeftBytes:     balance.LeftBytes,
			ReservedBytes: balance.ReservedBytes,
		})
	}
	var lines strings.Builder
	fmt.Fprintf(&lines, "Plan       %s\n", cmp.Or(text.Printable(balance.Plan), unknownPlan))
	fmt.Fprintf(&lines, "Data used  %s of %s\n", formatBytes(balance.UsedBytes()), formatBytes(balance.TotalBytes))
	fmt.Fprintf(&lines, "Data left  %s\n", formatBytes(balance.LeftBytes))
	// Without this line, used and left wouldn't add up to the total.
	if balance.ReservedBytes > 0 {
		fmt.Fprintf(&lines, "Reserved   %s for open connections\n", formatBytes(balance.ReservedBytes))
	}
	if _, err := fmt.Fprint(app.Stdout, lines.String()); err != nil {
		return fmt.Errorf("couldn't print your account: %w", err)
	}
	return nil
}
