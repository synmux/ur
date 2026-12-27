package cli

import (
	"cmp"
	"fmt"

	"github.com/synmux/ur/internal/earnings"
	"github.com/synmux/ur/internal/text"
)

// deviceNames returns what to call each device in a list. Several devices can
// have the same name, such as "provider" for those that run URnetwork's own
// program for sharing a connection. Those get the start of their ID too, or all
// of it when they were added so close together that their IDs start the same.
func deviceNames(devices []earnings.Device) []string {
	names := make([]string, len(devices))
	withStart := make([]string, len(devices))
	timesUsed := map[string]int{}
	for position, device := range devices {
		deviceID := text.Printable(device.ClientID)
		names[position] = cmp.Or(text.Printable(device.Name), deviceID)
		withStart[position] = fmt.Sprintf("%s (%.8s)", names[position], deviceID)
		timesUsed[names[position]]++
		timesUsed[withStart[position]]++
	}
	for position, device := range devices {
		switch {
		case timesUsed[names[position]] == 1:
		case timesUsed[withStart[position]] == 1:
			names[position] = withStart[position]
		default:
			names[position] = fmt.Sprintf("%s (%s)", names[position], text.Printable(device.ClientID))
		}
	}
	return names
}
