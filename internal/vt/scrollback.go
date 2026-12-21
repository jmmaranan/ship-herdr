package vt

import (
	"image/color"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	ccWidthMask uint16 = 0x0003 // bits 0..1: cell width (0, 1, or 2)
	ccFlagExtra uint16 = 0x0004 // cell has sparse entry in compactLine.extras
	ccFlagBlank uint16 = 0x0008 // cell Content is "" (empty/continuation) rather than space/rune

	colorTagMask    uint32 = 0xFF000000
	colorTagNone    uint32 = 0x00000000
	colorTagBasic   uint32 = 0x01000000
	colorTagIndexed uint32 = 0x02000000
	colorTagRGB     uint32 = 0x03000000
)

var (
	asciiStrings      [128]string
	basicColorTable   [256]color.Color
	indexedColorTable [256]color.Color
)

func init() {
	for i := 0; i < 128; i++ {
		asciiStrings[i] = string(rune(i))
	}
	for i := 0; i < 256; i++ {
		basicColorTable[i] = ansi.BasicColor(i)
		indexedColorTable[i] = ansi.IndexedColor(i)
	}
}

// compactCell is a 16-byte pointer-free cell representation for scrollback storage.
// Compared to ultraviolet.Cell (112 bytes + heap color/string pointers), this cuts
// per-cell memory by ~7x and marks cell slices as noscan for the Go GC.
type compactCell struct {
	r     rune   // 4 bytes: single Unicode rune (0 if blank or multi-rune grapheme in extras)
	fg    uint32 // 4 bytes: packed fg color
	bg    uint32 // 4 bytes: packed bg color
	attrs uint8  // 1 byte:  uv.Style.Attrs
	ul    uint8  // 1 byte:  uint8(uv.Style.Underline)
	flags uint16 // 2 bytes: width + flags
}

func (c compactCell) width() int {
	return int(c.flags & ccWidthMask)
}

type cellExtra struct {
	grapheme       string
	link           uv.Link
	underlineColor uint32
}

type compactLine struct {
	cells  []compactCell
	extras map[int]cellExtra // nil for ~99.9% of lines
}

func (cl compactLine) visualWidth() int {
	n := len(cl.cells)
	if n == 0 {
		return 0
	}
	lastW := cl.cells[n-1].width()
	if lastW < 1 {
		lastW = 1
	}
	return n - 1 + lastW
}

func (cl compactLine) startsWide() bool {
	return len(cl.cells) > 0 && cl.cells[0].width() > 1
}

func packColor(c color.Color) uint32 {
	if c == nil {
		return colorTagNone
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return colorTagBasic | uint32(v)
	case ansi.IndexedColor:
		return colorTagIndexed | uint32(v)
	case ansi.RGBColor:
		return colorTagRGB | uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B)
	case color.RGBA:
		if v.A == 0 {
			return colorTagNone
		}
		return colorTagRGB | uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B)
	case color.NRGBA:
		if v.A == 0 {
			return colorTagNone
		}
		return colorTagRGB | uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B)
	default:
		r, g, b, a := c.RGBA()
		if a == 0 {
			return colorTagNone
		}
		return colorTagRGB | ((r >> 8) << 16) | ((g >> 8) << 8) | (b >> 8)
	}
}

func unpackColor(packed uint32) color.Color {
	switch packed & colorTagMask {
	case colorTagNone:
		return nil
	case colorTagBasic:
		return basicColorTable[packed&0xFF]
	case colorTagIndexed:
		return indexedColorTable[packed&0xFF]
	case colorTagRGB:
		return ansi.RGBColor{
			R: uint8((packed >> 16) & 0xFF),
			G: uint8((packed >> 8) & 0xFF),
			B: uint8(packed & 0xFF),
		}
	default:
		return nil
	}
}

func isDefaultEmptyUVCell(c *uv.Cell) bool {
	if c == nil {
		return true
	}
	return (c.Content == "" || c.Content == " ") &&
		c.Style.Fg == nil &&
		c.Style.Bg == nil &&
		c.Style.UnderlineColor == nil &&
		c.Style.Attrs == 0 &&
		c.Style.Underline == 0 &&
		c.Link.URL == "" &&
		c.Link.Params == ""
}

func packUVLine(line uv.Line) compactLine {
	end := len(line)
	for end > 0 && isDefaultEmptyUVCell(&line[end-1]) {
		end--
	}
	if end == 0 {
		return compactLine{}
	}
	cells := make([]compactCell, end)
	var extras map[int]cellExtra
	for i := 0; i < end; i++ {
		c := &line[i]
		w := c.Width
		if w < 0 {
			w = 0
		} else if w > 2 {
			w = 2
		}
		cc := compactCell{
			fg:    packColor(c.Style.Fg),
			bg:    packColor(c.Style.Bg),
			attrs: c.Style.Attrs,
			ul:    uint8(c.Style.Underline),
			flags: uint16(w),
		}
		var ex cellExtra
		hasExtra := false
		if c.Content == "" {
			cc.flags |= ccFlagBlank
		} else if len(c.Content) == 1 && c.Content[0] < utf8.RuneSelf {
			cc.r = rune(c.Content[0])
		} else {
			r, sz := utf8.DecodeRuneInString(c.Content)
			if sz == len(c.Content) {
				cc.r = r
			} else {
				ex.grapheme = c.Content
				hasExtra = true
			}
		}
		if c.Link.URL != "" || c.Link.Params != "" {
			ex.link = c.Link
			hasExtra = true
		}
		if c.Style.UnderlineColor != nil {
			if packed := packColor(c.Style.UnderlineColor); packed != colorTagNone {
				ex.underlineColor = packed
				hasExtra = true
			}
		}
		if hasExtra {
			cc.flags |= ccFlagExtra
			if extras == nil {
				extras = make(map[int]cellExtra, 2)
			}
			extras[i] = ex
		}
		cells[i] = cc
	}
	return compactLine{cells: cells, extras: extras}
}

func unpackCellInto(cl compactLine, col int, dst *uv.Cell) {
	cc := cl.cells[col]
	content := ""
	var link uv.Link
	var ulColor color.Color
	if cc.flags&ccFlagExtra != 0 && cl.extras != nil {
		ex := cl.extras[col]
		if ex.grapheme != "" {
			content = ex.grapheme
		}
		link = ex.link
		if ex.underlineColor != colorTagNone {
			ulColor = unpackColor(ex.underlineColor)
		}
	}
	if content == "" && cc.flags&ccFlagBlank == 0 {
		if cc.r >= 0 && cc.r < 128 {
			content = asciiStrings[cc.r]
		} else {
			content = string(cc.r)
		}
	}
	*dst = uv.Cell{
		Content: content,
		Width:   cc.width(),
		Style: uv.Style{
			Fg:             unpackColor(cc.fg),
			Bg:             unpackColor(cc.bg),
			UnderlineColor: ulColor,
			Underline:      uv.Underline(cc.ul),
			Attrs:          cc.attrs,
		},
		Link: link,
	}
}

// compactScrollback is a bounded circular ring buffer of trimmed, pointer-free compactLines.
type compactScrollback struct {
	lines    []compactLine
	head     int
	count    int
	maxLines int
}

func newCompactScrollback(maxLines int) *compactScrollback {
	if maxLines < 0 {
		maxLines = 0
	}
	return &compactScrollback{maxLines: maxLines}
}

func (sb *compactScrollback) Len() int {
	if sb == nil {
		return 0
	}
	return sb.count
}

func (sb *compactScrollback) Clear() {
	if sb == nil {
		return
	}
	sb.lines = nil
	sb.head = 0
	sb.count = 0
}

func (sb *compactScrollback) swap(other *compactScrollback) {
	if sb == nil || other == nil {
		return
	}
	sb.lines = other.lines
	sb.head = other.head
	sb.count = other.count
	sb.maxLines = other.maxLines
}

func (sb *compactScrollback) PushCompact(cl compactLine) {
	if sb == nil || sb.maxLines <= 0 {
		return
	}
	if sb.count < sb.maxLines {
		if sb.count == len(sb.lines) {
			if sb.head == 0 {
				sb.lines = append(sb.lines, cl)
			} else {
				// Ring is full at its current slice length (< maxLines) after a DropFront;
				// linearize into a larger backing slice before appending.
				newCap := min(sb.maxLines, max(sb.count*2, sb.count+1))
				next := make([]compactLine, sb.count+1, newCap)
				tail := len(sb.lines) - sb.head
				copy(next, sb.lines[sb.head:])
				copy(next[tail:], sb.lines[:sb.head])
				next[sb.count] = cl
				sb.lines = next
				sb.head = 0
			}
		} else {
			idx := sb.head + sb.count
			if idx >= len(sb.lines) {
				idx -= len(sb.lines)
			}
			sb.lines[idx] = cl
		}
		sb.count++
		return
	}
	// Ring is full (len(sb.lines) == sb.maxLines): overwrite oldest entry in O(1).
	sb.lines[sb.head] = cl
	sb.head++
	if sb.head >= len(sb.lines) {
		sb.head = 0
	}
}

// DropFront removes up to n oldest lines from the front of the scrollback ring,
// zeroing dropped entries so their cell slices can be reclaimed immediately.
func (sb *compactScrollback) DropFront(n int) int {
	if sb == nil || n <= 0 || sb.count == 0 {
		return 0
	}
	if n >= sb.count {
		dropped := sb.count
		sb.Clear()
		return dropped
	}
	for i := 0; i < n; i++ {
		sb.lines[sb.head] = compactLine{}
		sb.head++
		if sb.head >= len(sb.lines) {
			sb.head = 0
		}
	}
	sb.count -= n
	return n
}

// TruncateTail keeps the oldest keep lines and drops any newer trailing lines.
func (sb *compactScrollback) TruncateTail(keep int) int {
	if sb == nil || keep >= sb.count {
		return 0
	}
	if keep <= 0 {
		dropped := sb.count
		sb.Clear()
		return dropped
	}
	dropped := sb.count - keep
	for i := keep; i < sb.count; i++ {
		idx := sb.head + i
		if idx >= len(sb.lines) {
			idx -= len(sb.lines)
		}
		sb.lines[idx] = compactLine{}
	}
	sb.count = keep
	return dropped
}

// DeleteRange deletes n logical lines starting at index start, shifting newer lines left.
func (sb *compactScrollback) DeleteRange(start, n int) int {
	if sb == nil || n <= 0 || start < 0 || start >= sb.count {
		return 0
	}
	if start+n > sb.count {
		n = sb.count - start
	}
	if start == 0 {
		return sb.DropFront(n)
	}
	if start+n == sb.count {
		return sb.TruncateTail(start)
	}
	total := sb.count
	for i := start; i < total-n; i++ {
		dst := sb.head + i
		if dst >= len(sb.lines) {
			dst -= len(sb.lines)
		}
		src := sb.head + i + n
		if src >= len(sb.lines) {
			src -= len(sb.lines)
		}
		sb.lines[dst] = sb.lines[src]
	}
	for i := total - n; i < total; i++ {
		idx := sb.head + i
		if idx >= len(sb.lines) {
			idx -= len(sb.lines)
		}
		sb.lines[idx] = compactLine{}
	}
	sb.count -= n
	return n
}

func (sb *compactScrollback) PushUVLine(line uv.Line) {
	sb.PushCompact(packUVLine(line))
}

func (sb *compactScrollback) PushUVLines(lines []uv.Line) {
	if sb == nil || sb.maxLines <= 0 || len(lines) == 0 {
		return
	}
	// If a single write pushed more lines than maxLines, only pack the newest maxLines.
	start := 0
	if len(lines) > sb.maxLines {
		start = len(lines) - sb.maxLines
	}
	for i := start; i < len(lines); i++ {
		sb.PushCompact(packUVLine(lines[i]))
	}
}

func (sb *compactScrollback) Line(row int) compactLine {
	if sb == nil || row < 0 || row >= sb.count {
		return compactLine{}
	}
	idx := sb.head + row
	if idx >= len(sb.lines) {
		idx -= len(sb.lines)
	}
	return sb.lines[idx]
}

func (sb *compactScrollback) CellAtInto(col, row int, dst *uv.Cell) *uv.Cell {
	if sb == nil || col < 0 || row < 0 || row >= sb.count {
		return nil
	}
	cl := sb.Line(row)
	if col >= len(cl.cells) {
		return nil
	}
	unpackCellInto(cl, col, dst)
	return dst
}

func (sb *compactScrollback) CellAt(col, row int) *uv.Cell {
	if sb == nil || col < 0 || row < 0 || row >= sb.count {
		return nil
	}
	cl := sb.Line(row)
	if col >= len(cl.cells) {
		return nil
	}
	var c uv.Cell
	unpackCellInto(cl, col, &c)
	return &c
}

func unpackCompactLineInto(cl compactLine, dst uv.Line) uv.Line {
	dst = dst[:0]
	n := len(cl.cells)
	if n == 0 {
		return dst
	}
	if cap(dst) < n {
		dst = make(uv.Line, n)
	} else {
		dst = dst[:n]
	}
	for i := 0; i < n; i++ {
		unpackCellInto(cl, i, &dst[i])
	}
	return dst
}

func (sb *compactScrollback) UnpackLineInto(row int, dst uv.Line) uv.Line {
	if sb == nil || row < 0 || row >= sb.count {
		return dst[:0]
	}
	return unpackCompactLineInto(sb.Line(row), dst)
}
