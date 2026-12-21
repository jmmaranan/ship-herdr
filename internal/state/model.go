package state

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// InputMode represents the top-level modal input state of the TUI.
// Focus on outer pinned dock widgets (Spaces, Herd, Files, Changes) uses ModeNormal
// with AppState.FocusedDockPane set to the corresponding Dock*PaneID.
type InputMode int

const (
	ModeNormal InputMode = iota
	ModePrefix
	ModeResize
	ModeCopy
)

func (m InputMode) String() string {
	switch m {
	case ModePrefix:
		return "PREFIX"
	case ModeResize:
		return "RESIZE"
	case ModeCopy:
		return "COPY"
	default:
		return "NORMAL"
	}
}

const (
	// SessionSourceArgv indicates PersistedAgentSession.SessionID was extracted from live process argv.
	SessionSourceArgv = "argv"
	// SessionSourceLabel indicates PersistedAgentSession.SessionID came from hc ship.resume_* labels.
	SessionSourceLabel = "label"
)

// PersistedAgentSession records the last-seen coding agent and native session reference
// for a pane so ship-herdr can offer or automate Layer 2 recovery after a reboot/restart
// when herdr-core did not already resume the process via OSC 7577.
type PersistedAgentSession struct {
	AgentKey      string   `json:"agent_key,omitempty"`
	SessionID     string   `json:"session_id,omitempty"`
	SessionSource string   `json:"session_source,omitempty"` // "argv" or "label"
	ResumeArgv    []string `json:"resume_argv,omitempty"`
	Cwd           string   `json:"cwd,omitempty"`
	ShellPID      uint32   `json:"shell_pid,omitempty"`
	WasRunning    bool     `json:"was_running,omitempty"`
	UpdatedMs     uint64   `json:"updated_ms,omitempty"`
}

// Clone returns a deep copy of s.
func (s *PersistedAgentSession) Clone() *PersistedAgentSession {
	if s == nil {
		return nil
	}
	cp := *s
	if len(s.ResumeArgv) > 0 {
		cp.ResumeArgv = append([]string(nil), s.ResumeArgv...)
	}
	return &cp
}

// PendingAgentResume holds a computed Layer 2 recovery action for an interrupted pane
// (runtime-only, not persisted to doc state).
type PendingAgentResume struct {
	AgentKey  string
	AgentName string
	SessionID string
	Argv      []string
	Cwd       string
	ExactID   bool // true when resuming a specific session ID or explicit argv
	NeedsPick bool // true when multiple interrupted panes share cwd with no session ID
	LabelOnly bool // true when synthesized solely from hc labels without saved LastAgent
}

// PaneKind identifies whether a BSP layout leaf hosts a herdr-core terminal or a native widget.
type PaneKind string

const (
	PaneTerminal PaneKind = "terminal"
	PaneWidget   PaneKind = "widget"
)

// WidgetKind identifies the native UI widget hosted inside a PaneWidget leaf.
type WidgetKind string

const (
	WidgetSpaces  WidgetKind = "spaces"
	WidgetHerd    WidgetKind = "herd"
	WidgetFiles   WidgetKind = "files"
	WidgetChanges WidgetKind = "changes"
	WidgetBoard   WidgetKind = "board"
)

// ParseWidgetKind validates and returns the canonical WidgetKind for raw.
func ParseWidgetKind(raw string) (WidgetKind, bool) {
	norm, ok := config.NormalizeWidgetKind(raw)
	if !ok {
		return "", false
	}
	return WidgetKind(norm), true
}

// WidgetTitle returns the human-readable title shown in a PaneWidget's frame header and tab label.
func WidgetTitle(w WidgetKind) string {
	switch w {
	case WidgetSpaces:
		return "Spaces"
	case WidgetHerd:
		return "Herd"
	case WidgetFiles:
		return "Files"
	case WidgetChanges:
		return "Changes"
	case WidgetBoard:
		return "Board"
	default:
		return "Widget"
	}
}

// WidgetIcon returns the compact single-cell glyph for a PaneWidget header.
func WidgetIcon(w WidgetKind) rune {
	switch w {
	case WidgetSpaces:
		return '▤'
	case WidgetHerd:
		return '✦'
	case WidgetFiles:
		return '⊞'
	case WidgetChanges:
		return '⎇'
	case WidgetBoard:
		return '▦'
	default:
		return '◈'
	}
}

// Reserved high-bit PaneIDs for outer pinned dock widgets in the unified root spatial grid.
// These never collide with allocated or persisted tab PaneIDs.
const (
	DockSpacesPaneID  layout.PaneID = layout.DockPaneIDBase + 1
	DockHerdPaneID    layout.PaneID = layout.DockPaneIDBase + 2
	DockFilesPaneID   layout.PaneID = layout.DockPaneIDBase + 3
	DockChangesPaneID layout.PaneID = layout.DockPaneIDBase + 4
)

// IsDockPaneID reports whether id refers to an outer pinned dock PaneWidget leaf.
func IsDockPaneID(id layout.PaneID) bool {
	return id >= DockSpacesPaneID && id <= DockChangesPaneID
}

// DockWidgetKind returns the WidgetKind for an outer pinned dock PaneID.
func DockWidgetKind(id layout.PaneID) (WidgetKind, bool) {
	switch id {
	case DockSpacesPaneID:
		return WidgetSpaces, true
	case DockHerdPaneID:
		return WidgetHerd, true
	case DockFilesPaneID:
		return WidgetFiles, true
	case DockChangesPaneID:
		return WidgetChanges, true
	default:
		return "", false
	}
}

// DockPaneIDForWidget returns the outer pinned dock PaneID for a dockable WidgetKind.
func DockPaneIDForWidget(w WidgetKind) (layout.PaneID, bool) {
	switch w {
	case WidgetSpaces:
		return DockSpacesPaneID, true
	case WidgetHerd:
		return DockHerdPaneID, true
	case WidgetFiles:
		return DockFilesPaneID, true
	case WidgetChanges:
		return DockChangesPaneID, true
	default:
		return 0, false
	}
}

// BoardWidgetState holds independent UI state for a docked/tiled WidgetBoard pane
// so it does not collide with ModalBoard state.
type BoardWidgetState struct {
	Col          int
	SearchActive bool
	Query        string
	Sel          [4]int
	SelAddr      [4]string
	Scroll       [4]int
	ShowShelved  bool
	ShowAll      bool
}

// Pane binds a BSP layout leaf to a herdr-core terminal address (PaneTerminal)
// or a built-in native UI widget (PaneWidget).
type Pane struct {
	ID                        layout.PaneID
	Kind                      PaneKind
	Widget                    WidgetKind
	TerminalAddr              string
	CustomName                string
	SeenSeq                   uint64
	LastStatusChangeSeq       uint64
	LastKnownCwd              string
	LastAgent                 *PersistedAgentSession
	PendingResume             *PendingAgentResume
	AgentSeenLive             bool // runtime-only: true once an agent was observed running in this pane since startup/restart
	AwaitingRestartForeground bool // runtime-only: true after a restarted event until the first foreground event arrives
}

// EffectiveKind returns the pane's kind, treating empty legacy values as PaneTerminal.
func (p *Pane) EffectiveKind() PaneKind {
	if p != nil && p.Kind == PaneWidget && p.Widget != "" {
		return PaneWidget
	}
	return PaneTerminal
}

// IsWidget reports whether p hosts a built-in native widget rather than a terminal.
func (p *Pane) IsWidget() bool {
	return p != nil && p.EffectiveKind() == PaneWidget
}

// IsTerminal reports whether p hosts a herdr-core terminal.
func (p *Pane) IsTerminal() bool {
	return p != nil && !p.IsWidget()
}

// Tab contains a BSP layout and its pane records.
type Tab struct {
	ID                string
	Name              string
	CustomName        bool    // true when explicitly renamed by the user or inherited from herdr-app
	LocalNameOverride bool    // true when renamed/cleared locally in ship-herdr (protects against stale herdr-app doc clobbers)
	HerdrAppName      *string // last tab name observed from herdr-app for SourceTabID
	SourceTabID       string  // optional herdr-app tab ID for live name sync
	Layout            *layout.TileLayout
	Panes             map[layout.PaneID]*Pane
	Zoomed            bool
	Broadcast         bool   // sync keyboard/paste input to all visible split panes in this tab
	LastLayoutPreset  string // last applied BSP preset for cycling via ctrl+b E
}

// Workspace groups tabs under a project directory (or remote machine).
type Workspace struct {
	ID                string
	Name              string
	LocalNameOverride bool    // true when renamed locally in ship-herdr (protects against stale herdr-app doc clobbers)
	HerdrAppName      *string // last space name observed from herdr-app for SourceSpaceID
	Cwd               string
	Machine           string // empty for local core; remote machine name otherwise
	SourceSpaceID     string // optional herdr-app space ID for live name sync
	Pinned            bool   // pinned into top PINNED focus group in SPACES
	GitCommonDir      string // cached canonical git common-dir for frame-1 worktree clustering
	IsWorktree        bool   // cached linked-worktree flag for frame-1 clustering
	Tabs              []*Tab
	ActiveTab         int
	TabScroll         int  // first visible tab index in the tab bar when overflowing
	TabScrollManual   bool // true when user manually scrolled tab bar via ◀/▶ or mouse wheel
}

func (w *Workspace) CurrentTab() *Tab {
	if w == nil || len(w.Tabs) == 0 {
		return nil
	}
	if w.ActiveTab < 0 || w.ActiveTab >= len(w.Tabs) {
		w.ActiveTab = 0
	}
	return w.Tabs[w.ActiveTab]
}

// PaneLocation identifies a pane inside the workspace/tab hierarchy.
type PaneLocation struct {
	WorkspaceIdx int
	TabIdx       int
	PaneID       layout.PaneID
	TerminalAddr string
}

// AgentEntry represents a single row in the sidebar's Agents panel.
type AgentEntry struct {
	WorkspaceIdx  int
	TabIdx        int
	PaneID        layout.PaneID
	TerminalAddr  string
	Machine       string
	Workspace     string
	TabName       string
	PaneName      string
	Title         string
	Program       programs.Info
	Status        string // blocked, error, working, done, idle, lost, finished, ""
	StatusKind    string // permission, question, auth
	Message       string
	Progress      *uint8
	Unseen        bool
	Active        bool
	Parent        string
	Cwd           string
	StatusSeq     uint64
	StatusMs      uint64 // Unix ms when status last changed (or created_ms fallback) for HERD elapsed time
	LastUpdatedMs uint64
	IsAgent       bool
	Pinned        bool
	Snoozed       bool
	SnoozeUntil   int64  // Unix seconds when SnoozeMode == "until"
	SnoozeMode    string // "", "until", "change"
	Settled       bool
	IsSubAgent    bool
	Depth         int
	TreePrefix    string
	Mounted       bool
	PendingResume *PendingAgentResume
}

// SidebarSpaceRowKind differentiates machine headers, top-level workspace rows, and expanded
// nested tab rows inside the SPACES accordion list.
type SidebarSpaceRowKind int

const (
	SidebarSpaceRowWorkspace SidebarSpaceRowKind = iota
	SidebarSpaceRowTab
	SidebarSpaceRowMachineHeader
	SidebarSpaceRowSectionHeader
)

// SidebarSpaceRow is one renderable row in the SPACES accordion panel.
type SidebarSpaceRow struct {
	Kind                    SidebarSpaceRowKind
	WorkspaceIdx            int
	TabIdx                  int // -1 for workspace/header rows; >= 0 for nested tab rows
	VisualIndex             int // 1-based quick-jump display index for workspace rows (PINNED first)
	Expanded                bool
	HasTabs                 bool
	IsLastTab               bool
	Machine                 string // "" for local; remote machine name otherwise
	MachineTitle            string // formatted machine header title (e.g. "LOCAL" or "macos · a7f2.46")
	MachineState            string // "connected", "connecting", "disconnected"
	MachineCount            int    // workspace count in this machine section
	Collapsed               bool   // true when section/machine header is collapsed
	Grouped                 bool   // true when SPACES is rendering under section/machine headers
	SectionKey              string // collapse key for SidebarSpaceRowSectionHeader / machine header
	SectionTitle            string // header title ("PINNED", "SPACES", or orphan repo name)
	SectionCount            int    // item count shown in section header
	IsPinned                bool   // true for workspace/tab rows inside PINNED (N)
	IsWorktreeClusterChild  bool   // true for linked worktree rows clustered under a parent/repo header
	IsWorktreeClusterHeader bool   // true for orphan worktree repo cluster headers
	ClusterKey              string // canonical machine + NUL + commonDir when clustered
}

// IsHeader reports whether r is a non-workspace collapsible header row in SPACES.
func (r SidebarSpaceRow) IsHeader() bool {
	return r.Kind == SidebarSpaceRowMachineHeader || r.Kind == SidebarSpaceRowSectionHeader
}

// HeaderKey returns the collapse key in SidebarCollapsedGroups for header rows.
func (r SidebarSpaceRow) HeaderKey() string {
	if r.SectionKey != "" {
		return r.SectionKey
	}
	if r.Kind == SidebarSpaceRowMachineHeader {
		return SpaceMachineGroupKey(r.Machine)
	}
	return ""
}

// SidebarRowKind differentiates collapsible group headers from selectable entries
// in the scrollable lower sidebar list.
type SidebarRowKind int

const (
	SidebarRowEntry SidebarRowKind = iota
	SidebarRowGroupHeader
)

// SidebarRow is one renderable row in the lower sidebar panel.
type SidebarRow struct {
	Kind         SidebarRowKind
	GroupKey     string        // "agents", "terminals", or "agent:<program_key>"
	GroupTitle   string        // e.g. "AGENTS", "CLAUDE CODE", "TERMINALS"
	GroupProgram programs.Info // brand icon/color for "agent" group headers
	HasProgram   bool
	GroupCount   int
	Collapsed    bool
	EntryIndex   int // index into AgentEntries() when Kind == SidebarRowEntry
	Entry        AgentEntry
}

// Toast is a transient floating feedback banner.
type Toast struct {
	Message   string
	IsError   bool
	ExpiresAt time.Time
}

// Notification records an agent transition (done / blocked / error) for quick jump (`prefix+o`)
// and persistent in-session triage history (`prefix+i`).
type Notification struct {
	ID            uint64
	Target        PaneLocation
	TerminalName  string
	WorkspaceName string
	Program       programs.Info
	HasProgram    bool
	Summary       string
	Status        string
	StatusKind    string
	Message       string
	CreatedAt     time.Time
	Read          bool
}

// CopyModeState tracks vim-style cursor, selection, and search inside a pane's scrollback+screen.
type CopyModeState struct {
	PaneID        layout.PaneID
	CursorRow     int // 0 = top of scrollback, ScrollbackLen + y = screen row y
	CursorCol     int
	Visual        bool
	VisualLine    bool
	AnchorRow     int
	AnchorCol     int
	SearchActive  bool
	SearchForward bool
	SearchQuery   string
	SearchOrigRow int
	SearchOrigCol int
	LastSearch    string
	LastForward   bool
	PendingG      bool
}

// ModalKind identifies the active overlay modal, if any.
type ModalKind int

const (
	ModalNone ModalKind = iota
	ModalNavigator
	ModalHelp
	ModalSettings
	ModalInput
	ModalConfirm
	ModalNewWorkspace
	ModalMachines
	ModalWorktrees
	ModalNewWorktree
	ModalLauncher
	ModalPalette
	ModalPaneTransfer
	ModalUpdate
	ModalShipMenu
	ModalRowActions
	ModalTabList
	ModalPaneList
	ModalCoreHealth
	ModalBoard
	ModalPicker
	ModalReport
	ModalInbox
)

// InputAction identifies what a text input modal applies to on Enter.
type InputAction int

const (
	InputNone InputAction = iota
	InputRenameWorkspace
	InputRenameTab
	InputRenamePane
	InputRenameAgent
	InputNewWorkspacePath
	InputAddMachine
	InputRunCommand
	InputSendToTerminal
	InputSaveRecipe
	InputSaveSquadRecipe
	InputWatchOutput
	InputPutFile
	InputCLIPrompt
)

// ConfirmAction identifies what a confirmation dialog performs on confirm.
type ConfirmAction int

const (
	ConfirmNone ConfirmAction = iota
	ConfirmCloseWorkspace
	ConfirmCloseTab
	ConfirmClosePane
	ConfirmRemoveMachine
	ConfirmRemoveWorktree
	ConfirmTrustWorktreeHook
	ConfirmInterruptAgent
	ConfirmDetach
)

// NavigatorItem is a searchable entry in the fuzzy session navigator (`prefix+g`).
type NavigatorItem struct {
	Kind         string // "workspace", "tab", "pane", "terminal", "template", "machine"
	Label        string
	Sublabel     string
	Status       string
	Program      programs.Info
	HasProgram   bool
	WorkspaceIdx int
	TabIdx       int
	PaneID       layout.PaneID
	TerminalAddr string
	TemplateName string
	MachineName  string
}

// LauncherItem represents a launchable shell, detected coding agent, or hc template
// inside the Quick Agent Launcher (`prefix+shift+a` or tab-bar `+`).
type LauncherItem struct {
	Kind        string // "shell", "agent", "template"
	Key         string
	Name        string
	Description string
	Error       string // non-empty for malformed hc templates
	Program     programs.Info
	Argv        []string
	Installed   bool
	Hotkey      rune // '1'..'9' for installed coding agents
}

// PaletteItem is a searchable command entry in the Fuzzy Command Palette.
type PaletteItem struct {
	ID       string // e.g. "action:split_vertical", "theme:tokyo_night", "layout:mobile", "custom:0", "cmd:save_config"
	Category string // "Action", "Sidebar", "Layout", "Theme", "Custom"
	Label    string
	Shortcut string
	Action   int    // config.Action cast to int (0 for non-action palette items)
	Value    string // payload (theme name, layout mode, custom command index)
}

// DirPickerEntry represents one browsable folder entry inside ModalNewWorkspace.
type DirPickerEntry struct {
	Kind   string // "current", "parent", "dir"
	Name   string // display name ("..", folder basename, or compacted current path)
	Path   string // absolute directory path
	IsGit  bool   // true when .git exists inside Path
	IsLast bool   // true when this is the last child dir in the list (for └─ vs ├─)
}

// WorktreeModalItem combines git worktree metadata with its linked ship workspace (if open).
type WorktreeModalItem struct {
	Info          workspace.WorktreeInfo
	WorkspaceIdx  int // -1 when not currently open in ship
	WorkspaceID   string
	WorkspaceName string
	AgentCount    int
}

// SquadPaneSpec describes one queued agent/shell pane inside ModalLauncher's multi-agent Squad tab builder.
type SquadPaneSpec struct {
	Item  LauncherItem
	Model string
}

// LauncherMode identifies the active sub-mode inside ModalLauncher.
type LauncherMode int

const (
	LauncherFilter LauncherMode = iota // filter agents/templates, queue Squad panes
	LauncherTask                       // type an optional task prompt (^k / Tab)
	LauncherModel                      // pick or type a per-agent --model value (^l)
)

// ReportAgentOption describes a locally installed coding agent offered in the
// ModalReport troubleshooting agent picker.
type ReportAgentOption struct {
	Key  string
	Name string
	Bin  string
}

// ReportModalState stores UI state for the in-TUI sanitized bug/crash report modal (ModalReport).
type ReportModalState struct {
	Title            string
	TitleCursor      int
	EditingTitle     bool
	Markdown         string
	Lines            []string
	Versions         string
	Env              string
	HasCrash         bool
	CrashTime        string
	ErrorCount       int
	GHAvailable      bool
	GHStatus         string
	GHChecking       bool
	Submitting       bool
	ConfirmAction    string // "", "submit_gh", or "dismiss_crash"
	PickingAgent     bool
	Agents           []ReportAgentOption
	AgentSelected    int
	CreatedURL       string
	Error            string
	BundleTrunc      bool
	ScrollAnchorLine int // 1-based raw index into Lines to scroll to on first render (0 = none)
}

// QueuedInboxItem is the render-ready projection of one queued peer/CLI message for ModalInbox.
type QueuedInboxItem struct {
	ID               string
	Target           string // terminal address (e.g. "t85")
	TargetLabel      string // friendly pane/agent display label
	Sender           string // raw sender terminal/caller
	SenderLabel      string // friendly sender label
	Text             string
	QueuedAt         time.Time
	Attempts         int
	HoldReason       string
	NeedsManualAdmit bool
	SlashEscalated   bool
	InFlight         bool
}

// InboxModalState stores UI state for the queued messages modal (ModalInbox).
type InboxModalState struct {
	FilterTarget  string // optional terminal addr filter ("" = all panes)
	Items         []QueuedInboxItem
	Selected      int
	ListScroll    int
	PreviewScroll int
}

// ModalState stores UI state for the currently open modal overlay.
type ModalState struct {
	Kind                   ModalKind
	Title                  string
	Prompt                 string
	Query                  string
	Cursor                 int
	Scroll                 int
	Selected               int
	InputAction            InputAction
	ConfirmAction          ConfirmAction
	ConfirmMessage         string
	TargetWS               int
	TargetTab              int
	TargetPane             layout.PaneID
	PickerItems            []string
	PromptID               uint64
	TargetAddr             string
	Items                  []NavigatorItem
	LauncherItems          []LauncherItem
	PaletteItems           []PaletteItem
	LauncherMode           LauncherMode
	TaskPrompt             string
	TaskPromptTarget       string              // agent key / name (or "squad") that TaskPrompt was typed for
	ModelInput             string              // Launcher model text buffer while LauncherMode == LauncherModel
	ModelTargetKey         string              // canonical agent key being edited in LauncherModel
	LauncherModels         map[string]string   // per-agent-key chosen model IDs during Launcher session
	SquadPanes             []SquadPaneSpec     // queued panes for multi-agent Squad tab (^a to add)
	LaunchTarget           string              // "", "tab", "split-v", "split-h" (Launcher target chip)
	CaptureKey             bool                // Help/Keybind editor: waiting for keypress
	CaptureDirect          bool                // Help/Keybind editor: record direct combo instead of prefix+KEY
	CaptureField           string              // TOML field being rebound
	CaptureLabel           string              // human label being rebound
	PendingSpec            string              // candidate spec awaiting conflict override confirmation
	ConflictSummary        string              // colliding action label(s)
	KeysDirty              bool                // unsaved keybinding changes exist
	Extra                  string              // secondary field (e.g. machine name or selected launcher key)
	RowActionKind          string              // "agent" or "workspace" (for ModalRowActions)
	RowActionPinned        bool                // current pin state for ModalRowActions
	RowActionSettled       bool                // current settle state for ModalRowActions
	RowActionSnoozed       bool                // current snooze state for ModalRowActions
	RowActionStatus        string              // current agent status for ModalRowActions
	RowActionPendingResume *PendingAgentResume // interrupted-agent resume candidate for ModalRowActions
	HasAnchor              bool                // desktop popover positioning near clicked control (e.g. ▾)
	AnchorX                int
	AnchorY                int

	// New Workspace folder tree & autocomplete state (ModalNewWorkspace)
	DirBrowsePath string
	DirFilter     string
	DirEntries    []DirPickerEntry
	DirShowHidden bool
	DirExists     bool
	DirError      string

	// Git Worktrees modals (ModalWorktrees & ModalNewWorktree)
	Worktrees            []WorktreeModalItem
	WorktreeRepoRoot     string
	WorktreeMainRoot     string
	WorktreeRepoName     string
	WorktreeMachine      string
	WorktreeDataHome     string
	WorktreeLoading      bool
	WorktreeError        string
	WorktreeLayout       string // "sibling" | "dedicated"
	WorktreeLayoutSource string // "", ".ship.toml", "config.toml"
	WorktreeBase         string
	WorktreeBaseDir      string
	WorktreeBaseFromProj bool
	WorktreeRecipe       string
	WorktreeFocusField   int // 0=branch, 1=base, 2=layout
	WorktreeDeleteBranch bool
	WorktreeForce        bool
	WorktreePendingCmd   string
	WorktreePendingPath  string
	WorktreePendingBr    string

	// Core Health / Diagnostics modal (ModalCoreHealth)
	CoreStatus        *hc.ServerStatusResult
	CoreStatusErr     string
	CoreStatusLoading bool

	// Sanitized Issue / Crash Report modal (ModalReport)
	Report *ReportModalState

	// Queued Messages / Pane Inbox modal (ModalInbox)
	Inbox *InboxModalState

	// Agent Board View modal (ModalBoard)
	BoardCol          int
	BoardSearchActive bool
	BoardSel          [4]int
	BoardSelAddr      [4]string
	BoardScroll       [4]int
	BoardShowShelved  bool
	BoardShowAll      bool
}

// DrawerState holds the state of the toggleable Files & Changes panel.
type DrawerState struct {
	Open       bool
	PanelMode  string  // "split" (Files + Changes mirrored like Spaces + Herd) or "tabbed"
	Tab        int     // 0 = Files, 1 = Changes (active section in split mode, active tab in tabbed mode)
	Focus      int     // 0 = List, 1 = Detail, 2 = Filter
	Width      int     // desktop horizontal dock width in columns
	Height     int     // desktop vertical dock height in rows
	SplitRatio float64 // Files vs Changes split ratio in split mode (0.15..0.85)
	ShowDetail bool    // drill-in file preview / unified diff detail view

	RootDir           string
	Machine           string
	LastTargetRoot    string
	LastTargetMachine string
	Loading           bool
	Error             string
	Generation        uint64
	PreviewGen        uint64
	DiffGen           uint64
	DetailCache       any // event-loop-owned *ui.DrawerDetailCache (not serialized)

	// Files tab state
	Filter           string
	IncludeHidden    bool
	FilesTruncated   bool
	FilePaths        []string
	FileTree         *workspace.FileNode
	ExpandedDirs     map[string]bool
	TreeEntries      []workspace.TreeEntry
	FileSelected     int
	FileScroll       int
	PreviewPath      string
	Preview          *workspace.FilePreview
	PreviewScroll    int
	PreviewCursor    int  // 1-based line number (0 = none)
	PreviewWrap      bool // soft-wrap long lines in file preview
	PreviewWrapSet   bool // true after explicit user toggle; defaults to true on mobile, false on desktop
	PreviewColScroll int  // horizontal scroll column offset when soft-wrap is off

	// Changes tab state
	Repo           workspace.GitRepoInfo
	ChangeSelected int
	ChangeScroll   int
	ShowStaged     bool
	DiffPath       string
	DiffStaged     bool
	Diff           *workspace.FileDiff
	DiffScroll     int
	DiffColScroll  int // horizontal scroll column offset when soft-wrap is off
	DiffCursor     int // 0-based index into Diff.Lines (-1 = none)

	// Git History sub-mode state (inside Changes view)
	HistoryMode         bool
	HistoryFilter       string
	HistoryCommits      []workspace.CommitSummary
	HistoryHasMore      bool
	HistoryLoading      bool
	HistoryGen          uint64
	HistoryEpoch        uint64 // bumped only on full history reset (not per-page/refresh), guarding commit-file loads
	HistorySelected     int
	HistoryScroll       int
	HistoryExpanded     map[string]bool
	HistoryCommitFiles  map[string][]workspace.ChangedFile
	HistoryFilesLoading map[string]bool
	HistoryHeadOID      string
	DiffLoading         bool
	DiffCommitOID       string // non-empty when Diff shows a committed diff from History
	DiffCommitSubject   string // commit subject shown in detail header when DiffCommitOID != ""
	DiffFileStatus      string // commit file status ("A"/"M"/"D"/"R"/...) when DiffCommitOID != ""
}

// HistoryRows returns the flattened render-ready Git History rows for the current filter and expand state.
func (d DrawerState) HistoryRows() []workspace.HistoryRow {
	return workspace.BuildHistoryRows(
		d.HistoryCommits,
		d.HistoryFilter,
		d.HistoryExpanded,
		d.HistoryCommitFiles,
		d.HistoryFilesLoading,
		d.HistoryHasMore,
	)
}

// EffectivePreviewWrap reports whether file previews soft-wrap for the current viewport.
// Defaults to true on mobile and false on desktop until explicitly toggled by the user.
func (d DrawerState) EffectivePreviewWrap(mobile bool) bool {
	if d.PreviewWrapSet {
		return d.PreviewWrap
	}
	return mobile
}

// UpdateNotice holds the latest GitHub Releases check outcome and install-method-specific upgrade command.
type UpdateNotice struct {
	CurrentVersion   string
	LatestVersion    string
	LatestTag        string
	ReleaseURL       string
	InstallMethod    string
	InstallMethodKey string
	ExecPath         string
	UpdateCommand    string
	CanRunInTab      bool
	HasUpdate        bool
	Dismissed        bool
	Skipped          bool
	Error            string
}

// AppState is the pure, UI-independent state of ship-herdr.
type AppState struct {
	Workspaces         []*Workspace
	ActiveWorkspace    int
	SelectedWorkspace  int
	SelectedSpaceTab   int // -1 = workspace row selected; >= 0 = nested tab index under SelectedWorkspace
	ExpandedWorkspaces map[string]bool
	LastFocused        *PaneLocation
	LastTerminalPane   *PaneLocation
	WidgetBoard        *BoardWidgetState

	Terminals    map[string]*hc.Terminal
	QueuedCounts map[string]int // terminal address -> queued ship-send message count (event-loop owned)
	WorkspaceGit map[string]workspace.GitSummary
	Machines     []hc.MachineView
	Templates    []hc.TemplateInfo

	LayoutMode             string // "auto", "desktop", "mobile"
	PanelOrientation       string // "auto", "horizontal", "vertical"
	PanelSwapped           bool   // swap Spaces/Herd <-> Files/Changes (Left<->Right or Top<->Bottom)
	MobileInboxOpen        bool   // full-screen Inbox / Spaces & Herd drawer in mobile mode
	MobileSidebarPanelMode string // transient mobile-only override ("", "tabbed", "split"); "" defaults to "tabbed"
	MobileDrawerPanelMode  string // transient mobile-only override ("", "tabbed", "split"); "" defaults to "tabbed"
	Drawer                 DrawerState
	SidebarVisible         bool
	SidebarPanelMode       string // "split" or "tabbed"
	SidebarActiveTab       int    // 0 = SPACES, 1 = HERD (used in tabbed mode)
	SidebarWidth           int
	SidebarHeight          int // vertical dock height in rows
	SidebarSplitRatio      float64
	SidebarGroupBy         string // "type", "agent", "machine", "none"
	SidebarSortBy          string // "attention", "updated", "name"
	SidebarSortDir         string // "desc", "asc"
	SidebarAttentionOnly   bool
	SidebarCollapsedGroups map[string]bool
	SidebarShelfExpanded   bool
	SpacesGroupWorktrees   bool
	SidebarWSScroll        int
	SidebarAgentScroll     int
	NavigateSection        int    // 0 = workspaces, 1 = agents/terminals
	SelectedSpaceHeaderKey string // non-empty when a SPACES machine header row is selected
	SelectedAgentRow       int
	SelectedAgentKey       string // stable anchor ("entry:<addr>" or "group:<key>") so HERD selection never bounces on reorder
	LastActivityMs         map[string]uint64
	TabBarVisible          bool
	StatusBarVisible       bool
	ZenMode                bool          // hides Spaces & Code panels + zooms splits for distraction-free focus
	ZenPrevSidebar         bool          // saved SidebarVisible before entering ZenMode
	ZenPrevDrawer          bool          // saved Drawer.Open before entering ZenMode
	ZenPrevZoomed          bool          // saved Tab.Zoomed before entering ZenMode
	ZenZoomedTabID         string        // Tab.ID whose Zoomed state was toggled by ZenMode
	FocusedDockPane        layout.PaneID // 0 = active tab pane focused; Dock*PaneID = outer pinned dock widget focused
	ZoomedPaneID           layout.PaneID // 0 = unzoomed; outer Dock*PaneID zoomed full-screen (tab zoom lives on Tab.Zoomed)

	Mode     InputMode
	CopyMode *CopyModeState
	Modal    *ModalState

	Toast            *Toast
	Notifications    []Notification
	ConfigDiagnostic string

	CoreInfo         hc.CoreInfo
	CoreVersion      string
	ShipVersion      string
	Update           *UpdateNotice
	UpdateChecking   bool
	CoreConnected    bool
	Reconnecting     bool
	ReconnectAttempt int
	ReconnectError   string
	EventSeq         uint64
	DocVersion       uint64
	StateDirty       bool

	statusSeq uint64
	idCounter uint64
	notifSeq  uint64
}

// NewAppState creates an initialized empty AppState with sensible defaults.
func NewAppState() *AppState {
	return &AppState{
		SelectedSpaceTab:   -1,
		ExpandedWorkspaces: make(map[string]bool),
		WidgetBoard:        &BoardWidgetState{},
		Terminals:          make(map[string]*hc.Terminal),
		WorkspaceGit:       make(map[string]workspace.GitSummary),
		LayoutMode:         "auto",
		PanelOrientation:   "auto",
		Drawer: DrawerState{
			PanelMode:    "tabbed",
			Width:        44,
			Height:       14,
			SplitRatio:   0.55,
			ExpandedDirs: make(map[string]bool),
			DiffCursor:   -1,
		},
		SidebarVisible:         true,
		SidebarPanelMode:       "tabbed",
		SidebarWidth:           30,
		SidebarHeight:          10,
		SidebarSplitRatio:      0.45,
		SidebarGroupBy:         "type",
		SidebarSortBy:          "attention",
		SidebarSortDir:         "desc",
		SidebarCollapsedGroups: make(map[string]bool),
		SpacesGroupWorktrees:   true,
		LastActivityMs:         make(map[string]uint64),
		TabBarVisible:          true,
		StatusBarVisible:       true,
		Mode:                   ModeNormal,
	}
}

func (s *AppState) NextStatusSeq() uint64 {
	s.statusSeq++
	return s.statusSeq
}

func (s *AppState) nextID(prefix string) string {
	s.idCounter++
	return prefix + "-" + itoa(s.idCounter)
}

// seedIDCounter advances s.idCounter past any numeric suffix in restored IDs like "ws-17" or "tab-6"
// so newly created workspaces and tabs after a TUI restart never collide with restored IDs.
func (s *AppState) seedIDCounter(id string) {
	dash := strings.LastIndexByte(id, '-')
	if dash < 0 || dash+1 >= len(id) {
		return
	}
	var n uint64
	for i := dash + 1; i < len(id); i++ {
		c := id[i]
		if c < '0' || c > '9' {
			return
		}
		n = n*10 + uint64(c-'0')
	}
	if n > s.idCounter {
		s.idCounter = n
	}
}

// NewSharedSpaceID generates a collision-free space ID for `herdr.space` labels.
func (s *AppState) NewSharedSpaceID(machine string) string {
	return s.newSharedID("ship-sp", machine)
}

// NewSharedTabID generates a collision-free tab ID for `herdr.tab` labels.
func (s *AppState) NewSharedTabID(machine string) string {
	return s.newSharedID("ship-tb", machine)
}

// newSharedID generates a collision-free space/tab ID for herdr.space / herdr.tab labels,
// qualified by machine if non-empty.
func (s *AppState) newSharedID(prefix, machine string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		id := prefix + "-" + hex.EncodeToString(b[:])
		return qualifyAddr(id, machine)
	}
	return qualifyAddr(s.nextID(prefix), machine)
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// CurrentWorkspace returns the active workspace, or nil if none exist.
func (s *AppState) CurrentWorkspace() *Workspace {
	if len(s.Workspaces) == 0 {
		return nil
	}
	if s.ActiveWorkspace < 0 || s.ActiveWorkspace >= len(s.Workspaces) {
		s.ActiveWorkspace = 0
	}
	return s.Workspaces[s.ActiveWorkspace]
}

// CurrentTab returns the active tab of the active workspace.
func (s *AppState) CurrentTab() *Tab {
	ws := s.CurrentWorkspace()
	if ws == nil {
		return nil
	}
	return ws.CurrentTab()
}

// FocusedPane returns the currently focused Pane and its Tab/Workspace.
func (s *AppState) FocusedPane() (*Workspace, *Tab, *Pane) {
	ws := s.CurrentWorkspace()
	if ws == nil {
		return nil, nil, nil
	}
	tab := ws.CurrentTab()
	if tab == nil || tab.Layout == nil {
		return ws, nil, nil
	}
	return ws, tab, tab.Panes[tab.Layout.Focus]
}

// TerminalQueuedCount returns the number of queued inbound ship-send messages for addr.
func (s *AppState) TerminalQueuedCount(addr string) int {
	if s == nil || addr == "" || len(s.QueuedCounts) == 0 {
		return 0
	}
	return s.QueuedCounts[addr]
}

// TabQueuedCount returns the total queued inbound messages across all panes in tab.
func (s *AppState) TabQueuedCount(tab *Tab) int {
	if s == nil || tab == nil || len(s.QueuedCounts) == 0 {
		return 0
	}
	total := 0
	var seenBuf [8]string
	seen := seenBuf[:0]
	for _, p := range tab.Panes {
		if p == nil || p.TerminalAddr == "" {
			continue
		}
		dup := false
		for _, prev := range seen {
			if prev == p.TerminalAddr {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		seen = append(seen, p.TerminalAddr)
		total += s.QueuedCounts[p.TerminalAddr]
	}
	return total
}

// WorkspaceQueuedCount returns the total queued inbound messages across all tabs/panes in ws.
func (s *AppState) WorkspaceQueuedCount(ws *Workspace) int {
	if s == nil || ws == nil || len(s.QueuedCounts) == 0 {
		return 0
	}
	total := 0
	var seenBuf [16]string
	seen := seenBuf[:0]
	for _, tab := range ws.Tabs {
		if tab == nil {
			continue
		}
		for _, p := range tab.Panes {
			if p == nil || p.TerminalAddr == "" {
				continue
			}
			dup := false
			for _, prev := range seen {
				if prev == p.TerminalAddr {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			seen = append(seen, p.TerminalAddr)
			total += s.QueuedCounts[p.TerminalAddr]
		}
	}
	return total
}

// TotalQueuedCount returns the total queued inbound messages across all terminals.
func (s *AppState) TotalQueuedCount() int {
	if s == nil || len(s.QueuedCounts) == 0 {
		return 0
	}
	total := 0
	for _, n := range s.QueuedCounts {
		total += n
	}
	return total
}
