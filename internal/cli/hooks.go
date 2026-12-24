package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const hookUsage = `usage: ship hook <install|uninstall|status> [agent|all] [flags]

Manage agent session-resume hooks that bridge native session IDs to
herdr-core (OSC 7577) and ship-herdr (Layer 2 fallback).

Supported agents:
  claude              Installs a SessionStart hook in ~/.claude/settings.json
  antigravity (agy)   Installs SessionStart + PreInvocation hooks in ~/.gemini/config/hooks.json
  codex               Installs a SessionStart hook in ~/.codex/hooks.json (enables [features] hooks)
  pi                  Installs a managed resume extension in ~/.pi/agent/extensions/ship-resume.ts
  all                 Applies to all supported agents (install skips missing config dirs)

Flags:
  --dry-run            Show planned changes without modifying files
  --settings <path>    Override agent hook config file path (single agent only)`

const (
	claudeHookCommand   = "ship resume-emit --from-claude-hook"
	agyHookCommand      = "ship resume-emit --from-agy-hook"
	codexHookCommand    = "ship resume-emit --from-codex-hook"
	piHookCommand       = "ship resume-emit --from-pi-hook"
	agyShipBlockName    = "ship"
	piHookManagedMarker = "// managed by ship-herdr (pi-resume-hook)"
	piHookVersionHeader = "// ship-herdr-hook-version: 1"
)

type hookAdapter struct {
	key         string
	aliases     []string
	command     string
	defaultPath func() (string, error)
	configDir   func(path string) string
	status      func(path string) (installed bool, note string, err error)
	apply       func(path string, install, dryRun bool) (changed bool, note string, err error)
}

type hookResult struct {
	Agent     string `json:"agent"`
	Path      string `json:"path"`
	Command   string `json:"command,omitempty"`
	Installed bool   `json:"installed,omitempty"`
	Changed   bool   `json:"changed,omitempty"`
	Skipped   bool   `json:"skipped,omitempty"`
	DryRun    bool   `json:"dry_run,omitempty"`
	Note      string `json:"note,omitempty"`
}

func hookAdapters() []hookAdapter {
	return []hookAdapter{
		{
			key:         "claude",
			command:     claudeHookCommand,
			defaultPath: defaultClaudeHookPath,
			status: func(path string) (bool, string, error) {
				ok, err := claudeHookInstalled(path)
				return ok, "", err
			},
			apply: func(path string, install, dryRun bool) (bool, string, error) {
				changed, _, err := setSessionStartHook(path, claudeHookCommand, 0, install, dryRun)
				return changed, "", err
			},
		},
		{
			key:         "antigravity",
			aliases:     []string{"agy"},
			command:     agyHookCommand,
			defaultPath: defaultAgyHookPath,
			status: func(path string) (bool, string, error) {
				ok, err := agyHookInstalled(path)
				return ok, "", err
			},
			apply: func(path string, install, dryRun bool) (bool, string, error) {
				changed, err := setAgyHook(path, install, dryRun)
				return changed, "", err
			},
		},
		{
			key:         "codex",
			command:     codexHookCommand,
			defaultPath: defaultCodexHookPath,
			status:      codexHookStatus,
			apply:       setCodexHook,
		},
		{
			key:         "pi",
			command:     piHookCommand,
			defaultPath: defaultPiHookPath,
			configDir:   piConfigDir,
			status:      piHookStatus,
			apply:       setPiHook,
		},
	}
}

func resolveHookTargets(target string) ([]hookAdapter, bool) {
	all := hookAdapters()
	if target == "" || target == "all" {
		return all, true
	}
	for _, a := range all {
		if a.key == target {
			return []hookAdapter{a}, true
		}
		for _, al := range a.aliases {
			if al == target {
				return []hookAdapter{a}, true
			}
		}
	}
	return nil, false
}

func defaultClaudeHookPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return filepath.Join(dir, "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

func defaultAgyHookPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR")); dir != "" {
		return filepath.Join(dir, "hooks.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
}

func defaultCodexHookPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return filepath.Join(dir, "hooks.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codex", "hooks.json"), nil
}

func defaultPiHookPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		expanded, err := expandLeadingTilde(dir)
		if err != nil {
			return "", err
		}
		return filepath.Join(expanded, "extensions", "ship-resume.ts"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pi", "agent", "extensions", "ship-resume.ts"), nil
}

func expandLeadingTilde(p string) (string, error) {
	if p == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

func piConfigDir(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) == "extensions" {
		return filepath.Dir(dir)
	}
	return dir
}

func adapterConfigDir(ad hookAdapter, path string) string {
	if ad.configDir != nil {
		return ad.configDir(path)
	}
	return filepath.Dir(path)
}

func runHook(args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if len(args) == 0 || hasHelpFlag(args) {
		fmt.Fprintln(stdout, hookUsage)
		return 0
	}

	action := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	var (
		target       string
		dryRun       bool
		settingsPath string
	)
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--dry-run":
			dryRun = true
		case "--settings":
			if i+1 >= len(rest) {
				fmt.Fprintln(stderr, "ship hook: --settings requires a path")
				return 2
			}
			i++
			settingsPath = rest[i]
		default:
			if strings.HasPrefix(rest[i], "-") {
				fmt.Fprintf(stderr, "ship hook: unknown flag %q\n", rest[i])
				return 2
			}
			if target == "" {
				target = strings.ToLower(strings.TrimSpace(rest[i]))
			} else {
				fmt.Fprintf(stderr, "ship hook: unexpected argument %q\n", rest[i])
				return 2
			}
		}
	}

	if action != "status" && action != "install" && action != "uninstall" {
		fmt.Fprintf(stderr, "ship hook: unknown action %q (want install, uninstall, or status)\n", action)
		return 2
	}

	if target == "" {
		target = "all"
	}
	adapters, ok := resolveHookTargets(target)
	if !ok {
		fmt.Fprintf(stderr, "ship hook: unsupported agent %q (supported: claude, antigravity, agy, codex, pi, all)\n", target)
		return 2
	}
	isAll := target == "all"
	if settingsPath != "" && isAll {
		fmt.Fprintln(stderr, "ship hook: --settings requires a single agent target (e.g. claude, antigravity, codex, or pi)")
		return 2
	}

	results := make([]hookResult, 0, len(adapters))
	for _, ad := range adapters {
		path := settingsPath
		if path == "" {
			var err error
			path, err = ad.defaultPath()
			if err != nil {
				fmt.Fprintf(stderr, "ship hook: resolve %s config path: %v\n", ad.key, err)
				return 1
			}
		}

		res := hookResult{
			Agent:   ad.key,
			Path:    path,
			Command: ad.command,
			DryRun:  dryRun,
		}

		switch action {
		case "status":
			installed, note, err := ad.status(path)
			if err != nil {
				fmt.Fprintf(stderr, "ship hook status (%s): %v\n", ad.key, err)
				return 1
			}
			res.Installed = installed
			res.Note = note
			if !installed && note == "" && !dirExists(adapterConfigDir(ad, path)) {
				res.Note = "config dir not found"
			}

		case "install":
			// When targeting `all`, skip agents whose config directory does not exist on this machine
			// so `ship hook install all` never creates stray directories for uninstalled agents.
			if isAll && !dirExists(adapterConfigDir(ad, path)) {
				res.Skipped = true
				res.Note = "config dir not found"
				break
			}
			changed, note, err := ad.apply(path, true, dryRun)
			if err != nil {
				fmt.Fprintf(stderr, "ship hook install (%s): %v\n", ad.key, err)
				return 1
			}
			res.Changed = changed
			res.Installed = true
			res.Note = note

		case "uninstall":
			changed, note, err := ad.apply(path, false, dryRun)
			if err != nil {
				fmt.Fprintf(stderr, "ship hook uninstall (%s): %v\n", ad.key, err)
				return 1
			}
			res.Changed = changed
			res.Command = ""
			res.Note = note
		}

		results = append(results, res)
	}

	if opts.wantJSON() {
		if !isAll && len(results) == 1 {
			r := results[0]
			switch action {
			case "status":
				payload := map[string]any{
					"agent":     r.Agent,
					"path":      r.Path,
					"installed": r.Installed,
					"command":   r.Command,
				}
				if r.Note != "" {
					payload["note"] = r.Note
				}
				return writePrettyJSON(stdout, payload)
			case "install":
				payload := map[string]any{
					"agent":   r.Agent,
					"path":    r.Path,
					"changed": r.Changed,
					"dry_run": r.DryRun,
					"command": r.Command,
				}
				if r.Note != "" {
					payload["note"] = r.Note
				}
				return writePrettyJSON(stdout, payload)
			default:
				payload := map[string]any{
					"agent":   r.Agent,
					"path":    r.Path,
					"changed": r.Changed,
					"dry_run": r.DryRun,
				}
				if r.Note != "" {
					payload["note"] = r.Note
				}
				return writePrettyJSON(stdout, payload)
			}
		}
		return writePrettyJSON(stdout, map[string]any{"hooks": results})
	}

	for _, r := range results {
		noteSuffix := ""
		if r.Note != "" {
			noteSuffix = " [" + r.Note + "]"
		}
		switch action {
		case "status":
			stateStr := "not installed"
			if r.Installed {
				stateStr = "installed"
			}
			fmt.Fprintf(stdout, "%s: %s (%s)%s\n", r.Agent, stateStr, r.Path, noteSuffix)
		case "install":
			if r.Skipped {
				fmt.Fprintf(stdout, "%s: skipped (%s)%s\n", r.Agent, r.Path, noteSuffix)
			} else if !r.Changed {
				fmt.Fprintf(stdout, "%s hook already installed (%s)%s\n", r.Agent, r.Path, noteSuffix)
			} else if dryRun {
				fmt.Fprintf(stdout, "[dry-run] would install %s hook in %s: %s%s\n", r.Agent, r.Path, r.Command, noteSuffix)
			} else {
				fmt.Fprintf(stdout, "installed %s hook in %s%s\n", r.Agent, r.Path, noteSuffix)
			}
		case "uninstall":
			if !r.Changed {
				fmt.Fprintf(stdout, "%s hook not present (%s)%s\n", r.Agent, r.Path, noteSuffix)
			} else if dryRun {
				fmt.Fprintf(stdout, "[dry-run] would remove %s hook from %s%s\n", r.Agent, r.Path, noteSuffix)
			} else {
				fmt.Fprintf(stdout, "removed %s hook from %s%s\n", r.Agent, r.Path, noteSuffix)
			}
		}
	}
	return 0
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// --- Claude & Codex SessionStart hook helpers ---

func claudeHookInstalled(path string) (bool, error) {
	return sessionStartHookInstalled(path, claudeHookCommand)
}

func sessionStartHookInstalled(path, command string) (bool, error) {
	root, exists, err := readJSONObject(path)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	hooksMap, _ := root["hooks"].(map[string]any)
	if hooksMap == nil {
		return false, nil
	}
	entries, _ := hooksMap["SessionStart"].([]any)
	for _, rawEntry := range entries {
		if entryHasCommand(rawEntry, command) {
			return true, nil
		}
	}
	return false, nil
}

func entryHasCommand(raw any, command string) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	subHooks, ok := m["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range subHooks {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if cmd, _ := hm["command"].(string); strings.TrimSpace(cmd) == command {
			return true
		}
	}
	return false
}

func setSessionStartHook(path, command string, timeout int, install, dryRun bool) (bool, bool, error) {
	root, exists, err := readJSONObject(path)
	if err != nil {
		return false, false, err
	}
	if !install && !exists {
		return false, false, nil
	}
	if root == nil {
		root = map[string]any{}
	}

	hooksMap, _ := root["hooks"].(map[string]any)
	if hooksMap == nil {
		if !install {
			return false, false, nil
		}
		hooksMap = map[string]any{}
	}
	entries, _ := hooksMap["SessionStart"].([]any)

	shiftedLater := false
	if install {
		for _, e := range entries {
			if entryHasCommand(e, command) {
				return false, false, nil
			}
		}
		hookEntry := map[string]any{
			"type":    "command",
			"command": command,
		}
		if timeout > 0 {
			hookEntry["timeout"] = timeout
		}
		entries = append(entries, map[string]any{
			"hooks": []any{hookEntry},
		})
		hooksMap["SessionStart"] = entries
		root["hooks"] = hooksMap
	} else {
		filtered := make([]any, 0, len(entries))
		removed := false
		for _, e := range entries {
			if entryHasCommand(e, command) {
				removed = true
				continue
			}
			if removed {
				shiftedLater = true
			}
			filtered = append(filtered, e)
		}
		if !removed {
			return false, false, nil
		}
		if len(filtered) == 0 {
			delete(hooksMap, "SessionStart")
		} else {
			hooksMap["SessionStart"] = filtered
		}
		if len(hooksMap) == 0 {
			delete(root, "hooks")
		} else {
			root["hooks"] = hooksMap
		}
	}

	if dryRun {
		return true, shiftedLater, nil
	}
	return true, shiftedLater, writeJSONObjectAtomic(path, root)
}

// --- Antigravity (agy) hooks.json adapter ---

func agyHookInstalled(path string) (bool, error) {
	root, exists, err := readJSONObject(path)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	block, ok := root[agyShipBlockName].(map[string]any)
	if !ok {
		return false, nil
	}
	return flatHandlersHaveCommand(block["SessionStart"], agyHookCommand) &&
		flatHandlersHaveCommand(block["PreInvocation"], agyHookCommand), nil
}

func flatHandlersHaveCommand(raw any, command string) bool {
	list, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if cmd, _ := m["command"].(string); strings.TrimSpace(cmd) == command {
			return true
		}
	}
	return false
}

func setAgyHook(path string, install, dryRun bool) (bool, error) {
	root, exists, err := readJSONObject(path)
	if err != nil {
		return false, err
	}
	if !install && !exists {
		return false, nil
	}
	if root == nil {
		root = map[string]any{}
	}

	if install {
		if block, ok := root[agyShipBlockName].(map[string]any); ok {
			if flatHandlersHaveCommand(block["SessionStart"], agyHookCommand) &&
				flatHandlersHaveCommand(block["PreInvocation"], agyHookCommand) {
				return false, nil
			}
		}
		handler := func() []any {
			return []any{
				map[string]any{
					"type":    "command",
					"command": agyHookCommand,
					"timeout": 10,
				},
			}
		}
		root[agyShipBlockName] = map[string]any{
			"SessionStart":  handler(),
			"PreInvocation": handler(),
		}
	} else {
		if _, exists := root[agyShipBlockName]; !exists {
			return false, nil
		}
		delete(root, agyShipBlockName)
	}

	if dryRun {
		return true, nil
	}
	return true, writeJSONObjectAtomic(path, root)
}

// --- Codex hooks.json + config.toml [features] hooks = true adapter ---

type codexConfigDoc struct {
	Features struct {
		Hooks bool `toml:"hooks"`
	} `toml:"features"`
}

func codexConfigTomlPath(hooksPath string) string {
	return filepath.Join(filepath.Dir(hooksPath), "config.toml")
}

func codexHookStatus(hooksPath string) (bool, string, error) {
	installed, err := sessionStartHookInstalled(hooksPath, codexHookCommand)
	if err != nil {
		return false, "", err
	}
	if !installed {
		return false, "", nil
	}
	enabled, err := codexFeaturesHooksEnabled(codexConfigTomlPath(hooksPath))
	if err != nil {
		return true, "could not read config.toml", nil
	}
	if !enabled {
		return true, "[features] hooks = true not set in config.toml", nil
	}
	return true, "", nil
}

func setCodexHook(hooksPath string, install, dryRun bool) (bool, string, error) {
	if !install {
		hooksChanged, shiftedLater, err := setSessionStartHook(hooksPath, codexHookCommand, 10, false, dryRun)
		if err != nil {
			return false, "", err
		}
		note := ""
		if hooksChanged && shiftedLater {
			note = "remaining SessionStart hooks shifted index; codex will ask you to re-trust them on next start"
		}
		return hooksChanged, note, nil
	}

	cfgPath := codexConfigTomlPath(hooksPath)
	// Preflight config.toml before touching hooks.json so an uneditable TOML
	// layout never leaves a half-installed hook behind.
	cfgChanged, err := ensureCodexFeaturesHooks(cfgPath, true)
	if err != nil {
		return false, "", err
	}
	hooksChanged, _, err := setSessionStartHook(hooksPath, codexHookCommand, 10, true, dryRun)
	if err != nil {
		return false, "", err
	}
	if !dryRun && cfgChanged {
		if _, err := ensureCodexFeaturesHooks(cfgPath, false); err != nil {
			return hooksChanged, "", err
		}
	}

	var notes []string
	if cfgChanged {
		if dryRun {
			notes = append(notes, "would enable [features] hooks = true in config.toml")
		} else {
			notes = append(notes, "enabled [features] hooks = true in config.toml")
		}
	}
	if hooksChanged {
		notes = append(notes, "codex will ask you to trust the new hook on next start")
	}
	return hooksChanged || cfgChanged, strings.Join(notes, "; "), nil
}

func codexFeaturesHooksEnabled(configPath string) (bool, error) {
	// #nosec G304 -- reads user Codex config.toml from CODEX_HOME or ~/.codex
	raw, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var doc codexConfigDoc
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return false, err
	}
	return doc.Features.Hooks, nil
}

func ensureCodexFeaturesHooks(configPath string, dryRun bool) (bool, error) {
	// #nosec G304 -- reads user Codex config.toml from CODEX_HOME or ~/.codex
	raw, err := os.ReadFile(configPath)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}

	content := string(raw)
	if strings.TrimSpace(content) == "" {
		if dryRun {
			return true, nil
		}
		return true, writeBytesAtomicPrivate(configPath, []byte("[features]\nhooks = true\n"))
	}

	// Parse original TOML first so we never corrupt or misclassify spaced/quoted
	// headers, inline tables, dotted keys, or multi-line strings.
	var doc codexConfigDoc
	md, err := toml.Decode(content, &doc)
	if err != nil {
		return false, fmt.Errorf("could not safely edit %s (%v); add [features]\\nhooks = true manually", configPath, err)
	}
	if doc.Features.Hooks {
		return false, nil
	}

	featuresDefined := md.IsDefined("features")
	lines := strings.Split(content, "\n")
	inFeatures := false
	featuresHeaderIdx := -1
	hooksLineIdx := -1
	var mlQuote byte

	for i, line := range lines {
		startsInMultiline := mlQuote != 0
		mlQuote = advanceTOMLMultilineState(line, mlQuote)
		if startsInMultiline {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			inFeatures = isFeaturesSectionHeader(trimmed)
			if inFeatures && featuresHeaderIdx < 0 {
				featuresHeaderIdx = i
			}
			continue
		}
		if inFeatures {
			if k, _, ok := parseSimpleTOMLKV(trimmed); ok && k == "hooks" {
				hooksLineIdx = i
				break
			}
		}
	}

	// If `features` is already defined in TOML (e.g. `[ features ]`, `["features"]`,
	// `features = { ... }`, or dotted `features.web_search = true`) without a plain
	// `[features]` table header we can safely edit in place, refuse rather than
	// appending a duplicate or TOML-1.0-invalid `[features]` table.
	if featuresDefined && featuresHeaderIdx < 0 {
		return false, fmt.Errorf("could not safely edit %s; add [features]\\nhooks = true manually", configPath)
	}

	crlf := strings.Contains(content, "\r\n")
	lineSuffix := ""
	if crlf {
		lineSuffix = "\r"
	}

	if hooksLineIdx >= 0 {
		lines[hooksLineIdx] = "hooks = true" + lineSuffix
	} else if featuresHeaderIdx >= 0 {
		insertAt := featuresHeaderIdx + 1
		out := make([]string, 0, len(lines)+1)
		out = append(out, lines[:insertAt]...)
		out = append(out, "hooks = true"+lineSuffix)
		out = append(out, lines[insertAt:]...)
		lines = out
	} else {
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, lineSuffix)
		}
		lines = append(lines, "[features]"+lineSuffix, "hooks = true"+lineSuffix, "")
	}

	updated := strings.Join(lines, "\n")
	if !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}

	// Re-parse the candidate output and require features.hooks == true before
	// reporting success or writing to disk.
	var verifyDoc codexConfigDoc
	if _, err := toml.Decode(updated, &verifyDoc); err != nil || !verifyDoc.Features.Hooks {
		return false, fmt.Errorf("could not safely edit %s; add [features]\\nhooks = true manually", configPath)
	}

	if dryRun {
		return true, nil
	}
	return true, writeBytesAtomicPrivate(configPath, []byte(updated))
}

// advanceTOMLMultilineState tracks whether a TOML line ends inside a multi-line
// basic (`"""`) or literal (`”'`) string so headers/keys inside strings are ignored.
func advanceTOMLMultilineState(line string, quote byte) byte {
	for i := 0; i < len(line); {
		if quote != 0 {
			if quote == '"' && line[i] == '\\' {
				i += 2
				continue
			}
			if line[i] == quote && i+2 < len(line) && line[i+1] == quote && line[i+2] == quote {
				// Consume the closing triple-quote (including up to 2 leading
				// literal quotes allowed by TOML right before closing """ / ''').
				for i < len(line) && line[i] == quote {
					i++
				}
				quote = 0
				continue
			}
			i++
			continue
		}

		switch line[i] {
		case '#':
			return 0
		case '"':
			if i+2 < len(line) && line[i+1] == '"' && line[i+2] == '"' {
				quote = '"'
				i += 3
				continue
			}
			// Skip single-line basic string.
			i++
			for i < len(line) {
				if line[i] == '\\' {
					i += 2
					continue
				}
				if line[i] == '"' {
					i++
					break
				}
				i++
			}
		case '\'':
			if i+2 < len(line) && line[i+1] == '\'' && line[i+2] == '\'' {
				quote = '\''
				i += 3
				continue
			}
			// Skip single-line literal string.
			i++
			for i < len(line) {
				if line[i] == '\'' {
					i++
					break
				}
				i++
			}
		default:
			i++
		}
	}
	return quote
}

func isFeaturesSectionHeader(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "[") {
		return false
	}
	// Strip inline comment if present.
	if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return trimmed == "[features]"
}

func parseSimpleTOMLKV(trimmed string) (key, val string, ok bool) {
	if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	k, v, found := strings.Cut(trimmed, "=")
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(k), strings.TrimSpace(v), true
}

// --- Pi (ship-resume.ts extension) adapter ---
//
// Note on Pi >= 1.11 vs older versions:
// - Pi >= 1.11 natively emits Layer 1 OSC 7577 (ProgramResumeReporter) and deletes
//   OSC7577_TOKEN from process.env at startup before extensions load; in that case
//   this extension sees HC_TERMINAL_ID / HC_TERMINAL and supplies Layer 2 hc
//   `ship.resume_*` labels without emitting duplicate OSC 7577 frames.
// - On older Pi versions (where OSC7577_TOKEN remains in process.env), `ship resume-emit`
//   emits both Layer 1 OSC 7577 and Layer 2 hc labels.
// - Do NOT hook `session_shutdown` to emit `--clear`: Pi emits `session_shutdown`
//   with `reason: "quit"` on SIGTERM/SIGHUP (machine reboot / daemon restart) as well
//   as interactive exit. Native Pi clears OSC 7577 only on interactive user exit, and
//   ship-herdr clears Layer 2 labels when the terminal foreground leaves the agent.

const piHookScript = `// @ts-nocheck
` + piHookManagedMarker + `
` + piHookVersionHeader + `
import { spawn } from "node:child_process";

const EMIT_TIMEOUT_MS = 1500;

function inHerdrEnv() {
  return Boolean(
    process.env.OSC7577_TOKEN ||
      process.env.HC_TERMINAL_ID ||
      process.env.HC_TERMINAL
  );
}

function isAbsPath(p) {
  return (
    typeof p === "string" &&
    (p.startsWith("/") || /^[A-Za-z]:[\\/]/.test(p))
  );
}

function readSessionInfo(ctx) {
  const sm = ctx?.sessionManager;
  const persisted =
    typeof sm?.isPersisted === "function" ? sm.isPersisted() !== false : true;
  const rawFile =
    typeof sm?.getSessionFile === "function" ? sm.getSessionFile() : "";
  const rawId =
    typeof sm?.getSessionId === "function" ? sm.getSessionId() : "";
  const trimmedFile = typeof rawFile === "string" ? rawFile.trim() : "";
  const sessionFile = isAbsPath(trimmedFile) ? trimmedFile : "";
  const sessionId = typeof rawId === "string" ? rawId.trim() : "";
  const trimmedCwd = typeof ctx?.cwd === "string" ? ctx.cwd.trim() : "";
  const cwd = isAbsPath(trimmedCwd) ? trimmedCwd : process.cwd();
  return {
    persisted,
    sessionFile,
    sessionId,
    ref: sessionFile || sessionId,
    cwd,
  };
}

function invokeShipEmit(payload) {
  return new Promise((resolve) => {
    let settled = false;
    let timer = null;
    const finish = () => {
      if (settled) return;
      settled = true;
      if (timer !== null) clearTimeout(timer);
      resolve();
    };
    let child;
    try {
      child = spawn("ship", ["resume-emit", "--from-pi-hook"], {
        shell: false,
        windowsHide: true,
        stdio: ["pipe", "ignore", "ignore"],
      });
    } catch {
      finish();
      return;
    }
    timer = setTimeout(() => {
      try {
        child.kill();
      } catch {}
      finish();
    }, EMIT_TIMEOUT_MS);
    if (typeof timer?.unref === "function") {
      timer.unref();
    }
    child.on("error", finish);
    child.on("close", finish);
    if (child.stdin) {
      child.stdin.on("error", () => {});
      try {
        child.stdin.end(JSON.stringify(payload));
      } catch {
        finish();
      }
    } else {
      finish();
    }
    if (typeof child?.unref === "function") {
      child.unref();
    }
  });
}

export default function shipResumeExtension(pi) {
  if (!pi || typeof pi.on !== "function") return;

  let armed = false;
  let lastRef = "";
  let lastCwd = "";
  let queue = Promise.resolve();

  const enqueue = (payload) => {
    queue = queue.catch(() => {}).then(() => invokeShipEmit(payload));
    return queue;
  };

  pi.on("session_start", (event, ctx) => {
    try {
      if (!inHerdrEnv() || ctx?.mode !== "tui") return;
      const info = readSessionInfo(ctx);
      if (!info.persisted) {
        armed = false;
        lastRef = "";
        lastCwd = "";
        return;
      }
      lastRef = info.ref;
      lastCwd = info.cwd;
      armed = Boolean(info.ref);
      if (!info.ref) return;
      void enqueue({
        hook_event_name: "session_start",
        reason: typeof event?.reason === "string" ? event.reason : "",
        mode: "tui",
        persisted: true,
        session_file: info.sessionFile,
        session_id: info.sessionId,
        cwd: info.cwd,
      });
    } catch {}
  });

  pi.on("agent_start", (_event, ctx) => {
    try {
      if (!inHerdrEnv() || ctx?.mode !== "tui") return;
      const info = readSessionInfo(ctx);
      if (!info.persisted || !info.ref) return;
      if (armed && info.ref === lastRef && info.cwd === lastCwd) return;
      lastRef = info.ref;
      lastCwd = info.cwd;
      armed = true;
      void enqueue({
        hook_event_name: "agent_start",
        mode: "tui",
        persisted: true,
        session_file: info.sessionFile,
        session_id: info.sessionId,
        cwd: info.cwd,
      });
    } catch {}
  });
}
`

func hasPiManagedMarker(content string) bool {
	lines := strings.SplitN(content, "\n", 10)
	for i := 0; i < len(lines) && i < 8; i++ {
		if strings.TrimSpace(lines[i]) == piHookManagedMarker {
			return true
		}
	}
	return false
}

func inspectPiHookFile(path string) (exists, managed, current bool, err error) {
	// #nosec G304 -- reads user pi extension file from PI_CODING_AGENT_DIR or explicit --settings path
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, false, false, nil
		}
		return false, false, false, err
	}
	raw, rerr := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	_ = f.Close()
	if rerr != nil {
		return false, false, false, rerr
	}
	if len(raw) > 64<<10 {
		return true, false, false, nil
	}
	content := string(raw)
	if !hasPiManagedMarker(content) {
		return true, false, false, nil
	}
	return true, true, content == piHookScript, nil
}

func piHookStatus(path string) (bool, string, error) {
	exists, managed, current, err := inspectPiHookFile(path)
	if err != nil {
		return false, "", err
	}
	if !exists {
		if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return false, "dangling symlink exists", nil
		}
		return false, "", nil
	}
	if !managed {
		return false, "unmanaged file exists (will not overwrite)", nil
	}
	if !current {
		return true, "outdated managed hook (run `ship hook install pi` to upgrade)", nil
	}
	return true, "", nil
}

func setPiHook(path string, install, dryRun bool) (bool, string, error) {
	exists, managed, current, err := inspectPiHookFile(path)
	if err != nil {
		return false, "", err
	}
	if install {
		if exists && !managed {
			return false, "", fmt.Errorf("refusing to overwrite unmanaged file %s", path)
		}
		if exists && managed && current {
			return false, "", nil
		}
		note := ""
		if exists && managed && !current {
			if dryRun {
				note = "would upgrade outdated managed hook"
			} else {
				note = "upgraded outdated managed hook"
			}
		}
		if dryRun {
			return true, note, nil
		}
		return true, note, writeBytesAtomicPrivate(path, []byte(piHookScript))
	}

	if !exists {
		if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return false, "", fmt.Errorf("refusing to remove unmanaged symlink %s", path)
		}
		return false, "", nil
	}
	if !managed {
		return false, "", fmt.Errorf("refusing to remove unmanaged file %s", path)
	}
	if dryRun {
		return true, "", nil
	}
	return true, "", os.Remove(path)
}

// --- JSON & symlink-safe atomic file I/O ---

func readJSONObject(path string) (map[string]any, bool, error) {
	// #nosec G304 -- reads user agent settings JSON (Claude/Antigravity/Codex) from known home-dir config path
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[string]any{}, true, nil
	}
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return nil, true, fmt.Errorf("parse %s: %w", path, err)
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, true, nil
}

func writeJSONObjectAtomic(path string, obj map[string]any) error {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(obj); err != nil {
		return err
	}
	return writeBytesAtomicPrivate(path, []byte(buf.String()))
}

// writeBytesAtomicPrivate atomically writes data to path with 0600 permissions while preserving
// existing symlinks (e.g. stow/chezmoi-managed dotfiles) by resolving the final target before rename.
func writeBytesAtomicPrivate(path string, data []byte) error {
	targetPath := resolveSymlinkWriteTarget(path)
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".ship-hook-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		cleanup()
		return err
	}
	return nil
}

func resolveSymlinkWriteTarget(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "" {
		return resolved
	}
	// Dangling symlink: follow one hop relative to symlink dir.
	if link, err := os.Readlink(path); err == nil && link != "" {
		if filepath.IsAbs(link) {
			return filepath.Clean(link)
		}
		return filepath.Clean(filepath.Join(filepath.Dir(path), link))
	}
	return path
}
