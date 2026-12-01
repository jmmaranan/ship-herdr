package app

import (
	"context"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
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
		a.state.MobileInboxOpen = false
		if a.state.Drawer.Open {
			a.closeDrawer(ctx)
			return
		}
		a.state.Mode = state.ModeNormal
		a.recomputeAndSync(ctx)
	case "nav:spaces":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.MobileInboxOpen = true
		a.state.NavigateSection = 0
		a.state.SidebarActiveTab = 0
		a.state.SelectedWorkspace = a.state.ActiveWorkspace
		a.state.Mode = state.ModeNavigate
		a.recomputeAndSync(ctx)
		a.ensureSelectedSpaceRowVisible()
	case "nav:herd":
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.MobileInboxOpen = true
		a.state.NavigateSection = 1
		a.state.SidebarActiveTab = 1
		a.selectFirstHerdEntryIfNeeded()
		a.state.Mode = state.ModeNavigate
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
		a.state.Mode = state.ModeDrawer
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
		a.state.Mode = state.ModeDrawer
		a.recomputeAndSync(ctx)
	case "nav:code":
		a.state.MobileInboxOpen = false
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
			return
		}
		a.state.Mode = state.ModeDrawer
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
		a.state.Mode = state.ModeNormal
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
		a.state.Mode = state.ModeNormal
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
	case "rail:alerts":
		a.openNotificationsModal(ctx)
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
	a.state.Modal = &state.ModalState{
		Kind:            state.ModalRowActions,
		Title:           title,
		Prompt:          sub,
		TargetAddr:      entry.TerminalAddr,
		TargetWS:        entry.WorkspaceIdx,
		TargetTab:       entry.TabIdx,
		TargetPane:      entry.PaneID,
		Extra:           entry.Message,
		RowActionKind:   "agent",
		RowActionPinned: entry.Pinned,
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
		Kind:          state.ModalRowActions,
		Title:         ws.Name,
		Prompt:        sub,
		TargetWS:      wsIdx,
		RowActionKind: "workspace",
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
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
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
	case "row:agent_interrupt":
		if m.TargetAddr != "" {
			a.state.Modal = a.confirmInterruptAgentModal(m.TargetAddr, m.Title)
		}
	case "row:ws_switch":
		a.state.SwitchWorkspace(m.TargetWS)
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	case "row:ws_new_tab":
		a.state.SwitchWorkspace(m.TargetWS)
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.openLauncher(ctx)
	case "row:ws_rename":
		a.state.SwitchWorkspace(m.TargetWS)
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionRenameWorkspace})
	case "row:ws_worktrees":
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.openWorktreesModal(m.TargetWS)
	case "row:ws_close":
		a.state.SwitchWorkspace(m.TargetWS)
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.executeBinding(ctx, config.Binding{Action: config.ActionCloseWorkspace})
	}
}
