package mum

import (
	"math"
	"slices"
)

// vector is a place on the screen, or a movement in cells per second.
type vector struct{ column, row float64 }

func (from vector) plus(step vector, seconds float64) vector {
	return vector{from.column + step.column*seconds, from.row + step.row*seconds}
}

const (
	// A cell is about twice as tall as it is wide.
	cellAspect = 2
	gravity    = 7
	airDrag    = 1.4
)

// These are all one column wide in every terminal. Emoji and stars such as ★
// aren't.
var (
	twinkleGlyphs = []rune("·+✧✦✸✦✧+·")
	burstGlyphs   = []rune("✹✸✶✶*+··")
	trailGlyphs   = []rune("*+·")
	wordGlyphs    = []rune("nou")
)

// spark is one small thing that glows and goes out.
type spark struct {
	at, speed vector
	age, life float64
	turn      float64 // where its colour is in the rainbow
	// glyphs are what it looks like as it ages.
	glyphs []rune
	// isFalling is for what a firework throws, and hasRays for a sparkle.
	isFalling, hasRays bool
	// isBehind is for what the letters hide.
	isBehind bool
}

func (glowing *spark) glyph() rune {
	return glowing.glyphs[min(int(glowing.age/glowing.life*float64(len(glowing.glyphs))), len(glowing.glyphs)-1)]
}

// rocket climbs to where it bursts.
type rocket struct {
	at, target vector
	size       float64
	turn       float64
}

// ring is a wave of light in the background.
type ring struct {
	from               vector
	age, life          float64
	speed, width, glow float64
	turn               float64
}

func (wave *ring) radius() float64 { return wave.age * wave.speed }

const (
	mostSparks   = 3000
	rocketSpeed  = 34
	smallBurst   = 1.0
	largeBurst   = 1.9
	burstSparks  = 46
	burstSpeed   = 13
	usualRows    = 36 // everything about fireworks grows with the screen
	usualColumns = 90
	clickBurst   = 0.7
	wordyShare   = 0.3
	raysShare    = 0.25
	twinkleLives = 0.9
)

func (show *show) addSpark(glowing spark) {
	if len(show.sparks) < mostSparks {
		show.sparks = append(show.sparks, glowing)
	}
}

func (show *show) twinkle(at vector) {
	show.addSpark(spark{
		at: at, life: twinkleLives * (0.5 + show.random.Float64()), turn: show.random.Float64(),
		glyphs: twinkleGlyphs, hasRays: show.random.Float64() < raysShare,
	})
}

func (show *show) launch(size float64) {
	size *= min(max(float64(show.height)/usualRows, 0.6), 2)
	target := vector{
		show.random.Float64() * float64(show.width),
		float64(show.height) * (0.1 + 0.45*show.random.Float64()),
	}
	show.rockets = append(show.rockets, rocket{
		at:     vector{target.column + (show.random.Float64()-0.5)*20, float64(show.height)},
		target: target, size: size, turn: show.random.Float64(),
	})
}

// burst throws sparks in every direction, in the shape of a chrysanthemum.
func (show *show) burst(at vector, size, turn float64, isBehind bool) {
	glyphs := burstGlyphs
	isWordy := show.random.Float64() < wordyShare
	count := int(burstSparks * size)
	for index := range count {
		angle := 2 * math.Pi * float64(index) / float64(count)
		speed := burstSpeed * size * (0.35 + 0.65*math.Sqrt(show.random.Float64()))
		if isWordy {
			glyphs = wordGlyphs[index%len(wordGlyphs):][:1]
		}
		show.addSpark(spark{
			at: at, speed: vector{math.Cos(angle) * speed * cellAspect, math.Sin(angle) * speed},
			life: 0.9 + 0.9*show.random.Float64(), turn: turn + 0.12*show.random.Float64(),
			glyphs: glyphs, isFalling: true, isBehind: isBehind,
		})
	}
	show.rings = append(show.rings, ring{from: at, life: 0.5, speed: 30 * size, width: 5, glow: 0.25, turn: turn})
	show.comebacks += float64(count)
}

func (show *show) moveSparks(seconds float64) {
	for index := range show.rockets {
		climbing := &show.rockets[index]
		distance := climbing.at.row - climbing.target.row
		share := min(rocketSpeed*seconds/max(distance, 1), 1)
		climbing.at.column += (climbing.target.column - climbing.at.column) * share
		climbing.at.row -= rocketSpeed * seconds
		show.addSpark(spark{
			at: climbing.at, speed: vector{show.random.Float64()*4 - 2, 3},
			life: 0.45, turn: climbing.turn, glyphs: trailGlyphs, isBehind: true,
		})
	}
	show.rockets = slices.DeleteFunc(show.rockets, func(climbing rocket) bool {
		hasArrived := climbing.at.row <= climbing.target.row
		if hasArrived {
			show.burst(climbing.target, climbing.size, climbing.turn, true)
		}
		return hasArrived
	})
	for index := range show.sparks {
		glowing := &show.sparks[index]
		glowing.age += seconds
		glowing.at = glowing.at.plus(glowing.speed, seconds)
		if glowing.isFalling {
			left := math.Exp(-airDrag * seconds)
			glowing.speed.column *= left
			glowing.speed.row = glowing.speed.row*left + gravity*seconds
		}
	}
	show.sparks = slices.DeleteFunc(show.sparks, func(glowing spark) bool { return glowing.age >= glowing.life })
	for index := range show.rings {
		show.rings[index].age += seconds
	}
	show.rings = slices.DeleteFunc(show.rings, func(wave ring) bool { return wave.age >= wave.life })
}
