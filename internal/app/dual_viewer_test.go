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

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

// TestDualViewerHerdrAppAndShipNeovimSync verifies that when herdr-app and ship are both attached
// to the same live Neovim terminal at different viewport sizes:
//  1. ship does not poison Neovim with duplicate query replies or conflicting Mode 2048 sizes.
//  2. Blurring ship (EventFocus(false)) and focusing/resizing in herdr-app cleanly resizes both
//     Neovim and ship's PaneVT to herdr-app's authoritative PTY dimensions.
//  3. Refocusing ship (EventFocus(true)) reclaims ship's viewport size and Neovim cleanly redraws
//     its statusline to match ship's pane height.
func TestDualViewerHerdrAppAndShipNeovimSync(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc not on PATH; skipping dual-viewer Neovim test")
	}
	nvimPath, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("nvim not on PATH; skipping dual-viewer Neovim test")
	}

	tmpDir, err := os.MkdirTemp("/tmp", "sh-dual-nv-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("dualnv-%d", time.Now().UnixNano()%100000)
	env := []string{
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
		"HC_SESSION=" + session,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// 1. Simulated herdr-app client opens Neovim at 120x34.
	herdrClient, err := hc.Connect(ctx, hc.ConnectOptions{HCBinary: hcPath, Session: session, ExtraEnv: env})
	if err != nil {
		t.Fatalf("Connect herdr-app: %v", err)
	}
	defer func() {
		_ = herdrClient.Close()
		stopCmd := exec.Command(hcPath, "core", "stop")
		stopCmd.Env = append(os.Environ(), env...)
		_ = stopCmd.Run()
	}()

	sampleFile := filepath.Join(tmpDir, "demo.txt")
	var lines []string
	for i := 1; i <= 50; i++ {
		lines = append(lines, fmt.Sprintf("LINE_%02d_NEOVIM_DUAL_VIEWER_SYNC_TEST", i))
	}
	if err := os.WriteFile(sampleFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	term, err := herdrClient.RunTerminal(ctx, hc.RunParams{
		Argv: []string{nvimPath, "-u", "NONE", "-n", sampleFile},
		Cwd:  tmpDir,
		Size: &hc.InitialSize{Cols: 120, Rows: 34},
	})
	if err != nil {
		t.Fatalf("RunTerminal nvim: %v", err)
	}

	herdrVT := vt.NewPaneVT(120, 34, 200)
	defer herdrVT.Close()
	herdrVT.DrainReplies(func([]byte) {})

	herdrStream, err := herdrClient.Attach(ctx, hc.AttachParams{
		Terminal: term.Address,
		Cols:     120,
		Rows:     34,
		History:  2000,
	})
	if err != nil {
		t.Fatalf("Attach herdr-app: %v", err)
	}
	defer herdrStream.Close()
	_ = herdrStream.Focus(true)

	go func() {
		for ev := range herdrStream.Events() {
			switch ev.Kind {
			case hc.FrameData:
				herdrVT.Write(ev.Data)
				_ = herdrStream.SendCredit(uint32(len(ev.Data)))
			case hc.FrameResize:
				herdrVT.Resize(int(ev.Cols), int(ev.Rows))
			}
		}
	}()

	vtRowText := func(pvt *vt.PaneVT, y int) string {
		w, h := pvt.Size()
		if y < 0 || y >= h {
			return ""
		}
		var sb strings.Builder
		pvt.WithViewportRead(func(v *vt.ViewportView) {
			for x := 0; x < w; x++ {
				if c := v.CellAt(x, y); c != nil && c.Content != "" {
					sb.WriteString(c.Content)
				} else {
					sb.WriteByte(' ')
				}
			}
		})
		return strings.TrimRight(sb.String(), " ")
	}
	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}

	waitFor("herdr-app rendered Neovim statusline at row 32 (120x34)", func() bool {
		return strings.Contains(vtRowText(herdrVT, 32), "demo.txt")
	})

	// 2. Launch ship on a smaller 100x24 screen attached to the same hc session.
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(100, 24)

	shipClient, err := hc.Connect(ctx, hc.ConnectOptions{HCBinary: hcPath, Session: session, ExtraEnv: env})
	if err != nil {
		sim.Fini()
		t.Fatalf("Connect ship: %v", err)
	}
	defer shipClient.Close()

	a := New(sim, shipClient, Options{
		Session:       session,
		ControlSocket: filepath.Join(tmpDir, "run", "ctrl.sock"),
		HCBinary:      hcPath,
		ExtraEnv:      env,
		ConfigPath:    filepath.Join(tmpDir, "config", "ship-herdr", "config.toml"),
		InitialCwd:    tmpDir,
	})
	runCtx, runCancel := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() {
		runDone <- a.Run(runCtx)
	}()
	defer func() {
		runCancel()
		<-runDone
		sim.Fini()
	}()

	var shipPaneW, shipPaneH int
	getShipVT := func() (*vt.PaneVT, int, int) {
		ch := make(chan struct {
			pvt  *vt.PaneVT
			w, h int
		}, 1)
		a.post(func() {
			_, _, p := a.state.FocusedPane()
			if p == nil || p.TerminalAddr != term.Address {
				ch <- struct {
					pvt  *vt.PaneVT
					w, h int
				}{}
				return
			}
			a.runtimesMu.RLock()
			rt := a.runtimes[p.ID]
			var pvt *vt.PaneVT
			var pw, ph int
			if rt != nil && rt.stream != nil {
				pvt = rt.vt
				pw, ph = rt.cols, rt.rows
			}
			a.runtimesMu.RUnlock()
			ch <- struct {
				pvt  *vt.PaneVT
				w, h int
			}{pvt: pvt, w: pw, h: ph}
		})
		res := <-ch
		return res.pvt, res.w, res.h
	}

	// ship starts focused -> attaches and cleanly resizes Neovim to ship's pane height.
	waitFor("ship attached to Neovim and rendered statusline at shipPaneH-2", func() bool {
		pvt, pw, ph := getShipVT()
		if pvt == nil || pw <= 0 || ph <= 0 {
			return false
		}
		shipPaneW, shipPaneH = pw, ph
		vw, vh := pvt.Size()
		return vw == pw && vh == ph && strings.Contains(vtRowText(pvt, ph-2), "demo.txt")
	})
	if shipPaneW == 120 && shipPaneH == 34 {
		t.Fatalf("expected ship pane size to differ from herdr-app 120x34")
	}

	// 3. Blur ship window (user switches to herdr-app) and resize/focus herdr-app back to 120x34.
	_ = sim.PostEvent(tcell.NewEventFocus(false))
	waitFor("ship window blurred", func() bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- !a.windowFocused })
		return <-ch
	})

	herdrVT.Resize(120, 34)
	_ = herdrStream.Focus(true)
	_ = herdrStream.Resize(120, 34)

	waitFor("both herdr-app and ship PaneVT synced cleanly to 120x34 with Neovim statusline at row 32", func() bool {
		gt, err := herdrClient.GetTerminal(ctx, term.Address)
		if err != nil || gt.Cols != 120 || gt.Rows != 34 {
			return false
		}
		pvt, _, _ := getShipVT()
		if pvt == nil {
			return false
		}
		vw, vh := pvt.Size()
		return vw == 120 && vh == 34 &&
			strings.Contains(vtRowText(herdrVT, 32), "demo.txt") &&
			strings.Contains(vtRowText(pvt, 32), "demo.txt")
	})

	// 4. Refocus ship window (EventFocus(true)) -> ship immediately reclaims its viewport size
	// and Neovim redraws cleanly back to shipPaneW x shipPaneH!
	_ = sim.PostEvent(tcell.NewEventFocus(true))
	waitFor("ship refocus reclaimed viewport and Neovim redrew statusline at shipPaneH-2", func() bool {
		gt, err := herdrClient.GetTerminal(ctx, term.Address)
		if err != nil || int(gt.Cols) != shipPaneW || int(gt.Rows) != shipPaneH {
			return false
		}
		pvt, _, _ := getShipVT()
		if pvt == nil {
			return false
		}
		vw, vh := pvt.Size()
		return vw == shipPaneW && vh == shipPaneH &&
			strings.Contains(vtRowText(pvt, shipPaneH-2), "demo.txt")
	})

	_ = herdrClient.KillTerminal(ctx, term.Address)
}
