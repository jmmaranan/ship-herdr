package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

const boardHitColStride = 10000

// EncodeBoardHitIndex packs a (col, cardIdx) pair into a ModalGeometry HitRow.Index.
func EncodeBoardHitIndex(col, cardIdx int) int {
	return col*boardHitColStride + cardIdx
}

// DecodeBoardHitIndex unpacks a HitRow.Index produced by EncodeBoardHitIndex.
func DecodeBoardHitIndex(raw int) (col, cardIdx int) {
	if raw < 0 {
		return -1, -1
	}
	return raw / boardHitColStride, raw % boardHitColStride
}

func formatShelfTag(entry state.AgentEntry, now time.Time) string {
	if entry.Snoozed {
		if entry.SnoozeUntil > 0 && entry.SnoozeMode != "change" {
			rem := time.Unix(entry.SnoozeUntil, 0).Sub(now)
			if rem < time.Minute {
				return "zz<1m"
			}
			return "zz" + formatRelativeAge(rem)
		}
		return "zz"
	}
	if entry.Settled {
		return "settled"
	}
	return ""
}

func boardColumnAccent(col int, pal config.Palette) (rune, tcell.Color) {
	switch col {
	case 0:
		return '●', pal.Red
	case 1:
		return '◐', pal.Accent
	case 2:
		return '✓', pal.Green
	default:
		return '○', pal.Overlay1
	}
}

func renderBoardModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	isMobile bool,
	pal config.Palette,
	now time.Time,
) (int, int, bool, ModalGeometry) {
	box := full
	if full.W >= 90 && full.H >= 16 {
		box = full.Inset(layout.EdgesAll(1))
	}
	rawCols, shelvedCount := st.BuildBoardColumns(now, m.BoardShowShelved, m.BoardShowAll)
	cols, matchedCount, totalCount := state.FilterBoardColumns(rawCols, m.Query)

	activeCol := m.BoardCol
	if activeCol < 0 {
		activeCol = 0
	}
	if activeCol > 3 {
		activeCol = 3
	}
	var resolvedSel [4]int
	var shownAddr [4]string
	for ci := 0; ci < 4; ci++ {
		entries := cols[ci].Entries
		if len(entries) == 0 {
			continue
		}
		sel := -1
		if addr := m.BoardSelAddr[ci]; addr != "" {
			for idx, e := range entries {
				if e.TerminalAddr == addr {
					sel = idx
					break
				}
			}
		}
		if sel < 0 {
			sel = m.BoardSel[ci]
			if sel < 0 {
				sel = 0
			}
			if sel >= len(entries) {
				sel = len(entries) - 1
			}
		}
		resolvedSel[ci] = sel
		shownAddr[ci] = entries[sel].TerminalAddr
	}

	title := "Agent Board"
	compactFooter := "1-4 tabs · ↑↓ move · enter focus · y/n · r · s · z · esc"
	if isMobile {
		compactFooter = "tap tab · tap select · 2x focus · swipe scroll · esc"
	}
	footer := modalFooter(
		box.W,
		"h/j/k/l or 1-4 navigate  ·  * pin  ·  actions below  ·  esc close",
		compactFooter,
	)
	inner, mg := drawBox(screen, box, title, footer, pal)
	mg.BoardShownAddr = shownAddr
	mg.DesktopCtrl = !isMobile
	bg := modalBodyBg(pal)
	curX, curY, curVisible, mg := renderBoardIntoRect(screen, inner, bg, st, m, cfg, isMobile, full.W >= 84, true, mg, cols, shelvedCount, matchedCount, totalCount, activeCol, resolvedSel, shownAddr, pal, now)
	return curX, curY, curVisible, mg
}

func renderBoardIntoRect(
	screen tcell.Screen,
	inner layout.Rect,
	bg tcell.Color,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	isMobile bool,
	wideBoard bool,
	showClose bool,
	mg ModalGeometry,
	cols [4]state.BoardColumn,
	shelvedCount, matchedCount, totalCount, activeCol int,
	resolvedSel [4]int,
	shownAddr [4]string,
	pal config.Palette,
	now time.Time,
) (int, int, bool, ModalGeometry) {
	if inner.Empty() || inner.H < 5 {
		if !inner.Empty() && showClose {
			drawModalActionBar(screen, inner, -1, inner.Y+inner.H-1, pal, &mg, []modalActionBtn{modalCloseBtn()})
		}
		return 0, 0, false, mg
	}

	iconStyle := programs.IconStyle(cfg.IconStyle)
	if iconStyle == "" {
		iconStyle = programs.IconStyleUnicode
	}

	// Reserve bottom 2 rows for action bar when height allows, or a compact 1-row bar on ultra-short screens
	// so full-screen mobile Board always exposes a touchable Close button.
	actionBarY := inner.Y + inner.H - 1
	actionRuleY := inner.Y + inner.H - 2
	showActionBar := inner.H >= 2
	if inner.H < 8 {
		actionRuleY = -1
	}

	var curX, curY int
	curVisible := false

	drawFilterRow := func(y int, leftLabel string, leftColor tcell.Color, leftBold bool) {
		rightX := inner.X + inner.W - 1
		compactChips := isMobile && inner.W < 40
		chipGap := 2
		if compactChips {
			chipGap = 1
		}
		allLbl := "All"
		allTone := ChipIdle
		if m.BoardShowAll {
			allLbl = "All✓"
			allTone = ChipSecondary
		}
		allChip := modalChip(mg, HotkeyChip{KeyHint: "a", Label: allLbl, HotkeyIdx: -1, Tone: allTone, Compact: compactChips})
		if aw := allChip.Width(); rightX-aw >= inner.X+1 {
			ax := rightX - aw
			drawModalHotkeyChip(screen, ax, y, rightX+1, allChip, pal, "board:all", &mg)
			rightX = ax - 1
		}

		shelfLbl := fmt.Sprintf("Shelved %d", shelvedCount)
		shelfTone := ChipIdle
		if m.BoardShowShelved {
			shelfTone = ChipSecondary
		}
		shelfChip := modalChip(mg, HotkeyChip{KeyHint: "S", Label: shelfLbl, HotkeyIdx: -1, Tone: shelfTone, Compact: compactChips})
		if sw := shelfChip.Width(); rightX-sw >= inner.X+1 {
			sx := rightX - sw
			drawModalHotkeyChip(screen, sx, y, rightX+1, shelfChip, pal, "board:shelved", &mg)
			rightX = sx - chipGap
		}

		searchOpen := m.BoardSearchActive || strings.TrimSpace(m.Query) != ""
		if searchOpen {
			fieldW := rightX - (inner.X + 1)
			if fieldW >= 6 {
				fieldX := inner.X + 1
				fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
				fillRect(screen, layout.Rect{X: fieldX, Y: y, W: fieldW, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
				if wideBoard && inner.H >= 12 && y+1 < inner.Y+inner.H {
					fillRect(screen, layout.Rect{X: fieldX, Y: y + 1, W: fieldW, H: 1}, '▔', tcell.StyleDefault.Background(bg).Foreground(fieldBg))
				}
				mg.Buttons = append(mg.Buttons, ModalButtonHit{
					ID:   "board:search",
					Rect: layout.Rect{X: fieldX, Y: y, W: fieldW, H: 1},
				})
				drawText(screen, fieldX, y, 3, " / ", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Focus).Bold(true))

				badgeTxt := ""
				badgeFg := pal.Overlay1
				if strings.TrimSpace(m.Query) != "" && fieldW >= 18 {
					if matchedCount == 0 {
						badgeTxt = " 0 matches "
						badgeFg = pal.Red
					} else {
						badgeTxt = fmt.Sprintf(" %d/%d ", matchedCount, totalCount)
						badgeFg = pal.Accent
					}
				}
				badgeW := runewidth.StringWidth(badgeTxt)
				if badgeW > 0 && fieldW-3-badgeW >= 4 {
					drawText(screen, fieldX+fieldW-badgeW, y, badgeW, badgeTxt, tcell.StyleDefault.Background(fieldBg).Foreground(badgeFg).Bold(true))
				} else {
					badgeW = 0
				}

				textX := fieldX + 3
				textAvail := fieldW - 3 - badgeW - 1
				if textAvail < 1 {
					textAvail = maxInt(0, fieldW-3)
				}
				if m.Query == "" {
					if textAvail > 0 {
						drawText(screen, textX, y, textAvail, "filter agents…", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Overlay0))
					}
					if m.BoardSearchActive {
						curX, curY, curVisible = textX, y, true
					}
				} else if textAvail > 0 {
					shown := tailToWidth(m.Query, textAvail)
					drawText(screen, textX, y, textAvail, shown, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
					if m.BoardSearchActive {
						cx := textX + runewidth.StringWidth(shown)
						if cx >= textX+textAvail {
							cx = textX + textAvail - 1
						}
						if cx < textX {
							cx = textX
						}
						curX, curY, curVisible = cx, y, true
					}
				}
			}
			return
		}

		searchLbl := "Filter"
		if isMobile || inner.W < 64 {
			searchLbl = "/"
		}
		searchChip := modalChip(mg, HotkeyChip{KeyHint: "/", Label: searchLbl, HotkeyIdx: -1, Tone: ChipIdle})
		if isMobile || inner.W < 64 {
			searchChip = HotkeyChip{Label: "/", HotkeyIdx: -1, Tone: ChipIdle, Compact: compactChips}
		}
		// Always reserve the compact '/' touch trigger on mobile (truncating the column header if needed
		// on ultra-narrow 32-col phones); on desktop keep room for the left summary.
		minLeftX := inner.X + 1
		if !isMobile {
			minLeftX += maxInt(10, runewidth.StringWidth(leftLabel)+2)
		}
		if fw := searchChip.Width(); rightX-fw >= minLeftX {
			fx := rightX - fw
			drawModalHotkeyChip(screen, fx, y, rightX+1, searchChip, pal, "board:search", &mg)
			rightX = fx - chipGap
		}

		if avail := rightX - (inner.X + 1); avail > 3 && leftLabel != "" {
			stLeft := tcell.StyleDefault.Background(bg).Foreground(leftColor)
			if leftBold {
				stLeft = stLeft.Bold(true)
			}
			drawText(screen, inner.X+1, y, avail, leftLabel, stLeft)
		}
	}

	drawCardList := func(colIdx int, listRect layout.Rect, isActiveCol bool, bordered bool) {
		var listX, listY, listW, listH int
		if bordered {
			if listRect.W < 6 || listRect.H < 3 {
				return
			}
			borderFg := pal.OutlineVariant
			if isActiveCol {
				borderFg = pal.Focus
			}
			drawSquareFrame(screen, listRect, bg, borderFg)
			listX = listRect.X + 1
			listY = listRect.Y + 1
			listW = listRect.W - 2
			listH = listRect.H - 2
		} else {
			listX = listRect.X
			listY = listRect.Y
			listW = listRect.W
			listH = listRect.H
		}
		if listW <= 0 || listH <= 0 {
			return
		}

		col := cols[colIdx]
		if len(col.Entries) == 0 {
			emptyLbl := "No agents"
			if strings.TrimSpace(m.Query) != "" {
				emptyLbl = "No matching agents"
			}
			drawText(screen, listX+1, listY, listW-2, emptyLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			return
		}

		cardLines := 3
		if listH < 8 {
			cardLines = 2
		}
		cardPitch := cardLines + 1
		visCards := maxInt(1, (listH+1)/cardPitch)
		sel := resolvedSel[colIdx]
		top := m.BoardScroll[colIdx]
		if sel < top {
			top = sel
		}
		if sel >= top+visCards {
			top = sel - visCards + 1
		}
		if maxTop := len(col.Entries) - visCards; top > maxTop {
			top = maxTop
		}
		if top < 0 {
			top = 0
		}

		for vi := 0; vi < visCards && top+vi < len(col.Entries); vi++ {
			idx := top + vi
			e := col.Entries[idx]
			cy := listY + vi*cardPitch
			if cy >= listY+listH {
				break
			}
			actualH := minInt(cardLines, listY+listH-cy)
			cardRect := layout.Rect{X: listX, Y: cy, W: listW, H: actualH}
			mg.Rows = append(mg.Rows, HitRow{Index: EncodeBoardHitIndex(colIdx, idx), Addr: e.TerminalAddr, Rect: cardRect})

			selected := isActiveCol && idx == sel
			isShelved := !e.Pinned && (e.Snoozed || e.Settled)
			cardBg := bg
			if selected {
				cardBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
			} else if !bordered {
				cardBg = m3SurfaceBg(pal, bg, pal.Surface)
			}
			fillRect(screen, cardRect, ' ', tcell.StyleDefault.Background(cardBg))
			if selected {
				for dy := 0; dy < actualH; dy++ {
					putActiveBar(screen, listX, cy+dy, pal.Focus)
				}
			} else if e.Unseen {
				for dy := 0; dy < actualH; dy++ {
					putActiveBar(screen, listX, cy+dy, pal.Accent)
				}
			}

			// Line 0: [icon] [name] [★] ... right-aligned [age / zz / settled]
			x := listX + 2
			if bordered {
				x = listX + 1
			}
			maxX := listX + listW - 1
			if icon := e.Program.Icon(iconStyle); icon != 0 && x+2 < maxX {
				ic := e.Program.Color
				if isShelved {
					ic = pal.Overlay0
				} else if ic == tcell.ColorDefault {
					ic = pal.Overlay1
				}
				screen.SetContent(x, cy, icon, nil, tcell.StyleDefault.Background(cardBg).Foreground(ic))
				x += 2
			}
			rightTag := formatShelfTag(e, now)
			rightFg := pal.Overlay0
			if rightTag == "" {
				if e.PendingResume != nil {
					rightTag = "interrupted"
					rightFg = pal.Yellow
				} else if e.Progress != nil && e.Status == "working" {
					rightTag = fmt.Sprintf("%d%%", *e.Progress)
					rightFg = pal.Accent
				} else if e.StatusMs > 0 {
					rightTag = formatRelativeAge(now.Sub(unixMilliSafe(e.StatusMs)))
					rightFg = pal.Overlay1
				}
			} else {
				rightFg = pal.Yellow
			}
			rw := runewidth.StringWidth(rightTag)
			nameAvail := maxX - x - rw
			if rw > 0 {
				nameAvail--
			}
			nameText := state.MaskTargetIP(e.PaneName)
			if e.Pinned {
				nameText += " ★"
			}
			if e.PendingResume != nil {
				nameText += " ↻"
			}
			nameFg := pal.Text
			if isShelved {
				nameFg = pal.Overlay0
			} else if e.Active {
				nameFg = pal.Focus
			}
			if nameAvail > 0 {
				drawText(screen, x, cy, nameAvail, nameText, tcell.StyleDefault.Background(cardBg).Foreground(nameFg).Bold(selected || e.Unseen))
			}
			if rw > 0 && maxX-rw >= x {
				drawText(screen, maxX-rw, cy, rw, rightTag, tcell.StyleDefault.Background(cardBg).Foreground(rightFg))
			}

			// Line 1: workspace / tab (+ remote machine tag)
			if actualH >= 2 {
				where := state.MaskTargetIP(e.Workspace)
				if e.TabName != "" && !strings.EqualFold(e.TabName, e.Workspace) {
					where += " / " + state.MaskTargetIP(e.TabName)
				}
				if e.Machine != "" {
					where = "@" + state.MaskTargetIP(e.Machine) + " · " + where
				}
				drawText(screen, listX+2, cy+1, listW-3, where, tcell.StyleDefault.Background(cardBg).Foreground(pal.Overlay1))
			}

			// Line 2: status message or telling title
			if actualH >= 3 {
				detail := strings.TrimSpace(e.Message)
				isResumeDetail := false
				if detail == "" && e.PendingResume != nil {
					detail = formatPendingResumeSummary(e.PendingResume)
					isResumeDetail = true
				}
				if detail == "" {
					if t, ok := programs.IsTellingTitle(e.Title, e.TerminalAddr, e.Program); ok {
						detail = t
					} else if e.Status != "" {
						detail = e.Status
					}
				}
				detail = state.MaskTargetIP(detail)
				detailFg := pal.Subtext0
				if isShelved {
					detailFg = pal.Overlay0
				} else if isResumeDetail {
					detailFg = pal.Yellow
				} else {
					switch e.Status {
					case "blocked":
						detailFg = pal.Yellow
					case "error", "lost":
						detailFg = pal.Red
					case "working":
						detailFg = pal.Accent
					case "done":
						detailFg = pal.Green
					}
				}
				if detail != "" {
					drawText(screen, listX+2, cy+2, listW-3, detail, tcell.StyleDefault.Background(cardBg).Foreground(detailFg))
				}
			}
		}
	}

	if wideBoard {
		// Wide desktop layout: Row 0 summary + mnemonic filter chips, then 4 Kanban columns.
		totalActive := len(cols[0].Entries) + len(cols[1].Entries) + len(cols[2].Entries) + len(cols[3].Entries)
		scope := "agents"
		if m.BoardShowAll {
			scope = "terminals"
		}
		summary := fmt.Sprintf("%d %s", totalActive, scope)
		if shelvedCount > 0 && !m.BoardShowShelved {
			summary += fmt.Sprintf(" · %d shelved", shelvedCount)
		}
		drawFilterRow(inner.Y, summary, pal.Overlay1, false)

		bodyY := inner.Y + 1
		if inner.H >= 12 {
			bodyY = inner.Y + 2
		}
		bodyH := (inner.Y + inner.H) - bodyY
		if showActionBar {
			if actionRuleY >= inner.Y {
				bodyH = actionRuleY - bodyY
			} else {
				bodyH = actionBarY - bodyY
			}
		}
		if bodyH < 3 {
			return curX, curY, curVisible, mg
		}

		gap := 1
		usableW := inner.W - 2 - gap*3
		baseW := usableW / 4
		remW := usableW % 4
		cx := inner.X + 1
		hdrY := bodyY
		boxY := bodyY + 1
		boxH := bodyH - 1
		for ci := 0; ci < 4; ci++ {
			cw := baseW
			if ci < remW {
				cw++
			}
			isActive := ci == activeCol
			glyph, accent := boardColumnAccent(ci, pal)
			if ci == 1 && len(cols[ci].Entries) > 0 && cfg.AnimateSpinner {
				glyph = workingSpinnerGlyph(now)
			}
			numStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0).Bold(true)
			hdrFg := pal.Subtext0
			if isActive {
				numStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Focus).Bold(true)
				hdrFg = accent
			}
			numTxt := fmt.Sprintf(" %d ", ci+1)
			drawText(screen, cx, hdrY, minInt(3, cw), numTxt, numStyle)
			if cw > 3 {
				hdrLbl := fmt.Sprintf("%c %s (%d)", glyph, cols[ci].Title, len(cols[ci].Entries))
				drawText(screen, cx+3, hdrY, cw-3, hdrLbl, tcell.StyleDefault.Background(bg).Foreground(hdrFg).Bold(isActive))
			}
			mg.Buttons = append(mg.Buttons, ModalButtonHit{
				ID:   fmt.Sprintf("board:col:%d", ci),
				Rect: layout.Rect{X: cx, Y: hdrY, W: cw, H: 1},
			})
			drawCardList(ci, layout.Rect{X: cx, Y: boxY, W: cw, H: boxH}, isActive, true)
			cx += cw + gap
		}
	} else {
		// Mobile / narrow layout: matches SPACES/HERD & FILES/CHANGES treatment:
		// Row 0 = full-width 4-way equal segmented tab bar (NEEDS | WORK | DONE | IDLE)
		// Row 1 = clean context & filter chip strip (active state label + [Sh] [All])
		// Body  = full-bleed borderless cards (no nested square frame)
		segY := inner.Y
		segX := inner.X + 1
		segTotalW := inner.W - 2
		if segTotalW < 8 {
			segX = inner.X
			segTotalW = inner.W
		}
		segGap := 1
		if segTotalW < 20 {
			segGap = 0
		}
		segUsable := segTotalW - segGap*3
		segBase := segUsable / 4
		segRem := segUsable % 4

		segBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
		activeSegStyle := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
		inactiveSegStyle := tcell.StyleDefault.Background(segBg).Foreground(pal.Subtext0)

		segNames := [4]string{"NEEDS", "WORK", "DONE", "IDLE"}
		curX := segX
		for ci := 0; ci < 4; ci++ {
			sw := segBase
			if ci < segRem {
				sw++
			}
			if sw < 1 {
				continue
			}
			isActive := ci == activeCol
			glyph, accent := boardColumnAccent(ci, pal)
			if ci == 1 && len(cols[ci].Entries) > 0 && cfg.AnimateSpinner {
				glyph = workingSpinnerGlyph(now)
			}
			cnt := len(cols[ci].Entries)

			var label, badge string
			badgeCol := accent
			if cnt == 0 {
				badgeCol = pal.Overlay0
			}
			switch {
			case segBase >= 10:
				label = segNames[ci]
				if ci == 0 && cnt > 0 {
					badge = fmt.Sprintf(" •%d", cnt)
				} else {
					badge = fmt.Sprintf(" %d", cnt)
				}
			case segBase >= 9:
				label = cols[ci].ShortTitle
				badge = fmt.Sprintf(" %d", cnt)
			default:
				label = string(glyph)
				badge = fmt.Sprintf(" %d", cnt)
			}

			ts := inactiveSegStyle
			if isActive {
				ts = activeSegStyle
			}
			segRect := layout.Rect{X: curX, Y: segY, W: sw, H: 1}
			fillRect(screen, segRect, ' ', ts)
			fullW := runewidth.StringWidth(label) + runewidth.StringWidth(badge)
			startX := curX + (sw-fullW)/2
			if startX < curX {
				startX = curX
			}
			lblStyle := ts
			if !isActive && segBase < 9 {
				lblStyle = ts.Foreground(accent)
			}
			drawText(screen, startX, segY, sw-(startX-curX), label, lblStyle)
			if badge != "" {
				bx := startX + runewidth.StringWidth(label)
				if bx+runewidth.StringWidth(badge) <= curX+sw {
					bStyle := ts.Foreground(badgeCol).Bold(true)
					if isActive {
						bStyle = ts
					}
					drawText(screen, bx, segY, curX+sw-bx, badge, bStyle)
				}
			}
			mg.Buttons = append(mg.Buttons, ModalButtonHit{
				ID:   fmt.Sprintf("board:col:%d", ci),
				Rect: segRect,
			})
			curX += sw + segGap
		}

		// Row 1: active state header + Shelved/All chips (mirrors HERD's filter row below tabs).
		_, activeAccent := boardColumnAccent(activeCol, pal)
		filterY := inner.Y + 2
		listY := inner.Y + 4
		if inner.H < 12 {
			filterY = inner.Y + 1
			listY = inner.Y + 2
		}
		leftHdr := fmt.Sprintf("%s (%d)", cols[activeCol].Title, len(cols[activeCol].Entries))
		drawFilterRow(filterY, leftHdr, activeAccent, true)

		// Subtle hairline separating header/filters from the borderless card list when room permits.
		if listY-filterY >= 2 {
			ruleY := filterY + 1
			ruleStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
			for sx := inner.X; sx < inner.X+inner.W; sx++ {
				screen.SetContent(sx, ruleY, '─', nil, ruleStyle)
			}
		}

		listBottom := inner.Y + inner.H
		if showActionBar {
			if actionRuleY >= inner.Y {
				listBottom = actionRuleY
			} else {
				listBottom = actionBarY
			}
		}
		listH := listBottom - listY
		if listH > 0 {
			drawCardList(activeCol, layout.Rect{X: inner.X, Y: listY, W: inner.W, H: listH}, true, false)
		}
	}

	if showActionBar {
		var selectedEntry *state.AgentEntry
		if cur := cols[activeCol].Entries; len(cur) > 0 && resolvedSel[activeCol] < len(cur) {
			e := cur[resolvedSel[activeCol]]
			selectedEntry = &e
		}
		var btns []modalActionBtn
		if selectedEntry != nil {
			canSettle := selectedEntry.Status != "working" && selectedEntry.Status != "blocked" && selectedEntry.Status != "error"
			canSnooze := selectedEntry.Status != "blocked" && selectedEntry.Status != "error"
			if isMobile {
				compactMob := inner.W < 40
				btns = append(btns, modalActionBtn{"board:focus", HotkeyChip{Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary, Compact: compactMob}})
				if selectedEntry.PendingResume != nil {
					resLbl := "Resume"
					if inner.W < 34 {
						resLbl = "Res"
					}
					resTone := ChipPrimaryTonal
					if selectedEntry.PendingResume.NeedsPick {
						resTone = ChipIdle
					}
					btns = append(btns, modalActionBtn{"board:resume", HotkeyChip{Label: resLbl, HotkeyIdx: -1, Tone: resTone, Compact: compactMob}})
				}
				if selectedEntry.Status == "blocked" {
					btns = append(btns,
						modalActionBtn{"board:yes", HotkeyChip{Label: "Yes", HotkeyIdx: -1, Tone: ChipPrimaryTonal, Compact: compactMob}},
						modalActionBtn{"board:no", HotkeyChip{Label: "No", HotkeyIdx: -1, Tone: ChipDanger, Compact: compactMob}},
					)
				}
				btns = append(btns, modalActionBtn{"board:reply", HotkeyChip{Label: "Reply", HotkeyIdx: -1, Tone: ChipIdle, Compact: compactMob}})
				if selectedEntry.Status == "working" || selectedEntry.Status == "error" {
					btns = append(btns, modalActionBtn{"board:interrupt", HotkeyChip{Label: "Int", HotkeyIdx: -1, Tone: ChipIdle, Compact: compactMob}})
				}
				if canSettle {
					settleLbl := "Settle"
					if selectedEntry.Settled {
						settleLbl = "Unset"
					}
					if inner.W < 34 {
						settleLbl = "Set"
						if selectedEntry.Settled {
							settleLbl = "Uns"
						}
					}
					btns = append(btns, modalActionBtn{"board:settle", HotkeyChip{Label: settleLbl, HotkeyIdx: -1, Tone: ChipIdle, Compact: compactMob}})
				}
				if canSnooze {
					snoozeLbl := "Snooze"
					if inner.W < 34 {
						snoozeLbl = "Zzz"
					}
					btns = append(btns, modalActionBtn{"board:snooze", HotkeyChip{Label: snoozeLbl, HotkeyIdx: -1, Tone: ChipIdle, Compact: compactMob}})
				}
			} else {
				btns = append(btns, modalActionBtn{"board:focus", HotkeyChip{KeyHint: "↵", Label: "Focus", HotkeyIdx: -1, Tone: ChipPrimary}})
				if selectedEntry.PendingResume != nil {
					resLbl := "Resume"
					resTone := ChipSuccess
					if selectedEntry.PendingResume.NeedsPick {
						resTone = ChipIdle
						if inner.W >= 80 {
							resLbl = "Resume (manual)"
						}
					}
					btns = append(btns, modalActionBtn{"board:resume", HotkeyChip{KeyHint: "R", Label: resLbl, HotkeyIdx: -1, Tone: resTone}})
				}
				if selectedEntry.Status == "blocked" {
					btns = append(btns,
						modalActionBtn{"board:yes", HotkeyChip{KeyHint: "y", Label: "Yes", HotkeyIdx: -1, Tone: ChipSuccess}},
						modalActionBtn{"board:no", HotkeyChip{KeyHint: "n", Label: "No", HotkeyIdx: -1, Tone: ChipDanger}},
					)
				}
				intLbl := "Interrupt"
				if inner.W < 72 {
					intLbl = "Int"
				}
				btns = append(btns,
					modalActionBtn{"board:reply", HotkeyChip{KeyHint: "r", Label: "Reply", HotkeyIdx: -1, Tone: ChipIdle}},
					modalActionBtn{"board:interrupt", HotkeyChip{KeyHint: "c", Label: intLbl, HotkeyIdx: -1, Tone: ChipIdle}},
				)
				if canSettle {
					settleLbl := "Settle"
					if selectedEntry.Settled {
						settleLbl = "Unsettle"
					}
					btns = append(btns, modalActionBtn{"board:settle", HotkeyChip{KeyHint: "s", Label: settleLbl, HotkeyIdx: -1, Tone: ChipIdle}})
				}
				if canSnooze {
					btns = append(btns, modalActionBtn{"board:snooze", HotkeyChip{KeyHint: "z", Label: "Snooze", HotkeyIdx: -1, Tone: ChipIdle}})
				}
			}
		}
		if showClose {
			btns = append(btns, modalCloseBtn())
		}
		if len(btns) > 0 {
			drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
		}
	}

	return curX, curY, curVisible, mg
}

func drawSquareFrame(screen tcell.Screen, r layout.Rect, bg, borderFg tcell.Color) {
	if r.W < 2 || r.H < 2 {
		return
	}
	fillRect(screen, r, ' ', tcell.StyleDefault.Background(bg))
	st := tcell.StyleDefault.Background(bg).Foreground(borderFg)
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W-1, r.Y+r.H-1
	screen.SetContent(x0, y0, '┌', nil, st)
	screen.SetContent(x1, y0, '┐', nil, st)
	screen.SetContent(x0, y1, '└', nil, st)
	screen.SetContent(x1, y1, '┘', nil, st)
	for x := x0 + 1; x < x1; x++ {
		screen.SetContent(x, y0, '─', nil, st)
		screen.SetContent(x, y1, '─', nil, st)
	}
	for y := y0 + 1; y < y1; y++ {
		screen.SetContent(x0, y, '│', nil, st)
		screen.SetContent(x1, y, '│', nil, st)
	}
}

func formatPendingResumeSummary(pr *state.PendingAgentResume) string {
	if pr == nil {
		return ""
	}
	name := pr.AgentName
	if name == "" {
		name = pr.AgentKey
	}
	if pr.NeedsPick {
		return "↻ Resume " + name + " (manual)"
	}
	if pr.LabelOnly && len(pr.Argv) > 0 {
		return "↻ Confirm: " + strings.Join(pr.Argv, " ")
	}
	if pr.SessionID != "" {
		sid := pr.SessionID
		if len(sid) > 12 {
			sid = sid[:12] + "…"
		}
		return "↻ Resume " + name + " (" + sid + ")"
	}
	if len(pr.Argv) > 1 {
		return "↻ Resume " + name + " (" + pr.Argv[len(pr.Argv)-1] + ")"
	}
	return "↻ Resume " + name
}

func workingSpinnerGlyph(now time.Time) rune {
	frames := []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}
	idx := int(now.UnixMilli()/100) % len(frames)
	if idx < 0 {
		idx = 0
	}
	return frames[idx]
}
