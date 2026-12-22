package ui

import (
	"fmt"
	"image/color"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

// VTProvider resolves a pane ID to its live PaneVT emulator.
type VTProvider interface {
	PaneVT(id layout.PaneID) *vt.PaneVT
}

// PaneCacheProvider is an optional interface implemented by VTProvider to reuse converted
// tcell cell grids across frames (and recent tab switches) when a pane's RenderGen is unchanged.
type PaneCacheProvider interface {
	PaneRenderCache() *PaneRenderCache
}

// HostGraphicsTracker is an optional interface implemented by VTProvider to receive
// per-frame LRU touches of rendered host image IDs and drain host-bound APC G batches
// right before screen.Show().
type HostGraphicsTracker interface {
	TouchHostGraphicsID(hostID uint32)
	DrainHostGraphics() []byte
	ReconcileDirectGraphics(geom ViewGeometry) (preDeletes []byte, postPlaces []byte)
	HostGraphicsTestSink() io.Writer
}

const maxCachedPaneSurfaces = 6

type cachedPaneCell struct {
	str   string
	style tcell.Style
	width int // 0 = continuation cell already covered by a preceding wide cell
}

type cachedPaneSurface struct {
	pvt       *vt.PaneVT
	renderGen uint64
	w, h      int
	bg, fg    tcell.Color
	dimmed    bool
	cells     []cachedPaneCell
	hostIDs   []uint32
	lastFrame uint64
}

// PaneRenderCache stores converted cell grids per pane (owned by the single-writer TUI loop).
// Unchanged or frozen panes replay directly without acquiring PaneVT's mutex or re-running ConvertStyle.
type PaneRenderCache struct {
	frame   uint64
	entries map[layout.PaneID]*cachedPaneSurface
}

// Clear drops all cached pane surfaces so closed PaneVT instances can be reclaimed immediately.
func (c *PaneRenderCache) Clear() {
	if c == nil {
		return
	}
	c.entries = nil
}

// Drop removes a single pane's cached surface (e.g. when a pane closes).
func (c *PaneRenderCache) Drop(id layout.PaneID) {
	if c == nil || c.entries == nil {
		return
	}
	delete(c.entries, id)
}

func (c *PaneRenderCache) evictOldestIfNeeded() {
	for len(c.entries) > maxCachedPaneSurfaces {
		var oldestID layout.PaneID
		var oldestFrame uint64
		first := true
		for id, e := range c.entries {
			if first || e.lastFrame < oldestFrame {
				oldestID = id
				oldestFrame = e.lastFrame
				first = false
			}
		}
		delete(c.entries, oldestID)
	}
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

// decodeKittyColorID extracts a 24-bit RGB or 8-bit 256-color Kitty image/placement ID
// from a cell color, rejecting 4-bit BasicColor per the Kitty Unicode placeholder spec.
func decodeKittyColorID(c color.Color) (uint32, bool) {
	if c == nil {
		return 0, false
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return 0, false
	case ansi.IndexedColor:
		return uint32(v), true
	case ansi.RGBColor:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	case color.RGBA:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	case color.NRGBA:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	default:
		r, g, b, a := c.RGBA()
		if a == 0 {
			return 0, false
		}
		return ((r >> 8) << 16) | ((g >> 8) << 8) | (b >> 8), true
	}
}

func appendUniqueUint32(dst []uint32, v uint32) []uint32 {
	for _, x := range dst {
		if x == v {
			return dst
		}
	}
	return append(dst, v)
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
	renderPanesIntoGeom(screen, st, vts, &geom, cfg, pal, now)
}

func renderPanesIntoGeom(
	screen tcell.Screen,
	st *state.AppState,
	vts VTProvider,
	geom *ViewGeometry,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) (curX, curY int, curVisible bool) {
	tab := st.CurrentTab()
	if tab == nil {
		renderEmptyState(screen, geom.TerminalArea, pal)
		return 0, 0, false
	}

	var cache *PaneRenderCache
	if cp, ok := vts.(PaneCacheProvider); ok {
		cache = cp.PaneRenderCache()
		if cache != nil {
			cache.frame++
		}
	}
	var gfxTracker HostGraphicsTracker
	if tr, ok := vts.(HostGraphicsTracker); ok {
		gfxTracker = tr
	}

	multiPane := 0
	for _, pr := range geom.Panes {
		if !state.IsDockPaneID(pr.ID) {
			multiPane++
		}
	}
	isMultiPane := multiPane > 1
	for _, pr := range geom.Panes {
		if state.IsDockPaneID(pr.ID) {
			continue
		}
		pane := tab.Panes[pr.ID]
		var pvt *vt.PaneVT
		if vts != nil && (pane == nil || !pane.IsWidget()) {
			pvt = vts.PaneVT(pr.ID)
		}
		cx, cy, cv := renderSinglePane(screen, st, tab, pane, pr, pvt, cache, gfxTracker, geom, isMultiPane, cfg, pal, now)
		if pr.IsFocused && cv {
			curX, curY, curVisible = cx, cy, true
		}
	}
	if cache != nil {
		cache.evictOldestIfNeeded()
	}

	// Draw split dividers on top of boundaries (only treat as boxed when every child pane is boxed,
	// matching ComputeGeometryWithConfig's hGap=0 condition).
	boxedPanes := false
	if !geom.IsMobile {
		for _, pr := range geom.Panes {
			if state.IsDockPaneID(pr.ID) {
				continue
			}
			boxedPanes = true
			if b, _ := paneBoxInsets(pr.Rect); !b {
				boxedPanes = false
				break
			}
		}
	}
	var tabSplitBorders []layout.SplitBorder
	for _, sb := range geom.SplitBorders {
		if sb.Source == "" {
			tabSplitBorders = append(tabSplitBorders, sb)
		}
	}
	drawSplitBorders(screen, tabSplitBorders, pal, boxedPanes)
	return curX, curY, curVisible
}

func renderEmptyState(screen tcell.Screen, area layout.Rect, pal config.Palette) {
	if area.Empty() {
		return
	}
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(paneBg))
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
		style := tcell.StyleDefault.Background(paneBg).Foreground(pal.Subtext0)
		if i == 0 {
			style = tcell.StyleDefault.Background(paneBg).Foreground(pal.Accent).Bold(true)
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
	cache *PaneRenderCache,
	gfxTracker HostGraphicsTracker,
	geom *ViewGeometry,
	multiPane bool,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) (int, int, bool) {
	if pr.Rect.Empty() {
		return 0, 0, false
	}
	content := pr.Inner

	boxed, padX := false, 0
	if !geom.IsMobile {
		boxed, padX = paneBoxInsets(pr.Rect)
	}
	if boxed {
		renderPaneBoxFrame(screen, st, tab, pane, pr, pvt, geom, multiPane, padX, cfg, pal, now)
	} else {
		// Compact fallback header bar when pane is too small for a 4-sided box border.
		showHeader := pr.Inner.Y > pr.Rect.Y
		if showHeader {
			renderPaneHeader(screen, st, tab, pane, pr, pvt, geom, cfg, pal, now)
		}
	}

	if content.Empty() {
		return 0, 0, false
	}

	if pane != nil && pane.IsWidget() {
		return renderWidgetPaneContent(screen, st, pane, pr, geom, cfg, pal, now)
	}

	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	defaultCellStyle := tcell.StyleDefault.Background(paneBg)

	if pvt == nil {
		fillRect(screen, content, ' ', defaultCellStyle)
		msg := "connecting to terminal..."
		if pane != nil && pane.TerminalAddr != "" {
			shownAddr := state.MaskTargetIP(pane.TerminalAddr)
			if t := st.Terminals[pane.TerminalAddr]; t != nil && t.State == "finished" {
				msg = fmt.Sprintf("[%s finished]", shownAddr)
			} else if t != nil && t.IsLost() {
				msg = fmt.Sprintf("[%s lost — waiting for recovery]", shownAddr)
			}
		}
		drawText(screen, content.X+1, content.Y+content.H/2, content.W-2, msg, defaultCellStyle.Foreground(pal.Overlay1))
		return 0, 0, false
	}

	// Copy mode overrides selection, highlights search matches, and previews link under cursor.
	var cm *state.CopyModeState
	var activeSearchQuery string
	var matchRows map[int][]vt.SearchMatch
	var curLink vt.DetectedLink
	var hasCurLink bool
	if st.Mode == state.ModeCopy && st.CopyMode != nil && st.CopyMode.PaneID == pr.ID {
		cm = st.CopyMode
		if cm.SearchActive {
			activeSearchQuery = cm.SearchQuery
		} else {
			activeSearchQuery = cm.LastSearch
		}
		if activeSearchQuery != "" {
			topAbs := pvt.ViewportTopAbsRow()
			matchRows = make(map[int][]vt.SearchMatch, content.H)
			for vy := 0; vy < content.H; vy++ {
				if ms := pvt.FindRowMatches(topAbs+vy, activeSearchQuery); len(ms) > 0 {
					matchRows[topAbs+vy] = ms
				}
			}
		}
		curLink, hasCurLink = pvt.LinkAt(cm.CursorRow, cm.CursorCol)
	}

	selStyle := tcell.StyleDefault.Background(pal.SelectionBg).Foreground(pal.Text)
	cmCursorStyle := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
	matchStyle := tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg)
	curMatchStyle := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)

	broadcasting := tab != nil && tab.Broadcast && !tab.Zoomed && multiPane
	paneStatus := ""
	if pane != nil {
		paneStatus, _, _, _ = st.TerminalStatus(pane.TerminalAddr)
	}
	dimPane := cfg.DimInactivePanes && multiPane && !pr.IsFocused && !broadcasting && paneStatus != "blocked" && paneStatus != "error"

	// Fast path: when no Copy Mode, selection, or scrollback overlay is active and the pane's
	// lock-free RenderGen + dimensions match our cached surface, replay converted tcell cells
	// without acquiring PaneVT's mutex or re-running ConvertStyle.
	canCache := cache != nil && cm == nil && !pvt.IsScrolled() && !pvt.HasSelection()
	if canCache && cache.entries != nil {
		if entry := cache.entries[pr.ID]; entry != nil &&
			entry.pvt == pvt &&
			entry.renderGen == pvt.RenderGen() &&
			entry.w == content.W &&
			entry.h == content.H &&
			entry.bg == paneBg &&
			entry.fg == pal.Text &&
			entry.dimmed == dimPane &&
			len(entry.cells) == content.W*content.H {
			entry.lastFrame = cache.frame
			if gfxTracker != nil && len(entry.hostIDs) > 0 {
				for _, hid := range entry.hostIDs {
					gfxTracker.TouchHostGraphicsID(hid)
				}
			}
			for vy := 0; vy < content.H; vy++ {
				rowOff := vy * content.W
				screenY := content.Y + vy
				for vx := 0; vx < content.W; vx++ {
					cc := entry.cells[rowOff+vx]
					if cc.width == 0 {
						continue
					}
					screen.Put(content.X+vx, screenY, cc.str, cc.style)
				}
			}
			return 0, 0, false
		}
	}

	var sbLen, scrollOff, totalLines int
	var showScrollbar bool

	// Single read lock across the entire pane grid, writing each cell once via screen.Put
	// without a prior fillRect so tcell's cell-diff cache skips unchanged cells completely.
	pvt.WithViewportRead(func(view *vt.ViewportView) {
		sbLen = view.ScrollbackLen
		scrollOff = view.ScrollOffset
		totalLines = view.TotalLines
		showScrollbar = sbLen > 0 && content.W >= 4 && scrollOff > 0
		vtWidth := content.W
		if showScrollbar {
			vtWidth = content.W - 1
		}

		var cacheCells []cachedPaneCell
		var cacheEntry *cachedPaneSurface
		if canCache && !showScrollbar && scrollOff == 0 && !view.SelActive {
			if cache.entries == nil {
				cache.entries = make(map[layout.PaneID]*cachedPaneSurface, 8)
			}
			cacheEntry = cache.entries[pr.ID]
			if cacheEntry == nil {
				cacheEntry = &cachedPaneSurface{}
				cache.entries[pr.ID] = cacheEntry
			}
			need := content.W * content.H
			if cap(cacheEntry.cells) < need {
				cacheEntry.cells = make([]cachedPaneCell, need)
			} else {
				cacheEntry.cells = cacheEntry.cells[:need]
			}
			cacheCells = cacheEntry.cells
		}

		topAbsRow := view.TopAbsRow
		selActive := view.SelActive
		selR0, selC0, selR1, selC1 := view.SelR0, view.SelC0, view.SelR1, view.SelC1
		gfxSnap := view.GraphicsSnapshot
		var lastTouchedHostID uint32
		var renderedHostIDs []uint32
		var haveCachedStyle bool
		var lastUVStyle uv.Style
		var lastTcellStyle tcell.Style

		for vy := 0; vy < content.H; vy++ {
			absRow := topAbsRow + vy
			screenY := content.Y + vy
			rowOff := vy * content.W
			var rowMatches []vt.SearchMatch
			if matchRows != nil {
				rowMatches = matchRows[absRow]
			}
			var prevRowPlaceholder bool
			var prevRowFg24 uint32
			var prevRowMSB uint32

			for vx := 0; vx < vtWidth; vx++ {
				cell := view.CellAt(vx, vy)
				str := " "
				cellStyle := defaultCellStyle
				width := 1
				isPlaceholder := false
				var placeholderFg tcell.Color

				if cell != nil {
					if cell.Width == 0 {
						// Normal continuation columns of wide glyphs are skipped via vx += width-1 below,
						// so any cell.Width == 0 reached here is orphaned — clear it cleanly.
						prevRowPlaceholder = false
						screen.Put(content.X+vx, screenY, " ", defaultCellStyle)
						if cacheCells != nil {
							cacheCells[rowOff+vx] = cachedPaneCell{str: " ", style: defaultCellStyle, width: 1}
						}
						continue
					}
					width = cell.Width
					if cell.Content != "" {
						str = cell.Content
					}

					if vt.IsKittyPlaceholder(str) {
						fg24, hasFg := decodeKittyColorID(cell.Style.Fg)
						placementID, _ := decodeKittyColorID(cell.Style.UnderlineColor)
						diacCount := 0
						thirdOffset := -1
						var thirdRune rune
						for off := 4; off < len(str); {
							r, sz := utf8.DecodeRuneInString(str[off:])
							if sz <= 0 {
								break
							}
							diacCount++
							if diacCount == 3 {
								thirdOffset = off
								thirdRune = r
								break
							}
							off += sz
						}
						var msb uint32
						if diacCount >= 3 {
							if idx, ok := vt.KittyDiacriticIndex(thirdRune); ok && idx >= 0 && idx <= 255 {
								msb = uint32(idx)
							}
							if thirdOffset > 0 {
								str = str[:thirdOffset]
							}
						} else if prevRowPlaceholder && prevRowFg24 == fg24 {
							msb = prevRowMSB
						}
						prevRowPlaceholder = true
						prevRowFg24 = fg24
						prevRowMSB = msb

						paneImageID := (msb << 24) | fg24
						var hostID uint32
						var mapped bool
						if hasFg && gfxSnap != nil {
							hostID, mapped = gfxSnap.Lookup(paneImageID, placementID)
						}
						if mapped && hostID != 0 {
							isPlaceholder = true
							placeholderFg = tcell.NewRGBColor(
								int32((hostID>>16)&0xff),
								int32((hostID>>8)&0xff),
								int32(hostID&0xff),
							)
							cellBg := ConvertColor(cell.Style.Bg)
							if cell.Style.Bg == nil && paneBg != tcell.ColorDefault {
								cellBg = paneBg
							}
							cellStyle = tcell.StyleDefault.Foreground(placeholderFg).Background(cellBg).Underline(false)
							width = 1
							if hostID != lastTouchedHostID {
								lastTouchedHostID = hostID
								if gfxTracker != nil {
									gfxTracker.TouchHostGraphicsID(hostID)
								}
								if cacheEntry != nil {
									renderedHostIDs = appendUniqueUint32(renderedHostIDs, hostID)
								}
							}
						} else {
							// Unmapped/evicted/stale replayed U+10EEEE cell: blank cleanly so raw IDs never leak to host.
							str = " "
							cellStyle = defaultCellStyle
							width = 1
						}
					} else {
						prevRowPlaceholder = false
						if haveCachedStyle &&
							cell.Style.Attrs == lastUVStyle.Attrs &&
							cell.Style.Underline == lastUVStyle.Underline &&
							cell.Style.Fg == lastUVStyle.Fg &&
							cell.Style.Bg == lastUVStyle.Bg {
							cellStyle = lastTcellStyle
						} else {
							lastUVStyle = cell.Style
							lastTcellStyle = ConvertStyle(cell.Style)
							if paneBg != tcell.ColorDefault {
								if cell.Style.Bg == nil {
									lastTcellStyle = lastTcellStyle.Background(paneBg)
								}
								if cell.Style.Fg == nil && pal.Text != tcell.ColorDefault {
									lastTcellStyle = lastTcellStyle.Foreground(pal.Text)
								}
							}
							haveCachedStyle = true
							cellStyle = lastTcellStyle
						}
						if cell.Link.URL != "" {
							cellStyle = cellStyle.Underline(true)
						}
						// Never allow a wide glyph (e.g. from a wider frozen snapshot during shrink)
						// to spill its trailing column past the pane's right content edge.
						if width > 1 && vx+width > vtWidth {
							str = " "
							width = 1
						}
					}
				} else {
					prevRowPlaceholder = false
				}

				if isPlaceholder {
					// Protect Kitty placeholder foreground (24-bit hostID) and Underline(false) from
					// Copy Mode, selection, search, link hover, and dim_inactive_panes overrides.
					if cm != nil {
						if cm.CursorRow == absRow && cm.CursorCol == vx {
							cellStyle = cellStyle.Background(pal.Focus).Foreground(placeholderFg).Underline(false)
						} else if cm.Visual && inCopySelection(cm, absRow, vx) {
							cellStyle = cellStyle.Background(pal.SelectionBg).Foreground(placeholderFg).Underline(false)
						} else if m, ok := searchMatchAtCol(rowMatches, vx); ok {
							if cm.CursorRow == m.AbsRow && cm.CursorCol >= m.StartCol && cm.CursorCol <= m.EndCol {
								cellStyle = cellStyle.Background(pal.Focus).Foreground(placeholderFg).Underline(false)
							} else {
								cellStyle = cellStyle.Background(pal.Yellow).Foreground(placeholderFg).Underline(false)
							}
						}
					} else if selActive && inRange(absRow, vx, selR0, selC0, selR1, selC1) {
						cellStyle = cellStyle.Background(pal.SelectionBg).Foreground(placeholderFg).Underline(false)
					}
				} else {
					if cm != nil {
						if cm.CursorRow == absRow && cm.CursorCol == vx {
							cellStyle = cmCursorStyle
						} else if cm.Visual && inCopySelection(cm, absRow, vx) {
							cellStyle = selStyle
						} else if m, ok := searchMatchAtCol(rowMatches, vx); ok {
							if cm.CursorRow == m.AbsRow && cm.CursorCol >= m.StartCol && cm.CursorCol <= m.EndCol {
								cellStyle = curMatchStyle
							} else {
								cellStyle = matchStyle
							}
						} else if hasCurLink && absRow == curLink.AbsRow && vx >= curLink.StartCol && vx <= curLink.EndCol {
							cellStyle = cellStyle.Underline(true).Foreground(pal.Teal)
						}
					} else if selActive && inRange(absRow, vx, selR0, selC0, selR1, selC1) {
						cellStyle = selStyle
					}
					if dimPane {
						cellStyle = cellStyle.Dim(true)
					}
				}

				screen.Put(content.X+vx, screenY, str, cellStyle)
				if cacheCells != nil {
					cacheCells[rowOff+vx] = cachedPaneCell{str: str, style: cellStyle, width: width}
					for k := 1; k < width && vx+k < vtWidth; k++ {
						cacheCells[rowOff+vx+k] = cachedPaneCell{width: 0}
					}
				}
				if width > 1 {
					vx += width - 1
				}
			}
		}

		if cacheEntry != nil {
			cacheEntry.pvt = pvt
			cacheEntry.renderGen = view.RenderGen
			cacheEntry.w = content.W
			cacheEntry.h = content.H
			cacheEntry.bg = paneBg
			cacheEntry.fg = pal.Text
			cacheEntry.dimmed = dimPane
			cacheEntry.hostIDs = renderedHostIDs
			cacheEntry.lastFrame = cache.frame
		}
	})

	// Render right-edge scrollbar when scrolled back into history.
	if showScrollbar {
		renderScrollbar(screen, content.X+content.W-1, content.Y, content.H, sbLen, scrollOff, pal)
	}

	// Subtle copy-mode / scroll-offset badge in top-right corner of pane.
	if cm != nil {
		matchSuffix := ""
		if activeSearchQuery != "" {
			curIdx, totalMatches := pvt.SearchMatchIndex(activeSearchQuery, cm.CursorRow, cm.CursorCol, 999)
			switch {
			case totalMatches == 0:
				matchSuffix = " (0)"
			case curIdx > 0:
				matchSuffix = fmt.Sprintf(" [%d/%d]", curIdx, totalMatches)
			default:
				matchSuffix = fmt.Sprintf(" (%d)", totalMatches)
			}
		}
		var badge string
		switch {
		case cm.SearchActive:
			dir := "/"
			if !cm.SearchForward {
				dir = "?"
			}
			badge = fmt.Sprintf(" %s%s%s ", dir, cm.SearchQuery, matchSuffix)
		case cm.VisualLine:
			badge = " COPY LINE "
		case cm.Visual:
			badge = " COPY SEL "
		case activeSearchQuery != "":
			badge = fmt.Sprintf(" COPY %d/%d · /%s%s ", cm.CursorRow+1, maxInt(1, totalLines), truncateRunewidth(activeSearchQuery, 16), matchSuffix)
		case hasCurLink:
			badge = fmt.Sprintf(" COPY %d/%d · o:%s ", cm.CursorRow+1, maxInt(1, totalLines), truncateRunewidth(curLink.Target, 24))
		default:
			badge = fmt.Sprintf(" COPY %d/%d ", cm.CursorRow+1, maxInt(1, totalLines))
		}
		if runewidth.StringWidth(badge) > content.W {
			badge = truncateRunewidth(badge, content.W)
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
	return 0, 0, false
}

// buildPaneTitleInfo builds the pane display title, status word (for the left-aligned
// status indicator dot/spinner), and masked terminal address (pane ID) for the right side.
func buildPaneTitleInfo(
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	isFocused, broadcasting, isMobile bool,
) (prog programs.Info, title string, word string, addr string) {
	if pane != nil && pane.IsWidget() {
		title = widgetPaneTitle(pane, tab, isFocused, isMobile)
		return programs.Info{UnicodeIcon: state.WidgetIcon(pane.Widget), Name: state.WidgetTitle(pane.Widget)}, title, "", ""
	}
	word, _, _, _ = st.TerminalStatus(pane.TerminalAddr)
	t := st.Terminals[pane.TerminalAddr]
	prog = programs.Resolve(t)
	name := state.TerminalCustomName(t, pane)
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
	name = state.MaskTargetIP(name)
	title = name
	if t != nil {
		if live, ok := programs.IsTellingTitle(t.Title, t.Address, prog); ok {
			live = state.MaskTargetIP(live)
			if live != name {
				title += " · " + live
			}
		}
	}
	if t != nil && t.Keep && !isMobile {
		title += " [keep]"
	}
	if pane.PendingResume != nil {
		if isMobile {
			title += " [↻]"
		} else if pane.PendingResume.AgentName != "" {
			title += " [↻ " + pane.PendingResume.AgentName + "]"
		} else {
			title += " [↻ resume]"
		}
	}
	if tab.Zoomed && isFocused {
		if isMobile {
			title += " [Z]"
		} else {
			title += " [ZOOM]"
		}
	}
	if broadcasting {
		title += " [SYNC]"
	}

	addr = state.MaskTargetIP(pane.TerminalAddr)
	return prog, title, word, addr
}

// paneRightBadgeText formats the right-aligned pane header metadata:
// live working duration (when working), verified CLI model tag, and terminal address,
// progressively dropping optional tags so the centered pane title always keeps >= 6 cols.
func paneRightBadgeText(
	st *state.AppState,
	pane *state.Pane,
	word, title, addr string,
	maxRightW int,
	isMobile bool,
	now time.Time,
) string {
	if pane == nil || pane.IsWidget() || maxRightW < 3 {
		return ""
	}
	var workAge, modelTag string
	if t := st.Terminals[pane.TerminalAddr]; t != nil {
		if word == "working" && t.StatusMs != nil && *t.StatusMs > 0 {
			workAge = formatRelativeAge(now.Sub(unixMilliSafe(*t.StatusMs)))
		}
		if !isMobile && len(t.Argv) > 0 {
			if m := programs.ExtractModelFromArgv(t.Argv); m != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(m)) {
				modelTag = truncateRunewidth(m, 14)
			}
		}
	}
	joinParts := func(parts ...string) string {
		var nonEmpty []string
		for _, p := range parts {
			if p != "" {
				nonEmpty = append(nonEmpty, p)
			}
		}
		if len(nonEmpty) == 0 {
			return ""
		}
		return " " + strings.Join(nonEmpty, " · ") + " "
	}
	candidates := []string{
		joinParts(workAge, modelTag, addr),
		joinParts(workAge, addr),
		joinParts(modelTag, addr),
		joinParts(addr),
	}
	for _, cand := range candidates {
		if cand != "" && runewidth.StringWidth(cand) <= maxRightW {
			return cand
		}
	}
	return ""
}

// paneInboxBadgeLayout returns the clickable "[✉ N]" badge text and screen rect for a pane
// header (both boxed and unboxed) when the pane's terminal has queued inbound ship-send messages.
func paneInboxBadgeLayout(
	st *state.AppState,
	pane *state.Pane,
	pr layout.PaneRect,
	cycleRect layout.Rect,
	boxed bool,
) (badge string, rect layout.Rect) {
	// Stacked tiles render per-member [✉ N] badges inside drawStackMiniTabs,
	// so skip the tile-level badge here to avoid overlapping ⤢ ⋮ × controls.
	if st == nil || pane == nil || pane.IsWidget() || pane.TerminalAddr == "" || len(pr.StackPanes) > 1 {
		return "", layout.Rect{}
	}
	qCount := st.TerminalQueuedCount(pane.TerminalAddr)
	if qCount <= 0 {
		return "", layout.Rect{}
	}
	r := pr.Rect
	badge = fmt.Sprintf("[✉ %d]", qCount)
	bw := runewidth.StringWidth(badge)
	if bw <= 0 {
		return "", layout.Rect{}
	}
	if boxed {
		if r.W < 8 {
			return "", layout.Rect{}
		}
		maxCol := r.W - 2
		if pr.IsFocused && !cycleRect.Empty() && cycleRect.Y == r.Y && cycleRect.W > 0 {
			cx := cycleRect.X - r.X
			if cx >= 2 && cx+cycleRect.W <= r.W-1 {
				maxCol = cx - 1
			}
		}
		bx := maxCol - bw
		if bx <= 9 {
			return "", layout.Rect{}
		}
		return badge, layout.Rect{X: r.X + bx, Y: r.Y, W: bw, H: 1}
	}
	maxCol := r.W
	if pr.IsFocused && !cycleRect.Empty() && cycleRect.Y == r.Y && cycleRect.W > 0 && cycleRect.W < maxCol {
		maxCol -= cycleRect.W
	}
	bx := maxCol - bw - 1
	if bx < 8 {
		bx = maxCol - bw
	}
	if bx < 8 {
		return "", layout.Rect{}
	}
	return badge, layout.Rect{X: r.X + bx, Y: r.Y, W: bw, H: 1}
}

// focusedPaneTitleHit computes the clickable rect around the focused pane's centered
// "title ▾" segment and the exact screen X of the '▾' glyph for anchored popover placement.
func focusedPaneTitleHit(
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	pr layout.PaneRect,
	cycleRect layout.Rect,
	boxed, isMobile bool,
	cfg config.Config,
	now time.Time,
) (layout.Rect, int) {
	r := pr.Rect
	if pane == nil || r.W < 4 {
		return layout.Rect{}, 0
	}
	broadcasting := tab != nil && tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1
	prog, title, word, addr := buildPaneTitleInfo(st, tab, pane, pr.IsFocused, broadcasting, isMobile)
	icon := prog.Icon(programs.IconStyle(cfg.IconStyle))

	if boxed {
		if r.W < 8 {
			return layout.Rect{}, 0
		}
		leftCol := 2
		maxCol := r.W - 2
		if pr.IsFocused && !cycleRect.Empty() && cycleRect.Y == r.Y {
			if cycleRect.W > 0 && leftCol+cycleRect.W+2 < maxCol {
				cx := cycleRect.X - r.X
				if cx >= leftCol && cx+cycleRect.W <= r.W-1 {
					maxCol = cx - 1
				}
			}
		}
		if _, inboxRect := paneInboxBadgeLayout(st, pane, pr, cycleRect, true); !inboxRect.Empty() {
			if ix := inboxRect.X - r.X; ix > leftCol && ix < maxCol {
				maxCol = ix - 1
			}
		}
		if leftCol+3 < maxCol {
			leftCol += 2
			if icon != 0 && leftCol+3 < maxCol {
				leftCol += 2
			}
			leftCol++
		}
		rightText := paneRightBadgeText(st, pane, word, title, addr, maxCol-leftCol-8, isMobile, now)
		rw := runewidth.StringWidth(rightText)
		titleLimit := maxCol
		if rw > 0 {
			titleLimit = maxCol - rw - 1
		}
		leftMin := leftCol + 1
		availSeg := titleLimit - leftMin
		if availSeg < 4 {
			return layout.Rect{}, 0
		}
		prefixW := 1
		suffixW := 3 // " ▾ "
		if availSeg < prefixW+suffixW+2 {
			suffixW = 1
		}
		availName := availSeg - prefixW - suffixW
		if availName <= 0 {
			return layout.Rect{}, 0
		}
		shown := title
		if runewidth.StringWidth(shown) > availName {
			shown = truncateRunewidth(shown, availName)
		}
		shownW := runewidth.StringWidth(shown)
		segW := prefixW + shownW + suffixW
		startX := (r.W - segW) / 2
		if startX+segW > titleLimit {
			startX = titleLimit - segW
		}
		if startX < leftMin {
			startX = leftMin
		}
		arrowX := r.X + startX + prefixW + shownW
		if suffixW >= 3 {
			arrowX = r.X + startX + prefixW + shownW + 1
		}
		return layout.Rect{X: r.X + startX, Y: r.Y, W: segW, H: 1}, arrowX
	}

	// Unboxed / compact header bar.
	maxCol := r.W
	if pr.IsFocused && !cycleRect.Empty() && cycleRect.Y == r.Y && cycleRect.W > 0 && cycleRect.W < maxCol {
		maxCol -= cycleRect.W
	}
	if _, inboxRect := paneInboxBadgeLayout(st, pane, pr, cycleRect, false); !inboxRect.Empty() {
		if ix := inboxRect.X - r.X; ix > 2 && ix < maxCol {
			maxCol = ix - 1
		}
	}
	leftCol := 1
	if 2 < maxCol {
		leftCol = 2
	}
	if leftCol+2 <= maxCol {
		leftCol += 2
		if icon != 0 && leftCol+2 <= maxCol {
			leftCol += 2
		}
	}
	rightText := paneRightBadgeText(st, pane, word, title, addr, maxCol-leftCol-6, isMobile, now)
	rw := runewidth.StringWidth(rightText)
	titleLimit := maxCol
	if rw > 0 {
		titleLimit = maxCol - rw
	}
	availSeg := titleLimit - leftCol
	if availSeg < 2 {
		return layout.Rect{}, 0
	}
	suffixW := 2 // " ▾"
	if availSeg < suffixW+2 {
		suffixW = 0
	}
	availName := availSeg - suffixW
	if availName <= 0 {
		return layout.Rect{}, 0
	}
	shown := title
	if runewidth.StringWidth(shown) > availName {
		shown = truncateRunewidth(shown, availName)
	}
	shownW := runewidth.StringWidth(shown)
	segW := shownW + suffixW
	startX := (r.W - segW) / 2
	if startX+segW > titleLimit {
		startX = titleLimit - segW
	}
	if startX < leftCol {
		startX = leftCol
	}
	arrowX := r.X + startX + shownW
	if suffixW >= 2 {
		arrowX = r.X + startX + shownW + 1
	}
	return layout.Rect{X: r.X + startX, Y: r.Y, W: segW, H: 1}, arrowX
}

func renderPaneBoxFrame(
	screen tcell.Screen,
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	pr layout.PaneRect,
	pvt *vt.PaneVT,
	geom *ViewGeometry,
	multiPane bool,
	padX int,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	r := pr.Rect
	if r.W < 2 || r.H < 2 {
		return
	}
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	broadcasting := tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1
	paneFocused := pr.IsFocused && st.FocusedDockPane == 0
	paneStatus := ""
	if pane != nil {
		paneStatus, _, _, _ = st.TerminalStatus(pane.TerminalAddr)
	}

	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	borderStyle := tcell.StyleDefault.Background(paneBg).Foreground(borderFg)
	if paneFocused {
		borderStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Focus).Bold(true)
	} else if broadcasting {
		borderStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Yellow)
	} else if pr.IsFocused && multiPane {
		borderStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Overlay1)
	} else if cfg.DimInactivePanes && multiPane && !pr.IsFocused && paneStatus != "blocked" && paneStatus != "error" {
		borderStyle = borderStyle.Dim(true)
	}
	padStyle := tcell.StyleDefault.Background(paneBg)

	// --- Top border: [stat icon][agent icon]  <centered title ▾>  [pane id] [x/y] ---
	var topLB lineBuf
	topLB.reset(r.W, "─", borderStyle)
	topLB.setRune(0, '┌', borderStyle)
	topLB.setRune(r.W-1, '┐', borderStyle)

	if pane != nil && r.W >= 8 {
		leftCol := 2 // leave "╭─" before icons
		maxCol := r.W - 2

		// Reserve clickable [1/N] pane-cycle badge before "─╮".
		if pr.IsFocused && !geom.PaneCycleRect.Empty() && geom.PaneCycleRect.Y == r.Y {
			cycleBadge := paneCycleBadgeText(geom.PaneIndex, geom.PaneCount, r.W-2, geom.IsMobile)
			cycleW := geom.PaneCycleRect.W
			if cycleW > 0 && leftCol+cycleW+2 < maxCol {
				cx := geom.PaneCycleRect.X - r.X
				if cx >= leftCol && cx+cycleW <= r.W-1 {
					drawHotkeyChipInto(&topLB, cx, HotkeyChip{Label: strings.TrimSpace(cycleBadge), HotkeyIdx: -1, Tone: ChipActive}, pal)
					maxCol = cx - 1
				}
			}
		}

		// Reserve clickable [✉ N] queued-message badge right before cycle badge / "─┐".
		if inboxBadge, inboxRect := paneInboxBadgeLayout(st, pane, pr, geom.PaneCycleRect, true); !inboxRect.Empty() {
			ix := inboxRect.X - r.X
			if ix >= leftCol && ix+inboxRect.W <= r.W-1 {
				if ix-1 >= leftCol {
					topLB.setRune(ix-1, ' ', padStyle)
				}
				topLB.drawText(ix, inboxRect.W, inboxBadge, tcell.StyleDefault.Background(paneBg).Foreground(pal.Yellow).Bold(true))
				if ix+inboxRect.W < r.W-1 {
					topLB.setRune(ix+inboxRect.W, ' ', padStyle)
				}
				maxCol = ix - 1
			}
		}

		prog, title, word, addr := buildPaneTitleInfo(st, tab, pane, pr.IsFocused, broadcasting, geom.IsMobile)
		dot, dotColor := StatusDotForWordAt(word, false, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
		if word == "" && pane.PendingResume != nil {
			dot, dotColor = '↻', pal.Yellow
		}

		// Left-aligned: [stat icon][agent icon] for terminals, or [widget icon] for PaneWidget.
		if pane.IsWidget() {
			if leftCol+2 < maxCol {
				topLB.setRune(leftCol, ' ', padStyle)
				leftCol++
				iconCol := pal.Accent
				if paneFocused && pal.Focus != tcell.ColorDefault {
					iconCol = pal.Focus
				}
				topLB.setRune(leftCol, state.WidgetIcon(pane.Widget), tcell.StyleDefault.Background(paneBg).Foreground(iconCol))
				leftCol++
				topLB.setRune(leftCol, ' ', padStyle)
				leftCol++
			}
		} else if leftCol+3 < maxCol {
			topLB.setRune(leftCol, ' ', padStyle)
			leftCol++
			topLB.setRune(leftCol, dot, tcell.StyleDefault.Background(paneBg).Foreground(dotColor))
			leftCol++
			if icon := prog.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 && leftCol+3 < maxCol {
				topLB.setRune(leftCol, ' ', padStyle)
				leftCol++
				iconCol := prog.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				topLB.setRune(leftCol, icon, tcell.StyleDefault.Background(paneBg).Foreground(iconCol))
				leftCol++
			}
			topLB.setRune(leftCol, ' ', padStyle)
			leftCol++
		}

		// Right-aligned: widget/stack action controls (⤢ ⋮ ×) for PaneWidget or stacked tiles, else working timer/model/ID.
		var rightText string
		var widgetBtns string
		var widgetBtnStart int
		isStack := len(pr.StackPanes) > 1
		if pane.IsWidget() || isStack {
			widgetBtns, widgetBtnStart = widgetPaneHeaderButtons(pane, tab, pr, true, geom)
			if widgetBtns != "" {
				rightText = widgetBtns
			}
		} else {
			rightText = paneRightBadgeText(st, pane, word, title, addr, maxCol-leftCol-8, geom.IsMobile, now)
		}
		rw := runewidth.StringWidth(rightText)
		titleLimit := maxCol
		if rw > 0 {
			titleLimit = maxCol - rw - 1
		}

		if isStack {
			// Render clickable mini-tabs for every member sharing this Stack tile.
			drawStackMiniTabs(&topLB, 2, titleLimit, st, tab, pr, geom, paneFocused, broadcasting, paneBg, cfg, pal, now)
		} else {
			// Centered title segment: " <title> ▾ " on focused pane, " <title> " on unfocused panes.
			leftMin := leftCol + 1
			availSeg := titleLimit - leftMin
			if availSeg >= 4 {
				prefixW := 1 // leading space
				suffix := " "
				if pr.IsFocused {
					suffix = " ▾ "
				}
				suffixW := runewidth.StringWidth(suffix)
				if availSeg < prefixW+suffixW+2 {
					suffix = " "
					suffixW = 1
				}
				availName := availSeg - prefixW - suffixW
				if availName > 0 {
					shown := title
					if runewidth.StringWidth(shown) > availName {
						shown = truncateRunewidth(shown, availName)
					}
					shownW := runewidth.StringWidth(shown)
					segW := prefixW + shownW + suffixW

					startX := (r.W - segW) / 2
					if startX+segW > titleLimit {
						startX = titleLimit - segW
					}
					if startX < leftMin {
						startX = leftMin
					}

					col := startX
					topLB.setRune(col, ' ', padStyle)
					col++
					nameStyle := tcell.StyleDefault.Background(paneBg).Foreground(pal.Subtext0)
					if paneFocused && pal.Focus != tcell.ColorDefault {
						nameStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Focus).Bold(true)
					} else if pr.IsFocused {
						nameStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Text).Bold(true)
					}
					topLB.drawText(col, shownW, shown, nameStyle)
					col += shownW
					caretStyle := tcell.StyleDefault.Background(paneBg).Foreground(pal.Overlay1)
					if paneFocused && pal.Focus != tcell.ColorDefault {
						caretStyle = tcell.StyleDefault.Background(paneBg).Foreground(pal.Focus)
					}
					topLB.drawText(col, suffixW, suffix, caretStyle)
				}
			}
		}
		if rw > 0 {
			rCol := maxCol - rw
			if (pane.IsWidget() || isStack) && widgetBtnStart > 0 {
				rCol = widgetBtnStart - r.X
			}
			topLB.drawText(rCol, rw, rightText, tcell.StyleDefault.Background(paneBg).Foreground(pal.Overlay1))
		}
	}
	topLB.flush(screen, r.X, r.Y)

	// --- Side borders + optional 1-col inner horizontal padding ---
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		screen.Put(r.X, y, "│", borderStyle)
		if padX > 0 {
			screen.Put(r.X+1, y, " ", padStyle)
			screen.Put(r.X+r.W-2, y, " ", padStyle)
		}
		screen.Put(r.X+r.W-1, y, "│", borderStyle)
	}

	// --- Bottom border ---
	var botLB lineBuf
	botLB.reset(r.W, "─", borderStyle)
	botLB.setRune(0, '└', borderStyle)
	botLB.setRune(r.W-1, '┘', borderStyle)
	botLB.flush(screen, r.X, r.Y+r.H-1)
	_ = pvt
}

func renderPaneHeader(
	screen tcell.Screen,
	st *state.AppState,
	tab *state.Tab,
	pane *state.Pane,
	pr layout.PaneRect,
	pvt *vt.PaneVT,
	geom *ViewGeometry,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	broadcasting := tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1
	paneFocused := pr.IsFocused && st.FocusedDockPane == 0
	bg := m3SurfaceBg(pal, pal.SurfaceDim, pal.SurfaceLow)
	fg := pal.Subtext0
	if geom.IsMobile {
		// On mobile, keep the pane header on SurfaceLow (ColorDefault on terminal theme) so it
		// always reads clearly distinct from the elevated Surface top app bar.
		bg = m3SurfaceBg(pal, tcell.ColorDefault, pal.SurfaceLow)
		if paneFocused || broadcasting || pr.IsFocused {
			fg = pal.Text
		}
	} else if paneFocused {
		bg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.SurfaceHigh)
		fg = pal.Text
	} else if broadcasting {
		bg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
		fg = pal.Text
	} else if pr.IsFocused {
		bg = m3SurfaceBg(pal, pal.SurfaceDim, pal.Surface)
		fg = pal.Text
	}
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(fg)
	var lb lineBuf
	lb.reset(pr.Rect.W, " ", baseStyle)

	if pane == nil {
		lb.flush(screen, pr.Rect.X, pr.Rect.Y)
		return
	}
	maxCol := pr.Rect.W

	// Reserve clickable [1/N] / [‹ 1/N ›] pane-cycle badge at the right edge when multi-pane is zoomed/auto-zoomed.
	cycleW := 0
	cycleBadge := ""
	if pr.IsFocused && !geom.PaneCycleRect.Empty() && geom.PaneCycleRect.Y == pr.Rect.Y {
		cycleBadge = paneCycleBadgeText(geom.PaneIndex, geom.PaneCount, pr.Rect.W, geom.IsMobile)
		cycleW = geom.PaneCycleRect.W
		if cycleW > 0 && cycleW < maxCol {
			maxCol -= cycleW
		} else {
			cycleW = 0
			cycleBadge = ""
		}
	}

	// Reserve clickable [✉ N] queued-message badge right before cycle badge / right edge.
	inboxBadge, inboxRect := paneInboxBadgeLayout(st, pane, pr, geom.PaneCycleRect, false)
	if !inboxRect.Empty() {
		if ix := inboxRect.X - pr.Rect.X; ix > 2 && ix < maxCol {
			maxCol = ix - 1
		} else {
			inboxBadge = ""
			inboxRect = layout.Rect{}
		}
	}

	// Focus / broadcast bar indicator on the far left.
	if broadcasting {
		barCol := pal.Yellow
		if paneFocused {
			barCol = pal.Focus
		}
		drawActiveBarInto(&lb, 0, barCol)
	} else if paneFocused {
		drawActiveBarInto(&lb, 0, pal.Focus)
	} else if pr.IsFocused {
		drawActiveBarInto(&lb, 0, pal.Overlay1)
	}
	leftCol := 1
	if 2 < maxCol {
		leftCol = 2
	}

	prog, title, word, addr := buildPaneTitleInfo(st, tab, pane, pr.IsFocused, broadcasting, geom.IsMobile)
	dot, dotColor := StatusDotForWordAt(word, false, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if word == "" && pane.PendingResume != nil {
		dot, dotColor = '↻', pal.Yellow
	}

	// Left-aligned: [stat icon][agent icon] for terminals, or [widget icon] for PaneWidget.
	if pane.IsWidget() {
		if leftCol+2 <= maxCol {
			iconCol := pal.Accent
			if paneFocused && pal.Focus != tcell.ColorDefault {
				iconCol = pal.Focus
			}
			lb.setRune(leftCol, state.WidgetIcon(pane.Widget), tcell.StyleDefault.Background(bg).Foreground(iconCol))
			leftCol += 2
		}
	} else if leftCol+2 <= maxCol {
		lb.setRune(leftCol, dot, tcell.StyleDefault.Background(bg).Foreground(dotColor))
		leftCol += 2
		if icon := prog.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 && leftCol+2 <= maxCol {
			iconCol := prog.Color
			if iconCol == tcell.ColorDefault {
				iconCol = pal.Overlay1
			}
			lb.setRune(leftCol, icon, tcell.StyleDefault.Background(bg).Foreground(iconCol))
			leftCol += 2
		}
	}

	// Right-aligned: widget/stack action controls (⤢ ⋮ ×) for PaneWidget or stacked tiles, else working timer/model/ID.
	isStack := len(pr.StackPanes) > 1
	rightText := ""
	if pane.IsWidget() || isStack {
		rightText, _ = widgetPaneHeaderButtons(pane, tab, pr, false, geom)
	} else {
		rightText = paneRightBadgeText(st, pane, word, title, addr, maxCol-leftCol-6, geom.IsMobile, now)
	}
	rw := runewidth.StringWidth(rightText)
	titleLimit := maxCol
	if rw > 0 {
		titleLimit = maxCol - rw
	}

	if isStack {
		drawStackMiniTabs(&lb, 2, titleLimit, st, tab, pr, geom, paneFocused, broadcasting, bg, cfg, pal, now)
	} else {
		// Centered title segment: "<title> ▾" on focused pane, "<title>" on unfocused panes.
		availSeg := titleLimit - leftCol
		if availSeg >= 2 {
			suffix := ""
			if pr.IsFocused {
				suffix = " ▾"
			}
			suffixW := runewidth.StringWidth(suffix)
			if availSeg < suffixW+2 {
				suffix = ""
				suffixW = 0
			}
			availName := availSeg - suffixW
			if availName > 0 {
				shown := title
				if runewidth.StringWidth(shown) > availName {
					shown = truncateRunewidth(shown, availName)
				}
				shownW := runewidth.StringWidth(shown)
				segW := shownW + suffixW

				startX := (pr.Rect.W - segW) / 2
				if startX+segW > titleLimit {
					startX = titleLimit - segW
				}
				if startX < leftCol {
					startX = leftCol
				}

				nameStyle := baseStyle
				if paneFocused && pal.Focus != tcell.ColorDefault {
					nameStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Focus).Bold(true)
				} else if pr.IsFocused {
					nameStyle = nameStyle.Bold(true)
				}
				lb.drawText(startX, shownW, shown, nameStyle)
				if suffixW > 0 {
					caretStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1)
					if paneFocused && pal.Focus != tcell.ColorDefault {
						caretStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Focus)
					}
					lb.drawText(startX+shownW, suffixW, suffix, caretStyle)
				}
			}
		}
	}

	if rw > 0 && maxCol-rw >= leftCol {
		lb.drawText(maxCol-rw, rw, rightText, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	if !inboxRect.Empty() && inboxBadge != "" {
		ix := inboxRect.X - pr.Rect.X
		lb.drawText(ix, inboxRect.W, inboxBadge, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
	}
	if cycleW > 0 && cycleBadge != "" {
		cx := geom.PaneCycleRect.X - pr.Rect.X
		drawHotkeyChipInto(&lb, cx, HotkeyChip{Label: strings.TrimSpace(cycleBadge), HotkeyIdx: -1, Tone: ChipActive}, pal)
	}
	lb.flush(screen, pr.Rect.X, pr.Rect.Y)
	_ = pvt
}

// drawStackMiniTabs draws compact clickable mini-tabs across [startCol, endCol) for a Stack tile
// (showing status dot / widget icon, truncated title, and optional [✉ N] badge per member).
func drawStackMiniTabs(
	lb *lineBuf,
	startCol, endCol int,
	st *state.AppState,
	tab *state.Tab,
	pr layout.PaneRect,
	geom *ViewGeometry,
	paneFocused, broadcasting bool,
	bg tcell.Color,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	n := len(pr.StackPanes)
	if n <= 1 || endCol-startCol < 6 || tab == nil {
		return
	}
	avail := endCol - startCol
	type stackTabSpec struct {
		sid      layout.PaneID
		isAct    bool
		title    string
		qBadge   string
		qW       int
		iconRune rune
		iconCol  tcell.Color
		natW     int
	}
	specs := make([]stackTabSpec, 0, n)
	for i, sid := range pr.StackPanes {
		sp := tab.Panes[sid]
		if sp == nil {
			continue
		}
		isAct := i == pr.StackActive
		_, title, word, addr := buildPaneTitleInfo(st, tab, sp, pr.IsFocused && isAct, broadcasting, geom.IsMobile)
		if title == "" {
			if sp.IsWidget() {
				title = state.WidgetTitle(sp.Widget)
			} else if addr != "" {
				title = addr
			} else {
				title = fmt.Sprintf("p%d", sid)
			}
		}
		qBadge := ""
		if !sp.IsWidget() && addr != "" {
			if qn := st.TerminalQueuedCount(addr); qn > 0 {
				qBadge = fmt.Sprintf(" [✉ %d]", qn)
			}
		}
		iconRune := rune(0)
		iconCol := pal.Overlay1
		if sp.IsWidget() {
			iconRune = state.WidgetIcon(sp.Widget)
			iconCol = pal.Accent
		} else {
			iconRune, iconCol = StatusDotForWordAt(word, false, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
			if word == "" && sp.PendingResume != nil {
				iconRune, iconCol = '↻', pal.Yellow
			}
		}
		qW := runewidth.StringWidth(qBadge)
		specs = append(specs, stackTabSpec{
			sid:      sid,
			isAct:    isAct,
			title:    title,
			qBadge:   qBadge,
			qW:       qW,
			iconRune: iconRune,
			iconCol:  iconCol,
			natW:     4 + runewidth.StringWidth(title) + qW,
		})
	}
	if len(specs) == 0 {
		return
	}
	// Allocate natural width to each tab when everything fits; otherwise shrink the widest tabs first
	// so short tabs (e.g. "Files") never starve long tabs (e.g. "Shell · agent-two [✉ 2]").
	budgets := make([]int, len(specs))
	total := len(specs) - 1 // 1-col separator between tabs
	for i, sp := range specs {
		budgets[i] = sp.natW
		total += sp.natW
	}
	for total > avail {
		maxIdx := -1
		maxB := 3
		for i, b := range budgets {
			if b > maxB {
				maxB = b
				maxIdx = i
			}
		}
		if maxIdx < 0 {
			break
		}
		budgets[maxIdx]--
		total--
	}
	col := startCol
	for i, sp := range specs {
		if i > 0 {
			if col+1 >= endCol {
				break
			}
			lb.setRune(col, ' ', tcell.StyleDefault.Background(bg))
			col++
		}
		sid := sp.sid
		isAct := sp.isAct
		title := sp.title
		qBadge := sp.qBadge
		qW := sp.qW
		iconRune := sp.iconRune
		iconCol := sp.iconCol
		perTabMax := budgets[i]

		// Tab format: " <icon> <title>[✉ N] "
		fixedW := 4 + qW // lead ' ' + icon + ' ' + trail ' '
		maxTitleW := perTabMax - fixedW
		if rem := endCol - col - fixedW; rem < maxTitleW {
			maxTitleW = rem
		}
		if maxTitleW < 1 {
			// Very narrow: drop queued badge so tab title/icon stays clickable.
			qBadge = ""
			qW = 0
			fixedW = 4
			maxTitleW = minInt(perTabMax-fixedW, endCol-col-fixedW)
		}
		if maxTitleW < 1 && endCol-col >= 3 {
			// Ultra narrow: icon-only pill.
			maxTitleW = 0
		}
		if col+3 > endCol {
			break
		}
		shownTitle := ""
		if maxTitleW > 0 {
			shownTitle = truncateRunewidth(title, maxTitleW)
		}
		tabText := fmt.Sprintf(" %c %s%s ", iconRune, shownTitle, qBadge)
		if shownTitle == "" && qBadge == "" {
			tabText = fmt.Sprintf(" %c ", iconRune)
		}
		tw := runewidth.StringWidth(tabText)
		if col+tw > endCol {
			break
		}

		tabBg := bg
		tabFg := pal.Overlay1
		bold := false
		if isAct {
			if paneFocused && pal.Focus != tcell.ColorDefault {
				tabBg = pal.Focus
				tabFg = pal.FocusFg
				iconCol = pal.FocusFg
			} else if pr.IsFocused {
				tabBg = m3SurfaceBg(pal, pal.Surface1, pal.SurfaceHigh)
				tabFg = pal.Text
			} else {
				tabBg = m3SurfaceBg(pal, pal.Surface0, pal.Surface)
				tabFg = pal.Text
			}
			bold = true
		}
		style := tcell.StyleDefault.Background(tabBg).Foreground(tabFg)
		if bold {
			style = style.Bold(true)
		}
		lb.setRune(col, ' ', style)
		lb.setRune(col+1, iconRune, tcell.StyleDefault.Background(tabBg).Foreground(iconCol))
		if shownTitle != "" || qBadge != "" {
			lb.setRune(col+2, ' ', style)
			tx := col + 3
			sw := runewidth.StringWidth(shownTitle)
			if sw > 0 {
				lb.drawText(tx, sw, shownTitle, style)
				tx += sw
			}
			if qW > 0 {
				qFg := pal.Yellow
				if isAct && paneFocused && pal.Focus != tcell.ColorDefault {
					qFg = pal.FocusFg
				}
				lb.drawText(tx, qW, qBadge, tcell.StyleDefault.Background(tabBg).Foreground(qFg).Bold(true))
				tx += qW
			}
			lb.setRune(tx, ' ', style)
		} else {
			lb.setRune(col+2, ' ', style)
		}
		geom.StackTabHits = append(geom.StackTabHits, PaneStackTabHit{
			PaneID: sid,
			Rect:   layout.Rect{X: pr.Rect.X + col, Y: pr.Rect.Y, W: tw, H: 1},
		})
		col += tw
	}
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

func drawSplitBorders(screen tcell.Screen, borders []layout.SplitBorder, pal config.Palette, boxedPanes bool) {
	if len(borders) == 0 {
		return
	}
	paneBg := pal.SurfaceLowest
	if pal.Name == "terminal" {
		paneBg = tcell.ColorDefault
	}
	if boxedPanes {
		// Boxed top/bottom splits stack flush (hGap=0) so SplitHorizontal borders lie on the
		// top pane's own ╰───╯ row and must not be erased; clear only the 1-col SplitVertical gutter.
		gapStyle := tcell.StyleDefault.Background(paneBg)
		for _, b := range borders {
			if b.Dir == layout.SplitVertical {
				for y := b.Area.Y; y < b.Area.Y+b.Area.H; y++ {
					screen.Put(b.Pos, y, " ", gapStyle)
				}
			}
		}
		return
	}
	borderFg := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	style := tcell.StyleDefault.Background(paneBg).Foreground(borderFg)
	// Fast zero-allocation path for a single divider (no junctions possible).
	if len(borders) == 1 {
		b := borders[0]
		if b.Dir == layout.SplitVertical {
			for y := b.Area.Y; y < b.Area.Y+b.Area.H; y++ {
				screen.Put(b.Pos, y, "│", style)
			}
		} else {
			for x := b.Area.X; x < b.Area.X+b.Area.W; x++ {
				screen.Put(x, b.Pos, "─", style)
			}
		}
		return
	}

	// Compute bounding box so junctions use a flat []uint8 grid instead of a per-frame map.
	minX, minY := 1<<30, 1<<30
	maxX, maxY := -1, -1
	for _, b := range borders {
		if b.Dir == layout.SplitVertical {
			if b.Area.H <= 0 {
				continue
			}
			if b.Pos < minX {
				minX = b.Pos
			}
			if b.Pos > maxX {
				maxX = b.Pos
			}
			if b.Area.Y < minY {
				minY = b.Area.Y
			}
			if endY := b.Area.Y + b.Area.H - 1; endY > maxY {
				maxY = endY
			}
		} else {
			if b.Area.W <= 0 {
				continue
			}
			if b.Area.X < minX {
				minX = b.Area.X
			}
			if endX := b.Area.X + b.Area.W - 1; endX > maxX {
				maxX = endX
			}
			if b.Pos < minY {
				minY = b.Pos
			}
			if b.Pos > maxY {
				maxY = b.Pos
			}
		}
	}
	if maxX < minX || maxY < minY {
		return
	}
	w := maxX - minX + 1
	h := maxY - minY + 1
	// Track cell bitmask: 1=vertical, 2=horizontal for crisp junctions.
	if w*h <= 65536 {
		grid := make([]uint8, w*h)
		for _, b := range borders {
			if b.Dir == layout.SplitVertical {
				col := b.Pos - minX
				for y := b.Area.Y; y < b.Area.Y+b.Area.H; y++ {
					grid[(y-minY)*w+col] |= 1
				}
			} else {
				rowOff := (b.Pos - minY) * w
				for x := b.Area.X; x < b.Area.X+b.Area.W; x++ {
					grid[rowOff+(x-minX)] |= 2
				}
			}
		}
		for dy := 0; dy < h; dy++ {
			rowOff := dy * w
			for dx := 0; dx < w; dx++ {
				m := grid[rowOff+dx]
				if m == 0 {
					continue
				}
				ch := "│"
				if m == 3 {
					ch = "┼"
				} else if m == 2 {
					ch = "─"
				}
				screen.Put(minX+dx, minY+dy, ch, style)
			}
		}
		return
	}

	type pt struct{ x, y int }
	mask := make(map[pt]uint8)
	for _, b := range borders {
		if b.Dir == layout.SplitVertical {
			for y := b.Area.Y; y < b.Area.Y+b.Area.H; y++ {
				mask[pt{b.Pos, y}] |= 1
			}
		} else {
			for x := b.Area.X; x < b.Area.X+b.Area.W; x++ {
				mask[pt{x, b.Pos}] |= 2
			}
		}
	}
	for p, m := range mask {
		ch := "│"
		if m == 3 {
			ch = "┼"
		} else if m == 2 {
			ch = "─"
		}
		screen.Put(p.x, p.y, ch, style)
	}
}

func searchMatchAtCol(matches []vt.SearchMatch, col int) (vt.SearchMatch, bool) {
	for _, m := range matches {
		if col >= m.StartCol && col <= m.EndCol {
			return m, true
		}
	}
	return vt.SearchMatch{}, false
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

// Vertically centered 2x2 Braille spinner (uses only middle rows 2 & 3: dots 2, 3, 5, 6)
// so it aligns dead-center with status dots (●/◦), agent icons (✦/❯), and lowercase text
// instead of floating high like classic 6-dot Braille (⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏).
var brailleSpinnerFrames = [...]rune{'⠖', '⠒', '⠲', '⠰', '⠴', '⠤', '⠦', '⠆'}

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
