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

	// All built-in themes resolve cleanly.
	for _, name := range BuiltinThemes {
		pal := PaletteByName(name)
		if pal.Name != name {
			t.Errorf("theme %q resolved to %q", name, pal.Name)
		}
	}

	// Save & Load round-trip.
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg.Theme = "tokyo_night"
	cfg.SidebarWidth = 34
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, _, loadDiags := Load(path)
	if len(loadDiags) != 0 {
		t.Fatalf("Load diagnostics: %v", loadDiags)
	}
	if loaded.Theme != "tokyo_night" || loaded.SidebarWidth != 34 {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
}
