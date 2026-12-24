package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/resume"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

const (
	labelResumeAgent    = resume.LabelAgent
	labelResumeID       = resume.LabelID
	labelResumeArgv     = resume.LabelArgv
	labelResumeShellPID = resume.LabelShellPID
	labelResumeOwnerPID = resume.LabelOwnerPID
)

type resumeOwnerVerdict struct {
	ownerPID uint32
	fgPID    uint32
	shellPID uint32
	valid    bool
}

func parseUint32Label(raw string) uint32 {
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(v)
}

func hasAnyResumeLabel(t *hc.Terminal) bool {
	if t == nil {
		return false
	}
	return resume.HasAnyLabel(t.Labels)
}

func clearLocalResumeLabels(t *hc.Terminal) {
	if t == nil || t.Labels == nil {
		return
	}
	for _, k := range resume.AllLabelKeys {
		delete(t.Labels, k)
	}
}

func isRemoteTerminalAddr(addr string) bool {
	return strings.IndexByte(addr, '/') > 0
}

func isShellProcessArgv(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := strings.TrimPrefix(strings.ToLower(filepath.Base(argv[0])), "-")
	return programs.IsShellCommand(base)
}

func normalizeArgvToken(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimLeft(s, "-")
	for _, ext := range []string{".exe", ".js", ".mjs", ".cjs", ".ts"} {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	return s
}

func isInterpreterExec(base string) bool {
	switch strings.ToLower(base) {
	case "env", "node", "nodejs", "bun", "deno", "npx", "tsx", "python", "python3":
		return true
	}
	return false
}

func lookupAgentFromToken(tok string, checkParentDir bool) (programs.Info, bool) {
	if info := programs.LookupByName(normalizeArgvToken(tok)); info.IsAgent && info.Key != "" && info.Key != "agent" {
		return info, true
	}
	if checkParentDir && strings.ContainsAny(tok, "/\\") {
		dir := filepath.Dir(tok)
		if dir != "" && dir != "." && dir != "/" {
			parent := filepath.Base(dir)
			if info := programs.LookupByName(normalizeArgvToken(parent)); info.IsAgent && info.Key != "" && info.Key != "agent" {
				return info, true
			}
			// Also check grandparent for layouts like .../codex/bin/cli.js.
			grand := filepath.Base(filepath.Dir(dir))
			if grand != "" && grand != "." && grand != "/" {
				if info := programs.LookupByName(normalizeArgvToken(grand)); info.IsAgent && info.Key != "" && info.Key != "agent" {
					return info, true
				}
			}
		}
		// Match scoped/nested package-install roots (e.g. node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js).
		if resolved := programs.Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "node", Argv: []string{"node", tok}}}); resolved.IsAgent && resolved.Key != "" && resolved.Key != "agent" {
			return resolved, true
		}
	}
	return programs.Info{}, false
}

// isNestedSubagentArgv reports whether argv looks like a one-shot/nested non-interactive
// agent sub-invocation (e.g. `claude -p`, `/usr/local/bin/claude --print`,
// `/opt/homebrew/bin/codex exec`, `node .../codex/bin/codex.js exec`, `/usr/bin/gemini -p`).
func isNestedSubagentArgv(argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	agentIdx := -1
	agentKey := ""
	wrappedByInterp := false
	for i := 0; i < len(argv) && i < 8; i++ {
		tok := argv[i]
		if tok == "" {
			continue
		}
		if wrappedByInterp && (strings.HasPrefix(tok, "-") || strings.Contains(tok, "=")) {
			continue
		}
		if info, ok := lookupAgentFromToken(tok, wrappedByInterp); ok {
			agentIdx = i
			agentKey = info.Key
			break
		}
		if isInterpreterExec(normalizeArgvToken(tok)) {
			wrappedByInterp = true
			continue
		}
		// Non-interpreter, non-agent executable: not a nested sub-agent.
		break
	}
	if agentIdx < 0 || agentIdx+1 >= len(argv) {
		return false
	}
	rest := argv[agentIdx+1:]
	switch agentKey {
	case "claude":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "-p" || arg == "--print" || strings.HasPrefix(arg, "--print=") {
				return true
			}
		}
	case "codex":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			return arg == "exec"
		}
	case "antigravity", "gemini":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "-p" || arg == "--prompt" || strings.HasPrefix(arg, "--prompt=") {
				return true
			}
		}
	case "pi":
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "--" {
				break
			}
			if arg == "-p" || arg == "--print" || strings.HasPrefix(arg, "--print=") || arg == "--no-session" {
				return true
			}
			if arg == "--mode" && i+1 < len(rest) {
				m := strings.ToLower(strings.TrimSpace(rest[i+1]))
				if m == "json" || m == "rpc" {
					return true
				}
				i++
				continue
			}
			if val, ok := strings.CutPrefix(arg, "--mode="); ok {
				m := strings.ToLower(strings.TrimSpace(val))
				if m == "json" || m == "rpc" {
					return true
				}
			}
		}
	}
	return false
}

// ownerPIDMatchesForeground reports whether ownerPID belongs to the live foreground agent's
// process lineage (exact match, non-shell descendant that is not a nested sub-agent, or
// wrapper ancestor strictly below shellPID).
func ownerPIDMatchesForeground(ownerPID, fgPID, shellPID uint32, inspect func(uint32) (uint32, []string, bool)) bool {
	if ownerPID == 0 || fgPID == 0 {
		return false
	}
	if ownerPID == fgPID {
		return true
	}
	if inspect == nil {
		return false
	}

	const maxHops = 32

	// 1. Descendant check: walk up from ownerPID toward fgPID without crossing a shell
	// wrapper (which indicates a tool command / nested sub-agent spawned by the agent).
	if ppid, argv, ok := inspect(ownerPID); ok {
		if isNestedSubagentArgv(argv) {
			return false
		}
		cur := ppid
		visited := make(map[uint32]struct{}, 8)
		visited[ownerPID] = struct{}{}
		for hop := 0; hop < maxHops && cur > 1; hop++ {
			if cur == fgPID {
				return true
			}
			if shellPID > 0 && cur == shellPID {
				break
			}
			if _, seen := visited[cur]; seen {
				break
			}
			visited[cur] = struct{}{}
			nextPPID, curArgv, cok := inspect(cur)
			if !cok || isShellProcessArgv(curArgv) {
				break
			}
			cur = nextPPID
		}
	}

	// 2. Ancestor check: walk up from fgPID toward ownerPID, stopping strictly below shellPID
	// so sibling panes sharing herdr-core/systemd are never treated as ancestors.
	cur := fgPID
	visited := make(map[uint32]struct{}, 8)
	for hop := 0; hop < maxHops && cur > 1; hop++ {
		if _, seen := visited[cur]; seen {
			break
		}
		visited[cur] = struct{}{}
		ppid, _, ok := inspect(cur)
		if !ok || ppid <= 1 || (shellPID > 0 && ppid == shellPID) {
			break
		}
		if ppid == ownerPID {
			return true
		}
		cur = ppid
	}
	return false
}

// foregroundConfirmedNoAgentAncestor walks up from t.Foreground.PID to shellPID and returns
// true ONLY on positive evidence that the foreground process is descended from shellPID with
// no live non-nested coding agent in between. Any failure to inspect the foreground or an
// ancestor, missing shell/foreground PID, cycle, cur<=1, or maxHops returns false ("unknown,
// keep") so short process-exit races cannot wipe a live agent's exact Layer 2 resume record.
func (a *App) foregroundConfirmedNoAgentAncestor(t *hc.Terminal, shellPID uint32) bool {
	if t == nil || t.Foreground == nil || t.Foreground.PID == 0 || shellPID == 0 {
		return false
	}
	fgPID := t.Foreground.PID
	if fgPID == shellPID {
		return false
	}
	inspect := inspectLocalProcess
	if a != nil && a.procInspectFn != nil {
		inspect = a.procInspectFn
	}
	ppid, _, ok := inspect(fgPID)
	if !ok {
		return false
	}
	if ppid == shellPID {
		return true
	}
	const maxHops = 32
	cur := ppid
	visited := make(map[uint32]struct{}, 8)
	visited[fgPID] = struct{}{}
	for hop := 0; hop < maxHops && cur > 1; hop++ {
		if cur == shellPID {
			return true
		}
		if _, seen := visited[cur]; seen {
			return false
		}
		visited[cur] = struct{}{}
		nextPPID, curArgv, cok := inspect(cur)
		if !cok {
			return false
		}
		if len(curArgv) > 0 {
			cand := &hc.Terminal{Foreground: &hc.Foreground{Name: filepath.Base(curArgv[0]), Argv: curArgv}}
			if info := programs.Resolve(cand); info.IsAgent && info.Key != "" && info.Key != "agent" && !isNestedSubagentArgv(curArgv) {
				return false
			}
		}
		cur = nextPPID
	}
	return false
}

func (a *App) validateResumeLabelsForLivePane(addr string, t *hc.Terminal, lblShellPID, lblOwnerPID uint32) bool {
	if t == nil || t.Foreground == nil {
		return false
	}
	var shellPID uint32
	if t.PID != nil && *t.PID > 0 {
		shellPID = *t.PID
	}
	if shellPID > 0 && lblShellPID > 0 && lblShellPID != shellPID {
		return false
	}
	if isRemoteTerminalAddr(addr) {
		return true
	}
	if t.Foreground.PID == 0 {
		// Foreground PID unavailable (e.g. synthetic test fixture without OS PIDs).
		return true
	}
	if lblOwnerPID == 0 {
		return false
	}
	fgPID := t.Foreground.PID
	if lblOwnerPID == fgPID {
		return true
	}
	if a != nil && addr != "" && a.resumeOwnerCache != nil {
		if v, ok := a.resumeOwnerCache[addr]; ok && v.ownerPID == lblOwnerPID && v.fgPID == fgPID && v.shellPID == shellPID {
			return v.valid
		}
	}
	inspect := inspectLocalProcess
	if a != nil && a.procInspectFn != nil {
		inspect = a.procInspectFn
	}
	valid := ownerPIDMatchesForeground(lblOwnerPID, fgPID, shellPID, inspect)
	if a != nil && addr != "" {
		if a.resumeOwnerCache == nil {
			a.resumeOwnerCache = make(map[string]resumeOwnerVerdict)
		}
		a.resumeOwnerCache[addr] = resumeOwnerVerdict{
			ownerPID: lblOwnerPID,
			fgPID:    fgPID,
			shellPID: shellPID,
			valid:    valid,
		}
	}
	return valid
}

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
	if addr == "" {
		return
	}
	if a.clearResumeLabelsFn != nil {
		a.clearResumeLabelsFn(addr)
		return
	}
	c := a.currentClient()
	if c == nil {
		return
	}
	bg := a.bgCtx()
	go func(target string) {
		lctx, cancel := context.WithTimeout(bg, 3*time.Second)
		clearMap := make(map[string]string, len(resume.AllLabelKeys))
		for _, k := range resume.AllLabelKeys {
			clearMap[k] = ""
		}
		_ = c.LabelTerminal(lctx, target, clearMap)
		cancel()
	}(addr)
}

// clearPaneResumeMetadata clears LastAgent, PendingResume, and all hc ship.resume_* labels
// for the given terminal address (or the focused pane when addr is empty).
func (a *App) clearPaneResumeMetadata(addr string) (string, error) {
	if a.state == nil {
		return "", fmt.Errorf("state not initialized")
	}
	var pane *state.Pane
	if addr == "" {
		_, _, pane = a.state.FocusedPane()
		if pane == nil || pane.TerminalAddr == "" {
			return "", fmt.Errorf("no focused pane")
		}
		addr = pane.TerminalAddr
	} else {
		var ok bool
		_, pane, ok = a.state.FindPaneByTerminal(addr)
		if !ok || pane == nil {
			return "", fmt.Errorf("terminal %q not found in any pane", addr)
		}
	}
	pane.LastAgent = nil
	pane.PendingResume = nil
	pane.AgentSeenLive = false
	pane.AwaitingRestartForeground = false
	delete(a.resumeOwnerCache, addr)
	a.state.StateDirty = true
	if t := a.state.Terminals[addr]; t != nil {
		clearLocalResumeLabels(t)
	}
	a.clearResumeLabelsAsync(addr)
	return addr, nil
}

// clearAllResumeMetadata clears resume metadata and hc ship.resume_* labels for every pane
// that currently holds LastAgent, PendingResume, or any ship.resume_* label.
func (a *App) clearAllResumeMetadata() []string {
	if a.state == nil {
		return nil
	}
	var cleared []string
	for _, ws := range a.state.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.TerminalAddr == "" {
					continue
				}
				t := a.state.Terminals[pane.TerminalAddr]
				if pane.LastAgent == nil && pane.PendingResume == nil && !hasAnyResumeLabel(t) {
					continue
				}
				pane.LastAgent = nil
				pane.PendingResume = nil
				pane.AgentSeenLive = false
				pane.AwaitingRestartForeground = false
				delete(a.resumeOwnerCache, pane.TerminalAddr)
				a.state.StateDirty = true
				clearLocalResumeLabels(t)
				a.clearResumeLabelsAsync(pane.TerminalAddr)
				cleared = append(cleared, pane.TerminalAddr)
			}
		}
	}
	return cleared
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
	var lblShellPID, lblOwnerPID uint32
	if t.Labels != nil {
		lblAgent = strings.ToLower(strings.TrimSpace(t.Labels[labelResumeAgent]))
		lblID = strings.TrimSpace(t.Labels[labelResumeID])
		lblArgv = parseResumeArgvLabel(t.Labels[labelResumeArgv])
		lblShellPID = parseUint32Label(t.Labels[labelResumeShellPID])
		lblOwnerPID = parseUint32Label(t.Labels[labelResumeOwnerPID])
	}

	// 2. If Foreground is unknown (nil), wait — never treat unknown foreground as a clean exit.
	if t.Foreground == nil {
		return
	}

	var shellPID uint32
	if t.PID != nil && *t.PID > 0 {
		shellPID = *t.PID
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
			if hasAnyResumeLabel(t) {
				clearLocalResumeLabels(t)
				a.clearResumeLabelsAsync(addr)
			}
			return
		}
		// If this pane is currently NeedsPick and its own exact session evidence just arrived
		// via labels (not belonging to the current shell), safely upgrade ONLY this pane to its
		// exact resume argv. Never blindly overwrite LastAgent from foreign/stale labels at a bare shell.
		if pane.PendingResume != nil && pane.PendingResume.NeedsPick &&
			lblAgent != "" && (lblID != "" || len(lblArgv) > 0) &&
			labelMatchesAgent(lblAgent, lblArgv, pane.PendingResume.AgentKey) &&
			(shellPID == 0 || lblShellPID == 0 || lblShellPID != shellPID) {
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
					LabelOnly: pane.PendingResume.LabelOnly,
				}
				if pane.LastAgent != nil && pane.LastAgent.AgentKey == pane.PendingResume.AgentKey {
					prev := pane.LastAgent
					changed := (lblID != "" && (prev.SessionID != lblID || prev.SessionSource != state.SessionSourceLabel)) ||
						(len(lblArgv) > 0 && !slicesEqual(prev.ResumeArgv, lblArgv)) ||
						(cwd != "" && prev.Cwd != cwd)
					if changed {
						if lblID != "" {
							prev.SessionID = lblID
							prev.SessionSource = state.SessionSourceLabel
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
	} else if lblAgent != "" && a.validateResumeLabelsForLivePane(addr, t, lblShellPID, lblOwnerPID) {
		agentKey = lblAgent
		if info := programs.LookupByName(lblAgent); info.IsAgent {
			prog = info
		}
	}
	if agentKey == "" {
		// If we previously observed a live agent in this pane (or live ship.resume_* labels exist),
		// clear only on positive evidence that the current non-agent foreground process reached
		// shellPID with no live agent ancestor in between (never clear on inspect races or unknown lineage).
		if (pane.AgentSeenLive || hasAnyResumeLabel(t)) && !isRemoteTerminalAddr(addr) && a.foregroundConfirmedNoAgentAncestor(t, shellPID) {
			pane.AgentSeenLive = false
			if pane.LastAgent != nil && pane.LastAgent.WasRunning {
				pane.LastAgent.WasRunning = false
				pane.LastAgent.UpdatedMs = nowMs
				a.state.StateDirty = true
			}
			pane.PendingResume = nil
			if hasAnyResumeLabel(t) {
				clearLocalResumeLabels(t)
				a.clearResumeLabelsAsync(addr)
			}
		}
		return
	}

	// Agent is actively running — mark observed live and clear any pending resume.
	// Note: never upgrade NeedsPick siblings in the same (agent, cwd) to --continue when a
	// pane starts/resumes here, because --continue targets the most recent conversation in cwd
	// (which is now this sibling's active session) and would collide.
	pane.AgentSeenLive = true
	pane.AwaitingRestartForeground = false
	pane.PendingResume = nil

	// gh#48 (a): Self-heal stale/foreign labels from an earlier shell that name a different agent.
	// This cannot race the running agent's own hook, which stamps the current shell PID.
	labelsMatch := labelMatchesAgent(lblAgent, lblArgv, agentKey)
	shellPIDMismatch := shellPID > 0 && lblShellPID > 0 && lblShellPID != shellPID
	if !labelsMatch && (lblAgent != "" || len(lblArgv) > 0) && shellPIDMismatch {
		clearLocalResumeLabels(t)
		a.clearResumeLabelsAsync(addr)
	}

	// gh#48 (b)+(c): Only adopt ship.resume_id / ship.resume_argv when the labels match this agent
	// AND pass shell-PID + local owner-PID process-lineage validation.
	labelsPresent := lblAgent != "" || lblID != "" || len(lblArgv) > 0
	labelsTrusted := labelsMatch && a.validateResumeLabelsForLivePane(addr, t, lblShellPID, lblOwnerPID)
	// Labels that match this agent and shell PID but fail owner-PID validation (e.g. pre-upgrade
	// labels missing ship.resume_owner_pid, or a nested `claude -p` overwriting labels) are
	// neither adopted nor allowed to wipe a previously verified SessionID on this pane.
	labelsOwnerOnlyRejected := labelsMatch && !shellPIDMismatch && labelsPresent && !labelsTrusted

	argvID := ""
	if len(t.Foreground.Argv) > 0 && len(prog.ResumeArgs) > 0 {
		argvID = resume.ExtractSessionIDFromArgv(prog.ResumeArgs, t.Foreground.Argv)
	}
	if argvID == "" && len(t.Argv) > 0 && len(prog.ResumeArgs) > 0 {
		argvID = resume.ExtractSessionIDFromArgv(prog.ResumeArgs, t.Argv)
	}

	sessionID := ""
	sessionSource := ""
	var matchedLblArgv []string
	if labelsTrusted && (lblID != "" || len(lblArgv) > 0) {
		matchedLblArgv = lblArgv
		if lblID != "" {
			sessionID = lblID
			sessionSource = state.SessionSourceLabel
		} else if argvID != "" {
			sessionID = argvID
			sessionSource = state.SessionSourceArgv
		}
	} else if argvID != "" {
		sessionID = argvID
		sessionSource = state.SessionSourceArgv
	}

	prev := pane.LastAgent
	// Drop a previously persisted label-derived SessionID/ResumeArgv when labels are absent,
	// name a different agent, or carry a different shell PID (and live argv has no session ID).
	dropStaleLabelSession := sessionID == "" && !labelsOwnerOnlyRejected && prev != nil && prev.AgentKey == agentKey &&
		(prev.SessionID != "" || len(prev.ResumeArgv) > 0) && prev.SessionSource != state.SessionSourceArgv
	dropStaleResumeArgv := len(matchedLblArgv) == 0 && !labelsOwnerOnlyRejected && prev != nil && prev.AgentKey == agentKey && len(prev.ResumeArgv) > 0

	changed := prev == nil ||
		prev.AgentKey != agentKey ||
		!prev.WasRunning ||
		dropStaleLabelSession ||
		dropStaleResumeArgv ||
		(sessionID != "" && (prev.SessionID != sessionID || prev.SessionSource != sessionSource)) ||
		(len(matchedLblArgv) > 0 && !slicesEqual(prev.ResumeArgv, matchedLblArgv)) ||
		(cwd != "" && prev.Cwd != cwd) ||
		(shellPID > 0 && prev.ShellPID != shellPID)

	if prev == nil {
		prev = &state.PersistedAgentSession{}
		pane.LastAgent = prev
	}
	if prev.AgentKey != agentKey {
		// Switched to a different agent in the same pane: drop stale session ID/argv from prior agent.
		prev.SessionID = ""
		prev.SessionSource = ""
		prev.ResumeArgv = nil
	}
	prev.AgentKey = agentKey
	if dropStaleLabelSession {
		prev.SessionID = ""
		prev.SessionSource = ""
		prev.ResumeArgv = nil
	} else if dropStaleResumeArgv {
		prev.ResumeArgv = nil
	}
	if sessionID != "" {
		prev.SessionID = sessionID
		prev.SessionSource = sessionSource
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
// PendingResume candidate. In "auto" mode, resumable candidates backed by saved LastAgent are
// stagger-dispatched; label-only candidates always prompt and display the exact command.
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
		pane      *state.Pane
		term      *hc.Terminal
		la        *state.PersistedAgentSession
		info      programs.Info
		cwd       string
		argv      []string // non-nil if exact ID or explicit resume_argv is available
		labelOnly bool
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
				labelOnly := false
				if la == nil {
					// Fallback: recover resume metadata from hc terminal labels when docs.json
					// lacked LastAgent (e.g. adopted from herdr-app or crashed before doc.set).
					// Never fall back when LastAgent exists with WasRunning=false (clean exit).
					if !pane.AgentSeenLive {
						la = persistedSessionFromLabels(t, pane.LastKnownCwd)
						labelOnly = la != nil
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
				if labelOnly && t.PID == nil {
					continue
				}
				if la.ShellPID > 0 && t.PID != nil && *t.PID == la.ShellPID {
					if pane.LastAgent != nil {
						pane.LastAgent.WasRunning = false
						a.state.StateDirty = true
					} else {
						clearLocalResumeLabels(t)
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
					pane:      pane,
					term:      t,
					la:        la,
					info:      info,
					cwd:       cwd,
					argv:      exactArgv,
					labelOnly: labelOnly,
				})
			}
		}
	}

	if len(candidates) == 0 {
		return
	}

	var autoAddrs []string
	var labelOnlyCmds []string
	promptCount := 0
	for _, c := range candidates {
		la := c.la
		if len(c.argv) > 0 {
			c.pane.PendingResume = &state.PendingAgentResume{
				AgentKey:  la.AgentKey,
				AgentName: c.info.Name,
				SessionID: la.SessionID,
				Argv:      c.argv,
				Cwd:       c.cwd,
				ExactID:   true,
				LabelOnly: c.labelOnly,
			}
			// gh#48 (d): In auto mode, never auto-launch from label-only evidence;
			// always fall back to prompting and showing the exact command.
			if c.labelOnly {
				cmdLine, err := resume.ShellCommandFromArgv(c.argv)
				if err != nil || cmdLine == "" {
					cmdLine = strings.Join(c.argv, " ")
				}
				labelOnlyCmds = append(labelOnlyCmds, fmt.Sprintf("%s: %s", c.pane.TerminalAddr, cmdLine))
			} else {
				autoAddrs = append(autoAddrs, c.pane.TerminalAddr)
			}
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
					LabelOnly: c.labelOnly,
				}
				if c.labelOnly {
					cmdLine, err := resume.ShellCommandFromArgv(contArgv)
					if err != nil || cmdLine == "" {
						cmdLine = strings.Join(contArgv, " ")
					}
					labelOnlyCmds = append(labelOnlyCmds, fmt.Sprintf("%s: %s", c.pane.TerminalAddr, cmdLine))
				} else {
					autoAddrs = append(autoAddrs, c.pane.TerminalAddr)
				}
				promptCount++
				continue
			}
		}

		c.pane.PendingResume = &state.PendingAgentResume{
			AgentKey:  la.AgentKey,
			AgentName: c.info.Name,
			Cwd:       c.cwd,
			NeedsPick: true,
			LabelOnly: c.labelOnly,
		}
	}

	isAuto := strings.EqualFold(a.cfg.ResumeAgents, "auto")
	if isAuto && len(autoAddrs) > 0 {
		a.staggerResumePanes(ctx, autoAddrs)
	}
	if len(labelOnlyCmds) > 0 && isAuto {
		if len(labelOnlyCmds) == 1 {
			a.state.SetToast("Confirm label-only resume ("+labelOnlyCmds[0]+") — run `ship resume` or Palette", false, 7*time.Second)
		} else {
			a.state.SetToast(fmt.Sprintf("%d label-only resumes need confirmation (%s; +%d more) — run `ship resume` or Palette", len(labelOnlyCmds), labelOnlyCmds[0], len(labelOnlyCmds)-1), false, 7*time.Second)
		}
		return
	}
	if isAuto && len(autoAddrs) > 0 {
		return
	}

	if promptCount > 0 {
		if len(labelOnlyCmds) == 1 && promptCount == 1 {
			a.state.SetToast("Interrupted agent ("+labelOnlyCmds[0]+") — run `ship resume` or Palette", false, 6*time.Second)
			return
		}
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
	if a.staggerResumeFn != nil {
		a.staggerResumeFn(append([]string(nil), addrs...))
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
				a.reportRuntimeError("resume", fmt.Sprintf("Resume %s failed: %v", agentName, sendErr), sendErr, 4*time.Second)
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
	source := ""
	if lblID != "" {
		source = state.SessionSourceLabel
	}
	return &state.PersistedAgentSession{
		AgentKey:      lblAgent,
		SessionID:     lblID,
		SessionSource: source,
		ResumeArgv:    lblArgv,
		Cwd:           cwd,
		ShellPID:      uint32(shellPID64),
		WasRunning:    true,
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
