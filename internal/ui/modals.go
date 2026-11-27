package ui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
)

// RenderModal renders whichever modal overlay is active, returning the hardware cursor
// position (x, y, visible) if the modal has an active text prompt.
func RenderModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	km *config.Keymap,
) (curX, curY int, curVisible bool) {
	m := st.Modal
	if m == nil || m.Kind == state.ModalNone {
		return 0, 0, false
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
		renderConfirmModal(screen, full, m, pal)
		return 0, 0, false
	case state.ModalMachines:
		renderMachinesModal(screen, full, st, m, pal)
		return 0, 0, false
	case state.ModalTemplates:
		renderTemplatesModal(screen, full, st, m, pal)
		return 0, 0, false
	case state.ModalLauncher:
		return renderLauncherModal(screen, full, st, m, cfg, pal)
	}
	return 0, 0, false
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

func drawBox(screen tcell.Screen, r layout.Rect, title, footer string, pal config.Palette) layout.Rect {
	bg := pal.PanelBg
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent)
	fillStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	fillRect(screen, r, ' ', fillStyle)

	if r.W < 2 || r.H < 2 {
		return r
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
	if title != "" {
		t := " " + title + " "
		drawText(screen, x0+2, y0, r.W-4, t, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	if footer != "" {
		f := " " + footer + " "
		drawText(screen, x0+2, y1, r.W-4, f, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	return layout.Rect{X: x0 + 1, Y: y0 + 1, W: r.W - 2, H: r.H - 2}
}

func renderNavigatorModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool) {
	box := centeredRect(full, 78, 24)
	inner := drawBox(screen, box, "Session Navigator", modalFooter(box.W, "↑↓ move  enter jump/adopt  esc close", "↑↓ · enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false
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
		return curX, curY, true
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

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matches", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, curY, true
	}

	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg))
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

	return curX, curY, true
}

func renderHelpModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
	km *config.Keymap,
) (int, int, bool) {
	box := centeredRect(full, 82, 28)
	inner := drawBox(screen, box, "Keybindings", modalFooter(box.W, "type to filter  ↑↓ scroll  esc close", "/ filter · ↑↓ · esc"), pal)
	if inner.Empty() {
		return 0, 0, false
	}
	bg := pal.PanelBg
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	type line struct {
		header bool
		left   string
		right  string
	}
	var lines []line
	groups := config.FilterHelpGroups(km.HelpGroups(), m.Query)
	for _, g := range groups {
		lines = append(lines, line{header: true, left: strings.ToUpper(g.Title)})
		for _, e := range g.Entries {
			lines = append(lines, line{left: e.Keys, right: e.Label})
		}
		lines = append(lines, line{})
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	top := m.Scroll
	if top > len(lines)-listH {
		top = len(lines) - listH
	}
	if top < 0 {
		top = 0
	}

	keyColW := 28
	if inner.W < 64 {
		keyColW = maxInt(10, minInt(22, inner.W*2/5))
	}
	for row := 0; row < listH && top+row < len(lines); row++ {
		ln := lines[top+row]
		y := listY + row
		if ln.header {
			drawText(screen, inner.X+1, y, inner.W-2, ln.left, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if ln.left != "" || ln.right != "" {
			drawText(screen, inner.X+2, y, keyColW, ln.left, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
			rightW := inner.W - keyColW - 4
			if rightW > 0 {
				drawText(screen, inner.X+2+keyColW+1, y, rightW, ln.right, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
			}
		}
	}
	return curX, inner.Y, true
}

// SettingsItems lists the editable rows in the interactive Settings modal.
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
		{"icon_style", "Agent icons", cfg.IconStyle},
		{"status_indicators", "Status indicators", cfg.StatusIndicators},
		{"animate_spinner", "Working spinner", boolStr(cfg.AnimateSpinner)},
		{"notifications", "Desktop alerts", cfg.Notifications},
		{"bell_on_alert", "Alert bell", boolStr(cfg.BellOnAlert)},
		{"layout_mode", "Layout mode", cfg.LayoutMode},
		{"sidebar_visible", "Sidebar visible", boolStr(cfg.SidebarVisible)},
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
		{"save", "Save config to disk", config.DefaultConfigPath()},
	}
}

func renderSettingsModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool) {
	box := centeredRect(full, 68, 24)
	inner := drawBox(screen, box, "Settings", modalFooter(box.W, "↑↓ select  ←→/enter change  esc close", "↑↓ · ←→/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false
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
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg))
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if i == sel {
			lblStyle = lblStyle.Bold(true)
			screen.SetContent(inner.X, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}

		valStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent)
		if r.Key == "save" {
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Green).Bold(true)
		}
		maxValW := maxInt(8, inner.W*45/100)
		vw := minInt(runewidth.StringWidth(r.Value), maxValW)
		lblW := maxInt(6, inner.W-vw-4)
		drawText(screen, inner.X+2, y, lblW, r.Label, lblStyle)
		vx := inner.X + inner.W - vw - 1
		if vx < inner.X+2+lblW+1 {
			vx = inner.X + 2 + lblW + 1
		}
		if availVal := inner.X + inner.W - vx - 1; availVal > 0 {
			drawText(screen, vx, y, availVal, r.Value, valStyle)
		}
	}
	return 0, 0, false
}

func renderInputModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool) {
	box := centeredRect(full, 66, 7)
	inner := drawBox(screen, box, m.Title, modalFooter(box.W, "enter confirm  esc cancel", "enter ok · esc"), pal)
	if inner.Empty() {
		return 0, 0, false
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
	return curX, fieldY, true
}

func renderConfirmModal(screen tcell.Screen, full layout.Rect, m *state.ModalState, pal config.Palette) {
	box := centeredRect(full, 58, 7)
	inner := drawBox(screen, box, m.Title, modalFooter(box.W, "y / enter confirm  n / esc cancel", "y/enter · n/esc"), pal)
	if inner.Empty() {
		return
	}
	bg := pal.PanelBg
	avail := inner.W - 4
	if avail < 8 {
		avail = inner.W - 2
	}
	lines := wrapTextLines(m.ConfirmMessage, avail, maxInt(1, inner.H-1))
	startY := inner.Y
	if len(lines) == 1 && inner.H >= 3 {
		startY = inner.Y + 1
	}
	x := inner.X + 2
	if inner.W < 24 {
		x = inner.X + 1
	}
	for i, line := range lines {
		if startY+i >= inner.Y+inner.H {
			break
		}
		drawText(screen, x, startY+i, inner.X+inner.W-x-1, line, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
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

func renderMachinesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) {
	box := centeredRect(full, 74, 20)
	inner := drawBox(screen, box, "Machines (Local & SSH)", modalFooter(box.W, "enter open workspace  a add  c reconnect  d remove  esc close", "enter · a/c/d · esc"), pal)
	if inner.Empty() {
		return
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

	for i, r := range rows {
		if i >= inner.H {
			break
		}
		y := inner.Y + i
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg))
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
}

func renderTemplatesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) {
	box := centeredRect(full, 74, 20)
	inner := drawBox(screen, box, "Agent Templates", modalFooter(box.W, "↑↓ select  enter launch in new pane  esc close", "↑↓ · enter · esc"), pal)
	if inner.Empty() {
		return
	}
	bg := pal.PanelBg
	if len(st.Templates) == 0 {
		drawText(screen, inner.X+2, inner.Y+1, inner.W-4, "No templates found in ~/.config/herdr-core/templates/", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return
	}
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(st.Templates) {
		sel = len(st.Templates) - 1
	}
	nameW := minInt(22, maxInt(10, inner.W*38/100))
	for i, tpl := range st.Templates {
		if i >= inner.H {
			break
		}
		y := inner.Y + i
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg))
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
}

func renderLauncherModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool) {
	title := "Launch Agent / Terminal"
	if ws := st.CurrentWorkspace(); ws != nil && ws.Machine != "" {
		title += " @" + ws.Machine
	}
	box := centeredRect(full, 76, 22)
	footer := modalFooter(box.W, "1-9/enter tab  ctrl+v split-v  ctrl+s split-h  tab +prompt  esc close", "1-9/enter · tab prompt · esc")
	if m.PromptMode {
		footer = modalFooter(box.W, "enter launch tab  ctrl+v split-v  ctrl+s split-h  tab/esc back", "enter · ^v/^s · esc")
	}
	inner := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false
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

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, inner.Y, true
	}

	items := m.LauncherItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching agents or templates", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true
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

	iconStyle := programs.IconStyle(cfg.IconStyle)
	for row := 0; row < listH && top+row < len(items); row++ {
		idx := top + row
		it := items[idx]
		y := listY + row
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg))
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
	return curX, inner.Y, true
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
