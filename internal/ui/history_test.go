package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func TestRenderDrawerHistoryAndCleanHint(t *testing.T) {
	pal := config.PaletteForConfig(config.Default())

	render := func(w, h int, vm DrawerViewModel) (DrawerGeometry, string) {
		t.Helper()
		scr := tcell.NewSimulationScreen("UTF-8")
		if err := scr.Init(); err != nil {
			t.Fatalf("sim Init: %v", err)
		}
		defer scr.Fini()
		scr.SetSize(w, h)
		_, _, _, geom := RenderDrawer(scr, layout.Rect{X: 0, Y: 0, W: w, H: h}, pal, vm)
		scr.Show()
		var sb strings.Builder
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				mainc, _, _, _ := scr.GetContent(x, y)
				if mainc == 0 {
					mainc = ' '
				}
				sb.WriteRune(mainc)
			}
			sb.WriteByte('\n')
		}
		return geom, sb.String()
	}

	// 1. Clean working tree shows clean hint and History toggle chip.
	cleanVM := DrawerViewModel{
		PanelMode:    "split",
		PanelFocused: true,
		Tab:          DrawerTabChanges,
		Repo:         workspace.GitRepoInfo{IsRepo: true, Branch: "main"},
	}
	geomClean, txtClean := render(56, 24, cleanVM)
	if !strings.Contains(txtClean, "Working tree clean") || !strings.Contains(txtClean, "H") {
		t.Fatalf("expected clean hint with H key in drawer:\n%s", txtClean)
	}
	if _, ok := findButton(geomClean, "hist:toggle"); !ok {
		t.Fatalf("expected hist:toggle button in split header")
	}

	// 2. Expanded commit in History mode renders commit row, full diff row, file row, and Load more.
	commits := []workspace.CommitSummary{
		{OID: "deadbeef12345678", ShortOID: "deadbee", Author: "Alice", RelativeDate: "2h ago", Subject: "feat: history view", Refs: []string{"HEAD -> main"}, Parents: 1},
		{OID: "cafebabe12345678", ShortOID: "cafebab", Author: "Bob", RelativeDate: "1d ago", Subject: "merge pr", Parents: 2},
	}
	expanded := map[string]bool{"deadbeef12345678": true}
	filesByOID := map[string][]workspace.ChangedFile{
		"deadbeef12345678": {{Path: "git.go", IndexStatus: "M", Additions: 12, Deletions: 3}},
	}
	rows := workspace.BuildHistoryRows(commits, "", expanded, filesByOID, nil, true)
	histVM := DrawerViewModel{
		PanelMode:       "tabbed",
		PanelFocused:    true,
		Tab:             DrawerTabChanges,
		Focus:           DrawerFocusList,
		Repo:            workspace.GitRepoInfo{IsRepo: true, Branch: "main"},
		HistoryMode:     true,
		HistoryCommits:  commits,
		HistoryHasMore:  true,
		HistoryExpanded: expanded,
		HistoryRows:     rows,
	}
	geomHist, txtHist := render(64, 24, histVM)
	for _, want := range []string{"/ filter commits", "deadbee", "feat: history view", "Full commit diff", "git.go", "+12 -3", "Load more commits"} {
		if !strings.Contains(txtHist, want) {
			t.Fatalf("missing %q in tabbed history render:\n%s", want, txtHist)
		}
	}
	if _, ok := findButton(geomHist, "hist:working"); !ok {
		t.Fatalf("expected hist:working button in history mode")
	}
	if _, ok := findButton(geomHist, "hist:history"); !ok {
		t.Fatalf("expected hist:history button in history mode")
	}

	// 2b. Split mode header shows HISTORY (2+) badge and Work / Hist toggle chips.
	splitHistVM := histVM
	splitHistVM.PanelMode = "split"
	geomSplitHist, txtSplitHist := render(60, 24, splitHistVM)
	if !strings.Contains(txtSplitHist, "HISTORY (2+)") {
		t.Fatalf("expected HISTORY (2+) header in split history render:\n%s", txtSplitHist)
	}
	if _, ok := findButton(geomSplitHist, "hist:working"); !ok {
		t.Fatalf("expected hist:working button in split history mode")
	}
	if _, ok := findButton(geomSplitHist, "hist:history"); !ok {
		t.Fatalf("expected hist:history button in split history mode")
	}

	// 3. Committed full diff hides Stage, Unstage, @Ref, and Edit chips.
	fullDiffVM := DrawerViewModel{
		PanelMode:         "split",
		PanelFocused:      true,
		Tab:               DrawerTabChanges,
		Focus:             DrawerFocusDetail,
		ShowDetail:        true,
		Repo:              workspace.GitRepoInfo{IsRepo: true, Branch: "main"},
		HistoryMode:       true,
		HistoryRows:       rows,
		DiffCommitOID:     "deadbeef12345678",
		DiffCommitSubject: "feat: history view",
		Diff: &workspace.FileDiff{
			Path:  "deadbee",
			Hunks: []workspace.DiffHunk{{Header: "@@ -1 +1 @@", LineIdx: 0}},
			Lines: []workspace.DiffLine{{Kind: workspace.DiffHunkHeader, Text: "@@ -1 +1 @@"}, {Kind: workspace.DiffAdd, NewLine: 1, Text: "ok"}},
		},
	}
	geomFull, txtFull := render(100, 24, fullDiffVM)
	for _, forbidden := range []string{"stage", "unstage", "ref", "edit"} {
		if _, ok := findButton(geomFull, forbidden); ok {
			t.Fatalf("did not expect %q button on full-commit diff detail bar", forbidden)
		}
	}
	if !strings.Contains(txtFull, "deadbee") {
		t.Fatalf("expected commit short hash in full-commit diff header:\n%s", txtFull)
	}

	// 4. Committed single-file diff hides Stage/Unstage but keeps @Ref and Edit.
	fileDiffVM := fullDiffVM
	fileDiffVM.Diff = &workspace.FileDiff{
		Path:  "internal/workspace/git.go",
		Hunks: []workspace.DiffHunk{{Header: "@@ -1 +1 @@", LineIdx: 0}},
		Lines: []workspace.DiffLine{{Kind: workspace.DiffHunkHeader, Text: "@@ -1 +1 @@"}, {Kind: workspace.DiffAdd, NewLine: 1, Text: "ok"}},
	}
	geomFile, _ := render(100, 24, fileDiffVM)
	for _, forbidden := range []string{"stage", "unstage"} {
		if _, ok := findButton(geomFile, forbidden); ok {
			t.Fatalf("did not expect %q button on committed file diff", forbidden)
		}
	}
	for _, want := range []string{"ref", "edit"} {
		if _, ok := findButton(geomFile, want); !ok {
			t.Fatalf("expected %q button on committed file diff", want)
		}
	}

	// 5. Mobile narrow detail title bar shows short commit hash.
	mobVM := fileDiffVM
	mobVM.Mobile = true
	_, txtMob := render(50, 20, mobVM)
	if !strings.Contains(txtMob, "git.go") || !strings.Contains(txtMob, "deadbee") {
		t.Fatalf("expected filename and commit hash on mobile detail bar:\n%s", txtMob)
	}

	// 6. History filter bar renders in split mode when active.
	filtVM := cleanVM
	filtVM.HistoryMode = true
	filtVM.HistoryFilter = "alice"
	filtVM.Focus = DrawerFocusFilter
	geomFilt, txtFilt := render(56, 24, filtVM)
	if !strings.Contains(txtFilt, "alice") {
		t.Fatalf("expected history filter query in split mode:\n%s", txtFilt)
	}
	if _, ok := findButton(geomFilt, "hist:filter"); !ok {
		t.Fatalf("expected hist:filter button when history filter bar is visible")
	}

	// 7. Deleted committed file hides @Ref and Edit chips.
	delDiffVM := fileDiffVM
	delDiffVM.DiffFileStatus = "D"
	geomDel, _ := render(100, 24, delDiffVM)
	for _, forbidden := range []string{"stage", "unstage", "ref", "edit"} {
		if _, ok := findButton(geomDel, forbidden); ok {
			t.Fatalf("did not expect %q button on deleted committed file diff", forbidden)
		}
	}

	// 8. HistoryLoading alone does NOT show "Loading diff…" in detail pane; DiffLoading does.
	loadListVM := fullDiffVM
	loadListVM.Diff = nil
	loadListVM.HistoryLoading = true
	loadListVM.DiffLoading = false
	_, txtLoadList := render(100, 24, loadListVM)
	if strings.Contains(txtLoadList, "Loading diff…") {
		t.Fatalf("did not expect 'Loading diff…' when only HistoryLoading is true:\n%s", txtLoadList)
	}
	loadDiffVM := loadListVM
	loadDiffVM.DiffLoading = true
	_, txtLoadDiff := render(100, 24, loadDiffVM)
	if !strings.Contains(txtLoadDiff, "Loading diff…") {
		t.Fatalf("expected 'Loading diff…' when DiffLoading is true:\n%s", txtLoadDiff)
	}
}
