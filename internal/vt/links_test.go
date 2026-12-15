package vt

import (
	"fmt"
	"reflect"
	"testing"
)

func TestOSC8HyperlinksBELAndST(t *testing.T) {
	p := NewPaneVT(80, 6, 100)
	defer p.Close()

	// Row 0: OSC 8 with BEL terminator (\x07).
	p.Write([]byte("Click \x1b]8;;https://example.com/bel\x07here now\x1b]8;;\x07 done\r\n"))
	// Row 1: OSC 8 with ST terminator (\x1b\\) + params (id=foo) + wide CJK prefix.
	p.Write([]byte("日本語 \x1b]8;id=abc;https://herdr.dev/docs\x1b\\open\x1b]8;;\x1b\\\r\n"))
	// Row 2: OSC 8 whose visible text looks like a different file:line -> OSC 8 takes priority.
	p.Write([]byte("\x1b]8;;https://github.com/org/repo/blob/main/a.go#L9\x07src/a.go:9\x1b]8;;\x07\r\n"))

	links0 := p.LinksOnRow(0)
	if len(links0) != 1 {
		t.Fatalf("row 0 links = %+v, want 1", links0)
	}
	want0 := DetectedLink{
		Kind:     LinkOSC8,
		Target:   "https://example.com/bel",
		AbsRow:   0,
		StartCol: 6,
		EndCol:   13, // "here now" = cols 6..13
	}
	if links0[0] != want0 {
		t.Fatalf("row 0 link = %+v, want %+v", links0[0], want0)
	}
	if got, ok := p.LinkAt(0, 10); !ok || got != want0 {
		t.Fatalf("LinkAt(0, 10) = (%+v, %v), want (%+v, true)", got, ok, want0)
	}
	if _, ok := p.LinkAt(0, 5); ok {
		t.Fatal("expected no link at (0, 5)")
	}

	// Row 1: "日本語 " occupies cols 0..6 (3 CJK chars * 2 + 1 space = 7 cols), "open" is cols 7..10.
	links1 := p.LinksOnRow(1)
	if len(links1) != 1 {
		t.Fatalf("row 1 links = %+v, want 1", links1)
	}
	want1 := DetectedLink{
		Kind:     LinkOSC8,
		Target:   "https://herdr.dev/docs",
		AbsRow:   1,
		StartCol: 7,
		EndCol:   10,
	}
	if links1[0] != want1 {
		t.Fatalf("row 1 link = %+v, want %+v", links1[0], want1)
	}

	// Row 2: OSC 8 suppresses overlapping LinkFileLine.
	links2 := p.LinksOnRow(2)
	if len(links2) != 1 || links2[0].Kind != LinkOSC8 || links2[0].Target != "https://github.com/org/repo/blob/main/a.go#L9" {
		t.Fatalf("row 2 links = %+v, want single OSC8 link", links2)
	}
}

func TestScanLineLinksURLsAndPunctuation(t *testing.T) {
	// Trailing punctuation & unbalanced parens vs balanced Wikipedia parens.
	line := `See (https://example.com/a), https://en.wikipedia.org/wiki/Go_(programming_language). Also file:///tmp/report.html;`
	got := ScanLineLinks(line)
	if len(got) != 3 {
		t.Fatalf("got %d links: %+v", len(got), got)
	}
	wantTargets := []string{
		"https://example.com/a",
		"https://en.wikipedia.org/wiki/Go_(programming_language)",
		"file:///tmp/report.html",
	}
	for i, wt := range wantTargets {
		if got[i].Kind != LinkURL || got[i].Target != wt {
			t.Errorf("link[%d] = (%v, %q), want (url, %q)", i, got[i].Kind, got[i].Target, wt)
		}
	}
	// Check exact column bounds on first URL: "See (" is 5 cols -> 5..25.
	if got[0].StartCol != 5 || got[0].EndCol != 5+len("https://example.com/a")-1 {
		t.Errorf("first URL cols = %d..%d, want %d..%d", got[0].StartCol, got[0].EndCol, 5, 5+len("https://example.com/a")-1)
	}

	// Balanced parens wrapped inside outer parens: "(https://en.wikipedia.org/wiki/Go_(programming_language))."
	wrapped := "(https://en.wikipedia.org/wiki/Go_(programming_language))."
	wg := ScanLineLinks(wrapped)
	if len(wg) != 1 || wg[0].Target != "https://en.wikipedia.org/wiki/Go_(programming_language)" {
		t.Fatalf("wrapped wikipedia URL = %+v", wg)
	}

	// Wide CJK prefix before URL: "リンク: " -> 3*2 + 2 = 8 cols.
	wideLine := "リンク: https://example.com/ok!"
	wideGot := ScanLineLinks(wideLine)
	if len(wideGot) != 1 {
		t.Fatalf("wide URL links = %+v", wideGot)
	}
	if wideGot[0].StartCol != 8 || wideGot[0].EndCol != 8+len("https://example.com/ok")-1 || wideGot[0].Target != "https://example.com/ok" {
		t.Fatalf("wide URL = %+v", wideGot[0])
	}
}

func TestScanLineLinksFileLineAndNegatives(t *testing.T) {
	line := "err at internal/app/input.go:420 and ./cmd/ship/main.go:12:5 and (/tmp/foo.go:9) and src/lib.rs:42 and main.go:7"
	got := ScanLineLinks(line)
	if len(got) != 5 {
		t.Fatalf("expected 5 file links, got %d: %+v", len(got), got)
	}

	type wantFile struct {
		path, target string
		line, col    int
	}
	wants := []wantFile{
		{"internal/app/input.go", "internal/app/input.go:420", 420, 0},
		{"cmd/ship/main.go", "cmd/ship/main.go:12:5", 12, 5},
		{"/tmp/foo.go", "/tmp/foo.go:9", 9, 0},
		{"src/lib.rs", "src/lib.rs:42", 42, 0},
		{"main.go", "main.go:7", 7, 0},
	}
	for i, w := range wants {
		g := got[i]
		if g.Kind != LinkFileLine || g.Path != w.path || g.Target != w.target || g.Line != w.line || g.Col != w.col {
			t.Errorf("file[%d] = %+v, want %+v", i, g, w)
		}
	}

	// Negative tests: timestamps, URLs with ports, bare host:port, IPs, plain key:num must NOT become LinkFileLine.
	negatives := []string{
		"2026-11-27T14:35:00 server started at 14:35:00",
		"listening on 127.0.0.1:8080 and localhost:3000 and example.com:443",
		"error:12 warning:99 status:200",
	}
	for _, neg := range negatives {
		if links := ScanLineLinks(neg); len(links) != 0 {
			t.Errorf("expected 0 links for %q, got %+v", neg, links)
		}
	}

	// URL with port must be LinkURL only, never LinkFileLine.
	urlPort := "visit https://example.com:8443/api/v1"
	upLinks := ScanLineLinks(urlPort)
	if len(upLinks) != 1 || upLinks[0].Kind != LinkURL || upLinks[0].Target != "https://example.com:8443/api/v1" {
		t.Fatalf("URL with port = %+v, want single LinkURL", upLinks)
	}

	// Wide prefix on PaneVT row with file:line.
	p := NewPaneVT(80, 4, 100)
	defer p.Close()
	p.Write([]byte("错误 internal/vt/links.go:18:3\r\n"))
	// "错误 " = 2*2 + 1 = 5 cols.
	rowLinks := p.LinksOnRow(0)
	if len(rowLinks) != 1 || rowLinks[0].Kind != LinkFileLine || rowLinks[0].StartCol != 5 || rowLinks[0].EndCol != 5+len("internal/vt/links.go:18:3")-1 {
		t.Fatalf("wide PaneVT file link = %+v", rowLinks)
	}
}

func TestWordBoundsAtAndLineBoundsAt(t *testing.T) {
	p := NewPaneVT(40, 4, 100)
	defer p.Close()

	// Row 0: word, spaces, punctuation, wide word.
	p.Write([]byte("hello_world   --- 日本語!\r\n"))
	// Row 1: blank line.
	p.Write([]byte("\r\n"))

	// Click inside "hello_world" (cols 0..10).
	s, e, ok := p.WordBoundsAt(0, 4)
	if !ok || s != 0 || e != 10 {
		t.Fatalf("word bounds = (%d,%d,%v), want (0,10,true)", s, e, ok)
	}
	// Click inside spaces (cols 11..13).
	s, e, ok = p.WordBoundsAt(0, 12)
	if !ok || s != 11 || e != 13 {
		t.Fatalf("space bounds = (%d,%d,%v), want (11,13,true)", s, e, ok)
	}
	// Click inside "---" punctuation run (cols 14..16).
	s, e, ok = p.WordBoundsAt(0, 15)
	if !ok || s != 14 || e != 16 {
		t.Fatalf("punct bounds = (%d,%d,%v), want (14,16,true)", s, e, ok)
	}
	// Click on continuation cell of wide CJK word "日本語" (cols 18..23).
	s, e, ok = p.WordBoundsAt(0, 19)
	if !ok || s != 18 || e != 23 {
		t.Fatalf("wide word bounds = (%d,%d,%v), want (18,23,true)", s, e, ok)
	}
	// Click on trailing "!" (col 24).
	s, e, ok = p.WordBoundsAt(0, 24)
	if !ok || s != 24 || e != 24 {
		t.Fatalf("single punct bounds = (%d,%d,%v), want (24,24,true)", s, e, ok)
	}

	// Out-of-bounds checks.
	if _, _, ok := p.WordBoundsAt(-1, 0); ok {
		t.Fatal("expected false for negative row")
	}
	if _, _, ok := p.WordBoundsAt(0, 40); ok {
		t.Fatal("expected false for col >= width")
	}
	if _, _, ok := p.WordBoundsAt(99, 0); ok {
		t.Fatal("expected false for row >= totalLines")
	}

	// LineBoundsAt: non-empty row 0 ends at col 24 ('!').
	ls, le, lok := p.LineBoundsAt(0)
	if !lok || ls != 0 || le != 24 {
		t.Fatalf("LineBoundsAt(0) = (%d,%d,%v), want (0,24,true)", ls, le, lok)
	}
	// LineBoundsAt: blank in-range row 1 returns (0, width-1, true).
	ls, le, lok = p.LineBoundsAt(1)
	if !lok || ls != 0 || le != 39 {
		t.Fatalf("LineBoundsAt(1) = (%d,%d,%v), want (0,39,true)", ls, le, lok)
	}
	// LineBoundsAt: out-of-range returns false.
	if _, _, lok := p.LineBoundsAt(-1); lok {
		t.Fatal("expected false for LineBoundsAt(-1)")
	}
	if _, _, lok := p.LineBoundsAt(99); lok {
		t.Fatal("expected false for LineBoundsAt(99)")
	}
}

func TestFindRowMatchesAndCountMatches(t *testing.T) {
	p := NewPaneVT(50, 4, 100)
	defer p.Close()

	// Row 0: wide prefix + multiple case-insensitive matches + non-overlapping check ("aaaa" with "aa").
	// "中文 " = 5 cols; "Foo" = 5..7; " bar " = 8..12; "FOO" = 13..15; " fOo" = 17..19.
	p.Write([]byte("中文 Foo bar FOO fOo\r\n"))
	p.Write([]byte("aaaa\r\n"))
	// Push extra lines so earlier rows move into scrollback.
	for i := 0; i < 6; i++ {
		p.Write([]byte(fmt.Sprintf("match foo line %d\r\n", i)))
	}

	if p.ScrollbackLen() == 0 {
		t.Fatal("expected non-empty scrollback")
	}

	// Row 0 is now in scrollback: verify exact cell columns after wide CJK chars.
	m0 := p.FindRowMatches(0, "foo")
	want0 := []SearchMatch{
		{AbsRow: 0, StartCol: 5, EndCol: 7},
		{AbsRow: 0, StartCol: 13, EndCol: 15},
		{AbsRow: 0, StartCol: 17, EndCol: 19},
	}
	if !reflect.DeepEqual(m0, want0) {
		t.Fatalf("FindRowMatches(0, 'foo') = %+v, want %+v", m0, want0)
	}

	// Non-overlapping matches on "aaaa" for "aa".
	m1 := p.FindRowMatches(1, "aa")
	want1 := []SearchMatch{
		{AbsRow: 1, StartCol: 0, EndCol: 1},
		{AbsRow: 1, StartCol: 2, EndCol: 3},
	}
	if !reflect.DeepEqual(m1, want1) {
		t.Fatalf("FindRowMatches(1, 'aa') = %+v, want %+v", m1, want1)
	}

	// Wide query match ("中文" -> cols 0..3).
	mw := p.FindRowMatches(0, "中文")
	if len(mw) != 1 || mw[0].StartCol != 0 || mw[0].EndCol != 3 {
		t.Fatalf("wide query match = %+v, want 0..3", mw)
	}

	// Empty query & out-of-range row.
	if got := p.FindRowMatches(0, ""); len(got) != 0 {
		t.Fatalf("expected nil for empty query, got %+v", got)
	}
	if got := p.FindRowMatches(999, "foo"); len(got) != 0 {
		t.Fatalf("expected nil for out-of-range row, got %+v", got)
	}

	// CountMatches across scrollback + screen: 3 on row 0 + 6 on rows 2..7 = 9.
	if c := p.CountMatches("FOO", 0); c != 9 {
		t.Fatalf("CountMatches('FOO', 0) = %d, want 9", c)
	}
	if c := p.CountMatches("FOO", 5); c != 5 {
		t.Fatalf("CountMatches('FOO', 5) = %d, want 5", c)
	}
	if c := p.CountMatches("", 10); c != 0 {
		t.Fatalf("CountMatches('', 10) = %d, want 0", c)
	}

	// SearchFrom respects exact wide-rune cell columns and SearchMatchIndex reports 1-based index.
	r, col, ok := p.SearchFrom("foo", 0, 0, true, true)
	if !ok || r != 0 || col != 5 {
		t.Fatalf("SearchFrom forward wide row = (%d,%d,%v), want (0,5,true)", r, col, ok)
	}
	r2, col2, ok := p.Search("foo", 0, 5, true)
	if !ok || r2 != 0 || col2 != 13 {
		t.Fatalf("Search next on same row = (%d,%d,%v), want (0,13,true)", r2, col2, ok)
	}
	curIdx, total := p.SearchMatchIndex("foo", 0, 13, 999)
	if curIdx != 2 || total != 9 {
		t.Fatalf("SearchMatchIndex(0,13) = (%d,%d), want (2,9)", curIdx, total)
	}
	rb, colb, ok := p.Search("foo", 0, 13, false)
	if !ok || rb != 0 || colb != 5 {
		t.Fatalf("Search backward on same row = (%d,%d,%v), want (0,5,true)", rb, colb, ok)
	}
}

func TestScanLineLinksGraphemeClusters(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		wantW  int
	}{
		{"vs16", "\u26a0\ufe0f ", 3},
		{"zwj", "\U0001f468\u200d\U0001f469\u200d\U0001f467\u200d\U0001f466 ", 3},
		{"flag", "\U0001f1f5\U0001f1ed ", 3},
		{"keycap", "1\ufe0f\u20e3 ", 3},
		{"mixed", "\u2764\ufe0f\U0001f468\u200d\U0001f469\u200d\U0001f467\u200d\U0001f466\U0001f1f5\U0001f1ed1\ufe0f\u20e3 ", 9},
	}

	const url = "https://example.com/path"
	const ref = "internal/vt/links.go:143"

	for _, tc := range cases {
		t.Run(tc.name+"_url", func(t *testing.T) {
			links := ScanLineLinks(tc.prefix + url)
			if len(links) != 1 {
				t.Fatalf("ScanLineLinks(%q) returned %d links: %+v", tc.prefix+url, len(links), links)
			}
			wantEnd := tc.wantW + len(url) - 1
			if links[0].Kind != LinkURL || links[0].StartCol != tc.wantW || links[0].EndCol != wantEnd {
				t.Errorf("URL link = %+v, want StartCol=%d EndCol=%d", links[0], tc.wantW, wantEnd)
			}
		})
		t.Run(tc.name+"_fileline", func(t *testing.T) {
			links := ScanLineLinks(tc.prefix + ref)
			if len(links) != 1 {
				t.Fatalf("ScanLineLinks(%q) returned %d links: %+v", tc.prefix+ref, len(links), links)
			}
			wantEnd := tc.wantW + len(ref) - 1
			if links[0].Kind != LinkFileLine || links[0].StartCol != tc.wantW || links[0].EndCol != wantEnd {
				t.Errorf("FileLine link = %+v, want StartCol=%d EndCol=%d", links[0], tc.wantW, wantEnd)
			}
		})
	}
}
