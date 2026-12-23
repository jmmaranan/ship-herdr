package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func (a *App) handleTcellEvent(ctx context.Context, ev tcell.Event) bool {
	switch e := ev.(type) {
	case *tcell.EventResize:
		_ = a.flushPendingKeys()
		// tcell already resizes its cell buffer before posting EventResize; avoid calling
		// screen.Sync() here (which sets clear=true and flashes stale cells before renderNow).
		// Recompute layout geometry immediately and coalesce PTY Resize RPCs until resizing settles.
		a.recomputeLayoutGeometry()
		a.scheduleDebouncedResize()
		return true
	case *tcell.EventFocus:
		_ = a.flushPendingKeys()
		a.windowFocused = e.Focused
		if !e.Focused {
			a.cancelPaneMouseCapture()
		} else {
			// Clear any swallow latch on focus-in so a release lost while unfocused
			// cannot eat the user's next click.
			a.mouseCapSwallow = false
		}
		if e.Focused {
			a.checkOmarchyThemeReload()
			a.syncSeenLabels()
			a.maybeBackgroundUpdateCheck(ctx, true)
		}
		a.recomputeAndSync(ctx)
		if e.Focused {
			a.refreshGitOnFocusOrResume(ctx)
		}
		return true
	case *tcell.EventPaste:
		flushed := a.flushPendingKeys()
		if e.Start() {
			a.inPaste = true
			a.pasteBuf.Reset()
			return flushed
		}
		a.inPaste = false
		pasted := a.pasteBuf.String()
		a.pasteBuf.Reset()
		if pasted == "" && (a.state.Modal == nil || a.state.Modal.Kind == state.ModalNone) {
			a.pasteClipboardImage(ctx, false)
			return flushed
		}
		return a.handlePastedText(pasted) || flushed
	case *tcell.EventMouse:
		flushed := a.flushPendingKeys()
		a.lastInputAt = time.Now()
		if a.cfg.Mouse {
			return a.handleMouse(ctx, e) || flushed
		}
		return flushed
	case *tcell.EventKey:
		a.lastInputAt = time.Now()
		a.resetGitIdleBackoff("")
		if a.inPaste {
			if e.Key() == tcell.KeyRune {
				a.pasteBuf.WriteRune(e.Rune())
			} else if e.Key() == tcell.KeyEnter {
				a.pasteBuf.WriteByte('\n')
			} else if e.Key() == tcell.KeyTab {
				a.pasteBuf.WriteByte('\t')
			}
			return false
		}
		dirty := a.handleKey(ctx, e)
		if a.mouseCapBtn >= 0 {
			modalOpen := a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone
			modeLeft := (a.state.Mode != state.ModeNormal && a.state.Mode != state.ModePrefix) || a.state.FocusedDockPane != 0
			if modalOpen || modeLeft || a.panesOverlayBlocked() {
				a.cancelPaneMouseCapture()
			} else if tab := a.state.CurrentTab(); tab == nil || tab.Layout == nil || !tab.Layout.Contains(a.mouseCapPane) {
				a.cancelPaneMouseCapture()
			}
		}
		return dirty
	}
	return false
}

func (a *App) handlePastedText(text string) bool {
	if text == "" {
		return false
	}
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
		switch a.state.Modal.Kind {
		case state.ModalInput, state.ModalNavigator, state.ModalHelp, state.ModalPaneTransfer:
			a.state.Modal.Query += clean
			a.state.Modal.Selected = 0
		case state.ModalPicker, state.ModalSettings:
			a.state.Modal.Query += clean
			a.state.Modal.Selected = 0
			a.state.Modal.Scroll = 0
		case state.ModalBoard:
			if a.state.Modal.BoardSearchActive {
				a.state.Modal.Query += clean
				a.syncBoardAfterQueryChange(a.state.Modal)
			}
		case state.ModalPalette:
			a.state.Modal.Query += clean
			a.state.Modal.PaletteItems = a.buildPaletteItems(a.state.Modal.Query)
			a.state.Modal.Selected = 0
			a.state.Modal.Scroll = 0
		case state.ModalLauncher:
			a.handleLauncherPaste(a.state.Modal, clean)
		}
		// Never forward pasted text into a hidden terminal pane while any modal is open.
		return true
	}
	if a.state.IsDrawerFocused() && a.state.Drawer.Focus == int(ui.DrawerFocusFilter) {
		clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
		a.state.Drawer.Filter += clean
		a.rebuildDrawerTreeEntries()
		return true
	}
	if a.state.Mode == state.ModeNormal {
		if wp := a.focusedWidgetPane(); wp != nil {
			clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
			return a.handleWidgetPanePaste(wp, clean)
		}
	}
	// Bracketed paste to focused terminal.
	payload := append([]byte("\x1b[200~"), []byte(text)...)
	payload = append(payload, []byte("\x1b[201~")...)
	return a.sendToFocused(payload)
}

func (a *App) handleKey(ctx context.Context, ev *tcell.EventKey) bool {
	// 1. Active modal captures all keys.
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		_ = a.flushPendingKeys()
		a.handleModalKey(ctx, ev)
		return true
	}

	// 2. Mode-specific handlers.
	if a.geom.MobileInboxOpen && a.state.Mode == state.ModeNormal && ev.Key() == tcell.KeyEscape {
		_ = a.flushPendingKeys()
		a.state.MobileInboxOpen = false
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
		return true
	}
	if a.state.EffectivePanelZoom() != "" && a.state.Mode == state.ModeNormal && !a.state.IsSidebarFocused() && !a.state.IsDrawerFocused() {
		_ = a.flushPendingKeys()
		a.clearPanelZoom()
		a.recomputeAndSync(ctx)
		if ev.Key() == tcell.KeyEscape {
			return true
		}
	}
	switch a.state.Mode {
	case state.ModeCopy:
		_ = a.flushPendingKeys()
		a.handleCopyModeKey(ctx, ev)
		return true
	case state.ModeResize:
		_ = a.flushPendingKeys()
		a.handleResizeModeKey(ctx, ev)
		return true
	case state.ModePrefix:
		_ = a.flushPendingKeys()
		a.handlePrefixKey(ctx, ev)
		return true
	}

	// 3. Normal mode: check prefix trigger, then focused outer dock widget / tab PaneWidget,
	// then direct bindings, else forward to terminal.
	if a.keymap.MatchesPrefix(ev) {
		_ = a.flushPendingKeys()
		a.enterPrefixMode()
		return true
	}
	if a.state.FocusedDockPane != 0 {
		_ = a.flushPendingKeys()
		if !a.dockPaneHasActiveTextInput() {
			if b, ok := a.keymap.MatchDirect(ev); ok {
				prevDock := a.state.FocusedDockPane
				a.returnFocusToTerminal()
				a.dispatchBindingWithPrevDock(ctx, b, state.ModeNormal, prevDock)
				return true
			}
		}
		if a.state.IsSidebarFocused() {
			a.handleNavigateModeKey(ctx, ev)
			return true
		}
		if a.state.IsDrawerFocused() {
			a.handleDrawerKey(ctx, ev)
			return true
		}
	}
	if wp := a.focusedWidgetPane(); wp != nil {
		_ = a.flushPendingKeys()
		if !a.widgetPaneHasActiveTextInput(wp) {
			if b, ok := a.keymap.MatchDirect(ev); ok {
				a.executeBinding(ctx, b)
				return true
			}
		}
		return a.handleWidgetPaneKey(ctx, wp, ev)
	}
	if b, ok := a.keymap.MatchDirect(ev); ok {
		_ = a.flushPendingKeys()
		a.executeBinding(ctx, b)
		return true
	}
	var kittyFlags, modOther uint8
	if _, _, pane := a.state.FocusedPane(); pane != nil {
		if pvt := a.PaneVT(pane.ID); pvt != nil {
			kittyFlags, modOther = pvt.KeyboardState()
		}
	}
	encoded := vt.EncodeKeyWithMode(ev, kittyFlags, modOther)
	if a.batchingKeys && len(encoded) > 0 {
		a.pendingKeyBuf = append(a.pendingKeyBuf, encoded...)
		return false
	}
	// Forwarded PTY keystrokes only need a pre-echo redraw if local UI state (scroll/selection) changed;
	// otherwise readStreamLoop triggers an immediate render as soon as the PTY echo arrives.
	return a.sendToFocused(encoded)
}

func (a *App) enterPrefixMode() {
	a.prefixPrevMode = a.state.Mode
	a.prefixPrevDock = a.state.FocusedDockPane
	a.state.Mode = state.ModePrefix
}

func (a *App) handlePrefixKey(ctx context.Context, ev *tcell.EventKey) {
	prevMode := a.prefixPrevMode
	prevDock := a.prefixPrevDock
	a.prefixPrevMode = state.ModeNormal
	a.prefixPrevDock = 0
	a.returnFocusToTerminal()
	if ev.Key() == tcell.KeyEscape {
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		return
	}
	// Double-prefix forwards the literal prefix byte to the focused terminal (tmux/herdr convention).
	if a.keymap.MatchesPrefix(ev) {
		a.sendToFocused(vt.EncodeKey(ev))
		return
	}
	if b, ok := a.keymap.MatchPrefix(ev); ok {
		a.dispatchBindingWithPrevDock(ctx, b, prevMode, prevDock)
	}
}

func (a *App) dispatchBindingWithPrevDock(ctx context.Context, b config.Binding, prevMode state.InputMode, prevDock layout.PaneID) {
	a.executeBindingWithPrevDock(ctx, b, prevMode, prevDock)
	// Keep underlying dock focus on a zoomed dock widget when a modal-only binding opens.
	if pz := a.state.EffectivePanelZoom(); pz != "" && a.state.FocusedDockPane == 0 && prevDock != 0 {
		if (pz == "sidebar" && (prevDock == state.DockSpacesPaneID || prevDock == state.DockHerdPaneID)) ||
			(pz == "drawer" && (prevDock == state.DockFilesPaneID || prevDock == state.DockChangesPaneID)) {
			a.state.FocusedDockPane = prevDock
		}
	}
}

func (a *App) executeBinding(ctx context.Context, b config.Binding) {
	a.executeBindingWithPrevDock(ctx, b, a.state.Mode, a.state.FocusedDockPane)
}

func (a *App) executeBindingWithPrevMode(ctx context.Context, b config.Binding, prevMode state.InputMode) {
	a.executeBindingWithPrevDock(ctx, b, prevMode, a.state.FocusedDockPane)
}

func (a *App) executeBindingWithPrevDock(ctx context.Context, b config.Binding, prevMode state.InputMode, prevDock layout.PaneID) {
	_ = prevMode
	prevSidebar := prevDock == state.DockSpacesPaneID || prevDock == state.DockHerdPaneID
	prevDrawer := prevDock == state.DockFilesPaneID || prevDock == state.DockChangesPaneID
	if b.Custom != nil {
		a.executeCustomCommand(ctx, *b.Custom)
		return
	}
	switch b.Action {
	case config.ActionHelp:
		a.state.Modal = &state.ModalState{Kind: state.ModalHelp, Title: "Keybindings"}
	case config.ActionCommandPalette:
		a.openCommandPaletteFromDock(prevDock)
	case config.ActionShipMenu:
		a.openShipMenuModal()
	case config.ActionSettings:
		a.state.Modal = &state.ModalState{Kind: state.ModalSettings, Title: "Settings"}
	case config.ActionDetach:
		a.quit = true
	case config.ActionReloadConfig:
		a.reloadConfig()
		a.recomputeAndSync(ctx)
	case config.ActionOpenNotificationTarget:
		if a.state.OpenLatestNotification() {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
		} else {
			a.state.SetToast("No pending notifications", false, 2*time.Second)
		}
	case config.ActionOpenBoard:
		a.openBoardModal()
	case config.ActionOpenInbox:
		a.openInboxModal("", true)
	case config.ActionWorkspacePicker, config.ActionToggleSidebar:
		a.toggleSpacesPanel(ctx, prevSidebar)
	case config.ActionFocusHerd:
		a.toggleHerdPanel(ctx, prevSidebar)
	case config.ActionOpenNavigator:
		a.state.Modal = &state.ModalState{Kind: state.ModalNavigator, Title: "Session Navigator"}
	case config.ActionNewWorkspace:
		a.openNewWorkspaceModal()
	case config.ActionRenameWorkspace:
		if ws := a.state.CurrentWorkspace(); ws != nil {
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalInput,
				Title:       "Rename Workspace",
				Prompt:      "Workspace name:",
				Query:       ws.Name,
				InputAction: state.InputRenameWorkspace,
				TargetWS:    a.state.ActiveWorkspace,
			}
		}
	case config.ActionCloseWorkspace:
		if a.cfg.ConfirmClose {
			if m := a.confirmCloseWorkspaceModal(a.state.ActiveWorkspace); m != nil {
				a.state.Modal = m
			}
		} else if a.state.CurrentWorkspace() != nil {
			a.closeWorkspaceNow(ctx, a.state.ActiveWorkspace, true, true)
		}
	case config.ActionPreviousWorkspace:
		if a.state.PrevWorkspace() {
			a.ensureWorkspaceVisibleInSidebar(a.state.ActiveWorkspace)
			a.recomputeAndSync(ctx)
		}
	case config.ActionNextWorkspace:
		if a.state.NextWorkspace() {
			a.ensureWorkspaceVisibleInSidebar(a.state.ActiveWorkspace)
			a.recomputeAndSync(ctx)
		}
	case config.ActionSwitchWorkspace:
		idx, ok := a.state.WorkspaceAtVisualIndex(b.Index + 1)
		if !ok {
			idx = b.Index
		}
		if a.state.SwitchWorkspace(idx) {
			a.ensureWorkspaceVisibleInSidebar(a.state.ActiveWorkspace)
			a.recomputeAndSync(ctx)
		}
	case config.ActionPreviousAgent:
		if a.state.CycleAgent(-1) {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionNextAgent:
		if a.state.CycleAgent(+1) {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionFocusAgent:
		if a.state.FocusAgent(b.Index) {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionNewTab:
		a.clearPanelZoom()
		a.createTab(ctx)
	case config.ActionRenameTab:
		if tab := a.state.CurrentTab(); tab != nil {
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
				TargetTab:   a.state.CurrentWorkspace().ActiveTab,
			}
		}
	case config.ActionPreviousTab:
		if a.state.PrevTab() {
			a.recomputeAndSync(ctx)
		}
	case config.ActionNextTab:
		if a.state.NextTab() {
			a.recomputeAndSync(ctx)
		}
	case config.ActionMoveTabPrevious:
		if a.state.MoveTab(-1) {
			a.syncWhereLabels()
		}
	case config.ActionMoveTabNext:
		if a.state.MoveTab(+1) {
			a.syncWhereLabels()
		}
	case config.ActionSwitchTab:
		if a.state.SwitchTab(b.Index) {
			a.recomputeAndSync(ctx)
		}
	case config.ActionCloseTab:
		ws := a.state.CurrentWorkspace()
		if ws != nil && a.state.CurrentTab() != nil {
			if a.cfg.ConfirmClose {
				if m := a.confirmCloseTabModal(a.state.ActiveWorkspace, ws.ActiveTab); m != nil {
					a.state.Modal = m
				}
			} else {
				a.closeTabNow(ctx, a.state.ActiveWorkspace, ws.ActiveTab, true, true)
			}
		}
	case config.ActionRenamePane:
		if prevSidebar && a.state.NavigateSection == 1 {
			a.openRenameAgentModal(true)
			return
		}
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
			a.state.SetToast("Cannot rename a widget pane", false, 2*time.Second)
			return
		}
		_, _, pane := a.state.FocusedPane()
		if pane != nil {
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
		}
	case config.ActionSplitVertical:
		a.clearPanelZoom()
		a.splitFocused(ctx, layout.SplitVertical, nil, "")
	case config.ActionSplitHorizontal:
		a.clearPanelZoom()
		a.splitFocused(ctx, layout.SplitHorizontal, nil, "")
	case config.ActionClosePane:
		if prevSidebar {
			a.hideSidebarDock(ctx)
			return
		}
		if prevDrawer {
			a.closeDrawer(ctx)
			if !a.focusLastTerminalPane(ctx) {
				a.returnFocusToTerminal()
				a.recomputeAndSync(ctx)
			}
			return
		}
		_, _, pane := a.state.FocusedPane()
		if pane != nil {
			if pane.IsWidget() {
				a.closeWidgetPaneGuarded(ctx, pane)
				return
			}
			if a.cfg.ConfirmClose {
				if m := a.confirmClosePaneModal(pane); m != nil {
					a.state.Modal = m
				}
			} else {
				a.closeFocusedPaneNow(ctx, true)
			}
		}
	case config.ActionBreakPane:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
			a.state.SetToast("Focus a tab pane first", false, 2*time.Second)
			return
		}
		a.breakFocusedPane(ctx)
	case config.ActionMovePane:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
			a.state.SetToast("Focus a tab pane first", false, 2*time.Second)
			return
		}
		a.openPaneTransferModal("move")
	case config.ActionPaneMenu:
		if prevSidebar && a.state.SidebarVisible && !a.state.ZenMode {
			a.state.FocusDockPane(prevDock)
			a.openLeftDrawerMenuModal()
			if !a.geom.IsMobile && !a.geom.SidebarRect.Empty() {
				a.anchorModalDesktop(a.geom.SidebarRect.X+a.geom.SidebarRect.W-2, a.geom.SidebarRect.Y+1)
			}
			return
		}
		if prevDrawer && a.state.Drawer.Open && !a.state.ZenMode {
			a.state.FocusDockPane(prevDock)
			a.openRightDrawerMenuModal()
			if !a.geom.IsMobile && !a.geom.DrawerRect.Empty() {
				a.anchorModalDesktop(a.geom.DrawerRect.X+a.geom.DrawerRect.W-2, a.geom.DrawerRect.Y+1)
			}
			return
		}
		a.openPaneListModal(0)
		if !a.geom.IsMobile {
			for _, pr := range a.geom.Panes {
				if !state.IsDockPaneID(pr.ID) && pr.IsFocused {
					a.anchorModalDesktop(pr.Rect.X+2, pr.Rect.Y)
					break
				}
			}
		}
	case config.ActionCyclePaneLayout:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
			a.state.SetToast("Focus a tab pane first", false, 2*time.Second)
			return
		}
		a.cycleFocusedPaneLayout(ctx)
	case config.ActionFocusPaneLeft:
		if a.clearPanelZoom() {
			a.recomputeLayoutGeometry()
		}
		a.focusDirFrom(ctx, layout.NavLeft, prevDock)
	case config.ActionFocusPaneDown:
		if a.clearPanelZoom() {
			a.recomputeLayoutGeometry()
		}
		a.focusDirFrom(ctx, layout.NavDown, prevDock)
	case config.ActionFocusPaneUp:
		if a.clearPanelZoom() {
			a.recomputeLayoutGeometry()
		}
		a.focusDirFrom(ctx, layout.NavUp, prevDock)
	case config.ActionFocusPaneRight:
		if a.clearPanelZoom() {
			a.recomputeLayoutGeometry()
		}
		a.focusDirFrom(ctx, layout.NavRight, prevDock)
	case config.ActionSwapPaneLeft:
		a.swapDirFrom(ctx, layout.NavLeft, prevDock)
	case config.ActionSwapPaneDown:
		a.swapDirFrom(ctx, layout.NavDown, prevDock)
	case config.ActionSwapPaneUp:
		a.swapDirFrom(ctx, layout.NavUp, prevDock)
	case config.ActionSwapPaneRight:
		a.swapDirFrom(ctx, layout.NavRight, prevDock)
	case config.ActionCyclePaneNext:
		if tab := a.state.CurrentTab(); tab != nil {
			a.clearPanelZoom()
			tab.Layout.CycleNext()
			a.state.MarkFocusedSeen()
			a.recomputeAndSync(ctx)
		}
	case config.ActionCyclePanePrevious:
		if tab := a.state.CurrentTab(); tab != nil {
			a.clearPanelZoom()
			tab.Layout.CyclePrev()
			a.state.MarkFocusedSeen()
			a.recomputeAndSync(ctx)
		}
	case config.ActionStackNext:
		a.cycleStackOrDock(ctx, prevDock, 1)
	case config.ActionStackPrev:
		a.cycleStackOrDock(ctx, prevDock, -1)
	case config.ActionLastPane:
		if a.state.FocusLastPane() {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
		}
	case config.ActionZoom:
		if !a.geom.IsMobile {
			pz := a.state.EffectivePanelZoom()
			if prevSidebar || pz == "sidebar" {
				zoomed := a.setPanelZoom(ctx, "sidebar", "toggle")
				if !zoomed && prevSidebar && a.state.SidebarVisible {
					a.state.FocusDockPane(state.DockSpacesPaneID)
					if a.state.NavigateSection == 1 {
						a.state.FocusDockPane(state.DockHerdPaneID)
					}
					a.recomputeAndSync(ctx)
				}
				return
			}
			if prevDrawer || pz == "drawer" {
				zoomed := a.setPanelZoom(ctx, "drawer", "toggle")
				if !zoomed && prevDrawer && a.state.Drawer.Open {
					dockID := state.DockFilesPaneID
					if a.state.Drawer.Tab == int(ui.DrawerTabChanges) {
						dockID = state.DockChangesPaneID
					}
					a.state.FocusDockPane(dockID)
					a.recomputeAndSync(ctx)
				}
				return
			}
		}
		if tab := a.state.CurrentTab(); tab != nil {
			tab.Zoomed = !tab.Zoomed
			if a.state.ZenZoomedTabID == tab.ID {
				a.state.ZenZoomedTabID = ""
			}
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
	case config.ActionZenMode:
		a.toggleZenMode(ctx)
	case config.ActionToggleBroadcast:
		a.toggleTabBroadcast(ctx)
	case config.ActionEnterResizeMode:
		a.clearPanelZoom()
		a.state.Mode = state.ModeResize
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		a.recomputeAndSync(ctx)
	case config.ActionResizePaneLeft:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		a.resizeDir(ctx, layout.NavLeft)
	case config.ActionResizePaneDown:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		a.resizeDir(ctx, layout.NavDown)
	case config.ActionResizePaneUp:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		a.resizeDir(ctx, layout.NavUp)
	case config.ActionResizePaneRight:
		if prevDock != 0 {
			a.state.FocusedDockPane = prevDock
		}
		a.resizeDir(ctx, layout.NavRight)
	case config.ActionCycleSidebarGroup:
		g := a.state.CycleSidebarGroupBy()
		a.cfg.SidebarGroupBy = g
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarGroupToast(g), false, 1800*time.Millisecond)
	case config.ActionCycleSidebarSort:
		by, dir := a.state.CycleSidebarSort()
		a.cfg.SidebarSortBy = by
		a.cfg.SidebarSortDir = dir
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarSortToast(by, dir), false, 1800*time.Millisecond)
	case config.ActionToggleSidebarAttention:
		on := a.state.ToggleSidebarAttentionOnly()
		a.cfg.SidebarAttentionOnly = on
		a.recomputeAndSync(ctx)
		a.state.SetToast(sidebarFilterToast(on), false, 1800*time.Millisecond)
	case config.ActionToggleFiles:
		a.openDrawerTab(ctx, ui.DrawerTabFiles, prevDrawer)
	case config.ActionToggleChanges:
		a.openDrawerTab(ctx, ui.DrawerTabChanges, prevDrawer)
	case config.ActionSwapPanels:
		a.swapPanels(ctx)
	case config.ActionRotatePanels:
		a.rotatePanels(ctx)
	case config.ActionToggleSidebarPanelMode:
		a.toggleSidebarPanelMode(ctx)
	case config.ActionToggleDrawerPanelMode:
		a.toggleDrawerPanelMode(ctx)
	case config.ActionCopyMode:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		a.enterCopyMode()
	case config.ActionSearchScrollback:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		a.enterCopyModeSearch(false)
	case config.ActionEditScrollback:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		a.editScrollback()
	case config.ActionClearPane:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			if pvt := a.PaneVT(pane.ID); pvt != nil {
				pvt.Clear()
			}
			a.sendToFocused([]byte{0x0c}) // Ctrl+L
		}
	case config.ActionOpenMachines:
		if c := a.currentClient(); c != nil {
			if ms, err := c.ListMachines(ctx); err == nil {
				a.state.Machines = ms
			}
		}
		a.state.Modal = &state.ModalState{Kind: state.ModalMachines, Title: "Machines"}
	case config.ActionOpenWorktrees:
		a.openWorktreesModal(a.state.ActiveWorkspace)
	case config.ActionOpenLauncher:
		a.openLauncher(ctx)
	case config.ActionPasteImage:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		a.pasteClipboardImage(ctx, true)
	case config.ActionRunCommand:
		a.state.Modal = &state.ModalState{
			Kind:        state.ModalInput,
			Title:       "Run Command in New Split",
			Prompt:      "Shell command line:",
			InputAction: state.InputRunCommand,
		}
	case config.ActionKeepToggle:
		if !a.guardTerminalOnlyAction(prevDock) {
			return
		}
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			if pane.TerminalAddr == "" {
				a.state.SetToast("Action requires a terminal pane", false, 2*time.Second)
				return
			}
			if c := a.currentClient(); c != nil {
				nextKeep := true
				if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
					nextKeep = !t.Keep
				}
				if err := c.KeepTerminal(ctx, pane.TerminalAddr, nextKeep); err != nil {
					a.reportRuntimeError("hc", "keep failed: "+err.Error(), err, 3*time.Second)
				} else {
					a.state.SetToast(fmt.Sprintf("%s keep=%v", pane.TerminalAddr, nextKeep), false, 2*time.Second)
				}
			}
		}
	case config.ActionTogglePinAgent:
		a.togglePinFocusedAgent(prevSidebar && a.state.NavigateSection == 1)
	case config.ActionMarkUnread:
		a.toggleFocusedReadUnread(prevSidebar && a.state.NavigateSection == 1)
	case config.ActionRenameAgent:
		a.openRenameAgentModal(prevSidebar && a.state.NavigateSection == 1)
	}
}

func (a *App) executeCustomCommand(ctx context.Context, cc config.CustomCommandConfig) {
	if strings.TrimSpace(cc.Command) == "" {
		return
	}
	switch strings.ToLower(cc.Type) {
	case "pane":
		a.splitFocused(ctx, layout.SplitVertical, nil, cc.Command)
	default:
		c := a.currentClient()
		if c == nil {
			return
		}
		ws := a.state.CurrentWorkspace()
		cwd, machine := a.opts.InitialCwd, ""
		if ws != nil {
			cwd, machine = ws.Cwd, ws.Machine
		}
		go func() {
			ectx, cancel := context.WithTimeout(a.bgCtx(), 30*time.Second)
			defer cancel()
			res, err := c.Exec(ectx, hc.ExecParams{Line: cc.Command, Cwd: cwd, On: machine})
			a.post(func() {
				if err != nil {
					a.reportRuntimeError("hc", "command failed: "+err.Error(), err, 3*time.Second)
				} else if res.Code != nil && *res.Code != 0 {
					a.state.SetToast(fmt.Sprintf("command exited %d", *res.Code), true, 3*time.Second)
				} else {
					a.state.SetToast("command completed", false, 2*time.Second)
				}
				a.markDirty()
			})
		}()
	}
}

func (a *App) focusDir(ctx context.Context, dir layout.NavDir) {
	a.focusDirFrom(ctx, dir, a.state.FocusedDockPane)
}

func (a *App) focusDirFrom(ctx context.Context, dir layout.NavDir, startDock layout.PaneID) {
	tab := a.state.CurrentTab()
	// When a tab pane is zoomed and focused, directional focus cycles hidden zoomed siblings first,
	// falling through to outer docks in a.geom.Panes when there is no tab sibling in dir.
	if tab != nil && tab.Zoomed && startDock == 0 {
		if tab.Layout.FocusDirection(a.geom.TerminalArea, dir) {
			if fp := tab.Panes[tab.Layout.Focus]; fp != nil && fp.IsTerminal() {
				a.state.RecordLastTerminalFocused()
			}
			a.state.MarkFocusedSeen()
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
			return
		}
	}
	curID := a.state.ActiveFocusPaneID()
	if startDock != 0 {
		curID = startDock
	}
	if curID != 0 && len(a.geom.Panes) > 0 {
		if nextID, ok := layout.FindNeighborInRects(a.geom.Panes, curID, dir); ok {
			if state.IsDockPaneID(nextID) {
				a.state.FocusDockPane(nextID)
				a.recomputeAndSync(ctx)
				return
			}
			if tab != nil && tab.Layout != nil && tab.Layout.Contains(nextID) {
				a.state.ClearDockFocus()
				tab.Layout.SetFocus(nextID)
				if fp := tab.Panes[nextID]; fp != nil && fp.IsTerminal() {
					a.state.RecordLastTerminalFocused()
				}
				a.state.MarkFocusedSeen()
				a.state.StateDirty = true
				a.recomputeAndSync(ctx)
				return
			}
		}
	}
	if tab == nil || a.state.FocusedDockPane != 0 {
		return
	}
	if tab.Layout.FocusDirection(a.geom.TerminalArea, dir) {
		a.state.MarkFocusedSeen()
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

func (a *App) guardTerminalOnlyAction(prevDock layout.PaneID) bool {
	if prevDock != 0 {
		a.state.FocusedDockPane = prevDock
		a.state.SetToast("Action requires a terminal pane", false, 2*time.Second)
		return false
	}
	if _, _, pane := a.state.FocusedPane(); pane != nil && pane.IsWidget() {
		a.state.SetToast("Action requires a terminal pane", false, 2*time.Second)
		return false
	}
	return true
}

func (a *App) hideSidebarDock(ctx context.Context) {
	a.clearPanelZoom()
	if a.geom.IsMobile {
		a.state.MobileInboxOpen = false
	} else {
		a.state.SidebarVisible = false
		a.cfg.SidebarVisible = false
		a.state.StateDirty = true
	}
	if !a.focusLastTerminalPane(ctx) {
		a.returnFocusToTerminal()
		a.recomputeAndSync(ctx)
	}
}

func (a *App) swapDirFrom(ctx context.Context, dir layout.NavDir, prevDock layout.PaneID) {
	prevSidebar := prevDock == state.DockSpacesPaneID || prevDock == state.DockHerdPaneID
	prevDrawer := prevDock == state.DockFilesPaneID || prevDock == state.DockChangesPaneID
	if prevSidebar || prevDrawer {
		onAxis := (!a.geom.PanelVertical && (dir == layout.NavLeft || dir == layout.NavRight)) ||
			(a.geom.PanelVertical && (dir == layout.NavUp || dir == layout.NavDown))
		if onAxis {
			a.swapPanels(ctx)
		}
		a.state.FocusedDockPane = prevDock
		return
	}
	a.swapDir(ctx, dir)
}

func (a *App) cycleStackOrDock(ctx context.Context, prevDock layout.PaneID, delta int) {
	if prevDock == state.DockSpacesPaneID || prevDock == state.DockHerdPaneID {
		a.state.NavigateSection = 1 - a.state.NavigateSection
		a.state.SidebarActiveTab = a.state.NavigateSection
		if a.state.NavigateSection == 1 {
			a.state.FocusDockPane(state.DockHerdPaneID)
			rows := a.geom.SidebarLowerRows
			if len(rows) == 0 {
				rows, _ = a.state.SidebarLowerRows()
			}
			a.state.SyncSelectedAgentRow(rows)
			a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		} else {
			a.state.FocusDockPane(state.DockSpacesPaneID)
			a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		}
		if ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "tabbed" {
			a.recomputeAndSync(ctx)
		}
		return
	}
	if prevDock == state.DockFilesPaneID || prevDock == state.DockChangesPaneID {
		d := &a.state.Drawer
		if d.Tab == int(ui.DrawerTabFiles) {
			d.Tab = int(ui.DrawerTabChanges)
			a.state.FocusDockPane(state.DockChangesPaneID)
			a.syncDrawerChangesIfStale(ctx)
		} else {
			d.Tab = int(ui.DrawerTabFiles)
			a.state.FocusDockPane(state.DockFilesPaneID)
		}
		d.Focus = int(ui.DrawerFocusList)
		a.ensureSelectedDrawerDetail(ctx)
		a.recomputeAndSync(ctx)
		return
	}
	tab := a.state.CurrentTab()
	if tab == nil || tab.Layout == nil {
		return
	}
	peers, _ := tab.Layout.StackPeers(tab.Layout.Focus)
	if len(peers) <= 1 {
		a.state.SetToast("Pane is not stacked (use prefix+. to stack)", false, 2*time.Second)
		return
	}
	if next := tab.Layout.CycleStack(tab.Layout.Focus, delta); next != 0 {
		if fp := tab.Panes[next]; fp != nil && fp.IsTerminal() {
			a.state.RecordLastTerminalFocused()
		}
		a.state.MarkFocusedSeen()
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

func (a *App) swapDir(ctx context.Context, dir layout.NavDir) {
	tab := a.state.CurrentTab()
	if tab == nil || tab.Zoomed {
		return
	}
	if tab.Layout.SwapDirection(a.geom.TerminalArea, dir) {
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

func (a *App) resizeDir(ctx context.Context, dir layout.NavDir) {
	if a.state.IsSidebarFocused() || a.state.IsDrawerFocused() {
		a.resizeFocusedDock(ctx, dir)
		return
	}
	tab := a.state.CurrentTab()
	if tab == nil || tab.Zoomed {
		return
	}
	if tab.Layout.ResizeFocused(dir, 0.05) {
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

func (a *App) resizeFocusedDock(ctx context.Context, dir layout.NavDir) {
	const (
		stepW     = 4
		stepH     = 2
		stepRatio = 0.05
	)
	w, h := a.screen.Size()
	bodyH := h
	if a.state.StatusBarVisible && h >= 2 {
		bodyH = h - 1
	}
	clampInt := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if hi >= lo && v > hi {
			return hi
		}
		return v
	}
	clampRatio := func(v, lo, hi float64) float64 {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}

	if a.state.IsSidebarFocused() {
		dock := a.geom.SidebarDock
		changed := false
		switch dock {
		case ui.DockLeft, ui.DockRight:
			dw := 0
			if dir == layout.NavRight {
				dw = stepW
			} else if dir == layout.NavLeft {
				dw = -stepW
			}
			if dock == ui.DockRight {
				dw = -dw
			}
			if dw != 0 {
				nw := clampInt(a.state.SidebarWidth+dw, sidebarMinWidth, w/2)
				if nw != a.state.SidebarWidth {
					a.state.SidebarWidth = nw
					a.cfg.SidebarWidth = nw
					changed = true
				}
			} else if ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "split" {
				dr := stepRatio
				if dir == layout.NavUp {
					dr = -stepRatio
				}
				r := clampRatio(a.state.SidebarSplitRatio+dr, 0.15, 0.85)
				if r != a.state.SidebarSplitRatio {
					a.state.SidebarSplitRatio = r
					a.cfg.SidebarSplitRatio = r
					changed = true
				}
			}
		case ui.DockTop, ui.DockBottom:
			dh := 0
			if dir == layout.NavDown {
				dh = stepH
			} else if dir == layout.NavUp {
				dh = -stepH
			}
			if dock == ui.DockBottom {
				dh = -dh
			}
			if dh != 0 {
				nh := clampInt(a.state.SidebarHeight+dh, sidebarMinHeight, bodyH/2)
				if nh != a.state.SidebarHeight {
					a.state.SidebarHeight = nh
					a.cfg.SidebarHeight = nh
					changed = true
				}
			} else if ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "split" {
				dr := stepRatio
				if dir == layout.NavLeft {
					dr = -stepRatio
				}
				r := clampRatio(a.state.SidebarSplitRatio+dr, 0.2, 0.8)
				if r != a.state.SidebarSplitRatio {
					a.state.SidebarSplitRatio = r
					a.cfg.SidebarSplitRatio = r
					changed = true
				}
			}
		}
		if changed {
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
		return
	}

	if a.state.IsDrawerFocused() {
		dock := a.geom.DrawerDock
		changed := false
		switch dock {
		case ui.DockLeft, ui.DockRight:
			dw := 0
			if dir == layout.NavRight {
				dw = stepW
			} else if dir == layout.NavLeft {
				dw = -stepW
			}
			if dock == ui.DockRight {
				dw = -dw
			}
			if dw != 0 {
				maxW := w - 24
				if maxW > 120 {
					maxW = 120
				}
				nw := clampInt(a.state.Drawer.Width+dw, drawerMinWidth, maxW)
				if nw != a.state.Drawer.Width {
					a.state.Drawer.Width = nw
					a.cfg.DrawerWidth = nw
					changed = true
				}
			}
		case ui.DockTop, ui.DockBottom:
			dh := 0
			if dir == layout.NavDown {
				dh = stepH
			} else if dir == layout.NavUp {
				dh = -stepH
			}
			if dock == ui.DockBottom {
				dh = -dh
			}
			if dh != 0 {
				nh := clampInt(a.state.Drawer.Height+dh, drawerMinHeight, bodyH/2)
				if nh != a.state.Drawer.Height {
					a.state.Drawer.Height = nh
					a.cfg.DrawerHeight = nh
					changed = true
				}
			}
		}
		if changed {
			a.state.StateDirty = true
			a.recomputeAndSync(ctx)
		}
	}
}

func (a *App) clearPanelZoom() bool {
	if a.state.EffectivePanelZoom() == "" {
		return false
	}
	a.state.ZoomedPaneID = 0
	if a.panelZoomSaved {
		a.state.SidebarVisible = a.panelZoomPrevSidebar
		if !a.panelZoomPrevDrawer {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
			a.state.Drawer.Focus = int(ui.DrawerFocusList)
		} else {
			a.state.Drawer.Open = true
		}
		a.panelZoomSaved = false
		if a.state.IsSidebarFocused() && !a.state.SidebarVisible {
			a.state.ClearDockFocus()
		}
		if a.state.IsDrawerFocused() && !a.state.Drawer.Open {
			a.state.ClearDockFocus()
		}
	}
	return true
}

// setPanelZoom sets or toggles desktop zoom for a dock widget group ("sidebar" or "drawer")
// through the unified AppState.ZoomedPaneID field.
func (a *App) setPanelZoom(ctx context.Context, target, mode string) bool {
	if target != "sidebar" && target != "drawer" {
		return false
	}
	curZoom := a.state.EffectivePanelZoom()
	wantOn := false
	switch mode {
	case "", "toggle":
		wantOn = curZoom != target
	case "on":
		wantOn = true
	case "off":
		wantOn = false
	default:
		return curZoom == target
	}
	if !wantOn {
		if curZoom == target {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
		}
		return false
	}
	if a.geom.IsMobile {
		return false
	}
	a.state.ZenMode = false
	a.state.ZenZoomedTabID = ""
	a.state.MobileInboxOpen = false
	if curZoom == "" && !a.panelZoomSaved {
		a.panelZoomSaved = true
		a.panelZoomPrevSidebar = a.state.SidebarVisible
		a.panelZoomPrevDrawer = a.state.Drawer.Open
	}
	if target == "sidebar" {
		a.state.SidebarVisible = true
		dockID := state.DockSpacesPaneID
		if a.state.NavigateSection == 1 || a.state.SidebarActiveTab == 1 {
			dockID = state.DockHerdPaneID
		}
		a.state.ZoomedPaneID = dockID
		a.state.FocusDockPane(dockID)
		if a.state.SelectedWorkspace < 0 || a.state.SelectedWorkspace >= len(a.state.Workspaces) {
			a.state.SelectedWorkspace = a.state.ActiveWorkspace
		}
		a.recomputeAndSync(ctx)
		return true
	}
	wasOpen := a.state.Drawer.Open
	a.state.Drawer.Open = true
	dockID := state.DockFilesPaneID
	if a.state.Drawer.Tab == int(ui.DrawerTabChanges) {
		dockID = state.DockChangesPaneID
	}
	a.state.ZoomedPaneID = dockID
	a.state.FocusDockPane(dockID)
	if !wasOpen {
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
	}
	a.recomputeAndSync(ctx)
	if !wasOpen || a.state.Drawer.RootDir == "" {
		a.refreshDrawer(ctx, !wasOpen)
	}
	return true
}

// toggleZenMode toggles distraction-free Zen Mode (`prefix+shift+z`), hiding both Spaces and Code
// panels and zooming split panes while preserving the prior layout for clean restoration.
func (a *App) toggleZenMode(ctx context.Context) {
	prefix := "ctrl+b"
	if a.keymap != nil && a.keymap.PrefixLB != "" {
		prefix = a.keymap.PrefixLB
	}
	if !a.state.ZenMode {
		a.clearPanelZoom()
		a.state.ZenMode = true
		a.state.ZenPrevSidebar = a.state.SidebarVisible
		a.state.ZenPrevDrawer = a.state.Drawer.Open
		a.state.ZenPrevZoomed = false
		a.state.ZenZoomedTabID = ""

		a.state.SidebarVisible = false
		a.state.MobileInboxOpen = false
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
		a.returnFocusToTerminal()

		if tab := a.state.CurrentTab(); tab != nil && tab.Layout != nil && len(tab.Layout.PaneIDs()) > 1 {
			a.state.ZenPrevZoomed = tab.Zoomed
			a.state.ZenZoomedTabID = tab.ID
			tab.Zoomed = true
		}
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
		a.state.SetToast(fmt.Sprintf("Zen mode on (%s Z to restore)", prefix), false, 1800*time.Millisecond)
		return
	}

	a.state.ZenMode = false
	a.state.SidebarVisible = a.state.ZenPrevSidebar
	if a.state.ZenPrevDrawer {
		a.state.Drawer.Open = true
		a.state.Drawer.Focus = int(ui.DrawerFocusList)
	}
	if a.state.ZenZoomedTabID != "" {
		for _, ws := range a.state.Workspaces {
			for _, tab := range ws.Tabs {
				if tab.ID == a.state.ZenZoomedTabID {
					tab.Zoomed = a.state.ZenPrevZoomed
				}
			}
		}
		a.state.ZenZoomedTabID = ""
	}
	a.returnFocusToTerminal()
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.state.SetToast("Zen mode off", false, 1500*time.Millisecond)
}

// --- Navigate Mode (`prefix+w`) ---

// toggleSpacesPanel implements strict section-exact focus-first toggle for the SPACES panel (`prefix+w`):
//   - Closed -> open & focus SPACES.
//   - Open & unfocused (or focused in HERD / Files / Changes) -> focus SPACES without collapsing.
//   - Open & SPACES itself is already focused -> collapse sidebar and return focus to the terminal.
func (a *App) toggleSpacesPanel(ctx context.Context, wasFocused bool) {
	if a.geom.IsMobile {
		if a.state.MobileInboxOpen && wasFocused && a.state.NavigateSection == 0 {
			a.state.MobileInboxOpen = false
			a.returnFocusToTerminal()
			a.recomputeAndSync(ctx)
			return
		}
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = true
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.FocusDockPane(state.DockSpacesPaneID)
		a.state.SelectedWorkspace = a.state.ActiveWorkspace
		a.recomputeAndSync(ctx)
		a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		return
	}
	if a.state.SidebarVisible && wasFocused && a.state.NavigateSection == 0 {
		a.clearPanelZoom()
		a.state.SidebarVisible = false
		a.cfg.SidebarVisible = false
		a.state.StateDirty = true
		a.state.ClearDockFocus()
		a.recomputeAndSync(ctx)
		return
	}
	if a.state.EffectivePanelZoom() == "drawer" {
		a.clearPanelZoom()
	}
	if !a.state.SidebarVisible {
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.SidebarVisible = true
		a.cfg.SidebarVisible = true
		a.state.StateDirty = true
	}
	a.state.FocusDockPane(state.DockSpacesPaneID)
	a.state.SelectedWorkspace = a.state.ActiveWorkspace
	a.recomputeAndSync(ctx)
	a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
}

// toggleHerdPanel focuses the HERD (agents) section directly (`prefix+a`), or closes the
// Spaces panel if HERD is already focused (mirroring focus-first toggle semantics of Files/Changes).
func (a *App) toggleHerdPanel(ctx context.Context, wasFocused bool) {
	selectInitialAgent := func() {
		rows := a.geom.SidebarLowerRows
		if len(rows) == 0 {
			rows, _ = a.state.SidebarLowerRows()
		}
		if a.state.SelectedAgentKey == "" {
			for i, r := range rows {
				if r.Kind == state.SidebarRowEntry {
					a.state.SelectAgentRow(rows, i)
					return
				}
			}
		}
		a.state.SyncSelectedAgentRow(rows)
	}
	if a.geom.IsMobile {
		if a.state.MobileInboxOpen && wasFocused && a.state.NavigateSection == 1 {
			a.state.MobileInboxOpen = false
			a.returnFocusToTerminal()
			a.recomputeAndSync(ctx)
			return
		}
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = true
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.FocusDockPane(state.DockHerdPaneID)
		a.recomputeAndSync(ctx)
		selectInitialAgent()
		a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		return
	}
	if a.state.SidebarVisible && wasFocused && a.state.NavigateSection == 1 {
		a.clearPanelZoom()
		a.state.SidebarVisible = false
		a.cfg.SidebarVisible = false
		a.state.StateDirty = true
		a.state.ClearDockFocus()
		a.recomputeAndSync(ctx)
		return
	}
	if a.state.EffectivePanelZoom() == "drawer" {
		a.clearPanelZoom()
	}
	if !a.state.SidebarVisible {
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.SidebarVisible = true
		a.cfg.SidebarVisible = true
		a.state.StateDirty = true
	}
	a.state.FocusDockPane(state.DockHerdPaneID)
	a.recomputeAndSync(ctx)
	selectInitialAgent()
	a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
}

func sidebarGroupToast(groupBy string) string {
	switch groupBy {
	case "agent":
		return "HERD group: Agent (by coding agent)"
	case "machine":
		return "HERD group: Machine (Local / Remote hosts)"
	case "none":
		return "HERD group: Flat (ungrouped)"
	default:
		return "HERD group: Type (Pinned / Agents / Terminals)"
	}
}

func sidebarSortToast(sortBy, sortDir string) string {
	switch sortBy {
	case "updated":
		if sortDir == "asc" {
			return "HERD sort: Newest (oldest first)"
		}
		return "HERD sort: Newest (recent first)"
	case "name":
		if sortDir == "desc" {
			return "HERD sort: Name (Z → A)"
		}
		return "HERD sort: Name (A → Z)"
	default:
		if sortDir == "asc" {
			return "HERD sort: Status (idle first)"
		}
		return "HERD sort: Status (urgent first)"
	}
}

func sidebarFilterToast(attentionOnly bool) string {
	if attentionOnly {
		return "HERD filter: Attention only"
	}
	return "HERD filter: All terminals"
}

func (a *App) ensureWorkspaceVisibleInSidebar(idx int) {
	if idx < 0 {
		return
	}
	rows := a.geom.SidebarSpaceRows
	if len(rows) == 0 {
		rows = a.state.SidebarSpaceRows()
	}
	target := idx
	for i, r := range rows {
		if r.Kind == state.SidebarSpaceRowWorkspace && r.WorkspaceIdx == idx {
			target = i
			break
		}
	}
	a.ensureSpaceRowIndexVisible(target)
}

func (a *App) ensureSelectedSpaceRowVisible() {
	rows := a.geom.SidebarSpaceRows
	if len(rows) == 0 {
		rows = a.state.SidebarSpaceRows()
	}
	a.ensureSpaceRowIndexVisible(a.state.SelectedSpaceRowIndex(rows))
}

func (a *App) ensureSpaceRowIndexVisible(rowIdx int) {
	wsH := a.geom.SidebarWSRect.H - ui.SidebarWSHeaderRows(a.geom.SidebarWSRect.H) - ui.SidebarWSBottomPad(a.geom.SidebarWSRect.H)
	if wsH <= 0 || rowIdx < 0 {
		return
	}
	rows := a.geom.SidebarSpaceRows
	if len(rows) == 0 {
		rows = a.state.SidebarSpaceRows()
	}
	prevScroll := a.state.SidebarWSScroll
	a.state.SidebarWSScroll = ui.EnsureSidebarSpaceScroll(rows, a.state.SidebarWSScroll, rowIdx, wsH, ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile))
	if a.state.SidebarWSScroll != prevScroll {
		a.recomputeLayoutGeometry()
		a.maybeRefreshActiveGitContext(false)
	}
}

func (a *App) ensureAgentRowVisibleInSidebar(rowIdx int) {
	agH := a.geom.SidebarAgentRect.H - ui.SidebarAgentTopPad(a.geom.SidebarAgentRect.H) - ui.SidebarAgentBottomPad(a.geom.SidebarAgentRect.H)
	if agH <= 0 || rowIdx < 0 {
		return
	}
	rows := a.geom.SidebarLowerRows
	if len(rows) == 0 {
		rows, _ = a.state.SidebarLowerRows()
	}
	a.state.SidebarAgentScroll = ui.EnsureSidebarLowerScroll(rows, a.state.SidebarAgentScroll, rowIdx, agH, ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile))
}

func (a *App) handleNavigateModeKey(ctx context.Context, ev *tcell.EventKey) {
	// Allow prefix key even while focused in Spaces/HERD so ctrl+b shortcuts always work.
	if a.keymap.MatchesPrefix(ev) {
		a.enterPrefixMode()
		return
	}

	lowerRows := func() []state.SidebarRow {
		if len(a.geom.SidebarLowerRows) > 0 {
			return a.geom.SidebarLowerRows
		}
		rows, _ := a.state.SidebarLowerRows()
		return rows
	}

	spaceRows := func() []state.SidebarSpaceRow {
		if len(a.geom.SidebarSpaceRows) > 0 {
			return a.geom.SidebarSpaceRows
		}
		return a.state.SidebarSpaceRows()
	}

	moveSelection := func(delta int) {
		if a.state.NavigateSection == 1 {
			rows := lowerRows()
			if len(rows) > 0 {
				a.state.SyncSelectedAgentRow(rows)
				next := (a.state.SelectedAgentRow + delta + len(rows)) % len(rows)
				a.state.SelectAgentRow(rows, next)
				a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
			}
		} else {
			srows := spaceRows()
			if len(srows) > 0 {
				cur := a.state.SelectedSpaceRowIndex(srows)
				next := (cur + delta + len(srows)) % len(srows)
				a.state.SelectSpaceRow(srows, next)
				a.ensureSpaceRowIndexVisible(next)
			}
		}
	}

	setGroupCollapsed := func(collapse bool) {
		if a.state.NavigateSection == 0 {
			if a.state.SelectedSpaceHeaderKey != "" {
				cur := a.state.SidebarCollapsedGroups != nil && a.state.SidebarCollapsedGroups[a.state.SelectedSpaceHeaderKey]
				if cur != collapse {
					a.state.ToggleSidebarGroupCollapse(a.state.SelectedSpaceHeaderKey)
					a.recomputeAndSync(ctx)
				}
				return
			}
			if a.state.SelectedWorkspace < 0 || a.state.SelectedWorkspace >= len(a.state.Workspaces) {
				return
			}
			ws := a.state.Workspaces[a.state.SelectedWorkspace]
			if collapse {
				if a.state.SelectedSpaceTab >= 0 {
					a.state.SelectedSpaceTab = -1
					a.ensureSelectedSpaceRowVisible()
				} else if a.state.IsWorkspaceExpanded(ws.ID) {
					a.state.SetWorkspaceExpanded(ws.ID, false)
					a.recomputeAndSync(ctx)
				}
			} else if len(ws.Tabs) > 0 {
				if !a.state.IsWorkspaceExpanded(ws.ID) {
					a.state.SetWorkspaceExpanded(ws.ID, true)
					a.recomputeAndSync(ctx)
				} else if a.state.SelectedSpaceTab < 0 {
					a.state.SelectedSpaceTab = 0
					a.ensureSelectedSpaceRowVisible()
				}
			}
			return
		}
		rows := lowerRows()
		if a.state.SelectedAgentRow < 0 || a.state.SelectedAgentRow >= len(rows) {
			return
		}
		row := rows[a.state.SelectedAgentRow]
		if row.Kind == state.SidebarRowGroupHeader && row.Collapsed != collapse {
			a.state.ToggleSidebarGroupCollapse(row.GroupKey)
			a.recomputeAndSync(ctx)
		}
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		if a.state.EffectivePanelZoom() == "sidebar" {
			a.clearPanelZoom()
			a.recomputeAndSync(ctx)
			return
		}
		if a.state.MobileInboxOpen {
			a.state.MobileInboxOpen = false
		}
		if !a.focusLastTerminalPane(ctx) {
			a.returnFocusToTerminal()
			a.recomputeAndSync(ctx)
		}
	case tcell.KeyTab, tcell.KeyBacktab:
		a.state.NavigateSection = 1 - a.state.NavigateSection
		a.state.SidebarActiveTab = a.state.NavigateSection
		if a.state.NavigateSection == 1 {
			rows := lowerRows()
			a.state.SyncSelectedAgentRow(rows)
			a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		} else {
			a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		}
		if ui.EffectiveSidebarPanelMode(a.state, a.geom.IsMobile) == "tabbed" {
			a.recomputeAndSync(ctx)
		}
	case tcell.KeyUp:
		moveSelection(-1)
	case tcell.KeyDown:
		moveSelection(1)
	case tcell.KeyLeft:
		setGroupCollapsed(true)
	case tcell.KeyRight:
		setGroupCollapsed(false)
	case tcell.KeyEnter:
		if a.state.NavigateSection == 1 {
			rows := lowerRows()
			if a.state.SelectedAgentRow >= 0 && a.state.SelectedAgentRow < len(rows) {
				row := rows[a.state.SelectedAgentRow]
				if row.Kind == state.SidebarRowGroupHeader {
					a.state.ToggleSidebarGroupCollapse(row.GroupKey)
					a.recomputeAndSync(ctx)
					return
				}
				e := row.Entry
				if !e.Mounted {
					if _, ok := a.state.MountSubAgent(e.Parent, e.TerminalAddr); ok {
						a.syncWhereLabels()
					}
				} else {
					a.state.FocusLocation(state.PaneLocation{
						WorkspaceIdx: e.WorkspaceIdx,
						TabIdx:       e.TabIdx,
						PaneID:       e.PaneID,
						TerminalAddr: e.TerminalAddr,
					})
				}
			}
			a.clearPanelZoom()
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			a.recomputeAndSync(ctx)
			return
		}
		if a.state.SelectedSpaceHeaderKey != "" {
			srows := spaceRows()
			idx := a.state.SelectedSpaceRowIndex(srows)
			if idx >= 0 && idx < len(srows) && srows[idx].IsHeader() {
				sr := srows[idx]
				if sr.Kind == state.SidebarSpaceRowMachineHeader {
					a.activateSpaceMachineHeader(ctx, sr)
				} else {
					a.state.ToggleSidebarGroupCollapse(sr.HeaderKey())
					a.recomputeAndSync(ctx)
				}
				return
			}
		}
		a.state.SwitchWorkspace(a.state.SelectedWorkspace)
		if a.state.SelectedSpaceTab >= 0 {
			a.state.SwitchTab(a.state.SelectedSpaceTab)
		}
		a.clearPanelZoom()
		a.returnFocusToTerminal()
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.hideSidebarDock(ctx)
		case 'g':
			a.cfg.SidebarGroupBy = a.state.CycleSidebarGroupBy()
			a.recomputeAndSync(ctx)
			a.state.SetToast(sidebarGroupToast(a.cfg.SidebarGroupBy), false, 1800*time.Millisecond)
		case 's':
			a.cfg.SidebarSortBy, a.cfg.SidebarSortDir = a.state.CycleSidebarSort()
			a.recomputeAndSync(ctx)
			a.state.SetToast(sidebarSortToast(a.cfg.SidebarSortBy, a.cfg.SidebarSortDir), false, 1800*time.Millisecond)
		case 'S':
			a.cfg.SidebarSortDir = a.state.ToggleSidebarSortDir()
			a.recomputeAndSync(ctx)
			a.state.SetToast(sidebarSortToast(a.cfg.SidebarSortBy, a.cfg.SidebarSortDir), false, 1800*time.Millisecond)
		case 'f':
			a.cfg.SidebarAttentionOnly = a.state.ToggleSidebarAttentionOnly()
			a.recomputeAndSync(ctx)
			a.state.SetToast(sidebarFilterToast(a.cfg.SidebarAttentionOnly), false, 1800*time.Millisecond)
		case 'm', 'v':
			a.toggleSidebarPanelMode(ctx)
		case 'h':
			setGroupCollapsed(true)
		case 'j':
			moveSelection(1)
		case 'k':
			moveSelection(-1)
		case 'l':
			setGroupCollapsed(false)
		case 'y':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, true)
				}
			}
		case 'c':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.state.Modal = a.confirmInterruptAgentModal(e.TerminalAddr, e.PaneName)
				}
			}
		case ' ':
			if a.state.NavigateSection == 1 {
				rows := lowerRows()
				if a.state.SelectedAgentRow >= 0 && a.state.SelectedAgentRow < len(rows) && rows[a.state.SelectedAgentRow].Kind == state.SidebarRowGroupHeader {
					a.state.ToggleSidebarGroupCollapse(rows[a.state.SelectedAgentRow].GroupKey)
					a.recomputeAndSync(ctx)
				}
			} else if a.state.SelectedSpaceHeaderKey != "" {
				a.state.ToggleSidebarGroupCollapse(a.state.SelectedSpaceHeaderKey)
				a.recomputeAndSync(ctx)
			} else if a.state.SelectedWorkspace >= 0 && a.state.SelectedWorkspace < len(a.state.Workspaces) {
				ws := a.state.Workspaces[a.state.SelectedWorkspace]
				if len(ws.Tabs) > 0 {
					a.state.ToggleWorkspaceExpanded(ws.ID)
					a.recomputeAndSync(ctx)
				}
			}
		case 'u':
			if a.state.NavigateSection == 1 {
				a.toggleFocusedReadUnread(true)
			}
		case 'z':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.cycleSnoozeTerminal(e.TerminalAddr, e.PaneName, e.Status)
					a.recomputeAndSync(ctx)
				}
			} else if !a.geom.IsMobile {
				a.setPanelZoom(ctx, "sidebar", "toggle")
			}
		case 'e':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.toggleSettleTerminal(e.TerminalAddr, e.PaneName, e.Status)
					a.recomputeAndSync(ctx)
				}
			}
		case 'p':
			if a.state.NavigateSection == 1 {
				a.togglePinFocusedAgent(true)
			} else if a.state.SelectedSpaceHeaderKey == "" && a.state.SelectedWorkspace >= 0 && a.state.SelectedWorkspace < len(a.state.Workspaces) {
				if pinned, ok := a.state.ToggleWorkspacePinned(a.state.SelectedWorkspace); ok {
					ws := a.state.Workspaces[a.state.SelectedWorkspace]
					a.recomputeAndSync(ctx)
					a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
					if pinned {
						a.state.SetToast("Pinned "+ws.Name, false, 1800*time.Millisecond)
					} else {
						a.state.SetToast("Unpinned "+ws.Name, false, 1800*time.Millisecond)
					}
				}
			}
		case 'w':
			if a.state.NavigateSection == 0 {
				on := a.state.ToggleSpacesGroupWorktrees()
				a.recomputeAndSync(ctx)
				a.ensureSelectedSpaceRowVisible()
				if on {
					a.state.SetToast("SPACES worktree clustering: on", false, 1800*time.Millisecond)
				} else {
					a.state.SetToast("SPACES worktree clustering: off", false, 1800*time.Millisecond)
				}
			}
		case '*':
			if a.state.NavigateSection == 1 {
				a.togglePinFocusedAgent(true)
			} else if a.state.SelectedSpaceHeaderKey == "" && a.state.SelectedWorkspace >= 0 && a.state.SelectedWorkspace < len(a.state.Workspaces) {
				if pinned, ok := a.state.ToggleWorkspacePinned(a.state.SelectedWorkspace); ok {
					ws := a.state.Workspaces[a.state.SelectedWorkspace]
					a.recomputeAndSync(ctx)
					a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
					if pinned {
						a.state.SetToast("Pinned "+ws.Name, false, 1800*time.Millisecond)
					} else {
						a.state.SetToast("Unpinned "+ws.Name, false, 1800*time.Millisecond)
					}
				}
			}
		case 'n':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, false)
				}
				return
			}
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
		case 'R':
			if a.state.NavigateSection == 1 {
				a.openRenameAgentModal(true)
				return
			}
		case 'r':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.openQuickReplyModal(e.TerminalAddr, e.PaneName, e.Message)
				}
				return
			}
			if a.state.SelectedSpaceHeaderKey != "" {
				return
			}
			a.returnFocusToTerminal()
			a.state.MobileInboxOpen = false
			a.executeBinding(ctx, config.Binding{Action: config.ActionRenameWorkspace})
		case 'd':
			// Only close from SPACES (never accidentally kill a workspace while focused in HERD
			// or while a SPACES machine header row is selected), always requiring confirmation.
			if a.state.NavigateSection != 0 || a.state.SelectedSpaceHeaderKey != "" {
				return
			}
			wsIdx := a.state.SelectedWorkspace
			if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
				return
			}
			if a.state.SelectedSpaceTab >= 0 {
				if m := a.confirmCloseTabModal(wsIdx, a.state.SelectedSpaceTab); m != nil {
					a.state.Modal = m
				}
				return
			}
			if m := a.confirmCloseWorkspaceModal(wsIdx); m != nil {
				a.state.Modal = m
			}
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			visualIdx := int(ev.Rune() - '0')
			idx, ok := a.state.WorkspaceAtVisualIndex(visualIdx)
			if !ok {
				idx = visualIdx - 1
			}
			if a.state.SwitchWorkspace(idx) {
				a.state.SelectedSpaceHeaderKey = ""
				a.returnFocusToTerminal()
				a.state.MobileInboxOpen = false
				a.ensureWorkspaceVisibleInSidebar(idx)
				a.recomputeAndSync(ctx)
			}
		}
	}
}

// --- Resize Mode (`prefix+r`) ---

func (a *App) handleResizeModeKey(ctx context.Context, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape, tcell.KeyEnter:
		if a.state.FocusedDockPane != 0 {
			a.state.Mode = state.ModeNormal
		} else {
			a.returnFocusToTerminal()
		}
	case tcell.KeyLeft:
		a.resizeDir(ctx, layout.NavLeft)
	case tcell.KeyDown:
		a.resizeDir(ctx, layout.NavDown)
	case tcell.KeyUp:
		a.resizeDir(ctx, layout.NavUp)
	case tcell.KeyRight:
		a.resizeDir(ctx, layout.NavRight)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			if a.state.FocusedDockPane != 0 {
				a.state.Mode = state.ModeNormal
			} else {
				a.returnFocusToTerminal()
			}
		case 'h':
			a.resizeDir(ctx, layout.NavLeft)
		case 'j':
			a.resizeDir(ctx, layout.NavDown)
		case 'k':
			a.resizeDir(ctx, layout.NavUp)
		case 'l':
			a.resizeDir(ctx, layout.NavRight)
		}
	}
}

// --- Copy Mode (`prefix+[`) ---

func (a *App) enterCopyMode() {
	_, _, pane := a.state.FocusedPane()
	if pane == nil || pane.IsWidget() {
		return
	}
	pvt := a.PaneVT(pane.ID)
	if pvt == nil {
		return
	}
	if a.clearPanelZoom() {
		a.recomputeLayoutGeometry()
	}
	cx, cy, _, _ := pvt.Cursor()
	sbLen := pvt.ScrollbackLen()
	a.state.CopyMode = &state.CopyModeState{
		PaneID:    pane.ID,
		CursorRow: sbLen + cy,
		CursorCol: cx,
	}
	a.state.ClearDockFocus()
	a.state.Mode = state.ModeCopy
}

func (a *App) enterCopyModeSearch(forward bool) {
	a.enterCopyMode()
	cm := a.state.CopyMode
	if cm == nil {
		return
	}
	cm.SearchActive = true
	cm.SearchForward = forward
	cm.SearchQuery = ""
	cm.SearchOrigRow = cm.CursorRow
	cm.SearchOrigCol = cm.CursorCol
}

func (a *App) exitCopyMode() {
	if a.state.CopyMode != nil {
		if pvt := a.PaneVT(a.state.CopyMode.PaneID); pvt != nil {
			pvt.ScrollToBottom()
		}
	}
	a.state.CopyMode = nil
	a.returnFocusToTerminal()
}

func (a *App) handleCopyModeKey(ctx context.Context, ev *tcell.EventKey) {
	cm := a.state.CopyMode
	if cm == nil {
		a.returnFocusToTerminal()
		return
	}
	pvt := a.PaneVT(cm.PaneID)
	if pvt == nil {
		a.exitCopyMode()
		return
	}
	cols, rows := pvt.Size()
	total := pvt.TotalLines()
	if total < 1 {
		total = 1
	}

	// Search prompt sub-mode (/ or ? or prefix+/) with live incremental match jumping.
	if cm.SearchActive {
		updateLiveSearch := func() {
			if cm.SearchQuery == "" {
				cm.CursorRow = cm.SearchOrigRow
				cm.CursorCol = cm.SearchOrigCol
				pvt.EnsureRowVisible(cm.CursorRow)
				return
			}
			if r, c, ok := pvt.SearchFrom(cm.SearchQuery, cm.SearchOrigRow, cm.SearchOrigCol, cm.SearchForward, true); ok {
				cm.CursorRow, cm.CursorCol = r, c
				pvt.EnsureRowVisible(cm.CursorRow)
			}
		}
		switch ev.Key() {
		case tcell.KeyEscape:
			cm.SearchActive = false
			cm.SearchQuery = ""
			cm.CursorRow = cm.SearchOrigRow
			cm.CursorCol = cm.SearchOrigCol
			pvt.EnsureRowVisible(cm.CursorRow)
		case tcell.KeyEnter:
			cm.SearchActive = false
			cm.LastSearch = cm.SearchQuery
			cm.LastForward = cm.SearchForward
			if cm.LastSearch != "" {
				if r, c, ok := pvt.SearchFrom(cm.LastSearch, cm.SearchOrigRow, cm.SearchOrigCol, cm.LastForward, true); ok {
					cm.CursorRow, cm.CursorCol = r, c
					pvt.EnsureRowVisible(cm.CursorRow)
				} else {
					a.state.SetToast("Pattern not found: "+cm.LastSearch, false, 2*time.Second)
				}
			}
		case tcell.KeyCtrlU:
			cm.SearchQuery = ""
			updateLiveSearch()
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(cm.SearchQuery)
			if len(runes) > 0 {
				cm.SearchQuery = string(runes[:len(runes)-1])
				updateLiveSearch()
			}
		case tcell.KeyRune:
			cm.SearchQuery += string(ev.Rune())
			updateLiveSearch()
		}
		return
	}

	clamp := func() {
		if cm.CursorRow < 0 {
			cm.CursorRow = 0
		}
		if cm.CursorRow >= total {
			cm.CursorRow = total - 1
		}
		if cm.CursorCol < 0 {
			cm.CursorCol = 0
		}
		if cols > 0 && cm.CursorCol >= cols {
			cm.CursorCol = cols - 1
		}
		pvt.EnsureRowVisible(cm.CursorRow)
	}

	halfPage := maxInt(1, rows/2)
	fullPage := maxInt(1, rows-2)

	yankAndExit := func() {
		var text string
		if cm.Visual {
			text = pvt.ExtractSelection(cm.AnchorRow, cm.AnchorCol, cm.CursorRow, cm.CursorCol, cm.VisualLine)
		} else {
			text = pvt.LineText(cm.CursorRow)
		}
		a.state.SetToast(fmt.Sprintf("Copied %d chars", len(text)), false, 2*time.Second)
		if text != "" {
			go func(payload string) {
				if err := ui.CopyToClipboard(payload); err != nil {
					a.post(func() {
						a.state.SetToast(fmt.Sprintf("Copied %d chars (OSC 52)", len(payload)), false, 2*time.Second)
						a.markDirty()
					})
				}
			}(text)
		}
		a.exitCopyMode()
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		if cm.Visual {
			cm.Visual = false
			cm.VisualLine = false
		} else {
			a.exitCopyMode()
		}
	case tcell.KeyEnter:
		yankAndExit()
	case tcell.KeyUp:
		cm.PendingG = false
		cm.CursorRow--
		clamp()
	case tcell.KeyDown:
		cm.PendingG = false
		cm.CursorRow++
		clamp()
	case tcell.KeyLeft:
		cm.PendingG = false
		cm.CursorCol--
		clamp()
	case tcell.KeyRight:
		cm.PendingG = false
		cm.CursorCol++
		clamp()
	case tcell.KeyPgUp, tcell.KeyCtrlB:
		cm.PendingG = false
		cm.CursorRow -= fullPage
		clamp()
	case tcell.KeyPgDn, tcell.KeyCtrlF:
		cm.PendingG = false
		cm.CursorRow += fullPage
		clamp()
	case tcell.KeyCtrlU:
		cm.PendingG = false
		cm.CursorRow -= halfPage
		clamp()
	case tcell.KeyCtrlD:
		cm.PendingG = false
		cm.CursorRow += halfPage
		clamp()
	case tcell.KeyCtrlC:
		a.exitCopyMode()
	case tcell.KeyRune:
		r := ev.Rune()
		if cm.PendingG {
			cm.PendingG = false
			if r == 'g' {
				cm.CursorRow = 0
				cm.CursorCol = 0
				clamp()
				return
			}
		}
		switch r {
		case 'q':
			a.exitCopyMode()
		case 'h':
			cm.CursorCol--
			clamp()
		case 'j':
			cm.CursorRow++
			clamp()
		case 'k':
			cm.CursorRow--
			clamp()
		case 'l':
			cm.CursorCol++
			clamp()
		case '0':
			cm.CursorCol = 0
			clamp()
		case '^':
			line := pvt.LineText(cm.CursorRow)
			col := 0
			for i, ch := range []rune(line) {
				if !unicode.IsSpace(ch) {
					col = i
					break
				}
			}
			cm.CursorCol = col
			clamp()
		case '$':
			line := []rune(pvt.LineText(cm.CursorRow))
			if len(line) > 0 {
				cm.CursorCol = len(line) - 1
			} else {
				cm.CursorCol = 0
			}
			clamp()
		case 'w':
			line := []rune(pvt.LineText(cm.CursorRow))
			c := cm.CursorCol
			for c < len(line) && !unicode.IsSpace(line[c]) {
				c++
			}
			for c < len(line) && unicode.IsSpace(line[c]) {
				c++
			}
			if c >= len(line) && cm.CursorRow+1 < total {
				cm.CursorRow++
				cm.CursorCol = 0
			} else {
				cm.CursorCol = c
			}
			clamp()
		case 'b':
			line := []rune(pvt.LineText(cm.CursorRow))
			c := cm.CursorCol - 1
			if c >= len(line) {
				c = len(line) - 1
			}
			for c > 0 && unicode.IsSpace(line[c]) {
				c--
			}
			for c > 0 && !unicode.IsSpace(line[c-1]) {
				c--
			}
			if c < 0 && cm.CursorRow > 0 {
				cm.CursorRow--
				prev := []rune(pvt.LineText(cm.CursorRow))
				cm.CursorCol = maxInt(0, len(prev)-1)
			} else {
				cm.CursorCol = maxInt(0, c)
			}
			clamp()
		case 'g':
			cm.PendingG = true
		case 'G':
			cm.CursorRow = total - 1
			cm.CursorCol = 0
			clamp()
		case 'v':
			if cm.Visual && !cm.VisualLine {
				cm.Visual = false
			} else {
				cm.Visual = true
				cm.VisualLine = false
				cm.AnchorRow = cm.CursorRow
				cm.AnchorCol = cm.CursorCol
			}
		case 'V':
			if cm.Visual && cm.VisualLine {
				cm.Visual = false
				cm.VisualLine = false
			} else {
				cm.Visual = true
				cm.VisualLine = true
				cm.AnchorRow = cm.CursorRow
				cm.AnchorCol = 0
			}
		case 'y':
			yankAndExit()
		case 'o', 'O':
			link, ok := pvt.LinkAt(cm.CursorRow, cm.CursorCol)
			if !ok {
				// Ergonomic fallback: pick the link on the current row nearest the cursor.
				rowLinks := pvt.LinksOnRow(cm.CursorRow)
				if len(rowLinks) > 0 {
					best := rowLinks[0]
					bestDist := 1 << 30
					for _, cand := range rowLinks {
						d := 0
						if cm.CursorCol < cand.StartCol {
							d = cand.StartCol - cm.CursorCol
						} else if cm.CursorCol > cand.EndCol {
							d = cm.CursorCol - cand.EndCol
						}
						if d < bestDist {
							bestDist = d
							best = cand
						}
					}
					link, ok = best, true
				}
			}
			if !ok {
				a.state.SetToast("No link or file:line on this line", false, 1800*time.Millisecond)
				return
			}
			paneID := cm.PaneID
			preferEditor := r == 'O'
			a.exitCopyMode()
			a.openDetectedLink(ctx, paneID, link, preferEditor)
		case '/':
			cm.SearchActive = true
			cm.SearchForward = true
			cm.SearchQuery = ""
			cm.SearchOrigRow = cm.CursorRow
			cm.SearchOrigCol = cm.CursorCol
		case '?':
			cm.SearchActive = true
			cm.SearchForward = false
			cm.SearchQuery = ""
			cm.SearchOrigRow = cm.CursorRow
			cm.SearchOrigCol = cm.CursorCol
		case 'n':
			if cm.LastSearch != "" {
				if row, col, ok := pvt.Search(cm.LastSearch, cm.CursorRow, cm.CursorCol, cm.LastForward); ok {
					cm.CursorRow, cm.CursorCol = row, col
					clamp()
				}
			}
		case 'N':
			if cm.LastSearch != "" {
				if row, col, ok := pvt.Search(cm.LastSearch, cm.CursorRow, cm.CursorCol, !cm.LastForward); ok {
					cm.CursorRow, cm.CursorCol = row, col
					clamp()
				}
			}
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
