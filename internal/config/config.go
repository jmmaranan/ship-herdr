package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/jmmaranan/ship-herdr/internal/programs"
)

// Config is the user configuration stored at ~/.config/ship-herdr/config.toml.
type Config struct {
	Theme                string                         `toml:"theme"`
	FocusColor           string                         `toml:"focus_color"`           // "theme", "peach", "coral", "amber", "ember", "rose", "lavender", "sage", "sky", "accent", or "#rrggbb"
	ThemeFocus           map[string]string              `toml:"theme_focus,omitempty"` // optional per-theme focus overrides when focus_color = "theme"
	RowDensity           string                         `toml:"row_density"`           // "comfortable" (1 blank line between rows) or "compact"
	IconStyle            string                         `toml:"icon_style"`            // "unicode", "nerd", "off"
	PillStyle            string                         `toml:"pill_style"`            // "tonal" (universal M3 blocks) or "nerd" (rounded Powerline half-caps)
	StatusIndicators     string                         `toml:"status_indicators"`     // "dots", "symbols"
	AnimateSpinner       bool                           `toml:"animate_spinner"`
	DimInactivePanes     bool                           `toml:"dim_inactive_panes"` // subtly dim unfocused split panes so the active pane stands out
	Graphics             string                         `toml:"graphics"`           // "auto" (Kitty graphics when outer host supports it) or "off"
	Notifications        string                         `toml:"notifications"`      // "auto", "osc", "desktop", "off"
	BellOnAlert          bool                           `toml:"bell_on_alert"`
	LayoutMode           string                         `toml:"layout_mode"`       // "auto", "desktop", "mobile"
	PanelOrientation     string                         `toml:"panel_orientation"` // "auto", "horizontal", "vertical"
	PanelSwapped         bool                           `toml:"panel_swapped"`
	SidebarVisible       bool                           `toml:"sidebar_visible"`
	SidebarPanelMode     string                         `toml:"sidebar_panel_mode"` // "split", "tabbed"
	SidebarWidth         int                            `toml:"sidebar_width"`
	SidebarHeight        int                            `toml:"sidebar_height"`
	SidebarSplitRatio    float64                        `toml:"sidebar_split_ratio"`
	SidebarGroupBy       string                         `toml:"sidebar_group_by"`       // "type", "agent", "none"
	SidebarSortBy        string                         `toml:"sidebar_sort_by"`        // "attention", "updated", "name"
	SidebarSortDir       string                         `toml:"sidebar_sort_dir"`       // "desc", "asc"
	SidebarAttentionOnly bool                           `toml:"sidebar_attention_only"` // filter to active/attention entries
	SidebarPeek          bool                           `toml:"sidebar_peek"`           // live Agent Peek preview card in focused HERD
	DrawerPanelMode      string                         `toml:"drawer_panel_mode"`      // "split", "tabbed"
	DrawerWidth          int                            `toml:"drawer_width"`
	DrawerHeight         int                            `toml:"drawer_height"`
	DrawerSplitRatio     float64                        `toml:"drawer_split_ratio"`
	ShowTabBar           bool                           `toml:"show_tab_bar"`
	ShowStatusBar        bool                           `toml:"show_status_bar"`
	ScrollbackLines      int                            `toml:"scrollback_lines"`
	ConfirmClose         bool                           `toml:"confirm_close"`
	Mouse                bool                           `toml:"mouse"`
	KeepTerminals        bool                           `toml:"keep_terminals"`
	ResumeAgents         string                         `toml:"resume_agents"`   // "prompt" (default), "auto", "off"
	ResumeDelayMs        int                            `toml:"resume_delay_ms"` // stagger delay between auto-resumed agents (ms)
	CheckUpdates         bool                           `toml:"check_updates"`
	ToastDurationMs      int                            `toml:"toast_duration_ms"`
	Editor               string                         `toml:"editor"`
	Worktree             WorktreeConfig                 `toml:"worktree"`
	Keys                 KeysConfig                     `toml:"keys"`
	AgentModels          map[string][]string            `toml:"agent_models,omitempty"` // optional per-agent model picker presets
	Agents               map[string]AgentOverrideConfig `toml:"agents,omitempty"`       // optional custom agents or CLI flag overrides ([agents.<key>])
	Recipes              []RecipeConfig                 `toml:"recipe,omitempty"`
}

// AgentOverrideConfig defines a user-configured coding agent or overrides a built-in agent's
// CLI flags/presets in config.toml under `[agents.<key>]` without modifying Go code.
type AgentOverrideConfig struct {
	Name          string   `toml:"name,omitempty"`
	Run           []string `toml:"run,omitempty"`
	Aliases       []string `toml:"aliases,omitempty"`
	Icon          string   `toml:"icon,omitempty"`           // single-cell Unicode glyph
	NerdIcon      string   `toml:"nerd_icon,omitempty"`      // Nerd Font glyph
	Color         string   `toml:"color,omitempty"`          // "#rrggbb"
	PromptFlag    string   `toml:"prompt_flag,omitempty"`    // e.g. "--prompt-interactive" ("-" clears)
	PromptAliases []string `toml:"prompt_aliases,omitempty"` // alternate prompt flags
	ModelFlag     string   `toml:"model_flag,omitempty"`     // e.g. "--model" ("-" disables)
	ModelAliases  []string `toml:"model_aliases,omitempty"`  // alternate model flags (e.g. ["-m"])
	Models        []string `toml:"models,omitempty"`         // model picker presets
	ResumeArgs    []string `toml:"resume_args,omitempty"`    // resume template with "{id}" placeholder (["-"] disables)
	ContinueArgs  []string `toml:"continue_args,omitempty"`  // sole-pane fallback args when no session ID is known (["-"] disables)
	Disabled      bool     `toml:"disabled,omitempty"`       // hide from Quick Agent Launcher
}

func isHexRGB(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ProgramOverrides converts [agents.<key>] config entries into programs.Override definitions.
func (c Config) ProgramOverrides() map[string]programs.Override {
	if len(c.Agents) == 0 {
		return nil
	}
	out := make(map[string]programs.Override, len(c.Agents))
	for k, ag := range c.Agents {
		nk := strings.ToLower(strings.TrimSpace(k))
		if nk == "" {
			continue
		}
		ov := programs.Override{
			Name:          strings.TrimSpace(ag.Name),
			Run:           append([]string(nil), ag.Run...),
			Aliases:       append([]string(nil), ag.Aliases...),
			ColorHex:      strings.TrimSpace(ag.Color),
			PromptFlag:    strings.TrimSpace(ag.PromptFlag),
			PromptAliases: append([]string(nil), ag.PromptAliases...),
			ModelFlag:     strings.TrimSpace(ag.ModelFlag),
			ModelAliases:  append([]string(nil), ag.ModelAliases...),
			Models:        append([]string(nil), ag.Models...),
			ResumeArgs:    append([]string(nil), ag.ResumeArgs...),
			ContinueArgs:  append([]string(nil), ag.ContinueArgs...),
			Disabled:      ag.Disabled,
		}
		if r := []rune(strings.TrimSpace(ag.Icon)); len(r) == 1 {
			ov.UnicodeIcon = r[0]
		}
		if r := []rune(strings.TrimSpace(ag.NerdIcon)); len(r) == 1 {
			ov.NerdIcon = r[0]
		}
		out[nk] = ov
	}
	return out
}

// ConfiguredModelsForAgent returns user-configured model presets from [agent_models] or [agents.<key>]
// matching any of the provided agent keys/aliases (case-insensitive).
func (c Config) ConfiguredModelsForAgent(keys ...string) []string {
	for _, k := range keys {
		nk := strings.ToLower(strings.TrimSpace(k))
		if nk == "" {
			continue
		}
		if list := c.AgentModels[nk]; len(list) > 0 {
			return append([]string(nil), list...)
		}
		if ag, ok := c.Agents[nk]; ok && len(ag.Models) > 0 {
			return append([]string(nil), ag.Models...)
		}
	}
	return nil
}

type CustomCommandConfig struct {
	Key         []string `toml:"key"`
	Command     string   `toml:"command"`
	Type        string   `toml:"type"` // "shell", "pane", "exec"
	Description string   `toml:"description"`
}

type KeysConfig struct {
	Prefix                 []string              `toml:"prefix"`
	Help                   []string              `toml:"help"`
	CommandPalette         []string              `toml:"command_palette"`
	ShipMenu               []string              `toml:"ship_menu"`
	Settings               []string              `toml:"settings"`
	Detach                 []string              `toml:"detach"`
	ReloadConfig           []string              `toml:"reload_config"`
	OpenNotificationTarget []string              `toml:"open_notification_target"`
	OpenNotifications      []string              `toml:"open_notifications,omitempty"` // deprecated alias migrated to toggle_board
	OpenBoard              []string              `toml:"open_board,omitempty"`         // deprecated alias migrated to toggle_board
	ToggleBoard            []string              `toml:"toggle_board"`
	OpenInbox              []string              `toml:"open_inbox"`
	WorkspacePicker        []string              `toml:"workspace_picker,omitempty"` // deprecated alias migrated to toggle_spaces
	ToggleSpaces           []string              `toml:"toggle_spaces"`
	FocusHerd              []string              `toml:"focus_herd,omitempty"` // deprecated alias migrated to toggle_herd
	ToggleHerd             []string              `toml:"toggle_herd"`
	Goto                   []string              `toml:"goto"`
	NewWorkspace           []string              `toml:"new_workspace"`
	RenameWorkspace        []string              `toml:"rename_workspace"`
	CloseWorkspace         []string              `toml:"close_workspace"`
	PreviousWorkspace      []string              `toml:"previous_workspace"`
	NextWorkspace          []string              `toml:"next_workspace"`
	SwitchWorkspace        []string              `toml:"switch_workspace"`
	PreviousAgent          []string              `toml:"previous_agent"`
	NextAgent              []string              `toml:"next_agent"`
	FocusAgent             []string              `toml:"focus_agent"`
	NewTab                 []string              `toml:"new_tab"`
	RenameTab              []string              `toml:"rename_tab"`
	PreviousTab            []string              `toml:"previous_tab"`
	NextTab                []string              `toml:"next_tab"`
	MoveTabPrevious        []string              `toml:"move_tab_previous"`
	MoveTabNext            []string              `toml:"move_tab_next"`
	SwitchTab              []string              `toml:"switch_tab"`
	CloseTab               []string              `toml:"close_tab"`
	RenamePane             []string              `toml:"rename_pane"`
	SplitVertical          []string              `toml:"split_vertical"`
	SplitHorizontal        []string              `toml:"split_horizontal"`
	ClosePane              []string              `toml:"close_pane"`
	BreakPane              []string              `toml:"break_pane"`
	MovePane               []string              `toml:"move_pane"`
	PaneMenu               []string              `toml:"pane_menu"`
	CyclePaneLayout        []string              `toml:"cycle_pane_layout"`
	FocusPaneLeft          []string              `toml:"focus_pane_left"`
	FocusPaneDown          []string              `toml:"focus_pane_down"`
	FocusPaneUp            []string              `toml:"focus_pane_up"`
	FocusPaneRight         []string              `toml:"focus_pane_right"`
	SwapPaneLeft           []string              `toml:"swap_pane_left"`
	SwapPaneDown           []string              `toml:"swap_pane_down"`
	SwapPaneUp             []string              `toml:"swap_pane_up"`
	SwapPaneRight          []string              `toml:"swap_pane_right"`
	CyclePaneNext          []string              `toml:"cycle_pane_next"`
	CyclePanePrevious      []string              `toml:"cycle_pane_previous"`
	StackNext              []string              `toml:"stack_next"`
	StackPrev              []string              `toml:"stack_prev"`
	LastPane               []string              `toml:"last_pane"`
	Zoom                   []string              `toml:"zoom"`
	ZenMode                []string              `toml:"zen_mode"`
	ToggleBroadcast        []string              `toml:"toggle_broadcast"`
	ResizeMode             []string              `toml:"resize_mode"`
	ResizePaneLeft         []string              `toml:"resize_pane_left"`
	ResizePaneDown         []string              `toml:"resize_pane_down"`
	ResizePaneUp           []string              `toml:"resize_pane_up"`
	ResizePaneRight        []string              `toml:"resize_pane_right"`
	ToggleSidebar          []string              `toml:"toggle_sidebar"`
	SidebarGroup           []string              `toml:"sidebar_group"`
	SidebarSort            []string              `toml:"sidebar_sort"`
	SidebarAttentionFilter []string              `toml:"sidebar_attention_filter"`
	ToggleFiles            []string              `toml:"toggle_files"`
	ToggleChanges          []string              `toml:"toggle_changes"`
	SwapPanels             []string              `toml:"swap_panels"`
	RotatePanels           []string              `toml:"rotate_panels"`
	SidebarPanelMode       []string              `toml:"sidebar_panel_mode"`
	DrawerPanelMode        []string              `toml:"drawer_panel_mode"`
	CopyMode               []string              `toml:"copy_mode"`
	SearchScrollback       []string              `toml:"search_scrollback"`
	EditScrollback         []string              `toml:"edit_scrollback"`
	ClearPane              []string              `toml:"clear_pane"`
	OpenMachines           []string              `toml:"open_machines"`
	OpenWorktrees          []string              `toml:"open_worktrees"`
	OpenTemplates          []string              `toml:"open_templates,omitempty"` // legacy alias migrated to OpenLauncher
	OpenLauncher           []string              `toml:"open_launcher"`
	PasteImage             []string              `toml:"paste_image"`
	RunCommand             []string              `toml:"run_command"`
	KeepToggle             []string              `toml:"keep_toggle"`
	TogglePinAgent         []string              `toml:"toggle_pin_agent"`
	MarkUnread             []string              `toml:"mark_unread"`
	RenameAgent            []string              `toml:"rename_agent"`
	Commands               []CustomCommandConfig `toml:"command"`
}

// ListRowStep returns the vertical row pitch for sidebar and drawer lists
// (1 line per item in "compact" mode, 2 lines per item in "comfortable" mode).
func (c Config) ListRowStep() int {
	if strings.EqualFold(strings.TrimSpace(c.RowDensity), "comfortable") {
		return 2
	}
	return 1
}

// Default returns a Config populated with Material Design 3 defaults.
func Default() Config {
	return Config{
		Theme:                "auto",
		FocusColor:           "theme",
		RowDensity:           "comfortable",
		IconStyle:            "unicode",
		PillStyle:            "tonal",
		StatusIndicators:     "dots",
		AnimateSpinner:       true,
		DimInactivePanes:     false,
		Graphics:             "auto",
		Notifications:        "auto",
		BellOnAlert:          false,
		LayoutMode:           "auto",
		PanelOrientation:     "auto",
		PanelSwapped:         false,
		SidebarVisible:       true,
		SidebarPanelMode:     "tabbed",
		SidebarWidth:         30,
		SidebarHeight:        10,
		SidebarSplitRatio:    0.45,
		SidebarGroupBy:       "type",
		SidebarSortBy:        "attention",
		SidebarSortDir:       "desc",
		SidebarAttentionOnly: false,
		SidebarPeek:          true,
		DrawerPanelMode:      "tabbed",
		DrawerWidth:          44,
		DrawerHeight:         14,
		DrawerSplitRatio:     0.55,
		ShowTabBar:           true,
		ShowStatusBar:        true,
		ScrollbackLines:      2000,
		ConfirmClose:         true,
		Mouse:                true,
		KeepTerminals:        true,
		ResumeAgents:         "prompt",
		ResumeDelayMs:        150,
		CheckUpdates:         true,
		ToastDurationMs:      3000,
		Editor:               "",
		Worktree:             DefaultWorktreeConfig(),
		Keys:                 DefaultKeyBindings(),
	}
}

// DefaultConfigPath resolves ~/.config/ship-herdr/config.toml (respecting XDG_CONFIG_HOME).
func DefaultConfigPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "ship-herdr", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("ship-herdr-%d", os.Getuid()), "config.toml")
	}
	return filepath.Join(home, ".config", "ship-herdr", "config.toml")
}

// FileSignature returns a lightweight stat-based signature (mtime + size) for the resolved
// config.toml path so the TUI can auto-reload external edits and atomic renames with zero idle CPU.
func FileSignature(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		p = DefaultConfigPath()
	}
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.ModTime().UnixNano(), fi.Size())
}

// Load reads Config from path (returning Default() if the file does not exist).
// Non-fatal validation errors are returned in diagnostics so the TUI stays usable.
func Load(path string) (Config, *Keymap, []string) {
	cfg := Default()
	var diags []string

	if path == "" {
		path = DefaultConfigPath()
	}
	// #nosec G304 -- reads ship's own user configuration file from ConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			diags = append(diags, fmt.Sprintf("read config %s: %v", path, err))
		}
		km, kdiags := BuildKeymap(cfg.Keys)
		return cfg, km, append(diags, kdiags...)
	}

	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		diags = append(diags, fmt.Sprintf("parse config %s: %v", path, err))
		cfg = Default()
	} else {
		// Migrate legacy 0.3.x keybind aliases onto canonical toggle_board, toggle_spaces, and toggle_herd.
		// Treat a defined legacy key as authoritative even when empty (explicit unbind `= []`).
		migrateLegacyAlias := func(legacySpecs []string, legacyDefined bool, dst *[]string, dstDefined *bool) {
			if !legacyDefined {
				return
			}
			if !*dstDefined {
				if len(legacySpecs) == 0 {
					*dst = []string{}
				} else {
					*dst = append([]string(nil), legacySpecs...)
				}
				*dstDefined = true
				return
			}
			seen := make(map[string]bool, len(*dst))
			for _, s := range *dst {
				seen[strings.ToLower(strings.TrimSpace(s))] = true
			}
			for _, s := range legacySpecs {
				norm := strings.ToLower(strings.TrimSpace(s))
				if norm != "" && !seen[norm] {
					*dst = append(*dst, s)
					seen[norm] = true
				}
			}
		}
		boardDefined := md.IsDefined("keys", "toggle_board")
		migrateLegacyAlias(cfg.Keys.OpenBoard, md.IsDefined("keys", "open_board"), &cfg.Keys.ToggleBoard, &boardDefined)
		migrateLegacyAlias(cfg.Keys.OpenNotifications, md.IsDefined("keys", "open_notifications"), &cfg.Keys.ToggleBoard, &boardDefined)
		cfg.Keys.OpenNotifications = nil
		cfg.Keys.OpenBoard = nil

		spacesDefined := md.IsDefined("keys", "toggle_spaces")
		migrateLegacyAlias(cfg.Keys.WorkspacePicker, md.IsDefined("keys", "workspace_picker"), &cfg.Keys.ToggleSpaces, &spacesDefined)
		cfg.Keys.WorkspacePicker = nil

		herdDefined := md.IsDefined("keys", "toggle_herd")
		migrateLegacyAlias(cfg.Keys.FocusHerd, md.IsDefined("keys", "focus_herd"), &cfg.Keys.ToggleHerd, &herdDefined)
		cfg.Keys.FocusHerd = nil

		// Migrate legacy `keys.open_templates` (retired Templates modal) onto `keys.open_launcher`.
		// If only `open_templates` was defined, drop the default `prefix+t` alias before merging
		// so a user who rebound `prefix+t` to another action isn't silently hijacked.
		if md.IsDefined("keys", "open_templates") && len(cfg.Keys.OpenTemplates) > 0 {
			if !md.IsDefined("keys", "open_launcher") {
				cfg.Keys.OpenLauncher = []string{"prefix+shift+a"}
			}
			seen := make(map[string]bool, len(cfg.Keys.OpenLauncher))
			for _, s := range cfg.Keys.OpenLauncher {
				seen[strings.ToLower(strings.TrimSpace(s))] = true
			}
			for _, s := range cfg.Keys.OpenTemplates {
				norm := strings.ToLower(strings.TrimSpace(s))
				if norm != "" && !seen[norm] {
					cfg.Keys.OpenLauncher = append(cfg.Keys.OpenLauncher, s)
					seen[norm] = true
				}
			}
		}
		cfg.Keys.OpenTemplates = nil

		if !md.IsDefined("keys", "ship_menu") {
			// Migrate pre-v0.3.17 auto-saved default command_palette = ["prefix+ctrl+p", "prefix+space"]
			// when ship_menu is unset so prefix+space cleanly opens the Ship menu without colliding.
			if md.IsDefined("keys", "command_palette") && len(cfg.Keys.CommandPalette) == 2 {
				hasCtrlP, hasSpace := false, false
				for _, s := range cfg.Keys.CommandPalette {
					switch strings.ToLower(strings.TrimSpace(s)) {
					case "prefix+ctrl+p":
						hasCtrlP = true
					case "prefix+space":
						hasSpace = true
					}
				}
				if hasCtrlP && hasSpace {
					cfg.Keys.CommandPalette = []string{"prefix+ctrl+p"}
				}
			}
			// Never let the new default ship_menu=["prefix+space"] silently steal an explicit user
			// binding of prefix+space on another action or custom command (desktop SHIP pill stays clickable).
			if specClaimedByCustomCommands(cfg.Keys.Commands, "prefix+space") || len(FindKeyConflicts(cfg.Keys, "ship_menu", "prefix+space")) > 0 {
				cfg.Keys.ShipMenu = nil
			}
		}

		if !md.IsDefined("keys", "open_inbox") {
			// Never let the default open_inbox=["prefix+shift+i"] steal an explicit user binding
			// of prefix+shift+i on another action or custom command.
			if specClaimedByCustomCommands(cfg.Keys.Commands, "prefix+shift+i") || len(FindKeyConflicts(cfg.Keys, "open_inbox", "prefix+shift+i")) > 0 {
				cfg.Keys.OpenInbox = nil
			}
		}

		if !md.IsDefined("keys", "pane_menu") {
			// Never let the default pane_menu=["prefix+."] steal an explicit user binding
			// of prefix+. on another action or custom command.
			if specClaimedByCustomCommands(cfg.Keys.Commands, "prefix+.") || len(FindKeyConflicts(cfg.Keys, "pane_menu", "prefix+.")) > 0 {
				cfg.Keys.PaneMenu = nil
			}
		}

		if !md.IsDefined("keys", "stack_next") {
			var kept []string
			for _, spec := range cfg.Keys.StackNext {
				if !specClaimedByCustomCommands(cfg.Keys.Commands, spec) && len(FindKeyConflicts(cfg.Keys, "stack_next", spec)) == 0 {
					kept = append(kept, spec)
				}
			}
			cfg.Keys.StackNext = kept
		}

		if !md.IsDefined("keys", "stack_prev") {
			var kept []string
			for _, spec := range cfg.Keys.StackPrev {
				if !specClaimedByCustomCommands(cfg.Keys.Commands, spec) && len(FindKeyConflicts(cfg.Keys, "stack_prev", spec)) == 0 {
					kept = append(kept, spec)
				}
			}
			cfg.Keys.StackPrev = kept
		}
	}

	cfg.FocusColor = NormalizeFocusColor(cfg.FocusColor)
	switch strings.ToLower(strings.TrimSpace(cfg.Graphics)) {
	case "", "auto":
		cfg.Graphics = "auto"
	case "all":
		cfg.Graphics = "all"
	case "off":
		cfg.Graphics = "off"
	default:
		diags = append(diags, fmt.Sprintf("unknown graphics mode %q (want auto, all, or off); using auto", cfg.Graphics))
		cfg.Graphics = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.RowDensity)) {
	case "comfortable", "compact":
		cfg.RowDensity = strings.ToLower(strings.TrimSpace(cfg.RowDensity))
	default:
		cfg.RowDensity = "comfortable"
	}
	if len(cfg.AgentModels) > 0 {
		clean := make(map[string][]string, len(cfg.AgentModels))
		for k, vals := range cfg.AgentModels {
			nk := strings.ToLower(strings.TrimSpace(k))
			if nk == "" {
				continue
			}
			var items []string
			seen := make(map[string]bool, len(vals))
			for _, v := range vals {
				nv := strings.TrimSpace(v)
				if nv != "" && !seen[nv] {
					seen[nv] = true
					items = append(items, nv)
				}
			}
			if len(items) > 0 {
				clean[nk] = items
			}
		}
		cfg.AgentModels = clean
	}
	if len(cfg.Agents) > 0 {
		clean := make(map[string]AgentOverrideConfig, len(cfg.Agents))
		for k, ag := range cfg.Agents {
			nk := strings.ToLower(strings.TrimSpace(k))
			if nk == "" {
				continue
			}
			ag.Name = strings.TrimSpace(ag.Name)
			ag.Icon = strings.TrimSpace(ag.Icon)
			ag.NerdIcon = strings.TrimSpace(ag.NerdIcon)
			ag.Color = strings.TrimSpace(ag.Color)
			ag.PromptFlag = strings.TrimSpace(ag.PromptFlag)
			ag.ModelFlag = strings.TrimSpace(ag.ModelFlag)
			if ag.Icon != "" && len([]rune(ag.Icon)) != 1 {
				diags = append(diags, fmt.Sprintf("agents.%s.icon: must be a single character", nk))
				ag.Icon = ""
			}
			if ag.NerdIcon != "" && len([]rune(ag.NerdIcon)) != 1 {
				diags = append(diags, fmt.Sprintf("agents.%s.nerd_icon: must be a single character", nk))
				ag.NerdIcon = ""
			}
			if ag.Color != "" && !isHexRGB(ag.Color) {
				diags = append(diags, fmt.Sprintf("agents.%s.color: want #rrggbb (got %q)", nk, ag.Color))
				ag.Color = ""
			}
			clean[nk] = ag
		}
		cfg.Agents = clean
	}
	if len(cfg.ThemeFocus) > 0 {
		clean := make(map[string]string, len(cfg.ThemeFocus))
		for k, v := range cfg.ThemeFocus {
			nk := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(k, "-", "_")))
			nv := NormalizeFocusColor(v)
			if nk != "" && nv != "theme" {
				clean[nk] = nv
			}
		}
		cfg.ThemeFocus = clean
	}
	if cfg.SidebarWidth < 14 {
		cfg.SidebarWidth = 14
	}
	if cfg.SidebarWidth > 80 {
		cfg.SidebarWidth = 80
	}
	if cfg.SidebarSplitRatio < 0.15 || cfg.SidebarSplitRatio > 0.85 {
		cfg.SidebarSplitRatio = 0.45
	}
	if cfg.SidebarHeight < 6 {
		cfg.SidebarHeight = 6
	}
	if cfg.SidebarHeight > 40 {
		cfg.SidebarHeight = 40
	}
	if cfg.DrawerWidth < 28 {
		cfg.DrawerWidth = 28
	}
	if cfg.DrawerWidth > 120 {
		cfg.DrawerWidth = 120
	}
	if cfg.DrawerHeight < 6 {
		cfg.DrawerHeight = 6
	}
	if cfg.DrawerHeight > 50 {
		cfg.DrawerHeight = 50
	}
	if cfg.DrawerSplitRatio < 0.15 || cfg.DrawerSplitRatio > 0.85 {
		cfg.DrawerSplitRatio = 0.55
	}
	switch strings.ToLower(strings.TrimSpace(cfg.PanelOrientation)) {
	case "auto", "horizontal", "vertical":
		cfg.PanelOrientation = strings.ToLower(strings.TrimSpace(cfg.PanelOrientation))
	default:
		cfg.PanelOrientation = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SidebarPanelMode)) {
	case "split", "tabbed":
		cfg.SidebarPanelMode = strings.ToLower(strings.TrimSpace(cfg.SidebarPanelMode))
	default:
		cfg.SidebarPanelMode = "split"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.DrawerPanelMode)) {
	case "split", "tabbed":
		cfg.DrawerPanelMode = strings.ToLower(strings.TrimSpace(cfg.DrawerPanelMode))
	default:
		cfg.DrawerPanelMode = "split"
	}
	if cfg.ScrollbackLines < 100 {
		cfg.ScrollbackLines = 100
	}
	if cfg.ToastDurationMs <= 0 {
		cfg.ToastDurationMs = 3000
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ResumeAgents)) {
	case "prompt", "auto", "off":
		cfg.ResumeAgents = strings.ToLower(strings.TrimSpace(cfg.ResumeAgents))
	default:
		cfg.ResumeAgents = "prompt"
	}
	if cfg.ResumeDelayMs < 0 {
		cfg.ResumeDelayMs = 0
	}
	if cfg.ResumeDelayMs > 5000 {
		cfg.ResumeDelayMs = 5000
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Notifications)) {
	case "auto", "osc", "desktop", "off":
		cfg.Notifications = strings.ToLower(strings.TrimSpace(cfg.Notifications))
	default:
		cfg.Notifications = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.LayoutMode)) {
	case "auto", "desktop", "mobile":
		cfg.LayoutMode = strings.ToLower(strings.TrimSpace(cfg.LayoutMode))
	default:
		cfg.LayoutMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.PillStyle)) {
	case "tonal", "nerd":
		cfg.PillStyle = strings.ToLower(strings.TrimSpace(cfg.PillStyle))
	default:
		cfg.PillStyle = "tonal"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SidebarGroupBy)) {
	case "type", "agent", "machine", "none":
		cfg.SidebarGroupBy = strings.ToLower(strings.TrimSpace(cfg.SidebarGroupBy))
	default:
		cfg.SidebarGroupBy = "type"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SidebarSortBy)) {
	case "attention", "updated", "name":
		cfg.SidebarSortBy = strings.ToLower(strings.TrimSpace(cfg.SidebarSortBy))
	default:
		cfg.SidebarSortBy = "attention"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SidebarSortDir)) {
	case "asc", "desc":
		cfg.SidebarSortDir = strings.ToLower(strings.TrimSpace(cfg.SidebarSortDir))
	default:
		cfg.SidebarSortDir = "desc"
	}
	if norm, ok := NormalizeWorktreeLayout(cfg.Worktree.Layout); ok && norm != "" {
		cfg.Worktree.Layout = norm
	} else {
		if strings.TrimSpace(cfg.Worktree.Layout) != "" {
			diags = append(diags, fmt.Sprintf("worktree.layout %q invalid (want sibling|dedicated); using sibling", cfg.Worktree.Layout))
		}
		cfg.Worktree.Layout = WorktreeLayoutSibling
	}
	cfg.Worktree.BaseDir = strings.TrimSpace(cfg.Worktree.BaseDir)
	cfg.Worktree.BaseBranch = strings.TrimSpace(cfg.Worktree.BaseBranch)
	cfg.Worktree.SetupCmd = strings.TrimSpace(cfg.Worktree.SetupCmd)
	cfg.Worktree.Recipe = strings.TrimSpace(cfg.Worktree.Recipe)
	cfg.Worktree.CopyFiles = dedupeNonEmptyStrings(cfg.Worktree.CopyFiles)

	if len(cfg.Recipes) > 0 {
		validRecipes := make([]RecipeConfig, 0, len(cfg.Recipes))
		seenNames := make(map[string]int, len(cfg.Recipes))
		for i, raw := range cfg.Recipes {
			if err := raw.Validate(); err != nil {
				diags = append(diags, fmt.Sprintf("recipe[%d]: %v", i, err))
				continue
			}
			norm := raw.Normalize()
			key := strings.ToLower(norm.Name)
			if prevIdx, dup := seenNames[key]; dup {
				validRecipes[prevIdx] = norm
				continue
			}
			seenNames[key] = len(validRecipes)
			validRecipes = append(validRecipes, norm)
		}
		cfg.Recipes = validRecipes
	}

	km, kdiags := BuildKeymap(cfg.Keys)
	diags = append(diags, kdiags...)
	return cfg, km, diags
}

const maxWriteSymlinkHops = 40

// resolveWriteTarget follows any symlink chain at path (including dangling symlinks and
// relative links inside symlinked parent directories) so atomic temp+rename writes update
// the link target in place without clobbering dotfile symlinks (e.g. mise/stow-managed
// ~/.config/ship-herdr/config.toml). Returns the resolved target path and sanitized mode:
// newly created targets default to 0600; existing targets preserve read bits while stripping
// group/other write & execute bits and ensuring owner read/write ((perm & 0644) | 0600).
// When forcePrivate is true, mode is always 0600.
func resolveWriteTarget(path string, forcePrivate bool) (string, os.FileMode, error) {
	sanitizeMode := func(fi os.FileInfo) (os.FileMode, error) {
		if fi.IsDir() {
			return 0, fmt.Errorf("write target %s is a directory", fi.Name())
		}
		if forcePrivate {
			return 0o600, nil
		}
		return (fi.Mode().Perm() & 0o644) | 0o600, nil
	}

	// Fast path: existing file or valid symlink chain (handles symlinked parent dirs exact-match).
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		fi, statErr := os.Stat(resolved)
		if statErr != nil {
			return "", 0, statErr
		}
		mode, modeErr := sanitizeMode(fi)
		if modeErr != nil {
			return "", 0, fmt.Errorf("write target %s is a directory", resolved)
		}
		return resolved, mode, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", 0, err
	}

	// Fallback for non-existent path or dangling symlink chain: resolve each symlink parent
	// directory with EvalSymlinks before joining relative targets so ".." matches kernel semantics.
	cur := path
	for range maxWriteSymlinkHops {
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return cur, 0o600, nil
			}
			return "", 0, err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			mode, modeErr := sanitizeMode(fi)
			if modeErr != nil {
				return "", 0, fmt.Errorf("write target %s is a directory", cur)
			}
			return cur, mode, nil
		}
		link, err := os.Readlink(cur)
		if err != nil {
			return "", 0, err
		}
		if !filepath.IsAbs(link) {
			parent := filepath.Dir(cur)
			if realParent, evalErr := filepath.EvalSymlinks(parent); evalErr == nil {
				parent = realParent
			}
			link = filepath.Join(parent, link)
		}
		cur = filepath.Clean(link)
	}
	return "", 0, fmt.Errorf("too many symlink levels resolving %s", path)
}

// writeFileAtomic writes data atomically to path using a unique temp file in the resolved
// target's directory + Chmod + Sync + Close + Rename, preserving symlinks and safe file modes.
func writeFileAtomic(path, tmpPattern string, data []byte, forcePrivate bool) error {
	target, mode, err := resolveWriteTarget(path, forcePrivate)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func specClaimedByCustomCommands(cmds []CustomCommandConfig, spec string) bool {
	wantBindings, err := parseBindingSpec(spec, ActionNone, false, nil)
	if err != nil || len(wantBindings) != 1 {
		return false
	}
	want := wantBindings[0]
	for _, cc := range cmds {
		for _, raw := range cc.Key {
			if parsed, err := parseBindingSpec(strings.TrimSpace(raw), ActionNone, false, nil); err == nil {
				for _, pb := range parsed {
					if pb.Prefix == want.Prefix && pb.Combo == want.Combo {
						return true
					}
				}
			}
		}
	}
	return false
}

// Save writes cfg atomically to path using a unique temp file + Sync + Rename,
// following symlinks so dotfile-managed configs stay linked.
func Save(path string, cfg Config) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	var sb strings.Builder
	enc := toml.NewEncoder(&sb)
	enc.Indent = ""
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	return writeFileAtomic(path, ".config-*.tmp", []byte(sb.String()), false)
}
