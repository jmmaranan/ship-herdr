package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
		if e.Focused {
			a.checkOmarchyThemeReload()
			a.syncSeenLabels()
			a.maybeBackgroundUpdateCheck(ctx, true)
		}
		a.recomputeAndSync(ctx)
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
			a.handleMouse(ctx, e)
			return true
		}
		return flushed
	case *tcell.EventKey:
		a.lastInputAt = time.Now()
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
		return a.handleKey(ctx, e)
	}
	return false
}

func (a *App) handlePastedText(text string) bool {
	if text == "" {
		return false
	}
	if a.state.Modal != nil {
		clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
		switch a.state.Modal.Kind {
		case state.ModalInput, state.ModalNavigator, state.ModalHelp, state.ModalPaneTransfer:
			a.state.Modal.Query += clean
			a.state.Modal.Selected = 0
			return true
		case state.ModalPalette:
			a.state.Modal.Query += clean
			a.state.Modal.PaletteItems = a.buildPaletteItems(a.state.Modal.Query)
			a.state.Modal.Selected = 0
			a.state.Modal.Scroll = 0
			return true
		case state.ModalLauncher:
			if a.state.Modal.PromptMode {
				a.state.Modal.TaskPrompt += clean
			} else {
				a.state.Modal.Query += clean
				a.state.Modal.LauncherItems = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), a.state.Modal.Query)
				a.state.Modal.Selected = 0
				a.state.Modal.Scroll = 0
			}
			return true
		}
	}
	if a.state.Mode == state.ModeDrawer && a.state.Drawer.Focus == int(ui.DrawerFocusFilter) {
		clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
		a.state.Drawer.Filter += clean
		a.rebuildDrawerTreeEntries()
		return true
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
		a.recomputeAndSync(ctx)
		return true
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
	case state.ModeNavigate:
		_ = a.flushPendingKeys()
		a.handleNavigateModeKey(ctx, ev)
		return true
	case state.ModeDrawer:
		_ = a.flushPendingKeys()
		a.handleDrawerKey(ctx, ev)
		return true
	case state.ModePrefix:
		_ = a.flushPendingKeys()
		a.handlePrefixKey(ctx, ev)
		return true
	}

	// 3. Normal mode: check prefix trigger, then direct bindings, else forward to terminal.
	if a.keymap.MatchesPrefix(ev) {
		_ = a.flushPendingKeys()
		a.enterPrefixMode()
		return true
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
	a.state.Mode = state.ModePrefix
}

func (a *App) handlePrefixKey(ctx context.Context, ev *tcell.EventKey) {
	prevMode := a.prefixPrevMode
	a.prefixPrevMode = state.ModeNormal
	a.state.Mode = state.ModeNormal
	if ev.Key() == tcell.KeyEscape {
		if prevMode == state.ModeNavigate || prevMode == state.ModeDrawer {
			a.state.Mode = prevMode
		}
		return
	}
	// Double-prefix forwards the literal prefix byte to the focused terminal (tmux/herdr convention).
	if a.keymap.MatchesPrefix(ev) {
		a.sendToFocused(vt.EncodeKey(ev))
		return
	}
	if b, ok := a.keymap.MatchPrefix(ev); ok {
		a.executeBindingWithPrevMode(ctx, b, prevMode)
	}
}

func (a *App) executeBinding(ctx context.Context, b config.Binding) {
	a.executeBindingWithPrevMode(ctx, b, a.state.Mode)
}

func (a *App) executeBindingWithPrevMode(ctx context.Context, b config.Binding, prevMode state.InputMode) {
	if b.Custom != nil {
		a.executeCustomCommand(ctx, *b.Custom)
		return
	}
	switch b.Action {
	case config.ActionHelp:
		a.state.Modal = &state.ModalState{Kind: state.ModalHelp, Title: "Keybindings"}
	case config.ActionCommandPalette:
		a.openCommandPalette()
	case config.ActionSettings:
		a.state.Modal = &state.ModalState{Kind: state.ModalSettings, Title: "Settings"}
	case config.ActionDetach:
		a.quit = true
	case config.ActionReloadConfig:
		a.reloadConfig()
		a.recomputeAndSync(ctx)
	case config.ActionOpenNotificationTarget:
		if a.state.OpenLatestNotification() {
			a.recomputeAndSync(ctx)
		} else {
			a.state.SetToast("No pending notifications", false, 2*time.Second)
		}
	case config.ActionOpenBoard:
		a.openBoardModal()
	case config.ActionWorkspacePicker, config.ActionToggleSidebar:
		a.toggleSpacesPanel(ctx, prevMode == state.ModeNavigate)
	case config.ActionFocusHerd:
		a.toggleHerdPanel(ctx, prevMode == state.ModeNavigate)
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
		if a.state.SwitchWorkspace(b.Index) {
			a.ensureWorkspaceVisibleInSidebar(a.state.ActiveWorkspace)
			a.recomputeAndSync(ctx)
		}
	case config.ActionPreviousAgent:
		if a.state.CycleAgent(-1) {
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionNextAgent:
		if a.state.CycleAgent(+1) {
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionFocusAgent:
		if a.state.FocusAgent(b.Index) {
			a.recomputeAndSync(ctx)
			a.syncWhereLabels()
		}
	case config.ActionNewTab:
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
		if prevMode == state.ModeNavigate && a.state.NavigateSection == 1 {
			a.openRenameAgentModal(true)
			return
		}
		_, _, pane := a.state.FocusedPane()
		if pane != nil {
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
		a.splitFocused(ctx, layout.SplitVertical, nil, "")
	case config.ActionSplitHorizontal:
		a.splitFocused(ctx, layout.SplitHorizontal, nil, "")
	case config.ActionClosePane:
		_, _, pane := a.state.FocusedPane()
		if pane != nil {
			if a.cfg.ConfirmClose {
				if m := a.confirmClosePaneModal(pane); m != nil {
					a.state.Modal = m
				}
			} else {
				a.closeFocusedPaneNow(ctx, true)
			}
		}
	case config.ActionBreakPane:
		a.breakFocusedPane(ctx)
	case config.ActionMovePane:
		a.openPaneTransferModal("move")
	case config.ActionCyclePaneLayout:
		a.cycleFocusedPaneLayout(ctx)
	case config.ActionFocusPaneLeft:
		a.focusDir(ctx, layout.NavLeft)
	case config.ActionFocusPaneDown:
		a.focusDir(ctx, layout.NavDown)
	case config.ActionFocusPaneUp:
		a.focusDir(ctx, layout.NavUp)
	case config.ActionFocusPaneRight:
		a.focusDir(ctx, layout.NavRight)
	case config.ActionSwapPaneLeft:
		a.swapDir(ctx, layout.NavLeft)
	case config.ActionSwapPaneDown:
		a.swapDir(ctx, layout.NavDown)
	case config.ActionSwapPaneUp:
		a.swapDir(ctx, layout.NavUp)
	case config.ActionSwapPaneRight:
		a.swapDir(ctx, layout.NavRight)
	case config.ActionCyclePaneNext:
		if tab := a.state.CurrentTab(); tab != nil {
			tab.Layout.CycleNext()
			a.state.MarkFocusedSeen()
			a.recomputeAndSync(ctx)
		}
	case config.ActionCyclePanePrevious:
		if tab := a.state.CurrentTab(); tab != nil {
			tab.Layout.CyclePrev()
			a.state.MarkFocusedSeen()
			a.recomputeAndSync(ctx)
		}
	case config.ActionLastPane:
		if a.state.FocusLastPane() {
			a.recomputeAndSync(ctx)
		}
	case config.ActionZoom:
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
		a.state.Mode = state.ModeResize
	case config.ActionResizePaneLeft:
		a.resizeDir(ctx, layout.NavLeft)
	case config.ActionResizePaneDown:
		a.resizeDir(ctx, layout.NavDown)
	case config.ActionResizePaneUp:
		a.resizeDir(ctx, layout.NavUp)
	case config.ActionResizePaneRight:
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
		a.openDrawerTab(ctx, ui.DrawerTabFiles, prevMode == state.ModeDrawer)
	case config.ActionToggleChanges:
		a.openDrawerTab(ctx, ui.DrawerTabChanges, prevMode == state.ModeDrawer)
	case config.ActionSwapPanels:
		a.swapPanels(ctx)
	case config.ActionRotatePanels:
		a.rotatePanels(ctx)
	case config.ActionToggleSidebarPanelMode:
		a.toggleSidebarPanelMode(ctx)
	case config.ActionToggleDrawerPanelMode:
		a.toggleDrawerPanelMode(ctx)
	case config.ActionCopyMode:
		a.enterCopyMode()
	case config.ActionSearchScrollback:
		a.enterCopyModeSearch(false)
	case config.ActionEditScrollback:
		a.editScrollback()
	case config.ActionClearPane:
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
	case config.ActionOpenTemplates:
		if c := a.currentClient(); c != nil {
			if tpls, err := c.ListTemplates(ctx); err == nil {
				a.state.Templates = tpls
			}
		}
		a.state.Modal = &state.ModalState{Kind: state.ModalTemplates, Title: "Templates"}
	case config.ActionOpenLauncher:
		a.openLauncher(ctx)
	case config.ActionPasteImage:
		a.pasteClipboardImage(ctx, true)
	case config.ActionRunCommand:
		a.state.Modal = &state.ModalState{
			Kind:        state.ModalInput,
			Title:       "Run Command in New Split",
			Prompt:      "Shell command line:",
			InputAction: state.InputRunCommand,
		}
	case config.ActionKeepToggle:
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			if c := a.currentClient(); c != nil {
				nextKeep := true
				if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
					nextKeep = !t.Keep
				}
				if err := c.KeepTerminal(ctx, pane.TerminalAddr, nextKeep); err != nil {
					a.state.SetToast("keep failed: "+err.Error(), true, 3*time.Second)
				} else {
					a.state.SetToast(fmt.Sprintf("%s keep=%v", pane.TerminalAddr, nextKeep), false, 2*time.Second)
				}
			}
		}
	case config.ActionTogglePinAgent:
		a.togglePinFocusedAgent(prevMode == state.ModeNavigate && a.state.NavigateSection == 1)
	case config.ActionMarkUnread:
		a.toggleFocusedReadUnread(prevMode == state.ModeNavigate && a.state.NavigateSection == 1)
	case config.ActionRenameAgent:
		a.openRenameAgentModal(prevMode == state.ModeNavigate && a.state.NavigateSection == 1)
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
					a.state.SetToast("command failed: "+err.Error(), true, 3*time.Second)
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
	tab := a.state.CurrentTab()
	if tab == nil {
		return
	}
	if tab.Layout.FocusDirection(a.geom.TerminalArea, dir) {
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
	tab := a.state.CurrentTab()
	if tab == nil || tab.Zoomed {
		return
	}
	if tab.Layout.ResizeFocused(dir, 0.05) {
		a.state.StateDirty = true
		a.recomputeAndSync(ctx)
	}
}

// toggleZenMode toggles distraction-free Zen Mode (`prefix+shift+z`), hiding both Spaces and Code
// panels and zooming split panes while preserving the prior layout for clean restoration.
func (a *App) toggleZenMode(ctx context.Context) {
	prefix := "ctrl+b"
	if a.keymap != nil && a.keymap.PrefixLB != "" {
		prefix = a.keymap.PrefixLB
	}
	if !a.state.ZenMode {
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
		a.state.Mode = state.ModeNormal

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
	a.state.Mode = state.ModeNormal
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
			a.state.Mode = state.ModeNormal
			a.recomputeAndSync(ctx)
			return
		}
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = true
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.NavigateSection = 0
		a.state.SidebarActiveTab = 0
		a.state.SelectedWorkspace = a.state.ActiveWorkspace
		a.state.Mode = state.ModeNavigate
		a.recomputeAndSync(ctx)
		a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		return
	}
	if a.state.SidebarVisible && wasFocused && a.state.NavigateSection == 0 {
		a.state.SidebarVisible = false
		a.cfg.SidebarVisible = false
		a.state.StateDirty = true
		a.state.Mode = state.ModeNormal
		a.recomputeAndSync(ctx)
		return
	}
	if !a.state.SidebarVisible {
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.SidebarVisible = true
		a.cfg.SidebarVisible = true
		a.state.StateDirty = true
	}
	a.state.NavigateSection = 0
	a.state.SidebarActiveTab = 0
	a.state.SelectedWorkspace = a.state.ActiveWorkspace
	a.state.Mode = state.ModeNavigate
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
			a.state.Mode = state.ModeNormal
			a.recomputeAndSync(ctx)
			return
		}
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.MobileInboxOpen = true
		a.state.Drawer.Open = false
		a.state.Drawer.ShowDetail = false
		a.state.NavigateSection = 1
		a.state.SidebarActiveTab = 1
		a.state.Mode = state.ModeNavigate
		a.recomputeAndSync(ctx)
		selectInitialAgent()
		a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		return
	}
	if a.state.SidebarVisible && wasFocused && a.state.NavigateSection == 1 {
		a.state.SidebarVisible = false
		a.cfg.SidebarVisible = false
		a.state.StateDirty = true
		a.state.Mode = state.ModeNormal
		a.recomputeAndSync(ctx)
		return
	}
	if !a.state.SidebarVisible {
		a.state.ZenMode = false
		a.state.ZenZoomedTabID = ""
		a.state.SidebarVisible = true
		a.cfg.SidebarVisible = true
		a.state.StateDirty = true
	}
	a.state.NavigateSection = 1
	a.state.SidebarActiveTab = 1
	a.state.Mode = state.ModeNavigate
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
	a.state.SidebarWSScroll = ui.EnsureSidebarSpaceScroll(rows, a.state.SidebarWSScroll, rowIdx, wsH, ui.EffectiveListRowStep(a.cfg, a.geom.IsMobile))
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
		a.state.Mode = state.ModeNormal
		if a.state.MobileInboxOpen {
			a.state.MobileInboxOpen = false
		}
		a.recomputeAndSync(ctx)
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
			a.state.Mode = state.ModeNormal
			a.state.MobileInboxOpen = false
			a.recomputeAndSync(ctx)
			return
		}
		if a.state.SelectedSpaceHeaderKey != "" {
			srows := spaceRows()
			idx := a.state.SelectedSpaceRowIndex(srows)
			if idx >= 0 && idx < len(srows) && srows[idx].Kind == state.SidebarSpaceRowMachineHeader {
				sr := srows[idx]
				a.activateSpaceMachineHeader(ctx, sr)
				return
			}
		}
		a.state.SwitchWorkspace(a.state.SelectedWorkspace)
		if a.state.SelectedSpaceTab >= 0 {
			a.state.SwitchTab(a.state.SelectedSpaceTab)
		}
		a.state.Mode = state.ModeNormal
		a.state.MobileInboxOpen = false
		a.recomputeAndSync(ctx)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			if a.geom.IsMobile {
				a.state.MobileInboxOpen = false
			} else {
				a.state.SidebarVisible = false
				a.cfg.SidebarVisible = false
				a.state.StateDirty = true
			}
			a.state.Mode = state.ModeNormal
			a.recomputeAndSync(ctx)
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
		case 'm':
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
			}
		case 'e':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.toggleSettleTerminal(e.TerminalAddr, e.PaneName, e.Status)
					a.recomputeAndSync(ctx)
				}
			}
		case '*':
			if a.state.NavigateSection == 1 {
				a.togglePinFocusedAgent(true)
			}
		case 'n':
			if a.state.NavigateSection == 1 {
				if e, ok := a.selectedHerdAgent(); ok {
					a.quickApproveOrDeny(ctx, e.TerminalAddr, e.PaneName, e.Status, false)
				}
				return
			}
			a.state.Mode = state.ModeNormal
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
			a.state.Mode = state.ModeNormal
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
			idx := int(ev.Rune() - '1')
			if a.state.SwitchWorkspace(idx) {
				a.state.SelectedSpaceHeaderKey = ""
				a.state.Mode = state.ModeNormal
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
		a.state.Mode = state.ModeNormal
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
			a.state.Mode = state.ModeNormal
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
	if pane == nil {
		return
	}
	pvt := a.PaneVT(pane.ID)
	if pvt == nil {
		return
	}
	cx, cy, _, _ := pvt.Cursor()
	sbLen := pvt.ScrollbackLen()
	a.state.CopyMode = &state.CopyModeState{
		PaneID:    pane.ID,
		CursorRow: sbLen + cy,
		CursorCol: cx,
	}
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
	a.state.Mode = state.ModeNormal
}

func (a *App) handleCopyModeKey(ctx context.Context, ev *tcell.EventKey) {
	cm := a.state.CopyMode
	if cm == nil {
		a.state.Mode = state.ModeNormal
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
	case state.ModalTemplates:
		a.handleTemplatesModalKey(ctx, m, ev)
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
		a.state.Mode = state.ModeNormal
		a.state.MarkFocusedSeen()
		a.recomputeAndSync(ctx)
	case "menu:spaces":
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
			a.state.MobileInboxOpen = true
		} else {
			a.state.SidebarVisible = true
			a.cfg.SidebarVisible = true
		}
		a.state.Mode = state.ModeNavigate
		a.state.NavigateSection = 0
		a.state.SidebarActiveTab = 0
		if a.state.SelectedWorkspace < 0 || a.state.SelectedWorkspace >= len(a.state.Workspaces) {
			a.state.SelectedWorkspace = a.state.ActiveWorkspace
		}
		a.state.SelectedSpaceTab = -1
		a.recomputeAndSync(ctx)
	case "menu:herd":
		if a.geom.IsMobile {
			a.state.Drawer.Open = false
			a.state.Drawer.ShowDetail = false
			a.state.MobileInboxOpen = true
		} else {
			a.state.SidebarVisible = true
			a.cfg.SidebarVisible = true
		}
		a.state.Mode = state.ModeNavigate
		a.state.NavigateSection = 1
		a.state.SidebarActiveTab = 1
		a.recomputeAndSync(ctx)
	case "menu:files":
		a.state.MobileInboxOpen = false
		a.openDrawerTab(ctx, ui.DrawerTabFiles, false)
	case "menu:changes":
		a.state.MobileInboxOpen = false
		a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	case "menu:new_tab":
		closeMobileOverlays()
		a.state.Mode = state.ModeNormal
		a.openLauncher(ctx)
	case "menu:palette":
		closeMobileOverlays()
		a.state.Mode = state.ModeNormal
		a.executeBinding(ctx, config.Binding{Action: config.ActionCommandPalette})
	case "menu:board", "menu:alerts":
		closeMobileOverlays()
		a.state.Mode = state.ModeNormal
		a.openBoardModal()
	case "menu:new_space":
		closeMobileOverlays()
		a.state.Mode = state.ModeNormal
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewWorkspace})
	case "menu:run_cmd":
		closeMobileOverlays()
		a.state.Mode = state.ModeNormal
		a.executeBinding(ctx, config.Binding{Action: config.ActionRunCommand})
	case "menu:check_updates":
		a.checkForUpdates(ctx, true, true)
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
	if err := config.Save(a.opts.ConfigPath, a.cfg); err != nil {
		a.state.SetToast("Save failed: "+err.Error(), true, 3*time.Second)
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
		if err := config.Save(a.opts.ConfigPath, a.cfg); err != nil {
			a.state.SetToast("Save failed: "+err.Error(), true, 3*time.Second)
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
				a.state.SetToast("Rename failed: "+err.Error(), true, 3*time.Second)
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
							a.state.SetToast("machine add failed: "+state.MaskTargetIP(err.Error()), true, 4*time.Second)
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
				a.state.SetToast("Save recipe failed: "+err.Error(), true, 4*time.Second)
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
				a.state.SetToast("Save squad recipe failed: "+err.Error(), true, 4*time.Second)
			} else if err := config.Save(a.opts.ConfigPath, a.cfg); err != nil {
				a.state.SetToast("Save config failed: "+err.Error(), true, 4*time.Second)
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
	}
}

func (a *App) handleInputModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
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
	for _, tab := range ws.Tabs {
		if tab != nil && tab.Layout != nil {
			paneCount += tab.Layout.PaneCount()
		} else if tab != nil {
			paneCount += len(tab.Panes)
		}
	}
	msg := fmt.Sprintf("Close workspace %q and kill %s (%s)?",
		ws.Name,
		pluralCount(len(ws.Tabs), "tab", "tabs"),
		pluralCount(paneCount, "pane", "panes"),
	)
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
	if pane == nil {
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
					a.state.SetToast("remove machine failed: "+state.MaskTargetIP(err.Error()), true, 3*time.Second)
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
	a.state.Mode = state.ModeNormal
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
				a.state.SetToast("reconnect failed: "+state.MaskTargetIP(err.Error()), true, 3*time.Second)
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

func (a *App) launchSelectedTemplate(ctx context.Context, m *state.ModalState) {
	if m.Selected >= 0 && m.Selected < len(a.state.Templates) {
		tpl := a.state.Templates[m.Selected]
		if strings.TrimSpace(tpl.Error) != "" {
			a.state.SetToast(fmt.Sprintf("Template %s has error: %s", tpl.Name, strings.TrimSpace(tpl.Error)), true, 4*time.Second)
			return
		}
		a.state.Modal = nil
		a.launchTemplateAsync(ctx, tpl.Name, "split-v", "")
	} else {
		a.state.Modal = nil
	}
}

func (a *App) handleTemplatesModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown:
		if m.Selected+1 < len(a.state.Templates) {
			m.Selected++
		}
	case tcell.KeyEnter:
		a.launchSelectedTemplate(ctx, m)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'j':
			if m.Selected+1 < len(a.state.Templates) {
				m.Selected++
			}
		case 'k':
			if m.Selected > 0 {
				m.Selected--
			}
		}
	}
}

func (a *App) launcherSelectedItem(m *state.ModalState) (state.LauncherItem, bool) {
	if m == nil {
		return state.LauncherItem{}, false
	}
	items := m.LauncherItems
	if len(items) == 0 && m.Query == "" {
		items = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), "")
		m.LauncherItems = items
	}
	if len(items) == 0 {
		return state.LauncherItem{}, false
	}
	idx := m.Selected
	if idx < 0 {
		idx = 0
	}
	if idx >= len(items) {
		idx = len(items) - 1
	}
	return items[idx], true
}

func (a *App) openLauncherModelPicker(m *state.ModalState) {
	it, ok := a.launcherSelectedItem(m)
	if !ok || !it.Installed || it.Kind != "agent" {
		a.state.SetToast("Select an installed AI agent to pick a model", false, 2*time.Second)
		return
	}
	if it.Program.ModelFlag == "" {
		a.state.SetToast(it.Name+" has no known --model flag", false, 2500*time.Millisecond)
		return
	}
	m.PromptMode = false
	m.ModelMode = true
	m.ModelTargetKey = it.Program.Key
	m.Extra = it.Name
	m.ModelInput = ""
	if m.LauncherModels != nil {
		m.ModelInput = m.LauncherModels[it.Program.Key]
	}
}

func (a *App) applyLauncherModel(m *state.ModalState, model string) {
	if m == nil {
		return
	}
	key := m.ModelTargetKey
	if key == "" {
		if it, ok := a.launcherSelectedItem(m); ok {
			key = it.Program.Key
		}
	}
	if key != "" {
		if m.LauncherModels == nil {
			m.LauncherModels = make(map[string]string)
		}
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			delete(m.LauncherModels, key)
		} else {
			m.LauncherModels[key] = trimmed
		}
	}
	m.ModelMode = false
	m.ModelInput = ""
}

func (a *App) addSelectedToSquad(m *state.ModalState) {
	it, ok := a.launcherSelectedItem(m)
	if !ok {
		return
	}
	if !it.Installed {
		a.state.SetToast(it.Name+" is not installed", true, 2500*time.Millisecond)
		return
	}
	if it.Kind == "template" {
		a.state.SetToast("Squad tabs support agents and shells (launch templates directly)", false, 2500*time.Millisecond)
		return
	}
	if len(m.SquadPanes) >= 6 {
		a.state.SetToast("Squad tab max is 6 panes", false, 2*time.Second)
		return
	}
	model := ""
	if m.LauncherModels != nil && it.Kind == "agent" {
		model = strings.TrimSpace(m.LauncherModels[it.Program.Key])
	}
	m.SquadPanes = append(m.SquadPanes, state.SquadPaneSpec{Item: it, Model: model})
	lbl := it.Name
	if model != "" {
		lbl += " (" + model + ")"
	}
	a.state.SetToast(fmt.Sprintf("Added %s to Squad (%d panes) — Enter to launch", lbl, len(m.SquadPanes)), false, 2200*time.Millisecond)
}

func (a *App) popSquadPane(m *state.ModalState) {
	if m == nil || len(m.SquadPanes) == 0 {
		return
	}
	m.SquadPanes = m.SquadPanes[:len(m.SquadPanes)-1]
}

func (a *App) promptSaveSquadRecipe(m *state.ModalState) {
	if m == nil || len(m.SquadPanes) == 0 {
		a.state.SetToast("Add at least one agent to Squad first (^a)", false, 2*time.Second)
		return
	}
	a.pendingSquadPanes = append([]state.SquadPaneSpec(nil), m.SquadPanes...)
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Save Squad as Recipe",
		Prompt:      "Recipe name (saved to config.toml with per-pane models):",
		Query:       "squad",
		Cursor:      len("squad"),
		InputAction: state.InputSaveSquadRecipe,
	}
}

func squadHasAgent(panes []state.SquadPaneSpec) bool {
	for _, sp := range panes {
		if sp.Item.Kind == "agent" {
			return true
		}
	}
	return false
}

func launcherTaskForItem(m *state.ModalState, it state.LauncherItem) string {
	if m == nil {
		return ""
	}
	t := strings.TrimSpace(m.TaskPrompt)
	if t == "" {
		return ""
	}
	if m.TaskPromptTarget == "" || m.TaskPromptTarget == it.Program.Key || m.TaskPromptTarget == it.Name {
		return t
	}
	return ""
}

func launcherTaskForSquad(m *state.ModalState) string {
	if m == nil || !squadHasAgent(m.SquadPanes) {
		return ""
	}
	t := strings.TrimSpace(m.TaskPrompt)
	if t == "" {
		return ""
	}
	if m.TaskPromptTarget == "" || m.TaskPromptTarget == "squad" {
		return t
	}
	for _, sp := range m.SquadPanes {
		if sp.Item.Kind == "agent" && (m.TaskPromptTarget == sp.Item.Program.Key || m.TaskPromptTarget == sp.Item.Name) {
			return t
		}
	}
	return ""
}

func (a *App) enterLauncherPromptMode(m *state.ModalState) {
	if m == nil {
		return
	}
	if len(m.SquadPanes) > 0 {
		if !squadHasAgent(m.SquadPanes) {
			a.state.SetToast("Add an AI agent to Squad to enter a task prompt", false, 2*time.Second)
			return
		}
		if launcherTaskForSquad(m) == "" {
			m.TaskPrompt = ""
		}
		m.ModelMode = false
		m.PromptMode = true
		m.TaskPromptTarget = "squad"
		m.Extra = "Squad"
		return
	}
	if it, ok := a.launcherSelectedItem(m); ok && it.Installed && it.Kind != "shell" {
		targetKey := it.Program.Key
		if targetKey == "" {
			targetKey = it.Name
		}
		if m.TaskPromptTarget != targetKey {
			m.TaskPrompt = ""
		}
		m.TaskPromptTarget = targetKey
		m.ModelMode = false
		m.PromptMode = true
		m.Extra = it.Name
		return
	}
	a.state.SetToast("Select an AI agent to enter a task prompt", false, 2*time.Second)
}

func (a *App) launchLauncherSelected(ctx context.Context, m *state.ModalState, target string) {
	if m != nil && len(m.SquadPanes) > 0 {
		if target == "split-v" || target == "split-h" {
			a.state.SetToast("Squad launches as a new tab — press Enter to launch or ^x to pop", false, 2500*time.Millisecond)
			return
		}
		panes := append([]state.SquadPaneSpec(nil), m.SquadPanes...)
		prompt := launcherTaskForSquad(m)
		if len(panes) > 1 {
			rec := buildSquadRecipe("squad", panes, false)
			if _, err := preflightRecipe(rec, prompt); err != nil {
				a.state.SetToast("Squad launch failed: "+err.Error(), true, 4*time.Second)
				return
			}
		}
		a.state.Modal = nil
		a.launchSquadTab(ctx, panes, prompt)
		return
	}
	it, ok := a.launcherSelectedItem(m)
	if !ok {
		a.state.Modal = nil
		return
	}
	if it.Error != "" {
		a.state.SetToast(fmt.Sprintf("Template %s has error: %s", it.Name, it.Error), true, 4*time.Second)
		return
	}
	if !it.Installed {
		a.state.SetToast(it.Name+" is not installed", true, 3*time.Second)
		return
	}
	if target == "" {
		target = m.LaunchTarget
		if target == "" {
			target = "tab"
		}
	}
	prompt := launcherTaskForItem(m, it)
	model := ""
	if m.LauncherModels != nil && it.Kind == "agent" && it.Program.ModelFlag != "" {
		model = strings.TrimSpace(m.LauncherModels[it.Program.Key])
	}
	a.state.Modal = nil
	a.launchItem(ctx, it, target, model, prompt)
}

func (a *App) handleLauncherModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := m.LauncherItems
	if len(items) == 0 && m.Query == "" {
		items = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), "")
		m.LauncherItems = items
	}

	if m.ModelMode {
		cyclePreset := func(delta int) {
			it, ok := a.launcherSelectedItem(m)
			if !ok {
				return
			}
			presets := append([]string{""}, a.modelsForLauncherItem(it)...)
			if len(presets) <= 1 {
				return
			}
			cur := strings.TrimSpace(m.ModelInput)
			idx := -1
			for i, p := range presets {
				if strings.EqualFold(p, cur) {
					idx = i
					break
				}
			}
			if idx < 0 {
				if delta > 0 {
					idx = 1
				} else {
					idx = len(presets) - 1
				}
			} else {
				idx = (idx + delta + len(presets)) % len(presets)
			}
			m.ModelInput = presets[idx]
		}
		switch ev.Key() {
		case tcell.KeyEscape, tcell.KeyCtrlL:
			m.ModelMode = false
			m.ModelInput = ""
		case tcell.KeyEnter:
			a.applyLauncherModel(m, m.ModelInput)
		case tcell.KeyTab, tcell.KeyRight, tcell.KeyDown:
			cyclePreset(1)
		case tcell.KeyBacktab, tcell.KeyLeft, tcell.KeyUp:
			cyclePreset(-1)
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(m.ModelInput)
			if len(runes) > 0 {
				m.ModelInput = string(runes[:len(runes)-1])
			}
		case tcell.KeyCtrlU:
			m.ModelInput = ""
		case tcell.KeyRune:
			m.ModelInput += string(ev.Rune())
		}
		return
	}

	if m.PromptMode {
		switch ev.Key() {
		case tcell.KeyEscape:
			m.TaskPrompt = ""
			m.TaskPromptTarget = ""
			m.PromptMode = false
		case tcell.KeyTab, tcell.KeyBacktab, tcell.KeyCtrlK:
			m.PromptMode = false
		case tcell.KeyCtrlL:
			a.openLauncherModelPicker(m)
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			runes := []rune(m.TaskPrompt)
			if len(runes) > 0 {
				m.TaskPrompt = string(runes[:len(runes)-1])
			}
		case tcell.KeyCtrlU:
			m.TaskPrompt = ""
		case tcell.KeyEnter:
			a.launchLauncherSelected(ctx, m, "")
		case tcell.KeyCtrlT:
			a.launchLauncherSelected(ctx, m, "tab")
		case tcell.KeyCtrlV:
			a.launchLauncherSelected(ctx, m, "split-v")
		case tcell.KeyCtrlS:
			a.launchLauncherSelected(ctx, m, "split-h")
		case tcell.KeyRune:
			m.TaskPrompt += string(ev.Rune())
		}
		return
	}

	rebuild := func() {
		m.LauncherItems = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), m.Query)
		m.Selected = 0
		m.Scroll = 0
	}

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
			rebuild()
		}
	case tcell.KeyCtrlU:
		if m.Query != "" {
			m.Query = ""
			rebuild()
		}
	case tcell.KeyTab, tcell.KeyCtrlK:
		a.enterLauncherPromptMode(m)
	case tcell.KeyCtrlL:
		a.openLauncherModelPicker(m)
	case tcell.KeyCtrlA:
		a.addSelectedToSquad(m)
	case tcell.KeyCtrlX:
		a.popSquadPane(m)
	case tcell.KeyCtrlW:
		a.promptSaveSquadRecipe(m)
	case tcell.KeyEnter:
		a.launchLauncherSelected(ctx, m, "")
	case tcell.KeyCtrlT:
		a.launchLauncherSelected(ctx, m, "tab")
	case tcell.KeyCtrlV:
		a.launchLauncherSelected(ctx, m, "split-v")
	case tcell.KeyCtrlS:
		a.launchLauncherSelected(ctx, m, "split-h")
	case tcell.KeyRune:
		r := ev.Rune()
		if m.Query == "" && len(m.SquadPanes) == 0 && r >= '1' && r <= '9' {
			for _, it := range items {
				if it.Hotkey == r && it.Installed {
					target := m.LaunchTarget
					if target == "" {
						target = "tab"
					}
					model := ""
					if m.LauncherModels != nil && it.Kind == "agent" && it.Program.ModelFlag != "" {
						model = strings.TrimSpace(m.LauncherModels[it.Program.Key])
					}
					a.state.Modal = nil
					a.launchItem(ctx, it, target, model, launcherTaskForItem(m, it))
					return
				}
			}
		}
		m.Query += string(r)
		rebuild()
	}
}

// --- Fuzzy Command Palette (`prefix+ctrl+p` / `prefix+space`) ---

func (a *App) openCommandPalette() {
	a.state.Modal = &state.ModalState{
		Kind:         state.ModalPalette,
		Title:        "Command Palette",
		PaletteItems: a.buildPaletteItems(""),
	}
}

func (a *App) buildPaletteItems(query string) []state.PaletteItem {
	q := strings.ToLower(strings.TrimSpace(query))
	tokens := strings.Fields(q)
	matches := func(cat, label, shortcut string) bool {
		if len(tokens) == 0 {
			return true
		}
		hay := strings.ToLower(cat + " " + label + " " + shortcut)
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				return false
			}
		}
		return true
	}

	var out []state.PaletteItem
	// 1. All single-trigger actions from ActionCatalog.
	for _, meta := range config.ActionCatalog() {
		if meta.IsPrefix || meta.Indexed || meta.Action == config.ActionCommandPalette || meta.Action == config.ActionNone {
			continue
		}
		cat := "Action"
		switch meta.Action {
		case config.ActionWorkspacePicker, config.ActionFocusHerd, config.ActionToggleSidebar, config.ActionCycleSidebarGroup, config.ActionCycleSidebarSort, config.ActionToggleSidebarAttention:
			cat = "Sidebar"
		}
		sc := ""
		if ls := a.keymap.ByAction[meta.Action]; len(ls) > 0 {
			sc = strings.Join(ls, " / ")
		}
		label := strings.ToUpper(meta.Label[:1]) + meta.Label[1:]
		if matches(cat, label, sc) {
			out = append(out, state.PaletteItem{
				ID:       "action:" + meta.Field,
				Category: cat,
				Label:    label,
				Shortcut: sc,
				Action:   int(meta.Action),
			})
		}
	}

	// 2. Direct sidebar, pane & config helpers.
	extras := []state.PaletteItem{
		{ID: "cmd:join_pane", Category: "Pane", Label: "Join pane from another tab into current tab"},
		{ID: "pane_layout:equalize", Category: "Pane", Label: "Pane layout: equalize split ratios", Value: layout.PresetEqualize},
		{ID: "pane_layout:even-horizontal", Category: "Pane", Label: "Pane layout: even-horizontal (columns)", Value: layout.PresetEvenHorizontal},
		{ID: "pane_layout:even-vertical", Category: "Pane", Label: "Pane layout: even-vertical (rows)", Value: layout.PresetEvenVertical},
		{ID: "pane_layout:main-left", Category: "Pane", Label: "Pane layout: main-left (60/40 master)", Value: layout.PresetMainLeft},
		{ID: "pane_layout:main-top", Category: "Pane", Label: "Pane layout: main-top (60/40 master)", Value: layout.PresetMainTop},
		{ID: "pane_layout:tiled", Category: "Pane", Label: "Pane layout: tiled (2D grid)", Value: layout.PresetTiled},
		{ID: "pane_layout:rotate-splits", Category: "Pane", Label: "Pane layout: rotate-splits (flip axes)", Value: layout.PresetRotateSplits},
		{ID: "cmd:flip_sort_dir", Category: "Sidebar", Label: "Flip sidebar sort direction (asc/desc)"},
		{ID: "cmd:toggle_row_density", Category: "Sidebar", Label: "Toggle row spacing (comfortable / compact)"},
		{ID: "cmd:drawer_refresh", Category: "Drawer", Label: "Refresh Files & Changes drawer"},
		{ID: "cmd:squad", Category: "Agent", Label: "Launch Multi-Agent Squad Tab (pick models & splits)"},
		{ID: "cmd:save_recipe", Category: "Recipe", Label: "Save current workspace as recipe"},
		{ID: "cmd:watch_output", Category: "Pane", Label: "Watch pane output for text (notify on match)"},
		{ID: "cmd:put_file", Category: "Pane", Label: "Send local file to focused pane (hc put)"},
		{ID: "cmd:core_health", Category: "Action", Label: "Core health & diagnostics (herdr-core)"},
		{ID: "cmd:check_updates", Category: "Action", Label: "Check for updates"},
		{ID: "cmd:save_config", Category: "Action", Label: "Save config to disk"},
		{ID: "layout:auto", Category: "Layout", Label: "Layout mode: auto (responsive)", Value: "auto"},
		{ID: "layout:mobile", Category: "Layout", Label: "Layout mode: mobile (full-screen inbox)", Value: "mobile"},
		{ID: "layout:desktop", Category: "Layout", Label: "Layout mode: desktop (pinned sidebar)", Value: "desktop"},
	}
	for _, it := range extras {
		if matches(it.Category, it.Label, it.Shortcut) {
			out = append(out, it)
		}
	}
	if _, _, pane := a.state.FocusedPane(); pane != nil && pane.TerminalAddr != "" {
		if pat, watching := a.hasOutputWatch(pane.TerminalAddr); watching {
			lbl := fmt.Sprintf("Cancel pane output watch (%q)", pat)
			if matches("Pane", lbl, "") {
				out = append(out, state.PaletteItem{ID: "cmd:cancel_watch_output", Category: "Pane", Label: lbl})
			}
		}
		if failed := strings.TrimSpace(a.failedFirstTasks[pane.TerminalAddr]); failed != "" {
			lbl := "Resend failed initial task to focused pane"
			if matches("Pane", lbl, "") {
				out = append(out, state.PaletteItem{ID: "cmd:resend_first_task", Category: "Pane", Label: lbl})
			}
		}
	}

	// 2b. Configured workspace layout recipes.
	for _, r := range a.cfg.Recipes {
		lbl := "Recipe: " + r.Name
		if r.Description != "" {
			lbl += " — " + r.Description
		}
		if matches("Recipe", lbl, "") {
			out = append(out, state.PaletteItem{
				ID:       "recipe:" + r.Name,
				Category: "Recipe",
				Label:    lbl,
				Value:    r.Name,
			})
		}
	}

	// 3. Built-in themes & panel focus colors.
	for _, theme := range config.BuiltinThemes {
		lbl := "Theme: " + theme
		if theme == a.cfg.Theme {
			lbl += " (active)"
		}
		if matches("Theme", lbl, "") {
			out = append(out, state.PaletteItem{
				ID:       "theme:" + theme,
				Category: "Theme",
				Label:    lbl,
				Value:    theme,
			})
		}
	}
	for _, fc := range config.BuiltinFocusColors {
		lbl := "Focus color: " + fc
		if fc == "theme" {
			lbl = "Focus color: theme (follows theme)"
		}
		if fc == a.cfg.FocusColor {
			lbl += " (active)"
		}
		if matches("Focus", lbl, "") {
			out = append(out, state.PaletteItem{
				ID:       "focus:" + fc,
				Category: "Focus",
				Label:    lbl,
				Value:    fc,
			})
		}
	}
	// Allow typing any custom #RGB / #RRGGBB hex directly into the Command Palette!
	for _, tok := range tokens {
		if _, normHex, ok := config.ParseHexColor(tok); ok {
			out = append(out, state.PaletteItem{
				ID:       "focus:" + normHex,
				Category: "Focus",
				Label:    "Focus color: " + normHex + " (custom hex)",
				Value:    normHex,
			})
			break
		}
	}

	// 4. User-configured custom commands.
	for i, cc := range a.cfg.Keys.Commands {
		lbl := cc.Description
		if lbl == "" {
			lbl = cc.Command
		}
		sc := strings.Join(cc.Key, " / ")
		if matches("Custom", lbl, sc) {
			out = append(out, state.PaletteItem{
				ID:       fmt.Sprintf("custom:%d", i),
				Category: "Custom",
				Label:    lbl,
				Shortcut: sc,
				Value:    fmt.Sprintf("%d", i),
			})
		}
	}
	return out
}

func (a *App) confirmPaletteSelection(ctx context.Context, m *state.ModalState) {
	items := m.PaletteItems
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
	a.executePaletteItem(ctx, it)
}

func (a *App) executePaletteItem(ctx context.Context, it state.PaletteItem) {
	switch {
	case it.Action != 0:
		a.executeBinding(ctx, config.Binding{Action: config.Action(it.Action)})
	case strings.HasPrefix(it.ID, "theme:"):
		a.cfg.Theme = it.Value
		a.palette = config.PaletteForConfig(a.cfg)
		a.omarchyThemeSig = config.OmarchyThemeSignature()
		a.syncDisplayFacts()
		lbl := it.Value
		if a.palette.SourceName != "" {
			lbl += " (" + a.palette.SourceName + ")"
		}
		a.state.SetToast("Theme: "+lbl, false, 1500*time.Millisecond)
	case strings.HasPrefix(it.ID, "focus:"):
		a.cfg.FocusColor = config.NormalizeFocusColor(it.Value)
		a.palette = config.PaletteForConfig(a.cfg)
		a.syncDisplayFacts()
		a.state.SetToast("Focus color: "+a.cfg.FocusColor, false, 1500*time.Millisecond)
	case strings.HasPrefix(it.ID, "layout:"):
		a.cfg.LayoutMode = it.Value
		a.state.LayoutMode = it.Value
		if it.Value == "desktop" {
			a.state.MobileInboxOpen = false
		}
		a.recomputeAndSync(ctx)
		a.state.SetToast("Layout: "+it.Value, false, 1500*time.Millisecond)
	case it.ID == "cmd:join_pane":
		a.openPaneTransferModal("join")
	case strings.HasPrefix(it.ID, "pane_layout:"):
		if _, err := a.applyPaneLayoutPreset(ctx, it.Value); err != nil {
			a.state.SetToast(err.Error(), false, 2*time.Second)
		}
	case it.ID == "cmd:flip_sort_dir":
		dir := a.state.ToggleSidebarSortDir()
		a.cfg.SidebarSortDir = dir
		a.recomputeAndSync(ctx)
		a.state.SetToast(fmt.Sprintf("Sidebar sort: %s (%s)", a.state.SidebarSortBy, dir), false, 1500*time.Millisecond)
	case it.ID == "cmd:drawer_refresh":
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
		} else {
			a.refreshDrawer(ctx, false)
		}
		a.state.SetToast("Refreshing Files & Changes…", false, 1500*time.Millisecond)
	case it.ID == "cmd:watch_output":
		a.openWatchOutputModal()
	case it.ID == "cmd:put_file":
		a.openPutFileModal()
	case it.ID == "cmd:cancel_watch_output":
		if _, _, pane := a.state.FocusedPane(); pane != nil && a.cancelOutputWatch(pane.TerminalAddr) {
			a.state.SetToast("Cancelled pane output watch", false, 2*time.Second)
		}
	case it.ID == "cmd:resend_first_task":
		if _, _, pane := a.state.FocusedPane(); pane != nil && pane.TerminalAddr != "" {
			name := pane.TerminalAddr
			if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
				name = t.DisplayName()
			}
			a.openQuickReplyModal(pane.TerminalAddr, name, "")
		}
	case it.ID == "cmd:core_health":
		a.openCoreHealthModal()
	case it.ID == "cmd:squad":
		a.openLauncher(ctx)
		a.state.SetToast("Pick agents: ^l model · ^a add to squad · ^k task · Enter launch", false, 3500*time.Millisecond)
	case it.ID == "cmd:save_recipe":
		defName := ""
		if ws := a.state.CurrentWorkspace(); ws != nil {
			defName = ws.Name
		}
		a.state.Modal = &state.ModalState{
			Kind:        state.ModalInput,
			Title:       "Save Workspace as Recipe",
			Prompt:      "Recipe name (saved to config.toml):",
			Query:       defName,
			InputAction: state.InputSaveRecipe,
		}
	case strings.HasPrefix(it.ID, "recipe:"):
		rec, ok := a.cfg.FindRecipe(it.Value)
		if !ok {
			a.state.SetToast("Recipe not found: "+it.Value, true, 3*time.Second)
			return
		}
		if err := a.LaunchRecipe(ctx, rec, "", "", false); err != nil {
			a.state.SetToast("Recipe failed: "+err.Error(), true, 4*time.Second)
		} else {
			a.state.SetToast("Launched recipe "+rec.Name, false, 2*time.Second)
		}
	case it.ID == "cmd:check_updates":
		a.checkForUpdates(ctx, true, true)
	case it.ID == "cmd:toggle_row_density":
		if a.cfg.RowDensity == "compact" {
			a.cfg.RowDensity = "comfortable"
		} else {
			a.cfg.RowDensity = "compact"
		}
		a.recomputeAndSync(ctx)
		a.ensureWorkspaceVisibleInSidebar(a.state.SelectedWorkspace)
		a.ensureAgentRowVisibleInSidebar(a.state.SelectedAgentRow)
		a.ensureDrawerListVisible()
		a.state.SetToast("Row spacing: "+a.cfg.RowDensity, false, 2*time.Second)
	case it.ID == "cmd:save_config":
		if err := config.Save(a.opts.ConfigPath, a.cfg); err != nil {
			a.state.SetToast("Save failed: "+err.Error(), true, 3*time.Second)
		} else {
			a.state.SetToast("Saved config.toml", false, 2*time.Second)
		}
	case strings.HasPrefix(it.ID, "custom:"):
		var idx int
		if _, err := fmt.Sscanf(it.Value, "%d", &idx); err == nil && idx >= 0 && idx < len(a.cfg.Keys.Commands) {
			a.executeCustomCommand(ctx, a.cfg.Keys.Commands[idx])
		}
	}
}

func (a *App) handlePaletteModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := m.PaletteItems
	if len(items) == 0 && m.Query == "" {
		items = a.buildPaletteItems("")
		m.PaletteItems = items
	}
	rebuild := func() {
		m.PaletteItems = a.buildPaletteItems(m.Query)
		m.Selected = 0
		m.Scroll = 0
	}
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
	case tcell.KeyPgUp:
		m.Selected = maxInt(0, m.Selected-8)
	case tcell.KeyPgDn:
		if len(items) > 0 {
			m.Selected = minInt(len(items)-1, m.Selected+8)
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
			rebuild()
		}
	case tcell.KeyCtrlU:
		if m.Query != "" {
			m.Query = ""
			rebuild()
		}
	case tcell.KeyEnter:
		a.confirmPaletteSelection(ctx, m)
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
		rebuild()
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
