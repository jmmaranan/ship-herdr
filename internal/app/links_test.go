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

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/vt"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// TestOpenerHelperProcess acts as a cross-platform subprocess fixture for opener tests.
func TestOpenerHelperProcess(t *testing.T) {
	mode := os.Getenv("SHIP_OPENER_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "fail_stderr":
		fmt.Fprintln(os.Stderr, "The file /nonexistent does not exist.")
		os.Exit(1)
	case "fail_noisy":
		fmt.Fprint(os.Stderr, "ERR_PREFIX "+strings.Repeat("x", 16*1024))
		os.Exit(2)
	case "fail_silent":
		os.Exit(3)
	case "fail_late":
		time.Sleep(120 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "late app exit error")
		if marker := os.Getenv("SHIP_OPENER_HELPER_MARKER"); marker != "" {
			_ = os.WriteFile(marker, []byte("done"), 0o600)
		}
		os.Exit(1)
	case "ok_stderr":
		fmt.Fprintln(os.Stderr, "harmless GTK warning")
		if marker := os.Getenv("SHIP_OPENER_HELPER_MARKER"); marker != "" {
			_ = os.WriteFile(marker, []byte("done"), 0o600)
		}
		os.Exit(0)
	}
	os.Exit(0)
}

func helperOpenerCmd(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestOpenerHelperProcess$")
	cmd.Env = append(os.Environ(), "SHIP_OPENER_HELPER_MODE="+mode)
	return cmd
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for marker file %s", path)
}

func drainPosted(a *App) {
	for {
		fn, ok := a.popAction()
		if !ok {
			return
		}
		fn()
	}
}

func drainPostedUntil(t *testing.T, a *App, timeout time.Duration, pred func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		drainPosted(a)
		if pred() {
			return true
		}
		select {
		case <-a.postWake:
		case <-time.After(10 * time.Millisecond):
		}
	}
	drainPosted(a)
	return pred()
}

func TestOpenerStartErrorAndAsyncNonZeroExitToast(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	a := New(sim, nil, Options{})
	a.cfg = config.Default()

	// 1. Start error (nonexistent executable): surfaces immediately as error toast.
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		return exec.Command(filepath.Join(t.TempDir(), "does-not-exist-opener")), nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	if a.state.Toast == nil || !a.state.Toast.IsError || !strings.HasPrefix(a.state.Toast.Message, "Open link failed:") {
		t.Fatalf("expected immediate start-error toast, got %+v", a.state.Toast)
	}

	// 2. Async non-zero exit with stderr on URL open: posts error toast containing stderr via a.post().
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		return helperOpenerCmd(t, "fail_stderr"), nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	if !drainPostedUntil(t, a, 3*time.Second, func() bool {
		return a.state.Toast != nil && a.state.Toast.IsError && strings.Contains(a.state.Toast.Message, "The file /nonexistent does not exist.")
	}) {
		t.Fatalf("expected async stderr error toast for URL open, got %+v", a.state.Toast)
	}

	// 3. Noisy stderr (> 16 KiB) stays bounded, truncated cleanly, and never blocks cmd.Wait().
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		return helperOpenerCmd(t, "fail_noisy"), nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	if !drainPostedUntil(t, a, 3*time.Second, func() bool {
		return a.state.Toast != nil && a.state.Toast.IsError && strings.Contains(a.state.Toast.Message, "ERR_PREFIX")
	}) {
		t.Fatalf("expected bounded noisy stderr toast, got %+v", a.state.Toast)
	}
	if len([]rune(a.state.Toast.Message)) > len("Open link failed: ")+maxOpenerToastRunes {
		t.Fatalf("toast message exceeded bounded length: %d runes", len([]rune(a.state.Toast.Message)))
	}

	// 4. Non-zero exit with empty stderr falls back to exit-status text.
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		return helperOpenerCmd(t, "fail_silent"), nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	if !drainPostedUntil(t, a, 3*time.Second, func() bool {
		return a.state.Toast != nil && a.state.Toast.IsError && strings.Contains(a.state.Toast.Message, "exit status 3")
	}) {
		t.Fatalf("expected exit-status fallback toast, got %+v", a.state.Toast)
	}

	// 5. Exit 0 with harmless stderr warning must NOT overwrite the success toast with an error (N1 deterministic wait).
	okMarker := filepath.Join(t.TempDir(), "ok.marker")
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		cmd := helperOpenerCmd(t, "ok_stderr")
		cmd.Env = append(cmd.Env, "SHIP_OPENER_HELPER_MARKER="+okMarker)
		return cmd, nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	waitForFile(t, okMarker, 3*time.Second)
	time.Sleep(30 * time.Millisecond)
	drainPosted(a)
	if a.state.Toast == nil || a.state.Toast.IsError {
		t.Fatalf("exit-0 opener with stderr warning must not post error toast, got %+v", a.state.Toast)
	}

	// 5b. L1: non-zero exit AFTER openerFailureWindow (e.g. synchronously run GUI/editor app
	// exiting minutes later) must NOT flash a stale "Open link failed" toast.
	origWindow := openerFailureWindow
	openerFailureWindow = 40 * time.Millisecond
	t.Cleanup(func() { openerFailureWindow = origWindow })
	lateMarker := filepath.Join(t.TempDir(), "late.marker")
	a.openURLCmdFn = func(string) (*exec.Cmd, error) {
		cmd := helperOpenerCmd(t, "fail_late")
		cmd.Env = append(cmd.Env, "SHIP_OPENER_HELPER_MARKER="+lateMarker)
		return cmd, nil
	}
	a.openDetectedLink(context.Background(), 0, vt.DetectedLink{
		Kind:   vt.LinkURL,
		Target: "https://example.com",
	}, false)
	waitForFile(t, lateMarker, 3*time.Second)
	time.Sleep(30 * time.Millisecond)
	drainPosted(a)
	if a.state.Toast == nil || a.state.Toast.IsError {
		t.Fatalf("late non-zero exit past openerFailureWindow must not post error toast, got %+v", a.state.Toast)
	}
	openerFailureWindow = origWindow

	// 6. Drawer open-in-system-app path also surfaces async non-zero opener stderr.
	root := t.TempDir()
	rel := "photo.png"
	if err := os.WriteFile(filepath.Join(root, rel), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.state.Drawer.RootDir = root
	a.state.Drawer.Machine = ""
	a.state.Drawer.TreeEntries = []workspace.TreeEntry{{Name: rel, RelPath: rel}}
	a.state.Drawer.FileSelected = 0
	a.openPathCmdFn = func(string) (*exec.Cmd, error) {
		return helperOpenerCmd(t, "fail_stderr"), nil
	}
	a.openDrawerInSystemApp()
	if !drainPostedUntil(t, a, 3*time.Second, func() bool {
		return a.state.Toast != nil && a.state.Toast.IsError &&
			strings.HasPrefix(a.state.Toast.Message, "Open failed:") &&
			strings.Contains(a.state.Toast.Message, "The file /nonexistent does not exist.")
	}) {
		t.Fatalf("expected async stderr error toast from drawer system-app open, got %+v", a.state.Toast)
	}
}

func TestLimitedBufferAndFormatOpenerFailure(t *testing.T) {
	var lb limitedBuffer
	lb.limit = 16
	n, err := lb.Write([]byte("0123456789"))
	if err != nil || n != 10 {
		t.Fatalf("first write = (%d, %v), want (10, nil)", n, err)
	}
	n, err = lb.Write([]byte("abcdefghijklmno"))
	if err != nil || n != 15 {
		t.Fatalf("second write = (%d, %v), want (15, nil)", n, err)
	}
	if got := lb.String(); got != "0123456789abcdef" {
		t.Fatalf("limitedBuffer = %q, want %q", got, "0123456789abcdef")
	}

	if got := formatOpenerFailure(nil, "  line1 \n\t line2  "); got != "line1 line2" {
		t.Fatalf("formatOpenerFailure whitespace collapse = %q", got)
	}
}
