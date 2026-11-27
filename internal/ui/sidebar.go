package ui

import (
	"fmt"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
)

func sidebarDividerBadgeLabels(st *state.AppState) (groupLbl, sortLbl, filterLbl string) {
	switch st.SidebarGroupBy {
	case "agent":
		groupLbl = "A"
	case "none":
		groupLbl = "≡"
	default:
		groupLbl = "T"
	}

	arrow := "↓"
	if st.SidebarSortDir == "asc" {
		arrow = "↑"
	}
	switch st.SidebarSortBy {
	case "updated":
		sortLbl = "upd" + arrow
	case "name":
		sortLbl = "az" + arrow
	default:
		sortLbl = "att" + arrow
	}

	filterLbl = "!"
	return groupLbl, sortLbl, filterLbl
}

func sidebarHerdChips(st *state.AppState, compact bool) (groupChip, sortChip, filterChip HotkeyChip) {
	gLbl, sLbl, fLbl := sidebarDividerBadgeLabels(st)

	gTone, gKey := ChipIdle, -1
	if st.SidebarGroupBy != "none" {
		gTone, gKey = ChipActive, 0
	}
	groupChip = HotkeyChip{Label: gLbl, HotkeyIdx: gKey, Tone: gTone, Compact: compact}

	sTone, sKey := ChipIdle, -1
	if st.SidebarSortBy != "attention" || st.SidebarSortDir != "desc" {
		sTone, sKey = ChipActive, 0
	}
	sortChip = HotkeyChip{Label: sLbl, HotkeyIdx: sKey, Tone: sTone, Compact: compact}

	fTone := ChipIdle
	if st.SidebarAttentionOnly {
		fTone = ChipWarnFill
	}
	filterChip = HotkeyChip{Label: fLbl, HotkeyIdx: -1, Tone: fTone, Compact: compact}
	return groupChip, sortChip, filterChip
}

// RenderSidebar draws the SPACES / HERD navigation panel (split or tabbed, left/right/top/bottom/mobile).
func RenderSidebar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette) {
	RenderSidebarAt(screen, st, geom, cfg, pal, time.Now())
}

// RenderSidebarAt draws the SPACES / HERD panel using now for animated status spinners.
// Each row is staged in a lineBuf and flushed once so tcell's cell-diff skips unchanged rows.
func RenderSidebarAt(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.SidebarRect
	if area.Empty() {
		return
	}
	bg := pal.SidebarBg
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)

	panelFocused := st.Mode == state.ModeNavigate
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
	if panelFocused {
		borderStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Focus)
	}
	scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

	dock := geom.SidebarDock
	contentX := area.X
	contentY := area.Y
	contentW := area.W
	contentH := area.H
	switch dock {
	case DockLeft:
		contentW--
	case DockRight:
		contentX++
		contentW--
	case DockTop:
		contentH--
	case DockBottom:
		contentY++
		contentH--
	}

	var lb lineBuf

	// Draw outer horizontal border when docked Top or Bottom (vertical monitor).
	if dock == DockTop && area.H >= 1 {
		lb.reset(area.W, "─", borderStyle)
		if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
			lb.setRune(geom.SidebarDividerRect.X-area.X, '┴', borderStyle)
		}
		lb.flush(screen, area.X, area.Y+area.H-1)
	} else if dock == DockBottom && area.H >= 1 {
		lb.reset(area.W, "─", borderStyle)
		if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
			lb.setRune(geom.SidebarDividerRect.X-area.X, '┬', borderStyle)
		}
		lb.flush(screen, area.X, area.Y)
	}

	if contentW <= 0 || contentH <= 0 {
		if dock == DockLeft || dock == DockRight {
			bx := area.X + area.W - 1
			if dock == DockRight {
				bx = area.X
			}
			for y := area.Y; y < area.Y+area.H; y++ {
				screen.Put(bx, y, "│", borderStyle)
			}
		}
		return
	}

	wsRect := geom.SidebarWSRect
	agRect := geom.SidebarAgentRect
	wsFirstRowY := wsRect.Y + 1
	wsLastRowY := wsRect.Y + wsRect.H - 1
	agFirstRowY := agRect.Y
	agLastRowY := agRect.Y + agRect.H - 1

	flushSidebarRow := func(y int) {
		switch dock {
		case DockLeft:
			ch := '│'
			stBorder := borderStyle
			switch {
			case geom.SidebarWSHasAbove && y == wsFirstRowY && wsRect.H >= 2:
				ch, stBorder = '▲', scrollCueStyle
			case geom.SidebarWSHasBelow && y == wsLastRowY && wsRect.H >= 2:
				ch, stBorder = '▼', scrollCueStyle
			case geom.SidebarAgentHasAbove && y == agFirstRowY && agRect.H >= 1:
				ch, stBorder = '▲', scrollCueStyle
			case geom.SidebarAgentHasBelow && y == agLastRowY && agRect.H >= 1:
				ch, stBorder = '▼', scrollCueStyle
			}
			lb.setRune(area.W-1, ch, stBorder)
		case DockRight:
			ch := '│'
			stBorder := borderStyle
			switch {
			case geom.SidebarWSHasAbove && y == wsFirstRowY && wsRect.H >= 2:
				ch, stBorder = '▲', scrollCueStyle
			case geom.SidebarWSHasBelow && y == wsLastRowY && wsRect.H >= 2:
				ch, stBorder = '▼', scrollCueStyle
			case geom.SidebarAgentHasAbove && y == agFirstRowY && agRect.H >= 1:
				ch, stBorder = '▲', scrollCueStyle
			case geom.SidebarAgentHasBelow && y == agLastRowY && agRect.H >= 1:
				ch, stBorder = '▼', scrollCueStyle
			}
			lb.setRune(0, ch, stBorder)
		}
		lb.flush(screen, area.X, y)
	}

	colOff := contentX - area.X

	drawModeAndClose := func(_ tcell.Color) {
		if !geom.SidebarModeRect.Empty() {
			lbl := "⊟"
			if st.SidebarPanelMode == "tabbed" {
				lbl = "◫"
			}
			keyIdx := -1
			if panelFocused {
				keyIdx = 0
			}
			drawHotkeyChipInto(&lb, geom.SidebarModeRect.X-area.X, HotkeyChip{Label: lbl, HotkeyIdx: keyIdx, Tone: ChipIdle}, pal)
		}
		if !geom.SidebarCloseRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarCloseRect.X-area.X, HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}, pal)
		}
	}

	drawHerdBadges := func(_ tcell.Color) {
		compact := !geom.SidebarFilterRect.Empty() && geom.SidebarFilterRect.W == 1
		gChip, sChip, fChip := sidebarHerdChips(st, compact)
		if !geom.SidebarGroupRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarGroupRect.X-area.X, gChip, pal)
		}
		if !geom.SidebarSortRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarSortRect.X-area.X, sChip, pal)
		}
		if !geom.SidebarFilterRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarFilterRect.X-area.X, fChip, pal)
		}
	}

	// --- Case 1: Vertical-monitor horizontal split band (SPACES Left | HERD Right) ---
	if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
		wsByY := make(map[int]int, len(geom.WorkspaceRows))
		for _, h := range geom.WorkspaceRows {
			wsByY[h.Rect.Y] = h.Index
		}
		agByY := make(map[int]int, len(geom.SidebarVisibleRows))
		for _, h := range geom.SidebarVisibleRows {
			agByY[h.Rect.Y] = h.Index
		}

		divCol := geom.SidebarDividerRect.X - area.X
		wsStart := wsRect.X - area.X
		agStart := agRect.X - area.X
		agW := geom.SidebarAgentHeaderRect.W

		for row := 0; row < contentH; row++ {
			y := contentY + row
			lb.reset(area.W, " ", baseStyle)

			if row == 0 {
				// SPACES header on left
				spCol := pal.Overlay1
				if panelFocused && st.NavigateSection == 0 {
					spCol = pal.Focus
				}
				lb.drawText(wsStart+1, maxInt(1, wsRect.W-5), "SPACES", tcell.StyleDefault.Background(bg).Foreground(spCol).Bold(true))
				if !geom.NewWSRect.Empty() {
					drawHotkeyChipInto(&lb, geom.NewWSRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: ChipIdle}, pal)
				}
				// HERD header on right
				lblPrefix := "HERD"
				if st.SidebarAttentionOnly {
					lblPrefix = "ATTN"
				}
				hdLbl := fmt.Sprintf("%s (%d)", lblPrefix, len(geom.AgentEntries))
				hdCol := pal.Overlay1
				if panelFocused && st.NavigateSection == 1 {
					hdCol = pal.Focus
				}
				hdMax := agW - 1
				if !geom.SidebarGroupRect.Empty() {
					hdMax = (geom.SidebarGroupRect.X - geom.SidebarAgentHeaderRect.X) - 2
				}
				if hdMax > 0 {
					lb.drawText(agStart+1, hdMax, hdLbl, tcell.StyleDefault.Background(bg).Foreground(hdCol).Bold(true))
				}
				drawHerdBadges(bg)
				drawModeAndClose(bg)
			} else {
				if idx, ok := wsByY[y]; ok {
					drawSidebarWorkspaceRow(&lb, wsStart, wsRect.W, idx, st, cfg, pal, now)
				}
				if !geom.SidebarPeekRect.Empty() && y >= geom.SidebarPeekRect.Y && y < geom.SidebarPeekRect.Y+geom.SidebarPeekRect.H {
					drawSidebarPeekRowInto(&lb, agStart, geom.SidebarPeekRect.W, y-geom.SidebarPeekRect.Y, geom.SidebarPeekRect.H, geom, st, pal)
				} else if rowIdx, ok := agByY[y]; ok {
					drawSidebarLowerRow(&lb, agStart, agRect.W, rowIdx, geom, st, cfg, pal, now)
				} else if row == 1 && len(geom.SidebarLowerRows) == 0 && agRect.W > 2 {
					emptyMsg := "no live terminals"
					if st.SidebarAttentionOnly {
						emptyMsg = "no agents need attention"
					}
					lb.drawText(agStart+2, agRect.W-2, emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
				}
			}

			// Vertical split divider with scroll cues.
			ch := '│'
			stDiv := borderStyle
			if row == 1 && geom.SidebarWSHasAbove {
				ch, stDiv = '▲', scrollCueStyle
			} else if row == contentH-1 && geom.SidebarWSHasBelow {
				ch, stDiv = '▼', scrollCueStyle
			}
			lb.setRune(divCol, ch, stDiv)
			flushSidebarRow(y)
		}
		return
	}

	// --- Case 2: Tabbed mode ([SPACES] [HERD] on row 0, full-height active list) ---
	if st.SidebarPanelMode == "tabbed" {
		// Header row 0
		hdrBg := pal.PanelBg
		lb.reset(area.W, " ", tcell.StyleDefault.Background(hdrBg).Foreground(pal.Subtext0))
		rightBound := contentX + contentW
		if !geom.NewWSRect.Empty() && st.SidebarActiveTab == 0 {
			rightBound = geom.NewWSRect.X - 1
		} else if !geom.SidebarGroupRect.Empty() && st.SidebarActiveTab == 1 {
			rightBound = geom.SidebarGroupRect.X - 1
		} else if !geom.SidebarModeRect.Empty() {
			rightBound = geom.SidebarModeRect.X - 1
		}
		spLbl, hdLbl := sidebarTabLabels(rightBound-(contentX+1), len(geom.AgentEntries))
		activeTabStyle := tcell.StyleDefault.Background(pal.Surface1).Foreground(pal.Text).Bold(true)
		if panelFocused {
			activeTabStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
		}
		inactiveTabStyle := tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Subtext0)
		if !geom.SidebarTabSpacesRect.Empty() {
			ts := inactiveTabStyle
			if st.SidebarActiveTab == 0 {
				ts = activeTabStyle
			}
			lb.fillRange(geom.SidebarTabSpacesRect.X-area.X, geom.SidebarTabSpacesRect.W, " ", ts)
			lb.drawText(geom.SidebarTabSpacesRect.X-area.X, geom.SidebarTabSpacesRect.W, spLbl, ts)
		}
		if !geom.SidebarTabHerdRect.Empty() {
			ts := inactiveTabStyle
			if st.SidebarActiveTab == 1 {
				ts = activeTabStyle
			}
			lb.fillRange(geom.SidebarTabHerdRect.X-area.X, geom.SidebarTabHerdRect.W, " ", ts)
			lb.drawText(geom.SidebarTabHerdRect.X-area.X, geom.SidebarTabHerdRect.W, hdLbl, ts)
		}
		if st.SidebarActiveTab == 0 && !geom.NewWSRect.Empty() {
			drawHotkeyChipInto(&lb, geom.NewWSRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: ChipIdle}, pal)
		} else if st.SidebarActiveTab == 1 {
			drawHerdBadges(hdrBg)
		}
		drawModeAndClose(hdrBg)
		flushSidebarRow(contentY)

		drawn := make([]bool, contentH)
		drawn[0] = true

		if st.SidebarActiveTab == 0 {
			for _, hit := range geom.WorkspaceRows {
				lb.reset(area.W, " ", baseStyle)
				drawSidebarWorkspaceRow(&lb, colOff, contentW, hit.Index, st, cfg, pal, now)
				flushSidebarRow(hit.Rect.Y)
				if idx := hit.Rect.Y - contentY; idx >= 0 && idx < len(drawn) {
					drawn[idx] = true
				}
			}
		} else {
			for _, hit := range geom.SidebarVisibleRows {
				lb.reset(area.W, " ", baseStyle)
				drawSidebarLowerRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
				flushSidebarRow(hit.Rect.Y)
				if idx := hit.Rect.Y - contentY; idx >= 0 && idx < len(drawn) {
					drawn[idx] = true
				}
			}
			if len(geom.SidebarLowerRows) == 0 && contentH >= 2 {
				lb.reset(area.W, " ", baseStyle)
				emptyMsg := "no live terminals"
				if st.SidebarAttentionOnly {
					emptyMsg = "no agents need attention"
				}
				lb.drawText(colOff+2, maxInt(1, contentW-2), emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
				flushSidebarRow(contentY + 1)
				drawn[1] = true
			}
			if !geom.SidebarPeekRect.Empty() {
				for pr := 0; pr < geom.SidebarPeekRect.H; pr++ {
					y := geom.SidebarPeekRect.Y + pr
					lb.reset(area.W, " ", baseStyle)
					drawSidebarPeekRowInto(&lb, colOff, geom.SidebarPeekRect.W, pr, geom.SidebarPeekRect.H, geom, st, pal)
					flushSidebarRow(y)
					if idx := y - contentY; idx >= 0 && idx < len(drawn) {
						drawn[idx] = true
					}
				}
			}
		}

		for i, ok := range drawn {
			if !ok {
				lb.reset(area.W, " ", baseStyle)
				flushSidebarRow(contentY + i)
			}
		}
		return
	}

	// --- Case 3: Classic vertical split (Left, Right, or Mobile): SPACES top, divider, HERD bottom ---
	drawnRows := make([]bool, contentH)
	markRow := func(y int) {
		if idx := y - contentY; idx >= 0 && idx < len(drawnRows) {
			drawnRows[idx] = true
		}
	}

	// Workspaces header
	if wsRect.H > 0 {
		lb.reset(area.W, " ", baseStyle)
		hdrCol := pal.Overlay1
		if panelFocused && st.NavigateSection == 0 {
			hdrCol = pal.Focus
		}
		hdrMax := contentW - 5
		if !geom.NewWSRect.Empty() {
			hdrMax = (geom.NewWSRect.X - contentX) - 2
		} else if !geom.SidebarModeRect.Empty() {
			hdrMax = (geom.SidebarModeRect.X - contentX) - 2
		}
		if hdrMax > 0 {
			lb.drawText(colOff+1, hdrMax, "SPACES", tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
		}
		if !geom.NewWSRect.Empty() {
			drawHotkeyChipInto(&lb, geom.NewWSRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: ChipIdle}, pal)
		}
		drawModeAndClose(bg)
		flushSidebarRow(wsRect.Y)
		markRow(wsRect.Y)
	}

	// Workspaces rows
	for _, hit := range geom.WorkspaceRows {
		lb.reset(area.W, " ", baseStyle)
		drawSidebarWorkspaceRow(&lb, colOff, contentW, hit.Index, st, cfg, pal, now)
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
	}

	// Divider between SPACES and HERD
	div := geom.SidebarDividerRect
	if !div.Empty() {
		divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
		lb.reset(area.W, "─", divStyle)

		badgeStart := contentW
		if !geom.SidebarGroupRect.Empty() {
			badgeStart = (geom.SidebarGroupRect.X - contentX) - 1
		} else if !geom.SidebarSortRect.Empty() {
			badgeStart = (geom.SidebarSortRect.X - contentX) - 1
		}

		lblPrefix := " HERD"
		if st.SidebarAttentionOnly {
			lblPrefix = " ATTN"
		}
		label := fmt.Sprintf("%s (%d) ", lblPrefix, len(geom.AgentEntries))
		lblMax := badgeStart - 1
		if lblMax < 1 {
			lblMax = div.W - 1
		}
		hdrCol := pal.Overlay1
		if panelFocused && st.NavigateSection == 1 {
			hdrCol = pal.Focus
		}
		if lblMax > 0 {
			lb.drawText(colOff+1, lblMax, label, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
		}
		drawHerdBadges(bg)
		flushSidebarRow(div.Y)
		markRow(div.Y)
	}

	// Lower HERD rows
	for _, hit := range geom.SidebarVisibleRows {
		lb.reset(area.W, " ", baseStyle)
		drawSidebarLowerRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
	}

	if len(geom.SidebarLowerRows) == 0 && !agRect.Empty() && agRect.H > 0 {
		lb.reset(area.W, " ", baseStyle)
		emptyMsg := "no live terminals"
		if st.SidebarAttentionOnly {
			emptyMsg = "no agents need attention"
		}
		lb.drawText(colOff+2, maxInt(1, agRect.W-2), emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		flushSidebarRow(agRect.Y)
		markRow(agRect.Y)
	}

	if !geom.SidebarPeekRect.Empty() {
		for pr := 0; pr < geom.SidebarPeekRect.H; pr++ {
			y := geom.SidebarPeekRect.Y + pr
			lb.reset(area.W, " ", baseStyle)
			drawSidebarPeekRowInto(&lb, colOff, geom.SidebarPeekRect.W, pr, geom.SidebarPeekRect.H, geom, st, pal)
			flushSidebarRow(y)
			markRow(y)
		}
	}

	for i, drawn := range drawnRows {
		if drawn {
			continue
		}
		lb.reset(area.W, " ", baseStyle)
		flushSidebarRow(contentY + i)
	}
}

func drawSidebarWorkspaceRow(
	lb *lineBuf,
	startCol, width, idx int,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	if width <= 0 || idx < 0 || idx >= len(st.Workspaces) {
		return
	}
	ws := st.Workspaces[idx]
	isActive := idx == st.ActiveWorkspace
	isSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && idx == st.SelectedWorkspace

	rowBg := pal.SidebarBg
	rowFg := pal.Subtext0
	if isSelected {
		rowBg = pal.SelectionBg
		rowFg = pal.Text
	} else if isActive {
		rowBg = pal.ActiveRowBg
		rowFg = pal.Text
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)

	col := startCol
	endCol := startCol + width
	if isSelected && col < endCol {
		lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
	} else if isActive && col < endCol {
		lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
	}
	col++

	if idx < 9 && col+2 <= endCol {
		lb.drawText(col, 2, fmt.Sprintf("%d", idx+1), tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
	}
	col += 2

	wsStatus, unseen := st.WorkspaceStatus(ws)
	dot, dotCol := StatusDotForWordAt(wsStatus, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
	}
	col += 2

	suffix := ""
	if ws.Machine != "" {
		suffix = "@" + ws.Machine
	} else if len(ws.Tabs) > 1 {
		suffix = fmt.Sprintf("%dt", len(ws.Tabs))
	}
	sw := runewidth.StringWidth(suffix)

	// Right-aligned suffix (@machine or Nt) sits at far right; optional compact git hint
	// sits to its left only when workspace name keeps comfortable breathing room.
	rightEdge := endCol - 1
	if sw > 0 && rightEdge-sw >= col {
		sufCol := pal.Overlay0
		if ws.Machine != "" {
			sufCol = pal.Mauve
		}
		lb.drawText(rightEdge-sw, sw, suffix, tcell.StyleDefault.Background(rowBg).Foreground(sufCol))
		rightEdge -= sw + 1
	}

	if st.WorkspaceGit != nil {
		if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo {
			minNameW := minInt(runewidth.StringWidth(ws.Name), 8)
			if minNameW < 4 {
				minNameW = 4
			}
			spare := (rightEdge - col) - minNameW - 1
			if spare >= 2 {
				dirtyStr := ""
				if g.DirtyCount > 0 {
					dirtyStr = fmt.Sprintf("±%d", g.DirtyCount)
				}
				abStr := ""
				if g.Ahead > 0 {
					abStr += fmt.Sprintf("↑%d", g.Ahead)
				}
				if g.Behind > 0 {
					abStr += fmt.Sprintf("↓%d", g.Behind)
				}
				shortBr := g.Branch
				if runewidth.StringWidth(shortBr) > 10 {
					shortBr = truncateRunewidth(shortBr, 10)
				}

				dw := runewidth.StringWidth(dirtyStr)
				abw := runewidth.StringWidth(abStr)
				bw := runewidth.StringWidth(shortBr)

				// Choose the richest git hint that fits comfortably without crowding ws.Name.
				fullW := bw
				if dw > 0 {
					if fullW > 0 {
						fullW++
					}
					fullW += dw
				}
				if abw > 0 && fullW+1+abw <= spare {
					fullW += 1 + abw
				} else {
					abStr, abw = "", 0
				}

				switch {
				case fullW > 0 && fullW <= spare && bw > 0:
					x := rightEdge - fullW
					lb.drawText(x, bw, shortBr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
					x += bw
					if dw > 0 {
						x++
						lb.drawText(x, dw, dirtyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
						x += dw
					}
					if abw > 0 {
						x++
						abCol := pal.Green
						if g.Ahead == 0 && g.Behind > 0 {
							abCol = pal.Red
						}
						lb.drawText(x, abw, abStr, tcell.StyleDefault.Background(rowBg).Foreground(abCol))
					}
					rightEdge -= fullW + 1
				case dw > 0 && dw <= spare:
					x := rightEdge - dw
					lb.drawText(x, dw, dirtyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
					rightEdge -= dw + 1
				}
			}
		}
	}

	avail := rightEdge - col
	if avail > 0 {
		nameStyle := rowStyle
		if isActive || isSelected {
			nameStyle = nameStyle.Bold(true)
		}
		lb.drawText(col, avail, ws.Name, nameStyle)
	}
}

func drawSidebarLowerRow(
	lb *lineBuf,
	startCol, width, rowIdx int,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	if width <= 0 || rowIdx < 0 || rowIdx >= len(geom.SidebarLowerRows) {
		return
	}
	row := geom.SidebarLowerRows[rowIdx]
	isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 1 && rowIdx == st.SelectedAgentRow
	iconStyle := programs.IconStyle(cfg.IconStyle)
	endCol := startCol + width

	if row.Kind == state.SidebarRowGroupHeader {
		rowBg := pal.SidebarBg
		if isNavSelected {
			rowBg = pal.SelectionBg
		}
		lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		if isNavSelected && startCol < endCol {
			lb.setRune(startCol, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
		}
		col := startCol + 1
		chevron := '▾'
		if row.Collapsed {
			chevron = '▸'
		}
		if col < endCol {
			lb.setRune(col, chevron, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		}
		col += 2
		if row.HasProgram {
			if icon := row.GroupProgram.Icon(iconStyle); icon != 0 && col+2 < endCol {
				ic := row.GroupProgram.Color
				if ic == tcell.ColorDefault {
					ic = pal.Accent
				}
				lb.setRune(col, icon, tcell.StyleDefault.Background(rowBg).Foreground(ic))
				col += 2
			}
		}
		hdrText := fmt.Sprintf("%s (%d)", row.GroupTitle, row.GroupCount)
		hdrCol := pal.Subtext0
		if isNavSelected {
			hdrCol = pal.Text
		}
		if endCol-col-1 > 0 {
			lb.drawText(col, endCol-col-1, hdrText, tcell.StyleDefault.Background(rowBg).Foreground(hdrCol).Bold(true))
		}
		return
	}

	entry := row.Entry
	rowBg := pal.SidebarBg
	rowFg := pal.Subtext0
	if isNavSelected {
		rowBg = pal.SelectionBg
		rowFg = pal.Text
	} else if entry.Active {
		rowBg = pal.ActiveRowBg
		rowFg = pal.Text
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)

	col := startCol
	if isNavSelected && col < endCol {
		lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus))
	} else if entry.Active && col < endCol {
		lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
	}
	col++

	if entry.IsSubAgent && entry.TreePrefix != "" {
		pw := runewidth.StringWidth(entry.TreePrefix)
		if col+pw < endCol-4 {
			lb.drawText(col, pw, entry.TreePrefix, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			col += pw
		}
	}

	if entry.Pinned && col+2 < endCol {
		lb.setRune(col, '★', tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		col += 2
	}

	dot, dotCol := StatusDotForWordAt(entry.Status, entry.Unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		col += 2
	}

	if icon := entry.Program.Icon(iconStyle); icon != 0 && col+2 < endCol {
		iconCol := entry.Program.Color
		if iconCol == tcell.ColorDefault {
			iconCol = pal.Overlay1
		}
		lb.setRune(col, icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
		col += 2
	}

	statusTag := entry.Status
	if entry.Progress != nil && entry.Status == "working" {
		statusTag = fmt.Sprintf("%d%%", *entry.Progress)
	}
	if entry.Unseen && statusTag == "done" {
		statusTag = "done!"
	}
	tw := runewidth.StringWidth(statusTag)
	avail := endCol - col - tw - 1
	if tw > 0 {
		avail--
	}

	label := entry.PaneName
	if !entry.IsSubAgent && entry.Workspace != "" {
		label = entry.PaneName + " · " + entry.Workspace
	}
	if avail > 0 {
		lblStyle := rowStyle
		if !entry.Mounted {
			lblStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		}
		if entry.Active || isNavSelected || entry.Status == "blocked" || entry.Unseen {
			lblStyle = lblStyle.Bold(true)
		}
		lb.drawText(col, avail, label, lblStyle)
	}
	if tw > 0 && endCol-tw-1 >= col {
		lb.drawText(endCol-tw-1, tw, statusTag, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
	}
}

type peekChipSpec struct {
	ID   string
	Chip HotkeyChip
}

func sidebarPeekChips(entry state.AgentEntry, compact bool) []peekChipSpec {
	if entry.Status == "blocked" {
		return []peekChipSpec{
			{ID: "peek:yes", Chip: HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipSuccessFill, Compact: compact}},
			{ID: "peek:no", Chip: HotkeyChip{Label: "No", HotkeyIdx: 0, Tone: ChipDanger, Compact: compact}},
			{ID: "peek:reply", Chip: HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
			{ID: "peek:open", Chip: HotkeyChip{Label: "Open", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
		}
	}
	out := []peekChipSpec{
		{ID: "peek:reply", Chip: HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
	}
	if entry.Status == "working" || entry.Status == "idle" || entry.Status == "done" || entry.Status == "" {
		out = append(out, peekChipSpec{ID: "peek:interrupt", Chip: HotkeyChip{Label: "^C", HotkeyIdx: -1, Tone: ChipDanger, Compact: compact}})
	}
	out = append(out, peekChipSpec{ID: "peek:open", Chip: HotkeyChip{Label: "Open", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}})
	return out
}

func layoutSidebarPeekButtons(peekRect layout.Rect, entry state.AgentEntry) []ModalButtonHit {
	if peekRect.Empty() || peekRect.H < 2 {
		return nil
	}
	compact := peekRect.W < 28
	specs := sidebarPeekChips(entry, compact)
	btnY := peekRect.Y + peekRect.H - 1
	x := peekRect.X + 1
	maxX := peekRect.X + peekRect.W - 1
	var hits []ModalButtonHit
	for _, sp := range specs {
		w := sp.Chip.Width()
		if w <= 0 || x+w > maxX {
			break
		}
		hits = append(hits, ModalButtonHit{
			ID:   sp.ID,
			Rect: layout.Rect{X: x, Y: btnY, W: w, H: 1},
		})
		x += w + 1
	}
	return hits
}

func drawSidebarPeekRowInto(
	lb *lineBuf,
	startCol, width, rowIdx, totalRows int,
	geom ViewGeometry,
	st *state.AppState,
	pal config.Palette,
) {
	if width <= 0 || st.SelectedAgentRow < 0 || st.SelectedAgentRow >= len(geom.SidebarLowerRows) {
		return
	}
	row := geom.SidebarLowerRows[st.SelectedAgentRow]
	if row.Kind != state.SidebarRowEntry {
		return
	}
	entry := row.Entry
	bg := pal.PanelBg
	lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Text))

	// Row 0: crisp hairline header showing agent name + live status.
	if rowIdx == 0 {
		divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
		lb.fillRange(startCol, width, "─", divStyle)
		title := " " + entry.PaneName
		if entry.Status != "" {
			title += " · " + entry.Status
			if entry.StatusKind != "" {
				title += " (" + entry.StatusKind + ")"
			}
		}
		title += " "
		hdrCol := pal.Accent
		switch entry.Status {
		case "blocked", "error":
			hdrCol = pal.Red
		case "working":
			hdrCol = pal.Blue
		case "done":
			hdrCol = pal.Green
		}
		if width > 2 {
			lb.drawText(startCol+1, width-2, truncateRunewidth(title, width-2), tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
		}
		return
	}

	// Bottom row: clickable Option D triage chips.
	if rowIdx == totalRows-1 {
		compact := width < 28
		specs := sidebarPeekChips(entry, compact)
		col := startCol + 1
		endCol := startCol + width - 1
		for _, sp := range specs {
			w := sp.Chip.Width()
			if w <= 0 || col+w > endCol {
				break
			}
			drawHotkeyChipInto(lb, col, sp.Chip, pal)
			col += w + 1
		}
		return
	}

	// Body rows (1 .. totalRows-2): optional OSC 7501 status message + recent terminal output lines.
	bodyIdx := rowIdx - 1
	bodyCap := totalRows - 2
	if bodyCap <= 0 || width <= 2 {
		return
	}
	var lines []string
	var styles []tcell.Style
	if entry.Message != "" {
		msgCol := pal.Yellow
		if entry.Status == "blocked" || entry.Status == "error" {
			msgCol = pal.Red
		} else if entry.Status == "done" {
			msgCol = pal.Green
		}
		lines = append(lines, "▸ "+entry.Message)
		styles = append(styles, tcell.StyleDefault.Background(bg).Foreground(msgCol).Bold(true))
	}
	snap := st.PeekCache[entry.TerminalAddr]
	rem := bodyCap - len(lines)
	if rem > 0 {
		switch {
		case snap != nil && len(snap.Lines) > 0:
			src := snap.Lines
			if len(src) > rem {
				src = src[len(src)-rem:]
			}
			for _, l := range src {
				lines = append(lines, l)
				styles = append(styles, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
			}
		case snap != nil && snap.Loading:
			lines = append(lines, "loading preview…")
			styles = append(styles, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		case snap != nil && snap.Error != "":
			lines = append(lines, snap.Error)
			styles = append(styles, tcell.StyleDefault.Background(bg).Foreground(pal.Red))
		default:
			lines = append(lines, "no output yet")
			styles = append(styles, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}
	if bodyIdx >= 0 && bodyIdx < len(lines) {
		lb.drawText(startCol+1, width-2, truncateRunewidth(lines[bodyIdx], width-2), styles[bodyIdx])
	}
}

// Unused layout import guard — layout.Rect is used via geom fields.
var _ layout.Rect
