package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func makeBenchPreviewGo(n int) *workspace.FilePreview {
	lines := make([]string, n)
	for i := 0; i < n; i++ {
		lines[i] = fmt.Sprintf("\tfunc handleRequest%04d(ctx context.Context, req *Request) (*Response, error) { return process(ctx, req, %d) }", i, i)
	}
	return &workspace.FilePreview{
		RelPath:    "internal/app/sample.go",
		Lines:      lines,
		TotalLines: n,
		SizeBytes:  int64(n * 110),
	}
}

func makeBenchPreviewCJK(n int) *workspace.FilePreview {
	lines := make([]string, n)
	samples := []string{
		"\t// 日本語コメント ❤️ ⚠️ 👨‍👩‍👧 🇵🇭 🇺🇸 1️⃣ #️⃣ 長い行の折り返しテスト用のサンプルテキストです。",
		"const msg = \"東京タワー🗼と大阪城🏯 — 絵文字と漢字が混在する長い文字列のラップ検証 🏳️‍🌈👍🏽\"",
		"\t// café e\u0301 résumé — mixed Latin, 中文测试字符串, 한글 테스트, and keycaps 2️⃣3️⃣4️⃣",
	}
	for i := 0; i < n; i++ {
		lines[i] = fmt.Sprintf("%04d: %s", i+1, samples[i%len(samples)])
	}
	return &workspace.FilePreview{
		RelPath:    "docs/multilingual.md",
		Lines:      lines,
		TotalLines: n,
		SizeBytes:  int64(n * 120),
	}
}

func makeBenchDiffCJK(n int) *workspace.FileDiff {
	lines := make([]workspace.DiffLine, 0, n+4)
	lines = append(lines,
		workspace.DiffLine{Kind: workspace.DiffMeta, Text: "diff --git a/docs/multilingual.md b/docs/multilingual.md"},
		workspace.DiffLine{Kind: workspace.DiffMeta, Text: "--- a/docs/multilingual.md"},
		workspace.DiffLine{Kind: workspace.DiffMeta, Text: "+++ b/docs/multilingual.md"},
		workspace.DiffLine{Kind: workspace.DiffHunkHeader, Text: "@@ -1,20 +1,20 @@ 日本語ヘッダー ❤️ 👨‍👩‍👧"},
	)
	for i := 0; i < n; i++ {
		kind := workspace.DiffContext
		switch i % 3 {
		case 1:
			kind = workspace.DiffDel
		case 2:
			kind = workspace.DiffAdd
		}
		lines = append(lines, workspace.DiffLine{
			Kind:    kind,
			OldLine: i + 1,
			NewLine: i + 1,
			Text:    fmt.Sprintf("\tline %04d: 日本語テスト ❤️ ⚠️ 👨‍👩‍👧 🇵🇭 1️⃣ #️⃣ wrap verification payload", i+1),
		})
	}
	return &workspace.FileDiff{
		Path:  "docs/multilingual.md",
		Hunks: []workspace.DiffHunk{{Header: lines[3].Text, OldStart: 1, OldCount: 20, NewStart: 1, NewCount: 20, LineIdx: 3}},
		Lines: lines,
	}
}

func TestDrawerDetailCache60FramesPreviewAndDiff(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)
	rect := layout.Rect{X: 0, Y: 0, W: 120, H: 36}

	prev := makeBenchPreviewCJK(2000)
	diff := makeBenchDiffCJK(500)
	cache := &DrawerDetailCache{}

	// 60 wrapped frames of an unchanged preview (mirrored wide split mode) + cursor metrics = exactly 1 build.
	vm := sampleFilesVM()
	vm.PanelMode = "split"
	vm.ShowDetail = true
	vm.Preview = prev
	vm.PreviewRev = 1
	vm.PreviewWrap = true
	vm.PreviewCursor = 1
	vm.DetailCache = cache

	var detailW, bodyH int
	for frame := 0; frame < 60; frame++ {
		vm.PreviewScroll = frame
		vm.PreviewCursor = frame + 1
		_, _, _, g := RenderDrawer(sim, rect, pal, vm)
		detailW, bodyH = g.DetailRect.W, g.DetailBodyH
		cache.PreviewCursorMetrics(prev, 1, detailW, bodyH, vm.PreviewCursor, true)
	}
	if st := cache.Stats(); st.PreviewWrapBuilds != 1 || st.PreviewNoWrapScans != 0 {
		t.Fatalf("60 wrapped preview frames: stats = %+v, want PreviewWrapBuilds=1 PreviewNoWrapScans=0", st)
	}

	// Switch to no-wrap: 60 frames + cursor metrics = exactly 1 scan (and 0 new wrap builds).
	vm.PreviewWrap = false
	for frame := 0; frame < 60; frame++ {
		vm.PreviewScroll = frame
		vm.PreviewColScroll = frame % 5
		_, _, _, g := RenderDrawer(sim, rect, pal, vm)
		cache.PreviewCursorMetrics(prev, 1, g.DetailRect.W, g.DetailBodyH, frame+1, false)
	}
	if st := cache.Stats(); st.PreviewWrapBuilds != 1 || st.PreviewNoWrapScans != 1 {
		t.Fatalf("60 no-wrap preview frames: stats = %+v, want PreviewWrapBuilds=1 PreviewNoWrapScans=1", st)
	}

	// Switch to Changes tab (diff): 60 wrapped frames + cursor metrics = exactly 1 build.
	vmDiff := sampleChangesVM()
	vmDiff.PanelMode = "split"
	vmDiff.ShowDetail = true
	vmDiff.Diff = diff
	vmDiff.DiffRev = 1
	vmDiff.PreviewWrap = true
	vmDiff.DiffCursor = 0
	vmDiff.DetailCache = cache

	for frame := 0; frame < 60; frame++ {
		vmDiff.DiffScroll = frame
		vmDiff.DiffCursor = frame
		_, _, _, g := RenderDrawer(sim, rect, pal, vmDiff)
		cache.DiffCursorMetrics(diff, 1, g.DetailRect.W, g.DetailBodyH, vmDiff.DiffCursor, true)
	}
	if st := cache.Stats(); st.DiffWrapBuilds != 1 || st.DiffNoWrapScans != 0 {
		t.Fatalf("60 wrapped diff frames: stats = %+v, want DiffWrapBuilds=1 DiffNoWrapScans=0", st)
	}

	// Diff no-wrap: 60 frames + cursor metrics = exactly 1 scan.
	vmDiff.PreviewWrap = false
	for frame := 0; frame < 60; frame++ {
		vmDiff.DiffScroll = frame
		vmDiff.DiffColScroll = frame % 5
		_, _, _, g := RenderDrawer(sim, rect, pal, vmDiff)
		cache.DiffCursorMetrics(diff, 1, g.DetailRect.W, g.DetailBodyH, frame, false)
	}
	if st := cache.Stats(); st.DiffWrapBuilds != 1 || st.DiffNoWrapScans != 1 {
		t.Fatalf("60 no-wrap diff frames: stats = %+v, want DiffWrapBuilds=1 DiffNoWrapScans=1", st)
	}
}

func TestDrawerDetailCacheInvalidation(t *testing.T) {
	cache := &DrawerDetailCache{}
	prev := makeBenchPreviewGo(200)
	vm := DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     prev,
		PreviewRev:  1,
		PreviewWrap: true,
		DetailCache: cache,
	}

	// Frame 1 populates wrapped cache.
	_ = prepareDetailState(vm, 60, 20)
	if st := cache.Stats(); st.PreviewWrapBuilds != 1 {
		t.Fatalf("initial build: got %d, want 1", st.PreviewWrapBuilds)
	}

	// Vertical resize while still overflowing (200 > 25, scrollbar stays on): cache hit (0 rebuilds).
	_ = prepareDetailState(vm, 60, 25)
	if st := cache.Stats(); st.PreviewWrapBuilds != 1 {
		t.Fatalf("vertical resize keeping scrollbar: got %d, want 1", st.PreviewWrapBuilds)
	}

	// Horizontal resize (60 -> 48): must rebuild.
	_ = prepareDetailState(vm, 48, 25)
	if st := cache.Stats(); st.PreviewWrapBuilds != 2 {
		t.Fatalf("horizontal resize: got %d, want 2", st.PreviewWrapBuilds)
	}

	// Revision bump (reload): must rebuild even with same pointer.
	vm.PreviewRev = 2
	_ = prepareDetailState(vm, 48, 25)
	if st := cache.Stats(); st.PreviewWrapBuilds != 3 {
		t.Fatalf("reload rev bump: got %d, want 3", st.PreviewWrapBuilds)
	}

	// New pointer with same rev: must rebuild.
	vm.Preview = makeBenchPreviewGo(200)
	_ = prepareDetailState(vm, 48, 25)
	if st := cache.Stats(); st.PreviewWrapBuilds != 4 {
		t.Fatalf("new preview pointer: got %d, want 4", st.PreviewWrapBuilds)
	}

	// Toggle wrap off: scans once, releases wrapped slice, and survives horizontal resize without rescanning.
	vm.PreviewWrap = false
	_ = prepareDetailState(vm, 48, 25)
	if cache.preview.vis != nil {
		t.Fatal("expected wrapped vis slice to be released when wrap toggled off")
	}
	_ = prepareDetailState(vm, 72, 25)
	_ = prepareDetailState(vm, 30, 12)
	if st := cache.Stats(); st.PreviewNoWrapScans != 1 {
		t.Fatalf("no-wrap resizes should not rescan: got %d, want 1", st.PreviewNoWrapScans)
	}

	// Clear preview (nil): invalidates entry.
	vm.Preview = nil
	_ = prepareDetailState(vm, 48, 25)
	if cache.preview.valid {
		t.Fatal("expected nil preview to invalidate cached entry")
	}

	// Vertical resize crossing scrollbar threshold on short file with long lines.
	shortLong := &workspace.FilePreview{
		RelPath: "short.txt",
		Lines: []string{
			strings.Repeat("あ", 40),
			strings.Repeat("b", 80),
			"short",
		},
		TotalLines: 3,
	}
	vmShort := DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     shortLong,
		PreviewRev:  1,
		PreviewWrap: true,
		DetailCache: cache,
	}
	// At bodyH=30 everything fits without scrollbar; shrinking to bodyH=4 crosses scrollbar threshold.
	dsTall := prepareDetailState(vmShort, 30, 30)
	dsShort := prepareDetailState(vmShort, 30, 4)
	dsShortUncached := prepareDetailState(DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     shortLong,
		PreviewWrap: true,
	}, 30, 4)
	if !reflect.DeepEqual(dsShort, dsShortUncached) {
		t.Fatalf("scrollbar threshold crossing mismatch:\ncached:   %+v\nuncached: %+v", dsShort, dsShortUncached)
	}
	if dsTall.textAvail == dsShort.textAvail {
		t.Fatalf("expected scrollbar threshold crossing to narrow textAvail: tall=%d short=%d", dsTall.textAvail, dsShort.textAvail)
	}
}

func TestDrawerDetailCacheGraphemeParity(t *testing.T) {
	prev := &workspace.FilePreview{
		RelPath: "graphemes.txt",
		Lines: []string{
			"",
			"\tplain ASCII line with tabs\tand spaces for word wrap checking across widths",
			"日本語テスト文字列 — 全角文字の折り返しと幅計算を確認する長い行",
			"VS16 emoji: ❤️ ⚠️ ☀️ ✂️ repeated ❤️ ⚠️ ☀️ ✂️ for wrapping boundary checks",
			"ZWJ sequences: 👨‍👩‍👧 🏳️‍🌈 👩‍💻 repeated 👨‍👩‍👧 🏳️‍🌈 👩‍💻 across narrow columns",
			"Regional flags: 🇵🇭 🇺🇸 🇯🇵 🇬🇧 and keycaps: 1️⃣ 2️⃣ #️⃣ *️⃣ and combining e\u0301",
		},
		TotalLines: 6,
	}
	diffMixed := &workspace.FileDiff{
		Path: "graphemes.txt",
		Lines: []workspace.DiffLine{
			{Kind: workspace.DiffMeta, Text: "diff --git a/graphemes.txt b/graphemes.txt"},
			{Kind: workspace.DiffHunkHeader, Text: "@@ -1,6 +1,6 @@ 日本語 ❤️ 👨‍👩‍👧 🇵🇭 1️⃣"},
			{Kind: workspace.DiffContext, OldLine: 1, NewLine: 1, Text: ""},
			{Kind: workspace.DiffDel, OldLine: 2, Text: "\told 日本語 ❤️ 👨‍👩‍👧 🇵🇭 1️⃣ #️⃣ long line for wrap & overflow check"},
			{Kind: workspace.DiffAdd, NewLine: 2, Text: "\tnew ⚠️ 🏳️‍🌈 🇺🇸 2️⃣ e\u0301 another long line for wrap & overflow check"},
		},
	}
	diffHeadersOnly := &workspace.FileDiff{
		Path: "headers.txt",
		Lines: []workspace.DiffLine{
			{Kind: workspace.DiffMeta, Text: "diff --git a/very/long/path/with/日本語/❤️/file.txt b/very/long/path/with/日本語/❤️/file.txt"},
			{Kind: workspace.DiffHunkHeader, Text: "@@ -1,0 +1,0 @@ header only"},
		},
	}

	widths := []int{12, 24, 40, 64}
	heights := []int{2, 4, 8, 30}
	wraps := []bool{false, true}

	cache := &DrawerDetailCache{}
	for _, wrap := range wraps {
		for _, w := range widths {
			for _, h := range heights {
				vmCached := DrawerViewModel{
					Tab:              DrawerTabFiles,
					Preview:          prev,
					PreviewRev:       1,
					PreviewWrap:      wrap,
					PreviewScroll:    1,
					PreviewColScroll: 3,
					DetailCache:      cache,
				}
				vmUncached := vmCached
				vmUncached.DetailCache = nil

				got := prepareDetailState(vmCached, w, h)
				want := prepareDetailState(vmUncached, w, h)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("preview prepareDetailState mismatch (wrap=%v w=%d h=%d):\ngot:  %+v\nwant: %+v", wrap, w, h, got, want)
				}
				for cur := 1; cur <= len(prev.Lines); cur++ {
					cr1, tr1, br1, mc1 := cache.PreviewCursorMetrics(prev, 1, w, h, cur, wrap)
					cr2, tr2, br2, mc2 := PreviewCursorMetrics(prev.Lines, prev.TotalLines, w, h, cur, wrap)
					if cr1 != cr2 || tr1 != tr2 || br1 != br2 || mc1 != mc2 {
						t.Fatalf("PreviewCursorMetrics mismatch (wrap=%v w=%d h=%d cur=%d): got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
							wrap, w, h, cur, cr1, tr1, br1, mc1, cr2, tr2, br2, mc2)
					}
				}

				for idx, d := range []*workspace.FileDiff{diffMixed, diffHeadersOnly} {
					vmDiffCached := DrawerViewModel{
						Tab:           DrawerTabChanges,
						Diff:          d,
						DiffRev:       uint64(idx + 1),
						PreviewWrap:   wrap,
						DiffScroll:    1,
						DiffColScroll: 2,
						DetailCache:   cache,
					}
					vmDiffUncached := vmDiffCached
					vmDiffUncached.DetailCache = nil

					gotD := prepareDetailState(vmDiffCached, w, h)
					wantD := prepareDetailState(vmDiffUncached, w, h)
					if !reflect.DeepEqual(gotD, wantD) {
						t.Fatalf("diff[%d] prepareDetailState mismatch (wrap=%v w=%d h=%d):\ngot:  %+v\nwant: %+v", idx, wrap, w, h, gotD, wantD)
					}
					for cur := 0; cur < len(d.Lines); cur++ {
						cr1, tr1, br1, mc1 := cache.DiffCursorMetrics(d, uint64(idx+1), w, h, cur, wrap)
						cr2, tr2, br2, mc2 := DiffCursorMetrics(d.Lines, w, h, cur, wrap)
						if cr1 != cr2 || tr1 != tr2 || br1 != br2 || mc1 != mc2 {
							t.Fatalf("DiffCursorMetrics[%d] mismatch (wrap=%v w=%d h=%d cur=%d): got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
								idx, wrap, w, h, cur, cr1, tr1, br1, mc1, cr2, tr2, br2, mc2)
						}
					}
				}
			}
		}
	}
}

func TestDrawerDetailCacheViaFullRender(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(140, 40)

	st := state.NewAppState()
	st.Drawer.Open = true
	st.Drawer.PanelMode = "split"
	st.Drawer.ShowDetail = true
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.Width = 70
	st.Drawer.PreviewWrap = true
	st.Drawer.PreviewWrapSet = true
	st.Drawer.PreviewGen = 1
	st.Drawer.Preview = makeBenchPreviewCJK(200)
	st.Drawer.DiffGen = 1
	st.Drawer.Diff = makeBenchDiffCJK(100)

	cfg := config.Default()
	pal := config.PaletteByName("catppuccin")
	km, _ := config.BuildKeymap(cfg.Keys)
	now := time.Now()

	for i := 0; i < 60; i++ {
		st.Drawer.PreviewScroll = i
		Render(sim, st, nil, cfg, pal, km, now)
	}
	cache := DrawerDetailCacheFor(&st.Drawer)
	if stStats := cache.Stats(); stStats.PreviewWrapBuilds != 1 {
		t.Fatalf("60 full Render frames (preview): PreviewWrapBuilds = %d, want 1", stStats.PreviewWrapBuilds)
	}

	st.Drawer.Tab = int(DrawerTabChanges)
	for i := 0; i < 60; i++ {
		st.Drawer.DiffScroll = i
		Render(sim, st, nil, cfg, pal, km, now)
	}
	if stStats := cache.Stats(); stStats.PreviewWrapBuilds != 1 || stStats.DiffWrapBuilds != 1 {
		t.Fatalf("60 full Render frames (diff): stats = %+v, want PreviewWrapBuilds=1 DiffWrapBuilds=1", stStats)
	}
}

func BenchmarkDrawerDetailPreview60FramesGo(b *testing.B) {
	prev := makeBenchPreviewGo(2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache := &DrawerDetailCache{}
		vm := DrawerViewModel{
			Tab:         DrawerTabFiles,
			Preview:     prev,
			PreviewRev:  1,
			PreviewWrap: true,
			DetailCache: cache,
		}
		for f := 0; f < 60; f++ {
			vm.PreviewScroll = f
			_ = prepareDetailState(vm, 64, 32)
		}
		if builds := cache.Stats().PreviewWrapBuilds; builds != 1 {
			b.Fatalf("expected 1 wrap build across 60 frames, got %d", builds)
		}
	}
}

func BenchmarkDrawerDetailPreview60FramesCJK(b *testing.B) {
	prev := makeBenchPreviewCJK(2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache := &DrawerDetailCache{}
		vm := DrawerViewModel{
			Tab:         DrawerTabFiles,
			Preview:     prev,
			PreviewRev:  1,
			PreviewWrap: true,
			DetailCache: cache,
		}
		for f := 0; f < 60; f++ {
			vm.PreviewScroll = f
			_ = prepareDetailState(vm, 64, 32)
		}
		if builds := cache.Stats().PreviewWrapBuilds; builds != 1 {
			b.Fatalf("expected 1 wrap build across 60 frames, got %d", builds)
		}
	}
}

func BenchmarkDrawerDetailPreview60FramesNoWrap(b *testing.B) {
	prev := makeBenchPreviewGo(2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache := &DrawerDetailCache{}
		vm := DrawerViewModel{
			Tab:         DrawerTabFiles,
			Preview:     prev,
			PreviewRev:  1,
			PreviewWrap: false,
			DetailCache: cache,
		}
		for f := 0; f < 60; f++ {
			vm.PreviewScroll = f
			_ = prepareDetailState(vm, 64, 32)
		}
		if scans := cache.Stats().PreviewNoWrapScans; scans != 1 {
			b.Fatalf("expected 1 no-wrap scan across 60 frames, got %d", scans)
		}
	}
}

func BenchmarkDrawerDetailPreviewPerFrameWarmGo(b *testing.B) {
	prev := makeBenchPreviewGo(2000)
	cache := &DrawerDetailCache{}
	vm := DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     prev,
		PreviewRev:  1,
		PreviewWrap: true,
		DetailCache: cache,
	}
	_ = prepareDetailState(vm, 64, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm.PreviewScroll = i & 63
		_ = prepareDetailState(vm, 64, 32)
	}
	if builds := cache.Stats().PreviewWrapBuilds; builds != 1 {
		b.Fatalf("warm cache rebuilt: got %d builds, want 1", builds)
	}
}

func BenchmarkDrawerDetailPreviewPerFrameWarmCJK(b *testing.B) {
	prev := makeBenchPreviewCJK(2000)
	cache := &DrawerDetailCache{}
	vm := DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     prev,
		PreviewRev:  1,
		PreviewWrap: true,
		DetailCache: cache,
	}
	_ = prepareDetailState(vm, 64, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm.PreviewScroll = i & 63
		_ = prepareDetailState(vm, 64, 32)
	}
	if builds := cache.Stats().PreviewWrapBuilds; builds != 1 {
		b.Fatalf("warm cache rebuilt: got %d builds, want 1", builds)
	}
}

func BenchmarkDrawerDetailPreviewPerFrameWarmNoWrap(b *testing.B) {
	prev := makeBenchPreviewGo(2000)
	cache := &DrawerDetailCache{}
	vm := DrawerViewModel{
		Tab:         DrawerTabFiles,
		Preview:     prev,
		PreviewRev:  1,
		PreviewWrap: false,
		DetailCache: cache,
	}
	_ = prepareDetailState(vm, 64, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm.PreviewScroll = i & 63
		_ = prepareDetailState(vm, 64, 32)
	}
	if scans := cache.Stats().PreviewNoWrapScans; scans != 1 {
		b.Fatalf("warm no-wrap cache rescanned: got %d scans, want 1", scans)
	}
}

func BenchmarkDrawerDetailDiffPerFrameWarmCJK(b *testing.B) {
	diff := makeBenchDiffCJK(2000)
	cache := &DrawerDetailCache{}
	vm := DrawerViewModel{
		Tab:         DrawerTabChanges,
		Diff:        diff,
		DiffRev:     1,
		PreviewWrap: true,
		DetailCache: cache,
	}
	_ = prepareDetailState(vm, 64, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm.DiffScroll = i & 63
		_ = prepareDetailState(vm, 64, 32)
	}
	if builds := cache.Stats().DiffWrapBuilds; builds != 1 {
		b.Fatalf("warm diff cache rebuilt: got %d builds, want 1", builds)
	}
}
