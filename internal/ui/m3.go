package ui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// activeBarRune is the leading vertical accent indicator for active/selected rows, pane headers,
// and dialog top bars. Using Box Drawings Light Vertical '│' (U+2502, rendered bold) ensures
// pixel-exact top-to-bottom continuity across 2-line tiles with zero overhang in Blink/CoreText
// (where block elements like '▎' overshoot cell height and ASCII '|' leaves vertical gaps).
const activeBarRune = '│'

// RowActionItem represents one action inside the per-row M3 Bottom Sheet (mobile)
// or M3 Row Menu Dialog (desktop), opened via trailing `⋮` or desktop right-click.
type RowActionItem struct {
	ID       string
	Icon     string
	Label    string
	Sublabel string
	Shortcut string
	Danger   bool
}

// BuildRowActionItems returns the contextual actions for a HERD agent or SPACES workspace row.
func BuildRowActionItems(m *state.ModalState) []RowActionItem {
	if m == nil {
		return nil
	}
	if m.RowActionKind == "workspace" {
		return []RowActionItem{
			{ID: "row:ws_switch", Label: "Switch Workspace", Sublabel: "Focus active tab in this space", Shortcut: "Enter"},
			{ID: "row:ws_new_tab", Label: "New Tab / Agent", Sublabel: "Launch shell or agent in this space", Shortcut: "c"},
			{ID: "row:ws_rename", Label: "Rename Workspace", Sublabel: "Update display name", Shortcut: "r"},
			{ID: "row:ws_close", Label: "Close Workspace", Sublabel: "Prompt before closing tabs", Shortcut: "d", Danger: true},
		}
	}
	pinLabel := "Pin Agent"
	if m.RowActionPinned {
		pinLabel = "Unpin Agent"
	}
	return []RowActionItem{
		{ID: "row:agent_open", Label: "Open Terminal", Sublabel: "Respond natively inside agent PTY", Shortcut: "Enter"},
		{ID: "row:agent_reply", Label: "Send Reply Line", Sublabel: "Send text + Enter via hc", Shortcut: "r"},
		{ID: "row:agent_pin", Label: pinLabel, Sublabel: "Syncs shared herdr.pinned label", Shortcut: "*"},
		{ID: "row:agent_rename", Label: "Rename Agent", Sublabel: "Set custom agent display name", Shortcut: "R"},
		{ID: "row:agent_unread", Label: "Toggle Read / Unread", Sublabel: "Syncs shared herdr.seen state", Shortcut: "u"},
		{ID: "row:agent_interrupt", Label: "Send Interrupt", Sublabel: "Confirm before sending Ctrl+C", Shortcut: "c", Danger: true},
	}
}

func m3SurfaceBg(pal config.Palette, fallback tcell.Color, role tcell.Color) tcell.Color {
	if role != tcell.ColorDefault {
		return role
	}
	return fallback
}

// renderMobileNavBar draws the Material 3 Bottom Navigation Bar (5 thumb destinations:
// Ship, Spaces, Herd, Files, Changes/Chg) vertically centered inside MobileNavRect.
func renderMobileNavBar(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.MobileNavRect
	geom.MobileNavButtons = nil
	if area.Empty() || st == nil {
		return
	}

	barBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	nerdCaps := strings.EqualFold(cfg.PillStyle, "nerd")
	_ = programs.IconStyle(cfg.IconStyle)

	attnCount, attnStatus := st.AttentionSummary()
	_, dirtyCount := codeToggleButtonParts(st, true, false)

	activeDest := "nav:ship"
	switch {
	case geom.MobileInboxOpen:
		if EffectiveSidebarPanelMode(st, true) == "tabbed" {
			if st.SidebarActiveTab == 1 {
				activeDest = "nav:herd"
			} else {
				activeDest = "nav:spaces"
			}
		} else if st.NavigateSection == 1 {
			activeDest = "nav:herd"
		} else {
			activeDest = "nav:spaces"
		}
	case geom.DrawerOpen:
		if st.Drawer.Tab == int(DrawerTabChanges) {
			activeDest = "nav:changes"
		} else {
			activeDest = "nav:files"
		}
	}

	type navDest struct {
		id         string
		label      string
		shortLabel string
		badge      string
		badgeColor tcell.Color
	}
	herdBadge := ""
	herdBadgeCol := pal.Yellow
	if attnCount > 0 {
		herdBadge = fmt.Sprintf("•%d", attnCount)
		if attnStatus == "blocked" || attnStatus == "error" {
			herdBadgeCol = pal.Red
		}
	}
	chgBadge := ""
	if dirtyCount > 0 {
		chgBadge = fmt.Sprintf("±%d", dirtyCount)
	}

	dests := []navDest{
		{id: "nav:ship", label: "Ship", shortLabel: "Ship"},
		{id: "nav:spaces", label: "Spaces", shortLabel: "Spc"},
		{id: "nav:herd", label: "Herd", shortLabel: "Herd", badge: herdBadge, badgeColor: herdBadgeCol},
		{id: "nav:files", label: "Files", shortLabel: "Files"},
		{id: "nav:changes", label: "Changes", shortLabel: "Chg", badge: chgBadge, badgeColor: pal.Yellow},
	}

	baseStyle := tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0)
	var blankLB, labelLB lineBuf
	blankLB.reset(area.W, " ", baseStyle)
	labelLB.reset(area.W, " ", baseStyle)

	segW := area.W / len(dests)
	if segW < 4 {
		segW = 4
	}
	for i, d := range dests {
		sx := i * segW
		sw := segW
		if i == len(dests)-1 {
			sw = area.W - sx
		}
		if sw <= 0 {
			continue
		}
		isActive := d.id == activeDest

		// Record full touch hitbox covering the entire destination column.
		geom.MobileNavButtons = append(geom.MobileNavButtons, ModalButtonHit{
			ID:   d.id,
			Rect: layout.Rect{X: area.X + sx, Y: area.Y, W: sw, H: area.H},
		})

		baseLbl := d.label
		if d.shortLabel != "" && runewidth.StringWidth(baseLbl+d.badge)+2 > sw {
			baseLbl = d.shortLabel
		}
		lbl := baseLbl
		if d.badge != "" && runewidth.StringWidth(baseLbl+d.badge)+2 <= sw {
			lbl = baseLbl + d.badge
		}
		if runewidth.StringWidth(lbl)+2 > sw {
			lbl = truncateRunewidth(baseLbl, maxInt(1, sw-2))
		}
		pillW := runewidth.StringWidth(lbl) + 2
		px := sx + maxInt(0, (sw-pillW)/2)

		if isActive {
			pillBg := m3SurfaceBg(pal, pal.Focus, pal.SecondaryContainer)
			pillFg := pal.OnSecondaryContainer
			if pillFg == tcell.ColorDefault {
				pillFg = pal.FocusFg
			}
			drawM3PillInto(&labelLB, px, lbl, pillBg, pillFg, barBg, true, nerdCaps)
		} else {
			lw := runewidth.StringWidth(baseLbl)
			fullW := runewidth.StringWidth(lbl)
			lx := sx + maxInt(0, (sw-fullW)/2)
			if fullW < lw {
				lw = fullW
			}
			labelLB.drawText(lx, lw, lbl[:minInt(len(lbl), len(baseLbl))], tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0).Bold(true))
			if d.badge != "" && lbl == baseLbl+d.badge && lx+lw < sx+sw {
				labelLB.drawText(lx+lw, (sx+sw)-(lx+lw), d.badge, tcell.StyleDefault.Background(barBg).Foreground(d.badgeColor).Bold(true))
			}
		}
	}

	labelRow := area.H / 2
	for r := 0; r < area.H; r++ {
		if r == labelRow {
			labelLB.flush(screen, area.X, area.Y+r)
		} else {
			blankLB.flush(screen, area.X, area.Y+r)
		}
	}
}

// renderMobileActionBar draws a docked contextual toolbar ONLY for modes that have universal
// actions (Code diff/file detail, Copy/Scrollback mode, Resize mode) — never on Terminal or HERD.
func renderMobileActionBar(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, pal config.Palette) {
	area := geom.MobileActionBarRect
	geom.MobileActionButtons = nil
	if area.Empty() || st == nil {
		return
	}

	bg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceHigh)
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	type mobBtn struct {
		id         string
		label      string
		shortLabel string
		tone       ChipTone
	}

	var btns []mobBtn
	switch {
	case st.Mode == state.ModeCopy:
		selTone := ChipIdle
		if st.CopyMode != nil && st.CopyMode.Visual {
			selTone = ChipSecondary
		}
		btns = []mobBtn{
			{id: "mob:copy_up", label: "▲ Up", shortLabel: "▲", tone: ChipIdle},
			{id: "mob:copy_down", label: "▼ Dn", shortLabel: "▼", tone: ChipIdle},
			{id: "mob:copy_sel", label: "Sel", shortLabel: "Sel", tone: selTone},
			{id: "mob:copy_yank", label: "Yank", shortLabel: "Ynk", tone: ChipPrimary},
			{id: "mob:copy_exit", label: "✕ Done", shortLabel: "✕", tone: ChipIdle},
		}
	case st.Mode == state.ModeResize:
		btns = []mobBtn{
			{id: "mob:resize_left", label: "◀", shortLabel: "◀", tone: ChipIdle},
			{id: "mob:resize_down", label: "▼", shortLabel: "▼", tone: ChipIdle},
			{id: "mob:resize_up", label: "▲", shortLabel: "▲", tone: ChipIdle},
			{id: "mob:resize_right", label: "▶", shortLabel: "▶", tone: ChipIdle},
			{id: "mob:resize_done", label: "Done", shortLabel: "OK", tone: ChipPrimary},
		}
	case geom.DrawerOpen && st.Drawer.ShowDetail:
		d := st.Drawer
		if d.Tab == int(DrawerTabChanges) {
			stgLbl, stgShort := "Stage", "Stg"
			if d.ShowStaged {
				stgLbl, stgShort = "Unstage", "Unst"
			}
			btns = []mobBtn{
				{id: "mob:drawer_back", label: "← Back", shortLabel: "←", tone: ChipIdle},
				{id: "mob:drawer_stage", label: stgLbl, shortLabel: stgShort, tone: ChipPrimary},
				{id: "mob:drawer_hunk_prev", label: "↑", shortLabel: "↑", tone: ChipIdle},
				{id: "mob:drawer_hunk_next", label: "↓", shortLabel: "↓", tone: ChipIdle},
				{id: "mob:drawer_ref", label: "@Ref", shortLabel: "@", tone: ChipIdle},
			}
		} else {
			btns = []mobBtn{
				{id: "mob:drawer_back", label: "← Back", shortLabel: "←", tone: ChipIdle},
				{id: "mob:drawer_ref", label: "@Ref", shortLabel: "@", tone: ChipPrimary},
				{id: "mob:drawer_edit", label: "Edit", shortLabel: "Ed", tone: ChipIdle},
				{id: "mob:close_panel", label: "✕ Close", shortLabel: "✕", tone: ChipIdle},
			}
		}
	}

	if len(btns) == 0 {
		lb.flush(screen, area.X, area.Y)
		return
	}

	totalW := func(useShort bool) int {
		w := 0
		for i, b := range btns {
			lbl := b.label
			if useShort && b.shortLabel != "" {
				lbl = b.shortLabel
			}
			w += (HotkeyChip{Label: lbl, HotkeyIdx: -1, Tone: b.tone}).Width()
			if i > 0 {
				w++
			}
		}
		return w
	}
	useShort := totalW(false) > area.W-2
	col := 1
	if tw := totalW(useShort); tw < area.W-2 {
		col = (area.W - tw) / 2
	}
	for _, b := range btns {
		lbl := b.label
		if useShort && b.shortLabel != "" {
			lbl = b.shortLabel
		}
		chip := HotkeyChip{Label: lbl, HotkeyIdx: -1, Tone: b.tone}
		cw := chip.Width()
		if col+cw > area.W {
			break
		}
		drawHotkeyChipInto(&lb, col, chip, pal)
		geom.MobileActionButtons = append(geom.MobileActionButtons, ModalButtonHit{
			ID:   b.id,
			Rect: layout.Rect{X: area.X + col, Y: area.Y, W: cw, H: 1},
		})
		col += cw + 1
	}

	lb.flush(screen, area.X, area.Y)
}

// renderDesktopNavRail draws the collapsed Material 3 Navigation Rail (8 cols: 7 content cols +
// 1-col │ border) when the desktop sidebar drawer is collapsed outside Zen mode.
// Every button shares the same 7-col pill width with dead-center alignment.
func renderDesktopNavRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.NavRailRect
	geom.NavRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	railBg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceLow)
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	borderStyle := tcell.StyleDefault.Background(paneBg).Foreground(borderFg)
	baseStyle := tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0)
	_ = cfg

	// 1-col │ separator on the terminal-facing edge matching split pane borders.
	contentX := area.X
	contentW := area.W
	borderX := -1
	if area.W >= 3 {
		if geom.PanelSwapped {
			borderX = area.X
			contentX = area.X + 1
		} else {
			borderX = area.X + area.W - 1
		}
		contentW = area.W - 1
	}

	fillRect(screen, layout.Rect{X: contentX, Y: area.Y, W: contentW, H: area.H}, ' ', baseStyle)
	if borderX >= 0 {
		for ry := area.Y; ry < area.Y+area.H; ry++ {
			screen.Put(borderX, ry, "│", borderStyle)
		}
	}

	attnCount, attnStatus := st.AttentionSummary()

	drawRailRow := func(y int, text string, badge string, badgeCol tcell.Color, active bool) {
		if y < area.Y || y >= area.Y+area.H || contentW <= 0 {
			return
		}
		rowBg := railBg
		rowFg := pal.Subtext0
		if active {
			rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
			rowFg = pal.Text
		}
		stRow := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		if active {
			stRow = stRow.Bold(true)
		}
		var lb lineBuf
		lb.reset(contentW, " ", stRow)
		if active {
			lb.setRune(0, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true))
		}
		// Center label within cols 1..contentW-1 so the leading ▎ bar never collides with text.
		innerStart := 1
		innerW := contentW - 1
		if innerW <= 0 {
			innerStart = 0
			innerW = contentW
		}
		fullW := runewidth.StringWidth(text) + runewidth.StringWidth(badge)
		if fullW > innerW {
			badge = ""
			text = truncateRunewidth(text, innerW)
			fullW = runewidth.StringWidth(text)
		}
		gx := innerStart + maxInt(0, (innerW-fullW)/2)
		lw := runewidth.StringWidth(text)
		lb.drawText(gx, lw, text, stRow)
		if badge != "" && gx+lw < contentW {
			lb.drawText(gx+lw, contentW-(gx+lw), badge, stRow.Foreground(badgeCol).Bold(true))
		}
		lb.flush(screen, contentX, y)
	}

	// Stacked rail rows styled like SPACES rows: idle SurfaceLow + Subtext0, active Surface + ▎ Accent bar + bold Text.
	y := area.Y
	if y < area.Y+area.H {
		expGlyph := "»"
		if geom.PanelSwapped {
			expGlyph = "«"
		}
		drawRailRow(y, expGlyph, "", pal.Subtext0, false)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   "rail:expand",
			Rect: layout.Rect{X: contentX, Y: y, W: contentW, H: 1},
		})
		y++
	}

	if y < area.Y+area.H {
		drawRailRow(y, "+", "", pal.Subtext0, false)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   "rail:new",
			Rect: layout.Rect{X: contentX, Y: y, W: contentW, H: 1},
		})
		y++
	}

	type railItem struct {
		id       string
		label    string
		active   bool
		badgeCol tcell.Color
		hasBadge bool
	}
	herdCol := pal.Yellow
	if attnStatus == "blocked" || attnStatus == "error" {
		herdCol = pal.Red
	}
	items := []railItem{
		{id: "rail:spaces", label: "Spc", active: st.SidebarActiveTab == 0},
		{id: "rail:herd", label: "Herd", active: st.SidebarActiveTab == 1, hasBadge: attnCount > 0, badgeCol: herdCol},
	}

	for _, it := range items {
		if y >= area.Y+area.H {
			break
		}
		badge := ""
		if it.hasBadge {
			badge = "•"
		}
		drawRailRow(y, it.label, badge, it.badgeCol, it.active)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   it.id,
			Rect: layout.Rect{X: contentX, Y: y, W: contentW, H: 1},
		})
		y++
	}
}

// renderDesktopCodeRail draws the collapsed Material 3 Navigation Rail (8 cols: 1-col │ border +
// 7 content cols) for the Code supporting pane (Files / Changes) outside Zen mode.
// Every button shares the same 7-col pill width with dead-center alignment.
func renderDesktopCodeRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.CodeRailRect
	geom.CodeRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	railBg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceLow)
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	borderStyle := tcell.StyleDefault.Background(paneBg).Foreground(borderFg)
	baseStyle := tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0)
	_ = cfg

	// 1-col │ separator on the terminal-facing edge matching split pane borders.
	contentX := area.X
	contentW := area.W
	borderX := -1
	if area.W >= 3 {
		if geom.PanelSwapped {
			borderX = area.X + area.W - 1
		} else {
			borderX = area.X
			contentX = area.X + 1
		}
		contentW = area.W - 1
	}

	fillRect(screen, layout.Rect{X: contentX, Y: area.Y, W: contentW, H: area.H}, ' ', baseStyle)
	if borderX >= 0 {
		for ry := area.Y; ry < area.Y+area.H; ry++ {
			screen.Put(borderX, ry, "│", borderStyle)
		}
	}

	_, dirtyCount := codeToggleButtonParts(st, true, false)

	drawRailRow := func(y int, text string, badge string, badgeCol tcell.Color, active bool) {
		if y < area.Y || y >= area.Y+area.H || contentW <= 0 {
			return
		}
		rowBg := railBg
		rowFg := pal.Subtext0
		if active {
			rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
			rowFg = pal.Text
		}
		stRow := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		if active {
			stRow = stRow.Bold(true)
		}
		var lb lineBuf
		lb.reset(contentW, " ", stRow)
		if active {
			lb.setRune(0, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true))
		}
		innerStart := 1
		innerW := contentW - 1
		if innerW <= 0 {
			innerStart = 0
			innerW = contentW
		}
		fullW := runewidth.StringWidth(text) + runewidth.StringWidth(badge)
		if fullW > innerW {
			badge = ""
			text = truncateRunewidth(text, innerW)
			fullW = runewidth.StringWidth(text)
		}
		gx := innerStart + maxInt(0, (innerW-fullW)/2)
		lw := runewidth.StringWidth(text)
		lb.drawText(gx, lw, text, stRow)
		if badge != "" && gx+lw < contentW {
			lb.drawText(gx+lw, contentW-(gx+lw), badge, stRow.Foreground(badgeCol).Bold(true))
		}
		lb.flush(screen, contentX, y)
	}

	// Stacked rail rows styled like SPACES rows: idle SurfaceLow + Subtext0, active Surface + ▎ Accent bar + bold Text.
	y := area.Y
	if y < area.Y+area.H {
		expGlyph := "«"
		if geom.PanelSwapped {
			expGlyph = "»"
		}
		drawRailRow(y, expGlyph, "", pal.Subtext0, false)
		geom.CodeRailButtons = append(geom.CodeRailButtons, ModalButtonHit{
			ID:   "coderail:expand",
			Rect: layout.Rect{X: contentX, Y: y, W: contentW, H: 1},
		})
		y++
	}

	type railItem struct {
		id       string
		label    string
		active   bool
		badgeCol tcell.Color
		hasBadge bool
	}
	items := []railItem{
		{id: "coderail:files", label: "Files", active: st.Drawer.Tab == int(DrawerTabFiles)},
		{id: "coderail:changes", label: "Chg", active: st.Drawer.Tab == int(DrawerTabChanges), hasBadge: dirtyCount > 0, badgeCol: pal.Yellow},
	}

	for _, it := range items {
		if y >= area.Y+area.H {
			break
		}
		badge := ""
		if it.hasBadge {
			badge = "•"
		}
		drawRailRow(y, it.label, badge, it.badgeCol, it.active)
		geom.CodeRailButtons = append(geom.CodeRailButtons, ModalButtonHit{
			ID:   it.id,
			Rect: layout.Rect{X: contentX, Y: y, W: contentW, H: 1},
		})
		y++
	}
}

// RenderToast draws a Material 3 bottom-centered Inverse-Surface Snackbar over area.
func RenderToast(screen tcell.Screen, area layout.Rect, toast *state.Toast, pal config.Palette) {
	if toast == nil || area.Empty() {
		return
	}
	invBg := m3SurfaceBg(pal, pal.Text, pal.InverseSurface)
	invFg := pal.InverseOnSurface
	if invFg == tcell.ColorDefault {
		invFg = pal.PanelBg
	}
	dotCol := pal.Green
	if toast.IsError {
		dotCol = pal.Red
	}
	if pal.Name == "terminal" {
		invBg = pal.PanelBg
		invFg = pal.Text
	}

	prefix := " ● "
	body := toast.Message
	suffix := " "
	maxBody := area.W - runewidth.StringWidth(prefix) - runewidth.StringWidth(suffix) - 2
	if maxBody < 4 || area.H < 2 {
		return
	}
	if runewidth.StringWidth(body) > maxBody {
		body = truncateRunewidth(body, maxBody)
	}
	totalW := runewidth.StringWidth(prefix) + runewidth.StringWidth(body) + runewidth.StringWidth(suffix)
	if totalW > area.W {
		totalW = area.W
	}
	x := area.X + (area.W-totalW)/2
	y := area.Y + area.H - 2
	if y < area.Y {
		y = area.Y
	}

	baseStyle := tcell.StyleDefault.Background(invBg).Foreground(invFg).Bold(true)
	dotStyle := tcell.StyleDefault.Background(invBg).Foreground(dotCol).Bold(true)
	var lb lineBuf
	lb.reset(totalW, " ", baseStyle)
	lb.drawText(1, 1, "●", dotStyle)
	lb.drawText(3, totalW-4, body, baseStyle)
	lb.flush(screen, x, y)
}

// renderRowActionsModal renders the per-row contextual popup on mobile and desktop using the
// exact same borderless pane-header dialog style (`drawBox`) as the hamburger menu and other dialogs.
func renderRowActionsModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	isMobile bool,
	pal config.Palette,
) ModalGeometry {
	items := BuildRowActionItems(m)
	if len(items) == 0 || full.Empty() {
		return ModalGeometry{}
	}
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(items) {
		sel = len(items) - 1
	}

	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = "Actions"
	}
	subMeta := strings.TrimSpace(m.Prompt)

	rowStep := 2
	boxH := 3 + len(items)*rowStep
	maxBoxH := full.H - 2
	if !isMobile {
		maxBoxH = full.H - 4
	}
	if boxH > maxBoxH {
		rowStep = 1
		boxH = minInt(full.H, 3+len(items))
	}
	if boxH > full.H {
		boxH = full.H
	}

	var boxW int
	if isMobile {
		boxW = full.W
		if full.W >= 28 {
			boxW = full.W - 2
		}
	} else {
		boxW = minInt(46, maxInt(30, full.W-4))
	}
	box := layout.Rect{
		X: full.X + (full.W-boxW)/2,
		Y: full.Y + (full.H-boxH)/2,
		W: boxW,
		H: boxH,
	}

	hdr := title
	if subMeta != "" && runewidth.StringWidth(hdr+" · "+subMeta) <= box.W-10 {
		hdr += " · " + subMeta
	}
	inner, mg := drawBox(screen, box, hdr, "", pal)
	if inner.Empty() {
		return mg
	}

	bg := modalBodyBg(pal)
	y := inner.Y
	maxY := inner.Y + inner.H
	for i, it := range items {
		if y >= maxY {
			break
		}
		isSel := i == sel
		rowBg := bg
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		}
		hitH := minInt(rowStep, maxY-y)
		if hitH < 1 {
			hitH = 1
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})

		if isSel {
			for dy := 0; dy < hitH; dy++ {
				screen.SetContent(rowRect.X, y+dy, activeBarRune, nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true))
			}
		}

		col := rowRect.X + 2
		rightLimit := rowRect.X + rowRect.W - 1
		if isMobile {
			if rightLimit-1 > col+4 {
				drawText(screen, rightLimit-1, y, 1, "›", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightLimit -= 2
			}
		} else if it.Shortcut != "" {
			sw := runewidth.StringWidth(it.Shortcut)
			if rightLimit-sw > col+4 {
				drawText(screen, rightLimit-sw, y, sw, it.Shortcut, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightLimit -= sw + 2
			}
		}
		lblCol := pal.Text
		if it.Danger {
			lblCol = pal.Red
		}
		if avail := rightLimit - col; avail > 0 {
			drawText(screen, col, y, avail, it.Label, tcell.StyleDefault.Background(rowBg).Foreground(lblCol).Bold(true))
		}
		if hitH >= 2 && it.Sublabel != "" {
			if subAvail := (rowRect.X + rowRect.W - 1) - col; subAvail > 0 {
				subCol := pal.Overlay1
				if it.Danger {
					subCol = pal.Red
				}
				drawText(screen, col, y+1, subAvail, it.Sublabel, tcell.StyleDefault.Background(rowBg).Foreground(subCol))
			}
		}
		y += hitH
	}
	return mg
}
