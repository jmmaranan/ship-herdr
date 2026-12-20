package diag

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
)

const maxPanicSummaryBytes = 160

var (
	fatalMu     sync.Mutex
	fatalActive atomic.Bool
	fatalDone   = make(chan struct{})
)

// FatalCrashStarted reports whether a fatal crash recovery (RunWithRecovery,
// RecoverAndRecord, or SafeGoFatal) has already been claimed in this process.
// Callers in main() should block when this returns true after RunWithRecovery
// exits normally (for example because SafeGoFatal's screen.Fini closed tcell's
// event channel) so the crashing goroutine finishes writing last-crash.md,
// prints the stderr notice, and exits with code 1.
func FatalCrashStarted() bool {
	return fatalActive.Load()
}

// ResetFatalCrashState clears the process-wide fatal crash latch. Intended for
// tests that exercise fatal recovery paths with injected non-exiting hooks.
func ResetFatalCrashState() {
	fatalMu.Lock()
	fatalActive.Store(false)
	fatalDone = make(chan struct{})
	fatalMu.Unlock()
}

func claimFatalCrash() (won bool, done <-chan struct{}) {
	fatalMu.Lock()
	defer fatalMu.Unlock()
	if fatalActive.CompareAndSwap(false, true) {
		return true, fatalDone
	}
	return false, fatalDone
}

func finishFatalCrash() {
	fatalMu.Lock()
	select {
	case <-fatalDone:
	default:
		close(fatalDone)
	}
	fatalMu.Unlock()
}

// CrashOutcome describes the result of recovering a fatal panic.
type CrashOutcome struct {
	Recovered bool
	CrashPath string
	WriteErr  error
	PanicText string
	StackText string
}

// FormatCrashNotice writes a concise crash notice to w. When the scrubbed crash
// file was saved, it reports the file path; when persistence failed or no store
// was configured, it falls back to printing the scrubbed panic value and stack
// trace directly so a crash never disappears without a trace.
func FormatCrashNotice(w io.Writer, outcome CrashOutcome) {
	if w == nil || !outcome.Recovered {
		return
	}
	if outcome.WriteErr == nil && outcome.CrashPath != "" {
		_, _ = fmt.Fprintf(w, "ship-herdr crashed cleanly; scrubbed crash log saved to %s — run 'ship report --crash'\n", outcome.CrashPath)
		return
	}
	reason := "diagnostics store disabled"
	if outcome.WriteErr != nil {
		reason = Scrub(outcome.WriteErr.Error())
	}
	_, _ = fmt.Fprintf(w, "ship-herdr crashed cleanly (could not save crash log: %s)\n", reason)
	if outcome.PanicText != "" {
		_, _ = fmt.Fprintf(w, "panic: %s\n", outcome.PanicText)
	}
	if outcome.StackText != "" {
		_, _ = fmt.Fprintf(w, "\n%s\n", strings.TrimRight(outcome.StackText, "\n"))
	}
}

// RecoverAndRecord catches an active panic when invoked directly via defer,
// executes cleanup (e.g. screen.Fini) FIRST inside a nested panic guard so a
// failing teardown never prevents recording or strands raw terminal mode,
// writes a scrubbed last-crash.md + errors.jsonl entry using debug.Stack(),
// and reports whether a panic was recovered.
//
// Callers that need to inspect WriteErr or print a fallback stderr trace should
// use RunWithRecovery.
func RecoverAndRecord(store *Store, meta BuildMeta, cleanup func()) (recovered bool) {
	r := recover()
	if r == nil {
		return false
	}
	won, done := claimFatalCrash()
	if !won {
		<-done
		return false
	}
	defer finishFatalCrash()
	_ = recordRecoveredPanic(store, meta, r, debug.Stack(), cleanup)
	return true
}

// RunWithRecovery executes fn and recovers any panic with cleanup-first ordering
// and scrubbed crash persistence, returning the full CrashOutcome so callers can
// print the saved path or fall back to printing the scrubbed trace on error.
// If another fatal crash (e.g. SafeGoFatal) has already claimed the fatal latch,
// a secondary panic here waits instead of overwriting last-crash.md with a symptom.
func RunWithRecovery(store *Store, meta BuildMeta, cleanup func(), fn func() error) (err error, outcome CrashOutcome) {
	if fn == nil {
		return nil, CrashOutcome{}
	}
	defer func() {
		if r := recover(); r != nil {
			won, done := claimFatalCrash()
			if !won {
				<-done
				err = nil
				outcome = CrashOutcome{}
				return
			}
			defer finishFatalCrash()
			outcome = recordRecoveredPanic(store, meta, r, debug.Stack(), cleanup)
			err = nil
		}
	}()
	return fn(), CrashOutcome{}
}

// SafeGoFatal launches fn in a background goroutine whose panic cannot safely be
// ignored (e.g. workers that hold shared mutexes like PaneVT.mu or own critical
// event/reconnect loops). On panic, it claims the fatal-crash latch BEFORE
// restoring the terminal via cleanup, writes scrubbed last-crash.md + errors.jsonl,
// prints a notice (or scrubbed trace on write failure) to stderr, and terminates
// the process via exitFn(1).
func SafeGoFatal(store *Store, meta BuildMeta, component string, cleanup func(), stderr io.Writer, exitFn func(int), fn func()) {
	if fn == nil {
		return
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if exitFn == nil {
		exitFn = os.Exit
	}
	go func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			won, done := claimFatalCrash()
			if !won {
				<-done
				return
			}
			panicVal := r
			if comp := strings.TrimSpace(component); comp != "" {
				panicVal = fmt.Sprintf("[%s] %v", comp, r)
			}
			outcome := recordRecoveredPanic(store, meta, panicVal, debug.Stack(), cleanup)
			FormatCrashNotice(stderr, outcome)
			finishFatalCrash()
			exitFn(1)
		}()
		fn()
	}()
}

// SafeGo launches an opt-in non-fatal leaf background goroutine (must hold NO
// shared TUI/VT locks when running) wrapped with panic recovery. Any unexpected
// panic is scrubbed, logged to errors.jsonl with debug.Stack(), and surfaced via
// onPanic(summary) without terminating the TUI process.
func SafeGo(store *Store, meta BuildMeta, component string, onPanic func(summary string), fn func()) {
	if fn == nil {
		return
	}
	go func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			stack := debug.Stack()
			summary := Scrub(fmt.Sprint(r))
			if len(summary) > maxPanicSummaryBytes {
				summary = truncateUTF8(summary, maxPanicSummaryBytes) + "..."
			}
			if store != nil {
				_ = store.LogError(meta, component, "recovered goroutine panic", fmt.Errorf("panic: %s", fmt.Sprint(r)), stack)
			}
			if onPanic != nil {
				runCleanupSafely(func() {
					onPanic(summary)
				})
			}
		}()
		fn()
	}()
}

func recordRecoveredPanic(store *Store, meta BuildMeta, panicVal any, stack []byte, cleanup func()) CrashOutcome {
	// Always restore terminal / run teardown FIRST inside a nested recover guard.
	runCleanupSafely(cleanup)

	outcome := CrashOutcome{
		Recovered: true,
		PanicText: Scrub(fmt.Sprint(panicVal)),
		StackText: Scrub(string(stack)),
	}
	if store == nil {
		outcome.WriteErr = errors.New("diagnostics store unavailable")
		return outcome
	}
	if err := store.WriteCrash(meta, panicVal, stack); err != nil {
		outcome.WriteErr = err
		return outcome
	}
	outcome.CrashPath = store.CrashPath()
	return outcome
}

func runCleanupSafely(fn func()) {
	if fn == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	fn()
}
