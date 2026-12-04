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
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func simText(s tcell.SimulationScreen) string {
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

func startTestAppRun(t *testing.T, a *App, ctx context.Context, cancel context.CancelFunc) (<-chan error, func()) {
	t.Helper()
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		errCh <- a.Run(ctx)
	}()
	return errCh, func() {
		t.Helper()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("a.Run did not exit within 5s after cancel")
		}
	}
}

func TestAppEndToEndWithLiveHerdrCore(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping end-to-end test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-app-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("sa%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() {
			ch <- simText(sim)
		})
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- fn(a.State())
		})
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}

	// Wait for initial workspace and rendered frame.
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	waitFor("initial workspace rendered", func() bool {
		return strings.Contains(readScreen(), "SPACES")
	})

	// Split vertically via prefix+v.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)

	waitFor("2 panes after split", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.Layout.PaneCount() == 2
		})
	})

	// Enter Copy Mode via prefix+[ and exit via Esc.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '[', tcell.ModNone)
	waitFor("copy mode active", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeCopy
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("normal mode after copy mode", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeNormal
		})
	})

	// Open Help modal via prefix+? then close with Esc.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '?', tcell.ModShift)
	waitFor("help modal rendered", func() bool {
		return strings.Contains(readScreen(), "Keybindings")
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)

	// Detach cleanly via prefix+q.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}

	// Verify terminals stayed alive in herdr-core after detaching!
	listRes, err := client.ListTerminals(ctx, hc.ListParams{})
	if err != nil {
		t.Fatalf("ListTerminals after detach: %v", err)
	}
	if len(listRes.Terminals) < 2 {
		t.Fatalf("expected >= 2 live terminals kept alive after detach, got %d", len(listRes.Terminals))
	}
}

func TestAppInheritsHerdrAppTabNamesAndLiveRenames(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping end-to-end test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-ha-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("ha%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	// Seed a live terminal and a herdr-app layout doc BEFORE launching ship.
	term, err := client.RunTerminal(ctx, hc.RunParams{
		Cwd:  tmpDir,
		Size: &hc.InitialSize{Cols: 80, Rows: 24},
	})
	if err != nil {
		t.Fatalf("RunTerminal: %v", err)
	}

	haDoc := state.HerdrAppDoc{
		Spaces: []state.HerdrAppSpace{
			{
				ID:     "sp-deck",
				Name:   "Ship Deck",
				Folder: tmpDir,
				Tabs: []state.HerdrAppTab{
					{
						ID:   "tb-bridge",
						Name: "Bridge Controls",
						Root: &state.HerdrAppNode{
							ID:      "p-1",
							Type:    "block",
							Content: &state.HerdrAppContent{Terminal: term.Address},
						},
					},
				},
			},
		},
	}
	docVer, err := client.DocSet(ctx, state.HerdrAppDocName, haDoc, 0, "")
	if err != nil {
		t.Fatalf("DocSet herdr-app: %v", err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() { ch <- simText(sim) })
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	waitFor("inherited herdr-app workspace and tab name", func() bool {
		scr := readScreen()
		return strings.Contains(scr, "Ship Deck") && strings.Contains(scr, "Bridge Controls")
	})

	// Update herdr-app doc live (simulating a rename in herdr-app) and confirm live sync.
	haDoc.Spaces[0].Tabs[0].Name = "Engine Room"
	if _, err := client.DocSet(ctx, state.HerdrAppDocName, haDoc, docVer, ""); err != nil {
		t.Fatalf("DocSet rename herdr-app: %v", err)
	}

	waitFor("live tab rename synced from herdr-app doc event", func() bool {
		return strings.Contains(readScreen(), "Engine Room")
	})

	// Detach cleanly.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func startIsolatedHC(t *testing.T, prefix string) (hcPath, tmpDir, session, sockPath string, env []string) {
	t.Helper()
	var err error
	hcPath, err = exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping live integration test")
	}
	tmpDir, err = os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session = fmt.Sprintf("%s%d", strings.TrimRight(prefix, "-"), os.Getpid())
	sockPath = filepath.Join(tmpDir, "s.sock")
	env = []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})
	return
}

func TestAppInteropLabelsLiveAdoptionSubAgentsAndReconnect(t *testing.T) {
	hcPath, tmpDir, session, sockPath, env := startIsolatedHC(t, "sh-io-")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() { ch <- simText(sim) })
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	// 1. Verify Option B labels (herdr.space, herdr.tab, herdr.seen=0) and `where` label on initial terminal.
	var firstAddr, firstSpaceID string
	waitFor("initial workspace and where label synced", func() bool {
		var ok bool
		readState(func(st *state.AppState) bool {
			ws, _, p := st.FocusedPane()
			if ws == nil || p == nil {
				return false
			}
			firstAddr = p.TerminalAddr
			firstSpaceID = ws.SourceSpaceID
			term := st.Terminals[firstAddr]
			if term == nil || term.Labels == nil {
				return false
			}
			ok = term.Labels["herdr.seen"] == "0" &&
				term.Labels["herdr.space"] != "" &&
				term.Labels["herdr.tab"] != "" &&
				strings.Contains(term.Labels["where"], " / 1")
			return ok
		})
		return ok
	})

	// 2. Switch sidebar to Herd tab & toggle pin via ctrl+b * -> writes herdr.pinned=1 to core and renders ★ in sidebar.
	a.post(func() {
		a.state.SidebarActiveTab = 1
		a.renderNow()
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '*', tcell.ModShift)
	waitFor("pinned label reflected in core and UI", func() bool {
		if !strings.Contains(readScreen(), "PINNED (1)") {
			return false
		}
		term, err := a.currentClient().GetTerminal(ctx, firstAddr)
		return err == nil && term.Labels["herdr.pinned"] == "1"
	})

	// 3. Emit OSC 7501 working -> done on firstAddr so turn increments to 1, and confirm ship raises herdr.seen=1.
	_ = a.currentClient().SendTerminal(ctx, firstAddr, "printf '\\033]7501;app=claude:state=working\\033\\\\\\033]7501;app=claude:state=done\\033\\\\'\n", true)
	waitFor("herdr.seen raised to 1 on visible finished turn", func() bool {
		term, err := a.currentClient().GetTerminal(ctx, firstAddr)
		return err == nil && term.Turn >= 1 && term.Labels["herdr.seen"] == fmt.Sprintf("%d", term.Turn)
	})

	// 4. Mark unread via ctrl+b u -> lowers herdr.seen to turn-1 and does not immediately undo while visible.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	waitFor("herdr.seen lowered to turn-1 on mark unread", func() bool {
		term, err := a.currentClient().GetTerminal(ctx, firstAddr)
		return err == nil && term.Turn >= 1 && term.Labels["herdr.seen"] == fmt.Sprintf("%d", term.Turn-1)
	})

	// 5. Live adoption: spawn a new terminal externally with matching herdr.space -> adopted into a new tab without stealing focus!
	adoptedTerm, err := a.currentClient().RunTerminal(ctx, hc.RunParams{
		Cwd:    tmpDir,
		Labels: map[string]string{"herdr.space": firstSpaceID, "where": filepath.Base(tmpDir) + " / LiveTab"},
		Size:   &hc.InitialSize{Cols: 80, Rows: 24},
	})
	if err != nil {
		t.Fatalf("RunTerminal live-adopt: %v", err)
	}
	waitFor("live adoption of herdr.space terminal without stealing focus", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			if ws == nil || len(ws.Tabs) < 2 || ws.ActiveTab != 0 {
				return false
			}
			_, _, found := st.FindPaneByTerminal(adoptedTerm.Address)
			return found
		})
	})

	// 6. Sub-agent hierarchy: spawn a child terminal with Parent=firstAddr -> nested in sidebar with `└ `.
	subTerm, err := a.currentClient().RunTerminal(ctx, hc.RunParams{
		Cwd:    tmpDir,
		Parent: firstAddr,
		Name:   "helper-bot",
		Size:   &hc.InitialSize{Cols: 80, Rows: 24},
	})
	if err != nil {
		t.Fatalf("RunTerminal sub-agent: %v", err)
	}
	waitFor("nested sub-agent rendered under parent in sidebar", func() bool {
		scr := readScreen()
		return strings.Contains(scr, "└ ") && strings.Contains(scr, "helper-bot")
	})
	// Verify sub-agent inherited parent's `where` label.
	waitFor("sub-agent inherited parent's where label", func() bool {
		term, err := a.currentClient().GetTerminal(ctx, subTerm.Address)
		return err == nil && strings.Contains(term.Labels["where"], " / 1")
	})

	// 7. Auto-reconnect: forcibly drop the underlying client transport (simulating core restart / disconnect)
	// and verify ship automatically reconnects, re-subscribes, and keeps working!
	_ = sockPath
	oldClient := a.currentClient()
	_ = oldClient.Close()

	waitFor("auto-reconnect to herdr-core after disconnect", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.CoreConnected && !st.Reconnecting && a.currentClient() != oldClient && a.currentClient() != nil
		})
	})

	// Verify the reconnected client is live and interactive by opening a split or listing terminals.
	if res, err := a.currentClient().ListTerminals(ctx, hc.ListParams{}); err != nil || len(res.Terminals) < 3 {
		t.Fatalf("expected live reconnected client with >=3 terminals, err=%v count=%d", err, len(res.Terminals))
	}

	// Clean detach via ctrl+b q.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestNoDuplicateAttachOnRapidRecomputeAndTypedEcho(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-dup-")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	// Hammer recomputeAndSync / resizes immediately at startup to provoke any concurrent-attach race.
	for i := 0; i < 6; i++ {
		w := 120 + (i % 2)
		sim.SetSize(w, 36)
		a.post(func() { a.recomputeAndSync(ctx) })
	}

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() { ch <- simText(sim) })
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	// Wait until the focused pane has an attached stream.
	deadline := time.Now().Add(6 * time.Second)
	attached := false
	for time.Now().Before(deadline) {
		ch := make(chan bool, 1)
		a.post(func() {
			_, _, pane := a.state.FocusedPane()
			if pane == nil {
				ch <- false
				return
			}
			a.runtimesMu.RLock()
			rt := a.runtimes[pane.ID]
			ok := rt != nil && rt.stream != nil && !rt.attaching
			a.runtimesMu.RUnlock()
			ch <- ok
		})
		if <-ch {
			attached = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !attached {
		t.Fatalf("pane never attached")
	}

	// Type a distinct token and verify it is NOT echoed with doubled characters (e.g. "eeccchhhoo").
	const cmd = "echo SHIPUNIQUE42"
	for _, r := range cmd {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	deadline = time.Now().Add(5 * time.Second)
	var finalScreen string
	for time.Now().Before(deadline) {
		finalScreen = readScreen()
		if strings.Contains(finalScreen, "SHIPUNIQUE42") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !strings.Contains(finalScreen, "SHIPUNIQUE42") {
		t.Fatalf("typed command output never appeared; screen:\n%s", finalScreen)
	}
	if strings.Contains(finalScreen, "SSHHIIPP") || strings.Contains(finalScreen, "eecchhoo") {
		t.Fatalf("detected duplicated echo characters in PaneVT!\nscreen:\n%s", finalScreen)
	}

	// Detach cleanly.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestAppLauncherFocusWindowAlertsAndShiftEnterLive(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-erg-")

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	defer a.CloseClient()

	type alertEvent struct {
		mode  string
		bell  bool
		title string
		body  string
	}
	alerts := make(chan alertEvent, 8)
	a.alertFn = func(mode string, bell bool, _ tcell.Screen, title, body string) {
		alerts <- alertEvent{mode: mode, bell: bell, title: title, body: body}
	}

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() { ch <- simText(sim) })
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	// Wait for initial pane to attach.
	waitFor("initial pane attached", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p == nil {
				ch <- false
				return
			}
			a.runtimesMu.RLock()
			rt := a.runtimes[p.ID]
			ok := rt != nil && rt.stream != nil && !rt.attaching
			a.runtimesMu.RUnlock()
			ch <- ok
		})
		return <-ch
	})

	// 1. Open Quick Agent Launcher via ctrl+b A, then launch Terminal (row 0) via Enter.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'A', tcell.ModShift)
	waitFor("launcher modal rendered", func() bool {
		return strings.Contains(readScreen(), "Launch Agent / Terminal")
	})
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("launcher opened second tab and closed modal", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return st.Modal == nil && ws != nil && len(ws.Tabs) == 2
		})
	})

	// 2. Click tab-bar '+' button -> opens Quick Agent Launcher (herdr-app parity), close with Esc.
	var plusX, plusY int
	waitFor("tab-bar + geometry ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			r := a.geom.NewTabRect
			if r.W > 0 && r.H > 0 {
				plusX, plusY = r.X, r.Y
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	sim.InjectMouse(plusX, plusY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(plusX, plusY, tcell.ButtonNone, tcell.ModNone)
	waitFor("tab-bar + click opens launcher modal", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalLauncher
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("launcher modal closed on Esc", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal == nil })
	})

	// Wait for active tab's pane stream to attach.
	var activeAddr string
	waitFor("second tab pane attached", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p == nil {
				ch <- false
				return
			}
			activeAddr = p.TerminalAddr
			a.runtimesMu.RLock()
			rt := a.runtimes[p.ID]
			ok := rt != nil && rt.stream != nil && !rt.attaching
			a.runtimesMu.RUnlock()
			ch <- ok
		})
		return <-ch
	})

	// 3. Window focus tracking: blur terminal window -> OSC 7501 working->done fires host alert AND keeps herdr.seen=0.
	_ = sim.PostEvent(tcell.NewEventFocus(false))
	waitFor("window focus state became false", func() bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- !a.windowFocused })
		return <-ch
	})

	_ = a.currentClient().SendTerminal(ctx, activeAddr, "printf '\\033]7501;app=claude:state=working\\033\\\\\\033]7501;app=claude:state=done\\033\\\\'\n", true)

	select {
	case ev := <-alerts:
		if ev.body != "done" || ev.mode != "auto" || ev.bell {
			t.Fatalf("unexpected host alert: %+v", ev)
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("expected host alert while terminal window unfocused")
	}

	term, err := a.currentClient().GetTerminal(ctx, activeAddr)
	if err != nil {
		t.Fatalf("GetTerminal: %v", err)
	}
	if term.Turn < 1 || term.Labels["herdr.seen"] != "0" {
		t.Fatalf("expected turn>=1 and herdr.seen=0 while unfocused, got turn=%d seen=%q", term.Turn, term.Labels["herdr.seen"])
	}

	// Refocusing the terminal window automatically marks the visible turn seen!
	_ = sim.PostEvent(tcell.NewEventFocus(true))
	waitFor("herdr.seen raised on window refocus", func() bool {
		cur, err := a.currentClient().GetTerminal(ctx, activeAddr)
		return err == nil && cur.Turn >= 1 && cur.Labels["herdr.seen"] == fmt.Sprintf("%d", cur.Turn)
	})

	// 4. End-to-end Kitty keyboard mode: app enables CSI > 1 u in PTY -> ship tracks kittyFlags=1
	// and encodes Shift+Enter as CSI 13;2 u (\x1b[13;2u).
	_ = a.currentClient().SendTerminal(ctx, activeAddr, "printf '\\033[>1u'\n", true)
	waitFor("PaneVT tracked kittyFlags=1 from live PTY output", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p == nil {
				ch <- false
				return
			}
			pvt := a.PaneVT(p.ID)
			if pvt == nil {
				ch <- false
				return
			}
			kf, _ := pvt.KeyboardState()
			ch <- kf == 1
		})
		return <-ch
	})

	// Read 7 raw bytes from PTY stdin and print hex so we verify exact CSI 13;2 u wire bytes.
	_ = a.currentClient().SendTerminal(ctx, activeAddr, "stty raw -echo; head -c 7 | od -An -tx1; stty sane\n", true)
	time.Sleep(150 * time.Millisecond)
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModShift)

	waitFor("Shift+Enter delivered as CSI 13;2 u to live PTY", func() bool {
		scr := readScreen()
		return strings.Contains(scr, "1b 5b 31 33 3b 32 75")
	})

	// Clean detach via ctrl+b q.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestAppControlSocketAndCLIEndToEnd(t *testing.T) {
	hcPath, tmpDir, session, sockPath, env := startIsolatedHC(t, "sh-cli-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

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

	// Wait until the control socket is serving and initial workspace exists.
	var firstAddr string
	waitFor("control socket ready", func() bool {
		if _, err := os.Stat(ctrlSock); err != nil {
			return false
		}
		ch := make(chan string, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p != nil {
				ch <- p.TerminalAddr
			} else {
				ch <- ""
			}
		})
		addr := <-ch
		if addr != "" {
			firstAddr = addr
			return true
		}
		return false
	})

	runCLI := func(caller string, tty bool, args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{
			Session:        session,
			Socket:         sockPath,
			ControlSocket:  ctrlSock,
			HCBinary:       hcPath,
			ExtraEnv:       env,
			CallerTerminal: caller,
			StdoutIsTTY:    tty,
		}
		code := cli.Run(ctx, args, opts, &out, &errBuf)
		return out.String(), errBuf.String(), code
	}

	// 1. CheckNested detects mounted terminal and allows non-mounted terminal.
	nested, who := cli.CheckNested(ctx, cli.GlobalOptions{ControlSocket: ctrlSock, CallerTerminal: firstAddr})
	if !nested || who != firstAddr {
		t.Fatalf("CheckNested(%s) = (%v, %q), want (true, %s)", firstAddr, nested, who, firstAddr)
	}
	if nestedOther, _ := cli.CheckNested(ctx, cli.GlobalOptions{ControlSocket: ctrlSock, CallerTerminal: "t999"}); nestedOther {
		t.Fatalf("expected non-mounted terminal not to trigger nested guard")
	}

	// 2. `ship ls` (piped -> JSON) and `ship status`.
	out, errStr, code := runCLI(firstAddr, false, "ls")
	if code != 0 {
		t.Fatalf("ship ls failed (%d): %s", code, errStr)
	}
	var snap control.LSSnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil || !snap.LiveTUI || len(snap.Workspaces) != 1 {
		t.Fatalf("unexpected ship ls JSON (%v): %s", err, out)
	}
	out, errStr, code = runCLI(firstAddr, false, "status")
	if code != 0 {
		t.Fatalf("ship status failed (%d): %s", code, errStr)
	}
	var stSnap control.StatusSnapshot
	if err := json.Unmarshal([]byte(out), &stSnap); err != nil || stSnap.FocusedTerminal != firstAddr {
		t.Fatalf("unexpected ship status JSON (%v): %s", err, out)
	}

	// 3. `ship tab --name Build --no-focus` opens a background tab without moving focus off tab 1!
	out, errStr, code = runCLI(firstAddr, false, "tab", "--name", "Build", "--no-focus")
	if code != 0 {
		t.Fatalf("ship tab --no-focus failed (%d): %s", code, errStr)
	}
	var tabRes map[string]any
	if err := json.Unmarshal([]byte(out), &tabRes); err != nil {
		t.Fatalf("decode tab result: %v (%s)", err, out)
	}
	tab2Addr, _ := tabRes["terminal"].(string)
	if tab2Addr == "" || tab2Addr == firstAddr {
		t.Fatalf("expected new terminal addr for tab 2, got %q", tab2Addr)
	}
	// Confirm active focus stayed on tab 1!
	out, _, _ = runCLI(firstAddr, false, "status")
	_ = json.Unmarshal([]byte(out), &stSnap)
	if stSnap.ActiveTabIndex != 1 || stSnap.FocusedTerminal != firstAddr {
		t.Fatalf("expected --no-focus to preserve tab 1 (%s), got tab %d (%s)", firstAddr, stSnap.ActiveTabIndex, stSnap.FocusedTerminal)
	}

	// 4. `ship split -v --no-focus` invoked with CallerTerminal = tab2Addr splits the BACKGROUND tab 2!
	out, errStr, code = runCLI(tab2Addr, false, "split", "-v", "--no-focus")
	if code != 0 {
		t.Fatalf("ship split -v failed (%d): %s", code, errStr)
	}
	var splitRes map[string]any
	_ = json.Unmarshal([]byte(out), &splitRes)
	splitAddr, _ := splitRes["terminal"].(string)
	if splitAddr == "" {
		t.Fatalf("missing split terminal addr: %s", out)
	}
	out, _, _ = runCLI(firstAddr, false, "ls")
	_ = json.Unmarshal([]byte(out), &snap)
	if len(snap.Workspaces[0].Tabs) != 2 || len(snap.Workspaces[0].Tabs[1].Panes) != 2 {
		t.Fatalf("expected tab 2 to have 2 panes after caller-targeted split, got: %+v", snap.Workspaces[0].Tabs)
	}
	if !snap.Workspaces[0].Tabs[0].Active {
		t.Fatalf("expected tab 1 to remain active after --no-focus split")
	}

	// 5. `ship focus <tab2Addr>`, `ship rename tab Logs`, `ship zoom on`, `ship sidebar hide`, `ship toast`, `ship pin`.
	if _, errStr, code := runCLI(firstAddr, false, "focus", tab2Addr); code != 0 {
		t.Fatalf("ship focus failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(tab2Addr, false, "rename", "tab", "Logs"); code != 0 {
		t.Fatalf("ship rename tab failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(tab2Addr, false, "zoom", "on"); code != 0 {
		t.Fatalf("ship zoom on failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(tab2Addr, false, "sidebar", "hide"); code != 0 {
		t.Fatalf("ship sidebar hide failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(tab2Addr, true, "toast", "Deploy ready", "--ms", "2000"); code != 0 {
		t.Fatalf("ship toast failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(tab2Addr, false, "pin"); code != 0 {
		t.Fatalf("ship pin failed (%d): %s", code, errStr)
	}

	out, _, _ = runCLI(tab2Addr, false, "status")
	_ = json.Unmarshal([]byte(out), &stSnap)
	if stSnap.FocusedTerminal != tab2Addr || stSnap.ActiveTab != "Logs" || !stSnap.Zoomed || stSnap.SidebarVisible {
		t.Fatalf("unexpected status after CLI mutations: %+v", stSnap)
	}
	waitFor("herdr.pinned=1 and renamed where label in core", func() bool {
		term, err := a.currentClient().GetTerminal(ctx, tab2Addr)
		return err == nil && term.Labels["herdr.pinned"] == "1" && strings.HasSuffix(term.Labels["where"], " / Logs")
	})

	// 6. `ship do pane.split --direction down --focus false` + `ship close pane`.
	out, errStr, code = runCLI(tab2Addr, false, "do", "pane.split", "--direction", "down", "--focus", "false")
	if code != 0 {
		t.Fatalf("ship do pane.split failed (%d): %s", code, errStr)
	}
	var doSplit map[string]any
	_ = json.Unmarshal([]byte(out), &doSplit)
	doPaneID, _ := doSplit["pane"].(string)
	if _, errStr, code := runCLI(tab2Addr, false, "close", "pane", doPaneID); code != 0 {
		t.Fatalf("ship close pane failed (%d): %s", code, errStr)
	}

	// 7. Detach cleanly -> control socket unlinked -> `ship ls` headless fallback still works!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}

	if _, err := os.Stat(ctrlSock); !os.IsNotExist(err) {
		t.Fatalf("expected control socket %s to be unlinked on detach", ctrlSock)
	}

	// Headless fallback `ship ls` (no TUI running) connects directly to herdr-core.
	out, errStr, code = runCLI("", false, "ls")
	if code != 0 {
		t.Fatalf("headless ship ls fallback failed (%d): %s", code, errStr)
	}
	var headlessSnap control.LSSnapshot
	if err := json.Unmarshal([]byte(out), &headlessSnap); err != nil || headlessSnap.LiveTUI || len(headlessSnap.Workspaces) == 0 {
		t.Fatalf("unexpected headless ship ls output (%v): %s", err, out)
	}
}

func TestDirectionalFocusArrowsStayZoomedAndRapidKeyBurst(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-nav-")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}
	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() { ch <- simText(sim) })
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	// Split vertically so we have left (p1) and right (p2, focused).
	var p1Addr, p2Addr string
	waitFor("initial pane ready", func() bool {
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			if p == nil {
				return false
			}
			p1Addr = p.TerminalAddr
			return true
		})
	})

	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)
	waitFor("second pane focused after split", func() bool {
		return readState(func(st *state.AppState) bool {
			_, tab, p := st.FocusedPane()
			if tab == nil || p == nil || tab.Layout.PaneCount() != 2 || p.TerminalAddr == p1Addr {
				return false
			}
			p2Addr = p.TerminalAddr
			return true
		})
	})

	// Zoom p2 via ctrl+b z, then move left using arrow key (ctrl+b Left) -> must focus p1 AND stay zoomed!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'z', tcell.ModNone)
	waitFor("tab zoomed on p2", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.Zoomed
		})
	})

	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyLeft, 0, tcell.ModNone)
	waitFor("ctrl+b Left focused p1 while staying zoomed", func() bool {
		return readState(func(st *state.AppState) bool {
			_, tab, p := st.FocusedPane()
			return tab != nil && tab.Zoomed && p != nil && p.TerminalAddr == p1Addr
		})
	})

	// Move right using ctrl+b l while still zoomed -> must focus p2 AND stay zoomed!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'l', tcell.ModNone)
	waitFor("ctrl+b l focused p2 while staying zoomed", func() bool {
		return readState(func(st *state.AppState) bool {
			_, tab, p := st.FocusedPane()
			return tab != nil && tab.Zoomed && p != nil && p.TerminalAddr == p2Addr
		})
	})

	// Explicit ctrl+b z toggles zoom back off.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'z', tcell.ModNone)
	waitFor("ctrl+b z unzoomed tab", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && !tab.Zoomed
		})
	})

	// Wait for p2 stream attach, then inject a rapid burst of runes + backspaces + enter.
	waitFor("p2 stream attached", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p == nil {
				ch <- false
				return
			}
			a.runtimesMu.RLock()
			rt := a.runtimes[p.ID]
			ok := rt != nil && rt.stream != nil && !rt.attaching
			a.runtimesMu.RUnlock()
			ch <- ok
		})
		return <-ch
	})

	for _, r := range "echo FAST" + strings.Repeat("x", 12) {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	for i := 0; i < 12; i++ {
		sim.InjectKey(tcell.KeyBackspace2, 0, tcell.ModNone)
	}
	for _, r := range "OK99" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitFor("rapid key+backspace burst rendered cleanly", func() bool {
		return strings.Contains(readScreen(), "FASTOK99")
	})

	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestSidebarScrollGroupingSortBadgesAndMiddleClickTabClose(t *testing.T) {
	hcPath, tmpDir, session, sockPath, env := startIsolatedHC(t, "sh-sb-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	// Compact height (16 rows) so sidebar lower list overflows easily with ~8 tabs.
	sim.SetSize(110, 16)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}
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

	waitFor("control socket ready", func() bool {
		_, err := os.Stat(ctrlSock)
		return err == nil && readState(func(st *state.AppState) bool { return len(st.Workspaces) == 1 })
	})

	runCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{
			Session:       session,
			Socket:        sockPath,
			ControlSocket: ctrlSock,
			HCBinary:      hcPath,
			ExtraEnv:      env,
			StdoutIsTTY:   false,
		}
		code := cli.Run(ctx, args, opts, &out, &errBuf)
		return out.String(), errBuf.String(), code
	}

	// Open 7 additional tabs (8 total) in split mode so sidebar lower list and tab bar overflow.
	a.post(func() {
		a.state.SidebarPanelMode = "split"
		a.renderNow()
	})
	for i := 0; i < 7; i++ {
		if _, errStr, code := runCLI("tab", "--name", fmt.Sprintf("Tab-%02d", i+2), "--no-focus"); code != 0 {
			t.Fatalf("create tab %d failed (%d): %s", i+2, code, errStr)
		}
	}
	waitFor("8 tabs rendered with sidebar overflow", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ws := a.state.CurrentWorkspace()
			ch <- ws != nil && len(ws.Tabs) == 8 && a.geom.SidebarAgentHasBelow && !a.geom.SidebarGroupRect.Empty()
		})
		return <-ch
	})

	// 1. Mouse wheel down over SidebarAgentRect scrolls SidebarAgentScroll > 0; wheel up returns to 0.
	var agX, agY int
	ptCh := make(chan [2]int, 1)
	a.post(func() {
		ptCh <- [2]int{a.geom.SidebarAgentRect.X + 1, a.geom.SidebarAgentRect.Y + 1}
	})
	agPt := <-ptCh
	agX, agY = agPt[0], agPt[1]
	sim.InjectMouse(agX, agY, tcell.WheelDown, tcell.ModNone)
	waitFor("sidebar agent section scrolled down", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarAgentScroll > 0 })
	})
	sim.InjectMouse(agX, agY, tcell.WheelUp, tcell.ModNone)
	waitFor("sidebar agent section scrolled back up", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarAgentScroll == 0 })
	})

	// 2. Click divider badges: group (type -> agent), sort (attention -> updated), filter (false -> true -> false).
	clickRect := func(getRect func() (int, int)) {
		ch := make(chan [2]int, 1)
		a.post(func() {
			x, y := getRect()
			ch <- [2]int{x, y}
		})
		pt := <-ch
		sim.InjectMouse(pt[0], pt[1], tcell.Button1, tcell.ModNone)
		sim.InjectMouse(pt[0], pt[1], tcell.ButtonNone, tcell.ModNone)
	}
	clickRect(func() (int, int) { return a.geom.SidebarGroupRect.X, a.geom.SidebarGroupRect.Y })
	waitFor("group badge cycled to agent", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarGroupBy == "agent" })
	})
	clickRect(func() (int, int) { return a.geom.SidebarSortRect.X, a.geom.SidebarSortRect.Y })
	waitFor("sort badge cycled to attention asc", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarSortBy == "attention" && st.SidebarSortDir == "asc" })
	})
	clickRect(func() (int, int) { return a.geom.SidebarSortRect.X, a.geom.SidebarSortRect.Y })
	waitFor("sort badge cycled to updated desc", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarSortBy == "updated" && st.SidebarSortDir == "desc" })
	})
	clickRect(func() (int, int) { return a.geom.SidebarFilterRect.X, a.geom.SidebarFilterRect.Y })
	waitFor("filter badge toggled attention_only=true", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarAttentionOnly })
	})
	clickRect(func() (int, int) { return a.geom.SidebarFilterRect.X, a.geom.SidebarFilterRect.Y })
	waitFor("filter badge toggled attention_only=false", func() bool {
		return readState(func(st *state.AppState) bool { return !st.SidebarAttentionOnly })
	})

	// 3. Click first group header row to collapse it, then click again to expand it.
	var hdrX, hdrY int
	var hdrKey string
	waitFor("group header hit row ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			for _, hit := range a.geom.SidebarVisibleRows {
				if hit.Index < len(a.geom.SidebarLowerRows) && a.geom.SidebarLowerRows[hit.Index].Kind == state.SidebarRowGroupHeader {
					hdrX, hdrY = hit.Rect.X+1, hit.Rect.Y
					hdrKey = a.geom.SidebarLowerRows[hit.Index].GroupKey
					ch <- true
					return
				}
			}
			ch <- false
		})
		return <-ch
	})
	sim.InjectMouse(hdrX, hdrY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(hdrX, hdrY, tcell.ButtonNone, tcell.ModNone)
	waitFor("group collapsed on click", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarCollapsedGroups[hdrKey] })
	})
	sim.InjectMouse(hdrX, hdrY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(hdrX, hdrY, tcell.ButtonNone, tcell.ModNone)
	waitFor("group expanded on second click", func() bool {
		return readState(func(st *state.AppState) bool { return !st.SidebarCollapsedGroups[hdrKey] })
	})

	// 3b. Clicking HERD divider focuses HERD (section 1), clicking SPACES header focuses SPACES (section 0),
	// and clicking the center terminal pane returns focus to ModeNormal!
	clickRect(func() (int, int) { return a.geom.SidebarDividerRect.X + 2, a.geom.SidebarDividerRect.Y })
	waitFor("clicking HERD divider focused ModeNavigate section 1", func() bool {
		return readState(func(st *state.AppState) bool { return st.Mode == state.ModeNavigate && st.NavigateSection == 1 })
	})
	clickRect(func() (int, int) { return a.geom.SidebarWSRect.X + 2, a.geom.SidebarWSRect.Y })
	waitFor("clicking SPACES header focused ModeNavigate section 0", func() bool {
		return readState(func(st *state.AppState) bool { return st.Mode == state.ModeNavigate && st.NavigateSection == 0 })
	})
	clickRect(func() (int, int) { return a.geom.TerminalArea.X + 4, a.geom.TerminalArea.Y + 2 })
	waitFor("clicking center terminal returned focus to ModeNormal", func() bool {
		return readState(func(st *state.AppState) bool { return st.Mode == state.ModeNormal })
	})

	// 4. Exact-section focus-first `ctrl+b w` toggle: focuses Spaces when unfocused, Tab switches to HERD, `S` flips sort dir,
	// `ctrl+b w` from HERD focuses Spaces (does NOT collapse sidebar), next `ctrl+b w` while Spaces is focused collapses sidebar,
	// next `ctrl+b w` reopens & focuses Spaces, Esc exits to terminal.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w focused open Spaces panel instead of collapsing it", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 0
		})
	})
	sim.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 'S', tcell.ModShift)
	waitFor("navigate Tab switched section and S flipped sort dir", func() bool {
		return readState(func(st *state.AppState) bool { return st.NavigateSection == 1 && st.SidebarSortDir == "asc" })
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w from HERD focused Spaces without collapsing sidebar", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 0
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w while Spaces focused collapsed sidebar", func() bool {
		return readState(func(st *state.AppState) bool { return !st.SidebarVisible && st.Mode == state.ModeNormal })
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w while closed reopened and focused Spaces panel", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 0
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("navigate mode exited leaving desktop sidebar open", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarVisible && st.Mode == state.ModeNormal })
	})

	// 5. Right-click on second tab pill opens confirmation modal; clicking outside cancels,
	// Enter defaults to Cancel, and 'y' confirms closing the tab (8 -> 7).
	var tabX, tabY int
	waitFor("second tab hit ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if len(a.geom.TabHits) >= 2 {
				tabX = a.geom.TabHits[1].Rect.X + 1
				tabY = a.geom.TabHits[1].Rect.Y
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	sim.InjectMouse(tabX, tabY, tcell.Button2, tcell.ModNone)
	sim.InjectMouse(tabX, tabY, tcell.ButtonNone, tcell.ModNone)
	waitFor("right-click opened Close Tab confirm modal", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalConfirm && st.Modal.ConfirmAction == state.ConfirmCloseTab && !a.geom.Modal.Box.Empty()
		})
	})
	// Click outside modal box (top-left corner 0,0) -> skips closing.
	sim.InjectMouse(0, 0, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(0, 0, tcell.ButtonNone, tcell.ModNone)
	waitFor("outside click dismissed confirm modal keeping 8 tabs", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return st.Modal == nil && ws != nil && len(ws.Tabs) == 8
		})
	})
	// Right-click again -> confirm with 'y' closes tab (8 -> 7).
	sim.InjectMouse(tabX, tabY, tcell.Button2, tcell.ModNone)
	sim.InjectMouse(tabX, tabY, tcell.ButtonNone, tcell.ModNone)
	waitFor("right-click reopened confirm modal", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalConfirm
		})
	})
	sim.InjectKey(tcell.KeyRune, 'y', tcell.ModNone)
	waitFor("confirming right-click closed tab (8 -> 7)", func() bool {
		return readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			return st.Modal == nil && ws != nil && len(ws.Tabs) == 7
		})
	})

	// 6. CLI `ship sidebar --group type --sort name --dir desc` updates live sidebar without hiding it.
	out, errStr, code := runCLI("sidebar", "--group", "type", "--sort", "name", "--dir", "desc")
	if code != 0 {
		t.Fatalf("ship sidebar view flags failed (%d): %s", code, errStr)
	}
	var sbRes map[string]any
	if err := json.Unmarshal([]byte(out), &sbRes); err != nil {
		t.Fatalf("decode sidebar reply: %v (%s)", err, out)
	}
	if sbRes["sidebar_visible"] != true || sbRes["group"] != "type" || sbRes["sort"] != "name" || sbRes["dir"] != "desc" {
		t.Fatalf("unexpected sidebar CLI reply: %+v", sbRes)
	}

	// 7. Direct prefix shortcuts: ctrl+b G (group), ctrl+b S (sort), ctrl+b F (attention filter).
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'G', tcell.ModShift)
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'S', tcell.ModShift)
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'F', tcell.ModShift)
	waitFor("prefix+shift+G/S/F updated group, sort, and attention filter", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarGroupBy == "agent" && st.SidebarSortBy == "attention" && st.SidebarSortDir == "desc" && st.SidebarAttentionOnly
		})
	})

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestResponsiveMobileInboxDrawerAutoZoomAndResizeTransitions(t *testing.T) {
	hcPath, tmpDir, session, sockPath, env := startIsolatedHC(t, "sh-mob-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}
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
	runCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{
			Session:       session,
			Socket:        sockPath,
			ControlSocket: ctrlSock,
			HCBinary:      hcPath,
			ExtraEnv:      env,
			StdoutIsTTY:   false,
		}
		code := cli.Run(ctx, args, opts, &out, &errBuf)
		return out.String(), errBuf.String(), code
	}

	waitFor("desktop session ready", func() bool {
		_, err := os.Stat(ctrlSock)
		return err == nil && readState(func(st *state.AppState) bool { return len(st.Workspaces) == 1 })
	})

	// Create a second workspace and split workspace 1 into 2 panes (p1, p2).
	if _, errStr, code := runCLI("ws", "new", tmpDir, "--name", "second", "--no-focus"); code != 0 {
		t.Fatalf("ws new failed (%d): %s", code, errStr)
	}
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)

	var p1Addr, p2Addr string
	waitFor("desktop 2 split panes ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			tab := a.state.CurrentTab()
			if tab == nil || len(a.geom.Panes) != 2 || a.geom.IsMobile {
				ch <- false
				return
			}
			ids := tab.Layout.PaneIDs()
			p1Addr = tab.Panes[ids[0]].TerminalAddr
			p2Addr = tab.Panes[ids[1]].TerminalAddr
			ch <- p1Addr != "" && p2Addr != "" && tab.Panes[tab.Layout.Focus].TerminalAddr == p2Addr
		})
		return <-ch
	})

	// 1. Live resize to phone dimensions (50x28) -> mobile auto-zoom engages non-destructively.
	sim.SetSize(50, 28)
	_ = sim.PostEvent(tcell.NewEventResize(50, 28))
	waitFor("mobile auto-zoom active on 50x28", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			tab := a.state.CurrentTab()
			ch <- a.geom.IsMobile &&
				a.geom.SidebarRect.Empty() &&
				!a.geom.StatusModeRect.Empty() &&
				!a.geom.MobileNavRect.Empty() &&
				!a.geom.PaneCycleRect.Empty() &&
				len(a.geom.Panes) == 1 &&
				tab != nil && !tab.Zoomed && tab.Layout.PaneCount() == 2
		})
		return <-ch
	})

	// 2. Click [2/2] PaneCycleRect badge -> cycles focus to p1 while remaining single-pane auto-zoomed.
	clickPt := func(get func() (int, int)) {
		ch := make(chan [2]int, 1)
		a.post(func() {
			x, y := get()
			ch <- [2]int{x, y}
		})
		pt := <-ch
		sim.InjectMouse(pt[0], pt[1], tcell.Button1, tcell.ModNone)
		sim.InjectMouse(pt[0], pt[1], tcell.ButtonNone, tcell.ModNone)
	}
	clickPt(func() (int, int) { return a.geom.PaneCycleRect.X + 1, a.geom.PaneCycleRect.Y })
	waitFor("clicking [2/2] cycled to p1", func() bool {
		return readState(func(st *state.AppState) bool {
			_, tab, p := st.FocusedPane()
			return tab != nil && !tab.Zoomed && p != nil && p.TerminalAddr == p1Addr
		})
	})

	// Directional focus (`ctrl+b Right`) works smoothly under mobile auto-zoom too.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRight, 0, tcell.ModNone)
	waitFor("ctrl+b Right moved focus back to p2", func() bool {
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			return p != nil && p.TerminalAddr == p2Addr
		})
	})

	// 3. Tap Mobile M3 Bottom Navigation Bar Spaces -> opens full-screen Spaces; click workspace 2 -> switches & auto-closes!
	waitMobNav := func(id string) (int, int) {
		var bx, by int
		waitFor("mobile nav "+id+" ready", func() bool {
			ch := make(chan bool, 1)
			a.post(func() {
				for _, b := range a.geom.MobileNavButtons {
					if b.ID == id {
						bx, by = b.Rect.X+1, b.Rect.Y
						ch <- true
						return
					}
				}
				ch <- false
			})
			return <-ch
		})
		return bx, by
	}
	sx, sy := waitMobNav("nav:spaces")
	clickPt(func() (int, int) { return sx, sy })
	waitFor("mobile full-screen Spaces opened", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.MobileInboxOpen && a.geom.MobileInboxOpen && len(a.geom.WorkspaceRows) >= 2
		})
		return <-ch
	})
	clickPt(func() (int, int) { return a.geom.WorkspaceRows[1].Rect.X + 5, a.geom.WorkspaceRows[1].Rect.Y })
	waitFor("selecting workspace 2 closed mobile Inbox", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.ActiveWorkspace == 1 && !st.MobileInboxOpen && st.Mode == state.ModeNormal
		})
	})

	// 3b. Mobile M3 Bottom Navigation Bar (Herd -> trailing ⋮ Row Action Sheet -> Esc -> Ship).
	hx, hy := waitMobNav("nav:herd")
	clickPt(func() (int, int) { return hx, hy })
	waitFor("nav:herd opened mobile HERD tab with trailing ⋮ button", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.MobileInboxOpen && a.state.SidebarActiveTab == 1 && len(a.geom.SidebarAgentMenuRects) > 0
		})
		return <-ch
	})
	clickPt(func() (int, int) {
		r := a.geom.SidebarAgentMenuRects[0].Rect
		return r.X + 1, r.Y
	})
	waitFor("tapping trailing ⋮ opened M3 Row Action Sheet", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalRowActions && st.Modal.RowActionKind == "agent"
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Esc dismissed M3 Row Action Sheet", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal == nil })
	})
	shx, shy := waitMobNav("nav:ship")
	clickPt(func() (int, int) { return shx, shy })
	waitFor("nav:ship returned to terminal", func() bool {
		return readState(func(st *state.AppState) bool { return !st.MobileInboxOpen && st.Mode == state.ModeNormal })
	})

	// 4. Unified `ctrl+b w` toggles mobile Inbox drawer (preserving desktop SidebarVisible=true) and Esc dismisses it.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w opened mobile Inbox", func() bool {
		return readState(func(st *state.AppState) bool { return st.MobileInboxOpen && st.SidebarVisible })
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Esc dismissed mobile Inbox", func() bool {
		return readState(func(st *state.AppState) bool {
			return !st.MobileInboxOpen && st.Mode == state.ModeNormal && st.SidebarVisible
		})
	})

	// 5. CLI `ship layout desktop` overrides narrow viewport; `ship layout auto` returns to mobile.
	out, errStr, code := runCLI("layout", "desktop")
	if code != 0 {
		t.Fatalf("ship layout desktop failed (%d): %s", code, errStr)
	}
	var layRes map[string]any
	if err := json.Unmarshal([]byte(out), &layRes); err != nil || layRes["layout_mode"] != "desktop" || layRes["mobile_active"] != false {
		t.Fatalf("unexpected layout desktop reply (%v): %s", err, out)
	}
	out, errStr, code = runCLI("layout", "auto")
	if code != 0 {
		t.Fatalf("ship layout auto failed (%d): %s", code, errStr)
	}
	if err := json.Unmarshal([]byte(out), &layRes); err != nil || layRes["layout_mode"] != "auto" || layRes["mobile_active"] != true {
		t.Fatalf("unexpected layout auto reply (%v): %s", err, out)
	}

	// 6. Switch back to workspace 1 and resize to desktop (120x36) -> pinned sidebar & 2 BSP split panes restored!
	if _, errStr, code := runCLI("ws", "select", "1"); code != 0 {
		t.Fatalf("ws select 1 failed (%d): %s", code, errStr)
	}
	sim.SetSize(120, 36)
	_ = sim.PostEvent(tcell.NewEventResize(120, 36))
	waitFor("desktop restored with pinned sidebar and 2 split panes", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			tab := a.state.CurrentTab()
			ch <- !a.geom.IsMobile &&
				!a.geom.SidebarRect.Empty() &&
				len(a.geom.Panes) == 2 &&
				len(a.geom.SplitBorders) == 1 &&
				tab != nil && !tab.Zoomed
		})
		return <-ch
	})

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestTouchModalsKeybindEditorAndCommandPalette(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-mod-")
	cfgPath := filepath.Join(tmpDir, "config", "ship-herdr", "config.toml")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    cfgPath,
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.State()) })
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}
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
	click := func(x, y int) {
		sim.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
		sim.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	}
	clickModalBtn := func(id string) {
		t.Helper()
		var pt [2]int
		waitFor("modal button "+id, func() bool {
			ch := make(chan bool, 1)
			a.post(func() {
				for _, b := range a.geom.Modal.Buttons {
					if b.ID == id && !b.Rect.Empty() {
						pt = [2]int{b.Rect.X + 1, b.Rect.Y}
						ch <- true
						return
					}
				}
				ch <- false
			})
			return <-ch
		})
		click(pt[0], pt[1])
	}
	clickModalRow := func(idx int) {
		t.Helper()
		var pt [2]int
		waitFor(fmt.Sprintf("modal row %d", idx), func() bool {
			ch := make(chan bool, 1)
			a.post(func() {
				for _, r := range a.geom.Modal.Rows {
					if r.Index == idx && !r.Rect.Empty() {
						pt = [2]int{r.Rect.X + 2, r.Rect.Y}
						ch <- true
						return
					}
				}
				ch <- false
			})
			return <-ch
		})
		click(pt[0], pt[1])
	}

	waitFor("session ready", func() bool {
		return readState(func(st *state.AppState) bool { return len(st.Workspaces) == 1 })
	})

	// 1. Open Settings via ctrl+b s -> tap "Layout mode" row -> toggles auto -> desktop; backdrop tap dismisses!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 's', tcell.ModNone)
	waitFor("settings modal open", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalSettings })
	})
	var layoutIdx, kbIdx int
	chIdx := make(chan struct{})
	a.post(func() {
		for i, r := range ui.BuildSettingsRows(a.cfg) {
			if r.Key == "layout_mode" {
				layoutIdx = i
			}
			if r.Key == "keybindings" {
				kbIdx = i
			}
		}
		close(chIdx)
	})
	<-chIdx
	clickModalRow(layoutIdx)
	waitFor("clicking layout_mode row toggled to desktop", func() bool {
		return readState(func(st *state.AppState) bool { return st.LayoutMode == "desktop" })
	})
	click(0, 0)
	waitFor("backdrop click dismissed settings", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal == nil })
	})

	// 2. Open Settings -> tap "Keybindings" row -> transitions into interactive Help/Keybind editor!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 's', tcell.ModNone)
	waitFor("settings reopened", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalSettings })
	})
	// Scroll down to the bottom of Settings so the Keybindings row is always visible.
	for i := 0; i < 4; i++ {
		sim.InjectKey(tcell.KeyPgDn, 0, tcell.ModNone)
	}
	clickModalRow(kbIdx)
	waitFor("keybindings modal opened from settings", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalHelp })
	})

	// Filter for "zoom", press Enter to capture, press Shift+Y -> binds live to prefix+shift+y!
	for _, r := range "zoom" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("keybind capture active for zoom", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.CaptureKey && st.Modal.CaptureField == "zoom"
		})
	})
	sim.InjectKey(tcell.KeyRune, 'Y', tcell.ModShift)
	waitFor("zoom rebound live to prefix+shift+y", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			b, ok := a.keymap.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'Y', tcell.ModShift))
			ch <- ok && b.Action == config.ActionZoom && a.state.Modal != nil && a.state.Modal.KeysDirty
		})
		return <-ch
	})

	// Conflict check: press Enter to capture again, press 'v' (bound to split_vertical) -> conflict prompt appears; click Cancel.
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("second capture active", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.CaptureKey })
	})
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)
	waitFor("conflict prompt displayed for prefix+v", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.PendingSpec == "prefix+v" && st.Modal.ConflictSummary != ""
		})
	})
	clickModalBtn("cancel")
	waitFor("cancel button cleared conflict capture", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && !st.Modal.CaptureKey })
	})

	// Save keybindings via [Save*] button -> writes config.toml and clears KeysDirty; then reset & close via [✕].
	clickModalBtn("save")
	waitFor("keybindings saved to config.toml", func() bool {
		_, err := os.Stat(cfgPath)
		return err == nil && readState(func(st *state.AppState) bool { return st.Modal != nil && !st.Modal.KeysDirty })
	})
	clickModalBtn("reset")
	waitFor("reset button restored prefix+z", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			b, ok := a.keymap.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
			ch <- ok && b.Action == config.ActionZoom
		})
		return <-ch
	})
	clickModalBtn("close")
	waitFor("close [✕] button dismissed keybindings", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal == nil })
	})

	// 3. Command Palette (`ctrl+b space`) -> filter "tokyo_night" -> tap first row -> theme switches!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, ' ', tcell.ModNone)
	waitFor("command palette open", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalPalette })
	})
	for _, r := range "tokyo_night" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	clickModalRow(0)
	waitFor("palette switched theme to tokyo_night", func() bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- a.state.Modal == nil && a.cfg.Theme == "tokyo_night" })
		return <-ch
	})

	// 3b. Command Palette -> type custom hex "#ff5533" -> switches focus_color live to custom hex!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, ' ', tcell.ModNone)
	waitFor("command palette reopened for focus color", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalPalette })
	})
	for _, r := range "#ff5533" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	clickModalRow(0)
	waitFor("palette switched focus_color to #ff5533", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			want := config.PaletteFor(a.cfg.Theme, "#ff5533").Focus
			ch <- a.state.Modal == nil && a.cfg.FocusColor == "#ff5533" && a.palette.Focus == want
		})
		return <-ch
	})

	// 4. Touch Launcher split: click tab-bar '+' -> click [Split V] chip -> click row 0 (Terminal) -> 2 split panes!
	var plusPt [2]int
	waitFor("tab-bar + rect ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if !a.geom.NewTabRect.Empty() {
				plusPt = [2]int{a.geom.NewTabRect.X + 1, a.geom.NewTabRect.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(plusPt[0], plusPt[1])
	waitFor("launcher modal open", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalLauncher })
	})
	clickModalBtn("target:split-v")
	waitFor("launcher target set to split-v", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.LaunchTarget == "split-v" })
	})
	clickModalRow(0)
	waitFor("touch launcher created vertical split (2 panes)", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return st.Modal == nil && tab != nil && tab.Layout.PaneCount() == 2
		})
	})

	// 5. Confirm modal buttons: enable ConfirmClose -> ctrl+b x -> [Cancel] keeps 2 panes -> ctrl+b x -> [Confirm] closes to 1 pane!
	a.post(func() { a.cfg.ConfirmClose = true })
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'x', tcell.ModNone)
	waitFor("confirm close pane modal open", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalConfirm })
	})
	clickModalBtn("cancel")
	waitFor("confirm cancel preserved 2 panes", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return st.Modal == nil && tab != nil && tab.Layout.PaneCount() == 2
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'x', tcell.ModNone)
	waitFor("confirm modal reopened", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalConfirm })
	})
	clickModalBtn("confirm")
	waitFor("confirm button closed pane back to 1", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return st.Modal == nil && tab != nil && tab.Layout.PaneCount() == 1
		})
	})

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestFilesAndChangesDrawerEndToEnd(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping live drawer test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not on PATH; skipping live drawer test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-drw-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	// Create a real temporary git repo with tracked, modified, untracked, and .gitignore'd files.
	repoDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, "src"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Ship",
			"GIT_AUTHOR_EMAIL=ship@example.com",
			"GIT_COMMITTER_NAME=Ship",
			"GIT_COMMITTER_EMAIL=ship@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("ignored.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "src", "util.go"), []byte("package src\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	// Modify hello.go, add untracked notes.txt and ignored.log.
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hello ship\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "notes.txt"), []byte("todo line 1\ntodo line 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "ignored.log"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	session := fmt.Sprintf("shdrw%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	ctrlSock := filepath.Join(tmpDir, "c.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		cmd := exec.CommandContext(sctx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(130, 36)

	cfgPath := filepath.Join(tmpDir, "config.toml")
	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    cfgPath,
		InitialCwd:    repoDir,
	})

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.state) })
		return <-ch
	}
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	click := func(x, y int) {
		sim.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
		sim.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	}

	waitFor("initial workspace mounted", func() bool {
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			return p != nil && p.TerminalAddr != ""
		})
	})

	// 1. Open Files drawer via ctrl+b f; verify desktop docking, .gitignore filtering, and preview.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModNone)
	waitFor("files drawer loaded with repo entries", func() bool {
		return readState(func(st *state.AppState) bool {
			if !st.Drawer.Open || st.Drawer.Loading || len(st.Drawer.TreeEntries) == 0 {
				return false
			}
			hasHello := false
			for _, e := range st.Drawer.TreeEntries {
				if e.RelPath == "ignored.log" {
					return false
				}
				if e.RelPath == "hello.go" {
					hasHello = true
				}
			}
			return hasHello && st.Drawer.Repo.IsRepo && st.Drawer.Repo.Branch == "main"
		})
	})

	// Verify desktop docked M3 tabbed supporting pane geometry (Files active) with clean top bar (no duplicate Spaces/Code buttons).
	waitFor("desktop docked M3 tabbed drawer geometry", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.geom.DrawerOpen && a.geom.DrawerDock == ui.DockRight &&
				!a.geom.Drawer.FilesListRect.Empty() &&
				a.geom.DrawerButtonRect.Empty() &&
				a.geom.InboxButtonRect.Empty()
		})
		return <-ch
	})

	// 2. Filter for "hello" via '/', Enter exits filter to list, Enter drills into hello.go preview, '@' inserts @hello.go:4!
	sim.InjectKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "hello" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("filtered tree contains hello.go", func() bool {
		return readState(func(st *state.AppState) bool {
			return len(st.Drawer.TreeEntries) == 1 && st.Drawer.TreeEntries[0].RelPath == "hello.go"
		})
	})
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("drilled into hello.go preview", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.ShowDetail && st.Drawer.Preview != nil && st.Drawer.PreviewPath == "hello.go"
		})
	})
	// Move preview cursor to line 4 and insert @hello.go:4 into focused pane.
	sim.InjectKey(tcell.KeyRune, 'j', tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 'j', tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 'j', tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, '@', tcell.ModNone)
	waitFor("inserted @hello.go:4 ref toast", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeNormal && st.Toast != nil && strings.Contains(st.Toast.Message, "@hello.go:4")
		})
	})

	// 3. Switch to Changes section via ctrl+b d; Enter drills into diff; jump hunk & stage ('s').
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'd', tcell.ModNone)
	waitFor("changes section active with changed files", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Drawer.Tab == int(ui.DrawerTabChanges) && len(st.Drawer.Repo.Files) >= 2
		})
	})
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("changes diff loaded in detail view", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.ShowDetail && st.Drawer.Diff != nil && len(st.Drawer.Diff.Lines) > 0
		})
	})
	sim.InjectKey(tcell.KeyRune, ']', tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 's', tcell.ModNone)
	waitFor("staged file reflected in repo status", func() bool {
		return readState(func(st *state.AppState) bool {
			for _, f := range st.Drawer.Repo.Files {
				if f.Staged {
					return true
				}
			}
			return false
		})
	})
	// Esc exits drill-in detail back to mirrored split list.
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("esc returned from detail to split list", func() bool {
		return readState(func(st *state.AppState) bool { return !st.Drawer.ShowDetail })
	})

	// 3b. Symmetric Left & Right Collapsible Rails + focus-first shortcuts + status-bar KEYS button:
	// Currently Code (Changes) is focused (ModeDrawer) and Spaces is open on left.
	// Pressing ctrl+b w focuses Spaces WITHOUT collapsing it; pressing ctrl+b d returns focus to Code Changes!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w focused Spaces without collapsing", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarVisible && st.Mode == state.ModeNavigate })
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'd', tcell.ModNone)
	waitFor("ctrl+b d while Spaces focused switched focus to Code Changes without closing", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Mode == state.ModeDrawer && st.Drawer.Tab == int(ui.DrawerTabChanges)
		})
	})
	// Pressing ctrl+b f while focused on Changes switches to Files (does NOT close); second ctrl+b f collapses Code to Right Rail!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModNone)
	waitFor("ctrl+b f switched focus from Changes to Files", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Mode == state.ModeDrawer && st.Drawer.Tab == int(ui.DrawerTabFiles)
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModNone)
	waitFor("second ctrl+b f collapsed Code panel to right TabBar expand button", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- !a.state.Drawer.Open && a.state.Mode == state.ModeNormal && a.geom.CodeRailRect.Empty() && !a.geom.DrawerButtonRect.Empty()
		})
		return <-ch
	})
	// Click right-edge [ « ] expand button on TabBar -> reopens Code drawer!
	var codeExpandPt, leftCollapsePt, leftExpandPt, keysBtnPt [2]int
	waitFor("right TabBar expand button ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if !a.geom.DrawerButtonRect.Empty() {
				codeExpandPt = [2]int{a.geom.DrawerButtonRect.X + 1, a.geom.DrawerButtonRect.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(codeExpandPt[0], codeExpandPt[1])
	waitFor("clicking right TabBar expand reopened Code drawer", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Mode == state.ModeDrawer
		})
	})
	// Click bottom-right « collapse button on Left Drawer -> collapses to first-left TabBar [ » ] button; click it -> restores Left Drawer!
	waitFor("left drawer bottom-right collapse button ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if !a.geom.SidebarCloseRect.Empty() {
				leftCollapsePt = [2]int{a.geom.SidebarCloseRect.X + 1, a.geom.SidebarCloseRect.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(leftCollapsePt[0], leftCollapsePt[1])
	waitFor("clicking left drawer collapse button collapsed to TabBar left expand button", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- !a.state.SidebarVisible && a.geom.NavRailRect.Empty() && !a.geom.InboxButtonRect.Empty()
		})
		return <-ch
	})
	waitFor("left TabBar expand button ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if !a.geom.InboxButtonRect.Empty() {
				leftExpandPt = [2]int{a.geom.InboxButtonRect.X + 1, a.geom.InboxButtonRect.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(leftExpandPt[0], leftExpandPt[1])
	waitFor("clicking left TabBar expand restored desktop sidebar", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarVisible })
	})
	// Click KEYS chip beside SHIP in status bar -> opens Help / Keybindings modal; Esc closes it.
	waitFor("status-bar KEYS chip ready", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if !a.geom.StatusKeysRect.Empty() {
				keysBtnPt = [2]int{a.geom.StatusKeysRect.X + 1, a.geom.StatusKeysRect.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(keysBtnPt[0], keysBtnPt[1])
	waitFor("clicking KEYS chip opened Help modal", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal != nil && st.Modal.Kind == state.ModalHelp })
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Esc closed Help modal", func() bool {
		return readState(func(st *state.AppState) bool { return st.Modal == nil })
	})

	// 3b2. Zen mode (`ctrl+b Z`): hides both Spaces & Code + zooms splits, then restores everything cleanly!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)
	waitFor("split pane created before testing Zen mode", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.Layout != nil && len(tab.Layout.PaneIDs()) == 2 && !tab.Zoomed
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'Z', tcell.ModShift)
	waitFor("ctrl+b Z entered Zen mode hiding Spaces & Code and zooming split", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return st.ZenMode && !st.SidebarVisible && !st.Drawer.Open && st.Mode == state.ModeNormal && tab != nil && tab.Zoomed
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'Z', tcell.ModShift)
	waitFor("second ctrl+b Z restored Spaces, Code, and unzoomed split", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return !st.ZenMode && st.SidebarVisible && st.Drawer.Open && st.Mode == state.ModeNormal && tab != nil && !tab.Zoomed
		})
	})

	// 3c. Swap (ctrl+b B), Rotate (ctrl+b O), and split/tabbed toggle!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'B', tcell.ModShift)
	waitFor("panels swapped left<->right", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.PanelSwapped && a.geom.DrawerDock == ui.DockLeft && a.geom.SidebarDock == ui.DockRight
		})
		return <-ch
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'O', tcell.ModShift)
	waitFor("panels rotated to vertical (top/bottom)", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.geom.PanelVertical && a.geom.DrawerDock == ui.DockTop && a.geom.SidebarDock == ui.DockBottom
		})
		return <-ch
	})
	// Reset orientation via CLI `ship panels --orientation auto --swap=false --sidebar-mode tabbed`
	var out, errBuf bytes.Buffer
	opts := cli.GlobalOptions{ControlSocket: ctrlSock}
	if code := cli.Run(ctx, []string{"panels", "--orientation", "auto", "--swap=false", "--sidebar-mode", "tabbed"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("ship panels failed (%d): %s", code, errBuf.String())
	}
	waitFor("CLI panels updated orientation/swap/sidebar-mode", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.PanelOrientation == "auto" && !st.PanelSwapped && st.SidebarPanelMode == "tabbed"
		})
	})

	// 4. Resize to mobile (45x28): drawer becomes full-screen overlay; Enter opens detail; [← Back] returns to list.
	sim.SetSize(45, 28)
	sim.PostEvent(tcell.NewEventResize(45, 28))
	waitFor("mobile full-screen drawer overlay", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.geom.IsMobile && a.geom.DrawerOpen && a.geom.DrawerRect == a.geom.TerminalArea
		})
		return <-ch
	})
	// Switch to Changes tab on mobile via ctrl+b d, then tap first row in mobile Changes list to drill into detail.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'd', tcell.ModNone)
	var chgRowPt [2]int
	waitFor("mobile changes list row hit rect", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if len(a.geom.Drawer.ChangesRows) > 0 {
				r := a.geom.Drawer.ChangesRows[0].Rect
				chgRowPt = [2]int{r.X + 2, r.Y}
				ch <- true
				return
			}
			ch <- false
		})
		return <-ch
	})
	click(chgRowPt[0], chgRowPt[1])
	waitFor("mobile detail view opened", func() bool {
		return readState(func(st *state.AppState) bool { return st.Drawer.ShowDetail })
	})
	// Tap [← Back] in the mobile contextual thumb bar (not duplicated in the detail title bar).
	var mobBackPt [2]int
	waitFor("mobile contextual back button", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			for _, b := range a.geom.MobileActionButtons {
				if b.ID == "mob:drawer_back" {
					mobBackPt = [2]int{b.Rect.X + b.Rect.W/2, b.Rect.Y}
					ch <- true
					return
				}
			}
			ch <- false
		})
		return <-ch
	})
	click(mobBackPt[0], mobBackPt[1])
	waitFor("mobile back button returned to list", func() bool {
		return readState(func(st *state.AppState) bool { return !st.Drawer.ShowDetail })
	})

	// 5. CLI `ship drawer close` closes the drawer over the control socket.
	out.Reset()
	errBuf.Reset()
	if code := cli.Run(ctx, []string{"drawer", "close"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("ship drawer close failed (%d): %s", code, errBuf.String())
	}
	waitFor("drawer closed via CLI", func() bool {
		return readState(func(st *state.AppState) bool { return !st.Drawer.Open })
	})

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestTerminalLinksMultiClickSelectionAndScrollbackSearch(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping live terminal fidelity test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-lnk-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	// Create a real local file so Ctrl+Click on notes.txt:2 opens it in the Code panel at line 2.
	if err := os.WriteFile(filepath.Join(tmpDir, "notes.txt"), []byte("alpha line\nbeta target line\ngamma line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	session := fmt.Sprintf("shlnk%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	ctrlSock := filepath.Join(tmpDir, "c.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		cmd := exec.CommandContext(sctx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(120, 34)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		InitialCwd:    tmpDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	openedURLs := make(chan string, 8)
	a.openURLFn = func(u string) error {
		openedURLs <- u
		return nil
	}

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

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

	var paneID layout.PaneID
	var paneInner layout.Rect
	var pvt *vt.PaneVT
	waitFor("initial pane VT attached", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			if len(a.geom.Panes) == 0 {
				ch <- false
				return
			}
			pr := a.geom.Panes[0]
			a.runtimesMu.RLock()
			rt := a.runtimes[pr.ID]
			ready := rt != nil && rt.vt != nil && rt.stream != nil && !rt.attaching
			a.runtimesMu.RUnlock()
			if !ready {
				ch <- false
				return
			}
			paneID = pr.ID
			paneInner = pr.Inner
			pvt = rt.vt
			ch <- true
		})
		return <-ch
	})

	// Allow initial shell prompt to settle briefly, then feed deterministic terminal rows into the live PaneVT.
	settleDeadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(settleDeadline) {
		if strings.TrimSpace(pvt.DumpPlainText()) != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	baseRowCh := make(chan int, 1)
	a.post(func() {
		pvt.Clear()
		pvt.Write([]byte("\x1b[2J\x1b[H"))
		pvt.Write([]byte("needle alpha_token beta\r\n"))
		pvt.Write([]byte("visit https://example.com/docs for info\r\n"))
		pvt.Write([]byte("check notes.txt:2 for needle details\r\n"))
		pvt.Write([]byte("\x1b]8;;https://osc8.example.org/page\x1b\\ClickOSC8\x1b]8;;\x1b\\\r\n"))
		baseRowCh <- pvt.ViewportTopAbsRow()
		a.markDirty()
	})
	baseRow := <-baseRowCh
	waitFor("pane rendered test rows", func() bool {
		return strings.Contains(pvt.LineText(baseRow), "alpha_token") && strings.Contains(pvt.LineText(baseRow+3), "ClickOSC8")
	})

	// 1. Double-click selects exact word ("alpha_token"); triple-click selects full line.
	wordX := paneInner.X + 9 // inside "alpha_token" on row 0
	wordY := paneInner.Y
	sim.InjectMouse(wordX, wordY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(wordX, wordY, tcell.ButtonNone, tcell.ModNone)
	sim.InjectMouse(wordX, wordY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(wordX, wordY, tcell.ButtonNone, tcell.ModNone)
	waitFor("double-click selected alpha_token", func() bool {
		active, r0, c0, r1, c1 := pvt.SelectionBounds()
		if !active {
			return false
		}
		return pvt.ExtractSelection(r0, c0, r1, c1, false) == "alpha_token"
	})
	// Third click immediately after -> triple-click selects full line!
	sim.InjectMouse(wordX, wordY, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(wordX, wordY, tcell.ButtonNone, tcell.ModNone)
	waitFor("triple-click selected entire row 0", func() bool {
		active, r0, c0, r1, c1 := pvt.SelectionBounds()
		if !active {
			return false
		}
		return pvt.ExtractSelection(r0, c0, r1, c1, false) == "needle alpha_token beta"
	})

	// 2. Ctrl+Click on plain URL and OSC 8 hyperlink opens via openURLFn.
	sim.InjectMouse(paneInner.X+10, paneInner.Y+1, tcell.Button1, tcell.ModCtrl)
	sim.InjectMouse(paneInner.X+10, paneInner.Y+1, tcell.ButtonNone, tcell.ModNone)
	select {
	case got := <-openedURLs:
		if got != "https://example.com/docs" {
			t.Fatalf("Ctrl+Click URL = %q, want https://example.com/docs", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for Ctrl+Click URL open")
	}

	sim.InjectMouse(paneInner.X+2, paneInner.Y+3, tcell.Button1, tcell.ModCtrl)
	sim.InjectMouse(paneInner.X+2, paneInner.Y+3, tcell.ButtonNone, tcell.ModNone)
	select {
	case got := <-openedURLs:
		if got != "https://osc8.example.org/page" {
			t.Fatalf("Ctrl+Click OSC 8 = %q, want https://osc8.example.org/page", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for Ctrl+Click OSC 8 open")
	}

	// 3. Ctrl+Click on notes.txt:2 opens Code panel directly onto notes.txt at line 2!
	sim.InjectMouse(paneInner.X+8, paneInner.Y+2, tcell.Button1, tcell.ModCtrl)
	sim.InjectMouse(paneInner.X+8, paneInner.Y+2, tcell.ButtonNone, tcell.ModNone)
	waitFor("Ctrl+Click file:line opened Code panel preview at line 2", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			d := a.state.Drawer
			ch <- a.state.Mode == state.ModeDrawer && d.Open && d.ShowDetail &&
				d.Preview != nil && d.PreviewPath == "notes.txt" && d.PreviewCursor == 2
		})
		return <-ch
	})
	// Close drawer cleanly to return to normal mode.
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	waitFor("drawer closed", func() bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- !a.state.Drawer.Open && a.state.Mode == state.ModeNormal })
		return <-ch
	})

	// 4. Direct scrollback search (`ctrl+b /`) enters Copy Mode searching incrementally, confirms, jumps with `n`, and opens link with `o`.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '/', tcell.ModNone)
	waitFor("ctrl+b / entered Copy Mode search", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.Mode == state.ModeCopy && a.state.CopyMode != nil && a.state.CopyMode.SearchActive
		})
		return <-ch
	})
	for _, r := range "needle" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	// Live incremental search from bottom should jump backward onto row baseRow+2's "needle"!
	waitFor("incremental search jumped to row 2 needle", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			cm := a.state.CopyMode
			ch <- cm != nil && cm.PaneID == paneID && cm.CursorRow == baseRow+2 && cm.CursorCol == 22
		})
		return <-ch
	})
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 'n', tcell.ModNone)
	waitFor("n jumped to row 0 needle", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			cm := a.state.CopyMode
			ch <- cm != nil && !cm.SearchActive && cm.CursorRow == baseRow && cm.CursorCol == 0
		})
		return <-ch
	})
	// Move down 1 line to row 1 ("visit https://example.com/docs for info") and press `o` -> opens URL & exits Copy Mode!
	sim.InjectKey(tcell.KeyRune, 'j', tcell.ModNone)
	sim.InjectKey(tcell.KeyRune, 'o', tcell.ModNone)
	select {
	case got := <-openedURLs:
		if got != "https://example.com/docs" {
			t.Fatalf("Copy Mode o URL = %q, want https://example.com/docs", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for Copy Mode o link open")
	}
	waitFor("exited Copy Mode after opening link", func() bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- a.state.Mode == state.ModeNormal && a.state.CopyMode == nil })
		return <-ch
	})

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestAgentTriageQuickReplyNotificationsAndBroadcastEndToEnd(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not installed on PATH")
	}

	tmpDir := t.TempDir()
	session := fmt.Sprintf("shtri%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	ctrlSock := filepath.Join(tmpDir, "c.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		cmd := exec.CommandContext(sctx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(120, 34)

	a := New(sim, client, Options{
		Session:       session,
		InitialCwd:    tmpDir,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	readState := func(fn func(st *state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.state) })
		return <-ch
	}

	waitFor("initial workspace mounted", func() bool {
		return readState(func(st *state.AppState) bool {
			_, _, p := st.FocusedPane()
			return p != nil && p.TerminalAddr != ""
		})
	})

	// 1. Create a second workspace with a shell running a prompt marker, then switch back to workspace 1.
	ws2Dir := filepath.Join(tmpDir, "bg-agent")
	_ = os.MkdirAll(ws2Dir, 0o755)
	var bgAddr string
	{
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{ControlSocket: ctrlSock}
		if code := cli.Run(ctx, []string{"ws", "new", ws2Dir, "--name", "bg-agent"}, opts, &out, &errBuf); code != 0 {
			t.Fatalf("ship ws new failed (%d): %s", code, errBuf.String())
		}
	}
	waitFor("workspace 2 mounted", func() bool {
		return readState(func(st *state.AppState) bool {
			if len(st.Workspaces) < 2 || st.ActiveWorkspace != 1 {
				return false
			}
			_, _, p := st.FocusedPane()
			if p == nil || p.TerminalAddr == "" {
				return false
			}
			bgAddr = p.TerminalAddr
			return true
		})
	})
	// Prime bgAddr with visible output so Peek preview has deterministic text, then switch back to workspace 0.
	if err := client.SendTerminal(ctx, bgAddr, "echo PEEK_PROMPT_LINE", true); err != nil {
		t.Fatalf("SendTerminal prime: %v", err)
	}
	waitFor("bg shell printed PEEK_PROMPT_LINE", func() bool {
		res, err := client.ReadTerminal(ctx, bgAddr, 8)
		return err == nil && strings.Contains(res.Text, "PEEK_PROMPT_LINE")
	})

	a.post(func() {
		a.state.SwitchWorkspace(0)
		// Simulate an OSC 7501 blocked status event on background terminal bgAddr (workspace 1).
		if tRec := a.state.Terminals[bgAddr]; tRec != nil {
			tRec.Status = &hc.Status{State: "blocked", Kind: "permission", Message: "Allow tool run?"}
		}
		if loc, _, ok := a.state.FindPaneByTerminal(bgAddr); ok {
			a.state.PushRichNotification(buildRichNotification(a.state, loc, "blocked", "permission", "Allow tool run?", "bg-agent: blocked — Allow tool run?"))
		}
		a.recomputeAndSync(ctx)
		a.markDirty()
	})
	waitFor("back on workspace 0 with 1 unread notification", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.ActiveWorkspace == 0 && st.UnreadNotificationCount() == 1
		})
	})

	// 2. Open Agent Board via ctrl+b i -> Quick Reply ('r') sends without switching workspace!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'i', tcell.ModNone)
	waitFor("Agent Board modal opened", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalBoard
		})
	})
	sim.InjectKey(tcell.KeyRune, 'r', tcell.ModNone)
	waitFor("Quick Reply input modal opened targeting bgAddr", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalInput &&
				st.Modal.InputAction == state.InputSendToTerminal && st.Modal.TargetAddr == bgAddr
		})
	})
	for _, r := range "echo QUICK_REPLY_OK" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("bgAddr received QUICK_REPLY_OK while staying on workspace 0", func() bool {
		if !readState(func(st *state.AppState) bool { return st.ActiveWorkspace == 0 && st.UnreadNotificationCount() == 0 }) {
			return false
		}
		res, err := client.ReadTerminal(ctx, bgAddr, 12)
		return err == nil && strings.Contains(res.Text, "QUICK_REPLY_OK")
	})

	// 3. Focus HERD directly via ctrl+b a -> quick-approve 'y' directly from HERD!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'a', tcell.ModNone)
	waitFor("ctrl+b a focused HERD panel directly", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 1
		})
	})
	a.post(func() {
		rows, _ := a.state.SidebarLowerRows()
		for i, r := range rows {
			if r.Kind == state.SidebarRowEntry && r.Entry.TerminalAddr == bgAddr {
				a.state.SelectAgentRow(rows, i)
				break
			}
		}
		a.recomputeAndSync(ctx)
		a.markDirty()
	})
	// Prime a read command in bgAddr to capture quick-approve 'y' + Enter cleanly right from HERD.
	if err := client.SendTerminal(ctx, bgAddr, "read ans && echo GOT_ANS=$ans", true); err != nil {
		t.Fatalf("SendTerminal read: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	sim.InjectKey(tcell.KeyRune, 'y', tcell.ModNone)
	waitFor("quick approve 'y' delivered to blocked bgAddr without switching workspace", func() bool {
		if !readState(func(st *state.AppState) bool { return st.ActiveWorkspace == 0 }) {
			return false
		}
		res, err := client.ReadTerminal(ctx, bgAddr, 12)
		return err == nil && strings.Contains(res.Text, "GOT_ANS=y")
	})
	// Verify strict exact-section focus-first panel toggles across all 4 panels (SPACES, HERD, FILES, CHANGES):
	// On HERD -> ctrl+b w focuses SPACES without collapsing sidebar!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w from HERD focused SPACES without collapsing sidebar", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 0
		})
	})
	// On SPACES -> ctrl+b a focuses HERD without collapsing sidebar!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'a', tcell.ModNone)
	waitFor("ctrl+b a from SPACES focused HERD without collapsing sidebar", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 1
		})
	})
	// On HERD -> ctrl+b a AGAIN toggles sidebar closed!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'a', tcell.ModNone)
	waitFor("ctrl+b a while HERD already focused toggled sidebar closed", func() bool {
		return readState(func(st *state.AppState) bool { return !st.SidebarVisible && st.Mode == state.ModeNormal })
	})
	// Open SPACES -> ctrl+b w AGAIN toggles sidebar closed!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w opened and focused SPACES", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.SidebarVisible && st.Mode == state.ModeNavigate && st.NavigateSection == 0
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'w', tcell.ModNone)
	waitFor("ctrl+b w while SPACES already focused toggled sidebar closed", func() bool {
		return readState(func(st *state.AppState) bool { return !st.SidebarVisible && st.Mode == state.ModeNormal })
	})
	// Open FILES -> ctrl+b d switches focus to CHANGES without closing -> ctrl+b d AGAIN closes Code drawer!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModNone)
	waitFor("ctrl+b f opened and focused FILES", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Mode == state.ModeDrawer && st.Drawer.Tab == 0
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'd', tcell.ModNone)
	waitFor("ctrl+b d from FILES focused CHANGES without closing drawer", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Drawer.Open && st.Mode == state.ModeDrawer && st.Drawer.Tab == 1
		})
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'd', tcell.ModNone)
	waitFor("ctrl+b d while CHANGES already focused closed drawer", func() bool {
		return readState(func(st *state.AppState) bool { return !st.Drawer.Open && st.Mode == state.ModeNormal })
	})
	// Restore SidebarVisible for remaining assertions.
	a.post(func() {
		a.state.SidebarVisible = true
		a.recomputeAndSync(ctx)
	})
	waitFor("returned to normal mode", func() bool {
		return readState(func(st *state.AppState) bool { return st.SidebarVisible && st.Mode == state.ModeNormal })
	})

	// 4. Broadcast / Sync Panes (ctrl+b b): split workspace 0 tab -> enable broadcast -> type command -> BOTH panes receive it!
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)
	var p1Addr, p2Addr string
	waitFor("2 split panes attached in workspace 0", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			tab := a.state.CurrentTab()
			if tab == nil || tab.Layout == nil || len(a.geom.Panes) != 2 {
				ch <- false
				return
			}
			a.runtimesMu.RLock()
			defer a.runtimesMu.RUnlock()
			var addrs []string
			for _, pr := range a.geom.Panes {
				rt := a.runtimes[pr.ID]
				if rt == nil || rt.stream == nil || rt.attaching {
					ch <- false
					return
				}
				addrs = append(addrs, rt.addr)
			}
			p1Addr, p2Addr = addrs[0], addrs[1]
			ch <- p1Addr != "" && p2Addr != "" && p1Addr != p2Addr
		})
		return <-ch
	})

	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'b', tcell.ModNone)
	waitFor("ctrl+b b enabled Broadcast on 2-pane tab", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.Broadcast
		})
	})
	for _, r := range "echo BCAST_SYNC_42" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("both split panes received BCAST_SYNC_42", func() bool {
		r1, e1 := client.ReadTerminal(ctx, p1Addr, 8)
		r2, e2 := client.ReadTerminal(ctx, p2Addr, 8)
		return e1 == nil && e2 == nil &&
			strings.Contains(r1.Text, "BCAST_SYNC_42") &&
			strings.Contains(r2.Text, "BCAST_SYNC_42")
	})

	// Zoom safety guardrail: while zoomed, input must ONLY reach the visible focused pane (never the hidden pane!).
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'z', tcell.ModNone)
	var focusedAddr, hiddenAddr string
	waitFor("tab zoomed to 1 visible pane", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			tab := a.state.CurrentTab()
			_, _, fp := a.state.FocusedPane()
			if tab == nil || !tab.Zoomed || len(a.geom.Panes) != 1 || fp == nil {
				ch <- false
				return
			}
			focusedAddr = fp.TerminalAddr
			if focusedAddr == p1Addr {
				hiddenAddr = p2Addr
			} else {
				hiddenAddr = p1Addr
			}
			ch <- true
		})
		return <-ch
	})
	for _, r := range "echo ZOOM_SAFE_99" {
		sim.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitFor("visible zoomed pane received ZOOM_SAFE_99", func() bool {
		r, err := client.ReadTerminal(ctx, focusedAddr, 8)
		return err == nil && strings.Contains(r.Text, "ZOOM_SAFE_99")
	})
	time.Sleep(150 * time.Millisecond)
	if rHidden, err := client.ReadTerminal(ctx, hiddenAddr, 8); err == nil && strings.Contains(rHidden.Text, "ZOOM_SAFE_99") {
		t.Fatalf("broadcast leaked ZOOM_SAFE_99 into hidden zoomed pane %s!", hiddenAddr)
	}

	// CLI `ship broadcast off` & `ship do ui.notifications --action list`.
	{
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{ControlSocket: ctrlSock}
		if code := cli.Run(ctx, []string{"broadcast", "off"}, opts, &out, &errBuf); code != 0 {
			t.Fatalf("ship broadcast off failed (%d): %s", code, errBuf.String())
		}
		if !readState(func(st *state.AppState) bool { return !st.CurrentTab().Broadcast }) {
			t.Fatalf("expected ship broadcast off to disable Broadcast")
		}
		out.Reset()
		errBuf.Reset()
		if code := cli.Run(ctx, []string{"do", "ui.notifications", "--action", "list"}, opts, &out, &errBuf); code != 0 {
			t.Fatalf("ship do ui.notifications failed (%d): %s", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "bg-agent") {
			t.Fatalf("expected ui.notifications list to include bg-agent alert: %s", out.String())
		}
	}

	// Clean detach.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}
