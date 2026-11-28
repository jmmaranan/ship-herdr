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
	if err := recipe.Validate(); err != nil {
		return err
	}
	norm := recipe.Normalize()
	if err := norm.Validate(); err != nil {
		return err
	}
	if a.currentClient() == nil {
		return errors.New("not connected to herdr-core")
	}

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
		p0Spec := tabSpec.Panes[0]
		p0Cwd, p0Argv, p0Line := resolveRecipePaneCommand(p0Spec, baseCwd, machine)

		tabID := a.state.NewSharedTabID(machine)
		if !here && ti == 0 {
			spaceID = a.state.NewSharedSpaceID(machine)
		}

		term0, err := a.spawnTerminalFor(ctx, p0Cwd, machine, spaceID, tabID, p0Argv, p0Line, cols, rows)
		if err != nil {
			return fmt.Errorf("recipe %q tab %d pane 1: %w", norm.Name, ti+1, err)
		}

		var (
			tab       *state.Tab
			pane0     *state.Pane
			curTabIdx int
		)
		if !here && ti == 0 {
			wsName := norm.Name
			var ws *state.Workspace
			ws, tab, pane0 = a.state.AddWorkspaceWithFocus(wsName, baseCwd, machine, term0.Address, true)
			if ws != nil {
				ws.SourceSpaceID = spaceID
			}
			if tab != nil {
				tab.SourceTabID = tabID
				if tabSpec.Name != "" {
					tab.Name = tabSpec.Name
					tab.CustomName = true
				}
			}
			wsIdx = a.state.ActiveWorkspace
			curTabIdx = 0
		} else {
			focusTab := firstTabIdx < 0
			tab, pane0 = a.state.AddTabWithFocus(wsIdx, tabSpec.Name, term0.Address, focusTab)
			if tab != nil {
				tab.SourceTabID = tabID
			}
			if wsIdx >= 0 && wsIdx < len(a.state.Workspaces) {
				curTabIdx = len(a.state.Workspaces[wsIdx].Tabs) - 1
			}
		}

		if pane0 == nil || tab == nil {
			return fmt.Errorf("recipe %q tab %d: failed to create tab/pane", norm.Name, ti+1)
		}
		pane0.LastKnownCwd = p0Cwd
		if p0Spec.Name != "" {
			pane0.CustomName = p0Spec.Name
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

			dir := layout.SplitVertical
			if pSpec.Split == "horizontal" {
				dir = layout.SplitHorizontal
			}
			pCwd, pArgv, pLine := resolveRecipePaneCommand(pSpec, baseCwd, machine)
			termN, err := a.spawnTerminalFor(ctx, pCwd, machine, spaceID, tab.SourceTabID, pArgv, pLine, cols, rows)
			if err != nil {
				return fmt.Errorf("recipe %q tab %d pane %d: %w", norm.Name, ti+1, pi+1, err)
			}

			newPane := a.state.SplitPaneWithFocus(wsIdx, curTabIdx, targetPaneID, dir, termN.Address, false)
			if newPane == nil {
				return fmt.Errorf("recipe %q tab %d pane %d: split failed", norm.Name, ti+1, pi+1)
			}
			newPane.LastKnownCwd = pCwd
			if pSpec.Name != "" {
				newPane.CustomName = pSpec.Name
			}
			if pSpec.Ratio >= 0.10 && pSpec.Ratio <= 0.90 && tab.Layout != nil {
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
	if err := config.Save(a.opts.ConfigPath, a.cfg); err != nil {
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
	cwd := strings.TrimSpace(pane.LastKnownCwd)
	if term := a.state.Terminals[pane.TerminalAddr]; term != nil {
		if ec := strings.TrimSpace(term.EffectiveCwd()); ec != "" {
			cwd = ec
		}
		prog := programs.Resolve(term)
		if prog.IsAgent && isStartableAgentKey(prog.Key) {
			cfg.Agent = prog.Key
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

func resolveRecipePaneCommand(p config.RecipePaneConfig, baseCwd, machine string) (cwd string, argv []string, line string) {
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
		argv = programs.WrapAgentArgv(agentArgv, strings.TrimSpace(p.Command), machine)
		return cwd, argv, ""
	}
	if cmd := strings.TrimSpace(p.Command); cmd != "" {
		return cwd, nil, cmd
	}
	return cwd, nil, ""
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
