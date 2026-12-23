package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

// --- Modal Input Handlers ---

func (a *App) handleModalKey(ctx context.Context, ev *tcell.EventKey) {
	m := a.state.Modal
	if m == nil {
		return
	}
	switch m.Kind {
	case state.ModalNavigator:
		a.handleNavigatorModalKey(ctx, m, ev)
	case state.ModalHelp:
		a.handleHelpModalKey(m, ev)
	case state.ModalSettings:
		a.handleSettingsModalKey(ctx, m, ev)
	case state.ModalInput:
		a.handleInputModalKey(ctx, m, ev)
	case state.ModalNewWorkspace:
		a.handleNewWorkspaceModalKey(ctx, m, ev)
	case state.ModalConfirm:
		a.handleConfirmModalKey(ctx, m, ev)
	case state.ModalMachines:
		a.handleMachinesModalKey(ctx, m, ev)
	case state.ModalWorktrees:
		a.handleWorktreesModalKey(ctx, m, ev)
	case state.ModalNewWorktree:
		a.handleNewWorktreeModalKey(ctx, m, ev)
	case state.ModalLauncher:
		a.handleLauncherModalKey(ctx, m, ev)
	case state.ModalPalette:
		a.handlePaletteModalKey(ctx, m, ev)
	case state.ModalPaneTransfer:
		a.handlePaneTransferModalKey(ctx, m, ev)
	case state.ModalUpdate:
		a.handleUpdateModalKey(ctx, ev)
	case state.ModalShipMenu:
		a.handleShipMenuModalKey(ctx, m, ev)
	case state.ModalRowActions:
		a.handleRowActionsModalKey(ctx, m, ev)
	case state.ModalTabList:
		a.handleTabListModalKey(ctx, m, ev)
	case state.ModalPaneList:
		a.handlePaneListModalKey(ctx, m, ev)
	case state.ModalCoreHealth:
		a.handleCoreHealthModalKey(m, ev)
	case state.ModalBoard:
		a.handleBoardModalKey(ctx, m, ev)
	case state.ModalPicker:
		a.handlePickerModalKey(m, ev)
	case state.ModalReport:
		a.handleReportModalKey(ctx, m, ev)
	case state.ModalInbox:
		a.handleInboxModalKey(ctx, m, ev)
	}
}

func (a *App) openShipMenuModal() {
	if a.state.Modal != nil && a.state.Modal.Kind == state.ModalShipMenu {
		a.state.Modal = nil
		return
	}
	a.state.Modal = &state.ModalState{
		Kind:  state.ModalShipMenu,
		Title: "Ship",
	}
}

func (a *App) handleShipMenuModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := ui.BuildShipMenuItemsForViewport(a.state, a.geom.IsMobile)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if len(items) > 0 {
			m.Selected = (m.Selected - 1 + len(items)) % len(items)
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if len(items) > 0 {
			m.Selected = (m.Selected + 1) % len(items)
		}
	case tcell.KeyEnter:
		a.executeShipMenuItem(ctx, m.Selected)
	case tcell.KeyRune:
		r := ev.Rune()
		switch r {
		case 'q':
			a.state.Modal = nil
		case 'j':
			if len(items) > 0 {
				m.Selected = (m.Selected + 1) % len(items)
			}
		case 'k':
			if len(items) > 0 {
				m.Selected = (m.Selected - 1 + len(items)) % len(items)
			}
		default:
			for i, it := range items {
				if it.Hotkey == r {
					a.executeShipMenuItem(ctx, i)
					return
				}
			}
		}
	}
}

func (a *App) executeShipMenuItem(ctx context.Context, idx int) {
	items := ui.BuildShipMenuItemsForViewport(a.state, a.geom.IsMobile)
	if idx < 0 || idx >= len(items) {
		a.state.Modal = nil
		return
	}
	item := items[idx]
	a.state.Modal = nil

	closeMobileOverlays := func() {
		a.state.MobileInboxOpen = false
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
		}
	}

	switch item.ID {
	case "menu:active_tab":
		closeMobileOverlays()
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.state.MarkFocusedSeen()
		a.recomputeAndSync(ctx)
	case "menu:spaces":
		if a.state.EffectivePanelZoom() == "drawer" {
			a.clearPanelZoom()
		}
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
			a.state.MobileInboxOpen = true
		} else {
			a.state.SidebarVisible = true
			a.cfg.SidebarVisible = true
		}
		a.state.FocusDockPane(state.DockSpacesPaneID)
		if a.state.SelectedWorkspace < 0 || a.state.SelectedWorkspace >= len(a.state.Workspaces) {
			a.state.SelectedWorkspace = a.state.ActiveWorkspace
		}
		a.state.SelectedSpaceTab = -1
		a.recomputeAndSync(ctx)
	case "menu:herd":
		if a.state.EffectivePanelZoom() == "drawer" {
			a.clearPanelZoom()
		}
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
			a.state.MobileInboxOpen = true
		} else {
			a.state.SidebarVisible = true
			a.cfg.SidebarVisible = true
		}
		a.state.FocusDockPane(state.DockHerdPaneID)
		a.recomputeAndSync(ctx)
	case "menu:files":
		a.state.MobileInboxOpen = false
		a.openDrawerTab(ctx, ui.DrawerTabFiles, false)
	case "menu:changes":
		a.state.MobileInboxOpen = false
		a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	case "menu:new_tab":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.openLauncher(ctx)
	case "menu:palette":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.executeBinding(ctx, config.Binding{Action: config.ActionCommandPalette})
	case "menu:board", "menu:alerts":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.openBoardModal()
	case "menu:worktrees":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.executeBinding(ctx, config.Binding{Action: config.ActionOpenWorktrees})
	case "menu:copy_mode":
		closeMobileOverlays()
		a.executeBinding(ctx, config.Binding{Action: config.ActionCopyMode})
	case "menu:settings":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.executeBinding(ctx, config.Binding{Action: config.ActionSettings})
	case "menu:detach":
		a.state.Modal = &state.ModalState{
			Kind:           state.ModalConfirm,
			Title:          "Detach Session",
			ConfirmMessage: "Detach from ship? Your terminals keep running in herdr-core.",
			ConfirmAction:  state.ConfirmDetach,
		}
	case "menu:new_space":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
	case "menu:run_cmd":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.executeBinding(ctx, config.Binding{Action: config.ActionRunCommand})
	case "menu:check_updates":
		a.checkForUpdates(ctx, true, true)
	case "menu:report_issue":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.openReportModal(ctx, false)
	case "menu:inbox":
		closeMobileOverlays()
		a.returnFocusToTerminal()
		a.openInboxModal("", false)
	}
}

func (a *App) confirmNavigatorSelection(ctx context.Context, m *state.ModalState) {
	items := a.state.BuildNavigatorItems(m.Query)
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
	a.state.Modal = nil
	switch it.Kind {
	case "workspace":
		a.state.SwitchWorkspace(it.WorkspaceIdx)
	case "pane":
		a.state.FocusLocation(state.PaneLocation{
			WorkspaceIdx: it.WorkspaceIdx,
			TabIdx:       it.TabIdx,
			PaneID:       it.PaneID,
			TerminalAddr: it.TerminalAddr,
		})
	case "terminal":
		// Adopt unmounted live terminal into a new tab in current workspace.
		if len(a.state.Workspaces) == 0 {
			a.state.AddWorkspace("adopted", a.opts.InitialCwd, "", it.TerminalAddr)
		} else {
			a.state.AddTab(a.state.ActiveWorkspace, "", it.TerminalAddr)
		}
		a.syncWhereLabels()
	}
	a.recomputeAndSync(ctx)
}

func (a *App) handleNavigatorModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := a.state.BuildNavigatorItems(m.Query)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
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
	case tcell.KeyEnter:
		a.confirmNavigatorSelection(ctx, m)
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
		m.Selected = 0
		m.Scroll = 0
	}
}

func (a *App) startKeybindCapture(m *state.ModalState) {
	_, entries := ui.BuildHelpDisplay(a.keymap, m.Query)
	if len(entries) == 0 {
		return
	}
	idx := m.Selected
	if idx < 0 {
		idx = 0
	}
	if idx >= len(entries) {
		idx = len(entries) - 1
	}
	entry := entries[idx]
	if entry.Indexed {
		a.state.SetToast("1..9 range bindings are edited in config.toml", false, 2500*time.Millisecond)
		return
	}
	m.CaptureKey = true
	m.CaptureDirect = entry.IsPrefix
	m.CaptureField = entry.Field
	m.CaptureLabel = entry.Label
	m.PendingSpec = ""
	m.ConflictSummary = ""
}

func (a *App) applyCapturedKeybind(m *state.ModalState, spec string, override bool) {
	field := m.CaptureField
	label := m.CaptureLabel
	if field == "" {
		m.CaptureKey = false
		return
	}
	if spec == "" {
		if field == "prefix" {
			a.state.SetToast("Prefix key cannot be unbound", true, 2500*time.Millisecond)
			m.CaptureKey = false
			return
		}
		config.SetActionSpecs(&a.cfg.Keys, field, nil)
		a.rebuildKeymap()
		m.KeysDirty = true
		m.CaptureKey = false
		m.PendingSpec = ""
		m.ConflictSummary = ""
		a.state.SetToast("Unbound "+label+" (Ctrl+S to save)", false, 2500*time.Millisecond)
		return
	}
	if !override && field != "prefix" {
		conflicts := config.FindKeyConflicts(a.cfg.Keys, field, spec)
		if len(conflicts) > 0 {
			names := make([]string, 0, len(conflicts))
			for _, c := range conflicts {
				names = append(names, c.Label)
			}
			m.PendingSpec = spec
			m.ConflictSummary = strings.Join(names, ", ")
			return
		}
	}
	if override && field != "prefix" {
		config.RemoveKeyConflicts(&a.cfg.Keys, field, spec)
	}
	config.SetActionSpecs(&a.cfg.Keys, field, []string{spec})
	a.rebuildKeymap()
	m.KeysDirty = true
	m.CaptureKey = false
	m.PendingSpec = ""
	m.ConflictSummary = ""
	a.state.SetToast(fmt.Sprintf("Bound %s → %s (Ctrl+S to save)", label, spec), false, 2500*time.Millisecond)
}

func (a *App) resetSelectedKeybind(m *state.ModalState) {
	_, entries := ui.BuildHelpDisplay(a.keymap, m.Query)
	if len(entries) == 0 || m.Selected < 0 || m.Selected >= len(entries) {
		return
	}
	entry := entries[m.Selected]
	def := config.DefaultActionSpecs(entry.Field)
	config.SetActionSpecs(&a.cfg.Keys, entry.Field, def)
	a.rebuildKeymap()
	m.KeysDirty = true
	m.CaptureKey = false
	m.PendingSpec = ""
	m.ConflictSummary = ""
	a.state.SetToast("Reset "+entry.Label+" to default", false, 2000*time.Millisecond)
}

func (a *App) saveKeybindsToConfig(m *state.ModalState) {
	if err := a.saveConfig(); err != nil {
		a.reportRuntimeError("config", "Save failed: "+err.Error(), err, 3*time.Second)
		return
	}
	m.KeysDirty = false
	a.state.SetToast("Saved keybindings to config.toml", false, 2*time.Second)
}

func (a *App) handleHelpModalKey(m *state.ModalState, ev *tcell.EventKey) {
	if m.CaptureKey {
		if m.PendingSpec != "" {
			switch ev.Key() {
			case tcell.KeyEscape:
				m.CaptureKey = false
				m.PendingSpec = ""
				m.ConflictSummary = ""
			case tcell.KeyEnter:
				a.applyCapturedKeybind(m, m.PendingSpec, true)
			case tcell.KeyRune:
				if ev.Rune() == 'y' || ev.Rune() == 'Y' {
					a.applyCapturedKeybind(m, m.PendingSpec, true)
				} else if ev.Rune() == 'n' || ev.Rune() == 'N' {
					m.CaptureKey = false
					m.PendingSpec = ""
					m.ConflictSummary = ""
				}
			}
			return
		}
		switch ev.Key() {
		case tcell.KeyEscape:
			m.CaptureKey = false
			return
		case tcell.KeyCtrlD:
			if m.CaptureField != "prefix" {
				m.CaptureDirect = !m.CaptureDirect
			}
			return
		case tcell.KeyBackspace, tcell.KeyBackspace2, tcell.KeyDelete:
			a.applyCapturedKeybind(m, "", false)
			return
		}
		usePrefix := m.CaptureField != "prefix" && !m.CaptureDirect
		spec, ok := config.FormatEventCombo(ev, usePrefix)
		if !ok {
			a.state.SetToast("Unsupported key for binding", true, 2*time.Second)
			return
		}
		a.applyCapturedKeybind(m, spec, false)
		return
	}

	_, entries := ui.BuildHelpDisplay(a.keymap, m.Query)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if m.Selected+1 < len(entries) {
			m.Selected++
		}
	case tcell.KeyPgUp:
		m.Selected = maxInt(0, m.Selected-8)
	case tcell.KeyPgDn:
		if len(entries) > 0 {
			m.Selected = minInt(len(entries)-1, m.Selected+8)
		}
	case tcell.KeyEnter:
		a.startKeybindCapture(m)
	case tcell.KeyCtrlR:
		a.resetSelectedKeybind(m)
	case tcell.KeyCtrlS:
		a.saveKeybindsToConfig(m)
	case tcell.KeyCtrlU:
		m.Query = ""
		m.Selected = 0
		m.Scroll = 0
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
		m.Selected = 0
		m.Scroll = 0
	}
}

func (a *App) adjustSettingRow(ctx context.Context, m *state.ModalState, delta int) {
	rows := ui.FilterSettingsRows(a.cfg, m.Query)
	if m.Selected < 0 || m.Selected >= len(rows) {
		return
	}
	switch rows[m.Selected].Key {
	case "theme":
		cur := 0
		for i, name := range config.BuiltinThemes {
			if name == a.cfg.Theme {
				cur = i
				break
			}
		}
		next := (cur + delta + len(config.BuiltinThemes)) % len(config.BuiltinThemes)
		a.cfg.Theme = config.BuiltinThemes[next]
		a.palette = config.PaletteForConfig(a.cfg)
		a.omarchyThemeSig = config.OmarchyThemeSignature()
		a.syncDisplayFacts()
	case "focus_color":
		cur := -1
		for i, name := range config.BuiltinFocusColors {
			if name == a.cfg.FocusColor {
				cur = i
				break
			}
		}
		if cur < 0 {
			// Custom hex -> step cleanly into the preset ring.
			if delta < 0 {
				cur = len(config.BuiltinFocusColors)
			} else {
				cur = -1
			}
		}
		next := (cur + delta + len(config.BuiltinFocusColors)) % len(config.BuiltinFocusColors)
		a.cfg.FocusColor = config.BuiltinFocusColors[next]
		a.palette = config.PaletteForConfig(a.cfg)
		a.syncDisplayFacts()
	case "row_density":
		if a.cfg.RowDensity == "compact" {
			a.cfg.RowDensity = "comfortable"
		} else {
			a.cfg.RowDensity = "compact"
		}
		a.recomputeAndSync(ctx)
		a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		a.ensureDrawerListVisible()
	case "icon_style":
		styles := []string{"unicode", "nerd", "off"}
		cur := 0
		for i, s := range styles {
			if s == a.cfg.IconStyle {
				cur = i
				break
			}
		}
		a.cfg.IconStyle = styles[(cur+delta+len(styles))%len(styles)]
		a.recomputeAndSync(ctx)
	case "status_indicators":
		if a.cfg.StatusIndicators == "symbols" {
			a.cfg.StatusIndicators = "dots"
		} else {
			a.cfg.StatusIndicators = "symbols"
		}
	case "animate_spinner":
		a.cfg.AnimateSpinner = !a.cfg.AnimateSpinner
	case "dim_inactive_panes":
		a.cfg.DimInactivePanes = !a.cfg.DimInactivePanes
	case "graphics":
		modes := []string{"auto", "all", "off"}
		cur := 0
		for i, mode := range modes {
			if mode == strings.ToLower(strings.TrimSpace(a.cfg.Graphics)) {
				cur = i
				break
			}
		}
		a.cfg.Graphics = modes[(cur+delta+len(modes))%len(modes)]
		a.applyGraphicsConfigChange()
	case "notifications":
		modes := []string{"auto", "osc", "desktop", "off"}
		cur := 0
		for i, mode := range modes {
			if mode == a.cfg.Notifications {
				cur = i
				break
			}
		}
		a.cfg.Notifications = modes[(cur+delta+len(modes))%len(modes)]
	case "bell_on_alert":
		a.cfg.BellOnAlert = !a.cfg.BellOnAlert
	case "layout_mode":
		modes := []string{"auto", "desktop", "mobile"}
		cur := 0
		for i, mode := range modes {
			if mode == a.cfg.LayoutMode {
				cur = i
				break
			}
		}
		next := modes[(cur+delta+len(modes))%len(modes)]
		a.cfg.LayoutMode = next
		a.state.LayoutMode = next
		if next == "desktop" {
			a.state.MobileInboxOpen = false
		}
		a.recomputeAndSync(ctx)
	case "panel_orientation":
		modes := []string{"auto", "horizontal", "vertical"}
		cur := 0
		for i, mode := range modes {
			if mode == a.cfg.PanelOrientation {
				cur = i
				break
			}
		}
		next := modes[(cur+delta+len(modes))%len(modes)]
		a.cfg.PanelOrientation = next
		a.state.PanelOrientation = next
		a.recomputeAndSync(ctx)
	case "panel_swapped":
		a.cfg.PanelSwapped = !a.cfg.PanelSwapped
		a.state.PanelSwapped = a.cfg.PanelSwapped
		a.recomputeAndSync(ctx)
	case "sidebar_panel_mode":
		if a.cfg.SidebarPanelMode == "tabbed" {
			a.cfg.SidebarPanelMode = "split"
		} else {
			a.cfg.SidebarPanelMode = "tabbed"
		}
		a.state.SidebarPanelMode = a.cfg.SidebarPanelMode
		a.recomputeAndSync(ctx)
	case "drawer_panel_mode":
		if a.cfg.DrawerPanelMode == "tabbed" {
			a.cfg.DrawerPanelMode = "split"
		} else {
			a.cfg.DrawerPanelMode = "tabbed"
		}
		a.state.Drawer.PanelMode = a.cfg.DrawerPanelMode
		a.recomputeAndSync(ctx)
	case "sidebar_visible":
		a.cfg.SidebarVisible = !a.cfg.SidebarVisible
		a.state.SidebarVisible = a.cfg.SidebarVisible
		a.recomputeAndSync(ctx)
	case "sidebar_width":
		a.cfg.SidebarWidth += delta * 2
		if a.cfg.SidebarWidth < 14 {
			a.cfg.SidebarWidth = 14
		}
		if a.cfg.SidebarWidth > 60 {
			a.cfg.SidebarWidth = 60
		}
		a.state.SidebarWidth = a.cfg.SidebarWidth
		a.recomputeAndSync(ctx)
	case "sidebar_group_by":
		modes := []string{"type", "agent", "machine", "none"}
		cur := 0
		for i, mode := range modes {
			if mode == a.cfg.SidebarGroupBy {
				cur = i
				break
			}
		}
		a.cfg.SidebarGroupBy = modes[(cur+delta+len(modes))%len(modes)]
		a.state.SidebarGroupBy = a.cfg.SidebarGroupBy
		a.state.SidebarAgentScroll = 0
		a.state.SelectedAgentRow = 0
		a.recomputeAndSync(ctx)
	case "sidebar_sort_by":
		modes := []string{"attention", "updated", "name"}
		cur := 0
		for i, mode := range modes {
			if mode == a.cfg.SidebarSortBy {
				cur = i
				break
			}
		}
		next := modes[(cur+delta+len(modes))%len(modes)]
		a.cfg.SidebarSortBy = next
		a.state.SidebarSortBy = next
		if next == "name" {
			a.cfg.SidebarSortDir = "asc"
		} else {
			a.cfg.SidebarSortDir = "desc"
		}
		a.state.SidebarSortDir = a.cfg.SidebarSortDir
		a.state.SidebarAgentScroll = 0
		a.state.SelectedAgentRow = 0
		a.recomputeAndSync(ctx)
	case "sidebar_sort_dir":
		a.cfg.SidebarSortDir = a.state.ToggleSidebarSortDir()
		a.recomputeAndSync(ctx)
	case "sidebar_attention_only":
		a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
		a.recomputeAndSync(ctx)
	case "show_tab_bar":
		a.cfg.ShowTabBar = !a.cfg.ShowTabBar
		a.state.TabBarVisible = a.cfg.ShowTabBar
		a.recomputeAndSync(ctx)
	case "show_status_bar":
		a.cfg.ShowStatusBar = !a.cfg.ShowStatusBar
		a.state.StatusBarVisible = a.cfg.ShowStatusBar
		a.recomputeAndSync(ctx)
	case "mouse":
		a.cfg.Mouse = !a.cfg.Mouse
		a.mouseMotionEnabled = false
		a.cancelPaneMouseCapture()
		a.mouseCapSwallow = false
		if a.screen != nil {
			if a.cfg.Mouse {
				a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
			} else {
				a.screen.DisableMouse()
			}
		}
	case "confirm_close":
		a.cfg.ConfirmClose = !a.cfg.ConfirmClose
	case "keep_terminals":
		a.cfg.KeepTerminals = !a.cfg.KeepTerminals
	case "resume_agents":
		modes := []string{"prompt", "auto", "off"}
		idx := 0
		for i, v := range modes {
			if strings.EqualFold(v, a.cfg.ResumeAgents) {
				idx = i
				break
			}
		}
		if delta < 0 {
			idx = (idx + len(modes) - 1) % len(modes)
		} else {
			idx = (idx + 1) % len(modes)
		}
		a.cfg.ResumeAgents = modes[idx]
	case "resume_delay_ms":
		a.cfg.ResumeDelayMs += delta * 50
		if a.cfg.ResumeDelayMs < 0 {
			a.cfg.ResumeDelayMs = 0
		}
		if a.cfg.ResumeDelayMs > 5000 {
			a.cfg.ResumeDelayMs = 5000
		}
	case "check_updates":
		a.cfg.CheckUpdates = !a.cfg.CheckUpdates
		if a.cfg.CheckUpdates && a.state.Update == nil {
			a.startBackgroundUpdateCheck(ctx)
		}
	case "scrollback_lines":
		a.cfg.ScrollbackLines += delta * 1000
		if a.cfg.ScrollbackLines < 1000 {
			a.cfg.ScrollbackLines = 1000
		}
		if a.cfg.ScrollbackLines > 100000 {
			a.cfg.ScrollbackLines = 100000
		}
	case "keybindings":
		a.state.Modal = &state.ModalState{Kind: state.ModalHelp, Title: "Keybindings"}
	case "save":
		if err := a.saveConfig(); err != nil {
			a.reportRuntimeError("config", "Save failed: "+err.Error(), err, 3*time.Second)
		} else {
			a.state.SetToast("Saved config.toml", false, 2*time.Second)
		}
	}
	if a.state.Modal == m && m.Kind == state.ModalSettings {
		after := ui.FilterSettingsRows(a.cfg, m.Query)
		if len(after) == 0 {
			m.Selected = 0
		} else if m.Selected >= len(after) {
			m.Selected = len(after) - 1
		}
	}
}

func (a *App) handleSettingsModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	rows := ui.FilterSettingsRows(a.cfg, m.Query)
	switch ev.Key() {
	case tcell.KeyEscape:
		if m.Query != "" {
			m.Query = ""
			m.Selected = 0
			m.Scroll = 0
		} else {
			a.state.Modal = nil
		}
	case tcell.KeyUp, tcell.KeyCtrlP:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if m.Selected+1 < len(rows) {
			m.Selected++
		}
	case tcell.KeyPgUp:
		m.Selected = maxInt(0, m.Selected-8)
	case tcell.KeyPgDn:
		if len(rows) > 0 {
			m.Selected = minInt(len(rows)-1, m.Selected+8)
		}
	case tcell.KeyLeft:
		a.adjustSettingRow(ctx, m, -1)
	case tcell.KeyRight, tcell.KeyEnter:
		a.adjustSettingRow(ctx, m, +1)
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if len(m.Query) > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.Query)
			m.Query = m.Query[:len(m.Query)-sz]
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyCtrlU:
		if m.Query != "" {
			m.Query = ""
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyCtrlW:
		if m.Query != "" {
			trimmed := strings.TrimRight(m.Query, " ")
			if idx := strings.LastIndexByte(trimmed, ' '); idx >= 0 {
				m.Query = trimmed[:idx+1]
			} else {
				m.Query = ""
			}
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyRune:
		r := ev.Rune()
		if r >= 32 {
			m.Query += string(r)
			m.Selected = 0
			m.Scroll = 0
		}
	}
	if a.state.Modal == m && m.Kind == state.ModalSettings {
		after := ui.FilterSettingsRows(a.cfg, m.Query)
		if len(after) == 0 {
			m.Selected = 0
		} else if m.Selected >= len(after) {
			m.Selected = len(after) - 1
		}
	}
}

func (a *App) confirmInputModal(ctx context.Context, m *state.ModalState) {
	val := strings.TrimSpace(m.Query)
	action := m.InputAction
	targetWS, targetTab, targetPane := m.TargetWS, m.TargetTab, m.TargetPane
	a.state.Modal = nil
	switch action {
	case state.InputRenameWorkspace:
		if a.state.RenameWorkspace(targetWS, val) {
			a.syncWhereLabels()
		}
	case state.InputRenameTab:
		if a.state.RenameTab(targetWS, targetTab, val) {
			a.syncWhereLabels()
		}
	case state.InputRenamePane:
		if m.TargetAddr != "" {
			_ = a.renameAgent(m.TargetAddr, val, false)
		} else if tab := a.state.CurrentTab(); tab != nil {
			if p := tab.Panes[targetPane]; p != nil {
				p.CustomName = val
				a.state.StateDirty = true
			}
		}
	case state.InputRenameAgent:
		if m.TargetAddr != "" {
			if err := a.renameAgent(m.TargetAddr, val, false); err != nil {
				a.reportRuntimeError("hc", "Rename failed: "+err.Error(), err, 3*time.Second)
			} else if val == "" {
				a.state.SetToast("Reset agent name ("+state.MaskTargetIP(m.TargetAddr)+")", false, 1800*time.Millisecond)
			} else {
				a.state.SetToast("Renamed agent to "+val, false, 1800*time.Millisecond)
			}
		}
	case state.InputNewWorkspacePath:
		a.createWorkspace(ctx, val, "")
	case state.InputAddMachine:
		if val != "" {
			if c := a.currentClient(); c != nil {
				go func() {
					mctx, cancel := context.WithTimeout(a.bgCtx(), 20*time.Second)
					err := c.AddMachine(mctx, hc.MachineAddParams{Target: val})
					cancel()
					var ms []hc.MachineView
					var listErr error
					if err == nil {
						lctx, lcancel := context.WithTimeout(a.bgCtx(), 5*time.Second)
						ms, listErr = c.ListMachines(lctx)
						lcancel()
					}
					a.post(func() {
						if err != nil {
							a.reportRuntimeError("hc", "machine add failed: "+state.MaskTargetIP(err.Error()), err, 4*time.Second)
						} else {
							if listErr == nil {
								a.state.Machines = ms
							}
							a.state.SetToast("Added machine "+state.MaskTargetIP(val), false, 3*time.Second)
						}
						a.markDirty()
					})
				}()
			}
		}
	case state.InputRunCommand:
		if val != "" {
			a.splitFocused(ctx, layout.SplitVertical, nil, val)
		}
	case state.InputSendToTerminal:
		if val != "" {
			a.sendQuickReply(ctx, m.TargetAddr, m.Extra, val)
		}
	case state.InputSaveRecipe:
		if val != "" {
			rec, err := a.CaptureWorkspaceRecipe(val, "")
			if err != nil {
				a.reportRuntimeError("config", "Save recipe failed: "+err.Error(), err, 4*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Saved recipe %q (%d tabs)", rec.Name, len(rec.Tabs)), false, 2500*time.Millisecond)
			}
		}
	case state.InputSaveSquadRecipe:
		panes := a.pendingSquadPanes
		a.pendingSquadPanes = nil
		if val != "" && len(panes) > 0 {
			rec := buildSquadRecipe(val, panes, true)
			if err := a.cfg.UpsertRecipe(rec); err != nil {
				a.reportRuntimeError("config", "Save squad recipe failed: "+err.Error(), err, 4*time.Second)
			} else if err := a.saveConfig(); err != nil {
				a.reportRuntimeError("config", "Save config failed: "+err.Error(), err, 4*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Saved squad recipe %q (%d panes)", rec.Name, len(panes)), false, 2500*time.Millisecond)
			}
		}
	case state.InputWatchOutput:
		if val != "" {
			a.startOutputWatch(m.TargetAddr, m.Extra, val)
		}
	case state.InputPutFile:
		if val != "" {
			a.putLocalFileToPane(val, m.TargetPane, m.TargetAddr)
		}
	case state.InputCLIPrompt:
		a.resolveCLIPrompt(m.PromptID, cliPromptResult{OK: true, Value: m.Query})
	}
}

func (a *App) handleInputModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		if m.PromptID != 0 {
			a.resolveCLIPrompt(m.PromptID, cliPromptResult{Cancelled: true})
		}
		a.state.Modal = nil
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
		}
	case tcell.KeyCtrlU:
		m.Query = ""
	case tcell.KeyEnter:
		a.confirmInputModal(ctx, m)
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
	}
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func (a *App) confirmCloseWorkspaceModal(wsIdx int) *state.ModalState {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return nil
	}
	ws := a.state.Workspaces[wsIdx]
	paneCount := 0
	termCount := 0
	for _, tab := range ws.Tabs {
		if tab != nil && tab.Layout != nil {
			paneCount += tab.Layout.PaneCount()
		} else if tab != nil {
			paneCount += len(tab.Panes)
		}
		if tab != nil {
			for _, p := range tab.Panes {
				if p != nil && !p.IsWidget() {
					termCount++
				}
			}
		}
	}
	var msg string
	if termCount == 0 {
		msg = fmt.Sprintf("Close workspace %q (%s, %s)?",
			ws.Name,
			pluralCount(len(ws.Tabs), "tab", "tabs"),
			pluralCount(paneCount, "pane", "panes"),
		)
	} else {
		msg = fmt.Sprintf("Close workspace %q and kill %s (%s)?",
			ws.Name,
			pluralCount(len(ws.Tabs), "tab", "tabs"),
			pluralCount(paneCount, "pane", "panes"),
		)
	}
	return &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Close Workspace",
		ConfirmAction:  state.ConfirmCloseWorkspace,
		ConfirmMessage: msg,
		TargetWS:       wsIdx,
	}
}

func (a *App) confirmCloseTabModal(wsIdx, tabIdx int) *state.ModalState {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return nil
	}
	ws := a.state.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[tabIdx]
	paneCount := len(tab.Panes)
	if tab.Layout != nil {
		paneCount = tab.Layout.PaneCount()
	}
	name := a.state.TabDisplayName(tab)
	msg := fmt.Sprintf("Close tab %q and kill %s?", name, pluralCount(paneCount, "pane", "panes"))
	return &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Close Tab",
		ConfirmAction:  state.ConfirmCloseTab,
		ConfirmMessage: msg,
		TargetWS:       wsIdx,
		TargetTab:      tabIdx,
	}
}

func (a *App) confirmClosePaneModal(pane *state.Pane) *state.ModalState {
	if pane == nil || pane.IsWidget() {
		return nil
	}
	t := a.state.Terminals[pane.TerminalAddr]
	label := state.TerminalCustomName(t, pane)
	msg := fmt.Sprintf("Close pane %s and kill its terminal?", pane.TerminalAddr)
	if label != "" && label != pane.TerminalAddr {
		msg = fmt.Sprintf("Close pane %q (%s) and kill its terminal?", label, pane.TerminalAddr)
	}
	return &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Close Pane",
		ConfirmAction:  state.ConfirmClosePane,
		ConfirmMessage: msg,
		TargetPane:     pane.ID,
	}
}

func (a *App) confirmInterruptAgentModal(addr, displayName string) *state.ModalState {
	if addr == "" {
		return nil
	}
	label := displayName
	if label == "" {
		label = addr
	}
	msg := fmt.Sprintf("Send Ctrl+C (SIGINT) to %q (%s)?", label, addr)
	if label == addr {
		msg = fmt.Sprintf("Send Ctrl+C (SIGINT) to %s?", addr)
	}
	return &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Interrupt Agent",
		ConfirmAction:  state.ConfirmInterruptAgent,
		ConfirmMessage: msg,
		TargetAddr:     addr,
		Extra:          displayName,
	}
}

func (a *App) confirmModalAction(ctx context.Context, m *state.ModalState, confirm bool) {
	action := m.ConfirmAction
	targetWS, targetTab, targetPane, targetAddr, extra := m.TargetWS, m.TargetTab, m.TargetPane, m.TargetAddr, m.Extra
	a.state.Modal = nil
	if !confirm {
		return
	}
	switch action {
	case state.ConfirmCloseWorkspace:
		a.closeWorkspaceNow(ctx, targetWS, true, true)
	case state.ConfirmCloseTab:
		a.closeTabNow(ctx, targetWS, targetTab, true, true)
	case state.ConfirmClosePane:
		if targetPane != 0 {
			if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil {
				tab.Layout.SetFocus(targetPane)
			}
		}
		a.closeFocusedPaneNow(ctx, true)
	case state.ConfirmRemoveMachine:
		if targetAddr != "" {
			if c := a.currentClient(); c != nil {
				if err := c.RemoveMachine(ctx, targetAddr); err != nil {
					a.reportRuntimeError("hc", "remove machine failed: "+state.MaskTargetIP(err.Error()), err, 3*time.Second)
				} else {
					lctx, lcancel := context.WithTimeout(a.bgCtx(), 5*time.Second)
					if ms, listErr := c.ListMachines(lctx); listErr == nil {
						a.state.Machines = ms
					}
					lcancel()
					a.state.SetToast("Removed machine "+state.MaskTargetIP(targetAddr), false, 2*time.Second)
				}
			}
		}
	case state.ConfirmRemoveWorktree:
		a.confirmRemoveWorktreeModal(ctx, m)
	case state.ConfirmTrustWorktreeHook:
		a.submitNewWorktreeModal(ctx, m, true)
	case state.ConfirmInterruptAgent:
		a.quickInterruptAgent(ctx, targetAddr, extra)
	case state.ConfirmDetach:
		a.executeBinding(ctx, config.Binding{Action: config.ActionDetach})
	}
}

func (a *App) handleConfirmModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	confirm := false
	cancel := false
	switch ev.Key() {
	case tcell.KeyEscape:
		cancel = true
	case tcell.KeyTab, tcell.KeyBacktab:
		if m.Selected == 1 {
			m.Selected = 0
		} else {
			m.Selected = 1
		}
		return
	case tcell.KeyLeft:
		m.Selected = 0
		return
	case tcell.KeyRight:
		m.Selected = 1
		return
	case tcell.KeyEnter:
		// Safe default: Selected == 0 is Cancel, so accidental Enter cancels instead of killing.
		if m.Selected == 1 {
			confirm = true
		} else {
			cancel = true
		}
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'y', 'Y':
			confirm = true
		case 'n', 'N', 'q':
			cancel = true
		case 'h':
			m.Selected = 0
			return
		case 'l':
			m.Selected = 1
			return
		}
	}
	if !confirm && !cancel {
		return
	}
	a.confirmModalAction(ctx, m, confirm)
}

func (a *App) openSelectedMachine(ctx context.Context, m *state.ModalState) {
	idx := m.Selected
	a.state.Modal = nil
	if idx <= 0 {
		a.createWorkspace(ctx, a.opts.InitialCwd, "")
	} else if idx-1 < len(a.state.Machines) {
		mc := a.state.Machines[idx-1]
		a.createWorkspace(ctx, "", mc.Name)
	}
}

func (a *App) machineAddPrompt() {
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Add Remote Machine (SSH)",
		Prompt:      "SSH host (e.g. box, user@host, user@host:2222):",
		InputAction: state.InputAddMachine,
	}
}

func (a *App) activateSpaceMachineHeader(ctx context.Context, sr state.SidebarSpaceRow) {
	if sr.MachineCount > 0 || sr.Machine == "" {
		a.state.ToggleSidebarGroupCollapse(state.SpaceMachineGroupKey(sr.Machine))
		a.recomputeAndSync(ctx)
		return
	}
	if sr.MachineState == "disconnected" {
		a.reconnectMachineByName(sr.Machine)
		return
	}
	if sr.MachineState == "connecting" {
		fullLbl, _ := a.state.MachineLabels(sr.Machine)
		a.state.SetToast("Connecting to "+fullLbl+"…", false, 2*time.Second)
		return
	}
	// Connected remote machine with 0 open workspaces: open a workspace directly on it.
	a.state.SelectedSpaceHeaderKey = ""
	a.returnFocusToTerminal()
	a.state.MobileInboxOpen = false
	a.createWorkspace(ctx, "", sr.Machine)
}

func (a *App) reconnectMachineByName(name string) {
	c := a.currentClient()
	if c == nil || name == "" {
		return
	}
	fullLbl, _ := a.state.MachineLabels(name)
	go func() {
		cctx, cancel := context.WithTimeout(a.bgCtx(), 15*time.Second)
		err := c.ConnectMachine(cctx, name)
		cancel()
		lctx, lcancel := context.WithTimeout(a.bgCtx(), 5*time.Second)
		ms, listErr := c.ListMachines(lctx)
		lcancel()
		a.post(func() {
			if listErr == nil {
				a.state.Machines = ms
			}
			if err != nil {
				a.reportRuntimeError("hc", "reconnect failed: "+state.MaskTargetIP(err.Error()), err, 3*time.Second)
			} else {
				a.state.SetToast("Reconnected "+fullLbl, false, 2*time.Second)
			}
			a.markDirty()
		})
	}()
}

func (a *App) machineReconnectSelected(m *state.ModalState) {
	if m.Selected <= 0 || m.Selected-1 >= len(a.state.Machines) {
		return
	}
	a.reconnectMachineByName(a.state.Machines[m.Selected-1].Name)
}

func (a *App) machineRemoveSelected(m *state.ModalState) {
	if m.Selected <= 0 || m.Selected-1 >= len(a.state.Machines) {
		return
	}
	name := a.state.Machines[m.Selected-1].Name
	fullLbl, _ := a.state.MachineLabels(name)
	a.state.Modal = &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Remove Machine",
		ConfirmAction:  state.ConfirmRemoveMachine,
		ConfirmMessage: fmt.Sprintf("Forget remote machine %q? (Its terminals keep running)", fullLbl),
		TargetAddr:     name,
	}
}

func (a *App) handleMachinesModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	total := 1 + len(a.state.Machines)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown:
		if m.Selected+1 < total {
			m.Selected++
		}
	case tcell.KeyEnter, tcell.KeyCtrlO:
		a.openSelectedMachine(ctx, m)
	case tcell.KeyCtrlA:
		a.machineAddPrompt()
	case tcell.KeyCtrlR:
		a.machineReconnectSelected(m)
	case tcell.KeyCtrlD:
		a.machineRemoveSelected(m)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'j':
			if m.Selected+1 < total {
				m.Selected++
			}
		case 'k':
			if m.Selected > 0 {
				m.Selected--
			}
		case 'a':
			a.machineAddPrompt()
		case 'c', 'r':
			a.machineReconnectSelected(m)
		case 'd':
			a.machineRemoveSelected(m)
		}
	}
}
