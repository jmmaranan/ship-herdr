package app

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func (a *App) worktreeExecutor(machine string) workspace.Executor {
	return a.gitSummaryExecutor(machine)
}

func (a *App) worktreeTrustedHooksPath() string {
	return config.DefaultTrustedHooksPath()
}

// runOnUILoop runs fn on the main TUI event loop when running live (a.postWake != nil),
// or inline in headless unit tests where no UI loop is active.
func (a *App) runOnUILoop(appCtx, reqCtx context.Context, fn func()) bool {
	if a.postWake == nil {
		if a.quit {
			return false
		}
		fn()
		return true
	}
	done := make(chan struct{})
	aborted := false
	a.post(func() {
		defer close(done)
		if a.quit {
			aborted = true
			return
		}
		fn()
		a.markDirty()
	})
	select {
	case <-done:
		return !aborted
	case <-reqCtx.Done():
		return false
	case <-appCtx.Done():
		return false
	}
}

func (a *App) handleWorktreeControlRequest(appCtx, reqCtx context.Context, req control.Request) control.Response {
	args := req.Args
	if args == nil {
		args = map[string]any{}
	}
	switch req.Command {
	case "worktree.list":
		return a.ctrlWorktreeListAsync(appCtx, reqCtx, args, req.CallerTerminal)
	case "worktree.new":
		return a.ctrlWorktreeNewAsync(appCtx, reqCtx, args, req.CallerTerminal)
	case "worktree.remove":
		return a.ctrlWorktreeRemoveAsync(appCtx, reqCtx, args, req.CallerTerminal)
	case "worktree.prune":
		return a.ctrlWorktreePruneAsync(appCtx, reqCtx, args, req.CallerTerminal)
	default:
		return control.Response{OK: false, Error: fmt.Sprintf("unknown worktree command %q", req.Command)}
	}
}

func canonicalWorktreePath(machine, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if machine != "" {
		return path.Clean(p)
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

func defaultWorktreeWorkspaceName(repoName, branch string) string {
	repoName = strings.TrimSpace(repoName)
	branch = strings.TrimSpace(branch)
	if repoName != "" && branch != "" {
		return repoName + " · " + branch
	}
	if branch != "" {
		return branch
	}
	if repoName != "" {
		return repoName
	}
	return "worktree"
}

func (a *App) matchWorktreeWorkspaces(wts []workspace.WorktreeInfo, machine string) []state.WorktreeModalItem {
	items := make([]state.WorktreeModalItem, 0, len(wts))
	for _, wt := range wts {
		item := state.WorktreeModalItem{
			Info:         wt,
			WorkspaceIdx: -1,
		}
		canonWT := canonicalWorktreePath(machine, wt.Path)
		for wi, ws := range a.state.Workspaces {
			if ws == nil || ws.Machine != machine {
				continue
			}
			if canonicalWorktreePath(machine, ws.Cwd) == canonWT {
				item.WorkspaceIdx = wi
				item.WorkspaceID = ws.ID
				item.WorkspaceName = ws.Name
				for _, tab := range ws.Tabs {
					if tab == nil {
						continue
					}
					for _, p := range tab.Panes {
						if p == nil {
							continue
						}
						if t := a.state.Terminals[p.TerminalAddr]; t != nil && t.IsLive() {
							item.AgentCount++
						}
					}
				}
				break
			}
		}
		items = append(items, item)
	}
	return items
}

func (a *App) resolveWorktreeTarget(args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) (dir, machine string) {
	dir = strings.TrimSpace(argString(args, "folder"))
	if dir == "" {
		dir = strings.TrimSpace(argString(args, "dir"))
	}
	machine = strings.TrimSpace(argString(args, "machine"))
	if machine == "" {
		machine = strings.TrimSpace(argString(args, "on"))
	}

	if dir == "" || machine == "" {
		var ws *state.Workspace
		if hasCaller && callerLoc.WorkspaceIdx >= 0 && callerLoc.WorkspaceIdx < len(a.state.Workspaces) {
			ws = a.state.Workspaces[callerLoc.WorkspaceIdx]
		} else {
			ws = a.state.CurrentWorkspace()
		}
		if ws != nil {
			if machine == "" {
				machine = ws.Machine
			}
			if dir == "" {
				if hasCaller && callerPane != nil {
					if t := a.state.Terminals[callerPane.TerminalAddr]; t != nil {
						dir = strings.TrimSpace(t.EffectiveCwd())
					}
					if dir == "" {
						dir = strings.TrimSpace(callerPane.LastKnownCwd)
					}
				}
				if dir == "" {
					dir, _ = a.workspaceGitTarget(ws, ws == a.state.CurrentWorkspace())
				}
			}
		}
	}
	if dir == "" && machine == "" {
		dir = a.opts.InitialCwd
	}
	if machine == "" && strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	return dir, machine
}

// Synchronous wrappers kept for handleControlDo fallback and direct unit tests.
func (a *App) ctrlWorktreeList(ctx context.Context, args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) control.Response {
	callerTerm := ""
	if hasCaller && callerPane != nil {
		callerTerm = callerPane.TerminalAddr
	}
	return a.ctrlWorktreeListAsync(ctx, ctx, args, callerTerm)
}

func (a *App) ctrlWorktreeNew(ctx context.Context, args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) control.Response {
	callerTerm := ""
	if hasCaller && callerPane != nil {
		callerTerm = callerPane.TerminalAddr
	}
	return a.ctrlWorktreeNewAsync(ctx, ctx, args, callerTerm)
}

func (a *App) ctrlWorktreeRemove(ctx context.Context, args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) control.Response {
	callerTerm := ""
	if hasCaller && callerPane != nil {
		callerTerm = callerPane.TerminalAddr
	}
	return a.ctrlWorktreeRemoveAsync(ctx, ctx, args, callerTerm)
}

func (a *App) ctrlWorktreePrune(ctx context.Context, args map[string]any, hasCaller bool, callerLoc state.PaneLocation, callerPane *state.Pane) control.Response {
	callerTerm := ""
	if hasCaller && callerPane != nil {
		callerTerm = callerPane.TerminalAddr
	}
	return a.ctrlWorktreePruneAsync(ctx, ctx, args, callerTerm)
}

func (a *App) ctrlWorktreeListAsync(appCtx, reqCtx context.Context, args map[string]any, callerTerm string) control.Response {
	var dir, machine string
	var ex workspace.Executor
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		callerLoc, callerPane, hasCaller := a.state.FindPaneByTerminal(callerTerm)
		dir, machine = a.resolveWorktreeTarget(args, hasCaller, callerLoc, callerPane)
		ex = a.worktreeExecutor(machine)
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}
	if dir == "" {
		return control.Response{OK: false, Error: "worktree.list requires a repository folder"}
	}
	withStatus := argBool(args, "status", true)

	lctx, cancel := context.WithTimeout(reqCtx, 25*time.Second)
	meta, wts, err := workspace.ListWorktrees(lctx, ex, machine, dir, withStatus)
	cancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}

	var matched []state.WorktreeModalItem
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		matched = a.matchWorktreeWorkspaces(wts, machine)
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}

	out := make([]map[string]any, 0, len(matched))
	for _, it := range matched {
		row := map[string]any{
			"path":        it.Info.Path,
			"head_oid":    it.Info.HeadOID,
			"branch":      it.Info.Branch,
			"detached":    it.Info.Detached,
			"bare":        it.Info.Bare,
			"main":        it.Info.Main,
			"locked":      it.Info.Locked,
			"lock_reason": it.Info.LockReason,
			"prunable":    it.Info.Prunable,
			"dirty_count": it.Info.DirtyCount,
			"ahead":       it.Info.Ahead,
			"behind":      it.Info.Behind,
			"agent_count": it.AgentCount,
		}
		if it.WorkspaceIdx >= 0 {
			row["workspace_index"] = it.WorkspaceIdx + 1
			row["workspace_id"] = it.WorkspaceID
			row["workspace_name"] = it.WorkspaceName
		}
		out = append(out, row)
	}
	return control.Response{OK: true, Data: map[string]any{
		"repo":      meta,
		"machine":   machine,
		"worktrees": out,
	}}
}

func (a *App) ctrlWorktreeNewAsync(appCtx, reqCtx context.Context, args map[string]any, callerTerm string) control.Response {
	branch := strings.TrimSpace(argString(args, "branch"))
	if branch == "" {
		return control.Response{OK: false, Error: "worktree.new requires --branch"}
	}

	var dir, machine string
	var ex workspace.Executor
	var globalWT config.WorktreeConfig
	var storePath string
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		callerLoc, callerPane, hasCaller := a.state.FindPaneByTerminal(callerTerm)
		dir, machine = a.resolveWorktreeTarget(args, hasCaller, callerLoc, callerPane)
		ex = a.worktreeExecutor(machine)
		globalWT = a.cfg.Worktree
		storePath = a.worktreeTrustedHooksPath()
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}
	if dir == "" {
		return control.Response{OK: false, Error: "worktree.new requires a repository folder"}
	}

	// All git/SSH/.ship.toml/copy/setup_cmd work runs OFF the UI loop.
	ictx, icancel := context.WithTimeout(reqCtx, 10*time.Second)
	meta, _, err := workspace.InspectWorktreeRepo(ictx, ex, machine, dir)
	icancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}

	pctx, pcancel := context.WithTimeout(reqCtx, 5*time.Second)
	projCfg, _, projErr := workspace.LoadRepoShipConfig(pctx, ex, machine, meta.MainRoot)
	pcancel()

	override := config.WorktreeConfig{
		Layout:     strings.TrimSpace(argString(args, "layout")),
		BaseBranch: strings.TrimSpace(argString(args, "base")),
		CopyFiles:  argStringSlice(args, "copy"),
		Recipe:     strings.TrimSpace(argString(args, "recipe")),
	}
	if override.Layout != "" {
		if _, ok := config.NormalizeWorktreeLayout(override.Layout); !ok {
			return control.Response{OK: false, Error: fmt.Sprintf("invalid --layout %q (want sibling|dedicated)", override.Layout)}
		}
	}

	merged := config.MergeWorktreeConfig(globalWT, projCfg.Worktree, override)
	var extraWarnings []string
	if projErr != nil {
		extraWarnings = append(extraWarnings, projErr.Error())
	}
	if merged.InvalidProjectLayout != "" {
		extraWarnings = append(extraWarnings, fmt.Sprintf("invalid .ship.toml worktree.layout %q; falling back to XDG dedicated path", merged.InvalidProjectLayout))
	}

	noSetup := argBool(args, "no_setup", false)
	trustHooks := argBool(args, "trust_hooks", false)
	expectedSetup := strings.TrimSpace(argString(args, "expected_setup_cmd"))
	setupCmd := merged.Config.SetupCmd
	setupSkippedUntrusted := false
	if noSetup {
		setupCmd = ""
	} else if merged.SetupFromProject && setupCmd != "" {
		repoKey := config.HookRepoKey(machine, canonicalWorktreePath(machine, meta.MainRoot))
		if trustHooks {
			// Guard against TOCTOU if the TUI confirm modal passed the exact command shown to the user.
			if expectedSetup != "" && setupCmd != expectedSetup {
				return control.Response{OK: false, Error: ".ship.toml setup_cmd changed since confirmation; aborted"}
			}
			if terr := config.TrustWorktreeHook(storePath, repoKey, setupCmd); terr != nil {
				extraWarnings = append(extraWarnings, "could not persist trusted hook: "+terr.Error())
			}
		} else if !config.IsWorktreeHookTrusted(storePath, repoKey, setupCmd) {
			setupCmd = ""
			setupSkippedUntrusted = true
			extraWarnings = append(extraWarnings, "skipped untrusted .ship.toml setup_cmd (re-run with --trust-hooks or approve in TUI)")
		}
	}

	timeout := 20 * time.Second
	if setupCmd != "" {
		timeout = 75 * time.Second
	}
	cctx, ccancel := context.WithTimeout(reqCtx, timeout)
	wtRes, err := workspace.CreateWorktree(cctx, ex, workspace.CreateWorktreeParams{
		Dir:                meta.MainRoot,
		Machine:            machine,
		Branch:             branch,
		Base:               merged.Config.BaseBranch,
		Layout:             merged.Config.Layout,
		BaseDir:            merged.Config.BaseDir,
		BaseDirFromProject: merged.BaseDirFromProject,
		ExplicitPath:       strings.TrimSpace(argString(args, "path")),
		CopyFiles:          merged.Config.CopyFiles,
		SetupCmd:           setupCmd,
	})
	ccancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}
	wtRes.Warnings = append(extraWarnings, wtRes.Warnings...)

	wsName := strings.TrimSpace(argString(args, "name"))
	if wsName == "" {
		wsName = defaultWorktreeWorkspaceName(wtRes.Repo.RepoName, wtRes.Branch)
	}
	focus := argBool(args, "focus", true)

	// Open the workspace on the UI loop.
	var resp control.Response
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		var ws *state.Workspace
		var tab *state.Tab
		var pane *state.Pane
		if recName := merged.Config.Recipe; recName != "" {
			rec, ok := a.cfg.FindRecipe(recName)
			if !ok {
				if freshCfg, _, _ := config.Load(a.opts.ConfigPath); len(freshCfg.Recipes) > 0 {
					a.cfg.Recipes = freshCfg.Recipes
					rec, ok = a.cfg.FindRecipe(recName)
				}
			}
			if !ok {
				resp = control.Response{OK: false, Error: fmt.Sprintf("worktree created at %s, but recipe %q not found", wtRes.Path, recName)}
				return
			}
			prevActive := a.state.ActiveWorkspace
			if lerr := a.LaunchRecipe(appCtx, rec, wtRes.Path, machine, false); lerr != nil {
				resp = control.Response{OK: false, Error: fmt.Sprintf("worktree created at %s, but recipe launch failed: %v", wtRes.Path, lerr)}
				return
			}
			if len(a.state.Workspaces) > 0 {
				ws = a.state.Workspaces[len(a.state.Workspaces)-1]
				ws.Name = wsName
				if tab = ws.CurrentTab(); tab != nil && tab.Layout != nil {
					pane = tab.Panes[tab.Layout.Focus]
				}
				if !focus && prevActive >= 0 && prevActive < len(a.state.Workspaces) {
					a.state.SwitchWorkspace(prevActive)
				}
			}
		} else {
			argv, argvErr := buildControlArgv(args, machine)
			if argvErr != nil {
				resp = control.Response{OK: false, Error: argvErr.Error()}
				return
			}
			w, h := a.screen.Size()
			cols, rows := a.defaultPaneSize(w, h)
			spaceID := a.state.NewSharedSpaceID(machine)
			tabID := a.state.NewSharedTabID(machine)
			t, serr := a.spawnTerminalFor(appCtx, wtRes.Path, machine, spaceID, tabID, argv, "", cols, rows)
			if serr != nil {
				resp = control.Response{OK: false, Error: fmt.Sprintf("worktree created at %s, but spawn terminal failed: %v", wtRes.Path, serr)}
				return
			}
			ws, tab, pane = a.state.AddWorkspaceWithFocus(wsName, wtRes.Path, machine, t.Address, focus)
			if ws != nil {
				ws.SourceSpaceID = spaceID
			}
			if tab != nil {
				tab.SourceTabID = tabID
			}
		}

		if ws != nil {
			if a.state.WorkspaceGit == nil {
				a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
			}
			a.state.WorkspaceGit[ws.ID] = workspace.GitSummary{
				IsRepo:     true,
				IsWorktree: true,
				Branch:     wtRes.Branch,
				UpdatedAt:  time.Now(),
			}
			a.refreshWorkspaceGit(ws, focus, true)
		}
		if focus {
			a.recomputeAndSync(appCtx)
		}
		a.syncWhereLabels()

		data := map[string]any{
			"path":                    wtRes.Path,
			"branch":                  wtRes.Branch,
			"layout":                  wtRes.Layout,
			"repo":                    wtRes.Repo,
			"copied_files":            wtRes.CopiedFiles,
			"warnings":                wtRes.Warnings,
			"setup_ran":               wtRes.SetupRan,
			"setup_skipped_untrusted": setupSkippedUntrusted,
			"setup_error":             wtRes.SetupError,
			"focused":                 focus,
		}
		if ws != nil {
			data["workspace"] = ws.ID
			data["name"] = ws.Name
		}
		if tab != nil {
			data["tab"] = tab.ID
		}
		if pane != nil {
			data["pane"] = fmt.Sprintf("p%d", pane.ID)
			data["terminal"] = pane.TerminalAddr
		}
		resp = control.Response{OK: true, Data: data}
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}
	return resp
}

func (a *App) ctrlWorktreeRemoveAsync(appCtx, reqCtx context.Context, args map[string]any, callerTerm string) control.Response {
	target := strings.TrimSpace(argString(args, "target"))
	if target == "" {
		return control.Response{OK: false, Error: "worktree.remove requires --target <branch|path>"}
	}
	var dir, machine string
	var ex workspace.Executor
	var deleteBranchDefault bool
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		callerLoc, callerPane, hasCaller := a.state.FindPaneByTerminal(callerTerm)
		dir, machine = a.resolveWorktreeTarget(args, hasCaller, callerLoc, callerPane)
		ex = a.worktreeExecutor(machine)
		deleteBranchDefault = a.cfg.Worktree.DeleteBranchDefault
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}
	if dir == "" {
		return control.Response{OK: false, Error: "worktree.remove requires a repository folder"}
	}
	force := argBool(args, "force", false)
	deleteBranch := argBool(args, "delete_branch", deleteBranchDefault)
	keepTerminals := argBool(args, "keep_terminals", false)

	lctx, lcancel := context.WithTimeout(reqCtx, 20*time.Second)
	meta, wts, err := workspace.ListWorktrees(lctx, ex, machine, dir, true)
	lcancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}

	var chosen *workspace.WorktreeInfo
	canonTarget := canonicalWorktreePath(machine, target)
	for i := range wts {
		wt := &wts[i]
		if wt.Branch == target || wt.Path == target || canonicalWorktreePath(machine, wt.Path) == canonTarget {
			chosen = wt
			break
		}
	}
	if chosen == nil {
		return control.Response{OK: false, Error: fmt.Sprintf("worktree %q not found in %s", target, meta.RepoName)}
	}
	if chosen.Main {
		return control.Response{OK: false, Error: "cannot remove the main worktree"}
	}
	if chosen.DirtyCount > 0 && !force {
		return control.Response{OK: false, Error: fmt.Sprintf("worktree %q has %d uncommitted change(s); pass --force to remove anyway", chosen.Branch, chosen.DirtyCount)}
	}

	// Close any linked ship workspace on the UI loop before removing the directory so open shells release it.
	closedWS := ""
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		matched := a.matchWorktreeWorkspaces([]workspace.WorktreeInfo{*chosen}, machine)
		if len(matched) == 1 && matched[0].WorkspaceIdx >= 0 {
			closedWS = matched[0].WorkspaceName
			a.closeWorkspaceNow(appCtx, matched[0].WorkspaceIdx, !keepTerminals, true)
		}
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}

	rctx, rcancel := context.WithTimeout(reqCtx, 20*time.Second)
	rmRes, err := workspace.RemoveWorktree(rctx, ex, machine, meta.MainRoot, chosen.Path, chosen.Branch, force, deleteBranch)
	rcancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}
	return control.Response{OK: true, Data: map[string]any{
		"path":             rmRes.Path,
		"branch":           rmRes.Branch,
		"branch_deleted":   rmRes.BranchDeleted,
		"branch_error":     rmRes.BranchError,
		"closed_workspace": closedWS,
	}}
}

func (a *App) ctrlWorktreePruneAsync(appCtx, reqCtx context.Context, args map[string]any, callerTerm string) control.Response {
	var dir, machine string
	var ex workspace.Executor
	if !a.runOnUILoop(appCtx, reqCtx, func() {
		callerLoc, callerPane, hasCaller := a.state.FindPaneByTerminal(callerTerm)
		dir, machine = a.resolveWorktreeTarget(args, hasCaller, callerLoc, callerPane)
		ex = a.worktreeExecutor(machine)
	}) {
		return control.Response{OK: false, Error: "control request cancelled"}
	}
	if dir == "" {
		return control.Response{OK: false, Error: "worktree.prune requires a repository folder"}
	}
	dryRun := argBool(args, "dry_run", false)
	closeOrphans := argBool(args, "close_orphans", false)

	pctx, pcancel := context.WithTimeout(reqCtx, 20*time.Second)
	meta, wts, err := workspace.ListWorktrees(pctx, ex, machine, dir, false)
	if err != nil {
		pcancel()
		return control.Response{OK: false, Error: err.Error()}
	}
	prRes, err := workspace.PruneWorktrees(pctx, ex, machine, meta.MainRoot, dryRun)
	pcancel()
	if err != nil {
		return control.Response{OK: false, Error: err.Error()}
	}

	var closed []string
	if closeOrphans && !dryRun {
		var prunable []workspace.WorktreeInfo
		for _, wt := range wts {
			if wt.Prunable && !wt.Main {
				prunable = append(prunable, wt)
			}
		}
		if len(prunable) > 0 {
			a.runOnUILoop(appCtx, reqCtx, func() {
				matched := a.matchWorktreeWorkspaces(prunable, machine)
				seen := make(map[int]bool, len(matched))
				type victim struct {
					idx  int
					id   string
					name string
				}
				var victims []victim
				for _, it := range matched {
					if it.WorkspaceIdx >= 0 && !seen[it.WorkspaceIdx] {
						seen[it.WorkspaceIdx] = true
						victims = append(victims, victim{idx: it.WorkspaceIdx, id: it.WorkspaceID, name: it.WorkspaceName})
					}
				}
				// Sort strictly descending by WorkspaceIdx so earlier removals never shift remaining indices.
				sort.Slice(victims, func(i, j int) bool {
					return victims[i].idx > victims[j].idx
				})
				for _, v := range victims {
					if v.idx >= 0 && v.idx < len(a.state.Workspaces) && a.state.Workspaces[v.idx].ID == v.id {
						closed = append(closed, v.name)
						a.closeWorkspaceNow(appCtx, v.idx, true, true)
					}
				}
			})
		}
	}

	return control.Response{OK: true, Data: map[string]any{
		"dry_run":           prRes.DryRun,
		"pruned":            prRes.Pruned,
		"summary":           prRes.Summary,
		"closed_workspaces": closed,
	}}
}

// --- TUI Worktrees Modal Controllers ---

func (a *App) openWorktreesModal(wsIdx int) {
	var ws *state.Workspace
	if wsIdx >= 0 && wsIdx < len(a.state.Workspaces) {
		ws = a.state.Workspaces[wsIdx]
	} else {
		ws = a.state.CurrentWorkspace()
	}
	dir, machine := a.workspaceGitTarget(ws, ws == a.state.CurrentWorkspace())
	if dir == "" && machine == "" {
		dir = a.opts.InitialCwd
	}
	m := &state.ModalState{
		Kind:             state.ModalWorktrees,
		Title:            "Worktrees",
		WorktreeRepoRoot: dir,
		WorktreeMachine:  machine,
		WorktreeLoading:  true,
		WorktreeLayout:   a.cfg.Worktree.Layout,
	}
	a.state.Modal = m
	a.refreshWorktreesModal(m)
}

func (a *App) refreshWorktreesModal(m *state.ModalState) {
	if m == nil {
		return
	}
	dir := m.WorktreeRepoRoot
	machine := m.WorktreeMachine
	if dir == "" {
		m.WorktreeLoading = false
		m.WorktreeError = "No directory associated with the current workspace"
		return
	}
	m.WorktreeLoading = true
	m.WorktreeError = ""
	ex := a.worktreeExecutor(machine)

	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 15*time.Second)
		meta, wts, err := workspace.ListWorktrees(lctx, ex, machine, dir, true)
		var projCfg config.ProjectConfig
		var hasProj bool
		var dataHome string
		if err == nil {
			projCfg, hasProj, _ = workspace.LoadRepoShipConfig(lctx, ex, machine, meta.MainRoot)
			dataHome = workspace.ResolveDataHome(lctx, ex, machine)
		}
		cancel()

		a.post(func() {
			if a.state.Modal != m {
				return
			}
			m.WorktreeLoading = false
			if err != nil {
				m.WorktreeError = err.Error()
				a.markDirty()
				return
			}
			m.WorktreeRepoRoot = meta.RepoRoot
			m.WorktreeMainRoot = meta.MainRoot
			m.WorktreeRepoName = meta.RepoName
			m.WorktreeDataHome = dataHome
			m.WorktreeBase = meta.DefaultBase
			m.Worktrees = a.matchWorktreeWorkspaces(wts, machine)
			if m.Selected >= len(m.Worktrees) {
				m.Selected = len(m.Worktrees) - 1
			}
			if m.Selected < 0 {
				m.Selected = 0
			}
			merged := config.MergeWorktreeConfig(a.cfg.Worktree, projCfg.Worktree, config.WorktreeConfig{})
			m.WorktreeLayout = merged.Config.Layout
			m.WorktreeBaseDir = merged.Config.BaseDir
			m.WorktreeBaseFromProj = merged.BaseDirFromProject
			m.WorktreeRecipe = merged.Config.Recipe
			if merged.Config.BaseBranch != "" {
				m.WorktreeBase = merged.Config.BaseBranch
			}
			if hasProj && (merged.LayoutFromProject || merged.BaseDirFromProject) {
				m.WorktreeLayoutSource = ".ship.toml"
			} else {
				m.WorktreeLayoutSource = "config.toml"
			}
			a.markDirty()
		})
	}()
}

func (a *App) openSelectedWorktree(ctx context.Context, m *state.ModalState) {
	if m == nil || m.Selected < 0 || m.Selected >= len(m.Worktrees) {
		return
	}
	it := m.Worktrees[m.Selected]
	if it.Info.Bare {
		a.state.SetToast("Cannot open a bare worktree", true, 2*time.Second)
		return
	}
	a.state.Modal = nil
	a.state.Mode = state.ModeNormal
	a.state.MobileInboxOpen = false

	if it.WorkspaceIdx >= 0 && it.WorkspaceIdx < len(a.state.Workspaces) {
		a.state.SwitchWorkspace(it.WorkspaceIdx)
		a.recomputeAndSync(ctx)
		return
	}

	// Open a new workspace pointed at the existing worktree.
	wsName := defaultWorktreeWorkspaceName(m.WorktreeRepoName, it.Info.Branch)
	if it.Info.Main {
		wsName = m.WorktreeRepoName
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	spaceID := a.state.NewSharedSpaceID(m.WorktreeMachine)
	tabID := a.state.NewSharedTabID(m.WorktreeMachine)
	t, err := a.spawnTerminalFor(ctx, it.Info.Path, m.WorktreeMachine, spaceID, tabID, nil, "", cols, rows)
	if err != nil {
		a.reportRuntimeError("worktree", "open worktree failed: "+err.Error(), err, 4*time.Second)
		return
	}
	ws, tab, _ := a.state.AddWorkspace(wsName, it.Info.Path, m.WorktreeMachine, t.Address)
	if ws != nil {
		ws.SourceSpaceID = spaceID
		if a.state.WorkspaceGit == nil {
			a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
		}
		a.state.WorkspaceGit[ws.ID] = workspace.GitSummary{
			IsRepo:     true,
			IsWorktree: !it.Info.Main,
			Branch:     it.Info.Branch,
			DirtyCount: it.Info.DirtyCount,
			Ahead:      it.Info.Ahead,
			Behind:     it.Info.Behind,
			UpdatedAt:  time.Now(),
		}
	}
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) openNewWorktreeModalFrom(m *state.ModalState) {
	if m == nil || m.WorktreeMainRoot == "" {
		a.state.SetToast("Open a git repository workspace first", true, 2500*time.Millisecond)
		return
	}
	layout := m.WorktreeLayout
	if layout != config.WorktreeLayoutDedicated {
		layout = config.WorktreeLayoutSibling
	}
	a.state.Modal = &state.ModalState{
		Kind:                 state.ModalNewWorktree,
		Title:                "New Worktree",
		WorktreeRepoRoot:     m.WorktreeRepoRoot,
		WorktreeMainRoot:     m.WorktreeMainRoot,
		WorktreeRepoName:     m.WorktreeRepoName,
		WorktreeMachine:      m.WorktreeMachine,
		WorktreeDataHome:     m.WorktreeDataHome,
		WorktreeLayout:       layout,
		WorktreeLayoutSource: m.WorktreeLayoutSource,
		WorktreeBase:         m.WorktreeBase,
		WorktreeBaseDir:      m.WorktreeBaseDir,
		WorktreeBaseFromProj: m.WorktreeBaseFromProj,
		WorktreeRecipe:       m.WorktreeRecipe,
		WorktreeFocusField:   0,
	}
}

func (a *App) promptRemoveSelectedWorktree(m *state.ModalState) {
	if m == nil || m.Selected < 0 || m.Selected >= len(m.Worktrees) {
		return
	}
	it := m.Worktrees[m.Selected]
	if it.Info.Main {
		a.state.SetToast("Cannot remove the main worktree", true, 2500*time.Millisecond)
		return
	}
	label := it.Info.Branch
	if label == "" {
		label = filepath.Base(it.Info.Path)
	}
	msg := fmt.Sprintf("Remove worktree %q (%s)?", label, it.Info.Path)
	force := false
	if it.Info.DirtyCount > 0 {
		msg += fmt.Sprintf(" WARNING: %d uncommitted change(s) will be discarded (force remove).", it.Info.DirtyCount)
		force = true
	}
	if it.Info.Ahead > 0 {
		msg += fmt.Sprintf(" Note: %d unpushed commit(s); local branch is kept.", it.Info.Ahead)
	}
	if it.WorkspaceIdx >= 0 {
		msg += " Linked workspace will close first."
	}
	a.state.Modal = &state.ModalState{
		Kind:                 state.ModalConfirm,
		Title:                "Remove Worktree",
		ConfirmAction:        state.ConfirmRemoveWorktree,
		ConfirmMessage:       msg,
		WorktreeMainRoot:     m.WorktreeMainRoot,
		WorktreeMachine:      m.WorktreeMachine,
		WorktreePendingPath:  it.Info.Path,
		WorktreePendingBr:    it.Info.Branch,
		WorktreeForce:        force,
		WorktreeDeleteBranch: a.cfg.Worktree.DeleteBranchDefault,
	}
}

func (a *App) pruneWorktreesFromModal(ctx context.Context, m *state.ModalState) {
	if m == nil || m.WorktreeMainRoot == "" {
		return
	}
	mainRoot := m.WorktreeMainRoot
	machine := m.WorktreeMachine
	ex := a.worktreeExecutor(machine)
	go func() {
		pctx, cancel := context.WithTimeout(a.bgCtx(), 15*time.Second)
		res, err := workspace.PruneWorktrees(pctx, ex, machine, mainRoot, false)
		cancel()
		a.post(func() {
			if err != nil {
				a.reportRuntimeError("worktree", "worktree prune failed: "+err.Error(), err, 3500*time.Millisecond)
			} else if len(res.Pruned) == 0 {
				a.state.SetToast("No stale worktrees to prune", false, 2*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Pruned %d stale worktree(s)", len(res.Pruned)), false, 2500*time.Millisecond)
			}
			if a.state.Modal == m {
				a.refreshWorktreesModal(m)
			}
			a.markDirty()
		})
	}()
	_ = ctx
}

func (a *App) handleWorktreesModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp:
		if m.Selected > 0 {
			m.Selected--
		}
	case tcell.KeyDown:
		if m.Selected+1 < len(m.Worktrees) {
			m.Selected++
		}
	case tcell.KeyEnter, tcell.KeyCtrlO, tcell.KeyCtrlS:
		a.openSelectedWorktree(ctx, m)
	case tcell.KeyCtrlN:
		a.openNewWorktreeModalFrom(m)
	case tcell.KeyCtrlD:
		a.promptRemoveSelectedWorktree(m)
	case tcell.KeyCtrlP:
		a.pruneWorktreesFromModal(ctx, m)
	case tcell.KeyCtrlR:
		a.refreshWorktreesModal(m)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'k':
			if m.Selected > 0 {
				m.Selected--
			}
		case 'j':
			if m.Selected+1 < len(m.Worktrees) {
				m.Selected++
			}
		case 'n', 'a':
			a.openNewWorktreeModalFrom(m)
		case 'd':
			a.promptRemoveSelectedWorktree(m)
		case 'p':
			a.pruneWorktreesFromModal(ctx, m)
		case 'r':
			a.refreshWorktreesModal(m)
		}
	}
}

func (a *App) handleWorktreesModalAction(ctx context.Context, m *state.ModalState, id string) {
	switch id {
	case "wt:open":
		a.openSelectedWorktree(ctx, m)
	case "wt:new":
		a.openNewWorktreeModalFrom(m)
	case "wt:remove":
		a.promptRemoveSelectedWorktree(m)
	case "wt:prune":
		a.pruneWorktreesFromModal(ctx, m)
	case "wt:refresh":
		a.refreshWorktreesModal(m)
	case "wt:layout_sibling":
		m.WorktreeLayout = config.WorktreeLayoutSibling
		m.WorktreeBaseDir = ""
		m.WorktreeBaseFromProj = false
		m.WorktreeLayoutSource = "manual"
	case "wt:layout_dedicated":
		m.WorktreeLayout = config.WorktreeLayoutDedicated
		m.WorktreeBaseDir = ""
		m.WorktreeBaseFromProj = false
		m.WorktreeLayoutSource = "manual"
	case "wt:create":
		a.submitNewWorktreeModal(ctx, m, false)
	case "wt:cancel":
		a.state.Modal = nil
	}
}

func (a *App) handleNewWorktreeModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyTab:
		m.WorktreeFocusField = (m.WorktreeFocusField + 1) % 3
	case tcell.KeyBacktab:
		m.WorktreeFocusField = (m.WorktreeFocusField + 2) % 3
	case tcell.KeyDown:
		if m.WorktreeFocusField < 2 {
			m.WorktreeFocusField++
		}
	case tcell.KeyUp:
		if m.WorktreeFocusField > 0 {
			m.WorktreeFocusField--
		}
	case tcell.KeyLeft, tcell.KeyRight:
		if m.WorktreeFocusField == 2 {
			if m.WorktreeLayout == config.WorktreeLayoutDedicated {
				m.WorktreeLayout = config.WorktreeLayoutSibling
			} else {
				m.WorktreeLayout = config.WorktreeLayoutDedicated
			}
			m.WorktreeBaseDir = ""
			m.WorktreeBaseFromProj = false
			m.WorktreeLayoutSource = "manual"
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if m.WorktreeFocusField == 0 && len(m.Query) > 0 {
			rs := []rune(m.Query)
			m.Query = string(rs[:len(rs)-1])
		} else if m.WorktreeFocusField == 1 && len(m.WorktreeBase) > 0 {
			rs := []rune(m.WorktreeBase)
			m.WorktreeBase = string(rs[:len(rs)-1])
		}
	case tcell.KeyCtrlU:
		if m.WorktreeFocusField == 0 {
			m.Query = ""
		} else if m.WorktreeFocusField == 1 {
			m.WorktreeBase = ""
		}
	case tcell.KeyEnter:
		a.submitNewWorktreeModal(ctx, m, false)
	case tcell.KeyRune:
		r := ev.Rune()
		if m.WorktreeFocusField == 2 {
			if r == ' ' || r == 'h' || r == 'l' {
				if m.WorktreeLayout == config.WorktreeLayoutDedicated {
					m.WorktreeLayout = config.WorktreeLayoutSibling
				} else {
					m.WorktreeLayout = config.WorktreeLayoutDedicated
				}
				m.WorktreeBaseDir = ""
				m.WorktreeBaseFromProj = false
				m.WorktreeLayoutSource = "manual"
			} else if r == 's' {
				m.WorktreeLayout = config.WorktreeLayoutSibling
				m.WorktreeBaseDir = ""
				m.WorktreeBaseFromProj = false
				m.WorktreeLayoutSource = "manual"
			} else if r == 'd' {
				m.WorktreeLayout = config.WorktreeLayoutDedicated
				m.WorktreeBaseDir = ""
				m.WorktreeBaseFromProj = false
				m.WorktreeLayoutSource = "manual"
			}
			return
		}
		if r >= 0x20 {
			if m.WorktreeFocusField == 0 {
				m.Query += string(r)
			} else if m.WorktreeFocusField == 1 {
				m.WorktreeBase += string(r)
			}
		}
	}
}

func (a *App) submitNewWorktreeModal(ctx context.Context, m *state.ModalState, trustHook bool) {
	if m == nil {
		return
	}
	branch := strings.TrimSpace(m.Query)
	if branch == "" {
		m.WorktreeError = "Branch name is required"
		return
	}
	if _, err := workspace.SanitizeBranchSlug(branch); err != nil {
		m.WorktreeError = err.Error()
		return
	}
	mainRoot := m.WorktreeMainRoot
	repoRoot := m.WorktreeRepoRoot
	repoName := m.WorktreeRepoName
	machine := m.WorktreeMachine
	baseRef := strings.TrimSpace(m.WorktreeBase)
	chosenLayout := m.WorktreeLayout
	layoutSource := m.WorktreeLayoutSource
	layoutManual := layoutSource == "manual"
	recipeName := m.WorktreeRecipe
	pendingCmd := strings.TrimSpace(m.WorktreePendingCmd)
	globalWT := a.cfg.Worktree
	storePath := a.worktreeTrustedHooksPath()
	ex := a.worktreeExecutor(machine)

	a.state.Modal = nil
	a.state.SetToast("Creating worktree "+branch+"…", false, 5*time.Second)

	runWork := func() {
		bgCtx := a.bgCtx()
		if !trustHook {
			pctx, pcancel := context.WithTimeout(bgCtx, 5*time.Second)
			projCfg, _, _ := workspace.LoadRepoShipConfig(pctx, ex, machine, mainRoot)
			pcancel()
			override := config.WorktreeConfig{}
			if layoutManual {
				override.Layout = chosenLayout
			}
			merged := config.MergeWorktreeConfig(globalWT, projCfg.Worktree, override)
			if merged.SetupFromProject && merged.Config.SetupCmd != "" {
				repoKey := config.HookRepoKey(machine, canonicalWorktreePath(machine, mainRoot))
				if !config.IsWorktreeHookTrusted(storePath, repoKey, merged.Config.SetupCmd) {
					a.runOnUILoop(bgCtx, bgCtx, func() {
						a.state.Modal = &state.ModalState{
							Kind:                 state.ModalConfirm,
							Title:                "Trust .ship.toml Setup Hook?",
							ConfirmAction:        state.ConfirmTrustWorktreeHook,
							ConfirmMessage:       fmt.Sprintf("Run .ship.toml setup_cmd in new worktree?\n%s\n(Confirm trusts this command for this repo)", merged.Config.SetupCmd),
							Query:                branch,
							WorktreeMainRoot:     mainRoot,
							WorktreeRepoRoot:     repoRoot,
							WorktreeRepoName:     repoName,
							WorktreeMachine:      machine,
							WorktreeBase:         baseRef,
							WorktreeLayout:       chosenLayout,
							WorktreeLayoutSource: layoutSource,
							WorktreeRecipe:       recipeName,
							WorktreePendingCmd:   merged.Config.SetupCmd,
						}
					})
					return
				}
			}
		}

		args := map[string]any{
			"branch":      branch,
			"folder":      mainRoot,
			"machine":     machine,
			"focus":       true,
			"trust_hooks": trustHook,
		}
		if trustHook && pendingCmd != "" {
			args["expected_setup_cmd"] = pendingCmd
		}
		if baseRef != "" {
			args["base"] = baseRef
		}
		if layoutManual {
			args["layout"] = chosenLayout
		}
		if recipeName != "" {
			args["recipe"] = recipeName
		}

		reqCtx, cancel := context.WithTimeout(bgCtx, 90*time.Second)
		resp := a.ctrlWorktreeNewAsync(bgCtx, reqCtx, args, "")
		cancel()

		a.runOnUILoop(bgCtx, bgCtx, func() {
			if !resp.OK {
				a.reportRuntimeError("worktree", "create worktree failed: "+resp.Error, nil, 4*time.Second)
				return
			}
			a.state.SetToast("Opened worktree "+branch, false, 2500*time.Millisecond)
		})
	}

	if a.postWake == nil {
		runWork()
	} else {
		go runWork()
	}
	_ = ctx
}

func (a *App) confirmRemoveWorktreeModal(ctx context.Context, m *state.ModalState) {
	if m == nil || m.WorktreePendingPath == "" {
		return
	}
	targetPath := m.WorktreePendingPath
	mainRoot := m.WorktreeMainRoot
	machine := m.WorktreeMachine
	force := m.WorktreeForce
	delBranch := m.WorktreeDeleteBranch
	lbl := m.WorktreePendingBr
	if lbl == "" {
		lbl = filepath.Base(targetPath)
	}

	a.state.SetToast("Removing worktree "+lbl+"…", false, 4*time.Second)
	runWork := func() {
		bgCtx := a.bgCtx()
		reqCtx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
		resp := a.ctrlWorktreeRemoveAsync(bgCtx, reqCtx, map[string]any{
			"target":        targetPath,
			"folder":        mainRoot,
			"machine":       machine,
			"force":         force,
			"delete_branch": delBranch,
		}, "")
		cancel()

		a.runOnUILoop(bgCtx, bgCtx, func() {
			if !resp.OK {
				a.reportRuntimeError("worktree", "remove worktree failed: "+resp.Error, nil, 4*time.Second)
				return
			}
			a.state.SetToast("Removed worktree "+lbl, false, 2500*time.Millisecond)
		})
	}

	if a.postWake == nil {
		runWork()
	} else {
		go runWork()
	}
	_ = ctx
}
