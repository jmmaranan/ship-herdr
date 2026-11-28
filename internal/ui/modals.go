package ui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// RenderModal renders whichever modal overlay is active, returning the hardware cursor
// position (x, y, visible) if the modal has an active text prompt plus its clickable geometry.
func RenderModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	km *config.Keymap,
) (curX, curY int, curVisible bool, mg ModalGeometry) {
	m := st.Modal
	if m == nil || m.Kind == state.ModalNone {
		return 0, 0, false, ModalGeometry{}
	}
	switch m.Kind {
	case state.ModalNavigator:
		return renderNavigatorModal(screen, full, st, m, cfg, pal)
	case state.ModalHelp:
		return renderHelpModal(screen, full, m, pal, km)
	case state.ModalSettings:
		return renderSettingsModal(screen, full, m, cfg, pal)
	case state.ModalInput:
		return renderInputModal(screen, full, m, pal)
	case state.ModalConfirm:
		mg = renderConfirmModal(screen, full, m, pal)
		return 0, 0, false, mg
	case state.ModalMachines:
		mg = renderMachinesModal(screen, full, st, m, pal)
		return 0, 0, false, mg
	case state.ModalTemplates:
		mg = renderTemplatesModal(screen, full, st, m, pal)
		return 0, 0, false, mg
	case state.ModalLauncher:
		return renderLauncherModal(screen, full, st, m, cfg, pal)
	case state.ModalPalette:
		return renderPaletteModal(screen, full, m, pal)
	case state.ModalNotifications:
		return renderNotificationsModal(screen, full, st, m, cfg, pal)
	case state.ModalPaneTransfer:
		return renderPaneTransferModal(screen, full, st, m, cfg, pal)
	case state.ModalAgentPeek:
		mg = renderAgentPeekModal(screen, full, st, m, cfg, pal)
		return 0, 0, false, mg
	}
	return 0, 0, false, ModalGeometry{}
}

func centeredRect(full layout.Rect, maxW, maxH int) layout.Rect {
	hMargin := 6
	if full.W <= 36 {
		hMargin = 0
	} else if full.W <= 68 {
		hMargin = 2
	}
	vMargin := 4
	if full.H <= 14 {
		vMargin = 0
	} else if full.H <= 24 {
		vMargin = 2
	}
	w := full.W - hMargin
	if w > maxW {
		w = maxW
	}
	if w < 24 {
		w = minInt(full.W, 24)
	}
	h := full.H - vMargin
	if h > maxH {
		h = maxH
	}
	if h < 7 {
		h = minInt(full.H, 7)
	}
	return layout.Rect{
		X: full.X + (full.W-w)/2,
		Y: full.Y + (full.H-h)/2,
		W: w,
		H: h,
	}
}

func modalFooter(boxW int, wide, compact string) string {
	if boxW < 64 && compact != "" {
		return compact
	}
	return wide
}

func drawBox(screen tcell.Screen, r layout.Rect, title, footer string, pal config.Palette) (layout.Rect, ModalGeometry) {
	mg := ModalGeometry{Box: r}
	bg := pal.PanelBg
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent)
	fillStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	fillRect(screen, r, ' ', fillStyle)

	if r.W < 2 || r.H < 2 {
		return r, mg
	}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W-1, r.Y+r.H-1
	screen.SetContent(x0, y0, '╭', nil, borderStyle)
	screen.SetContent(x1, y0, '╮', nil, borderStyle)
	screen.SetContent(x0, y1, '╰', nil, borderStyle)
	screen.SetContent(x1, y1, '╯', nil, borderStyle)
	for x := x0 + 1; x < x1; x++ {
		screen.SetContent(x, y0, '─', nil, borderStyle)
		screen.SetContent(x, y1, '─', nil, borderStyle)
	}
	for y := y0 + 1; y < y1; y++ {
		screen.SetContent(x0, y, '│', nil, borderStyle)
		screen.SetContent(x1, y, '│', nil, borderStyle)
	}
	closeReserve := 0
	if r.W >= 16 {
		closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
		if cw := drawModalHotkeyChip(screen, x1-closeChip.Width(), y0, x1, closeChip, pal, "close", &mg); cw > 0 {
			closeReserve = cw + 1
		}
	}
	if title != "" {
		t := " " + title + " "
		maxTitleW := r.W - 4 - closeReserve
		if maxTitleW > 0 {
			drawText(screen, x0+2, y0, maxTitleW, t, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}
	if footer != "" {
		f := " " + footer + " "
		drawText(screen, x0+2, y1, r.W-4, f, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	return layout.Rect{X: x0 + 1, Y: y0 + 1, W: r.W - 2, H: r.H - 2}, mg
}

func renderPaneTransferModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	mode := m.Extra
	if mode != "join" {
		mode = "move"
	}
	title := m.Title
	if title == "" {
		if mode == "join" {
			title = "Join Pane Into Current Tab"
		} else {
			title = "Move Pane"
		}
	}
	splitLabel := "vertical"
	if m.LaunchTarget == "horizontal" {
		splitLabel = "horizontal"
	}
	box := centeredRect(full, 78, 24)
	footer := modalFooter(box.W, "↑↓ move  tab split:"+splitLabel+"  enter/click apply  esc close", "↑↓ · tab dir · enter · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg

	// Prompt line with clickable split-direction toggle chip on the right.
	dirChip := HotkeyChip{Label: "split: " + splitLabel, HotkeyIdx: -1, Tone: ChipActive}
	chipW := dirChip.Width()
	queryRight := inner.X + inner.W - 1
	if inner.W >= chipW+14 {
		cx := inner.X + inner.W - chipW
		drawModalHotkeyChip(screen, cx, inner.Y, inner.X+inner.W, dirChip, pal, "pane:split_dir", &mg)
		queryRight = cx - 2
	}
	promptPrefix := " › "
	drawText(screen, inner.X, inner.Y, 3, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	maxQ := queryRight - (inner.X + 3)
	if maxQ > 0 {
		drawText(screen, inner.X+3, inner.Y, maxQ, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX > queryRight {
		curX = queryRight
	}
	if curX < inner.X+3 {
		curX = inner.X + 3
	}
	curY := inner.Y

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	items := st.BuildPaneTransferItems(mode, m.Query)
	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, curY, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+listH {
		top = sel - listH + 1
	}
	if top > len(items)-listH {
		top = len(items) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching targets", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, curY, true, mg
	}

	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 1

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		screen.SetContent(x, y, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		if it.HasProgram {
			if icon := it.Program.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				screen.SetContent(x, y, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
				x += 2
			}
		}

		kindW := 5
		kindTag := fmt.Sprintf("%-4s", it.Kind)
		switch it.Kind {
		case "break":
			kindTag = "brk "
		case "workspace":
			kindTag = "ws  "
		case "tab":
			kindTag = "tab "
		case "pane":
			kindTag = "pane"
		}
		if inner.W < 46 {
			kindW = 3
			kindTag = strings.TrimSpace(kindTag)
			if len(kindTag) > 2 {
				kindTag = kindTag[:2]
			}
		}
		drawText(screen, x, y, kindW, kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		x += kindW

		rem := inner.X + inner.W - x - 1
		if rem > 0 {
			lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
			if idx == sel {
				lblStyle = lblStyle.Bold(true)
			}
			lblW := runewidth.StringWidth(it.Label)
			drawText(screen, x, y, rem, it.Label, lblStyle)
			if it.Sublabel != "" && rem-lblW > 3 {
				subX := x + lblW + 2
				subMax := inner.X + inner.W - subX - 1
				if subMax > 0 {
					drawText(screen, subX, y, subMax, it.Sublabel, tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
				}
			}
		}
	}
	return curX, curY, true, mg
}

func renderNavigatorModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 78, 24)
	inner, mg := drawBox(screen, box, "Session Navigator", modalFooter(box.W, "↑↓ move  enter/click jump  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	// Prompt line.
	promptPrefix := " › "
	drawText(screen, inner.X, inner.Y, 3, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}
	curY := inner.Y

	// Rule line.
	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	items := st.BuildNavigatorItems(m.Query)
	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, curY, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+listH {
		top = sel - listH + 1
	}
	if top > len(items)-listH {
		top = len(items) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matches", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, curY, true, mg
	}

	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 1

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		screen.SetContent(x, y, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		if it.HasProgram {
			if icon := it.Program.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				screen.SetContent(x, y, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
				x += 2
			}
		}

		kindW := 5
		kindTag := fmt.Sprintf("%-4s", it.Kind)
		if inner.W < 46 {
			kindW = 3
			switch it.Kind {
			case "workspace":
				kindTag = "ws"
			case "terminal":
				kindTag = "lv"
			default:
				kindTag = "pn"
			}
		} else if it.Kind == "workspace" {
			kindTag = "ws  "
		} else if it.Kind == "terminal" {
			kindTag = "live"
		}
		drawText(screen, x, y, kindW, kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve))
		x += kindW

		sub := ""
		if it.Sublabel != "" {
			sub = "  " + it.Sublabel
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		lw := runewidth.StringWidth(it.Label)
		avail := inner.X + inner.W - x - 1
		drawText(screen, x, y, avail, it.Label, lblStyle)
		if sub != "" && lw < avail {
			drawText(screen, x+lw, y, avail-lw, sub, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		}
	}

	return curX, curY, true, mg
}

// HelpDisplayLine represents one row (section header or bindable action) in the Keybindings modal.
type HelpDisplayLine struct {
	Header     bool
	Title      string
	EntryIndex int
	Entry      config.HelpEntry
}

// BuildHelpDisplay builds the filtered display lines and flat selectable entries for ModalHelp.
func BuildHelpDisplay(km *config.Keymap, query string) ([]HelpDisplayLine, []config.HelpEntry) {
	groups := config.FilterHelpGroups(km.HelpGroups(), query)
	var lines []HelpDisplayLine
	var entries []config.HelpEntry
	for _, g := range groups {
		lines = append(lines, HelpDisplayLine{Header: true, Title: strings.ToUpper(g.Title), EntryIndex: -1})
		for _, e := range g.Entries {
			idx := len(entries)
			entries = append(entries, e)
			lines = append(lines, HelpDisplayLine{EntryIndex: idx, Entry: e})
		}
	}
	return lines, entries
}

func renderHelpModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
	km *config.Keymap,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 84, 28)
	title := "Keybindings"
	if m.KeysDirty {
		title = "Keybindings *"
	}
	footer := modalFooter(box.W, "type to filter  ↑↓ select  enter rebind  ctrl+r reset  ctrl+s save  esc close", "/ filter · enter rebind · ^s save · esc")
	if m.CaptureKey {
		if m.PendingSpec != "" {
			footer = modalFooter(box.W, "enter override conflict  esc cancel", "enter override · esc")
		} else {
			footer = modalFooter(box.W, "press new key  ctrl+d direct  backspace unbind  esc cancel", "press key · esc cancel")
		}
	}
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if m.Query == "" {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, "filter keybindings…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	lines, entries := BuildHelpDisplay(km, m.Query)
	actionBarH := 0
	if inner.H >= 6 {
		actionBarH = 2 // rule + action/capture bar
	}
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH < 0 {
		listH = 0
	}

	sel := m.Selected
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	if sel < 0 {
		sel = 0
	}
	m.Selected = sel

	selLine := -1
	for i, ln := range lines {
		if !ln.Header && ln.EntryIndex == sel {
			selLine = i
			break
		}
	}
	top := m.Scroll
	if selLine >= 0 && listH > 0 {
		if selLine < top {
			top = selLine
			// Keep section header directly above the first item visible when possible.
			if top > 0 && lines[top-1].Header {
				top--
			}
		}
		if selLine >= top+listH {
			top = selLine - listH + 1
		}
	}
	if top > len(lines)-listH {
		top = len(lines) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	keyColW := 28
	if inner.W < 64 {
		keyColW = maxInt(10, minInt(22, inner.W*2/5))
	}
	for row := 0; row < listH && top+row < len(lines); row++ {
		ln := lines[top+row]
		y := listY + row
		if ln.Header {
			drawText(screen, inner.X+1, y, inner.W-2, ln.Title, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			continue
		}
		isSel := ln.EntryIndex == sel
		rowBg := bg
		if isSel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: ln.EntryIndex, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if isSel {
			screen.SetContent(inner.X, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}
		keyStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow)
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if isSel {
			keyStyle = keyStyle.Bold(true)
			lblStyle = lblStyle.Bold(true)
		}
		drawText(screen, inner.X+2, y, keyColW, ln.Entry.Keys, keyStyle)
		rightW := inner.W - keyColW - 4
		if rightW > 0 {
			drawText(screen, inner.X+2+keyColW+1, y, rightW, ln.Entry.Label, lblStyle)
		}
	}

	if actionBarH == 2 {
		ruleY := inner.Y + inner.H - 2
		barY := inner.Y + inner.H - 1
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
		maxX := inner.X + inner.W
		if m.CaptureKey {
			if m.PendingSpec != "" {
				// Conflict override prompt.
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				// Place Override / Cancel chips on the right, conflict message on the left.
				cancelW := runewidth.StringWidth(" Cancel ")
				overW := runewidth.StringWidth(" Override ")
				btnStart := maxX - cancelW - overW - 2
				if btnStart < inner.X+10 {
					btnStart = inner.X + 10
				}
				msg := fmt.Sprintf(" %s conflicts with %s", m.PendingSpec, m.ConflictSummary)
				drawText(screen, inner.X, barY, btnStart-inner.X-1, msg, tcell.StyleDefault.Background(barBg).Foreground(pal.Yellow).Bold(true))
				bx := btnStart
				bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Override", HotkeyIdx: 0, Tone: ChipDangerFill}, pal, "override", &mg)
				bx++
				drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle}, pal, "cancel", &mg)
			} else {
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				modeTag := "prefix+KEY"
				if m.CaptureField == "prefix" {
					modeTag = "direct"
				} else if m.CaptureDirect {
					modeTag = "direct"
				}
				cancelW := (HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle}).Width()
				directW := 0
				if m.CaptureField != "prefix" && inner.W >= 44 {
					directW = (HotkeyChip{Label: "Direct", HotkeyIdx: 0, Tone: ChipIdle}).Width() + 1
				}
				btnStart := maxX - cancelW - directW - 1
				prompt := fmt.Sprintf(" Press key for %s (%s)…", m.CaptureLabel, modeTag)
				drawText(screen, inner.X, barY, maxInt(4, btnStart-inner.X-1), prompt, tcell.StyleDefault.Background(barBg).Foreground(pal.Accent).Bold(true))
				bx := btnStart
				if directW > 0 {
					dTone := ChipIdle
					if m.CaptureDirect {
						dTone = ChipPrimary
					}
					bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Direct", HotkeyIdx: 0, Tone: dTone}, pal, "toggle_direct", &mg)
					bx++
				}
				drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle}, pal, "cancel", &mg)
			}
			return 0, 0, false, mg
		}

		// Standard action chips: Rebind, Reset, Save / Save*
		bx := inner.X + 1
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Rebind", HotkeyIdx: 0, Tone: ChipPrimary}, pal, "rebind", &mg)
		bx++
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Reset", HotkeyIdx: 0, Tone: ChipIdle}, pal, "reset", &mg)
		bx++
		saveChip := HotkeyChip{Label: "Save", HotkeyIdx: 0, Tone: ChipSuccess}
		if m.KeysDirty {
			saveChip = HotkeyChip{Label: "Save*", HotkeyIdx: 0, Tone: ChipSuccessFill}
		}
		drawModalHotkeyChip(screen, bx, barY, maxX, saveChip, pal, "save", &mg)
	}
	return curX, inner.Y, true, mg
}

// SettingsRow lists one editable row in the interactive Settings modal.
type SettingsRow struct {
	Key   string
	Label string
	Value string
}

func BuildSettingsRows(cfg config.Config) []SettingsRow {
	boolStr := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	return []SettingsRow{
		{"theme", "Theme", cfg.Theme},
		{"focus_color", "Focus color", cfg.FocusColor},
		{"icon_style", "Agent icons", cfg.IconStyle},
		{"status_indicators", "Status indicators", cfg.StatusIndicators},
		{"animate_spinner", "Working spinner", boolStr(cfg.AnimateSpinner)},
		{"notifications", "Desktop alerts", cfg.Notifications},
		{"bell_on_alert", "Alert bell", boolStr(cfg.BellOnAlert)},
		{"layout_mode", "Layout mode", cfg.LayoutMode},
		{"panel_orientation", "Panel orientation", cfg.PanelOrientation},
		{"panel_swapped", "Swap panel sides", boolStr(cfg.PanelSwapped)},
		{"sidebar_panel_mode", "Spaces panel layout", cfg.SidebarPanelMode},
		{"drawer_panel_mode", "Code panel layout", cfg.DrawerPanelMode},
		{"sidebar_visible", "Spaces panel visible", boolStr(cfg.SidebarVisible)},
		{"sidebar_width", "Sidebar width", fmt.Sprintf("%d cols", cfg.SidebarWidth)},
		{"sidebar_group_by", "Sidebar group", cfg.SidebarGroupBy},
		{"sidebar_sort_by", "Sidebar sort", cfg.SidebarSortBy},
		{"sidebar_sort_dir", "Sort order", cfg.SidebarSortDir},
		{"sidebar_attention_only", "Attention filter", boolStr(cfg.SidebarAttentionOnly)},
		{"show_tab_bar", "Tab bar", boolStr(cfg.ShowTabBar)},
		{"show_status_bar", "Status bar", boolStr(cfg.ShowStatusBar)},
		{"mouse", "Mouse support", boolStr(cfg.Mouse)},
		{"confirm_close", "Confirm before close", boolStr(cfg.ConfirmClose)},
		{"keep_terminals", "Keep terminals on loss (--keep)", boolStr(cfg.KeepTerminals)},
		{"scrollback_lines", "Scrollback buffer", fmt.Sprintf("%d lines", cfg.ScrollbackLines)},
		{"keybindings", "Keybindings", "edit ›"},
		{"save", "Save config to disk", config.DefaultConfigPath()},
	}
}

func renderSettingsModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 68, 28)
	inner, mg := drawBox(screen, box, "Settings", modalFooter(box.W, "↑↓ select  ←→/enter/tap change  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	rows := BuildSettingsRows(cfg)
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+inner.H {
		top = sel - inner.H + 1
	}
	if top > len(rows)-inner.H {
		top = len(rows) - inner.H
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	for row := 0; row < inner.H && top+row < len(rows); row++ {
		i := top + row
		r := rows[i]
		y := inner.Y + row
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if i == sel {
			lblStyle = lblStyle.Bold(true)
			screen.SetContent(inner.X, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}

		valText := r.Value
		valStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent)
		if r.Key == "focus_color" {
			valText = "● " + r.Value
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
		} else if r.Key == "save" {
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Green).Bold(true)
		} else if r.Key == "keybindings" {
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true)
		}
		maxValW := maxInt(8, inner.W*45/100)
		vw := minInt(runewidth.StringWidth(valText), maxValW)
		lblW := maxInt(6, inner.W-vw-4)
		drawText(screen, inner.X+2, y, lblW, r.Label, lblStyle)
		vx := inner.X + inner.W - vw - 1
		if vx < inner.X+2+lblW+1 {
			vx = inner.X + 2 + lblW + 1
		}
		if availVal := inner.X + inner.W - vx - 1; availVal > 0 {
			drawText(screen, vx, y, availVal, valText, valStyle)
		}
	}
	return 0, 0, false, mg
}

func renderInputModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 66, 8)
	inner, mg := drawBox(screen, box, m.Title, modalFooter(box.W, "enter confirm  esc cancel", "enter ok · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	if m.Prompt != "" {
		drawText(screen, inner.X+1, inner.Y, inner.W-2, m.Prompt, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	}
	fieldY := inner.Y + 2
	if fieldY >= inner.Y+inner.H {
		fieldY = inner.Y
	}
	fillRect(screen, layout.Rect{X: inner.X + 1, Y: fieldY, W: inner.W - 2, H: 1}, ' ', tcell.StyleDefault.Background(pal.Surface0))
	drawText(screen, inner.X+2, fieldY, inner.W-4, m.Query, tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Text))
	curX := inner.X + 2 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W-1 {
		curX = inner.X + inner.W - 2
	}
	if inner.H >= 5 {
		btnY := inner.Y + inner.H - 1
		okChip := HotkeyChip{Label: "OK", HotkeyIdx: 0, Tone: ChipPrimary}
		cancelChip := HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle}
		bx := inner.X + inner.W - cancelChip.Width() - okChip.Width() - 2
		if bx < inner.X+1 {
			bx = inner.X + 1
		}
		bx += drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, okChip, pal, "ok", &mg)
		bx++
		drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, cancelChip, pal, "cancel", &mg)
	}
	return curX, fieldY, true, mg
}

func renderConfirmModal(screen tcell.Screen, full layout.Rect, m *state.ModalState, pal config.Palette) ModalGeometry {
	box := centeredRect(full, 58, 8)
	inner, mg := drawBox(screen, box, m.Title, modalFooter(box.W, "y / enter confirm  n / esc cancel", "y/enter · n/esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := pal.PanelBg
	avail := inner.W - 4
	if avail < 8 {
		avail = inner.W - 2
	}
	msgRows := maxInt(1, inner.H-2)
	lines := wrapTextLines(m.ConfirmMessage, avail, msgRows)
	startY := inner.Y
	if len(lines) == 1 && msgRows >= 3 {
		startY = inner.Y + 1
	}
	x := inner.X + 2
	if inner.W < 24 {
		x = inner.X + 1
	}
	for i, line := range lines {
		if startY+i >= inner.Y+msgRows {
			break
		}
		drawText(screen, x, startY+i, inner.X+inner.W-x-1, line, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
	if inner.H >= 3 {
		btnY := inner.Y + inner.H - 1
		confirmChip := HotkeyChip{Label: "Confirm", HotkeyIdx: 0, Tone: ChipDangerFill}
		cancelChip := HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle}
		bx := inner.X + inner.W - cancelChip.Width() - confirmChip.Width() - 2
		if bx < inner.X+1 {
			bx = inner.X + 1
		}
		bx += drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, confirmChip, pal, "confirm", &mg)
		bx++
		drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, cancelChip, pal, "cancel", &mg)
	}
	return mg
}

func wrapTextLines(s string, maxW, maxLines int) []string {
	if maxW <= 0 || maxLines <= 0 {
		return nil
	}
	if runewidth.StringWidth(s) <= maxW || maxLines == 1 {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return nil
	}
	var out []string
	cur := words[0]
	for _, w := range words[1:] {
		if runewidth.StringWidth(cur)+1+runewidth.StringWidth(w) <= maxW {
			cur += " " + w
			continue
		}
		out = append(out, cur)
		cur = w
		if len(out) == maxLines-1 {
			break
		}
	}
	if len(out) < maxLines {
		// Append any remaining words onto the last line so drawText can ellipsize cleanly.
		used := 0
		for _, ln := range out {
			used += len(strings.Fields(ln))
		}
		if used < len(words) {
			out = append(out, strings.Join(words[used:], " "))
		}
	}
	return out
}

func renderMachinesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) ModalGeometry {
	box := centeredRect(full, 74, 20)
	inner, mg := drawBox(screen, box, "Machines (Local & SSH)", modalFooter(box.W, "enter open workspace  a add  c reconnect  d remove  esc close", "tap/enter · a/c/d · esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := pal.PanelBg

	type row struct {
		name  string
		state string
		info  string
	}
	rows := []row{{
		name:  "local (" + st.CoreInfo.Name + ")",
		state: "connected",
		info:  "this machine · hc " + st.CoreVersion,
	}}
	for _, mc := range st.Machines {
		stLabel := mc.State
		if stLabel == "" {
			stLabel = mc.Line
		}
		if stLabel == "" {
			stLabel = "configured"
		}
		info := mc.Target
		if mc.Error != "" {
			info = mc.Error
		}
		rows = append(rows, row{name: mc.Name, state: stLabel, info: info})
	}

	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	m.Selected = sel

	actionBarH := 0
	if inner.H >= 5 {
		actionBarH = 2
	}
	listH := inner.H - actionBarH
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if listH > 0 && sel >= top+listH {
		top = sel - listH + 1
	}
	if top > len(rows)-listH {
		top = len(rows) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	for ri := 0; ri < listH && top+ri < len(rows); ri++ {
		i := top + ri
		r := rows[i]
		y := inner.Y + ri
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		dotCol := pal.Green
		if strings.Contains(strings.ToLower(r.state), "fail") || strings.Contains(strings.ToLower(r.state), "lost") {
			dotCol = pal.Red
		} else if strings.Contains(strings.ToLower(r.state), "connect") && r.state != "connected" {
			dotCol = pal.Yellow
		}
		screen.SetContent(inner.X+1, y, '●', nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))

		if inner.W >= 58 {
			nameW := minInt(22, maxInt(12, inner.W*32/100))
			stateW := 12
			nameX := inner.X + 3
			stateX := nameX + nameW + 1
			infoX := stateX + stateW + 1
			infoW := inner.X + inner.W - infoX - 1
			drawText(screen, nameX, y, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			drawText(screen, stateX, y, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			if infoW > 0 {
				drawText(screen, infoX, y, infoW, r.info, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		} else {
			// Compact narrow layout: name on left, right-aligned status badge.
			stateW := minInt(runewidth.StringWidth(r.state), maxInt(6, inner.W/3))
			nameW := inner.W - stateW - 5
			if nameW > 0 {
				drawText(screen, inner.X+3, y, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			}
			if stateW > 0 {
				drawText(screen, inner.X+inner.W-stateW-1, y, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			}
		}
	}

	if actionBarH == 2 {
		ruleY := inner.Y + inner.H - 2
		barY := inner.Y + inner.H - 1
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
		maxX := inner.X + inner.W
		bx := inner.X + 1
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Open", HotkeyIdx: 0, Tone: ChipPrimary}, pal, "open", &mg)
		bx++
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Add", HotkeyIdx: 0, Tone: ChipIdle}, pal, "add", &mg)
		if sel > 0 {
			bx++
			reconnChip := HotkeyChip{Label: "Reconnect", HotkeyIdx: 2, Tone: ChipWarn}
			remChip := HotkeyChip{Label: "Delete", HotkeyIdx: 0, Tone: ChipDanger}
			if inner.W < 46 {
				reconnChip = HotkeyChip{Label: "Conn", HotkeyIdx: 0, Tone: ChipWarn}
				remChip = HotkeyChip{Label: "Del", HotkeyIdx: 0, Tone: ChipDanger}
			}
			bx += drawModalHotkeyChip(screen, bx, barY, maxX, reconnChip, pal, "reconnect", &mg)
			bx++
			drawModalHotkeyChip(screen, bx, barY, maxX, remChip, pal, "remove", &mg)
		}
	}
	return mg
}

func renderTemplatesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) ModalGeometry {
	box := centeredRect(full, 74, 20)
	inner, mg := drawBox(screen, box, "Agent Templates", modalFooter(box.W, "↑↓ select  enter/tap launch  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := pal.PanelBg
	if len(st.Templates) == 0 {
		drawText(screen, inner.X+2, inner.Y+1, inner.W-4, "No templates found in ~/.config/herdr-core/templates/", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return mg
	}
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(st.Templates) {
		sel = len(st.Templates) - 1
	}
	m.Selected = sel
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+inner.H {
		top = sel - inner.H + 1
	}
	if top > len(st.Templates)-inner.H {
		top = len(st.Templates) - inner.H
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	nameW := minInt(22, maxInt(10, inner.W*38/100))
	for ri := 0; ri < inner.H && top+ri < len(st.Templates); ri++ {
		i := top + ri
		tpl := st.Templates[i]
		y := inner.Y + ri
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		drawText(screen, inner.X+2, y, nameW, tpl.Name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(i == sel))
		desc := tpl.Description
		if desc == "" {
			desc = tpl.Command
		}
		descX := inner.X + 2 + nameW + 1
		descW := inner.X + inner.W - descX - 1
		if descW > 2 {
			drawText(screen, descX, y, descW, desc, tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
		}
	}
	return mg
}

func renderLauncherModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	title := "Launch Agent / Terminal"
	if ws := st.CurrentWorkspace(); ws != nil && ws.Machine != "" {
		title += " @" + ws.Machine
	}
	box := centeredRect(full, 76, 23)
	footer := modalFooter(box.W, "1-9/enter/tap launch  ctrl+v split-v  ctrl+s split-h  tab +prompt  esc close", "1-9/tap · tab prompt · esc")
	if m.PromptMode {
		footer = modalFooter(box.W, "enter launch tab  ctrl+v split-v  ctrl+s split-h  tab/esc back", "enter · ^v/^s · esc")
	}
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg

	// Top input line: filter query OR optional initial task prompt.
	var promptPrefix, promptText string
	if m.PromptMode {
		promptPrefix = " Task › "
		promptText = m.TaskPrompt
	} else {
		promptPrefix = " › "
		promptText = m.Query
	}
	pw := runewidth.StringWidth(promptPrefix)
	drawText(screen, inner.X, inner.Y, pw, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if promptText == "" && !m.PromptMode {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "filter agents, templates, or press 1-9…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else if promptText == "" && m.PromptMode {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "optional initial prompt for "+m.Extra+"…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, promptText, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + pw + runewidth.StringWidth(promptText)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	// Clickable target chips row ([Tab] [Split V] [Split H] [Task]) when height allows.
	ruleY := inner.Y + 1
	if inner.H >= 6 {
		chipY := inner.Y + 1
		ruleY = inner.Y + 2
		target := m.LaunchTarget
		if target == "" {
			target = "tab"
		}
		vLbl, hLbl := "Split V", "Split H"
		vKey, hKey := 6, 6
		if inner.W < 42 {
			vLbl, hLbl = "V", "H"
			vKey, hKey = 0, 0
		}
		bx := inner.X + 1
		maxX := inner.X + inner.W
		drawTarget := func(lbl, val string, keyIdx int) {
			tone := ChipIdle
			if target == val {
				tone = ChipPrimary
			}
			if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: lbl, HotkeyIdx: keyIdx, Tone: tone}, pal, "target:"+val, &mg); w > 0 {
				bx += w + 1
			}
		}
		drawTarget("Tab", "tab", 0)
		drawTarget(vLbl, "split-v", vKey)
		drawTarget(hLbl, "split-h", hKey)
		taskTone := ChipWarn
		if m.PromptMode {
			taskTone = ChipWarnFill
		}
		drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: "Task", HotkeyIdx: 0, Tone: taskTone}, pal, "prompt", &mg)
	}

	if ruleY < inner.Y+inner.H {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := ruleY + 1
	listH := (inner.Y + inner.H) - listY
	if listH <= 0 {
		return curX, inner.Y, true, mg
	}

	items := m.LauncherItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching agents or templates", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+listH {
		top = sel - listH + 1
	}
	if top > len(items)-listH {
		top = len(items) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	iconStyle := programs.IconStyle(cfg.IconStyle)
	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 1
		maxX := inner.X + inner.W - 1

		if idx == sel {
			screen.SetContent(inner.X, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}

		// Program icon.
		if icon := it.Program.Icon(iconStyle); icon != 0 && x+2 < maxX {
			ic := it.Program.Color
			if !it.Installed {
				ic = pal.Overlay0
			} else if ic == tcell.ColorDefault {
				ic = pal.Overlay1
			}
			screen.SetContent(x, y, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(ic))
			x += 2
		}

		// Kind badge (omitted on very narrow viewports so agent names & hotkeys stay readable).
		if inner.W >= 48 {
			badge := "agent"
			badgeCol := pal.Accent
			switch it.Kind {
			case "shell":
				badge = "shell"
				badgeCol = pal.Green
			case "template":
				badge = "tpl  "
				badgeCol = pal.Mauve
			}
			if !it.Installed {
				badgeCol = pal.Overlay0
			}
			drawText(screen, x, y, 6, badge, tcell.StyleDefault.Background(rowBg).Foreground(badgeCol))
			x += 6
		}

		// Right-aligned hotkey or "not installed" badge.
		right := ""
		rightCol := pal.Yellow
		if !it.Installed {
			if inner.W < 48 {
				right = "n/a"
			} else {
				right = "not installed"
			}
			rightCol = pal.Overlay0
		} else if it.Hotkey != 0 && !m.PromptMode && m.Query == "" {
			right = string(it.Hotkey)
		}
		rw := runewidth.StringWidth(right)

		// Name + description.
		nameCol := pal.Text
		if !it.Installed {
			nameCol = pal.Overlay0
		}
		nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(nameCol)
		if idx == sel && it.Installed {
			nameStyle = nameStyle.Bold(true)
		}
		avail := maxX - x - rw
		if rw > 0 {
			avail -= 2
		}
		if avail > 0 {
			nw := runewidth.StringWidth(it.Name)
			drawText(screen, x, y, avail, it.Name, nameStyle)
			if it.Installed && it.Description != "" && nw+2 < avail {
				drawText(screen, x+nw+2, y, avail-nw-2, it.Description, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		}
		if rw > 0 && maxX-rw >= x {
			drawText(screen, maxX-rw, y, rw, right, tcell.StyleDefault.Background(rowBg).Foreground(rightCol))
		}
	}
	return curX, inner.Y, true, mg
}

func renderPaletteModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 78, 24)
	inner, mg := drawBox(screen, box, "Command Palette", modalFooter(box.W, "↑↓ move  enter/tap run  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	drawText(screen, inner.X, inner.Y, 3, " › ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if m.Query == "" {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, "search commands, themes, layouts…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, inner.Y, true, mg
	}

	items := m.PaletteItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching commands", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+listH {
		top = sel - listH + 1
	}
	if top > len(items)-listH {
		top = len(items) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if idx == sel {
			screen.SetContent(inner.X, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}

		x := inner.X + 2
		maxX := inner.X + inner.W - 1
		if inner.W >= 44 && it.Category != "" {
			catCol := pal.Mauve
			switch it.Category {
			case "Theme":
				catCol = pal.Green
			case "Layout":
				catCol = pal.Accent
			case "Sidebar":
				catCol = pal.Peach
			case "Custom":
				catCol = pal.Yellow
			}
			drawText(screen, x, y, 8, fmt.Sprintf("%-7s", it.Category), tcell.StyleDefault.Background(rowBg).Foreground(catCol))
			x += 8
		}

		sw := 0
		if it.Shortcut != "" && inner.W >= 40 {
			sw = minInt(runewidth.StringWidth(it.Shortcut), maxInt(8, inner.W/3))
		}
		avail := maxX - x - sw
		if sw > 0 {
			avail -= 2
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		if avail > 0 {
			drawText(screen, x, y, avail, it.Label, lblStyle)
		}
		if sw > 0 && maxX-sw >= x {
			drawText(screen, maxX-sw, y, sw, it.Shortcut, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		}
	}
	return curX, inner.Y, true, mg
}

func formatRelativeAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func renderNotificationsModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	unread := st.UnreadNotificationCount()
	title := "Alert Inbox"
	if unread > 0 {
		title = fmt.Sprintf("Alert Inbox (%d unread)", unread)
	}
	box := centeredRect(full, 84, 26)
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter jump  y/n approve  r reply  d dismiss  C clear  esc close", "↑↓ · enter · y/n/r · d · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := pal.PanelBg
	compact := inner.W < 52

	// Row 0: filter chips (All / Unread / Blocked) + optional inline search query.
	x := inner.X + 1
	maxX := inner.X + inner.W - 1
	filters := []struct {
		id    string
		key   string
		label string
	}{
		{"notif:all", "", "All"},
		{"notif:unread", "unread", fmt.Sprintf("Unread(%d)", unread)},
		{"notif:blocked", "blocked", "Blocked"},
	}
	for _, f := range filters {
		tone := ChipIdle
		if strings.EqualFold(m.NotifFilter, f.key) {
			tone = ChipPrimary
		}
		cw := drawModalHotkeyChip(screen, x, inner.Y, maxX, HotkeyChip{Label: f.label, HotkeyIdx: -1, Tone: tone, Compact: compact}, pal, f.id, &mg)
		if cw > 0 {
			x += cw + 1
		}
	}
	curX, curY, curVis := 0, 0, false
	if maxX-x >= 10 {
		if m.PromptMode || m.Query != "" {
			drawText(screen, x+1, inner.Y, 3, "› ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			qStart := x + 3
			qMax := maxX - qStart
			if qMax > 0 {
				drawText(screen, qStart, inner.Y, qMax, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
				if m.PromptMode {
					curX = qStart + runewidth.StringWidth(m.Query)
					if curX >= maxX {
						curX = maxX - 1
					}
					curY = inner.Y
					curVis = true
				}
			}
		} else {
			drawText(screen, x+1, inner.Y, maxX-x-1, "/ filter", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}

	if inner.H < 3 {
		return curX, curY, curVis, mg
	}
	// Row 1: hairline separator.
	for sx := inner.X; sx < inner.X+inner.W; sx++ {
		screen.SetContent(sx, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
	}

	items := st.FilteredNotifications(m.NotifFilter, m.Query)
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if len(items) > 0 && sel >= len(items) {
		sel = len(items) - 1
	}

	// Reserve bottom action chip row + optional 4-row peek box when enough height exists.
	footerH := 1
	peekH := 0
	if len(items) > 0 && inner.H >= 11 {
		peekH = 4
	}
	listY := inner.Y + 2
	listH := inner.H - 2 - footerH - peekH
	if listH < 1 {
		listH = 1
		peekH = 0
	}

	if len(items) == 0 {
		msg := "No notifications yet"
		if m.NotifFilter == "unread" {
			msg = "All caught up — no unread alerts"
		} else if m.NotifFilter == "blocked" {
			msg = "No blocked agents"
		} else if m.Query != "" {
			msg = "No matching notifications"
		}
		drawText(screen, inner.X+2, listY, inner.W-4, msg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	} else {
		scroll := 0
		if sel >= listH {
			scroll = sel - listH + 1
		}
		now := time.Now()
		iconStyle := programs.IconStyle(cfg.IconStyle)
		for row := 0; row < listH && scroll+row < len(items); row++ {
			idx := scroll + row
			n := items[idx]
			y := listY + row
			rowBg := bg
			rowFg := pal.Subtext0
			if idx == sel {
				rowBg = pal.SelectionBg
				rowFg = pal.Text
			} else if !n.Read {
				rowFg = pal.Text
			}
			fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
			mg.Rows = append(mg.Rows, HitRow{
				Index: idx,
				Rect:  layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1},
			})

			rx := inner.X
			if idx == sel {
				screen.SetContent(rx, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
			} else if !n.Read {
				screen.SetContent(rx, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
			}
			rx += 2

			liveStatus, _, liveMsg := st.NotificationLiveStatus(n)
			termName, wsName := st.NotificationLiveNames(n)
			dot, dotCol := StatusDotForWordStyled(liveStatus, !n.Read, cfg.StatusIndicators, pal)
			screen.SetContent(rx, y, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			rx += 2

			if n.HasProgram {
				if icon := n.Program.Icon(iconStyle); icon != 0 && rx+2 < maxX {
					ic := n.Program.Color
					if ic == tcell.ColorDefault {
						ic = pal.Overlay1
					}
					screen.SetContent(rx, y, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(ic))
					rx += 2
				}
			}

			age := formatRelativeAge(now.Sub(n.CreatedAt))
			ageW := runewidth.StringWidth(age)
			avail := (maxX - ageW - 1) - rx
			if avail > 0 {
				label := termName
				if label == "" {
					label = n.Target.TerminalAddr
				}
				if wsName != "" && !compact {
					label += " · " + wsName
				}
				detail := liveMsg
				if detail == "" {
					detail = liveStatus
				}
				if detail != "" {
					label += " — " + detail
				}
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
				if idx == sel || !n.Read {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, rx, y, avail, label, stLbl)
			}
			if ageW > 0 && maxX-ageW >= rx {
				drawText(screen, maxX-ageW, y, ageW, age, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			}
		}
	}

	// Live agent peek preview strip for the highlighted notification.
	var selNotif *state.Notification
	if len(items) > 0 && sel >= 0 && sel < len(items) {
		selNotif = &items[sel]
	}
	if peekH > 0 && selNotif != nil {
		py := listY + listH
		for sx := inner.X; sx < inner.X+inner.W; sx++ {
			screen.SetContent(sx, py, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
		selLiveStatus, _, selLiveMsg := st.NotificationLiveStatus(*selNotif)
		selTermName, _ := st.NotificationLiveNames(*selNotif)
		hdr := fmt.Sprintf(" Preview · %s (%s) ", selTermName, selLiveStatus)
		drawText(screen, inner.X+2, py, inner.W-4, hdr, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))

		snap := st.PeekCache[selNotif.Target.TerminalAddr]
		var previewLines []string
		if selLiveMsg != "" {
			previewLines = append(previewLines, "▸ "+selLiveMsg)
		}
		maxLines := peekH - 1
		rem := maxLines - len(previewLines)
		if rem > 0 {
			switch {
			case snap != nil && len(snap.Lines) > 0:
				src := snap.Lines
				if len(src) > rem {
					src = src[len(src)-rem:]
				}
				previewLines = append(previewLines, src...)
			case snap != nil && snap.Loading:
				previewLines = append(previewLines, "loading terminal preview…")
			default:
				previewLines = append(previewLines, "no preview output yet")
			}
		}
		for i := 0; i < maxLines && i < len(previewLines); i++ {
			stLine := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
			if i == 0 && selNotif.Message != "" {
				stLine = tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true)
			}
			drawText(screen, inner.X+2, py+1+i, inner.W-4, previewLines[i], stLine)
		}
	}

	// Bottom action chips.
	btnY := inner.Y + inner.H - 1
	bx := inner.X + 1
	if selNotif != nil {
		// Check live status of the terminal in case it changed since notification arrived.
		liveStatus, _, _ := st.NotificationLiveStatus(*selNotif)
		chips := []struct {
			id   string
			chip HotkeyChip
		}{
			{"notif:jump", HotkeyChip{Label: "Jump", HotkeyIdx: -1, Tone: ChipPrimary, Compact: compact}},
		}
		if liveStatus == "blocked" {
			chips = append(chips,
				struct {
					id   string
					chip HotkeyChip
				}{"notif:yes", HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipSuccess, Compact: compact}},
				struct {
					id   string
					chip HotkeyChip
				}{"notif:no", HotkeyChip{Label: "No", HotkeyIdx: 0, Tone: ChipDanger, Compact: compact}},
			)
		}
		chips = append(chips,
			struct {
				id   string
				chip HotkeyChip
			}{"notif:reply", HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
			struct {
				id   string
				chip HotkeyChip
			}{"notif:dismiss", HotkeyChip{Label: "Dismiss", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}},
		)
		for _, c := range chips {
			if cw := drawModalHotkeyChip(screen, bx, btnY, maxX, c.chip, pal, c.id, &mg); cw > 0 {
				bx += cw + 1
			}
		}
	}
	if len(st.Notifications) > 0 {
		clearChip := HotkeyChip{Label: "Clear", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}
		cw := clearChip.Width()
		if maxX-cw >= bx {
			drawModalHotkeyChip(screen, maxX-cw, btnY, maxX, clearChip, pal, "notif:clear", &mg)
		}
	}
	return curX, curY, curVis, mg
}

func shortenHome(p string) string {
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+"/") {
			return "~" + p[len(home):]
		}
	}
	return p
}

func renderAgentPeekModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) ModalGeometry {
	addr := m.TargetAddr
	var entry *state.AgentEntry
	entries := st.AgentEntries()
	entryIdx := -1
	for i := range entries {
		if entries[i].TerminalAddr == addr {
			e := entries[i]
			entry = &e
			entryIdx = i
			break
		}
	}
	name := addr
	status := ""
	statusKind := ""
	statusMsg := ""
	unseen := false
	pinned := false
	wsTab := ""
	var prog programs.Info
	if entry != nil {
		if entry.PaneName != "" {
			name = entry.PaneName
		}
		status = entry.Status
		statusKind = entry.StatusKind
		statusMsg = entry.Message
		unseen = entry.Unseen
		pinned = entry.Pinned
		prog = entry.Program
		if entry.Workspace != "" {
			wsTab = entry.Workspace
			if entry.TabName != "" && entry.TabName != name {
				wsTab += " / " + entry.TabName
			}
		} else if entry.IsSubAgent && entry.Parent != "" {
			wsTab = "sub-agent of " + entry.Parent
		}
	} else if t := st.Terminals[addr]; t != nil {
		if cn := state.TerminalCustomName(t, nil); cn != "" {
			name = cn
		} else {
			name = t.DisplayName()
		}
		prog = programs.Resolve(t)
		status, statusKind, statusMsg, _, unseen = state.EffectiveTerminalStatus(t, nil)
		pinned = state.IsTerminalPinned(t)
	}

	title := "Agent Peek · " + name
	if status != "" {
		title += " · " + status
		if statusKind != "" {
			title += " (" + statusKind + ")"
		}
	}
	box := centeredRect(full, 96, 26)
	compact := box.W < 58
	footer := modalFooter(box.W, "↑↓ scroll  tab next  y/n approve  r reply  R rename  u read  c ^C  enter open  p/esc close", "↑↓ · tab · y/n/r · enter · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return mg
	}
	bg := pal.PanelBg
	maxX := inner.X + inner.W - 1

	// Row 0: status dot + program icon + workspace/tab + addr on left; prev/next nav chips on right.
	rx := inner.X + 1
	rightBound := maxX
	if len(entries) > 1 && inner.W >= 34 {
		nextChip := HotkeyChip{Label: "Next ›", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
		prevChip := HotkeyChip{Label: "‹ Prev", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
		nw := nextChip.Width()
		pw := prevChip.Width()
		if rightBound-nw >= rx+10 {
			rightBound -= nw
			drawModalHotkeyChip(screen, rightBound, inner.Y, maxX, nextChip, pal, "peek:next", &mg)
			rightBound--
		}
		if rightBound-pw >= rx+10 {
			rightBound -= pw
			drawModalHotkeyChip(screen, rightBound, inner.Y, maxX, prevChip, pal, "peek:prev", &mg)
			rightBound--
		}
		if entryIdx >= 0 && rightBound-rx >= 12 {
			posLbl := fmt.Sprintf("%d/%d", entryIdx+1, len(entries))
			pwLbl := runewidth.StringWidth(posLbl)
			rightBound -= pwLbl + 1
			drawText(screen, rightBound, inner.Y, pwLbl, posLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			rightBound--
		}
	}

	dot, dotCol := StatusDotForWordStyled(status, unseen, cfg.StatusIndicators, pal)
	screen.SetContent(rx, inner.Y, dot, nil, tcell.StyleDefault.Background(bg).Foreground(dotCol))
	rx += 2
	if icon := prog.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 && rx+2 < rightBound {
		ic := prog.Color
		if ic == tcell.ColorDefault {
			ic = pal.Overlay1
		}
		screen.SetContent(rx, inner.Y, icon, nil, tcell.StyleDefault.Background(bg).Foreground(ic))
		rx += 2
	}
	metaParts := []string{}
	if pinned {
		metaParts = append(metaParts, "★")
	}
	if wsTab != "" {
		metaParts = append(metaParts, wsTab)
	}
	if addr != "" {
		metaParts = append(metaParts, addr)
	}
	if entry != nil && entry.Cwd != "" && !compact {
		metaParts = append(metaParts, shortenHome(entry.Cwd))
	}
	metaLine := strings.Join(metaParts, " · ")
	if rightBound > rx {
		drawText(screen, rx, inner.Y, rightBound-rx, metaLine, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	}

	if inner.H < 3 {
		return mg
	}
	// Row 1: hairline separator.
	for sx := inner.X; sx < inner.X+inner.W; sx++ {
		screen.SetContent(sx, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
	}

	bodyY := inner.Y + 2
	footerH := 2 // hairline + chip bar
	if inner.H <= 5 {
		footerH = 1
	}
	bodyH := inner.H - 2 - footerH
	if bodyH < 1 {
		bodyH = 1
	}

	// Optional highlighted OSC 7501 status message banner at top of body.
	if statusMsg != "" && bodyH >= 2 {
		msgCol := pal.Yellow
		if status == "blocked" || status == "error" {
			msgCol = pal.Red
		} else if status == "done" {
			msgCol = pal.Green
		}
		drawText(screen, inner.X+1, bodyY, inner.W-2, "▸ "+statusMsg, tcell.StyleDefault.Background(bg).Foreground(msgCol).Bold(true))
		bodyY++
		bodyH--
	}

	// Scrollable live terminal output preview lines.
	snap := st.PeekCache[addr]
	var outLines []string
	placeholder := ""
	placeholderCol := pal.Overlay0
	switch {
	case snap != nil && len(snap.Lines) > 0:
		outLines = snap.Lines
	case snap != nil && snap.Loading:
		placeholder = "loading terminal output…"
	case snap != nil && snap.Error != "":
		placeholder = snap.Error
		placeholderCol = pal.Red
	default:
		placeholder = "no terminal output yet"
	}

	if len(outLines) == 0 {
		drawText(screen, inner.X+2, bodyY, inner.W-4, placeholder, tcell.StyleDefault.Background(bg).Foreground(placeholderCol))
	} else {
		maxScroll := len(outLines) - bodyH
		if maxScroll < 0 {
			maxScroll = 0
		}
		scroll := m.Scroll
		if scroll < 0 || scroll > maxScroll {
			scroll = maxScroll
		}
		for row := 0; row < bodyH && scroll+row < len(outLines); row++ {
			line := outLines[scroll+row]
			y := bodyY + row
			drawText(screen, inner.X+1, y, inner.W-2, line, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
		}
		if scroll > 0 && inner.W > 6 {
			drawText(screen, maxX-3, bodyY, 3, "▲", tcell.StyleDefault.Background(bg).Foreground(pal.Accent))
		}
		if scroll < maxScroll && inner.W > 6 {
			drawText(screen, maxX-3, bodyY+bodyH-1, 3, "▼", tcell.StyleDefault.Background(bg).Foreground(pal.Accent))
		}
	}

	// Bottom separator + clickable Option D triage chips.
	btnY := inner.Y + inner.H - 1
	if footerH == 2 && btnY-1 >= inner.Y+2 {
		for sx := inner.X; sx < inner.X+inner.W; sx++ {
			screen.SetContent(sx, btnY-1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}
	type peekChip struct {
		id   string
		chip HotkeyChip
	}
	var chips []peekChip
	if status == "blocked" {
		chips = append(chips,
			peekChip{"peek:yes", HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipSuccessFill, Compact: compact}},
			peekChip{"peek:no", HotkeyChip{Label: "No", HotkeyIdx: 0, Tone: ChipDanger, Compact: compact}},
		)
	}
	chips = append(chips, peekChip{"peek:reply", HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}})
	if status == "working" || status == "idle" || status == "done" || status == "" || status == "blocked" {
		chips = append(chips, peekChip{"peek:interrupt", HotkeyChip{Label: "^C", HotkeyIdx: -1, Tone: ChipDanger, Compact: compact}})
	}
	readLbl := "Unread"
	if unseen || st.HasUnreadNotification(addr) {
		readLbl = "Read"
	}
	chips = append(chips,
		peekChip{"peek:unread", HotkeyChip{Label: readLbl, HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
		peekChip{"peek:rename", HotkeyChip{Label: "Rename", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
		peekChip{"peek:open", HotkeyChip{Label: "Open", HotkeyIdx: -1, Tone: ChipPrimary, Compact: compact}},
	)
	bx := inner.X + 1
	for _, c := range chips {
		if cw := drawModalHotkeyChip(screen, bx, btnY, maxX, c.chip, pal, c.id, &mg); cw > 0 {
			bx += cw + 1
		}
	}
	return mg
}

// RenderToast draws a floating toast banner in the top-right of the terminal area.
func RenderToast(screen tcell.Screen, area layout.Rect, toast *state.Toast, pal config.Palette) {
	if toast == nil || area.Empty() {
		return
	}
	msg := " ● " + toast.Message + " "
	w := runewidth.StringWidth(msg) + 2
	if w > area.W {
		w = area.W
	}
	if w < 6 || area.H < 3 {
		return
	}
	r := layout.Rect{
		X: area.X + area.W - w,
		Y: area.Y,
		W: w,
		H: 3,
	}
	if area.W >= 52 && r.X > area.X {
		r.X--
	}
	if r.X < area.X {
		r.X = area.X
	}
	borderCol := pal.Green
	if toast.IsError {
		borderCol = pal.Red
	}
	bg := pal.PanelBg
	bStyle := tcell.StyleDefault.Background(bg).Foreground(borderCol)
	fillRect(screen, r, ' ', tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	screen.SetContent(r.X, r.Y, '╭', nil, bStyle)
	screen.SetContent(r.X+r.W-1, r.Y, '╮', nil, bStyle)
	screen.SetContent(r.X, r.Y+2, '╰', nil, bStyle)
	screen.SetContent(r.X+r.W-1, r.Y+2, '╯', nil, bStyle)
	for x := r.X + 1; x < r.X+r.W-1; x++ {
		screen.SetContent(x, r.Y, '─', nil, bStyle)
		screen.SetContent(x, r.Y+2, '─', nil, bStyle)
	}
	screen.SetContent(r.X, r.Y+1, '│', nil, bStyle)
	screen.SetContent(r.X+r.W-1, r.Y+1, '│', nil, bStyle)
	drawText(screen, r.X+1, r.Y+1, r.W-2, msg, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
}
