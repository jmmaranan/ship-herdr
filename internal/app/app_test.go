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

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/state"
)

func simText(s tcell.SimulationScreen) string {
	cells, w, h := s.GetContents()
	var sb strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := cells[y*w+x].Runes
			if len(r) == 0 {
				sb.WriteByte(' ')
			} else {
				sb.WriteRune(r[0])
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func TestAppEndToEndWithLiveHerdrCore(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping end-to-end test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-app-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("sa%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	a := New(sim, client, Options{
		Session:    session,
		HCBinary:   hcPath,
		ConfigPath: filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd: tmpDir,
	})

	runErr := make(chan error, 1)
	go func() {
		runErr <- a.Run(ctx)
	}()

	readScreen := func() string {
		ch := make(chan string, 1)
		a.post(func() {
			ch <- simText(sim)
		})
		select {
		case s := <-ch:
			return s
		case <-time.After(2 * time.Second):
			return ""
		}
	}

	readState := func(fn func(*state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- fn(a.State())
		})
		select {
		case v := <-ch:
			return v
		case <-time.After(2 * time.Second):
			return false
		}
	}

	// Wait for initial workspace and rendered frame.
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; screen:\n%s", desc, readScreen())
	}

	waitFor("initial workspace rendered", func() bool {
		return strings.Contains(readScreen(), "WORKSPACES")
	})

	// Split vertically via prefix+v.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModNone)

	waitFor("2 panes after split", func() bool {
		return readState(func(st *state.AppState) bool {
			tab := st.CurrentTab()
			return tab != nil && tab.Layout.PaneCount() == 2
		})
	})

	// Enter Copy Mode via prefix+[ and exit via Esc.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '[', tcell.ModNone)
	waitFor("copy mode active", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeCopy
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("normal mode after copy mode", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Mode == state.ModeNormal
		})
	})

	// Open Help modal via prefix+? then close with Esc.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, '?', tcell.ModShift)
	waitFor("help modal rendered", func() bool {
		return strings.Contains(readScreen(), "Keybindings")
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)

	// Detach cleanly via prefix+q.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}

	// Verify terminals stayed alive in herdr-core after detaching!
	listRes, err := client.ListTerminals(ctx, hc.ListParams{})
	if err != nil {
		t.Fatalf("ListTerminals after detach: %v", err)
	}
	if len(listRes.Terminals) < 2 {
		t.Fatalf("expected >= 2 live terminals kept alive after detach, got %d", len(listRes.Terminals))
	}
}
