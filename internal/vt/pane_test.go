package vt

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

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

	// Mode 2048 in-band resize tracking and DECSTR soft reset.
	if p.InBandResizeEnabled() {
		t.Fatalf("expected Mode 2048 initially disabled")
	}
	p.Write([]byte("\x1b[?2026h\x1b[?2048h"))
	if !p.InBandResizeEnabled() {
		t.Fatalf("expected Mode 2048 enabled after CSI ? 2048 h")
	}
	p.Write([]byte("\x1b[?2048l"))
	if p.InBandResizeEnabled() {
		t.Fatalf("expected Mode 2048 disabled after CSI ? 2048 l")
	}
	p.Write([]byte("\x1b[?2048h"))
	p.Write([]byte("\x1b[!p"))
	if p.InBandResizeEnabled() {
		t.Fatalf("expected DECSTR (CSI ! p) to reset Mode 2048")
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
		return p.LineText(p.ViewportTopAbsRow() + vy)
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

	// 5. Resize flushes pending sync bytes before resizing grid.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HBEFORE_RESIZE"))
	p.Resize(50, 8)
	if p.SyncActive() || !strings.Contains(screenLine(0), "BEFORE_RESIZE") {
		t.Fatalf("expected Resize to flush pending sync bytes, sync=%v line=%q", p.SyncActive(), screenLine(0))
	}
}
