package cli

import (
	"slices"
	"testing"

	"github.com/synmux/ur/internal/earnings"
)

func TestDeviceNames(test *testing.T) {
	devices := []earnings.Device{
		{ClientID: "0a1b2c3d-1111-aaaa", Name: "provider"},
		{ClientID: "0b1b2c3d-2222-bbbb", Name: "Attic"},
		{ClientID: "0c1b2c3d-3333-cccc", Name: "provider"},
		{ClientID: "0d1b2c3d-4444-dddd", Name: "Shed\x1b"},
		{ClientID: "0d1b2c3d-5555-eeee", Name: "Shed"},
		{ClientID: "0e1b2c3d-6666-ffff"},
	}
	want := []string{
		"provider (0a1b2c3d)", "Attic", "provider (0c1b2c3d)",
		"Shed (0d1b2c3d-4444-dddd)", "Shed (0d1b2c3d-5555-eeee)", "0e1b2c3d-6666-ffff",
	}
	if got := deviceNames(devices); !slices.Equal(got, want) {
		test.Errorf("got %q, want %q", got, want)
	}
}
