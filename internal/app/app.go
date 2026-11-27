package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/state"
	"github.com/herdrdev/ship-herdr/internal/ui"
	"github.com/herdrdev/ship-herdr/internal/vt"
)

// Options configures an App instance.
type Options struct {
	Session       string
	Socket        string
	HCBinary      string
	ConfigPath    string
	ThemeOverride string
	InitialCwd    string
}

type paneRuntime struct {
	paneID  layout.PaneID
	addr    string
	vt      *vt.PaneVT
	stream  *hc.Stream
	focused bool
	cols    int
	rows    int
	mu      sync.Mutex
}

type mouseDragKind int

const (
	dragNone mouseDragKind = iota
	dragSidebarWidth
	dragSidebarDivider
	dragSplitBorder
	dragPaneSelect
)

type mouseDragState struct {
	kind       mouseDragKind
	splitPath  []bool
	splitDir   layout.SplitDir
	splitArea  layout.Rect
	paneID     layout.PaneID
	paneInner  layout.Rect
	startRow   int
	startCol   int
	moved      bool
}

// App is the top-level controller bridging tcell, herdr-core, PaneVT, and the UI renderer.
type App struct {
	opts    Options
	screen  tcell.Screen
	client  *hc.Client
	evSub   *hc.EventStream
	state   *state.AppState
	cfg     config.Config
	keymap  *config.Keymap
	palette config.Palette
	geom    ui.ViewGeometry

	runtimesMu sync.RWMutex
	runtimes   map[layout.PaneID]*paneRuntime

	actions    chan func()
	dirty      atomic.Bool
	quit       bool
	drag       mouseDragState
	pasteBuf   strings.Builder
	inPaste    bool
	lastSaveAt time.Time
}

// New creates a configured App using the supplied tcell.Screen and connected hc.Client.
func New(screen tcell.Screen, client *hc.Client, opts Options) *App {
	cfg, km, diags := config.Load(opts.ConfigPath)
	if opts.ThemeOverride != "" {
		cfg.Theme = opts.ThemeOverride
	}
	st := state.NewAppState()
	st.SidebarVisible = cfg.SidebarVisible
	st.SidebarWidth = cfg.SidebarWidth
	st.SidebarSplitRatio = cfg.SidebarSplitRatio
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

	return &App{
		opts:     opts,
		screen:   screen,
		client:   client,
		state:    st,
		cfg:      cfg,
		keymap:   km,
		palette:  config.PaletteByName(cfg.Theme),
		runtimes: make(map[layout.PaneID]*paneRuntime),
		actions:  make(chan func(), 512),
	}
}

// PaneVT implements ui.VTProvider.
func (a *App) PaneVT(id layout.PaneID) *vt.PaneVT {
	a.runtimesMu.RLock()
	rt := a.runtimes[id]
	a.runtimesMu.RUnlock()
	if rt == nil {
		return nil
	}
	return rt.vt
}

// State returns the underlying AppState (useful for tests).
func (a *App) State() *state.AppState {
	return a.state
}

// Run bootstraps state from herdr-core and executes the main event loop until detach/quit.
func (a *App) Run(ctx context.Context) error {
	if a.cfg.Mouse {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	a.screen.EnablePaste()

	if err := a.bootstrap(ctx); err != nil {
		return err
	}
	defer a.shutdown()

	// Forward tcell events into the main loop channel.
	tcellEvents := make(chan tcell.Event, 128)
	stopPoll := make(chan struct{})
	go a.screen.ChannelEvents(tcellEvents, stopPoll)
	defer close(stopPoll)

	// Start event stream forwarder.
	if a.evSub != nil {
		go a.watchCoreEvents(ctx)
	}

	// Render initial frame and attach visible panes.
	a.recomputeAndSync(ctx)
	a.renderNow()

	renderTicker := time.NewTicker(16 * time.Millisecond)
	defer renderTicker.Stop()
	persistTicker := time.NewTicker(600 * time.Millisecond)
	defer persistTicker.Stop()

	for !a.quit {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-tcellEvents:
			if !ok {
				return nil
			}
			a.handleTcellEvent(ctx, ev)
			a.markDirty()
		case fn := <-a.actions:
			if fn != nil {
				fn()
			}
		case <-renderTicker.C:
			if a.dirty.Swap(false) {
				a.renderNow()
			}
		case <-persistTicker.C:
			if a.state.StateDirty && time.Since(a.lastSaveAt) >= 500*time.Millisecond {
				a.state.StateDirty = false
				a.lastSaveAt = time.Now()
				go a.persistDoc(ctx)
			}
		}
	}

	// Final best-effort layout save before detaching.
	if a.state.StateDirty {
		saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		a.persistDoc(saveCtx)
		cancel()
	}
	return nil
}

func (a *App) bootstrap(ctx context.Context) error {
	if a.client == nil {
		return nil
	}

	// Subscribe first (per herdr-core docs: subscribe before doc.get so no changes are missed).
	sub, err := a.client.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		return fmt.Errorf("events.subscribe: %w", err)
	}
	a.evSub = sub
	a.state.EventSeq = sub.Initial.Seq

	// Load persisted layout documents: ship-herdr + herdr-app (local & remote machines).
	docRes, err := a.client.DocGet(ctx, state.DocName, "")
	if err == nil {
		a.state.DocVersion = docRes.Version
	}

	// Fetch machines & templates (non-fatal if empty/unavailable).
	if machines, err := a.client.ListMachines(ctx); err == nil {
		a.state.Machines = machines
	}
	if templates, err := a.client.ListTemplates(ctx); err == nil {
		a.state.Templates = templates
	}

	// Read herdr-app layout documents (read-only) so space names, tab names, tab order,
	// and split trees created in herdr-app are inherited seamlessly.
	herdrAppDocs := make(map[string]json.RawMessage)
	if haLocal, err := a.client.DocGet(ctx, state.HerdrAppDocName, ""); err == nil && len(haLocal.Value) > 0 && string(haLocal.Value) != "null" {
		herdrAppDocs[""] = haLocal.Value
	}
	for _, mc := range a.state.Machines {
		if mc.Name == "" {
			continue
		}
		mctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		haRemote, err := a.client.DocGet(mctx, state.HerdrAppDocName, mc.Name)
		cancel()
		if err == nil && len(haRemote.Value) > 0 && string(haRemote.Value) != "null" {
			herdrAppDocs[mc.Name] = haRemote.Value
		}
	}

	// Reconcile persisted workspaces, herdr-app docs, and live core terminals.
	a.state.RestoreAndReconcileWithHerdrApp(docRes.Value, herdrAppDocs, sub.Initial.Terminals)

	// If no live terminals / workspaces exist, spawn an initial workspace shell.
	if len(a.state.Workspaces) == 0 {
		w, h := a.screen.Size()
		cols, rows := a.defaultPaneSize(w, h)
		term, err := a.client.RunTerminal(ctx, hc.RunParams{
			Cwd:  a.opts.InitialCwd,
			Keep: a.cfg.KeepTerminals,
			Size: &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
		})
		if err != nil {
			return fmt.Errorf("start initial terminal: %w", err)
		}
		a.state.Terminals[term.Address] = &term
		a.state.AddWorkspace(filepath.Base(a.opts.InitialCwd), a.opts.InitialCwd, "", term.Address)
	}
	return nil
}

func (a *App) defaultPaneSize(w, h int) (cols, rows int) {
	cols = w
	if a.state.SidebarVisible && w >= 36 {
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
	a.runtimesMu.Lock()
	for id, rt := range a.runtimes {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
		delete(a.runtimes, id)
	}
	a.runtimesMu.Unlock()
	if a.evSub != nil {
		_ = a.evSub.Close()
	}
}

func (a *App) post(fn func()) {
	select {
	case a.actions <- fn:
	default:
		go func() { a.actions <- fn }()
	}
}

func (a *App) markDirty() {
	a.dirty.Store(true)
}

func (a *App) renderNow() {
	a.geom = ui.Render(a.screen, a.state, a, a.cfg, a.palette, a.keymap, time.Now())
}

// recomputeAndSync updates geometry, ensures all visible panes are attached, and syncs PTY sizes/focus.
func (a *App) recomputeAndSync(ctx context.Context) {
	w, h := a.screen.Size()
	a.geom = ui.ComputeGeometryWithConfig(w, h, a.state, a.cfg)
	tab := a.state.CurrentTab()
	if tab == nil {
		return
	}

	visible := make(map[layout.PaneID]layout.PaneRect, len(a.geom.Panes))
	for _, pr := range a.geom.Panes {
		visible[pr.ID] = pr
	}

	for pid, pr := range visible {
		pane := tab.Panes[pid]
		if pane == nil || pane.TerminalAddr == "" {
			continue
		}
		cols := maxInt(1, pr.Inner.W)
		rows := maxInt(1, pr.Inner.H)
		a.ensureAttached(ctx, pane.ID, pane.TerminalAddr, cols, rows, pr.IsFocused)
	}

	// Update focus on non-visible streams so only the active focused pane holds focus.
	a.runtimesMu.RLock()
	for pid, rt := range a.runtimes {
		_, isVis := visible[pid]
		if !isVis && rt.focused && rt.stream != nil {
			rt.focused = false
			go func(s *hc.Stream) { _ = s.Focus(false) }(rt.stream)
		}
	}
	a.runtimesMu.RUnlock()
}

func (a *App) ensureAttached(ctx context.Context, paneID layout.PaneID, addr string, cols, rows int, focused bool) {
	a.runtimesMu.Lock()
	rt := a.runtimes[paneID]
	if rt != nil && rt.addr == addr {
		if rt.vt != nil && (rt.cols != cols || rt.rows != rows) {
			rt.cols = cols
			rt.rows = rows
			rt.vt.Resize(cols, rows)
			if rt.stream != nil {
				s := rt.stream
				go func() { _ = s.Resize(uint16(cols), uint16(rows)) }()
			}
		}
		if rt.focused != focused && rt.stream != nil {
			rt.focused = focused
			s := rt.stream
			f := focused
			go func() { _ = s.Focus(f) }()
		}
		// If stream already closed while terminal is now live again, reattach.
		if rt.stream != nil {
			a.runtimesMu.Unlock()
			return
		}
	}

	if rt == nil || rt.addr != addr {
		if rt != nil {
			if rt.stream != nil {
				_ = rt.stream.Close()
			}
			if rt.vt != nil {
				_ = rt.vt.Close()
			}
		}
		rt = &paneRuntime{
			paneID:  paneID,
			addr:    addr,
			vt:      vt.NewPaneVT(cols, rows, a.cfg.ScrollbackLines),
			focused: focused,
			cols:    cols,
			rows:    rows,
		}
		a.runtimes[paneID] = rt
	}
	a.runtimesMu.Unlock()

	if a.client == nil {
		return
	}
	t := a.state.Terminals[addr]
	if t != nil && (!t.IsLive() || t.IsLost()) {
		return
	}

	// Open attach stream asynchronously to avoid blocking UI loop.
	go func() {
		attachCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		stream, err := a.client.Attach(attachCtx, hc.AttachParams{
			Terminal: addr,
			History:  2000,
			Cols:     uint16(cols),
			Rows:     uint16(rows),
		})
		if err != nil {
			return
		}
		if focused {
			_ = stream.Focus(true)
		}

		a.runtimesMu.Lock()
		cur := a.runtimes[paneID]
		if cur != rt {
			a.runtimesMu.Unlock()
			_ = stream.Close()
			return
		}
		rt.stream = stream
		if rt.cols != cols || rt.rows != rows {
			_ = stream.Resize(uint16(rt.cols), uint16(rt.rows))
		}
		a.runtimesMu.Unlock()

		// Forward any VT-generated query responses as AUTOMATIC_INPUT.
		rt.vt.DrainReplies(func(reply []byte) {
			_ = stream.SendAutomaticInput(reply)
		})

		a.readStreamLoop(rt, stream)
	}()
}

func (a *App) readStreamLoop(rt *paneRuntime, stream *hc.Stream) {
	for ev := range stream.Events() {
		switch ev.Kind {
		case hc.FrameData:
			rt.vt.Write(ev.Data)
			_ = stream.SendCredit(uint32(len(ev.Data)))
			a.markDirty()
		case hc.FrameResize:
			rt.vt.Resize(int(ev.Cols), int(ev.Rows))
			a.markDirty()
		case hc.FrameClose:
			a.runtimesMu.Lock()
			if cur := a.runtimes[rt.paneID]; cur == rt && cur.stream == stream {
				cur.stream = nil
			}
			a.runtimesMu.Unlock()
			a.markDirty()
			return
		}
	}
	a.runtimesMu.Lock()
	if cur := a.runtimes[rt.paneID]; cur == rt && cur.stream == stream {
		cur.stream = nil
	}
	a.runtimesMu.Unlock()
	a.markDirty()
}

func (a *App) watchCoreEvents(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case notif, ok := <-a.evSub.Events():
			if !ok {
				a.post(func() {
					a.state.CoreConnected = false
					a.state.SetToast("Disconnected from herdr-core", true, 5*time.Second)
					a.markDirty()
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
		}
		a.recomputeAndSync(ctx)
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
		a.state.Terminals[addr] = &t
		if n.Type == "restarted" {
			if _, pane, ok := a.state.FindPaneByTerminal(addr); ok {
				a.state.SetToast(fmt.Sprintf("%s recovered", addr), false, 2*time.Second)
				a.recomputeAndSync(ctx)
				_ = pane
			}
		}

	case "lost":
		var d struct {
			Reason   *string `json:"reason"`
			ExitCode *int32  `json:"exit_code"`
			Signal   *int32  `json:"signal"`
		}
		_ = json.Unmarshal(n.Data, &d)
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
		_ = json.Unmarshal(n.Data, &d)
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
		_ = json.Unmarshal(n.Data, &d)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.State = "finished"
			t.Reason = d.Reason
			t.ExitCode = d.ExitCode
			t.Signal = d.Signal
			t.FinishedMs = d.FinishedMs
			t.Foreground = nil
		}
		// Auto-close pane on clean exit (code 0) when other panes/tabs exist.
		if d.Reason != nil && *d.Reason == "exited" && d.ExitCode != nil && *d.ExitCode == 0 {
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				if len(a.state.Workspaces) > 1 || len(a.state.Workspaces[loc.WorkspaceIdx].Tabs) > 1 || a.state.Workspaces[loc.WorkspaceIdx].Tabs[loc.TabIdx].Layout.PaneCount() > 1 {
					a.closePaneByLocation(ctx, loc, pane.ID)
				}
			}
		}

	case "removed":
		delete(a.state.Terminals, n.Terminal)

	case "status":
		var d struct {
			Status   *hc.Status            `json:"status"`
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
		t.Status = d.Status
		t.Records = d.Records
		t.Reported = d.Reported

		newState := ""
		msg := ""
		if d.Status != nil {
			newState = d.Status.State
			msg = d.Status.Message
		}
		if newState != prevState && (newState == "done" || newState == "blocked" || newState == "error") {
			if loc, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
				seq := a.state.NextStatusSeq()
				pane.LastStatusChangeSeq = seq
				_, _, focused := a.state.FocusedPane()
				if focused == nil || focused.ID != pane.ID {
					summary := fmt.Sprintf("%s: %s", t.DisplayName(), newState)
					if msg != "" {
						summary += " — " + msg
					}
					a.state.PushNotification(loc, newState, summary)
					a.state.SetToast(summary, newState == "error", time.Duration(a.cfg.ToastDurationMs)*time.Millisecond)
				} else {
					pane.SeenSeq = seq
				}
			}
		}

	case "turn":
		var d struct {
			Turn uint64 `json:"turn"`
		}
		_ = json.Unmarshal(n.Data, &d)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Turn = d.Turn
		}

	case "title":
		var d struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal(n.Data, &d)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Title = d.Title
		}

	case "labels":
		var d struct {
			Labels map[string]string `json:"labels"`
		}
		_ = json.Unmarshal(n.Data, &d)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Labels = d.Labels
		}

	case "size":
		var d struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		_ = json.Unmarshal(n.Data, &d)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Cols = d.Cols
			t.Rows = d.Rows
		}

	case "foreground":
		var fg *hc.Foreground
		_ = json.Unmarshal(n.Data, &fg)
		if t := a.state.Terminals[n.Terminal]; t != nil {
			t.Foreground = fg
			if fg != nil && fg.Cwd != "" {
				if _, pane, ok := a.state.FindPaneByTerminal(n.Terminal); ok {
					pane.LastKnownCwd = fg.Cwd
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
		if d.Name == state.HerdrAppDocName && a.client != nil {
			a.fetchHerdrAppDocAsync(n.Machine)
		}
	}
}

func (a *App) fetchHerdrAppDocAsync(machine string) {
	if a.client == nil {
		return
	}
	go func() {
		dctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res, err := a.client.DocGet(dctx, state.HerdrAppDocName, machine)
		if err != nil || len(res.Value) == 0 || string(res.Value) == "null" {
			return
		}
		a.post(func() {
			if a.state.SyncHerdrAppNames(machine, res.Value) {
				a.state.StateDirty = true
				a.markDirty()
			}
		})
	}()
}

func (a *App) refreshHerdrAppDocs() {
	if a.client == nil {
		return
	}
	a.fetchHerdrAppDocAsync("")
	for _, mc := range a.state.Machines {
		if mc.Name != "" {
			a.fetchHerdrAppDocAsync(mc.Name)
		}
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

func (a *App) persistDoc(ctx context.Context) {
	if a.client == nil {
		return
	}
	var doc state.PersistedDoc
	var version uint64
	done := make(chan struct{})
	a.post(func() {
		doc = a.state.ExportDoc()
		version = a.state.DocVersion
		close(done)
	})
	select {
	case <-done:
	case <-ctx.Done():
		return
	}

	newVer, err := a.client.DocSet(ctx, state.DocName, doc, version, "")
	if err != nil {
		// Retry once on optimistic concurrency conflict.
		var rpcErr *hc.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Data.Kind == "conflict" {
			if cur, gerr := a.client.DocGet(ctx, state.DocName, ""); gerr == nil {
				if nv, serr := a.client.DocSet(ctx, state.DocName, doc, cur.Version, ""); serr == nil {
					newVer = nv
					err = nil
				}
			}
		}
	}
	if err == nil {
		a.post(func() {
			a.state.DocVersion = newVer
		})
	}
}

// Spawn helpers wired to herdr-core

func (a *App) spawnTerminalFor(ctx context.Context, cwd, machine string, argv []string, line string, cols, rows int) (hc.Terminal, error) {
	if a.client == nil {
		return hc.Terminal{}, errors.New("not connected to herdr-core")
	}
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	params := hc.RunParams{
		Argv: argv,
		Line: line,
		Cwd:  cwd,
		On:   machine,
		Keep: a.cfg.KeepTerminals,
		Size: &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
	}
	t, err := a.client.RunTerminal(ctx, params)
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
	if strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, cwd, machine, nil, "", cols, rows)
	if err != nil {
		a.state.SetToast("new workspace failed: "+err.Error(), true, 4*time.Second)
		return
	}
	name := filepath.Base(cwd)
	if name == "" || name == "." || name == "/" {
		if machine != "" {
			name = machine
		} else {
			name = "workspace"
		}
	}
	a.state.AddWorkspace(name, cwd, machine, t.Address)
	a.recomputeAndSync(ctx)
}

func (a *App) createTab(ctx context.Context) {
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		a.createWorkspace(ctx, a.opts.InitialCwd, "")
		return
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, ws.Cwd, ws.Machine, nil, "", cols, rows)
	if err != nil {
		a.state.SetToast("new tab failed: "+err.Error(), true, 4*time.Second)
		return
	}
	a.state.AddTab(a.state.ActiveWorkspace, "", t.Address)
	a.recomputeAndSync(ctx)
}

func (a *App) splitFocused(ctx context.Context, dir layout.SplitDir, argv []string, line string) {
	ws, _, cur := a.state.FocusedPane()
	if ws == nil {
		return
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
	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, argv, line, cols, rows)
	if err != nil {
		a.state.SetToast("split failed: "+err.Error(), true, 4*time.Second)
		return
	}
	a.state.SplitFocusedPane(dir, t.Address)
	a.recomputeAndSync(ctx)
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
	if killTerminal && addr != "" && a.client != nil {
		go func() {
			kctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = a.client.KillTerminal(kctx, addr)
			cancel()
		}()
	}
	a.recomputeAndSync(ctx)
}

func (a *App) closeTabNow(ctx context.Context, wsIdx, tabIdx int, killTerminals bool) {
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
	if killTerminals && a.client != nil {
		go func() {
			for _, addr := range addrs {
				kctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = a.client.KillTerminal(kctx, addr)
				cancel()
			}
		}()
	}
	a.recomputeAndSync(ctx)
}

func (a *App) closeWorkspaceNow(ctx context.Context, wsIdx int, killTerminals bool) {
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
	if killTerminals && a.client != nil {
		go func() {
			for _, addr := range addrs {
				kctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = a.client.KillTerminal(kctx, addr)
				cancel()
			}
		}()
	}
	a.recomputeAndSync(ctx)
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
	_, _ = tmp.WriteString(text)
	_ = tmp.Close()
	defer os.Remove(path)

	editor := a.cfg.Editor
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}

	if err := a.screen.Suspend(); err != nil {
		a.state.SetToast("suspend error: "+err.Error(), true, 3*time.Second)
		return
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run()
	_ = a.screen.Resume()
	if a.cfg.Mouse {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	a.screen.EnablePaste()
	a.screen.Sync()
}

func (a *App) reloadConfig() {
	cfg, km, diags := config.Load(a.opts.ConfigPath)
	if a.opts.ThemeOverride != "" {
		cfg.Theme = a.opts.ThemeOverride
	}
	a.cfg = cfg
	a.keymap = km
	a.palette = config.PaletteByName(cfg.Theme)
	a.state.SidebarVisible = cfg.SidebarVisible
	a.state.SidebarWidth = cfg.SidebarWidth
	a.state.SidebarSplitRatio = cfg.SidebarSplitRatio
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

func (a *App) sendToFocused(data []byte) {
	if len(data) == 0 {
		return
	}
	_, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	a.runtimesMu.RLock()
	rt := a.runtimes[pane.ID]
	a.runtimesMu.RUnlock()
	if rt == nil || rt.stream == nil {
		return
	}
	if rt.vt != nil {
		rt.vt.ScrollToBottom()
		rt.vt.ClearSelection()
	}
	a.state.MarkFocusedSeen()
	_ = rt.stream.SendInput(data)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
