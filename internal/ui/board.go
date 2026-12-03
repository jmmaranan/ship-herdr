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
) ModalGeometry {
	box := full
	if full.W >= 90 && full.H >= 16 {
		box = layout.Rect{X: full.X + 1, Y: full.Y + 1, W: full.W - 2, H: full.H - 2}
	}
	cols, shelvedCount := st.BuildBoardColumns(now, m.BoardShowShelved, m.BoardShowAll)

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
	compactFooter := "1-4 · ↑↓ · enter · y/n · r · s · z · esc"
	if isMobile {
		compactFooter = "tap select · 2x focus · swipe · esc"
	}
	footer := modalFooter(
		box.W,
		"hjkl/1-4 move  enter focus  y/n approve/deny  r reply  c interrupt  s settle  z snooze  S shelved  a all  esc close",
		compactFooter,
	)
	inner, mg := drawBox(screen, box, title, footer, pal)
	mg.BoardShownAddr = shownAddr
	// Board View binds bare keys (y/n/r/c/s/z/S/a), not Ctrl+key shortcuts; disable
	// DesktopCtrl so chips never show misleading ^No (Ctrl+N moves down).
	mg.DesktopCtrl = false
	if inner.Empty() || inner.H < 5 {
		return mg
	}

	bg := modalBodyBg(pal)
	compact := inner.W < 68
	iconStyle := programs.IconStyle(cfg.IconStyle)
	if iconStyle == "" {
		iconStyle = programs.IconStyleUnicode
	}

	// Row 0 of inner: top summary + toggle chips ([Shelved] [All/Agents]).
	topY := inner.Y
	{
		rightX := inner.X + inner.W - 1
		allLbl := "All"
		allTone := ChipIdle
		if m.BoardShowAll {
			allLbl = "All✓"
			allTone = ChipSecondary
		}
		allChip := HotkeyChip{Label: allLbl, HotkeyIdx: 0, Tone: allTone, Compact: compact}
		if aw := allChip.Width(); rightX-aw >= inner.X+2 {
			ax := rightX - aw
			drawModalHotkeyChip(screen, ax, topY, rightX+1, allChip, pal, "board:all", &mg)
			rightX = ax - 1
		}

		shelfLbl := fmt.Sprintf("Shelved %d", shelvedCount)
		if inner.W < 56 {
			shelfLbl = fmt.Sprintf("Sh %d", shelvedCount)
		}
		shelfTone := ChipIdle
		if m.BoardShowShelved {
			shelfTone = ChipSecondary
		}
		shelfChip := HotkeyChip{Label: shelfLbl, HotkeyIdx: 0, Tone: shelfTone, Compact: compact}
		if sw := shelfChip.Width(); rightX-sw >= inner.X+2 {
			sx := rightX - sw
			drawModalHotkeyChip(screen, sx, topY, rightX+1, shelfChip, pal, "board:shelved", &mg)
			rightX = sx - 2
		}

		// Left summary counts on wide viewports; compact count on mobile.
		totalActive := len(cols[0].Entries) + len(cols[1].Entries) + len(cols[2].Entries) + len(cols[3].Entries)
		var summary string
		if inner.W < 52 {
			summary = fmt.Sprintf("%d ag", totalActive)
			if m.BoardShowAll {
				summary = fmt.Sprintf("%d all", totalActive)
			}
			if shelvedCount > 0 && !m.BoardShowShelved {
				summary += fmt.Sprintf(" · %d sh", shelvedCount)
			}
		} else {
			scope := "agents"
			if m.BoardShowAll {
				scope = "terminals"
			}
			summary = fmt.Sprintf("%d %s", totalActive, scope)
			if shelvedCount > 0 && !m.BoardShowShelved {
				summary += fmt.Sprintf(" · %d shelved", shelvedCount)
			}
		}
		if avail := rightX - (inner.X + 2); avail > 3 {
			drawText(screen, inner.X+2, topY, avail, summary, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	}

	// Reserve bottom 2 rows for action bar when height allows.
	actionRuleY := inner.Y + inner.H - 2
	actionBarY := inner.Y + inner.H - 1
	bodyY := topY + 1
	bodyH := inner.H - 1
	showActionBar := inner.H >= 8
	if showActionBar {
		bodyH = actionRuleY - bodyY
	}
	if bodyH < 3 {
		return mg
	}

	cardLines := 3
	if bodyH < 12 {
		cardLines = 2
	}
	cardPitch := cardLines + 1

	drawColumnCards := func(colIdx int, colRect layout.Rect, isActiveCol bool) {
		if colRect.W < 6 || colRect.H < 3 {
			return
		}
		col := cols[colIdx]
		borderFg := pal.OutlineVariant
		if isActiveCol {
			borderFg = pal.Focus
		}
		drawSquareFrame(screen, colRect, bg, borderFg)

		listX := colRect.X + 1
		listY := colRect.Y + 1
		listW := colRect.W - 2
		listH := colRect.H - 2
		if listW <= 0 || listH <= 0 {
			return
		}

		if len(col.Entries) == 0 {
			drawText(screen, listX+1, listY, listW-2, "No agents", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			return
		}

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
				cardBg = pal.SelectionBg
			}
			fillRect(screen, cardRect, ' ', tcell.StyleDefault.Background(cardBg))
			if selected {
				for dy := 0; dy < actualH; dy++ {
					putActiveBar(screen, listX, cy+dy, pal.Focus)
				}
			}

			// Line 0: [icon] [name] [★] ... right-aligned [age / zz / settled]
			x := listX + 1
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
				if e.Progress != nil && e.Status == "working" {
					rightTag = fmt.Sprintf("%d%%", *e.Progress)
					rightFg = pal.Accent
				} else if e.StatusMs > 0 {
					rightTag = formatRelativeAge(now.Sub(time.UnixMilli(int64(e.StatusMs))))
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

	if full.W >= 84 {
		// Wide desktop layout: 4 side-by-side Option A Kanban columns with unboxed header strips.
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
			hdrLbl := fmt.Sprintf(" %c %s (%d)", glyph, cols[ci].Title, len(cols[ci].Entries))
			hdrFg := pal.Subtext0
			if isActive {
				hdrFg = accent
			}
			drawText(screen, cx, hdrY, cw, hdrLbl, tcell.StyleDefault.Background(bg).Foreground(hdrFg).Bold(isActive))
			mg.Buttons = append(mg.Buttons, ModalButtonHit{
				ID:   fmt.Sprintf("board:col:%d", ci),
				Rect: layout.Rect{X: cx, Y: hdrY, W: cw, H: 1},
			})
			drawColumnCards(ci, layout.Rect{X: cx, Y: boxY, W: cw, H: boxH}, isActive)
			cx += cw + gap
		}
	} else {
		// Narrow / mobile layout: 4 collapsible column tabs across the top + active column below.
		// Sized so all 4 tabs always fit down to 32-column phone viewports.
		tabY := bodyY
		tx := inner.X + 1
		maxTX := inner.X + inner.W - 1
		for ci := 0; ci < 4; ci++ {
			isActive := ci == activeCol
			tone := ChipIdle
			if isActive {
				tone = ChipPrimary
			}
			glyph, _ := boardColumnAccent(ci, pal)
			if ci == 1 && len(cols[ci].Entries) > 0 && cfg.AnimateSpinner {
				glyph = workingSpinnerGlyph(now)
			}
			var lbl string
			hotkeyIdx := -1
			switch {
			case inner.W >= 54:
				lbl = fmt.Sprintf("%d %s %d", ci+1, cols[ci].ShortTitle, len(cols[ci].Entries))
				hotkeyIdx = 0
			case inner.W >= 40:
				lbl = fmt.Sprintf("%d%c%d", ci+1, glyph, len(cols[ci].Entries))
				hotkeyIdx = 0
			default:
				lbl = fmt.Sprintf("%c%d", glyph, len(cols[ci].Entries))
			}
			chip := HotkeyChip{Label: lbl, HotkeyIdx: hotkeyIdx, Tone: tone, Compact: true}
			cw := chip.Width()
			if tx+cw > maxTX {
				break
			}
			drawModalHotkeyChip(screen, tx, tabY, maxTX, chip, pal, fmt.Sprintf("board:col:%d", ci), &mg)
			tx += cw + 1
		}
		if inner.W < 54 && tx+4 <= maxTX {
			_, accent := boardColumnAccent(activeCol, pal)
			drawText(screen, tx+1, tabY, maxTX-tx-1, cols[activeCol].Title, tcell.StyleDefault.Background(bg).Foreground(accent).Bold(true))
		}
		colRect := layout.Rect{X: inner.X + 1, Y: bodyY + 1, W: inner.W - 2, H: bodyH - 1}
		drawColumnCards(activeCol, colRect, true)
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
			if compact {
				btns = append(btns, modalActionBtn{"board:focus", HotkeyChip{Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary, Compact: true}})
				if selectedEntry.Status == "blocked" {
					btns = append(btns,
						modalActionBtn{"board:yes", HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipPrimaryTonal, Compact: true}},
						modalActionBtn{"board:no", HotkeyChip{Label: "No", HotkeyIdx: 0, Tone: ChipDanger, Compact: true}},
					)
				}
				btns = append(btns, modalActionBtn{"board:reply", HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipIdle, Compact: true}})
				if selectedEntry.Status == "working" || selectedEntry.Status == "error" {
					btns = append(btns, modalActionBtn{"board:interrupt", HotkeyChip{Label: "Int", HotkeyIdx: -1, Tone: ChipIdle, Compact: true}})
				}
				if canSettle {
					settleLbl := "Settle"
					if selectedEntry.Settled {
						settleLbl = "Unset"
					}
					btns = append(btns, modalActionBtn{"board:settle", HotkeyChip{Label: settleLbl, HotkeyIdx: 0, Tone: ChipIdle, Compact: true}})
				}
				if canSnooze {
					btns = append(btns, modalActionBtn{"board:snooze", HotkeyChip{Label: "zz", HotkeyIdx: -1, Tone: ChipIdle, Compact: true}})
				}
			} else {
				btns = append(btns, modalActionBtn{"board:focus", HotkeyChip{Label: "Focus", HotkeyIdx: 0, Tone: ChipPrimary}})
				if selectedEntry.Status == "blocked" {
					btns = append(btns,
						modalActionBtn{"board:yes", HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipPrimaryTonal}},
						modalActionBtn{"board:no", HotkeyChip{Label: "No", HotkeyIdx: 0, Tone: ChipDanger}},
					)
				}
				btns = append(btns,
					modalActionBtn{"board:reply", HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipIdle}},
					modalActionBtn{"board:interrupt", HotkeyChip{Label: "Interrupt", HotkeyIdx: -1, Tone: ChipIdle}},
				)
				if canSettle {
					settleLbl := "Settle"
					if selectedEntry.Settled {
						settleLbl = "Unsettle"
					}
					btns = append(btns, modalActionBtn{"board:settle", HotkeyChip{Label: settleLbl, HotkeyIdx: 0, Tone: ChipIdle}})
				}
				if canSnooze {
					btns = append(btns, modalActionBtn{"board:snooze", HotkeyChip{Label: "Snooze", HotkeyIdx: -1, Tone: ChipIdle}})
				}
			}
		}
		closeLbl := "Close"
		if compact {
			closeLbl = "×"
		}
		btns = append(btns, modalActionBtn{"close", HotkeyChip{Label: closeLbl, HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}})
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}

	return mg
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

func workingSpinnerGlyph(now time.Time) rune {
	frames := []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}
	idx := int(now.UnixMilli()/100) % len(frames)
	if idx < 0 {
		idx = 0
	}
	return frames[idx]
}
