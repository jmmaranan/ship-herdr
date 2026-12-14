package ui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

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
	bg := modalBodyBg(pal)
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
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH < 0 {
		listH = 0
	}
	mg.ListH = listH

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
			putActiveBar(screen, inner.X, y, pal.Accent)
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

	if actionBarH > 0 {
		barY := actionBarY
		if actionRuleY >= inner.Y {
			for x := inner.X; x < inner.X+inner.W; x++ {
				screen.SetContent(x, actionRuleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
			}
		}
		maxX := inner.X + inner.W
		if m.CaptureKey {
			if m.PendingSpec != "" {
				// Conflict override prompt.
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				// Place Override / Cancel chips on the right, conflict message on the left.
				overChip := modalChip(mg, HotkeyChip{KeyHint: "y", Label: "Override", HotkeyIdx: -1, Tone: ChipDangerFill})
				cancelChip := modalChip(mg, HotkeyChip{KeyHint: "n", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle})
				btnStart := maxX - cancelChip.Width() - overChip.Width() - 1
				if btnStart < inner.X+10 {
					btnStart = inner.X + 10
				}
				msg := fmt.Sprintf(" %s conflicts with %s", m.PendingSpec, m.ConflictSummary)
				drawText(screen, inner.X, barY, btnStart-inner.X-1, msg, tcell.StyleDefault.Background(barBg).Foreground(pal.Yellow).Bold(true))
				bx := btnStart
				bx += drawModalHotkeyChip(screen, bx, barY, maxX, overChip, pal, "override", &mg)
				bx++
				drawModalHotkeyChip(screen, bx, barY, maxX, cancelChip, pal, "cancel", &mg)
			} else {
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				modeTag := "prefix+KEY"
				if m.CaptureField == "prefix" {
					modeTag = "direct"
				} else if m.CaptureDirect {
					modeTag = "direct"
				}
				cancelChip := modalChip(mg, HotkeyChip{KeyHint: "esc", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle})
				dTone := ChipIdle
				if m.CaptureDirect {
					dTone = ChipPrimary
				}
				directChip := modalChip(mg, HotkeyChip{KeyHint: "^d", Label: "Direct", HotkeyIdx: -1, Tone: dTone})
				directW := 0
				if m.CaptureField != "prefix" && inner.W >= 44 {
					directW = directChip.Width() + 1
				}
				btnStart := maxX - cancelChip.Width() - directW
				prompt := fmt.Sprintf(" Press key for %s (%s)…", m.CaptureLabel, modeTag)
				drawText(screen, inner.X, barY, maxInt(4, btnStart-inner.X-1), prompt, tcell.StyleDefault.Background(barBg).Foreground(pal.Accent).Bold(true))
				bx := btnStart
				if directW > 0 {
					bx += drawModalHotkeyChip(screen, bx, barY, maxX, directChip, pal, "toggle_direct", &mg)
					bx++
				}
				drawModalHotkeyChip(screen, bx, barY, maxX, cancelChip, pal, "cancel", &mg)
			}
			return 0, 0, false, mg
		}

		// Standard action chips: Rebind, Reset, Save / Save* on left, Close pinned lower-right.
		saveChip := HotkeyChip{KeyHint: "^s", Label: "Save", HotkeyIdx: -1, Tone: ChipSuccess}
		if m.KeysDirty {
			saveChip = HotkeyChip{KeyHint: "^s", Label: "Save*", HotkeyIdx: -1, Tone: ChipSuccessFill}
		}
		drawModalActionBar(screen, inner, -1, barY, pal, &mg, []modalActionBtn{
			{"rebind", HotkeyChip{KeyHint: "↵", Label: "Rebind", HotkeyIdx: -1, Tone: ChipPrimary}},
			{"reset", HotkeyChip{KeyHint: "^r", Label: "Reset", HotkeyIdx: -1, Tone: ChipIdle}},
			{"save", saveChip},
			modalCloseBtn(),
		})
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
	themeDisplay := cfg.Theme
	if config.IsDynamicOmarchyTheme(cfg.Theme) {
		if omName := config.OmarchyThemeName(); omName != "" {
			if cfg.Theme == "auto" {
				themeDisplay = "auto (omarchy: " + omName + ")"
			} else {
				themeDisplay = "omarchy (" + omName + ")"
			}
		} else if cfg.Theme == "auto" {
			themeDisplay = "auto (catppuccin)"
		}
	}
	return []SettingsRow{
		{"theme", "Theme", themeDisplay},
		{"focus_color", "Focus color", cfg.FocusColor},
		{"row_density", "Row spacing", cfg.RowDensity},
		{"icon_style", "Agent icons", cfg.IconStyle},
		{"status_indicators", "Status indicators", cfg.StatusIndicators},
		{"animate_spinner", "Working spinner", boolStr(cfg.AnimateSpinner)},
		{"dim_inactive_panes", "Dim inactive panes", boolStr(cfg.DimInactivePanes)},
		{"graphics", "Pane graphics (Kitty)", cfg.Graphics},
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
		{"resume_agents", "Resume interrupted agents", cfg.ResumeAgents},
		{"resume_delay_ms", "Resume stagger delay", fmt.Sprintf("%d ms", cfg.ResumeDelayMs)},
		{"check_updates", "Update checks", boolStr(cfg.CheckUpdates)},
		{"scrollback_lines", "Scrollback buffer", fmt.Sprintf("%d lines", cfg.ScrollbackLines)},
		{"keybindings", "Keybindings", "edit ›"},
		{"save", "Save config to disk", config.DefaultConfigPath()},
	}
}

// FilterSettingsRows returns Settings rows matching all whitespace-separated query tokens
// across label, key, and formatted current value (case-insensitive).
func FilterSettingsRows(cfg config.Config, query string) []SettingsRow {
	all := BuildSettingsRows(cfg)
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return all
	}
	tokens := strings.Fields(q)
	out := make([]SettingsRow, 0, len(all))
	for _, r := range all {
		hay := strings.ToLower(r.Label + " " + r.Key + " " + r.Value)
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, r)
		}
	}
	return out
}

func renderSettingsModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	allRows := BuildSettingsRows(cfg)
	rows := FilterSettingsRows(cfg, m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 5 + maxInt(1, len(rows))*pitch
	box := centeredRect(full, 68, minInt(30, desiredH))
	inner, mg := drawBox(screen, box, "Settings", modalFooter(box.W, "type to search  ↑↓ select  ←→/enter/tap change  esc close", "/ search · ↑↓ · tap · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// --- Row 0: Live search field ---
	fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	fillRect(screen, layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Focus).Bold(true))

	badgeTxt := ""
	badgeFg := pal.Overlay1
	if strings.TrimSpace(m.Query) != "" && inner.W >= 24 {
		if len(rows) == 0 {
			badgeTxt = " 0 matches "
			badgeFg = pal.Red
		} else {
			badgeTxt = fmt.Sprintf(" %d/%d ", len(rows), len(allRows))
			badgeFg = pal.Accent
		}
	}
	badgeW := runewidth.StringWidth(badgeTxt)
	if badgeW > 0 {
		drawText(screen, inner.X+inner.W-badgeW, inner.Y, badgeW, badgeTxt, tcell.StyleDefault.Background(fieldBg).Foreground(badgeFg).Bold(true))
	}

	textX := inner.X + 3
	textAvail := inner.W - 3 - badgeW - 1
	if textAvail < 1 {
		textAvail = maxInt(0, inner.W-3)
	}
	curX := textX
	if m.Query == "" {
		if textAvail > 0 {
			drawText(screen, textX, inner.Y, textAvail, "search settings…", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Overlay0))
		}
	} else if textAvail > 0 {
		shown := tailToWidth(m.Query, textAvail)
		drawText(screen, textX, inner.Y, textAvail, shown, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
		curX = textX + runewidth.StringWidth(shown)
		if curX >= textX+textAvail {
			curX = textX + textAvail - 1
		}
		if curX < textX {
			curX = textX
		}
	}

	// --- Row 1: Subtle divider rule ---
	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH <= 0 {
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, inner.Y, true, mg
	}
	if len(rows) == 0 {
		m.Selected = 0
		m.Scroll = 0
		drawText(screen, inner.X+2, listY, maxInt(1, inner.W-4), "No matching settings — press Esc to clear search", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, inner.Y, true, mg
	}

	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	m.Selected = sel
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(rows)-slots {
		top = len(rows) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	hasAbove := top > 0
	hasBelow := top+slots < len(rows)
	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(rows); slot++ {
		i := top + slot
		r := rows[i]
		y := listY + slot*step
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if i == sel {
			lblStyle = lblStyle.Bold(true)
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}

		rightPad := 1
		if hasAbove || hasBelow {
			rightPad = 2
			if slot == 0 && hasAbove {
				screen.SetContent(inner.X+inner.W-1, textY, '▲', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			} else if slot == slots-1 && hasBelow {
				screen.SetContent(inner.X+inner.W-1, textY, '▼', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			}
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
		lblW := maxInt(6, inner.W-vw-3-rightPad)
		drawText(screen, inner.X+2, textY, lblW, r.Label, lblStyle)
		vx := inner.X + inner.W - vw - rightPad
		if vx < inner.X+2+lblW+1 {
			vx = inner.X + 2 + lblW + 1
		}
		if availVal := inner.X + inner.W - vx - rightPad; availVal > 0 {
			drawText(screen, vx, textY, availVal, valText, valStyle)
		}
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
	}
	return curX, inner.Y, true, mg
}
