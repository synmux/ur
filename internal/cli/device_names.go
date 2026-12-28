package cli

import (
	"cmp"
	"fmt"

	"github.com/synmux/ur/internal/fleet"
	"github.com/synmux/ur/internal/text"
)

// longestNameInTable is how many characters of a name a table has room for. That is
// enough for an ID, which is shown for a device without a name.
const longestNameInTable = 40

// deviceNames returns what to call each device in a list. A name that is longer
// than the limit is cut. Several devices can have the same name, such as "provider"
// for those that run URnetwork's own program for sharing a connection. Those get the
// start of their ID too, or all of it when they were added so close together that
// their IDs start the same. Capitals and accents don't make a difference, as when a
// person names a device.
func deviceNames(devices []fleet.Device, limit int) []string {
	names := make([]string, len(devices))
	withStart := make([]string, len(devices))
	timesUsed := map[string]int{}
	for position, device := range devices {
		deviceID := text.Printable(device.ClientID)
		names[position] = text.Truncate(cmp.Or(text.Printable(device.Name), deviceID), limit)
		withStart[position] = fmt.Sprintf("%s (%.8s)", names[position], deviceID)
		timesUsed[text.Fold(names[position])]++
		timesUsed[text.Fold(withStart[position])]++
	}
	for position, device := range devices {
		switch {
		case timesUsed[text.Fold(names[position])] == 1:
		case timesUsed[text.Fold(withStart[position])] == 1:
			names[position] = withStart[position]
		default:
			names[position] = fmt.Sprintf("%s (%s)", names[position], text.Printable(device.ClientID))
		}
	}
	return names
}
