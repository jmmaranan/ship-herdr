package ui

import (
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// isSimpleASCII reports whether s contains only ASCII bytes without '\r'
// (since CRLF is the only multi-byte ASCII grapheme cluster in UAX #29).
func isSimpleASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 || s[i] == '\r' {
			return false
		}
	}
	return true
}

// clusterWidth returns the display cell width of a single pre-segmented grapheme cluster g,
// matching runewidth.StringWidth(g) while avoiding redundant grapheme re-segmentation for
// single-byte ASCII and single-rune clusters.
func clusterWidth(g string) int {
	if len(g) == 1 && g[0] < 0x80 {
		if g[0] >= 0x20 && g[0] != 0x7f {
			return 1
		}
		return 0
	}
	if r, size := utf8.DecodeRuneInString(g); size == len(g) {
		w := runewidth.RuneWidth(r)
		if w < 0 {
			return 0
		}
		return w
	}
	w := runewidth.StringWidth(g)
	if w < 0 {
		return 0
	}
	return w
}

var asciiStrings [128]string

func init() {
	for i := range asciiStrings {
		asciiStrings[i] = string(rune(i))
	}
}

func runeToString(r rune) string {
	if r >= 0 && r < 128 {
		return asciiStrings[r]
	}
	return string(r)
}

type lineCell struct {
	str   string
	style tcell.Style
	skip  bool // continuation cell of a preceding wide glyph
}

// lineBuf stages a single horizontal UI row in memory and flushes every cell once
// to tcell.Screen via Put, preserving tcell's internal cell-diff cache instead of
// invalidating every cell with a preceding fillRect.
type lineBuf struct {
	cells []lineCell
}

func (b *lineBuf) reset(w int, fill string, style tcell.Style) {
	if w <= 0 {
		b.cells = b.cells[:0]
		return
	}
	if cap(b.cells) < w {
		b.cells = make([]lineCell, w)
	} else {
		b.cells = b.cells[:w]
	}
	if fill == "" {
		fill = " "
	}
	for i := 0; i < w; i++ {
		b.cells[i] = lineCell{str: fill, style: style}
	}
}

func (b *lineBuf) fillRange(col, count int, ch string, style tcell.Style) {
	if count <= 0 || col >= len(b.cells) {
		return
	}
	if col < 0 {
		count += col
		col = 0
	}
	end := col + count
	if end > len(b.cells) {
		end = len(b.cells)
	}
	if ch == "" {
		ch = " "
	}
	for i := col; i < end; i++ {
		b.cells[i] = lineCell{str: ch, style: style}
	}
}

func (b *lineBuf) setRune(col int, r rune, style tcell.Style) {
	if col < 0 || col >= len(b.cells) {
		return
	}
	rw := runewidth.RuneWidth(r)
	if rw <= 0 {
		return
	}
	if col+rw > len(b.cells) {
		return
	}
	b.cells[col] = lineCell{str: runeToString(r), style: style}
	for k := 1; k < rw; k++ {
		b.cells[col+k] = lineCell{skip: true}
	}
}

func (b *lineBuf) setCluster(col int, g string, w int, style tcell.Style) {
	if col < 0 || col >= len(b.cells) || w <= 0 || g == "" {
		return
	}
	if col+w > len(b.cells) {
		return
	}
	b.cells[col] = lineCell{str: g, style: style}
	for k := 1; k < w; k++ {
		b.cells[col+k] = lineCell{skip: true}
	}
}

// putCluster writes one grapheme cluster directly to screen and clears any trailing cells
// when tcell's internal width disagrees with go-runewidth (e.g. keycap sequences).
func putCluster(screen tcell.Screen, x, y int, g string, rw int, style tcell.Style) {
	_, putW := screen.Put(x, y, g, style)
	if putW < 1 {
		putW = 1
	}
	for k := putW; k < rw; k++ {
		screen.Put(x+k, y, " ", style)
	}
}

func (b *lineBuf) drawText(col, maxW int, s string, style tcell.Style) {
	if maxW <= 0 || col >= len(b.cells) {
		return
	}
	if col < 0 {
		maxW += col
		col = 0
	}
	if col+maxW > len(b.cells) {
		maxW = len(b.cells) - col
	}
	if maxW <= 0 {
		return
	}
	off := 0
	if isASCII(s) {
		for i := 0; i < len(s); i++ {
			b0 := s[i]
			if b0 < 0x20 || b0 == 0x7f {
				continue
			}
			if off+1 > maxW {
				return
			}
			b.cells[col+off] = lineCell{str: asciiStrings[b0], style: style}
			off++
		}
		return
	}
	rest := s
	state := -1
	for len(rest) > 0 {
		var g string
		g, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		rw := runewidth.StringWidth(g)
		if rw <= 0 {
			continue
		}
		if off+rw > maxW {
			if maxW >= 1 && off < maxW {
				b.cells[col+maxW-1] = lineCell{str: "…", style: style}
			}
			return
		}
		b.cells[col+off] = lineCell{str: g, style: style}
		for k := 1; k < rw; k++ {
			b.cells[col+off+k] = lineCell{skip: true}
		}
		off += rw
	}
}

func (b *lineBuf) flush(screen tcell.Screen, x, y int) {
	for i := range b.cells {
		c := b.cells[i]
		if c.skip {
			continue
		}
		_, putW := screen.Put(x+i, y, c.str, c.style)
		if putW < 1 {
			putW = 1
		}
		for k := putW; i+k < len(b.cells) && b.cells[i+k].skip; k++ {
			screen.Put(x+i+k, y, " ", c.style)
		}
	}
}
