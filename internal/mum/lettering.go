package mum

import (
	"embed"
	"strings"
	"sync"
)

// Each file is what FIGlet makes of "no u" in one of its fonts.
//
//go:embed lettering/*.txt
var letteringFiles embed.FS

// lettering is "no u" in one of FIGlet's fonts.
type lettering struct {
	name          string
	lines         [][]rune
	width, height int
	// starts are the columns where each letter begins. Some fonts have none,
	// because their letters overlap, so they can't jump on their own.
	starts []int
	// isScalable says that the letters are solid, so that they still look good
	// when every character is repeated. The others are drawn with lines.
	isScalable bool
	// isFilled says that the letters look better on paper of their colour.
	isFilled bool
}

// letterings returns the fonts in the order in which they appear. The last one
// is the smallest.
var letterings = sync.OnceValue(func() []*lettering {
	fonts := []*lettering{
		{name: "dos-rebel", starts: []int{0, 11, 23}, isScalable: true},
		{name: "doh", starts: []int{0, 18, 40}, isScalable: true, isFilled: true},
		{name: "isometric", starts: []int{0, 14, 37}},
		{name: "poison", starts: []int{0, 10, 23}, isScalable: true, isFilled: true},
		{name: "mono", starts: []int{0, 10, 30}, isScalable: true},
		{name: "swamp-land"},
		{name: "bloody", starts: []int{0, 11, 23}},
		{name: "alligator", isScalable: true, isFilled: true},
		{name: "larry-3d"},
		{name: "ansi-shadow", starts: []int{0, 10, 23}},
		{name: "colossal", starts: []int{0, 9, 23}, isScalable: true, isFilled: true},
		{name: "terrace", starts: []int{0, 11, 25}, isScalable: true},
		{name: "standard", starts: []int{0, 7, 14}},
	}
	for _, font := range fonts {
		contents, err := letteringFiles.ReadFile("lettering/" + font.name + ".txt")
		if err != nil {
			panic(err) // it is part of the program
		}
		for line := range strings.Lines(string(contents)) {
			glyphs := []rune(strings.TrimRight(line, "\n"))
			font.lines = append(font.lines, glyphs)
			font.width = max(font.width, len(glyphs))
		}
		font.height = len(font.lines)
	}
	return fonts
})

// smallest is the font for a place that can't show an animation.
func smallest() *lettering { return letterings()[len(letterings())-1] }

// Plain returns the answer for a place that can't show an animation.
func Plain() string {
	var text strings.Builder
	for _, line := range smallest().lines {
		text.WriteString(string(line))
		text.WriteByte('\n')
	}
	return text.String()
}

const (
	// The letters leave this many columns free, and this many rows for the
	// ribbons, the status and jumping.
	freeColumns = 2
	freeRows    = 6
	// A scaled font leaves more, because the rest of the nonsense needs room.
	widestShare  = 0.9
	tallestShare = 0.6
	// Fonts that look small next to the largest one are left out if there are
	// enough others.
	smallShare   = 0.62
	enoughOthers = 5
)

// scaleFor returns how often to repeat every character in a terminal, and 0 for
// a font that doesn't fit.
func (font *lettering) scaleFor(width, height int) int {
	if font.width+freeColumns > width || font.height+freeRows > height {
		return 0
	}
	if !font.isScalable {
		return 1
	}
	widest := int(widestShare * float64(width) / float64(font.width))
	tallest := int(tallestShare * float64(height) / float64(font.height))
	return max(min(widest, tallest), 1)
}

// fitting returns the fonts for a terminal, which can be none.
func fitting(width, height int) []*lettering {
	widest := 0
	for _, font := range letterings() {
		widest = max(widest, font.width*font.scaleFor(width, height))
	}
	var large, all []*lettering
	for _, font := range letterings() {
		scaled := font.width * font.scaleFor(width, height)
		if scaled == 0 {
			continue
		}
		all = append(all, font)
		if float64(scaled) >= smallShare*float64(widest) {
			large = append(large, font)
		}
	}
	if len(large) >= enoughOthers {
		return large
	}
	return all
}

// letterCell is one character of the large letters.
type letterCell struct {
	column, row int
	glyph       rune
	// letter says which of the letters it belongs to.
	letter int
}

// pose is a font in the size and direction in which it is shown.
type pose struct {
	font          *lettering
	cells         []letterCell
	width, height int
}

func (font *lettering) pose(scale int, isMirrored bool) *pose {
	made := &pose{font: font, width: font.width * scale, height: font.height * scale}
	for row := range made.height {
		line := font.lines[row/scale]
		for column := range len(line) * scale {
			glyph := line[column/scale]
			if glyph == ' ' {
				continue
			}
			placed := letterCell{column: column, row: row, glyph: glyph}
			for letter, start := range font.starts {
				if column/scale >= start {
					placed.letter = letter
				}
			}
			if isMirrored {
				placed.column = made.width - 1 - column
				placed.glyph = mirrored(glyph)
			}
			made.cells = append(made.cells, placed)
		}
	}
	return made
}

// mirrorPairs are characters that look like each other in a mirror.
const mirrorPairs = "/\\()[]{}<>bdqp`'▐▌╔╗╚╝"

func mirrored(glyph rune) rune {
	pairs := []rune(mirrorPairs)
	for index, candidate := range pairs {
		if candidate == glyph {
			return pairs[index^1]
		}
	}
	return glyph
}
