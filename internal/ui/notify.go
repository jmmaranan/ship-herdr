package ui

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
)

var ttyWriteMu sync.Mutex

func writeTTYSequence(seq []byte) bool {
	if len(seq) == 0 {
		return false
	}
	ttyWriteMu.Lock()
	defer ttyWriteMu.Unlock()
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_, werr := tty.Write(seq)
	_ = tty.Close()
	return werr == nil
}

// FlushScreenWithGraphics atomically flushes pending host-bound Kitty graphics APC G
// uploads/deletes (preGfxBytes), tcell's cell diff (screen.Show), and direct host
// placements (postGfxBytes, wrapped in DECSC/DECRC) inside a single Mode 2026
// synchronized update under ttyWriteMu so background OSC writes never interleave.
func FlushScreenWithGraphics(screen tcell.Screen, preGfxBytes, postGfxBytes []byte, testSink io.Writer) {
	if screen == nil {
		return
	}
	if len(preGfxBytes) == 0 && len(postGfxBytes) == 0 {
		screen.Show()
		return
	}
	ttyWriteMu.Lock()
	defer ttyWriteMu.Unlock()

	var w io.Writer
	if testSink != nil {
		w = testSink
	} else if tty, ok := screen.Tty(); ok && tty != nil {
		w = tty
	}
	if w != nil {
		_, _ = w.Write([]byte("\x1b[?2026h"))
		if len(preGfxBytes) > 0 {
			_, _ = w.Write(preGfxBytes)
		}
	}
	screen.Show()
	if w != nil {
		if len(postGfxBytes) > 0 {
			_, _ = w.Write([]byte("\x1b7"))
			_, _ = w.Write(postGfxBytes)
			_, _ = w.Write([]byte("\x1b8"))
		}
		_, _ = w.Write([]byte("\x1b[?2026l"))
	}
}

// WriteHostGraphicsDirect writes host-bound Kitty graphics cleanup sequences directly
// to screen.Tty() (or testSink) under ttyWriteMu (used during App.shutdown before Fini).
func WriteHostGraphicsDirect(screen tcell.Screen, gfxBytes []byte, testSink io.Writer) {
	if len(gfxBytes) == 0 {
		return
	}
	ttyWriteMu.Lock()
	defer ttyWriteMu.Unlock()

	var w io.Writer
	if testSink != nil {
		w = testSink
	} else if screen != nil {
		if tty, ok := screen.Tty(); ok && tty != nil {
			w = tty
		}
	}
	if w != nil {
		_, _ = w.Write(gfxBytes)
	}
}

// NotifyBackend identifies the host terminal notification escape sequence dialect.
type NotifyBackend int

const (
	NotifyBackendNone NotifyBackend = iota
	NotifyBackendGhostty
	NotifyBackendITerm2
	NotifyBackendWezTerm
	NotifyBackendKitty
)

// DetectNotifyBackend detects whether the outer terminal supports OSC 9 or OSC 99 notifications.
func DetectNotifyBackend() NotifyBackend {
	return DetectNotifyBackendEnv(os.Getenv("TERM_PROGRAM"), os.Getenv("TERM"), os.Getenv("KITTY_WINDOW_ID"))
}

// DetectNotifyBackendEnv detects the terminal notification dialect from explicit env strings.
func DetectNotifyBackendEnv(termProgram, term, kittyWindowID string) NotifyBackend {
	switch termProgram {
	case "ghostty":
		return NotifyBackendGhostty
	case "iTerm.app":
		return NotifyBackendITerm2
	case "WezTerm":
		return NotifyBackendWezTerm
	}
	if kittyWindowID != "" {
		return NotifyBackendKitty
	}
	switch {
	case term == "xterm-ghostty":
		return NotifyBackendGhostty
	case term == "xterm-kitty":
		return NotifyBackendKitty
	case strings.Contains(term, "wezterm"):
		return NotifyBackendWezTerm
	}
	return NotifyBackendNone
}

// SanitizeNotifyText strips ESC, BEL, ST, and newlines so untrusted agent text cannot inject sequences.
func SanitizeNotifyText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 0x1b, 0x07, 0x9c:
			continue
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// BuildOSC9Notification formats a Ghostty / iTerm2 / WezTerm OSC 9 alert sequence.
func BuildOSC9Notification(title, body string) []byte {
	t := SanitizeNotifyText(title)
	b := SanitizeNotifyText(body)
	msg := t
	if b != "" {
		msg = t + ": " + b
	}
	return []byte("\x1b]9;" + msg + "\x1b\\")
}

// BuildOSC99Notification formats a Kitty OSC 99 structured title + body notification sequence.
func BuildOSC99Notification(title, body string) []byte {
	t := SanitizeNotifyText(title)
	b := SanitizeNotifyText(body)
	if b != "" {
		return []byte("\x1b]99;i=1:d=0;" + t + "\x1b\\\x1b]99;i=1:p=body;" + b + "\x1b\\")
	}
	return []byte("\x1b]99;;" + t + "\x1b\\")
}

// WrapTmuxPassthrough wraps an escape sequence for delivery through tmux (`allow-passthrough`).
func WrapTmuxPassthrough(seq []byte) []byte {
	out := make([]byte, 0, len(seq)+16)
	out = append(out, "\x1bPtmux;"...)
	for _, b := range seq {
		if b == 0x1b {
			out = append(out, 0x1b)
		}
		out = append(out, b)
	}
	out = append(out, '\x1b', '\\')
	return out
}

// BuildTerminalNotification returns the escape sequence for backend (wrapping for tmux if insideTmux).
func BuildTerminalNotification(backend NotifyBackend, title, body string, insideTmux bool) []byte {
	var seq []byte
	switch backend {
	case NotifyBackendGhostty, NotifyBackendITerm2, NotifyBackendWezTerm:
		seq = BuildOSC9Notification(title, body)
	case NotifyBackendKitty:
		seq = BuildOSC99Notification(title, body)
	default:
		return nil
	}
	if insideTmux {
		return WrapTmuxPassthrough(seq)
	}
	return seq
}

// SendHostAlert delivers a host terminal / OS desktop notification and optional audible bell.
// Safe to call from a background goroutine; never blocks the UI loop.
func SendHostAlert(mode string, bell bool, screen tcell.Screen, title, body string) {
	if bell && screen != nil {
		_ = screen.Beep()
	}
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "auto"
	}
	if m == "off" {
		return
	}

	writeOSC := func() bool {
		if _, isSim := screen.(tcell.SimulationScreen); isSim {
			return false
		}
		backend := DetectNotifyBackend()
		if backend == NotifyBackendNone {
			return false
		}
		seq := BuildTerminalNotification(backend, title, body, os.Getenv("TMUX") != "")
		return writeTTYSequence(seq)
	}

	writeDesktop := func() {
		t := SanitizeNotifyText(title)
		b := SanitizeNotifyText(body)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if runtime.GOOS == "darwin" {
			if osa, err := exec.LookPath("osascript"); err == nil {
				// #nosec G204 -- invokes system osascript with static script and argv-passed notification text
				_ = exec.CommandContext(ctx, osa,
					"-e", "on run argv",
					"-e", "display notification (item 1 of argv) with title (item 2 of argv)",
					"-e", "end run",
					"--", b, t,
				).Run()
			}
			return
		}
		if ns, err := exec.LookPath("notify-send"); err == nil {
			args := []string{"-a", "ship-herdr", "--", t}
			if b != "" {
				args = append(args, b)
			}
			// #nosec G204 -- invokes system notify-send resolved via exec.LookPath with -- option terminator
			_ = exec.CommandContext(ctx, ns, args...).Run()
		}
	}

	switch m {
	case "osc":
		writeOSC()
	case "desktop":
		writeDesktop()
	default: // "auto"
		if !writeOSC() {
			writeDesktop()
		}
	}
}
