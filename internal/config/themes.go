package config

import (
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
)

// Palette defines the semantic color tokens for the ship-herdr TUI,
// matching herdr's built-in theme system.
type Palette struct {
	Name        string
	SourceName  string // active Omarchy theme name when dynamically loaded (e.g. "tokyo-night")
	IsLight     bool
	Accent      tcell.Color
	AccentFg    tcell.Color
	Focus       tcell.Color
	FocusFg     tcell.Color
	PanelBg     tcell.Color
	SidebarBg   tcell.Color
	AltRowBg    tcell.Color
	ActiveRowBg tcell.Color
	SelectionBg tcell.Color
	Surface0    tcell.Color
	Surface1    tcell.Color
	SurfaceDim  tcell.Color
	Overlay0    tcell.Color
	Overlay1    tcell.Color
	Text        tcell.Color
	Subtext0    tcell.Color
	Mauve       tcell.Color
	Green       tcell.Color
	Yellow      tcell.Color
	Red         tcell.Color
	Blue        tcell.Color
	Teal        tcell.Color
	Peach       tcell.Color
}

var BuiltinThemes = []string{
	"auto",
	"omarchy",
	"catppuccin",
	"catppuccin_latte",
	"tokyo_night",
	"tokyo_night_day",
	"dracula",
	"nord",
	"gruvbox",
	"gruvbox_light",
	"one_dark",
	"one_light",
	"solarized",
	"terminal",
}

var BuiltinFocusColors = []string{
	"theme",
	"peach",
	"coral",
	"amber",
	"ember",
	"rose",
	"lavender",
	"sage",
	"sky",
	"accent",
}

// ParseHexColor parses a #RRGGBB or #RGB hex string into an RGB tcell.Color.
func ParseHexColor(s string) (tcell.Color, string, bool) {
	raw := strings.TrimSpace(s)
	if !strings.HasPrefix(raw, "#") {
		return tcell.ColorDefault, "", false
	}
	hex := strings.ToLower(raw[1:])
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return tcell.ColorDefault, "", false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return tcell.ColorDefault, "", false
	}
	r := int32((v >> 16) & 0xff)
	g := int32((v >> 8) & 0xff)
	b := int32(v & 0xff)
	return tcell.NewRGBColor(r, g, b), "#" + hex, true
}

func contrastFgForRGB(c tcell.Color) tcell.Color {
	r, g, b := c.RGB()
	// Perceived luminance (Rec. 709) on 0..255 scale.
	lum := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
	if lum >= 130 {
		return rgb(24, 24, 37)
	}
	return rgb(250, 250, 250)
}

// NormalizeFocusColor returns a canonical focus color: "theme" (default), a built-in pastel preset
// ("peach", "coral", "amber", "ember", "rose", "lavender", "sage", "sky", "accent"),
// or a normalized "#rrggbb" custom hex string.
func NormalizeFocusColor(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	switch s {
	case "theme", "peach", "coral", "amber", "ember", "rose", "lavender", "sage", "sky", "accent":
		return s
	}
	if _, norm, ok := ParseHexColor(s); ok {
		return norm
	}
	return "theme"
}

func isLightTheme(name string) bool {
	switch name {
	case "catppuccin_latte", "tokyo_night_day", "gruvbox_light", "one_light":
		return true
	default:
		return false
	}
}

func clampRGBByte(v int32) int32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// deriveAltRowBg computes a whisper-subtle alternating row tint derived from the theme's
// background and surface tokens so compact 1-line rows separate cleanly without harsh striping.
func deriveAltRowBg(pal Palette) tcell.Color {
	if pal.Name == "terminal" {
		return pal.SidebarBg
	}
	light := pal.IsLight || isLightTheme(pal.Name)
	base := pal.PanelBg
	if !light && pal.SurfaceDim != tcell.ColorDefault {
		base = pal.SurfaceDim
	}
	if base == tcell.ColorDefault {
		return pal.SidebarBg
	}
	br, bg, bb := base.RGB()
	target := pal.Surface0
	if target == tcell.ColorDefault || target == base {
		target = pal.ActiveRowBg
	}
	if target != tcell.ColorDefault && target != base {
		tr, tg, tb := target.RGB()
		nudge := func(a, b int32) int32 {
			d := int32(float64(b-a) * 0.35)
			if d > 9 {
				d = 9
			} else if d < -9 {
				d = -9
			}
			if d == 0 && b != a {
				if b > a {
					d = 1
				} else {
					d = -1
				}
			}
			return clampRGBByte(a + d)
		}
		out := rgb(nudge(br, tr), nudge(bg, tg), nudge(bb, tb))
		or, og, ob := out.RGB()
		if absInt32(or-br)+absInt32(og-bg)+absInt32(ob-bb) >= 12 {
			return out
		}
	}
	delta := int32(7)
	if light {
		delta = -8
	}
	return rgb(clampRGBByte(br+delta), clampRGBByte(bg+delta), clampRGBByte(bb+delta))
}

// ApplyFocusColor sets pal.Focus and pal.FocusFg based on focusColor:
//   - "theme": preserves the theme's own Focus token
//   - "peach", "coral", "amber", "ember", "rose", "lavender", "sage", "sky", "accent": applies the named pastel preset
//   - "#rrggbb" / "#rgb": applies a custom RGB color with auto-contrast FocusFg
func ApplyFocusColor(pal Palette, focusColor string) Palette {
	if pal.AltRowBg == tcell.ColorDefault && pal.Name != "terminal" {
		pal.AltRowBg = deriveAltRowBg(pal)
	}
	if pal.FocusFg == tcell.ColorDefault {
		pal.FocusFg = pal.AccentFg
	}
	fc := NormalizeFocusColor(focusColor)
	if fc == "theme" {
		if pal.Focus == tcell.ColorDefault {
			pal.Focus = pal.Accent
		}
		return pal
	}
	if col, _, ok := ParseHexColor(fc); ok {
		pal.Focus = col
		pal.FocusFg = contrastFgForRGB(col)
		return pal
	}
	pal.FocusFg = pal.AccentFg
	if pal.Name == "terminal" {
		switch fc {
		case "accent":
			pal.Focus = pal.Accent
		case "peach":
			pal.Focus = pal.Peach
		case "amber":
			pal.Focus = tcell.ColorYellow
		case "rose", "lavender":
			pal.Focus = tcell.ColorPurple
		case "sage":
			pal.Focus = tcell.ColorGreen
		case "sky":
			pal.Focus = tcell.ColorTeal
		default: // coral, ember
			pal.Focus = tcell.ColorRed
		}
		return pal
	}
	light := pal.IsLight || isLightTheme(pal.Name)
	switch fc {
	case "accent":
		pal.Focus = pal.Accent
		return pal
	case "peach":
		pal.Focus = pal.Peach
		return pal
	case "amber":
		if light {
			pal.Focus = rgb(178, 114, 42) // #b2722a muted warm amber
		} else {
			pal.Focus = rgb(242, 198, 132) // #f2c684 pastel honey amber
		}
	case "ember":
		if light {
			pal.Focus = rgb(180, 96, 76) // #b4604c muted terracotta
		} else {
			pal.Focus = rgb(226, 146, 126) // #e2927e pastel ember terracotta
		}
	case "rose":
		if light {
			pal.Focus = rgb(194, 98, 116) // #c26274 muted rose
		} else {
			pal.Focus = rgb(235, 160, 172) // #eba0ac pastel rose
		}
	case "lavender":
		if light {
			pal.Focus = rgb(124, 110, 206) // #7c6ece muted lavender
		} else {
			pal.Focus = rgb(184, 174, 244) // #b8aef4 pastel lavender
		}
	case "sage":
		if light {
			pal.Focus = rgb(84, 144, 104) // #549068 muted sage
		} else {
			pal.Focus = rgb(166, 216, 181) // #a6d8b5 pastel sage
		}
	case "sky":
		if light {
			pal.Focus = rgb(72, 138, 168) // #488aa8 muted sky
		} else {
			pal.Focus = rgb(148, 210, 229) // #94d2e5 pastel sky
		}
	default: // coral
		if light {
			pal.Focus = rgb(206, 108, 92) // #ce6c5c muted coral
		} else {
			pal.Focus = rgb(240, 154, 138) // #f09a8a pastel coral
		}
	}
	pal.FocusFg = contrastFgForRGB(pal.Focus)
	return pal
}

// PaletteFor returns the named built-in theme palette with focusColor applied.
func PaletteFor(themeName, focusColor string) Palette {
	return ApplyFocusColor(basePaletteByName(themeName), focusColor)
}

// PaletteForConfig resolves the palette for cfg, honoring per-theme [theme_focus] overrides
// when focus_color is "theme" and global focus_color overrides otherwise.
func PaletteForConfig(cfg Config) Palette {
	pal := basePaletteByName(cfg.Theme)
	fc := NormalizeFocusColor(cfg.FocusColor)
	if fc == "theme" && len(cfg.ThemeFocus) > 0 {
		for k, v := range cfg.ThemeFocus {
			nk := strings.ReplaceAll(strings.TrimSpace(k), "-", "_")
			ns := strings.ReplaceAll(strings.TrimSpace(pal.SourceName), "-", "_")
			if strings.TrimSpace(v) != "" && (strings.EqualFold(nk, pal.Name) || (ns != "" && strings.EqualFold(nk, ns))) {
				return ApplyFocusColor(pal, v)
			}
		}
	}
	return ApplyFocusColor(pal, fc)
}

func rgb(r, g, b int32) tcell.Color {
	return tcell.NewRGBColor(r, g, b)
}

// PaletteByName returns the matching built-in theme palette with its theme-defined Focus token.
func PaletteByName(name string) Palette {
	return ApplyFocusColor(basePaletteByName(name), "theme")
}

func basePaletteByName(name string) Palette {
	switch strings.ToLower(strings.TrimSpace(strings.ReplaceAll(name, "-", "_"))) {
	case "auto", "omarchy":
		reqName := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(name, "-", "_")))
		if pal, _, ok := LoadOmarchyPalette(); ok {
			pal.Name = reqName
			return pal
		}
		pal := basePaletteByName("catppuccin")
		pal.Name = reqName
		return pal
	case "catppuccin_latte", "latte":
		return Palette{
			Name:        "catppuccin_latte",
			Accent:      rgb(30, 102, 245),
			AccentFg:    rgb(239, 241, 245),
			Focus:       rgb(206, 108, 92),
			FocusFg:     rgb(250, 250, 250),
			PanelBg:     rgb(239, 241, 245),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(230, 233, 239),
			SelectionBg: rgb(189, 208, 245),
			Surface0:    rgb(204, 208, 218),
			Surface1:    rgb(188, 192, 204),
			SurfaceDim:  rgb(230, 233, 239),
			Overlay0:    rgb(156, 160, 176),
			Overlay1:    rgb(140, 143, 161),
			Text:        rgb(76, 79, 105),
			Subtext0:    rgb(108, 111, 133),
			Mauve:       rgb(136, 57, 239),
			Green:       rgb(64, 160, 43),
			Yellow:      rgb(223, 142, 29),
			Red:         rgb(210, 15, 57),
			Blue:        rgb(30, 102, 245),
			Teal:        rgb(23, 146, 153),
			Peach:       rgb(254, 100, 11),
		}
	case "tokyo_night", "tokyonight":
		return Palette{
			Name:        "tokyo_night",
			Accent:      rgb(122, 162, 247),
			AccentFg:    rgb(26, 27, 38),
			Focus:       rgb(238, 160, 136),
			FocusFg:     rgb(26, 27, 38),
			PanelBg:     rgb(26, 27, 38),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(35, 38, 54),
			SelectionBg: rgb(45, 54, 80),
			Surface0:    rgb(36, 40, 59),
			Surface1:    rgb(65, 72, 104),
			SurfaceDim:  rgb(26, 27, 38),
			Overlay0:    rgb(86, 95, 137),
			Overlay1:    rgb(105, 113, 150),
			Text:        rgb(192, 202, 245),
			Subtext0:    rgb(169, 177, 214),
			Mauve:       rgb(187, 154, 247),
			Green:       rgb(158, 206, 106),
			Yellow:      rgb(224, 175, 104),
			Red:         rgb(247, 118, 142),
			Blue:        rgb(122, 162, 247),
			Teal:        rgb(125, 207, 255),
			Peach:       rgb(255, 158, 100),
		}
	case "tokyo_night_day":
		return Palette{
			Name:        "tokyo_night_day",
			Accent:      rgb(46, 125, 233),
			AccentFg:    rgb(225, 226, 231),
			Focus:       rgb(198, 104, 78),
			FocusFg:     rgb(250, 250, 250),
			PanelBg:     rgb(225, 226, 231),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(210, 211, 218),
			SelectionBg: rgb(182, 202, 231),
			Surface0:    rgb(196, 200, 218),
			Surface1:    rgb(168, 174, 203),
			SurfaceDim:  rgb(210, 211, 218),
			Overlay0:    rgb(137, 144, 179),
			Overlay1:    rgb(104, 112, 154),
			Text:        rgb(55, 96, 191),
			Subtext0:    rgb(97, 114, 176),
			Mauve:       rgb(120, 71, 189),
			Green:       rgb(88, 117, 57),
			Yellow:      rgb(140, 108, 62),
			Red:         rgb(245, 42, 101),
			Blue:        rgb(46, 125, 233),
			Teal:        rgb(17, 140, 116),
			Peach:       rgb(177, 92, 0),
		}
	case "dracula":
		return Palette{
			Name:        "dracula",
			Accent:      rgb(189, 147, 249),
			AccentFg:    rgb(40, 42, 54),
			Focus:       rgb(242, 162, 138),
			FocusFg:     rgb(40, 42, 54),
			PanelBg:     rgb(40, 42, 54),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(55, 60, 82),
			SelectionBg: rgb(70, 63, 93),
			Surface0:    rgb(68, 71, 90),
			Surface1:    rgb(98, 114, 164),
			SurfaceDim:  rgb(40, 42, 54),
			Overlay0:    rgb(98, 114, 164),
			Overlay1:    rgb(130, 140, 180),
			Text:        rgb(248, 248, 242),
			Subtext0:    rgb(210, 210, 220),
			Mauve:       rgb(255, 121, 198),
			Green:       rgb(80, 250, 123),
			Yellow:      rgb(241, 250, 140),
			Red:         rgb(255, 85, 85),
			Blue:        rgb(139, 233, 253),
			Teal:        rgb(139, 233, 253),
			Peach:       rgb(255, 184, 108),
		}
	case "nord":
		return Palette{
			Name:        "nord",
			Accent:      rgb(136, 192, 208),
			AccentFg:    rgb(46, 52, 64),
			Focus:       rgb(212, 144, 122),
			FocusFg:     rgb(46, 52, 64),
			PanelBg:     rgb(46, 52, 64),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(67, 76, 94),
			SelectionBg: rgb(64, 80, 93),
			Surface0:    rgb(59, 66, 82),
			Surface1:    rgb(67, 76, 94),
			SurfaceDim:  rgb(46, 52, 64),
			Overlay0:    rgb(76, 86, 106),
			Overlay1:    rgb(100, 110, 130),
			Text:        rgb(236, 239, 244),
			Subtext0:    rgb(216, 222, 233),
			Mauve:       rgb(180, 142, 173),
			Green:       rgb(163, 190, 140),
			Yellow:      rgb(235, 203, 139),
			Red:         rgb(191, 97, 106),
			Blue:        rgb(129, 161, 193),
			Teal:        rgb(143, 188, 187),
			Peach:       rgb(208, 135, 112),
		}
	case "gruvbox", "gruvbox_dark":
		return Palette{
			Name:        "gruvbox",
			Accent:      rgb(215, 153, 33),
			AccentFg:    rgb(40, 40, 40),
			Focus:       rgb(232, 154, 108),
			FocusFg:     rgb(40, 40, 40),
			PanelBg:     rgb(40, 40, 40),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(50, 49, 48),
			SelectionBg: rgb(75, 63, 39),
			Surface0:    rgb(60, 56, 54),
			Surface1:    rgb(80, 73, 69),
			SurfaceDim:  rgb(40, 40, 40),
			Overlay0:    rgb(146, 131, 116),
			Overlay1:    rgb(168, 153, 132),
			Text:        rgb(235, 219, 178),
			Subtext0:    rgb(213, 196, 161),
			Mauve:       rgb(211, 134, 155),
			Green:       rgb(184, 187, 38),
			Yellow:      rgb(250, 189, 47),
			Red:         rgb(251, 73, 52),
			Blue:        rgb(131, 165, 152),
			Teal:        rgb(142, 192, 124),
			Peach:       rgb(254, 128, 25),
		}
	case "gruvbox_light":
		return Palette{
			Name:        "gruvbox_light",
			Accent:      rgb(7, 102, 120),
			AccentFg:    rgb(251, 241, 199),
			Focus:       rgb(194, 104, 62),
			FocusFg:     rgb(251, 241, 199),
			PanelBg:     rgb(251, 241, 199),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(242, 229, 188),
			SelectionBg: rgb(235, 219, 178),
			Surface0:    rgb(235, 219, 178),
			Surface1:    rgb(213, 196, 161),
			SurfaceDim:  rgb(242, 229, 188),
			Overlay0:    rgb(146, 131, 116),
			Overlay1:    rgb(124, 111, 100),
			Text:        rgb(60, 56, 54),
			Subtext0:    rgb(80, 73, 69),
			Mauve:       rgb(143, 63, 113),
			Green:       rgb(121, 116, 14),
			Yellow:      rgb(181, 118, 20),
			Red:         rgb(157, 0, 6),
			Blue:        rgb(7, 102, 120),
			Teal:        rgb(66, 123, 88),
			Peach:       rgb(175, 58, 3),
		}
	case "one_dark", "onedark":
		return Palette{
			Name:        "one_dark",
			Accent:      rgb(97, 175, 239),
			AccentFg:    rgb(40, 44, 52),
			Focus:       rgb(224, 146, 122),
			FocusFg:     rgb(40, 44, 52),
			PanelBg:     rgb(40, 44, 52),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(49, 54, 64),
			SelectionBg: rgb(51, 70, 89),
			Surface0:    rgb(44, 49, 58),
			Surface1:    rgb(62, 68, 81),
			SurfaceDim:  rgb(40, 44, 52),
			Overlay0:    rgb(92, 99, 112),
			Overlay1:    rgb(115, 122, 135),
			Text:        rgb(171, 178, 191),
			Subtext0:    rgb(150, 156, 168),
			Mauve:       rgb(198, 120, 221),
			Green:       rgb(152, 195, 121),
			Yellow:      rgb(229, 192, 123),
			Red:         rgb(224, 108, 117),
			Blue:        rgb(97, 175, 239),
			Teal:        rgb(86, 182, 194),
			Peach:       rgb(209, 154, 102),
		}
	case "one_light":
		return Palette{
			Name:        "one_light",
			Accent:      rgb(64, 120, 242),
			AccentFg:    rgb(250, 250, 250),
			Focus:       rgb(198, 104, 82),
			FocusFg:     rgb(250, 250, 250),
			PanelBg:     rgb(250, 250, 250),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(216, 219, 226),
			SelectionBg: rgb(205, 219, 248),
			Surface0:    rgb(240, 240, 241),
			Surface1:    rgb(229, 229, 230),
			SurfaceDim:  rgb(245, 245, 246),
			Overlay0:    rgb(160, 161, 167),
			Overlay1:    rgb(104, 107, 119),
			Text:        rgb(56, 58, 66),
			Subtext0:    rgb(104, 107, 119),
			Mauve:       rgb(166, 38, 164),
			Green:       rgb(80, 161, 79),
			Yellow:      rgb(193, 132, 1),
			Red:         rgb(228, 86, 73),
			Blue:        rgb(64, 120, 242),
			Teal:        rgb(1, 132, 188),
			Peach:       rgb(152, 104, 1),
		}
	case "solarized", "solarized_dark":
		return Palette{
			Name:        "solarized",
			Accent:      rgb(38, 139, 210),
			AccentFg:    rgb(0, 43, 54),
			Focus:       rgb(214, 134, 104),
			FocusFg:     rgb(0, 43, 54),
			PanelBg:     rgb(0, 43, 54),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(7, 54, 66),
			SelectionBg: rgb(16, 76, 94),
			Surface0:    rgb(7, 54, 66),
			Surface1:    rgb(88, 110, 117),
			SurfaceDim:  rgb(0, 43, 54),
			Overlay0:    rgb(88, 110, 117),
			Overlay1:    rgb(101, 123, 131),
			Text:        rgb(147, 161, 161),
			Subtext0:    rgb(131, 148, 150),
			Mauve:       rgb(108, 113, 196),
			Green:       rgb(133, 153, 0),
			Yellow:      rgb(181, 137, 0),
			Red:         rgb(220, 50, 47),
			Blue:        rgb(38, 139, 210),
			Teal:        rgb(42, 161, 152),
			Peach:       rgb(203, 75, 22),
		}
	case "terminal":
		return Palette{
			Name:        "terminal",
			Accent:      tcell.ColorBlue,
			AccentFg:    tcell.ColorWhite,
			Focus:       tcell.ColorRed,
			FocusFg:     tcell.ColorWhite,
			PanelBg:     tcell.ColorDefault,
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: tcell.ColorDarkGray,
			SelectionBg: tcell.ColorNavy,
			Surface0:    tcell.ColorDefault,
			Surface1:    tcell.ColorDarkGray,
			SurfaceDim:  tcell.ColorDarkGray,
			Overlay0:    tcell.ColorGray,
			Overlay1:    tcell.ColorWhite,
			Text:        tcell.ColorDefault,
			Subtext0:    tcell.ColorGray,
			Mauve:       tcell.ColorPurple,
			Green:       tcell.ColorGreen,
			Yellow:      tcell.ColorYellow,
			Red:         tcell.ColorRed,
			Blue:        tcell.ColorBlue,
			Teal:        tcell.ColorTeal,
			Peach:       tcell.ColorOlive,
		}
	default:
		// Catppuccin Mocha (default)
		return Palette{
			Name:        "catppuccin",
			Accent:      rgb(137, 180, 250),
			AccentFg:    rgb(24, 24, 37),
			Focus:       rgb(240, 154, 138),
			FocusFg:     rgb(24, 24, 37),
			PanelBg:     rgb(24, 24, 37),
			SidebarBg:   tcell.ColorDefault,
			ActiveRowBg: rgb(30, 30, 46),
			SelectionBg: rgb(49, 50, 68),
			Surface0:    rgb(49, 50, 68),
			Surface1:    rgb(69, 71, 90),
			SurfaceDim:  rgb(30, 30, 46),
			Overlay0:    rgb(108, 112, 134),
			Overlay1:    rgb(127, 132, 156),
			Text:        rgb(205, 214, 244),
			Subtext0:    rgb(166, 173, 200),
			Mauve:       rgb(203, 166, 247),
			Green:       rgb(166, 227, 161),
			Yellow:      rgb(249, 226, 175),
			Red:         rgb(243, 139, 168),
			Blue:        rgb(137, 180, 250),
			Teal:        rgb(148, 226, 213),
			Peach:       rgb(250, 179, 135),
		}
	}
}
