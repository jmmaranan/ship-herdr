package vt

import (
	"fmt"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	xvt "github.com/charmbracelet/x/vt"
)

const maxPooledReflowCells = 16 * 1024

var reflowCellSlabPool = sync.Pool{
	New: func() any {
		s := make([]uv.Cell, 0, 1024)
		return &s
	},
}

// wrapTracker maintains per-row soft-wrap flags in lockstep with charmbracelet/x/vt's
// primary screen and scrollback buffer so PaneVT.Resize can reflow wrapped lines and
// pull/push scrollback lines just like libghostty-vt — in pure Go with zero CGO.
type wrapTracker struct {
	emu         *xvt.Emulator
	sb          *compactScrollback
	maxSB       int
	inAlt       bool
	reflowing   bool
	sbCleared   bool
	onAltScreen func(bool)
	scrWrapped  []bool // len == emu.Height(); scrWrapped[y] == true iff row y soft-wrapped onto y+1
	sbWrapped   []bool // parallel to emu.Scrollback().Lines()

	// Active scroll region margins mirrored from DECSTBM (CSI r) / DECSLRM (CSI s) + modes.
	scrollTop     int
	scrollBot     int // exclusive
	scrollLeft    int
	scrollRight   int // exclusive
	leftRightMode bool
	originMode    bool

	// Small state machine driven by Callbacks.CursorPosition to detect handleGrapheme soft-wraps
	// and ScrollUp(1) shifts with 100% fidelity against charmbracelet/x/vt's cursor transitions.
	scrollUpArmed bool
	scrollUpX     int
	scrollUpMidX  int
	scrollUpTop   int
	scrollUpBot   int
	wrapPending   bool
	wrapPendingY  int
	suppressMoves int
}

func newWrapTracker(emu *xvt.Emulator, sb *compactScrollback, height, maxSB int, onAltScreen func(bool)) *wrapTracker {
	if height < 1 {
		height = 1
	}
	if maxSB <= 0 {
		maxSB = DefaultScrollbackLines
	}
	w := emu.Width()
	if w < 1 {
		w = 1
	}
	wt := &wrapTracker{
		emu:         emu,
		sb:          sb,
		maxSB:       maxSB,
		onAltScreen: onAltScreen,
		scrWrapped:  make([]bool, height),
		scrollTop:   0,
		scrollBot:   height,
		scrollLeft:  0,
		scrollRight: w,
	}
	wt.installHooks()
	return wt
}

func (wt *wrapTracker) resetScrollRegion(w, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	wt.scrollTop = 0
	wt.scrollBot = h
	wt.scrollLeft = 0
	wt.scrollRight = w
}

func (wt *wrapTracker) effectiveScrollBounds(w, h int) (top, bot, left, right int) {
	top = wt.scrollTop
	bot = wt.scrollBot
	if top < 0 {
		top = 0
	}
	if bot <= top || bot > h {
		if bot > h {
			bot = h
		}
		if bot <= top {
			top, bot = 0, h
		}
	}
	left = wt.scrollLeft
	right = wt.scrollRight
	if left < 0 {
		left = 0
	}
	if right <= left || right > w {
		if right > w {
			right = w
		}
		if right <= left {
			left, right = 0, w
		}
	}
	return top, bot, left, right
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (wt *wrapTracker) installHooks() {
	emu := wt.emu

	emu.SetCallbacks(xvt.Callbacks{
		AltScreen: func(on bool) {
			wt.inAlt = on
			wt.scrollUpArmed = false
			wt.wrapPending = false
			wt.suppressMoves = 0
			if wt.onAltScreen != nil {
				wt.onAltScreen(on)
			}
		},
		CursorPosition: func(oldPos, newPos uv.Position) {
			if wt.reflowing || wt.inAlt {
				return
			}
			if wt.suppressMoves > 0 {
				wt.suppressMoves--
				return
			}
			wt.onCursorMove(oldPos, newPos)
		},
	})

	// Track DEC private modes needed for exact scroll-margin & origin-mode cursor prediction.
	handleDecMode := func(set bool) func(params ansi.Params) bool {
		return func(params ansi.Params) bool {
			for i := 0; i < len(params); i++ {
				m, _, ok := params.Param(i, 0)
				if !ok {
					continue
				}
				switch m {
				case 6: // DECOM (Origin Mode)
					wt.originMode = set
					wt.scrollUpArmed = false
					wt.wrapPending = false
				case 69: // DECLRMM (Left/Right Margin Mode)
					wt.leftRightMode = set
					if !set {
						wt.scrollLeft = 0
						wt.scrollRight = emu.Width()
					}
				}
			}
			return false
		}
	}
	emu.RegisterCsiHandler(ansi.Command('?', 0, 'h'), handleDecMode(true))
	emu.RegisterCsiHandler(ansi.Command('?', 0, 'l'), handleDecMode(false))

	// DECSTBM (CSI top;bot r): update tracked vertical scroll margins.
	emu.RegisterCsiHandler('r', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		top, _, _ := params.Param(0, 1)
		if top < 1 {
			top = 1
		}
		bottom, _, _ := params.Param(1, h)
		if bottom < 1 {
			bottom = h
		}
		if top < bottom {
			oldPos := emu.CursorPosition()
			wt.scrollTop = top - 1
			wt.scrollBot = bottom
			effTop, effBot, effLeft, _ := wt.effectiveScrollBounds(w, h)
			targetX, targetY := 0, 0
			if wt.originMode {
				targetX, targetY = effLeft, effTop
			}
			if (oldPos.X != targetX || oldPos.Y != targetY) && oldPos.Y == effBot-1 && targetY == effTop {
				wt.suppressMoves = 1
			}
		}
		return false
	})

	// DECSLRM / SCOSC (CSI s): update horizontal scroll margins when DECLRMM is set.
	emu.RegisterCsiHandler('s', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		if wt.leftRightMode {
			w, h := emu.Width(), emu.Height()
			left, _, _ := params.Param(0, 1)
			if left < 1 {
				left = 1
			}
			right, _, _ := params.Param(1, w)
			if right < 1 {
				right = w
			}
			if left < right {
				oldPos := emu.CursorPosition()
				wt.scrollLeft = left - 1
				wt.scrollRight = right
				effTop, effBot, effLeft, _ := wt.effectiveScrollBounds(w, h)
				targetX, targetY := 0, 0
				if wt.originMode {
					targetX, targetY = effLeft, effTop
				}
				if (oldPos.X != targetX || oldPos.Y != targetY) && oldPos.Y == effBot-1 && targetY == effTop {
					wt.suppressMoves = 1
				}
			}
		}
		return false
	})

	// Explicit cursor-positioning / movement CSI sequences clear any pending scroll/wrap state
	// and suppress false ScrollUp(1) arming when jumping directly from bot-1 to top.
	clearCursorMoveState := func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		return false
	}
	for _, cmd := range []int{'B', 'C', 'D', 'E', 'G', '`', 'a', 'e'} {
		emu.RegisterCsiHandler(cmd, clearCursorMoveState)
	}
	suppressBottomToTopJump := func(oldPos uv.Position, targetX, targetY int) {
		w, h := emu.Width(), emu.Height()
		top, bot, _, _ := wt.effectiveScrollBounds(w, h)
		if (oldPos.X != targetX || oldPos.Y != targetY) && oldPos.Y == bot-1 && targetY == top {
			wt.suppressMoves = 1
		}
	}
	emu.RegisterCsiHandler('H', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		row, _, _ := params.Param(0, 1)
		col, _, _ := params.Param(1, 1)
		if row < 1 {
			row = 1
		}
		if col < 1 {
			col = 1
		}
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		tx := min(w-1, col-1)
		ty := min(h-1, row-1)
		if wt.originMode {
			tx = clampInt(left+tx, left, right-1)
			ty = clampInt(top+ty, top, bot-1)
		}
		suppressBottomToTopJump(emu.CursorPosition(), tx, ty)
		return false
	})
	emu.RegisterCsiHandler('f', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		row, _, _ := params.Param(0, 1)
		col, _, _ := params.Param(1, 1)
		tx := clampInt(min(w-1, col-1), 0, w-1)
		ty := clampInt(min(h-1, row-1), 0, h-1)
		suppressBottomToTopJump(emu.CursorPosition(), tx, ty)
		return false
	})
	emu.RegisterCsiHandler('d', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		n, _, _ := params.Param(0, 1)
		oldPos := emu.CursorPosition()
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		ty := min(h-1, n-1)
		tx := oldPos.X
		if wt.originMode {
			tx = clampInt(left+tx, left, right-1)
			ty = clampInt(top+ty, top, bot-1)
		} else {
			ty = clampInt(ty, 0, h-1)
		}
		suppressBottomToTopJump(oldPos, tx, ty)
		return false
	})
	emu.RegisterCsiHandler('A', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		n, _, _ := params.Param(0, 1)
		oldPos := emu.CursorPosition()
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		inScroll := oldPos.X >= left && oldPos.X < right && oldPos.Y >= top && oldPos.Y < bot
		var ty int
		if inScroll {
			ty = clampInt(oldPos.Y-n, top, bot-1)
		} else {
			ty = clampInt(oldPos.Y-n, 0, h-1)
		}
		suppressBottomToTopJump(oldPos, oldPos.X, ty)
		return false
	})
	emu.RegisterCsiHandler('F', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		n, _, _ := params.Param(0, 1)
		oldPos := emu.CursorPosition()
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		inScroll := oldPos.X >= left && oldPos.X < right && oldPos.Y >= top && oldPos.Y < bot
		var ty int
		if inScroll {
			ty = clampInt(oldPos.Y-n, top, bot-1)
		} else {
			ty = clampInt(oldPos.Y-n, 0, h-1)
		}
		suppressBottomToTopJump(oldPos, oldPos.X, ty)
		return false
	})

	// DECRC (ESC 8): restore saved cursor clears pending scroll/wrap state.
	emu.RegisterEscHandler('8', func() bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		return false
	})

	// RI (ESC M): Reverse Index scrolls down 1 line if cursor is at top of scroll region.
	emu.RegisterEscHandler('M', func() bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		w, h := emu.Width(), emu.Height()
		wt.ensureScrLen(h)
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		pos := emu.CursorPosition()
		if pos.Y == top && pos.X >= left && pos.X < right {
			if bot-top > 1 {
				copy(wt.scrWrapped[top+1:bot], wt.scrWrapped[top:bot-1])
			}
			wt.scrWrapped[top] = false
			tx := clampInt(left+pos.X, left, right-1)
			if tx != pos.X {
				wt.suppressMoves = 2
			}
		} else if pos.Y == bot-1 && pos.Y-1 == top && pos.X >= left && pos.X < right {
			wt.suppressMoves = 1
		}
		return false
	})

	// RIS (ESC c): Full terminal reset clears both screens and resets scroll regions/modes.
	emu.RegisterEscHandler('c', func() bool {
		w, h := emu.Width(), emu.Height()
		wt.inAlt = false
		wt.leftRightMode = false
		wt.originMode = false
		wt.resetScrollRegion(w, h)
		wt.ensureScrLen(h)
		for i := range wt.scrWrapped {
			wt.scrWrapped[i] = false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		wt.suppressMoves = 0
		if wt.onAltScreen != nil {
			wt.onAltScreen(false)
		}
		return false
	})

	// Override ED 3 (`CSI 3 J`) to clear scrollback only (matching xterm/Ghostty/Kitty/Alacritty;
	// charmbracelet/x/vt v0.1.0 erroneously wipes the visible screen on ED 3) and keep wrap flags
	// in sync across ED 0/1/2/3.
	emu.RegisterCsiHandler('J', func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		if wt.inAlt {
			if n == 3 {
				clearEmuScrollback(emu)
				wt.sb.Clear()
				wt.sbWrapped = wt.sbWrapped[:0]
				wt.sbCleared = true
				return true
			}
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		h := emu.Height()
		wt.ensureScrLen(h)
		pos := emu.CursorPosition()
		cx, cy := pos.X, pos.Y
		switch n {
		case 0: // erase below
			if cx == 0 && cy > 0 && cy < h {
				wt.scrWrapped[cy-1] = false
			}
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
			clearEmuScrollback(emu)
			wt.sb.Clear()
			wt.sbWrapped = wt.sbWrapped[:0]
			wt.sbCleared = true
			return true
		default:
			return false
		}
	})

	// EL (CSI K): erasing to EOL or the whole line breaks any soft-wrap on the current row,
	// and erasing from col 0 / whole line also breaks any soft-wrap coming from the row above.
	emu.RegisterCsiHandler('K', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		n, _, _ := params.Param(0, 0)
		pos := emu.CursorPosition()
		cx, cy := pos.X, pos.Y
		h := emu.Height()
		wt.ensureScrLen(h)
		if n == 0 || n == 2 {
			if cy >= 0 && cy < len(wt.scrWrapped) {
				wt.scrWrapped[cy] = false
			}
			if (n == 2 || cx == 0) && cy > 0 && cy < len(wt.scrWrapped) {
				wt.scrWrapped[cy-1] = false
			}
		}
		return false
	})

	// IL (CSI L): insert n blank lines at cursor row within active scroll region.
	emu.RegisterCsiHandler('L', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		w, h := emu.Width(), emu.Height()
		wt.ensureScrLen(h)
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		pos := emu.CursorPosition()
		if pos.Y >= top && pos.Y < bot && pos.X >= left && pos.X < right {
			lines := min(n, bot-pos.Y)
			if lines < bot-pos.Y {
				copy(wt.scrWrapped[pos.Y+lines:bot], wt.scrWrapped[pos.Y:bot-lines])
			}
			for y := pos.Y; y < pos.Y+lines; y++ {
				wt.scrWrapped[y] = false
			}
		}
		return false
	})

	// DL (CSI M): delete n lines at cursor row within active scroll region (saves to scrollback
	// if at top of a full-width scroll region).
	emu.RegisterCsiHandler('M', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		w, h := emu.Width(), emu.Height()
		wt.ensureScrLen(h)
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		pos := emu.CursorPosition()
		if pos.Y >= top && pos.Y < bot && pos.X >= left && pos.X < right {
			lines := min(n, bot-pos.Y)
			if pos.Y == top && left == 0 && right == w {
				for i := 0; i < lines; i++ {
					wt.pushSBWrap(wt.scrWrapped[top+i])
				}
			}
			if lines < bot-pos.Y {
				copy(wt.scrWrapped[pos.Y:bot-lines], wt.scrWrapped[pos.Y+lines:bot])
			}
			for y := bot - lines; y < bot; y++ {
				wt.scrWrapped[y] = false
			}
		}
		return false
	})

	// SU (CSI S): scroll up n lines within active scroll region (pushes top n lines to scrollback
	// when scroll region is full width) and suppress Screen.ScrollUp's two internal cursor moves.
	emu.RegisterCsiHandler('S', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		w, h := emu.Width(), emu.Height()
		wt.ensureScrLen(h)
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		lines := min(n, bot-top)
		if left == 0 && right == w {
			for i := 0; i < lines; i++ {
				wt.pushSBWrap(wt.scrWrapped[top+i])
			}
		}
		if lines < bot-top {
			copy(wt.scrWrapped[top:bot-lines], wt.scrWrapped[top+lines:bot])
		}
		for y := bot - lines; y < bot; y++ {
			wt.scrWrapped[y] = false
		}
		pos := emu.CursorPosition()
		tx := clampInt(left+pos.X, left, right-1)
		if tx != pos.X || top != pos.Y {
			wt.suppressMoves = 2
		}
		return false
	})

	// SD (CSI T): scroll down n lines within active scroll region (does NOT touch scrollback)
	// and suppress Screen.ScrollDown's two internal cursor moves so onCursorMove never mistakes
	// SD for ScrollUp(1).
	emu.RegisterCsiHandler('T', func(params ansi.Params) bool {
		if wt.inAlt {
			return false
		}
		wt.scrollUpArmed = false
		wt.wrapPending = false
		n, _, _ := params.Param(0, 1)
		if n < 1 {
			n = 1
		}
		w, h := emu.Width(), emu.Height()
		wt.ensureScrLen(h)
		top, bot, left, right := wt.effectiveScrollBounds(w, h)
		lines := min(n, bot-top)
		if lines < bot-top {
			copy(wt.scrWrapped[top+lines:bot], wt.scrWrapped[top:bot-lines])
		}
		for y := top; y < top+lines; y++ {
			wt.scrWrapped[y] = false
		}
		pos := emu.CursorPosition()
		tx := clampInt(left+pos.X, left, right-1)
		if tx != pos.X || top != pos.Y {
			wt.suppressMoves = 2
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

func (wt *wrapTracker) consumeSBCleared() bool {
	if wt == nil || !wt.sbCleared {
		return false
	}
	wt.sbCleared = false
	return true
}

func (wt *wrapTracker) clearAll() {
	wt.sbWrapped = wt.sbWrapped[:0]
	for i := range wt.scrWrapped {
		wt.scrWrapped[i] = false
	}
	wt.scrollUpArmed = false
	wt.wrapPending = false
	wt.suppressMoves = 0
}

// onCursorMove observes charmbracelet/x/vt's CursorPosition callback to detect:
//  1. ScrollUp(1) within [scrollTop, scrollBot): (x, bot-1) -> (midX, top) -> (x, bot-1) —
//     shifts scrWrapped[top] into sbWrapped (if full-width) and scrolls scrWrapped[top:bot].
//  2. Soft-wrap in middle: (W-1, y) -> (W-1, y+1) -> (1|2, y+1) — sets scrWrapped[y] = true.
//  3. Soft-wrap at bottom of scroll region: ScrollUp(1) at x=W-1 followed by
//     (W-1, bot-1) -> (1|2, bot-1) — sets scrWrapped[bot-2] = true.
func (wt *wrapTracker) onCursorMove(oldPos, newPos uv.Position) {
	w, h := wt.emu.Width(), wt.emu.Height()
	if w < 3 || h < 1 {
		wt.scrollUpArmed = false
		wt.wrapPending = false
		return
	}
	wt.ensureScrLen(h)
	top, bot, left, right := wt.effectiveScrollBounds(w, h)
	fullWidth := left == 0 && right == w

	// Phase 2 of ScrollUp(1): restore cursor (midX, top) -> (x, bot-1) right after DeleteLine(1).
	if wt.scrollUpArmed {
		wt.scrollUpArmed = false
		if oldPos.X == wt.scrollUpMidX && oldPos.Y == wt.scrollUpTop && newPos.X == wt.scrollUpX && newPos.Y == wt.scrollUpBot-1 {
			if fullWidth {
				wt.pushSBWrap(wt.scrWrapped[wt.scrollUpTop])
			}
			if wt.scrollUpBot-wt.scrollUpTop > 1 {
				copy(wt.scrWrapped[wt.scrollUpTop:wt.scrollUpBot-1], wt.scrWrapped[wt.scrollUpTop+1:wt.scrollUpBot])
			}
			wt.scrWrapped[wt.scrollUpBot-1] = false
			if fullWidth && wt.scrollUpX == w-1 && wt.scrollUpBot-wt.scrollUpTop >= 2 {
				wt.wrapPending = true
				wt.wrapPendingY = wt.scrollUpBot - 2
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

	// Phase 1 of ScrollUp(1): s.setCursor(x, 0, true) from bottom of scroll region (x, bot-1).
	if bot-top >= 2 && oldPos.Y == bot-1 && newPos.Y == top &&
		oldPos.X >= left && oldPos.X < right &&
		newPos.X == clampInt(left+oldPos.X, left, right-1) {
		wt.scrollUpArmed = true
		wt.scrollUpX = oldPos.X
		wt.scrollUpMidX = newPos.X
		wt.scrollUpTop = top
		wt.scrollUpBot = bot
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
		if oldW != newW {
			wt.scrWrapped = make([]bool, max(1, newH))
		} else {
			wt.ensureScrLen(newH)
		}
		wt.resetScrollRegion(newW, newH)
		wt.scrollUpArmed = false
		wt.wrapPending = false
		wt.suppressMoves = 0
		if maxOff := wt.sb.Len(); scrollOffset > maxOff {
			return maxOff
		}
		return scrollOffset
	}

	wt.ensureScrLen(oldH)
	wt.scrollUpArmed = false
	wt.wrapPending = false
	wt.suppressMoves = 0

	sb := wt.sb
	sbLen := sb.Len()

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
		wt.resetScrollRegion(newW, newH)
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

	// Height-only shrink fast path (oldW == newW && newH < oldH): zero scrollback rebuilding
	// or line unwrapping — either shrink in place or push only the top overflow rows to scrollback.
	if oldW == newW && newH < oldH && !screenCleared {
		wt.reflowing = true
		defer func() { wt.reflowing = false }()

		pushCount := 0
		if activeScrRows > newH {
			pushCount = activeScrRows - newH
		}
		if pushCount == 0 {
			emu.Resize(newW, newH)
			wt.resetScrollRegion(newW, newH)
			wt.scrWrapped = append([]bool(nil), wt.scrWrapped[:newH]...)
			if curAfter := emu.CursorPosition(); curAfter.X != curX || curAfter.Y != curY || curX >= newW-1 {
				_, _ = emu.WriteString(fmt.Sprintf("\x1b[%d;%dH", curY+1, curX+1))
			}
			if scrollOffset > sb.Len() {
				return sb.Len()
			}
			return scrollOffset
		}

		// Snapshot the remaining visible rows before Resize truncates the buffer.
		keepRows := make([]uv.Line, newH)
		for y := 0; y < newH; y++ {
			srcY := pushCount + y
			row := make(uv.Line, newW)
			for x := 0; x < newW; x++ {
				if c := emu.CellAt(x, srcY); c != nil {
					row[x] = *c
				}
			}
			keepRows[y] = row
		}
		rowBuf := make(uv.Line, newW)
		for y := 0; y < pushCount; y++ {
			for x := 0; x < newW; x++ {
				if c := emu.CellAt(x, y); c != nil {
					rowBuf[x] = *c
				} else {
					rowBuf[x] = uv.EmptyCell
				}
			}
			sb.PushUVLine(rowBuf)
			wt.pushSBWrap(wt.scrWrapped[y])
		}
		keepWrapped := append([]bool(nil), wt.scrWrapped[pushCount:pushCount+newH]...)

		emu.Resize(newW, newH)
		wt.resetScrollRegion(newW, newH)
		blank := uv.EmptyCell
		wt.scrWrapped = keepWrapped
		for y := 0; y < newH; y++ {
			for x := 0; x < newW; x++ {
				emu.SetCell(x, y, &blank)
			}
			row := keepRows[y]
			for x := 0; x < len(row) && x < newW; {
				c := row[x]
				if c.IsZero() {
					x++
					continue
				}
				emu.SetCell(x, y, &c)
				x += max(1, c.Width)
			}
		}
		newCurY := clampInt(curY-pushCount, 0, newH-1)
		newCurCol := clampInt(curX, 0, newW-1)
		if curAfter := emu.CursorPosition(); curAfter.X != newCurCol || curAfter.Y != newCurY || curX >= newW-1 {
			_, _ = emu.WriteString(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurCol+1))
		}
		if scrollOffset <= 0 {
			return 0
		}
		newOff := scrollOffset + pushCount
		if maxOff := sb.Len(); newOff > maxOff {
			return maxOff
		}
		return newOff
	}

	// Snapshot compact scrollback header (zero copies) and only the active primary
	// screen rows (<= oldH) before resetting emu, then stream reflow ONE logical line at a time.
	// Standalone scrollback lines that already fit in newW pass straight through in compact form
	// with zero unpacking or cell allocations.
	oldSB := *sb
	oldSBWrapped := wt.sbWrapped
	oldScrRows := make([]uv.Line, activeScrRows)
	if activeScrRows > 0 {
		scrSlab := make([]uv.Cell, activeScrRows*oldW)
		for sy := 0; sy < activeScrRows; sy++ {
			row := scrSlab[sy*oldW : (sy+1)*oldW]
			for x := 0; x < oldW; x++ {
				if c := emu.CellAt(x, sy); c != nil {
					row[x] = *c
				}
			}
			oldScrRows[sy] = row
		}
	}
	oldScrWrapped := wt.scrWrapped

	rowStartsWide := func(r int) bool {
		if r < 0 || r >= totalOld {
			return false
		}
		if r < sbLen {
			return oldSB.Line(r).startsWide()
		}
		l := oldScrRows[r-sbLen]
		return len(l) > 0 && l[0].Width > 1
	}

	wt.reflowing = true
	defer func() { wt.reflowing = false }()

	emu.Resize(newW, newH)
	wt.resetScrollRegion(newW, newH)
	clearEmuScrollback(emu)

	newSB := newCompactScrollback(wt.maxSB)
	wt.sbWrapped = make([]bool, 0, min(totalOld, wt.maxSB))

	slabPtr := reflowCellSlabPool.Get().(*[]uv.Cell)
	lineCells := (*slabPtr)[:0]
	defer func() {
		clear(lineCells)
		if cap(lineCells) <= maxPooledReflowCells {
			*slabPtr = lineCells[:0]
			reflowCellSlabPool.Put(slabPtr)
		}
	}()

	// Sliding tail ring of the last newH emitted rows (stays tiny: <= newH rows instead of 10k).
	// Rows evicted from the head stream directly into newSB.
	type tailRow struct {
		compact   compactLine
		isCompact bool
		cells     uv.Line
		buf       uv.Line
		wrapped   bool
	}
	tail := make([]tailRow, newH)
	tailHead := 0
	tailCount := 0
	uvScratch := make(uv.Line, 0, newW)
	sbRowScratch := make(uv.Line, 0, oldW)

	totalNew := 0
	newCurAbsRow := 0
	newCurCol := 0
	newTopAbsRow := 0

	formatCellsInto := func(dst uv.Line, src []uv.Cell) uv.Line {
		dst = dst[:0]
		for _, c := range src {
			dst = append(dst, c)
			for pad := 1; pad < c.Width; pad++ {
				dst = append(dst, uv.Cell{})
			}
		}
		return dst
	}

	evictTailHead := func() {
		ev := &tail[tailHead]
		if ev.isCompact {
			newSB.PushCompact(ev.compact)
			ev.compact = compactLine{}
			ev.isCompact = false
		} else {
			newSB.PushUVLine(ev.cells)
			ev.cells = nil
		}
		wt.pushSBWrap(ev.wrapped)
		tailHead++
		if tailHead == newH {
			tailHead = 0
		}
		tailCount--
	}

	emitCompactRow := func(cl compactLine, wrapped bool) {
		totalNew++
		if screenCleared {
			newSB.PushCompact(cl)
			wt.pushSBWrap(wrapped)
			return
		}
		if tailCount == newH {
			evictTailHead()
		}
		slotIdx := tailHead + tailCount
		if slotIdx >= newH {
			slotIdx -= newH
		}
		slot := &tail[slotIdx]
		slot.compact = cl
		slot.isCompact = true
		slot.cells = nil
		slot.wrapped = wrapped
		tailCount++
	}

	emitCellsRow := func(rc []uv.Cell, wrapped bool) {
		totalNew++
		if screenCleared {
			if len(rc) == 0 {
				newSB.PushCompact(compactLine{})
			} else {
				uvScratch = formatCellsInto(uvScratch, rc)
				newSB.PushUVLine(uvScratch)
			}
			wt.pushSBWrap(wrapped)
			return
		}
		if tailCount == newH {
			evictTailHead()
		}
		slotIdx := tailHead + tailCount
		if slotIdx >= newH {
			slotIdx -= newH
		}
		slot := &tail[slotIdx]
		slot.isCompact = false
		slot.compact = compactLine{}
		if len(rc) == 0 {
			slot.cells = nil
		} else {
			slot.buf = formatCellsInto(slot.buf, rc)
			slot.cells = slot.buf
		}
		slot.wrapped = wrapped
		tailCount++
	}

	lineCols := 0
	inLine := false
	curInLine := false
	curCellCol := 0
	topInLine := false
	topCellCol := 0

	flushLogicalLine := func() {
		if len(lineCells) == 0 {
			if curInLine {
				newCurAbsRow = totalNew
				newCurCol = min(curCellCol, newW-1)
			}
			if topInLine {
				newTopAbsRow = totalNew
			}
			emitCellsRow(nil, false)
		} else {
			rowStart := 0
			col := 0
			logicalCol := 0
			curPlaced := false
			topPlaced := false

			for idx := 0; idx < len(lineCells); idx++ {
				cw := lineCells[idx].Width
				if cw < 1 {
					cw = 1
				}
				if cw > newW {
					cw = newW
				}
				if col+cw > newW && col > 0 {
					emitCellsRow(lineCells[rowStart:idx], true)
					rowStart = idx
					col = 0
				}
				if curInLine && !curPlaced && curCellCol <= logicalCol {
					newCurAbsRow = totalNew
					newCurCol = col
					curPlaced = true
				}
				if topInLine && !topPlaced && topCellCol <= logicalCol {
					newTopAbsRow = totalNew
					topPlaced = true
				}
				col += cw
				logicalCol += cw
			}

			if curInLine && !curPlaced {
				extra := max(0, curCellCol-logicalCol)
				cCol := col + extra
				newCurAbsRow = totalNew
				newCurCol = min(cCol, newW-1)
			}
			if topInLine && !topPlaced {
				newTopAbsRow = totalNew
			}
			emitCellsRow(lineCells[rowStart:], false)
		}

		lineCells = lineCells[:0]
		lineCols = 0
		inLine = false
		curInLine = false
		topInLine = false
	}

	appendSliceRow := func(row uv.Line, wrapped, isScrollback, nextStartsWide, isCurRow, isTopRow bool) {
		if !inLine {
			lineCells = lineCells[:0]
			lineCols = 0
			inLine = true
			curInLine = false
			topInLine = false
		}
		maxCols := len(row)
		rowEnd := maxCols
		if !wrapped {
			rowEnd = 0
			for x := maxCols - 1; x >= 0; x-- {
				if !isCellVisuallyEmpty(&row[x]) {
					rowEnd = x + 1
					break
				}
			}
		} else if isScrollback {
			targetEnd := oldW
			lastCellEmpty := oldW-1 >= maxCols || isCellVisuallyEmpty(&row[oldW-1])
			if nextStartsWide && maxCols <= oldW && lastCellEmpty {
				targetEnd = oldW - 1
			}
			if targetEnd > rowEnd {
				rowEnd = targetEnd
			}
			if nextStartsWide && rowEnd == oldW && lastCellEmpty {
				rowEnd = oldW - 1
			}
		} else {
			lastCellEmpty := oldW-1 >= maxCols || isCellVisuallyEmpty(&row[oldW-1])
			if nextStartsWide && rowEnd == oldW && lastCellEmpty {
				rowEnd = oldW - 1
			} else if rowEnd < oldW {
				rowEnd = oldW
			}
		}

		if isCurRow {
			curInLine = true
			curCellCol = lineCols + max(0, curX)
		}
		if isTopRow {
			topInLine = true
			topCellCol = lineCols
		}

		for x := 0; x < rowEnd; {
			if x >= maxCols {
				lineCells = append(lineCells, uv.Cell{Content: " ", Width: 1})
				lineCols++
				x++
				continue
			}
			c := &row[x]
			if c.IsZero() {
				lineCells = append(lineCells, uv.Cell{Content: " ", Width: 1})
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
			lineCells = append(lineCells, cc)
			lineCols += cw
			x += cw
		}

		if !wrapped {
			flushLogicalLine()
		}
	}

	for r := 0; r < totalOld; r++ {
		isCur := r == oldCurAbsRow
		isTop := scrollOffset > 0 && r == oldTopAbsRow
		if r < sbLen {
			cl := oldSB.Line(r)
			// Fast path: standalone hard-terminated scrollback row whose full visual width
			// (including any trailing 2-column rune) already fits within newW — stream its
			// compactLine header directly with zero unpacking or cell allocations.
			if !inLine && !oldSBWrapped[r] && !isCur && !isTop && cl.visualWidth() <= newW {
				emitCompactRow(cl, false)
				continue
			}
			sbRowScratch = oldSB.UnpackLineInto(r, sbRowScratch)
			nextWide := rowStartsWide(r + 1)
			appendSliceRow(sbRowScratch, oldSBWrapped[r], true, nextWide, isCur, isTop)
		} else {
			sy := r - sbLen
			nextWide := rowStartsWide(r + 1)
			appendSliceRow(oldScrRows[sy], oldScrWrapped[sy], false, nextWide, isCur, isTop)
		}
	}
	if inLine {
		flushLogicalLine()
	}

	// Partition streamed output into scrollback + newH visible rows, always bottom-anchored.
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

	newCurY := clampInt(newCurAbsRow-split, 0, newH-1)
	newCurCol = clampInt(newCurCol, 0, newW-1)

	// Commit rebuilt compact scrollback into wt.sb (shared pointer with PaneVT.sb).
	wt.sb.swap(newSB)

	// Clear primary grid and populate reflowed screen rows from the tail ring.
	blank := uv.EmptyCell
	wt.scrWrapped = make([]bool, newH)
	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			emu.SetCell(x, y, &blank)
		}
		if y < tailCount {
			slotIdx := tailHead + y
			if slotIdx >= newH {
				slotIdx -= newH
			}
			slot := &tail[slotIdx]
			var rowCells uv.Line
			if slot.isCompact {
				uvScratch = unpackCompactLineInto(slot.compact, uvScratch)
				rowCells = uvScratch
			} else {
				rowCells = slot.cells
			}
			for x := 0; x < len(rowCells) && x < newW; {
				c := rowCells[x]
				if c.IsZero() {
					x++
					continue
				}
				cc := c
				if cc.Width > newW {
					cc.Width = newW
				}
				emu.SetCell(x, y, &cc)
				x += max(1, cc.Width)
			}
			wt.scrWrapped[y] = slot.wrapped
		}
	}

	// Reposition cursor via CUP only when emu's cursor position (or phantom wrap state at the
	// right margin) differs from the reflowed target, avoiding unnecessary parser writes.
	if curAfter := emu.CursorPosition(); curAfter.X != newCurCol || curAfter.Y != newCurY || curX >= newW-1 {
		_, _ = emu.WriteString(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurCol+1))
	}

	if scrollOffset <= 0 {
		return 0
	}
	newSBLen := newSB.Len()
	newOff := newSBLen - (newTopAbsRow - sbStart)
	if newOff < 0 {
		newOff = 0
	}
	if newOff > newSBLen {
		newOff = newSBLen
	}
	return newOff
}
