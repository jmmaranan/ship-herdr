package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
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

func TestHotkeyChipsGraphemeClusters(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	samples := []struct {
		name  string
		glyph string
	}{
		{"vs16", "\u26a0\ufe0f"}, // ⚠️
		{"zwj", "\U0001f468\u200d\U0001f469\u200d\U0001f467\u200d\U0001f466"}, // 👨‍👩‍👧‍👦
		{"flag", "\U0001f1f5\U0001f1ed"},                                      // 🇵🇭
		{"keycap", "1\ufe0f\u20e3"},                                           // 1️⃣
	}

	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(40, 8)

	for _, sc := range samples {
		t.Run(sc.name, func(t *testing.T) {
			// Mode A: explicit KeyHint + Label (covers loops 1, 2, 4, 5).
			chipA := HotkeyChip{KeyHint: sc.glyph, Label: sc.glyph + "ok", HotkeyIdx: -1, Tone: ChipIdle}
			// Width: 1 pad + 2 (hint) + 1 space + 2 (glyph) + 2 ("ok") + 1 pad = 9.
			if gotW := chipA.Width(); gotW != 9 {
				t.Fatalf("chipA.Width() = %d, want 9", gotW)
			}

			var lb lineBuf
			lb.reset(20, " ", tcell.StyleDefault)
			for x := 0; x < 20; x++ {
				screen.Put(x, 0, "X", tcell.StyleDefault)
			}
			drawHotkeyChipInto(&lb, 0, chipA, pal)
			lb.flush(screen, 0, 0)

			checkRow := func(y int, label string) {
				t.Helper()
				if g, _, _ := screen.Get(1, y); g != sc.glyph {
					t.Errorf("%s col 1 = %q, want %q", label, g, sc.glyph)
				}
				// For keycaps where tcell's internal width is 1 while go-runewidth is 2,
				// trailing cell 2 must be explicitly cleared (not stale 'X').
				if sc.name == "keycap" {
					if g, _, _ := screen.Get(2, y); g != " " {
						t.Errorf("%s col 2 (keycap continuation) = %q, want \" \"", label, g)
					}
				}
				if g, _, _ := screen.Get(3, y); g != " " {
					t.Errorf("%s col 3 (separator) = %q, want \" \"", label, g)
				}
				if g, _, _ := screen.Get(4, y); g != sc.glyph {
					t.Errorf("%s col 4 = %q, want %q", label, g, sc.glyph)
				}
				if g, _, _ := screen.Get(6, y); g != "o" {
					t.Errorf("%s col 6 = %q, want \"o\"", label, g)
				}
				if g, _, _ := screen.Get(7, y); g != "k" {
					t.Errorf("%s col 7 = %q, want \"k\"", label, g)
				}
			}
			checkRow(0, "drawHotkeyChipInto(KeyHint)")

			for x := 0; x < 20; x++ {
				screen.Put(x, 1, "X", tcell.StyleDefault)
			}
			mg := ModalGeometry{DesktopCtrl: true}
			drawModalHotkeyChip(screen, 0, 1, 20, chipA, pal, "btnA", &mg)
			checkRow(1, "drawModalHotkeyChip(KeyHint)")

			// Mode B: Label with HotkeyIdx + CtrlPrefix (covers loops 3, 6).
			chipB := HotkeyChip{Label: sc.glyph + "go", HotkeyIdx: 1, CtrlPrefix: true, Tone: ChipIdle}
			// Width: 1 pad + 2 (glyph) + 1 ('^') + 2 ("go") + 1 pad = 7.
			if gotW := chipB.Width(); gotW != 7 {
				t.Fatalf("chipB.Width() = %d, want 7", gotW)
			}

			lb.reset(20, " ", tcell.StyleDefault)
			for x := 0; x < 20; x++ {
				screen.Put(x, 2, "X", tcell.StyleDefault)
			}
			drawHotkeyChipInto(&lb, 0, chipB, pal)
			lb.flush(screen, 0, 2)

			checkHotkeyRow := func(y int, label string) {
				t.Helper()
				if g, _, _ := screen.Get(1, y); g != sc.glyph {
					t.Errorf("%s col 1 = %q, want %q", label, g, sc.glyph)
				}
				if g, _, _ := screen.Get(3, y); g != "^" {
					t.Errorf("%s col 3 = %q, want \"^\"", label, g)
				}
				if g, _, _ := screen.Get(4, y); g != "g" {
					t.Errorf("%s col 4 = %q, want \"g\"", label, g)
				}
				if g, _, _ := screen.Get(5, y); g != "o" {
					t.Errorf("%s col 5 = %q, want \"o\"", label, g)
				}
			}
			checkHotkeyRow(2, "drawHotkeyChipInto(HotkeyIdx)")

			for x := 0; x < 20; x++ {
				screen.Put(x, 3, "X", tcell.StyleDefault)
			}
			drawModalHotkeyChip(screen, 0, 3, 20, chipB, pal, "btnB", &mg)
			checkHotkeyRow(3, "drawModalHotkeyChip(HotkeyIdx)")
		})
	}
}

func TestWrapPlainTextGraphemeClusters(t *testing.T) {
	// Mix VS16, ZWJ, regional indicator flag, and keycap in one paragraph.
	const (
		vs16   = "\u26a0\ufe0f"
		zwj    = "\U0001f468\u200d\U0001f469\u200d\U0001f467\u200d\U0001f466"
		flag   = "\U0001f1f5\U0001f1ed"
		keycap = "1\ufe0f\u20e3"
	)
	text := vs16 + " " + zwj + " " + flag + " " + keycap + " end"
	lines := wrapPlainText(text, 6)
	if len(lines) < 2 {
		t.Fatalf("expected wrapped lines, got %q", lines)
	}
	rejoined := strings.Join(lines, " ")
	for _, g := range []string{vs16, zwj, flag, keycap} {
		if !strings.Contains(rejoined, g) {
			t.Errorf("grapheme %q was corrupted/split by wrapPlainText: %q", g, lines)
		}
	}
	for i, ln := range lines {
		if w := runewidth.StringWidth(ln); w > 6 {
			t.Errorf("wrapPlainText line %d (%q) width = %d > 6", i, ln, w)
		}
	}
}

func TestDrawerGraphemeWidthHelpers(t *testing.T) {
	const (
		vs16   = "\u2764\ufe0f"                                               // ❤️ (width 2)
		zwj    = "\U0001f468\u200d\U0001f469\u200d\U0001f467\u200d\U0001f466" // 👨‍👩‍👧‍👦 (width 2)
		flag   = "\U0001f1f5\U0001f1ed"                                       // 🇵🇭 (width 2)
		keycap = "1\ufe0f\u20e3"                                              // 1️⃣ (width 2)
	)
	pal := config.PaletteByName("catppuccin")

	// 1. expandTabs: each width-2 grapheme advances col by 2 -> tab to stop 4 inserts 2 spaces.
	for _, g := range []string{vs16, zwj, flag, keycap} {
		got := expandTabs(g+"\tx", 4)
		want := g + "  x"
		if got != want {
			t.Errorf("expandTabs(%q+tab+x, 4) = %q, want %q", g, got, want)
		}
	}

	// 2. tailToWidth: never splits a grapheme cluster and respects cluster display widths.
	all := vs16 + zwj + flag + keycap // total width 8 (4 clusters x 2)
	if got := tailToWidth(all, 5); got != flag+keycap {
		t.Errorf("tailToWidth(all, 5) = %q, want %q", got, flag+keycap)
	}
	if got := tailToWidth(all, 4); got != flag+keycap {
		t.Errorf("tailToWidth(all, 4) = %q, want %q", got, flag+keycap)
	}
	if got := tailToWidth("a"+zwj+"b", 3); got != zwj+"b" {
		t.Errorf("tailToWidth(a+zwj+b, 3) = %q, want %q", got, zwj+"b")
	}

	// 3. wrapExpandedLine: keeps clusters intact, wraps by cluster width (maxW=5 -> 2 clusters=4 cols per seg).
	segs := wrapExpandedLine(all+"x", 5)
	if len(segs) != 2 {
		t.Fatalf("wrapExpandedLine(all+x, 5) segs=%+v, want 2 segments", segs)
	}
	s0 := (all + "x")[segs[0][0]:segs[0][1]]
	s1 := (all + "x")[segs[1][0]:segs[1][1]]
	if s0 != vs16+zwj || s1 != flag+keycap+"x" {
		t.Errorf("wrapExpandedLine segments = (%q, %q), want (%q, %q)", s0, s1, vs16+zwj, flag+keycap+"x")
	}

	// 4. syntaxTintClusters + drawSyntaxTintedRange + drawSyntaxTintedScrolled:
	//    Verify keycap outside quotes (leading ASCII '1') is NOT split by numeric literal lexing,
	//    and ZWJ/flag/VS16 render intact with proper column widths and left-scroll padding.
	code := keycap + " " + zwj + " \"" + vs16 + flag + "\""
	styled := syntaxTintClusters(code, ".go", pal.SidebarBg, pal)
	if len(styled) == 0 || styled[0].str != keycap || styled[0].w != 2 {
		t.Fatalf("syntaxTintClusters split keycap: first cluster = %+v, want str=%q w=2", styled[0], keycap)
	}

	var lb lineBuf
	lb.reset(20, " ", tcell.StyleDefault)
	drawSyntaxTintedRange(&lb, 0, 12, code, 0, len(code), ".go", pal.SidebarBg, pal)
	if lb.cells[0].str != keycap || !lb.cells[1].skip {
		t.Errorf("drawSyntaxTintedRange keycap cells = (%+v, %+v)", lb.cells[0], lb.cells[1])
	}
	if lb.cells[3].str != zwj || !lb.cells[4].skip {
		t.Errorf("drawSyntaxTintedRange zwj cells = (%+v, %+v)", lb.cells[3], lb.cells[4])
	}
	if lb.cells[7].str != vs16 || !lb.cells[8].skip || lb.cells[9].str != flag || !lb.cells[10].skip {
		t.Errorf("drawSyntaxTintedRange vs16/flag cells = (%+v,%+v,%+v,%+v)", lb.cells[7], lb.cells[8], lb.cells[9], lb.cells[10])
	}

	// Scroll by 1 column (mid-keycap) -> col 0 padded with ' ', col 1 is ' ', col 2 is zwj.
	lb.reset(10, " ", tcell.StyleDefault)
	drawSyntaxTintedScrolled(&lb, 0, 8, code, 1, true, ".go", pal.SidebarBg, pal)
	if lb.cells[0].str != " " || lb.cells[1].str != " " || lb.cells[2].str != zwj || !lb.cells[3].skip {
		t.Errorf("drawSyntaxTintedScrolled(colScroll=1) = (%q,%q,%q,skip=%v)", lb.cells[0].str, lb.cells[1].str, lb.cells[2].str, lb.cells[3].skip)
	}

	// 5. drawPlainTextScrolled: right-edge ellipsis clears leading cell of flush width-2 ZWJ cluster.
	lb.reset(10, " ", tcell.StyleDefault)
	drawPlainTextScrolled(&lb, 0, 4, "ab"+zwj+"z", 0, false, tcell.StyleDefault, pal.SidebarBg, pal)
	if lb.cells[0].str != "a" || lb.cells[1].str != "b" || lb.cells[2].str != " " || lb.cells[2].skip || lb.cells[3].str != "…" {
		t.Errorf("drawPlainTextScrolled ellipsis over flush ZWJ = (%+v,%+v,%+v,%+v)", lb.cells[0], lb.cells[1], lb.cells[2], lb.cells[3])
	}
	// Left-scroll straddling flag at colScroll=1 pads trailing cell cleanly and places next cluster at col 1.
	lb.reset(10, " ", tcell.StyleDefault)
	drawPlainTextScrolled(&lb, 0, 6, flag+vs16+"x", 1, true, tcell.StyleDefault, pal.SidebarBg, pal)
	if lb.cells[0].str != " " || lb.cells[1].str != vs16 || !lb.cells[2].skip || lb.cells[3].str != "x" {
		t.Errorf("drawPlainTextScrolled(colScroll=1) = (%+v,%+v,%+v,%+v)", lb.cells[0], lb.cells[1], lb.cells[2], lb.cells[3])
	}
}
