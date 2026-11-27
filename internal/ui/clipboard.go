package ui

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// CopyToClipboard copies text using a bounded system clipboard helper (so a hung
// wl-copy/xclip process can never block the TUI) and also emits an OSC 52 sequence
// when stdout is a terminal.
func CopyToClipboard(text string) error {
	if text == "" {
		return nil
	}
	// Best-effort OSC 52 for SSH / tmux / modern terminals.
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if len(encoded) <= 100000 {
		if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
			_, _ = fmt.Fprintf(tty, "\x1b]52;c;%s\x07", encoded)
			_ = tty.Close()
		}
	}

	candidates := clipboardCommands()
	var lastErr error
	for _, args := range candidates {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		cmd := exec.CommandContext(ctx, path, args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func clipboardCommands() [][]string {
	switch runtime.GOOS {
	case "darwin":
		return [][]string{{"pbcopy"}}
	case "windows":
		return [][]string{{"clip"}}
	default:
		var cmds [][]string
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			cmds = append(cmds, []string{"wl-copy"})
		}
		cmds = append(cmds,
			[]string{"xclip", "-selection", "clipboard"},
			[]string{"xsel", "--clipboard", "--input"},
		)
		return cmds
	}
}
