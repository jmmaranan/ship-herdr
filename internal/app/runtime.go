package app

import (
	"context"
	"fmt"
	"math"
	"runtime/debug"
	"sort"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func clampUint16(v int) uint16 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(v)
}

func clampUint32(v int) uint32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

// evictIdleBackgroundRuntimes disposes live, re-attachable background PaneVT/stream runtimes
// beyond the LRU hot cap or idle past idleBackgroundPaneTTL so long multi-workspace sessions
// stay lean in RAM. Never evicts while disconnected from herdr-core, never evicts finished/lost
// panes (whose output cannot be re-attached), and protects visible, active-tab, attaching,
// scrolled-up, and selected panes.
func (a *App) evictIdleBackgroundRuntimes(now time.Time) {
	if !a.state.CoreConnected {
		return
	}
	protected := make(map[layout.PaneID]struct{}, len(a.geom.Panes)+4)
	for _, pr := range a.geom.Panes {
		protected[pr.ID] = struct{}{}
	}
	if tab := a.state.CurrentTab(); tab != nil {
		for pid := range tab.Panes {
			protected[pid] = struct{}{}
		}
	}

	type bgCandidate struct {
		paneID       layout.PaneID
		lastViewedAt time.Time
		hasGraphics  bool
	}
	var candidates []bgCandidate
	a.runtimesMu.Lock()
	for pid, rt := range a.runtimes {
		if rt == nil {
			continue
		}
		if _, keep := protected[pid]; keep {
			rt.lastViewedAt = now
			continue
		}
		if rt.attaching {
			continue
		}
		// Never evict finished/lost/unknown terminals — they cannot be re-attached to replay output.
		if t := a.state.Terminals[rt.addr]; t == nil || !t.IsLive() || t.IsLost() {
			continue
		}
		if rt.vt != nil && (rt.vt.IsScrolled() || rt.vt.HasSelection()) {
			continue
		}
		candidates = append(candidates, bgCandidate{
			paneID:       pid,
			lastViewedAt: rt.lastViewedAt,
			hasGraphics:  rt.vt != nil && rt.vt.HasGraphicsImages(),
		})
	}
	a.runtimesMu.Unlock()

	if len(candidates) == 0 {
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].lastViewedAt.Equal(candidates[j].lastViewedAt) {
			return candidates[i].lastViewedAt.After(candidates[j].lastViewedAt)
		}
		return candidates[i].paneID > candidates[j].paneID
	})

	evicted := 0
	protectedGfx := 0
	for i, c := range candidates {
		// Protect up to maxProtectedGraphicsBgPanes background panes with active Kitty images
		// from the 2-minute idle sweep since herdr-core re-attach replay drops APC G state.
		if c.hasGraphics && protectedGfx < maxProtectedGraphicsBgPanes {
			protectedGfx++
			continue
		}
		overCap := i >= maxHotBackgroundPanes
		expired := !c.lastViewedAt.IsZero() && now.Sub(c.lastViewedAt) >= idleBackgroundPaneTTL
		if overCap || expired {
			a.disposePaneRuntime(c.paneID)
			evicted++
		}
	}
	if evicted > 0 && now.Sub(a.lastGCFreeAt) >= minFreeOSMemoryInterval {
		a.lastGCFreeAt = now
		go debug.FreeOSMemory()
	}
}

func (a *App) ensureAttached(ctx context.Context, paneID layout.PaneID, addr string, cols, rows int, focused, canResize bool) {
	if addr == "" {
		return
	}
	c := a.currentClient()
	t := a.state.Terminals[addr]
	canAttach := c != nil && a.state.CoreConnected && (t == nil || (t.IsLive() && !t.IsLost()))

	a.runtimesMu.Lock()
	rt := a.runtimes[paneID]
	if rt != nil && rt.addr == addr {
		viewportChanged := rt.cols != cols || rt.rows != rows
		focusChanged := rt.focused != focused
		gainedFocus := !rt.focused && focused
		if canResize {
			rt.ownedByOther = false
		}
		// Allow pushing viewport resizes whenever ship is focused OR no other herdr-core viewer
		// (e.g. herdr-app) has claimed this terminal's PTY size, so tiling-WM resizes of an
		// unfocused ship window still reflow cleanly without fighting a focused sibling viewer.
		allowResize := canResize || !rt.ownedByOther

		var localResizeVT *vt.PaneVT
		var freezeVT *vt.PaneVT
		var streamOp func()
		wantResize := false

		if viewportChanged {
			rt.cols = cols
			rt.rows = rows
			if rt.stream == nil || a.evSub == nil {
				localResizeVT = rt.vt
				rt.ptyCols = cols
				rt.ptyRows = rows
			} else if (allowResize || gainedFocus) && (rt.ptyCols != cols || rt.ptyRows != rows) {
				wantResize = true
			}
		} else if (canResize || gainedFocus) && rt.stream != nil && a.evSub != nil && (rt.ptyCols != cols || rt.ptyRows != rows) {
			// Window regained focus while panel/drawer had focus or pane gained focus: sync any deferred resize
			// (skipping if the exact same Resize RPC was already sent moments ago and is still in flight).
			if gainedFocus || !rt.matchSentResizeWithin(cols, rows, time.Now(), 250*time.Millisecond) {
				wantResize = true
			}
		}

		if focusChanged {
			rt.focused = focused
		}

		if rt.stream != nil && (focusChanged || wantResize) {
			s := rt.stream
			f := focused
			doFocus := focusChanged
			doResize := wantResize
			cCols, cRows := clampUint16(cols), clampUint16(rows)
			if doResize {
				freezeVT = rt.vt
				rt.recordSentResize(cols, rows, time.Now())
			}
			// Always deliver Focus(true) before Resize and emit at most one Resize RPC per ensureAttached.
			streamOp = func() {
				if doFocus {
					_ = s.Focus(f)
				}
				if doResize {
					if err := s.Resize(cCols, cRows); err != nil {
						rt.notifyFreezeArmed()
					}
				}
			}
		}

		// Never launch a second concurrent attach while already attached or attaching.
		if rt.stream != nil || rt.attaching {
			a.runtimesMu.Unlock()
			if localResizeVT != nil {
				rt.resizeMu.Lock()
				a.runtimesMu.RLock()
				curCols, curRows := rt.ptyCols, rt.ptyRows
				a.runtimesMu.RUnlock()
				if curCols > 0 && curRows > 0 {
					localResizeVT.Resize(curCols, curRows)
				}
				rt.resizeMu.Unlock()
			}
			if freezeVT != nil {
				freezeVT.FreezeForPendingResize(cols, rows)
				rt.notifyFreezeArmed()
			}
			if streamOp != nil {
				rt.enqueueStreamOp(streamOp)
			}
			return
		}
		if localResizeVT != nil {
			a.runtimesMu.Unlock()
			rt.resizeMu.Lock()
			a.runtimesMu.RLock()
			curCols, curRows := rt.ptyCols, rt.ptyRows
			a.runtimesMu.RUnlock()
			if curCols > 0 && curRows > 0 {
				localResizeVT.Resize(curCols, curRows)
			}
			rt.resizeMu.Unlock()
			a.runtimesMu.Lock()
			if cur := a.runtimes[paneID]; cur != rt || cur.addr != addr {
				a.runtimesMu.Unlock()
				return
			}
			if rt.stream != nil || rt.attaching {
				a.runtimesMu.Unlock()
				return
			}
		}
	}

	var oldStream *hc.Stream
	var oldVT *vt.PaneVT
	replacedRuntime := false
	if rt == nil || rt.addr != addr {
		if rt != nil {
			rt.attaching = false
			rt.attachGen++
			oldStream = rt.stream
			rt.stream = nil
			oldVT = rt.vt
			replacedRuntime = true
		}
		initCols, initRows := cols, rows
		if t != nil && t.Cols > 0 && t.Rows > 0 {
			initCols, initRows = int(t.Cols), int(t.Rows)
		}
		pvt := vt.NewPaneVT(initCols, initRows, a.cfg.ScrollbackLines)
		// Drain charm.land/cvt's internal reply pipe continuously so emu.Write never blocks,
		// without forwarding duplicate DA1/DA2/CPR/OSC/Mode-2048 replies into herdr-core
		// (herdr-core answers terminal queries authoritatively for all attached viewers).
		pvt.DrainReplies(func([]byte) {})
		a.configurePaneGraphics(paneID, addr, pvt)
		if canAttach {
			pvt.BeginAttachHold()
		}
		rt = &paneRuntime{
			paneID:           paneID,
			addr:             addr,
			vt:               pvt,
			focused:          focused,
			lastViewedAt:     time.Now(),
			cols:             cols,
			rows:             rows,
			ptyCols:          initCols,
			ptyRows:          initRows,
			resizeFreezeWake: make(chan struct{}, 1),
		}
		curRT := rt
		pvt.SetGraphicsReplyHandler(func(rep []byte) {
			a.runtimesMu.RLock()
			s := curRT.stream
			a.runtimesMu.RUnlock()
			if s != nil {
				_ = s.SendAutomaticInput(rep)
			}
		})
		a.runtimes[paneID] = rt
	}

	cleanupOld := func() {
		if oldStream != nil {
			_ = oldStream.Close()
		}
		if oldVT != nil {
			_ = oldVT.Close()
		}
		if replacedRuntime {
			a.paneCache.Drop(paneID)
		}
	}

	if !canAttach {
		a.runtimesMu.Unlock()
		cleanupOld()
		return
	}
	rt.attaching = true
	rt.attachGen++
	gen := rt.attachGen
	a.runtimesMu.Unlock()
	cleanupOld()

	historyLines := a.cfg.ScrollbackLines
	if historyLines < 100 {
		historyLines = vt.DefaultScrollbackLines
	}
	attachDisplay := a.currentDisplayFacts()
	// Open attach stream asynchronously to avoid blocking UI loop.
	a.safeGoFatal("pane-stream", func() {
		attachCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		stream, err := c.Attach(attachCtx, hc.AttachParams{
			Terminal:            addr,
			History:             historyLines,
			Cols:                clampUint16(cols),
			Rows:                clampUint16(rows),
			Display:             attachDisplay,
			ResizeNotifications: true,
			Resumed:             !focused,
		})
		if err != nil {
			a.runtimesMu.Lock()
			if cur := a.runtimes[paneID]; cur == rt && rt.attachGen == gen {
				rt.attaching = false
			}
			a.runtimesMu.Unlock()
			if rt.vt != nil && rt.vt.UnfreezeViewport() {
				a.markDirty()
			}
			return
		}

		actualCols, actualRows := int(stream.Terminal.Cols), int(stream.Terminal.Rows)
		if actualCols <= 0 {
			actualCols = cols
		}
		if actualRows <= 0 {
			actualRows = rows
		}

		a.runtimesMu.Lock()
		cur := a.runtimes[paneID]
		if cur != rt || rt.attachGen != gen || rt.stream != nil {
			if cur == rt && rt.attachGen == gen {
				rt.attaching = false
			}
			a.runtimesMu.Unlock()
			_ = stream.Close()
			return
		}
		rt.attaching = false
		rt.stream = stream
		rt.ptyCols = actualCols
		rt.ptyRows = actualRows
		rt.last2048Cols = 0
		rt.last2048Rows = 0
		rt.lastDisplayFacts = attachDisplay
		var pendingFacts *hc.Display
		if !displayEqual(rt.lastDisplayFacts, a.displayFacts) {
			latest := cloneDisplay(a.displayFacts)
			rt.lastDisplayFacts = latest
			pendingFacts = &latest
		}
		attachVT := rt.vt
		wantFocused := rt.focused
		wantCols, wantRows := rt.cols, rt.rows
		if wantFocused && (wantCols != actualCols || wantRows != actualRows) {
			rt.recordSentResize(wantCols, wantRows, time.Now())
			rt.ownedByOther = false
		} else if !wantFocused && (wantCols != actualCols || wantRows != actualRows) {
			// Attached unfocused to a terminal already sized differently (likely owned by a
			// focused sibling viewer such as herdr-app): yield until ship is focused.
			rt.ownedByOther = true
		} else {
			rt.ownedByOther = false
		}
		a.runtimesMu.Unlock()

		if attachVT != nil {
			rt.resizeMu.Lock()
			a.runtimesMu.RLock()
			curCols, curRows := rt.ptyCols, rt.ptyRows
			a.runtimesMu.RUnlock()
			if curCols > 0 && curRows > 0 {
				attachVT.Resize(curCols, curRows)
			}
			rt.resizeMu.Unlock()
		}

		if pendingFacts != nil && !displayEmpty(*pendingFacts) {
			f := cloneDisplay(*pendingFacts)
			rt.enqueueStreamOp(func() { _ = stream.SendFacts(f) })
		}
		if wantFocused {
			rt.enqueueStreamOp(func() {
				_ = stream.Focus(true)
				if wantCols != actualCols || wantRows != actualRows {
					_ = stream.Resize(clampUint16(wantCols), clampUint16(wantRows))
				}
			})
		}

		a.readStreamLoop(rt, stream)
	})
}

// syncTerminalPTYSize updates every PaneVT attached to addr to herdr-core's authoritative PTY
// dimensions and, when the app uses Mode 2048 in-band resize (e.g. Neovim 0.10+), delivers a
// single deduplicated CSI 48;rows;cols;0;0t via AUTOMATIC_INPUT so both ship and herdr-app render
// cleanly in lockstep.
func (a *App) syncTerminalPTYSize(addr string, cols, rows int) {
	if addr == "" || cols <= 0 || rows <= 0 {
		return
	}
	type resizeTarget struct {
		rt           *paneRuntime
		vt           *vt.PaneVT
		stream       *hc.Stream
		fromShip     bool
		ownedByOther bool
	}
	var resizeTargets []resizeTarget
	now := time.Now()

	a.runtimesMu.Lock()
	for _, rt := range a.runtimes {
		if rt == nil || rt.addr != addr {
			continue
		}
		fromShip := rt.matchSentResize(cols, rows, now)
		if fromShip {
			rt.ownedByOther = false
		} else if rt.ptyCols != cols || rt.ptyRows != rows {
			rt.ownedByOther = true
		}
		rt.ptyCols = cols
		rt.ptyRows = rows
		if rt.vt != nil {
			resizeTargets = append(resizeTargets, resizeTarget{
				rt:           rt,
				vt:           rt.vt,
				stream:       rt.stream,
				fromShip:     fromShip,
				ownedByOther: rt.ownedByOther,
			})
		}
	}
	a.runtimesMu.Unlock()

	type notifyTarget struct {
		rt     *paneRuntime
		stream *hc.Stream
		cols   int
		rows   int
	}
	var notifyTargets []notifyTarget
	resizedAny := false

	for _, tg := range resizeTargets {
		tg.rt.resizeMu.Lock()
		a.runtimesMu.RLock()
		curCols, curRows := tg.rt.ptyCols, tg.rt.ptyRows
		a.runtimesMu.RUnlock()
		if curCols > 0 && curRows > 0 && tg.vt.ResizeWithFreeze(curCols, curRows) {
			resizedAny = true
			tg.rt.notifyFreezeArmed()
		}
		tg.rt.resizeMu.Unlock()
		if tg.stream != nil && tg.vt.InBandResizeEnabled() {
			a.runtimesMu.Lock()
			latestCols, latestRows := tg.rt.ptyCols, tg.rt.ptyRows
			send2048 := tg.rt.stream == tg.stream && latestCols > 0 && latestRows > 0 && (tg.rt.last2048Cols != latestCols || tg.rt.last2048Rows != latestRows)
			if send2048 {
				tg.rt.last2048Cols = latestCols
				tg.rt.last2048Rows = latestRows
			}
			a.runtimesMu.Unlock()
			if send2048 {
				notifyTargets = append(notifyTargets, notifyTarget{rt: tg.rt, stream: tg.stream, cols: latestCols, rows: latestRows})
			}
		}
	}

	if resizedAny {
		a.markDirty()
	}

	for _, tg := range notifyTargets {
		payload := []byte(fmt.Sprintf("\x1b[48;%d;%d;0;0t", tg.rows, tg.cols))
		s := tg.stream
		tg.rt.enqueueStreamOp(func() { _ = s.SendAutomaticInput(payload) })
	}
}

func (a *App) readStreamLoop(rt *paneRuntime, stream *hc.Stream) {
	const (
		syncIdleTimeout       = 200 * time.Millisecond
		syncMaxHold           = 2000 * time.Millisecond
		burstQuietDelay       = 50 * time.Millisecond
		burstMaxHold          = 250 * time.Millisecond
		resizeCollapseMaxHold = 1800 * time.Millisecond
	)
	isActive := func() bool {
		a.runtimesMu.RLock()
		ok := a.runtimes[rt.paneID] == rt && rt.stream == stream
		a.runtimesMu.RUnlock()
		return ok
	}
	var syncTimer *time.Timer
	var syncTimerC <-chan time.Time
	var syncStarted time.Time
	stopSyncTimer := func() {
		if syncTimer != nil {
			if !syncTimer.Stop() {
				select {
				case <-syncTimer.C:
				default:
				}
			}
			syncTimerC = nil
		}
		syncStarted = time.Time{}
	}
	armSyncTimer := func() {
		now := time.Now()
		if syncStarted.IsZero() {
			syncStarted = now
		}
		delay := syncIdleTimeout
		if rem := syncMaxHold - now.Sub(syncStarted); rem < delay {
			delay = rem
		}
		if delay <= 0 {
			stopSyncTimer()
			if rt.vt != nil && rt.vt.FlushSync() {
				a.markDirty()
			}
			return
		}
		if syncTimer == nil {
			syncTimer = time.NewTimer(delay)
		} else {
			if !syncTimer.Stop() {
				select {
				case <-syncTimer.C:
				default:
				}
			}
			syncTimer.Reset(delay)
		}
		syncTimerC = syncTimer.C
	}
	defer stopSyncTimer()

	// Coalesce rapid non-Mode-2026 full-screen clear/redraw bursts (e.g. post-SIGWINCH, CSI 2J/3J,
	// or initial attach history replay) across a short quiet window while PaneVT holds a frozen
	// snapshot so concurrent renders never paint a blank or half-replayed pane.
	var burstTimer *time.Timer
	var burstTimerC <-chan time.Time
	var burstStarted time.Time
	var recentResizeUntil time.Time
	attachHolding := rt.vt != nil && rt.vt.IsFrozen()
	stopBurstTimer := func() {
		if burstTimer != nil {
			if !burstTimer.Stop() {
				select {
				case <-burstTimer.C:
				default:
				}
			}
			burstTimerC = nil
		}
		burstStarted = time.Time{}
	}
	armBurstTimer := func() {
		now := time.Now()
		if burstStarted.IsZero() {
			burstStarted = now
		}
		quietDelay := burstQuietDelay
		maxHold := burstMaxHold
		if rt.vt != nil && rt.vt.IsCollapseHolding() {
			// Hold the pre-resize snapshot across Ink/React CLIs (e.g. agy) that collapse a
			// dense screen to a 2-line prompt for ~950ms while debouncing a full re-wrap.
			quietDelay = resizeCollapseMaxHold
			maxHold = resizeCollapseMaxHold
		}
		delay := quietDelay
		if rem := maxHold - now.Sub(burstStarted); rem < delay {
			delay = rem
		}
		if delay <= 0 {
			stopBurstTimer()
			attachHolding = false
			if rt.vt != nil {
				rt.vt.UnfreezeViewport()
			}
			a.markDirty()
			return
		}
		if burstTimer == nil {
			burstTimer = time.NewTimer(delay)
		} else {
			if !burstTimer.Stop() {
				select {
				case <-burstTimer.C:
				default:
				}
			}
			burstTimer.Reset(delay)
		}
		burstTimerC = burstTimer.C
	}
	defer stopBurstTimer()
	if attachHolding {
		armBurstTimer()
	}

	detach := func() {
		stopSyncTimer()
		stopBurstTimer()
		attachHolding = false
		if rt.vt != nil {
			rt.vt.FlushSync()
			rt.vt.UnfreezeViewport()
		}
		a.runtimesMu.Lock()
		if cur := a.runtimes[rt.paneID]; cur == rt && cur.stream == stream {
			cur.stream = nil
		}
		a.runtimesMu.Unlock()
		a.markDirty()
	}
	for {
		select {
		case <-stream.Done():
			detach()
			return
		case <-rt.resizeFreezeWake:
			if rt.vt != nil && rt.vt.IsFrozen() && !rt.vt.SyncActive() {
				armBurstTimer()
			}
		case <-syncTimerC:
			syncTimerC = nil
			syncStarted = time.Time{}
			attachHolding = false
			if rt.vt != nil && rt.vt.FlushSync() {
				a.markDirty()
			}
		case <-burstTimerC:
			burstTimerC = nil
			burstStarted = time.Time{}
			attachHolding = false
			if rt.vt != nil {
				rt.vt.UnfreezeViewport()
			}
			a.markDirty()
		case ev, ok := <-stream.Events():
			if !ok {
				detach()
				return
			}
			if !isActive() {
				_ = stream.Close()
				return
			}
			switch ev.Kind {
			case hc.FrameData:
				data := ev.Data
				var pending *hc.StreamEvent
				// Coalesce immediately available FrameData chunks so rapid redraws
				// and large chunked Kitty graphics uploads take fewer PaneVT locks.
				const maxBatch = 512 * 1024
				for len(data) < maxBatch {
					select {
					case nextEv, ok := <-stream.Events():
						if !ok {
							_ = stream.SendCredit(clampUint32(len(data)))
							rt.vt.Write(data)
							rt.vt.FlushSync()
							rt.vt.UnfreezeViewport()
							a.markDirty()
							detach()
							return
						}
						if nextEv.Kind == hc.FrameData {
							data = append(data, nextEv.Data...)
						} else {
							evCopy := nextEv
							pending = &evCopy
							goto flushBatch
						}
					default:
						goto flushBatch
					}
				}
			flushBatch:
				// Return flow-control credit immediately after draining stream.Events() so
				// herdr-core can pipeline subsequent chunks over the socket while PaneVT parses
				// this batch, avoiding slow-client snapshot resyncs during multi-MB redraws.
				_ = stream.SendCredit(clampUint32(len(data)))
				wasSync := rt.vt.SyncActive()
				was2048 := rt.vt.InBandResizeEnabled()
				wasGfxUpload := rt.vt.GraphicsUploadInFlight()
				hasClear := vt.ContainsScreenClear(data)
				if hasClear && !wasSync {
					rt.vt.FreezeViewport()
				}
				wasFrozen := rt.vt.IsFrozen()
				syncCompleted := rt.vt.WriteSyncStatus(data)
				// When an app enables Mode 2048 (including during initial attach paint replay),
				// report herdr-core's authoritative PTY size via AUTOMATIC_INPUT so full-screen
				// TUIs like Neovim immediately match the active PTY grid.
				if !was2048 && rt.vt.InBandResizeEnabled() {
					a.runtimesMu.Lock()
					pCols, pRows := rt.ptyCols, rt.ptyRows
					sendNow := pCols > 0 && pRows > 0 && (rt.last2048Cols != pCols || rt.last2048Rows != pRows)
					if sendNow {
						rt.last2048Cols = pCols
						rt.last2048Rows = pRows
					}
					a.runtimesMu.Unlock()
					if sendNow {
						_ = stream.SendAutomaticInput([]byte(fmt.Sprintf("\x1b[48;%d;%d;0;0t", pRows, pCols)))
					}
				}
				now := time.Now()
				nowMs := uint64(max(now.UnixMilli(), 0))
				if nowSec := now.Unix(); rt.lastTouchSec.Swap(nowSec) != nowSec {
					addr := rt.addr
					a.post(func() { a.state.TouchTerminalActivity(addr, nowMs) })
				}
				// Hold dirty notification while DEC Mode 2026 synchronized output is open
				// (sliding 200ms idle timer, 2s hard ceiling). If a Mode 2026 block just closed
				// and unfroze the viewport (even on an initially blank pane), paint immediately
				// with zero extra wait; otherwise coalesce rapid clear/post-resize/attach bursts
				// while PaneVT stays frozen.
				if rt.vt.SyncActive() {
					stopBurstTimer()
					armSyncTimer()
				} else if rt.vt.GraphicsUploadInFlight() {
					// Defer TUI redraws while a multi-chunk (m=1) Kitty upload is mid-flight;
					// host graphics flushing is held until m=0 anyway. Arm burstTimer as a
					// fallback in case a crashed client never finishes the chunk stream.
					stopSyncTimer()
					armBurstTimer()
				} else {
					stopSyncTimer()
					if (syncCompleted || wasFrozen || wasGfxUpload) && !rt.vt.IsFrozen() {
						stopBurstTimer()
						attachHolding = false
						recentResizeUntil = time.Time{}
						a.markDirty()
					} else if attachHolding || rt.vt.IsFrozen() || hasClear || !burstStarted.IsZero() || (!recentResizeUntil.IsZero() && now.Before(recentResizeUntil)) {
						armBurstTimer()
					} else {
						a.markDirty()
					}
				}
				if pending != nil {
					switch pending.Kind {
					case hc.FrameResize:
						stopSyncTimer()
						stopBurstTimer()
						recentResizeUntil = time.Now().Add(150 * time.Millisecond)
						a.syncTerminalPTYSize(rt.addr, int(pending.Cols), int(pending.Rows))
						armBurstTimer()
					case hc.FrameClose:
						detach()
						return
					}
				}
			case hc.FrameResize:
				stopSyncTimer()
				stopBurstTimer()
				recentResizeUntil = time.Now().Add(150 * time.Millisecond)
				a.syncTerminalPTYSize(rt.addr, int(ev.Cols), int(ev.Rows))
				armBurstTimer()
			case hc.FrameClose:
				detach()
				return
			}
		}
	}
}
