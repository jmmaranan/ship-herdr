package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func renderPaletteModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 5 + maxInt(1, len(m.PaletteItems))*pitch
	box := centeredRect(full, 78, minInt(26, desiredH))
	inner, mg := drawBox(screen, box, "Command Palette", modalFooter(box.W, "↑↓ move  enter/tap run  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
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

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH <= 0 {
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, inner.Y, true, mg
	}

	items := m.PaletteItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching commands", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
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
	if top > len(items)-slots {
		top = len(items) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}})
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg))
		if idx == sel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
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
			drawText(screen, x, textY, 8, fmt.Sprintf("%-7s", it.Category), tcell.StyleDefault.Background(rowBg).Foreground(catCol))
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
			drawText(screen, x, textY, avail, it.Label, lblStyle)
		}
		if sw > 0 && maxX-sw >= x {
			drawText(screen, maxX-sw, textY, sw, it.Shortcut, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		}
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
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

func wrapPlainText(s string, maxW int) []string {
	if maxW <= 4 {
		return []string{s}
	}
	var lines []string
	rem := s
	if isSimpleASCII(s) {
		for len(rem) > 0 {
			cut := 0
			lastSpace := -1
			lastSpaceW := 0
			w := 0
			fitsAll := true
			for i := 0; i < len(rem); i++ {
				b := rem[i]
				rw := 0
				if b >= 0x20 && b != 0x7f {
					rw = 1
				}
				if w+rw > maxW {
					fitsAll = false
					break
				}
				w += rw
				cut = i + 1
				if b == ' ' {
					lastSpace = cut
					lastSpaceW = w
				}
			}
			if fitsAll {
				lines = append(lines, rem)
				break
			}
			if cut == 0 {
				cut = 1
			} else if lastSpace > 0 && lastSpaceW > w/2 {
				cut = lastSpace
			}
			lines = append(lines, strings.TrimRight(rem[:cut], " "))
			rem = strings.TrimLeft(rem[cut:], " ")
		}
		return lines
	}
	for len(rem) > 0 {
		if runewidth.StringWidth(rem) <= maxW {
			lines = append(lines, rem)
			break
		}
		// Find last grapheme boundary within maxW (preferring whitespace in the right half).
		cut := 0
		lastSpace := -1
		lastSpaceW := 0
		w := 0
		rest := rem
		st := -1
		byteOff := 0
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := clusterWidth(g)
			if w+rw > maxW {
				break
			}
			w += rw
			byteOff += len(g)
			cut = byteOff
			if g == " " {
				lastSpace = cut
				lastSpaceW = w
			}
		}
		if cut == 0 {
			g, _, _, _ := uniseg.FirstGraphemeClusterInString(rem, -1)
			cut = len(g)
			if cut == 0 {
				cut = len(rem)
			}
		} else if lastSpace > 0 && lastSpaceW > w/2 {
			cut = lastSpace
		}
		lines = append(lines, strings.TrimRight(rem[:cut], " "))
		rem = strings.TrimLeft(rem[cut:], " ")
	}
	return lines
}

func renderUpdateModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	pal config.Palette,
) ModalGeometry {
	u := st.Update
	title := "Software Update"
	footerWide := "u/enter run in tab  c copy  o notes  s skip  esc later"
	footerCompact := "u run · c copy · o notes · s skip · esc"
	switch {
	case st.UpdateChecking:
		title = "Checking for Updates…"
		footerWide = "esc close"
		footerCompact = "esc close"
	case u != nil && u.HasUpdate:
		title = fmt.Sprintf("Update Available · ship v%s → v%s", u.CurrentVersion, u.LatestVersion)
	case u != nil && u.Error != "":
		title = "Update Check Failed"
		footerWide = "r retry  esc close"
		footerCompact = "r retry · esc"
	case u != nil:
		title = "ship is Up to Date"
		footerWide = "r recheck  esc close"
		footerCompact = "r recheck · esc"
	}

	desiredH := 19
	if st.UpdateChecking || u == nil {
		desiredH = modalChromeH + 3 + 3
	} else if u.Error != "" {
		desiredH = modalChromeH + 4 + 3
	} else if !u.HasUpdate {
		desiredH = modalChromeH + 5 + 3
	}
	box := centeredRect(full, 80, desiredH)
	compact := box.W < 56
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, footerWide, footerCompact), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	y := inner.Y
	contentW := maxInt(1, inner.W-4)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	btnY := actionBarY
	if btnY < inner.Y {
		btnY = inner.Y + inner.H - 1
	}

	switch {
	case st.UpdateChecking:
		drawText(screen, inner.X+2, y+1, contentW, "Checking GitHub Releases for a newer version of ship-herdr…", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	case u == nil:
		drawText(screen, inner.X+2, y+1, contentW, "No update status available yet.", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	case u.Error != "":
		drawText(screen, inner.X+2, y, contentW, "Could not reach GitHub Releases:", tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true))
		drawText(screen, inner.X+2, y+1, contentW, u.Error, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	case !u.HasUpdate:
		cur := u.CurrentVersion
		if cur == "" {
			cur = st.ShipVersion
		}
		drawText(screen, inner.X+2, y, contentW, fmt.Sprintf("● Running the latest release (v%s).", cur), tcell.StyleDefault.Background(bg).Foreground(pal.Green).Bold(true))
		if u.InstallMethod != "" {
			drawText(screen, inner.X+2, y+2, contentW, "Installed via: "+u.InstallMethod, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
		}
		if u.ExecPath != "" {
			drawText(screen, inner.X+2, y+3, contentW, "Binary:        "+u.ExecPath, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	default:
		// Version comparison line.
		verLine := fmt.Sprintf("↑ New release ready:  v%s  →  v%s", u.CurrentVersion, u.LatestVersion)
		drawText(screen, inner.X+2, y, contentW, verLine, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
		y++
		if u.InstallMethod != "" && y < btnY-2 {
			drawText(screen, inner.X+2, y, contentW, "Installed via: "+u.InstallMethod, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
			y++
		}
		if u.ExecPath != "" && y < btnY-2 {
			drawText(screen, inner.X+2, y, contentW, "Binary:        "+u.ExecPath, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
			y++
		}
		if y < btnY-2 {
			y++ // blank spacer
		}
		if u.UpdateCommand != "" && y < btnY-1 {
			drawText(screen, inner.X+2, y, contentW, "Upgrade command:", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
			y++
			cmdLines := wrapPlainText(u.UpdateCommand, maxInt(12, contentW-4))
			maxCmdLines := minInt(len(cmdLines), maxInt(1, btnY-y-2))
			for i := 0; i < maxCmdLines && y < btnY-1; i++ {
				fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: 1}, ' ', tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Text))
				prefix := "  "
				if i == 0 {
					prefix = "▸ "
				}
				drawText(screen, inner.X+3, y, maxInt(1, contentW-2), prefix+cmdLines[i], tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Green).Bold(i == 0))
				y++
			}
		}
		if y+1 < btnY {
			y++
			drawText(screen, inner.X+2, y, contentW, "Terminals stay alive in herdr-core — detach (ctrl+b q) and re-run ship after updating.", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}

	// Bottom separator + clickable action chips (left-aligned, vertically centered, 1-cell spacing).
	if actionBarH > 0 {
		var btns []modalActionBtn
		if !st.UpdateChecking && u != nil && u.HasUpdate {
			if u.CanRunInTab {
				btns = append(btns, modalActionBtn{"update:run", HotkeyChip{KeyHint: "↵", Label: "Run in tab", HotkeyIdx: -1, Tone: ChipSuccessFill, Compact: compact}})
			}
			btns = append(btns,
				modalActionBtn{"update:copy", HotkeyChip{KeyHint: "c", Label: "Copy", HotkeyIdx: -1, Tone: ChipActive, Compact: compact}},
				modalActionBtn{"update:notes", HotkeyChip{KeyHint: "o", Label: "Notes", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
				modalActionBtn{"update:skip", HotkeyChip{KeyHint: "s", Label: "Skip", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
				modalActionBtn{"update:later", HotkeyChip{KeyHint: "l", Label: "Later", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			)
		} else if !st.UpdateChecking {
			btns = append(btns,
				modalActionBtn{"update:recheck", HotkeyChip{KeyHint: "r", Label: "Recheck", HotkeyIdx: -1, Tone: ChipActive, Compact: compact}},
				modalActionBtn{"update:later", HotkeyChip{KeyHint: "esc", Label: "Close", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			)
		} else {
			btns = append(btns, modalActionBtn{"update:later", HotkeyChip{KeyHint: "esc", Label: "Close", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}})
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// ShipMenuItem defines one selectable entry in the Ship quick-navigation menu modal
// (or the mobile M3 Ship Quick Sheet opened from the top-left ≡ hamburger button).
type ShipMenuItem struct {
	ID          string
	Section     string // "NAVIGATE" or "ACTIONS" (desktop)
	Icon        string
	Label       string
	Sublabel    string
	Badge       string
	BadgeDanger bool
	Hotkey      rune
}

// BuildShipMenuItems returns the desktop Ship quick-menu entries.
func BuildShipMenuItems(st *state.AppState) []ShipMenuItem {
	return BuildShipMenuItemsForViewport(st, false)
}

// BuildShipMenuItemsForViewport returns the Ship menu items tailored to the viewport:
//   - Mobile (< 80 cols): bottom-anchored Ship menu opened by re-tapping Ship in the nav bar,
//     consolidating Agent Board, Git Worktrees, Command Palette, Copy/Search, Settings, Updates, and Detach.
//   - Desktop: full navigation + action menu.
func BuildShipMenuItemsForViewport(st *state.AppState, isMobile bool) []ShipMenuItem {
	updBadge := ""
	updSub := "Check for newer ship releases"
	if st != nil && st.Update != nil && st.Update.HasUpdate && !st.Update.Skipped {
		updBadge = "↑v" + st.Update.LatestVersion
		updSub = "Update available: v" + st.Update.LatestVersion
	} else if st != nil && st.ShipVersion != "" {
		updBadge = "v" + st.ShipVersion
		updSub = "Up to date · check releases"
	}

	totalQ := 0
	if st != nil {
		totalQ = st.TotalQueuedCount()
	}
	inboxBadge := ""
	inboxSub := "Inspect & deliver held ship send messages"
	if totalQ == 1 {
		inboxBadge = "[✉ 1]"
		inboxSub = "1 queued message waiting"
	} else if totalQ > 1 {
		inboxBadge = fmt.Sprintf("[✉ %d]", totalQ)
		inboxSub = fmt.Sprintf("%d queued messages waiting", totalQ)
	}

	attnCount := 0
	if st != nil {
		attnCount, _ = st.AttentionSummary()
	}
	boardSub := "Kanban · Needs You · Working · Done"
	boardBadge := ""
	boardDanger := false
	if attnCount == 1 {
		boardSub = "1 agent waiting for attention"
		boardBadge = "1"
		boardDanger = true
	} else if attnCount > 1 {
		boardSub = fmt.Sprintf("%d agents waiting for attention", attnCount)
		boardBadge = fmt.Sprintf("%d", attnCount)
		boardDanger = true
	}

	if isMobile {
		mobBoardBadge := boardBadge
		if mobBoardBadge == "" {
			mobBoardBadge = "›"
		}
		mobInboxBadge := inboxBadge
		if mobInboxBadge == "" {
			mobInboxBadge = "›"
		}
		return []ShipMenuItem{
			{ID: "menu:board", Label: "Agent Board", Sublabel: boardSub, Badge: mobBoardBadge, BadgeDanger: boardDanger, Hotkey: '1'},
			{ID: "menu:worktrees", Label: "Git Worktrees", Sublabel: "Create · Switch · Prune", Badge: "›", Hotkey: '2'},
			{ID: "menu:palette", Label: "Command Palette", Sublabel: "Layouts · Themes · Recipes", Badge: "›", Hotkey: '3'},
			{ID: "menu:copy_mode", Label: "Copy / Search", Sublabel: "Scrollback · Search · Copy", Badge: "›", Hotkey: '4'},
			{ID: "menu:settings", Label: "Settings & Theme", Sublabel: "Theme · Layout · Keybindings", Badge: "›", Hotkey: '5'},
			{ID: "menu:check_updates", Label: "Check Updates", Sublabel: updSub, Badge: updBadge, Hotkey: '6'},
			{ID: "menu:detach", Label: "Detach Session", Sublabel: "Keep terminals running in hc", Badge: "›", Hotkey: '7'},
			{ID: "menu:report_issue", Label: "Report Issue", Sublabel: "Diagnostics · Crash log · Bug report", Badge: "!", Hotkey: '8'},
			{ID: "menu:inbox", Label: "Queued Inbox", Sublabel: inboxSub, Badge: mobInboxBadge, BadgeDanger: totalQ > 0, Hotkey: '9'},
		}
	}

	tabBadge := ""
	if st != nil {
		if tab := st.CurrentTab(); tab != nil {
			tabBadge = truncateRunewidth(st.TabDisplayName(tab), 12)
		}
	}
	var spacesBadge, herdBadge, filesBadge, changesBadge string
	if st != nil {
		sideOpen := st.SidebarVisible && !st.ZenMode
		sideSplit := EffectiveSidebarPanelMode(st, false) == "split"
		if st.FocusedDockPane == state.DockSpacesPaneID {
			spacesBadge = "focus"
		} else if sideOpen && (sideSplit || st.SidebarActiveTab == 0) {
			spacesBadge = "open"
		}
		if st.FocusedDockPane == state.DockHerdPaneID {
			herdBadge = "focus"
		} else if sideOpen && (sideSplit || st.SidebarActiveTab == 1) {
			herdBadge = "open"
		}
		if st.FocusedDockPane == state.DockFilesPaneID {
			filesBadge = "focus"
		} else if st.Drawer.Open && !st.ZenMode && (EffectiveDrawerPanelMode(st, false) == "split" || st.Drawer.Tab == int(DrawerTabFiles)) {
			filesBadge = "open"
		}
		if st.FocusedDockPane == state.DockChangesPaneID {
			changesBadge = "focus"
		} else if st.Drawer.Open && !st.ZenMode && (EffectiveDrawerPanelMode(st, false) == "split" || st.Drawer.Tab == int(DrawerTabChanges)) {
			changesBadge = "open"
		}
		if boardBadge == "" && st.Modal != nil && st.Modal.Kind == state.ModalBoard {
			boardBadge = "open"
		}
	}
	return []ShipMenuItem{
		{ID: "menu:active_tab", Section: "NAVIGATE", Icon: "↩", Label: "Back to Tab", Badge: tabBadge, Hotkey: '1'},
		{ID: "menu:spaces", Section: "NAVIGATE", Icon: "▤", Label: "Spaces", Badge: spacesBadge, Hotkey: '2'},
		{ID: "menu:herd", Section: "NAVIGATE", Icon: "✦", Label: "Herd", Badge: herdBadge, Hotkey: '3'},
		{ID: "menu:files", Section: "NAVIGATE", Icon: "⊞", Label: "Files", Badge: filesBadge, Hotkey: '4'},
		{ID: "menu:changes", Section: "NAVIGATE", Icon: "⎇", Label: "Changes", Badge: changesBadge, Hotkey: '5'},
		{ID: "menu:board", Section: "NAVIGATE", Icon: "▦", Label: "Agent Board", Badge: boardBadge, BadgeDanger: boardDanger, Hotkey: '6'},
		{ID: "menu:inbox", Section: "NAVIGATE", Icon: "✉", Label: "Queued Inbox", Badge: inboxBadge, BadgeDanger: totalQ > 0, Hotkey: 'i'},
		{ID: "menu:new_tab", Section: "ACTIONS", Icon: "+", Label: "New Tab / Launch Agent", Hotkey: '7'},
		{ID: "menu:new_space", Section: "ACTIONS", Icon: "＋", Label: "New Space", Hotkey: '8'},
		{ID: "menu:run_cmd", Section: "ACTIONS", Icon: ">", Label: "Run Command", Hotkey: '9'},
		{ID: "menu:check_updates", Section: "ACTIONS", Icon: "↑", Label: "Check Updates", Badge: updBadge, Hotkey: 'u'},
		{ID: "menu:report_issue", Section: "ACTIONS", Icon: "!", Label: "Report Issue", Hotkey: 'r'},
	}
}

func renderShipMenuModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	isMobile bool,
	pal config.Palette,
) ModalGeometry {
	items := BuildShipMenuItemsForViewport(st, isMobile)
	m := st.Modal
	sel := 0
	if m != nil {
		sel = m.Selected
	}
	if sel < 0 {
		sel = 0
	}
	if sel >= len(items) && len(items) > 0 {
		sel = len(items) - 1
	}

	if isMobile {
		return renderMobileShipQuickSheet(screen, full, st, m, items, sel, pal)
	}

	rowStep := 1
	contentRows := len(items)*rowStep + 3 + 3
	boxH := contentRows + modalChromeH
	bottomDockH := 1
	maxH := full.H - bottomDockH
	if maxH < 7 {
		maxH = full.H
	}
	if boxH > maxH {
		boxH = maxH
	}
	boxW := 38
	if full.W-2 < boxW {
		boxW = maxInt(22, full.W-2)
	}
	boxX := full.X + (full.W-boxW)/2
	boxY := full.Y + (full.H-boxH)/2
	box := layout.Rect{X: boxX, Y: boxY, W: boxW, H: boxH}

	title := "Ship"
	if st != nil && st.ShipVersion != "" {
		title = "Ship " + st.ShipVersion
	}
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓/1-9 select · enter open · esc close", "tap · 1-9 · esc"), pal)
	if inner.Empty() {
		return mg
	}

	bg := modalBodyBg(pal)
	type shipLine struct {
		isHeader bool
		isBlank  bool
		section  string
		itemIdx  int
	}
	var lines []shipLine
	lastSection := ""
	selLine := 0
	for i, it := range items {
		if it.Section != lastSection {
			if lastSection != "" {
				lines = append(lines, shipLine{isBlank: true})
			}
			lines = append(lines, shipLine{isHeader: true, section: it.Section})
			lastSection = it.Section
		}
		if i == sel {
			selLine = len(lines)
		}
		lines = append(lines, shipLine{itemIdx: i})
	}
	top := 0
	if m != nil {
		top = m.Scroll
	}
	if selLine < top {
		top = selLine
		if top > 0 && lines[top-1].isHeader {
			top--
		}
	}
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := maxInt(0, inner.H-actionBarH)
	if listH > 0 && selLine >= top+listH {
		top = selLine - listH + 1
	}
	if top > len(lines)-listH {
		top = len(lines) - listH
	}
	if top < 0 {
		top = 0
	}
	if m != nil {
		m.Scroll = top
	}
	mg.ListH = listH

	y := inner.Y
	maxY := inner.Y + listH
	for li := top; li < len(lines) && y < maxY; li++ {
		ln := lines[li]
		if ln.isBlank {
			y++
			continue
		}
		if ln.isHeader {
			drawText(screen, inner.X+1, y, inner.W-2, ln.section, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
			y++
			continue
		}
		i := ln.itemIdx
		it := items[i]
		isSel := i == sel
		rowBg := bg
		rowFg := pal.Text
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		} else if i%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
			rowBg = pal.AltRowBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}})

		col := inner.X
		if isSel {
			putActiveBar(screen, col, y, pal.Focus)
		}
		col += 2

		keyStr := string(it.Hotkey)
		drawText(screen, col, y, 2, keyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
		col += 2

		iconCol := pal.Accent
		if it.Section == "ACTIONS" {
			iconCol = pal.Focus
		}
		if it.ID == "menu:check_updates" && it.Badge != "" {
			iconCol = pal.Yellow
		}
		drawText(screen, col, y, 2, it.Icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol).Bold(true))
		col += 2

		rightLimit := inner.X + inner.W - 1
		if it.Badge != "" {
			bw := runewidth.StringWidth(it.Badge)
			if rightLimit-bw > col+3 {
				badgeStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
				if it.ID == "menu:check_updates" {
					badgeStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true)
				}
				drawText(screen, rightLimit-bw, y, bw, it.Badge, badgeStyle)
				rightLimit -= bw + 1
			}
		}
		if avail := rightLimit - col; avail > 0 {
			stLbl := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
			if isSel {
				stLbl = stLbl.Bold(true)
			}
			drawText(screen, col, y, avail, it.Label, stLbl)
		}
		y++
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
	}
	return mg
}

// renderMobileShipQuickSheet draws the bottom-anchored mobile Ship menu opened by re-tapping
// the active Ship pill in the bottom navigation bar.
func renderMobileShipQuickSheet(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	items []ShipMenuItem,
	sel int,
	pal config.Palette,
) ModalGeometry {
	navReserve := 0
	if full.H >= 16 {
		navReserve = 3
	} else if full.H >= 8 {
		navReserve = 1
	}
	maxSheetH := maxInt(6, full.H-navReserve-2)
	desiredH := modalChromeH + maxInt(1, len(items))*3 + 3
	if desiredH > maxSheetH {
		desiredH = minInt(maxSheetH, modalChromeH+maxInt(1, len(items))+3)
	}
	box := mobileModalRect(full, desiredH)
	if box.H > maxSheetH {
		box.H = maxSheetH
	}
	box.Y = maxInt(full.Y+1, full.Y+full.H-navReserve-box.H)

	title := "Ship"
	if st != nil && st.ShipVersion != "" {
		title = "Ship v" + st.ShipVersion
	}
	inner, mg := drawBox(screen, box, title, "", pal)
	if inner.Empty() {
		return mg
	}

	bg := modalBodyBg(pal)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := maxInt(0, inner.H-actionBarH)
	rowH, yOff, visRows := dialogRowLayout(len(items), listH)
	top := 0
	if m != nil {
		top = m.Scroll
	}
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
	if m != nil {
		m.Scroll = top
	}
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
		if it.Icon != "" {
			iconCol := pal.Accent
			if it.BadgeDanger {
				iconCol = pal.Red
			} else if it.ID == "menu:check_updates" && strings.HasPrefix(it.Badge, "↑") {
				iconCol = pal.Yellow
			}
			drawText(screen, col, textY, 2, it.Icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol).Bold(true))
			col += 2
		}

		rightEnd := rowRect.X + rowRect.W - 2
		if rightEnd < col {
			rightEnd = rowRect.X + rowRect.W - 1
		}
		if it.Badge != "" {
			if it.BadgeDanger {
				pill := " " + it.Badge + " "
				pw := runewidth.StringWidth(pill)
				if rightEnd-pw > col+4 {
					drawText(screen, rightEnd-pw, textY, pw, pill, tcell.StyleDefault.Background(pal.Red).Foreground(pal.AccentFg).Bold(true))
					rightEnd -= pw + 1
				}
			} else {
				bw := runewidth.StringWidth(it.Badge)
				if rightEnd-bw > col+4 {
					bCol := pal.Overlay1
					if it.ID == "menu:check_updates" {
						bCol = pal.Green
						if strings.HasPrefix(it.Badge, "↑") {
							bCol = pal.Yellow
						}
					}
					drawText(screen, rightEnd-bw, textY, bw, it.Badge, tcell.StyleDefault.Background(rowBg).Foreground(bCol).Bold(it.ID == "menu:check_updates"))
					rightEnd -= bw + 1
				}
			}
		}
		if avail := rightEnd - col; avail > 0 {
			lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(true)
			drawText(screen, col, textY, avail, it.Label, lblStyle)
		}
		y += hitH
	}

	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
	}
	return mg
}

func unixMilliSafe(ms uint64) time.Time {
	if ms > math.MaxInt64 {
		ms = math.MaxInt64
	}
	return time.UnixMilli(int64(ms))
}

func formatUptimeMs(ms uint64) string {
	const maxDurationMs = uint64(math.MaxInt64 / int64(time.Millisecond))
	if ms > maxDurationMs {
		ms = maxDurationMs
	}
	d := time.Duration(int64(ms)) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	hours := int(d.Hours())
	if hours >= 24 {
		return fmt.Sprintf("%dd %dh", hours/24, hours%24)
	}
	return fmt.Sprintf("%dh %dm", hours, int(d.Minutes())%60)
}

func posixQuoteModalArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func renderCoreHealthModal(screen tcell.Screen, full layout.Rect, m *state.ModalState, pal config.Palette) ModalGeometry {
	desiredH := 16
	showCopyLinger := false
	if m != nil && m.CoreStatus != nil {
		extra := len(m.CoreStatus.Holders)
		if extra > 4 {
			extra = 4
		}
		desiredH = 14 + extra
		if m.CoreStatus.KeepsRunningAfterLogout != nil && !*m.CoreStatus.KeepsRunningAfterLogout {
			showCopyLinger = true
			desiredH += 2
		}
	}
	box := centeredRect(full, 72, minInt(22, desiredH))
	footer := modalFooter(box.W, "r refresh  esc close", "r · esc")
	if showCopyLinger {
		footer = modalFooter(box.W, "r refresh  c copy linger cmd  esc close", "r · c · esc")
	}
	inner, mg := drawBox(screen, box, "herdr-core Health", footer, pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	lblStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1)
	valStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	okStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Green)
	warnStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Yellow)
	errStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Red)

	actionRuleY := inner.Y + inner.H - 2
	actionBarY := inner.Y + inner.H - 1
	bodyBottom := actionRuleY
	if inner.H < 5 {
		bodyBottom = inner.Y + inner.H
	}

	y := inner.Y + 1
	labelW := 14
	valX := inner.X + 2 + labelW
	valW := inner.X + inner.W - valX - 1
	putKV := func(k, v string, st tcell.Style) {
		if y >= bodyBottom {
			return
		}
		drawText(screen, inner.X+2, y, labelW-1, k, lblStyle)
		if valW > 1 {
			drawText(screen, valX, y, valW, v, st)
		}
		y++
	}

	switch {
	case m == nil || m.CoreStatusLoading:
		drawText(screen, inner.X+2, y, inner.W-4, "Querying herdr-core server.status…", lblStyle)
	case m.CoreStatusErr != "":
		drawText(screen, inner.X+2, y, inner.W-4, "Error: "+m.CoreStatusErr, errStyle)
	case m.CoreStatus != nil:
		st := m.CoreStatus
		coreDesc := st.Core.Name
		if st.Core.ID != "" {
			if coreDesc != "" {
				coreDesc += " (" + st.Core.ID + ")"
			} else {
				coreDesc = st.Core.ID
			}
		}
		putKV("Core", coreDesc, valStyle.Bold(true))
		putKV("Version", fmt.Sprintf("%s  (pid %d, up %s)", st.Version, st.PID, formatUptimeMs(st.UptimeMs)), valStyle)
		putKV("Terminals", fmt.Sprintf("%d live, %d finished", st.Live, st.Finished), valStyle)

		installDesc := "plain install (hc update supported)"
		if st.InstalledBy != nil && strings.TrimSpace(*st.InstalledBy) != "" {
			installDesc = strings.TrimSpace(*st.InstalledBy) + " (managed externally)"
		}
		putKV("Installed by", installDesc, valStyle)

		// Logout persistence / systemd linger.
		if st.KeepsRunningAfterLogout != nil {
			if *st.KeepsRunningAfterLogout {
				putKV("At logout", "keeps running (linger enabled)", okStyle)
			} else {
				putKV("At logout", "! stops at logout (linger disabled)", warnStyle.Bold(true))
				lingerUser := "<user>"
				if st.LogoutLingerUser != nil && strings.TrimSpace(*st.LogoutLingerUser) != "" {
					lingerUser = posixQuoteModalArg(strings.TrimSpace(*st.LogoutLingerUser))
				}
				putKV("Enable cmd", "sudo loginctl enable-linger -- "+lingerUser, valStyle)
			}
		} else {
			putKV("At logout", "n/a", lblStyle)
		}

		// Holders (current + draining after an hc upgrade).
		draining := 0
		for _, h := range st.Holders {
			if !h.Current {
				draining++
			}
		}
		holderSummary := fmt.Sprintf("%d active", len(st.Holders))
		holderSt := okStyle
		if draining > 0 {
			holderSummary = fmt.Sprintf("%d total (%d draining from older hc build)", len(st.Holders), draining)
			holderSt = warnStyle
		}
		putKV("Holders", holderSummary, holderSt)
		for _, h := range st.Holders {
			if y >= bodyBottom {
				break
			}
			tag := "current"
			hSt := valStyle
			if !h.Current {
				tag = "draining"
				hSt = warnStyle
			}
			line := fmt.Sprintf("pid %-6d  %-8s  %d live", h.PID, tag, h.Terminals)
			putKV("", line, hSt)
		}
	}

	if inner.H >= 5 {
		btns := []modalActionBtn{
			{"core:refresh", HotkeyChip{KeyHint: "r", Label: "Refresh", HotkeyIdx: -1, Tone: ChipPrimary}},
		}
		if showCopyLinger {
			btns = append(btns, modalActionBtn{"core:copy_linger", HotkeyChip{KeyHint: "c", Label: "Copy Linger Cmd", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		btns = append(btns, modalCloseBtn())
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// PickerMatch pairs a filtered choice label with its original 0-based index.
type PickerMatch struct {
	OrigIndex int
	Label     string
}

// FilterPickerItems returns all items matching all whitespace-separated tokens in query.
func FilterPickerItems(items []string, query string) []PickerMatch {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		out := make([]PickerMatch, len(items))
		for i, it := range items {
			out[i] = PickerMatch{OrigIndex: i, Label: it}
		}
		return out
	}
	tokens := strings.Fields(q)
	var out []PickerMatch
	for i, it := range items {
		low := strings.ToLower(it)
		ok := true
		for _, tok := range tokens {
			if !strings.Contains(low, tok) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, PickerMatch{OrigIndex: i, Label: it})
		}
	}
	return out
}

func renderPickerModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	matches := FilterPickerItems(m.PickerItems, m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = "Select Option"
	}
	desiredH := modalChromeH + 5 + maxInt(1, len(matches))*pitch
	box := centeredRect(full, 72, minInt(24, desiredH))
	inner, mg := drawBox(screen, box, state.MaskTargetIP(title), modalFooter(box.W, "↑↓ select  enter pick  esc cancel", "↑↓ · tap · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	placeholder := "filter options…"
	if strings.TrimSpace(m.Prompt) != "" {
		placeholder = state.MaskTargetIP(m.Prompt)
	}
	if m.Query == "" {
		drawText(screen, inner.X+3, inner.Y, maxInt(1, inner.W-4), placeholder, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+3, inner.Y, maxInt(1, inner.W-4), m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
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

	cancelBtn := modalActionBtn{"cancel", HotkeyChip{KeyHint: "esc", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle}}
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH <= 0 {
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{cancelBtn})
		}
		return curX, inner.Y, true, mg
	}
	if len(matches) == 0 {
		drawText(screen, inner.X+2, listY, maxInt(1, inner.W-4), "no matching options", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{cancelBtn})
		}
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(matches) {
		sel = len(matches) - 1
	}
	if sel < 0 {
		sel = 0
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
	if top > len(matches)-slots {
		top = len(matches) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(matches); slot++ {
		idx := top + slot
		it := matches[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}})
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg))
		if idx == sel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		drawText(screen, inner.X+2, textY, maxInt(1, inner.W-3), it.Label, lblStyle)
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{cancelBtn})
	}
	return curX, inner.Y, true, mg
}

// ReportPreviewWrappedLines wraps the sanitized Markdown preview of ModalReport
// to maxW display columns for consistent rendering and scrolling.
// ReportWrappedRowForLine returns the 0-based wrapped row offset corresponding
// to 0-based rawLine in r.Lines using the exact wrapping rule of ReportPreviewWrappedLines.
func ReportWrappedRowForLine(r *state.ReportModalState, maxW, rawLine int) int {
	if r == nil || rawLine <= 0 {
		return 0
	}
	if maxW < 8 {
		maxW = 8
	}
	src := r.Lines
	if len(src) == 0 && r.Markdown != "" {
		src = strings.Split(r.Markdown, "\n")
	}
	if rawLine > len(src) {
		rawLine = len(src)
	}
	row := 0
	for _, raw := range src[:rawLine] {
		if raw == "" {
			row++
			continue
		}
		wrapped := wrapPlainText(raw, maxW)
		if len(wrapped) == 0 {
			row++
			continue
		}
		row += len(wrapped)
	}
	return row
}

func ReportPreviewWrappedLines(r *state.ReportModalState, maxW int) []string {
	if r == nil {
		return nil
	}
	if maxW < 8 {
		maxW = 8
	}
	src := r.Lines
	if len(src) == 0 && r.Markdown != "" {
		src = strings.Split(r.Markdown, "\n")
	}
	out := make([]string, 0, len(src))
	for _, raw := range src {
		if raw == "" {
			out = append(out, "")
			continue
		}
		wrapped := wrapPlainText(raw, maxW)
		if len(wrapped) == 0 {
			out = append(out, "")
			continue
		}
		out = append(out, wrapped...)
	}
	return out
}

func renderReportModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	r := m.Report
	title := "Report Issue · Sanitized Diagnostics"
	if r != nil && r.HasCrash {
		title = "Crash Recovery · Report Issue"
	}
	footerWide := "tab edit title  j/k/g/G scroll  s submit gh  b browser  c copy  e $EDITOR  t troubleshoot  esc close"
	footerCompact := "s gh · b web · c copy · t agent · esc"
	if r != nil && r.HasCrash {
		footerWide = "tab title  j/k/g/G scroll  s submit gh  b browser  c copy  e edit  t agent  d dismiss  esc"
		footerCompact = "s gh · b web · c copy · t agent · d dismiss"
	}
	if r != nil && r.PickingAgent {
		footerWide = "↑↓/j/k select  1-9/enter launch local agent  esc back"
		footerCompact = "↑↓ · enter launch · esc back"
	} else if r != nil && r.ConfirmAction != "" {
		footerWide = "y/enter confirm  n/esc cancel"
		footerCompact = "y/enter ok · n/esc cancel"
	} else if r != nil && r.EditingTitle {
		footerWide = "type issue title  enter/tab/esc done editing"
		footerCompact = "enter/tab/esc done"
	}

	desiredW := minInt(96, maxInt(36, full.W-4))
	desiredH := minInt(34, maxInt(14, full.H-2))
	box := centeredRect(full, desiredW, desiredH)
	compact := box.W < 64
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, footerWide, footerCompact), pal)
	if inner.Empty() || r == nil {
		return 0, 0, false, mg
	}

	bg := modalBodyBg(pal)
	contentW := maxInt(1, inner.W-4)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 6)
	contentBottom := inner.Y + inner.H
	if actionBarH > 0 {
		contentBottom = actionRuleY
	}
	y := inner.Y

	// 1. Editable Title field (clickable to toggle title editing).
	var curX, curY int
	showCursor := false
	if y < contentBottom {
		lbl := "Title: "
		lblW := uniseg.StringWidth(lbl)
		fieldX := inner.X + 2 + lblW
		fieldW := maxInt(8, contentW-lblW)
		fieldBg := pal.Surface0
		lblStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true)
		if r.EditingTitle {
			fieldBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
			lblStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		}
		drawText(screen, inner.X+2, y, lblW, lbl, lblStyle)
		fillRect(screen, layout.Rect{X: fieldX, Y: y, W: fieldW, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
		mg.Buttons = append(mg.Buttons, ModalButtonHit{
			ID:   "report:focus_title",
			Rect: layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: 1},
		})
		titleText := r.Title
		if titleText == "" && !r.EditingTitle {
			drawText(screen, fieldX+1, y, maxInt(1, fieldW-2), "bug: describe the issue (press Tab to edit)", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Overlay0))
		} else {
			cur := r.TitleCursor
			if cur < 0 {
				cur = 0
			}
			if cur > len(titleText) {
				cur = len(titleText)
			}
			maxFieldW := maxInt(1, fieldW-2)
			visText := titleText
			cursorCol := uniseg.StringWidth(titleText[:cur])
			if cursorCol >= maxFieldW {
				visText = tailToWidth(titleText[:cur], maxInt(1, maxFieldW-1))
				cursorCol = uniseg.StringWidth(visText)
			}
			drawText(screen, fieldX+1, y, maxFieldW, visText, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text).Bold(r.EditingTitle))
			if r.EditingTitle {
				curX = fieldX + 1 + cursorCol
				if curX >= fieldX+fieldW {
					curX = fieldX + fieldW - 1
				}
				curY = y
				showCursor = true
			}
		}
		y++
	}

	// 2. Status / metadata banner line.
	if y < contentBottom {
		statusText := ""
		statusStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
		switch {
		case r.PickingAgent:
			statusText = "Choose a local coding agent to troubleshoot diagnostics.md (local-only, no auto-PR/submit):"
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		case r.ConfirmAction == "submit_gh":
			statusText = "⚠ Submit publicly to jmmaranan/ship-herdr via gh? [y/Enter] Confirm  [n/Esc] Cancel"
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true)
		case r.ConfirmAction == "dismiss_crash":
			statusText = "⚠ Permanently delete pending crash log? [y/Enter] Dismiss  [n/Esc] Cancel"
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true)
		case r.Submitting:
			statusText = "● Submitting sanitized report via gh…"
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true)
		case r.CreatedURL != "":
			statusText = "✓ Created: " + r.CreatedURL
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Green).Bold(true)
		case r.Error != "":
			statusText = "× " + r.Error
			statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true)
		default:
			var parts []string
			if r.HasCrash {
				if r.CrashTime != "" {
					parts = append(parts, "● Crash captured ("+r.CrashTime+")")
				} else {
					parts = append(parts, "● Pending crash log loaded")
				}
			}
			if r.ErrorCount > 0 {
				parts = append(parts, fmt.Sprintf("%d recent error(s)", r.ErrorCount))
			}
			switch {
			case r.GHChecking:
				parts = append(parts, "checking gh auth…")
			case r.GHAvailable:
				parts = append(parts, "gh ready (bug+triage)")
			default:
				parts = append(parts, "gh unavailable — use Browser or Copy")
			}
			statusText = strings.Join(parts, " · ")
			if r.HasCrash {
				statusStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true)
			}
		}
		drawText(screen, inner.X+2, y, contentW, statusText, statusStyle)
		y++
	}

	// 3. Inline local agent picker OR preview header + scrollable sanitized Markdown body.
	if r.PickingAgent && y < contentBottom {
		pickerBg := pal.Surface0
		pickerH := contentBottom - y
		if pickerH < 1 {
			pickerH = 1
		}
		fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: pickerH}, ' ', tcell.StyleDefault.Background(pickerBg).Foreground(pal.Text))
		for i, ag := range r.Agents {
			if i >= pickerH {
				break
			}
			rowY := y + i
			selected := i == r.AgentSelected
			rowBg := pickerBg
			rowFg := pal.Text
			if selected {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
				rowFg = pal.Accent
			}
			fillRect(screen, layout.Rect{X: inner.X + 2, Y: rowY, W: contentW, H: 1}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
			prefix := "  "
			if selected {
				prefix = "› "
			}
			num := ""
			if i < 9 {
				num = fmt.Sprintf("[%d] ", i+1)
			}
			label := fmt.Sprintf("%s%s%s (%s)", prefix, num, ag.Name, ag.Bin)
			drawText(screen, inner.X+3, rowY, maxInt(1, contentW-2), label, tcell.StyleDefault.Background(rowBg).Foreground(rowFg).Bold(selected))
			mg.Rows = append(mg.Rows, HitRow{
				Index: i,
				Addr:  ag.Key,
				Rect:  layout.Rect{X: inner.X + 2, Y: rowY, W: contentW, H: 1},
			})
		}
	} else if y+1 < contentBottom {
		previewW := maxInt(8, contentW-2)
		wrapped := ReportPreviewWrappedLines(r, previewW)
		if r.ScrollAnchorLine > 0 {
			m.Scroll = ReportWrappedRowForLine(r, previewW, r.ScrollAnchorLine-1)
			r.ScrollAnchorLine = 0
		}
		previewHeaderY := y
		y++
		previewH := contentBottom - y
		if previewH < 1 {
			previewH = 1
		}
		maxScroll := len(wrapped) - previewH
		if maxScroll < 0 {
			maxScroll = 0
		}
		if m.Scroll < 0 {
			m.Scroll = 0
		}
		if m.Scroll > maxScroll {
			m.Scroll = maxScroll
		}
		endLine := minInt(len(wrapped), m.Scroll+previewH)
		hdr := fmt.Sprintf("Sanitized preview (L%d-%d/%d · paths/IPs/tokens scrubbed)", minInt(m.Scroll+1, maxInt(1, len(wrapped))), endLine, len(wrapped))
		if r.BundleTrunc {
			hdr += " [truncated]"
		}
		drawText(screen, inner.X+2, previewHeaderY, contentW, hdr, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))

		prevBg := pal.Surface0
		fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: previewH}, ' ', tcell.StyleDefault.Background(prevBg).Foreground(pal.Text))
		for row := 0; row < previewH && m.Scroll+row < len(wrapped); row++ {
			ln := wrapped[m.Scroll+row]
			stLine := tcell.StyleDefault.Background(prevBg).Foreground(pal.Text)
			if strings.HasPrefix(ln, "#") {
				stLine = tcell.StyleDefault.Background(prevBg).Foreground(pal.Accent).Bold(true)
			} else if strings.HasPrefix(ln, "```") {
				stLine = tcell.StyleDefault.Background(prevBg).Foreground(pal.Overlay1)
			} else if strings.HasPrefix(ln, "- ") || strings.HasPrefix(ln, "|") {
				stLine = tcell.StyleDefault.Background(prevBg).Foreground(pal.Subtext0)
			}
			drawText(screen, inner.X+3, y+row, previewW, ln, stLine)
			mg.Rows = append(mg.Rows, HitRow{
				Index: m.Scroll + row,
				Rect:  layout.Rect{X: inner.X + 2, Y: y + row, W: contentW, H: 1},
			})
		}
	}

	// 4. Bottom action bar.
	if actionBarH > 0 {
		var btns []modalActionBtn
		switch {
		case r.PickingAgent:
			btns = []modalActionBtn{
				{"report:agent_launch", HotkeyChip{KeyHint: "↵", Label: "Launch", HotkeyIdx: -1, Tone: ChipPrimary, Compact: compact}},
				{"report:agent_cancel", HotkeyChip{KeyHint: "esc", Label: "Back", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			}
		case r.ConfirmAction == "submit_gh":
			btns = []modalActionBtn{
				{"report:confirm_yes", HotkeyChip{KeyHint: "y", Label: "Confirm Submit", HotkeyIdx: -1, Tone: ChipSuccessFill, Compact: compact}},
				{"report:confirm_no", HotkeyChip{KeyHint: "n", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			}
		case r.ConfirmAction == "dismiss_crash":
			btns = []modalActionBtn{
				{"report:confirm_yes", HotkeyChip{KeyHint: "y", Label: "Confirm Dismiss", HotkeyIdx: -1, Tone: ChipDangerFill, Compact: compact}},
				{"report:confirm_no", HotkeyChip{KeyHint: "n", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			}
		default:
			ghTone := ChipIdle
			ghLabel := "Submit gh"
			if r.Submitting {
				ghLabel = "Submitting…"
			} else if r.GHAvailable {
				ghTone = ChipSuccessFill
			}
			btns = []modalActionBtn{
				{"report:submit_gh", HotkeyChip{KeyHint: "s", Label: ghLabel, HotkeyIdx: -1, Tone: ghTone, Compact: compact}},
				{"report:browser", HotkeyChip{KeyHint: "b", Label: "Browser", HotkeyIdx: -1, Tone: ChipActive, Compact: compact}},
				{"report:copy", HotkeyChip{KeyHint: "c", Label: "Copy", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
				{"report:edit", HotkeyChip{KeyHint: "e", Label: "Edit", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
				{"report:troubleshoot", HotkeyChip{KeyHint: "t", Label: "Troubleshoot", HotkeyIdx: -1, Tone: ChipPrimaryTonal, Compact: compact}},
			}
			if r.HasCrash {
				btns = append(btns, modalActionBtn{
					"report:dismiss_crash",
					HotkeyChip{KeyHint: "d", Label: "Dismiss", HotkeyIdx: -1, Tone: ChipDanger, Compact: compact},
				})
			}
			btns = append(btns, modalActionBtn{
				"report:close",
				HotkeyChip{KeyHint: "esc", Label: "Close", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact},
			})
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return curX, curY, showCursor, mg
}

func renderInboxModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	isMobile bool,
	pal config.Palette,
	now time.Time,
) ModalGeometry {
	inbox := m.Inbox
	if inbox == nil {
		inbox = &state.InboxModalState{}
	}
	items := inbox.Items

	title := "Queued Messages"
	if inbox.FilterTarget != "" {
		title = fmt.Sprintf("Queued Messages — %s", state.MaskTargetIP(inbox.FilterTarget))
	} else if len(items) > 0 {
		title = fmt.Sprintf("Queued Messages [✉ %d]", len(items))
	}

	var box layout.Rect
	if isMobile {
		desiredH := maxInt(14, full.H-4)
		if len(items) == 0 {
			desiredH = 11
		}
		box = mobileModalRect(full, desiredH)
	} else {
		w := minInt(92, full.W-6)
		if w < 38 {
			w = maxInt(20, full.W-2)
		}
		h := minInt(28, full.H-4)
		if len(items) == 0 {
			h = minInt(12, full.H-4)
		}
		if h < 10 {
			h = maxInt(6, full.H-2)
		}
		box = centeredRect(full, w, h)
	}

	footerWide := "↑/↓ select  ↵/d deliver (D force)  a all (A force)  c copy  x discard  esc close"
	footerCompact := "↑/↓ · ↵/d deliver (D/A force) · c copy · x drop · esc"
	if len(items) == 0 {
		footerWide = "esc close"
		footerCompact = "esc close"
	}
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, footerWide, footerCompact), pal)
	if inner.Empty() || inner.W <= 4 || inner.H <= 2 {
		return mg
	}

	bg := modalBodyBg(pal)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 6)
	contentBottom := inner.Y + inner.H
	if actionBarH > 0 {
		contentBottom = actionRuleY
	}
	contentW := maxInt(1, inner.W-4)
	compact := isMobile || inner.W < 62

	y := inner.Y
	// Header subtitle line (count / filter info).
	if y < contentBottom {
		var sub string
		if len(items) == 0 {
			if inbox.FilterTarget != "" {
				sub = fmt.Sprintf("No queued messages for %s · press f for all panes", state.MaskTargetIP(inbox.FilterTarget))
			} else {
				sub = "0 queued messages across all panes"
			}
		} else {
			panes := make(map[string]struct{}, len(items))
			for _, it := range items {
				panes[it.Target] = struct{}{}
			}
			if inbox.FilterTarget != "" {
				sub = fmt.Sprintf("%d queued for %s · [f] show all panes", len(items), state.MaskTargetIP(inbox.FilterTarget))
			} else {
				sub = fmt.Sprintf("%d queued across %d pane(s)", len(items), len(panes))
			}
		}
		drawText(screen, inner.X+2, y, contentW, sub, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		y++
	}

	if len(items) == 0 {
		if y+1 < contentBottom {
			y++
			drawText(screen, inner.X+2, y, contentW, "No queued messages.", tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
			y++
		}
		if y < contentBottom {
			hintLines := wrapPlainText("Inbound ship send messages held by active typing, /menus, or busy agents appear here.", contentW)
			for _, hl := range hintLines {
				if y >= contentBottom {
					break
				}
				drawText(screen, inner.X+2, y, contentW, hl, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
				y++
			}
		}
		if actionBarH > 0 {
			var btns []modalActionBtn
			if inbox.FilterTarget != "" && st != nil && st.TotalQueuedCount() > 0 {
				btns = append(btns, modalActionBtn{"inbox:show_all", HotkeyChip{KeyHint: "f", Label: "Show All", HotkeyIdx: -1, Tone: ChipActive, Compact: compact}})
			}
			btns = append(btns, modalCloseBtn())
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
		}
		return mg
	}

	// Clamp selection & scroll.
	sel := inbox.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(items) {
		sel = len(items) - 1
	}
	inbox.Selected = sel

	availH := contentBottom - y
	if availH < 2 {
		availH = 2
	}
	// Allocate top list height (~42% of available height, bounded so preview always gets >= 4 rows when possible).
	listH := minInt(len(items), maxInt(2, (availH*42)/100))
	if availH >= 10 && listH < 3 {
		listH = minInt(len(items), 3)
	}
	if availH-listH < 4 && availH >= 6 {
		listH = availH - 4
	}
	if listH < 1 {
		listH = 1
	}
	mg.ListH = listH

	if inbox.ListScroll > sel {
		inbox.ListScroll = sel
	}
	if sel >= inbox.ListScroll+listH {
		inbox.ListScroll = sel - listH + 1
	}
	maxListScroll := len(items) - listH
	if maxListScroll < 0 {
		maxListScroll = 0
	}
	if inbox.ListScroll > maxListScroll {
		inbox.ListScroll = maxListScroll
	}
	if inbox.ListScroll < 0 {
		inbox.ListScroll = 0
	}

	// 1. Scrollable queued-message list.
	for row := 0; row < listH && inbox.ListScroll+row < len(items); row++ {
		idx := inbox.ListScroll + row
		it := items[idx]
		rowY := y + row
		if rowY >= contentBottom {
			break
		}
		isSel := idx == sel
		rowBg := bg
		rowFg := pal.Text
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			rowFg = pal.Text
		}
		fillRect(screen, layout.Rect{X: inner.X + 2, Y: rowY, W: contentW, H: 1}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
		mg.Rows = append(mg.Rows, HitRow{
			Index: idx,
			Addr:  it.Target,
			Rect:  layout.Rect{X: inner.X + 2, Y: rowY, W: contentW, H: 1},
		})

		col := inner.X + 2
		rightEdge := inner.X + 2 + contentW
		if isSel {
			drawText(screen, col, rowY, 2, "▸ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true))
		} else {
			drawText(screen, col, rowY, 2, "  ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		}
		col += 2

		// Status badge on the right: age + manual-admit / sending tag.
		age := ""
		if !it.QueuedAt.IsZero() {
			age = formatRelativeAge(now.Sub(it.QueuedAt))
		}
		rightTag := age
		tagCol := pal.Overlay1
		tagBold := false
		if it.InFlight {
			if rightTag != "" {
				rightTag = "sending… · " + rightTag
			} else {
				rightTag = "sending…"
			}
			tagCol = pal.Accent
			tagBold = true
		} else if it.NeedsManualAdmit {
			if rightTag != "" {
				rightTag = "! admit · " + rightTag
			} else {
				rightTag = "! admit"
			}
			tagCol = pal.Peach
			if tagCol == tcell.ColorDefault {
				tagCol = pal.Yellow
			}
			tagBold = true
		}
		if tw := runewidth.StringWidth(rightTag); tw > 0 && rightEdge-tw > col+10 {
			stTag := tcell.StyleDefault.Background(rowBg).Foreground(tagCol)
			if tagBold {
				stTag = stTag.Bold(true)
			}
			drawText(screen, rightEdge-tw, rowY, tw, rightTag, stTag)
			rightEdge -= tw + 2
		}

		// Left summary: "✉ sender → target · holdReason"
		sender := state.MaskTargetIP(it.SenderLabel)
		if sender == "" {
			sender = "peer"
		}
		target := state.MaskTargetIP(it.TargetLabel)
		if target == "" {
			target = state.MaskTargetIP(it.Target)
		}
		iconCol := pal.Yellow
		if it.NeedsManualAdmit && pal.Peach != tcell.ColorDefault {
			iconCol = pal.Peach
		}
		drawText(screen, col, rowY, 2, "✉ ", tcell.StyleDefault.Background(rowBg).Foreground(iconCol).Bold(true))
		col += 2

		hdr := fmt.Sprintf("%s → %s", sender, target)
		if it.HoldReason != "" && rightEdge-col > runewidth.StringWidth(hdr)+6 {
			hdr += " · " + it.HoldReason
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		if isSel {
			lblStyle = lblStyle.Bold(true)
		}
		if avail := rightEdge - col; avail > 0 {
			drawText(screen, col, rowY, avail, hdr, lblStyle)
		}
	}
	y += listH

	// 2. Divider + Selected message details & wrapped preview.
	selItem := items[sel]
	if y < contentBottom {
		fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: 1}, '─', tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		y++
	}
	if y < contentBottom {
		sender := state.MaskTargetIP(selItem.SenderLabel)
		if sender == "" {
			sender = "peer"
		}
		target := state.MaskTargetIP(selItem.TargetLabel)
		if target == "" {
			target = state.MaskTargetIP(selItem.Target)
		}
		age := "now"
		if !selItem.QueuedAt.IsZero() {
			age = formatRelativeAge(now.Sub(selItem.QueuedAt))
		}
		meta := fmt.Sprintf("From: %s  →  To: %s (%s)  ·  %s  ·  %s", sender, target, state.MaskTargetIP(selItem.Target), selItem.ID, age)
		if compact {
			meta = fmt.Sprintf("%s → %s · %s · %s", sender, target, selItem.ID, age)
		}
		drawText(screen, inner.X+2, y, contentW, meta, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
		y++
	}
	if y < contentBottom && selItem.HoldReason != "" {
		holdCol := pal.Yellow
		if selItem.NeedsManualAdmit && pal.Peach != tcell.ColorDefault {
			holdCol = pal.Peach
		}
		holdLine := "Hold: " + selItem.HoldReason
		drawText(screen, inner.X+2, y, contentW, holdLine, tcell.StyleDefault.Background(bg).Foreground(holdCol).Bold(selItem.NeedsManualAdmit))
		y++
	}
	if y < contentBottom {
		previewH := contentBottom - y
		previewW := maxInt(8, contentW-2)
		var wrapped []string
		for _, rawLn := range strings.Split(strings.ReplaceAll(selItem.Text, "\r\n", "\n"), "\n") {
			if rawLn == "" {
				wrapped = append(wrapped, "")
				continue
			}
			wrapped = append(wrapped, wrapPlainText(rawLn, previewW)...)
		}
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		maxPScroll := len(wrapped) - previewH
		if maxPScroll < 0 {
			maxPScroll = 0
		}
		if inbox.PreviewScroll > maxPScroll {
			inbox.PreviewScroll = maxPScroll
		}
		if inbox.PreviewScroll < 0 {
			inbox.PreviewScroll = 0
		}
		prevBg := pal.Surface0
		fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: previewH}, ' ', tcell.StyleDefault.Background(prevBg).Foreground(pal.Text))
		for row := 0; row < previewH && inbox.PreviewScroll+row < len(wrapped); row++ {
			drawText(screen, inner.X+3, y+row, previewW, wrapped[inbox.PreviewScroll+row], tcell.StyleDefault.Background(prevBg).Foreground(pal.Text))
		}
	}

	// 3. Bottom action bar (responsive across desktop & mobile widths).
	if actionBarH > 0 {
		var btns []modalActionBtn
		switch {
		case inner.W >= 74:
			btns = append(btns,
				modalActionBtn{"inbox:deliver", HotkeyChip{KeyHint: "↵/d", Label: "Deliver", HotkeyIdx: -1, Tone: ChipSuccessFill}},
				modalActionBtn{"inbox:deliver_all", HotkeyChip{KeyHint: "a", Label: "Deliver All", HotkeyIdx: -1, Tone: ChipActive}},
				modalActionBtn{"inbox:copy", HotkeyChip{KeyHint: "c", Label: "Copy", HotkeyIdx: -1, Tone: ChipIdle}},
				modalActionBtn{"inbox:discard", HotkeyChip{KeyHint: "x", Label: "Discard", HotkeyIdx: -1, Tone: ChipDanger}},
			)
			if inbox.FilterTarget != "" {
				btns = append(btns, modalActionBtn{"inbox:show_all", HotkeyChip{KeyHint: "f", Label: "All", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			btns = append(btns, modalCloseBtn())
		case inner.W >= 48:
			btns = append(btns,
				modalActionBtn{"inbox:deliver", HotkeyChip{KeyHint: "↵", Label: "Deliver", HotkeyIdx: -1, Tone: ChipSuccessFill, Compact: true}},
				modalActionBtn{"inbox:deliver_all", HotkeyChip{KeyHint: "a", Label: "All", HotkeyIdx: -1, Tone: ChipActive, Compact: true}},
				modalActionBtn{"inbox:copy", HotkeyChip{KeyHint: "c", Label: "Copy", HotkeyIdx: -1, Tone: ChipIdle, Compact: true}},
				modalActionBtn{"inbox:discard", HotkeyChip{KeyHint: "x", Label: "Discard", HotkeyIdx: -1, Tone: ChipDanger, Compact: true}},
				modalCloseBtn(),
			)
		default:
			btns = append(btns,
				modalActionBtn{"inbox:deliver", HotkeyChip{KeyHint: "↵", Label: "Send", HotkeyIdx: -1, Tone: ChipSuccessFill, Compact: true}},
				modalActionBtn{"inbox:deliver_all", HotkeyChip{KeyHint: "a", Label: "All", HotkeyIdx: -1, Tone: ChipActive, Compact: true}},
				modalActionBtn{"inbox:copy", HotkeyChip{KeyHint: "c", Label: "Cp", HotkeyIdx: -1, Tone: ChipIdle, Compact: true}},
				modalActionBtn{"inbox:discard", HotkeyChip{KeyHint: "x", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger, Compact: true}},
				modalCloseBtn(),
			)
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}
