package ui

import (
	"fmt"
	"io"
	"math"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// HitRow maps a rendered list/card row to its index, optional identity address, and screen rect.
type HitRow struct {
	Index int
	Addr  string
	Rect  layout.Rect
}

// WidgetToggleHit records a clickable persistent chrome toggle chip for a core widget.
type WidgetToggleHit struct {
	Kind state.WidgetKind
	Rect layout.Rect
}

// PaneStackTabHit records a clickable mini-tab on a stacked PaneRect header.
type PaneStackTabHit struct {
	PaneID layout.PaneID
	Rect   layout.Rect
}

// TabHit maps a tab pill in the tab bar to its tab index and screen rect.
type TabHit struct {
	TabIdx int
	Rect   layout.Rect
}

// PaneHeaderHit maps a clickable focused pane title / ▾ arrow to its pane ID and screen rect.
type PaneHeaderHit struct {
	PaneID layout.PaneID
	Rect   layout.Rect
	ArrowX int // screen X of the '▾' dropdown glyph for popover anchoring
}

// PaneInboxHit maps a clickable [✉ N] queued-message badge in a pane header to its terminal and rect.
type PaneInboxHit struct {
	PaneID       layout.PaneID
	TerminalAddr string
	Rect         layout.Rect
}

// ModalButtonHit maps an interactive button or chip inside a modal to its ID and screen rect.
type ModalButtonHit struct {
	ID   string
	Rect layout.Rect
}

// ModalGeometry holds the bounding box and hit-test targets for the active rendered modal.
type ModalGeometry struct {
	Box            layout.Rect
	Rows           []HitRow
	Buttons        []ModalButtonHit
	ListH          int // total visible list row slots (including non-selectable headers, e.g. ModalHelp)
	DesktopCtrl    bool
	BoardShownAddr [4]string // highlighted TerminalAddr drawn per column in ModalBoard
}

// PanelDockEdge indicates which outer edge a docked panel sits on.
type PanelDockEdge int

const (
	DockNone PanelDockEdge = iota
	DockLeft
	DockRight
	DockTop
	DockBottom
)

// ViewGeometry holds every computed region and hit-test target for a frame.
// Computed purely from (width, height, state) with zero side effects.
type ViewGeometry struct {
	Full                   layout.Rect
	IsMobile               bool
	PanelVertical          bool
	PanelSwapped           bool
	MobileInboxOpen        bool
	SidebarDock            PanelDockEdge
	SidebarRect            layout.Rect
	SidebarWSBoxRect       layout.Rect // full 4-sided box for SPACES in split mode (empty when not split-boxed)
	SidebarAgentBoxRect    layout.Rect // full 4-sided box for HERD in split mode (empty when not split-boxed)
	SidebarWSRect          layout.Rect
	SidebarDividerRect     layout.Rect
	SidebarDividerVertical bool
	SidebarAgentRect       layout.Rect
	SidebarAgentHeaderRect layout.Rect
	SidebarResizeX         int
	SidebarResizeMinY      int
	SidebarResizeY         int
	SidebarCloseRect       layout.Rect
	SidebarModeRect        layout.Rect
	SidebarZoomRect        layout.Rect
	SidebarMenuRect        layout.Rect
	SidebarTabSpacesRect   layout.Rect
	SidebarTabHerdRect     layout.Rect
	NewWSRect              layout.Rect
	PanelZoom              string // "", "sidebar", or "drawer" when desktop panel group zoom is active

	MainRect            layout.Rect
	TabBarRect          layout.Rect
	TerminalArea        layout.Rect
	NavRailRect         layout.Rect
	NavRailButtons      []ModalButtonHit
	CodeRailRect        layout.Rect
	CodeRailButtons     []ModalButtonHit
	MobileActionBarRect layout.Rect
	MobileActionButtons []ModalButtonHit
	MobileNavRect       layout.Rect
	MobileNavButtons    []ModalButtonHit
	StatusBarRect       layout.Rect

	Panes          []layout.PaneRect
	PaneHeaderHits []PaneHeaderHit
	PaneActionHits []PaneActionHit
	StackTabHits   []PaneStackTabHit
	PaneInboxHits  []PaneInboxHit
	WidgetPanes    map[layout.PaneID]*WidgetPaneGeometry
	SplitBorders   []layout.SplitBorder
	PaneIndex      int
	PaneCount      int
	PaneCycleRect  layout.Rect

	WorkspaceRows           []HitRow
	SidebarSpaceRows        []state.SidebarSpaceRow
	SidebarSpaceVisibleRows []HitRow
	WorkspaceToggleRects    []HitRow
	WorkspaceMenuRects      []HitRow
	SidebarWSHasAbove       bool
	SidebarWSHasBelow       bool
	AgentEntries            []state.AgentEntry
	HerdTotalCount          int
	AgentRows               []HitRow
	SidebarLowerRows        []state.SidebarRow
	SidebarVisibleRows      []HitRow
	SidebarAgentPinRects    []HitRow
	SidebarAgentInboxRects  []HitRow
	SidebarAgentMenuRects   []HitRow
	SidebarAgentHasAbove    bool
	SidebarAgentHasBelow    bool
	SidebarGroupRect        layout.Rect
	SidebarSortRect         layout.Rect
	SidebarFilterRect       layout.Rect
	StatusModeRect          layout.Rect
	StatusShipRect          layout.Rect
	StatusKeysRect          layout.Rect
	StatusWidgetHits        []WidgetToggleHit
	StatusInboxRect         layout.Rect
	StatusNotifRect         layout.Rect
	StatusUpdateRect        layout.Rect
	InboxButtonRect         layout.Rect
	TabMachineRect          layout.Rect
	TabMachineLabel         string
	TabMachineRemote        bool
	TabMachineState         string
	TabMachineSepX          int // -1 when no machine pill separator is rendered
	TabHits                 []TabHit
	TabLeftDrawerRect       layout.Rect
	TabPrevRect             layout.Rect
	TabNextRect             layout.Rect
	TabRightDrawerRect      layout.Rect
	TabScrollLeftRect       layout.Rect
	TabScrollRightRect      layout.Rect
	TabHasLeft              bool
	TabHasRight             bool
	NewTabRect              layout.Rect
	TabZoomRect             layout.Rect
	TabMenuRect             layout.Rect
	DrawerButtonRect        layout.Rect
	DrawerOpen              bool
	DrawerDock              PanelDockEdge
	DrawerRect              layout.Rect
	Drawer                  DrawerGeometry
	ToastRect               layout.Rect
	DiagnosticRect          layout.Rect
	Modal                   ModalGeometry
}

// IsMobileViewport reports whether the viewport should use compact/mobile layout.
// mode may be "auto" (default), "mobile", or "desktop".
// Portrait monitors with cols >= 80 stay in desktop mode and auto-rotate panels Top/Bottom.
func IsMobileViewport(w, h int, mode string) bool {
	switch mode {
	case "mobile":
		return true
	case "desktop":
		return false
	default:
		if w <= 0 {
			return false
		}
		return w < 80
	}
}

// IsVerticalPanelOrientation reports whether desktop panel groups should dock Top/Bottom
// instead of Left/Right. orientation may be "auto" (default), "horizontal", or "vertical".
func IsVerticalPanelOrientation(w, h int, orientation string) bool {
	switch orientation {
	case "vertical":
		return h >= 16
	case "horizontal":
		return false
	default:
		return w >= 80 && h > w && h >= 20
	}
}

// EffectiveSidebarPanelMode returns "tabbed" or "split" for the current viewport.
// Defaults to M3 "tabbed" (Connected Button Group: Spaces | Herd) unless explicitly set to "split".
func EffectiveSidebarPanelMode(st *state.AppState, isMobile bool) string {
	if isMobile {
		if st != nil && (st.MobileSidebarPanelMode == "split" || st.MobileSidebarPanelMode == "tabbed") {
			return st.MobileSidebarPanelMode
		}
		return "tabbed"
	}
	if st != nil && st.SidebarPanelMode == "split" {
		return "split"
	}
	return "tabbed"
}

// EffectiveDrawerPanelMode returns "tabbed" or "split" for the Files/Changes supporting pane.
// Defaults to M3 "tabbed" (Connected Button Group: Files | Changes) unless explicitly set to "split".
func EffectiveDrawerPanelMode(st *state.AppState, isMobile bool) string {
	if isMobile {
		if st != nil && (st.MobileDrawerPanelMode == "split" || st.MobileDrawerPanelMode == "tabbed") {
			return st.MobileDrawerPanelMode
		}
		return "tabbed"
	}
	if st != nil && st.Drawer.PanelMode == "split" {
		return "split"
	}
	return "tabbed"
}

// EffectiveListRowStep returns touch-friendly 2-row pitch (for M3 2-line list tiles) on mobile,
// or cfg.ListRowStep() on desktop.
func EffectiveListRowStep(cfg config.Config, isMobile bool) int {
	if isMobile {
		return 2
	}
	return cfg.ListRowStep()
}

// ComputeGeometry calculates all screen regions and pane/hit rectangles for the frame.
func ComputeGeometry(w, h int, st *state.AppState) ViewGeometry {
	return ComputeGeometryWithConfig(w, h, st, config.Default())
}

// ComputeGeometryWithConfig calculates all screen regions using cfg's icon/status/layout settings.
func ComputeGeometryWithConfig(w, h int, st *state.AppState, cfg config.Config) ViewGeometry {
	return ComputeGeometryWithConfigAt(w, h, st, cfg, time.Now())
}

// ComputeGeometryWithConfigAt calculates all screen regions using cfg and now for live tab timers.
func ComputeGeometryWithConfigAt(w, h int, st *state.AppState, cfg config.Config, now time.Time) ViewGeometry {
	g := ViewGeometry{
		Full:           layout.Rect{X: 0, Y: 0, W: w, H: h},
		SidebarResizeX: -1,
		SidebarResizeY: -1,
	}
	if w <= 0 || h <= 0 || st == nil {
		return g
	}

	layoutMode := cfg.LayoutMode
	if st.LayoutMode != "" {
		layoutMode = st.LayoutMode
	}
	g.IsMobile = IsMobileViewport(w, h, layoutMode)

	orientation := cfg.PanelOrientation
	if st.PanelOrientation != "" {
		orientation = st.PanelOrientation
	}
	g.PanelSwapped = st.PanelSwapped

	bodyH := h
	if g.IsMobile && st.StatusBarVisible && h >= 8 {
		// Mobile M3 Bottom Navigation Bar: 3 rows (1 top pad + 1 centered label row + 1 bottom pad)
		// when height allows, falling back to 1 centered row on compact screens.
		if bodyH >= 16 {
			bodyH -= 3
			g.MobileNavRect = layout.Rect{X: 0, Y: bodyH, W: w, H: 3}
		} else {
			bodyH--
			g.MobileNavRect = layout.Rect{X: 0, Y: bodyH, W: w, H: 1}
		}
		// Reserve 1-row docked contextual toolbar ONLY for universal action modes (Code detail, Copy, Resize).
		needCtxBar := st.Mode == state.ModeCopy || st.Mode == state.ModeResize || (!st.MobileInboxOpen && st.Drawer.Open && st.Drawer.ShowDetail)
		if needCtxBar && bodyH >= 8 {
			bodyH--
			g.MobileActionBarRect = layout.Rect{X: 0, Y: bodyH, W: w, H: 1}
		}
	} else if st.StatusBarVisible && h >= 2 {
		bodyH = h - 1
		g.StatusBarRect = layout.Rect{X: 0, Y: h - 1, W: w, H: 1}
	}

	if !g.IsMobile {
		g.PanelVertical = IsVerticalPanelOrientation(w, bodyH, orientation)
	}

	// Desktop full-width panel group zoom ("sidebar" for SPACES/HERD or "drawer" for FILES/CHANGES).
	// Leaves MainRect, TabBarRect, and TerminalArea empty so terminal panes and the other panel hide cleanly,
	// while exposing the zoomed dock widget as the sole PaneRect in g.Panes.
	panelZoom := st.EffectivePanelZoom()
	if !g.IsMobile && ((panelZoom == "sidebar" && st.SidebarVisible) || (panelZoom == "drawer" && st.Drawer.Open)) {
		g.PanelZoom = panelZoom
		topPad := 0
		if !g.PanelVertical && bodyH >= 8 {
			topPad = 1
		}
		fullArea := layout.Rect{X: 0, Y: topPad, W: w, H: bodyH - topPad}
		if g.PanelZoom == "sidebar" {
			dock := DockLeft
			if g.PanelVertical {
				if g.PanelSwapped {
					dock = DockBottom
				} else {
					dock = DockTop
				}
			} else if g.PanelSwapped {
				dock = DockRight
			}
			g.computeSidebarLayout(st, cfg, fullArea, dock)
			g.SidebarResizeX = -1
			g.SidebarResizeY = -1
		} else {
			dock := DockRight
			if g.PanelVertical {
				if g.PanelSwapped {
					dock = DockTop
				} else {
					dock = DockBottom
				}
			} else if g.PanelSwapped {
				dock = DockLeft
			}
			g.DrawerOpen = true
			g.DrawerDock = dock
			g.DrawerRect = fullArea
		}
		g.Panes = []layout.PaneRect{{
			ID:        st.ZoomedPaneID,
			Rect:      fullArea,
			Inner:     fullArea,
			IsFocused: true,
		}}
		return g
	}

	mainX, mainY, mainW, mainH := 0, 0, w, bodyH

	if !g.IsMobile {
		if g.PanelVertical {
			// Vertical-monitor layout: SPACES/HERD and FILES/CHANGES dock Top/Bottom
			// so the center terminal keeps full width.
			wantSidebar := st.SidebarVisible && bodyH >= 14
			wantDrawer := st.Drawer.Open && bodyH >= 14

			sh := 0
			if wantSidebar {
				sh = st.SidebarHeight
				if sh < 6 {
					sh = 10
				}
				maxSH := bodyH / 3
				if maxSH < 6 {
					maxSH = 6
				}
				if sh > maxSH {
					sh = maxSH
				}
			}
			dh := 0
			if wantDrawer {
				dh = st.Drawer.Height
				if dh < 6 {
					dh = 14
				}
				maxDH := bodyH / 2
				if wantSidebar {
					maxDH = bodyH - sh - 6
				}
				if maxDH < 6 {
					dh = 0
					wantDrawer = false
				} else if dh > maxDH {
					dh = maxDH
				}
			}
			// Keep at least 6 rows for TabBar + Terminal.
			if sh+dh > bodyH-6 {
				if wantDrawer {
					dh = maxInt(6, bodyH-6-sh)
				}
				if sh+dh > bodyH-6 {
					sh = maxInt(6, bodyH-6-dh)
				}
			}

			if !g.PanelSwapped {
				// Top = SPACES/HERD, Middle = Terminal, Bottom = FILES/CHANGES
				if wantSidebar && sh > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: 0, W: w, H: sh}, DockTop)
					mainY = sh
					mainH -= sh
				}
				if wantDrawer && dh > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockBottom
					g.DrawerRect = layout.Rect{X: 0, Y: bodyH - dh, W: w, H: dh}
					mainH -= dh
				}
			} else {
				// Swapped: Top = FILES/CHANGES, Middle = Terminal, Bottom = SPACES/HERD
				if wantDrawer && dh > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockTop
					g.DrawerRect = layout.Rect{X: 0, Y: 0, W: w, H: dh}
					mainY = dh
					mainH -= dh
				}
				if wantSidebar && sh > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: bodyH - sh, W: w, H: sh}, DockBottom)
					mainH -= sh
				}
			}
		} else {
			// Horizontal layout: expanded SPACES/HERD left and FILES/CHANGES right.
			// When collapsed, omit periodic side rails completely so the center Ship pane
			// gets 100% horizontal space and re-expands from the Ship TabBar outer edges.
			wantSidebar := st.SidebarVisible && w >= 36
			wantDrawer := st.Drawer.Open && w >= 54

			sw := 0
			if wantSidebar {
				sw = st.SidebarWidth
				if sw < 14 {
					sw = 14
				}
				if sw > w/2 {
					sw = w / 2
				}
			}
			dw := 0
			if wantDrawer {
				dw = st.Drawer.Width
				if dw < 28 {
					dw = 44
				}
				availForDrawer := w - sw - 24
				if availForDrawer < 24 {
					// Keep drawer as overlay inside MainRect when space is extremely tight.
					dw = 0
				} else if dw > availForDrawer {
					dw = availForDrawer
				}
			}

			// Reserve a clean 1-row top breathing strip on horizontal desktop so unboxed
			// Row-1 tabs and boxes never look clipped against the top terminal window edge.
			topPad := 0
			if bodyH >= 8 {
				topPad = 1
			}
			mainY = topPad
			mainH = bodyH - topPad

			if !g.PanelSwapped {
				// Left = SPACES/HERD, Center = TabBar + Terminal, Right = FILES/CHANGES
				if wantSidebar && sw > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: topPad, W: sw, H: bodyH - topPad}, DockLeft)
					mainX = sw
					mainW -= sw
				}
				if wantDrawer && dw > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockRight
					g.DrawerRect = layout.Rect{X: w - dw, Y: topPad, W: dw, H: bodyH - topPad}
					mainW -= dw
				}
			} else {
				// Swapped: Left = FILES/CHANGES, Center = TabBar + Terminal, Right = SPACES/HERD
				if wantDrawer && dw > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockLeft
					g.DrawerRect = layout.Rect{X: 0, Y: topPad, W: dw, H: bodyH - topPad}
					mainX = dw
					mainW -= dw
				}
				if wantSidebar && sw > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: w - sw, Y: topPad, W: sw, H: bodyH - topPad}, DockRight)
					mainW -= sw
				}
			}
		}
	}

	g.MainRect = layout.Rect{X: mainX, Y: mainY, W: mainW, H: mainH}
	termY := mainY
	termH := mainH
	if st.TabBarVisible && mainH >= 3 {
		g.TabBarRect = layout.Rect{X: mainX, Y: mainY, W: mainW, H: 1}
		termY = mainY + 1
		termH = mainH - 1
	}
	g.TerminalArea = layout.Rect{X: mainX, Y: termY, W: mainW, H: termH}
	if !g.TabBarRect.Empty() {
		g.computeTabBarHitsAt(st, cfg, now)
	}

	if g.IsMobile && st.MobileInboxOpen && !g.TerminalArea.Empty() {
		g.MobileInboxOpen = true
		g.computeSidebarLayout(st, cfg, g.TerminalArea, DockNone)
	}

	// Mobile full-screen overlay or tight-desktop overlay fallback for FILES/CHANGES panel.
	if st.Drawer.Open && !g.DrawerOpen && !g.MobileInboxOpen && !g.TerminalArea.Empty() {
		g.DrawerOpen = true
		g.DrawerDock = DockNone
		g.DrawerRect = g.TerminalArea
	}

	if tab := st.CurrentTab(); tab != nil && tab.Layout != nil {
		ids := tab.Layout.PaneIDs()
		g.PaneCount = len(ids)
		for i, id := range ids {
			if id == tab.Layout.Focus {
				g.PaneIndex = i + 1
				break
			}
		}
		if g.PaneIndex == 0 && g.PaneCount > 0 {
			g.PaneIndex = 1
		}
		effectiveZoom := tab.Zoomed || (g.IsMobile && g.PaneCount > 1)
		// Desktop panes draw 4-sided rounded borders; mobile shows one auto-zoomed pane at a time
		// so pane borders are omitted to give the terminal full edge-to-edge screen space.
		hGap := 1
		rawPanes := tab.Layout.ComputePanesWithGap(g.TerminalArea, effectiveZoom, 1, 0)
		allBoxed := len(rawPanes) > 0 && !g.IsMobile
		if allBoxed {
			for _, rp := range rawPanes {
				if b, _ := paneBoxInsets(rp.Rect); !b {
					allBoxed = false
					break
				}
			}
		}
		if allBoxed {
			hGap = 0
		} else {
			rawPanes = tab.Layout.ComputePanesWithGap(g.TerminalArea, effectiveZoom, 1, 1)
		}
		for i := range rawPanes {
			r := rawPanes[i].Rect
			boxed, padX := false, 0
			if !g.IsMobile {
				boxed, padX = paneBoxInsets(r)
			}
			if boxed {
				rawPanes[i].Inner = r.Inset(layout.EdgesVH(1, 1+padX))
				hitEndX := r.X + r.W - 1
				if rawPanes[i].IsFocused && g.PaneCount > 1 && (g.IsMobile || tab.Zoomed) {
					badge := paneCycleBadgeText(g.PaneIndex, g.PaneCount, r.W-2, g.IsMobile)
					bw := runewidth.StringWidth(badge)
					if bw > 0 && bw < r.W-6 {
						g.PaneCycleRect = layout.Rect{
							X: r.X + r.W - 2 - bw,
							Y: r.Y,
							W: bw,
							H: 1,
						}
						hitEndX = g.PaneCycleRect.X
					}
				}
				if pane := tab.Panes[rawPanes[i].ID]; pane != nil {
					if _, inboxRect := paneInboxBadgeLayout(st, pane, rawPanes[i], g.PaneCycleRect, true); !inboxRect.Empty() {
						g.PaneInboxHits = append(g.PaneInboxHits, PaneInboxHit{
							PaneID:       rawPanes[i].ID,
							TerminalAddr: pane.TerminalAddr,
							Rect:         inboxRect,
						})
						if inboxRect.X < hitEndX {
							hitEndX = inboxRect.X
						}
					}
				}
				if rawPanes[i].IsFocused && r.W >= 8 && hitEndX > r.X+1 {
					hitRect, arrowX := focusedPaneTitleHit(st, tab, tab.Panes[rawPanes[i].ID], rawPanes[i], g.PaneCycleRect, true, g.IsMobile, cfg, now)
					if !hitRect.Empty() {
						g.PaneHeaderHits = append(g.PaneHeaderHits, PaneHeaderHit{
							PaneID: rawPanes[i].ID,
							Rect:   hitRect,
							ArrowX: arrowX,
						})
					}
				}
			} else {
				// Always show the 1-row pane header bar when height permits so pane status
				// and the clickable pane menu are visible even in single-pane tabs.
				showHeader := r.H >= 3
				if showHeader {
					rawPanes[i].Inner = r.Inset(layout.Edges{Top: 1})
					hitEndX := r.X + r.W
					if rawPanes[i].IsFocused && g.PaneCount > 1 && (g.IsMobile || tab.Zoomed) {
						badge := paneCycleBadgeText(g.PaneIndex, g.PaneCount, r.W, g.IsMobile)
						bw := runewidth.StringWidth(badge)
						if bw > 0 && bw < r.W-4 {
							g.PaneCycleRect = layout.Rect{
								X: r.X + r.W - bw,
								Y: r.Y,
								W: bw,
								H: 1,
							}
							hitEndX = g.PaneCycleRect.X
						}
					}
					if pane := tab.Panes[rawPanes[i].ID]; pane != nil {
						if _, inboxRect := paneInboxBadgeLayout(st, pane, rawPanes[i], g.PaneCycleRect, false); !inboxRect.Empty() {
							g.PaneInboxHits = append(g.PaneInboxHits, PaneInboxHit{
								PaneID:       rawPanes[i].ID,
								TerminalAddr: pane.TerminalAddr,
								Rect:         inboxRect,
							})
							if inboxRect.X < hitEndX {
								hitEndX = inboxRect.X
							}
						}
					}
					if rawPanes[i].IsFocused && hitEndX > r.X {
						hitRect, arrowX := focusedPaneTitleHit(st, tab, tab.Panes[rawPanes[i].ID], rawPanes[i], g.PaneCycleRect, false, g.IsMobile, cfg, now)
						if g.IsMobile {
							// Full header bar (left of cycle badge) stays tappable on mobile.
							hitRect = layout.Rect{X: r.X, Y: r.Y, W: hitEndX - r.X, H: 1}
						}
						if !hitRect.Empty() {
							g.PaneHeaderHits = append(g.PaneHeaderHits, PaneHeaderHit{
								PaneID: rawPanes[i].ID,
								Rect:   hitRect,
								ArrowX: arrowX,
							})
						}
					}
				} else {
					rawPanes[i].Inner = r
				}
			}
		}
		g.Panes = rawPanes
		g.SplitBorders = tab.Layout.SplitsWithGap(g.TerminalArea, effectiveZoom, 1, hGap)
	}

	// Unified root spatial grid: append outer pinned dock widgets and their split borders
	// into the single flat g.Panes + g.SplitBorders slices (desktop only, honored under ZenMode).
	if !g.IsMobile {
		fullBody := layout.Rect{X: 0, Y: 0, W: w, H: bodyH}
		if !g.SidebarRect.Empty() {
			sbMode := EffectiveSidebarPanelMode(st, false)
			if sbMode == "split" && !g.SidebarWSRect.Empty() && !g.SidebarAgentRect.Empty() {
				wsBox := g.SidebarWSBoxRect
				if wsBox.Empty() {
					wsBox = g.SidebarWSRect
				}
				agBox := g.SidebarAgentBoxRect
				if agBox.Empty() {
					agBox = g.SidebarAgentRect
				}
				g.Panes = append(g.Panes,
					layout.PaneRect{ID: state.DockSpacesPaneID, Rect: wsBox, Inner: g.SidebarWSRect, IsFocused: st.FocusedDockPane == state.DockSpacesPaneID},
					layout.PaneRect{ID: state.DockHerdPaneID, Rect: agBox, Inner: g.SidebarAgentRect, IsFocused: st.FocusedDockPane == state.DockHerdPaneID},
				)
				if !g.SidebarDividerRect.Empty() {
					divDir := layout.SplitHorizontal
					divPos := g.SidebarDividerRect.Y
					if g.SidebarDividerVertical {
						divDir = layout.SplitVertical
						divPos = g.SidebarDividerRect.X
					}
					g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{
						Pos:    divPos,
						Dir:    divDir,
						Ratio:  st.SidebarSplitRatio,
						Area:   g.SidebarRect,
						Source: "dock:sidebar-split",
					})
				}
			} else {
				dockID := state.DockSpacesPaneID
				if st.SidebarActiveTab == 1 {
					dockID = state.DockHerdPaneID
				}
				g.Panes = append(g.Panes, layout.PaneRect{
					ID:        dockID,
					Rect:      g.SidebarRect,
					Inner:     g.SidebarRect,
					IsFocused: st.FocusedDockPane == state.DockSpacesPaneID || st.FocusedDockPane == state.DockHerdPaneID,
				})
			}
			if g.SidebarResizeX >= 0 {
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{
					Pos:    g.SidebarResizeX,
					Dir:    layout.SplitVertical,
					Area:   fullBody,
					Source: "dock:sidebar",
				})
			} else if g.SidebarResizeY >= 0 {
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{
					Pos:    g.SidebarResizeY,
					Dir:    layout.SplitHorizontal,
					Area:   fullBody,
					Source: "dock:sidebar",
				})
			}
		}
		if g.DrawerOpen && !g.DrawerRect.Empty() && g.DrawerDock != DockNone {
			drMode := EffectiveDrawerPanelMode(st, false)
			if drMode == "split" && g.DrawerRect.H >= 8 {
				ratio := st.Drawer.SplitRatio
				if ratio < 0.15 || ratio > 0.85 {
					ratio = 0.55
				}
				fH := int(math.Round(float64(g.DrawerRect.H) * ratio))
				if fH < 3 {
					fH = 3
				}
				if fH > g.DrawerRect.H-3 {
					fH = g.DrawerRect.H - 3
				}
				fRect := layout.Rect{X: g.DrawerRect.X, Y: g.DrawerRect.Y, W: g.DrawerRect.W, H: fH}
				cRect := layout.Rect{X: g.DrawerRect.X, Y: g.DrawerRect.Y + fH, W: g.DrawerRect.W, H: g.DrawerRect.H - fH}
				g.Panes = append(g.Panes,
					layout.PaneRect{ID: state.DockFilesPaneID, Rect: fRect, Inner: fRect, IsFocused: st.FocusedDockPane == state.DockFilesPaneID},
					layout.PaneRect{ID: state.DockChangesPaneID, Rect: cRect, Inner: cRect, IsFocused: st.FocusedDockPane == state.DockChangesPaneID},
				)
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{
					Pos:    cRect.Y,
					Dir:    layout.SplitHorizontal,
					Ratio:  ratio,
					Area:   g.DrawerRect,
					Source: "dock:drawer-split",
				})
			} else {
				dockID := state.DockFilesPaneID
				if st.Drawer.Tab == int(DrawerTabChanges) {
					dockID = state.DockChangesPaneID
				}
				g.Panes = append(g.Panes, layout.PaneRect{
					ID:        dockID,
					Rect:      g.DrawerRect,
					Inner:     g.DrawerRect,
					IsFocused: st.FocusedDockPane == state.DockFilesPaneID || st.FocusedDockPane == state.DockChangesPaneID,
				})
			}
			switch g.DrawerDock {
			case DockRight:
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{Pos: g.DrawerRect.X, Dir: layout.SplitVertical, Area: fullBody, Source: "dock:drawer"})
			case DockLeft:
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{Pos: g.DrawerRect.X + g.DrawerRect.W - 1, Dir: layout.SplitVertical, Area: fullBody, Source: "dock:drawer"})
			case DockTop:
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{Pos: g.DrawerRect.Y + g.DrawerRect.H - 1, Dir: layout.SplitHorizontal, Area: fullBody, Source: "dock:drawer"})
			case DockBottom:
				g.SplitBorders = append(g.SplitBorders, layout.SplitBorder{Pos: g.DrawerRect.Y, Dir: layout.SplitHorizontal, Area: fullBody, Source: "dock:drawer"})
			}
		}
	}

	return g
}

// paneBoxInsets returns whether a terminal pane rect has enough room for a 1-cell rounded box
// border on all 4 sides, plus optional 1-cell horizontal inner padding inside the side borders.
func paneBoxInsets(r layout.Rect) (boxed bool, padX int) {
	if r.W < 4 || r.H < 4 {
		return false, 0
	}
	if r.W >= 14 {
		return true, 1
	}
	return true, 0
}

// panelBoxInsets returns whether a sidebar/drawer panel rect has enough room for a 1-cell rounded
// box border on all 4 sides, plus optional 1-cell horizontal inner padding inside the side borders.
func panelBoxInsets(r layout.Rect) (boxed bool, padX int) {
	if r.W < 6 || r.H < 4 {
		return false, 0
	}
	if r.W >= 22 {
		return true, 1
	}
	return true, 0
}

func paneCycleBadgeText(idx, total, width int, isMobile bool) string {
	if total <= 1 {
		return ""
	}
	if isMobile && width >= 22 {
		return fmt.Sprintf(" ‹ %d/%d › ", idx, total)
	}
	return fmt.Sprintf(" %d/%d ", idx, total)
}

// SidebarWSHeaderRows returns the number of header rows reserved at the top of SidebarWSRect
// before the first workspace item (header + 1-line breathing gap when height allows).
func SidebarWSHeaderRows(wsRectH int) int {
	if wsRectH >= 4 {
		return 2
	}
	return 1
}

// SidebarWSBottomPad returns the number of blank bottom-padding rows inside SidebarWSRect
// above the HERD divider or bottom status bar when height allows.
func SidebarWSBottomPad(wsRectH int) int {
	if wsRectH >= 5 {
		return 1
	}
	return 0
}

// SidebarAgentTopPad returns the number of blank top-padding rows inside SidebarAgentRect
// below the HERD header/divider before the first HERD item.
func SidebarAgentTopPad(agRectH int) int {
	if agRectH >= 4 {
		return 1
	}
	return 0
}

// SidebarAgentBottomPad returns the number of blank bottom-padding rows inside SidebarAgentRect
// above the bottom status bar when height allows.
func SidebarAgentBottomPad(agRectH int) int {
	if agRectH >= 5 {
		return 1
	}
	return 0
}

// VisibleRowSlots returns how many logical list items fit inside height terminal rows
// when each item occupies step vertical lines (1 in compact mode, 2 in comfortable mode).
func VisibleRowSlots(height, step int) int {
	if height <= 0 {
		return 0
	}
	if step <= 1 {
		return height
	}
	return (height + step - 1) / step
}

// sidebarSpaceRowHeight returns the vertical height in terminal rows occupied by rows[idx]:
// machine headers and nested tab rows are always 1 row tall,
// while workspace rows occupy step rows (2 in comfortable mode, 1 in compact mode).
func sidebarSpaceRowHeight(rows []state.SidebarSpaceRow, idx, step int) int {
	if step <= 1 || idx < 0 || idx >= len(rows) {
		return 1
	}
	if rows[idx].Kind == state.SidebarSpaceRowTab || rows[idx].IsHeader() {
		return 1
	}
	return step
}

// sidebarSpaceRowAdvance returns the vertical row delta from row (idx-1) to row idx in SPACES.
// Rows stack tightly with zero extra blank spacers after nested tabs or between machine groups.
func sidebarSpaceRowAdvance(rows []state.SidebarSpaceRow, idx, step int) int {
	if idx <= 0 || idx >= len(rows) {
		return 1
	}
	return sidebarSpaceRowHeight(rows, idx-1, step)
}

// SidebarSpaceVisibleEnd returns the exclusive end index into spaceRows that fits within height.
func SidebarSpaceVisibleEnd(rows []state.SidebarSpaceRow, scroll, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return scroll
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll >= len(rows) {
		return len(rows)
	}
	y := 0
	end := scroll
	for idx := scroll; idx < len(rows); idx++ {
		if idx > scroll {
			y += sidebarSpaceRowAdvance(rows, idx, step)
		}
		if y >= height {
			break
		}
		end = idx + 1
	}
	return end
}

// SidebarSpaceMaxScroll returns the maximum valid scroll offset for spaceRows within height.
func SidebarSpaceMaxScroll(rows []state.SidebarSpaceRow, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return 0
	}
	used := sidebarSpaceRowHeight(rows, len(rows)-1, step)
	start := len(rows) - 1
	for start > 0 {
		adv := sidebarSpaceRowAdvance(rows, start, step)
		if used+adv > height {
			break
		}
		used += adv
		start--
	}
	return start
}

// EnsureSidebarSpaceScroll adjusts scroll so targetIdx is visible within height.
func EnsureSidebarSpaceScroll(rows []state.SidebarSpaceRow, scroll, targetIdx, height, step int) int {
	if height <= 0 || targetIdx < 0 || len(rows) == 0 {
		return 0
	}
	if targetIdx >= len(rows) {
		targetIdx = len(rows) - 1
	}
	if scroll < 0 {
		scroll = 0
	}
	if targetIdx < scroll {
		scroll = targetIdx
	} else {
		for targetIdx >= SidebarSpaceVisibleEnd(rows, scroll, height, step) && scroll < targetIdx {
			scroll++
		}
	}
	maxScroll := SidebarSpaceMaxScroll(rows, height, step)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	return scroll
}

// sidebarLowerRowHeight returns the vertical height in terminal rows occupied by rowIdx:
// HERD accordion headers are always 1 row tall (no wasted blank row underneath them),
// while entry tiles occupy step rows (2 in comfortable mode, 1 in compact mode).
func sidebarLowerRowHeight(rows []state.SidebarRow, rowIdx, step int) int {
	if step <= 1 || rowIdx < 0 || rowIdx >= len(rows) {
		return 1
	}
	if rows[rowIdx].Kind == state.SidebarRowGroupHeader {
		return 1
	}
	return step
}

// sidebarLowerRowAdvance returns the vertical row delta from row (rowIdx-1) to rowIdx
// when both are visible in the HERD list. Accordion headers and grouped entries stack cleanly
// with zero extra blank spacing between groups.
func sidebarLowerRowAdvance(rows []state.SidebarRow, rowIdx, step int) int {
	if rowIdx <= 0 || rowIdx >= len(rows) {
		return 1
	}
	return sidebarLowerRowHeight(rows, rowIdx-1, step)
}

// SidebarLowerVisibleEnd returns the exclusive end index into rows that fits within height
// terminal lines starting at scroll.
func SidebarLowerVisibleEnd(rows []state.SidebarRow, scroll, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return scroll
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll >= len(rows) {
		return len(rows)
	}
	y := 0
	end := scroll
	for rowIdx := scroll; rowIdx < len(rows); rowIdx++ {
		if rowIdx > scroll {
			y += sidebarLowerRowAdvance(rows, rowIdx, step)
		}
		if y >= height {
			break
		}
		end = rowIdx + 1
	}
	return end
}

// SidebarLowerMaxScroll returns the maximum valid scroll offset for rows within height.
func SidebarLowerMaxScroll(rows []state.SidebarRow, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return 0
	}
	used := sidebarLowerRowHeight(rows, len(rows)-1, step)
	start := len(rows) - 1
	for start > 0 {
		adv := sidebarLowerRowAdvance(rows, start, step)
		if used+adv > height {
			break
		}
		used += adv
		start--
	}
	return start
}

// EnsureSidebarLowerScroll adjusts scroll so targetIdx is visible within height.
func EnsureSidebarLowerScroll(rows []state.SidebarRow, scroll, targetIdx, height, step int) int {
	if height <= 0 || targetIdx < 0 || len(rows) == 0 {
		return 0
	}
	if targetIdx >= len(rows) {
		targetIdx = len(rows) - 1
	}
	if scroll < 0 {
		scroll = 0
	}
	if targetIdx < scroll {
		scroll = targetIdx
	} else {
		for targetIdx >= SidebarLowerVisibleEnd(rows, scroll, height, step) && scroll < targetIdx {
			scroll++
		}
	}
	maxScroll := SidebarLowerMaxScroll(rows, height, step)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	return scroll
}

func (g *ViewGeometry) computeSidebarLayout(st *state.AppState, cfg config.Config, area layout.Rect, dock PanelDockEdge) {
	if area.Empty() {
		return
	}
	rowStep := EffectiveListRowStep(cfg, g.IsMobile)
	g.SidebarRect = area
	g.SidebarDock = dock
	g.SidebarResizeX = -1
	g.SidebarResizeMinY = area.Y
	g.SidebarResizeY = -1
	g.SidebarDividerVertical = false

	content := area
	switch dock {
	case DockLeft:
		g.SidebarResizeX = area.X + area.W - 1
	case DockRight:
		g.SidebarResizeX = area.X
	case DockTop:
		g.SidebarResizeY = area.Y + area.H - 1
	case DockBottom:
		g.SidebarResizeY = area.Y
	}
	boxed, padX := false, 0
	if !g.IsMobile {
		boxed, padX = panelBoxInsets(area)
	}
	if boxed {
		content = layout.Rect{
			X: area.X + 1 + padX,
			Y: area.Y + 1,
			W: area.W - 2 - 2*padX,
			H: area.H - 2,
		}
	} else {
		switch dock {
		case DockLeft:
			content.W--
		case DockRight:
			content.X++
			content.W--
		case DockTop:
			content.H--
		case DockBottom:
			content.Y++
			content.H--
		}
	}
	if content.W <= 0 || content.H <= 0 {
		return
	}

	// Pre-compute SPACES accordion rows & lower HERD rows so tab counts and hits are always available.
	spaceRows := st.SidebarSpaceRows()
	g.SidebarSpaceRows = spaceRows
	rows, entries := st.SidebarLowerRows()
	st.SyncSelectedAgentRow(rows)
	g.SidebarLowerRows = rows
	g.AgentEntries = entries
	g.HerdTotalCount = sidebarHerdTotalCount(rows, entries)
	herdGrouped := sidebarHerdIsGrouped(rows)
	herdHasPinnedGroup := sidebarHerdHasPinnedGroup(rows)
	iconStyle := programs.IconStyle(cfg.IconStyle)

	isTabbed := EffectiveSidebarPanelMode(st, g.IsMobile) == "tabbed"
	isHorizontalBand := dock == DockTop || dock == DockBottom

	populateWSRows := func(wsRect layout.Rect) {
		hdrRows := SidebarWSHeaderRows(wsRect.H)
		botPad := SidebarWSBottomPad(wsRect.H)
		wsListH := wsRect.H - hdrRows - botPad
		if wsListH < 0 {
			wsListH = 0
		}
		maxWSScroll := SidebarSpaceMaxScroll(spaceRows, wsListH, rowStep)
		if st.SidebarWSScroll > maxWSScroll {
			st.SidebarWSScroll = maxWSScroll
		}
		if st.SidebarWSScroll < 0 {
			st.SidebarWSScroll = 0
		}
		visEnd := SidebarSpaceVisibleEnd(spaceRows, st.SidebarWSScroll, wsListH, rowStep)
		g.SidebarWSHasAbove = st.SidebarWSScroll > 0
		g.SidebarWSHasBelow = visEnd < len(spaceRows)
		wsBottom := wsRect.Y + hdrRows + wsListH
		y := wsRect.Y + hdrRows
		for sIdx := st.SidebarWSScroll; sIdx < visEnd; sIdx++ {
			if sIdx > st.SidebarWSScroll {
				y += sidebarSpaceRowAdvance(spaceRows, sIdx, rowStep)
			}
			if y >= wsBottom {
				break
			}
			sr := spaceRows[sIdx]
			rowH := sidebarSpaceRowHeight(spaceRows, sIdx, rowStep)
			hitH := minInt(rowH, wsBottom-y)
			if hitH < 1 {
				hitH = 1
			}
			rowRect := layout.Rect{X: wsRect.X, Y: y, W: wsRect.W, H: hitH}
			g.SidebarSpaceVisibleRows = append(g.SidebarSpaceVisibleRows, HitRow{
				Index: sIdx,
				Rect:  rowRect,
			})
			if sr.Kind == state.SidebarSpaceRowWorkspace {
				g.WorkspaceRows = append(g.WorkspaceRows, HitRow{
					Index: sr.WorkspaceIdx,
					Rect:  rowRect,
				})
				isSelWS := st.IsSidebarFocused() && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == "" && sr.WorkspaceIdx == st.SelectedWorkspace && st.SelectedSpaceTab < 0
				menuReserve := 0
				if (g.IsMobile && wsRect.W >= 16) || (!g.IsMobile && isSelWS && wsRect.W >= 22) {
					menuReserve = 3
					g.WorkspaceMenuRects = append(g.WorkspaceMenuRects, HitRow{
						Index: sr.WorkspaceIdx,
						Rect:  layout.Rect{X: wsRect.X + wsRect.W - 3, Y: y, W: 3, H: hitH},
					})
				}
				if sr.HasTabs && wsRect.W >= 3 {
					// Left chevron hitbox (accent bar + gap + optional machine/worktree indent + ▸) plus right `Nt` count badge.
					chevW := 3
					if sr.Grouped && wsRect.W >= 8 {
						chevW = 5
					}
					if sr.IsWorktreeClusterChild && wsRect.W >= 10 {
						chevW++
					}
					g.WorkspaceToggleRects = append(g.WorkspaceToggleRects, HitRow{
						Index: sr.WorkspaceIdx,
						Rect:  layout.Rect{X: wsRect.X, Y: y, W: minInt(chevW, wsRect.W), H: hitH},
					})
					if sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(st.Workspaces) {
						ws := st.Workspaces[sr.WorkspaceIdx]
						if (ws.Machine == "" || (sr.Grouped && !sr.IsPinned)) && len(ws.Tabs) > 1 {
							sufW := runewidth.StringWidth(fmt.Sprintf("%dt", len(ws.Tabs)))
							sx := wsRect.X + wsRect.W - 1 - menuReserve - sufW
							if sx > wsRect.X+chevW && sufW > 0 {
								g.WorkspaceToggleRects = append(g.WorkspaceToggleRects, HitRow{
									Index: sr.WorkspaceIdx,
									Rect:  layout.Rect{X: sx, Y: y, W: sufW, H: hitH},
								})
							}
						}
					}
				}
			}
		}
	}

	populateAgentRows := func(agRect layout.Rect) {
		topPad := SidebarAgentTopPad(agRect.H)
		botPad := SidebarAgentBottomPad(agRect.H)
		agH := agRect.H - topPad - botPad
		if agH < 0 {
			agH = 0
		}
		maxAgScroll := SidebarLowerMaxScroll(rows, agH, rowStep)
		if st.SidebarAgentScroll > maxAgScroll {
			st.SidebarAgentScroll = maxAgScroll
		}
		if st.SidebarAgentScroll < 0 {
			st.SidebarAgentScroll = 0
		}
		visEnd := SidebarLowerVisibleEnd(rows, st.SidebarAgentScroll, agH, rowStep)
		g.SidebarAgentHasAbove = st.SidebarAgentScroll > 0
		g.SidebarAgentHasBelow = visEnd < len(rows)
		y := agRect.Y + topPad
		maxY := agRect.Y + topPad + agH
		for rowIdx := st.SidebarAgentScroll; rowIdx < visEnd; rowIdx++ {
			if rowIdx > st.SidebarAgentScroll {
				y += sidebarLowerRowAdvance(rows, rowIdx, rowStep)
			}
			if y >= maxY {
				break
			}
			rowH := sidebarLowerRowHeight(rows, rowIdx, rowStep)
			hitH := minInt(rowH, maxY-y)
			if hitH < 1 {
				hitH = 1
			}
			r := layout.Rect{X: agRect.X, Y: y, W: agRect.W, H: hitH}
			g.SidebarVisibleRows = append(g.SidebarVisibleRows, HitRow{
				Index: rowIdx,
				Rect:  r,
			})
			if rows[rowIdx].Kind == state.SidebarRowEntry {
				g.AgentRows = append(g.AgentRows, HitRow{
					Index: rows[rowIdx].EntryIndex,
					Rect:  r,
				})
				isSelRow := st.IsSidebarFocused() && st.NavigateSection == 1 && rowIdx == st.SelectedAgentRow
				// Preserve leading status/agent icon pin hitbox on both desktop and mobile.
				if pinOff, pinW := SidebarHerdPinRange(rows[rowIdx].Entry, iconStyle, agRect.W, herdGrouped, herdHasPinnedGroup); pinW > 0 {
					g.SidebarAgentPinRects = append(g.SidebarAgentPinRects, HitRow{
						Index: rowIdx,
						Rect:  layout.Rect{X: agRect.X + pinOff, Y: y, W: pinW, H: hitH},
					})
				}
				// Trailing overflow menu button (⋮): mobile on all rows, desktop on selected/active row.
				if (g.IsMobile && agRect.W >= 16) || (!g.IsMobile && (isSelRow || rows[rowIdx].Entry.Active) && agRect.W >= 20) {
					g.SidebarAgentMenuRects = append(g.SidebarAgentMenuRects, HitRow{
						Index: rowIdx,
						Rect:  layout.Rect{X: agRect.X + agRect.W - 3, Y: y, W: 3, H: hitH},
					})
				}
				if inOff, inW := SidebarHerdInboxRange(st, rows[rowIdx].Entry, iconStyle, agRect.W, herdGrouped, herdHasPinnedGroup, g.IsMobile, isSelRow, time.Now()); inW > 0 {
					g.SidebarAgentInboxRects = append(g.SidebarAgentInboxRects, HitRow{
						Index: rowIdx,
						Addr:  rows[rowIdx].Entry.TerminalAddr,
						Rect:  layout.Rect{X: agRect.X + inOff, Y: y, W: inW, H: hitH},
					})
				}
			}
		}
	}

	placeHerdBadges := func(rowX, rowY, rowW, rightPad int) int {
		compact := (rowW - rightPad) < 34
		gChip, sChip, fChip := sidebarHerdChips(st, compact)
		rx := rowX + rowW - rightPad
		fw := fChip.Width()
		sw2 := sChip.Width()
		gw := gChip.Width()
		if rx-fw >= rowX+1 {
			rx -= fw
			g.SidebarFilterRect = layout.Rect{X: rx, Y: rowY, W: fw, H: 1}
			rx--
		}
		if rx-sw2 >= rowX+1 {
			rx -= sw2
			g.SidebarSortRect = layout.Rect{X: rx, Y: rowY, W: sw2, H: 1}
			rx--
		}
		if rx-gw >= rowX+1 {
			rx -= gw
			g.SidebarGroupRect = layout.Rect{X: rx, Y: rowY, W: gw, H: 1}
		}
		return rx
	}

	placeRightPanelControls := func(rowX, rowY, rowW int) int {
		rx := rowX + rowW
		menuW := 3 // " ⋮ "
		if rx-menuW >= rowX+1 {
			rx -= menuW
			g.SidebarMenuRect = layout.Rect{X: rx, Y: rowY, W: menuW, H: 1}
			rx--
		}
		if !g.IsMobile {
			zoomW := 3 // " ⤢ " / " ⤡ "
			if rx-zoomW >= rowX+10 {
				rx -= zoomW
				g.SidebarZoomRect = layout.Rect{X: rx, Y: rowY, W: zoomW, H: 1}
				rx--
			}
		}
		return rx
	}

	// placeBottomCollapse anchors the desktop collapse button (« or ») at the bottom-inner
	// corner facing the center Ship pane (bottom-right when Left-docked, bottom-left when Right-docked).
	placeBottomCollapse := func(boxRect layout.Rect) (reservedRows int) {
		if g.IsMobile || boxRect.H < 4 || boxRect.W < 4 {
			return 0
		}
		cw := 3 // " « " / " » "
		cy := boxRect.Y + boxRect.H - 1
		cx := boxRect.X + boxRect.W - cw
		if dock == DockRight {
			cx = boxRect.X
		}
		g.SidebarCloseRect = layout.Rect{X: cx, Y: cy, W: cw, H: 1}
		return 1
	}

	if isTabbed {
		segY := content.Y
		if g.IsMobile {
			// Mobile: bottom island bar acts as the tab switcher, so each panel shows a clean
			// borderless single-title header (SPACES or HERD) with trailing ⋮ (+ button on Spaces).
			rightX := placeRightPanelControls(content.X, segY, content.W)
			if st.SidebarActiveTab == 0 && rightX-3 >= content.X+8 {
				rightX -= 3
				g.NewWSRect = layout.Rect{X: rightX, Y: segY, W: 3, H: 1}
			}
			herdChipY := -1
			if st.SidebarActiveTab == 1 && content.H >= 6 {
				herdChipY = segY + 1
				gChip, sChip, fChip := sidebarHerdChips(st, content.W < 24)
				gw, sw2, fw := gChip.Width(), sChip.Width(), fChip.Width()
				chipGap := 1
				totalW := gw + sw2 + fw + chipGap*2
				cx := content.X + maxInt(1, (content.W-totalW)/2)
				maxX := content.X + content.W - 1
				if cx+gw <= maxX {
					g.SidebarGroupRect = layout.Rect{X: cx, Y: herdChipY, W: gw, H: 1}
					cx += gw + chipGap
				}
				if cx+sw2 <= maxX {
					g.SidebarSortRect = layout.Rect{X: cx, Y: herdChipY, W: sw2, H: 1}
					cx += sw2 + chipGap
				}
				if cx+fw <= maxX {
					g.SidebarFilterRect = layout.Rect{X: cx, Y: herdChipY, W: fw, H: 1}
				}
			}
			if st.SidebarActiveTab == 0 {
				g.SidebarWSRect = layout.Rect{X: content.X, Y: segY, W: content.W, H: content.H}
				populateWSRows(g.SidebarWSRect)
			} else {
				agStartY := segY + 1
				if herdChipY >= 0 {
					agStartY = herdChipY + 1
				}
				g.SidebarAgentHeaderRect = layout.Rect{X: content.X, Y: content.Y, W: content.W, H: agStartY - content.Y}
				g.SidebarAgentRect = layout.Rect{X: content.X, Y: agStartY, W: content.W, H: maxInt(0, content.Y+content.H-agStartY)}
				populateAgentRows(g.SidebarAgentRect)
			}
			return
		}

		// Desktop Tabbed Drawer (symmetric with Right Code drawer):
		//   Row 0 (above box on horizontal desktop): [ SPACES ] [ HERD •N ] [ ⋮ ]
		//   Row 1: ┌───────────────────┐
		//   Row 2 (HERD only): [ Group ] [ Sort ] [ Alert ]
		//   Bottom row inside box: [ « ] anchored bottom-right (bottom-left when swapped)
		headerAboveBox := boxed && (dock == DockLeft || dock == DockRight) && area.H >= 5
		boxInner := content
		hdrX, hdrW := boxInner.X, boxInner.W
		if headerAboveBox {
			segY = area.Y
			g.SidebarResizeMinY = area.Y + 1
			if area.W >= 4 {
				hdrX, hdrW = area.X+1, area.W-2
			} else {
				hdrX, hdrW = area.X, area.W
			}
			boxInner = layout.Rect{
				X: area.X + 1 + padX,
				Y: area.Y + 2,
				W: area.W - 2 - 2*padX,
				H: area.H - 3,
			}
		}
		footerRows := placeBottomCollapse(boxInner)
		bodyH := maxInt(1, boxInner.H-footerRows)

		rightX := placeRightPanelControls(hdrX, segY, hdrW)
		segX := hdrX
		segRight := rightX
		segAvail := segRight - segX
		if segAvail >= 8 {
			segGap := 1
			half := (segAvail - segGap) / 2
			spW := half
			hdW := segAvail - segGap - half
			if spW > 0 {
				g.SidebarTabSpacesRect = layout.Rect{X: segX, Y: segY, W: spW, H: 1}
			}
			if hdW > 0 {
				g.SidebarTabHerdRect = layout.Rect{X: segX + spW + segGap, Y: segY, W: hdW, H: 1}
			}
		} else {
			spLbl, hdLbl := sidebarTabLabels(segAvail, g.HerdTotalCount)
			spW := runewidth.StringWidth(spLbl)
			hdW := runewidth.StringWidth(hdLbl)
			tx := segX
			if spW > 0 && tx+spW <= segRight {
				g.SidebarTabSpacesRect = layout.Rect{X: tx, Y: segY, W: spW, H: 1}
				tx += spW + 1
			}
			if hdW > 0 && tx+hdW <= segRight {
				g.SidebarTabHerdRect = layout.Rect{X: tx, Y: segY, W: hdW, H: 1}
			}
		}

		herdChipY := -1
		if st.SidebarActiveTab == 1 && bodyH >= 5 {
			if headerAboveBox {
				herdChipY = boxInner.Y
			} else if bodyH >= 10 {
				herdChipY = segY + 2
			} else {
				herdChipY = segY + 1
			}
			gChip, sChip, fChip := sidebarHerdChips(st, boxInner.W < 24)
			gw := gChip.Width()
			sw2 := sChip.Width()
			fw := fChip.Width()
			chipGap := 2
			totalW := gw + sw2 + fw + chipGap*2
			if totalW > boxInner.W-2 {
				chipGap = 1
				totalW = gw + sw2 + fw + chipGap*2
			}
			cx := boxInner.X + maxInt(0, (boxInner.W-totalW)/2)
			maxX := boxInner.X + boxInner.W
			if cx+gw <= maxX {
				g.SidebarGroupRect = layout.Rect{X: cx, Y: herdChipY, W: gw, H: 1}
				cx += gw + chipGap
			}
			if cx+sw2 <= maxX {
				g.SidebarSortRect = layout.Rect{X: cx, Y: herdChipY, W: sw2, H: 1}
				cx += sw2 + chipGap
			}
			if cx+fw <= maxX {
				g.SidebarFilterRect = layout.Rect{X: cx, Y: herdChipY, W: fw, H: 1}
			}
		}

		if st.SidebarActiveTab == 0 {
			if headerAboveBox {
				g.SidebarWSRect = layout.Rect{X: boxInner.X, Y: area.Y, W: boxInner.W, H: 2 + bodyH}
			} else {
				g.SidebarWSRect = layout.Rect{X: boxInner.X, Y: segY, W: boxInner.W, H: bodyH}
			}
			populateWSRows(g.SidebarWSRect)
		} else {
			agStartY := segY + 1
			if headerAboveBox {
				agStartY = boxInner.Y
			}
			if herdChipY >= 0 {
				agStartY = herdChipY + 1
			}
			g.SidebarAgentHeaderRect = layout.Rect{X: boxInner.X, Y: segY, W: boxInner.W, H: agStartY - segY}
			g.SidebarAgentRect = layout.Rect{X: boxInner.X, Y: agStartY, W: boxInner.W, H: maxInt(0, boxInner.Y+bodyH-agStartY)}
			populateAgentRows(g.SidebarAgentRect)
		}
		return
	}

	if isHorizontalBand && area.W >= 44 && area.H >= 4 {
		// Vertical-monitor Top/Bottom split band: complete SPACES box Left + complete HERD box Right.
		g.SidebarDividerVertical = true
		wsBoxW := int(math.Round(float64(area.W) * st.SidebarSplitRatio))
		if wsBoxW < 18 {
			wsBoxW = 18
		}
		if wsBoxW > area.W-22 {
			wsBoxW = area.W - 22
		}
		wsBox := layout.Rect{X: area.X, Y: area.Y, W: wsBoxW, H: area.H}
		agBox := layout.Rect{X: area.X + wsBoxW, Y: area.Y, W: area.W - wsBoxW, H: area.H}
		g.SidebarWSBoxRect = wsBox
		g.SidebarAgentBoxRect = agBox
		g.SidebarDividerRect = layout.Rect{X: wsBox.X + wsBox.W - 1, Y: area.Y, W: 2, H: area.H}

		_, wsPadX := panelBoxInsets(wsBox)
		_, agPadX := panelBoxInsets(agBox)
		wsInner := layout.Rect{X: wsBox.X + 1 + wsPadX, Y: wsBox.Y + 1, W: wsBox.W - 2 - 2*wsPadX, H: wsBox.H - 2}
		agInner := layout.Rect{X: agBox.X + 1 + agPadX, Y: agBox.Y + 1, W: agBox.W - 2 - 2*agPadX, H: agBox.H - 2}

		g.SidebarWSRect = wsInner
		footerRows := placeBottomCollapse(agInner)
		g.SidebarAgentHeaderRect = layout.Rect{X: agInner.X, Y: agInner.Y, W: agInner.W, H: 1}
		g.SidebarAgentRect = layout.Rect{X: agInner.X, Y: agInner.Y + 1, W: agInner.W, H: maxInt(0, agInner.H-1-footerRows)}

		rightX := placeRightPanelControls(agInner.X, agInner.Y, agInner.W)
		pad := (agInner.X + agInner.W) - rightX
		placeHerdBadges(agInner.X, agInner.Y, agInner.W, pad)

		populateWSRows(g.SidebarWSRect)
		populateAgentRows(g.SidebarAgentRect)
		return
	}

	if isHorizontalBand && content.W >= 40 {
		// Compact fallback for very short horizontal bands (< 4 rows tall).
		g.SidebarDividerVertical = true
		wsW := int(math.Round(float64(content.W) * st.SidebarSplitRatio))
		if wsW < 18 {
			wsW = 18
		}
		if wsW > content.W-22 {
			wsW = content.W - 22
		}
		g.SidebarWSRect = layout.Rect{X: content.X, Y: content.Y, W: wsW, H: content.H}
		g.NewWSRect = layout.Rect{X: content.X + wsW - 4, Y: content.Y, W: 3, H: 1}
		g.SidebarDividerRect = layout.Rect{X: content.X + wsW, Y: content.Y, W: 1, H: content.H}

		agX := content.X + wsW + 1
		agW := content.W - wsW - 1
		g.SidebarAgentHeaderRect = layout.Rect{X: agX, Y: content.Y, W: agW, H: 1}
		g.SidebarAgentRect = layout.Rect{X: agX, Y: content.Y + 1, W: agW, H: content.H - 1}

		rightX := placeRightPanelControls(agX, content.Y, agW)
		pad := (agX + agW) - rightX
		placeHerdBadges(agX, content.Y, agW, pad)

		populateWSRows(g.SidebarWSRect)
		populateAgentRows(g.SidebarAgentRect)
		return
	}

	// Classic vertical split (Left or Right desktop):
	// Two complete, independent 4-sided square boxes: SPACES top box + HERD bottom box.
	// On horizontal desktop (area.H >= 10), each box has its own unboxed flush title strip
	// directly above its ┌───┐ border (SPACES on Row 1 aligned with Ship tabs; HERD above its box).
	if boxed && area.H >= 8 {
		splitHeadersAbove := (dock == DockLeft || dock == DockRight) && area.H >= 10
		wsBoxH := int(math.Round(float64(area.H) * st.SidebarSplitRatio))
		minSectionH := 4
		if splitHeadersAbove {
			minSectionH = 5 // 1-row unboxed title strip + >=4-row box
		}
		if wsBoxH < minSectionH {
			wsBoxH = minSectionH
		}
		if wsBoxH > area.H-minSectionH {
			wsBoxH = area.H - minSectionH
		}

		if splitHeadersAbove {
			g.SidebarResizeMinY = area.Y + 1
			wsBox := layout.Rect{X: area.X, Y: area.Y + 1, W: area.W, H: wsBoxH - 1}
			agHdrY := area.Y + wsBoxH
			agBox := layout.Rect{X: area.X, Y: agHdrY + 1, W: area.W, H: area.H - wsBoxH - 1}
			g.SidebarWSBoxRect = wsBox
			g.SidebarAgentBoxRect = agBox

			wsInner := layout.Rect{X: wsBox.X + 1 + padX, Y: wsBox.Y + 1, W: wsBox.W - 2 - 2*padX, H: wsBox.H - 2}
			agInner := layout.Rect{X: agBox.X + 1 + padX, Y: agBox.Y + 1, W: agBox.W - 2 - 2*padX, H: agBox.H - 2}

			// Row 1 = unboxed 1-col border-aligned SPACES ... [⋮] strip, Row 2 = ┌───┐, Row 3.. = workspace rows (SidebarWSHeaderRows == 2).
			hdrX, hdrW := area.X, area.W
			if area.W >= 4 {
				hdrX, hdrW = area.X+1, area.W-2
			}
			g.SidebarWSRect = layout.Rect{X: wsInner.X, Y: area.Y, W: wsInner.W, H: 2 + wsInner.H}
			placeRightPanelControls(hdrX, area.Y, hdrW)
			footerRows := placeBottomCollapse(agInner)
			g.SidebarDividerRect = layout.Rect{X: area.X, Y: agHdrY, W: area.W, H: 1}
			g.SidebarAgentHeaderRect = g.SidebarDividerRect
			g.SidebarAgentRect = layout.Rect{X: agInner.X, Y: agInner.Y, W: agInner.W, H: maxInt(0, agInner.H-footerRows)}

			populateWSRows(g.SidebarWSRect)
			placeHerdBadges(hdrX, agHdrY, hdrW, 0)
			populateAgentRows(g.SidebarAgentRect)
			return
		}

		wsBox := layout.Rect{X: area.X, Y: area.Y, W: area.W, H: wsBoxH}
		agBox := layout.Rect{X: area.X, Y: area.Y + wsBoxH, W: area.W, H: area.H - wsBoxH}
		g.SidebarWSBoxRect = wsBox
		g.SidebarAgentBoxRect = agBox

		wsInner := layout.Rect{X: wsBox.X + 1 + padX, Y: wsBox.Y + 1, W: wsBox.W - 2 - 2*padX, H: wsBox.H - 2}
		agInner := layout.Rect{X: agBox.X + 1 + padX, Y: agBox.Y + 1, W: agBox.W - 2 - 2*padX, H: agBox.H - 2}

		g.SidebarWSRect = wsInner
		placeRightPanelControls(wsInner.X, wsInner.Y, wsInner.W)
		footerRows := placeBottomCollapse(agInner)
		g.SidebarDividerRect = layout.Rect{X: agInner.X, Y: agInner.Y, W: agInner.W, H: 1}
		g.SidebarAgentHeaderRect = g.SidebarDividerRect
		g.SidebarAgentRect = layout.Rect{X: agInner.X, Y: agInner.Y + 1, W: agInner.W, H: maxInt(0, agInner.H-1-footerRows)}

		populateWSRows(g.SidebarWSRect)
		placeHerdBadges(g.SidebarDividerRect.X, g.SidebarDividerRect.Y, g.SidebarDividerRect.W, 0)
		populateAgentRows(g.SidebarAgentRect)
		return
	}

	// Ultra-compact fallback when vertical split height < 8 rows.
	footerRows := placeBottomCollapse(content)
	availH := maxInt(1, content.H-footerRows)
	baseY := content.Y
	wsH := int(math.Round(float64(availH) * st.SidebarSplitRatio))
	if availH < 6 {
		wsH = (availH + 1) / 2
	} else {
		if wsH < 3 {
			wsH = 3
		}
		if wsH > availH-3 {
			wsH = availH - 3
		}
	}
	g.SidebarWSRect = layout.Rect{X: content.X, Y: baseY, W: content.W, H: wsH}
	rightX := placeRightPanelControls(content.X, baseY, content.W)
	if rightX-3 >= content.X+1 {
		rightX -= 3
		g.NewWSRect = layout.Rect{X: rightX, Y: baseY, W: 3, H: 1}
	}
	if availH >= 6 {
		g.SidebarDividerRect = layout.Rect{X: content.X, Y: baseY + wsH, W: content.W, H: 1}
		g.SidebarAgentRect = layout.Rect{X: content.X, Y: baseY + wsH + 1, W: content.W, H: maxInt(0, availH-wsH-1)}
	} else {
		g.SidebarAgentRect = layout.Rect{X: content.X, Y: baseY + wsH, W: content.W, H: maxInt(0, availH-wsH)}
	}

	populateWSRows(g.SidebarWSRect)
	if !g.SidebarDividerRect.Empty() {
		placeHerdBadges(g.SidebarDividerRect.X, g.SidebarDividerRect.Y, g.SidebarDividerRect.W, 1)
	}
	populateAgentRows(g.SidebarAgentRect)
}

func sidebarTabLabels(avail, herdCount int) (spLbl, hdLbl string) {
	fullSp := " SPACES "
	fullHd := fmt.Sprintf(" HERD(%d) ", herdCount)
	if runewidth.StringWidth(fullSp)+1+runewidth.StringWidth(fullHd) <= avail {
		return fullSp, fullHd
	}
	medHd := " HERD "
	if runewidth.StringWidth(fullSp)+1+runewidth.StringWidth(medHd) <= avail {
		return fullSp, medHd
	}
	return " SPC ", " HRD "
}

func spacesToggleButtonParts(st *state.AppState, compact, rightSide bool) (text, prefix, badge string, attnCount int, attnStatus string) {
	attnCount, attnStatus = st.AttentionSummary()
	_ = compact
	if rightSide {
		if attnCount > 0 {
			prefix = " "
			badge = fmt.Sprintf("•%d ", attnCount)
			return prefix + badge + "« ", prefix, badge + "« ", attnCount, attnStatus
		}
		return " « ", " « ", "", 0, ""
	}
	if attnCount > 0 {
		prefix = " » "
		badge = fmt.Sprintf("•%d ", attnCount)
		return prefix + badge, prefix, badge, attnCount, attnStatus
	}
	return " » ", " » ", "", 0, ""
}

func codeToggleButtonParts(st *state.AppState, compact, leftSide bool) (label string, dirtyCount int) {
	if st != nil {
		dirtyCount = len(st.Drawer.Repo.Files)
		if dirtyCount == 0 {
			if ws := st.CurrentWorkspace(); ws != nil && st.WorkspaceGit != nil {
				if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo {
					dirtyCount = g.DirtyCount
				}
			}
		}
	}
	_ = compact
	if leftSide {
		if dirtyCount > 0 {
			return fmt.Sprintf(" » ±%d ", dirtyCount), dirtyCount
		}
		return " » ", 0
	}
	if dirtyCount > 0 {
		return fmt.Sprintf(" ±%d « ", dirtyCount), dirtyCount
	}
	return " « ", 0
}

func tabWorkingAge(st *state.AppState, tab *state.Tab, now time.Time) string {
	if st == nil || tab == nil {
		return ""
	}
	var bestMs uint64
	if tab.Layout != nil {
		if fp := tab.Panes[tab.Layout.Focus]; fp != nil {
			if word, _, _, _ := st.TerminalStatus(fp.TerminalAddr); word == "working" {
				if t := st.Terminals[fp.TerminalAddr]; t != nil && t.StatusMs != nil && *t.StatusMs > 0 {
					bestMs = *t.StatusMs
				}
			}
		}
	}
	if bestMs == 0 {
		// Pick the longest-running (oldest StatusMs) working pane in the tab.
		for _, p := range tab.Panes {
			if p == nil {
				continue
			}
			if word, _, _, _ := st.TerminalStatus(p.TerminalAddr); word == "working" {
				if t := st.Terminals[p.TerminalAddr]; t != nil && t.StatusMs != nil && *t.StatusMs > 0 {
					if bestMs == 0 || *t.StatusMs < bestMs {
						bestMs = *t.StatusMs
					}
				}
			}
		}
	}
	if bestMs == 0 {
		return ""
	}
	return formatRelativeAge(now.Sub(time.UnixMilli(int64(bestMs))))
}

func tabPillPartsAt(st *state.AppState, tab *state.Tab, idx int, cfg config.Config, compact bool, maxNameW int, now time.Time) (prefix string, icon rune, prog programs.Info, name string, status string, unseen bool, workAge string) {
	_, _, prog = st.TabLeadPane(tab)
	icon = prog.Icon(programs.IconStyle(cfg.IconStyle))
	name = st.TabDisplayName(tab)
	if maxNameW <= 0 {
		if compact {
			maxNameW = 14
		} else {
			maxNameW = 26
		}
	}
	if runewidth.StringWidth(name) > maxNameW {
		name = truncateRunewidth(name, maxNameW)
	}
	if tab.Zoomed {
		if compact {
			name += "[Z]"
		} else {
			name += " [Z]"
		}
	}
	if tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		if compact {
			name += "⇄"
		} else {
			name += " ⇄"
		}
	}
	status, unseen = st.TabStatus(tab)
	if status == "working" && !compact {
		workAge = tabWorkingAge(st, tab, now)
	}
	if compact {
		prefix = fmt.Sprintf(" %d:", idx+1)
	} else {
		prefix = fmt.Sprintf(" %d: ", idx+1)
	}
	return
}

func tabPillWidth(prefix string, icon rune, name, status, workAge string) int {
	w := runewidth.StringWidth(prefix)
	if icon != 0 {
		w += 2 // icon + space
	}
	w += runewidth.StringWidth(name) + 1 // trailing space
	if status == "working" || status == "blocked" || status == "error" || status == "done" {
		w += 2 // space + dot
		if status == "working" && workAge != "" {
			w += 1 + runewidth.StringWidth(workAge)
		}
	}
	return w
}

func truncateRunewidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	return runewidth.Truncate(s, maxW, "…")
}

// tabBarMachinePill returns the prominent machine badge text shown at the left of the TabBar
// whenever remote machines are configured/active (empty when local-only).
func tabBarMachinePill(st *state.AppState, availW int, mobile bool) (label string, isRemote bool, stateStr string) {
	if st == nil || !st.HasRemoteMachines() {
		return "", false, ""
	}
	ws := st.CurrentWorkspace()
	if ws == nil {
		return "", false, ""
	}
	if ws.Machine == "" {
		return " local ", false, st.MachineStateString("")
	}
	stateStr = st.MachineStateString(ws.Machine)
	dot := "●"
	switch stateStr {
	case "connecting":
		dot = "◐"
	case "disconnected":
		dot = "○"
	}
	fullLbl, compactLbl := st.MachineLabels(ws.Machine)
	fullPill := " " + dot + " " + fullLbl + " "
	compactPill := " " + dot + " " + compactLbl + " "
	maxPillW := availW / 2
	if mobile {
		if runewidth.StringWidth(compactPill) <= maxInt(11, availW-10) {
			return compactPill, true, stateStr
		}
		short := " " + dot + " " + truncateRunewidth(compactLbl, maxInt(4, availW-14)) + " "
		return short, true, stateStr
	}
	if runewidth.StringWidth(fullPill) <= maxPillW {
		return fullPill, true, stateStr
	}
	if runewidth.StringWidth(compactPill) <= maxPillW {
		return compactPill, true, stateStr
	}
	return " " + dot + " " + truncateRunewidth(compactLbl, maxInt(4, maxPillW-4)) + " ", true, stateStr
}

func (g *ViewGeometry) computeTabBarHitsAt(st *state.AppState, cfg config.Config, now time.Time) {
	g.TabMachineSepX = -1
	if g.TabBarRect.Empty() {
		return
	}
	hitH := g.TabBarRect.H
	if hitH < 1 {
		hitH = 1
	}
	arrowW := 2
	if g.IsMobile {
		arrowW = 3
	}
	maxX := g.TabBarRect.X + g.TabBarRect.W
	startX := g.TabBarRect.X
	compactBtns := g.IsMobile || g.TabBarRect.W < 64
	swappedBtns := !g.IsMobile && g.PanelSwapped

	spacesText, _, _, _, _ := spacesToggleButtonParts(st, compactBtns, swappedBtns)
	codeText, _ := codeToggleButtonParts(st, compactBtns, swappedBtns)
	spW := runewidth.StringWidth(spacesText)
	cdW := runewidth.StringWidth(codeText)

	hasSideRailOrDrawer := !g.SidebarRect.Empty() || !g.NavRailRect.Empty()
	hasCodeRailOrDrawer := g.DrawerOpen || !g.CodeRailRect.Empty()
	if g.IsMobile && !g.MobileNavRect.Empty() {
		// Mobile Top App Bar: [«] [‹] [Active Tab ▾] [›] [+] [»]
		// [«]/[»] focus Left/Right drawers, [‹]/[›] step previous/next tab,
		// tapping [Active Tab] opens ModalTabList, [+] opens Launcher.
		// The mobile Ship menu opens by re-tapping the active Ship pill in the bottom nav bar.
		gap := 1
		if maxX-startX < 34 {
			gap = 0
		}
		// Right-side controls allocated right-to-left: [›] [+] [»]
		if maxX-startX >= 3 {
			maxX -= 3
			g.TabRightDrawerRect = layout.Rect{X: maxX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			maxX -= gap
		}
		if maxX-startX >= 3 {
			maxX -= 3
			g.NewTabRect = layout.Rect{X: maxX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			maxX -= gap
		}
		if maxX-startX >= 3 {
			maxX -= 3
			g.TabNextRect = layout.Rect{X: maxX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			maxX -= gap
		}
		// Left-side drawer/prev controls: [«] [‹]
		if startX+3 <= maxX {
			g.TabLeftDrawerRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			startX += 3 + gap
		}
		if startX+3 <= maxX {
			g.TabPrevRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			startX += 3 + gap
		}

		ws := st.CurrentWorkspace()
		if ws == nil || len(ws.Tabs) == 0 {
			return
		}
		activeIdx := ws.ActiveTab
		if activeIdx < 0 || activeIdx >= len(ws.Tabs) {
			activeIdx = 0
		}
		if pillTxt, isRem, stStr := tabBarMachinePill(st, maxX-startX, true); pillTxt != "" {
			pw := runewidth.StringWidth(pillTxt)
			if startX+pw+7 <= maxX {
				g.TabMachineRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: pw, H: hitH}
				g.TabMachineLabel = pillTxt
				g.TabMachineRemote = isRem
				g.TabMachineState = stStr
				startX += pw + 1
			}
		}
		if tabW := maxX - startX; tabW >= 3 {
			g.TabHits = []TabHit{{
				TabIdx: activeIdx,
				Rect:   layout.Rect{X: startX, Y: g.TabBarRect.Y, W: tabW, H: hitH},
			}}
		}
		return
	} else if swappedBtns {
		// Swapped desktop: omit redundant Code/Spaces pills beside tabs when Rails/Drawers own them.
		if !hasCodeRailOrDrawer && cdW > 0 && startX+cdW+8 <= maxX {
			g.DrawerButtonRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: cdW, H: hitH}
			startX += cdW + 1
		} else if !g.IsMobile {
			startX++
		}
		if !hasSideRailOrDrawer && spW > 0 && (maxX-startX) >= spW+8 {
			sx := maxX - spW
			g.InboxButtonRect = layout.Rect{X: sx, Y: g.TabBarRect.Y, W: spW, H: hitH}
			maxX = sx - 1
		}
	} else {
		// Standard desktop: Rails/Drawers own Spaces/Herd and Files/Changes, so keep the Top App Bar focused on tabs.
		if !hasSideRailOrDrawer && spW > 0 && startX+spW+8 <= maxX {
			g.InboxButtonRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: spW, H: hitH}
			startX += spW + 1
		} else if !g.IsMobile {
			startX++
		}
		if !hasCodeRailOrDrawer && cdW > 0 && (maxX-startX) >= cdW+8 {
			dx := maxX - cdW
			g.DrawerButtonRect = layout.Rect{X: dx, Y: g.TabBarRect.Y, W: cdW, H: hitH}
			maxX = dx - 1
		}
	}

	ws := st.CurrentWorkspace()
	if ws == nil {
		return
	}

	// Reserve prominent machine pill (` ● macos · a7f2.46 │ ` or ` local │ `) when remote machines exist.
	if pillTxt, isRem, stStr := tabBarMachinePill(st, maxX-startX, g.IsMobile); pillTxt != "" {
		pw := runewidth.StringWidth(pillTxt)
		sepW := 2 // "│ "
		sepOff := 0
		if !g.IsMobile && maxX-startX >= pw+24 {
			sepW = 3 // " │ "
			sepOff = 1
		}
		if startX+pw+sepW+8 <= maxX {
			g.TabMachineRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: pw, H: hitH}
			g.TabMachineLabel = pillTxt
			g.TabMachineRemote = isRem
			g.TabMachineState = stStr
			g.TabMachineSepX = startX + pw + sepOff
			startX += pw + sepW
		}
	}

	n := len(ws.Tabs)
	if n == 0 {
		if startX+3 <= maxX {
			g.NewTabRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: 3, H: hitH}
			if !g.IsMobile && startX+7 <= maxX {
				g.TabZoomRect = layout.Rect{X: startX + 4, Y: g.TabBarRect.Y, W: 3, H: hitH}
			}
		}
		return
	}

	// Reserve trailing " + " button (3 cols) + optional desktop " ⤢ " Zen Mode button (4 cols: 1 gap + 3 chip)
	// + optional ◀/▶ arrows (arrowW each).
	zoomReserve := 0
	if !g.IsMobile && maxX-startX >= 14 {
		zoomReserve = 4
	}
	rightBtnsW := 3 + zoomReserve
	baseAvail := (maxX - startX) - rightBtnsW
	if baseAvail < 4 {
		baseAvail = 4
	}
	maxNameW := 26
	if g.IsMobile {
		maxNameW = 14
		if baseAvail < 26 {
			maxNameW = maxInt(8, baseAvail-10)
		}
	}

	widths := make([]int, n)
	for i, tab := range ws.Tabs {
		prefix, icon, _, name, status, _, workAge := tabPillPartsAt(st, tab, i, cfg, g.IsMobile, maxNameW, now)
		widths[i] = tabPillWidth(prefix, icon, name, status, workAge)
		// Reserve 2 cols for the trailing '▾' dropdown arrow on the active desktop tab pill.
		if !g.IsMobile && i == ws.ActiveTab {
			widths[i] += 2
		}
	}

	// Clamp ws.TabScroll and (unless manually scrolled) ensure ActiveTab stays within visible window.
	if ws.TabScroll < 0 {
		ws.TabScroll = 0
	}
	if ws.TabScroll >= n {
		ws.TabScroll = n - 1
	}
	if !ws.TabScrollManual && ws.ActiveTab < ws.TabScroll {
		ws.TabScroll = ws.ActiveTab
	}

	tabGap := 1

	visibleEnd := func(start int) int {
		avail := baseAvail
		if start > 0 {
			avail -= arrowW
		}
		used := 0
		end := start
		for end < n {
			need := widths[end]
			if end > start {
				need += tabGap // spacing between tab pills (2 cols desktop, 1 col mobile)
			}
			reserveRight := 0
			if end+1 < n {
				reserveRight = arrowW
			}
			if end > start && used+need+reserveRight > avail {
				break
			}
			used += need
			end++
		}
		if end == start {
			end = start + 1
		}
		return end
	}

	// Scroll right if active tab falls past the right edge (unless manually scrolled).
	if !ws.TabScrollManual {
		for ws.TabScroll < ws.ActiveTab && visibleEnd(ws.TabScroll) <= ws.ActiveTab {
			ws.TabScroll++
		}
	}
	// Pull scroll back left if window widened or tabs closed and earlier tabs now fit too.
	for ws.TabScroll > 0 && visibleEnd(ws.TabScroll-1) == n {
		ws.TabScroll--
	}

	start := ws.TabScroll
	end := visibleEnd(start)
	g.TabHasLeft = start > 0
	g.TabHasRight = end < n

	x := startX
	if g.TabHasLeft && x+arrowW <= maxX {
		g.TabScrollLeftRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: arrowW, H: hitH}
		x += arrowW
	}
	for i := start; i < end; i++ {
		if i > start {
			x += tabGap
		}
		w := widths[i]
		limit := maxX - rightBtnsW
		if g.TabHasRight {
			limit -= arrowW
		}
		if x+w > limit && i == start {
			w = maxInt(4, limit-x)
		}
		if x >= limit {
			break
		}
		hitRect := layout.Rect{X: x, Y: g.TabBarRect.Y, W: w, H: hitH}
		g.TabHits = append(g.TabHits, TabHit{
			TabIdx: i,
			Rect:   hitRect,
		})
		// On desktop, the active tab pill hosts the '▾' dropdown arrow at its right edge.
		if !g.IsMobile && i == ws.ActiveTab && w >= 4 {
			arrowW := 3
			if w < 5 {
				arrowW = 2
			}
			g.TabMenuRect = layout.Rect{X: x + w - arrowW, Y: g.TabBarRect.Y, W: arrowW, H: hitH}
		}
		x += w
	}
	if g.TabHasRight {
		if x+1+arrowW <= maxX-rightBtnsW {
			x++
		}
		if x+arrowW <= maxX-rightBtnsW {
			g.TabScrollRightRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: arrowW, H: hitH}
			x += arrowW
		}
	}
	newTabLimit := maxX - zoomReserve
	if x+tabGap+3 <= newTabLimit {
		g.NewTabRect = layout.Rect{X: x + tabGap, Y: g.TabBarRect.Y, W: 3, H: hitH}
	} else if x+1+3 <= newTabLimit {
		g.NewTabRect = layout.Rect{X: x + 1, Y: g.TabBarRect.Y, W: 3, H: hitH}
	} else if newTabLimit-3 >= startX {
		g.NewTabRect = layout.Rect{X: newTabLimit - 3, Y: g.TabBarRect.Y, W: 3, H: hitH}
	}
	if zoomReserve > 0 && !g.NewTabRect.Empty() {
		zx := g.NewTabRect.X + g.NewTabRect.W + 1
		if zx+3 <= maxX {
			g.TabZoomRect = layout.Rect{X: zx, Y: g.TabBarRect.Y, W: 3, H: hitH}
		}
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
	geom := ComputeGeometryWithConfigAt(w, h, st, cfg, now)

	clearTabBarGap := func() {
		gapBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
		var lb lineBuf
		topPadY := geom.MainRect.Y
		if topPadY == 0 && geom.PanelZoom == "sidebar" {
			topPadY = geom.SidebarRect.Y
		} else if topPadY == 0 && geom.PanelZoom == "drawer" {
			topPadY = geom.DrawerRect.Y
		}
		if !geom.IsMobile && !geom.PanelVertical && topPadY > 0 && w > 0 {
			lb.reset(w, " ", tcell.StyleDefault.Background(gapBg).Foreground(pal.Text))
			for y := 0; y < topPadY; y++ {
				lb.flush(screen, 0, y)
			}
		}
		if geom.TabBarRect.Empty() || geom.MainRect.W <= 0 {
			return
		}
		lb.reset(geom.MainRect.W, " ", tcell.StyleDefault.Background(gapBg).Foreground(pal.Text))
		for y := geom.MainRect.Y; y < geom.TabBarRect.Y; y++ {
			lb.flush(screen, geom.MainRect.X, y)
		}
		for y := geom.TabBarRect.Y + geom.TabBarRect.H; y < geom.TerminalArea.Y; y++ {
			lb.flush(screen, geom.MainRect.X, y)
		}
	}

	var drawerCurX, drawerCurY int
	var drawerCurVis bool
	var widgetCurX, widgetCurY int
	var widgetCurVis bool
	overlayDrawer := geom.DrawerOpen && geom.DrawerDock == DockNone
	if geom.MobileInboxOpen {
		renderTabBar(screen, st, geom, cfg, pal, now)
		clearTabBarGap()
		RenderSidebarAt(screen, st, geom, cfg, pal, now)
	} else {
		if !geom.NavRailRect.Empty() {
			renderDesktopNavRail(screen, st, &geom, cfg, pal)
		} else {
			RenderSidebarAt(screen, st, geom, cfg, pal, now)
		}
		renderTabBar(screen, st, geom, cfg, pal, now)
		clearTabBarGap()
		if !overlayDrawer && !geom.TerminalArea.Empty() {
			widgetCurX, widgetCurY, widgetCurVis = renderPanesIntoGeom(screen, st, vts, &geom, cfg, pal, now)
		}
		if geom.DrawerOpen && !geom.DrawerRect.Empty() {
			vm := buildDrawerViewModel(st, cfg, geom.IsMobile, geom.DrawerDock)
			drawerCurX, drawerCurY, drawerCurVis, geom.Drawer = RenderDrawer(screen, geom.DrawerRect, pal, vm)
		} else if !geom.CodeRailRect.Empty() {
			renderDesktopCodeRail(screen, st, &geom, cfg, pal)
		}
	}
	renderMobileActionBar(screen, st, &geom, pal)
	renderMobileNavBar(screen, st, &geom, cfg, pal)
	renderStatusBar(screen, st, &geom, pal, km)

	overlayArea := geom.TerminalArea
	if overlayArea.Empty() {
		switch {
		case geom.PanelZoom == "sidebar" && !geom.SidebarRect.Empty():
			overlayArea = geom.SidebarRect
		case !geom.DrawerRect.Empty():
			overlayArea = geom.DrawerRect
		default:
			overlayArea = geom.Full
		}
	}
	if st.ConfigDiagnostic != "" {
		geom.DiagnosticRect = renderDiagnostic(screen, overlayArea, st.ConfigDiagnostic, pal)
	}
	if toast := st.ActiveToast(now); toast != nil {
		toastArea := overlayArea
		if overlayDrawer && !geom.DrawerRect.Empty() {
			toastArea = geom.DrawerRect
		}
		geom.ToastRect = RenderToast(screen, toastArea, toast, pal)
	}

	// Render modal overlay on top if active.
	modalCurX, modalCurY, modalCurVis, modalGeom := RenderModal(screen, geom.Full, st, cfg, pal, km, now)
	geom.Modal = modalGeom

	// Position hardware cursor cleanly.
	if st.Modal != nil && st.Modal.Kind != state.ModalNone {
		if modalCurVis {
			screen.ShowCursor(modalCurX, modalCurY)
		} else {
			screen.HideCursor()
		}
	} else if st.IsDrawerFocused() && geom.DrawerOpen {
		if drawerCurVis {
			screen.ShowCursor(drawerCurX, drawerCurY)
		} else {
			screen.HideCursor()
		}
	} else if geom.MobileInboxOpen || geom.PanelZoom != "" || (geom.DrawerOpen && geom.DrawerRect == geom.TerminalArea) || st.Mode == state.ModeCopy || st.IsSidebarFocused() || st.Mode == state.ModeResize {
		screen.HideCursor()
	} else if _, _, fp := st.FocusedPane(); fp != nil && fp.IsWidget() {
		if widgetCurVis {
			screen.ShowCursor(widgetCurX, widgetCurY)
		} else {
			screen.HideCursor()
		}
	} else {
		positionPaneCursor(screen, geom, vts)
	}

	var preGfxBytes []byte
	var postGfxBytes []byte
	var gfxSink io.Writer
	if tr, ok := vts.(HostGraphicsTracker); ok {
		preGfxBytes = tr.DrainHostGraphics()
		preDel, postPut := tr.ReconcileDirectGraphics(geom)
		if len(preDel) > 0 {
			preGfxBytes = append(preGfxBytes, preDel...)
		}
		postGfxBytes = postPut
		gfxSink = tr.HostGraphicsTestSink()
	}
	FlushScreenWithGraphics(screen, preGfxBytes, postGfxBytes, gfxSink)
	return geom
}

func positionPaneCursor(screen tcell.Screen, geom ViewGeometry, vts VTProvider) {
	if vts == nil {
		screen.HideCursor()
		return
	}
	for _, pr := range geom.Panes {
		if !pr.IsFocused || state.IsDockPaneID(pr.ID) {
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
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	if !geom.IsMobile {
		// Match Left/Right Row-0 unboxed tab strip background (SurfaceLowest) on desktop.
		bg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	}
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	compactBtns := geom.IsMobile || area.W < 64
	swappedBtns := !geom.IsMobile && geom.PanelSwapped
	spacesFocused := geom.MobileInboxOpen || st.IsSidebarFocused()
	codeFocused := geom.DrawerOpen && st.IsDrawerFocused()
	centerFocused := !spacesFocused && !codeFocused

	if geom.IsMobile && !geom.MobileNavRect.Empty() {
		// Mobile Top App Bar: [«] [‹] [Active Tab ▾] [›] [+] [»]
		chipBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		if !geom.TabLeftDrawerRect.Empty() {
			lx := geom.TabLeftDrawerRect.X - area.X
			lStyle := tcell.StyleDefault.Background(chipBg).Foreground(pal.Subtext0).Bold(true)
			if spacesFocused {
				lStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
			}
			lb.drawText(lx, geom.TabLeftDrawerRect.W, " « ", lStyle)
		}
		ws := st.CurrentWorkspace()
		canPrev := ws != nil && ws.ActiveTab > 0
		canNext := ws != nil && ws.ActiveTab+1 < len(ws.Tabs)
		if !geom.TabPrevRect.Empty() {
			px := geom.TabPrevRect.X - area.X
			pFg := pal.Overlay0
			if canPrev {
				pFg = pal.Text
			}
			lb.drawText(px, geom.TabPrevRect.W, " ‹ ", tcell.StyleDefault.Background(chipBg).Foreground(pFg).Bold(canPrev))
		}
		if !geom.TabNextRect.Empty() {
			nx := geom.TabNextRect.X - area.X
			nFg := pal.Overlay0
			if canNext {
				nFg = pal.Text
			}
			lb.drawText(nx, geom.TabNextRect.W, " › ", tcell.StyleDefault.Background(chipBg).Foreground(nFg).Bold(canNext))
		}
		if !geom.TabRightDrawerRect.Empty() {
			rx := geom.TabRightDrawerRect.X - area.X
			rStyle := tcell.StyleDefault.Background(chipBg).Foreground(pal.Subtext0).Bold(true)
			if codeFocused {
				rStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
			}
			lb.drawText(rx, geom.TabRightDrawerRect.W, " » ", rStyle)
		}
	} else if !geom.InboxButtonRect.Empty() {
		inboxText, prefix, badge, attnCount, attnStatus := spacesToggleButtonParts(st, compactBtns, swappedBtns)
		ix := geom.InboxButtonRect.X - area.X
		iw := geom.InboxButtonRect.W
		spacesOpen := geom.MobileInboxOpen || (!geom.IsMobile && st.SidebarVisible)
		if spacesFocused {
			btnStyle := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
			lb.fillRange(ix, iw, " ", btnStyle)
			lb.drawText(ix, iw, inboxText, btnStyle)
		} else if spacesOpen {
			btnBg := m3SurfaceBg(pal, pal.Surface1, pal.SecondaryContainer)
			btnFg := pal.OnSecondaryContainer
			if btnFg == tcell.ColorDefault {
				btnFg = pal.Accent
			}
			btnStyle := tcell.StyleDefault.Background(btnBg).Foreground(btnFg).Bold(true)
			lb.fillRange(ix, iw, " ", btnStyle)
			if attnCount > 0 {
				pw := runewidth.StringWidth(prefix)
				lb.drawText(ix, pw, prefix, btnStyle)
				dotCol := pal.Yellow
				if attnStatus == "blocked" || attnStatus == "error" {
					dotCol = pal.Red
				}
				lb.drawText(ix+pw, iw-pw, badge, tcell.StyleDefault.Background(btnBg).Foreground(dotCol).Bold(true))
			} else {
				lb.drawText(ix, iw, inboxText, btnStyle)
			}
		} else {
			btnBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
			baseBtn := tcell.StyleDefault.Background(btnBg).Foreground(pal.Subtext0)
			if geom.IsMobile {
				baseBtn = tcell.StyleDefault.Background(btnBg).Foreground(pal.Accent).Bold(true)
			}
			lb.fillRange(ix, iw, " ", baseBtn)
			if attnCount > 0 {
				pw := runewidth.StringWidth(prefix)
				lb.drawText(ix, pw, prefix, tcell.StyleDefault.Background(btnBg).Foreground(pal.Text).Bold(true))
				dotCol := pal.Yellow
				if attnStatus == "blocked" || attnStatus == "error" {
					dotCol = pal.Red
				}
				lb.drawText(ix+pw, iw-pw, badge, tcell.StyleDefault.Background(btnBg).Foreground(dotCol).Bold(true))
			} else {
				lb.drawText(ix, iw, inboxText, baseBtn)
			}
		}
	}

	ws := st.CurrentWorkspace()
	if ws == nil {
		lb.flush(screen, area.X, area.Y)
		return
	}
	if !geom.TabMachineRect.Empty() && geom.TabMachineLabel != "" {
		mx := geom.TabMachineRect.X - area.X
		mw := geom.TabMachineRect.W
		pillBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		pillFg := pal.Subtext0
		if geom.TabMachineRemote {
			pillBg = pal.Mauve
			pillFg = pal.AccentFg
			switch geom.TabMachineState {
			case "disconnected":
				pillBg = pal.Red
			case "connecting":
				pillBg = pal.Yellow
			}
		}
		pillStyle := tcell.StyleDefault.Background(pillBg).Foreground(pillFg).Bold(true)
		lb.fillRange(mx, mw, " ", pillStyle)
		lb.drawText(mx, mw, geom.TabMachineLabel, pillStyle)
		if geom.TabMachineSepX >= area.X && geom.TabMachineSepX < area.X+area.W {
			lb.setRune(geom.TabMachineSepX-area.X, '│', tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}
	maxNameW := 26
	if geom.IsMobile {
		leftReserve := geom.InboxButtonRect.W
		if leftReserve == 0 && !geom.StatusModeRect.Empty() {
			leftReserve = geom.StatusModeRect.W + geom.StatusUpdateRect.W
		}
		if !geom.TabMachineRect.Empty() {
			leftReserve += geom.TabMachineRect.W + 2
		}
		rightReserve := 0
		if !geom.DrawerButtonRect.Empty() {
			rightReserve += geom.DrawerButtonRect.W + 1
		}
		baseAvail := area.W - leftReserve - rightReserve - 4
		maxNameW = 14
		if baseAvail < 26 {
			maxNameW = maxInt(8, baseAvail-10)
		}
	}
	if geom.TabHasLeft && !geom.TabScrollLeftRect.Empty() {
		lbl := "◀ "
		if geom.TabScrollLeftRect.W >= 3 {
			lbl = " ◀ "
		}
		lb.drawText(geom.TabScrollLeftRect.X-area.X, geom.TabScrollLeftRect.W, lbl, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	for _, hit := range geom.TabHits {
		tab := ws.Tabs[hit.TabIdx]
		isActive := hit.TabIdx == ws.ActiveTab
		pillMaxName := maxNameW
		if geom.IsMobile {
			// Bound mobile active tab name width strictly to hit.Rect.W, reserving 2 cols
			// for the trailing '▾' dropdown cue + prefix/icon/dot so '▾' never collides or disappears.
			pillMaxName = maxInt(2, hit.Rect.W-8)
		}
		prefix, icon, prog, name, status, unseen, workAge := tabPillPartsAt(st, tab, hit.TabIdx, cfg, geom.IsMobile, pillMaxName, now)

		pillBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceLow)
		pillFg := pal.Subtext0
		if isActive {
			if centerFocused {
				pillBg = pal.Focus
				pillFg = pal.FocusFg
			} else {
				pillBg = m3SurfaceBg(pal, pal.Accent, pal.SecondaryContainer)
				pillFg = pal.OnSecondaryContainer
				if pillFg == tcell.ColorDefault {
					pillFg = pal.AccentFg
				}
			}
		}
		baseStyle := tcell.StyleDefault.Background(pillBg).Foreground(pillFg)
		if isActive {
			baseStyle = baseStyle.Bold(true)
		}
		col := hit.Rect.X - area.X
		endCol := col + hit.Rect.W
		lb.fillRange(col, hit.Rect.W, " ", baseStyle)

		contentEnd := endCol
		hasDropdown := (geom.IsMobile || isActive) && hit.Rect.W >= 4
		if hasDropdown {
			contentEnd = endCol - 2
		}

		lb.drawText(col, contentEnd-col, prefix, baseStyle)
		col += runewidth.StringWidth(prefix)

		if icon != 0 && col+1 < contentEnd {
			iconFg := prog.Color
			if isActive || iconFg == tcell.ColorDefault {
				iconFg = pillFg
			}
			lb.setRune(col, icon, tcell.StyleDefault.Background(pillBg).Foreground(iconFg))
			col += 2
		}

		hasDot := status == "working" || status == "blocked" || status == "error" || status == "done"
		nameLimit := contentEnd - col
		if hasDot && nameLimit > 3 {
			nameLimit -= 2
			if status == "working" && workAge != "" {
				ageReserve := 1 + runewidth.StringWidth(workAge)
				if nameLimit-ageReserve >= 4 {
					nameLimit -= ageReserve
				} else {
					workAge = ""
				}
			}
		}
		if nameLimit > 0 {
			shownName := name
			if runewidth.StringWidth(shownName) > nameLimit {
				shownName = truncateRunewidth(shownName, nameLimit)
			}
			lb.drawText(col, nameLimit, shownName, baseStyle)
			col += runewidth.StringWidth(shownName)
		}

		if hasDot && col+1 < contentEnd {
			dot, dotCol := StatusDotForWordAt(status, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
			if isActive {
				dotCol = pillFg
			}
			lb.setRune(col+1, dot, tcell.StyleDefault.Background(pillBg).Foreground(dotCol))
			col += 2
			if status == "working" && workAge != "" && col+1+runewidth.StringWidth(workAge) <= contentEnd {
				ageFg := pal.Overlay1
				if isActive {
					ageFg = pillFg
				}
				lb.drawText(col+1, runewidth.StringWidth(workAge), workAge, tcell.StyleDefault.Background(pillBg).Foreground(ageFg))
			}
		}
		if hasDropdown {
			lb.setRune(endCol-2, '▾', baseStyle)
		}
	}
	if geom.TabHasRight && !geom.TabScrollRightRect.Empty() {
		lbl := "▶ "
		if geom.TabScrollRightRect.W >= 3 {
			lbl = " ▶ "
		}
		lb.drawText(geom.TabScrollRightRect.X-area.X, geom.TabScrollRightRect.W, lbl, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	if !geom.NewTabRect.Empty() {
		newTone := ChipIdle
		if geom.IsMobile {
			newTone = ChipPrimaryTonal
		}
		drawHotkeyChipInto(&lb, geom.NewTabRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: newTone}, pal)
	}
	if !geom.TabZoomRect.Empty() {
		glyph := "⤢"
		tone := ChipIdle
		if st.ZenMode {
			glyph = "⤡"
			tone = ChipActive
		}
		drawHotkeyChipInto(&lb, geom.TabZoomRect.X-area.X, HotkeyChip{Label: glyph, HotkeyIdx: -1, Tone: tone}, pal)
	}

	// Persistent Code (Files/Changes) panel toggle button (M3 tonal chip).
	codeLbl, dirtyCount := codeToggleButtonParts(st, compactBtns, swappedBtns)
	if !geom.DrawerButtonRect.Empty() {
		dx := geom.DrawerButtonRect.X - area.X
		dw := geom.DrawerButtonRect.W
		idleBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		stBtn := tcell.StyleDefault.Background(idleBg).Foreground(pal.Subtext0)
		if codeFocused {
			stBtn = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
		} else if geom.DrawerOpen {
			openBg := m3SurfaceBg(pal, pal.Surface1, pal.SecondaryContainer)
			openFg := pal.OnSecondaryContainer
			if openFg == tcell.ColorDefault {
				openFg = pal.Accent
			}
			stBtn = tcell.StyleDefault.Background(openBg).Foreground(openFg).Bold(true)
		} else if dirtyCount > 0 {
			stBtn = tcell.StyleDefault.Background(idleBg).Foreground(pal.Yellow).Bold(true)
		}
		lb.fillRange(dx, dw, " ", stBtn)
		lb.drawText(dx, dw, codeLbl, stBtn)
	}

	// Determine right boundary before whichever panel button sits on the right edge.
	rightLimit := area.W
	if swappedBtns {
		if !geom.InboxButtonRect.Empty() {
			rightLimit = (geom.InboxButtonRect.X - area.X) - 1
		}
	} else if !geom.DrawerButtonRect.Empty() {
		rightLimit = (geom.DrawerButtonRect.X - area.X) - 1
	}

	// Right-aligned git context badge + workspace cwd / machine info (omitted on compact/mobile viewports).
	if !geom.IsMobile {
		minCol := (geom.NewTabRect.X - area.X) + geom.NewTabRect.W + 1
		if !geom.TabZoomRect.Empty() {
			if end := (geom.TabZoomRect.X - area.X) + geom.TabZoomRect.W + 1; end > minCol {
				minCol = end
			}
		}
		if !geom.TabMenuRect.Empty() {
			if end := (geom.TabMenuRect.X - area.X) + geom.TabMenuRect.W + 1; end > minCol {
				minCol = end
			}
		}
		rCursor := rightLimit

		cwdText := ws.Cwd
		if ws.Machine != "" {
			mLbl := state.MaskTargetIP(ws.Machine)
			if cwdText != "" {
				cwdText = mLbl + ":" + cwdText
			} else {
				cwdText = "@" + mLbl
			}
		}

		var gitSummary workspace.GitSummary
		hasGit := false
		if st.WorkspaceGit != nil {
			if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo && g.Branch != "" {
				gitSummary = g
				hasGit = true
			}
		}

		type gitSeg struct {
			text  string
			style tcell.Style
		}
		buildGitSegs := func(maxBrW int, includeAB bool) ([]gitSeg, int) {
			if !hasGit {
				return nil, 0
			}
			br := gitSummary.Branch
			if runewidth.StringWidth(br) > maxBrW {
				br = truncateRunewidth(br, maxBrW)
			}
			segs := []gitSeg{
				{text: br, style: tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true)},
			}
			if gitSummary.DirtyCount > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ±%d", gitSummary.DirtyCount),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true),
				})
			}
			if includeAB && gitSummary.Ahead > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ↑%d", gitSummary.Ahead),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Green),
				})
			}
			if includeAB && gitSummary.Behind > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ↓%d", gitSummary.Behind),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Red),
				})
			}
			totalW := 0
			for _, seg := range segs {
				totalW += runewidth.StringWidth(seg.text)
			}
			return segs, totalW
		}

		gitSegs, gitW := buildGitSegs(20, true)

		// Place cwd on the far right if it fits (alongside git badge when present),
		// falling back to git badge alone when space is tighter.
		if cwdText != "" {
			cw := runewidth.StringWidth(cwdText)
			need := cw + 1
			if gitW > 0 {
				need += gitW + 3 // " · " separator
			}
			if rCursor-need >= minCol {
				cCol := rCursor - cw - 1
				lb.drawText(cCol, cw, cwdText, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
				rCursor = cCol
				if gitW > 0 {
					sepCol := rCursor - 3
					lb.drawText(sepCol, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
					rCursor = sepCol
				}
			}
		}

		if hasGit {
			margin := 0
			if rCursor == rightLimit {
				margin = 1 // 1-col trailing margin when git badge sits at right edge
			}
			avail := rCursor - margin - minCol
			if gitW > avail {
				gitSegs, gitW = buildGitSegs(20, false)
			}
			if gitW > avail && avail >= 8 {
				gitSegs, gitW = buildGitSegs(10, false)
			}
			if gitW > 0 && gitW <= avail {
				x := rCursor - margin - gitW
				for _, seg := range gitSegs {
					sw := runewidth.StringWidth(seg.text)
					lb.drawText(x, sw, seg.text, seg.style)
					x += sw
				}
			}
		}
	}
	lb.flush(screen, area.X, area.Y)
}

func buildDrawerViewModel(st *state.AppState, cfg config.Config, mobile bool, dock PanelDockEdge) DrawerViewModel {
	rowStep := EffectiveListRowStep(cfg, mobile)
	if st == nil {
		return DrawerViewModel{Mobile: mobile, Dock: dock, RowStep: rowStep}
	}
	wsName := ""
	if ws := st.CurrentWorkspace(); ws != nil {
		wsName = ws.Name
	}
	cache := DrawerDetailCacheFor(&st.Drawer)
	d := st.Drawer
	panelMode := EffectiveDrawerPanelMode(st, mobile)
	splitRatio := d.SplitRatio
	if splitRatio < 0.15 || splitRatio > 0.85 {
		splitRatio = 0.55
	}
	return DrawerViewModel{
		PanelMode:           panelMode,
		PanelFocused:        st.IsDrawerFocused(),
		PanelZoomed:         !mobile && st.EffectivePanelZoom() == "drawer",
		SplitRatio:          splitRatio,
		Dock:                dock,
		RowStep:             rowStep,
		Tab:                 DrawerTab(d.Tab),
		Focus:               DrawerFocus(d.Focus),
		Mobile:              mobile,
		ShowDetail:          d.ShowDetail,
		WorkspaceName:       wsName,
		RootDir:             d.RootDir,
		Machine:             d.Machine,
		Loading:             d.Loading,
		Error:               d.Error,
		Filter:              d.Filter,
		IncludeHidden:       d.IncludeHidden,
		FilesTruncated:      d.FilesTruncated,
		TreeEntries:         d.TreeEntries,
		FileSelected:        d.FileSelected,
		FileScroll:          d.FileScroll,
		Preview:             d.Preview,
		PreviewRev:          d.PreviewGen,
		PreviewScroll:       d.PreviewScroll,
		PreviewCursor:       d.PreviewCursor,
		PreviewWrap:         d.EffectivePreviewWrap(mobile),
		PreviewColScroll:    d.PreviewColScroll,
		Repo:                d.Repo,
		ChangeSelected:      d.ChangeSelected,
		ChangeScroll:        d.ChangeScroll,
		ShowStaged:          d.ShowStaged,
		Diff:                d.Diff,
		DiffRev:             d.DiffGen,
		DiffScroll:          d.DiffScroll,
		DiffColScroll:       d.DiffColScroll,
		DiffCursor:          d.DiffCursor,
		DetailCache:         cache,
		HistoryMode:         d.HistoryMode,
		HistoryFilter:       d.HistoryFilter,
		HistoryCommits:      d.HistoryCommits,
		HistoryHasMore:      d.HistoryHasMore,
		HistoryLoading:      d.HistoryLoading,
		HistorySelected:     d.HistorySelected,
		HistoryScroll:       d.HistoryScroll,
		HistoryExpanded:     d.HistoryExpanded,
		HistoryCommitFiles:  d.HistoryCommitFiles,
		HistoryFilesLoading: d.HistoryFilesLoading,
		HistoryRows:         d.HistoryRows(),
		DiffLoading:         d.DiffLoading,
		DiffCommitOID:       d.DiffCommitOID,
		DiffCommitSubject:   d.DiffCommitSubject,
		DiffFileStatus:      d.DiffFileStatus,
	}
}

func renderStatusBar(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, pal config.Palette, km *config.Keymap) {
	area := geom.StatusBarRect
	if area.Empty() {
		return
	}
	geom.StatusModeRect = layout.Rect{}
	geom.StatusShipRect = layout.Rect{}
	geom.StatusKeysRect = layout.Rect{}
	geom.StatusWidgetHits = geom.StatusWidgetHits[:0]
	geom.StatusInboxRect = layout.Rect{}
	geom.StatusNotifRect = layout.Rect{}
	geom.StatusUpdateRect = layout.Rect{}
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	narrow := geom.IsMobile || area.W < 80
	hasVisibleUpdate := st.Update != nil && st.Update.HasUpdate && !st.Update.Skipped
	col := 0
	// Active mode badge (desktop also renders clickable SHIP and KEYS pills right beside it).
	modeBg := pal.Accent
	modeFg := pal.AccentFg
	if modeBg == tcell.ColorDefault {
		modeBg = pal.Surface0
		modeFg = pal.Text
	}
	modeText := ""
	modeUpdateInPill := false
	switch st.Mode {
	case state.ModePrefix:
		modeBg = pal.Accent
		modeFg = pal.AccentFg
		modeText = " PREFIX "
	case state.ModeResize:
		modeBg = pal.Peach
		modeFg = pal.AccentFg
		modeText = " RESIZE "
	case state.ModeCopy:
		modeBg = pal.Yellow
		modeFg = pal.AccentFg
		modeText = " COPY "
	default:
		if st.IsSidebarFocused() {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			if st.NavigateSection == 1 {
				if geom.PanelZoom == "sidebar" {
					modeText = " HERD ZOOM "
				} else {
					modeText = " HERD "
				}
			} else {
				if geom.PanelZoom == "sidebar" {
					modeText = " SPACES ZOOM "
				} else {
					modeText = " SPACES "
				}
			}
		} else if st.IsDrawerFocused() {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			if st.Drawer.Tab == int(DrawerTabChanges) {
				if geom.PanelZoom == "drawer" {
					modeText = " CHANGES ZOOM "
				} else {
					modeText = " CHANGES "
				}
			} else {
				if geom.PanelZoom == "drawer" {
					modeText = " FILES ZOOM "
				} else {
					modeText = " FILES "
				}
			}
		} else if geom.MobileInboxOpen {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			if st.NavigateSection == 1 {
				modeText = " HERD "
			} else {
				modeText = " SPACES "
			}
		} else if geom.PanelZoom != "" {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			if geom.PanelZoom == "sidebar" {
				modeText = " SPACES ZOOM "
			} else {
				modeText = " CODE ZOOM "
			}
		} else if st.ZenMode {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			modeText = " ZEN "
		} else if geom.IsMobile {
			modeText = " SHIP "
			if st.ShipVersion != "" {
				modeText = " SHIP " + st.ShipVersion + " "
			}
			if hasVisibleUpdate {
				modeUpdateInPill = true
			}
		}
	}
	if modeText != "" {
		mw := runewidth.StringWidth(modeText)
		lb.drawText(col, mw, modeText, tcell.StyleDefault.Background(modeBg).Foreground(modeFg).Bold(true))
		if geom.IsMobile && mw > 0 {
			geom.StatusModeRect = layout.Rect{X: area.X + col, Y: area.Y, W: mw, H: 1}
		}
		if modeUpdateInPill {
			updPill := "↑ "
			uw := runewidth.StringWidth(updPill)
			lb.drawText(col+mw, uw, updPill, tcell.StyleDefault.Background(modeBg).Foreground(pal.Yellow).Bold(true))
			geom.StatusUpdateRect = layout.Rect{X: area.X + col + mw, Y: area.Y, W: uw, H: 1}
			mw += uw
		}
		col += mw + 1
	}

	// Dedicated clickable [ SHIP ] quick-menu pill beside [ KEYS ] on desktop.
	if !geom.IsMobile {
		shipLabel := " SHIP "
		sw := runewidth.StringWidth(shipLabel)
		if col+sw < area.W-12 {
			shipBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
			shipFg := pal.Text
			if st.Modal != nil && st.Modal.Kind == state.ModalShipMenu {
				shipBg = pal.Focus
				shipFg = pal.FocusFg
			}
			lb.drawText(col, sw, shipLabel, tcell.StyleDefault.Background(shipBg).Foreground(shipFg).Bold(true))
			geom.StatusShipRect = layout.Rect{X: area.X + col, Y: area.Y, W: sw, H: 1}
			col += sw + 1
		}
	}

	// Dedicated clickable [ KEYS ] chip on the left of the status bar (replaces inline prefix/keybind hints).
	keysLabel := " KEYS "
	kw := runewidth.StringWidth(keysLabel)
	if col+kw < area.W-12 {
		keysBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHigh)
		keysFg := pal.Text
		if st.Modal != nil && st.Modal.Kind == state.ModalHelp {
			keysBg = pal.Focus
			keysFg = pal.FocusFg
		}
		lb.drawText(col, kw, keysLabel, tcell.StyleDefault.Background(keysBg).Foreground(keysFg).Bold(true))
		geom.StatusKeysRect = layout.Rect{X: area.X + col, Y: area.Y, W: kw, H: 1}
		col += kw + 1
	}

	// High-visibility broadcast warning badge whenever active tab is syncing input across >=2 visible panes.
	if tab := st.CurrentTab(); tab != nil && tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		n := tab.Layout.PaneCount()
		syncText := fmt.Sprintf(" SYNC (%d) ", n)
		if narrow {
			syncText = fmt.Sprintf(" ⇄%d ", n)
		}
		sw := runewidth.StringWidth(syncText)
		if col+sw < area.W {
			lb.drawText(col, sw, syncText, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
			col += sw + 1
		}
	}

	// Clickable [✉ N] queued-message badge whenever any pane has held/queued inbound messages.
	if totalQ := st.TotalQueuedCount(); totalQ > 0 {
		inboxText := fmt.Sprintf(" [✉ %d] ", totalQ)
		iw := runewidth.StringWidth(inboxText)
		if col+iw < area.W-4 {
			inboxBg := pal.Yellow
			inboxFg := pal.AccentFg
			if st.Modal != nil && st.Modal.Kind == state.ModalInbox {
				inboxBg = pal.Focus
				inboxFg = pal.FocusFg
			}
			lb.drawText(col, iw, inboxText, tcell.StyleDefault.Background(inboxBg).Foreground(inboxFg).Bold(true))
			geom.StatusInboxRect = layout.Rect{X: area.X + col, Y: area.Y, W: iw, H: 1}
			col += iw + 1
		}
	}

	// Live operational banners only (focused agent OSC 7501 status & unread alerts) —
	// shortcut/prefix hints live cleanly inside the KEYS modal.
	var hint string
	var statusBanner string
	var notifBanner string
	statusCol := pal.Overlay1
	notifCol := pal.Yellow
	_ = km
	if st.Mode == state.ModeNormal {
		if _, _, fp := st.FocusedPane(); fp != nil && fp.TerminalAddr != "" {
			word, _, msg, _ := st.TerminalStatus(fp.TerminalAddr)
			if msg != "" && word != "" {
				statusBanner = fmt.Sprintf("● %s: %s", word, state.MaskTargetIP(msg))
				_, statusCol = StatusDotForWordStyled(word, false, "dots", pal)
			} else if narrow && (word == "blocked" || word == "error" || word == "working") {
				statusBanner = "● " + word
				_, statusCol = StatusDotForWordStyled(word, false, "dots", pal)
			}
		}
		unread := st.UnreadNotificationCount()
		var latestUnread *state.Notification
		for i := range st.Notifications {
			if !st.Notifications[i].Read {
				latestUnread = &st.Notifications[i]
				break
			}
		}
		if latestUnread != nil {
			liveStatus, _, liveMsg := st.NotificationLiveStatus(*latestUnread)
			if liveStatus == "blocked" || liveStatus == "error" {
				notifCol = pal.Red
			}
			termName, _ := st.NotificationLiveNames(*latestUnread)
			summary := latestUnread.Summary
			if termName != "" && liveStatus != "" {
				summary = termName + ": " + liveStatus
				if liveMsg != "" {
					summary += " — " + liveMsg
				}
			}
			summary = state.MaskTargetIP(summary)
			if narrow {
				notifBanner = fmt.Sprintf("● %d alerts", unread)
			} else if unread > 1 {
				notifBanner = fmt.Sprintf("● %s (+%d)", summary, unread-1)
			} else {
				notifBanner = fmt.Sprintf("● %s", summary)
			}
		}
	}

	// Far right: ship X.Y.Z · hc X.Y.Z (clean version/connection status without agent/terminal counts).
	var shipPrefix string
	var updateBadge string
	var shipSep string
	var connLabel string
	connColor := pal.Green
	if narrow {
		if hasVisibleUpdate && !modeUpdateInPill {
			updateBadge = " ↑"
		}
		if st.CoreVersion != "" {
			connLabel = fmt.Sprintf(" hc %s ", st.CoreVersion)
		} else {
			connLabel = " hc "
		}
		if !st.CoreConnected {
			if st.Reconnecting {
				connLabel = fmt.Sprintf(" ◌ #%d ", maxInt(1, st.ReconnectAttempt))
				connColor = pal.Yellow
			} else {
				connLabel = " ✕ off "
				connColor = pal.Red
			}
		}
	} else {
		if st.ShipVersion != "" {
			shipPrefix = " ship " + st.ShipVersion
		}
		if hasVisibleUpdate {
			updateBadge = " ↑" + st.Update.LatestVersion
		}
		if shipPrefix != "" || updateBadge != "" {
			shipSep = "  "
		}
		leadSpace := " "
		if shipSep != "" {
			leadSpace = ""
		}
		if st.CoreVersion != "" {
			connLabel = fmt.Sprintf("%shc %s ", leadSpace, st.CoreVersion)
		} else {
			connLabel = leadSpace + "hc "
		}
		if !st.CoreConnected {
			if st.Reconnecting {
				connLabel = fmt.Sprintf("%shc reconnecting (#%d)… ", leadSpace, maxInt(1, st.ReconnectAttempt))
				connColor = pal.Yellow
			} else {
				connLabel = leadSpace + "hc disconnected "
				connColor = pal.Red
			}
		}
	}
	shipW := runewidth.StringWidth(shipPrefix)
	updW := runewidth.StringWidth(updateBadge)
	sepW := runewidth.StringWidth(shipSep)
	connW := runewidth.StringWidth(connLabel)
	rw := shipW + updW + sepW + connW

	// Persistent 1-click core widget restore/toggle chips on desktop (Spaces, Herd, Files, Changes, Board).
	// Lowest priority: step down full -> short -> icon -> omitted using actual remaining width after SYNC,
	// [✉ N], right-side version/connection status, and minimum unread alert banner room.
	if !geom.IsMobile {
		type chipDef struct {
			kind    state.WidgetKind
			full    string
			short   string
			icon    string
			open    bool
			focused bool
		}
		boardOpen := st.Modal != nil && st.Modal.Kind == state.ModalBoard
		sideOpen := st.SidebarVisible && !st.ZenMode
		sideSplit := EffectiveSidebarPanelMode(st, false) == "split"
		drawOpen := st.Drawer.Open && !st.ZenMode
		drawSplit := EffectiveDrawerPanelMode(st, false) == "split"
		chips := [5]chipDef{
			{
				kind:    state.WidgetSpaces,
				full:    " ▤ Spaces ",
				short:   " ▤S ",
				icon:    " ▤ ",
				open:    sideOpen && (sideSplit || st.SidebarActiveTab == 0),
				focused: st.FocusedDockPane == state.DockSpacesPaneID,
			},
			{
				kind:    state.WidgetHerd,
				full:    " ✦ Herd ",
				short:   " ✦H ",
				icon:    " ✦ ",
				open:    sideOpen && (sideSplit || st.SidebarActiveTab == 1),
				focused: st.FocusedDockPane == state.DockHerdPaneID,
			},
			{
				kind:    state.WidgetFiles,
				full:    " ⊞ Files ",
				short:   " ⊞F ",
				icon:    " ⊞ ",
				open:    drawOpen && (drawSplit || st.Drawer.Tab == int(DrawerTabFiles)),
				focused: st.FocusedDockPane == state.DockFilesPaneID,
			},
			{
				kind:    state.WidgetChanges,
				full:    " ⎇ Changes ",
				short:   " ⎇C ",
				icon:    " ⎇ ",
				open:    drawOpen && (drawSplit || st.Drawer.Tab == int(DrawerTabChanges)),
				focused: st.FocusedDockPane == state.DockChangesPaneID,
			},
			{
				kind:    state.WidgetBoard,
				full:    " ▦ Board ",
				short:   " ▦B ",
				icon:    " ▦ ",
				open:    boardOpen,
				focused: boardOpen,
			},
		}
		notifReserve := 0
		if notifBanner != "" {
			notifReserve = 20
		}
		availForChips := area.W - col - rw - 1 - notifReserve
		tierWidth := func(tier int) int {
			total := 0
			for i, c := range chips {
				if i > 0 {
					total++
				}
				switch tier {
				case 0:
					total += runewidth.StringWidth(c.full)
				case 1:
					total += runewidth.StringWidth(c.short)
				default:
					total += runewidth.StringWidth(c.icon)
				}
			}
			return total
		}
		chosenTier := -1
		minTier := 0
		if area.W < 145 {
			minTier = 1
		}
		if area.W < 90 {
			minTier = 2
		}
		for tier := minTier; tier <= 2; tier++ {
			if tierWidth(tier) <= availForChips {
				chosenTier = tier
				break
			}
		}
		if chosenTier >= 0 {
			for _, c := range chips {
				lbl := c.icon
				if chosenTier == 0 {
					lbl = c.full
				} else if chosenTier == 1 {
					lbl = c.short
				}
				cw := runewidth.StringWidth(lbl)
				cBg := m3SurfaceBg(pal, pal.Surface0, pal.Surface)
				cFg := pal.Overlay1
				bold := false
				if c.focused {
					cBg = pal.Focus
					cFg = pal.FocusFg
					bold = true
				} else if c.open {
					cBg = m3SurfaceBg(pal, pal.Surface1, pal.SurfaceHigh)
					cFg = pal.Text
				}
				stStyle := tcell.StyleDefault.Background(cBg).Foreground(cFg)
				if bold {
					stStyle = stStyle.Bold(true)
				}
				lb.drawText(col, cw, lbl, stStyle)
				geom.StatusWidgetHits = append(geom.StatusWidgetHits, WidgetToggleHit{
					Kind: c.kind,
					Rect: layout.Rect{X: area.X + col, Y: area.Y, W: cw, H: 1},
				})
				col += cw + 1
			}
		}
	}

	avail := area.W - col - rw - 1
	if notifBanner != "" && avail > 0 {
		maxNotif := avail
		if !narrow && maxNotif > 56 {
			maxNotif = 56
		}
		nText := truncateRunewidth(notifBanner, maxNotif)
		nw := runewidth.StringWidth(nText)
		geom.StatusNotifRect = layout.Rect{X: area.X + col, Y: area.Y, W: nw, H: 1}
		lb.drawText(col, nw, nText, tcell.StyleDefault.Background(bg).Foreground(notifCol).Bold(true))
		col += nw
		avail -= nw
		if !narrow && (statusBanner != "" || hint != "") && avail > 3 {
			lb.drawText(col, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			col += 3
			avail -= 3
		}
	}
	if statusBanner != "" && avail > 0 {
		maxBanner := avail
		if !narrow && maxBanner > 64 {
			maxBanner = 64
		}
		bText := truncateRunewidth(statusBanner, maxBanner)
		bw := runewidth.StringWidth(bText)
		lb.drawText(col, bw, bText, tcell.StyleDefault.Background(bg).Foreground(statusCol).Bold(true))
		col += bw
		avail -= bw
		if !narrow && hint != "" && avail > 3 {
			lb.drawText(col, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			col += 3
			avail -= 3
		}
	}
	if avail > 0 && hint != "" {
		lb.drawText(col, avail, hint, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	if area.W-rw >= col {
		rx := area.W - rw
		updStart := rx
		if shipW > 0 {
			lb.drawText(rx, shipW, shipPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
			rx += shipW
		}
		if updW > 0 {
			lb.drawText(rx, updW, updateBadge, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
			rx += updW
			geom.StatusUpdateRect = layout.Rect{X: area.X + updStart, Y: area.Y, W: shipW + updW, H: 1}
		}
		if sepW > 0 {
			lb.drawText(rx, sepW, shipSep, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			rx += sepW
		}
		lb.drawText(rx, connW, connLabel, tcell.StyleDefault.Background(bg).Foreground(connColor))
	}
	lb.flush(screen, area.X, area.Y)
}

func renderDiagnostic(screen tcell.Screen, area layout.Rect, msg string, pal config.Palette) layout.Rect {
	if area.Empty() {
		return layout.Rect{}
	}
	text := " config: " + msg + " "
	w := runewidth.StringWidth(text)
	if w > area.W {
		w = area.W
	}
	if w <= 0 {
		return layout.Rect{}
	}
	x := area.X + area.W - w
	drawText(screen, x, area.Y, w, text, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
	return layout.Rect{X: x, Y: area.Y, W: w, H: 1}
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
	if isASCII(s) {
		for i := 0; i < len(s); i++ {
			b := s[i]
			if b < 0x20 || b == 0x7f {
				continue
			}
			if col+1 > maxW {
				return
			}
			screen.Put(x+col, y, asciiStrings[b], style)
			col++
		}
		return
	}
	rest := s
	state := -1
	for len(rest) > 0 {
		var g string
		g, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		rw := runewidth.StringWidth(g)
		if rw <= 0 {
			continue
		}
		if col+rw > maxW {
			if maxW >= 1 && col < maxW {
				screen.Put(x+maxW-1, y, "…", style)
			}
			return
		}
		_, putW := screen.Put(x+col, y, g, style)
		if putW < 1 {
			putW = 1
		}
		for k := putW; k < rw; k++ {
			screen.Put(x+col+k, y, " ", style)
		}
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
