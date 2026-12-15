package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func newTestAppForGraphics(t *testing.T, hostKitty bool) (*App, *lockedBuffer) {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	t.Cleanup(func() { sim.Fini() })
	sim.SetSize(100, 30)

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cell := [2]uint32{10, 20}
	a := New(sim, nil, Options{
		ConfigPath:        cfgPath,
		HostDisplay:       hc.Display{Cell: &cell},
		HostKittyGraphics: hostKitty,
	})
	sink := &lockedBuffer{}
	a.gfxTestSink = sink
	return a, sink
}

func attachTestPaneForGraphics(a *App, paneID layout.PaneID, addr string) *vt.PaneVT {
	pvt := vt.NewPaneVT(80, 24, 100)
	a.configurePaneGraphics(paneID, addr, pvt)
	a.runtimesMu.Lock()
	a.runtimes[paneID] = &paneRuntime{
		paneID:       paneID,
		addr:         addr,
		vt:           pvt,
		lastViewedAt: time.Now(),
		cols:         80,
		rows:         24,
		ptyCols:      80,
		ptyRows:      24,
	}
	a.runtimesMu.Unlock()
	return pvt
}

func TestHostGraphicsTwoPaneNonInterleavingAndAtomicFlush(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	vt2 := attachTestPaneForGraphics(a, p2.ID, "t2")
	defer vt1.Close()
	defer vt2.Close()

	// Interleave m=1 chunks from two panes concurrently.
	big1 := strings.Repeat("AAAA", 1300) // 5200 bytes (>4096 host chunk)
	big2 := strings.Repeat("BBBB", 1300)
	vt1.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=4,v=4,m=1;" + big1[:2500] + "\x1b\\"))
	vt2.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=4,v=4,m=1;" + big2[:2500] + "\x1b\\"))
	vt1.Write([]byte("\x1b_Gm=0;" + big1[2500:] + "\x1b\\"))
	vt2.Write([]byte("\x1b_Gm=0;" + big2[2500:] + "\x1b\\"))

	a.renderNow()
	flushed := sink.String()
	if !strings.HasPrefix(flushed, "\x1b[?2026h") || !strings.HasSuffix(flushed, "\x1b[?2026l") {
		t.Fatalf("expected Mode 2026 wrapping around flushed host graphics, got head=%q tail=%q",
			flushed[:min(24, len(flushed))], flushed[max(0, len(flushed)-24):])
	}

	// Verify pane 1's entire m=1..m=0 + a=p,U=1 sequence finishes before pane 2's m=1 starts (zero interleaving).
	idxAEnd := strings.Index(flushed, "AAAA\x1b\\\x1b_Ga=p,U=1,")
	idxBStart := strings.Index(flushed, "BBBB")
	if idxAEnd < 0 || idxBStart < 0 || idxAEnd > idxBStart {
		t.Fatalf("detected interleaved m=1 chunks between panes (idxAEnd=%d idxBStart=%d)", idxAEnd, idxBStart)
	}
}

func TestHostGraphicsAntiFlickerFreezeAndDeleteCoalescing(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	// 1. Initial direct inline (C=0) U=1-stamped image renders cleanly.
	vt1.Write([]byte("\x1b_Ga=T,i=1,f=24,s=20,v=20;AAAA\x1b\\"))
	a.renderNow()
	var initialHostID uint32
	vt1.WithViewportRead(func(v *vt.ViewportView) {
		var ok bool
		initialHostID, ok = v.GraphicsSnapshot.Lookup(1, 0)
		if !ok || initialHostID == 0 {
			t.Fatalf("expected initial image mapped")
		}
	})
	sink.Reset()

	// 2. Client sends a=d,d=A followed in the NEXT packet by chunked a=T (m=1..m=0):
	//    While frozen / mid-m=1 upload, renderNow() must NOT flush d=I and MUST keep serving the frozen snapshot!
	vt1.Write([]byte("\x1b_Ga=d,d=A\x1b\\"))
	if !vt1.IsFrozen() {
		t.Fatalf("expected a=d on active image to freeze viewport briefly")
	}
	vt1.Write([]byte("\x1b_Ga=T,i=2,f=24,s=20,v=20,m=1;AA\x1b\\"))
	a.renderNow()
	if got := sink.String(); got != "" {
		t.Fatalf("d=I leaked to host TTY while replacement m=1 upload was still in flight: %q", got)
	}
	vt1.WithViewportRead(func(v *vt.ViewportView) {
		if h, ok := v.GraphicsSnapshot.Lookup(1, 0); !ok || h != initialHostID {
			t.Fatalf("frozen viewport lost GraphicsSnapshot during a=d + m=1: got (%d,%v) want (%d,true)", h, ok, initialHostID)
		}
	})

	// Completing m=0 unfreezes immediately and flushes old d=I + new a=t + a=p,U=1 in ONE atomic Mode 2026 frame!
	vt1.Write([]byte("\x1b_Gm=0;AA\x1b\\"))
	if vt1.IsFrozen() {
		t.Fatalf("expected direct a=T m=0 to unfreeze immediately")
	}
	a.renderNow()
	atomicOut := sink.String()
	if !strings.Contains(atomicOut, fmt.Sprintf("a=d,d=I,i=%d,q=2", initialHostID)) || !strings.Contains(atomicOut, "a=p,U=1,i=") {
		t.Fatalf("expected atomic delete+reupload on unfreeze, got %q", atomicOut)
	}

	// P4 regression (H1b): 65 uploads inside an open Mode 2026 sync block MUST NOT flush
	// the LRU eviction delete early while the pane is held; once Mode 2026 closes, all 65
	// uploads MUST precede the evicted ID's d=I delete.
	sink.Reset()
	vt1.Write([]byte("\x1b[?2026h"))
	for i := 100; i < 100+maxPaneImages+1; i++ {
		vt1.Write([]byte(fmt.Sprintf("\x1b_Ga=T,U=1,i=%d,f=24,s=1,v=1,c=1,r=1;AAAA\x1b\\", i)))
	}
	a.renderNow()
	if got := sink.String(); got != "" {
		t.Fatalf("P4 regression: LRU eviction delete leaked while pane was held in Mode 2026: %q", got)
	}
	vt1.Write([]byte("\x1b[?2026l"))
	a.renderNow()
	p4Out := sink.String()
	lastUploadIdx := strings.LastIndex(p4Out, "a=t,i=")
	firstDelIdx := strings.Index(p4Out, "a=d,d=I,i=")
	if lastUploadIdx < 0 || firstDelIdx < 0 || firstDelIdx < lastUploadIdx {
		t.Fatalf("P4 regression: evicted d=I must trail all 65 uploads (lastUpload=%d firstDel=%d)", lastUploadIdx, firstDelIdx)
	}

	// L5 regression: re-transmitting an existing paneID whose primaryHostID was just LRU-evicted
	// before renderNow cancels the pending delete & eviction so the refreshed image survives renderNow.
	sink.Reset()
	vt1.Write([]byte("\x1b_Ga=d,d=A\x1b\\"))
	vt1.UnfreezeViewport()
	a.renderNow()
	sink.Reset()

	// Upload paneID 1..65 (causing paneID 1's hostID to be queued for LRU eviction), then immediately
	// re-transmit paneID 1 BEFORE renderNow runs!
	vt1.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=1,v=1,c=1,r=1;AAAA\x1b\\"))
	var reusedID uint32
	vt1.WithViewportRead(func(v *vt.ViewportView) {
		reusedID, _ = v.GraphicsSnapshot.Lookup(1, 0)
	})
	for i := 2; i <= maxPaneImages+1; i++ {
		vt1.Write([]byte(fmt.Sprintf("\x1b_Ga=T,U=1,i=%d,f=24,s=1,v=1,c=1,r=1;AAAA\x1b\\", i)))
	}
	// Re-transmit paneID=1 before renderNow applies pendingEvictions -> cancels eviction of reusedID!
	vt1.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=1,v=1,c=1,r=1;BBBB\x1b\\"))
	a.renderNow()
	l5Out := sink.String()
	if strings.Contains(l5Out, fmt.Sprintf("a=d,d=I,i=%d,q=2", reusedID)) {
		t.Fatalf("L5 regression: reused hostID %d was deleted after re-transmit", reusedID)
	}
	vt1.WithViewportRead(func(v *vt.ViewportView) {
		if h, ok := v.GraphicsSnapshot.Lookup(1, 0); !ok || h != reusedID {
			t.Fatalf("L5 regression: reused hostID %d was evicted/unmapped after renderNow (got %d,%v)", reusedID, h, ok)
		}
	})
}

func TestHostGraphicsQueueCoalescingBackpressureAndLRU(t *testing.T) {
	mgr := newHostGraphicsManager(nil, nil)

	// 1. OpAnimFrame coalesces in place by (HostID, FrameNum) while never dropping OpDelete.
	hid := mgr.AllocHostID()
	if !mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: hid, Payload: []byte("T1")}) {
		t.Fatalf("initial transmit rejected")
	}
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: hid, FrameNum: 2, OpaqueAnim: true, Payload: []byte("OLD_FRAME")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: hid, FrameNum: 2, OpaqueAnim: true, Payload: []byte("NEW_FRAME")})
	out := string(mgr.DrainForRender())
	if strings.Contains(out, "OLD_FRAME") || !strings.Contains(out, "NEW_FRAME") {
		t.Fatalf("expected OpAnimFrame coalescing, got %q", out)
	}

	// 2. Per-pane 8 MiB queue cap rejects oversized transmit cleanly without blocking or dropping OpDelete.
	big4M := bytes.Repeat([]byte("A"), 4<<20)
	h2 := mgr.AllocHostID()
	h3 := mgr.AllocHostID()
	h4 := mgr.AllocHostID()
	if !mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: h2, Payload: big4M}) {
		t.Fatalf("first 4 MiB transmit should fit")
	}
	if !mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: h3, Payload: big4M}) {
		t.Fatalf("second 4 MiB transmit should fit (total 8 MiB)")
	}
	if mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: h4, Payload: []byte("OVER")}) {
		t.Fatalf("transmit exceeding 8 MiB per-pane cap should be rejected")
	}
	// OpDelete must still succeed even when queue is at cap!
	if !mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicDelete, HostID: h2, Payload: vt.BuildHostDeleteSeq(h2)}) {
		t.Fatalf("OpDelete must never be dropped under backpressure")
	}
	drained := string(mgr.DrainForRender())
	if !strings.Contains(drained, fmt.Sprintf("a=d,d=I,i=%d,q=2", h2)) || strings.Contains(drained, "OVER") {
		t.Fatalf("expected delete emitted and rejected transmit omitted")
	}

	// 3. Per-pane 64-image LRU eviction.
	mgr2 := newHostGraphicsManager(nil, nil)
	var firstID uint32
	for i := 0; i < maxPaneImages+1; i++ {
		id := mgr2.AllocHostID()
		if i == 0 {
			firstID = id
		}
		mgr2.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: id, Payload: []byte("X")})
	}
	if mgr2.ResidentCount() != maxPaneImages {
		t.Fatalf("per-pane resident count = %d, want %d", mgr2.ResidentCount(), maxPaneImages)
	}
	evs := mgr2.DrainEvictions()
	if len(evs) != 1 || evs[0].hostID != firstID {
		t.Fatalf("expected oldest hostID %d evicted, got %+v", firstID, evs)
	}
	if !strings.Contains(string(mgr2.DrainForRender()), fmt.Sprintf("a=d,d=I,i=%d,q=2", firstID)) {
		t.Fatalf("expected scoped d=I emitted for evicted hostID %d", firstID)
	}

	// 4. Global 512-image LRU eviction across 5 panes (5 * 120 = 600 > 512).
	mgr3 := newHostGraphicsManager(nil, nil)
	for pane := layout.PaneID(1); pane <= 5; pane++ {
		for i := 0; i < 120; i++ {
			id := mgr3.AllocHostID()
			mgr3.Enqueue(pane, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: id, Payload: []byte("Y")})
		}
	}
	if mgr3.ResidentCount() != maxGlobalImages {
		t.Fatalf("global resident count = %d, want %d", mgr3.ResidentCount(), maxGlobalImages)
	}

	// P1 regression (H1): a=T,i=5 then a=d,d=I,i=5 in one frame MUST emit upload BEFORE d=I delete.
	mgrP1 := newHostGraphicsManager(nil, nil)
	hP1 := mgrP1.AllocHostID()
	uploadSeq := fmt.Sprintf("\x1b_Ga=t,i=%d,f=24,s=1,v=1,q=2;AAAA\x1b\\", hP1)
	delSeq := fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", hP1)
	mgrP1.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: hP1, Payload: []byte(uploadSeq)})
	mgrP1.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicDelete, HostID: hP1, Payload: []byte(delSeq)})
	outP1 := string(mgrP1.DrainForRender())
	idxUp := strings.Index(outP1, uploadSeq)
	idxDel := strings.Index(outP1, delSeq)
	if idxUp < 0 || idxDel < 0 || idxUp >= idxDel {
		t.Fatalf("P1 regression: upload must precede same-frame d=I delete (idxUp=%d idxDel=%d out=%q)", idxUp, idxDel, outP1)
	}

	// P2 regression (H1): 65 a=t uploads in one frame MUST emit evicted oldest ID's d=I AFTER its upload.
	mgrP2 := newHostGraphicsManager(nil, nil)
	var firstP2 uint32
	for i := 0; i < maxPaneImages+1; i++ {
		id := mgrP2.AllocHostID()
		if i == 0 {
			firstP2 = id
		}
		seq := fmt.Sprintf("\x1b_Ga=t,i=%d,f=24,s=1,v=1,q=2;AAAA\x1b\\", id)
		mgrP2.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: id, Payload: []byte(seq)})
	}
	outP2 := string(mgrP2.DrainForRender())
	firstUp := fmt.Sprintf("\x1b_Ga=t,i=%d,", firstP2)
	firstDel := fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", firstP2)
	idxFirstUp := strings.Index(outP2, firstUp)
	idxFirstDel := strings.Index(outP2, firstDel)
	if idxFirstUp < 0 || idxFirstDel < 0 || idxFirstUp >= idxFirstDel {
		t.Fatalf("P2 regression: evicted ID upload must precede its d=I delete (idxUp=%d idxDel=%d)", idxFirstUp, idxFirstDel)
	}
}

type lowColorScreen struct {
	tcell.Screen
}

func (lowColorScreen) Colors() int { return 256 }

func TestGraphicsDisabledWithoutTrueColor(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	a := New(lowColorScreen{Screen: sim}, nil, Options{
		ConfigPath:        filepath.Join(t.TempDir(), "config.toml"),
		HostKittyGraphics: true,
	})
	if a.graphicsEnabledForAddr("t1") {
		t.Fatalf("L1 regression: graphics must be disabled when screen.Colors() < 1<<24")
	}
}

func TestPaneMouseForwardingPressReleaseShiftBypassAndWheel(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	a.renderNow()
	if len(a.geom.Panes) == 0 {
		t.Fatalf("expected rendered pane geometry")
	}
	inner := a.geom.Panes[0].Inner
	clickX, clickY := inner.X+3, inner.Y+2

	// 1. Without mouse tracking enabled, clicking starts ship's dragPaneSelect.
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragPaneSelect || a.mouseCapBtn != -1 {
		t.Fatalf("non-tracking pane should start dragPaneSelect, got drag=%v cap=%d", a.drag.kind, a.mouseCapBtn)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))

	// 2. Enable 1002 + 1006 + 1016 (like terminal-browser): click is captured for forwarding, NOT dragPaneSelect!
	vt1.Write([]byte("\x1b[?1002;1006;1016h"))
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone))
	if a.mouseCapBtn != 0 || a.mouseCapPane != p1.ID || a.drag.kind != dragNone {
		t.Fatalf("mouse-tracking pane should capture click for forwarding, got capBtn=%d capPane=%d drag=%v", a.mouseCapBtn, a.mouseCapPane, a.drag.kind)
	}
	// Release clears capture cleanly.
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))
	if a.mouseCapBtn != -1 || a.mouseCapPane != 0 {
		t.Fatalf("mouse release should clear mouseCap state, got capBtn=%d capPane=%d", a.mouseCapBtn, a.mouseCapPane)
	}

	// 3. Holding Shift bypasses pane mouse tracking so user can still select text in ship!
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModShift))
	if a.drag.kind != dragPaneSelect || a.mouseCapBtn != -1 {
		t.Fatalf("Shift+Click should bypass pane mouse tracking into dragPaneSelect, got drag=%v capBtn=%d", a.drag.kind, a.mouseCapBtn)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))

	// 4. Forwarded hover, already-focused click, drag, and release return false (no wasted TUI redraw)
	//    and deduplicate same-cell motion.
	vt1.Write([]byte("\x1b[?1003;1016h"))
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone)); dirty {
		t.Fatalf("forwarded hover must return dirty=false")
	}
	if a.mouseHoverPane != p1.ID || a.mouseHoverCol != 3 || a.mouseHoverRow != 2 {
		t.Fatalf("expected hover dedup state tracked, got pane=%d col=%d row=%d", a.mouseHoverPane, a.mouseHoverCol, a.mouseHoverRow)
	}
	// Repeat hover at same cell -> still dirty=false and state unchanged.
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone)); dirty {
		t.Fatalf("deduplicated hover must return dirty=false")
	}
	// Hover outside pane resets hover dedup state.
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(0, 0, tcell.ButtonNone, tcell.ModNone)); dirty {
		t.Fatalf("hover outside pane must return dirty=false")
	}
	if a.mouseHoverPane != 0 {
		t.Fatalf("expected hover outside pane to clear mouseHoverPane, got %d", a.mouseHoverPane)
	}
	// Press/drag/release on already-focused tracking pane returns dirty=false.
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone)); dirty {
		t.Fatalf("forwarded press on already-focused pane must return dirty=false")
	}
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone)); dirty {
		t.Fatalf("same-cell forwarded drag must return dirty=false")
	}
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX+1, clickY, tcell.Button1, tcell.ModNone)); dirty {
		t.Fatalf("moved forwarded drag must return dirty=false")
	}
	if a.mouseCapLastCol != 4 || a.mouseCapLastRow != 2 {
		t.Fatalf("expected drag dedup state updated to (4,2), got (%d,%d)", a.mouseCapLastCol, a.mouseCapLastRow)
	}
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(clickX+1, clickY, tcell.ButtonNone, tcell.ModNone)); dirty {
		t.Fatalf("forwarded release must return dirty=false")
	}
}

func TestPaneMouseForwardingCtrlAltClickLinksBypass(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	var opened []string
	a.openURLFn = func(u string) error {
		opened = append(opened, u)
		return nil
	}
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	// Enable mouse tracking (like agy / Claude Code / nvim) and write a URL on row 0,
	// an OSC 8 link on row 1, and plain text on row 2.
	vt1.Write([]byte("\x1b[?1002;1006h"))
	vt1.Write([]byte("Visit https://example.com/docs today\r\n"))
	vt1.Write([]byte("\x1b]8;;https://example.org/osc8\x1b\\ClickHere\x1b]8;;\x1b\\\r\n"))
	vt1.Write([]byte("plain non-link text"))
	a.renderNow()
	if len(a.geom.Panes) == 0 {
		t.Fatalf("expected rendered pane geometry")
	}
	inner := a.geom.Panes[0].Inner

	// 1. Ctrl+Click on URL opens link and does NOT forward/capture mouse press.
	urlX, urlY := inner.X+10, inner.Y
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX, urlY, tcell.Button1, tcell.ModCtrl))
	if a.mouseCapBtn != -1 || a.drag.kind != dragNone {
		t.Fatalf("Ctrl+Click on URL should not forward or start drag, got capBtn=%d drag=%v", a.mouseCapBtn, a.drag.kind)
	}
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Fatalf("Ctrl+Click on URL opened = %v, want [https://example.com/docs]", opened)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX, urlY, tcell.ButtonNone, tcell.ModCtrl))

	// 2. Alt+Click on OSC 8 hyperlink opens link and does NOT forward/capture mouse press.
	oscX, oscY := inner.X+2, inner.Y+1
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscX, oscY, tcell.Button1, tcell.ModAlt))
	if a.mouseCapBtn != -1 || a.drag.kind != dragNone {
		t.Fatalf("Alt+Click on OSC 8 link should not forward or start drag, got capBtn=%d drag=%v", a.mouseCapBtn, a.drag.kind)
	}
	if len(opened) != 2 || opened[1] != "https://example.org/osc8" {
		t.Fatalf("Alt+Click on OSC 8 link opened = %v, want second https://example.org/osc8", opened)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscX, oscY, tcell.ButtonNone, tcell.ModAlt))

	// 3. Ctrl+Click on a non-link cell in the same mouse-tracking pane still forwards to the app.
	plainX, plainY := inner.X+2, inner.Y+2
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.Button1, tcell.ModCtrl))
	if a.mouseCapBtn != 0 || a.mouseCapPane != p1.ID || a.drag.kind != dragNone {
		t.Fatalf("Ctrl+Click on non-link cell should forward to pane app, got capBtn=%d capPane=%d drag=%v", a.mouseCapBtn, a.mouseCapPane, a.drag.kind)
	}
	if len(opened) != 2 {
		t.Fatalf("Ctrl+Click on non-link cell must not open a link, got opened=%v", opened)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.ButtonNone, tcell.ModCtrl))
}

func TestPaneMouseLinkClickHeldDragSwallowsRepeatAndStrayPress(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	var opened []string
	a.openURLFn = func(u string) error {
		opened = append(opened, u)
		return nil
	}
	var sent []string
	a.mouseSendFn = func(_ layout.PaneID, seq []byte) {
		sent = append(sent, string(seq))
	}
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	// 1. Tracking pane (?1002;?1006): Ctrl+Click on URL + 2 held motions along the URL
	//    + held motion off the link onto plain text must open ONCE and forward ZERO presses (#44).
	vt1.Write([]byte("\x1b[?1002;1006h"))
	vt1.Write([]byte("See https://example.com/docs then plain text\r\n"))
	vt1.Write([]byte("\x1b]8;;https://example.org/osc8\x1b\\ClickHere\x1b]8;;\x1b\\ after\r\n"))
	a.renderNow()
	if len(a.geom.Panes) == 0 {
		t.Fatalf("expected rendered pane geometry")
	}
	inner := a.geom.Panes[0].Inner

	urlX, urlY := inner.X+8, inner.Y
	plainX, plainY := inner.X+35, inner.Y
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX, urlY, tcell.Button1, tcell.ModCtrl))
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX+1, urlY, tcell.Button1, tcell.ModCtrl))
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX+2, urlY, tcell.Button1, tcell.ModCtrl))
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.Button1, tcell.ModCtrl))
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Fatalf("held drag after Ctrl+Click on URL opened = %v, want exactly 1 open", opened)
	}
	if len(sent) != 0 || a.mouseCapBtn != -1 || a.drag.kind != dragNone {
		t.Fatalf("dragging off link while held must not forward press or start drag, got sent=%q capBtn=%d drag=%v", sent, a.mouseCapBtn, a.drag.kind)
	}
	// Release clears the swallow latch so the next real Ctrl+Click on plain text forwards normally.
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.ButtonNone, tcell.ModCtrl))
	if a.mouseCapSwallow {
		t.Fatalf("release must clear mouseCapSwallow after link click")
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.Button1, tcell.ModCtrl))
	if a.mouseCapBtn != 0 || len(sent) != 1 {
		t.Fatalf("fresh Ctrl+Click on plain text after release should forward, got capBtn=%d sent=%q", a.mouseCapBtn, sent)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.ButtonNone, tcell.ModCtrl))

	// 2. Alt+Click on OSC 8 hyperlink + held drag across link and onto plain text: 1 open, 0 forwards.
	opened = nil
	sent = nil
	oscX, oscY := inner.X+2, inner.Y+1
	oscPlainX := inner.X + 12
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscX, oscY, tcell.Button1, tcell.ModAlt))
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscX+1, oscY, tcell.Button1, tcell.ModAlt))
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscPlainX, oscY, tcell.Button1, tcell.ModAlt))
	if len(opened) != 1 || opened[0] != "https://example.org/osc8" || len(sent) != 0 {
		t.Fatalf("Alt+Click held drag on OSC 8: opened=%v sent=%q, want 1 open / 0 sent", opened, sent)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(oscPlainX, oscY, tcell.ButtonNone, tcell.ModAlt))

	// 3. Non-tracking pane: Ctrl+Click + held drag along URL and onto plain text opens once and never selects.
	vt1.Write([]byte("\x1b[?1002l"))
	opened = nil
	sent = nil
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX, urlY, tcell.Button1, tcell.ModCtrl))
	a.handleMouse(context.Background(), tcell.NewEventMouse(urlX+1, urlY, tcell.Button1, tcell.ModCtrl))
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.Button1, tcell.ModCtrl))
	if len(opened) != 1 || a.drag.kind != dragNone {
		t.Fatalf("non-tracking pane Ctrl+Click held drag: opened=%v drag=%v, want 1 open / dragNone", opened, a.drag.kind)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(plainX, plainY, tcell.ButtonNone, tcell.ModCtrl))

	// 4. Mobile tap replay (skipTouchDrag=true) must NOT arm mouseCapSwallow because the tap already released.
	opened = nil
	a.handlePrimaryClick(context.Background(), urlX, urlY, tcell.ModCtrl, true)
	if len(opened) != 1 || a.mouseCapSwallow {
		t.Fatalf("skipTouchDrag link tap: opened=%v swallow=%v, want 1 open / swallow=false", opened, a.mouseCapSwallow)
	}
}

func TestPaneMouseForwardingModalReleaseAndShiftWheelBypass(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	var sent []string
	a.mouseSendFn = func(_ layout.PaneID, seq []byte) {
		sent = append(sent, string(seq))
	}
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	// Fill scrollback on main screen and enable mouse tracking (1002 + 1006, like fzf/REPL).
	for i := 0; i < 40; i++ {
		vt1.Write([]byte(fmt.Sprintf("line %02d\r\n", i)))
	}
	vt1.Write([]byte("\x1b[?1002;1006h"))
	a.renderNow()
	if len(a.geom.Panes) == 0 {
		t.Fatalf("expected rendered pane geometry")
	}
	inner := a.geom.Panes[0].Inner
	x, y := inner.X+3, inner.Y+2

	// 1. Press + drag, then press prefix (Ctrl+B) alone mid-drag + held motion (r71 M1):
	//    must NOT cancel capture, must NOT start ship selection, must NOT re-press, and keeps ModePrefix.
	a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	a.handleMouse(context.Background(), tcell.NewEventMouse(x+2, y+1, tcell.Button1, tcell.ModNone))
	if a.mouseCapBtn != 0 {
		t.Fatalf("expected active mouseCapBtn=0 during drag, got %d", a.mouseCapBtn)
	}
	sent = nil
	a.handleTcellEvent(context.Background(), tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	if a.state.Mode != state.ModePrefix || a.mouseCapBtn != 0 || len(sent) != 0 {
		t.Fatalf("prefix alone mid-drag should keep ModePrefix and capture, got mode=%v capBtn=%d sent=%q", a.state.Mode, a.mouseCapBtn, sent)
	}
	// Held motion while in ModePrefix continues forwarding drag to the app without starting ship selection.
	a.handleMouse(context.Background(), tcell.NewEventMouse(x+3, y+1, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragNone || a.state.Mode != state.ModePrefix || len(sent) != 1 || sent[0] != "\x1b[<32;7;4M" {
		t.Fatalf("held motion in ModePrefix: drag=%v mode=%v sent=%q, want dragNone/ModePrefix/\\x1b[<32;7;4M", a.drag.kind, a.state.Mode, sent)
	}

	// Complete prefix+s to open Settings modal mid-drag: emits synthetic release immediately,
	// clears capture, and swallows subsequent still-held motion until release.
	sent = nil
	a.handleTcellEvent(context.Background(), tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalSettings {
		t.Fatalf("expected prefix+s to open settings modal, got %+v", a.state.Modal)
	}
	if a.mouseCapBtn != -1 || a.mouseCapPane != 0 || !a.mouseCapSwallow {
		t.Fatalf("expected modal open to clear capture and arm swallow, got capBtn=%d capPane=%d swallow=%v", a.mouseCapBtn, a.mouseCapPane, a.mouseCapSwallow)
	}
	if len(sent) != 1 || sent[0] != "\x1b[<0;7;4m" {
		t.Fatalf("expected synthetic release \\x1b[<0;7;4m on mid-drag modal open, got %q", sent)
	}
	// Still-held motion over the modal must be swallowed (must not click/dismiss modal or re-press).
	sent = nil
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(0, 0, tcell.Button1, tcell.ModNone)); dirty {
		t.Fatalf("swallowed still-held motion must return dirty=false")
	}
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalSettings || len(sent) != 0 {
		t.Fatalf("swallowed motion must not touch modal or forward press: modal=%+v sent=%q", a.state.Modal, sent)
	}
	// Release clears the swallow latch.
	a.handleMouse(context.Background(), tcell.NewEventMouse(0, 0, tcell.ButtonNone, tcell.ModNone))
	if a.mouseCapSwallow {
		t.Fatalf("release must clear mouseCapSwallow")
	}
	a.state.Modal = nil
	a.state.Mode = state.ModeNormal

	// 1b. Mode switch (prefix+a -> ModeNavigate) mid-drag emits synthetic release and swallows
	//     still-held motion (must NOT reset ModeNavigate back to Normal or send a phantom press).
	a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	sent = nil
	a.handleTcellEvent(context.Background(), tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleTcellEvent(context.Background(), tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone))
	if a.state.Mode != state.ModeNavigate || a.mouseCapBtn != -1 || len(sent) != 1 || sent[0] != "\x1b[<0;4;3m" {
		t.Fatalf("prefix+a mid-drag: mode=%v capBtn=%d sent=%q", a.state.Mode, a.mouseCapBtn, sent)
	}
	sent = nil
	a.handleMouse(context.Background(), tcell.NewEventMouse(x+2, y+1, tcell.Button1, tcell.ModNone))
	if a.state.Mode != state.ModeNavigate || a.drag.kind != dragNone || a.mouseCapBtn != -1 || len(sent) != 0 {
		t.Fatalf("held motion after prefix+a must be swallowed, got mode=%v drag=%v capBtn=%d sent=%q", a.state.Mode, a.drag.kind, a.mouseCapBtn, sent)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(x+2, y+1, tcell.ButtonNone, tcell.ModNone))
	a.state.Mode = state.ModeNormal

	// 1c. Modal opened externally (e.g. control socket) mid-drag: next held event emits synthetic release
	//     and is swallowed without clicking modal rows or backdrop.
	a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	sent = nil
	a.state.Modal = &state.ModalState{Kind: state.ModalHelp}
	a.handleMouse(context.Background(), tcell.NewEventMouse(0, 0, tcell.Button1, tcell.ModNone))
	if a.mouseCapBtn != -1 || !a.mouseCapSwallow || a.state.Modal == nil || len(sent) != 1 || sent[0] != "\x1b[<0;4;3m" {
		t.Fatalf("expected handleMouse modal guard to emit synthetic release and swallow, got capBtn=%d swallow=%v modal=%+v sent=%q", a.mouseCapBtn, a.mouseCapSwallow, a.state.Modal, sent)
	}
	a.handleMouse(context.Background(), tcell.NewEventMouse(0, 0, tcell.ButtonNone, tcell.ModNone))
	a.state.Modal = nil

	// 2. Press, then lose window focus mid-drag: emits synthetic release + arms swallow;
	//    focus-in clears swallow so a release lost while unfocused cannot eat the next real click.
	sent = nil
	a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	sent = nil
	a.handleTcellEvent(context.Background(), tcell.NewEventFocus(false))
	if a.mouseCapBtn != -1 || !a.mouseCapSwallow {
		t.Fatalf("expected focus loss to clear capture and arm swallow, got capBtn=%d swallow=%v", a.mouseCapBtn, a.mouseCapSwallow)
	}
	if len(sent) != 1 || sent[0] != "\x1b[<0;4;3m" {
		t.Fatalf("expected synthetic release \\x1b[<0;4;3m on focus loss, got %q", sent)
	}
	a.handleTcellEvent(context.Background(), tcell.NewEventFocus(true))
	if a.mouseCapSwallow {
		t.Fatalf("focus-in must clear mouseCapSwallow")
	}

	// 3. Unshifted WheelUp forwards to the mouse-tracking pane (does NOT scroll ship scrollback).
	sent = nil
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.WheelUp, tcell.ModNone)); dirty {
		t.Fatalf("forwarded wheel must return dirty=false")
	}
	if vt1.IsScrolled() {
		t.Fatalf("unshifted wheel on tracking pane should forward, not scroll ship scrollback")
	}
	if len(sent) != 1 || sent[0] != "\x1b[<64;4;3M" {
		t.Fatalf("unshifted WheelUp sent = %q, want \\x1b[<64;4;3M", sent)
	}

	// 4. Shift+WheelUp on non-alt mouse-tracking pane bypasses forwarding and scrolls ship scrollback (#40).
	sent = nil
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.WheelUp, tcell.ModShift)); !dirty {
		t.Fatalf("Shift+WheelUp scrolling ship scrollback must return dirty=true")
	}
	if len(sent) != 0 {
		t.Fatalf("Shift+WheelUp must NOT forward wheel to non-alt pane, got %q", sent)
	}
	if !vt1.IsScrolled() {
		t.Fatalf("Shift+WheelUp must scroll ship pane scrollback")
	}

	// Scroll back to bottom, then verify Shift+WheelLeft also bypasses on non-alt pane.
	vt1.ScrollToBottom()
	sent = nil
	a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.WheelLeft, tcell.ModShift))
	if len(sent) != 0 {
		t.Fatalf("Shift+WheelLeft must NOT forward horizontal wheel to non-alt pane, got %q", sent)
	}

	// 5. Shift+WheelUp on full-screen (alt-screen) mouse-tracking pane MUST still forward to app (r71 M2).
	vt1.Write([]byte("\x1b[?1049h\x1b[?1002;1006h"))
	sent = nil
	if dirty := a.handleMouse(context.Background(), tcell.NewEventMouse(x, y, tcell.WheelUp, tcell.ModShift)); dirty {
		t.Fatalf("alt-screen forwarded Shift+WheelUp must return dirty=false")
	}
	if len(sent) != 1 || sent[0] != "\x1b[<68;4;3M" {
		t.Fatalf("alt-screen Shift+WheelUp sent = %q, want \\x1b[<68;4;3M", sent)
	}
}

func TestHostGraphicsTransmitCoalescing(t *testing.T) {
	mgr := newHostGraphicsManager(nil, nil)

	// 1. a=t (ReplacesImage=true) followed by a=p (ReplacesImage=false) must NOT coalesce.
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 10, ReplacesImage: true, Payload: []byte("T10")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 10, ReplacesImage: false, Payload: []byte("P10")})
	if out := string(mgr.DrainForRender()); out != "T10P10" {
		t.Fatalf("a=t followed by a=p must stay ordered without coalescing, got %q", out)
	}

	// 2. Full-frame a=T coalesces prior a=T and a=f for the same HostID while preserving other IDs.
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 10, ReplacesImage: true, Payload: []byte("FRAME1")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 10, FrameNum: 1, Payload: []byte("ANIM1")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 11, ReplacesImage: true, Payload: []byte("OTHER11")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 10, ReplacesImage: true, Payload: []byte("FRAME2")})
	if out := string(mgr.DrainForRender()); out != "OTHER11FRAME2" {
		t.Fatalf("full-frame transmit coalescing = %q, want %q", out, "OTHER11FRAME2")
	}

	// 3. Placement delete (d=i) acts as an ordering barrier.
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 12, ReplacesImage: true, Payload: []byte("OLD12")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicPlacementDelete, HostID: 12, Payload: []byte("DEL12")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 12, ReplacesImage: true, Payload: []byte("NEW12")})
	if out := string(mgr.DrainForRender()); out != "OLD12DEL12NEW12" {
		t.Fatalf("must not coalesce across placement delete barrier, got %q", out)
	}

	// 4. Batches carrying SupersededIDs (embedded d=I frees) are never dropped.
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 13, ReplacesImage: true, SupersededIDs: []uint32{99}, Payload: []byte("WITH_DEL99")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicTransmit, HostID: 13, ReplacesImage: true, Payload: []byte("NEXT13")})
	if out := string(mgr.DrainForRender()); out != "WITH_DEL99NEXT13" {
		t.Fatalf("must not drop earlier batch carrying SupersededIDs, got %q", out)
	}

	// 5. F1 regression (M1): distinct dirty-rect a=f patches must not overwrite each other;
	//    an opaque/replace update (OpaqueAnim=true) to an earlier RectKey drops the old entry
	//    and appends at the end so overlapping rects paint in arrival order (Q before R).
	//    Alpha-blended (OpaqueAnim=false) patches never coalesce so composites stay exact.
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 14, FrameNum: 1, RectKey: [4]uint32{0, 0, 400, 200}, OpaqueAnim: true, Payload: []byte("TILE_P")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 14, FrameNum: 1, RectKey: [4]uint32{100, 100, 400, 200}, OpaqueAnim: true, Payload: []byte("TILE_Q")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 14, FrameNum: 1, RectKey: [4]uint32{0, 0, 400, 200}, OpaqueAnim: true, Payload: []byte("TILE_R")})
	if out := string(mgr.DrainForRender()); out != "TILE_QTILE_R" {
		t.Fatalf("F1 dirty-rect opaque a=f coalescing = %q, want %q", out, "TILE_QTILE_R")
	}
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 15, FrameNum: 1, RectKey: [4]uint32{0, 0, 10, 10}, OpaqueAnim: false, Payload: []byte("ALPHA1")})
	mgr.Enqueue(1, vt.HostGraphicBatch{Kind: vt.HostGraphicAnimFrame, HostID: 15, FrameNum: 1, RectKey: [4]uint32{0, 0, 10, 10}, OpaqueAnim: false, Payload: []byte("ALPHA2")})
	if out := string(mgr.DrainForRender()); out != "ALPHA1ALPHA2" {
		t.Fatalf("alpha-blended a=f must not coalesce, got %q", out)
	}
}

func TestDirectHostPlacementTilesSubCellOffsetsZIndexClippingAndModalHiding(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer vt1.Close()

	// 1. Render once to establish pane geometry.
	a.renderNow()
	if len(a.geom.Panes) == 0 {
		t.Fatalf("expected rendered pane geometry")
	}
	inner := a.geom.Panes[0].Inner
	sink.Reset()

	// 2. Emit terminal-browser style Patched mode inside Mode 2026:
	//    base z=0 image + overlapping z=1 tile with X=6, Y=12 sub-cell offsets extending past pane edge.
	vt1.Write([]byte("\x1b[?2026h"))
	vt1.Write([]byte("\x1b[1;1H\x1b_Ga=T,f=32,s=400,v=200,i=1,p=1,C=1,z=0,q=2;AAAA\x1b\\"))
	vt1.Write([]byte(fmt.Sprintf("\x1b[1;%dH\x1b_Ga=T,f=32,s=256,v=256,i=100001,p=1,C=1,z=1,X=6,Y=12,q=2;AAAA\x1b\\", inner.W)))
	// Held while Mode 2026 is open: neither uploads nor direct placements flush yet!
	a.renderNow()
	if got := sink.String(); got != "" {
		t.Fatalf("held Mode 2026 pane must not flush direct placements early, got %q", got)
	}

	// Close Mode 2026: uploads + DECSC + z=0 base + pixel-clipped z=1 tile + DECRC flush atomically!
	vt1.Write([]byte("\x1b[?2026l"))
	a.renderNow()
	out := sink.String()
	// Base z=0 placed at inner.X, inner.Y; tile z=1 placed at last col (availW = 10 - 6 = 4px clipped!).
	wantBaseCUP := fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=p,i=", inner.Y+1, inner.X+1)
	if !strings.Contains(out, wantBaseCUP) || !strings.Contains(out, ",p=1,C=1,z=0,q=2\x1b\\") {
		t.Fatalf("expected z=0 base direct placement at (%d,%d), got %q", inner.X+1, inner.Y+1, out)
	}
	wantTileCUP := fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=p,i=", inner.Y+1, inner.X+inner.W)
	if !strings.Contains(out, wantTileCUP) || !strings.Contains(out, ",p=1,C=1,X=6,Y=12,w=4,z=1,q=2\x1b\\") {
		t.Fatalf("expected pixel-clipped z=1 tile with X=6,Y=12,w=4, got %q", out)
	}
	if strings.Index(out, "z=0,q=2") > strings.Index(out, "z=1,q=2") {
		t.Fatalf("expected deterministic z-order (z=0 before z=1), got %q", out)
	}

	// 3. No-op frame emits ZERO bytes (directPlaced diff is empty).
	sink.Reset()
	a.renderNow()
	if got := sink.String(); got != "" {
		t.Fatalf("unchanged direct placements must emit 0 bytes, got %q", got)
	}

	// 4. Opening a modal hides direct placements via placement-only d=i (keeps image data in host);
	//    closing the modal restores them immediately without re-uploading a=t!
	a.state.Modal = &state.ModalState{Kind: state.ModalHelp}
	a.renderNow()
	hideOut := sink.String()
	if !strings.Contains(hideOut, "a=d,d=i,i=") || strings.Contains(hideOut, "a=d,d=I,i=") {
		t.Fatalf("opening modal must emit placement-only d=i (never d=I), got %q", hideOut)
	}
	sink.Reset()
	a.state.Modal = nil
	a.renderNow()
	restoreOut := sink.String()
	if !strings.Contains(restoreOut, ",p=1,C=1,z=0,q=2\x1b\\") || strings.Contains(restoreOut, "a=t,") {
		t.Fatalf("closing modal must re-place without re-uploading, got %q", restoreOut)
	}

	// 5. Deleting tile 100001 (a=d,d=i,i=100001,p=1) removes ONLY tile 100001 while leaving z=0 base untouched.
	sink.Reset()
	vt1.Write([]byte("\x1b_Ga=d,d=i,i=100001,p=1,q=2\x1b\\"))
	a.renderNow()
	if len(a.directPlaced) != 1 {
		t.Fatalf("expected base placement to remain after deleting tile 100001, got %d placed", len(a.directPlaced))
	}

	// 6. D5 regression (M1): direct placement with NO client p= (p=0) emits SyntheticDefaultHostPlacementID
	//    so re-placing after a layout/sidebar shift replaces in place with zero ghost copies.
	sink.Reset()
	vt1.Write([]byte("\x1b[2;2H\x1b_Ga=T,i=7,f=24,s=20,v=20,C=1;AAAA\x1b\\"))
	a.renderNow()
	d5Out := sink.String()
	wantSynthP := fmt.Sprintf(",p=%d,C=1", vt.SyntheticDefaultHostPlacementID)
	if !strings.Contains(d5Out, wantSynthP) {
		t.Fatalf("D5 regression: direct placement with p=0 must emit synthetic non-zero %q, got %q", wantSynthP, d5Out)
	}

	// 7. R1 regression (M4): scaled c=/r= direct placement that FITS inside pane must NOT be
	//    cropped in source pixels (no w=170 when s=1000, c=10 fits in remCols>=10); when clamped
	//    against the pane edge, source crop scales proportionally (effW * remCols / cols).
	sink.Reset()
	vt1.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=8,f=24,s=1000,v=100,c=10,r=1,C=1;AAAA\x1b\\"))
	a.renderNow()
	r1FitOut := sink.String()
	if strings.Contains(r1FitOut, ",w=") || !strings.Contains(r1FitOut, ",c=10,r=1,q=2\x1b\\") {
		t.Fatalf("R1 regression: fitting scaled placement c=10,r=1 must not crop source pixels, got %q", r1FitOut)
	}
	sink.Reset()
	// Place c=10 starting 5 cols from right edge -> remCols=5, so cols clamps to 5 and w scales 1000*5/10 = 500!
	vt1.Write([]byte(fmt.Sprintf("\x1b[1;%dH\x1b_Ga=T,i=9,f=24,s=1000,v=100,c=10,r=1,C=1;AAAA\x1b\\", inner.W-4)))
	a.renderNow()
	r1ClipOut := sink.String()
	if !strings.Contains(r1ClipOut, ",w=500,c=5,r=1,q=2\x1b\\") {
		t.Fatalf("R1 regression: clamped scaled placement should emit proportional w=500,c=5,r=1, got %q", r1ClipOut)
	}
}

func TestGraphicsSettingsToggleShutdownRemoteAndIdleEviction(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.CoreConnected = true
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "remote/t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	vt1 := attachTestPaneForGraphics(a, p1.ID, "t1")
	vt2 := attachTestPaneForGraphics(a, p2.ID, "remote/t2")

	// 1. Remote pane stays disabled even when HostKittyGraphics=true and graphics="auto".
	var remoteReplies [][]byte
	vt2.SetGraphicsReplyHandler(func(b []byte) { remoteReplies = append(remoteReplies, b) })
	vt2.Write([]byte("\x1b_Gi=1,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	if len(remoteReplies) != 0 {
		t.Fatalf("remote pane must not reply to Kitty graphics query, got %q", remoteReplies)
	}

	// 2. Local pane uploads image; toggling Settings "graphics" to "off" emits scoped d=I (NEVER d=A/d=a)
	//    and silences subsequent a=q queries.
	vt1.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=10,v=20,c=1,r=1;AAAA\x1b\\"))
	a.renderNow()
	sink.Reset()

	// Cycle "graphics" via Settings modal adjustSettingRow: auto -> all -> off.
	m := &state.ModalState{Kind: state.ModalSettings, Query: "graphics", Selected: 0}
	a.adjustSettingRow(context.Background(), m, 1)
	if a.cfg.Graphics != "all" {
		t.Fatalf("cfg.Graphics = %q, want all", a.cfg.Graphics)
	}
	a.adjustSettingRow(context.Background(), m, 1)
	if a.cfg.Graphics != "off" {
		t.Fatalf("cfg.Graphics = %q, want off", a.cfg.Graphics)
	}
	a.renderNow()
	offOut := sink.String()
	if !strings.Contains(offOut, "a=d,d=I,i=") {
		t.Fatalf("toggling graphics=off should emit scoped d=I delete, got %q", offOut)
	}
	if strings.Contains(offOut, "d=A") || strings.Contains(offOut, "d=a") {
		t.Fatalf("toggling graphics=off must NEVER emit global d=a/d=A, got %q", offOut)
	}
	var localReplies [][]byte
	vt1.SetGraphicsReplyHandler(func(b []byte) { localReplies = append(localReplies, b) })
	vt1.Write([]byte("\x1b_Gi=2,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	if len(localReplies) != 0 {
		t.Fatalf("disabled graphics=off pane must stay silent on a=q, got %q", localReplies)
	}

	// 3. Re-enable "auto", upload image, and verify App.shutdown() emits scoped d=I directly before Fini.
	a.adjustSettingRow(context.Background(), m, 1)
	if a.cfg.Graphics != "auto" {
		t.Fatalf("cfg.Graphics = %q, want auto", a.cfg.Graphics)
	}
	vt1.Write([]byte("\x1b_Ga=T,U=1,i=3,f=24,s=10,v=20,c=1,r=1;AAAA\x1b\\"))
	a.renderNow()
	sink.Reset()
	a.shutdown()
	shutOut := sink.String()
	if !strings.Contains(shutOut, "a=d,d=I,i=") || strings.Contains(shutOut, "d=A") {
		t.Fatalf("App.shutdown() expected scoped d=I delete (no d=A), got %q", shutOut)
	}
}

func TestEvictIdleBackgroundRuntimesProtectsGraphicsPanes(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	a.state.CoreConnected = true
	a.state.AddWorkspace("repo", "/srv/repo", "", "t0")
	a.state.Terminals["t0"] = &hc.Terminal{Address: "t0", State: "live"}
	_, p0, _ := a.state.FindPaneByTerminal("t0")
	attachTestPaneForGraphics(a, p0.ID, "t0")

	now := time.Now()
	stale := now.Add(-10 * time.Minute)
	// Create 5 idle background panes with active Kitty graphics (oldest = pane 101, newest = pane 105).
	for i := 1; i <= 5; i++ {
		pid := layout.PaneID(100 + i)
		addr := fmt.Sprintf("bg%d", i)
		a.state.Terminals[addr] = &hc.Terminal{Address: addr, State: "live"}
		pvt := attachTestPaneForGraphics(a, pid, addr)
		pvt.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=10,v=20,c=1,r=1;AAAA\x1b\\"))
		a.runtimesMu.Lock()
		a.runtimes[pid].lastViewedAt = stale.Add(time.Duration(i) * time.Second)
		a.runtimesMu.Unlock()
	}

	a.evictIdleBackgroundRuntimes(now)

	// Newest 4 graphics panes (102..105) must survive; 5th oldest (101) is evicted!
	a.runtimesMu.RLock()
	_, hasOldest := a.runtimes[101]
	kept := 0
	for i := 2; i <= 5; i++ {
		if _, ok := a.runtimes[layout.PaneID(100+i)]; ok {
			kept++
		}
	}
	a.runtimesMu.RUnlock()
	if hasOldest {
		t.Errorf("expected 5th oldest graphics pane (101) to be evicted past cap=4")
	}
	if kept != maxProtectedGraphicsBgPanes {
		t.Errorf("kept %d graphics background panes, want %d", kept, maxProtectedGraphicsBgPanes)
	}
	a.shutdown()
}

func TestLiveHCKittyGraphicsQueryRoundTrip(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-gfx-")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{HCBinary: hcPath, Session: session, ExtraEnv: env})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	cfgPath := filepath.Join(tmpDir, "ship-config.toml")
	if err := os.WriteFile(cfgPath, []byte("graphics = \"auto\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cell := [2]uint32{10, 20}
	a := New(sim, client, Options{
		ConfigPath:        cfgPath,
		InitialCwd:        tmpDir,
		HostDisplay:       hc.Display{Cell: &cell},
		HostKittyGraphics: true,
	})
	runCtx, runCancel := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() { doneCh <- a.Run(runCtx) }()
	defer func() {
		runCancel()
		<-doneCh
	}()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}

	waitFor("initial workspace", func() bool {
		okCh := make(chan bool, 1)
		a.post(func() {
			ws, tab, p := a.state.FocusedPane()
			okCh <- ws != nil && tab != nil && p != nil
		})
		return <-okCh
	})

	// Spawn a split pane that sleeps briefly so ship attaches, then sends Kitty a=q + DA1 fence.
	spawnProbe := func(outFile string, focus bool) {
		t.Helper()
		script := fmt.Sprintf(
			"stty raw -echo; sleep 0.35; printf '\\033_Gi=31,a=q,t=d,f=24,s=1,v=1;AAAA\\033\\\\\\033[c'; sleep 0.4; dd bs=256 count=1 iflag=nonblock > %q 2>/dev/null || true; sleep 1",
			outFile,
		)
		ch := make(chan error, 1)
		a.post(func() {
			ws, tab, prevPane := a.state.FocusedPane()
			term, err := a.spawnTerminalFor(runCtx, tmpDir, "", ws.SourceSpaceID, tab.SourceTabID, []string{"sh", "-c", script}, "", 80, 24)
			if err != nil {
				ch <- err
				return
			}
			a.state.SplitFocusedPane(layout.SplitVertical, term.Address)
			if !focus && prevPane != nil {
				tab.Layout.SetFocus(prevPane.ID)
			}
			a.recomputeAndSync(runCtx)
			ch <- nil
		})
		if err := <-ch; err != nil {
			t.Fatalf("spawnProbe failed: %v", err)
		}
	}

	// 1. Focused split pane receives \x1b_Gi=31;OK\x1b\\ + DA1.
	focusedFile := filepath.Join(tmpDir, "focused.bin")
	spawnProbe(focusedFile, true)
	waitFor("focused Kitty a=q OK + DA1", func() bool {
		b, _ := os.ReadFile(focusedFile)
		return bytes.Contains(b, []byte("\x1b_Gi=31;OK\x1b\\")) && bytes.Contains(b, []byte("\x1b[?"))
	})

	// 2. Unfocused split pane ALSO receives \x1b_Gi=31;OK\x1b\\ + DA1.
	unfocusedFile := filepath.Join(tmpDir, "unfocused.bin")
	spawnProbe(unfocusedFile, false)
	waitFor("unfocused Kitty a=q OK + DA1", func() bool {
		b, _ := os.ReadFile(unfocusedFile)
		return bytes.Contains(b, []byte("\x1b_Gi=31;OK\x1b\\")) && bytes.Contains(b, []byte("\x1b[?"))
	})

	// 3. When graphics="off", pane receives ONLY DA1 and NO Kitty OK reply.
	offDone := make(chan struct{})
	a.post(func() {
		a.cfg.Graphics = "off"
		a.applyGraphicsConfigChange()
		close(offDone)
	})
	<-offDone

	offFile := filepath.Join(tmpDir, "off.bin")
	spawnProbe(offFile, true)
	waitFor("graphics=off DA1 only", func() bool {
		b, _ := os.ReadFile(offFile)
		return bytes.Contains(b, []byte("\x1b[?"))
	})
	if b, _ := os.ReadFile(offFile); bytes.Contains(b, []byte("_Gi=31;OK")) {
		t.Fatalf("graphics=off must not reply OK to a=q, got %q", string(b))
	}
}

func TestGraphicsConfigAllEnablesRemoteInlineOnlyAndDisablesShm(t *testing.T) {
	a, _ := newTestAppForGraphics(t, true)
	a.opts.HostKittyShm = true

	if !a.graphicsEnabledForAddr("t1") {
		t.Fatal("auto should enable local pane")
	}
	if a.graphicsEnabledForAddr("box/t1") {
		t.Fatal("auto must keep remote pane disabled")
	}
	if a.graphicsShmEnabledForAddr("box/t1") {
		t.Fatal("auto must keep remote shm disabled")
	}

	localVT := vt.NewPaneVT(80, 24, 100)
	defer localVT.Close()
	remoteVT := vt.NewPaneVT(80, 24, 100)
	defer remoteVT.Close()
	var remoteReplies []string
	remoteVT.SetGraphicsReplyHandler(func(b []byte) { remoteReplies = append(remoteReplies, string(b)) })

	a.runtimes[1] = &paneRuntime{paneID: 1, addr: "t1", vt: localVT}
	a.runtimes[2] = &paneRuntime{paneID: 2, addr: "box/t1", vt: remoteVT}
	a.configurePaneGraphics(1, "t1", localVT)
	a.configurePaneGraphics(2, "box/t1", remoteVT)

	// Switch to graphics="all": remote pane enables inline t=d ONLY, never t=s.
	a.cfg.Graphics = "all"
	a.applyGraphicsConfigChange()

	if !a.graphicsEnabledForAddr("box/t1") {
		t.Fatal("all should enable remote pane inline graphics")
	}
	if a.graphicsShmEnabledForAddr("box/t1") {
		t.Fatal("all must NEVER enable t=s shm on remote panes")
	}

	remoteVT.Write([]byte("\x1b_Gi=10,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	remoteVT.Write([]byte("\x1b_Gi=11,a=q,t=s,f=32,s=1,v=1;L3Rlc3Q=\x1b\\"))
	if len(remoteReplies) != 2 || remoteReplies[0] != "\x1b_Gi=10;OK\x1b\\" || !strings.Contains(remoteReplies[1], "ENOTSUP") {
		t.Fatalf("remote pane replies under graphics=all = %v, want [OK, ENOTSUP]", remoteReplies)
	}

	// Upload one image on local pane and one on remote pane.
	localVT.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=1,v=1,c=1,r=1;AAAA\x1b\\"))
	remoteVT.Write([]byte("\x1b_Ga=T,U=1,i=2,f=24,s=1,v=1,c=1,r=1;BBBB\x1b\\"))
	_ = a.gfxMgr.DrainForRender()
	if got := a.gfxMgr.ResidentCount(); got != 2 {
		t.Fatalf("ResidentCount = %d, want 2", got)
	}

	// Switch back "all" -> "auto": remote pane disabled & deleted via scoped d=I, local stays resident.
	a.cfg.Graphics = "auto"
	a.applyGraphicsConfigChange()
	wire := string(a.gfxMgr.DrainForRender())
	if !strings.Contains(wire, "\x1b_Ga=d,d=I,i=") {
		t.Fatalf("switching all->auto must emit scoped d=I for remote pane, got %q", wire)
	}
	if got := a.gfxMgr.ResidentCount(); got != 1 {
		t.Fatalf("local image should stay resident after all->auto, ResidentCount = %d", got)
	}
	if !localVT.HasGraphicsImages() || remoteVT.HasGraphicsImages() {
		t.Fatalf("expected local active=%v remote active=%v, want true/false", localVT.HasGraphicsImages(), remoteVT.HasGraphicsImages())
	}
}

func TestRehydrateGraphicsAfterResume(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	pvt := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer pvt.Close()

	// Static C=0 inline image (retained) + direct C=1 streaming image (not retained).
	pvt.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=10,v=20;AAAA\x1b\\"))
	pvt.Write([]byte("\x1b[4;1H\x1b_Ga=T,i=2,f=24,s=10,v=20,C=1;BBBB\x1b\\"))
	a.renderNow()
	sink.Reset()
	if len(a.directPlaced) != 1 {
		t.Fatalf("expected 1 direct placement before suspend, got %d", len(a.directPlaced))
	}

	// Simulate $EDITOR Suspend/Resume clearing the outer alt screen.
	a.rehydrateGraphicsAfterResume()

	if len(a.directPlaced) != 0 {
		t.Fatalf("directPlaced must be cleared on resume, got %d", len(a.directPlaced))
	}
	a.renderNow()
	wire := sink.String()
	if !strings.Contains(wire, ";AAAA\x1b\\") || !strings.Contains(wire, "a=p,U=1,i=") {
		t.Fatalf("expected retained static image re-uploaded after resume, got %q", wire)
	}
	if strings.Contains(wire, ";BBBB\x1b\\") {
		t.Fatalf("non-retained direct C=1 image must not re-upload, got %q", wire)
	}
	if dps := pvt.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("non-retained direct C=1 placement must be evicted after resume, got %+v", dps)
	}
	if got := a.gfxMgr.ResidentCount(); got != 1 {
		t.Fatalf("ResidentCount after rehydration = %d, want 1", got)
	}
}

func TestReconcileDirectGraphicsToastAndDiagnosticOverlayClipping(t *testing.T) {
	a, sink := newTestAppForGraphics(t, true)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	pvt := attachTestPaneForGraphics(a, p1.ID, "t1")
	defer pvt.Close()

	// Layout: screen is 80x24; hide sidebar so TerminalArea is predictable.
	a.state.SidebarVisible = false
	a.renderNow()
	if len(a.geom.Panes) != 1 {
		t.Fatalf("expected 1 pane, got %d", len(a.geom.Panes))
	}
	inner := a.geom.Panes[0].Inner
	// Resize VT to match pane inner dimensions (cw=10, ch=20 from newTestAppForGraphics).
	pvt.Resize(inner.W, inner.H)
	fullH := inner.H * 20

	// 1. Unscaled full-pane z=0 direct placement (terminal-browser style):
	//    When a toast appears near the bottom, crop vertically above ToastRect.Y instead of blanking.
	pvt.Write([]byte(fmt.Sprintf("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=%d,v=%d,C=1,z=0;AAAA\x1b\\", inner.W*10, fullH)))
	a.renderNow()
	sink.Reset()

	a.state.SetToast("Copied!", false, 5*time.Second)
	a.renderNow()
	if a.geom.ToastRect.Empty() {
		t.Fatal("expected geom.ToastRect to be populated while toast is active")
	}
	wantCropH := (a.geom.ToastRect.Y - inner.Y) * 20
	if wantCropH <= 0 || wantCropH >= fullH {
		t.Fatalf("unexpected toast geometry: inner=%+v toast=%+v", inner, a.geom.ToastRect)
	}
	wire := sink.String()
	if !strings.Contains(wire, fmt.Sprintf(",h=%d,", wantCropH)) {
		t.Fatalf("expected full-pane z=0 image to crop above toast (h=%d), got %q", wantCropH, wire)
	}
	if len(a.directPlaced) != 1 {
		t.Fatalf("cropped image should stay placed, directPlaced=%d", len(a.directPlaced))
	}

	// Clearing toast restores full uncropped height.
	sink.Reset()
	a.state.Toast = nil
	a.renderNow()
	if !a.geom.ToastRect.Empty() {
		t.Fatalf("expected empty ToastRect after clear, got %+v", a.geom.ToastRect)
	}
	wire = sink.String()
	if strings.Contains(wire, fmt.Sprintf(",h=%d,", wantCropH)) || !strings.Contains(wire, "a=p,i=") {
		t.Fatalf("expected uncropped re-place after toast clear, got %q", wire)
	}

	// 2. Scaled c=/r= z=0 image overlapping toast: proportionally cropped (r= and h=).
	//    Deep background z=-1073741825 (< INT32_MIN/2, below non-default cell bg): stays placed.
	//    Mid-background z=-1 (between INT32_MIN/2 and -1, draws ABOVE toast bg): hidden.
	//    Small z=0 image starting AT ToastRect.Y overlapping horizontally: hidden (d=i).
	//    Small z=0 image starting AT ToastRect.Y to the LEFT of toast: stays placed.
	//    Aspect-only c= (no r=) z=0 image overlapping toast: hidden cleanly.
	pvt.Write([]byte("\x1b_Ga=d,d=I,i=1\x1b\\"))
	a.renderNow()

	// Probe toast geometry once to place images accurately around it.
	a.state.SetToast("Toast overlap test", false, 5*time.Second)
	a.renderNow()
	tr := a.geom.ToastRect
	a.state.Toast = nil
	a.renderNow()
	toastPaneRow := tr.Y - inner.Y
	toastPaneCol := tr.X - inner.X
	if toastPaneCol < 4 || toastPaneRow < 6 {
		t.Fatalf("unexpected toast pane offset col=%d row=%d (inner=%+v tr=%+v)", toastPaneCol, toastPaneRow, inner, tr)
	}

	scaledStartRow := toastPaneRow - 4 // 4 rows above toast, height 8 -> overlaps toast!
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,i=2,f=24,s=200,v=160,c=20,r=8,C=1,z=0;AAAA\x1b\\", scaledStartRow+1, toastPaneCol+1)))
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,i=3,f=24,s=100,v=40,C=1,z=-1073741825;AAAA\x1b\\", toastPaneRow+1, toastPaneCol+1)))
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,i=4,f=24,s=50,v=20,C=1,z=0;AAAA\x1b\\", toastPaneRow+1, toastPaneCol+1)))
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;1H\x1b_Ga=T,i=5,f=24,s=20,v=20,C=1,z=0;AAAA\x1b\\", toastPaneRow+1)))
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,i=6,f=24,s=200,v=200,c=20,C=1,z=0;AAAA\x1b\\", scaledStartRow+1, toastPaneCol+1)))
	pvt.Write([]byte(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,i=7,f=24,s=50,v=20,C=1,z=-1;AAAA\x1b\\", toastPaneRow+1, toastPaneCol+1)))
	a.renderNow()
	if len(a.directPlaced) != 6 {
		t.Fatalf("expected 6 direct placements before toast, got %d", len(a.directPlaced))
	}
	// Resolve host IDs per pane image ID.
	hostByPaneID := make(map[uint32]uint32)
	for _, dp := range pvt.DirectPlacementsSnapshot() {
		hostByPaneID[dp.PaneID] = dp.HostID
	}

	sink.Reset()
	a.state.SetToast("Toast overlap test", false, 5*time.Second)
	a.renderNow()
	wire = sink.String()

	isPlaced := func(paneID uint32) (placedDirectState, bool) {
		hid := hostByPaneID[paneID]
		for k, st := range a.directPlaced {
			if k.hostID == hid {
				return st, true
			}
		}
		return placedDirectState{}, false
	}

	if st2, ok := isPlaced(2); !ok || st2.rows != 4 || st2.srcH != 80 {
		t.Fatalf("scaled i=2 should crop to rows=4 srcH=80 above toast, got ok=%v st=%+v", ok, st2)
	}
	if _, ok := isPlaced(3); !ok {
		t.Fatal("deep-background z=-1073741825 image i=3 must remain placed behind toast background")
	}
	if _, ok := isPlaced(7); ok {
		t.Fatal("z=-1 image i=7 draws above non-default toast background and must be hidden while toast is active")
	}
	if _, ok := isPlaced(4); ok {
		t.Fatal("z=0 image i=4 starting on toast row must be hidden while toast is active")
	}
	if !strings.Contains(wire, fmt.Sprintf("a=d,d=i,i=%d", hostByPaneID[4])) {
		t.Fatalf("expected placement-only d=i delete for hidden i=4, got %q", wire)
	}
	if _, ok := isPlaced(5); !ok {
		t.Fatal("z=0 image i=5 horizontally left of toast must remain placed")
	}
	if _, ok := isPlaced(6); ok {
		t.Fatal("aspect-only c= z=0 image i=6 overlapping toast must be hidden cleanly")
	}

	// Clearing toast restores all 6 placements back to their pre-toast pane-clamped state.
	a.state.Toast = nil
	a.renderNow()
	if len(a.directPlaced) != 6 {
		t.Fatalf("expected all 6 placements restored after toast clears, got %d", len(a.directPlaced))
	}
	wantRows := uint32(min(8, inner.H-scaledStartRow))
	wantSrcH := uint32(0)
	if wantRows < 8 {
		wantSrcH = uint32(160 * uint64(wantRows) / 8)
	}
	if st2, ok := isPlaced(2); !ok || st2.rows != wantRows || st2.srcH != wantSrcH {
		t.Fatalf("scaled i=2 should restore to rows=%d srcH=%d, got ok=%v st=%+v", wantRows, wantSrcH, ok, st2)
	}

	// 3. ConfigDiagnostic top-right banner populates geom.DiagnosticRect, and any
	//    DiagnosticRect overlapping a pane's inner area hides only the overlapping
	//    right-pane z=0 image while leaving the non-overlapping left-pane image visible.
	pvt.Write([]byte("\x1b[2J"))
	a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p2, _ := a.state.FindPaneByTerminal("t2")
	pvt2 := attachTestPaneForGraphics(a, p2.ID, "t2")
	defer pvt2.Close()
	a.renderNow()
	if len(a.geom.Panes) != 2 {
		t.Fatalf("expected 2 split panes, got %d", len(a.geom.Panes))
	}
	pvt.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=10,f=24,s=100,v=40,C=1,z=0;AAAA\x1b\\"))
	pvt2.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=11,f=24,s=400,v=40,C=1,z=0;AAAA\x1b\\"))
	a.renderNow()
	if len(a.directPlaced) != 2 {
		t.Fatalf("expected 2 split-pane placements before diagnostic, got %d", len(a.directPlaced))
	}

	a.state.ConfigDiagnostic = "bad key"
	a.renderNow()
	if a.geom.DiagnosticRect.Empty() {
		t.Fatal("expected geom.DiagnosticRect to be populated")
	}

	// Simulate a DiagnosticRect overlapping the top-right of the right pane's inner rect
	// (e.g. borderless/headerless layout) and verify only the overlapping pane hides.
	geomWithInnerDiag := a.geom
	p2Inner := a.geom.Panes[1].Inner
	geomWithInnerDiag.DiagnosticRect = layout.Rect{X: p2Inner.X + p2Inner.W - 17, Y: p2Inner.Y, W: 17, H: 1}
	preDel, _ := a.ReconcileDirectGraphics(geomWithInnerDiag)
	if !strings.Contains(string(preDel), "a=d,d=i,i=") {
		t.Fatalf("expected placement-only d=i delete for right-pane image under DiagnosticRect, got %q", string(preDel))
	}
	var leftPlaced, rightPlaced bool
	for k := range a.directPlaced {
		if k.paneID == p1.ID {
			leftPlaced = true
		}
		if k.paneID == p2.ID {
			rightPlaced = true
		}
	}
	if !leftPlaced || rightPlaced {
		t.Fatalf("expected leftPlaced=true rightPlaced=false under inner DiagnosticRect, got left=%v right=%v (diag=%+v panes=%+v)", leftPlaced, rightPlaced, geomWithInnerDiag.DiagnosticRect, geomWithInnerDiag.Panes)
	}

	// Clearing diagnostic restores right-pane placement.
	a.state.ConfigDiagnostic = ""
	a.renderNow()
	if !a.geom.DiagnosticRect.Empty() {
		t.Fatalf("expected empty DiagnosticRect after clear, got %+v", a.geom.DiagnosticRect)
	}
	if len(a.directPlaced) != 2 {
		t.Fatalf("expected both split-pane placements restored after diagnostic clears, got %d", len(a.directPlaced))
	}
}
