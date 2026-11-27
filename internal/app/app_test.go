package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/state"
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
		Session:    session,
		HCBinary:   hcPath,
		ConfigPath: filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd: tmpDir,
	})

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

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
		return strings.Contains(readScreen(), "WORKSPACES")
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
		Session:    session,
		HCBinary:   hcPath,
		ConfigPath: filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd: tmpDir,
	})

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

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
		Session:    session,
		HCBinary:   hcPath,
		ExtraEnv:   env,
		ConfigPath: filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd: tmpDir,
	})
	defer a.CloseClient()

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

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

	// 2. Toggle pin via ctrl+b * -> writes herdr.pinned=1 to core and renders ★ in sidebar.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '*', tcell.ModShift)
	waitFor("pinned label reflected in core and UI", func() bool {
		if !strings.Contains(readScreen(), "★") {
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
		Session:    session,
		HCBinary:   hcPath,
		ExtraEnv:   env,
		ConfigPath: filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd: tmpDir,
	})
	defer a.CloseClient()

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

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
