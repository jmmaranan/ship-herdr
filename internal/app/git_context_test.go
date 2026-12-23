package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func runGitTestCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	fullArgs := append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Ship Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Ship Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
}

func porcelainWithOIDAndFiles(branch, oid string, files []string) hc.ExecResult {
	var b strings.Builder
	b.WriteString("# branch.oid " + oid + "\x00")
	b.WriteString("# branch.head " + branch + "\x00")
	for _, f := range files {
		b.WriteString(f + "\x00")
	}
	code := int32(0)
	return hc.ExecResult{
		Code:   &code,
		Stdout: base64.StdEncoding.EncodeToString([]byte(b.String())),
	}
}

func drainAllPendingActions(t *testing.T, a *App, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		for {
			fn, ok := a.popAction()
			if !ok {
				break
			}
			if fn != nil {
				fn()
			}
		}
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for async condition")
}

func TestGitContextTickNoSkipAndUnfocusedZeroPoll(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: "/srv/ws1",
	})
	a.windowFocused = true
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "split"

	ws1, _, _ := a.state.AddWorkspace("ws1", "/srv/ws1", "", "t1")
	ws2, _, _ := a.state.AddWorkspace("ws2", "/srv/ws2", "", "t2")
	ws3, _, _ := a.state.AddWorkspace("ws3", "/srv/ws3", "prod", "prod/t3")
	a.state.SwitchWorkspace(0)
	a.recomputeLayoutGeometry()

	var (
		mu                sync.Mutex
		now               = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		calls             = map[string]int{}
		oidSeq            = 0
		advanceOnComplete = 80 * time.Millisecond // simulates async git latency after each tick
	)
	tr := a.ensureGitTracker()
	tr.nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	a.gitExecFn = func(machine string) workspace.Executor {
		return funcExecutor(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			if len(p.Argv) >= 4 && p.Argv[2] == "config" {
				code := int32(1)
				return hc.ExecResult{Code: &code}, nil
			}
			if len(p.Argv) >= 4 && p.Argv[2] == "rev-parse" {
				code := int32(0)
				return hc.ExecResult{
					Code:   &code,
					Stdout: base64.StdEncoding.EncodeToString([]byte(p.Cwd + "/.git\n" + p.Cwd + "/.git\n")),
				}, nil
			}
			mu.Lock()
			calls[p.Cwd]++
			oidSeq++
			oid := fmt.Sprintf("%040d", oidSeq)
			now = now.Add(advanceOnComplete)
			mu.Unlock()
			return porcelainWithOIDAndFiles("main", oid, nil), nil
		})
	}

	// Initial tick at t=0 polls ws1, ws2, and ws3 (all visible in SPACES).
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		return a.gitCtx.inFlightCount == 0 && len(a.state.WorkspaceGit) == 3
	})
	mu.Lock()
	if calls["/srv/ws1"] != 1 || calls["/srv/ws2"] != 1 || calls["/srv/ws3"] != 1 {
		t.Fatalf("expected 1 initial call each, got %+v", calls)
	}
	mu.Unlock()

	// Advance 3 consecutive gitPollInterval ticks (3s each, even with 80ms async completion jitter).
	// Active local ws1 MUST refresh on EVERY tick (no alternating-tick skip!), while visible inactive
	// local ws2 waits until the 4th tick (12s) and remote ws3 waits until 6th tick (18s).
	for tick := 2; tick <= 4; tick++ {
		advanceClock(gitPollInterval - advanceOnComplete)
		a.refreshGitContextTick()
		wantWS1 := tick
		drainAllPendingActions(t, a, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return a.gitCtx.inFlightCount == 0 && calls["/srv/ws1"] == wantWS1
		})
	}
	mu.Lock()
	if calls["/srv/ws1"] != 4 {
		t.Fatalf("active local ws1 skipped ticks: got %d calls over 4 ticks, want 4", calls["/srv/ws1"])
	}
	if calls["/srv/ws2"] != 1 {
		t.Fatalf("inactive local ws2 polled too early at 9s: got %d calls, want 1", calls["/srv/ws2"])
	}
	mu.Unlock()

	// 5th tick (~12s elapsed since initial completion): visible local ws2 refreshes without skipping!
	advanceClock(gitPollInterval)
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls["/srv/ws1"] == 5 && calls["/srv/ws2"] == 2
	})
	mu.Lock()
	if calls["/srv/ws3"] != 1 {
		t.Fatalf("remote inactive ws3 should stay gentle at 12s: got %d calls, want 1", calls["/srv/ws3"])
	}
	mu.Unlock()

	// Unfocused window: zero polls even after +1 hour.
	a.windowFocused = false
	advanceClock(time.Hour)
	a.refreshGitContextTick()
	mu.Lock()
	if calls["/srv/ws1"] != 5 || calls["/srv/ws2"] != 2 || calls["/srv/ws3"] != 1 {
		t.Fatalf("unfocused refreshGitContextTick must not poll, got %+v", calls)
	}
	mu.Unlock()
	_ = ws1
	_ = ws2
	_ = ws3
}

func TestGitFingerprintChangeAutoRefreshesChangesDrawerAndActiveDiff(t *testing.T) {
	repoDir := t.TempDir()
	runGitTestCmd(t, repoDir, "init", "-b", "main")
	for _, f := range []struct{ name, body string }{
		{"a.go", "package p\n\nfunc A() int { return 1 }\n"},
		{"b.go", "package p\n\nfunc B() int {\n\tx := 1\n\ty := 2\n\tz := 3\n\treturn x + y + z\n}\n"},
		{"c.go", "package p\n\nfunc C() int { return 3 }\n"},
	} {
		if err := os.WriteFile(filepath.Join(repoDir, f.name), []byte(f.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitTestCmd(t, repoDir, "add", ".")
	runGitTestCmd(t, repoDir, "commit", "-m", "init")

	// Dirty a.go and b.go so CHANGES has 2 files and b.go is selected with an open diff.
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package p\n\nfunc A() int { return 10 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package p\n\nfunc B() int {\n\tx := 10\n\ty := 2\n\tz := 3\n\treturn x + y + z\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	ctx := context.Background()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: repoDir,
	})
	a.windowFocused = true
	ws, _, _ := a.state.AddWorkspace("repo", repoDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     repoDir,
		Status:  &hc.Status{State: "working"},
	}
	a.state.SwitchWorkspace(0)

	var (
		mu  sync.Mutex
		now = time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
	)
	a.ensureGitTracker().nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	// Open CHANGES drawer and load initial repo + diff for b.go.
	a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	drainAllPendingActions(t, a, func() bool {
		return !a.state.Drawer.Loading && len(a.state.Drawer.Repo.Files) == 2
	})
	a.state.Drawer.ChangeSelected = 1 // b.go
	a.state.Drawer.ShowDetail = true
	a.loadDrawerDiff(ctx, a.state.Drawer.Repo.Files[1], false)
	drainAllPendingActions(t, a, func() bool {
		return a.state.Drawer.Diff != nil && a.state.Drawer.DiffPath == "b.go"
	})
	a.state.Drawer.DiffScroll = 1
	a.state.Drawer.DiffCursor = 2

	// 1. Modify c.go externally -> next git tick detects new StatusFingerprint and auto-refreshes CHANGES
	//    WITHOUT resetting ChangeSelected (still b.go!), DiffScroll, or DiffCursor, AND updates FileTree badges.
	if err := os.WriteFile(filepath.Join(repoDir, "c.go"), []byte("package p\n\nfunc C() int { return 30 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	advance(gitPollInterval)
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		return !a.gitCtx.inFlight[ws.ID] && !a.gitCtx.drawerChangesInFlight && len(a.state.Drawer.Repo.Files) == 3
	})
	if got := a.state.Drawer.Repo.Files[a.state.Drawer.ChangeSelected].Path; got != "b.go" {
		t.Fatalf("expected ChangeSelected preserved on b.go, got %q (idx=%d)", got, a.state.Drawer.ChangeSelected)
	}
	if a.state.Drawer.DiffScroll != 1 || a.state.Drawer.DiffCursor != 2 {
		t.Fatalf("expected DiffScroll=1 DiffCursor=2 preserved, got scroll=%d cursor=%d", a.state.Drawer.DiffScroll, a.state.Drawer.DiffCursor)
	}
	// Verify FileTree git status badge updated for c.go without re-listing files.
	foundCStatus := ""
	for _, e := range a.state.Drawer.TreeEntries {
		if e.RelPath == "c.go" {
			foundCStatus = e.GitStatus
		}
	}
	if foundCStatus != "M" {
		t.Fatalf("expected FileTree git badge M for c.go, got %q", foundCStatus)
	}

	// 2. Edit already-dirty b.go + fire agent working -> done status event:
	//    refreshes CHANGES numstats AND reloads b.go's Diff in place preserving DiffScroll & DiffCursor!
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package p\n\nfunc B() int {\n\tx := 10\n\ty := 20\n\tz := 30\n\treturn x + y + z\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	advance(2 * time.Second)
	statusData, _ := json.Marshal(map[string]any{
		"status":   map[string]any{"state": "done"},
		"reported": true,
	})
	prevDiffPtr := a.state.Drawer.Diff
	a.applySingleEvent(ctx, hc.EventNotification{
		Method:   "event",
		Type:     "status",
		Terminal: "t1",
		Data:     statusData,
	})
	drainAllPendingActions(t, a, func() bool {
		if a.state.Drawer.Diff == nil || a.state.Drawer.Diff == prevDiffPtr {
			return false
		}
		for _, ln := range a.state.Drawer.Diff.Lines {
			if strings.Contains(ln.Text, "y := 20") {
				return true
			}
		}
		return false
	})
	if a.state.Drawer.DiffScroll != 1 || a.state.Drawer.DiffCursor != 2 {
		t.Fatalf("expected in-place diff reload to preserve DiffScroll=1 DiffCursor=2, got scroll=%d cursor=%d", a.state.Drawer.DiffScroll, a.state.Drawer.DiffCursor)
	}

	// 3. No-op refresh on focus regain when nothing changed must keep Diff pointer untouched (no cache invalidation).
	stableDiffPtr := a.state.Drawer.Diff
	advance(2 * time.Second)
	a.handleTcellEvent(ctx, tcell.NewEventFocus(true))
	drainAllPendingActions(t, a, func() bool {
		return !a.gitCtx.inFlight[ws.ID] && !a.gitCtx.drawerChangesInFlight
	})
	// Wait briefly for any posted reloadDrawerDiffInPlace callback to drain.
	time.Sleep(80 * time.Millisecond)
	for {
		fn, ok := a.popAction()
		if !ok {
			break
		}
		fn()
	}
	if a.state.Drawer.Diff != stableDiffPtr {
		t.Fatalf("expected unchanged diff reload to preserve Diff pointer without cache invalidation")
	}

	// 4. Viewed file b.go disappears (reverted to HEAD) -> removed from CHANGES cleanly and diff switches to remaining file.
	runGitTestCmd(t, repoDir, "checkout", "--", "b.go")
	advance(gitPollInterval)
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		return !a.gitCtx.inFlight[ws.ID] && !a.gitCtx.drawerChangesInFlight &&
			len(a.state.Drawer.Repo.Files) == 2 && a.state.Drawer.DiffPath != "b.go" && a.state.Drawer.Diff != nil
	})
	if a.state.Drawer.DiffPath != "c.go" && a.state.Drawer.DiffPath != "a.go" {
		t.Fatalf("expected diff to switch to remaining changed file, got %q", a.state.Drawer.DiffPath)
	}
}

func TestGitEventTriggersCoalescingFocusAndPaneCwd(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	ctx := context.Background()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: "/srv/repo1",
	})
	a.windowFocused = true
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "split"

	ws1, _, _ := a.state.AddWorkspace("ws1", "/srv/repo1", "", "t1")
	ws2, _, _ := a.state.AddWorkspace("ws2", "/srv/repo2", "", "t2")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo1", Status: &hc.Status{State: "working"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/repo2", Status: &hc.Status{State: "working"}}
	a.state.SwitchWorkspace(0)
	a.recomputeLayoutGeometry()

	var (
		mu    sync.Mutex
		now   = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		calls = map[string]int{}
	)
	a.ensureGitTracker().nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	a.gitExecFn = func(string) workspace.Executor {
		return funcExecutor(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			if len(p.Argv) >= 4 && p.Argv[2] == "config" {
				code := int32(1)
				return hc.ExecResult{Code: &code}, nil
			}
			mu.Lock()
			calls[p.Cwd]++
			mu.Unlock()
			return porcelainWithOIDAndFiles("main", "1111111111111111111111111111111111111111", nil), nil
		})
	}

	// 1. Agent working -> done + immediate turn event within 750ms coalesce into ONE git call for ws2!
	statusDone, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "done"}, "reported": true})
	turnDone, _ := json.Marshal(map[string]any{"turn": 1, "state": "done"})
	a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t2", Data: statusDone})
	a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "turn", Terminal: "t2", Data: turnDone})
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls["/srv/repo2"] == 1
	})
	mu.Lock()
	if calls["/srv/repo2"] != 1 {
		t.Fatalf("expected coalesced single call for ws2, got %d", calls["/srv/repo2"])
	}
	mu.Unlock()

	// 2. Focus regain refreshes both active ws1 and visible SPACES ws2.
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	a.handleTcellEvent(ctx, tcell.NewEventFocus(true))
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls["/srv/repo1"] == 1 && calls["/srv/repo2"] == 2
	})

	// 3. Pane foreground CWD change triggers immediate git refresh on the new target directory.
	fgData, _ := json.Marshal(hc.Foreground{Name: "zsh", Cwd: "/srv/repo1/subrepo"})
	a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "foreground", Terminal: "t1", Data: fgData})
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls["/srv/repo1/subrepo"] == 1
	})
	_ = ws1
	_ = ws2
}

func TestInactiveSpacesGitTargetConsistentWithPaneCwdAndScroll(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 14) // tight height so SPACES requires scrolling to see lower workspaces

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: "/srv/parent",
	})
	a.windowFocused = true
	a.state.SidebarVisible = true
	a.state.SidebarPanelMode = "tabbed"
	a.state.SidebarActiveTab = 0

	// ws0 is rooted at a non-repo parent folder, while its active pane cd'd into a git repo.
	ws0, _, _ := a.state.AddWorkspace("parent", "/srv/parent", "", "t0")
	a.state.Terminals["t0"] = &hc.Terminal{
		Address:    "t0",
		State:      "live",
		Cwd:        "/srv/parent",
		Foreground: &hc.Foreground{Name: "zsh", Cwd: "/srv/parent/my-repo"},
	}
	for i := 1; i <= 8; i++ {
		dir := fmt.Sprintf("/srv/ws%d", i)
		addr := fmt.Sprintf("t%d", i)
		a.state.AddWorkspace(fmt.Sprintf("ws%d", i), dir, "", addr)
		a.state.Terminals[addr] = &hc.Terminal{Address: addr, State: "live", Cwd: dir}
	}

	// 1. workspaceGitTarget is identical for ws0 whether active or inactive!
	dirActive, _ := a.workspaceGitTarget(ws0, true)
	dirInactive, _ := a.workspaceGitTarget(ws0, false)
	if dirActive != "/srv/parent/my-repo" || dirInactive != "/srv/parent/my-repo" {
		t.Fatalf("expected consistent pane-CWD target /srv/parent/my-repo, got active=%q inactive=%q", dirActive, dirInactive)
	}

	var (
		mu    sync.Mutex
		calls = map[string]int{}
	)
	a.gitExecFn = func(string) workspace.Executor {
		return funcExecutor(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			mu.Lock()
			calls[p.Cwd]++
			mu.Unlock()
			return porcelainWithOIDAndFiles("main", "2222222222222222222222222222222222222222", nil), nil
		})
	}

	// Switch to ws1 -> ws0 is now inactive, still resolves to /srv/parent/my-repo.
	a.state.SwitchWorkspace(1)
	a.recomputeLayoutGeometry()
	a.maybeRefreshActiveGitContext(true)
	drainAllPendingActions(t, a, func() bool {
		return a.gitCtx.inFlightCount == 0 && a.state.WorkspaceGit[ws0.ID].IsRepo
	})
	mu.Lock()
	if calls["/srv/parent/my-repo"] == 0 || calls["/srv/parent"] != 0 {
		t.Fatalf("expected inactive ws0 to poll /srv/parent/my-repo (not /srv/parent), calls=%+v", calls)
	}
	mu.Unlock()

	// 2. Scroll SPACES down -> newly visible bottom workspace ws8 gets refreshed!
	a.scrollSidebarSpacesBy(10)
	wsLast := a.state.Workspaces[8]
	drainAllPendingActions(t, a, func() bool {
		return a.gitCtx.inFlightCount == 0 && a.state.WorkspaceGit[wsLast.ID].IsRepo
	})

	// 3. Mobile inbox visibility: visible SPACES rows in MobileInboxOpen also refresh cleanly.
	sim.SetSize(46, 30)
	a.state.SidebarVisible = false
	a.state.MobileInboxOpen = true
	a.state.SidebarWSScroll = 0
	a.state.WorkspaceGit = make(map[string]workspace.GitSummary)
	a.gitCtx.lastAttempt = make(map[string]time.Time)
	a.recomputeLayoutGeometry()
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		return a.gitCtx.inFlightCount == 0 && a.state.WorkspaceGit[ws0.ID].IsRepo
	})
}

func TestGitLinkedWorktreeNoRefreshLoopAndNoOptionalLocks(t *testing.T) {
	mainRepo := t.TempDir()
	runGitTestCmd(t, mainRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(mainRepo, "a.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, mainRepo, "add", ".")
	runGitTestCmd(t, mainRepo, "commit", "-m", "init")

	wtDir := filepath.Join(t.TempDir(), "wt-feature")
	runGitTestCmd(t, mainRepo, "worktree", "add", "-b", "feat/wt", wtDir)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	ctx := context.Background()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: wtDir,
	})
	a.windowFocused = true
	ws, _, _ := a.state.AddWorkspace("wt", wtDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: wtDir}
	a.state.SwitchWorkspace(0)

	var (
		mu             sync.Mutex
		now            = time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
		revParseCount  int // only called by InspectRepo, never by InspectGitSummary
		statusCount    int
		missingOptLock []string
	)
	a.ensureGitTracker().nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	realExec := workspace.LocalExecutor{}
	a.gitExecFn = func(string) workspace.Executor {
		return funcExecutor(func(execCtx context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			mu.Lock()
			if len(p.Argv) >= 2 && p.Argv[0] == "git" && p.Argv[1] != "--no-optional-locks" {
				missingOptLock = append(missingOptLock, strings.Join(p.Argv, " "))
			}
			cmd := strings.Join(p.Argv, " ")
			if strings.Contains(cmd, "rev-parse") {
				revParseCount++
			}
			if strings.Contains(cmd, "status") {
				statusCount++
			}
			mu.Unlock()
			return realExec.Exec(execCtx, p)
		})
	}

	// Open CHANGES drawer on the linked worktree and wait for initial load.
	a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	drainAllPendingActions(t, a, func() bool {
		return !a.state.Drawer.Loading && a.state.Drawer.Repo.IsRepo
	})
	if !a.state.Drawer.Repo.IsWorktree {
		t.Fatalf("expected InspectRepo to detect IsWorktree=true on linked worktree")
	}
	if !a.state.WorkspaceGit[ws.ID].IsWorktree {
		t.Fatalf("expected WorkspaceGit.IsWorktree=true after syncDrawerGitSummary")
	}

	// Run 6 idle ticks with zero file changes: InspectGitSummary polls, sees identical IsWorktree=true
	// state, and MUST NOT trigger any spurious InspectRepo (rev-parse) loop!
	for i := 0; i < 6; i++ {
		mu.Lock()
		now = now.Add(gitPollInterval)
		prevStatus := statusCount
		mu.Unlock()
		a.refreshGitContextTick()
		drainAllPendingActions(t, a, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return a.gitCtx.inFlightCount == 0 && !a.gitCtx.drawerChangesInFlight && statusCount > prevStatus
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if revParseCount != 0 {
		t.Fatalf("linked worktree triggered %d spurious InspectRepo refreshes during idle ticks (expected 0)", revParseCount)
	}
	if len(missingOptLock) > 0 {
		t.Fatalf("background git commands missing --no-optional-locks: %v", missingOptLock)
	}
	if !a.state.WorkspaceGit[ws.ID].IsWorktree {
		t.Fatalf("expected WorkspaceGit.IsWorktree to remain true across idle ticks")
	}
}

func TestGitContextIdleBackoffAndReset(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: "/srv/ws1",
	})
	a.windowFocused = true
	a.state.AddWorkspace("ws1", "/srv/ws1", "", "t1")
	a.state.SwitchWorkspace(0)

	var (
		mu    sync.Mutex
		now   = time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
		calls int
	)
	a.ensureGitTracker().nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	a.gitExecFn = func(string) workspace.Executor {
		return funcExecutor(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
			if len(p.Argv) >= 4 && p.Argv[2] == "config" {
				code := int32(1)
				return hc.ExecResult{Code: &code}, nil
			}
			mu.Lock()
			calls++
			mu.Unlock()
			return porcelainWithOIDAndFiles("main", "3333333333333333333333333333333333333333", nil), nil
		})
	}

	// Initial poll (changed: hadPrev=false -> unchangedPolls=0), then gitIdleBackoffThreshold unchanged polls.
	for want := 1; want <= gitIdleBackoffThreshold+1; want++ {
		mu.Lock()
		now = now.Add(gitPollInterval)
		mu.Unlock()
		a.refreshGitContextTick()
		target := want
		drainAllPendingActions(t, a, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return a.gitCtx.inFlightCount == 0 && calls == target
		})
	}

	// Next 3s tick must now be backed off (no poll at +3s, +6s, +9s; polls at +12s).
	beforeBackoff := calls
	for i := 0; i < 3; i++ {
		mu.Lock()
		now = now.Add(gitPollInterval)
		mu.Unlock()
		a.refreshGitContextTick()
	}
	mu.Lock()
	if calls != beforeBackoff {
		mu.Unlock()
		t.Fatalf("expected active polling to back off after %d unchanged polls, got %d calls (want %d)", gitIdleBackoffThreshold, calls, beforeBackoff)
	}
	now = now.Add(gitPollInterval) // total +12s -> >= gitContextVisibleTTL
	mu.Unlock()
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls == beforeBackoff+1
	})

	// Keypress resets idle backoff immediately back to 3s cadence.
	a.handleTcellEvent(context.Background(), tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone))
	mu.Lock()
	now = now.Add(gitPollInterval)
	mu.Unlock()
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return a.gitCtx.inFlightCount == 0 && calls == beforeBackoff+2
	})
}

func TestGitTabbedFilesTabAutoRefreshesChangesBadgeAndSwitch(t *testing.T) {
	repoDir := t.TempDir()
	runGitTestCmd(t, repoDir, "init", "-b", "main")
	for _, f := range []struct{ name, body string }{
		{"a.go", "package p\n\nfunc A() int { return 1 }\n"},
		{"b.go", "package p\n\nfunc B() int { return 2 }\n"},
	} {
		if err := os.WriteFile(filepath.Join(repoDir, f.name), []byte(f.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitTestCmd(t, repoDir, "add", ".")
	runGitTestCmd(t, repoDir, "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package p\n\nfunc A() int { return 10 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	ctx := context.Background()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: repoDir,
	})
	a.windowFocused = true
	ws, _, _ := a.state.AddWorkspace("repo", repoDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: repoDir}
	a.state.SwitchWorkspace(0)

	var (
		mu  sync.Mutex
		now = time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)
	)
	a.ensureGitTracker().nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	// 1. Open drawer in TABBED mode on the FILES tab (repro of live QA bug).
	a.state.Drawer.PanelMode = "tabbed"
	a.openDrawerTab(ctx, ui.DrawerTabFiles, false)
	drainAllPendingActions(t, a, func() bool {
		return !a.state.Drawer.Loading && len(a.state.Drawer.Repo.Files) == 1
	})

	// Edit b.go on disk -> next git tick updates BOTH WorkspaceGit (DirtyCount 1->2)
	// AND Drawer.Repo.Files (CHANGES (2) tab badge + FILES tree 'M' marker for b.go) while still on FILES tab!
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package p\n\nfunc B() int { return 20 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	advance(gitPollInterval)
	a.refreshGitContextTick()
	drainAllPendingActions(t, a, func() bool {
		return !a.gitCtx.inFlight[ws.ID] && !a.gitCtx.drawerChangesInFlight &&
			a.state.WorkspaceGit[ws.ID].DirtyCount == 2 && len(a.state.Drawer.Repo.Files) == 2
	})
	if a.state.Drawer.Tab != int(ui.DrawerTabFiles) {
		t.Fatalf("expected drawer to remain on FILES tab, got %d", a.state.Drawer.Tab)
	}
	bStatus := ""
	for _, e := range a.state.Drawer.TreeEntries {
		if e.RelPath == "b.go" {
			bStatus = e.GitStatus
		}
	}
	if bStatus != "M" {
		t.Fatalf("expected FILES tree badge M for b.go while on tabbed FILES tab, got %q", bStatus)
	}

	// 2. Simulate stale Drawer.Repo vs newer WorkspaceGit, then click tab:changes -> syncDrawerChangesIfStale refreshes immediately.
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package p\n\nfunc A() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.state.WorkspaceGit[ws.ID] = workspace.GitSummary{
		IsRepo:            true,
		Branch:            "main",
		DirtyCount:        1,
		StatusFingerprint: 999999,
		UpdatedAt:         now,
	}
	advance(2 * time.Second)
	a.renderNow()
	clicked := false
	for _, b := range a.geom.Drawer.Buttons {
		if b.ID == "tab:changes" {
			clicked = true
			a.handleDrawerMouse(ctx, b.Rect.X, b.Rect.Y, false)
			break
		}
	}
	if !clicked {
		t.Fatalf("tab:changes button not found in rendered drawer geometry")
	}
	drainAllPendingActions(t, a, func() bool {
		return !a.gitCtx.drawerChangesInFlight && len(a.state.Drawer.Repo.Files) == 1 && a.state.Drawer.Repo.Files[0].Path == "b.go"
	})
}

func TestUntrackedFolderVisibleInChangesDrawerAndNoPingPong(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	runGitTestCmd(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, repoDir, "add", ".")
	runGitTestCmd(t, repoDir, "commit", "-m", "init")
	if err := os.MkdirAll(filepath.Join(repoDir, "newdir", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "newdir", "sub", "a.go"), []byte("package sub\n\nfunc Untracked() int { return 42 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "newdir", "b.md"), []byte("# b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(140, 34)

	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
		InitialCwd: repoDir,
	})
	a.windowFocused = true
	ws, _, _ := a.state.AddWorkspace("repo", repoDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: repoDir}
	a.state.SwitchWorkspace(0)
	a.state.Drawer.Open = true
	a.state.Drawer.Tab = int(ui.DrawerTabChanges)
	a.state.Drawer.ShowDetail = true
	a.state.Drawer.ShowStaged = true // Even with ShowStaged=true, untracked contents must display!
	a.state.Drawer.RootDir = repoDir

	a.refreshDrawer(ctx, false)
	drainAllPendingActions(t, a, func() bool {
		return !a.state.Drawer.Loading && a.state.Drawer.Repo.IsRepo && a.state.Drawer.Diff != nil
	})

	sum, err := workspace.InspectGitSummaryCached(ctx, workspace.LocalExecutor{}, "", repoDir, false, "")
	if err != nil {
		t.Fatalf("InspectGitSummaryCached: %v", err)
	}
	if !sum.EqualState(a.state.Drawer.Repo.Summary()) {
		t.Fatalf("expected Drawer.Repo.Summary() == InspectGitSummaryCached(): drawer=%+v sum=%+v",
			a.state.Drawer.Repo.Summary(), sum)
	}
	if len(a.state.Drawer.Repo.Files) != 2 {
		t.Fatalf("expected 2 expanded untracked files in CHANGES, got %+v", a.state.Drawer.Repo.Files)
	}
	// Verify ShowStaged=true still shows untracked file contents.
	var diffText strings.Builder
	for _, l := range a.state.Drawer.Diff.Lines {
		diffText.WriteString(l.Text)
		diffText.WriteByte('\n')
	}
	if !strings.Contains(diffText.String(), "untracked file (not yet staged)") {
		t.Fatalf("expected staged untracked note in CHANGES drawer diff, got:\n%s", diffText.String())
	}

	// L1: pressing 's' on an untracked file while ShowStaged==true MUST stage it (not toast "Unstaged ...").
	a.state.Toast = nil
	a.toggleStageSelectedChange(ctx, nil)
	drainAllPendingActions(t, a, func() bool {
		return a.state.Toast != nil
	})
	if !strings.HasPrefix(a.state.Toast.Message, "Staged ") {
		t.Fatalf("L1: expected 'Staged ...' toast for untracked file in ShowStaged view, got %+v", a.state.Toast)
	}

	// Verify selectedDrawerFileAndLine reports isDir=true for trailing-slash untracked directory entries.
	a.state.Drawer.Repo.Files = append(a.state.Drawer.Repo.Files, workspace.ChangedFile{Path: "subrepo/", Untracked: true})
	a.state.Drawer.ChangeSelected = len(a.state.Drawer.Repo.Files) - 1
	a.state.Drawer.HistoryMode = false
	rel, _, isDir := a.selectedDrawerFileAndLine()
	if rel != "subrepo/" || !isDir {
		t.Fatalf("expected rel=subrepo/ isDir=true, got rel=%q isDir=%v", rel, isDir)
	}
	_ = ws
}
