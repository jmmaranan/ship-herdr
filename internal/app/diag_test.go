package app

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/diag"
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
