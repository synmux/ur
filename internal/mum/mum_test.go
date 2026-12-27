package mum

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const testStep = 1.0 / 30

// newTestShow returns a show that goes the same way every time.
func newTestShow(width, height int) *show {
	created := newShow(rand.New(rand.NewPCG(4, 2)))
	created.resize(width, height)
	return created
}

func (show *show) advanceTo(clock float64) {
	for show.clock < clock {
		show.advance(testStep)
	}
}

func TestEverySizeIsFilled(test *testing.T) {
	for _, width := range []int{1, 2, 7, 8, 22, 23, 24, 25, 33, 40, 80, 121, 200} {
		for _, height := range []int{1, 2, 3, 9, 10, 11, 15, 24, 37, 60} {
			for _, hasColours := range []bool{true, false} {
				show := newTestShow(width, height)
				show.hasColours = hasColours
				for _, clock := range []float64{0, 1.5, 2.25, 2.8, 5, 9, 16.8, 20} {
					show.advanceTo(clock)
					if show.hasBegun() { // a key would end the opening
						show.press("x", "x")
					}
					show.point(width/2, height/2)
					show.click(width-1, height-1)
					drawn := show.draw().String()
					if !hasColours {
						drawn = show.draw().plain()
					}
					lines := strings.Split(ansi.Strip(drawn), "\n")
					if len(lines) != height {
						test.Fatalf("%dx%d at %v: it has %d lines", width, height, clock, len(lines))
					}
					for _, line := range lines {
						if ansi.StringWidth(line) != width || len([]rune(line)) != width {
							test.Fatalf("%dx%d at %v: the line %q isn't as wide as the terminal", width, height, clock, line)
						}
					}
				}
			}
		}
	}
}

// Each half of a cell keeps its colour until something else is painted there,
// whatever the cell showed before.
func TestHalvesOfACell(test *testing.T) {
	const upper, lower = 0, 1
	for before, want := range map[rune][2]colour{
		fullBlock: {failureRed, failureRed}, upperHalf: {failureRed, black}, lowerHalf: {black, failureRed},
	} {
		for _, painted := range [][]int{{upper}, {lower}, {upper, lower}, {lower, upper}} {
			drawn, wanted := newCanvas(1, 1), want
			*drawn.at(0, 0) = cell{glyph: before, ink: failureRed, paper: black, hasPaper: true}
			for _, half := range painted {
				drawn.paint(0, half, white)
				wanted[half] = white
			}
			shown := *drawn.at(0, 0)
			got := [2]colour{shown.ink, shown.paper}
			if shown.glyph == lowerHalf {
				got = [2]colour{shown.paper, shown.ink}
			}
			if got != wanted || !shown.hasPaper || shown.glyph != upperHalf && shown.glyph != lowerHalf {
				test.Errorf("after painting %v on %q, the cell is %q with %v, want %v", painted, before, shown.glyph, got, wanted)
			}
		}
	}
}

func TestItCanGoOnForLong(test *testing.T) {
	show := newTestShow(100, 32)
	sizes := []struct{ width, height int }{{40, 12}, {5, 2}, {160, 50}, {24, 10}, {100, 32}}
	for second := range 150 {
		show.advanceTo(float64(second))
		show.draw()
		if second%10 == 9 {
			size := sizes[second/10%len(sizes)]
			show.resize(size.width, size.height)
			show.draw()
		}
		if len(show.sparks) > mostSparks || len(show.cards) > 100 || len(show.rings) > 100 {
			test.Fatalf("after %d s, there are %d sparks, %d cards and %d rings", second, len(show.sparks), len(show.cards), len(show.rings))
		}
	}
	if last := len(settings) - 1; show.settingIndex != last || len(show.logos) != len(settings) {
		test.Errorf("it stopped at setting %d with %d logos", show.settingIndex, len(show.logos))
	}
}

// A few flashes a second can cause a seizure. Only the opening has one.
func TestItDoesNotFlash(test *testing.T) {
	const mostChange, afterFlash = 0.1, bangAt + flashTime
	show := newTestShow(100, 32)
	show.advanceTo(afterFlash)
	var recent []float64
	for show.clock < 90 {
		show.advance(testStep)
		var total float64
		for _, shown := range show.draw().cells {
			ink := 0.4 // of the cell, roughly
			switch shown.glyph {
			case ' ':
				ink = 0
			case upperHalf, lowerHalf:
				ink = 0.5
			case fullBlock:
				ink = 1
			}
			total += ink*shown.ink.luminance() + (1-ink)*shown.paper.luminance()
		}
		recent = append(recent, total/float64(show.width*show.height))
		recent = recent[max(len(recent)-int(1/testStep), 0):]
		if change := slices.Max(recent) - slices.Min(recent); change > mostChange {
			test.Fatalf("at %.1f s, the brightness changes by %.2f in a second", show.clock, change)
		}
	}
}

func TestLetterings(test *testing.T) {
	for _, font := range letterings() {
		if font.width < 20 || font.height < 4 {
			test.Errorf("%s is only %dx%d", font.name, font.width, font.height)
		}
		if font.starts != nil && (len(font.starts) != 3 || !slices.IsSorted(font.starts) || font.starts[2] >= font.width) {
			test.Errorf("the letters of %s start at %v", font.name, font.starts)
		}
		for _, isMirrored := range []bool{false, true} {
			for _, placed := range font.pose(3, isMirrored).cells {
				if placed.column < 0 || placed.column >= 3*font.width || placed.row < 0 || placed.row >= 3*font.height {
					test.Fatalf("%s has a character at %d, %d", font.name, placed.column, placed.row)
				}
			}
		}
	}
	if got := string([]rune{mirrored('`'), mirrored('/'), mirrored('b'), mirrored('█')}); got != `'\d█` {
		test.Errorf("a mirror shows %q", got)
	}
	for _, glyph := range mirrorPairs + "no u█" {
		if again := mirrored(mirrored(glyph)); again != glyph {
			test.Errorf("two mirrors turn %q into %q", glyph, again)
		}
	}
	if len(fitting(fewestColumns, fewestRows)) == 0 {
		test.Error("no lettering fits into the smallest terminal that has room for one")
	}
	if !strings.HasPrefix(Plain(), " _ __ ") || strings.Contains(Plain(), "\x1b") {
		test.Errorf("the plain answer is\n%s", Plain())
	}
}

// Every character has to end up where it belongs.
func TestLettersArrive(test *testing.T) {
	show := newTestShow(100, 32)
	show.advanceTo(bangAt + flightTime/2)
	if len(show.flights) == 0 {
		test.Fatal("nothing flies")
	}
	left, top := show.corner(show.shown)
	arrived := map[[2]int]rune{}
	for _, flying := range show.flights {
		at := flying.at(flying.progress(flightTime))
		arrived[[2]int{int(at.column) - left, int(at.row) - top}] = flying.after
	}
	if len(arrived) != len(show.shown.cells) {
		test.Errorf("%d places are taken, want %d", len(arrived), len(show.shown.cells))
	}
	for _, placed := range show.shown.cells {
		if arrived[[2]int{placed.column, placed.row}] != placed.glyph {
			test.Fatalf("%q isn't where it belongs", placed.glyph)
		}
	}
}

func TestEveryKeyIsAnswered(test *testing.T) {
	show := newTestShow(100, 32)
	show.press("x", "x")
	if !show.hasBegun() || len(show.bubbles) > 0 {
		test.Error("a key during the opening should only end it")
	}
	show.advanceTo(4)
	for _, key := range []string{"x", "enter", "f12"} {
		before := show.count()
		show.press(key, "")
		if want := "│ " + key + "? no u │"; !strings.Contains(show.draw().plain(), want) {
			test.Errorf("%q isn't answered:\n%s", key, show.draw().plain())
		}
		if show.count() <= before {
			test.Errorf("%q doesn't count", key)
		}
	}
	for _, wide := range []string{"あ", "😀", "e\u0301"} {
		show.press(wide, wide)
		if !strings.Contains(show.draw().plain(), "│ that? no u │") {
			test.Errorf("%q isn't answered:\n%s", wide, show.draw().plain())
		}
		for _, line := range strings.Split(show.draw().plain(), "\n") {
			if ansi.StringWidth(line) != show.width {
				test.Errorf("%q moves the line %q", wide, line)
			}
		}
		show.bubbles = nil
	}
	for range 100 {
		show.press("a", "a")
	}
	if len(show.bubbles) > mostBubbles {
		test.Errorf("there are %d answers at once", len(show.bubbles))
	}
}

func TestAnAnswerWithoutRoomReplacesNothing(test *testing.T) {
	show := newTestShow(fewestColumns, fewestRows)
	show.advanceTo(4)
	for range mostBubbles {
		show.press("x", "x")
	}
	before := slices.Clone(show.bubbles)
	show.press("ctrl+shift+alt+pgdown", "")
	if !slices.Equal(before, show.bubbles) {
		test.Errorf("the answers were %v, and now they are %v", before, show.bubbles)
	}
}

func TestSmallTerminalsAnswerToo(test *testing.T) {
	show := newTestShow(fewestColumns-1, fewestRows-1)
	show.advanceTo(4)
	for _, press := range []struct{ key, want string }{
		{"x", "x? no u"}, {"ctrl+shift+alt+pgdown", " no u"}, // the second one is too long
	} {
		show.press(press.key, "")
		if drawn := show.draw().plain(); !strings.Contains(drawn, press.want) || strings.Contains(drawn, "pgdown") {
			test.Errorf("the answer to %s is\n%s", press.key, drawn)
		}
	}
	show.advanceTo(4 + bubbleLife + 0.1)
	if drawn := show.draw().plain(); strings.Contains(drawn, "?") {
		test.Errorf("the answer stays:\n%s", drawn)
	}
	show.press("x", "x")
	show.resize(100, 32)
	if len(show.bubbles) > 0 {
		test.Error("an answer without a place stays when the terminal grows")
	}
}

func TestReverseCard(test *testing.T) {
	show := newTestShow(100, 32)
	show.advanceTo(4)
	usual := show.shown.cells
	for _, typed := range "No u" {
		show.press(string(typed), string(typed))
	}
	if !show.isReversed() || len(show.cards) < reversalCards {
		test.Fatal("saying it first does nothing")
	}
	if slices.Equal(usual, show.shown.cells) {
		test.Error("the letters aren't mirrored")
	}
	show.advanceTo(8)
	if show.direction > -0.9 {
		test.Errorf("the direction is %.2f", show.direction)
	}
	show.advanceTo(4 + reversalTime + 3)
	if show.isReversed() || show.direction < 0.9 {
		test.Error("it doesn't end")
	}
}

func TestLogoHitsTheCorner(test *testing.T) {
	for _, size := range []struct{ width, height int }{{80, 24}, {100, 32}, {47, 13}} {
		show := newTestShow(size.width, size.height)
		for show.clock < 80 && show.announcement != cornerAnnouncement {
			show.advance(testStep)
		}
		room := show.logoRoom()
		if show.announcement != cornerAnnouncement || !slices.ContainsFunc(show.logos, func(bouncing logo) bool {
			nearest := vector{
				min(bouncing.at.column, room.column-bouncing.at.column),
				min(bouncing.at.row, room.row-bouncing.at.row),
			}
			return math.Hypot(nearest.column, nearest.row) < 0.5
		}) {
			test.Errorf("%dx%d: no logo is in a corner after %.0f s: %v", size.width, size.height, show.clock, show.logos)
		}
	}
}

// Every corner counts, also when the logo wasn't aiming for it, and nothing else
// does, also when the terminal changes while it is on its way.
func TestOnlyCornersAreCelebrated(test *testing.T) {
	sizes := []struct{ width, height int }{{80, 24}, {100, 34}, {40, 12}, {120, 41}, {32, 12}}
	show := newTestShow(sizes[0].width, sizes[0].height)
	show.addLogo()
	bouncing := &show.logos[0]
	var aimed, lucky, missed int
	for range 50_000 {
		if show.random.IntN(200) == 0 {
			size := sizes[show.random.IntN(len(sizes))]
			show.resize(size.width, size.height)
		}
		wasAiming, bounces, comebacks := bouncing.isAiming, bouncing.bounces, show.comebacks
		show.moveLogo(bouncing, testStep)
		show.rockets = nil

		shownRow, lastRow := math.Round(bouncing.at.row), show.logoRoom().row
		isInCorner := bouncing.bounces > bounces && (shownRow == 0 || shownRow == lastRow)
		if isCelebrated := show.comebacks > comebacks; isCelebrated != isInCorner {
			test.Fatalf("%dx%d: at %v of %v, celebrated is %t", show.width, show.height, bouncing.at, show.logoRoom(), isCelebrated)
		}
		switch {
		case isInCorner && wasAiming:
			aimed++
		case isInCorner:
			lucky++
		case wasAiming && bouncing.bounces > bounces:
			missed++
			if !bouncing.isAiming {
				test.Fatal("it gives up after a miss")
			}
		}
	}
	if aimed == 0 || lucky == 0 || missed == 0 {
		test.Errorf("this tested %d corners that it aimed for, %d others and %d misses", aimed, lucky, missed)
	}
}

func TestSettings(test *testing.T) {
	for index, chosen := range settings {
		if !strings.HasSuffix(chosen.name, settingEnd) {
			test.Errorf("%s misses the point", chosen.name)
		}
		if index > 0 && (chosen.after <= settings[index-1].after || chosen.intensity <= settings[index-1].intensity) {
			test.Errorf("%s isn't worse than %s", chosen.name, settings[index-1].name)
		}
	}
}

func TestScreen(test *testing.T) {
	ended := make(chan struct{})
	screen := NewScreen(ended)
	if content := screen.View().Content; content != "" {
		test.Errorf("without a size, it draws %q", content)
	}
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	start := time.Now()
	screen.Update(frameMessage(start))
	screen.Update(frameMessage(start.Add(time.Hour)))
	if screen.show.clock > longestStep.Seconds() {
		test.Errorf("a pause of an hour moves it on by %.0f s", screen.show.clock)
	}
	if content := screen.View().Content; !strings.Contains(ansi.Strip(content), openingWait) || !strings.Contains(content, "\x1b[") {
		test.Errorf("it starts with %q", content)
	}
	screen.Update(tea.ColorProfileMsg{Profile: colorprofile.ASCII})
	screen.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	screen.Update(tea.MouseMotionMsg{X: 3, Y: 3})
	screen.Update(tea.MouseClickMsg{X: 3, Y: 3})
	screen.Update(frameMessage(start.Add(time.Hour + frameInterval)))
	if content := screen.View().Content; strings.Contains(content, "\x1b") || !strings.Contains(content, quitHint) {
		test.Errorf("without colours, it draws %q", content)
	}
	for _, key := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: 'q', Text: "Q", Mod: tea.ModShift}, {Code: 'c', Mod: tea.ModCtrl}} {
		if _, command := screen.Update(key); command == nil || command() != tea.Quit() {
			test.Errorf("%s doesn't quit", key)
		}
	}
	close(ended)
	batch, isBatch := screen.Init()().(tea.BatchMsg)
	if !isBatch || !slices.ContainsFunc(batch, func(command tea.Cmd) bool { return command() == tea.Quit() }) {
		test.Error("it doesn't end with ur")
	}
}

func TestFormatCount(test *testing.T) {
	for count, want := range map[int]string{0: "0", 999: "999", 1234567: "1,234,567"} {
		if got := formatCount(count); got != want {
			test.Errorf("%d is shown as %q, want %q", count, got, want)
		}
	}
	if got := fmt.Sprint(hue(-0.25) == hue(0.75), hue(3.5) == hue(0.5)); got != "true true" {
		test.Errorf("the rainbow doesn't go round and round: %s", got)
	}
}
