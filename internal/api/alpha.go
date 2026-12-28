package api

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// alphaUnit is one SN25α. URnetwork calls a billionth of it a rao.
	alphaUnit = 1_000_000_000
	// alphaStep is the last of the four decimals that String shows.
	alphaStep = alphaUnit / 10_000
)

// Alpha is an amount of SN25α, the token that URnetwork pays people in for
// sharing their connection. It counts billionths of one.
type Alpha int64

// parseAlpha reads an amount as URnetwork sends it: its billionths, in digits.
func parseAlpha(billionths string) (Alpha, error) {
	amount, err := strconv.ParseInt(billionths, 10, 64)
	if err != nil || amount < 0 {
		return 0, fmt.Errorf("URnetwork sent an amount that ur can't read: %q", billionths)
	}
	return Alpha(amount), nil
}

// String shows an amount with four decimals, as URnetwork's apps do. One that is
// too small for that keeps all its digits, so that it doesn't look like nothing.
func (amount Alpha) String() string {
	const symbol = " SN25α"
	if amount > 0 && amount < alphaStep {
		return amount.Decimal() + symbol
	}
	steps := amount/alphaStep + (amount%alphaStep+alphaStep/2)/alphaStep
	return fmt.Sprintf("%d.%04d", steps/(alphaUnit/alphaStep), steps%(alphaUnit/alphaStep)) + symbol
}

// Decimal returns the exact amount as a decimal number, such as "1.25".
func (amount Alpha) Decimal() string {
	digits := fmt.Sprintf("%d.%09d", amount/alphaUnit, amount%alphaUnit)
	return strings.TrimSuffix(strings.TrimRight(digits, "0"), ".")
}
