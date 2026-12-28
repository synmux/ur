// Package earnings works out what sharing a connection has earned, and how the
// devices that share one are doing.
package earnings

import (
	"time"

	"github.com/synmux/ur/internal/api"
)

// mostUnlisted limits how many weeks to add between the settled ones and the
// open one. There is normally one at most, for a day or so.
const mostUnlisted = 4

// State is how far URnetwork has got with a week.
type State string

// The states of a week, in the order that it goes through them.
const (
	// Counting means that data is still being added.
	Counting State = "counting"
	// Waiting means that the data is complete, or nearly, but not what it earns.
	Waiting State = "waiting"
	// Settled means that the earnings are decided.
	Settled State = "settled"
)

// Week is a week of sharing. Its data and its earnings aren't from the same
// seven days: the data goes from Sunday to Sunday, and is settled on the Friday
// after that.
type Week struct {
	State State
	// Settles is when the earnings are decided. It is zero when URnetwork
	// doesn't say.
	Settles time.Time
	// SharedBytes is nil when URnetwork doesn't say.
	SharedBytes *int64
	// CountedUntil is when URnetwork counted the data last. It is zero for a
	// settled week.
	CountedUntil time.Time
	// Earned is nil until the week is settled, and when URnetwork doesn't say.
	Earned *api.Alpha
}

// Weeks puts what URnetwork has settled and what it is still counting in one
// list, newest first.
func Weeks(epochs api.Epochs) []Week {
	var weeks []Week
	open, block := epochs.Open, epochs.Block
	// From Friday to Sunday, the open block ends in the open epoch, and is part
	// of its figure already.
	blockIsSeparate := block != nil && (open == nil || block.Epoch != open.Number)
	if blockIsSeparate {
		week := Week{State: Counting, SharedBytes: &block.SharedBytes, CountedUntil: block.CountedUntil}
		if open != nil {
			week.Settles = open.End.Add(time.Duration(block.Epoch-open.Number) * open.End.Sub(open.Start))
		}
		weeks = append(weeks, week)
	}
	if open != nil {
		week := Week{State: Counting, Settles: open.End, SharedBytes: &open.SharedBytes, CountedUntil: open.CountedUntil}
		if blockIsSeparate {
			week.State = Waiting
		}
		weeks = append(weeks, week)
		weeks = append(weeks, unlistedWeeks(epochs)...)
	}
	for _, epoch := range epochs.Settled {
		weeks = append(weeks, Week{
			State: Settled, Settles: epoch.End, SharedBytes: &epoch.SharedBytes, Earned: epoch.Earned,
		})
	}
	return weeks
}

// CurrentEpoch returns the number of the epoch that data shared now belongs to, or
// 0 when URnetwork doesn't say.
func CurrentEpoch(epochs api.Epochs) int64 {
	switch {
	case epochs.Block != nil:
		return epochs.Block.Epoch
	case epochs.Open != nil:
		return epochs.Open.Number
	}
	return 0
}

// unlistedWeeks returns the epochs that have ended but aren't settled yet.
// URnetwork leaves them out of its answer, so all that is known is when they
// ended.
func unlistedWeeks(epochs api.Epochs) []Week {
	if len(epochs.Settled) == 0 {
		return nil
	}
	open := epochs.Open
	var weeks []Week
	for number := open.Number - 1; number > epochs.Settled[0].Number && len(weeks) < mostUnlisted; number-- {
		sinceThen := time.Duration(open.Number-1-number) * open.End.Sub(open.Start)
		weeks = append(weeks, Week{State: Waiting, Settles: open.Start.Add(-sinceThen)})
	}
	return weeks
}
