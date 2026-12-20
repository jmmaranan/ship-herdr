package vt

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/gdamore/tcell/v2"
)

func TestPaneVTWriteScrollbackExtractAndSearch(t *testing.T) {
	p := NewPaneVT(40, 5, 100)
	defer p.Close()

	// Write enough lines to push into scrollback, including win32-input sequences that must be stripped.
	p.Write([]byte("\x1b[?9001h"))
	for i := 1; i <= 12; i++ {
		p.Write([]byte(fmt.Sprintf("line-%02d hello world\r\n", i)))
	}
	p.Write([]byte("\x1b[?9001l"))

	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected non-empty scrollback")
	}
	if total := p.TotalLines(); total < 12 {
		t.Fatalf("expected at least 12 total lines, got %d", total)
	}

	// Search forward and backward across scrollback + screen.
	row, col, ok := p.Search("line-03", 0, -1, true)
	if !ok {
		t.Fatalf("expected to find line-03 in scrollback")
	}
	if got := p.LineText(row); !strings.Contains(got, "line-03") || col != 0 {
		t.Fatalf("unexpected match row=%d col=%d text=%q", row, col, got)
	}

	// Extract selection.
	sel := p.ExtractSelection(row, 0, row, 6, false)
	if sel != "line-03" {
		t.Fatalf("expected 'line-03', got %q", sel)
	}
	lineSel := p.ExtractSelection(row, 2, row, 3, true)
	if lineSel != "line-03 hello world" {
		t.Fatalf("expected full line in lineMode, got %q", lineSel)
	}

	// Scroll up and back to bottom.
	p.ScrollBy(5)
	if p.ScrollOffset() == 0 {
		t.Fatalf("expected positive scroll offset")
	}
	p.ScrollToBottom()
	if p.ScrollOffset() != 0 {
		t.Fatalf("expected scroll offset 0 after ScrollToBottom")
	}
}

func TestEncodeKey(t *testing.T) {
	cases := []struct {
		name string
		ev   *tcell.EventKey
		want string
	}{
		{"rune", tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone), "a"},
		{"alt-rune", tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModAlt), "\x1bx"},
		{"ctrl-c", tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModCtrl), "\x03"},
		{"enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), "\r"},
		{"up", tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone), "\x1b[A"},
		{"ctrl-right", tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModCtrl), "\x1b[1;5C"},
		{"backtab", tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModNone), "\x1b[Z"},
		{"f5", tcell.NewEventKey(tcell.KeyF5, 0, tcell.ModNone), "\x1b[15~"},
	}
	for _, tc := range cases {
		if got := string(EncodeKey(tc.ev)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestKittyKeyboardStackModifyOtherKeysAndQueryReply(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()

	replies := make(chan string, 8)
	p.DrainReplies(func(b []byte) {
		replies <- string(b)
	})

	// Push flags=1 across split chunks to verify carry buffering.
	p.Write([]byte("\x1b[>1"))
	p.Write([]byte("u"))
	if kf, mok := p.KeyboardState(); kf != 1 || mok != 0 {
		t.Fatalf("after push 1: got (%d, %d), want (1, 0)", kf, mok)
	}

	// Query CSI ? u must reply with CSI ? 1 u.
	p.Write([]byte("\x1b[?u"))
	select {
	case got := <-replies:
		if got != "\x1b[?1u" {
			t.Fatalf("kitty query reply = %q, want %q", got, "\x1b[?1u")
		}
	default:
		t.Fatalf("expected immediate kitty query reply")
	}

	// Push 9 on main, switch to alt screen (separate stack), push 3, return to main.
	p.Write([]byte("\x1b[>9u"))
	if kf, _ := p.KeyboardState(); kf != 9 {
		t.Fatalf("after push 9: got %d, want 9", kf)
	}
	p.Write([]byte("\x1b[?1049h"))
	if kf, _ := p.KeyboardState(); kf != 0 {
		t.Fatalf("fresh alt screen stack should be 0, got %d", kf)
	}
	p.Write([]byte("\x1b[>3u"))
	if kf, _ := p.KeyboardState(); kf != 3 {
		t.Fatalf("alt screen push 3: got %d, want 3", kf)
	}

	// Mode 2031 color scheme updates & Mode 2048 in-band resize tracking + DECSTR soft reset.
	if p.InBandResizeEnabled() || p.ColorSchemeUpdatesEnabled() {
		t.Fatalf("expected Modes 2031/2048 initially disabled")
	}
	p.Write([]byte("\x1b[?2026h\x1b[?2031;2048h"))
	if !p.InBandResizeEnabled() || !p.ColorSchemeUpdatesEnabled() {
		t.Fatalf("expected Modes 2031 & 2048 enabled after CSI ? 2031;2048 h (2031=%v 2048=%v)", p.ColorSchemeUpdatesEnabled(), p.InBandResizeEnabled())
	}
	p.Write([]byte("\x1b[?2031l\x1b[?2048l"))
	if p.InBandResizeEnabled() || p.ColorSchemeUpdatesEnabled() {
		t.Fatalf("expected Modes 2031 & 2048 disabled after l (2031=%v 2048=%v)", p.ColorSchemeUpdatesEnabled(), p.InBandResizeEnabled())
	}
	p.Write([]byte("\x1b[?2031h\x1b[?2048h"))
	p.Write([]byte("\x1b[!p"))
	if p.InBandResizeEnabled() || p.ColorSchemeUpdatesEnabled() {
		t.Fatalf("expected DECSTR (CSI ! p) to reset Modes 2031 & 2048 (2031=%v 2048=%v)", p.ColorSchemeUpdatesEnabled(), p.InBandResizeEnabled())
	}
	if kf, mok := p.KeyboardState(); kf != 0 || mok != 0 {
		t.Fatalf("expected DECSTR to reset keyboard modes, got (%d, %d)", kf, mok)
	}
	// Restore alt+kitty state for the remainder of the test.
	p.Write([]byte("\x1b[>1u\x1b[>9u\x1b[?1049h\x1b[>3u"))
	p.Write([]byte("\x1b[?1049l"))
	if kf, _ := p.KeyboardState(); kf != 9 {
		t.Fatalf("leaving alt screen should restore main stack 9, got %d", kf)
	}

	// Pop 1 -> back to 1; set/or/andnot via CSI = flags;mode u.
	p.Write([]byte("\x1b[<1u"))
	if kf, _ := p.KeyboardState(); kf != 1 {
		t.Fatalf("after pop 1: got %d, want 1", kf)
	}
	p.Write([]byte("\x1b[=5;1u\x1b[=2;2u\x1b[=1;3u"))
	if kf, _ := p.KeyboardState(); kf != 6 {
		t.Fatalf("after set/or/clear: got %d, want 6", kf)
	}

	// XTerm modifyOtherKeys tracking.
	p.Write([]byte("\x1b[>4;2m"))
	if _, mok := p.KeyboardState(); mok != 2 {
		t.Fatalf("after modifyOtherKeys=2: got %d, want 2", mok)
	}
	p.Write([]byte("\x1b[>4;0m"))
	if _, mok := p.KeyboardState(); mok != 0 {
		t.Fatalf("after modifyOtherKeys=0: got %d, want 0", mok)
	}
}

func TestEncodeKeyWithModeShiftCtrlAltEnterAndTab(t *testing.T) {
	cases := []struct {
		name       string
		ev         *tcell.EventKey
		kittyFlags uint8
		modOther   uint8
		want       string
	}{
		{"kitty shift+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModShift), 1, 0, "\x1b[13;2u"},
		{"kitty ctrl+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModCtrl), 1, 0, "\x1b[13;5u"},
		{"kitty alt+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModAlt), 1, 0, "\x1b[13;3u"},
		{"kitty plain enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), 1, 0, "\r"},
		{"kitty shift+tab", tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModNone), 1, 0, "\x1b[9;2u"},
		{"kitty alt+backspace", tcell.NewEventKey(tcell.KeyBackspace2, 0, tcell.ModAlt), 1, 0, "\x1b[127;3u"},
		{"kitty escape", tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone), 1, 0, "\x1b[27u"},
		{"mok2 shift+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModShift), 0, 2, "\x1b[27;2;13~"},
		{"mok2 ctrl+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModCtrl), 0, 2, "\x1b[27;5;13~"},
		{"legacy shift+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModShift), 0, 0, "\x1b[27;2;13~"},
		{"legacy ctrl+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModCtrl), 0, 0, "\x1b[27;5;13~"},
		{"legacy alt+enter", tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModAlt), 0, 0, "\x1b\r"},
		{"legacy shift+tab", tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModNone), 0, 0, "\x1b[Z"},
	}
	for _, tc := range cases {
		if got := string(EncodeKeyWithMode(tc.ev, tc.kittyFlags, tc.modOther)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPaneVTTailLines(t *testing.T) {
	p := NewPaneVT(40, 5, 100)
	defer p.Close()
	p.Write([]byte("line-1\r\nline-2\r\nline-3\r\nline-4\r\nline-5\r\nline-6\r\n\r\n"))

	got := p.TailLines(3)
	want := []string{"line-4", "line-5", "line-6"}
	if len(got) != len(want) {
		t.Fatalf("TailLines(3) = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("TailLines(3)[%d] = %q, want %q (all=%q)", i, got[i], want[i], got)
		}
	}
}

func TestPaneVTLiveScreenSnapshotIgnoresScrollOffset(t *testing.T) {
	p := NewPaneVT(40, 4, 100)
	p.Write([]byte("hist-1\r\nhist-2\r\nhist-3\r\nhist-4\r\n> /model"))
	p.ScrollBy(3)
	if !p.IsScrolled() {
		t.Fatalf("expected pane to be scrolled up")
	}
	lines, cx, cy, vis, alt := p.LiveScreenSnapshot()
	if len(lines) != 4 || alt || !vis {
		t.Fatalf("unexpected snapshot meta: len=%d cx=%d cy=%d vis=%v alt=%v", len(lines), cx, cy, vis, alt)
	}
	if cy < 0 || cy >= len(lines) || lines[cy] != "> /model" || cx != len("> /model") {
		t.Fatalf("expected live prompt row '> /model' at cursor (%d,%d), got lines=%q", cx, cy, lines)
	}
	_ = p.Close()
	if closedLines, _, _, _, _ := p.LiveScreenSnapshot(); closedLines != nil {
		t.Fatalf("expected nil snapshot after Close, got %q", closedLines)
	}
}

func TestPaneVTDrainRepliesCloseNoGoroutineLeak(t *testing.T) {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	before := runtime.NumGoroutine()

	const count = 20
	for i := 0; i < count; i++ {
		p := NewPaneVT(80, 24, 500)
		p.DrainReplies(func([]byte) {})
		for line := 0; line < 60; line++ {
			p.Write([]byte(fmt.Sprintf("pane-%d line-%d\r\n", i, line)))
		}
		// Trigger a terminal reply read path on the emulator pipe.
		p.Write([]byte("\x1b[c"))
		if p.ScrollbackLen() == 0 {
			t.Fatalf("iter %d: expected non-empty scrollback before Close", i)
		}
		p.Close()
		// Close must be idempotent and clear scrollback.
		p.Close()
		if got := p.ScrollbackLen(); got != 0 {
			t.Fatalf("iter %d: ScrollbackLen after Close = %d, want 0", i, got)
		}
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("goroutine leak after closing %d PaneVTs: before=%d after=%d", count, before, runtime.NumGoroutine())
}

func TestSearchMatchIndexCachingAndInvalidation(t *testing.T) {
	p := NewPaneVT(40, 5, 100)
	defer p.Close()

	p.Write([]byte("alpha beta\r\ngamma alpha\r\ndelta\r\n"))
	idx1, tot1 := p.SearchMatchIndex("alpha", 0, 0, 999)
	if idx1 != 1 || tot1 != 2 {
		t.Fatalf("first SearchMatchIndex = (%d, %d), want (1, 2)", idx1, tot1)
	}
	// Cache hit for second match position on row 1.
	idx2, tot2 := p.SearchMatchIndex("ALPHA", 1, 6, 999)
	if idx2 != 2 || tot2 != 2 {
		t.Fatalf("cached SearchMatchIndex = (%d, %d), want (2, 2)", idx2, tot2)
	}
	// New output must invalidate contentGen cache and reflect the 3rd match.
	p.Write([]byte("alpha again\r\n"))
	idx3, tot3 := p.SearchMatchIndex("alpha", 3, 0, 999)
	if idx3 != 3 || tot3 != 3 {
		t.Fatalf("post-write SearchMatchIndex = (%d, %d), want (3, 3)", idx3, tot3)
	}
	// Clear() removes scrollback and must invalidate the search cache.
	for i := 0; i < 10; i++ {
		p.Write([]byte("spacer line\r\n"))
	}
	if _, totBefore := p.SearchMatchIndex("alpha", 0, 0, 999); totBefore != 3 {
		t.Fatalf("before Clear SearchMatchIndex total = %d, want 3", totBefore)
	}
	p.Clear()
	if idxAfter, totAfter := p.SearchMatchIndex("alpha", 0, 0, 999); idxAfter != 0 || totAfter != 0 {
		t.Fatalf("after Clear SearchMatchIndex = (%d, %d), want (0, 0)", idxAfter, totAfter)
	}
}

func BenchmarkSearchMatchIndexCached(b *testing.B) {
	p := NewPaneVT(80, 24, 5000)
	defer p.Close()
	for i := 0; i < 4000; i++ {
		p.Write([]byte(fmt.Sprintf("log line %04d: status=ok needle=%d\r\n", i, i%7)))
	}
	// Warm the search cache.
	_, total := p.SearchMatchIndex("needle=3", 0, 0, 999)
	if total == 0 {
		b.Fatal("expected matches")
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = p.SearchMatchIndex("needle=3", i%4000, 26, 999)
	}
}

func BenchmarkScanKeyboardModesSGR(b *testing.B) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sample := []byte("\x1b[38;2;200;150;100mhello\x1b[0m \x1b[1;32mworld\x1b[0m\r\n")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.mu.Lock()
		_ = p.scanKeyboardModesLocked(sample)
		p.mu.Unlock()
	}
}

func TestPaneVTSynchronizedOutputMode2026(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	screenLine := func(vy int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 50; x++ {
				if c := v.CellAt(x, vy); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	p.Write([]byte("OLD_FRAME_READY"))
	if p.SyncActive() {
		t.Fatalf("expected SyncActive=false after normal write")
	}
	if !strings.Contains(screenLine(0), "OLD_FRAME_READY") {
		t.Fatalf("expected OLD_FRAME_READY, got %q", screenLine(0))
	}

	// 1. Multi-chunk synchronized redraw: screen must stay on OLD_FRAME_READY until ?2026l arrives.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HLINE_1\r\n"))
	if !p.SyncActive() {
		t.Fatalf("expected SyncActive=true after CSI ? 2026 h")
	}
	if !strings.Contains(screenLine(0), "OLD_FRAME_READY") {
		t.Fatalf("pane must NOT show intermediate cleared screen during ?2026h, got %q", screenLine(0))
	}

	// Split the closing sequence `\x1b[?2026l` across two chunks!
	p.Write([]byte("LINE_2\r\nBOTTOM_PROMPT> \x1b[?20"))
	if !p.SyncActive() || !strings.Contains(screenLine(0), "OLD_FRAME_READY") {
		t.Fatalf("pane must stay frozen while closing ?2026l is split across chunks, got %q", screenLine(0))
	}

	p.Write([]byte("26l"))
	if p.SyncActive() {
		t.Fatalf("expected SyncActive=false after split ?2026l completed")
	}
	if !strings.Contains(screenLine(0), "LINE_1") || !strings.Contains(screenLine(1), "LINE_2") || !strings.Contains(screenLine(2), "BOTTOM_PROMPT>") {
		t.Fatalf("expected atomic redraw after ?2026l, got lines %q | %q | %q", screenLine(0), screenLine(1), screenLine(2))
	}

	// 2. Split opening sequence `\x1b[?202` + `6h` across chunks + compound mode `\x1b[?2026;2048h`.
	p.Write([]byte("\x1b[?202"))
	p.Write([]byte("6;2048h\x1b[2J\x1b[HCOMPOUND_NEW"))
	if !p.SyncActive() || !p.InBandResizeEnabled() {
		t.Fatalf("expected both SyncActive and InBandResizeEnabled on compound ?2026;2048h")
	}
	if !strings.Contains(screenLine(0), "LINE_1") {
		t.Fatalf("expected previous frame held during compound sync, got %q", screenLine(0))
	}
	p.Write([]byte("\x1b[?2026;25l"))
	if p.SyncActive() || !strings.Contains(screenLine(0), "COMPOUND_NEW") {
		t.Fatalf("expected compound ?2026;25l to flush COMPOUND_NEW, sync=%v line=%q", p.SyncActive(), screenLine(0))
	}

	// 3. DECSTR (`CSI ! p`) closes an open sync block and flushes cleanly.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HAFTER_DECSTR\x1b[!p"))
	if p.SyncActive() || !strings.Contains(screenLine(0), "AFTER_DECSTR") {
		t.Fatalf("expected DECSTR to flush open sync block, sync=%v line=%q", p.SyncActive(), screenLine(0))
	}

	// 4. Explicit FlushSync (safety timer path) applies buffered content.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HTIMED_OUT_FRAME"))
	if !p.SyncActive() || !strings.Contains(screenLine(0), "AFTER_DECSTR") {
		t.Fatalf("expected frame held before FlushSync, line=%q", screenLine(0))
	}
	if !p.FlushSync() {
		t.Fatalf("expected FlushSync to report flushed data")
	}
	if p.SyncActive() || !strings.Contains(screenLine(0), "TIMED_OUT_FRAME") {
		t.Fatalf("expected FlushSync to paint TIMED_OUT_FRAME, sync=%v line=%q", p.SyncActive(), screenLine(0))
	}

	// 5. Resize ends sync mode while keeping the frozen snapshot until unfreeze, with
	// pre-resize writes already streamed into the underlying emulator (reflow may pull prior
	// scrollback rows down into the taller 50x8 grid, keeping BEFORE_RESIZE at the cursor row).
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HBEFORE_RESIZE"))
	p.Resize(50, 8)
	p.UnfreezeViewport()
	_, cy, _, _ := p.Cursor()
	if p.SyncActive() || !strings.Contains(screenLine(cy), "BEFORE_RESIZE") {
		t.Fatalf("expected Resize to clear sync mode with BEFORE_RESIZE at cursor row %d, sync=%v line=%q", cy, p.SyncActive(), screenLine(cy))
	}
}

func TestPaneVTMode2026StreamingLargeRedrawNoOverflow(t *testing.T) {
	p := NewPaneVT(80, 10, 500)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportLine := func(y int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 80; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	p.Write([]byte("PRE_3MB_FRAME"))
	genBefore := p.RenderGen()

	// Stream >3 MiB inside a single Mode 2026 block in 64 KiB chunks.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[H"))
	chunk := bytes.Repeat([]byte("streaming-history-line-0123456789abcdef\r\n"), 1600) // ~64 KiB
	for i := 0; i < 50; i++ {
		p.Write(chunk)
		if !p.SyncActive() {
			t.Fatalf("chunk %d: Mode 2026 unexpectedly exited mid-stream", i)
		}
		if got := viewportLine(0); !strings.Contains(got, "PRE_3MB_FRAME") {
			t.Fatalf("chunk %d: viewport leaked mid-stream frame %q", i, got)
		}
	}
	if p.RenderGen() != genBefore {
		t.Fatalf("RenderGen churned during streaming Mode 2026: got %d want %d", p.RenderGen(), genBefore)
	}

	p.Write([]byte("\x1b[2J\x1b[HFINAL_3MB_READY\x1b[?2026l"))
	if p.SyncActive() || p.IsFrozen() {
		t.Fatalf("expected ?2026l to complete sync and unfreeze, sync=%v frozen=%v", p.SyncActive(), p.IsFrozen())
	}
	if got := viewportLine(0); !strings.Contains(got, "FINAL_3MB_READY") {
		t.Fatalf("expected FINAL_3MB_READY after ?2026l, got %q", got)
	}
}

func TestPaneVTMode2026ClearOnlyHoldsPreClearSnapshot(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportLine := func(y int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 40; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	p.Write([]byte("KEEP_ACROSS_CLEAR"))
	// Clear-only Mode 2026 block (like agy's `2026h + 2J + 3J + 2026l` before a full redraw):
	// must keep KEEP_ACROSS_CLEAR frozen until either a follow-up redraw finishes or burst timer unfreezes.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[3J\x1b[H\x1b[?2026l"))
	if p.SyncActive() {
		t.Fatalf("expected SyncActive=false after clear-only ?2026l")
	}
	if !p.IsFrozen() {
		t.Fatalf("expected clear-only Mode 2026 block to keep pre-clear snapshot frozen")
	}
	if got := viewportLine(0); !strings.Contains(got, "KEEP_ACROSS_CLEAR") {
		t.Fatalf("expected pre-clear snapshot held, got %q", got)
	}

	// Subsequent Mode 2026 redraw replaces it atomically with zero blank flash.
	p.Write([]byte("\x1b[?2026hNEW_REDRAW_DONE\x1b[?2026l"))
	if p.IsFrozen() {
		t.Fatalf("expected follow-up non-empty Mode 2026 redraw to unfreeze")
	}
	if got := viewportLine(0); !strings.Contains(got, "NEW_REDRAW_DONE") {
		t.Fatalf("expected NEW_REDRAW_DONE, got %q", got)
	}
}

func TestPaneVTED3ClearsScrollbackOnly(t *testing.T) {
	p := NewPaneVT(40, 4, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	for i := 0; i < 8; i++ {
		p.Write([]byte(fmt.Sprintf("row-%d\r\n", i)))
	}
	p.Write([]byte("VISIBLE_KEEP"))
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected non-empty scrollback before CSI 3 J")
	}

	p.Write([]byte("\x1b[3J"))
	if got := p.ScrollbackLen(); got != 0 {
		t.Fatalf("expected CSI 3 J to clear scrollback, got %d", got)
	}
	found := false
	for y := 0; y < 4; y++ {
		if strings.Contains(p.LineText(p.ViewportTopAbsRow()+y), "VISIBLE_KEEP") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("CSI 3 J must NOT wipe visible screen (VISIBLE_KEEP lost)")
	}
}

func TestPaneVTFreezeForResizeHoldsAcrossPromptCollapse(t *testing.T) {
	p := NewPaneVT(80, 24, 200)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportLine := func(y int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 80; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	// Populate a dense 20-row screen.
	var dense strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&dense, "OLD_CONVERSATION_ROW_%02d\r\n", i)
	}
	p.Write([]byte(dense.String()))
	if !strings.Contains(viewportLine(0), "OLD_CONVERSATION_ROW_00") {
		t.Fatalf("expected dense initial screen, got %q", viewportLine(0))
	}

	// Resize + immediate collapse to a 2-line prompt + background-colored blank space rows
	// wrapped in Mode 2026 (agy behavior): must keep the pre-resize dense snapshot pinned and
	// report IsCollapseHolding() == true even though blank rows carry an explicit Bg color.
	if !p.FreezeForResize() {
		t.Fatalf("expected FreezeForResize=true on dense pane")
	}
	p.Resize(70, 24)
	var collapse strings.Builder
	collapse.WriteString("\x1b[?2026h\x1b[H\x1b[48;2;17;18;16m> prompt\r\nmodel status\r\n")
	blankBgRow := strings.Repeat(" ", 70)
	for i := 2; i < 24; i++ {
		collapse.WriteString(blankBgRow)
		if i < 23 {
			collapse.WriteString("\r\n")
		}
	}
	collapse.WriteString("\x1b[0m\x1b[?2026l")
	p.Write([]byte(collapse.String()))
	if !p.IsFrozen() || !p.IsCollapseHolding() {
		t.Fatalf("expected collapse hold active after post-resize 2-line collapse, frozen=%v collapse=%v", p.IsFrozen(), p.IsCollapseHolding())
	}
	if got := viewportLine(0); !strings.Contains(got, "OLD_CONVERSATION_ROW_00") {
		t.Fatalf("expected pre-resize snapshot held across collapse, got %q", got)
	}

	// Subsequent full re-wrap redraw restores density and unfreezes atomically.
	var reflow strings.Builder
	reflow.WriteString("\x1b[?2026h\x1b[2J\x1b[3J\x1b[H")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&reflow, "REFLOWED_CONVERSATION_ROW_%02d\r\n", i)
	}
	reflow.WriteString("\x1b[?2026l")
	p.Write([]byte(reflow.String()))

	if p.IsFrozen() || p.IsCollapseHolding() {
		t.Fatalf("expected full reflow to unfreeze and clear collapse hold, frozen=%v collapse=%v", p.IsFrozen(), p.IsCollapseHolding())
	}
	if got := viewportLine(0); !strings.Contains(got, "REFLOWED_CONVERSATION_ROW_00") {
		t.Fatalf("expected REFLOWED_CONVERSATION_ROW_00 after reflow, got %q", got)
	}

	// Second post-resize pattern seen in agy: Frame 1 is an immediate (<40ms) non-clear partial
	// update (e.g. Ink footer tick before collapse) — stays pinned on the clean reflowed snapshot
	// during the 40ms settle window, and Frame 2 clearing immediately engages IsCollapseHolding().
	p.FreezeForResize()
	p.Resize(65, 24)
	p.Write([]byte("\x1b[?2026h\x1b[20;1HFOOTER_TICK\x1b[?2026l"))
	if !p.IsFrozen() {
		t.Fatalf("immediate non-2J post-resize partial update should stay frozen across settle window")
	}
	p.Write([]byte("\x1b[?2026h\x1b[H\x1b[0J\x1b[?2026l"))
	if !p.IsFrozen() || !p.IsCollapseHolding() {
		t.Fatalf("clear frame immediately after post-resize partial frame must engage collapse hold, frozen=%v collapse=%v", p.IsFrozen(), p.IsCollapseHolding())
	}

	// After the 40ms settle window (still inside 350ms postResizeWindow), a dense update
	// unfreezes normally, and a subsequent clear frame still engages IsCollapseHolding().
	p.UnfreezeViewport()
	p.Write([]byte(reflow.String()))
	p.FreezeForResize()
	p.Resize(68, 24)
	p.mu.Lock()
	p.lastResizeAt = time.Now().Add(-50 * time.Millisecond)
	p.mu.Unlock()
	p.Write([]byte("\x1b[?2026h\x1b[20;1HFOOTER_TICK\x1b[?2026l"))
	if p.IsFrozen() {
		t.Fatalf("dense post-resize update after settle window should unfreeze normally")
	}
	p.Write([]byte("\x1b[?2026h\x1b[H\x1b[0J\x1b[?2026l"))
	if !p.IsFrozen() || !p.IsCollapseHolding() {
		t.Fatalf("clear frame after post-resize dense frame must engage collapse hold, frozen=%v collapse=%v", p.IsFrozen(), p.IsCollapseHolding())
	}
}

func TestPaneVTMode2026CloseBeforeClearKeepsFrozen(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportLine := func(y int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 40; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	p.Write([]byte("STABLE_BEFORE_RESYNC"))
	p.Write([]byte("\x1b[?2026hPARTIAL_IN_SYNC"))
	// Resync chunk closes ?2026l and immediately clears with CSI 2J in the same buffer:
	// must exit sync mode while keeping the pre-sync snapshot frozen across the clear.
	p.Write([]byte("\x1b[?2026l\x1b[?1049l\x1b[2J\x1b[H"))
	if p.SyncActive() {
		t.Fatalf("expected SyncActive=false after ?2026l")
	}
	if !p.IsFrozen() {
		t.Fatalf("expected viewport to remain frozen when CSI 2J follows ?2026l in the same chunk")
	}
	if got := viewportLine(0); !strings.Contains(got, "STABLE_BEFORE_RESYNC") {
		t.Fatalf("expected STABLE_BEFORE_RESYNC held across resync clear, got %q", got)
	}
}

func TestPaneVTFreezeViewportAcrossClearAndResize(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportLine := func(y int) string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for x := 0; x < 40; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	// Blank pane refuses FreezeViewport so we never snapshot an empty screen.
	if p.FreezeViewport() {
		t.Fatalf("expected FreezeViewport=false on blank pane")
	}

	p.Write([]byte("KEEP_ME_VISIBLE"))
	genBefore := p.RenderGen()
	cxBefore, cyBefore, visBefore, _ := p.Cursor()

	if !p.FreezeViewport() || !p.IsFrozen() {
		t.Fatalf("expected FreezeViewport to freeze non-empty pane")
	}
	if p.RenderGen() != genBefore {
		t.Fatalf("FreezeViewport must keep RenderGen steady, got %d want %d", p.RenderGen(), genBefore)
	}

	// Clear screen and resize while frozen: viewport & cursor MUST still serve the frozen snapshot!
	p.Write([]byte("\x1b[2J\x1b[H"))
	p.Resize(60, 10)
	if !p.IsFrozen() {
		t.Fatalf("expected Resize to preserve frozen snapshot until redraw settles")
	}
	if got := viewportLine(0); !strings.Contains(got, "KEEP_ME_VISIBLE") {
		t.Fatalf("expected frozen snapshot during clear+resize, got %q", got)
	}
	cxFrozen, cyFrozen, visFrozen, _ := p.Cursor()
	if cxFrozen != cxBefore || cyFrozen != cyBefore || visFrozen != visBefore {
		t.Fatalf("cursor changed while frozen: got (%d,%d,%v) want (%d,%d,%v)", cxFrozen, cyFrozen, visFrozen, cxBefore, cyBefore, visBefore)
	}
	if p.RenderGen() != genBefore {
		t.Fatalf("writes while frozen must not churn RenderGen, got %d want %d", p.RenderGen(), genBefore)
	}

	// Writing final content + UnfreezeViewport atomically exposes the new frame.
	p.Write([]byte("NEW_CONTENT_READY"))
	if !p.UnfreezeViewport() || p.IsFrozen() {
		t.Fatalf("expected UnfreezeViewport to release freeze")
	}
	if p.RenderGen() <= genBefore {
		t.Fatalf("expected UnfreezeViewport to advance RenderGen")
	}
	if got := viewportLine(0); !strings.Contains(got, "NEW_CONTENT_READY") {
		t.Fatalf("expected NEW_CONTENT_READY after unfreeze, got %q", got)
	}

	// Completed Mode 2026 block automatically unfreezes with zero extra timer wait.
	if !p.FreezeViewport() {
		t.Fatalf("expected second FreezeViewport=true")
	}
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HAFTER_MODE_2026\x1b[?2026l"))
	if p.IsFrozen() {
		t.Fatalf("expected Mode 2026 completion to unfreeze viewport immediately")
	}
	if got := viewportLine(0); !strings.Contains(got, "AFTER_MODE_2026") {
		t.Fatalf("expected AFTER_MODE_2026, got %q", got)
	}
}

func TestPaneVTBeginAttachHoldSuppressesReplay(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	viewportText := func() string {
		var b strings.Builder
		p.WithViewportRead(func(v *ViewportView) {
			for y := 0; y < 6; y++ {
				for x := 0; x < 40; x++ {
					if c := v.CellAt(x, y); c != nil && c.Content != "" {
						b.WriteString(c.Content)
					}
				}
			}
		})
		return strings.TrimSpace(b.String())
	}

	p.BeginAttachHold()
	if !p.IsFrozen() {
		t.Fatalf("expected BeginAttachHold to freeze viewport")
	}
	p.Write([]byte("LINE_1\r\nLINE_2\r\nFINAL_PROMPT> "))
	if got := viewportText(); got != "" {
		t.Fatalf("expected empty held viewport during initial attach replay, got %q", got)
	}
	if !p.UnfreezeViewport() || p.IsFrozen() {
		t.Fatalf("expected UnfreezeViewport to release attach hold")
	}
	if got := viewportText(); !strings.Contains(got, "FINAL_PROMPT>") {
		t.Fatalf("expected replayed FINAL_PROMPT> after unfreeze, got %q", got)
	}
}

func TestPaneVTKeyboardStateLockFreeReflectsModeChanges(t *testing.T) {
	p := NewPaneVT(40, 6, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	if k, m := p.KeyboardState(); k != 0 || m != 0 {
		t.Fatalf("initial KeyboardState = (%d, %d), want (0, 0)", k, m)
	}

	// Push Kitty keyboard flags=5 and enable modifyOtherKeys=2.
	p.Write([]byte("\x1b[>5u\x1b[>4;2m"))
	if k, m := p.KeyboardState(); k != 5 || m != 2 {
		t.Fatalf("after push/mok KeyboardState = (%d, %d), want (5, 2)", k, m)
	}

	// Concurrent reads while Write mutates modes must be race-free and never deadlock.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = p.KeyboardState()
		}
	}()
	for i := 0; i < 50; i++ {
		p.Write([]byte("\x1b[>1u\x1b[<u"))
	}
	<-done

	// Soft reset (DECSTR) resets keyboard modes back to (0, 0).
	p.Write([]byte("\x1b[!p"))
	if k, m := p.KeyboardState(); k != 0 || m != 0 {
		t.Fatalf("after DECSTR KeyboardState = (%d, %d), want (0, 0)", k, m)
	}
}

func TestCompactScrollbackFidelityAndMemoryFootprint(t *testing.T) {
	p := NewPaneVT(80, 6, 50)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// Write styled content: RGB fg/bg, indexed color, bold+underline, wide CJK, emoji grapheme, and OSC-8 link.
	p.Write([]byte("\x1b[1;4;38;2;137;180;250;48;5;236mRGB_BOLD\x1b[0m 日本語 \x1b]8;;https://herdr.dev\x07link\x1b]8;;\x07 👨‍👩‍👧‍👦\r\n"))
	for i := 0; i < 12; i++ {
		fmt.Fprintf(nopWriter{p}, "filler-%02d\r\n", i)
	}
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected lines in compact scrollback")
	}
	// Underlying xvt scrollback must be drained (0 lines retained at rest).
	p.mu.RLock()
	emuSB := p.emu.Emulator.ScrollbackLen()
	p.mu.RUnlock()
	if emuSB != 0 {
		t.Fatalf("expected xvt scrollback drained to 0, got %d", emuSB)
	}

	// Verify row 0 round-trips RGB fg, indexed bg, bold+underline, CJK, OSC-8 link, and ZWJ emoji!
	p.ScrollBy(p.ScrollbackLen())
	var line strings.Builder
	var sawRGB, sawIndexedBg, sawBold, sawLink, sawCJK, sawZWJ bool
	p.WithViewportRead(func(v *ViewportView) {
		for x := 0; x < 80; x++ {
			c := v.CellAt(x, 0)
			if c == nil {
				continue
			}
			line.WriteString(c.Content)
			if c.Content == "R" {
				if c.Style.Fg != nil {
					r, g, b, _ := c.Style.Fg.RGBA()
					if r>>8 == 137 && g>>8 == 180 && b>>8 == 250 {
						sawRGB = true
					}
				}
				if c.Style.Bg != nil {
					sawIndexedBg = true
				}
				if c.Style.Attrs != 0 && c.Style.Underline != 0 {
					sawBold = true
				}
			}
			if c.Content == "日" && c.Width == 2 {
				sawCJK = true
			}
			if c.Content == "l" && c.Link.URL == "https://herdr.dev" {
				sawLink = true
			}
			if strings.Contains(c.Content, "👨‍👩‍👧‍👦") {
				sawZWJ = true
			}
		}
	})
	if !sawRGB || !sawIndexedBg || !sawBold || !sawCJK || !sawLink || !sawZWJ {
		t.Fatalf("scrollback round-trip mismatch: rgb=%v bg=%v bold=%v cjk=%v link=%v zwj=%v line=%q",
			sawRGB, sawIndexedBg, sawBold, sawCJK, sawLink, sawZWJ, line.String())
	}

	// Verify ring-buffer cap evicts oldest lines cleanly at maxLines=50.
	for i := 0; i < 80; i++ {
		fmt.Fprintf(nopWriter{p}, "overflow-%03d\r\n", i)
	}
	if got := p.ScrollbackLen(); got != 50 {
		t.Fatalf("expected ring buffer capped at 50, got %d", got)
	}

	// t4d #4: CSI 3 J followed by new scrolled lines in the same Write must reset scrollOffset to 0.
	p.ScrollBy(25)
	if p.ScrollOffset() == 0 {
		t.Fatalf("expected non-zero scrollOffset before CSI 3 J")
	}
	var afterED3 strings.Builder
	afterED3.WriteString("\x1b[3J")
	for i := 0; i < 15; i++ {
		fmt.Fprintf(&afterED3, "post-ed3-%02d\r\n", i)
	}
	p.Write([]byte(afterED3.String()))
	if got := p.ScrollOffset(); got != 0 {
		t.Fatalf("expected scrollOffset=0 after CSI 3 J + new lines, got %d", got)
	}

	// t4d #3: 16 KiB chunk boundary must NOT bisect a multi-rune ZWJ emoji cluster!
	pChunk := NewPaneVT(80, 6, 500)
	pChunk.DrainReplies(func([]byte) {})
	defer pChunk.Close()
	var big strings.Builder
	for big.Len() < 16*1024-4 {
		big.WriteString("012345678901234567890123456789\r\n")
	}
	big.WriteString("ZWJ_MARK:👨‍👩‍👧‍👦\r\n")
	pChunk.Write([]byte(big.String()))
	if dump := pChunk.DumpPlainText(); !strings.Contains(dump, "ZWJ_MARK:👨‍👩‍👧‍👦") {
		t.Fatalf("16KiB chunking corrupted ZWJ emoji across boundary")
	}
}

type nopWriter struct{ p *PaneVT }

func (w nopWriter) Write(b []byte) (int, error) {
	w.p.Write(b)
	return len(b), nil
}

func TestCompactScrollbackMemoryBudget(t *testing.T) {
	if sz := unsafe.Sizeof(compactCell{}); sz != 16 {
		t.Fatalf("sizeof(compactCell) = %d, want 16", sz)
	}
	makeStyled := func(n int) []byte {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "\x1b[38;2;137;180;250m%05d\x1b[0m \x1b[38;2;166;227;161m●\x1b[0m Reading internal/app/control.go:1234 — verifying reflow & scrollback memory footprint...\r\n", i)
		}
		return []byte(b.String())
	}
	heapMB := func() float64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc) / (1024 * 1024)
	}

	payload2k := makeStyled(2000)
	payload10k := makeStyled(10000)

	base := heapMB()
	p2k := NewPaneVT(120, 40, 2000)
	p2k.DrainReplies(func([]byte) {})
	p2k.Write(payload2k)
	mb2k := heapMB() - base
	t.Logf("1 pane @ 2k compact SB = %.2f MB (sb=%d)", mb2k, p2k.ScrollbackLen())
	_ = p2k.Close()
	p2k = nil

	base10 := heapMB()
	p10k := NewPaneVT(120, 40, 10000)
	p10k.DrainReplies(func([]byte) {})
	p10k.Write(payload10k)
	mb10k := heapMB() - base10
	t.Logf("1 pane @ 10k compact SB = %.2f MB (sb=%d)", mb10k, p10k.ScrollbackLen())
	_ = p10k.Close()
	p10k = nil

	base15 := heapMB()
	panes := make([]*PaneVT, 15)
	for i := range panes {
		p := NewPaneVT(120, 40, 2000)
		p.DrainReplies(func([]byte) {})
		p.Write(payload2k)
		panes[i] = p
	}
	mb15 := heapMB() - base15
	t.Logf("15 panes @ 2k compact SB = %.2f MB (%.2f MB/pane)", mb15, mb15/15.0)
	for _, p := range panes {
		_ = p.Close()
	}

	// Compare against prior ultraviolet 112B/cell scrollback (28 MB @ 2k, 111 MB @ 10k, 393 MB for 15 panes).
	// Each upstream xvt.SafeEmulator has a fixed ~5.1 MB base (4 MB parser data + dual screens),
	// so compact scrollback adds only ~1.35 MB per 1,000 styled 120-col lines (~8x smaller).
	if mb2k > 11.0 {
		t.Fatalf("1 pane @ 2k compact SB exceeded budget: %.2f MB > 11.0 MB", mb2k)
	}
	if mb10k > 24.0 {
		t.Fatalf("1 pane @ 10k compact SB exceeded budget: %.2f MB > 24.0 MB", mb10k)
	}
	if mb15 > 145.0 {
		t.Fatalf("15 panes @ 2k compact SB exceeded budget: %.2f MB > 145.0 MB", mb15)
	}
}
