package vt

import (
	"fmt"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	xvt "github.com/charmbracelet/x/vt"
)

// wrapTracker maintains per-row soft-wrap flags in lockstep with charmbracelet/x/vt's
// primary screen and scrollback buffer so PaneVT.Resize can reflow wrapped lines and
// pull/push scrollback lines just like libghostty-vt — in pure Go with zero CGO.
type wrapTracker struct {
	emu        *xvt.Emulator
	maxSB      int
	inAlt      bool
	reflowing  bool
	scrWrapped []bool // len == emu.Height(); scrWrapped[y] == true iff row y soft-wrapped onto y+1
	sbWrapped  []bool // parallel to emu.Scrollback().Lines()

	// Small state machine driven by Callbacks.CursorPosition to detect handleGrapheme soft-wraps
	// and ScrollUp(1) shifts with 100% fidelity against charmbracelet/x/vt's cursor transitions.
	scrollUpArmed bool
	scrollUpX     int
	wrapPending   bool
	wrapPendingY  int

	// Reusable scratch slab for reflowResize to avoid large per-resize allocations during drags.
	scratchCells []uv.Cell
}

func newWrapTracker(emu *xvt.Emulator, height, maxSB int) *wrapTracker {
	if height < 1 {
		height = 1
	}
	if maxSB <= 0 {
		maxSB = DefaultScrollbackLines
	}
	wt := &wrapTracker{
		emu:        emu,
		maxSB:      maxSB,
		scrWrapped: make([]bool, height),
	}
	wt.installHooks()
	return wt
}

func (wt *wrapTracker) installHooks() {
	emu := wt.emu

	emu.SetCallbacks(xvt.Callbacks{
		AltScreen: func(on bool) {
			wt.inAlt = on
			wt.scrollUpArmed = false
			wt.wrapPending = false
		},
		CursorPosition: func(oldPos, newPos uv.Position) {
			if wt.reflowing || wt.inAlt {
				return
			}
			wt.onCursorMove(oldPos, newPos)
		},
	})

	// Override ED 3 (`CSI 3 J`) to clear scrollback only (matching xterm/Ghostty/Kitty/Alacritty;
	// charmbracelet/x/vt v0.1.0 erroneously wipes the visible screen on ED 3) and keep wrap flags
	// in sync across ED 0/1/2/3.
	emu.RegisterCsiHandler('J', func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		if wt.inAlt {
			if n == 3 {
				emu.ClearScrollback()
				wt.sbWrapped = wt.sbWrapped[:0]
				return true
			}
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		h := emu.Height()
		wt.ensureScrLen(h)
		cy := emu.CursorPosition().Y
		switch n {
		case 0: // erase below
			for y := max(0, cy); y < h; y++ {
				wt.scrWrapped[y] = false
			}
			return false
		case 1: // erase above
			for y := 0; y <= min(cy, h-1); y++ {
				wt.scrWrapped[y] = false
			}
			return false
		case 2: // ClearWithScrollback saves non-empty rows to scrollback then clears screen
			w := emu.Width()
			for y := 0; y < h; y++ {
				if !isEmuRowEmpty(emu, w, y) {
					wt.pushSBWrap(wt.scrWrapped[y])
				}
				wt.scrWrapped[y] = false
			}
			return false
		case 3: // clear scrollback only (do NOT wipe visible screen)
			emu.ClearScrollback()
			wt.sbWrapped = wt.sbWrapped[:0]
			return true
		default:
			return false
		}
	})

	// EL (CSI K): erasing to EOL or the whole line breaks any soft-wrap on the current row.
	emu.RegisterCsiHandler('K', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 0)
		if n == 0 || n == 2 {
			cy := emu.CursorPosition().Y
			wt.ensureScrLen(emu.Height())
			if cy >= 0 && cy < len(wt.scrWrapped) {
				wt.scrWrapped[cy] = false
			}
		}
		return false
	})

	// IL (CSI L): insert n blank lines at cursor row.
	emu.RegisterCsiHandler('L', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		h := emu.Height()
		wt.ensureScrLen(h)
		cy := emu.CursorPosition().Y
		if cy >= 0 && cy < h {
			if n >= h-cy {
				for y := cy; y < h; y++ {
					wt.scrWrapped[y] = false
				}
			} else {
				copy(wt.scrWrapped[cy+n:], wt.scrWrapped[cy:h-n])
				for y := cy; y < cy+n; y++ {
					wt.scrWrapped[y] = false
				}
			}
		}
		return false
	})

	// DL (CSI M): delete n lines at cursor row (saves to scrollback if at row 0).
	emu.RegisterCsiHandler('M', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		h := emu.Height()
		wt.ensureScrLen(h)
		cy := emu.CursorPosition().Y
		if cy >= 0 && cy < h {
			lines := min(n, h-cy)
			if cy == 0 {
				for i := 0; i < lines; i++ {
					wt.pushSBWrap(wt.scrWrapped[i])
				}
			}
			copy(wt.scrWrapped[cy:], wt.scrWrapped[cy+lines:])
			for y := h - lines; y < h; y++ {
				wt.scrWrapped[y] = false
			}
		}
		return false
	})

	// SU (CSI S): scroll up n lines (pushes top n lines to scrollback).
	emu.RegisterCsiHandler('S', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		h := emu.Height()
		wt.ensureScrLen(h)
		lines := min(n, h)
		for i := 0; i < lines; i++ {
			wt.pushSBWrap(wt.scrWrapped[i])
		}
		copy(wt.scrWrapped, wt.scrWrapped[lines:])
		for y := h - lines; y < h; y++ {
			wt.scrWrapped[y] = false
		}
		return false
	})

	// SD (CSI T): scroll down n lines.
	emu.RegisterCsiHandler('T', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		h := emu.Height()
		wt.ensureScrLen(h)
		lines := min(n, h)
		copy(wt.scrWrapped[lines:], wt.scrWrapped[:h-lines])
		for y := 0; y < lines; y++ {
			wt.scrWrapped[y] = false
		}
		return false
	})
}

func (wt *wrapTracker) ensureScrLen(h int) {
	if h < 1 {
		h = 1
	}
	if len(wt.scrWrapped) == h {
		return
	}
	next := make([]bool, h)
	copy(next, wt.scrWrapped)
	wt.scrWrapped = next
}

func (wt *wrapTracker) pushSBWrap(wrapped bool) {
	if wt.maxSB <= 0 {
		return
	}
	if len(wt.sbWrapped) >= wt.maxSB {
		copy(wt.sbWrapped, wt.sbWrapped[1:])
		wt.sbWrapped[len(wt.sbWrapped)-1] = wrapped
		return
	}
	wt.sbWrapped = append(wt.sbWrapped, wrapped)
}

func (wt *wrapTracker) clearAll() {
	wt.sbWrapped = wt.sbWrapped[:0]
	for i := range wt.scrWrapped {
		wt.scrWrapped[i] = false
	}
	wt.scratchCells = nil
	wt.scrollUpArmed = false
	wt.wrapPending = false
}

// onCursorMove observes charmbracelet/x/vt's CursorPosition callback to detect:
//  1. ScrollUp(1): (x, H-1) -> (x, 0) -> (x, H-1) — shifts scrWrapped[0] into sbWrapped.
//  2. Soft-wrap in middle: (W-1, y) -> (W-1, y+1) -> (1|2, y+1) — sets scrWrapped[y] = true.
//  3. Soft-wrap at bottom: ScrollUp(1) at x=W-1 followed by (W-1, H-1) -> (1|2, H-1) — sets scrWrapped[H-2] = true.
func (wt *wrapTracker) onCursorMove(oldPos, newPos uv.Position) {
	w, h := wt.emu.Width(), wt.emu.Height()
	if w < 3 || h < 1 {
		wt.scrollUpArmed = false
		wt.wrapPending = false
		return
	}
	wt.ensureScrLen(h)

	// Phase 2 of ScrollUp(1): restore cursor (x, 0) -> (x, H-1) right after DeleteLine(1).
	if wt.scrollUpArmed {
		wt.scrollUpArmed = false
		if oldPos.X == wt.scrollUpX && oldPos.Y == 0 && newPos.X == wt.scrollUpX && newPos.Y == h-1 {
			wt.pushSBWrap(wt.scrWrapped[0])
			copy(wt.scrWrapped, wt.scrWrapped[1:])
			wt.scrWrapped[h-1] = false
			if wt.scrollUpX == w-1 && h >= 2 {
				wt.wrapPending = true
				wt.wrapPendingY = h - 2
			} else {
				wt.wrapPending = false
			}
			return
		}
	}

	// Phase 2 of handleGrapheme soft-wrap: after index(), glyph writes at col 0 and advances cursor to 1 or 2.
	if wt.wrapPending {
		py := wt.wrapPendingY
		wt.wrapPending = false
		if oldPos.X == w-1 && newPos.Y == oldPos.Y && (newPos.X == 1 || newPos.X == 2) {
			if py >= 0 && py < h {
				wt.scrWrapped[py] = true
			}
			return
		}
	}

	// Phase 1 of ScrollUp(1): s.setCursor(x, 0, true) from bottom row (x, H-1).
	if h >= 2 && oldPos.Y == h-1 && newPos.Y == 0 && oldPos.X == newPos.X {
		wt.scrollUpArmed = true
		wt.scrollUpX = oldPos.X
		return
	}

	// Phase 1 of mid-screen soft-wrap: index() moves (W-1, y) -> (W-1, y+1).
	if oldPos.X == w-1 && newPos.X == w-1 && newPos.Y == oldPos.Y+1 && oldPos.Y >= 0 && oldPos.Y < h-1 {
		wt.wrapPending = true
		wt.wrapPendingY = oldPos.Y
		return
	}
}

func isEmuRowEmpty(emu *xvt.Emulator, w, y int) bool {
	for x := 0; x < w; x++ {
		if c := emu.CellAt(x, y); c != nil && !c.IsZero() && c.Content != "" && c.Content != " " {
			return false
		}
	}
	return true
}

func isCellVisuallyEmpty(c *uv.Cell) bool {
	if c == nil || c.IsZero() {
		return true
	}
	return (c.Content == "" || c.Content == " ") && c.Style.Bg == nil && c.Style.Attrs == 0 && c.Style.Underline == 0 && c.Link.URL == ""
}

// reflowResize resizes emu to (newW, newH) while reflowing soft-wrapped primary-screen and
// scrollback lines, keeping cursor and viewport anchored like libghostty-vt.
// Alt-screen sessions bypass reflow and delegate directly to emu.Resize.
func (wt *wrapTracker) reflowResize(newW, newH int, scrollOffset int) (newScrollOffset int) {
	emu := wt.emu
	oldW, oldH := emu.Width(), emu.Height()
	if oldW == newW && oldH == newH {
		return scrollOffset
	}
	if wt.inAlt || emu.IsAltScreen() || oldW <= 0 || oldH <= 0 || newW <= 0 || newH <= 0 {
		emu.Resize(newW, newH)
		wt.ensureScrLen(newH)
		wt.scrollUpArmed = false
		wt.wrapPending = false
		if maxOff := emu.ScrollbackLen(); scrollOffset > maxOff {
			return maxOff
		}
		return scrollOffset
	}

	wt.ensureScrLen(oldH)
	wt.scrollUpArmed = false
	wt.wrapPending = false

	sb := emu.Scrollback()
	sbLen := emu.ScrollbackLen()

	// Reconcile sbWrapped length with actual scrollback length defensively.
	if len(wt.sbWrapped) > sbLen {
		wt.sbWrapped = wt.sbWrapped[len(wt.sbWrapped)-sbLen:]
	} else if len(wt.sbWrapped) < sbLen {
		pad := make([]bool, sbLen-len(wt.sbWrapped))
		wt.sbWrapped = append(pad, wt.sbWrapped...)
	}

	curPos := emu.CursorPosition()
	curX, curY := curPos.X, curPos.Y
	if curY < 0 {
		curY = 0
	}
	if curY >= oldH {
		curY = oldH - 1
	}

	// Find the bottommost active primary-screen row so trailing blank lines don't inflate history.
	lastNonEmpty := -1
	for y := oldH - 1; y >= 0; y-- {
		for x := 0; x < oldW; x++ {
			if !isCellVisuallyEmpty(emu.CellAt(x, y)) {
				lastNonEmpty = y
				break
			}
		}
		if lastNonEmpty >= 0 {
			break
		}
	}
	if sbLen == 0 && lastNonEmpty < 0 {
		// Completely empty terminal: simple resize.
		emu.Resize(newW, newH)
		wt.scrWrapped = make([]bool, newH)
		return 0
	}
	screenCleared := lastNonEmpty < 0 && curX == 0 && curY == 0
	activeScrRows := max(curY+1, lastNonEmpty+1)
	if screenCleared {
		activeScrRows = 0
	}
	if activeScrRows > oldH {
		activeScrRows = oldH
	}

	totalOld := sbLen + activeScrRows
	oldCurAbsRow := sbLen + curY
	oldTopAbsRow := sbLen - scrollOffset
	if oldTopAbsRow < 0 {
		oldTopAbsRow = 0
	}

	// Extract logical lines into one flat cell slab (eliminating tens of thousands of per-line
	// slice allocations). Unwrapped scrollback lines that already fit within newW take a
	// zero-copy fast path via raw uv.Line.
	type logicalLine struct {
		start int
		end   int
		raw   uv.Line // non-nil iff fast-path unwrapped scrollback line (already fits in newW)
	}
	lines := make([]logicalLine, 0, totalOld)
	allCells := wt.scratchCells[:0]
	defer func() {
		// Release scratch slab after an unusually huge reflow (>256k cells) to keep idle RSS low.
		const maxScratchCells = 256 * 1024
		if cap(allCells) > maxScratchCells {
			wt.scratchCells = nil
		} else {
			clear(allCells)
			wt.scratchCells = allCells[:0]
		}
	}()
	lineStart := 0
	lineCols := 0
	inLine := false
	curLineIdx := -1
	curCellCol := 0 // visual column offset within logical line
	topLineIdx := -1
	topCellCol := 0

	appendRowCells := func(getCell func(int) *uv.Cell, maxCols int, wrapped bool, isScrollback, nextStartsWide, isCurRow, isTopRow bool) {
		if !inLine {
			lineStart = len(allCells)
			lineCols = 0
			inLine = true
		}
		// Determine row end column: wrapped rows keep up to oldW (restoring trailing spaces
		// that Scrollback.Push trimmed on wrap boundaries, unless a 2-col rune wrapped early),
		// while hard-terminated rows trim trailing visually empty cells.
		rowEnd := maxCols
		if !wrapped {
			rowEnd = 0
			for x := maxCols - 1; x >= 0; x-- {
				if !isCellVisuallyEmpty(getCell(x)) {
					rowEnd = x + 1
					break
				}
			}
		} else if isScrollback {
			targetEnd := oldW
			if nextStartsWide && maxCols <= oldW && isCellVisuallyEmpty(getCell(oldW-1)) {
				targetEnd = oldW - 1
			}
			if targetEnd > rowEnd {
				rowEnd = targetEnd
			}
			if nextStartsWide && rowEnd == oldW && isCellVisuallyEmpty(getCell(oldW-1)) {
				rowEnd = oldW - 1
			}
		} else {
			if nextStartsWide && rowEnd == oldW && isCellVisuallyEmpty(getCell(oldW-1)) {
				rowEnd = oldW - 1
			} else if rowEnd < oldW {
				rowEnd = oldW
			}
		}

		// Record logical offsets for cursor and scrolled-up viewport top.
		if isCurRow {
			curLineIdx = len(lines)
			curCellCol = lineCols + max(0, curX)
		}
		if isTopRow {
			topLineIdx = len(lines)
			topCellCol = lineCols
		}

		for x := 0; x < rowEnd; {
			c := getCell(x)
			if c == nil || c.IsZero() {
				allCells = append(allCells, uv.Cell{Content: " ", Width: 1})
				lineCols++
				x++
				continue
			}
			cw := c.Width
			if cw < 1 {
				cw = 1
			}
			cc := *c
			cc.Width = cw
			if cc.Content == "" {
				cc.Content = " "
			}
			allCells = append(allCells, cc)
			lineCols += cw
			x += cw
		}

		if !wrapped {
			lines = append(lines, logicalLine{start: lineStart, end: len(allCells)})
			inLine = false
		}
	}

	rowStartsWide := func(r int) bool {
		if r < 0 || r >= totalOld {
			return false
		}
		var c *uv.Cell
		if r < sbLen {
			if l := sb.Line(r); len(l) > 0 {
				c = &l[0]
			}
		} else {
			c = emu.CellAt(0, r-sbLen)
		}
		return c != nil && c.Width > 1
	}

	for r := 0; r < totalOld; r++ {
		isCur := r == oldCurAbsRow
		isTop := scrollOffset > 0 && r == oldTopAbsRow
		if r < sbLen {
			sbLine := sb.Line(r)
			// Fast path: standalone hard-terminated scrollback row that already fits within newW
			// needs neither unwrapping nor re-wrapping — reference its uv.Line directly.
			if !inLine && !wt.sbWrapped[r] && !isCur && !isTop && len(sbLine) <= newW {
				lines = append(lines, logicalLine{raw: sbLine})
				continue
			}
			nextWide := rowStartsWide(r + 1)
			appendRowCells(func(x int) *uv.Cell {
				if x < 0 || x >= len(sbLine) {
					return nil
				}
				return &sbLine[x]
			}, len(sbLine), wt.sbWrapped[r], true, nextWide, isCur, isTop)
		} else {
			sy := r - sbLen
			nextWide := rowStartsWide(r + 1)
			appendRowCells(func(x int) *uv.Cell {
				return emu.CellAt(x, sy)
			}, oldW, wt.scrWrapped[sy], false, nextWide, isCur, isTop)
		}
	}
	if inLine {
		lines = append(lines, logicalLine{start: lineStart, end: len(allCells)})
		inLine = false
	}

	// Re-wrap logical lines to newW columns in-place (slicing directly into allCells or raw
	// scrollback lines with zero intermediate cell slab) while tracking cursor & scroll-top.
	type outRowSpan struct {
		start   int
		end     int
		raw     uv.Line // when non-nil, already formatted in uv.Line layout (wide placeholders included)
		wrapped bool
	}
	outRows := make([]outRowSpan, 0, totalOld)
	newCurAbsRow := 0
	newCurCol := 0
	newTopAbsRow := 0

	for li, ln := range lines {
		if ln.raw != nil {
			outRows = append(outRows, outRowSpan{raw: ln.raw, wrapped: false})
			continue
		}
		if ln.start == ln.end {
			if li == curLineIdx {
				newCurAbsRow = len(outRows)
				newCurCol = min(curCellCol, newW-1)
			}
			if li == topLineIdx {
				newTopAbsRow = len(outRows)
			}
			outRows = append(outRows, outRowSpan{start: ln.start, end: ln.start, wrapped: false})
			continue
		}

		rowStart := ln.start
		col := 0
		logicalCol := 0
		curPlaced := false
		topPlaced := false

		for idx := ln.start; idx < ln.end; idx++ {
			cw := allCells[idx].Width
			if cw < 1 {
				cw = 1
			}
			if cw > newW {
				cw = 1
				allCells[idx].Width = 1
			}
			if col+cw > newW && col > 0 {
				outRows = append(outRows, outRowSpan{start: rowStart, end: idx, wrapped: true})
				rowStart = idx
				col = 0
			}
			if li == curLineIdx && !curPlaced && curCellCol <= logicalCol {
				newCurAbsRow = len(outRows)
				newCurCol = col
				curPlaced = true
			}
			if li == topLineIdx && !topPlaced && topCellCol <= logicalCol {
				newTopAbsRow = len(outRows)
				topPlaced = true
			}
			col += cw
			logicalCol += cw
		}

		if li == curLineIdx && !curPlaced {
			extra := max(0, curCellCol-logicalCol)
			cCol := col + extra
			newCurAbsRow = len(outRows)
			newCurCol = min(cCol, newW-1)
		}
		if li == topLineIdx && !topPlaced {
			newTopAbsRow = len(outRows)
		}
		outRows = append(outRows, outRowSpan{start: rowStart, end: ln.end, wrapped: false})
	}

	// Partition outRows into new scrollback + newH visible rows, always anchored at the bottom
	// (pulling rows down from scrollback when widening, pushing up when narrowing). Never chase
	// a hidden/parked cursor near row 0 upward into history when content fills the viewport below.
	totalNew := len(outRows)
	split := 0
	if screenCleared {
		split = totalNew
		newCurAbsRow = totalNew
		newCurCol = 0
	} else if totalNew > newH {
		split = totalNew - newH
	}
	sbStart := 0
	if split > wt.maxSB {
		sbStart = split - wt.maxSB
	}
	newSBRows := outRows[sbStart:split]
	newScrRows := outRows[split:min(split+newH, totalNew)]

	newCurY := newCurAbsRow - split
	if newCurY < 0 {
		newCurY = 0
	}
	if newCurY >= newH {
		newCurY = newH - 1
	}
	if newCurCol < 0 {
		newCurCol = 0
	}
	if newCurCol >= newW {
		newCurCol = newW - 1
	}

	// Write reflowed scrollback and primary grid back into emu cleanly.
	wt.reflowing = true
	defer func() { wt.reflowing = false }()

	emu.Resize(newW, newH)
	emu.ClearScrollback()

	newSB := emu.Scrollback()
	wt.sbWrapped = make([]bool, 0, len(newSBRows))
	uvLine := make(uv.Line, 0, newW)
	for _, r := range newSBRows {
		if r.raw != nil {
			newSB.Push(r.raw)
		} else {
			rc := allCells[r.start:r.end]
			if len(rc) == 0 {
				newSB.Push(nil)
			} else {
				uvLine = uvLine[:0]
				for _, c := range rc {
					uvLine = append(uvLine, c)
					for pad := 1; pad < c.Width; pad++ {
						uvLine = append(uvLine, uv.Cell{})
					}
				}
				newSB.Push(uvLine)
			}
		}
		wt.sbWrapped = append(wt.sbWrapped, r.wrapped)
	}

	// Clear primary grid and populate reflowed screen rows.
	blank := uv.EmptyCell
	wt.scrWrapped = make([]bool, newH)
	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			emu.SetCell(x, y, &blank)
		}
		if y < len(newScrRows) {
			r := newScrRows[y]
			if r.raw != nil {
				for x := 0; x < len(r.raw) && x < newW; {
					c := r.raw[x]
					if c.IsZero() {
						x++
						continue
					}
					emu.SetCell(x, y, &c)
					x += max(1, c.Width)
				}
			} else {
				rc := allCells[r.start:r.end]
				x := 0
				for _, c := range rc {
					if x >= newW {
						break
					}
					cc := c
					emu.SetCell(x, y, &cc)
					x += max(1, cc.Width)
				}
			}
			wt.scrWrapped[y] = r.wrapped
		}
	}

	// Reposition cursor via CUP so emulator's internal cursor + atPhantom state match exactly.
	_, _ = emu.WriteString(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurCol+1))

	if scrollOffset <= 0 {
		return 0
	}
	newSBLen := len(newSBRows)
	newOff := newSBLen - (newTopAbsRow - sbStart)
	if newOff < 0 {
		newOff = 0
	}
	if newOff > newSBLen {
		newOff = newSBLen
	}
	return newOff
}
