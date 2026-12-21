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

	// 2. Typing "al" filters live to [alpha, alpha-docs, + Create .../al]; Tab completes longest common prefix "alpha".
	ctx := context.Background()
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, 'a', 0))
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRune, 'l', 0))
	if m.DirFilter != "al" {
		t.Fatalf("expected DirFilter='al', got %q", m.DirFilter)
	}
	if len(m.DirEntries) != 3 || m.DirEntries[0].Name != "alpha" || m.DirEntries[1].Name != "alpha-docs" || m.DirEntries[2].Kind != "create" {
		t.Fatalf("expected filtered matches [alpha, alpha-docs, create], got %+v", m.DirEntries)
	}
	if m.Selected != 0 {
		t.Fatalf("expected first match selected when matches exist, got Selected=%d", m.Selected)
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

	// 6. Clicking [Open Here] (preferBrowseDir=true) on a nonexistent path keeps modal open
	//    with a helpful error toast pointing to + Create, and does NOT silently mkdir.
	missingDir := filepath.Join(root, "does-not-exist-xyz")
	m.Query = missingDir
	a.refreshNewWorkspaceModal(m, true)
	if len(m.DirEntries) != 1 || m.DirEntries[0].Kind != "create" {
		t.Fatalf("expected single create row for missing path, got %+v", m.DirEntries)
	}
	a.state.Toast = nil
	a.confirmNewWorkspaceModal(ctx, m, true)
	if a.state.Modal == nil {
		t.Fatalf("expected modal to remain open when clicking Open Here on nonexistent filter path")
	}
	if a.state.Toast == nil || !a.state.Toast.IsError || !strings.Contains(a.state.Toast.Message, "+ Create") {
		t.Fatalf("expected error toast pointing to + Create, got %+v", a.state.Toast)
	}
	if isExistingDir(missingDir) {
		t.Fatalf("Open Here must not silently create %q", missingDir)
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

func TestNewWorkspaceCreateMissingFolderAndEdgeCases(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ship-herdr"), 0o755); err != nil {
		t.Fatal(err)
	}
	notesFile := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(notesFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	danglingLink := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(root, "no-such-target"), danglingLink); err != nil {
		t.Fatal(err)
	}

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)

	newApp := func() *App {
		st := state.NewAppState()
		st.AddWorkspace("root", root, "", "t1")
		return &App{
			state:  st,
			cfg:    config.Default(),
			opts:   Options{InitialCwd: root},
			screen: sim,
		}
	}
	ctx := context.Background()

	// 1. Zero matches + nested missing path: create row is first & selected; Tab and -> are no-ops; Enter runs mkdir -p.
	a := newApp()
	a.openNewWorkspaceModal()
	m := a.state.Modal
	nestedTarget := filepath.Join(root, "brand-new", "sub", "proj")
	m.Query = nestedTarget
	a.refreshNewWorkspaceModal(m, true)
	if m.DirError != "" || len(m.DirEntries) != 1 || m.DirEntries[0].Kind != "create" || m.DirEntries[0].Path != nestedTarget || m.Selected != 0 {
		t.Fatalf("expected single selected create row for nested missing path, got err=%q sel=%d entries=%+v", m.DirError, m.Selected, m.DirEntries)
	}
	// Tab and Right on the create row must be no-ops.
	qBefore := m.Query
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyRight, 0, 0))
	if m.Query != qBefore || m.Selected != 0 || isExistingDir(nestedTarget) {
		t.Fatalf("Tab/Right on create row should be no-ops: query=%q sel=%d created=%v", m.Query, m.Selected, isExistingDir(nestedTarget))
	}
	// Enter creates nested dirs and closes modal.
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	if a.state.Modal != nil {
		t.Fatalf("expected modal closed after Enter on create row")
	}
	if !isExistingDir(nestedTarget) {
		t.Fatalf("expected %q created by Enter on create row", nestedTarget)
	}

	// 2. Partial match: create row comes AFTER matches; Enter opens the match and does NOT create "ship".
	a = newApp()
	a.openNewWorkspaceModal()
	m = a.state.Modal
	shipMissing := filepath.Join(root, "ship")
	m.Query = shipMissing
	a.refreshNewWorkspaceModal(m, true)
	if len(m.DirEntries) != 2 || m.DirEntries[0].Kind != "dir" || m.DirEntries[0].Name != "ship-herdr" || m.DirEntries[1].Kind != "create" || m.DirEntries[1].Path != shipMissing {
		t.Fatalf("expected [ship-herdr, create(ship)], got %+v", m.DirEntries)
	}
	if m.Selected != 0 {
		t.Fatalf("expected match selected first, got %d", m.Selected)
	}
	a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	if a.state.Modal != nil {
		t.Fatalf("expected modal closed when confirming existing match")
	}
	if isExistingDir(shipMissing) {
		t.Fatalf("Enter on partial match must NOT create %q", shipMissing)
	}
	// Clicking the create row explicitly DOES create root/ship.
	a = newApp()
	a.openNewWorkspaceModal()
	m = a.state.Modal
	m.Query = shipMissing
	a.refreshNewWorkspaceModal(m, true)
	a.activateModalRow(ctx, m, 1, "")
	if a.state.Modal != nil || !isExistingDir(shipMissing) {
		t.Fatalf("clicking create row should create %q and close modal (modal=%v exists=%v)", shipMissing, a.state.Modal != nil, isExistingDir(shipMissing))
	}

	// 3. Trailing-slash missing path and relative/.. path cleaning both produce a clean create row.
	a = newApp()
	a.openNewWorkspaceModal()
	m = a.state.Modal
	trailingTarget := filepath.Join(root, "trail", "deep")
	m.Query = trailingTarget + "/"
	a.refreshNewWorkspaceModal(m, true)
	if m.DirError != "" || len(m.DirEntries) != 1 || m.DirEntries[0].Kind != "create" || m.DirEntries[0].Path != trailingTarget {
		t.Fatalf("trailing-slash missing path should emit clean create row, got err=%q entries=%+v", m.DirError, m.DirEntries)
	}
	m.Query = "foo/../clean-rel"
	a.refreshNewWorkspaceModal(m, true)
	wantRel := filepath.Join(root, "clean-rel")
	if m.DirError != "" || len(m.DirEntries) != 1 || m.DirEntries[0].Kind != "create" || m.DirEntries[0].Path != wantRel {
		t.Fatalf("relative .. path should emit cleaned absolute create row %q, got err=%q entries=%+v", wantRel, m.DirError, m.DirEntries)
	}

	// 4. File-in-path, existing-file target, and dangling symlink must NEVER offer a create row.
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"existing-file", notesFile},
		{"file-in-path", filepath.Join(notesFile, "sub")},
		{"dangling-symlink", danglingLink},
		{"dangling-symlink-sub", filepath.Join(danglingLink, "sub")},
	} {
		a = newApp()
		a.openNewWorkspaceModal()
		m = a.state.Modal
		m.Query = tc.query
		a.refreshNewWorkspaceModal(m, true)
		for _, e := range m.DirEntries {
			if e.Kind == "create" {
				t.Fatalf("%s (%q): must not emit create row, got %+v", tc.name, tc.query, m.DirEntries)
			}
		}
		if m.DirError != "not a directory" {
			t.Fatalf("%s (%q): expected DirError='not a directory', got %q (entries=%+v)", tc.name, tc.query, m.DirError, m.DirEntries)
		}
		// Pressing Enter must keep modal open and show an error toast.
		a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
		if a.state.Modal == nil || a.state.Toast == nil || !a.state.Toast.IsError {
			t.Fatalf("%s (%q): Enter should keep modal open with error toast, got modal=%v toast=%+v", tc.name, tc.query, a.state.Modal != nil, a.state.Toast)
		}
	}

	// 4b. ~user paths (unsupported by expandHomePath) must not offer to create a literal "~user" folder.
	a = newApp()
	a.openNewWorkspaceModal()
	m = a.state.Modal
	m.Query = "~otheruser/proj"
	a.refreshNewWorkspaceModal(m, true)
	for _, e := range m.DirEntries {
		if e.Kind == "create" {
			t.Fatalf("~otheruser/proj must not emit create row, got %+v", m.DirEntries)
		}
	}
	if m.DirError != "~user paths not supported" {
		t.Fatalf("~otheruser/proj expected DirError='~user paths not supported', got %q", m.DirError)
	}

	// 5. MkdirAll permission failure (0500 parent; skip when running as root) shows toast and keeps modal open.
	if os.Geteuid() != 0 {
		roParent := filepath.Join(root, "readonly-parent")
		if err := os.MkdirAll(roParent, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(roParent, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roParent, 0o755) })

		a = newApp()
		a.openNewWorkspaceModal()
		m = a.state.Modal
		m.Query = filepath.Join(roParent, "denied-child")
		a.refreshNewWorkspaceModal(m, true)
		if len(m.DirEntries) != 1 || m.DirEntries[0].Kind != "create" {
			t.Fatalf("expected create row under 0500 parent, got err=%q entries=%+v", m.DirError, m.DirEntries)
		}
		a.handleNewWorkspaceModalKey(ctx, m, tcell.NewEventKey(tcell.KeyEnter, 0, 0))
		if a.state.Modal == nil {
			t.Fatalf("expected modal to remain open when MkdirAll fails")
		}
		if a.state.Toast == nil || !a.state.Toast.IsError || !strings.HasPrefix(a.state.Toast.Message, "Cannot create folder:") {
			t.Fatalf("expected 'Cannot create folder:' error toast, got %+v", a.state.Toast)
		}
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
	st.FocusedDockPane = state.DockSpacesPaneID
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
