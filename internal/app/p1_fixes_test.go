package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func newOfflineApp(t *testing.T, initialCwd string) *App {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatalf("init sim screen: %v", err)
	}
	scr.SetSize(120, 36)
	t.Cleanup(scr.Fini)
	return New(scr, nil, Options{
		InitialCwd: initialCwd,
		ConfigPath: filepath.Join(t.TempDir(), "missing.toml"),
	})
}

func TestPostFIFOOrderingAndShutdownDrop(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())

	const total = 600
	var got []int
	for i := 0; i < total; i++ {
		idx := i
		a.post(func() {
			got = append(got, idx)
		})
	}
	for {
		fn, ok := a.popAction()
		if !ok {
			break
		}
		fn()
	}
	if len(got) != total {
		t.Fatalf("executed %d actions, want %d", len(got), total)
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("out-of-order action at index %d: got %d", i, v)
		}
	}

	// After shutdown, post must safely drop callbacks without panicking or queuing.
	a.shutdown()
	ran := false
	a.post(func() { ran = true })
	if fn, ok := a.popAction(); ok || fn != nil || ran {
		t.Fatalf("expected post after shutdown to drop callbacks cleanly")
	}
}

func TestPaneRuntimeEnqueueStreamOpStrictFIFO(t *testing.T) {
	rt := &paneRuntime{}
	const total = 50
	var mu sync.Mutex
	var order []int
	done := make(chan struct{})
	for i := 0; i < total; i++ {
		idx := i
		rt.enqueueStreamOp(func() {
			mu.Lock()
			order = append(order, idx)
			if len(order) == total {
				close(done)
			}
			mu.Unlock()
		})
	}
	<-done
	for i, v := range order {
		if v != i {
			t.Fatalf("stream op out of order at %d: got %d", i, v)
		}
	}
}

func TestValidateOpenURLRejectsUnsafeSchemesAndLeadingDash(t *testing.T) {
	good := []string{
		"https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.5",
		"http://localhost:8080/docs",
		"mailto:dev@example.com",
	}
	for _, u := range good {
		if _, err := validateOpenURL(u); err != nil {
			t.Errorf("validateOpenURL(%q) unexpected error: %v", u, err)
		}
	}
	bad := []string{
		"",
		"   ",
		"-evil",
		"--option=https://example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"https://",
		"mailto:",
	}
	for _, u := range bad {
		if _, err := validateOpenURL(u); err == nil {
			t.Errorf("validateOpenURL(%q) = nil, want error", u)
		}
	}
}

func TestSplitEditorCommandAndSafeFileArg(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{"vi"}},
		{"   \t  ", []string{"vi"}},
		{"nvim -u NONE", []string{"nvim", "-u", "NONE"}},
		{`"/Applications/Visual Studio Code.app/Contents/MacOS/Electron" --wait`, []string{"/Applications/Visual Studio Code.app/Contents/MacOS/Electron", "--wait"}},
		{`'/opt/my editor/bin' -f "arg with space"`, []string{"/opt/my editor/bin", "-f", "arg with space"}},
		{`my\ editor --flag`, []string{"my editor", "--flag"}},
	}
	for _, tc := range cases {
		got := splitEditorCommand(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("splitEditorCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
	if got := safeEditorFileArg("-weird.txt"); got != "./-weird.txt" {
		t.Fatalf("safeEditorFileArg(-weird.txt) = %q, want ./-weird.txt", got)
	}
	if got := safeEditorFileArg("+cmd.txt"); got != "./+cmd.txt" {
		t.Fatalf("safeEditorFileArg(+cmd.txt) = %q, want ./+cmd.txt", got)
	}
	if got := safeEditorFileArg("src/main.go"); got != "src/main.go" {
		t.Fatalf("safeEditorFileArg(src/main.go) = %q, want src/main.go", got)
	}

	argvCases := []struct {
		parts []string
		file  string
		line  int
		want  []string
	}{
		{
			parts: []string{"omarchy-launch-editor", "--inline"},
			file:  "ship-herdr/AGENTS.md",
			line:  0,
			want:  []string{"omarchy-launch-editor", "--inline", "ship-herdr/AGENTS.md"},
		},
		{
			parts: []string{"omarchy-launch-editor", "--inline"},
			file:  "ship-herdr/AGENTS.md",
			line:  42,
			want:  []string{"omarchy-launch-editor", "--inline", "ship-herdr/AGENTS.md"},
		},
		{
			parts: []string{"nvim"},
			file:  "src/main.go",
			line:  42,
			want:  []string{"nvim", "+42", "src/main.go"},
		},
		{
			parts: []string{"nvim"},
			file:  "-weird.go",
			line:  0,
			want:  []string{"nvim", "./-weird.go"},
		},
		{
			parts: []string{"code", "--wait"},
			file:  "src/main.go",
			line:  12,
			want:  []string{"code", "--wait", "--goto", "src/main.go:12"},
		},
		{
			parts: []string{"hx"},
			file:  "src/main.go",
			line:  12,
			want:  []string{"hx", "src/main.go:12"},
		},
	}
	for _, tc := range argvCases {
		got := buildEditorArgv(tc.parts, tc.file, tc.line)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("buildEditorArgv(%v, %q, %d) = %#v, want %#v", tc.parts, tc.file, tc.line, got, tc.want)
		}
	}
}

func TestHandleCoreEventMalformedJSONDoesNotCorruptTerminal(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())
	fg := &hc.Foreground{Name: "claude", Cwd: "/repo"}
	a.state.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "running",
		Title:      "keep-title",
		Turn:       7,
		Keep:       true,
		Cols:       120,
		Rows:       40,
		Labels:     map[string]string{"herdr.pinned": "1"},
		Foreground: fg,
	}

	ctx := context.Background()
	bad := json.RawMessage(`{not-valid-json`)
	for _, typ := range []string{"lost", "keep", "finished", "turn", "title", "labels", "size", "foreground"} {
		a.applyCoreEvent(ctx, hc.EventNotification{
			Method:   "event",
			Type:     typ,
			Terminal: "t1",
			Data:     bad,
		})
	}

	got := a.state.Terminals["t1"]
	if got.State != "running" || got.Title != "keep-title" || got.Turn != 7 || !got.Keep || got.Cols != 120 || got.Rows != 40 || got.Labels["herdr.pinned"] != "1" || got.Foreground == nil {
		t.Fatalf("malformed JSON corrupted terminal state: %+v", got)
	}
}

func TestOpenDrawerFileAtLineCrossDirNotClobbered(t *testing.T) {
	wsDir := t.TempDir()
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "note.txt"), []byte("line1\nline2\nline3\n"), 0o600); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}

	a := newOfflineApp(t, wsDir)
	a.state.AddWorkspace("ws", wsDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "running", Cwd: wsDir}

	ctx := context.Background()
	a.openDrawerFileAtLine(ctx, otherDir, "note.txt", "", 2)

	if a.state.Drawer.RootDir != otherDir {
		t.Fatalf("Drawer.RootDir was clobbered: got %q, want %q", a.state.Drawer.RootDir, otherDir)
	}
	if !a.state.Drawer.ShowDetail {
		t.Fatalf("expected Drawer.ShowDetail to remain true after openDrawerFileAtLine")
	}
	if a.state.Drawer.LastTargetRoot != wsDir {
		t.Fatalf("LastTargetRoot = %q, want %q", a.state.Drawer.LastTargetRoot, wsDir)
	}
}

func TestConcurrentSendToFocusedAndDisposePaneRuntime(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())
	_, _, pane := a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	if pane == nil {
		t.Fatal("expected initial pane")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			a.runtimesMu.Lock()
			a.runtimes[pane.ID] = &paneRuntime{
				paneID: pane.ID,
				addr:   "t1",
				vt:     vt.NewPaneVT(80, 24, 100),
			}
			a.runtimesMu.Unlock()
			a.disposePaneRuntime(pane.ID)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = a.sendToFocused([]byte("a"))
			_ = a.PaneVT(pane.ID)
		}
	}()
	wg.Wait()
}

func TestRunUpdateCommandInTabRemoteOnlyWorkspaceCreatesLocalWorkspace(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	runCh := make(chan hc.RunParams, 1)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		helloReply := `{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":["resize_notifications","automatic_input"]}}` + "\n"
		if _, err := serverConn.Write([]byte(helloReply)); err != nil {
			return
		}
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			var res any = map[string]any{}
			if req.Method == "terminal.run" {
				var p hc.RunParams
				_ = json.Unmarshal(req.Params, &p)
				select {
				case runCh <- p:
				default:
				}
				res = hc.Terminal{
					Address: "t-upd",
					State:   "running",
					Cwd:     p.Cwd,
					Labels:  p.Labels,
				}
			}
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  res,
			})
			if _, err := serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply)); err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	localDir := t.TempDir()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatalf("init sim screen: %v", err)
	}
	scr.SetSize(120, 36)
	t.Cleanup(scr.Fini)

	a := New(scr, client, Options{
		InitialCwd: localDir,
		ConfigPath: filepath.Join(localDir, "missing.toml"),
	})
	// Only a remote SSH workspace exists.
	a.state.AddWorkspace("prod", "/srv/app", "prod-ssh", "t-remote")

	a.runUpdateCommandInTab(ctx, &state.UpdateNotice{
		LatestVersion: "0.1.6",
		HasUpdate:     true,
		CanRunInTab:   true,
		UpdateCommand: "echo updated",
	})

	var gotRun hc.RunParams
	select {
	case gotRun = <-runCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for terminal.run RPC")
	}
	if gotRun.On != "" {
		t.Fatalf("expected update command to run locally (On=\"\"), got On=%q", gotRun.On)
	}
	if gotRun.Cwd != localDir {
		t.Fatalf("expected local cwd %q, got %q", localDir, gotRun.Cwd)
	}
	if len(a.state.Workspaces) != 2 {
		t.Fatalf("expected new local workspace created alongside remote, got %d workspaces", len(a.state.Workspaces))
	}
	activeWS := a.state.CurrentWorkspace()
	if activeWS == nil || activeWS.Machine != "" || activeWS.SourceSpaceID == "" {
		t.Fatalf("expected focused local workspace with SourceSpaceID, got %+v", activeWS)
	}
	activeTab := a.state.CurrentTab()
	if activeTab == nil || activeTab.SourceTabID == "" || activeTab.Name != "Update v0.1.6" {
		t.Fatalf("expected Update v0.1.6 tab with SourceTabID, got %+v", activeTab)
	}
}

func TestAccidentPreventionGuards(t *testing.T) {
	ctx := context.Background()
	a := newOfflineApp(t, t.TempDir())

	// 1. Default ConfirmClose is true out of the box.
	if !config.Default().ConfirmClose || !a.cfg.ConfirmClose {
		t.Fatalf("expected default ConfirmClose=true")
	}

	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/ws1", Foreground: &hc.Foreground{Name: "claude"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/ws1", Foreground: &hc.Foreground{Name: "codex"}}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/ws2", Foreground: &hc.Foreground{Name: "gemini"}}
	a.state.AddWorkspace("ws-one", "/srv/ws1", "", "t1")
	a.state.AddTab(0, "", "t2")
	a.state.AddWorkspace("ws-two", "/srv/ws2", "", "t3")
	a.state.SwitchWorkspace(0)
	a.state.SwitchTab(0)
	a.renderNow()

	// 2. Right-click (Button2) AND middle-click (Button3) on a tab ALWAYS open ModalConfirm,
	// even if the user disabled ConfirmClose in config.
	a.cfg.ConfirmClose = false
	if len(a.geom.TabHits) < 2 {
		t.Fatalf("expected at least 2 tab hits, got %d", len(a.geom.TabHits))
	}
	tabHit := a.geom.TabHits[1].Rect

	for _, btn := range []tcell.ButtonMask{tcell.Button2, tcell.Button3} {
		a.handleMouse(ctx, tcell.NewEventMouse(tabHit.X+1, tabHit.Y, btn, tcell.ModNone))
		a.handleMouse(ctx, tcell.NewEventMouse(tabHit.X+1, tabHit.Y, tcell.ButtonNone, tcell.ModNone))
		if a.state.Modal == nil || a.state.Modal.Kind != state.ModalConfirm || a.state.Modal.ConfirmAction != state.ConfirmCloseTab {
			t.Fatalf("button %v on tab did not open ConfirmCloseTab modal: %+v", btn, a.state.Modal)
		}
		// Display name & pane count should be populated even for an unnamed tab.
		if strings.Contains(a.state.Modal.ConfirmMessage, `""`) || !strings.Contains(a.state.Modal.ConfirmMessage, "1 pane") {
			t.Fatalf("unexpected tab confirm message: %q", a.state.Modal.ConfirmMessage)
		}
		a.renderNow()

		// Right-clicking inside the modal box on Confirm must NOT confirm.
		for _, b := range a.geom.Modal.Buttons {
			if b.ID == "confirm" {
				a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X, b.Rect.Y, tcell.Button2, tcell.ModNone))
				a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X, b.Rect.Y, tcell.ButtonNone, tcell.ModNone))
			}
		}
		if a.state.Modal == nil || len(a.state.Workspaces[0].Tabs) != 2 {
			t.Fatalf("right-clicking inside confirm modal should not confirm")
		}

		// Clicking outside modal box (with either left or right button) cancels safely.
		a.handleMouse(ctx, tcell.NewEventMouse(0, 0, btn, tcell.ModNone))
		a.handleMouse(ctx, tcell.NewEventMouse(0, 0, tcell.ButtonNone, tcell.ModNone))
		if a.state.Modal != nil || len(a.state.Workspaces[0].Tabs) != 2 {
			t.Fatalf("clicking outside modal with button %v should cancel and preserve tabs", btn)
		}
	}

	// 3. Pressing Enter in ModalConfirm defaults to Cancel (Selected == 0);
	// Tab -> Enter (Selected == 1) confirms.
	a.state.Modal = a.confirmCloseTabModal(0, 1)
	a.handleConfirmModalKey(ctx, a.state.Modal, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.Modal != nil || len(a.state.Workspaces[0].Tabs) != 2 {
		t.Fatalf("accidental Enter on confirm modal should cancel, got modal=%+v tabs=%d", a.state.Modal, len(a.state.Workspaces[0].Tabs))
	}

	a.state.Modal = a.confirmCloseTabModal(0, 1)
	a.handleConfirmModalKey(ctx, a.state.Modal, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if a.state.Modal.Selected != 1 {
		t.Fatalf("expected Tab to select Confirm (1), got %d", a.state.Modal.Selected)
	}
	a.handleConfirmModalKey(ctx, a.state.Modal, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.Modal != nil || len(a.state.Workspaces[0].Tabs) != 1 {
		t.Fatalf("Tab + Enter should confirm closing tab, got modal=%+v tabs=%d", a.state.Modal, len(a.state.Workspaces[0].Tabs))
	}

	// 4. Sidebar 'd' in HERD must NOT close a workspace; 'd' in SPACES targets SelectedWorkspace
	// (not blindly ActiveWorkspace) and always confirms even when ConfirmClose == false.
	a.state.FocusedDockPane = state.DockSpacesPaneID
	a.state.NavigateSection = 1 // HERD
	a.renderNow()
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if a.state.Modal != nil || len(a.state.Workspaces) != 2 {
		t.Fatalf("pressing 'd' in HERD should be a no-op, got modal=%+v workspaces=%d", a.state.Modal, len(a.state.Workspaces))
	}

	// Pressing 'c' in HERD opens ConfirmInterruptAgent instead of firing Ctrl+C immediately.
	a.state.SyncSelectedAgentRow(a.geom.SidebarLowerRows)
	for i, row := range a.geom.SidebarLowerRows {
		if row.Kind == state.SidebarRowEntry {
			a.state.SelectAgentRow(a.geom.SidebarLowerRows, i)
			break
		}
	}
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'c', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalConfirm || a.state.Modal.ConfirmAction != state.ConfirmInterruptAgent {
		t.Fatalf("pressing 'c' in HERD should open ConfirmInterruptAgent modal, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// Pressing 'd' in SPACES while ActiveWorkspace=0 and SelectedWorkspace=1 targets ws 1 and opens modal.
	a.state.NavigateSection = 0
	a.state.ActiveWorkspace = 0
	a.state.SelectedWorkspace = 1
	a.state.SelectedSpaceTab = -1
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.ConfirmAction != state.ConfirmCloseWorkspace || a.state.Modal.TargetWS != 1 {
		t.Fatalf("pressing 'd' in SPACES should confirm closing SelectedWorkspace 1, got %+v", a.state.Modal)
	}
	if !strings.Contains(a.state.Modal.ConfirmMessage, "ws-two") || !strings.Contains(a.state.Modal.ConfirmMessage, "1 tab") {
		t.Fatalf("unexpected workspace confirm message: %q", a.state.Modal.ConfirmMessage)
	}
}

func TestReadStreamLoopMode2026TimeoutFlush(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	readyCh := make(chan struct{})
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":["resize_notifications","automatic_input"]}}` + "\n"))
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			if req.Method == "terminal.attach" {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"channel":              1,
						"terminal":             map[string]any{"address": "t1", "cols": 40, "rows": 6, "state": "live"},
						"resize_notifications": true,
					},
				})
				_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply))
				close(readyCh)
				// Drain incoming client credit/control frames concurrently so synchronous net.Pipe never deadlocks.
				go func() {
					for {
						if _, err := hc.ReadFrame(serverConn); err != nil {
							return
						}
					}
				}()
				// Send initial frame, then an unclosed ?2026h redraw to verify 200ms safety flush.
				_, _ = serverConn.Write(hc.EncodeFrame(1, hc.FrameData, []byte("STABLE_FRAME")))
				time.Sleep(30 * time.Millisecond)
				_, _ = serverConn.Write(hc.EncodeFrame(1, hc.FrameData, []byte("\x1b[?2026h\x1b[2J\x1b[HFLUSHED_BY_TIMER")))
				// Keep pipe open until test completes.
				time.Sleep(2 * time.Second)
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	a := newOfflineApp(t, t.TempDir())
	pvt := vt.NewPaneVT(40, 6, 100)
	pvt.DrainReplies(func([]byte) {})
	defer pvt.Close()
	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 40, Rows: 6})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	<-readyCh

	rt := &paneRuntime{paneID: 1, addr: "t1", vt: pvt, stream: stream, ptyCols: 40, ptyRows: 6}
	a.runtimesMu.Lock()
	a.runtimes[1] = rt
	a.runtimesMu.Unlock()

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		a.readStreamLoop(rt, stream)
	}()

	topLine := func() string {
		return pvt.LineText(pvt.ViewportTopAbsRow())
	}

	// Wait for STABLE_FRAME first.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(topLine(), "STABLE_FRAME") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(topLine(), "STABLE_FRAME") {
		t.Fatalf("expected STABLE_FRAME, got %q", topLine())
	}

	// Wait for the 200ms safety timer to auto-flush FLUSHED_BY_TIMER even though ?2026l never arrived.
	deadline = time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(topLine(), "FLUSHED_BY_TIMER") && !pvt.SyncActive() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(topLine(), "FLUSHED_BY_TIMER") || pvt.SyncActive() {
		t.Fatalf("expected 200ms safety timer to flush FLUSHED_BY_TIMER, sync=%v line=%q", pvt.SyncActive(), topLine())
	}
	_ = stream.Close()
	<-loopDone
}

func TestDrawerShiftOOpensFileInSystemApp(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "preview.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G'}, 0o600); err != nil {
		t.Fatal(err)
	}

	a := newOfflineApp(t, dir)
	a.state.AddWorkspace("demo", dir, "", "t1")
	a.state.FocusedDockPane = state.DockFilesPaneID
	a.state.Drawer.Open = true
	a.state.Drawer.RootDir = dir
	a.state.Drawer.PreviewPath = "preview.png"
	a.state.Drawer.ShowDetail = true
	a.state.Drawer.Focus = 1 // DrawerFocusDetail

	var opened []string
	a.openPathFn = func(p string) error {
		opened = append(opened, p)
		return nil
	}

	a.handleDrawerKey(context.Background(), tcell.NewEventKey(tcell.KeyRune, 'O', tcell.ModShift))
	if len(opened) != 1 || opened[0] != imgPath {
		t.Fatalf("expected Shift+O to open %q, got %v (toast=%+v)", imgPath, opened, a.state.Toast)
	}

	// Remote workspaces must refuse local system open cleanly.
	a.state.Drawer.Machine = "prod-ssh"
	a.handleDrawerKey(context.Background(), tcell.NewEventKey(tcell.KeyRune, 'O', tcell.ModShift))
	if len(opened) != 1 {
		t.Fatalf("expected remote file to be rejected from local system open, got %v", opened)
	}
}

func TestVisiblePaneResizesImmediatelyWhenDrawerOpens(t *testing.T) {
	if !vt.ContainsScreenClear([]byte("abc\x1b[2Jdef")) || vt.ContainsScreenClear([]byte("\x1b[3J")) || vt.ContainsScreenClear([]byte("hello")) {
		t.Fatalf("ContainsScreenClear mismatch")
	}

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	resizeCh := make(chan [2]uint16, 8)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":["resize_notifications","automatic_input"]}}` + "\n"))
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel == 1 && f.Kind == hc.FrameResize {
				if c, r, derr := hc.DecodeResizePayload(f.Payload); derr == nil {
					select {
					case resizeCh <- [2]uint16{c, r}:
					default:
					}
				}
				continue
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			if req.Method == "terminal.attach" {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"channel":              1,
						"terminal":             map[string]any{"address": "t1", "cols": 90, "rows": 32, "state": "live"},
						"resize_notifications": true,
					},
				})
				_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply))
			} else if req.Method == "events.subscribe" {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"channel": 2},
				})
				_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply))
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	evSub, err := client.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer evSub.Close()

	a := newOfflineApp(t, t.TempDir())
	a.client = client
	a.evSub = evSub
	a.state.CoreConnected = true
	a.windowFocused = true
	_, _, pane := a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	pvt := vt.NewPaneVT(90, 32, 100)
	pvt.DrainReplies(func([]byte) {})
	defer pvt.Close()

	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 90, Rows: 32})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	a.runtimesMu.Lock()
	a.runtimes[pane.ID] = &paneRuntime{
		paneID:  pane.ID,
		addr:    "t1",
		vt:      pvt,
		stream:  stream,
		focused: true,
		cols:    90,
		rows:    32,
		ptyCols: 90,
		ptyRows: 32,
	}
	a.runtimesMu.Unlock()

	// Opening Code drawer focuses ModeDrawer (paneFocused=false), yet because windowFocused=true,
	// the visible pane MUST immediately send a FrameResize for its narrower viewport!
	a.state.Drawer.Open = true
	a.state.FocusedDockPane = state.DockFilesPaneID
	a.recomputeAndSync(ctx)

	select {
	case got := <-resizeCh:
		if got[0] >= 90 {
			t.Fatalf("expected narrower FrameResize when drawer opened, got %dx%d", got[0], got[1])
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for FrameResize when Code drawer opened")
	}
}

func TestReadStreamLoopFreezesViewportAcrossClearBurst(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	readyCh := make(chan struct{})
	sendRedrawCh := make(chan struct{})
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test"}}` + "\n"))
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			if req.Method == "terminal.attach" {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"channel":  1,
						"terminal": map[string]any{"address": "t1", "cols": 40, "rows": 6, "state": "live"},
					},
				})
				_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply))
				close(readyCh)
				go func() {
					for {
						if _, err := hc.ReadFrame(serverConn); err != nil {
							return
						}
					}
				}()
				_, _ = serverConn.Write(hc.EncodeFrame(1, hc.FrameData, []byte("STABLE_BEFORE_CLEAR")))
				time.Sleep(20 * time.Millisecond)
				// Emit a bare CSI 2J clear without Mode 2026; pane MUST stay frozen on STABLE_BEFORE_CLEAR.
				_, _ = serverConn.Write(hc.EncodeFrame(1, hc.FrameData, []byte("\x1b[2J\x1b[H")))
				<-sendRedrawCh
				_, _ = serverConn.Write(hc.EncodeFrame(1, hc.FrameData, []byte("REDRAWN_AFTER_CLEAR")))
				time.Sleep(2 * time.Second)
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	a := newOfflineApp(t, t.TempDir())
	pvt := vt.NewPaneVT(40, 6, 100)
	pvt.DrainReplies(func([]byte) {})
	defer pvt.Close()
	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 40, Rows: 6})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	<-readyCh

	rt := &paneRuntime{paneID: 1, addr: "t1", vt: pvt, stream: stream, ptyCols: 40, ptyRows: 6}
	a.runtimesMu.Lock()
	a.runtimes[1] = rt
	a.runtimesMu.Unlock()

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		a.readStreamLoop(rt, stream)
	}()

	viewportLine0 := func() string {
		var b strings.Builder
		pvt.WithViewportRead(func(v *vt.ViewportView) {
			for x := 0; x < 40; x++ {
				if c := v.CellAt(x, 0); c != nil && c.Content != "" {
					b.WriteString(c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(b.String(), " ")
	}

	// Wait until bare CSI 2J freezes the pane, and verify it STILL renders STABLE_BEFORE_CLEAR (not blank!).
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if pvt.IsFrozen() {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !pvt.IsFrozen() {
		t.Fatalf("expected CSI 2J clear burst to freeze viewport")
	}
	if got := viewportLine0(); !strings.Contains(got, "STABLE_BEFORE_CLEAR") {
		t.Fatalf("frozen viewport flashed blank instead of holding STABLE_BEFORE_CLEAR, got %q", got)
	}

	// Now deliver the redraw payload and verify the burst timer unfreezes cleanly to REDRAWN_AFTER_CLEAR.
	close(sendRedrawCh)
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if !pvt.IsFrozen() && strings.Contains(viewportLine0(), "REDRAWN_AFTER_CLEAR") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pvt.IsFrozen() || !strings.Contains(viewportLine0(), "REDRAWN_AFTER_CLEAR") {
		t.Fatalf("expected unfrozen REDRAWN_AFTER_CLEAR after burst settle, frozen=%v line=%q", pvt.IsFrozen(), viewportLine0())
	}

	_ = stream.Close()
	<-loopDone
}

func TestUnfocusedResizePushesWhenSoleViewerAndYieldsWhenOwnedByOther(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	resizeCh := make(chan [2]uint16, 8)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"generation":1,"version":"0.1.0","core":{"id":"c","name":"local"},"framed":true,"methods":[],"features":[]}}` + "\n"))
		for {
			frame, err := hc.ReadFrame(br)
			if err != nil {
				return
			}
			if frame.Channel == 0 && frame.Kind == hc.FrameData {
				var req struct {
					ID     uint64 `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(frame.Payload, &req)
				switch req.Method {
				case "events.subscribe":
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"channel": 99}})
					_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
				case "terminal.attach":
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"channel": 2, "terminal": map[string]any{"address": "t1", "cols": 90, "rows": 32, "state": "live"}, "resize_notifications": true}})
					_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
				}
				continue
			}
			if frame.Channel == 2 && frame.Kind == hc.FrameResize {
				c, r, err := hc.DecodeResizePayload(frame.Payload)
				if err == nil {
					resizeCh <- [2]uint16{c, r}
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()
	evSub, err := client.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer evSub.Close()

	a := newOfflineApp(t, t.TempDir())
	a.client = client
	a.evSub = evSub
	a.state.CoreConnected = true
	a.windowFocused = false // unfocused (e.g. another tiling-WM app has focus)
	_, _, pane := a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	pvt := vt.NewPaneVT(90, 32, 100)
	pvt.DrainReplies(func([]byte) {})
	defer pvt.Close()

	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 90, Rows: 32})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	a.runtimesMu.Lock()
	a.runtimes[pane.ID] = &paneRuntime{
		paneID:  pane.ID,
		addr:    "t1",
		vt:      pvt,
		stream:  stream,
		focused: false,
		cols:    90,
		rows:    32,
		ptyCols: 90,
		ptyRows: 32,
	}
	a.runtimesMu.Unlock()

	// 1. Unfocused resize when no other viewer owns t1: ship MUST push FrameResize so tiling-WM
	// resizes reflow cleanly even while unfocused.
	a.screen.(tcell.SimulationScreen).SetSize(160, 40)
	a.recomputeAndSync(ctx)

	select {
	case got := <-resizeCh:
		if got[0] <= 90 {
			t.Fatalf("expected wider FrameResize while unfocused sole viewer, got %dx%d", got[0], got[1])
		}
		// Simulate herdr-core confirming ship's own resize.
		a.syncTerminalPTYSize("t1", int(got[0]), int(got[1]))
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for FrameResize while unfocused sole viewer")
	}

	// 2. Another viewer (e.g. herdr-app) takes ownership by resizing t1 to external dims 72x25:
	// subsequent unfocused resizes of ship MUST yield and NOT fight herdr-app!
	a.syncTerminalPTYSize("t1", 72, 25)
	a.screen.(tcell.SimulationScreen).SetSize(180, 40)
	a.recomputeAndSync(ctx)

	select {
	case got := <-resizeCh:
		t.Fatalf("expected unfocused ship to yield when owned by another viewer, but sent FrameResize %dx%d", got[0], got[1])
	case <-time.After(150 * time.Millisecond):
	}

	// 3. Refocusing ship reclaims ownership and pushes ship's exact viewport size.
	a.windowFocused = true
	a.recomputeAndSync(ctx)

	select {
	case got := <-resizeCh:
		if got[0] <= 100 {
			t.Fatalf("expected refocused ship to reclaim wider viewport, got %dx%d", got[0], got[1])
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for FrameResize on refocus")
	}
}

func TestUnfocusedRapidResizesDoNotSelfSabotageAndFocusResizeEmitsSingleOrderedRPC(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	type rpcEv struct {
		kind string
		cols uint16
		rows uint16
	}
	rpcCh := make(chan rpcEv, 16)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"generation":1,"version":"0.1.0","core":{"id":"c","name":"local"},"framed":true,"methods":[],"features":[]}}` + "\n"))
		for {
			frame, err := hc.ReadFrame(br)
			if err != nil {
				return
			}
			if frame.Channel == 0 && frame.Kind == hc.FrameData {
				var req struct {
					ID     uint64 `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(frame.Payload, &req)
				switch req.Method {
				case "events.subscribe":
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"channel": 99}})
					_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
				case "terminal.attach":
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"channel": 2, "terminal": map[string]any{"address": "t1", "cols": 90, "rows": 32, "state": "live"}, "resize_notifications": true}})
					_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
				}
				continue
			}
			if frame.Channel == 2 {
				switch frame.Kind {
				case hc.FrameFocus:
					rpcCh <- rpcEv{kind: "focus"}
				case hc.FrameResize:
					if c, r, err := hc.DecodeResizePayload(frame.Payload); err == nil {
						rpcCh <- rpcEv{kind: "resize", cols: c, rows: r}
					}
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()
	evSub, err := client.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer evSub.Close()

	a := newOfflineApp(t, t.TempDir())
	a.client = client
	a.evSub = evSub
	a.state.CoreConnected = true
	a.windowFocused = false
	_, _, pane := a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	pvt := vt.NewPaneVT(90, 32, 100)
	pvt.DrainReplies(func([]byte) {})
	pvt.Write([]byte("live content"))
	defer pvt.Close()

	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 90, Rows: 32})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	rt := &paneRuntime{
		paneID:           pane.ID,
		addr:             "t1",
		vt:               pvt,
		stream:           stream,
		focused:          false,
		cols:             90,
		rows:             32,
		ptyCols:          90,
		ptyRows:          32,
		resizeFreezeWake: make(chan struct{}, 1),
	}
	a.runtimesMu.Lock()
	a.runtimes[pane.ID] = rt
	a.runtimesMu.Unlock()

	// 1. Rapid unfocused drags A -> B -> C before echo B arrives: echo B must match recentResizes
	// and NOT falsely flip ownedByOther = true!
	a.screen.(tcell.SimulationScreen).SetSize(120, 36)
	a.recomputeAndSync(ctx)
	evB := <-rpcCh
	if evB.kind != "resize" {
		t.Fatalf("expected resize B, got %+v", evB)
	}
	a.screen.(tcell.SimulationScreen).SetSize(140, 36)
	a.recomputeAndSync(ctx)
	evC := <-rpcCh
	if evC.kind != "resize" {
		t.Fatalf("expected resize C, got %+v", evC)
	}
	// Late echo of B arrives after C was already sent:
	a.syncTerminalPTYSize("t1", int(evB.cols), int(evB.rows))
	a.runtimesMu.RLock()
	owned := rt.ownedByOther
	a.runtimesMu.RUnlock()
	if owned {
		t.Fatalf("pipelined echo of ship's own resize B falsely set ownedByOther=true")
	}

	// Late duplicate sync of B after unfreeze must NOT re-freeze the live pane.
	pvt.UnfreezeViewport()
	a.syncTerminalPTYSize("t1", int(evB.cols), int(evB.rows))
	if pvt.IsFrozen() {
		t.Fatalf("duplicate syncTerminalPTYSize on unchanged dims re-froze live pane")
	}

	// 2. Simultaneous viewportChanged && focusChanged must send Focus BEFORE Resize and only ONE Resize.
	a.windowFocused = true
	a.screen.(tcell.SimulationScreen).SetSize(160, 40)
	a.recomputeAndSync(ctx)

	first := <-rpcCh
	second := <-rpcCh
	if first.kind != "focus" || second.kind != "resize" {
		t.Fatalf("expected Focus then single Resize, got %+v then %+v", first, second)
	}
	select {
	case extra := <-rpcCh:
		t.Fatalf("expected no duplicate Resize RPC, got extra %+v", extra)
	case <-time.After(120 * time.Millisecond):
	}
}

func TestControlPaneBreakMoveFocusDefaultAndStatusSnapshotKeys(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws1"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/tmp/ws1"}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/tmp/ws2"}
	a.state.AddWorkspace("ws1", "/tmp/ws1", "", "t1")
	a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	_, _, p3 := a.state.AddWorkspace("ws2", "/tmp/ws2", "", "t3")
	a.state.SwitchWorkspace(1) // focus is ws2/t3

	// I2 & I3: StatusSnapshot JSON always emits zoomed, broadcast, drawer_open, active_workspace_id, active_workspace_index.
	snap := a.buildStatusSnapshot()
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal StatusSnapshot: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal StatusSnapshot map: %v", err)
	}
	for _, key := range []string{"zoomed", "broadcast", "drawer_open", "active_workspace_id", "active_workspace_index"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("StatusSnapshot JSON missing key %q: %s", key, string(raw))
		}
	}

	// D2: pane.break on background pane t2 defaults focus=false so ws2/p3 stays focused!
	resp := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "pane.break",
		Args:    map[string]any{"terminal": "t2"},
	})
	if !resp.OK {
		t.Fatalf("pane.break background failed: %+v", resp)
	}
	_, _, curPane := a.state.FocusedPane()
	if a.state.ActiveWorkspace != 1 || curPane == nil || curPane.ID != p3.ID {
		t.Fatalf("pane.break on background pane stole focus: ws=%d pane=%+v", a.state.ActiveWorkspace, curPane)
	}

	// D2: pane.move on background pane t2 with explicit focus=true DOES switch focus.
	respMove := a.handleControlDo(context.Background(), control.Request{
		Op:      "do",
		Command: "pane.move",
		Args:    map[string]any{"terminal": "t2", "to": "ws:ws1", "tab": "1", "focus": true},
	})
	if !respMove.OK {
		t.Fatalf("pane.move with focus=true failed: %+v", respMove)
	}
	_, _, curPane = a.state.FocusedPane()
	if a.state.ActiveWorkspace != 0 || curPane == nil || curPane.TerminalAddr != "t2" {
		t.Fatalf("pane.move with focus=true did not focus moved pane: ws=%d pane=%+v", a.state.ActiveWorkspace, curPane)
	}
}

func TestCloseKeepClearsWhereAndSpaceLabelsAndPreventsReadoption(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	labelCh := make(chan map[string]string, 4)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"generation":1,"version":"0.1.0","core":{"id":"c","name":"local"},"framed":true,"methods":[],"features":[]}}` + "\n"))
		for {
			frame, err := hc.ReadFrame(br)
			if err != nil {
				return
			}
			if frame.Channel != 0 || frame.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(frame.Payload, &req)
			if req.Method == "terminal.label" {
				var lp struct {
					Terminal string            `json:"terminal"`
					Labels   map[string]string `json:"labels"`
				}
				_ = json.Unmarshal(req.Params, &lp)
				if lp.Terminal == "t2" {
					labelCh <- lp.Labels
				}
				resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
				_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	a := newOfflineApp(t, t.TempDir())
	a.client = client
	a.state.CoreConnected = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws"}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/tmp/ws",
		Labels: map[string]string{"where": "ws / 1", "herdr.space": "sp-1", "herdr.tab": "tb-1"},
	}
	a.state.AddWorkspace("ws", "/tmp/ws", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	loc := state.PaneLocation{WorkspaceIdx: 0, TabIdx: 0, PaneID: p2.ID, TerminalAddr: "t2"}

	// Close pane with keep (killTerminal=false): clears where/herdr.space/herdr.tab and lists t2 as Unmounted!
	a.closePaneByLocationWithKill(ctx, loc, p2.ID, false)

	select {
	case cleared := <-labelCh:
		if cleared["where"] != "" || cleared["herdr.space"] != "" || cleared["herdr.tab"] != "" || cleared["ship.detached"] != "1" {
			t.Fatalf("expected empty strings for where/herdr.space/herdr.tab and ship.detached=1, got %+v", cleared)
		}
		if _, hasWhere := cleared["where"]; !hasWhere {
			t.Fatalf("missing where clear in %+v", cleared)
		}
		if _, hasSpace := cleared["herdr.space"]; !hasSpace {
			t.Fatalf("missing herdr.space clear in %+v", cleared)
		}
		if _, hasTab := cleared["herdr.tab"]; !hasTab {
			t.Fatalf("missing herdr.tab clear in %+v", cleared)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for LabelTerminal clear on close --keep")
	}

	// Local record must have no stale where/space/tab labels, must be tagged ship.detached=1,
	// must NOT re-adopt (even if an in-flight labels event carries stale herdr.space), and must appear in ls Unmounted.
	if _, ok := a.state.Terminals["t2"].Labels["where"]; ok {
		t.Fatalf("expected local where label deleted")
	}
	if a.state.Terminals["t2"].Labels["ship.detached"] != "1" {
		t.Fatalf("expected local ship.detached=1, got %+v", a.state.Terminals["t2"].Labels)
	}
	a.detachingAddrs["t2"] = 1
	stale := &hc.Terminal{Address: "t2", State: "live", Cwd: "/tmp/ws", Labels: map[string]string{"herdr.space": "sp-1"}}
	a.tryAdoptTerminal(ctx, stale)
	if _, _, found := a.state.FindPaneByTerminal("t2"); found {
		t.Fatalf("in-flight stale labels event erroneously re-adopted detaching terminal t2")
	}
	delete(a.detachingAddrs, "t2")
	a.tryAdoptTerminal(ctx, a.state.Terminals["t2"])
	if _, _, found := a.state.FindPaneByTerminal("t2"); found {
		t.Fatalf("kept terminal t2 was erroneously re-adopted")
	}
	ls := a.state.BuildLSSnapshot(false)
	if len(ls.Unmounted) != 1 || ls.Unmounted[0].Terminal != "t2" {
		t.Fatalf("expected kept terminal t2 in BuildLSSnapshot.Unmounted, got %+v", ls.Unmounted)
	}

	// t4f R1: `pane.join` accepts an unmounted live terminal, mounts it in the active tab, and clears ship.detached!
	joinResp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "pane.join",
		Args:    map[string]any{"source": "t2", "direction": "horizontal"},
	})
	if !joinResp.OK {
		t.Fatalf("pane.join unmounted terminal failed: %+v", joinResp)
	}
	if _, _, found := a.state.FindPaneByTerminal("t2"); !found {
		t.Fatalf("expected pane.join to mount unmounted terminal t2")
	}
	if _, stillDetached := a.state.Terminals["t2"].Labels["ship.detached"]; stillDetached {
		t.Fatalf("expected pane.join to clear local ship.detached label")
	}
	sawDetachedClear := false
	deadline := time.After(1500 * time.Millisecond)
	for !sawDetachedClear {
		select {
		case cleared := <-labelCh:
			if v, ok := cleared["ship.detached"]; ok && v == "" {
				sawDetachedClear = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for ship.detached clear on pane.join")
		}
	}

	// t4n #3: Focusing a detached sub-agent whose parent is mounted mounts it AND clears ship.detached!
	parentAddr := "t1"
	a.state.Terminals["t3"] = &hc.Terminal{
		Address: "t3", State: "live", Parent: &parentAddr, Cwd: "/tmp/ws",
		Labels: map[string]string{"ship.detached": "1"},
	}
	focusSubResp := a.ctrlFocus(ctx, map[string]any{"target": "t3"})
	if !focusSubResp.OK {
		t.Fatalf("ctrlFocus detached sub-agent failed: %+v", focusSubResp)
	}
	if _, _, found := a.state.FindPaneByTerminal("t3"); !found {
		t.Fatalf("expected ctrlFocus to mount detached sub-agent t3")
	}
	if _, stillDetached := a.state.Terminals["t3"].Labels["ship.detached"]; stillDetached {
		t.Fatalf("expected ctrlFocus on detached sub-agent to clear local ship.detached label")
	}
}

func TestBurstKeystrokeBatchingCoalescesSingleSendInput(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	inputCh := make(chan string, 8)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		_, _ = serverConn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"generation":1,"version":"0.1.0","core":{"id":"c","name":"local"},"framed":true,"methods":[],"features":[]}}` + "\n"))
		for {
			frame, err := hc.ReadFrame(br)
			if err != nil {
				return
			}
			if frame.Channel == 0 && frame.Kind == hc.FrameData {
				var req struct {
					ID     uint64 `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(frame.Payload, &req)
				if req.Method == "terminal.attach" {
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"channel": 7, "terminal": map[string]any{"address": "t1", "cols": 80, "rows": 24, "state": "live"}}})
					_, _ = serverConn.Write(hc.EncodeFrame(0, hc.FrameData, resp))
				}
				continue
			}
			if frame.Channel == 7 && frame.Kind == hc.FrameData {
				inputCh <- string(frame.Payload)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	stream, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	a := newOfflineApp(t, t.TempDir())
	a.client = client
	a.state.CoreConnected = true
	_, _, pane := a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	pvt := vt.NewPaneVT(80, 24, 100)
	pvt.DrainReplies(func([]byte) {})
	defer pvt.Close()
	a.runtimesMu.Lock()
	a.runtimes[pane.ID] = &paneRuntime{paneID: pane.ID, addr: "t1", vt: pvt, stream: stream, focused: true}
	a.runtimesMu.Unlock()

	// Simulate draining a burst of 5 typed runes (e.g. mobile autocorrect / swipe word) while batchingKeys=true.
	a.batchingKeys = true
	for _, r := range "hello" {
		if a.handleTcellEvent(ctx, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)) {
			t.Fatalf("batched rune %q should not force pre-echo UI dirty", r)
		}
	}
	// Nothing sent until flushPendingKeys()!
	select {
	case premature := <-inputCh:
		t.Fatalf("expected keys to batch until flush, got early frame %q", premature)
	case <-time.After(20 * time.Millisecond):
	}
	a.batchingKeys = false
	_ = a.flushPendingKeys()

	select {
	case got := <-inputCh:
		if got != "hello" {
			t.Fatalf("expected single coalesced frame %q, got %q", "hello", got)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for coalesced input frame")
	}
	select {
	case extra := <-inputCh:
		t.Fatalf("expected exactly one coalesced frame, got extra %q", extra)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestExitingLastPaneQuitsCleanly(t *testing.T) {
	ctx := context.Background()

	// 1. Clean exit (code 0) of the very last pane closes it and sets a.quit=true.
	a1 := newOfflineApp(t, t.TempDir())
	a1.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws", Argv: []string{"/bin/zsh"}}
	a1.state.AddWorkspace("ws", "/tmp/ws", "", "t1")
	a1.applySingleEvent(ctx, hc.EventNotification{
		Type:     "finished",
		Terminal: "t1",
		Data:     []byte(`{"reason":"exited","exit_code":0}`),
	})
	if !a1.quit || len(a1.state.Workspaces) != 0 {
		t.Fatalf("expected clean exit of last pane to quit ship (quit=%v ws=%d)", a1.quit, len(a1.state.Workspaces))
	}

	// 2. Interactive shell exiting with non-zero $? (e.g. failed command followed by Ctrl+D) also quits cleanly.
	a2 := newOfflineApp(t, t.TempDir())
	a2.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws", Argv: []string{"/bin/bash", "-l"}}
	a2.state.AddWorkspace("ws", "/tmp/ws", "", "t1")
	a2.applySingleEvent(ctx, hc.EventNotification{
		Type:     "finished",
		Terminal: "t1",
		Data:     []byte(`{"reason":"exited","exit_code":1}`),
	})
	if !a2.quit || len(a2.state.Workspaces) != 0 {
		t.Fatalf("expected interactive shell non-zero exit of last pane to quit ship (quit=%v ws=%d)", a2.quit, len(a2.state.Workspaces))
	}

	// 3. Non-shell command crashing with non-zero exit stays open for inspection (even when Foreground is "bash"),
	// then interactive close quits cleanly.
	a3 := newOfflineApp(t, t.TempDir())
	a3.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/tmp/ws",
		Argv:       []string{"bash", "-c", "exit 1"},
		Foreground: &hc.Foreground{Name: "bash"},
	}
	a3.state.AddWorkspace("ws", "/tmp/ws", "", "t1")
	a3.applySingleEvent(ctx, hc.EventNotification{
		Type:     "finished",
		Terminal: "t1",
		Data:     []byte(`{"reason":"exited","exit_code":1}`),
	})
	if a3.quit || len(a3.state.Workspaces) != 1 {
		t.Fatalf("expected failing non-shell command to stay open for inspection (quit=%v ws=%d)", a3.quit, len(a3.state.Workspaces))
	}
	a3.closeFocusedPaneNow(ctx, true)
	if !a3.quit || len(a3.state.Workspaces) != 0 {
		t.Fatalf("expected interactive closeFocusedPaneNow on last pane to quit ship (quit=%v ws=%d)", a3.quit, len(a3.state.Workspaces))
	}

	// 4. Interactive closeTabNow/closeWorkspaceNow on last workspace quit, while CLI/keep close does not.
	a4 := newOfflineApp(t, t.TempDir())
	a4.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws"}
	a4.state.AddWorkspace("ws", "/tmp/ws", "", "t1")
	a4.closeTabNow(ctx, 0, 0, true, false)
	if a4.quit || len(a4.state.Workspaces) != 0 {
		t.Fatalf("expected CLI closeTabNow(quitIfEmpty=false) not to force quit (quit=%v ws=%d)", a4.quit, len(a4.state.Workspaces))
	}
	a4.state.AddWorkspace("ws2", "/tmp/ws", "", "t1")
	a4.closeWorkspaceNow(ctx, 0, true, true)
	if !a4.quit || len(a4.state.Workspaces) != 0 {
		t.Fatalf("expected interactive closeWorkspaceNow(quitIfEmpty=true) on last workspace to quit (quit=%v ws=%d)", a4.quit, len(a4.state.Workspaces))
	}
}

func TestEvictIdleBackgroundRuntimesLRUAndProtection(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())
	a.state.CoreConnected = true
	_, _, pVis := a.state.AddWorkspace("ws", "/tmp/ws", "", "t0")
	_, pTab2 := a.state.AddTab(0, "tab2", "t8")
	a.state.SwitchTab(0)
	a.recomputeLayoutGeometry()

	for _, addr := range []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"} {
		a.state.Terminals[addr] = &hc.Terminal{Address: addr, State: "live"}
	}
	a.state.Terminals["tFinished"] = &hc.Terminal{Address: "tFinished", State: "finished"}

	now := time.Now()
	makeRT := func(id layout.PaneID, addr string, viewedAgo time.Duration, scrolled bool) *paneRuntime {
		pvt := vt.NewPaneVT(80, 10, 100)
		pvt.DrainReplies(func([]byte) {})
		if scrolled {
			for i := 0; i < 20; i++ {
				pvt.Write([]byte("scrollback line\r\n"))
			}
			pvt.ScrollBy(5)
		}
		return &paneRuntime{
			paneID:       id,
			addr:         addr,
			vt:           pvt,
			lastViewedAt: now.Add(-viewedAgo),
		}
	}

	// Visible pane + 8 background panes:
	// - pScroll (bg, scrolled up): MUST be protected even if old!
	// - pFinished (bg, State=="finished"): MUST be protected (cannot re-attach)!
	// - pBG1..pBG4 (recent 10s..40s ago): 4 hottest background panes -> kept!
	// - pBG5 (50s ago, 5th bg): over maxHotBackgroundPanes=4 -> evicted!
	// - pExpired (5m ago, past idleBackgroundPaneTTL): evicted!
	pScroll := layout.PaneID(101)
	pBG1 := layout.PaneID(102)
	pBG2 := layout.PaneID(103)
	pBG3 := layout.PaneID(104)
	pBG4 := layout.PaneID(105)
	pBG5 := layout.PaneID(106)
	pExpired := layout.PaneID(107)
	pFinished := layout.PaneID(108)

	a.runtimesMu.Lock()
	a.runtimes[pVis.ID] = makeRT(pVis.ID, "t0", 10*time.Minute, false)
	a.runtimes[pScroll] = makeRT(pScroll, "t1", 10*time.Minute, true)
	a.runtimes[pBG1] = makeRT(pBG1, "t2", 10*time.Second, false)
	a.runtimes[pBG2] = makeRT(pBG2, "t3", 20*time.Second, false)
	a.runtimes[pBG3] = makeRT(pBG3, "t4", 30*time.Second, false)
	a.runtimes[pBG4] = makeRT(pBG4, "t5", 40*time.Second, false)
	a.runtimes[pBG5] = makeRT(pBG5, "t6", 50*time.Second, false)
	a.runtimes[pExpired] = makeRT(pExpired, "t7", 5*time.Minute, false)
	a.runtimes[pFinished] = makeRT(pFinished, "tFinished", 5*time.Minute, false)
	a.runtimesMu.Unlock()
	t.Cleanup(func() { a.shutdown() })

	// Disconnected core must NEVER evict any background pane.
	a.state.CoreConnected = false
	a.evictIdleBackgroundRuntimes(now)
	a.runtimesMu.RLock()
	if a.runtimes[pBG5] == nil || a.runtimes[pExpired] == nil {
		a.runtimesMu.RUnlock()
		t.Fatalf("evicted background panes while CoreConnected=false")
	}
	a.runtimesMu.RUnlock()

	// Connected core evicts only live over-cap / expired panes, preserving finished/scrolled/visible/top-4.
	a.state.CoreConnected = true
	a.evictIdleBackgroundRuntimes(now)

	a.runtimesMu.Lock()
	for _, wantKept := range []layout.PaneID{pVis.ID, pScroll, pFinished, pBG1, pBG2, pBG3, pBG4} {
		if a.runtimes[wantKept] == nil {
			a.runtimesMu.Unlock()
			t.Fatalf("expected runtime %d to be kept, but it was evicted", wantKept)
		}
	}
	for _, wantEvicted := range []layout.PaneID{pBG5, pExpired} {
		if a.runtimes[wantEvicted] != nil {
			a.runtimesMu.Unlock()
			t.Fatalf("expected runtime %d to be evicted, but it is still retained", wantEvicted)
		}
	}
	// Switching away from pVis after working in it for 10m MUST refresh its lastViewedAt so it is NOT evicted!
	a.runtimes[pVis.ID].lastViewedAt = now.Add(-10 * time.Minute)
	a.runtimes[pTab2.ID] = makeRT(pTab2.ID, "t8", 5*time.Second, false)
	a.runtimesMu.Unlock()

	a.state.SwitchTab(1)
	a.recomputeAndSync(context.Background())

	a.runtimesMu.RLock()
	keptPrev := a.runtimes[pVis.ID] != nil
	a.runtimesMu.RUnlock()
	if !keptPrev {
		t.Fatalf("previously-visible tab was immediately evicted upon switching tabs despite just being viewed")
	}
}
