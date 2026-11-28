package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// syncPaneHierarchyLabels updates `herdr.space` and `herdr.tab` labels on addr after a pane
// is broken out, moved, or joined into another tab/workspace.
func (a *App) syncPaneHierarchyLabels(addr string, ws *state.Workspace, tab *state.Tab) {
	if addr == "" || ws == nil || tab == nil {
		return
	}
	labels := make(map[string]string, 2)
	if localSp := state.LocalLabelID(ws.SourceSpaceID, ws.Machine); localSp != "" {
		labels["herdr.space"] = localSp
	}
	if localTb := state.LocalLabelID(tab.SourceTabID, ws.Machine); localTb != "" {
		labels["herdr.tab"] = localTb
	}
	if len(labels) == 0 {
		return
	}
	if t := a.state.Terminals[addr]; t != nil {
		if t.Labels == nil {
			t.Labels = make(map[string]string)
		}
		for k, v := range labels {
			t.Labels[k] = v
		}
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.LabelTerminal(lctx, addrCopy, labels)
	}()
}

// breakFocusedPane detaches the focused split pane into its own tab in the active workspace (`prefix+!`).
func (a *App) breakFocusedPane(ctx context.Context) {
	ws, tab, pane := a.state.FocusedPane()
	if ws == nil || tab == nil || pane == nil {
		return
	}
	if tab.Layout == nil || tab.Layout.PaneCount() <= 1 {
		a.state.SetToast("Pane is already in its own tab", false, 1800*time.Millisecond)
		return
	}
	newTab, movedPane, dstLoc, ok := a.state.BreakFocusedPaneToTab()
	if !ok || newTab == nil || movedPane == nil {
		return
	}
	a.syncPaneHierarchyLabels(movedPane.TerminalAddr, a.state.Workspaces[dstLoc.WorkspaceIdx], newTab)
	a.syncWhereLabels()
	a.recomputeAndSync(ctx)
	a.state.SetToast("Broke pane into tab "+a.state.TabDisplayName(newTab), false, 1800*time.Millisecond)
}

// cycleFocusedPaneLayout cycles BSP layout presets (`prefix+shift+e`) on the active tab.
func (a *App) cycleFocusedPaneLayout(ctx context.Context) {
	tab := a.state.CurrentTab()
	if tab == nil || tab.Layout == nil || tab.Layout.PaneCount() <= 1 {
		a.state.SetToast("Split panes first to arrange layout", false, 1800*time.Millisecond)
		return
	}
	preset, changed := tab.Layout.CyclePreset(tab.LastLayoutPreset)
	if !changed {
		return
	}
	tab.LastLayoutPreset = preset
	tab.Zoomed = false
	if a.state.ZenZoomedTabID == tab.ID {
		a.state.ZenZoomedTabID = ""
	}
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast("Pane layout: "+preset, false, 1800*time.Millisecond)
}

// applyPaneLayoutPreset applies a named layout preset (or "cycle") to the active tab.
func (a *App) applyPaneLayoutPreset(ctx context.Context, raw string) (string, error) {
	tab := a.state.CurrentTab()
	if tab == nil || tab.Layout == nil {
		return "", errors.New("no active tab")
	}
	if tab.Layout.PaneCount() <= 1 {
		return "", errors.New("tab has only one pane (split first)")
	}
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	var (
		preset  string
		changed bool
	)
	if trimmed == "" || trimmed == "cycle" || trimmed == "next" {
		preset, changed = tab.Layout.CyclePreset(tab.LastLayoutPreset)
	} else {
		preset, changed = tab.Layout.ApplyPreset(trimmed)
	}
	if !changed {
		return "", fmt.Errorf("unknown pane layout preset %q (want equalize|even-horizontal|even-vertical|main-left|main-top|tiled|rotate-splits|cycle)", raw)
	}
	tab.LastLayoutPreset = preset
	tab.Zoomed = false
	if a.state.ZenZoomedTabID == tab.ID {
		a.state.ZenZoomedTabID = ""
	}
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast("Pane layout: "+preset, false, 1800*time.Millisecond)
	return preset, nil
}

// openPaneTransferModal opens the interactive Move Pane (`prefix+shift+m`) or Join Pane picker modal.
func (a *App) openPaneTransferModal(mode string) {
	if mode != "join" {
		mode = "move"
	}
	items := a.state.BuildPaneTransferItems(mode, "")
	if len(items) == 0 {
		if mode == "join" {
			a.state.SetToast("No panes in other tabs to join", false, 2*time.Second)
		} else {
			a.state.SetToast("No other tab or workspace to move pane into", false, 2*time.Second)
		}
		return
	}
	title := "Move Pane"
	if mode == "join" {
		title = "Join Pane Into Current Tab"
	}
	a.state.Modal = &state.ModalState{
		Kind:         state.ModalPaneTransfer,
		Title:        title,
		Extra:        mode,
		LaunchTarget: "vertical",
	}
}

func (a *App) togglePaneTransferSplitDir(m *state.ModalState) {
	if m == nil {
		return
	}
	if m.LaunchTarget == "horizontal" {
		m.LaunchTarget = "vertical"
	} else {
		m.LaunchTarget = "horizontal"
	}
}

func (a *App) confirmPaneTransferSelection(ctx context.Context, m *state.ModalState) {
	mode := m.Extra
	if mode != "join" {
		mode = "move"
	}
	items := a.state.BuildPaneTransferItems(mode, m.Query)
	if len(items) == 0 {
		a.state.Modal = nil
		return
	}
	idx := m.Selected
	if idx < 0 {
		idx = 0
	}
	if idx >= len(items) {
		idx = len(items) - 1
	}
	it := items[idx]
	splitDir := layout.SplitVertical
	if m.LaunchTarget == "horizontal" {
		splitDir = layout.SplitHorizontal
	}
	a.state.Modal = nil

	if mode == "join" {
		src := state.PaneLocation{
			WorkspaceIdx: it.WorkspaceIdx,
			TabIdx:       it.TabIdx,
			PaneID:       it.PaneID,
			TerminalAddr: it.TerminalAddr,
		}
		dstLoc, ok := a.state.JoinPaneIntoCurrentTab(src, splitDir)
		if !ok {
			a.state.SetToast("Could not join pane", true, 2*time.Second)
			return
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		dstTab := dstWS.Tabs[dstLoc.TabIdx]
		a.syncPaneHierarchyLabels(dstLoc.TerminalAddr, dstWS, dstTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		a.state.SetToast("Joined "+it.Label+" into "+a.state.TabDisplayName(dstTab), false, 2*time.Second)
		return
	}

	// Move mode: move focused pane to chosen target.
	ws, tab, pane := a.state.FocusedPane()
	if ws == nil || tab == nil || pane == nil {
		return
	}
	src := state.PaneLocation{
		WorkspaceIdx: a.state.ActiveWorkspace,
		TabIdx:       ws.ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}

	switch it.Kind {
	case "break":
		a.breakFocusedPane(ctx)
	case "tab":
		dstLoc, ok := a.state.MovePaneToTab(src, it.WorkspaceIdx, it.TabIdx, splitDir)
		if !ok {
			a.state.SetToast("Could not move pane into tab", true, 2*time.Second)
			return
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		dstTab := dstWS.Tabs[dstLoc.TabIdx]
		a.syncPaneHierarchyLabels(dstLoc.TerminalAddr, dstWS, dstTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		a.state.SetToast("Moved pane into "+dstWS.Name+" / "+a.state.TabDisplayName(dstTab), false, 2*time.Second)
	case "workspace":
		newTab, dstLoc, ok := a.state.MovePaneToNewTab(src, it.WorkspaceIdx)
		if !ok || newTab == nil {
			a.state.SetToast("Could not move pane to workspace", true, 2*time.Second)
			return
		}
		dstWS := a.state.Workspaces[dstLoc.WorkspaceIdx]
		a.syncPaneHierarchyLabels(dstLoc.TerminalAddr, dstWS, newTab)
		a.syncWhereLabels()
		a.recomputeAndSync(ctx)
		a.state.SetToast("Moved pane to "+dstWS.Name+" (new tab)", false, 2*time.Second)
	}
}

func (a *App) handlePaneTransferModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	mode := m.Extra
	if mode != "join" {
		mode = "move"
	}
	items := a.state.BuildPaneTransferItems(mode, m.Query)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyTab:
		a.togglePaneTransferSplitDir(m)
	case tcell.KeyUp, tcell.KeyCtrlP:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if m.Selected+1 < len(items) {
			m.Selected++
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyCtrlU:
		m.Query = ""
		m.Selected = 0
		m.Scroll = 0
	case tcell.KeyEnter:
		a.confirmPaneTransferSelection(ctx, m)
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
		m.Selected = 0
		m.Scroll = 0
	}
}
