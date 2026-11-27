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
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, _, loadDiags := Load(path)
	if len(loadDiags) != 0 {
		t.Fatalf("Load diagnostics: %v", loadDiags)
	}
	if loaded.Theme != "tokyo_night" || loaded.LayoutMode != "mobile" || loaded.SidebarWidth != 34 ||
		loaded.SidebarGroupBy != "agent" || loaded.SidebarSortBy != "updated" ||
		loaded.SidebarSortDir != "asc" || !loaded.SidebarAttentionOnly {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
}
