package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
)

// HitRow maps a rendered sidebar row to its index and screen rect.
type HitRow struct {
	Index int
	Rect  layout.Rect
}

// TabHit maps a tab pill in the tab bar to its tab index and screen rect.
type TabHit struct {
	TabIdx int
	Rect   layout.Rect
}

// ViewGeometry holds every computed region and hit-test target for a frame.
// Computed purely from (width, height, state) with zero side effects.
type ViewGeometry struct {
	Full               layout.Rect
	SidebarRect        layout.Rect
	SidebarWSRect      layout.Rect
	SidebarDividerRect layout.Rect
	SidebarAgentRect   layout.Rect
	SidebarResizeX     int
	NewWSRect          layout.Rect

	MainRect     layout.Rect
	TabBarRect   layout.Rect
	TerminalArea layout.Rect
	StatusBarRect layout.Rect

	Panes        []layout.PaneRect
	SplitBorders []layout.SplitBorder

	WorkspaceRows []HitRow
	AgentEntries  []state.AgentEntry
	AgentRows     []HitRow
	TabHits       []TabHit
	NewTabRect    layout.Rect
}

// ComputeGeometry calculates all screen regions and pane/hit rectangles for the frame.
func ComputeGeometry(w, h int, st *state.AppState) ViewGeometry {
	return ComputeGeometryWithConfig(w, h, st, config.Default())
}

// ComputeGeometryWithConfig calculates all screen regions using cfg's icon/status settings.
func ComputeGeometryWithConfig(w, h int, st *state.AppState, cfg config.Config) ViewGeometry {
	g := ViewGeometry{
		Full:           layout.Rect{X: 0, Y: 0, W: w, H: h},
		SidebarResizeX: -1,
	}
	if w <= 0 || h <= 0 || st == nil {
		return g
	}

	bodyH := h
	if st.StatusBarVisible && h >= 2 {
		bodyH = h - 1
		g.StatusBarRect = layout.Rect{X: 0, Y: h - 1, W: w, H: 1}
	}

	mainX := 0
	mainW := w
	if st.SidebarVisible && w >= 36 {
		sw := st.SidebarWidth
		if sw < 14 {
			sw = 14
		}
		if sw > w/2 {
			sw = w / 2
		}
		g.SidebarRect = layout.Rect{X: 0, Y: 0, W: sw, H: bodyH}
		g.SidebarResizeX = sw - 1
		mainX = sw
		mainW = w - sw

		contentW := sw - 1
		if contentW > 0 && bodyH > 0 {
			wsH := int(math.Round(float64(bodyH) * st.SidebarSplitRatio))
			if bodyH < 6 {
				wsH = (bodyH + 1) / 2
			} else {
				if wsH < 3 {
					wsH = 3
				}
				if wsH > bodyH-3 {
					wsH = bodyH - 3
				}
			}
			g.SidebarWSRect = layout.Rect{X: 0, Y: 0, W: contentW, H: wsH}
			g.NewWSRect = layout.Rect{X: contentW - 4, Y: 0, W: 4, H: 1}
			if bodyH >= 6 {
				g.SidebarDividerRect = layout.Rect{X: 0, Y: wsH, W: contentW, H: 1}
				g.SidebarAgentRect = layout.Rect{X: 0, Y: wsH + 1, W: contentW, H: bodyH - wsH - 1}
			} else {
				g.SidebarAgentRect = layout.Rect{X: 0, Y: wsH, W: contentW, H: bodyH - wsH}
			}

			// Workspace hit rows (below 1-line WORKSPACES header).
			for i := range st.Workspaces {
				y := g.SidebarWSRect.Y + 1 + i
				if y >= g.SidebarWSRect.Y+g.SidebarWSRect.H {
					break
				}
				g.WorkspaceRows = append(g.WorkspaceRows, HitRow{
					Index: i,
					Rect:  layout.Rect{X: 0, Y: y, W: contentW, H: 1},
				})
			}

			// Agent hit rows.
			g.AgentEntries = st.AgentEntries()
			for i := range g.AgentEntries {
				y := g.SidebarAgentRect.Y + i
				if y >= g.SidebarAgentRect.Y+g.SidebarAgentRect.H {
					break
				}
				g.AgentRows = append(g.AgentRows, HitRow{
					Index: i,
					Rect:  layout.Rect{X: 0, Y: y, W: contentW, H: 1},
				})
			}
		}
	}

	g.MainRect = layout.Rect{X: mainX, Y: 0, W: mainW, H: bodyH}
	termY := 0
	termH := bodyH
	if st.TabBarVisible && bodyH >= 3 {
		g.TabBarRect = layout.Rect{X: mainX, Y: 0, W: mainW, H: 1}
		termY = 1
		termH = bodyH - 1
		g.computeTabBarHits(st, cfg)
	}
	g.TerminalArea = layout.Rect{X: mainX, Y: termY, W: mainW, H: termH}

	if tab := st.CurrentTab(); tab != nil && tab.Layout != nil {
		rawPanes := tab.Layout.ComputePanes(g.TerminalArea, tab.Zoomed)
		multi := len(rawPanes) > 1
		for i := range rawPanes {
			showHeader := (multi || tab.Zoomed || st.Mode == state.ModeCopy) && rawPanes[i].Rect.H >= 3
			if showHeader {
				rawPanes[i].Inner = layout.Rect{
					X: rawPanes[i].Rect.X,
					Y: rawPanes[i].Rect.Y + 1,
					W: rawPanes[i].Rect.W,
					H: rawPanes[i].Rect.H - 1,
				}
			} else {
				rawPanes[i].Inner = rawPanes[i].Rect
			}
		}
		g.Panes = rawPanes
		g.SplitBorders = tab.Layout.Splits(g.TerminalArea, tab.Zoomed)
	}

	return g
}

func tabPillParts(st *state.AppState, tab *state.Tab, idx int, cfg config.Config) (prefix string, icon rune, prog programs.Info, name string, status string, unseen bool) {
	_, _, prog = st.TabLeadPane(tab)
	icon = prog.Icon(programs.IconStyle(cfg.IconStyle))
	name = st.TabDisplayName(tab)
	if runewidth.StringWidth(name) > 26 {
		name = truncateRunewidth(name, 26)
	}
	if tab.Zoomed {
		name += " [Z]"
	}
	status, unseen = st.TabStatus(tab)
	prefix = fmt.Sprintf(" %d: ", idx+1)
	return
}

func tabPillWidth(prefix string, icon rune, name, status string) int {
	w := runewidth.StringWidth(prefix)
	if icon != 0 {
		w += 2 // icon + space
	}
	w += runewidth.StringWidth(name) + 1 // trailing space
	if status == "working" || status == "blocked" || status == "error" || status == "done" {
		w += 2 // space + dot
	}
	return w
}

func truncateRunewidth(s string, maxW int) string {
	if maxW <= 1 {
		return "…"
	}
	var out []rune
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > maxW-1 {
			return string(out) + "…"
		}
		out = append(out, r)
		w += rw
	}
	return string(out)
}

func (g *ViewGeometry) computeTabBarHits(st *state.AppState, cfg config.Config) {
	ws := st.CurrentWorkspace()
	if ws == nil || g.TabBarRect.Empty() {
		return
	}
	x := g.TabBarRect.X + 1
	maxX := g.TabBarRect.X + g.TabBarRect.W
	for i, tab := range ws.Tabs {
		prefix, icon, _, name, status, _ := tabPillParts(st, tab, i, cfg)
		w := tabPillWidth(prefix, icon, name, status)
		if x+w > maxX-5 {
			break
		}
		g.TabHits = append(g.TabHits, TabHit{
			TabIdx: i,
			Rect:   layout.Rect{X: x, Y: g.TabBarRect.Y, W: w, H: 1},
		})
		x += w + 1
	}
	if x+3 <= maxX {
		g.NewTabRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: 3, H: 1}
	}
}

// Render draws the entire ship-herdr frame to screen and returns the computed ViewGeometry.
func Render(
	screen tcell.Screen,
	st *state.AppState,
	vts VTProvider,
	cfg config.Config,
	pal config.Palette,
	km *config.Keymap,
	now time.Time,
) ViewGeometry {
	w, h := screen.Size()
	geom := ComputeGeometryWithConfig(w, h, st, cfg)

	RenderSidebarAt(screen, st, geom, cfg, pal, now)
	renderTabBar(screen, st, geom, cfg, pal, now)
	RenderPanesAt(screen, st, vts, geom, cfg, pal, now)
	renderStatusBar(screen, st, geom, pal, km)

	if st.ConfigDiagnostic != "" {
		renderDiagnostic(screen, geom.TerminalArea, st.ConfigDiagnostic, pal)
	}
	if toast := st.ActiveToast(now); toast != nil {
		RenderToast(screen, geom.TerminalArea, toast, pal)
	}

	// Render modal overlay on top if active.
	modalCurX, modalCurY, modalCurVis := RenderModal(screen, geom.Full, st, cfg, pal, km)

	// Position hardware cursor cleanly.
	if st.Modal != nil && st.Modal.Kind != state.ModalNone {
		if modalCurVis {
			screen.ShowCursor(modalCurX, modalCurY)
		} else {
			screen.HideCursor()
		}
	} else if st.Mode == state.ModeCopy || st.Mode == state.ModeNavigate || st.Mode == state.ModeResize {
		screen.HideCursor()
	} else {
		positionPaneCursor(screen, geom, vts)
	}

	screen.Show()
	return geom
}

func positionPaneCursor(screen tcell.Screen, geom ViewGeometry, vts VTProvider) {
	if vts == nil {
		screen.HideCursor()
		return
	}
	for _, pr := range geom.Panes {
		if !pr.IsFocused {
			continue
		}
		pvt := vts.PaneVT(pr.ID)
		if pvt == nil {
			screen.HideCursor()
			return
		}
		cx, cy, vis, _ := pvt.Cursor()
		if !vis || cx < 0 || cy < 0 || cx >= pr.Inner.W || cy >= pr.Inner.H {
			screen.HideCursor()
			return
		}
		screen.ShowCursor(pr.Inner.X+cx, pr.Inner.Y+cy)
		return
	}
	screen.HideCursor()
}

func renderTabBar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.TabBarRect
	if area.Empty() {
		return
	}
	bg := pal.PanelBg
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	ws := st.CurrentWorkspace()
	if ws == nil {
		lb.flush(screen, area.X, area.Y)
		return
	}
	for _, hit := range geom.TabHits {
		tab := ws.Tabs[hit.TabIdx]
		isActive := hit.TabIdx == ws.ActiveTab
		prefix, icon, prog, name, status, unseen := tabPillParts(st, tab, hit.TabIdx, cfg)

		pillBg := pal.Surface0
		pillFg := pal.Subtext0
		if isActive {
			pillBg = pal.Accent
			pillFg = pal.AccentFg
		}
		baseStyle := tcell.StyleDefault.Background(pillBg).Foreground(pillFg)
		if isActive {
			baseStyle = baseStyle.Bold(true)
		}
		col := hit.Rect.X - area.X
		endCol := col + hit.Rect.W
		lb.fillRange(col, hit.Rect.W, " ", baseStyle)

		lb.drawText(col, endCol-col, prefix, baseStyle)
		col += runewidth.StringWidth(prefix)

		if icon != 0 && col+1 < endCol {
			iconFg := prog.Color
			if isActive || iconFg == tcell.ColorDefault {
				iconFg = pillFg
			}
			lb.setRune(col, icon, tcell.StyleDefault.Background(pillBg).Foreground(iconFg))
			col += 2
		}

		if col < endCol {
			lb.drawText(col, endCol-col, name, baseStyle)
			col += runewidth.StringWidth(name)
		}

		if (status == "working" || status == "blocked" || status == "error" || status == "done") && col+1 < endCol {
			dot, dotCol := StatusDotForWordAt(status, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
			if isActive {
				dotCol = pillFg
			}
			lb.setRune(col+1, dot, tcell.StyleDefault.Background(pillBg).Foreground(dotCol))
		}
	}
	if !geom.NewTabRect.Empty() {
		lb.drawText(geom.NewTabRect.X-area.X, geom.NewTabRect.W, " + ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}

	// Right-aligned workspace cwd / machine info.
	right := ws.Cwd
	if ws.Machine != "" {
		right = ws.Machine + ":" + right
	}
	if right != "" {
		rw := runewidth.StringWidth(right) + 1
		minCol := (geom.NewTabRect.X - area.X) + geom.NewTabRect.W + 2
		rCol := area.W - rw
		if rCol > minCol {
			lb.drawText(rCol, rw, right, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}
	lb.flush(screen, area.X, area.Y)
}

func renderStatusBar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, pal config.Palette, km *config.Keymap) {
	area := geom.StatusBarRect
	if area.Empty() {
		return
	}
	bg := pal.PanelBg
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	col := 0
	// Mode badge.
	modeBg := pal.Surface0
	modeFg := pal.Text
	modeText := " SHIP "
	switch st.Mode {
	case state.ModePrefix:
		modeBg = pal.Accent
		modeFg = pal.AccentFg
		modeText = " PREFIX "
	case state.ModeNavigate:
		modeBg = pal.Mauve
		modeFg = pal.AccentFg
		modeText = " NAVIGATE "
	case state.ModeResize:
		modeBg = pal.Peach
		modeFg = pal.AccentFg
		modeText = " RESIZE "
	case state.ModeCopy:
		modeBg = pal.Yellow
		modeFg = pal.AccentFg
		modeText = " COPY "
	}
	mw := runewidth.StringWidth(modeText)
	lb.drawText(col, mw, modeText, tcell.StyleDefault.Background(modeBg).Foreground(modeFg).Bold(true))
	col += mw + 1

	// Contextual hint bar.
	var hint string
	switch st.Mode {
	case state.ModePrefix:
		hint = "a launch · v/- split · h/j/k/l/←↓↑→ focus · c tab · w nav · g goto · [ copy · V img · * pin · u unread · z zoom · s settings · ? help · q detach"
	case state.ModeNavigate:
		hint = "↑↓ workspaces · h/j/k/l panes · tab cycle · 1..9 switch · enter open · esc back"
	case state.ModeResize:
		hint = "h/j/k/l or arrows resize pane · esc / enter done"
	case state.ModeCopy:
		hint = "h/j/k/l move · w/b word · 0/^/$ line · g/G top/bottom · ctrl+u/d page · v/V select · y yank · / ? search · n/N next · q/esc exit"
	default:
		prefix := "ctrl+b"
		if km != nil && km.PrefixLB != "" {
			prefix = km.PrefixLB
		}
		hint = fmt.Sprintf("%s prefix · %s ? help · %s g goto", prefix, prefix, prefix)
		if len(st.Notifications) > 0 {
			n := st.Notifications[0]
			hint = fmt.Sprintf("● %s (%s o to jump) · %s", n.Summary, prefix, hint)
		}
	}

	// Right side: core connection + live terminal count.
	liveCount := 0
	for _, t := range st.Terminals {
		if t.IsLive() {
			liveCount++
		}
	}
	connLabel := fmt.Sprintf(" hc %s · %d live ", st.CoreVersion, liveCount)
	connColor := pal.Green
	if !st.CoreConnected {
		if st.Reconnecting {
			connLabel = fmt.Sprintf(" hc reconnecting (#%d)… ", maxInt(1, st.ReconnectAttempt))
			connColor = pal.Yellow
		} else {
			connLabel = " hc disconnected "
			connColor = pal.Red
		}
	}
	rw := runewidth.StringWidth(connLabel)
	avail := area.W - col - rw - 1
	if avail > 0 {
		lb.drawText(col, avail, hint, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	if area.W-rw >= col {
		lb.drawText(area.W-rw, rw, connLabel, tcell.StyleDefault.Background(bg).Foreground(connColor))
	}
	lb.flush(screen, area.X, area.Y)
}

func renderDiagnostic(screen tcell.Screen, area layout.Rect, msg string, pal config.Palette) {
	if area.Empty() {
		return
	}
	text := " config: " + msg + " "
	w := runewidth.StringWidth(text)
	if w > area.W {
		w = area.W
	}
	drawText(screen, area.X+area.W-w, area.Y, w, text, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
}

// Drawing helpers

func fillRect(screen tcell.Screen, r layout.Rect, ch rune, style tcell.Style) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			screen.SetContent(x, y, ch, nil, style)
		}
	}
}

func drawText(screen tcell.Screen, x, y, maxW int, s string, style tcell.Style) {
	if maxW <= 0 {
		return
	}
	col := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxW {
			if maxW >= 1 && col < maxW {
				screen.SetContent(x+maxW-1, y, '…', nil, style)
			}
			return
		}
		screen.SetContent(x+col, y, r, nil, style)
		col += rw
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
