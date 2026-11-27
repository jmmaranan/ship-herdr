package ui

import (
	"fmt"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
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
		if st.SidebarSortDir == "desc" {
			sortLbl = "za↓"
		} else {
			sortLbl = "az↑"
		}
	default:
		sortLbl = "att" + arrow
	}

	filterLbl = "!"
	return groupLbl, sortLbl, filterLbl
}

// RenderSidebar draws the two-section sidebar: Workspaces on top, draggable divider,
// and attention-ranked / grouped / sortable Agents & Terminals on bottom.
func RenderSidebar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette) {
	RenderSidebarAt(screen, st, geom, cfg, pal, time.Now())
}

// RenderSidebarAt draws the two-section sidebar using now for animated status spinners.
// Each row is staged in a lineBuf and flushed once so tcell's cell-diff skips unchanged rows.
func RenderSidebarAt(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.SidebarRect
	if area.Empty() {
		return
	}
	bg := pal.SidebarBg
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)

	borderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
	if st.Mode == state.ModeNavigate {
		borderStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Accent)
	}
	scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

	wsRect := geom.SidebarWSRect
	agRect := geom.SidebarAgentRect
	contentW := wsRect.W
	if contentW <= 0 {
		for y := area.Y; y < area.Y+area.H; y++ {
			screen.Put(area.X+area.W-1, y, "│", borderStyle)
		}
		return
	}

	wsFirstRowY := wsRect.Y + 1
	wsLastRowY := wsRect.Y + wsRect.H - 1
	agFirstRowY := agRect.Y
	agLastRowY := agRect.Y + agRect.H - 1

	var lb lineBuf
	flushSidebarRow := func(y int) {
		ch := '│'
		stBorder := borderStyle
		if geom.MobileInboxOpen {
			ch = ' '
			stBorder = baseStyle
		}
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
		lb.flush(screen, area.X, y)
	}
	drawnRows := make([]bool, area.H)
	markRow := func(y int) {
		if idx := y - area.Y; idx >= 0 && idx < len(drawnRows) {
			drawnRows[idx] = true
		}
	}

	// --- Workspaces Header ---
	if wsRect.H > 0 {
		lb.reset(area.W, " ", baseStyle)
		hdrCol := pal.Overlay1
		if st.Mode == state.ModeNavigate && st.NavigateSection == 0 {
			hdrCol = pal.Accent
		}
		hdrStyle := tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true)
		lb.drawText(1, contentW-5, "SPACES", hdrStyle)
		btnStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		lb.drawText(contentW-4, 4, "[+]", btnStyle)
		flushSidebarRow(wsRect.Y)
		markRow(wsRect.Y)
	}

	// --- Workspaces Rows (scrollable) ---
	for _, hit := range geom.WorkspaceRows {
		i := hit.Index
		if i < 0 || i >= len(st.Workspaces) {
			continue
		}
		ws := st.Workspaces[i]
		isActive := i == st.ActiveWorkspace
		isSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && i == st.SelectedWorkspace

		rowBg := bg
		rowFg := pal.Subtext0
		if isSelected {
			rowBg = pal.SelectionBg
			rowFg = pal.Text
		} else if isActive {
			rowBg = pal.ActiveRowBg
			rowFg = pal.Text
		}
		rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		lb.reset(area.W, " ", rowStyle)

		col := 0
		if isActive {
			lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}
		col++

		if i < 9 {
			lb.drawText(col, 2, fmt.Sprintf("%d", i+1), tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
		}
		col += 2

		wsStatus, unseen := st.WorkspaceStatus(ws)
		dot, dotCol := StatusDotForWordAt(wsStatus, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		col += 2

		suffix := ""
		if ws.Machine != "" {
			suffix = "@" + ws.Machine
		} else if len(ws.Tabs) > 1 {
			suffix = fmt.Sprintf("%dt", len(ws.Tabs))
		}
		sw := runewidth.StringWidth(suffix)
		avail := contentW - col - sw - 1
		if avail > 0 {
			nameStyle := rowStyle
			if isActive || isSelected {
				nameStyle = nameStyle.Bold(true)
			}
			lb.drawText(col, avail, ws.Name, nameStyle)
		}
		if sw > 0 && contentW-sw-1 >= col {
			sufCol := pal.Overlay0
			if ws.Machine != "" {
				sufCol = pal.Mauve
			}
			lb.drawText(contentW-sw-1, sw, suffix, tcell.StyleDefault.Background(rowBg).Foreground(sufCol))
		}
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
	}

	// --- Divider between Workspaces and Agents/Terminals ---
	div := geom.SidebarDividerRect
	if !div.Empty() {
		divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
		lb.reset(area.W, "─", divStyle)

		gLbl, sLbl, fLbl := sidebarDividerBadgeLabels(st)
		badgeStart := contentW
		if !geom.SidebarGroupRect.Empty() {
			badgeStart = geom.SidebarGroupRect.X - 1
		} else if !geom.SidebarSortRect.Empty() {
			badgeStart = geom.SidebarSortRect.X - 1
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
		if st.Mode == state.ModeNavigate && st.NavigateSection == 1 {
			hdrCol = pal.Accent
		}
		if lblMax > 0 {
			lb.drawText(1, lblMax, label, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
		}

		if !geom.SidebarGroupRect.Empty() {
			gCol := pal.Overlay1
			if st.SidebarGroupBy != "none" {
				gCol = pal.Accent
			}
			lb.drawText(geom.SidebarGroupRect.X, geom.SidebarGroupRect.W, gLbl, tcell.StyleDefault.Background(bg).Foreground(gCol).Bold(true))
		}
		if !geom.SidebarSortRect.Empty() {
			sCol := pal.Subtext0
			if st.SidebarSortBy != "attention" || st.SidebarSortDir != "desc" {
				sCol = pal.Accent
			}
			lb.drawText(geom.SidebarSortRect.X, geom.SidebarSortRect.W, sLbl, tcell.StyleDefault.Background(bg).Foreground(sCol).Bold(true))
		}
		if !geom.SidebarFilterRect.Empty() {
			fCol := pal.Overlay0
			if st.SidebarAttentionOnly {
				fCol = pal.Yellow
			}
			lb.drawText(geom.SidebarFilterRect.X, geom.SidebarFilterRect.W, fLbl, tcell.StyleDefault.Background(bg).Foreground(fCol).Bold(true))
		}
		flushSidebarRow(div.Y)
		markRow(div.Y)
	}

	// --- Lower Sidebar Rows (group headers + scrollable entries) ---
	iconStyle := programs.IconStyle(cfg.IconStyle)
	for _, hit := range geom.SidebarVisibleRows {
		rowIdx := hit.Index
		if rowIdx < 0 || rowIdx >= len(geom.SidebarLowerRows) {
			continue
		}
		row := geom.SidebarLowerRows[rowIdx]
		isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 1 && rowIdx == st.SelectedAgentRow

		if row.Kind == state.SidebarRowGroupHeader {
			rowBg := bg
			if isNavSelected {
				rowBg = pal.SelectionBg
			}
			lb.reset(area.W, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			col := 1
			chevron := '▾'
			if row.Collapsed {
				chevron = '▸'
			}
			lb.setRune(col, chevron, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			col += 2
			if row.HasProgram {
				if icon := row.GroupProgram.Icon(iconStyle); icon != 0 && col+2 < contentW {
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
			lb.drawText(col, contentW-col-1, hdrText, tcell.StyleDefault.Background(rowBg).Foreground(hdrCol).Bold(true))
			flushSidebarRow(hit.Rect.Y)
			markRow(hit.Rect.Y)
			continue
		}

		entry := row.Entry
		rowBg := bg
		rowFg := pal.Subtext0
		if isNavSelected {
			rowBg = pal.SelectionBg
			rowFg = pal.Text
		} else if entry.Active {
			rowBg = pal.ActiveRowBg
			rowFg = pal.Text
		}
		rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		lb.reset(area.W, " ", rowStyle)

		col := 0
		maxCol := contentW
		if entry.Active {
			lb.setRune(col, '▎', tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}
		col++

		if entry.IsSubAgent && entry.TreePrefix != "" {
			pw := runewidth.StringWidth(entry.TreePrefix)
			if col+pw < maxCol-4 {
				lb.drawText(col, pw, entry.TreePrefix, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
				col += pw
			}
		}

		if entry.Pinned && col+2 < maxCol {
			lb.setRune(col, '★', tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
			col += 2
		}

		dot, dotCol := StatusDotForWordAt(entry.Status, entry.Unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
		if col < maxCol {
			lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			col += 2
		}

		if icon := entry.Program.Icon(iconStyle); icon != 0 && col+2 < maxCol {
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
		avail := maxCol - col - tw - 1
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
		if tw > 0 && maxCol-tw-1 >= col {
			lb.drawText(maxCol-tw-1, tw, statusTag, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		}
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
	}

	// Footer hint if agents section is empty.
	if len(geom.SidebarLowerRows) == 0 && !agRect.Empty() && agRect.H > 0 {
		lb.reset(area.W, " ", baseStyle)
		emptyMsg := "no live terminals"
		if st.SidebarAttentionOnly {
			emptyMsg = "no agents need attention"
		}
		lb.drawText(2, agRect.W-2, emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		flushSidebarRow(agRect.Y)
		markRow(agRect.Y)
	}

	// Fill any untouched blank rows once.
	for i, drawn := range drawnRows {
		if drawn {
			continue
		}
		lb.reset(area.W, " ", baseStyle)
		flushSidebarRow(area.Y + i)
	}
}
