package hc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// RPCError represents a structured JSON-RPC 2.0 error from herdr-core.
type RPCError struct {
	Code    int          `json:"code"`
	Message string       `json:"message"`
	Data    RPCErrorData `json:"data"`
}

type RPCErrorData struct {
	Kind string `json:"kind"`
	Hint string `json:"hint"`
}

func (e *RPCError) Error() string {
	if e.Data.Hint != "" {
		return fmt.Sprintf("%s (%s): %s", e.Message, e.Data.Kind, e.Data.Hint)
	}
	if e.Data.Kind != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Data.Kind)
	}
	return e.Message
}

// IsRPCErrorKind reports whether err is (or wraps) a herdr-core RPCError with Data.Kind == kind.
func IsRPCErrorKind(err error, kind string) bool {
	if err == nil || kind == "" {
		return false
	}
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Data.Kind == kind
	}
	return false
}

type CoreInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type HelloParams struct {
	Generation *uint32  `json:"generation,omitempty"`
	Framed     bool     `json:"framed"`
	Features   []string `json:"features,omitempty"`
}

type HelloResult struct {
	Generation              uint32   `json:"generation"`
	Version                 string   `json:"version"`
	Core                    CoreInfo `json:"core"`
	Framed                  bool     `json:"framed"`
	Methods                 []string `json:"methods"`
	Features                []string `json:"features"`
	KeepsRunningAfterLogout *bool    `json:"keeps_running_after_logout,omitempty"`
	LogoutLingerUser        *string  `json:"logout_linger_user,omitempty"`
}

func (h *HelloResult) HasFeature(name string) bool {
	for _, f := range h.Features {
		if f == name {
			return true
		}
	}
	return false
}

// Display describes a viewer's terminal colors and cell pixel dimensions.
type Display struct {
	Fg     *string    `json:"fg,omitempty"`
	Bg     *string    `json:"bg,omitempty"`
	Cursor *string    `json:"cursor,omitempty"`
	Cell   *[2]uint32 `json:"cell,omitempty"`
}

type InitialSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// Status is an OSC 7501 Program Status Protocol report.
type Status struct {
	State    string `json:"state"`              // idle, working, done, blocked, error
	Kind     string `json:"kind,omitempty"`     // permission, question, auth
	Progress *uint8 `json:"progress,omitempty"` // 0..100
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Message  string `json:"msg,omitempty"`
}

// Foreground describes the foreground process currently running in a terminal.
type Foreground struct {
	PID  uint32   `json:"pid"`
	Name string   `json:"name"`
	Argv []string `json:"argv,omitempty"`
	Cwd  string   `json:"cwd,omitempty"`
}

// FirstMessage reports whether a template's initial task prompt was delivered.
type FirstMessage struct {
	Sent    bool    `json:"sent"`
	Reason  *string `json:"reason,omitempty"`
	Started *bool   `json:"started,omitempty"`
	Turn    *uint64 `json:"turn,omitempty"`
}

// Terminal mirrors herdr-core's Public terminal record.
type Terminal struct {
	Address      string             `json:"address"`
	Name         *string            `json:"name,omitempty"`
	Labels       map[string]string  `json:"labels,omitempty"`
	Argv         []string           `json:"argv,omitempty"`
	Cwd          string             `json:"cwd,omitempty"`
	Keep         bool               `json:"keep,omitempty"`
	LastCwd      *string            `json:"last_cwd,omitempty"`
	State        string             `json:"state"` // "live" or "finished"
	PID          *uint32            `json:"pid,omitempty"`
	ExitCode     *int32             `json:"exit_code,omitempty"`
	Signal       *int32             `json:"signal,omitempty"`
	Reason       *string            `json:"reason,omitempty"`
	CreatedMs    uint64             `json:"created_ms"`
	FinishedMs   *uint64            `json:"finished_ms,omitempty"`
	Screen       string             `json:"screen,omitempty"`
	Cols         uint16             `json:"cols"`
	Rows         uint16             `json:"rows"`
	Identity     string             `json:"identity,omitempty"`
	Status       *Status            `json:"status,omitempty"`
	StatusMs     *uint64            `json:"status_ms,omitempty"`
	Records      map[string]*Status `json:"records,omitempty"`
	Turn         uint64             `json:"turn,omitempty"`
	Reported     bool               `json:"reported,omitempty"`
	Title        string             `json:"title,omitempty"`
	Parent       *string            `json:"parent,omitempty"`
	FullScreen   bool               `json:"full_screen,omitempty"`
	Win32Input   bool               `json:"win32_input,omitempty"`
	Template     *string            `json:"template,omitempty"`
	Foreground   *Foreground        `json:"foreground,omitempty"`
	FirstMessage *FirstMessage      `json:"first_message,omitempty"`
}

func (t *Terminal) IsLive() bool {
	return t != nil && t.State == "live"
}

func (t *Terminal) IsLost() bool {
	return t != nil && t.State == "live" && t.PID == nil && t.Reason != nil && *t.Reason != "spawn_pending"
}

func (t *Terminal) DisplayName() string {
	if t == nil {
		return ""
	}
	if t.Name != nil && *t.Name != "" {
		return *t.Name
	}
	if t.Template != nil && *t.Template != "" {
		return *t.Template
	}
	if t.Foreground != nil && t.Foreground.Name != "" {
		return t.Foreground.Name
	}
	if len(t.Argv) > 0 && t.Argv[0] != "" {
		return t.Argv[0]
	}
	return t.Address
}

func (t *Terminal) EffectiveCwd() string {
	if t == nil {
		return ""
	}
	if t.Foreground != nil && t.Foreground.Cwd != "" {
		return t.Foreground.Cwd
	}
	if t.LastCwd != nil && *t.LastCwd != "" {
		return *t.LastCwd
	}
	return t.Cwd
}

type MachineView struct {
	Name    string `json:"name"`
	Target  string `json:"target,omitempty"`
	Host    string `json:"host,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state,omitempty"`
	Why     string `json:"why,omitempty"`
	Error   string `json:"error,omitempty"`
	Line    string `json:"line,omitempty"`
}

// EffectiveTarget returns Target when populated, falling back to Host so IPv4 masking
// and Machines modal details still work when hc reports the address in Host.
func (m MachineView) EffectiveTarget() string {
	if m.Target != "" {
		return m.Target
	}
	return m.Host
}

type ListParams struct {
	All    bool              `json:"all,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

type ListResult struct {
	Terminals      []Terminal    `json:"terminals"`
	HiddenFinished int           `json:"hidden_finished"`
	Machines       []MachineView `json:"machines"`
}

type RunParams struct {
	Argv          []string          `json:"argv,omitempty"`
	Line          string            `json:"line,omitempty"`
	Size          *InitialSize      `json:"size,omitempty"`
	Display       *Display          `json:"display,omitempty"`
	Name          string            `json:"name,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	On            string            `json:"on,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	NoParent      bool              `json:"no_parent,omitempty"`
	NoNotify      bool              `json:"no_notify,omitempty"`
	OutliveParent bool              `json:"outlive_parent,omitempty"`
	Rm            bool              `json:"rm,omitempty"`
	Keep          bool              `json:"keep,omitempty"`
}

type RunResult struct {
	Terminal Terminal `json:"terminal"`
}

type AttachParams struct {
	Terminal            string  `json:"terminal"`
	Observe             bool    `json:"observe,omitempty"`
	ResizeNotifications bool    `json:"resize_notifications,omitempty"`
	History             int     `json:"history,omitempty"`
	Cols                uint16  `json:"cols"`
	Rows                uint16  `json:"rows"`
	Display             Display `json:"display,omitempty"`
	Resumed             bool    `json:"resumed,omitempty"`
}

type AttachResult struct {
	Channel             uint32   `json:"channel"`
	Terminal            Terminal `json:"terminal"`
	ResizeNotifications bool     `json:"resize_notifications"`
	AutomaticInput      bool     `json:"automatic_input"`
}

type SubscribeParams struct {
	Terminal   string            `json:"terminal,omitempty"`
	ChildrenOf string            `json:"children_of,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Docs       []string          `json:"docs,omitempty"`
}

type SubscribeResult struct {
	Seq       uint64     `json:"seq"`
	Terminals []Terminal `json:"terminals"`
	Channel   *uint32    `json:"channel,omitempty"`
}

type ReadParams struct {
	Terminal string `json:"terminal"`
	Lines    int    `json:"lines,omitempty"`
}

type ReadResult struct {
	Text     string `json:"text"`
	Complete bool   `json:"complete"`
	How      string `json:"how"`
	Why      string `json:"why,omitempty"`
}

type SendParams struct {
	Terminal string `json:"terminal"`
	Text     string `json:"text"`
	Force    bool   `json:"force,omitempty"`
	Caller   string `json:"caller,omitempty"`
	If       string `json:"if,omitempty"`
}

type SendResult struct {
	Turn    uint64  `json:"turn"`
	Started *bool   `json:"started,omitempty"`
	Status  *string `json:"status,omitempty"`
}

type InterruptParams struct {
	Terminal string   `json:"terminal"`
	Timeout  *float64 `json:"timeout,omitempty"`
}

type InterruptResult struct {
	Key     string `json:"key"`
	Outcome string `json:"outcome"`
}

type WaitParams struct {
	Terminal string   `json:"terminal,omitempty"`
	Output   string   `json:"output,omitempty"`
	Timeout  *float64 `json:"timeout,omitempty"`
}

type WaitResult struct {
	Terminal string  `json:"terminal"`
	Ended    bool    `json:"ended"`
	Reason   string  `json:"reason"`
	Status   *string `json:"status,omitempty"`
	ExitCode *int32  `json:"exit_code,omitempty"`
	Signal   *int32  `json:"signal,omitempty"`
	Turn     uint64  `json:"turn"`
}

const (
	// MaxPutBytes is herdr-core's maximum raw file size accepted by terminal.put (8 MiB).
	MaxPutBytes = 8 << 20
	// MaxPutChunkBytes is herdr-core's maximum raw chunk size accepted by terminal.put_chunk (1 MiB).
	MaxPutChunkBytes = 1 << 20
)

type PutParams struct {
	Terminal string `json:"terminal"`
	Name     string `json:"name"`
	Data     string `json:"data"`
}

type PutResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

type PutBeginParams struct {
	Terminal string `json:"terminal"`
	Name     string `json:"name"`
	Bytes    int    `json:"bytes"`
	Transfer string `json:"transfer"`
}

type PutBeginResult struct {
	Transfer string `json:"transfer"`
}

type PutChunkParams struct {
	Transfer string `json:"transfer"`
	Offset   int    `json:"offset"`
	Data     string `json:"data"`
}

type PutTransferParams struct {
	Transfer string `json:"transfer"`
}

type KeysParams struct {
	Terminal string   `json:"terminal"`
	Keys     []string `json:"keys"`
}

type LabelParams struct {
	Terminal string            `json:"terminal"`
	Labels   map[string]string `json:"labels"`
}

type KeepParams struct {
	Terminal string `json:"terminal"`
	Keep     bool   `json:"keep"`
}

type TerminalParams struct {
	Terminal string `json:"terminal"`
}

type DocGetParams struct {
	Name string `json:"name"`
	On   string `json:"on,omitempty"`
}

type DocGetResult struct {
	Value   json.RawMessage `json:"value"`
	Version uint64          `json:"version"`
}

type DocSetParams struct {
	Name    string `json:"name"`
	Value   any    `json:"value"`
	Version uint64 `json:"version"`
	On      string `json:"on,omitempty"`
}

type DocSetResult struct {
	Version uint64 `json:"version"`
}

type TemplateInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Command     string `json:"command,omitempty"`
	Error       string `json:"error,omitempty"`
}

type TemplatesListResult struct {
	Templates []TemplateInfo `json:"templates"`
}

type MachineListResult struct {
	Machines []MachineView `json:"machines"`
}

type MachineAddParams struct {
	Target string `json:"target,omitempty"`
	Via    string `json:"via,omitempty"`
	Name   string `json:"name,omitempty"`
}

type HolderInfo struct {
	PID       uint32 `json:"pid"`
	Instance  string `json:"instance"`
	Current   bool   `json:"current"`
	Terminals int    `json:"terminals"`
}

type ServerStatusResult struct {
	Core                    CoreInfo     `json:"core"`
	Version                 string       `json:"version"`
	PID                     uint32       `json:"pid"`
	UptimeMs                uint64       `json:"uptime_ms"`
	Holder                  *HolderInfo  `json:"holder,omitempty"`
	Holders                 []HolderInfo `json:"holders,omitempty"`
	InstalledBy             *string      `json:"installed_by,omitempty"`
	KeepsRunningAfterLogout *bool        `json:"keeps_running_after_logout,omitempty"`
	LogoutLingerUser        *string      `json:"logout_linger_user,omitempty"`
	Live                    int          `json:"live"`
	Finished                int          `json:"finished"`
}

type ExecParams struct {
	Argv    []string          `json:"argv,omitempty"`
	Line    string            `json:"line,omitempty"`
	On      string            `json:"on,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Timeout *float64          `json:"timeout,omitempty"`
}

type ExecResult struct {
	Code      *int32 `json:"code,omitempty"`
	Signal    *int32 `json:"signal,omitempty"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
	Ms        uint64 `json:"ms"`
}

type FileReadParams struct {
	Path   string `json:"path"`
	Cwd    string `json:"cwd,omitempty"`
	On     string `json:"on,omitempty"`
	Offset *int   `json:"offset,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

type FileReadResult struct {
	Text  string `json:"text"`
	First uint64 `json:"first"`
	Last  uint64 `json:"last"`
	Lines uint64 `json:"lines"`
}

// EventNotification represents a decoded notification from events.subscribe.
type EventNotification struct {
	Method string // "event", "heartbeat", "missed"
	Seq    uint64
	// For method == "event":
	Type     string
	Terminal string
	Machine  string
	Data     json.RawMessage
	// For method == "missed":
	Terminals []Terminal
}

// CloseReason is the JSON payload sent by herdr-core on a CLOSE frame.
type CloseReason struct {
	Reason   string `json:"reason"`
	ExitCode *int32 `json:"exit_code,omitempty"`
	Signal   *int32 `json:"signal,omitempty"`
}
