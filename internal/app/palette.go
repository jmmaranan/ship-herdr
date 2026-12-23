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

// --- Fuzzy Command Palette (`prefix+ctrl+p`) ---

func (a *App) openCommandPalette() {
	a.openCommandPaletteFromDock(0)
}

func (a *App) openCommandPaletteFromDock(prevDock layout.PaneID) {
	a.state.Modal = &state.ModalState{
		Kind:         state.ModalPalette,
		Title:        "Command Palette",
		PaletteItems: a.buildPaletteItems(""),
		TargetPane:   prevDock,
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
		if meta.IsPrefix || meta.Indexed || meta.Action == config.ActionCommandPalette || meta.Action == config.ActionOpenInbox || meta.Action == config.ActionStackNext || meta.Action == config.ActionStackPrev || meta.Action == config.ActionNone {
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

	inboxShortcut := ""
	if ls := a.keymap.ByAction[config.ActionOpenInbox]; len(ls) > 0 {
		inboxShortcut = strings.Join(ls, " / ")
	}
	inboxLabel := "Queued messages / pane inbox"
	if totalQ := a.totalSendQueueCount(); totalQ > 0 {
		inboxLabel = fmt.Sprintf("Queued messages / pane inbox (%d)", totalQ)
	}

	stackNextSC := ""
	if ls := a.keymap.ByAction[config.ActionStackNext]; len(ls) > 0 {
		stackNextSC = strings.Join(ls, " / ")
	}
	stackPrevSC := ""
	if ls := a.keymap.ByAction[config.ActionStackPrev]; len(ls) > 0 {
		stackPrevSC = strings.Join(ls, " / ")
	}

	// 2. Direct sidebar, pane & config helpers.
	extras := []state.PaletteItem{
		{ID: "cmd:open_inbox", Category: "Agent", Label: inboxLabel, Shortcut: inboxShortcut},
		{ID: "cmd:stack_next", Category: "Pane", Label: "Next tab in stack / dock", Shortcut: stackNextSC},
		{ID: "cmd:stack_prev", Category: "Pane", Label: "Previous tab in stack / dock", Shortcut: stackPrevSC},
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
		{ID: "cmd:pin_workspace", Category: "Workspace", Label: "Pin / unpin current workspace (SPACES PINNED)"},
		{ID: "cmd:toggle_worktree_clustering", Category: "Sidebar", Label: "Toggle SPACES worktree clustering"},
		{ID: "cmd:zoom_sidebar", Category: "Sidebar", Label: "Zoom / unzoom Spaces & HERD panel"},
		{ID: "cmd:drawer_refresh", Category: "Drawer", Label: "Refresh Files & Changes drawer"},
		{ID: "cmd:git_history", Category: "Drawer", Label: "Git history / recent commits"},
		{ID: "cmd:zoom_drawer", Category: "Drawer", Label: "Zoom / unzoom Files & Changes panel"},
		{ID: "cmd:squad", Category: "Agent", Label: "Launch Multi-Agent Squad Tab (pick models & splits)"},
		{ID: "cmd:resume_agents", Category: "Agent", Label: "Resume interrupted agents"},
		{ID: "cmd:clear_resume", Category: "Agent", Label: "Clear resume metadata"},
		{ID: "cmd:save_recipe", Category: "Recipe", Label: "Save current workspace as recipe"},
		{ID: "cmd:watch_output", Category: "Pane", Label: "Watch pane output for text (notify on match)"},
		{ID: "cmd:put_file", Category: "Pane", Label: "Send local file to focused pane (hc put)"},
		{ID: "cmd:core_health", Category: "Action", Label: "Core health & diagnostics (herdr-core)"},
		{ID: "cmd:report_issue", Category: "Action", Label: "Report an issue / diagnostics"},
		{ID: "cmd:view_errors", Category: "Action", Label: "View recent errors"},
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
	prevDock := m.TargetPane
	a.state.Modal = nil
	a.executePaletteItemWithPrevDock(ctx, it, prevDock)
}

func (a *App) executePaletteItem(ctx context.Context, it state.PaletteItem) {
	a.executePaletteItemWithPrevDock(ctx, it, 0)
}

func (a *App) executePaletteItemWithPrevDock(ctx context.Context, it state.PaletteItem, prevDock layout.PaneID) {
	switch {
	case it.Action != 0:
		a.executeBindingWithPrevDock(ctx, config.Binding{Action: config.Action(it.Action)}, state.ModeNormal, prevDock)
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
	case it.ID == "cmd:stack_next":
		a.cycleStackOrDock(ctx, prevDock, 1)
	case it.ID == "cmd:stack_prev":
		a.cycleStackOrDock(ctx, prevDock, -1)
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
	case it.ID == "cmd:pin_workspace":
		if pinned, ok := a.state.ToggleWorkspacePinned(a.state.ActiveWorkspace); ok {
			ws := a.state.Workspaces[a.state.ActiveWorkspace]
			a.recomputeAndSync(ctx)
			a.ensureWorkspaceVisibleInSidebar(a.state.ActiveWorkspace)
			if pinned {
				a.state.SetToast("Pinned "+ws.Name, false, 1800*time.Millisecond)
			} else {
				a.state.SetToast("Unpinned "+ws.Name, false, 1800*time.Millisecond)
			}
		}
	case it.ID == "cmd:toggle_worktree_clustering":
		on := a.state.ToggleSpacesGroupWorktrees()
		a.recomputeAndSync(ctx)
		if on {
			a.state.SetToast("SPACES worktree clustering: on", false, 1800*time.Millisecond)
		} else {
			a.state.SetToast("SPACES worktree clustering: off", false, 1800*time.Millisecond)
		}
	case it.ID == "cmd:zoom_sidebar":
		if a.geom.IsMobile {
			a.state.SetToast("Panel zoom is available in desktop layout", false, 2*time.Second)
		} else {
			a.setPanelZoom(ctx, "sidebar", "toggle")
		}
	case it.ID == "cmd:zoom_drawer":
		if a.geom.IsMobile {
			a.state.SetToast("Panel zoom is available in desktop layout", false, 2*time.Second)
		} else {
			a.setPanelZoom(ctx, "drawer", "toggle")
		}
	case it.ID == "cmd:drawer_refresh":
		if !a.state.Drawer.Open {
			a.openDrawerTab(ctx, ui.DrawerTab(a.state.Drawer.Tab), false)
		} else {
			a.refreshDrawer(ctx, false)
		}
		a.state.SetToast("Refreshing Files & Changes…", false, 1500*time.Millisecond)
	case it.ID == "cmd:git_history":
		a.toggleDrawerHistory(ctx, true)
		a.state.SetToast("Opening Git history…", false, 1500*time.Millisecond)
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
	case it.ID == "cmd:resume_agents":
		a.resumeAllPendingAgents(ctx)
	case it.ID == "cmd:view_errors":
		a.openRecentErrorsView(ctx)
	case it.ID == "cmd:clear_resume":
		addr, err := a.clearPaneResumeMetadata("")
		if err != nil {
			a.reportRuntimeError("resume", "Clear resume metadata: "+err.Error(), err, 3*time.Second)
		} else {
			a.state.SetToast("Cleared resume metadata for "+addr, false, 2500*time.Millisecond)
		}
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
			a.reportRuntimeError("recipe", "Recipe failed: "+err.Error(), err, 4*time.Second)
		} else {
			a.state.SetToast("Launched recipe "+rec.Name, false, 2*time.Second)
		}
	case it.ID == "cmd:open_inbox":
		a.openInboxModal("", false)
	case it.ID == "cmd:report_issue":
		a.openReportModal(ctx, false)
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
		if err := a.saveConfig(); err != nil {
			a.reportRuntimeError("config", "Save failed: "+err.Error(), err, 3*time.Second)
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
