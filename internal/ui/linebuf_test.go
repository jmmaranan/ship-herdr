package ui

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

func TestLineBufDrawTextGraphemesAndVS16(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(20, 4)

	st := tcell.StyleDefault
	// Pre-populate row 0 with stale characters to verify continuation cells are never left dirty.
	for x := 0; x < 20; x++ {
		screen.Put(x, 0, "X", st)
	}

	var lb lineBuf
	lb.reset(20, " ", st)
	// ❤️ (2 cells), space (1), ⚠️ (2), space (1), é (1), space (1), 1️⃣ (2), "z" (1) => total 11 cells.
	text := "\u2764\ufe0f \u26a0\ufe0f e\u0301 1\ufe0f\u20e3z"
	wantW := runewidth.StringWidth(text)
	if wantW != 11 {
		t.Fatalf("StringWidth(%q) = %d, want 11", text, wantW)
	}
	lb.drawText(0, wantW, text, st)
	lb.drawText(wantW, 2, "OK", st)
	lb.flush(screen, 0, 0)

	checkCell := func(x int, wantStr string) {
		t.Helper()
		got, _, _ := screen.Get(x, 0)
		if got != wantStr {
			t.Errorf("cell(%d, 0) = %q, want %q", x, got, wantStr)
		}
	}

	checkCell(0, "\u2764\ufe0f")
	checkCell(2, " ")
	checkCell(3, "\u26a0\ufe0f")
	checkCell(5, " ")
	checkCell(6, "e\u0301")
	checkCell(7, " ")
	checkCell(8, "1\ufe0f\u20e3")
	// uniseg reports keycap width 1 while go-runewidth reports 2; flush must clear cell 9 rather than leaving 'X'.
	checkCell(9, " ")
	checkCell(10, "z")
	checkCell(11, "O")
	checkCell(12, "K")
}

func TestLineBufDrawTextVS16Truncation(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(10, 2)

	var lb lineBuf
	lb.reset(10, " ", tcell.StyleDefault)
	// "a❤️b" needs 1+2+1=4 cells; with maxW=2, 'a' fits at 0 and '❤️' (width 2) must truncate to '…' at col 1.
	lb.drawText(0, 2, "a\u2764\ufe0fb", tcell.StyleDefault)
	lb.flush(screen, 0, 0)

	if got, _, _ := screen.Get(0, 0); got != "a" {
		t.Fatalf("cell(0,0) = %q, want %q", got, "a")
	}
	if got, _, _ := screen.Get(1, 0); got != "…" {
		t.Fatalf("cell(1,0) = %q, want %q", got, "…")
	}
}

func TestDrawTextGraphemesAndVS16(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(16, 2)

	st := tcell.StyleDefault
	for x := 0; x < 16; x++ {
		screen.Put(x, 0, "X", st)
	}

	text := "\u2764\ufe0f 1\ufe0f\u20e3!"
	w := runewidth.StringWidth(text)
	if w != 6 {
		t.Fatalf("StringWidth(%q) = %d, want 6", text, w)
	}
	drawText(screen, 0, 0, w, text, st)
	drawText(screen, w, 0, 2, "hi", st)

	if got, _, _ := screen.Get(0, 0); got != "\u2764\ufe0f" {
		t.Errorf("cell(0,0) = %q, want ❤️", got)
	}
	if got, _, _ := screen.Get(2, 0); got != " " {
		t.Errorf("cell(2,0) = %q, want space", got)
	}
	if got, _, _ := screen.Get(3, 0); got != "1\ufe0f\u20e3" {
		t.Errorf("cell(3,0) = %q, want 1️⃣", got)
	}
	if got, _, _ := screen.Get(4, 0); got != " " {
		t.Errorf("cell(4,0) = %q, want cleared space", got)
	}
	if got, _, _ := screen.Get(5, 0); got != "!" {
		t.Errorf("cell(5,0) = %q, want !", got)
	}
	if got, _, _ := screen.Get(6, 0); got != "h" {
		t.Errorf("cell(6,0) = %q, want h", got)
	}
}

func TestTruncateRunewidthRespectsVS16AndGraphemes(t *testing.T) {
	cases := []struct {
		in   string
		maxW int
		want string
	}{
		{in: "hello", maxW: 5, want: "hello"},
		{in: "hello!", maxW: 5, want: "hell…"},
		{in: "\u2764\ufe0fabcd", maxW: 5, want: "\u2764\ufe0fab…"},
		{in: "\u26a0\ufe0f\u26a0\ufe0f\u26a0\ufe0f", maxW: 5, want: "\u26a0\ufe0f\u26a0\ufe0f…"},
		{in: "\u2764\ufe0f", maxW: 1, want: "…"},
		{in: "\U0001f3f3\ufe0f\u200d\U0001f308abc", maxW: 4, want: "\U0001f3f3\ufe0f\u200d\U0001f308a…"},
		{in: "abc", maxW: 0, want: ""},
	}
	for _, tc := range cases {
		got := truncateRunewidth(tc.in, tc.maxW)
		if got != tc.want {
			t.Errorf("truncateRunewidth(%q, %d) = %q, want %q", tc.in, tc.maxW, got, tc.want)
		}
		if gw := runewidth.StringWidth(got); gw > tc.maxW {
			t.Errorf("StringWidth(truncateRunewidth(%q, %d)) = %d > %d", tc.in, tc.maxW, gw, tc.maxW)
		}
	}
}
