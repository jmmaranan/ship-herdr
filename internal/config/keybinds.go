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
	ActionSettings
	ActionDetach
	ActionReloadConfig
	ActionOpenNotificationTarget
	ActionWorkspacePicker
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
	ActionLastPane
	ActionZoom
	ActionEnterResizeMode
	ActionResizePaneLeft
	ActionResizePaneDown
	ActionResizePaneUp
	ActionResizePaneRight
	ActionToggleSidebar
	ActionCycleSidebarGroup
	ActionCycleSidebarSort
	ActionToggleSidebarAttention
	ActionCopyMode
	ActionEditScrollback
	ActionClearPane
	ActionOpenMachines
	ActionOpenTemplates
	ActionOpenLauncher
	ActionPasteImage
	ActionRunCommand
	ActionKeepToggle
	ActionTogglePinAgent
	ActionMarkUnread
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

// HelpEntry is a single row in the searchable keybind help modal.
type HelpEntry struct {
	Keys  string
	Label string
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
		Settings:               []string{"prefix+s"},
		Detach:                 []string{"prefix+q"},
		ReloadConfig:           []string{"prefix+shift+r"},
		OpenNotificationTarget: []string{"prefix+o"},
		WorkspacePicker:        []string{"prefix+w"},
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
		Zoom:                   []string{"prefix+z"},
		ResizeMode:             []string{"prefix+r"},
		ToggleSidebar:          []string{"prefix+b"},
		SidebarGroup:           []string{"prefix+shift+g"},
		SidebarSort:            []string{"prefix+shift+s"},
		SidebarAttentionFilter: []string{"prefix+shift+f"},
		CopyMode:               []string{"prefix+["},
		EditScrollback:         []string{"prefix+e"},
		OpenMachines:           []string{"prefix+m"},
		OpenTemplates:          []string{"prefix+t"},
		OpenLauncher:           []string{"prefix+a"},
		PasteImage:             []string{"prefix+shift+v"},
		RunCommand:             []string{"prefix+:"},
		KeepToggle:             []string{"prefix+ctrl+k"},
		TogglePinAgent:         []string{"prefix+*"},
		MarkUnread:             []string{"prefix+u"},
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
	addList("settings", ActionSettings, cfg.Settings, false)
	addList("detach", ActionDetach, cfg.Detach, false)
	addList("reload_config", ActionReloadConfig, cfg.ReloadConfig, false)
	addList("open_notification_target", ActionOpenNotificationTarget, cfg.OpenNotificationTarget, false)
	addList("workspace_picker", ActionWorkspacePicker, cfg.WorkspacePicker, false)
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
	addList("last_pane", ActionLastPane, cfg.LastPane, false)
	addList("zoom", ActionZoom, cfg.Zoom, false)
	addList("resize_mode", ActionEnterResizeMode, cfg.ResizeMode, false)
	addList("resize_pane_left", ActionResizePaneLeft, cfg.ResizePaneLeft, false)
	addList("resize_pane_down", ActionResizePaneDown, cfg.ResizePaneDown, false)
	addList("resize_pane_up", ActionResizePaneUp, cfg.ResizePaneUp, false)
	addList("resize_pane_right", ActionResizePaneRight, cfg.ResizePaneRight, false)
	addList("toggle_sidebar", ActionToggleSidebar, cfg.ToggleSidebar, false)
	addList("sidebar_group", ActionCycleSidebarGroup, cfg.SidebarGroup, false)
	addList("sidebar_sort", ActionCycleSidebarSort, cfg.SidebarSort, false)
	addList("sidebar_attention_filter", ActionToggleSidebarAttention, cfg.SidebarAttentionFilter, false)
	addList("copy_mode", ActionCopyMode, cfg.CopyMode, false)
	addList("edit_scrollback", ActionEditScrollback, cfg.EditScrollback, false)
	addList("clear_pane", ActionClearPane, cfg.ClearPane, false)
	addList("open_machines", ActionOpenMachines, cfg.OpenMachines, false)
	addList("open_templates", ActionOpenTemplates, cfg.OpenTemplates, false)
	addList("open_launcher", ActionOpenLauncher, cfg.OpenLauncher, false)
	addList("paste_image", ActionPasteImage, cfg.PasteImage, false)
	addList("run_command", ActionRunCommand, cfg.RunCommand, false)
	addList("keep_toggle", ActionKeepToggle, cfg.KeepToggle, false)
	addList("toggle_pin_agent", ActionTogglePinAgent, cfg.TogglePinAgent, false)
	addList("mark_unread", ActionMarkUnread, cfg.MarkUnread, false)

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

// HelpGroups returns organized help groups for the searchable Keybinds modal (`prefix+?`).
func (km *Keymap) HelpGroups() []HelpGroup {
	lbl := func(a Action) string {
		ls := km.ByAction[a]
		if len(ls) == 0 {
			return "unset"
		}
		return strings.Join(ls, " / ")
	}
	return []HelpGroup{
		{
			Title: "global",
			Entries: []HelpEntry{
				{km.PrefixLB, "prefix mode"},
				{lbl(ActionHelp), "keybind help"},
				{lbl(ActionSettings), "settings"},
				{lbl(ActionDetach), "detach (terminals keep running)"},
				{lbl(ActionReloadConfig), "reload config"},
				{lbl(ActionOpenNotificationTarget), "jump to latest notification"},
				{lbl(ActionOpenMachines), "machines (local & SSH)"},
				{lbl(ActionOpenLauncher), "quick agent launcher (agents, shell, templates)"},
				{lbl(ActionOpenTemplates), "launch agent template"},
				{lbl(ActionPasteImage), "paste clipboard image path into focused pane"},
				{lbl(ActionRunCommand), "run custom command in new pane"},
			},
		},
		{
			Title: "workspaces & tabs",
			Entries: []HelpEntry{
				{lbl(ActionWorkspacePicker), "workspace navigate mode"},
				{lbl(ActionOpenNavigator), "fuzzy session navigator"},
				{lbl(ActionNewWorkspace), "new workspace"},
				{lbl(ActionRenameWorkspace), "rename workspace"},
				{lbl(ActionCloseWorkspace), "close workspace"},
				{lbl(ActionNewTab), "new tab"},
				{lbl(ActionRenameTab), "rename tab"},
				{lbl(ActionPreviousTab) + " / " + lbl(ActionNextTab), "previous / next tab"},
				{lbl(ActionSwitchTab), "switch tab 1-9"},
				{lbl(ActionCloseTab), "close tab"},
			},
		},
		{
			Title: "panes",
			Entries: []HelpEntry{
				{lbl(ActionSplitVertical), "split vertical (side by side)"},
				{lbl(ActionSplitHorizontal), "split horizontal (stacked)"},
				{lbl(ActionClosePane), "close pane"},
				{lbl(ActionRenamePane), "rename pane"},
				{lbl(ActionFocusPaneLeft) + " / " + lbl(ActionFocusPaneDown) + " / " + lbl(ActionFocusPaneUp) + " / " + lbl(ActionFocusPaneRight), "focus pane left/down/up/right"},
				{lbl(ActionSwapPaneLeft) + " / " + lbl(ActionSwapPaneDown) + " / " + lbl(ActionSwapPaneUp) + " / " + lbl(ActionSwapPaneRight), "swap pane left/down/up/right"},
				{lbl(ActionCyclePaneNext) + " / " + lbl(ActionCyclePanePrevious), "cycle pane next / prev"},
				{lbl(ActionZoom), "zoom / unzoom pane"},
				{lbl(ActionEnterResizeMode), "resize mode (h/j/k/l, esc to exit)"},
				{lbl(ActionToggleSidebar), "toggle sidebar (or mobile inbox)"},
				{lbl(ActionCycleSidebarGroup), "cycle sidebar grouping (type / agent / none)"},
				{lbl(ActionCycleSidebarSort), "cycle sidebar sort & order (att / upd / az)"},
				{lbl(ActionToggleSidebarAttention), "toggle sidebar attention-only filter"},
				{lbl(ActionCopyMode), "copy mode (vim nav, v/V, y, / ?)"},
				{lbl(ActionEditScrollback), "open scrollback in $EDITOR"},
				{lbl(ActionKeepToggle), "toggle keep-alive on loss"},
				{lbl(ActionTogglePinAgent), "pin / unpin agent (shared via herdr.pinned)"},
				{lbl(ActionMarkUnread), "mark focused agent unread (herdr.seen)"},
			},
		},
	}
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
