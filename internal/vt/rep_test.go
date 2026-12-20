package vt

import (
	"bytes"
	"strings"
	"testing"
)

func paneRowText(p *PaneVT, row int) string {
	cols, _ := p.Size()
	var sb strings.Builder
	p.WithViewportRead(func(v *ViewportView) {
		for x := 0; x < cols; {
			c := v.CellAt(x, row)
			if c == nil || c.Content == "" {
				sb.WriteByte(' ')
				x++
				continue
			}
			sb.WriteString(c.Content)
			w := c.Width
			if w < 1 {
				w = 1
			}
			x += w
		}
	})
	return strings.TrimRight(sb.String(), " ")
}

func TestPaneVTREPMultiByteUTF8Divider(t *testing.T) {
	// Exact gh#57 reproduction: Claude Code divider after ASCII output.
	p := NewPaneVT(80, 24, 100)
	defer p.Close()

	p.Write([]byte("models)\r\n─\x1b[20b"))
	if got := paneRowText(p, 0); got != "models)" {
		t.Fatalf("row 0 = %q, want %q", got, "models)")
	}
	want := strings.Repeat("─", 21)
	if got := paneRowText(p, 1); got != want {
		t.Fatalf("row 1 = %q, want %q", got, want)
	}

	// Verify additional single-rune multi-byte UTF-8 glyphs: block elements, Braille, accented Latin, emoji.
	cases := []struct {
		name  string
		glyph string
		count int
	}{
		{name: "full block", glyph: "█", count: 8},
		{name: "upper half block", glyph: "▀", count: 6},
		{name: "lower half block", glyph: "▄", count: 6},
		{name: "braille", glyph: "⣿", count: 5},
		{name: "accented latin", glyph: "é", count: 7},
		{name: "single-rune emoji", glyph: "🔥", count: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pv := NewPaneVT(80, 10, 100)
			defer pv.Close()
			pv.Write([]byte("priorX\r\n" + tc.glyph + "\x1b[" + string(rune('0'+tc.count)) + "b"))
			wantRow := strings.Repeat(tc.glyph, tc.count+1)
			if got := paneRowText(pv, 1); got != wantRow {
				t.Fatalf("row 1 = %q, want %q", got, wantRow)
			}
		})
	}
}

func TestPaneVTREPSGRAndModesBetweenGlyphAndREP(t *testing.T) {
	p := NewPaneVT(80, 10, 100)
	defer p.Close()

	// SGR color change between '─' and REP: repeated cells must inherit the new red FG.
	p.Write([]byte("X\r\n─\x1b[31m\x1b[5b"))
	want := strings.Repeat("─", 6)
	if got := paneRowText(p, 1); got != want {
		t.Fatalf("row 1 = %q, want %q", got, want)
	}
	var hasFg0, hasFg1 bool
	p.WithViewportRead(func(v *ViewportView) {
		c0 := v.CellAt(0, 1)
		c1 := v.CellAt(1, 1)
		if c0 == nil || c1 == nil {
			t.Fatalf("expected non-nil cells at (0,1) and (1,1)")
		}
		hasFg0 = c0.Style.Fg != nil
		hasFg1 = c1.Style.Fg != nil
	})
	if hasFg0 {
		t.Fatalf("cell 0 should keep default FG")
	}
	if !hasFg1 {
		t.Fatalf("cell 1 (repeated after SGR 31) should have red FG, got nil")
	}

	// DEC mode sequence, OSC title (containing 'b' and ASCII), and APC string between glyph and REP.
	p2 := NewPaneVT(80, 10, 100)
	defer p2.Close()
	p2.Write([]byte("─\x1b[?25l\x1b]0;title with b and Z\x07\x1b_Ga=t,i=1;QUFB\x1b\\\x1b[4b"))
	if got := paneRowText(p2, 0); got != strings.Repeat("─", 5) {
		t.Fatalf("row 0 = %q, want %q", got, strings.Repeat("─", 5))
	}
}

func TestPaneVTREPSplitWrites(t *testing.T) {
	t.Run("split CSI across writes", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("models)\r\n─\x1b["))
		p.Write([]byte("20b"))
		if got := paneRowText(p, 1); got != strings.Repeat("─", 21) {
			t.Fatalf("row 1 = %q, want 21x '─'", got)
		}
	})

	t.Run("split UTF-8 rune before REP", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		// '─' is E2 94 80
		p.Write([]byte("models)\r\n\xe2\x94"))
		p.Write([]byte("\x80\x1b[10b"))
		if got := paneRowText(p, 1); got != strings.Repeat("─", 11) {
			t.Fatalf("row 1 = %q, want 11x '─'", got)
		}
	})

	t.Run("single byte writes", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		stream := []byte("models)\r\n─\x1b[31m\x1b[12b!")
		for _, b := range stream {
			p.Write([]byte{b})
		}
		want := strings.Repeat("─", 13) + "!"
		if got := paneRowText(p, 1); got != want {
			t.Fatalf("row 1 = %q, want %q", got, want)
		}
	})

	t.Run("split OSC across writes", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("─\x1b]0;split-title-"))
		p.Write([]byte("tailZ\x07\x1b[4b"))
		if got := paneRowText(p, 0); got != strings.Repeat("─", 5) {
			t.Fatalf("row 0 = %q, want 5x '─'", got)
		}
	})

	t.Run("OSC terminated directly by CSI b", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("─\x1b]0;mytitle\x1b[4bOK"))
		if got := paneRowText(p, 0); got != strings.Repeat("─", 5)+"OK" {
			t.Fatalf("row 0 = %q, want %q", got, strings.Repeat("─", 5)+"OK")
		}
	})

	t.Run("forced FlushSync mid-CSI", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("\x1b[?2026h─\x1b[5"))
		p.FlushSync()
		p.Write([]byte("bOK\x1b[?2026l"))
		if got := paneRowText(p, 0); got != strings.Repeat("─", 6)+"OK" {
			t.Fatalf("row 0 = %q, want %q", got, strings.Repeat("─", 6)+"OK")
		}
	})

	t.Run("forced FlushSync mid-CSI with long leading zeros", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("\x1b[?2026h─\x1b[" + strings.Repeat("0", 80) + "5"))
		p.FlushSync()
		p.Write([]byte("bOK\x1b[?2026l"))
		if got := paneRowText(p, 0); got != strings.Repeat("─", 6)+"OK" {
			t.Fatalf("row 0 = %q, want %q", got, strings.Repeat("─", 6)+"OK")
		}
	})

	t.Run("exhaustive 2-way splits of divider stream", func(t *testing.T) {
		stream := []byte("models)\r\n─\x1b[31m\x1b[20b\x1b[0m!")
		wantRow0 := "models)"
		wantRow1 := strings.Repeat("─", 21) + "!"
		for cut := 1; cut < len(stream); cut++ {
			p := NewPaneVT(80, 10, 100)
			p.Write(stream[:cut])
			p.Write(stream[cut:])
			r0 := paneRowText(p, 0)
			r1 := paneRowText(p, 1)
			p.Close()
			if r0 != wantRow0 || r1 != wantRow1 {
				t.Fatalf("split at %d: row0=%q row1=%q, want %q / %q", cut, r0, r1, wantRow0, wantRow1)
			}
		}
	})

	t.Run("DCS containing BEL and ASCII does not overwrite last glyph", func(t *testing.T) {
		p := NewPaneVT(80, 10, 100)
		defer p.Close()
		p.Write([]byte("─\x1bP+q544e\x07abc\x1b\\\x1b[4b"))
		if got := paneRowText(p, 0); got != strings.Repeat("─", 5) {
			t.Fatalf("row 0 = %q, want 5x '─'", got)
		}
	})
}

func TestPaneVTREPWideCJKAndWrapping(t *testing.T) {
	p := NewPaneVT(40, 10, 100)
	defer p.Close()

	p.Write([]byte("a中\x1b[5b"))
	want := "a" + strings.Repeat("中", 6)
	if got := paneRowText(p, 0); got != want {
		t.Fatalf("row 0 = %q, want %q", got, want)
	}
	// Cursor should advance by 1 ('a') + 6*2 ('中') = 13 columns.
	if cx, cy, _, _ := p.Cursor(); cx != 13 || cy != 0 {
		t.Fatalf("cursor = (%d,%d), want (13,0)", cx, cy)
	}

	// Verify wrapping across narrow width.
	pWrap := NewPaneVT(10, 5, 100)
	defer pWrap.Close()
	pWrap.Write([]byte("─\x1b[14b"))
	if got := paneRowText(pWrap, 0); got != strings.Repeat("─", 10) {
		t.Fatalf("wrapped row 0 = %q, want 10x '─'", got)
	}
	if got := paneRowText(pWrap, 1); got != strings.Repeat("─", 5) {
		t.Fatalf("wrapped row 1 = %q, want 5x '─'", got)
	}
}

func TestPaneVTREPASCIIAndDECSpecialGraphics(t *testing.T) {
	p := NewPaneVT(80, 10, 100)
	defer p.Close()

	// Standard ASCII REP, spaces, omitted/zero Pn, and extra param after semicolon.
	p.Write([]byte("abc\x1b[5b\r\n"))
	p.Write([]byte("x \x1b[4by\r\n"))
	p.Write([]byte("─\x1b[b|─\x1b[0b|a\x1b[b|a\x1b[0b|─\x1b[;9b\r\n"))
	// DEC Special Graphics ('q' -> '─') including split ESC ( 0.
	p.Write([]byte("\x1b(0q\x1b[5b\x1b(B\r\n"))
	p.Write([]byte("\x1b("))
	p.Write([]byte("0q\x1b[4b\x1b(B\r\n"))
	// Non-REP CSI ending in 'b' (private prefix / intermediate byte) must not repeat.
	p.Write([]byte("─\x1b[?5b\x1b[>5b\x1b[5 b!"))

	wantRows := []string{
		"abcccccc",
		"x     y",
		"──|──|aa|aa|──",
		strings.Repeat("─", 6),
		strings.Repeat("─", 5),
		"─!",
	}
	for row, want := range wantRows {
		if got := paneRowText(p, row); got != want {
			t.Fatalf("row %d = %q, want %q", row, got, want)
		}
	}
}

func TestPaneVTREPClearedByRISAndDECSTR(t *testing.T) {
	t.Run("fresh pane ignores REP", func(t *testing.T) {
		p := NewPaneVT(40, 10, 100)
		defer p.Close()
		p.Write([]byte("\x1b[5bOK"))
		if got := paneRowText(p, 0); got != "OK" {
			t.Fatalf("row 0 = %q, want %q", got, "OK")
		}
	})

	t.Run("RIS clears ASCII and UTF-8", func(t *testing.T) {
		p := NewPaneVT(40, 10, 100)
		defer p.Close()
		p.Write([]byte("abc\x1bc\x1b[5bX"))
		if got := paneRowText(p, 0); got != "X" {
			t.Fatalf("after ASCII+RIS row 0 = %q, want %q", got, "X")
		}
		p.Write([]byte("─\x1bc\x1b[5bY"))
		if got := paneRowText(p, 0); got != "Y" {
			t.Fatalf("after UTF-8+RIS row 0 = %q, want %q", got, "Y")
		}
	})

	t.Run("DECSTR clears ASCII and UTF-8", func(t *testing.T) {
		p := NewPaneVT(40, 10, 100)
		defer p.Close()
		p.Write([]byte("abc\x1b[!p\x1b[5b"))
		if got := paneRowText(p, 0); got != "abc" {
			t.Fatalf("after ASCII+DECSTR row 0 = %q, want %q", got, "abc")
		}
		p.Write([]byte("\r\n─\x1b[!p\x1b[5b"))
		if got := paneRowText(p, 1); got != "─" {
			t.Fatalf("after UTF-8+DECSTR row 1 = %q, want %q", got, "─")
		}
	})

	t.Run("consecutive ESC before stripped REP leaves no dangling ESC", func(t *testing.T) {
		p := NewPaneVT(40, 10, 100)
		defer p.Close()
		p.Write([]byte("abc\x1bc\x1b\x1b[5bOK"))
		if got := paneRowText(p, 0); got != "OK" {
			t.Fatalf("row 0 = %q, want %q", got, "OK")
		}
	})
}

func TestPaneVTREPMultiRuneGraphemeDoesNotRepeatStaleASCII(t *testing.T) {
	cases := []struct {
		name   string
		writes [][]byte
		want   string
	}{
		{
			name:   "combining acute",
			writes: [][]byte{[]byte("models)e\u0301\x1b[5b!")},
			want:   "models)e\u0301!",
		},
		{
			name:   "VS16 emoji",
			writes: [][]byte{[]byte("models)\u2764\ufe0f\x1b[5b!")},
			want:   "models)\u2764\ufe0f!",
		},
		{
			name:   "regional indicator flag",
			writes: [][]byte{[]byte("models)🇺🇸\x1b[5b!")},
			want:   "models)🇺🇸!",
		},
		{
			name:   "ZWJ family",
			writes: [][]byte{[]byte("models)👨\u200d👩\u200d👧\u200d👦\x1b[5b!")},
			want:   "models)👨\u200d👩\u200d👧\u200d👦!",
		},
		{
			name:   "keycap sequence",
			writes: [][]byte{[]byte("models)1\ufe0f\u20e3\x1b[5b!")},
			want:   "models)1\ufe0f\u20e3!",
		},
		{
			name:   "split combining mark",
			writes: [][]byte{[]byte("models)e"), []byte("\u0301\x1b[5b!")},
			// cvt flushes 'e' at end of write 1; write 2 places zero-width '\u0301' at
			// cursor without advancing, REP is suppressed, and '!' overwrites that cell.
			want: "models)e!",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPaneVT(80, 10, 100)
			defer p.Close()
			for _, w := range tc.writes {
				p.Write(w)
			}
			got := paneRowText(p, 0)
			if strings.Contains(got, "))))") || strings.Contains(got, "eeee") {
				t.Fatalf("stale ASCII leaked into REP output: %q", got)
			}
			if got != tc.want {
				t.Fatalf("row 0 = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPaneVTREPExcessivePnClamped(t *testing.T) {
	if got := repMaxRepeat(500, 200); got != repMaxRepeatCap {
		t.Fatalf("repMaxRepeat(500,200) = %d, want %d", got, repMaxRepeatCap)
	}

	// On an 80x24 pane (1920 cells), an enormous Pn must clamp to 1920 instead of hanging or OOMing.
	for _, tc := range []struct {
		name  string
		glyph string
	}{
		{name: "utf8", glyph: "─"},
		{name: "ascii", glyph: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPaneVT(80, 24, 500)
			defer p.Close()
			p.Write([]byte(tc.glyph + "\x1b[99999999999999999999b"))
			wantLine := strings.Repeat(tc.glyph, 80)
			// 1 original + 1920 clamped repeats = 1921 chars on 80x24:
			// 1 line scrolls into scrollback, rows 0..22 have 80x glyph, row 23 has 1x glyph.
			for row := 0; row < 23; row++ {
				if got := paneRowText(p, row); got != wantLine {
					t.Fatalf("row %d = %q, want 80x %q", row, got, tc.glyph)
				}
			}
			if got := paneRowText(p, 23); got != tc.glyph {
				t.Fatalf("row 23 = %q, want 1x %q", got, tc.glyph)
			}
			if sbLen := p.ScrollbackLen(); sbLen != 1 {
				t.Fatalf("scrollback len = %d, want 1 (exact 80*24 clamp)", sbLen)
			}
		})
	}
}

func BenchmarkPaneVTWriteREPDivider(b *testing.B) {
	p := NewPaneVT(120, 40, 2000)
	defer p.Close()
	payload := []byte("\x1b[1;1Hmodels)\r\n\x1b[38;2;120;120;120m─\x1b[119b\x1b[0m\r\n")
	// Warm up output scratch buffer.
	p.Write(payload)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Write(payload)
	}
}

func TestRepFilterZeroAllocOnNonREP(t *testing.T) {
	var f repFilter
	payload := []byte("\x1b[38;2;192;202;245mBuilding package internal/vt... done\x1b[0m\r\n")
	got := f.process(payload, 120, 40)
	if !bytes.Equal(got, payload) {
		t.Fatalf("non-REP payload modified")
	}
	if &got[0] != &payload[0] {
		t.Fatalf("expected original slice returned without copy on non-REP payload")
	}
}
