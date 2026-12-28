package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/fleet"
	"github.com/synmux/ur/internal/text"
)

func (app *App) devicesCommand() *cobra.Command {
	var short, asJSON bool
	command := &cobra.Command{
		Use:     "devices [name]...",
		Aliases: []string{"device"},
		Short:   "See the devices on your account",
		Long: "See what URnetwork knows about the devices that are signed in to your account: " +
			"which of them are online, what they run on, and how those that share their connection are doing.\n\n" +
			"Add a name, or the start of an ID, to see only that device. " +
			"Your proxies are in `ur proxy list` instead, because they run on URnetwork's computers.\n\n" +
			"URnetwork forgets a device that hasn't connected for about 30 days. It comes back when you sign in on it again.",
		Example: "ur devices\nur devices attic\nur devices --short",
		RunE: func(command *cobra.Command, arguments []string) error {
			return app.showDevices(command.Context(), arguments, short, asJSON)
		},
	}
	command.Flags().BoolVarP(&short, "short", "s", false, "Print one line for each device")
	addJSONFlag(command, &asJSON)
	command.MarkFlagsMutuallyExclusive("short", "json")
	return command
}

// namedDevice is a device with a label that no other device on the account has.
type namedDevice struct {
	fleet.Device
	label string
}

func (app *App) showDevices(ctx context.Context, references []string, short, asJSON bool) error {
	client, err := app.signedInClient(ctx)
	if err != nil {
		return err
	}
	if app.StdoutIsTerminal && !asJSON {
		app.note("Checking your devices…")
	}
	read := fleet.Read
	if short {
		read = fleet.ReadWithoutDays // since a line has no room for that anyway
	}
	known, err := read(ctx, client)
	if err != nil {
		return err
	}
	signedIn := known.SignedIn()
	shown := make([]namedDevice, 0, len(signedIn))
	for position, label := range deviceNames(signedIn) {
		shown = append(shown, namedDevice{Device: signedIn[position], label: label})
	}
	if len(references) > 0 {
		if shown, err = findDevices(shown, references); err != nil {
			return err
		}
		if known.IsPartial {
			for index := range shown {
				// One failure doesn't say anything about the next device.
				known.StatusesErr = cmp.Or(known.StatusesErr, shown[index].ReadStatus(ctx, client))
			}
			known.IsPartial = false // since URnetwork was asked about each of these
		}
	}

	missing := missingDetails(known)
	switch {
	case asJSON:
		return errors.Join(writeJSON(app.Stdout, describeDevices(shown, known.MadeAt)), missing)
	case len(shown) == 0:
		app.note("No device is signed in to your account. Sign in to URnetwork's app on one, and it shows up here.")
		return missing
	case short:
		err = app.printDeviceTable(shown)
	default:
		err = app.printDeviceCards(shown)
	}
	if err != nil {
		return err
	}
	app.noteLimits(shown, known)
	return missing
}

// missingDetails says what couldn't be shown.
func missingDetails(known fleet.Devices) error {
	var missing []error
	if known.StatusesErr != nil {
		missing = append(missing, fmt.Errorf("couldn't read how sharing is going: %w", known.StatusesErr))
	}
	if known.DaysErr != nil {
		missing = append(missing, fmt.Errorf("couldn't read what your devices shared: %w", known.DaysErr))
	}
	return errors.Join(missing...)
}

// findDevices returns the devices that a person named, in the order of the list.
func findDevices(devices []namedDevice, references []string) ([]namedDevice, error) {
	isWanted := map[string]bool{}
	for len(references) > 0 {
		matches, used := firstDevices(devices, references)
		if len(matches) == 0 {
			return nil, fmt.Errorf("you have no device called %q. Run `ur devices --short` to see yours", strings.TrimSpace(references[0]))
		}
		for _, match := range matches {
			isWanted[match.ClientID] = true
		}
		references = references[used:]
	}
	return slices.DeleteFunc(devices, func(device namedDevice) bool { return !isWanted[device.ClientID] }), nil
}

// firstDevices finds the devices that the first arguments name, and says how many
// of them that took. A name with spaces is several arguments when it has no quotes,
// so it takes as many as it can.
func firstDevices(devices []namedDevice, references []string) (matches []namedDevice, used int) {
	for used = len(references); used > 0; used-- {
		if matches = devicesCalled(devices, strings.Join(references[:used], " ")); len(matches) > 0 {
			break
		}
	}
	return matches, used
}

// devicesCalled finds devices by ID and name, or by the label that ur shows.
func devicesCalled(devices []namedDevice, reference string) []namedDevice {
	matches := text.FindNamed(devices, reference, func(device namedDevice) (string, string) { return device.ClientID, device.Name })
	if len(matches) > 0 {
		return matches
	}
	return text.FindNamed(devices, reference, func(device namedDevice) (string, string) { return device.ClientID, device.label })
}

func (app *App) printDeviceTable(devices []namedDevice) error {
	rows := make([][]string, 0, len(devices))
	for _, device := range devices {
		system := cmp.Or(text.Printable(device.Details.System), unknownSystem)
		rows = append(rows, []string{device.label, app.describePresence(device.Device), system, describeSharingOf(device.Device)})
	}
	return writeTable(app.Stdout, []string{"DEVICE", "STATUS", "SYSTEM", "SHARING"}, rows)
}

func (app *App) printDeviceCards(devices []namedDevice) error {
	cards := make([]card, 0, len(devices))
	for _, device := range devices {
		cards = append(cards, app.deviceCard(device))
	}
	return writeCards(app.Stdout, cards)
}

// noteLimits says what URnetwork left out, and how old its figures are.
func (app *App) noteLimits(shown []namedDevice, known fleet.Devices) {
	if known.IsPartial && slices.ContainsFunc(shown, func(device namedDevice) bool { return device.StatusIsUnknown }) {
		app.note("You share from more devices than URnetwork describes at once. Add the name of a device to see how its sharing is going.")
	}
	hasFigures := slices.ContainsFunc(shown, func(device namedDevice) bool { return device.Day != nil })
	if hasFigures && app.areOld(known.MadeAt) {
		app.note("What was shared in 24 hours is as it was at %s.", formatTime(known.MadeAt, app.Now()))
	}
}
