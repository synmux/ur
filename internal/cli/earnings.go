package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/earnings"
	"github.com/synmux/ur/internal/text"
)

const (
	usualWeeks = 8
	// mostDevicesShown keeps the list readable for people who share from
	// hundreds of devices. The JSON has them all.
	mostDevicesShown = 20
	// oldFigures is how old the figures about devices can be without saying so.
	oldFigures = 15 * time.Minute

	unknownAmount = "unknown"
)

type earningsOutput struct {
	// The amounts are in SN25α, as text, so that no program rounds them. They
	// are left out when URnetwork didn't say.
	Claimable       string         `json:"claimable,omitempty"`
	Confirming      string         `json:"confirming,omitempty"`
	Claimed         string         `json:"claimed,omitempty"`
	WalletConnected *bool          `json:"wallet_connected,omitempty"`
	Weeks           []weekOutput   `json:"weeks"`
	Devices         []deviceOutput `json:"devices,omitzero"`
	DevicesAsOf     time.Time      `json:"devices_as_of,omitzero"`
}

type weekOutput struct {
	State        earnings.State `json:"state"`
	Settles      time.Time      `json:"settles,omitzero"`
	SharedBytes  *int64         `json:"shared_bytes,omitempty"`
	CountedUntil time.Time      `json:"counted_until,omitzero"`
	Earned       string         `json:"earned,omitempty"`
}

type deviceOutput struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// These three are left out for a device that has only just begun to share.
	Connected      *bool            `json:"connected,omitempty"`
	SharedBytes    *int64           `json:"shared_bytes_24h,omitempty"`
	ConnectedHours *float64         `json:"connected_hours_24h,omitempty"`
	State          api.SharingState `json:"state,omitempty"`
	Offers         *int64           `json:"offers_1h,omitempty"`
}

func (app *App) earningsCommand() *cobra.Command {
	var weeks int
	var asJSON bool
	command := &cobra.Command{
		Use:   "earnings",
		Short: "See what sharing your connection has earned",
		Long: "See what you have earned by sharing your connection with URnetwork, week by week, " +
			"and how each of the devices that share it is doing.\n\n" +
			"URnetwork pays in SN25α, a token that it settles once a week, on a Friday. " +
			"What you can claim is collected in URnetwork's own app. ur only shows it.\n\n" +
			"The data of this week is a few hours behind, and that of each device an hour or two.",
		Example: "ur earnings\nur earnings --weeks 26",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if weeks < 1 || weeks > api.MaximumEpochs {
				return fmt.Errorf("--weeks must be between 1 and %d", api.MaximumEpochs)
			}
			return app.showEarnings(command.Context(), weeks, asJSON)
		},
	}
	command.Flags().IntVarP(&weeks, "weeks", "w", usualWeeks, "How many settled weeks to show")
	addJSONFlag(command, &asJSON)
	return command
}

// found is an answer, or why there is none.
type found[Answer any] struct {
	answer Answer
	err    error
}

// inBackground starts a function and returns another one that waits for it.
func inBackground[Answer any](read func() (Answer, error)) (wait func() found[Answer]) {
	results := make(chan found[Answer], 1)
	go func() {
		answer, err := read()
		results <- found[Answer]{answer, err}
	}()
	return func() found[Answer] { return <-results }
}

func (app *App) showEarnings(ctx context.Context, limit int, asJSON bool) error {
	client, err := app.signedInClient(ctx)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// The devices take several seconds and the rest doesn't, so everything is
	// asked for at the same time, but the devices are shown last.
	waitForDevices := inBackground(func() (earnings.Devices, error) { return earnings.ReadDevices(ctx, client) })
	waitForWallets := inBackground(func() (earnings.Wallets, error) { return earnings.ReadWallets(ctx, client) })
	epochs, err := client.Epochs(ctx, limit)
	if err != nil {
		return err
	}
	weeks, wallets := earnings.Weeks(epochs), waitForWallets()
	arePaid := wallets.answer.ArePaidIn(earnings.CurrentEpoch(epochs))
	if asJSON {
		devices := waitForDevices()
		return errors.Join(
			writeJSON(app.Stdout, describeEarnings(weeks, wallets, arePaid, devices)), missingEarnings(wallets.err, devices.err),
		)
	}

	if err := app.printWeeks(weeks, wallets, arePaid); err != nil {
		return err
	}
	if app.StdoutIsTerminal {
		app.note("Checking your devices…")
	}
	devices := waitForDevices()
	if devices.err == nil {
		if err := app.printDevices(devices.answer); err != nil {
			return err
		}
	}
	app.noteUnpaid(weeks, wallets.err == nil && !arePaid, devices.answer)
	return missingEarnings(wallets.err, devices.err)
}

// missingEarnings says what couldn't be shown.
func missingEarnings(walletsErr, devicesErr error) error {
	var missing []error
	if walletsErr != nil {
		missing = append(missing, fmt.Errorf("couldn't read what you can claim: %w", walletsErr))
	}
	if devicesErr != nil {
		missing = append(missing, fmt.Errorf("couldn't read how your devices are doing: %w", devicesErr))
	}
	return errors.Join(missing...)
}

// describeEarnings puts everything together for other programs.
func describeEarnings(
	weeks []earnings.Week, wallets found[earnings.Wallets], arePaid bool, devices found[earnings.Devices],
) earningsOutput {
	output := earningsOutput{Weeks: []weekOutput{}}
	if wallets.err == nil {
		output.Claimable = wallets.answer.Claimable.Decimal()
		output.Confirming = wallets.answer.Confirming.Decimal()
		output.Claimed = wallets.answer.Claimed.Decimal()
		output.WalletConnected = &arePaid
	}
	for _, week := range weeks {
		described := weekOutput{
			State: week.State, Settles: inUTC(week.Settles), SharedBytes: week.SharedBytes, CountedUntil: inUTC(week.CountedUntil),
		}
		if week.Earned != nil {
			described.Earned = week.Earned.Decimal()
		}
		output.Weeks = append(output.Weeks, described)
	}
	if devices.err != nil {
		return output
	}
	output.DevicesAsOf = inUTC(devices.answer.MadeAt)
	output.Devices = []deviceOutput{}
	for _, device := range devices.answer.List {
		described := deviceOutput{ID: device.ClientID, Name: device.Name}
		if day := device.Day; day != nil {
			hours := day.ConnectedTime.Hours()
			described.Connected, described.SharedBytes, described.ConnectedHours = &day.Connected, &day.SharedBytes, &hours
		}
		if device.Status != nil {
			described.State, described.Offers = device.Status.State, &device.Status.Offers
		}
		output.Devices = append(output.Devices, described)
	}
	return output
}

// inUTC keeps the zero time as it is, so that it can be left out.
func inUTC(moment time.Time) time.Time {
	if moment.IsZero() {
		return time.Time{}
	}
	return moment.UTC().Truncate(time.Second)
}

// mayHaveShared reports whether there can be data in the weeks. What is unknown
// counts: URnetwork leaves out a settled amount only when it isn't zero, and says
// nothing about a week that has ended but isn't settled.
func mayHaveShared(weeks []earnings.Week) bool {
	return slices.ContainsFunc(weeks, func(week earnings.Week) bool {
		if week.State == earnings.Settled && (week.Earned == nil || *week.Earned > 0) {
			return true
		}
		return week.SharedBytes == nil || *week.SharedBytes > 0
	})
}

func (app *App) printWeeks(weeks []earnings.Week, wallets found[earnings.Wallets], arePaid bool) error {
	var lines strings.Builder
	balance := wallets.answer.WalletBalance
	switch {
	case wallets.err != nil:
		fmt.Fprintf(&lines, "Ready to claim  %s\n\n", unknownAmount)
	case arePaid || balance != api.WalletBalance{}:
		fmt.Fprintf(&lines, "Ready to claim  %s\n", balance.Claimable)
		if balance.Confirming > 0 {
			fmt.Fprintf(&lines, "Confirming      %s\n", balance.Confirming)
		}
		fmt.Fprintf(&lines, "Claimed before  %s\n\n", balance.Claimed)
	}
	if !mayHaveShared(weeks) {
		return app.printEarningsText(lines.String() + "You haven't shared any data in these weeks.\n")
	}
	if err := app.printEarningsText(lines.String()); err != nil {
		return err
	}
	rows := make([][]string, 0, len(weeks))
	for _, week := range weeks {
		shared := unknownAmount
		if week.SharedBytes != nil {
			shared = formatBytes(*week.SharedBytes)
		}
		rows = append(rows, []string{formatDate(week.Settles), shared, app.describeEarned(week)})
	}
	return writeTable(app.Stdout, []string{"SETTLEMENT", "DATA SHARED", "EARNED"}, rows)
}

func (app *App) printEarningsText(lines string) error {
	if _, err := io.WriteString(app.Stdout, lines); err != nil {
		return fmt.Errorf("couldn't print your earnings: %w", err)
	}
	return nil
}

func (app *App) describeEarned(week earnings.Week) string {
	switch {
	case week.State == earnings.Counting:
		return "still counting, up to " + formatTime(week.CountedUntil, app.Now())
	case week.State == earnings.Waiting:
		return "not settled yet"
	case week.Earned == nil:
		return unknownAmount
	case *week.Earned == 0:
		return "nothing"
	}
	return week.Earned.String()
}

func (app *App) printDevices(devices earnings.Devices) error {
	if len(devices.List) == 0 {
		return app.printEarningsText("\nNone of your devices shares its connection.\n")
	}
	if err := app.printEarningsText("\n"); err != nil {
		return err
	}
	shown := devices.List[:min(len(devices.List), mostDevicesShown)]
	rows := make([][]string, 0, len(shown))
	for _, device := range shown {
		shared, connected, offers := unknownAmount, unknownAmount, unknownAmount
		if device.Day != nil {
			shared, connected = formatBytes(device.Day.SharedBytes), fmt.Sprintf("%.1f h", device.Day.ConnectedTime.Hours())
		}
		if device.Status != nil {
			offers = countOf(int(device.Status.Offers), "time")
		}
		rows = append(rows, []string{
			cmp.Or(text.Printable(device.Name), text.Printable(device.ClientID)), describeSharing(device), shared, connected, offers,
		})
	}
	headings := []string{"DEVICE", "STATUS", "SHARED (24 H)", "CONNECTED (24 H)", "OFFERED (1 H)"}
	if err := writeTable(app.Stdout, headings, rows); err != nil {
		return err
	}
	if left := devices.List[len(shown):]; len(left) > 0 {
		app.note("The list leaves out %s. `ur earnings --json` has them all.", countOf(len(left), "device"))
	}
	if madeAt := devices.MadeAt; !madeAt.IsZero() && app.Now().Sub(madeAt) > oldFigures {
		app.note("URnetwork last looked at your devices at %s.", formatTime(madeAt, app.Now()))
	}
	return nil
}

// sharingStates says how a device is doing in a few words.
var sharingStates = map[api.SharingState]string{
	api.SharingFine:            "sharing",
	api.SharingTurnedOff:       "sharing is off",
	api.SharingNotConnected:    "not connected",
	api.SharingUnclearLocation: "location unclear",
	api.SharingOwnDevicesOnly:  "only for your devices",
	api.SharingWarmingUp:       "warming up",
	api.SharingUnreliable:      "drops out too often",
	api.SharingWebsitesFail:    "websites don't load",
	api.SharingNeedsUpdate:     "needs an update",
	api.SharingSlow:            "slow",
	api.SharingLimited:         "limited by URnetwork",
}

func describeSharing(device earnings.Device) string {
	if device.Status != nil {
		if state, isKnown := sharingStates[device.Status.State]; isKnown {
			return state
		}
	}
	switch {
	case device.Day == nil:
		return unknownAmount
	case device.Day.Connected:
		return "connected"
	}
	return "not connected"
}

// noteUnpaid says when sharing earns nothing because there is nowhere to pay it.
func (app *App) noteUnpaid(weeks []earnings.Week, isUnpaid bool, devices earnings.Devices) {
	switch {
	case isUnpaid:
		if mayHaveShared(weeks) || len(devices.List) > 0 {
			app.note("Your account has no wallet to pay, so sharing earns nothing. Connect one in URnetwork's app.")
		}
	case devices.UnpaidBytes > 0:
		app.note("%s of the data in the last settled week earned nothing, because no wallet was connected for it.",
			formatBytes(devices.UnpaidBytes))
	}
}
