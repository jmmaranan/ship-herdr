package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
	"github.com/herdrdev/ship-herdr/internal/vt"
)

// VTProvider resolves a pane ID to its live PaneVT emulator.
type VTProvider interface {
	PaneVT(id layout.PaneID) *vt.PaneVT
}

// ConvertColor maps an ultraviolet/ansi color.Color to a tcell.Color losslessly.
func ConvertColor(c color.Color) tcell.Color {
	if c == nil {
		return tcell.ColorDefault
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return tcell.PaletteColor(int(v))
	case ansi.IndexedColor:
		return tcell.PaletteColor(int(v))
	case ansi.RGBColor:
		return tcell.NewRGBColor(int32(v.R), int32(v.G), int32(v.B))
	default:
		r, g, b, a := c.RGBA()
		if a == 0 {
			return tcell.ColorDefault
		}
		return tcell.NewRGBColor(int32(r>>8), int32(g>>8), int32(b>>8))
	}
}

// ConvertStyle converts an ultraviolet cell Style into a tcell.Style.
func ConvertStyle(s uv.Style) tcell.Style {
	st := tcell.StyleDefault.
		Foreground(ConvertColor(s.Fg)).
		Background(ConvertColor(s.Bg))

	if s.Attrs&uv.AttrBold != 0 {
		st = st.Bold(true)
	}
	if s.Attrs&uv.AttrFaint != 0 {
		st = st.Dim(true)
	}
	if s.Attrs&uv.AttrItalic != 0 {
		st = st.Italic(true)
	}
	if s.Attrs&uv.AttrBlink != 0 || s.Attrs&uv.AttrRapidBlink != 0 {
		st = st.Blink(true)
	}
	if s.Attrs&uv.AttrReverse != 0 {
		st = st.Reverse(true)
	}
	if s.Attrs&uv.AttrStrikethrough != 0 {
		st = st.StrikeThrough(true)
	}
	if s.Underline != 0 {
		st = st.Underline(true)
	}
	return st
}

// RenderPanes draws all visible panes and split dividers for the active tab.
func RenderPanes(
	screen tcell.Screen,
	st *state.AppState,
	vts VTProvider,
	geom ViewGeometry,
	cfg config.Config,
	pal config.Palette,
) {
	RenderPanesAt(screen, st, vts, geom, cfg, pal, time.Now())
}

// RenderPanesAt draws all visible panes and split dividers using now for spinner animation.
func RenderPanesAt(
	screen tcell.Screen,
	st *state.AppState,
	vts VTProvider,
	geom ViewGeometry,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	tab := st.CurrentTab()
	if tab == nil {
		renderEmptyState(screen, geom.TerminalArea, pal)
		return
	}

	multiPane := len(geom.Panes) > 1
	for _, pr := range geom.Panes {
		pane := tab.Panes[pr.ID]
		var pvt *vt.PaneVT
		if vts != nil {
			pvt = vts.PaneVT(pr.ID)
		}
		renderSinglePane(screen, st, tab, pane, pr, pvt, multiPane, cfg, pal, now)
	}

	// Draw split dividers on top of boundaries.
	drawSplitBorders(screen, geom.SplitBorders, pal)
}

func renderEmptyState(screen tcell.Screen, area layout.Rect, pal config.Palette) {
	if area.Empty() {
		return
	}
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(tcell.ColorDefault))
	lines := []string{
		"ship-herdr",
		"",
		"No active workspace",
		"Press prefix+shift+n to create a workspace, or prefix+? for help",
	}
	startY := area.Y + (area.H-len(lines))/2
	for i, line := range lines {
		y := startY + i
		if y < area.Y || y >= area.Y+area.H {
			continue
		}
		style := tcell.StyleDefault.Foreground(pal.Subtext0)
		if i == 0 {
			style = tcell.StyleDefault.Foreground(pal.Accent).Bold(true)
		}
		x := area.X + (area.W-runewidth.StringWidth(line))/2
		if x < area.X {
			x = area.X
		}
		drawText(screen, x, y, area.X+area.W-x, line, style)
	}
}

func renderSinglePane(
	screen tcell.Screen,
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	pr layout.PaneRect,
	pvt *vt.PaneVT,
	multiPane bool,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	if pr.Rect.Empty() {
		return
	}
	content := pr.Inner

	// Draw compact pane header bar when multi-pane, zoomed, in copy mode, or scrolled back.
	showHeader := pr.Inner.Y > pr.Rect.Y
	if showHeader {
		renderPaneHeader(screen, st, tab, pane, pr, pvt, cfg, pal, now)
	}

	if content.Empty() {
		return
	}

	// Clear pane content background.
	fillRect(screen, content, ' ', tcell.StyleDefault)

	if pvt == nil {
		msg := "connecting to terminal..."
		if pane != nil && pane.TerminalAddr != "" {
			if t := st.Terminals[pane.TerminalAddr]; t != nil && t.State == "finished" {
				msg = fmt.Sprintf("[%s finished]", pane.TerminalAddr)
			} else if t != nil && t.IsLost() {
				msg = fmt.Sprintf("[%s lost — waiting for recovery]", pane.TerminalAddr)
			}
		}
		drawText(screen, content.X+1, content.Y+content.H/2, content.W-2, msg, tcell.StyleDefault.Foreground(pal.Overlay1))
		return
	}

	sbLen := pvt.ScrollbackLen()
	scrollOff := pvt.ScrollOffset()
	showScrollbar := sbLen > 0 && content.W >= 4 && scrollOff > 0
	vtWidth := content.W
	if showScrollbar {
		vtWidth = content.W - 1
	}

	topAbsRow := pvt.ViewportTopAbsRow()
	selActive, selR0, selC0, selR1, selC1 := pvt.SelectionBounds()

	// Copy mode overrides selection & draws its own cursor.
	var cm *state.CopyModeState
	if st.Mode == state.ModeCopy && st.CopyMode != nil && st.CopyMode.PaneID == pr.ID {
		cm = st.CopyMode
	}

	selStyle := tcell.StyleDefault.Background(pal.SelectionBg).Foreground(pal.Text)
	cmCursorStyle := tcell.StyleDefault.Background(pal.Accent).Foreground(pal.AccentFg).Bold(true)

	for vy := 0; vy < content.H; vy++ {
		absRow := topAbsRow + vy
		for vx := 0; vx < vtWidth; vx++ {
			cell := pvt.ViewportCellAt(vx, vy)
			var mainR rune = ' '
			var comb []rune
			var cellStyle tcell.Style = tcell.StyleDefault
			width := 1

			if cell != nil {
				if cell.Width == 0 {
					// Continuation cell of a wide character; already handled by leading cell.
					continue
				}
				width = cell.Width
				cellStyle = ConvertStyle(cell.Style)
				if cell.Content != "" {
					runes := []rune(cell.Content)
					mainR = runes[0]
					if len(runes) > 1 {
						comb = runes[1:]
					}
				}
			}

			// Highlight copy-mode selection or mouse selection.
			if cm != nil {
				if cm.CursorRow == absRow && cm.CursorCol == vx {
					cellStyle = cmCursorStyle
				} else if cm.Visual && inCopySelection(cm, absRow, vx) {
					cellStyle = selStyle
				}
			} else if selActive && inRange(absRow, vx, selR0, selC0, selR1, selC1) {
				cellStyle = selStyle
			}

			screen.SetContent(content.X+vx, content.Y+vy, mainR, comb, cellStyle)
			if width > 1 {
				vx += width - 1
			}
		}
	}

	// Render right-edge scrollbar when scrolled back into history.
	if showScrollbar {
		renderScrollbar(screen, content.X+content.W-1, content.Y, content.H, sbLen, scrollOff, pal)
	}

	// Subtle copy-mode / scroll-offset badge in top-right corner of pane.
	if cm != nil {
		badge := fmt.Sprintf(" COPY %d/%d ", cm.CursorRow+1, maxInt(1, pvt.TotalLines()))
		if cm.VisualLine {
			badge = " COPY LINE "
		} else if cm.Visual {
			badge = " COPY SEL "
		}
		if cm.SearchActive {
			dir := "/"
			if !cm.SearchForward {
				dir = "?"
			}
			badge = fmt.Sprintf(" %s%s ", dir, cm.SearchQuery)
		}
		bw := runewidth.StringWidth(badge)
		bx := content.X + content.W - bw
		if bx < content.X {
			bx = content.X
		}
		drawText(screen, bx, content.Y, content.W, badge, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
	} else if scrollOff > 0 {
		badge := fmt.Sprintf(" ↑%d ", scrollOff)
		bw := runewidth.StringWidth(badge)
		bx := content.X + content.W - bw - 1
		if bx >= content.X {
			drawText(screen, bx, content.Y, bw, badge, tcell.StyleDefault.Background(pal.Surface1).Foreground(pal.Text))
		}
	}

	_ = multiPane
}

func renderPaneHeader(
	screen tcell.Screen,
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	pr layout.PaneRect,
	pvt *vt.PaneVT,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	bg := pal.SurfaceDim
	fg := pal.Subtext0
	if pr.IsFocused {
		bg = pal.ActiveRowBg
		fg = pal.Text
	}
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(fg)
	fillRect(screen, layout.Rect{X: pr.Rect.X, Y: pr.Rect.Y, W: pr.Rect.W, H: 1}, ' ', baseStyle)

	if pane == nil {
		return
	}
	word, _, _, progress := st.TerminalStatus(pane.TerminalAddr)
	dot, dotColor := StatusDotForWordAt(word, false, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	x := pr.Rect.X
	maxX := pr.Rect.X + pr.Rect.W

	// Focus bar indicator.
	if pr.IsFocused {
		screen.SetContent(x, pr.Rect.Y, '▎', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent))
	} else {
		screen.SetContent(x, pr.Rect.Y, ' ', nil, baseStyle)
	}
	x++

	// Status dot.
	screen.SetContent(x, pr.Rect.Y, dot, nil, tcell.StyleDefault.Background(bg).Foreground(dotColor))
	x += 2

	// Agent / program icon.
	t := st.Terminals[pane.TerminalAddr]
	prog := programs.Resolve(t)
	if icon := prog.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 && x+2 < maxX {
		iconCol := prog.Color
		if iconCol == tcell.ColorDefault {
			iconCol = pal.Overlay1
		}
		screen.SetContent(x, pr.Rect.Y, icon, nil, tcell.StyleDefault.Background(bg).Foreground(iconCol))
		x += 2
	}

	// Pane name / title.
	name := pane.CustomName
	if name == "" {
		if prog.Name != "" {
			name = prog.Name
		} else if t != nil {
			name = t.DisplayName()
		}
	}
	if name == "" {
		name = pane.TerminalAddr
	}
	title := name
	if t != nil {
		if live, ok := programs.IsTellingTitle(t.Title, t.Address, prog); ok && live != name {
			title += " · " + live
		}
	}
	if t != nil && t.Keep {
		title += " [keep]"
	}
	if tab.Zoomed && pr.IsFocused {
		title += " [ZOOM]"
	}

	// Right-aligned address + status label.
	rightParts := []string{pane.TerminalAddr}
	if word != "" {
		if progress != nil {
			rightParts = append(rightParts, fmt.Sprintf("%s %d%%", word, *progress))
		} else {
			rightParts = append(rightParts, word)
		}
	}
	rightText := " " + strings.Join(rightParts, " · ") + " "
	rw := runewidth.StringWidth(rightText)

	availLeft := (maxX - x) - rw
	if availLeft > 0 {
		nameStyle := baseStyle
		if pr.IsFocused {
			nameStyle = nameStyle.Bold(true)
		}
		drawText(screen, x, pr.Rect.Y, availLeft, title, nameStyle)
	}
	if maxX-rw >= x {
		drawText(screen, maxX-rw, pr.Rect.Y, rw, rightText, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	_ = pvt
}

func renderScrollbar(screen tcell.Screen, x, y, h, sbLen, scrollOff int, pal config.Palette) {
	if h <= 0 {
		return
	}
	total := sbLen + h
	thumbH := (h * h) / total
	if thumbH < 1 {
		thumbH = 1
	}
	if thumbH > h {
		thumbH = h
	}
	// scrollOff=0 -> thumb at bottom; scrollOff=sbLen -> thumb at top.
	maxTop := h - thumbH
	thumbTop := maxTop
	if sbLen > 0 {
		thumbTop = maxTop - (scrollOff*maxTop)/sbLen
	}
	trackStyle := tcell.StyleDefault.Foreground(pal.Surface1)
	thumbStyle := tcell.StyleDefault.Foreground(pal.Accent)
	for row := 0; row < h; row++ {
		if row >= thumbTop && row < thumbTop+thumbH {
			screen.SetContent(x, y+row, '┃', nil, thumbStyle)
		} else {
			screen.SetContent(x, y+row, '│', nil, trackStyle)
		}
	}
}

func drawSplitBorders(screen tcell.Screen, borders []layout.SplitBorder, pal config.Palette) {
	if len(borders) == 0 {
		return
	}
	style := tcell.StyleDefault.Foreground(pal.Surface1)
	// Track cell bitmask: 1=up, 2=down, 4=left, 8=right for crisp junctions.
	type pt struct{ x, y int }
	mask := make(map[pt]uint8)

	for _, b := range borders {
		if b.Dir == layout.SplitVertical {
			for y := b.Area.Y; y < b.Area.Y+b.Area.H; y++ {
				mask[pt{b.Pos, y}] |= 1 | 2
			}
		} else {
			for x := b.Area.X; x < b.Area.X+b.Area.W; x++ {
				mask[pt{x, b.Pos}] |= 4 | 8
			}
		}
	}
	for p, m := range mask {
		ch := '│'
		switch {
		case m&(1|2) != 0 && m&(4|8) != 0:
			ch = '┼'
		case m&(4|8) != 0:
			ch = '─'
		default:
			ch = '│'
		}
		screen.SetContent(p.x, p.y, ch, nil, style)
	}
}

func inCopySelection(cm *state.CopyModeState, row, col int) bool {
	r0, c0, r1, c1 := cm.AnchorRow, cm.AnchorCol, cm.CursorRow, cm.CursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, r1 = r1, r0
		c0, c1 = c1, c0
	}
	if cm.VisualLine {
		return row >= r0 && row <= r1
	}
	return inRange(row, col, r0, c0, r1, c1)
}

func inRange(row, col, r0, c0, r1, c1 int) bool {
	if row < r0 || row > r1 {
		return false
	}
	if r0 == r1 {
		return col >= c0 && col <= c1
	}
	if row == r0 {
		return col >= c0
	}
	if row == r1 {
		return col <= c1
	}
	return true
}

// StatusDot returns the glyph and color representing a terminal's OSC 7501 status.
func StatusDot(st *state.AppState, addr string, pal config.Palette) (rune, tcell.Color) {
	return StatusDotStyled(st, addr, "dots", pal)
}

// StatusDotStyled renders status using either "dots" or "symbols" style (matching herdr).
func StatusDotStyled(st *state.AppState, addr, style string, pal config.Palette) (rune, tcell.Color) {
	word, _, _, _ := st.TerminalStatus(addr)
	return StatusDotForWordStyled(word, false, style, pal)
}

func StatusDotForWord(word string, unseen bool, pal config.Palette) (rune, tcell.Color) {
	return StatusDotForWordStyled(word, unseen, "dots", pal)
}

var brailleSpinnerFrames = [...]rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// SpinnerRune returns the active Braille spinner frame for now (100ms per frame).
func SpinnerRune(now time.Time) rune {
	idx := (now.UnixMilli() / 100) % int64(len(brailleSpinnerFrames))
	if idx < 0 {
		idx = -idx
	}
	return brailleSpinnerFrames[idx]
}

func StatusDotForWordStyled(word string, unseen bool, style string, pal config.Palette) (rune, tcell.Color) {
	return StatusDotForWordAt(word, unseen, style, false, pal, time.Time{})
}

// StatusDotForWordAt returns the status glyph and color, using an animated Braille spinner
// for "working" when animate is true.
func StatusDotForWordAt(word string, unseen bool, style string, animate bool, pal config.Palette, now time.Time) (rune, tcell.Color) {
	symbols := strings.EqualFold(style, "symbols")
	switch word {
	case "blocked":
		if symbols {
			return '×', pal.Red
		}
		return '●', pal.Red
	case "error":
		return '✖', pal.Red
	case "working":
		if animate {
			return SpinnerRune(now), pal.Yellow
		}
		if symbols {
			return '◐', pal.Yellow
		}
		return '●', pal.Yellow
	case "done":
		col := pal.Green
		if unseen {
			col = pal.Teal
		}
		if symbols {
			return '✓', col
		}
		return '●', col
	case "idle":
		return '○', pal.Green
	case "lost":
		return '◌', pal.Peach
	case "finished":
		return '·', pal.Overlay0
	default:
		if unseen {
			return '●', pal.Blue
		}
		return '·', pal.Overlay0
	}
}
