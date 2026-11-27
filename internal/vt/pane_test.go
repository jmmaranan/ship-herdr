package vt

import (
	"fmt"
	"strings"
	"testing"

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
