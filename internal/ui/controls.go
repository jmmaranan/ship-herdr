package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

// ChipTone defines the unified Option D (btop hotkey-accented soft chip) visual ramp
// shared across top-bar buttons, Spaces/Code panel chrome, detail action bars, and modals.
type ChipTone int

const (
	ChipIdle ChipTone = iota // Surface0 bg; Text + Accent hotkey (if HotkeyIdx >= 0) or Subtext0 glyph
	ChipActive               // Surface1 bg; bold Text + Accent hotkey (open / toggled-on state)
	ChipPrimary              // Accent bg; AccentFg bold (modal CTA / active segmented pill)
	ChipFocused              // Focus bg; FocusFg bold (currently focused panel/tab)
	ChipSuccess              // Surface0 bg; Text + Green bold hotkey
	ChipWarn                 // Surface0 bg; Text + Yellow bold hotkey
	ChipDanger               // Surface0 bg; Text + Red bold hotkey
	ChipSuccessFill          // Green bg; AccentFg bold (dirty Save*)
	ChipWarnFill             // Yellow bg; AccentFg bold (active attention filter / Task prompt)
	ChipDangerFill           // Red bg; AccentFg bold (destructive Confirm / Override)
)

// HotkeyChip describes a bracket-free soft chip control with an optional btop-style
// highlighted hotkey rune at HotkeyIdx (0-based rune index into Label, -1 = none).
type HotkeyChip struct {
	Label     string
	HotkeyIdx int
	Tone      ChipTone
	Compact   bool // true omits outer 1-cell padding for ultra-narrow dividers
}

// Width returns the terminal cell width occupied by the rendered chip.
func (c HotkeyChip) Width() int {
	w := runewidth.StringWidth(c.Label)
	if !c.Compact {
		w += 2
	}
	return w
}

func chipStyles(c HotkeyChip, pal config.Palette) (baseStyle, keyStyle tcell.Style) {
	switch c.Tone {
	case ChipActive:
		bg := pal.Surface1
		return tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true),
			tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
	case ChipPrimary:
		s := tcell.StyleDefault.Background(pal.Accent).Foreground(pal.AccentFg).Bold(true)
		return s, s
	case ChipFocused:
		s := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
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
		return s, s
	case ChipWarnFill:
		s := tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true)
		return s, s
	case ChipDangerFill:
		s := tcell.StyleDefault.Background(pal.Red).Foreground(pal.AccentFg).Bold(true)
		return s, s
	default: // ChipIdle
		bg := pal.Surface0
		if c.HotkeyIdx >= 0 {
			return tcell.StyleDefault.Background(bg).Foreground(pal.Text),
				tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		}
		return tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true),
			tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true)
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
	rIdx := 0
	for _, r := range c.Label {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > endCol {
			break
		}
		st := baseStyle
		if rIdx == c.HotkeyIdx {
			st = keyStyle
		}
		lb.setRune(col, r, st)
		col += rw
		rIdx++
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
	rIdx := 0
	for _, r := range c.Label {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > endCol {
			break
		}
		st := baseStyle
		if rIdx == c.HotkeyIdx {
			st = keyStyle
		}
		screen.SetContent(col, y, r, nil, st)
		col += rw
		rIdx++
	}
	if mg != nil && id != "" {
		mg.Buttons = append(mg.Buttons, ModalButtonHit{
			ID:   id,
			Rect: layout.Rect{X: x, Y: y, W: w, H: 1},
		})
	}
	return w
}
