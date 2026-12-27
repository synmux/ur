package mum

import (
	"math"

	"github.com/lucasb-eyer/go-colorful"
)

// colour has a red, a green and a blue part, each from 0 to 1.
type colour struct{ red, green, blue float64 }

const (
	// More steps would look the same, and be much more to send to the terminal.
	rainbowSteps = 96
	// These make every hue about as bright as the others, so that yellow
	// doesn't drown out blue. They ask for more than a screen can show, on
	// purpose.
	rainbowLightness = 0.76
	rainbowChroma    = 0.23
)

var (
	black = colour{}
	white = colour{1, 1, 1}
	night = colour{0.02, 0.01, 0.05}
	// failureRed is for an error that isn't one.
	failureRed = colour{0.95, 0.25, 0.25}

	rainbow = mixRainbow()
)

func mixRainbow() [rainbowSteps]colour {
	var mixed [rainbowSteps]colour
	for step := range mixed {
		shade := colorful.OkLch(rainbowLightness, rainbowChroma, 360*float64(step)/rainbowSteps).Clamped()
		mixed[step] = colour{shade.R, shade.G, shade.B}
	}
	return mixed
}

// hue returns a colour of the rainbow, which starts again at every whole number.
func hue(turn float64) colour {
	turn -= math.Floor(turn)
	return rainbow[int(turn*rainbowSteps)%rainbowSteps]
}

// mix moves a colour towards another one.
func (from colour) mix(to colour, share float64) colour {
	share = min(max(share, 0), 1)
	return colour{
		from.red + (to.red-from.red)*share,
		from.green + (to.green-from.green)*share,
		from.blue + (to.blue-from.blue)*share,
	}
}

func (from colour) dimmed(brightness float64) colour { return black.mix(from, brightness) }

// luminance says how bright a colour looks, from 0 to 1.
func (from colour) luminance() float64 {
	red, green, blue := colorful.Color{R: from.red, G: from.green, B: from.blue}.LinearRgb()
	return 0.2126*red + 0.7152*green + 0.0722*blue
}
