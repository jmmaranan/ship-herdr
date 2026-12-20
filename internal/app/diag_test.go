package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestAppSafeGoRecoversAndPostsToast(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	logDir := filepath.Join(t.TempDir(), "diag")
	store := diag.NewStore(diag.StoreOptions{Dir: logDir})
	a := New(sim, nil, Options{
		Version:    "0.3.15",
		Commit:     "testsha",
		DiagStore:  store,
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
	})

	a.safeGo("git-poll", func() {
		panic("unexpected git boom")
	})

	// Wait for the recovered panic to post its toast callback onto postQueue.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if fn, ok := a.popAction(); ok && fn != nil {
			fn()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if a.state.Toast == nil || !a.state.Toast.IsError {
		t.Fatalf("expected error toast after safeGo panic, got %+v", a.state.Toast)
	}
	if !strings.Contains(a.state.Toast.Message, "git-poll") || !strings.Contains(a.state.Toast.Message, "unexpected git boom") {
		t.Fatalf("unexpected safeGo toast message: %q", a.state.Toast.Message)
	}

	entries, err := store.RecentErrors(5)
	if err != nil || len(entries) != 1 || entries[0].Component != "git-poll" {
		t.Fatalf("expected 1 logged error in DiagStore, got entries=%+v err=%v", entries, err)
	}
}

func TestAppSafeGoFatalCleansUpWritesCrashAndExits(t *testing.T) {
	diag.ResetFatalCrashState()
	t.Cleanup(diag.ResetFatalCrashState)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	logDir := filepath.Join(t.TempDir(), "diag-fatal")
	store := diag.NewStore(diag.StoreOptions{Dir: logDir})

	var cleanupCalled bool
	var stderr bytes.Buffer
	exitCh := make(chan int, 1)
	var heldMu sync.Mutex

	a := New(sim, nil, Options{
		Version:      "0.3.15",
		Commit:       "testsha",
		DiagStore:    store,
		CrashCleanup: func() { cleanupCalled = true },
		ConfigPath:   filepath.Join(t.TempDir(), "nonexistent.toml"),
	})
	a.crashStderr = &stderr
	a.crashExitFn = func(code int) { exitCh <- code }

	a.safeGoFatal("pane-stream", func() {
		heldMu.Lock()
		panic("vt boom while holding lock")
	})

	select {
	case code := <-exitCh:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for safeGoFatal exit")
	}
	if !cleanupCalled {
		t.Fatalf("expected CrashCleanup to run on fatal background panic")
	}
	if !strings.Contains(stderr.String(), store.CrashPath()) {
		t.Fatalf("expected crash path in stderr: %q", stderr.String())
	}
	rec, err := store.LoadPendingCrash()
	if err != nil || rec == nil || !strings.Contains(rec.Body, "[pane-stream] vt boom while holding lock") {
		t.Fatalf("unexpected crash record: rec=%+v err=%v", rec, err)
	}
}

func TestReportRuntimeErrorLogsScrubbedAndSkipsCancelAndHints(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	home := t.TempDir()
	t.Setenv("HOME", home)
	logDir := filepath.Join(t.TempDir(), "diag-err")
	store := diag.NewStore(diag.StoreOptions{Dir: logDir})
	a := New(sim, nil, Options{
		Version:    "0.3.16",
		Commit:     "testsha",
		DiagStore:  store,
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
	})
	a.ghCheckFn = func(context.Context) (bool, string) { return false, "stubbed" }

	// L1: Empty log shows toast without opening ModalReport or starting gh auth check.
	a.executePaletteItem(context.Background(), state.PaletteItem{ID: "cmd:view_errors"})
	if a.state.Modal != nil {
		t.Fatalf("expected no modal when error log is empty, got %+v", a.state.Modal)
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "No recent errors logged") {
		t.Fatalf("expected 'No recent errors logged' toast, got %+v", a.state.Toast)
	}

	// Benign UX guidance toast must NOT be logged.
	a.state.SetToast("Select a file to open in $EDITOR", true, 2*time.Second)
	// Context cancellations must NOT be logged.
	a.reportRuntimeError("git", "git canceled", context.Canceled, 2*time.Second)
	a.reportRuntimeError("hc", "rpc timeout", context.DeadlineExceeded, 2*time.Second)

	entries, err := store.RecentErrors(10)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 logged errors for hints/cancellations, got %+v err=%v", entries, err)
	}

	// Operational failure toast IS persisted scrubbed and appears in ModalReport + View recent errors.
	dupErr := errors.New("exec: not found")
	secretErr := errors.New("exec " + home + "/bin/nvim failed token=ghp_1234567890abcdef1234567890 " + dupErr.Error())
	a.reportRuntimeError("editor", "open editor failed ("+home+"/bin/nvim): "+dupErr.Error(), secretErr, 4*time.Second)
	if a.state.Toast == nil || !a.state.Toast.IsError || !strings.Contains(a.state.Toast.Message, "open editor failed") {
		t.Fatalf("expected error toast to be displayed, got %+v", a.state.Toast)
	}

	entries, err = store.RecentErrors(10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 logged error, got %+v err=%v", entries, err)
	}
	if entries[0].Component != "editor" {
		t.Fatalf("expected component=editor, got %q", entries[0].Component)
	}
	if strings.Contains(entries[0].Error, home) || strings.Contains(entries[0].Message, home) || strings.Contains(entries[0].Error, "ghp_1234567890abcdef1234567890") {
		t.Fatalf("expected $HOME and token scrubbed from error log entry, got %+v", entries[0])
	}

	// L2: Duplicate error substring in Message + Error is NOT repeated in bundle markdown.
	a.reportRuntimeError("editor", "open editor failed (nvim): exec: not found", dupErr, 4*time.Second)
	// Add a pending crash so narrow viewports do NOT hit maxScroll clamp on ### Recent Errors (M1).
	if err := store.WriteCrash(diag.BuildMeta{Version: "0.3.16", Commit: "testsha"}, "boom", []byte(strings.Repeat("goroutine 1 [running]:\nmain.main()\n", 20))); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}

	// Command Palette "View recent errors" opens ModalReport anchored to ### Recent Errors.
	a.executePaletteItem(context.Background(), state.PaletteItem{ID: "cmd:view_errors"})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport || a.state.Modal.Report == nil {
		t.Fatalf("expected ModalReport open from cmd:view_errors, got %+v", a.state.Modal)
	}
	if a.state.Modal.Report.ErrorCount != 3 || !strings.Contains(a.state.Modal.Report.Markdown, "### Recent Errors (3)") {
		t.Fatalf("expected Recent Errors (3) in ModalReport, got count=%d md=%s", a.state.Modal.Report.ErrorCount, a.state.Modal.Report.Markdown)
	}
	if strings.Contains(a.state.Modal.Report.Markdown, "exec: not found: exec: not found") {
		t.Fatalf("expected deduplicated error text in bundle markdown:\n%s", a.state.Modal.Report.Markdown)
	}

	// M1: Render at 60x24 and 80x30 and verify the FIRST visible preview row starts with "### Recent Errors".
	for _, sz := range [][2]int{{60, 24}, {80, 30}} {
		a.executePaletteItem(context.Background(), state.PaletteItem{ID: "cmd:view_errors"})
		sim.SetSize(sz[0], sz[1])
		a.renderNow()
		if len(a.geom.Modal.Rows) == 0 {
			t.Fatalf("%dx%d: expected rendered modal preview rows", sz[0], sz[1])
		}
		firstRow := a.geom.Modal.Rows[0].Rect
		var sb strings.Builder
		for x := firstRow.X; x < firstRow.X+firstRow.W; x++ {
			ch, _, _, _ := sim.GetContent(x, firstRow.Y)
			if ch == 0 {
				ch = ' '
			}
			sb.WriteRune(ch)
		}
		gotLine := strings.TrimSpace(sb.String())
		if !strings.HasPrefix(gotLine, "### Recent Errors") {
			t.Fatalf("%dx%d: expected first preview row to start with '### Recent Errors', got %q (scroll=%d)", sz[0], sz[1], gotLine, a.state.Modal.Scroll)
		}
	}
}

func TestResolveLocalEditorArgvAndOpenPathInEditorTabErrorLogged(t *testing.T) {
	// 1. Local bare command resolves via LookPath (macOS Homebrew launchd PATH hardening).
	called := ""
	got := resolveLocalEditorArgv([]string{"nvim", "--clean"}, "", func(name string) (string, error) {
		called = name
		return "/opt/homebrew/bin/nvim", nil
	})
	if called != "nvim" || len(got) != 2 || got[0] != "/opt/homebrew/bin/nvim" || got[1] != "--clean" {
		t.Fatalf("unexpected local resolved argv: called=%q got=%v", called, got)
	}

	// 2. Remote workspace keeps bare command untouched (resolved on remote host PATH).
	called = ""
	gotRemote := resolveLocalEditorArgv([]string{"nvim", "-u", "NONE"}, "prod-box", func(name string) (string, error) {
		called = name
		return "/opt/homebrew/bin/nvim", nil
	})
	if called != "" || gotRemote[0] != "nvim" {
		t.Fatalf("expected remote editor kept bare without LookPath, called=%q got=%v", called, gotRemote)
	}

	// 3. Explicit path skips LookPath.
	called = ""
	gotAbs := resolveLocalEditorArgv([]string{"/usr/local/bin/vim"}, "", func(name string) (string, error) {
		called = name
		return "/other/vim", nil
	})
	if called != "" || gotAbs[0] != "/usr/local/bin/vim" {
		t.Fatalf("expected explicit path untouched, called=%q got=%v", called, gotAbs)
	}

	// 4. Local openPathInEditorTab resolves editor on PATH and logs spawn failure to errors.jsonl.
	fakeBinDir := t.TempDir()
	fakeEditor := filepath.Join(fakeBinDir, "fake-edit")
	if err := os.WriteFile(fakeEditor, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EDITOR", "fake-edit")

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	store := diag.NewStore(diag.StoreOptions{Dir: filepath.Join(t.TempDir(), "diag-ed")})
	a := New(sim, nil, Options{
		Version:    "0.3.16",
		Commit:     "testsha",
		DiagStore:  store,
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
	})
	a.cfg.Editor = "fake-edit"
	a.state.AddWorkspace("ws", t.TempDir(), "", "t1")
	a.state.SwitchWorkspace(0)

	// No hc client attached -> spawnTerminalFor fails and logs the resolved path to errors.jsonl.
	a.openPathInEditorTab(context.Background(), t.TempDir(), "README.md", "", 10)
	entries, err := store.RecentErrors(5)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 logged editor failure, got %+v err=%v", entries, err)
	}
	if entries[0].Component != "editor" || !strings.Contains(entries[0].Message, fakeEditor) {
		t.Fatalf("expected resolved editor path %q in logged message, got %+v", fakeEditor, entries[0])
	}
}
