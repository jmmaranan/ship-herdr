package config

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
)

// Action identifies every bindable TUI command, matching herdr-tui's KeybindAction set.
type Action int

const (
	ActionNone Action = iota
	ActionHelp
	ActionCommandPalette
	ActionShipMenu
	ActionSettings
	ActionDetach
	ActionReloadConfig
	ActionOpenNotificationTarget
	ActionOpenBoard
	ActionOpenInbox
	ActionWorkspacePicker
	ActionFocusHerd
	ActionOpenNavigator
	ActionNewWorkspace
	ActionRenameWorkspace
	ActionCloseWorkspace
	ActionPreviousWorkspace
	ActionNextWorkspace
	ActionSwitchWorkspace
	ActionPreviousAgent
	ActionNextAgent
	ActionFocusAgent
	ActionNewTab
	ActionRenameTab
	ActionPreviousTab
	ActionNextTab
	ActionMoveTabPrevious
	ActionMoveTabNext
	ActionSwitchTab
	ActionCloseTab
	ActionRenamePane
	ActionSplitVertical
	ActionSplitHorizontal
	ActionClosePane
	ActionBreakPane
	ActionMovePane
	ActionPaneMenu
	ActionCyclePaneLayout
	ActionFocusPaneLeft
	ActionFocusPaneDown
	ActionFocusPaneUp
	ActionFocusPaneRight
	ActionSwapPaneLeft
	ActionSwapPaneDown
	ActionSwapPaneUp
	ActionSwapPaneRight
	ActionCyclePaneNext
	ActionCyclePanePrevious
	ActionStackNext
	ActionStackPrev
	ActionLastPane
	ActionZoom
	ActionZenMode
	ActionToggleBroadcast
	ActionEnterResizeMode
	ActionResizePaneLeft
	ActionResizePaneDown
	ActionResizePaneUp
	ActionResizePaneRight
	ActionToggleSidebar
	ActionCycleSidebarGroup
	ActionCycleSidebarSort
	ActionToggleSidebarAttention
	ActionToggleFiles
	ActionToggleChanges
	ActionSwapPanels
	ActionRotatePanels
	ActionToggleSidebarPanelMode
	ActionToggleDrawerPanelMode
	ActionCopyMode
	ActionSearchScrollback
	ActionEditScrollback
	ActionClearPane
	ActionOpenMachines
	ActionOpenWorktrees
	ActionOpenLauncher
	ActionPasteImage
	ActionRunCommand
	ActionKeepToggle
	ActionTogglePinAgent
	ActionMarkUnread
	ActionRenameAgent
)

// KeyCombo is a normalized (Key, Rune, Modifiers) tuple.
type KeyCombo struct {
	Key  tcell.Key
	Rune rune
	Mod  tcell.ModMask
}

// Binding is a single parsed direct or prefix keybinding.
type Binding struct {
	Prefix bool
	Combo  KeyCombo
	Action Action
	Index  int // 0-based index for SwitchTab / SwitchWorkspace / FocusAgent
	Label  string
	Custom *CustomCommandConfig
}

// Keymap holds all resolved prefix keys, direct bindings, and prefix bindings.
type Keymap struct {
	Prefixes []KeyCombo
	PrefixLB string
	Direct   []Binding
	Prefix   []Binding
	ByAction map[Action][]string
}

// HelpEntry is a single row in the searchable keybind help & editor modal.
type HelpEntry struct {
	Keys     string
	Label    string
	Field    string
	Action   Action
	Indexed  bool
	IsPrefix bool
}

// ActionMeta describes a configurable keybind entry in KeysConfig.
type ActionMeta struct {
	Action   Action
	Field    string
	Group    string
	Label    string
	Indexed  bool
	IsPrefix bool
}

// KeyConflict identifies an existing binding that collides with a candidate keybind spec.
type KeyConflict struct {
	Field string
	Label string
	Spec  string
}

// HelpGroup groups help entries under a section header.
type HelpGroup struct {
	Title   string
	Entries []HelpEntry
}

// DefaultKeyBindings returns the default herdr-compatible keybinding strings.
func DefaultKeyBindings() KeysConfig {
	return KeysConfig{
		Prefix:                 []string{"ctrl+b"},
		Help:                   []string{"prefix+?"},
		CommandPalette:         []string{"prefix+ctrl+p"},
		ShipMenu:               []string{"prefix+space"},
		Settings:               []string{"prefix+s"},
		Detach:                 []string{"prefix+q"},
		ReloadConfig:           []string{"prefix+shift+r"},
		OpenNotificationTarget: []string{"prefix+o"},
		OpenBoard:              nil,
		ToggleBoard:            []string{"prefix+i"},
		OpenInbox:              []string{"prefix+shift+i"},
		ToggleSpaces:           []string{"prefix+w"},
		ToggleHerd:             []string{"prefix+a"},
		Goto:                   []string{"prefix+g"},
		NewWorkspace:           []string{"prefix+shift+n"},
		RenameWorkspace:        []string{"prefix+shift+w"},
		CloseWorkspace:         []string{"prefix+shift+d"},
		NewTab:                 []string{"prefix+c"},
		RenameTab:              []string{"prefix+shift+t"},
		PreviousTab:            []string{"prefix+p"},
		NextTab:                []string{"prefix+n"},
		SwitchTab:              []string{"prefix+1..9"},
		CloseTab:               []string{"prefix+shift+x"},
		RenamePane:             []string{"prefix+shift+p"},
		SplitVertical:          []string{"prefix+v"},
		SplitHorizontal:        []string{"prefix+minus"},
		ClosePane:              []string{"prefix+x"},
		BreakPane:              []string{"prefix+!"},
		MovePane:               []string{"prefix+shift+m"},
		PaneMenu:               []string{"prefix+."},
		CyclePaneLayout:        []string{"prefix+shift+e"},
		FocusPaneLeft:          []string{"prefix+h", "prefix+left"},
		FocusPaneDown:          []string{"prefix+j", "prefix+down"},
		FocusPaneUp:            []string{"prefix+k", "prefix+up"},
		FocusPaneRight:         []string{"prefix+l", "prefix+right"},
		SwapPaneLeft:           []string{"prefix+shift+h"},
		SwapPaneDown:           []string{"prefix+shift+j"},
		SwapPaneUp:             []string{"prefix+shift+k"},
		SwapPaneRight:          []string{"prefix+shift+l"},
		CyclePaneNext:          []string{"prefix+tab"},
		CyclePanePrevious:      []string{"prefix+shift+tab"},
		StackNext:              []string{"prefix+]", "prefix+}"},
		StackPrev:              []string{"prefix+{"},
		Zoom:                   []string{"prefix+z"},
		ZenMode:                []string{"prefix+shift+z"},
		ToggleBroadcast:        []string{"prefix+b"},
		ResizeMode:             []string{"prefix+r"},
		SidebarGroup:           []string{"prefix+shift+g"},
		SidebarSort:            []string{"prefix+shift+s"},
		SidebarAttentionFilter: []string{"prefix+shift+f"},
		ToggleFiles:            []string{"prefix+f"},
		ToggleChanges:          []string{"prefix+d"},
		SwapPanels:             []string{"prefix+shift+b"},
		RotatePanels:           []string{"prefix+shift+o"},
		CopyMode:               []string{"prefix+["},
		SearchScrollback:       []string{"prefix+/"},
		EditScrollback:         []string{"prefix+e"},
		OpenMachines:           []string{"prefix+m"},
		OpenWorktrees:          []string{"prefix+ctrl+w"},
		OpenLauncher:           []string{"prefix+shift+a", "prefix+t"},
		PasteImage:             []string{"prefix+shift+v"},
		RunCommand:             []string{"prefix+:"},
		KeepToggle:             []string{"prefix+ctrl+k"},
		TogglePinAgent:         []string{"prefix+*"},
		MarkUnread:             []string{"prefix+u"},
		RenameAgent:            []string{"prefix+ctrl+n"},
	}
}

// BuildKeymap compiles a KeysConfig into a runtime Keymap plus any parse diagnostics.
func BuildKeymap(cfg KeysConfig) (*Keymap, []string) {
	km := &Keymap{
		ByAction: make(map[Action][]string),
	}
	var diags []string

	// Parse prefix keys.
	var prefixLabels []string
	for _, raw := range cfg.Prefix {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		combo, err := ParseCombo(raw)
		if err != nil {
			diags = append(diags, fmt.Sprintf("keys.prefix %q: %v", raw, err))
			continue
		}
		km.Prefixes = append(km.Prefixes, combo)
		prefixLabels = append(prefixLabels, raw)
	}
	if len(km.Prefixes) == 0 {
		km.Prefixes = []KeyCombo{{Key: tcell.KeyCtrlB, Mod: tcell.ModCtrl}}
		prefixLabels = []string{"ctrl+b"}
	}
	km.PrefixLB = strings.Join(prefixLabels, " / ")

	addList := func(field string, action Action, specs []string, indexed bool) {
		for _, raw := range specs {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			parsed, err := parseBindingSpec(raw, action, indexed, nil)
			if err != nil {
				diags = append(diags, fmt.Sprintf("keys.%s %q: %v", field, raw, err))
				continue
			}
			km.ByAction[action] = append(km.ByAction[action], raw)
			for _, b := range parsed {
				if b.Prefix {
					km.Prefix = append(km.Prefix, b)
				} else {
					km.Direct = append(km.Direct, b)
				}
			}
		}
	}

	addList("help", ActionHelp, cfg.Help, false)
	addList("command_palette", ActionCommandPalette, cfg.CommandPalette, false)
	addList("ship_menu", ActionShipMenu, cfg.ShipMenu, false)
	addList("settings", ActionSettings, cfg.Settings, false)
	addList("detach", ActionDetach, cfg.Detach, false)
	addList("reload_config", ActionReloadConfig, cfg.ReloadConfig, false)
	addList("open_notification_target", ActionOpenNotificationTarget, cfg.OpenNotificationTarget, false)
	if len(cfg.ToggleBoard) > 0 {
		addList("toggle_board", ActionOpenBoard, cfg.ToggleBoard, false)
	} else if len(cfg.OpenBoard) > 0 {
		addList("open_board", ActionOpenBoard, cfg.OpenBoard, false)
	} else if len(cfg.OpenNotifications) > 0 {
		addList("open_notifications", ActionOpenBoard, cfg.OpenNotifications, false)
	}
	addList("open_inbox", ActionOpenInbox, cfg.OpenInbox, false)
	if len(cfg.ToggleSpaces) > 0 {
		addList("toggle_spaces", ActionWorkspacePicker, cfg.ToggleSpaces, false)
	} else if len(cfg.WorkspacePicker) > 0 {
		addList("workspace_picker", ActionWorkspacePicker, cfg.WorkspacePicker, false)
	}
	if len(cfg.ToggleHerd) > 0 {
		addList("toggle_herd", ActionFocusHerd, cfg.ToggleHerd, false)
	} else if len(cfg.FocusHerd) > 0 {
		addList("focus_herd", ActionFocusHerd, cfg.FocusHerd, false)
	}
	addList("goto", ActionOpenNavigator, cfg.Goto, false)
	addList("new_workspace", ActionNewWorkspace, cfg.NewWorkspace, false)
	addList("rename_workspace", ActionRenameWorkspace, cfg.RenameWorkspace, false)
	addList("close_workspace", ActionCloseWorkspace, cfg.CloseWorkspace, false)
	addList("previous_workspace", ActionPreviousWorkspace, cfg.PreviousWorkspace, false)
	addList("next_workspace", ActionNextWorkspace, cfg.NextWorkspace, false)
	addList("switch_workspace", ActionSwitchWorkspace, cfg.SwitchWorkspace, true)
	addList("previous_agent", ActionPreviousAgent, cfg.PreviousAgent, false)
	addList("next_agent", ActionNextAgent, cfg.NextAgent, false)
	addList("focus_agent", ActionFocusAgent, cfg.FocusAgent, true)
	addList("new_tab", ActionNewTab, cfg.NewTab, false)
	addList("rename_tab", ActionRenameTab, cfg.RenameTab, false)
	addList("previous_tab", ActionPreviousTab, cfg.PreviousTab, false)
	addList("next_tab", ActionNextTab, cfg.NextTab, false)
	addList("move_tab_previous", ActionMoveTabPrevious, cfg.MoveTabPrevious, false)
	addList("move_tab_next", ActionMoveTabNext, cfg.MoveTabNext, false)
	addList("switch_tab", ActionSwitchTab, cfg.SwitchTab, true)
	addList("close_tab", ActionCloseTab, cfg.CloseTab, false)
	addList("rename_pane", ActionRenamePane, cfg.RenamePane, false)
	addList("split_vertical", ActionSplitVertical, cfg.SplitVertical, false)
	addList("split_horizontal", ActionSplitHorizontal, cfg.SplitHorizontal, false)
	addList("close_pane", ActionClosePane, cfg.ClosePane, false)
	addList("break_pane", ActionBreakPane, cfg.BreakPane, false)
	addList("move_pane", ActionMovePane, cfg.MovePane, false)
	addList("pane_menu", ActionPaneMenu, cfg.PaneMenu, false)
	addList("cycle_pane_layout", ActionCyclePaneLayout, cfg.CyclePaneLayout, false)
	addList("focus_pane_left", ActionFocusPaneLeft, cfg.FocusPaneLeft, false)
	addList("focus_pane_down", ActionFocusPaneDown, cfg.FocusPaneDown, false)
	addList("focus_pane_up", ActionFocusPaneUp, cfg.FocusPaneUp, false)
	addList("focus_pane_right", ActionFocusPaneRight, cfg.FocusPaneRight, false)
	addList("swap_pane_left", ActionSwapPaneLeft, cfg.SwapPaneLeft, false)
	addList("swap_pane_down", ActionSwapPaneDown, cfg.SwapPaneDown, false)
	addList("swap_pane_up", ActionSwapPaneUp, cfg.SwapPaneUp, false)
	addList("swap_pane_right", ActionSwapPaneRight, cfg.SwapPaneRight, false)
	addList("cycle_pane_next", ActionCyclePaneNext, cfg.CyclePaneNext, false)
	addList("cycle_pane_previous", ActionCyclePanePrevious, cfg.CyclePanePrevious, false)
	addList("stack_next", ActionStackNext, cfg.StackNext, false)
	addList("stack_prev", ActionStackPrev, cfg.StackPrev, false)
	addList("last_pane", ActionLastPane, cfg.LastPane, false)
	addList("zoom", ActionZoom, cfg.Zoom, false)
	addList("zen_mode", ActionZenMode, cfg.ZenMode, false)
	addList("toggle_broadcast", ActionToggleBroadcast, cfg.ToggleBroadcast, false)
	addList("resize_mode", ActionEnterResizeMode, cfg.ResizeMode, false)
	addList("resize_pane_left", ActionResizePaneLeft, cfg.ResizePaneLeft, false)
	addList("resize_pane_down", ActionResizePaneDown, cfg.ResizePaneDown, false)
	addList("resize_pane_up", ActionResizePaneUp, cfg.ResizePaneUp, false)
	addList("resize_pane_right", ActionResizePaneRight, cfg.ResizePaneRight, false)
	addList("toggle_sidebar", ActionToggleSidebar, cfg.ToggleSidebar, false)
	addList("sidebar_group", ActionCycleSidebarGroup, cfg.SidebarGroup, false)
	addList("sidebar_sort", ActionCycleSidebarSort, cfg.SidebarSort, false)
	addList("sidebar_attention_filter", ActionToggleSidebarAttention, cfg.SidebarAttentionFilter, false)
	addList("toggle_files", ActionToggleFiles, cfg.ToggleFiles, false)
	addList("toggle_changes", ActionToggleChanges, cfg.ToggleChanges, false)
	addList("swap_panels", ActionSwapPanels, cfg.SwapPanels, false)
	addList("rotate_panels", ActionRotatePanels, cfg.RotatePanels, false)
	addList("sidebar_panel_mode", ActionToggleSidebarPanelMode, cfg.SidebarPanelMode, false)
	addList("drawer_panel_mode", ActionToggleDrawerPanelMode, cfg.DrawerPanelMode, false)
	addList("copy_mode", ActionCopyMode, cfg.CopyMode, false)
	addList("search_scrollback", ActionSearchScrollback, cfg.SearchScrollback, false)
	addList("edit_scrollback", ActionEditScrollback, cfg.EditScrollback, false)
	addList("clear_pane", ActionClearPane, cfg.ClearPane, false)
	addList("open_machines", ActionOpenMachines, cfg.OpenMachines, false)
	addList("open_worktrees", ActionOpenWorktrees, cfg.OpenWorktrees, false)
	addList("open_launcher", ActionOpenLauncher, cfg.OpenLauncher, false)
	addList("paste_image", ActionPasteImage, cfg.PasteImage, false)
	addList("run_command", ActionRunCommand, cfg.RunCommand, false)
	addList("keep_toggle", ActionKeepToggle, cfg.KeepToggle, false)
	addList("toggle_pin_agent", ActionTogglePinAgent, cfg.TogglePinAgent, false)
	addList("mark_unread", ActionMarkUnread, cfg.MarkUnread, false)
	addList("rename_agent", ActionRenameAgent, cfg.RenameAgent, false)

	for i := range cfg.Commands {
		cc := cfg.Commands[i]
		for _, raw := range cc.Key {
			parsed, err := parseBindingSpec(strings.TrimSpace(raw), ActionNone, false, &cc)
			if err != nil {
				diags = append(diags, fmt.Sprintf("keys.command %q: %v", raw, err))
				continue
			}
			for _, b := range parsed {
				if b.Prefix {
					km.Prefix = append(km.Prefix, b)
				} else {
					km.Direct = append(km.Direct, b)
				}
			}
		}
	}

	return km, diags
}

func parseBindingSpec(raw string, action Action, indexed bool, custom *CustomCommandConfig) ([]Binding, error) {
	isPrefix := false
	spec := raw
	if strings.HasPrefix(strings.ToLower(spec), "prefix+") {
		isPrefix = true
		spec = spec[len("prefix+"):]
	}
	if indexed && strings.HasSuffix(spec, "1..9") {
		base := strings.TrimSuffix(spec, "1..9")
		out := make([]Binding, 0, 9)
		for d := 1; d <= 9; d++ {
			c, err := ParseCombo(fmt.Sprintf("%s%d", base, d))
			if err != nil {
				return nil, err
			}
			out = append(out, Binding{
				Prefix: isPrefix,
				Combo:  c,
				Action: action,
				Index:  d - 1,
				Label:  raw,
				Custom: custom,
			})
		}
		return out, nil
	}
	combo, err := ParseCombo(spec)
	if err != nil {
		return nil, err
	}
	idx := 0
	if indexed && combo.Key == tcell.KeyRune && combo.Rune >= '1' && combo.Rune <= '9' {
		idx = int(combo.Rune - '1')
	}
	return []Binding{{
		Prefix: isPrefix,
		Combo:  combo,
		Action: action,
		Index:  idx,
		Label:  raw,
		Custom: custom,
	}}, nil
}

// ParseCombo parses a key combination string such as "ctrl+b", "shift+tab", "alt+h", "?", "minus", "[".
func ParseCombo(raw string) (KeyCombo, error) {
	if raw == "" {
		return KeyCombo{}, fmt.Errorf("empty key combo")
	}
	// Special-case literal "+" key.
	if raw == "+" || strings.EqualFold(raw, "plus") {
		return KeyCombo{Key: tcell.KeyRune, Rune: '+'}, nil
	}
	var parts []string
	if strings.HasSuffix(raw, "++") {
		prefix := strings.TrimSuffix(raw, "++")
		if prefix != "" {
			parts = strings.Split(prefix, "+")
		}
		parts = append(parts, "plus")
	} else {
		parts = strings.Split(raw, "+")
	}

	var mod tcell.ModMask
	for i := 0; i < len(parts)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(parts[i])) {
		case "ctrl", "control":
			mod |= tcell.ModCtrl
		case "alt", "option", "meta":
			mod |= tcell.ModAlt
		case "shift":
			mod |= tcell.ModShift
		case "super", "cmd":
			mod |= tcell.ModMeta
		default:
			return KeyCombo{}, fmt.Errorf("unknown modifier %q", parts[i])
		}
	}

	keyPart := strings.TrimSpace(parts[len(parts)-1])
	lower := strings.ToLower(keyPart)
	switch lower {
	case "enter", "return":
		return KeyCombo{Key: tcell.KeyEnter, Mod: mod}, nil
	case "tab":
		if mod&tcell.ModShift != 0 {
			return KeyCombo{Key: tcell.KeyBacktab, Mod: mod &^ tcell.ModShift}, nil
		}
		return KeyCombo{Key: tcell.KeyTab, Mod: mod}, nil
	case "backtab":
		return KeyCombo{Key: tcell.KeyBacktab, Mod: mod}, nil
	case "esc", "escape":
		return KeyCombo{Key: tcell.KeyEscape, Mod: mod}, nil
	case "space":
		if mod&tcell.ModCtrl != 0 {
			return KeyCombo{Key: tcell.KeyCtrlSpace, Mod: mod}, nil
		}
		return KeyCombo{Key: tcell.KeyRune, Rune: ' ', Mod: mod}, nil
	case "backspace", "bs":
		return KeyCombo{Key: tcell.KeyBackspace2, Mod: mod}, nil
	case "left":
		return KeyCombo{Key: tcell.KeyLeft, Mod: mod}, nil
	case "right":
		return KeyCombo{Key: tcell.KeyRight, Mod: mod}, nil
	case "up":
		return KeyCombo{Key: tcell.KeyUp, Mod: mod}, nil
	case "down":
		return KeyCombo{Key: tcell.KeyDown, Mod: mod}, nil
	case "home":
		return KeyCombo{Key: tcell.KeyHome, Mod: mod}, nil
	case "end":
		return KeyCombo{Key: tcell.KeyEnd, Mod: mod}, nil
	case "pgup", "pageup":
		return KeyCombo{Key: tcell.KeyPgUp, Mod: mod}, nil
	case "pgdn", "pagedown":
		return KeyCombo{Key: tcell.KeyPgDn, Mod: mod}, nil
	case "minus":
		return KeyCombo{Key: tcell.KeyRune, Rune: '-', Mod: mod}, nil
	case "plus":
		return KeyCombo{Key: tcell.KeyRune, Rune: '+', Mod: mod}, nil
	case "f1":
		return KeyCombo{Key: tcell.KeyF1, Mod: mod}, nil
	case "f2":
		return KeyCombo{Key: tcell.KeyF2, Mod: mod}, nil
	case "f3":
		return KeyCombo{Key: tcell.KeyF3, Mod: mod}, nil
	case "f4":
		return KeyCombo{Key: tcell.KeyF4, Mod: mod}, nil
	case "f5":
		return KeyCombo{Key: tcell.KeyF5, Mod: mod}, nil
	case "f6":
		return KeyCombo{Key: tcell.KeyF6, Mod: mod}, nil
	case "f7":
		return KeyCombo{Key: tcell.KeyF7, Mod: mod}, nil
	case "f8":
		return KeyCombo{Key: tcell.KeyF8, Mod: mod}, nil
	case "f9":
		return KeyCombo{Key: tcell.KeyF9, Mod: mod}, nil
	case "f10":
		return KeyCombo{Key: tcell.KeyF10, Mod: mod}, nil
	case "f11":
		return KeyCombo{Key: tcell.KeyF11, Mod: mod}, nil
	case "f12":
		return KeyCombo{Key: tcell.KeyF12, Mod: mod}, nil
	}

	runes := []rune(keyPart)
	if len(runes) != 1 {
		return KeyCombo{}, fmt.Errorf("unknown key %q", keyPart)
	}
	r := runes[0]
	if mod&tcell.ModCtrl != 0 {
		lr := unicode.ToLower(r)
		if lr >= 'a' && lr <= 'z' {
			return KeyCombo{Key: tcell.KeyCtrlA + tcell.Key(lr-'a'), Mod: mod}, nil
		}
		switch r {
		case '[':
			return KeyCombo{Key: tcell.KeyCtrlLeftSq, Mod: mod}, nil
		case '\\':
			return KeyCombo{Key: tcell.KeyCtrlBackslash, Mod: mod}, nil
		case ']':
			return KeyCombo{Key: tcell.KeyCtrlRightSq, Mod: mod}, nil
		case '^':
			return KeyCombo{Key: tcell.KeyCtrlCarat, Mod: mod}, nil
		case '_':
			return KeyCombo{Key: tcell.KeyCtrlUnderscore, Mod: mod}, nil
		}
	}
	if mod&tcell.ModShift != 0 && unicode.IsLetter(r) {
		r = unicode.ToUpper(r)
		mod &^= tcell.ModShift
	}
	return KeyCombo{Key: tcell.KeyRune, Rune: r, Mod: mod}, nil
}

// MatchEvent compares a KeyCombo against an incoming tcell.EventKey.
func (c KeyCombo) MatchEvent(ev *tcell.EventKey) bool {
	if ev == nil {
		return false
	}
	evMod := ev.Modifiers()
	evKey := ev.Key()
	evRune := ev.Rune()

	// Normalize tcell's Backspace / Backspace2 equivalence.
	if c.Key == tcell.KeyBackspace2 && evKey == tcell.KeyBackspace {
		evKey = tcell.KeyBackspace2
	}
	// Normalize Ctrl+letter keys (tcell sets KeyCtrlA..Z and ModCtrl).
	if c.Key >= tcell.KeyCtrlA && c.Key <= tcell.KeyCtrlZ {
		return evKey == c.Key && (evMod&^tcell.ModShift) == (c.Mod&^tcell.ModShift)
	}
	if c.Key == tcell.KeyBacktab {
		return evKey == tcell.KeyBacktab && (evMod&^tcell.ModShift) == (c.Mod&^tcell.ModShift)
	}
	if c.Key == tcell.KeyRune {
		if evKey != tcell.KeyRune {
			return false
		}
		// Terminals often deliver shifted punctuation ('?', ':', 'N') with or without ModShift.
		return evRune == c.Rune && (evMod&^tcell.ModShift) == (c.Mod&^tcell.ModShift)
	}
	return evKey == c.Key && evMod == c.Mod
}

// MatchesPrefix returns true if ev triggers prefix mode.
func (km *Keymap) MatchesPrefix(ev *tcell.EventKey) bool {
	for _, p := range km.Prefixes {
		if p.MatchEvent(ev) {
			return true
		}
	}
	return false
}

// MatchDirect finds a direct-mode binding matching ev.
func (km *Keymap) MatchDirect(ev *tcell.EventKey) (Binding, bool) {
	for _, b := range km.Direct {
		if b.Combo.MatchEvent(ev) {
			return b, true
		}
	}
	return Binding{}, false
}

// MatchPrefix finds a prefix-mode binding matching ev.
func (km *Keymap) MatchPrefix(ev *tcell.EventKey) (Binding, bool) {
	for _, b := range km.Prefix {
		if b.Combo.MatchEvent(ev) {
			return b, true
		}
	}
	return Binding{}, false
}

// ActionCatalog returns the ordered catalog of all configurable actions for the
// keybind editor and Command Palette.
func ActionCatalog() []ActionMeta {
	return []ActionMeta{
		// Global
		{Field: "prefix", Group: "global", Label: "prefix key", IsPrefix: true},
		{Action: ActionCommandPalette, Field: "command_palette", Group: "global", Label: "command palette"},
		{Action: ActionShipMenu, Field: "ship_menu", Group: "global", Label: "ship quick menu"},
		{Action: ActionHelp, Field: "help", Group: "global", Label: "keybindings & editor"},
		{Action: ActionSettings, Field: "settings", Group: "global", Label: "settings"},
		{Action: ActionDetach, Field: "detach", Group: "global", Label: "detach (terminals keep running)"},
		{Action: ActionReloadConfig, Field: "reload_config", Group: "global", Label: "reload config"},
		{Action: ActionOpenNotificationTarget, Field: "open_notification_target", Group: "global", Label: "jump to latest notification"},
		{Action: ActionOpenBoard, Field: "toggle_board", Group: "global", Label: "toggle agent board (kanban)"},
		{Action: ActionOpenInbox, Field: "open_inbox", Group: "global", Label: "queued messages / pane inbox"},
		{Action: ActionOpenMachines, Field: "open_machines", Group: "global", Label: "machines (local & SSH)"},
		{Action: ActionOpenWorktrees, Field: "open_worktrees", Group: "global", Label: "git worktrees"},
		{Action: ActionOpenLauncher, Field: "open_launcher", Group: "global", Label: "quick agent & template launcher"},
		{Action: ActionPasteImage, Field: "paste_image", Group: "global", Label: "paste clipboard image path"},
		{Action: ActionRunCommand, Field: "run_command", Group: "global", Label: "run custom command in split"},

		// Workspaces & Tabs
		{Action: ActionOpenNavigator, Field: "goto", Group: "workspaces & tabs", Label: "fuzzy session navigator"},
		{Action: ActionNewWorkspace, Field: "new_workspace", Group: "workspaces & tabs", Label: "new workspace"},
		{Action: ActionRenameWorkspace, Field: "rename_workspace", Group: "workspaces & tabs", Label: "rename workspace"},
		{Action: ActionCloseWorkspace, Field: "close_workspace", Group: "workspaces & tabs", Label: "close workspace"},
		{Action: ActionPreviousWorkspace, Field: "previous_workspace", Group: "workspaces & tabs", Label: "previous workspace"},
		{Action: ActionNextWorkspace, Field: "next_workspace", Group: "workspaces & tabs", Label: "next workspace"},
		{Action: ActionSwitchWorkspace, Field: "switch_workspace", Group: "workspaces & tabs", Label: "switch workspace 1-9", Indexed: true},
		{Action: ActionNewTab, Field: "new_tab", Group: "workspaces & tabs", Label: "new tab"},
		{Action: ActionRenameTab, Field: "rename_tab", Group: "workspaces & tabs", Label: "rename tab"},
		{Action: ActionPreviousTab, Field: "previous_tab", Group: "workspaces & tabs", Label: "previous tab"},
		{Action: ActionNextTab, Field: "next_tab", Group: "workspaces & tabs", Label: "next tab"},
		{Action: ActionMoveTabPrevious, Field: "move_tab_previous", Group: "workspaces & tabs", Label: "move tab left"},
		{Action: ActionMoveTabNext, Field: "move_tab_next", Group: "workspaces & tabs", Label: "move tab right"},
		{Action: ActionSwitchTab, Field: "switch_tab", Group: "workspaces & tabs", Label: "switch tab 1-9", Indexed: true},
		{Action: ActionCloseTab, Field: "close_tab", Group: "workspaces & tabs", Label: "close tab"},

		// Panes & Sidebar
		{Action: ActionSplitVertical, Field: "split_vertical", Group: "panes & sidebar", Label: "split vertical (side by side)"},
		{Action: ActionSplitHorizontal, Field: "split_horizontal", Group: "panes & sidebar", Label: "split horizontal (stacked)"},
		{Action: ActionClosePane, Field: "close_pane", Group: "panes & sidebar", Label: "close pane"},
		{Action: ActionBreakPane, Field: "break_pane", Group: "panes & sidebar", Label: "break pane into new tab"},
		{Action: ActionMovePane, Field: "move_pane", Group: "panes & sidebar", Label: "move pane to tab / workspace"},
		{Action: ActionPaneMenu, Field: "pane_menu", Group: "panes & sidebar", Label: "pane / dock menu (⋮)"},
		{Action: ActionCyclePaneLayout, Field: "cycle_pane_layout", Group: "panes & sidebar", Label: "cycle pane layout presets"},
		{Action: ActionRenamePane, Field: "rename_pane", Group: "panes & sidebar", Label: "rename pane"},
		{Action: ActionFocusPaneLeft, Field: "focus_pane_left", Group: "panes & sidebar", Label: "focus pane left"},
		{Action: ActionFocusPaneDown, Field: "focus_pane_down", Group: "panes & sidebar", Label: "focus pane down"},
		{Action: ActionFocusPaneUp, Field: "focus_pane_up", Group: "panes & sidebar", Label: "focus pane up"},
		{Action: ActionFocusPaneRight, Field: "focus_pane_right", Group: "panes & sidebar", Label: "focus pane right"},
		{Action: ActionSwapPaneLeft, Field: "swap_pane_left", Group: "panes & sidebar", Label: "swap pane left"},
		{Action: ActionSwapPaneDown, Field: "swap_pane_down", Group: "panes & sidebar", Label: "swap pane down"},
		{Action: ActionSwapPaneUp, Field: "swap_pane_up", Group: "panes & sidebar", Label: "swap pane up"},
		{Action: ActionSwapPaneRight, Field: "swap_pane_right", Group: "panes & sidebar", Label: "swap pane right"},
		{Action: ActionCyclePaneNext, Field: "cycle_pane_next", Group: "panes & sidebar", Label: "cycle pane next"},
		{Action: ActionCyclePanePrevious, Field: "cycle_pane_previous", Group: "panes & sidebar", Label: "cycle pane previous"},
		{Action: ActionStackNext, Field: "stack_next", Group: "panes & sidebar", Label: "next tab in stack / dock"},
		{Action: ActionStackPrev, Field: "stack_prev", Group: "panes & sidebar", Label: "previous tab in stack / dock"},
		{Action: ActionLastPane, Field: "last_pane", Group: "panes & sidebar", Label: "jump to last pane"},
		{Action: ActionZoom, Field: "zoom", Group: "panes & sidebar", Label: "zoom / unzoom pane or focused panel"},
		{Action: ActionZenMode, Field: "zen_mode", Group: "panes & sidebar", Label: "zen mode (focus terminal only)"},
		{Action: ActionToggleBroadcast, Field: "toggle_broadcast", Group: "panes & sidebar", Label: "toggle broadcast / sync tab panes"},
		{Action: ActionEnterResizeMode, Field: "resize_mode", Group: "panes & sidebar", Label: "interactive resize mode"},
		{Action: ActionWorkspacePicker, Field: "toggle_spaces", Group: "panes & sidebar", Label: "focus / toggle Spaces panel"},
		{Action: ActionFocusHerd, Field: "toggle_herd", Group: "panes & sidebar", Label: "focus / toggle Herd (agents) panel"},
		{Action: ActionCycleSidebarGroup, Field: "sidebar_group", Group: "panes & sidebar", Label: "cycle sidebar grouping"},
		{Action: ActionCycleSidebarSort, Field: "sidebar_sort", Group: "panes & sidebar", Label: "cycle sidebar sort & order"},
		{Action: ActionToggleSidebarAttention, Field: "sidebar_attention_filter", Group: "panes & sidebar", Label: "toggle attention-only filter"},
		{Action: ActionToggleFiles, Field: "toggle_files", Group: "panes & sidebar", Label: "focus / toggle Files panel"},
		{Action: ActionToggleChanges, Field: "toggle_changes", Group: "panes & sidebar", Label: "focus / toggle Changes panel"},
		{Action: ActionSwapPanels, Field: "swap_panels", Group: "panes & sidebar", Label: "swap left/right (or top/bottom) panels"},
		{Action: ActionRotatePanels, Field: "rotate_panels", Group: "panes & sidebar", Label: "rotate panel orientation (auto/horiz/vert)"},
		{Action: ActionToggleSidebarPanelMode, Field: "sidebar_panel_mode", Group: "panes & sidebar", Label: "toggle Spaces/Herd split or tabbed"},
		{Action: ActionToggleDrawerPanelMode, Field: "drawer_panel_mode", Group: "panes & sidebar", Label: "toggle Files/Changes split or tabbed"},
		{Action: ActionPreviousAgent, Field: "previous_agent", Group: "panes & sidebar", Label: "previous agent"},
		{Action: ActionNextAgent, Field: "next_agent", Group: "panes & sidebar", Label: "next agent"},
		{Action: ActionCopyMode, Field: "copy_mode", Group: "panes & sidebar", Label: "vim copy mode"},
		{Action: ActionSearchScrollback, Field: "search_scrollback", Group: "panes & sidebar", Label: "search scrollback (copy mode)"},
		{Action: ActionEditScrollback, Field: "edit_scrollback", Group: "panes & sidebar", Label: "open scrollback in $EDITOR"},
		{Action: ActionClearPane, Field: "clear_pane", Group: "panes & sidebar", Label: "clear focused pane"},
		{Action: ActionKeepToggle, Field: "keep_toggle", Group: "panes & sidebar", Label: "toggle keep-alive on loss"},
		{Action: ActionTogglePinAgent, Field: "toggle_pin_agent", Group: "panes & sidebar", Label: "pin / unpin agent (herdr.pinned)"},
		{Action: ActionMarkUnread, Field: "mark_unread", Group: "panes & sidebar", Label: "toggle agent read / unread (herdr.seen)"},
		{Action: ActionRenameAgent, Field: "rename_agent", Group: "panes & sidebar", Label: "rename agent (ship.name)"},
	}
}

func actionSpecsPtr(keys *KeysConfig, field string) *[]string {
	switch field {
	case "prefix":
		return &keys.Prefix
	case "help":
		return &keys.Help
	case "command_palette":
		return &keys.CommandPalette
	case "ship_menu":
		return &keys.ShipMenu
	case "settings":
		return &keys.Settings
	case "detach":
		return &keys.Detach
	case "reload_config":
		return &keys.ReloadConfig
	case "open_notification_target":
		return &keys.OpenNotificationTarget
	case "toggle_board", "open_board", "open_notifications":
		return &keys.ToggleBoard
	case "open_inbox":
		return &keys.OpenInbox
	case "toggle_spaces", "workspace_picker":
		return &keys.ToggleSpaces
	case "toggle_herd", "focus_herd":
		return &keys.ToggleHerd
	case "goto":
		return &keys.Goto
	case "new_workspace":
		return &keys.NewWorkspace
	case "rename_workspace":
		return &keys.RenameWorkspace
	case "close_workspace":
		return &keys.CloseWorkspace
	case "previous_workspace":
		return &keys.PreviousWorkspace
	case "next_workspace":
		return &keys.NextWorkspace
	case "switch_workspace":
		return &keys.SwitchWorkspace
	case "previous_agent":
		return &keys.PreviousAgent
	case "next_agent":
		return &keys.NextAgent
	case "focus_agent":
		return &keys.FocusAgent
	case "new_tab":
		return &keys.NewTab
	case "rename_tab":
		return &keys.RenameTab
	case "previous_tab":
		return &keys.PreviousTab
	case "next_tab":
		return &keys.NextTab
	case "move_tab_previous":
		return &keys.MoveTabPrevious
	case "move_tab_next":
		return &keys.MoveTabNext
	case "switch_tab":
		return &keys.SwitchTab
	case "close_tab":
		return &keys.CloseTab
	case "rename_pane":
		return &keys.RenamePane
	case "split_vertical":
		return &keys.SplitVertical
	case "split_horizontal":
		return &keys.SplitHorizontal
	case "close_pane":
		return &keys.ClosePane
	case "break_pane":
		return &keys.BreakPane
	case "move_pane":
		return &keys.MovePane
	case "pane_menu":
		return &keys.PaneMenu
	case "cycle_pane_layout":
		return &keys.CyclePaneLayout
	case "focus_pane_left":
		return &keys.FocusPaneLeft
	case "focus_pane_down":
		return &keys.FocusPaneDown
	case "focus_pane_up":
		return &keys.FocusPaneUp
	case "focus_pane_right":
		return &keys.FocusPaneRight
	case "swap_pane_left":
		return &keys.SwapPaneLeft
	case "swap_pane_down":
		return &keys.SwapPaneDown
	case "swap_pane_up":
		return &keys.SwapPaneUp
	case "swap_pane_right":
		return &keys.SwapPaneRight
	case "cycle_pane_next":
		return &keys.CyclePaneNext
	case "cycle_pane_previous":
		return &keys.CyclePanePrevious
	case "stack_next":
		return &keys.StackNext
	case "stack_prev":
		return &keys.StackPrev
	case "last_pane":
		return &keys.LastPane
	case "zoom":
		return &keys.Zoom
	case "zen_mode":
		return &keys.ZenMode
	case "toggle_broadcast":
		return &keys.ToggleBroadcast
	case "resize_mode":
		return &keys.ResizeMode
	case "resize_pane_left":
		return &keys.ResizePaneLeft
	case "resize_pane_down":
		return &keys.ResizePaneDown
	case "resize_pane_up":
		return &keys.ResizePaneUp
	case "resize_pane_right":
		return &keys.ResizePaneRight
	case "toggle_sidebar":
		return &keys.ToggleSidebar
	case "sidebar_group":
		return &keys.SidebarGroup
	case "sidebar_sort":
		return &keys.SidebarSort
	case "sidebar_attention_filter":
		return &keys.SidebarAttentionFilter
	case "toggle_files":
		return &keys.ToggleFiles
	case "toggle_changes":
		return &keys.ToggleChanges
	case "swap_panels":
		return &keys.SwapPanels
	case "rotate_panels":
		return &keys.RotatePanels
	case "sidebar_panel_mode":
		return &keys.SidebarPanelMode
	case "drawer_panel_mode":
		return &keys.DrawerPanelMode
	case "copy_mode":
		return &keys.CopyMode
	case "search_scrollback":
		return &keys.SearchScrollback
	case "edit_scrollback":
		return &keys.EditScrollback
	case "clear_pane":
		return &keys.ClearPane
	case "open_machines":
		return &keys.OpenMachines
	case "open_worktrees":
		return &keys.OpenWorktrees
	case "open_launcher", "open_templates":
		return &keys.OpenLauncher
	case "paste_image":
		return &keys.PasteImage
	case "run_command":
		return &keys.RunCommand
	case "keep_toggle":
		return &keys.KeepToggle
	case "toggle_pin_agent":
		return &keys.TogglePinAgent
	case "mark_unread":
		return &keys.MarkUnread
	case "rename_agent":
		return &keys.RenameAgent
	default:
		return nil
	}
}

// GetActionSpecs returns a copy of the configured binding specs for field.
func GetActionSpecs(keys KeysConfig, field string) []string {
	ptr := actionSpecsPtr(&keys, field)
	if ptr == nil || len(*ptr) == 0 {
		return nil
	}
	return append([]string(nil), (*ptr)...)
}

// SetActionSpecs updates field on keys to specs.
func SetActionSpecs(keys *KeysConfig, field string, specs []string) bool {
	if keys == nil {
		return false
	}
	ptr := actionSpecsPtr(keys, field)
	if ptr == nil {
		return false
	}
	if len(specs) == 0 {
		*ptr = nil
	} else {
		*ptr = append([]string(nil), specs...)
	}
	return true
}

// DefaultActionSpecs returns the default binding specs for field.
func DefaultActionSpecs(field string) []string {
	return GetActionSpecs(DefaultKeyBindings(), field)
}

// FormatEventCombo encodes a live tcell.EventKey into a canonical config keybind spec
// (round-tripping cleanly with ParseCombo / MatchEvent).
func FormatEventCombo(ev *tcell.EventKey, prefix bool) (string, bool) {
	if ev == nil {
		return "", false
	}
	k := ev.Key()
	mod := ev.Modifiers()
	if k == tcell.KeyEscape {
		return "", false
	}

	var mods []string
	var base string

	addMods := func(m tcell.ModMask) {
		if m&tcell.ModCtrl != 0 {
			mods = append(mods, "ctrl")
		}
		if m&tcell.ModAlt != 0 {
			mods = append(mods, "alt")
		}
		if m&tcell.ModShift != 0 {
			mods = append(mods, "shift")
		}
		if m&tcell.ModMeta != 0 {
			mods = append(mods, "super")
		}
	}

	// Check special keys before KeyCtrlA..Z because KeyTab==KeyCtrlI, KeyEnter==KeyCtrlM, KeyBackspace==KeyCtrlH.
	switch k {
	case tcell.KeyTab:
		addMods(mod &^ tcell.ModCtrl)
		base = "tab"
	case tcell.KeyBacktab:
		addMods((mod &^ tcell.ModCtrl) | tcell.ModShift)
		base = "tab"
	case tcell.KeyEnter:
		addMods(mod &^ tcell.ModCtrl)
		base = "enter"
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		addMods(mod &^ tcell.ModCtrl)
		base = "backspace"
	case tcell.KeyLeft:
		addMods(mod)
		base = "left"
	case tcell.KeyRight:
		addMods(mod)
		base = "right"
	case tcell.KeyUp:
		addMods(mod)
		base = "up"
	case tcell.KeyDown:
		addMods(mod)
		base = "down"
	case tcell.KeyHome:
		addMods(mod)
		base = "home"
	case tcell.KeyEnd:
		addMods(mod)
		base = "end"
	case tcell.KeyPgUp:
		addMods(mod)
		base = "pgup"
	case tcell.KeyPgDn:
		addMods(mod)
		base = "pgdn"
	case tcell.KeyCtrlSpace:
		addMods(mod | tcell.ModCtrl)
		base = "space"
	case tcell.KeyCtrlLeftSq:
		addMods(mod | tcell.ModCtrl)
		base = "["
	case tcell.KeyCtrlBackslash:
		addMods(mod | tcell.ModCtrl)
		base = "\\"
	case tcell.KeyCtrlRightSq:
		addMods(mod | tcell.ModCtrl)
		base = "]"
	case tcell.KeyCtrlCarat:
		addMods(mod | tcell.ModCtrl)
		base = "^"
	case tcell.KeyCtrlUnderscore:
		addMods(mod | tcell.ModCtrl)
		base = "_"
	case tcell.KeyF1, tcell.KeyF2, tcell.KeyF3, tcell.KeyF4, tcell.KeyF5, tcell.KeyF6,
		tcell.KeyF7, tcell.KeyF8, tcell.KeyF9, tcell.KeyF10, tcell.KeyF11, tcell.KeyF12:
		addMods(mod)
		base = fmt.Sprintf("f%d", int(k-tcell.KeyF1)+1)
	case tcell.KeyRune:
		r := ev.Rune()
		if r == 0 {
			return "", false
		}
		if unicode.IsLetter(r) {
			if unicode.IsUpper(r) {
				mod |= tcell.ModShift
				r = unicode.ToLower(r)
			}
			addMods(mod)
			base = string(r)
		} else {
			// Shifted punctuation (e.g. '?', ':', '*') matches on literal rune without shift.
			addMods(mod &^ tcell.ModShift)
			switch r {
			case ' ':
				base = "space"
			case '-':
				base = "minus"
			case '+':
				base = "plus"
			default:
				base = string(r)
			}
		}
	default:
		if k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ {
			addMods((mod &^ tcell.ModShift) | tcell.ModCtrl)
			base = string(rune('a' + int(k-tcell.KeyCtrlA)))
		} else {
			return "", false
		}
	}

	combo := base
	if len(mods) > 0 {
		combo = strings.Join(mods, "+") + "+" + base
	}
	if prefix {
		return "prefix+" + combo, true
	}
	return combo, true
}

// FindKeyConflicts reports any other configured actions whose binding collides with candidateSpec.
func FindKeyConflicts(keys KeysConfig, targetField, candidateSpec string) []KeyConflict {
	candBindings, err := parseBindingSpec(strings.TrimSpace(candidateSpec), ActionNone, false, nil)
	if err != nil || len(candBindings) == 0 {
		return nil
	}
	var out []KeyConflict
	for _, meta := range ActionCatalog() {
		if meta.Field == targetField || meta.IsPrefix {
			continue
		}
		for _, raw := range GetActionSpecs(keys, meta.Field) {
			existing, err := parseBindingSpec(strings.TrimSpace(raw), meta.Action, meta.Indexed, nil)
			if err != nil {
				continue
			}
			matched := false
			for _, cb := range candBindings {
				for _, eb := range existing {
					if cb.Prefix == eb.Prefix && cb.Combo == eb.Combo {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if matched {
				out = append(out, KeyConflict{Field: meta.Field, Label: meta.Label, Spec: raw})
				break
			}
		}
	}
	return out
}

// RemoveKeyConflicts strips colliding specs from other fields when overriding a conflict,
// preserving any non-colliding secondary bindings on those actions.
func RemoveKeyConflicts(keys *KeysConfig, targetField, candidateSpec string) {
	candBindings, err := parseBindingSpec(strings.TrimSpace(candidateSpec), ActionNone, false, nil)
	if err != nil || len(candBindings) == 0 {
		return
	}
	for _, meta := range ActionCatalog() {
		if meta.Field == targetField || meta.IsPrefix {
			continue
		}
		specs := GetActionSpecs(*keys, meta.Field)
		if len(specs) == 0 {
			continue
		}
		var kept []string
		changed := false
		for _, raw := range specs {
			existing, err := parseBindingSpec(strings.TrimSpace(raw), meta.Action, meta.Indexed, nil)
			if err != nil {
				kept = append(kept, raw)
				continue
			}
			collides := false
			for _, cb := range candBindings {
				for _, eb := range existing {
					if cb.Prefix == eb.Prefix && cb.Combo == eb.Combo {
						collides = true
						break
					}
				}
				if collides {
					break
				}
			}
			if collides {
				changed = true
			} else {
				kept = append(kept, raw)
			}
		}
		if changed {
			SetActionSpecs(keys, meta.Field, kept)
		}
	}
}

// HelpGroups returns organized help groups for the searchable Keybinds modal (`prefix+?`).
func (km *Keymap) HelpGroups() []HelpGroup {
	lbl := func(m ActionMeta) string {
		if m.IsPrefix {
			return km.PrefixLB
		}
		ls := km.ByAction[m.Action]
		if len(ls) == 0 {
			return "unset"
		}
		return strings.Join(ls, " / ")
	}
	var groups []HelpGroup
	idxByTitle := make(map[string]int)
	for _, m := range ActionCatalog() {
		gi, ok := idxByTitle[m.Group]
		if !ok {
			gi = len(groups)
			idxByTitle[m.Group] = gi
			groups = append(groups, HelpGroup{Title: m.Group})
		}
		groups[gi].Entries = append(groups[gi].Entries, HelpEntry{
			Keys:     lbl(m),
			Label:    m.Label,
			Field:    m.Field,
			Action:   m.Action,
			Indexed:  m.Indexed,
			IsPrefix: m.IsPrefix,
		})
	}
	return groups
}

// FilterHelpGroups returns help groups filtered case-insensitively by query.
func FilterHelpGroups(groups []HelpGroup, query string) []HelpGroup {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return groups
	}
	var out []HelpGroup
	for _, g := range groups {
		var matched []HelpEntry
		for _, e := range g.Entries {
			if strings.Contains(strings.ToLower(e.Keys), q) || strings.Contains(strings.ToLower(e.Label), q) {
				matched = append(matched, e)
			}
		}
		if len(matched) > 0 {
			out = append(out, HelpGroup{Title: g.Title, Entries: matched})
		}
	}
	return out
}
