package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func gitHeadOID(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("git rev-parse HEAD failed: %v", err)
	}
	return strings.TrimSpace(out.String())
}

func TestDrawerGitHistoryWorkflowEndToEnd(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runGitTestCmd(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, dir, "add", "a.txt")
	runGitTestCmd(t, dir, "commit", "-m", "first commit")
	firstOID := gitHeadOID(t, dir)

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\nTWO\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, dir, "add", ".")
	runGitTestCmd(t, dir, "commit", "-m", "second commit")
	secondOID := gitHeadOID(t, dir)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.toml"),
		InitialCwd: dir,
	})
	a.windowFocused = true
	a.state.AddWorkspace("ws", dir, "", "t1")
	a.state.SwitchWorkspace(0)
	a.recomputeAndSync(ctx)

	// Open Changes drawer (clean working tree) and wait for async repo load.
	a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	for a.state.Drawer.Loading {
		drainOneAction(t, a)
	}
	if !a.state.Drawer.Repo.IsRepo || len(a.state.Drawer.Repo.Files) != 0 {
		t.Fatalf("expected clean repo, got %+v", a.state.Drawer.Repo)
	}

	// Press 'H' to toggle into Git History mode and fetch commits.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'H', tcell.ModNone))
	for a.state.Drawer.HistoryLoading {
		drainOneAction(t, a)
	}
	d := &a.state.Drawer
	if !d.HistoryMode || len(d.HistoryCommits) != 2 {
		t.Fatalf("expected HistoryMode with 2 commits, got mode=%v commits=%d err=%q", d.HistoryMode, len(d.HistoryCommits), d.Error)
	}
	if d.HistoryCommits[0].OID != secondOID || d.HistoryCommits[1].OID != firstOID {
		t.Fatalf("unexpected commit order: %+v", d.HistoryCommits)
	}

	// Expand top commit (Enter) -> loads changed files asynchronously.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	for d.HistoryFilesLoading[secondOID] {
		drainOneAction(t, a)
	}
	rows := d.HistoryRows()
	// second (expanded), full diff, a.txt, b.txt, first
	if len(rows) != 5 || rows[0].Kind != workspace.HistoryRowCommit || !rows[0].Expanded ||
		rows[1].Kind != workspace.HistoryRowFullDiff ||
		rows[2].Kind != workspace.HistoryRowFile ||
		rows[3].Kind != workspace.HistoryRowFile ||
		rows[4].Kind != workspace.HistoryRowCommit {
		t.Fatalf("unexpected expanded rows: %+v", rows)
	}

	// Move down to Full commit diff row (index 1) and press Enter.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone))
	if d.HistorySelected != 1 {
		t.Fatalf("expected HistorySelected=1, got %d", d.HistorySelected)
	}
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	for d.DiffLoading {
		drainOneAction(t, a)
	}
	if !d.ShowDetail || d.Diff == nil || d.DiffCommitOID != secondOID || len(d.Diff.Hunks) == 0 {
		t.Fatalf("expected committed full diff open, got show=%v oid=%q diff=%+v", d.ShowDetail, d.DiffCommitOID, d.Diff)
	}
	// Clean working tree clampDrawerSelections must NOT wipe committed diff.
	a.clampDrawerSelections()
	if d.Diff == nil || d.DiffCommitOID != secondOID {
		t.Fatalf("clampDrawerSelections wiped committed diff on clean repo")
	}
	// selectedDrawerFileAndLine on full commit diff returns empty (no stray working-tree file).
	if rel, _, _ := a.selectedDrawerFileAndLine(); rel != "" {
		t.Fatalf("expected empty file ref on full commit diff, got %q", rel)
	}
	// 's' / 'S' must be no-ops in History mode.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'S', tcell.ModNone))
	if d.ShowStaged {
		t.Fatalf("expected S to be a no-op in History mode")
	}

	// Return to list (Left), move to a.txt file row, open single-file committed diff.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	for d.DiffLoading {
		drainOneAction(t, a)
	}
	if d.Diff == nil || d.DiffPath != "a.txt" || d.DiffCommitOID != secondOID {
		t.Fatalf("expected single-file committed diff for a.txt, got path=%q oid=%q", d.DiffPath, d.DiffCommitOID)
	}
	if rel, _, _ := a.selectedDrawerFileAndLine(); rel != "a.txt" {
		t.Fatalf("expected selectedDrawerFileAndLine=a.txt, got %q", rel)
	}
	// Render once to populate DrawerDetailCache for the committed diff.
	a.recomputeAndSync(ctx)
	cache := a.drawerDetailCache()
	detailW, bodyH := a.drawerDetailBodySize()
	_, _, _, _ = cache.DiffCursorMetrics(d.Diff, d.DiffGen, detailW, bodyH, d.DiffCursor, false)
	_, _, _, _ = cache.DiffCursorMetrics(d.Diff, d.DiffGen, detailW, bodyH, d.DiffCursor, false)

	// '/' enters History filter mode; typing "first" narrows to 1 commit; Esc clears filter & exits.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, '/', tcell.ModNone))
	if d.Focus != int(ui.DrawerFocusFilter) {
		t.Fatalf("expected DrawerFocusFilter after '/' in History mode, got %d", d.Focus)
	}
	for _, r := range "first" {
		a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	if got := d.HistoryRows(); len(got) != 1 || got[0].Commit.OID != firstOID {
		t.Fatalf("expected filter 'first' to match only firstOID, got %+v", got)
	}
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if d.HistoryFilter != "" || d.Focus != int(ui.DrawerFocusList) {
		t.Fatalf("expected Esc to clear filter and exit filter focus, got filter=%q focus=%d", d.HistoryFilter, d.Focus)
	}

	// HeadOID advance triggers automatic History refresh via refreshDrawerChangesQuietly.
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("third\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, dir, "add", "c.txt")
	runGitTestCmd(t, dir, "commit", "-m", "third commit")
	thirdOID := gitHeadOID(t, dir)
	a.ensureGitTracker().drawerChangesLastAttempt = a.ensureGitTracker().now().Add(-gitContextMinRetryInterval * 2)
	a.refreshDrawerChangesQuietly(ctx, false)
	for len(d.HistoryCommits) != 3 {
		drainOneAction(t, a)
	}
	if len(d.HistoryCommits) != 3 || d.HistoryCommits[0].OID != thirdOID {
		t.Fatalf("expected auto-refreshed History with thirdOID %s at top, got %+v", thirdOID, d.HistoryCommits)
	}

	// Toggle back to Working mode via 'H'.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'H', tcell.ModNone))
	if d.HistoryMode || d.DiffCommitOID != "" {
		t.Fatalf("expected return to Working mode with cleared DiffCommitOID, got mode=%v oid=%q", d.HistoryMode, d.DiffCommitOID)
	}

	// Command Palette entry opens History mode cleanly.
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:git_history"})
	if !d.HistoryMode {
		t.Fatalf("expected cmd:git_history to enable HistoryMode")
	}
	// Reset via workspace switch (resetSelection=true).
	a.refreshDrawer(ctx, true)
	if len(d.HistoryCommits) != 0 || d.HistoryHeadOID != "" {
		t.Fatalf("expected resetSelection to clear history fields before async reload")
	}
	for a.state.Drawer.Loading || a.state.Drawer.HistoryLoading || len(d.HistoryCommits) == 0 {
		drainOneAction(t, a)
	}
	if len(d.HistoryCommits) != 3 {
		t.Fatalf("expected 3 commits after refreshDrawer completion, got %d", len(d.HistoryCommits))
	}
}

func TestControlUIDrawerHistoryMode(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runGitTestCmd(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, dir, "add", "f.txt")
	runGitTestCmd(t, dir, "commit", "-m", "init")

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.toml"),
		InitialCwd: dir,
	})
	a.windowFocused = true
	a.state.AddWorkspace("ws", dir, "", "t1")
	a.state.SwitchWorkspace(0)
	a.recomputeAndSync(ctx)

	resp := a.handleControlDo(ctx, control.Request{
		Command: "ui.drawer",
		Args:    map[string]any{"tab": "history", "mode": "open"},
	})
	if !resp.OK {
		t.Fatalf("ui.drawer tab=history failed: %+v", resp)
	}
	data, _ := resp.Data.(map[string]any)
	if data["history_mode"] != true || data["drawer_tab"] != "changes" {
		t.Fatalf("unexpected ui.drawer response: %+v", data)
	}
	// Drain refreshDrawer + refreshDrawerHistory.
	for a.state.Drawer.Loading || a.state.Drawer.HistoryLoading || len(a.state.Drawer.HistoryCommits) == 0 {
		drainOneAction(t, a)
	}
	if len(a.state.Drawer.HistoryCommits) != 1 {
		t.Fatalf("expected 1 commit loaded via ui.drawer tab=history, got %d", len(a.state.Drawer.HistoryCommits))
	}
}

func TestHistoryCommitFilesNotStuckOnConcurrentRefresh(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runGitTestCmd(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, dir, "add", "f.txt")
	runGitTestCmd(t, dir, "commit", "-m", "init")
	headOID := gitHeadOID(t, dir)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.toml"),
		InitialCwd: dir,
	})
	a.windowFocused = true
	a.state.AddWorkspace("ws", dir, "", "t1")
	a.state.SwitchWorkspace(0)
	a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	for a.state.Drawer.Loading {
		drainOneAction(t, a)
	}
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'H', tcell.ModNone))
	for a.state.Drawer.HistoryLoading {
		drainOneAction(t, a)
	}

	// Expand commit, then press the real 'r' key (bumps Drawer.Generation) BEFORE draining.
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	for a.state.Drawer.Loading || a.state.Drawer.HistoryLoading || a.state.Drawer.HistoryFilesLoading[headOID] {
		drainOneAction(t, a)
	}
	if a.state.Drawer.HistoryFilesLoading[headOID] {
		t.Fatalf("HistoryFilesLoading stayed stuck true after real 'r' refresh")
	}
	if files := a.state.Drawer.HistoryCommitFiles[headOID]; len(files) != 1 || files[0].Path != "f.txt" {
		t.Fatalf("expected committed files loaded cleanly after real 'r' refresh, got %+v", files)
	}

	// Full commit diff load + real 'r' key before drain -> DiffLoading clears and Diff != nil.
	a.state.Drawer.Focus = int(ui.DrawerFocusList)
	a.state.Drawer.HistorySelected = 1 // HistoryRowFullDiff
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	for a.state.Drawer.Loading || a.state.Drawer.HistoryLoading || a.state.Drawer.DiffLoading {
		drainOneAction(t, a)
	}
	if a.state.Drawer.DiffLoading || a.state.Drawer.Diff == nil || len(a.state.Drawer.Diff.Hunks) == 0 {
		t.Fatalf("expected full commit diff loaded cleanly after 'r', loading=%v diff=%+v", a.state.Drawer.DiffLoading, a.state.Drawer.Diff)
	}

	// Single-file commit diff load + real 'r' key before drain -> DiffLoading clears and Diff != nil.
	a.state.Drawer.Focus = int(ui.DrawerFocusList)
	a.state.Drawer.HistorySelected = 2 // HistoryRowFile (f.txt)
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	a.handleDrawerKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	for a.state.Drawer.Loading || a.state.Drawer.HistoryLoading || a.state.Drawer.DiffLoading {
		drainOneAction(t, a)
	}
	if a.state.Drawer.DiffLoading || a.state.Drawer.Diff == nil || a.state.Drawer.DiffPath != "f.txt" {
		t.Fatalf("expected single-file commit diff loaded cleanly after 'r', loading=%v path=%q diff=%+v", a.state.Drawer.DiffLoading, a.state.Drawer.DiffPath, a.state.Drawer.Diff)
	}

	// Collapse, delete cached files, expand, and trigger Load-more append BEFORE draining.
	delete(a.state.Drawer.HistoryCommitFiles, headOID)
	a.state.Drawer.HistoryExpanded[headOID] = false
	a.toggleExpandHistoryCommit(ctx, a.state.Drawer.HistoryCommits[0])
	a.refreshDrawerHistory(ctx, false, true)
	for a.state.Drawer.HistoryLoading || a.state.Drawer.HistoryFilesLoading[headOID] {
		drainOneAction(t, a)
	}
	if a.state.Drawer.HistoryFilesLoading[headOID] || len(a.state.Drawer.HistoryCommitFiles[headOID]) != 1 {
		t.Fatalf("expected files loaded cleanly after concurrent append refresh, loading=%v files=%+v",
			a.state.Drawer.HistoryFilesLoading[headOID], a.state.Drawer.HistoryCommitFiles[headOID])
	}
}
