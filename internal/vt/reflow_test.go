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
