package mum

import (
	"fmt"
	"math"
	"strings"
)

const (
	rays = 12
	// The background stays dark, so that the letters stand out and nothing
	// flashes.
	brightRay, darkRay = 0.4, 0.12
	raySwirl           = 0.0035 // turns per column from the middle
	edgeDimming        = 0.45
	dimmingSteps       = 5 // fewer different colours are less to send
	flashStrength      = 0.9

	haloColumns, haloRows = 3, 1
	haloBrightness        = 0.25
	lineHaloBrightness    = 0.1 // for letters that are only lines
	shadowBrightness      = 0.22
	filledBrightness      = 0.62
	filledPaleness        = 0.35

	shimmerInterval = 2.4
	shimmerWidth    = 5
	shimmerSpeed    = 85
)

// draw returns the picture of this moment.
func (show *show) draw() *canvas {
	drawn := newCanvas(show.width, show.height)
	switch {
	case !show.hasBegun() || show.settingIndex < 0:
		show.drawOpening(drawn)
		return drawn
	case show.isTiny():
		show.drawTiny(drawn)
		return drawn
	}
	show.drawBackground(drawn)
	show.drawSparks(drawn, true)
	if show.hasColours {
		for index := range show.cards {
			show.drawTrail(drawn, &show.cards[index])
		}
	}
	show.drawLetters(drawn)
	show.drawSparks(drawn, false)
	if show.hasColours {
		for index := range show.cards {
			show.drawCard(drawn, &show.cards[index])
		}
	}
	for index := range show.logos {
		show.drawLogo(drawn, &show.logos[index])
	}
	show.drawAnnouncement(drawn)
	for index := range show.bubbles {
		drawBubble(drawn, &show.bubbles[index])
	}
	show.drawRibbon(drawn)
	show.drawStatus(drawn)
	return drawn
}

func inkOf(shade colour) func(int) colour { return func(int) colour { return shade } }

// drawOpening pretends that this is a command like all the others.
func (show *show) drawOpening(drawn *canvas) {
	const plainText = 0.85
	spinner := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	line := openingWait
	if show.clock < errorAt {
		line = string(spinner[int(show.clock*12)%len(spinner)]) + " " + openingWait
	}
	for column, glyph := range []rune(line) {
		drawn.put(column, 0, glyph, white.dimmed(plainText))
	}
	if show.clock >= errorAt {
		for column, glyph := range []rune(openingError) {
			shade := white.dimmed(plainText)
			if column < len("Error:") {
				shade = failureRed
			}
			drawn.put(column, 1, glyph, shade)
		}
	}
	for index := range drawn.cells {
		drawn.cells[index].isBold = drawn.cells[index].ink == failureRed
	}
}

// drawTiny is for a terminal that has no room for nonsense.
func (show *show) drawTiny(drawn *canvas) {
	text := []rune(reversalWord)
	if count := len(show.bubbles); count > 0 {
		if answer := []rune(show.bubbles[count-1].text); len(answer) <= show.width {
			text = answer
		}
	}
	column, row := (show.width-len(text))/2, show.height/2
	for index, glyph := range text {
		drawn.put(column+index, row, glyph, hue(show.hueTurn+float64(index)*0.12))
	}
	hint := quitHint
	if show.width < len(hint) {
		hint = shortHint
	}
	if show.height > 2 && show.width >= len(hint) {
		for index, glyph := range []rune(hint) {
			drawn.put((show.width-len(hint))/2+index, show.height-1, glyph, white.dimmed(0.6))
		}
	}
}

func (show *show) drawBackground(drawn *canvas) {
	farthest := math.Hypot(float64(show.width)/2, float64(show.height)/2*cellAspect)
	flash := flashStrength * max(1-(show.clock-bangAt)/flashTime, 0)
	flash *= flash
	for index, place := range show.background {
		turn := place.turn + show.wheel + place.distance*raySwirl
		section := int(math.Floor(turn * rays * 2))
		brightness := darkRay
		if section%2 == 0 {
			brightness = brightRay
		}
		dimming := math.Round(place.distance/farthest*dimmingSteps) / dimmingSteps
		shade := hue(float64(section) / (rays * 2)).dimmed(brightness * (1 - edgeDimming*dimming))
		if flash > 0 {
			shade = shade.mix(white, flash)
		}
		column, pixelRow := index%show.width, index/show.width
		target := drawn.at(column, pixelRow/2)
		if pixelRow%2 == 0 {
			target.paper, target.hasPaper = shade, true
			continue
		}
		// Most cells are the same all over, and a space is less to send.
		if target.paper != shade && show.hasColours {
			target.glyph, target.ink, target.paper = upperHalf, target.paper, shade
		}
	}
	for index := range show.rings {
		show.drawRing(drawn, &show.rings[index])
	}
}

func (show *show) drawRing(drawn *canvas, wave *ring) {
	outer := wave.radius() + wave.width
	glow := wave.glow * (1 - wave.age/wave.life)
	top, bottom := int(wave.from.row-outer/cellAspect), int(wave.from.row+outer/cellAspect)+1
	left, right := int(wave.from.column-outer), int(wave.from.column+outer)+1
	for row := max(top, 0); row <= min(bottom, show.height-1); row++ {
		for column := max(left, 0); column <= min(right, show.width-1); column++ {
			distance := math.Hypot(float64(column)-wave.from.column, (float64(row)-wave.from.row)*cellAspect)
			nearness := 1 - math.Abs(distance-wave.radius())/wave.width
			if nearness > 0 {
				target, light := drawn.at(column, row), hue(wave.turn+distance*0.01)
				target.paper = target.paper.mix(light, glow*nearness)
				target.ink = target.ink.mix(light, glow*nearness)
			}
		}
	}
}

// drawSparks draws the sparks behind the letters, or the ones in front.
func (show *show) drawSparks(drawn *canvas, isBehind bool) {
	for index := range show.sparks {
		glowing := &show.sparks[index]
		if glowing.isBehind != isBehind {
			continue
		}
		column, row := int(math.Round(glowing.at.column)), int(math.Round(glowing.at.row))
		share := glowing.age / glowing.life
		if glowing.isFalling {
			drawn.put(column, row, glowing.glyph(), hue(glowing.turn).mix(white, 0.5-share).dimmed(1.15-share*0.8))
			continue
		}
		strength := math.Sin(share * math.Pi)
		shade := hue(glowing.turn).mix(white, strength)
		drawn.put(column, row, glowing.glyph(), shade)
		if glowing.hasRays && strength > 0.6 {
			for _, ray := range []struct {
				column, row int
				glyph       rune
				brightness  float64
			}{{-1, 0, '─', 1}, {1, 0, '─', 1}, {-2, 0, '╶', 0.6}, {2, 0, '╴', 0.6}, {0, -1, '│', 1}, {0, 1, '│', 1}} {
				drawn.put(column+ray.column, row+ray.row, ray.glyph, shade.dimmed(ray.brightness))
			}
		}
	}
	if !isBehind {
		return
	}
	for index := range show.rockets {
		climbing := &show.rockets[index]
		drawn.put(int(math.Round(climbing.at.column)), int(math.Round(climbing.at.row)), '✶', white)
	}
}

// letterShade is the rainbow that runs over the letters, with a glint now and
// then.
func (show *show) letterShade(column, row float64) colour {
	along := column/float64(show.width)*1.1 + row/float64(show.height)*0.45
	shade := hue(along - show.hueTurn)
	glint := math.Mod(show.clock, shimmerInterval)*shimmerSpeed - 20
	if away := math.Abs(column - row*1.5 - glint*float64(show.width)/120); away < shimmerWidth {
		shade = shade.mix(white, 0.9*(1-away/shimmerWidth))
	}
	return shade
}

func (show *show) drawLetters(drawn *canvas) {
	if show.shown == nil {
		return
	}
	shake := vector{}
	if since := show.clock - bangAt - flightTime; since > 0 && since < shakeTime {
		strength := 1 - since/shakeTime
		shake = vector{math.Sin(since*70) * 3 * strength, math.Cos(since*55) * 1.5 * strength}
	}
	type placedGlyph struct {
		column, row int
		glyph       rune
	}
	placed := make([]placedGlyph, 0, len(show.shown.cells))
	if len(show.flights) > 0 {
		for index := range show.flights {
			flying := &show.flights[index]
			progress := flying.progress(show.clock - show.shownAt)
			at, glyph := flying.at(progress), flying.before
			if progress > 0.5 {
				glyph = flying.after
			}
			placed = append(placed, placedGlyph{int(math.Round(at.column)), int(math.Round(at.row)), glyph})
		}
	} else {
		left, top := show.corner(show.shown)
		for _, part := range show.shown.cells {
			moved := show.dance(part)
			placed = append(placed, placedGlyph{
				left + part.column + int(math.Round(moved.column+shake.column)),
				top + part.row + int(math.Round(moved.row+shake.row)), part.glyph,
			})
		}
	}

	hasHalo := make([]bool, len(drawn.cells))
	for _, part := range placed {
		for row := max(part.row-haloRows, 0); row <= min(part.row+haloRows, show.height-1); row++ {
			for column := max(part.column-haloColumns, 0); column <= min(part.column+haloColumns, show.width-1); column++ {
				hasHalo[row*show.width+column] = true
			}
		}
	}
	brightness := lineHaloBrightness
	if show.shown.font.isScalable {
		brightness = haloBrightness
	}
	for index, isNear := range hasHalo {
		if isNear {
			drawn.cells[index].paper = drawn.cells[index].paper.dimmed(brightness)
			drawn.cells[index].ink = drawn.cells[index].ink.dimmed(brightness)
		}
	}
	if show.shown.font.isScalable {
		for _, part := range placed {
			shade := show.letterShade(float64(part.column), float64(part.row))
			drawn.put(part.column+2, part.row+1, part.glyph, shade.dimmed(shadowBrightness))
		}
	}
	for _, part := range placed {
		shade := show.letterShade(float64(part.column), float64(part.row))
		drawn.put(part.column, part.row, part.glyph, shade)
		if target := drawn.at(part.column, part.row); target != nil && show.shown.font.isFilled {
			target.ink, target.paper = shade.mix(white, filledPaleness), shade.dimmed(filledBrightness)
		}
	}
}

// dance returns how far a character is from where it belongs.
func (show *show) dance(part letterCell) vector {
	since := show.clock - show.shownAt - flightTime
	if len(show.shown.cells) == 0 || since < 0 {
		return vector{}
	}
	energy := min(since/danceFadeIn, 1) * min(float64(show.height-show.shown.height-topRows-bottomRows)/2, 4)
	fromMiddle := float64(show.shown.height)/2 - float64(part.row)
	const jump, wave, sway, everything = 0, 1, 2, 3
	kind := show.fontIndex % 4
	if show.shown.font.starts == nil && (kind == jump || kind == everything) {
		kind = wave + kind%2
	}
	jumping := -math.Abs(math.Sin(since*4.2+float64(part.letter)*0.8)) * energy
	switch kind {
	case jump:
		return vector{0, jumping + energy/2}
	case wave:
		return vector{0, math.Sin(since*5+float64(part.column)*0.13) * energy * 0.45}
	case sway:
		return vector{math.Sin(since*3.4) * fromMiddle * 0.9, math.Sin(since*6.8) * energy * 0.25}
	default:
		return vector{math.Sin(since*3.4+float64(part.letter)) * fromMiddle * 0.5, jumping + energy/2}
	}
}

// drawTrail draws the rainbow behind a card, on its way from where it came.
func (show *show) drawTrail(drawn *canvas, flying *card) {
	step := -math.Copysign(1, flying.speed)
	scale := show.spriteScale()
	middle := flying.column
	for behind := 0; behind < trailColumns*scale; behind++ {
		column := int(math.Round(middle + step*float64(behind)))
		up := (column/trailStep + int(show.clock*7)) & 1
		first := int(math.Round(flying.rowAt(float64(column))*cardAspect)) - trailBands*scale/2 + up
		for pixel := range trailBands * scale {
			drawn.paint(column, first+pixel, hue(0.08+float64(pixel/scale)/trailBands))
		}
	}
}

func (show *show) spriteScale() int {
	if show.height >= largeRows {
		return 2
	}
	return 1
}

// drawCard draws a card that spins around its middle, in the next colour after
// every half turn.
func (show *show) drawCard(drawn *canvas, flying *card) {
	scale := show.spriteScale()
	width, height := len(cardPixels[0])*scale, len(cardPixels)*scale
	turned := flying.age * cardSpin
	side := int(math.Floor(turned/math.Pi+0.5)) % len(cardColours)
	narrowness := max(math.Abs(math.Cos(turned)), 0.12)
	left := int(math.Round(flying.column))
	top := int(math.Round(flying.rowAt(flying.column)*cardAspect)) - height/2
	half := int(math.Round(float64(width) / 2 * narrowness))
	for across := -half; across <= half; across++ {
		source := int(math.Floor((float64(across)/narrowness+float64(width)/2)/float64(scale) + 0.001))
		if source < 0 || source >= len(cardPixels[0]) {
			continue
		}
		for down := range height {
			switch cardPixels[down/scale][source] {
			case 'W':
				drawn.paint(left+across, top+down, white)
			case 'C':
				drawn.paint(left+across, top+down, cardColours[side])
			}
		}
	}
}

func (show *show) drawLogo(drawn *canvas, bouncing *logo) {
	if room := show.logoRoom(); room.column < 1 || room.row < 1 {
		return
	}
	column, row := int(math.Round(bouncing.at.column)), topRows+int(math.Round(bouncing.at.row))
	drawBox(drawn, column, row, logoText, hue(bouncing.turn), night)
}

func drawBox(drawn *canvas, column, row int, text string, ink, paper colour) {
	inside := len([]rune(text)) + 2
	line := make([]rune, inside)
	for index := range line {
		line[index] = '─'
	}
	drawn.write(column, row, "╭"+string(line)+"╮", inkOf(ink), paper)
	drawn.write(column, row+1, "│ "+text+" │", inkOf(ink), paper)
	drawn.write(column, row+2, "╰"+string(line)+"╯", inkOf(ink), paper)
}

func drawBubble(drawn *canvas, said *bubble) {
	drawBox(drawn, said.column, said.row, said.text, black, white)
	drawn.write(said.column+2, said.row+2, "╮╭", inkOf(black), white)
	drawn.write(said.column+2, said.row+3, "╰╯", inkOf(black), white)
}

func (show *show) drawAnnouncement(drawn *canvas) {
	const widthsPerSecond = 2.2
	age := show.clock - show.announcedAt
	if show.announcement == "" || age > announcementTime {
		return
	}
	text := []rune(show.announcement)
	left, row := (show.width-len(text))/2, show.height-bottomRows-4
	// The band opens like a curtain, and closes again.
	reach := int(float64(show.width) * min(age, announcementTime-age) * widthsPerSecond)
	for column := max(show.width/2-reach, 0); column < min(show.width/2+reach, show.width); column++ {
		ink, paper, glyph := black, hue(show.hueTurn*2+float64(column)*0.012), ' '
		index := column - left
		if index >= 0 && index < len(text) {
			glyph = text[index]
			if index >= len(text)-len(settingEnd) && strings.HasSuffix(show.announcement, settingEnd) {
				ink, paper = paper, black // in case somebody hasn't noticed
			}
		}
		for line, shown := range []rune{' ', glyph, ' '} {
			drawn.write(column, row+line-1, string(shown), inkOf(ink), paper)
		}
	}
}

// drawRibbon draws the translations as they pass by.
func (show *show) drawRibbon(drawn *canvas) {
	text := ribbonText()
	first := int(math.Floor(show.slide))
	for column := range show.width {
		index := ((first+column)%len(text) + len(text)) % len(text)
		drawn.write(column, 0, string(text[index]), inkOf(black), hue(float64(column)/float64(show.width)-show.hueTurn))
	}
}

// drawStatus says how to get out first, and then as much as there is room for.
func (show *show) drawStatus(drawn *canvas) {
	line := quitHint
	for _, part := range []string{
		"Comebacks " + formatCount(show.count()),
		"Setting " + settings[show.settingIndex].name,
		"Dignity left 0 B",
	} {
		if longer := part + statusGap + line; len(longer)+2 <= show.width {
			line = longer
		}
	}
	line = fmt.Sprintf("%*s", (show.width+len(line))/2, line)
	line = fmt.Sprintf("%-*s", show.width, line)
	mum := strings.Index(line, settingEnd+statusGap)
	drawn.write(0, show.height-1, line, func(index int) colour {
		if mum >= 0 && index >= mum && index < mum+len(settingEnd) {
			return hue(show.hueTurn*2 + float64(index)*0.05)
		}
		return white
	}, night)
}

func (show *show) count() int { return int(show.comebacks) }
