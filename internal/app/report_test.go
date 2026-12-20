package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func newReportTestApp(t *testing.T, store *diag.Store) *App {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(110, 34)
	t.Cleanup(sim.Fini)

	a := New(sim, nil, Options{
		Version:    "0.3.15",
		Commit:     "abc1234",
		DiagStore:  store,
		ConfigPath: filepath.Join(t.TempDir(), "nonexistent.toml"),
	})
	a.ghCheckFn = func(context.Context) (bool, string) {
		return true, "gh authenticated"
	}
	return a
}

func waitForPostedAction(t *testing.T, a *App, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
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
	t.Fatalf("timed out waiting for posted action condition")
}

func TestReportModalStartupCrashRecoveryAndDismiss(t *testing.T) {
	ctx := context.Background()

	// 1. Nil DiagStore is a clean no-op.
	aNil := newReportTestApp(t, nil)
	aNil.checkPendingCrashOnStartup(ctx)
	if aNil.state.Modal != nil {
		t.Fatalf("expected no modal when DiagStore is nil, got %+v", aNil.state.Modal)
	}

	// 2. Pending crash auto-opens ModalReport with HasCrash=true and async gh check.
	store := diag.NewStore(diag.StoreOptions{Dir: filepath.Join(t.TempDir(), "diag")})
	meta := diag.BuildMeta{Version: "0.3.15", Commit: "abc1234"}
	if err := store.WriteCrash(meta, "nil pointer in render", []byte("goroutine 1 [running]:\nmain.go:42\n")); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}

	a := newReportTestApp(t, store)
	a.checkPendingCrashOnStartup(ctx)
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport || a.state.Modal.Report == nil {
		t.Fatalf("expected ModalReport on startup with pending crash, got %+v", a.state.Modal)
	}
	r := a.state.Modal.Report
	if !r.HasCrash {
		t.Fatalf("expected HasCrash=true")
	}
	if !strings.Contains(r.Title, "nil pointer in render") {
		t.Fatalf("unexpected crash title: %q", r.Title)
	}
	waitForPostedAction(t, a, func() bool { return !r.GHChecking })
	if !r.GHAvailable || r.GHStatus != "gh authenticated" {
		t.Fatalf("expected GHAvailable=true after async check, got avail=%v status=%q", r.GHAvailable, r.GHStatus)
	}

	// 3. Existing modal is never overwritten by startup crash check.
	a.state.Modal = &state.ModalState{Kind: state.ModalHelp, Title: "Help"}
	a.checkPendingCrashOnStartup(ctx)
	if a.state.Modal.Kind != state.ModalHelp {
		t.Fatalf("expected existing modal to stay open, got %v", a.state.Modal.Kind)
	}

	// 4. Open again: single 'd' must prompt confirmation without deleting last-crash.md;
	// 'n' cancels confirmation; 'd' then 'y' deletes last-crash.md and closes modal.
	a.state.Modal = nil
	a.checkPendingCrashOnStartup(ctx)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Report.ConfirmAction != "dismiss_crash" {
		t.Fatalf("expected dismiss_crash confirmation prompt after single 'd', got %+v", a.state.Modal)
	}
	if rec, err := store.LoadPendingCrash(); err != nil || rec == nil {
		t.Fatalf("single 'd' must NOT delete last-crash.md before confirmation")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'n', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Report.ConfirmAction != "" {
		t.Fatalf("expected 'n' to cancel confirmation without closing modal")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected modal closed after confirmed dismiss")
	}
	rec, err := store.LoadPendingCrash()
	if err != nil || rec != nil {
		t.Fatalf("expected pending crash deleted after confirmed dismiss, got rec=%+v err=%v", rec, err)
	}
}

func TestReportModalEntrypointsTitleScrollCopyBrowserAndEditor(t *testing.T) {
	ctx := context.Background()
	store := diag.NewStore(diag.StoreOptions{Dir: filepath.Join(t.TempDir(), "diag")})
	_ = store.LogError(diag.BuildMeta{Version: "0.3.15", Commit: "abc1234"}, "hc", "stream disconnected", errors.New("eof"), nil)
	a := newReportTestApp(t, store)

	// 1. Entrypoint: Command Palette ("cmd:report_issue").
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:report_issue"})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport {
		t.Fatalf("expected ModalReport from palette item, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 2. Entrypoint: Ship Menu ('r' hotkey on desktop).
	a.state.Modal = &state.ModalState{Kind: state.ModalShipMenu, Title: "Ship"}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport {
		t.Fatalf("expected ModalReport from ship menu hotkey 'r', got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 3. Entrypoint: control socket op ("app.report_issue") + status reports "report".
	rep := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "app.report_issue",
		Args:    map[string]any{"title": "bug: custom title"},
	})
	if !rep.OK {
		t.Fatalf("app.report_issue failed: %+v", rep)
	}
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalReport || a.state.Modal.Report.Title != "bug: custom title" {
		t.Fatalf("unexpected modal after app.report_issue: %+v", a.state.Modal)
	}
	if got := a.buildStatusSnapshot().Modal; got != "report" {
		t.Fatalf("status modal = %q, want report", got)
	}

	// Render once so geometry/buttons/rows are populated for scroll & mouse tests.
	a.renderNow()

	// 4. Title editing via Tab, runes, Backspace, Enter.
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if !a.state.Modal.Report.EditingTitle {
		t.Fatalf("expected EditingTitle=true after Tab")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, '!', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, '?', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyBackspace2, 0, tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.Modal.Report.EditingTitle {
		t.Fatalf("expected EditingTitle=false after Enter")
	}
	if a.state.Modal.Report.Title != "bug: custom title!" {
		t.Fatalf("Title = %q, want %q", a.state.Modal.Report.Title, "bug: custom title!")
	}

	// 5. Copy action ('c').
	var copied string
	a.reportCopyFn = func(s string) { copied = s }
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'c', tcell.ModNone))
	if copied == "" || copied != a.state.Modal.Report.Markdown {
		t.Fatalf("expected reportCopyFn to receive exact markdown")
	}

	// 6. Browser action ('b') with large bundle triggers >4096B clipboard fallback.
	bigMD := strings.Repeat("diagnostic line 0123456789 abcdefghij\n", 160)
	a.state.Modal.Report.Markdown = bigMD
	a.state.Modal.Report.Lines = strings.Split(bigMD, "\n")
	copied = ""
	var openedURL string
	a.openURLFn = func(u string) error {
		openedURL = u
		return nil
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'b', tcell.ModNone))
	if openedURL == "" || len(openedURL) > diag.MaxBrowserURLLen {
		t.Fatalf("unexpected openedURL len=%d: %q", len(openedURL), openedURL)
	}
	if copied != bigMD {
		t.Fatalf("expected automatic clipboard fallback copy for >4096B URL")
	}

	// 7. Scrolling via keyboard + mouse wheel.
	a.renderNow()
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	if a.state.Modal.Scroll != 1 {
		t.Fatalf("Scroll after Down = %d, want 1", a.state.Modal.Scroll)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.Modal.Box.X+4, a.geom.Modal.Box.Y+4, tcell.WheelDown, tcell.ModNone))
	if a.state.Modal.Scroll <= 1 {
		t.Fatalf("expected WheelDown to advance scroll, got %d", a.state.Modal.Scroll)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyHome, 0, tcell.ModNone))
	if a.state.Modal.Scroll != 0 {
		t.Fatalf("expected Home to reset scroll to 0, got %d", a.state.Modal.Scroll)
	}

	// 8. Edit in $EDITOR ('e'): private 0700 dir + 0600 file, reads back edits, cleans up dir.
	var editedDir string
	a.reportEditorFn = func(path string) error {
		editedDir = filepath.Dir(path)
		if runtime.GOOS != "windows" {
			if dfi, err := os.Stat(editedDir); err != nil || dfi.Mode().Perm() != 0o700 {
				t.Errorf("temp dir perm = %v err=%v, want 0700", dfi.Mode().Perm(), err)
			}
			if ffi, err := os.Stat(path); err != nil || ffi.Mode().Perm() != 0o600 {
				t.Errorf("temp file perm = %v err=%v, want 0600", ffi.Mode().Perm(), err)
			}
		}
		return os.WriteFile(path, []byte("### Edited\n\nCustom repro steps\n"), 0o600)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'e', tcell.ModNone))
	if a.state.Modal.Report.Markdown != "### Edited\n\nCustom repro steps" {
		t.Fatalf("edited markdown = %q", a.state.Modal.Report.Markdown)
	}
	if _, err := os.Stat(editedDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp editor dir %q cleaned up, stat err=%v", editedDir, err)
	}

	// 9. Mouse click on Close button closes modal.
	a.renderNow()
	var closeBtnFound bool
	for _, btn := range a.geom.Modal.Buttons {
		if btn.ID == "report:close" {
			closeBtnFound = true
			a.handleMouse(ctx, tcell.NewEventMouse(btn.Rect.X, btn.Rect.Y, tcell.Button1, tcell.ModNone))
			break
		}
	}
	if !closeBtnFound {
		t.Fatalf("report:close button not found in modal geometry")
	}
	if a.state.Modal != nil {
		t.Fatalf("expected clicking report:close to close modal")
	}
}

func TestReportModalAsyncGHSubmitSuccessAndFailure(t *testing.T) {
	ctx := context.Background()
	store := diag.NewStore(diag.StoreOptions{Dir: filepath.Join(t.TempDir(), "diag")})
	if err := store.WriteCrash(diag.BuildMeta{Version: "0.3.15", Commit: "abc1234"}, "boom", []byte("stack\n")); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}
	a := newReportTestApp(t, store)

	// 1. Single 'g' / 'G' scroll top/bottom and NEVER invoke ghSubmitFn;
	// single 's' enters confirmation without submitting; 'Esc' cancels; 's' + 'y' submits.
	submitCalls := 0
	var gotTitle, gotBody string
	a.ghSubmitFn = func(_ context.Context, title, body string) (string, error) {
		submitCalls++
		gotTitle = title
		gotBody = body
		return "https://github.com/" + diag.GitHubRepoSlug + "/issues/777", nil
	}
	a.openReportModal(ctx, true)
	r := a.state.Modal.Report
	a.renderNow()

	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'G', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModNone))
	if a.state.Modal.Scroll != 0 {
		t.Fatalf("expected 'g' to scroll to top, got Scroll=%d", a.state.Modal.Scroll)
	}
	if r.Submitting || r.ConfirmAction != "" || submitCalls != 0 {
		t.Fatalf("single 'g'/'G' must never submit or confirm, got submitting=%v confirm=%q calls=%d", r.Submitting, r.ConfirmAction, submitCalls)
	}

	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	if r.ConfirmAction != "submit_gh" || r.Submitting || submitCalls != 0 {
		t.Fatalf("single 's' must prompt confirmation without submitting, got confirm=%q submitting=%v calls=%d", r.ConfirmAction, r.Submitting, submitCalls)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal == nil || r.ConfirmAction != "" || submitCalls != 0 {
		t.Fatalf("Esc during confirm must cancel confirm without closing modal or submitting")
	}

	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	if !r.Submitting {
		t.Fatalf("expected Submitting=true while async gh submit is in flight")
	}
	waitForPostedAction(t, a, func() bool { return !r.Submitting })
	if gotTitle == "" || !strings.Contains(gotBody, "### Crash Trace") {
		t.Fatalf("ghSubmitFn received unexpected args: title=%q body=%q", gotTitle, gotBody)
	}
	if r.CreatedURL != "https://github.com/"+diag.GitHubRepoSlug+"/issues/777" {
		t.Fatalf("CreatedURL = %q", r.CreatedURL)
	}
	if r.HasCrash {
		t.Fatalf("expected HasCrash cleared after successful gh submission")
	}
	if rec, err := store.LoadPendingCrash(); err != nil || rec != nil {
		t.Fatalf("expected last-crash.md removed after gh submission, rec=%+v err=%v", rec, err)
	}

	// 2. Malicious/invalid URL returned by gh is rejected with error toast.
	a.ghSubmitFn = func(_ context.Context, _, _ string) (string, error) {
		return "javascript:alert(1)", nil
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	waitForPostedAction(t, a, func() bool { return !r.Submitting })
	if r.CreatedURL != "" || r.Error == "" {
		t.Fatalf("expected rejected invalid URL error, got CreatedURL=%q Error=%q", r.CreatedURL, r.Error)
	}
	if a.state.Toast == nil || !a.state.Toast.IsError {
		t.Fatalf("expected error toast on invalid URL, got %+v", a.state.Toast)
	}

	// 3. Even if modal is closed mid-submit, completion toast is still delivered.
	doneCh := make(chan struct{})
	a.ghSubmitFn = func(_ context.Context, _, _ string) (string, error) {
		<-doneCh
		return "https://github.com/" + diag.GitHubRepoSlug + "/issues/778", nil
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	a.state.Modal = nil
	close(doneCh)
	waitForPostedAction(t, a, func() bool {
		return a.state.Toast != nil && strings.Contains(a.state.Toast.Message, "/issues/778")
	})
}
