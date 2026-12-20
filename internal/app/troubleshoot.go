package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

const troubleshootTabName = "Troubleshoot"

// BuildTroubleshootArgv builds direct argv for launching agent in a private local
// ship-diag-* directory with zero shell interpolation, honoring PromptFlag when set.
func BuildTroubleshootArgv(agent programs.Info) []string {
	if len(agent.Run) == 0 {
		return nil
	}
	return programs.AppendTaskPrompt(agent.Run, diag.TroubleshootPrompt())
}

func (a *App) detectLocalTroubleshootAgents() []programs.Info {
	if a.troubleshootDetect != nil {
		return a.troubleshootDetect()
	}
	all := programs.TroubleshootAgents()
	installed := programs.DetectLocalInstalled(all)
	out := make([]programs.Info, 0, len(installed))
	for _, ag := range all {
		if installed[ag.Key] {
			out = append(out, ag)
		}
	}
	return out
}

func (a *App) activeLocalPaneDirs() map[string]bool {
	if a == nil || a.state == nil {
		return nil
	}
	dirs := make(map[string]bool)
	for addr, t := range a.state.Terminals {
		if t == nil || strings.Contains(addr, "/") {
			continue
		}
		if cwd := strings.TrimSpace(t.Cwd); cwd != "" {
			dirs[filepath.Clean(cwd)] = true
		}
		if eff := strings.TrimSpace(t.EffectiveCwd()); eff != "" {
			dirs[filepath.Clean(eff)] = true
		}
	}
	for _, ws := range a.state.Workspaces {
		if ws == nil || ws.Machine != "" || strings.TrimSpace(ws.Cwd) == "" {
			continue
		}
		dirs[filepath.Clean(ws.Cwd)] = true
	}
	return dirs
}

func matchTroubleshootAgent(agents []programs.Info, query string) (programs.Info, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return programs.Info{}, false
	}
	for _, ag := range agents {
		if strings.EqualFold(ag.Key, q) || strings.EqualFold(ag.Name, q) {
			return ag, true
		}
		if len(ag.Run) > 0 && strings.EqualFold(filepath.Base(ag.Run[0]), q) {
			return ag, true
		}
	}
	return programs.Info{}, false
}

// startTroubleshootFromReport resolves locally installed coding agents and either
// shows a guidance toast (0 installed), launches directly (1 installed or explicit
// requestedAgent), or opens the inline agent picker inside ModalReport (>1 installed).
func (a *App) startTroubleshootFromReport(ctx context.Context, m *state.ModalState, requestedAgent string) error {
	if m == nil || m.Report == nil {
		return fmt.Errorf("report modal is not open")
	}
	r := m.Report
	r.ConfirmAction = ""
	r.EditingTitle = false
	r.Error = ""

	installed := a.detectLocalTroubleshootAgents()
	if len(installed) == 0 {
		msg := "No local coding agent CLI detected — use Copy, Browser, or gh"
		r.Error = msg
		a.state.SetToast(msg, true, 4500*time.Millisecond)
		return fmt.Errorf("%s", msg)
	}

	if req := strings.TrimSpace(requestedAgent); req != "" {
		ag, ok := matchTroubleshootAgent(installed, req)
		if !ok {
			avail := make([]string, 0, len(installed))
			for _, x := range installed {
				avail = append(avail, x.Key)
			}
			msg := fmt.Sprintf("local agent %q not found (installed: %s)", req, strings.Join(avail, ", "))
			r.Error = msg
			a.state.SetToast(msg, true, 4500*time.Millisecond)
			return fmt.Errorf("%s", msg)
		}
		return a.launchTroubleshootAgent(ctx, m, ag)
	}

	if len(installed) == 1 {
		return a.launchTroubleshootAgent(ctx, m, installed[0])
	}

	opts := make([]state.ReportAgentOption, 0, len(installed))
	for _, ag := range installed {
		bin := ag.Key
		if len(ag.Run) > 0 && ag.Run[0] != "" {
			bin = ag.Run[0]
		}
		opts = append(opts, state.ReportAgentOption{
			Key:  ag.Key,
			Name: ag.Name,
			Bin:  bin,
		})
	}
	r.Agents = opts
	r.AgentSelected = 0
	r.PickingAgent = true
	a.markDirty()
	return nil
}

func (a *App) launchSelectedTroubleshootAgent(ctx context.Context, m *state.ModalState, idx int) {
	if m == nil || m.Report == nil || !m.Report.PickingAgent {
		return
	}
	r := m.Report
	if idx < 0 || idx >= len(r.Agents) {
		return
	}
	key := r.Agents[idx].Key
	installed := a.detectLocalTroubleshootAgents()
	ag, ok := matchTroubleshootAgent(installed, key)
	if !ok {
		r.PickingAgent = false
		r.Error = fmt.Sprintf("agent %q is no longer available", key)
		a.state.SetToast(r.Error, true, 4*time.Second)
		return
	}
	_ = a.launchTroubleshootAgent(ctx, m, ag)
}

// launchTroubleshootAgent prepares a private 0700 ship-diag-* folder with diagnostics.md
// and BRIEF.md (both 0600) and spawns the selected coding agent strictly on the local
// machine (machine == "") in a new "Troubleshoot" tab with zero shell interpolation.
func (a *App) launchTroubleshootAgent(ctx context.Context, m *state.ModalState, agent programs.Info) error {
	if m == nil || m.Report == nil {
		return fmt.Errorf("report modal is not open")
	}
	r := m.Report
	argv := BuildTroubleshootArgv(agent)
	if len(argv) == 0 {
		err := fmt.Errorf("agent %q has no launch command", agent.Key)
		r.Error = err.Error()
		a.state.SetToast(err.Error(), true, 4*time.Second)
		return err
	}

	diagDir, err := diag.PrepareTroubleshootDirExcluding(a.troubleshootBaseDir, r.Markdown, a.activeLocalPaneDirs())
	if err != nil {
		r.Error = diag.Scrub(err.Error())
		a.reportRuntimeError("troubleshoot", "Troubleshoot setup failed: "+r.Error, nil, 4500*time.Millisecond)
		return err
	}

	if a.troubleshootSpawnFn != nil {
		if err := a.troubleshootSpawnFn(diagDir, "", troubleshootTabName, argv); err != nil {
			_ = os.RemoveAll(diagDir)
			r.Error = diag.Scrub(err.Error())
			a.reportRuntimeError("troubleshoot", "Troubleshoot launch failed: "+r.Error, nil, 4500*time.Millisecond)
			return err
		}
		a.state.Modal = nil
		a.state.SetToast(fmt.Sprintf("Launched %s troubleshoot session (%s)", agent.Name, filepath.Base(diagDir)), false, 5*time.Second)
		return nil
	}

	// Always confine troubleshooting to the local machine (machine == "").
	// Prefer the active workspace if it is local; otherwise pick the first local workspace;
	// if only remote SSH workspaces exist, create a dedicated local workspace.
	targetWSIdx := -1
	if cur := a.state.CurrentWorkspace(); cur != nil && cur.Machine == "" {
		targetWSIdx = a.state.ActiveWorkspace
	} else {
		for i, ws := range a.state.Workspaces {
			if ws != nil && ws.Machine == "" {
				targetWSIdx = i
				break
			}
		}
	}

	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	var spaceID string
	if targetWSIdx >= 0 {
		ws := a.state.Workspaces[targetWSIdx]
		if ws.SourceSpaceID == "" {
			ws.SourceSpaceID = a.state.NewSharedSpaceID("")
		}
		spaceID = ws.SourceSpaceID
	} else {
		spaceID = a.state.NewSharedSpaceID("")
	}
	tabID := a.state.NewSharedTabID("")

	// Explicitly pass machine="" (local-only) and diagDir as cwd.
	t, err := a.spawnTerminalFor(ctx, diagDir, "", spaceID, tabID, argv, "", cols, rows)
	if err != nil {
		_ = os.RemoveAll(diagDir)
		r.Error = diag.Scrub(err.Error())
		a.reportRuntimeError("troubleshoot", "Troubleshoot launch failed: "+r.Error, nil, 4500*time.Millisecond)
		return err
	}

	if targetWSIdx >= 0 {
		a.state.SwitchWorkspace(targetWSIdx)
		tab, _ := a.state.AddTab(targetWSIdx, troubleshootTabName, t.Address)
		if tab != nil {
			tab.SourceTabID = tabID
		}
	} else {
		ws, tab, _ := a.state.AddWorkspace(troubleshootTabName, diagDir, "", t.Address)
		if ws != nil {
			ws.SourceSpaceID = spaceID
		}
		if tab != nil {
			tab.Name = troubleshootTabName
			tab.SourceTabID = tabID
		}
	}

	a.state.Modal = nil
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
	a.state.SetToast(fmt.Sprintf("Launched %s troubleshoot session (%s)", agent.Name, filepath.Base(diagDir)), false, 5*time.Second)
	return nil
}
