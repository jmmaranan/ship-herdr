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

// RenderSidebar draws the two-section sidebar: Workspaces on top, draggable divider,
// and attention-ranked Agents/Terminals (with agent/program icons) on bottom.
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

	wsRect := geom.SidebarWSRect
	agRect := geom.SidebarAgentRect
	contentW := wsRect.W
	if contentW <= 0 {
		for y := area.Y; y < area.Y+area.H; y++ {
			screen.Put(area.X+area.W-1, y, "│", borderStyle)
		}
		return
	}

	var lb lineBuf
	flushSidebarRow := func(y int) {
		lb.setRune(area.W-1, '│', borderStyle)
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
		hdrStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true)
		lb.drawText(1, contentW-5, "WORKSPACES", hdrStyle)
		btnStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		lb.drawText(contentW-4, 4, "[+]", btnStyle)
		flushSidebarRow(wsRect.Y)
		markRow(wsRect.Y)
	}

	// --- Workspaces Rows ---
	for i, hit := range geom.WorkspaceRows {
		if i >= len(st.Workspaces) {
			break
		}
		ws := st.Workspaces[i]
		isActive := i == st.ActiveWorkspace
		isSelected := st.Mode == state.ModeNavigate && i == st.SelectedWorkspace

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

	// --- Divider between Workspaces and Agents ---
	div := geom.SidebarDividerRect
	if !div.Empty() {
		divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
		lb.reset(area.W, "─", divStyle)
		label := fmt.Sprintf(" AGENTS (%d) ", len(geom.AgentEntries))
		lw := runewidth.StringWidth(label)
		if lw < div.W {
			lb.drawText(1, div.W-1, label, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
		}
		flushSidebarRow(div.Y)
		markRow(div.Y)
	}

	// --- Agents Rows ---
	iconStyle := programs.IconStyle(cfg.IconStyle)
	for i, hit := range geom.AgentRows {
		if i >= len(geom.AgentEntries) {
			break
		}
		entry := geom.AgentEntries[i]
		rowBg := bg
		rowFg := pal.Subtext0
		if entry.Active {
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
			if entry.Active || entry.Status == "blocked" || entry.Unseen {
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
	if len(geom.AgentEntries) == 0 && !agRect.Empty() && agRect.H > 0 {
		lb.reset(area.W, " ", baseStyle)
		lb.drawText(2, agRect.W-2, "no live terminals", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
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
