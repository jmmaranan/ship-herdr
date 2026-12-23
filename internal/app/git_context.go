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
	// gitPollInterval drives focused-window background polling. TTLs below are
	// deliberately shorter than exact multiples of gitPollInterval so async
	// completion jitter (20-200ms) never causes every other tick to be skipped.
	gitPollInterval            = 3 * time.Second
	gitContextTTL              = 2500 * time.Millisecond  // local active workspace (~3s cadence)
	gitContextVisibleTTL       = 11500 * time.Millisecond // local visible SPACES rows (~12s cadence)
	gitContextRemoteTTL        = 5500 * time.Millisecond  // remote SSH active workspace (~6s cadence)
	gitContextRemoteVisibleTTL = 17500 * time.Millisecond // remote SSH visible SPACES rows (~18s cadence)
	gitContextMinRetryInterval = 750 * time.Millisecond
	gitContextMaxConcurrent    = 3
	// gitIdleBackoffThreshold stretches the active workspace polling TTL to the visible-SPACES
	// cadence after N consecutive unchanged polls with no input/events, keeping CPU low even on
	// terminals/hosts that do not emit focus-blur events.
	gitIdleBackoffThreshold = 10
)

// gitContextTracker coordinates lightweight async git context polling for active
// and visible workspaces on the UI loop goroutine with in-flight deduplication and
// per-workspace generation guards.
type gitContextTracker struct {
	inFlight                 map[string]bool
	inFlightCount            int
	gen                      map[string]uint64
	lastTarget               map[string]string
	lastAttempt              map[string]time.Time
	unchangedPolls           map[string]int
	hasHideUntracked         map[string]bool
	lastHideUntracked        map[string]bool
	lastActiveWSID           string
	lastActiveTab            string
	drawerChangesInFlight    bool
	drawerChangesLastAttempt time.Time
	nowFn                    func() time.Time
}

func newGitContextTracker() *gitContextTracker {
	return &gitContextTracker{
		inFlight:          make(map[string]bool),
		gen:               make(map[string]uint64),
		lastTarget:        make(map[string]string),
		lastAttempt:       make(map[string]time.Time),
		unchangedPolls:    make(map[string]int),
		hasHideUntracked:  make(map[string]bool),
		lastHideUntracked: make(map[string]bool),
	}
}

func (tr *gitContextTracker) now() time.Time {
	if tr != nil && tr.nowFn != nil {
		return tr.nowFn()
	}
	return time.Now()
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

func (a *App) gitTTLForWorkspace(ws *state.Workspace, isActive bool) time.Duration {
	isRemote := ws != nil && ws.Machine != ""
	if isActive {
		tr := a.ensureGitTracker()
		if ws != nil && tr.unchangedPolls[ws.ID] >= gitIdleBackoffThreshold {
			if isRemote {
				return gitContextRemoteVisibleTTL
			}
			return gitContextVisibleTTL
		}
		if isRemote {
			return gitContextRemoteTTL
		}
		return gitContextTTL
	}
	if isRemote {
		return gitContextRemoteVisibleTTL
	}
	return gitContextVisibleTTL
}

// resetGitIdleBackoff restores snappy active polling after user input, focus regain,
// workspace switches, or agent events.
func (a *App) resetGitIdleBackoff(wsID string) {
	if a.gitCtx == nil {
		return
	}
	if wsID != "" {
		delete(a.gitCtx.unchangedPolls, wsID)
		return
	}
	if len(a.gitCtx.unchangedPolls) > 0 {
		clear(a.gitCtx.unchangedPolls)
	}
}

// workspaceGitTarget resolves the git directory and machine for ws consistently
// across active and inactive states, preferring the workspace's active tab's
// focused pane CWD before falling back to ws.Cwd so workspaces rooted at a parent
// folder keep their git badge when another workspace is focused.
func (a *App) workspaceGitTarget(ws *state.Workspace, isActive bool) (dir, machine string) {
	if ws == nil {
		return "", ""
	}
	machine = ws.Machine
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
	if dir == "" {
		dir = strings.TrimSpace(ws.Cwd)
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

func (a *App) workspaceForTerminal(addr string) *state.Workspace {
	if a.state == nil || addr == "" {
		return nil
	}
	if loc, _, ok := a.state.FindPaneByTerminal(addr); ok && loc.WorkspaceIdx >= 0 && loc.WorkspaceIdx < len(a.state.Workspaces) {
		return a.state.Workspaces[loc.WorkspaceIdx]
	}
	return nil
}

func (a *App) visibleSpacesWorkspaces() []*state.Workspace {
	if a.state == nil || (!a.state.SidebarVisible && !a.state.MobileInboxOpen) {
		return nil
	}
	if len(a.geom.WorkspaceRows) == 0 && a.geom.Full.Empty() && a.screen != nil {
		a.recomputeLayoutGeometry()
	}
	seen := make(map[string]bool, len(a.geom.WorkspaceRows))
	out := make([]*state.Workspace, 0, len(a.geom.WorkspaceRows))
	for _, hr := range a.geom.WorkspaceRows {
		if hr.Index < 0 || hr.Index >= len(a.state.Workspaces) {
			continue
		}
		rowWS := a.state.Workspaces[hr.Index]
		if rowWS == nil || rowWS.ID == "" || seen[rowWS.ID] {
			continue
		}
		seen[rowWS.ID] = true
		out = append(out, rowWS)
	}
	return out
}

// maybeRefreshActiveGitContext checks whether the active workspace/tab/cwd changed
// or visible sidebar workspaces lack a fresh git summary, and queues deduplicated async refreshes.
func (a *App) maybeRefreshActiveGitContext(force bool) {
	if a.state == nil || len(a.state.Workspaces) == 0 {
		return
	}
	tr := a.ensureGitTracker()
	now := tr.now()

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
		if force || switched {
			a.resetGitIdleBackoff(ws.ID)
		}

		_, hasSummary := a.state.WorkspaceGit[ws.ID]
		if force || switched || !hasSummary {
			a.refreshWorkspaceGit(ws, true, force || switched)
		}
	}

	// Populate any visible workspace rows in SPACES (desktop or mobile inbox, including scrolled rows).
	for _, rowWS := range a.visibleSpacesWorkspaces() {
		if ws != nil && rowWS.ID == ws.ID {
			continue
		}
		existing, ok := a.state.WorkspaceGit[rowWS.ID]
		ttl := a.gitTTLForWorkspace(rowWS, false)
		if !ok || (!existing.UpdatedAt.IsZero() && now.Sub(existing.UpdatedAt) >= ttl) {
			a.refreshWorkspaceGit(rowWS, false, false)
		}
	}
}

// refreshGitContextTick runs on gitPollInterval while the window is focused to keep
// active and visible SPACES git summaries (and an open CHANGES drawer) fresh. Polling
// pauses while blurred (!windowFocused) and backs off after sustained unchanged polls on
// terminals/hosts that do not emit focus-blur events.
func (a *App) refreshGitContextTick() {
	if a.quit || !a.windowFocused || a.state == nil || len(a.state.Workspaces) == 0 {
		return
	}
	tr := a.ensureGitTracker()
	now := tr.now()
	activeWS := a.state.CurrentWorkspace()
	if activeWS != nil {
		existing, ok := a.state.WorkspaceGit[activeWS.ID]
		ttl := a.gitTTLForWorkspace(activeWS, true)
		if !ok || now.Sub(existing.UpdatedAt) >= ttl {
			a.refreshWorkspaceGit(activeWS, true, false)
		}
	}
	for _, rowWS := range a.visibleSpacesWorkspaces() {
		if activeWS != nil && rowWS.ID == activeWS.ID {
			continue
		}
		existing, ok := a.state.WorkspaceGit[rowWS.ID]
		ttl := a.gitTTLForWorkspace(rowWS, false)
		if !ok || now.Sub(existing.UpdatedAt) >= ttl {
			a.refreshWorkspaceGit(rowWS, false, false)
		}
	}
}

// scheduleEventGitRefresh triggers a coalesced git summary refresh for ws (respecting
// in-flight dedup and min-retry debounce) and, when ws is active and CHANGES is visible,
// triggers a non-destructive background drawer refresh (catching edits to already-dirty files).
func (a *App) scheduleEventGitRefresh(ctx context.Context, ws *state.Workspace, refreshOpenDrawer bool) {
	if a.quit || a.state == nil || ws == nil {
		return
	}
	a.resetGitIdleBackoff(ws.ID)
	activeWS := a.state.CurrentWorkspace()
	isActive := activeWS != nil && activeWS.ID == ws.ID
	a.refreshWorkspaceGit(ws, isActive, false)
	if refreshOpenDrawer && isActive && a.isDrawerChangesVisible() {
		a.refreshDrawerChangesQuietly(ctx, true)
	}
}

// refreshGitOnFocusOrResume refreshes the active workspace, visible SPACES rows,
// and an open CHANGES drawer immediately upon regaining window focus or returning from $EDITOR.
func (a *App) refreshGitOnFocusOrResume(ctx context.Context) {
	if a.quit || a.state == nil || len(a.state.Workspaces) == 0 {
		return
	}
	a.resetGitIdleBackoff("")
	activeWS := a.state.CurrentWorkspace()
	if activeWS != nil {
		a.refreshWorkspaceGit(activeWS, true, false)
	}
	for _, rowWS := range a.visibleSpacesWorkspaces() {
		if activeWS != nil && rowWS.ID == activeWS.ID {
			continue
		}
		a.refreshWorkspaceGit(rowWS, false, false)
	}
	if a.isDrawerChangesVisible() {
		a.refreshDrawerChangesQuietly(ctx, true)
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
	tr := a.ensureGitTracker()
	now := tr.now()
	summary := repo.Summary()
	if !summary.IsWorktree {
		if prev, ok := a.state.WorkspaceGit[ws.ID]; ok && prev.IsWorktree && summary.IsRepo {
			summary.IsWorktree = true
		}
	}
	if summary.CommonDir == "" {
		if prev, ok := a.state.WorkspaceGit[ws.ID]; ok && prev.CommonDir != "" && summary.IsRepo {
			summary.CommonDir = prev.CommonDir
		}
	}
	summary.UpdatedAt = now
	a.state.WorkspaceGit[ws.ID] = summary
	if summary.IsRepo && summary.CommonDir != "" && (ws.GitCommonDir != summary.CommonDir || ws.IsWorktree != summary.IsWorktree) {
		ws.GitCommonDir = summary.CommonDir
		ws.IsWorktree = summary.IsWorktree
		a.state.StateDirty = true
	}
	dir, machine := a.workspaceGitTarget(ws, true)
	tr.lastTarget[ws.ID] = machine + "|" + dir
	tr.lastAttempt[ws.ID] = now
	if summary.IsRepo {
		tr.hasHideUntracked[ws.ID] = true
		tr.lastHideUntracked[ws.ID] = summary.HideUntracked
	}
}

func (a *App) refreshWorkspaceGit(ws *state.Workspace, isActive, bypassCooldown bool) {
	if ws == nil || ws.ID == "" {
		return
	}
	tr := a.ensureGitTracker()
	now := tr.now()
	if tr.inFlight[ws.ID] {
		return
	}
	if !bypassCooldown && tr.inFlightCount >= gitContextMaxConcurrent {
		return
	}
	if !bypassCooldown {
		if last, ok := tr.lastAttempt[ws.ID]; ok && now.Sub(last) < gitContextMinRetryInterval {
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
	targetKey := machine + "|" + dir
	knownIsWT, knownCommonDir := false, ""
	hasUntrackedPref, cachedHideUntracked := false, false
	if machine != "" && tr.lastTarget[wsID] == targetKey {
		knownIsWT = ws.IsWorktree
		knownCommonDir = ws.GitCommonDir
		if tr.hasHideUntracked[wsID] {
			hasUntrackedPref = true
			cachedHideUntracked = tr.lastHideUntracked[wsID]
		}
	}
	tr.inFlight[wsID] = true
	tr.inFlightCount++
	tr.gen[wsID]++
	gen := tr.gen[wsID]
	tr.lastTarget[wsID] = targetKey
	tr.lastAttempt[wsID] = now

	a.safeGo("git-poll", func() {
		gctx, cancel := context.WithTimeout(a.bgCtx(), workspace.DefaultGitSummaryTimeout)
		defer cancel()
		summary, err := workspace.InspectGitSummaryWithMeta(gctx, ex, machine, dir, knownIsWT, knownCommonDir, hasUntrackedPref, cachedHideUntracked)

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
				delete(curTr.unchangedPolls, wsID)
				return
			}
			if err != nil {
				return
			}
			if a.state.WorkspaceGit == nil {
				a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
			}
			summary.UpdatedAt = curTr.now()
			if summary.IsRepo {
				curTr.hasHideUntracked[wsID] = true
				curTr.lastHideUntracked[wsID] = summary.HideUntracked
			} else {
				delete(curTr.hasHideUntracked, wsID)
				delete(curTr.lastHideUntracked, wsID)
			}
			prev, hadPrev := a.state.WorkspaceGit[wsID]
			a.state.WorkspaceGit[wsID] = summary
			metaChanged := false
			for _, w := range a.state.Workspaces {
				if w == nil || w.ID != wsID {
					continue
				}
				if summary.IsRepo && summary.CommonDir != "" {
					if w.GitCommonDir != summary.CommonDir || w.IsWorktree != summary.IsWorktree {
						w.GitCommonDir = summary.CommonDir
						w.IsWorktree = summary.IsWorktree
						a.state.StateDirty = true
						metaChanged = true
					}
				} else if !summary.IsRepo && (w.GitCommonDir != "" || w.IsWorktree) {
					w.GitCommonDir = ""
					w.IsWorktree = false
					a.state.StateDirty = true
					metaChanged = true
				}
				break
			}
			changed := !hadPrev || !prev.EqualState(summary) || metaChanged
			if changed {
				curTr.unchangedPolls[wsID] = 0
				a.markDirty()
				if activeWS := a.state.CurrentWorkspace(); activeWS != nil && activeWS.ID == wsID && a.isDrawerChangesVisible() {
					a.refreshDrawerChangesQuietly(a.bgCtx(), false)
				}
			} else {
				curTr.unchangedPolls[wsID]++
			}
		})
	})
}
