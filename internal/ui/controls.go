package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

// ChipTone defines the unified Option D (btop hotkey-accented soft chip) visual ramp
// shared across top-bar buttons, Spaces/Code panel chrome, detail action bars, and modals.
type ChipTone int

const (
	ChipIdle         ChipTone = iota // Surface0 bg; Text + Accent hotkey (if HotkeyIdx >= 0) or Subtext0 glyph
	ChipActive                       // Surface1 bg; bold Text + Accent hotkey (open / toggled-on state)
	ChipPrimary                      // Accent bg; AccentFg bold (modal CTA / active segmented pill)
	ChipFocused                      // Focus bg; FocusFg bold (currently focused panel/tab)
	ChipSuccess                      // Surface0 bg; Text + Green bold hotkey
	ChipWarn                         // Surface0 bg; Text + Yellow bold hotkey
	ChipDanger                       // Surface0 bg; Text + Red bold hotkey
	ChipSuccessFill                  // Green bg; AccentFg bold (dirty Save*)
	ChipWarnFill                     // Yellow bg; AccentFg bold (active attention filter / Task prompt)
	ChipDangerFill                   // Red bg; AccentFg bold (destructive Confirm / Override)
	ChipSecondary                    // M3 SecondaryContainer bg; OnSecondaryContainer bold (active nav pill / connected tab)
	ChipPrimaryTonal                 // M3 PrimaryContainer bg; OnPrimaryContainer bold (FAB / tonal CTA)
	ChipSuccessTonal                 // M3 TertiaryContainer bg; OnTertiaryContainer bold
	ChipErrorTonal                   // M3 ErrorContainer bg; OnErrorContainer bold
)

// HotkeyChip describes a bracket-free soft chip control with either:
//   - KeyHint: an explicit leading key mnemonic rendered beside Label on desktop dialogs
//     (e.g. "↵ Focus", "r Reply", "^r Reset", "esc Close"), automatically hidden on mobile; or
//   - HotkeyIdx: a btop-style highlighted hotkey grapheme inside Label (0-based grapheme index, -1 = none).
//
// When KeyHint is empty and CtrlPrefix is true with HotkeyIdx >= 0, a '^' Ctrl prefix is rendered
// right before the hotkey grapheme.
type HotkeyChip struct {
	Label      string
	KeyHint    string
	HotkeyIdx  int
	Tone       ChipTone
	Compact    bool // true omits outer 1-cell padding for ultra-narrow dividers
	CtrlPrefix bool
}

// modalChip applies desktop mnemonic visibility when rendering inside a modal
// so right-aligned callers computing chip.Width() match drawModalHotkeyChip exactly.
func modalChip(mg ModalGeometry, c HotkeyChip) HotkeyChip {
	if c.KeyHint != "" {
		if !mg.DesktopCtrl {
			c.KeyHint = ""
		}
		c.CtrlPrefix = false
		return c
	}
	if mg.DesktopCtrl && c.HotkeyIdx >= 0 {
		c.CtrlPrefix = true
	}
	return c
}

// Width returns the terminal cell width occupied by the rendered chip.
func (c HotkeyChip) Width() int {
	w := runewidth.StringWidth(c.Label)
	if c.KeyHint != "" {
		kw := runewidth.StringWidth(c.KeyHint)
		if w > 0 {
			w += kw + 1
		} else {
			w = kw
		}
	} else if c.CtrlPrefix && c.HotkeyIdx >= 0 {
		w++
	}
	if !c.Compact {
		w += 2
	}
	return w
}

func chipStyles(c HotkeyChip, pal config.Palette) (baseStyle, keyStyle tcell.Style) {
	hasKey := c.KeyHint != "" || c.HotkeyIdx >= 0
	switch c.Tone {
	case ChipActive:
		bg := pal.Surface1
		return tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true),
			tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
	case ChipPrimary:
		s := tcell.StyleDefault.Background(pal.Accent).Foreground(pal.AccentFg).Bold(true)
		if c.KeyHint != "" {
			return s, s.Underline(true)
		}
		return s, s
	case ChipFocused:
		s := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
		if c.KeyHint != "" {
			return s, s.Underline(true)
		}
		return s, s
	case ChipSuccess:
		bg := pal.Surface0
		return tcell.StyleDefault.Background(bg).Foreground(pal.Text),
			tcell.StyleDefault.Background(bg).Foreground(pal.Green).Bold(true)
	case ChipWarn:
		bg := pal.Surface0
		return tcell.StyleDefault.Background(bg).Foreground(pal.Text),
			tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true)
	case ChipDanger:
		bg := pal.Surface0
		return tcell.StyleDefault.Background(bg).Foreground(pal.Text),
			tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true)
	case ChipSuccessFill:
		s := tcell.StyleDefault.Background(pal.Green).Foreground(pal.AccentFg).Bold(true)
		if c.KeyHint != "" {
			return s, s.Underline(true)
		}
		return s, s
	case ChipWarnFill:
		s := tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true)
		if c.KeyHint != "" {
			return s, s.Underline(true)
		}
		return s, s
	case ChipDangerFill:
		s := tcell.StyleDefault.Background(pal.Red).Foreground(pal.AccentFg).Bold(true)
		if c.KeyHint != "" {
			return s, s.Underline(true)
		}
		return s, s
	case ChipSecondary:
		s := tcell.StyleDefault.Background(pal.SecondaryContainer).Foreground(pal.OnSecondaryContainer).Bold(true)
		if hasKey {
			return s, tcell.StyleDefault.Background(pal.SecondaryContainer).Foreground(pal.Accent).Bold(true)
		}
		return s, s
	case ChipPrimaryTonal:
		s := tcell.StyleDefault.Background(pal.PrimaryContainer).Foreground(pal.OnPrimaryContainer).Bold(true)
		if c.KeyHint != "" {
			return s, tcell.StyleDefault.Background(pal.PrimaryContainer).Foreground(pal.Accent).Bold(true)
		}
		return s, s
	case ChipSuccessTonal:
		s := tcell.StyleDefault.Background(pal.TertiaryContainer).Foreground(pal.OnTertiaryContainer).Bold(true)
		if c.KeyHint != "" {
			return s, tcell.StyleDefault.Background(pal.TertiaryContainer).Foreground(pal.Green).Bold(true)
		}
		return s, s
	case ChipErrorTonal:
		s := tcell.StyleDefault.Background(pal.ErrorContainer).Foreground(pal.OnErrorContainer).Bold(true)
		if hasKey {
			return s, tcell.StyleDefault.Background(pal.ErrorContainer).Foreground(pal.Red).Bold(true)
		}
		return s, s
	default: // ChipIdle
		bg := pal.SurfaceHigh
		if bg == tcell.ColorDefault {
			bg = pal.Surface0
		}
		if hasKey {
			return tcell.StyleDefault.Background(bg).Foreground(pal.Text),
				tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		}
		return tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true),
			tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true)
	}
}

// drawM3PillInto renders a Material 3 pill/chip into lb. When nerdCaps is true, outer 1-cell padding
// is rendered with Powerline rounded half-circles (...) blended cleanly into outerBg.
func drawM3PillInto(lb *lineBuf, colStart int, label string, pillBg, pillFg, outerBg tcell.Color, bold, nerdCaps bool) int {
	lw := runewidth.StringWidth(label)
	totalW := lw + 2
	if totalW <= 2 {
		return 0
	}
	innerStyle := tcell.StyleDefault.Background(pillBg).Foreground(pillFg)
	if bold {
		innerStyle = innerStyle.Bold(true)
	}
	if nerdCaps && pillBg != tcell.ColorDefault {
		capStyle := tcell.StyleDefault.Background(outerBg).Foreground(pillBg)
		lb.setRune(colStart, '\ue0b6', capStyle)
		lb.fillRange(colStart+1, lw, " ", innerStyle)
		lb.drawText(colStart+1, lw, label, innerStyle)
		lb.setRune(colStart+1+lw, '\ue0b4', capStyle)
		return totalW
	}
	lb.fillRange(colStart, totalW, " ", innerStyle)
	lb.drawText(colStart+1, lw, label, innerStyle)
	return totalW
}

// dimScreenScrim applies a fast Material 3 scrim pass over screen cells before rendering a
// modal dialog or bottom sheet, giving crisp visual depth without ASCII drop shadows.
func dimScreenScrim(screen tcell.Screen, full layout.Rect, pal config.Palette) {
	if screen == nil || full.Empty() || pal.Name == "terminal" {
		return
	}
	for y := full.Y; y < full.Y+full.H; y++ {
		for x := full.X; x < full.X+full.W; x++ {
			str, style, width := screen.Get(x, y)
			if width == 0 {
				continue
			}
			fg, bg, attrs := style.Decompose()
			if bg == tcell.ColorDefault {
				bg = pal.SurfaceLowest
			}
			if fg == tcell.ColorDefault {
				fg = pal.Text
			}
			dimBg := config.DimColor(bg, 0.50, pal.IsLight)
			dimFg := config.DimColor(fg, 0.58, pal.IsLight)
			newStyle := tcell.StyleDefault.Background(dimBg).Foreground(dimFg).Attributes(attrs &^ tcell.AttrBold)
			if str == "" {
				str = " "
			}
			screen.Put(x, y, str, newStyle)
			if width > 1 {
				x += width - 1
			}
		}
	}
}

// drawHotkeyChipInto renders a HotkeyChip into a single-pass lineBuf starting at colStart
// and returns the cell width rendered.
func drawHotkeyChipInto(lb *lineBuf, colStart int, c HotkeyChip, pal config.Palette) int {
	w := c.Width()
	if w <= 0 {
		return 0
	}
	baseStyle, keyStyle := chipStyles(c, pal)
	lb.fillRange(colStart, w, " ", baseStyle)

	col := colStart
	if !c.Compact {
		col++
	}
	endCol := colStart + w
	if !c.Compact {
		endCol--
	}
	if c.KeyHint != "" {
		rest := c.KeyHint
		st := -1
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := runewidth.StringWidth(g)
			if rw <= 0 {
				continue
			}
			if col+rw > endCol {
				break
			}
			lb.setCluster(col, g, rw, keyStyle)
			col += rw
		}
		if c.Label != "" && col < endCol {
			col++
		}
		rest = c.Label
		st = -1
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := runewidth.StringWidth(g)
			if rw <= 0 {
				continue
			}
			if col+rw > endCol {
				break
			}
			lb.setCluster(col, g, rw, baseStyle)
			col += rw
		}
		return w
	}
	gIdx := 0
	rest := c.Label
	state := -1
	for len(rest) > 0 {
		var g string
		g, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		rw := runewidth.StringWidth(g)
		if rw <= 0 {
			continue
		}
		if c.CtrlPrefix && gIdx == c.HotkeyIdx {
			if col+1 > endCol {
				break
			}
			lb.setRune(col, '^', keyStyle)
			col++
		}
		if col+rw > endCol {
			break
		}
		st := baseStyle
		if gIdx == c.HotkeyIdx {
			st = keyStyle
		}
		lb.setCluster(col, g, rw, st)
		col += rw
		gIdx++
	}
	return w
}

// drawModalHotkeyChip renders a HotkeyChip onto screen, appends its hit target to mg,
// and returns the rendered cell width (or 0 if it does not fit before maxX).
func drawModalHotkeyChip(
	screen tcell.Screen,
	x, y, maxX int,
	c HotkeyChip,
	pal config.Palette,
	id string,
	mg *ModalGeometry,
) int {
	if mg != nil {
		c = modalChip(*mg, c)
	}
	w := c.Width()
	if w <= 0 || x+w > maxX {
		return 0
	}
	baseStyle, keyStyle := chipStyles(c, pal)
	fillRect(screen, layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', baseStyle)

	col := x
	if !c.Compact {
		col++
	}
	endCol := x + w
	if !c.Compact {
		endCol--
	}
	if c.KeyHint != "" {
		rest := c.KeyHint
		st := -1
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := runewidth.StringWidth(g)
			if rw <= 0 {
				continue
			}
			if col+rw > endCol {
				break
			}
			putCluster(screen, col, y, g, rw, keyStyle)
			col += rw
		}
		if c.Label != "" && col < endCol {
			col++
		}
		rest = c.Label
		st = -1
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := runewidth.StringWidth(g)
			if rw <= 0 {
				continue
			}
			if col+rw > endCol {
				break
			}
			putCluster(screen, col, y, g, rw, baseStyle)
			col += rw
		}
	} else {
		gIdx := 0
		rest := c.Label
		state := -1
		for len(rest) > 0 {
			var g string
			g, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
			rw := runewidth.StringWidth(g)
			if rw <= 0 {
				continue
			}
			if c.CtrlPrefix && gIdx == c.HotkeyIdx {
				if col+1 > endCol {
					break
				}
				screen.Put(col, y, "^", keyStyle)
				col++
			}
			if col+rw > endCol {
				break
			}
			st := baseStyle
			if gIdx == c.HotkeyIdx {
				st = keyStyle
			}
			putCluster(screen, col, y, g, rw, st)
			col += rw
			gIdx++
		}
	}
	if mg != nil && id != "" {
		mg.Buttons = append(mg.Buttons, ModalButtonHit{
			ID:   id,
			Rect: layout.Rect{X: x, Y: y, W: w, H: 1},
		})
	}
	return w
}
