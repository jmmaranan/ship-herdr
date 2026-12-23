package ui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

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
	items := st.BuildPaneTransferItems(mode, m.Query)
	pitch := modalRowPitch(full, len(items))
	if full.W >= 80 {
		pitch = 1
	}
	desiredH := modalChromeH + 5 + maxInt(1, len(items))*pitch
	box := centeredRect(full, 78, minInt(26, desiredH))
	footer := modalFooter(box.W, "↑↓ move  tab split:"+splitLabel+"  enter/click apply  esc close", "↑↓ · tab dir · enter · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// Prompt line with clickable split-direction toggle chip on the right.
	dirChip := modalChip(mg, HotkeyChip{KeyHint: "tab", Label: "split: " + splitLabel, HotkeyIdx: -1, Tone: ChipActive})
	chipW := dirChip.Width()
	queryRight := inner.X + inner.W - 1
	if inner.W >= chipW+14 {
		cx := inner.X + inner.W - chipW
		drawModalHotkeyChip(screen, cx, inner.Y, inner.X+inner.W, dirChip, pal, "pane:split_dir", &mg)
		queryRight = cx - 2
	}
	promptPrefix := " / "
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

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH <= 0 {
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, curY, true, mg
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

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching targets", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, curY, true, mg
	}

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 1

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		screen.SetContent(x, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		if it.HasProgram {
			if icon := it.Program.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				screen.SetContent(x, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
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
		drawText(screen, x, textY, kindW, kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		x += kindW

		rem := inner.X + inner.W - x - 1
		if rem > 0 {
			lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
			if idx == sel {
				lblStyle = lblStyle.Bold(true)
			}
			lblW := runewidth.StringWidth(it.Label)
			drawText(screen, x, textY, rem, it.Label, lblStyle)
			if it.Sublabel != "" && rem-lblW > 3 {
				subX := x + lblW + 2
				subMax := inner.X + inner.W - subX - 1
				if subMax > 0 {
					drawText(screen, subX, textY, subMax, it.Sublabel, tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
				}
			}
		}
	}
	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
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
	items := st.BuildNavigatorItems(m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 5 + maxInt(1, len(items))*pitch
	box := centeredRect(full, 78, minInt(26, desiredH))
	inner, mg := drawBox(screen, box, "Session Navigator", modalFooter(box.W, "↑↓ move  enter/click jump  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	// Prompt line.
	promptPrefix := " / "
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

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH <= 0 {
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, curY, true, mg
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

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matches", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		if actionBarH > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return curX, curY, true, mg
	}

	unfiltered := strings.TrimSpace(m.Query) == ""
	iconStyle := programs.IconStyle(cfg.IconStyle)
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
		rowEnd := inner.X + inner.W
		x := inner.X + 2
		if unfiltered && it.Kind == "pane" {
			x += 2
		}

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		if x < rowEnd {
			screen.SetContent(x, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		}
		x += 2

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
		if availKind := rowEnd - x; availKind > 0 {
			drawText(screen, x, textY, minInt(kindW, availKind), kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve))
		}
		x += kindW

		// Place program icon after the fixed-width kind tag so ws/pane/live tags align cleanly.
		// Reserve the 2-col icon slot when flat/searching (or on program rows with icons enabled)
		// so labels also align vertically across kinds.
		iconDrawn := false
		if it.HasProgram {
			if icon := it.Program.Icon(iconStyle); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				if x < rowEnd {
					screen.SetContent(x, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
				}
				x += 2
				iconDrawn = true
			}
		}
		if !iconDrawn && iconStyle != programs.IconStyleOff && (!unfiltered || it.HasProgram) {
			x += 2
		}

		sub := ""
		if it.Sublabel != "" {
			sub = "  " + it.Sublabel
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		lw := runewidth.StringWidth(it.Label)
		avail := rowEnd - x - 1
		if avail > 0 {
			drawText(screen, x, textY, avail, it.Label, lblStyle)
			if sub != "" && lw < avail {
				drawText(screen, x+lw, textY, avail-lw, sub, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		}
	}

	if actionBarH > 0 {
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{modalCloseBtn()})
	}
	return curX, curY, true, mg
}

func renderNewWorkspaceModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 76, 23)
	title := m.Title
	if title == "" {
		title = "New Workspace"
	}
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "enter open/create  tab/→ browse  ← up  ↑↓ move  esc cancel", "tap folder · Open Here · + Create · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// --- Row 0: Path input box with live validation / match status badge ---
	fieldY := inner.Y
	fieldX := inner.X
	fieldW := inner.W
	fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	fillRect(screen, layout.Rect{X: fieldX, Y: fieldY, W: fieldW, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))

	prompt := "▸ "
	promptW := runewidth.StringWidth(prompt)
	drawText(screen, fieldX+1, fieldY, promptW, prompt, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Focus).Bold(true))

	// Count matching child dirs and detect synthetic create row for live feedback.
	childDirCount := 0
	hasCreate := false
	for _, e := range m.DirEntries {
		switch e.Kind {
		case "dir":
			childDirCount++
		case "create":
			hasCreate = true
		}
	}

	badgeTxt := ""
	badgeFg := pal.Overlay1
	if fieldW >= 28 {
		switch {
		case m.DirExists:
			badgeTxt = " ✓ dir "
			badgeFg = pal.Green
		case m.DirFilter != "" && childDirCount > 0:
			badgeTxt = fmt.Sprintf(" %d match ", childDirCount)
			badgeFg = pal.Accent
		case hasCreate:
			badgeTxt = " + new "
			badgeFg = pal.Green
		case m.DirError == "not a directory":
			badgeTxt = " ✗ invalid "
			badgeFg = pal.Red
		case m.DirError != "" || strings.TrimSpace(m.Query) != "":
			badgeTxt = " ✗ missing "
			badgeFg = pal.Red
		}
	}
	badgeW := runewidth.StringWidth(badgeTxt)
	if badgeW > 0 && fieldW < promptW+badgeW+10 {
		badgeTxt = ""
		badgeW = 0
	}

	textX := fieldX + 1 + promptW
	textAvail := (fieldX + fieldW - 1) - badgeW - textX
	if textAvail < 1 {
		textAvail = 1
	}
	shownQuery := tailToWidth(m.Query, textAvail)
	drawText(screen, textX, fieldY, textAvail, shownQuery, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
	if badgeW > 0 {
		drawText(screen, fieldX+fieldW-badgeW, fieldY, badgeW, badgeTxt, tcell.StyleDefault.Background(fieldBg).Foreground(badgeFg).Bold(true))
	}
	curX := textX + runewidth.StringWidth(shownQuery)
	if curX >= textX+textAvail {
		curX = textX + textAvail - 1
	}
	if curX < textX {
		curX = textX
	}

	// --- Row 2: Quick helper toolbar ([↑ Up] [~ Home] [.dot] + folder count) ---
	listY := inner.Y + 2
	if inner.H >= 7 {
		barY := inner.Y + 2
		bx := fieldX
		maxX := fieldX + fieldW
		upLbl := "↑ Up"
		homeLbl := "~ Home"
		chipGap := 2
		if fieldW < 34 {
			upLbl = "↑"
			homeLbl = "~"
			chipGap = 1
		}
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: upLbl, HotkeyIdx: -1, Tone: ChipIdle}, pal, "nw:up", &mg)
		bx += chipGap
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: homeLbl, HotkeyIdx: -1, Tone: ChipIdle}, pal, "nw:home", &mg)
		bx += chipGap
		dotTone := ChipIdle
		if m.DirShowHidden {
			dotTone = ChipSecondary
		}
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: ".dot", HotkeyIdx: -1, Tone: dotTone}, pal, "nw:hidden", &mg)

		countLbl := fmt.Sprintf("%d folders", childDirCount)
		if childDirCount == 1 {
			countLbl = "1 folder"
		}
		cw := runewidth.StringWidth(countLbl)
		if maxX-bx >= cw+2 {
			drawText(screen, maxX-cw, barY, cw, countLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
		listY = inner.Y + 4
	}

	// Reserve bottom action bar ([Open Here] [Cancel]).
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 6)
	listH := (inner.Y + inner.H - actionBarH) - listY
	if listH < 0 {
		listH = 0
	}

	// --- Scrollable Folder Tree ---
	entries := m.DirEntries
	sel := m.Selected
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	if sel < 0 {
		sel = 0
	}
	m.Selected = sel

	top := m.Scroll
	if listH > 0 {
		if sel < top {
			top = sel
		}
		if sel >= top+listH {
			top = sel - listH + 1
		}
		if maxTop := len(entries) - listH; top > maxTop {
			top = maxTop
		}
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if listH > 0 {
		if m.DirError != "" {
			errMsg := "Cannot read folder: " + m.DirError
			if m.DirError == "not a directory" {
				errMsg = "Not a directory — choose another path"
			}
			drawText(screen, fieldX+1, listY, maxInt(1, fieldW-2), errMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
		} else if len(entries) == 0 {
			msg := "No matching folders — type a new path to create it"
			if m.DirFilter == "" {
				msg = "No subfolders — press Enter to open here, or type a name to create"
			}
			drawText(screen, fieldX+1, listY, maxInt(1, fieldW-2), msg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		} else {
			hasAbove := top > 0
			hasBelow := top+listH < len(entries)
			for row := 0; row < listH && top+row < len(entries); row++ {
				idx := top + row
				e := entries[idx]
				y := listY + row
				isSel := idx == sel
				rowBg := bg
				if isSel {
					rowBg = pal.SelectionBg
				}
				rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
				mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
				fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
				if isSel {
					putActiveBar(screen, inner.X, y, pal.Focus)
				}

				contentRight := inner.X + inner.W - 1
				if hasAbove || hasBelow {
					contentRight--
					if row == 0 && hasAbove {
						screen.SetContent(inner.X+inner.W-1, y, '▲', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
					} else if row == listH-1 && hasBelow {
						screen.SetContent(inner.X+inner.W-1, y, '▼', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
					}
				}

				// Right-aligned tag(s): git / current / parent / create.
				var rightTag string
				var rightCol tcell.Color
				switch e.Kind {
				case "current":
					rightTag = "current"
					if e.IsGit {
						rightTag = "git · current"
					}
					rightCol = pal.Overlay1
				case "parent":
					rightTag = "parent"
					rightCol = pal.Overlay0
				case "create":
					rightTag = "mkdir -p"
					rightCol = pal.Green
				default:
					if e.IsGit {
						rightTag = "git"
						rightCol = pal.Green
					}
				}
				rw := runewidth.StringWidth(rightTag)
				labelRight := contentRight
				if rw > 0 && labelRight-(inner.X+4) > rw+4 {
					drawText(screen, labelRight-rw, y, rw, rightTag, tcell.StyleDefault.Background(rowBg).Foreground(rightCol))
					labelRight -= rw + 2
				}

				col := inner.X + 2
				switch e.Kind {
				case "current":
					glyphStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
					nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
					if isSel {
						glyphStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
						nameStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
					}
					drawText(screen, col, y, 2, "▾ ", glyphStyle)
					col += 2
					if avail := labelRight - col; avail > 0 {
						drawText(screen, col, y, avail, e.Name, nameStyle)
					}
				case "parent":
					stPar := tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0)
					if isSel {
						stPar = tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(true)
					}
					drawText(screen, col, y, maxInt(1, labelRight-col), "↑ ..", stPar)
				case "create":
					stCreate := tcell.StyleDefault.Background(rowBg).Foreground(pal.Green)
					if isSel {
						stCreate = stCreate.Bold(true)
					}
					if avail := labelRight - col; avail > 0 {
						drawText(screen, col, y, avail, e.Name, stCreate)
					}
				default:
					if m.DirFilter == "" {
						conn := "├─ "
						if e.IsLast {
							conn = "└─ "
						}
						connW := runewidth.StringWidth(conn)
						if col+connW < labelRight {
							drawText(screen, col, y, connW, conn, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
							col += connW
						}
					}
					if col+2 < labelRight {
						drawText(screen, col, y, 2, "▸ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
						col += 2
					}
					nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
					if isSel {
						nameStyle = nameStyle.Bold(true)
					}
					if avail := labelRight - col; avail > 0 {
						drawText(screen, col, y, avail, e.Name, nameStyle)
					}
				}
			}
		}
	}

	// --- Bottom action buttons: [Open Here] [Cancel] (left-aligned, vertically centered, 1-cell gap) ---
	if actionBarH > 0 {
		openLbl := "Open Here"
		if fieldW < 28 {
			openLbl = "Open"
		}
		openHint := "↵"
		if sel >= 0 && sel < len(entries) && entries[sel].Kind == "create" {
			openHint = ""
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{
			{"nw:create", HotkeyChip{KeyHint: openHint, Label: openLbl, HotkeyIdx: -1, Tone: ChipPrimary}},
			{"cancel", HotkeyChip{KeyHint: "esc", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle}},
		})
	}

	return curX, fieldY, true, mg
}

func renderMachinesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) ModalGeometry {
	rowCount := 1 + len(st.Machines)
	pitch := modalRowPitch(full, rowCount)
	desiredH := modalChromeH + rowCount*pitch + 3
	box := centeredRect(full, 74, minInt(22, desiredH))
	inner, mg := drawBox(screen, box, "Machines (Local & SSH)", modalFooter(box.W, "enter open workspace  a add  r reconnect  d remove  esc close", "tap/enter · a/r/d · esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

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
		effTarget := mc.EffectiveTarget()
		fullLbl, _ := state.FormatMachineLabel(mc.Name, effTarget)
		info := state.MaskTargetIP(effTarget)
		if mc.Why != "" {
			info = state.MaskTargetIP(mc.Why)
		} else if mc.Error != "" {
			info = state.MaskTargetIP(mc.Error)
		}
		rows = append(rows, row{name: fullLbl, state: stLabel, info: info})
	}

	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	m.Selected = sel

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := inner.H - actionBarH
	rowH, yOff, visRows := dialogRowLayout(len(rows), listH)
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if visRows > 0 && sel >= top+visRows {
		top = sel - visRows + 1
	}
	if top > len(rows)-visRows {
		top = len(rows) - visRows
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	for ri := 0; ri < visRows && top+ri < len(rows); ri++ {
		i := top + ri
		r := rows[i]
		y := inner.Y + yOff + ri*rowH
		textY := y + rowH/2
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if i == sel {
			for dy := 0; dy < rowH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Focus)
			}
		}
		dotCol := pal.Green
		stLow := strings.ToLower(r.state)
		if strings.Contains(stLow, "fail") || strings.Contains(stLow, "lost") || strings.Contains(stLow, "unreachable") || strings.Contains(stLow, "needs_login") || strings.Contains(stLow, "disconnect") {
			dotCol = pal.Red
		} else if strings.Contains(stLow, "connect") && stLow != "connected" {
			dotCol = pal.Yellow
		}
		screen.SetContent(inner.X+2, textY, '●', nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))

		if inner.W >= 58 {
			nameW := minInt(22, maxInt(12, inner.W*32/100))
			stateW := 12
			nameX := inner.X + 4
			stateX := nameX + nameW + 1
			infoX := stateX + stateW + 1
			infoW := inner.X + inner.W - infoX - 1
			drawText(screen, nameX, textY, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			drawText(screen, stateX, textY, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			if infoW > 0 {
				drawText(screen, infoX, textY, infoW, r.info, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		} else {
			// Compact narrow layout: name on left, right-aligned status badge.
			stateW := minInt(runewidth.StringWidth(r.state), maxInt(6, inner.W/3))
			nameW := inner.W - stateW - 6
			if nameW > 0 {
				drawText(screen, inner.X+4, textY, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			}
			if stateW > 0 {
				drawText(screen, inner.X+inner.W-stateW-1, textY, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			}
		}
	}

	if actionBarH > 0 {
		btns := []modalActionBtn{
			{"open", HotkeyChip{KeyHint: "↵", Label: "Open", HotkeyIdx: -1, Tone: ChipPrimary}},
			{"add", HotkeyChip{KeyHint: "a", Label: "Add", HotkeyIdx: -1, Tone: ChipIdle}},
		}
		if sel > 0 {
			reconnChip := HotkeyChip{KeyHint: "r", Label: "Reconnect", HotkeyIdx: -1, Tone: ChipWarn}
			remChip := HotkeyChip{KeyHint: "d", Label: "Delete", HotkeyIdx: -1, Tone: ChipDanger}
			if inner.W < 46 {
				reconnChip = HotkeyChip{KeyHint: "r", Label: "Retry", HotkeyIdx: -1, Tone: ChipWarn}
				remChip = HotkeyChip{KeyHint: "d", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger}
			}
			btns = append(btns,
				modalActionBtn{"reconnect", reconnChip},
				modalActionBtn{"remove", remChip},
			)
		}
		btns = append(btns, modalCloseBtn())
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// renderTabListModal displays every tab in the active workspace in exact tab order
// (tabs to the left of the active tab above, active tab highlighted, tabs to the right below),
// opened by tapping the single active tab pill on mobile.
func renderTabListModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) ModalGeometry {
	ws := st.CurrentWorkspace()
	title := "Tabs"
	if ws != nil && ws.Name != "" {
		title = "Tabs · " + state.MaskTargetIP(ws.Name)
	}
	tabCount := 1
	if ws != nil && len(ws.Tabs) > 0 {
		tabCount = len(ws.Tabs)
	}
	desiredH := modalChromeH + tabCount*modalRowPitch(full, tabCount) + 3
	maxW := 70
	if m.HasAnchor {
		maxW = 64
	}
	box := anchoredModalRect(full, maxW, minInt(22, desiredH), m)
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter switch  n new  r rename  d close tab  esc close", "tap · n new · r rename · d close"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := inner.H - actionBarH
	if listH < 0 {
		listH = 0
	}

	if ws == nil || len(ws.Tabs) == 0 {
		if listH > 0 {
			drawText(screen, inner.X+2, inner.Y+listH/2, maxInt(1, inner.W-4), "No tabs open", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	} else {
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(ws.Tabs) {
			sel = len(ws.Tabs) - 1
		}
		m.Selected = sel

		rowH, yOff, visRows := dialogRowLayout(len(ws.Tabs), listH)
		top := m.Scroll
		if sel < top {
			top = sel
		}
		if visRows > 0 && sel >= top+visRows {
			top = sel - visRows + 1
		}
		if top > len(ws.Tabs)-visRows {
			top = len(ws.Tabs) - visRows
		}
		if top < 0 {
			top = 0
		}
		m.Scroll = top

		iconStyle := programs.IconStyle(cfg.IconStyle)
		for ri := 0; ri < visRows && top+ri < len(ws.Tabs); ri++ {
			idx := top + ri
			tab := ws.Tabs[idx]
			y := inner.Y + yOff + ri*rowH
			textY := y + rowH/2
			isSel := idx == sel
			isActive := idx == ws.ActiveTab

			rowBg := bg
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			}
			rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
			mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
			fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
			if isSel {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Focus)
				}
			} else if isActive {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Accent)
				}
			}

			col := inner.X + 2
			rightX := inner.X + inner.W - 2
			if rightX <= col {
				rightX = inner.X + inner.W - 1
			}

			status, unseen := st.TabStatus(tab)
			if status == "working" || status == "blocked" || status == "error" || status == "done" {
				dot, dotCol := StatusDotForWordStyled(status, unseen, cfg.StatusIndicators, pal)
				if rightX > col+4 {
					screen.SetContent(rightX, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
					rightX -= 2
				}
			}
			if isActive {
				badge := "current"
				bw := runewidth.StringWidth(badge)
				if rightX-bw > col+6 {
					drawText(screen, rightX-bw, textY, bw, badge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true))
					rightX -= bw + 2
				}
			} else if tab.Layout != nil && tab.Layout.PaneCount() > 1 {
				badge := fmt.Sprintf("%dp", tab.Layout.PaneCount())
				bw := runewidth.StringWidth(badge)
				if rightX-bw > col+6 {
					drawText(screen, rightX-bw, textY, bw, badge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
					rightX -= bw + 2
				}
			}

			numStr := fmt.Sprintf("%d: ", idx+1)
			numW := runewidth.StringWidth(numStr)
			drawText(screen, col, textY, numW, numStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Bold(isActive || isSel))
			col += numW

			_, _, prog := st.TabLeadPane(tab)
			if ic := prog.Icon(iconStyle); ic != 0 && col+2 < rightX {
				icCol := prog.Color
				if icCol == tcell.ColorDefault {
					icCol = pal.Accent
				}
				screen.SetContent(col, textY, ic, nil, tcell.StyleDefault.Background(rowBg).Foreground(icCol))
				col += 2
			}

			if avail := rightX - col; avail > 0 {
				name := state.MaskTargetIP(st.TabDisplayName(tab))
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
				if isSel || isActive {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, col, textY, avail, name, stLbl)
			}
		}
	}

	if actionBarH > 0 {
		var btns []modalActionBtn
		hasTabs := ws != nil && len(ws.Tabs) > 0
		if inner.W >= 54 {
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:switch", HotkeyChip{KeyHint: "↵", Label: "Switch", HotkeyIdx: -1, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"tab:new", HotkeyChip{KeyHint: "n", Label: "New Tab", HotkeyIdx: -1, Tone: ChipIdle}})
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:rename", HotkeyChip{KeyHint: "r", Label: "Rename", HotkeyIdx: -1, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"tab:close", HotkeyChip{KeyHint: "d", Label: "Close Tab", HotkeyIdx: -1, Tone: ChipDanger}})
			}
		} else {
			swLbl, renLbl := "Switch", "Rename"
			if inner.W < 28 {
				swLbl, renLbl = "Go", "Ren"
			}
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:switch", HotkeyChip{KeyHint: "↵", Label: swLbl, HotkeyIdx: -1, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"tab:new", HotkeyChip{KeyHint: "n", Label: "New", HotkeyIdx: -1, Tone: ChipIdle}})
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:rename", HotkeyChip{KeyHint: "r", Label: renLbl, HotkeyIdx: -1, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"tab:close", HotkeyChip{KeyHint: "d", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger}})
			}
		}
		btns = append(btns, modalCloseBtn())
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// renderPaneListModal displays every pane in the active tab in layout order alongside live
// status indicators and pane actions (focus, split, zoom, rename, close pane), opened by
// clicking or tapping any pane's title bar.
func renderPaneListModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) ModalGeometry {
	tab := st.CurrentTab()
	title := "Panes"
	if tab != nil {
		if tn := state.MaskTargetIP(st.TabDisplayName(tab)); tn != "" {
			title = "Panes · " + tn
		}
	}
	var paneIDs []layout.PaneID
	if tab != nil && tab.Layout != nil {
		paneIDs = tab.Layout.PaneIDs()
	}
	paneCount := len(paneIDs)
	if paneCount < 1 {
		paneCount = 1
	}
	var selPane *state.Pane
	if tab != nil && len(paneIDs) > 0 && m.Selected >= 0 && m.Selected < len(paneIDs) {
		selPane = tab.Panes[paneIDs[m.Selected]]
	}
	estBox := anchoredModalRect(full, 96, 12, m)
	estInnerW := maxInt(1, estBox.W-4)
	sw, _ := screen.Size()
	desktopCtrl := sw >= 80
	btns := paneListActionButtons(st, tab, paneIDs, selPane, estInnerW)
	actionRows, _, _ := layoutWrappedModalActionBar(estInnerW, desktopCtrl, btns)
	numActionRows := len(actionRows)
	if numActionRows < 1 {
		numActionRows = 1
	}
	desiredH := modalChromeH + paneCount*modalRowPitch(full, paneCount) + numActionRows + 2
	box := anchoredModalRect(full, 96, minInt(22, desiredH), m)
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter focus  v/- split  t/u stack  K keep  z zoom  ! break  r rename  d close  esc", "tap · v split · u unstack · K keep · r rename · d close"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayoutMulti(inner, 3, numActionRows)
	listH := inner.H - actionBarH
	if listH < 0 {
		listH = 0
	}
	mg.ListH = listH

	if tab == nil || len(paneIDs) == 0 {
		if listH > 0 {
			drawText(screen, inner.X+2, inner.Y+listH/2, maxInt(1, inner.W-4), "No panes open", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	} else {
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(paneIDs) {
			sel = len(paneIDs) - 1
		}
		m.Selected = sel

		rowH, yOff, visRows := dialogRowLayout(len(paneIDs), listH)
		top := m.Scroll
		if sel < top {
			top = sel
		}
		if visRows > 0 && sel >= top+visRows {
			top = sel - visRows + 1
		}
		if top > len(paneIDs)-visRows {
			top = len(paneIDs) - visRows
		}
		if top < 0 {
			top = 0
		}
		m.Scroll = top

		iconStyle := programs.IconStyle(cfg.IconStyle)
		for ri := 0; ri < visRows && top+ri < len(paneIDs); ri++ {
			idx := top + ri
			pid := paneIDs[idx]
			pane := tab.Panes[pid]
			y := inner.Y + yOff + ri*rowH
			textY := y + rowH/2
			isSel := idx == sel
			isFocused := tab.Layout != nil && tab.Layout.Focus == pid

			rowBg := bg
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			}
			rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
			mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
			fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
			if isSel {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Focus)
				}
			} else if isFocused {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Accent)
				}
			}

			col := inner.X + 2
			rightX := inner.X + inner.W - 2
			if rightX <= col {
				rightX = inner.X + inner.W - 1
			}

			var addr, word string
			var t *hc.Terminal
			if pane != nil {
				addr = state.MaskTargetIP(pane.TerminalAddr)
				t = st.Terminals[pane.TerminalAddr]
				word, _, _, _ = st.TerminalStatus(pane.TerminalAddr)
			}

			dot, dotCol := StatusDotForWordStyled(word, false, cfg.StatusIndicators, pal)
			if rightX > col+4 {
				screen.SetContent(rightX, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
				rightX -= 2
			}
			var rightMeta []string
			if word != "" {
				rightMeta = append(rightMeta, word)
			}
			if addr != "" && inner.W >= 42 {
				rightMeta = append(rightMeta, addr)
			}
			if t != nil && t.Keep {
				rightMeta = append(rightMeta, "keep")
			}
			if isFocused {
				if tab.Zoomed {
					rightMeta = append(rightMeta, "zoomed")
				} else if len(paneIDs) > 1 {
					rightMeta = append(rightMeta, "focused")
				}
			}
			if pane != nil {
				if qCount := st.TerminalQueuedCount(pane.TerminalAddr); qCount > 0 {
					qBadge := fmt.Sprintf("[✉ %d]", qCount)
					qw := runewidth.StringWidth(qBadge)
					if rightX-qw > col+8 {
						drawText(screen, rightX-qw, textY, qw, qBadge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
						rightX -= qw + 2
					}
				}
			}
			if len(rightMeta) > 0 {
				metaStr := strings.Join(rightMeta, " · ")
				mw := runewidth.StringWidth(metaStr)
				if rightX-mw > col+8 {
					metaStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
					if isFocused {
						metaStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
					}
					drawText(screen, rightX-mw, textY, mw, metaStr, metaStyle)
					rightX -= mw + 2
				}
			}

			numStr := fmt.Sprintf("%d: ", idx+1)
			numW := runewidth.StringWidth(numStr)
			drawText(screen, col, textY, numW, numStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Bold(isFocused || isSel))
			col += numW

			prog := programs.Resolve(t)
			if ic := prog.Icon(iconStyle); ic != 0 && col+2 < rightX {
				icCol := prog.Color
				if icCol == tcell.ColorDefault {
					icCol = pal.Accent
				}
				screen.SetContent(col, textY, ic, nil, tcell.StyleDefault.Background(rowBg).Foreground(icCol))
				col += 2
			}

			if avail := rightX - col; avail > 0 {
				name := state.TerminalCustomName(t, pane)
				if name == "" {
					if prog.Name != "" {
						name = prog.Name
					} else if t != nil {
						name = t.DisplayName()
					}
				}
				if name == "" {
					name = addr
				}
				name = state.MaskTargetIP(name)
				if pane != nil && pane.PendingResume != nil {
					name += "  " + formatPendingResumeSummary(pane.PendingResume)
				}
				if tab != nil && tab.Layout != nil && pane != nil {
					if peers, _ := tab.Layout.StackPeers(pane.ID); len(peers) > 1 {
						pos := 1
						for pi, pid := range peers {
							if pid == pane.ID {
								pos = pi + 1
								break
							}
						}
						name += fmt.Sprintf("  [stack %d/%d]", pos, len(peers))
					}
				}
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
				if isSel || isFocused {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, col, textY, avail, name, stLbl)
			}
		}
	}

	if actionBarH > 0 {
		if inner.W != estInnerW {
			btns = paneListActionButtons(st, tab, paneIDs, selPane, inner.W)
		}
		drawWrappedModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

func paneListActionButtons(
	st *state.AppState,
	tab *state.Tab,
	paneIDs []layout.PaneID,
	selPane *state.Pane,
	innerW int,
) []modalActionBtn {
	var btns []modalActionBtn
	hasPanes := tab != nil && len(paneIDs) > 0
	hasPendingResume := selPane != nil && selPane.PendingResume != nil
	selQueued := 0
	if selPane != nil {
		selQueued = st.TerminalQueuedCount(selPane.TerminalAddr)
	}
	resumeTone := ChipSuccess
	if hasPendingResume && selPane.PendingResume.NeedsPick {
		resumeTone = ChipIdle
	}
	multiOrZoomed := tab != nil && (len(paneIDs) > 1 || tab.Zoomed)
	inStack := false
	if tab != nil && tab.Layout != nil && selPane != nil {
		if peers, _ := tab.Layout.StackPeers(selPane.ID); len(peers) > 1 {
			inStack = true
		}
	}
	zoomLbl := "Zoom"
	if tab != nil && tab.Zoomed {
		zoomLbl = "Unzoom"
	}
	isWidget := selPane != nil && selPane.IsWidget()
	canKeep := !isWidget && selPane != nil && selPane.TerminalAddr != ""
	var selTerm *hc.Terminal
	if canKeep {
		selTerm = st.Terminals[selPane.TerminalAddr]
	}
	kept := selTerm != nil && selTerm.Keep
	keepBtn := func(compact bool) modalActionBtn {
		lbl, tone := "+Keep", ChipIdle
		if compact {
			lbl = "+Kp"
		}
		if kept {
			lbl, tone = "-Keep", ChipActive
			if compact {
				lbl = "-Kp"
			}
		}
		return modalActionBtn{"pane:keep", HotkeyChip{KeyHint: "K", Label: lbl, HotkeyIdx: -1, Tone: tone}}
	}
	appendWidgetChips := func(compact bool) {
		if !isWidget {
			return
		}
		switch selPane.Widget {
		case state.WidgetFiles, state.WidgetChanges:
			if compact {
				btns = append(btns,
					modalActionBtn{"pane:widget_hidden", HotkeyChip{KeyHint: ".", Label: "Dot", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_wrap", HotkeyChip{KeyHint: "w", Label: "Wrap", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_refresh", HotkeyChip{KeyHint: "r", Label: "Ref", HotkeyIdx: -1, Tone: ChipIdle}},
				)
			} else {
				btns = append(btns,
					modalActionBtn{"pane:widget_hidden", HotkeyChip{KeyHint: ".", Label: "Hidden", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_wrap", HotkeyChip{KeyHint: "w", Label: "Wrap", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_refresh", HotkeyChip{KeyHint: "r", Label: "Refresh", HotkeyIdx: -1, Tone: ChipIdle}},
				)
			}
		case state.WidgetHerd:
			if compact {
				btns = append(btns,
					modalActionBtn{"pane:widget_group", HotkeyChip{KeyHint: "g", Label: "Grp", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_sort", HotkeyChip{KeyHint: "o", Label: "Srt", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_attn", HotkeyChip{KeyHint: "f", Label: "Attn", HotkeyIdx: -1, Tone: ChipIdle}},
				)
			} else {
				btns = append(btns,
					modalActionBtn{"pane:widget_group", HotkeyChip{KeyHint: "g", Label: "Group", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_sort", HotkeyChip{KeyHint: "o", Label: "Sort", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"pane:widget_attn", HotkeyChip{KeyHint: "f", Label: "Attn", HotkeyIdx: -1, Tone: ChipIdle}},
				)
			}
		case state.WidgetSpaces:
			lbl := "Worktrees"
			if compact {
				lbl = "WT"
			}
			btns = append(btns, modalActionBtn{"pane:widget_worktrees", HotkeyChip{KeyHint: "w", Label: lbl, HotkeyIdx: -1, Tone: ChipIdle}})
		}
	}
	switch {
	case innerW >= 88:
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{KeyHint: "↵", Label: "Focus", HotkeyIdx: -1, Tone: ChipPrimary}})
		}
		if selQueued > 0 {
			btns = append(btns, modalActionBtn{"pane:inbox", HotkeyChip{KeyHint: "I", Label: fmt.Sprintf("Queued messages (%d)", selQueued), HotkeyIdx: -1, Tone: ChipActive}})
		}
		if hasPendingResume {
			btns = append(btns, modalActionBtn{"pane:resume", HotkeyChip{KeyHint: "R", Label: "Resume", HotkeyIdx: -1, Tone: resumeTone}})
			btns = append(btns, modalActionBtn{"pane:clear_resume", HotkeyChip{KeyHint: "C", Label: "Clear Resume", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		appendWidgetChips(false)
		if inStack {
			btns = append(btns, modalActionBtn{"pane:unstack", HotkeyChip{KeyHint: "u", Label: "Unstack", HotkeyIdx: -1, Tone: ChipActive}})
			btns = append(btns, modalActionBtn{"pane:stack_prev", HotkeyChip{KeyHint: "[", Label: "Prev", HotkeyIdx: -1, Tone: ChipIdle}})
			btns = append(btns, modalActionBtn{"pane:stack_next", HotkeyChip{KeyHint: "]", Label: "Next", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{KeyHint: "v", Label: "V-Split", HotkeyIdx: -1, Tone: ChipIdle}})
		btns = append(btns, modalActionBtn{"pane:split_h", HotkeyChip{KeyHint: "-", Label: "H-Split", HotkeyIdx: -1, Tone: ChipIdle}})
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:stack_new", HotkeyChip{KeyHint: "t", Label: "+Stack", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if tab != nil && len(paneIDs) > 1 {
			btns = append(btns, modalActionBtn{"pane:stack_neighbor", HotkeyChip{KeyHint: "S", Label: "Stack", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if multiOrZoomed {
			btns = append(btns, modalActionBtn{"pane:zoom", HotkeyChip{KeyHint: "z", Label: zoomLbl, HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if tab != nil && len(paneIDs) > 1 {
			btns = append(btns, modalActionBtn{"pane:break", HotkeyChip{KeyHint: "!", Label: "Break", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if hasPanes {
			if canKeep {
				btns = append(btns, keepBtn(false))
			}
			if !isWidget {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{KeyHint: "r", Label: "Rename", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{KeyHint: "d", Label: "Close Pane", HotkeyIdx: -1, Tone: ChipDanger}})
		}
	case innerW >= 62:
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{KeyHint: "↵", Label: "Focus", HotkeyIdx: -1, Tone: ChipPrimary}})
		}
		if selQueued > 0 {
			btns = append(btns, modalActionBtn{"pane:inbox", HotkeyChip{KeyHint: "I", Label: fmt.Sprintf("Queued (%d)", selQueued), HotkeyIdx: -1, Tone: ChipActive}})
		}
		if hasPendingResume {
			btns = append(btns, modalActionBtn{"pane:resume", HotkeyChip{KeyHint: "R", Label: "Resume", HotkeyIdx: -1, Tone: resumeTone}})
			btns = append(btns, modalActionBtn{"pane:clear_resume", HotkeyChip{KeyHint: "C", Label: "Clr Res", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		appendWidgetChips(false)
		if inStack {
			btns = append(btns, modalActionBtn{"pane:unstack", HotkeyChip{KeyHint: "u", Label: "Unstack", HotkeyIdx: -1, Tone: ChipActive}})
			btns = append(btns, modalActionBtn{"pane:stack_prev", HotkeyChip{KeyHint: "[", Label: "Prev", HotkeyIdx: -1, Tone: ChipIdle}})
			btns = append(btns, modalActionBtn{"pane:stack_next", HotkeyChip{KeyHint: "]", Label: "Next", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{KeyHint: "v", Label: "V-Split", HotkeyIdx: -1, Tone: ChipIdle}})
		btns = append(btns, modalActionBtn{"pane:split_h", HotkeyChip{KeyHint: "-", Label: "H-Split", HotkeyIdx: -1, Tone: ChipIdle}})
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:stack_new", HotkeyChip{KeyHint: "t", Label: "+Stack", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if tab != nil && len(paneIDs) > 1 {
			btns = append(btns, modalActionBtn{"pane:stack_neighbor", HotkeyChip{KeyHint: "S", Label: "Stack", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if multiOrZoomed {
			btns = append(btns, modalActionBtn{"pane:zoom", HotkeyChip{KeyHint: "z", Label: zoomLbl, HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if tab != nil && len(paneIDs) > 1 {
			btns = append(btns, modalActionBtn{"pane:break", HotkeyChip{KeyHint: "!", Label: "Break", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		if hasPanes {
			if canKeep {
				btns = append(btns, keepBtn(false))
			}
			if !isWidget {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{KeyHint: "r", Label: "Rename", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{KeyHint: "d", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger}})
		}
	case innerW >= 34:
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{KeyHint: "↵", Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary}})
		}
		if selQueued > 0 {
			btns = append(btns, modalActionBtn{"pane:inbox", HotkeyChip{KeyHint: "I", Label: fmt.Sprintf("✉ %d", selQueued), HotkeyIdx: -1, Tone: ChipActive}})
		}
		if hasPendingResume {
			btns = append(btns, modalActionBtn{"pane:resume", HotkeyChip{KeyHint: "R", Label: "Resume", HotkeyIdx: -1, Tone: resumeTone}})
			btns = append(btns, modalActionBtn{"pane:clear_resume", HotkeyChip{KeyHint: "C", Label: "Clr", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		appendWidgetChips(true)
		if inStack {
			btns = append(btns, modalActionBtn{"pane:unstack", HotkeyChip{KeyHint: "u", Label: "Unstack", HotkeyIdx: -1, Tone: ChipActive}})
		}
		btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{KeyHint: "v", Label: "Split", HotkeyIdx: -1, Tone: ChipIdle}})
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:stack_new", HotkeyChip{KeyHint: "t", Label: "+Stk", HotkeyIdx: -1, Tone: ChipIdle}})
			if canKeep {
				btns = append(btns, keepBtn(false))
			}
			if !isWidget {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{KeyHint: "r", Label: "Ren", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{KeyHint: "d", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger}})
		}
	default:
		if hasPanes {
			btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{KeyHint: "↵", Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary}})
		}
		if selQueued > 0 {
			btns = append(btns, modalActionBtn{"pane:inbox", HotkeyChip{KeyHint: "I", Label: fmt.Sprintf("✉%d", selQueued), HotkeyIdx: -1, Tone: ChipActive}})
		}
		if hasPendingResume {
			btns = append(btns, modalActionBtn{"pane:resume", HotkeyChip{KeyHint: "R", Label: "Res", HotkeyIdx: -1, Tone: resumeTone}})
			btns = append(btns, modalActionBtn{"pane:clear_resume", HotkeyChip{KeyHint: "C", Label: "Clr", HotkeyIdx: -1, Tone: ChipIdle}})
		}
		appendWidgetChips(true)
		if inStack {
			btns = append(btns, modalActionBtn{"pane:unstack", HotkeyChip{KeyHint: "u", Label: "Uns", HotkeyIdx: -1, Tone: ChipActive}})
		}
		btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{KeyHint: "v", Label: "Spl", HotkeyIdx: -1, Tone: ChipIdle}})
		if hasPanes {
			if canKeep {
				btns = append(btns, keepBtn(true))
			}
			if !isWidget {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{KeyHint: "r", Label: "Ren", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{KeyHint: "d", Label: "Del", HotkeyIdx: -1, Tone: ChipDanger}})
		}
	}
	btns = append(btns, modalCloseBtn())
	return btns
}
