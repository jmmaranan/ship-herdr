package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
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
	Version           string
	Commit            string
	DiagStore         *diag.Store // optional pre-scrubbed local diagnostics store; nil disables disk logging (e.g. unit tests)
	CrashCleanup      func()      // optional sync.Once-guarded terminal teardown (e.g. screen.Fini) invoked before fatal crash exit
	Session           string
	Socket            string
	ControlSocket     string
	Takeover          bool
	HCBinary          string
	ExtraEnv          []string
	ConfigPath        string
	ThemeOverride     string
	LayoutOverride    string
	InitialCwd        string
	HostDisplay       hc.Display
	HostKittyGraphics bool
	HostKittyShm      bool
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
	kind            mouseDragKind
	preCollapseSize int
	splitPath       []bool
	splitDir        layout.SplitDir
	splitArea       layout.Rect
	paneID          layout.PaneID
	paneInner       layout.Rect
	startRow        int
	startCol        int
	lastRow         int
	lastCol         int
	touchTarget     string
	selectMode      mouseSelectMode
	wordStartCol    int
	wordEndCol      int
	wsID            string
	tabID           string
	dragMachine     string
	dragPinned      bool
	moved           bool
}

// App is the top-level controller bridging tcell, herdr-core, PaneVT, and the UI renderer.
type App struct {
	opts                Options
	diag                *diag.Store
	crashStderr         io.Writer // optional test hook overriding os.Stderr in safeGoFatal
	crashExitFn         func(int) // optional test hook overriding os.Exit in safeGoFatal
	ghCheckFn           func(context.Context) (bool, string)
	ghSubmitFn          func(context.Context, string, string) (string, error)
	reportEditorFn      func(path string) error
	reportCopyFn        func(text string)
	troubleshootBaseDir string
	troubleshootDetect  func() []programs.Info
	troubleshootSpawnFn func(cwd, machine, tabName string, argv []string) error
	lastLoggedConfigErr string
	screen              tcell.Screen
	clientMu            sync.RWMutex
	client              *hc.Client
	evSub               *hc.EventStream
	state               *state.AppState
	cfg                 config.Config
	keymap              *config.Keymap
	palette             config.Palette
	geom                ui.ViewGeometry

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
	openURLCmdFn          func(rawURL string) (*exec.Cmd, error)  // optional test hook overriding buildOpenURLCommand
	openPathCmdFn         func(absPath string) (*exec.Cmd, error) // optional test hook overriding buildOpenPathCommand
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
	configSig             string
	configPendingSig      string
	configChangedAt       time.Time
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

	renderWake           chan struct{}
	resizeWake           chan struct{}
	dirty                atomic.Bool
	reconnecting         atomic.Bool
	persistInFlight      bool
	quit                 bool
	prefixPrevMode       state.InputMode
	prefixPrevDock       layout.PaneID
	panelZoomSaved       bool
	panelZoomPrevSidebar bool
	panelZoomPrevDrawer  bool
	drag                 mouseDragState
	mouseCapPane         layout.PaneID
	mouseCapBtn          int
	mouseCapRect         layout.Rect
	mouseCapLastCol      int
	mouseCapLastRow      int
	mouseCapLastMods     tcell.ModMask
	mouseCapSwallow      bool
	mouseHoverPane       layout.PaneID
	mouseHoverCol        int
	mouseHoverRow        int
	mouseHoverMods       tcell.ModMask
	mouseMotionEnabled   bool
	mouseSendFn          func(layout.PaneID, []byte) // optional test hook overriding stream.SendInput
	lastClickAt          time.Time
	lastClickPane        layout.PaneID
	lastClickRow         int
	lastClickCol         int
	lastClickCount       int
	modalMouseDown       bool
	modalDragActive      bool
	modalDragModal       *state.ModalState
	modalDragLastY       int
	modalDragMoved       bool
	modalDragHitIdx      int
	modalDragHitAddr     string
	snoozeTimer          *time.Timer
	snoozeTimerDue       time.Time
	snoozeTimerGen       uint64
	sendQ                *sendQueueManager
	pasteBuf             strings.Builder
	inPaste              bool
	lastSaveAt           time.Time
	paneCache            ui.PaneRenderCache
	gfxMgr               *hostGraphicsManager
	gfxTestSink          io.Writer
	directPlaced         map[hostDirectKey]placedDirectState
	failedFirstTasks     map[string]string
	outputWatches        map[string]outputWatchEntry
	outputWatchSeq       uint64
	pendingSquadPanes    []state.SquadPaneSpec
	cliPromptSeq         uint64
	cliPromptWaiters     map[uint64]chan cliPromptResult
	procInspectFn        func(uint32) (uint32, []string, bool) // optional test hook overriding inspectLocalProcess
	clearResumeLabelsFn  func(string)                          // optional test hook overriding clearResumeLabelsAsync
	staggerResumeFn      func([]string)                        // optional test hook observing auto-resume dispatches
	resumeOwnerCache     map[string]resumeOwnerVerdict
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
	programs.ApplyOverrides(cfg.ProgramOverrides())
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

	a := &App{
		opts:                  opts,
		diag:                  opts.DiagStore,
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
		omarchyThemeSig:       initOmarchySig,
		configSig:             config.FileSignature(opts.ConfigPath),
		startedAt:             time.Now(),
		postWake:              make(chan struct{}, 1),
		renderWake:            make(chan struct{}, 1),
		resizeWake:            make(chan struct{}, 1),
		failedFirstTasks:      make(map[string]string),
		outputWatches:         make(map[string]outputWatchEntry),
		cliPromptWaiters:      make(map[uint64]chan cliPromptResult),
		mouseCapBtn:           -1,
	}
	a.gfxMgr = newHostGraphicsManager(a.markDirty, a.canFlushPaneGraphics)
	return a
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
		evSub := a.evSub
		a.safeGoFatal("core-events", func() { a.watchCoreEvents(runCtx, evSub) })
	}

	// Render initial frame, attach visible panes, and sync shared labels.
	a.recomputeAndSync(runCtx)
	a.syncWhereLabels()
	a.renderNow()
	a.checkPendingCrashOnStartup(runCtx)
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
	gitTicker := time.NewTicker(gitPollInterval)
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
			if elapsedTicks%2 == 0 && a.checkConfigAutoReload(time.Now()) {
				a.markDirty()
			}
			if config.IsDynamicOmarchyTheme(a.cfg.Theme) || (a.cfg.Theme == "terminal" && a.omarchyThemeSig != "") {
				omarchyEvery := 15
				if a.omarchyThemeSig != "" {
					omarchyEvery = 3
				}
				if elapsedTicks%omarchyEvery == 0 && a.checkOmarchyThemeReload() {
					a.markDirty()
				}
			}
			if a.windowFocused && len(a.state.Terminals) > 0 {
				if a.activeWorkspaceHasWorkingTerminal() || (a.state.SidebarVisible && (a.needsFrequentElapsedTick() || elapsedTicks%15 == 0)) {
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
	a.stopSendQueueTimer()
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

func (a *App) activeWorkspaceHasWorkingTerminal() bool {
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		return false
	}
	for _, tab := range ws.Tabs {
		if tab == nil {
			continue
		}
		for _, p := range tab.Panes {
			if p == nil {
				continue
			}
			if word, _, _, _ := a.state.TerminalStatus(p.TerminalAddr); word == "working" {
				return true
			}
		}
	}
	return false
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
	docRes, err := c.DocGet(ctx, state.EffectiveDocName(), "")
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
	for _, t := range sub.Initial.Terminals {
		if t.IsLive() && !isTerminalAtBareShell(&t) && t.Foreground != nil {
			a.updatePaneAgentSession(t.Address)
		}
	}
	a.evaluatePendingResumes(ctx, nil)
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
	if a.gfxMgr != nil {
		clear(a.directPlaced)
		if deletes := a.gfxMgr.DrainAllShutdownDeletes(); len(deletes) > 0 {
			ui.WriteHostGraphicsDirect(a.screen, deletes, a.gfxTestSink)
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

func (a *App) returnFocusToTerminal() {
	a.state.Mode = state.ModeNormal
	a.state.ClearDockFocus()
}

func (a *App) enforcePanelZoomInvariant() {
	pz := a.state.EffectivePanelZoom()
	if pz == "" || (a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone) {
		return
	}
	if a.state.Mode == state.ModePrefix {
		return
	}
	if (pz == "sidebar" && a.state.IsSidebarFocused()) ||
		(pz == "drawer" && a.state.IsDrawerFocused()) {
		return
	}
	a.clearPanelZoom()
}

func (a *App) enforceDockFocusInvariant() {
	dock := a.state.FocusedDockPane
	if dock == 0 || a.screen == nil {
		return
	}
	w, h := a.screen.Size()
	isMobile := ui.IsMobileViewport(w, h, a.state.LayoutMode)
	isSidebar := dock == state.DockSpacesPaneID || dock == state.DockHerdPaneID
	isDrawer := dock == state.DockFilesPaneID || dock == state.DockChangesPaneID
	if isMobile {
		if (isSidebar && !a.state.MobileInboxOpen) || (isDrawer && !a.state.Drawer.Open) {
			a.state.ClearDockFocus()
		}
		return
	}
	if a.state.ZenMode || (isSidebar && !a.state.SidebarVisible) || (isDrawer && !a.state.Drawer.Open) {
		a.state.ClearDockFocus()
	}
}

func (a *App) renderNow() {
	a.enforcePanelZoomInvariant()
	a.enforceDockFocusInvariant()
	a.sweepOrphanedCLIPrompts()
	a.applyPendingGraphicsEvictions()
	a.geom = ui.Render(a.screen, a.state, a, a.cfg, a.palette, a.keymap, time.Now())
	a.syncMouseMotionMode()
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
	a.enforcePanelZoomInvariant()
	a.enforceDockFocusInvariant()
	prevGeom := a.geom
	w, h := a.screen.Size()
	a.geom = ui.ComputeGeometryWithConfig(w, h, a.state, a.cfg)
	if !a.geom.IsMobile && a.state.MobileInboxOpen {
		a.state.MobileInboxOpen = false
		if a.state.IsSidebarFocused() {
			a.state.ClearDockFocus()
		}
		a.geom = ui.ComputeGeometryWithConfig(w, h, a.state, a.cfg)
	}
	// Preserve hit rects populated during Render until the next frame redraws
	// so rapid clicks right after a layout recompute never miss the status bar, rails, or mobile nav.
	if !a.geom.StatusBarRect.Empty() && a.geom.StatusBarRect == prevGeom.StatusBarRect {
		a.geom.StatusModeRect = prevGeom.StatusModeRect
		a.geom.StatusShipRect = prevGeom.StatusShipRect
		a.geom.StatusKeysRect = prevGeom.StatusKeysRect
		a.geom.StatusInboxRect = prevGeom.StatusInboxRect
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
	if a.geom.DrawerOpen && !a.geom.DrawerRect.Empty() && a.geom.DrawerRect == prevGeom.Drawer.Rect {
		a.geom.Drawer = prevGeom.Drawer
	}
	if len(a.geom.Panes) > 0 && len(a.geom.Panes) == len(prevGeom.Panes) {
		same := true
		for i := range a.geom.Panes {
			if a.geom.Panes[i].ID != prevGeom.Panes[i].ID ||
				a.geom.Panes[i].Rect != prevGeom.Panes[i].Rect ||
				a.geom.Panes[i].IsFocused != prevGeom.Panes[i].IsFocused {
				same = false
				break
			}
		}
		if same {
			a.geom.WidgetPanes = prevGeom.WidgetPanes
			a.geom.PaneActionHits = prevGeom.PaneActionHits
			a.geom.StackTabHits = prevGeom.StackTabHits
		}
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
	a.tryDrainAllSendQueues(ctx)
	a.syncDrawerWorkspace(ctx)
	a.maybeRefreshActiveGitContext(false)
	tab := a.state.CurrentTab()
	if tab == nil {
		return
	}
	if a.state.Mode == state.ModeNormal && tab.Layout != nil {
		if fp := tab.Panes[tab.Layout.Focus]; fp != nil && fp.IsTerminal() {
			a.state.RecordLastTerminalFocused()
		}
	}

	visible := make(map[layout.PaneID]struct{}, len(a.geom.Panes))
	for _, pr := range a.geom.Panes {
		visible[pr.ID] = struct{}{}
	}

	// Iterate in deterministic slice order so side-by-side panes sync in consistent order.
	for _, pr := range a.geom.Panes {
		pane := tab.Panes[pr.ID]
		if pane == nil || pane.IsWidget() || pane.TerminalAddr == "" {
			continue
		}
		cols := maxInt(1, pr.Inner.W)
		rows := maxInt(1, pr.Inner.H)
		paneFocused := a.windowFocused && pr.IsFocused && a.state.FocusedDockPane == 0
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
				a.recordHumanPaneInput(p.TerminalAddr, data)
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
	if pane == nil || pane.IsWidget() {
		return false
	}
	if tab != nil && tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		return a.sendToVisibleTabPanes(data)
	}
	if pane.TerminalAddr != "" {
		a.recordHumanPaneInput(pane.TerminalAddr, data)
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
