package app

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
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

func TestStaleForeignLabelsSelfHealOnLiveAgent(t *testing.T) {
	// gh#48 (a): live agent observing foreign labels from an earlier shell PID must clear all
	// ship.resume_* labels (including ship.resume_owner_pid), while foreign labels carrying the
	// current shell PID are ignored without issuing a racy async clear.
	a := newTestAppForResume(t)
	var cleared []string
	a.clearResumeLabelsFn = func(addr string) { cleared = append(cleared, addr) }

	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	curShell := uint32(2000)
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/repo",
		PID:     &curShell,
		Labels: map[string]string{
			labelResumeAgent:    "codex",
			labelResumeID:       "codex-sess-42",
			labelResumeArgv:     `["codex","resume","codex-sess-42"]`,
			labelResumeShellPID: "1001", // stale earlier shell
			labelResumeOwnerPID: "1050",
		},
		Foreground: &hc.Foreground{
			PID:  2050,
			Name: "agy",
			Argv: []string{"agy"},
			Cwd:  "/srv/repo",
		},
	}

	a.updatePaneAgentSession("t1")
	if !slices.Equal(cleared, []string{"t1"}) {
		t.Fatalf("expected stale foreign labels to trigger self-heal clear for t1, got %v", cleared)
	}
	if hasAnyResumeLabel(a.state.Terminals["t1"]) {
		t.Fatalf("expected local stale ship.resume_* labels cleared, got %+v", a.state.Terminals["t1"].Labels)
	}
	_, pane, _ := a.state.FindPaneByTerminal("t1")
	if pane.LastAgent == nil || pane.LastAgent.AgentKey != "antigravity" || pane.LastAgent.SessionID != "" {
		t.Fatalf("unexpected LastAgent after self-heal: %+v", pane.LastAgent)
	}

	// Foreign labels from the SAME shell PID must be ignored WITHOUT triggering async clear.
	cleared = nil
	a.state.Terminals["t1"].Labels = map[string]string{
		labelResumeAgent:    "codex",
		labelResumeID:       "codex-same-shell",
		labelResumeShellPID: "2000",
		labelResumeOwnerPID: "2099",
	}
	a.updatePaneAgentSession("t1")
	if len(cleared) != 0 {
		t.Fatalf("expected same-shell foreign labels not to trigger async clear, got %v", cleared)
	}
	if pane.LastAgent.SessionID != "" {
		t.Fatalf("foreign labels must not attach SessionID, got %+v", pane.LastAgent)
	}
}

func TestLabelDerivedSessionIDProvenanceDropsWhenStaleOrCleared(t *testing.T) {
	// gh#48 (b): label-derived SessionID is dropped when labels are cleared/mismatched/rejected,
	// whereas argv-derived SessionID persists while the foreground argv still carries it.
	a := newTestAppForResume(t)
	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	shell1, shell2 := uint32(1000), uint32(2000)
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/repo",
		PID:     &shell1,
		Labels: map[string]string{
			labelResumeAgent:    "antigravity",
			labelResumeID:       "conv-live-1",
			labelResumeArgv:     `["agy","--conversation","conv-live-1"]`,
			labelResumeShellPID: "1000",
			labelResumeOwnerPID: "1050",
		},
		Foreground: &hc.Foreground{PID: 1050, Name: "agy", Argv: []string{"agy"}, Cwd: "/srv/repo"},
	}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/repo",
		PID:     &shell2,
		Labels: map[string]string{
			labelResumeAgent:    "claude",
			labelResumeID:       "sess-argv-2",
			labelResumeArgv:     `["claude","--resume","sess-argv-2"]`,
			labelResumeShellPID: "2000",
			labelResumeOwnerPID: "2050",
		},
		Foreground: &hc.Foreground{PID: 2050, Name: "claude", Argv: []string{"claude", "--resume", "sess-argv-2"}, Cwd: "/srv/repo"},
	}

	a.updatePaneAgentSession("t1")
	a.updatePaneAgentSession("t2")
	if p1.LastAgent.SessionID != "conv-live-1" || p1.LastAgent.SessionSource != state.SessionSourceLabel {
		t.Fatalf("t1 expected label-derived SessionID, got %+v", p1.LastAgent)
	}

	// Clearing labels on t1 drops its label-derived SessionID and ResumeArgv.
	a.state.Terminals["t1"].Labels = map[string]string{}
	a.state.StateDirty = false
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "" || p1.LastAgent.SessionSource != "" || len(p1.LastAgent.ResumeArgv) != 0 || !a.state.StateDirty {
		t.Fatalf("t1 label-derived SessionID/ResumeArgv must drop when labels cleared: last=%+v dirty=%v", p1.LastAgent, a.state.StateDirty)
	}

	// Re-adopt valid label, then overwrite with a rejected owner PID (e.g. nested claude -p or
	// fake --pid 5151 from same shell): M1 rule refuses the new ID AND preserves the prior verified ID.
	a.state.Terminals["t1"].Labels = map[string]string{
		labelResumeAgent:    "antigravity",
		labelResumeID:       "conv-live-2",
		labelResumeArgv:     `["agy","--conversation","conv-live-2"]`,
		labelResumeShellPID: "1000",
		labelResumeOwnerPID: "1050",
	}
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "conv-live-2" {
		t.Fatalf("t1 expected re-adopted SessionID, got %+v", p1.LastAgent)
	}
	a.procInspectFn = func(uint32) (uint32, []string, bool) { return 0, nil, false }
	a.state.Terminals["t1"].Labels[labelResumeID] = "conv-nested-bad"
	a.state.Terminals["t1"].Labels[labelResumeOwnerPID] = "5151"
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "conv-live-2" || p1.LastAgent.SessionSource != state.SessionSourceLabel {
		t.Fatalf("M1(b): rejected owner PID must neither adopt new ID nor drop prior verified SessionID, got %+v", p1.LastAgent)
	}

	// M1(a) upgrade transition: pre-upgrade labels from same shell lacking ship.resume_owner_pid
	// must NOT wipe an already-saved SessionID for a running agent without argv ID.
	delete(a.state.Terminals["t1"].Labels, labelResumeOwnerPID)
	a.state.Terminals["t1"].Labels[labelResumeID] = "conv-live-2"
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "conv-live-2" {
		t.Fatalf("M1(a): upgrade-transition labels without owner_pid must preserve saved SessionID, got %+v", p1.LastAgent)
	}

	// Mismatched shell PID (stale earlier shell) DOES drop the label-derived SessionID.
	a.state.Terminals["t1"].Labels[labelResumeShellPID] = "999"
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "" || p1.LastAgent.SessionSource != "" || len(p1.LastAgent.ResumeArgv) != 0 {
		t.Fatalf("stale shell_pid label must drop prior label-derived SessionID, got %+v", p1.LastAgent)
	}

	// Foreign agent label also drops a prior label-derived SessionID.
	a.state.Terminals["t1"].Labels = map[string]string{
		labelResumeAgent:    "antigravity",
		labelResumeID:       "conv-live-3",
		labelResumeShellPID: "1000",
		labelResumeOwnerPID: "1050",
	}
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "conv-live-3" {
		t.Fatalf("t1 expected conv-live-3, got %+v", p1.LastAgent)
	}
	a.state.Terminals["t1"].Labels = map[string]string{
		labelResumeAgent:    "codex",
		labelResumeID:       "codex-foreign",
		labelResumeShellPID: "1000",
		labelResumeOwnerPID: "1050",
	}
	a.updatePaneAgentSession("t1")
	if p1.LastAgent.SessionID != "" || p1.LastAgent.SessionSource != "" {
		t.Fatalf("foreign agent label must drop prior label-derived SessionID, got %+v", p1.LastAgent)
	}

	// On t2, clearing labels falls back to argv-derived SessionID with SessionSourceArgv while clearing ResumeArgv.
	a.state.Terminals["t2"].Labels = map[string]string{}
	a.updatePaneAgentSession("t2")
	if p2.LastAgent.SessionID != "sess-argv-2" || p2.LastAgent.SessionSource != state.SessionSourceArgv || len(p2.LastAgent.ResumeArgv) != 0 {
		t.Fatalf("t2 should retain argv SessionID with SessionSourceArgv and drop ResumeArgv, got %+v", p2.LastAgent)
	}
}

func TestOwnerPIDLineageValidation(t *testing.T) {
	// gh#48 (c): verify owner_pid lineage checks (exact match, runtime child, wrapper ancestor
	// below shell, fake PID rejection, nested sub-agent rejection, sibling pane rejection, remote bypass).
	type proc struct {
		ppid uint32
		argv []string
	}
	procs := map[uint32]proc{
		400:  {ppid: 1, argv: []string{"herdr-core"}},
		500:  {ppid: 400, argv: []string{"/usr/bin/bash"}},
		900:  {ppid: 500, argv: []string{"/usr/bin/env", "claude-wrapper"}},
		1000: {ppid: 900, argv: []string{"claude"}},
		1005: {ppid: 1000, argv: []string{"node", "/opt/claude/runtime.js"}},
		1499: {ppid: 1000, argv: []string{"/bin/bash", "-c", "claude -p review"}},
		1500: {ppid: 1499, argv: []string{"claude", "-p", "review"}},
		1501: {ppid: 1000, argv: []string{"claude", "-p", "direct-subagent"}},
		1502: {ppid: 1499, argv: []string{"claude"}}, // interactive claude nested inside bash tool
		1503: {ppid: 1000, argv: []string{"codex", "exec", "check"}},
		1504: {ppid: 1000, argv: []string{"/usr/local/bin/claude", "--print", "direct"}},
		1505: {ppid: 1000, argv: []string{"/home/u/.local/share/mise/installs/claude/2.1.0/claude", "-p", "direct"}},
		1506: {ppid: 1000, argv: []string{"/opt/homebrew/bin/codex", "exec", "check"}},
		1507: {ppid: 1000, argv: []string{"node", "/usr/lib/node_modules/@openai/codex/bin/codex.js", "exec", "check"}},
		1508: {ppid: 1000, argv: []string{"/usr/bin/gemini", "-p", "one-shot"}},
		1509: {ppid: 1000, argv: []string{"/usr/bin/env", "node", "/opt/claude/cli.mjs", "--print"}},
		2000: {ppid: 400, argv: []string{"/usr/bin/bash"}}, // sibling pane shell
		2100: {ppid: 2000, argv: []string{"claude"}},       // sibling pane agent
	}
	inspectCalls := 0
	inspect := func(pid uint32) (uint32, []string, bool) {
		inspectCalls++
		p, ok := procs[pid]
		return p.ppid, p.argv, ok
	}

	cases := []struct {
		name     string
		ownerPID uint32
		want     bool
	}{
		{name: "exact_fg_match", ownerPID: 1000, want: true},
		{name: "non_shell_runtime_descendant", ownerPID: 1005, want: true},
		{name: "wrapper_ancestor_below_shell", ownerPID: 900, want: true},
		{name: "shell_pid_itself_rejected", ownerPID: 500, want: false},
		{name: "daemon_above_shell_rejected", ownerPID: 400, want: false},
		{name: "sibling_pane_rejected", ownerPID: 2100, want: false},
		{name: "fake_test_pid_rejected", ownerPID: 5151, want: false},
		{name: "nested_claude_dash_p_via_bash_rejected", ownerPID: 1500, want: false},
		{name: "nested_claude_dash_p_direct_rejected", ownerPID: 1501, want: false},
		{name: "nested_claude_via_bash_tool_rejected", ownerPID: 1502, want: false},
		{name: "nested_codex_exec_rejected", ownerPID: 1503, want: false},
		{name: "fullpath_claude_print_direct_rejected", ownerPID: 1504, want: false},
		{name: "mise_claude_dash_p_direct_rejected", ownerPID: 1505, want: false},
		{name: "homebrew_codex_exec_direct_rejected", ownerPID: 1506, want: false},
		{name: "node_codex_js_exec_direct_rejected", ownerPID: 1507, want: false},
		{name: "fullpath_gemini_dash_p_direct_rejected", ownerPID: 1508, want: false},
		{name: "env_node_claude_cli_mjs_print_rejected", ownerPID: 1509, want: false},
	}
	for _, tc := range cases {
		if got := ownerPIDMatchesForeground(tc.ownerPID, 1000, 500, inspect); got != tc.want {
			t.Errorf("%s (owner=%d): got %v, want %v", tc.name, tc.ownerPID, got, tc.want)
		}
	}

	// Missing ship.resume_owner_pid on a local pane with live fgPID > 0 is rejected;
	// remote panes (<machine>/<id>) skip local process-tree walks; L1 caches repeated walks.
	a := newTestAppForResume(t)
	a.procInspectFn = inspect
	shellPID := uint32(500)
	localTerm := &hc.Terminal{
		Address:    "t1",
		State:      "live",
		PID:        &shellPID,
		Foreground: &hc.Foreground{PID: 1000, Name: "claude", Argv: []string{"claude"}},
	}
	if a.validateResumeLabelsForLivePane("t1", localTerm, 500, 0) {
		t.Fatal("expected missing owner_pid on local pane with fgPID>0 to be rejected")
	}
	inspectCalls = 0
	if !a.validateResumeLabelsForLivePane("t1", localTerm, 500, 1005) {
		t.Fatal("expected runtime child 1005 to validate")
	}
	firstCalls := inspectCalls
	if firstCalls == 0 {
		t.Fatal("expected first non-equal owner check to inspect process tree")
	}
	if !a.validateResumeLabelsForLivePane("t1", localTerm, 500, 1005) {
		t.Fatal("expected cached verdict for 1005 to stay true")
	}
	if inspectCalls != firstCalls {
		t.Fatalf("L1 cache miss on repeated (owner,fg,shell): inspectCalls=%d, want %d", inspectCalls, firstCalls)
	}
	// Changing ownerPID invalidates the cached verdict and re-inspects.
	if a.validateResumeLabelsForLivePane("t1", localTerm, 500, 1505) {
		t.Fatal("expected full-path mise claude -p (1505) to be rejected")
	}
	if inspectCalls <= firstCalls {
		t.Fatalf("expected changed ownerPID to re-inspect process tree")
	}
	if !a.validateResumeLabelsForLivePane("box/t1", localTerm, 500, 99999) {
		t.Fatal("expected remote pane to skip local owner_pid process-tree walk when shell_pid matches")
	}
	if a.validateResumeLabelsForLivePane("box/t1", localTerm, 999, 99999) {
		t.Fatal("expected remote pane with mismatched shell_pid to still be rejected")
	}

	// Live OS smoke check on Unix: inspectLocalProcess on our own PID returns our real PPID.
	if runtime.GOOS != "windows" {
		myPID := uint32(os.Getpid())
		myPPID := uint32(os.Getppid())
		gotPPID, _, ok := inspectLocalProcess(myPID)
		if !ok || gotPPID != myPPID {
			t.Fatalf("inspectLocalProcess(%d) = (ppid=%d, ok=%v), want ppid=%d ok=true", myPID, gotPPID, ok, myPPID)
		}
	}
}

func TestAutoModeLabelOnlyFallsBackToPrompt(t *testing.T) {
	// gh#48 (d): with resume_agents = "auto", a pane backed by saved LastAgent auto-dispatches,
	// while a label-only pane (no LastAgent) MUST NOT auto-launch and must prompt with the exact command.
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "auto"
	var autoDispatched []string
	a.staggerResumeFn = func(addrs []string) { autoDispatched = append(autoDispatched, addrs...) }

	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	p1.LastAgent = &state.PersistedAgentSession{
		AgentKey:   "claude",
		SessionID:  "saved-sess-1",
		Cwd:        "/srv/repo",
		ShellPID:   100,
		WasRunning: true,
	}
	p2.LastAgent = nil // label-only evidence

	newPID1, newPID2 := uint32(201), uint32(202)
	a.state.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/repo",
		PID:        &newPID1,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"},
	}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address:    "t2",
		State:      "live",
		Cwd:        "/srv/repo",
		PID:        &newPID2,
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/repo"},
		Labels: map[string]string{
			labelResumeAgent:    "antigravity",
			labelResumeID:       "conv-label-only-99",
			labelResumeArgv:     `["agy","--conversation","conv-label-only-99"]`,
			labelResumeShellPID: "100",
		},
	}

	a.evaluatePendingResumes(context.Background(), nil)

	if !slices.Equal(autoDispatched, []string{"t1"}) {
		t.Fatalf("auto mode dispatched %v, want only [t1] (never label-only t2)", autoDispatched)
	}
	if p2.PendingResume == nil || !p2.PendingResume.LabelOnly || !p2.PendingResume.ExactID ||
		!slices.Equal(p2.PendingResume.Argv, []string{"agy", "--conversation", "conv-label-only-99"}) {
		t.Fatalf("expected label-only PendingResume on t2, got %+v", p2.PendingResume)
	}
	if p2.LastAgent != nil {
		t.Fatalf("unconfirmed label-only candidate must not be persisted into LastAgent, got %+v", p2.LastAgent)
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "agy --conversation conv-label-only-99") {
		t.Fatalf("expected auto-mode label-only prompt toast containing exact command, got %+v", a.state.Toast)
	}
}

func TestClearResumeMetadataPalettePaneMenuAndControl(t *testing.T) {
	// gh#48 (e): Clear resume metadata across Command Palette, Pane Menu, and control socket
	// (agent.resume_clear with and without terminal).
	a := newTestAppForResume(t)
	var clearedAddrs []string
	a.clearResumeLabelsFn = func(addr string) { clearedAddrs = append(clearedAddrs, addr) }

	a.state.AddWorkspace("repo", "/srv/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := a.state.FindPaneByTerminal("t1")

	seed := func(p *state.Pane, addr string) {
		p.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", SessionID: "s-" + addr, WasRunning: true}
		p.PendingResume = &state.PendingAgentResume{AgentKey: "claude", AgentName: "Claude Code", SessionID: "s-" + addr, Argv: []string{"claude", "--resume", "s-" + addr}, ExactID: true}
		a.state.Terminals[addr] = &hc.Terminal{
			Address: addr,
			State:   "live",
			Labels: map[string]string{
				labelResumeAgent:    "claude",
				labelResumeID:       "s-" + addr,
				labelResumeArgv:     `["claude","--resume","s-` + addr + `"]`,
				labelResumeShellPID: "100",
				labelResumeOwnerPID: "150",
			},
		}
	}

	// 1. Command Palette ("cmd:clear_resume") clears focused pane (t2) only.
	seed(p1, "t1")
	seed(p2, "t2")
	items := a.buildPaletteItems("clear resume")
	foundPalette := false
	for _, it := range items {
		if it.ID == "cmd:clear_resume" {
			foundPalette = true
			a.executePaletteItem(context.Background(), it)
			break
		}
	}
	if !foundPalette {
		t.Fatal("expected cmd:clear_resume in Command Palette")
	}
	if p2.LastAgent != nil || p2.PendingResume != nil || hasAnyResumeLabel(a.state.Terminals["t2"]) {
		t.Fatalf("Palette clear left metadata on t2: last=%+v pending=%+v labels=%+v", p2.LastAgent, p2.PendingResume, a.state.Terminals["t2"].Labels)
	}
	if p1.LastAgent == nil || !slices.Equal(clearedAddrs, []string{"t2"}) {
		t.Fatalf("Palette clear should only clear focused t2: p1=%+v cleared=%v", p1.LastAgent, clearedAddrs)
	}

	// 2. Pane Menu ("pane:clear_resume") clears selected pane (t1, idx 0).
	clearedAddrs = nil
	mPane := &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 0}
	a.state.Modal = mPane
	a.handlePaneListModalAction(context.Background(), mPane, "pane:clear_resume")
	if p1.LastAgent != nil || p1.PendingResume != nil || hasAnyResumeLabel(a.state.Terminals["t1"]) || a.state.Modal != nil {
		t.Fatalf("Pane Menu clear failed on t1: last=%+v pending=%+v modal=%+v", p1.LastAgent, p1.PendingResume, a.state.Modal)
	}
	if !slices.Equal(clearedAddrs, []string{"t1"}) {
		t.Fatalf("Pane Menu clear expected [t1], got %v", clearedAddrs)
	}

	// 3. Control socket agent.resume_clear requires terminal or all=true, rejects neither and both.
	seed(p1, "t1")
	seed(p2, "t2")
	clearedAddrs = nil
	repNeither := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "agent.resume_clear",
	})
	if repNeither.OK || p1.LastAgent == nil || p2.LastAgent == nil || len(clearedAddrs) != 0 {
		t.Fatalf("bare agent.resume_clear must fail and leave panes untouched: rep=%+v cleared=%v", repNeither, clearedAddrs)
	}
	repBoth := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "agent.resume_clear",
		Args:    map[string]any{"terminal": "t1", "all": true},
	})
	if repBoth.OK || p1.LastAgent == nil || p2.LastAgent == nil || len(clearedAddrs) != 0 {
		t.Fatalf("agent.resume_clear with terminal+all must fail: rep=%+v cleared=%v", repBoth, clearedAddrs)
	}

	rep := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "agent.resume_clear",
		Args:    map[string]any{"terminal": "t1"},
	})
	if !rep.OK {
		t.Fatalf("agent.resume_clear t1 failed: %+v", rep)
	}
	if p1.LastAgent != nil || p2.LastAgent == nil || !slices.Equal(clearedAddrs, []string{"t1"}) {
		t.Fatalf("agent.resume_clear t1 mismatch: p1=%+v p2=%+v cleared=%v", p1.LastAgent, p2.LastAgent, clearedAddrs)
	}

	// all=true -> clears remaining pane t2 (plus label-only t1 if seeded).
	a.state.Terminals["t1"].Labels = map[string]string{labelResumeOwnerPID: "999"}
	clearedAddrs = nil
	repAll := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "agent.resume_clear",
		Args:    map[string]any{"all": true},
	})
	if !repAll.OK {
		t.Fatalf("agent.resume_clear all=true failed: %+v", repAll)
	}
	if p2.LastAgent != nil || p2.PendingResume != nil || hasAnyResumeLabel(a.state.Terminals["t1"]) || len(clearedAddrs) != 2 {
		t.Fatalf("agent.resume_clear all=true mismatch: p2=%+v t1Labels=%+v cleared=%v", p2.LastAgent, a.state.Terminals["t1"].Labels, clearedAddrs)
	}
}

func TestPiNestedSubagentFilterAndLayer2ContinueFallback(t *testing.T) {
	nestedCases := [][]string{
		{"pi", "-p", "summarize"},
		{"/usr/local/bin/pi", "--print", "summarize"},
		{"pi", "--print=summarize"},
		{"pi", "--no-session"},
		{"pi", "--mode", "json", "task"},
		{"pi", "--mode", "rpc"},
		{"pi", "--mode=json"},
		{"pi", "--mode=RPC"},
		{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "-p", "one-shot"},
		{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "--no-session"},
		{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "--mode=rpc"},
		{"node", "/home/dev/.local/share/mise/installs/npm-earendil-works-pi-coding-agent/1.11.0/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js", "-p", "bundled"},
	}
	for _, argv := range nestedCases {
		if !isNestedSubagentArgv(argv) {
			t.Errorf("expected isNestedSubagentArgv(%v) == true", argv)
		}
	}

	interactiveCases := [][]string{
		{"pi"},
		{"pi", "--continue"},
		{"pi", "--session", "/home/dev/.pi/agent/sessions/s1.jsonl"},
		{"pi", "--model", "claude-sonnet-4-5"},
		{"pi", "-m", "claude-sonnet-4-5"},
		{"pi", "--mode", "tui"},
		{"pi", "--mode=tui"},
		{"pi", "--", "-p"},
		{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "--continue"},
	}
	for _, argv := range interactiveCases {
		if isNestedSubagentArgv(argv) {
			t.Errorf("expected isNestedSubagentArgv(%v) == false", argv)
		}
	}

	// Verify Layer 2 PendingResume for pi: exact session file path AND sole-pane --continue fallback.
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	a.state.AddWorkspace("exact-pi", "/srv/pi-a", "", "t1")
	a.state.AddWorkspace("cont-pi", "/srv/pi-b", "", "t2")
	a.state.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/pi-a",
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/pi-a"},
	}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address:    "t2",
		State:      "live",
		Cwd:        "/srv/pi-b",
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/pi-b"},
	}
	_, p1, _ := a.state.FindPaneByTerminal("t1")
	_, p2, _ := a.state.FindPaneByTerminal("t2")
	p1.LastAgent = &state.PersistedAgentSession{
		AgentKey:   "pi",
		SessionID:  "/home/dev/.pi/agent/sessions/2026-12-24_abc.jsonl",
		Cwd:        "/srv/pi-a",
		WasRunning: true,
	}
	p2.LastAgent = &state.PersistedAgentSession{
		AgentKey:   "pi",
		Cwd:        "/srv/pi-b",
		WasRunning: true,
	}

	a.evaluatePendingResumes(context.Background(), nil)

	if p1.PendingResume == nil || !p1.PendingResume.ExactID || !slices.Equal(p1.PendingResume.Argv, []string{"pi", "--session", "/home/dev/.pi/agent/sessions/2026-12-24_abc.jsonl"}) {
		t.Fatalf("p1 PendingResume = %+v, want exact pi --session <file>", p1.PendingResume)
	}
	if p2.PendingResume == nil || p2.PendingResume.ExactID || !slices.Equal(p2.PendingResume.Argv, []string{"pi", "--continue"}) {
		t.Fatalf("p2 PendingResume = %+v, want sole-pane fallback pi --continue", p2.PendingResume)
	}
}

func TestPiExitToBareShellOrReplacementProgramClearsLayer2WhileChildEditorPreserves(t *testing.T) {
	a := newTestAppForResume(t)
	a.cfg.ResumeAgents = "prompt"
	var cleared []string
	a.clearResumeLabelsFn = func(addr string) {
		cleared = append(cleared, addr)
	}

	shellPID := uint32(100)
	newShellPID := uint32(900)
	a.state.AddWorkspace("pi-life", "/srv/pi", "", "t1")
	_, pane, _ := a.state.FindPaneByTerminal("t1")

	armPi := func() {
		cleared = nil
		a.resumeOwnerCache = nil
		a.state.Terminals["t1"] = &hc.Terminal{
			Address: "t1",
			State:   "live",
			Cwd:     "/srv/pi",
			PID:     &shellPID,
			Labels: map[string]string{
				labelResumeAgent:    "pi",
				labelResumeID:       "/srv/pi/s1.jsonl",
				labelResumeArgv:     `["pi","--session","/srv/pi/s1.jsonl"]`,
				labelResumeShellPID: "100",
				labelResumeOwnerPID: "500",
			},
			Foreground: &hc.Foreground{
				PID:  500,
				Name: "node",
				Argv: []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"},
				Cwd:  "/srv/pi",
			},
		}
		a.updatePaneAgentSession("t1")
		if pane.LastAgent == nil || pane.LastAgent.AgentKey != "pi" || !pane.LastAgent.WasRunning || !pane.AgentSeenLive {
			t.Fatalf("expected pi armed, got last=%+v seen=%v", pane.LastAgent, pane.AgentSeenLive)
		}
	}

	// 1. Live pi spawns $EDITOR (nvim PID 600, parent = pi PID 500): must keep WasRunning=true & labels intact!
	a.procInspectFn = func(pid uint32) (uint32, []string, bool) {
		switch pid {
		case 600:
			return 500, []string{"nvim", "/tmp/msg.md"}, true
		case 500:
			return 100, []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"}, true
		default:
			return 0, nil, false
		}
	}
	armPi()
	a.state.Terminals["t1"].Foreground = &hc.Foreground{PID: 600, Name: "nvim", Argv: []string{"nvim", "/tmp/msg.md"}, Cwd: "/srv/pi"}
	a.updatePaneAgentSession("t1")
	if !pane.LastAgent.WasRunning || !hasAnyResumeLabel(a.state.Terminals["t1"]) || len(cleared) != 0 {
		t.Fatalf("$EDITOR child under live pi must stay armed: last=%+v cleared=%v", pane.LastAgent, cleared)
	}

	// 2. Live pi exits cleanly to bare shell -> clears WasRunning and Layer 2 labels; next restore does not resume pi.
	armPi()
	a.state.Terminals["t1"].Foreground = &hc.Foreground{PID: 100, Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/pi"}
	a.updatePaneAgentSession("t1")
	if pane.LastAgent.WasRunning || pane.AgentSeenLive || hasAnyResumeLabel(a.state.Terminals["t1"]) || !slices.Equal(cleared, []string{"t1"}) {
		t.Fatalf("expected bare-shell exit to clear pi WasRunning & labels: last=%+v labels=%+v cleared=%v", pane.LastAgent, a.state.Terminals["t1"].Labels, cleared)
	}
	a.state.Terminals["t1"].PID = &newShellPID
	a.evaluatePendingResumes(context.Background(), nil)
	if pane.PendingResume != nil {
		t.Fatalf("expected no PendingResume after bare-shell exit, got %+v", pane.PendingResume)
	}

	// 3. Quitting pi (PID 500 gone) and immediately starting another non-shell program (nvim PID 700 directly under shell 100)
	//    must clear WasRunning & Layer 2 labels so a subsequent restore does NOT resume pi!
	a.procInspectFn = func(pid uint32) (uint32, []string, bool) {
		switch pid {
		case 700:
			return 100, []string{"nvim", "README.md"}, true
		default:
			return 0, nil, false
		}
	}
	armPi()
	a.state.Terminals["t1"].Foreground = &hc.Foreground{PID: 700, Name: "nvim", Argv: []string{"nvim", "README.md"}, Cwd: "/srv/pi"}
	a.updatePaneAgentSession("t1")
	if pane.LastAgent.WasRunning || pane.AgentSeenLive || hasAnyResumeLabel(a.state.Terminals["t1"]) || !slices.Equal(cleared, []string{"t1"}) {
		t.Fatalf("expected replacement program nvim (no live pi ancestor) to clear pi resume: last=%+v labels=%+v cleared=%v",
			pane.LastAgent, a.state.Terminals["t1"].Labels, cleared)
	}
	a.state.Terminals["t1"].PID = &newShellPID
	a.state.Terminals["t1"].Foreground = &hc.Foreground{PID: 900, Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/pi"}
	a.evaluatePendingResumes(context.Background(), nil)
	if pane.PendingResume != nil {
		t.Fatalf("expected no PendingResume after pi quit -> nvim -> reboot, got %+v", pane.PendingResume)
	}

	// 4. Short-lived child exit / failed ancestor inspect must be treated as "unknown, keep"
	//    so a race never wipes a live agent's exact Layer 2 resume record.
	a.state.Terminals["t1"].PID = &shellPID
	mustKeep := []struct {
		name    string
		agent   string
		fgName  string
		argv    []string
		id      string
		fg      *hc.Foreground
		inspect func(uint32) (uint32, []string, bool)
		zeroPID bool
	}{
		{
			name:   "nvim 600 under live pi already exited",
			agent:  "pi",
			fgName: "node",
			argv:   []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"},
			id:     "/srv/pi/s1.jsonl",
			fg:     &hc.Foreground{PID: 600, Name: "nvim", Argv: []string{"nvim", "/tmp/msg.md"}, Cwd: "/srv/pi"},
			inspect: func(pid uint32) (uint32, []string, bool) {
				if pid == 500 {
					return 100, []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"}, true
				}
				return 0, nil, false
			},
		},
		{
			name:   "less 610 under live claude already exited",
			agent:  "claude",
			fgName: "claude",
			argv:   []string{"claude"},
			id:     "claude-sess-1",
			fg:     &hc.Foreground{PID: 610, Name: "less", Argv: []string{"less"}, Cwd: "/srv/pi"},
			inspect: func(pid uint32) (uint32, []string, bool) {
				if pid == 500 {
					return 100, []string{"claude"}, true
				}
				return 0, nil, false
			},
		},
		{
			name:   "git 620 with uninspectable intermediate parent 610 under pi 500",
			agent:  "pi",
			fgName: "node",
			argv:   []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"},
			id:     "/srv/pi/s1.jsonl",
			fg:     &hc.Foreground{PID: 620, Name: "git", Argv: []string{"git", "status"}, Cwd: "/srv/pi"},
			inspect: func(pid uint32) (uint32, []string, bool) {
				switch pid {
				case 620:
					return 610, []string{"git", "status"}, true
				case 500:
					return 100, []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"}, true
				default:
					return 0, nil, false
				}
			},
		},
		{
			name:    "unknown shell PID (0)",
			agent:   "pi",
			fgName:  "node",
			argv:    []string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"},
			id:      "/srv/pi/s1.jsonl",
			fg:      &hc.Foreground{PID: 700, Name: "nvim", Argv: []string{"nvim", "README.md"}, Cwd: "/srv/pi"},
			zeroPID: true,
			inspect: func(pid uint32) (uint32, []string, bool) {
				if pid == 700 {
					return 100, []string{"nvim", "README.md"}, true
				}
				return 0, nil, false
			},
		},
	}
	for _, tc := range mustKeep {
		t.Run(tc.name, func(t *testing.T) {
			cleared = nil
			a.resumeOwnerCache = nil
			a.procInspectFn = tc.inspect
			var pidPtr *uint32
			if !tc.zeroPID {
				p := shellPID
				pidPtr = &p
			}
			pane.LastAgent = nil
			pane.AgentSeenLive = false
			pane.PendingResume = nil
			a.state.Terminals["t1"] = &hc.Terminal{
				Address: "t1",
				State:   "live",
				Cwd:     "/srv/pi",
				PID:     pidPtr,
				Labels: map[string]string{
					labelResumeAgent:    tc.agent,
					labelResumeID:       tc.id,
					labelResumeShellPID: "100",
					labelResumeOwnerPID: "500",
				},
				Foreground: &hc.Foreground{
					PID:  500,
					Name: tc.fgName,
					Argv: tc.argv,
					Cwd:  "/srv/pi",
				},
			}
			if tc.zeroPID {
				delete(a.state.Terminals["t1"].Labels, labelResumeShellPID)
			}
			a.updatePaneAgentSession("t1")
			if pane.LastAgent == nil || pane.LastAgent.AgentKey != tc.agent || pane.LastAgent.SessionID != tc.id || !pane.LastAgent.WasRunning || !pane.AgentSeenLive {
				t.Fatalf("failed to arm %s: last=%+v seen=%v", tc.agent, pane.LastAgent, pane.AgentSeenLive)
			}
			a.state.Terminals["t1"].Foreground = tc.fg
			a.updatePaneAgentSession("t1")
			if !pane.LastAgent.WasRunning || !pane.AgentSeenLive || pane.LastAgent.SessionID != tc.id || !hasAnyResumeLabel(a.state.Terminals["t1"]) || len(cleared) != 0 {
				t.Fatalf("must keep %s Layer 2 resume on %s: last=%+v seen=%v labels=%+v cleared=%v",
					tc.agent, tc.name, pane.LastAgent, pane.AgentSeenLive, a.state.Terminals["t1"].Labels, cleared)
			}
		})
	}
}
