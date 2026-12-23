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

// drawActiveBarInto paints a 1-column left accent strip using the cell's own background color
// rather than a box-drawing or block-element glyph ('│', '▎'), whose vector strokes overshoot
// cell height by 1–2px on HiDPI terminal renderers (Blink/iOS CoreText, Ghostty, Alacritty, Foot)
// and leave dangling whiskers above/below highlighted rows.
func drawActiveBarInto(lb *lineBuf, col int, barCol tcell.Color) {
	lb.setRune(col, ' ', tcell.StyleDefault.Background(barCol))
}

// putActiveBar writes the same zero-overhang 1-column left accent strip directly to a tcell.Screen.
func putActiveBar(screen tcell.Screen, x, y int, barCol tcell.Color) {
	screen.SetContent(x, y, ' ', nil, tcell.StyleDefault.Background(barCol))
}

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

// BuildRowActionItems returns the contextual actions for a HERD agent, SPACES workspace row,
// or Left/Right drawer ⋮ overflow menu.
func BuildRowActionItems(m *state.ModalState) []RowActionItem {
	if m == nil {
		return nil
	}
	switch m.RowActionKind {
	case "left_drawer":
		isMobile := strings.Contains(m.Extra, "mobile")
		isSplit := strings.Contains(m.Extra, "mode=split")
		var items []RowActionItem
		items = append(items, RowActionItem{ID: "left:new_ws", Label: "New Workspace", Sublabel: "Open a new project folder", Shortcut: "n"})
		if !isMobile {
			modeLbl := "Switch to Split View"
			if isSplit {
				modeLbl = "Switch to Tabbed View"
			}
			items = append(items, RowActionItem{ID: "left:toggle_mode", Label: modeLbl, Sublabel: "Toggle SPACES / HERD layout", Shortcut: "m"})
		}
		items = append(items,
			RowActionItem{ID: "left:board", Label: "Agent Board…", Sublabel: "Kanban triage across all agents", Shortcut: "i"},
			RowActionItem{ID: "left:worktrees", Label: "Worktrees…", Sublabel: "List, create, or remove git worktrees", Shortcut: "w"},
			RowActionItem{ID: "left:machines", Label: "Machines…", Sublabel: "Manage local and SSH machines", Shortcut: "M"},
			RowActionItem{ID: "left:herd_group", Label: "Cycle HERD Group", Sublabel: "Change grouping mode", Shortcut: "g"},
			RowActionItem{ID: "left:herd_sort", Label: "Cycle HERD Sort", Sublabel: "Change sort order", Shortcut: "s"},
			RowActionItem{ID: "left:herd_attn", Label: "Toggle Attention Filter", Sublabel: "Show only agents needing attention", Shortcut: "f"},
		)
		if !isMobile {
			zoomLbl := "Zoom Spaces & Herd"
			if strings.Contains(m.Extra, "zoom=on") {
				zoomLbl = "Unzoom Spaces & Herd"
			}
			items = append(items,
				RowActionItem{ID: "left:zoom", Label: zoomLbl, Sublabel: "Expand or restore panel full-width", Shortcut: "z"},
				RowActionItem{ID: "left:swap", Label: "Swap Panel Sides", Sublabel: "Flip Left↔Right or Top↔Bottom", Shortcut: "b"},
				RowActionItem{ID: "left:orient", Label: "Panel Orientation", Sublabel: "Cycle auto / horizontal / vertical", Shortcut: "o"},
			)
		}
		items = append(items, RowActionItem{ID: "left:close", Label: "Close Panel", Sublabel: "Hide Spaces & Herd panel", Shortcut: "x", Danger: true})
		return items
	case "right_drawer":
		isMobile := strings.Contains(m.Extra, "mobile")
		isSplit := strings.Contains(m.Extra, "mode=split")
		var items []RowActionItem
		if !isMobile {
			modeLbl := "Switch to Split View"
			if isSplit {
				modeLbl = "Switch to Tabbed View"
			}
			items = append(items, RowActionItem{ID: "right:toggle_mode", Label: modeLbl, Sublabel: "Toggle FILES / CHANGES layout", Shortcut: "m"})
		}
		hiddenLbl := "Show Hidden Files (.dot)"
		if strings.Contains(m.Extra, "hidden=on") {
			hiddenLbl = "Hide Hidden Files (.dot)"
		}
		wrapLbl := "Enable Diff / Preview Wrap"
		if strings.Contains(m.Extra, "wrap=on") {
			wrapLbl = "Disable Diff / Preview Wrap"
		}
		items = append(items,
			RowActionItem{ID: "right:refresh", Label: "Refresh Files & Git", Sublabel: "Rescan directory tree and git status", Shortcut: "r"},
			RowActionItem{ID: "right:hidden", Label: hiddenLbl, Sublabel: "Toggle dotfiles in FILES tree", Shortcut: "."},
			RowActionItem{ID: "right:wrap", Label: wrapLbl, Sublabel: "Toggle soft-wrapping in code preview", Shortcut: "w"},
		)
		if !isMobile {
			zoomLbl := "Zoom Files & Changes"
			if strings.Contains(m.Extra, "zoom=on") {
				zoomLbl = "Unzoom Files & Changes"
			}
			items = append(items,
				RowActionItem{ID: "right:zoom", Label: zoomLbl, Sublabel: "Expand or restore panel full-width", Shortcut: "z"},
				RowActionItem{ID: "right:swap", Label: "Swap Panel Sides", Sublabel: "Flip Left↔Right or Top↔Bottom", Shortcut: "b"},
				RowActionItem{ID: "right:orient", Label: "Panel Orientation", Sublabel: "Cycle auto / horizontal / vertical", Shortcut: "o"},
			)
		}
		items = append(items, RowActionItem{ID: "right:close", Label: "Close Panel", Sublabel: "Hide Files & Changes panel", Shortcut: "x", Danger: true})
		return items
	case "workspace":
		pinLbl := "Pin Space"
		if m.RowActionPinned {
			pinLbl = "Unpin Space"
		}
		return []RowActionItem{
			{ID: "row:ws_switch", Label: "Switch Workspace", Sublabel: "Focus active tab in this space", Shortcut: "Enter"},
			{ID: "row:ws_pin", Label: pinLbl, Sublabel: "Keep at top of SPACES in PINNED", Shortcut: "p"},
			{ID: "row:ws_new_tab", Label: "New Tab / Agent", Sublabel: "Launch shell or agent in this space", Shortcut: "c"},
			{ID: "row:ws_worktrees", Label: "Worktrees…", Sublabel: "List, create, or remove git worktrees", Shortcut: "w"},
			{ID: "row:ws_rename", Label: "Rename Workspace", Sublabel: "Update display name", Shortcut: "r"},
			{ID: "row:ws_close", Label: "Close Workspace", Sublabel: "Prompt before closing tabs", Shortcut: "d", Danger: true},
		}
	}
	pinLabel := "Pin Agent"
	if m.RowActionPinned {
		pinLabel = "Unpin Agent"
	}
	items := []RowActionItem{
		{ID: "row:agent_open", Label: "Open Terminal", Sublabel: "Respond natively inside agent PTY", Shortcut: "Enter"},
	}
	if pr := m.RowActionPendingResume; pr != nil {
		sub := formatPendingResumeSummary(pr)
		if pr.NeedsPick {
			sub = "Multiple panes share folder — resume manually"
		}
		items = append(items, RowActionItem{ID: "row:agent_resume", Label: "Resume Interrupted Agent", Sublabel: sub, Shortcut: "m"})
	}
	items = append(items,
		RowActionItem{ID: "row:agent_reply", Label: "Send Reply Line", Sublabel: "Send text + Enter via hc", Shortcut: "r"},
		RowActionItem{ID: "row:agent_pin", Label: pinLabel, Sublabel: "Syncs shared herdr.pinned label", Shortcut: "*"},
		RowActionItem{ID: "row:agent_rename", Label: "Rename Agent", Sublabel: "Set custom agent display name", Shortcut: "R"},
		RowActionItem{ID: "row:agent_unread", Label: "Toggle Read / Unread", Sublabel: "Syncs shared herdr.seen state", Shortcut: "u"},
	)
	if m.RowActionStatus != "working" && m.RowActionStatus != "blocked" && m.RowActionStatus != "error" {
		settleLabel := "Settle into Shelf"
		if m.RowActionSettled {
			settleLabel = "Unsettle from Shelf"
		}
		items = append(items, RowActionItem{ID: "row:agent_settle", Label: settleLabel, Sublabel: "Fold reviewed agent into shelf", Shortcut: "e"})
	}
	if m.RowActionStatus != "blocked" && m.RowActionStatus != "error" {
		snoozeLabel := "Snooze Agent"
		if m.RowActionSnoozed {
			snoozeLabel = "Cycle Snooze"
		}
		items = append(items, RowActionItem{ID: "row:agent_snooze", Label: snoozeLabel, Sublabel: "+15m · +1h · until change", Shortcut: "z"})
	}
	items = append(items, RowActionItem{ID: "row:agent_interrupt", Label: "Send Interrupt", Sublabel: "Confirm before sending Ctrl+C", Shortcut: "c", Danger: true})
	return items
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

	shipLabel := "Ship"
	if activeDest == "nav:ship" {
		shipLabel = "Ship ▴"
	}
	shipBadge := ""
	if st.Update != nil && st.Update.HasUpdate && !st.Update.Skipped {
		shipBadge = "↑"
	}
	dests := []navDest{
		{id: "nav:ship", label: shipLabel, shortLabel: "Ship", badge: shipBadge, badgeColor: pal.Yellow},
		{id: "nav:spaces", label: "Spaces", shortLabel: "Spc"},
		{id: "nav:herd", label: "Herd", shortLabel: "Hrd", badge: herdBadge, badgeColor: herdBadgeCol},
		{id: "nav:files", label: "Files", shortLabel: "Files"},
		{id: "nav:changes", label: "Changes", shortLabel: "Chg", badge: chgBadge, badgeColor: pal.Yellow},
	}

	baseStyle := tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0)
	canvasBg := m3SurfaceBg(pal, tcell.ColorDefault, pal.SurfaceLowest)
	topPadStyle := tcell.StyleDefault.Background(canvasBg).Foreground(barBg)
	botPadStyle := tcell.StyleDefault.Background(canvasBg).Foreground(barBg)
	var topPadLB, botPadLB, labelLB lineBuf
	topPadLB.reset(area.W, "▄", topPadStyle)
	botPadLB.reset(area.W, "▀", botPadStyle)
	labelLB.reset(area.W, " ", baseStyle)

	// Keep an exact 1-cell outer margin on both sides and distribute any remainder cells
	// symmetrically across the segments (center-out) so badges like Herd•1 and Ship↑ stay visible.
	n := len(dests)
	outerMargin := 0
	if area.W >= n*4+2 {
		outerMargin = 1
	}
	usableW := area.W - 2*outerMargin
	baseSegW := usableW / n
	if baseSegW < 1 {
		baseSegW = 1
	}
	rem := usableW - baseSegW*n
	segWidths := make([]int, n)
	for i := range segWidths {
		segWidths[i] = baseSegW
	}
	// Distribute remainder center-out: Herd(2), Spaces(1), Files(3), Ship(0), Changes(4).
	remOrder := []int{2, 1, 3, 0, 4}
	for _, idx := range remOrder {
		if rem <= 0 {
			break
		}
		if idx < n {
			segWidths[idx]++
			rem--
		}
	}
	totalSegW := 0
	for _, w := range segWidths {
		totalSegW += w
	}
	leftPad := (area.W - totalSegW) / 2
	if leftPad < 0 {
		leftPad = 0
	}

	curSX := leftPad
	for i, d := range dests {
		sx := curSX
		sw := segWidths[i]
		curSX += sw
		if sx >= area.W {
			continue
		}
		if sx+sw > area.W {
			sw = area.W - sx
		}
		if sw <= 0 {
			continue
		}
		isActive := d.id == activeDest

		// Record full-height touch hitbox (extending outer edges into left/right margins).
		hitX := area.X + sx
		hitW := sw
		if i == 0 {
			hitW += sx
			hitX = area.X
		}
		if i == n-1 {
			hitW = (area.X + area.W) - hitX
		}
		geom.MobileNavButtons = append(geom.MobileNavButtons, ModalButtonHit{
			ID:   d.id,
			Rect: layout.Rect{X: hitX, Y: area.Y, W: hitW, H: area.H},
		})

		// Badges (e.g. Herd •1 attention, Ship ↑ update) outrank full label length.
		baseLbl := d.label
		badgeW := runewidth.StringWidth(d.badge)
		if d.shortLabel != "" && runewidth.StringWidth(baseLbl)+badgeW+2 > sw {
			baseLbl = d.shortLabel
		}
		showBadge := false
		baseText := baseLbl
		if d.badge != "" && sw-2-badgeW >= 2 {
			showBadge = true
			if runewidth.StringWidth(baseText)+badgeW+2 > sw {
				baseText = truncateRunewidth(baseText, sw-2-badgeW)
			}
		} else if runewidth.StringWidth(baseText)+2 > sw {
			baseText = truncateRunewidth(baseText, maxInt(1, sw-2))
		}
		lbl := baseText
		if showBadge {
			lbl = baseText + d.badge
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
			lw := runewidth.StringWidth(baseText)
			fullW := runewidth.StringWidth(lbl)
			lx := sx + maxInt(0, (sw-fullW)/2)
			labelLB.drawText(lx, lw, baseText, tcell.StyleDefault.Background(barBg).Foreground(pal.Subtext0).Bold(true))
			if showBadge && lx+lw < sx+sw {
				labelLB.drawText(lx+lw, (sx+sw)-(lx+lw), d.badge, tcell.StyleDefault.Background(barBg).Foreground(d.badgeColor).Bold(true))
			}
		}
	}

	labelRow := area.H / 2
	for r := 0; r < area.H; r++ {
		switch {
		case r < labelRow:
			topPadLB.flush(screen, area.X, area.Y+r)
		case r == labelRow:
			labelLB.flush(screen, area.X, area.Y+r)
		default:
			botPadLB.flush(screen, area.X, area.Y+r)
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
			if d.Diff == nil || !d.Diff.Binary {
				wrapTone := ChipIdle
				if d.EffectivePreviewWrap(geom.IsMobile) {
					wrapTone = ChipSecondary
				}
				btns = append(btns, mobBtn{id: "mob:drawer_wrap", label: "Wrap", shortLabel: "Wrp", tone: wrapTone})
			}
		} else {
			btns = []mobBtn{
				{id: "mob:drawer_back", label: "← Back", shortLabel: "←", tone: ChipIdle},
				{id: "mob:drawer_ref", label: "@Ref", shortLabel: "@", tone: ChipPrimary},
				{id: "mob:drawer_edit", label: "Edit", shortLabel: "Ed", tone: ChipIdle},
			}
			if d.Preview == nil || (!d.Preview.Binary && d.Preview.Image == nil) {
				wrapTone := ChipIdle
				if d.EffectivePreviewWrap(geom.IsMobile) {
					wrapTone = ChipSecondary
				}
				btns = append(btns, mobBtn{id: "mob:drawer_wrap", label: "Wrap", shortLabel: "Wrp", tone: wrapTone})
			}
			btns = append(btns, mobBtn{id: "mob:close_panel", label: "✕ Close", shortLabel: "✕", tone: ChipIdle})
		}
	}

	if len(btns) == 0 {
		lb.flush(screen, area.X, area.Y)
		return
	}

	totalW := func(useShort bool, gap int) int {
		w := 0
		for i, b := range btns {
			lbl := b.label
			if useShort && b.shortLabel != "" {
				lbl = b.shortLabel
			}
			w += (HotkeyChip{Label: lbl, HotkeyIdx: -1, Tone: b.tone}).Width()
			if i > 0 {
				w += gap
			}
		}
		return w
	}
	useShort := totalW(false, 1) > area.W-2
	chipGap := 2
	if totalW(useShort, 2) > area.W-2 {
		chipGap = 1
	}
	col := 1
	if tw := totalW(useShort, chipGap); tw < area.W-2 {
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
		col += cw + chipGap
	}

	lb.flush(screen, area.X, area.Y)
}

// drawPeriodicRailTile draws a 6x3 rounded square Periodic-table-style rail tile
// (╭────╮ / │ Sp │ / ╰────╯) centered horizontally inside area at row y, returning its clickable rect.
// All 3 rows share the clean paneBg interior (no background band behind the letters); active tiles
// highlight via a bold pal.Accent rounded border and matching bold symbol.
// When height is too tight for 3-row tiles (tileH == 1), it falls back to a 1-row tile.
func drawPeriodicRailTile(
	screen tcell.Screen,
	area layout.Rect,
	y, tileH int,
	symbol string,
	badge bool,
	badgeCol tcell.Color,
	active bool,
	pal config.Palette,
) layout.Rect {
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	symFg := pal.Subtext0
	if active {
		borderFg = pal.Accent
		symFg = pal.Accent
	}
	borderStyle := tcell.StyleDefault.Background(paneBg).Foreground(borderFg)
	if active {
		borderStyle = borderStyle.Bold(true)
	}
	symStyle := tcell.StyleDefault.Background(paneBg).Foreground(symFg).Bold(true)

	tileW := 6
	if area.W < tileW {
		tileW = area.W
	}
	tileX := area.X + maxInt(0, (area.W-tileW)/2)
	rect := layout.Rect{X: tileX, Y: y, W: tileW, H: tileH}

	if tileH < 3 || tileW < 4 {
		var lb lineBuf
		lb.reset(tileW, " ", symStyle)
		sw := runewidth.StringWidth(symbol)
		sx := maxInt(0, (tileW-sw)/2)
		lb.drawText(sx, tileW-sx, symbol, symStyle)
		if badge && tileW >= 3 {
			lb.setRune(tileW-1, '•', tcell.StyleDefault.Background(paneBg).Foreground(badgeCol).Bold(true))
		}
		lb.flush(screen, tileX, y)
		return rect
	}

	// Row 0: ╭────╮ (with optional alert/dirty dot in top-right corner like an atomic badge)
	var topLB lineBuf
	topLB.reset(tileW, "─", borderStyle)
	topLB.setRune(0, '┌', borderStyle)
	topLB.setRune(tileW-1, '┐', borderStyle)
	if badge && tileW >= 5 {
		topLB.setRune(tileW-2, '•', tcell.StyleDefault.Background(paneBg).Foreground(badgeCol).Bold(true))
	}
	topLB.flush(screen, tileX, y)

	// Row 1: │ Sp │
	var midLB lineBuf
	midLB.reset(tileW, " ", symStyle)
	midLB.setRune(0, '│', borderStyle)
	midLB.setRune(tileW-1, '│', borderStyle)
	innerW := tileW - 2
	sw := runewidth.StringWidth(symbol)
	if sw > innerW {
		symbol = truncateRunewidth(symbol, innerW)
		sw = runewidth.StringWidth(symbol)
	}
	sx := 1 + maxInt(0, (innerW-sw)/2)
	midLB.drawText(sx, innerW-(sx-1), symbol, symStyle)
	midLB.flush(screen, tileX, y+1)

	// Row 2: ╰────╯
	var botLB lineBuf
	botLB.reset(tileW, "─", borderStyle)
	botLB.setRune(0, '└', borderStyle)
	botLB.setRune(tileW-1, '┘', borderStyle)
	botLB.flush(screen, tileX, y+2)

	return rect
}

// renderDesktopNavRail draws the collapsed desktop Navigation Rail as stacked Periodic-table
// square tiles (6x3 rounded blocks: [>>], [＋], [Sp], [He]) outside Zen mode.
func renderDesktopNavRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.NavRailRect
	geom.NavRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(paneBg))
	_ = cfg

	attnCount, attnStatus := st.AttentionSummary()
	herdCol := pal.Yellow
	if attnStatus == "blocked" || attnStatus == "error" {
		herdCol = pal.Red
	}
	expGlyph := ">>"
	if geom.PanelSwapped {
		expGlyph = "<<"
	}

	type railTile struct {
		id       string
		symbol   string
		active   bool
		hasBadge bool
		badgeCol tcell.Color
	}
	tiles := []railTile{
		{id: "rail:expand", symbol: expGlyph},
		{id: "rail:new", symbol: "＋"},
		{id: "rail:spaces", symbol: "Sp", active: st.SidebarActiveTab == 0},
		{id: "rail:herd", symbol: "He", active: st.SidebarActiveTab == 1, hasBadge: attnCount > 0, badgeCol: herdCol},
	}

	tileH := 3
	if area.H < len(tiles)*3 {
		tileH = 1
	}
	y := area.Y
	for _, tl := range tiles {
		if y+tileH > area.Y+area.H {
			break
		}
		r := drawPeriodicRailTile(screen, area, y, tileH, tl.symbol, tl.hasBadge, tl.badgeCol, tl.active, pal)
		geom.NavRailButtons = append(geom.NavRailButtons, ModalButtonHit{ID: tl.id, Rect: r})
		y += tileH
	}
}

// renderDesktopCodeRail draws the collapsed desktop Code Rail as stacked Periodic-table
// square tiles (6x3 rounded blocks: [<<], [Fi], [Ch]) outside Zen mode.
func renderDesktopCodeRail(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, cfg config.Config, pal config.Palette) {
	area := geom.CodeRailRect
	geom.CodeRailButtons = nil
	if area.Empty() || st == nil {
		return
	}

	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(paneBg))
	_ = cfg

	_, dirtyCount := codeToggleButtonParts(st, true, false)
	expGlyph := "<<"
	if geom.PanelSwapped {
		expGlyph = ">>"
	}

	type railTile struct {
		id       string
		symbol   string
		active   bool
		hasBadge bool
		badgeCol tcell.Color
	}
	tiles := []railTile{
		{id: "coderail:expand", symbol: expGlyph},
		{id: "coderail:files", symbol: "Fi", active: st.Drawer.Tab == int(DrawerTabFiles)},
		{id: "coderail:changes", symbol: "Ch", active: st.Drawer.Tab == int(DrawerTabChanges), hasBadge: dirtyCount > 0, badgeCol: pal.Yellow},
	}

	tileH := 3
	if area.H < len(tiles)*3 {
		tileH = 1
	}
	y := area.Y
	for _, tl := range tiles {
		if y+tileH > area.Y+area.H {
			break
		}
		r := drawPeriodicRailTile(screen, area, y, tileH, tl.symbol, tl.hasBadge, tl.badgeCol, tl.active, pal)
		geom.CodeRailButtons = append(geom.CodeRailButtons, ModalButtonHit{ID: tl.id, Rect: r})
		y += tileH
	}
}

// RenderToast draws a Material 3 bottom-centered Inverse-Surface Snackbar over area
// and returns its rendered screen bounding rectangle (empty when nothing was drawn).
func RenderToast(screen tcell.Screen, area layout.Rect, toast *state.Toast, pal config.Palette) layout.Rect {
	if toast == nil || area.Empty() {
		return layout.Rect{}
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

	prefix := " ● "
	body := state.MaskTargetIP(toast.Message)
	suffix := " "
	maxBody := area.W - runewidth.StringWidth(prefix) - runewidth.StringWidth(suffix) - 2
	if maxBody < 4 || area.H < 2 {
		return layout.Rect{}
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
	return layout.Rect{X: x, Y: y, W: totalW, H: 1}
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

	title := state.MaskTargetIP(strings.TrimSpace(m.Title))
	if title == "" {
		title = "Actions"
	}
	subMeta := state.MaskTargetIP(strings.TrimSpace(m.Prompt))

	var box layout.Rect
	if isMobile {
		desiredH := modalChromeH + maxInt(1, len(items))*3 + 3
		if desiredH > full.H-8 {
			desiredH = modalChromeH + len(items) + 3
		}
		box = mobileModalRect(full, desiredH)
	} else {
		rowStep := 3
		boxH := modalChromeH + len(items)*rowStep + 3
		maxBoxH := full.H - 4
		if boxH > maxBoxH {
			rowStep = 1
			boxH = minInt(full.H, modalChromeH+len(items)+3)
		}
		if boxH > full.H {
			boxH = full.H
		}
		boxW := minInt(48, maxInt(32, full.W-4))
		if m.HasAnchor {
			box = anchoredModalRect(full, boxW, boxH, m)
		} else {
			box = layout.Rect{
				X: full.X + (full.W-boxW)/2,
				Y: full.Y + (full.H-boxH)/2,
				W: boxW,
				H: boxH,
			}
		}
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
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := maxInt(0, inner.H-actionBarH)
	rowH, yOff, visRows := dialogRowLayout(len(items), listH)
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if visRows > 0 && sel >= top+visRows {
		top = sel - visRows + 1
	}
	if top > len(items)-visRows {
		top = len(items) - visRows
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top
	y := inner.Y + yOff
	maxY := inner.Y + listH
	for ri := 0; ri < visRows && top+ri < len(items); ri++ {
		if y >= maxY {
			break
		}
		i := top + ri
		it := items[i]
		isSel := i == sel
		rowBg := bg
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		}
		hitH := minInt(rowH, maxY-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})

		if isSel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, rowRect.X, y+dy, pal.Focus)
			}
		}

		col := rowRect.X + 2
		rightLimit := rowRect.X + rowRect.W - 2
		if rightLimit < col {
			rightLimit = rowRect.X + rowRect.W - 1
		}
		if isMobile {
			if rightLimit-1 > col+4 {
				drawText(screen, rightLimit-1, textY, 1, "›", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightLimit -= 2
			}
		} else if it.Shortcut != "" {
			sw := runewidth.StringWidth(it.Shortcut)
			if rightLimit-sw > col+4 {
				drawText(screen, rightLimit-sw, textY, sw, it.Shortcut, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightLimit -= sw + 2
			}
		}
		lblCol := pal.Text
		if it.Danger {
			lblCol = pal.Red
		}
		if avail := rightLimit - col; avail > 0 {
			drawText(screen, col, textY, avail, it.Label, tcell.StyleDefault.Background(rowBg).Foreground(lblCol).Bold(true))
		}
		y += hitH
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
	}
	return mg
}
