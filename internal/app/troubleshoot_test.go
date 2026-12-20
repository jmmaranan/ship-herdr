package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestBuildTroubleshootArgvPerAgent(t *testing.T) {
	prompt := diag.TroubleshootPrompt()
	byKey := make(map[string]programs.Info)
	for _, ag := range programs.TroubleshootAgents() {
		byKey[ag.Key] = ag
	}

	// Verify agents that treat bare args as subcommands/files are excluded from TroubleshootAgents (M1).
	for _, excluded := range []string{"amp", "crush", "aider", "goose", "kiro"} {
		if _, present := byKey[excluded]; present {
			t.Errorf("TroubleshootAgents() must exclude %q (does not accept bare interactive prompt)", excluded)
		}
	}

	cases := []struct {
		key  string
		want []string
	}{
		{"claude", []string{"claude", prompt}},
		{"antigravity", []string{"agy", "--prompt-interactive", prompt}},
		{"codex", []string{"codex", "--no-daemon", prompt}},
		{"gemini", []string{"gemini", prompt}},
		{"opencode", []string{"opencode", "--prompt", prompt}},
		{"copilot", []string{"copilot", "--interactive", prompt}},
	}
	for _, tc := range cases {
		ag, ok := byKey[tc.key]
		if !ok {
			t.Fatalf("missing troubleshoot-capable agent %q", tc.key)
		}
		got := BuildTroubleshootArgv(ag)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("BuildTroubleshootArgv(%s) = %#v, want %#v", tc.key, got, tc.want)
		}
	}
}

func TestReportModalTroubleshootZeroOneAndMultiAgentUX(t *testing.T) {
	ctx := context.Background()
	byKey := make(map[string]programs.Info)
	for _, ag := range programs.StartableAgents() {
		byKey[ag.Key] = ag
	}

	// 1. Zero installed local agents -> guidance toast, modal stays open, no spawn.
	a := newReportTestApp(t, nil)
	a.troubleshootBaseDir = t.TempDir()
	a.troubleshootDetect = func() []programs.Info { return nil }
	spawned := false
	a.troubleshootSpawnFn = func(string, string, string, []string) error {
		spawned = true
		return nil
	}
	a.openReportModal(ctx, false)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone))
	if spawned {
		t.Fatalf("expected no spawn when 0 local agents installed")
	}
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport {
		t.Fatalf("expected ModalReport to stay open when 0 agents installed")
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "Copy, Browser, or gh") {
		t.Fatalf("expected guidance toast for 0 agents, got %+v", a.state.Toast)
	}

	// 2. Single installed local agent -> launches directly on local machine ("") even from a remote workspace.
	a.state.AddWorkspace("remote-prod", "/srv/app", "prod-ssh", "prod-ssh/t1")
	a.troubleshootDetect = func() []programs.Info { return []programs.Info{byKey["antigravity"]} }
	var gotCwd, gotMachine, gotTab string
	var gotArgv []string
	a.troubleshootSpawnFn = func(cwd, machine, tabName string, argv []string) error {
		gotCwd, gotMachine, gotTab = cwd, machine, tabName
		gotArgv = append([]string(nil), argv...)
		return nil
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected ModalReport closed after direct troubleshoot launch")
	}
	if gotMachine != "" {
		t.Fatalf("troubleshoot MUST launch locally (machine=\"\"), got %q", gotMachine)
	}
	if gotTab != troubleshootTabName {
		t.Fatalf("tabName = %q, want %q", gotTab, troubleshootTabName)
	}
	if len(gotArgv) != 3 || gotArgv[0] != "agy" || gotArgv[1] != "--prompt-interactive" {
		t.Fatalf("unexpected agy argv: %#v", gotArgv)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(gotCwd); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("diag dir perm = %v err=%v, want 0700", fi.Mode().Perm(), err)
		}
		for _, fn := range []string{"diagnostics.md", "BRIEF.md"} {
			if fi, err := os.Stat(filepath.Join(gotCwd, fn)); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s perm = %v err=%v, want 0600", fn, fi.Mode().Perm(), err)
			}
		}
	}

	// 3. Multiple installed agents -> opens inline picker; Esc goes back without closing modal; '2' launches 2nd agent.
	a.troubleshootDetect = func() []programs.Info {
		return []programs.Info{byKey["claude"], byKey["opencode"], byKey["gemini"]}
	}
	a.openReportModal(ctx, false)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone))
	r := a.state.Modal.Report
	if !r.PickingAgent || len(r.Agents) != 3 || r.AgentSelected != 0 {
		t.Fatalf("expected inline agent picker with 3 agents, got picking=%v len=%d sel=%d", r.PickingAgent, len(r.Agents), r.AgentSelected)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	if r.AgentSelected != 1 {
		t.Fatalf("expected AgentSelected=1 after Down, got %d", r.AgentSelected)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal == nil || r.PickingAgent {
		t.Fatalf("expected Esc from agent picker to return to report preview")
	}

	// Re-open picker via button click and select #2 via mouse row click.
	a.renderNow()
	var clickedTroubleshoot bool
	for _, b := range a.geom.Modal.Buttons {
		if b.ID == "report:troubleshoot" {
			clickedTroubleshoot = true
			a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X, b.Rect.Y, tcell.Button1, tcell.ModNone))
			a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X, b.Rect.Y, tcell.ButtonNone, tcell.ModNone))
			break
		}
	}
	if !clickedTroubleshoot || !r.PickingAgent {
		t.Fatalf("expected report:troubleshoot button click to open inline agent picker")
	}
	a.renderNow()
	if len(a.geom.Modal.Rows) < 2 {
		t.Fatalf("expected clickable agent rows in picker, got %+v", a.geom.Modal.Rows)
	}
	gotArgv = nil
	row1 := a.geom.Modal.Rows[1].Rect
	a.handleMouse(ctx, tcell.NewEventMouse(row1.X, row1.Y, tcell.Button1, tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected clicking agent row to launch and close modal")
	}
	if len(gotArgv) != 3 || gotArgv[0] != "opencode" || gotArgv[1] != "--prompt" {
		t.Fatalf("expected opencode argv, got %#v", gotArgv)
	}

	// 4. Control op app.report_issue with troubleshoot=true + explicit agent + validation errors.
	repErr := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "app.report_issue",
		Args:    map[string]any{"agent": "claude"},
	})
	if repErr.OK {
		t.Fatalf("expected error when agent is passed without troubleshoot=true")
	}

	repMissing := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "app.report_issue",
		Args:    map[string]any{"troubleshoot": true, "agent": "nonexistent"},
	})
	if repMissing.OK {
		t.Fatalf("expected error for unknown local agent")
	}

	gotArgv = nil
	repPick := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "app.report_issue",
		Args:    map[string]any{"troubleshoot": true},
	})
	if !repPick.OK {
		t.Fatalf("expected picker response OK, got %+v", repPick)
	}
	if dataMap, ok := repPick.Data.(map[string]any); !ok || dataMap["picking_agent"] != true {
		t.Fatalf("expected picking_agent=true in control response, got %#v", repPick.Data)
	}

	gotArgv = nil
	repOK := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "app.report_issue",
		Args:    map[string]any{"troubleshoot": true, "agent": "gemini"},
	})
	if !repOK.OK || len(gotArgv) != 2 || gotArgv[0] != "gemini" {
		t.Fatalf("expected gemini launch via app.report_issue, rep=%+v argv=%#v", repOK, gotArgv)
	}
	if dataMap, ok := repOK.Data.(map[string]any); !ok || dataMap["picking_agent"] != false || dataMap["launched"] != true {
		t.Fatalf("expected picking_agent=false, launched=true in control response, got %#v", repOK.Data)
	}

	// 5. Spawn error cleans up the newly created ship-diag-* directory (zero leftovers).
	errBase := t.TempDir()
	a.troubleshootBaseDir = errBase
	a.troubleshootSpawnFn = func(string, string, string, []string) error {
		return errors.New("hc disconnected")
	}
	a.openReportModal(ctx, false)
	if err := a.startTroubleshootFromReport(ctx, a.state.Modal, "claude"); err == nil {
		t.Fatalf("expected spawn error")
	}
	entries, err := os.ReadDir(errBase)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected failed spawn to clean up ship-diag-* dir, got entries=%v err=%v", entries, err)
	}
}
