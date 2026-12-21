package vt

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func newTestPaneWithClock(cols, rows, scrollback int, start time.Time) (*PaneVT, func(time.Duration)) {
	now := start
	p := NewPaneVT(cols, rows, scrollback)
	p.DrainReplies(func([]byte) {})
	p.nowFn = func() time.Time { return now }
	advance := func(d time.Duration) {
		now = now.Add(d)
	}
	return p, advance
}

func countOccurrences(lines []string, needle string) int {
	n := 0
	for _, ln := range lines {
		if strings.Contains(ln, needle) {
			n++
		}
	}
	return n
}

func assertSBWrappedAligned(t *testing.T, p *PaneVT) {
	t.Helper()
	p.mu.RLock()
	sbLen := p.sb.Len()
	wrapLen := len(p.wt.sbWrapped)
	p.mu.RUnlock()
	if sbLen != wrapLen {
		t.Fatalf("sbWrapped drift: sb.Len()=%d len(sbWrapped)=%d", sbLen, wrapLen)
	}
}

func populateConversation(p *PaneVT, turns int) {
	var b strings.Builder
	for i := 1; i <= turns; i++ {
		fmt.Fprintf(&b, "turn-%03d conversation line with payload alpha-%03d\r\n", i, i)
	}
	b.WriteString("prompt-line-1: > \r\n")
	b.WriteString("prompt-line-2: model=kiro-default")
	p.Write([]byte(b.String()))
}

func TestPostResizeED3ClippedRedrawPreservesScrollback(t *testing.T) {
	cases := []struct {
		name      string
		initCols  int
		initRows  int
		newCols   int
		newRows   int
		clearSeq  string
		splitED   bool
		redraw    string
		wantTurns []int
	}{
		{
			name:      "width_shrink_2J_3J_prompt_only",
			initCols:  80,
			initRows:  20,
			newCols:   55,
			newRows:   20,
			clearSeq:  "\x1b[2J\x1b[3J\x1b[H",
			redraw:    "prompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 50, 60},
		},
		{
			name:      "width_grow_2J_3J_prompt_only",
			initCols:  55,
			initRows:  20,
			newCols:   100,
			newRows:   20,
			clearSeq:  "\x1b[2J\x1b[3J\x1b[H",
			redraw:    "prompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 50, 60},
		},
		{
			name:      "height_shrink_2J_3J_clipped_tail",
			initCols:  80,
			initRows:  20,
			newCols:   80,
			newRows:   10,
			clearSeq:  "\x1b[2J\x1b[3J\x1b[H",
			redraw:    "turn-058 conversation line with payload alpha-058\r\nturn-059 conversation line with payload alpha-059\r\nturn-060 conversation line with payload alpha-060\r\nprompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 57, 58, 59, 60},
		},
		{
			name:      "height_grow_2J_3J_prompt_only",
			initCols:  80,
			initRows:  12,
			newCols:   80,
			newRows:   30,
			clearSeq:  "\x1b[2J\x1b[3J\x1b[H",
			redraw:    "prompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 50, 60},
		},
		{
			name:      "reversed_3J_2J_prompt_only",
			initCols:  80,
			initRows:  20,
			newCols:   60,
			newRows:   20,
			clearSeq:  "\x1b[3J\x1b[2J\x1b[H",
			redraw:    "prompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 50, 60},
		},
		{
			name:      "split_chunks_2J_then_3J_prompt_only",
			initCols:  80,
			initRows:  20,
			newCols:   60,
			newRows:   20,
			splitED:   true,
			redraw:    "prompt-line-1: > \r\nprompt-line-2: model=kiro-default",
			wantTurns: []int{1, 20, 50, 60},
		},
	}

	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, advance := newTestPaneWithClock(tc.initCols, tc.initRows, 500, baseTime)
			defer p.Close()

			populateConversation(p, 60)
			if p.ScrollbackLen() == 0 {
				t.Fatalf("expected non-empty scrollback before resize")
			}

			if !p.Resize(tc.newCols, tc.newRows) {
				t.Fatalf("expected Resize(%d,%d) to succeed", tc.newCols, tc.newRows)
			}
			advance(15 * time.Millisecond)

			if tc.splitED {
				p.Write([]byte("\x1b[2J"))
				advance(5 * time.Millisecond)
				p.Write([]byte("\x1b[3J\x1b[H" + tc.redraw))
			} else {
				p.Write([]byte(tc.clearSeq + tc.redraw))
			}

			if got := p.ScrollbackLen(); got == 0 {
				t.Fatalf("scrollback was wiped (ScrollbackLen()==0) after post-resize clipped redraw")
			}
			assertSBWrappedAligned(t, p)

			all := collectAllLines(p)
			for _, turn := range tc.wantTurns {
				marker := fmt.Sprintf("turn-%03d", turn)
				if c := countOccurrences(all, marker); c != 1 {
					t.Fatalf("marker %q count = %d, want 1 (sbLen=%d)", marker, c, p.ScrollbackLen())
				}
			}
			// Prompt lines must not be duplicated between scrollback tail and live screen.
			if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
				t.Fatalf("prompt-line-1 duplicated: count=%d", c)
			}
			if c := countOccurrences(all, "prompt-line-2:"); c != 1 {
				t.Fatalf("prompt-line-2 duplicated: count=%d", c)
			}

			// Verify scrolling all the way up reaches turn-001.
			p.ScrollBy(p.ScrollbackLen())
			if !p.IsScrolled() {
				t.Fatalf("expected IsScrolled()==true after ScrollBy")
			}
			if topLine := p.LineText(p.ViewportTopAbsRow()); !strings.Contains(topLine, "turn-001") {
				t.Fatalf("top scrollback line = %q, want turn-001", topLine)
			}
		})
	}
}

func TestPostResizeED3FullHistoryRedrawNoDuplicates(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

	buildFull := func(turns int, prefix string) string {
		var b strings.Builder
		for i := 1; i <= turns; i++ {
			fmt.Fprintf(&b, "%sturn-%03d conversation line with payload alpha-%03d\r\n", prefix, i, i)
		}
		b.WriteString("prompt-line-1: > \r\n")
		b.WriteString("prompt-line-2: model=agy")
		return b.String()
	}

	t.Run("single_stage_mode2026_full_redraw", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
		defer p.Close()

		populateConversation(p, 60)
		p.ResizeWithFreeze(65, 20)
		advance(25 * time.Millisecond)

		p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[3J\x1b[H" + buildFull(60, "") + "\x1b[?2026l"))
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 15, 30, 45, 60} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("full redraw duplicated/lost %q: count=%d (sbLen=%d)", marker, c, p.ScrollbackLen())
			}
		}
		if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
			t.Fatalf("prompt-line-1 count = %d, want 1", c)
		}
	})

	t.Run("two_stage_agy_collapse_then_debounced_full_redraw", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
		defer p.Close()

		populateConversation(p, 60)
		p.ResizeWithFreeze(65, 20)

		// Stage 1 (+15ms): Ink collapses dense screen down to 2-line prompt via H + 0J.
		advance(15 * time.Millisecond)
		p.Write([]byte("\x1b[?2026h\x1b[H\x1b[0Jprompt-line-1: > \r\nprompt-line-2: model=agy\x1b[?2026l"))
		if p.ScrollbackLen() == 0 {
			t.Fatalf("expected scrollback preserved during Stage 1 collapse")
		}

		// Stage 2 (+950ms, still inside 1500ms postResizeWindow): agy emits 2J+3J+H + full 60 turns.
		advance(935 * time.Millisecond)
		p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[3J\x1b[H" + buildFull(60, "") + "\x1b[?2026l"))
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 20, 40, 60} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("two-stage full redraw duplicated/lost %q: count=%d (sbLen=%d)", marker, c, p.ScrollbackLen())
			}
		}
		if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
			t.Fatalf("two-stage prompt-line-1 count = %d, want 1", c)
		}
	})

	t.Run("multi_chunk_non_2026_full_redraw", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
		defer p.Close()

		populateConversation(p, 80)
		p.Resize(70, 20)
		advance(10 * time.Millisecond)

		full := "\x1b[2J\x1b[3J\x1b[H" + buildFull(80, "")
		// Deliver across 4 separate PTY chunks without Mode 2026.
		chunkSz := len(full) / 4
		for off := 0; off < len(full); off += chunkSz {
			end := min(len(full), off+chunkSz)
			p.Write([]byte(full[off:end]))
			advance(2 * time.Millisecond)
		}
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 25, 50, 80} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("multi-chunk full redraw %q count = %d, want 1 (sbLen=%d)", marker, c, p.ScrollbackLen())
			}
		}
	})

	t.Run("reformatted_full_redraw_no_verbatim_match", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
		defer p.Close()

		populateConversation(p, 60)
		p.Resize(70, 20)
		advance(15 * time.Millisecond)

		// App re-emits all 60 turns with a brand-new prefix so verbatim text differs.
		p.Write([]byte("\x1b[2J\x1b[3J\x1b[H" + buildFull(60, "[rewrapped] ")))
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 30, 60} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("reformatted full redraw %q count = %d, want 1 (sbLen=%d)", marker, c, p.ScrollbackLen())
			}
		}
	})

	t.Run("short_session_widened_3J_2J_full_redraw", func(t *testing.T) {
		p, advance := newTestPaneWithClock(40, 12, 500, baseTime)
		defer p.Close()

		populateConversation(p, 14)
		// Grow tall + wide so reflow pulls ALL scrollback onto visible screen (sbLen == 0).
		p.Resize(100, 30)
		if p.ScrollbackLen() != 0 {
			t.Fatalf("expected all rows pulled onto tall screen, got sbLen=%d", p.ScrollbackLen())
		}
		advance(10 * time.Millisecond)

		p.Write([]byte("\x1b[3J\x1b[2J\x1b[H" + buildFull(14, "")))
		assertSBWrappedAligned(t, p)
		if p.ScrollbackLen() != 0 {
			t.Fatalf("expected ScrollbackLen()==0 after full redraw on tall screen, got %d", p.ScrollbackLen())
		}
		all := collectAllLines(p)
		if c := countOccurrences(all, "turn-001"); c != 1 {
			t.Fatalf("turn-001 count = %d, want 1", c)
		}
	})
}

func TestPostResizeCUPHomeED0AndCursorUpED0PreservesHistory(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

	t.Run("cup_home_ed0_after_height_grow_pulls_scrollback_onto_screen", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 10, 500, baseTime)
		defer p.Close()

		populateConversation(p, 20)
		if p.ScrollbackLen() == 0 {
			t.Fatalf("expected scrollback before height grow")
		}
		// Grow height to 30: reflowResize pulls ALL 20 turns + prompt onto the visible screen.
		p.Resize(80, 30)
		if p.ScrollbackLen() != 0 {
			t.Fatalf("expected scrollback pulled onto 30-row screen, got %d", p.ScrollbackLen())
		}
		advance(10 * time.Millisecond)

		// crossterm MoveTo(0,0) + Clear(FromCursorDown) + prompt-only redraw.
		p.Write([]byte("\x1b[1;1H\x1b[0Jprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
		assertSBWrappedAligned(t, p)

		if p.ScrollbackLen() < 20 {
			t.Fatalf("expected 20 pulled-back turns preserved in scrollback after H+0J, got sbLen=%d", p.ScrollbackLen())
		}
		all := collectAllLines(p)
		for _, turn := range []int{1, 10, 20} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("marker %q count = %d, want 1", marker, c)
			}
		}
		if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
			t.Fatalf("prompt-line-1 count = %d, want 1", c)
		}
	})

	t.Run("cursor_up_clamped_to_top_plus_ed0_after_height_shrink", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
		defer p.Close()

		populateConversation(p, 40)
		p.Resize(80, 8)
		advance(10 * time.Millisecond)

		// Inline viewport CLI thinks its UI was 12 rows tall: sends CSI 12 A (clamps to row 0) + CR + CSI 0 J.
		p.Write([]byte("\x1b[12A\r\x1b[0Jprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 35, 40} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("marker %q count = %d, want 1 (sbLen=%d)", marker, c, p.ScrollbackLen())
			}
		}
		if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
			t.Fatalf("prompt-line-1 count = %d, want 1", c)
		}
	})

	t.Run("cup_home_ed0_full_redraw_has_no_duplicates", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 15, 500, baseTime)
		defer p.Close()

		populateConversation(p, 35)
		p.Resize(65, 15)
		advance(10 * time.Millisecond)

		var b strings.Builder
		b.WriteString("\x1b[H\x1b[J")
		for i := 1; i <= 35; i++ {
			fmt.Fprintf(&b, "turn-%03d conversation line with payload alpha-%03d\r\n", i, i)
		}
		b.WriteString("prompt-line-1: > \r\nprompt-line-2: model=kiro-default")
		p.Write([]byte(b.String()))
		assertSBWrappedAligned(t, p)

		all := collectAllLines(p)
		for _, turn := range []int{1, 18, 35} {
			marker := fmt.Sprintf("turn-%03d", turn)
			if c := countOccurrences(all, marker); c != 1 {
				t.Fatalf("H+J full redraw duplicated/lost %q: count=%d", marker, c)
			}
		}
	})

	t.Run("mid_screen_shell_prompt_ed0_does_not_corrupt_scrollback", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 12, 500, baseTime)
		defer p.Close()

		populateConversation(p, 20)
		p.Resize(70, 12)
		sbAfterResize := p.ScrollbackLen()
		advance(10 * time.Millisecond)

		// Standard bash/zsh/fish prompt redraw at bottom of screen (rows 0..9 hold visible history).
		p.Write([]byte("\x1b[1A\r\x1b[0Jprompt-line-1: > \r\nprompt-line-2: model=zsh"))
		assertSBWrappedAligned(t, p)

		if got := p.ScrollbackLen(); got != sbAfterResize {
			t.Fatalf("mid-screen shell ED 0 modified scrollback: got %d, want %d", got, sbAfterResize)
		}
		all := collectAllLines(p)
		if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
			t.Fatalf("shell prompt duplicated: count=%d", c)
		}
	})
}

func TestNonResizeExplicitED3StillClearsScrollback(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

	t.Run("explicit_3J_after_postResizeWindow_expires_clears_to_zero", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 16, 500, baseTime)
		defer p.Close()

		populateConversation(p, 50)
		p.Resize(60, 16)
		advance(15 * time.Millisecond)
		p.Write([]byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
		if p.ScrollbackLen() == 0 {
			t.Fatalf("expected scrollback preserved during post-resize window")
		}

		// Advance past postResizeWindow (1500ms): user runs `clear` / `printf '\033[3J'`.
		advance(postResizeWindow + 100*time.Millisecond)
		p.ScrollBy(10)
		p.Write([]byte("\x1b[3J"))
		assertSBWrappedAligned(t, p)

		if got := p.ScrollbackLen(); got != 0 {
			t.Fatalf("expected explicit non-resize CSI 3 J to clear scrollback to 0, got %d", got)
		}
		if got := p.ScrollOffset(); got != 0 {
			t.Fatalf("expected scrollOffset=0 after explicit CSI 3 J, got %d", got)
		}
	})

	t.Run("alt_screen_3J_clears_scrollback", func(t *testing.T) {
		p, advance := newTestPaneWithClock(80, 16, 500, baseTime)
		defer p.Close()

		populateConversation(p, 50)
		p.Resize(60, 16)
		advance(10 * time.Millisecond)
		p.Write([]byte("\x1b[?1049h\x1b[3J\x1b[?1049l"))
		assertSBWrappedAligned(t, p)
		if got := p.ScrollbackLen(); got != 0 {
			t.Fatalf("expected alt-screen CSI 3 J to clear scrollback to 0, got %d", got)
		}
	})
}

func TestPostResizeClippedRedrawFollowedByNewOutputDoesNotDropHistory(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
	defer p.Close()

	populateConversation(p, 60)
	p.Resize(65, 20)
	advance(10 * time.Millisecond)

	// kiro-cli clipped prompt-only redraw.
	p.Write([]byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected preserved scrollback after clipped redraw")
	}

	// Still inside postResizeWindow (+150ms), user submits a turn and gets a huge 90-line new response.
	advance(150 * time.Millisecond)
	var resp strings.Builder
	resp.WriteString("\r\n")
	for i := 1; i <= 90; i++ {
		fmt.Fprintf(&resp, "new-response-line-%03d generated after resize\r\n", i)
	}
	p.Write([]byte(resp.String()))
	assertSBWrappedAligned(t, p)

	all := collectAllLines(p)
	for _, want := range []string{"turn-001", "turn-030", "turn-060", "new-response-line-001", "new-response-line-090"} {
		if c := countOccurrences(all, want); c != 1 {
			t.Fatalf("after subsequent LLM output, %q count = %d, want 1 (sbLen=%d)", want, c, p.ScrollbackLen())
		}
	}
}

func TestRapidConsecutiveResizesPreserveHistoryWithoutMultiplication(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(100, 20, 1000, baseTime)
	defer p.Close()

	populateConversation(p, 50)

	// Simulate dragging a pane border across 6 widths, with kiro-cli emitting 2J+3J+H+prompt each time.
	widths := []int{88, 76, 64, 52, 70, 96}
	for _, w := range widths {
		p.Resize(w, 20)
		advance(40 * time.Millisecond)
		p.Write([]byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
		assertSBWrappedAligned(t, p)
	}

	all := collectAllLines(p)
	for _, turn := range []int{1, 10, 25, 40, 50} {
		marker := fmt.Sprintf("turn-%03d", turn)
		if c := countOccurrences(all, marker); c != 1 {
			t.Fatalf("after 6 consecutive drags, %q count = %d, want 1 (sbLen=%d)", marker, c, p.ScrollbackLen())
		}
	}
	if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
		t.Fatalf("after 6 consecutive drags, prompt-line-1 count = %d, want 1", c)
	}
}

func TestPostResizeRedrawnViewportWithChangedPromptBorders(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 16, 500, baseTime)
	defer p.Close()

	var initOut strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&initOut, "turn-%03d conversation text\r\n", i)
	}
	initOut.WriteString("╭──────────────────────────────╮\r\n")
	initOut.WriteString("│ > ask kiro                   │\r\n")
	initOut.WriteString("╰──────────────────────────────╯")
	p.Write([]byte(initOut.String()))

	p.Resize(55, 16)
	advance(15 * time.Millisecond)

	// kiro-cli redraws the last 5 turns + a narrower box-bordered prompt.
	var redraw strings.Builder
	redraw.WriteString("\x1b[2J\x1b[3J\x1b[H")
	for i := 36; i <= 40; i++ {
		fmt.Fprintf(&redraw, "turn-%03d conversation text\r\n", i)
	}
	redraw.WriteString("╭──────────────────╮\r\n")
	redraw.WriteString("│ > ask kiro       │\r\n")
	redraw.WriteString("╰──────────────────╯")
	p.Write([]byte(redraw.String()))
	assertSBWrappedAligned(t, p)

	all := collectAllLines(p)
	for _, turn := range []int{1, 20, 35, 36, 40} {
		marker := fmt.Sprintf("turn-%03d", turn)
		if c := countOccurrences(all, marker); c != 1 {
			t.Fatalf("viewport redraw with resized prompt box: %q count = %d, want 1", marker, c)
		}
	}
}

func TestCompactScrollbackRingOpsAndFullCapacityResizeGuard(t *testing.T) {
	// 1. Direct ring-buffer invariant test: DropFront -> PushCompact growth past len(lines) < maxLines.
	sb := newCompactScrollback(10)
	for i := 0; i < 4; i++ {
		sb.PushCompact(compactLine{cells: []compactCell{{r: rune('A' + i), flags: 1}}})
	}
	if dropped := sb.DropFront(2); dropped != 2 {
		t.Fatalf("DropFront(2) = %d, want 2", dropped)
	}
	// Push 6 more lines (crossing len(sb.lines)==4 while count < maxLines==10).
	for i := 4; i < 10; i++ {
		sb.PushCompact(compactLine{cells: []compactCell{{r: rune('A' + i), flags: 1}}})
	}
	if sb.Len() != 8 {
		t.Fatalf("sb.Len() = %d, want 8", sb.Len())
	}
	wantRunes := "CDEFGHIJ"
	for i := 0; i < sb.Len(); i++ {
		got := compactLineText(sb.Line(i))
		if got != wantRunes[i:i+1] {
			t.Fatalf("row %d = %q, want %q", i, got, wantRunes[i:i+1])
		}
	}
	// DeleteRange in the middle ("EF").
	if del := sb.DeleteRange(2, 2); del != 2 {
		t.Fatalf("DeleteRange(2,2) = %d, want 2", del)
	}
	wantAfterDel := "CDGHIJ"
	for i := 0; i < sb.Len(); i++ {
		if got := compactLineText(sb.Line(i)); got != wantAfterDel[i:i+1] {
			t.Fatalf("after DeleteRange row %d = %q, want %q", i, got, wantAfterDel[i:i+1])
		}
	}
	// TruncateTail keeps "CDG".
	if tr := sb.TruncateTail(3); tr != 3 {
		t.Fatalf("TruncateTail(3) = %d, want 3", tr)
	}
	if sb.Len() != 3 || compactLineText(sb.Line(2)) != "G" {
		t.Fatalf("after TruncateTail(3): len=%d last=%q", sb.Len(), compactLineText(sb.Line(2)))
	}

	// 2. Full-capacity scrollback (maxSB=40): both clipped and full redraw keep sbWrapped aligned.
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 12, 40, baseTime)
	defer p.Close()

	populateConversation(p, 80)
	if p.ScrollbackLen() != 40 {
		t.Fatalf("expected full ring sbLen=40, got %d", p.ScrollbackLen())
	}
	p.Resize(70, 12)
	advance(10 * time.Millisecond)

	// Stage 1 clipped collapse at full capacity.
	p.Write([]byte("\x1b[?2026h\x1b[H\x1b[0Jprompt-line-1: > \r\nprompt-line-2: model=agy\x1b[?2026l"))
	assertSBWrappedAligned(t, p)
	if p.ScrollbackLen() == 0 {
		t.Fatalf("expected preserved scrollback at full capacity")
	}

	// Stage 2 full redraw at full capacity -> zero duplicates, exact alignment.
	advance(500 * time.Millisecond)
	var full strings.Builder
	full.WriteString("\x1b[?2026h\x1b[2J\x1b[3J\x1b[H")
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&full, "turn-%03d conversation line with payload alpha-%03d\r\n", i, i)
	}
	full.WriteString("prompt-line-1: > \r\nprompt-line-2: model=agy\x1b[?2026l")
	p.Write([]byte(full.String()))
	assertSBWrappedAligned(t, p)

	all := collectAllLines(p)
	if c := countOccurrences(all, "turn-080"); c != 1 {
		t.Fatalf("full-capacity Stage 2 turn-080 count = %d, want 1", c)
	}
	if c := countOccurrences(all, "prompt-line-1:"); c != 1 {
		t.Fatalf("full-capacity Stage 2 prompt-line-1 count = %d, want 1", c)
	}
}

func TestReplacementPaintBypassesResizeGuard(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 12, 200, baseTime)
	defer p.Close()

	populateConversation(p, 40)
	p.Resize(60, 12)
	advance(10 * time.Millisecond)

	// herdr-core paint_state envelope (\x18\x1b[!p ... \x1b[2J\x1b[3J ... \x1b[?9001l) must
	// bypass the post-resize guard and clear scrollback to 0.
	p.Write([]byte("\x18\x1b[!p\x1b[2J\x1b[3J\x1b[HREPLACED_FRESH\x1b[?9001l"))
	assertSBWrappedAligned(t, p)
	if got := p.ScrollbackLen(); got != 0 {
		t.Fatalf("expected replacement paint CSI 2J+3J to clear scrollback to 0, got %d", got)
	}
}

func TestPostResizeClippedRedrawWhileScrolledUpKeepsViewportValid(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 12, 500, baseTime)
	defer p.Close()

	populateConversation(p, 60)
	p.ScrollBy(25)
	if !p.IsScrolled() {
		t.Fatalf("expected pane scrolled up before resize")
	}

	p.Resize(60, 12)
	advance(15 * time.Millisecond)
	p.Write([]byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
	assertSBWrappedAligned(t, p)

	if !p.IsScrolled() || p.ScrollOffset() <= 0 || p.ScrollOffset() > p.ScrollbackLen() {
		t.Fatalf("invalid scroll state after post-resize clipped redraw: scrolled=%v offset=%d sbLen=%d",
			p.IsScrolled(), p.ScrollOffset(), p.ScrollbackLen())
	}
}

func TestPostResizeBareED3FollowedByNormalOutputPreservesScrollback(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 16, 500, baseTime)
	defer p.Close()

	// 10 lines in scrollback + 16 on screen.
	populateConversation(p, 24)
	if p.ScrollbackLen() < 8 {
		t.Fatalf("expected >=8 scrollback lines, got %d", p.ScrollbackLen())
	}
	p.Resize(70, 16)
	advance(10 * time.Millisecond)

	// Bare CSI 3 J (no ED 2 / ED 0) followed 40ms later by 8 lines of normal output.
	p.Write([]byte("\x1b[3J"))
	advance(40 * time.Millisecond)
	p.Write([]byte("\r\nnew-1\r\nnew-2\r\nnew-3\r\nnew-4\r\nnew-5\r\nnew-6\r\nnew-7\r\nnew-8"))
	assertSBWrappedAligned(t, p)

	all := collectAllLines(p)
	for _, want := range []string{"turn-001", "turn-010", "turn-024", "new-8"} {
		if c := countOccurrences(all, want); c != 1 {
			t.Fatalf("bare ED 3 + normal output: %q count = %d, want 1", want, c)
		}
	}
}

func TestPostResizePreservedScrollbackSoftWrapFlagsRoundTrip(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(60, 10, 500, baseTime)
	defer p.Close()

	longLine := "LONG_WRAPPED_ENTRY alpha beta gamma delta epsilon zeta eta theta iota kappa lambda"
	p.Write([]byte(longLine + "\r\n"))
	populateConversation(p, 20)

	// Narrow to 40 cols + clipped kiro-cli 2J+3J+H+prompt redraw.
	p.Resize(40, 10)
	advance(15 * time.Millisecond)
	p.Write([]byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
	assertSBWrappedAligned(t, p)

	// Widen to 120 cols: preserved soft-wrap flags must unwrap longLine back into ONE intact row.
	advance(50 * time.Millisecond)
	p.Resize(120, 10)
	assertSBWrappedAligned(t, p)

	all := collectAllLines(p)
	found := false
	for _, ln := range all {
		if ln == longLine {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("soft-wrapped line in preserved scrollback failed to unwrap cleanly on widen: lines=%q", all[:min(len(all), 6)])
	}
}

func TestPostResizeCascadeTrimRepetitiveHistoryPrevented(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 20, 500, baseTime)
	defer p.Close()

	var init strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&init, "unique-header-%02d\r\n", i)
	}
	const retryLine = "retrying connection to upstream server"
	for i := 0; i < 80; i++ {
		init.WriteString(retryLine + "\r\n")
	}
	init.WriteString("prompt> ")
	p.Write([]byte(init.String()))

	p.Resize(70, 20)
	advance(10 * time.Millisecond)

	var redraw strings.Builder
	redraw.WriteString("\x1b[2J\x1b[3J\x1b[H")
	for i := 0; i < 19; i++ {
		redraw.WriteString(retryLine + "\r\n")
	}
	redraw.WriteString("prompt> ")
	p.Write([]byte(redraw.String()))
	assertSBWrappedAligned(t, p)

	if got := countOccurrences(collectAllLines(p), retryLine); got != 80 {
		t.Fatalf("after clipped redraw, retry line count = %d, want 80", got)
	}

	// Six subsequent single-byte writes 100ms apart inside postResizeWindow must NOT
	// cascade-trim additional repetitive history rows.
	for i := 0; i < 6; i++ {
		advance(100 * time.Millisecond)
		p.Write([]byte("."))
		assertSBWrappedAligned(t, p)
		if got := countOccurrences(collectAllLines(p), retryLine); got != 80 {
			t.Fatalf("after tick %d, retry line count = %d, want 80", i+1, got)
		}
	}
}

func TestFlushSyncGuardChangeBumpsContentGenForSearchCache(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	p, advance := newTestPaneWithClock(80, 12, 200, baseTime)
	defer p.Close()

	populateConversation(p, 40)
	// Warm the search cache before resize/clear.
	_, totalBefore := p.SearchMatchIndex("turn-001", 0, 0, 999)
	if totalBefore != 1 {
		t.Fatalf("before resize SearchMatchIndex total = %d, want 1", totalBefore)
	}
	p.mu.RLock()
	genBefore := p.contentGen
	p.mu.RUnlock()

	p.Resize(65, 12)
	advance(10 * time.Millisecond)
	// Leave a Mode 2026 block open with a clipped redraw so applyToEmuLocked defers reconcile
	// until FlushSync runs.
	p.Write([]byte("\x1b[?2026h\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default"))
	p.mu.RLock()
	genDuringSync := p.contentGen
	p.mu.RUnlock()

	if !p.FlushSync() {
		t.Fatalf("expected FlushSync to flush open sync block")
	}
	p.mu.RLock()
	genAfterFlush := p.contentGen
	p.mu.RUnlock()
	if genAfterFlush <= genDuringSync || genAfterFlush <= genBefore {
		t.Fatalf("expected FlushSync reconcile to bump contentGen: before=%d duringSync=%d after=%d", genBefore, genDuringSync, genAfterFlush)
	}
	// Verify prompt-line-1 wasn't duplicated and search index reflects the trimmed row count.
	if _, totPrompt := p.SearchMatchIndex("prompt-line-1:", 0, 0, 999); totPrompt != 1 {
		t.Fatalf("after FlushSync search index prompt-line-1 total = %d, want 1", totPrompt)
	}
}

func BenchmarkPostResizeArmedStreamingCost(b *testing.B) {
	p := NewPaneVT(200, 60, 4000)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	populateConversation(p, 3000)
	redraw := []byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default")
	line := []byte("streamed output line after resize 0123456789\r\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%400 == 0 {
			if (i/400)%2 == 0 {
				p.Resize(180, 60)
			} else {
				p.Resize(200, 60)
			}
			p.Write(redraw)
		}
		p.Write(line)
	}
}

func BenchmarkNormalWriteWithResizeGuardIdle(b *testing.B) {
	p := NewPaneVT(100, 30, 2000)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	sample := []byte("ordinary terminal output line with some text 0123456789\r\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Write(sample)
	}
}

func BenchmarkPostResizeClippedRedraw(b *testing.B) {
	p := NewPaneVT(100, 30, 2000)
	p.DrainReplies(func([]byte) {})
	defer p.Close()

	populateConversation(p, 500)
	redraw := []byte("\x1b[2J\x1b[3J\x1b[Hprompt-line-1: > \r\nprompt-line-2: model=kiro-default")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			p.Resize(80, 30)
		} else {
			p.Resize(100, 30)
		}
		p.Write(redraw)
	}
}
