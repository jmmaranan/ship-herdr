package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestDockRowActionMenusParityAndNoCollisions(t *testing.T) {
	checkMenu := func(name string, m *state.ModalState, want map[string]string, forbid []string) {
		t.Helper()
		items := BuildRowActionItems(m)
		byID := make(map[string]RowActionItem, len(items))
		byShortcut := make(map[string]string, len(items))
		for _, it := range items {
			byID[it.ID] = it
			if it.Shortcut != "" {
				if prev, dup := byShortcut[it.Shortcut]; dup {
					t.Errorf("%s: shortcut %q collides between %q and %q", name, it.Shortcut, prev, it.ID)
				}
				byShortcut[it.Shortcut] = it.ID
			}
		}
		for id, wantShortcut := range want {
			it, ok := byID[id]
			if !ok {
				t.Errorf("%s: missing item %q (got %+v)", name, id, items)
				continue
			}
			if it.Shortcut != wantShortcut {
				t.Errorf("%s: item %q shortcut = %q, want %q", name, id, it.Shortcut, wantShortcut)
			}
		}
		for _, id := range forbid {
			if _, ok := byID[id]; ok {
				t.Errorf("%s: unexpected item %q on mobile/menu", name, id)
			}
		}
	}

	checkMenu("left_desktop",
		&state.ModalState{RowActionKind: "left_drawer", Extra: "mode=tabbed"},
		map[string]string{
			"left:toggle_mode": "m",
			"left:machines":    "M",
			"left:swap":        "b",
			"left:orient":      "o",
			"left:close":       "x",
		},
		nil,
	)
	checkMenu("left_mobile",
		&state.ModalState{RowActionKind: "left_drawer", Extra: "mobile"},
		map[string]string{
			"left:machines": "M",
			"left:close":    "x",
		},
		[]string{"left:toggle_mode", "left:swap", "left:orient", "left:zoom"},
	)
	checkMenu("right_desktop",
		&state.ModalState{RowActionKind: "right_drawer", Extra: "mode=split"},
		map[string]string{
			"right:toggle_mode": "m",
			"right:swap":        "b",
			"right:orient":      "o",
			"right:close":       "x",
		},
		nil,
	)
	checkMenu("right_mobile",
		&state.ModalState{RowActionKind: "right_drawer", Extra: "mobile"},
		map[string]string{
			"right:close": "x",
		},
		[]string{"right:toggle_mode", "right:swap", "right:orient", "right:zoom"},
	)
}

func TestPaneListModalWidgetChipsAndNoRename(t *testing.T) {
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	now := time.Now()

	cases := []struct {
		name   string
		widget state.WidgetKind
		want   []string
	}{
		{"files", state.WidgetFiles, []string{"pane:widget_hidden", "pane:widget_wrap", "pane:widget_refresh"}},
		{"changes", state.WidgetChanges, []string{"pane:widget_hidden", "pane:widget_wrap", "pane:widget_refresh"}},
		{"herd", state.WidgetHerd, []string{"pane:widget_group", "pane:widget_sort", "pane:widget_attn"}},
		{"spaces", state.WidgetSpaces, []string{"pane:widget_worktrees"}},
	}

	for _, tc := range cases {
		for _, size := range [][2]int{{160, 40}, {120, 36}, {96, 36}, {80, 36}, {60, 36}, {44, 24}} {
			st := state.NewAppState()
			st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/repo"}
			_, _, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
			p1.Kind = state.PaneWidget
			p1.Widget = tc.widget
			p1.TerminalAddr = ""
			st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}

			sim := tcell.NewSimulationScreen("UTF-8")
			if err := sim.Init(); err != nil {
				t.Fatalf("sim.Init: %v", err)
			}
			sim.SetSize(size[0], size[1])
			g := Render(sim, st, mapVT{}, cfg, pal, km, now)
			sim.Fini()

			seen := make(map[string]ModalButtonHit, len(g.Modal.Buttons))
			for _, b := range g.Modal.Buttons {
				if b.Rect.Empty() || b.Rect.X < 0 || b.Rect.Y < 0 || b.Rect.X+b.Rect.W > size[0] || b.Rect.Y+b.Rect.H > size[1] {
					t.Errorf("%s %dx%d button %q out of bounds: %+v", tc.name, size[0], size[1], b.ID, b.Rect)
				}
				for prevID, prev := range seen {
					if rectsOverlap(prev.Rect, b.Rect) {
						t.Errorf("%s %dx%d buttons %q and %q overlap", tc.name, size[0], size[1], prevID, b.ID)
					}
				}
				seen[b.ID] = b
			}
			if _, hasRename := seen["pane:rename"]; hasRename {
				t.Errorf("%s %dx%d unexpected pane:rename chip on PaneWidget", tc.name, size[0], size[1])
			}
			for _, id := range tc.want {
				if _, ok := seen[id]; !ok {
					t.Errorf("%s %dx%d missing widget chip %q (got %+v)", tc.name, size[0], size[1], id, g.Modal.Buttons)
				}
			}
		}
	}
}

func TestPaneListModalKeepToggleAndPendingResumeOnlyClearResume(t *testing.T) {
	cfg := config.Default()
	pal := config.PaletteForConfig(cfg)
	km, _ := config.BuildKeymap(cfg.Keys)
	now := time.Now()

	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{
		Address: "t1", State: "live", Cwd: "/srv/repo", Keep: false,
		Labels: map[string]string{"ship.resume_agent": "claude"},
	}
	st.Terminals["t2"] = &hc.Terminal{
		Address: "t2", State: "live", Cwd: "/srv/repo", Keep: true,
	}
	_, _, p1 := st.AddWorkspace("repo", "/srv/repo", "", "t1")
	p1.LastAgent = &state.PersistedAgentSession{AgentKey: "claude", SessionID: "s1"}
	st.SplitPaneWithFocus(0, 0, p1.ID, layout.SplitHorizontal, "t2", false)

	// 1. Healthy live agent with LastAgent + ship.resume_* labels (PendingResume == nil) MUST hide pane:clear_resume.
	//    Keep=false shows +Keep (+Kp on <34) with ChipIdle and no "keep" row meta.
	for _, size := range [][2]int{{120, 34}, {80, 36}, {40, 24}, {30, 24}} {
		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatalf("sim.Init: %v", err)
		}
		sim.SetSize(size[0], size[1])
		st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}
		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		txt := screenText(sim)
		sim.Fini()

		var keepBtn *ModalButtonHit
		hasClear := false
		for i := range g.Modal.Buttons {
			b := &g.Modal.Buttons[i]
			if b.ID == "pane:keep" {
				keepBtn = b
			}
			if b.ID == "pane:clear_resume" {
				hasClear = true
			}
		}
		if hasClear {
			t.Errorf("%dx%d healthy live agent with LastAgent/labels must NOT show pane:clear_resume", size[0], size[1])
		}
		if keepBtn == nil {
			t.Fatalf("%dx%d missing pane:keep chip", size[0], size[1])
		}
		wantKeepLbl := "+Keep"
		if size[0] <= 40 {
			wantKeepLbl = "+Kp"
		}
		if !strings.Contains(txt, wantKeepLbl) {
			t.Errorf("%dx%d expected %q label in ModalPaneList:\n%s", size[0], size[1], wantKeepLbl, txt)
		}
	}

	// 2. Keep=true pane (idx 1) shows -Keep (-Kp on <34) and "keep" row meta.
	for _, size := range [][2]int{{120, 34}, {30, 24}} {
		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			t.Fatalf("sim.Init: %v", err)
		}
		sim.SetSize(size[0], size[1])
		st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 1}
		g := Render(sim, st, mapVT{}, cfg, pal, km, now)
		txt := screenText(sim)
		sim.Fini()

		foundKeep := false
		for _, b := range g.Modal.Buttons {
			if b.ID == "pane:keep" {
				foundKeep = true
			}
		}
		if !foundKeep {
			t.Fatalf("%dx%d missing pane:keep chip on Keep=true pane", size[0], size[1])
		}
		wantKeepLbl := "-Keep"
		if size[0] <= 40 {
			wantKeepLbl = "-Kp"
		}
		if !strings.Contains(txt, wantKeepLbl) {
			t.Errorf("%dx%d expected %q label on Keep=true pane:\n%s", size[0], size[1], wantKeepLbl, txt)
		}
		if size[0] >= 80 && !strings.Contains(txt, "keep") {
			t.Errorf("%dx%d expected 'keep' in row rightMeta for Keep=true pane:\n%s", size[0], size[1], txt)
		}
	}

	// 3. PendingResume != nil shows both pane:resume and pane:clear_resume.
	p1.PendingResume = &state.PendingAgentResume{AgentKey: "claude", AgentName: "Claude"}
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(120, 34)
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 0}
	gRes := Render(sim, st, mapVT{}, cfg, pal, km, now)
	sim.Fini()
	var hasResume, hasClear bool
	for _, b := range gRes.Modal.Buttons {
		if b.ID == "pane:resume" {
			hasResume = true
		}
		if b.ID == "pane:clear_resume" {
			hasClear = true
		}
	}
	if !hasResume || !hasClear {
		t.Fatalf("PendingResume pane must show both pane:resume (%v) and pane:clear_resume (%v)", hasResume, hasClear)
	}

	// 4. Widget pane omits pane:keep.
	pWidget := st.SplitWidgetPaneWithFocus(0, 0, p1.ID, layout.SplitHorizontal, state.WidgetFiles, true)
	sim = tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(120, 34)
	paneIDs := st.CurrentTab().Layout.PaneIDs()
	wIdx := 0
	for i, id := range paneIDs {
		if id == pWidget.ID {
			wIdx = i
		}
	}
	st.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: wIdx}
	gW := Render(sim, st, mapVT{}, cfg, pal, km, now)
	sim.Fini()
	for _, b := range gW.Modal.Buttons {
		if b.ID == "pane:keep" {
			t.Fatalf("widget pane must NOT show pane:keep chip")
		}
	}
}
