package ui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/vt"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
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
	st.SidebarPanelMode = "split"
	geom := Render(sim, st, vts, cfg, pal, km, time.Now())

	tabPanes := 0
	for _, p := range geom.Panes {
		if !state.IsDockPaneID(p.ID) {
			tabPanes++
		}
	}
	tabSplits := 0
	for _, sb := range geom.SplitBorders {
		if sb.Source == "" {
			tabSplits++
		}
	}
	if tabPanes != 2 || tabSplits != 1 {
		t.Fatalf("expected 2 tab panes and 1 tab split border, got %d / %d (total %d / %d)",
			tabPanes, tabSplits, len(geom.Panes), len(geom.SplitBorders))
	}
	txt := screenText(sim)
	for _, want := range []string{"SPACES", "HERD", "AGENTS", "LEFT PANE READY", "RIGHT PANE BLOCKED", "hc 0.1.22"} {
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
	st.SidebarActiveTab = 1
	Render(sim, st, mapVT{p1.ID: vt1}, cfg, pal, km, time.Now())
	txt := screenText(sim)
	for _, want := range []string{"PINNED (2)", "└ ", "researcher", "hc reconnecting (#3)…"} {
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

	// Spinner advances through vertically-centered middle-row Braille frames every 100ms when enabled.
	for i, r := range brailleSpinnerFrames {
		bits := r - 0x2800
		if bits == 0 || (bits&(0x01|0x08|0x40|0x80)) != 0 {
			t.Fatalf("brailleSpinnerFrames[%d] = %q (U+%04X) should use only middle rows 2 & 3 (dots 2,3,5,6)", i, r, r)
		}
	}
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
	st.Modal.LauncherMode = state.LauncherTask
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

func TestSidebarScrollingGroupHeadersStatusMsgAndTabOverflow(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(110, 24)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"

	// Create 12 workspaces and 22 terminals (mix of Claude, Gemini, Codex, and plain shells).
	for i := 0; i < 12; i++ {
		addr := fmt.Sprintf("t%d", i+1)
		switch i % 4 {
		case 0:
			st.Terminals[addr] = &hc.Terminal{
				Address: addr, State: "live", Cwd: fmt.Sprintf("/srv/ws%d", i),
				Status: &hc.Status{State: "blocked", App: "claude", Message: "Waiting for bash approval"},
			}
		case 1:
			st.Terminals[addr] = &hc.Terminal{
				Address: addr, State: "live", Cwd: fmt.Sprintf("/srv/ws%d", i),
				Status: &hc.Status{State: "working", App: "gemini"},
			}
		case 2:
			st.Terminals[addr] = &hc.Terminal{
				Address: addr, State: "live", Cwd: fmt.Sprintf("/srv/ws%d", i),
				Status: &hc.Status{State: "idle", App: "codex"},
			}
		default:
			st.Terminals[addr] = &hc.Terminal{
				Address: addr, State: "live", Cwd: fmt.Sprintf("/srv/ws%d", i),
				Argv: []string{"/bin/zsh"},
			}
		}
		st.AddWorkspace(fmt.Sprintf("proj-%02d", i+1), fmt.Sprintf("/srv/ws%d", i), "", addr)
	}
	st.SwitchWorkspace(0)
	// Split workspace 0 tab 0 so split pane header is shown, and add 11 more tabs to overflow tab bar!
	st.Terminals["t99"] = &hc.Terminal{
		Address: "t99", State: "live", Cwd: "/srv/ws0",
		Status: &hc.Status{State: "working", App: "claude", Message: "Running unit tests"},
	}
	st.SplitFocusedPane(layout.SplitVertical, "t99")
	for j := 0; j < 11; j++ {
		addr := fmt.Sprintf("tx%d", j)
		st.Terminals[addr] = &hc.Terminal{Address: addr, State: "live", Cwd: "/srv/ws0", Argv: []string{"bash"}}
		st.AddTabWithFocus(0, fmt.Sprintf("feature-tab-%02d", j+2), addr, false)
	}

	st.SidebarPanelMode = "split"
	geom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txt := screenText(sim)

	// Overflow indicators on sidebar (▼) and tab bar (▶ + visible '+').
	if !geom.SidebarWSHasBelow || !geom.SidebarAgentHasBelow {
		t.Fatalf("expected both sidebar sections to overflow below: wsBelow=%v agBelow=%v",
			geom.SidebarWSHasBelow, geom.SidebarAgentHasBelow)
	}
	if geom.SidebarGroupRect.Empty() || geom.SidebarSortRect.Empty() || geom.SidebarFilterRect.Empty() {
		t.Fatalf("expected clickable divider badge rects to be populated: g=%+v s=%+v f=%+v",
			geom.SidebarGroupRect, geom.SidebarSortRect, geom.SidebarFilterRect)
	}
	if !geom.TabHasRight || geom.TabScrollRightRect.Empty() || geom.NewTabRect.Empty() {
		t.Fatalf("expected tab bar overflow right indicator and visible '+' button: hasRight=%v right=%+v plus=%+v",
			geom.TabHasRight, geom.TabScrollRightRect, geom.NewTabRect)
	}
	for _, want := range []string{"AGENTS", "▼", "▶", "Running unit tests"} {
		if !strings.Contains(txt, want) {
			t.Errorf("initial overflow frame missing %q\nscreen:\n%s", want, txt)
		}
	}

	// Scroll both sidebar sections and tab bar manually -> ▲ and ◀ appear, manual tab scroll sticks!
	st.SidebarWSScroll = 4
	st.SidebarAgentScroll = 6
	ws := st.CurrentWorkspace()
	ws.TabScroll = 4
	ws.TabScrollManual = true
	geom2 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txt2 := screenText(sim)
	if !geom2.SidebarWSHasAbove || !geom2.SidebarAgentHasAbove {
		t.Fatalf("expected sidebar scroll-up indicators after scrolling: wsAbove=%v agAbove=%v",
			geom2.SidebarWSHasAbove, geom2.SidebarAgentHasAbove)
	}
	if !geom2.TabHasLeft || geom2.TabScrollLeftRect.Empty() || ws.TabScroll != 4 {
		t.Fatalf("expected manual tab scroll=4 with left indicator, got hasLeft=%v scroll=%d",
			geom2.TabHasLeft, ws.TabScroll)
	}
	if !strings.Contains(txt2, "▲") || !strings.Contains(txt2, "◀") {
		t.Errorf("scrolled frame missing ▲ or ◀\nscreen:\n%s", txt2)
	}

	// Group by agent renders per-agent headers (CLAUDE CODE, GEMINI, CODEX).
	st.SidebarGroupBy = "agent"
	st.SidebarAgentScroll = 0
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtAg := screenText(sim)
	if !strings.Contains(txtAg, "CLAUDE CODE") {
		t.Errorf("group_by=agent frame missing CLAUDE CODE header\nscreen:\n%s", txtAg)
	}

	// Verify divider sort badges across the full 6-step asc/desc cycle: stat↓ -> stat↑ -> new↓ -> new↑ -> A-Z -> Z-A.
	stBadge := state.NewAppState()
	wantBadges := []string{"stat↓", "stat↑", "new↓", "new↑", "A-Z", "Z-A", "stat↓"}
	for i, want := range wantBadges {
		_, sLbl, _ := sidebarDividerBadgeLabels(stBadge)
		if sLbl != want {
			t.Errorf("sort badge step %d: got %q, want %q", i, sLbl, want)
		}
		stBadge.CycleSidebarSort()
	}

	// Verify status line displays ship version beside hc version AND live HERD sort/group/filter indicator when HERD is focused.
	sim.SetSize(140, 30)
	st.ShipVersion = "0.1.2"
	st.FocusedDockPane = state.DockSpacesPaneID
	st.NavigateSection = 1
	st.SidebarGroupBy = "type"
	st.SidebarSortBy = "updated"
	st.SidebarSortDir = "desc"
	st.SidebarAttentionOnly = false
	gHerd := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtHerd := screenText(sim)
	if !strings.Contains(txtHerd, "ship 0.1.2  hc 0.1.22") {
		t.Errorf("status bar missing ship version beside hc version:\n%s", txtHerd)
	}
	if strings.Contains(txtHerd, " live") {
		t.Errorf("status bar should omit agent/terminal live count:\n%s", txtHerd)
	}
	if gHerd.StatusKeysRect.Empty() || !strings.Contains(txtHerd, "KEYS") {
		t.Errorf("status bar missing clickable KEYS chip beside mode badge:\n%s", txtHerd)
	}
	st.Mode = state.ModeNormal

	// Settings modal displays all 5 sidebar/layout controls and lower-right esc Close.
	sim.SetSize(110, 36)
	st.Modal = &state.ModalState{Kind: state.ModalSettings}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtSet := screenText(sim)
	for _, want := range []string{"Layout mode", "Sidebar group", "Sidebar sort", "Sort order", "Attention filter", "esc Close"} {
		if !strings.Contains(txtSet, want) {
			t.Errorf("settings modal missing %q\nscreen:\n%s", want, txtSet)
		}
	}
}

func TestResponsiveMobileLayoutInboxDrawerAutoZoomCompactBarsAndModals(t *testing.T) {
	// 1. Viewport auto-detection and overrides.
	if IsMobileViewport(120, 40, "auto") {
		t.Fatalf("120x40 auto should be desktop")
	}
	if !IsMobileViewport(45, 30, "auto") || !IsMobileViewport(60, 40, "auto") || !IsMobileViewport(75, 110, "auto") {
		t.Fatalf("narrow viewports (<80 cols) should auto-detect mobile")
	}
	if IsMobileViewport(90, 120, "auto") || !IsVerticalPanelOrientation(90, 120, "auto") {
		t.Fatalf("portrait desktop monitor (90x120) should use vertical desktop panels, not mobile")
	}
	if !IsMobileViewport(120, 40, "mobile") {
		t.Fatalf("explicit mobile override should force mobile on 120x40")
	}
	if IsMobileViewport(45, 30, "desktop") {
		t.Fatalf("explicit desktop override should force desktop on 45x30")
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.Machines = []hc.MachineView{{Name: "prod-box", State: "connected", Target: "ubuntu@prod.internal"}}
	st.Templates = []hc.TemplateInfo{{Name: "reviewer", Description: "Code review agent"}}

	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/mobile-app",
		Status: &hc.Status{State: "blocked", App: "claude", Message: "Approve shell?"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/srv/mobile-app",
		Status: &hc.Status{State: "working", App: "codex"},
	}
	st.Terminals["t3"] = &hc.Terminal{
		Address: "t3", State: "live", Cwd: "/srv/mobile-app",
		Argv: []string{"/bin/zsh"},
	}
	st.Terminals["t4"] = &hc.Terminal{
		Address: "t4", State: "live", Cwd: "/srv/backend",
		Status: &hc.Status{State: "idle", App: "gemini"},
	}

	_, tab0, p1 := st.AddWorkspace("mobile-app", "/srv/mobile-app", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	p3 := st.SplitFocusedPane(layout.SplitHorizontal, "t3")
	for i := 0; i < 4; i++ {
		addr := fmt.Sprintf("tx%d", i)
		st.Terminals[addr] = &hc.Terminal{Address: addr, State: "live", Cwd: "/srv/mobile-app", Argv: []string{"bash"}}
		st.AddTabWithFocus(0, fmt.Sprintf("long-feature-tab-%d", i+2), addr, false)
	}
	st.AddWorkspace("backend", "/srv/backend", "", "t4")
	st.SwitchWorkspace(0)
	tab0.Layout.SetFocus(p1.ID)

	vt1 := vt.NewPaneVT(45, 26, 100)
	defer vt1.Close()
	vt1.Write([]byte("PANE-ONE-BODY\r\n"))
	vt2 := vt.NewPaneVT(45, 26, 100)
	defer vt2.Close()
	vt2.Write([]byte("PANE-TWO-BODY\r\n"))
	vt3 := vt.NewPaneVT(45, 26, 100)
	defer vt3.Close()
	vt3.Write([]byte("PANE-THREE-BODY\r\n"))
	vts := mapVT{p1.ID: vt1, p2.ID: vt2, p3.ID: vt3}

	// 2. Desktop (120x40): expanded sidebar + collapsed Code drawer (no vertical rail; [ « ] expand button on TabBar right edge) + all 3 split panes visible.
	sim.SetSize(120, 40)
	deskGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	if deskGeom.IsMobile || deskGeom.SidebarRect.Empty() || !deskGeom.CodeRailRect.Empty() || !deskGeom.InboxButtonRect.Empty() || deskGeom.DrawerButtonRect.Empty() {
		t.Fatalf("desktop geometry invalid: mobile=%v sidebar=%+v codeRail=%+v spacesBtn=%+v codeBtn=%+v",
			deskGeom.IsMobile, deskGeom.SidebarRect, deskGeom.CodeRailRect, deskGeom.InboxButtonRect, deskGeom.DrawerButtonRect)
	}
	tabPanes := 0
	for _, p := range deskGeom.Panes {
		if !state.IsDockPaneID(p.ID) {
			tabPanes++
		}
	}
	tabSplits := 0
	for _, sb := range deskGeom.SplitBorders {
		if sb.Source == "" {
			tabSplits++
		}
	}
	if tabPanes != 3 || tabSplits != 2 {
		t.Fatalf("desktop expected 3 tab panes and 2 tab split borders, got %d / %d (total %d / %d)",
			tabPanes, tabSplits, len(deskGeom.Panes), len(deskGeom.SplitBorders))
	}

	// 3. Phone (45x30): unpinned sidebar, non-destructive single-pane auto-zoom, [1/3] badge, ▤•1 button, compact status bar with SHIP + hc versions.
	st.ShipVersion = "0.1.2"
	sim.SetSize(45, 30)
	mobGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	mobTxt := screenText(sim)
	if !mobGeom.IsMobile || !mobGeom.SidebarRect.Empty() || mobGeom.TerminalArea.W != 45 {
		t.Fatalf("mobile geometry invalid: mobile=%v sidebar=%+v termArea=%+v",
			mobGeom.IsMobile, mobGeom.SidebarRect, mobGeom.TerminalArea)
	}
	if len(mobGeom.Panes) != 1 || len(mobGeom.SplitBorders) != 0 || tab0.Zoomed || tab0.Layout.PaneCount() != 3 {
		t.Fatalf("mobile auto-zoom must show 1 pane non-destructively: panes=%d borders=%d zoomed=%v count=%d",
			len(mobGeom.Panes), len(mobGeom.SplitBorders), tab0.Zoomed, tab0.Layout.PaneCount())
	}
	if mobGeom.PaneCycleRect.Empty() || !mobGeom.StatusModeRect.Empty() || mobGeom.NewTabRect.Empty() || mobGeom.MobileNavRect.Empty() {
		t.Fatalf("mobile interactive rects invalid: cycle=%+v menu=%+v plus=%+v nav=%+v",
			mobGeom.PaneCycleRect, mobGeom.StatusModeRect, mobGeom.NewTabRect, mobGeom.MobileNavRect)
	}
	for _, want := range []string{"1/3", "PANE-ONE-BODY", "Ship", "Spaces", "Herd", "Files"} {
		if !strings.Contains(mobTxt, want) {
			t.Errorf("mobile frame missing %q\nscreen:\n%s", want, mobTxt)
		}
	}
	if strings.Contains(mobTxt, "≡") {
		t.Errorf("mobile top bar should omit removed ≡ hamburger button\nscreen:\n%s", mobTxt)
	}
	if strings.Contains(mobTxt, "PANE-TWO-BODY") || strings.Contains(mobTxt, "/srv/mobile-app") || strings.Contains(mobTxt, "8 live") {
		t.Errorf("mobile frame should auto-zoom single pane and omit desktop cwd/live suffix\nscreen:\n%s", mobTxt)
	}

	// 4. Full-screen Mobile Spaces/Herd panel on 45x30 renders borderless with bottom island bar acting as tabs.
	st.MobileInboxOpen = true
	st.FocusedDockPane = state.DockSpacesPaneID
	st.NavigateSection = 0
	st.SidebarActiveTab = 0
	inboxGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	inboxTxt := screenText(sim)
	if !inboxGeom.MobileInboxOpen || inboxGeom.SidebarRect != inboxGeom.TerminalArea || inboxGeom.SidebarResizeX != -1 {
		t.Fatalf("mobile inbox drawer geometry invalid: open=%v sidebar=%+v term=%+v resizeX=%d",
			inboxGeom.MobileInboxOpen, inboxGeom.SidebarRect, inboxGeom.TerminalArea, inboxGeom.SidebarResizeX)
	}
	if !inboxGeom.SidebarTabSpacesRect.Empty() || !inboxGeom.SidebarTabHerdRect.Empty() || inboxGeom.SidebarMenuRect.Empty() {
		t.Fatalf("expected borderless mobile Spaces header (no duplicate inner tabs, trailing ⋮ menu), got sp=%+v hd=%+v menu=%+v",
			inboxGeom.SidebarTabSpacesRect, inboxGeom.SidebarTabHerdRect, inboxGeom.SidebarMenuRect)
	}
	for _, want := range []string{"Spaces", "Herd"} {
		if !strings.Contains(inboxTxt, want) {
			t.Errorf("mobile spaces frame missing %q\nscreen:\n%s", want, inboxTxt)
		}
	}
	if strings.Contains(inboxTxt, "INBOX") {
		t.Errorf("mobile spaces frame should use unified Spaces/Herd labels, not INBOX:\n%s", inboxTxt)
	}
	if strings.Contains(inboxTxt, "PANE-ONE-BODY") {
		t.Errorf("mobile inbox should cover panes completely")
	}

	// Switching to HERD tab on mobile shows HERD filter/sort/group controls + AGENTS + trailing pin/menu buttons.
	st.NavigateSection = 1
	st.SidebarActiveTab = 1
	herdGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	herdTxt := screenText(sim)
	if herdGeom.SidebarGroupRect.Empty() || herdGeom.SidebarSortRect.Empty() || herdGeom.SidebarFilterRect.Empty() {
		t.Fatalf("mobile HERD tab missing header badge rects")
	}
	if !strings.Contains(herdTxt, "AGENTS") {
		t.Errorf("mobile HERD tab frame missing AGENTS\nscreen:\n%s", herdTxt)
	}

	// Mobile Drawer mode uses M3 Connected Button Group (Files / Changes).
	st.MobileInboxOpen = false
	st.FocusedDockPane = state.DockFilesPaneID
	st.Drawer.Open = true
	st.Drawer.Tab = int(DrawerTabFiles)
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if filesTxt := screenText(sim); !strings.Contains(filesTxt, "FILES") {
		t.Errorf("mobile files drawer should show FILES tab:\n%s", filesTxt)
	}
	st.Drawer.Tab = int(DrawerTabChanges)
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if chgTxt := screenText(sim); !strings.Contains(chgTxt, "CHANGES") {
		t.Errorf("mobile changes drawer should show CHANGES tab:\n%s", chgTxt)
	}
	st.Drawer.Open = false

	// Mobile Update indicator shows `↑` badge on the bottom-nav Ship pill (no top-left ≡ hamburger).
	st.Mode = state.ModeNormal
	st.Update = &state.UpdateNotice{CurrentVersion: "0.1.2", LatestVersion: "0.1.3", HasUpdate: true}
	mobUpdGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	if !mobUpdGeom.StatusModeRect.Empty() {
		t.Fatalf("expected no top-left ≡ menu chip on mobile, got %+v", mobUpdGeom.StatusModeRect)
	}
	if updTxt := screenText(sim); !strings.Contains(updTxt, "↑") {
		t.Errorf("expected ↑ update badge on mobile Ship nav pill:\n%s", updTxt)
	}
	st.Update = nil

	// 5. All modals and toast render cleanly on narrow phone viewport (42x22) without clipping/panics.
	st.MobileInboxOpen = false
	st.Mode = state.ModeNormal
	st.SetToast("Build succeeded on prod", false, 5*time.Second)
	sim.SetSize(42, 22)
	modals := []*state.ModalState{
		{Kind: state.ModalNavigator, Query: "mobile"},
		{Kind: state.ModalHelp},
		{Kind: state.ModalSettings, Selected: 12},
		{Kind: state.ModalInput, Title: "Rename Tab", Prompt: "Tab name:", Query: "api"},
		{Kind: state.ModalConfirm, Title: "Close Tab", ConfirmMessage: "Close tab 'mobile-app' and kill all 3 panes?"},
		{Kind: state.ModalMachines},
		{Kind: state.ModalLauncher, LauncherItems: st.BuildLauncherItems(map[string]bool{"claude": true}, "")},
	}
	for _, m := range modals {
		st.Modal = m
		Render(sim, st, vts, cfg, pal, km, time.Now())
	}
	st.Modal = &state.ModalState{Kind: state.ModalMachines}
	Render(sim, st, vts, cfg, pal, km, time.Now())
	machTxt := screenText(sim)
	if !strings.Contains(machTxt, "prod-box") || !strings.Contains(machTxt, "connected") {
		t.Errorf("narrow Machines modal missing host/state:\n%s", machTxt)
	}
	st.Modal = nil

	// 6. Resize back to Desktop (120x40): all 3 split panes & pinned sidebar return intact!
	sim.SetSize(120, 40)
	backGeom := Render(sim, st, vts, cfg, pal, km, time.Now())
	backTabPanes := 0
	for _, pr := range backGeom.Panes {
		if !state.IsDockPaneID(pr.ID) {
			backTabPanes++
		}
	}
	backTabBorders := 0
	for _, sb := range backGeom.SplitBorders {
		if sb.Source == "" {
			backTabBorders++
		}
	}
	if backGeom.IsMobile || backGeom.SidebarRect.Empty() || backTabPanes != 3 || backTabBorders != 2 || tab0.Zoomed {
		t.Fatalf("desktop restore failed: mobile=%v sidebar=%+v tabPanes=%d tabBorders=%d zoomed=%v",
			backGeom.IsMobile, backGeom.SidebarRect, backTabPanes, backTabBorders, tab0.Zoomed)
	}
}

func TestModalGeometryHitTargetsKeybindEditorAndPalette(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.Machines = []hc.MachineView{{Name: "dev-box", State: "connected", Target: "me@dev"}}
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app"}
	st.AddWorkspace("app", "/srv/app", "", "t1")

	hasBtn := func(mg ModalGeometry, id string) bool {
		for _, b := range mg.Buttons {
			if b.ID == id && !b.Rect.Empty() {
				return true
			}
		}
		return false
	}

	for _, sz := range [][2]int{{120, 36}, {45, 28}} {
		sim.SetSize(sz[0], sz[1])

		// Settings modal exposes [✕], rows, and Keybindings entry.
		st.Modal = &state.ModalState{Kind: state.ModalSettings}
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if g.Modal.Box.Empty() || !hasBtn(g.Modal, "close") || len(g.Modal.Rows) == 0 {
			t.Fatalf("%dx%d settings modal geometry incomplete: %+v", sz[0], sz[1], g.Modal)
		}

		// Launcher modal exposes target chips and clickable rows.
		st.Modal = &state.ModalState{
			Kind:          state.ModalLauncher,
			LauncherItems: st.BuildLauncherItems(map[string]bool{"claude": true}, ""),
		}
		g = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		for _, id := range []string{"close", "target:tab", "target:split-v", "target:split-h", "prompt"} {
			if !hasBtn(g.Modal, id) {
				t.Errorf("%dx%d launcher missing chip %q", sz[0], sz[1], id)
			}
		}
		if len(g.Modal.Rows) == 0 {
			t.Errorf("%dx%d launcher missing clickable rows", sz[0], sz[1])
		}

		// Confirm modal exposes Confirm and Cancel buttons.
		st.Modal = &state.ModalState{Kind: state.ModalConfirm, Title: "Close Tab", ConfirmMessage: "Close tab?"}
		g = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if !hasBtn(g.Modal, "confirm") || !hasBtn(g.Modal, "cancel") {
			t.Errorf("%dx%d confirm modal missing confirm/cancel buttons: %+v", sz[0], sz[1], g.Modal.Buttons)
		}

		// Help/Keybind editor: browse mode + capture mode + conflict override mode.
		st.Modal = &state.ModalState{Kind: state.ModalHelp}
		g = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		for _, id := range []string{"close", "rebind", "reset", "save"} {
			if !hasBtn(g.Modal, id) {
				t.Errorf("%dx%d help modal missing button %q", sz[0], sz[1], id)
			}
		}
		if len(g.Modal.Rows) == 0 {
			t.Errorf("%dx%d help modal missing selectable rows", sz[0], sz[1])
		}
		st.Modal.CaptureKey = true
		st.Modal.CaptureField = "zoom"
		st.Modal.CaptureLabel = "zoom / unzoom pane"
		st.Modal.PendingSpec = "prefix+v"
		st.Modal.ConflictSummary = "split vertical"
		g = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if !hasBtn(g.Modal, "override") || !hasBtn(g.Modal, "cancel") {
			t.Errorf("%dx%d help conflict prompt missing override/cancel buttons: %+v", sz[0], sz[1], g.Modal.Buttons)
		}

		// Command Palette modal renders items and exposes clickable rows.
		st.Modal = &state.ModalState{
			Kind: state.ModalPalette,
			PaletteItems: []state.PaletteItem{
				{ID: "theme:tokyo_night", Category: "Theme", Label: "Theme: tokyo_night", Value: "tokyo_night"},
				{ID: "layout:mobile", Category: "Layout", Label: "Layout mode: mobile", Value: "mobile"},
			},
		}
		g = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if !hasBtn(g.Modal, "close") || len(g.Modal.Rows) != 2 {
			t.Errorf("%dx%d palette modal geometry invalid: %+v", sz[0], sz[1], g.Modal)
		}
		if !strings.Contains(screenText(sim), "Command Palette") {
			t.Errorf("%dx%d palette missing title", sz[0], sz[1])
		}
	}
}

func TestRenderIntegratedFilesAndChangesDrawer(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName(cfg.Theme)

	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app"}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.Drawer.Open = true
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.Width = 48
	st.Drawer.RootDir = "/srv/app"
	st.Drawer.TreeEntries = []workspace.TreeEntry{
		{Name: "main.go", RelPath: "main.go", Depth: 0, GitStatus: "M"},
	}
	st.Drawer.Preview = &workspace.FilePreview{
		RelPath:    "main.go",
		Lines:      []string{"package main", "func main() {}"},
		SizeBytes:  28,
		TotalLines: 2,
	}
	st.Drawer.Repo = workspace.GitRepoInfo{
		IsRepo: true,
		Branch: "main",
		Files:  []workspace.ChangedFile{{Path: "main.go", WorktreeStatus: "M", Unstaged: true, Additions: 2, Deletions: 1}},
	}
	st.FocusedDockPane = state.DockFilesPaneID

	// Desktop 120x36: mirrored FILES+CHANGES split panel full-height on right, single DrawerButtonRect.
	st.Drawer.PanelMode = "split"
	st.SidebarPanelMode = "split"
	sim.SetSize(120, 36)
	g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !g.DrawerOpen || g.DrawerDock != DockRight || g.DrawerRect.Y != g.SidebarRect.Y || g.DrawerRect.H != g.SidebarRect.H {
		t.Fatalf("expected full-height right-docked drawer mirroring sidebar, got dock=%v drw=%+v sb=%+v", g.DrawerDock, g.DrawerRect, g.SidebarRect)
	}
	if !g.DrawerButtonRect.Empty() || !g.InboxButtonRect.Empty() {
		t.Fatalf("expected clean desktop tab bar without duplicate Spaces/Code buttons when drawers are docked, got drw=%+v sp=%+v", g.DrawerButtonRect, g.InboxButtonRect)
	}
	if g.Drawer.FilesListRect.Empty() || g.Drawer.ChangesListRect.Empty() || g.Drawer.DividerRect.Empty() {
		t.Fatalf("expected mirrored split FILES + CHANGES + divider, got %+v", g.Drawer)
	}
	txt := screenText(sim)
	if !strings.Contains(txt, "FILES") || !strings.Contains(txt, "CHANGES") || !strings.Contains(txt, "main.go") {
		t.Fatalf("expected mirrored FILES and CHANGES sections in desktop frame:\n%s", txt)
	}

	// Drill-in detail inside narrow desktop panel shows [← Back] while keeping terminal unobstructed.
	st.Drawer.ShowDetail = true
	gDetail := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDetail.Drawer.DetailRect.Empty() || gDetail.TerminalArea.Empty() {
		t.Fatalf("expected drill-in detail keeping terminal unobstructed, got detail=%+v term=%+v", gDetail.Drawer.DetailRect, gDetail.TerminalArea)
	}
	if _, ok := findButton(gDetail.Drawer, "back"); !ok {
		t.Fatalf("expected [← Back] button in desktop drill-in detail: %+v", gDetail.Drawer.Buttons)
	}
	st.Drawer.ShowDetail = false

	// Swap panel sides: Code (FILES/CHANGES) moves to DockLeft (X=0), Spaces (SPACES/HERD) moves to DockRight,
	// and their top-bar toggle buttons flip sides to follow their panels!
	st.PanelSwapped = true
	gSwap := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gSwap.DrawerDock != DockLeft || gSwap.DrawerRect.X != 0 || gSwap.SidebarDock != DockRight || gSwap.SidebarRect.X <= gSwap.TerminalArea.X {
		t.Fatalf("expected swapped horizontal docks, got drw=%v(%+v) sb=%v(%+v) term=%+v", gSwap.DrawerDock, gSwap.DrawerRect, gSwap.SidebarDock, gSwap.SidebarRect, gSwap.TerminalArea)
	}
	if !gSwap.DrawerButtonRect.Empty() || !gSwap.InboxButtonRect.Empty() {
		t.Fatalf("expected clean swapped tab bar without duplicate top buttons, got code=%+v spaces=%+v", gSwap.DrawerButtonRect, gSwap.InboxButtonRect)
	}
	st.PanelSwapped = false

	// Portrait vertical monitor (96x110): auto-rotates SPACES/HERD to Top and FILES/CHANGES to Bottom!
	sim.SetSize(96, 110)
	gVert := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gVert.IsMobile || !gVert.PanelVertical || gVert.SidebarDock != DockTop || gVert.DrawerDock != DockBottom {
		t.Fatalf("expected vertical monitor Top/Bottom docking, got mobile=%v vert=%v sb=%v drw=%v", gVert.IsMobile, gVert.PanelVertical, gVert.SidebarDock, gVert.DrawerDock)
	}
	if !gVert.SidebarDividerVertical || !gVert.Drawer.DividerVertical {
		t.Fatalf("expected side-by-side split dividers inside Top/Bottom bands, got sb=%v drw=%v", gVert.SidebarDividerVertical, gVert.Drawer.DividerVertical)
	}
	if gVert.TerminalArea.W != 96 {
		t.Fatalf("expected full-width terminal on vertical monitor, got W=%d", gVert.TerminalArea.W)
	}

	// Tabbed vs Split modes for BOTH SPACES/HERD and FILES/CHANGES — verify symmetric upper-right ⋮ menu
	// and bottom-inner collapse controls (« on Left drawer bottom-right, » on Right drawer bottom-left) stay pinned!
	sim.SetSize(120, 36)
	splitSbMenuX := g.SidebarMenuRect.X
	splitSbCloseX := g.SidebarCloseRect.X
	splitDrwMenuBtn, okDrwSplit := findButton(g.Drawer, "menu")
	splitDrwCloseBtn, okDrwCloseSplit := findButton(g.Drawer, "close")
	if g.SidebarCloseRect.Empty() || g.SidebarMenuRect.Empty() || !okDrwSplit || !okDrwCloseSplit {
		t.Fatalf("expected ⋮ menu and bottom collapse controls in split panels: sbClose=%+v sbMenu=%+v drwMenu=%v drwClose=%v",
			g.SidebarCloseRect, g.SidebarMenuRect, okDrwSplit, okDrwCloseSplit)
	}
	st.SidebarPanelMode = "tabbed"
	st.Drawer.PanelMode = "tabbed"
	gTab := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gTab.SidebarTabSpacesRect.Empty() || gTab.SidebarTabHerdRect.Empty() || gTab.SidebarMenuRect.Empty() || gTab.SidebarCloseRect.Empty() {
		t.Fatalf("expected tabbed sidebar headers, got sp=%+v hd=%+v menu=%+v close=%+v", gTab.SidebarTabSpacesRect, gTab.SidebarTabHerdRect, gTab.SidebarMenuRect, gTab.SidebarCloseRect)
	}
	if gTab.SidebarCloseRect.X != splitSbCloseX {
		t.Fatalf("Spaces bottom collapse button shifted between split (%d) and tabbed (%d)", splitSbCloseX, gTab.SidebarCloseRect.X)
	}
	if gTab.SidebarMenuRect.X+gTab.SidebarMenuRect.W != gTab.SidebarRect.X+gTab.SidebarRect.W-1 {
		t.Fatalf("expected tabbed Spaces ⋮ inset 1-col inside right edge (%d), got %+v (split was X=%d)", gTab.SidebarRect.X+gTab.SidebarRect.W-1, gTab.SidebarMenuRect, splitSbMenuX)
	}
	if tabFilesBtn, ok := findButton(gTab.Drawer, "tab:files"); !ok || tabFilesBtn.Rect.X != gTab.DrawerRect.X+1 {
		t.Fatalf("expected tab:files inset 1-col inside drawer left edge (%d): %+v", gTab.DrawerRect.X+1, gTab.Drawer.Buttons)
	}
	tabDrwMenuBtn, okDrwTab := findButton(gTab.Drawer, "menu")
	tabDrwCloseBtn, okDrwCloseTab := findButton(gTab.Drawer, "close")
	if !okDrwTab || tabDrwMenuBtn.Rect.X+tabDrwMenuBtn.Rect.W != gTab.DrawerRect.X+gTab.DrawerRect.W-1 {
		t.Fatalf("expected tabbed Code ⋮ inset 1-col inside right edge (%d), got %+v (split was %+v)", gTab.DrawerRect.X+gTab.DrawerRect.W-1, tabDrwMenuBtn.Rect, splitDrwMenuBtn.Rect)
	}
	if !okDrwCloseTab || tabDrwCloseBtn.Rect.X != splitDrwCloseBtn.Rect.X {
		t.Fatalf("Code bottom-left collapse button shifted between split (%+v) and tabbed (%+v)", splitDrwCloseBtn.Rect, tabDrwCloseBtn.Rect)
	}
	// Non-git repo in tabbed CHANGES mode should show "Not a git repo" once (not twice) and display RootDir.
	savedRepo := st.Drawer.Repo
	st.Drawer.Tab = int(DrawerTabChanges)
	st.Drawer.Repo = workspace.GitRepoInfo{IsRepo: false}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	nonGitTxt := screenText(sim)
	if cnt := strings.Count(nonGitTxt, "Not a git repo"); cnt != 1 {
		t.Fatalf("expected 'Not a git repo' exactly once in tabbed CHANGES view, got %d:\n%s", cnt, nonGitTxt)
	}
	if !strings.Contains(nonGitTxt, "/srv/app") {
		t.Fatalf("expected inspected RootDir '/srv/app' in non-git CHANGES context bar:\n%s", nonGitTxt)
	}
	st.Drawer.Repo = savedRepo
	st.Drawer.Tab = int(DrawerTabFiles)
	st.SidebarPanelMode = "split"
	st.Drawer.PanelMode = "split"

	// Mobile 45x28: full-screen overlay covering TerminalArea with Code destination in M3 Bottom Navigation Bar.
	sim.SetSize(45, 28)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gMob.IsMobile || !gMob.DrawerOpen || gMob.DrawerRect != gMob.TerminalArea {
		t.Fatalf("expected mobile full-screen drawer overlay, got %+v", gMob)
	}
	hasMobFilesNav, hasMobChangesNav := false, false
	for _, b := range gMob.MobileNavButtons {
		if b.ID == "nav:files" {
			hasMobFilesNav = true
		}
		if b.ID == "nav:changes" {
			hasMobChangesNav = true
		}
	}
	if !hasMobFilesNav || !hasMobChangesNav {
		t.Fatalf("expected nav:files and nav:changes destinations in mobile M3 Bottom Navigation Bar, got %+v", gMob.MobileNavButtons)
	}

	// Verify dedicated panel focus color (pal.Focus distinct from pal.Accent) follows focus across Spaces, Code, and Terminal!
	sim.SetSize(120, 36)
	palCoral := config.PaletteFor("catppuccin", "coral")
	if palCoral.Focus == palCoral.Accent {
		t.Fatalf("expected coral Focus color to differ from catppuccin Accent")
	}
	cellFgBg := func(x, y int) (tcell.Color, tcell.Color) {
		_, _, style, _ := sim.GetContent(x, y)
		fg, bg, _ := style.Decompose()
		return fg, bg
	}

	// 1. Code focused (ModeDrawer): Code border uses pal.Focus; Spaces border stays M3 OutlineVariant.
	st.FocusedDockPane = state.DockFilesPaneID
	gCodeF := Render(sim, st, mapVT{}, cfg, palCoral, km, time.Now())
	if fg, _ := cellFgBg(gCodeF.Drawer.ResizeX, gCodeF.DrawerRect.Y+2); fg != palCoral.Focus {
		t.Fatalf("Code border fg=%v, want pal.Focus (%v)", fg, palCoral.Focus)
	}
	if fg, _ := cellFgBg(gCodeF.SidebarResizeX, gCodeF.SidebarRect.Y+2); fg != palCoral.OutlineVariant {
		t.Fatalf("unfocused Spaces border fg=%v, want OutlineVariant (%v)", fg, palCoral.OutlineVariant)
	}

	// 2. Spaces focused (ModeNavigate): Spaces border uses pal.Focus; Code border stays M3 OutlineVariant.
	st.FocusedDockPane = state.DockSpacesPaneID
	gSpacesF := Render(sim, st, mapVT{}, cfg, palCoral, km, time.Now())
	if fg, _ := cellFgBg(gSpacesF.SidebarResizeX, gSpacesF.SidebarRect.Y+2); fg != palCoral.Focus {
		t.Fatalf("Spaces border fg=%v, want pal.Focus (%v)", fg, palCoral.Focus)
	}
	if fg, _ := cellFgBg(gSpacesF.Drawer.ResizeX, gSpacesF.DrawerRect.Y+2); fg != palCoral.OutlineVariant {
		t.Fatalf("unfocused Code border fg=%v, want OutlineVariant (%v)", fg, palCoral.OutlineVariant)
	}

	// 3. Center terminal focused (ModeNormal, no dock focus): active tab pill and focused pane header follow pal.Focus; side borders stay OutlineVariant.
	st.ClearDockFocus()
	st.Mode = state.ModeNormal
	gTermF := Render(sim, st, mapVT{}, cfg, palCoral, km, time.Now())
	if len(gTermF.TabHits) == 0 {
		t.Fatalf("expected active tab hit")
	}
	if _, bg := cellFgBg(gTermF.TabHits[0].Rect.X+1, gTermF.TabHits[0].Rect.Y); bg != palCoral.Focus {
		t.Fatalf("focused terminal active tab pill bg=%v, want pal.Focus (%v)", bg, palCoral.Focus)
	}
	if len(gTermF.Panes) > 0 && gTermF.Panes[0].Inner.Y > gTermF.Panes[0].Rect.Y {
		if fg, _ := cellFgBg(gTermF.Panes[0].Rect.X, gTermF.Panes[0].Rect.Y); fg != palCoral.Focus {
			t.Fatalf("focused pane header leading bar fg=%v, want pal.Focus (%v)", fg, palCoral.Focus)
		}
	}
	if fg, _ := cellFgBg(gTermF.SidebarResizeX, gTermF.SidebarRect.Y+2); fg != palCoral.OutlineVariant {
		t.Fatalf("unfocused Spaces border fg=%v, want OutlineVariant (%v)", fg, palCoral.OutlineVariant)
	}
	if fg, _ := cellFgBg(gTermF.Drawer.ResizeX, gTermF.DrawerRect.Y+2); fg != palCoral.OutlineVariant {
		t.Fatalf("unfocused Code border fg=%v, want OutlineVariant (%v)", fg, palCoral.OutlineVariant)
	}

	// Verify M3 control consistency: Spaces, Code, and Modal close chips all render as bracket-free 3-col SurfaceHigh chips.
	if gTermF.SidebarCloseRect.W != 3 {
		t.Fatalf("expected 3-col Spaces close chip, got %+v", gTermF.SidebarCloseRect)
	}
	if _, bg := cellFgBg(gTermF.SidebarCloseRect.X+1, gTermF.SidebarCloseRect.Y); bg != palCoral.SurfaceHigh {
		t.Fatalf("expected Spaces close chip SurfaceHigh bg, got %v", bg)
	}
	if drwClose, ok := findButton(gTermF.Drawer, "close"); !ok || drwClose.Rect.W != 3 {
		t.Fatalf("expected 3-col Code close chip, got %+v ok=%v", drwClose, ok)
	} else if _, bg := cellFgBg(drwClose.Rect.X+1, drwClose.Rect.Y); bg != palCoral.SurfaceHigh {
		t.Fatalf("expected Code close chip SurfaceHigh bg, got %v", bg)
	}
	txtAll := screenText(sim)
	for _, legacy := range []string{"[✕]", "[+]", "[← Back]"} {
		if strings.Contains(txtAll, legacy) {
			t.Fatalf("expected zero ASCII bracket buttons, found %q:\n%s", legacy, txtAll)
		}
	}
}

func TestRenderCopyModeHighlightsMatchCountAndOSC8Underline(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 20)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteFor("catppuccin", "coral")

	st := state.NewAppState()
	st.SidebarVisible = false
	st.AddWorkspace("demo", "/tmp/demo", "", "t1")
	tab := st.CurrentTab()
	paneID := tab.Layout.Focus

	pvt := vt.NewPaneVT(80, 14, 100)
	defer pvt.Close()
	pvt.Write([]byte("foo first foo second\r\n"))
	pvt.Write([]byte("plain foo third\r\n"))
	pvt.Write([]byte("\x1b]8;;https://example.com\x1b\\ClickHere\x1b]8;;\x1b\\\r\n"))

	vts := mapVT{paneID: pvt}

	// 1. Normal mode: OSC 8 hyperlink cells render with Underline attribute.
	gNorm := Render(sim, st, vts, cfg, pal, km, time.Now())
	if len(gNorm.Panes) != 1 {
		t.Fatalf("expected 1 pane, got %d", len(gNorm.Panes))
	}
	inner := gNorm.Panes[0].Inner
	_, _, oscStyle, _ := sim.GetContent(inner.X+2, inner.Y+2)
	_, _, oscAttrs := oscStyle.Decompose()
	if oscAttrs&tcell.AttrUnderline == 0 {
		t.Fatalf("expected OSC 8 hyperlink cell to render underlined in normal mode")
	}

	// 2. Copy Mode with active search: current match uses pal.Focus, other matches use pal.Yellow, badge shows [2/3].
	st.Mode = state.ModeCopy
	st.CopyMode = &state.CopyModeState{
		PaneID:     paneID,
		CursorRow:  0,
		CursorCol:  10, // second "foo" on row 0 (cols 10..12)
		LastSearch: "foo",
	}
	gCopy := Render(sim, st, vts, cfg, pal, km, time.Now())
	copyInner := gCopy.Panes[0].Inner
	// First match on row 0 (col 1 inside "foo" at 0..2) -> Yellow background.
	_, _, m1Style, _ := sim.GetContent(copyInner.X+1, copyInner.Y)
	_, m1Bg, _ := m1Style.Decompose()
	if m1Bg != pal.Yellow {
		t.Fatalf("other search match bg=%v, want pal.Yellow (%v)", m1Bg, pal.Yellow)
	}
	// Current match on row 0 (col 11 inside "foo" at 10..12) -> Focus background.
	_, _, m2Style, _ := sim.GetContent(copyInner.X+11, copyInner.Y)
	_, m2Bg, _ := m2Style.Decompose()
	if m2Bg != pal.Focus {
		t.Fatalf("current search match bg=%v, want pal.Focus (%v)", m2Bg, pal.Focus)
	}
	txt := screenText(sim)
	if !strings.Contains(txt, "[2/3]") {
		t.Fatalf("expected Copy Mode match counter [2/3] in rendered badge:\n%s", txt)
	}
}

func TestRenderSidebarPinnedElapsedBroadcastAndNotificationsModal(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	now := time.Now()
	t1StatusMs := uint64(now.Add(-4 * time.Minute).UnixMilli())
	t2CreatedMs := uint64(now.Add(-2 * time.Hour).UnixMilli())

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	n1, n2 := "claude", "shell"
	st.Terminals["t1"] = &hc.Terminal{
		Address:  "t1",
		Name:     &n1,
		Argv:     []string{"claude"},
		State:    "live",
		StatusMs: &t1StatusMs,
		Status:   &hc.Status{State: "blocked", Kind: "permission", Message: "Allow bash: git status?"},
		Labels:   map[string]string{"herdr.pinned": "1"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address:   "t2",
		Name:      &n2,
		Argv:      []string{"bash"},
		State:     "live",
		CreatedMs: t2CreatedMs,
	}
	_, tab, p1 := st.AddWorkspace("demo", "/tmp/demo", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	if p1 == nil || p2 == nil {
		t.Fatalf("failed to create 2 split panes")
	}
	tab.Broadcast = true

	// 1. Focused in HERD -> PINNED (1) section, compact elapsed times (4m, 2h) instead of status words, and Broadcast SYNC (2) & [SYNC].
	st.FocusedDockPane = state.DockSpacesPaneID
	st.NavigateSection = 1
	st.SidebarActiveTab = 1
	rows, _ := st.SidebarLowerRows()
	for i, r := range rows {
		if r.Kind == state.SidebarRowEntry && r.Entry.TerminalAddr == "t1" {
			st.SelectedAgentRow = i
			break
		}
	}
	_ = Render(sim, st, nil, cfg, pal, km, now)
	txt := screenText(sim)
	if !strings.Contains(txt, "SYNC (2)") || !strings.Contains(txt, "[SYNC]") || !strings.Contains(txt, "⇄") {
		t.Fatalf("expected broadcast SYNC (2), [SYNC], and ⇄ indicators in screen:\n%s", txt)
	}
	if !strings.Contains(txt, "PINNED (1)") {
		t.Fatalf("expected PINNED (1) section header in HERD:\n%s", txt)
	}
	if !strings.Contains(txt, "4m") || !strings.Contains(txt, "2h") {
		t.Fatalf("expected compact elapsed times 4m and 2h in HERD:\n%s", txt)
	}

	// 2. Agent Board modal (ModalBoard) renders columns, cards, and triage action chips.
	st.Mode = state.ModeNormal
	st.PushRichNotification(state.Notification{
		Target:        state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p1.ID, TerminalAddr: "t1"},
		TerminalName:  "claude",
		WorkspaceName: "demo",
		Status:        "blocked",
		StatusKind:    "permission",
		Message:       "Allow bash: git status?",
		Summary:       "claude: blocked — Allow bash: git status?",
	})
	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}
	gMod := Render(sim, st, nil, cfg, pal, km, now)
	if len(gMod.Modal.Rows) < 1 {
		t.Fatalf("expected at least 1 clickable board card row, got %d", len(gMod.Modal.Rows))
	}
	modBtns := make(map[string]bool)
	for _, b := range gMod.Modal.Buttons {
		modBtns[b.ID] = true
	}
	for _, want := range []string{"board:shelved", "board:all", "board:focus", "board:yes", "board:no", "board:reply", "board:interrupt"} {
		if !modBtns[want] {
			t.Fatalf("expected modal button %q in %+v", want, gMod.Modal.Buttons)
		}
	}
	modTxt := screenText(sim)
	if !strings.Contains(modTxt, "Agent Board") || !strings.Contains(modTxt, "Needs You (1)") {
		t.Fatalf("expected Agent Board title and Needs You column:\n%s", modTxt)
	}
}

func TestRenderUpdateStatusIndicatorAndModal(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(130, 32)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.ShipVersion = "0.1.2"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/demo"}
	st.AddWorkspace("demo", "/tmp/demo", "", "t1")
	st.Update = &state.UpdateNotice{
		CurrentVersion:   "0.1.2",
		LatestVersion:    "0.1.3",
		LatestTag:        "v0.1.3",
		ReleaseURL:       "https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.3",
		InstallMethod:    "Install script (~/.local/bin)",
		InstallMethodKey: "script",
		ExecPath:         "/home/dev/.local/bin/ship",
		UpdateCommand:    "curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh",
		CanRunInTab:      true,
		HasUpdate:        true,
	}

	// 1. Status bar shows clickable `ship 0.1.2 ↑0.1.3` indicator beside `hc 0.1.22`.
	g := Render(sim, st, nil, cfg, pal, km, time.Now())
	if g.StatusUpdateRect.Empty() {
		t.Fatalf("expected non-empty StatusUpdateRect when update is available")
	}
	txt := screenText(sim)
	if !strings.Contains(txt, "ship 0.1.2 ↑0.1.3  hc 0.1.22") {
		t.Fatalf("expected status bar update indicator:\n%s", txt)
	}

	// 2. Update modal shows install method, command, and action chips.
	st.Modal = &state.ModalState{Kind: state.ModalUpdate, Title: "Software Update"}
	gm := Render(sim, st, nil, cfg, pal, km, time.Now())
	btnIDs := make(map[string]bool)
	for _, b := range gm.Modal.Buttons {
		btnIDs[b.ID] = true
	}
	for _, want := range []string{"update:run", "update:copy", "update:notes", "update:skip", "update:later"} {
		if !btnIDs[want] {
			t.Fatalf("expected update modal button %q in %+v", want, gm.Modal.Buttons)
		}
	}
	mtxt := screenText(sim)
	for _, want := range []string{"Update Available · ship v0.1.2 → v0.1.3", "Installed via: Install script (~/.local/bin)", "install.sh | sh"} {
		if !strings.Contains(mtxt, want) {
			t.Fatalf("expected %q in update modal:\n%s", want, mtxt)
		}
	}

	// 3. Skipped update hides the status indicator cleanly.
	st.Modal = nil
	st.Update.Skipped = true
	gSkip := Render(sim, st, nil, cfg, pal, km, time.Now())
	if !gSkip.StatusUpdateRect.Empty() {
		t.Fatalf("expected StatusUpdateRect to be empty when update is skipped, got %+v", gSkip.StatusUpdateRect)
	}
	skipTxt := screenText(sim)
	if strings.Contains(skipTxt, "↑0.1.3") {
		t.Fatalf("expected skipped update badge to be hidden:\n%s", skipTxt)
	}
}

func TestRenderGitContextBadgesDesktopNarrowMobileAndSidebar(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName(cfg.Theme)

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.SidebarWidth = 34
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/api"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/deploy"}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/docs"}
	st.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Cwd: "/srv/docs"}

	ws0, _, _ := st.AddWorkspace("api", "/srv/api", "", "t1")
	ws1, _, _ := st.AddWorkspace("deploy", "/srv/deploy", "prod", "t2")
	ws2, _, _ := st.AddWorkspace("docs", "/srv/docs", "", "t3")
	st.AddTabWithFocus(2, "notes", "t4", false)
	st.SwitchWorkspace(0)

	st.WorkspaceGit[ws0.ID] = workspace.GitSummary{
		IsRepo:     true,
		Branch:     "feat/pillar5",
		DirtyCount: 3,
		Ahead:      2,
		Behind:     1,
		UpdatedAt:  time.Now(),
	}
	st.WorkspaceGit[ws1.ID] = workspace.GitSummary{
		IsRepo:     true,
		Branch:     "main",
		DirtyCount: 4,
		UpdatedAt:  time.Now(),
	}
	st.WorkspaceGit[ws2.ID] = workspace.GitSummary{
		IsRepo:     true,
		Branch:     "release",
		DirtyCount: 1,
		Ahead:      1,
		UpdatedAt:  time.Now(),
	}

	// 1. Wide desktop (145x34): tab bar shows git badge + cwd, Code button shows ±3 fallback, sidebar shows workspace hints.
	sim.SetSize(145, 34)
	st.SidebarPanelMode = "split"
	geom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txt := screenText(sim)
	lines := strings.Split(txt, "\n")
	tabLine := lines[geom.TabBarRect.Y]

	for _, want := range []string{"feat/pillar5", "±3", "↑2", "↓1", "/srv/api"} {
		if !strings.Contains(tabLine, want) {
			t.Errorf("desktop tab bar missing %q:\n%s", want, tabLine)
		}
	}
	if !geom.CodeRailRect.Empty() || geom.DrawerButtonRect.Empty() {
		t.Errorf("expected desktop collapsed Code drawer to expose right-edge TabBar expand button with no vertical rail (rail=%+v btn=%+v)", geom.CodeRailRect, geom.DrawerButtonRect)
	}

	// Verify SPACES groups workspaces under LOCAL and prod machine headers while preserving names & git hints.
	if len(geom.WorkspaceRows) != 3 {
		t.Fatalf("expected 3 sidebar workspace rows, got %d", len(geom.WorkspaceRows))
	}
	runePrefix := func(s string, n int) string {
		r := []rune(s)
		if len(r) > n {
			r = r[:n]
		}
		return string(r)
	}
	wsByIdx := map[int]string{}
	for _, hr := range geom.WorkspaceRows {
		wsByIdx[hr.Index] = runePrefix(lines[hr.Rect.Y], geom.SidebarRect.W)
	}
	if !strings.Contains(wsByIdx[0], "api") || !strings.Contains(wsByIdx[0], "±3") {
		t.Errorf("ws0 sidebar row missing name or dirty count: %q", wsByIdx[0])
	}
	if !strings.Contains(wsByIdx[1], "deploy") || !strings.Contains(wsByIdx[1], "±4") {
		t.Errorf("ws1 sidebar row missing name or dirty count: %q", wsByIdx[1])
	}
	if !strings.Contains(wsByIdx[2], "docs") || !strings.Contains(wsByIdx[2], "2t") || !strings.Contains(wsByIdx[2], "±1") {
		t.Errorf("ws2 sidebar row missing name, 2t, or dirty count: %q", wsByIdx[2])
	}
	sbAll := screenText(sim)
	if !strings.Contains(sbAll, "LOCAL (2)") || !strings.Contains(sbAll, "prod (1)") {
		t.Errorf("expected SPACES machine headers LOCAL (2) and prod (1):\n%s", sbAll)
	}

	// 2. Narrow sidebar (width 18): workspace name remains visible without crowding.
	st.SidebarWidth = 18
	geomNarrowSB := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	linesNarrow := strings.Split(screenText(sim), "\n")
	var ws1Narrow string
	for _, hr := range geomNarrowSB.WorkspaceRows {
		if hr.Index == 1 {
			ws1Narrow = runePrefix(linesNarrow[hr.Rect.Y], geomNarrowSB.SidebarRect.W)
		}
	}
	if !strings.Contains(ws1Narrow, "dep") {
		t.Errorf("narrow sidebar row crowded out workspace name: %q", ws1Narrow)
	}
	st.SidebarWidth = 28

	// 3. Tighter desktop width (92x30) with long cwd: drops cwd first so compact git badge still fits cleanly.
	ws0.Cwd = "/srv/very/deeply/nested/workspace/directory/path/for/testing"
	sim.SetSize(92, 30)
	geomTight := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	tightTabLine := strings.Split(screenText(sim), "\n")[geomTight.TabBarRect.Y]
	if !strings.Contains(tightTabLine, "feat/pillar5") || !strings.Contains(tightTabLine, "±3") {
		t.Errorf("tight desktop tab bar should keep git badge when cwd is too long:\n%s", tightTabLine)
	}
	if strings.Contains(tightTabLine, "/srv/very/deeply/nested") {
		t.Errorf("tight desktop tab bar should drop overly long cwd:\n%s", tightTabLine)
	}

	// 4. Mobile viewport (45x30): keeps mobile tab bar clean (no desktop git badge or cwd) and surfaces ±3 on M3 Bottom Nav Code destination.
	sim.SetSize(45, 30)
	geomMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	mobLines := strings.Split(screenText(sim), "\n")
	mobTabLine := mobLines[geomMob.TabBarRect.Y]
	if strings.Contains(mobTabLine, "⎇") || strings.Contains(mobTabLine, "feat/pillar5") {
		t.Errorf("mobile tab bar should omit desktop git badge:\n%s", mobTabLine)
	}
	mobNavLine := mobLines[geomMob.MobileNavRect.Y+geomMob.MobileNavRect.H/2]
	if !strings.Contains(mobNavLine, "±3") {
		t.Errorf("mobile M3 Bottom Nav Changes destination should show dirty count ±3:\n%s", mobNavLine)
	}
}

func TestRowDensitySpacingInSidebarAndDrawer(t *testing.T) {
	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/a", Foreground: &hc.Foreground{Name: "claude"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/b", Foreground: &hc.Foreground{Name: "bash"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/c", Foreground: &hc.Foreground{Name: "bash"}}
	st.AddWorkspace("alpha", "/srv/a", "", "t1")
	st.AddWorkspace("beta", "/srv/b", "", "t2")
	st.AddWorkspace("gamma", "/srv/c", "", "t3")
	st.Drawer.Open = true
	st.Drawer.PanelMode = "split"
	st.Drawer.TreeEntries = []workspace.TreeEntry{
		{RelPath: "a.go", Name: "a.go"},
		{RelPath: "b.go", Name: "b.go"},
		{RelPath: "c.go", Name: "c.go"},
	}
	st.Drawer.Repo = workspace.GitRepoInfo{
		IsRepo: true,
		Branch: "main",
		Files: []workspace.ChangedFile{
			{Path: "a.go", Unstaged: true},
			{Path: "b.go", Unstaged: true},
		},
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(130, 34)

	cfg := config.Default()
	if cfg.RowDensity != "comfortable" || cfg.ListRowStep() != 2 {
		t.Fatalf("expected default RowDensity=comfortable (step=2), got %q (step=%d)", cfg.RowDensity, cfg.ListRowStep())
	}
	pal := config.PaletteForConfig(cfg)
	if pal.AltRowBg == tcell.ColorDefault {
		t.Fatalf("expected derived AltRowBg for subtle alternating row shading")
	}
	km, _ := config.BuildKeymap(cfg.Keys)

	// 1. Explicit compact density in split mode: 1-line rows, subtle alternating AltRowBg on odd rows,
	//    and a 1-line blank gap before subsequent HERD group headers (AGENTS -> gap -> TERMINALS).
	st.SidebarPanelMode = "split"
	st.Drawer.PanelMode = "split"
	cfg.RowDensity = "compact"
	geomComp := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(geomComp.WorkspaceRows) < 3 {
		t.Fatalf("expected >=3 compact WorkspaceRows, got %d", len(geomComp.WorkspaceRows))
	}
	if dy := geomComp.WorkspaceRows[1].Rect.Y - geomComp.WorkspaceRows[0].Rect.Y; dy != 1 {
		t.Fatalf("expected compact SPACES row delta Y=1, got %d", dy)
	}
	if gap := geomComp.WorkspaceRows[0].Rect.Y - geomComp.SidebarWSRect.Y; gap != 2 {
		t.Fatalf("expected 1-line gap below SPACES header (first row at Y+2), got Y+%d", gap)
	}
	if gap := geomComp.SidebarVisibleRows[0].Rect.Y - geomComp.SidebarAgentRect.Y; gap != 1 {
		t.Fatalf("expected 1-line gap below HERD divider (first row at Y+1), got Y+%d", gap)
	}
	// Check subtle alternating shading on odd inactive workspace row (index 1, since index 0 is active).
	_, _, stOddWS, _ := sim.GetContent(geomComp.WorkspaceRows[1].Rect.X+2, geomComp.WorkspaceRows[1].Rect.Y)
	_, oddWSBg, _ := stOddWS.Decompose()
	if oddWSBg != pal.AltRowBg {
		t.Fatalf("expected odd compact SPACES row to use AltRowBg (%v), got %v", pal.AltRowBg, oddWSBg)
	}
	// Verify grouped HERD stacks tightly with zero blank bottom gap before subsequent group headers.
	foundGroupTransition := false
	for i := 1; i < len(geomComp.SidebarVisibleRows); i++ {
		idx := geomComp.SidebarVisibleRows[i].Index
		if idx < len(geomComp.SidebarLowerRows) && geomComp.SidebarLowerRows[idx].Kind == state.SidebarRowGroupHeader {
			dy := geomComp.SidebarVisibleRows[i].Rect.Y - geomComp.SidebarVisibleRows[i-1].Rect.Y
			if dy != 1 {
				t.Fatalf("expected tight stacking (delta Y=1) before subsequent group header %q, got dy=%d", geomComp.SidebarLowerRows[idx].GroupTitle, dy)
			}
			foundGroupTransition = true
		}
	}
	if !foundGroupTransition {
		t.Fatalf("expected at least two HERD groups to verify tight inter-group stacking")
	}
	if dy := geomComp.Drawer.FilesRows[1].Rect.Y - geomComp.Drawer.FilesRows[0].Rect.Y; dy != 1 {
		t.Fatalf("expected compact FILES row delta Y=1, got %d", dy)
	}
	if dy := geomComp.Drawer.ChangesRows[1].Rect.Y - geomComp.Drawer.ChangesRows[0].Rect.Y; dy != 1 {
		t.Fatalf("expected compact CHANGES row delta Y=1, got %d", dy)
	}

	// 2. Opt-in comfortable density: 1 blank line between consecutive rows (delta Y == 2).
	cfg.RowDensity = "comfortable"
	geomComf := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(geomComf.WorkspaceRows) < 3 {
		t.Fatalf("expected >=3 comfortable WorkspaceRows, got %d", len(geomComf.WorkspaceRows))
	}
	if dy := geomComf.WorkspaceRows[1].Rect.Y - geomComf.WorkspaceRows[0].Rect.Y; dy != 2 {
		t.Fatalf("expected comfortable SPACES row delta Y=2, got %d", dy)
	}
	if dy := geomComf.SidebarVisibleRows[1].Rect.Y - geomComf.SidebarVisibleRows[0].Rect.Y; dy != 1 {
		t.Fatalf("expected 1-row HERD accordion header directly above first entry (delta Y=1), got %d", dy)
	}
	if len(geomComf.AgentRows) >= 3 {
		// AgentRows[0] (AGENTS) -> 2-row entry + 1-row TERMINALS header (zero bottom gap) -> AgentRows[1] (dy=3).
		if dy := geomComf.AgentRows[1].Rect.Y - geomComf.AgentRows[0].Rect.Y; dy != 3 {
			t.Fatalf("expected inter-group HERD entry delta Y=3 (2-row tile + 1-row header, zero bottom gap), got %d", dy)
		}
		if dy := geomComf.AgentRows[2].Rect.Y - geomComf.AgentRows[1].Rect.Y; dy != 2 {
			t.Fatalf("expected comfortable intra-group HERD entry delta Y=2, got %d", dy)
		}
	}
	// FILES always uses compact 1-line tree-CLI rows (no verbose line-2 folder/path subtitles),
	// while CHANGES keeps 2-line tiles so directory paths remain visible.
	if dy := geomComf.Drawer.FilesRows[1].Rect.Y - geomComf.Drawer.FilesRows[0].Rect.Y; dy != 1 {
		t.Fatalf("expected 1-line tree-CLI FILES row delta Y=1, got %d", dy)
	}
	if comfTxt := screenText(sim); !strings.Contains(comfTxt, "├─ a.go") || !strings.Contains(comfTxt, "└─ c.go") {
		t.Fatalf("expected tree-CLI connectors (├─ / └─) in FILES drawer:\n%s", comfTxt)
	}
	if dy := geomComf.Drawer.ChangesRows[1].Rect.Y - geomComf.Drawer.ChangesRows[0].Rect.Y; dy != 2 {
		t.Fatalf("expected comfortable CHANGES row delta Y=2, got %d", dy)
	}

	// 3. Flush TerminalArea directly below TabBarRect (the pane/drawer ╭───╮ top border provides natural breathing room),
	//    plus complete independent rounded boxes for split SPACES/HERD and FILES/CHANGES.
	cfg.RowDensity = "compact"
	st.MobileInboxOpen = false
	st.Drawer.Open = false
	sim.SetSize(46, 34)
	geomChat := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gap := geomChat.TerminalArea.Y - geomChat.TabBarRect.Y; gap != 1 {
		t.Fatalf("expected TerminalArea directly below tab bar (tabY=%d termY=%d)", geomChat.TabBarRect.Y, geomChat.TerminalArea.Y)
	}

	st.MobileInboxOpen = true
	st.SidebarPanelMode = "split"
	st.MobileSidebarPanelMode = "split"
	geomMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !geomMob.MobileInboxOpen {
		t.Fatalf("expected MobileInboxOpen on 46x34 viewport")
	}
	if geomMob.SidebarRect != geomMob.TerminalArea {
		t.Fatalf("expected mobile SidebarRect to cover TerminalArea, got sidebar=%+v term=%+v", geomMob.SidebarRect, geomMob.TerminalArea)
	}
	if geomMob.SidebarRect.Y != geomMob.TabBarRect.Y+geomMob.TabBarRect.H {
		t.Fatalf("expected SPACES box directly below mobile tab bar (tab=%+v boxY=%d)", geomMob.TabBarRect, geomMob.SidebarRect.Y)
	}
	if geomMob.SidebarWSRect.Y != geomMob.SidebarRect.Y {
		t.Fatalf("expected borderless mobile SPACES header flush at SidebarRect.Y (sidebarY=%d, wsY=%d)", geomMob.SidebarRect.Y, geomMob.SidebarWSRect.Y)
	}
	// Verify mobile SPACES has NO rounded box border characters.
	if rTL, _, _, _ := sim.GetContent(geomMob.SidebarRect.X, geomMob.SidebarRect.Y); rTL == '╭' {
		t.Fatalf("expected borderless mobile SPACES panel with no '╭' at top-left, got %q", rTL)
	}
	if len(geomMob.WorkspaceRows) == 0 || geomMob.WorkspaceRows[0].Rect.Y-geomMob.SidebarWSRect.Y != 2 {
		t.Fatalf("expected 1-line gap below mobile SPACES header before first row, got rows=%+v headerY=%d", geomMob.WorkspaceRows, geomMob.SidebarWSRect.Y)
	}
	if len(geomMob.SidebarVisibleRows) == 0 || geomMob.SidebarVisibleRows[0].Rect.Y-geomMob.SidebarDividerRect.Y != 2 {
		t.Fatalf("expected 1-line gap below HERD header before first row, got rows=%+v divY=%d", geomMob.SidebarVisibleRows, geomMob.SidebarDividerRect.Y)
	}

	st.MobileInboxOpen = false
	st.Drawer.Open = true
	st.Drawer.PanelMode = "split"
	st.MobileDrawerPanelMode = "split"
	geomMobDrw := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !geomMobDrw.DrawerOpen || geomMobDrw.DrawerRect != geomMobDrw.TerminalArea {
		t.Fatalf("expected mobile DrawerRect to cover TerminalArea, got drawer=%+v term=%+v", geomMobDrw.DrawerRect, geomMobDrw.TerminalArea)
	}
	filterY := geomMobDrw.DrawerRect.Y + 2 // borderless mobile: row 0 = FILES header, row 1 = breathing gap, row 2 = filter bar
	if gap := geomMobDrw.Drawer.FilesListRect.Y - filterY; gap != 2 {
		t.Fatalf("expected 1-line gap below FILES filter bar before FilesListRect, got filterY=%d filesY=%d", filterY, geomMobDrw.Drawer.FilesListRect.Y)
	}
	if rTL, _, _, _ := sim.GetContent(geomMobDrw.DrawerRect.X, geomMobDrw.DrawerRect.Y); rTL == '╭' {
		t.Fatalf("expected borderless mobile Files/Changes panel with no '╭' corner, got %q", rTL)
	}
	if gap := geomMobDrw.Drawer.ChangesListRect.Y - geomMobDrw.Drawer.DividerRect.Y; gap != 2 {
		t.Fatalf("expected 1-line gap below CHANGES divider before ChangesListRect, got divY=%d changesY=%d", geomMobDrw.Drawer.DividerRect.Y, geomMobDrw.Drawer.ChangesListRect.Y)
	}
}

func TestSpacesAccordionHerdPinRectsAndShipMenuRender(t *testing.T) {
	st := state.NewAppState()
	st.ShipVersion = "0.1.4"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/a", Foreground: &hc.Foreground{Name: "claude"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/a", Foreground: &hc.Foreground{Name: "bash"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/b", Foreground: &hc.Foreground{Name: "gemini"}}
	ws0, _, _ := st.AddWorkspace("alpha", "/srv/a", "", "t1")
	st.AddTab(0, "shell", "t2")
	st.AddWorkspace("beta", "/srv/b", "", "t3")

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	// 1. Collapsed by default -> 2 workspace rows, with chevron toggle hitboxes + HERD pin hitboxes (in split mode).
	st.SidebarPanelMode = "split"
	gCollapsed := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gCollapsed.SidebarSpaceRows) != 2 {
		t.Fatalf("expected 2 collapsed SidebarSpaceRows, got %d", len(gCollapsed.SidebarSpaceRows))
	}
	if len(gCollapsed.WorkspaceToggleRects) == 0 {
		t.Fatalf("expected non-empty WorkspaceToggleRects")
	}
	if len(gCollapsed.SidebarAgentPinRects) == 0 {
		t.Fatalf("expected non-empty SidebarAgentPinRects for HERD icon pin clicks")
	}

	// 2. Expanding alpha shows its 2 nested tabs right underneath alpha before beta.
	st.ToggleWorkspaceExpanded(ws0.ID)
	gExpanded := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gExpanded.SidebarSpaceRows) != 4 {
		t.Fatalf("expected 4 expanded SidebarSpaceRows (alpha + 2 tabs + beta), got %d", len(gExpanded.SidebarSpaceRows))
	}
	if gExpanded.SidebarSpaceRows[1].Kind != state.SidebarSpaceRowTab || gExpanded.SidebarSpaceRows[2].Kind != state.SidebarSpaceRowTab {
		t.Fatalf("expected rows 1..2 to be nested tabs, got %+v", gExpanded.SidebarSpaceRows)
	}
	txt := screenText(sim)
	wsLines := strings.Split(txt, "\n")
	for _, hr := range gExpanded.SidebarSpaceVisibleRows {
		if hr.Rect.Y >= 0 && hr.Rect.Y < len(wsLines) {
			rowTxt := wsLines[hr.Rect.Y]
			if strings.Contains(rowTxt, "├─") || strings.Contains(rowTxt, "└─") {
				t.Fatalf("SPACES nested tabs should use clean indentation without tree connector lines:\n%s", txt)
			}
		}
	}
	if !strings.Contains(txt, "shell") {
		t.Fatalf("expected nested tab name in SPACES:\n%s", txt)
	}
	// Nested tab rows stack tightly (1 row each, zero blank spacer between sibling tabs
	// and zero bottom spacer before the next workspace row).
	if len(gExpanded.SidebarSpaceVisibleRows) >= 4 {
		tab1 := gExpanded.SidebarSpaceVisibleRows[1].Rect
		tab2 := gExpanded.SidebarSpaceVisibleRows[2].Rect
		wsNext := gExpanded.SidebarSpaceVisibleRows[3].Rect
		if tab1.H != 1 || tab2.H != 1 || tab2.Y != tab1.Y+1 {
			t.Fatalf("expected tightly stacked 1-row nested tabs in SPACES, got tab1=%+v tab2=%+v", tab1, tab2)
		}
		if wsNext.Y != tab2.Y+1 {
			t.Fatalf("expected zero bottom gap after last nested tab before next workspace, got tab2=%+v wsNext=%+v", tab2, wsNext)
		}
	}

	// 3. Mobile Ship menu (opened by re-tapping Ship in bottom nav) is bottom-anchored with 9 consolidated items + lower-right Close.
	sim.SetSize(46, 32)
	st.Modal = &state.ModalState{Kind: state.ModalShipMenu, Title: "Ship"}
	gMenu := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gMenu.StatusModeRect.Empty() {
		t.Fatalf("expected StatusModeRect (≡ hamburger) to be removed on mobile top bar, got %+v", gMenu.StatusModeRect)
	}
	if len(gMenu.Modal.Rows) != 9 {
		t.Fatalf("expected 9 clickable rows in mobile Ship menu dialog, got %d", len(gMenu.Modal.Rows))
	}
	menuTxt := screenText(sim)
	for _, want := range []string{"Ship", "Agent Board", "Git Worktrees", "Command Palette", "Copy / Search", "Settings & Theme", "Check Updates", "Report Issue", "Queued Inbox", "Detach Session", "Close"} {
		if !strings.Contains(menuTxt, want) {
			t.Errorf("mobile Ship menu dialog missing %q:\n%s", want, menuTxt)
		}
	}
	for _, unwanted := range []string{"Quick Sheet", "━━━━━━━━", "Close Sheet", "✕"} {
		if strings.Contains(menuTxt, unwanted) {
			t.Errorf("mobile Ship menu dialog should not contain %q:\n%s", unwanted, menuTxt)
		}
	}
}

func TestSidebarWorkspaceRowAlignmentBeyondNine(t *testing.T) {
	st := state.NewAppState()
	st.SidebarVisible = true
	st.SidebarPanelMode = "tabbed"
	st.SidebarActiveTab = 0
	for i := 1; i <= 11; i++ {
		addr := fmt.Sprintf("t%d", i)
		st.Terminals[addr] = &hc.Terminal{Address: addr, State: "live", Cwd: fmt.Sprintf("/srv/ws%02d", i)}
		st.AddWorkspace(fmt.Sprintf("ws%02d", i), fmt.Sprintf("/srv/ws%02d", i), "", addr)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	cfg.RowDensity = "compact"
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	geom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())

	if len(geom.WorkspaceRows) < 11 {
		t.Fatalf("expected 11 visible workspace rows, got %d", len(geom.WorkspaceRows))
	}

	rowRunes := func(y, x0, w int) []rune {
		out := make([]rune, w)
		for i := 0; i < w; i++ {
			r, _, _, _ := sim.GetContent(x0+i, y)
			if r == 0 {
				r = ' '
			}
			out[i] = r
		}
		return out
	}

	runeIndex := func(row []rune, sub string) int {
		want := []rune(sub)
		for i := 0; i+len(want) <= len(row); i++ {
			match := true
			for j := range want {
				if row[i+j] != want[j] {
					match = false
					break
				}
			}
			if match {
				return i
			}
		}
		return -1
	}

	r0 := geom.WorkspaceRows[0]
	row1 := rowRunes(r0.Rect.Y, r0.Rect.X, r0.Rect.W)
	line1 := string(row1)
	nameCol1 := runeIndex(row1, "ws01")
	if nameCol1 < 0 {
		t.Fatalf("row 1 missing ws01: %q", line1)
	}
	if row1[4] != '1' {
		t.Fatalf("expected digit '1' at offset 4 on row 1, got %q in %q", row1[4], line1)
	}

	for _, idx := range []int{8, 9, 10} {
		hit := geom.WorkspaceRows[idx]
		row := rowRunes(hit.Rect.Y, hit.Rect.X, hit.Rect.W)
		line := string(row)
		wantName := fmt.Sprintf("ws%02d", idx+1)
		gotCol := runeIndex(row, wantName)
		if gotCol != nameCol1 {
			t.Errorf("row %d (%s) name column = %d, want %d (aligned with row 1)\nrow 1 : %q\nrow %2d: %q", idx+1, wantName, gotCol, nameCol1, line1, idx+1, line)
		}
		if idx >= 9 && (row[4] != ' ' || row[5] != ' ') {
			t.Errorf("row %d expected blank number gutter at offsets 4..5, got %q%q in %q", idx+1, row[4], row[5], line)
		}
		if row[6] != row1[6] {
			t.Errorf("row %d status dot at offset 6 = %q, want %q (aligned with row 1)", idx+1, row[6], row1[6])
		}
	}
}

func TestSidebarHerdGroupIndentAndCollapsedTotalCount(t *testing.T) {
	st := state.NewAppState()
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.SidebarGroupBy = "type"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/a", Foreground: &hc.Foreground{Name: "claude"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/a", Foreground: &hc.Foreground{Name: "gemini"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/b", Foreground: &hc.Foreground{Name: "bash"}}
	st.AddWorkspace("alpha", "/srv/a", "", "t1")
	st.AddTab(0, "gem", "t2")
	st.AddWorkspace("beta", "/srv/b", "", "t3")

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	rowRunes := func(y, x0, w int) []rune {
		out := make([]rune, w)
		for i := 0; i < w; i++ {
			r, _, _, _ := sim.GetContent(x0+i, y)
			if r == 0 {
				r = ' '
			}
			out[i] = r
		}
		return out
	}

	// 1. Grouped by type: entries are indented by 2 cols (status dot at offset 3, matching header text),
	// pin hitbox starts at offset 3, and HERD header shows (3).
	st.SidebarPanelMode = "split"
	geom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if geom.HerdTotalCount != 3 {
		t.Fatalf("expected HerdTotalCount=3, got %d", geom.HerdTotalCount)
	}
	if !strings.Contains(screenText(sim), "HERD (3)") {
		t.Fatalf("expected HERD (3) in sidebar:\n%s", screenText(sim))
	}
	var entryHit HitRow
	foundEntry := false
	for _, h := range geom.SidebarVisibleRows {
		if h.Index < len(geom.SidebarLowerRows) && geom.SidebarLowerRows[h.Index].Kind == state.SidebarRowEntry {
			entryHit = h
			foundEntry = true
			break
		}
	}
	if !foundEntry {
		t.Fatalf("expected at least one visible HERD entry row")
	}
	groupedRow := rowRunes(entryHit.Rect.Y, entryHit.Rect.X, entryHit.Rect.W)
	if groupedRow[1] != ' ' || groupedRow[2] != ' ' || groupedRow[3] != ' ' || groupedRow[4] == ' ' {
		t.Fatalf("expected grouped HERD entry to have 1-col bar gap + 2-col group indent (dot at offset 4), got %q", string(groupedRow))
	}
	if len(geom.SidebarAgentPinRects) == 0 || geom.SidebarAgentPinRects[0].Rect.X != entryHit.Rect.X+4 {
		t.Fatalf("expected indented pin hitbox at X=%d, got %+v", entryHit.Rect.X+4, geom.SidebarAgentPinRects)
	}

	// 2. Collapsing AGENTS (2) keeps HERD total count at (3) in both split and tabbed modes!
	st.ToggleSidebarGroupCollapse("agents")
	geomCollapsed := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if geomCollapsed.HerdTotalCount != 3 {
		t.Fatalf("expected HerdTotalCount=3 while agents collapsed, got %d", geomCollapsed.HerdTotalCount)
	}
	if !strings.Contains(screenText(sim), "HERD (3)") {
		t.Fatalf("expected HERD (3) even when AGENTS group is collapsed:\n%s", screenText(sim))
	}
	st.SidebarPanelMode = "tabbed"
	st.SidebarActiveTab = 1
	st.SidebarWidth = 44
	geomTabbed := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if geomTabbed.HerdTotalCount != 3 || !strings.Contains(screenText(sim), "HERD (3)") {
		t.Fatalf("expected tabbed HERD (3) while collapsed (count=%d):\n%s", geomTabbed.HerdTotalCount, screenText(sim))
	}

	// 3. Ungrouped ("none") renders entries without the 2-col group indent (1-col gap after accent bar, status dot at offset 2).
	st.SidebarGroupBy = "none"
	geomFlat := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if geomFlat.HerdTotalCount != 3 || len(geomFlat.SidebarVisibleRows) == 0 {
		t.Fatalf("expected flat HERD count=3 and visible rows, got count=%d rows=%d", geomFlat.HerdTotalCount, len(geomFlat.SidebarVisibleRows))
	}
	flatHit := geomFlat.SidebarVisibleRows[0]
	flatRow := rowRunes(flatHit.Rect.Y, flatHit.Rect.X, flatHit.Rect.W)
	if flatRow[1] != ' ' || flatRow[2] == ' ' {
		t.Fatalf("expected ungrouped HERD entry status dot at offset 2, got %q", string(flatRow))
	}
}

type cachedMapVT struct {
	panes map[layout.PaneID]*vt.PaneVT
	cache PaneRenderCache
}

func (c *cachedMapVT) PaneVT(id layout.PaneID) *vt.PaneVT { return c.panes[id] }
func (c *cachedMapVT) PaneRenderCache() *PaneRenderCache  { return &c.cache }

func TestPaneRenderCacheHitInvalidationAndWideRunes(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 20)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName(cfg.Theme)

	st := state.NewAppState()
	st.SidebarVisible = false
	st.AddWorkspace("demo", "/tmp/demo", "", "t1")
	paneID := st.CurrentTab().Layout.Focus

	pvt := vt.NewPaneVT(80, 14, 100)
	defer pvt.Close()
	pvt.Write([]byte("HELLO_CACHE 中文"))

	vts := &cachedMapVT{panes: map[layout.PaneID]*vt.PaneVT{paneID: pvt}}

	// 1. First render populates cache (screenText reads each cell column, so 2-col CJK renders as "中 文").
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "HELLO_CACHE 中 文") {
		t.Fatalf("first render missing content:\n%s", screenText(sim))
	}
	if len(vts.cache.entries) != 1 || vts.cache.entries[paneID] == nil {
		t.Fatalf("expected pane surface to be cached")
	}

	// 2. Second render hits cache cleanly even after screen is cleared underneath.
	sim.Clear()
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "HELLO_CACHE 中 文") {
		t.Fatalf("cached replay missing content:\n%s", screenText(sim))
	}

	// 3. Frozen pane keeps serving cached snapshot across clear+resize without blanking.
	if !pvt.FreezeViewport() {
		t.Fatalf("expected FreezeViewport=true")
	}
	pvt.Write([]byte("\x1b[2J\x1b[H"))
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "HELLO_CACHE 中 文") {
		t.Fatalf("frozen cached pane flashed blank:\n%s", screenText(sim))
	}

	// 4. Unfreezing with new content invalidates cache via RenderGen and paints new text.
	pvt.Write([]byte("UPDATED_FRAME"))
	pvt.UnfreezeViewport()
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if txt := screenText(sim); !strings.Contains(txt, "UPDATED_FRAME") || strings.Contains(txt, "HELLO_CACHE") {
		t.Fatalf("expected cache invalidation after unfreeze, got:\n%s", txt)
	}

	vts.cache.Drop(paneID)
	if len(vts.cache.entries) != 0 {
		t.Fatalf("expected Drop to remove cache entry")
	}
}

func TestPinnedRowOmitsRedundantStarUnderPinnedGroupHeader(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(110, 30)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName(cfg.Theme)

	st := state.NewAppState()
	st.SidebarVisible = true
	st.SidebarWidth = 38
	st.SidebarGroupBy = "type"
	n1, n2 := "chief", "worker"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", Name: &n1, State: "live", Cwd: "/tmp/ws", Argv: []string{"claude"},
		Status: &hc.Status{State: "idle", App: "claude"},
		Labels: map[string]string{"herdr.pinned": "1"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", Name: &n2, State: "live", Cwd: "/tmp/ws", Argv: []string{"codex"},
		Status: &hc.Status{State: "idle", App: "codex"},
	}
	st.AddWorkspace("ws", "/tmp/ws", "", "t1")
	st.AddTab(0, "", "t2")

	rowText := func(r layout.Rect) string {
		var b strings.Builder
		for x := r.X; x < r.X+r.W; x++ {
			ch, _, _, _ := sim.GetContent(x, r.Y)
			if ch == 0 {
				ch = ' '
			}
			b.WriteRune(ch)
		}
		return b.String()
	}

	// 1. Grouped by type: header shows `★ PINNED (1)`, while the pinned row underneath omits redundant `★`!
	st.SidebarPanelMode = "split"
	geom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	var headerLine, pinnedLine, agentLine string
	for _, h := range geom.SidebarVisibleRows {
		row := geom.SidebarLowerRows[h.Index]
		if row.Kind == state.SidebarRowGroupHeader && row.GroupKey == "pinned" {
			headerLine = rowText(h.Rect)
		} else if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr == "t1" {
			pinnedLine = rowText(h.Rect)
		} else if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr == "t2" {
			agentLine = rowText(h.Rect)
		}
	}
	if !strings.Contains(headerLine, "PINNED (1)") || strings.Contains(headerLine, "★") {
		t.Fatalf("expected clean PINNED (1) header without ★, got %q", headerLine)
	}
	if strings.Contains(pinnedLine, "★") {
		t.Fatalf("pinned row under PINNED header must omit redundant ★, got %q", pinnedLine)
	}
	// Verify pinned row icon column aligns identically with unpinned agent row.
	if strings.Index(pinnedLine, "chief") != strings.Index(agentLine, "worker") {
		t.Fatalf("pinned row text misaligned with agent row:\n  pinned: %q\n  agent:  %q", pinnedLine, agentLine)
	}

	// 2. Flat list (group_by=none): no PINNED header, so pinned row DOES keep `★`.
	st.SidebarGroupBy = "none"
	geomFlat := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	pinnedFlat := ""
	for _, h := range geomFlat.SidebarVisibleRows {
		row := geomFlat.SidebarLowerRows[h.Index]
		if row.Kind == state.SidebarRowEntry && row.Entry.TerminalAddr == "t1" {
			pinnedFlat = rowText(h.Rect)
		}
	}
	if !strings.Contains(pinnedFlat, "★") {
		t.Fatalf("pinned row in ungrouped flat list must retain ★, got %q", pinnedFlat)
	}
}

func TestM3DesignSystemDesktopRailMobileNavTilesAndSheets(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app",
		Status: &hc.Status{State: "blocked", App: "claude", Message: "Approve bash: go test?"},
	}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/api", Argv: []string{"bash"}}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.SplitFocusedPane(layout.SplitVertical, "t2")
	st.AddWorkspace("api", "/srv/api", "", "t2")
	st.SwitchWorkspace(0)
	st.WorkspaceGit = map[string]workspace.GitSummary{
		st.Workspaces[0].ID: {IsRepo: true, Branch: "feat/m3", DirtyCount: 4, Ahead: 1},
	}

	// 1. Desktop collapsed drawers (120x36) -> zero side rails so Ship gets 100% width, with [ » ] first-left and [ « ] last-right on TabBar!
	sim.SetSize(120, 36)
	st.SidebarVisible = false
	st.Drawer.Open = false
	gRail := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gRail.NavRailRect.Empty() || !gRail.CodeRailRect.Empty() {
		t.Fatalf("expected zero side rails when desktop drawers are collapsed, got nav=%+v code=%+v", gRail.NavRailRect, gRail.CodeRailRect)
	}
	if gRail.MainRect.W != 120 {
		t.Fatalf("expected collapsed drawers to give Ship 100%% horizontal width (120), got %d", gRail.MainRect.W)
	}
	if gRail.InboxButtonRect.Empty() || gRail.InboxButtonRect.X != 0 {
		t.Fatalf("expected left drawer expand button at first-left of TabBar (X=0), got %+v", gRail.InboxButtonRect)
	}
	if gRail.DrawerButtonRect.Empty() || gRail.DrawerButtonRect.X+gRail.DrawerButtonRect.W != 120 {
		t.Fatalf("expected right drawer expand button at last-right of TabBar, got %+v", gRail.DrawerButtonRect)
	}
	if gRail.TerminalArea.Y != gRail.TabBarRect.Y+1 {
		t.Fatalf("expected boxed Ship pane directly below desktop tab bar, got tabY=%d termY=%d", gRail.TabBarRect.Y, gRail.TerminalArea.Y)
	}
	if rTop, _, _, _ := sim.GetContent(gRail.MainRect.X, gRail.TerminalArea.Y); rTop != '┌' {
		t.Errorf("expected Ship pane top-left square corner '┌' at Y=%d, got %q", gRail.TerminalArea.Y, rTop)
	}
	if gRail.StatusKeysRect.Empty() {
		t.Errorf("expected clickable KEYS chip beside SHIP in desktop status bar")
	}
	st.ZenMode = true
	gZen := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gZen.NavRailRect.Empty() || !gZen.CodeRailRect.Empty() {
		t.Fatalf("Zen mode must hide both left and right desktop rails, got left=%+v right=%+v", gZen.NavRailRect, gZen.CodeRailRect)
	}
	st.ZenMode = false

	// 2. Mobile Terminal (46x30): 3-row vertically centered Bottom Navigation Bar (Ship / Spaces / Herd / Files / Chg), NO Approve/Deny bar!
	sim.SetSize(46, 30)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	mobTxt := screenText(sim)
	if gMob.MobileNavRect.Empty() || gMob.MobileNavRect.H != 3 {
		t.Fatalf("expected 3-row vertically centered mobile M3 Bottom Navigation Bar, got %+v", gMob.MobileNavRect)
	}
	if !gMob.MobileActionBarRect.Empty() {
		t.Fatalf("mobile Terminal must NOT show a docked Approve/Deny toolbar, got %+v", gMob.MobileActionBarRect)
	}
	mobLines := strings.Split(mobTxt, "\n")
	if strings.Trim(mobLines[gMob.MobileNavRect.Y], "▄") != "" || strings.Trim(mobLines[gMob.MobileNavRect.Y+2], "▀") != "" {
		t.Errorf("expected half-character ▄/▀ top/bottom padding rows around vertically centered mobile nav bar:\n%q\n%q\n%q",
			mobLines[gMob.MobileNavRect.Y], mobLines[gMob.MobileNavRect.Y+1], mobLines[gMob.MobileNavRect.Y+2])
	}
	navCenterLine := mobLines[gMob.MobileNavRect.Y+1]
	for _, want := range []string{"Ship", "Spaces", "Herd", "Files", "Chg"} {
		if !strings.Contains(navCenterLine, want) {
			t.Errorf("mobile Bottom Navigation Bar center row missing %q\n%s", want, navCenterLine)
		}
	}
	if strings.Contains(mobTxt, "Let's Ship") {
		t.Errorf("mobile lower-left destination should be 'Ship' only, not 'Let's Ship'")
	}

	// 3. Mobile HERD: 2-line list tiles with OSC 7501 subtitle + trailing ★/☆ & ⋮ buttons, NO Approve/Deny bar!
	st.MobileInboxOpen = true
	st.FocusedDockPane = state.DockSpacesPaneID
	st.SidebarActiveTab = 1
	st.NavigateSection = 1
	gHerd := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	herdTxt := screenText(sim)
	if !gHerd.MobileActionBarRect.Empty() {
		t.Fatalf("mobile HERD must NOT show a docked Approve/Deny toolbar, got %+v", gHerd.MobileActionBarRect)
	}
	if len(gHerd.SidebarAgentPinRects) == 0 || len(gHerd.SidebarAgentMenuRects) == 0 {
		t.Fatalf("expected trailing ★/☆ and ⋮ hitboxes on mobile HERD rows, got pin=%+v menu=%+v",
			gHerd.SidebarAgentPinRects, gHerd.SidebarAgentMenuRects)
	}
	if gHerd.SidebarAgentPinRects[0].Rect.H != 2 || gHerd.SidebarAgentMenuRects[0].Rect.H != 2 {
		t.Fatalf("expected 2-row-tall trailing button hitboxes on mobile HERD, got pin=%+v menu=%+v",
			gHerd.SidebarAgentPinRects[0], gHerd.SidebarAgentMenuRects[0])
	}
	if !strings.Contains(herdTxt, "Approve bash: go test?") || !strings.Contains(herdTxt, "⋮") {
		t.Errorf("expected 2-line HERD tile subtitle and trailing ⋮:\n%s", herdTxt)
	}

	// 4. Per-Agent Row Action Bottom Sheet (ModalRowActions) renders drag handle + Cancel + Scrim.
	st.Modal = &state.ModalState{
		Kind:            state.ModalRowActions,
		Title:           "claude",
		Prompt:          "blocked · app",
		TargetAddr:      "t1",
		RowActionKind:   "agent",
		RowActionPinned: true,
		RowActionStatus: "blocked",
	}
	gSheet := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	sheetTxt := screenText(sim)
	// Mobile Row Action dialog uses 4-cell side margins and auto-fits rows + bottom Close bar.
	if gSheet.Modal.Box.X != 4 || gSheet.Modal.Box.W != 38 || len(gSheet.Modal.Rows) != 6 {
		t.Fatalf("expected mobile Row Action dialog with 4-cell margin & 6 items, got box=%+v rows=%d",
			gSheet.Modal.Box, len(gSheet.Modal.Rows))
	}
	for _, want := range []string{"Open Terminal", "Unpin Agent", "Send Reply Line", "Close"} {
		if !strings.Contains(sheetTxt, want) {
			t.Errorf("mobile Row Action dialog missing %q\n%s", want, sheetTxt)
		}
	}
	for _, unwanted := range []string{"━━━", "Close Sheet", "✕"} {
		if strings.Contains(sheetTxt, unwanted) {
			t.Errorf("mobile Row Action dialog should not contain %q\n%s", unwanted, sheetTxt)
		}
	}
}

func TestM3BorderlessDialogStackedRailsAndLightThemeHerdHeaders(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	cfg.Theme = "tokyo_night_day"
	cfg.SidebarPanelMode = "split"
	pal := config.PaletteByName(cfg.Theme)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = false
	st.Drawer.Open = false
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"},
		Status: &hc.Status{State: "idle", App: "claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/srv/app", Argv: []string{"bash"},
	}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.AddWorkspace("term", "/srv/term", "", "t2")
	st.Modal = &state.ModalState{Kind: state.ModalSettings}

	// 1. Borderless Settings modal + stacked SPACES-style collapsed rails on tokyo_night_day.
	sim.SetSize(120, 36)
	g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txt := screenText(sim)
	box := g.Modal.Box
	for y := box.Y; y < box.Y+box.H; y++ {
		for x := box.X; x < box.X+box.W; x++ {
			r, _, _, _ := sim.GetContent(x, y)
			if r == '╭' || r == '╮' || r == '╰' || r == '╯' {
				t.Errorf("expected borderless modal with no %q border char at (%d,%d)", r, x, y)
			}
		}
	}
	// Title bar uses sub-cell 1/8 block padding ('▁' on top row, SurfaceHigh title row at box.Y+1, '▔' on box.Y+2).
	rTop, _, stTop, _ := sim.GetContent(box.X, box.Y)
	fgTop, _, _ := stTop.Decompose()
	if rTop != '▁' || fgTop != pal.SurfaceHigh {
		t.Errorf("expected sub-cell '▁' top title padding in SurfaceHigh at (%d,%d), got rune=%q fg=%v want=%v", box.X, box.Y, rTop, fgTop, pal.SurfaceHigh)
	}
	rTitle, _, stTitle, _ := sim.GetContent(box.X, box.Y+1)
	_, bgTitle, _ := stTitle.Decompose()
	if rTitle != ' ' || bgTitle != pal.SurfaceHigh {
		t.Errorf("expected flush title row background (SurfaceHigh) at (%d,%d), got rune=%q bg=%v want=%v", box.X, box.Y+1, rTitle, bgTitle, pal.SurfaceHigh)
	}
	rBot, _, stBot, _ := sim.GetContent(box.X, box.Y+2)
	fgBot, _, _ := stBot.Decompose()
	if rBot != '▔' || fgBot != pal.SurfaceHigh {
		t.Errorf("expected sub-cell '▔' bottom title padding in SurfaceHigh at (%d,%d), got rune=%q fg=%v want=%v", box.X, box.Y+2, rBot, fgBot, pal.SurfaceHigh)
	}
	if strings.Contains(txt, "▎") {
		t.Errorf("expected no overhanging U+258E '▎' glyphs anywhere on screen")
	}
	// Settings modal has 3-row sub-cell title chrome (▁ / title / ▔) + search bar + rule = box.Y+5 for first row.
	if len(g.Modal.Rows) == 0 || g.Modal.Rows[0].Rect.Y != box.Y+5 || g.Modal.Rows[0].Rect.X != box.X+2 {
		t.Errorf("expected sub-cell padded title bar + 2-cell body padding inside Settings modal (box=%+v), got first row=%+v", box, g.Modal.Rows)
	}
	if !strings.Contains(txt, "search settings…") {
		t.Errorf("expected Settings modal search placeholder:\n%s", txt)
	}
	// Filtering Settings narrows rendered rows and displays the match badge.
	st.Modal.Query = "focus"
	gFiltered := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gFiltered.Modal.Rows) != 1 {
		t.Errorf("expected Settings search %q to narrow to 1 row (Focus color), got %d", st.Modal.Query, len(gFiltered.Modal.Rows))
	}
	txtFiltered := screenText(sim)
	if !strings.Contains(txtFiltered, "Focus color") || !strings.Contains(txtFiltered, "1/") {
		t.Errorf("expected filtered Settings modal to show Focus color and match badge:\n%s", txtFiltered)
	}
	st.Modal.Query = "zzzz-no-match"
	gEmpty := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gEmpty.Modal.Rows) != 0 || !strings.Contains(screenText(sim), "No matching settings") {
		t.Errorf("expected empty Settings search state, got rows=%d:\n%s", len(gEmpty.Modal.Rows), screenText(sim))
	}
	if !g.NavRailRect.Empty() || !g.CodeRailRect.Empty() || g.InboxButtonRect.Empty() || g.DrawerButtonRect.Empty() {
		t.Errorf("expected zero side rails and TabBar edge expand buttons when drawers are collapsed")
	}

	// 2. Expanded sidebar on light theme: HERD accordion headers must use SurfaceLow (never ColorDefault),
	//    occupy 1 row directly above their first item, and leave a 1-row bottom gap after an expanded group's last entry.
	st.Modal = nil
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.SidebarGroupBy = "type"
	g2 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	foundHeader := false
	foundInterGroupGap := false
	for i, hit := range g2.SidebarVisibleRows {
		if hit.Index >= 0 && hit.Index < len(g2.SidebarLowerRows) && g2.SidebarLowerRows[hit.Index].Kind == state.SidebarRowGroupHeader {
			foundHeader = true
			if hit.Rect.H != 1 {
				t.Errorf("expected 1-row HERD accordion header height, got H=%d", hit.Rect.H)
			}
			_, _, hst, _ := sim.GetContent(hit.Rect.X+1, hit.Rect.Y)
			_, hbg, _ := hst.Decompose()
			if hbg == tcell.ColorDefault || hbg != pal.SurfaceLow {
				t.Errorf("light-theme HERD accordion header painted wrong bg=%v (want SurfaceLow=%v)", hbg, pal.SurfaceLow)
			}
			if i+1 < len(g2.SidebarVisibleRows) {
				nextHit := g2.SidebarVisibleRows[i+1]
				if nextHit.Rect.Y != hit.Rect.Y+1 {
					t.Errorf("expected first item directly below HERD header (dy=1), got dy=%d", nextHit.Rect.Y-hit.Rect.Y)
				}
			}
			if i > 0 && g2.SidebarLowerRows[g2.SidebarVisibleRows[i-1].Index].Kind == state.SidebarRowEntry {
				prevHit := g2.SidebarVisibleRows[i-1]
				if hit.Rect.Y != prevHit.Rect.Y+prevHit.Rect.H {
					t.Errorf("expected zero extra bottom margin after last entry of previous HERD group, prev=%+v cur=%+v", prevHit.Rect, hit.Rect)
				}
				foundInterGroupGap = true
			}
		}
	}
	if !foundHeader || !foundInterGroupGap {
		t.Fatalf("expected HERD accordion headers and inter-group gap in split sidebar (foundHeader=%v foundInterGroupGap=%v)", foundHeader, foundInterGroupGap)
	}

	// 3. Tabbed HERD drawer: clean Row 0 [SPACES] [HERD] [⋮] (1-col gap), 1-row gap to centered
	//    Group/Sort/Alert chips, and bottom-right [«] collapse button.
	st.SidebarPanelMode = "tabbed"
	st.SidebarActiveTab = 1
	g3 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if g3.SidebarTabSpacesRect.Y != g3.SidebarRect.Y {
		t.Errorf("expected SPACES/HERD tabs on unboxed Row 0 above box (Y=%d), got tabs Y=%d", g3.SidebarRect.Y, g3.SidebarTabSpacesRect.Y)
	}
	if tabGap := g3.SidebarTabHerdRect.X - (g3.SidebarTabSpacesRect.X + g3.SidebarTabSpacesRect.W); tabGap != 1 {
		t.Errorf("expected 1-col gap between SPACES and HERD tabs, got %d", tabGap)
	}
	if g3.SidebarMenuRect.Empty() || g3.SidebarMenuRect.Y != g3.SidebarTabHerdRect.Y {
		t.Errorf("expected ⋮ menu aligned on right of HERD tab row, got menu=%+v herd=%+v", g3.SidebarMenuRect, g3.SidebarTabHerdRect)
	}
	if g3.SidebarCloseRect.Empty() || g3.SidebarCloseRect.Y != g3.SidebarRect.Y+g3.SidebarRect.H-2 {
		t.Errorf("expected bottom-right « collapse button at bottom inner row of Left drawer, got close=%+v sidebar=%+v", g3.SidebarCloseRect, g3.SidebarRect)
	}
	if g3.SidebarGroupRect.Y != g3.SidebarTabSpacesRect.Y+2 {
		t.Errorf("expected 1-row breathing gap between tabs and Group/Sort/Alert chips, got chips Y=%d tabs Y=%d", g3.SidebarGroupRect.Y, g3.SidebarTabSpacesRect.Y)
	}
	if chipGap := g3.SidebarSortRect.X - (g3.SidebarGroupRect.X + g3.SidebarGroupRect.W); chipGap != 2 {
		t.Errorf("expected 2-col gap between Group and Sort chips, got %d", chipGap)
	}
	leftPad := g3.SidebarGroupRect.X - g3.SidebarRect.X
	rightPad := (g3.SidebarRect.X + g3.SidebarRect.W) - (g3.SidebarFilterRect.X + g3.SidebarFilterRect.W)
	if leftPad-rightPad > 1 || rightPad-leftPad > 1 {
		t.Errorf("expected Group/Sort/Alert chips horizontally centered inside boxed drawer (leftPad=%d rightPad=%d)", leftPad, rightPad)
	}
}

func TestRound1ReviewFixes(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteByName("catppuccin")
	km, _ := config.BuildKeymap(cfg.Keys)

	// 1. High #1: CHANGES footer chip emits "stage" when !ShowStaged and "unstage" when ShowStaged.
	sim.SetSize(120, 36)
	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"},
		Status: &hc.Status{State: "working", App: "claude", Message: "SUBROW-MSG-CHECK"},
	}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.Drawer.Open = true
	st.Drawer.Tab = int(DrawerTabChanges)
	st.Drawer.Repo = workspace.GitRepoInfo{
		IsRepo: true,
		Branch: "main",
		Files:  []workspace.ChangedFile{{Path: "a.go", Staged: true, Unstaged: true}},
	}
	st.Drawer.ShowStaged = false
	gUnstg := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	hasBtnID := func(d DrawerGeometry, id string) bool {
		for _, b := range d.Buttons {
			if b.ID == id {
				return true
			}
		}
		return false
	}
	if !hasBtnID(gUnstg.Drawer, "stage") {
		t.Errorf("expected footer button id 'stage' when ShowStaged=false, got %+v", gUnstg.Drawer.Buttons)
	}
	st.Drawer.ShowStaged = true
	gStg := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !hasBtnID(gStg.Drawer, "unstage") {
		t.Errorf("expected footer button id 'unstage' when ShowStaged=true, got %+v", gStg.Drawer.Buttons)
	}
	st.Drawer.Open = false

	// 2. High #2: dimScreenScrim must preserve width-2 CJK/emoji cells without overwriting their trailing cell.
	sim.Clear()
	sim.Put(2, 2, "中", tcell.StyleDefault.Foreground(pal.Text).Background(pal.SurfaceLowest))
	sim.Put(6, 2, "🚀", tcell.StyleDefault.Foreground(pal.Text).Background(pal.SurfaceLowest))
	_, beforeContCJK, _ := sim.Get(3, 2)
	_, beforeContEmoji, _ := sim.Get(7, 2)
	dimScreenScrim(sim, layout.Rect{X: 0, Y: 0, W: 20, H: 6}, pal)
	sCJK, stCJK, wCJK := sim.Get(2, 2)
	_, afterContCJK, _ := sim.Get(3, 2)
	sEmoji, stEmoji, wEmoji := sim.Get(6, 2)
	_, afterContEmoji, _ := sim.Get(7, 2)
	_, bgCJK, _ := stCJK.Decompose()
	_, bgEmoji, _ := stEmoji.Decompose()
	if sCJK != "中" || wCJK != 2 || bgCJK == pal.SurfaceLowest || afterContCJK != beforeContCJK {
		t.Errorf("dimScreenScrim corrupted CJK cell: str=%q w=%d bg=%v contChanged=%v", sCJK, wCJK, bgCJK, afterContCJK != beforeContCJK)
	}
	if sEmoji != "🚀" || wEmoji != 2 || bgEmoji == pal.SurfaceLowest || afterContEmoji != beforeContEmoji {
		t.Errorf("dimScreenScrim corrupted emoji cell: str=%q w=%d bg=%v contChanged=%v", sEmoji, wEmoji, bgEmoji, afterContEmoji != beforeContEmoji)
	}

	// 3. Medium #4: ultra-narrow mobile nav bar (20x20 -> sw=4) never slices mid-UTF-8.
	sim.SetSize(20, 20)
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if narrowTxt := screenText(sim); !utf8.ValidString(narrowTxt) {
		t.Errorf("narrow mobile nav bar produced invalid UTF-8: %q", narrowTxt)
	}

	// 4. Medium #6: terminal theme RenderToast uses opaque InverseSurface (not ColorDefault) and SurfaceHighest != ColorGray.
	palTerm := config.PaletteByName("terminal")
	if palTerm.SurfaceHighest != tcell.ColorNavy {
		t.Errorf("terminal SurfaceHighest=%v, want ColorNavy", palTerm.SurfaceHighest)
	}
	sim.SetSize(60, 12)
	sim.Clear()
	RenderToast(sim, layout.Rect{X: 0, Y: 0, W: 60, H: 12}, &state.Toast{Message: "Saved"}, palTerm)
	_, toastStyle, _ := sim.Get(30, 10)
	toastFg, toastBg, _ := toastStyle.Decompose()
	if toastBg == tcell.ColorDefault || toastFg == tcell.ColorDefault {
		t.Errorf("terminal theme toast should use opaque InverseSurface/InverseOnSurface, got fg=%v bg=%v", toastFg, toastBg)
	}

	// 5. Medium #7: Horizontal split band (vertical monitor DockTop) renders HERD Line 2 OSC 7501 sub-row.
	sim.SetSize(90, 50)
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.PanelOrientation = "vertical"
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "SUBROW-MSG-CHECK") {
		t.Errorf("expected horizontal split band HERD to render Line 2 sub-row message")
	}
	st.PanelOrientation = "auto"

	// 6. Low #8: MobileInboxOpen suppresses Drawer ShowDetail MobileActionBarRect.
	sim.SetSize(46, 30)
	st.MobileInboxOpen = true
	st.Drawer.Open = true
	st.Drawer.ShowDetail = true
	gMob := ComputeGeometryWithConfig(46, 30, st, cfg)
	if !gMob.MobileActionBarRect.Empty() {
		t.Errorf("expected empty MobileActionBarRect when MobileInboxOpen=true, got %+v", gMob.MobileActionBarRect)
	}

	// 7. FILES multi-depth tree-CLI rendering: single root has no connector, nested dirs/files use │  / ├─ / └─ and zero "folder" subtitles.
	entries := []workspace.TreeEntry{
		{Name: "ship-herdr", RelPath: "ship-herdr", Depth: 0, IsDir: true, Expanded: true},
		{Name: "internal", RelPath: "ship-herdr/internal", Depth: 1, IsDir: true, Expanded: true},
		{Name: "app", RelPath: "ship-herdr/internal/app", Depth: 2, IsDir: true, Expanded: false},
		{Name: "ui", RelPath: "ship-herdr/internal/ui", Depth: 2, IsDir: true, Expanded: false},
		{Name: "go.mod", RelPath: "ship-herdr/go.mod", Depth: 1, IsDir: false},
	}
	wantPrefixes := []string{"", "├─ ", "│  ├─ ", "│  └─ ", "└─ "}
	for i, want := range wantPrefixes {
		if got := fileTreePrefix(entries, i); got != want {
			t.Errorf("fileTreePrefix(entries, %d) = %q, want %q", i, got, want)
		}
	}
	st.MobileInboxOpen = false
	st.Drawer.ShowDetail = false
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.TreeEntries = entries
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	filesTxt := screenText(sim)
	if strings.Contains(filesTxt, "folder") {
		t.Errorf("FILES drawer must not render verbose 'folder' subtitle:\n%s", filesTxt)
	}
	for _, want := range []string{"▾ ship-herdr", "├─ ▾ internal", "│  ├─ ▸ app", "│  └─ ▸ ui", "└─ go.mod"} {
		if !strings.Contains(filesTxt, want) {
			t.Errorf("FILES drawer missing tree-CLI row %q:\n%s", want, filesTxt)
		}
	}
}

func TestFocusedPaneBoxBordersPaddingAndMobileWrapAction(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("init sim: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteFor("catppuccin", "coral")
	km, err := config.BuildKeymap(cfg.Keys)
	if err != nil {
		t.Fatalf("keymap: %v", err)
	}

	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"},
		Status: &hc.Status{State: "working", App: "claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/srv/app", Argv: []string{"zsh"},
	}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	tab := st.CurrentTab()
	if tab == nil {
		t.Fatalf("expected tab")
	}
	if st.SplitFocusedPane(layout.SplitVertical, "t2") == nil {
		t.Fatalf("expected split pane")
	}
	st.SidebarVisible = true
	st.SidebarPanelMode = "tabbed"
	st.Drawer.Open = true
	st.Drawer.PanelMode = "tabbed"
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.ShowDetail = true
	st.Drawer.Preview = &workspace.FilePreview{
		RelPath:    "main.go",
		Lines:      []string{"package main", "func main() { println(\"hello world from a very long line for wrapping\") }"},
		TotalLines: 2,
	}

	cellAt := func(x, y int) (rune, tcell.Color) {
		r, _, style, _ := sim.GetContent(x, y)
		fg, _, _ := style.Decompose()
		return r, fg
	}
	assertBoxFrame := func(name string, r layout.Rect, wantFg tcell.Color) {
		t.Helper()
		corners := []struct {
			x, y int
			ch   rune
		}{
			{r.X, r.Y, '┌'},
			{r.X + r.W - 1, r.Y, '┐'},
			{r.X, r.Y + r.H - 1, '└'},
			{r.X + r.W - 1, r.Y + r.H - 1, '┘'},
		}
		for _, c := range corners {
			gotCh, gotFg := cellAt(c.x, c.y)
			if gotCh != c.ch {
				t.Errorf("%s corner (%d,%d) rune=%q, want %q", name, c.x, c.y, gotCh, c.ch)
			}
			if gotFg != wantFg {
				t.Errorf("%s corner (%d,%d) fg=%v, want %v", name, c.x, c.y, gotFg, wantFg)
			}
		}
	}

	// 1. Desktop (130x36): Ship pane focused -> focused pane has pal.Focus rounded box + 1-col horizontal inner padding;
	//    unfocused split pane, Spaces, and Files have muted OutlineVariant rounded box borders.
	sim.SetSize(130, 36)
	st.Mode = state.ModeNormal
	g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	tabPanes := 0
	for _, p := range g.Panes {
		if !state.IsDockPaneID(p.ID) {
			tabPanes++
		}
	}
	if tabPanes != 2 {
		t.Fatalf("expected 2 split panes, got %d (total %d)", tabPanes, len(g.Panes))
	}
	var focusedPane, unfocusedPane layout.PaneRect
	for _, p := range g.Panes {
		if state.IsDockPaneID(p.ID) {
			continue
		}
		if p.IsFocused {
			focusedPane = p
		} else {
			unfocusedPane = p
		}
	}
	assertBoxFrame("focused Ship pane", focusedPane.Rect, pal.Focus)
	assertBoxFrame("unfocused Ship pane", unfocusedPane.Rect, pal.OutlineVariant)
	if focusedPane.Inner.X != focusedPane.Rect.X+2 || focusedPane.Inner.W != focusedPane.Rect.W-4 {
		t.Errorf("expected 1-col border + 1-col inner horizontal padding on Ship pane: rect=%+v inner=%+v", focusedPane.Rect, focusedPane.Inner)
	}
	if focusedPane.Inner.Y != focusedPane.Rect.Y+1 || focusedPane.Inner.H != focusedPane.Rect.H-2 {
		t.Errorf("expected 1-row top/bottom box border on Ship pane: rect=%+v inner=%+v", focusedPane.Rect, focusedPane.Inner)
	}
	boxBelowHeader := func(r layout.Rect) layout.Rect {
		return layout.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	}
	assertBoxFrame("unfocused Spaces panel", boxBelowHeader(g.SidebarRect), pal.OutlineVariant)
	assertBoxFrame("unfocused Files panel", boxBelowHeader(g.DrawerRect), pal.OutlineVariant)
	// Confirm 1-col split gutter between boxed Ship panes is clean space (no redundant third │ line).
	var tabBorders []layout.SplitBorder
	for _, sb := range g.SplitBorders {
		if sb.Source == "" {
			tabBorders = append(tabBorders, sb)
		}
	}
	if len(tabBorders) == 1 {
		sb := tabBorders[0]
		if ch, _ := cellAt(sb.Pos, sb.Area.Y+2); ch != ' ' {
			t.Errorf("expected clean 1-col gutter between boxed split panes, got %q", ch)
		}
	}

	// 2. Focus Spaces/Herd -> Sidebar box lights up with pal.Focus; Ship pane becomes muted.
	st.FocusedDockPane = state.DockSpacesPaneID
	gSpaces := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	assertBoxFrame("focused Spaces/Herd panel", boxBelowHeader(gSpaces.SidebarRect), pal.Focus)
	assertBoxFrame("unfocused Files panel", boxBelowHeader(gSpaces.DrawerRect), pal.OutlineVariant)
	for _, p := range gSpaces.Panes {
		if !state.IsDockPaneID(p.ID) && p.ID == st.CurrentTab().Layout.Focus {
			assertBoxFrame("active Ship pane while Spaces focused", p.Rect, pal.Overlay1)
		}
	}

	// 3. Focus Files/Changes -> Drawer box lights up with pal.Focus; Sidebar becomes muted.
	st.FocusedDockPane = state.DockFilesPaneID
	gFiles := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	assertBoxFrame("focused Files/Changes panel", boxBelowHeader(gFiles.DrawerRect), pal.Focus)
	assertBoxFrame("unfocused Spaces panel", boxBelowHeader(gFiles.SidebarRect), pal.OutlineVariant)

	// 4. Mobile file detail: soft-wrap defaults to ON, Wrap button appears after Edit in MobileActionBarRect,
	//    and mobile Files panel renders borderless (no box corners / border highlight).
	sim.SetSize(46, 30)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if ch, _ := cellAt(gMob.DrawerRect.X, gMob.DrawerRect.Y); ch == '╭' || ch == '┌' {
		t.Errorf("expected borderless mobile Files detail panel (no box corner), got %q", ch)
	}
	var editX, wrapX int
	for _, b := range gMob.MobileActionButtons {
		if b.ID == "mob:drawer_edit" {
			editX = b.Rect.X
		}
		if b.ID == "mob:drawer_wrap" {
			wrapX = b.Rect.X
		}
	}
	if editX == 0 || wrapX == 0 || wrapX <= editX {
		t.Errorf("expected mob:drawer_wrap right after mob:drawer_edit in mobile action bar, got buttons=%+v", gMob.MobileActionButtons)
	}
	// Mobile file detail must NOT duplicate Back/@Ref/Edit/Wrap/Close inside the drawer's top bar.
	for _, dupID := range []string{"back", "ref", "edit", "wrap", "close"} {
		if _, found := findButton(gMob.Drawer, dupID); found {
			t.Errorf("mobile file detail top bar should not duplicate %q button (lives in MobileActionBarRect)", dupID)
		}
	}
	if !gMob.Drawer.HScrollRect.Empty() {
		t.Errorf("expected mobile default soft-wrap ON (no horizontal scrollbar), got %+v", gMob.Drawer.HScrollRect)
	}

	// 5. Stacked top/bottom Ship split panes (SplitHorizontal) sit flush with zero blank gap row
	//    between top pane's ╰───╯ and bottom pane's ╭───╮ (matching FILES/CHANGES and SPACES/HERD).
	stV := state.NewAppState()
	stV.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app"}
	stV.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/app"}
	stV.AddWorkspace("app", "/srv/app", "", "t1")
	if stV.SplitFocusedPane(layout.SplitHorizontal, "t2") == nil {
		t.Fatalf("expected top/bottom split pane")
	}
	sim.SetSize(120, 34)
	gStack := Render(sim, stV, mapVT{}, cfg, pal, km, time.Now())
	var stackPanes []layout.PaneRect
	for _, pr := range gStack.Panes {
		if !state.IsDockPaneID(pr.ID) {
			stackPanes = append(stackPanes, pr)
		}
	}
	if len(stackPanes) != 2 {
		t.Fatalf("expected 2 stacked panes, got %d", len(stackPanes))
	}
	topP, botP := stackPanes[0], stackPanes[1]
	if topP.Rect.Y > botP.Rect.Y {
		topP, botP = botP, topP
	}
	if topP.Rect.Y+topP.Rect.H != botP.Rect.Y {
		t.Fatalf("expected zero blank row gap between stacked panes, top=%+v bot=%+v", topP.Rect, botP.Rect)
	}
	if ch, _ := cellAt(topP.Rect.X, topP.Rect.Y+topP.Rect.H-1); ch != '└' {
		t.Errorf("expected intact top pane bottom-left corner '└', got %q", ch)
	}
	if ch, _ := cellAt(botP.Rect.X, botP.Rect.Y); ch != '┌' {
		t.Errorf("expected intact bottom pane top-left corner '┌', got %q", ch)
	}

	// 6. Round 1 High #2 regression: short terminal where a SplitHorizontal child pane is too small to be boxed
	//    (H < 4) must fall back to hGap=1 so SplitBorder.Pos never lands inside a live PTY row.
	for _, totalH := range []int{8, 9} { // TabBar(1) + StatusBar(1) -> TerminalArea.H == 6 or 7
		sim.SetSize(100, totalH)
		gShort := Render(sim, stV, mapVT{}, cfg, pal, km, time.Now())
		var shortPanes []layout.PaneRect
		for _, pr := range gShort.Panes {
			if !state.IsDockPaneID(pr.ID) {
				shortPanes = append(shortPanes, pr)
			}
		}
		var shortBorders []layout.SplitBorder
		for _, sb := range gShort.SplitBorders {
			if sb.Source == "" {
				shortBorders = append(shortBorders, sb)
			}
		}
		if len(shortPanes) != 2 || len(shortBorders) != 1 {
			t.Fatalf("H=%d: expected 2 panes and 1 split border, got %d / %d", totalH, len(shortPanes), len(shortBorders))
		}
		sb := shortBorders[0]
		for _, p := range shortPanes {
			if sb.Pos >= p.Rect.Y && sb.Pos < p.Rect.Y+p.Rect.H {
				t.Errorf("H=%d: non-boxed split border Pos=%d must not overlap pane rect %+v (inner=%+v)", totalH, sb.Pos, p.Rect, p.Inner)
			}
		}
	}

	// 7. New Workspace folder tree modal renders path input, validation badge, helper chips, tree rows, and action chips on desktop & mobile.
	stNW := state.NewAppState()
	stNW.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/workspace"}
	stNW.AddWorkspace("workspace", "/srv/workspace", "", "t1")
	stNW.Modal = &state.ModalState{
		Kind:          state.ModalNewWorkspace,
		Title:         "New Workspace",
		Query:         "~/workspace/",
		DirBrowsePath: "/home/dev/workspace",
		DirExists:     true,
		DirEntries: []state.DirPickerEntry{
			{Kind: "current", Name: "~/workspace", Path: "/home/dev/workspace"},
			{Kind: "parent", Name: "..", Path: "/home/dev"},
			{Kind: "dir", Name: "ship-herdr", Path: "/home/dev/workspace/ship-herdr", IsGit: true},
			{Kind: "dir", Name: "playground", Path: "/home/dev/workspace/playground", IsLast: true},
		},
	}
	for _, sz := range [][2]int{{120, 34}, {44, 28}} {
		sim.SetSize(sz[0], sz[1])
		gNW := Render(sim, stNW, mapVT{}, cfg, pal, km, time.Now())
		txtNW := screenText(sim)
		for _, want := range []string{"New Workspace", "~/workspace/", "ship-herdr", "playground", "├─", "└─"} {
			if !strings.Contains(txtNW, want) {
				t.Errorf("%dx%d: New Workspace modal missing %q:\n%s", sz[0], sz[1], want, txtNW)
			}
		}
		btnIDs := map[string]bool{}
		for _, b := range gNW.Modal.Buttons {
			btnIDs[b.ID] = true
		}
		for _, wantID := range []string{"nw:up", "nw:home", "nw:hidden", "nw:create", "cancel"} {
			if !btnIDs[wantID] {
				t.Errorf("%dx%d: New Workspace modal missing button %q (got %+v)", sz[0], sz[1], wantID, gNW.Modal.Buttons)
			}
		}
		if len(gNW.Modal.Rows) != 4 {
			t.Errorf("%dx%d: expected 4 clickable folder rows, got %d", sz[0], sz[1], len(gNW.Modal.Rows))
		}
	}

	// 7b. New Workspace modal with synthetic create row renders "+ new" badge, "+ Create ..." row, and excludes create from folder count.
	stNW.Modal = &state.ModalState{
		Kind:          state.ModalNewWorkspace,
		Title:         "New Workspace",
		Query:         "~/workspace/fresh",
		DirBrowsePath: "/home/dev/workspace",
		DirFilter:     "fresh",
		DirExists:     false,
		DirEntries: []state.DirPickerEntry{
			{Kind: "create", Name: "+ Create ~/workspace/fresh", Path: "/home/dev/workspace/fresh"},
		},
	}
	sim.SetSize(120, 34)
	gNWCreate := Render(sim, stNW, mapVT{}, cfg, pal, km, time.Now())
	txtNWCreate := screenText(sim)
	for _, want := range []string{"+ new", "+ Create ~/workspace/fresh", "mkdir -p", "0 folders"} {
		if !strings.Contains(txtNWCreate, want) {
			t.Errorf("New Workspace create-row modal missing %q:\n%s", want, txtNWCreate)
		}
	}
	if len(gNWCreate.Modal.Rows) != 1 {
		t.Errorf("expected 1 clickable row for create entry, got %d", len(gNWCreate.Modal.Rows))
	}
}

func TestZeroDangleActiveBarAndFilesPreviewBreathingGaps(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(140, 36)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"},
		Status: &hc.Status{State: "working", App: "claude"},
	}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.Drawer.Open = true
	st.Drawer.PanelMode = "split"
	st.Drawer.Width = 48
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.Focus = int(DrawerFocusList)
	st.Drawer.RootDir = "/srv/app"
	st.Drawer.TreeEntries = []workspace.TreeEntry{
		{Name: "main.go", RelPath: "main.go", Depth: 0},
		{Name: "go.mod", RelPath: "go.mod", Depth: 0},
	}
	st.Drawer.FileSelected = 0
	st.FocusedDockPane = state.DockFilesPaneID

	// 1. Split FILES pane: zero-dangle cell-background accent bar + vertical/horizontal breathing gaps.
	g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(g.WorkspaceRows) == 0 {
		t.Fatalf("expected visible workspace rows")
	}
	rWS, _, stWS, _ := sim.GetContent(g.WorkspaceRows[0].Rect.X, g.WorkspaceRows[0].Rect.Y)
	_, bgWS, _ := stWS.Decompose()
	if rWS != ' ' || bgWS != pal.Accent {
		t.Errorf("active SPACES row col 0: got rune=%q bg=%v, want ' ' with Accent=%v", rWS, bgWS, pal.Accent)
	}
	if len(g.Drawer.FilesRows) == 0 {
		t.Fatalf("expected visible FILES rows")
	}
	rFile, _, stFile, _ := sim.GetContent(g.Drawer.FilesRows[0].Rect.X, g.Drawer.FilesRows[0].Rect.Y)
	_, bgFile, _ := stFile.Decompose()
	if rFile != ' ' || bgFile != pal.Focus {
		t.Errorf("selected focused FILES row col 0: got rune=%q bg=%v, want ' ' with Focus=%v", rFile, bgFile, pal.Focus)
	}
	btnByID := func(btns []ModalButtonHit, id string) (ModalButtonHit, bool) {
		for _, b := range btns {
			if b.ID == id {
				return b, true
			}
		}
		return ModalButtonHit{}, false
	}
	bMenu, okMenu := btnByID(g.Drawer.Buttons, "menu")
	bClose, okC := btnByID(g.Drawer.Buttons, "close")
	bFilter, okF := btnByID(g.Drawer.Buttons, "filter")
	if !okMenu || !okC || !okF {
		t.Fatalf("missing expected FILES ⋮ menu / bottom collapse / filter buttons: %+v", g.Drawer.Buttons)
	}
	if vGap := bFilter.Rect.Y - bMenu.Rect.Y; vGap != 2 {
		t.Errorf("expected 1-row vertical breathing gap between FILES header (Y=%d) and filter bar (Y=%d), got delta=%d", bMenu.Rect.Y, bFilter.Rect.Y, vGap)
	}
	if bClose.Rect.Y <= bFilter.Rect.Y {
		t.Errorf("expected Right drawer collapse button anchored at bottom-left footer, got close=%+v filter=%+v", bClose.Rect, bFilter.Rect)
	}

	// 2. Desktop File Preview: 1-row breathing gap below action bar, 2-col horizontal gaps between chips,
	//    and zero-dangle accent bar on the active preview cursor line.
	st.Drawer.ShowDetail = true
	st.Drawer.Focus = int(DrawerFocusDetail)
	st.Drawer.Width = 56
	st.Drawer.PreviewCursor = 1
	st.Drawer.Preview = &workspace.FilePreview{
		RelPath:    "main.go",
		SizeBytes:  64,
		TotalLines: 2,
		Lines:      []string{"package main", "func main() {}"},
	}
	gPrev := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gPrev.Drawer.DetailRows) == 0 {
		t.Fatalf("expected visible detail preview rows")
	}
	if vGap := gPrev.Drawer.DetailRows[0].Rect.Y - gPrev.DrawerRect.Y; vGap != 2 {
		t.Errorf("expected 1-row border separator between Row-0 preview action bar and first row (DrawerRect.Y=%d, first row Y=%d)", gPrev.DrawerRect.Y, gPrev.Drawer.DetailRows[0].Rect.Y)
	}
	rCur, _, stCur, _ := sim.GetContent(gPrev.Drawer.DetailRows[0].Rect.X, gPrev.Drawer.DetailRows[0].Rect.Y)
	_, bgCur, _ := stCur.Decompose()
	if rCur != ' ' || bgCur != pal.Focus {
		t.Errorf("focused preview cursor col 0: got rune=%q bg=%v, want ' ' with Focus=%v", rCur, bgCur, pal.Focus)
	}
	bWrap, okW := btnByID(gPrev.Drawer.Buttons, "wrap")
	bEdit, okE := btnByID(gPrev.Drawer.Buttons, "edit")
	bAtRef, okAR := btnByID(gPrev.Drawer.Buttons, "ref")
	bPrevZoom, okPZ := btnByID(gPrev.Drawer.Buttons, "zoom")
	bPrevClose, okPC := btnByID(gPrev.Drawer.Buttons, "close")
	if !okW || !okE || !okAR || !okPZ || !okPC {
		t.Fatalf("missing expected File preview chips: %+v", gPrev.Drawer.Buttons)
	}
	if gap := bPrevClose.Rect.X - (bPrevZoom.Rect.X + bPrevZoom.Rect.W); gap != 1 {
		t.Errorf("expected 1-col gap between Zoom and Close chips, got %d", gap)
	}
	if gap := bPrevZoom.Rect.X - (bWrap.Rect.X + bWrap.Rect.W); gap != 2 {
		t.Errorf("expected 2-col gap between Wrap and Zoom chips, got %d", gap)
	}
	if gap := bWrap.Rect.X - (bEdit.Rect.X + bEdit.Rect.W); gap != 2 {
		t.Errorf("expected 2-col gap between Edit and Wrap chips, got %d", gap)
	}
	if gap := bEdit.Rect.X - (bAtRef.Rect.X + bAtRef.Rect.W); gap != 2 {
		t.Errorf("expected 2-col gap between @Ref and Edit chips, got %d", gap)
	}
}

func TestMachineGroupingSpacesHerdAndTabBarPill(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.SidebarWidth = 32
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/local", Foreground: &hc.Foreground{Name: "claude"}}
	st.AddWorkspace("local-app", "/srv/local", "", "t1")

	// 1. Local-only: TabBar has NO machine pill.
	sim.SetSize(120, 34)
	gLocalOnly := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gLocalOnly.TabMachineRect.Empty() {
		t.Fatalf("expected no TabMachineRect when local-only, got %+v", gLocalOnly.TabMachineRect)
	}

	// 2. Add remote macOS machine with private IPv4 + disconnected VPS machine.
	st.Machines = []hc.MachineView{
		{Name: "macos", Target: "jm@100.64.12.46", State: "connected"},
		{Name: "vps", Target: "root@10.0.0.18", State: "disconnected"},
	}
	st.Terminals["macos/t2"] = &hc.Terminal{Address: "macos/t2", State: "live", Cwd: "/Users/jm/code", Foreground: &hc.Foreground{Name: "gemini"}}
	st.AddWorkspace("mac-app", "/Users/jm/code", "macos", "macos/t2")
	st.SwitchWorkspace(1) // focus macos workspace
	st.SidebarGroupBy = "machine"

	maskedMac, _ := state.MaskIPv4("100.64.12.46")
	maskedVPS, _ := state.MaskIPv4("10.0.0.18")

	// Desktop render: SPACES + HERD machine sections + prominent desktop TabBar pill, zero raw IP leak.
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtDesk := screenText(sim)
	if gDesk.TabMachineRect.Empty() || !gDesk.TabMachineRemote {
		t.Fatalf("expected remote TabMachineRect on desktop, got rect=%+v remote=%v", gDesk.TabMachineRect, gDesk.TabMachineRemote)
	}
	for _, want := range []string{"LOCAL (1)", "macos · " + maskedMac, maskedVPS, "● macos · " + maskedMac} {
		if !strings.Contains(txtDesk, want) {
			t.Errorf("desktop render missing %q:\n%s", want, txtDesk)
		}
	}
	for _, secret := range []string{"100.64.12.46", "10.0.0.18"} {
		if strings.Contains(txtDesk, secret) {
			t.Errorf("raw IPv4 %q leaked onto desktop screen:\n%s", secret, txtDesk)
		}
	}

	// Mobile render (44x28): compact prominent remote pill (`● <hash>.46`) next to Menu + tabs!
	sim.SetSize(44, 28)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtMob := screenText(sim)
	if gMob.TabMachineRect.Empty() || !gMob.TabMachineRemote {
		t.Fatalf("expected remote TabMachineRect on mobile, got rect=%+v remote=%v", gMob.TabMachineRect, gMob.TabMachineRemote)
	}
	if !strings.Contains(txtMob, "● "+maskedMac) {
		t.Errorf("expected compact masked machine pill %q on mobile TabBar:\n%s", "● "+maskedMac, txtMob)
	}

	// Switch back to local workspace on mobile -> shows `local` pill!
	st.SwitchWorkspace(0)
	gMobLocal := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gMobLocal.TabMachineRect.Empty() || gMobLocal.TabMachineRemote || strings.TrimSpace(gMobLocal.TabMachineLabel) != "local" {
		t.Fatalf("expected local TabBar pill on mobile when remote machines exist, got rect=%+v remote=%v label=%q", gMobLocal.TabMachineRect, gMobLocal.TabMachineRemote, gMobLocal.TabMachineLabel)
	}

	// Machines modal masks raw IPv4s too (including Host fallback when Target is empty).
	sim.SetSize(100, 30)
	st.Modal = &state.ModalState{Kind: state.ModalMachines, Title: "Machines"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtModal := screenText(sim)
	if !strings.Contains(txtModal, maskedMac) || strings.Contains(txtModal, "100.64.12.46") {
		t.Errorf("expected Machines modal to mask IPv4 to %q:\n%s", maskedMac, txtModal)
	}

	// Selecting a SPACES machine header must not double-highlight SelectedWorkspace or emit its desktop ⋮ hitbox.
	st.Modal = nil
	st.FocusedDockPane = state.DockSpacesPaneID
	st.NavigateSection = 0
	st.SelectedWorkspace = 0
	st.SelectedSpaceTab = -1
	st.SelectedSpaceHeaderKey = state.SpaceMachineGroupKey("macos")
	sim.SetSize(120, 34)
	gHdrSel := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gHdrSel.WorkspaceMenuRects) != 0 {
		t.Errorf("expected no desktop WorkspaceMenuRects while SPACES machine header is selected, got %+v", gHdrSel.WorkspaceMenuRects)
	}
	if len(gHdrSel.WorkspaceRows) > 0 {
		_, _, stWS, _ := sim.GetContent(gHdrSel.WorkspaceRows[0].Rect.X, gHdrSel.WorkspaceRows[0].Rect.Y)
		_, bgWS, _ := stWS.Decompose()
		if bgWS == pal.Focus {
			t.Errorf("expected workspace row 0 NOT to render Focus bar while machine header is selected")
		}
	}
}

func TestRemoteIPv4MaskedAcrossPaneTitleBarAndChrome(t *testing.T) {
	rawIP := "192.168.1.46"
	maskedIP, ok := state.MaskIPv4(rawIP)
	if !ok || !strings.HasSuffix(maskedIP, ".46") {
		t.Fatalf("MaskIPv4(%q) = (%q, %v)", rawIP, maskedIP, ok)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(180, 34)
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.Machines = []hc.MachineView{
		{Name: rawIP, Target: "jm@" + rawIP, State: "connected"},
	}
	addr1 := rawIP + "/t1"
	addr2 := rawIP + "/t2"
	st.Terminals[addr1] = &hc.Terminal{
		Address: addr1,
		State:   "live",
		Title:   "Deploy " + rawIP,
		Argv:    []string{"claude"},
		Status:  &hc.Status{State: "working", Message: "syncing " + rawIP},
	}
	st.Terminals[addr2] = &hc.Terminal{
		Address: addr2,
		State:   "finished",
		Argv:    []string{"bash"},
	}
	// Simulate an already-persisted remote workspace whose Name is still the raw IP.
	ws, _, _ := st.AddWorkspace(rawIP, "/Users/jm/repo", rawIP, addr1)
	ws.Name = rawIP
	st.SplitFocusedPane(layout.SplitVertical, addr2)

	// 1. Boxed multi-pane title bars, finished pane overlay, TabBar right cwd, and Sidebar.
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtBordered := screenText(sim)
	if strings.Contains(txtBordered, rawIP) {
		t.Errorf("raw IP %q leaked in boxed pane/chrome render:\n%s", rawIP, txtBordered)
	}
	if !strings.Contains(txtBordered, maskedIP+"/t1") {
		t.Errorf("expected masked pane address %q in boxed pane title bar:\n%s", maskedIP+"/t1", txtBordered)
	}
	if !strings.Contains(txtBordered, maskedIP+":/Users/jm/repo") {
		t.Errorf("expected masked TabBar machine:cwd %q:\n%s", maskedIP+":/Users/jm/repo", txtBordered)
	}
	if !strings.Contains(txtBordered, "["+maskedIP+"/t2 finished]") {
		t.Errorf("expected masked finished pane overlay:\n%s", txtBordered)
	}

	// 2. Compact fallback pane header bar (renderPaneHeader when height < box threshold).
	sim.SetSize(180, 6)
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtCompact := screenText(sim)
	if strings.Contains(txtCompact, rawIP) {
		t.Errorf("raw IP %q leaked in compact pane header bar:\n%s", rawIP, txtCompact)
	}
	if !strings.Contains(txtCompact, maskedIP+"/t1") {
		t.Errorf("expected masked pane address %q in compact pane header bar:\n%s", maskedIP+"/t1", txtCompact)
	}

	// 3. Launcher modal title masks remote machine IP.
	sim.SetSize(140, 34)
	st.Modal = &state.ModalState{Kind: state.ModalLauncher, Title: "Launch"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtLaunch := screenText(sim)
	if strings.Contains(txtLaunch, rawIP) {
		t.Errorf("raw IP %q leaked in Launcher modal:\n%s", rawIP, txtLaunch)
	}
	if !strings.Contains(txtLaunch, "@"+maskedIP) {
		t.Errorf("expected masked @%s in Launcher modal title:\n%s", maskedIP, txtLaunch)
	}

	// 4. Agent Board masks terminal address / workspace name / message.
	st.Notifications = []state.Notification{
		{
			ID:            1,
			Summary:       addr1 + ": error",
			WorkspaceName: rawIP,
			Status:        "error",
			Message:       "dial " + rawIP,
			Target:        state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, TerminalAddr: addr1},
			CreatedAt:     time.Now(),
		},
	}
	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtBoard := screenText(sim)
	if strings.Contains(txtBoard, rawIP) {
		t.Errorf("raw IP %q leaked in Agent Board:\n%s", rawIP, txtBoard)
	}

	// 5. Row Actions modal masks Title & Prompt metadata.
	st.Modal = &state.ModalState{
		Kind:          state.ModalRowActions,
		RowActionKind: "agent",
		Title:         "Claude · " + addr1,
		Prompt:        "@" + rawIP,
		TargetAddr:    addr1,
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtRowAct := screenText(sim)
	if strings.Contains(txtRowAct, rawIP) {
		t.Errorf("raw IP %q leaked in Row Actions modal:\n%s", rawIP, txtRowAct)
	}
	if !strings.Contains(txtRowAct, maskedIP+"/t1") {
		t.Errorf("expected masked %q in Row Actions modal:\n%s", maskedIP+"/t1", txtRowAct)
	}

	// 6. Confirm modal masks Title & ConfirmMessage.
	st.Modal = &state.ModalState{
		Kind:           state.ModalConfirm,
		Title:          "Close " + rawIP,
		ConfirmMessage: "Close pane " + addr1 + "?",
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtConfirm := screenText(sim)
	if strings.Contains(txtConfirm, rawIP) {
		t.Errorf("raw IP %q leaked in Confirm modal:\n%s", rawIP, txtConfirm)
	}
	if !strings.Contains(txtConfirm, maskedIP+"/t1") {
		t.Errorf("expected masked %q in Confirm modal:\n%s", maskedIP+"/t1", txtConfirm)
	}

	// 7. Input modal masks Title & Prompt while keeping Query unmasked for editable inputs (e.g. Add Machine).
	typedIP := "10.20.30.40"
	st.Modal = &state.ModalState{
		Kind:   state.ModalInput,
		Title:  "Rename Agent (" + addr1 + ")",
		Prompt: "Target " + rawIP + ":",
		Query:  typedIP,
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtInput := screenText(sim)
	if strings.Contains(txtInput, rawIP) {
		t.Errorf("raw IP %q leaked in Input modal title/prompt:\n%s", rawIP, txtInput)
	}
	if !strings.Contains(txtInput, maskedIP+"/t1") {
		t.Errorf("expected masked %q in Input modal title:\n%s", maskedIP+"/t1", txtInput)
	}
	if !strings.Contains(txtInput, typedIP) {
		t.Errorf("expected editable Query %q to remain unmasked in Input modal:\n%s", typedIP, txtInput)
	}

	// 8. Toast masks raw IPv4s centrally even when SetToast is called with raw error text.
	st.Modal = nil
	st.SetToast("new split failed: dial tcp "+rawIP+":22: timeout", true, 5*time.Second)
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtToast := screenText(sim)
	if strings.Contains(txtToast, rawIP) {
		t.Errorf("raw IP %q leaked in Toast:\n%s", rawIP, txtToast)
	}
	if !strings.Contains(txtToast, maskedIP+":22") {
		t.Errorf("expected masked %q in Toast:\n%s", maskedIP+":22", txtToast)
	}
}

func TestWorktreeModalsAndSidebarBadge(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.SidebarWidth = 34
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/code/app"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/code/.worktrees/app-feat-auth"}
	wsMain, _, _ := st.AddWorkspace("app", "/srv/code/app", "", "t1")
	wsWT, _, _ := st.AddWorkspace("app · feat/auth", "/srv/code/.worktrees/app-feat-auth", "", "t2")
	st.WorkspaceGit = map[string]workspace.GitSummary{
		wsMain.ID: {IsRepo: true, IsWorktree: false, Branch: "main"},
		wsWT.ID:   {IsRepo: true, IsWorktree: true, Branch: "feat/auth", DirtyCount: 2},
	}

	// 1. SPACES sidebar renders subtle ⎇ badge on flat worktree workspace row.
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtSpaces := screenText(sim)
	if !strings.Contains(txtSpaces, "⎇") || !strings.Contains(txtSpaces, "app · feat/auth") {
		t.Errorf("expected SPACES sidebar to show ⎇ badge on linked worktree workspace:\n%s", txtSpaces)
	}

	// 2. ModalWorktrees renders list, status badges, linked ws badge, and masks remote IPv4.
	rawIP := "192.168.1.46"
	maskedIP, _ := state.MaskIPv4(rawIP)
	st.Machines = []hc.MachineView{{Name: rawIP, Target: "jm@" + rawIP, State: "connected"}}
	st.Modal = &state.ModalState{
		Kind:             state.ModalWorktrees,
		WorktreeRepoName: "app",
		WorktreeMainRoot: "/srv/code/app",
		WorktreeMachine:  rawIP,
		Selected:         1,
		Worktrees: []state.WorktreeModalItem{
			{Info: workspace.WorktreeInfo{Path: "/srv/code/app", Branch: "main", Main: true}, WorkspaceIdx: 0, WorkspaceName: "app"},
			{Info: workspace.WorktreeInfo{Path: "/srv/code/.worktrees/app-feat-auth", Branch: "feat/auth", DirtyCount: 2, Ahead: 1}, WorkspaceIdx: 1, WorkspaceName: "app · feat/auth", AgentCount: 1},
		},
	}
	gWT := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtWT := screenText(sim)
	if strings.Contains(txtWT, rawIP) {
		t.Errorf("raw IP %q leaked in ModalWorktrees:\n%s", rawIP, txtWT)
	}
	if !strings.Contains(txtWT, "@"+maskedIP) || !strings.Contains(txtWT, "feat/auth") || !strings.Contains(txtWT, "±2") || !strings.Contains(txtWT, "ws2·1") {
		t.Errorf("ModalWorktrees missing expected details:\n%s", txtWT)
	}
	if len(gWT.Modal.Rows) != 2 {
		t.Errorf("expected 2 clickable rows in ModalWorktrees, got %d", len(gWT.Modal.Rows))
	}

	// 3. ModalNewWorktree toggles Sibling vs Dedicated and displays live path preview + confinement warning.
	st.Modal = &state.ModalState{
		Kind:                 state.ModalNewWorktree,
		WorktreeRepoName:     "app",
		WorktreeRepoRoot:     "/srv/code/app",
		WorktreeMainRoot:     "/srv/code/app",
		WorktreeDataHome:     "/home/user/.local/share",
		WorktreeLayout:       config.WorktreeLayoutSibling,
		WorktreeLayoutSource: "config.toml",
		Query:                "feat/login",
	}
	gNewSib := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtSib := screenText(sim)
	if !strings.Contains(txtSib, "● Sibling") || !strings.Contains(txtSib, "/srv/code/.worktrees/app-feat-login") {
		t.Errorf("expected Sibling active + live sibling path preview:\n%s", txtSib)
	}
	hasSibBtn, hasDedBtn := false, false
	for _, b := range gNewSib.Modal.Buttons {
		if b.ID == "wt:layout_sibling" {
			hasSibBtn = true
		}
		if b.ID == "wt:layout_dedicated" {
			hasDedBtn = true
		}
	}
	if !hasSibBtn || !hasDedBtn {
		t.Errorf("expected clickable sibling & dedicated toggle buttons, got %+v", gNewSib.Modal.Buttons)
	}

	st.Modal.WorktreeLayout = config.WorktreeLayoutDedicated
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtDed := screenText(sim)
	if !strings.Contains(txtDed, "● Dedicated") || !strings.Contains(txtDed, "/home/user/.local/share/ship-herdr/worktrees/app/feat-login") {
		t.Errorf("expected Dedicated active + live XDG path preview:\n%s", txtDed)
	}
}

func TestDialogTitleCenteringDesktopCtrlChipsMobileMarginsAndBorderlessPanes(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.ShipVersion = "0.2.4"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app"}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.Notifications = []state.Notification{
		{ID: 1, Summary: "t1: blocked", Status: "blocked", Target: state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, TerminalAddr: "t1"}, CreatedAt: time.Now()},
	}

	// 1. Desktop Agent Board: centered title, flush 3-row title bar, no left Focus bar, bare-key action chips (no misleading ^No).
	sim.SetSize(120, 34)
	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtDesk := screenText(sim)
	for _, want := range []string{"Agent Board", "Focus", "Reply", "esc Close"} {
		if !strings.Contains(txtDesk, want) {
			t.Errorf("expected desktop Agent Board button %q:\n%s", want, txtDesk)
		}
	}
	if strings.Contains(txtDesk, "✕") {
		t.Errorf("desktop Agent Board should not render header ✕:\n%s", txtDesk)
	}
	box := gDesk.Modal.Box
	_, _, stHdrLeft, _ := sim.GetContent(box.X, box.Y+1)
	_, bgHdrLeft, _ := stHdrLeft.Decompose()
	if bgHdrLeft == pal.Focus {
		t.Errorf("expected no Focus accent bar on dialog title bar")
	}

	// 2. Mobile single-pane: ZERO pane borders (full width, no ╭/╮/╰/╯), with 1-row pane status header at top.
	sim.SetSize(48, 30)
	st.Modal = nil
	st.SidebarVisible = false
	st.MobileInboxOpen = false
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gMob.Panes) != 1 ||
		gMob.Panes[0].Inner.X != gMob.Panes[0].Rect.X ||
		gMob.Panes[0].Inner.W != gMob.Panes[0].Rect.W ||
		gMob.Panes[0].Inner.Y != gMob.Panes[0].Rect.Y+1 ||
		gMob.Panes[0].Inner.H != gMob.Panes[0].Rect.H-1 {
		t.Fatalf("expected mobile single pane borderless with 1-row header, got %+v", gMob.Panes)
	}
	txtMobPane := screenText(sim)
	for _, ch := range []string{"╭", "╮", "╰", "╯", "┌", "┐", "└", "┘"} {
		if strings.Contains(txtMobPane, ch) {
			t.Errorf("expected no pane box border char %q on mobile:\n%s", ch, txtMobPane)
		}
	}

	// 3. Mobile Menu dialog: bottom-anchored above nav bar, 4-cell side margins, 9 consolidated rows + 3-row Close bar (4 chrome + 9 + 3 = 16).
	st.Modal = &state.ModalState{Kind: state.ModalShipMenu, Title: "Ship"}
	gMenu := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtMenu := screenText(sim)
	if gMenu.Modal.Box.X != 4 || gMenu.Modal.Box.W != 40 || gMenu.Modal.Box.H != 16 || gMenu.Modal.Box.Y+gMenu.Modal.Box.H != 27 {
		t.Fatalf("expected bottom-anchored mobile Menu dialog (48x30 -> X=4 Y=11 W=40 H=16), got %+v", gMenu.Modal.Box)
	}
	if strings.Contains(txtMenu, "Claude · Codex · Gemini") {
		t.Errorf("expected mobile Menu dialog rows to omit extra subtitle lines:\n%s", txtMenu)
	}
	if len(gMenu.Modal.Rows) != 9 || gMenu.Modal.Rows[0].Rect.Y != gMenu.Modal.Box.Y+3 {
		t.Errorf("expected 9 rows flush below title bar in mobile Menu dialog, got box=%+v rows=%+v", gMenu.Modal.Box, gMenu.Modal.Rows)
	}

	// 4. Mobile Agent Board: full-bleed on narrow phone, all 4 column tabs + compact actions fit without ^ Ctrl prefixes.
	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}
	gMobBoard := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtMobBoard := screenText(sim)
	if gMobBoard.Modal.Box.X != 0 || gMobBoard.Modal.Box.W != 48 {
		t.Fatalf("expected full-bleed mobile Agent Board on 48-col screen, got %+v", gMobBoard.Modal.Box)
	}
	if strings.Contains(txtMobBoard, "^Go") || strings.Contains(txtMobBoard, "^Reply") || strings.Contains(txtMobBoard, "^No") {
		t.Errorf("expected no desktop ^ Ctrl prefixes on mobile Agent Board:\n%s", txtMobBoard)
	}
	tabHits := 0
	for _, b := range gMobBoard.Modal.Buttons {
		if strings.HasPrefix(b.ID, "board:col:") {
			tabHits++
		}
	}
	if tabHits != 4 {
		t.Errorf("expected all 4 column tabs clickable on 48-col mobile board, got %d (%+v)", tabHits, gMobBoard.Modal.Buttons)
	}

	// 5. Mobile Command Palette: consistent '/' filter icon and vertically centered 3-row items.
	st.Modal = &state.ModalState{
		Kind: state.ModalPalette,
		PaletteItems: []state.PaletteItem{
			{ID: "a1", Category: "Action", Label: "New Tab"},
			{ID: "a2", Category: "Theme", Label: "Tokyo Night"},
		},
	}
	gPal := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtPal := screenText(sim)
	if !strings.Contains(txtPal, " / ") {
		t.Errorf("expected consistent '/' filter icon in Command Palette:\n%s", txtPal)
	}
	if len(gPal.Modal.Rows) != 2 || gPal.Modal.Rows[0].Rect.H != 3 {
		t.Fatalf("expected 3-row vertically centered Command Palette rows on mobile, got %+v", gPal.Modal.Rows)
	}
	palLines := strings.Split(txtPal, "\n")
	// Text must sit on the middle row (Y+1), with top (Y) and bottom (Y+2) blank padding rows.
	r0 := gPal.Modal.Rows[0].Rect
	if !strings.Contains(palLines[r0.Y+1], "New Tab") {
		t.Errorf("expected Command Palette row text centered on middle row Y=%d:\n%s", r0.Y+1, txtPal)
	}
	if strings.Contains(palLines[r0.Y], "New Tab") {
		t.Errorf("expected Command Palette row text NOT top-aligned on row Y=%d:\n%s", r0.Y, txtPal)
	}
}

func TestDialogFooterAlignmentLauncherTasKMobileTabListAndSymmetricDrawers(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/app", Argv: []string{"bash"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/app", Argv: []string{"codex"}}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.AddTab(0, "shell", "t2")
	st.AddTab(0, "codex", "t3")
	ws := st.CurrentWorkspace()
	ws.ActiveTab = 1

	// 1. Desktop Confirm dialog: 1-row title bar, left-aligned vertically centered bottom controls with 1-cell spacing.
	sim.SetSize(120, 36)
	st.Modal = &state.ModalState{Kind: state.ModalConfirm, Title: "Close Tab", ConfirmMessage: "Close this tab?"}
	gConf := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	var cancelBtn, confirmBtn ModalButtonHit
	for _, b := range gConf.Modal.Buttons {
		if b.ID == "cancel" {
			cancelBtn = b
		}
		if b.ID == "confirm" {
			confirmBtn = b
		}
	}
	if cancelBtn.Rect.Empty() || confirmBtn.Rect.Empty() {
		t.Fatalf("expected cancel & confirm buttons, got %+v", gConf.Modal.Buttons)
	}
	if confirmBtn.Rect.X != gConf.Modal.Box.X+2 {
		t.Errorf("expected left-aligned confirm button at inner.X (%d), got X=%d", gConf.Modal.Box.X+2, confirmBtn.Rect.X)
	}
	if wantRight := gConf.Modal.Box.X + gConf.Modal.Box.W - 2; cancelBtn.Rect.X+cancelBtn.Rect.W != wantRight {
		t.Errorf("expected cancel button pinned lower-right at %d, got right=%d (rect=%+v)", wantRight, cancelBtn.Rect.X+cancelBtn.Rect.W, cancelBtn.Rect)
	}
	// Vertically centered: 1 blank row below buttons (box bottom) and 1 blank row above buttons before divider rule.
	if cancelBtn.Rect.Y != gConf.Modal.Box.Y+gConf.Modal.Box.H-2 {
		t.Errorf("expected vertically centered footer buttons 1 row above dialog bottom (%d), got Y=%d", gConf.Modal.Box.Y+gConf.Modal.Box.H-2, cancelBtn.Rect.Y)
	}
	if rRule, _, _, _ := sim.GetContent(cancelBtn.Rect.X, cancelBtn.Rect.Y-2); rRule != '─' {
		t.Errorf("expected horizontal divider 2 rows above footer buttons (leaving 1 blank row above & below), got %q", rRule)
	}

	// 2. Desktop Launcher modal: shows unified key-prefix chips (^t Tab, ^v Split V, ^s Split H, ^k Task).
	st.Modal = &state.ModalState{
		Kind:          state.ModalLauncher,
		LauncherItems: st.BuildLauncherItems(nil, ""),
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtLaunch := screenText(sim)
	for _, want := range []string{"^t Tab", "^v Split V", "^s Split H", "^k Task", "^l Model", "^a +Squad"} {
		if !strings.Contains(txtLaunch, want) {
			t.Errorf("expected desktop Launcher chip %q:\n%s", want, txtLaunch)
		}
	}
	// 2b. Launcher LauncherModel inline picker + Squad Tray rendering.
	st.Modal.Selected = 1 // Claude Code
	st.Modal.LauncherMode = state.LauncherModel
	st.Modal.Extra = "Claude Code"
	st.Modal.ModelInput = "opus"
	gModPick := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtModPick := screenText(sim)
	for _, want := range []string{"Model (Claude Code)", "default", "opus", "sonnet", "haiku", "↵ Apply", "esc Back"} {
		if !strings.Contains(txtModPick, want) {
			t.Errorf("expected Launcher ModelMode element %q:\n%s", want, txtModPick)
		}
	}
	modPickBtns := make(map[string]bool)
	for _, b := range gModPick.Modal.Buttons {
		modPickBtns[b.ID] = true
	}
	for _, want := range []string{"model:default", "model:preset:0", "model:apply", "model:cancel"} {
		if !modPickBtns[want] {
			t.Errorf("expected Launcher ModelMode button %q in %+v", want, gModPick.Modal.Buttons)
		}
	}
	st.Modal.LauncherMode = state.LauncherFilter
	st.Modal.LauncherModels = map[string]string{"claude": "opus"}
	st.Modal.SquadPanes = []state.SquadPaneSpec{
		{Item: state.LauncherItem{Kind: "agent", Name: "Antigravity"}, Model: "pro"},
		{Item: state.LauncherItem{Kind: "agent", Name: "Claude Code"}, Model: "opus"},
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtSquad := screenText(sim)
	for _, want := range []string{"[opus]", "Squad: 1:Antigravity(pro) · 2:Claude Code(opus)", "↵ Launch", "^x Pop", "^w Save"} {
		if !strings.Contains(txtSquad, want) {
			t.Errorf("expected Launcher Squad Tray element %q:\n%s", want, txtSquad)
		}
	}

	// 3. Mobile single-tab Ship bar [«] [‹] [Active Tab ▾] [›] [+] [»] + ModalTabList (no top-left ≡ hamburger).
	st.Modal = nil
	sim.SetSize(48, 30)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gMob.TabHits) != 1 || gMob.TabHits[0].TabIdx != 1 {
		t.Fatalf("expected mobile Ship bar to show only single active tab (idx=1), got %+v", gMob.TabHits)
	}
	if !gMob.StatusModeRect.Empty() || gMob.TabLeftDrawerRect.Empty() || gMob.TabPrevRect.Empty() || gMob.TabNextRect.Empty() || gMob.NewTabRect.Empty() || gMob.TabRightDrawerRect.Empty() {
		t.Fatalf("expected mobile top bar controls [«][‹][tab][›][+][»] without ≡, got menu=%+v left=%+v prev=%+v next=%+v new=%+v right=%+v",
			gMob.StatusModeRect, gMob.TabLeftDrawerRect, gMob.TabPrevRect, gMob.TabNextRect, gMob.NewTabRect, gMob.TabRightDrawerRect)
	}
	st.Modal = &state.ModalState{Kind: state.ModalTabList, Title: "Tabs", Selected: 1}
	gTabs := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gTabs.Modal.Rows) != 3 {
		t.Fatalf("expected ModalTabList to display all 3 workspace tabs in order, got %d rows", len(gTabs.Modal.Rows))
	}
	txtTabs := screenText(sim)
	for _, want := range []string{"1:", "2:", "3:", "current"} {
		if !strings.Contains(txtTabs, want) {
			t.Errorf("ModalTabList missing %q:\n%s", want, txtTabs)
		}
	}

	// 4. Symmetric Left & Right drawer ⋮ overflow menu items.
	leftItems := BuildRowActionItems(&state.ModalState{RowActionKind: "left_drawer", Extra: "mode=tabbed"})
	rightItems := BuildRowActionItems(&state.ModalState{RowActionKind: "right_drawer", Extra: "mode=tabbed,hidden=on"})
	if len(leftItems) < 4 || leftItems[0].ID != "left:new_ws" || leftItems[1].ID != "left:toggle_mode" {
		t.Errorf("unexpected left_drawer overflow items: %+v", leftItems)
	}
	if len(rightItems) < 3 || rightItems[0].ID != "right:toggle_mode" || rightItems[1].ID != "right:refresh" {
		t.Errorf("unexpected right_drawer overflow items: %+v", rightItems)
	}
}

func TestRound1ReviewRegressions(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/app", Argv: []string{"claude"},
		Status: &hc.Status{State: "blocked", App: "claude", Message: "Allow?"},
	}
	st.AddWorkspace("app", "/srv/app", "", "t1")
	st.Notifications = []state.Notification{
		{ID: 1, Summary: "t1: blocked", Status: "blocked", Target: state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, TerminalAddr: "t1"}, CreatedAt: time.Now()},
	}

	// 1. Finding #3: Desktop ^ Ctrl chips have zero duplicate/unwired ^ labels across modals.
	sim.SetSize(120, 34)
	st.Modal = &state.ModalState{Kind: state.ModalConfirm, Title: "Confirm", ConfirmMessage: "Proceed?"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if txt := screenText(sim); strings.Contains(txt, "^Cancel") || strings.Contains(txt, "^Confirm") {
		t.Errorf("ModalConfirm must not render unwired duplicate ^C chips:\n%s", txt)
	}

	st.Modal = &state.ModalState{Kind: state.ModalInput, Title: "Rename", Prompt: "Name:"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if txt := screenText(sim); strings.Contains(txt, "^OK") || strings.Contains(txt, "^Cancel") {
		t.Errorf("ModalInput must not render unwired ^OK/^Cancel chips:\n%s", txt)
	}

	st.Modal = &state.ModalState{Kind: state.ModalNewWorktree, Title: "New Worktree", WorktreeRepoRoot: "/srv/app", WorktreeMainRoot: "/srv/app", WorktreeRepoName: "app"}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if txt := screenText(sim); strings.Contains(txt, "^Create") || strings.Contains(txt, "^Cancel") {
		t.Errorf("ModalNewWorktree must not render unwired duplicate ^C chips:\n%s", txt)
	}

	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if txt := screenText(sim); strings.Contains(txt, "^No") {
		t.Errorf("ModalBoard must not render misleading ^No chip (Ctrl+N moves down):\n%s", txt)
	}

	st.Modal = &state.ModalState{Kind: state.ModalHelp}
	gHelp := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if txt := screenText(sim); strings.Contains(txt, "^Rebind") {
		t.Errorf("ModalHelp must not render duplicate ^Rebind (^R resets):\n%s", txt)
	}
	if gHelp.Modal.ListH <= 0 {
		t.Errorf("expected ModalHelp to populate ModalGeometry.ListH, got %d", gHelp.Modal.ListH)
	}

	// 2. Finding #5: ModalRowActions and ModalShipMenu honor m.Scroll on short screens (inner.H=3 < item count).
	sim.SetSize(46, 7)
	st.Modal = &state.ModalState{Kind: state.ModalRowActions, Title: "Actions", RowActionKind: "agent", Selected: 5, Scroll: 3}
	gRow := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gRow.Modal.Rows) == 0 || gRow.Modal.Rows[0].Index == 0 {
		t.Errorf("expected ModalRowActions to respect scroll on short screen, got rows=%+v", gRow.Modal.Rows)
	}
	st.Modal = &state.ModalState{Kind: state.ModalShipMenu, Title: "Ship", Selected: 3, Scroll: 1}
	gShip := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gShip.Modal.Rows) == 0 || gShip.Modal.Rows[0].Index == 0 {
		t.Errorf("expected ModalShipMenu to respect scroll on short screen, got rows=%+v", gShip.Modal.Rows)
	}

	// 3. Finding #6: Wide side-by-side Split Right Drawer shows ⋮ menu; vertical monitor shows ▴/▾ and stable collapse X.
	st.Modal = nil
	st.SidebarVisible = true
	st.Drawer.Open = true
	st.Drawer.PanelMode = "split"
	st.Drawer.ShowDetail = true
	st.Drawer.Width = 84
	st.Drawer.Tab = int(DrawerTabFiles)
	st.Drawer.TreeEntries = []workspace.TreeEntry{{Name: "main.go", RelPath: "main.go"}}
	sim.SetSize(140, 36)
	gWide := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	hasMenu := false
	for _, b := range gWide.Drawer.Buttons {
		if b.ID == "menu" {
			hasMenu = true
		}
	}
	if !hasMenu {
		t.Errorf("expected wide side-by-side Split Right Drawer to include ⋮ menu button, got %+v", gWide.Drawer.Buttons)
	}

	// Vertical monitor (96x110): Top sidebar shows ▴, Bottom drawer shows ▾, and collapse X stays stable across Tab switches.
	st.Drawer.ShowDetail = false
	sim.SetSize(96, 110)
	st.Drawer.Tab = int(DrawerTabFiles)
	gVertF := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	vertTxt := screenText(sim)
	if !strings.Contains(vertTxt, "▴") || !strings.Contains(vertTxt, "▾") {
		t.Errorf("expected vertical-monitor ▴/▾ collapse glyphs in Top/Bottom drawers")
	}
	var closeXF, closeXC int
	for _, b := range gVertF.Drawer.Buttons {
		if b.ID == "close" {
			closeXF = b.Rect.X
		}
	}
	st.Drawer.Tab = int(DrawerTabChanges)
	gVertC := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	for _, b := range gVertC.Drawer.Buttons {
		if b.ID == "close" {
			closeXC = b.Rect.X
		}
	}
	if closeXF == 0 || closeXF != closeXC {
		t.Errorf("expected stable vertical-monitor drawer collapse X across FILES (%d) and CHANGES (%d)", closeXF, closeXC)
	}

	// 4. Finding #7: Mobile active tab pill with long name + live status dot keeps BOTH dot and trailing ▾ intact.
	st.Drawer.Open = false
	st.SidebarVisible = false
	st.CurrentWorkspace().Tabs[0].Name = "extremely-long-tab-name-that-would-overflow"
	st.CurrentWorkspace().Tabs[0].CustomName = true
	sim.SetSize(44, 28)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gMob.TabHits) != 1 {
		t.Fatalf("expected 1 mobile active tab hit, got %+v", gMob.TabHits)
	}
	hit := gMob.TabHits[0].Rect
	rDrop, _, _, _ := sim.GetContent(hit.X+hit.W-2, hit.Y)
	if rDrop != '▾' {
		t.Errorf("expected trailing '▾' dropdown glyph at mobile active tab right edge (%d,%d), got %q", hit.X+hit.W-2, hit.Y, rDrop)
	}
	tabRow := strings.Split(screenText(sim), "\n")[hit.Y]
	if !strings.Contains(tabRow, "!") && !strings.Contains(tabRow, "●") {
		t.Errorf("expected blocked status indicator alongside ▾ on mobile active tab row:\n%s", tabRow)
	}
}

func TestAlwaysVisibleCenteredPaneTitleAndPaneListModal(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = false
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live",
		Labels: map[string]string{"ship.name": "ship-herdr"},
		Status: &hc.Status{State: "working", App: "agy", Message: "Building UI"},
	}
	_, _, p1 := st.AddWorkspace("repo", "/tmp/repo", "", "t1")

	// 1. Desktop single-pane: [stat icon][agent icon] left-aligned, centered title + ▾, pane ID right-aligned, no status text.
	//    Active desktop tab pill hosts the '▾' dropdown arrow at its right edge (TabMenuRect).
	//    Row 0 is the desktop breathing strip; Row 1 holds TabBar + tabbed sidebars (flush with box edges);
	//    Row 2 holds ┌───┐ box tops for panes and tabbed sidebars; split sidebars keep SPACES/FILES inside their Row-1 ┌───┐ box.
	sim.SetSize(100, 28)
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDesk.TabBarRect.Y != 1 {
		t.Errorf("expected desktop TabBar at Y=1 below Row-0 breathing strip, got Y=%d", gDesk.TabBarRect.Y)
	}
	st.SidebarVisible = true
	st.SidebarPanelMode = "tabbed"
	gDeskTabbed := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDeskTabbed.TabBarRect.Y != 1 || gDeskTabbed.SidebarTabSpacesRect.Y != 1 {
		t.Errorf("expected desktop TabBar (Y=%d) and tabbed sidebar tabs (Y=%d) aligned on Row 1", gDeskTabbed.TabBarRect.Y, gDeskTabbed.SidebarTabSpacesRect.Y)
	}
	if gDeskTabbed.SidebarTabSpacesRect.X != gDeskTabbed.SidebarRect.X+1 {
		t.Errorf("expected tabbed SPACES inset 1-col inside sidebar left edge (%d), got X=%d", gDeskTabbed.SidebarRect.X+1, gDeskTabbed.SidebarTabSpacesRect.X)
	}
	if gDeskTabbed.SidebarMenuRect.X+gDeskTabbed.SidebarMenuRect.W != gDeskTabbed.SidebarRect.X+gDeskTabbed.SidebarRect.W-1 {
		t.Errorf("expected tabbed ⋮ inset 1-col inside sidebar right edge (%d), got rect=%+v", gDeskTabbed.SidebarRect.X+gDeskTabbed.SidebarRect.W-1, gDeskTabbed.SidebarMenuRect)
	}
	if rBox, _, _, _ := sim.GetContent(gDeskTabbed.SidebarRect.X, 2); rBox != '┌' {
		t.Errorf("expected tabbed left sidebar box top-left '┌' on Row 2 aligned with panes, got %q", rBox)
	}
	if rPane, _, _, _ := sim.GetContent(gDeskTabbed.MainRect.X, 2); rPane != '┌' {
		t.Errorf("expected center pane box top-left '┌' on Row 2, got %q", rPane)
	}
	// Split sidebar (Option A): unboxed 1-col border-aligned SPACES ... [⋮] strip on Row 1 aligned with Ship tabs,
	// SPACES ┌───┐ box on Row 2 aligned with Ship pane, and unboxed HERD strip above HERD ┌───┐ box.
	st.SidebarPanelMode = "split"
	gDeskSplit := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDeskSplit.SidebarWSRect.Y != 1 || gDeskSplit.SidebarMenuRect.Y != 1 {
		t.Errorf("expected split SPACES (Y=%d) and ⋮ (Y=%d) unboxed on Row 1 aligned with TabBar", gDeskSplit.SidebarWSRect.Y, gDeskSplit.SidebarMenuRect.Y)
	}
	if rSplitPad, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X, 1); rSplitPad != ' ' {
		t.Errorf("expected 1-col blank pad before split SPACES on Row 1, got %q", rSplitPad)
	}
	if rSplitTitle, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X+1, 1); rSplitTitle != 'S' {
		t.Errorf("expected split SPACES title aligned 1-col inside left border on Row 1, got %q", rSplitTitle)
	}
	if rSplitBox, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X, 2); rSplitBox != '┌' {
		t.Errorf("expected split SPACES box top-left '┌' on Row 2 aligned with Ship pane, got %q", rSplitBox)
	}
	if rHerdPad, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X, gDeskSplit.SidebarDividerRect.Y); rHerdPad != ' ' {
		t.Errorf("expected 1-col blank pad before split HERD on divider row Y=%d, got %q", gDeskSplit.SidebarDividerRect.Y, rHerdPad)
	}
	if rHerdHdr, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X+1, gDeskSplit.SidebarDividerRect.Y); rHerdHdr != 'H' {
		t.Errorf("expected unboxed HERD title aligned 1-col inside left border on divider row Y=%d, got %q", gDeskSplit.SidebarDividerRect.Y, rHerdHdr)
	}
	if rHerdBox, _, _, _ := sim.GetContent(gDeskSplit.SidebarRect.X, gDeskSplit.SidebarAgentBoxRect.Y); rHerdBox != '┌' || gDeskSplit.SidebarAgentBoxRect.Y != gDeskSplit.SidebarDividerRect.Y+1 {
		t.Errorf("expected HERD box top-left '┌' directly below HERD strip (divY=%d boxY=%d ch=%q)", gDeskSplit.SidebarDividerRect.Y, gDeskSplit.SidebarAgentBoxRect.Y, rHerdBox)
	}
	st.SidebarVisible = false
	gDesk = Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDesk.TabMenuRect.Empty() || len(gDesk.TabHits) != 1 || !gDesk.TabHits[0].Rect.Contains(gDesk.TabMenuRect.X, gDesk.TabMenuRect.Y) {
		t.Fatalf("expected active desktop tab pill to host TabMenuRect '▾', got tabs=%+v menu=%+v", gDesk.TabHits, gDesk.TabMenuRect)
	}
	rTabDrop, _, _, _ := sim.GetContent(gDesk.TabMenuRect.X+gDesk.TabMenuRect.W-2, gDesk.TabMenuRect.Y)
	if rTabDrop != '▾' {
		t.Errorf("expected '▾' at active desktop tab TabMenuRect, got %q", rTabDrop)
	}
	if len(gDesk.PaneHeaderHits) != 1 || gDesk.PaneHeaderHits[0].PaneID != p1.ID {
		t.Fatalf("expected 1 PaneHeaderHit for focused desktop pane, got %+v", gDesk.PaneHeaderHits)
	}
	rPaneDrop, _, _, _ := sim.GetContent(gDesk.PaneHeaderHits[0].ArrowX, gDesk.PaneHeaderHits[0].Rect.Y)
	if rPaneDrop != '▾' {
		t.Errorf("expected '▾' at focused pane ArrowX=%d, got %q", gDesk.PaneHeaderHits[0].ArrowX, rPaneDrop)
	}
	topLine := strings.Split(screenText(sim), "\n")[gDesk.Panes[0].Rect.Y]
	idxTitle := strings.Index(topLine, "ship-herdr")
	if idxTitle < 0 {
		t.Fatalf("expected single-pane desktop top border to show pane title:\n%s", topLine)
	}
	if !strings.Contains(topLine, "t1") || !strings.Contains(topLine, "▾") {
		t.Errorf("expected desktop single-pane top border to show pane ID and ▾ hint:\n%s", topLine)
	}
	if strings.Contains(topLine, "working") {
		t.Errorf("expected status text removed from pane title bar:\n%s", topLine)
	}
	// Verify title is roughly centered and pane ID is to its right.
	if idxTitle < 20 || strings.Index(topLine, "t1") <= idxTitle {
		t.Errorf("expected desktop single-pane title centered and pane ID right-aligned, got titleCol=%d in:\n%s", idxTitle, topLine)
	}

	// 2. Mobile single-pane: always shows 1-row pane header bar with left icons, centered title, pane ID right, no status text.
	sim.SetSize(44, 26)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gMob.PaneHeaderHits) != 1 || gMob.PaneHeaderHits[0].PaneID != p1.ID {
		t.Fatalf("expected 1 PaneHeaderHit for mobile single pane, got %+v", gMob.PaneHeaderHits)
	}
	mobHeader := strings.Split(screenText(sim), "\n")[gMob.Panes[0].Rect.Y]
	if !strings.Contains(mobHeader, "ship-herdr") || !strings.Contains(mobHeader, "t1") {
		t.Errorf("expected mobile single-pane header to show title and pane ID:\n%s", mobHeader)
	}
	if strings.Contains(mobHeader, "working") {
		t.Errorf("expected status text removed from mobile pane header:\n%s", mobHeader)
	}

	// 3. Focused-only '▾' in split panes + ModalPaneList displays all panes with desktop Ctrl chips.
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live",
		Labels: map[string]string{"ship.name": "agy-review"},
		Status: &hc.Status{State: "idle", App: "agy"},
	}
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	sim.SetSize(120, 32)
	gSplit := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if len(gSplit.PaneHeaderHits) != 1 || gSplit.PaneHeaderHits[0].PaneID != p2.ID {
		t.Fatalf("expected PaneHeaderHits ONLY for focused split pane p2 (%v), got %+v", p2.ID, gSplit.PaneHeaderHits)
	}
	splitTopLine := strings.Split(screenText(sim), "\n")[gSplit.Panes[0].Rect.Y]
	if strings.Count(splitTopLine, "▾") != 1 {
		t.Errorf("expected exactly 1 '▾' arrow (on focused pane only) across split panes:\n%s", splitTopLine)
	}
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 1}
	gPanes := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtPanes := screenText(sim)
	if len(gPanes.Modal.Rows) != 2 {
		t.Fatalf("expected ModalPaneList to render 2 pane rows, got %d", len(gPanes.Modal.Rows))
	}
	for _, want := range []string{"ship-herdr", "agy-review", "↵ Focus", "v V-Split", "- H-Split", "z Zoom", "! Break", "r Rename", "d Close Pane"} {
		if !strings.Contains(txtPanes, want) {
			t.Errorf("ModalPaneList missing %q:\n%s", want, txtPanes)
		}
	}
	// Verify pane:close is NEVER dropped on tablet (66w -> inner.W=54) or ultra-narrow phone (36w -> inner.W=24).
	for _, w := range []int{66, 70, 36} {
		sim.SetSize(w, 26)
		gW := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		hasClose := false
		for _, b := range gW.Modal.Buttons {
			if b.ID == "pane:close" {
				hasClose = true
				break
			}
		}
		if !hasClose {
			t.Errorf("expected ModalPaneList at width=%d to render pane:close button, got %+v", w, gW.Modal.Buttons)
		}
	}
	sim.SetSize(120, 32)

	// 4. ModalTabList includes Rename on both desktop (^Rename + ^Close Tab) and mobile (Switch/New/Rename/Close).
	//    When anchored on desktop, it pops open directly beneath the anchor row near AnchorX.
	st.Modal = &state.ModalState{
		Kind: state.ModalTabList, Title: "Tabs", Selected: 0,
		HasAnchor: true, AnchorX: 25, AnchorY: 0,
	}
	gTabsDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gTabsDesk.Modal.Box.Y != 1 || gTabsDesk.Modal.Box.X > 25 || gTabsDesk.Modal.Box.X+gTabsDesk.Modal.Box.W < 25 {
		t.Errorf("expected desktop anchored ModalTabList directly beneath Y=0 spanning AnchorX=25, got %+v", gTabsDesk.Modal.Box)
	}
	txtTabsDesk := screenText(sim)
	for _, want := range []string{"↵ Switch", "n New Tab", "r Rename", "d Close Tab"} {
		if !strings.Contains(txtTabsDesk, want) {
			t.Errorf("desktop ModalTabList missing %q:\n%s", want, txtTabsDesk)
		}
	}
	// Bottom-anchored pane menu flips above AnchorY instead of clipping off the bottom edge.
	st.Modal = &state.ModalState{
		Kind: state.ModalPaneList, Title: "Panes", Selected: 0,
		HasAnchor: true, AnchorX: 90, AnchorY: 29,
	}
	gPaneFlip := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gPaneFlip.Modal.Box.Y+gPaneFlip.Modal.Box.H > 29 {
		t.Errorf("expected bottom-anchored desktop ModalPaneList to flip above Y=29, got %+v", gPaneFlip.Modal.Box)
	}
	// Anchored SPACES/HERD & FILES/CHANGES ⋮ menus open directly beneath their ⋮ anchor on desktop.
	st.Modal = &state.ModalState{
		Kind: state.ModalRowActions, Title: "Spaces & Herd", RowActionKind: "left_drawer",
		HasAnchor: true, AnchorX: 28, AnchorY: 1,
	}
	gLeftMenu := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gLeftMenu.Modal.Box.Y != 2 || gLeftMenu.Modal.Box.X > 28 || gLeftMenu.Modal.Box.X+gLeftMenu.Modal.Box.W < 28 {
		t.Errorf("expected desktop anchored left_drawer menu directly beneath (28,1), got %+v", gLeftMenu.Modal.Box)
	}
	st.Modal = &state.ModalState{Kind: state.ModalTabList, Title: "Tabs", Selected: 0}
	sim.SetSize(44, 26)
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtTabsMob := screenText(sim)
	for _, want := range []string{"Switch", "New", "Rename", "Close"} {
		if !strings.Contains(txtTabsMob, want) {
			t.Errorf("mobile ModalTabList missing %q:\n%s", want, txtTabsMob)
		}
	}
}

func TestBrokenTemplatesAndCoreHealthModalRender(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	st := state.NewAppState()
	st.AddWorkspace("repo", "/tmp/repo", "", "t1")
	st.Templates = []hc.TemplateInfo{
		{Name: "reviewer", Description: "Code reviewer", Command: "claude"},
		{Name: "broken", Error: "invalid YAML frontmatter"},
	}

	// 1. ModalLauncher marks broken template with error badge & description.
	st.Modal = &state.ModalState{
		Kind:          state.ModalLauncher,
		Title:         "Launch",
		LauncherItems: st.BuildLauncherItems(map[string]bool{"claude": true}, "broken"),
	}
	Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtLauncher := screenText(sim)
	if !strings.Contains(txtLauncher, "broken") || !strings.Contains(txtLauncher, "error") {
		t.Fatalf("expected ModalLauncher to show broken template error badge:\n%s", txtLauncher)
	}

	// 3. ModalCoreHealth displays version, draining holder, and linger warning + copy button.
	lingerOff := false
	user := "alice"
	inst := "mise"
	st.Modal = &state.ModalState{
		Kind:  state.ModalCoreHealth,
		Title: "herdr-core Health",
		CoreStatus: &hc.ServerStatusResult{
			Core:                    hc.CoreInfo{ID: "c1", Name: "omarchy"},
			Version:                 "0.9.2",
			PID:                     1234,
			UptimeMs:                3660000,
			InstalledBy:             &inst,
			KeepsRunningAfterLogout: &lingerOff,
			LogoutLingerUser:        &user,
			Live:                    5,
			Finished:                2,
			Holders: []hc.HolderInfo{
				{PID: 1235, Instance: "cur", Current: true, Terminals: 4},
				{PID: 999, Instance: "old", Current: false, Terminals: 1},
			},
		},
	}
	gHealth := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtHealth := screenText(sim)
	for _, want := range []string{"herdr-core Health", "0.9.2", "mise", "stops at logout", "sudo loginctl enable-linger -- 'alice'", "draining"} {
		if !strings.Contains(txtHealth, want) {
			t.Errorf("ModalCoreHealth missing %q:\n%s", want, txtHealth)
		}
	}
	hasCopy := false
	for _, b := range gHealth.Modal.Buttons {
		if b.ID == "core:copy_linger" {
			hasCopy = true
		}
	}
	if !hasCopy {
		t.Errorf("expected core:copy_linger button when linger is disabled, got %+v", gHealth.Modal.Buttons)
	}
}

func TestBoardViewDesktopAndNarrowRender(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	st := state.NewAppState()
	st.AddWorkspace("ship", "/tmp/ship", "", "t1")
	st.AddTab(0, "worker", "t2")
	st.AddTab(0, "done", "t3")
	st.AddTab(0, "settled", "t4")
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{State: "blocked", App: "claude", Message: "Allow edit?"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Status: &hc.Status{State: "working", App: "codex"}}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Status: &hc.Status{State: "done", App: "agy"}}
	st.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Status: &hc.Status{State: "done", App: "claude"}, Labels: map[string]string{"ship.settled": "1"}}

	now := time.Unix(1800000000, 0)
	st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}

	// Wide desktop: 4 side-by-side columns with 1-4 mnemonics + explicit key action bar.
	sim.SetSize(124, 32)
	gWide := Render(sim, st, mapVT{}, cfg, pal, km, now)
	txtWide := screenText(sim)
	for _, want := range []string{"Agent Board", "1 ● Needs You (1)", "Working (1)", "3 ✓ Done (1)", "4 ○ Idle (0)", "S Shelved 1", "a All", "↵ Focus", "y Yes", "n No", "r Reply", "c Interrupt", "esc Close", "Allow edit?"} {
		if !strings.Contains(txtWide, want) {
			t.Errorf("wide Board View missing %q:\n%s", want, txtWide)
		}
	}
	if len(gWide.Modal.Rows) != 3 {
		t.Errorf("expected 3 visible card hits on wide board, got %d", len(gWide.Modal.Rows))
	}

	// Narrow / mobile viewport (60 cols): equal-width 4-segment tab bar (NEEDS/WORK/DONE/IDLE) + borderless cards (no nested ┌ frame).
	sim.SetSize(60, 24)
	gNarrow := Render(sim, st, mapVT{}, cfg, pal, km, now)
	txtNarrow := screenText(sim)
	for _, want := range []string{"NEEDS •1", "WORK 1", "DONE 1", "IDLE 0", "Needs You (1)", "Allow edit?"} {
		if !strings.Contains(txtNarrow, want) {
			t.Errorf("narrow Board View missing %q:\n%s", want, txtNarrow)
		}
	}
	for _, ch := range []string{"┌", "┐", "└", "┘"} {
		if strings.Contains(txtNarrow, ch) {
			t.Errorf("mobile Board View must not draw nested square frame char %q:\n%s", ch, txtNarrow)
		}
	}
	if len(gNarrow.Modal.Rows) != 1 {
		t.Errorf("expected 1 active-column card hit on narrow board, got %d", len(gNarrow.Modal.Rows))
	}

	// Phone viewport (38 cols): all 4 equal-width segmented tabs + full "Shelved 1" + Go/Yes/No/Reply action chips fit without clipping.
	sim.SetSize(38, 22)
	gPhone := Render(sim, st, mapVT{}, cfg, pal, km, now)
	txtPhone := screenText(sim)
	for _, want := range []string{"Needs You (1)", "Shelved 1"} {
		if !strings.Contains(txtPhone, want) {
			t.Errorf("phone Board View missing %q:\n%s", want, txtPhone)
		}
	}
	phoneBtns := make(map[string]bool)
	for _, b := range gPhone.Modal.Buttons {
		phoneBtns[b.ID] = true
	}
	for _, want := range []string{"board:col:0", "board:col:1", "board:col:2", "board:col:3", "board:focus", "board:yes", "board:no", "board:reply", "close"} {
		if !phoneBtns[want] {
			t.Errorf("phone (38-col) Board View missing button %q in %+v", want, gPhone.Modal.Buttons)
		}
	}
	// Phone viewport (38 cols) on Done column: shows full "Snooze" and "Shelved 1".
	st.Modal.BoardCol = 2
	Render(sim, st, mapVT{}, cfg, pal, km, now)
	txtPhoneDone := screenText(sim)
	for _, want := range []string{"Shelved 1", "Settle", "Snooze"} {
		if !strings.Contains(txtPhoneDone, want) {
			t.Errorf("phone (38-col) Done Board View missing %q:\n%s", want, txtPhoneDone)
		}
	}

	// Ultra-narrow phone viewport (32 cols) on Done column: shows "Shelved 1", "Zzz" fallback, and reserved action-bar close button.
	sim.SetSize(32, 22)
	gTiny := Render(sim, st, mapVT{}, cfg, pal, km, now)
	txtTiny := screenText(sim)
	for _, want := range []string{"Shelved 1", "Zzz"} {
		if !strings.Contains(txtTiny, want) {
			t.Errorf("tiny phone (32-col) Done Board View missing %q:\n%s", want, txtTiny)
		}
	}
	actionBarY := gTiny.Modal.Box.Y + gTiny.Modal.Box.H - 2
	foundBarClose := false
	foundSnooze := false
	for _, b := range gTiny.Modal.Buttons {
		if b.ID == "close" && b.Rect.Y == actionBarY {
			foundBarClose = true
		}
		if b.ID == "board:snooze" && b.Rect.Y == actionBarY {
			foundSnooze = true
		}
	}
	if !foundBarClose || !foundSnooze {
		t.Errorf("tiny phone (32-col) Done Board View missing action-bar buttons close=%v snooze=%v (y=%d) in %+v",
			foundBarClose, foundSnooze, actionBarY, gTiny.Modal.Buttons)
	}
}

func TestGlanceableMultiAgentPanesTimersModelsAndDimming(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	cfg := config.Default()
	cfg.AnimateSpinner = true
	cfg.DimInactivePanes = true
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	now := time.Unix(1700000042, 0)
	workStartMs := uint64(now.Add(-42 * time.Second).UnixMilli())

	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address:  "t1",
		State:    "live",
		Status:   &hc.Status{State: "working", App: "claude"},
		StatusMs: &workStartMs,
		Argv:     []string{"claude", "--model", "opus"},
		Labels:   map[string]string{"ship.name": "Claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Status:  &hc.Status{State: "idle", App: "codex"},
		Argv:    []string{"codex", "--model", "gpt-5.4"},
		Labels:  map[string]string{"ship.name": "Codex"},
	}
	_, tab, p1 := st.AddWorkspace("repo", "/tmp/repo", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	tab.Layout.SetFocus(p1.ID)

	vt1 := vt.NewPaneVT(60, 24, 100)
	vt2 := vt.NewPaneVT(60, 24, 100)
	defer vt1.Close()
	defer vt2.Close()
	vt1.Write([]byte("focused output"))
	vt2.Write([]byte("inactive output"))
	vts := mapVT{p1.ID: vt1, p2.ID: vt2}

	geom := Render(sim, st, vts, cfg, pal, km, now)
	txt := screenText(sim)
	for _, want := range []string{"42s", "opus", "gpt-5.4"} {
		if !strings.Contains(txt, want) {
			t.Errorf("expected multi-agent pane/tab view to contain %q:\n%s", want, txt)
		}
	}

	// Verify unfocused pane cells carry AttrDim while focused pane cells do not.
	var p1Inner, p2Inner layout.Rect
	for _, pr := range geom.Panes {
		if pr.ID == p1.ID {
			p1Inner = pr.Inner
		} else if pr.ID == p2.ID {
			p2Inner = pr.Inner
		}
	}
	_, _, focusedStyle, _ := sim.GetContent(p1Inner.X, p1Inner.Y)
	_, _, inactiveStyle, _ := sim.GetContent(p2Inner.X, p2Inner.Y)
	_, _, focusedAttrs := focusedStyle.Decompose()
	_, _, inactiveAttrs := inactiveStyle.Decompose()
	if focusedAttrs&tcell.AttrDim != 0 {
		t.Errorf("focused pane cell should not be dimmed, attrs=%v", focusedAttrs)
	}
	if inactiveAttrs&tcell.AttrDim == 0 {
		t.Errorf("unfocused pane cell should be dimmed when DimInactivePanes=true, attrs=%v", inactiveAttrs)
	}

	// Toggling DimInactivePanes=false clears AttrDim cleanly (and invalidates pane render cache).
	cfg.DimInactivePanes = false
	Render(sim, st, vts, cfg, pal, km, now)
	_, _, unDimmedStyle, _ := sim.GetContent(p2Inner.X, p2Inner.Y)
	_, _, unDimmedAttrs := unDimmedStyle.Decompose()
	if unDimmedAttrs&tcell.AttrDim != 0 {
		t.Errorf("unfocused pane cell should not be dimmed when DimInactivePanes=false, attrs=%v", unDimmedAttrs)
	}

	// Blocked unfocused panes stay bright even when DimInactivePanes=true.
	cfg.DimInactivePanes = true
	st.Terminals["t2"].Status = &hc.Status{State: "blocked", App: "codex"}
	Render(sim, st, vts, cfg, pal, km, now)
	_, _, blockedStyle, _ := sim.GetContent(p2Inner.X, p2Inner.Y)
	_, _, blockedAttrs := blockedStyle.Decompose()
	if blockedAttrs&tcell.AttrDim != 0 {
		t.Errorf("blocked unfocused pane cell should stay bright, attrs=%v", blockedAttrs)
	}

	// Settings modal includes Dim inactive panes row.
	foundSetting := false
	for _, row := range BuildSettingsRows(cfg) {
		if row.Key == "dim_inactive_panes" {
			foundSetting = true
			break
		}
	}
	if !foundSetting {
		t.Errorf("expected dim_inactive_panes in BuildSettingsRows")
	}
}

func TestDialogFooterConsistencyNoHeaderCloseAndBottomLauncherControls(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	st := state.NewAppState()
	st.AddWorkspace("app", "/tmp/app", "", "t1")

	findBtn := func(btns []ModalButtonHit, id string) (ModalButtonHit, bool) {
		for _, b := range btns {
			if b.ID == id {
				return b, true
			}
		}
		return ModalButtonHit{}, false
	}

	assertLowerRightDismiss := func(t *testing.T, label string, w, h int, modal *state.ModalState, wantID, wantText string) {
		t.Helper()
		sim.SetSize(w, h)
		st.Modal = modal
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		txt := screenText(sim)
		if strings.Contains(txt, "✕") {
			t.Errorf("%s (%dx%d): dialog header should not contain ✕:\n%s", label, w, h, txt)
		}
		btn, ok := findBtn(g.Modal.Buttons, wantID)
		if !ok {
			t.Fatalf("%s (%dx%d): missing %q button in %+v", label, w, h, wantID, g.Modal.Buttons)
		}
		wantY := g.Modal.Box.Y + g.Modal.Box.H - 2
		if btn.Rect.Y != wantY {
			t.Errorf("%s (%dx%d): expected %q button at bottom row Y=%d, got Y=%d (box=%+v)", label, w, h, wantID, wantY, btn.Rect.Y, g.Modal.Box)
		}
		wantRight := g.Modal.Box.X + g.Modal.Box.W - 2
		if btn.Rect.X+btn.Rect.W != wantRight {
			t.Errorf("%s (%dx%d): expected %q button flush lower-right at %d, got right=%d (rect=%+v, box=%+v)", label, w, h, wantID, wantRight, btn.Rect.X+btn.Rect.W, btn.Rect, g.Modal.Box)
		}
		if !strings.Contains(txt, wantText) {
			t.Errorf("%s (%dx%d): expected screen to contain %q:\n%s", label, w, h, wantText, txt)
		}
		if w < 80 && strings.Contains(txt, "esc "+wantText) {
			t.Errorf("%s (%dx%d): mobile dismiss button should omit 'esc ' prefix:\n%s", label, w, h, txt)
		}
	}

	// 1. Settings: [esc Close] on desktop, [Close] on mobile, lower-right.
	assertLowerRightDismiss(t, "Settings desktop", 120, 34, &state.ModalState{Kind: state.ModalSettings}, "close", "esc Close")
	assertLowerRightDismiss(t, "Settings mobile", 44, 28, &state.ModalState{Kind: state.ModalSettings}, "close", "Close")

	// 2. Keybindings: [esc Close] on desktop, [Close] on mobile, lower-right.
	assertLowerRightDismiss(t, "Keybindings desktop", 120, 34, &state.ModalState{Kind: state.ModalHelp}, "close", "esc Close")
	assertLowerRightDismiss(t, "Keybindings mobile", 44, 28, &state.ModalState{Kind: state.ModalHelp}, "close", "Close")

	// 3. Rename dialogs (workspace, tab, pane): [esc Cancel] on desktop, [Cancel] on mobile, lower-right.
	for _, title := range []string{"Rename Workspace", "Rename Tab", "Rename Pane"} {
		assertLowerRightDismiss(t, title+" desktop", 120, 34, &state.ModalState{Kind: state.ModalInput, Title: title, Query: "foo"}, "cancel", "esc Cancel")
		assertLowerRightDismiss(t, title+" mobile", 44, 28, &state.ModalState{Kind: state.ModalInput, Title: title, Query: "foo"}, "cancel", "Cancel")
	}

	// 4. Launch Agent / Terminal: control buttons positioned at the bottom below all list rows + lower-right Close.
	launcherModal := &state.ModalState{
		Kind:         state.ModalLauncher,
		LaunchTarget: "tab",
		LauncherItems: []state.LauncherItem{
			{Kind: "agent", Name: "Claude Code", Installed: true, Hotkey: '1'},
			{Kind: "agent", Name: "Codex", Installed: true, Hotkey: '2'},
			{Kind: "shell", Name: "Shell", Installed: true, Hotkey: '3'},
		},
	}
	launcherModal.LauncherItems[0].Program.Key = "claude"
	launcherModal.LauncherItems[0].Program.ModelFlag = "--model"
	sim.SetSize(120, 34)
	st.Modal = launcherModal
	gLaunch := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtLaunch := screenText(sim)
	if strings.Contains(txtLaunch, "✕") {
		t.Errorf("Launcher modal should not render header ✕:\n%s", txtLaunch)
	}
	if len(gLaunch.Modal.Rows) < 3 {
		t.Fatalf("expected 3 launcher rows, got %d", len(gLaunch.Modal.Rows))
	}
	lastRowBottom := gLaunch.Modal.Rows[len(gLaunch.Modal.Rows)-1].Rect.Y + gLaunch.Modal.Rows[len(gLaunch.Modal.Rows)-1].Rect.H
	wantFooterY := gLaunch.Modal.Box.Y + gLaunch.Modal.Box.H - 2
	for _, id := range []string{"target:tab", "target:split-v", "target:split-h", "prompt", "model", "squad:add", "close"} {
		btn, ok := findBtn(gLaunch.Modal.Buttons, id)
		if !ok {
			t.Fatalf("Launcher desktop missing bottom control button %q in %+v", id, gLaunch.Modal.Buttons)
		}
		if btn.Rect.Y != wantFooterY {
			t.Errorf("Launcher control %q should sit on bottom bar Y=%d, got Y=%d", id, wantFooterY, btn.Rect.Y)
		}
		if btn.Rect.Y <= lastRowBottom {
			t.Errorf("Launcher control %q (Y=%d) should be below list rows (lastRowBottom=%d)", id, btn.Rect.Y, lastRowBottom)
		}
	}
	assertLowerRightDismiss(t, "Launcher mobile", 44, 28, launcherModal, "close", "Close")

	// 5. Short-height touch modals (40x8, 40x10, 100x8) must still expose a touchable "close" button.
	shortCases := []struct {
		name  string
		w, h  int
		modal *state.ModalState
	}{
		{"Board 40x8", 40, 8, &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board"}},
		{"Board 40x10", 40, 10, &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board"}},
		{"Help 40x8", 40, 8, &state.ModalState{Kind: state.ModalHelp}},
		{"Settings 100x8", 100, 8, &state.ModalState{Kind: state.ModalSettings}},
		{"Palette 100x8", 100, 8, &state.ModalState{Kind: state.ModalPalette}},
		{"Launcher 100x8", 100, 8, launcherModal},
	}
	for _, tc := range shortCases {
		sim.SetSize(tc.w, tc.h)
		st.Modal = tc.modal
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if _, ok := findBtn(g.Modal.Buttons, "close"); !ok {
			t.Errorf("%s: missing touchable close button in %+v", tc.name, g.Modal.Buttons)
		}
	}

	// 6. Narrow phone width table test {32, 36, 40, 46}: pinned Close must not evict touch-only actions.
	for _, w := range []int{32, 36, 40, 46} {
		sim.SetSize(w, 24)
		// Keybindings: Rebind, Reset, Save, Close.
		st.Modal = &state.ModalState{Kind: state.ModalHelp}
		gH := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if w >= 36 {
			for _, id := range []string{"rebind", "reset", "save", "close"} {
				if _, ok := findBtn(gH.Modal.Buttons, id); !ok {
					t.Errorf("Keybindings w=%d missing %q in %+v", w, id, gH.Modal.Buttons)
				}
			}
		}
		// Tabs: Switch/Go, New, Rename/Ren, Del, Close.
		st.Modal = &state.ModalState{Kind: state.ModalTabList, Title: "Tabs"}
		gT := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		for _, id := range []string{"tab:switch", "tab:new", "tab:rename", "tab:close", "close"} {
			if _, ok := findBtn(gT.Modal.Buttons, id); !ok {
				t.Errorf("Tabs w=%d missing %q in %+v", w, id, gT.Modal.Buttons)
			}
		}
		// Panes: Go, Split/Spl, Ren, Del, Close.
		st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes"}
		gP := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		for _, id := range []string{"pane:focus", "pane:split_v", "pane:rename", "pane:close", "close"} {
			if _, ok := findBtn(gP.Modal.Buttons, id); !ok {
				t.Errorf("Panes w=%d missing %q in %+v", w, id, gP.Modal.Buttons)
			}
		}
		// Launcher: Tab, V, H, Task, +Sq, Close.
		st.Modal = launcherModal
		gL := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		wantL := []string{"target:tab", "target:split-v", "target:split-h", "prompt", "close"}
		if w >= 36 {
			wantL = append(wantL, "squad:add")
		}
		for _, id := range wantL {
			if _, ok := findBtn(gL.Modal.Buttons, id); !ok {
				t.Errorf("Launcher w=%d missing %q in %+v", w, id, gL.Modal.Buttons)
			}
		}
	}

	// 7. Standard 80-col desktop Panes modal keeps H-Split visible.
	sim.SetSize(80, 24)
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes"}
	gP80 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if _, ok := findBtn(gP80.Modal.Buttons, "pane:split_h"); !ok {
		t.Errorf("Panes 80x24 missing pane:split_h in %+v", gP80.Modal.Buttons)
	}

	// 8. Short-height Rename dialogs (5 and 7 rows) must never overwrite the input field with OK/Cancel.
	for _, h := range []int{5, 7} {
		sim.SetSize(50, h)
		st.Modal = &state.ModalState{Kind: state.ModalInput, Title: "Rename Tab", Prompt: "New tab name:", Query: "my-branch"}
		Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if txt := screenText(sim); !strings.Contains(txt, "my-branch") {
			t.Errorf("Rename Tab 50x%d: input text overwritten by footer:\n%s", h, txt)
		}
	}
}

func TestMobileBoardSearchTouchEntryAndNavBarCentering(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Status:  &hc.Status{State: "blocked", App: "claude", Message: "Approve?"},
		Labels:  map[string]string{"ship.name": "Claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Status:  &hc.Status{State: "done", App: "codex", Message: "Finished"},
		Labels:  map[string]string{"ship.name": "Codex", "ship.settled": "1"},
	}
	st.AddWorkspace("repo", "/tmp/repo", "", "t1")
	st.AddTab(0, "codex", "t2")

	// 1. gh#14: Mobile Agent Board always keeps a touchable board:search hit target at 32/36/40/46 cols.
	for _, w := range []int{32, 36, 40, 46} {
		sim.SetSize(w, 24)
		st.Modal = &state.ModalState{Kind: state.ModalBoard, Title: "Agent Board", BoardCol: 0}
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		found := map[string]bool{}
		for _, b := range g.Modal.Buttons {
			found[b.ID] = true
		}
		for _, id := range []string{"board:search", "board:shelved", "board:all", "close"} {
			if !found[id] {
				t.Errorf("mobile Board w=%d missing %q button in %+v\nscreen:\n%s", w, id, g.Modal.Buttons, screenText(sim))
			}
		}
	}

	// 2. gh#15: Mobile bottom nav bar is centered with >=1-cell outer margin, half-char ▄/▀ padding,
	//    and full-height touch hitboxes across 32/36/40/44/46 cols (with and without ↑ update badge).
	st.Modal = nil
	barBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	pillBg := m3SurfaceBg(pal, pal.Focus, pal.SecondaryContainer)
	for _, withUpdate := range []bool{false, true} {
		if withUpdate {
			st.Update = &state.UpdateNotice{CurrentVersion: "0.3.7", LatestVersion: "0.3.8", HasUpdate: true}
		} else {
			st.Update = nil
		}
		for _, w := range []int{32, 36, 40, 44, 46} {
			sim.SetSize(w, 24)
			g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
			nav := g.MobileNavRect
			if nav.Empty() || nav.H != 3 {
				t.Fatalf("w=%d upd=%v: expected MobileNavRect H=3, got %+v", w, withUpdate, nav)
			}
			// Top row uses ▄ and bottom row uses ▀ in island bg for half-character padding.
			for x := nav.X; x < nav.X+nav.W; x++ {
				topR, _, _, _ := sim.GetContent(x, nav.Y)
				botR, _, _, _ := sim.GetContent(x, nav.Y+2)
				if topR != '▄' {
					t.Errorf("w=%d upd=%v x=%d: expected top half-block '▄', got %q", w, withUpdate, x, topR)
					break
				}
				if botR != '▀' {
					t.Errorf("w=%d upd=%v x=%d: expected bottom half-block '▀', got %q", w, withUpdate, x, botR)
					break
				}
			}
			// Active Ship pill must never touch column 0 or column w-1 (outer margin >= 1 cell).
			labelY := nav.Y + 1
			_, _, leftSt, _ := sim.GetContent(0, labelY)
			_, leftBg, _ := leftSt.Decompose()
			_, _, rightSt, _ := sim.GetContent(w-1, labelY)
			_, rightBg, _ := rightSt.Decompose()
			if leftBg == pillBg || leftBg != barBg {
				t.Errorf("w=%d upd=%v: left edge col 0 should be outer barBg margin (not pillBg), got bg=%v", w, withUpdate, leftBg)
			}
			if rightBg == pillBg || rightBg != barBg {
				t.Errorf("w=%d upd=%v: right edge col %d should be outer barBg margin (not pillBg), got bg=%v", w, withUpdate, w-1, rightBg)
			}
			// Verify all 5 nav hit targets cover full island height H=3 and span [0, w).
			if len(g.MobileNavButtons) != 5 {
				t.Fatalf("w=%d upd=%v: expected 5 MobileNavButtons, got %d", w, withUpdate, len(g.MobileNavButtons))
			}
			for _, b := range g.MobileNavButtons {
				if b.Rect.Y != nav.Y || b.Rect.H != nav.H {
					t.Errorf("w=%d upd=%v btn %s: expected full-height hitbox Y=%d H=%d, got %+v", w, withUpdate, b.ID, nav.Y, nav.H, b.Rect)
				}
			}
			firstHit := g.MobileNavButtons[0].Rect
			lastHit := g.MobileNavButtons[4].Rect
			if firstHit.X != 0 || lastHit.X+lastHit.W != w {
				t.Errorf("w=%d upd=%v: expected hitboxes to span full width [0,%d), got first=%+v last=%+v", w, withUpdate, w, firstHit, lastHit)
			}
			// Check horizontal centering: outer hitboxes span [0, w) with balanced segment widths (|firstW-lastW|<=1).
			diff := firstHit.W - lastHit.W
			if diff < -1 || diff > 1 {
				t.Errorf("w=%d upd=%v: expected balanced outer segments (|firstW-lastW|<=1), got first=%d last=%d", w, withUpdate, firstHit.W, lastHit.W)
			}
			// Verify critical badges survive at 36/40/44/46 cols (Herd •1 attention + Ship ↑ update).
			if w >= 36 {
				navLine := strings.Split(screenText(sim), "\n")[labelY]
				if !strings.Contains(navLine, "•1") {
					t.Errorf("w=%d upd=%v: expected Herd attention badge '•1' preserved on mobile nav bar: %q", w, withUpdate, navLine)
				}
				if withUpdate && !strings.Contains(navLine, "↑") {
					t.Errorf("w=%d upd=%v: expected Ship update badge '↑' preserved on mobile nav bar: %q", w, withUpdate, navLine)
				}
			}
		}
	}
}

func TestMobileTopBarBreathingRoomAndSurfaceContrast(t *testing.T) {
	st := state.NewAppState()
	st.AddWorkspace("ship", "/srv/ship", "", "t1")
	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/ship",
		Foreground: &hc.Foreground{Name: "claude"},
	}

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	for _, themeName := range []string{"catppuccin", "terminal"} {
		cfg.Theme = themeName
		pal := config.PaletteForConfig(cfg)
		barBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
		for _, w := range []int{32, 40, 44} {
			for _, h := range []int{18, 24, 30} {
				sim.SetSize(w, h)
				g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
				if !g.IsMobile {
					t.Fatalf("theme=%s %dx%d: expected mobile geometry", themeName, w, h)
				}
				if g.TabBarRect.Y != 0 || g.TabBarRect.H != 1 {
					t.Fatalf("theme=%s %dx%d: TabBarRect=%+v, want Y=0 H=1", themeName, w, h, g.TabBarRect)
				}
				if len(g.Panes) != 1 || g.Panes[0].Rect.Y != 1 {
					t.Fatalf("theme=%s %dx%d: Panes=%+v, want Panes[0].Rect.Y=1", themeName, w, h, g.Panes)
				}
				if g.Panes[0].Inner.Y != 2 {
					t.Fatalf("theme=%s %dx%d: Panes[0].Inner.Y=%d, want 2", themeName, w, h, g.Panes[0].Inner.Y)
				}

				hitRects := []struct {
					name string
					r    layout.Rect
				}{
					{"TabLeftDrawerRect", g.TabLeftDrawerRect},
					{"TabPrevRect", g.TabPrevRect},
					{"TabNextRect", g.TabNextRect},
					{"NewTabRect", g.NewTabRect},
					{"TabRightDrawerRect", g.TabRightDrawerRect},
				}
				if len(g.TabHits) > 0 {
					hitRects = append(hitRects, struct {
						name string
						r    layout.Rect
					}{"TabHits[0]", g.TabHits[0].Rect})
				}
				for _, hr := range hitRects {
					if hr.r.Empty() {
						t.Errorf("theme=%s %dx%d: expected non-empty %s", themeName, w, h, hr.name)
						continue
					}
					if hr.r.Y != g.TabBarRect.Y || hr.r.H != 1 {
						t.Errorf("theme=%s %dx%d: %s=%+v, want Y=%d H=1",
							themeName, w, h, hr.name, hr.r, g.TabBarRect.Y)
					}
				}

				// Option C: Top app bar surface must be distinct from the focused pane header surface.
				_, _, paneHdrSt, _ := sim.GetContent(1, 1)
				_, paneHdrBg, _ := paneHdrSt.Decompose()
				if paneHdrBg == barBg {
					t.Errorf("theme=%s %dx%d: top bar bg (%v) and pane header bg (%v) must be distinct",
						themeName, w, h, barBg, paneHdrBg)
				}
				contentLine := strings.Split(screenText(sim), "\n")[0]
				if !strings.Contains(contentLine, "«") || !strings.Contains(contentLine, "»") {
					t.Errorf("theme=%s %dx%d: expected top bar controls on row 0, got %q",
						themeName, w, h, contentLine)
				}
			}
		}
	}
}

func TestBoardAndPaneMenuResumeActions(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.AddWorkspace("ship", "/srv/ship", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	_, p1, _ := st.FindPaneByTerminal("t1")

	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/ship",
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address:    "t2",
		State:      "live",
		Cwd:        "/srv/ship",
		Foreground: &hc.Foreground{Name: "claude", Argv: []string{"claude"}, Cwd: "/srv/ship"},
	}
	p1.PendingResume = &state.PendingAgentResume{
		AgentKey:  "claude",
		AgentName: "Claude Code",
		SessionID: "sess-ab1234567890",
		Argv:      []string{"claude", "--resume", "sess-ab1234567890"},
		Cwd:       "/srv/ship",
		ExactID:   true,
	}
	p2.PendingResume = nil

	hasBtn := func(btns []ModalButtonHit, id string) bool {
		for _, b := range btns {
			if b.ID == id {
				return true
			}
		}
		return false
	}

	// 1. Agent Board at desktop (120x34) and mobile (40x24):
	//    selecting t1 (interrupted) shows ↻ marker and board:resume; selecting t2 (normal) hides board:resume.
	for _, sz := range [][2]int{{120, 34}, {40, 24}} {
		sim.SetSize(sz[0], sz[1])
		st.Modal = &state.ModalState{Kind: state.ModalBoard, BoardCol: 3, BoardSelAddr: [4]string{"", "", "", "t1"}}
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		txt := screenText(sim)
		if !hasBtn(g.Modal.Buttons, "board:resume") {
			t.Errorf("Board %dx%d on interrupted pane t1: missing board:resume in %+v\n%s", sz[0], sz[1], g.Modal.Buttons, txt)
		}
		if !strings.Contains(txt, "↻") {
			t.Errorf("Board %dx%d on interrupted pane t1: missing '↻' marker\n%s", sz[0], sz[1], txt)
		}

		st.Modal = &state.ModalState{Kind: state.ModalBoard, BoardCol: 3, BoardSelAddr: [4]string{"", "", "", "t2"}}
		gNorm := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if hasBtn(gNorm.Modal.Buttons, "board:resume") {
			t.Errorf("Board %dx%d on normal pane t2: unexpected board:resume in %+v", sz[0], sz[1], gNorm.Modal.Buttons)
		}
	}

	// 2. Pane Menu (ModalPaneList): pane:resume present when selecting t1 (idx 0), absent when selecting t2 (idx 1).
	for _, sz := range [][2]int{{120, 34}, {40, 24}} {
		sim.SetSize(sz[0], sz[1])
		st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 0}
		g1 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if !hasBtn(g1.Modal.Buttons, "pane:resume") {
			t.Errorf("PaneList %dx%d on interrupted pane t1: missing pane:resume in %+v", sz[0], sz[1], g1.Modal.Buttons)
		}
		if !hasBtn(g1.Modal.Buttons, "pane:clear_resume") {
			t.Errorf("PaneList %dx%d on interrupted pane t1: missing pane:clear_resume in %+v", sz[0], sz[1], g1.Modal.Buttons)
		}
		if !strings.Contains(screenText(sim), "↻") {
			t.Errorf("PaneList %dx%d on interrupted pane t1: missing '↻' badge", sz[0], sz[1])
		}

		st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 1}
		g2 := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		if hasBtn(g2.Modal.Buttons, "pane:resume") {
			t.Errorf("PaneList %dx%d on normal pane t2: unexpected pane:resume in %+v", sz[0], sz[1], g2.Modal.Buttons)
		}
		if hasBtn(g2.Modal.Buttons, "pane:clear_resume") {
			t.Errorf("PaneList %dx%d on normal pane t2: unexpected pane:clear_resume in %+v", sz[0], sz[1], g2.Modal.Buttons)
		}
	}

	// 2b. LabelOnly PendingResume summary shows the exact command.
	lblSummary := formatPendingResumeSummary(&state.PendingAgentResume{
		AgentKey:  "antigravity",
		AgentName: "Antigravity",
		SessionID: "conv-label-99",
		Argv:      []string{"agy", "--conversation", "conv-label-99"},
		ExactID:   true,
		LabelOnly: true,
	})
	if !strings.Contains(lblSummary, "agy --conversation conv-label-99") {
		t.Errorf("LabelOnly summary = %q, want exact command", lblSummary)
	}

	// 3. Sidebar Agent Row Actions: row:agent_resume present iff RowActionPendingResume != nil.
	withResume := BuildRowActionItems(&state.ModalState{RowActionKind: "agent", RowActionPendingResume: p1.PendingResume})
	withoutResume := BuildRowActionItems(&state.ModalState{RowActionKind: "agent"})
	foundWith, foundWithout := false, false
	for _, it := range withResume {
		if it.ID == "row:agent_resume" {
			foundWith = true
		}
	}
	for _, it := range withoutResume {
		if it.ID == "row:agent_resume" {
			foundWithout = true
		}
	}
	if !foundWith || foundWithout {
		t.Errorf("BuildRowActionItems row:agent_resume: with=%v without=%v, want true/false", foundWith, foundWithout)
	}
}

func TestSidebarSpacesTabStatusAlignedWithWorkspaceRoot(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	findRuneX := func(sim tcell.SimulationScreen, rect layout.Rect, want rune) int {
		for x := rect.X; x < rect.X+rect.W; x++ {
			r, _, _, _ := sim.GetContent(x, rect.Y)
			if r == want {
				return x
			}
		}
		return -1
	}

	cases := []struct {
		name         string
		sidebarWidth int
		grouped      bool
		animate      bool
	}{
		{name: "wide_ungrouped_symbol", sidebarWidth: 30, grouped: false, animate: false},
		{name: "wide_grouped_symbol", sidebarWidth: 30, grouped: true, animate: false},
		{name: "wide_ungrouped_spinner", sidebarWidth: 30, grouped: false, animate: true},
		{name: "narrow_ungrouped_symbol", sidebarWidth: 18, grouped: false, animate: false},
		{name: "narrow_grouped_symbol", sidebarWidth: 18, grouped: true, animate: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := state.NewAppState()
			st.SidebarWidth = tc.sidebarWidth
			st.SidebarPanelMode = "split"
			st.Terminals["t1"] = &hc.Terminal{
				Address:    "t1",
				State:      "live",
				Cwd:        "/srv/a",
				Foreground: &hc.Foreground{Name: "claude"},
				Status:     &hc.Status{State: "working"},
			}
			st.Terminals["t2"] = &hc.Terminal{
				Address:    "t2",
				State:      "live",
				Cwd:        "/srv/a",
				Foreground: &hc.Foreground{Name: "codex"},
				Status:     &hc.Status{State: "working"},
			}
			ws0, _, _ := st.AddWorkspace("alpha", "/srv/a", "", "t1")
			st.AddTab(0, "review", "t2")
			if tc.grouped {
				st.Terminals["t3"] = &hc.Terminal{
					Address:    "t3",
					State:      "live",
					Cwd:        "/srv/remote",
					Foreground: &hc.Foreground{Name: "bash"},
				}
				st.AddWorkspace("remote", "/srv/remote", "devbox", "t3")
			}
			st.ToggleWorkspaceExpanded(ws0.ID)

			sim := tcell.NewSimulationScreen("UTF-8")
			if err := sim.Init(); err != nil {
				t.Fatal(err)
			}
			defer sim.Fini()
			sim.SetSize(120, 34)

			cfg := config.Default()
			cfg.StatusIndicators = "symbols"
			cfg.AnimateSpinner = tc.animate
			pal := config.PaletteForConfig(cfg)
			km, _ := config.BuildKeymap(cfg.Keys)

			geom := Render(sim, st, mapVT{}, cfg, pal, km, now)
			wantRune, _ := StatusDotForWordAt("working", false, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)

			wsDotX := -1
			tabCount := 0
			for _, hr := range geom.SidebarSpaceVisibleRows {
				if hr.Index < 0 || hr.Index >= len(geom.SidebarSpaceRows) {
					continue
				}
				sr := geom.SidebarSpaceRows[hr.Index]
				if sr.WorkspaceIdx != 0 {
					continue
				}
				if sr.Grouped != tc.grouped {
					t.Fatalf("row %+v grouped=%v, want %v", sr, sr.Grouped, tc.grouped)
				}
				dotX := findRuneX(sim, hr.Rect, wantRune)
				if dotX < 0 {
					t.Fatalf("working indicator %q not found on row %+v (rect=%+v)\n%s", wantRune, sr, hr.Rect, screenText(sim))
				}
				switch sr.Kind {
				case state.SidebarSpaceRowWorkspace:
					wsDotX = dotX
				case state.SidebarSpaceRowTab:
					tabCount++
					if wsDotX < 0 {
						t.Fatalf("saw child tab row before workspace root row")
					}
					if dotX != wsDotX {
						t.Errorf("tab %d working indicator col=%d != workspace root col=%d (rect=%+v)\n%s", sr.TabIdx, dotX, wsDotX, hr.Rect, screenText(sim))
					}
				}
			}
			if wsDotX < 0 {
				t.Fatalf("workspace root row not rendered in SidebarSpaceVisibleRows")
			}
			if tabCount != 2 {
				t.Fatalf("expected 2 expanded tab rows for alpha, got %d", tabCount)
			}
			// Verify consecutive visible SPACES rows stack tightly with zero extra blank gaps
			// after nested tabs or before subsequent machine headers.
			for i := 1; i < len(geom.SidebarSpaceVisibleRows); i++ {
				prev := geom.SidebarSpaceVisibleRows[i-1].Rect
				cur := geom.SidebarSpaceVisibleRows[i].Rect
				if cur.Y != prev.Y+prev.H {
					t.Errorf("expected tight SPACES row stacking without blank gaps, prev=%+v cur=%+v", prev, cur)
				}
			}
		})
	}

	// Verify sidebarSpacePrefixCols directly across ultra-narrow, narrow, and wide widths
	// including a non-zero startCol (e.g. horizontal split band).
	for _, tc := range []struct {
		startCol, width int
		grouped         bool
		wantChev        int
		wantIdx         int
		wantStatus      int
	}{
		{startCol: 0, width: 8, grouped: false, wantChev: 1, wantIdx: -1, wantStatus: 3},
		{startCol: 0, width: 18, grouped: false, wantChev: 2, wantIdx: -1, wantStatus: 4},
		{startCol: 0, width: 18, grouped: true, wantChev: 4, wantIdx: -1, wantStatus: 6},
		{startCol: 0, width: 22, grouped: false, wantChev: 2, wantIdx: 4, wantStatus: 6},
		{startCol: 0, width: 30, grouped: true, wantChev: 4, wantIdx: 6, wantStatus: 8},
		{startCol: 5, width: 30, grouped: false, wantChev: 7, wantIdx: 9, wantStatus: 11},
	} {
		chev, idx, status := sidebarSpacePrefixCols(tc.startCol, tc.width, tc.grouped)
		if chev != tc.wantChev || idx != tc.wantIdx || status != tc.wantStatus {
			t.Errorf("sidebarSpacePrefixCols(%d, %d, %v) = (%d, %d, %d), want (%d, %d, %d)",
				tc.startCol, tc.width, tc.grouped, chev, idx, status, tc.wantChev, tc.wantIdx, tc.wantStatus)
		}
	}
}

func TestSessionNavigatorIndentationAndColumnAlignment(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	readRow := func(sim tcell.SimulationScreen, rect layout.Rect) string {
		y := rect.Y + rect.H/2
		var b strings.Builder
		for x := rect.X; x < rect.X+rect.W; x++ {
			r, _, _, _ := sim.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
		}
		return b.String()
	}

	buildState := func() *state.AppState {
		st := state.NewAppState()
		st.Terminals["t1"] = &hc.Terminal{
			Address:    "t1",
			State:      "live",
			Cwd:        "/srv/alpha",
			Foreground: &hc.Foreground{Name: "claude"},
			Status:     &hc.Status{State: "working"},
		}
		st.Terminals["t2"] = &hc.Terminal{
			Address:    "t2",
			State:      "live",
			Cwd:        "/srv/alpha",
			Foreground: &hc.Foreground{Name: "gemini"},
			Status:     &hc.Status{State: "working"},
		}
		st.Terminals["t9"] = &hc.Terminal{
			Address:    "t9",
			State:      "live",
			Cwd:        "/srv/alpha-orphan",
			Foreground: &hc.Foreground{Name: "bash"},
			Status:     &hc.Status{State: "working"},
		}
		st.AddWorkspace("alpha", "/srv/alpha", "", "t1")
		st.AddTab(0, "gem", "t2")
		return st
	}

	// 1. Unfiltered (desktop): pane rows indent +2 under their parent workspace,
	//    and columns follow dot -> kind -> icon -> label.
	t.Run("unfiltered_desktop", func(t *testing.T) {
		st := buildState()
		st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: ""}

		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatal(err)
		}
		defer sim.Fini()
		sim.SetSize(120, 34)

		cfg := config.Default()
		cfg.StatusIndicators = "symbols"
		cfg.IconStyle = string(programs.IconStyleUnicode)
		pal := config.PaletteForConfig(cfg)
		km, _ := config.BuildKeymap(cfg.Keys)

		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		if len(g.Modal.Rows) != 4 {
			t.Fatalf("expected 4 navigator rows (ws + 2 panes + 1 live), got %d", len(g.Modal.Rows))
		}
		wsRow := readRow(sim, g.Modal.Rows[0].Rect)
		pane1Row := readRow(sim, g.Modal.Rows[1].Rect)
		pane2Row := readRow(sim, g.Modal.Rows[2].Rect)
		liveRow := readRow(sim, g.Modal.Rows[3].Rect)

		wsDot := runeIndex(wsRow, '◐')
		p1Dot := runeIndex(pane1Row, '◐')
		p2Dot := runeIndex(pane2Row, '◐')
		liveDot := runeIndex(liveRow, '◐')

		if wsDot != 2 || liveDot != 2 {
			t.Errorf("expected ws and live dots at col 2, got ws=%d live=%d\nws:   %q\nlive: %q", wsDot, liveDot, wsRow, liveRow)
		}
		if p1Dot != wsDot+2 || p2Dot != wsDot+2 {
			t.Errorf("expected child pane dots indented +2 under workspace (col %d), got p1=%d p2=%d\np1: %q\np2: %q", wsDot+2, p1Dot, p2Dot, pane1Row, pane2Row)
		}

		wsKind := runeIndexSubstr(wsRow, "ws  ")
		p1Kind := runeIndexSubstr(pane1Row, "pane")
		liveKind := runeIndexSubstr(liveRow, "live")
		if wsKind != wsDot+2 || liveKind != liveDot+2 || p1Kind != p1Dot+2 {
			t.Errorf("expected kind tag directly after dot (+2), got ws=%d p1=%d live=%d\nws:   %q\np1:   %q\nlive: %q", wsKind, p1Kind, liveKind, wsRow, pane1Row, liveRow)
		}
		p1Icon := runeIndex(pane1Row, programs.Resolve(st.Terminals["t1"]).Icon(programs.IconStyleUnicode))
		if p1Icon != p1Kind+5 {
			t.Errorf("expected pane program icon after 5-col kind tag (col %d), got %d\np1: %q", p1Kind+5, p1Icon, pane1Row)
		}
	})

	// 2. Filtered (desktop, icons enabled): flat list with aligned dots, kinds, and labels.
	t.Run("filtered_desktop_icons", func(t *testing.T) {
		st := buildState()
		st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: "alpha"}

		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatal(err)
		}
		defer sim.Fini()
		sim.SetSize(120, 34)

		cfg := config.Default()
		cfg.StatusIndicators = "symbols"
		cfg.IconStyle = string(programs.IconStyleUnicode)
		pal := config.PaletteForConfig(cfg)
		km, _ := config.BuildKeymap(cfg.Keys)

		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		if len(g.Modal.Rows) != 4 {
			t.Fatalf("expected 4 filtered navigator rows matching 'alpha', got %d", len(g.Modal.Rows))
		}
		wsRow := readRow(sim, g.Modal.Rows[0].Rect)
		p1Row := readRow(sim, g.Modal.Rows[1].Rect)
		liveRow := readRow(sim, g.Modal.Rows[3].Rect)

		wsDot, p1Dot, liveDot := runeIndex(wsRow, '◐'), runeIndex(p1Row, '◐'), runeIndex(liveRow, '◐')
		if wsDot != 2 || p1Dot != 2 || liveDot != 2 {
			t.Errorf("expected flat filtered dots all at col 2, got ws=%d p1=%d live=%d", wsDot, p1Dot, liveDot)
		}
		wsLbl := runeIndexSubstr(wsRow, "alpha")
		p1Lbl := runeIndexSubstr(p1Row, "Claude")
		liveLbl := runeIndexSubstr(liveRow, "Agent")
		if wsLbl != 11 || p1Lbl != 11 || liveLbl != 11 {
			t.Errorf("expected flat filtered labels aligned at col 11, got ws=%d p1=%d live=%d\nws:   %q\np1:   %q\nlive: %q", wsLbl, p1Lbl, liveLbl, wsRow, p1Row, liveRow)
		}
	})

	// 3. Filtered with icons off: labels align at col 9 without reserving an empty icon slot.
	t.Run("filtered_desktop_icons_off", func(t *testing.T) {
		st := buildState()
		st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: "alpha"}

		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatal(err)
		}
		defer sim.Fini()
		sim.SetSize(120, 34)

		cfg := config.Default()
		cfg.StatusIndicators = "symbols"
		cfg.IconStyle = string(programs.IconStyleOff)
		pal := config.PaletteForConfig(cfg)
		km, _ := config.BuildKeymap(cfg.Keys)

		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		if len(g.Modal.Rows) != 4 {
			t.Fatalf("expected 4 filtered navigator rows, got %d", len(g.Modal.Rows))
		}
		wsRow := readRow(sim, g.Modal.Rows[0].Rect)
		p1Row := readRow(sim, g.Modal.Rows[1].Rect)
		wsLbl := runeIndexSubstr(wsRow, "alpha")
		p1Lbl := runeIndexSubstr(p1Row, "Claude")
		if wsLbl != 9 || p1Lbl != 9 {
			t.Errorf("expected filtered labels with icons off aligned at col 9, got ws=%d p1=%d\nws: %q\np1: %q", wsLbl, p1Lbl, wsRow, p1Row)
		}
	})

	// 4. Narrow/mobile viewport (<46 cols): compact kind tags + unfiltered pane indentation still work safely.
	t.Run("unfiltered_narrow", func(t *testing.T) {
		st := buildState()
		st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: ""}

		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatal(err)
		}
		defer sim.Fini()
		sim.SetSize(44, 24)

		cfg := config.Default()
		cfg.StatusIndicators = "symbols"
		cfg.IconStyle = string(programs.IconStyleUnicode)
		pal := config.PaletteForConfig(cfg)
		km, _ := config.BuildKeymap(cfg.Keys)

		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		if len(g.Modal.Rows) < 2 {
			t.Fatalf("expected >=2 visible navigator rows on narrow screen, got %d", len(g.Modal.Rows))
		}
		wsRow := readRow(sim, g.Modal.Rows[0].Rect)
		p1Row := readRow(sim, g.Modal.Rows[1].Rect)
		if runeIndex(wsRow, '◐') != 2 || runeIndex(p1Row, '◐') != 4 {
			t.Errorf("expected narrow unfiltered dots at 2 and 4, got ws=%q p1=%q", wsRow, p1Row)
		}
		if runeIndexSubstr(wsRow, "ws") != 4 || runeIndexSubstr(p1Row, "pn") != 6 {
			t.Errorf("expected compact ws/pn tags right after dots, got ws=%q p1=%q", wsRow, p1Row)
		}
	})
}

func runeIndex(s string, target rune) int {
	col := 0
	for _, r := range s {
		if r == target {
			return col
		}
		col++
	}
	return -1
}

func runeIndexSubstr(s, sub string) int {
	byteIdx := strings.Index(s, sub)
	if byteIdx < 0 {
		return -1
	}
	return len([]rune(s[:byteIdx]))
}

func TestPendingResumeIndicatorsInSpacesHerdPaneAndLS(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)

	st := state.NewAppState()
	st.SidebarWidth = 34
	st.SidebarPanelMode = "split"
	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/ship",
		Foreground: &hc.Foreground{Name: "bash", Argv: []string{"/usr/bin/bash"}, Cwd: "/srv/ship"},
	}
	ws0, _, p1 := st.AddWorkspace("ship", "/srv/ship", "", "t1")
	p1.CustomName = "ship-explorer"
	p1.PendingResume = &state.PendingAgentResume{
		AgentKey:  "antigravity",
		AgentName: "Antigravity",
		SessionID: "conv-1234",
		Argv:      []string{"agy", "--conversation", "conv-1234"},
		Cwd:       "/srv/ship",
		ExactID:   true,
	}
	st.ToggleWorkspaceExpanded(ws0.ID)

	// 1. Verify BuildLSSnapshot exposes PendingResume.
	snap := st.BuildLSSnapshot(true)
	if len(snap.Workspaces) != 1 || len(snap.Workspaces[0].Tabs) != 1 || len(snap.Workspaces[0].Tabs[0].Panes) != 1 {
		t.Fatalf("unexpected LSSnapshot structure: %+v", snap)
	}
	pv := snap.Workspaces[0].Tabs[0].Panes[0]
	if pv.PendingResume == nil || pv.PendingResume.AgentKey != "antigravity" || !pv.PendingResume.ExactID || pv.PendingResume.SessionID != "conv-1234" {
		t.Fatalf("expected PendingResume in LSSnapshot PaneView, got %+v", pv.PendingResume)
	}

	// 2. Render desktop frame and assert '↻' appears in SPACES workspace, SPACES tab, HERD row, and pane header.
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	geom := Render(sim, st, mapVT{}, cfg, pal, km, now)

	rowContains := func(rect layout.Rect, sub string) bool {
		var b strings.Builder
		for x := rect.X; x < rect.X+rect.W; x++ {
			r, _, _, _ := sim.GetContent(x, rect.Y)
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
		}
		return strings.Contains(b.String(), sub)
	}

	// SPACES workspace root row + expanded tab row.
	wsSeen, tabSeen := false, false
	for _, hr := range geom.SidebarSpaceVisibleRows {
		sr := geom.SidebarSpaceRows[hr.Index]
		switch sr.Kind {
		case state.SidebarSpaceRowWorkspace:
			wsSeen = true
			if !rowContains(hr.Rect, "↻") {
				t.Errorf("expected '↻' on SPACES workspace root row:\n%s", screenText(sim))
			}
		case state.SidebarSpaceRowTab:
			tabSeen = true
			if !rowContains(hr.Rect, "↻") {
				t.Errorf("expected '↻' on SPACES child tab row:\n%s", screenText(sim))
			}
		}
	}
	if !wsSeen || !tabSeen {
		t.Fatalf("expected both SPACES workspace and tab rows rendered (ws=%v tab=%v)", wsSeen, tabSeen)
	}

	// HERD agent row shows '↻ resume'.
	if len(geom.AgentRows) == 0 {
		t.Fatalf("expected interrupted pane in HERD AgentRows")
	}
	if !rowContains(geom.AgentRows[0].Rect, "↻ resume") {
		t.Errorf("expected '↻ resume' on HERD row:\n%s", screenText(sim))
	}

	// Pane header shows '[↻ Antigravity]'.
	if len(geom.Panes) == 0 {
		t.Fatalf("expected rendered pane rect")
	}
	headerRect := layout.Rect{X: geom.Panes[0].Rect.X, Y: geom.Panes[0].Rect.Y, W: geom.Panes[0].Rect.W, H: 1}
	if !rowContains(headerRect, "[↻ Antigravity]") {
		t.Errorf("expected '[↻ Antigravity]' on pane header:\n%s", screenText(sim))
	}

	// 3. L4 regression: mixed workspace (1 live working pane + 1 interrupted pane) still shows '↻' on SPACES workspace row.
	st.Terminals["t2"] = &hc.Terminal{
		Address:    "t2",
		State:      "live",
		Cwd:        "/srv/ship",
		Foreground: &hc.Foreground{Name: "claude", Argv: []string{"claude"}, Cwd: "/srv/ship"},
		Status:     &hc.Status{State: "working", Message: "building"},
	}
	st.AddTab(0, "t2", "")
	geomMixed := Render(sim, st, mapVT{}, cfg, pal, km, now)
	mixedWSFound := false
	for _, hr := range geomMixed.SidebarSpaceVisibleRows {
		sr := geomMixed.SidebarSpaceRows[hr.Index]
		if sr.Kind == state.SidebarSpaceRowWorkspace {
			mixedWSFound = true
			if !rowContains(hr.Rect, "↻") {
				t.Errorf("L4 regression: mixed workspace with live working + interrupted panes must still show '↻' on workspace row:\n%s", screenText(sim))
			}
		}
	}
	if !mixedWSFound {
		t.Fatalf("expected workspace row in mixed render")
	}
}

type uiTestGfxSink struct {
	nextID uint32
}

func (s *uiTestGfxSink) AllocHostID() uint32 {
	s.nextID++
	return 0x00123400 + s.nextID
}

func (s *uiTestGfxSink) EnqueueGraphics(_ vt.HostGraphicBatch) bool { return true }

func TestRenderPanesKittyGraphicsTranslationAndGuards(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	cfg := config.Default()
	cfg.DimInactivePanes = true
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live"}
	_, _, p1 := st.AddWorkspace("ship", "/srv/ship", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")
	// Focus p2 so p1 is unfocused and subjected to dim_inactive_panes!
	st.CurrentTab().Layout.SetFocus(p2.ID)

	pvt1 := vt.NewPaneVT(60, 24, 100)
	defer pvt1.Close()
	sink := &uiTestGfxSink{}
	pvt1.SetGraphicsConfig(true, 10, 20, sink)

	// Upload 4 images into pvt1:
	// 1. i=42, p=0 -> hostID 0x123401 (tested via 8-bit SGR 38;5;42)
	pvt1.Write([]byte("\x1b_Ga=T,U=1,i=42,f=24,s=10,v=20,c=2,r=1;AAAA\x1b\\"))
	// 2. i=0x00010203, p=7 -> hostID 0x123402 (tested via 24-bit SGR 38;2;1;2;3 + SGR 58;5;7 + Underline(false))
	pvt1.Write([]byte("\x1b_Ga=T,U=1,i=66051,p=7,f=24,s=10,v=20,c=1,r=1;AAAA\x1b\\"))
	// 3. 32-bit i=0x02000005 (msb=2, fg24=5), p=0 -> hostID 0x123403 (tested via 3rd diacritic + 0-diacritic continuation!)
	pvt1.Write([]byte("\x1b_Ga=T,U=1,i=33554437,f=24,s=10,v=20,c=2,r=1;AAAA\x1b\\"))

	d0, _ := vt.KittyDiacritic(0)
	d1, _ := vt.KittyDiacritic(1)
	d2, _ := vt.KittyDiacritic(2)
	ph := string(vt.KittyPlaceholderRune)

	// Row 0:
	// col 0: 8-bit indexed fg=42 (mapped -> 0x123401)
	// col 1: 4-bit basic fg=31 (MUST be rejected -> rendered as blank " ")
	// col 2: 24-bit RGB fg=(1,2,3) + SGR 58;5;7 + SGR 4 (mapped -> 0x123402, Underline MUST be cleared!)
	// col 3: 32-bit ID (msb=2 via 3rd diacritic + fg24=5 -> mapped -> 0x123403, 3rd diacritic MUST be stripped!)
	// col 4: 0-diacritic continuation with matching fg24=5 (inherits msb=2 -> mapped -> 0x123403!)
	// col 5: unmapped ID 99 (MUST render blank " " instead of leaking U+10EEEE!)
	rowSeq := "\x1b[1;1H" +
		"\x1b[38;5;42m" + ph + string(d0) + string(d0) +
		"\x1b[0;31m" + ph + string(d0) + string(d1) +
		"\x1b[0;4;38;2;1;2;3;58;5;7m" + ph + string(d0) + string(d0) +
		"\x1b[0;38;5;5m" + ph + string(d0) + string(d0) + string(d2) +
		ph +
		"\x1b[0;38;5;99m" + ph + string(d0) + string(d0) +
		"\x1b[0m"
	pvt1.Write([]byte(rowSeq))

	// Put Copy Mode cursor right on col 0 AND visual selection across col 0..4 to verify fg guard!
	st.Mode = state.ModeCopy
	st.CopyMode = &state.CopyModeState{
		PaneID:      p1.ID,
		CursorRow:   0,
		CursorCol:   0,
		Visual:      true,
		AnchorRow:   0,
		AnchorCol:   0,
		SearchQuery: "",
	}

	vts := mapVT{p1.ID: pvt1}
	geom := Render(sim, st, vts, cfg, pal, km, time.Now())
	if len(geom.Panes) < 1 {
		t.Fatalf("expected rendered panes")
	}
	inner := geom.Panes[0].Inner

	checkCell := func(col int, wantHost uint32, wantBlank bool, wantNoThird bool) {
		t.Helper()
		str, style, _ := sim.Get(inner.X+col, inner.Y)
		fg, _, attrs := style.Decompose()
		if wantBlank {
			if str != " " {
				t.Errorf("col %d: got %q, want blank space for rejected/unmapped placeholder", col, str)
			}
			return
		}
		if !vt.IsKittyPlaceholder(str) {
			t.Fatalf("col %d: expected U+10EEEE placeholder, got %q", col, str)
		}
		r, g, b := fg.RGB()
		gotHost := (uint32(r) << 16) | (uint32(g) << 8) | uint32(b)
		if gotHost != wantHost {
			t.Errorf("col %d: fg hostID = 0x%06x, want 0x%06x", col, gotHost, wantHost)
		}
		if attrs&tcell.AttrUnderline != 0 {
			t.Errorf("col %d: Underline must be cleared on placeholder cell", col)
		}
		if attrs&tcell.AttrDim != 0 {
			t.Errorf("col %d: Dim must not be set on placeholder cell (dim_inactive_panes guard)", col)
		}
		if wantNoThird {
			if utf8.RuneCountInString(str) > 3 {
				t.Errorf("col %d: expected 3rd diacritic stripped (<=3 runes), got %d runes (%q)", col, utf8.RuneCountInString(str), str)
			}
		}
	}

	checkCell(0, 0x123401, false, false) // 8-bit indexed + Copy Mode cursor + dim guard
	checkCell(1, 0, true, false)         // 4-bit BasicColor rejected
	checkCell(2, 0x123402, false, false) // 24-bit RGB + SGR 58 placement + Underline cleared
	checkCell(3, 0x123403, false, true)  // 32-bit 3rd diacritic decoded & stripped
	checkCell(4, 0x123403, false, false) // 0-diacritic continuation inherited msb=2
	checkCell(5, 0, true, false)         // unmapped ID blanked

	// Verify FlushScreenWithGraphics wraps pre/post bytes in Mode 2026 sync frame with DECSC/DECRC.
	var sinkBuf bytes.Buffer
	FlushScreenWithGraphics(sim, []byte("\x1b_Ga=d,d=I,i=1,q=2\x1b\\"), []byte("\x1b[2;3H\x1b_Ga=p,i=2,C=1,q=2\x1b\\"), &sinkBuf)
	if got := sinkBuf.String(); got != "\x1b[?2026h\x1b_Ga=d,d=I,i=1,q=2\x1b\\\x1b7\x1b[2;3H\x1b_Ga=p,i=2,C=1,q=2\x1b\\\x1b8\x1b[?2026l" {
		t.Fatalf("FlushScreenWithGraphics wrote %q", got)
	}
}

func TestRenderReportModalDesktopAndMobile(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	st := state.NewAppState()
	st.Modal = &state.ModalState{
		Kind:  state.ModalReport,
		Title: "Report Issue",
		Report: &state.ReportModalState{
			Title:        "bug: crash — nil pointer",
			TitleCursor:  len("bug: crash — nil pointer"),
			EditingTitle: true,
			Markdown:     "### Versions\n\nship-herdr 0.3.15\n\n### Crash Trace\n\n```text\npanic: boom\n```",
			Lines:        []string{"### Versions", "", "ship-herdr 0.3.15", "", "### Crash Trace", "", "```text", "panic: boom", "```"},
			HasCrash:     true,
			CrashTime:    "2026-12-19T12:00:00Z",
			ErrorCount:   2,
			GHAvailable:  true,
			GHStatus:     "gh authenticated",
		},
	}

	sim.SetSize(110, 34)
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtDesk := screenText(sim)
	for _, want := range []string{"Crash Recovery", "bug: crash — nil pointer", "### Versions", "panic: boom"} {
		if !strings.Contains(txtDesk, want) {
			t.Errorf("desktop ModalReport missing %q:\n%s", want, txtDesk)
		}
	}
	wantButtons := map[string]bool{
		"report:focus_title":   false,
		"report:submit_gh":     false,
		"report:browser":       false,
		"report:copy":          false,
		"report:edit":          false,
		"report:troubleshoot":  false,
		"report:dismiss_crash": false,
		"report:close":         false,
	}
	for _, b := range gDesk.Modal.Buttons {
		if _, ok := wantButtons[b.ID]; ok {
			wantButtons[b.ID] = true
		}
	}
	for id, found := range wantButtons {
		if !found {
			t.Errorf("desktop ModalReport missing button %q (got %+v)", id, gDesk.Modal.Buttons)
		}
	}
	if len(gDesk.Modal.Rows) == 0 {
		t.Fatalf("expected non-empty preview rows in desktop ModalReport")
	}

	// Narrow mobile layout should render cleanly without panicking.
	sim.SetSize(44, 20)
	st.Modal.Report.EditingTitle = false
	st.Modal.Report.CreatedURL = "https://github.com/jmmaranan/ship-herdr/issues/99"
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtMob := screenText(sim)
	if !strings.Contains(txtMob, "Created:") {
		t.Errorf("compact ModalReport missing Created status:\n%s", txtMob)
	}
	if gMob.Modal.Box.Empty() {
		t.Fatalf("expected non-empty modal box on compact screen")
	}

	// Inline confirmation bar for submit_gh replaces action chips with Confirm/Cancel.
	sim.SetSize(110, 34)
	st.Modal.Report.CreatedURL = ""
	st.Modal.Report.ConfirmAction = "submit_gh"
	gConf := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtConf := screenText(sim)
	if !strings.Contains(txtConf, "Submit publicly") || !strings.Contains(txtConf, "Confirm Submit") {
		t.Errorf("confirm ModalReport missing confirmation banner/button:\n%s", txtConf)
	}
	var hasYes, hasNo bool
	for _, b := range gConf.Modal.Buttons {
		if b.ID == "report:confirm_yes" {
			hasYes = true
		}
		if b.ID == "report:confirm_no" {
			hasNo = true
		}
	}
	if !hasYes || !hasNo {
		t.Errorf("confirm ModalReport missing confirm_yes/confirm_no buttons: %+v", gConf.Modal.Buttons)
	}

	// Inline local agent picker replaces preview with selectable agent rows and Launch/Back buttons.
	st.Modal.Report.ConfirmAction = ""
	st.Modal.Report.PickingAgent = true
	st.Modal.Report.Agents = []state.ReportAgentOption{
		{Key: "claude", Name: "Claude Code", Bin: "claude"},
		{Key: "antigravity", Name: "Antigravity", Bin: "agy"},
	}
	st.Modal.Report.AgentSelected = 1
	gPick := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	txtPick := screenText(sim)
	if !strings.Contains(txtPick, "Claude Code") || !strings.Contains(txtPick, "Antigravity") || !strings.Contains(txtPick, "Launch") {
		t.Errorf("agent picker ModalReport missing agent entries/Launch:\n%s", txtPick)
	}
	if len(gPick.Modal.Rows) != 2 {
		t.Errorf("expected 2 clickable agent rows, got %d", len(gPick.Modal.Rows))
	}
	var hasLaunch, hasCancel bool
	for _, b := range gPick.Modal.Buttons {
		if b.ID == "report:agent_launch" {
			hasLaunch = true
		}
		if b.ID == "report:agent_cancel" {
			hasCancel = true
		}
	}
	if !hasLaunch || !hasCancel {
		t.Errorf("agent picker missing launch/cancel buttons: %+v", gPick.Modal.Buttons)
	}
}

func TestDesktopShipPillAndPanelGroupZoomGeometry(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.SidebarWidth = 30
	st.Drawer.Open = true
	st.Drawer.Width = 44
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app", Foreground: &hc.Foreground{Name: "claude"}}
	st.AddWorkspace("app", "/srv/app", "", "t1")

	// 1. Desktop normal mode renders clickable SHIP pill right beside KEYS, keeping StatusModeRect empty.
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDesk.StatusShipRect.Empty() || gDesk.StatusKeysRect.Empty() {
		t.Fatalf("expected desktop StatusShipRect and StatusKeysRect populated, got ship=%+v keys=%+v", gDesk.StatusShipRect, gDesk.StatusKeysRect)
	}
	if !gDesk.StatusModeRect.Empty() {
		t.Fatalf("expected desktop StatusModeRect empty, got %+v", gDesk.StatusModeRect)
	}
	if gDesk.StatusKeysRect.X <= gDesk.StatusShipRect.X+gDesk.StatusShipRect.W-1 {
		t.Fatalf("expected KEYS to the right of SHIP, got ship=%+v keys=%+v", gDesk.StatusShipRect, gDesk.StatusKeysRect)
	}
	if gDesk.SidebarZoomRect.Empty() {
		t.Fatalf("expected desktop SidebarZoomRect populated")
	}
	var hasDrawerZoom bool
	for _, b := range gDesk.Drawer.Buttons {
		if b.ID == "zoom" {
			hasDrawerZoom = true
		}
	}
	if !hasDrawerZoom {
		t.Fatalf("expected desktop drawer 'zoom' button, got %+v", gDesk.Drawer.Buttons)
	}

	// Highlighted SHIP pill when ModalShipMenu is open (verified directly via renderStatusBar before modal scrim dimming).
	st.Modal = &state.ModalState{Kind: state.ModalShipMenu, Title: "Ship"}
	gMenu := ComputeGeometryWithConfigAt(120, 32, st, cfg, time.Now())
	renderStatusBar(sim, st, &gMenu, pal, km)
	_, _, shipSt, _ := sim.GetContent(gMenu.StatusShipRect.X+1, gMenu.StatusShipRect.Y)
	_, shipBg, _ := shipSt.Decompose()
	if shipBg != pal.Focus {
		t.Errorf("expected SHIP pill highlighted with Focus=%v when ModalShipMenu open, got bg=%v", pal.Focus, shipBg)
	}
	st.Modal = nil

	// 2. Sidebar panel group zoom occupies full width and exposes only the zoomed dock PaneRect.
	st.ZoomedPaneID = state.DockSpacesPaneID
	st.FocusedDockPane = state.DockSpacesPaneID
	st.NavigateSection = 0
	gSideZoom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gSideZoom.PanelZoom != "sidebar" {
		t.Fatalf("expected PanelZoom=sidebar, got %q", gSideZoom.PanelZoom)
	}
	if gSideZoom.SidebarRect.W != 120 || gSideZoom.SidebarResizeX != -1 || gSideZoom.SidebarResizeY != -1 {
		t.Fatalf("expected full-width zoomed sidebar with no resize edge, got rect=%+v rx=%d ry=%d",
			gSideZoom.SidebarRect, gSideZoom.SidebarResizeX, gSideZoom.SidebarResizeY)
	}
	if gSideZoom.DrawerOpen || !gSideZoom.MainRect.Empty() || !gSideZoom.TerminalArea.Empty() || len(gSideZoom.Panes) != 1 || gSideZoom.Panes[0].ID != state.DockSpacesPaneID {
		t.Fatalf("expected drawer/main hidden and only zoomed dock pane during sidebar zoom: drawerOpen=%v main=%+v term=%+v panes=%+v",
			gSideZoom.DrawerOpen, gSideZoom.MainRect, gSideZoom.TerminalArea, gSideZoom.Panes)
	}
	if gSideZoom.SidebarZoomRect.Empty() {
		t.Fatalf("expected zoomed sidebar to keep clickable SidebarZoomRect")
	}
	txtSide := screenText(sim)
	if !strings.Contains(txtSide, "SPACES ZOOM") || !strings.Contains(txtSide, "⤡") {
		t.Errorf("expected SPACES ZOOM badge and unzoom glyph ⤡:\n%s", txtSide)
	}

	// 3. Drawer panel group zoom occupies full width and exposes only the zoomed dock PaneRect.
	st.ZoomedPaneID = state.DockChangesPaneID
	st.FocusedDockPane = state.DockChangesPaneID
	st.Drawer.Tab = int(DrawerTabChanges)
	gDrawZoom := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if gDrawZoom.PanelZoom != "drawer" {
		t.Fatalf("expected PanelZoom=drawer, got %q", gDrawZoom.PanelZoom)
	}
	if !gDrawZoom.DrawerOpen || gDrawZoom.DrawerRect.W != 120 || gDrawZoom.Drawer.ResizeX != -1 || gDrawZoom.Drawer.ResizeY != -1 {
		t.Fatalf("expected full-width zoomed drawer with no resize edge, got open=%v rect=%+v rx=%d ry=%d",
			gDrawZoom.DrawerOpen, gDrawZoom.DrawerRect, gDrawZoom.Drawer.ResizeX, gDrawZoom.Drawer.ResizeY)
	}
	if !gDrawZoom.SidebarRect.Empty() || !gDrawZoom.MainRect.Empty() || !gDrawZoom.TerminalArea.Empty() || len(gDrawZoom.Panes) != 1 || gDrawZoom.Panes[0].ID != state.DockChangesPaneID {
		t.Fatalf("expected sidebar/main hidden and only zoomed dock pane during drawer zoom: sidebar=%+v main=%+v term=%+v panes=%+v",
			gDrawZoom.SidebarRect, gDrawZoom.MainRect, gDrawZoom.TerminalArea, gDrawZoom.Panes)
	}
	txtDraw := screenText(sim)
	if !strings.Contains(txtDraw, "CHANGES ZOOM") || !strings.Contains(txtDraw, "⤡") {
		t.Errorf("expected CHANGES ZOOM badge and unzoom glyph ⤡:\n%s", txtDraw)
	}

	// 4. Mobile (< 80 cols) omits desktop StatusShipRect, SidebarZoomRect, and ignores PanelZoom.
	sim.SetSize(60, 24)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
	if !gMob.IsMobile || !gMob.StatusShipRect.Empty() || gMob.PanelZoom != "" || !gMob.SidebarZoomRect.Empty() {
		t.Fatalf("expected mobile to omit desktop ship pill and panel zoom: mobile=%v ship=%+v pz=%q sbZoom=%+v",
			gMob.IsMobile, gMob.StatusShipRect, gMob.PanelZoom, gMob.SidebarZoomRect)
	}
}

func TestQueuedInboxBadgesAndModalRenderDesktopAndMobile(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.SidebarPanelMode = "split"
	st.ShipVersion = "0.3.16"
	st.CoreVersion = "0.1.23"
	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/ship-herdr",
		Argv:       []string{"agy"},
		Title:      "ship-captain",
		Foreground: &hc.Foreground{Name: "agy"},
		Status:     &hc.Status{State: "idle"},
	}
	ws, _, p1 := st.AddWorkspace("ship-herdr", "/srv/ship-herdr", "", "t1")
	st.QueuedCounts = map[string]int{"t1": 2}
	st.ExpandedWorkspaces[ws.ID] = true

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteForConfig(cfg)
	now := time.Now()

	// 1. Desktop (120x36): [✉ 2] in pane header, SPACES, HERD, and bottom status bar with non-overlapping hitboxes.
	sim.SetSize(120, 36)
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if len(gDesk.PaneInboxHits) != 1 || gDesk.PaneInboxHits[0].TerminalAddr != "t1" {
		t.Fatalf("expected 1 desktop PaneInboxHit for t1, got %+v", gDesk.PaneInboxHits)
	}
	ph := gDesk.PaneInboxHits[0].Rect
	var paneBadge strings.Builder
	for x := ph.X; x < ph.X+ph.W; x++ {
		r, _, _, _ := sim.GetContent(x, ph.Y)
		paneBadge.WriteRune(r)
	}
	if paneBadge.String() != "[✉ 2]" {
		t.Errorf("expected desktop pane inbox badge '[✉ 2]' at %+v, got %q", ph, paneBadge.String())
	}
	if len(gDesk.PaneHeaderHits) == 1 {
		hdr := gDesk.PaneHeaderHits[0].Rect
		if hdr.X+hdr.W > ph.X {
			t.Errorf("PaneHeaderHit %+v overlaps PaneInboxHit %+v", hdr, ph)
		}
	}
	if gDesk.StatusInboxRect.Empty() {
		t.Fatalf("expected non-empty StatusInboxRect on desktop when TotalQueuedCount=2")
	}
	var statusBadge strings.Builder
	for x := gDesk.StatusInboxRect.X; x < gDesk.StatusInboxRect.X+gDesk.StatusInboxRect.W; x++ {
		r, _, _, _ := sim.GetContent(x, gDesk.StatusInboxRect.Y)
		statusBadge.WriteRune(r)
	}
	if strings.TrimSpace(statusBadge.String()) != "[✉ 2]" {
		t.Errorf("expected status inbox pill '[✉ 2]' at %+v, got %q", gDesk.StatusInboxRect, statusBadge.String())
	}
	if len(gDesk.SidebarAgentInboxRects) != 1 || gDesk.SidebarAgentInboxRects[0].Addr != "t1" {
		t.Fatalf("expected 1 HERD SidebarAgentInboxRect for t1, got %+v", gDesk.SidebarAgentInboxRects)
	}
	// Verify SPACES rows also render [✉ 2].
	foundSpacesBadge := false
	for y := gDesk.SidebarWSRect.Y; y < gDesk.SidebarWSRect.Y+gDesk.SidebarWSRect.H; y++ {
		var line strings.Builder
		for x := gDesk.SidebarWSRect.X; x < gDesk.SidebarWSRect.X+gDesk.SidebarWSRect.W; x++ {
			r, _, _, _ := sim.GetContent(x, y)
			line.WriteRune(r)
		}
		if strings.Contains(line.String(), "[✉ 2]") {
			foundSpacesBadge = true
			break
		}
	}
	if !foundSpacesBadge {
		t.Errorf("expected SPACES workspace/tab row to render '[✉ 2]'")
	}

	// 2. Mobile (44x24): unboxed pane header [✉ 2] + non-overlapping PaneHeaderHit (mobile has no desktop status bar).
	sim.SetSize(44, 24)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if !gMob.IsMobile || len(gMob.PaneInboxHits) != 1 {
		t.Fatalf("expected mobile PaneInboxHit, mobile=%v hits=%+v", gMob.IsMobile, gMob.PaneInboxHits)
	}
	if len(gMob.PaneHeaderHits) == 1 && gMob.PaneHeaderHits[0].Rect.X+gMob.PaneHeaderHits[0].Rect.W > gMob.PaneInboxHits[0].Rect.X {
		t.Errorf("mobile PaneHeaderHit %+v overlaps PaneInboxHit %+v", gMob.PaneHeaderHits[0].Rect, gMob.PaneInboxHits[0].Rect)
	}
	mph := gMob.PaneInboxHits[0].Rect
	var mobPaneBadge strings.Builder
	for x := mph.X; x < mph.X+mph.W; x++ {
		r, _, _, _ := sim.GetContent(x, mph.Y)
		mobPaneBadge.WriteRune(r)
	}
	if mobPaneBadge.String() != "[✉ 2]" {
		t.Errorf("expected mobile pane inbox badge '[✉ 2]' at %+v, got %q", mph, mobPaneBadge.String())
	}

	// 3. Ship Menu (desktop & mobile) includes menu:inbox with queued badge.
	for _, mobile := range []bool{false, true} {
		items := BuildShipMenuItemsForViewport(st, mobile)
		found := false
		for _, it := range items {
			if it.ID == "menu:inbox" {
				found = true
				if it.Badge != "[✉ 2]" || !it.BadgeDanger {
					t.Errorf("mobile=%v: expected menu:inbox badge '[✉ 2]' danger=true, got %+v", mobile, it)
				}
			}
		}
		if !found {
			t.Errorf("mobile=%v: missing menu:inbox in Ship Menu", mobile)
		}
	}

	// 4. Pane Menu (ModalPaneList): shows pane:inbox when queued AND never drops pane:close on 36w/66w/100w!
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Title: "Panes", Selected: 0}
	for _, w := range []int{100, 66, 36} {
		sim.SetSize(w, 24)
		gP := Render(sim, st, mapVT{}, cfg, pal, km, now)
		hasInbox, hasClose := false, false
		for _, b := range gP.Modal.Buttons {
			if b.ID == "pane:inbox" {
				hasInbox = true
			}
			if b.ID == "pane:close" {
				hasClose = true
			}
		}
		if !hasInbox || !hasClose {
			t.Errorf("ModalPaneList width=%d: want pane:inbox=%v and pane:close=%v, buttons=%+v", w, hasInbox, hasClose, gP.Modal.Buttons)
		}
	}

	// 5. ModalInbox desktop (120x36) & mobile (44x24 & 36x24): rows + all 5 action buttons fit cleanly!
	st.Modal = &state.ModalState{
		Kind:  state.ModalInbox,
		Title: "Queued Messages",
		Inbox: &state.InboxModalState{
			Items: []state.QueuedInboxItem{
				{
					ID:               "q1",
					Target:           "t1",
					TargetLabel:      "ship-captain",
					Sender:           "t7p",
					SenderLabel:      "ship-dev",
					Text:             "hello test world — wrapped preview line for ModalInbox verification",
					QueuedAt:         now.Add(-20 * time.Second),
					HoldReason:       "unsent slash command on prompt — manual admit required",
					NeedsManualAdmit: true,
				},
				{
					ID:          "q2",
					Target:      "t1",
					TargetLabel: "ship-captain",
					Sender:      "t7q",
					SenderLabel: "ship-reviewer",
					Text:        "second queued item",
					QueuedAt:    now.Add(-5 * time.Second),
					HoldReason:  "queued behind earlier message",
				},
			},
		},
	}
	for _, sz := range [][2]int{{120, 36}, {44, 24}, {36, 24}} {
		sim.SetSize(sz[0], sz[1])
		gInb := Render(sim, st, mapVT{}, cfg, pal, km, now)
		if len(gInb.Modal.Rows) != 2 {
			t.Errorf("ModalInbox %dx%d: expected 2 hit rows, got %d", sz[0], sz[1], len(gInb.Modal.Rows))
		}
		wantBtns := []string{"inbox:deliver", "inbox:deliver_all", "inbox:copy", "inbox:discard", "close"}
		for _, wantID := range wantBtns {
			found := false
			for _, b := range gInb.Modal.Buttons {
				if b.ID == wantID {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("ModalInbox %dx%d: missing button %q in %+v", sz[0], sz[1], wantID, gInb.Modal.Buttons)
			}
		}
	}

	// 6. Empty ModalInbox renders cleanly with close chip.
	st.QueuedCounts = nil
	st.Modal = &state.ModalState{Kind: state.ModalInbox, Title: "Queued Messages", Inbox: &state.InboxModalState{}}
	sim.SetSize(100, 30)
	gEmpty := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if len(gEmpty.Modal.Rows) != 0 || len(gEmpty.Modal.Buttons) == 0 {
		t.Errorf("expected empty ModalInbox with 0 rows and close button, got rows=%d btns=%+v", len(gEmpty.Modal.Rows), gEmpty.Modal.Buttons)
	}
	_ = p1
}

// gh#69: Tab bar Zen Mode zoom button (TabZoomRect ⤢/⤡ beside [+]) and desktop SHIP menu
// Agent Board item #6 (with live attention badge and collision-free shifted hotkeys).
func TestTabZoomRectAndDesktopShipMenuBoard(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	st := state.NewAppState()
	st.CoreConnected = true
	st.SidebarVisible = true
	st.ShipVersion = "0.3.16"
	st.CoreVersion = "0.1.23"
	st.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "live",
		Cwd:        "/srv/ship-herdr",
		Argv:       []string{"claude"},
		Foreground: &hc.Foreground{Name: "claude"},
		Status:     &hc.Status{State: "blocked", Message: "Needs approval"},
	}
	st.AddWorkspace("ship-herdr", "/srv/ship-herdr", "", "t1")

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteForConfig(cfg)
	now := time.Now()

	// 1. Desktop normal mode renders ⤢ TabZoomRect right beside NewTabRect [+].
	sim.SetSize(120, 32)
	gDesk := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if gDesk.TabZoomRect.Empty() {
		t.Fatalf("expected non-empty desktop TabZoomRect beside NewTabRect=%+v", gDesk.NewTabRect)
	}
	if gDesk.TabZoomRect.X != gDesk.NewTabRect.X+gDesk.NewTabRect.W+1 || gDesk.TabZoomRect.Y != gDesk.NewTabRect.Y || gDesk.TabZoomRect.W != 3 {
		t.Fatalf("expected TabZoomRect 3 cols wide right beside NewTabRect: new=%+v zoom=%+v", gDesk.NewTabRect, gDesk.TabZoomRect)
	}
	rZoom, _, _, _ := sim.GetContent(gDesk.TabZoomRect.X+1, gDesk.TabZoomRect.Y)
	if rZoom != '⤢' {
		t.Errorf("expected '⤢' in TabZoomRect when ZenMode=false, got %q", rZoom)
	}

	// 2. When ZenMode=true, TabZoomRect renders highlighted '⤡'.
	st.ZenMode = true
	gZen := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if gZen.TabZoomRect.Empty() {
		t.Fatalf("expected TabZoomRect present in ZenMode")
	}
	rUnzoom, _, _, _ := sim.GetContent(gZen.TabZoomRect.X+1, gZen.TabZoomRect.Y)
	if rUnzoom != '⤡' {
		t.Errorf("expected '⤡' in TabZoomRect when ZenMode=true, got %q", rUnzoom)
	}
	st.ZenMode = false

	// 3. Mobile (< 80 cols) omits TabZoomRect cleanly.
	sim.SetSize(48, 24)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, now)
	if !gMob.IsMobile || !gMob.TabZoomRect.Empty() {
		t.Errorf("expected mobile to omit TabZoomRect, mobile=%v rect=%+v", gMob.IsMobile, gMob.TabZoomRect)
	}

	// 4. Desktop SHIP menu includes Agent Board (menu:board) as NAVIGATE #6 with live attention
	//    badge, and all hotkeys across desktop & mobile are unique with zero collisions.
	for _, mobile := range []bool{false, true} {
		items := BuildShipMenuItemsForViewport(st, mobile)
		seenHK := make(map[rune]string, len(items))
		for _, it := range items {
			if it.Hotkey == 0 {
				continue
			}
			if prev, dup := seenHK[it.Hotkey]; dup {
				t.Errorf("mobile=%v: duplicate Ship Menu hotkey %q on %s and %s", mobile, it.Hotkey, prev, it.ID)
			}
			seenHK[it.Hotkey] = it.ID
		}
		if !mobile {
			if len(items) < 6 || items[5].ID != "menu:board" || items[5].Section != "NAVIGATE" || items[5].Hotkey != '6' {
				t.Fatalf("expected desktop Ship Menu item #6 to be NAVIGATE menu:board (hotkey '6'), got %+v", items)
			}
			if items[5].Badge != "1" || !items[5].BadgeDanger {
				t.Errorf("expected desktop menu:board attention badge '1' danger=true, got %+v", items[5])
			}
		}
	}
}

func TestStatusBarOmitsWidgetChipsAndPreservesRightStatusAndAlerts(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.ShipVersion = "0.3.17"
	st.CoreConnected = false
	st.Reconnecting = true
	st.ReconnectAttempt = 3
	st.Update = &state.UpdateNotice{HasUpdate: true, LatestVersion: "0.4.0"}
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo"}
	st.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/repo", Status: &hc.Status{State: "blocked"}}
	st.AddWorkspace("repo", "/srv/repo", "", "t1")
	tab := st.CurrentTab()
	st.SplitFocusedPane(layout.SplitVertical, "t2")
	tab.Broadcast = true
	st.Notifications = []state.Notification{{
		Target:  state.PaneLocation{TerminalAddr: "t3"},
		Summary: "t3: blocked",
		Read:    false,
	}}
	st.QueuedCounts = map[string]int{"t1": 2}

	for _, w := range []int{80, 86, 90, 100, 109, 120, 160} {
		sim.SetSize(w, 30)
		g := Render(sim, st, mapVT{}, cfg, pal, km, time.Now())
		var row strings.Builder
		for x := 0; x < w; x++ {
			r, _, _, _ := sim.GetContent(x, g.StatusBarRect.Y)
			row.WriteRune(r)
		}
		line := row.String()
		for _, want := range []string{"SHIP", "KEYS", "hc reconnecting (#3)…", "↑0.4.0", "ship 0.3.17", "SYNC (2)", "[✉ 2]"} {
			if !strings.Contains(line, want) {
				t.Errorf("W=%d: status bar missing %q:\n%q", w, want, line)
			}
		}
		for _, unwanted := range []string{"▤ Spaces", "✦ Herd", "⊞ Files", "⎇ Changes", "▦ Board", "▤S", "✦H", "⊞F", "⎇C", "▦B"} {
			if strings.Contains(line, unwanted) {
				t.Errorf("W=%d: status bar must not render redundant widget chip %q:\n%q", w, unwanted, line)
			}
		}
		if w >= 100 && !strings.Contains(line, "t3") {
			t.Errorf("W=%d: status bar missing unread alert summary:\n%q", w, line)
		}
	}
}
