package config

import (
	"os"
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
	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyCtrlN, 0, tcell.ModCtrl))
	if !ok || b.Action != ActionRenameAgent {
		t.Fatalf("expected prefix+ctrl+n -> RenameAgent, got %+v ok=%v", b, ok)
	}
	b, ok = km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone))
	if !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected prefix+i -> OpenBoard, got %+v ok=%v", b, ok)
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

	// All built-in themes and focus colors (including per-theme tokens, presets, and custom hex) resolve cleanly.
	for _, name := range BuiltinThemes {
		pal := PaletteByName(name)
		if pal.Name != name {
			t.Errorf("theme %q resolved to %q", name, pal.Name)
		}
		if pal.Focus == tcell.ColorDefault || pal.FocusFg == tcell.ColorDefault {
			t.Errorf("theme %q resolved with unset Focus/FocusFg color", name)
		}
		if pal.Focus == pal.Accent {
			t.Errorf("theme %q default Focus should be distinct from Accent", name)
		}
		for _, fc := range BuiltinFocusColors {
			p := PaletteFor(name, fc)
			if p.Focus == tcell.ColorDefault || p.FocusFg == tcell.ColorDefault {
				t.Errorf("PaletteFor(%q, %q) resolved with unset Focus color", name, fc)
			}
			if fc == "theme" && p.Focus != pal.Focus {
				t.Errorf("PaletteFor(%q, theme) expected theme Focus %v, got %v", name, pal.Focus, p.Focus)
			}
			if fc == "accent" && p.Focus != p.Accent {
				t.Errorf("PaletteFor(%q, accent) expected Focus == Accent", name)
			}
			if fc == "peach" && p.Focus != p.Peach {
				t.Errorf("PaletteFor(%q, peach) expected Focus == Peach", name)
			}
		}
	}
	if PaletteByName("catppuccin").Focus == PaletteByName("nord").Focus {
		t.Fatalf("expected distinct per-theme default Focus colors for catppuccin and nord")
	}
	if PaletteFor("catppuccin", "coral").Focus == PaletteFor("catppuccin_latte", "coral").Focus {
		t.Fatalf("expected dark and light themes to use distinct coral focus shades")
	}
	// Pastel focus presets on dark themes have soft high luminance (>= 150) with dark FocusFg,
	// while light-theme muted shades automatically pair with crisp light FocusFg.
	for _, fc := range []string{"coral", "amber", "ember", "rose", "lavender", "sage", "sky"} {
		darkPal := PaletteFor("catppuccin", fc)
		lightPal := PaletteFor("catppuccin_latte", fc)
		if darkPal.Focus == lightPal.Focus {
			t.Errorf("preset %q should differ between dark and light themes", fc)
		}
		if darkPal.FocusFg == lightPal.FocusFg {
			t.Errorf("preset %q expected dark ink on dark pastel and crisp white on light muted shade", fc)
		}
	}
	// Custom hex parsing (#RRGGBB and #RGB) + auto-contrast FocusFg + per-theme [theme_focus] map.
	hexPal := PaletteFor("catppuccin", "#F53")
	if hexPal.Focus != rgb(0xff, 0x55, 0x33) {
		t.Fatalf("expected #F53 -> #ff5533, got %v", hexPal.Focus)
	}
	darkHex := PaletteFor("catppuccin", "#1a0a05")
	lightHex := PaletteFor("catppuccin", "#ffe088")
	if darkHex.FocusFg == lightHex.FocusFg {
		t.Fatalf("expected auto-contrast FocusFg to differ for dark vs bright custom hex")
	}
	tfCfg := Default()
	tfCfg.Theme = "nord"
	tfCfg.FocusColor = "theme"
	tfCfg.ThemeFocus = map[string]string{"nord": "#ff7744"}
	if got := PaletteForConfig(tfCfg).Focus; got != rgb(0xff, 0x77, 0x44) {
		t.Fatalf("expected [theme_focus] override for nord, got %v", got)
	}
	tfCfg.FocusColor = "#112233"
	if got := PaletteForConfig(tfCfg).Focus; got != rgb(0x11, 0x22, 0x33) {
		t.Fatalf("expected explicit focus_color hex to override [theme_focus], got %v", got)
	}

	// Save & Load round-trip including layout_mode, focus_color, theme_focus, and sidebar settings.
	if cfg.LayoutMode != "auto" || cfg.FocusColor != "theme" {
		t.Fatalf("expected default LayoutMode='auto' and FocusColor='theme', got %q %q", cfg.LayoutMode, cfg.FocusColor)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg.Theme = "tokyo_night"
	cfg.FocusColor = "#ff5533"
	cfg.ThemeFocus = map[string]string{"nord": "#e07456"}
	cfg.LayoutMode = "mobile"
	cfg.SidebarWidth = 34
	cfg.RowDensity = "comfortable"
	cfg.SidebarGroupBy = "agent"
	cfg.SidebarSortBy = "updated"
	cfg.SidebarSortDir = "asc"
	cfg.SidebarAttentionOnly = true
	cfg.SidebarPeek = false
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
	if loaded.Theme != "tokyo_night" || loaded.FocusColor != "#ff5533" || loaded.ThemeFocus["nord"] != "#e07456" ||
		loaded.RowDensity != "comfortable" || loaded.ListRowStep() != 2 ||
		loaded.LayoutMode != "mobile" || loaded.SidebarWidth != 34 ||
		loaded.SidebarGroupBy != "agent" || loaded.SidebarSortBy != "updated" ||
		loaded.SidebarSortDir != "asc" || !loaded.SidebarAttentionOnly || loaded.SidebarPeek || loaded.DrawerWidth != 60 ||
		loaded.PanelOrientation != "vertical" || !loaded.PanelSwapped ||
		loaded.SidebarPanelMode != "tabbed" || loaded.DrawerPanelMode != "tabbed" {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'w', tcell.ModNone)); !ok || b.Action != ActionWorkspacePicker {
		t.Fatalf("expected prefix+w -> ActionWorkspacePicker, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone)); !ok || b.Action != ActionFocusHerd {
		t.Fatalf("expected prefix+a -> ActionFocusHerd, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'A', tcell.ModShift)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected prefix+shift+a -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'b', tcell.ModNone)); !ok || b.Action != ActionToggleBroadcast {
		t.Fatalf("expected prefix+b -> ActionToggleBroadcast, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone)); !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected prefix+i -> ActionOpenBoard, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'Z', tcell.ModShift)); !ok || b.Action != ActionZenMode {
		t.Fatalf("expected prefix+shift+z -> ActionZenMode, got %+v ok=%v", b, ok)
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
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '/', tcell.ModNone)); !ok || b.Action != ActionSearchScrollback {
		t.Fatalf("expected prefix+/ -> ActionSearchScrollback, got %+v ok=%v", b, ok)
	}
}

func TestFormatEventComboRoundTripConflictsAndPaletteDefaults(t *testing.T) {
	cfg := Default()
	km, diags := BuildKeymap(cfg.Keys)
	if len(diags) != 0 {
		t.Fatalf("default keymap diagnostics: %v", diags)
	}
	// Command Palette defaults to prefix+ctrl+p; Ship quick menu defaults to prefix+space.
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)); !ok || b.Action != ActionCommandPalette {
		t.Fatalf("expected CtrlP -> ActionCommandPalette, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionShipMenu {
		t.Fatalf("expected Space -> ActionShipMenu, got %+v ok=%v", b, ok)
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

func TestLegacyOpenNotificationsMigratesToOpenBoard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	raw := "[keys]\nopen_notifications = [\"prefix+shift+u\"]\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, km, diags := Load(path)
	if len(diags) != 0 {
		t.Fatalf("unexpected load diags: %v", diags)
	}
	if len(cfg.Keys.OpenNotifications) != 0 {
		t.Fatalf("expected deprecated OpenNotifications cleared after migration, got %v", cfg.Keys.OpenNotifications)
	}
	b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'U', tcell.ModShift))
	if !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected migrated prefix+shift+u -> ActionOpenBoard, got %+v ok=%v", b, ok)
	}

	// When both open_notifications and open_board are defined (e.g. dev build config),
	// merge deduped specs so neither prefix+i nor prefix+shift+i is lost.
	bothPath := filepath.Join(dir, "both.toml")
	bothRaw := "[keys]\nopen_notifications = [\"prefix+i\"]\nopen_board = [\"prefix+shift+i\"]\n"
	if err := os.WriteFile(bothPath, []byte(bothRaw), 0o600); err != nil {
		t.Fatalf("write both config: %v", err)
	}
	cfg2, km2, diags2 := Load(bothPath)
	if len(diags2) != 0 || len(cfg2.Keys.OpenNotifications) != 0 {
		t.Fatalf("unexpected both-keys load result: diags=%v open_notif=%v", diags2, cfg2.Keys.OpenNotifications)
	}
	if b, ok := km2.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone)); !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected merged prefix+i -> ActionOpenBoard, got %+v ok=%v", b, ok)
	}
	if b, ok := km2.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'I', tcell.ModShift)); !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected merged prefix+shift+i -> ActionOpenBoard, got %+v ok=%v", b, ok)
	}
}

func TestM1CToggleAliasesAndPaneMenuConflictSafety(t *testing.T) {
	dir := t.TempDir()

	// 1. Legacy 0.3.x workspace_picker + focus_herd + open_board migrate cleanly onto toggle_* with zero conflicts.
	legacyPath := filepath.Join(dir, "legacy.toml")
	legacyRaw := "[keys]\nworkspace_picker = [\"prefix+alt+w\"]\nfocus_herd = [\"prefix+alt+a\"]\nopen_board = [\"prefix+alt+b\"]\n"
	if err := os.WriteFile(legacyPath, []byte(legacyRaw), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	cfg, km, diags := Load(legacyPath)
	if len(diags) != 0 {
		t.Fatalf("unexpected legacy load diags: %v", diags)
	}
	if len(cfg.Keys.WorkspacePicker) != 0 || len(cfg.Keys.FocusHerd) != 0 || len(cfg.Keys.OpenBoard) != 0 {
		t.Fatalf("expected legacy alias slices cleared after migration: wp=%v fh=%v ob=%v",
			cfg.Keys.WorkspacePicker, cfg.Keys.FocusHerd, cfg.Keys.OpenBoard)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'w', tcell.ModAlt)); !ok || b.Action != ActionWorkspacePicker {
		t.Fatalf("expected migrated prefix+alt+w -> ActionWorkspacePicker, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModAlt)); !ok || b.Action != ActionFocusHerd {
		t.Fatalf("expected migrated prefix+alt+a -> ActionFocusHerd, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'b', tcell.ModAlt)); !ok || b.Action != ActionOpenBoard {
		t.Fatalf("expected migrated prefix+alt+b -> ActionOpenBoard, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '.', tcell.ModNone)); !ok || b.Action != ActionPaneMenu {
		t.Fatalf("expected default prefix+. -> ActionPaneMenu, got %+v ok=%v", b, ok)
	}

	// 2. Canonical toggle_* keys override defaults cleanly without conflicts.
	canonPath := filepath.Join(dir, "canon.toml")
	canonRaw := "[keys]\ntoggle_spaces = [\"prefix+alt+1\"]\ntoggle_herd = [\"prefix+alt+2\"]\ntoggle_board = [\"prefix+alt+3\"]\n"
	if err := os.WriteFile(canonPath, []byte(canonRaw), 0o600); err != nil {
		t.Fatalf("write canon config: %v", err)
	}
	_, kmCanon, diagsCanon := Load(canonPath)
	if len(diagsCanon) != 0 {
		t.Fatalf("unexpected canon load diags: %v", diagsCanon)
	}
	if _, ok := kmCanon.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'w', tcell.ModNone)); ok {
		t.Fatalf("expected default prefix+w replaced when toggle_spaces explicitly configured")
	}
	if b, ok := kmCanon.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '1', tcell.ModAlt)); !ok || b.Action != ActionWorkspacePicker {
		t.Fatalf("expected prefix+alt+1 -> ActionWorkspacePicker, got %+v ok=%v", b, ok)
	}

	// 3. Explicit user binding of prefix+. suppresses default pane_menu without conflict.
	conflictPath := filepath.Join(dir, "conflict.toml")
	conflictRaw := "[keys]\nnext_tab = [\"prefix+.\"]\n"
	if err := os.WriteFile(conflictPath, []byte(conflictRaw), 0o600); err != nil {
		t.Fatalf("write conflict config: %v", err)
	}
	cfgConf, kmConf, diagsConf := Load(conflictPath)
	if len(diagsConf) != 0 || len(cfgConf.Keys.PaneMenu) != 0 {
		t.Fatalf("expected default pane_menu dropped on conflict: diags=%v pane_menu=%v", diagsConf, cfgConf.Keys.PaneMenu)
	}
	if b, ok := kmConf.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '.', tcell.ModNone)); !ok || b.Action != ActionNextTab {
		t.Fatalf("expected user binding prefix+. -> ActionNextTab preserved, got %+v ok=%v", b, ok)
	}

	// 4. M1: explicit 0.3.x unbinds (`= []`) suppress toggle_* defaults and survive Load -> Save -> Load.
	unbindPath := filepath.Join(dir, "unbind.toml")
	unbindRaw := "[keys]\nworkspace_picker = []\nfocus_herd = []\nopen_board = []\n"
	if err := os.WriteFile(unbindPath, []byte(unbindRaw), 0o600); err != nil {
		t.Fatalf("write unbind config: %v", err)
	}
	cfgUnbind, kmUnbind, diagsUnbind := Load(unbindPath)
	if len(diagsUnbind) != 0 {
		t.Fatalf("unexpected unbind load diags: %v", diagsUnbind)
	}
	for _, r := range []rune{'w', 'a', 'i'} {
		if b, ok := kmUnbind.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)); ok {
			t.Fatalf("expected prefix+%c unbound after legacy = [], got %+v", r, b)
		}
	}
	if err := Save(unbindPath, cfgUnbind); err != nil {
		t.Fatalf("save migrated unbind config: %v", err)
	}
	_, kmRT, diagsRT := Load(unbindPath)
	if len(diagsRT) != 0 {
		t.Fatalf("unexpected round-trip load diags: %v", diagsRT)
	}
	for _, r := range []rune{'w', 'a', 'i'} {
		if b, ok := kmRT.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)); ok {
			t.Fatalf("expected prefix+%c still unbound after Save->Load round-trip, got %+v", r, b)
		}
	}

	// 5. M1: legacy unbind + custom command on the same key must keep the custom command active with zero diags.
	cmdPath := filepath.Join(dir, "unbind_cmd.toml")
	cmdRaw := "[keys]\nworkspace_picker = []\nopen_board = []\n\n[[keys.command]]\nkey = [\"prefix+w\"]\ncommand = \"echo w\"\ndescription = \"custom w\"\n\n[[keys.command]]\nkey = [\"prefix+i\"]\ncommand = \"echo i\"\ndescription = \"custom i\"\n"
	if err := os.WriteFile(cmdPath, []byte(cmdRaw), 0o600); err != nil {
		t.Fatalf("write unbind_cmd config: %v", err)
	}
	_, kmCmd, diagsCmd := Load(cmdPath)
	if len(diagsCmd) != 0 {
		t.Fatalf("unexpected unbind_cmd load diags: %v", diagsCmd)
	}
	for _, tc := range []struct {
		r    rune
		desc string
	}{{'w', "custom w"}, {'i', "custom i"}} {
		b, ok := kmCmd.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, tc.r, tcell.ModNone))
		if !ok || b.Custom == nil || b.Custom.Description != tc.desc {
			t.Fatalf("expected custom command %q on prefix+%c, got %+v ok=%v", tc.desc, tc.r, b, ok)
		}
	}
}

func TestLegacyOpenTemplatesMigratesToOpenLauncher(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	raw := "[keys]\nopen_templates = [\"prefix+y\"]\nrun_command = [\"prefix+t\"]\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, km, diags := Load(path)
	if len(diags) != 0 {
		t.Fatalf("unexpected load diags: %v", diags)
	}
	if len(cfg.Keys.OpenTemplates) != 0 {
		t.Fatalf("expected deprecated OpenTemplates cleared after migration, got %v", cfg.Keys.OpenTemplates)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected migrated prefix+y -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}
	// User moved Templates off prefix+t and bound prefix+t to run_command: must NOT be hijacked.
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone)); !ok || b.Action != ActionRunCommand {
		t.Fatalf("expected prefix+t -> ActionRunCommand when user moved open_templates off prefix+t, got %+v ok=%v", b, ok)
	}
	// Default bindings include both prefix+shift+a and prefix+t.
	defCfg := Default()
	defKM, _ := BuildKeymap(defCfg.Keys)
	if b, ok := defKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected default prefix+t -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}
}

func TestAgentOverridesConfigLoadAndModels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	raw := `
[agents.MyBot]
name = "MyBot"
run = ["mybot", "--chat"]
model_flag = "--model"
model_aliases = ["-m"]
models = ["fast", "deep"]
icon = "★"
color = "#ff8800"
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, _, diags := Load(path)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	ovs := cfg.ProgramOverrides()
	ov, ok := ovs["mybot"]
	if !ok || ov.Name != "MyBot" || ov.UnicodeIcon != '★' || ov.ModelFlag != "--model" || len(ov.Run) != 2 {
		t.Fatalf("unexpected ProgramOverrides: %+v", ovs)
	}
	if models := cfg.ConfiguredModelsForAgent("mybot"); len(models) != 2 || models[0] != "fast" || models[1] != "deep" {
		t.Fatalf("ConfiguredModelsForAgent(mybot) = %v, want [fast deep]", models)
	}

	// Malformed icon/color emit clear Load diagnostics.
	badPath := filepath.Join(dir, "bad_agents.toml")
	badRaw := `
[agents.bad]
icon = "ab"
color = "red"
`
	if err := os.WriteFile(badPath, []byte(badRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, badDiags := Load(badPath)
	if len(badDiags) < 2 {
		t.Fatalf("expected diagnostics for bad icon and color, got %v", badDiags)
	}
}

func TestSavePreservesSymlinkAndMode(t *testing.T) {
	root := t.TempDir()

	// 1. Regular symlink to an existing dotfile (0644) updates target in place and keeps symlink + mode.
	targetDir := filepath.Join(root, "mise", "home", ".config", "ship-herdr")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(targetDir, "config.toml")
	if err := os.WriteFile(target, []byte("theme = \"catppuccin-mocha\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "home", ".config", "ship-herdr")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "config.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	cfg := Default()
	cfg.Theme = "tokyo-night"
	if err := Save(link, cfg); err != nil {
		t.Fatalf("Save through symlink: %v", err)
	}
	lfi, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("Lstat link: %v", err)
	}
	if lfi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to remain a symlink after Save", link)
	}
	loaded, _, diags := Load(target)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags loading target: %v", diags)
	}
	if loaded.Theme != "tokyo-night" {
		t.Fatalf("target theme = %q, want %q", loaded.Theme, "tokyo-night")
	}
	tfi, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat target: %v", err)
	}
	if got := tfi.Mode().Perm(); got != 0o644 {
		t.Fatalf("target mode = %04o, want 0644", got)
	}

	// 2. Relative dangling symlink creates missing target parent dir + file (0600) and keeps symlink.
	danglingDir := filepath.Join(root, "dangling")
	if err := os.MkdirAll(danglingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(danglingDir, "config.toml")
	if err := os.Symlink(filepath.Join("..", "created", "config.toml"), dangling); err != nil {
		t.Fatal(err)
	}
	cfg.Theme = "gruvbox-dark"
	if err := Save(dangling, cfg); err != nil {
		t.Fatalf("Save through dangling symlink: %v", err)
	}
	dfi, err := os.Lstat(dangling)
	if err != nil {
		t.Fatalf("Lstat dangling: %v", err)
	}
	if dfi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to remain a symlink", dangling)
	}
	createdTarget := filepath.Join(root, "created", "config.toml")
	loaded2, _, diags2 := Load(createdTarget)
	if len(diags2) != 0 || loaded2.Theme != "gruvbox-dark" {
		t.Fatalf("dangling target load: theme=%q diags=%v", loaded2.Theme, diags2)
	}
	cfi, err := os.Stat(createdTarget)
	if err != nil {
		t.Fatalf("Stat createdTarget: %v", err)
	}
	if got := cfi.Mode().Perm(); got != 0o600 {
		t.Fatalf("newly created dangling target mode = %04o, want 0600", got)
	}

	// 3. Relative symlink inside a symlinked parent dir (stow directory folding layout):
	// cfgdir -> real/sub, and cfgdir/config.toml -> ../dots/config.toml resolves to real/dots/config.toml.
	realSub := filepath.Join(root, "real", "sub")
	realDots := filepath.Join(root, "real", "dots")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realDots, 0o755); err != nil {
		t.Fatal(err)
	}
	foldedTarget := filepath.Join(realDots, "config.toml")
	if err := os.WriteFile(foldedTarget, []byte("theme = \"catppuccin-mocha\"\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	// Explicitly set 0666 (bypassing umask) to verify group/other write bits are stripped.
	if err := os.Chmod(foldedTarget, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "dots", "config.toml"), filepath.Join(realSub, "config.toml")); err != nil {
		t.Fatal(err)
	}
	cfgDirLink := filepath.Join(root, "cfgdir")
	if err := os.Symlink(realSub, cfgDirLink); err != nil {
		t.Fatal(err)
	}
	cfg.Theme = "nord"
	if err := Save(filepath.Join(cfgDirLink, "config.toml"), cfg); err != nil {
		t.Fatalf("Save through symlinked parent dir: %v", err)
	}
	loaded3, _, diags3 := Load(foldedTarget)
	if len(diags3) != 0 || loaded3.Theme != "nord" {
		t.Fatalf("folded target load: theme=%q diags=%v", loaded3.Theme, diags3)
	}
	if _, err := os.Stat(filepath.Join(root, "dots", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("stray lexical path %s was created instead of resolving symlinked parent", filepath.Join(root, "dots", "config.toml"))
	}
	ffi, err := os.Stat(foldedTarget)
	if err != nil {
		t.Fatalf("Stat foldedTarget: %v", err)
	}
	if got := ffi.Mode().Perm(); got != 0o644 {
		t.Fatalf("sanitized 0666 target mode = %04o, want 0644 (no group/other write)", got)
	}

	// 4. Dangling relative symlink inside a symlinked parent dir also resolves parent before "..".
	if err := os.Symlink(filepath.Join("..", "dangling-dots", "config.toml"), filepath.Join(realSub, "dangling.toml")); err != nil {
		t.Fatal(err)
	}
	cfg.Theme = "rose-pine"
	if err := Save(filepath.Join(cfgDirLink, "dangling.toml"), cfg); err != nil {
		t.Fatalf("Save through dangling symlink in symlinked parent: %v", err)
	}
	danglingFoldedTarget := filepath.Join(root, "real", "dangling-dots", "config.toml")
	loaded4, _, diags4 := Load(danglingFoldedTarget)
	if len(diags4) != 0 || loaded4.Theme != "rose-pine" {
		t.Fatalf("dangling folded target load: theme=%q diags=%v", loaded4.Theme, diags4)
	}

	// 5. Symlink loop returns an error cleanly.
	loopA := filepath.Join(root, "loopA")
	loopB := filepath.Join(root, "loopB")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}
	if err := Save(loopA, cfg); err == nil {
		t.Fatalf("expected error on symlink loop")
	}
}

func TestGraphicsConfigDefaultsAndValidation(t *testing.T) {
	if got := Default().Graphics; got != "auto" {
		t.Fatalf("Default().Graphics = %q, want auto", got)
	}
	dir := t.TempDir()

	offPath := filepath.Join(dir, "off.toml")
	if err := os.WriteFile(offPath, []byte("graphics = \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgOff, _, diagsOff := Load(offPath)
	if len(diagsOff) != 0 || cfgOff.Graphics != "off" {
		t.Fatalf("off.toml: graphics=%q diags=%v", cfgOff.Graphics, diagsOff)
	}

	allPath := filepath.Join(dir, "all.toml")
	if err := os.WriteFile(allPath, []byte("graphics = \"all\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgAll, _, diagsAll := Load(allPath)
	if len(diagsAll) != 0 || cfgAll.Graphics != "all" {
		t.Fatalf("all.toml: graphics=%q diags=%v", cfgAll.Graphics, diagsAll)
	}

	badPath := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(badPath, []byte("graphics = \"sixel\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgBad, _, diagsBad := Load(badPath)
	if cfgBad.Graphics != "auto" || len(diagsBad) == 0 {
		t.Fatalf("bad.toml: expected fallback to auto with diagnostic, got graphics=%q diags=%v", cfgBad.Graphics, diagsBad)
	}
}

func TestShipMenuDefaultZeroConflictsAndLegacyPaletteMigration(t *testing.T) {
	// 1. Default keybindings must have zero conflicts across the entire ActionCatalog.
	def := DefaultKeyBindings()
	for _, meta := range ActionCatalog() {
		if meta.IsPrefix {
			continue
		}
		for _, spec := range GetActionSpecs(def, meta.Field) {
			if conflicts := FindKeyConflicts(def, meta.Field, spec); len(conflicts) > 0 {
				t.Fatalf("default keybind conflict for %s (%q): %+v", meta.Field, spec, conflicts)
			}
		}
	}

	// Verify Quick Agent Launcher stays on prefix+shift+a and prefix+t, Command Palette on prefix+ctrl+p, ShipMenu on prefix+space.
	km, diags := BuildKeymap(def)
	if len(diags) != 0 {
		t.Fatalf("default keymap diagnostics: %v", diags)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionShipMenu {
		t.Fatalf("expected prefix+space -> ActionShipMenu, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)); !ok || b.Action != ActionCommandPalette {
		t.Fatalf("expected prefix+ctrl+p -> ActionCommandPalette, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'A', tcell.ModShift)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected prefix+shift+a -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 't', tcell.ModNone)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected prefix+t -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}

	// 2. Auto-saved pre-v0.3.17 config with command_palette = ["prefix+ctrl+p", "prefix+space"] and no ship_menu migrates cleanly.
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "legacy.toml")
	if err := os.WriteFile(legacyPath, []byte("[keys]\ncommand_palette = [\"prefix+ctrl+p\", \"prefix+space\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyCfg, legacyKM, legacyDiags := Load(legacyPath)
	if len(legacyDiags) != 0 {
		t.Fatalf("legacy load diagnostics: %v", legacyDiags)
	}
	if len(legacyCfg.Keys.CommandPalette) != 1 || legacyCfg.Keys.CommandPalette[0] != "prefix+ctrl+p" {
		t.Fatalf("expected migrated command_palette=[prefix+ctrl+p], got %v", legacyCfg.Keys.CommandPalette)
	}
	if b, ok := legacyKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionShipMenu {
		t.Fatalf("expected migrated prefix+space -> ActionShipMenu, got %+v ok=%v", b, ok)
	}

	// 3. Explicit custom command_palette = ["prefix+space"] (without prefix+ctrl+p) is preserved.
	customPath := filepath.Join(dir, "custom.toml")
	if err := os.WriteFile(customPath, []byte("[keys]\ncommand_palette = [\"prefix+space\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	customCfg, customKM, customDiags := Load(customPath)
	if len(customDiags) != 0 {
		t.Fatalf("custom load diagnostics: %v", customDiags)
	}
	if len(customCfg.Keys.ShipMenu) != 0 {
		t.Fatalf("expected default ship_menu dropped when command_palette explicitly claims prefix+space, got %v", customCfg.Keys.ShipMenu)
	}
	if b, ok := customKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionCommandPalette {
		t.Fatalf("expected explicit custom command_palette=[prefix+space] to stay ActionCommandPalette, got %+v ok=%v", b, ok)
	}

	// 4. Explicit user binding of prefix+space on another action (zoom, open_launcher, or custom command)
	//    is never stolen by default ship_menu.
	zoomSpacePath := filepath.Join(dir, "zoom_space.toml")
	if err := os.WriteFile(zoomSpacePath, []byte("[keys]\ncommand_palette = [\"prefix+ctrl+p\"]\nzoom = [\"prefix+space\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zoomCfg, zoomKM, zoomDiags := Load(zoomSpacePath)
	if len(zoomDiags) != 0 || len(zoomCfg.Keys.ShipMenu) != 0 {
		t.Fatalf("zoom_space load: diags=%v ship_menu=%v", zoomDiags, zoomCfg.Keys.ShipMenu)
	}
	if b, ok := zoomKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionZoom {
		t.Fatalf("expected explicit zoom=[prefix+space] -> ActionZoom, got %+v ok=%v", b, ok)
	}

	launchSpacePath := filepath.Join(dir, "launch_space.toml")
	if err := os.WriteFile(launchSpacePath, []byte("[keys]\nopen_launcher = [\"prefix+space\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launchCfg, launchKM, launchDiags := Load(launchSpacePath)
	if len(launchDiags) != 0 || len(launchCfg.Keys.ShipMenu) != 0 {
		t.Fatalf("launch_space load: diags=%v ship_menu=%v", launchDiags, launchCfg.Keys.ShipMenu)
	}
	if b, ok := launchKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Action != ActionOpenLauncher {
		t.Fatalf("expected explicit open_launcher=[prefix+space] -> ActionOpenLauncher, got %+v ok=%v", b, ok)
	}

	cmdSpacePath := filepath.Join(dir, "cmd_space.toml")
	if err := os.WriteFile(cmdSpacePath, []byte("[[keys.command]]\nkey = [\"prefix+space\"]\ncommand = \"echo hi\"\ntype = \"shell\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdCfg, cmdKM, cmdDiags := Load(cmdSpacePath)
	if len(cmdDiags) != 0 || len(cmdCfg.Keys.ShipMenu) != 0 {
		t.Fatalf("cmd_space load: diags=%v ship_menu=%v", cmdDiags, cmdCfg.Keys.ShipMenu)
	}
	if b, ok := cmdKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !ok || b.Custom == nil || b.Custom.Command != "echo hi" {
		t.Fatalf("expected explicit custom command prefix+space preserved, got %+v ok=%v", b, ok)
	}
}

func TestOpenInboxDefaultZeroConflictsAndNoKeyTheft(t *testing.T) {
	cfg := Default()
	km, diags := BuildKeymap(cfg.Keys)
	if len(diags) != 0 {
		t.Fatalf("unexpected default keymap diagnostics: %v", diags)
	}
	if conflicts := FindKeyConflicts(cfg.Keys, "open_inbox", "prefix+shift+i"); len(conflicts) != 0 {
		t.Fatalf("expected 0 conflicts for default open_inbox=prefix+shift+i, got %+v", conflicts)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'I', tcell.ModShift)); !ok || b.Action != ActionOpenInbox {
		t.Fatalf("expected prefix+shift+i -> ActionOpenInbox, got %+v ok=%v", b, ok)
	}

	dir := t.TempDir()

	// Explicit built-in binding of prefix+shift+i must not be stolen by default open_inbox.
	zoomIPath := filepath.Join(dir, "zoom_shift_i.toml")
	if err := os.WriteFile(zoomIPath, []byte("[keys]\nzoom = [\"prefix+shift+i\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zoomCfg, zoomKM, zoomDiags := Load(zoomIPath)
	if len(zoomDiags) != 0 || len(zoomCfg.Keys.OpenInbox) != 0 {
		t.Fatalf("zoom_shift_i load: diags=%v open_inbox=%v", zoomDiags, zoomCfg.Keys.OpenInbox)
	}
	if b, ok := zoomKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'I', tcell.ModShift)); !ok || b.Action != ActionZoom {
		t.Fatalf("expected explicit zoom=[prefix+shift+i] -> ActionZoom, got %+v ok=%v", b, ok)
	}

	// Explicit custom [[keys.command]] binding of prefix+shift+i must not be stolen either.
	cmdIPath := filepath.Join(dir, "cmd_shift_i.toml")
	if err := os.WriteFile(cmdIPath, []byte("[[keys.command]]\nkey = [\"prefix+shift+i\"]\ncommand = \"echo inbox\"\ntype = \"shell\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdCfg, cmdKM, cmdDiags := Load(cmdIPath)
	if len(cmdDiags) != 0 || len(cmdCfg.Keys.OpenInbox) != 0 {
		t.Fatalf("cmd_shift_i load: diags=%v open_inbox=%v", cmdDiags, cmdCfg.Keys.OpenInbox)
	}
	if b, ok := cmdKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, 'I', tcell.ModShift)); !ok || b.Custom == nil || b.Custom.Command != "echo inbox" {
		t.Fatalf("expected explicit custom command prefix+shift+i preserved, got %+v ok=%v", b, ok)
	}
}
