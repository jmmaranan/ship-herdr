package diag

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func TestRecoverAndRecordCallsCleanupBeforeWriting(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	t.Setenv("USER", "alice")
	home := filepath.Join(t.TempDir(), "alice-home")
	t.Setenv("HOME", home)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	meta := BuildMeta{Version: "0.3.15", Commit: "abc1234"}

	var cleanupRan bool
	var crashExistedDuringCleanup bool

	err, outcome := RunWithRecovery(store, meta, func() {
		cleanupRan = true
		rec, _ := store.LoadPendingCrash()
		crashExistedDuringCleanup = rec != nil
	}, func() error {
		panic("fatal panic in " + home + " ghp_1234567890abcdef123456")
	})

	if !outcome.Recovered || outcome.WriteErr != nil || err != nil {
		t.Fatalf("RunWithRecovery = (%v, %+v), want recovered with nil WriteErr", err, outcome)
	}
	if outcome.CrashPath != store.CrashPath() {
		t.Fatalf("outcome.CrashPath = %q, want %q", outcome.CrashPath, store.CrashPath())
	}
	if !cleanupRan {
		t.Fatalf("expected cleanup (screen.Fini) to run on panic")
	}
	if crashExistedDuringCleanup {
		t.Fatalf("cleanup must run BEFORE WriteCrash writes last-crash.md")
	}

	var notice bytes.Buffer
	FormatCrashNotice(&notice, outcome)
	if !strings.Contains(notice.String(), store.CrashPath()) || !strings.Contains(notice.String(), "ship report --crash") {
		t.Fatalf("expected crash path %q and 'ship report --crash' in notice: %q", store.CrashPath(), notice.String())
	}

	rec, loadErr := store.LoadPendingCrash()
	if loadErr != nil || rec == nil {
		t.Fatalf("LoadPendingCrash = (%v, %v), want non-nil", rec, loadErr)
	}
	if strings.Contains(rec.Body, home) || strings.Contains(rec.Body, "ghp_1234567890abcdef123456") {
		t.Fatalf("crash report leaked sensitive data:\n%s", rec.Body)
	}
	if !strings.Contains(rec.Body, "TestRecoverAndRecordCallsCleanupBeforeWriting") {
		t.Fatalf("expected debug.Stack() frame in crash report:\n%s", rec.Body)
	}
}

func TestRunWithRecoveryWriteFailureFallsBackToScrubbedStderrTrace(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	t.Setenv("USER", "alice")
	home := filepath.Join(t.TempDir(), "alice-home")
	t.Setenv("HOME", home)

	// Blocking regular file makes WriteCrash fail cleanly.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(StoreOptions{Dir: blockingFile})

	_, outcome := RunWithRecovery(store, BuildMeta{Version: "0.3.15"}, nil, func() error {
		panic("unwritable crash at " + home + " ghp_1234567890abcdef123456")
	})
	if !outcome.Recovered || outcome.WriteErr == nil {
		t.Fatalf("expected recovered with non-nil WriteErr, got %+v", outcome)
	}
	var stderr bytes.Buffer
	FormatCrashNotice(&stderr, outcome)
	msg := stderr.String()
	if !strings.Contains(msg, "could not save crash log") || !strings.Contains(msg, "unwritable crash at ~") {
		t.Fatalf("expected fallback scrubbed panic in stderr:\n%s", msg)
	}
	if !strings.Contains(msg, "TestRunWithRecoveryWriteFailureFallsBackToScrubbedStderrTrace") {
		t.Fatalf("expected fallback scrubbed stack in stderr:\n%s", msg)
	}
	if strings.Contains(msg, home) || strings.Contains(msg, "ghp_1234567890abcdef123456") {
		t.Fatalf("fallback stderr trace leaked secret:\n%s", msg)
	}
}

func TestRecoverAndRecordSurvivesPanickingCleanup(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	meta := BuildMeta{Version: "0.3.15"}

	// Also exercise direct defer RecoverAndRecord call path.
	runDirect := func() {
		defer RecoverAndRecord(store, meta, func() {
			panic("cleanup itself panicked")
		})
		panic("primary panic")
	}
	runDirect()

	rec, err := store.LoadPendingCrash()
	if err != nil || rec == nil {
		t.Fatalf("expected crash record even when cleanup panicked: rec=%v err=%v", rec, err)
	}
	if !strings.Contains(rec.Body, "primary panic") {
		t.Fatalf("expected primary panic text in crash report:\n%s", rec.Body)
	}
}

func TestRunWithRecoveryNoPanicPath(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	cleanupCalled := false

	err, outcome := RunWithRecovery(store, BuildMeta{Version: "0.3.15"}, func() {
		cleanupCalled = true
	}, func() error {
		return nil
	})
	if err != nil || outcome.Recovered || cleanupCalled {
		t.Fatalf("unexpected non-panic result: err=%v outcome=%+v cleanupCalled=%v", err, outcome, cleanupCalled)
	}
	if rec, _ := store.LoadPendingCrash(); rec != nil {
		t.Fatalf("expected no crash record on clean exit")
	}
}

func TestSafeGoFatalPanicWhileHoldingMutexRestoresAndExits(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	meta := BuildMeta{Version: "0.3.15", Commit: "abc1234"}

	var heldMu sync.Mutex
	var cleanupRan bool
	var crashExistedDuringCleanup bool
	var stderr bytes.Buffer
	exitCh := make(chan int, 1)

	SafeGoFatal(store, meta, "pane-stream", func() {
		cleanupRan = true
		rec, _ := store.LoadPendingCrash()
		crashExistedDuringCleanup = rec != nil
	}, &stderr, func(code int) {
		exitCh <- code
	}, func() {
		// Simulate PaneVT.WriteSyncStatus panicking while holding p.mu without defer Unlock.
		heldMu.Lock()
		panic("simulated emulator panic under lock")
	})

	select {
	case code := <-exitCh:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SafeGoFatal exit hook (possible deadlock)")
	}
	if !FatalCrashStarted() {
		t.Fatalf("expected FatalCrashStarted() == true after SafeGoFatal panic")
	}
	if !cleanupRan {
		t.Fatalf("expected cleanup (finiScreen) to run before exit")
	}
	if crashExistedDuringCleanup {
		t.Fatalf("cleanup must run BEFORE last-crash.md is written")
	}
	if !strings.Contains(stderr.String(), store.CrashPath()) {
		t.Fatalf("expected crash path in stderr notice, got %q", stderr.String())
	}
	rec, err := store.LoadPendingCrash()
	if err != nil || rec == nil {
		t.Fatalf("expected last-crash.md to be written: rec=%v err=%v", rec, err)
	}
	if !strings.Contains(rec.Body, "[pane-stream] simulated emulator panic under lock") {
		t.Fatalf("unexpected crash body:\n%s", rec.Body)
	}
}

func TestSafeGoFatalSecondaryMainPanicDoesNotOverwriteRootCause(t *testing.T) {
	ResetFatalCrashState()
	t.Cleanup(ResetFatalCrashState)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	meta := BuildMeta{Version: "0.3.15"}

	inCleanup := make(chan struct{})
	releaseCleanup := make(chan struct{})
	exitCh := make(chan int, 1)
	var stderr bytes.Buffer

	SafeGoFatal(store, meta, "pane-stream", func() {
		close(inCleanup)
		<-releaseCleanup
	}, &stderr, func(code int) {
		exitCh <- code
	}, func() {
		panic("root cause background panic")
	})

	<-inCleanup
	if !FatalCrashStarted() {
		t.Fatalf("expected FatalCrashStarted() == true before cleanup runs")
	}

	mainDone := make(chan CrashOutcome, 1)
	go func() {
		_, outcome := RunWithRecovery(store, meta, nil, func() error {
			panic("secondary main symptom panic")
		})
		mainDone <- outcome
	}()

	time.Sleep(25 * time.Millisecond)
	close(releaseCleanup)

	select {
	case code := <-exitCh:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SafeGoFatal exit")
	}

	select {
	case outcome := <-mainDone:
		if outcome.Recovered {
			t.Fatalf("secondary RunWithRecovery panic should defer to winning SafeGoFatal, got %+v", outcome)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for secondary RunWithRecovery to unblock")
	}

	rec, err := store.LoadPendingCrash()
	if err != nil || rec == nil {
		t.Fatalf("LoadPendingCrash = (%v, %v)", rec, err)
	}
	if !strings.Contains(rec.Body, "root cause background panic") || strings.Contains(rec.Body, "secondary main symptom panic") {
		t.Fatalf("last-crash.md did not preserve root cause:\n%s", rec.Body)
	}
}

// TestSafeGoFatalSubprocessMainEventLoopRace reproduces the exact main + tcell
// ChannelEvents + SafeGoFatal(cleanup=Fini) shutdown sequence in real subprocesses
// to verify that Fini closing tcellEvents never causes main to exit 0 before
// last-crash.md, stderr notice, and os.Exit(1) complete.
func TestSafeGoFatalSubprocessMainEventLoopRace(t *testing.T) {
	if os.Getenv("SHIP_DIAG_FATAL_RACE_HELPER") == "1" {
		logDir := os.Getenv("SHIP_DIAG_HELPER_LOG_DIR")
		store := NewStore(StoreOptions{Dir: logDir})
		meta := BuildMeta{Version: "0.3.15", Commit: "helper"}

		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			os.Exit(2)
		}
		var finiOnce sync.Once
		finiScreen := func() { finiOnce.Do(sim.Fini) }
		defer finiScreen()

		runErr, crash := RunWithRecovery(store, meta, finiScreen, func() error {
			tcellEvents := make(chan tcell.Event, 16)
			stopPoll := make(chan struct{})
			go sim.ChannelEvents(tcellEvents, stopPoll)
			defer close(stopPoll)

			SafeGoFatal(store, meta, "pane-stream", finiScreen, os.Stderr, os.Exit, func() {
				time.Sleep(5 * time.Millisecond)
				panic("fatal worker panic under simscreen")
			})

			for {
				_, ok := <-tcellEvents
				if !ok {
					return nil
				}
			}
		})
		if crash.Recovered {
			FormatCrashNotice(os.Stderr, crash)
			os.Exit(1)
		}
		if FatalCrashStarted() {
			select {}
		}
		if runErr != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	for iter := 0; iter < 10; iter++ {
		logDir := filepath.Join(t.TempDir(), "logs")
		cmd := exec.Command(exe, "-test.run=^TestSafeGoFatalSubprocessMainEventLoopRace$")
		cmd.Env = append(os.Environ(),
			"SHIP_DIAG_FATAL_RACE_HELPER=1",
			"SHIP_DIAG_HELPER_LOG_DIR="+logDir,
		)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		runErr := cmd.Run()

		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("iter %d: expected exit code 1, got err=%v output=%q", iter, runErr, out.String())
		}
		store := NewStore(StoreOptions{Dir: logDir})
		if !strings.Contains(out.String(), store.CrashPath()) {
			t.Fatalf("iter %d: stderr missing crash path %q; output=%q", iter, store.CrashPath(), out.String())
		}
		rec, loadErr := store.LoadPendingCrash()
		if loadErr != nil || rec == nil {
			t.Fatalf("iter %d: last-crash.md missing: rec=%v err=%v", iter, rec, loadErr)
		}
		if !strings.Contains(rec.Body, "[pane-stream] fatal worker panic under simscreen") {
			t.Fatalf("iter %d: unexpected crash body:\n%s", iter, rec.Body)
		}
	}
}

func TestSafeGoRecoversLogsAndNotifiesWithoutCrashing(t *testing.T) {
	t.Setenv("USER", "alice")
	home := filepath.Join(t.TempDir(), "alice-home")
	t.Setenv("HOME", home)

	logDir := filepath.Join(t.TempDir(), "logs")
	store := NewStore(StoreOptions{Dir: logDir})
	meta := BuildMeta{Version: "0.3.15", Commit: "abc1234"}

	done := make(chan string, 1)
	SafeGo(store, meta, "git-poll", func(summary string) {
		done <- summary
		// Verify a panicking onPanic callback is also safely contained.
		panic("callback panic")
	}, func() {
		panic("async worker failed at " + home + " Bearer secretToken987654321")
	})

	select {
	case summary := <-done:
		if strings.Contains(summary, home) || strings.Contains(summary, "secretToken987654321") {
			t.Fatalf("SafeGo onPanic summary leaked secret: %q", summary)
		}
		if !strings.Contains(summary, "async worker failed at ~") {
			t.Fatalf("unexpected SafeGo summary: %q", summary)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SafeGo onPanic callback")
	}

	// Non-fatal goroutine panic writes to errors.jsonl and does NOT create last-crash.md.
	if rec, err := store.LoadPendingCrash(); err != nil || rec != nil {
		t.Fatalf("SafeGo should not write last-crash.md: rec=%v err=%v", rec, err)
	}
	recent, err := store.RecentErrors(5)
	if err != nil || len(recent) != 1 {
		t.Fatalf("expected 1 logged error from SafeGo, got len=%d err=%v", len(recent), err)
	}
	if recent[0].Component != "git-poll" || recent[0].Stack == "" {
		t.Fatalf("unexpected SafeGo error entry: %+v", recent[0])
	}
	if strings.Contains(recent[0].Error, home) || strings.Contains(recent[0].Stack, home) {
		t.Fatalf("SafeGo error entry leaked home path: %+v", recent[0])
	}

	// Normal non-panicking SafeGo executes cleanly.
	var wg sync.WaitGroup
	wg.Add(1)
	ran := false
	SafeGo(store, meta, "ok-worker", func(string) {
		t.Errorf("onPanic should not fire on clean goroutine")
	}, func() {
		defer wg.Done()
		ran = true
	})
	wg.Wait()
	if !ran {
		t.Fatalf("SafeGo did not execute fn")
	}
}
