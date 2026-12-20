package app

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/diag"
)

func (a *App) buildMeta() diag.BuildMeta {
	var ver, commit string
	if a != nil {
		ver = strings.TrimSpace(a.opts.Version)
		commit = strings.TrimSpace(a.opts.Commit)
	}
	return diag.BuildMeta{
		Version: ver,
		Commit:  commit,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
	}
}

func (a *App) crashCleanupFn() func() {
	if a == nil {
		return nil
	}
	if a.opts.CrashCleanup != nil {
		return a.opts.CrashCleanup
	}
	if a.screen != nil {
		return a.screen.Fini
	}
	return nil
}

// logDiagError records a genuine unexpected runtime error into the local
// pre-scrubbed error ring buffer (ignoring expected context cancellations).
func (a *App) logDiagError(component, message string, err error) {
	if a == nil || a.diag == nil {
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	_ = a.diag.LogError(a.buildMeta(), component, message, err, nil)
}

// reportRuntimeError displays an error toast and persists the scrubbed failure
// into errors.jsonl (skipping expected context cancellations). Benign UX hints
// should continue to call a.state.SetToast directly so errors.jsonl stays high-signal.
func (a *App) reportRuntimeError(component, userMsg string, err error, duration time.Duration) {
	if a == nil {
		return
	}
	if a.state != nil {
		a.state.SetToast(userMsg, true, duration)
	}
	a.logDiagError(component, userMsg, err)
}

// safeGoFatal launches a critical or lock-holding background goroutine (such as
// pane-stream, core-events, reconnect, or control-socket workers). On panic it
// restores the terminal first via CrashCleanup, writes scrubbed last-crash.md +
// errors.jsonl, prints a crash notice (or fallback scrubbed trace) to stderr,
// and exits cleanly with code 1 so a panicked lock holder can never wedge the TUI
// in raw/alt-screen mode.
func (a *App) safeGoFatal(component string, fn func()) {
	if fn == nil {
		return
	}
	var store *diag.Store
	if a != nil {
		store = a.diag
	}
	diag.SafeGoFatal(store, a.buildMeta(), component, a.crashCleanupFn(), a.crashStderr, a.crashExitFn, fn)
}

// safeGo launches an opt-in non-fatal leaf background goroutine that holds NO
// shared TUI/VT locks (e.g. git-poll, update-check, drawer file/diff reads).
// Any unexpected panic is scrubbed, logged to errors.jsonl, and surfaced via
// a non-fatal toast on the event loop.
func (a *App) safeGo(component string, fn func()) {
	if fn == nil {
		return
	}
	var store *diag.Store
	if a != nil {
		store = a.diag
	}
	diag.SafeGo(store, a.buildMeta(), component, func(summary string) {
		if a == nil {
			return
		}
		msg := fmt.Sprintf("Recovered internal error in %s", component)
		if summary != "" {
			msg += ": " + summary
		}
		a.post(func() {
			a.state.SetToast(msg, true, 6*time.Second)
			a.markDirty()
		})
	}, fn)
}
