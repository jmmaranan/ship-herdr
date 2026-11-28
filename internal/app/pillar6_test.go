package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/cli"
	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestDefaultKeybindsHaveNoConflicts(t *testing.T) {
	keys := config.DefaultKeyBindings()
	km, diags := config.BuildKeymap(keys)
	if len(diags) > 0 {
		t.Fatalf("unexpected default keybind diagnostics: %v", diags)
	}
	for _, meta := range config.ActionCatalog() {
		if meta.IsPrefix || meta.Indexed {
			continue
		}
		for _, spec := range config.GetActionSpecs(keys, meta.Field) {
			if conflicts := config.FindKeyConflicts(keys, meta.Field, spec); len(conflicts) > 0 {
				t.Errorf("default keybind %s=%q conflicts with %+v", meta.Field, spec, conflicts)
			}
		}
	}
	for _, action := range []config.Action{config.ActionBreakPane, config.ActionMovePane, config.ActionCyclePaneLayout} {
		if len(km.ByAction[action]) == 0 {
			t.Errorf("expected default binding for action %v", action)
		}
	}
}

func TestPillar6PaneOpsUnreadToggleAndDetachPersist(t *testing.T) {
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not found in PATH; skipping live pillar 6 E2E test")
	}

	tmpDir := t.TempDir()
	xdgState := filepath.Join(tmpDir, "state")
	xdgConfig := filepath.Join(tmpDir, "config")
	xdgRuntime := filepath.Join(tmpDir, "run")
	_ = os.MkdirAll(xdgState, 0o755)
	_ = os.MkdirAll(xdgConfig, 0o755)
	_ = os.MkdirAll(xdgRuntime, 0o755)

	sockPath := filepath.Join(tmpDir, "s.sock")
	ctrlSock := filepath.Join(tmpDir, "c.sock")
	session := fmt.Sprintf("shp6-%d", os.Getpid())
	extraEnv := []string{
		"XDG_STATE_HOME=" + xdgState,
		"XDG_CONFIG_HOME=" + xdgConfig,
		"XDG_RUNTIME_DIR=" + xdgRuntime,
		"HC_SOCKET=" + sockPath,
		"HC_SESSION=" + session,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcBin,
		ExtraEnv: extraEnv,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		cmd := exec.CommandContext(stopCtx, hcBin, "server", "stop")
		cmd.Env = append(os.Environ(), extraEnv...)
		_ = cmd.Run()
	})

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(130, 36)

	cfgPath := filepath.Join(xdgConfig, "ship-herdr", "config.toml")
	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcBin,
		ExtraEnv:      extraEnv,
		ConfigPath:    cfgPath,
		InitialCwd:    tmpDir,
	})

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.state) })
		select {
		case v := <-ch:
			return v
		case <-time.After(3 * time.Second):
			return false
		}
	}
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for: %s", desc)
	}

	runCLI := func(args ...string) (int, string, string) {
		var outBuf, errBuf bytes.Buffer
		code := cli.Run(ctx, args, cli.GlobalOptions{
			Session:       session,
			Socket:        sockPath,
			ControlSocket: ctrlSock,
			HCBinary:      hcBin,
			ExtraEnv:      extraEnv,
			ForceText:     true,
		}, &outBuf, &errBuf)
		return code, outBuf.String(), errBuf.String()
	}

	// Wait for bootstrap + control server.
	var firstAddr string
	var firstPaneID layout.PaneID
	waitFor("initial workspace and control socket ready", func() bool {
		if _, err := os.Stat(ctrlSock); err != nil {
			return false
		}
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			if p == nil || p.TerminalAddr == "" {
				return false
			}
			firstAddr = p.TerminalAddr
			firstPaneID = p.ID
			return true
		})
	})

	// --- PART 1: Toggle Read / Unread (`ctrl+b u`, HERD `u`, and `ship unread`) ---
	_ = client.SendTerminal(ctx, firstAddr, "printf '\\033]7501;app=claude:state=working\\033\\\\\\033]7501;app=claude:state=done\\033\\\\'\n", true)
	waitFor("turn >= 1 and herdr.seen synced to turn", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		return err == nil && term.Turn >= 1 && term.Labels["herdr.seen"] == fmt.Sprintf("%d", term.Turn)
	})

	// 1a. First ctrl+b u -> marks unread (herdr.seen = turn - 1) AND syncs Alert Inbox!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	waitFor("first ctrl+b u marks unread in both HERD and Alerts", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		if err != nil || term.Turn < 1 || term.Labels["herdr.seen"] != fmt.Sprintf("%d", term.Turn-1) {
			return false
		}
		return readState(func(st *state.AppState) bool { return st.UnreadNotificationCount() == 1 })
	})

	// 1b. Second ctrl+b u -> toggles BACK to read (herdr.seen = turn) AND clears Alert Inbox!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	waitFor("second ctrl+b u toggles back to read in both HERD and Alerts", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		if err != nil || term.Turn < 1 || term.Labels["herdr.seen"] != fmt.Sprintf("%d", term.Turn) {
			return false
		}
		return readState(func(st *state.AppState) bool { return st.UnreadNotificationCount() == 0 })
	})

	// 1c. Focus HERD (`ctrl+b a`) and press single key `u` to toggle unread -> read!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'a', tcell.ModNone)
	waitFor("HERD focused", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeNavigate && st.NavigateSection == 1
		})
	})
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	waitFor("HERD 'u' marks highlighted agent unread", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		return err == nil && term.Turn >= 1 && term.Labels["herdr.seen"] == fmt.Sprintf("%d", term.Turn-1)
	})
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	waitFor("second HERD 'u' marks highlighted agent read", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		return err == nil && term.Turn >= 1 && term.Labels["herdr.seen"] == fmt.Sprintf("%d", term.Turn)
	})
	// 1c-2. Press 'R' in HERD to rename highlighted agent -> persists `ship.name` label in herdr-core & syncs pane!
	sim.InjectKey(tcell.KeyRune, 'R', tcell.ModShift)
	waitFor("Rename Agent modal opened from HERD 'R'", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalInput && st.Modal.InputAction == state.InputRenameAgent && st.Modal.TargetAddr == firstAddr
		})
	})
	for _, r := range "architect" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("agent renamed to 'architect' in herdr-core ship.name label and pane", func() bool {
		term, err := client.GetTerminal(ctx, firstAddr)
		if err != nil || term.Labels["ship.name"] != "architect" {
			return false
		}
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			return p != nil && p.CustomName == "architect"
		})
	})
	// CLI `ship rename agent` updates and clears `ship.name` label.
	if code, out, errOut := runCLI("rename", "agent", "architect", "reviewer"); code != 0 || !strings.Contains(out, "renamed to reviewer") {
		t.Fatalf("ship rename agent failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("rename", "agent", "reviewer", ""); code != 0 || !strings.Contains(out, "name cleared") {
		t.Fatalf("ship rename agent clear failed: code=%d out=%q err=%q", code, out, errOut)
	}
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("back to ModeNormal", func() bool {
		return readState(func(st *state.AppState) bool { return st.Mode == state.ModeNormal })
	})

	// 1d. CLI `ship unread`, `ship unread --off`, `ship unread --toggle`.
	if code, out, errOut := runCLI("unread", firstAddr); code != 0 || !strings.Contains(out, "marked unread") {
		t.Fatalf("ship unread failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("unread", firstAddr, "--off"); code != 0 || !strings.Contains(out, "marked read") {
		t.Fatalf("ship unread --off failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("unread", firstAddr, "--toggle"); code != 0 || !strings.Contains(out, "marked unread") {
		t.Fatalf("ship unread --toggle failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := runCLI("unread", firstAddr, "--toggle"); code != 0 || !strings.Contains(out, "marked read") {
		t.Fatalf("ship unread --toggle (2nd) failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// --- PART 2: Break / Join / Move Panes & Layout Presets ---
	// 2a. Split vertical (`ctrl+b v`), record second pane ID & addr.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)
	var secondPaneID layout.PaneID
	var secondAddr string
	waitFor("split created 2 panes", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			if tab == nil || tab.Layout.PaneCount() != 2 {
				return false
			}
			_, _, p := st.FocusedPane()
			if p == nil || p.ID == firstPaneID {
				return false
			}
			secondPaneID = p.ID
			secondAddr = p.TerminalAddr
			return true
		})
	})

	// 2b. Break pane (`ctrl+b !`) -> moves secondPaneID into Tab 2 preserving PaneID!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '!', tcell.ModShift)
	waitFor("ctrl+b ! broke pane into second tab preserving PaneID", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			if ws == nil || len(ws.Tabs) != 2 || ws.ActiveTab != 1 {
				return false
			}
			_, _, p := st.FocusedPane()
			return p != nil && p.ID == secondPaneID && ws.Tabs[0].Layout.PaneCount() == 1
		})
	})

	// 2c. Switch back to Tab 1 and pull secondAddr back in via `ship pane join <addr> -h`.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	waitFor("switched to tab 1", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return ws != nil && ws.ActiveTab == 0
		})
	})
	if code, out, errOut := runCLI("pane", "join", secondAddr, "-h"); code != 0 || !strings.Contains(out, "joined") {
		t.Fatalf("ship pane join failed: code=%d out=%q err=%q", code, out, errOut)
	}
	waitFor("joined pane back into tab 1 horizontally", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			if ws == nil || len(ws.Tabs) != 1 {
				return false
			}
			tab := ws.Tabs[0]
			return tab.Layout.PaneCount() == 2 && tab.Layout.Root.Dir == layout.SplitHorizontal && tab.Layout.Contains(secondPaneID)
		})
	})

	// 2d. Cycle layout preset (`ctrl+b E`) + explicit `ship pane layout main-left` & `tiled`.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'E', tcell.ModShift)
	waitFor("ctrl+b E applied first cycle preset", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.LastLayoutPreset == layout.PresetEqualize
		})
	})
	if code, out, errOut := runCLI("pane", "layout", "main-left"); code != 0 || !strings.Contains(out, "main-left") {
		t.Fatalf("ship pane layout main-left failed: code=%d out=%q err=%q", code, out, errOut)
	}
	waitFor("main-left layout applied", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.LastLayoutPreset == layout.PresetMainLeft && tab.Layout.Root.Dir == layout.SplitVertical && tab.Layout.Root.Ratio > 0.55
		})
	})

	// 2e. Open Move Pane modal (`ctrl+b M`), toggle split dir with Tab, confirm "New tab" break via Enter!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'M', tcell.ModShift)
	waitFor("Move Pane modal open", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalPaneTransfer && st.Modal.LaunchTarget == "vertical"
		})
	})
	sim.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	waitFor("Tab toggled split dir to horizontal", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.LaunchTarget == "horizontal"
		})
	})
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("Enter confirmed break-to-new-tab in Move Pane modal", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return st.Modal == nil && ws != nil && len(ws.Tabs) == 2
		})
	})

	// 2f. CLI `ship pane move --to 1 -v` moves focused pane back into Tab 1 as a vertical split.
	if code, out, errOut := runCLI("pane", "move", "--to", "1", "-v"); code != 0 || !strings.Contains(out, "moved") {
		t.Fatalf("ship pane move failed: code=%d out=%q err=%q", code, out, errOut)
	}
	waitFor("pane moved back into tab 1", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return ws != nil && len(ws.Tabs) == 1 && ws.Tabs[0].Layout.PaneCount() == 2
		})
	})

	// --- PART 3: Clean Detach Synchronous Persistence ---
	// Mutate panel state + custom pane name right before detach so it relies on persistDocSync.
	doneMut := make(chan struct{})
	a.post(func() {
		a.state.PanelSwapped = true
		a.state.PanelOrientation = "vertical"
		if _, _, p := a.state.FocusedPane(); p != nil {
			p.CustomName = "persisted-lead"
		}
		a.state.StateDirty = true
		close(doneMut)
	})
	<-doneMut

	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit cleanly on detach")
	}

	// Verify persisted doc in herdr-core immediately reflects our pre-detach mutations!
	docRes, err := client.DocGet(ctx, state.DocName, "")
	if err != nil {
		t.Fatalf("DocGet after detach: %v", err)
	}
	var saved state.PersistedDoc
	if err := json.Unmarshal(docRes.Value, &saved); err != nil {
		t.Fatalf("unmarshal persisted doc: %v", err)
	}
	if saved.PanelOrientation != "vertical" || saved.PanelSwapped == nil || !*saved.PanelSwapped {
		t.Fatalf("expected panel orientation=vertical and panel_swapped=true in persisted doc, got orient=%q swapped=%v",
			saved.PanelOrientation, saved.PanelSwapped)
	}
	foundCustom := false
	for _, ws := range saved.Workspaces {
		for _, tb := range ws.Tabs {
			for _, p := range tb.Panes {
				if p.CustomName == "persisted-lead" {
					foundCustom = true
				}
			}
		}
	}
	if !foundCustom {
		t.Fatalf("expected persisted-lead pane CustomName in persisted doc, got %+v", saved.Workspaces)
	}
}
