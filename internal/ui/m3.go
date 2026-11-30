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

// renderMobileNavBar draws the canonical Material 3 Bottom Navigation Bar (4 thumb destinations:
// Ship, Spaces, Herd, Code) with a SecondaryContainer active pill indicator and live badges.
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
		activeDest = "nav:code"
	}

	type navDest struct {
		id         string
		label      string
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
	codeBadge := ""
	if dirtyCount > 0 {
		codeBadge = fmt.Sprintf("±%d", dirtyCount)
	}

	dests := []navDest{
		{id: "nav:ship", label: "Ship"},
		{id: "nav:spaces", label: "Spaces"},
		{id: "nav:herd", label: "Herd", badge: herdBadge, badgeColor: herdBadgeCol},
		{id: "nav:code", label: "Code", badge: codeBadge, badgeColor: pal.Yellow},
	}

	var topLB, botLB lineBuf
	baseStyle := tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0)
	topLB.reset(area.W, " ", baseStyle)
	if area.H >= 2 {
		botLB.reset(area.W, " ", baseStyle)
	}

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

		lbl := d.label
		if d.badge != "" && runewidth.StringWidth(lbl+d.badge)+2 <= sw {
			lbl += d.badge
		}
		if runewidth.StringWidth(lbl)+2 > sw {
			lbl = truncateRunewidth(d.label, maxInt(1, sw-2))
		}
		pillW := runewidth.StringWidth(lbl) + 2
		px := sx + maxInt(0, (sw-pillW)/2)

		if isActive {
			pillBg := m3SurfaceBg(pal, pal.Focus, pal.SecondaryContainer)
			pillFg := pal.OnSecondaryContainer
			if pillFg == tcell.ColorDefault {
				pillFg = pal.FocusFg
			}
			drawM3PillInto(&topLB, px, lbl, pillBg, pillFg, barBg, true, nerdCaps)
		} else {
			lw := runewidth.StringWidth(d.label)
			fullW := runewidth.StringWidth(lbl)
			lx := sx + maxInt(0, (sw-fullW)/2)
			topLB.drawText(lx, lw, d.label, tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0).Bold(true))
			if d.badge != "" && lbl != d.label && lx+lw < sx+sw {
				topLB.drawText(lx+lw, (sx+sw)-(lx+lw), d.badge, tcell.StyleDefault.Background(barBg).Foreground(d.badgeColor).Bold(true))
			}
		}
	}

	topLB.flush(screen, area.X, area.Y)
	if area.H >= 2 {
		botLB.flush(screen, area.X, area.Y+1)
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

// renderDesktopNavRail draws the collapsed Material 3 Navigation Rail (6 cols wide) when the
// desktop sidebar drawer is collapsed (outside Zen mode), mirroring the expanded drawer's
// top collapse/expand control (»), FAB (+), Spaces (▤), and Herd (✦ with attention badge).
func renderDesktopNavRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.NavRailRect
	geom.NavRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	railBg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceLow)
	nerdCaps := strings.EqualFold(cfg.PillStyle, "nerd")
	baseStyle := tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0)
	fillRect(screen, area, ' ', baseStyle)

	attnCount, attnStatus := st.AttentionSummary()

	drawCentered := func(y int, text string, st tcell.Style) {
		if y < area.Y || y >= area.Y+area.H {
			return
		}
		tw := runewidth.StringWidth(text)
		x := area.X + maxInt(0, (area.W-tw)/2)
		drawText(screen, x, y, area.W, text, st)
	}

	// 1. Top Expand Drawer button (») aligned at Row 0 with the expanded drawer's « button.
	y := area.Y
	if y < area.Y+area.H {
		var lb lineBuf
		lb.reset(area.W, " ", baseStyle)
		expBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		px := maxInt(0, (area.W-3)/2)
		expGlyph := " » "
		if geom.PanelSwapped {
			expGlyph = " « "
		}
		lb.drawText(px, 3, expGlyph, tcell.StyleDefault.Background(expBg).Foreground(pal.Accent).Bold(true))
		lb.flush(screen, area.X, y)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   "rail:expand",
			Rect: layout.Rect{X: area.X, Y: y, W: area.W, H: 1},
		})
		y += 2
	}

	// 2. M3 FAB (+ New Tab / Agent Launcher)
	if y < area.Y+area.H-1 {
		var lb lineBuf
		lb.reset(area.W, " ", baseStyle)
		fabBg := m3SurfaceBg(pal, pal.Accent, pal.PrimaryContainer)
		fabFg := pal.OnPrimaryContainer
		if fabFg == tcell.ColorDefault {
			fabFg = pal.AccentFg
		}
		pw := 3
		px := maxInt(0, (area.W-pw)/2)
		drawM3PillInto(&lb, px, "+", fabBg, fabFg, railBg, true, nerdCaps)
		lb.flush(screen, area.X, y)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   "rail:new",
			Rect: layout.Rect{X: area.X, Y: y, W: area.W, H: 1},
		})
		y += 2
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
		var lb lineBuf
		lb.reset(area.W, " ", baseStyle)
		txt := it.label
		if it.hasBadge && runewidth.StringWidth(txt)+1 <= area.W {
			txt += "•"
		}
		if it.active {
			pillBg := m3SurfaceBg(pal, pal.Focus, pal.SecondaryContainer)
			pillFg := pal.OnSecondaryContainer
			if pillFg == tcell.ColorDefault {
				pillFg = pal.FocusFg
			}
			stAct := tcell.StyleDefault.Background(pillBg).Foreground(pillFg).Bold(true)
			lb.fillRange(0, area.W, " ", stAct)
			tw := runewidth.StringWidth(txt)
			gx := maxInt(0, (area.W-tw)/2)
			lw := runewidth.StringWidth(it.label)
			lb.drawText(gx, lw, it.label, stAct)
			if it.hasBadge && gx+lw < area.W {
				lb.drawText(gx+lw, 1, "•", stAct.Foreground(it.badgeCol))
			}
		} else {
			tw := runewidth.StringWidth(txt)
			gx := maxInt(0, (area.W-tw)/2)
			lw := runewidth.StringWidth(it.label)
			lb.drawText(gx, lw, it.label, tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0).Bold(true))
			if it.hasBadge && gx+lw < area.W {
				lb.drawText(gx+lw, 1, "•", tcell.StyleDefault.Background(railBg).Foreground(it.badgeCol).Bold(true))
			}
		}
		lb.flush(screen, area.X, y)
		_ = drawCentered
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{
			ID:   it.id,
			Rect: layout.Rect{X: area.X, Y: y, W: area.W, H: minInt(2, area.Y+area.H-y)},
		})
		y += 2
	}
}

// renderDesktopCodeRail draws the collapsed Material 3 Navigation Rail (6 cols wide) for the
// Code supporting pane (Files / Changes) when collapsed outside Zen mode, mirroring the left
// rail with top expand button (« / »), Files (⊞), and Changes (⎇ + dirty badge).
func renderDesktopCodeRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.CodeRailRect
	geom.CodeRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	railBg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceLow)
	nerdCaps := strings.EqualFold(cfg.PillStyle, "nerd")
	baseStyle := tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0)
	fillRect(screen, area, ' ', baseStyle)

	_, dirtyCount := codeToggleButtonParts(st, true, false)

	drawCentered := func(y int, text string, st tcell.Style) {
		if y < area.Y || y >= area.Y+area.H {
			return
		}
		tw := runewidth.StringWidth(text)
		x := area.X + maxInt(0, (area.W-tw)/2)
		drawText(screen, x, y, area.W, text, st)
	}

	// 1. Top Expand Code Drawer button (« on right edge, » when swapped left)
	y := area.Y
	if y < area.Y+area.H {
		var lb lineBuf
		lb.reset(area.W, " ", baseStyle)
		expBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		px := maxInt(0, (area.W-3)/2)
		expGlyph := " « "
		if geom.PanelSwapped {
			expGlyph = " » "
		}
		lb.drawText(px, 3, expGlyph, tcell.StyleDefault.Background(expBg).Foreground(pal.Accent).Bold(true))
		lb.flush(screen, area.X, y)
		geom.CodeRailButtons = append(geom.CodeRailButtons, ModalButtonHit{
			ID:   "coderail:expand",
			Rect: layout.Rect{X: area.X, Y: y, W: area.W, H: 1},
		})
		y += 2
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
		var lb lineBuf
		lb.reset(area.W, " ", baseStyle)
		txt := it.label
		if it.hasBadge && runewidth.StringWidth(txt)+1 <= area.W {
			txt += "•"
		}
		if it.active {
			pillBg := m3SurfaceBg(pal, pal.Focus, pal.SecondaryContainer)
			pillFg := pal.OnSecondaryContainer
			if pillFg == tcell.ColorDefault {
				pillFg = pal.FocusFg
			}
			stAct := tcell.StyleDefault.Background(pillBg).Foreground(pillFg).Bold(true)
			lb.fillRange(0, area.W, " ", stAct)
			tw := runewidth.StringWidth(txt)
			gx := maxInt(0, (area.W-tw)/2)
			lw := runewidth.StringWidth(it.label)
			lb.drawText(gx, lw, it.label, stAct)
			if it.hasBadge && gx+lw < area.W {
				lb.drawText(gx+lw, 1, "•", stAct.Foreground(it.badgeCol))
			}
		} else {
			tw := runewidth.StringWidth(txt)
			gx := maxInt(0, (area.W-tw)/2)
			lw := runewidth.StringWidth(it.label)
			lb.drawText(gx, lw, it.label, tcell.StyleDefault.Background(railBg).Foreground(pal.Subtext0).Bold(true))
			if it.hasBadge && gx+lw < area.W {
				lb.drawText(gx+lw, 1, "•", tcell.StyleDefault.Background(railBg).Foreground(it.badgeCol).Bold(true))
			}
		}
		lb.flush(screen, area.X, y)
		_ = nerdCaps
		_ = drawCentered
		geom.CodeRailButtons = append(geom.CodeRailButtons, ModalButtonHit{
			ID:   it.id,
			Rect: layout.Rect{X: area.X, Y: y, W: area.W, H: minInt(2, area.Y+area.H-y)},
		})
		y += 2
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

// renderRowActionsModal renders the per-row M3 Modal Bottom Sheet (mobile) or compact M3 Menu Dialog (desktop),
// matching the exact typography-first visual style of the Ship Quick Sheet.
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

	bg := m3SurfaceBg(pal, pal.PanelBg, pal.SurfaceHigh)
	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = "Actions"
	}
	subMeta := strings.TrimSpace(m.Prompt)

	if isMobile {
		rowStep := 2
		// Top border(1) + drag handle(1) + header(1) + gap(1) + items*2 + gap(1) + close button(1) + pad(1)
		sheetH := 6 + len(items)*rowStep + 1
		if sheetH > full.H-2 {
			rowStep = 1
			sheetH = 6 + len(items)
		}
		if sheetH > full.H {
			sheetH = full.H
		}
		box := layout.Rect{X: full.X, Y: full.Y + full.H - sheetH, W: full.W, H: sheetH}
		mg := ModalGeometry{Box: box}
		fillRect(screen, box, ' ', tcell.StyleDefault.Background(bg).Foreground(pal.Text))

		// Top hairline border
		var lb lineBuf
		lb.reset(box.W, "─", tcell.StyleDefault.Background(bg).Foreground(borderFg))
		lb.flush(screen, box.X, box.Y)

		// Drag handle ━━━━━━━━
		y := box.Y + 1
		if y < box.Y+box.H {
			handle := "━━━━━━━━"
			hx := box.X + maxInt(0, (box.W-runewidth.StringWidth(handle))/2)
			drawText(screen, hx, y, box.W, handle, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0).Bold(true))
			y++
		}

		// Header: bold title on left, muted subtitle on right
		if y < box.Y+box.H {
			rightLimit := box.X + box.W - 2
			if subMeta != "" {
				mw := runewidth.StringWidth(subMeta)
				if rightLimit-mw > box.X+12 {
					drawText(screen, rightLimit-mw, y, mw, subMeta, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
					rightLimit -= mw + 2
				}
			}
			drawText(screen, box.X+2, y, maxInt(1, rightLimit-(box.X+2)), title, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
			y += 2
		}

		closeRowY := box.Y + box.H - 2
		if closeRowY < y {
			closeRowY = box.Y + box.H - 1
		}

		for i, it := range items {
			if y >= closeRowY {
				break
			}
			isSel := i == sel
			rowBg := bg
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
			}
			hitH := minInt(rowStep, closeRowY-y)
			if hitH < 1 {
				hitH = 1
			}
			rowRect := layout.Rect{X: box.X + 1, Y: y, W: maxInt(1, box.W-2), H: hitH}
			fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))
			mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})

			if isSel {
				for dy := 0; dy < hitH; dy++ {
					screen.SetContent(rowRect.X, y+dy, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
				}
			}

			col := rowRect.X + 2
			rightEnd := rowRect.X + rowRect.W - 1
			if rightEnd-1 > col+4 {
				drawText(screen, rightEnd-1, y, 1, "›", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightEnd -= 2
			}
			lblCol := pal.Text
			if it.Danger {
				lblCol = pal.Red
			}
			if avail := rightEnd - col; avail > 0 {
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

		// Bottom full-width centered [ ✕ Close Sheet ] button (exact match to Ship Quick Sheet)
		if closeRowY < box.Y+box.H {
			btnRect := layout.Rect{X: box.X + 2, Y: closeRowY, W: maxInt(1, box.W-4), H: 1}
			btnBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
			fillRect(screen, btnRect, ' ', tcell.StyleDefault.Background(btnBg).Foreground(pal.Text).Bold(true))
			lbl := "✕ Close Sheet"
			lx := btnRect.X + maxInt(0, (btnRect.W-runewidth.StringWidth(lbl))/2)
			drawText(screen, lx, closeRowY, btnRect.W, lbl, tcell.StyleDefault.Background(btnBg).Foreground(pal.Text).Bold(true))
			mg.Buttons = append(mg.Buttons, ModalButtonHit{ID: "close", Rect: btnRect})
		}
		return mg
	}

	// Desktop: clean rounded dialog matching Ship Quick Sheet's icon-free 2-line list tiles.
	rowStep := 2
	boxW := minInt(46, maxInt(30, full.W-4))
	boxH := 3 + len(items)*rowStep
	if boxH > full.H-4 {
		rowStep = 1
		boxH = minInt(full.H-2, 3+len(items))
	}
	box := layout.Rect{
		X: full.X + (full.W-boxW)/2,
		Y: full.Y + (full.H-boxH)/2,
		W: boxW,
		H: boxH,
	}
	hdr := title
	if subMeta != "" && runewidth.StringWidth(hdr+" · "+subMeta) <= boxW-10 {
		hdr += " · " + subMeta
	}
	inner, mg := drawBox(screen, box, hdr, "", pal)
	if inner.Empty() {
		return mg
	}

	y := inner.Y
	maxY := inner.Y + inner.H
	for i, it := range items {
		if y >= maxY {
			break
		}
		isSel := i == sel
		rowBg := bg
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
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
				screen.SetContent(rowRect.X, y+dy, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
			}
		}

		col := rowRect.X + 2
		rightLimit := rowRect.X + rowRect.W - 1
		if it.Shortcut != "" {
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
