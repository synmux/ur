package cli

import (
	"math"
	"slices"
	"testing"

	"github.com/synmux/ur/internal/fleet"
)

func TestDeviceNames(test *testing.T) {
	devices := []fleet.Device{
		{ClientID: "0a1b2c3d-1111-aaaa", Name: "provider"},
		{ClientID: "0b1b2c3d-2222-bbbb", Name: "Attic"},
		{ClientID: "0c1b2c3d-3333-cccc", Name: "provider"},
		{ClientID: "0d1b2c3d-4444-dddd", Name: "Shed\x1b"},
		{ClientID: "0d1b2c3d-5555-eeee", Name: "Shed"},
		{ClientID: "0e1b2c3d-6666-ffff"},
		{ClientID: "0f1b2c3d-7777-aaaa", Name: "Café"},
		{ClientID: "0a2b2c3d-8888-bbbb", Name: "cafe"},
	}
	want := []string{
		"provider (0a1b2c3d)", "Attic", "provider (0c1b2c3d)",
		"Shed (0d1b2c3d-4444-dddd)", "Shed (0d1b2c3d-5555-eeee)", "0e1b2c3d-6666-ffff",
		"Café (0f1b2c3d)", "cafe (0a2b2c3d)",
	}
	if got := deviceNames(devices, math.MaxInt); !slices.Equal(got, want) {
		test.Errorf("got %q, want %q", got, want)
	}
	// Names that are cut can become the same.
	devices = []fleet.Device{
		{ClientID: "0a1b2c3d-1111-aaaa", Name: "Attic"}, {ClientID: "0b1b2c3d-2222-bbbb", Name: "Attic 1"},
		{ClientID: "0c1b2c3d-3333-cccc", Name: "Attic 2"}, {ClientID: "0d1b2c3d-4444-dddd", Name: "Barn"},
	}
	want = []string{"Attic", "Atti… (0b1b2c3d)", "Atti… (0c1b2c3d)", "Barn"}
	if got := deviceNames(devices, 5); !slices.Equal(got, want) {
		test.Errorf("with short names, got %q, want %q", got, want)
	}
}
