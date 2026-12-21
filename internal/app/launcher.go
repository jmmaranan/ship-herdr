package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// --- Quick Agent, Template & Squad Launcher (`prefix+shift+a` / `prefix+t`) ---

func (a *App) openLauncher(ctx context.Context) {
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	if c := a.currentClient(); c != nil {
		if len(a.state.Templates) == 0 {
			tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if tpls, err := c.ListTemplates(tctx); err == nil {
				a.state.Templates = tpls
			}
			cancel()
		} else {
			go func() {
				tctx, cancel := context.WithTimeout(a.bgCtx(), 2*time.Second)
				tpls, err := c.ListTemplates(tctx)
				cancel()
				if err != nil {
					return
				}
				a.post(func() {
					a.state.Templates = tpls
					if a.state.Modal != nil && a.state.Modal.Kind == state.ModalLauncher {
						a.state.Modal.LauncherItems = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), a.state.Modal.Query)
						a.markDirty()
					}
				})
			}()
		}
	}
	installed := a.installedAgentsForCurrentWorkspace()
	if machine != "" && installed == nil {
		if c := a.currentClient(); c != nil {
			agents := programs.StartableAgents()
			script := programs.BuildRemoteDetectScript(agents)
			mName := machine
			go func() {
				ectx, cancel := context.WithTimeout(a.bgCtx(), 5*time.Second)
				defer cancel()
				res, err := c.Exec(ectx, hc.ExecParams{On: mName, Line: script})
				if err != nil {
					return
				}
				found, ok := programs.ParseRemoteDetectOutput(agents, decodeExecOutput(res.Stdout))
				if !ok {
					return
				}
				a.post(func() {
					a.installedAgents[mName] = found
					if a.state.Modal != nil && a.state.Modal.Kind == state.ModalLauncher {
						if ws := a.state.CurrentWorkspace(); ws != nil && ws.Machine == mName {
							a.state.Modal.LauncherItems = a.state.BuildLauncherItems(found, a.state.Modal.Query)
							a.markDirty()
						}
					}
				})
			}()
		}
	}
	a.state.Modal = &state.ModalState{
		Kind:          state.ModalLauncher,
		Title:         "Launch Agent / Terminal",
		LauncherItems: a.state.BuildLauncherItems(installed, ""),
	}
}

func (a *App) launchItem(ctx context.Context, item state.LauncherItem, target string, model string, taskPrompt string) {
	if item.Error != "" {
		a.state.SetToast(fmt.Sprintf("Template %s has error: %s", item.Name, item.Error), true, 4*time.Second)
		return
	}
	if !item.Installed {
		a.state.SetToast(item.Name+" is not installed", true, 3*time.Second)
		return
	}
	if item.Kind == "template" {
		a.launchTemplateAsync(ctx, item.Name, target, taskPrompt)
		return
	}
	if item.Kind == "widget" {
		raw := strings.TrimPrefix(item.Key, "widget:")
		wk, ok := state.ParseWidgetKind(raw)
		if !ok {
			a.state.SetToast("Unknown widget: "+raw, true, 3*time.Second)
			return
		}
		ws, tab, cur := a.state.FocusedPane()
		if ws == nil {
			a.state.SetToast("Open a workspace first", true, 3*time.Second)
			return
		}
		switch target {
		case "split-v":
			if tab != nil && cur != nil {
				a.state.SplitWidgetPaneWithFocus(a.state.ActiveWorkspace, ws.ActiveTab, cur.ID, layout.SplitVertical, wk, true)
			}
		case "split-h":
			if tab != nil && cur != nil {
				a.state.SplitWidgetPaneWithFocus(a.state.ActiveWorkspace, ws.ActiveTab, cur.ID, layout.SplitHorizontal, wk, true)
			}
		default:
			a.state.AddWidgetTabWithFocus(a.state.ActiveWorkspace, "", wk, true)
		}
		a.recomputeAndSync(ctx)
		return
	}
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	var argv []string
	switch item.Kind {
	case "shell":
		argv = nil
	case "agent":
		argv = programs.WrapAgentArgvWithOptions(item.Argv, model, nil, taskPrompt, machine)
	}
	switch target {
	case "split-v":
		a.splitFocused(ctx, layout.SplitVertical, argv, "")
	case "split-h":
		a.splitFocused(ctx, layout.SplitHorizontal, argv, "")
	default:
		a.createTabWithArgv(ctx, argv, "")
	}
}

// modelsForLauncherItem delegates to the shared state.ModelsForLauncherItem helper.
func (a *App) modelsForLauncherItem(it state.LauncherItem) []string {
	return state.ModelsForLauncherItem(a.cfg, it)
}

// buildSquadRecipe converts queued ModalLauncher SquadPanes into a single-tab RecipeConfig
// with balanced equal-width side-by-side splits, per-pane agent/model, and optional {{task}} on pane 0.
func buildSquadRecipe(name string, panes []state.SquadPaneSpec, includeTaskPlaceholder bool) config.RecipeConfig {
	recName := strings.TrimSpace(name)
	if recName == "" {
		recName = "squad"
	}
	n := len(panes)
	rPanes := make([]config.RecipePaneConfig, 0, n)
	for i, sp := range panes {
		rp := config.RecipePaneConfig{
			Name:  strings.TrimSpace(sp.Item.Name),
			Model: strings.TrimSpace(sp.Model),
		}
		if sp.Item.Kind == "agent" {
			if sp.Item.Program.Key != "" {
				rp.Agent = sp.Item.Program.Key
			} else if len(sp.Item.Argv) > 0 {
				rp.Agent = sp.Item.Argv[0]
			}
			if i == 0 && includeTaskPlaceholder {
				rp.Task = "{{task}}"
			}
		}
		if i > 0 {
			rp.Split = "vertical"
			rp.Target = i - 1
			// Split the trailing pane so the kept pane gets 1/(n-i+1) of the remaining width,
			// yielding equal-width columns across all n panes (for n<=6, ratio >= 0.17).
			rem := n - i + 1
			if rem > 1 {
				rp.Ratio = float64(int(100.0/float64(rem)+0.5)) / 100.0
			}
		}
		rPanes = append(rPanes, rp)
	}
	tabName := recName
	if tabName == "squad" && len(panes) > 0 {
		names := make([]string, 0, len(panes))
		for _, sp := range panes {
			if n := strings.TrimSpace(sp.Item.Name); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			tabName = strings.Join(names, "+")
			if runes := []rune(tabName); len(runes) > 26 {
				tabName = string(runes[:25]) + "…"
			}
		}
	}
	return config.RecipeConfig{
		Name: recName,
		Tabs: []config.RecipeTabConfig{{
			Name:  tabName,
			Panes: rPanes,
		}},
	}
}

func (a *App) launchSquadTab(ctx context.Context, panes []state.SquadPaneSpec, task string) {
	if len(panes) == 0 {
		return
	}
	if len(panes) == 1 {
		a.launchItem(ctx, panes[0].Item, "tab", panes[0].Model, task)
		return
	}
	rec := buildSquadRecipe("squad", panes, false)
	if err := a.LaunchRecipeWithTask(ctx, rec, "", "", task, true); err != nil {
		a.reportRuntimeError("launcher", "Squad launch failed: "+err.Error(), err, 4*time.Second)
		return
	}
	a.state.SetToast(fmt.Sprintf("Launched Squad tab (%d panes)", len(panes)), false, 2500*time.Millisecond)
}

// launchTemplateAsync runs a herdr-core template launch off the TUI event loop so
// template + task readiness waits (up to 60s in hc) never freeze the UI.
func (a *App) launchTemplateAsync(ctx context.Context, tplName, target, taskPrompt string) {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	task := strings.TrimSpace(taskPrompt)
	argv := []string{tplName}
	if task != "" {
		argv = append(argv, task)
	}

	ws, curTab, curPane := a.state.FocusedPane()
	wsID := ""
	targetTabID := ""
	machine := ""
	cwd := a.opts.InitialCwd
	spaceID := ""
	sourceTabID := ""
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	isSplit := target == "split-v" || target == "split-h"
	splitDir := layout.SplitVertical
	if target == "split-h" {
		splitDir = layout.SplitHorizontal
	}

	if ws != nil {
		wsID = ws.ID
		machine = ws.Machine
		cwd = ws.Cwd
		if ws.SourceSpaceID == "" {
			ws.SourceSpaceID = a.state.NewSharedSpaceID(machine)
		}
		spaceID = ws.SourceSpaceID
		if isSplit && curTab != nil {
			targetTabID = curTab.ID
			if curTab.SourceTabID == "" {
				curTab.SourceTabID = a.state.NewSharedTabID(machine)
			}
			sourceTabID = curTab.SourceTabID
			if curPane != nil && curPane.LastKnownCwd != "" {
				cwd = curPane.LastKnownCwd
			}
			for _, pr := range a.geom.Panes {
				if pr.IsFocused && !state.IsDockPaneID(pr.ID) {
					if splitDir == layout.SplitVertical {
						cols = maxInt(10, pr.Inner.W/2)
						rows = maxInt(4, pr.Inner.H)
					} else {
						cols = maxInt(10, pr.Inner.W)
						rows = maxInt(4, pr.Inner.H/2)
					}
					break
				}
			}
		} else {
			sourceTabID = a.state.NewSharedTabID(machine)
		}
	} else {
		spaceID = a.state.NewSharedSpaceID("")
		sourceTabID = a.state.NewSharedTabID("")
	}

	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	labels := map[string]string{"herdr.seen": "0"}
	if localSp := state.LocalLabelID(spaceID, machine); localSp != "" {
		labels["herdr.space"] = localSp
	}
	if localTb := state.LocalLabelID(sourceTabID, machine); localTb != "" {
		labels["herdr.tab"] = localTb
	}
	params := hc.RunParams{
		Argv:   argv,
		Cwd:    cwd,
		On:     machine,
		Keep:   a.cfg.KeepTerminals,
		Labels: labels,
		Size:   &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
	}
	if disp := a.currentDisplayFacts(); !displayEmpty(disp) {
		params.Display = &disp
	}

	if task != "" {
		a.state.SetToast(fmt.Sprintf("Launching %s with task…", tplName), false, 3*time.Second)
	} else {
		a.state.SetToast(fmt.Sprintf("Launching %s…", tplName), false, 2*time.Second)
	}

	parentCtx := a.bgCtx()
	go func() {
		rctx, cancel := context.WithTimeout(parentCtx, 75*time.Second)
		defer cancel()
		t, err := c.RunTerminal(rctx, params)
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("launcher", fmt.Sprintf("Launch %s failed: %s", tplName, err.Error()), err, 4*time.Second)
				a.markDirty()
				return
			}
			a.state.Terminals[t.Address] = &t

			wsIdx := -1
			for i, w := range a.state.Workspaces {
				if w != nil && w.ID == wsID {
					wsIdx = i
					break
				}
			}
			if wsIdx < 0 && len(a.state.Workspaces) > 0 {
				if cur := a.state.CurrentWorkspace(); cur != nil && cur.Machine == machine {
					wsIdx = a.state.ActiveWorkspace
				}
			}

			if wsIdx < 0 {
				name := filepath.Base(cwd)
				if name == "" || name == "." || name == "/" {
					name = "workspace"
				}
				nws, ntab, _ := a.state.AddWorkspace(name, cwd, machine, t.Address)
				if nws != nil {
					nws.SourceSpaceID = spaceID
				}
				if ntab != nil {
					ntab.SourceTabID = sourceTabID
				}
			} else if isSplit && wsIdx == a.state.ActiveWorkspace &&
				a.state.Workspaces[wsIdx].CurrentTab() != nil &&
				a.state.Workspaces[wsIdx].CurrentTab().ID == targetTabID {
				a.state.SplitFocusedPane(splitDir, t.Address)
			} else {
				focus := wsIdx == a.state.ActiveWorkspace
				ntab, _ := a.state.AddTabWithFocus(wsIdx, "", t.Address, focus)
				if ntab != nil {
					ntab.SourceTabID = sourceTabID
				}
			}

			a.recomputeAndSync(a.bgCtx())
			a.syncWhereLabels()
			a.handleFirstMessageOutcome(&t, tplName, task)
			a.markDirty()
		})
	}()
}

// --- Launcher Modal State Machine & Input Handlers ---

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
	m.LauncherMode = state.LauncherModel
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
	m.LauncherMode = state.LauncherFilter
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
		m.LauncherMode = state.LauncherTask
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
		m.LauncherMode = state.LauncherTask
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
				a.reportRuntimeError("launcher", "Squad launch failed: "+err.Error(), err, 4*time.Second)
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

func (a *App) handleLauncherPaste(m *state.ModalState, clean string) {
	switch m.LauncherMode {
	case state.LauncherTask:
		m.TaskPrompt += clean
	case state.LauncherModel:
		m.ModelInput += clean
	default:
		m.Query += clean
		m.LauncherItems = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), m.Query)
		m.Selected = 0
		m.Scroll = 0
	}
}

func (a *App) handleLauncherModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	items := m.LauncherItems
	if len(items) == 0 && m.Query == "" {
		items = a.state.BuildLauncherItems(a.installedAgentsForCurrentWorkspace(), "")
		m.LauncherItems = items
	}
	switch m.LauncherMode {
	case state.LauncherModel:
		a.handleLauncherModelKey(m, ev)
	case state.LauncherTask:
		a.handleLauncherTaskKey(ctx, m, ev)
	default:
		a.handleLauncherFilterKey(ctx, m, items, ev)
	}
}

func (a *App) handleLauncherModelKey(m *state.ModalState, ev *tcell.EventKey) {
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
		m.LauncherMode = state.LauncherFilter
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
}

func (a *App) handleLauncherTaskKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		m.TaskPrompt = ""
		m.TaskPromptTarget = ""
		m.LauncherMode = state.LauncherFilter
	case tcell.KeyTab, tcell.KeyBacktab, tcell.KeyCtrlK:
		m.LauncherMode = state.LauncherFilter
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
}

func (a *App) handleLauncherFilterKey(ctx context.Context, m *state.ModalState, items []state.LauncherItem, ev *tcell.EventKey) {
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
