package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestPaneListModalStackedMultiRowActions(t *testing.T) {
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	now := time.Now()

	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Cwd:     "/srv/repo",
		Title:   "ship-dev",
		Labels:  map[string]string{"ship.resume_agent": "agy"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Cwd:     "/srv/repo",
		Title:   "ship-reviewer",
	}
	st.QueuedCounts = map[string]int{"t1": 2}
	_, _, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
	p1.PendingResume = &state.PendingAgentResume{AgentKey: "agy", AgentName: "Antigravity"}
	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "agy", SessionID: "s1"}
	st.StackNewPaneWithFocus(0, 0, p1.ID, "t2", false)
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}

	wantAll := []string{
		"pane:focus", "pane:inbox", "pane:resume", "pane:clear_resume",
		"pane:unstack", "pane:stack_prev", "pane:stack_next",
		"pane:split_v", "pane:split_h", "pane:stack_new", "pane:stack_neighbor",
		"pane:zoom", "pane:break", "pane:rename", "pane:close", "close",
	}
	for _, w := range []int{80, 96, 120} {
		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatalf("sim.Init: %v", err)
		}
		sim.SetSize(w, 36)
		g := Render(sim, st, mapVT{}, cfg, pal, km, now)

		seen := make(map[string]ModalButtonHit, len(g.Modal.Buttons))
		for _, b := range g.Modal.Buttons {
			if b.Rect.Empty() || b.Rect.X < 0 || b.Rect.Y < 0 || b.Rect.X+b.Rect.W > w || b.Rect.Y+b.Rect.H > 36 {
				t.Errorf("W=%d button %q out of bounds: %+v", w, b.ID, b.Rect)
			}
			for prevID, prev := range seen {
				if rectsOverlap(prev.Rect, b.Rect) {
					t.Errorf("W=%d buttons %q (%+v) and %q (%+v) overlap", w, prevID, prev.Rect, b.ID, b.Rect)
				}
			}
			seen[b.ID] = b
		}
		for _, id := range wantAll {
			if _, ok := seen[id]; !ok {
				t.Errorf("W=%d missing action chip %q (got buttons=%+v)", w, id, g.Modal.Buttons)
			}
		}

		// Confirm screen text visibly renders "Unstack" and close label inside the modal box.
		var screenBuf strings.Builder
		for y := g.Modal.Box.Y; y < g.Modal.Box.Y+g.Modal.Box.H; y++ {
			for x := g.Modal.Box.X; x < g.Modal.Box.X+g.Modal.Box.W; x++ {
				r, _, _, _ := sim.GetContent(x, y)
				screenBuf.WriteRune(r)
			}
			screenBuf.WriteByte('\n')
		}
		text := screenBuf.String()
		if !strings.Contains(text, "Unstack") {
			t.Errorf("W=%d ModalPaneList missing visible Unstack label:\n%s", w, text)
		}
		if !strings.Contains(text, "Close Pane") && !strings.Contains(text, "Del") {
			t.Errorf("W=%d ModalPaneList missing visible Close/Del label:\n%s", w, text)
		}
	}

	// Narrow/mobile viewport (W=44) must also render clickable pane:unstack and pane:close.
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(44, 24)
	gMob := Render(sim, st, mapVT{}, cfg, pal, km, now)
	mobSeen := make(map[string]bool, len(gMob.Modal.Buttons))
	for _, b := range gMob.Modal.Buttons {
		mobSeen[b.ID] = true
	}
	for _, id := range []string{"pane:unstack", "pane:close", "close"} {
		if !mobSeen[id] {
			t.Errorf("W=44 mobile ModalPaneList missing %q (got buttons=%+v)", id, gMob.Modal.Buttons)
		}
	}
}
