package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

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
	for _, r := range s {
		rw := 1
		if r >= 0x7f || r < 0x20 {
			rw = runewidth.RuneWidth(r)
			if rw == 0 {
				continue
			}
		}
		if off+rw > maxW {
			if maxW >= 1 && off < maxW {
				b.cells[col+maxW-1] = lineCell{str: "…", style: style}
			}
			return
		}
		b.cells[col+off] = lineCell{str: runeToString(r), style: style}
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
		screen.Put(x+i, y, c.str, c.style)
	}
}
