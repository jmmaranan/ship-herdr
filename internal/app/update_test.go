package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/update"
)

func TestUpdatePopupStatusClickSkipAndRunInTab(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-upd-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")
	cachePath := filepath.Join(tmpDir, "update-check.json")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	sim.SetSize(130, 34)

	a := New(sim, client, Options{
		Version:       "0.1.2",
		Session:       session,
		InitialCwd:    tmpDir,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	a.updateCachePath = cachePath

	var mu sync.Mutex
	var openedURL string
	checkCalls := 0
	a.openURLFn = func(u string) error {
		mu.Lock()
		openedURL = u
		mu.Unlock()
		return nil
	}
	a.updateCheckFn = func(_ context.Context, opts update.CheckOptions) (*update.Result, error) {
		mu.Lock()
		checkCalls++
		mu.Unlock()
		return &update.Result{
			CurrentVersion: "0.1.2",
			LatestVersion:  "0.1.3",
			LatestTag:      "v0.1.3",
			ReleaseURL:     "https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.3",
			HasUpdate:      true,
			Install: update.InstallInfo{
				Method:      update.MethodInstallScript,
				Label:       "Install script (~/.local/bin)",
				ExecPath:    "/home/dev/.local/bin/ship",
				Command:     "echo UPDATE_RAN_OK",
				CanRunInTab: true,
			},
		}, nil
	}

	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(35 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	readState := func(fn func(st *state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.state) })
		return <-ch
	}

	// 1. Startup background check auto-opens the Update Available popup once.
	waitFor("startup update popup auto-opened", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate &&
				st.Update != nil && st.Update.LatestVersion == "0.1.3"
		})
	})

	// 2. Pressing 'o' opens the release notes URL; pressing 'l' dismisses popup while keeping status bar badge clickable.
	sim.InjectKey(tcell.KeyRune, 'o', tcell.ModNone)
	waitFor("release notes URL opened", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.HasSuffix(openedURL, "/releases/tag/v0.1.3")
	})
	sim.InjectKey(tcell.KeyRune, 'l', tcell.ModNone)
	waitFor("popup dismissed while StatusUpdateRect stays visible", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.Modal == nil && !a.geom.StatusUpdateRect.Empty()
		})
		return <-ch
	})

	// 3. Clicking the lower-right status update indicator re-opens the popup.
	posCh := make(chan [2]int, 1)
	a.post(func() {
		posCh <- [2]int{a.geom.StatusUpdateRect.X + 1, a.geom.StatusUpdateRect.Y}
	})
	pos := <-posCh
	ux, uy := pos[0], pos[1]
	if ux <= 0 || uy <= 0 {
		t.Fatalf("unexpected StatusUpdateRect coordinates: (%d, %d)", ux, uy)
	}
	sim.InjectMouse(ux, uy, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(ux, uy, tcell.ButtonNone, tcell.ModNone)
	waitFor("clicking status indicator re-opened ModalUpdate", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate
		})
	})

	// 4. Pressing 'u' runs the upgrade command in a dedicated new tab!
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	var updateAddr string
	waitFor("update tab opened and executed UPDATE_RAN_OK", func() bool {
		if !readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			if ws == nil || len(ws.Tabs) < 2 {
				return false
			}
			tab := ws.Tabs[ws.ActiveTab]
			if tab == nil || tab.Name != "Update v0.1.3" {
				return false
			}
			_, _, p := st.FocusedPane()
			if p == nil || p.TerminalAddr == "" {
				return false
			}
			updateAddr = p.TerminalAddr
			return true
		}) {
			return false
		}
		res, err := client.ReadTerminal(ctx, updateAddr, 12)
		return err == nil && strings.Contains(res.Text, "UPDATE_RAN_OK")
	})

	// 5. Re-open via click and press 's' to skip v0.1.3 -> hides status indicator and persists skip to cache.
	sim.InjectMouse(ux, uy, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(ux, uy, tcell.ButtonNone, tcell.ModNone)
	waitFor("re-opened ModalUpdate before skip", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate
		})
	})
	sim.InjectKey(tcell.KeyRune, 's', tcell.ModNone)
	waitFor("skipped v0.1.3 hides StatusUpdateRect", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.Modal == nil && a.state.Update != nil && a.state.Update.Skipped && a.geom.StatusUpdateRect.Empty()
		})
		return <-ch
	})

	// Detach cleanly.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}
