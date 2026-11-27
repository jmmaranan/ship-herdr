package config

import (
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestDefaultKeymapAndSaveLoad(t *testing.T) {
	cfg := Default()
	km, diags := BuildKeymap(cfg.Keys)
	if len(diags) != 0 {
		t.Fatalf("unexpected default keybind diagnostics: %v", diags)
	}

	if !km.MatchesPrefix(tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)) {
		t.Fatalf("expected ctrl+b to match default prefix")
	}

	b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if !ok || b.Action != ActionSplitVertical {
		t.Fatalf("expected prefix+v -> SplitVertical, got %+v ok=%v", b, ok)
	}

	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '3', tcell.ModNone))
	if !ok || b.Action != ActionSwitchTab || b.Index != 2 {
		t.Fatalf("expected prefix+3 -> SwitchTab(2), got %+v ok=%v", b, ok)
	}

	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '?', tcell.ModShift))
	if !ok || b.Action != ActionHelp {
		t.Fatalf("expected prefix+? -> Help, got %+v ok=%v", b, ok)
	}

	// Both hjkl and arrow keys map to directional pane focus.
	dirCases := []struct {
		ev   *tcell.EventKey
		want Action
	}{
		{tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone), ActionFocusPaneLeft},
		{tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone), ActionFocusPaneLeft},
		{tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone), ActionFocusPaneDown},
		{tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone), ActionFocusPaneDown},
		{tcell.NewEventKey(tcell.KeyRune, 'k', tcell.ModNone), ActionFocusPaneUp},
		{tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone), ActionFocusPaneUp},
		{tcell.NewEventKey(tcell.KeyRune, 'l', tcell.ModNone), ActionFocusPaneRight},
		{tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModNone), ActionFocusPaneRight},
	}
	for _, tc := range dirCases {
		got, ok := km.MatchPrefix(tc.ev)
		if !ok || got.Action != tc.want {
			t.Errorf("prefix %v: got (%+v, %v), want action %v", tc.ev.Name(), got, ok, tc.want)
		}
	}

	// Verify keep_toggle moved to prefix+ctrl+k and no longer collides with swap_pane_up (prefix+shift+k).
	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyCtrlK, 0, tcell.ModCtrl))
	if !ok || b.Action != ActionKeepToggle {
		t.Fatalf("expected prefix+ctrl+k -> KeepToggle, got %+v ok=%v", b, ok)
	}
	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'K', tcell.ModShift))
	if !ok || b.Action != ActionSwapPaneUp {
		t.Fatalf("expected prefix+shift+k -> SwapPaneUp, got %+v ok=%v", b, ok)
	}

	// Direct prefix shortcuts for sidebar grouping, sorting, and attention filter.
	sbCases := []struct {
		r    rune
		want Action
	}{
		{'G', ActionCycleSidebarGroup},
		{'S', ActionCycleSidebarSort},
		{'F', ActionToggleSidebarAttention},
	}
	for _, tc := range sbCases {
		got, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, tc.r, tcell.ModShift))
		if !ok || got.Action != tc.want {
			t.Errorf("prefix+shift+%c: got (%+v, %v), want action %v", tc.r, got, ok, tc.want)
		}
	}

	// All built-in themes resolve cleanly.
	for _, name := range BuiltinThemes {
		pal := PaletteByName(name)
		if pal.Name != name {
			t.Errorf("theme %q resolved to %q", name, pal.Name)
		}
	}

	// Save & Load round-trip including layout_mode and sidebar grouping, sorting, and attention filter.
	if cfg.LayoutMode != "auto" {
		t.Fatalf("expected default LayoutMode='auto', got %q", cfg.LayoutMode)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg.Theme = "tokyo_night"
	cfg.LayoutMode = "mobile"
	cfg.SidebarWidth = 34
	cfg.SidebarGroupBy = "agent"
	cfg.SidebarSortBy = "updated"
	cfg.SidebarSortDir = "asc"
	cfg.SidebarAttentionOnly = true
	cfg.PanelOrientation = "vertical"
	cfg.PanelSwapped = true
	cfg.SidebarPanelMode = "tabbed"
	cfg.DrawerPanelMode = "tabbed"
	cfg.DrawerWidth = 60
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, _, loadDiags := Load(path)
	if len(loadDiags) != 0 {
		t.Fatalf("Load diagnostics: %v", loadDiags)
	}
	if loaded.Theme != "tokyo_night" || loaded.LayoutMode != "mobile" || loaded.SidebarWidth != 34 ||
		loaded.SidebarGroupBy != "agent" || loaded.SidebarSortBy != "updated" ||
		loaded.SidebarSortDir != "asc" || !loaded.SidebarAttentionOnly || loaded.DrawerWidth != 60 ||
		loaded.PanelOrientation != "vertical" || !loaded.PanelSwapped ||
		loaded.SidebarPanelMode != "tabbed" || loaded.DrawerPanelMode != "tabbed" {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'f', tcell.ModNone)); !ok || b.Action != ActionToggleFiles {
		t.Fatalf("expected prefix+f -> ActionToggleFiles, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone)); !ok || b.Action != ActionToggleChanges {
		t.Fatalf("expected prefix+d -> ActionToggleChanges, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'B', tcell.ModShift)); !ok || b.Action != ActionSwapPanels {
		t.Fatalf("expected prefix+shift+b -> ActionSwapPanels, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'O', tcell.ModShift)); !ok || b.Action != ActionRotatePanels {
		t.Fatalf("expected prefix+shift+o -> ActionRotatePanels, got %+v ok=%v", b, ok)
	}
}

func TestFormatEventComboRoundTripConflictsAndPaletteDefaults(t *testing.T) {
	cfg := Default()
	km, diags := BuildKeymap(cfg.Keys)
	if len(diags) != 0 {
		t.Fatalf("default keymap diagnostics: %v", diags)
	}
	// Command Palette defaults: prefix+ctrl+p and prefix+space.
	for _, ev := range []*tcell.EventKey{
		tcell.NewEventKey(tcell.KeyCtrlP, 0, tcell.ModCtrl),
		tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone),
	} {
		b, ok := km.MatchPrefix(ev)
		if !ok || b.Action != ActionCommandPalette {
			t.Fatalf("expected %v -> ActionCommandPalette, got %+v ok=%v", ev.Name(), b, ok)
		}
	}

	// FormatEventCombo round-trips back through ParseCombo and MatchEvent.
	events := []*tcell.EventKey{
		tcell.NewEventKey(tcell.KeyCtrlK, 0, tcell.ModCtrl),
		tcell.NewEventKey(tcell.KeyRune, 'G', tcell.ModShift),
		tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone),
		tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModNone),
		tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, '-', tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, '+', tcell.ModShift),
		tcell.NewEventKey(tcell.KeyRune, '?', tcell.ModShift),
		tcell.NewEventKey(tcell.KeyRune, '[', tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone),
	}
	for _, ev := range events {
		spec, ok := FormatEventCombo(ev, true)
		if !ok || spec == "" {
			t.Fatalf("FormatEventCombo(%v) failed", ev.Name())
		}
		bindings, err := parseBindingSpec(spec, ActionZoom, false, nil)
		if err != nil || len(bindings) != 1 || !bindings[0].Prefix {
			t.Fatalf("parseBindingSpec(%q) failed: %v %+v", spec, err, bindings)
		}
		if !bindings[0].Combo.MatchEvent(ev) {
			t.Fatalf("round-trip mismatch for %v -> %q -> %+v", ev.Name(), spec, bindings[0].Combo)
		}
	}

	// Conflict detection & non-destructive secondary-alias preservation.
	conflicts := FindKeyConflicts(cfg.Keys, "zoom", "prefix+v")
	if len(conflicts) != 1 || conflicts[0].Field != "split_vertical" {
		t.Fatalf("expected conflict with split_vertical, got %+v", conflicts)
	}
	if self := FindKeyConflicts(cfg.Keys, "split_vertical", "prefix+v"); len(self) != 0 {
		t.Fatalf("self should not conflict, got %+v", self)
	}
	RemoveKeyConflicts(&cfg.Keys, "zoom", "prefix+h")
	leftSpecs := GetActionSpecs(cfg.Keys, "focus_pane_left")
	if len(leftSpecs) != 1 || leftSpecs[0] != "prefix+left" {
		t.Fatalf("expected RemoveKeyConflicts to preserve secondary alias prefix+left, got %v", leftSpecs)
	}
	SetActionSpecs(&cfg.Keys, "focus_pane_left", DefaultActionSpecs("focus_pane_left"))
	if len(GetActionSpecs(cfg.Keys, "focus_pane_left")) != 2 {
		t.Fatalf("expected DefaultActionSpecs to restore both focus_pane_left bindings")
	}
}
