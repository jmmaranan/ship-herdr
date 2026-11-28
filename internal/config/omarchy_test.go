package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOmarchyPaletteXDGDarkLightLegacyAndHotReload(t *testing.T) {
	tmp := t.TempDir()
	xdgState := filepath.Join(tmp, "state")
	xdgConfig := filepath.Join(tmp, "config")
	t.Setenv("XDG_STATE_HOME", xdgState)
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)

	// 1. Without Omarchy files present, auto/omarchy gracefully fall back to catppuccin.
	if _, _, ok := LoadOmarchyPalette(); ok {
		t.Fatalf("expected LoadOmarchyPalette ok=false when no Omarchy dir exists")
	}
	fallback := PaletteByName("auto")
	if fallback.Name != "auto" || fallback.Accent != PaletteByName("catppuccin").Accent {
		t.Fatalf("expected auto fallback to catppuccin, got %+v", fallback)
	}

	// 2. XDG_STATE_HOME/omarchy/current/theme/colors.toml (dark theme) is loaded automatically.
	curDir := filepath.Join(xdgState, "omarchy", "current")
	themeDir := filepath.Join(curDir, "theme")
	if err := os.MkdirAll(themeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	darkTOML := `
mode = "dark"
accent = "#7fbbb3"
selection = "#3d484d"
muted = "#475258"
background = "#2d353b"
dark_background = "#21272c"
darker_background = "#181d20"
lighter_background = "#343f44"
foreground = "#d3c6aa"
dark_foreground = "#4f585e"
light_foreground = "#9da9a0"
bright_foreground = "#d3c6aa"
red = "#e67e80"
yellow = "#dbbc7f"
orange = "#e09d7f"
green = "#a7c080"
cyan = "#83c092"
blue = "#7fbbb3"
magenta = "#d699b6"
`
	if err := os.WriteFile(filepath.Join(themeDir, "colors.toml"), []byte(darkTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(curDir, "theme.name"), []byte("everforest\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(curDir, "theme.generation"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pal := PaletteForConfig(Default())
	if pal.Name != "auto" || pal.SourceName != "everforest" || pal.IsLight {
		t.Fatalf("expected auto to load dark everforest from XDG_STATE_HOME, got name=%q src=%q light=%v", pal.Name, pal.SourceName, pal.IsLight)
	}
	if pal.Accent != rgb(0x7f, 0xbb, 0xb3) || pal.Focus != rgb(0xe0, 0x9d, 0x7f) || pal.PanelBg != rgb(0x21, 0x27, 0x2c) {
		t.Fatalf("unexpected everforest palette colors: accent=%v focus=%v panel=%v", pal.Accent, pal.Focus, pal.PanelBg)
	}
	sig1 := OmarchyThemeSignature()
	if sig1 == "" {
		t.Fatalf("expected non-empty OmarchyThemeSignature")
	}

	// 3. Switching Omarchy to a light theme bumps signature and adapts IsLight + focus contrast automatically.
	lightTOML := `
mode = "light"
accent = "#56949f"
selection = "#dfdad9"
muted = "#cecacd"
background = "#faf4ed"
dark_background = "#ede7e1"
foreground = "#575279"
orange = "#cf8057"
`
	if err := os.WriteFile(filepath.Join(themeDir, "colors.toml"), []byte(lightTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(curDir, "theme.name"), []byte("rose-pine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(curDir, "theme.generation"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sig2 := OmarchyThemeSignature()
	if sig2 == sig1 {
		t.Fatalf("expected OmarchyThemeSignature to change on theme switch")
	}
	lightPal := PaletteFor("omarchy", "coral")
	if !lightPal.IsLight || lightPal.SourceName != "rose-pine" {
		t.Fatalf("expected light rose-pine palette, got light=%v src=%q", lightPal.IsLight, lightPal.SourceName)
	}
	// Light Omarchy theme uses light-mode muted coral with white FocusFg.
	if lightPal.Focus != rgb(206, 108, 92) || lightPal.FocusFg != rgb(250, 250, 250) {
		t.Fatalf("expected light-theme coral shade + white text, got focus=%v fg=%v", lightPal.Focus, lightPal.FocusFg)
	}

	// 4. Legacy XDG_CONFIG_HOME fallback works when XDG_STATE_HOME has no Omarchy theme.
	if err := os.RemoveAll(xdgState); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(xdgConfig, "omarchy", "current", "theme")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyTOML := `
accent = "#89b4fa"
background = "#1e1e2e"
foreground = "#cdd6f4"
color1 = "#f38ba8"
color2 = "#a6e3a1"
color3 = "#f9e2af"
color4 = "#89b4fa"
color5 = "#cba6f7"
color6 = "#94e2d5"
`
	if err := os.WriteFile(filepath.Join(legacyDir, "colors.toml"), []byte(legacyTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	legPal, _, ok := LoadOmarchyPalette()
	if !ok || legPal.IsLight || legPal.Accent != rgb(0x89, 0xb4, 0xfa) || legPal.Green != rgb(0xa6, 0xe3, 0xa1) {
		t.Fatalf("expected legacy XDG_CONFIG_HOME fallback to parse ANSI keys, got ok=%v pal=%+v", ok, legPal)
	}
}
