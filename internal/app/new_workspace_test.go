package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestNewWorkspaceFolderTreeAndAutocomplete(t *testing.T) {
	root := t.TempDir()
	// Create realistic directory tree:
	// root/
	//   alpha/        (git repo)
	//   alpha-docs/
	//   beta/
	//     nested/
	//   .hidden-dir/
	//   plain.txt     (file, must not appear in folder picker)
	for _, rel := range []string{
		"alpha/.git",
		"alpha-docs",
		"beta/nested",
		".hidden-dir",
	} {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write plain.txt: %v", err)
	}

	st := state.NewAppState()
	st.AddWorkspace("root", root, "", "t1")
	a := &App{
		state: st,
		cfg:   config.Default(),
		opts:  Options{InitialCwd: root},
	}

	// 1. Opening New Workspace defaults to current workspace CWD with trailing slash and lists current + parent + visible subdirs.
	a.openNewWorkspaceModal()
	m := a.state.Modal
	if m == nil || m.Kind != state.ModalNewWorkspace {
		t.Fatalf("expected ModalNewWorkspace, got %+v", m)
	}
	if !m.DirExists || m.DirBrowsePath != root {
		t.Fatalf("expected DirBrowsePath=%q DirExists=true, got %q exists=%v", root, m.DirBrowsePath, m.DirExists)
	}
	if !strings.HasSuffix(m.Query, "/") {
		t.Fatalf("expected trailing slash on initial query, got %q", m.Query)
	}

	var dirNames []string
	alphaIsGit := false
	for _, e := range m.DirEntries {
		if e.Kind == "dir" {
			dirNames = append(dirNames, e.Name)
			if e.Name == "alpha" && e.IsGit {
				alphaIsGit = true
			}
		}
	}
	if strings.Join(dirNames, ",") != "alpha,alpha-docs,beta" {
		t.Fatalf("expected sorted visible subdirs [alpha,alpha-docs,beta], got %v", dirNames)
	}
	if !alphaIsGit {
		t.Fatalf("expected .git badge detected on alpha")
	}

	// 2. Typing "al" filters live to [alpha, alpha-docs]; Tab completes longest common prefix "alpha".
	ctx := context.Background()
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, 'a', 0))
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, 'l', 0))
	if m.DirFilter != "al" {
		t.Fatalf("expected DirFilter='al', got %q", m.DirFilter)
	}
	if len(m.DirEntries) != 2 || m.DirEntries[0].Name != "alpha" || m.DirEntries[1].Name != "alpha-docs" {
		t.Fatalf("expected filtered matches [alpha, alpha-docs], got %+v", m.DirEntries)
	}

	// First Tab completes common prefix "alpha"; second Tab drills into alpha/.
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	if m.DirFilter != "alpha" || !m.DirExists {
		t.Fatalf("expected first Tab to complete LCP 'alpha' (exists=true), got filter=%q exists=%v query=%q", m.DirFilter, m.DirExists, m.Query)
	}
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	if m.DirBrowsePath != filepath.Join(root, "alpha") || m.DirFilter != "" {
		t.Fatalf("expected second Tab to drill into alpha/, got browse=%q filter=%q query=%q", m.DirBrowsePath, m.DirFilter, m.Query)
	}

	// 3. Left / Shift+Tab navigates back up to parent (root).
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyLeft, 0, 0))
	if m.DirBrowsePath != root || m.DirFilter != "" {
		t.Fatalf("expected Left to navigate up to %q, got %q (filter=%q)", root, m.DirBrowsePath, m.DirFilter)
	}

	// 4. Typing a leading dot reveals hidden dirs automatically; toggling Ctrl+H also reveals them.
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlH, 0, tcell.ModCtrl))
	foundHidden := false
	for _, e := range m.DirEntries {
		if e.Name == ".hidden-dir" {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Fatalf("expected .hidden-dir visible after Ctrl+H toggle, got %+v", m.DirEntries)
	}

	// 5. Navigating down to beta -> Right drills into beta/ showing nested; Ctrl+W pops back to root/.
	for i, e := range m.DirEntries {
		if e.Name == "beta" {
			m.Selected = i
			break
		}
	}
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRight, 0, 0))
	if m.DirBrowsePath != filepath.Join(root, "beta") {
		t.Fatalf("expected Right to drill into beta/, got %q", m.DirBrowsePath)
	}
	foundNested := false
	for _, e := range m.DirEntries {
		if e.Name == "nested" {
			foundNested = true
		}
	}
	if !foundNested {
		t.Fatalf("expected nested subdir inside beta/, got %+v", m.DirEntries)
	}
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyCtrlW, 0, tcell.ModCtrl))
	if m.DirBrowsePath != root {
		t.Fatalf("expected Ctrl+W to delete last segment back to %q, got %q", root, m.DirBrowsePath)
	}

	// 6. Confirming a nonexistent path (via Enter OR [Open Here] preferBrowseDir=true)
	//    keeps modal open and sets an error toast instead of silently falling back to parent dir.
	m.Query = filepath.Join(root, "does-not-exist-xyz")
	a.refreshNewWorkspaceModal(m, true)
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	if a.state.Modal == nil {
		t.Fatalf("expected modal to remain open when confirming nonexistent directory via Enter")
	}
	if a.state.Toast == nil || !a.state.Toast.IsError {
		t.Fatalf("expected error toast for nonexistent directory via Enter, got %+v", a.state.Toast)
	}
	a.state.Toast = nil
	a.confirmNewWorkspaceModal(ctx, m, true)
	if a.state.Modal == nil {
		t.Fatalf("expected modal to remain open when clicking Open Here on nonexistent filter path")
	}
	if a.state.Toast == nil || !a.state.Toast.IsError {
		t.Fatalf("expected error toast when clicking Open Here on nonexistent filter path, got %+v", a.state.Toast)
	}

	// 7. Tab LCP completion prefers prefix matches so an unrelated substring match
	//    (e.g. my-ship alongside ship-cli & ship-herdr) cannot collapse LCP to "".
	for _, d := range []string{"ship-cli", "ship-herdr", "my-ship"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.Query = filepath.Join(root, "ship")
	a.refreshNewWorkspaceModal(m, true)
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	if m.DirFilter != "ship-" || m.DirBrowsePath != root {
		t.Fatalf("expected Tab to complete shared prefix 'ship-' in %q despite substring match my-ship, got browse=%q filter=%q query=%q", root, m.DirBrowsePath, m.DirFilter, m.Query)
	}
}

func TestSettingsModalSearchFilterAdjustAndEscape(t *testing.T) {
	ctx := context.Background()
	a := &App{
		cfg:   config.Default(),
		state: state.NewAppState(),
	}
	m := &state.ModalState{Kind: state.ModalSettings, Title: "Settings"}
	a.state.Modal = m

	// 1. Type "mouse" -> narrows filtered list to Mouse support.
	for _, r := range "mouse" {
		a.handleSettingsModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, r, 0))
	}
	if m.Query != "mouse" {
		t.Fatalf("expected Settings query 'mouse', got %q", m.Query)
	}
	beforeMouse := a.cfg.Mouse
	// 2. Press Enter -> toggles Mouse support on the filtered row!
	a.handleSettingsModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	if a.cfg.Mouse == beforeMouse {
		t.Fatalf("expected Enter on filtered 'mouse' setting to toggle Mouse support (remained %v)", a.cfg.Mouse)
	}
	// 3. First Esc clears query while keeping Settings modal open; second Esc closes modal.
	a.handleSettingsModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEscape, 0, 0))
	if a.state.Modal == nil || m.Query != "" {
		t.Fatalf("expected first Esc to clear search query and keep modal open, got modal=%v query=%q", a.state.Modal, m.Query)
	}
	a.handleSettingsModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEscape, 0, 0))
	if a.state.Modal != nil {
		t.Fatalf("expected second Esc to close Settings modal")
	}
}

func TestSpacesMachineHeaderKeyGuardsAndConnectingState(t *testing.T) {
	ctx := context.Background()
	st := state.NewAppState()
	st.CoreConnected = true
	st.Machines = []hc.MachineView{
		{Name: "macos", Target: "jm@100.64.12.46", State: "connecting"},
	}
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/local"}
	st.AddWorkspace("local-app", "/srv/local", "", "t1")
	st.Mode = state.ModeNavigate
	st.NavigateSection = 0
	st.SelectedWorkspace = 0
	st.SelectedSpaceHeaderKey = state.SpaceMachineGroupKey("macos")

	cfg := config.Default()
	km, _ := config.BuildKeymap(cfg.Keys)
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 34)
	a := &App{
		cfg:      cfg,
		keymap:   km,
		palette:  config.PaletteForConfig(cfg),
		screen:   sim,
		state:    st,
		runtimes: make(map[layout.PaneID]*paneRuntime),
	}

	// 'd' and 'r' must NOT touch SelectedWorkspace while a machine header is highlighted.
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', 0))
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'r', 0))
	if st.Modal != nil {
		t.Fatalf("expected 'd'/'r' on SPACES machine header not to open workspace modal, got %+v", st.Modal)
	}

	// Space toggles collapse on the selected machine header.
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, ' ', 0))
	if !st.SidebarCollapsedGroups[state.SpaceMachineGroupKey("macos")] {
		t.Fatalf("expected Space to collapse selected SPACES machine header")
	}

	// Activating an empty remote machine in 'connecting' state shows a toast instead of opening a workspace.
	a.activateSpaceMachineHeader(ctx, state.SidebarSpaceRow{
		Kind:         state.SidebarSpaceRowMachineHeader,
		Machine:      "macos",
		MachineState: "connecting",
		MachineCount: 0,
	})
	if st.Toast == nil || !strings.Contains(st.Toast.Message, "Connecting to") {
		t.Fatalf("expected 'Connecting to' toast for connecting empty machine, got %+v", st.Toast)
	}
}
