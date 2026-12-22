package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// LaunchRecipe executes a workspace layout recipe by spawning terminals via herdr-core
// and constructing the requested workspace (or appending tabs to the active workspace when here==true),
// tabs, BSP splits, ratios, pane names, and agent/command invocations.
func (a *App) LaunchRecipe(ctx context.Context, recipe config.RecipeConfig, overrideCwd, overrideMachine string, here bool) error {
	return a.LaunchRecipeWithTask(ctx, recipe, overrideCwd, overrideMachine, "", here)
}

// preflightRecipe validates and normalizes a recipe and checks that any requested
// task prompt and per-pane model flags can be honored before spawning terminals.
func preflightRecipe(recipe config.RecipeConfig, task string) (config.RecipeConfig, error) {
	if err := recipe.Validate(); err != nil {
		return config.RecipeConfig{}, err
	}
	norm := recipe.Normalize()
	if err := norm.Validate(); err != nil {
		return config.RecipeConfig{}, err
	}
	if strings.TrimSpace(task) != "" && !recipeCanConsumeTask(norm) {
		return config.RecipeConfig{}, fmt.Errorf("recipe %q has no agent pane accepting --task (add {{task}} or an agent pane without a static task)", norm.Name)
	}
	if err := validateRecipePaneModels(norm); err != nil {
		return config.RecipeConfig{}, err
	}
	return norm, nil
}

// LaunchRecipeWithTask executes a workspace layout recipe with an optional task prompt substituted
// into `{{task}}` placeholders (or passed to the first agent pane when no pane uses `{{task}}`).
func (a *App) LaunchRecipeWithTask(ctx context.Context, recipe config.RecipeConfig, overrideCwd, overrideMachine, task string, here bool) error {
	norm, err := preflightRecipe(recipe, task)
	if err != nil {
		return err
	}
	if a.currentClient() == nil {
		return errors.New("not connected to herdr-core")
	}

	globalTask := strings.TrimSpace(task)
	hasExplicitPlaceholder := recipeHasTaskPlaceholder(norm)
	defaultTaskApplied := false

	activeWS := a.state.CurrentWorkspace()
	if here && activeWS == nil {
		here = false
	}

	machine := strings.TrimSpace(overrideMachine)
	if machine == "" {
		machine = norm.Machine
	}
	if machine == "" && here && activeWS != nil {
		machine = activeWS.Machine
	}

	baseCwd := strings.TrimSpace(overrideCwd)
	if baseCwd == "" {
		baseCwd = norm.Cwd
	}
	if baseCwd == "" && activeWS != nil && activeWS.Machine == machine {
		baseCwd = activeWS.Cwd
	}
	if baseCwd == "" && machine == "" {
		baseCwd = a.opts.InitialCwd
	}
	baseCwd = expandLocalTilde(baseCwd, machine)

	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)

	wsIdx := -1
	spaceID := ""
	if here && activeWS != nil {
		wsIdx = a.state.ActiveWorkspace
		spaceID = activeWS.SourceSpaceID
		if spaceID == "" {
			spaceID = a.state.NewSharedSpaceID(machine)
			activeWS.SourceSpaceID = spaceID
		}
	}

	firstTabIdx := -1
	var firstPaneID layout.PaneID

	for ti, tabSpec := range norm.Tabs {
		if len(tabSpec.Panes) == 0 {
			continue
		}
		tabName := expandRecipeLabel(tabSpec.Name, globalTask, 28)
		p0Spec := tabSpec.Panes[0]
		tabID := a.state.NewSharedTabID(machine)
		if !here && ti == 0 {
			spaceID = a.state.NewSharedSpaceID(machine)
		}

		var (
			tab       *state.Tab
			pane0     *state.Pane
			curTabIdx int
			p0Cwd     string
		)
		if p0Spec.Widget != "" {
			wk, ok := state.ParseWidgetKind(p0Spec.Widget)
			if !ok {
				return fmt.Errorf("recipe %q tab %d pane 1: invalid widget %q", norm.Name, ti+1, p0Spec.Widget)
			}
			p0Cwd = strings.TrimSpace(p0Spec.Cwd)
			if p0Cwd == "" {
				p0Cwd = baseCwd
			}
			if !here && ti == 0 {
				var ws *state.Workspace
				ws, tab, pane0 = a.state.AddWorkspaceWithFocus(norm.Name, baseCwd, machine, "", true)
				if ws != nil {
					ws.SourceSpaceID = spaceID
				}
				if pane0 != nil {
					pane0.Kind = state.PaneWidget
					pane0.Widget = wk
					pane0.TerminalAddr = ""
				}
				if tab != nil {
					tab.SourceTabID = tabID
					if tabName != "" {
						tab.Name = tabName
						tab.CustomName = true
					}
				}
				wsIdx = a.state.ActiveWorkspace
				curTabIdx = 0
			} else {
				focusTab := firstTabIdx < 0
				tab, pane0 = a.state.AddWidgetTabWithFocus(wsIdx, tabName, wk, focusTab)
				if tab != nil {
					tab.SourceTabID = tabID
				}
				if wsIdx >= 0 && wsIdx < len(a.state.Workspaces) {
					curTabIdx = len(a.state.Workspaces[wsIdx].Tabs) - 1
				}
			}
		} else {
			allowDefault0 := globalTask != "" && !hasExplicitPlaceholder && !defaultTaskApplied
			var p0Argv []string
			var p0Line string
			var usedDefault0 bool
			p0Cwd, p0Argv, p0Line, usedDefault0 = resolveRecipePaneCommandWithTask(p0Spec, baseCwd, machine, globalTask, allowDefault0)
			if usedDefault0 {
				defaultTaskApplied = true
			}

			term0, err := a.spawnTerminalFor(ctx, p0Cwd, machine, spaceID, tabID, p0Argv, p0Line, cols, rows)
			if err != nil {
				return fmt.Errorf("recipe %q tab %d pane 1: %w", norm.Name, ti+1, err)
			}

			if !here && ti == 0 {
				wsName := norm.Name
				var ws *state.Workspace
				ws, tab, pane0 = a.state.AddWorkspaceWithFocus(wsName, baseCwd, machine, term0.Address, true)
				if ws != nil {
					ws.SourceSpaceID = spaceID
				}
				if tab != nil {
					tab.SourceTabID = tabID
					if tabName != "" {
						tab.Name = tabName
						tab.CustomName = true
					}
				}
				wsIdx = a.state.ActiveWorkspace
				curTabIdx = 0
			} else {
				focusTab := firstTabIdx < 0
				tab, pane0 = a.state.AddTabWithFocus(wsIdx, tabName, term0.Address, focusTab)
				if tab != nil {
					tab.SourceTabID = tabID
				}
				if wsIdx >= 0 && wsIdx < len(a.state.Workspaces) {
					curTabIdx = len(a.state.Workspaces[wsIdx].Tabs) - 1
				}
			}
		}

		if pane0 == nil || tab == nil {
			return fmt.Errorf("recipe %q tab %d: failed to create tab/pane", norm.Name, ti+1)
		}
		pane0.LastKnownCwd = p0Cwd
		if pn := expandRecipeLabel(p0Spec.Name, globalTask, 28); pn != "" {
			pane0.CustomName = pn
		}
		if firstTabIdx < 0 {
			firstTabIdx = curTabIdx
			firstPaneID = pane0.ID
		}

		paneIDs := []layout.PaneID{pane0.ID}
		for pi := 1; pi < len(tabSpec.Panes); pi++ {
			pSpec := tabSpec.Panes[pi]
			targetIdx := pSpec.Target
			if targetIdx < 0 || targetIdx >= len(paneIDs) {
				targetIdx = len(paneIDs) - 1
			}
			targetPaneID := paneIDs[targetIdx]

			isStack := pSpec.Split == "stack"
			dir := layout.SplitVertical
			if pSpec.Split == "horizontal" {
				dir = layout.SplitHorizontal
			}
			var newPane *state.Pane
			var pCwd string
			if pSpec.Widget != "" {
				wk, ok := state.ParseWidgetKind(pSpec.Widget)
				if !ok {
					return fmt.Errorf("recipe %q tab %d pane %d: invalid widget %q", norm.Name, ti+1, pi+1, pSpec.Widget)
				}
				pCwd = strings.TrimSpace(pSpec.Cwd)
				if pCwd == "" {
					pCwd = baseCwd
				}
				if isStack {
					newPane = a.state.StackNewWidgetWithFocus(wsIdx, curTabIdx, targetPaneID, wk, false)
				} else {
					newPane = a.state.SplitWidgetPaneWithFocus(wsIdx, curTabIdx, targetPaneID, dir, wk, false)
				}
			} else {
				allowDefaultN := globalTask != "" && !hasExplicitPlaceholder && !defaultTaskApplied
				var pArgv []string
				var pLine string
				var usedDefaultN bool
				pCwd, pArgv, pLine, usedDefaultN = resolveRecipePaneCommandWithTask(pSpec, baseCwd, machine, globalTask, allowDefaultN)
				if usedDefaultN {
					defaultTaskApplied = true
				}
				termN, err := a.spawnTerminalFor(ctx, pCwd, machine, spaceID, tab.SourceTabID, pArgv, pLine, cols, rows)
				if err != nil {
					return fmt.Errorf("recipe %q tab %d pane %d: %w", norm.Name, ti+1, pi+1, err)
				}
				if isStack {
					newPane = a.state.StackNewPaneWithFocus(wsIdx, curTabIdx, targetPaneID, termN.Address, false)
				} else {
					newPane = a.state.SplitPaneWithFocus(wsIdx, curTabIdx, targetPaneID, dir, termN.Address, false)
				}
			}
			if newPane == nil {
				return fmt.Errorf("recipe %q tab %d pane %d: split failed", norm.Name, ti+1, pi+1)
			}
			newPane.LastKnownCwd = pCwd
			if pn := expandRecipeLabel(pSpec.Name, globalTask, 28); pn != "" {
				newPane.CustomName = pn
			}
			if !isStack && pSpec.Ratio >= 0.10 && pSpec.Ratio <= 0.90 && tab.Layout != nil {
				setSplitRatioForPair(tab.Layout.Root, targetPaneID, newPane.ID, pSpec.Ratio)
			}
			paneIDs = append(paneIDs, newPane.ID)
		}
	}

	if wsIdx >= 0 && wsIdx < len(a.state.Workspaces) {
		a.state.SwitchWorkspace(wsIdx)
		if firstTabIdx >= 0 && firstTabIdx < len(a.state.Workspaces[wsIdx].Tabs) {
			a.state.SwitchTab(firstTabIdx)
			if tab := a.state.Workspaces[wsIdx].Tabs[firstTabIdx]; tab != nil && tab.Layout != nil && firstPaneID != 0 {
				tab.Layout.SetFocus(firstPaneID)
			}
		}
	}
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
	a.maybeRefreshActiveGitContext(true)
	return nil
}

// CaptureWorkspaceRecipe captures the current active workspace's tabs, BSP splits,
// split ratios, pane names, commands/agents, and working directories into a RecipeConfig
// and persists it to config.toml.
func (a *App) CaptureWorkspaceRecipe(name, desc string) (config.RecipeConfig, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return config.RecipeConfig{}, errors.New("recipe name must not be empty")
	}
	ws := a.state.CurrentWorkspace()
	if ws == nil || len(ws.Tabs) == 0 {
		return config.RecipeConfig{}, errors.New("no active workspace to capture")
	}

	recipe := config.RecipeConfig{
		Name:        trimmedName,
		Description: strings.TrimSpace(desc),
		Cwd:         ws.Cwd,
		Machine:     ws.Machine,
		Tabs:        make([]config.RecipeTabConfig, 0, len(ws.Tabs)),
	}

	for _, tab := range ws.Tabs {
		if tab == nil || tab.Layout == nil || tab.Layout.Root == nil {
			continue
		}
		panes := a.captureTabPanes(ws, tab)
		if len(panes) == 0 {
			continue
		}
		tabName := tab.Name
		if !tab.CustomName && tabName == "" {
			tabName = a.state.TabDisplayName(tab)
		}
		recipe.Tabs = append(recipe.Tabs, config.RecipeTabConfig{
			Name:  tabName,
			Panes: panes,
		})
	}
	if len(recipe.Tabs) == 0 {
		return config.RecipeConfig{}, errors.New("active workspace has no panes to capture")
	}

	if err := a.cfg.UpsertRecipe(recipe); err != nil {
		return config.RecipeConfig{}, err
	}
	saved, _ := a.cfg.FindRecipe(trimmedName)
	if err := a.saveConfig(); err != nil {
		return saved, fmt.Errorf("save config.toml: %w", err)
	}
	return saved, nil
}

func (a *App) captureTabPanes(ws *state.Workspace, tab *state.Tab) []config.RecipePaneConfig {
	root := tab.Layout.Root
	if root == nil {
		return nil
	}
	firstLeaf := leftmostLeaf(root)
	if firstLeaf == 0 {
		return nil
	}

	panes := []config.RecipePaneConfig{a.capturePaneConfig(ws, tab, firstLeaf)}
	var walk func(n *layout.Node, firstIdx int)
	walk = func(n *layout.Node, firstIdx int) {
		if n == nil || n.IsLeaf() {
			return
		}
		secLeaf := leftmostLeaf(n.Second)
		if secLeaf == 0 {
			return
		}
		pCfg := a.capturePaneConfig(ws, tab, secLeaf)
		if n.Dir == layout.SplitHorizontal {
			pCfg.Split = "horizontal"
		} else {
			pCfg.Split = "vertical"
		}
		if n.Ratio >= 0.10 && n.Ratio <= 0.90 {
			rounded := math.Round(n.Ratio*100) / 100
			if math.Abs(rounded-0.50) >= 0.01 {
				pCfg.Ratio = rounded
			}
		}
		pCfg.Target = firstIdx
		secIdx := len(panes)
		panes = append(panes, pCfg)

		walk(n.First, firstIdx)
		walk(n.Second, secIdx)
	}
	walk(root, 0)
	return panes
}

func (a *App) capturePaneConfig(ws *state.Workspace, tab *state.Tab, pid layout.PaneID) config.RecipePaneConfig {
	pane := tab.Panes[pid]
	if pane == nil {
		return config.RecipePaneConfig{}
	}
	cfg := config.RecipePaneConfig{
		Name: pane.CustomName,
	}
	if pane.IsWidget() {
		cfg.Widget = string(pane.Widget)
		if cwd := strings.TrimSpace(pane.LastKnownCwd); cwd != "" && cwd != ws.Cwd {
			cfg.Cwd = cwd
		}
		return cfg
	}
	cwd := strings.TrimSpace(pane.LastKnownCwd)
	if term := a.state.Terminals[pane.TerminalAddr]; term != nil {
		if ec := strings.TrimSpace(term.EffectiveCwd()); ec != "" {
			cwd = ec
		}
		prog := programs.Resolve(term)
		if prog.IsAgent && isStartableAgentKey(prog.Key) {
			cfg.Agent = prog.Key
			cfg.Model = programs.ExtractModelFromArgv(term.Argv)
		} else if len(term.Argv) > 0 && !isInteractiveShellArgv(term.Argv) {
			cfg.Command = strings.Join(term.Argv, " ")
		}
	}
	if cwd != "" && cwd != ws.Cwd {
		cfg.Cwd = cwd
	}
	return cfg
}

func leftmostLeaf(n *layout.Node) layout.PaneID {
	for n != nil && !n.IsLeaf() {
		n = n.First
	}
	if n == nil {
		return 0
	}
	return n.Pane
}

func setSplitRatioForPair(n *layout.Node, firstPane, secondPane layout.PaneID, ratio float64) bool {
	if n == nil || n.IsLeaf() {
		return false
	}
	if n.First != nil && n.Second != nil && n.First.IsLeaf() && n.Second.IsLeaf() &&
		n.First.Pane == firstPane && n.Second.Pane == secondPane {
		n.Ratio = ratio
		return true
	}
	return setSplitRatioForPair(n.First, firstPane, secondPane, ratio) ||
		setSplitRatioForPair(n.Second, firstPane, secondPane, ratio)
}

func recipeHasTaskPlaceholder(r config.RecipeConfig) bool {
	for _, tab := range r.Tabs {
		for _, p := range tab.Panes {
			if strings.TrimSpace(p.Agent) != "" && (strings.Contains(p.Task, "{{task}}") || strings.Contains(p.Command, "{{task}}")) {
				return true
			}
		}
	}
	return false
}

func expandRecipeTaskText(tmpl, globalTask string) string {
	t := strings.TrimSpace(tmpl)
	if t == "" {
		return ""
	}
	if !strings.Contains(t, "{{task}}") {
		return t
	}
	if globalTask == "" {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(t, "{{task}}", globalTask))
}

func expandRecipeLabel(tmpl, globalTask string, maxRunes int) string {
	s := strings.TrimSpace(tmpl)
	if s == "" || !strings.Contains(s, "{{task}}") {
		return s
	}
	s = strings.TrimSpace(strings.ReplaceAll(s, "{{task}}", globalTask))
	runes := []rune(s)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return s
}

func recipeCanConsumeTask(r config.RecipeConfig) bool {
	if recipeHasTaskPlaceholder(r) {
		return true
	}
	for _, tab := range r.Tabs {
		for _, p := range tab.Panes {
			if strings.TrimSpace(p.Agent) != "" && strings.TrimSpace(p.Task) == "" && strings.TrimSpace(p.Command) == "" {
				return true
			}
		}
	}
	return false
}

func validateRecipePaneModels(r config.RecipeConfig) error {
	for ti, tab := range r.Tabs {
		for pi, p := range tab.Panes {
			if strings.TrimSpace(p.Model) == "" {
				continue
			}
			if strings.TrimSpace(p.Agent) == "" {
				return fmt.Errorf("recipe %q tab %d pane %d sets model %q without an agent", r.Name, ti+1, pi+1, p.Model)
			}
			agentArgv := resolveAgentArgv(p.Agent)
			if !programs.SupportsModelFlag(agentArgv) {
				return fmt.Errorf("recipe %q tab %d pane %d: agent %q has no known --model flag", r.Name, ti+1, pi+1, p.Agent)
			}
		}
	}
	return nil
}

func resolveRecipePaneCommand(p config.RecipePaneConfig, baseCwd, machine string) (cwd string, argv []string, line string) {
	cwd, argv, line, _ = resolveRecipePaneCommandWithTask(p, baseCwd, machine, "", false)
	return cwd, argv, line
}

func resolveRecipePaneCommandWithTask(p config.RecipePaneConfig, baseCwd, machine, globalTask string, allowDefaultTask bool) (cwd string, argv []string, line string, usedDefaultTask bool) {
	cwd = strings.TrimSpace(p.Cwd)
	if cwd == "" {
		cwd = baseCwd
	} else {
		cwd = expandLocalTilde(cwd, machine)
		if machine == "" {
			if !filepath.IsAbs(cwd) && baseCwd != "" {
				cwd = filepath.Join(baseCwd, cwd)
			}
		} else if !strings.HasPrefix(cwd, "/") && !strings.HasPrefix(cwd, "~/") && baseCwd != "" {
			cwd = path.Join(baseCwd, cwd)
		}
	}

	if agent := strings.TrimSpace(p.Agent); agent != "" {
		agentArgv := resolveAgentArgv(agent)
		paneTask := expandRecipeTaskText(p.Task, globalTask)
		if paneTask == "" && strings.TrimSpace(p.Command) != "" {
			paneTask = expandRecipeTaskText(p.Command, globalTask)
		}
		if paneTask == "" && allowDefaultTask && strings.TrimSpace(globalTask) != "" {
			paneTask = strings.TrimSpace(globalTask)
			usedDefaultTask = true
		}
		argv = programs.WrapAgentArgvWithOptions(agentArgv, p.Model, p.Args, paneTask, machine)
		return cwd, argv, "", usedDefaultTask
	}
	if cmd := strings.TrimSpace(p.Command); cmd != "" {
		return cwd, nil, cmd, false
	}
	return cwd, nil, "", false
}

func resolveAgentArgv(agent string) []string {
	q := strings.ToLower(strings.TrimSpace(agent))
	for _, ag := range programs.StartableAgents() {
		if len(ag.Run) == 0 {
			continue
		}
		if strings.EqualFold(ag.Key, q) || strings.EqualFold(ag.Run[0], q) {
			return append([]string(nil), ag.Run...)
		}
	}
	return strings.Fields(agent)
}

func isStartableAgentKey(key string) bool {
	if key == "" {
		return false
	}
	for _, ag := range programs.StartableAgents() {
		if strings.EqualFold(ag.Key, key) {
			return true
		}
	}
	return false
}

func isInteractiveShellArgv(argv []string) bool {
	if len(argv) == 0 {
		return true
	}
	if len(argv) > 2 {
		return false
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	base = strings.TrimPrefix(base, "-")
	switch base {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "nu", "nushell", "tcsh", "csh", "pwsh":
		if len(argv) == 1 {
			return true
		}
		// Login/interactive shell flag such as `-l` or `-i` with no `-c` command.
		return argv[1] == "-l" || argv[1] == "-i" || argv[1] == "--login"
	default:
		return false
	}
}

func expandLocalTilde(p, machine string) string {
	if machine != "" || !strings.HasPrefix(p, "~/") {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, p[2:])
	}
	return p
}
