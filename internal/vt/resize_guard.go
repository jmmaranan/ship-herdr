package vt

import (
	"strings"
	"time"
	"unicode"

	xvt "charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// Maximum time after a post-resize clear during which a non-anchor-matched dense redraw
	// is treated as an immediate full-history re-emission (e.g. an app re-wrapping its entire
	// transcript in a different visual layout right after CSI 2J + 3J).
	postResizeFullRedrawBurst = 350 * time.Millisecond
	maxOverlapCheckLines      = 128
	maxOverlapScanTail        = 256
)

// resizeSBGuard protects reflowed scrollback across destructive post-SIGWINCH clears
// (`CSI 3 J` and full-screen `CUP home + CSI 0 J`) emitted by primary-screen TUIs:
//   - If the app only redraws a clipped viewport or prompt (e.g. kiro-cli / crossterm /
//     reedline / ratatui), the preserved pre-clear reflowed history stays live in wt.sb
//     with any overlapping tail rows deduplicated cleanly.
//   - If the app re-emits its full history (e.g. agy / full-history Ink), the preserved
//     prefix at the front of wt.sb is dropped so zero duplicate lines remain.
//   - Outside postResizeWindow, explicit user clears (`clear` / `CSI 3 J`) clear wt.sb to 0.
type resizeSBGuard struct {
	armedAt           time.Time
	clearAt           time.Time
	preservedCount    int
	preClearSB        int
	preClearScreen    int
	unClearedScreen   int
	origTotal         int
	newSBPushed       int
	tailMatched       bool
	resolved          bool
	lastCheckSBPushed int
	lastCheckHasScr   bool
	nonMatchChecks    uint8
	sawED3            bool
	capturedByED2     bool
	ed2CapturedRows   int
	ed2PendingDrain   int
	pendingED2PreRows int
	headAnchors       [2]string
	headAnchorCount   int
}

func (wt *wrapTracker) now() time.Time {
	if wt != nil && wt.nowFn != nil {
		return wt.nowFn()
	}
	return time.Now()
}

func (wt *wrapTracker) armPostResizeGuard() {
	if wt == nil || wt.inAlt || wt.inReplacementPaint {
		return
	}
	wt.rguard = resizeSBGuard{
		armedAt: wt.now(),
	}
}

func (wt *wrapTracker) clearPostResizeGuard() {
	if wt == nil {
		return
	}
	wt.rguard = resizeSBGuard{}
}

func (wt *wrapTracker) isPostResizeActive() bool {
	if wt == nil || wt.inAlt || wt.inReplacementPaint || wt.rguard.armedAt.IsZero() {
		return false
	}
	if wt.now().Sub(wt.rguard.armedAt) <= postResizeWindow {
		return true
	}
	wt.rguard = resizeSBGuard{}
	return false
}

func (wt *wrapTracker) dropSBFront(n int) int {
	if wt == nil || n <= 0 {
		return 0
	}
	dropped := wt.sb.DropFront(n)
	if dropped <= 0 {
		return 0
	}
	if dropped >= len(wt.sbWrapped) {
		wt.sbWrapped = wt.sbWrapped[:0]
	} else {
		wt.sbWrapped = wt.sbWrapped[dropped:]
	}
	return dropped
}

func (wt *wrapTracker) truncateSBTail(keep int) int {
	if wt == nil {
		return 0
	}
	dropped := wt.sb.TruncateTail(keep)
	if dropped <= 0 {
		return 0
	}
	if keep <= 0 {
		wt.sbWrapped = wt.sbWrapped[:0]
	} else if keep < len(wt.sbWrapped) {
		wt.sbWrapped = wt.sbWrapped[:keep]
	}
	return dropped
}

func (wt *wrapTracker) deleteSBRange(start, n int) int {
	if wt == nil || n <= 0 {
		return 0
	}
	deleted := wt.sb.DeleteRange(start, n)
	if deleted <= 0 {
		return 0
	}
	if start >= 0 && start < len(wt.sbWrapped) {
		end := min(len(wt.sbWrapped), start+deleted)
		copy(wt.sbWrapped[start:], wt.sbWrapped[end:])
		wt.sbWrapped = wt.sbWrapped[:len(wt.sbWrapped)-(end-start)]
	}
	return deleted
}

// drainEmuScrollback transfers charm.land/cvt's staging scrollback rows into wt.sb,
// keeping resizeSBGuard's preserved-prefix accounting accurate across ring evictions and
// `3J + 2J` orderings.
func (wt *wrapTracker) drainEmuScrollback() int {
	if wt == nil || wt.emu == nil {
		return 0
	}
	n := wt.emu.ScrollbackLen()
	if n <= 0 {
		return 0
	}
	beforeLen := wt.sb.Len()
	wt.sb.PushUVLines(wt.emu.Scrollback().Lines())
	clearEmuScrollback(wt.emu)
	wt.seenSBLen = 0

	g := &wt.rguard
	if g.armedAt.IsZero() {
		return n
	}

	// Account for rows pushed by a preceding post-resize ED 2 before ED 3.
	if g.ed2PendingDrain > 0 {
		if n <= g.ed2PendingDrain {
			g.ed2PendingDrain -= n
		} else {
			// Additional lines scrolled after ED 2 without an intervening ED 3:
			// this ED 2 was not immediately followed by ED 3.
			g.ed2PendingDrain = 0
			g.capturedByED2 = false
			g.ed2CapturedRows = 0
		}
		if g.preservedCount == 0 {
			return n
		}
	} else if g.capturedByED2 && g.preservedCount == 0 {
		// Normal scrolling occurred after ED 2 with no ED 3.
		g.capturedByED2 = false
		g.ed2CapturedRows = 0
	}

	if g.preservedCount <= 0 && g.pendingED2PreRows <= 0 {
		return n
	}

	// Rows pushed by an ED 2 immediately following a post-resize ED 3 (`3J + 2J`)
	// are pre-resize visible rows and belong to the preserved prefix.
	preRows := 0
	if g.pendingED2PreRows > 0 {
		preRows = min(n, g.pendingED2PreRows)
		g.pendingED2PreRows -= preRows
		evictedPre := 0
		if total := beforeLen + preRows; total > wt.maxSB {
			evictedPre = total - wt.maxSB
		}
		g.preservedCount = min(wt.maxSB, g.preservedCount+preRows-evictedPre)
		if g.preservedCount < 0 {
			g.preservedCount = 0
		}
		g.preClearScreen = min(g.preservedCount, g.preClearScreen+preRows)
		g.preClearSB = max(0, g.preservedCount-g.preClearScreen)
		g.unClearedScreen = 0
		g.origTotal = g.preservedCount
		beforeLen = min(wt.maxSB, beforeLen+preRows)
		if g.headAnchorCount == 0 {
			wt.captureHeadAnchors()
		}
	}

	postRows := n - preRows
	if postRows > 0 {
		evicted := 0
		if total := beforeLen + postRows; total > wt.maxSB {
			evicted = total - wt.maxSB
		}
		if evicted > 0 {
			g.preservedCount -= evicted
			if g.preservedCount < 0 {
				g.preservedCount = 0
			}
		}
		g.newSBPushed += postRows
	}
	return n
}

func (wt *wrapTracker) captureHeadAnchors() {
	g := &wt.rguard
	g.headAnchorCount = 0
	g.headAnchors = [2]string{}
	limit := min(wt.sb.Len(), min(g.preservedCount, 24))
	for i := 0; i < limit && g.headAnchorCount < len(g.headAnchors); i++ {
		txt := compactLineText(wt.sb.Line(i))
		if !isSignificantAnchorLine(txt) {
			continue
		}
		if g.headAnchorCount > 0 && g.headAnchors[0] == txt {
			continue
		}
		g.headAnchors[g.headAnchorCount] = txt
		g.headAnchorCount++
	}
}

func (wt *wrapTracker) onPostResizeED2(pushed int) {
	if !wt.isPostResizeActive() {
		return
	}
	// Drain any pending scrollback into wt.sb before cvt's ClearWithScrollback appends.
	wt.drainEmuScrollback()
	g := &wt.rguard
	if (g.preservedCount > 0 || g.sawED3) && g.preClearScreen == 0 && g.newSBPushed == 0 {
		// Reversed order (`CSI 3 J` followed immediately by `CSI 2 J`): the visible rows
		// ED 2 is about to push are the pre-resize screen rows, not new redraw output.
		g.pendingED2PreRows += pushed
		return
	}
	g.capturedByED2 = true
	g.ed2CapturedRows = pushed
	g.ed2PendingDrain = pushed
}

// onPostResizeED3 handles `CSI 3 J` within postResizeWindow on the primary screen.
// Returns true if scrollback was preserved instead of discarded.
func (wt *wrapTracker) onPostResizeED3() bool {
	if !wt.isPostResizeActive() {
		return false
	}
	// Drain any rows just pushed by an immediately preceding ED 2 into wt.sb.
	wt.drainEmuScrollback()

	g := &wt.rguard
	now := wt.now()
	if g.preservedCount > 0 {
		// Second ED 3 within the same post-resize window (e.g. agy's debounced full
		// re-wrap after an earlier collapse): drop any intermediate post-collapse rows
		// while keeping the original pre-resize history intact at [0..preservedCount).
		wt.truncateSBTail(g.preservedCount)
		g.clearAt = now
		g.newSBPushed = 0
		g.tailMatched = false
		g.resolved = false
		g.lastCheckSBPushed = 0
		g.lastCheckHasScr = false
		g.nonMatchChecks = 0
		g.capturedByED2 = false
		g.ed2CapturedRows = 0
		g.ed2PendingDrain = 0
		g.pendingED2PreRows = 0
		return true
	}

	total := wt.sb.Len()
	if total == 0 {
		// Nothing in scrollback yet (e.g. `3J` before `2J` on a short session whose
		// history was pulled onto the visible screen); keep guard armed for an
		// immediately following `2J` or `0J`.
		g.sawED3 = true
		g.clearAt = now
		return true
	}

	g.sawED3 = true
	g.preservedCount = total
	if g.capturedByED2 {
		g.preClearScreen = min(g.ed2CapturedRows, total)
		g.preClearSB = total - g.preClearScreen
		g.unClearedScreen = 0
		g.origTotal = total
	} else {
		g.preClearSB = total
		g.preClearScreen = 0
		liveScr := wt.countLiveNonEmptyScreenRows()
		g.unClearedScreen = liveScr
		g.origTotal = total + liveScr
	}
	g.clearAt = now
	g.newSBPushed = 0
	g.tailMatched = false
	g.resolved = false
	g.lastCheckSBPushed = 0
	g.lastCheckHasScr = false
	g.nonMatchChecks = 0
	g.capturedByED2 = false
	g.ed2CapturedRows = 0
	g.ed2PendingDrain = 0
	g.pendingED2PreRows = 0
	wt.captureHeadAnchors()
	return true
}

// onPostResizeED0 handles full-screen `CSI 0 J` (from top-left or with all rows above the
// cursor blank, e.g. crossterm `MoveTo(0,0) + Clear(FromCursorDown)` or `CSI N A` reaching
// row 0) inside postResizeWindow by preserving non-empty screen rows into wt.sb before cvt
// erases them in place. Mid-screen `ED 0` with non-empty rows above cy is left untouched so
// normal shell prompt redraws (`bash`/`zsh`/`fish`) never push prompt rows out of order.
func (wt *wrapTracker) onPostResizeED0(cx, cy int) {
	if !wt.isPostResizeActive() {
		return
	}
	emu := wt.emu
	w, h := emu.Width(), emu.Height()
	if w <= 0 || h <= 0 || cy < 0 || cy >= h {
		return
	}
	if !wt.cellsAboveAndLeftEmpty(cx, cy) {
		return
	}

	wt.drainEmuScrollback()

	// Collect non-empty rows in [cy..h-1] that cvt is about to wipe.
	nonEmptyCount := 0
	for y := cy; y < h; y++ {
		if !isEmuRowEmpty(emu, w, y) {
			nonEmptyCount++
		}
	}

	g := &wt.rguard
	now := wt.now()

	if g.preservedCount > 0 {
		if g.preClearScreen == 0 && g.newSBPushed == 0 && nonEmptyCount > 0 {
			// `CSI 3 J` immediately followed by `CUP home + CSI 0 J`: capture the
			// pre-resize visible rows into the preserved prefix.
			pushed := wt.pushScreenRowsToSB(cy, h)
			evicted := 0
			if total := g.preservedCount + pushed; total > wt.maxSB {
				evicted = total - wt.maxSB
			}
			g.preservedCount = min(wt.maxSB, g.preservedCount+pushed-evicted)
			g.preClearScreen = min(g.preservedCount, pushed)
			g.preClearSB = max(0, g.preservedCount-g.preClearScreen)
			g.unClearedScreen = 0
			g.origTotal = g.preservedCount
			g.clearAt = now
			g.tailMatched = false
			g.resolved = false
			g.lastCheckSBPushed = 0
			g.lastCheckHasScr = false
			g.nonMatchChecks = 0
			if g.headAnchorCount == 0 {
				wt.captureHeadAnchors()
			}
			return
		}
		// Subsequent full-screen ED 0 within the same post-resize window (e.g. second
		// redraw pass): drop intermediate rows and keep original preserved history.
		wt.truncateSBTail(g.preservedCount)
		g.clearAt = now
		g.newSBPushed = 0
		g.tailMatched = false
		g.resolved = false
		g.lastCheckSBPushed = 0
		g.lastCheckHasScr = false
		g.nonMatchChecks = 0
		return
	}

	if nonEmptyCount == 0 && wt.sb.Len() == 0 {
		return
	}

	preSB := wt.sb.Len()
	pushed := 0
	if nonEmptyCount > 0 {
		pushed = wt.pushScreenRowsToSB(cy, h)
	}
	total := wt.sb.Len()
	if total == 0 {
		return
	}
	g.preservedCount = total
	g.preClearScreen = min(pushed, total)
	g.preClearSB = total - g.preClearScreen
	if preSB < g.preClearSB {
		g.preClearSB = preSB
	}
	g.origTotal = total
	g.clearAt = now
	g.newSBPushed = 0
	g.tailMatched = false
	g.resolved = false
	g.lastCheckSBPushed = 0
	g.lastCheckHasScr = false
	g.nonMatchChecks = 0
	g.capturedByED2 = false
	g.ed2CapturedRows = 0
	g.ed2PendingDrain = 0
	g.pendingED2PreRows = 0
	wt.captureHeadAnchors()
}

func (wt *wrapTracker) pushScreenRowsToSB(startY, h int) int {
	emu := wt.emu
	w := emu.Width()
	rowBuf := make(uv.Line, w)
	pushed := 0
	for y := startY; y < h; y++ {
		if isEmuRowEmpty(emu, w, y) {
			continue
		}
		for x := 0; x < w; x++ {
			if c := emu.CellAt(x, y); c != nil {
				rowBuf[x] = *c
			} else {
				rowBuf[x] = uv.EmptyCell
			}
		}
		wt.sb.PushUVLine(rowBuf)
		wrapped := y < len(wt.scrWrapped) && wt.scrWrapped[y] && y+1 < h && !isEmuRowEmpty(emu, w, y+1)
		wt.pushSBWrap(wrapped)
		pushed++
	}
	return pushed
}

func (wt *wrapTracker) cellsAboveAndLeftEmpty(cx, cy int) bool {
	emu := wt.emu
	w := emu.Width()
	for y := 0; y < cy; y++ {
		if !isEmuRowEmpty(emu, w, y) {
			return false
		}
	}
	for x := 0; x < cx && x < w; x++ {
		if c := emu.CellAt(x, cy); c != nil && !c.IsZero() && c.Content != "" && c.Content != " " {
			return false
		}
	}
	return true
}

// reconcilePostResizeGuard resolves preserved post-resize scrollback once output settles:
//   - Drops the preserved prefix when a full-history redraw is detected (zero duplicates).
//   - Deduplicates any trailing overlap between preserved history and a clipped redraw.
//   - Expires the guard after postResizeWindow, committing preserved lines permanently.
//
// Returns true if wt.sb was modified (so callers can invalidate search/render caches).
func (wt *wrapTracker) reconcilePostResizeGuard(syncActive bool) bool {
	if wt == nil || wt.rguard.armedAt.IsZero() {
		return false
	}
	now := wt.now()
	if now.Sub(wt.rguard.armedAt) > postResizeWindow {
		wt.rguard = resizeSBGuard{}
		return false
	}
	g := &wt.rguard
	if g.preservedCount <= 0 || g.resolved || syncActive || wt.inAlt || wt.inReplacementPaint {
		return false
	}
	if g.preservedCount > wt.sb.Len() {
		g.preservedCount = wt.sb.Len()
	}
	if g.preservedCount <= 0 {
		g.resolved = true
		return false
	}
	if g.lastCheckHasScr && g.newSBPushed == g.lastCheckSBPushed && now.Sub(g.clearAt) > postResizeFullRedrawBurst {
		// Redraw settled past the immediate burst window with no further scrollback growth.
		g.resolved = true
		return false
	}

	emu := wt.emu
	w, h := emu.Width(), emu.Height()
	newSBCount := max(0, wt.sb.Len()-g.preservedCount)

	// Collect non-empty lines from the newly drawn output (post-clear scrollback + screen).
	var newLines []string
	newScrNonEmpty := 0
	for i := 0; i < newSBCount && len(newLines) < maxOverlapCheckLines; i++ {
		txt := compactLineText(wt.sb.Line(g.preservedCount + i))
		if txt != "" {
			newLines = append(newLines, txt)
		}
	}
	for y := 0; y < h; y++ {
		txt := emuRowText(emu, w, y)
		if txt != "" {
			newScrNonEmpty++
			if len(newLines) < maxOverlapCheckLines {
				newLines = append(newLines, txt)
			}
		}
	}

	newTotal := g.newSBPushed + newScrNonEmpty
	if newTotal == 0 {
		return false
	}
	g.lastCheckSBPushed = g.newSBPushed
	g.lastCheckHasScr = newScrNonEmpty > 0

	// Check 1: Full-history redraw detection -> drop the preserved prefix cleanly.
	if wt.isFullHistoryRedraw(now, newLines, newTotal) {
		wt.dropSBFront(g.preservedCount)
		g.preservedCount = 0
		g.preClearSB = 0
		g.preClearScreen = 0
		g.unClearedScreen = 0
		g.origTotal = 0
		g.newSBPushed = 0
		g.tailMatched = false
		g.resolved = true
		g.headAnchorCount = 0
		return true
	}

	// Check 2: Trailing overlap deduplication for clipped / active-viewport redraws.
	// Run at most once per clear event on match (and bound trim depth to the pre-clear
	// screen row count) so repetitive history can never cascade-trim across later writes.
	maxTrim := g.preClearScreen + g.unClearedScreen
	if g.tailMatched || maxTrim <= 0 || g.nonMatchChecks >= 2 || len(newLines) == 0 {
		return false
	}
	dropRows := wt.findPreservedTailOverlap(newLines)
	if dropRows > 0 && dropRows <= maxTrim {
		wt.deleteSBRange(g.preservedCount-dropRows, dropRows)
		g.preservedCount -= dropRows
		if g.preClearScreen >= dropRows {
			g.preClearScreen -= dropRows
		} else {
			rem := dropRows - g.preClearScreen
			g.preClearScreen = 0
			g.unClearedScreen = max(0, g.unClearedScreen-rem)
		}
		g.tailMatched = true
		g.resolved = true
		return true
	}
	if g.nonMatchChecks < 255 {
		g.nonMatchChecks++
	}
	return false
}

func (wt *wrapTracker) isFullHistoryRedraw(now time.Time, newLines []string, newTotal int) bool {
	g := &wt.rguard
	if g.origTotal <= 0 {
		return false
	}

	// Anchor check: if the start of the new redraw reproduces the oldest preserved history
	// lines (even across aggressive re-wrapping), treat it as a full-history redraw.
	anchorMatched := wt.matchesHeadAnchors(newLines)
	if anchorMatched {
		if g.preClearSB > 0 {
			if (g.newSBPushed >= max(1, g.preClearSB/3) && newTotal >= max(2, g.origTotal/3)) ||
				(g.preClearSB < 4 && newTotal >= max(2, (g.origTotal*6)/10)) {
				return true
			}
		} else if newTotal >= max(2, g.origTotal/2) {
			return true
		}
	}

	// Size-ratio check: only fires for an immediate post-clear redraw burst (not after a
	// clipped prompt already matched the tail and settled, followed later by new user output).
	if g.tailMatched {
		return false
	}
	if !g.clearAt.IsZero() && now.Sub(g.clearAt) > postResizeFullRedrawBurst {
		return false
	}

	if g.unClearedScreen > 0 {
		// Screen was never cleared (bare CSI 3 J without ED 2 / ED 0): untouched visible rows
		// scrolling off the top are not a full-history redraw unless the entire old screen plus
		// scrollback was replaced or head anchors matched above.
		return g.newSBPushed >= g.preClearSB+g.unClearedScreen
	}
	if g.preClearSB > 0 {
		return g.newSBPushed >= max(1, (g.preClearSB*6)/10) && newTotal >= (g.origTotal*6)/10
	}
	// All pre-clear rows were on the visible screen (e.g. after height/width grow pulled
	// scrollback down): full viewport redraw covers >= 70% of pre-clear visible lines.
	if g.origTotal <= 4 {
		return newTotal >= g.origTotal
	}
	return newTotal >= (g.origTotal*7)/10
}

func (wt *wrapTracker) matchesHeadAnchors(newLines []string) bool {
	g := &wt.rguard
	if g.headAnchorCount == 0 || len(newLines) == 0 {
		return false
	}
	scanLimit := min(len(newLines), 24)
	firstIdx := -1
	for i := 0; i < scanLimit; i++ {
		if linesMatchAnchor(g.headAnchors[0], newLines[i]) {
			firstIdx = i
			break
		}
	}
	if firstIdx < 0 {
		return false
	}
	if g.headAnchorCount == 1 {
		return true
	}
	for i := firstIdx + 1; i < scanLimit; i++ {
		if linesMatchAnchor(g.headAnchors[1], newLines[i]) {
			return true
		}
	}
	return false
}

func linesMatchAnchor(anchor, candidate string) bool {
	if anchor == candidate {
		return true
	}
	// Tolerate soft/word-wrap width shifts by matching a long shared prefix (>= 16 runes).
	ar := []rune(anchor)
	cr := []rune(candidate)
	if len(ar) < 16 || len(cr) < 16 {
		return false
	}
	for i := 0; i < 16; i++ {
		if ar[i] != cr[i] {
			return false
		}
	}
	return true
}

func isSignificantAnchorLine(s string) bool {
	alnum := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnum++
			if alnum >= 4 {
				return true
			}
		}
	}
	return false
}

// findPreservedTailOverlap returns the number of trailing rows to trim from
// wt.sb[0..preservedCount) that overlap the leading lines of the newly redrawn output.
func (wt *wrapTracker) findPreservedTailOverlap(newLines []string) int {
	g := &wt.rguard
	preserved := g.preservedCount
	if preserved <= 0 || len(newLines) == 0 {
		return 0
	}

	// Collect up to maxOverlapScanTail trailing rows (with their raw indices) from preserved.
	startRow := max(0, preserved-maxOverlapScanTail)
	type indexedLine struct {
		row  int
		text string
	}
	var tail []indexedLine
	for r := startRow; r < preserved; r++ {
		txt := compactLineText(wt.sb.Line(r))
		if txt != "" {
			tail = append(tail, indexedLine{row: r, text: txt})
		}
	}
	if len(tail) == 0 {
		return 0
	}

	// 1. Exact suffix(tail, k) == prefix(newLines, k), largest k first.
	maxK := min(len(tail), len(newLines))
	for k := maxK; k >= 1; k-- {
		match := true
		for i := 0; i < k; i++ {
			if tail[len(tail)-k+i].text != newLines[i] {
				match = false
				break
			}
		}
		if match {
			if k == 1 && len(newLines) > 1 && !isSignificantAnchorLine(newLines[0]) {
				// Avoid trimming a single generic divider line when more new lines follow.
				continue
			}
			firstOverlapRow := tail[len(tail)-k].row
			return preserved - firstOverlapRow
		}
	}

	// 2. Fallback for reformatted prompt borders at the bottom of a redrawn viewport:
	// if >= 2 consecutive leading lines of newLines match inside the preClearScreen region
	// (with at least one significant line), trim from that match point to the end of preserved.
	if g.preClearScreen >= 2 && len(newLines) >= 2 &&
		(isSignificantAnchorLine(newLines[0]) || isSignificantAnchorLine(newLines[1])) {
		screenStartRow := max(0, preserved-g.preClearScreen)
		for i := len(tail) - 2; i >= 0; i-- {
			if tail[i].row < screenStartRow {
				break
			}
			if tail[i].text == newLines[0] && tail[i+1].text == newLines[1] {
				return preserved - tail[i].row
			}
		}
	}

	return 0
}

func (wt *wrapTracker) countLiveNonEmptyScreenRows() int {
	emu := wt.emu
	w, h := emu.Width(), emu.Height()
	n := 0
	for y := 0; y < h; y++ {
		if !isEmuRowEmpty(emu, w, y) {
			n++
		}
	}
	return n
}

func compactLineText(cl compactLine) string {
	if len(cl.cells) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(cl.cells))
	for i := 0; i < len(cl.cells); i++ {
		cc := cl.cells[i]
		if cc.width() == 0 {
			continue
		}
		if cc.flags&ccFlagExtra != 0 && cl.extras != nil {
			if gr := cl.extras[i].grapheme; gr != "" {
				if IsKittyPlaceholder(gr) {
					b.WriteByte(' ')
				} else {
					b.WriteString(gr)
				}
				continue
			}
		}
		if cc.flags&ccFlagBlank != 0 || cc.r == 0 {
			b.WriteByte(' ')
			continue
		}
		if cc.r >= 0 && cc.r < 128 {
			b.WriteByte(byte(cc.r))
		} else if IsKittyPlaceholder(string(cc.r)) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(cc.r)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func emuRowText(emu *xvt.Emulator, w, y int) string {
	var b strings.Builder
	b.Grow(w)
	for x := 0; x < w; x++ {
		c := emu.CellAt(x, y)
		if c == nil || c.Width == 0 {
			if c == nil {
				b.WriteByte(' ')
			}
			continue
		}
		if c.Content == "" || IsKittyPlaceholder(c.Content) {
			b.WriteByte(' ')
		} else {
			b.WriteString(c.Content)
		}
	}
	return strings.TrimRight(b.String(), " ")
}
