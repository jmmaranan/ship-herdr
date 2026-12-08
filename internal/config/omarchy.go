package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/gdamore/tcell/v2"
)

// omarchyColorsFile models Omarchy's current/theme/colors.toml schema,
// supporting both modern semantic keys (mode, background, dark_background, orange, ...)
// and legacy ANSI color0..color15 keys.
type omarchyColorsFile struct {
	Mode                string `toml:"mode"`
	Accent              string `toml:"accent"`
	Selection           string `toml:"selection"`
	SelectionBackground string `toml:"selection_background"`
	SelectionForeground string `toml:"selection_foreground"`
	Muted               string `toml:"muted"`

	Background        string `toml:"background"`
	DarkBackground    string `toml:"dark_background"`
	DarkerBackground  string `toml:"darker_background"`
	LighterBackground string `toml:"lighter_background"`

	Foreground       string `toml:"foreground"`
	DarkForeground   string `toml:"dark_foreground"`
	LightForeground  string `toml:"light_foreground"`
	BrightForeground string `toml:"bright_foreground"`

	Red     string `toml:"red"`
	Yellow  string `toml:"yellow"`
	Orange  string `toml:"orange"`
	Green   string `toml:"green"`
	Cyan    string `toml:"cyan"`
	Blue    string `toml:"blue"`
	Magenta string `toml:"magenta"`
	Brown   string `toml:"brown"`

	BrightRed     string `toml:"bright_red"`
	BrightYellow  string `toml:"bright_yellow"`
	BrightGreen   string `toml:"bright_green"`
	BrightCyan    string `toml:"bright_cyan"`
	BrightBlue    string `toml:"bright_blue"`
	BrightMagenta string `toml:"bright_magenta"`

	// Legacy ANSI palette keys (color0..color15)
	Color0  string `toml:"color0"`
	Color1  string `toml:"color1"`
	Color2  string `toml:"color2"`
	Color3  string `toml:"color3"`
	Color4  string `toml:"color4"`
	Color5  string `toml:"color5"`
	Color6  string `toml:"color6"`
	Color7  string `toml:"color7"`
	Color8  string `toml:"color8"`
	Color9  string `toml:"color9"`
	Color10 string `toml:"color10"`
	Color11 string `toml:"color11"`
	Color12 string `toml:"color12"`
	Color13 string `toml:"color13"`
	Color14 string `toml:"color14"`
	Color15 string `toml:"color15"`
}

// omarchyThemePaths resolves candidate Omarchy current-theme directories, honoring
// standard XDG_STATE_HOME first, then XDG_CONFIG_HOME (legacy Omarchy path).
func omarchyThemeDirs() []string {
	var dirs []string
	home, _ := os.UserHomeDir()

	if xdgState := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdgState != "" {
		dirs = append(dirs, filepath.Join(xdgState, "omarchy", "current"))
	} else if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "state", "omarchy", "current"))
	}

	if xdgConfig := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdgConfig != "" {
		dirs = append(dirs, filepath.Join(xdgConfig, "omarchy", "current"))
	} else if home != "" {
		dirs = append(dirs, filepath.Join(home, ".config", "omarchy", "current"))
	}
	return dirs
}

// OmarchyColorsPath returns the active Omarchy colors.toml path and its parent `current` dir
// if an Omarchy theme is present on this system.
func OmarchyColorsPath() (colorsPath, currentDir string, ok bool) {
	for _, cur := range omarchyThemeDirs() {
		p := filepath.Join(cur, "theme", "colors.toml")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, cur, true
		}
	}
	return "", "", false
}

// OmarchyThemeName returns the active Omarchy theme name (from `theme.name`), or "" if unavailable.
func OmarchyThemeName() string {
	_, cur, ok := OmarchyColorsPath()
	if !ok {
		return ""
	}
	return readOmarchyThemeName(cur)
}

func readOmarchyThemeName(currentDir string) string {
	if currentDir == "" {
		return ""
	}
	// #nosec G304 -- reads Omarchy desktop theme metadata from user config directory
	data, err := os.ReadFile(filepath.Join(currentDir, "theme.name"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// OmarchyThemeSignature returns a lightweight change signature for the active Omarchy theme
// (combining path, theme.generation / theme.name, and colors.toml mtime+size) so the TUI can
// hot-reload seamlessly whenever `omarchy theme set` runs, including across atomic symlink swaps.
func OmarchyThemeSignature() string {
	colorsPath, cur, ok := OmarchyColorsPath()
	if !ok {
		return ""
	}
	gen := ""
	// #nosec G304 -- reads Omarchy desktop theme generation marker from user config directory
	if data, err := os.ReadFile(filepath.Join(cur, "theme.generation")); err == nil {
		gen = strings.TrimSpace(string(data))
	}
	name := readOmarchyThemeName(cur)
	var modNano int64
	var size int64
	if info, err := os.Stat(colorsPath); err == nil {
		modNano = info.ModTime().UnixNano()
		size = info.Size()
	}
	return fmt.Sprintf("%s|%s|%s|%d|%d", colorsPath, gen, name, modNano, size)
}

// LoadOmarchyPalette loads the active Omarchy desktop theme from XDG paths.
// Returns (palette, themeName, true) if an Omarchy colors.toml was found and parsed cleanly.
func LoadOmarchyPalette() (Palette, string, bool) {
	colorsPath, cur, ok := OmarchyColorsPath()
	if !ok {
		return Palette{}, "", false
	}
	name := readOmarchyThemeName(cur)
	pal, ok := LoadOmarchyPaletteFrom(colorsPath, name)
	return pal, name, ok
}

// LoadOmarchyPaletteFrom parses an Omarchy colors.toml file at path into a ship-herdr Palette.
func LoadOmarchyPaletteFrom(path, themeName string) (Palette, bool) {
	// #nosec G304 -- reads Omarchy theme palette TOML from user config directory
	data, err := os.ReadFile(path)
	if err != nil {
		return Palette{}, false
	}
	var raw omarchyColorsFile
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return Palette{}, false
	}

	pick := func(fallback tcell.Color, candidates ...string) tcell.Color {
		for _, c := range candidates {
			if col, _, ok := ParseHexColor(c); ok {
				return col
			}
		}
		return fallback
	}

	bgCol := pick(rgb(30, 30, 46), raw.Background, raw.Color0)
	isLight := strings.EqualFold(strings.TrimSpace(raw.Mode), "light")
	if strings.TrimSpace(raw.Mode) == "" {
		r, g, b := bgCol.RGB()
		lum := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
		isLight = lum >= 135
	}

	var fallback Palette
	if isLight {
		fallback = basePaletteByName("catppuccin_latte")
	} else {
		fallback = basePaletteByName("catppuccin")
	}

	panelBg := pick(fallback.PanelBg, raw.DarkBackground, raw.Background, raw.Color0)
	activeRowBg := pick(fallback.ActiveRowBg, raw.Background, raw.LighterBackground, raw.Color0)
	if activeRowBg == panelBg {
		activeRowBg = pick(fallback.ActiveRowBg, raw.LighterBackground, raw.Selection, raw.SelectionBackground)
	}
	selectionBg := pick(fallback.SelectionBg, raw.Selection, raw.SelectionBackground, raw.LighterBackground)
	surface0 := pick(fallback.Surface0, raw.LighterBackground, raw.Selection, raw.SelectionBackground)
	surface1 := pick(fallback.Surface1, raw.Muted, raw.Color8, raw.LighterBackground)
	surfaceDim := pick(fallback.SurfaceDim, raw.DarkerBackground, raw.DarkBackground, raw.Background)

	text := pick(fallback.Text, raw.BrightForeground, raw.Foreground, raw.Color15, raw.Color7)
	subtext0 := pick(fallback.Subtext0, raw.Foreground, raw.LightForeground, raw.Color7)
	overlay0 := pick(fallback.Overlay0, raw.DarkForeground, raw.Muted, raw.Color8)
	overlay1 := pick(fallback.Overlay1, raw.LightForeground, raw.DarkForeground, raw.Color7)

	accent := pick(fallback.Accent, raw.Accent, raw.Blue, raw.Color4, raw.BrightBlue)
	red := pick(fallback.Red, raw.Red, raw.Color1, raw.BrightRed)
	yellow := pick(fallback.Yellow, raw.Yellow, raw.Color3, raw.BrightYellow)
	green := pick(fallback.Green, raw.Green, raw.Color2, raw.BrightGreen)
	teal := pick(fallback.Teal, raw.Cyan, raw.Color6, raw.BrightCyan)
	blue := pick(fallback.Blue, raw.Blue, raw.Color4, raw.BrightBlue)
	mauve := pick(fallback.Mauve, raw.Magenta, raw.Color5, raw.BrightMagenta)
	peach := pick(fallback.Peach, raw.Orange, raw.BrightYellow, raw.Yellow, raw.Color3)

	// Pick a theme-harmonious Focus color distinct from Accent (preferring Omarchy's pastel orange).
	focus := pick(fallback.Focus, raw.Orange, raw.BrightYellow, raw.Magenta, raw.Red)
	if focus == accent {
		for _, alt := range []tcell.Color{peach, yellow, mauve, teal, green, red, fallback.Focus} {
			if alt != tcell.ColorDefault && alt != accent {
				focus = alt
				break
			}
		}
	}

	return Palette{
		Name:        "omarchy",
		SourceName:  strings.TrimSpace(themeName),
		IsLight:     isLight,
		Accent:      accent,
		AccentFg:    contrastFgForRGB(accent),
		Focus:       focus,
		FocusFg:     contrastFgForRGB(focus),
		PanelBg:     panelBg,
		SidebarBg:   tcell.ColorDefault,
		ActiveRowBg: activeRowBg,
		SelectionBg: selectionBg,
		Surface0:    surface0,
		Surface1:    surface1,
		SurfaceDim:  surfaceDim,
		Overlay0:    overlay0,
		Overlay1:    overlay1,
		Text:        text,
		Subtext0:    subtext0,
		Mauve:       mauve,
		Green:       green,
		Yellow:      yellow,
		Red:         red,
		Blue:        blue,
		Teal:        teal,
		Peach:       peach,
	}, true
}

// IsDynamicOmarchyTheme reports whether themeName tracks the live Omarchy desktop theme.
func IsDynamicOmarchyTheme(themeName string) bool {
	switch strings.ToLower(strings.TrimSpace(themeName)) {
	case "", "auto", "omarchy":
		return true
	default:
		return false
	}
}
