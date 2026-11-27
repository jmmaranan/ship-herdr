package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/state"
	"github.com/herdrdev/ship-herdr/internal/vt"
)

type mapVT map[layout.PaneID]*vt.PaneVT

func (m mapVT) PaneVT(id layout.PaneID) *vt.PaneVT { return m[id] }

func screenText(s tcell.SimulationScreen) string {
	cells, w, h := s.GetContents()
	var sb strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := cells[y*w+x].Runes
			if len(r) == 0 {
				sb.WriteByte(' ')
			} else {
				sb.WriteRune(r[0])
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func TestRenderFullFrameAndModals(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "working"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "blocked"}}
	_, _, p1 := st.AddWorkspace("api", "/srv/api", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")

	vt1 := vt.NewPaneVT(40, 30, 100)
	defer vt1.Close()
	vt1.Write([]byte("\x1b[32mLEFT PANE READY\x1b[0m\r\n"))
	vt2 := vt.NewPaneVT(40, 30, 100)
	defer vt2.Close()
	vt2.Write([]byte("RIGHT PANE BLOCKED\r\n"))

	vts := mapVT{p1.ID: vt1, p2.ID: vt2}
	geom := Render(sim, st, vts, cfg, pal, km, time.Now())

	if len(geom.Panes) != 2 || len(geom.SplitBorders) != 1 {
		t.Fatalf("expected 2 panes and 1 split border, got %d / %d", len(geom.Panes), len(geom.SplitBorders))
	}
	txt := screenText(sim)
	for _, want := range []string{"WORKSPACES", "AGENTS", "LEFT PANE READY", "RIGHT PANE BLOCKED", "hc 0.1.22"} {
		if !strings.Contains(txt, want) {
			t.Errorf("rendered screen missing %q", want)
		}
	}

	// Render Navigator modal and verify overlay text.
	st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: "api"}
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "Session Navigator") {
		t.Errorf("expected Session Navigator modal on screen")
	}
}

func TestRenderAgentIconsAndInheritedTabNames(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(130, 36)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/api",
		Status:  &hc.Status{State: "working", App: "claude"},
		Title:   "⠋ Implement icons",
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/api",
		Status:  &hc.Status{State: "blocked", App: "codex"},
		Title:   "~/srv/api",
	}
	st.Terminals["t3"] = &hc.Terminal{
		Address:    "t3",
		State:      "live",
		Cwd:        "/srv/api",
		Foreground: &hc.Foreground{Name: "nvim", Argv: []string{"nvim", "main.go"}},
	}

	_, _, p1 := st.AddWorkspace("api", "/srv/api", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	st.AddTab(0, "Editor", "t3")
	st.SwitchTab(0)

	vt1 := vt.NewPaneVT(40, 30, 100)
	defer vt1.Close()
	vt2 := vt.NewPaneVT(40, 30, 100)
	defer vt2.Close()
	vts := mapVT{p1.ID: vt1, p2.ID: vt2}

	// Unicode icons (default): Claude ✻, Codex ◎, Neovim ✎ + dynamic & explicit tab names.
	Render(sim, st, vts, cfg, pal, km, time.Now())
	txt := screenText(sim)
	for _, want := range []string{"✻", "◎", "✎", "Implement icons", "Editor", "Claude Code", "Codex"} {
		if !strings.Contains(txt, want) {
			t.Errorf("unicode render missing %q\nscreen:\n%s", want, txt)
		}
	}

	// Symbols status indicators mode renders ◐ (working) and × (blocked) when spinner animation is off.
	cfg.StatusIndicators = "symbols"
	cfg.AnimateSpinner = false
	Render(sim, st, vts, cfg, pal, km, time.Now())
	txt = screenText(sim)
	if !strings.Contains(txt, "◐") || !strings.Contains(txt, "×") {
		t.Errorf("symbols status mode missing ◐ or ×\nscreen:\n%s", txt)
	}
	cfg.AnimateSpinner = true

	// IconStyle = "off" removes agent glyphs while preserving inherited tab titles.
	cfg.IconStyle = "off"
	Render(sim, st, vts, cfg, pal, km, time.Now())
	txt = screenText(sim)
	if strings.Contains(txt, "✻") || strings.Contains(txt, "◎") {
		t.Errorf("icon_style=off should not render agent glyphs")
	}
	if !strings.Contains(txt, "Implement icons") || !strings.Contains(txt, "Editor") {
		t.Errorf("icon_style=off should still render tab names")
	}

	// Settings modal displays Agent icons and Status indicators toggles.
	cfg.IconStyle = "unicode"
	st.Modal = &state.ModalState{Kind: state.ModalSettings}
	Render(sim, st, vts, cfg, pal, km, time.Now())
	txt = screenText(sim)
	for _, want := range []string{"Agent icons", "Status indicators"} {
		if !strings.Contains(txt, want) {
			t.Errorf("settings modal missing %q", want)
		}
	}
}

func TestRenderSubAgentTreePinnedAndReconnectBadge(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = false
	st.Reconnecting = true
	st.ReconnectAttempt = 3
	parent := "t1"
	subName := "researcher"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/api",
		Status:  &hc.Status{State: "working", App: "claude"},
		Labels:  map[string]string{"herdr.pinned": "1"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/api",
		Name:    &subName,
		Parent:  &parent,
		Status:  &hc.Status{State: "working", App: "codex"},
	}
	_, _, p1 := st.AddWorkspace("api", "/srv/api", "", "t1")

	vt1 := vt.NewPaneVT(40, 28, 100)
	defer vt1.Close()
	Render(sim, st, mapVT{p1.ID: vt1}, cfg, pal, km, time.Now())
	txt := screenText(sim)
	for _, want := range []string{"★", "└ ", "researcher", "hc reconnecting (#3)…"} {
		if !strings.Contains(txt, want) {
			t.Errorf("expected %q in rendered frame\nscreen:\n%s", want, txt)
		}
	}
}

func TestRenderLauncherModalAndAnimatedSpinner(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.Templates = []hc.TemplateInfo{{Name: "reviewer", Description: "PR review agent"}}
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/api",
		Status:  &hc.Status{State: "working", App: "claude"},
	}
	_, _, p1 := st.AddWorkspace("api", "/srv/api", "", "t1")
	vt1 := vt.NewPaneVT(40, 28, 100)
	defer vt1.Close()

	// Spinner advances through Braille frames every 100ms when enabled, and stays static when disabled.
	t0 := time.Unix(0, 0)
	t1 := t0.Add(100 * time.Millisecond)
	r0, _ := StatusDotForWordAt("working", false, "dots", true, pal, t0)
	r1, _ := StatusDotForWordAt("working", false, "dots", true, pal, t1)
	if r0 == r1 || r0 != brailleSpinnerFrames[0] || r1 != brailleSpinnerFrames[1] {
		t.Fatalf("expected Braille spinner progression %q -> %q, got %q -> %q", brailleSpinnerFrames[0], brailleSpinnerFrames[1], r0, r1)
	}
	staticDot, _ := StatusDotForWordAt("working", false, "dots", false, pal, t1)
	if staticDot != '●' {
		t.Fatalf("expected static dot when animate=false, got %q", staticDot)
	}

	// Render with working agent -> Braille frame appears in sidebar/tab.
	Render(sim, st, mapVT{p1.ID: vt1}, cfg, pal, km, t1)
	if !strings.ContainsRune(screenText(sim), brailleSpinnerFrames[1]) {
		t.Errorf("expected animated Braille spinner rune %q on screen", brailleSpinnerFrames[1])
	}

	// Render Quick Agent Launcher modal.
	installed := map[string]bool{"claude": true}
	st.Modal = &state.ModalState{
		Kind:          state.ModalLauncher,
		Title:         "Launch Agent / Terminal",
		LauncherItems: st.BuildLauncherItems(installed, ""),
	}
	Render(sim, st, mapVT{p1.ID: vt1}, cfg, pal, km, t1)
	txt := screenText(sim)
	for _, want := range []string{"Launch Agent / Terminal", "Terminal", "Claude Code", "reviewer", "not installed"} {
		if !strings.Contains(txt, want) {
			t.Errorf("launcher modal missing %q\nscreen:\n%s", want, txt)
		}
	}

	// Task prompt mode inside launcher modal.
	st.Modal.PromptMode = true
	st.Modal.Extra = "Claude Code"
	st.Modal.TaskPrompt = "audit auth flow"
	Render(sim, st, mapVT{p1.ID: vt1}, cfg, pal, km, t1)
	txt = screenText(sim)
	if !strings.Contains(txt, "Task ›") || !strings.Contains(txt, "audit auth flow") {
		t.Errorf("launcher prompt mode missing Task prompt\nscreen:\n%s", txt)
	}

	// Settings rows include the 3 new ergonomics settings.
	rows := BuildSettingsRows(cfg)
	foundKeys := map[string]bool{}
	for _, r := range rows {
		foundKeys[r.Key] = true
	}
	for _, k := range []string{"animate_spinner", "notifications", "bell_on_alert"} {
		if !foundKeys[k] {
			t.Errorf("Settings rows missing %q", k)
		}
	}
}

func TestNotifySequenceFormattingAndSanitization(t *testing.T) {
	if got := DetectNotifyBackendEnv("ghostty", "xterm-256color", ""); got != NotifyBackendGhostty {
		t.Fatalf("ghostty backend = %v", got)
	}
	if got := DetectNotifyBackendEnv("", "xterm-kitty", ""); got != NotifyBackendKitty {
		t.Fatalf("kitty backend = %v", got)
	}
	if got := DetectNotifyBackendEnv("", "xterm-256color", "1"); got != NotifyBackendKitty {
		t.Fatalf("kitty window id backend = %v", got)
	}
	if got := DetectNotifyBackendEnv("iTerm.app", "", ""); got != NotifyBackendITerm2 {
		t.Fatalf("iterm backend = %v", got)
	}
	if got := DetectNotifyBackendEnv("WezTerm", "", ""); got != NotifyBackendWezTerm {
		t.Fatalf("wezterm backend = %v", got)
	}

	// Sanitization strips ESC, BEL, ST, and newlines.
	clean := SanitizeNotifyText("hi\x1b]9;pwn\x07\x9c\nthere\r\tok")
	if strings.ContainsAny(clean, "\x1b\x07\n\r\t") || strings.ContainsRune(clean, '\u009c') {
		t.Fatalf("SanitizeNotifyText left unsafe chars: %q", clean)
	}

	osc9 := string(BuildTerminalNotification(NotifyBackendGhostty, "Claude", "done", false))
	if osc9 != "\x1b]9;Claude: done\x1b\\" {
		t.Fatalf("osc9 = %q", osc9)
	}
	osc99 := string(BuildTerminalNotification(NotifyBackendKitty, "Claude", "blocked", false))
	if osc99 != "\x1b]99;i=1:d=0;Claude\x1b\\\x1b]99;i=1:p=body;blocked\x1b\\" {
		t.Fatalf("osc99 = %q", osc99)
	}
	tmuxWrapped := string(BuildTerminalNotification(NotifyBackendGhostty, "Claude", "done", true))
	if !strings.HasPrefix(tmuxWrapped, "\x1bPtmux;\x1b\x1b]9;Claude: done\x1b\x1b\\") || !strings.HasSuffix(tmuxWrapped, "\x1b\\") {
		t.Fatalf("tmux passthrough = %q", tmuxWrapped)
	}
}

func TestClipboardImageMagicValidationAndSave(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x01}
	jpgBytes := []byte{0xff, 0xd8, 0xff, 0xe0}
	gifBytes := []byte("GIF89a\x01\x00")
	webpBytes := []byte("RIFF\x00\x00\x00\x00WEBP")
	bmpBytes := []byte("BM\x00\x00")

	if !MatchesImageMagic("png", pngBytes) || !MatchesImageMagic("jpg", jpgBytes) ||
		!MatchesImageMagic("gif", gifBytes) || !MatchesImageMagic("webp", webpBytes) || !MatchesImageMagic("bmp", bmpBytes) {
		t.Fatalf("expected valid image headers to match")
	}
	if MatchesImageMagic("png", []byte("not a png at all")) {
		t.Fatalf("plain text must not pass png magic check")
	}

	dir := filepath.Join(t.TempDir(), "imgs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stale := filepath.Join(dir, "clip-stale.png")
	if err := os.WriteFile(stale, pngBytes, 0o600); err != nil {
		t.Fatalf("write stale: %v", err)
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-48 * time.Hour)
	_ = os.Chtimes(stale, oldTime, oldTime)

	saved, err := SaveClipboardImageInDir(dir, &ClipboardImage{Bytes: pngBytes, Ext: "png"}, now)
	if err != nil {
		t.Fatalf("SaveClipboardImageInDir: %v", err)
	}
	info, err := os.Stat(saved)
	if err != nil {
		t.Fatalf("stat saved: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("saved file perm = %o, want 0600", perm)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale clip file >24h old to be pruned")
	}
}
