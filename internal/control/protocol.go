package control

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrAlreadyServing indicates another live ship instance already owns the session control socket.
var ErrAlreadyServing = errors.New("another ship instance is already serving this control socket")

// Request is a single newline-delimited JSON control request sent from the CLI to a running ship TUI.
type Request struct {
	Op             string         `json:"op"`                        // "ping", "ls", "status", "do", "release"
	Command        string         `json:"command,omitempty"`         // for op == "do"
	Args           map[string]any `json:"args,omitempty"`            // structured arguments for op == "do"
	CallerTerminal string         `json:"caller_terminal,omitempty"` // $HC_TERMINAL_ID when run inside a pane
}

// Response is written back as a single JSON line by the control server.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  any    `json:"data,omitempty"`
}

// Reply is the decoded client-side response preserving raw JSON data for formatting or unmarshaling.
type Reply struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// PingResult reports basic liveness and whether the caller terminal is mounted in this TUI.
type PingResult struct {
	PID         int    `json:"pid"`
	Version     string `json:"version,omitempty"`
	StartedAt   int64  `json:"started_at,omitempty"`
	Session     string `json:"session,omitempty"`
	HasTerminal bool   `json:"has_terminal"`
}

// LSSnapshot is returned by `ship ls` (both live control socket and headless hc fallback).
type LSSnapshot struct {
	LiveTUI         bool                    `json:"live_tui"`
	CoreVersion     string                  `json:"core_version,omitempty"`
	CoreConnected   bool                    `json:"core_connected"`
	ActiveWorkspace int                     `json:"active_workspace"`
	Workspaces      []WorkspaceView         `json:"workspaces"`
	Unmounted       []UnmountedTerminalView `json:"unmounted,omitempty"`
}

// UnmountedTerminalView represents a live herdr-core terminal not mounted in any ship pane
// (e.g. kept alive via `ship close --keep`).
type UnmountedTerminalView struct {
	Terminal   string `json:"terminal"`
	Name       string `json:"name,omitempty"`
	Program    string `json:"program,omitempty"`
	ProgramKey string `json:"program_key,omitempty"`
	IsAgent    bool   `json:"is_agent,omitempty"`
	Status     string `json:"status,omitempty"`
	StatusMsg  string `json:"status_msg,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	Pinned     bool   `json:"pinned,omitempty"`
}

type WorkspaceView struct {
	Index        int       `json:"index"` // 1-based display index
	ID           string    `json:"id"`
	SpaceID      string    `json:"space_id,omitempty"`
	Name         string    `json:"name"`
	Cwd          string    `json:"cwd,omitempty"`
	Machine      string    `json:"machine,omitempty"`
	Pinned       bool      `json:"pinned,omitempty"`
	GitCommonDir string    `json:"git_common_dir,omitempty"`
	IsWorktree   bool      `json:"is_worktree,omitempty"`
	Active       bool      `json:"active"`
	ActiveTab    int       `json:"active_tab"` // 1-based active tab index
	Tabs         []TabView `json:"tabs"`
}

type TabView struct {
	Index      int        `json:"index"` // 1-based display index
	ID         string     `json:"id"`
	TabID      string     `json:"tab_id,omitempty"`
	Name       string     `json:"name"`
	CustomName bool       `json:"custom_name,omitempty"`
	Active     bool       `json:"active"`
	Zoomed     bool       `json:"zoomed,omitempty"`
	Panes      []PaneView `json:"panes"`
}

type PaneView struct {
	PaneID         string             `json:"pane_id"`
	Kind           string             `json:"kind,omitempty"`
	Widget         string             `json:"widget,omitempty"`
	Terminal       string             `json:"terminal"`
	Name           string             `json:"name,omitempty"`
	TermName       string             `json:"term_name,omitempty"`
	Program        string             `json:"program,omitempty"`
	ProgramKey     string             `json:"program_key,omitempty"`
	IsAgent        bool               `json:"is_agent,omitempty"`
	Status         string             `json:"status,omitempty"`
	StatusMsg      string             `json:"status_msg,omitempty"`
	Progress       *uint8             `json:"progress,omitempty"`
	Pinned         bool               `json:"pinned,omitempty"`
	Unseen         bool               `json:"unseen,omitempty"`
	Focused        bool               `json:"focused,omitempty"`
	Cwd            string             `json:"cwd,omitempty"`
	QueuedMessages int                `json:"queued_messages,omitempty"`
	PendingResume  *PendingResumeView `json:"pending_resume,omitempty"`
	SubAgents      []SubAgentView     `json:"sub_agents,omitempty"`
}

// PendingResumeView describes an interrupted agent waiting for Layer 2 resume in a pane.
type PendingResumeView struct {
	AgentKey  string   `json:"agent_key"`
	AgentName string   `json:"agent_name"`
	SessionID string   `json:"session_id,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	ExactID   bool     `json:"exact_id,omitempty"`
	NeedsPick bool     `json:"needs_pick,omitempty"`
}

type SubAgentView struct {
	Terminal   string `json:"terminal"`
	Parent     string `json:"parent"`
	Name       string `json:"name,omitempty"`
	Program    string `json:"program,omitempty"`
	ProgramKey string `json:"program_key,omitempty"`
	Status     string `json:"status,omitempty"`
	StatusMsg  string `json:"status_msg,omitempty"`
	Pinned     bool   `json:"pinned,omitempty"`
	Mounted    bool   `json:"mounted,omitempty"`
}

// StatusSnapshot is returned by `ship status`.
type StatusSnapshot struct {
	PID                  int    `json:"pid"`
	Version              string `json:"version,omitempty"`
	StartedAt            int64  `json:"started_at,omitempty"`
	ControlSocket        string `json:"control_socket,omitempty"`
	CoreVersion          string `json:"core_version,omitempty"`
	CoreConnected        bool   `json:"core_connected"`
	Reconnecting         bool   `json:"reconnecting,omitempty"`
	Mode                 string `json:"mode"`
	Modal                string `json:"modal,omitempty"`
	LayoutMode           string `json:"layout_mode,omitempty"`
	PanelOrientation     string `json:"panel_orientation,omitempty"`
	PanelVertical        bool   `json:"panel_vertical,omitempty"`
	PanelSwapped         bool   `json:"panel_swapped,omitempty"`
	PanelZoom            string `json:"panel_zoom,omitempty"`
	MobileActive         bool   `json:"mobile_active,omitempty"`
	MobileInboxOpen      bool   `json:"mobile_inbox_open,omitempty"`
	DrawerOpen           bool   `json:"drawer_open"`
	DrawerTab            string `json:"drawer_tab,omitempty"`
	DrawerPanelMode      string `json:"drawer_panel_mode,omitempty"`
	SidebarVisible       bool   `json:"sidebar_visible"`
	SidebarPanelMode     string `json:"sidebar_panel_mode,omitempty"`
	SidebarWidth         int    `json:"sidebar_width"`
	WindowFocused        bool   `json:"window_focused"`
	WorkspaceCount       int    `json:"workspace_count"`
	ActiveWorkspace      string `json:"active_workspace,omitempty"`
	ActiveWorkspaceID    string `json:"active_workspace_id,omitempty"`
	ActiveWorkspaceIndex int    `json:"active_workspace_index,omitempty"`
	ActiveTab            string `json:"active_tab,omitempty"`
	ActiveTabIndex       int    `json:"active_tab_index,omitempty"`
	Zoomed               bool   `json:"zoomed"`
	Broadcast            bool   `json:"broadcast"`
	FocusedPane          string `json:"focused_pane,omitempty"`
	FocusedTerminal      string `json:"focused_terminal,omitempty"`
	FocusedProgram       string `json:"focused_program,omitempty"`
	FocusedStatus        string `json:"focused_status,omitempty"`
	Notifications        int    `json:"notifications"`
	UnreadAlerts         int    `json:"unread_alerts,omitempty"`
	QueuedMessages       int    `json:"queued_messages,omitempty"`
}

// CommandArg documents one argument accepted by a `ship do` command.
type CommandArg struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description"`
}

// CommandSpec documents a `ship do` command (returned offline by `ship commands`).
type CommandSpec struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Args        []CommandArg `json:"args,omitempty"`
}

// BuiltinCommands returns the full catalog of `ship do` commands.
func BuiltinCommands() []CommandSpec {
	return []CommandSpec{
		{
			Name:        "space.new",
			Description: "Create a new workspace (space) with an initial tab and terminal",
			Args: []CommandArg{
				{Name: "name", Type: "string", Description: "Workspace display name (default: folder basename)"},
				{Name: "folder", Type: "string", Description: "Working directory (default: current or caller cwd)"},
				{Name: "machine", Type: "string", Description: "Remote hc machine name (empty for local)"},
				{Name: "tab", Type: "string", Description: "Explicit name for the first tab"},
				{Name: "argv", Type: "string[]", Description: "Command/agent argv to run instead of default shell"},
				{Name: "model", Type: "string", Description: "Optional model ID passed via --model to launched agent"},
				{Name: "task", Type: "string", Description: "Optional initial prompt passed to launched agent/template"},
				{Name: "wrap_agent", Type: "bool", Description: "Wrap argv in an interactive shell so exit drops to a shell"},
				{Name: "focus", Type: "bool", Description: "Focus the new workspace immediately (default: true)"},
			},
		},
		{
			Name:        "space.select",
			Description: "Switch the active workspace by 1-based index, name, or ID",
			Args: []CommandArg{
				{Name: "index", Type: "int", Description: "1-based workspace position"},
				{Name: "name", Type: "string", Description: "Workspace name"},
				{Name: "id", Type: "string", Description: "Workspace ID or herdr.space ID"},
			},
		},
		{
			Name:        "space.rename",
			Description: "Rename a workspace and update herdr-core `where` labels",
			Args: []CommandArg{
				{Name: "name", Type: "string", Required: true, Description: "New workspace name"},
				{Name: "id", Type: "string", Description: "Target workspace ID, name, or 1-based index (default: caller/active)"},
			},
		},
		{
			Name:        "space.pin",
			Description: "Pin or unpin a workspace in the SPACES PINNED focus group",
			Args: []CommandArg{
				{Name: "id", Type: "string", Description: "Target workspace ID, name, or 1-based index (default: caller/active)"},
				{Name: "pinned", Type: "bool", Description: "True to pin, false to unpin (default: true)"},
			},
		},
		{
			Name:        "space.close",
			Description: "Close a workspace (kills its terminals unless keep=true)",
			Args: []CommandArg{
				{Name: "id", Type: "string", Description: "Target workspace ID, name, or 1-based index (default: caller/active)"},
				{Name: "keep", Type: "bool", Description: "Leave underlying terminals running in herdr-core (default: false)"},
			},
		},
		{
			Name:        "tab.new",
			Description: "Open a new tab in the caller, targeted, or active workspace",
			Args: []CommandArg{
				{Name: "space", Type: "string", Description: "Target workspace name, ID, or 1-based index"},
				{Name: "name", Type: "string", Description: "Explicit tab name (empty = auto-inherit from agent/title)"},
				{Name: "folder", Type: "string", Description: "Working directory override"},
				{Name: "widget", Type: "string", Description: "Native widget pane kind (spaces|herd|files|changes|board); mutually exclusive with argv/model/task/wrap_agent"},
				{Name: "argv", Type: "string[]", Description: "Command/agent argv to run instead of default shell"},
				{Name: "model", Type: "string", Description: "Optional model ID passed via --model to launched agent"},
				{Name: "task", Type: "string", Description: "Optional initial prompt passed to launched agent/template"},
				{Name: "wrap_agent", Type: "bool", Description: "Wrap argv in an interactive shell so exit drops to a shell"},
				{Name: "focus", Type: "bool", Description: "Focus the new tab immediately (default: true)"},
			},
		},
		{
			Name:        "tab.select",
			Description: "Switch the active tab by 1-based index, name, or ID",
			Args: []CommandArg{
				{Name: "space", Type: "string", Description: "Target workspace (default: active)"},
				{Name: "index", Type: "int", Description: "1-based tab position"},
				{Name: "name", Type: "string", Description: "Tab name"},
				{Name: "id", Type: "string", Description: "Tab ID or herdr.tab ID"},
			},
		},
		{
			Name:        "tab.rename",
			Description: "Set or clear a tab's explicit name (empty restores auto-inheritance)",
			Args: []CommandArg{
				{Name: "name", Type: "string", Required: true, Description: "New tab name (empty string restores auto-inherit)"},
				{Name: "id", Type: "string", Description: "Target tab ID, name, or 1-based index (default: caller/active)"},
				{Name: "space", Type: "string", Description: "Target workspace (default: caller/active)"},
			},
		},
		{
			Name:        "tab.close",
			Description: "Close a tab (kills its terminals unless keep=true)",
			Args: []CommandArg{
				{Name: "id", Type: "string", Description: "Target tab ID, name, or 1-based index (default: caller/active)"},
				{Name: "space", Type: "string", Description: "Target workspace (default: caller/active)"},
				{Name: "keep", Type: "bool", Description: "Leave underlying terminals running in herdr-core"},
			},
		},
		{Name: "tab.next", Description: "Switch to the next tab in the active workspace"},
		{Name: "tab.prev", Description: "Switch to the previous tab in the active workspace"},
		{
			Name:        "tab.move",
			Description: "Move the active tab left (by < 0) or right (by > 0)",
			Args:        []CommandArg{{Name: "by", Type: "int", Required: true, Description: "Delta (-1 left, +1 right)"}},
		},
		{
			Name:        "tab.broadcast",
			Description: "Toggle or set per-tab Broadcast / Sync Panes input across all visible splits",
			Args:        []CommandArg{{Name: "mode", Type: "string", Description: "toggle (default), on, or off"}},
		},
		{
			Name:        "pane.split",
			Description: "Split the caller, targeted, or focused pane vertically (right), horizontally (down), or as a stack mini-tab",
			Args: []CommandArg{
				{Name: "direction", Type: "string", Required: true, Description: "vertical/right, horizontal/down, or stack"},
				{Name: "stack", Type: "bool", Description: "Add the new pane to the target pane's Stack tile as a mini-tab instead of splitting"},
				{Name: "pane", Type: "string", Description: "Target pane ID (e.g. p3) or terminal address"},
				{Name: "terminal", Type: "string", Description: "Target terminal address or name"},
				{Name: "folder", Type: "string", Description: "Working directory override"},
				{Name: "widget", Type: "string", Description: "Native widget pane kind (spaces|herd|files|changes|board); mutually exclusive with argv/model/task/wrap_agent"},
				{Name: "argv", Type: "string[]", Description: "Command/agent argv to run"},
				{Name: "model", Type: "string", Description: "Optional model ID passed via --model to launched agent"},
				{Name: "task", Type: "string", Description: "Optional initial prompt passed to launched agent/template"},
				{Name: "wrap_agent", Type: "bool", Description: "Wrap argv in an interactive shell so exit drops to a shell"},
				{Name: "focus", Type: "bool", Description: "Focus the newly created split pane (default: true)"},
			},
		},
		{
			Name:        "pane.focus",
			Description: "Focus a pane by pane ID, terminal address, or terminal name (mounts sub-agents if needed)",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Pane ID (e.g. p3)"},
				{Name: "terminal", Type: "string", Description: "Terminal address or name (e.g. t7, review)"},
				{Name: "target", Type: "string", Description: "Flexible target (terminal, name, p<id>, ws:<x>, tab:<x>, next, prev, alert)"},
			},
		},
		{
			Name:        "pane.rename",
			Description: "Set or clear a pane's custom title",
			Args: []CommandArg{
				{Name: "name", Type: "string", Required: true, Description: "New pane title (empty clears)"},
				{Name: "pane", Type: "string", Description: "Target pane ID (default: caller/focused)"},
				{Name: "terminal", Type: "string", Description: "Target terminal address or name"},
			},
		},
		{
			Name:        "pane.close",
			Description: "Close a pane (kills its terminal unless keep=true)",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Target pane ID (default: caller/focused)"},
				{Name: "terminal", Type: "string", Description: "Target terminal address or name"},
				{Name: "keep", Type: "bool", Description: "Leave underlying terminal running in herdr-core"},
			},
		},
		{
			Name:        "pane.zoom",
			Description: "Toggle or explicitly set zoom for the active pane, SPACES/HERD sidebar, or FILES/CHANGES drawer",
			Args: []CommandArg{
				{Name: "mode", Type: "string", Description: "toggle (default), on, or off"},
				{Name: "target", Type: "string", Description: "pane (default), sidebar (spaces/herd), or drawer (files/changes)"},
			},
		},
		{
			Name:        "pane.go",
			Description: "Move pane focus left, right, up, or down",
			Args:        []CommandArg{{Name: "direction", Type: "string", Required: true, Description: "left, right, up, or down"}},
		},
		{
			Name:        "pane.swap",
			Description: "Swap the focused pane with its neighbor left, right, up, or down",
			Args:        []CommandArg{{Name: "direction", Type: "string", Required: true, Description: "left, right, up, or down"}},
		},
		{
			Name:        "pane.break",
			Description: "Break a split pane out into its own new tab in the same workspace",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Target pane ID (default: caller/focused)"},
				{Name: "terminal", Type: "string", Description: "Target terminal address or name"},
				{Name: "focus", Type: "bool", Description: "Focus the new tab (default: true if source pane is focused, else false)"},
			},
		},
		{
			Name:        "pane.move",
			Description: "Move a pane to another tab (as a split) or another workspace (as a new tab)",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Source pane ID (default: caller/focused)"},
				{Name: "terminal", Type: "string", Description: "Source terminal address or name"},
				{Name: "to", Type: "string", Description: "Destination target: tab name/index, ws:<name>, or workspace name"},
				{Name: "space", Type: "string", Description: "Destination workspace name, ID, or 1-based index"},
				{Name: "tab", Type: "string", Description: "Destination tab name, ID, or 1-based index"},
				{Name: "direction", Type: "string", Description: "Split direction when moving into a tab: vertical (default) or horizontal"},
				{Name: "new_tab", Type: "bool", Description: "Place pane into a new tab in the destination workspace"},
				{Name: "focus", Type: "bool", Description: "Focus the moved pane (default: true if source pane is focused, else false)"},
			},
		},
		{
			Name:        "pane.join",
			Description: "Pull another pane from any tab or workspace into the active tab as a split",
			Args: []CommandArg{
				{Name: "source", Type: "string", Required: true, Description: "Source pane ID (p<id>), terminal address, or terminal name"},
				{Name: "direction", Type: "string", Description: "Split direction: vertical (default) or horizontal"},
			},
		},
		{
			Name:        "pane.stack",
			Description: "Stack an existing pane onto a target pane's tile as a mini-tab",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Pane ID or terminal to move into the stack (default: focused pane)"},
				{Name: "target", Type: "string", Description: "Destination pane ID or terminal to stack onto (default: nearest neighbor)"},
				{Name: "focus", Type: "bool", Description: "Focus the stacked pane (default: true if source pane is focused, else false)"},
			},
		},
		{
			Name:        "pane.unstack",
			Description: "Pull a stacked pane out of its Stack tile into a sibling split",
			Args: []CommandArg{
				{Name: "pane", Type: "string", Description: "Pane ID or terminal to unstack (default: focused pane)"},
				{Name: "direction", Type: "string", Description: "Split direction: vertical (default) or horizontal"},
				{Name: "focus", Type: "bool", Description: "Focus the unstacked pane (default: true if source pane is focused, else false)"},
			},
		},
		{
			Name:        "pane.layout",
			Description: "Apply or cycle a BSP pane layout preset in the active tab",
			Args: []CommandArg{
				{Name: "preset", Type: "string", Description: "equalize, even-horizontal, even-vertical, main-left, main-top, tiled, rotate-splits, or cycle (default)"},
			},
		},
		{
			Name:        "agent.focus",
			Description: "Focus an agent by terminal address or name (splitting unmounted sub-agents beside their parent)",
			Args:        []CommandArg{{Name: "terminal", Type: "string", Required: true, Description: "Terminal address or name"}},
		},
		{Name: "agent.next", Description: "Focus the next agent in sidebar order"},
		{Name: "agent.prev", Description: "Focus the previous agent in sidebar order"},
		{Name: "agent.alert", Description: "Jump to the latest pending agent notification"},
		{
			Name:        "agent.pin",
			Description: "Pin or unpin an agent via shared `herdr.pinned` label",
			Args: []CommandArg{
				{Name: "terminal", Type: "string", Description: "Terminal address or name (default: caller/focused)"},
				{Name: "pinned", Type: "bool", Required: true, Description: "true to pin, false to unpin"},
			},
		},
		{
			Name:        "agent.unread",
			Description: "Mark an agent unread, read, or toggle its unread state (`herdr.seen`)",
			Args: []CommandArg{
				{Name: "terminal", Type: "string", Description: "Terminal address or name (default: caller/focused)"},
				{Name: "mode", Type: "string", Description: "unread (default), read, or toggle"},
				{Name: "unread", Type: "bool", Description: "true to mark unread, false to mark read"},
			},
		},
		{
			Name:        "agent.rename",
			Description: "Set or clear an agent's display name (persisted via `ship.name` label in herdr-core)",
			Args: []CommandArg{
				{Name: "name", Type: "string", Required: true, Description: "New agent name (empty string clears and restores auto-name)"},
				{Name: "terminal", Type: "string", Description: "Terminal address or name (default: caller/focused)"},
			},
		},
		{
			Name:        "agent.resume",
			Description: "Resume interrupted coding agent(s) after a restart (Layer 2 fallback when not already resumed via OSC 7577)",
			Args: []CommandArg{
				{Name: "terminal", Type: "string", Description: "Optional terminal address to resume (omit to resume all safely resumable interrupted panes)"},
			},
		},
		{
			Name:        "agent.resume_clear",
			Description: "Clear saved agent resume metadata (LastAgent, PendingResume, and hc ship.resume_* labels)",
			Args: []CommandArg{
				{Name: "terminal", Type: "string", Description: "Terminal address to clear (required unless all is true)"},
				{Name: "all", Type: "bool", Description: "Clear resume metadata across all panes (required when terminal is omitted)"},
			},
		},
		{
			Name:        "agent.send",
			Description: "Send a message to a terminal through ship's managed FIFO queue and focused-pane human shield",
			Args: []CommandArg{
				{Name: "terminal", Type: "string", Required: true, Description: "Target terminal address or name (e.g. t85, ship-captain)"},
				{Name: "text", Type: "string", Required: true, Description: "Message text to paste and submit"},
				{Name: "caller", Type: "string", Description: "Sender terminal address (default: $HC_TERMINAL_ID)"},
				{Name: "force", Type: "bool", Description: "Bypass blocked/working guard and human shield"},
				{Name: "immediate", Type: "bool", Description: "Bypass focused-pane human shield while still respecting blocked/working status"},
			},
		},
		{
			Name:        "agent.inbox",
			Description: "Inspect, deliver, discard, or clear queued peer messages in ship's per-terminal send inbox",
			Args: []CommandArg{
				{Name: "action", Type: "string", Description: "list (default), deliver, deliver_all, discard, or clear"},
				{Name: "terminal", Type: "string", Description: "Target terminal address or name"},
				{Name: "id", Type: "string", Description: "Queued message ID (e.g. q1) for deliver or discard"},
				{Name: "all", Type: "bool", Description: "Clear queues across all terminals when action=clear"},
			},
		},
		{
			Name:        "ui.sidebar",
			Description: "Show, hide, toggle, or configure sidebar (or mobile Inbox) grouping, sorting, and filtering",
			Args: []CommandArg{
				{Name: "mode", Type: "string", Description: "toggle (default when no view args), show/on, or hide/off"},
				{Name: "group", Type: "string", Description: "Sidebar grouping: type (Agents/Terminals), agent (by agent type), or none"},
				{Name: "sort", Type: "string", Description: "Sidebar sort mode: attention, updated, or name"},
				{Name: "dir", Type: "string", Description: "Sort direction: desc or asc"},
				{Name: "attention_only", Type: "bool", Description: "Show only pinned, unseen, working, blocked, error, done, or lost entries"},
			},
		},
		{
			Name:        "ui.layout",
			Description: "Get or set the responsive layout mode (auto, desktop, or mobile)",
			Args: []CommandArg{
				{Name: "mode", Type: "string", Description: "auto (default), desktop, or mobile (omit to cycle)"},
			},
		},
		{
			Name:        "ui.drawer",
			Description: "Open, close, toggle, or refresh the Files & Changes panel (including Git History)",
			Args: []CommandArg{
				{Name: "mode", Type: "string", Description: "toggle (default), show/open/on, or hide/close/off"},
				{Name: "tab", Type: "string", Description: "Section/tab: files, changes, or history"},
				{Name: "history", Type: "bool", Description: "Show Git History sub-mode inside Changes"},
				{Name: "panel_mode", Type: "string", Description: "Panel layout: split or tabbed"},
				{Name: "refresh", Type: "bool", Description: "Force reload files, git status, or commit history"},
				{Name: "width", Type: "int", Description: "Desktop horizontal dock width in columns (28..120)"},
			},
		},
		{
			Name:        "ui.panels",
			Description: "Rotate panel orientation (auto/horizontal/vertical), swap panel sides, or toggle split/tabbed modes",
			Args: []CommandArg{
				{Name: "orientation", Type: "string", Description: "auto, horizontal, vertical, or cycle"},
				{Name: "swap", Type: "string", Description: "true, false, or toggle (swap Left<->Right or Top<->Bottom)"},
				{Name: "sidebar_mode", Type: "string", Description: "SPACES/HERD panel mode: split, tabbed, or toggle"},
				{Name: "drawer_mode", Type: "string", Description: "FILES/CHANGES panel mode: split, tabbed, or toggle"},
			},
		},
		{
			Name:        "ui.recipe",
			Description: "List, run, or save workspace layout recipes",
			Args: []CommandArg{
				{Name: "action", Type: "string", Description: "list (default), run, or save"},
				{Name: "name", Type: "string", Description: "Recipe name (required for run and save)"},
				{Name: "desc", Type: "string", Description: "Optional recipe description (for save)"},
				{Name: "cwd", Type: "string", Description: "Working directory override (for run)"},
				{Name: "machine", Type: "string", Description: "Remote machine override (for run)"},
				{Name: "task", Type: "string", Description: "Task prompt substituted into {{task}} placeholders or first agent pane (for run)"},
				{Name: "here", Type: "bool", Description: "Add recipe tabs to current workspace instead of creating a new one (for run)"},
			},
		},
		{
			Name:        "ui.toast",
			Description: "Display a floating toast notification in the running ship TUI",
			Args: []CommandArg{
				{Name: "message", Type: "string", Required: true, Description: "Toast message text"},
				{Name: "error", Type: "bool", Description: "Render with error highlight (default: false)"},
				{Name: "ms", Type: "int", Description: "Duration in milliseconds (default: config toast_duration_ms)"},
			},
		},
		{
			Name:        "ui.notifications",
			Description: "Inspect or clear unread notifications, or open the Agent Board view",
			Args: []CommandArg{
				{Name: "action", Type: "string", Description: "list (default), open (opens Agent Board), or clear"},
				{Name: "filter", Type: "string", Description: "all (default), unread, or blocked (when action=list)"},
			},
		},
		{
			Name:        "worktree.list",
			Description: "List git worktrees for a repository alongside linked ship workspaces",
			Args: []CommandArg{
				{Name: "folder", Type: "string", Description: "Repository path (defaults to caller/active workspace)"},
				{Name: "machine", Type: "string", Description: "Remote machine name (defaults to caller/active workspace)"},
				{Name: "status", Type: "bool", Description: "Include per-worktree dirty/ahead/behind status (default: true)"},
			},
		},
		{
			Name:        "worktree.new",
			Description: "Create a git worktree and open a ship workspace pointed at it",
			Args: []CommandArg{
				{Name: "branch", Type: "string", Required: true, Description: "Branch name to create or check out"},
				{Name: "base", Type: "string", Description: "Optional base ref for new branch (default: HEAD)"},
				{Name: "folder", Type: "string", Description: "Source repository path (defaults to caller/active workspace)"},
				{Name: "machine", Type: "string", Description: "Remote machine name (defaults to caller/active workspace)"},
				{Name: "layout", Type: "string", Description: "Path layout override: sibling or dedicated"},
				{Name: "path", Type: "string", Description: "Explicit destination directory override"},
				{Name: "name", Type: "string", Description: "Workspace display name (default: '<repo> · <branch>')"},
				{Name: "recipe", Type: "string", Description: "Optional saved [[recipe]] name to launch in the new worktree"},
				{Name: "argv", Type: "string[]", Description: "Optional command argv to launch in the initial pane"},
				{Name: "command", Type: "string", Description: "Optional command string to launch"},
				{Name: "task", Type: "string", Description: "Optional initial prompt passed to a coding agent"},
				{Name: "wrap_agent", Type: "bool", Description: "Wrap known coding agent in an interactive shell (default: true)"},
				{Name: "copy", Type: "string[]", Description: "Extra relative files from main repo to copy into worktree"},
				{Name: "no_setup", Type: "bool", Description: "Skip setup_cmd hook"},
				{Name: "trust_hooks", Type: "bool", Description: "Trust and run .ship.toml setup_cmd for this repository"},
				{Name: "focus", Type: "bool", Description: "Focus the newly created workspace immediately (default: true)"},
			},
		},
		{
			Name:        "worktree.remove",
			Description: "Close linked ship workspace and remove a git worktree",
			Args: []CommandArg{
				{Name: "target", Type: "string", Required: true, Description: "Branch name or worktree path to remove"},
				{Name: "folder", Type: "string", Description: "Repository path (defaults to caller/active workspace)"},
				{Name: "machine", Type: "string", Description: "Remote machine name (defaults to caller/active workspace)"},
				{Name: "force", Type: "bool", Description: "Force removal even with uncommitted changes (default: false)"},
				{Name: "delete_branch", Type: "bool", Description: "Also delete the local git branch (default: config delete_branch_default)"},
				{Name: "keep_terminals", Type: "bool", Description: "Keep terminals alive in hc when closing linked workspace"},
			},
		},
		{
			Name:        "worktree.prune",
			Description: "Prune stale git worktree administrative files and optionally close orphaned workspaces",
			Args: []CommandArg{
				{Name: "folder", Type: "string", Description: "Repository path (defaults to caller/active workspace)"},
				{Name: "machine", Type: "string", Description: "Remote machine name (defaults to caller/active workspace)"},
				{Name: "dry_run", Type: "bool", Description: "Preview stale worktrees without pruning"},
				{Name: "close_orphans", Type: "bool", Description: "Close ship workspaces whose worktree directory no longer exists"},
			},
		},
		{
			Name:        "ui.prompt",
			Description: "Prompt the user for a single line of text input via an interactive TUI modal",
			Args: []CommandArg{
				{Name: "title", Type: "string", Description: "Dialog title (default: Input)"},
				{Name: "prompt", Type: "string", Description: "Prompt message shown above the text field"},
				{Name: "default", Type: "string", Description: "Initial pre-filled input text"},
				{Name: "timeout_ms", Type: "int", Description: "Timeout in milliseconds (default: 300000, max: 900000)"},
			},
		},
		{
			Name:        "ui.pick",
			Description: "Present a filterable list of choices to the user and return the selected item",
			Args: []CommandArg{
				{Name: "title", Type: "string", Description: "Dialog title (default: Select Option)"},
				{Name: "prompt", Type: "string", Description: "Filter placeholder text"},
				{Name: "choices", Type: "string[]", Required: true, Description: "Ordered list of selectable choices"},
				{Name: "timeout_ms", Type: "int", Description: "Timeout in milliseconds (default: 300000, max: 900000)"},
			},
		},
		{
			Name:        "app.report_issue",
			Description: "Open the sanitized in-TUI bug/crash report modal or start local agent troubleshooting",
			Args: []CommandArg{
				{Name: "crash", Type: "bool", Description: "Prioritize pending crash log if present"},
				{Name: "title", Type: "string", Description: "Optional pre-filled issue title"},
				{Name: "troubleshoot", Type: "bool", Description: "Launch local-only troubleshooting agent session (or inline picker)"},
				{Name: "agent", Type: "string", Description: "Optional local agent key (e.g. claude, agy, codex, gemini) when troubleshoot=true"},
			},
		},
	}
}

// SocketPath returns the deterministic Unix control socket path for a ship session.
func SocketPath(session, hcSocket, override string) string {
	if p := strings.TrimSpace(override); p != "" {
		return p
	}
	if env := strings.TrimSpace(os.Getenv("SHIP_CONTROL_SOCKET")); env != "" {
		return env
	}

	dir := ""
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		dir = filepath.Join(xdg, "ship-herdr")
	} else {
		dir = filepath.Join(os.TempDir(), fmt.Sprintf("ship-herdr-%d", os.Getuid()))
	}

	sess := strings.TrimSpace(session)
	if sess == "" {
		sess = strings.TrimSpace(os.Getenv("HC_SESSION"))
	}
	if sess == "" && strings.TrimSpace(hcSocket) != "" {
		sess = "sock-" + shortHash(strings.TrimSpace(hcSocket))
	}
	if sess == "" {
		sess = "default"
	}

	safe := sanitizeToken(sess)
	full := filepath.Join(dir, "control-"+safe+".sock")
	// Unix domain socket paths are capped around 104-108 bytes across macOS/Linux.
	if len(full) > 96 {
		full = filepath.Join(os.TempDir(), fmt.Sprintf("sh-%d", os.Getuid()), fmt.Sprintf("s-%s.sock", shortHash(full)))
	}
	if len(full) > 96 {
		full = filepath.Join("/tmp", fmt.Sprintf("sh-%d", os.Getuid()), fmt.Sprintf("s-%s.sock", shortHash(full)))
	}
	return full
}

func sanitizeToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "default"
	}
	if len(out) > 32 || out != s {
		prefix := out
		if len(prefix) > 20 {
			prefix = prefix[:20]
		}
		return prefix + "-" + shortHash(s)
	}
	return out
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// ParseDoArgs parses `ship do <command> [--key value ... | '{json}']` arguments, matching herdr-app.
func ParseDoArgs(rest []string) (map[string]any, error) {
	if len(rest) == 0 {
		return map[string]any{}, nil
	}
	if len(rest) == 1 && strings.HasPrefix(strings.TrimSpace(rest[0]), "{") {
		var out map[string]any
		if err := json.Unmarshal([]byte(rest[0]), &out); err != nil {
			return nil, fmt.Errorf("args are not valid JSON object: %w", err)
		}
		if out == nil {
			out = map[string]any{}
		}
		return out, nil
	}

	out := make(map[string]any)
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !strings.HasPrefix(tok, "--") || len(tok) <= 2 {
			return nil, fmt.Errorf("expected --<arg>, got %q", tok)
		}
		key := tok[2:]
		var rawVal string
		if eq := strings.IndexByte(key, '='); eq >= 0 {
			rawVal = key[eq+1:]
			key = key[:eq]
		} else {
			if i+1 >= len(rest) {
				return nil, fmt.Errorf("--%s needs a value", key)
			}
			i++
			rawVal = rest[i]
		}
		if key == "" {
			return nil, fmt.Errorf("empty argument name in %q", tok)
		}
		out[key] = parseFlexibleJSONValue(rawVal)
	}
	return out, nil
}

func parseFlexibleJSONValue(raw string) any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		// Only adopt non-string JSON parses (bool, number, array, object, null); keep plain strings literal.
		if _, isStr := v.(string); !isStr {
			return v
		}
	}
	return raw
}

// Handler processes a decoded control Request and returns a Response.
type Handler func(ctx context.Context, req Request) Response

// Server serves newline-delimited JSON control requests over a Unix domain socket.
type Server struct {
	path      string
	ln        net.Listener
	sockInfo  os.FileInfo
	lockFile  *os.File
	handler   Handler
	ctx       context.Context
	cancel    context.CancelFunc
	connsMu   sync.Mutex
	conns     map[net.Conn]struct{}
	closing   bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// Path returns the bound Unix socket path.
func (s *Server) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Listen binds a private Unix socket at path. Ownership is serialized via an
// exclusive flock on a sibling .lock file, and the listener is bound on a
// 0600 temporary path before atomic rename into place. If a live instance is
// already serving path, Listen returns ErrAlreadyServing without disturbing it.
// Stale sockets are replaced cleanly.
func Listen(path string, handler Handler) (*Server, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("empty control socket path")
	}
	if handler == nil {
		return nil, errors.New("nil control handler")
	}
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return nil, fmt.Errorf("create control socket dir: %w", err)
	}

	lockPath := path + ".lock"
	lockFile, acquired, err := tryFlockExclusive(lockPath)
	if err != nil {
		return nil, fmt.Errorf("lock control socket %s: %w", lockPath, err)
	}
	if !acquired {
		return nil, ErrAlreadyServing
	}

	// Preserve compatibility with any already-running instance that did not hold the lock file.
	if conn, err := net.DialTimeout("unix", path, 150*time.Millisecond); err == nil {
		_ = conn.Close()
		unlockFile(lockFile)
		return nil, ErrAlreadyServing
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		unlockFile(lockFile)
		return nil, fmt.Errorf("generate temp socket name: %w", err)
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".s%x", rnd[:]))
	useDirect := len(tmpPath) > 103 && len(path) <= 107
	var ln net.Listener
	if useDirect {
		_ = os.Remove(path)
		ln, err = net.Listen("unix", path)
		if err != nil {
			unlockFile(lockFile)
			return nil, fmt.Errorf("listen %s: %w", path, err)
		}
		if ul, ok := ln.(*net.UnixListener); ok {
			ul.SetUnlinkOnClose(false)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			_ = ln.Close()
			_ = os.Remove(path)
			unlockFile(lockFile)
			return nil, fmt.Errorf("chmod %s: %w", path, err)
		}
	} else {
		_ = os.Remove(tmpPath)
		ln, err = net.Listen("unix", tmpPath)
		if err != nil {
			unlockFile(lockFile)
			return nil, fmt.Errorf("listen %s: %w", path, err)
		}
		if ul, ok := ln.(*net.UnixListener); ok {
			ul.SetUnlinkOnClose(false)
		}
		if err := os.Chmod(tmpPath, 0o600); err != nil {
			_ = ln.Close()
			_ = os.Remove(tmpPath)
			unlockFile(lockFile)
			return nil, fmt.Errorf("chmod %s: %w", tmpPath, err)
		}
		if err := os.Rename(tmpPath, path); err != nil {
			_ = ln.Close()
			_ = os.Remove(tmpPath)
			unlockFile(lockFile)
			return nil, fmt.Errorf("publish control socket %s: %w", path, err)
		}
	}
	sockInfo, _ := os.Lstat(path)

	ctx, cancel := context.WithCancel(context.Background())
	srv := &Server{
		path:     path,
		ln:       ln,
		sockInfo: sockInfo,
		lockFile: lockFile,
		handler:  handler,
		ctx:      ctx,
		cancel:   cancel,
		conns:    make(map[net.Conn]struct{}),
	}
	srv.wg.Add(1)
	go srv.acceptLoop()
	return srv, nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.connsMu.Lock()
		if s.closing {
			s.connsMu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.connsMu.Unlock()
		go func(c net.Conn) {
			defer func() {
				s.connsMu.Lock()
				delete(s.conns, c)
				s.connsMu.Unlock()
				s.wg.Done()
			}()
			s.serveConn(c)
		}(conn)
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(io.LimitReader(conn, 1<<20))
	line, err := r.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	if len(strings.TrimSpace(string(line))) == 0 {
		return
	}

	var resp Response
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		resp = Response{OK: false, Error: "invalid request JSON: " + err.Error()}
	} else {
		handlerTimeout := 8 * time.Second
		isInteractivePrompt := false
		if req.Op == "do" {
			switch {
			case strings.HasPrefix(req.Command, "worktree."):
				handlerTimeout = 90 * time.Second
			case req.Command == "agent.send" || req.Command == "agent.inbox":
				handlerTimeout = 80 * time.Second
			case req.Command == "ui.prompt" || req.Command == "ui.pick":
				isInteractivePrompt = true
				handlerTimeout = 5 * time.Minute
				if raw, ok := req.Args["timeout_ms"]; ok {
					var ms int64
					switch v := raw.(type) {
					case float64:
						ms = int64(v)
					case int:
						ms = int64(v)
					case int64:
						ms = v
					}
					if ms > 0 {
						if ms < 1000 {
							ms = 1000
						}
						if ms > 15*60*1000 {
							ms = 15 * 60 * 1000
						}
						handlerTimeout = time.Duration(ms) * time.Millisecond
					}
				}
			}
		}
		hctx, cancel := context.WithTimeout(s.ctx, handlerTimeout)
		var watchDone chan struct{}
		if isInteractivePrompt {
			_ = conn.SetReadDeadline(time.Time{})
			watchDone = make(chan struct{})
			go func() {
				defer close(watchDone)
				var b [1]byte
				_, _ = conn.Read(b[:])
				cancel()
			}()
		}
		resp = s.handler(hctx, req)
		cancel()
		if watchDone != nil {
			_ = conn.SetReadDeadline(time.Now())
			<-watchDone
		}
	}

	payload, err := json.Marshal(resp)
	if err != nil {
		payload = []byte(`{"ok":false,"error":"failed to encode response"}`)
	}
	payload = append(payload, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write(payload)
}

// Close stops accepting connections, closes active client connections, unlinks
// the Unix socket only if it still refers to this server's inode, and releases
// the exclusive ownership lock.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		s.cancel()
		s.connsMu.Lock()
		s.closing = true
		for c := range s.conns {
			_ = c.Close()
		}
		s.connsMu.Unlock()
		err = s.ln.Close()
		s.wg.Wait()
		if s.sockInfo != nil {
			if cur, lerr := os.Lstat(s.path); lerr == nil && os.SameFile(cur, s.sockInfo) {
				_ = os.Remove(s.path)
			}
		}
		unlockFile(s.lockFile)
		s.lockFile = nil
	})
	return err
}

// ErrDialFailed is wrapped when Send cannot connect to the Unix control socket
// (e.g. no running ship TUI). Post-dial read/write timeouts do NOT wrap ErrDialFailed.
var ErrDialFailed = errors.New("connect control socket")

// Send sends a single JSON control request to a running ship control socket and returns its Reply.
func Send(ctx context.Context, path string, req Request) (Reply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return Reply{}, fmt.Errorf("%w: %w", ErrDialFailed, err)
	}
	defer conn.Close()

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Second)
	}
	_ = conn.SetDeadline(deadline)

	raw, err := json.Marshal(req)
	if err != nil {
		return Reply{}, err
	}
	raw = append(raw, '\n')
	if _, err := conn.Write(raw); err != nil {
		return Reply{}, err
	}

	br := bufio.NewReader(io.LimitReader(conn, 4<<20))
	line, err := br.ReadBytes('\n')
	if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
		return Reply{}, fmt.Errorf("read control reply: %w", err)
	}
	var rep Reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return Reply{}, fmt.Errorf("decode control reply: %w", err)
	}
	return rep, nil
}
