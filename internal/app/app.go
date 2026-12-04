package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/update"
	"github.com/jmmaranan/ship-herdr/internal/vt"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// Options configures an App instance.
type Options struct {
	Version        string
	Session        string
	Socket         string
	ControlSocket  string
	Takeover       bool
	HCBinary       string
	ExtraEnv       []string
	ConfigPath     string
	ThemeOverride  string
	LayoutOverride string
	InitialCwd     string
	HostDisplay    hc.Display
}

type sentResizeRecord struct {
	cols int
	rows int
	at   time.Time
}

const (
	sentResizeTTL           = 2 * time.Second
	maxRecentResizes        = 8
	maxHotBackgroundPanes   = 4
	idleBackgroundPaneTTL   = 2 * time.Minute
	minFreeOSMemoryInterval = 30 * time.Second
)

type paneRuntime struct {
	paneID           layout.PaneID
	addr             string
	vt               *vt.PaneVT
	stream           *hc.Stream
	attaching        bool
	attachGen        uint64
	focused          bool
	lastViewedAt     time.Time
	cols             int                // ship's local pane viewport columns
	rows             int                // ship's local pane viewport rows
	ptyCols          int                // authoritative PTY columns reported by herdr-core
	ptyRows          int                // authoritative PTY rows reported by herdr-core
	recentResizes    []sentResizeRecord // recent Resize dimensions requested by ship on this stream
	ownedByOther     bool               // true if another viewer (e.g. herdr-app) resized this PTY
	last2048Cols     int                // last Mode 2048 in-band resize cols sent via AutomaticInput
	last2048Rows     int                // last Mode 2048 in-band resize rows sent via AutomaticInput
	lastDisplayFacts hc.Display         // last Display facts sent via Attach or FACTS frame
	lastTouchSec     atomic.Int64
	resizeFreezeWake chan struct{} // signals readStreamLoop to arm fallback unfreeze timer
	resizeMu         sync.Mutex    // serializes vt.Resize calls outside App.runtimesMu to prevent stale-dim rewinds

	// Serialized FIFO sender for per-pane stream control frames (Focus, Resize, AutomaticInput).
	ctrlMu      sync.Mutex
	ctrlQueue   []func()
	ctrlRunning bool
}

func (rt *paneRuntime) recordSentResize(cols, rows int, now time.Time) {
	if rt == nil {
		return
	}
	cutoff := now.Add(-sentResizeTTL)
	dst := rt.recentResizes[:0]
	for _, rec := range rt.recentResizes {
		if rec.at.After(cutoff) {
			dst = append(dst, rec)
		}
	}
	dst = append(dst, sentResizeRecord{cols: cols, rows: rows, at: now})
	if len(dst) > maxRecentResizes {
		dst = dst[len(dst)-maxRecentResizes:]
	}
	rt.recentResizes = dst
}

func (rt *paneRuntime) matchSentResize(cols, rows int, now time.Time) bool {
	return rt.matchSentResizeWithin(cols, rows, now, sentResizeTTL)
}

func (rt *paneRuntime) matchSentResizeWithin(cols, rows int, now time.Time, window time.Duration) bool {
	if rt == nil || len(rt.recentResizes) == 0 {
		return false
	}
	cutoff := now.Add(-sentResizeTTL)
	winCutoff := now.Add(-window)
	dst := rt.recentResizes[:0]
	matched := false
	for _, rec := range rt.recentResizes {
		if rec.at.After(cutoff) {
			dst = append(dst, rec)
			if rec.cols == cols && rec.rows == rows && rec.at.After(winCutoff) {
				matched = true
			}
		}
	}
	rt.recentResizes = dst
	return matched
}

func (rt *paneRuntime) notifyFreezeArmed() {
	if rt == nil || rt.resizeFreezeWake == nil {
		return
	}
	select {
	case rt.resizeFreezeWake <- struct{}{}:
	default:
	}
}

func (rt *paneRuntime) enqueueStreamOp(fn func()) {
	if rt == nil || fn == nil {
		return
	}
	rt.ctrlMu.Lock()
	rt.ctrlQueue = append(rt.ctrlQueue, fn)
	if rt.ctrlRunning {
		rt.ctrlMu.Unlock()
		return
	}
	rt.ctrlRunning = true
	rt.ctrlMu.Unlock()
	go func() {
		for {
			rt.ctrlMu.Lock()
			if len(rt.ctrlQueue) == 0 {
				rt.ctrlRunning = false
				rt.ctrlMu.Unlock()
				return
			}
			op := rt.ctrlQueue[0]
			rt.ctrlQueue[0] = nil
			rt.ctrlQueue = rt.ctrlQueue[1:]
			if len(rt.ctrlQueue) == 0 {
				rt.ctrlQueue = nil
			}
			rt.ctrlMu.Unlock()
			op()
		}
	}()
}

type mouseDragKind int

const (
	dragNone mouseDragKind = iota
	dragSidebarWidth
	dragSidebarHeight
	dragSidebarDivider
	dragDrawerWidth
	dragDrawerHeight
	dragDrawerDivider
	dragDrawerHScroll
	dragSplitBorder
	dragPaneSelect
	dragMobileTouchScroll
	dragTabReorder
	dragSpaceWorkspaceReorder
	dragSpaceTabReorder
	dragCancelled
)

type mouseSelectMode int

const (
	selectChar mouseSelectMode = iota
	selectWord
	selectLine
)

type mouseDragState struct {
	kind         mouseDragKind
	splitPath    []bool
	splitDir     layout.SplitDir
	splitArea    layout.Rect
	paneID       layout.PaneID
	paneInner    layout.Rect
	startRow     int
	startCol     int
	lastRow      int
	lastCol      int
	touchTarget  string
	selectMode   mouseSelectMode
	wordStartCol int
	wordEndCol   int
	wsID         string
	tabID        string
	dragMachine  string
	moved        bool
}

// App is the top-level controller bridging tcell, herdr-core, PaneVT, and the UI renderer.
type App struct {
	opts     Options
	screen   tcell.Screen
	clientMu sync.RWMutex
	client   *hc.Client
	evSub    *hc.EventStream
	state    *state.AppState
	cfg      config.Config
	keymap   *config.Keymap
	palette  config.Palette
	geom     ui.ViewGeometry

	runtimesMu sync.RWMutex
	runtimes   map[layout.PaneID]*paneRuntime

	// Shared label sync & live adoption tracking (UI loop goroutine only).
	herdrAppDocs          map[string]json.RawMessage
	lookedTurn            map[string]uint64
	writtenSeen           map[string]uint64
	writtenWhere          map[string]string
	closingAddrs          map[string]bool
	detachingAddrs        map[string]int
	windowFocused         bool
	installedAgents       map[string]map[string]bool
	lastAlertAt           map[string]time.Time
	alertFn               func(mode string, bell bool, screen tcell.Screen, title, body string)
	openURLFn             func(rawURL string) error
	openPathFn            func(absPath string) error
	gitExecFn             func(machine string) workspace.Executor
	updateCheckFn         func(context.Context, update.CheckOptions) (*update.Result, error)
	updateCachePath       string
	updatePopupShownVer   string
	updateCheckInterval   time.Duration
	lastUpdateCheckAt     time.Time
	lastInputAt           time.Time
	lastGCFreeAt          time.Time
	batchingKeys          bool
	pendingKeyBuf         []byte
	omarchyThemeSig       string
	hostDisplayOmarchySig string     // Omarchy signature active when hostDisplay was last probed/refreshed
	hostDisplay           hc.Display // outer terminal display facts probed at startup (fallback for "terminal" theme + cell px)
	displayFacts          hc.Display // current effective Display facts reported to herdr-core (guarded by runtimesMu)
	gitCtx                *gitContextTracker
	startedAt             time.Time
	ctrlMu                sync.Mutex
	ctrlServer            *control.Server
	ctrlSockPath          string
	ctrlCancel            context.CancelFunc
	ctrlDone              chan struct{}
	ctrlStopped           bool

	runCtxMu  sync.RWMutex
	runCtx    context.Context
	runCancel context.CancelFunc

	postMu     sync.Mutex
	postQueue  []func()
	postClosed bool
	postWake   chan struct{}

	renderWake        chan struct{}
	resizeWake        chan struct{}
	dirty             atomic.Bool
	reconnecting      atomic.Bool
	persistInFlight   bool
	quit              bool
	prefixPrevMode    state.InputMode
	drag              mouseDragState
	lastClickAt       time.Time
	lastClickPane     layout.PaneID
	lastClickRow      int
	lastClickCol      int
	lastClickCount    int
	modalMouseDown    bool
	modalDragActive   bool
	modalDragModal    *state.ModalState
	modalDragLastY    int
	modalDragMoved    bool
	modalDragHitIdx   int
	modalDragHitAddr  string
	snoozeTimer       *time.Timer
	snoozeTimerDue    time.Time
	snoozeTimerGen    uint64
	pasteBuf          strings.Builder
	inPaste           bool
	lastSaveAt        time.Time
	paneCache         ui.PaneRenderCache
	failedFirstTasks  map[string]string
	outputWatches     map[string]outputWatchEntry
	outputWatchSeq    uint64
	pendingSquadPanes []state.SquadPaneSpec
}

type outputWatchEntry struct {
	id      uint64
	pattern string
	cancel  context.CancelFunc
}

// PaneRenderCache exposes the single-writer TUI loop's pane surface cache to ui.RenderPanesAt.
func (a *App) PaneRenderCache() *ui.PaneRenderCache {
	return &a.paneCache
}

func normalizeLayoutOverride(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "auto", "desktop", "mobile":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

// New creates a configured App using the supplied tcell.Screen and connected hc.Client.
func New(screen tcell.Screen, client *hc.Client, opts Options) *App {
	cfg, km, diags := config.Load(opts.ConfigPath)
	if opts.ThemeOverride != "" {
		cfg.Theme = opts.ThemeOverride
	}
	if lm := normalizeLayoutOverride(opts.LayoutOverride); lm != "" {
		cfg.LayoutMode = lm
	}
	st := state.NewAppState()
	st.ShipVersion = strings.TrimSpace(opts.Version)
	st.LayoutMode = cfg.LayoutMode
	st.PanelOrientation = cfg.PanelOrientation
	st.PanelSwapped = cfg.PanelSwapped
	st.SidebarVisible = cfg.SidebarVisible
	st.SidebarPanelMode = cfg.SidebarPanelMode
	st.SidebarWidth = cfg.SidebarWidth
	st.SidebarHeight = cfg.SidebarHeight
	st.SidebarSplitRatio = cfg.SidebarSplitRatio
	st.SidebarGroupBy = cfg.SidebarGroupBy
	st.SidebarSortBy = cfg.SidebarSortBy
	st.SidebarSortDir = cfg.SidebarSortDir
	st.SidebarAttentionOnly = cfg.SidebarAttentionOnly
	st.Drawer.PanelMode = cfg.DrawerPanelMode
	st.Drawer.Width = cfg.DrawerWidth
	st.Drawer.Height = cfg.DrawerHeight
	st.Drawer.SplitRatio = cfg.DrawerSplitRatio
	st.TabBarVisible = cfg.ShowTabBar
	st.StatusBarVisible = cfg.ShowStatusBar
	if len(diags) > 0 {
		st.ConfigDiagnostic = strings.Join(diags, "; ")
	}
	if client != nil {
		h := client.Hello()
		st.CoreInfo = h.Core
		st.CoreVersion = h.Version
		st.CoreConnected = true
	}
	if opts.InitialCwd == "" {
		opts.InitialCwd, _ = os.Getwd()
	}

	pal := config.PaletteForConfig(cfg)
	hostDisp := cloneDisplay(opts.HostDisplay)
	initOmarchySig := config.OmarchyThemeSignature()
	initFacts := DisplayFactsForPalette(pal, hostDisp)

	return &App{
		opts:                  opts,
		screen:                screen,
		client:                client,
		state:                 st,
		cfg:                   cfg,
		keymap:                km,
		palette:               pal,
		hostDisplay:           hostDisp,
		hostDisplayOmarchySig: initOmarchySig,
		displayFacts:          initFacts,
		runtimes:              make(map[layout.PaneID]*paneRuntime),
		herdrAppDocs:          make(map[string]json.RawMessage),
		lookedTurn:            make(map[string]uint64),
		writtenSeen:           make(map[string]uint64),
		writtenWhere:          make(map[string]string),
		closingAddrs:          make(map[string]bool),
		detachingAddrs:        make(map[string]int),
		windowFocused:         true,
		installedAgents:       make(map[string]map[string]bool),
		lastAlertAt:           make(map[string]time.Time),
		alertFn:               ui.SendHostAlert,
		openURLFn:             defaultOpenURL,
		openPathFn:            defaultOpenPath,
		omarchyThemeSig:       initOmarchySig,
		startedAt:             time.Now(),
		postWake:              make(chan struct{}, 1),
		renderWake:            make(chan struct{}, 1),
		resizeWake:            make(chan struct{}, 1),
		failedFirstTasks:      make(map[string]string),
		outputWatches:         make(map[string]outputWatchEntry),
	}
}

func (a *App) bgCtx() context.Context {
	a.runCtxMu.RLock()
	ctx := a.runCtx
	a.runCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (a *App) currentClient() *hc.Client {
	a.clientMu.RLock()
	c := a.client
	a.clientMu.RUnlock()
	return c
}

func (a *App) setClient(c *hc.Client) {
	a.clientMu.Lock()
	a.client = c
	a.clientMu.Unlock()
}

// CloseClient closes whichever herdr-core client is currently active (including after reconnects).
func (a *App) CloseClient() {
	if c := a.currentClient(); c != nil {
		_ = c.Close()
	}
}

// PaneVT implements ui.VTProvider.
func (a *App) PaneVT(id layout.PaneID) *vt.PaneVT {
	a.runtimesMu.RLock()
	var pvt *vt.PaneVT
	if rt := a.runtimes[id]; rt != nil {
		pvt = rt.vt
	}
	a.runtimesMu.RUnlock()
	return pvt
}

// State returns the underlying AppState (useful for tests).
func (a *App) State() *state.AppState {
	return a.state
}

// Run bootstraps state from herdr-core and executes the main event loop until detach/quit.
func (a *App) Run(ctx context.Context) error {
	runCtx, runCancel := context.WithCancel(ctx)
	a.runCtxMu.Lock()
	a.runCtx = runCtx
	a.runCancel = runCancel
	a.runCtxMu.Unlock()
	defer runCancel()

	if a.cfg.Mouse {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	a.screen.EnablePaste()
	a.screen.EnableFocus()

	if err := a.bootstrap(runCtx); err != nil {
		return err
	}
	a.startControlServer(runCtx)
	defer a.shutdown()

	// Forward tcell events into the main loop channel.
	tcellEvents := make(chan tcell.Event, 128)
	stopPoll := make(chan struct{})
	go a.screen.ChannelEvents(tcellEvents, stopPoll)
	defer close(stopPoll)

	// Start event stream forwarder.
	if a.evSub != nil {
		go a.watchCoreEvents(runCtx, a.evSub)
	}

	// Render initial frame, attach visible panes, and sync shared labels.
	a.recomputeAndSync(runCtx)
	a.syncWhereLabels()
	a.renderNow()
	a.startBackgroundUpdateCheck(runCtx)

	const minFrameInterval = 4 * time.Millisecond
	lastRender := time.Now()
	renderTimer := time.NewTimer(time.Hour)
	if !renderTimer.Stop() {
		select {
		case <-renderTimer.C:
		default:
		}
	}
	defer renderTimer.Stop()
	timerActive := false

	const (
		resizeDebounceInterval          = 50 * time.Millisecond
		resizeLiveDragMaxDelay          = 65 * time.Millisecond
		unfocusedResizeDebounceInterval = 140 * time.Millisecond
	)
	resizeTimer := time.NewTimer(time.Hour)
	if !resizeTimer.Stop() {
		select {
		case <-resizeTimer.C:
		default:
		}
	}
	defer resizeTimer.Stop()
	var resizeTimerC <-chan time.Time
	var resizeBurstStart time.Time
	armResizeTimer := func() {
		if !resizeTimer.Stop() {
			select {
			case <-resizeTimer.C:
			default:
			}
		}
		now := time.Now()
		delay := resizeDebounceInterval
		if !a.windowFocused {
			// Yield briefly when unfocused so a focused sibling viewer (e.g. herdr-app)
			// sharing the same terminal claims resize ownership first via EventTerminalResized.
			delay = unfocusedResizeDebounceInterval
			resizeBurstStart = time.Time{}
		} else {
			// Bound continuous drag latency so both split-border and WM drags reflow live
			// while holding the mouse button rather than waiting until full release.
			if resizeBurstStart.IsZero() {
				resizeBurstStart = now
			}
			if rem := resizeLiveDragMaxDelay - now.Sub(resizeBurstStart); rem < delay {
				delay = rem
			}
			if delay < time.Millisecond {
				delay = time.Millisecond
			}
		}
		resizeTimer.Reset(delay)
		resizeTimerC = resizeTimer.C
	}

	flushRender := func() {
		if !a.dirty.Swap(false) {
			return
		}
		a.renderNow()
		lastRender = time.Now()
	}
	scheduleRender := func() {
		if !a.dirty.Load() {
			return
		}
		elapsed := time.Since(lastRender)
		if elapsed >= minFrameInterval {
			if timerActive {
				if !renderTimer.Stop() {
					select {
					case <-renderTimer.C:
					default:
					}
				}
				timerActive = false
			}
			flushRender()
			return
		}
		if !timerActive {
			renderTimer.Reset(minFrameInterval - elapsed)
			timerActive = true
		}
	}

	// Arm the 100ms spinner ticker only while at least one terminal is actively working
	// so idle sessions incur zero 10Hz wakeups.
	spinnerTicker := time.NewTicker(100 * time.Millisecond)
	spinnerActive := false
	syncSpinner := func() {
		want := a.cfg.AnimateSpinner && a.state.HasWorkingTerminal()
		if want && !spinnerActive {
			spinnerTicker.Reset(100 * time.Millisecond)
			spinnerActive = true
		} else if !want && spinnerActive {
			spinnerTicker.Stop()
			spinnerActive = false
		}
	}
	if a.cfg.AnimateSpinner && a.state.HasWorkingTerminal() {
		spinnerActive = true
	} else {
		spinnerTicker.Stop()
	}
	defer spinnerTicker.Stop()

	elapsedTicker := time.NewTicker(time.Second)
	defer elapsedTicker.Stop()
	elapsedTicks := 0
	spinnerTicks := 0
	persistTicker := time.NewTicker(600 * time.Millisecond)
	defer persistTicker.Stop()
	gitTicker := time.NewTicker(10 * time.Second)
	defer gitTicker.Stop()
	updateTicker := time.NewTicker(a.effectiveUpdateCheckInterval())
	defer updateTicker.Stop()

	for !a.quit {
		select {
		case <-runCtx.Done():
			a.quit = true
		case ev, ok := <-tcellEvents:
			if !ok {
				return nil
			}
			a.batchingKeys = true
			if a.handleTcellEvent(runCtx, ev) {
				a.markDirty()
			}
			// Drain immediately queued input events (e.g. fast key repeats or mobile swipe/autocorrect
			// bursts) before rendering so consecutive forwarded keystrokes coalesce into one SendInput.
			for drain := 0; drain < 64 && !a.quit; drain++ {
				select {
				case nextEv, ok := <-tcellEvents:
					if !ok {
						a.batchingKeys = false
						_ = a.flushPendingKeys()
						return nil
					}
					if a.handleTcellEvent(runCtx, nextEv) {
						a.markDirty()
					}
				default:
					drain = 64
				}
			}
			a.batchingKeys = false
			if a.flushPendingKeys() {
				a.markDirty()
			}
			syncSpinner()
			scheduleRender()
		case <-a.postWake:
			for drain := 0; drain < 32 && !a.quit; drain++ {
				fn, ok := a.popAction()
				if !ok {
					break
				}
				if fn != nil {
					fn()
				}
			}
			syncSpinner()
			scheduleRender()
		case <-a.renderWake:
			syncSpinner()
			scheduleRender()
		case <-renderTimer.C:
			timerActive = false
			flushRender()
		case <-a.resizeWake:
			armResizeTimer()
		case <-resizeTimerC:
			resizeTimerC = nil
			resizeBurstStart = time.Time{}
			a.recomputeAndSync(runCtx)
			a.markDirty()
			scheduleRender()
		case <-spinnerTicker.C:
			if a.cfg.AnimateSpinner && a.state.HasWorkingTerminal() {
				spinnerTicks++
				// Pause 10Hz spinner repaints during active typing bursts so SSH/mobile links
				// prioritize keystroke echoes, and throttle hidden-sidebar mobile spinners to ~3Hz.
				if time.Since(a.lastInputAt) < 350*time.Millisecond {
					break
				}
				if a.geom.IsMobile && !a.geom.MobileInboxOpen && spinnerTicks%3 != 0 {
					break
				}
				a.markDirty()
			} else {
				syncSpinner()
			}
		case <-elapsedTicker.C:
			elapsedTicks++
			if config.IsDynamicOmarchyTheme(a.cfg.Theme) || (a.cfg.Theme == "terminal" && a.omarchyThemeSig != "") {
				omarchyEvery := 15
				if a.omarchyThemeSig != "" {
					omarchyEvery = 3
				}
				if elapsedTicks%omarchyEvery == 0 && a.checkOmarchyThemeReload() {
					a.markDirty()
				}
			}
			if a.windowFocused && a.state.SidebarVisible && len(a.state.Terminals) > 0 {
				if a.needsFrequentElapsedTick() || elapsedTicks%15 == 0 {
					a.markDirty()
				}
			}
			if elapsedTicks%15 == 0 {
				a.evictIdleBackgroundRuntimes(time.Now())
			}
		case <-persistTicker.C:
			if a.state.StateDirty && !a.persistInFlight && time.Since(a.lastSaveAt) >= 500*time.Millisecond {
				if c := a.currentClient(); c != nil {
					a.state.StateDirty = false
					a.persistInFlight = true
					a.lastSaveAt = time.Now()
					doc := a.state.ExportDoc()
					ver := a.state.DocVersion
					go a.persistDoc(runCtx, c, doc, ver)
				}
			}
		case <-gitTicker.C:
			a.refreshGitContextTick()
		case <-updateTicker.C:
			a.maybeBackgroundUpdateCheck(runCtx, false)
		}
	}

	// Cancel Run-scoped background goroutines before final synchronous detach save.
	a.stopSnoozeTimer()
	runCancel()

	// Final best-effort layout save before detaching (synchronous — main loop has exited).
	// Also save if an async persistDoc was in flight when runCancel aborted it.
	if a.state.StateDirty || a.persistInFlight {
		saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		a.persistDocSync(saveCtx)
		cancel()
	}
	return nil
}

func (a *App) needsFrequentElapsedTick() bool {
	if a.state.HasWorkingTerminal() {
		return true
	}
	nowMs := uint64(time.Now().UnixMilli())
	for _, t := range a.state.Terminals {
		if t == nil || !t.IsLive() || t.StatusMs == nil {
			continue
		}
		if nowMs >= *t.StatusMs && nowMs-*t.StatusMs < 60_000 {
			return true
		}
	}
	return false
}

func (a *App) bootstrap(ctx context.Context) error {
	c := a.currentClient()
	if c == nil {
		return nil
	}

	// Subscribe first (per herdr-core docs: subscribe before doc.get so no changes are missed).
	sub, err := c.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		return fmt.Errorf("events.subscribe: %w", err)
	}
	a.evSub = sub
	a.state.EventSeq = sub.Initial.Seq

	// Load persisted layout documents: ship-herdr + herdr-app (local & remote machines).
	docRes, err := c.DocGet(ctx, state.DocName, "")
	if err == nil {
		a.state.DocVersion = docRes.Version
	}

	// Fetch machines & templates (non-fatal if empty/unavailable).
	if machines, err := c.ListMachines(ctx); err == nil {
		a.state.Machines = machines
	}
	if templates, err := c.ListTemplates(ctx); err == nil {
		a.state.Templates = templates
	}

	// Read herdr-app layout documents (read-only) so space names, tab names, tab order,
	// and split trees created in herdr-app are inherited seamlessly.
	herdrAppDocs := a.fetchAllHerdrAppDocs(ctx, c, a.state.Machines)
	a.herdrAppDocs = herdrAppDocs

	// Reconcile persisted workspaces, herdr-app docs, and live core terminals.
	a.state.RestoreAndReconcileWithHerdrApp(docRes.Value, herdrAppDocs, sub.Initial.Terminals)
	focusedAddr := ""
	if a.windowFocused {
		if _, _, fp := a.state.FocusedPane(); fp != nil {
			focusedAddr = fp.TerminalAddr
		}
	}
	a.state.SyncNotificationsFromLiveTerminals(focusedAddr)

	// If no live terminals / workspaces exist, spawn an initial workspace shell.
	if len(a.state.Workspaces) == 0 {
		w, h := a.screen.Size()
		cols, rows := a.defaultPaneSize(w, h)
		spaceID := a.state.NewSharedSpaceID("")
		tabID := a.state.NewSharedTabID("")
		term, err := a.spawnTerminalFor(ctx, a.opts.InitialCwd, "", spaceID, tabID, nil, "", cols, rows)
		if err != nil {
			return fmt.Errorf("start initial terminal: %w", err)
		}
		ws, tab, _ := a.state.AddWorkspace(filepath.Base(a.opts.InitialCwd), a.opts.InitialCwd, "", term.Address)
		if ws != nil {
			ws.SourceSpaceID = spaceID
		}
		if tab != nil {
			tab.SourceTabID = tabID
		}
	}
	return nil
}

func (a *App) fetchAllHerdrAppDocs(ctx context.Context, c *hc.Client, machines []hc.MachineView) map[string]json.RawMessage {
	docs := make(map[string]json.RawMessage)
	if c == nil {
		return docs
	}
	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	haLocal, err := c.DocGet(lctx, state.HerdrAppDocName, "")
	cancel()
	if err == nil && len(haLocal.Value) > 0 && string(haLocal.Value) != "null" {
		docs[""] = haLocal.Value
	}
	for _, mc := range machines {
		if mc.Name == "" {
			continue
		}
		mctx, mcancel := context.WithTimeout(ctx, 2*time.Second)
		haRemote, err := c.DocGet(mctx, state.HerdrAppDocName, mc.Name)
		mcancel()
		if err == nil && len(haRemote.Value) > 0 && string(haRemote.Value) != "null" {
			docs[mc.Name] = haRemote.Value
		}
	}
	return docs
}

func (a *App) defaultPaneSize(w, h int) (cols, rows int) {
	cols = w
	if !ui.IsMobileViewport(w, h, a.state.LayoutMode) && a.state.SidebarVisible && w >= 36 {
		cols -= a.state.SidebarWidth
	}
	rows = h
	if a.state.TabBarVisible {
		rows--
	}
	if a.state.StatusBarVisible {
		rows--
	}
	if cols < 20 {
		cols = 80
	}
	if rows < 5 {
		rows = 24
	}
	return cols, rows
}

func (a *App) shutdown() {
	a.runCtxMu.Lock()
	runCancel := a.runCancel
	a.runCancel = nil
	a.runCtxMu.Unlock()
	if runCancel != nil {
		runCancel()
	}

	a.postMu.Lock()
	a.postClosed = true
	a.postQueue = nil
	a.postMu.Unlock()

	a.ctrlMu.Lock()
	a.ctrlStopped = true
	ctrlCancel := a.ctrlCancel
	ctrlDone := a.ctrlDone
	a.ctrlCancel = nil
	a.ctrlDone = nil
	a.ctrlMu.Unlock()
	if ctrlCancel != nil {
		ctrlCancel()
	}
	if ctrlDone != nil {
		<-ctrlDone
	}
	a.ctrlMu.Lock()
	srv := a.ctrlServer
	a.ctrlServer = nil
	a.ctrlSockPath = ""
	a.ctrlMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	a.runtimesMu.Lock()
	closingRts := make([]*paneRuntime, 0, len(a.runtimes))
	for id, rt := range a.runtimes {
		closingRts = append(closingRts, rt)
		delete(a.runtimes, id)
	}
	a.runtimesMu.Unlock()
	for _, rt := range closingRts {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
	}
	a.paneCache.Clear()
	if a.evSub != nil {
		_ = a.evSub.Close()
	}
}

func (a *App) post(fn func()) {
	if fn == nil {
		return
	}
	a.postMu.Lock()
	if a.postClosed {
		a.postMu.Unlock()
		return
	}
	a.postQueue = append(a.postQueue, fn)
	a.postMu.Unlock()
	select {
	case a.postWake <- struct{}{}:
	default:
	}
}

func (a *App) popAction() (func(), bool) {
	a.postMu.Lock()
	if len(a.postQueue) == 0 {
		a.postMu.Unlock()
		return nil, false
	}
	fn := a.postQueue[0]
	a.postQueue[0] = nil
	a.postQueue = a.postQueue[1:]
	more := len(a.postQueue) > 0
	if !more {
		a.postQueue = nil
	}
	a.postMu.Unlock()
	if more {
		select {
		case a.postWake <- struct{}{}:
		default:
		}
	}
	return fn, true
}

func (a *App) markDirty() {
	a.dirty.Store(true)
	select {
	case a.renderWake <- struct{}{}:
	default:
	}
}

func (a *App) scheduleDebouncedResize() {
	select {
	case a.resizeWake <- struct{}{}:
	default:
	}
}

func (a *App) renderNow() {
	a.geom = ui.Render(a.screen, a.state, a, a.cfg, a.palette, a.keymap, time.Now())
	if m := a.state.Modal; m != nil && m.Kind == state.ModalBoard {
		for ci := 0; ci < 4; ci++ {
			if m.BoardSelAddr[ci] == "" && a.geom.Modal.BoardShownAddr[ci] != "" {
				m.BoardSelAddr[ci] = a.geom.Modal.BoardShownAddr[ci]
			}
		}
	}
}

// recomputeLayoutGeometry updates a.geom for the current screen size without pushing PTY Resize RPCs
// (used during live mouse border drags so borders track at 60fps and send one Resize on mouse-up).
func (a *App) recomputeLayoutGeometry() {
	prevGeom := a.geom
	w, h := a.screen.Size()
	a.geom = ui.ComputeGeometryWithConfig(w, h, a.state, a.cfg)
	if !a.geom.IsMobile && a.state.MobileInboxOpen {
		a.state.MobileInboxOpen = false
		if a.state.Mode == state.ModeNavigate {
			a.state.Mode = state.ModeNormal
		}
		a.geom = ui.ComputeGeometryWithConfig(w, h, a.state, a.cfg)
	}
	// Preserve hit rects populated during Render until the next frame redraws
	// so rapid clicks right after a layout recompute never miss the status bar, rails, or mobile nav.
	if !a.geom.StatusBarRect.Empty() && a.geom.StatusBarRect == prevGeom.StatusBarRect {
		a.geom.StatusModeRect = prevGeom.StatusModeRect
		a.geom.StatusKeysRect = prevGeom.StatusKeysRect
		a.geom.StatusNotifRect = prevGeom.StatusNotifRect
		a.geom.StatusUpdateRect = prevGeom.StatusUpdateRect
	}
	if !a.geom.MobileNavRect.Empty() && a.geom.MobileNavRect == prevGeom.MobileNavRect {
		a.geom.MobileNavButtons = prevGeom.MobileNavButtons
	}
	if !a.geom.MobileActionBarRect.Empty() && a.geom.MobileActionBarRect == prevGeom.MobileActionBarRect {
		a.geom.MobileActionButtons = prevGeom.MobileActionButtons
	}
	if !a.geom.NavRailRect.Empty() && a.geom.NavRailRect == prevGeom.NavRailRect {
		a.geom.NavRailButtons = prevGeom.NavRailButtons
	}
	if !a.geom.CodeRailRect.Empty() && a.geom.CodeRailRect == prevGeom.CodeRailRect {
		a.geom.CodeRailButtons = prevGeom.CodeRailButtons
	}
	a.scheduleSnoozeWake()
}

// recomputeAndSync updates geometry, ensures all visible panes are attached, and syncs PTY sizes/focus.
func (a *App) recomputeAndSync(ctx context.Context) {
	prevVisible := make(map[layout.PaneID]struct{}, len(a.geom.Panes))
	for _, pr := range a.geom.Panes {
		prevVisible[pr.ID] = struct{}{}
	}
	a.recomputeLayoutGeometry()
	a.syncDrawerWorkspace(ctx)
	a.maybeRefreshActiveGitContext(false)
	tab := a.state.CurrentTab()
	if tab == nil {
		return
	}

	visible := make(map[layout.PaneID]struct{}, len(a.geom.Panes))
	for _, pr := range a.geom.Panes {
		visible[pr.ID] = struct{}{}
	}

	// Iterate in deterministic slice order so side-by-side panes sync in consistent order.
	for _, pr := range a.geom.Panes {
		pane := tab.Panes[pr.ID]
		if pane == nil || pane.TerminalAddr == "" {
			continue
		}
		cols := maxInt(1, pr.Inner.W)
		rows := maxInt(1, pr.Inner.H)
		paneFocused := a.windowFocused && pr.IsFocused && a.state.Mode != state.ModeNavigate && a.state.Mode != state.ModeDrawer
		// Allow pushing viewport resizes for all visible panes whenever our OS window is focused
		// (including right when Spaces/Code drawer toggles open and takes keyboard focus, and for
		// unfocused split panes), while still protecting other viewers when ship's window is unfocused.
		a.ensureAttached(ctx, pane.ID, pane.TerminalAddr, cols, rows, paneFocused, a.windowFocused)
	}

	// Update focus on non-visible streams so only the active focused pane holds focus,
	// and refresh lastViewedAt on both currently and previously visible runtimes so a tab the
	// user just left after working in it for >idleBackgroundPaneTTL starts its idle clock at 0s.
	now := time.Now()
	type unfocusOp struct {
		rt     *paneRuntime
		stream *hc.Stream
	}
	var unfocusOps []unfocusOp
	a.runtimesMu.Lock()
	for pid, rt := range a.runtimes {
		_, isVis := visible[pid]
		_, wasVis := prevVisible[pid]
		if isVis || wasVis {
			rt.lastViewedAt = now
		}
		if !isVis && rt.focused && rt.stream != nil {
			rt.focused = false
			unfocusOps = append(unfocusOps, unfocusOp{rt: rt, stream: rt.stream})
		}
	}
	a.runtimesMu.Unlock()
	for _, op := range unfocusOps {
		st := op.stream
		op.rt.enqueueStreamOp(func() { _ = st.Focus(false) })
	}

	a.evictIdleBackgroundRuntimes(now)
	a.syncSeenLabels()
}

// evictIdleBackgroundRuntimes disposes live, re-attachable background PaneVT/stream runtimes
// beyond the LRU hot cap or idle past idleBackgroundPaneTTL so long multi-workspace sessions
// stay lean in RAM. Never evicts while disconnected from herdr-core, never evicts finished/lost
// panes (whose output cannot be re-attached), and protects visible, active-tab, attaching,
// scrolled-up, and selected panes.
func (a *App) evictIdleBackgroundRuntimes(now time.Time) {
	if !a.state.CoreConnected {
		return
	}
	protected := make(map[layout.PaneID]struct{}, len(a.geom.Panes)+4)
	for _, pr := range a.geom.Panes {
		protected[pr.ID] = struct{}{}
	}
	if tab := a.state.CurrentTab(); tab != nil {
		for pid := range tab.Panes {
			protected[pid] = struct{}{}
		}
	}

	type bgCandidate struct {
		paneID       layout.PaneID
		lastViewedAt time.Time
	}
	var candidates []bgCandidate
	a.runtimesMu.Lock()
	for pid, rt := range a.runtimes {
		if rt == nil {
			continue
		}
		if _, keep := protected[pid]; keep {
			rt.lastViewedAt = now
			continue
		}
		if rt.attaching {
			continue
		}
		// Never evict finished/lost/unknown terminals — they cannot be re-attached to replay output.
		if t := a.state.Terminals[rt.addr]; t == nil || !t.IsLive() || t.IsLost() {
			continue
		}
		if rt.vt != nil && (rt.vt.IsScrolled() || rt.vt.HasSelection()) {
			continue
		}
		candidates = append(candidates, bgCandidate{
			paneID:       pid,
			lastViewedAt: rt.lastViewedAt,
		})
	}
	a.runtimesMu.Unlock()

	if len(candidates) == 0 {
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].lastViewedAt.Equal(candidates[j].lastViewedAt) {
			return candidates[i].lastViewedAt.After(candidates[j].lastViewedAt)
		}
		return candidates[i].paneID > candidates[j].paneID
	})

	evicted := 0
	for i, c := range candidates {
		overCap := i >= maxHotBackgroundPanes
		expired := !c.lastViewedAt.IsZero() && now.Sub(c.lastViewedAt) >= idleBackgroundPaneTTL
		if overCap || expired {
			a.disposePaneRuntime(c.paneID)
			evicted++
		}
	}
	if evicted > 0 && now.Sub(a.lastGCFreeAt) >= minFreeOSMemoryInterval {
		a.lastGCFreeAt = now
		go debug.FreeOSMemory()
	}
}

func (a *App) ensureAttached(ctx context.Context, paneID layout.PaneID, addr string, cols, rows int, focused, canResize bool) {
	c := a.currentClient()
	t := a.state.Terminals[addr]
	canAttach := c != nil && a.state.CoreConnected && (t == nil || (t.IsLive() && !t.IsLost()))

	a.runtimesMu.Lock()
	rt := a.runtimes[paneID]
	if rt != nil && rt.addr == addr {
		viewportChanged := rt.cols != cols || rt.rows != rows
		focusChanged := rt.focused != focused
		gainedFocus := !rt.focused && focused
		if canResize {
			rt.ownedByOther = false
		}
		// Allow pushing viewport resizes whenever ship is focused OR no other herdr-core viewer
		// (e.g. herdr-app) has claimed this terminal's PTY size, so tiling-WM resizes of an
		// unfocused ship window still reflow cleanly without fighting a focused sibling viewer.
		allowResize := canResize || !rt.ownedByOther

		var localResizeVT *vt.PaneVT
		var freezeVT *vt.PaneVT
		var streamOp func()
		wantResize := false

		if viewportChanged {
			rt.cols = cols
			rt.rows = rows
			if rt.stream == nil || a.evSub == nil {
				localResizeVT = rt.vt
				rt.ptyCols = cols
				rt.ptyRows = rows
			} else if (allowResize || gainedFocus) && (rt.ptyCols != cols || rt.ptyRows != rows) {
				wantResize = true
			}
		} else if (canResize || gainedFocus) && rt.stream != nil && a.evSub != nil && (rt.ptyCols != cols || rt.ptyRows != rows) {
			// Window regained focus while panel/drawer had focus or pane gained focus: sync any deferred resize
			// (skipping if the exact same Resize RPC was already sent moments ago and is still in flight).
			if gainedFocus || !rt.matchSentResizeWithin(cols, rows, time.Now(), 250*time.Millisecond) {
				wantResize = true
			}
		}

		if focusChanged {
			rt.focused = focused
		}

		if rt.stream != nil && (focusChanged || wantResize) {
			s := rt.stream
			f := focused
			doFocus := focusChanged
			doResize := wantResize
			cCols, cRows := uint16(cols), uint16(rows)
			if doResize {
				freezeVT = rt.vt
				rt.recordSentResize(cols, rows, time.Now())
			}
			// Always deliver Focus(true) before Resize and emit at most one Resize RPC per ensureAttached.
			streamOp = func() {
				if doFocus {
					_ = s.Focus(f)
				}
				if doResize {
					if err := s.Resize(cCols, cRows); err != nil {
						rt.notifyFreezeArmed()
					}
				}
			}
		}

		// Never launch a second concurrent attach while already attached or attaching.
		if rt.stream != nil || rt.attaching {
			a.runtimesMu.Unlock()
			if localResizeVT != nil {
				rt.resizeMu.Lock()
				a.runtimesMu.RLock()
				curCols, curRows := rt.ptyCols, rt.ptyRows
				a.runtimesMu.RUnlock()
				if curCols > 0 && curRows > 0 {
					localResizeVT.Resize(curCols, curRows)
				}
				rt.resizeMu.Unlock()
			}
			if freezeVT != nil {
				freezeVT.FreezeForPendingResize(cols, rows)
				rt.notifyFreezeArmed()
			}
			if streamOp != nil {
				rt.enqueueStreamOp(streamOp)
			}
			return
		}
		if localResizeVT != nil {
			a.runtimesMu.Unlock()
			rt.resizeMu.Lock()
			a.runtimesMu.RLock()
			curCols, curRows := rt.ptyCols, rt.ptyRows
			a.runtimesMu.RUnlock()
			if curCols > 0 && curRows > 0 {
				localResizeVT.Resize(curCols, curRows)
			}
			rt.resizeMu.Unlock()
			a.runtimesMu.Lock()
			if cur := a.runtimes[paneID]; cur != rt || cur.addr != addr {
				a.runtimesMu.Unlock()
				return
			}
			if rt.stream != nil || rt.attaching {
				a.runtimesMu.Unlock()
				return
			}
		}
	}

	var oldStream *hc.Stream
	var oldVT *vt.PaneVT
	replacedRuntime := false
	if rt == nil || rt.addr != addr {
		if rt != nil {
			rt.attaching = false
			rt.attachGen++
			oldStream = rt.stream
			rt.stream = nil
			oldVT = rt.vt
			replacedRuntime = true
		}
		initCols, initRows := cols, rows
		if t != nil && t.Cols > 0 && t.Rows > 0 {
			initCols, initRows = int(t.Cols), int(t.Rows)
		}
		pvt := vt.NewPaneVT(initCols, initRows, a.cfg.ScrollbackLines)
		// Drain charmbracelet/x/vt's internal reply pipe continuously so emu.Write never blocks,
		// without forwarding duplicate DA1/DA2/CPR/OSC/Mode-2048 replies into herdr-core
		// (herdr-core answers terminal queries authoritatively for all attached viewers).
		pvt.DrainReplies(func([]byte) {})
		if canAttach {
			pvt.BeginAttachHold()
		}
		rt = &paneRuntime{
			paneID:           paneID,
			addr:             addr,
			vt:               pvt,
			focused:          focused,
			lastViewedAt:     time.Now(),
			cols:             cols,
			rows:             rows,
			ptyCols:          initCols,
			ptyRows:          initRows,
			resizeFreezeWake: make(chan struct{}, 1),
		}
		a.runtimes[paneID] = rt
	}

	cleanupOld := func() {
		if oldStream != nil {
			_ = oldStream.Close()
		}
		if oldVT != nil {
			_ = oldVT.Close()
		}
		if replacedRuntime {
			a.paneCache.Drop(paneID)
		}
	}

	if !canAttach {
		a.runtimesMu.Unlock()
		cleanupOld()
		return
	}
	rt.attaching = true
	rt.attachGen++
	gen := rt.attachGen
	a.runtimesMu.Unlock()
	cleanupOld()

	historyLines := a.cfg.ScrollbackLines
	if historyLines < 100 {
		historyLines = vt.DefaultScrollbackLines
	}
	attachDisplay := a.currentDisplayFacts()
	// Open attach stream asynchronously to avoid blocking UI loop.
	go func() {
		attachCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		stream, err := c.Attach(attachCtx, hc.AttachParams{
			Terminal:            addr,
			History:             historyLines,
			Cols:                uint16(cols),
			Rows:                uint16(rows),
			Display:             attachDisplay,
			ResizeNotifications: true,
			Resumed:             !focused,
		})
		if err != nil {
			a.runtimesMu.Lock()
			if cur := a.runtimes[paneID]; cur == rt && rt.attachGen == gen {
				rt.attaching = false
			}
			a.runtimesMu.Unlock()
			if rt.vt != nil && rt.vt.UnfreezeViewport() {
				a.markDirty()
			}
			return
		}

		actualCols, actualRows := int(stream.Terminal.Cols), int(stream.Terminal.Rows)
		if actualCols <= 0 {
			actualCols = cols
		}
		if actualRows <= 0 {
			actualRows = rows
		}

		a.runtimesMu.Lock()
		cur := a.runtimes[paneID]
		if cur != rt || rt.attachGen != gen || rt.stream != nil {
			if cur == rt && rt.attachGen == gen {
				rt.attaching = false
			}
			a.runtimesMu.Unlock()
			_ = stream.Close()
			return
		}
		rt.attaching = false
		rt.stream = stream
		rt.ptyCols = actualCols
		rt.ptyRows = actualRows
		rt.last2048Cols = 0
		rt.last2048Rows = 0
		rt.lastDisplayFacts = attachDisplay
		var pendingFacts *hc.Display
		if !displayEqual(rt.lastDisplayFacts, a.displayFacts) {
			latest := cloneDisplay(a.displayFacts)
			rt.lastDisplayFacts = latest
			pendingFacts = &latest
		}
		attachVT := rt.vt
		wantFocused := rt.focused
		wantCols, wantRows := rt.cols, rt.rows
		if wantFocused && (wantCols != actualCols || wantRows != actualRows) {
			rt.recordSentResize(wantCols, wantRows, time.Now())
			rt.ownedByOther = false
		} else if !wantFocused && (wantCols != actualCols || wantRows != actualRows) {
			// Attached unfocused to a terminal already sized differently (likely owned by a
			// focused sibling viewer such as herdr-app): yield until ship is focused.
			rt.ownedByOther = true
		} else {
			rt.ownedByOther = false
		}
		a.runtimesMu.Unlock()

		if attachVT != nil {
			rt.resizeMu.Lock()
			a.runtimesMu.RLock()
			curCols, curRows := rt.ptyCols, rt.ptyRows
			a.runtimesMu.RUnlock()
			if curCols > 0 && curRows > 0 {
				attachVT.Resize(curCols, curRows)
			}
			rt.resizeMu.Unlock()
		}

		if pendingFacts != nil && !displayEmpty(*pendingFacts) {
			f := cloneDisplay(*pendingFacts)
			rt.enqueueStreamOp(func() { _ = stream.SendFacts(f) })
		}
		if wantFocused {
			rt.enqueueStreamOp(func() {
				_ = stream.Focus(true)
				if wantCols != actualCols || wantRows != actualRows {
					_ = stream.Resize(uint16(wantCols), uint16(wantRows))
				}
			})
		}

		a.readStreamLoop(rt, stream)
	}()
}

// syncTerminalPTYSize updates every PaneVT attached to addr to herdr-core's authoritative PTY
// dimensions and, when the app uses Mode 2048 in-band resize (e.g. Neovim 0.10+), delivers a
// single deduplicated CSI 48;rows;cols;0;0t via AUTOMATIC_INPUT so both ship and herdr-app render
// cleanly in lockstep.
func (a *App) syncTerminalPTYSize(addr string, cols, rows int) {
	if addr == "" || cols <= 0 || rows <= 0 {
		return
	}
	type resizeTarget struct {
		rt           *paneRuntime
		vt           *vt.PaneVT
		stream       *hc.Stream
		fromShip     bool
		ownedByOther bool
	}
	var resizeTargets []resizeTarget
	now := time.Now()

	a.runtimesMu.Lock()
	for _, rt := range a.runtimes {
		if rt == nil || rt.addr != addr {
			continue
		}
		fromShip := rt.matchSentResize(cols, rows, now)
		if fromShip {
			rt.ownedByOther = false
		} else if rt.ptyCols != cols || rt.ptyRows != rows {
			rt.ownedByOther = true
		}
		rt.ptyCols = cols
		rt.ptyRows = rows
		if rt.vt != nil {
			resizeTargets = append(resizeTargets, resizeTarget{
				rt:           rt,
				vt:           rt.vt,
				stream:       rt.stream,
				fromShip:     fromShip,
				ownedByOther: rt.ownedByOther,
			})
		}
	}
	a.runtimesMu.Unlock()

	type notifyTarget struct {
		rt     *paneRuntime
		stream *hc.Stream
		cols   int
		rows   int
	}
	var notifyTargets []notifyTarget
	resizedAny := false

	for _, tg := range resizeTargets {
		tg.rt.resizeMu.Lock()
		a.runtimesMu.RLock()
		curCols, curRows := tg.rt.ptyCols, tg.rt.ptyRows
		a.runtimesMu.RUnlock()
		if curCols > 0 && curRows > 0 && tg.vt.ResizeWithFreeze(curCols, curRows) {
			resizedAny = true
			tg.rt.notifyFreezeArmed()
		}
		tg.rt.resizeMu.Unlock()
		if tg.stream != nil && tg.vt.InBandResizeEnabled() {
			a.runtimesMu.Lock()
			latestCols, latestRows := tg.rt.ptyCols, tg.rt.ptyRows
			send2048 := tg.rt.stream == tg.stream && latestCols > 0 && latestRows > 0 && (tg.rt.last2048Cols != latestCols || tg.rt.last2048Rows != latestRows)
			if send2048 {
				tg.rt.last2048Cols = latestCols
				tg.rt.last2048Rows = latestRows
			}
			a.runtimesMu.Unlock()
			if send2048 {
				notifyTargets = append(notifyTargets, notifyTarget{rt: tg.rt, stream: tg.stream, cols: latestCols, rows: latestRows})
			}
		}
	}

	if resizedAny {
		a.markDirty()
	}

	for _, tg := range notifyTargets {
		payload := []byte(fmt.Sprintf("\x1b[48;%d;%d;0;0t", tg.rows, tg.cols))
		s := tg.stream
		tg.rt.enqueueStreamOp(func() { _ = s.SendAutomaticInput(payload) })
	}
}

func (a *App) readStreamLoop(rt *paneRuntime, stream *hc.Stream) {
	const (
		syncIdleTimeout       = 200 * time.Millisecond
		syncMaxHold           = 2000 * time.Millisecond
		burstQuietDelay       = 50 * time.Millisecond
		burstMaxHold          = 250 * time.Millisecond
		resizeCollapseMaxHold = 1800 * time.Millisecond
	)
	isActive := func() bool {
		a.runtimesMu.RLock()
		ok := a.runtimes[rt.paneID] == rt && rt.stream == stream
		a.runtimesMu.RUnlock()
		return ok
	}
	var syncTimer *time.Timer
	var syncTimerC <-chan time.Time
	var syncStarted time.Time
	stopSyncTimer := func() {
		if syncTimer != nil {
			if !syncTimer.Stop() {
				select {
				case <-syncTimer.C:
				default:
				}
			}
			syncTimerC = nil
		}
		syncStarted = time.Time{}
	}
	armSyncTimer := func() {
		now := time.Now()
		if syncStarted.IsZero() {
			syncStarted = now
		}
		delay := syncIdleTimeout
		if rem := syncMaxHold - now.Sub(syncStarted); rem < delay {
			delay = rem
		}
		if delay <= 0 {
			stopSyncTimer()
			if rt.vt != nil && rt.vt.FlushSync() {
				a.markDirty()
			}
			return
		}
		if syncTimer == nil {
			syncTimer = time.NewTimer(delay)
		} else {
			if !syncTimer.Stop() {
				select {
				case <-syncTimer.C:
				default:
				}
			}
			syncTimer.Reset(delay)
		}
		syncTimerC = syncTimer.C
	}
	defer stopSyncTimer()

	// Coalesce rapid non-Mode-2026 full-screen clear/redraw bursts (e.g. post-SIGWINCH, CSI 2J/3J,
	// or initial attach history replay) across a short quiet window while PaneVT holds a frozen
	// snapshot so concurrent renders never paint a blank or half-replayed pane.
	var burstTimer *time.Timer
	var burstTimerC <-chan time.Time
	var burstStarted time.Time
	var recentResizeUntil time.Time
	attachHolding := rt.vt != nil && rt.vt.IsFrozen()
	stopBurstTimer := func() {
		if burstTimer != nil {
			if !burstTimer.Stop() {
				select {
				case <-burstTimer.C:
				default:
				}
			}
			burstTimerC = nil
		}
		burstStarted = time.Time{}
	}
	armBurstTimer := func() {
		now := time.Now()
		if burstStarted.IsZero() {
			burstStarted = now
		}
		quietDelay := burstQuietDelay
		maxHold := burstMaxHold
		if rt.vt != nil && rt.vt.IsCollapseHolding() {
			// Hold the pre-resize snapshot across Ink/React CLIs (e.g. agy) that collapse a
			// dense screen to a 2-line prompt for ~950ms while debouncing a full re-wrap.
			quietDelay = resizeCollapseMaxHold
			maxHold = resizeCollapseMaxHold
		}
		delay := quietDelay
		if rem := maxHold - now.Sub(burstStarted); rem < delay {
			delay = rem
		}
		if delay <= 0 {
			stopBurstTimer()
			attachHolding = false
			if rt.vt != nil {
				rt.vt.UnfreezeViewport()
			}
			a.markDirty()
			return
		}
		if burstTimer == nil {
			burstTimer = time.NewTimer(delay)
		} else {
			if !burstTimer.Stop() {
				select {
				case <-burstTimer.C:
				default:
				}
			}
			burstTimer.Reset(delay)
		}
		burstTimerC = burstTimer.C
	}
	defer stopBurstTimer()
	if attachHolding {
		armBurstTimer()
	}

	detach := func() {
		stopSyncTimer()
		stopBurstTimer()
		attachHolding = false
		if rt.vt != nil {
			rt.vt.FlushSync()
			rt.vt.UnfreezeViewport()
		}
		a.runtimesMu.Lock()
		if cur := a.runtimes[rt.paneID]; cur == rt && cur.stream == stream {
			cur.stream = nil
		}
		a.runtimesMu.Unlock()
		a.markDirty()
	}
	for {
		select {
		case <-stream.Done():
			detach()
			return
		case <-rt.resizeFreezeWake:
			if rt.vt != nil && rt.vt.IsFrozen() && !rt.vt.SyncActive() {
				armBurstTimer()
			}
		case <-syncTimerC:
			syncTimerC = nil
			syncStarted = time.Time{}
			attachHolding = false
			if rt.vt != nil && rt.vt.FlushSync() {
				a.markDirty()
			}
		case <-burstTimerC:
			burstTimerC = nil
			burstStarted = time.Time{}
			attachHolding = false
			if rt.vt != nil {
				rt.vt.UnfreezeViewport()
			}
			a.markDirty()
		case ev, ok := <-stream.Events():
			if !ok {
				detach()
				return
			}
			if !isActive() {
				_ = stream.Close()
				return
			}
			switch ev.Kind {
			case hc.FrameData:
				data := ev.Data
				var pending *hc.StreamEvent
				// Coalesce immediately available FrameData chunks so rapid redraws
				// take one PaneVT write lock and one flow-control credit frame.
				const maxBatch = 128 * 1024
				for len(data) < maxBatch {
					select {
					case nextEv, ok := <-stream.Events():
						if !ok {
							_ = stream.SendCredit(uint32(len(data)))
							rt.vt.Write(data)
							rt.vt.FlushSync()
							rt.vt.UnfreezeViewport()
							a.markDirty()
							detach()
							return
						}
						if nextEv.Kind == hc.FrameData {
							data = append(data, nextEv.Data...)
						} else {
							evCopy := nextEv
							pending = &evCopy
							goto flushBatch
						}
					default:
						goto flushBatch
					}
				}
			flushBatch:
				// Return flow-control credit immediately after draining stream.Events() so
				// herdr-core can pipeline subsequent chunks over the socket while PaneVT parses
				// this batch, avoiding slow-client snapshot resyncs during multi-MB redraws.
				_ = stream.SendCredit(uint32(len(data)))
				wasSync := rt.vt.SyncActive()
				was2048 := rt.vt.InBandResizeEnabled()
				hasClear := vt.ContainsScreenClear(data)
				if hasClear && !wasSync {
					rt.vt.FreezeViewport()
				}
				wasFrozen := rt.vt.IsFrozen()
				syncCompleted := rt.vt.WriteSyncStatus(data)
				// When an app enables Mode 2048 (including during initial attach paint replay),
				// report herdr-core's authoritative PTY size via AUTOMATIC_INPUT so full-screen
				// TUIs like Neovim immediately match the active PTY grid.
				if !was2048 && rt.vt.InBandResizeEnabled() {
					a.runtimesMu.Lock()
					pCols, pRows := rt.ptyCols, rt.ptyRows
					sendNow := pCols > 0 && pRows > 0 && (rt.last2048Cols != pCols || rt.last2048Rows != pRows)
					if sendNow {
						rt.last2048Cols = pCols
						rt.last2048Rows = pRows
					}
					a.runtimesMu.Unlock()
					if sendNow {
						_ = stream.SendAutomaticInput([]byte(fmt.Sprintf("\x1b[48;%d;%d;0;0t", pRows, pCols)))
					}
				}
				now := time.Now()
				nowMs := uint64(now.UnixMilli())
				if nowSec := int64(nowMs / 1000); rt.lastTouchSec.Swap(nowSec) != nowSec {
					addr := rt.addr
					a.post(func() { a.state.TouchTerminalActivity(addr, nowMs) })
				}
				// Hold dirty notification while DEC Mode 2026 synchronized output is open
				// (sliding 200ms idle timer, 2s hard ceiling). If a Mode 2026 block just closed
				// and unfroze the viewport (even on an initially blank pane), paint immediately
				// with zero extra wait; otherwise coalesce rapid clear/post-resize/attach bursts
				// while PaneVT stays frozen.
				if rt.vt.SyncActive() {
					stopBurstTimer()
					armSyncTimer()
				} else {
					stopSyncTimer()
					if (syncCompleted || wasFrozen) && !rt.vt.IsFrozen() {
						stopBurstTimer()
						attachHolding = false
						recentResizeUntil = time.Time{}
						a.markDirty()
					} else if attachHolding || rt.vt.IsFrozen() || hasClear || !burstStarted.IsZero() || (!recentResizeUntil.IsZero() && now.Before(recentResizeUntil)) {
						armBurstTimer()
					} else {
						a.markDirty()
					}
				}
				if pending != nil {
					switch pending.Kind {
					case hc.FrameResize:
						stopSyncTimer()
						stopBurstTimer()
						recentResizeUntil = time.Now().Add(150 * time.Millisecond)
						a.syncTerminalPTYSize(rt.addr, int(pending.Cols), int(pending.Rows))
						armBurstTimer()
					case hc.FrameClose:
						detach()
						return
					}
				}
			case hc.FrameResize:
				stopSyncTimer()
				stopBurstTimer()
				recentResizeUntil = time.Now().Add(150 * time.Millisecond)
				a.syncTerminalPTYSize(rt.addr, int(ev.Cols), int(ev.Rows))
				armBurstTimer()
			case hc.FrameClose:
				detach()
				return
			}
		}
	}
}

func (a *App) watchCoreEvents(ctx context.Context, evSub *hc.EventStream) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-evSub.Done():
			a.post(func() {
				a.handleCoreDisconnected(ctx, evSub)
			})
			return
		case notif, ok := <-evSub.Events():
			if !ok {
				a.post(func() {
					a.handleCoreDisconnected(ctx, evSub)
				})
				return
			}
			n := notif
			a.post(func() {
				a.applyCoreEvent(ctx, n)
				a.markDirty()
			})
		}
	}
}

func (a *App) handleCoreDisconnected(ctx context.Context, deadSub *hc.EventStream) {
	if a.quit || ctx.Err() != nil || a.evSub != deadSub {
		return
	}
	a.evSub = nil
	a.state.CoreConnected = false
	a.state.Reconnecting = true
	a.state.ReconnectAttempt = 1
	a.state.ReconnectError = ""
	a.state.SetToast("Disconnected from herdr-core — reconnecting…", true, 5*time.Second)

	// Detach stale streams while keeping PaneVT buffers readable during reconnect.
	a.runtimesMu.Lock()
	for _, rt := range a.runtimes {
		rt.attaching = false
		rt.attachGen++
		if rt.stream != nil {
			_ = rt.stream.Close()
			rt.stream = nil
		}
	}
	a.runtimesMu.Unlock()

	if oldClient := a.currentClient(); oldClient != nil {
		go func() { _ = oldClient.Close() }()
	}
	a.markDirty()

	if a.reconnecting.CompareAndSwap(false, true) {
		go a.reconnectLoop(ctx)
	}
}

func (a *App) reconnectLoop(ctx context.Context) {
	defer a.reconnecting.Store(false)

	connectOpts := hc.ConnectOptions{
		Socket:   a.opts.Socket,
		Session:  a.opts.Session,
		HCBinary: a.opts.HCBinary,
		ExtraEnv: a.opts.ExtraEnv,
	}
	backoff := 250 * time.Millisecond
	maxBackoff := 5 * time.Second

	for attempt := 1; ; attempt++ {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// Stop if the user detached while waiting.
		quitCh := make(chan bool, 1)
		a.post(func() {
			if !a.quit {
				a.state.ReconnectAttempt = attempt
				a.markDirty()
			}
			quitCh <- a.quit
		})
		select {
		case q := <-quitCh:
			if q {
				return
			}
		case <-ctx.Done():
			return
		}

		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		newClient, err := hc.Connect(attemptCtx, connectOpts)
		if err != nil {
			cancel()
			errMsg := err.Error()
			a.post(func() {
				a.state.ReconnectError = errMsg
				a.markDirty()
			})
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		newSub, err := newClient.Subscribe(attemptCtx, hc.SubscribeParams{})
		if err != nil {
			cancel()
			_ = newClient.Close()
			errMsg := err.Error()
			a.post(func() {
				a.state.ReconnectError = errMsg
				a.markDirty()
			})
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		docRes, docErr := newClient.DocGet(attemptCtx, state.DocName, "")
		machines, _ := newClient.ListMachines(attemptCtx)
		templates, _ := newClient.ListTemplates(attemptCtx)
		herdrAppDocs := a.fetchAllHerdrAppDocs(attemptCtx, newClient, machines)
		cancel()

		done := make(chan struct{})
		a.post(func() {
			defer close(done)
			if a.quit {
				_ = newSub.Close()
				_ = newClient.Close()
				return
			}
			a.onReconnected(ctx, newClient, newSub, docRes, docErr == nil, machines, templates, herdrAppDocs)
		})
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
}

func (a *App) onReconnected(
	ctx context.Context,
	newClient *hc.Client,
	newSub *hc.EventStream,
	docRes hc.DocGetResult,
	haveDoc bool,
	machines []hc.MachineView,
	templates []hc.TemplateInfo,
	herdrAppDocs map[string]json.RawMessage,
) {
	a.setClient(newClient)
	a.evSub = newSub
	h := newClient.Hello()
	a.state.CoreInfo = h.Core
	a.state.CoreVersion = h.Version
	a.state.CoreConnected = true
	a.state.Reconnecting = false
	a.state.ReconnectAttempt = 0
	a.state.ReconnectError = ""
	a.state.EventSeq = newSub.Initial.Seq
	if haveDoc {
		a.state.DocVersion = docRes.Version
	}
	if machines != nil {
		a.state.Machines = machines
	}
	if templates != nil {
		a.state.Templates = templates
	}
	a.herdrAppDocs = herdrAppDocs
	a.lookedTurn = make(map[string]uint64)
	a.writtenSeen = make(map[string]uint64)
	a.writtenWhere = make(map[string]string)
	a.closingAddrs = make(map[string]bool)
	a.detachingAddrs = make(map[string]int)

	// Reconcile existing workspaces/tabs against the fresh live snapshot.
	a.state.ReconcileAfterReconnect(newSub.Initial.Terminals, herdrAppDocs)
	focusedAddr := ""
	if a.windowFocused {
		if _, _, fp := a.state.FocusedPane(); fp != nil {
			focusedAddr = fp.TerminalAddr
		}
	}
	a.state.SyncNotificationsFromLiveTerminals(focusedAddr)

	// Dispose old pane runtimes so fresh PaneVTs receive clean replay on re-attach.
	a.runtimesMu.Lock()
	closingRts := make([]*paneRuntime, 0, len(a.runtimes))
	for id, rt := range a.runtimes {
		closingRts = append(closingRts, rt)
		delete(a.runtimes, id)
	}
	a.runtimesMu.Unlock()
	for _, rt := range closingRts {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
	}
	a.paneCache.Clear()

	// If every terminal ended while disconnected, spawn a fresh initial workspace shell.
	if len(a.state.Workspaces) == 0 {
		w, h := a.screen.Size()
		cols, rows := a.defaultPaneSize(w, h)
		spaceID := a.state.NewSharedSpaceID("")
		tabID := a.state.NewSharedTabID("")
		if term, err := a.spawnTerminalFor(ctx, a.opts.InitialCwd, "", spaceID, tabID, nil, "", cols, rows); err == nil {
			ws, tab, _ := a.state.AddWorkspace(filepath.Base(a.opts.InitialCwd), a.opts.InitialCwd, "", term.Address)
			if ws != nil {
				ws.SourceSpaceID = spaceID
			}
			if tab != nil {
				tab.SourceTabID = tabID
			}
		}
	}

	go a.watchCoreEvents(ctx, newSub)
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
	a.state.SetToast("Reconnected to herdr-core", false, 3*time.Second)
	a.markDirty()
}

func (a *App) applyCoreEvent(ctx context.Context, n hc.EventNotification) {
	if n.Seq > 0 {
		a.state.EventSeq = n.Seq
	}
	switch n.Method {
	case "heartbeat":
		return
	case "missed":
		for i := range n.Terminals {
			t := n.Terminals[i]
			a.state.Terminals[t.Address] = &t
			a.tryAdoptTerminal(ctx, &t)
		}
		a.recomputeAndSync(ctx)
		a.syncWhereLabels()
		a.refreshHerdrAppDocs()
		return
	case "event":
		a.applySingleEvent(ctx, n)
	}
}

func (a *App) applySingleEvent(ctx context.Context, n hc.EventNotification) {
	switch n.Type {
	case "created", "restarted":
		var t hc.Terminal
		if err := json.Unmarshal(n.Data, &t); err != nil {
			return
		}
		addr := t.Address
		if addr == "" {
			addr = n.Terminal
		}
		t.Address = addr
		delete(a.closingAddrs, addr)
		a.state.Terminals[addr] = &t
		a.state.TouchTerminalActivity(addr, uint64(time.Now().UnixMilli()))
		if n.Type == "restarted" {
			if _, pane, ok := a.state.FindPaneByTerminal(addr); ok {
				a.state.SetToast(fmt.Sprintf("%s recovered", addr), false, 2*time.Second)
				a.recomputeAndSync(ctx)
				_ = pane
			}
		}
		a.tryAdoptTerminal(ctx, &t)
		a.syncWhereLabels()

	case "lost":
		var d struct {
			Reason   *string `json:"reason"`
			ExitCode *int32  `json:"exit_code"`
			Signal   *int32  `json:"signal"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Reason = d.Reason
			t.ExitCode = d.ExitCode
			t.Signal = d.Signal
			t.PID = nil
			t.Foreground = nil
		}

	case "keep":
		var d struct {
			Keep bool `json:"keep"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Keep = d.Keep
		}

	case "finished":
		var d struct {
			Reason     *string `json:"reason"`
			ExitCode   *int32  `json:"exit_code"`
			Signal     *int32  `json:"signal"`
			FinishedMs *uint64 `json:"finished_ms"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		isInteractiveShell := false
		if t := a.state.Terminals[n.Terminal]; t != nil {
			isInteractiveShell = t.Template == nil && programs.IsInteractiveShellArgv(t.Argv)
			t.State = "finished"
			t.Reason = d.Reason
			t.ExitCode = d.ExitCode
			t.Signal = d.Signal
			t.FinishedMs = d.FinishedMs
			t.Foreground = nil
		}
		a.state.SyncTerminalNotificationState(n.Terminal)
		// Auto-close pane when killed/closed externally (e.g. tab closed in herdr-app), exited cleanly
		// (code 0), or when an interactive shell exits via `exit`/Ctrl+D (which may carry non-zero `$?`).
		shouldAutoClose := d.Reason != nil && (*d.Reason == "killed" || *d.Reason == "signaled" || *d.Reason == "closed" ||
			(*d.Reason == "exited" && ((d.ExitCode != nil && *d.ExitCode == 0) || isInteractiveShell)))
		if shouldAutoClose {
			a.autoCloseTerminalPanes(ctx, n.Terminal)
		}

	case "removed":
		delete(a.state.Terminals, n.Terminal)
		delete(a.state.LastActivityMs, n.Terminal)
		delete(a.lookedTurn, n.Terminal)
		delete(a.writtenSeen, n.Terminal)
		delete(a.writtenWhere, n.Terminal)
		delete(a.closingAddrs, n.Terminal)
		delete(a.lastAlertAt, n.Terminal)
		a.cancelOutputWatch(n.Terminal)
		delete(a.failedFirstTasks, n.Terminal)
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.autoCloseTerminalPanes(ctx, n.Terminal)
		a.scheduleSnoozeWake()

	case "status":
		var d struct {
			Status   *hc.Status            `json:"status"`
			StatusMs *uint64               `json:"status_ms"`
			Records  map[string]*hc.Status `json:"records"`
			Reported bool                  `json:"reported"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		t := a.state.Terminals[n.Terminal]
		if t == nil {
			return
		}
		prevState := ""
		if t.Status != nil {
			prevState = t.Status.State
		}
		nowMs := uint64(time.Now().UnixMilli())
		t.Status = d.Status
		t.Records = d.Records
		t.Reported = d.Reported
		a.state.TouchTerminalActivity(n.Terminal, nowMs)

		newState := ""
		statusKind := ""
		msg := ""
		if d.Status != nil {
			newState = d.Status.State
			statusKind = d.Status.Kind
			msg = d.Status.Message
		}
		switch {
		case d.StatusMs != nil:
			t.StatusMs = d.StatusMs
		case d.Status == nil:
			t.StatusMs = nil
		case newState != prevState || t.StatusMs == nil:
			ts := nowMs
			t.StatusMs = &ts
		}
		a.clearSnoozeSettleOnStatus(n.Terminal, prevState, newState)
		snoozed, _, _ := state.ParseSnoozeLabel(t, newState, time.Now())
		isSubAgent := t.Parent != nil && *t.Parent != ""
		_, hasSeenLabel := state.ParseSeenTurn(t)
		// For terminals using herdr.seen, `done` alerts are decided on the subsequent `turn` event
		// (per herdr-app/docs/labels.md). Blocked and error always auto-unsnooze and alert immediately.
		shouldAlert := !isSubAgent && !snoozed && newState != prevState &&
			(newState == "blocked" || newState == "error" || (newState == "done" && !hasSeenLabel))
		if shouldAlert {
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				seq := a.state.NextStatusSeq()
				pane.LastStatusChangeSeq = seq
				visible := a.isTerminalVisible(n.Terminal)
				if !visible || !a.windowFocused {
					summary := fmt.Sprintf("%s: %s", t.DisplayName(), newState)
					if msg != "" {
						summary += " — " + msg
					}
					a.state.PushRichNotification(buildRichNotification(a.state, loc, newState, statusKind, msg, summary))
					if !visible {
						a.state.SetToast(summary, newState == "error", time.Duration(a.cfg.ToastDurationMs)*time.Millisecond)
					}
				} else if a.windowFocused {
					pane.SeenSeq = seq
				}
				if !visible || !a.windowFocused {
					body := newState
					if msg != "" {
						body += " — " + msg
					}
					a.emitHostAlert(n.Terminal, t.DisplayName(), body)
				}
			}
		}
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.syncSeenLabels()

	case "turn":
		var d struct {
			Turn  uint64 `json:"turn"`
			State string `json:"state"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		t := a.state.Terminals[n.Terminal]
		if t == nil {
			return
		}
		prevTurn := t.Turn
		t.Turn = d.Turn
		a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
		visible := a.isTerminalVisible(n.Terminal)
		if a.windowFocused && visible {
			a.syncSeenLabels()
			return
		}
		// Unfocused pane or unfocused host window finished a new turn -> notify + host alert.
		isSubAgent := t.Parent != nil && *t.Parent != ""
		if !isSubAgent && d.Turn > prevTurn {
			st, _, _, _ := a.state.TerminalStatus(n.Terminal)
			if st == "" {
				st = d.State
			}
			snoozed, _, _ := state.ParseSnoozeLabel(t, st, time.Now())
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				seenTurn, hasSeen := state.ParseSeenTurn(t)
				if !hasSeen || d.Turn > seenTurn {
					pane.LastStatusChangeSeq = a.state.NextStatusSeq()
					if !snoozed {
						summary := fmt.Sprintf("%s: done", t.DisplayName())
						a.state.PushRichNotification(buildRichNotification(a.state, loc, "done", "", "", summary))
						if !visible {
							a.state.SetToast(summary, false, time.Duration(a.cfg.ToastDurationMs)*time.Millisecond)
						}
						a.emitHostAlert(n.Terminal, t.DisplayName(), "done")
					}
				}
			}
		}

	case "title":
		var d struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Title = d.Title
			a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
		}

	case "labels":
		var d struct {
			Labels map[string]string `json:"labels"`
			Record *hc.Terminal      `json:"record"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if d.Record != nil {
			rec := *d.Record
			if rec.Address == "" {
				rec.Address = n.Terminal
			}
			a.state.Terminals[rec.Address] = &rec
			a.tryAdoptTerminal(ctx, &rec)
		} else if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Labels = d.Labels
			a.tryAdoptTerminal(ctx, t)
		}
		// Keep writtenSeen monotonic with echoed herdr.seen values from other clients,
		// and keep notification read/unread state in lockstep with herdr.seen.
		if t := a.state.Terminals[n.Terminal]; t != nil {
			if echoed, ok := state.ParseSeenTurn(t); ok {
				if prev, exists := a.writtenSeen[n.Terminal]; exists && echoed < prev {
					// Another client explicitly marked unread (lower write) -> honor it!
					a.writtenSeen[n.Terminal] = echoed
				}
				if t.Turn > echoed {
					if !a.state.HasUnreadNotification(n.Terminal) {
						a.state.EnsureUnreadNotification(n.Terminal)
					}
				} else {
					a.state.MarkTerminalNotificationsRead(n.Terminal)
					if _, pane, found := a.state.FindPaneByTerminal(n.Terminal); found && pane != nil {
						pane.SeenSeq = pane.LastStatusChangeSeq
					}
				}
			}
		}
		a.state.SyncTerminalNotificationState(n.Terminal)
		a.syncSeenLabels()
		a.scheduleSnoozeWake()

	case "size":
		var d struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Cols = d.Cols
			t.Rows = d.Rows
		}
		if d.Cols > 0 && d.Rows > 0 {
			a.syncTerminalPTYSize(n.Terminal, int(d.Cols), int(d.Rows))
		}

	case "foreground":
		var fg *hc.Foreground
		if err := json.Unmarshal(n.Data, &fg); err != nil {
			return
		}
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Foreground = fg
			a.state.TouchTerminalActivity(n.Terminal, uint64(time.Now().UnixMilli()))
			if fg != nil && fg.Cwd != "" {
				if _, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
					pane.LastKnownCwd = fg.Cwd
					if _, _, fp := a.state.FocusedPane(); fp != nil && fp.ID == pane.ID {
						a.syncDrawerWorkspace(ctx)
					}
				}
			}
		}

	case "doc":
		var d struct {
			Name    string `json:"name"`
			Version uint64 `json:"version"`
		}
		if err := json.Unmarshal(n.Data, &d); err != nil {
			return
		}
		if d.Name == state.HerdrAppDocName && a.currentClient() != nil {
			a.fetchHerdrAppDocAsync(ctx, n.Machine)
		}
	}
}

func (a *App) autoCloseTerminalPanes(ctx context.Context, addr string) {
	if addr == "" {
		return
	}
	for {
		loc, pane, ok := a.state.FindPaneByTerminal(addr)
		if !ok || pane == nil {
			return
		}
		hasOther := len(a.state.Workspaces) > 1 ||
			len(a.state.Workspaces[loc.WorkspaceIdx].Tabs) > 1 ||
			a.state.Workspaces[loc.WorkspaceIdx].Tabs[loc.TabIdx].Layout.PaneCount() > 1
		a.closePaneByLocation(ctx, loc, pane.ID)
		if !hasOther {
			// Very last pane in the last tab/workspace exited -> exit ship cleanly (tmux/zellij convention).
			a.quit = true
			return
		}
	}
}

func (a *App) fetchHerdrAppDocAsync(ctx context.Context, machine string) {
	c := a.currentClient()
	if c == nil {
		return
	}
	go func() {
		dctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		res, err := c.DocGet(dctx, state.HerdrAppDocName, machine)
		if err != nil || len(res.Value) == 0 || string(res.Value) == "null" {
			return
		}
		a.post(func() {
			a.herdrAppDocs[machine] = res.Value
			changed := a.state.SyncHerdrAppNames(machine, res.Value)
			pruned := a.state.PruneHerdrAppClosedTabs(machine, res.Value)
			for _, pid := range pruned {
				a.disposePaneRuntime(pid)
			}
			if len(pruned) > 0 {
				changed = true
				a.recomputeAndSync(ctx)
			}
			if changed {
				a.state.StateDirty = true
				a.syncWhereLabels()
				a.markDirty()
			}
		})
	}()
}

func (a *App) refreshHerdrAppDocs() {
	if a.currentClient() == nil {
		return
	}
	bg := a.bgCtx()
	a.fetchHerdrAppDocAsync(bg, "")
	for _, mc := range a.state.Machines {
		if mc.Name != "" {
			a.fetchHerdrAppDocAsync(bg, mc.Name)
		}
	}
}

func (a *App) isTerminalVisible(addr string) bool {
	if addr == "" {
		return false
	}
	tab := a.state.CurrentTab()
	if tab == nil {
		return false
	}
	for _, pr := range a.geom.Panes {
		if p := tab.Panes[pr.ID]; p != nil && p.TerminalAddr == addr {
			return true
		}
	}
	return false
}

// syncSeenLabels writes `herdr.seen=<turn>` for visible agent terminals (once per turn while
// continuously visible, only raising it or populating when missing) per herdr-app/docs/labels.md.
func (a *App) syncSeenLabels() {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected || !a.windowFocused {
		return
	}
	tab := a.state.CurrentTab()
	looking := make(map[string]bool)
	if tab != nil {
		for _, pr := range a.geom.Panes {
			if p := tab.Panes[pr.ID]; p != nil && p.TerminalAddr != "" {
				looking[p.TerminalAddr] = true
			}
		}
	}
	for addr := range a.lookedTurn {
		if !looking[addr] {
			delete(a.lookedTurn, addr)
		}
	}
	for addr := range looking {
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			continue
		}
		if t.Status == nil && !t.Reported && t.Turn == 0 {
			continue
		}
		turn := t.Turn
		if prevLooked, ok := a.lookedTurn[addr]; ok && prevLooked == turn {
			continue
		}
		a.lookedTurn[addr] = turn

		labelSeen, hasLabel := state.ParseSeenTurn(t)
		knownSeen := labelSeen
		if w, ok := a.writtenSeen[addr]; ok && (!hasLabel || w > knownSeen) {
			knownSeen = w
			hasLabel = true
		}
		if hasLabel && knownSeen >= turn {
			continue
		}

		// Optimistically update local label & cache so UI transitions immediately.
		a.writtenSeen[addr] = turn
		if t.Labels == nil {
			t.Labels = make(map[string]string)
		}
		turnStr := strconv.FormatUint(turn, 10)
		t.Labels["herdr.seen"] = turnStr
		a.state.MarkTerminalNotificationsRead(addr)
		if _, pane, found := a.state.FindPaneByTerminal(addr); found && pane != nil && pane.SeenSeq < pane.LastStatusChangeSeq {
			pane.SeenSeq = pane.LastStatusChangeSeq
		}
		a.markDirty()

		addrCopy := addr
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": turnStr}); err != nil {
				a.post(func() {
					if a.writtenSeen[addrCopy] == turn {
						delete(a.writtenSeen, addrCopy)
						delete(a.lookedTurn, addrCopy)
					}
				})
			}
		}()
	}
}

// syncWhereLabels maintains the `where` label ("<space> / <tab>") on every mounted terminal
// and its descendant sub-agents, writing only when the value actually changes.
func (a *App) syncWhereLabels() {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	want := make(map[string]string)
	for _, ws := range a.state.Workspaces {
		for ti, tab := range ws.Tabs {
			place := state.WhereLabelForTab(ws, ti)
			for _, pane := range tab.Panes {
				if pane != nil && pane.TerminalAddr != "" {
					want[pane.TerminalAddr] = place
				}
			}
		}
	}
	// Sub-agents inherit their mounted parent's `where` label.
	for addr, t := range a.state.Terminals {
		if t == nil || !t.IsLive() {
			continue
		}
		if _, ok := want[addr]; ok {
			continue
		}
		cur := addr
		for hop := 0; hop < 32; hop++ {
			rec := a.state.Terminals[cur]
			if rec == nil || rec.Parent == nil || *rec.Parent == "" || *rec.Parent == cur {
				break
			}
			if place, ok := want[*rec.Parent]; ok {
				want[addr] = place
				break
			}
			cur = *rec.Parent
		}
	}
	for addr := range a.writtenWhere {
		if t := a.state.Terminals[addr]; t == nil || !t.IsLive() {
			delete(a.writtenWhere, addr)
		}
	}
	for addr, place := range want {
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			continue
		}
		if a.writtenWhere[addr] == place {
			continue
		}
		if t.Labels != nil && t.Labels["where"] == place {
			a.writtenWhere[addr] = place
			continue
		}
		a.writtenWhere[addr] = place
		addrCopy, placeCopy := addr, place
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"where": placeCopy}); err != nil {
				a.post(func() {
					if a.writtenWhere[addrCopy] == placeCopy {
						delete(a.writtenWhere, addrCopy)
					}
				})
			}
		}()
	}
}

// tryAdoptTerminal adopts live terminals labeled with `herdr.space` without stealing focus.
func (a *App) tryAdoptTerminal(ctx context.Context, t *hc.Terminal) {
	if t == nil || !t.IsLive() || a.closingAddrs[t.Address] || a.detachingAddrs[t.Address] > 0 {
		return
	}
	adopted, wsIdx, tabIdx, _ := a.state.AdoptLiveTerminal(t, a.herdrAppDocs)
	if !adopted {
		return
	}
	if a.cfg.KeepTerminals && !t.Keep {
		if c := a.currentClient(); c != nil {
			addrCopy := t.Address
			go func() {
				kctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
				defer cancel()
				_ = c.KeepTerminal(kctx, addrCopy, true)
			}()
		}
	}
	// Only re-attach/recompute panes if the adopted terminal landed in the currently active tab.
	if wsIdx == a.state.ActiveWorkspace {
		if ws := a.state.CurrentWorkspace(); ws != nil && tabIdx == ws.ActiveTab {
			a.recomputeAndSync(ctx)
		}
	}
	a.syncWhereLabels()
}

// togglePinFocusedAgent toggles the shared `herdr.pinned` label on the focused pane's terminal
// (or the highlighted HERD agent when invoked from HERD navigation).
func (a *App) togglePinFocusedAgent(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	a.togglePinTerminal(addr)
}

// togglePinTerminal toggles the shared `herdr.pinned` label on terminal addr.
func (a *App) togglePinTerminal(addr string) {
	if addr == "" {
		return
	}
	t := a.state.Terminals[addr]
	if t == nil {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2*time.Second)
		return
	}
	nextPinned := !state.IsTerminalPinned(t)
	val := ""
	if nextPinned {
		val = "1"
	}
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	if nextPinned {
		t.Labels["herdr.pinned"] = "1"
		a.state.SetToast("Pinned "+t.DisplayName(), false, 2*time.Second)
	} else {
		delete(t.Labels, "herdr.pinned")
		a.state.SetToast("Unpinned "+t.DisplayName(), false, 2*time.Second)
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.pinned": val}); err != nil {
			a.post(func() {
				a.state.SetToast("pin failed: "+err.Error(), true, 3*time.Second)
				a.markDirty()
			})
		}
	}()
}

// isTerminalCurrentlyUnread reports whether addr currently presents an unread / unseen state
// via `herdr.seen < turn`, local pane status sequence, or unread notifications.
func (a *App) isTerminalCurrentlyUnread(addr string) bool {
	if addr == "" {
		return false
	}
	t := a.state.Terminals[addr]
	_, pane, _ := a.state.FindPaneByTerminal(addr)
	if _, _, _, _, unseen := state.EffectiveTerminalStatus(t, pane); unseen {
		return true
	}
	if seenTurn, ok := state.ParseSeenTurn(t); ok && t != nil && t.Turn > seenTurn {
		return true
	}
	return a.state.HasUnreadNotification(addr)
}

// applyTerminalReadUnread applies a "toggle", "unread", or "read" state transition to addr.
// When syncRPC is true, the `herdr.seen` label write executes synchronously and returns any RPC error.
func (a *App) applyTerminalReadUnread(addr, mode string, syncRPC bool) (finalUnread bool, msg string, err error) {
	t := a.state.Terminals[addr]
	if t == nil {
		return false, "", fmt.Errorf("terminal %q not found", addr)
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return false, "", errors.New("not connected to herdr-core")
	}
	_, pane, _ := a.state.FindPaneByTerminal(addr)

	currentlyUnread := a.isTerminalCurrentlyUnread(addr)
	var wantUnread bool
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "toggle":
		wantUnread = !currentlyUnread
	case "unread", "on", "true", "1":
		wantUnread = true
	case "read", "off", "false", "0":
		wantUnread = false
	default:
		return false, "", fmt.Errorf("invalid mode %q (want toggle|unread|read)", mode)
	}

	if !wantUnread {
		// Mark read: raise `herdr.seen` to t.Turn, clear local pane unseen seq & alert inbox notifications.
		wantSeen := t.Turn
		seenStr := strconv.FormatUint(wantSeen, 10)
		a.lookedTurn[addr] = t.Turn
		a.writtenSeen[addr] = wantSeen
		if t.Labels == nil {
			t.Labels = make(map[string]string)
		}
		t.Labels["herdr.seen"] = seenStr
		if pane != nil {
			pane.SeenSeq = pane.LastStatusChangeSeq
		}
		a.state.MarkTerminalNotificationsRead(addr)
		toastMsg := "Marked " + t.DisplayName() + " read"

		if syncRPC {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if lerr := c.LabelTerminal(lctx, addr, map[string]string{"herdr.seen": seenStr}); lerr != nil {
				return false, "", lerr
			}
			return false, toastMsg, nil
		}
		addrCopy := addr
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if lerr := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": seenStr}); lerr != nil {
				a.post(func() {
					a.state.SetToast("mark read failed: "+lerr.Error(), true, 3*time.Second)
					a.markDirty()
				})
			}
		}()
		return false, toastMsg, nil
	}

	// Mark unread: lower `herdr.seen` to `turn - 1` (per herdr-app/docs/labels.md) so both ship and
	// herdr-app reflect unread state. For turn 0 blocked/error/done terminals, fall back to local seq.
	if t.Turn == 0 {
		if pane != nil && t.Status != nil && (t.Status.State == "blocked" || t.Status.State == "error" || t.Status.State == "done") {
			pane.LastStatusChangeSeq = a.state.NextStatusSeq()
			if pane.SeenSeq >= pane.LastStatusChangeSeq {
				pane.SeenSeq = 0
			}
			a.state.EnsureUnreadNotification(addr)
			return true, "Marked " + t.DisplayName() + " unread", nil
		}
		return false, "", errors.New("nothing finished yet (turn 0)")
	}

	wantSeen := t.Turn - 1
	seenStr := strconv.FormatUint(wantSeen, 10)
	// Keep lookedTurn pinned to t.Turn so syncSeenLabels does not immediately undo mark-unread
	// while the pane stays visible.
	a.lookedTurn[addr] = t.Turn
	a.writtenSeen[addr] = wantSeen
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	t.Labels["herdr.seen"] = seenStr
	if pane != nil && t.Status != nil && (t.Status.State == "blocked" || t.Status.State == "error") {
		pane.LastStatusChangeSeq = a.state.NextStatusSeq()
		if pane.SeenSeq >= pane.LastStatusChangeSeq {
			pane.SeenSeq = 0
		}
	}
	a.state.EnsureUnreadNotification(addr)
	toastMsg := "Marked " + t.DisplayName() + " unread"

	if syncRPC {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if lerr := c.LabelTerminal(lctx, addr, map[string]string{"herdr.seen": seenStr}); lerr != nil {
			return false, "", lerr
		}
		return true, toastMsg, nil
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if lerr := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": seenStr}); lerr != nil {
			a.post(func() {
				a.state.SetToast("mark unread failed: "+lerr.Error(), true, 3*time.Second)
				a.markDirty()
			})
		}
	}()
	return true, toastMsg, nil
}

// renameAgent sets (or clears when empty) a custom agent/terminal name via the `ship.name`
// herdr-core label (since herdr-core has no terminal.rename RPC) and syncs any mounted pane's
// CustomName so HERD, pane headers, auto-named tabs, Board, and restarts stay in sync.
func (a *App) renameAgent(addr, name string, syncRPC bool) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errors.New("no target agent")
	}
	t := a.state.Terminals[addr]
	if t == nil {
		return fmt.Errorf("terminal %q not found", addr)
	}
	trimmed := strings.TrimSpace(name)
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	if trimmed == "" {
		delete(t.Labels, "ship.name")
	} else {
		t.Labels["ship.name"] = trimmed
	}
	if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil {
		pane.CustomName = trimmed
		a.state.StateDirty = true
	}

	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		if syncRPC {
			return errors.New("not connected to herdr-core")
		}
		return nil
	}
	if syncRPC {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		return c.LabelTerminal(lctx, addr, map[string]string{"ship.name": trimmed})
	}
	addrCopy, valCopy := addr, trimmed
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"ship.name": valCopy}); err != nil {
			a.post(func() {
				a.state.SetToast("rename agent failed: "+err.Error(), true, 3*time.Second)
				a.markDirty()
			})
		}
	}()
	return nil
}

// openRenameAgentModal opens the Rename Agent prompt targeting the highlighted HERD agent (when
// fromHerd is true) or the focused terminal pane.
func (a *App) openRenameAgentModal(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	if addr == "" {
		return
	}
	t := a.state.Terminals[addr]
	_, pane, _ := a.state.FindPaneByTerminal(addr)
	cur := state.TerminalCustomName(t, pane)
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Rename Agent (" + addr + ")",
		Prompt:      "Agent name (saved via ship.name label; empty resets to auto):",
		Query:       cur,
		InputAction: state.InputRenameAgent,
		TargetAddr:  addr,
	}
}

// toggleFocusedReadUnread toggles unread/read state for the highlighted HERD agent (when fromHerd)
// or the focused terminal pane.
func (a *App) toggleFocusedReadUnread(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	if addr == "" {
		return
	}
	_, msg, err := a.applyTerminalReadUnread(addr, "toggle", false)
	if err != nil {
		isErr := !strings.Contains(err.Error(), "turn 0")
		a.state.SetToast(err.Error(), isErr, 2*time.Second)
		return
	}
	if msg != "" {
		a.state.SetToast(msg, false, 2*time.Second)
	}
}

func (a *App) closePaneByLocation(ctx context.Context, loc state.PaneLocation, paneID layout.PaneID) {
	if loc.WorkspaceIdx < 0 || loc.WorkspaceIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	if loc.TabIdx < 0 || loc.TabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[loc.TabIdx]
	a.disposePaneRuntime(paneID)
	if tab.Layout.PaneCount() > 1 {
		tab.Layout.ClosePane(paneID)
		delete(tab.Panes, paneID)
		tab.Zoomed = false
	} else {
		a.state.CloseTab(loc.WorkspaceIdx, loc.TabIdx)
	}
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
}

func (a *App) disposePaneRuntime(paneID layout.PaneID) {
	a.paneCache.Drop(paneID)
	a.runtimesMu.Lock()
	rt := a.runtimes[paneID]
	delete(a.runtimes, paneID)
	a.runtimesMu.Unlock()
	if rt != nil {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
	}
}

func (a *App) persistDoc(ctx context.Context, c *hc.Client, doc state.PersistedDoc, version uint64) {
	newVer, err := a.persistDocSnapshot(ctx, c, doc, version)
	a.post(func() {
		a.persistInFlight = false
		if err == nil {
			a.state.DocVersion = newVer
		} else {
			// Retain dirty state so the next persist tick retries after transient failures.
			a.state.StateDirty = true
		}
	})
}

// persistDocSync saves layout state directly from the UI loop goroutine (used during clean detach
// after the event loop has exited so a.post cannot deadlock).
func (a *App) persistDocSync(ctx context.Context) {
	c := a.currentClient()
	if c == nil {
		return
	}
	doc := a.state.ExportDoc()
	if newVer, err := a.persistDocSnapshot(ctx, c, doc, a.state.DocVersion); err == nil {
		a.state.DocVersion = newVer
		a.state.StateDirty = false
	}
}

func (a *App) persistDocSnapshot(ctx context.Context, c *hc.Client, doc state.PersistedDoc, version uint64) (uint64, error) {
	newVer, err := c.DocSet(ctx, state.DocName, doc, version, "")
	if err != nil {
		// Retry once on optimistic concurrency conflict.
		var rpcErr *hc.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Data.Kind == "conflict" {
			if cur, gerr := c.DocGet(ctx, state.DocName, ""); gerr == nil {
				if nv, serr := c.DocSet(ctx, state.DocName, doc, cur.Version, ""); serr == nil {
					return nv, nil
				}
			}
		}
		return 0, err
	}
	return newVer, nil
}

// Spawn helpers wired to herdr-core

func (a *App) spawnTerminalFor(ctx context.Context, cwd, machine, spaceID, tabID string, argv []string, line string, cols, rows int) (hc.Terminal, error) {
	c := a.currentClient()
	if c == nil {
		return hc.Terminal{}, errors.New("not connected to herdr-core")
	}
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	labels := map[string]string{"herdr.seen": "0"}
	if localSp := state.LocalLabelID(spaceID, machine); localSp != "" {
		labels["herdr.space"] = localSp
	}
	if localTb := state.LocalLabelID(tabID, machine); localTb != "" {
		labels["herdr.tab"] = localTb
	}
	params := hc.RunParams{
		Argv:   argv,
		Line:   line,
		Cwd:    cwd,
		On:     machine,
		Keep:   a.cfg.KeepTerminals,
		Labels: labels,
		Size:   &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
	}
	if disp := a.currentDisplayFacts(); !displayEmpty(disp) {
		params.Display = &disp
	}
	t, err := c.RunTerminal(ctx, params)
	if err != nil {
		return hc.Terminal{}, err
	}
	a.state.Terminals[t.Address] = &t
	return t, nil
}

func (a *App) createWorkspace(ctx context.Context, path, machine string) {
	cwd := strings.TrimSpace(path)
	if cwd == "" && machine == "" {
		cwd = a.opts.InitialCwd
	}
	if machine == "" && strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	spaceID := a.state.NewSharedSpaceID(machine)
	tabID := a.state.NewSharedTabID(machine)
	t, err := a.spawnTerminalFor(ctx, cwd, machine, spaceID, tabID, nil, "", cols, rows)
	if err != nil {
		a.state.SetToast("new workspace failed: "+state.MaskTargetIP(err.Error()), true, 4*time.Second)
		return
	}
	name := filepath.Base(cwd)
	if name == "" || name == "." || name == "/" {
		if machine != "" {
			name = state.MaskTargetIP(machine)
		} else {
			name = "workspace"
		}
	}
	ws, tab, _ := a.state.AddWorkspace(name, cwd, machine, t.Address)
	if ws != nil {
		ws.SourceSpaceID = spaceID
	}
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) createTab(ctx context.Context) {
	a.createTabWithArgv(ctx, nil, "")
}

func (a *App) createTabWithArgv(ctx context.Context, argv []string, line string) {
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		a.createWorkspace(ctx, a.opts.InitialCwd, "")
		return
	}
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	tabID := a.state.NewSharedTabID(ws.Machine)
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, ws.Cwd, ws.Machine, ws.SourceSpaceID, tabID, argv, line, cols, rows)
	if err != nil {
		a.state.SetToast("new tab failed: "+err.Error(), true, 4*time.Second)
		return
	}
	tab, _ := a.state.AddTab(a.state.ActiveWorkspace, "", t.Address)
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) emitHostAlert(addr, title, body string) {
	if a.cfg.Notifications == "off" && !a.cfg.BellOnAlert {
		return
	}
	now := time.Now()
	if last, ok := a.lastAlertAt[addr]; ok && now.Sub(last) < 2*time.Second {
		return
	}
	a.lastAlertAt[addr] = now
	fn := a.alertFn
	if fn == nil {
		fn = ui.SendHostAlert
	}
	mode := a.cfg.Notifications
	bell := a.cfg.BellOnAlert
	screen := a.screen
	go fn(mode, bell, screen, title, body)
}

func (a *App) installedAgentsForCurrentWorkspace() map[string]bool {
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	if m, ok := a.installedAgents[machine]; ok {
		return m
	}
	if machine == "" {
		found := programs.DetectLocalInstalled(programs.StartableAgents())
		a.installedAgents[""] = found
		return found
	}
	return nil
}

func (a *App) openLauncher(ctx context.Context) {
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	if len(a.state.Templates) == 0 {
		if c := a.currentClient(); c != nil {
			tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if tpls, err := c.ListTemplates(tctx); err == nil {
				a.state.Templates = tpls
			}
			cancel()
		}
	}
	installed := a.installedAgentsForCurrentWorkspace()
	if machine != "" && installed == nil {
		if c := a.currentClient(); c != nil {
			agents := programs.StartableAgents()
			script := programs.BuildRemoteDetectScript(agents)
			mName := machine
			go func() {
				ectx, cancel := context.WithTimeout(a.bgCtx(), 5*time.Second)
				defer cancel()
				res, err := c.Exec(ectx, hc.ExecParams{On: mName, Line: script})
				if err != nil {
					return
				}
				found, ok := programs.ParseRemoteDetectOutput(agents, decodeExecOutput(res.Stdout))
				if !ok {
					return
				}
				a.post(func() {
					a.installedAgents[mName] = found
					if a.state.Modal != nil && a.state.Modal.Kind == state.ModalLauncher {
						if ws := a.state.CurrentWorkspace(); ws != nil && ws.Machine == mName {
							a.state.Modal.LauncherItems = a.state.BuildLauncherItems(found, a.state.Modal.Query)
							a.markDirty()
						}
					}
				})
			}()
		}
	}
	a.state.Modal = &state.ModalState{
		Kind:          state.ModalLauncher,
		Title:         "Launch Agent / Terminal",
		LauncherItems: a.state.BuildLauncherItems(installed, ""),
	}
}

func (a *App) launchItem(ctx context.Context, item state.LauncherItem, target string, model string, taskPrompt string) {
	if item.Error != "" {
		a.state.SetToast(fmt.Sprintf("Template %s has error: %s", item.Name, item.Error), true, 4*time.Second)
		return
	}
	if !item.Installed {
		a.state.SetToast(item.Name+" is not installed", true, 3*time.Second)
		return
	}
	if item.Kind == "template" {
		a.launchTemplateAsync(ctx, item.Name, target, taskPrompt)
		return
	}
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	var argv []string
	switch item.Kind {
	case "shell":
		argv = nil
	case "agent":
		argv = programs.WrapAgentArgvWithOptions(item.Argv, model, nil, taskPrompt, machine)
	}
	switch target {
	case "split-v":
		a.splitFocused(ctx, layout.SplitVertical, argv, "")
	case "split-h":
		a.splitFocused(ctx, layout.SplitHorizontal, argv, "")
	default:
		a.createTabWithArgv(ctx, argv, "")
	}
}

// modelsForLauncherItem delegates to the shared state.ModelsForLauncherItem helper.
func (a *App) modelsForLauncherItem(it state.LauncherItem) []string {
	return state.ModelsForLauncherItem(a.cfg, it)
}

// buildSquadRecipe converts queued ModalLauncher SquadPanes into a single-tab RecipeConfig
// with balanced equal-width side-by-side splits, per-pane agent/model, and optional {{task}} on pane 0.
func buildSquadRecipe(name string, panes []state.SquadPaneSpec, includeTaskPlaceholder bool) config.RecipeConfig {
	recName := strings.TrimSpace(name)
	if recName == "" {
		recName = "squad"
	}
	n := len(panes)
	rPanes := make([]config.RecipePaneConfig, 0, n)
	for i, sp := range panes {
		rp := config.RecipePaneConfig{
			Name:  strings.TrimSpace(sp.Item.Name),
			Model: strings.TrimSpace(sp.Model),
		}
		if sp.Item.Kind == "agent" {
			if sp.Item.Program.Key != "" {
				rp.Agent = sp.Item.Program.Key
			} else if len(sp.Item.Argv) > 0 {
				rp.Agent = sp.Item.Argv[0]
			}
			if i == 0 && includeTaskPlaceholder {
				rp.Task = "{{task}}"
			}
		}
		if i > 0 {
			rp.Split = "vertical"
			rp.Target = i - 1
			// Split the trailing pane so the kept pane gets 1/(n-i+1) of the remaining width,
			// yielding equal-width columns across all n panes (for n<=6, ratio >= 0.17).
			rem := n - i + 1
			if rem > 1 {
				rp.Ratio = float64(int(100.0/float64(rem)+0.5)) / 100.0
			}
		}
		rPanes = append(rPanes, rp)
	}
	tabName := recName
	if tabName == "squad" && len(panes) > 0 {
		names := make([]string, 0, len(panes))
		for _, sp := range panes {
			if n := strings.TrimSpace(sp.Item.Name); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			tabName = strings.Join(names, "+")
			if runes := []rune(tabName); len(runes) > 26 {
				tabName = string(runes[:25]) + "…"
			}
		}
	}
	return config.RecipeConfig{
		Name: recName,
		Tabs: []config.RecipeTabConfig{{
			Name:  tabName,
			Panes: rPanes,
		}},
	}
}

func (a *App) launchSquadTab(ctx context.Context, panes []state.SquadPaneSpec, task string) {
	if len(panes) == 0 {
		return
	}
	if len(panes) == 1 {
		a.launchItem(ctx, panes[0].Item, "tab", panes[0].Model, task)
		return
	}
	rec := buildSquadRecipe("squad", panes, false)
	if err := a.LaunchRecipeWithTask(ctx, rec, "", "", task, true); err != nil {
		a.state.SetToast("Squad launch failed: "+err.Error(), true, 4*time.Second)
		return
	}
	a.state.SetToast(fmt.Sprintf("Launched Squad tab (%d panes)", len(panes)), false, 2500*time.Millisecond)
}

// launchTemplateAsync runs a herdr-core template launch off the TUI event loop so
// template + task readiness waits (up to 60s in hc) never freeze the UI.
func (a *App) launchTemplateAsync(ctx context.Context, tplName, target, taskPrompt string) {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2500*time.Millisecond)
		return
	}
	task := strings.TrimSpace(taskPrompt)
	argv := []string{tplName}
	if task != "" {
		argv = append(argv, task)
	}

	ws, curTab, curPane := a.state.FocusedPane()
	wsID := ""
	targetTabID := ""
	machine := ""
	cwd := a.opts.InitialCwd
	spaceID := ""
	sourceTabID := ""
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	isSplit := target == "split-v" || target == "split-h"
	splitDir := layout.SplitVertical
	if target == "split-h" {
		splitDir = layout.SplitHorizontal
	}

	if ws != nil {
		wsID = ws.ID
		machine = ws.Machine
		cwd = ws.Cwd
		if ws.SourceSpaceID == "" {
			ws.SourceSpaceID = a.state.NewSharedSpaceID(machine)
		}
		spaceID = ws.SourceSpaceID
		if isSplit && curTab != nil {
			targetTabID = curTab.ID
			if curTab.SourceTabID == "" {
				curTab.SourceTabID = a.state.NewSharedTabID(machine)
			}
			sourceTabID = curTab.SourceTabID
			if curPane != nil && curPane.LastKnownCwd != "" {
				cwd = curPane.LastKnownCwd
			}
			for _, pr := range a.geom.Panes {
				if pr.IsFocused {
					if splitDir == layout.SplitVertical {
						cols = maxInt(10, pr.Inner.W/2)
						rows = maxInt(4, pr.Inner.H)
					} else {
						cols = maxInt(10, pr.Inner.W)
						rows = maxInt(4, pr.Inner.H/2)
					}
					break
				}
			}
		} else {
			sourceTabID = a.state.NewSharedTabID(machine)
		}
	} else {
		spaceID = a.state.NewSharedSpaceID("")
		sourceTabID = a.state.NewSharedTabID("")
	}

	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	labels := map[string]string{"herdr.seen": "0"}
	if localSp := state.LocalLabelID(spaceID, machine); localSp != "" {
		labels["herdr.space"] = localSp
	}
	if localTb := state.LocalLabelID(sourceTabID, machine); localTb != "" {
		labels["herdr.tab"] = localTb
	}
	params := hc.RunParams{
		Argv:   argv,
		Cwd:    cwd,
		On:     machine,
		Keep:   a.cfg.KeepTerminals,
		Labels: labels,
		Size:   &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
	}
	if disp := a.currentDisplayFacts(); !displayEmpty(disp) {
		params.Display = &disp
	}

	if task != "" {
		a.state.SetToast(fmt.Sprintf("Launching %s with task…", tplName), false, 3*time.Second)
	} else {
		a.state.SetToast(fmt.Sprintf("Launching %s…", tplName), false, 2*time.Second)
	}

	parentCtx := a.bgCtx()
	go func() {
		rctx, cancel := context.WithTimeout(parentCtx, 75*time.Second)
		defer cancel()
		t, err := c.RunTerminal(rctx, params)
		a.post(func() {
			if err != nil {
				a.state.SetToast(fmt.Sprintf("Launch %s failed: %s", tplName, err.Error()), true, 4*time.Second)
				a.markDirty()
				return
			}
			a.state.Terminals[t.Address] = &t

			wsIdx := -1
			for i, w := range a.state.Workspaces {
				if w != nil && w.ID == wsID {
					wsIdx = i
					break
				}
			}
			if wsIdx < 0 && len(a.state.Workspaces) > 0 {
				if cur := a.state.CurrentWorkspace(); cur != nil && cur.Machine == machine {
					wsIdx = a.state.ActiveWorkspace
				}
			}

			if wsIdx < 0 {
				name := filepath.Base(cwd)
				if name == "" || name == "." || name == "/" {
					name = "workspace"
				}
				nws, ntab, _ := a.state.AddWorkspace(name, cwd, machine, t.Address)
				if nws != nil {
					nws.SourceSpaceID = spaceID
				}
				if ntab != nil {
					ntab.SourceTabID = sourceTabID
				}
			} else if isSplit && wsIdx == a.state.ActiveWorkspace &&
				a.state.Workspaces[wsIdx].CurrentTab() != nil &&
				a.state.Workspaces[wsIdx].CurrentTab().ID == targetTabID {
				a.state.SplitFocusedPane(splitDir, t.Address)
			} else {
				focus := wsIdx == a.state.ActiveWorkspace
				ntab, _ := a.state.AddTabWithFocus(wsIdx, "", t.Address, focus)
				if ntab != nil {
					ntab.SourceTabID = sourceTabID
				}
			}

			a.recomputeAndSync(a.bgCtx())
			a.syncWhereLabels()
			a.handleFirstMessageOutcome(&t, tplName, task)
			a.markDirty()
		})
	}()
}

func (a *App) handleFirstMessageOutcome(t *hc.Terminal, name, task string) {
	if t == nil || t.FirstMessage == nil {
		return
	}
	if name == "" {
		name = t.DisplayName()
	}
	if !t.FirstMessage.Sent {
		reason := "agent not ready"
		if t.FirstMessage.Reason != nil && strings.TrimSpace(*t.FirstMessage.Reason) != "" {
			reason = strings.TrimSpace(*t.FirstMessage.Reason)
		}
		if task != "" {
			if a.failedFirstTasks == nil {
				a.failedFirstTasks = make(map[string]string)
			}
			a.failedFirstTasks[t.Address] = task
		}
		if loc, _, ok := a.state.FindPaneByTerminal(t.Address); ok {
			a.state.PushNotification(loc, "error", fmt.Sprintf("Task not sent (%s)", reason))
		}
		a.state.SetToast(fmt.Sprintf("%s: task not sent (%s) — press r or prefix+i to resend", name, reason), true, 5*time.Second)
		return
	}
	if t.FirstMessage.Started != nil && !*t.FirstMessage.Started {
		a.state.SetToast(fmt.Sprintf("%s: task sent, but agent did not start working", name), true, 4*time.Second)
	}
}

func (a *App) pasteClipboardImage(ctx context.Context, explicit bool) {
	ws, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	paneID := pane.ID
	addr := pane.TerminalAddr
	machine := ""
	if ws != nil {
		machine = ws.Machine
	}
	c := a.currentClient()
	connected := c != nil && a.state.CoreConnected && addr != ""

	parentCtx := a.bgCtx()
	go func() {
		rctx, cancel := context.WithTimeout(parentCtx, 3*time.Second)
		defer cancel()
		img, err := ui.ReadClipboardImage(rctx)
		if err != nil {
			if explicit {
				a.post(func() {
					a.state.SetToast("No image in clipboard", false, 2*time.Second)
					a.markDirty()
				})
			}
			return
		}
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		ext := strings.TrimSpace(img.Ext)
		if ext == "" {
			ext = "png"
		}
		name := fmt.Sprintf("clip-%s-%s.%s", time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:]), ext)

		// Prefer herdr-core's native terminal.put (up to 8 MB, works on local/Linux/macOS/Windows
		// terminals, zero shell escaping, auto-cleaned when the terminal exits).
		if connected {
			if len(img.Bytes) > hc.MaxPutBytes {
				a.post(func() {
					a.state.SetToast("Image too large for paste (>8 MB)", true, 3*time.Second)
					a.markDirty()
				})
				return
			}
			pctx, pcancel := context.WithTimeout(parentCtx, putTimeoutForBytes(len(img.Bytes)))
			res, perr := c.PutTerminal(pctx, addr, name, img.Bytes)
			pcancel()
			if perr == nil && strings.TrimSpace(res.Path) != "" {
				destPath := formatPutPastePath(strings.TrimSpace(res.Path))
				a.post(func() {
					a.bracketPasteToPane(paneID, destPath)
					label := "Pasted image: " + name
					if machine != "" {
						label = "Pasted remote image: " + name
					}
					a.state.SetToast(label, false, 2*time.Second)
					a.markDirty()
				})
				return
			}
			if machine != "" {
				a.post(func() {
					msg := "Remote image paste failed"
					if perr != nil {
						msg += ": " + perr.Error()
					}
					a.state.SetToast(msg, true, 3500*time.Millisecond)
					a.markDirty()
				})
				return
			}
			// Local fallback if an older herdr-core build does not support terminal.put.
		} else if machine != "" {
			a.post(func() {
				a.state.SetToast("Not connected to herdr-core", true, 3*time.Second)
				a.markDirty()
			})
			return
		}

		path, serr := ui.SaveClipboardImage(img)
		a.post(func() {
			if serr != nil {
				a.state.SetToast("Image paste failed: "+serr.Error(), true, 3*time.Second)
			} else {
				a.bracketPasteToPane(paneID, path)
				a.state.SetToast("Pasted image: "+filepath.Base(path), false, 2*time.Second)
			}
			a.markDirty()
		})
	}()
}

func (a *App) bracketPasteToPane(paneID layout.PaneID, text string) {
	if text == "" {
		return
	}
	payload := append([]byte("\x1b[200~"), []byte(text)...)
	payload = append(payload, []byte("\x1b[201~")...)
	if tab := a.state.CurrentTab(); tab != nil && tab.Broadcast && !tab.Zoomed && len(a.geom.Panes) > 1 {
		a.sendToVisibleTabPanes(payload)
		return
	}
	var stream *hc.Stream
	var pvt *vt.PaneVT
	a.runtimesMu.RLock()
	if rt := a.runtimes[paneID]; rt != nil {
		stream = rt.stream
		pvt = rt.vt
	}
	a.runtimesMu.RUnlock()
	if stream == nil {
		return
	}
	if pvt != nil {
		pvt.ScrollToBottom()
		pvt.ClearSelection()
	}
	_ = stream.SendInput(payload)
}

func (a *App) splitFocused(ctx context.Context, dir layout.SplitDir, argv []string, line string) {
	ws, tab, cur := a.state.FocusedPane()
	if ws == nil || tab == nil {
		return
	}
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	if tab.SourceTabID == "" {
		tab.SourceTabID = a.state.NewSharedTabID(ws.Machine)
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	cols, rows := 80, 24
	for _, pr := range a.geom.Panes {
		if pr.IsFocused {
			if dir == layout.SplitVertical {
				cols = maxInt(10, pr.Inner.W/2)
				rows = maxInt(4, pr.Inner.H)
			} else {
				cols = maxInt(10, pr.Inner.W)
				rows = maxInt(4, pr.Inner.H/2)
			}
			break
		}
	}
	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, ws.SourceSpaceID, tab.SourceTabID, argv, line, cols, rows)
	if err != nil {
		a.state.SetToast("split failed: "+err.Error(), true, 4*time.Second)
		return
	}
	a.state.SplitFocusedPane(dir, t.Address)
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) killTerminalsForClose(addrs []string, syncKill bool) {
	if len(addrs) == 0 {
		return
	}
	for _, addr := range addrs {
		if addr != "" {
			a.closingAddrs[addr] = true
			a.cancelOutputWatch(addr)
			delete(a.failedFirstTasks, addr)
		}
	}
	c := a.currentClient()
	if c == nil {
		return
	}
	if syncKill {
		if !a.state.CoreConnected {
			return
		}
		kctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for _, addr := range addrs {
			if addr == "" || kctx.Err() != nil {
				continue
			}
			if t := a.state.Terminals[addr]; t != nil && !t.IsLive() {
				continue
			}
			_ = c.KillTerminal(kctx, addr)
		}
		return
	}
	addrsCopy := append([]string(nil), addrs...)
	go func() {
		for _, addr := range addrsCopy {
			if addr == "" {
				continue
			}
			kctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			_ = c.KillTerminal(kctx, addr)
			cancel()
		}
	}()
}

func (a *App) closeFocusedPaneNow(ctx context.Context, killTerminal bool) {
	_, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	paneID := pane.ID
	addr, ok := a.state.CloseFocusedPane()
	if !ok {
		return
	}
	a.disposePaneRuntime(paneID)
	quitting := killTerminal && len(a.state.Workspaces) == 0
	if killTerminal && addr != "" {
		a.killTerminalsForClose([]string{addr}, quitting)
	} else if !killTerminal && addr != "" {
		a.clearWhereLabels([]string{addr})
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

// clearWhereLabels clears stale `where`, `herdr.space`, and `herdr.tab` labels on live terminals
// detached via `close --keep` and tags `ship.detached=1` so they stay unmounted across in-flight
// label events, headless `ship ls`, and TUI restarts until explicitly re-mounted.
func (a *App) clearWhereLabels(addrs []string) {
	if len(addrs) == 0 {
		return
	}
	c := a.currentClient()
	var toClear []string
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		delete(a.writtenWhere, addr)
		if t := a.state.Terminals[addr]; t != nil && t.IsLive() {
			if t.Labels == nil {
				t.Labels = make(map[string]string)
			}
			delete(t.Labels, "where")
			delete(t.Labels, "herdr.space")
			delete(t.Labels, "herdr.tab")
			t.Labels["ship.detached"] = "1"
			toClear = append(toClear, addr)
		}
	}
	if c == nil || !a.state.CoreConnected || len(toClear) == 0 {
		return
	}
	for _, addr := range toClear {
		a.detachingAddrs[addr]++
	}
	go func() {
		for _, addr := range toClear {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			_ = c.LabelTerminal(lctx, addr, map[string]string{
				"where":         "",
				"herdr.space":   "",
				"herdr.tab":     "",
				"ship.detached": "1",
			})
			cancel()
			addrCopy := addr
			a.post(func() {
				if n := a.detachingAddrs[addrCopy]; n <= 1 {
					delete(a.detachingAddrs, addrCopy)
				} else {
					a.detachingAddrs[addrCopy] = n - 1
				}
			})
		}
	}()
}

// clearDetachedFlag removes the `ship.detached` marker when a user explicitly re-mounts an
// unmounted terminal (via `ship focus` or `ship pane join`).
func (a *App) clearDetachedFlag(addr string) {
	if addr == "" {
		return
	}
	delete(a.detachingAddrs, addr)
	if t := a.state.Terminals[addr]; t != nil && t.Labels != nil {
		delete(t.Labels, "ship.detached")
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		_ = c.LabelTerminal(lctx, addrCopy, map[string]string{"ship.detached": ""})
		cancel()
	}()
}

func (a *App) closeTabNow(ctx context.Context, wsIdx, tabIdx int, killTerminals, quitIfEmpty bool) {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[tabIdx]
	var addrs []string
	for pid, p := range tab.Panes {
		a.disposePaneRuntime(pid)
		if p.TerminalAddr != "" {
			addrs = append(addrs, p.TerminalAddr)
		}
	}
	a.state.CloseTab(wsIdx, tabIdx)
	quitting := quitIfEmpty && killTerminals && len(a.state.Workspaces) == 0
	if killTerminals {
		a.killTerminalsForClose(addrs, quitting)
	} else {
		a.clearWhereLabels(addrs)
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) closeWorkspaceNow(ctx context.Context, wsIdx int, killTerminals, quitIfEmpty bool) {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[wsIdx]
	var addrs []string
	for _, tab := range ws.Tabs {
		for pid, p := range tab.Panes {
			a.disposePaneRuntime(pid)
			if p.TerminalAddr != "" {
				addrs = append(addrs, p.TerminalAddr)
			}
		}
	}
	a.state.CloseWorkspace(wsIdx)
	quitting := quitIfEmpty && killTerminals && len(a.state.Workspaces) == 0
	if killTerminals {
		a.killTerminalsForClose(addrs, quitting)
	} else {
		a.clearWhereLabels(addrs)
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) editScrollback() {
	_, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	pvt := a.PaneVT(pane.ID)
	if pvt == nil {
		return
	}
	text := pvt.DumpPlainText()
	tmp, err := os.CreateTemp("", "ship-herdr-scrollback-*.txt")
	if err != nil {
		a.state.SetToast("temp file error: "+err.Error(), true, 3*time.Second)
		return
	}
	path := tmp.Name()
	defer os.Remove(path)
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		a.state.SetToast("temp file write error: "+err.Error(), true, 3*time.Second)
		return
	}
	if err := tmp.Close(); err != nil {
		a.state.SetToast("temp file close error: "+err.Error(), true, 3*time.Second)
		return
	}

	editor := strings.TrimSpace(a.cfg.Editor)
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("VISUAL"))
	}
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	parts := splitEditorCommand(editor)

	if err := a.screen.Suspend(); err != nil {
		a.state.SetToast("suspend error: "+err.Error(), true, 3*time.Second)
		return
	}
	argv := buildEditorArgv(parts, path, 0)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run()
	_ = a.screen.Resume()
	if a.cfg.Mouse {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	a.screen.EnablePaste()
	a.screen.EnableFocus()
	a.screen.Sync()
}

func (a *App) rebuildKeymap() {
	km, diags := config.BuildKeymap(a.cfg.Keys)
	a.keymap = km
	if len(diags) > 0 {
		a.state.ConfigDiagnostic = strings.Join(diags, "; ")
	} else {
		a.state.ConfigDiagnostic = ""
	}
}

func (a *App) currentDisplayFacts() hc.Display {
	a.runtimesMu.RLock()
	d := cloneDisplay(a.displayFacts)
	a.runtimesMu.RUnlock()
	return d
}

// refreshHostDisplayForTerminalTheme updates hostDisplay from Omarchy when running
// on theme="terminal" and Omarchy's active theme has changed since hostDisplay was
// last probed/refreshed (or if startup probing produced no host colors).
func (a *App) refreshHostDisplayForTerminalTheme() {
	if a.cfg.Theme != "terminal" {
		return
	}
	sig := config.OmarchyThemeSignature()
	if sig == "" {
		return
	}
	if sig == a.hostDisplayOmarchySig && (a.hostDisplay.Fg != nil || a.hostDisplay.Bg != nil) {
		return
	}
	if omPal, _, ok := config.LoadOmarchyPalette(); ok {
		omPal = config.ApplyFocusColor(omPal, "theme")
		a.hostDisplay = DisplayFactsForPalette(omPal, hc.Display{Cell: a.hostDisplay.Cell})
		a.hostDisplayOmarchySig = sig
	}
}

// syncDisplayFacts recomputes effective Display facts from the active palette/host display
// and sends herdr-core FACTS frames to every attached pane stream whose facts changed,
// allowing herdr-core to emit authoritative DEC mode 2031 (CSI ?997;1|2n) notifications.
func (a *App) syncDisplayFacts() {
	a.refreshHostDisplayForTerminalTheme()
	facts := DisplayFactsForPalette(a.palette, a.hostDisplay)
	type factsTarget struct {
		rt     *paneRuntime
		stream *hc.Stream
	}
	var targets []factsTarget
	a.runtimesMu.Lock()
	a.displayFacts = cloneDisplay(facts)
	if !displayEmpty(facts) {
		for _, rt := range a.runtimes {
			if rt == nil || rt.stream == nil {
				continue
			}
			if !displayEqual(rt.lastDisplayFacts, facts) {
				rt.lastDisplayFacts = cloneDisplay(facts)
				targets = append(targets, factsTarget{rt: rt, stream: rt.stream})
			}
		}
	}
	a.runtimesMu.Unlock()

	for _, tg := range targets {
		s := tg.stream
		f := cloneDisplay(facts)
		tg.rt.enqueueStreamOp(func() { _ = s.SendFacts(f) })
	}
}

func (a *App) checkOmarchyThemeReload() bool {
	isDyn := config.IsDynamicOmarchyTheme(a.cfg.Theme)
	isTerm := a.cfg.Theme == "terminal" && a.omarchyThemeSig != ""
	if !isDyn && !isTerm {
		return false
	}
	sig := config.OmarchyThemeSignature()
	if sig == a.omarchyThemeSig {
		return false
	}
	a.omarchyThemeSig = sig
	if isTerm {
		a.syncDisplayFacts()
		return false
	}
	a.palette = config.PaletteForConfig(a.cfg)
	a.paneCache.Clear()
	a.syncDisplayFacts()
	if a.palette.SourceName != "" {
		a.state.SetToast("Omarchy theme: "+a.palette.SourceName, false, 2200*time.Millisecond)
	}
	return true
}

func (a *App) reloadConfig() {
	cfg, km, diags := config.Load(a.opts.ConfigPath)
	if a.opts.ThemeOverride != "" {
		cfg.Theme = a.opts.ThemeOverride
	}
	if lm := normalizeLayoutOverride(a.opts.LayoutOverride); lm != "" {
		cfg.LayoutMode = lm
	}
	a.cfg = cfg
	a.keymap = km
	a.palette = config.PaletteForConfig(cfg)
	a.omarchyThemeSig = config.OmarchyThemeSignature()
	a.syncDisplayFacts()
	a.state.LayoutMode = cfg.LayoutMode
	a.state.SidebarVisible = cfg.SidebarVisible
	a.state.SidebarWidth = cfg.SidebarWidth
	a.state.SidebarSplitRatio = cfg.SidebarSplitRatio
	a.state.SidebarGroupBy = cfg.SidebarGroupBy
	a.state.SidebarSortBy = cfg.SidebarSortBy
	a.state.SidebarSortDir = cfg.SidebarSortDir
	a.state.SidebarAttentionOnly = cfg.SidebarAttentionOnly
	a.state.TabBarVisible = cfg.ShowTabBar
	a.state.StatusBarVisible = cfg.ShowStatusBar
	if len(diags) > 0 {
		a.state.ConfigDiagnostic = strings.Join(diags, "; ")
		a.state.SetToast("Config reloaded with warnings", true, 3*time.Second)
	} else {
		a.state.ConfigDiagnostic = ""
		a.state.SetToast("Config reloaded", false, 2*time.Second)
	}
}

func (a *App) sendToVisibleTabPanes(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	type sendTarget struct {
		paneID layout.PaneID
		stream *hc.Stream
		pvt    *vt.PaneVT
	}
	tab := a.state.CurrentTab()
	targets := make([]sendTarget, 0, len(a.geom.Panes))
	a.runtimesMu.RLock()
	for _, pr := range a.geom.Panes {
		if rt := a.runtimes[pr.ID]; rt != nil && rt.stream != nil {
			targets = append(targets, sendTarget{
				paneID: pr.ID,
				stream: rt.stream,
				pvt:    rt.vt,
			})
		}
	}
	a.runtimesMu.RUnlock()

	uiChanged := false
	for _, tgt := range targets {
		if tgt.pvt != nil {
			if tgt.pvt.ScrollToBottom() {
				uiChanged = true
			}
			if tgt.pvt.ClearSelection() {
				uiChanged = true
			}
			if tgt.pvt.IsCollapseHolding() && tgt.pvt.UnfreezeViewport() {
				uiChanged = true
			}
		}
		_ = tgt.stream.SendInput(data)
		if tab != nil {
			if p := tab.Panes[tgt.paneID]; p != nil && p.TerminalAddr != "" {
				a.state.MarkTerminalNotificationsRead(p.TerminalAddr)
			}
		}
	}
	a.state.MarkFocusedSeen()
	return uiChanged
}

func (a *App) flushPendingKeys() bool {
	if len(a.pendingKeyBuf) == 0 {
		return false
	}
	payload := a.pendingKeyBuf
	if cap(a.pendingKeyBuf) > 4096 {
		a.pendingKeyBuf = nil
	} else {
		a.pendingKeyBuf = a.pendingKeyBuf[:0]
	}
	return a.sendToFocused(payload)
}

func (a *App) sendToFocused(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	_, tab, pane := a.state.FocusedPane()
	if pane == nil {
		return false
	}
	if tab != nil && tab.Broadcast && !tab.Zoomed && len(a.geom.Panes) > 1 {
		return a.sendToVisibleTabPanes(data)
	}
	var stream *hc.Stream
	var pvt *vt.PaneVT
	a.runtimesMu.RLock()
	if rt := a.runtimes[pane.ID]; rt != nil {
		stream = rt.stream
		pvt = rt.vt
	}
	a.runtimesMu.RUnlock()
	if stream == nil {
		return false
	}
	uiChanged := false
	if pvt != nil {
		if pvt.ScrollToBottom() {
			uiChanged = true
		}
		if pvt.ClearSelection() {
			uiChanged = true
		}
		if pvt.IsCollapseHolding() && pvt.UnfreezeViewport() {
			uiChanged = true
		}
	}
	a.state.MarkFocusedSeen()
	_ = stream.SendInput(data)
	return uiChanged
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
