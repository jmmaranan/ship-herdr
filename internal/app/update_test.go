package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/update"
)

func TestUpdatePopupStatusClickSkipAndRunInTab(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-upd-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")
	cachePath := filepath.Join(tmpDir, "update-check.json")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(130, 34)

	a := New(sim, client, Options{
		Version:       "0.1.2",
		Session:       session,
		InitialCwd:    tmpDir,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	a.updateCachePath = cachePath

	var mu sync.Mutex
	var openedURL string
	checkCalls := 0
	a.openURLFn = func(u string) error {
		mu.Lock()
		openedURL = u
		mu.Unlock()
		return nil
	}
	a.updateCheckFn = func(_ context.Context, opts update.CheckOptions) (*update.Result, error) {
		mu.Lock()
		checkCalls++
		mu.Unlock()
		return &update.Result{
			CurrentVersion: "0.1.2",
			LatestVersion:  "0.1.3",
			LatestTag:      "v0.1.3",
			ReleaseURL:     "https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.3",
			HasUpdate:      true,
			Install: update.InstallInfo{
				Method:      update.MethodInstallScript,
				Label:       "Install script (~/.local/bin)",
				ExecPath:    "/home/dev/.local/bin/ship",
				Command:     "echo UPDATE_RAN_OK",
				CanRunInTab: true,
			},
		}, nil
	}

	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(35 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	readState := func(fn func(st *state.AppState) bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn(a.state) })
		return <-ch
	}

	// 1. Startup background check auto-opens the Update Available popup once.
	waitFor("startup update popup auto-opened", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate &&
				st.Update != nil && st.Update.LatestVersion == "0.1.3"
		})
	})

	// 2. Pressing 'o' opens the release notes URL; pressing 'l' dismisses popup while keeping status bar badge clickable.
	sim.InjectKey(tcell.KeyRune, 'o', tcell.ModNone)
	waitFor("release notes URL opened", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.HasSuffix(openedURL, "/releases/tag/v0.1.3")
	})
	sim.InjectKey(tcell.KeyRune, 'l', tcell.ModNone)
	waitFor("popup dismissed while StatusUpdateRect stays visible", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.Modal == nil && !a.geom.StatusUpdateRect.Empty()
		})
		return <-ch
	})

	// 3. Clicking the lower-right status update indicator re-opens the popup.
	posCh := make(chan [2]int, 1)
	a.post(func() {
		posCh <- [2]int{a.geom.StatusUpdateRect.X + 1, a.geom.StatusUpdateRect.Y}
	})
	pos := <-posCh
	ux, uy := pos[0], pos[1]
	if ux <= 0 || uy <= 0 {
		t.Fatalf("unexpected StatusUpdateRect coordinates: (%d, %d)", ux, uy)
	}
	sim.InjectMouse(ux, uy, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(ux, uy, tcell.ButtonNone, tcell.ModNone)
	waitFor("clicking status indicator re-opened ModalUpdate", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate
		})
	})

	// 4. Pressing 'u' runs the upgrade command in a dedicated new tab!
	sim.InjectKey(tcell.KeyRune, 'u', tcell.ModNone)
	var updateAddr string
	waitFor("update tab opened and executed UPDATE_RAN_OK", func() bool {
		if !readState(func(st *state.AppState) bool {
			ws := st.CurrentWorkspace()
			if ws == nil || len(ws.Tabs) < 2 {
				return false
			}
			tab := ws.Tabs[ws.ActiveTab]
			if tab == nil || tab.Name != "Update v0.1.3" {
				return false
			}
			_, _, p := st.FocusedPane()
			if p == nil || p.TerminalAddr == "" {
				return false
			}
			updateAddr = p.TerminalAddr
			return true
		}) {
			return false
		}
		res, err := client.ReadTerminal(ctx, updateAddr, 12)
		return err == nil && strings.Contains(res.Text, "UPDATE_RAN_OK")
	})

	// 5. Re-open via click and press 's' to skip v0.1.3 -> hides status indicator and persists skip to cache.
	sim.InjectMouse(ux, uy, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(ux, uy, tcell.ButtonNone, tcell.ModNone)
	waitFor("re-opened ModalUpdate before skip", func() bool {
		return readState(func(st *state.AppState) bool {
			return st.Modal != nil && st.Modal.Kind == state.ModalUpdate
		})
	})
	sim.InjectKey(tcell.KeyRune, 's', tcell.ModNone)
	waitFor("skipped v0.1.3 hides StatusUpdateRect", func() bool {
		ch := make(chan bool, 1)
		a.post(func() {
			ch <- a.state.Modal == nil && a.state.Update != nil && a.state.Update.Skipped && a.geom.StatusUpdateRect.Empty()
		})
		return <-ch
	})

	// Detach cleanly.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestSpacesAccordionHerdIconPinShipMenuAndMobileTabFocus(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-ux-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	// Start on mobile/phone viewport (56x34).
	sim.SetSize(56, 34)

	a := New(sim, client, Options{
		Version:       "0.1.4",
		Session:       session,
		InitialCwd:    tmpDir,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	a.updateCachePath = filepath.Join(tmpDir, "update-check.json")
	a.updateCheckFn = func(_ context.Context, opts update.CheckOptions) (*update.Result, error) {
		return &update.Result{CurrentVersion: "0.1.4", LatestVersion: "0.1.4", HasUpdate: false}, nil
	}

	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	readState := func(fn func() bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn() })
		return <-ch
	}
	clickAt := func(x, y int) {
		sim.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
		sim.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	}

	// Wait for bootstrap + add a second tab in workspace 0 so accordion & tab switching have 2 tabs.
	waitFor("bootstrapped with 1 workspace and 1 tab", func() bool {
		return readState(func() bool {
			ws := a.state.CurrentWorkspace()
			return ws != nil && len(ws.Tabs) >= 1 && !a.geom.StatusModeRect.Empty()
		})
	})
	a.post(func() {
		a.executeBinding(ctx, config.Binding{Action: config.ActionNewTab})
		if ws := a.state.CurrentWorkspace(); ws != nil && len(ws.Tabs) >= 2 {
			ws.Tabs[0].Name = "tab1"
			ws.Tabs[0].CustomName = true
			ws.Tabs[1].Name = "tab2"
			ws.Tabs[1].CustomName = true
		}
		a.state.SwitchTab(0)
		a.recomputeAndSync(ctx)
		a.markDirty()
	})
	waitFor("second tab created with mobile single-tab bar", func() bool {
		return readState(func() bool {
			ws := a.state.CurrentWorkspace()
			return ws != nil && len(ws.Tabs) >= 2 && len(a.geom.TabHits) == 1 && !a.geom.TabNextRect.Empty() && !a.geom.TabLeftDrawerRect.Empty() && !a.geom.TabRightDrawerRect.Empty()
		})
	})

	// 1. Tap top-left ≡ hamburger chip -> opens mobile M3 Ship Quick Sheet with 4 items
	//    (New Tab / Launch Agent, Command Palette, Alert Inbox, Check Updates).
	posCh := make(chan [2]int, 1)
	a.post(func() { posCh <- [2]int{a.geom.StatusModeRect.X + 1, a.geom.StatusModeRect.Y} })
	pos := <-posCh
	clickAt(pos[0], pos[1])
	waitFor("mobile Ship Quick Sheet opened with 4 items", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalShipMenu && len(a.geom.Modal.Rows) == 4
		})
	})

	// 1b. Tap "Command Palette" (index 1) -> opens Command Palette; Esc closes it.
	a.post(func() {
		r := a.geom.Modal.Rows[1].Rect
		posCh <- [2]int{r.X + 2, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("Command Palette opened from mobile Ship Quick Sheet", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPalette
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Command Palette closed on Esc", func() bool {
		return readState(func() bool { return a.state.Modal == nil })
	})

	// 1c. Reopen ≡ hamburger -> tap "Agent Board" (index 2) -> opens Agent Board; Esc closes it.
	a.post(func() { posCh <- [2]int{a.geom.StatusModeRect.X + 1, a.geom.StatusModeRect.Y} })
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("mobile Ship Quick Sheet reopened", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalShipMenu && len(a.geom.Modal.Rows) == 4
		})
	})
	a.post(func() {
		r := a.geom.Modal.Rows[2].Rect
		posCh <- [2]int{r.X + 2, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("Agent Board opened from mobile Ship Quick Sheet", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalBoard
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Agent Board closed on Esc", func() bool {
		return readState(func() bool { return a.state.Modal == nil })
	})

	tapMobileNav := func(id string) {
		waitFor("mobile nav "+id+" ready", func() bool {
			return readState(func() bool {
				for _, b := range a.geom.MobileNavButtons {
					if b.ID == id {
						pos = [2]int{b.Rect.X + 1, b.Rect.Y}
						return true
					}
				}
				return false
			})
		})
		clickAt(pos[0], pos[1])
	}

	// 2. Tap "Files" in Bottom Navigation Bar -> opens mobile Files overlay; tapping "Changes" switches directly to Changes tab.
	tapMobileNav("nav:files")
	waitFor("Files overlay opened from Bottom Nav", func() bool {
		return readState(func() bool {
			return a.state.Modal == nil && a.state.Drawer.Open && a.geom.DrawerOpen && a.state.Drawer.Tab == 0
		})
	})
	tapMobileNav("nav:changes")
	waitFor("Changes tab selected from Bottom Nav", func() bool {
		return readState(func() bool {
			return a.state.Modal == nil && a.state.Drawer.Open && a.geom.DrawerOpen && a.state.Drawer.Tab == 1
		})
	})
	tapMobileNav("nav:files")
	waitFor("Files tab re-selected from Bottom Nav", func() bool {
		return readState(func() bool {
			return a.state.Modal == nil && a.state.Drawer.Open && a.geom.DrawerOpen && a.state.Drawer.Tab == 0
		})
	})

	// 3. While Files overlay is open on phone, tapping the active tab pill opens ModalTabList;
	//    tapping Tab 2 row closes ModalTabList & Files and focuses Tab 2!
	a.post(func() {
		r := a.geom.TabHits[0].Rect
		posCh <- [2]int{r.X + 1, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("tapping mobile active tab pill opened ModalTabList with 2 tabs", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalTabList && len(a.geom.Modal.Rows) == 2
		})
	})
	a.post(func() {
		r := a.geom.Modal.Rows[1].Rect
		posCh <- [2]int{r.X + 2, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("tapping Tab 2 in ModalTabList closed mobile Files overlay and switched to tab 1", func() bool {
		return readState(func() bool {
			ws := a.state.CurrentWorkspace()
			return a.state.Modal == nil && !a.state.Drawer.Open && a.state.Mode == state.ModeNormal && ws != nil && ws.ActiveTab == 1
		})
	})

	// 4. Tap "Spaces" in Bottom Navigation Bar -> expand accordion chevron -> tap nested Tab 1!
	tapMobileNav("nav:spaces")
	waitFor("mobile Spaces opened from Bottom Nav", func() bool {
		return readState(func() bool {
			return a.state.MobileInboxOpen && len(a.geom.WorkspaceToggleRects) > 0
		})
	})
	// Click chevron on workspace 0 to expand accordion.
	a.post(func() {
		r := a.geom.WorkspaceToggleRects[0].Rect
		posCh <- [2]int{r.X + 1, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("workspace 0 accordion expanded with 2 nested tab rows", func() bool {
		return readState(func() bool {
			return len(a.geom.SidebarSpaceRows) >= 3 &&
				a.geom.SidebarSpaceRows[1].Kind == state.SidebarSpaceRowTab &&
				len(a.geom.SidebarSpaceVisibleRows) >= 3
		})
	})
	// Click nested Tab 0 row -> switches back to Tab 0 and closes mobile Spaces overlay!
	a.post(func() {
		r := a.geom.SidebarSpaceVisibleRows[1].Rect
		posCh <- [2]int{r.X + 4, r.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("clicking nested accordion tab switched to tab 0 and closed overlay", func() bool {
		return readState(func() bool {
			ws := a.state.CurrentWorkspace()
			return !a.state.MobileInboxOpen && a.state.Mode == state.ModeNormal && ws != nil && ws.ActiveTab == 0
		})
	})

	// 5. Tap "Herd" in Bottom Navigation Bar -> tap ★/☆ pin button on first HERD entry to pin, tap again to unpin!
	tapMobileNav("nav:herd")
	waitFor("mobile Herd opened with clickable pin icons", func() bool {
		return readState(func() bool {
			return a.state.MobileInboxOpen && a.state.NavigateSection == 1 && len(a.geom.SidebarAgentPinRects) > 0
		})
	})
	var pinnedAddr string
	a.post(func() {
		hit := a.geom.SidebarAgentPinRects[0]
		pinnedAddr = a.geom.SidebarLowerRows[hit.Index].Entry.TerminalAddr
		posCh <- [2]int{hit.Rect.X + 1, hit.Rect.Y}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("clicking HERD icon pinned terminal while keeping HERD open", func() bool {
		return readState(func() bool {
			term := a.state.Terminals[pinnedAddr]
			return a.state.MobileInboxOpen && term != nil && state.IsTerminalPinned(term)
		})
	})
	// Click the pinned entry's icon again to unpin it!
	a.post(func() {
		for _, hit := range a.geom.SidebarAgentPinRects {
			if a.geom.SidebarLowerRows[hit.Index].Entry.TerminalAddr == pinnedAddr {
				posCh <- [2]int{hit.Rect.X + 1, hit.Rect.Y}
				return
			}
		}
		posCh <- [2]int{-1, -1}
	})
	pos = <-posCh
	clickAt(pos[0], pos[1])
	waitFor("clicking HERD icon again unpinned terminal", func() bool {
		return readState(func() bool {
			term := a.state.Terminals[pinnedAddr]
			return a.state.MobileInboxOpen && term != nil && !state.IsTerminalPinned(term)
		})
	})

	// 6. From HERD overlay, tap "Ship" in Bottom Navigation Bar -> returns straight to active tab!
	tapMobileNav("nav:ship")
	waitFor("Ship bottom nav closed Herd overlay and returned to active tab", func() bool {
		return readState(func() bool {
			return !a.state.MobileInboxOpen && !a.state.Drawer.Open && a.state.Mode == state.ModeNormal
		})
	})

	// 7. Mobile [«] 3-step cycle: Herd -> Spaces -> collapse back to Ship;
	//    Mobile [»] 3-step cycle: Files -> Changes -> collapse back to Ship.
	a.post(func() { posCh <- [2]int{a.geom.TabLeftDrawerRect.X + 1, a.geom.TabLeftDrawerRect.Y} })
	leftBtn := <-posCh
	clickAt(leftBtn[0], leftBtn[1])
	waitFor("[«] tap 1 focused Herd", func() bool {
		return readState(func() bool { return a.state.MobileInboxOpen && a.state.SidebarActiveTab == 1 })
	})
	clickAt(leftBtn[0], leftBtn[1])
	waitFor("[«] tap 2 switched to Spaces", func() bool {
		return readState(func() bool { return a.state.MobileInboxOpen && a.state.SidebarActiveTab == 0 })
	})
	clickAt(leftBtn[0], leftBtn[1])
	waitFor("[«] tap 3 collapsed back to Ship", func() bool {
		return readState(func() bool { return !a.state.MobileInboxOpen && a.state.Mode == state.ModeNormal })
	})

	a.post(func() { posCh <- [2]int{a.geom.TabRightDrawerRect.X + 1, a.geom.TabRightDrawerRect.Y} })
	rightBtn := <-posCh
	clickAt(rightBtn[0], rightBtn[1])
	waitFor("[»] tap 1 focused Files", func() bool {
		return readState(func() bool { return a.state.Drawer.Open && a.state.Drawer.Tab == 0 })
	})
	clickAt(rightBtn[0], rightBtn[1])
	waitFor("[»] tap 2 switched to Changes", func() bool {
		return readState(func() bool { return a.state.Drawer.Open && a.state.Drawer.Tab == 1 })
	})
	clickAt(rightBtn[0], rightBtn[1])
	waitFor("[»] tap 3 collapsed back to Ship", func() bool {
		return readState(func() bool { return !a.state.Drawer.Open && a.state.Mode == state.ModeNormal })
	})

	// 8. Command Palette touch-drag & wheel scrolling immediately advance Scroll without firing tap on drag release.
	a.post(func() {
		a.openCommandPalette()
		a.markDirty()
	})
	waitFor("Command Palette rendered with rows", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPalette && len(a.geom.Modal.Rows) >= 2
		})
	})
	a.post(func() {
		r := a.geom.Modal.Rows[1].Rect
		posCh <- [2]int{r.X + 2, r.Y + r.H/2}
	})
	dragStart := <-posCh
	// Drag finger upward by 2 rows -> natural scroll DOWN; release must NOT close modal.
	sim.InjectMouse(dragStart[0], dragStart[1], tcell.Button1, tcell.ModNone)
	sim.InjectMouse(dragStart[0], dragStart[1]-1, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(dragStart[0], dragStart[1]-2, tcell.Button1, tcell.ModNone)
	sim.InjectMouse(dragStart[0], dragStart[1]-2, tcell.ButtonNone, tcell.ModNone)
	waitFor("touch drag scrolled Command Palette without closing modal", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPalette && a.state.Modal.Scroll >= 2
		})
	})
	// Wheel up immediately scrolls back toward top.
	sim.InjectMouse(dragStart[0], dragStart[1], tcell.WheelUp, tcell.ModNone)
	waitFor("wheel up scrolled Command Palette back up", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil && a.state.Modal.Kind == state.ModalPalette && a.state.Modal.Scroll == 0
		})
	})
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	waitFor("Command Palette closed on Esc", func() bool {
		return readState(func() bool { return a.state.Modal == nil })
	})

	// Detach cleanly.
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestOmarchyThemeAutoHotReload(t *testing.T) {
	tmp := t.TempDir()
	xdgState := filepath.Join(tmp, "state")
	curDir := filepath.Join(xdgState, "omarchy", "current")
	themeDir := filepath.Join(curDir, "theme")
	if err := os.MkdirAll(themeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", xdgState)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))

	writeTheme := func(name, gen, accent, orange string) {
		t.Helper()
		body := "mode = \"dark\"\naccent = \"" + accent + "\"\norange = \"" + orange + "\"\nbackground = \"#1a1b26\"\nforeground = \"#c0caf5\"\n"
		if err := os.WriteFile(filepath.Join(themeDir, "colors.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(curDir, "theme.name"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(curDir, "theme.generation"), []byte(gen+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeTheme("tokyo-night", "1", "#7aa2f7", "#eb927b")

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmp, "config.toml")})
	if a.cfg.Theme != "auto" || a.palette.SourceName != "tokyo-night" {
		t.Fatalf("expected initial auto theme to load tokyo-night, got cfg=%q src=%q", a.cfg.Theme, a.palette.SourceName)
	}
	want1, _, _ := config.ParseHexColor("#7aa2f7")
	if a.palette.Accent != want1 {
		t.Fatalf("expected initial accent #7aa2f7, got %v", a.palette.Accent)
	}
	if a.checkOmarchyThemeReload() {
		t.Fatalf("expected no reload when Omarchy theme has not changed")
	}

	// Simulate `omarchy theme set everforest`.
	writeTheme("everforest", "2", "#7fbbb3", "#e09d7f")
	if !a.checkOmarchyThemeReload() {
		t.Fatalf("expected checkOmarchyThemeReload to detect live theme switch")
	}
	want2, _, _ := config.ParseHexColor("#7fbbb3")
	if a.palette.SourceName != "everforest" || a.palette.Accent != want2 {
		t.Fatalf("expected hot-reloaded everforest accent #7fbbb3, got src=%q accent=%v", a.palette.SourceName, a.palette.Accent)
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "everforest") {
		t.Fatalf("expected Omarchy theme toast, got %+v", a.state.Toast)
	}

	// Explicit static theme (e.g. nord) should NOT be overridden by Omarchy changes.
	a.cfg.Theme = "nord"
	a.palette = config.PaletteForConfig(a.cfg)
	writeTheme("gruvbox", "3", "#d79921", "#e89a6c")
	if a.checkOmarchyThemeReload() {
		t.Fatalf("expected static theme 'nord' to ignore Omarchy theme changes")
	}
}

func TestHerdrAppExternalTabCloseSyncsInShip(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)

	a := New(sim, nil, Options{ConfigPath: filepath.Join(t.TempDir(), "config.toml")})
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/app"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/srv/app"}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Cwd: "/srv/app"}
	a.state.Terminals["t4"] = &hc.Terminal{Address: "t4", State: "live", Cwd: "/srv/app"}

	ws, tab1, _ := a.state.AddWorkspace("app", "/srv/app", "", "t1")
	ws.SourceSpaceID = "sp_1"
	tab1.SourceTabID = "tb_1"
	tab2, _ := a.state.AddTab(0, "Tab2", "t2")
	tab2.SourceTabID = "tb_2"
	tab3, _ := a.state.AddTab(0, "Tab3", "t3")
	tab3.SourceTabID = "tb_3"
	// tab4 is a ship-only tab (unlinked) and must NOT be closed by herdr-app doc pruning.
	_, _ = a.state.AddTab(0, "ShipOnly", "t4")

	// 1. Closing tb_2 in herdr-app removes it from herdr.layout -> PruneHerdrAppClosedTabs closes Tab2 while keeping Tab1, Tab3, ShipOnly.
	docWithoutTab2 := []byte(`{
		"spaces": [{
			"id": "sp_1",
			"name": "app",
			"tabs": [
				{"id": "tb_1", "name": "Tab1", "root": {"type": "block", "content": {"terminal": "t1"}}},
				{"id": "tb_3", "name": "Tab3", "root": {"type": "block", "content": {"terminal": "t3"}}}
			]
		}]
	}`)
	pruned := a.state.PruneHerdrAppClosedTabs("", docWithoutTab2)
	if len(pruned) != 1 || len(ws.Tabs) != 3 {
		t.Fatalf("expected Tab2 pruned (1 pane, 3 tabs left), got pruned=%d tabs=%d", len(pruned), len(ws.Tabs))
	}
	if _, _, found := a.state.FindPaneByTerminal("t2"); found {
		t.Fatalf("expected t2 pane to be closed after herdr-app removed tb_2")
	}
	if _, _, found := a.state.FindPaneByTerminal("t4"); !found {
		t.Fatalf("expected unlinked ship-only tab t4 to remain open")
	}

	// 2. External kill (`finished` with reason="killed") closes Tab3 immediately.
	ctx := context.Background()
	a.applySingleEvent(ctx, hc.EventNotification{
		Type:     "finished",
		Terminal: "t3",
		Data:     []byte(`{"reason":"killed","signal":15}`),
	})
	if len(ws.Tabs) != 2 {
		t.Fatalf("expected killed terminal t3 tab to auto-close (2 tabs left), got %d", len(ws.Tabs))
	}

	// 3. External `removed` event closes t4 immediately even without a clean exit.
	a.applySingleEvent(ctx, hc.EventNotification{
		Type:     "removed",
		Terminal: "t4",
	})
	if len(ws.Tabs) != 1 || ws.Tabs[0].SourceTabID != "tb_1" {
		t.Fatalf("expected removed terminal t4 tab to auto-close leaving only tb_1, got %d tabs", len(ws.Tabs))
	}
}

func TestPeriodicUpdateCheckAndTypingSafeNotification(t *testing.T) {
	hcPath, tmpDir, session, _, env := startIsolatedHC(t, "sh-upd-per-")
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	sim.SetSize(120, 32)

	a := New(sim, client, Options{
		Version:       "0.1.3",
		Session:       session,
		InitialCwd:    tmpDir,
		ConfigPath:    filepath.Join(tmpDir, "config.toml"),
		ControlSocket: ctrlSock,
		HCBinary:      hcPath,
		ExtraEnv:      env,
	})
	a.alertFn = func(string, bool, tcell.Screen, string, string) {}
	a.updateCachePath = filepath.Join(tmpDir, "update-check.json")
	a.updateCheckInterval = 120 * time.Millisecond

	var mu sync.Mutex
	latest := "0.1.3"
	calls := 0
	a.updateCheckFn = func(_ context.Context, opts update.CheckOptions) (*update.Result, error) {
		mu.Lock()
		calls++
		lat := latest
		mu.Unlock()
		return &update.Result{
			CurrentVersion: "0.1.3",
			LatestVersion:  lat,
			LatestTag:      "v" + lat,
			ReleaseURL:     "https://github.com/jmmaranan/ship-herdr/releases/tag/v" + lat,
			HasUpdate:      update.IsNewer("0.1.3", lat),
			Install: update.InstallInfo{
				Method:      update.MethodInstallScript,
				Label:       "Install script (~/.local/bin)",
				Command:     "echo ok",
				CanRunInTab: true,
			},
		}, nil
	}

	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(6 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	readState := func(fn func() bool) bool {
		ch := make(chan bool, 1)
		a.post(func() { ch <- fn() })
		return <-ch
	}

	// 1. Startup check sees 0.1.3 == 0.1.3 (up to date, no popup).
	waitFor("initial up-to-date check", func() bool {
		return readState(func() bool {
			return a.state.Update != nil && !a.state.Update.HasUpdate && a.state.Modal == nil
		})
	})

	// 2. While user is actively typing (recent lastInputAt), periodic check discovers v0.1.4:
	//    it must NOT steal focus with a modal, but MUST update the indicator and toast.
	a.post(func() { a.lastInputAt = time.Now() })
	mu.Lock()
	latest = "0.1.4"
	mu.Unlock()
	waitFor("typing-safe periodic update toast + badge for 0.1.4", func() bool {
		return readState(func() bool {
			return a.state.Update != nil &&
				a.state.Update.LatestVersion == "0.1.4" &&
				a.state.Update.HasUpdate &&
				a.state.Modal == nil &&
				a.state.Toast != nil && strings.Contains(a.state.Toast.Message, "0.1.4") &&
				!a.geom.StatusUpdateRect.Empty()
		})
	})

	// 3. When idle (>30s since last input) and a newer release v0.1.5 ships,
	//    per-version tracking allows the modal popup to auto-open for v0.1.5.
	a.post(func() { a.lastInputAt = time.Now().Add(-time.Minute) })
	mu.Lock()
	latest = "0.1.5"
	mu.Unlock()
	waitFor("idle periodic update auto-opens modal for 0.1.5", func() bool {
		return readState(func() bool {
			return a.state.Modal != nil &&
				a.state.Modal.Kind == state.ModalUpdate &&
				a.state.Update != nil &&
				a.state.Update.LatestVersion == "0.1.5"
		})
	})

	// Detach cleanly.
	sim.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	sim.InjectKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("App.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("App.Run did not exit on detach")
	}
}

func TestRowActionsModalShortcutsAndOpenParent(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(44, 28)

	a := New(sim, nil, Options{})
	a.state.AddWorkspace("ws1", "/tmp/ws1", "", "t1")
	parentAddr := "t1"
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws1"}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: "/tmp/ws1", Parent: &parentAddr}
	a.detachingAddrs["t2"] = 1

	// Medium #3: single-key shortcut 'r' on agent Row Actions modal opens Quick Reply modal.
	m := &state.ModalState{
		Kind:          state.ModalRowActions,
		Title:         "helper",
		TargetAddr:    "t2",
		RowActionKind: "agent",
	}
	a.state.Modal = m
	a.handleRowActionsModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyRune, 'r', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputSendToTerminal {
		t.Fatalf("expected 'r' shortcut in ModalRowActions to open Quick Reply modal, got %+v", a.state.Modal)
	}

	// Medium #5: row:agent_open on unmounted sub-agent mounts beside parent t1 and clears detachingAddrs.
	a.state.Modal = m
	a.executeRowAction(context.Background(), m, 0)
	if a.detachingAddrs["t2"] != 0 {
		t.Errorf("expected row:agent_open to clear detachingAddrs for t2")
	}
	if _, _, ok := a.state.FindPaneByTerminal("t2"); !ok {
		t.Errorf("expected row:agent_open to mount unmounted sub-agent t2 beside parent t1")
	}
}

func TestRound1ReviewMouseAndShortcutRegressions(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(44, 28)

	a := New(sim, nil, Options{})
	a.state.AddWorkspace("ws1", "/tmp/ws1", "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/tmp/ws1"}
	ctx := context.Background()

	// 1. Finding #1: Pressing inside Drawer.HScrollRect on mobile enters dragDrawerHScroll (NOT dragMobileTouchScroll)
	//    and releasing leaves a.drag.kind == dragNone (never stuck!).
	a.geom.IsMobile = true
	a.geom.DrawerOpen = true
	a.geom.Drawer = ui.DrawerGeometry{
		Rect:        layout.Rect{X: 0, Y: 1, W: 44, H: 22},
		DetailRect:  layout.Rect{X: 0, Y: 1, W: 44, H: 22},
		HScrollRect: layout.Rect{X: 4, Y: 22, W: 36, H: 1},
	}
	a.handleMouse(ctx, tcell.NewEventMouse(10, 22, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragDrawerHScroll {
		t.Fatalf("expected HScrollRect press on mobile to start dragDrawerHScroll, got %v", a.drag.kind)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(10, 22, tcell.ButtonNone, tcell.ModNone))
	if a.drag.kind != dragNone {
		t.Fatalf("expected HScrollRect release to clear a.drag, got %v", a.drag.kind)
	}

	// 2. Finding #2: modalDragActive resets when modal closes or changes; Right drawer ⋮ sets modalMouseDown = true.
	m1 := &state.ModalState{Kind: state.ModalPalette, PaletteItems: []state.PaletteItem{{ID: "a", Label: "A"}}}
	a.state.Modal = m1
	a.geom.Modal = ui.ModalGeometry{
		Box:  layout.Rect{X: 4, Y: 4, W: 36, H: 12},
		Rows: []ui.HitRow{{Index: 0, Rect: layout.Rect{X: 6, Y: 8, W: 32, H: 3}}},
	}
	a.handleMouse(ctx, tcell.NewEventMouse(10, 9, tcell.Button1, tcell.ModNone))
	if !a.modalDragActive || a.modalDragModal != m1 {
		t.Fatalf("expected modalDragActive bound to m1")
	}
	// Replace modal while drag is active -> release must NOT activate stale m1 row on m2!
	m2 := &state.ModalState{Kind: state.ModalConfirm, Title: "Confirm", ConfirmMessage: "Keep?"}
	a.state.Modal = m2
	a.handleMouse(ctx, tcell.NewEventMouse(10, 9, tcell.ButtonNone, tcell.ModNone))
	if a.modalDragActive || a.state.Modal != m2 {
		t.Fatalf("expected stale modalDragActive reset on modal switch without closing m2 (drag=%v modal=%+v)", a.modalDragActive, a.state.Modal)
	}
	a.state.Modal = nil
	a.state.Drawer.Open = true
	a.geom.DrawerOpen = true
	a.geom.Drawer.Rect = layout.Rect{X: 0, Y: 1, W: 44, H: 22}
	a.geom.Drawer.Buttons = []ui.ModalButtonHit{{ID: "menu", Rect: layout.Rect{X: 40, Y: 1, W: 3, H: 1}}}
	a.handleMouse(ctx, tcell.NewEventMouse(41, 1, tcell.Button1, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.RowActionKind != "right_drawer" || !a.modalMouseDown {
		t.Fatalf("expected Right drawer ⋮ click to open right_drawer menu with modalMouseDown=true, got modal=%+v down=%v", a.state.Modal, a.modalMouseDown)
	}

	// 3. Finding #4: Right drawer ⋮ menu on mobile reflects EffectivePreviewWrap(true) == true ("Disable Diff / Preview Wrap").
	items := ui.BuildRowActionItems(a.state.Modal)
	foundDisableWrap := false
	for _, it := range items {
		if it.ID == "right:wrap" && strings.Contains(it.Label, "Disable") {
			foundDisableWrap = true
		}
	}
	if !foundDisableWrap {
		t.Errorf("expected mobile right_drawer menu to reflect default-on EffectivePreviewWrap(true), got %+v", items)
	}

	// 4. Finding #3: ModalUpdate Ctrl+L / Ctrl+S work cleanly.
	a.state.Update = &state.UpdateNotice{CurrentVersion: "0.2.4", LatestVersion: "0.2.5", HasUpdate: true}
	a.state.Modal = &state.ModalState{Kind: state.ModalUpdate}
	a.handleUpdateModalKey(ctx, tcell.NewEventKey(tcell.KeyCtrlL, 0, tcell.ModCtrl))
	if a.state.Modal != nil || !a.state.Update.Dismissed {
		t.Errorf("expected Ctrl+L in ModalUpdate to trigger Later and close modal")
	}
}

func TestPaneHeaderClickOpensPaneListAndClosesOnlyPane(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	ctx := context.Background()
	a := New(sim, nil, Options{})
	a.cfg.ConfirmClose = false
	a.state.CoreConnected = true
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Labels: map[string]string{"ship.name": "main-agent"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Labels: map[string]string{"ship.name": "agy-review"}}
	_, tab, p1 := a.state.AddWorkspace("repo", "/tmp/repo", "", "t1")
	p2 := a.state.SplitFocusedPane(layout.SplitVertical, "t2")
	tab.Layout.SetFocus(p1.ID)

	a.geom = ui.ComputeGeometryWithConfig(120, 32, a.state, a.cfg)
	if len(a.geom.PaneHeaderHits) != 1 || a.geom.PaneHeaderHits[0].PaneID != p1.ID {
		t.Fatalf("expected 1 PaneHeaderHit (focused pane p1 only), got %+v", a.geom.PaneHeaderHits)
	}
	// Clicking unfocused p2's top border focuses p2 WITHOUT opening ModalPaneList.
	var p2Rect layout.Rect
	for _, pr := range a.geom.Panes {
		if pr.ID == p2.ID {
			p2Rect = pr.Rect
			break
		}
	}
	a.handleMouse(ctx, tcell.NewEventMouse(p2Rect.X+p2Rect.W/2, p2Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(p2Rect.X+p2Rect.W/2, p2Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal != nil || tab.Layout.Focus != p2.ID {
		t.Fatalf("expected clicking unfocused pane p2 to focus p2 without opening modal, got focus=%v modal=%+v", tab.Layout.Focus, a.state.Modal)
	}

	// Now p2 is focused -> clicking p2's '▾' opens anchored ModalPaneList with p2 pre-selected and modalMouseDown=true.
	a.geom = ui.ComputeGeometryWithConfig(120, 32, a.state, a.cfg)
	if len(a.geom.PaneHeaderHits) != 1 || a.geom.PaneHeaderHits[0].PaneID != p2.ID {
		t.Fatalf("expected 1 PaneHeaderHit for newly focused pane p2, got %+v", a.geom.PaneHeaderHits)
	}
	hit2 := a.geom.PaneHeaderHits[0]
	a.handleMouse(ctx, tcell.NewEventMouse(hit2.ArrowX, hit2.Rect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalPaneList || !a.modalMouseDown || !a.state.Modal.HasAnchor || a.state.Modal.AnchorX != hit2.ArrowX {
		t.Fatalf("expected clicking focused pane '▾' to open anchored ModalPaneList at ArrowX=%d, got modal=%+v down=%v", hit2.ArrowX, a.state.Modal, a.modalMouseDown)
	}
	if a.state.Modal.Selected != 1 {
		t.Fatalf("expected focused pane p2 (idx 1) to be pre-selected, got %d", a.state.Modal.Selected)
	}
	// Release mouse button.
	a.handleMouse(ctx, tcell.NewEventMouse(hit2.ArrowX, hit2.Rect.Y, tcell.ButtonNone, tcell.ModNone))

	// Pressing Up + Enter focuses p1 and closes ModalPaneList.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone))
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if a.state.Modal != nil || tab.Layout.Focus != p1.ID {
		t.Fatalf("expected Up+Enter in ModalPaneList to focus p1 (%v), got focus=%v modal=%+v", p1.ID, tab.Layout.Focus, a.state.Modal)
	}

	// Re-open ModalPaneList and press Ctrl+D (pane:close) -> closes ONLY p2, leaving tab and p1 alive!
	a.openPaneListModal(p2.ID)
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModCtrl))
	if a.state.Modal != nil {
		t.Fatalf("expected ModalPaneList to close after Ctrl+D, got %+v", a.state.Modal)
	}
	if ws := a.state.CurrentWorkspace(); ws == nil || len(ws.Tabs) != 1 {
		t.Fatalf("expected tab to remain open after closing pane from ModalPaneList")
	}
	if tab.Layout.PaneCount() != 1 || tab.Layout.Focus != p1.ID {
		t.Fatalf("expected only p2 closed and p1 focused, got count=%d focus=%v", tab.Layout.PaneCount(), tab.Layout.Focus)
	}

	// Desktop TabBar [▾] opens ModalTabList, and Ctrl+R opens Rename Tab input modal.
	a.geom = ui.ComputeGeometryWithConfig(120, 32, a.state, a.cfg)
	if a.geom.TabMenuRect.Empty() {
		t.Fatalf("expected desktop TabMenuRect to be populated")
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabMenuRect.X+1, a.geom.TabMenuRect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalTabList || !a.modalMouseDown || !a.state.Modal.HasAnchor {
		t.Fatalf("expected desktop [▾] click to open anchored ModalTabList with modalMouseDown=true, got modal=%+v down=%v", a.state.Modal, a.modalMouseDown)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabMenuRect.X+1, a.geom.TabMenuRect.Y, tcell.ButtonNone, tcell.ModNone))
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyCtrlR, 0, tcell.ModCtrl))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputRenameTab {
		t.Fatalf("expected Ctrl+R in ModalTabList to open InputRenameTab modal, got %+v", a.state.Modal)
	}

	// Regression checks (Round 1 review):
	// (a) pane:zoom on 1-pane tab must NOT set tab.Zoomed = true.
	a.openPaneListModal(p1.ID)
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyCtrlZ, 0, tcell.ModCtrl))
	if tab.Zoomed {
		t.Errorf("expected Ctrl+Z in ModalPaneList on 1-pane tab NOT to set tab.Zoomed")
	}

	// (b) ConfirmClose=true: tab:close & tab:rename on non-active tab must NOT pre-mutate ActiveTab;
	//     pane:close on unfocused pane must NOT pre-mutate tab.Layout.Focus before confirmation.
	a.cfg.ConfirmClose = true
	a.state.AddTabWithFocus(0, "tab2", "t3", false)
	ws := a.state.CurrentWorkspace()
	if ws.ActiveTab != 0 {
		t.Fatalf("expected ActiveTab=0 before non-active tab actions, got %d", ws.ActiveTab)
	}
	a.state.Modal = &state.ModalState{Kind: state.ModalTabList, Selected: 1}
	a.handleTabListModalAction(ctx, a.state.Modal, "tab:close")
	if ws.ActiveTab != 0 || a.state.Modal == nil || a.state.Modal.Kind != state.ModalConfirm || a.state.Modal.TargetTab != 1 {
		t.Errorf("expected tab:close confirm for tab 1 without mutating ActiveTab=0, got active=%d modal=%+v", ws.ActiveTab, a.state.Modal)
	}
	a.state.Modal = &state.ModalState{Kind: state.ModalTabList, Selected: 1}
	a.handleTabListModalAction(ctx, a.state.Modal, "tab:rename")
	if ws.ActiveTab != 0 || a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.TargetTab != 1 {
		t.Errorf("expected tab:rename modal for tab 1 without mutating ActiveTab=0, got active=%d modal=%+v", ws.ActiveTab, a.state.Modal)
	}
	p3 := a.state.SplitFocusedPane(layout.SplitVertical, "t4")
	tab.Layout.SetFocus(p1.ID)
	a.state.Modal = &state.ModalState{Kind: state.ModalPaneList, Selected: 1}
	a.handlePaneListModalAction(ctx, a.state.Modal, "pane:close")
	if tab.Layout.Focus != p1.ID || a.state.Modal == nil || a.state.Modal.Kind != state.ModalConfirm || a.state.Modal.TargetPane != p3.ID {
		t.Errorf("expected pane:close confirm for p3 without mutating focus=p1, got focus=%v modal=%+v", tab.Layout.Focus, a.state.Modal)
	}
}

func TestMouseDragReorderTabsAndSpacesAndPrefixCtrlNRenameAgent(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	ctx := context.Background()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(140, 36)

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	a.state.SidebarVisible = true
	st := a.state
	st.AddWorkspace("wsA", "/tmp/a", "", "t1")
	st.Workspaces[0].Tabs[0].Name = "1"
	st.AddTab(0, "Long Tab Title", "t2")
	st.AddTab(0, "3", "t3")
	st.SwitchTab(0)

	st.AddWorkspace("wsB", "/tmp/b", "", "t4")
	st.Workspaces[1].Tabs[0].Name = "b1"
	st.AddTab(1, "b2", "t5")
	st.AddTab(1, "b3", "t6")
	st.ToggleWorkspaceExpanded(st.Workspaces[1].ID) // expand wsB (multi-row block)

	st.AddWorkspace("wsC", "/tmp/c", "", "t7")
	st.SwitchWorkspace(0)
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{State: "idle", App: "claude"}}
	a.recomputeLayoutGeometry()

	// 1. Tab bar drag reorder: narrow tab "1" dragged right across wide tab "Long Tab Title" without oscillation.
	if len(a.geom.TabHits) != 3 {
		t.Fatalf("expected 3 tab hits, got %+v", a.geom.TabHits)
	}
	hit0 := a.geom.TabHits[0]
	hit1 := a.geom.TabHits[1]
	// Press on tab 0 body (left of active '▾' menu arrow).
	ws0 := a.state.Workspaces[0]
	tab0ID := ws0.Tabs[0].ID
	a.handleMouse(ctx, tcell.NewEventMouse(hit0.Rect.X+1, hit0.Rect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragTabReorder || a.drag.wsID != ws0.ID || a.drag.tabID != tab0ID {
		t.Fatalf("expected dragTabReorder armed on tab 0 (%q), got %+v", tab0ID, a.drag)
	}
	// Drag past tab 1 midpoint -> swaps to ["Long Tab Title", "1", "3"].
	mid1 := hit1.Rect.X + hit1.Rect.W/2
	a.handleMouse(ctx, tcell.NewEventMouse(mid1, hit1.Rect.Y, tcell.Button1, tcell.ModNone))
	if ws0.Tabs[0].Name != "Long Tab Title" || ws0.Tabs[1].Name != "1" || ws0.Tabs[2].Name != "3" || ws0.ActiveTab != 1 {
		t.Fatalf("expected [Long Tab Title, 1, 3] active=1 after drag past mid1, got [%s, %s, %s] active=%d",
			ws0.Tabs[0].Name, ws0.Tabs[1].Name, ws0.Tabs[2].Name, ws0.ActiveTab)
	}
	// Dragging 1 col further right must NOT oscillate back left!
	a.handleMouse(ctx, tcell.NewEventMouse(mid1+1, hit1.Rect.Y, tcell.Button1, tcell.ModNone))
	if ws0.Tabs[1].Name != "1" || ws0.ActiveTab != 1 {
		t.Fatalf("narrow-over-wide tab drag oscillated back: [%s, %s, %s] active=%d",
			ws0.Tabs[0].Name, ws0.Tabs[1].Name, ws0.Tabs[2].Name, ws0.ActiveTab)
	}
	// Drag past last tab -> moves to end ["Long Tab Title", "3", "1"].
	lastHit := a.geom.TabHits[len(a.geom.TabHits)-1]
	a.handleMouse(ctx, tcell.NewEventMouse(lastHit.Rect.X+lastHit.Rect.W, lastHit.Rect.Y, tcell.Button1, tcell.ModNone))
	if ws0.Tabs[0].Name != "Long Tab Title" || ws0.Tabs[1].Name != "3" || ws0.Tabs[2].Name != "1" || ws0.ActiveTab != 2 {
		t.Fatalf("expected [Long Tab Title, 3, 1] active=2 after dragging to end, got [%s, %s, %s] active=%d",
			ws0.Tabs[0].Name, ws0.Tabs[1].Name, ws0.Tabs[2].Name, ws0.ActiveTab)
	}
	// Release completes drag cleanly.
	a.handleMouse(ctx, tcell.NewEventMouse(lastHit.Rect.X+lastHit.Rect.W, lastHit.Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if a.drag.kind != dragNone {
		t.Fatalf("expected drag cleared on release, got %+v", a.drag)
	}

	// 2. SPACES workspace row drag reorder across an expanded multi-row workspace without premature oscillation.
	findSpaceRow := func(kind state.SidebarSpaceRowKind, wsIdx, tabIdx int) layout.Rect {
		for _, h := range a.geom.SidebarSpaceVisibleRows {
			sr := a.geom.SidebarSpaceRows[h.Index]
			if sr.Kind == kind && sr.WorkspaceIdx == wsIdx && (kind != state.SidebarSpaceRowTab || sr.TabIdx == tabIdx) {
				return h.Rect
			}
		}
		t.Fatalf("missing space row kind=%v wsIdx=%d tabIdx=%d", kind, wsIdx, tabIdx)
		return layout.Rect{}
	}
	wsARect := findSpaceRow(state.SidebarSpaceRowWorkspace, 0, -1)
	wsBHdrRect := findSpaceRow(state.SidebarSpaceRowWorkspace, 1, -1)
	wsBLastTabRect := findSpaceRow(state.SidebarSpaceRowTab, 1, 2)
	wsCRect := findSpaceRow(state.SidebarSpaceRowWorkspace, 2, -1)

	// Click middle of wsA row (avoiding trailing menu and leading chevron).
	wsAID := a.state.Workspaces[0].ID
	clickX := wsARect.X + 4
	a.handleMouse(ctx, tcell.NewEventMouse(clickX, wsARect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragSpaceWorkspaceReorder || a.drag.wsID != wsAID {
		t.Fatalf("expected dragSpaceWorkspaceReorder on wsA (%q), got %+v", wsAID, a.drag)
	}
	// Dragging onto wsB's header row (not its bottom visible row) must NOT prematurely swap & oscillate.
	a.handleMouse(ctx, tcell.NewEventMouse(clickX, wsBHdrRect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Workspaces[0].Name != "wsA" {
		t.Fatalf("expected wsA not to prematurely swap before reaching bottom of expanded wsB, got %s", a.state.Workspaces[0].Name)
	}
	// Dragging to wsB's bottom visible row swaps wsA past wsB -> [wsB, wsA, wsC].
	a.handleMouse(ctx, tcell.NewEventMouse(clickX, wsBLastTabRect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Workspaces[0].Name != "wsB" || a.state.Workspaces[1].Name != "wsA" || a.state.Workspaces[2].Name != "wsC" || a.state.ActiveWorkspace != 1 {
		t.Fatalf("expected [wsB, wsA, wsC] active=1, got [%s, %s, %s] active=%d",
			a.state.Workspaces[0].Name, a.state.Workspaces[1].Name, a.state.Workspaces[2].Name, a.state.ActiveWorkspace)
	}
	// Dragging onto wsC moves wsA to bottom -> [wsB, wsC, wsA].
	a.handleMouse(ctx, tcell.NewEventMouse(clickX, wsCRect.Y, tcell.Button1, tcell.ModNone))
	if a.state.Workspaces[0].Name != "wsB" || a.state.Workspaces[1].Name != "wsC" || a.state.Workspaces[2].Name != "wsA" || a.state.ActiveWorkspace != 2 {
		t.Fatalf("expected [wsB, wsC, wsA] active=2, got [%s, %s, %s] active=%d",
			a.state.Workspaces[0].Name, a.state.Workspaces[1].Name, a.state.Workspaces[2].Name, a.state.ActiveWorkspace)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(clickX, wsCRect.Y, tcell.ButtonNone, tcell.ModNone))

	// 3. SPACES nested tab row drag reorder inside expanded wsB (now idx 0).
	wsB := a.state.Workspaces[0]
	bTab0ID := wsB.Tabs[0].ID
	bTab0Rect := findSpaceRow(state.SidebarSpaceRowTab, 0, 0)
	bTab2Rect := findSpaceRow(state.SidebarSpaceRowTab, 0, 2)
	a.handleMouse(ctx, tcell.NewEventMouse(bTab0Rect.X+4, bTab0Rect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragSpaceTabReorder || a.drag.wsID != wsB.ID || a.drag.tabID != bTab0ID {
		t.Fatalf("expected dragSpaceTabReorder on wsB tab 0 (%q), got %+v", bTab0ID, a.drag)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(bTab2Rect.X+4, bTab2Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(bTab2Rect.X+4, bTab2Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if wsB.Tabs[0].Name != "b2" || wsB.Tabs[1].Name != "b3" || wsB.Tabs[2].Name != "b1" || wsB.ActiveTab != 2 || a.state.SelectedSpaceTab != 2 {
		t.Fatalf("expected wsB tabs [b2, b3, b1] active=2 selTab=2, got [%s, %s, %s] active=%d selTab=%d",
			wsB.Tabs[0].Name, wsB.Tabs[1].Name, wsB.Tabs[2].Name, wsB.ActiveTab, a.state.SelectedSpaceTab)
	}

	// 4. Machine-group isolation: dragging a local workspace across a remote workspace must not cross machine groups.
	a.state.Machines = []hc.MachineView{{Name: "devbox", State: "connected"}}
	a.state.AddWorkspace("remoteWS", "/srv/r", "devbox", "t8")
	a.recomputeLayoutGeometry()
	localWsCRect := findSpaceRow(state.SidebarSpaceRowWorkspace, 1, -1)
	remoteRect := findSpaceRow(state.SidebarSpaceRowWorkspace, 3, -1)
	a.handleMouse(ctx, tcell.NewEventMouse(localWsCRect.X+4, localWsCRect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(remoteRect.X+4, remoteRect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(remoteRect.X+4, remoteRect.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Workspaces[3].Name != "remoteWS" {
		t.Fatalf("local workspace drag crossed into remote machine group: ws[3]=%q", a.state.Workspaces[3].Name)
	}

	// 5. Mid-drag tab close cancels cleanly without corrupting the remaining tabs.
	a.state.SwitchWorkspace(2) // wsA has ["Long Tab Title", "3", "1"]
	a.state.SwitchTab(1)       // "3"
	a.recomputeLayoutGeometry()
	dragHit := a.geom.TabHits[1]
	a.handleMouse(ctx, tcell.NewEventMouse(dragHit.Rect.X+1, dragHit.Rect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragTabReorder || a.drag.tabID != ws0.Tabs[1].ID {
		t.Fatalf("expected dragTabReorder on tab '3', got %+v", a.drag)
	}
	// Close the dragged tab mid-drag (e.g. control-socket tab.close or terminal exit).
	ws0.Tabs = append(ws0.Tabs[:1], ws0.Tabs[2:]...)
	ws0.ActiveTab = 0
	a.recomputeLayoutGeometry()
	// Subsequent motion event must cancel the drag (into dragCancelled) and leave ["Long Tab Title", "1"] intact.
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabHits[1].Rect.X+a.geom.TabHits[1].Rect.W/2, a.geom.TabHits[1].Rect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragCancelled {
		t.Fatalf("expected mid-drag closed tab to enter dragCancelled, got %+v", a.drag)
	}
	// Further Button1 motion while still held must be swallowed (no new drag, no tab switch/reorder).
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabHits[0].Rect.X+1, a.geom.TabHits[0].Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabHits[1].Rect.X+a.geom.TabHits[1].Rect.W/2, a.geom.TabHits[1].Rect.Y, tcell.Button1, tcell.ModNone))
	if a.drag.kind != dragCancelled {
		t.Fatalf("expected dragCancelled to swallow further motion events, got %+v", a.drag)
	}
	if len(ws0.Tabs) != 2 || ws0.Tabs[0].Name != "Long Tab Title" || ws0.Tabs[1].Name != "1" || ws0.ActiveTab != 0 {
		t.Fatalf("expected remaining tabs [Long Tab Title, 1] active=0 untouched after cancelled drag motion, got %+v active=%d", ws0.Tabs, ws0.ActiveTab)
	}
	// Releasing Button1 resets drag state back to dragNone.
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.TabHits[0].Rect.X+1, a.geom.TabHits[0].Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if a.drag.kind != dragNone {
		t.Fatalf("expected release to reset dragCancelled to dragNone, got %+v", a.drag)
	}

	// 6. Default prefix+ctrl+n opens Rename Agent modal for the focused terminal.
	a.state.SwitchWorkspace(2) // wsA has t1 on tab "1" (now idx 1)
	a.state.SwitchTab(1)
	a.state.Mode = state.ModeNormal
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlN, 0, tcell.ModCtrl))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputRenameAgent || a.state.Modal.TargetAddr != "t1" {
		t.Fatalf("expected prefix+ctrl+n to open InputRenameAgent for t1, got %+v", a.state.Modal)
	}
}

func TestTriageFirstMessageBrokenTemplatesWatchAndCoreHealth(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	ctx := context.Background()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	a.state.AddWorkspace("repo", "/tmp/repo", "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Title: "builder"}

	// 1. formatInterruptToast accurately reflects Esc vs Ctrl+C and outcome.
	msg, isErr := formatInterruptToast("claude", hc.InterruptResult{Key: "esc", Outcome: "stopped"})
	if msg != "Sent Esc — claude stopped" || isErr {
		t.Fatalf("unexpected esc/stopped toast: %q isErr=%v", msg, isErr)
	}
	msg, isErr = formatInterruptToast("bash", hc.InterruptResult{Key: "ctrl+c", Outcome: "still_working"})
	if msg != "Sent Ctrl+C to bash (still working)" || !isErr {
		t.Fatalf("unexpected ctrl+c/still_working toast: %q isErr=%v", msg, isErr)
	}

	// 2. Broken template is refused in both Templates modal and Quick Launcher with its actual error.
	a.state.Templates = []hc.TemplateInfo{{Name: "badtpl", Error: "bad frontmatter"}}
	mTpl := &state.ModalState{Kind: state.ModalTemplates, Selected: 0}
	a.state.Modal = mTpl
	a.launchSelectedTemplate(ctx, mTpl)
	if a.state.Modal != mTpl || a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "bad frontmatter") {
		t.Fatalf("expected broken template launch to stay open and toast error, got modal=%+v toast=%+v", a.state.Modal, a.state.Toast)
	}
	mLaunch := &state.ModalState{
		Kind:          state.ModalLauncher,
		Selected:      0,
		LauncherItems: a.state.BuildLauncherItems(nil, "badtpl"),
	}
	a.state.Modal = mLaunch
	a.launchLauncherSelected(ctx, mLaunch, "tab")
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "bad frontmatter") {
		t.Fatalf("expected launcher broken template to toast actual error, got %+v", a.state.Toast)
	}

	// 3. handleFirstMessageOutcome(sent=false) stores failed task, pushes Alert Inbox notification,
	//    prefills Quick Reply, and exposes Resend in Command Palette.
	reason := "waiting on trust dialog"
	term := &hc.Terminal{
		Address:      "t1",
		State:        "live",
		FirstMessage: &hc.FirstMessage{Sent: false, Reason: &reason},
	}
	a.state.Terminals["t1"] = term
	a.handleFirstMessageOutcome(term, "reviewer", "Audit auth diff")
	if a.failedFirstTasks["t1"] != "Audit auth diff" {
		t.Fatalf("expected failedFirstTasks[t1] saved, got %q", a.failedFirstTasks["t1"])
	}
	if len(a.state.Notifications) == 0 || !strings.Contains(a.state.Notifications[0].Summary, "waiting on trust dialog") {
		t.Fatalf("expected Alert Inbox notification for failed first_message, got %+v", a.state.Notifications)
	}
	a.openQuickReplyModal("t1", "reviewer", "")
	if a.state.Modal == nil || a.state.Modal.Query != "Audit auth diff" || !strings.Contains(a.state.Modal.Prompt, "waiting on trust dialog") {
		t.Fatalf("expected Quick Reply prefilled with failed task and reason, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 4. Command Palette exposes watch_output, core_health, and resend_first_task.
	items := a.buildPaletteItems("")
	wantIDs := map[string]bool{"cmd:watch_output": false, "cmd:core_health": false, "cmd:resend_first_task": false}
	for _, it := range items {
		if _, ok := wantIDs[it.ID]; ok {
			wantIDs[it.ID] = true
		}
	}
	for id, found := range wantIDs {
		if !found {
			t.Errorf("Command Palette missing %q", id)
		}
	}

	// 5. Watch Output modal opens for focused terminal; Core Health modal opens cleanly when disconnected.
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:watch_output"})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputWatchOutput || a.state.Modal.TargetAddr != "t1" {
		t.Fatalf("expected InputWatchOutput modal for t1, got %+v", a.state.Modal)
	}
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:core_health"})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalCoreHealth || a.state.Modal.CoreStatusLoading || a.state.Modal.CoreStatusErr == "" {
		t.Fatalf("expected ModalCoreHealth showing disconnected error, got %+v", a.state.Modal)
	}

	// 6. Send file (hc put): bounded OpenRoot reader blocks path traversal and >8 MB files;
	//    remote drawer advises using @; Command Palette opens InputPutFile modal.
	wsDir := t.TempDir()
	samplePath := filepath.Join(wsDir, "notes.txt")
	if err := os.WriteFile(samplePath, []byte("hello put"), 0o600); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	data, err := readBoundedLocalRootFile(wsDir, "notes.txt", hc.MaxPutBytes)
	if err != nil || string(data) != "hello put" {
		t.Fatalf("readBoundedLocalRootFile valid file: data=%q err=%v", string(data), err)
	}
	if _, err := readBoundedLocalRootFile(wsDir, "../escape.txt", hc.MaxPutBytes); err == nil {
		t.Fatalf("expected OpenRoot confinement to reject ../escape.txt")
	}
	if _, err := readBoundedLocalRootFile(wsDir, "notes.txt", 4); err == nil {
		t.Fatalf("expected readBoundedLocalRootFile to reject file exceeding maxBytes")
	}
	a.state.Drawer.Machine = "devbox"
	a.putDrawerFileToPane(ctx)
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "already on remote host") {
		t.Fatalf("expected remote drawer put toast hint, got %+v", a.state.Toast)
	}
	a.state.Drawer.Machine = ""
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:put_file"})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputPutFile || a.state.Modal.TargetAddr != "t1" {
		t.Fatalf("expected InputPutFile modal for t1, got %+v", a.state.Modal)
	}
}

func TestBoardViewNavigationTriageSnoozeSettleAndAutoUnsnooze(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	ctx := context.Background()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(124, 32)

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	a.state.AddWorkspace("repo", "/tmp/repo", "", "t1")
	a.state.AddTab(0, "worker", "t2")
	a.state.AddTab(0, "done", "t3")
	a.state.SwitchTab(0)
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{State: "blocked", App: "claude", Message: "Allow?"}}
	a.state.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Status: &hc.Status{State: "working", App: "codex"}}
	a.state.Terminals["t3"] = &hc.Terminal{Address: "t3", State: "live", Status: &hc.Status{State: "done", App: "agy"}}

	// 1. prefix+i opens ModalBoard auto-selecting Needs You (col 0).
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlB, 0, tcell.ModCtrl))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'i', tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalBoard || a.state.Modal.BoardCol != 0 {
		t.Fatalf("expected prefix+i to open ModalBoard on col 0, got %+v", a.state.Modal)
	}

	// 2. Snooze is refused on blocked agent; switch to Done (col 2 via '3') and cycle Snooze + Settle.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if a.state.Terminals["t1"].Labels["ship.snooze_until"] != "" {
		t.Fatalf("blocked agent must not be snoozed")
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, '3', tcell.ModNone))
	if a.state.Modal.BoardCol != 2 {
		t.Fatalf("expected '3' to jump to Done column (2), got %d", a.state.Modal.BoardCol)
	}
	// Settle t3 -> folds out of Done; press 'S' to reveal shelved -> unsettle with 's'.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	if a.state.Terminals["t3"].Labels["ship.settled"] != "1" {
		t.Fatalf("expected ship.settled=1 on t3, got %+v", a.state.Terminals["t3"].Labels)
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'S', tcell.ModShift))
	if !a.state.Modal.BoardShowShelved {
		t.Fatalf("expected 'S' to enable BoardShowShelved")
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModNone))
	if a.state.Terminals["t3"].Labels["ship.settled"] != "" {
		t.Fatalf("expected second 's' to unsettle t3, got %+v", a.state.Terminals["t3"].Labels)
	}

	// Cycle snooze: 15m:<ts> -> 1h:<ts> -> change:done -> unsnooze (deterministic even when <20m remains on 1h).
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	firstSnooze := a.state.Terminals["t3"].Labels["ship.snooze_until"]
	if !strings.HasPrefix(firstSnooze, "15m:") {
		t.Fatalf("expected 15m:<ts> snooze, got %q", firstSnooze)
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	secondSnooze := a.state.Terminals["t3"].Labels["ship.snooze_until"]
	if !strings.HasPrefix(secondSnooze, "1h:") {
		t.Fatalf("expected 1h:<ts> snooze, got %q", secondSnooze)
	}
	// Simulate 50 minutes elapsing on the 1h snooze (only 10m remaining): next press must still go to change:done.
	a.state.Terminals["t3"].Labels["ship.snooze_until"] = fmt.Sprintf("1h:%d", time.Now().Add(10*time.Minute).Unix())
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone))
	if got := a.state.Terminals["t3"].Labels["ship.snooze_until"]; got != "change:done" {
		t.Fatalf("expected change:done snooze after 1h step, got %q", got)
	}
	// Auto-unsnooze + unsettle when status transitions to blocked.
	a.state.Terminals["t3"].Labels["ship.settled"] = "1"
	a.clearSnoozeSettleOnStatus("t3", "done", "blocked")
	if a.state.Terminals["t3"].Labels["ship.snooze_until"] != "" || a.state.Terminals["t3"].Labels["ship.settled"] != "" {
		t.Fatalf("expected blocked status to clear snooze & settle, got %+v", a.state.Terminals["t3"].Labels)
	}

	// 3. Mouse click on col 1 card selects it; second click focuses t2 and closes ModalBoard.
	a.handleBoardCardClick(ctx, a.state.Modal, ui.EncodeBoardHitIndex(1, 0), "t2")
	if a.state.Modal == nil || a.state.Modal.BoardCol != 1 || a.state.Modal.BoardSel[1] != 0 || a.state.Modal.BoardSelAddr[1] != "t2" {
		t.Fatalf("expected first click to select col 1 card t2, got %+v", a.state.Modal)
	}
	a.handleBoardCardClick(ctx, a.state.Modal, ui.EncodeBoardHitIndex(1, 0), "t2")
	if a.state.Modal != nil || a.state.Workspaces[0].ActiveTab != 1 {
		t.Fatalf("expected second click to focus tab 1 (t2) and close ModalBoard, got modal=%+v tab=%d", a.state.Modal, a.state.Workspaces[0].ActiveTab)
	}
	a.stopSnoozeTimer()
}

func TestSnoozedTurnEventSuppressesDoneAlerts(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	ctx := context.Background()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	defer a.stopSnoozeTimer()

	a.state.AddWorkspace("repo", "/tmp/repo", "", "t0")
	a.state.AddTab(0, "agent", "t1")
	a.state.SwitchTab(0) // t1 is unfocused (tab 1)
	a.recomputeLayoutGeometry()

	a.state.Terminals["t0"] = &hc.Terminal{Address: "t0", State: "live"}
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Turn:    1,
		Status:  &hc.Status{State: "done", App: "claude"},
		Labels: map[string]string{
			"herdr.seen":        "1",
			"ship.snooze_until": fmt.Sprintf("15m:%d", time.Now().Add(15*time.Minute).Unix()),
		},
	}

	alertCh := make(chan string, 4)
	a.alertFn = func(mode string, bell bool, screen tcell.Screen, title, body string) {
		alertCh <- title + ":" + body
	}

	// Turn 2 finishes while snoozed: must NOT push notification, toast, or host alert,
	// but still bump LastStatusChangeSeq so unseen state is preserved after unsnooze.
	a.applySingleEvent(ctx, hc.EventNotification{
		Type:     "turn",
		Terminal: "t1",
		Data:     json.RawMessage(`{"turn":2,"state":"done"}`),
	})
	if len(a.state.Notifications) != 0 {
		t.Fatalf("expected 0 notifications for snoozed turn event, got %+v", a.state.Notifications)
	}
	select {
	case got := <-alertCh:
		t.Fatalf("expected 0 host alerts for snoozed turn event, got %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	if a.state.Toast != nil {
		t.Fatalf("expected no toast for snoozed turn event, got %+v", a.state.Toast)
	}
	_, pane, ok := a.state.FindPaneByTerminal("t1")
	if !ok || pane.LastStatusChangeSeq == 0 {
		t.Fatalf("expected LastStatusChangeSeq bumped for snoozed turn event")
	}

	// Once unsnoozed, turn 3 notifies and alerts normally.
	delete(a.state.Terminals["t1"].Labels, "ship.snooze_until")
	a.applySingleEvent(ctx, hc.EventNotification{
		Type:     "turn",
		Terminal: "t1",
		Data:     json.RawMessage(`{"turn":3,"state":"done"}`),
	})
	if len(a.state.Notifications) != 1 {
		t.Fatalf("expected 1 notification after unsnooze, got %d", len(a.state.Notifications))
	}
	select {
	case <-alertCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected host alert after unsnooze")
	}
}

func TestBoardIdentityAnchoredSelectionPreventsWrongApproveAndClick(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	type keysReq struct {
		Terminal string   `json:"terminal"`
		Keys     []string `json:"keys"`
	}
	keysCh := make(chan keysReq, 4)
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		helloReply := `{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":[]}}` + "\n"
		if _, err := serverConn.Write([]byte(helloReply)); err != nil {
			return
		}
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			if req.Method == "terminal.keys" {
				var p keysReq
				_ = json.Unmarshal(req.Params, &p)
				keysCh <- p
			}
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
			if _, err := serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply)); err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("hc.NewClient: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(124, 32)

	a := New(sim, client, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	defer a.stopSnoozeTimer()
	a.state.CoreConnected = true

	a.state.AddWorkspace("repo", "/tmp/repo", "", "tB")
	a.state.AddTab(0, "agentA", "tA")
	a.state.SwitchTab(1)
	a.state.Terminals["tB"] = &hc.Terminal{Address: "tB", State: "live", Status: &hc.Status{State: "blocked", App: "claude", Message: "Allow B?"}}
	a.state.Terminals["tA"] = &hc.Terminal{Address: "tA", State: "live", Status: &hc.Status{State: "working", App: "codex"}}

	// Open Board: Needs You has [tB] at idx 0, anchored to "tB".
	a.openBoardModal()
	if a.state.Modal == nil || a.state.Modal.BoardCol != 0 || a.state.Modal.BoardSelAddr[0] != "tB" {
		t.Fatalf("expected BoardSelAddr[0]=tB, got %+v", a.state.Modal)
	}

	// Before keypress, tA becomes blocked & pinned, inserting at idx 0 ABOVE tB (now at idx 1).
	a.state.Terminals["tA"].Status = &hc.Status{State: "blocked", App: "codex", Message: "Allow A?"}
	a.state.Terminals["tA"].Labels = map[string]string{"herdr.pinned": "1"}

	// Press 'y' -> MUST approve tB (not newly inserted tA!).
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	select {
	case req := <-keysCh:
		if req.Terminal != "tB" {
			t.Fatalf("expected 'y' approve to target anchored tB, got %q", req.Terminal)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for terminal.keys RPC for tB")
	}

	// If tB leaves Needs You (transitions to working), pressing 'y' must NOT silently approve tA.
	a.state.Terminals["tB"].Status = &hc.Status{State: "working", App: "claude"}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	select {
	case req := <-keysCh:
		t.Fatalf("unexpected terminal.keys RPC %+v when anchored agent left column", req)
	case <-time.After(150 * time.Millisecond):
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "moved") {
		t.Fatalf("expected 'moved' confirmation toast, got %+v", a.state.Toast)
	}
	if a.state.Modal.BoardSelAddr[0] != "tA" {
		t.Fatalf("expected fallback anchor re-anchored to tA, got %q", a.state.Modal.BoardSelAddr[0])
	}

	// Stale click test: re-block tB (idx 1 behind pinned tA at idx 0).
	// Clicking with stale hitIndex (col 0, idx 0) but hitAddr="tB" must select & focus tB (tab 0).
	a.state.Terminals["tB"].Status = &hc.Status{State: "blocked", App: "claude", Message: "Allow B?"}
	a.handleBoardCardClick(ctx, a.state.Modal, ui.EncodeBoardHitIndex(0, 0), "tB")
	if a.state.Modal.BoardSelAddr[0] != "tB" || a.state.Modal.BoardSel[0] != 1 {
		t.Fatalf("expected click with hitAddr=tB to select tB at idx 1, got sel=%d addr=%q",
			a.state.Modal.BoardSel[0], a.state.Modal.BoardSelAddr[0])
	}
	a.handleBoardCardClick(ctx, a.state.Modal, ui.EncodeBoardHitIndex(0, 0), "tB")
	if a.state.Modal != nil || a.state.Workspaces[0].ActiveTab != 0 {
		t.Fatalf("expected second click on tB to focus tab 0 and close modal, got modal=%+v tab=%d",
			a.state.Modal, a.state.Workspaces[0].ActiveTab)
	}

	// Empty-column arrival test: open Board with Needs You empty (both working),
	// select col 0 (empty -> anchor ""), then tB blocks, renderNow() draws tB highlighted
	// and fills BoardSelAddr[0]="tB", then pinned tA blocks above tB -> pressing 'y' MUST
	// approve tB (never tA!).
	a.state.Terminals["tA"].Status = &hc.Status{State: "working", App: "codex"}
	a.state.Terminals["tB"].Status = &hc.Status{State: "working", App: "claude"}
	a.openBoardModal()
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, '1', tcell.ModNone)) // jump to empty Needs You
	if a.state.Modal.BoardCol != 0 || a.state.Modal.BoardSelAddr[0] != "" {
		t.Fatalf("expected empty col 0 with empty anchor, got col=%d addr=%q",
			a.state.Modal.BoardCol, a.state.Modal.BoardSelAddr[0])
	}
	a.state.Terminals["tB"].Status = &hc.Status{State: "blocked", App: "claude", Message: "Allow B?"}
	a.renderNow()
	if a.state.Modal.BoardSelAddr[0] != "tB" {
		t.Fatalf("expected renderNow to anchor newly drawn tB in col 0, got %q", a.state.Modal.BoardSelAddr[0])
	}
	a.state.Terminals["tA"].Status = &hc.Status{State: "blocked", App: "codex", Message: "Allow A?"}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone))
	select {
	case req := <-keysCh:
		if req.Terminal != "tB" {
			t.Fatalf("expected 'y' after empty-column arrival to target drawn tB, got %q", req.Terminal)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for terminal.keys RPC for tB after empty-column arrival")
	}
}

func TestSnoozeWakeTimerArmsAndStops(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()

	a := New(sim, nil, Options{ConfigPath: filepath.Join(tmpDir, "config.toml")})
	defer a.stopSnoozeTimer()

	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Status:  &hc.Status{State: "done", App: "claude"},
		Labels:  map[string]string{"ship.snooze_until": fmt.Sprintf("15m:%d", time.Now().Add(15*time.Minute).Unix())},
	}
	a.scheduleSnoozeWake()
	if a.snoozeTimer == nil {
		t.Fatalf("expected snoozeTimer armed when timed snooze is active")
	}

	delete(a.state.Terminals["t1"].Labels, "ship.snooze_until")
	a.scheduleSnoozeWake()
	if a.snoozeTimer != nil {
		t.Fatalf("expected snoozeTimer stopped and nil when no timed snooze remains")
	}
}

func TestLauncherModelPickerSquadBuilderAndRecipeTaskLaunch(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
	t.Setenv("HOME", tmpDir)

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	runCh := make(chan hc.RunParams, 4)
	termSeq := 0
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		helloReply := `{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":[]}}` + "\n"
		if _, err := serverConn.Write([]byte(helloReply)); err != nil {
			return
		}
		for {
			f, err := hc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Channel != 0 || f.Kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				continue
			}
			var res any = map[string]any{}
			if req.Method == "terminal.run" {
				var p hc.RunParams
				_ = json.Unmarshal(req.Params, &p)
				runCh <- p
				termSeq++
				res = hc.Terminal{
					Address: fmt.Sprintf("tsq%d", termSeq),
					State:   "running",
					Cwd:     p.Cwd,
					Argv:    p.Argv,
				}
			}
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  res,
			})
			if _, err := serverConn.Write(hc.EncodeFrame(0, hc.FrameData, reply)); err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := hc.NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("hc.NewClient: %v", err)
	}
	defer client.Close()

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	defer sim.Fini()
	sim.SetSize(120, 32)

	cfgPath := filepath.Join(tmpDir, "config.toml")
	a := New(sim, client, Options{ConfigPath: cfgPath})
	a.state.CoreConnected = true
	a.state.AddWorkspace("repo", tmpDir, "", "t0")
	a.installedAgents[""] = map[string]bool{"antigravity": true, "claude": true}

	// 1. Open Launcher, pick Antigravity with custom model "pro", add to Squad (^a),
	//    then pick Claude Code with Tab-cycled preset "opus", add to Squad (^a),
	//    set Task prompt ("Fix OAuth"), and launch Squad tab on Enter!
	m := &state.ModalState{
		Kind:          state.ModalLauncher,
		Title:         "Launch Agent / Terminal",
		LauncherItems: a.state.BuildLauncherItems(a.installedAgents[""], ""),
	}
	a.state.Modal = m

	findIdx := func(key string) int {
		for i, it := range m.LauncherItems {
			if it.Program.Key == key {
				return i
			}
		}
		t.Fatalf("launcher missing %q", key)
		return -1
	}

	// Select Antigravity -> ^l -> type "pro" -> Enter -> ^a (Pane 1).
	m.Selected = findIdx("antigravity")
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlL, 0, tcell.ModCtrl))
	if !m.ModelMode || m.ModelTargetKey != "antigravity" {
		t.Fatalf("expected ModelMode for antigravity, got %+v", m)
	}
	for _, r := range "pro" {
		a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if m.ModelMode || m.LauncherModels["antigravity"] != "pro" {
		t.Fatalf("expected antigravity model saved as 'pro', got mode=%v models=%+v", m.ModelMode, m.LauncherModels)
	}
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlA, 0, tcell.ModCtrl))

	// Select Claude Code -> ^l -> Tab cycles to first preset ("opus") -> Enter -> ^a (Pane 2).
	m.Selected = findIdx("claude")
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlL, 0, tcell.ModCtrl))
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if m.ModelInput != "opus" {
		t.Fatalf("expected Tab to cycle to first claude preset 'opus', got %q", m.ModelInput)
	}
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlA, 0, tcell.ModCtrl))
	if len(m.SquadPanes) != 2 {
		t.Fatalf("expected 2 SquadPanes queued, got %+v", m.SquadPanes)
	}

	// Verify Save Squad as Recipe (^w) persists a 2-pane recipe with per-pane models & {{task}}.
	savedCopy := append([]state.SquadPaneSpec(nil), m.SquadPanes...)
	a.handleLauncherModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlW, 0, tcell.ModCtrl))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInput || a.state.Modal.InputAction != state.InputSaveSquadRecipe {
		t.Fatalf("expected InputSaveSquadRecipe modal, got %+v", a.state.Modal)
	}
	a.state.Modal.Query = "dev-review"
	a.confirmInputModal(ctx, a.state.Modal)
	rec, ok := a.cfg.FindRecipe("dev-review")
	if !ok || len(rec.Tabs) != 1 || len(rec.Tabs[0].Panes) != 2 {
		t.Fatalf("expected saved 2-pane squad recipe 'dev-review', got ok=%v rec=%+v", ok, rec)
	}
	if rec.Tabs[0].Panes[0].Agent != "antigravity" || rec.Tabs[0].Panes[0].Model != "pro" || rec.Tabs[0].Panes[0].Task != "{{task}}" {
		t.Fatalf("unexpected pane 0 in saved squad recipe: %+v", rec.Tabs[0].Panes[0])
	}
	if rec.Tabs[0].Panes[1].Agent != "claude" || rec.Tabs[0].Panes[1].Model != "opus" || rec.Tabs[0].Panes[1].Split != "vertical" {
		t.Fatalf("unexpected pane 1 in saved squad recipe: %+v", rec.Tabs[0].Panes[1])
	}

	// Launch the Squad tab with a task prompt -> verify both terminal.run RPCs carry exact --model & --prompt-interactive!
	a.launchSquadTab(ctx, savedCopy, "Fix OAuth refresh")
	var runs []hc.RunParams
	for i := 0; i < 2; i++ {
		select {
		case p := <-runCh:
			runs = append(runs, p)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for terminal.run #%d", i+1)
		}
	}
	joined0 := strings.Join(runs[0].Argv, " ")
	joined1 := strings.Join(runs[1].Argv, " ")
	if !strings.Contains(joined0, "agy --model pro --prompt-interactive Fix OAuth refresh") {
		t.Fatalf("pane 0 argv missing agy model/task: %q", joined0)
	}
	if !strings.Contains(joined1, "claude --model opus") {
		t.Fatalf("pane 1 argv missing claude --model opus: %q", joined1)
	}
	if gotTabs := len(a.state.CurrentWorkspace().Tabs); gotTabs != 2 {
		t.Fatalf("expected Squad to add 1 new 2-pane tab in active workspace (2 total), got %d", gotTabs)
	}
	if gotPanes := a.state.CurrentTab().Layout.PaneCount(); gotPanes != 2 {
		t.Fatalf("expected new Squad tab to contain 2 split panes, got %d", gotPanes)
	}

	// 2. Squad layout ratios produce near-equal pane widths for n=3 and n=6 at 200 cols (no halving cascade).
	for _, n := range []int{3, 6} {
		var squad []state.SquadPaneSpec
		for i := 0; i < n; i++ {
			squad = append(squad, state.SquadPaneSpec{
				Item: state.LauncherItem{Kind: "agent", Name: fmt.Sprintf("ag%d", i), Program: a.state.BuildLauncherItems(a.installedAgents[""], "")[1].Program},
			})
		}
		sqRec := buildSquadRecipe("even", squad, false)
		tree, firstID := layout.NewTileLayout()
		ids := []layout.PaneID{firstID}
		for i := 1; i < n; i++ {
			p := sqRec.Tabs[0].Panes[i]
			newID := tree.SplitPane(ids[p.Target], layout.SplitVertical, 0.5)
			setSplitRatioForPair(tree.Root, ids[p.Target], newID, p.Ratio)
			ids = append(ids, newID)
		}
		rects := tree.ComputePanes(layout.Rect{W: 200, H: 40}, false)
		expectedW := 200 / n
		for _, pr := range rects {
			if pr.Rect.W < expectedW-4 || pr.Rect.W > expectedW+4 {
				t.Fatalf("n=%d pane %d width=%d, expected near %d (all=%+v)", n, pr.ID, pr.Rect.W, expectedW, rects)
			}
		}
	}

	// 3. LaunchRecipeWithTask routes --task to the first agent pane without a static task,
	//    and errors cleanly when a recipe has no pane that can accept --task.
	staticPlusFree := config.RecipeConfig{
		Name: "mixed",
		Tabs: []config.RecipeTabConfig{{
			Name: "mix",
			Panes: []config.RecipePaneConfig{
				{Name: "static", Agent: "claude", Task: "Keep watching logs"},
				{Name: "worker", Agent: "agy", Split: "vertical"},
			},
		}},
	}
	if err := a.LaunchRecipeWithTask(ctx, staticPlusFree, tmpDir, "", "Implement rate limiter", true); err != nil {
		t.Fatalf("LaunchRecipeWithTask(mixed): %v", err)
	}
	p0 := <-runCh
	p1 := <-runCh
	if !strings.Contains(strings.Join(p0.Argv, " "), "Keep watching logs") {
		t.Fatalf("pane 0 lost static task: %#v", p0.Argv)
	}
	if !strings.Contains(strings.Join(p1.Argv, " "), "--prompt-interactive Implement rate limiter") {
		t.Fatalf("pane 1 did not receive --task fallback: %#v", p1.Argv)
	}

	shellOnly := config.RecipeConfig{
		Name: "shells",
		Tabs: []config.RecipeTabConfig{{Panes: []config.RecipePaneConfig{{Name: "sh", Task: "{{task}}"}}}},
	}
	if err := a.LaunchRecipeWithTask(ctx, shellOnly, tmpDir, "", "Should fail", true); err == nil {
		t.Fatalf("expected error when passing --task to shell-only recipe (even if Task field has {{task}})")
	}

	// 4. Launcher TaskPrompt does not leak to a different agent or unrelated Squad,
	//    Esc clears TaskPrompt, ^v/^s preserves queued Squad, shells-only Squad rejects prompt mode,
	//    and a failed Squad preflight keeps modal, queue, and prompt intact.
	m2 := &state.ModalState{
		Kind:          state.ModalLauncher,
		LauncherItems: a.state.BuildLauncherItems(a.installedAgents[""], ""),
	}
	a.state.Modal = m2
	m2.Selected = findIdx("claude")
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyCtrlK, 0, tcell.ModCtrl))
	for _, r := range "Claude only task" {
		a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	// Tab exits PromptMode keeping task armed ONLY for Claude; moving to Antigravity must NOT inherit it.
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	agyItem := m2.LauncherItems[findIdx("antigravity")]
	if got := launcherTaskForItem(m2, agyItem); got != "" {
		t.Fatalf("expected Claude task not to leak to Antigravity, got %q", got)
	}
	// Queuing only Antigravity + Shell must NOT inherit Claude's scoped prompt.
	m2.SquadPanes = []state.SquadPaneSpec{{Item: agyItem}, {Item: m2.LauncherItems[0]}}
	if got := launcherTaskForSquad(m2); got != "" {
		t.Fatalf("expected Claude-scoped prompt not to leak to Antigravity+Shell squad, got %q", got)
	}
	m2.SquadPanes = nil
	// Re-enter PromptMode and press Esc -> clears TaskPrompt completely.
	m2.Selected = findIdx("claude")
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyCtrlK, 0, tcell.ModCtrl))
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if m2.TaskPrompt != "" || m2.PromptMode {
		t.Fatalf("expected Esc in PromptMode to clear TaskPrompt, got prompt=%q mode=%v", m2.TaskPrompt, m2.PromptMode)
	}
	// Shells-only Squad must refuse PromptMode on Tab/^k.
	shellItem := m2.LauncherItems[0]
	m2.SquadPanes = []state.SquadPaneSpec{{Item: shellItem}, {Item: shellItem}}
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyCtrlK, 0, tcell.ModCtrl))
	if m2.PromptMode {
		t.Fatalf("expected shells-only Squad to skip PromptMode")
	}
	// Failed Squad preflight (e.g. invalid model on shell/unsupported pane) must keep modal, queue, and prompt intact.
	m2.SquadPanes = []state.SquadPaneSpec{{Item: shellItem, Model: "opus"}, {Item: agyItem}}
	m2.TaskPrompt = "Keep me"
	m2.TaskPromptTarget = "squad"
	a.launchLauncherSelected(ctx, m2, "tab")
	if a.state.Modal != m2 || len(m2.SquadPanes) != 2 || m2.TaskPrompt != "Keep me" {
		t.Fatalf("expected failed Squad preflight to preserve modal, queue, and prompt; modal=%v panes=%d prompt=%q", a.state.Modal == m2, len(m2.SquadPanes), m2.TaskPrompt)
	}
	// Queuing a Squad pane then pressing ^v must keep modal open and preserve SquadPanes.
	m2.SquadPanes = nil
	m2.Selected = findIdx("claude")
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyCtrlA, 0, tcell.ModCtrl))
	a.handleLauncherModalKey(ctx, m2, tcell.NewEventKey(tcell.KeyCtrlV, 0, tcell.ModCtrl))
	if a.state.Modal == nil || len(m2.SquadPanes) != 1 {
		t.Fatalf("expected ^v while SquadPanes queued to preserve modal and squad, got modal=%v squad=%d", a.state.Modal != nil, len(m2.SquadPanes))
	}
}
