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
func RenderSidebarAt(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.SidebarRect
	if area.Empty() {
		return
	}
	bg := pal.SidebarBg
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	fillRect(screen, area, ' ', baseStyle)

	// Right-edge vertical border (also mouse drag target).
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
	if st.Mode == state.ModeNavigate {
		borderStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Accent)
	}
	borderX := area.X + area.W - 1
	for y := area.Y; y < area.Y+area.H; y++ {
		screen.SetContent(borderX, y, '│', nil, borderStyle)
	}

	wsRect := geom.SidebarWSRect
	agRect := geom.SidebarAgentRect
	contentW := wsRect.W
	if contentW <= 0 {
		return
	}

	// --- Workspaces Header ---
	if wsRect.H > 0 {
		hdrStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true)
		drawText(screen, wsRect.X+1, wsRect.Y, contentW-5, "WORKSPACES", hdrStyle)
		btnStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
		drawText(screen, wsRect.X+contentW-4, wsRect.Y, 4, "[+]", btnStyle)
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
		fillRect(screen, hit.Rect, ' ', rowStyle)

		x := hit.Rect.X
		y := hit.Rect.Y

		if isActive {
			screen.SetContent(x, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}
		x++

		// Workspace index (1..9).
		if i < 9 {
			drawText(screen, x, y, 2, fmt.Sprintf("%d", i+1), tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
		}
		x += 2

		// Status dot / spinner.
		wsStatus, unseen := st.WorkspaceStatus(ws)
		dot, dotCol := StatusDotForWordAt(wsStatus, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
		screen.SetContent(x, y, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		// Right-aligned tab count or machine badge.
		suffix := ""
		if ws.Machine != "" {
			suffix = "@" + ws.Machine
		} else if len(ws.Tabs) > 1 {
			suffix = fmt.Sprintf("%dt", len(ws.Tabs))
		}
		sw := runewidth.StringWidth(suffix)
		avail := (hit.Rect.X + hit.Rect.W) - x - sw - 1
		if avail > 0 {
			nameStyle := rowStyle
			if isActive || isSelected {
				nameStyle = nameStyle.Bold(true)
			}
			drawText(screen, x, y, avail, ws.Name, nameStyle)
		}
		if sw > 0 && hit.Rect.X+hit.Rect.W-sw-1 >= x {
			sufCol := pal.Overlay0
			if ws.Machine != "" {
				sufCol = pal.Mauve
			}
			drawText(screen, hit.Rect.X+hit.Rect.W-sw-1, y, sw, suffix, tcell.StyleDefault.Background(rowBg).Foreground(sufCol))
		}
	}

	// --- Divider between Workspaces and Agents ---
	div := geom.SidebarDividerRect
	if !div.Empty() {
		divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
		for x := div.X; x < div.X+div.W; x++ {
			screen.SetContent(x, div.Y, '─', nil, divStyle)
		}
		label := fmt.Sprintf(" AGENTS (%d) ", len(geom.AgentEntries))
		lw := runewidth.StringWidth(label)
		if lw < div.W {
			drawText(screen, div.X+1, div.Y, div.W-1, label, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
		}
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
		fillRect(screen, hit.Rect, ' ', rowStyle)

		x := hit.Rect.X
		y := hit.Rect.Y
		maxX := hit.Rect.X + hit.Rect.W
		if entry.Active {
			screen.SetContent(x, y, '▎', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		}
		x++

		// Nested sub-agent tree connectors (e.g. "├ ", "└ ", "│ └ ").
		if entry.IsSubAgent && entry.TreePrefix != "" {
			pw := runewidth.StringWidth(entry.TreePrefix)
			if x+pw < maxX-4 {
				drawText(screen, x, y, pw, entry.TreePrefix, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
				x += pw
			}
		}

		// Shared pinned badge (`herdr.pinned`).
		if entry.Pinned && x+2 < maxX {
			screen.SetContent(x, y, '★', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
			x += 2
		}

		dot, dotCol := StatusDotForWordAt(entry.Status, entry.Unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
		if x < maxX {
			screen.SetContent(x, y, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			x += 2
		}

		// Agent / program icon with brand accent color.
		if icon := entry.Program.Icon(iconStyle); icon != 0 && x+2 < maxX {
			iconCol := entry.Program.Color
			if iconCol == tcell.ColorDefault {
				iconCol = pal.Overlay1
			}
			screen.SetContent(x, y, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
			x += 2
		}

		statusTag := entry.Status
		if entry.Progress != nil && entry.Status == "working" {
			statusTag = fmt.Sprintf("%d%%", *entry.Progress)
		}
		if entry.Unseen && statusTag == "done" {
			statusTag = "done!"
		}
		tw := runewidth.StringWidth(statusTag)
		avail := maxX - x - tw - 1
		if tw > 0 {
			avail-- // leave a 1-cell gap before the right-aligned status tag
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
			drawText(screen, x, y, avail, label, lblStyle)
		}
		if tw > 0 && maxX-tw-1 >= x {
			drawText(screen, maxX-tw-1, y, tw, statusTag, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		}
	}

	// Footer hint if agents section is empty.
	if len(geom.AgentEntries) == 0 && !agRect.Empty() && agRect.H > 0 {
		drawText(screen, agRect.X+2, agRect.Y, agRect.W-2, "no live terminals", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	}
}
