package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/cli"
	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

type funcExecutor func(ctx context.Context, params hc.ExecParams) (hc.ExecResult, error)

func (f funcExecutor) Exec(ctx context.Context, params hc.ExecParams) (hc.ExecResult, error) {
	return f(ctx, params)
}

func porcelainExecResult(branch string, dirty int, ahead, behind int) hc.ExecResult {
	var parts []string
	parts = append(parts, "# branch.oid 0123456789abcdef0123456789abcdef01234567")
	parts = append(parts, "# branch.head "+branch)
	if ahead != 0 || behind != 0 {
		parts = append(parts, "# branch.ab +"+itoa(ahead)+" -"+itoa(behind))
	}
	for i := 0; i < dirty; i++ {
		parts = append(parts, "? dirty-"+itoa(i)+".txt")
	}
	parts = append(parts, "")
	code := int32(0)
	return hc.ExecResult{
		Code:   &code,
		Stdout: base64.StdEncoding.EncodeToString([]byte(strings.Join(parts, "\x00"))),
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func drainOneAction(t *testing.T, a *App) {
	t.Helper()
	if fn, ok := a.popAction(); ok {
		fn()
		return
	}
	select {
	case <-a.postWake:
		if fn, ok := a.popAction(); ok {
			fn()
			return
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async UI action")
	}
}

func TestAsyncGitContextDedupeStaleAndDrawerSync(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.toml"),
		InitialCwd: "/srv/ws1",
	})
	a.windowFocused = true

	ws1, _, _ := a.state.AddWorkspace("ws1", "/srv/ws1", "", "t1")
	ws2, _, _ := a.state.AddWorkspace("ws2", "/srv/ws2", "prod", "t2")
	a.state.SwitchWorkspace(0)
	// Exercise only the active-workspace path; visible SPACES rows would start a
	// concurrent ws2 refresh and make the started-order assertions racy.
	a.state.SidebarVisible = false
	a.state.MobileInboxOpen = false

	var (
		mu      sync.Mutex
		calls   = map[string]int{}
		started = make(chan string, 8)
		gates   = map[string]chan struct{}{
			"/srv/ws1": make(chan struct{}),
			"/srv/ws2": make(chan struct{}),
		}
	)
	a.gitExecFn = func(machine string) workspace.Executor {
		return funcExecutor(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			if len(p.Argv) >= 4 && p.Argv[2] == "config" {
				code := int32(1)
				return hc.ExecResult{Code: &code}, nil
			}
			mu.Lock()
			calls[p.Cwd]++
			gate := gates[p.Cwd]
			mu.Unlock()
			started <- p.Cwd
			if gate != nil {
				<-gate
			}
			if p.Cwd == "/srv/ws1" {
				return porcelainExecResult("feat/git-ctx", 3, 2, 1), nil
			}
			return porcelainExecResult("prod-main", 1, 0, 0), nil
		})
	}

	// 1. Trigger active workspace refresh and verify in-flight deduplication prevents duplicate calls.
	a.maybeRefreshActiveGitContext(true)
	select {
	case gotDir := <-started:
		if gotDir != "/srv/ws1" {
			t.Fatalf("expected /srv/ws1 refresh first, got %q", gotDir)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ws1 git exec start")
	}

	// Calling again while in-flight must dedupe (still 1 call).
	a.maybeRefreshActiveGitContext(true)
	a.refreshGitContextTick()
	mu.Lock()
	if calls["/srv/ws1"] != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 deduplicated call for /srv/ws1, got %d", calls["/srv/ws1"])
	}
	mu.Unlock()

	close(gates["/srv/ws1"])
	drainOneAction(t, a)

	g1, ok := a.state.WorkspaceGit[ws1.ID]
	if !ok || !g1.IsRepo || g1.Branch != "feat/git-ctx" || g1.DirtyCount != 3 || g1.Ahead != 2 || g1.Behind != 1 {
		t.Fatalf("unexpected ws1 WorkspaceGit after async refresh: ok=%v got=%+v", ok, g1)
	}

	// 2. Start refresh for ws2, close ws2 while in flight -> stale result is dropped and inFlightCount resets.
	a.state.SwitchWorkspace(1)
	a.maybeRefreshActiveGitContext(true)
	select {
	case gotDir := <-started:
		if gotDir != "/srv/ws2" {
			t.Fatalf("expected /srv/ws2 refresh, got %q", gotDir)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ws2 git exec start")
	}
	// Remove ws2 before the goroutine finishes.
	a.state.Workspaces = []*state.Workspace{ws1}
	a.state.ActiveWorkspace = 0
	close(gates["/srv/ws2"])
	drainOneAction(t, a)

	if _, exists := a.state.WorkspaceGit[ws2.ID]; exists {
		t.Fatalf("closed workspace ws2 should not remain in WorkspaceGit")
	}
	if a.gitCtx.inFlightCount != 0 || len(a.gitCtx.inFlight) != 0 {
		t.Fatalf("in-flight counters leaked: count=%d map=%v", a.gitCtx.inFlightCount, a.gitCtx.inFlight)
	}

	// 3. Unfocused window skips background tick cleanly (zero idle CPU spin).
	a.windowFocused = false
	a.state.WorkspaceGit[ws1.ID] = workspace.GitSummary{
		IsRepo: true, Branch: "stale", UpdatedAt: time.Now().Add(-time.Hour),
	}
	a.gitCtx.lastAttempt[ws1.ID] = time.Now().Add(-time.Hour)
	a.refreshGitContextTick()
	mu.Lock()
	if calls["/srv/ws1"] != 1 {
		mu.Unlock()
		t.Fatalf("unfocused refreshGitContextTick should not spawn git, got %d calls", calls["/srv/ws1"])
	}
	mu.Unlock()

	// 4. syncDrawerGitSummary mirrors InspectRepo directly into WorkspaceGit without invoking gitExecFn.
	a.syncDrawerGitSummary(workspace.GitRepoInfo{
		IsRepo: true,
		Branch: "drawer-branch",
		Ahead:  4,
		Files: []workspace.ChangedFile{
			{Path: "a.go", WorktreeStatus: "M", Unstaged: true},
			{Path: "b.go", Untracked: true, Unstaged: true},
		},
	})
	gSync := a.state.WorkspaceGit[ws1.ID]
	if !gSync.IsRepo || gSync.Branch != "drawer-branch" || gSync.DirtyCount != 2 || gSync.Ahead != 4 {
		t.Fatalf("syncDrawerGitSummary mismatch: %+v", gSync)
	}
	mu.Lock()
	if calls["/srv/ws1"] != 1 {
		mu.Unlock()
		t.Fatalf("syncDrawerGitSummary should not invoke gitExecFn, got %d calls", calls["/srv/ws1"])
	}
	mu.Unlock()
}

func TestCaptureAndResolveRecipeBSPAndAgentWrapping(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	a := New(sim, nil, Options{ConfigPath: cfgPath, InitialCwd: "/srv/app"})

	// Build a 4-pane nested BSP tree:
	//   Root (Vertical, ratio 0.65):
	//     First (Horizontal, ratio 0.35): p1 (claude) / p3 (tail -f dev.log in /srv/app/logs)
	//     Second (Horizontal, ratio 0.70): p2 (go test ./...) / p4 (interactive bash -> shell)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app", Status: &hc.Status{State: "working", App: "claude"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/app", Argv: []string{"go", "test", "./..."}}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/app/logs", Argv: []string{"tail", "-f", "dev.log"}}
	a.state.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Cwd: "/srv/app", Argv: []string{"/bin/bash", "-l"}}
	a.state.Terminals["t5"] = &hc.Terminal{Address: "t5", State: "live", Cwd: "/srv/app", Argv: []string{"/bin/zsh"}}

	ws, tab0, p1 := a.state.AddWorkspace("app", "/srv/app", "", "t1")
	tab0.Name = "Main"
	tab0.CustomName = true
	p1.CustomName = "Lead"

	p2 := a.state.SplitPaneWithFocus(0, 0, p1.ID, layout.SplitVertical, "t2", false)
	p2.CustomName = "Tests"
	setSplitRatioForPair(tab0.Layout.Root, p1.ID, p2.ID, 0.65)

	p3 := a.state.SplitPaneWithFocus(0, 0, p1.ID, layout.SplitHorizontal, "t3", false)
	p3.CustomName = "Logs"
	setSplitRatioForPair(tab0.Layout.Root, p1.ID, p3.ID, 0.35)

	p4 := a.state.SplitPaneWithFocus(0, 0, p2.ID, layout.SplitHorizontal, "t4", false)
	p4.CustomName = "Shell"
	setSplitRatioForPair(tab0.Layout.Root, p2.ID, p4.ID, 0.70)

	tab1, _ := a.state.AddTabWithFocus(0, "Ops", "t5", false)
	tab1.CustomName = true
	_ = ws

	saved, err := a.CaptureWorkspaceRecipe("nested-stack", "4-pane nested BSP")
	if err != nil {
		t.Fatalf("CaptureWorkspaceRecipe: %v", err)
	}
	if len(saved.Tabs) != 2 || len(saved.Tabs[0].Panes) != 4 || len(saved.Tabs[1].Panes) != 1 {
		t.Fatalf("captured structure mismatch: %+v", saved)
	}

	// Reload from config.toml and verify exact TOML round-trip.
	reloaded, _, diags := config.Load(cfgPath)
	if len(diags) != 0 {
		t.Fatalf("config.Load diagnostics: %v", diags)
	}
	gotRec, ok := reloaded.FindRecipe("nested-stack")
	if !ok {
		t.Fatalf("reloaded config missing nested-stack recipe")
	}
	if !reflect.DeepEqual(gotRec, saved) {
		t.Fatalf("saved vs reloaded recipe mismatch:\nsaved:    %+v\nreloaded: %+v", saved, gotRec)
	}

	// Verify captured panes match pre-order BSP topology:
	// pane 0: Lead (claude)
	// pane 1: Tests (target 0, vertical, ratio 0.65, command "go test ./...")
	// pane 2: Logs (target 0, horizontal, ratio 0.35, cwd "/srv/app/logs", command "tail -f dev.log")
	// pane 3: Shell (target 1, horizontal, ratio 0.70, command "" since interactive bash)
	panes := gotRec.Tabs[0].Panes
	if panes[0].Name != "Lead" || panes[0].Agent != "claude" {
		t.Fatalf("pane 0 mismatch: %+v", panes[0])
	}
	if panes[1].Name != "Tests" || panes[1].Target != 0 || panes[1].Split != "vertical" || math.Abs(panes[1].Ratio-0.65) > 0.01 || panes[1].Command != "go test ./..." {
		t.Fatalf("pane 1 mismatch: %+v", panes[1])
	}
	if panes[2].Name != "Logs" || panes[2].Target != 0 || panes[2].Split != "horizontal" || math.Abs(panes[2].Ratio-0.35) > 0.01 || panes[2].Cwd != "/srv/app/logs" || panes[2].Command != "tail -f dev.log" {
		t.Fatalf("pane 2 mismatch: %+v", panes[2])
	}
	if panes[3].Name != "Shell" || panes[3].Target != 1 || panes[3].Split != "horizontal" || math.Abs(panes[3].Ratio-0.70) > 0.01 || panes[3].Command != "" || panes[3].Agent != "" {
		t.Fatalf("pane 3 mismatch: %+v", panes[3])
	}

	// Verify resolveRecipePaneCommand for agent wrapping, relative local/remote cwd, and shell commands.
	cwd, argv, line := resolveRecipePaneCommand(config.RecipePaneConfig{Agent: "claude", Command: "fix tests", Cwd: "sub"}, "/srv/app", "")
	if cwd != filepath.Join("/srv/app", "sub") || len(argv) < 2 || line != "" {
		t.Fatalf("local agent resolution mismatch: cwd=%q argv=%v line=%q", cwd, argv, line)
	}
	if !strings.Contains(strings.Join(argv, " "), "claude") || !strings.Contains(strings.Join(argv, " "), "fix tests") {
		t.Fatalf("expected WrapAgentArgv output for claude + task, got %v", argv)
	}
	rCwd, rArgv, rLine := resolveRecipePaneCommand(config.RecipePaneConfig{Command: "htop", Cwd: "logs"}, "/remote/app", "prod")
	if rCwd != "/remote/app/logs" || len(rArgv) != 0 || rLine != "htop" {
		t.Fatalf("remote command resolution mismatch: cwd=%q argv=%v line=%q", rCwd, rArgv, rLine)
	}
	tCwd, _, _ := resolveRecipePaneCommand(config.RecipePaneConfig{Cwd: "~/proj"}, "/remote/app", "prod")
	if tCwd != "~/proj" {
		t.Fatalf("remote tilde path should stay unexpanded, got %q", tCwd)
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Ship Test",
		"GIT_AUTHOR_EMAIL=test@ship.local",
		"GIT_COMMITTER_NAME=Ship Test",
		"GIT_COMMITTER_EMAIL=test@ship.local",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestPillar5LiveGitContextRecipesPaletteAndCLIEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not on PATH")
	}
	hcPath, tmpDir, session, sockPath, env := startIsolatedHC(t, "sh-p5-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")
	cfgPath := filepath.Join(tmpDir, "config", "ship-herdr", "config.toml")

	// Prepare a real temp git repo as the initial workspace directory so async git context runs live.
	repoDir := filepath.Join(tmpDir, "demo-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGitCmd(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitCmd(t, repoDir, "add", "README.md")
	runGitCmd(t, repoDir, "commit", "-m", "initial")
	// Leave one untracked file so DirtyCount == 1 shows ±1 in the live tab bar!
	if err := os.WriteFile(filepath.Join(repoDir, "wip.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write wip: %v", err)
	}

	otherDir := filepath.Join(tmpDir, "other-dir")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatalf("mkdir otherDir: %v", err)
	}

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
	defer sim.Fini()
	sim.SetSize(140, 36)

	a := New(sim, client, Options{
		Session:       session,
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    cfgPath,
		InitialCwd:    repoDir,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	defer a.CloseClient()

	runErr, stopApp := startTestAppRun(t, a, ctx, cancel)
	defer stopApp()

	postSync := func(fn func()) {
		done := make(chan struct{})
		a.post(func() {
			defer close(done)
			fn()
		})
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for UI loop callback")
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
		var snap string
		postSync(func() { snap = simText(sim) })
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, snap)
	}

	// 1. Live async git context populates WorkspaceGit and renders `⎇ main` + `±1` in the desktop tab bar!
	var firstAddr string
	waitFor("live git context badge rendered", func() bool {
		var ok atomic.Bool
		postSync(func() {
			if _, _, p := a.state.FocusedPane(); p != nil {
				firstAddr = p.TerminalAddr
			}
			ws := a.state.CurrentWorkspace()
			if ws == nil {
				return
			}
			g, has := a.state.WorkspaceGit[ws.ID]
			txt := simText(sim)
			if has && g.IsRepo && g.Branch == "main" && g.DirtyCount == 1 &&
				strings.Contains(txt, "main ±1") {
				ok.Store(true)
			}
		})
		return ok.Load()
	})

	runCLI := func(tty bool, args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		opts := cli.GlobalOptions{
			Session:        session,
			Socket:         sockPath,
			ControlSocket:  ctrlSock,
			HCBinary:       hcPath,
			ExtraEnv:       env,
			CallerTerminal: firstAddr,
			StdoutIsTTY:    tty,
		}
		code := cli.Run(ctx, args, opts, &out, &errBuf)
		return out.String(), errBuf.String(), code
	}

	// 2. Build a multi-tab, 3-pane workspace with custom split ratio & names, then save it via `ship recipe save`.
	if _, errStr, code := runCLI(false, "split", "-v"); code != 0 {
		t.Fatalf("ship split -v failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(false, "split", "-h"); code != 0 {
		t.Fatalf("ship split -h failed (%d): %s", code, errStr)
	}
	if _, errStr, code := runCLI(false, "tab", "--name", "Monitor", "--no-focus"); code != 0 {
		t.Fatalf("ship tab Monitor failed (%d): %s", code, errStr)
	}

	postSync(func() {
		ws := a.state.CurrentWorkspace()
		tab0 := ws.Tabs[0]
		tab0.Name = "Editor"
		tab0.CustomName = true
		tab0.Layout.Root.Ratio = 0.65
		ids := tab0.Layout.PaneIDs()
		if len(ids) == 3 {
			tab0.Panes[ids[0]].CustomName = "MainPane"
			tab0.Panes[ids[1]].CustomName = "RightTop"
			tab0.Panes[ids[2]].CustomName = "RightBottom"
		}
	})

	out, errStr, code := runCLI(false, "recipe", "save", "dev-stack", "--desc", "Saved E2E")
	if code != 0 {
		t.Fatalf("ship recipe save failed (%d): %s", code, errStr)
	}
	if !strings.Contains(out, "dev-stack") {
		t.Fatalf("unexpected recipe save output: %s", out)
	}

	// Verify `ship recipe list` (JSON and TTY) returns dev-stack and config.toml persisted it.
	out, errStr, code = runCLI(true, "recipe", "list")
	if code != 0 || !strings.Contains(out, "dev-stack") || !strings.Contains(out, "(2 tabs, 4 panes)") {
		t.Fatalf("ship recipe list tty failed (%d, %s):\n%s", code, errStr, out)
	}
	loadedCfg, _, diags := config.Load(cfgPath)
	if len(diags) != 0 {
		t.Fatalf("config.Load diagnostics: %v", diags)
	}
	if _, ok := loadedCfg.FindRecipe("dev-stack"); !ok {
		t.Fatalf("expected dev-stack saved in %s", cfgPath)
	}

	// 3. Launch saved recipe into a new workspace with --cwd override via `ship recipe run`.
	out, errStr, code = runCLI(false, "recipe", "run", "dev-stack", "--cwd", otherDir)
	if code != 0 {
		t.Fatalf("ship recipe run failed (%d): %s", code, errStr)
	}
	var runPayload map[string]any
	if err := json.Unmarshal([]byte(out), &runPayload); err != nil || runPayload["name"] != "dev-stack" || runPayload["recipe"] != "dev-stack" {
		t.Fatalf("unexpected recipe run JSON (%v): %s", err, out)
	}

	postSync(func() {
		if len(a.state.Workspaces) != 2 {
			t.Fatalf("expected 2 workspaces after recipe run, got %d", len(a.state.Workspaces))
		}
		ws := a.state.CurrentWorkspace()
		if ws.Name != "dev-stack" || ws.Cwd != otherDir || len(ws.Tabs) != 2 {
			t.Fatalf("launched workspace mismatch: name=%q cwd=%q tabs=%d", ws.Name, ws.Cwd, len(ws.Tabs))
		}
		tab0 := ws.Tabs[0]
		if tab0.Name != "Editor" || tab0.Layout.PaneCount() != 3 {
			t.Fatalf("launched tab 0 mismatch: name=%q panes=%d", tab0.Name, tab0.Layout.PaneCount())
		}
		if math.Abs(tab0.Layout.Root.Ratio-0.65) > 0.02 {
			t.Fatalf("launched tab 0 root ratio = %.2f, want ~0.65", tab0.Layout.Root.Ratio)
		}
		ids := tab0.Layout.PaneIDs()
		gotNames := []string{tab0.Panes[ids[0]].CustomName, tab0.Panes[ids[1]].CustomName, tab0.Panes[ids[2]].CustomName}
		wantNames := []string{"MainPane", "RightTop", "RightBottom"}
		if !reflect.DeepEqual(gotNames, wantNames) {
			t.Fatalf("launched pane names = %v, want %v", gotNames, wantNames)
		}
		if ws.Tabs[1].Name != "Monitor" {
			t.Fatalf("launched tab 1 name = %q, want Monitor", ws.Tabs[1].Name)
		}
	})

	// 4. Launch with --here appends tabs to the active workspace without creating a 3rd workspace.
	if _, errStr, code := runCLI(false, "recipe", "run", "dev-stack", "--here"); code != 0 {
		t.Fatalf("ship recipe run --here failed (%d): %s", code, errStr)
	}
	postSync(func() {
		if len(a.state.Workspaces) != 2 {
			t.Fatalf("expected --here to keep 2 workspaces, got %d", len(a.state.Workspaces))
		}
		if gotTabs := len(a.state.CurrentWorkspace().Tabs); gotTabs != 4 {
			t.Fatalf("expected 4 tabs after --here append, got %d", gotTabs)
		}
	})

	// 5. Command Palette exposes recipes and "Save current workspace as recipe", and InputSaveRecipe persists.
	postSync(func() {
		items := a.buildPaletteItems("recipe")
		var foundSave, foundRun bool
		for _, it := range items {
			if it.ID == "cmd:save_recipe" {
				foundSave = true
			}
			if it.ID == "recipe:dev-stack" && strings.Contains(it.Label, "Saved E2E") {
				foundRun = true
			}
		}
		if !foundSave || !foundRun {
			t.Fatalf("command palette missing recipe entries: save=%v run=%v items=%+v", foundSave, foundRun, items)
		}
		a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:save_recipe"})
		if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputSaveRecipe {
			t.Fatalf("expected InputSaveRecipe modal, got %+v", a.state.Modal)
		}
		a.state.Modal.Query = "palette-rec"
		a.confirmInputModal(ctx, a.state.Modal)
		if _, ok := a.cfg.FindRecipe("palette-rec"); !ok {
			t.Fatalf("expected palette-rec saved via InputSaveRecipe modal")
		}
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
		t.Fatal("App.Run did not exit on detach")
	}
}

func TestBuildControlArgvTaskPromptFlags(t *testing.T) {
	// Unwrapped agy + task inserts --prompt-interactive.
	got, err := buildControlArgv(map[string]any{
		"argv": []any{"agy"},
		"task": "Any other herdr-core tui clients",
	}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 || got[0] != "agy" || got[1] != "--prompt-interactive" || got[2] != "Any other herdr-core tui clients" {
		t.Fatalf("unexpected unwrapped agy argv: %#v", got)
	}

	// Wrapped agy + task wraps with --prompt-interactive inside the shell wrapper.
	wrapped, err := buildControlArgv(map[string]any{
		"argv":       []any{"agy"},
		"task":       "Any other herdr-core tui clients",
		"wrap_agent": true,
	}, "")
	if err != nil {
		t.Fatalf("unexpected wrapped error: %v", err)
	}
	n := len(wrapped)
	if n < 7 || wrapped[n-3] != "agy" || wrapped[n-2] != "--prompt-interactive" || wrapped[n-1] != "Any other herdr-core tui clients" {
		t.Fatalf("unexpected wrapped agy argv: %#v", wrapped)
	}

	// Rejects --model for non-agent or unverified binaries (e.g. htop, crush).
	if _, err := buildControlArgv(map[string]any{"argv": []any{"htop"}, "model": "opus"}, ""); err == nil {
		t.Fatalf("expected error when passing --model to htop")
	}
	if _, err := buildControlArgv(map[string]any{"argv": []any{"crush"}, "model": "opus"}, ""); err == nil {
		t.Fatalf("expected error when passing --model to crush")
	}
}
