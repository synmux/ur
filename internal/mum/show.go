package mum

import (
	"math"
	"math/rand/v2"
	"strings"
)

const (
	// The opening looks like any other command of ur.
	errorAt = 1.3
	bangAt  = 2.2

	topRows    = 1
	bottomRows = 1

	// A smaller terminal only gets the words.
	fewestColumns = 24
	fewestRows    = 10

	fontTime     = 6.5 // less when it gets worse
	fontHurry    = 1.8
	flightTime   = 1.1
	flightDelay  = 0.45 // at most, for the last character
	flightSpread = 0.5  // of the screen
	danceFadeIn  = 0.5

	hueSpeed      = 0.35
	wheelSpeed    = 0.16
	ribbonSpeed   = 13
	reversalTime  = 7
	reversalEase  = 4
	reversalWord  = "no u"
	reversalCards = 10

	glitterPerMove = 3

	announcementTime = 2.6
	shakeTime        = 0.5
	flashTime        = 0.6
)

// flight is one character on its way from one lettering to the next.
type flight struct {
	from, bend, to vector
	before, after  rune
	delay          float64
}

func (flying *flight) progress(age float64) float64 {
	share := min(max((age-flying.delay)/(flightTime-flightDelay), 0), 1)
	return share * share * (3 - 2*share)
}

// at follows a curve that bends towards a third point.
func (flying *flight) at(progress float64) vector {
	left := 1 - progress
	return vector{
		left*left*flying.from.column + 2*left*progress*flying.bend.column + progress*progress*flying.to.column,
		left*left*flying.from.row + 2*left*progress*flying.bend.row + progress*progress*flying.to.row,
	}
}

// show is everything that goes on. It knows nothing about the terminal except
// for its size.
type show struct {
	random        *rand.Rand
	width, height int
	hasColours    bool

	clock float64 // seconds since the start
	// These go back when somebody plays a reverse card.
	direction             float64 // from -1 to 1
	hueTurn, wheel, slide float64

	fonts     []*lettering
	fontIndex int
	shown     *pose
	shownAt   float64
	flights   []flight

	settingIndex  int
	announcement  string
	announcedAt   float64
	reversedUntil float64
	typed         string
	comebacks     float64
	untilBurst    float64
	untilCard     float64
	untilTwinkle  float64

	sparks  []spark
	rockets []rocket
	rings   []ring
	cards   []card
	bubbles []bubble
	logos   []logo

	// background holds what doesn't change about each half of a cell.
	background []backdrop
}

// backdrop is where half of a cell is, as seen from the middle.
type backdrop struct{ turn, distance float64 }

func newShow(random *rand.Rand) *show {
	return &show{random: random, hasColours: true, direction: 1, settingIndex: -1, untilCard: 4}
}

func (show *show) hasBegun() bool { return show.clock >= bangAt }

func (show *show) isTiny() bool { return show.width < fewestColumns || show.height < fewestRows }

func (show *show) isReversed() bool { return show.clock < show.reversedUntil }

func (show *show) centre() vector {
	return vector{float64(show.width) / 2, float64(show.height) / 2}
}

// resize fits the show to the terminal.
func (show *show) resize(width, height int) {
	if width == show.width && height == show.height {
		return
	}
	show.width, show.height = width, height
	show.background = make([]backdrop, width*height*cellAspect)
	for index := range show.background {
		across := float64(index%width) + 0.5 - float64(width)/2
		down := float64(index/width) + 0.5 - float64(height)
		show.background[index] = backdrop{math.Atan2(down, across) / (2 * math.Pi), math.Hypot(across, down)}
	}
	show.fonts = fitting(width, height)
	show.flights, show.shown, show.bubbles = nil, nil, nil
	if show.settingIndex >= 0 {
		show.changePose()
		show.flights = nil // they would start in the wrong places
	}
}

// changePose shows the current font, and lets the characters of the last one
// fly to their new places.
func (show *show) changePose() {
	if len(show.fonts) == 0 {
		show.shown, show.flights = nil, nil
		return
	}
	var from []letterCell
	if show.shown != nil {
		left, top := show.corner(show.shown)
		for _, placed := range show.shown.cells {
			from = append(from, letterCell{column: left + placed.column, row: top + placed.row, glyph: placed.glyph})
		}
	}
	font := show.fonts[show.fontIndex%len(show.fonts)]
	show.flyTo(from, font.pose(font.scaleFor(show.width, show.height), show.isReversed()))
}

func (show *show) flyTo(from []letterCell, next *pose) {
	show.shown, show.shownAt, show.flights = next, show.clock, nil
	if len(from) == 0 {
		return
	}
	left, top := show.corner(next)
	centre := show.centre()
	order := show.random.Perm(max(len(from), len(next.cells)))
	for index, shuffled := range order {
		start, end := from[shuffled%len(from)], next.cells[index%len(next.cells)]
		angle := show.random.Float64() * 2 * math.Pi
		reach := flightSpread * (0.4 + show.random.Float64())
		show.flights = append(show.flights, flight{
			from: vector{float64(start.column), float64(start.row)},
			bend: vector{
				centre.column + math.Cos(angle)*reach*float64(show.width)*1.5,
				centre.row + math.Sin(angle)*reach*float64(show.height)*1.5,
			},
			to:     vector{float64(left + end.column), float64(top + end.row)},
			before: start.glyph, after: end.glyph, delay: show.random.Float64() * flightDelay,
		})
	}
}

// corner returns where the letters start.
func (show *show) corner(placed *pose) (column, row int) {
	return (show.width - placed.width) / 2, (show.height - placed.height) / 2
}

func (show *show) announce(text string) { show.announcement, show.announcedAt = text, show.clock }

// advance moves everything on.
func (show *show) advance(seconds float64) {
	show.clock += seconds
	if show.width <= 0 || !show.hasBegun() {
		return
	}
	if show.settingIndex < 0 {
		show.bang()
	}
	show.steer(seconds)
	show.moveBubbles(seconds)
	if show.isTiny() {
		return
	}
	show.escalate(seconds)
	show.moveSparks(seconds)
	show.moveCards(seconds)
	for index := range show.logos {
		show.moveLogo(&show.logos[index], seconds)
	}
	if show.clock-show.shownAt > flightTime {
		show.flights = nil // they have arrived
	}
	if show.clock-show.shownAt > fontTime-fontHurry*settings[show.settingIndex].intensity {
		show.fontIndex++
		show.changePose()
	}
}

// bang ends the opening. Its characters fly off and become the large letters.
func (show *show) bang() {
	show.settingIndex = 0
	show.addLogo()
	var opening []letterCell
	for row, line := range []string{openingWait, openingError} {
		for column, glyph := range []rune(line) {
			if glyph != ' ' {
				opening = append(opening, letterCell{column: column, row: row, glyph: glyph})
			}
		}
	}
	if len(show.fonts) > 0 {
		show.changePose()
		show.flyTo(opening, show.shown)
	}
	show.rings = append(show.rings, ring{from: show.centre(), life: 1.6, speed: 90, width: 14, glow: 0.5})
	for range 4 {
		show.launch(smallBurst)
	}
}

// steer turns the colours, the background and the ribbon, and turns them back
// when somebody has played a reverse card.
func (show *show) steer(seconds float64) {
	wanted := 1.0
	if show.isReversed() {
		wanted = -1
	} else if show.reversedUntil > 0 {
		show.reversedUntil = 0
		show.changePose()
	}
	show.direction += (wanted - show.direction) * min(reversalEase*seconds, 1)
	show.hueTurn += hueSpeed * show.direction * seconds
	show.wheel += wheelSpeed * show.direction * seconds
	show.slide += ribbonSpeed * show.direction * seconds
}

// escalate makes it worse and worse.
func (show *show) escalate(seconds float64) {
	for show.settingIndex+1 < len(settings) && show.clock-bangAt >= settings[show.settingIndex+1].after {
		show.settingIndex++
		show.announce(settingAnnouncement + settings[show.settingIndex].name)
		show.addLogo()
		for range 3 {
			show.launch(largeBurst)
		}
	}
	intensity := settings[show.settingIndex].intensity
	show.comebacks += (5 + 140*intensity*intensity) * seconds

	show.untilBurst -= seconds
	if show.untilBurst <= 0 {
		for range 1 + int(intensity*float64(show.width)/usualColumns) {
			size := smallBurst
			if intensity > 1 && show.random.IntN(3) == 0 {
				size = largeBurst
			}
			show.launch(size)
		}
		show.untilBurst = (0.4 + 0.8*show.random.Float64()) / (0.3 + intensity)
	}
	show.untilCard -= seconds
	if show.untilCard <= 0 {
		show.dealCard()
		show.untilCard = (3 + 3*show.random.Float64()) / (0.5 + intensity)
	}
	const cellsPerTwinkle = 260
	show.untilTwinkle -= seconds
	for show.untilTwinkle <= 0 {
		show.untilTwinkle += cellsPerTwinkle / (float64(show.width*show.height) * (0.6 + intensity))
		show.twinkle(show.placeToTwinkle())
	}
}

// placeToTwinkle prefers the letters.
func (show *show) placeToTwinkle() vector {
	if show.shown != nil && len(show.flights) == 0 && show.random.IntN(2) == 0 {
		left, top := show.corner(show.shown)
		placed := show.shown.cells[show.random.IntN(len(show.shown.cells))]
		return vector{float64(left + placed.column), float64(top + placed.row)}
	}
	return vector{show.random.Float64() * float64(show.width), show.random.Float64() * float64(show.height)}
}

// press reacts to a key, by its name and by what it types.
func (show *show) press(name, text string) {
	if !show.hasBegun() {
		show.clock = bangAt // some people can't wait
		return
	}
	show.comebacks++
	show.answer(name)
	if show.isTiny() {
		return
	}
	show.launch(clickBurst)
	show.typed += strings.ToLower(text)
	show.typed = show.typed[max(len(show.typed)-len(reversalWord), 0):]
	if show.typed == reversalWord {
		show.typed = ""
		show.reverse()
	}
}

// reverse is what happens to people who say it first.
func (show *show) reverse() {
	show.reversedUntil = show.clock + reversalTime
	show.announce(reversalAnnouncement)
	show.changePose()
	for range reversalCards {
		show.dealCard()
	}
	show.comebacks *= 2
}

// point leaves glitter behind the mouse, and click sets it off.
func (show *show) point(column, row int) {
	if !show.hasBegun() || show.isTiny() {
		return
	}
	for range glitterPerMove {
		show.addSpark(spark{
			at:    vector{float64(column) + show.random.Float64()*5 - 2.5, float64(row) + show.random.Float64()*2 - 1},
			speed: vector{show.random.Float64()*6 - 3, 1 + 2*show.random.Float64()},
			life:  0.4 + 0.8*show.random.Float64(), turn: show.random.Float64(), glyphs: twinkleGlyphs,
		})
	}
}

func (show *show) click(column, row int) {
	if show.hasBegun() && !show.isTiny() {
		show.burst(vector{float64(column), float64(row)}, clickBurst, show.random.Float64(), false)
	}
}
