//go:build unix

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenerBackgroundChildSurvivesLateStderrWrite(t *testing.T) {
	// gh#52 r81 M1 regression: an opener that spawns a background GUI child inheriting stderr
	// and exits 0 must NOT cause the background child to die from SIGPIPE when it writes
	// warnings to stderr after the opener exits and after openerStderrGrace has elapsed.
	origGrace := openerStderrGrace
	openerStderrGrace = 30 * time.Millisecond
	t.Cleanup(func() { openerStderrGrace = origGrace })

	flagFile := filepath.Join(t.TempDir(), "survived.flag")
	// #nosec G204 -- constant sh script writing only to t.TempDir() flag file
	cmd := exec.Command("/bin/sh", "-c", `( sleep 0.2; echo "Gtk-WARNING: harmless" >&2; echo survived > "$1" ) & exit 0`, "_", flagFile)

	var failed atomic.Bool
	if err := startOpenerCommand(cmd, func(string) { failed.Store(true) }); err != nil {
		t.Fatalf("startOpenerCommand: %v", err)
	}

	waitForFile(t, flagFile, 3*time.Second)
	raw, err := os.ReadFile(flagFile)
	if err != nil {
		t.Fatalf("read flag file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "survived" {
		t.Fatalf("unexpected flag contents %q, want survived", string(raw))
	}
	if failed.Load() {
		t.Fatal("expected exit-0 opener with background child not to invoke onFail")
	}
}
