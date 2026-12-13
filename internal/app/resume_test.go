package app

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func newTestAppForResume(t *testing.T) *App {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	t.Cleanup(func() { sim.Fini() })
	sim.SetSize(100, 30)
	a := New(sim, nil, Options{})
	a.cfg = config.Default()
	return a
}

func TestAgentResumeTrackingAndCleanExitClearsWasRunning(t *testing.T) {
	a := newTestAppForResume(t)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/repo",
		Foreground: &hc.Foreground{
			Name: "claude",
			Argv: []string{"claude", "--resume", "sess-abc-123"},
			Cwd:  "/srv/repo",
		},
	}

	// 1. Live agent updates LastAgent with scraped session ID, WasRunning=true, and AgentSeenLive=true.
	a.updatePaneAgentSession("t1")
	_, pane, ok := a.state.FindPaneByTerminal("t1")
	if !ok || pane.LastAgent == nil {
		t.Fatalf("expected LastAgent recorded on pane, got %+v", pane)
	}
	if pane.LastAgent.AgentKey != "claude" || pane.LastAgent.SessionID != "sess-abc-123" || !pane.LastAgent.WasRunning || !pane.AgentSeenLive {
		t.Fatalf("unexpected LastAgent/AgentSeenLive: %+v live=%v", pane.LastAgent, pane.AgentSeenLive)
	}

	// 2. Clean exit back to bare bash while live clears WasRunning so it won't resurrect on later restart.
	a.state.Terminals["t1"].Foreground = &hc.Foreground{
		Name: "bash",
		Argv: []string{"/usr/bin/bash"},
		Cwd:  "/srv/repo",
	}
	a.updatePaneAgentSession("t1")
	if pane.LastAgent.WasRunning || pane.AgentSeenLive {
		t.Fatalf("expected clean exit to bare shell to clear WasRunning & AgentSeenLive, got %+v live=%v", pane.LastAgent, pane.AgentSeenLive)
	}

	// 3. Evaluate pending resumes -> should NOT create PendingResume since WasRunning is false.
	a.evaluatePendingResumes(context.Background(), nil)
	if pane.PendingResume != nil {
		t.Fatalf("expected no PendingResume after clean exit, got %+v", pane.PendingResume)
	}
}

func TestEvaluatePendingResumesExactIDSolePaneAndMultiPaneCollisionGuard(t *testing.T) {
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"

	// Workspace 1: 3 sibling panes sharing /srv/ship (like t5s, t5t, t5w).
	// t1 has an exact session ID; t2 and t3 have NO session ID -> t2 & t3 must NOT collide on --continue!
	a.state.AddWorkspace("ship", "/srv/ship", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	p3 := a.state.SplitFocusedPane(layout.SplitVertical, "t3")

	// Workspace 2: sole pane t4 in /srv/other with no session ID -> safe to use --continue!
	a.state.AddWorkspace("other", "/srv/other", "", "t4")

	// Workspace 3: t5 already resumed by herdr-core via OSC 7577 (running claude, not bare shell) -> Layer 2 skips!
	a.state.AddWorkspace("native", "/srv/native", "", "t5")

	for _, addr := range []string{"t1", "t2", "t3"} {
		a.state.Terminals[addr] = &hc.Terminal{
			Address:    addr,
			State:      "live",
			Cwd:        "/srv/ship",
			Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		}
	}
	a.state.Terminals["t4"] = &hc.Terminal{
		Address:    "t4",
		State:      "live",
		Cwd:        "/srv/other",
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/other"},
	}
	a.state.Terminals["t5"] = &hc.Terminal{
		Address:    "t5",
		State:      "live",
		Cwd:        "/srv/native",
		Foreground: &hc.Foreground{Name: "claude", Argv: []string{"claude", "--resume", "nat-1"}, Cwd: "/srv/native"},
	}

	_, p1, _ := a.state.FindPaneByTerminal("t1")
	_, p4, _ := a.state.FindPaneByTerminal("t4")
	_, p5, _ := a.state.FindPaneByTerminal("t5")

	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "antigravity", SessionID: "conv-111", Cwd: "/srv/ship", WasRunning: true}
	p2.LastAgent = &state.PersistedAgentSession{AgentKey: "antigravity", Cwd: "/srv/ship", WasRunning: true}
	p3.LastAgent = &state.PersistedAgentSession{AgentKey: "antigravity", Cwd: "/srv/ship", WasRunning: true}
	p4.LastAgent = &state.PersistedAgentSession{AgentKey: "codex", Cwd: "/srv/other", WasRunning: true}
	p5.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", SessionID: "nat-1", Cwd: "/srv/native", WasRunning: true}

	a.evaluatePendingResumes(context.Background(), nil)

	// t1: exact ID -> agy --conversation conv-111
	if p1.PendingResume == nil || !p1.PendingResume.ExactID || !slices.Equal(p1.PendingResume.Argv, []string{"agy", "--conversation", "conv-111"}) {
		t.Fatalf("t1 PendingResume=%+v, want exact agy --conversation conv-111", p1.PendingResume)
	}
	// t2 & t3: shared cwd with no ID -> NeedsPick=true, Argv=nil (no blind --continue collision!)
	if p2.PendingResume == nil || !p2.PendingResume.NeedsPick || len(p2.PendingResume.Argv) != 0 {
		t.Fatalf("t2 PendingResume=%+v, want NeedsPick=true and empty Argv", p2.PendingResume)
	}
	if p3.PendingResume == nil || !p3.PendingResume.NeedsPick || len(p3.PendingResume.Argv) != 0 {
		t.Fatalf("t3 PendingResume=%+v, want NeedsPick=true and empty Argv", p3.PendingResume)
	}
	// t4: sole interrupted codex pane in /srv/other -> codex resume --last
	if p4.PendingResume == nil || p4.PendingResume.ExactID || !slices.Equal(p4.PendingResume.Argv, []string{"codex", "resume", "--last"}) {
		t.Fatalf("t4 PendingResume=%+v, want codex resume --last", p4.PendingResume)
	}
	// t5: already running claude (OSC 7577 resumed) -> Layer 2 skips completely
	if p5.PendingResume != nil {
		t.Fatalf("t5 should be skipped when already resumed by hc, got %+v", p5.PendingResume)
	}

	resumable, needsPick := a.pendingResumeSummary()
	if resumable != 2 || needsPick != 2 {
		t.Fatalf("pendingResumeSummary=(%d, %d), want (2, 2)", resumable, needsPick)
	}
}

func TestRestartedEventDefersUntilForegroundAndSurvivesFollowupEvents(t *testing.T) {
	// Regression test for H1 + M1 + L2:
	// 1. "restarted" with nil Foreground defers Layer 2 evaluation (does not treat nil as bare shell).
	// 2. First "foreground" (bash) triggers Layer 2 PendingResume.
	// 3. Subsequent "foreground" (bash) and "labels" echoes must NOT clear PendingResume or WasRunning,
	//    and repeated identical label echoes must NOT mark StateDirty=true.
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, pane, _ := a.state.FindPaneByTerminal("t1")
	pane.LastAgent = &state.PersistedAgentSession{
		AgentKey:   "claude",
		SessionID:  "sess-77",
		Cwd:        "/srv/repo",
		WasRunning: true,
	}
	pane.AgentSeenLive = true

	// Step 1: restarted event with nil Foreground (herdr-core's real Public(terminal) shape before fg poll).
	restartedPayload, _ := json.Marshal(map[string]any{
		"address": "t1",
		"state":   "live",
		"cwd":     "/srv/repo",
		"argv":    []string{"/usr/bin/bash"},
	})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "restarted",
		Terminal: "t1",
		Data:     restartedPayload,
	})
	if !pane.AwaitingRestartForeground || pane.PendingResume != nil || pane.AgentSeenLive {
		t.Fatalf("after restarted(nil fg): awaiting=%v pending=%+v seenLive=%v",
			pane.AwaitingRestartForeground, pane.PendingResume, pane.AgentSeenLive)
	}

	// Step 2: first foreground event reports bare bash -> Layer 2 populates PendingResume.
	bashFG, _ := json.Marshal(&hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     bashFG,
	})
	if pane.PendingResume == nil || !slices.Equal(pane.PendingResume.Argv, []string{"claude", "--resume", "sess-77"}) {
		t.Fatalf("expected PendingResume after bash foreground, got %+v", pane.PendingResume)
	}

	// Step 3: follow-up bash foreground + labels echo must NOT wipe PendingResume or WasRunning (H1).
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     bashFG,
	})
	lblPayload, _ := json.Marshal(map[string]any{
		"labels": map[string]string{
			"herdr.seen":        "55",
			"ship.resume_agent": "claude",
			"ship.resume_id":    "sess-77",
		},
	})
	a.state.StateDirty = false
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "labels",
		Terminal: "t1",
		Data:     lblPayload,
	})
	if pane.PendingResume == nil || !pane.LastAgent.WasRunning {
		t.Fatalf("H1 regression: PendingResume or WasRunning wiped by follow-up events: pending=%+v last=%+v",
			pane.PendingResume, pane.LastAgent)
	}
	if a.state.StateDirty {
		t.Errorf("L2 regression: unchanged labels echo at bare shell should not mark StateDirty=true")
	}

	// Step 4: if restarted followed by an OSC 7577 resumed agent foreground (claude), Layer 2 skips.
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "restarted",
		Terminal: "t1",
		Data:     restartedPayload,
	})
	claudeFG, _ := json.Marshal(&hc.Foreground{Name: "claude", Argv: []string{"claude", "--resume", "sess-77"}, Cwd: "/srv/repo"})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     claudeFG,
	})
	if pane.PendingResume != nil || !pane.AgentSeenLive {
		t.Fatalf("M1 regression: OSC 7577 resumed agent foreground should clear PendingResume & set AgentSeenLive, got pending=%+v live=%v",
			pane.PendingResume, pane.AgentSeenLive)
	}
}

func TestStaleResumeLabelsDoNotAttachToDifferentAgent(t *testing.T) {
	// Regression test for M2: stale claude labels must never attach to a codex foreground process.
	a := newTestAppForResume(t)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/repo",
		Labels: map[string]string{
			"ship.resume_agent": "claude",
			"ship.resume_id":    "sess-old-claude",
			"ship.resume_argv":  `["claude","--resume","sess-old-claude"]`,
		},
		Foreground: &hc.Foreground{
			Name: "codex",
			Argv: []string{"codex", "--no-daemon"},
			Cwd:  "/srv/repo",
		},
	}

	a.updatePaneAgentSession("t1")
	_, pane, _ := a.state.FindPaneByTerminal("t1")
	if pane.LastAgent == nil || pane.LastAgent.AgentKey != "codex" {
		t.Fatalf("expected LastAgent.AgentKey=codex, got %+v", pane.LastAgent)
	}
	if pane.LastAgent.SessionID != "" || len(pane.LastAgent.ResumeArgv) != 0 {
		t.Fatalf("M2 regression: stale claude labels attached to codex pane: %+v", pane.LastAgent)
	}
}

func TestBootstrapNilForegroundAndUnchangedShellPIDGuard(t *testing.T) {
	// Regression test for M4 + L5:
	// - M4: initial snapshot with Foreground == nil marks AwaitingRestartForeground, so the first
	//   subsequent bash foreground event triggers PendingResume.
	// - L5: if the terminal's shell PID matches LastAgent.ShellPID, the terminal was never respawned
	//   (agent exited while ship was detached), so WasRunning is cleared and no resume is offered.
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	oldPID := uint32(1001)
	newPID := uint32(2002)
	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", SessionID: "s1", Cwd: "/srv/repo", ShellPID: oldPID, WasRunning: true}
	p2.LastAgent = &state.PersistedAgentSession{AgentKey: "codex", SessionID: "s2", Cwd: "/srv/repo", ShellPID: oldPID, WasRunning: true}

	// t1: respawned (newPID), Foreground not polled yet (nil).
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo", PID: &newPID, Foreground: nil}
	// t2: same shell PID (oldPID), already at bare bash -> user closed codex while ship was detached.
	a.state.Terminals["t2"] = &hc.Terminal{
		Address:    "t2",
		State:      "live",
		Cwd:        "/srv/repo",
		PID:        &oldPID,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"},
	}

	a.evaluatePendingResumes(context.Background(), nil)

	// M4: t1 should now be awaiting its first foreground event.
	if !p1.AwaitingRestartForeground || p1.PendingResume != nil {
		t.Fatalf("M4: expected t1 awaiting foreground, got awaiting=%v pending=%+v", p1.AwaitingRestartForeground, p1.PendingResume)
	}
	// L5: t2 should have WasRunning cleared and no PendingResume.
	if p2.LastAgent.WasRunning || p2.PendingResume != nil {
		t.Fatalf("L5: unchanged shell PID should clear WasRunning without offering resume, got last=%+v pending=%+v", p2.LastAgent, p2.PendingResume)
	}

	// First foreground event arrives for t1 (bare bash) -> PendingResume is populated!
	bashFG, _ := json.Marshal(&hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     bashFG,
	})
	if p1.PendingResume == nil || !slices.Equal(p1.PendingResume.Argv, []string{"claude", "--resume", "s1"}) {
		t.Fatalf("M4: expected PendingResume for t1 after first bash foreground, got %+v", p1.PendingResume)
	}
}

func TestRestartedTransientNonShellForegroundPreservesAwaiting(t *testing.T) {
	// L6 regression test: restarted(nil fg) -> foreground(fastfetch) -> foreground(bash)
	// must keep AwaitingRestartForeground intact across transient non-shell/non-agent startup jobs.
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	_, pane, _ := a.state.FindPaneByTerminal("t1")
	pane.LastAgent = &state.PersistedAgentSession{
		AgentKey:   "claude",
		SessionID:  "sess-l6",
		Cwd:        "/srv/repo",
		WasRunning: true,
	}

	restartedPayload, _ := json.Marshal(map[string]any{
		"address": "t1",
		"state":   "live",
		"cwd":     "/srv/repo",
	})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "restarted",
		Terminal: "t1",
		Data:     restartedPayload,
	})
	if !pane.AwaitingRestartForeground {
		t.Fatalf("expected AwaitingRestartForeground=true after restarted(nil fg)")
	}

	// Transient startup command (neither shell nor agent).
	ffFG, _ := json.Marshal(&hc.Foreground{Name: "fastfetch", Argv: []string{"fastfetch"}, Cwd: "/srv/repo"})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     ffFG,
	})
	if !pane.AwaitingRestartForeground || pane.PendingResume != nil {
		t.Fatalf("L6: fastfetch should preserve AwaitingRestartForeground=true and not consume it, got awaiting=%v pending=%+v",
			pane.AwaitingRestartForeground, pane.PendingResume)
	}

	// Shell prompt arrives after fastfetch exits -> PendingResume is populated!
	bashFG, _ := json.Marshal(&hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"})
	a.applySingleEvent(context.Background(), hc.EventNotification{
		Method:   "event",
		Type:     "foreground",
		Terminal: "t1",
		Data:     bashFG,
	})
	if pane.AwaitingRestartForeground || pane.PendingResume == nil || !slices.Equal(pane.PendingResume.Argv, []string{"claude", "--resume", "sess-l6"}) {
		t.Fatalf("L6: expected PendingResume after fastfetch->bash, got awaiting=%v pending=%+v",
			pane.AwaitingRestartForeground, pane.PendingResume)
	}
}

func TestBoardAndPaneMenuResumeActionsAndNeedsPickGuard(t *testing.T) {
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("ship", "/srv/ship", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	for _, addr := range []string{"t1", "t2"} {
		a.state.Terminals[addr] = &hc.Terminal{
			Address:    addr,
			State:      "live",
			Cwd:        "/srv/ship",
			Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		}
	}
	p1.PendingResume = &state.PendingAgentResume{
		AgentKey:  "claude",
		AgentName: "Claude Code",
		SessionID: "sess-1",
		Argv:      []string{"claude", "--resume", "sess-1"},
		Cwd:       "/srv/ship",
		ExactID:   true,
	}
	p2.PendingResume = &state.PendingAgentResume{
		AgentKey:  "antigravity",
		AgentName: "Antigravity",
		Cwd:       "/srv/ship",
		NeedsPick: true,
	}

	// 1. board:resume on NeedsPick pane t2 must NEVER dispatch and must toast "resume manually".
	mBoard := &state.ModalState{Kind: state.ModalBoard, BoardCol: 3, BoardSelAddr: [4]string{"", "", "", "t2"}}
	a.state.Modal = mBoard
	a.handleBoardModalAction(context.Background(), mBoard, "board:resume")
	if p2.PendingResume == nil || !p2.PendingResume.NeedsPick {
		t.Fatalf("NeedsPick pane t2 PendingResume should remain untouched, got %+v", p2.PendingResume)
	}
	if a.state.Toast == nil || a.state.Toast.Message == "" {
		t.Fatalf("expected manual-resume toast for NeedsPick pane t2")
	}

	// 2. board:resume on resumable pane t1 reaches resumePaneAgent (with nil hc client -> returns "herdr-core not connected", leaving t2 untouched).
	mBoard.BoardSelAddr[3] = "t1"
	a.state.Toast = nil
	a.handleBoardModalAction(context.Background(), mBoard, "board:resume")
	if a.state.Toast == nil || a.state.Toast.Message != "herdr-core not connected" {
		t.Fatalf("expected board:resume on t1 to reach resumePaneAgent dispatch path, got toast=%+v", a.state.Toast)
	}

	// 3. pane:resume on NeedsPick pane t2 (idx 1) must NOT dispatch and must toast "resume manually".
	mPane := &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 1}
	a.state.Modal = mPane
	a.state.Toast = nil
	a.handlePaneListModalAction(context.Background(), mPane, "pane:resume")
	if p2.PendingResume == nil || !p2.PendingResume.NeedsPick {
		t.Fatalf("pane:resume on NeedsPick t2 must not clear PendingResume, got %+v", p2.PendingResume)
	}
	if a.state.Toast == nil || a.state.Toast.Message == "" {
		t.Fatalf("expected manual-resume toast from pane:resume on NeedsPick t2")
	}

	// 4. pane:resume on resumable pane t1 (idx 0) reaches resumePaneAgent for t1.
	mPane.Selected = 0
	a.state.Toast = nil
	a.handlePaneListModalAction(context.Background(), mPane, "pane:resume")
	if a.state.Toast == nil || a.state.Toast.Message != "herdr-core not connected" {
		t.Fatalf("expected pane:resume on t1 to reach resumePaneAgent dispatch path, got toast=%+v", a.state.Toast)
	}

	// 5. row:agent_resume on NeedsPick t2 sets manual-resume toast and does NOT dispatch.
	mRow := &state.ModalState{Kind: state.ModalRowActions, RowActionKind: "agent", TargetAddr: "t2", RowActionPendingResume: p2.PendingResume}
	a.state.Modal = mRow
	a.state.Toast = nil
	a.executeRowAction(context.Background(), mRow, 1) // index 1 is row:agent_resume
	if p2.PendingResume == nil || !p2.PendingResume.NeedsPick || a.state.Toast == nil || a.state.Toast.Message == "" {
		t.Fatalf("row:agent_resume on NeedsPick t2 failed guard: pending=%+v toast=%+v", p2.PendingResume, a.state.Toast)
	}
}

func TestEvaluatePendingResumesLabelFallbackAndNeedsPickSafety(t *testing.T) {
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("ship", "/srv/ship", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	p3 := a.state.SplitFocusedPane(layout.SplitHorizontal, "t3")
	p4 := a.state.SplitFocusedPane(layout.SplitHorizontal, "t4")
	p5 := a.state.SplitFocusedPane(layout.SplitHorizontal, "t5")
	p6 := a.state.SplitFocusedPane(layout.SplitHorizontal, "t6")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	// t1 & t2: two antigravity panes in /srv/ship without session IDs -> both start NeedsPick=true.
	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "antigravity", Cwd: "/srv/ship", WasRunning: true}
	p2.LastAgent = &state.PersistedAgentSession{AgentKey: "antigravity", Cwd: "/srv/ship", WasRunning: true}

	// t3: LastAgent is nil (e.g. docs.json missed it), hc labels carry ship.resume_* + a DIFFERENT
	// prior shell PID -> terminal respawned, so label fallback kicks in!
	p3.LastAgent = nil

	// t4: LastAgent explicitly marked WasRunning=false (clean exit) with stale labels -> must NOT resurrect!
	p4.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", Cwd: "/srv/ship", WasRunning: false}

	// t5: LastAgent is nil, labels carry ship.resume_* + the SAME shell PID (clean exit while detached) -> must NOT resurrect!
	p5.LastAgent = nil

	// t6: LastAgent is nil, labels lack ship.resume_shell_pid -> cannot prove respawn -> must NOT resurrect!
	p6.LastAgent = nil

	pid1, pid2, pid3, pid4, pid5, pid6 := uint32(101), uint32(102), uint32(103), uint32(104), uint32(105), uint32(106)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/ship", PID: &pid1, Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/ship", PID: &pid2, Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"}}
	a.state.Terminals["t3"] = &hc.Terminal{
		Address: "t3", State: "live", Cwd: "/srv/ship", PID: &pid3,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		Labels: map[string]string{
			labelResumeAgent:    "antigravity",
			labelResumeID:       "conv-fallback-99",
			labelResumeArgv:     `["agy","--conversation","conv-fallback-99"]`,
			labelResumeShellPID: "999",
		},
	}
	a.state.Terminals["t4"] = &hc.Terminal{
		Address: "t4", State: "live", Cwd: "/srv/ship", PID: &pid4,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		Labels: map[string]string{
			labelResumeAgent:    "claude",
			labelResumeID:       "stale-clean-exit",
			labelResumeShellPID: "888",
		},
	}
	a.state.Terminals["t5"] = &hc.Terminal{
		Address: "t5", State: "live", Cwd: "/srv/ship", PID: &pid5,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		Labels: map[string]string{
			labelResumeAgent:    "claude",
			labelResumeID:       "clean-exit-while-detached",
			labelResumeShellPID: "105",
		},
	}
	a.state.Terminals["t6"] = &hc.Terminal{
		Address: "t6", State: "live", Cwd: "/srv/ship", PID: &pid6,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
		Labels: map[string]string{
			labelResumeAgent: "claude",
			labelResumeID:    "missing-shell-pid",
		},
	}

	a.evaluatePendingResumes(context.Background(), nil)

	// Verify label fallback worked on respawned t3 and did NOT resurrect t4, t5 (unchanged PID), or t6 (missing PID).
	if p3.PendingResume == nil || !p3.PendingResume.ExactID || !slices.Equal(p3.PendingResume.Argv, []string{"agy", "--conversation", "conv-fallback-99"}) {
		t.Fatalf("t3 label fallback failed: got %+v", p3.PendingResume)
	}
	if p4.PendingResume != nil {
		t.Fatalf("t4 cleanly exited agent must not be resurrected from stale labels: got %+v", p4.PendingResume)
	}
	if p5.PendingResume != nil {
		t.Fatalf("M1 regression: t5 non-respawned shell (same PID) must not be resurrected from labels: got %+v", p5.PendingResume)
	}
	if p6.PendingResume != nil {
		t.Fatalf("M1 regression: t6 labels without ship.resume_shell_pid must not be resurrected: got %+v", p6.PendingResume)
	}

	// Verify both t1 and t2 start NeedsPick=true.
	if p1.PendingResume == nil || !p1.PendingResume.NeedsPick || p2.PendingResume == nil || !p2.PendingResume.NeedsPick {
		t.Fatalf("expected both t1 and t2 to be NeedsPick, got p1=%+v p2=%+v", p1.PendingResume, p2.PendingResume)
	}

	// H1 regression: when user starts `agy` in t1, t1 clears PendingResume while t2 MUST STAY NeedsPick
	// (upgrading t2 to `agy --continue` would hijack t1's newly active conversation).
	a.state.Terminals["t1"].Foreground = &hc.Foreground{Name: "agy", Argv: []string{"agy"}, Cwd: "/srv/ship"}
	a.updatePaneAgentSession("t1")

	if p1.PendingResume != nil || !p1.AgentSeenLive {
		t.Fatalf("t1 should be live with cleared PendingResume, got pending=%+v live=%v", p1.PendingResume, p1.AgentSeenLive)
	}
	if p2.PendingResume == nil || !p2.PendingResume.NeedsPick {
		t.Fatalf("H1 regression: t2 must stay NeedsPick after sibling t1 starts live agy, got %+v", p2.PendingResume)
	}

	// When t2's OWN exact session labels arrive, t2 safely upgrades to its exact resume argv.
	a.state.Terminals["t2"].Labels = map[string]string{
		labelResumeAgent: "antigravity",
		labelResumeID:    "conv-t2-exact",
	}
	a.updatePaneAgentSession("t2")
	if p2.PendingResume == nil || p2.PendingResume.NeedsPick || !p2.PendingResume.ExactID || !slices.Equal(p2.PendingResume.Argv, []string{"agy", "--conversation", "conv-t2-exact"}) {
		t.Fatalf("expected t2 to upgrade on its own exact labels, got %+v", p2.PendingResume)
	}
}
