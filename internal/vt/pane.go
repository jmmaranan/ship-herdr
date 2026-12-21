package vt

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	xvt "charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v2"
)

const (
	DefaultScrollbackLines = 2000
	// Covers delayed Ink/React CLI resize debounces (e.g. agy's ~900-1100ms debounce
	// before CSI 2J/3J + full-history re-wrap) while keeping normal non-resize clears snappy.
	postResizeWindow       = 1500 * time.Millisecond
	postResizeSettleWindow = 40 * time.Millisecond
	pendingResizeMaxWait   = 250 * time.Millisecond
)

// PaneVT wraps charm.land/cvt.SafeEmulator with scrollback navigation,
// text selection/search for Copy Mode, and tcell key/mouse translation.
type PaneVT struct {
	mu                  sync.RWMutex
	emu                 *xvt.SafeEmulator
	sb                  *compactScrollback
	wt                  *wrapTracker
	scrollOffset        int // 0 = live bottom; >0 = lines scrolled up into scrollback
	scrolled            atomic.Bool
	selActive           atomic.Bool
	syncAtomic          atomic.Bool
	freezeAtomic        atomic.Bool
	collapseHoldAtomic  atomic.Bool
	keyboardAtomic      atomic.Uint32 // packed: low 8 bits = active kittyFlags, bits 8..15 = modifyOtherKeys
	mouseAtomic         atomic.Uint32 // packed: low 8 bits = mouseTrackMode (0/9/1000/1002/1003), bits 8..15 = mouseEncMode (0/1005/1006/1015/1016)
	gfxActiveAtomic     atomic.Bool   // true when this pane owns active Kitty graphics placements
	gfxUploadDeadlineNs atomic.Int64  // UnixNano deadline while an m=1 upload is in flight (0 when idle)
	renderGen           atomic.Uint64
	closed              bool
	draining            bool
	drainDone           chan struct{}
	replyMu             sync.RWMutex
	onReply             func([]byte)
	onGfxReply          func([]byte)

	// Optional Kitty Graphics Protocol state (lazily allocated only when enabled on local panes).
	gfx               *paneGraphics
	pendingGfxReplies [][]byte

	// DEC Mode 2026 synchronized output state (`CSI ? 2026 h` ... `CSI ? 2026 l`).
	// Streams incoming bytes directly into p.emu while pinning the visible viewport on the
	// pre-frame frozen snapshot so even multi-megabyte agent redraws never stall, overflow,
	// or flash half-rendered frames.
	syncActive   bool
	syncSawClear bool
	syncCarry    []byte

	// Frozen viewport snapshot held across screen clears (`CSI 2J`/`3J`), Mode 2026 frames,
	// post-resize reflows, and initial attach history replays so concurrent renders
	// (spinner ticks, mouse moves, resize events) never flash a blank or half-replayed pane.
	freezeActive        bool
	freezeFromResize    bool
	freezeCollapseHold  bool
	freezeNonEmptyRows  int
	lastResizeAt        time.Time
	pendingResizeCols   int
	pendingResizeRows   int
	pendingResizeUntil  time.Time
	freezeCols          int
	freezeRows          int
	freezeCells         []uv.Cell
	freezeCursorX       int
	freezeCursorY       int
	freezeCursorVisible bool
	freezeCursorStyle   xvt.CursorStyle
	freezeGfxSnap       *GraphicsSnapshot

	// Kitty keyboard protocol stacks (main & alt screen), xterm modifyOtherKeys,
	// Mode 2031 color scheme updates, and Mode 2048 in-band resize.
	kittyMain          []uint8
	kittyAlt           []uint8
	kittyInAlt         bool
	modifyOtherKeys    uint8
	colorSchemeUpdates bool
	inBandResize       bool
	mouseTrackMode     uint8
	mouseEncMode       uint8
	inReplacementPaint bool
	replPaintStartAlt  bool
	replPaintBytes     int
	replStartMatch     int
	replEndCarry       []byte
	csiCarry           []byte
	rep                repFilter

	// Active mouse drag selection in absolute line coordinates (0..TotalLines-1).
	SelActive   bool
	SelStartRow int
	SelStartCol int
	SelEndRow   int
	SelEndCol   int

	// Monotonic content generation + cached Copy-Mode search matches (guarded by mu).
	contentGen       uint64
	searchCacheGen   uint64
	searchCacheQuery string
	searchCacheLimit int
	searchCacheHits  []SearchMatch

	// Optional clock override for deterministic post-resize window tests (nil -> time.Now).
	nowFn func() time.Time
}

func (p *PaneVT) now() time.Time {
	if p != nil && p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// NewPaneVT creates a virtual terminal with the given dimensions and scrollback capacity.
func NewPaneVT(cols, rows, scrollback int) *PaneVT {
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	if scrollback <= 0 {
		scrollback = DefaultScrollbackLines
	}
	emu := xvt.NewSafeEmulator(cols, rows)
	// Keep emu's transient staging scrollback larger than any single 16 KiB write chunk so
	// ScrollbackLen() never wraps mid-chunk before applyToEmuLocked drains it into p.sb.
	emu.SetScrollbackSize(max(scrollback, 32*1024))
	sb := newCompactScrollback(scrollback)
	p := &PaneVT{
		emu: emu,
		sb:  sb,
	}
	p.wt = newWrapTracker(emu.Emulator, sb, rows, scrollback, func(on bool) {
		p.scrolled.Store(p.scrollOffset > 0 && !on)
		p.clearDirectPlacementsForScreenLocked(true)
	}, func() {
		p.clearDirectPlacementsForScreenLocked(emu.Emulator.IsAltScreen())
	}, func(top, bot, left, right, delta int, alt bool) {
		p.shiftDirectPlacementsInRegionLocked(top, bot, left, right, delta, alt)
	})
	p.wt.nowFn = p.now
	emu.Emulator.RegisterApcHandler(p.handleApcLocked)
	emu.Emulator.RegisterEscHandler('c', p.handleRisLocked)
	return p
}

// DrainReplies starts a single background reader for any terminal query responses generated by
// the VT emulator and routes them to onReply (intended for Stream.SendAutomaticInput).
func (p *PaneVT) DrainReplies(onReply func([]byte)) {
	p.replyMu.Lock()
	p.onReply = onReply
	p.replyMu.Unlock()

	p.mu.Lock()
	if p.draining || p.closed {
		p.mu.Unlock()
		return
	}
	p.draining = true
	done := make(chan struct{})
	p.drainDone = done
	emu := p.emu
	p.mu.Unlock()

	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := emu.Read(buf)
			if n > 0 {
				p.replyMu.RLock()
				cb := p.onReply
				p.replyMu.RUnlock()
				if cb != nil {
					cp := make([]byte, n)
					copy(cp, buf[:n])
					cb(cp)
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// Close stops accepting writes, unblocks any active DrainReplies goroutine without racing
// against charm.land/cvt's non-atomic closed flag, closes the emulator, and frees scrollback.
func (p *PaneVT) Close() error {
	p.replyMu.Lock()
	p.onReply = nil
	p.onGfxReply = nil
	p.replyMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	draining := p.draining
	drainDone := p.drainDone
	emu := p.emu
	p.mu.Unlock()

	// Unblock emu.Read() by closing the underlying *io.PipeWriter directly via InputPipe()
	// without mutating Emulator.closed while the reader goroutine is active, then wait for
	// the drain goroutine to exit before calling emu.Close().
	if draining {
		if pw, ok := emu.InputPipe().(interface{ CloseWithError(error) error }); ok {
			_ = pw.CloseWithError(io.EOF)
		} else if c, ok := emu.InputPipe().(io.Closer); ok {
			_ = c.Close()
		}
		if drainDone != nil {
			<-drainDone
		}
	}

	p.mu.Lock()
	p.clearAllGraphicsLocked()
	p.pendingGfxReplies = nil
	err := emu.Close()
	clearEmuScrollback(emu.Emulator)
	p.sb.Clear()
	if p.wt != nil {
		p.wt.clearAll()
	}
	p.scrollOffset = 0
	p.scrolled.Store(false)
	p.syncActive = false
	p.syncAtomic.Store(false)
	p.syncCarry = nil
	p.rep.reset()
	p.clearFreezeLocked()
	p.freezeCells = nil
	p.contentGen++
	p.renderGen.Add(1)
	p.searchCacheHits = nil
	p.searchCacheQuery = ""
	p.keyboardAtomic.Store(0)
	p.mouseAtomic.Store(0)
	p.mu.Unlock()
	return err
}

// RenderGen returns a monotonic generation counter incremented whenever the visible viewport
// output changes (lock-free; stays steady while the viewport is frozen).
func (p *PaneVT) RenderGen() uint64 {
	return p.renderGen.Load()
}

// IsScrolled reports whether the pane viewport is currently scrolled up into scrollback (lock-free).
func (p *PaneVT) IsScrolled() bool {
	return p.scrolled.Load()
}

// HasSelection reports whether the pane currently has an active mouse drag selection (lock-free).
func (p *PaneVT) HasSelection() bool {
	return p.selActive.Load()
}

// IsFrozen reports whether the viewport is currently serving a frozen pre-clear/pre-resize
// snapshot or holding back an initial attach replay.
func (p *PaneVT) IsFrozen() bool {
	return p.freezeAtomic.Load()
}

// IsCollapseHolding reports whether the viewport is holding a pre-resize snapshot across
// a post-resize blank/collapse (e.g. Ink/React CLIs like agy clearing the screen down to a
// 2-line prompt while debouncing a full history re-wrap).
func (p *PaneVT) IsCollapseHolding() bool {
	return p.collapseHoldAtomic.Load()
}

// FreezeViewport snapshots the current live visible grid and cursor (if non-empty and not
// already frozen) so concurrent renders continue painting the last good frame while a
// clear or redraw completes.
func (p *PaneVT) FreezeViewport() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.freezeViewportLocked(false, false)
}

// FreezeForResize snapshots the current live visible grid before a PTY resize so post-resize
// clear/collapse cycles (where a dense screen collapses to a blank or header-only screen before
// a debounced full re-wrap) stay pinned on the pre-resize frame instead of flashing blank.
func (p *PaneVT) FreezeForResize() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastResizeAt = p.now()
	return p.freezeViewportLocked(false, true)
}

// FreezeForPendingResize freezes the viewport before sending an async PTY Resize RPC and
// records the awaited target dimensions so in-flight Mode 2026 frames from the old width
// do not prematurely unfreeze the pane before FrameResize lands.
func (p *PaneVT) FreezeForPendingResize(targetCols, targetRows int) bool {
	if targetCols < 1 {
		targetCols = 1
	}
	if targetRows < 1 {
		targetRows = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	now := p.now()
	p.lastResizeAt = now
	emu := p.emu.Emulator
	if emu.Width() != targetCols || emu.Height() != targetRows {
		p.pendingResizeCols = targetCols
		p.pendingResizeRows = targetRows
		p.pendingResizeUntil = now.Add(pendingResizeMaxWait)
	}
	return p.freezeViewportLocked(false, true)
}

func (p *PaneVT) countLiveNonEmptyRowsLocked() int {
	emu := p.emu.Emulator
	w, h := emu.Width(), emu.Height()
	nonEmpty := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := emu.CellAt(x, y)
			if c != nil && ((c.Content != "" && c.Content != " ") || c.Style.Bg != nil) {
				nonEmpty++
				break
			}
		}
	}
	return nonEmpty
}

// countLiveTextRowsLocked counts visible rows containing at least one non-space glyph.
// Unlike countLiveNonEmptyRowsLocked, this ignores rows filled solely with background-colored
// spaces (which CLIs like agy paint across blank areas during resize debouncing).
func (p *PaneVT) countLiveTextRowsLocked() int {
	emu := p.emu.Emulator
	w, h := emu.Width(), emu.Height()
	rows := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := emu.CellAt(x, y)
			if c != nil && c.Content != "" && c.Content != " " {
				rows++
				break
			}
		}
	}
	return rows
}

func (p *PaneVT) freezeViewportLocked(allowBlank, fromResize bool) bool {
	if p.closed {
		return false
	}
	if p.freezeActive {
		if fromResize && p.freezeCols > 0 {
			p.freezeFromResize = true
		}
		return true
	}
	emu := p.emu.Emulator
	w, h := emu.Width(), emu.Height()
	if w <= 0 || h <= 0 {
		return false
	}
	nonEmpty := p.countLiveNonEmptyRowsLocked()
	if nonEmpty == 0 {
		if !allowBlank {
			return false
		}
		p.freezeCols = 0
		p.freezeRows = 0
		p.freezeNonEmptyRows = 0
		p.freezeFromResize = false
		p.freezeCollapseHold = false
		p.collapseHoldAtomic.Store(false)
		p.freezeCursorVisible = false
		p.freezeGfxSnap = nil
		p.freezeActive = true
		p.freezeAtomic.Store(true)
		return true
	}
	n := w * h
	if cap(p.freezeCells) < n {
		p.freezeCells = make([]uv.Cell, n)
	} else {
		p.freezeCells = p.freezeCells[:n]
	}
	for y := 0; y < h; y++ {
		rowOff := y * w
		for x := 0; x < w; x++ {
			if c := emu.CellAt(x, y); c != nil {
				p.freezeCells[rowOff+x] = *c
			} else {
				p.freezeCells[rowOff+x] = uv.Cell{Content: " ", Width: 1}
			}
		}
	}
	pos := emu.CursorPosition()
	p.freezeCols = w
	p.freezeRows = h
	p.freezeNonEmptyRows = p.countLiveTextRowsLocked()
	p.freezeFromResize = fromResize
	p.freezeCollapseHold = false
	p.collapseHoldAtomic.Store(false)
	p.freezeCursorX = pos.X
	p.freezeCursorY = pos.Y
	p.freezeCursorVisible = !emu.CursorHidden()
	p.freezeCursorStyle, _ = emu.CursorStyle()
	if p.gfx != nil {
		p.freezeGfxSnap = p.gfx.cachedSnap
	} else {
		p.freezeGfxSnap = nil
	}
	p.freezeActive = true
	p.freezeAtomic.Store(true)
	return true
}

// BeginAttachHold holds the viewport blank while an initial history replay streams into
// the emulator, preventing visible top-to-bottom history scrolling on first tab attach.
func (p *PaneVT) BeginAttachHold() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.freezeCols = 0
	p.freezeRows = 0
	p.freezeNonEmptyRows = 0
	p.freezeFromResize = false
	p.freezeCollapseHold = false
	p.collapseHoldAtomic.Store(false)
	p.freezeCursorVisible = false
	p.freezeGfxSnap = nil
	p.freezeActive = true
	p.freezeAtomic.Store(true)
	p.renderGen.Add(1)
}

// UnfreezeViewport releases any active frozen snapshot or attach hold and advances RenderGen
// so the next frame renders the live emulator screen atomically.
func (p *PaneVT) UnfreezeViewport() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.freezeActive {
		return false
	}
	p.clearFreezeLocked()
	p.renderGen.Add(1)
	return true
}

func (p *PaneVT) clearFreezeLocked() {
	p.freezeActive = false
	p.freezeAtomic.Store(false)
	p.freezeFromResize = false
	p.freezeCollapseHold = false
	p.collapseHoldAtomic.Store(false)
	p.freezeNonEmptyRows = 0
	p.freezeCols = 0
	p.freezeRows = 0
	p.freezeGfxSnap = nil
	p.pendingResizeCols = 0
	p.pendingResizeRows = 0
	p.pendingResizeUntil = time.Time{}
	clear(p.freezeCells)
	if cap(p.freezeCells) > 8192 {
		p.freezeCells = nil
	}
}

// SyncActive reports whether the terminal is currently inside an open DEC Mode 2026
// synchronized output block (`CSI ? 2026 h` awaiting `CSI ? 2026 l`).
func (p *PaneVT) SyncActive() bool {
	return p.syncAtomic.Load()
}

// FlushSync ends any open DEC Mode 2026 synchronized output block and releases the frozen
// viewport immediately (safety timeout path). Returns true if sync or freeze state changed.
func (p *PaneVT) FlushSync() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	return p.flushSyncLocked(true, false)
}

func (p *PaneVT) flushSyncLocked(unfreeze, holdIfEmpty bool) bool {
	hadSync := p.syncActive || len(p.syncCarry) > 0
	sawClear := p.syncSawClear
	if len(p.syncCarry) > 0 {
		carry := p.syncCarry
		p.syncCarry = nil
		p.applyToEmuLocked(carry)
	}
	p.syncActive = false
	p.syncSawClear = false
	p.syncAtomic.Store(false)
	if p.wt != nil {
		if p.wt.reconcilePostResizeGuard(false) {
			p.contentGen++
			if !p.freezeActive {
				p.renderGen.Add(1)
			}
		}
		if p.scrollOffset > 0 {
			if maxOff := p.sb.Len(); p.scrollOffset > maxOff {
				p.scrollOffset = maxOff
			}
			p.scrolled.Store(p.scrollOffset > 0 && !p.emu.Emulator.IsAltScreen())
		}
	}
	unfroze := false
	if unfreeze && p.freezeActive {
		emu := p.emu.Emulator
		now := p.now()
		if holdIfEmpty && p.pendingResizeCols > 0 && now.Before(p.pendingResizeUntil) &&
			(emu.Width() != p.pendingResizeCols || emu.Height() != p.pendingResizeRows) {
			// A PTY Resize RPC is in flight: keep pre-resize snapshot pinned until FrameResize lands.
			return hadSync
		}
		liveRows := p.countLiveTextRowsLocked()
		isEmpty := liveRows == 0
		collapseRowCap := max(8, emu.Height()/5)
		isDenseCollapse := emu.Height() >= 12 &&
			p.freezeNonEmptyRows >= 10 &&
			liveRows <= collapseRowCap &&
			liveRows*5 <= p.freezeNonEmptyRows
		recentResize := p.freezeFromResize || (!p.lastResizeAt.IsZero() && now.Sub(p.lastResizeAt) <= postResizeWindow)
		inPostResizeSettle := p.freezeFromResize && p.freezeCols > 0 && !p.freezeCollapseHold &&
			!sawClear && !p.lastResizeAt.IsZero() && now.Sub(p.lastResizeAt) < postResizeSettleWindow
		if holdIfEmpty && p.freezeCols > 0 && (isEmpty || (isDenseCollapse && recentResize)) {
			// Clear-only or post-resize collapse Mode 2026 block (e.g. agy collapsing a dense
			// screen down to blank or a 2-line prompt while debouncing its full history re-wrap):
			// keep the pre-clear/pre-resize snapshot pinned instead of flashing blank.
			if (isDenseCollapse || isEmpty) && recentResize && p.freezeNonEmptyRows >= 10 {
				p.freezeCollapseHold = true
				p.collapseHoldAtomic.Store(true)
			}
		} else if holdIfEmpty && inPostResizeSettle {
			// Brief settle window after resize: hold non-clear partial Mode 2026 updates behind
			// the clean reflowed snapshot so a 10ms intermediate Ink render followed by a collapse
			// never flashes and pollutes the collapse snapshot (burstTimer unfreezes at 50ms).
		} else {
			p.clearFreezeLocked()
			p.renderGen.Add(1)
			unfroze = true
		}
	}
	return hadSync || unfroze
}

// clearEmuScrollback zeroes charm.land/cvt's internal scrollback slice elements before
// resetting its length; upstream Scrollback.Clear() only reslices to [:0] and leaks every uv.Line!
func clearEmuScrollback(emu *xvt.Emulator) {
	if emu == nil {
		return
	}
	if sb := emu.Scrollback(); sb != nil {
		clear(sb.Lines())
	}
	emu.ClearScrollback()
}

// chooseSafeWriteChunk splits data near maxChunk on a newline boundary (or ASCII-to-ASCII
// boundary on huge single lines) so charm.land/cvt's per-Write flushGrapheme() never cuts
// through a UTF-8 sequence, grapheme cluster (combining marks / ZWJ emoji), or escape sequence.
func chooseSafeWriteChunk(data []byte, maxChunk int) int {
	if len(data) <= maxChunk {
		return len(data)
	}
	window := data[:maxChunk]
	if nl := bytes.LastIndexByte(window, '\n'); nl >= 0 {
		return nl + 1
	}
	// Huge single line with no newline in the window: split only between two printable ASCII
	// bytes (excluding ESC) so neither UTF-8/graphemes nor escape sequences are bisected.
	for i := maxChunk - 1; i > 0; i-- {
		prev := data[i-1]
		next := data[i]
		if prev >= 0x20 && prev < 0x7f && prev != 0x1b && next >= 0x20 && next < 0x7f && next != 0x1b {
			return i
		}
	}
	return len(data)
}

const maxReplacementPaintBytes = 4 << 20

var (
	canDecstr   = []byte("\x18\x1b[!p")
	win32Prefix = []byte("\x1b[?9001")
)

func trailingCanDecstrPrefix(b []byte) int {
	n := len(b)
	if n == 0 {
		return 0
	}
	switch b[n-1] {
	case 0x18:
		return 1
	case 0x1b:
		if n >= 2 && b[n-2] == 0x18 {
			return 2
		}
	case '[':
		if n >= 3 && b[n-3] == 0x18 && b[n-2] == 0x1b {
			return 3
		}
	case '!':
		if n >= 4 && b[n-4] == 0x18 && b[n-3] == 0x1b && b[n-2] == '[' {
			return 4
		}
	}
	return 0
}

func findCanDecstrStart(prevMatch int, b []byte) (splitIdx int, nextMatch int, found bool) {
	if prevMatch > 0 {
		state := prevMatch
		for i := 0; i < len(b); i++ {
			if b[i] == canDecstr[state] {
				state++
				if state == len(canDecstr) {
					return 0, 0, true
				}
				continue
			}
			tail := b[i:]
			if idx := bytes.Index(tail, canDecstr); idx >= 0 {
				return i + idx, 0, true
			}
			return -1, trailingCanDecstrPrefix(tail), false
		}
		return -1, state, false
	}
	if idx := bytes.Index(b, canDecstr); idx >= 0 {
		return idx, 0, true
	}
	return -1, trailingCanDecstrPrefix(b), false
}

func findWin32Toggle(b []byte) int {
	i1 := bytes.Index(b, win32On)
	i2 := bytes.Index(b, win32Off)
	switch {
	case i1 >= 0 && i2 >= 0:
		return min(i1, i2)
	case i1 >= 0:
		return i1
	default:
		return i2
	}
}

func trailingWin32PrefixLen(b []byte) int {
	maxLen := min(len(b), len(win32Prefix))
	for n := maxLen; n >= 1; n-- {
		if bytes.Equal(b[len(b)-n:], win32Prefix[:n]) {
			return n
		}
	}
	return 0
}

func (p *PaneVT) endReplacementPaintLocked() {
	if p.wt != nil {
		// Absorb any scrollback lines pushed during the replacement paint while
		// inReplacementPaint is still true so subsequent app output does not inherit them.
		p.wt.syncScrollback()
		p.wt.drainEmuScrollback()
		p.wt.inReplacementPaint = false
		p.wt.clearPostResizeGuard()
	}
	p.inReplacementPaint = false
	p.replPaintBytes = 0
	p.replEndCarry = p.replEndCarry[:0]
	if p.replPaintStartAlt && !p.emu.Emulator.IsAltScreen() {
		p.clearDirectPlacementsForScreenLocked(true)
	}
	p.replPaintStartAlt = false
}

// nextLineFeedIndex returns the index of the next C0 vertical linefeed byte (\n, \v, \f)
// in b that is not inside an OSC/DCS/APC/PM/SOS string sequence, or -1 if none exists.
func nextLineFeedIndex(b []byte) int {
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '\n', '\v', '\f':
			return i
		case 0x1b:
			if i+1 < len(b) {
				switch b[i+1] {
				case ']', 'P', '_', '^', 'X':
					isOSC := b[i+1] == ']'
					i += 2
					for i < len(b) {
						if isOSC && b[i] == 0x07 {
							break
						}
						if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
							i++
							break
						}
						i++
					}
				}
			}
		}
	}
	return -1
}

// writeChunkToEmuLocked feeds chunk into emu, tracking C0 linefeed scrolls (LF/VT/FF) at the
// bottom of the active scroll region when charm.land/cvt does not push to scrollback (alt screen
// or narrow DECSLRM margins) and direct placements are active.
func (p *PaneVT) writeChunkToEmuLocked(emu *xvt.Emulator, chunk []byte, wasInAPCG bool) {
	if wasInAPCG || p.inReplacementPaint || p.gfx == nil || !p.gfx.enabled || len(p.gfx.directPlacements) == 0 {
		_, _ = emu.Write(chunk)
		return
	}
	// Fast path: full-width main screen pushes LF/VT/FF scrolls to scrollback (tracked in-order
	// by wrapTracker.syncScrollback). Only inspect chunks when on alt screen, narrow DECSLRM,
	// when DECLRMM is active and the chunk contains 's' (possible mid-chunk DECSLRM narrowing),
	// or when the chunk contains a DEC private mode sequence that might toggle them.
	mayNarrowLRM := p.wt != nil && (p.wt.isNarrowMargin() || (p.wt.leftRightMode && bytes.IndexByte(chunk, 's') >= 0))
	if !emu.IsAltScreen() && !mayNarrowLRM && !bytes.Contains(chunk, decPrivPrefix) {
		_, _ = emu.Write(chunk)
		return
	}
	// SIMD fast path: skip parser walk when chunk contains no LF/VT/FF bytes (e.g. Kitty
	// graphics payloads or cursor-positioned alt-screen frames).
	if bytes.IndexByte(chunk, '\n') < 0 && bytes.IndexByte(chunk, '\v') < 0 && bytes.IndexByte(chunk, '\f') < 0 {
		_, _ = emu.Write(chunk)
		return
	}
	rem := chunk
	for len(rem) > 0 {
		lfIdx := nextLineFeedIndex(rem)
		if lfIdx < 0 {
			_, _ = emu.Write(rem)
			return
		}
		if lfIdx > 0 {
			_, _ = emu.Write(rem[:lfIdx])
		}
		alt := emu.IsAltScreen()
		w, h := emu.Width(), emu.Height()
		top, bot, left, right := 0, h, 0, w
		if p.wt != nil {
			top, bot, left, right = p.wt.effectiveScrollBounds(w, h)
		}
		pos := emu.CursorPosition()
		fullWidth := left == 0 && right == w
		willScrollNoSB := (alt || !fullWidth) && pos.Y == bot-1 && pos.X >= left && pos.X < right
		_, _ = emu.Write(rem[lfIdx : lfIdx+1])
		if willScrollNoSB {
			p.shiftDirectPlacementsInRegionLocked(top, bot, left, right, 1, alt)
		}
		rem = rem[lfIdx+1:]
	}
}

func (p *PaneVT) applyToEmuLocked(data []byte) {
	if len(data) == 0 {
		return
	}
	if p.syncActive && !p.syncSawClear && bytes.Contains(data, csiClear2J) {
		p.syncSawClear = true
	}
	emu := p.emu.Emulator
	// Chunk large writes (e.g. multi-thousand-line attach replays) on safe line boundaries so
	// charm.land/cvt's transient uv.Cell scrollback stays tiny and drains continuously.
	const writeChunkSize = 16 * 1024
	pushed := 0
	for len(data) > 0 {
		nChunk := chooseSafeWriteChunk(data, writeChunkSize)
		wasInAPCG := p.gfx != nil && (p.gfx.inAPCG ||
			(p.gfx.apcStartPos == 2 && nChunk > 0 && data[0] == 'G') ||
			(p.gfx.apcStartPos == 1 && nChunk >= 2 && data[0] == '_' && data[1] == 'G'))
		if p.gfx != nil && p.gfx.enabled {
			if apcEnd := p.gfx.nextAPCGChunkEnd(data[:nChunk]); apcEnd < nChunk {
				nChunk = apcEnd
			}
		}
		chunk := data[:nChunk]
		data = data[nChunk:]
		chunk = p.rep.process(chunk, emu.Width(), emu.Height())
		if len(chunk) > 0 {
			p.writeChunkToEmuLocked(emu, chunk, wasInAPCG)
		}
		if p.gfx != nil && len(p.gfx.pendingDirect) > 0 {
			if p.wt != nil {
				p.wt.syncScrollback()
				pushed += p.wt.drainEmuScrollback()
			} else if n := emu.ScrollbackLen(); n > 0 {
				p.sb.PushUVLines(emu.Scrollback().Lines())
				clearEmuScrollback(emu)
				pushed += n
			}
			pushed += p.flushPendingDirectPlacementsLocked(emu)
		}
		if p.wt != nil {
			p.wt.syncScrollback()
		}
		if p.wt != nil && p.wt.consumeSBCleared() {
			p.scrollOffset = 0
			p.scrolled.Store(false)
			pushed = 0
		}
		if p.wt != nil {
			pushed += p.wt.drainEmuScrollback()
		} else if n := emu.ScrollbackLen(); n > 0 {
			p.sb.PushUVLines(emu.Scrollback().Lines())
			clearEmuScrollback(emu)
			pushed += n
		}
	}
	if p.wt != nil {
		p.wt.reconcilePostResizeGuard(p.syncActive)
	}
	p.contentGen++
	if !p.freezeActive {
		p.renderGen.Add(1)
	}
	// Preserve visual viewport when user is scrolled up in scrollback.
	if p.scrollOffset > 0 {
		if pushed > 0 {
			p.scrollOffset += pushed
		}
		maxOff := p.sb.Len()
		if p.scrollOffset > maxOff {
			p.scrollOffset = maxOff
		}
		p.scrolled.Store(p.scrollOffset > 0 && !emu.IsAltScreen())
	}
}

var (
	decPrivPrefix = []byte("\x1b[?")
	csiClear2J    = []byte("\x1b[2J")
)

// ContainsScreenClear reports whether data contains an ED 2 (`CSI 2 J`) full-screen erase
// sequence commonly emitted at the start of a TUI full-screen redraw. (`CSI 3 J` clears
// scrollback only and does not wipe the visible screen.)
func ContainsScreenClear(data []byte) bool {
	return bytes.Contains(data, csiClear2J)
}

// Write feeds raw PTY/attach output bytes into the emulator, stripping ConPTY win32-input-mode toggles,
// tracking Kitty keyboard protocol / modifyOtherKeys state transitions, and streaming DEC Mode 2026
// synchronized output blocks (`CSI ? 2026 h` ... `CSI ? 2026 l`) behind a frozen viewport snapshot.
func (p *PaneVT) Write(data []byte) {
	p.WriteSyncStatus(data)
}

// WriteSyncStatus behaves like Write and reports whether a DEC Mode 2026 synchronized output
// frame completed and released the frozen viewport during this write.
func (p *PaneVT) WriteSyncStatus(data []byte) (syncCompleted bool) {
	if len(data) == 0 {
		return false
	}
	var kittyReplies [][]byte
	var gfxReplies [][]byte

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}

	feed := func(seg []byte) {
		if len(seg) == 0 {
			return
		}
		cleaned := stripWin32Input(seg)
		if len(cleaned) == 0 {
			return
		}
		if reps := p.scanKeyboardModesLocked(cleaned); len(reps) > 0 {
			kittyReplies = append(kittyReplies, reps...)
		}
		if p.writeWithSyncLocked(cleaned) {
			syncCompleted = true
		}
	}

	// Bracket herdr-core paint_state envelopes (\x18\x1b[!p ... \x1b[?9001h|l) across
	// arbitrary 16 KiB FrameData batch boundaries (fixes r66 M1 / r65i L1-L2):
	// - App output before \x18\x1b[!p or after \x1b[?9001h|l (and bare app DECSTR without
	//   CAN) executes normally with inReplacementPaint=false so app clears still apply.
	// - Suppression persists across multi-batch recovery paints until \x1b[?9001h|l (or a
	//   4 MiB safety cap), then drops alt placements only if the paint landed on main.
	rem := data
	for len(rem) > 0 {
		if !p.inReplacementPaint {
			if len(p.replEndCarry) > 0 {
				tail := append([]byte(nil), p.replEndCarry...)
				p.replEndCarry = p.replEndCarry[:0]
				feed(tail)
			}
			splitIdx, nextMatch, found := findCanDecstrStart(p.replStartMatch, rem)
			if !found {
				p.replStartMatch = nextMatch
				feed(rem)
				break
			}
			p.replStartMatch = 0
			if splitIdx > 0 {
				feed(rem[:splitIdx])
				rem = rem[splitIdx:]
			}
			p.inReplacementPaint = true
			if p.wt != nil {
				p.wt.inReplacementPaint = true
				p.wt.clearPostResizeGuard()
			}
			p.replPaintStartAlt = p.emu.Emulator.IsAltScreen()
			p.replPaintBytes = 0
			p.replEndCarry = p.replEndCarry[:0]
		}

		buf := rem
		if len(p.replEndCarry) > 0 {
			merged := make([]byte, len(p.replEndCarry)+len(rem))
			copy(merged, p.replEndCarry)
			copy(merged[len(p.replEndCarry):], rem)
			p.replEndCarry = p.replEndCarry[:0]
			buf = merged
		}
		if endIdx := findWin32Toggle(buf); endIdx >= 0 {
			if endIdx > 0 {
				feed(buf[:endIdx])
			}
			p.endReplacementPaintLocked()
			rem = buf[endIdx+len(win32On):]
			continue
		}
		if carry := trailingWin32PrefixLen(buf); carry > 0 {
			p.replEndCarry = append(p.replEndCarry[:0], buf[len(buf)-carry:]...)
			buf = buf[:len(buf)-carry]
		}
		if len(buf) > 0 {
			feed(buf)
			if p.inReplacementPaint {
				p.replPaintBytes += len(buf)
			}
		}
		if !p.inReplacementPaint {
			if len(p.replEndCarry) > 0 {
				tail := append([]byte(nil), p.replEndCarry...)
				p.replEndCarry = p.replEndCarry[:0]
				feed(tail)
			}
		} else if p.replPaintBytes >= maxReplacementPaintBytes {
			if len(p.replEndCarry) > 0 {
				tail := append([]byte(nil), p.replEndCarry...)
				p.replEndCarry = p.replEndCarry[:0]
				feed(tail)
			}
			p.endReplacementPaintLocked()
		}
		break
	}

	if len(p.pendingGfxReplies) > 0 {
		gfxReplies = p.pendingGfxReplies
		p.pendingGfxReplies = nil
	}
	if p.freezeCollapseHold && !p.syncActive && p.countLiveTextRowsLocked() > max(8, p.emu.Emulator.Height()/5) {
		p.freezeCollapseHold = false
		p.collapseHoldAtomic.Store(false)
	}
	p.mu.Unlock()

	if len(kittyReplies) > 0 {
		p.replyMu.RLock()
		cb := p.onReply
		p.replyMu.RUnlock()
		if cb != nil {
			for _, rep := range kittyReplies {
				cb(rep)
			}
		}
	}
	if len(gfxReplies) > 0 {
		p.replyMu.RLock()
		gcb := p.onGfxReply
		p.replyMu.RUnlock()
		if gcb != nil {
			for _, rep := range gfxReplies {
				gcb(rep)
			}
		}
	}
	return syncCompleted
}

// trailingIncompleteUTF8Len returns the number of trailing bytes (0..3) that form a truncated
// multi-byte UTF-8 sequence at the end of buf.
func trailingIncompleteUTF8Len(buf []byte) int {
	n := len(buf)
	if n == 0 || buf[n-1] < 0x80 {
		return 0
	}
	start := n - 1
	for start > 0 && n-start < 4 && (buf[start]&0xc0) == 0x80 {
		start--
	}
	if !utf8.FullRune(buf[start:]) {
		return n - start
	}
	return 0
}

// trailingIncompleteLen returns the number of trailing bytes forming a split ESC/CSI sequence
// (up to 48 bytes) or truncated UTF-8 rune at the end of buf so neither split `\x1b[?2026h/l`
// nor an intervening reflowResize CUP injection can corrupt an in-flight sequence.
func trailingIncompleteLen(buf []byte) int {
	n := len(buf)
	if n == 0 {
		return 0
	}
	if u := trailingIncompleteUTF8Len(buf); u > 0 {
		return u
	}
	last := buf[n-1]
	if last == 0x1b {
		return 1
	}
	if last == '[' && n >= 2 && buf[n-2] == 0x1b {
		return 2
	}
	if last >= 0x20 && last <= 0x3f {
		limit := n - 48
		if limit < 0 {
			limit = 0
		}
		k := n - 1
		for k > limit && buf[k] >= 0x20 && buf[k] <= 0x3f {
			k--
		}
		if k >= 1 && buf[k] == '[' && buf[k-1] == 0x1b && n-(k-1) <= 48 {
			return n - (k - 1)
		}
	}
	return 0
}

// writeWithSyncLocked parses DEC Mode 2026 synchronized output transitions (`CSI ? ... 2026 ... h/l`
// and `DECSTR` soft reset `CSI ! p`) and streams bytes directly into p.emu while pinning the visible
// viewport on a frozen snapshot until the matching end sequence arrives.
func (p *PaneVT) writeWithSyncLocked(data []byte) (syncCompleted bool) {
	if !p.syncActive && len(p.syncCarry) == 0 && !bytes.Contains(data, decPrivPrefix) {
		if tail := trailingIncompleteLen(data); tail > 0 {
			p.applyToEmuLocked(data[:len(data)-tail])
			p.syncCarry = append([]byte(nil), data[len(data)-tail:]...)
		} else {
			p.applyToEmuLocked(data)
		}
		return false
	}

	buf := data
	if len(p.syncCarry) > 0 {
		combined := make([]byte, len(p.syncCarry)+len(data))
		copy(combined, p.syncCarry)
		copy(combined[len(p.syncCarry):], data)
		buf = combined
		p.syncCarry = nil
	}

	segStart := 0
	i := 0
	for i < len(buf) {
		esc := bytes.IndexByte(buf[i:], 0x1b)
		if esc < 0 {
			break
		}
		seqStart := i + esc
		if seqStart+1 >= len(buf) {
			// Carry trailing ESC regardless of syncActive so split `\x1b | [?2026h` or `\x1b | [?2026l`
			// is never missed and emu.parser stays in ground state across Resize().
			if seqStart > segStart {
				p.applyToEmuLocked(buf[segStart:seqStart])
			}
			p.syncCarry = append([]byte(nil), buf[seqStart:]...)
			segStart = len(buf)
			break
		}
		if buf[seqStart+1] != '[' {
			i = seqStart + 2
			continue
		}
		if seqStart+2 >= len(buf) {
			if seqStart > segStart {
				p.applyToEmuLocked(buf[segStart:seqStart])
			}
			p.syncCarry = append([]byte(nil), buf[seqStart:]...)
			segStart = len(buf)
			break
		}

		// Scan CSI parameters/intermediates until final byte 0x40..0x7E.
		j := seqStart + 2
		for j < len(buf) && (buf[j] < 0x40 || buf[j] > 0x7e) {
			if j-seqStart > 48 {
				break
			}
			j++
		}
		if j >= len(buf) {
			// Incomplete CSI at chunk end: carry regardless of syncActive (bounded to 48 bytes).
			if j-seqStart <= 48 {
				if seqStart > segStart {
					p.applyToEmuLocked(buf[segStart:seqStart])
				}
				p.syncCarry = append([]byte(nil), buf[seqStart:]...)
				segStart = len(buf)
			}
			break
		}

		final := buf[j]
		params := buf[seqStart+2 : j]
		seqEnd := j + 1

		isSyncOn := false
		isSyncOff := false
		if (final == 'h' || final == 'l') && len(params) > 1 && params[0] == '?' {
			if decParamsContain(params[1:], 2026) {
				isSyncOn = final == 'h'
				isSyncOff = final == 'l'
			}
		} else if final == 'p' && len(params) == 1 && params[0] == '!' {
			// DECSTR soft reset clears synchronized output mode.
			if p.syncActive {
				isSyncOff = true
			}
		}

		if isSyncOn {
			if !p.syncActive {
				if seqStart > segStart {
					p.applyToEmuLocked(buf[segStart:seqStart])
				}
				p.freezeViewportLocked(true, false)
				p.syncActive = true
				p.syncSawClear = false
				p.syncAtomic.Store(true)
				p.applyToEmuLocked(buf[seqStart:seqEnd])
				segStart = seqEnd
			}
		} else if isSyncOff && p.syncActive {
			p.applyToEmuLocked(buf[segStart:seqEnd])
			if bytes.Contains(buf[seqEnd:], csiClear2J) {
				// Snapshot resync chunks (e.g. `2026l + 2J + altOff + full redraw`) clear right
				// after closing Mode 2026: keep the viewport frozen across the trailing clear.
				p.flushSyncLocked(false, false)
			} else {
				p.flushSyncLocked(true, true)
				if !p.freezeActive {
					syncCompleted = true
				}
			}
			segStart = seqEnd
		}

		i = seqEnd
	}

	if segStart < len(buf) {
		rem := buf[segStart:]
		if tail := trailingIncompleteUTF8Len(rem); tail > 0 {
			p.applyToEmuLocked(rem[:len(rem)-tail])
			p.syncCarry = append([]byte(nil), rem[len(rem)-tail:]...)
		} else {
			p.applyToEmuLocked(rem)
		}
	}
	return syncCompleted
}

func decParamsContain(rest []byte, target int) bool {
	for len(rest) > 0 {
		var tok []byte
		if semi := bytes.IndexByte(rest, ';'); semi >= 0 {
			tok = rest[:semi]
			rest = rest[semi+1:]
		} else {
			tok = rest
			rest = nil
		}
		if v, ok := parseASCIIUint(tok); ok && v == target {
			return true
		}
	}
	return false
}

// KeyboardState returns the active Kitty keyboard protocol flags and xterm modifyOtherKeys level (lock-free).
func (p *PaneVT) KeyboardState() (kittyFlags uint8, modifyOtherKeys uint8) {
	v := p.keyboardAtomic.Load()
	return uint8(v & 0xff), uint8((v >> 8) & 0xff)
}

func (p *PaneVT) syncKeyboardStateAtomicLocked() {
	packed := uint32(p.activeKittyFlagsLocked()) | (uint32(p.modifyOtherKeys) << 8)
	p.keyboardAtomic.Store(packed)
}

// InBandResizeEnabled reports whether the terminal application has enabled DEC private mode 2048
// (in-band window resize notifications, e.g. Neovim 0.10+).
func (p *PaneVT) InBandResizeEnabled() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.inBandResize
}

// ColorSchemeUpdatesEnabled reports whether the terminal application has enabled DEC private mode 2031
// (color preference / dark-light notifications via CSI ? 997 ; 1|2 n).
func (p *PaneVT) ColorSchemeUpdatesEnabled() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.colorSchemeUpdates
}

func (p *PaneVT) activeKittyStackPtr() *[]uint8 {
	if p.kittyInAlt {
		return &p.kittyAlt
	}
	return &p.kittyMain
}

func (p *PaneVT) activeKittyFlagsLocked() uint8 {
	st := *p.activeKittyStackPtr()
	if len(st) == 0 {
		return 0
	}
	return st[len(st)-1]
}

// scanKeyboardModesLocked scans incoming PTY bytes for Kitty keyboard CSI sequences
// (`CSI > flags u`, `CSI < count u`, `CSI = flags ; mode u`, `CSI ? u`),
// xterm `modifyOtherKeys` (`CSI > 4 ; level m`), and alt-screen toggles (`?1049h/l`, `?1047h/l`, `?47h/l`).
func (p *PaneVT) scanKeyboardModesLocked(data []byte) [][]byte {
	buf := data
	if len(p.csiCarry) > 0 {
		combined := make([]byte, len(p.csiCarry)+len(data))
		copy(combined, p.csiCarry)
		copy(combined[len(p.csiCarry):], data)
		buf = combined
		p.csiCarry = nil
	}

	var replies [][]byte
	i := 0
	for i < len(buf) {
		esc := bytes.IndexByte(buf[i:], 0x1b)
		if esc < 0 {
			break
		}
		i += esc
		if i+1 >= len(buf) {
			p.csiCarry = append([]byte(nil), buf[i:]...)
			break
		}
		if buf[i+1] != '[' {
			if buf[i+1] == 'c' {
				// RIS (ESC c) full reset — process in-order so mode enables following RIS
				// in the same write are preserved.
				p.colorSchemeUpdates = false
				p.inBandResize = false
				p.kittyInAlt = false
				p.kittyMain = nil
				p.kittyAlt = nil
				p.modifyOtherKeys = 0
				p.mouseTrackMode = 0
				p.mouseEncMode = 0
			}
			i += 2
			continue
		}
		// Scan CSI parameter + intermediate bytes until final byte 0x40..0x7E.
		j := i + 2
		for j < len(buf) && (buf[j] < 0x40 || buf[j] > 0x7e) {
			if j-i > 48 {
				break
			}
			j++
		}
		if j >= len(buf) {
			if len(buf)-i <= 48 {
				p.csiCarry = append([]byte(nil), buf[i:]...)
			}
			break
		}
		final := buf[j]
		params := buf[i+2 : j]
		i = j + 1

		switch final {
		case 'u':
			if rep := p.applyKittyCSILocked(params); rep != nil {
				replies = append(replies, rep)
			}
		case 'm':
			if len(params) >= 2 && params[0] == '>' && params[1] == '4' {
				rest := params[2:]
				if len(rest) == 0 {
					p.modifyOtherKeys = 0
				} else if rest[0] == ';' {
					if v, ok := parseASCIIUint(rest[1:]); ok && v >= 0 && v <= 2 {
						p.modifyOtherKeys = uint8(v)
					}
				}
			}
		case 'h', 'l':
			if len(params) > 1 && params[0] == '?' {
				rest := params[1:]
				for len(rest) > 0 {
					var tok []byte
					if semi := bytes.IndexByte(rest, ';'); semi >= 0 {
						tok = rest[:semi]
						rest = rest[semi+1:]
					} else {
						tok = rest
						rest = nil
					}
					if v, ok := parseASCIIUint(tok); ok {
						on := final == 'h'
						switch v {
						case 1049, 1047, 47:
							p.kittyInAlt = on
						case 2031:
							p.colorSchemeUpdates = on
						case 2048:
							p.inBandResize = on
						case 9:
							if on {
								p.mouseTrackMode = mouseTrackX10
							} else {
								p.mouseTrackMode = mouseTrackNone
							}
						case 1000:
							if on {
								p.mouseTrackMode = mouseTrackNormal
							} else {
								p.mouseTrackMode = mouseTrackNone
							}
						case 1002:
							if on {
								p.mouseTrackMode = mouseTrackButton
							} else {
								p.mouseTrackMode = mouseTrackNone
							}
						case 1003:
							if on {
								p.mouseTrackMode = mouseTrackAny
							} else {
								p.mouseTrackMode = mouseTrackNone
							}
						case 1005:
							if on {
								p.mouseEncMode = mouseEncUTF8
							} else if p.mouseEncMode == mouseEncUTF8 {
								p.mouseEncMode = mouseEncX10
							}
						case 1006:
							if on {
								p.mouseEncMode = mouseEncSGR
							} else if p.mouseEncMode == mouseEncSGR {
								p.mouseEncMode = mouseEncX10
							}
						case 1015:
							if on {
								p.mouseEncMode = mouseEncURXVT
							} else if p.mouseEncMode == mouseEncURXVT {
								p.mouseEncMode = mouseEncX10
							}
						case 1016:
							if on {
								p.mouseEncMode = mouseEncSGRPixel
							} else if p.mouseEncMode == mouseEncSGRPixel {
								p.mouseEncMode = mouseEncX10
							}
						}
					}
				}
			}
		case 'p':
			// DECSTR (CSI ! p) soft terminal reset emitted by herdr-core before replacement paints.
			if len(params) == 1 && params[0] == '!' {
				p.colorSchemeUpdates = false
				p.inBandResize = false
				p.kittyInAlt = false
				p.kittyMain = nil
				p.kittyAlt = nil
				p.modifyOtherKeys = 0
				p.mouseTrackMode = 0
				p.mouseEncMode = 0
			}
		}
	}
	p.syncKeyboardStateAtomicLocked()
	p.mouseAtomic.Store(uint32(p.mouseTrackMode) | (uint32(p.mouseEncMode) << 8))
	return replies
}

func parseASCIIUint(b []byte) (int, bool) {
	if len(b) == 0 || len(b) > 9 {
		return 0, false
	}
	n := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func (p *PaneVT) applyKittyCSILocked(params []byte) []byte {
	if len(params) == 1 && params[0] == '?' {
		return []byte(fmt.Sprintf("\x1b[?%du", p.activeKittyFlagsLocked()))
	}
	if len(params) == 0 {
		return nil
	}
	stack := p.activeKittyStackPtr()
	switch params[0] {
	case '>':
		flags := uint8(0)
		if rest := params[1:]; len(rest) > 0 {
			if v, ok := parseASCIIUint(rest); ok {
				flags = uint8(v & 0x1f)
			}
		}
		if len(*stack) >= 32 {
			*stack = (*stack)[1:]
		}
		*stack = append(*stack, flags)
	case '<':
		count := 1
		if rest := params[1:]; len(rest) > 0 {
			if v, ok := parseASCIIUint(rest); ok && v > 0 {
				count = v
			}
		}
		if count >= len(*stack) {
			*stack = (*stack)[:0]
		} else {
			*stack = (*stack)[:len(*stack)-count]
		}
	case '=':
		rest := params[1:]
		first := rest
		var second []byte
		if semi := bytes.IndexByte(rest, ';'); semi >= 0 {
			first = rest[:semi]
			second = rest[semi+1:]
		}
		flags := uint8(0)
		mode := 1
		if len(first) > 0 {
			if v, ok := parseASCIIUint(first); ok {
				flags = uint8(v & 0x1f)
			}
		}
		if len(second) > 0 {
			if v, ok := parseASCIIUint(second); ok {
				mode = v
			}
		}
		if len(*stack) == 0 {
			*stack = append(*stack, 0)
		}
		top := &(*stack)[len(*stack)-1]
		switch mode {
		case 1:
			*top = flags
		case 2:
			*top |= flags
		case 3:
			*top &^= flags
		}
	}
	return nil
}

var (
	win32On  = []byte("\x1b[?9001h")
	win32Off = []byte("\x1b[?9001l")
)

func stripWin32Input(data []byte) []byte {
	if !bytes.Contains(data, win32On) && !bytes.Contains(data, win32Off) {
		return data
	}
	out := bytes.ReplaceAll(data, win32On, nil)
	out = bytes.ReplaceAll(out, win32Off, nil)
	return out
}

// Resize resizes the emulator grid if dimensions changed.
func (p *PaneVT) Resize(cols, rows int) bool {
	return p.resize(cols, rows, false)
}

// ResizeWithFreeze atomically freezes the current viewport and resizes the emulator grid
// only if dimensions actually changed, preventing a late duplicate resize event from
// re-freezing an already-resized live pane.
func (p *PaneVT) ResizeWithFreeze(cols, rows int) bool {
	return p.resize(cols, rows, true)
}

func (p *PaneVT) resize(cols, rows int, freezeFirst bool) bool {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	emu := p.emu.Emulator
	if emu.Width() == cols && emu.Height() == rows {
		return false
	}
	p.lastResizeAt = p.now()
	p.pendingResizeCols = 0
	p.pendingResizeRows = 0
	p.pendingResizeUntil = time.Time{}
	if freezeFirst {
		p.freezeViewportLocked(false, true)
	}
	// End any open Mode 2026 block on resize without flushing incomplete syncCarry bytes
	// into emu.Write (keeping emu's parser in ground state before reflowResize runs).
	if p.syncActive {
		p.syncActive = false
		p.syncSawClear = false
		p.syncAtomic.Store(false)
	}
	if p.wt != nil {
		p.scrollOffset = p.wt.reflowResize(cols, rows, p.scrollOffset)
	} else {
		emu.Resize(cols, rows)
		if maxOff := p.sb.Len(); p.scrollOffset > maxOff {
			p.scrollOffset = maxOff
		}
	}
	p.contentGen++
	if p.freezeActive && p.freezeFromResize && !emu.IsAltScreen() {
		// Primary-screen reflow already updated the grid cleanly for (cols, rows): refresh the
		// frozen snapshot with the newly reflowed grid so the user sees instant 0ms reflow while
		// still keeping freezeFromResize armed against a follow-up prompt collapse (e.g. agy).
		liveRows := p.countLiveTextRowsLocked()
		collapseRowCap := max(8, emu.Height()/5)
		if !p.freezeCollapseHold && liveRows > 0 && !(p.freezeNonEmptyRows >= 10 && liveRows <= collapseRowCap && liveRows*5 <= p.freezeNonEmptyRows) {
			p.clearFreezeLocked()
			p.freezeViewportLocked(false, true)
			p.renderGen.Add(1)
		}
	} else if !p.freezeActive {
		p.renderGen.Add(1)
	}
	p.scrolled.Store(p.scrollOffset > 0 && !emu.IsAltScreen())
	return true
}

func (p *PaneVT) Size() (cols, rows int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	return emu.Width(), emu.Height()
}

func (p *PaneVT) IsAltScreen() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.emu.Emulator.IsAltScreen()
}

func (p *PaneVT) Cursor() (x, y int, visible bool, style xvt.CursorStyle) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.freezeActive && p.scrollOffset == 0 {
		return p.freezeCursorX, p.freezeCursorY, p.freezeCursorVisible, p.freezeCursorStyle
	}
	emu := p.emu.Emulator
	pos := emu.CursorPosition()
	st, _ := emu.CursorStyle()
	return pos.X, pos.Y, !emu.CursorHidden() && p.scrollOffset == 0, st
}

func (p *PaneVT) ScrollbackLen() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		return 0
	}
	return p.sb.Len()
}

func (p *PaneVT) TotalLines() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		return emu.Height()
	}
	return p.sb.Len() + emu.Height()
}

func (p *PaneVT) ScrollOffset() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.emu.Emulator.IsAltScreen() {
		return 0
	}
	return p.scrollOffset
}

// ScrollBy adjusts scrollback offset (+delta scrolls up into history, -delta scrolls toward bottom).
func (p *PaneVT) ScrollBy(delta int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		p.scrollOffset = 0
		p.scrolled.Store(false)
		return
	}
	p.scrollOffset += delta
	if p.scrollOffset < 0 {
		p.scrollOffset = 0
	}
	if maxOff := p.sb.Len(); p.scrollOffset > maxOff {
		p.scrollOffset = maxOff
	}
	p.scrolled.Store(p.scrollOffset > 0)
}

// ScrollToBottom resets scrollOffset to 0 and reports whether the viewport actually moved.
// Lock-free fast path when already at bottom (the common typing case).
func (p *PaneVT) ScrollToBottom() bool {
	if !p.scrolled.Load() {
		return false
	}
	p.mu.Lock()
	changed := p.scrollOffset != 0
	p.scrollOffset = 0
	p.scrolled.Store(false)
	p.mu.Unlock()
	return changed
}

// EnsureRowVisible adjusts scrollOffset so absRow (0 = oldest scrollback line) is visible.
func (p *PaneVT) EnsureRowVisible(absRow int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		p.scrollOffset = 0
		p.scrolled.Store(false)
		return
	}
	sbLen := p.sb.Len()
	h := emu.Height()
	if h <= 0 {
		return
	}
	topRow := sbLen - p.scrollOffset
	bottomRow := topRow + h - 1
	if absRow < topRow {
		p.scrollOffset = sbLen - absRow
	} else if absRow > bottomRow {
		p.scrollOffset = sbLen - (absRow - h + 1)
	}
	if p.scrollOffset < 0 {
		p.scrollOffset = 0
	}
	if p.scrollOffset > sbLen {
		p.scrollOffset = sbLen
	}
	p.scrolled.Store(p.scrollOffset > 0)
}

// Clear clears scrollback and resets scroll offset.
func (p *PaneVT) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.syncActive = false
	p.syncAtomic.Store(false)
	p.syncCarry = nil
	p.rep.reset()
	p.clearFreezeLocked()
	p.freezeCells = nil
	clearEmuScrollback(p.emu.Emulator)
	p.sb.Clear()
	if p.wt != nil {
		p.wt.clearAll()
	}
	p.scrollOffset = 0
	p.scrolled.Store(false)
	p.contentGen++
	p.renderGen.Add(1)
	p.searchCacheHits = nil
	p.searchCacheQuery = ""
}

// ViewportView exposes fast lock-free cell reads inside PaneVT.WithViewportRead.
type ViewportView struct {
	RenderGen        uint64
	ScrollbackLen    int
	ScrollOffset     int
	TotalLines       int
	TopAbsRow        int
	SelActive        bool
	SelR0, SelC0     int
	SelR1, SelC1     int
	GraphicsSnapshot *GraphicsSnapshot

	emu         *xvt.Emulator
	sb          *compactScrollback
	scratch     uv.Cell
	alt         bool
	sbLen       int
	scrollOff   int
	emuH        int
	frozen      bool
	freezeCols  int
	freezeRows  int
	freezeCells []uv.Cell
}

// CellAt returns the cell at visible viewport coordinate (vx, vy) without extra locking.
func (v *ViewportView) CellAt(vx, vy int) *uv.Cell {
	if v.frozen {
		if vx < 0 || vy < 0 || vx >= v.freezeCols || vy >= v.freezeRows {
			return nil
		}
		return &v.freezeCells[vy*v.freezeCols+vx]
	}
	if v.alt || v.scrollOff == 0 {
		return v.emu.CellAt(vx, vy)
	}
	absRow := v.sbLen - v.scrollOff + vy
	if absRow < 0 {
		return nil
	}
	if absRow < v.sbLen {
		return v.sb.CellAtInto(vx, absRow, &v.scratch)
	}
	sy := absRow - v.sbLen
	if sy >= 0 && sy < v.emuH {
		return v.emu.CellAt(vx, sy)
	}
	return nil
}

// WithViewportRead acquires a single read lock over PaneVT for the duration of fn,
// eliminating per-cell mutex contention during frame rendering.
func (p *PaneVT) WithViewportRead(fn func(v *ViewportView)) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	alt := emu.IsAltScreen()
	sbLen := 0
	scrollOff := 0
	if !alt {
		sbLen = p.sb.Len()
		scrollOff = p.scrollOffset
	}
	topAbs := 0
	if !alt {
		topAbs = sbLen - scrollOff
		if topAbs < 0 {
			topAbs = 0
		}
	}
	r0, c0, r1, c1 := p.SelStartRow, p.SelStartCol, p.SelEndRow, p.SelEndCol
	if p.SelActive && (r0 > r1 || (r0 == r1 && c0 > c1)) {
		r0, r1 = r1, r0
		c0, c1 = c1, c0
	}
	frozen := p.freezeActive && scrollOff == 0
	var gfxSnap *GraphicsSnapshot
	if frozen {
		gfxSnap = p.freezeGfxSnap
	} else if p.gfx != nil {
		gfxSnap = p.gfx.cachedSnap
	}
	v := ViewportView{
		RenderGen:        p.renderGen.Load(),
		ScrollbackLen:    sbLen,
		ScrollOffset:     scrollOff,
		TotalLines:       sbLen + emu.Height(),
		TopAbsRow:        topAbs,
		SelActive:        p.SelActive,
		SelR0:            r0,
		SelC0:            c0,
		SelR1:            r1,
		SelC1:            c1,
		GraphicsSnapshot: gfxSnap,
		emu:              emu,
		sb:               p.sb,
		alt:              alt,
		sbLen:            sbLen,
		scrollOff:        scrollOff,
		emuH:             emu.Height(),
		frozen:           frozen,
		freezeCols:       p.freezeCols,
		freezeRows:       p.freezeRows,
		freezeCells:      p.freezeCells,
	}
	fn(&v)
}

// SnapshotCell returns the cell at visible viewport coordinate (vx, vy), accounting for scrollOffset and freezeActive.
func (p *PaneVT) ViewportCellAt(vx, vy int) *uv.Cell {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.viewportCellLocked(vx, vy)
}

func (p *PaneVT) viewportCellLocked(vx, vy int) *uv.Cell {
	emu := p.emu.Emulator
	alt := emu.IsAltScreen()
	scrollOff := 0
	if !alt {
		scrollOff = p.scrollOffset
	}
	if p.freezeActive && scrollOff == 0 {
		if vx < 0 || vy < 0 || vx >= p.freezeCols || vy >= p.freezeRows {
			return nil
		}
		return &p.freezeCells[vy*p.freezeCols+vx]
	}
	if alt || scrollOff == 0 {
		return emu.CellAt(vx, vy)
	}
	sbLen := p.sb.Len()
	absRow := sbLen - scrollOff + vy
	return p.absCellLocked(absRow, vx)
}

func (p *PaneVT) absCellLocked(absRow, col int) *uv.Cell {
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		if absRow < 0 || absRow >= emu.Height() {
			return nil
		}
		return emu.CellAt(col, absRow)
	}
	sbLen := p.sb.Len()
	if absRow < 0 {
		return nil
	}
	if absRow < sbLen {
		return p.sb.CellAt(col, absRow)
	}
	sy := absRow - sbLen
	if sy >= 0 && sy < emu.Height() {
		return emu.CellAt(col, sy)
	}
	return nil
}

func (p *PaneVT) absCellIntoLocked(absRow, col int, scratch *uv.Cell) *uv.Cell {
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		if absRow < 0 || absRow >= emu.Height() {
			return nil
		}
		return emu.CellAt(col, absRow)
	}
	sbLen := p.sb.Len()
	if absRow < 0 {
		return nil
	}
	if absRow < sbLen {
		return p.sb.CellAtInto(col, absRow, scratch)
	}
	sy := absRow - sbLen
	if sy >= 0 && sy < emu.Height() {
		return emu.CellAt(col, sy)
	}
	return nil
}

// ViewportTopAbsRow returns the absolute row index currently displayed at viewport y=0.
func (p *PaneVT) ViewportTopAbsRow() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		return 0
	}
	top := p.sb.Len() - p.scrollOffset
	if top < 0 {
		return 0
	}
	return top
}

// LineText returns the plain text of absolute row absRow (trailing spaces trimmed).
func (p *PaneVT) LineText(absRow int) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lineTextLocked(absRow)
}

// LiveScreenSnapshot returns the live emulator screen lines (trailing spaces trimmed),
// cursor coordinates, cursor visibility, and alt-screen flag, unaffected by scrollOffset.
func (p *PaneVT) LiveScreenSnapshot() (lines []string, cursorX, cursorY int, cursorVisible, altScreen bool) {
	if p == nil {
		return nil, 0, 0, false, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed || p.emu == nil || p.emu.Emulator == nil {
		return nil, 0, 0, false, false
	}
	emu := p.emu.Emulator
	w, h := emu.Width(), emu.Height()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, false, emu.IsAltScreen()
	}
	pos := emu.CursorPosition()
	lines = make([]string, h)
	var sb strings.Builder
	for y := 0; y < h; y++ {
		sb.Reset()
		for x := 0; x < w; x++ {
			c := emu.CellAt(x, y)
			if c == nil || c.Width == 0 {
				if c == nil {
					sb.WriteByte(' ')
				}
				continue
			}
			if c.Content == "" || IsKittyPlaceholder(c.Content) {
				sb.WriteByte(' ')
			} else {
				sb.WriteString(c.Content)
			}
		}
		lines[y] = strings.TrimRight(sb.String(), " ")
	}
	return lines, pos.X, pos.Y, !emu.CursorHidden(), emu.IsAltScreen()
}

// TailLines returns up to maxLines most recent non-empty trimmed lines from the live screen
// (and recent scrollback if needed) in chronological order, for zero-latency Agent Peek previews.
func (p *PaneVT) TailLines(maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	total := emu.Height()
	if !emu.IsAltScreen() {
		total += p.sb.Len()
	}
	if total <= 0 {
		return nil
	}
	minRow := total - 80
	if minRow < 0 {
		minRow = 0
	}
	rev := make([]string, 0, maxLines)
	for r := total - 1; r >= minRow && len(rev) < maxLines; r-- {
		line := strings.TrimSpace(p.lineTextLocked(r))
		if line == "" {
			continue
		}
		rev = append(rev, line)
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func (p *PaneVT) lineTextLocked(absRow int) string {
	w := p.emu.Emulator.Width()
	var sb strings.Builder
	var scratch uv.Cell
	for x := 0; x < w; x++ {
		c := p.absCellIntoLocked(absRow, x, &scratch)
		if c == nil || c.Width == 0 {
			if c == nil {
				sb.WriteByte(' ')
			}
			continue
		}
		if c.Content == "" || IsKittyPlaceholder(c.Content) {
			sb.WriteByte(' ')
		} else {
			sb.WriteString(c.Content)
		}
	}
	return strings.TrimRight(sb.String(), " ")
}

// DumpPlainText exports the entire scrollback + active screen as plain text (for $EDITOR scrollback).
func (p *PaneVT) DumpPlainText() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	emu := p.emu.Emulator
	total := emu.Height()
	if !emu.IsAltScreen() {
		total += p.sb.Len()
	}
	lines := make([]string, total)
	for r := 0; r < total; r++ {
		lines[r] = p.lineTextLocked(r)
	}
	// Trim trailing empty lines.
	end := len(lines)
	for end > 0 && lines[end-1] == "" {
		end--
	}
	return strings.Join(lines[:end], "\n") + "\n"
}

// ExtractSelection extracts text between (r0, c0) and (r1, c1) in absolute coordinates.
func (p *PaneVT) ExtractSelection(r0, c0, r1, c1 int, lineMode bool) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, r1 = r1, r0
		c0, c1 = c1, c0
	}
	w := p.emu.Emulator.Width()
	var out []string
	for r := r0; r <= r1; r++ {
		startCol := 0
		endCol := w - 1
		if !lineMode {
			if r == r0 {
				startCol = c0
			}
			if r == r1 {
				endCol = c1
			}
		}
		if startCol < 0 {
			startCol = 0
		}
		if endCol >= w {
			endCol = w - 1
		}
		var line strings.Builder
		for x := startCol; x <= endCol; x++ {
			c := p.absCellLocked(r, x)
			if c == nil {
				line.WriteByte(' ')
				continue
			}
			if c.Width == 0 {
				continue
			}
			if c.Content == "" || IsKittyPlaceholder(c.Content) {
				line.WriteByte(' ')
			} else {
				line.WriteString(c.Content)
			}
		}
		out = append(out, strings.TrimRight(line.String(), " "))
	}
	return strings.Join(out, "\n")
}

// Search finds the next occurrence of query (case-insensitive) starting from (startRow, startCol)
// in cell-column coordinates (safe with wide runes and single-row wrapping).
func (p *PaneVT) Search(query string, startRow, startCol int, forward bool) (row, col int, ok bool) {
	return p.SearchFrom(query, startRow, startCol, forward, false)
}

// SetSelection updates the active mouse drag selection.
func (p *PaneVT) SetSelection(startRow, startCol, endRow, endCol int) {
	p.mu.Lock()
	p.SelActive = true
	p.SelStartRow = startRow
	p.SelStartCol = startCol
	p.SelEndRow = endRow
	p.SelEndCol = endCol
	p.selActive.Store(true)
	p.mu.Unlock()
}

// ClearSelection clears any active mouse drag selection and reports whether one was active.
// Lock-free fast path when no selection is active (the common typing case).
func (p *PaneVT) ClearSelection() bool {
	if !p.selActive.Load() {
		return false
	}
	p.mu.Lock()
	changed := p.SelActive
	p.SelActive = false
	p.selActive.Store(false)
	p.mu.Unlock()
	return changed
}

// SelectionBounds returns normalized selection bounds if active.
func (p *PaneVT) SelectionBounds() (active bool, r0, c0, r1, c1 int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.SelActive {
		return false, 0, 0, 0, 0
	}
	r0, c0, r1, c1 = p.SelStartRow, p.SelStartCol, p.SelEndRow, p.SelEndCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, r1 = r1, r0
		c0, c1 = c1, c0
	}
	return true, r0, c0, r1, c1
}

// EncodeKey translates a tcell.EventKey into terminal wire bytes using default legacy/extended encoding.
func EncodeKey(ev *tcell.EventKey) []byte {
	return EncodeKeyWithMode(ev, 0, 0)
}

// EncodeKeyWithMode translates a tcell.EventKey into terminal wire bytes honoring the
// focused pane's active Kitty keyboard protocol flags and xterm modifyOtherKeys mode.
func EncodeKeyWithMode(ev *tcell.EventKey, kittyFlags, modifyOtherKeys uint8) []byte {
	if ev == nil {
		return nil
	}
	mod := ev.Modifiers()
	alt := mod&tcell.ModAlt != 0
	ctrl := mod&tcell.ModCtrl != 0
	shift := mod&tcell.ModShift != 0
	kittyDisambiguate := kittyFlags&1 != 0
	kittyAll := kittyFlags&8 != 0

	csiMod := func() int {
		m := 1
		if shift {
			m += 1
		}
		if alt {
			m += 2
		}
		if ctrl {
			m += 4
		}
		return m
	}

	encodeCSIu := func(codepoint int, m int) []byte {
		if m <= 1 {
			return []byte(fmt.Sprintf("\x1b[%du", codepoint))
		}
		return []byte(fmt.Sprintf("\x1b[%d;%du", codepoint, m))
	}

	prefixAlt := func(b []byte) []byte {
		if !alt || len(b) == 0 {
			return b
		}
		return append([]byte{0x1b}, b...)
	}

	switch ev.Key() {
	case tcell.KeyEnter:
		m := csiMod()
		if m > 1 {
			if kittyFlags > 0 {
				return encodeCSIu(13, m)
			}
			if shift || ctrl {
				return []byte(fmt.Sprintf("\x1b[27;%d;13~", m))
			}
			return prefixAlt([]byte{'\r'})
		}
		if kittyAll {
			return encodeCSIu(13, 1)
		}
		return []byte{'\r'}
	case tcell.KeyTab:
		m := csiMod()
		if m > 1 {
			if kittyFlags > 0 {
				return encodeCSIu(9, m)
			}
			if shift {
				return []byte("\x1b[Z")
			}
			if ctrl || modifyOtherKeys > 0 {
				return []byte(fmt.Sprintf("\x1b[27;%d;9~", m))
			}
			return prefixAlt([]byte{'\t'})
		}
		if kittyAll {
			return encodeCSIu(9, 1)
		}
		return []byte{'\t'}
	case tcell.KeyBacktab:
		if kittyFlags > 0 {
			m := csiMod()
			if m <= 1 {
				m = 2 // Shift
			}
			return encodeCSIu(9, m)
		}
		return []byte("\x1b[Z")
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		m := csiMod()
		if m > 1 && kittyFlags > 0 {
			return encodeCSIu(127, m)
		}
		if m == 1 && kittyAll {
			return encodeCSIu(127, 1)
		}
		if ctrl {
			return prefixAlt([]byte{0x08})
		}
		return prefixAlt([]byte{0x7f})
	case tcell.KeyEscape:
		if kittyDisambiguate || kittyAll {
			return encodeCSIu(27, csiMod())
		}
		return []byte{0x1b}
	case tcell.KeyUp:
		return encodeArrow('A', csiMod())
	case tcell.KeyDown:
		return encodeArrow('B', csiMod())
	case tcell.KeyRight:
		return encodeArrow('C', csiMod())
	case tcell.KeyLeft:
		return encodeArrow('D', csiMod())
	case tcell.KeyHome:
		return encodeArrow('H', csiMod())
	case tcell.KeyEnd:
		return encodeArrow('F', csiMod())
	case tcell.KeyInsert:
		return encodeTilde(2, csiMod())
	case tcell.KeyDelete:
		return encodeTilde(3, csiMod())
	case tcell.KeyPgUp:
		return encodeTilde(5, csiMod())
	case tcell.KeyPgDn:
		return encodeTilde(6, csiMod())
	case tcell.KeyF1:
		return encodeSS3OrCSI('P', csiMod())
	case tcell.KeyF2:
		return encodeSS3OrCSI('Q', csiMod())
	case tcell.KeyF3:
		return encodeSS3OrCSI('R', csiMod())
	case tcell.KeyF4:
		return encodeSS3OrCSI('S', csiMod())
	case tcell.KeyF5:
		return encodeTilde(15, csiMod())
	case tcell.KeyF6:
		return encodeTilde(17, csiMod())
	case tcell.KeyF7:
		return encodeTilde(18, csiMod())
	case tcell.KeyF8:
		return encodeTilde(19, csiMod())
	case tcell.KeyF9:
		return encodeTilde(20, csiMod())
	case tcell.KeyF10:
		return encodeTilde(21, csiMod())
	case tcell.KeyF11:
		return encodeTilde(23, csiMod())
	case tcell.KeyF12:
		return encodeTilde(24, csiMod())
	case tcell.KeyRune:
		r := ev.Rune()
		if kittyDisambiguate && (ctrl || alt) {
			cp := int(r)
			if r >= 'A' && r <= 'Z' {
				cp = int(r - 'A' + 'a')
			}
			return encodeCSIu(cp, csiMod())
		}
		if ctrl {
			if b, ok := ctrlByte(r); ok {
				return prefixAlt([]byte{b})
			}
		}
		return prefixAlt([]byte(string(r)))
	default:
		// Handle tcell.KeyCtrlSpace (64 -> 0x00) .. KeyCtrlUnderscore (95 -> 0x1f).
		k := ev.Key()
		if k >= tcell.KeyCtrlSpace && k <= tcell.KeyCtrlUnderscore {
			if kittyDisambiguate {
				var cp int
				switch {
				case k == tcell.KeyCtrlSpace:
					cp = 32
				case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
					cp = int('a' + (k - tcell.KeyCtrlA))
				case k == tcell.KeyCtrlLeftSq:
					cp = '['
				case k == tcell.KeyCtrlBackslash:
					cp = '\\'
				case k == tcell.KeyCtrlRightSq:
					cp = ']'
				case k == tcell.KeyCtrlCarat:
					cp = '^'
				case k == tcell.KeyCtrlUnderscore:
					cp = '_'
				}
				if cp != 0 {
					m := csiMod()
					if m <= 1 {
						m = 5 // Ctrl
					}
					return encodeCSIu(cp, m)
				}
			}
			return prefixAlt([]byte{byte(k - tcell.KeyCtrlSpace)})
		}
	}
	return nil
}

func ctrlByte(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	case r == ' ' || r == '@':
		return 0x00, true
	case r == '[':
		return 0x1b, true
	case r == '\\':
		return 0x1c, true
	case r == ']':
		return 0x1d, true
	case r == '^':
		return 0x1e, true
	case r == '_':
		return 0x1f, true
	}
	return 0, false
}

func encodeArrow(final byte, mod int) []byte {
	if mod <= 1 {
		return []byte{0x1b, '[', final}
	}
	return []byte("\x1b[1;" + smallInt(mod) + string(final))
}

func encodeSS3OrCSI(final byte, mod int) []byte {
	if mod <= 1 {
		return []byte{0x1b, 'O', final}
	}
	return []byte("\x1b[1;" + smallInt(mod) + string(final))
}

func encodeTilde(code, mod int) []byte {
	if mod <= 1 {
		return []byte("\x1b[" + smallInt(code) + "~")
	}
	return []byte("\x1b[" + smallInt(code) + ";" + smallInt(mod) + "~")
}

func smallInt(n int) string {
	return strconv.Itoa(n)
}

const (
	mouseTrackNone   uint8 = iota
	mouseTrackX10          // DEC mode 9 (press-only, no release/motion/modifiers)
	mouseTrackNormal       // DEC mode 1000 (press, release, wheel)
	mouseTrackButton       // DEC mode 1002 (press, release, wheel, drag motion)
	mouseTrackAny          // DEC mode 1003 (press, release, wheel, drag & hover motion)
)

const (
	mouseEncX10      uint8 = iota // default legacy X10/normal encoding (cells <= 222)
	mouseEncUTF8                  // DEC mode 1005 (UTF-8 extended coords, cells <= 2015)
	mouseEncSGR                   // DEC mode 1006 (1-based cell coords)
	mouseEncURXVT                 // DEC mode 1015 (decimal coords)
	mouseEncSGRPixel              // DEC mode 1016 (pixel coords)
)

// MouseTrackingEnabled reports whether the pane app has enabled xterm mouse tracking (9/1000/1002/1003).
func (p *PaneVT) MouseTrackingEnabled() bool {
	return uint8(p.mouseAtomic.Load()&0xff) != mouseTrackNone
}

// MouseAnyMotionEnabled reports whether the pane app has enabled DEC mode 1003 hover motion tracking.
func (p *PaneVT) MouseAnyMotionEnabled() bool {
	return uint8(p.mouseAtomic.Load()&0xff) == mouseTrackAny
}

// EncodeMouseEvent encodes a pane-local mouse event (0-based col, row) according to the app's
// active DEC mouse tracking (9/1000/1002/1003) and encoding (1016 SGR-Pixels, 1006 SGR cells,
// 1015 URXVT, 1005 UTF-8, or legacy X10) modes. Returns nil if the app has not subscribed to
// this event type. btn uses xterm codes: 0=left, 1=middle, 2=right, 3=none(hover), 64..67=wheel.
func (p *PaneVT) EncodeMouseEvent(btn int, release, motion bool, mods tcell.ModMask, col, row int, cellPxW, cellPxH uint32) []byte {
	packed := p.mouseAtomic.Load()
	track := uint8(packed & 0xff)
	enc := uint8((packed >> 8) & 0xff)
	if track == mouseTrackNone {
		return nil
	}
	if track == mouseTrackX10 {
		// X10 mode 9 reports primary/middle/right presses only (no release, motion, wheel, or modifiers).
		if release || motion || btn < 0 || btn > 2 {
			return nil
		}
	}
	if motion {
		if btn == 3 {
			if track != mouseTrackAny {
				return nil
			}
		} else if track != mouseTrackButton && track != mouseTrackAny {
			return nil
		}
	}
	if col < 0 {
		col = 0
	}
	if row < 0 {
		row = 0
	}

	cb := btn
	if motion {
		cb |= 32
	}
	if track != mouseTrackX10 {
		if mods&tcell.ModShift != 0 {
			cb |= 4
		}
		if mods&tcell.ModAlt != 0 {
			cb |= 8
		}
		if mods&tcell.ModCtrl != 0 {
			cb |= 16
		}
	}

	switch enc {
	case mouseEncSGRPixel:
		if cellPxW == 0 {
			cellPxW = defaultCellPxW
		}
		if cellPxH == 0 {
			cellPxH = defaultCellPxH
		}
		cw := int(min(cellPxW, 4096))
		ch := int(min(cellPxH, 4096))
		px := col*cw + cw/2
		py := row*ch + ch/2
		if px < 1 {
			px = 1
		}
		if py < 1 {
			py = 1
		}
		suffix := byte('M')
		if release {
			suffix = 'm'
		}
		return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", cb, px, py, suffix))

	case mouseEncSGR:
		suffix := byte('M')
		if release {
			suffix = 'm'
		}
		return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", cb, col+1, row+1, suffix))

	case mouseEncURXVT:
		if release {
			cb = (cb &^ 3) | 3
		}
		return []byte(fmt.Sprintf("\x1b[%d;%d;%dM", 32+cb, col+1, row+1))

	case mouseEncUTF8:
		// UTF-8 mode 1005 encodes 32+cb, 33+col, 33+row as <=2-byte UTF-8 code points
		// (max code point U+07FF = 2047 -> 0-based col/row <= 2014).
		if col > 2014 || row > 2014 {
			return nil
		}
		if release {
			cb = (cb &^ 3) | 3
		}
		buf := make([]byte, 0, 12)
		buf = append(buf, 0x1b, '[', 'M')
		buf = utf8.AppendRune(buf, rune(32+(cb&0x7f)))
		buf = utf8.AppendRune(buf, rune(33+col))
		buf = utf8.AppendRune(buf, rune(33+row))
		return buf

	default:
		// Legacy X10/normal encoding (only valid up to cell 222).
		if col > 222 || row > 222 {
			return nil
		}
		if release {
			cb = (cb &^ 3) | 3
		}
		return []byte{0x1b, '[', 'M', byte((32 + (cb & 0x7f)) & 0xff), byte((33 + col) & 0xff), byte((33 + row) & 0xff)}
	}
}
