package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func (a *App) selectFirstHerdEntryIfNeeded() {
	rows := a.geom.SidebarLowerRows
	if len(rows) == 0 {
		rows, _ = a.state.SidebarLowerRows()
	}
	if a.state.SelectedAgentRow < 0 || a.state.SelectedAgentRow >= len(rows) || rows[a.state.SelectedAgentRow].Kind != state.SidebarRowEntry {
		for i, r := range rows {
			if r.Kind == state.SidebarRowEntry {
				a.state.SelectAgentRow(rows, i)
				break
			}
		}
	}
}

func (a *App) handleMobileNavButton(ctx context.Context, id string) {
	switch id {
	case "nav:ship":
		if a.state.Modal != nil && a.state.Modal.Kind == state.ModalShipMenu {
			a.state.Modal = nil
			return
		}
		if !a.state.MobileInboxOpen && !a.state.Drawer.Open {
			a.openShipMenuModal()
			return
		}
		a.state.MobileInboxOpen = false
		if a.state.Drawer.Open {
			a.closeDrawer(ctx)
			return
		}
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
	case "nav:spaces":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.MobileInboxOpen = true
		a.state.FocusDockPane(state.DockSpacesPaneID)
		a.state.SelectedWorkspace = a.state.ActiveWorkspace
		a.recomputeAndSync(ctx)
		a.ensureSelectedSpaceRowVisible()
	case "nav:herd":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.MobileInboxOpen = true
		a.state.FocusDockPane(state.DockHerdPaneID)
		a.selectFirstHerdEntryIfNeeded()
		a.recomputeAndSync(ctx)
		a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
	case "nav:files":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = false
		a.state.Drawer.ShowDetail = false
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTabFiles, false)
			return
		}
		a.state.Drawer.Tab = int(ui.DrawerTabFiles)
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
		a.state.FocusDockPane(state.DockFilesPaneID)
		a.recomputeAndSync(ctx)
	case "nav:changes":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = false
		a.state.Drawer.ShowDetail = false
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
			return
		}
		a.state.Drawer.Tab = int(ui.DrawerTabChanges)
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
		a.state.FocusDockPane(state.DockChangesPaneID)
		a.syncDrawerChangesIfStale(ctx)
		a.recomputeAndSync(ctx)
	case "nav:code":
		a.state.MobileInboxOpen = false
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
			return
		}
		dockID := state.DockFilesPaneID
		if a.state.Drawer.Tab == int(ui.DrawerTabChanges) {
			dockID = state.DockChangesPaneID
		}
		a.state.FocusDockPane(dockID)
		a.recomputeAndSync(ctx)
	}
}

func (a *App) handleMobileActionButton(ctx context.Context, id string) {
	switch id {
	case "mob:close_panel":
		a.state.MobileInboxOpen = false
		if a.state.Drawer.Open {
			a.closeDrawer(ctx)
			return
		}
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
	case "mob:drawer_back":
		a.state.Drawer.ShowDetail = false
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
		a.recomputeAndSync(ctx)
	case "mob:drawer_stage":
		if a.state.Drawer.ShowStaged {
			t := true
			a.toggleStageSelectedChange(ctx, &t)
		} else {
			f := false
			a.toggleStageSelectedChange(ctx, &f)
		}
	case "mob:drawer_hunk_prev":
		a.jumpDrawerHunk(-1)
	case "mob:drawer_hunk_next":
		a.jumpDrawerHunk(1)
	case "mob:drawer_ref":
		a.insertDrawerAgentRef(ctx)
	case "mob:drawer_edit":
		a.openDrawerInEditor(ctx)
	case "mob:drawer_wrap":
		a.toggleDrawerPreviewWrap()
	case "mob:copy_up":
		a.handleCopyModeKey(ctx, tcell.NewEventKey(tcell.KeyCtrlU, 0, tcell.ModCtrl))
	case "mob:copy_down":
		a.handleCopyModeKey(ctx, tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModCtrl))
	case "mob:copy_sel":
		a.handleCopyModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'v', 0))
	case "mob:copy_yank":
		a.handleCopyModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', 0))
	case "mob:copy_exit":
		a.exitCopyMode()
	case "mob:resize_left":
		a.handleResizeModeKey(ctx, tcell.NewEventKey(tcell.KeyLeft, 0, 0))
	case "mob:resize_down":
		a.handleResizeModeKey(ctx, tcell.NewEventKey(tcell.KeyDown, 0, 0))
	case "mob:resize_up":
		a.handleResizeModeKey(ctx, tcell.NewEventKey(tcell.KeyUp, 0, 0))
	case "mob:resize_right":
		a.handleResizeModeKey(ctx, tcell.NewEventKey(tcell.KeyRight, 0, 0))
	case "mob:resize_done":
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
	}
}

func (a *App) handleDesktopNavRailButton(ctx context.Context, id string) {
	switch id {
	case "rail:new":
		a.openLauncher(ctx)
	case "rail:spaces":
		a.toggleSpacesPanel(ctx, false)
	case "rail:herd":
		a.toggleHerdPanel(ctx, false)
	case "rail:code":
		a.toggleDrawerPanel(ctx)
	case "rail:alerts", "rail:board":
		a.openBoardModal()
	case "rail:expand":
		a.state.SidebarVisible = true
		a.cfg.SidebarVisible = true
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

func (a *App) handleDesktopCodeRailButton(ctx context.Context, id string) {
	switch id {
	case "coderail:expand":
		a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
	case "coderail:files":
		a.openDrawerTab(ctx, ui.DrawerTabFiles, false)
	case "coderail:changes":
		a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	}
}

func (a *App) openAgentRowActionsModal(entry state.AgentEntry) {
	if entry.TerminalAddr == "" {
		return
	}
	title := entry.PaneName
	if title == "" {
		title = entry.TerminalAddr
	}
	sub := strings.TrimSpace(entry.Status)
	if entry.Workspace != "" {
		if sub != "" {
			sub += " · " + entry.Workspace
		} else {
			sub = entry.Workspace
		}
	}
	var pendingResume *state.PendingAgentResume
	if _, pane, ok := a.state.FindPaneByTerminal(entry.TerminalAddr); ok && pane != nil {
		pendingResume = pane.PendingResume
	}
	a.state.Modal = &state.ModalState{
		Kind:                   state.ModalRowActions,
		Title:                  title,
		Prompt:                 sub,
		TargetAddr:             entry.TerminalAddr,
		TargetWS:               entry.WorkspaceIdx,
		TargetTab:              entry.TabIdx,
		TargetPane:             entry.PaneID,
		Extra:                  entry.Message,
		RowActionKind:          "agent",
		RowActionPinned:        entry.Pinned,
		RowActionSettled:       entry.Settled,
		RowActionSnoozed:       entry.Snoozed,
		RowActionStatus:        entry.Status,
		RowActionPendingResume: pendingResume,
	}
}

func (a *App) anchorModalDesktop(x, y int) {
	if a.state.Modal == nil || a.geom.IsMobile {
		return
	}
	a.state.Modal.HasAnchor = true
	a.state.Modal.AnchorX = x
	a.state.Modal.AnchorY = y
}

func (a *App) openLeftDrawerMenuModal() {
	mode := ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile)
	flags := []string{"mode=" + mode}
	if a.geom.IsMobile {
		flags = append(flags, "mobile")
	}
	if a.state.EffectivePanelZoom() == "sidebar" {
		flags = append(flags, "zoom=on")
	}
	a.state.Modal = &state.ModalState{
		Kind:          state.ModalRowActions,
		Title:         "Spaces & Herd",
		Extra:         strings.Join(flags, ","),
		RowActionKind: "left_drawer",
	}
}

func (a *App) openRightDrawerMenuModal() {
	mode := ui.EffectiveDrawerPanelMode(a.state, a.geom.IsMobile)
	flags := []string{"mode=" + mode}
	if a.geom.IsMobile {
		flags = append(flags, "mobile")
	}
	if a.state.Drawer.IncludeHidden {
		flags = append(flags, "hidden=on")
	}
	if a.state.Drawer.EffectivePreviewWrap(a.geom.IsMobile) {
		flags = append(flags, "wrap=on")
	}
	if a.state.EffectivePanelZoom() == "drawer" {
		flags = append(flags, "zoom=on")
	}
	a.state.Modal = &state.ModalState{
		Kind:          state.ModalRowActions,
		Title:         "Files & Changes",
		Extra:         strings.Join(flags, ","),
		RowActionKind: "right_drawer",
	}
}

func (a *App) openTabListModal() {
	sel := 0
	if ws := a.state.CurrentWorkspace(); ws != nil && len(ws.Tabs) > 0 {
		sel = ws.ActiveTab
		if sel < 0 || sel >= len(ws.Tabs) {
			sel = 0
		}
	}
	a.state.Modal = &state.ModalState{
		Kind:     state.ModalTabList,
		Title:    "Tabs",
		Selected: sel,
	}
}

func (a *App) handleTabListModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	ws := a.state.CurrentWorkspace()
	n := 0
	if ws != nil {
		n = len(ws.Tabs)
	}
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if n > 0 {
			m.Selected = (m.Selected - 1 + n) % n
		}
	case tcell.KeyDown:
		if n > 0 {
			m.Selected = (m.Selected + 1) % n
		}
	case tcell.KeyEnter, tcell.KeyCtrlS:
		a.handleTabListModalAction(ctx, m, "tab:switch")
	case tcell.KeyCtrlN:
		a.handleTabListModalAction(ctx, m, "tab:new")
	case tcell.KeyCtrlR:
		a.handleTabListModalAction(ctx, m, "tab:rename")
	case tcell.KeyCtrlD, tcell.KeyCtrlC:
		a.handleTabListModalAction(ctx, m, "tab:close")
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'k':
			if n > 0 {
				m.Selected = (m.Selected - 1 + n) % n
			}
		case 'j':
			if n > 0 {
				m.Selected = (m.Selected + 1) % n
			}
		case 'n', 'c':
			a.handleTabListModalAction(ctx, m, "tab:new")
		case 'r':
			a.handleTabListModalAction(ctx, m, "tab:rename")
		case 'd', 'x':
			a.handleTabListModalAction(ctx, m, "tab:close")
		default:
			if r := ev.Rune(); r >= '1' && r <= '9' {
				idx := int(r - '1')
				if idx < n {
					m.Selected = idx
					a.handleTabListModalAction(ctx, m, "tab:switch")
				}
			}
		}
	}
}

func (a *App) handleTabListModalAction(ctx context.Context, m *state.ModalState, action string) {
	ws := a.state.CurrentWorkspace()
	switch action {
	case "tab:switch":
		a.state.Modal = nil
		if ws != nil && m.Selected >= 0 && m.Selected < len(ws.Tabs) {
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			if a.geom.IsMobile {
				a.state.Drawer.Open = false
				a.state.Drawer.ShowDetail = false
			}
			a.state.SwitchTab(m.Selected)
			a.recomputeAndSync(ctx)
		}
	case "tab:new":
		a.state.Modal = nil
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
		}
		a.openLauncher(ctx)
	case "tab:rename":
		if ws != nil && m.Selected >= 0 && m.Selected < len(ws.Tabs) {
			tab := ws.Tabs[m.Selected]
			initial := ""
			if tab.CustomName {
				initial = tab.Name
			}
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalInput,
				Title:       "Rename Tab",
				Prompt:      "Tab name (leave empty to auto-inherit from agent/title):",
				Query:       initial,
				InputAction: state.InputRenameTab,
				TargetWS:    a.state.ActiveWorkspace,
				TargetTab:   m.Selected,
			}
		} else {
			a.state.Modal = nil
		}
	case "tab:close":
		if ws != nil && m.Selected >= 0 && m.Selected < len(ws.Tabs) {
			if a.cfg.ConfirmClose {
				a.state.Modal = a.confirmCloseTabModal(a.state.ActiveWorkspace, m.Selected)
			} else {
				a.state.Modal = nil
				a.closeTabNow(ctx, a.state.ActiveWorkspace, m.Selected, true, true)
			}
		} else {
			a.state.Modal = nil
		}
	}
}

func (a *App) openPaneListModal(preselectPane layout.PaneID) {
	sel := 0
	if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
		ids := tab.Layout.PaneIDs()
		target := preselectPane
		if target == 0 {
			target = tab.Layout.Focus
		}
		for i, id := range ids {
			if id == target {
				sel = i
				break
			}
		}
	}
	a.state.Modal = &state.ModalState{
		Kind:     state.ModalPaneList,
		Title:    "Panes",
		Selected: sel,
	}
}

func (a *App) handlePaneListModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	var paneIDs []layout.PaneID
	if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
		paneIDs = tab.Layout.PaneIDs()
	}
	n := len(paneIDs)
	var selWidget state.WidgetKind
	if tab := a.state.CurrentTab(); tab != nil && m.Selected >= 0 && m.Selected < len(paneIDs) {
		if sp := tab.Panes[paneIDs[m.Selected]]; sp != nil && sp.IsWidget() {
			selWidget = sp.Widget
		}
	}
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if n > 0 {
			m.Selected = (m.Selected - 1 + n) % n
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if n > 0 {
			m.Selected = (m.Selected + 1) % n
		}
	case tcell.KeyEnter, tcell.KeyCtrlF:
		a.handlePaneListModalAction(ctx, m, "pane:focus")
	case tcell.KeyCtrlV:
		a.handlePaneListModalAction(ctx, m, "pane:split_v")
	case tcell.KeyCtrlS:
		a.handlePaneListModalAction(ctx, m, "pane:split_h")
	case tcell.KeyCtrlZ:
		a.handlePaneListModalAction(ctx, m, "pane:zoom")
	case tcell.KeyCtrlR:
		a.handlePaneListModalAction(ctx, m, "pane:rename")
	case tcell.KeyCtrlD, tcell.KeyCtrlC:
		a.handlePaneListModalAction(ctx, m, "pane:close")
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'k':
			if n > 0 {
				m.Selected = (m.Selected - 1 + n) % n
			}
		case 'j':
			if n > 0 {
				m.Selected = (m.Selected + 1) % n
			}
		case 'v':
			a.handlePaneListModalAction(ctx, m, "pane:split_v")
		case 's', '-':
			a.handlePaneListModalAction(ctx, m, "pane:split_h")
		case 'z':
			a.handlePaneListModalAction(ctx, m, "pane:zoom")
		case 'r':
			if selWidget == state.WidgetFiles || selWidget == state.WidgetChanges {
				a.handlePaneListModalAction(ctx, m, "pane:widget_refresh")
			} else {
				a.handlePaneListModalAction(ctx, m, "pane:rename")
			}
		case '.':
			if selWidget == state.WidgetFiles || selWidget == state.WidgetChanges {
				a.handlePaneListModalAction(ctx, m, "pane:widget_hidden")
			}
		case 'w':
			switch selWidget {
			case state.WidgetFiles, state.WidgetChanges:
				a.handlePaneListModalAction(ctx, m, "pane:widget_wrap")
			case state.WidgetSpaces:
				a.handlePaneListModalAction(ctx, m, "pane:widget_worktrees")
			}
		case 'g':
			if selWidget == state.WidgetHerd {
				a.handlePaneListModalAction(ctx, m, "pane:widget_group")
			}
		case 'o':
			if selWidget == state.WidgetHerd {
				a.handlePaneListModalAction(ctx, m, "pane:widget_sort")
			}
		case 'f':
			if selWidget == state.WidgetHerd {
				a.handlePaneListModalAction(ctx, m, "pane:widget_attn")
			}
		case 'R':
			a.handlePaneListModalAction(ctx, m, "pane:resume")
		case 'C':
			a.handlePaneListModalAction(ctx, m, "pane:clear_resume")
		case 'K':
			a.handlePaneListModalAction(ctx, m, "pane:keep")
		case 'I', 'i':
			a.handlePaneListModalAction(ctx, m, "pane:inbox")
		case '!':
			a.handlePaneListModalAction(ctx, m, "pane:break")
		case 't':
			a.handlePaneListModalAction(ctx, m, "pane:stack_new")
		case 'S':
			a.handlePaneListModalAction(ctx, m, "pane:stack_neighbor")
		case 'u':
			a.handlePaneListModalAction(ctx, m, "pane:unstack")
		case ']':
			a.handlePaneListModalAction(ctx, m, "pane:stack_next")
		case '[':
			a.handlePaneListModalAction(ctx, m, "pane:stack_prev")
		case 'd', 'x':
			a.handlePaneListModalAction(ctx, m, "pane:close")
		default:
			if r := ev.Rune(); r >= '1' && r <= '9' {
				idx := int(r - '1')
				if idx < n {
					m.Selected = idx
					a.handlePaneListModalAction(ctx, m, "pane:focus")
				}
			}
		}
	}
}

func (a *App) handlePaneListModalAction(ctx context.Context, m *state.ModalState, action string) {
	tab := a.state.CurrentTab()
	var paneIDs []layout.PaneID
	if tab != nil && tab.Layout != nil {
		paneIDs = tab.Layout.PaneIDs()
	}
	focusSelected := func() bool {
		if tab == nil || tab.Layout == nil || m.Selected < 0 || m.Selected >= len(paneIDs) {
			return false
		}
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
		}
		tab.Layout.SetFocus(paneIDs[m.Selected])
		a.state.MarkFocusedSeen()
		a.state.StateDirty = true
		return true
	}

	selectedPane := func() *state.Pane {
		if tab == nil || m.Selected < 0 || m.Selected >= len(paneIDs) {
			return nil
		}
		return tab.Panes[paneIDs[m.Selected]]
	}

	switch action {
	case "pane:focus":
		a.state.Modal = nil
		if focusSelected() {
			a.recomputeAndSync(ctx)
		}
	case "pane:resume":
		if pane := selectedPane(); pane != nil && pane.PendingResume != nil {
			isErr := !pane.PendingResume.NeedsPick
			if _, err := a.resumePaneAgent(ctx, pane.TerminalAddr); err != nil {
				a.state.SetToast(err.Error(), isErr, 4*time.Second)
			} else {
				a.state.Modal = nil
			}
		}
	case "pane:clear_resume":
		if pane := selectedPane(); pane != nil && pane.PendingResume != nil && pane.TerminalAddr != "" {
			if addr, err := a.clearPaneResumeMetadata(pane.TerminalAddr); err != nil {
				a.reportRuntimeError("resume", "Clear resume metadata: "+err.Error(), err, 3*time.Second)
			} else {
				a.state.SetToast("Cleared resume metadata for "+addr, false, 2500*time.Millisecond)
				a.state.Modal = nil
			}
		}
	case "pane:inbox":
		target := ""
		if pane := selectedPane(); pane != nil {
			target = pane.TerminalAddr
		}
		a.openInboxModal(target, false)
	case "pane:split_v":
		focusSelected()
		a.state.Modal = nil
		a.executeBinding(ctx, config.Binding{Action: config.ActionSplitVertical})
	case "pane:split_h":
		focusSelected()
		a.state.Modal = nil
		a.executeBinding(ctx, config.Binding{Action: config.ActionSplitHorizontal})
	case "pane:zoom":
		if tab != nil && (len(paneIDs) > 1 || tab.Zoomed) {
			focusSelected()
			a.state.Modal = nil
			a.executeBinding(ctx, config.Binding{Action: config.ActionZoom})
		} else {
			a.state.Modal = nil
		}
	case "pane:keep":
		pane := selectedPane()
		if pane == nil || pane.IsWidget() || pane.TerminalAddr == "" {
			a.state.SetToast("Action requires a terminal pane", false, 2*time.Second)
			return
		}
		c := a.currentClient()
		if c == nil || !a.state.CoreConnected {
			a.state.SetToast("Not connected to herdr-core", true, 2*time.Second)
			return
		}
		t := a.state.Terminals[pane.TerminalAddr]
		nextKeep := true
		if t != nil {
			nextKeep = !t.Keep
		}
		if err := c.KeepTerminal(ctx, pane.TerminalAddr, nextKeep); err != nil {
			a.reportRuntimeError("hc", "keep failed: "+err.Error(), err, 3*time.Second)
			return
		}
		if t != nil {
			t.Keep = nextKeep
		}
		a.state.SetToast(fmt.Sprintf("%s keep=%v", pane.TerminalAddr, nextKeep), false, 1800*time.Millisecond)
	case "pane:rename":
		if pane := selectedPane(); pane != nil {
			if pane.IsWidget() {
				a.state.SetToast("Cannot rename a widget pane", false, 2*time.Second)
				return
			}
			t := a.state.Terminals[pane.TerminalAddr]
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalInput,
				Title:       "Rename Pane",
				Prompt:      "Pane / agent name (empty resets to auto):",
				Query:       state.TerminalCustomName(t, pane),
				InputAction: state.InputRenamePane,
				TargetPane:  pane.ID,
				TargetAddr:  pane.TerminalAddr,
			}
		} else {
			a.state.Modal = nil
		}
	case "pane:break":
		if tab != nil && len(paneIDs) > 1 {
			focusSelected()
			a.state.Modal = nil
			a.executeBinding(ctx, config.Binding{Action: config.ActionBreakPane})
		} else {
			a.state.Modal = nil
		}
	case "pane:stack_new":
		if focusSelected() {
			a.state.Modal = nil
			a.stackFocused(ctx, nil, "")
		} else {
			a.state.Modal = nil
		}
	case "pane:stack_neighbor":
		if tab != nil && tab.Layout != nil && len(paneIDs) > 1 && m.Selected >= 0 && m.Selected < len(paneIDs) {
			incoming := paneIDs[m.Selected]
			var target layout.PaneID
			for _, dir := range []layout.NavDir{layout.NavLeft, layout.NavRight, layout.NavUp, layout.NavDown} {
				if nb, ok := layout.FindNeighborInRects(a.geom.Panes, incoming, dir); ok && !state.IsDockPaneID(nb) && tab.Layout.Contains(nb) {
					target = nb
					break
				}
			}
			if target == 0 {
				// Fall back to first pane in another tile.
				peers, _ := tab.Layout.StackPeers(incoming)
				inSame := func(id layout.PaneID) bool {
					if id == incoming {
						return true
					}
					for _, pid := range peers {
						if pid == id {
							return true
						}
					}
					return false
				}
				for _, pid := range paneIDs {
					if !inSame(pid) {
						target = pid
						break
					}
				}
			}
			a.state.Modal = nil
			if target != 0 && a.state.StackPaneOnto(tab, target, incoming) {
				a.returnFocusToTerminal()
				a.recomputeAndSync(ctx)
			}
		} else {
			a.state.Modal = nil
		}
	case "pane:unstack":
		if tab != nil && tab.Layout != nil && m.Selected >= 0 && m.Selected < len(paneIDs) {
			id := paneIDs[m.Selected]
			a.state.Modal = nil
			if a.state.UnstackPane(tab, id, layout.SplitVertical) {
				a.returnFocusToTerminal()
				a.recomputeAndSync(ctx)
			}
		} else {
			a.state.Modal = nil
		}
	case "pane:stack_next":
		if tab != nil && tab.Layout != nil && m.Selected >= 0 && m.Selected < len(paneIDs) {
			next := tab.Layout.CycleStack(paneIDs[m.Selected], 1)
			a.state.Modal = nil
			if next != 0 {
				a.returnFocusToTerminal()
				a.state.MarkFocusedSeen()
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
			}
		} else {
			a.state.Modal = nil
		}
	case "pane:stack_prev":
		if tab != nil && tab.Layout != nil && m.Selected >= 0 && m.Selected < len(paneIDs) {
			prev := tab.Layout.CycleStack(paneIDs[m.Selected], -1)
			a.state.Modal = nil
			if prev != 0 {
				a.returnFocusToTerminal()
				a.state.MarkFocusedSeen()
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
			}
		} else {
			a.state.Modal = nil
		}
	case "pane:widget_hidden":
		a.state.Drawer.IncludeHidden = !a.state.Drawer.IncludeHidden
		a.state.Modal = nil
		a.refreshDrawer(ctx, false)
	case "pane:widget_wrap":
		a.state.Modal = nil
		a.toggleDrawerPreviewWrap()
	case "pane:widget_refresh":
		a.state.Modal = nil
		a.refreshDrawer(ctx, false)
	case "pane:widget_group":
		a.cfg.SidebarGroupBy = a.state.CycleSidebarGroupBy()
		a.state.Modal = nil
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarGroupToast(a.cfg.SidebarGroupBy), false, 1800*time.Millisecond)
	case "pane:widget_sort":
		a.cfg.SidebarSortBy, a.cfg.SidebarSortDir = a.state.CycleSidebarSort()
		a.state.Modal = nil
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarSortToast(a.cfg.SidebarSortBy, a.cfg.SidebarSortDir), false, 1800*time.Millisecond)
	case "pane:widget_attn":
		a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
		a.state.Modal = nil
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarFilterToast(a.cfg.SidebarAttentionOnly), false, 1800*time.Millisecond)
	case "pane:widget_worktrees":
		on := a.state.ToggleSpacesGroupWorktrees()
		a.state.Modal = nil
		a.recomputeAndSync(ctx)
		a.ensureSelectedSpaceRowVisible()
		if on {
			a.state.SetToast("SPACES worktree clustering: on", false, 1800*time.Millisecond)
		} else {
			a.state.SetToast("SPACES worktree clustering: off", false, 1800*time.Millisecond)
		}
	case "pane:close":
		if pane := selectedPane(); pane != nil {
			if pane.IsWidget() {
				if focusSelected() {
					a.state.Modal = nil
					a.closeWidgetPaneGuarded(ctx, pane)
				}
			} else if a.cfg.ConfirmClose {
				a.state.Modal = a.confirmClosePaneModal(pane)
			} else if focusSelected() {
				a.state.Modal = nil
				a.closeFocusedPaneNow(ctx, true)
			}
		} else {
			a.state.Modal = nil
		}
	}
}

func (a *App) openWorkspaceRowActionsModal(wsIdx int) {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[wsIdx]
	sub := ws.Cwd
	if ws.Machine != "" {
		sub = "@" + ws.Machine
	}
	a.state.Modal = &state.ModalState{
		Kind:            state.ModalRowActions,
		Title:           ws.Name,
		Prompt:          sub,
		TargetWS:        wsIdx,
		RowActionKind:   "workspace",
		RowActionPinned: ws.Pinned,
	}
}

func (a *App) handleRowActionsModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := ui.BuildRowActionItems(m)
	if len(items) == 0 {
		a.state.Modal = nil
		return
	}
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp:
		m.Selected = (m.Selected - 1 + len(items)) % len(items)
	case tcell.KeyDown:
		m.Selected = (m.Selected + 1) % len(items)
	case tcell.KeyEnter:
		a.executeRowAction(ctx, m, m.Selected)
	case tcell.KeyRune:
		r := ev.Rune()
		switch r {
		case 'q':
			a.state.Modal = nil
		case 'k':
			m.Selected = (m.Selected - 1 + len(items)) % len(items)
		case 'j':
			m.Selected = (m.Selected + 1) % len(items)
		default:
			if r == 'v' && (m.RowActionKind == "left_drawer" || m.RowActionKind == "right_drawer") {
				wantID := m.RowActionKind[:strings.IndexByte(m.RowActionKind, '_')] + ":toggle_mode"
				for i, it := range items {
					if it.ID == wantID {
						a.executeRowAction(ctx, m, i)
						return
					}
				}
			}
			for i, it := range items {
				runes := []rune(it.Shortcut)
				if len(runes) == 1 && runes[0] == r {
					a.executeRowAction(ctx, m, i)
					return
				}
			}
		}
	}
}

func (a *App) executeRowAction(ctx context.Context, m *state.ModalState, idx int) {
	items := ui.BuildRowActionItems(m)
	if idx < 0 || idx >= len(items) {
		a.state.Modal = nil
		return
	}
	act := items[idx]
	a.state.Modal = nil

	switch act.ID {
	case "row:agent_open":
		if m.TargetAddr != "" {
			if m.TargetPane != 0 {
				a.state.FocusLocation(state.PaneLocation{
					WorkspaceIdx: m.TargetWS,
					TabIdx:       m.TargetTab,
					PaneID:       m.TargetPane,
					TerminalAddr: m.TargetAddr,
				})
			} else {
				parent := ""
				if t := a.state.Terminals[m.TargetAddr]; t != nil && t.Parent != nil {
					parent = *t.Parent
				}
				if _, ok := a.state.MountSubAgent(parent, m.TargetAddr); ok {
					a.clearDetachedFlag(m.TargetAddr)
					a.syncWhereLabels()
				}
			}
		}
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	case "row:agent_resume":
		if m.TargetAddr != "" {
			isErr := m.RowActionPendingResume == nil || !m.RowActionPendingResume.NeedsPick
			if _, err := a.resumePaneAgent(ctx, m.TargetAddr); err != nil {
				a.state.SetToast(err.Error(), isErr, 4*time.Second)
			}
		}
	case "row:agent_reply":
		a.openQuickReplyModal(m.TargetAddr, m.Title, m.Extra)
	case "row:agent_pin":
		if m.TargetAddr != "" {
			a.togglePinTerminal(m.TargetAddr)
			a.recomputeAndSync(ctx)
		}
	case "row:agent_rename":
		if m.TargetAddr != "" {
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalInput,
				Title:       "Rename Agent",
				Prompt:      "New display name for " + m.Title + " (blank to clear):",
				Query:       m.Title,
				Cursor:      len([]rune(m.Title)),
				InputAction: state.InputRenameAgent,
				TargetAddr:  m.TargetAddr,
			}
		}
	case "row:agent_unread":
		if m.TargetAddr != "" {
			if _, msg, err := a.applyTerminalReadUnread(m.TargetAddr, "toggle", false); err == nil && msg != "" {
				a.state.SetToast(msg, false, 1800*time.Millisecond)
			}
			a.recomputeAndSync(ctx)
		}
	case "row:agent_settle":
		if m.TargetAddr != "" {
			a.toggleSettleTerminal(m.TargetAddr, m.Title, m.RowActionStatus)
			a.recomputeAndSync(ctx)
		}
	case "row:agent_snooze":
		if m.TargetAddr != "" {
			a.cycleSnoozeTerminal(m.TargetAddr, m.Title, m.RowActionStatus)
			a.recomputeAndSync(ctx)
		}
	case "row:agent_interrupt":
		if m.TargetAddr != "" {
			a.state.Modal = a.confirmInterruptAgentModal(m.TargetAddr, m.Title)
		}
	case "row:ws_switch":
		a.state.SwitchWorkspace(m.TargetWS)
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	case "row:ws_pin":
		if pinned, ok := a.state.ToggleWorkspacePinned(m.TargetWS); ok {
			ws := a.state.Workspaces[m.TargetWS]
			a.recomputeAndSync(ctx)
			a.ensureWorkspaceVisibleInSidebar(m.TargetWS)
			if pinned {
				a.state.SetToast("Pinned "+ws.Name, false, 1800*time.Millisecond)
			} else {
				a.state.SetToast("Unpinned "+ws.Name, false, 1800*time.Millisecond)
			}
		}
	case "row:ws_new_tab":
		a.state.SwitchWorkspace(m.TargetWS)
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.openLauncher(ctx)
	case "row:ws_rename":
		a.state.SwitchWorkspace(m.TargetWS)
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionRenameWorkspace})
	case "row:ws_worktrees":
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.openWorktreesModal(m.TargetWS)
	case "row:ws_close":
		a.state.SwitchWorkspace(m.TargetWS)
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionCloseWorkspace})
	case "left:board":
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.openBoardModal()
	case "left:new_ws":
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
	case "left:toggle_mode":
		a.toggleSidebarPanelMode(ctx)
	case "left:worktrees":
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.openWorktreesModal(a.state.ActiveWorkspace)
	case "left:machines":
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionOpenMachines})
	case "left:herd_group":
		a.cfg.SidebarGroupBy = a.state.CycleSidebarGroupBy()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarGroupToast(a.cfg.SidebarGroupBy), false, 1800*time.Millisecond)
	case "left:herd_sort":
		a.cfg.SidebarSortBy, a.cfg.SidebarSortDir = a.state.CycleSidebarSort()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarSortToast(a.cfg.SidebarSortBy, a.cfg.SidebarSortDir), false, 1800*time.Millisecond)
	case "left:herd_attn":
		a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarFilterToast(a.cfg.SidebarAttentionOnly), false, 1800*time.Millisecond)
	case "left:zoom":
		if !a.geom.IsMobile {
			a.setPanelZoom(ctx, "sidebar", "toggle")
		}
	case "left:swap", "right:swap":
		a.swapPanels(ctx)
	case "left:orient", "right:orient":
		a.rotatePanels(ctx)
	case "left:close":
		a.hideSidebarDock(ctx)
	case "right:toggle_mode":
		a.toggleDrawerPanelMode(ctx)
	case "right:refresh":
		a.refreshDrawer(ctx, false)
	case "right:hidden":
		a.state.Drawer.IncludeHidden = !a.state.Drawer.IncludeHidden
		a.refreshDrawer(ctx, false)
	case "right:wrap":
		a.toggleDrawerPreviewWrap()
	case "right:zoom":
		if !a.geom.IsMobile {
			a.setPanelZoom(ctx, "drawer", "toggle")
		}
	case "right:close":
		a.closeDrawer(ctx)
		if !a.focusLastTerminalPane(ctx) {
			a.returnFocusToTerminal()
			a.recomputeAndSync(ctx)
		}
	}
}
