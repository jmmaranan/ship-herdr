package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func newDrawerSimScreen(t *testing.T, w, h int) tcell.SimulationScreen {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	t.Cleanup(sim.Fini)
	sim.SetSize(w, h)
	return sim
}

func assertButtonsValid(t *testing.T, geom DrawerGeometry) {
	t.Helper()
	b := geom.Rect
	for i, btn := range geom.Buttons {
		if btn.Rect.Empty() {
			t.Fatalf("button %q has empty rect: %+v", btn.ID, btn.Rect)
		}
		if btn.Rect.X < b.X || btn.Rect.Y < b.Y ||
			btn.Rect.X+btn.Rect.W > b.X+b.W || btn.Rect.Y+btn.Rect.H > b.Y+b.H {
			t.Fatalf("button %q rect %+v escapes drawer bounds %+v", btn.ID, btn.Rect, b)
		}
		resizeMinY := geom.ResizeMinY
		if resizeMinY < b.Y {
			resizeMinY = b.Y
		}
		if geom.ResizeX >= 0 && btn.Rect.Y >= resizeMinY && btn.Rect.Y != geom.SplitHeaderY && btn.Rect.X <= geom.ResizeX {
			t.Fatalf("button %q rect %+v overlaps desktop resize border at x=%d", btn.ID, btn.Rect, geom.ResizeX)
		}
		for j := i + 1; j < len(geom.Buttons); j++ {
			other := geom.Buttons[j]
			if rectsOverlap(btn.Rect, other.Rect) {
				t.Fatalf("buttons %q (%+v) and %q (%+v) overlap", btn.ID, btn.Rect, other.ID, other.Rect)
			}
		}
	}
}

func findButton(geom DrawerGeometry, id string) (ModalButtonHit, bool) {
	for _, b := range geom.Buttons {
		if b.ID == id {
			return b, true
		}
	}
	return ModalButtonHit{}, false
}

func sampleFilesVM() DrawerViewModel {
	return DrawerViewModel{
		Tab:           DrawerTabFiles,
		Focus:         DrawerFocusList,
		WorkspaceName: "ship-herdr",
		RootDir:       "/srv/ship-herdr",
		IncludeHidden: true,
		TreeEntries: []workspace.TreeEntry{
			{Name: "internal", RelPath: "internal", Depth: 0, IsDir: true, Expanded: true, GitStatus: "M"},
			{Name: "ui", RelPath: "internal/ui", Depth: 1, IsDir: true, Expanded: true, GitStatus: "A"},
			{Name: "drawer.go", RelPath: "internal/ui/drawer.go", Depth: 2, IsDir: false, GitStatus: "A"},
			{Name: "README.md", RelPath: "README.md", Depth: 0, IsDir: false, GitStatus: "M"},
			{Name: "notes.txt", RelPath: "notes.txt", Depth: 0, IsDir: false, GitStatus: "?"},
		},
		FileSelected: 2,
		Preview: &workspace.FilePreview{
			RelPath:    "internal/ui/drawer.go",
			SizeBytes:  2048,
			TotalLines: 4,
			Truncated:  true,
			Lines: []string{
				"package ui",
				"// RenderDrawer renders the drawer",
				`func hello() string { return "ok" }`,
				"const n = 42",
			},
		},
		PreviewCursor: 3,
		Repo: workspace.GitRepoInfo{
			IsRepo: true,
			Branch: "main",
			Files: []workspace.ChangedFile{
				{Path: "internal/ui/drawer.go", IndexStatus: "A", Staged: true, Additions: 120},
				{Path: "README.md", WorktreeStatus: "M", Unstaged: true, Additions: 5, Deletions: 2},
			},
		},
	}
}

func sampleChangesVM() DrawerViewModel {
	return DrawerViewModel{
		Tab:   DrawerTabChanges,
		Focus: DrawerFocusDetail,
		Repo: workspace.GitRepoInfo{
			IsRepo:  true,
			Root:    "/srv/ship-herdr",
			Branch:  "feat/drawers",
			HeadOID: "abcdef1234567890",
			Ahead:   2,
			Behind:  1,
			Files: []workspace.ChangedFile{
				{Path: "internal/ui/drawer.go", IndexStatus: "M", WorktreeStatus: "M", Staged: true, Unstaged: true, Additions: 14, Deletions: 3},
				{Path: "new.go", OrigPath: "old.go", IndexStatus: "R", Staged: true, Additions: 4, Deletions: 1},
				{Path: "logo.png", WorktreeStatus: "M", Unstaged: true, Binary: true},
				{Path: "scratch.txt", WorktreeStatus: "?", Untracked: true, Unstaged: true},
			},
		},
		ChangeSelected: 0,
		ShowStaged:     false,
		Diff: &workspace.FileDiff{
			Path:   "internal/ui/drawer.go",
			Staged: false,
			Hunks: []workspace.DiffHunk{
				{Header: "@@ -10,3 +10,4 @@ func RenderDrawer() {", OldStart: 10, OldCount: 3, NewStart: 10, NewCount: 4, LineIdx: 2},
			},
			Lines: []workspace.DiffLine{
				{Kind: workspace.DiffMeta, Text: "diff --git a/internal/ui/drawer.go b/internal/ui/drawer.go"},
				{Kind: workspace.DiffMeta, Text: "--- a/internal/ui/drawer.go"},
				{Kind: workspace.DiffHunkHeader, Text: "@@ -10,3 +10,4 @@ func RenderDrawer() {"},
				{Kind: workspace.DiffContext, OldLine: 10, NewLine: 10, Text: "ctx := 1"},
				{Kind: workspace.DiffDel, OldLine: 11, NewLine: 0, Text: "oldLine()"},
				{Kind: workspace.DiffAdd, OldLine: 0, NewLine: 11, Text: "newLineA()"},
				{Kind: workspace.DiffAdd, OldLine: 0, NewLine: 12, Text: "newLineB()"},
			},
		},
		DiffCursor: 5,
	}
}

func TestFormatByteSize(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{-5, "0 B"},
		{0, "0 B"},
		{512, "512 B"},
		{1536, "1.5 KB"},
		{2 * 1024 * 1024, "2.0 MB"},
		{3 * 1024 * 1024 * 1024, "3.0 GB"},
	}
	for _, tc := range tests {
		if got := FormatByteSize(tc.in); got != tc.want {
			t.Errorf("FormatByteSize(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDrawerIconsAreSingleCell(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	names := []string{"a.go", "a.rs", "a.ts", "a.py", "a.md", "a.json", "a.sh", "plain"}
	for _, n := range names {
		r, _ := fileEntryIcon(n, pal)
		if w := runewidth.RuneWidth(r); w != 1 {
			t.Errorf("icon %q for %s has width %d, want 1", r, n, w)
		}
	}
	for _, r := range []rune{'⊞', '▾', '▸', '●', '○', '◐', '·'} {
		if w := runewidth.RuneWidth(r); w != 1 {
			t.Errorf("symbol %q has width %d, want 1", r, w)
		}
	}
}

func TestDrawerDesktopStackedFilesAndFilter(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	sim := newDrawerSimScreen(t, 48, 34)
	rect := layout.Rect{X: 0, Y: 0, W: 48, H: 34}

	vm := sampleFilesVM()
	vm.Focus = DrawerFocusFilter
	vm.Filter = "drawer"

	curX, curY, curVis, geom := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, geom)

	if geom.ResizeX != 0 {
		t.Fatalf("expected ResizeX=0 on desktop, got %d", geom.ResizeX)
	}
	if geom.ListRect.Empty() || geom.DetailRect.Empty() {
		t.Fatalf("expected stacked ListRect and DetailRect on 48x34, got list=%+v detail=%+v", geom.ListRect, geom.DetailRect)
	}
	if geom.DetailRect.Y <= geom.ListRect.Y+geom.ListRect.H {
		t.Fatalf("expected DetailRect below ListRect with divider, got list=%+v detail=%+v", geom.ListRect, geom.DetailRect)
	}
	if !curVis || curY != 1 || curX <= 0 || curX >= rect.W {
		t.Fatalf("expected visible filter cursor on row 1, got (%d,%d,vis=%v)", curX, curY, curVis)
	}

	for _, id := range []string{"tab:files", "tab:changes", "refresh", "close", "filter", "hidden", "ref", "edit"} {
		if _, ok := findButton(geom, id); !ok {
			t.Errorf("expected button %q in desktop stacked files drawer, got %+v", id, geom.Buttons)
		}
	}
	if len(geom.ListRows) != len(vm.TreeEntries) {
		t.Fatalf("expected %d ListRows, got %d", len(vm.TreeEntries), len(geom.ListRows))
	}
	if len(geom.DetailRows) != len(vm.Preview.Lines) {
		t.Fatalf("expected %d DetailRows, got %d", len(vm.Preview.Lines), len(geom.DetailRows))
	}
	for i, dr := range geom.DetailRows {
		if dr.Index != i {
			t.Fatalf("DetailRows[%d].Index = %d, want %d", i, dr.Index, i)
		}
	}

	txt := screenText(sim)
	for _, want := range []string{"Files", "Changes (2)", "/ drawer", ".dot", "drawer.go", "2.0 KB", "[trunc]", "package ui", "const n = 42"} {
		if !strings.Contains(txt, want) {
			t.Errorf("rendered stacked files drawer missing %q\n%s", want, txt)
		}
	}
	for _, legacy := range []string{"[Files]", "[Changes (2)]", "[.dot]", "[✕]", "[Edit]", "[@Ref]"} {
		if strings.Contains(txt, legacy) {
			t.Errorf("expected bracket-free Option D soft chips, still found %q\n%s", legacy, txt)
		}
	}

	// When Preview is nil on docked desktop, ListRect should use full body height and DetailRect is empty.
	vmNoPrev := sampleFilesVM()
	vmNoPrev.Preview = nil
	_, _, _, geomNoPrev := RenderDrawer(sim, rect, pal, vmNoPrev)
	assertButtonsValid(t, geomNoPrev)
	if !geomNoPrev.DetailRect.Empty() {
		t.Fatalf("expected empty DetailRect when Preview==nil on docked desktop, got %+v", geomNoPrev.DetailRect)
	}
	if geomNoPrev.ListRect.H != rect.H-3 {
		t.Fatalf("expected full body ListRect height %d, got %d", rect.H-3, geomNoPrev.ListRect.H)
	}
}

func TestDrawerDesktopWideSideBySideAndBinaryPreview(t *testing.T) {
	pal := config.PaletteByName("tokyo_night")
	sim := newDrawerSimScreen(t, 90, 34)
	rect := layout.Rect{X: 0, Y: 0, W: 90, H: 34}

	vm := sampleFilesVM()
	vm.Preview = &workspace.FilePreview{
		RelPath:   "assets/icon.png",
		Binary:    true,
		SizeBytes: 8192,
	}

	_, _, curVis, geom := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, geom)

	if curVis {
		t.Fatal("expected cursor hidden when Focus != DrawerFocusFilter")
	}
	if geom.ResizeX != 0 {
		t.Fatalf("expected ResizeX=0 on desktop wide, got %d", geom.ResizeX)
	}
	if geom.ListRect.Empty() || geom.DetailRect.Empty() {
		t.Fatalf("expected side-by-side rects on 90x34, got list=%+v detail=%+v", geom.ListRect, geom.DetailRect)
	}
	if geom.ListRect.Y != geom.DetailRect.Y || geom.DetailRect.X <= geom.ListRect.X+geom.ListRect.W {
		t.Fatalf("expected DetailRect to the right of ListRect, got list=%+v detail=%+v", geom.ListRect, geom.DetailRect)
	}
	if geom.ListRect.W < 26 {
		t.Fatalf("expected ListRect.W >= 26, got %d", geom.ListRect.W)
	}

	txt := screenText(sim)
	for _, want := range []string{"Binary file (8.0 KB)", "icon.png", "8.0 KB", "ship-herdr"} {
		if !strings.Contains(txt, want) {
			t.Errorf("wide binary preview missing %q\n%s", want, txt)
		}
	}
}

func TestDrawerMobileListAndDetailWithBack(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	sim := newDrawerSimScreen(t, 44, 28)
	rect := layout.Rect{X: 0, Y: 0, W: 44, H: 28}

	// Mobile list view (ShowDetail=false).
	vmList := sampleFilesVM()
	vmList.Mobile = true
	vmList.ShowDetail = false
	_, _, _, geomList := RenderDrawer(sim, rect, pal, vmList)
	assertButtonsValid(t, geomList)

	if geomList.ResizeX != -1 {
		t.Fatalf("expected ResizeX=-1 on mobile, got %d", geomList.ResizeX)
	}
	if geomList.ListRect.Empty() || !geomList.DetailRect.Empty() {
		t.Fatalf("expected list-only mobile view, got list=%+v detail=%+v", geomList.ListRect, geomList.DetailRect)
	}
	if _, ok := findButton(geomList, "back"); ok {
		t.Fatal("did not expect back button in mobile list view")
	}

	// Mobile detail view (ShowDetail=true) on Files tab.
	vmDetail := sampleFilesVM()
	vmDetail.Mobile = true
	vmDetail.ShowDetail = true
	_, _, _, geomDetail := RenderDrawer(sim, rect, pal, vmDetail)
	assertButtonsValid(t, geomDetail)

	if !geomDetail.ListRect.Empty() || geomDetail.DetailRect.Empty() {
		t.Fatalf("expected detail-only mobile view, got list=%+v detail=%+v", geomDetail.ListRect, geomDetail.DetailRect)
	}
	if _, ok := findButton(geomDetail, "back"); !ok {
		t.Fatalf("expected [← Back] button in mobile files detail view, got %+v", geomDetail.Buttons)
	}
	if _, ok := findButton(geomDetail, "ref"); !ok {
		t.Fatal("expected @Ref button in mobile files detail view")
	}

	// Mobile detail view (ShowDetail=true) on Changes tab (44 cols fits back + stage/unstage + hunks + ref + edit).
	vmDiffMobile := sampleChangesVM()
	vmDiffMobile.Mobile = true
	vmDiffMobile.ShowDetail = true
	vmDiffMobile.ShowStaged = true
	vmDiffMobile.Diff.Staged = true
	_, _, _, geomDiffMobile := RenderDrawer(sim, rect, pal, vmDiffMobile)
	assertButtonsValid(t, geomDiffMobile)

	for _, id := range []string{"back", "unstage", "hunk:prev", "hunk:next", "ref", "edit"} {
		if _, ok := findButton(geomDiffMobile, id); !ok {
			t.Errorf("expected button %q in 44-col mobile diff detail, got %+v", id, geomDiffMobile.Buttons)
		}
	}
}

func TestDrawerChangesTabDiffAndNonRepo(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	sim := newDrawerSimScreen(t, 90, 34)
	rect := layout.Rect{X: 0, Y: 0, W: 90, H: 34}

	vm := sampleChangesVM()
	_, _, _, geom := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, geom)

	for _, id := range []string{"tab:files", "tab:changes", "refresh", "close", "diff:unstaged", "diff:staged", "stage", "hunk:prev", "hunk:next", "ref", "edit"} {
		if _, ok := findButton(geom, id); !ok {
			t.Errorf("expected button %q in wide Changes tab, got %+v", id, geom.Buttons)
		}
	}
	if len(geom.ListRows) != len(vm.Repo.Files) {
		t.Fatalf("expected %d change ListRows, got %d", len(vm.Repo.Files), len(geom.ListRows))
	}
	if len(geom.DetailRows) != len(vm.Diff.Lines) {
		t.Fatalf("expected %d diff DetailRows, got %d", len(vm.Diff.Lines), len(geom.DetailRows))
	}

	txt := screenText(sim)
	for _, want := range []string{
		"Changes (4)",
		"feat/drawers",
		"+2",
		"-1",
		"Unstaged",
		"Staged",
		"+14",
		"-3",
		"old.go → new.go",
		"bin",
		"@@ -10,3 +10,4 @@",
		"-oldLine()",
		"+newLineA()",
		"+newLineB()",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("Changes tab render missing %q\n%s", want, txt)
		}
	}
	// Verify Option D hotkey-accented Stage chip: 'S' uses pal.Green bold on pal.Surface0, 't' uses pal.Text on pal.Surface0.
	if stgBtn, ok := findButton(geom, "stage"); ok {
		_, _, sStyle, _ := sim.GetContent(stgBtn.Rect.X+1, stgBtn.Rect.Y)
		sFg, sBg, _ := sStyle.Decompose()
		_, _, tStyle, _ := sim.GetContent(stgBtn.Rect.X+2, stgBtn.Rect.Y)
		tFg, tBg, _ := tStyle.Decompose()
		if sBg != pal.Surface0 || tBg != pal.Surface0 || sFg != pal.Green || tFg != pal.Text {
			t.Fatalf("Stage hotkey chip mismatch: 'S'=(fg:%v bg:%v) 't'=(fg:%v bg:%v), want S=Green/Surface0 t=Text/Surface0", sFg, sBg, tFg, tBg)
		}
	}

	// Verify green foreground on DiffAdd line and red foreground on DiffDel line.
	cells, w, _ := sim.GetContents()
	var addRowY, delRowY int
	for _, dr := range geom.DetailRows {
		switch dr.Index {
		case 4:
			delRowY = dr.Rect.Y
		case 5:
			addRowY = dr.Rect.Y
		}
	}
	foundGreenAdd := false
	for x := geom.DetailRect.X; x < geom.DetailRect.X+geom.DetailRect.W; x++ {
		c := cells[addRowY*w+x]
		if len(c.Runes) > 0 && c.Runes[0] == '+' {
			fg, _, _ := c.Style.Decompose()
			if fg == pal.Green {
				foundGreenAdd = true
			}
		}
	}
	if !foundGreenAdd {
		t.Error("expected '+' on DiffAdd row to be rendered in pal.Green")
	}

	foundRedDel := false
	for x := geom.DetailRect.X; x < geom.DetailRect.X+geom.DetailRect.W; x++ {
		c := cells[delRowY*w+x]
		if len(c.Runes) > 0 && c.Runes[0] == '-' {
			fg, _, _ := c.Style.Decompose()
			if fg == pal.Red {
				foundRedDel = true
			}
		}
	}
	if !foundRedDel {
		t.Error("expected '-' on DiffDel row to be rendered in pal.Red")
	}

	// Non-repo state: shows "Not a git repo" and hides staged/unstaged toggle chips.
	vmNonRepo := DrawerViewModel{
		Tab:  DrawerTabChanges,
		Repo: workspace.GitRepoInfo{IsRepo: false},
	}
	sim.Clear()
	_, _, _, geomNonRepo := RenderDrawer(sim, rect, pal, vmNonRepo)
	sim.Show()
	assertButtonsValid(t, geomNonRepo)
	if _, ok := findButton(geomNonRepo, "diff:staged"); ok {
		t.Fatal("did not expect diff:staged chip when Repo.IsRepo == false")
	}
	if _, ok := findButton(geomNonRepo, "diff:unstaged"); ok {
		t.Fatal("did not expect diff:unstaged chip when Repo.IsRepo == false")
	}
	if !strings.Contains(screenText(sim), "Not a git repo") {
		t.Errorf("expected 'Not a git repo' notice, got:\n%s", screenText(sim))
	}
}

func TestDrawerTinyAndNarrowBoundsNoPanic(t *testing.T) {
	pal := config.PaletteByName("catppuccin")
	sizes := [][2]int{
		{36, 20},
		{20, 8},
		{12, 5},
		{4, 2},
		{1, 1},
		{0, 0},
	}

	vms := []DrawerViewModel{
		sampleFilesVM(),
		sampleChangesVM(),
		func() DrawerViewModel {
			v := sampleFilesVM()
			v.Mobile = true
			v.ShowDetail = true
			v.Focus = DrawerFocusFilter
			v.Filter = "very/long/filter/query/path"
			return v
		}(),
		func() DrawerViewModel {
			v := sampleChangesVM()
			v.Mobile = true
			v.ShowDetail = true
			return v
		}(),
	}

	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		simW, simH := maxInt(1, w), maxInt(1, h)
		sim := newDrawerSimScreen(t, simW, simH)
		rect := layout.Rect{X: 0, Y: 0, W: w, H: h}
		for _, vm := range vms {
			_, _, _, geom := RenderDrawer(sim, rect, pal, vm)
			assertButtonsValid(t, geom)
		}
	}
}

func TestDrawerImagePreviewShowsMetadataAndSystemOpenHint(t *testing.T) {
	pal := config.PaletteByName("tokyo_night")
	sim := newDrawerSimScreen(t, 90, 34)
	rect := layout.Rect{X: 0, Y: 0, W: 90, H: 34}

	vm := sampleFilesVM()
	vm.Preview = &workspace.FilePreview{
		RelPath:   "assets/preview.png",
		Binary:    true,
		SizeBytes: 420 * 1024,
		Image: &workspace.ImagePreview{
			Format: "png",
			Width:  1600,
			Height: 800,
		},
	}

	_, _, _, geom := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, geom)

	if _, ok := findButton(geom, "open"); !ok {
		t.Fatalf("expected clickable 'open' chip in image preview header")
	}

	txt := screenText(sim)
	for _, want := range []string{"preview.png", "PNG 1600×800", "PNG image", "Shift+O"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("expected %q in image preview:\n%s", want, txt)
		}
	}
}

func TestDrawerPreviewSoftWrapAndHorizontalScrollbar(t *testing.T) {
	pal := config.PaletteByName("tokyo_night")
	longLine := "const veryLongIdentifier = \"alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo\""
	preview := &workspace.FilePreview{
		RelPath:    "internal/app/sample.go",
		Lines:      []string{"package app", longLine, "func end() {}"},
		TotalLines: 3,
		SizeBytes:  int64(len(longLine) + 32),
	}

	// 1. Desktop unwrapped (PreviewWrap=false): renders horizontal scrollbar + Wrap chip right after Edit.
	sim := newDrawerSimScreen(t, 48, 16)
	rect := layout.Rect{X: 0, Y: 0, W: 48, H: 16}
	vm := DrawerViewModel{
		PanelMode:    "tabbed",
		PanelFocused: true,
		Dock:         DockRight,
		Tab:          DrawerTabFiles,
		Focus:        DrawerFocusDetail,
		ShowDetail:   true,
		Preview:      preview,
		PreviewWrap:  false,
	}
	_, _, _, gUnwrap := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, gUnwrap)

	editBtn, okEdit := findButton(gUnwrap, "edit")
	wrapBtn, okWrap := findButton(gUnwrap, "wrap")
	if !okEdit || !okWrap {
		t.Fatalf("expected both edit (%v) and wrap (%v) chips in file detail bar; buttons=%+v", okEdit, okWrap, gUnwrap.Buttons)
	}
	if wrapBtn.Rect.X <= editBtn.Rect.X {
		t.Errorf("expected Wrap chip after Edit chip (edit=%+v wrap=%+v)", editBtn.Rect, wrapBtn.Rect)
	}
	editCount, wrapCount := 0, 0
	for _, b := range gUnwrap.Buttons {
		if b.ID == "edit" {
			editCount++
		}
		if b.ID == "wrap" {
			wrapCount++
		}
	}
	if editCount != 1 || wrapCount != 1 {
		t.Errorf("expected single Edit (%d) and Wrap (%d) control without duplicates; buttons=%+v", editCount, wrapCount, gUnwrap.Buttons)
	}
	if gUnwrap.HScrollRect.Empty() || gUnwrap.HScrollMax <= 0 {
		t.Fatalf("expected horizontal scrollbar for overflowing unwrapped line, got rect=%+v max=%d", gUnwrap.HScrollRect, gUnwrap.HScrollMax)
	}
	if _, ok := findButton(gUnwrap, "hscroll:left"); !ok {
		t.Errorf("expected clickable hscroll:left arrow button")
	}
	if _, ok := findButton(gUnwrap, "hscroll:right"); !ok {
		t.Errorf("expected clickable hscroll:right arrow button")
	}
	txtUnwrap := screenText(sim)
	if !strings.Contains(txtUnwrap, "◀") || !strings.Contains(txtUnwrap, "▶") || !strings.Contains(txtUnwrap, "━") {
		t.Errorf("expected horizontal scrollbar glyphs ◀ ━ ▶:\n%s", txtUnwrap)
	}

	// Scroll right and confirm tail of longLine becomes visible.
	vm.PreviewColScroll = gUnwrap.HScrollMax
	_, _, _, gScrolled := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	if gScrolled.HScrollOffset != gUnwrap.HScrollMax {
		t.Errorf("expected clamped HScrollOffset=%d, got %d", gUnwrap.HScrollMax, gScrolled.HScrollOffset)
	}
	if !strings.Contains(screenText(sim), "kilo\"") {
		t.Errorf("expected tail of long line visible after horizontal scroll:\n%s", screenText(sim))
	}

	// 2. Soft-wrap enabled (PreviewWrap=true): hides horizontal scrollbar, wraps longLine across multiple rows
	//    with continuation gutter and maps all wrapped rows back to logical line index 1.
	vm.PreviewWrap = true
	vm.PreviewColScroll = 0
	_, _, _, gWrap := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, gWrap)
	if !gWrap.HScrollRect.Empty() || gWrap.HScrollMax != 0 {
		t.Errorf("expected no horizontal scrollbar when soft-wrap is enabled, got rect=%+v max=%d", gWrap.HScrollRect, gWrap.HScrollMax)
	}
	wrappedHitsForLine1 := 0
	for _, hr := range gWrap.DetailRows {
		if hr.Index == 1 {
			wrappedHitsForLine1++
		}
	}
	if wrappedHitsForLine1 < 2 {
		t.Errorf("expected long line (index 1) to wrap onto >=2 visual rows, got %d hits (%+v)", wrappedHitsForLine1, gWrap.DetailRows)
	}
	txtWrap := screenText(sim)
	for _, want := range []string{"alpha", "foxtrot", "kilo\""} {
		if !strings.Contains(txtWrap, want) {
			t.Errorf("expected full wrapped content %q visible when soft-wrap=true:\n%s", want, txtWrap)
		}
	}

	// 3. Round 1 High #1 regression: wide side-by-side split DividerRect stays strictly inside left column
	//    and never overlaps DetailRect or FilesListRect.
	simWide := newDrawerSimScreen(t, 100, 24)
	vmWide := DrawerViewModel{
		PanelMode:    "split",
		PanelFocused: true,
		Dock:         DockRight,
		Tab:          DrawerTabFiles,
		Focus:        DrawerFocusDetail,
		ShowDetail:   true,
		Preview:      preview,
	}
	_, _, _, gWide := RenderDrawer(simWide, layout.Rect{X: 0, Y: 0, W: 100, H: 24}, pal, vmWide)
	if rectsOverlap(gWide.DividerRect, gWide.DetailRect) {
		t.Errorf("wide side-by-side DividerRect %+v must not overlap DetailRect %+v", gWide.DividerRect, gWide.DetailRect)
	}
	if rectsOverlap(gWide.DividerRect, gWide.FilesListRect) {
		t.Errorf("wide side-by-side DividerRect %+v must not overlap FilesListRect %+v", gWide.DividerRect, gWide.FilesListRect)
	}

	// 4. Round 1 Medium #3 regression: truncating with '…' when a wide rune ends flush at maxW
	//    clears its leading cell so no corrupted wide glyph remains before '…'.
	var lb lineBuf
	lb.reset(10, " ", tcell.StyleDefault)
	drawSyntaxTintedScrolled(&lb, 0, 4, "ab漢字", 0, false, ".txt", pal.SidebarBg, pal)
	if lb.cells[2].str != " " || lb.cells[2].skip {
		t.Errorf("expected cleared space at col 2 before ellipsis, got %+v", lb.cells[2])
	}
	if lb.cells[3].str != "…" || lb.cells[3].skip {
		t.Errorf("expected ellipsis at col 3, got %+v", lb.cells[3])
	}

	// 5. Round 1 Low #4 regression: flush word boundary followed by space does not wrap early.
	segs := wrapExpandedRunes([]rune("hello world next"), 11)
	if len(segs) < 2 || string([]rune("hello world next")[segs[0][0]:segs[0][1]]) != "hello world" {
		t.Errorf("expected first wrapped segment %q at maxW=11, got segs=%+v", "hello world", segs)
	}
}

func TestDrawerChangesDiffSoftWrapAndHScroll(t *testing.T) {
	pal := config.PaletteByName("catppuccin_mocha")
	longAdded := `return formatMessage("alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo")`
	diff := &workspace.FileDiff{
		Path: "internal/ui/drawer.go",
		Lines: []workspace.DiffLine{
			{Kind: workspace.DiffHunkHeader, Text: "@@ -10,2 +10,3 @@ func renderDiff()"},
			{Kind: workspace.DiffContext, OldLine: 10, NewLine: 10, Text: "func renderDiff() string {"},
			{Kind: workspace.DiffAdd, NewLine: 11, Text: longAdded},
			{Kind: workspace.DiffContext, OldLine: 11, NewLine: 12, Text: "}"},
		},
		Hunks: []workspace.DiffHunk{{LineIdx: 0, OldStart: 10, NewStart: 10}},
	}

	// 1. Unwrapped diff (PreviewWrap=false): renders Wrap chip after Edit + horizontal scrollbar.
	sim := newDrawerSimScreen(t, 56, 16)
	rect := layout.Rect{X: 0, Y: 0, W: 56, H: 16}
	vm := DrawerViewModel{
		PanelMode:    "tabbed",
		PanelFocused: true,
		Dock:         DockRight,
		Tab:          DrawerTabChanges,
		Focus:        DrawerFocusDetail,
		ShowDetail:   true,
		Repo:         workspace.GitRepoInfo{IsRepo: true, Branch: "main"},
		Diff:         diff,
		DiffCursor:   2,
		PreviewWrap:  false,
	}
	_, _, _, gUnwrap := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, gUnwrap)

	editBtn, okEdit := findButton(gUnwrap, "edit")
	wrapBtn, okWrap := findButton(gUnwrap, "wrap")
	if !okEdit || !okWrap {
		t.Fatalf("expected both edit (%v) and wrap (%v) chips in diff detail bar; buttons=%+v", okEdit, okWrap, gUnwrap.Buttons)
	}
	if wrapBtn.Rect.X <= editBtn.Rect.X {
		t.Errorf("expected Wrap chip after Edit chip (edit=%+v wrap=%+v)", editBtn.Rect, wrapBtn.Rect)
	}
	if gUnwrap.HScrollRect.Empty() || gUnwrap.HScrollMax <= 0 {
		t.Fatalf("expected horizontal scrollbar for overflowing unwrapped diff line, got rect=%+v max=%d", gUnwrap.HScrollRect, gUnwrap.HScrollMax)
	}
	if _, ok := findButton(gUnwrap, "hscroll:left"); !ok {
		t.Errorf("expected clickable hscroll:left arrow button in diff")
	}
	if _, ok := findButton(gUnwrap, "hscroll:right"); !ok {
		t.Errorf("expected clickable hscroll:right arrow button in diff")
	}

	// Scroll right and confirm tail of longAdded becomes visible.
	vm.DiffColScroll = gUnwrap.HScrollMax
	_, _, _, gScrolled := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	if gScrolled.HScrollOffset != gUnwrap.HScrollMax {
		t.Errorf("expected clamped diff HScrollOffset=%d, got %d", gUnwrap.HScrollMax, gScrolled.HScrollOffset)
	}
	if !strings.Contains(screenText(sim), "kilo\")") {
		t.Errorf("expected tail of long diff line visible after horizontal scroll:\n%s", screenText(sim))
	}

	// 2. Soft-wrapped diff (PreviewWrap=true): hides horizontal scrollbar, wraps longAdded onto >=2 rows,
	//    and maps every wrapped row back to logical diff line index 2.
	vm.PreviewWrap = true
	vm.DiffColScroll = 0
	_, _, _, gWrap := RenderDrawer(sim, rect, pal, vm)
	sim.Show()
	assertButtonsValid(t, gWrap)
	if !gWrap.HScrollRect.Empty() || gWrap.HScrollMax != 0 {
		t.Errorf("expected no horizontal scrollbar when diff soft-wrap is enabled, got rect=%+v max=%d", gWrap.HScrollRect, gWrap.HScrollMax)
	}
	wrappedHits := 0
	for _, hr := range gWrap.DetailRows {
		if hr.Index == 2 {
			wrappedHits++
		}
	}
	if wrappedHits < 2 {
		t.Errorf("expected long diff line (index 2) to wrap onto >=2 visual rows, got %d hits (%+v)", wrappedHits, gWrap.DetailRows)
	}
	txtWrap := screenText(sim)
	for _, want := range []string{"alpha", "foxtrot", "kilo\")"} {
		if !strings.Contains(txtWrap, want) {
			t.Errorf("expected full wrapped diff text %q visible when soft-wrap=true:\n%s", want, txtWrap)
		}
	}

	// 3. DiffCursorMetrics agrees with wrapped visual row count & cursor mapping.
	curRow, totalRows, _, maxCol := DiffCursorMetrics(diff.Lines, gWrap.DetailRect.W, gWrap.DetailBodyH, 3, true)
	if maxCol != 0 || totalRows <= len(diff.Lines) || curRow <= 2 {
		t.Errorf("expected wrapped DiffCursorMetrics for line 3 to reflect extra wrapped rows, got curRow=%d totalRows=%d maxCol=%d", curRow, totalRows, maxCol)
	}
}

func TestDrawerDetailBodyHAndWideSideBySideUnboxedHeaders(t *testing.T) {
	pal := config.PaletteByName("tokyo_night")
	preview := &workspace.FilePreview{
		RelPath:    "main.go",
		SizeBytes:  128,
		TotalLines: 3,
		Lines:      []string{"package main", "func main() {}", "// end"},
	}

	// 1. Narrow drill-in detail (headerAboveBox): DetailBodyH == DetailRect.H and Row-0 uses SurfaceLowest.
	sim := newDrawerSimScreen(t, 48, 16)
	rect := layout.Rect{X: 0, Y: 0, W: 48, H: 16}
	vmNarrow := DrawerViewModel{
		PanelMode:    "tabbed",
		PanelFocused: true,
		Dock:         DockRight,
		Tab:          DrawerTabFiles,
		Focus:        DrawerFocusDetail,
		ShowDetail:   true,
		Preview:      preview,
	}
	_, _, _, gNarrow := RenderDrawer(sim, rect, pal, vmNarrow)
	sim.Show()
	assertButtonsValid(t, gNarrow)
	if gNarrow.DetailBodyH != gNarrow.DetailRect.H || gNarrow.DetailBodyH != rect.H-3 {
		t.Fatalf("narrow detail: got DetailBodyH=%d DetailRect.H=%d, want %d", gNarrow.DetailBodyH, gNarrow.DetailRect.H, rect.H-3)
	}
	// Find an empty gap cell on the unboxed detail action bar (between Close and Wrap) and verify SurfaceLowest bg.
	closeBtn, okClose := findButton(gNarrow, "close")
	if !okClose {
		t.Fatalf("expected close button in narrow detail bar: %+v", gNarrow.Buttons)
	}
	_, _, gapSt, _ := sim.GetContent(closeBtn.Rect.X-1, rect.Y)
	_, gapBg, _ := gapSt.Decompose()
	if gapBg != pal.SurfaceLowest {
		t.Errorf("narrow detail unboxed strip gap bg=%v, want SurfaceLowest=%v", gapBg, pal.SurfaceLowest)
	}

	// 2. Wide side-by-side detail (both tabbed and split) on horizontal desktop:
	//    Headers lifted onto Row 0 (SurfaceLowest), boxes start on Row 1 ('┌'), DetailBodyH == DetailRect.H.
	for _, mode := range []string{"tabbed", "split"} {
		simWide := newDrawerSimScreen(t, 96, 20)
		rectW := layout.Rect{X: 0, Y: 0, W: 96, H: 20}
		vmWide := DrawerViewModel{
			PanelMode:    mode,
			PanelFocused: true,
			Dock:         DockRight,
			Tab:          DrawerTabFiles,
			Focus:        DrawerFocusDetail,
			ShowDetail:   true,
			Preview:      preview,
			TreeEntries:  []workspace.TreeEntry{{Name: "main.go", RelPath: "main.go"}},
		}
		_, _, _, gWide := RenderDrawer(simWide, rectW, pal, vmWide)
		simWide.Show()
		assertButtonsValid(t, gWide)
		if gWide.ResizeMinY != rectW.Y+1 {
			t.Errorf("wide %s: expected ResizeMinY=%d, got %d", mode, rectW.Y+1, gWide.ResizeMinY)
		}
		if rBox, _, _, _ := simWide.GetContent(rectW.X, rectW.Y+1); rBox != '┌' {
			t.Errorf("wide %s: expected left box top-left '┌' on Row 1, got %q", mode, rBox)
		}
		if gWide.DetailBodyH != gWide.DetailRect.H || gWide.DetailBodyH != rectW.H-3 {
			t.Errorf("wide %s: got DetailBodyH=%d DetailRect.H=%d, want %d", mode, gWide.DetailBodyH, gWide.DetailRect.H, rectW.H-3)
		}
		wClose, okWC := findButton(gWide, "close")
		if !okWC || wClose.Rect.Y != rectW.Y {
			t.Errorf("wide %s: expected close button on unboxed Row 0, got ok=%v rect=%+v", mode, okWC, wClose.Rect)
		} else {
			_, _, stW, _ := simWide.GetContent(wClose.Rect.X-1, rectW.Y)
			_, bgW, _ := stW.Decompose()
			if bgW != pal.SurfaceLowest {
				t.Errorf("wide %s: unboxed detail strip gap bg=%v, want SurfaceLowest=%v", mode, bgW, pal.SurfaceLowest)
			}
		}
	}
}
