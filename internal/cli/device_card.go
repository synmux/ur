package cli

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/fleet"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/text"
)

const (
	unknownSystem = "unknown"
	notMeasured   = "not measured yet"
	// limitedReason is ur's own, because URnetwork only says that the connection
	// "isn't eligible". Everything else on the card can be fine.
	limitedReason = "It didn't pass a check that isn't shown here. URnetwork never says which one."
	// closedByLimit is URnetwork's reason for a device that isn't connected because
	// of the account's limit, and not because it went offline.
	closedByLimit = "client_limit"
)

// deviceCard shows everything about a device that means something to a person. The
// JSON has more figures.
func (app *App) deviceCard(device namedDevice) card {
	details := device.Details
	described := card{title: device.label}
	described.add("Status", app.describePresence(device.Device))
	if details.Description != device.Name && text.IsVisible(details.Description) {
		described.add("Description", details.Description)
	}
	described.add("System", details.System)
	described.add("Label", details.Label)
	described.add("Roles", strings.Join(details.Roles, ", "))
	described.add("Added", formatDate(details.AddedTime))
	if details.Exit != nil {
		described.add("Exit", proxy.PlaceOf(*details.Exit))
	}
	described.add("Sharing", describeSharing(device.Device))
	if device.Shares() {
		app.addSharing(&described, device.Device)
	}
	for position, connection := range details.Connections {
		label := "Connected to"
		if position > 0 {
			label = ""
		}
		described.add(label, app.describeConnection(connection, len(details.Connections) > 1))
	}
	described.add("ID", device.ClientID)
	return described
}

// describePresence says whether a device is online, and since when.
func (app *App) describePresence(device fleet.Device) string {
	switch {
	case device.IsOnline():
		return "online since " + formatTime(device.Details.OnlineSince(), app.Now())
	case device.Details.SeenTime.IsZero():
		return "offline"
	}
	// URnetwork doesn't keep when a device went offline.
	return "offline, last connected " + formatHour(device.Details.SeenTime, app.Now())
}

// formatHour is formatTime for a time that URnetwork only knows to the hour.
func formatHour(moment, day time.Time) string {
	moment = moment.Local()
	hour := "about " + moment.Format("15:04")
	if formatDate(moment) == formatDate(day) {
		return hour
	}
	return moment.Format("2 Jan, ") + hour
}

func (app *App) describeConnection(connection api.DeviceConnection, isOneOfSeveral bool) string {
	described := connection.Host
	if part := strings.TrimSpace(connection.Service + " " + connection.Block); part != "" {
		described += " (" + part + ")"
	}
	if isOneOfSeveral {
		described += ", since " + formatTime(connection.OpenedTime, app.Now())
	}
	return described
}

// sharingStates has ur's words for how a device is doing: those that answer whether
// it shares, and those in the JSON, which other programs rely on.
var sharingStates = map[api.SharingState]struct{ answer, inJSON string }{
	api.SharingFine:            {"yes", "sharing"},
	api.SharingTurnedOff:       {"no", "off"},
	api.SharingNotConnected:    {"not connected", "not_connected"},
	api.SharingUnclearLocation: {"location unclear", "location_unclear"},
	api.SharingOwnDevicesOnly:  {"only for your devices", "own_devices_only"},
	api.SharingWarmingUp:       {"warming up", "warming_up"},
	api.SharingUnreliable:      {"drops out too often", "unreliable"},
	api.SharingWebsitesFail:    {"websites don't load", "websites_fail"},
	api.SharingNeedsUpdate:     {"needs an update", "needs_update"},
	api.SharingSlow:            {"slow", "slow"},
	api.SharingLimited:         {"limited by URnetwork", "limited"},
}

// describeSharing says whether a device shares its connection, or what is in the way
// of that.
func describeSharing(device fleet.Device) string {
	switch {
	case device.Status != nil:
		return cmp.Or(sharingStates[device.Status.State].answer, unknownAmount)
	case device.Details == nil:
		return "signed out" // since it shared
	case device.Details.SharesWithEveryone():
		return "switched on" // but whether it goes well isn't known
	case device.StatusIsUnknown:
		return "not with everyone" // but perhaps with the account's own devices
	}
	return "no"
}

// addSharing adds what is known about a device that shares its connection.
func (app *App) addSharing(described *card, device fleet.Device) {
	status := device.Status
	if status != nil {
		described.add("Why", describeReason(*status))
		if status.Country != nil {
			described.add("Country", describeCountry(*status.Country))
		}
		described.add("Offered to", describeAudience(*status))
	}
	described.add("Offered", describeOffers(device))
	described.add("Shared", describeShared(device.Day))
	if device.Day != nil {
		described.add("Connected", formatHours(device.Day.ConnectedTime)+" in 24 hours")
	}
	if status == nil {
		return
	}
	if status.Settled != nil {
		described.add("Paid for", describePayout(*status.Settled))
	}
	if status.State == api.SharingTurnedOff {
		return // nothing is measured then
	}
	described.add("Reliability", describeReliability(*status))
	described.add("Speed", describeScore(status.Score(api.ScoreSpeed), formatSpeed, ""))
	// The delay is on top of what the distance explains.
	described.add("Delay", describeScore(status.Score(api.ScoreDelay), formatDelay, " more than expected"))
	described.add("Websites", app.describeWebsites(*status))
}

// describeReason says why a device isn't offered to everyone. The words are
// URnetwork's own where they help, because they have the numbers that apply now.
func describeReason(status api.SharingStatus) string {
	switch status.State {
	case api.SharingFine, api.SharingTurnedOff:
		return ""
	case api.SharingNotConnected:
		if status.Reason != closedByLimit {
			return ""
		}
	case api.SharingLimited:
		return limitedReason
	}
	return status.Explanation
}

func describeCountry(country api.SharingCountry) string {
	described := cmp.Or(country.Name, strings.ToUpper(country.Code))
	if country.SeenCode != "" && !strings.EqualFold(country.SeenCode, country.Code) {
		return cmp.Or(described, unknownAmount) + ", but websites see it in " + strings.ToUpper(country.SeenCode)
	}
	return described
}

// describeAudience says which people URnetwork offers the device to. Everybody
// asks for either the best connection or the fastest. A device that fails the
// score for one of them is there only for when the others run out.
func describeAudience(status api.SharingStatus) string {
	var wanted, reserve []string
	for _, audience := range []struct{ words, weight, tier string }{
		{"quality", api.ScoreWeightQuality, api.ScoreTierQuality},
		{"speed", api.ScoreWeightSpeed, api.ScoreTierSpeed},
	} {
		weight, tier := status.Score(audience.weight), status.Score(audience.tier)
		if weight == nil || tier == nil || tier.Value == nil {
			continue
		}
		described := fmt.Sprintf("%s (tier %.0f)", audience.words, *tier.Value)
		if weight.Passes && tier.Passes {
			wanted = append(wanted, described)
		} else {
			reserve = append(reserve, described)
		}
	}
	const onlyWhenShort = "only when URnetwork runs out of other devices"
	switch {
	case len(wanted) == 0 && len(reserve) == 0:
		return ""
	case len(reserve) == 0:
		return "people who ask for " + strings.Join(wanted, " or ")
	case len(wanted) == 0:
		return "people who ask for " + strings.Join(reserve, " or ") + ", " + onlyWhenShort
	}
	return "people who ask for " + wanted[0] + ". Those who ask for " + reserve[0] + " get it " + onlyWhenShort
}

func describeOffers(device fleet.Device) string {
	var offers []string
	if device.Status != nil {
		offers = append(offers, countOf(int(device.Status.Offers), "time")+" in the last hour")
	}
	if device.Day != nil {
		offers = append(offers, countOf(int(device.Day.Offers), "time")+" in 24 hours")
	}
	return cmp.Or(strings.Join(offers, ", "), unknownAmount)
}

func describeShared(day *api.SharingDay) string {
	switch {
	case day == nil:
		return unknownAmount
	case day.SharedBytes == 0 && day.Users == 0 && day.Contracts == 0:
		return "nothing in 24 hours"
	}
	return fmt.Sprintf("%s in 24 hours, with %s under %s",
		formatBytes(day.SharedBytes), countOf(int(day.Users), "other device"), countOf(int(day.Contracts), "contract"))
}

// describePayout says how much of what the device shared was paid for.
func describePayout(settled api.SettledData) string {
	const week = " in the last settled week"
	shared := formatBytes(settled.SharedBytes) + week
	switch settled.Payout {
	case api.PayoutPaid:
		return shared
	case api.PayoutSeparately:
		return shared + ", through your own place on the subnet"
	case api.PayoutUnpaid:
		return "none of the " + shared + ", because no wallet was connected"
	case api.PayoutNothing:
		return "nothing, because it shared no data" + week
	}
	return unknownAmount
}

func describeReliability(status api.SharingStatus) string {
	var parts []string
	for _, span := range []struct{ score, words string }{
		{api.ScoreReliability5Minutes, "5 minutes"}, {api.ScoreReliability1Hour, "an hour"}, {api.ScoreReliability12Hours, "12 hours"},
	} {
		if score := status.Score(span.score); score != nil && score.Value != nil {
			parts = append(parts, formatShare(*score.Value)+" over "+span.words+describeShortfall(*score, formatShare))
		}
	}
	return cmp.Or(strings.Join(parts, ", "), notMeasured)
}

// describeScore shows a score with what comes after it, and what it should be when
// it isn't good enough.
func describeScore(score *api.SharingScore, format func(float64) string, suffix string) string {
	if score == nil || score.Value == nil {
		return notMeasured
	}
	return format(*score.Value) + suffix + describeShortfall(*score, format)
}

// describeShortfall says what a score that was measured should be, if it isn't.
func describeShortfall(score api.SharingScore, format func(float64) string) string {
	limit, direction := score.Minimum, "at least"
	if limit == nil {
		limit, direction = score.Maximum, "at most"
	}
	switch {
	case score.Passes || limit == nil:
		return ""
	case format(*score.Value) == format(*limit):
		return " (just misses the limit)" // which would look the same after rounding
	}
	return fmt.Sprintf(" (should be %s %s)", direction, format(*limit))
}

func (app *App) describeWebsites(status api.SharingStatus) string {
	score := status.Score(api.ScoreWebsites)
	if score == nil || score.Value == nil {
		return notMeasured
	}
	described := fmt.Sprintf("%d of %d test pages loaded", score.Count, score.Total) + describeShortfall(*score, formatShare)
	if tested := status.Checks.WebsitesTime; !tested.IsZero() {
		described += ", last tried at " + formatTime(tested, app.Now())
	}
	if score.Problem != "" {
		described += ". " + score.Problem
	}
	return described
}

// formatShare shows a share as a percentage. URnetwork adds up the reliability of
// each connection of a device, so two steady ones give 2.
func formatShare(share float64) string {
	return strconv.FormatFloat(math.Round(min(share, 1)*1000)/10, 'f', -1, 64) + "%"
}

func formatHours(duration time.Duration) string { return fmt.Sprintf("%.1f h", duration.Hours()) }

func formatSpeed(bytesPerSecond float64) string { return fmt.Sprintf("%.2f MB/s", bytesPerSecond/1e6) }

func formatDelay(milliseconds float64) string { return fmt.Sprintf("%.0f ms", max(milliseconds, 0)) }

// areOld reports whether figures from a moment need a remark about their age.
func (app *App) areOld(madeAt time.Time) bool {
	return !madeAt.IsZero() && app.Now().Sub(madeAt) > oldFigures
}
