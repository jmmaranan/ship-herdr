package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestRenderSpacesPinnedAndWorktreeClusterNarrowSidebar(t *testing.T) {
	st := state.NewAppState()
	st.SidebarVisible = true
	st.SidebarWidth = 26
	st.SidebarPanelMode = "split"
	wsMain, _, _ := st.AddWorkspace("ship", "/code/ship", "", "t1")
	wsWT, _, _ := st.AddWorkspace("feat-ui", "/code/feat-ui", "", "t2")
	wsOrph1, _, _ := st.AddWorkspace("api-a", "/code/api-a", "", "t3")
	wsOrph2, _, _ := st.AddWorkspace("api-b", "/code/api-b", "", "t4")
	wsRem, _, _ := st.AddWorkspace("prod", "/srv/app", "vps", "t5")

	wsMain.GitCommonDir, wsMain.IsWorktree = "/code/ship/.git", false
	wsWT.GitCommonDir, wsWT.IsWorktree = "/code/ship/.git", true
	wsOrph1.GitCommonDir, wsOrph1.IsWorktree = "/code/api/.git", true
	wsOrph2.GitCommonDir, wsOrph2.IsWorktree = "/code/api/.git", true
	wsRem.Pinned = true

	cfg := config.Default()
	cfg.RowDensity = "compact"
	km, _ := config.BuildKeymap(cfg.Keys)
	pal := config.PaletteForConfig(cfg)
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("screen init: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(100, 30)

	geom := Render(screen, st, mapVT{}, cfg, pal, km, time.Now())
	RenderSidebar(screen, st, geom, cfg, pal)
	screen.Show()

	var sb strings.Builder
	for y := 0; y < 30; y++ {
		for x := 0; x < 28; x++ {
			r, _, _, _ := screen.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			sb.WriteRune(r)
		}
		sb.WriteByte('\n')
	}
	out := sb.String()
	for _, want := range []string{"PINNED (1)", "@vps", "↳", "⎇ api (2)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("narrow 26-col sidebar missing %q:\n%s", want, out)
		}
	}

	// Verify ModalRowActions workspace menu includes Pin Space / Unpin Space toggle.
	itemsUnpinned := BuildRowActionItems(&state.ModalState{Kind: state.ModalRowActions, RowActionKind: "workspace", RowActionPinned: false})
	itemsPinned := BuildRowActionItems(&state.ModalState{Kind: state.ModalRowActions, RowActionKind: "workspace", RowActionPinned: true})
	foundPin, foundUnpin := false, false
	for _, it := range itemsUnpinned {
		if it.ID == "row:ws_pin" && it.Label == "Pin Space" {
			foundPin = true
		}
	}
	for _, it := range itemsPinned {
		if it.ID == "row:ws_pin" && it.Label == "Unpin Space" {
			foundUnpin = true
		}
	}
	if !foundPin || !foundUnpin {
		t.Fatalf("workspace RowActions pin toggle missing: pin=%v unpin=%v", foundPin, foundUnpin)
	}
}
