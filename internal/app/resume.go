package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/resume"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

const (
	labelResumeAgent    = "ship.resume_agent"
	labelResumeID       = "ship.resume_id"
	labelResumeArgv     = "ship.resume_argv"
	labelResumeShellPID = "ship.resume_shell_pid"
)

// isTerminalAtBareShell reports whether t is live and currently confirmed to be sitting at
// an interactive shell. When Foreground is nil (e.g. immediately after a restart before
// foreground polling completes), it returns false (unknown) to avoid racing with Layer 1 OSC 7577.
func isTerminalAtBareShell(t *hc.Terminal) bool {
	if t == nil || !t.IsLive() || t.Foreground == nil {
		return false
	}
	if len(t.Foreground.Argv) > 0 {
		return programs.IsInteractiveShellArgv(t.Foreground.Argv)
	}
	if t.Foreground.Name != "" {
		return programs.IsShellCommand(t.Foreground.Name)
	}
	return false
}

func parseResumeArgvLabel(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil || len(argv) == 0 {
		return nil
	}
	return argv
}

func labelMatchesAgent(lblAgent string, lblArgv []string, agentKey string) bool {
	if agentKey == "" {
		return false
	}
	if lblAgent != "" {
		return lblAgent == agentKey
	}
	if len(lblArgv) > 0 {
		info := programs.LookupByName(lblArgv[0])
		return info.IsAgent && info.Key == agentKey
	}
	return false
}

func (a *App) clearResumeLabelsAsync(addr string) {
	c := a.currentClient()
	if c == nil || addr == "" {
		return
	}
	bg := a.bgCtx()
	go func(target string) {
		lctx, cancel := context.WithTimeout(bg, 3*time.Second)
		_ = c.LabelTerminal(lctx, target, map[string]string{
			labelResumeAgent:    "",
			labelResumeID:       "",
			labelResumeArgv:     "",
			labelResumeShellPID: "",
		})
		cancel()
	}(addr)
}

// scheduleRestartResumeEval defers Layer 2 evaluation for a restarted terminal until its
// first foreground event arrives (herdr-core always emits a foreground event on the first poll
// after respawn, transitioning None -> Some).
func (a *App) scheduleRestartResumeEval(ctx context.Context, addr string) {
	if addr == "" || a.state == nil {
		return
	}
	_, pane, ok := a.state.FindPaneByTerminal(addr)
	if !ok || pane == nil {
		return
	}
	pane.AgentSeenLive = false
	t := a.state.Terminals[addr]
	if t != nil && t.Foreground != nil {
		pane.AwaitingRestartForeground = false
		if isTerminalAtBareShell(t) {
			a.evaluatePendingResumes(ctx, []string{addr})
		} else {
			a.updatePaneAgentSession(addr)
		}
		return
	}
	pane.AwaitingRestartForeground = true
}

// updatePaneAgentSession inspects a live terminal's labels and foreground process and updates
// pane.LastAgent so ship-herdr knows which agent + native session was active before a restart.
// Must be called on the main TUI event loop.
func (a *App) updatePaneAgentSession(addr string) {
	if addr == "" || a.state == nil {
		return
	}
	t := a.state.Terminals[addr]
	if t == nil || !t.IsLive() {
		return
	}
	_, pane, ok := a.state.FindPaneByTerminal(addr)
	if !ok || pane == nil {
		return
	}

	nowMs := uint64(time.Now().UnixMilli())
	cwd := t.EffectiveCwd()
	if cwd == "" {
		cwd = pane.LastKnownCwd
	}

	// 1. Check explicit ship.resume_* labels (set by `ship resume-emit` / agent hooks).
	var lblAgent, lblID string
	var lblArgv []string
	if t.Labels != nil {
		lblAgent = strings.ToLower(strings.TrimSpace(t.Labels[labelResumeAgent]))
		lblID = strings.TrimSpace(t.Labels[labelResumeID])
		lblArgv = parseResumeArgvLabel(t.Labels[labelResumeArgv])
	}

	// 2. If Foreground is unknown (nil), wait — never treat unknown foreground as a clean exit.
	if t.Foreground == nil {
		return
	}

	// 3. Bare interactive shell: ONLY treat as a clean exit if we actually observed an agent
	// running in this pane since startup/restart (H1 fix: post-restart shell/label echoes must
	// never wipe PendingResume or WasRunning).
	if isTerminalAtBareShell(t) {
		if pane.AgentSeenLive {
			pane.AgentSeenLive = false
			if pane.LastAgent != nil && pane.LastAgent.WasRunning {
				pane.LastAgent.WasRunning = false
				pane.LastAgent.UpdatedMs = nowMs
				a.state.StateDirty = true
			}
			pane.PendingResume = nil
			if lblAgent != "" || lblID != "" || len(lblArgv) > 0 || (t.Labels != nil && strings.TrimSpace(t.Labels[labelResumeShellPID]) != "") {
				a.clearResumeLabelsAsync(addr)
			}
		}
		// Still record explicit label updates if they actually changed (L2 fix: compare before dirtying).
		if lblAgent != "" && (lblID != "" || len(lblArgv) > 0) {
			prev := pane.LastAgent
			changed := prev == nil ||
				prev.AgentKey != lblAgent ||
				(lblID != "" && prev.SessionID != lblID) ||
				(len(lblArgv) > 0 && !slicesEqual(prev.ResumeArgv, lblArgv)) ||
				(cwd != "" && prev.Cwd != cwd)
			if changed {
				if prev == nil {
					prev = &state.PersistedAgentSession{}
					pane.LastAgent = prev
				}
				if prev.AgentKey != lblAgent {
					prev.SessionID = ""
					prev.ResumeArgv = nil
				}
				prev.AgentKey = lblAgent
				if lblID != "" {
					prev.SessionID = lblID
				}
				if len(lblArgv) > 0 {
					prev.ResumeArgv = lblArgv
				}
				if cwd != "" {
					prev.Cwd = cwd
				}
				prev.UpdatedMs = nowMs
				a.state.StateDirty = true
			}
			// If this pane is currently NeedsPick and its own exact session evidence just arrived
			// via labels, safely upgrade ONLY this pane to its exact resume argv.
			if pane.PendingResume != nil && pane.PendingResume.NeedsPick && labelMatchesAgent(lblAgent, lblArgv, pane.PendingResume.AgentKey) {
				info := programs.LookupByName(pane.PendingResume.AgentKey)
				var exact []string
				if len(lblArgv) > 0 {
					exact = append([]string(nil), lblArgv...)
				} else if lblID != "" {
					exact = resume.BuildResumeArgv(info.Run, info.ResumeArgs, nil, lblID, false)
				}
				if len(exact) > 0 {
					pane.PendingResume = &state.PendingAgentResume{
						AgentKey:  pane.PendingResume.AgentKey,
						AgentName: pane.PendingResume.AgentName,
						SessionID: lblID,
						Argv:      exact,
						Cwd:       pane.PendingResume.Cwd,
						ExactID:   true,
					}
				}
			}
		}
		return
	}

	// 4. A non-shell foreground process is running — detect if it is a coding agent.
	prog := programs.Resolve(t)
	agentKey := ""
	if prog.IsAgent && prog.Key != "" && prog.Key != "agent" {
		agentKey = prog.Key
	} else if lblAgent != "" {
		agentKey = lblAgent
		if info := programs.LookupByName(lblAgent); info.IsAgent {
			prog = info
		}
	}
	if agentKey == "" {
		return
	}

	// Agent is actively running — mark observed live and clear any pending resume.
	// Note: never upgrade NeedsPick siblings in the same (agent, cwd) to --continue when a
	// pane starts/resumes here, because --continue targets the most recent conversation in cwd
	// (which is now this sibling's active session) and would collide.
	pane.AgentSeenLive = true
	pane.AwaitingRestartForeground = false
	pane.PendingResume = nil

	// M2 fix: only apply ship.resume_id / ship.resume_argv labels when they belong to THIS agent.
	labelsMatch := labelMatchesAgent(lblAgent, lblArgv, agentKey)
	sessionID := ""
	var matchedLblArgv []string
	if labelsMatch {
		sessionID = lblID
		matchedLblArgv = lblArgv
	}
	if sessionID == "" && len(t.Foreground.Argv) > 0 && len(prog.ResumeArgs) > 0 {
		sessionID = resume.ExtractSessionIDFromArgv(prog.ResumeArgs, t.Foreground.Argv)
	}
	if sessionID == "" && len(t.Argv) > 0 && len(prog.ResumeArgs) > 0 {
		sessionID = resume.ExtractSessionIDFromArgv(prog.ResumeArgs, t.Argv)
	}

	var shellPID uint32
	if t.PID != nil && *t.PID > 0 {
		shellPID = *t.PID
	}

	prev := pane.LastAgent
	changed := prev == nil ||
		prev.AgentKey != agentKey ||
		!prev.WasRunning ||
		(sessionID != "" && prev.SessionID != sessionID) ||
		(len(matchedLblArgv) > 0 && !slicesEqual(prev.ResumeArgv, matchedLblArgv)) ||
		(cwd != "" && prev.Cwd != cwd) ||
		(shellPID > 0 && prev.ShellPID != shellPID)

	if prev == nil {
		prev = &state.PersistedAgentSession{}
		pane.LastAgent = prev
	}
	if prev.AgentKey != agentKey {
		// Switched to a different agent in the same pane: drop stale session ID/argv from prior agent.
		// (Do not clear hc labels asynchronously here; labelMatchesAgent already ignores mismatched
		// labels, and an async clear could race with the new agent's SessionStart hook.)
		prev.SessionID = ""
		prev.ResumeArgv = nil
	}
	prev.AgentKey = agentKey
	if sessionID != "" {
		prev.SessionID = sessionID
	}
	if len(matchedLblArgv) > 0 {
		prev.ResumeArgv = matchedLblArgv
	}
	if cwd != "" {
		prev.Cwd = cwd
	}
	if shellPID > 0 {
		prev.ShellPID = shellPID
	}
	prev.WasRunning = true
	prev.UpdatedMs = nowMs
	if changed {
		a.state.StateDirty = true
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// evaluatePendingResumes scans the given terminal addresses (or all mounted panes when addrs is nil)
// after startup/reconnect or a `restarted` event. Any pane that had WasRunning=true before restart
// and is now confirmed at a bare shell (meaning herdr-core did not resume it via OSC 7577) gets a
// PendingResume candidate. In "auto" mode, resumable candidates are stagger-dispatched.
func (a *App) evaluatePendingResumes(ctx context.Context, addrs []string) {
	if a.state == nil || strings.EqualFold(a.cfg.ResumeAgents, "off") {
		return
	}

	filter := make(map[string]bool, len(addrs))
	for _, addr := range addrs {
		if addr != "" {
			filter[addr] = true
		}
	}

	type interrupted struct {
		pane *state.Pane
		term *hc.Terminal
		info programs.Info
		cwd  string
		argv []string // non-nil if exact ID or explicit resume_argv is available
	}

	var candidates []interrupted
	type cwdGroupKey struct {
		agent string
		cwd   string
	}
	ambiguousCounts := make(map[cwdGroupKey]int)

	for _, ws := range a.state.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.TerminalAddr == "" {
					continue
				}
				if len(filter) > 0 && !filter[pane.TerminalAddr] {
					continue
				}
				t := a.state.Terminals[pane.TerminalAddr]
				if t == nil || !t.IsLive() {
					continue
				}
				la := pane.LastAgent
				if la == nil {
					// Fallback: recover resume metadata from hc terminal labels when docs.json
					// lacked LastAgent (e.g. adopted from herdr-app or crashed before doc.set).
					// Never fall back when LastAgent exists with WasRunning=false (clean exit).
					if !pane.AgentSeenLive {
						la = persistedSessionFromLabels(t, pane.LastKnownCwd)
					}
					if la == nil {
						continue
					}
				} else if !la.WasRunning {
					continue
				}
				// M4 fix: if Foreground is not yet known (e.g. initial snapshot right after reboot before
				// herdr-core's first 500ms foreground poll), defer evaluation until the first foreground event.
				if t.Foreground == nil {
					pane.AwaitingRestartForeground = true
					continue
				}
				// Layer 1 check: if herdr-core already resumed the agent via OSC 7577 (non-shell foreground),
				// leave it alone and clear any stale PendingResume.
				if !isTerminalAtBareShell(t) {
					pane.PendingResume = nil
					continue
				}
				// L5 fix: if the shell PID is unchanged, herdr-core never respawned this terminal —
				// the user exited the agent while ship was detached, so clear WasRunning (and any
				// stale ship.resume_* labels) instead of resurrecting. For label-only fallback,
				// also require a known current shell PID proving respawn occurred.
				if pane.LastAgent == nil && t.PID == nil {
					continue
				}
				if la.ShellPID > 0 && t.PID != nil && *t.PID == la.ShellPID {
					if pane.LastAgent != nil {
						pane.LastAgent.WasRunning = false
						a.state.StateDirty = true
					} else {
						a.clearResumeLabelsAsync(pane.TerminalAddr)
					}
					pane.PendingResume = nil
					continue
				}

				info := programs.LookupByName(la.AgentKey)
				if !info.IsAgent || len(info.Run) == 0 {
					info = programs.Info{Key: la.AgentKey, Name: la.AgentKey, Run: []string{la.AgentKey}, IsAgent: true}
				}
				cwd := t.EffectiveCwd()
				if cwd == "" {
					cwd = la.Cwd
				}

				var exactArgv []string
				if len(la.ResumeArgv) > 0 {
					exactArgv = append([]string(nil), la.ResumeArgv...)
				} else if la.SessionID != "" {
					exactArgv = resume.BuildResumeArgv(info.Run, info.ResumeArgs, nil, la.SessionID, false)
				}
				if len(exactArgv) == 0 {
					ambiguousCounts[cwdGroupKey{agent: la.AgentKey, cwd: cwd}]++
				}
				candidates = append(candidates, interrupted{
					pane: pane,
					term: t,
					info: info,
					cwd:  cwd,
					argv: exactArgv,
				})
				if pane.LastAgent == nil {
					pane.LastAgent = la
				}
			}
		}
	}

	if len(candidates) == 0 {
		return
	}

	var autoAddrs []string
	promptCount := 0
	for _, c := range candidates {
		la := c.pane.LastAgent
		if len(c.argv) > 0 {
			c.pane.PendingResume = &state.PendingAgentResume{
				AgentKey:  la.AgentKey,
				AgentName: c.info.Name,
				SessionID: la.SessionID,
				Argv:      c.argv,
				Cwd:       c.cwd,
				ExactID:   true,
			}
			autoAddrs = append(autoAddrs, c.pane.TerminalAddr)
			promptCount++
			continue
		}

		// No exact session ID: only allow --continue / resume --last when this pane is the
		// SOLE interrupted pane for (agent, cwd) so sibling panes never collide.
		count := ambiguousCounts[cwdGroupKey{agent: la.AgentKey, cwd: c.cwd}]
		if count == 1 {
			contArgv := resume.BuildResumeArgv(c.info.Run, nil, c.info.ContinueArgs, "", true)
			if len(contArgv) > 0 {
				c.pane.PendingResume = &state.PendingAgentResume{
					AgentKey:  la.AgentKey,
					AgentName: c.info.Name,
					Argv:      contArgv,
					Cwd:       c.cwd,
					ExactID:   false,
				}
				autoAddrs = append(autoAddrs, c.pane.TerminalAddr)
				promptCount++
				continue
			}
		}

		c.pane.PendingResume = &state.PendingAgentResume{
			AgentKey:  la.AgentKey,
			AgentName: c.info.Name,
			Cwd:       c.cwd,
			NeedsPick: true,
		}
	}

	if strings.EqualFold(a.cfg.ResumeAgents, "auto") && len(autoAddrs) > 0 {
		a.staggerResumePanes(ctx, autoAddrs)
		return
	}

	if promptCount > 0 {
		label := "1 interrupted agent"
		if promptCount > 1 {
			label = fmt.Sprintf("%d interrupted agents", promptCount)
		}
		a.state.SetToast(label+" — run Resume Interrupted Agents in Palette or `ship resume`", false, 5*time.Second)
	}
}

func (a *App) staggerResumePanes(ctx context.Context, addrs []string) {
	if len(addrs) == 0 {
		return
	}
	delay := time.Duration(a.cfg.ResumeDelayMs) * time.Millisecond
	bg := a.bgCtx()
	go func() {
		for i, addr := range addrs {
			if i > 0 && delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-bg.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			addrCopy := addr
			a.post(func() {
				_, _ = a.resumePaneAgent(ctx, addrCopy)
			})
		}
	}()
}

// resumePaneAgent executes the PendingResume command for addr if it is still at a bare shell.
// Returns (true, nil) if dispatched, (false, nil) if nothing to resume, or an error.
func (a *App) resumePaneAgent(ctx context.Context, addr string) (bool, error) {
	if addr == "" || a.state == nil {
		return false, nil
	}
	_, pane, ok := a.state.FindPaneByTerminal(addr)
	if !ok || pane == nil || pane.PendingResume == nil {
		return false, nil
	}
	pr := pane.PendingResume
	if pr.NeedsPick || len(pr.Argv) == 0 {
		return false, fmt.Errorf("%s (%s): multiple panes share %s with no session ID — resume manually", addr, pr.AgentName, pr.Cwd)
	}
	t := a.state.Terminals[addr]
	if !isTerminalAtBareShell(t) {
		// Already running (user typed manually or OSC 7577 resumed it).
		pane.PendingResume = nil
		return false, nil
	}
	cmdLine, err := resume.ShellCommandFromArgv(pr.Argv)
	if err != nil {
		return false, err
	}
	c := a.currentClient()
	if c == nil {
		return false, fmt.Errorf("herdr-core not connected")
	}

	pane.PendingResume = nil
	bg := a.bgCtx()
	go func(targetAddr, line, agentName string) {
		// 65s timeout accommodates herdr-core's default 60s draft_wait pause if the user is typing.
		sctx, cancel := context.WithTimeout(bg, 65*time.Second)
		sendErr := c.SendTerminal(sctx, targetAddr, line, false)
		cancel()
		a.post(func() {
			if sendErr != nil {
				a.state.SetToast(fmt.Sprintf("Resume %s failed: %v", agentName, sendErr), true, 4*time.Second)
			} else {
				a.state.SetToast(fmt.Sprintf("Resumed %s in %s", agentName, targetAddr), false, 2500*time.Millisecond)
			}
			a.markDirty()
		})
	}(addr, cmdLine, pr.AgentName)
	return true, nil
}

// resumeAllPendingAgents resumes all interrupted panes that have a safe PendingResume command.
func (a *App) resumeAllPendingAgents(ctx context.Context) (resumed []string, skipped int) {
	if a.state == nil {
		return nil, 0
	}
	var addrs []string
	for _, ws := range a.state.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.PendingResume == nil {
					continue
				}
				if pane.PendingResume.NeedsPick || len(pane.PendingResume.Argv) == 0 {
					skipped++
					continue
				}
				addrs = append(addrs, pane.TerminalAddr)
			}
		}
	}
	if len(addrs) == 0 {
		if skipped > 0 {
			a.state.SetToast(fmt.Sprintf("%d interrupted pane(s) share a folder without session IDs — resume manually", skipped), false, 4*time.Second)
		} else {
			a.state.SetToast("No interrupted agents to resume", false, 2*time.Second)
		}
		return nil, skipped
	}
	a.staggerResumePanes(ctx, addrs)
	a.state.SetToast(fmt.Sprintf("Resuming %d interrupted agent(s)…", len(addrs)), false, 2500*time.Millisecond)
	return addrs, skipped
}

// persistedSessionFromLabels synthesizes a PersistedAgentSession from hc terminal labels
// (`ship.resume_agent`, `ship.resume_shell_pid`, plus `ship.resume_id` or `ship.resume_argv`)
// when docs.json did not persist LastAgent for the pane.
// Requires a positive `ship.resume_shell_pid` so the L5 unchanged-PID guard reliably rejects
// agents the user exited cleanly while ship was detached.
func persistedSessionFromLabels(t *hc.Terminal, fallbackCwd string) *state.PersistedAgentSession {
	if t == nil || t.Labels == nil {
		return nil
	}
	lblAgent := strings.ToLower(strings.TrimSpace(t.Labels[labelResumeAgent]))
	lblID := strings.TrimSpace(t.Labels[labelResumeID])
	lblArgv := parseResumeArgvLabel(t.Labels[labelResumeArgv])
	if lblAgent == "" || (lblID == "" && len(lblArgv) == 0) {
		return nil
	}
	shellPID64, err := strconv.ParseUint(strings.TrimSpace(t.Labels[labelResumeShellPID]), 10, 32)
	if err != nil || shellPID64 == 0 {
		return nil
	}
	cwd := t.EffectiveCwd()
	if cwd == "" {
		cwd = fallbackCwd
	}
	return &state.PersistedAgentSession{
		AgentKey:   lblAgent,
		SessionID:  lblID,
		ResumeArgv: lblArgv,
		Cwd:        cwd,
		ShellPID:   uint32(shellPID64),
		WasRunning: true,
	}
}

// pendingResumeSummary returns counts of resumable and needs-pick interrupted panes.
func (a *App) pendingResumeSummary() (resumable, needsPick int) {
	if a.state == nil {
		return 0, 0
	}
	for _, ws := range a.state.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.PendingResume == nil {
					continue
				}
				if pane.PendingResume.NeedsPick || len(pane.PendingResume.Argv) == 0 {
					needsPick++
				} else {
					resumable++
				}
			}
		}
	}
	return resumable, needsPick
}
