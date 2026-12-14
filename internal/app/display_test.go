package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

func TestParseDisplayRepliesAndIncompleteTail(t *testing.T) {
	chunks := [][]byte{
		[]byte("\x1b]10;rgb:c0c0/ca"),
		[]byte("ca/f5f5\x1b"), // split ST (\x1b followed by \\ in next chunk)
		[]byte("\\\x1b]11;rgb:1a/1b/26\x07\x1b]12;rgb:f/0/a\x1b\\"),
		[]byte("\x1b[6;18;"),
		[]byte("9t\x1b[?62;22c"),
	}

	var facts hc.Display
	var carry []byte
	done := false
	for _, ch := range chunks {
		carry = append(carry, ch...)
		cut := incompleteDisplayTail(carry)
		if cut > 0 {
			if ParseDisplayReplies(carry[:cut], &facts) {
				done = true
			}
			carry = append(carry[:0], carry[cut:]...)
		}
	}
	if !done {
		t.Fatalf("expected DA1 sentinel to set done=true")
	}
	if facts.Fg == nil || *facts.Fg != "#c0caf5" {
		t.Errorf("fg = %v, want #c0caf5", facts.Fg)
	}
	if facts.Bg == nil || *facts.Bg != "#1a1b26" {
		t.Errorf("bg = %v, want #1a1b26", facts.Bg)
	}
	if facts.Cursor == nil || *facts.Cursor != "#ff00aa" {
		t.Errorf("cursor = %v, want #ff00aa", facts.Cursor)
	}
	if facts.Cell == nil || *facts.Cell != [2]uint32{9, 18} {
		t.Errorf("cell = %v, want [9 18]", facts.Cell)
	}
}

func TestParseHostDisplayRepliesKittyProbeAndSplitAPC(t *testing.T) {
	// 1. Kitty Graphics OK reply (ST) + XTVERSION DCS split right before '\\' alongside OSC + CSI 16t + DA1.
	chunksST := [][]byte{
		[]byte("\x1b]10;rgb:c0/ca/f5\x1b\\\x1b[6;20;10t\x1b_Gi=31337;OK\x1b"),
		[]byte("\\\x1bP>|ghostty 1.1.3\x1b"),
		[]byte("\\\x1b[?62;22c"),
	}
	var infoST HostDisplayInfo
	var carry []byte
	done := false
	for _, ch := range chunksST {
		carry = append(carry, ch...)
		cut := incompleteDisplayTail(carry)
		if cut > 0 {
			if ParseHostDisplayReplies(carry[:cut], &infoST) {
				done = true
			}
			carry = append(carry[:0], carry[cut:]...)
		}
	}
	if !done || !infoST.KittyQueryOK || infoST.HostVersion != "ghostty 1.1.3" {
		t.Fatalf("expected done=true, KittyQueryOK=true, HostVersion=ghostty 1.1.3, got done=%v info=%+v", done, infoST)
	}
	if infoST.Display.Cell == nil || *infoST.Display.Cell != [2]uint32{10, 20} {
		t.Fatalf("cell = %v, want [10 20]", infoST.Display.Cell)
	}

	// 2. BEL-terminated Kitty Graphics OK reply + local shm probe (i=31338;OK) are detected.
	var infoBEL HostDisplayInfo
	if !ParseHostDisplayReplies([]byte("\x1b_Gi=31337;OK\x07\x1b_Gi=31338;OK\x1b\\\x1b[?62;22c"), &infoBEL) || !infoBEL.KittyQueryOK || !infoBEL.KittyShmOK {
		t.Fatalf("expected KittyQueryOK=true and KittyShmOK=true, got %+v", infoBEL)
	}

	// 2b. ENOENT on shm probe (e.g. remote SSH session) keeps KittyShmOK=false while KittyQueryOK=true.
	var infoShmFail HostDisplayInfo
	if !ParseHostDisplayReplies([]byte("\x1b_Gi=31337;OK\x1b\\\x1b_Gi=31338;ENOENT:no such file\x1b\\\x1b[?62;22c"), &infoShmFail) || !infoShmFail.KittyQueryOK || infoShmFail.KittyShmOK {
		t.Fatalf("expected KittyQueryOK=true, KittyShmOK=false on ENOENT, got %+v", infoShmFail)
	}

	// 3. Non-supporting host (DA1 only, no APC G reply) reports KittyQueryOK=false.
	var infoNoGfx HostDisplayInfo
	if !ParseHostDisplayReplies([]byte("\x1b[?62;22c"), &infoNoGfx) || infoNoGfx.KittyQueryOK {
		t.Fatalf("expected KittyQueryOK=false when only DA1 arrives, got %+v", infoNoGfx)
	}

	// 4. M2 U=1 host gating: Ghostty & Kitty pass (via XTVERSION or env), Konsole/WezTerm/unknown are gated off.
	if !HostSupportsKittyUnicodePlaceholders("ghostty 1.1.3", "", "", "") {
		t.Errorf("expected Ghostty XTVERSION accepted even without env vars (SSH case)")
	}
	if !HostSupportsKittyUnicodePlaceholders("kitty(0.40.0)", "", "", "") {
		t.Errorf("expected Kitty XTVERSION accepted")
	}
	if !HostSupportsKittyUnicodePlaceholders("", "ghostty", "xterm-256color", "") {
		t.Errorf("expected TERM_PROGRAM=ghostty fallback accepted when XTVERSION empty")
	}
	if HostSupportsKittyUnicodePlaceholders("WezTerm 20240203", "ghostty", "xterm-ghostty", "") {
		t.Errorf("expected non-Ghostty/Kitty XTVERSION rejected even if stale env vars present")
	}
	if HostSupportsKittyUnicodePlaceholders("Konsole 24.08", "", "", "") {
		t.Errorf("expected Konsole XTVERSION rejected")
	}
}

func TestDisplayFactsForPalette(t *testing.T) {
	hostFg := "#eeeeee"
	hostBg := "#121314"
	hostCur := "#ffaa00"
	hostCell := [2]uint32{10, 20}
	host := hc.Display{Fg: &hostFg, Bg: &hostBg, Cursor: &hostCur, Cell: &hostCell}

	// 1. Named dark theme uses palette tokens and preserves probed cell size.
	dark := DisplayFactsForPalette(config.PaletteByName("tokyo_night"), host)
	if dark.Fg == nil || dark.Bg == nil || dark.Cursor == nil {
		t.Fatalf("expected full fg/bg/cursor for tokyo_night, got %+v", dark)
	}
	if *dark.Bg == hostBg {
		t.Errorf("expected tokyo_night bg to override host bg, got %q", *dark.Bg)
	}
	if dark.Cell == nil || *dark.Cell != hostCell {
		t.Errorf("expected host cell size preserved, got %v", dark.Cell)
	}

	// 2. Named light theme produces light bg distinct from dark theme.
	light := DisplayFactsForPalette(config.PaletteByName("catppuccin_latte"), host)
	if light.Bg == nil || *light.Bg == *dark.Bg {
		t.Fatalf("expected light theme bg distinct from dark theme (light=%v dark=%v)", light.Bg, dark.Bg)
	}
	if displayEqual(dark, light) {
		t.Errorf("expected displayEqual(dark, light) == false")
	}

	// 3. "terminal" theme falls back cleanly to probed outer host terminal colors.
	termDisp := DisplayFactsForPalette(config.PaletteByName("terminal"), host)
	if !displayEqual(termDisp, host) {
		t.Errorf("terminal theme facts = %+v, want host %+v", termDisp, host)
	}
}

func TestSwitchToTerminalThemeRefreshesStaleOmarchyHostDisplay(t *testing.T) {
	stateDir := t.TempDir()
	themeDir := filepath.Join(stateDir, "omarchy", "current", "theme")
	if err := os.MkdirAll(themeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("XDG_STATE_HOME", stateDir)

	// Start with Omarchy on dark theme while ship runs on named theme "tokyo_night".
	if err := os.WriteFile(filepath.Join(stateDir, "omarchy", "current", "theme.name"), []byte("tokyo-night\n"), 0o644); err != nil {
		t.Fatalf("write theme.name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(themeDir, "colors.toml"), []byte("foreground = \"#c0caf5\"\nbackground = \"#1a1b26\"\naccent = \"#7aa2f7\"\n"), 0o644); err != nil {
		t.Fatalf("write dark colors.toml: %v", err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()

	staleFg, staleBg := "#c0caf5", "#1a1b26"
	cell := [2]uint32{9, 18}
	a := New(sim, nil, Options{
		ThemeOverride: "tokyo_night",
		HostDisplay:   hc.Display{Fg: &staleFg, Bg: &staleBg, Cell: &cell},
	})

	// Omarchy switches to a light theme while ship is still on "tokyo_night".
	if err := os.WriteFile(filepath.Join(stateDir, "omarchy", "current", "theme.name"), []byte("flexoki-light\n"), 0o644); err != nil {
		t.Fatalf("write light theme.name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(themeDir, "colors.toml"), []byte("foreground = \"#100f0f\"\nbackground = \"#fffcf0\"\naccent = \"#205ea6\"\n"), 0o644); err != nil {
		t.Fatalf("write light colors.toml: %v", err)
	}

	// User switches ship to theme="terminal" (Settings / Palette / reloadConfig path).
	a.cfg.Theme = "terminal"
	a.palette = config.PaletteForConfig(a.cfg)
	a.omarchyThemeSig = config.OmarchyThemeSignature()
	a.syncDisplayFacts()

	got := a.currentDisplayFacts()
	if got.Bg == nil || *got.Bg == staleBg {
		t.Fatalf("expected refreshed light Omarchy bg on switch to terminal theme, got %v (stale was %q)", got.Bg, staleBg)
	}
	if got.Cell == nil || *got.Cell != cell {
		t.Errorf("expected probed host cell %v preserved across Omarchy refresh, got %v", cell, got.Cell)
	}
}

func TestDecMode2031EndToEndWithHerdrCore(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc not on PATH; skipping DEC mode 2031 integration test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-2031-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("m2031-%d", time.Now().UnixNano()%100000)
	env := []string{
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
		"HC_SESSION=" + session,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{HCBinary: hcPath, Session: session, ExtraEnv: env})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() {
		_ = client.Close()
		stopCmd := exec.Command(hcPath, "core", "stop")
		stopCmd.Env = append(os.Environ(), env...)
		_ = stopCmd.Run()
	}()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	cfgPath := filepath.Join(tmpDir, "ship-config.toml")
	if err := os.WriteFile(cfgPath, []byte("theme = \"tokyo_night\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	a := New(sim, client, Options{
		ConfigPath: cfgPath,
		InitialCwd: tmpDir,
	})
	runCtx, runCancel := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() { doneCh <- a.Run(runCtx) }()
	defer func() {
		runCancel()
		<-doneCh
	}()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}

	// Wait until App has bootstrapped its initial workspace & pane.
	waitFor("initial workspace", func() bool {
		okCh := make(chan bool, 1)
		a.post(func() {
			ws, tab, p := a.state.FocusedPane()
			okCh <- ws != nil && tab != nil && p != nil
		})
		return <-okCh
	})

	// Launch a terminal that subscribes to DEC Mode 2031, queries ?996n, and records all incoming replies.
	repliesPath := filepath.Join(tmpDir, "replies.bin")
	script := fmt.Sprintf(
		"stty raw -echo; printf '\\033[?2031h'; printf '\\033[?996n'; echo READY_2031; cat > %q",
		repliesPath,
	)

	spawnCh := make(chan string, 1)
	a.post(func() {
		ws, tab, _ := a.state.FocusedPane()
		term, err := a.spawnTerminalFor(runCtx, tmpDir, "", ws.SourceSpaceID, tab.SourceTabID, []string{"sh", "-c", script}, "", 80, 24)
		if err != nil {
			spawnCh <- "ERR:" + err.Error()
			return
		}
		a.state.SplitFocusedPane(layout.SplitVertical, term.Address)
		a.recomputeAndSync(runCtx)
		spawnCh <- term.Address
	})
	addr := <-spawnCh
	if strings.HasPrefix(addr, "ERR:") {
		t.Fatalf("spawn failed: %s", addr)
	}

	readReplies := func() []byte {
		b, _ := os.ReadFile(repliesPath)
		return b
	}

	// 1. Initial dark theme (tokyo_night) -> CSI ? 996 n answered with \x1b[?997;1n AND PaneVT tracks Mode 2031.
	waitFor("initial dark 997;1n reply and PaneVT Mode 2031", func() bool {
		if !bytes.Contains(readReplies(), []byte("\x1b[?997;1n")) {
			return false
		}
		resCh := make(chan bool, 1)
		a.post(func() {
			a.runtimesMu.RLock()
			defer a.runtimesMu.RUnlock()
			for _, rt := range a.runtimes {
				if rt != nil && rt.addr == addr && rt.stream != nil && rt.vt != nil && rt.vt.ColorSchemeUpdatesEnabled() {
					resCh <- true
					return
				}
			}
			resCh <- false
		})
		return <-resCh
	})

	// 2. Switch SHIP to light theme (catppuccin_latte) -> idle program immediately receives \x1b[?997;2n.
	a.post(func() {
		a.cfg.Theme = "catppuccin_latte"
		a.palette = config.PaletteForConfig(a.cfg)
		a.syncDisplayFacts()
	})
	waitFor("light Mode 2031 report \\x1b[?997;2n", func() bool {
		return bytes.Contains(readReplies(), []byte("\x1b[?997;2n"))
	})

	// 3. Re-syncing identical palette sends NO duplicate notification.
	beforeLen := len(readReplies())
	a.post(func() { a.syncDisplayFacts() })
	time.Sleep(150 * time.Millisecond)
	if gotLen := len(readReplies()); gotLen != beforeLen {
		t.Fatalf("expected no duplicate Mode 2031 report on unchanged palette: before=%d after=%d (%q)", beforeLen, gotLen, readReplies())
	}

	// 4. Switch back to dark theme (catppuccin) -> idle program receives trailing \x1b[?997;1n.
	a.post(func() {
		a.cfg.Theme = "catppuccin"
		a.palette = config.PaletteForConfig(a.cfg)
		a.syncDisplayFacts()
	})
	waitFor("dark Mode 2031 report after light->dark switch", func() bool {
		return bytes.HasSuffix(readReplies(), []byte("\x1b[?997;1n")) && bytes.Contains(readReplies(), []byte("\x1b[?997;2n"))
	})
}
