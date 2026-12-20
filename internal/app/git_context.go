package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

const (
	gitContextTTL              = 10 * time.Second
	gitContextMinRetryInterval = 2 * time.Second
	gitContextMaxConcurrent    = 3
)

// gitContextTracker coordinates lightweight async git context polling for active
// and visible workspaces on the UI loop goroutine with in-flight deduplication and
// per-workspace generation guards.
type gitContextTracker struct {
	inFlight       map[string]bool
	inFlightCount  int
	gen            map[string]uint64
	lastTarget     map[string]string
	lastAttempt    map[string]time.Time
	lastActiveWSID string
	lastActiveTab  string
}

func newGitContextTracker() *gitContextTracker {
	return &gitContextTracker{
		inFlight:    make(map[string]bool),
		gen:         make(map[string]uint64),
		lastTarget:  make(map[string]string),
		lastAttempt: make(map[string]time.Time),
	}
}

func (a *App) ensureGitTracker() *gitContextTracker {
	if a.gitCtx == nil {
		a.gitCtx = newGitContextTracker()
	}
	return a.gitCtx
}

func (a *App) gitSummaryExecutor(machine string) workspace.Executor {
	if a.gitExecFn != nil {
		return a.gitExecFn(machine)
	}
	return a.drawerExecutor(machine)
}

func (a *App) workspaceGitTarget(ws *state.Workspace, isActive bool) (dir, machine string) {
	if ws == nil {
		return "", ""
	}
	machine = ws.Machine
	if isActive {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
				dir = strings.TrimSpace(t.EffectiveCwd())
			}
			if dir == "" {
				dir = strings.TrimSpace(pane.LastKnownCwd)
			}
		}
	}
	if dir == "" {
		dir = strings.TrimSpace(ws.Cwd)
	}
	if dir == "" {
		if tab := ws.CurrentTab(); tab != nil && tab.Layout != nil {
			if pane := tab.Panes[tab.Layout.Focus]; pane != nil {
				if t := a.state.Terminals[pane.TerminalAddr]; t != nil {
					dir = strings.TrimSpace(t.EffectiveCwd())
				}
				if dir == "" {
					dir = strings.TrimSpace(pane.LastKnownCwd)
				}
			}
		}
	}
	if dir == "" && machine == "" && isActive {
		dir = a.opts.InitialCwd
	}
	if machine == "" && strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	return dir, machine
}

// maybeRefreshActiveGitContext checks whether the active workspace/tab/cwd changed
// or visible sidebar workspaces lack a fresh git summary, and queues deduplicated async refreshes.
func (a *App) maybeRefreshActiveGitContext(force bool) {
	if a.state == nil || len(a.state.Workspaces) == 0 {
		return
	}
	tr := a.ensureGitTracker()
	now := time.Now()

	ws := a.state.CurrentWorkspace()
	if ws != nil {
		tabID := ""
		if tab := ws.CurrentTab(); tab != nil {
			tabID = tab.ID
		}
		dir, machine := a.workspaceGitTarget(ws, true)
		targetKey := machine + "|" + dir

		switched := tr.lastActiveWSID != ws.ID || tr.lastActiveTab != tabID || tr.lastTarget[ws.ID] != targetKey
		tr.lastActiveWSID = ws.ID
		tr.lastActiveTab = tabID

		_, hasSummary := a.state.WorkspaceGit[ws.ID]
		if force || switched || !hasSummary {
			a.refreshWorkspaceGit(ws, true, force || switched)
		}
	}

	// Populate any visible workspace rows in the SPACES sidebar that have never been inspected.
	if a.state.SidebarVisible || a.state.MobileInboxOpen {
		for _, hr := range a.geom.WorkspaceRows {
			if hr.Index < 0 || hr.Index >= len(a.state.Workspaces) {
				continue
			}
			rowWS := a.state.Workspaces[hr.Index]
			if rowWS == nil || (ws != nil && rowWS.ID == ws.ID) {
				continue
			}
			existing, ok := a.state.WorkspaceGit[rowWS.ID]
			if !ok || (!existing.UpdatedAt.IsZero() && now.Sub(existing.UpdatedAt) >= gitContextTTL*2) {
				a.refreshWorkspaceGit(rowWS, false, false)
			}
		}
	}
}

// refreshGitContextTick runs on a low-frequency timer to keep the active and visible
// workspaces' git summaries fresh without idle CPU spin.
func (a *App) refreshGitContextTick() {
	if a.quit || !a.windowFocused || a.state == nil || len(a.state.Workspaces) == 0 {
		return
	}
	now := time.Now()
	if ws := a.state.CurrentWorkspace(); ws != nil {
		existing, ok := a.state.WorkspaceGit[ws.ID]
		if !ok || now.Sub(existing.UpdatedAt) >= gitContextTTL {
			a.refreshWorkspaceGit(ws, true, false)
		}
	}
	if a.state.SidebarVisible || a.state.MobileInboxOpen {
		activeWS := a.state.CurrentWorkspace()
		for _, hr := range a.geom.WorkspaceRows {
			if hr.Index < 0 || hr.Index >= len(a.state.Workspaces) {
				continue
			}
			rowWS := a.state.Workspaces[hr.Index]
			if rowWS == nil || (activeWS != nil && rowWS.ID == activeWS.ID) {
				continue
			}
			existing, ok := a.state.WorkspaceGit[rowWS.ID]
			if !ok || now.Sub(existing.UpdatedAt) >= gitContextTTL*2 {
				a.refreshWorkspaceGit(rowWS, false, false)
			}
		}
	}
}

// syncDrawerGitSummary immediately mirrors a fresh drawer InspectRepo snapshot into WorkspaceGit
// for the active workspace without spawning another git command.
func (a *App) syncDrawerGitSummary(repo workspace.GitRepoInfo) {
	if a.state == nil {
		return
	}
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		return
	}
	if a.state.WorkspaceGit == nil {
		a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
	}
	a.state.WorkspaceGit[ws.ID] = repo.Summary()
	tr := a.ensureGitTracker()
	dir, machine := a.workspaceGitTarget(ws, true)
	tr.lastTarget[ws.ID] = machine + "|" + dir
	tr.lastAttempt[ws.ID] = time.Now()
}

func (a *App) refreshWorkspaceGit(ws *state.Workspace, isActive, bypassCooldown bool) {
	if ws == nil || ws.ID == "" {
		return
	}
	tr := a.ensureGitTracker()
	if tr.inFlight[ws.ID] {
		return
	}
	if !bypassCooldown && tr.inFlightCount >= gitContextMaxConcurrent {
		return
	}
	if !bypassCooldown {
		if last, ok := tr.lastAttempt[ws.ID]; ok && time.Since(last) < gitContextMinRetryInterval {
			return
		}
	}

	dir, machine := a.workspaceGitTarget(ws, isActive)
	if dir == "" {
		return
	}
	ex := a.gitSummaryExecutor(machine)
	if ex == nil {
		return
	}

	wsID := ws.ID
	tr.inFlight[wsID] = true
	tr.inFlightCount++
	tr.gen[wsID]++
	gen := tr.gen[wsID]
	tr.lastTarget[wsID] = machine + "|" + dir
	tr.lastAttempt[wsID] = time.Now()

	a.safeGo("git-poll", func() {
		gctx, cancel := context.WithTimeout(a.bgCtx(), workspace.DefaultGitSummaryTimeout)
		defer cancel()
		summary, err := workspace.InspectGitSummary(gctx, ex, machine, dir)

		a.post(func() {
			curTr := a.ensureGitTracker()
			if curTr.inFlight[wsID] {
				delete(curTr.inFlight, wsID)
				if curTr.inFlightCount > 0 {
					curTr.inFlightCount--
				}
			}
			if curTr.gen[wsID] != gen {
				return
			}
			// Drop result if workspace was closed while in flight.
			exists := false
			for _, w := range a.state.Workspaces {
				if w != nil && w.ID == wsID {
					exists = true
					break
				}
			}
			if !exists {
				delete(a.state.WorkspaceGit, wsID)
				delete(curTr.lastTarget, wsID)
				delete(curTr.lastAttempt, wsID)
				return
			}
			if err != nil {
				return
			}
			if a.state.WorkspaceGit == nil {
				a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
			}
			prev, hadPrev := a.state.WorkspaceGit[wsID]
			a.state.WorkspaceGit[wsID] = summary
			if !hadPrev || prev.IsRepo != summary.IsRepo || prev.Branch != summary.Branch ||
				prev.DirtyCount != summary.DirtyCount || prev.Ahead != summary.Ahead || prev.Behind != summary.Behind {
				a.markDirty()
			}
		})
	})
}
