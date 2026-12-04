package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestConfigAutoReloadDebounceAndParseErrorPreservation(t *testing.T) {
	t.Cleanup(func() { programs.ApplyOverrides(nil) })

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("theme = \"catppuccin\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	a := New(sim, nil, Options{ConfigPath: cfgPath})
	if a.cfg.Theme != "catppuccin" {
		t.Fatalf("initial theme = %q, want catppuccin", a.cfg.Theme)
	}

	t0 := time.Now()
	if a.checkConfigAutoReload(t0) {
		t.Fatalf("expected no reload when config.toml is unchanged")
	}

	// Atomically replace config.toml with new theme and custom agent override.
	newCfg := "theme = \"nord\"\n\n[agents.hotbot]\nname = \"HotBot\"\nrun = [\"hotbot\"]\n"
	tmpPath := filepath.Join(dir, "config.toml.tmp")
	if err := os.WriteFile(tmpPath, []byte(newCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ensure mtime advances even on coarse filesystems.
	future := t0.Add(2 * time.Second)
	_ = os.Chtimes(tmpPath, future, future)
	if err := os.Rename(tmpPath, cfgPath); err != nil {
		t.Fatal(err)
	}

	// First check records pending signature (debounce).
	if a.checkConfigAutoReload(t0.Add(100 * time.Millisecond)) {
		t.Fatalf("expected debounce on first change detection")
	}
	// Still within 400ms settle window.
	if a.checkConfigAutoReload(t0.Add(300 * time.Millisecond)) {
		t.Fatalf("expected debounce within 400ms settle window")
	}
	// After settle window, reloads theme and [agents.hotbot].
	if !a.checkConfigAutoReload(t0.Add(600 * time.Millisecond)) {
		t.Fatalf("expected auto-reload after debounce window")
	}
	if a.cfg.Theme != "nord" {
		t.Fatalf("expected theme=nord after auto-reload, got %q", a.cfg.Theme)
	}
	if info := programs.Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "hotbot", Argv: []string{"hotbot"}}}); !info.IsAgent || info.Key != "hotbot" || info.Name != "HotBot" {
		t.Fatalf("expected [agents.hotbot] loaded on auto-reload, got info=%+v", info)
	}

	// Self-save via a.saveConfig() updates configSig and does not trigger spurious auto-reload.
	a.cfg.SidebarWidth = 34
	if err := a.saveConfig(); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	if a.checkConfigAutoReload(t0.Add(2 * time.Second)) {
		t.Fatalf("expected self-save not to trigger spurious auto-reload")
	}

	// Broken TOML preserves previous working config and surfaces diagnostic.
	badPath := filepath.Join(dir, "config.toml.bad")
	if err := os.WriteFile(badPath, []byte("theme = [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(badPath, future2, future2)
	if err := os.Rename(badPath, cfgPath); err != nil {
		t.Fatal(err)
	}
	_ = a.checkConfigAutoReload(t0.Add(3 * time.Second))
	if !a.checkConfigAutoReload(t0.Add(4 * time.Second)) {
		t.Fatalf("expected broken config check to report toast/diagnostic")
	}
	if a.cfg.Theme != "nord" {
		t.Fatalf("expected previous working theme=nord preserved on parse error, got %q", a.cfg.Theme)
	}
	if a.state.ConfigDiagnostic == "" {
		t.Fatalf("expected ConfigDiagnostic populated on parse error")
	}

	// Auto-reload is deferred while Settings or dirty Keybindings modal is open.
	goodPath := filepath.Join(dir, "config.toml.good")
	if err := os.WriteFile(goodPath, []byte("theme = \"dracula\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future3 := future2.Add(2 * time.Second)
	_ = os.Chtimes(goodPath, future3, future3)
	if err := os.Rename(goodPath, cfgPath); err != nil {
		t.Fatal(err)
	}
	a.state.Modal = &state.ModalState{Kind: state.ModalSettings}
	if a.checkConfigAutoReload(t0.Add(5 * time.Second)) {
		t.Fatalf("expected auto-reload deferred while ModalSettings is open")
	}
	a.state.Modal = &state.ModalState{Kind: state.ModalHelp, KeysDirty: true}
	if a.checkConfigAutoReload(t0.Add(6 * time.Second)) {
		t.Fatalf("expected auto-reload deferred while dirty ModalHelp is open")
	}
	a.state.Modal = nil
	_ = a.checkConfigAutoReload(t0.Add(7 * time.Second))
	if !a.checkConfigAutoReload(t0.Add(8*time.Second)) || a.cfg.Theme != "dracula" {
		t.Fatalf("expected deferred auto-reload to apply once modal closed, theme=%q", a.cfg.Theme)
	}
}

func TestInteractiveCLIPromptAndPickControlRPC(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	sockDir, err := os.MkdirTemp("/tmp", "sh-pr-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "c.sock")
	a := New(sim, nil, Options{
		ControlSocket: sockPath,
		ConfigPath:    filepath.Join(t.TempDir(), "config.toml"),
	})
	a.cfg.CheckUpdates = false
	_ = config.Default()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for: %s", desc)
	}
	readState := func(fn func() bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn() })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}

	waitFor("control socket ready", func() bool {
		return a.ControlSocketPath() != ""
	})

	// 1. ui.prompt: user types "v0.3.7" and presses Enter.
	promptReplyCh := make(chan control.Reply, 1)
	go func() {
		rep, err := control.Send(ctx, sockPath, control.Request{
			Op:      "do",
			Command: "ui.prompt",
			Args:    map[string]any{"title": "Release", "prompt": "Tag name?"},
		})
		if err != nil {
			t.Errorf("ui.prompt Send error: %v", err)
			return
		}
		promptReplyCh <- rep
	}()
	waitFor("InputCLIPrompt modal open", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalInput && a.state.Modal.InputAction == state.InputCLIPrompt
		})
	})
	for _, r := range "v0.3.7" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	rep := <-promptReplyCh
	if !rep.OK {
		t.Fatalf("ui.prompt failed: %+v", rep)
	}
	var promptOut struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(rep.Data, &promptOut); err != nil || promptOut.Value != "v0.3.7" {
		t.Fatalf("ui.prompt value = %q (err=%v), want v0.3.7", promptOut.Value, err)
	}

	// 2. ui.pick: user filters "stag" and presses Enter -> returns "staging" with index 1.
	pickReplyCh := make(chan control.Reply, 1)
	go func() {
		rep, err := control.Send(ctx, sockPath, control.Request{
			Op:      "do",
			Command: "ui.pick",
			Args:    map[string]any{"title": "Env", "choices": []string{"dev", "staging", "prod"}},
		})
		if err != nil {
			t.Errorf("ui.pick Send error: %v", err)
			return
		}
		pickReplyCh <- rep
	}()
	waitFor("ModalPicker open", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPicker
		})
	})
	for _, r := range "stag" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	pickRep := <-pickReplyCh
	if !pickRep.OK {
		t.Fatalf("ui.pick failed: %+v", pickRep)
	}
	var pickOut struct {
		Value string `json:"value"`
		Index int    `json:"index"`
	}
	if err := json.Unmarshal(pickRep.Data, &pickOut); err != nil || pickOut.Value != "staging" || pickOut.Index != 1 {
		t.Fatalf("ui.pick = %+v (err=%v), want {Value:staging Index:1}", pickOut, err)
	}

	// 3. ui.pick cancelled with Esc returns OK=false, Error="cancelled".
	cancelReplyCh := make(chan control.Reply, 1)
	go func() {
		rep, err := control.Send(ctx, sockPath, control.Request{
			Op:      "do",
			Command: "ui.pick",
			Args:    map[string]any{"choices": []string{"a", "b"}},
		})
		if err != nil {
			t.Errorf("ui.pick cancel Send error: %v", err)
			return
		}
		cancelReplyCh <- rep
	}()
	waitFor("ModalPicker open for cancel", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPicker
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	cancelRep := <-cancelReplyCh
	if cancelRep.OK || cancelRep.Error != "cancelled" {
		t.Fatalf("expected cancelled reply, got %+v", cancelRep)
	}

	// 4. Replacing an active ui.pick modal with openBoardModal() immediately cancels the waiting caller.
	orphanReplyCh := make(chan control.Reply, 1)
	go func() {
		rep, err := control.Send(ctx, sockPath, control.Request{
			Op:      "do",
			Command: "ui.pick",
			Args:    map[string]any{"choices": []string{"x", "y"}},
		})
		if err != nil {
			t.Errorf("ui.pick orphan Send error: %v", err)
			return
		}
		orphanReplyCh <- rep
	}()
	waitFor("ModalPicker open before replacement", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPicker
		})
	})
	a.post(func() {
		a.openBoardModal()
		a.markDirty()
	})
	select {
	case rep := <-orphanReplyCh:
		if rep.OK || rep.Error != "cancelled" {
			t.Fatalf("expected orphaned ui.pick to cancel immediately, got %+v", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for orphaned ui.pick cancellation")
	}

	// 5. While another modal (Board) is open, ui.prompt returns busy error without clobbering it.
	busyRep, err := control.Send(ctx, sockPath, control.Request{
		Op:      "do",
		Command: "ui.prompt",
		Args:    map[string]any{"prompt": "should fail"},
	})
	if err != nil {
		t.Fatalf("ui.prompt busy Send error: %v", err)
	}
	if busyRep.OK || !readState(func() bool { return a.state.Modal != nil && a.state.Modal.Kind == state.ModalBoard }) {
		t.Fatalf("expected ui.prompt refused while ModalBoard is open, got %+v", busyRep)
	}
}
