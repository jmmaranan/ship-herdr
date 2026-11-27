package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/state"
	"github.com/herdrdev/ship-herdr/internal/vt"
)

type mapVT map[layout.PaneID]*vt.PaneVT

func (m mapVT) PaneVT(id layout.PaneID) *vt.PaneVT { return m[id] }

func screenText(s tcell.SimulationScreen) string {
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

func TestRenderFullFrameAndModals(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 36)

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteByName("catppuccin")

	st := state.NewAppState()
	st.CoreConnected = true
	st.CoreVersion = "0.1.22"
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "working"}}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/api", Status: &hc.Status{State: "blocked"}}
	_, _, p1 := st.AddWorkspace("api", "/srv/api", "", "t1")
	p2 := st.SplitFocusedPane(layout.SplitVertical, "t2")

	vt1 := vt.NewPaneVT(40, 30, 100)
	defer vt1.Close()
	vt1.Write([]byte("\x1b[32mLEFT PANE READY\x1b[0m\r\n"))
	vt2 := vt.NewPaneVT(40, 30, 100)
	defer vt2.Close()
	vt2.Write([]byte("RIGHT PANE BLOCKED\r\n"))

	vts := mapVT{p1.ID: vt1, p2.ID: vt2}
	geom := Render(sim, st, vts, cfg, pal, km, time.Now())

	if len(geom.Panes) != 2 || len(geom.SplitBorders) != 1 {
		t.Fatalf("expected 2 panes and 1 split border, got %d / %d", len(geom.Panes), len(geom.SplitBorders))
	}
	txt := screenText(sim)
	for _, want := range []string{"WORKSPACES", "AGENTS", "LEFT PANE READY", "RIGHT PANE BLOCKED", "hc 0.1.22"} {
		if !strings.Contains(txt, want) {
			t.Errorf("rendered screen missing %q", want)
		}
	}

	// Render Navigator modal and verify overlay text.
	st.Modal = &state.ModalState{Kind: state.ModalNavigator, Query: "api"}
	Render(sim, st, vts, cfg, pal, km, time.Now())
	if !strings.Contains(screenText(sim), "Session Navigator") {
		t.Errorf("expected Session Navigator modal on screen")
	}
}
