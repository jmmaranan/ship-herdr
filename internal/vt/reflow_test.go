package vt

import (
	"fmt"
	"strings"
	"testing"
)

func collectAllLines(p *PaneVT) []string {
	total := p.TotalLines()
	out := make([]string, 0, total)
	for i := 0; i < total; i++ {
		out = append(out, p.LineText(i))
	}
	return out
}

func TestPaneVTReflowUnwrapRewrapAndPreserveHardNewlines(t *testing.T) {
	p := NewPaneVT(20, 6, 200)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// Write a 35-char logical line that soft-wraps across 2 rows at width 20 (breaking on a space
	// at col 19), followed by a hard newline and a short second line.
	longLine := "alpha beta gamma delta epsilon zeta"
	p.Write([]byte(longLine + "\r\nsecond hard line"))

	if got := p.LineText(0); got != "alpha beta gamma del" {
		t.Fatalf("before resize row 0 = %q, want %q", got, "alpha beta gamma del")
	}
	if got := p.LineText(1); got != "ta epsilon zeta" {
		t.Fatalf("before resize row 1 = %q, want %q", got, "ta epsilon zeta")
	}
	if got := p.LineText(2); got != "second hard line" {
		t.Fatalf("before resize row 2 = %q, want %q", got, "second hard line")
	}

	// Widen to 50 cols: soft-wrapped line must rejoin cleanly into 1 row, while hard newline stays separate!
	p.Resize(50, 6)
	if got := p.LineText(0); got != longLine {
		t.Fatalf("after widen(50) row 0 = %q, want %q", got, longLine)
	}
	if got := p.LineText(1); got != "second hard line" {
		t.Fatalf("after widen(50) row 1 = %q, want %q", got, "second hard line")
	}

	// Narrow to 15 cols: longLine must re-wrap into 3 rows, and second hard line into 2 rows.
	p.Resize(15, 6)
	if got := p.LineText(0); got != "alpha beta gamm" {
		t.Fatalf("after narrow(15) row 0 = %q, want %q", got, "alpha beta gamm")
	}
	if got := p.LineText(1); got != "a delta epsilon" {
		t.Fatalf("after narrow(15) row 1 = %q, want %q", got, "a delta epsilon")
	}
	if got := p.LineText(2); got != " zeta" {
		t.Fatalf("after narrow(15) row 2 = %q, want %q", got, " zeta")
	}
	if got := p.LineText(3); got != "second hard lin" {
		t.Fatalf("after narrow(15) row 3 = %q, want %q", got, "second hard lin")
	}
	if got := p.LineText(4); got != "e" {
		t.Fatalf("after narrow(15) row 4 = %q, want %q", got, "e")
	}

	// Widen back to 50 cols: must round-trip losslessly (including the space before "zeta"!).
	p.Resize(50, 6)
	if got := p.LineText(0); got != longLine {
		t.Fatalf("after round-trip widen(50) row 0 = %q, want %q", got, longLine)
	}
	if got := p.LineText(1); got != "second hard line" {
		t.Fatalf("after round-trip widen(50) row 1 = %q, want %q", got, "second hard line")
	}
}

func TestPaneVTReflowPullsFromScrollbackAndTracksCursor(t *testing.T) {
	// Start narrow (20x5) and write 6 long logical lines so earlier lines scroll into scrollback.
	p := NewPaneVT(20, 5, 200)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	for i := 1; i <= 5; i++ {
		p.Write([]byte(fmt.Sprintf("%d. item text that wraps nicely\r\n", i)))
	}
	p.Write([]byte("prompt> "))

	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected lines in scrollback at 20x5")
	}

	// Widen to 60x6: every logical line fits on 1 row, so items 1..5 + prompt ALL pull back into
	// the visible viewport (scrollback drops to 0) and cursor lands right after "prompt> "!
	p.Resize(60, 6)
	if got := p.ScrollbackLen(); got != 0 {
		t.Fatalf("expected scrollback to drain back into viewport on widen(60x6), got %d (lines=%q)", got, collectAllLines(p))
	}
	if got := p.LineText(0); got != "1. item text that wraps nicely" {
		t.Fatalf("expected item 1 pulled back to top of viewport, got %q", got)
	}
	if got := p.LineText(5); got != "prompt>" {
		t.Fatalf("expected prompt at row 5, got %q", got)
	}
	cx, cy, _, _ := p.Cursor()
	if cx != 8 || cy != 5 {
		t.Fatalf("expected cursor at (8, 5) after widen, got (%d, %d)", cx, cy)
	}

	// Narrow back to 20x5: items wrap again, older rows push into scrollback, prompt stays at bottom.
	p.Resize(20, 5)
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected scrollback > 0 after narrowing back to 20x5")
	}
	top := p.ViewportTopAbsRow()
	foundPrompt := false
	for vy := 0; vy < 5; vy++ {
		if strings.Contains(p.LineText(top+vy), "prompt>") {
			foundPrompt = true
			break
		}
	}
	if !foundPrompt {
		t.Fatalf("expected prompt> anchored in visible viewport after narrow, got %q", collectAllLines(p)[top:])
	}
}

func TestPaneVTReflowWideCJKRunesAndAltScreenBypass(t *testing.T) {
	p := NewPaneVT(20, 4, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// Write 6 CJK runes (12 display cols) at width 20, narrow to 9 cols (must wrap cleanly
	// without splitting any 2-col rune across rows!), then widen back to 20 cols.
	p.Write([]byte("日本語テスト"))
	p.Resize(9, 4)
	if got := p.LineText(0); got != "日本語テ" {
		t.Fatalf("after narrow(9) row 0 = %q, want %q", got, "日本語テ")
	}
	if got := p.LineText(1); got != "スト" {
		t.Fatalf("after narrow(9) row 1 = %q, want %q", got, "スト")
	}
	p.Resize(20, 4)
	if got := p.LineText(0); got != "日本語テスト" {
		t.Fatalf("expected CJK line to unwrap cleanly to 20 cols, got %q", got)
	}

	// Alt screen must NOT reflow lines.
	p.Write([]byte("\x1b[?1049h\x1b[H0123456789abcdefghij\x1b[2;1Hrow2"))
	p.Resize(30, 4)
	if got := p.LineText(0); got != "0123456789abcdefghij" {
		t.Fatalf("expected alt screen row 0 preserved without joining row 2, got %q", got)
	}
	if got := p.LineText(1); got != "row2" {
		t.Fatalf("expected alt screen row 1 preserved, got %q", got)
	}
}

func TestPaneVTResizeReflowPreservesSpaceAtScrollbackWrapBoundary(t *testing.T) {
	p := NewPaneVT(12, 3, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// 11 chars + space at col 11 + "world" -> wraps onto row 1, then pushed into scrollback.
	p.Write([]byte("hello there world\r\nline2\r\nline3\r\nline4\r\nline5"))
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected scrollback > 0")
	}
	p.Resize(40, 10)
	if got := p.LineText(0); got != "hello there world" {
		t.Fatalf("expected preserved space on unwrapped scrollback line, got %q", got)
	}
}

func TestPaneVTReflowHiddenParkedCursorStaysBottomAnchored(t *testing.T) {
	p := NewPaneVT(80, 10, 200)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// Fill 10 screen rows with long lines that will wrap when narrowed, then hide the cursor
	// and park it at row 0 (exactly what inline TUIs like agy do between updates).
	for i := 0; i < 9; i++ {
		p.Write([]byte(fmt.Sprintf("ROW_%02d %s\r\n", i, strings.Repeat("word ", 12))))
	}
	p.Write([]byte("BOTTOM_PROMPT_ANCHOR> "))
	p.Write([]byte("\x1b[?25l\x1b[1;1H")) // hide cursor + park at (0,0)

	// Narrow from 80 -> 35 cols: wrapped rows expand past 10 rows, and the viewport MUST stay
	// anchored to the bottom (BOTTOM_PROMPT_ANCHOR visible) instead of jumping up to row 0!
	p.Resize(35, 10)
	top := p.ViewportTopAbsRow()
	foundBottom := false
	for vy := 0; vy < 10; vy++ {
		if strings.Contains(p.LineText(top+vy), "BOTTOM_PROMPT_ANCHOR>") {
			foundBottom = true
			break
		}
	}
	if !foundBottom {
		t.Fatalf("reflow chased parked row-0 cursor instead of staying bottom-anchored; visible=%q", collectAllLines(p)[top:])
	}
}

func TestWrapTrackerCSIScrollUpDownCUPAndDECSTBM(t *testing.T) {
	p := NewPaneVT(20, 5, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// Write a wrapped line (rows 0+1) and fill to bottom row (row 4).
	p.Write([]byte("AAAAAAAAAAAAAAAAAAAAbbbb\r\nline2\r\nline3\r\nline4"))
	// Cursor is now on bottom row (y == 4).
	// 1. Explicit CUP bottom -> top -> bottom must NOT trigger false ScrollUp(1).
	sbBefore := p.ScrollbackLen()
	p.Write([]byte("\x1b[1;1H\x1b[5;1H"))
	if p.ScrollbackLen() != sbBefore || len(p.wt.sbWrapped) != sbBefore {
		t.Fatalf("CUP bottom->top->bottom corrupted sbWrapped: sbLen=%d len(sbWrapped)=%d", p.ScrollbackLen(), len(p.wt.sbWrapped))
	}

	// 2. CSI S (SU) at bottom row must shift once, NOT twice.
	p.Write([]byte("\x1b[1S"))
	if p.ScrollbackLen() != sbBefore+1 || len(p.wt.sbWrapped) != sbBefore+1 {
		t.Fatalf("CSI S double-shifted sbWrapped: sbLen=%d len(sbWrapped)=%d", p.ScrollbackLen(), len(p.wt.sbWrapped))
	}
	if !p.wt.sbWrapped[0] {
		t.Fatalf("expected wrapped row 0 pushed to sbWrapped[0]=true, got %v", p.wt.sbWrapped)
	}

	// 3. CSI T (SD) at bottom row must NOT push anything to sbWrapped.
	sbBeforeSD := p.ScrollbackLen()
	p.Write([]byte("\x1b[1T"))
	if p.ScrollbackLen() != sbBeforeSD || len(p.wt.sbWrapped) != sbBeforeSD {
		t.Fatalf("CSI T falsely pushed to sbWrapped: sbLen=%d len(sbWrapped)=%d", p.ScrollbackLen(), len(p.wt.sbWrapped))
	}

	// 4. DECSTBM (CSI 2;4 r) scroll up inside region keeps sbWrapped aligned with emu scrollback.
	p.Write([]byte("\x1b[2;4r\x1b[4;1HrowD\n"))
	if p.ScrollbackLen() != len(p.wt.sbWrapped) {
		t.Fatalf("DECSTBM scroll drifted sbWrapped: sbLen=%d len(sbWrapped)=%d", p.ScrollbackLen(), len(p.wt.sbWrapped))
	}

	// 5. ESC M (RI) at top of scroll region and ESC c (RIS) keep flags aligned.
	p.Write([]byte("\x1b[2;1H\x1bM"))
	if p.ScrollbackLen() != len(p.wt.sbWrapped) {
		t.Fatalf("ESC M drifted sbWrapped: sbLen=%d len(sbWrapped)=%d", p.ScrollbackLen(), len(p.wt.sbWrapped))
	}
	p.Write([]byte("\x1bc"))
	for i, w := range p.wt.scrWrapped {
		if w {
			t.Fatalf("RIS left stale scrWrapped[%d]=true", i)
		}
	}
}

func TestPaneVTReflowScrollbackFastPathPreservesTrailingWideCJK(t *testing.T) {
	p := NewPaneVT(14, 4, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// "日本語テスト" is 6 wide runes = 12 display columns. Scrollback.Push strips the trailing
	// width-0 placeholder cell so len(sbLine) == 11 with sbLine[10].Width == 2.
	p.Write([]byte("日本語テスト\r\nline1\r\nline2\r\nline3\r\nline4"))
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected CJK line in scrollback")
	}

	// Narrow to 11 columns: visual width 12 > 11, so it MUST wrap rather than taking the
	// zero-copy fast path and dropping the trailing 'ト' glyph!
	p.Resize(11, 8)
	joined := strings.Join(collectAllLines(p), "")
	if !strings.Contains(joined, "日本語テスト") {
		t.Fatalf("trailing wide CJK rune lost on narrow to 11 cols; lines=%q", collectAllLines(p))
	}
}

func TestPaneVTMode2026SplitPrefixIncompleteTailAndGuards(t *testing.T) {
	p := NewPaneVT(40, 15, 100)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	// 1. ContainsScreenClear ignores CSI 3 J (scrollback only) and matches CSI 2 J.
	if ContainsScreenClear([]byte("\x1b[3J")) {
		t.Fatalf("expected CSI 3 J not to be flagged as full-screen clear")
	}
	if !ContainsScreenClear([]byte("\x1b[2J")) {
		t.Fatalf("expected CSI 2 J to be flagged as full-screen clear")
	}

	// 2. Split `\x1b | [?2026h` activates Mode 2026 and freezes viewport.
	p.Write([]byte("BEFORE_SYNC\x1b"))
	p.Write([]byte("[?2026h\x1b[2J\x1b[HINSIDE_SYNC"))
	if !p.SyncActive() || !p.IsFrozen() {
		t.Fatalf("split \\x1b|[?2026h missed sync start: sync=%v frozen=%v", p.SyncActive(), p.IsFrozen())
	}
	if !p.WriteSyncStatus([]byte("\x1b[?2026l")) {
		t.Fatalf("expected WriteSyncStatus to report syncCompleted=true on closing 2026l")
	}
	if p.SyncActive() || p.IsFrozen() {
		t.Fatalf("expected sync and freeze cleared after 2026l: sync=%v frozen=%v", p.SyncActive(), p.IsFrozen())
	}

	// 3. Split `\x1b[ | ?2026h` also activates Mode 2026.
	p.Write([]byte("\x1b["))
	p.Write([]byte("?2026hMIDDLE"))
	if !p.SyncActive() {
		t.Fatalf("split \\x1b[|?2026h missed sync start")
	}
	p.Write([]byte("\x1b[?2026l"))

	// 4. Non-resize dense -> sparse Mode 2026 transition (e.g. /clear) must NOT stall behind collapse hold.
	for i := 0; i < 14; i++ {
		p.Write([]byte(fmt.Sprintf("dense row %02d\r\n", i)))
	}
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[Hprompt> \x1b[?2026l"))
	if p.IsFrozen() || p.IsCollapseHolding() {
		t.Fatalf("non-resize dense->sparse Mode 2026 frame should unfreeze immediately, frozen=%v collapse=%v", p.IsFrozen(), p.IsCollapseHolding())
	}

	// 5. Incomplete CSI split across Resize() must not leak literal bytes onto screen.
	p.Write([]byte("\x1b[2J\x1b[H\x1b[38;2;200"))
	p.Resize(30, 15)
	p.Write([]byte(";100;50mCOLORED"))
	got := p.LineText(p.ViewportTopAbsRow())
	if strings.Contains(got, ";100;50m") || !strings.Contains(got, "COLORED") {
		t.Fatalf("incomplete CSI corrupted across Resize(): got=%q", got)
	}

	// 6. ResizeWithFreeze is a no-op (does NOT re-freeze) when dims already match.
	p.UnfreezeViewport()
	if p.ResizeWithFreeze(30, 15) || p.IsFrozen() {
		t.Fatalf("ResizeWithFreeze on unchanged dims must return false and leave pane unfrozen")
	}

	// 7. Scrolled atomic clears on alt-screen entry and alt-screen resize clears stale primary scrWrapped.
	for i := 0; i < 20; i++ {
		p.Write([]byte(fmt.Sprintf("%s\r\n", strings.Repeat("Z", 45))))
	}
	p.ScrollBy(5)
	if !p.IsScrolled() {
		t.Fatalf("expected IsScrolled()==true in primary screen")
	}
	p.Write([]byte("\x1b[?1049h"))
	if p.IsScrolled() {
		t.Fatalf("expected IsScrolled()==false inside alt-screen")
	}
	p.Resize(20, 15) // alt-screen resize with width change
	for i, w := range p.wt.scrWrapped {
		if w {
			t.Fatalf("alt-screen width change left stale primary scrWrapped[%d]=true", i)
		}
	}
	p.Write([]byte("\x1b[?1049l"))
	if !p.IsScrolled() {
		t.Fatalf("expected IsScrolled()==true restored on alt-screen exit")
	}

	// 8. Post-Close operations are safe no-ops.
	_ = p.Close()
	if p.Resize(50, 20) || p.ResizeWithFreeze(50, 20) {
		t.Fatalf("Resize after Close should return false")
	}
	p.ScrollBy(1)
	p.EnsureRowVisible(0)
	p.Clear()
}

func TestPaneVTPendingResizeAndPostResizeSettleHold(t *testing.T) {
	p := NewPaneVT(80, 20, 200)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	for i := 0; i < 16; i++ {
		p.Write([]byte(fmt.Sprintf("dense history line %02d\r\n", i)))
	}

	// 1. FreezeForPendingResize holds across an in-flight Mode 2026 frame from the OLD width
	// until ResizeWithFreeze actually lands.
	if !p.FreezeForPendingResize(60, 20) {
		t.Fatalf("expected FreezeForPendingResize to freeze non-empty pane")
	}
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[HOLD_WIDTH_FRAME\x1b[?2026l"))
	if !p.IsFrozen() {
		t.Fatalf("expected Mode 2026 frame before FrameResize lands NOT to unfreeze pane")
	}

	// 2. Once ResizeWithFreeze(60, 20) lands, a non-2J partial Mode 2026 frame within 40ms
	// (like Ink's immediate bottom-region redraw before collapse) stays pinned on the clean
	// reflowed snapshot, while a subsequent collapse triggers collapse-hold without flashing.
	if !p.ResizeWithFreeze(60, 20) {
		t.Fatalf("expected ResizeWithFreeze(60, 20) to resize")
	}
	p.Write([]byte("\x1b[?2026hPARTIAL_NON_CLEAR_UPDATE\x1b[?2026l"))
	if !p.IsFrozen() {
		t.Fatalf("expected non-2J partial Mode 2026 frame within postResizeSettleWindow to stay frozen")
	}

	// 3. A full CSI 2J Mode 2026 redraw (with dense content) unfreezes immediately.
	var full strings.Builder
	full.WriteString("\x1b[?2026h\x1b[2J\x1b[H")
	for i := 0; i < 14; i++ {
		fmt.Fprintf(&full, "FINAL_REDRAW_ROW_%02d\r\n", i)
	}
	full.WriteString("\x1b[?2026l")
	if !p.WriteSyncStatus([]byte(full.String())) || p.IsFrozen() {
		t.Fatalf("expected full 2J Mode 2026 redraw to unfreeze immediately, frozen=%v", p.IsFrozen())
	}

	// 4. Height-only shrink fast path preserves bottom rows + pushes overflow to scrollback.
	sbBefore := p.ScrollbackLen()
	if !p.Resize(60, 8) {
		t.Fatalf("expected height-only shrink to succeed")
	}
	if p.ScrollbackLen() <= sbBefore {
		t.Fatalf("expected height-only shrink to push overflow rows to scrollback: before=%d after=%d", sbBefore, p.ScrollbackLen())
	}
	joined := strings.Join(collectAllLines(p), "\n")
	if !strings.Contains(joined, "FINAL_REDRAW_ROW_00") || !strings.Contains(joined, "FINAL_REDRAW_ROW_13") {
		t.Fatalf("height-only shrink lost rows: %q", joined)
	}
}

func TestWrapTrackerBottomRowEdgeCasesV011(t *testing.T) {
	// 1. Backspace at bottom-right corner of a 4-col terminal moves (3, h-1) -> (2, h-1)
	// without scrolling; must NOT be mistaken for a bottom-row soft-wrap.
	p := NewPaneVT(4, 3, 50)
	defer p.Close()
	p.Write([]byte("aa\r\nbb\r\nccdd\b"))
	if p.wt.scrWrapped[1] {
		t.Fatalf("backspace at (w-1, h-1) falsely marked scrWrapped[1]=true")
	}

	// 2. LF at (w-1, h-1) followed by CSI 2 G (CHA 2) scrolls once then moves to col 1;
	// syncScrollback must run in the CSI G handler before onCursorMove so it is NOT
	// mistaken for a bottom-row soft-wrap.
	p2 := NewPaneVT(10, 3, 50)
	defer p2.Close()
	p2.Write([]byte("row0\r\nrow1\r\n0123456789\n\x1b[2G"))
	if p2.ScrollbackLen() != len(p2.wt.sbWrapped) {
		t.Fatalf("LF+CHA drifted sbWrapped: sbLen=%d len(sbWrapped)=%d", p2.ScrollbackLen(), len(p2.wt.sbWrapped))
	}
	if p2.wt.scrWrapped[1] {
		t.Fatalf("LF+CHA at (w-1, h-1) falsely marked scrWrapped[1]=true")
	}

	// 3. Consecutive LFs (> height) and ESC D (IND) keep sbWrapped in lockstep with ScrollbackLen.
	p2.Write([]byte("\n\n\n\n\x1bD\x1bD"))
	if p2.ScrollbackLen() != len(p2.wt.sbWrapped) {
		t.Fatalf("multi-LF/IND drifted sbWrapped: sbLen=%d len(sbWrapped)=%d", p2.ScrollbackLen(), len(p2.wt.sbWrapped))
	}
}

func TestReflowWideCharRightMarginWrap(t *testing.T) {
	cases := []struct {
		name       string
		cols, rows int
		prefix     string
		input      string
		wantBefore []string
		wantJoined string
	}{
		{
			name:       "early_wrap_mid",
			cols:       4,
			rows:       4,
			input:      "abc世x",
			wantBefore: []string{"abc", "世x"},
			wantJoined: "abc世x",
		},
		{
			name:       "early_wrap_bottom",
			cols:       4,
			rows:       3,
			prefix:     "r0\r\nr1\r\n",
			input:      "abc世x",
			wantBefore: []string{"r0", "r1", "abc", "世x"},
			wantJoined: "abc世x",
		},
		{
			name:       "exact_fill_mid",
			cols:       4,
			rows:       4,
			input:      "ab世x",
			wantBefore: []string{"ab世", "x"},
			wantJoined: "ab世x",
		},
		{
			name:       "exact_fill_bottom",
			cols:       4,
			rows:       3,
			prefix:     "r0\r\nr1\r\n",
			input:      "ab世x",
			wantBefore: []string{"r0", "r1", "ab世", "x"},
			wantJoined: "ab世x",
		},
		{
			name:       "odd_width_cjk_chain",
			cols:       5,
			rows:       5,
			input:      "a日本語テストz",
			wantBefore: []string{"a日本", "語テ", "ストz"},
			wantJoined: "a日本語テストz",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPaneVT(tc.cols, tc.rows, 50)
			defer p.Close()
			p.Write([]byte(tc.prefix + tc.input))

			before := collectAllLines(p)
			if len(before) < len(tc.wantBefore) {
				t.Fatalf("before resize: got %d lines %q, want at least %d %q", len(before), before, len(tc.wantBefore), tc.wantBefore)
			}
			for i, want := range tc.wantBefore {
				if before[i] != want {
					t.Errorf("before resize row %d = %q, want %q (all=%q)", i, before[i], want, before)
				}
			}

			p.Resize(20, tc.rows)
			after := collectAllLines(p)
			found := false
			for _, ln := range after {
				if ln == tc.wantJoined {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("after widening to 20 cols: want joined line %q, got %q", tc.wantJoined, after)
			}
		})
	}
}

func BenchmarkReflowResize5000Lines(b *testing.B) {
	p := NewPaneVT(100, 50, 5000)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	line := strings.Repeat("word ", 26) + "\r\n" // 130 chars -> wraps at 100 cols
	for i := 0; i < 2500; i++ {
		p.Write([]byte(line))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			p.Resize(140, 50)
		} else {
			p.Resize(100, 50)
		}
	}
}
