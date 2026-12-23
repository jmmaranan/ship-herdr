package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func decodeExecOutput(encoded string) string {
	if encoded == "" {
		return ""
	}
	if b, err := base64.StdEncoding.DecodeString(encoded); err == nil {
		return string(b)
	}
	return encoded
}

func (a *App) targetTerminalPane() (state.PaneLocation, *state.Pane, bool) {
	ws, _, pane := a.state.FocusedPane()
	if pane != nil && pane.IsTerminal() && pane.TerminalAddr != "" {
		return state.PaneLocation{
			WorkspaceIdx: a.state.ActiveWorkspace,
			TabIdx:       ws.ActiveTab,
			PaneID:       pane.ID,
			TerminalAddr: pane.TerminalAddr,
		}, pane, true
	}
	return a.state.ResolveLastTerminalPaneInCurrentWorkspace()
}

func (a *App) drawerTarget() (rootDir, machine string) {
	ws, _, pane := a.state.FocusedPane()
	if ws != nil {
		machine = ws.Machine
	}
	// When a widget pane is focused, resolve the directory from the last active terminal
	// in this workspace so clicking between terminal and Files/Changes never flips rootDir.
	if pane != nil && pane.IsWidget() {
		if _, tp, ok := a.state.ResolveLastTerminalPaneInCurrentWorkspace(); ok && tp != nil {
			if t := a.state.Terminals[tp.TerminalAddr]; t != nil {
				rootDir = strings.TrimSpace(t.EffectiveCwd())
			}
			if rootDir == "" {
				rootDir = strings.TrimSpace(tp.LastKnownCwd)
			}
		}
	}
	// Prefer the focused pane's live CWD (so `cd` into a repo or subfolder updates Code live),
	// falling back to the workspace directory and InitialCwd.
	if rootDir == "" && pane != nil {
		if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
			rootDir = strings.TrimSpace(t.EffectiveCwd())
		}
		if rootDir == "" {
			rootDir = strings.TrimSpace(pane.LastKnownCwd)
		}
	}
	if rootDir == "" && ws != nil {
		rootDir = strings.TrimSpace(ws.Cwd)
	}
	if rootDir == "" && machine == "" {
		rootDir = a.opts.InitialCwd
	}
	if machine == "" && strings.HasPrefix(rootDir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			rootDir = filepath.Join(home, rootDir[2:])
		}
	}
	if rootDir == "" && machine != "" {
		rootDir = "."
	}
	return rootDir, machine
}

func (a *App) drawerExecutor(machine string) workspace.Executor {
	if machine != "" {
		c := a.currentClient()
		if c == nil {
			return nil
		}
		return c
	}
	return workspace.LocalExecutor{}
}

func (a *App) toggleSidebarPanelMode(ctx context.Context) {
	if a.geom.IsMobile {
		if ui.EffectiveSidebarPanelMode(a.state, true) == "tabbed" {
			a.state.MobileSidebarPanelMode = "split"
		} else {
			a.state.MobileSidebarPanelMode = "tabbed"
			a.state.SidebarActiveTab = a.state.NavigateSection
		}
		a.recomputeAndSync(ctx)
		a.state.SetToast("Spaces panel (mobile): "+a.state.MobileSidebarPanelMode, false, 1500*time.Millisecond)
		return
	}
	if a.state.SidebarPanelMode == "tabbed" {
		a.state.SidebarPanelMode = "split"
	} else {
		a.state.SidebarPanelMode = "tabbed"
		a.state.SidebarActiveTab = a.state.NavigateSection
	}
	a.cfg.SidebarPanelMode = a.state.SidebarPanelMode
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast("Spaces panel: "+a.state.SidebarPanelMode, false, 1500*time.Millisecond)
}

func (a *App) swapPanels(ctx context.Context) {
	a.state.PanelSwapped = !a.state.PanelSwapped
	a.cfg.PanelSwapped = a.state.PanelSwapped
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	if a.geom.PanelVertical {
		if a.state.PanelSwapped {
			a.state.SetToast("Panels swapped: Code top · Spaces bottom", false, 1800*time.Millisecond)
		} else {
			a.state.SetToast("Panels swapped: Spaces top · Code bottom", false, 1800*time.Millisecond)
		}
	} else {
		if a.state.PanelSwapped {
			a.state.SetToast("Panels swapped: Code left · Spaces right", false, 1800*time.Millisecond)
		} else {
			a.state.SetToast("Panels swapped: Spaces left · Code right", false, 1800*time.Millisecond)
		}
	}
}

func (a *App) rotatePanels(ctx context.Context) {
	modes := []string{"auto", "vertical", "horizontal"}
	cur := 0
	for i, m := range modes {
		if m == a.state.PanelOrientation {
			cur = i
			break
		}
	}
	next := modes[(cur+1)%len(modes)]
	a.state.PanelOrientation = next
	a.cfg.PanelOrientation = next
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	active := "horizontal"
	if a.geom.PanelVertical {
		active = "vertical (top/bottom)"
	}
	a.state.SetToast(fmt.Sprintf("Panel orientation: %s (%s)", next, active), false, 1800*time.Millisecond)
}

func (a *App) toggleDrawerPanel(ctx context.Context) {
	// Focus-first toggle (symmetric with Spaces):
	// - Closed -> open & focus Code.
	// - Open & unfocused -> focus Code (do NOT close).
	// - Open & already focused -> close Code.
	if a.state.Drawer.Open {
		if a.state.IsDrawerFocused() {
			a.closeDrawer(ctx)
			return
		}
		dockID := state.DockFilesPaneID
		if a.state.Drawer.Tab == int(ui.DrawerTabChanges) {
			dockID = state.DockChangesPaneID
		}
		a.state.FocusDockPane(dockID)
		a.recomputeAndSync(ctx)
		return
	}
	a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
}

func (a *App) toggleDrawerPanelMode(ctx context.Context) {
	if a.geom.IsMobile {
		if ui.EffectiveDrawerPanelMode(a.state, true) == "tabbed" {
			a.state.MobileDrawerPanelMode = "split"
		} else {
			a.state.MobileDrawerPanelMode = "tabbed"
		}
		a.recomputeAndSync(ctx)
		a.state.SetToast("Code panel (mobile): "+a.state.MobileDrawerPanelMode, false, 1500*time.Millisecond)
		return
	}
	if a.state.Drawer.PanelMode == "tabbed" {
		a.state.Drawer.PanelMode = "split"
	} else {
		a.state.Drawer.PanelMode = "tabbed"
	}
	a.cfg.DrawerPanelMode = a.state.Drawer.PanelMode
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast("Code panel: "+a.state.Drawer.PanelMode, false, 1500*time.Millisecond)
}

func (a *App) openDrawerTab(ctx context.Context, tab ui.DrawerTab, toggleIfSame bool) {
	d := &a.state.Drawer
	if d.Open && d.Tab == int(tab) && toggleIfSame {
		a.closeDrawer(ctx)
		return
	}
	if d.ExpandedDirs == nil {
		d.ExpandedDirs = make(map[string]bool)
	}
	if d.PanelMode == "" {
		if a.cfg.DrawerPanelMode != "" {
			d.PanelMode = a.cfg.DrawerPanelMode
		} else {
			d.PanelMode = "split"
		}
	}
	if d.SplitRatio < 0.15 || d.SplitRatio > 0.85 {
		d.SplitRatio = a.cfg.DrawerSplitRatio
		if d.SplitRatio < 0.15 || d.SplitRatio > 0.85 {
			d.SplitRatio = 0.55
		}
	}
	if d.Width < 28 {
		if a.cfg.DrawerWidth >= 28 {
			d.Width = a.cfg.DrawerWidth
		} else {
			d.Width = 48
		}
	}
	if d.Height < 6 {
		if a.cfg.DrawerHeight >= 6 {
			d.Height = a.cfg.DrawerHeight
		} else {
			d.Height = 14
		}
	}
	if a.state.EffectivePanelZoom() == "sidebar" {
		a.clearPanelZoom()
	}
	wasOpen := d.Open
	tabChanged := d.Tab != int(tab)
	if !wasOpen {
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
	}
	d.Open = true
	d.Tab = int(tab)
	d.Focus = int(ui.DrawerFocusList)
	if !wasOpen || tabChanged {
		d.ShowDetail = false
	}
	if !wasOpen {
		a.state.StateDirty = true
	}
	a.state.MobileInboxOpen = false
	dockID := state.DockFilesPaneID
	if tab == ui.DrawerTabChanges {
		dockID = state.DockChangesPaneID
	}
	a.state.FocusDockPane(dockID)
	a.recomputeAndSync(ctx)

	rootDir, machine := a.drawerTarget()
	needsRefresh := !wasOpen || d.RootDir != rootDir || d.Machine != machine || (d.FileTree == nil && !d.Repo.IsRepo && !d.Loading)
	if needsRefresh {
		a.refreshDrawer(ctx, d.RootDir != rootDir || d.Machine != machine)
	} else {
		if tab == ui.DrawerTabChanges {
			a.syncDrawerChangesIfStale(ctx)
		}
		a.ensureSelectedDrawerDetail(ctx)
	}
}

func (a *App) closeDrawer(ctx context.Context) {
	if a.state.EffectivePanelZoom() == "drawer" {
		a.clearPanelZoom()
	}
	if a.state.Drawer.Open {
		a.state.StateDirty = true
	}
	a.state.Drawer.Open = false
	a.state.Drawer.ShowDetail = false
	a.state.Drawer.Focus = int(ui.DrawerFocusList)
	if a.state.IsDrawerFocused() {
		a.state.ClearDockFocus()
	}
	a.recomputeAndSync(ctx)
}

func (a *App) syncDrawerWorkspace(ctx context.Context) {
	if !a.state.Drawer.Open && !a.hasVisibleFilesOrChangesWidget() {
		return
	}
	rootDir, machine := a.drawerTarget()
	if rootDir == "" {
		return
	}
	d := &a.state.Drawer
	// Only auto-refresh when the focused pane's workspace target itself changes
	// (or the drawer has no root yet) so explicit cross-directory file links opened
	// via openDrawerFileAtLine are not immediately clobbered by recomputeAndSync.
	if d.RootDir == "" || d.LastTargetRoot != rootDir || d.LastTargetMachine != machine {
		a.refreshDrawer(ctx, true)
	}
}

func (a *App) refreshDrawer(ctx context.Context, resetSelection bool) {
	d := &a.state.Drawer
	rootDir, machine := a.drawerTarget()
	if rootDir == "" {
		d.Loading = false
		d.Error = "no workspace directory"
		return
	}
	ex := a.drawerExecutor(machine)
	if ex == nil {
		d.Loading = false
		d.Error = "not connected to remote machine"
		return
	}

	d.Generation++
	gen := d.Generation
	d.RootDir = rootDir
	d.Machine = machine
	d.LastTargetRoot = rootDir
	d.LastTargetMachine = machine
	d.Loading = true
	d.Error = ""

	prevFilePath := ""
	prevChangePath := ""
	if resetSelection {
		d.FileSelected = 0
		d.FileScroll = 0
		d.PreviewPath = ""
		d.Preview = nil
		d.PreviewScroll = 0
		d.PreviewColScroll = 0
		d.PreviewCursor = 0
		d.ChangeSelected = 0
		d.ChangeScroll = 0
		d.DiffPath = ""
		d.Diff = nil
		d.DiffScroll = 0
		d.DiffColScroll = 0
		d.DiffCursor = -1
		d.ShowDetail = false
		resetDrawerHistoryFields(d)
		a.drawerDetailCache().InvalidateAll()
	} else {
		if d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
			prevFilePath = d.TreeEntries[d.FileSelected].RelPath
		}
		if d.ChangeSelected >= 0 && d.ChangeSelected < len(d.Repo.Files) {
			prevChangePath = d.Repo.Files[d.ChangeSelected].Path
		}
	}
	includeHidden := d.IncludeHidden

	a.safeGo("drawer-refresh", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 10*time.Second)
		defer cancel()

		repo, repoErr := workspace.InspectRepo(rctx, ex, machine, rootDir)
		paths, truncated, listErr := workspace.ListFiles(rctx, ex, machine, rootDir, workspace.ListOptions{
			MaxEntries:    workspace.DefaultMaxListEntries,
			IncludeHidden: includeHidden,
		})

		a.post(func() {
			cur := &a.state.Drawer
			if cur.Generation != gen {
				return
			}
			cur.Loading = false
			if listErr != nil {
				cur.Error = listErr.Error()
				a.logDiagError("drawer-files", "list files failed", listErr)
			} else if repoErr != nil {
				cur.Error = repoErr.Error()
				a.logDiagError("drawer-git", "inspect repo failed", repoErr)
			} else {
				cur.Error = ""
			}

			if repoErr == nil {
				cur.Repo = repo
				a.syncDrawerGitSummary(repo)
			} else {
				cur.Repo = workspace.GitRepoInfo{}
			}
			cur.FilePaths = paths
			cur.FilesTruncated = truncated

			gitStatusMap := make(map[string]string, len(cur.Repo.Files))
			for _, f := range cur.Repo.Files {
				if st := f.PrimaryStatus(); st != "" {
					gitStatusMap[f.Path] = st
				}
			}
			if cur.ExpandedDirs == nil {
				cur.ExpandedDirs = make(map[string]bool)
			}
			cur.FileTree = workspace.BuildTree(paths, gitStatusMap)
			cur.TreeEntries = workspace.FlattenTree(cur.FileTree, cur.ExpandedDirs, cur.Filter)

			// Preserve selection by path when refreshing in place.
			if prevFilePath != "" {
				for i, e := range cur.TreeEntries {
					if e.RelPath == prevFilePath {
						cur.FileSelected = i
						break
					}
				}
			}
			if prevChangePath != "" {
				for i, f := range cur.Repo.Files {
					if f.Path == prevChangePath {
						cur.ChangeSelected = i
						break
					}
				}
			}
			a.clampDrawerSelections()
			if cur.Open || a.hasVisibleFilesOrChangesWidget() {
				if cur.HistoryMode && cur.Repo.IsRepo {
					a.refreshDrawerHistory(ctx, resetSelection, false)
				} else {
					a.ensureSelectedDrawerDetail(ctx)
				}
			}
			a.markDirty()
		})
	})
}

// isDrawerChangesVisible reports whether the Code drawer is open and displaying git
// status surfaces: even on the FILES tab in tabbed mode, the drawer renders both the
// CHANGES (N) tab badge in its header and per-file git status markers (M/?/A) in the tree.
func (a *App) isDrawerChangesVisible() bool {
	return a.state != nil && (a.state.Drawer.Open || a.hasVisibleFilesOrChangesWidget())
}

// syncDrawerChangesIfStale triggers a quiet CHANGES refresh whenever WorkspaceGit for
// the active workspace has diverged from the drawer's last InspectRepo snapshot.
func (a *App) syncDrawerChangesIfStale(ctx context.Context) {
	if a.state == nil || (!a.state.Drawer.Open && !a.hasVisibleFilesOrChangesWidget()) {
		return
	}
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		return
	}
	if sum, ok := a.state.WorkspaceGit[ws.ID]; ok && !sum.EqualState(a.state.Drawer.Repo.Summary()) {
		a.refreshDrawerChangesQuietly(ctx, false)
	}
}

// refreshDrawerChangesQuietly runs a lightweight, non-destructive background InspectRepo
// for the open drawer without re-listing files or resetting selection/scroll/diff cursor.
// It updates git badges on existing FilePaths, preserves ChangeSelected by path and scroll
// offsets, and reloads an open diff in place only when content actually changes.
func (a *App) refreshDrawerChangesQuietly(ctx context.Context, forceReloadDiff bool) {
	if a.quit || a.state == nil {
		return
	}
	d := &a.state.Drawer
	if (!d.Open && !a.hasVisibleFilesOrChangesWidget()) || d.Loading || d.RootDir == "" {
		return
	}
	targetRoot, targetMachine := a.drawerTarget()
	if d.RootDir != targetRoot || d.Machine != targetMachine {
		return
	}
	tr := a.ensureGitTracker()
	now := tr.now()
	if tr.drawerChangesInFlight {
		return
	}
	if !tr.drawerChangesLastAttempt.IsZero() && now.Sub(tr.drawerChangesLastAttempt) < gitContextMinRetryInterval {
		return
	}
	ex := a.gitSummaryExecutor(d.Machine)
	if ex == nil {
		return
	}

	tr.drawerChangesInFlight = true
	tr.drawerChangesLastAttempt = now
	gen := d.Generation
	rootDir := d.RootDir
	machine := d.Machine

	a.safeGo("drawer-git-refresh", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 8*time.Second)
		defer cancel()
		repo, repoErr := workspace.InspectRepo(rctx, ex, machine, rootDir)

		a.post(func() {
			curTr := a.ensureGitTracker()
			curTr.drawerChangesInFlight = false
			cur := &a.state.Drawer
			if (!cur.Open && !a.hasVisibleFilesOrChangesWidget()) || cur.Generation != gen || cur.RootDir != rootDir || cur.Machine != machine || repoErr != nil {
				return
			}

			a.syncDrawerGitSummary(repo)
			repoChanged := !workspace.GitRepoInfoEqual(cur.Repo, repo)
			if repoChanged {
				prevFilePath := ""
				prevFileScroll := cur.FileScroll
				if cur.FileSelected >= 0 && cur.FileSelected < len(cur.TreeEntries) {
					prevFilePath = cur.TreeEntries[cur.FileSelected].RelPath
				}
				prevChangePath := ""
				prevChangeScroll := cur.ChangeScroll
				if cur.ChangeSelected >= 0 && cur.ChangeSelected < len(cur.Repo.Files) {
					prevChangePath = cur.Repo.Files[cur.ChangeSelected].Path
				}

				cur.Repo = repo

				// Refresh git status badges on existing FilePaths without re-running ListFiles.
				if len(cur.FilePaths) > 0 || cur.FileTree != nil {
					gitStatusMap := make(map[string]string, len(cur.Repo.Files))
					for _, f := range cur.Repo.Files {
						if st := f.PrimaryStatus(); st != "" {
							gitStatusMap[f.Path] = st
						}
					}
					if cur.ExpandedDirs == nil {
						cur.ExpandedDirs = make(map[string]bool)
					}
					cur.FileTree = workspace.BuildTree(cur.FilePaths, gitStatusMap)
					cur.TreeEntries = workspace.FlattenTree(cur.FileTree, cur.ExpandedDirs, cur.Filter)
					if prevFilePath != "" {
						for i, e := range cur.TreeEntries {
							if e.RelPath == prevFilePath {
								cur.FileSelected = i
								break
							}
						}
					}
					cur.FileScroll = prevFileScroll
				}

				if prevChangePath != "" {
					for i, f := range cur.Repo.Files {
						if f.Path == prevChangePath {
							cur.ChangeSelected = i
							break
						}
					}
				}
				cur.ChangeScroll = prevChangeScroll
				a.clampDrawerSelections()
				a.markDirty()
			}

			if cur.ShowDetail && cur.Tab == int(ui.DrawerTabChanges) && !cur.HistoryMode && len(cur.Repo.Files) > 0 {
				if cur.ChangeSelected >= 0 && cur.ChangeSelected < len(cur.Repo.Files) {
					cf := cur.Repo.Files[cur.ChangeSelected]
					if cur.Diff == nil || cur.DiffPath != cf.Path {
						a.loadDrawerDiff(ctx, cf, cur.ShowStaged)
					} else if repoChanged || forceReloadDiff {
						a.reloadDrawerDiffInPlace(ctx, cf, cur.ShowStaged)
					}
				}
			}
			if cur.HistoryMode && cur.Repo.IsRepo && repo.HeadOID != "" && repo.HeadOID != cur.HistoryHeadOID {
				a.refreshDrawerHistory(ctx, false, false)
			}
		})
	})
}

// reloadDrawerDiffInPlace reloads the currently viewed diff without resetting DiffScroll,
// DiffColScroll, or DiffCursor, and invalidates DrawerDetailCache only if content changed.
func (a *App) reloadDrawerDiffInPlace(ctx context.Context, cf workspace.ChangedFile, staged bool) {
	d := &a.state.Drawer
	repoRoot := d.Repo.Root
	if repoRoot == "" {
		repoRoot = d.RootDir
	}
	if repoRoot == "" || cf.Path == "" {
		return
	}
	ex := a.gitSummaryExecutor(d.Machine)
	if ex == nil {
		return
	}
	gen := d.Generation
	d.DiffGen++
	diffGen := d.DiffGen
	machine := d.Machine

	a.safeGo("drawer-diff-refresh", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 6*time.Second)
		defer cancel()
		diff, err := workspace.ReadFileDiff(rctx, ex, machine, repoRoot, cf, staged, workspace.DefaultDiffMaxBytes)
		a.post(func() {
			cur := &a.state.Drawer
			if (!cur.Open && !a.hasVisibleFilesOrChangesWidget()) || !cur.ShowDetail || cur.Generation != gen || cur.DiffGen != diffGen || cur.DiffPath != cf.Path || cur.DiffStaged != staged {
				return
			}
			if err != nil {
				return
			}
			if workspace.FileDiffEqual(cur.Diff, &diff) {
				return
			}
			cp := diff
			cur.Diff = &cp
			a.drawerDetailCache().InvalidateDiff()
			if len(diff.Lines) == 0 {
				cur.DiffCursor = -1
				cur.DiffScroll = 0
				cur.DiffColScroll = 0
			} else {
				if cur.DiffCursor < 0 {
					cur.DiffCursor = 0
				}
				if cur.DiffCursor >= len(diff.Lines) {
					cur.DiffCursor = len(diff.Lines) - 1
				}
				a.clampDrawerDetailScroll()
			}
			a.markDirty()
		})
	})
}

func (a *App) rebuildDrawerTreeEntries() {
	d := &a.state.Drawer
	if d.FileTree == nil {
		d.TreeEntries = nil
		d.FileSelected = 0
		d.FileScroll = 0
		return
	}
	prevPath := ""
	if d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
		prevPath = d.TreeEntries[d.FileSelected].RelPath
	}
	d.TreeEntries = workspace.FlattenTree(d.FileTree, d.ExpandedDirs, d.Filter)
	if prevPath != "" {
		found := false
		for i, e := range d.TreeEntries {
			if e.RelPath == prevPath {
				d.FileSelected = i
				found = true
				break
			}
		}
		if !found {
			d.FileSelected = 0
			d.FileScroll = 0
		}
	}
	a.clampDrawerSelections()
}

func (a *App) clampDrawerSelections() {
	d := &a.state.Drawer
	if len(d.TreeEntries) == 0 {
		d.FileSelected = 0
		d.FileScroll = 0
	} else {
		if d.FileSelected < 0 {
			d.FileSelected = 0
		}
		if d.FileSelected >= len(d.TreeEntries) {
			d.FileSelected = len(d.TreeEntries) - 1
		}
	}
	if len(d.Repo.Files) == 0 {
		d.ChangeSelected = 0
		d.ChangeScroll = 0
		if d.DiffCommitOID == "" {
			d.Diff = nil
			d.DiffPath = ""
			d.DiffCursor = -1
			a.drawerDetailCache().InvalidateDiff()
		}
	} else {
		if d.ChangeSelected < 0 {
			d.ChangeSelected = 0
		}
		if d.ChangeSelected >= len(d.Repo.Files) {
			d.ChangeSelected = len(d.Repo.Files) - 1
		}
	}
	if d.HistoryMode {
		a.clampHistorySelection()
	}
	a.ensureDrawerListVisible()
}

func (a *App) ensureDrawerListVisible() {
	d := &a.state.Drawer
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	if d.Tab == int(ui.DrawerTabFiles) {
		listH := a.geom.Drawer.FilesListRect.H
		if listH <= 0 {
			listH = a.geom.Drawer.ListRect.H
		}
		if listH <= 0 {
			listH = 10
		}
		slots := ui.VisibleRowSlots(listH, 1)
		if slots < 1 {
			slots = 1
		}
		if d.FileSelected < d.FileScroll {
			d.FileScroll = d.FileSelected
		}
		if d.FileSelected >= d.FileScroll+slots {
			d.FileScroll = d.FileSelected - slots + 1
		}
		maxScroll := len(d.TreeEntries) - slots
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.FileScroll > maxScroll {
			d.FileScroll = maxScroll
		}
		if d.FileScroll < 0 {
			d.FileScroll = 0
		}
	} else if d.HistoryMode {
		a.ensureHistoryRowVisible(len(d.HistoryRows()))
	} else {
		listH := a.geom.Drawer.ChangesListRect.H
		if listH <= 0 {
			listH = a.geom.Drawer.ListRect.H
		}
		if listH <= 0 {
			listH = 10
		}
		slots := ui.VisibleRowSlots(listH, rowStep)
		if slots < 1 {
			slots = 1
		}
		if d.ChangeSelected < d.ChangeScroll {
			d.ChangeScroll = d.ChangeSelected
		}
		if d.ChangeSelected >= d.ChangeScroll+slots {
			d.ChangeScroll = d.ChangeSelected - slots + 1
		}
		maxScroll := len(d.Repo.Files) - slots
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.ChangeScroll > maxScroll {
			d.ChangeScroll = maxScroll
		}
		if d.ChangeScroll < 0 {
			d.ChangeScroll = 0
		}
	}
}

func (a *App) ensureSelectedDrawerDetail(ctx context.Context) {
	d := &a.state.Drawer
	if !d.ShowDetail {
		return
	}
	if d.Tab == int(ui.DrawerTabChanges) {
		if d.HistoryMode {
			return
		}
		if d.ChangeSelected >= 0 && d.ChangeSelected < len(d.Repo.Files) {
			cf := d.Repo.Files[d.ChangeSelected]
			a.loadDrawerDiff(ctx, cf, d.ShowStaged)
		} else {
			d.Diff = nil
			d.DiffPath = ""
			d.DiffCursor = -1
			a.drawerDetailCache().InvalidateDiff()
		}
		return
	}
	if d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
		entry := d.TreeEntries[d.FileSelected]
		if !entry.IsDir {
			a.loadDrawerPreview(ctx, entry.RelPath, false)
		}
	}
}

func (a *App) loadDrawerPreview(ctx context.Context, relPath string, openDetail bool) {
	a.loadDrawerPreviewAtLine(ctx, relPath, openDetail, 0)
}

func (a *App) loadDrawerPreviewAtLine(ctx context.Context, relPath string, openDetail bool, targetLine int) {
	d := &a.state.Drawer
	if relPath == "" || d.RootDir == "" {
		return
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		return
	}
	gen := d.Generation
	d.PreviewGen++
	previewGen := d.PreviewGen
	rootDir := d.RootDir
	machine := d.Machine
	if openDetail {
		d.ShowDetail = true
		d.Focus = int(ui.DrawerFocusDetail)
	}

	a.safeGo("drawer-preview", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 6*time.Second)
		defer cancel()
		prev, err := workspace.ReadFilePreview(rctx, ex, machine, rootDir, relPath, workspace.DefaultPreviewMaxBytes, workspace.DefaultPreviewMaxLines)
		a.post(func() {
			cur := &a.state.Drawer
			if cur.Generation != gen || cur.PreviewGen != previewGen {
				return
			}
			if err != nil {
				cur.Error = err.Error()
				a.logDiagError("drawer-preview", "read file preview failed", err)
				a.markDirty()
				return
			}
			cur.Error = ""
			cp := prev
			cur.Preview = &cp
			a.drawerDetailCache().InvalidatePreview()
			cur.PreviewPath = relPath
			cur.PreviewScroll = 0
			cur.PreviewColScroll = 0
			if len(prev.Lines) > 0 {
				cursorLine := 1
				if targetLine > 0 {
					cursorLine = targetLine
					if cursorLine > len(prev.Lines) {
						cursorLine = len(prev.Lines)
					}
				}
				cur.PreviewCursor = cursorLine
				if targetLine > 0 {
					detailW, viewH := a.drawerDetailBodySize()
					visRow, _, bodyRows, _ := a.drawerDetailCache().PreviewCursorMetrics(cur.Preview, cur.PreviewGen, detailW, viewH, cursorLine, cur.EffectivePreviewWrap(a.geom.IsMobile))
					cur.PreviewScroll = visRow - bodyRows/3
					a.clampDrawerDetailScroll()
				}
			} else {
				cur.PreviewCursor = 0
			}
			a.markDirty()
		})
	})
}

// openDrawerFileAtLine opens the Code panel directly onto relPath in rootDir jumped to line.
func (a *App) openDrawerFileAtLine(ctx context.Context, rootDir, relPath, machine string, line int) {
	d := &a.state.Drawer
	if d.ExpandedDirs == nil {
		d.ExpandedDirs = make(map[string]bool)
	}
	if d.PanelMode == "" {
		if a.cfg.DrawerPanelMode != "" {
			d.PanelMode = a.cfg.DrawerPanelMode
		} else {
			d.PanelMode = "split"
		}
	}
	if d.SplitRatio < 0.15 || d.SplitRatio > 0.85 {
		d.SplitRatio = a.cfg.DrawerSplitRatio
		if d.SplitRatio < 0.15 || d.SplitRatio > 0.85 {
			d.SplitRatio = 0.55
		}
	}
	if d.Width < 28 {
		if a.cfg.DrawerWidth >= 28 {
			d.Width = a.cfg.DrawerWidth
		} else {
			d.Width = 48
		}
	}
	if d.Height < 6 {
		if a.cfg.DrawerHeight >= 6 {
			d.Height = a.cfg.DrawerHeight
		} else {
			d.Height = 14
		}
	}

	rootChanged := d.RootDir != rootDir || d.Machine != machine
	needTree := d.FileTree == nil || rootChanged
	d.Open = true
	d.Tab = int(ui.DrawerTabFiles)
	d.ShowDetail = true
	d.Focus = int(ui.DrawerFocusDetail)
	d.RootDir = rootDir
	d.Machine = machine
	d.LastTargetRoot, d.LastTargetMachine = a.drawerTarget()
	if rootChanged {
		d.Generation++
		d.FileTree = nil
		d.TreeEntries = nil
		d.FileSelected = 0
		d.FileScroll = 0
		resetDrawerHistoryFields(d)
	}
	gen := d.Generation
	includeHidden := d.IncludeHidden
	a.state.CopyMode = nil
	a.state.MobileInboxOpen = false
	a.state.FocusDockPane(state.DockFilesPaneID)
	a.recomputeAndSync(ctx)

	a.loadDrawerPreviewAtLine(ctx, relPath, true, line)
	if needTree {
		if ex := a.drawerExecutor(machine); ex != nil {
			go func() {
				rctx, cancel := context.WithTimeout(a.bgCtx(), 10*time.Second)
				defer cancel()
				repo, repoErr := workspace.InspectRepo(rctx, ex, machine, rootDir)
				paths, truncated, listErr := workspace.ListFiles(rctx, ex, machine, rootDir, workspace.ListOptions{
					MaxEntries:    workspace.DefaultMaxListEntries,
					IncludeHidden: includeHidden,
				})
				a.post(func() {
					cur := &a.state.Drawer
					if cur.Generation != gen {
						return
					}
					if repoErr == nil {
						cur.Repo = repo
					}
					if listErr == nil {
						cur.FilePaths = paths
						cur.FilesTruncated = truncated
						gitStatusMap := make(map[string]string, len(cur.Repo.Files))
						for _, f := range cur.Repo.Files {
							if st := f.PrimaryStatus(); st != "" {
								gitStatusMap[f.Path] = st
							}
						}
						if cur.ExpandedDirs == nil {
							cur.ExpandedDirs = make(map[string]bool)
						}
						cur.FileTree = workspace.BuildTree(paths, gitStatusMap)
						cur.TreeEntries = workspace.FlattenTree(cur.FileTree, cur.ExpandedDirs, cur.Filter)
						for i, e := range cur.TreeEntries {
							if e.RelPath == relPath {
								cur.FileSelected = i
								break
							}
						}
						a.clampDrawerSelections()
					}
					a.markDirty()
				})
			}()
		}
	}
	if line > 0 {
		a.state.SetToast(fmt.Sprintf("Opened %s:%d", relPath, line), false, 1800*time.Millisecond)
	} else {
		a.state.SetToast("Opened "+relPath, false, 1800*time.Millisecond)
	}
}

func (a *App) loadDrawerDiff(ctx context.Context, cf workspace.ChangedFile, staged bool) {
	d := &a.state.Drawer
	repoRoot := d.Repo.Root
	if repoRoot == "" {
		repoRoot = d.RootDir
	}
	if repoRoot == "" || cf.Path == "" {
		return
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		return
	}
	gen := d.Generation
	d.DiffGen++
	diffGen := d.DiffGen
	machine := d.Machine

	a.safeGo("drawer-diff", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 6*time.Second)
		defer cancel()
		diff, err := workspace.ReadFileDiff(rctx, ex, machine, repoRoot, cf, staged, workspace.DefaultDiffMaxBytes)
		a.post(func() {
			cur := &a.state.Drawer
			if cur.Generation != gen || cur.DiffGen != diffGen {
				return
			}
			if err != nil {
				cur.Error = err.Error()
				a.logDiagError("drawer-diff", "read file diff failed", err)
				a.markDirty()
				return
			}
			cur.Error = ""
			cp := diff
			cur.Diff = &cp
			a.drawerDetailCache().InvalidateDiff()
			cur.DiffPath = cf.Path
			cur.DiffStaged = staged
			cur.DiffLoading = false
			cur.DiffCommitOID = ""
			cur.DiffCommitSubject = ""
			cur.DiffFileStatus = ""
			cur.DiffScroll = 0
			cur.DiffColScroll = 0
			if len(diff.Hunks) > 0 {
				cur.DiffCursor = diff.Hunks[0].LineIdx
			} else if len(diff.Lines) > 0 {
				cur.DiffCursor = 0
			} else {
				cur.DiffCursor = -1
			}
			a.ensureDrawerDetailCursorVisible()
			a.markDirty()
		})
	})
}

func (a *App) toggleStageSelectedChange(ctx context.Context, forceUnstage *bool) {
	d := &a.state.Drawer
	if d.HistoryMode || d.DiffCommitOID != "" || !d.Repo.IsRepo || d.ChangeSelected < 0 || d.ChangeSelected >= len(d.Repo.Files) {
		return
	}
	cf := d.Repo.Files[d.ChangeSelected]
	repoRoot := d.Repo.Root
	if repoRoot == "" {
		repoRoot = d.RootDir
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		return
	}
	unstage := false
	if forceUnstage != nil {
		unstage = *forceUnstage
	} else if cf.Untracked {
		unstage = false
	} else {
		unstage = d.ShowStaged || (cf.Staged && !cf.Unstaged)
	}
	machine := d.Machine
	relPath := cf.Path

	go func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 6*time.Second)
		defer cancel()
		var err error
		if unstage {
			err = workspace.UnstageFile(rctx, ex, machine, repoRoot, relPath)
		} else {
			err = workspace.StageFile(rctx, ex, machine, repoRoot, relPath)
		}
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("git", "git error: "+err.Error(), err, 3*time.Second)
			} else if unstage {
				a.state.SetToast("Unstaged "+relPath, false, 1800*time.Millisecond)
			} else {
				a.state.SetToast("Staged "+relPath, false, 1800*time.Millisecond)
			}
			a.refreshDrawer(ctx, false)
			a.markDirty()
		})
	}()
}

func (a *App) jumpDrawerHunk(delta int) {
	d := &a.state.Drawer
	if d.Diff == nil || len(d.Diff.Hunks) == 0 {
		return
	}
	hunks := d.Diff.Hunks
	cur := d.DiffCursor
	targetIdx := -1
	if delta > 0 {
		for _, h := range hunks {
			if h.LineIdx > cur {
				targetIdx = h.LineIdx
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = hunks[0].LineIdx
		}
	} else {
		for i := len(hunks) - 1; i >= 0; i-- {
			if hunks[i].LineIdx < cur {
				targetIdx = hunks[i].LineIdx
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = hunks[len(hunks)-1].LineIdx
		}
	}
	d.DiffCursor = targetIdx
	detailW, viewH := a.drawerDetailBodySize()
	visRow, _, _, _ := a.drawerDetailCache().DiffCursorMetrics(d.Diff, d.DiffGen, detailW, viewH, targetIdx, d.EffectivePreviewWrap(a.geom.IsMobile))
	d.DiffScroll = visRow
	a.clampDrawerDetailScroll()
}

func (a *App) drawerDetailCache() *ui.DrawerDetailCache {
	return ui.DrawerDetailCacheFor(&a.state.Drawer)
}

func (a *App) drawerDetailBodySize() (detailW, bodyH int) {
	dr := a.geom.Drawer.DetailRect
	detailW = dr.W
	if detailW < 10 {
		detailW = 40
	}
	if a.geom.Drawer.DetailBodyH > 0 {
		return detailW, a.geom.Drawer.DetailBodyH
	}
	headerRows := ui.DrawerDetailHeaderRows(dr.H)
	bodyH = dr.H - headerRows
	if bodyH < 1 {
		bodyH = 10
	}
	return detailW, bodyH
}

func (a *App) toggleDrawerPreviewWrap() {
	d := &a.state.Drawer
	next := !d.EffectivePreviewWrap(a.geom.IsMobile)
	d.PreviewWrap = next
	d.PreviewWrapSet = true
	d.PreviewColScroll = 0
	d.DiffColScroll = 0
	a.drawerDetailCache().InvalidateAll()
	a.ensureDrawerDetailCursorVisible()
	if next {
		a.state.SetToast("Soft wrap: on", false, 1500*time.Millisecond)
	} else {
		a.state.SetToast("Soft wrap: off", false, 1500*time.Millisecond)
	}
}

func (a *App) scrollDrawerPreviewHorizontal(delta int) {
	d := &a.state.Drawer
	if d.EffectivePreviewWrap(a.geom.IsMobile) {
		return
	}
	detailW, bodyH := a.drawerDetailBodySize()
	if d.Tab == int(ui.DrawerTabFiles) {
		if d.Preview == nil || d.Preview.Binary || d.Preview.Image != nil {
			return
		}
		_, _, _, maxCol := a.drawerDetailCache().PreviewCursorMetrics(d.Preview, d.PreviewGen, detailW, bodyH, d.PreviewCursor, false)
		if maxCol <= 0 {
			d.PreviewColScroll = 0
			return
		}
		d.PreviewColScroll += delta
		if d.PreviewColScroll < 0 {
			d.PreviewColScroll = 0
		}
		if d.PreviewColScroll > maxCol {
			d.PreviewColScroll = maxCol
		}
		return
	}
	if d.Diff == nil || d.Diff.Binary {
		return
	}
	_, _, _, maxCol := a.drawerDetailCache().DiffCursorMetrics(d.Diff, d.DiffGen, detailW, bodyH, d.DiffCursor, false)
	if maxCol <= 0 {
		d.DiffColScroll = 0
		return
	}
	d.DiffColScroll += delta
	if d.DiffColScroll < 0 {
		d.DiffColScroll = 0
	}
	if d.DiffColScroll > maxCol {
		d.DiffColScroll = maxCol
	}
}

func (a *App) scrubDrawerPreviewHorizontal(x int) {
	dg := a.geom.Drawer
	d := &a.state.Drawer
	if dg.HScrollRect.Empty() || dg.HScrollMax <= 0 {
		return
	}
	setCol := func(v int) {
		if d.Tab == int(ui.DrawerTabChanges) {
			d.DiffColScroll = v
		} else {
			d.PreviewColScroll = v
		}
	}
	maxOff := dg.HScrollRect.W - dg.HScrollThumbW
	if maxOff <= 0 {
		setCol(0)
		return
	}
	// Center thumb around pointer X.
	pos := (x - dg.HScrollRect.X) - dg.HScrollThumbW/2
	if pos < 0 {
		pos = 0
	}
	if pos > maxOff {
		pos = maxOff
	}
	val := (pos * dg.HScrollMax) / maxOff
	if val < 0 {
		val = 0
	}
	if val > dg.HScrollMax {
		val = dg.HScrollMax
	}
	setCol(val)
}

func (a *App) clampDrawerDetailScroll() {
	d := &a.state.Drawer
	detailW, viewH := a.drawerDetailBodySize()
	if d.Tab == int(ui.DrawerTabFiles) {
		if d.Preview == nil {
			d.PreviewScroll = 0
			d.PreviewColScroll = 0
			d.PreviewCursor = 0
			return
		}
		n := len(d.Preview.Lines)
		if n == 0 {
			d.PreviewScroll = 0
			d.PreviewColScroll = 0
			d.PreviewCursor = 0
			return
		}
		if d.PreviewCursor < 1 {
			d.PreviewCursor = 1
		}
		if d.PreviewCursor > n {
			d.PreviewCursor = n
		}
		wrap := d.EffectivePreviewWrap(a.geom.IsMobile)
		_, totalRows, bodyRows, maxCol := a.drawerDetailCache().PreviewCursorMetrics(d.Preview, d.PreviewGen, detailW, viewH, d.PreviewCursor, wrap)
		maxScroll := totalRows - bodyRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.PreviewScroll < 0 {
			d.PreviewScroll = 0
		}
		if d.PreviewScroll > maxScroll {
			d.PreviewScroll = maxScroll
		}
		if wrap || maxCol <= 0 {
			d.PreviewColScroll = 0
		} else {
			if d.PreviewColScroll < 0 {
				d.PreviewColScroll = 0
			}
			if d.PreviewColScroll > maxCol {
				d.PreviewColScroll = maxCol
			}
		}
	} else {
		if d.Diff == nil {
			d.DiffScroll = 0
			d.DiffColScroll = 0
			d.DiffCursor = -1
			return
		}
		n := len(d.Diff.Lines)
		if n == 0 {
			d.DiffScroll = 0
			d.DiffColScroll = 0
			d.DiffCursor = -1
			return
		}
		if d.DiffCursor < 0 {
			d.DiffCursor = 0
		}
		if d.DiffCursor >= n {
			d.DiffCursor = n - 1
		}
		wrap := d.EffectivePreviewWrap(a.geom.IsMobile)
		_, totalRows, bodyRows, maxCol := a.drawerDetailCache().DiffCursorMetrics(d.Diff, d.DiffGen, detailW, viewH, d.DiffCursor, wrap)
		maxScroll := totalRows - bodyRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.DiffScroll < 0 {
			d.DiffScroll = 0
		}
		if d.DiffScroll > maxScroll {
			d.DiffScroll = maxScroll
		}
		if wrap || maxCol <= 0 {
			d.DiffColScroll = 0
		} else {
			if d.DiffColScroll < 0 {
				d.DiffColScroll = 0
			}
			if d.DiffColScroll > maxCol {
				d.DiffColScroll = maxCol
			}
		}
	}
}

func (a *App) ensureDrawerDetailCursorVisible() {
	d := &a.state.Drawer
	detailW, viewH := a.drawerDetailBodySize()
	if d.Tab == int(ui.DrawerTabFiles) && d.Preview != nil && d.PreviewCursor > 0 {
		wrap := d.EffectivePreviewWrap(a.geom.IsMobile)
		row, _, bodyRows, _ := a.drawerDetailCache().PreviewCursorMetrics(d.Preview, d.PreviewGen, detailW, viewH, d.PreviewCursor, wrap)
		if row < d.PreviewScroll {
			d.PreviewScroll = row
		}
		if row >= d.PreviewScroll+bodyRows {
			d.PreviewScroll = row - bodyRows + 1
		}
	} else if d.Tab == int(ui.DrawerTabChanges) && d.Diff != nil && d.DiffCursor >= 0 {
		wrap := d.EffectivePreviewWrap(a.geom.IsMobile)
		row, _, bodyRows, _ := a.drawerDetailCache().DiffCursorMetrics(d.Diff, d.DiffGen, detailW, viewH, d.DiffCursor, wrap)
		if row < d.DiffScroll {
			d.DiffScroll = row
		}
		if row >= d.DiffScroll+bodyRows {
			d.DiffScroll = row - bodyRows + 1
		}
	}
	a.clampDrawerDetailScroll()
}

func (a *App) selectedDrawerFileAndLine() (relPath string, line int, isDir bool) {
	d := &a.state.Drawer
	if d.Tab == int(ui.DrawerTabChanges) {
		if d.HistoryMode {
			isFull := d.DiffCommitOID != "" && (d.DiffPath == d.DiffCommitOID || (len(d.DiffCommitOID) >= 7 && d.DiffPath == d.DiffCommitOID[:7]))
			if d.Focus == int(ui.DrawerFocusDetail) && d.DiffCommitOID != "" && d.DiffPath != "" && !isFull && d.DiffFileStatus != "D" {
				relPath = d.DiffPath
			} else if rows := d.HistoryRows(); d.HistorySelected >= 0 && d.HistorySelected < len(rows) && rows[d.HistorySelected].Kind == workspace.HistoryRowFile && rows[d.HistorySelected].File.PrimaryStatus() != "D" {
				relPath = rows[d.HistorySelected].File.Path
			}
			if relPath == "" {
				return "", 0, false
			}
		} else if d.ChangeSelected >= 0 && d.ChangeSelected < len(d.Repo.Files) {
			relPath = d.Repo.Files[d.ChangeSelected].Path
		} else if d.DiffPath != "" {
			relPath = d.DiffPath
		}
		if d.Diff != nil && d.DiffCursor >= 0 && d.DiffCursor < len(d.Diff.Lines) {
			dl := d.Diff.Lines[d.DiffCursor]
			if dl.NewLine > 0 {
				line = dl.NewLine
			} else if dl.OldLine > 0 {
				line = dl.OldLine
			} else if dl.Kind == workspace.DiffHunkHeader {
				for _, h := range d.Diff.Hunks {
					if h.LineIdx == d.DiffCursor && h.NewStart > 0 {
						line = h.NewStart
						break
					}
				}
			}
		}
		return relPath, line, strings.HasSuffix(strings.TrimSpace(relPath), "/")
	}
	if d.Focus == int(ui.DrawerFocusDetail) && d.PreviewPath != "" {
		return d.PreviewPath, d.PreviewCursor, false
	}
	if d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
		e := d.TreeEntries[d.FileSelected]
		if !e.IsDir && e.RelPath == d.PreviewPath && d.PreviewCursor > 0 && d.Focus == int(ui.DrawerFocusDetail) {
			return e.RelPath, d.PreviewCursor, false
		}
		return e.RelPath, 0, e.IsDir
	}
	if d.PreviewPath != "" {
		return d.PreviewPath, d.PreviewCursor, false
	}
	return "", 0, false
}

func (a *App) insertDrawerAgentRef(ctx context.Context) {
	relPath, line, _ := a.selectedDrawerFileAndLine()
	if relPath == "" {
		a.state.SetToast("No file selected", true, 1800*time.Millisecond)
		return
	}
	loc, pane, ok := a.targetTerminalPane()
	if !ok || pane == nil {
		a.state.SetToast("No terminal in this workspace", true, 1800*time.Millisecond)
		return
	}
	ref := workspace.FormatAgentRef(relPath, line, 0)
	a.bracketPasteToPane(pane.ID, ref+" ")
	if _, _, fp := a.state.FocusedPane(); fp != nil && fp.IsWidget() {
		a.state.FocusLocation(loc)
	}
	a.returnFocusToTerminal()
	if a.geom.IsMobile {
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
	}
	a.recomputeAndSync(ctx)
	a.state.SetToast("Inserted "+ref, false, 1800*time.Millisecond)
}

func putTimeoutForBytes(n int) time.Duration {
	extra := time.Duration(n/(1<<20)) * 10 * time.Second
	d := 20*time.Second + extra
	if d > 90*time.Second {
		d = 90 * time.Second
	}
	return d
}

func formatPutPastePath(p string) string {
	if strings.ContainsAny(p, " \t") {
		return posixQuoteArg(p)
	}
	return p
}

func readBoundedLocalRootFile(rootDir, relPath string, maxBytes int) ([]byte, error) {
	cleanRoot := filepath.Clean(rootDir)
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	relOS := filepath.FromSlash(relPath)
	// Pre-stat before opening so FIFOs/named pipes cannot block the goroutine.
	preInfo, err := root.Stat(relOS)
	if err != nil {
		return nil, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", relPath)
	}
	if preInfo.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("file exceeds 8 MB put limit (%s)", ui.FormatByteSize(preInfo.Size()))
	}

	f, err := root.Open(relOS)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", relPath)
	}
	if fi.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("file exceeds 8 MB put limit (%s)", ui.FormatByteSize(fi.Size()))
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("file exceeds 8 MB put limit")
	}
	return data, nil
}

// putDrawerFileToPane uploads the selected local Files-drawer file beside the focused
// terminal via hc terminal.put and pastes the resulting path into the pane.
func (a *App) putDrawerFileToPane(ctx context.Context) {
	d := &a.state.Drawer
	if d.Machine != "" {
		a.state.SetToast("File is already on remote host — press @ to insert its path", false, 2500*time.Millisecond)
		return
	}
	relPath, _, isDir := a.selectedDrawerFileAndLine()
	if relPath == "" || isDir {
		a.state.SetToast("Select a file to send to pane", true, 2*time.Second)
		return
	}
	rootDir := strings.TrimSpace(d.RootDir)
	if d.Tab == int(ui.DrawerTabChanges) && strings.TrimSpace(d.Repo.Root) != "" {
		rootDir = strings.TrimSpace(d.Repo.Root)
	}
	if rootDir == "" {
		a.state.SetToast("No workspace directory loaded", true, 2*time.Second)
		return
	}
	loc, pane, ok := a.targetTerminalPane()
	if !ok || pane == nil || pane.TerminalAddr == "" {
		a.state.SetToast("No terminal in this workspace", true, 2*time.Second)
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	paneID := pane.ID
	addr := pane.TerminalAddr
	name := filepath.Base(filepath.FromSlash(relPath))
	a.state.SetToast("Sending "+name+" to pane…", false, 2500*time.Millisecond)

	parentCtx := a.bgCtx()
	go func() {
		data, err := readBoundedLocalRootFile(rootDir, relPath, hc.MaxPutBytes)
		if err != nil {
			a.post(func() {
				a.reportRuntimeError("put", "Send file failed: "+err.Error(), err, 3500*time.Millisecond)
				a.markDirty()
			})
			return
		}
		pctx, cancel := context.WithTimeout(parentCtx, putTimeoutForBytes(len(data)))
		defer cancel()
		res, err := c.PutTerminal(pctx, addr, name, data)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("put", "Send file failed: "+err.Error(), err, 3500*time.Millisecond)
			} else {
				a.bracketPasteToPane(paneID, formatPutPastePath(res.Path)+" ")
				if _, _, fp := a.state.FocusedPane(); fp != nil && fp.IsWidget() {
					a.state.FocusLocation(loc)
				}
				a.returnFocusToTerminal()
				if a.geom.IsMobile {
					a.state.Drawer.Open = false
					a.state.Drawer.ShowDetail = false
				}
				a.recomputeAndSync(a.bgCtx())
				a.state.SetToast("Sent "+name+" to pane", false, 2200*time.Millisecond)
			}
			a.markDirty()
		})
	}()
}

// openPutFileModal opens a path input dialog to upload any local file to the focused pane via hc terminal.put.
func (a *App) openPutFileModal() {
	_, pane, ok := a.targetTerminalPane()
	if !ok || pane == nil || pane.TerminalAddr == "" {
		a.state.SetToast("No terminal in this workspace", true, 2200*time.Millisecond)
		return
	}
	name := pane.TerminalAddr
	if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
		name = t.DisplayName()
	}
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Send File (hc put) · " + name,
		Prompt:      "Local file path to upload (max 8 MB):",
		InputAction: state.InputPutFile,
		TargetAddr:  pane.TerminalAddr,
		TargetPane:  pane.ID,
		Extra:       name,
	}
}

func (a *App) putLocalFileToPane(rawPath string, paneID layout.PaneID, addr string) {
	p := strings.TrimSpace(rawPath)
	if p == "" || addr == "" {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	} else if !filepath.IsAbs(p) {
		if ws := a.state.CurrentWorkspace(); ws != nil && ws.Machine == "" && ws.Cwd != "" {
			p = filepath.Join(ws.Cwd, p)
		} else if a.opts.InitialCwd != "" {
			p = filepath.Join(a.opts.InitialCwd, p)
		}
	}
	p = filepath.Clean(p)
	name := filepath.Base(p)
	a.state.SetToast("Sending "+name+" to pane…", false, 2500*time.Millisecond)

	parentCtx := a.bgCtx()
	go func() {
		// Pre-stat before opening so FIFOs/named pipes cannot block the goroutine.
		preInfo, serr := os.Stat(p)
		if serr != nil || !preInfo.Mode().IsRegular() || preInfo.Size() > hc.MaxPutBytes {
			msg := "cannot read file"
			if serr != nil {
				msg = serr.Error()
			} else if !preInfo.Mode().IsRegular() {
				msg = fmt.Sprintf("%q is not a regular file", name)
			} else {
				msg = fmt.Sprintf("file exceeds 8 MB put limit (%s)", ui.FormatByteSize(preInfo.Size()))
			}
			a.post(func() {
				a.reportRuntimeError("put", "Send file failed: "+msg, serr, 3500*time.Millisecond)
				a.markDirty()
			})
			return
		}
		f, err := os.Open(p)
		if err != nil {
			a.post(func() {
				a.reportRuntimeError("put", "Send file failed: "+err.Error(), err, 3500*time.Millisecond)
				a.markDirty()
			})
			return
		}
		fi, serr := f.Stat()
		if serr != nil || !fi.Mode().IsRegular() || fi.Size() > hc.MaxPutBytes {
			_ = f.Close()
			msg := "cannot read file"
			if serr != nil {
				msg = serr.Error()
			} else if !fi.Mode().IsRegular() {
				msg = fmt.Sprintf("%q is not a regular file", name)
			} else {
				msg = fmt.Sprintf("file exceeds 8 MB put limit (%s)", ui.FormatByteSize(fi.Size()))
			}
			a.post(func() {
				a.reportRuntimeError("put", "Send file failed: "+msg, serr, 3500*time.Millisecond)
				a.markDirty()
			})
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(f, hc.MaxPutBytes+1))
		_ = f.Close()
		if rerr != nil || len(data) > hc.MaxPutBytes {
			msg := "file exceeds 8 MB put limit"
			if rerr != nil {
				msg = rerr.Error()
			}
			a.post(func() {
				a.reportRuntimeError("put", "Send file failed: "+msg, rerr, 3500*time.Millisecond)
				a.markDirty()
			})
			return
		}
		pctx, cancel := context.WithTimeout(parentCtx, putTimeoutForBytes(len(data)))
		defer cancel()
		res, perr := c.PutTerminal(pctx, addr, name, data)
		a.post(func() {
			if perr != nil {
				a.reportRuntimeError("put", "Send file failed: "+perr.Error(), perr, 3500*time.Millisecond)
			} else {
				a.bracketPasteToPane(paneID, formatPutPastePath(res.Path)+" ")
				a.state.SetToast("Sent "+name+" to pane", false, 2200*time.Millisecond)
			}
			a.markDirty()
		})
	}()
}

func (a *App) openDrawerInEditor(ctx context.Context) {
	relPath, line, isDir := a.selectedDrawerFileAndLine()
	if relPath == "" || isDir {
		a.state.SetToast("Select a file to open in $EDITOR", true, 1800*time.Millisecond)
		return
	}
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		return
	}
	rootDir := a.state.Drawer.RootDir
	if a.state.Drawer.Tab == int(ui.DrawerTabChanges) && a.state.Drawer.Repo.Root != "" {
		rootDir = a.state.Drawer.Repo.Root
	}
	if rootDir == "" {
		rootDir = ws.Cwd
	}
	a.openPathInEditorTab(ctx, rootDir, relPath, ws.Machine, line)
}

func (a *App) openDrawerInSystemApp() {
	relPath, _, isDir := a.selectedDrawerFileAndLine()
	if relPath == "" || isDir {
		a.state.SetToast("Select a file to open in the system application", true, 1800*time.Millisecond)
		return
	}
	ws := a.state.CurrentWorkspace()
	machine := a.state.Drawer.Machine
	if machine == "" && ws != nil {
		machine = ws.Machine
	}
	if machine != "" {
		a.state.SetToast("Remote file — cannot open locally in a system app", true, 2500*time.Millisecond)
		return
	}
	rootDir := a.state.Drawer.RootDir
	if a.state.Drawer.Tab == int(ui.DrawerTabChanges) && a.state.Drawer.Repo.Root != "" {
		rootDir = a.state.Drawer.Repo.Root
	}
	if rootDir == "" && ws != nil {
		rootDir = ws.Cwd
	}
	if rootDir == "" {
		a.state.SetToast("No workspace directory available", true, 2000*time.Millisecond)
		return
	}
	cleanRoot := filepath.Clean(rootDir)
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		a.reportRuntimeError("open", "Open failed: "+err.Error(), err, 3*time.Second)
		return
	}
	defer root.Close()
	relOS := filepath.FromSlash(relPath)
	f, err := root.Open(relOS)
	if err != nil {
		a.reportRuntimeError("open", "Open failed: "+err.Error(), err, 3*time.Second)
		return
	}
	_ = f.Close()

	absPath := filepath.Join(cleanRoot, relOS)
	if err := a.openExternalPath(absPath, "Open failed"); err != nil {
		a.reportRuntimeError("open", "Open failed: "+err.Error(), err, 3*time.Second)
		return
	}
	a.state.SetToast("Opened "+filepath.Base(relOS)+" in system app", false, 2*time.Second)
}

// splitEditorCommand splits an $EDITOR / $VISUAL command string respecting POSIX
// single/double quotes and backslash escapes, falling back to ["vi"] when empty.
func splitEditorCommand(raw string) []string {
	return config.SplitEditorCommand(raw)
}

func safeEditorFileArg(relPath string) string {
	return config.SafeEditorFileArg(relPath)
}

func buildEditorArgv(parts []string, filePath string, line int) []string {
	return config.BuildEditorArgv(parts, filePath, line)
}

// resolveLocalEditorArgv resolves a bare command name in parts[0] via lookPath
// for local workspaces (machine == "") so editors on the user's shell PATH (e.g.
// /opt/homebrew/bin/nvim on Apple Silicon macOS) launch even when herdr-core runs
// with a minimal launchd PATH. Remote workspaces keep the bare command untouched.
func resolveLocalEditorArgv(parts []string, machine string, lookPath func(string) (string, error)) []string {
	if len(parts) == 0 || machine != "" || strings.TrimSpace(parts[0]) == "" {
		return parts
	}
	if strings.ContainsAny(parts[0], `/\`) {
		return parts
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	resolved, err := lookPath(parts[0])
	if err != nil || strings.TrimSpace(resolved) == "" {
		return parts
	}
	out := make([]string, len(parts))
	copy(out, parts)
	out[0] = resolved
	return out
}

func (a *App) openPathInEditorTab(ctx context.Context, rootDir, relPath, machine string, line int) {
	ws := a.state.CurrentWorkspace()
	if ws == nil || relPath == "" {
		return
	}
	editor := strings.TrimSpace(a.cfg.Editor)
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("VISUAL"))
	}
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	parts := resolveLocalEditorArgv(splitEditorCommand(editor), machine, exec.LookPath)
	argv := buildEditorArgv(parts, relPath, line)

	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(machine)
	}
	tabID := a.state.NewSharedTabID(machine)
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, rootDir, machine, ws.SourceSpaceID, tabID, argv, "", cols, rows)
	if err != nil {
		msg := fmt.Sprintf("open editor failed (%s): %s", argv[0], err.Error())
		a.reportRuntimeError("editor", msg, err, 4*time.Second)
		return
	}
	tabName := filepath.Base(relPath)
	tab, _ := a.state.AddTabWithFocus(a.state.ActiveWorkspace, tabName, t.Address, true)
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.returnFocusToTerminal()
	if a.geom.IsMobile {
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
	a.state.SetToast("Opened "+relPath+" in "+filepath.Base(parts[0]), false, 1800*time.Millisecond)
}

func (a *App) activateDrawerListItem(ctx context.Context, fromMouse bool) {
	d := &a.state.Drawer
	if d.Tab == int(ui.DrawerTabFiles) {
		if d.FileSelected < 0 || d.FileSelected >= len(d.TreeEntries) {
			return
		}
		entry := d.TreeEntries[d.FileSelected]
		if entry.IsDir {
			if d.ExpandedDirs == nil {
				d.ExpandedDirs = make(map[string]bool)
			}
			d.ExpandedDirs[entry.RelPath] = !d.ExpandedDirs[entry.RelPath]
			a.rebuildDrawerTreeEntries()
			return
		}
		// Drill into file preview (full-panel on narrow/mobile, auto side-by-side on wide >= 72 cols).
		a.loadDrawerPreview(ctx, entry.RelPath, true)
		return
	}

	// Changes tab: History row action or Working diff drill-in.
	if d.HistoryMode {
		a.activateHistoryRow(ctx)
		return
	}
	if d.ChangeSelected < 0 || d.ChangeSelected >= len(d.Repo.Files) {
		return
	}
	cf := d.Repo.Files[d.ChangeSelected]
	d.ShowDetail = true
	d.Focus = int(ui.DrawerFocusDetail)
	a.loadDrawerDiff(ctx, cf, d.ShowStaged)
}

func (a *App) handleDrawerKey(ctx context.Context, ev *tcell.EventKey) {
	d := &a.state.Drawer
	if !d.Open {
		a.returnFocusToTerminal()
		return
	}

	// Allow prefix key even while focused in drawer so ctrl+b f/d/q/etc. work seamlessly.
	if a.keymap.MatchesPrefix(ev) {
		a.enterPrefixMode()
		return
	}

	// Filter input mode (Files tab or Changes History sub-mode).
	if d.Focus == int(ui.DrawerFocusFilter) {
		if d.Tab == int(ui.DrawerTabChanges) && d.HistoryMode {
			switch ev.Key() {
			case tcell.KeyEscape:
				if d.HistoryFilter != "" {
					d.HistoryFilter = ""
					a.clampHistorySelection()
				}
				d.Focus = int(ui.DrawerFocusList)
			case tcell.KeyEnter, tcell.KeyDown, tcell.KeyTab:
				d.Focus = int(ui.DrawerFocusList)
				a.clampHistorySelection()
			case tcell.KeyBackspace, tcell.KeyBackspace2:
				runes := []rune(d.HistoryFilter)
				if len(runes) > 0 {
					d.HistoryFilter = string(runes[:len(runes)-1])
					a.clampHistorySelection()
				}
			case tcell.KeyCtrlU:
				if d.HistoryFilter != "" {
					d.HistoryFilter = ""
					a.clampHistorySelection()
				}
			case tcell.KeyRune:
				d.HistoryFilter += string(ev.Rune())
				a.clampHistorySelection()
			}
			return
		}
		switch ev.Key() {
		case tcell.KeyEscape:
			if d.Filter != "" {
				d.Filter = ""
				a.rebuildDrawerTreeEntries()
			}
			d.Focus = int(ui.DrawerFocusList)
		case tcell.KeyEnter, tcell.KeyDown, tcell.KeyTab:
			d.Focus = int(ui.DrawerFocusList)
			a.ensureSelectedDrawerDetail(ctx)
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(d.Filter)
			if len(runes) > 0 {
				d.Filter = string(runes[:len(runes)-1])
				a.rebuildDrawerTreeEntries()
			}
		case tcell.KeyCtrlU:
			if d.Filter != "" {
				d.Filter = ""
				a.rebuildDrawerTreeEntries()
			}
		case tcell.KeyRune:
			d.Filter += string(ev.Rune())
			a.rebuildDrawerTreeEntries()
		}
		return
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		if d.ShowDetail {
			d.ShowDetail = false
			d.Focus = int(ui.DrawerFocusList)
		} else if a.state.EffectivePanelZoom() == "drawer" {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
		} else if a.geom.IsMobile {
			a.closeDrawer(ctx)
		} else {
			// Return keyboard focus to last terminal while keeping desktop panel docked open.
			if !a.focusLastTerminalPane(ctx) {
				a.returnFocusToTerminal()
				a.recomputeAndSync(ctx)
			}
		}
		return

	case tcell.KeyTab, tcell.KeyBacktab:
		if d.ShowDetail {
			if !a.geom.IsMobile && !a.geom.Drawer.DetailRect.Empty() && (!a.geom.Drawer.FilesListRect.Empty() || !a.geom.Drawer.ChangesListRect.Empty()) {
				// Side-by-side detail: toggle focus between List and Detail.
				if d.Focus == int(ui.DrawerFocusDetail) {
					d.Focus = int(ui.DrawerFocusList)
				} else {
					d.Focus = int(ui.DrawerFocusDetail)
				}
			} else {
				// Narrow/mobile drill-in: Tab returns to list.
				d.ShowDetail = false
				d.Focus = int(ui.DrawerFocusList)
			}
		} else {
			// Mirror SPACES <-> HERD Tab switching: flip between FILES and CHANGES!
			if d.Tab == int(ui.DrawerTabFiles) {
				d.Tab = int(ui.DrawerTabChanges)
				a.syncDrawerChangesIfStale(ctx)
			} else {
				d.Tab = int(ui.DrawerTabFiles)
			}
			d.Focus = int(ui.DrawerFocusList)
		}
		return

	case tcell.KeyUp:
		a.moveDrawerCursor(ctx, -1)
		return
	case tcell.KeyDown:
		a.moveDrawerCursor(ctx, 1)
		return
	case tcell.KeyPgUp, tcell.KeyCtrlU:
		a.moveDrawerCursor(ctx, -10)
		return
	case tcell.KeyPgDn, tcell.KeyCtrlD:
		a.moveDrawerCursor(ctx, 10)
		return
	case tcell.KeyHome:
		a.moveDrawerCursor(ctx, -1000000)
		return
	case tcell.KeyEnd:
		a.moveDrawerCursor(ctx, 1000000)
		return
	case tcell.KeyEnter:
		if d.Focus == int(ui.DrawerFocusList) {
			a.activateDrawerListItem(ctx, false)
		} else {
			a.insertDrawerAgentRef(ctx)
		}
		return
	case tcell.KeyRight:
		if d.Focus == int(ui.DrawerFocusList) {
			a.activateDrawerListItem(ctx, false)
		} else if d.Focus == int(ui.DrawerFocusDetail) && !d.EffectivePreviewWrap(a.geom.IsMobile) {
			a.scrollDrawerPreviewHorizontal(4)
		}
		return
	case tcell.KeyLeft:
		if d.Focus == int(ui.DrawerFocusDetail) {
			curCol := d.PreviewColScroll
			if d.Tab == int(ui.DrawerTabChanges) {
				curCol = d.DiffColScroll
			}
			if !d.EffectivePreviewWrap(a.geom.IsMobile) && curCol > 0 {
				a.scrollDrawerPreviewHorizontal(-4)
				return
			}
			d.Focus = int(ui.DrawerFocusList)
			if a.geom.IsMobile {
				d.ShowDetail = false
			}
		} else if d.Tab == int(ui.DrawerTabChanges) && d.HistoryMode {
			rows := d.HistoryRows()
			if d.HistorySelected >= 0 && d.HistorySelected < len(rows) {
				r := rows[d.HistorySelected]
				if r.Kind == workspace.HistoryRowCommit && r.Expanded {
					d.HistoryExpanded[r.Commit.OID] = false
					a.clampHistorySelection()
				} else if r.Kind != workspace.HistoryRowCommit && r.Commit.OID != "" {
					for i := d.HistorySelected - 1; i >= 0; i-- {
						if rows[i].Kind == workspace.HistoryRowCommit && rows[i].Commit.OID == r.Commit.OID {
							d.HistorySelected = i
							a.ensureHistoryRowVisible(len(rows))
							break
						}
					}
				}
			}
		} else if d.Tab == int(ui.DrawerTabFiles) && d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
			e := d.TreeEntries[d.FileSelected]
			if e.IsDir && e.Expanded {
				d.ExpandedDirs[e.RelPath] = false
				a.rebuildDrawerTreeEntries()
			} else if idx := strings.LastIndexByte(e.RelPath, '/'); idx > 0 {
				parent := e.RelPath[:idx]
				for i, cand := range d.TreeEntries {
					if cand.RelPath == parent {
						d.FileSelected = i
						a.ensureDrawerListVisible()
						break
					}
				}
			}
		}
		return
	}

	if ev.Key() != tcell.KeyRune {
		return
	}
	switch ev.Rune() {
	case 'q':
		a.closeDrawer(ctx)
		if !a.focusLastTerminalPane(ctx) {
			a.returnFocusToTerminal()
			a.recomputeAndSync(ctx)
		}
	case '1':
		d.Tab = int(ui.DrawerTabFiles)
		d.Focus = int(ui.DrawerFocusList)
		if a.geom.IsMobile {
			d.ShowDetail = false
		}
		a.ensureSelectedDrawerDetail(ctx)
	case '2':
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
		if a.geom.IsMobile {
			d.ShowDetail = false
		}
		a.syncDrawerChangesIfStale(ctx)
		a.ensureSelectedDrawerDetail(ctx)
	case 'j':
		a.moveDrawerCursor(ctx, 1)
	case 'k':
		a.moveDrawerCursor(ctx, -1)
	case 'g':
		a.moveDrawerCursor(ctx, -1000000)
	case 'G':
		a.moveDrawerCursor(ctx, 1000000)
	case 'l', ' ':
		if d.Focus == int(ui.DrawerFocusList) {
			a.activateDrawerListItem(ctx, false)
		} else if ev.Rune() == 'l' && d.Focus == int(ui.DrawerFocusDetail) && !d.EffectivePreviewWrap(a.geom.IsMobile) {
			a.scrollDrawerPreviewHorizontal(4)
		}
	case 'h':
		if d.Focus == int(ui.DrawerFocusDetail) {
			curCol := d.PreviewColScroll
			if d.Tab == int(ui.DrawerTabChanges) {
				curCol = d.DiffColScroll
			}
			if !d.EffectivePreviewWrap(a.geom.IsMobile) && curCol > 0 {
				a.scrollDrawerPreviewHorizontal(-4)
				return
			}
			d.Focus = int(ui.DrawerFocusList)
			if a.geom.IsMobile {
				d.ShowDetail = false
			}
		} else if d.Tab == int(ui.DrawerTabChanges) && d.HistoryMode {
			rows := d.HistoryRows()
			if d.HistorySelected >= 0 && d.HistorySelected < len(rows) {
				r := rows[d.HistorySelected]
				if r.Kind == workspace.HistoryRowCommit && r.Expanded {
					d.HistoryExpanded[r.Commit.OID] = false
					a.clampHistorySelection()
				} else if r.Kind != workspace.HistoryRowCommit && r.Commit.OID != "" {
					for i := d.HistorySelected - 1; i >= 0; i-- {
						if rows[i].Kind == workspace.HistoryRowCommit && rows[i].Commit.OID == r.Commit.OID {
							d.HistorySelected = i
							a.ensureHistoryRowVisible(len(rows))
							break
						}
					}
				}
			}
		} else if d.Tab == int(ui.DrawerTabFiles) && d.FileSelected >= 0 && d.FileSelected < len(d.TreeEntries) {
			e := d.TreeEntries[d.FileSelected]
			if e.IsDir && e.Expanded {
				d.ExpandedDirs[e.RelPath] = false
				a.rebuildDrawerTreeEntries()
			}
		}
	case '0', '^':
		if d.Focus == int(ui.DrawerFocusDetail) && !d.EffectivePreviewWrap(a.geom.IsMobile) {
			if d.Tab == int(ui.DrawerTabChanges) {
				d.DiffColScroll = 0
			} else {
				d.PreviewColScroll = 0
			}
		}
	case '$':
		if d.Focus == int(ui.DrawerFocusDetail) && !d.EffectivePreviewWrap(a.geom.IsMobile) {
			a.scrollDrawerPreviewHorizontal(1000000)
		}
	case 'w':
		if d.ShowDetail && ((d.Tab == int(ui.DrawerTabFiles) && d.Preview != nil && !d.Preview.Binary && d.Preview.Image == nil) ||
			(d.Tab == int(ui.DrawerTabChanges) && d.Diff != nil && !d.Diff.Binary)) {
			a.toggleDrawerPreviewWrap()
		}
	case '/':
		if d.Tab == int(ui.DrawerTabFiles) || (d.Tab == int(ui.DrawerTabChanges) && d.HistoryMode) {
			if a.geom.IsMobile {
				d.ShowDetail = false
			}
			d.Focus = int(ui.DrawerFocusFilter)
		}
	case 'H':
		a.toggleDrawerHistory(ctx, !d.HistoryMode)
	case '.':
		if d.Tab == int(ui.DrawerTabFiles) {
			d.IncludeHidden = !d.IncludeHidden
			a.refreshDrawer(ctx, false)
		}
	case 'r':
		a.refreshDrawer(ctx, false)
	case 'm', 'v':
		a.toggleDrawerPanelMode(ctx)
	case 's':
		if d.Tab == int(ui.DrawerTabChanges) && !d.HistoryMode {
			a.toggleStageSelectedChange(ctx, nil)
		}
	case 'S':
		if d.Tab == int(ui.DrawerTabChanges) && !d.HistoryMode {
			d.ShowStaged = !d.ShowStaged
			a.ensureSelectedDrawerDetail(ctx)
		}
	case ']':
		if d.Tab == int(ui.DrawerTabChanges) {
			a.jumpDrawerHunk(1)
		}
	case '[':
		if d.Tab == int(ui.DrawerTabChanges) {
			a.jumpDrawerHunk(-1)
		}
	case '@':
		a.insertDrawerAgentRef(ctx)
	case 'p':
		a.putDrawerFileToPane(ctx)
	case 'e':
		a.openDrawerInEditor(ctx)
	case 'O':
		a.openDrawerInSystemApp()
	case 'z':
		if !a.geom.IsMobile {
			a.setPanelZoom(ctx, "drawer", "toggle")
		}
	}
}

func (a *App) moveDrawerCursor(ctx context.Context, delta int) {
	d := &a.state.Drawer
	if d.Focus == int(ui.DrawerFocusDetail) {
		if d.Tab == int(ui.DrawerTabFiles) {
			if d.Preview == nil || len(d.Preview.Lines) == 0 {
				return
			}
			if d.PreviewCursor <= 0 {
				d.PreviewCursor = 1
			} else {
				d.PreviewCursor += delta
			}
			if d.PreviewCursor < 1 {
				d.PreviewCursor = 1
			}
			if d.PreviewCursor > len(d.Preview.Lines) {
				d.PreviewCursor = len(d.Preview.Lines)
			}
			a.ensureDrawerDetailCursorVisible()
		} else {
			if d.Diff == nil || len(d.Diff.Lines) == 0 {
				return
			}
			if d.DiffCursor < 0 {
				d.DiffCursor = 0
			} else {
				d.DiffCursor += delta
			}
			if d.DiffCursor < 0 {
				d.DiffCursor = 0
			}
			if d.DiffCursor >= len(d.Diff.Lines) {
				d.DiffCursor = len(d.Diff.Lines) - 1
			}
			a.ensureDrawerDetailCursorVisible()
		}
		return
	}

	if d.Tab == int(ui.DrawerTabFiles) {
		if len(d.TreeEntries) == 0 {
			return
		}
		prev := d.FileSelected
		d.FileSelected += delta
		a.clampDrawerSelections()
		if d.FileSelected != prev && d.ShowDetail && !a.geom.IsMobile {
			e := d.TreeEntries[d.FileSelected]
			if !e.IsDir {
				a.loadDrawerPreview(ctx, e.RelPath, false)
			}
		}
	} else if d.HistoryMode {
		rows := d.HistoryRows()
		if len(rows) == 0 {
			return
		}
		d.HistorySelected += delta
		a.clampHistorySelection()
	} else {
		if len(d.Repo.Files) == 0 {
			return
		}
		prev := d.ChangeSelected
		d.ChangeSelected += delta
		a.clampDrawerSelections()
		if d.ChangeSelected != prev && d.ShowDetail && !a.geom.IsMobile {
			a.loadDrawerDiff(ctx, d.Repo.Files[d.ChangeSelected], d.ShowStaged)
		}
	}
}

func (a *App) handleDrawerMouse(ctx context.Context, x, y int, allowDrag bool) bool {
	if !a.geom.DrawerOpen || a.geom.Drawer.Rect.Empty() {
		return false
	}
	dg := a.geom.Drawer
	effY := y
	headerAboveBox := !a.geom.IsMobile && dg.ResizeMinY == dg.Rect.Y+1
	if headerAboveBox && y == 0 && dg.Rect.Y == 1 && x >= dg.Rect.X && x < dg.Rect.X+dg.Rect.W {
		effY = 1
	}
	if !dg.Rect.Contains(x, effY) {
		return false
	}
	d := &a.state.Drawer

	// 1. Desktop outer dock border drag resize (Left/Right width or Top/Bottom height).
	if allowDrag {
		resizeMinY := dg.ResizeMinY
		if resizeMinY < dg.Rect.Y {
			resizeMinY = dg.Rect.Y
		}
		if dg.ResizeX >= 0 && x == dg.ResizeX && y >= resizeMinY && y < dg.Rect.Y+dg.Rect.H && y != dg.SplitHeaderY {
			prevW := a.state.Drawer.Width
			if prevW < drawerMinWidth {
				prevW = 44
			}
			a.drag = mouseDragState{kind: dragDrawerWidth, preCollapseSize: prevW}
			return true
		}
		if dg.ResizeY >= 0 && y == dg.ResizeY && x >= dg.Rect.X && x < dg.Rect.X+dg.Rect.W {
			prevH := a.state.Drawer.Height
			if prevH < drawerMinHeight {
				prevH = 14
			}
			a.drag = mouseDragState{kind: dragDrawerHeight, preCollapseSize: prevH}
			return true
		}
	}

	wasDrawer := a.state.IsDrawerFocused()
	prevDock := a.state.FocusedDockPane
	prevTab := d.Tab
	dockID := state.DockFilesPaneID
	if d.Tab == int(ui.DrawerTabChanges) {
		dockID = state.DockChangesPaneID
	}
	a.state.FocusDockPane(dockID)
	defer func() {
		if a.state.IsDrawerFocused() && (!wasDrawer || a.state.FocusedDockPane != prevDock || d.Tab != prevTab) {
			a.recomputeAndSync(ctx)
		}
	}()

	// 2. Clickable header/context/action buttons (checked BEFORE divider drag so divider chips work!).
	btnX := x
	if headerAboveBox && effY == dg.Rect.Y && x == dg.Rect.X {
		btnX = dg.Rect.X + 1
	}
	for _, b := range dg.Buttons {
		if !b.Rect.Contains(btnX, effY) {
			continue
		}
		switch b.ID {
		case "tab:files":
			d.Tab = int(ui.DrawerTabFiles)
			d.Focus = int(ui.DrawerFocusList)
			d.ShowDetail = false
			a.state.FocusDockPane(state.DockFilesPaneID)
		case "tab:changes":
			d.Tab = int(ui.DrawerTabChanges)
			d.Focus = int(ui.DrawerFocusList)
			d.ShowDetail = false
			a.state.FocusDockPane(state.DockChangesPaneID)
			a.syncDrawerChangesIfStale(ctx)
		case "mode:toggle":
			a.toggleDrawerPanelMode(ctx)
		case "menu":
			a.openRightDrawerMenuModal()
			a.anchorModalDesktop(b.Rect.X+b.Rect.W/2, b.Rect.Y)
			a.modalMouseDown = true
		case "close":
			a.closeDrawer(ctx)
		case "zoom":
			if !a.geom.IsMobile {
				a.setPanelZoom(ctx, "drawer", "toggle")
			}
		case "refresh":
			a.refreshDrawer(ctx, false)
		case "filter":
			d.Tab = int(ui.DrawerTabFiles)
			d.Focus = int(ui.DrawerFocusFilter)
		case "hidden":
			d.IncludeHidden = !d.IncludeHidden
			a.refreshDrawer(ctx, false)
		case "back":
			d.ShowDetail = false
			d.Focus = int(ui.DrawerFocusList)
		case "diff:unstaged":
			d.Tab = int(ui.DrawerTabChanges)
			d.ShowStaged = false
			a.ensureSelectedDrawerDetail(ctx)
		case "diff:staged":
			d.Tab = int(ui.DrawerTabChanges)
			d.ShowStaged = true
			a.ensureSelectedDrawerDetail(ctx)
		case "hist:toggle":
			a.toggleDrawerHistory(ctx, !d.HistoryMode)
		case "hist:working":
			a.toggleDrawerHistory(ctx, false)
		case "hist:history":
			a.toggleDrawerHistory(ctx, true)
		case "hist:filter":
			d.Tab = int(ui.DrawerTabChanges)
			if !d.HistoryMode {
				a.toggleDrawerHistory(ctx, true)
			}
			if a.geom.IsMobile {
				d.ShowDetail = false
			}
			d.Focus = int(ui.DrawerFocusFilter)
		case "stage":
			f := false
			a.toggleStageSelectedChange(ctx, &f)
		case "unstage":
			t := true
			a.toggleStageSelectedChange(ctx, &t)
		case "hunk:prev":
			a.jumpDrawerHunk(-1)
		case "hunk:next":
			a.jumpDrawerHunk(1)
		case "ref":
			a.insertDrawerAgentRef(ctx)
		case "put":
			a.putDrawerFileToPane(ctx)
		case "edit":
			a.openDrawerInEditor(ctx)
		case "wrap":
			a.toggleDrawerPreviewWrap()
		case "hscroll:left":
			d.Focus = int(ui.DrawerFocusDetail)
			a.scrollDrawerPreviewHorizontal(-8)
		case "hscroll:right":
			d.Focus = int(ui.DrawerFocusDetail)
			a.scrollDrawerPreviewHorizontal(8)
		case "open":
			a.openDrawerInSystemApp()
		}
		return true
	}

	// 2a. Horizontal scrollbar track click / drag inside file preview detail.
	if !dg.HScrollRect.Empty() && dg.HScrollRect.Contains(x, y) {
		d.Focus = int(ui.DrawerFocusDetail)
		a.scrubDrawerPreviewHorizontal(x)
		if allowDrag {
			a.drag = mouseDragState{kind: dragDrawerHScroll}
		}
		return true
	}

	// 2b. Draggable split divider between FILES and CHANGES (mirrors SPACES/HERD divider!).
	if !dg.DividerRect.Empty() && dg.DividerRect.Contains(x, y) {
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
		if allowDrag {
			a.drag = mouseDragState{kind: dragDrawerDivider}
		}
		return true
	}

	// 3. FILES list rows.
	for _, hit := range dg.FilesRows {
		if !hit.Rect.Contains(x, y) {
			continue
		}
		d.Tab = int(ui.DrawerTabFiles)
		d.Focus = int(ui.DrawerFocusList)
		if hit.Index >= 0 && hit.Index < len(d.TreeEntries) {
			d.FileSelected = hit.Index
			a.activateDrawerListItem(ctx, true)
		}
		return true
	}

	// 4. CHANGES list rows.
	for _, hit := range dg.ChangesRows {
		if !hit.Rect.Contains(x, y) {
			continue
		}
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
		if d.HistoryMode {
			if hit.Index >= 0 && hit.Index < len(d.HistoryRows()) {
				d.HistorySelected = hit.Index
				a.activateHistoryRow(ctx)
			}
		} else if hit.Index >= 0 && hit.Index < len(d.Repo.Files) {
			d.ChangeSelected = hit.Index
			a.activateDrawerListItem(ctx, true)
		}
		return true
	}

	// 5. Fallback ListRows (legacy tabbed path).
	for _, hit := range dg.ListRows {
		if !hit.Rect.Contains(x, y) {
			continue
		}
		d.Focus = int(ui.DrawerFocusList)
		if d.Tab == int(ui.DrawerTabFiles) {
			if hit.Index >= 0 && hit.Index < len(d.TreeEntries) {
				d.FileSelected = hit.Index
				a.activateDrawerListItem(ctx, true)
			}
		} else {
			if d.HistoryMode {
				if hit.Index >= 0 && hit.Index < len(d.HistoryRows()) {
					d.HistorySelected = hit.Index
					a.activateHistoryRow(ctx)
				}
			} else if hit.Index >= 0 && hit.Index < len(d.Repo.Files) {
				d.ChangeSelected = hit.Index
				a.activateDrawerListItem(ctx, true)
			}
		}
		return true
	}

	// 6. Detail row click (select preview/diff line for @file:line or $EDITOR).
	for _, hit := range dg.DetailRows {
		if !hit.Rect.Contains(x, y) {
			continue
		}
		d.Focus = int(ui.DrawerFocusDetail)
		if d.Tab == int(ui.DrawerTabFiles) {
			d.PreviewCursor = hit.Index + 1
		} else {
			d.DiffCursor = hit.Index
		}
		return true
	}

	// 7. Catch-all click on section headers or empty area inside FILES / CHANGES / Detail focuses that section.
	switch {
	case !dg.DetailRect.Empty() && dg.DetailRect.Contains(x, y):
		d.Focus = int(ui.DrawerFocusDetail)
	case !dg.ChangesListRect.Empty() && dg.ChangesListRect.Contains(x, y):
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
	case !dg.FilesListRect.Empty() && dg.FilesListRect.Contains(x, y):
		d.Tab = int(ui.DrawerTabFiles)
		d.Focus = int(ui.DrawerFocusList)
	case !dg.DividerRect.Empty() && !dg.DividerVertical && y < dg.DividerRect.Y:
		d.Tab = int(ui.DrawerTabFiles)
		d.Focus = int(ui.DrawerFocusList)
	case !dg.DividerRect.Empty() && !dg.DividerVertical && y > dg.DividerRect.Y:
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
	case !dg.DividerRect.Empty() && dg.DividerVertical && x < dg.DividerRect.X:
		d.Tab = int(ui.DrawerTabFiles)
		d.Focus = int(ui.DrawerFocusList)
	case !dg.DividerRect.Empty() && dg.DividerVertical && x > dg.DividerRect.X:
		d.Tab = int(ui.DrawerTabChanges)
		d.Focus = int(ui.DrawerFocusList)
	}

	return true
}

func (a *App) handleDrawerWheelHorizontal(x, y int, left bool) bool {
	if !a.geom.DrawerOpen || !a.geom.Drawer.Rect.Contains(x, y) {
		return false
	}
	dg := a.geom.Drawer
	d := &a.state.Drawer
	if dg.DetailRect.Empty() || !dg.DetailRect.Contains(x, y) {
		return false
	}
	if d.EffectivePreviewWrap(a.geom.IsMobile) {
		return false
	}
	step := 6
	if left {
		step = -6
	}
	a.scrollDrawerPreviewHorizontal(step)
	return true
}

func (a *App) handleDrawerWheel(x, y int, up bool) bool {
	if !a.geom.DrawerOpen || !a.geom.Drawer.Rect.Contains(x, y) {
		return false
	}
	step := 3
	if up {
		step = -3
	}
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	listStep := 3
	if rowStep > 1 {
		listStep = 2
	}
	if up {
		listStep = -listStep
	}
	return a.scrollDrawerAt(x, y, listStep, step)
}

func (a *App) scrollDrawerAt(x, y, listDelta, detailDelta int) bool {
	if !a.geom.DrawerOpen || !a.geom.Drawer.Rect.Contains(x, y) {
		return false
	}
	dg := a.geom.Drawer
	d := &a.state.Drawer
	rowStep := ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile)
	scrollFiles := func() bool {
		d.FileScroll += listDelta
		maxScroll := len(d.TreeEntries) - ui.VisibleRowSlots(dg.FilesListRect.H, 1)
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.FileScroll < 0 {
			d.FileScroll = 0
		}
		if d.FileScroll > maxScroll {
			d.FileScroll = maxScroll
		}
		return true
	}
	scrollChanges := func() bool {
		if d.HistoryMode {
			d.HistoryScroll += listDelta
			maxScroll := len(d.HistoryRows()) - ui.VisibleRowSlots(dg.ChangesListRect.H, 1)
			if maxScroll < 0 {
				maxScroll = 0
			}
			if d.HistoryScroll < 0 {
				d.HistoryScroll = 0
			}
			if d.HistoryScroll > maxScroll {
				d.HistoryScroll = maxScroll
			}
			return true
		}
		d.ChangeScroll += listDelta
		maxScroll := len(d.Repo.Files) - ui.VisibleRowSlots(dg.ChangesListRect.H, rowStep)
		if maxScroll < 0 {
			maxScroll = 0
		}
		if d.ChangeScroll < 0 {
			d.ChangeScroll = 0
		}
		if d.ChangeScroll > maxScroll {
			d.ChangeScroll = maxScroll
		}
		return true
	}
	if !dg.FilesListRect.Empty() && dg.FilesListRect.Contains(x, y) {
		return scrollFiles()
	}
	if !dg.ChangesListRect.Empty() && dg.ChangesListRect.Contains(x, y) {
		return scrollChanges()
	}
	if !dg.DetailRect.Empty() && dg.DetailRect.Contains(x, y) {
		if d.Tab == int(ui.DrawerTabFiles) {
			d.PreviewScroll += detailDelta
		} else {
			d.DiffScroll += detailDelta
		}
		a.clampDrawerDetailScroll()
		return true
	}
	// Fallback: any wheel/touch scroll inside the drawer body scrolls the active list or detail view.
	if d.ShowDetail {
		if d.Tab == int(ui.DrawerTabFiles) {
			d.PreviewScroll += detailDelta
		} else {
			d.DiffScroll += detailDelta
		}
		a.clampDrawerDetailScroll()
		return true
	}
	if d.Tab == int(ui.DrawerTabChanges) {
		return scrollChanges()
	}
	return scrollFiles()
}
