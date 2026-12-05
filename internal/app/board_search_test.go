package app

import (
	"context"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

func TestAgentBoardLiveSearchFilterAndEscSemantics(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	a := New(sim, nil, Options{ConfigPath: t.TempDir() + "/config.toml"})
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Status:  &hc.Status{State: "blocked", App: "claude", Message: "Approve deploy"},
		Labels:  map[string]string{"ship.name": "deploy-bot"},
	}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Status:  &hc.Status{State: "working", App: "codex", Message: "Running tests"},
		Labels:  map[string]string{"ship.name": "test-runner"},
	}
	a.state.Terminals["t3"] = &hc.Terminal{
		Address: "t3",
		State:   "live",
		Status:  &hc.Status{State: "done", App: "gemini", Message: "Docs updated"},
		Labels:  map[string]string{"ship.name": "docs-helper"},
	}
	a.state.AddWorkspace("backend", "/tmp/backend", "", "t1")
	a.state.AddTab(0, "tests", "t2")
	a.state.AddTab(0, "docs", "t3")

	a.openBoardModal()
	m := a.state.Modal
	if m == nil || m.Kind != state.ModalBoard {
		t.Fatalf("expected ModalBoard open, got %+v", m)
	}
	if m.BoardCol != 0 {
		t.Fatalf("expected initial focus on Needs You (col 0), got %d", m.BoardCol)
	}

	// Render idle board: exposes clickable board:search chip.
	gIdle := ui.Render(sim, a.state, a, a.cfg, a.palette, a.keymap, time.Now())
	hasSearchBtn := false
	for _, b := range gIdle.Modal.Buttons {
		if b.ID == "board:search" {
			hasSearchBtn = true
			break
		}
	}
	if !hasSearchBtn {
		t.Fatalf("expected board:search button in idle Agent Board, got %+v", gIdle.Modal.Buttons)
	}

	ctx := context.Background()
	// Press '/' to activate inline search and type "codex" -> auto-jumps from col 0 to col 1 (Working).
	a.handleBoardModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, '/', tcell.ModNone))
	if !m.BoardSearchActive {
		t.Fatalf("expected BoardSearchActive=true after '/'")
	}
	for _, r := range "codex" {
		a.handleBoardModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	if m.Query != "codex" || m.BoardCol != 1 || m.BoardSelAddr[1] != "t2" {
		t.Fatalf("expected search 'codex' to jump to col 1 (t2), got query=%q col=%d addr=%q", m.Query, m.BoardCol, m.BoardSelAddr[1])
	}

	// Press Enter to exit search editing while keeping filter active.
	a.handleBoardModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if m.BoardSearchActive || m.Query != "codex" {
		t.Fatalf("expected Enter to exit search edit keeping query, active=%v query=%q", m.BoardSearchActive, m.Query)
	}

	// First Esc clears active query without closing Board.
	a.handleBoardModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal == nil || m.Query != "" {
		t.Fatalf("expected first Esc to clear query and keep Board open, modal=%+v", a.state.Modal)
	}

	// Second Esc closes Agent Board.
	a.handleBoardModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected second Esc to close Agent Board, got %+v", a.state.Modal)
	}

	// Pasting while Board search is active routes into Query; pasting while inactive is swallowed (never leaks to terminal).
	a.openBoardModal()
	m = a.state.Modal
	if !a.handlePastedText("ignored-when-inactive") || m.Query != "" {
		t.Fatalf("expected paste while Board search inactive to be swallowed without mutating Query, got %q", m.Query)
	}
	m.BoardSearchActive = true
	if !a.handlePastedText("codex\n") || m.Query != "codex" || m.BoardCol != 1 {
		t.Fatalf("expected paste while Board search active to filter for 'codex' (col 1), got query=%q col=%d", m.Query, m.BoardCol)
	}
	a.state.Modal = nil

	// Verify multi-token filter and zero-match count via FilterBoardColumns directly.
	raw, _ := a.state.BuildBoardColumns(time.Now(), false, false)
	filt, matched, total := state.FilterBoardColumns(raw, "backend docs")
	if total != 3 || matched != 1 || len(filt[2].Entries) != 1 || filt[2].Entries[0].TerminalAddr != "t3" {
		t.Fatalf("FilterBoardColumns('backend docs') = matched=%d total=%d col2=%+v", matched, total, filt[2].Entries)
	}
	_, matchedZero, _ := state.FilterBoardColumns(raw, "nonexistent-xyz")
	if matchedZero != 0 {
		t.Fatalf("expected 0 matches for nonexistent query, got %d", matchedZero)
	}
}
