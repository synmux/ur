package mum

import (
	"math"
	"slices"

	"github.com/charmbracelet/x/ansi"
)

// The card that means the same as the words. W is white, and C is the colour of
// the card.
var cardPixels = []string{
	".WWWWWWWWWWW.",
	"WCCCCCCCCCCCW",
	"WCCCCCCCCCCCW",
	"WCCCCCWWWWWCW",
	"WCCCCCCWWWWCW",
	"WCCCCCWWWWWCW",
	"WCCCCWWWCWWCW",
	"WCCCWWWCCCWCW",
	"WCCWWWCCCCCCW",
	"WCCCCCCWWWCCW",
	"WCWCCCWWWCCCW",
	"WCWWCWWWCCCCW",
	"WCWWWWWCCCCCW",
	"WCWWWWCCCCCCW",
	"WCWWWWWCCCCCW",
	"WCCCCCCCCCCCW",
	"WCCCCCCCCCCCW",
	".WWWWWWWWWWW.",
}

var cardColours = []colour{
	{0.93, 0.11, 0.14}, {1, 0.78, 0}, {0, 0.62, 0.2}, {0, 0.4, 0.85},
}

const (
	cardSpeed    = 30
	cardSpin     = 5
	cardWave     = 0.09
	cardAspect   = 2 // pixels per row
	trailColumns = 60
	trailBands   = 6
	trailStep    = 4 // columns until the trail goes up or down
	// The rainbow has gone too when a card is this far beyond the edge.
	beyondEdge = 2*trailColumns + 20

	// Cards and letters are twice as large from this many rows on.
	largeRows = 50
)

// card flies past and leaves a rainbow.
type card struct {
	column    float64
	row, wave float64 // the middle of its path, and how far it leaves it
	phase     float64
	speed     float64 // below 0 to the left
	age       float64
}

// rowAt returns where the card is, or was, at a column.
func (flying *card) rowAt(column float64) float64 {
	return flying.row + flying.wave*math.Sin(column*cardWave+flying.phase)
}

func (show *show) dealCard() {
	// Several cards at once don't all come at the same moment.
	outside := float64(len(cardPixels[0])) + show.random.Float64()*float64(show.width)/3
	dealt := card{
		column: -outside, speed: cardSpeed * (0.8 + 0.6*show.random.Float64()),
		row:  float64(show.height) * (0.25 + 0.5*show.random.Float64()),
		wave: float64(show.height) * 0.12, phase: show.random.Float64() * 2 * math.Pi,
		age: show.random.Float64() * 2 * math.Pi,
	}
	if show.random.IntN(2) == 0 {
		dealt.column, dealt.speed = float64(show.width)+outside, -dealt.speed
	}
	show.cards = append(show.cards, dealt)
}

func (show *show) moveCards(seconds float64) {
	for index := range show.cards {
		show.cards[index].column += show.cards[index].speed * seconds
		show.cards[index].age += seconds
	}
	show.cards = slices.DeleteFunc(show.cards, func(flying card) bool {
		return flying.speed < 0 && flying.column < -beyondEdge || flying.speed > 0 && flying.column > float64(show.width+beyondEdge)
	})
}

const (
	logoWidth         = len(logoText) + 4
	logoHeight        = 3
	logoColumnSpeed   = 17
	usualLogoRowSpeed = 5.5
	// It heads for a corner this often. Waiting for it to happen by itself
	// would take too long.
	bouncesToCorner = 6
	cornerReach     = 0.5 // rows, because it is drawn in whole ones
	cornerPrize     = 1000
	cornerBursts    = 7
)

// logo bounces off the edges like the one of a DVD player.
type logo struct {
	at, speed vector
	turn      float64
	bounces   int
	isAiming  bool
}

func (show *show) logoRoom() vector {
	return vector{float64(show.width - logoWidth), float64(show.height - logoHeight - topRows - bottomRows)}
}

// logoRowSpeed varies, or a logo would go from corner to corner for ever in
// some sizes of terminal.
func (show *show) logoRowSpeed() float64 {
	return usualLogoRowSpeed * (0.75 + 0.5*show.random.Float64())
}

// addLogo starts from another corner each time.
func (show *show) addLogo() {
	room, count := show.logoRoom(), len(show.logos)
	added := logo{speed: vector{logoColumnSpeed, show.logoRowSpeed()}, turn: float64(count) * 0.21, bounces: count}
	if count%2 == 1 {
		added.at.column, added.speed.column = room.column, -added.speed.column
	}
	if count%4 >= 2 {
		added.at.row, added.speed.row = room.row, -added.speed.row
	}
	show.logos = append(show.logos, added)
}

// moveLogo keeps a logo in a room whose first row is below the ribbon.
func (show *show) moveLogo(bouncing *logo, seconds float64) {
	room := show.logoRoom()
	if room.column < 1 || room.row < 1 {
		return
	}
	bouncing.at = bouncing.at.plus(bouncing.speed, seconds)
	hitsSide := bouncing.at.column <= 0 && bouncing.speed.column < 0 || bouncing.at.column >= room.column && bouncing.speed.column > 0
	hitsEnd := bouncing.at.row <= 0 && bouncing.speed.row < 0 || bouncing.at.row >= room.row && bouncing.speed.row > 0
	bouncing.at.column = min(max(bouncing.at.column, 0), room.column)
	bouncing.at.row = min(max(bouncing.at.row, 0), room.row)
	if hitsEnd {
		bouncing.speed.row = -bouncing.speed.row
		bouncing.turn += 0.29
	}
	if !hitsSide {
		return
	}
	bouncing.speed.column = -bouncing.speed.column
	bouncing.turn += 0.29
	bouncing.bounces++
	switch isInCorner := min(bouncing.at.row, room.row-bouncing.at.row) < cornerReach; {
	case isInCorner:
		bouncing.isAiming = false
		bouncing.speed.row = math.Copysign(show.logoRowSpeed(), room.row/2-bouncing.at.row)
		show.celebrateCorner()
	case bouncing.isAiming || bouncing.bounces%bouncesToCorner == 0: // it misses after a resize
		target := 0.0
		if bouncing.at.row < room.row/2 {
			target = room.row
		}
		bouncing.isAiming = true
		bouncing.speed.row = (target - bouncing.at.row) * logoColumnSpeed / room.column
	}
}

func (show *show) celebrateCorner() {
	show.announce(cornerAnnouncement)
	show.comebacks += cornerPrize
	for range cornerBursts {
		show.launch(smallBurst)
	}
}

const (
	bubbleLife   = 1.5
	bubbleHeight = 4
	mostBubbles  = 12
	// unspeakable stands for a key such as あ, which is two columns wide.
	unspeakable = "that"
)

// bubble answers a key. In a small terminal, it has no place of its own.
type bubble struct {
	column, row int
	text        string
	age         float64
}

// answer says the only thing that there is to say.
func (show *show) answer(what string) {
	for _, glyph := range what {
		if ansi.StringWidth(string(glyph)) != 1 {
			what = unspeakable // it wouldn't fit into the cells
			break
		}
	}
	said := bubble{text: what + "? no u"}
	if !show.isTiny() {
		spareColumns := show.width - len([]rune(said.text)) - 4
		spareRows := show.height - bubbleHeight - topRows - bottomRows
		if spareColumns < 0 || spareRows < 0 {
			return
		}
		said.column, said.row = show.random.IntN(spareColumns+1), topRows+show.random.IntN(spareRows+1)
	}
	if len(show.bubbles) >= mostBubbles {
		show.bubbles = show.bubbles[1:]
	}
	show.bubbles = append(show.bubbles, said)
}

func (show *show) moveBubbles(seconds float64) {
	for index := range show.bubbles {
		show.bubbles[index].age += seconds
	}
	show.bubbles = slices.DeleteFunc(show.bubbles, func(said bubble) bool { return said.age >= bubbleLife })
}
