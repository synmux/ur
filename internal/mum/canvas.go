package mum

import (
	"strconv"
	"strings"
)

// cell is one character of the terminal.
type cell struct {
	glyph rune
	ink   colour
	paper colour
	// hasPaper is false where the terminal's own background shows.
	hasPaper bool
	isBold   bool
}

// canvas is what the terminal shows at one moment.
type canvas struct {
	width, height int
	cells         []cell
}

func newCanvas(width, height int) *canvas {
	drawn := &canvas{width: width, height: height, cells: make([]cell, width*height)}
	for index := range drawn.cells {
		drawn.cells[index].glyph = ' '
	}
	return drawn
}

// at returns a cell, or nil outside of the canvas.
func (drawn *canvas) at(column, row int) *cell {
	if column < 0 || row < 0 || column >= drawn.width || row >= drawn.height {
		return nil
	}
	return &drawn.cells[row*drawn.width+column]
}

// put writes one character and leaves the paper as it is, except on a block.
// That covers its paper, so it becomes the paper.
func (drawn *canvas) put(column, row int, glyph rune, ink colour) {
	target := drawn.at(column, row)
	if target == nil {
		return
	}
	if target.glyph == fullBlock && glyph != fullBlock {
		target.paper, target.hasPaper = target.ink, true
	}
	target.glyph, target.ink, target.isBold = glyph, ink, true
}

// write writes a text on paper of its own.
func (drawn *canvas) write(column, row int, text string, ink func(index int) colour, paper colour) {
	for index, glyph := range []rune(text) {
		if target := drawn.at(column+index, row); target != nil {
			*target = cell{glyph: glyph, ink: ink(index), paper: paper, hasPaper: true, isBold: true}
		}
	}
}

// The halves of a cell are nearly square, which makes them good pixels.
const (
	upperHalf = '▀'
	lowerHalf = '▄'
	fullBlock = '█'
)

// paint colours half of a cell, so there are twice as many rows of pixels as
// rows of text.
func (drawn *canvas) paint(column, pixelRow int, shade colour) {
	if pixelRow < 0 {
		return
	}
	target := drawn.at(column, pixelRow/2)
	if target == nil {
		return
	}
	if target.glyph == fullBlock {
		target.paper, target.hasPaper = target.ink, true // for the other half
	}
	isUpper := pixelRow%2 == 0
	switch {
	case isUpper && target.glyph == lowerHalf:
		target.glyph, target.paper, target.hasPaper = upperHalf, target.ink, true
		target.ink = shade
	case isUpper:
		target.glyph, target.ink = upperHalf, shade
	case target.glyph == upperHalf:
		target.paper, target.hasPaper = shade, true
	default:
		target.glyph, target.ink = lowerHalf, shade
	}
}

// plain returns the canvas as text for a terminal without colours.
func (drawn *canvas) plain() string {
	var text strings.Builder
	for row := range drawn.height {
		if row > 0 {
			text.WriteByte('\n')
		}
		for column := range drawn.width {
			text.WriteRune(drawn.at(column, row).glyph)
		}
	}
	return text.String()
}

// String returns the canvas as text with escape codes.
func (drawn *canvas) String() string {
	const usualCellBytes = 16
	text := make([]byte, 0, len(drawn.cells)*usualCellBytes)
	for row := range drawn.height {
		if row > 0 {
			text = append(text, '\n')
		}
		// Each row stands on its own, so that Bubble Tea can skip the ones that
		// stay the same.
		var last cell
		for column := range drawn.width {
			current := drawn.at(column, row)
			if column == 0 || !current.looksLike(last) {
				text = current.appendStyle(text)
				last = *current
			}
			text = append(text, string(current.glyph)...)
		}
		text = append(text, "\x1b[m"...)
	}
	return string(text)
}

// looksLike says whether a cell can follow another one without a change of
// style. The ink of a space doesn't matter.
func (current *cell) looksLike(last cell) bool {
	hasSameInk := current.glyph == ' ' || current.ink == last.ink && current.isBold == last.isBold
	return hasSameInk && current.hasPaper == last.hasPaper && current.paper == last.paper
}

func (current *cell) appendStyle(text []byte) []byte {
	text = append(text, "\x1b["...)
	if current.isBold {
		text = append(text, "1;"...)
	} else {
		text = append(text, "0;"...)
	}
	text = appendColour(append(text, "38;2;"...), current.ink)
	if current.hasPaper {
		text = appendColour(append(text, ";48;2;"...), current.paper)
	} else {
		text = append(text, ";49"...)
	}
	return append(text, 'm')
}

func appendColour(text []byte, shade colour) []byte {
	for index, part := range [...]float64{shade.red, shade.green, shade.blue} {
		if index > 0 {
			text = append(text, ';')
		}
		text = strconv.AppendInt(text, int64(part*255+0.5), 10)
	}
	return text
}
