package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const hookUsage = `usage: ship hook <install|uninstall|status> [agent|all] [flags]

Manage agent session-resume hooks that bridge native session IDs to
herdr-core (OSC 7577) and ship-herdr (Layer 2 fallback).

Supported agents:
  claude    Installs a SessionStart hook in ~/.claude/settings.json

Flags:
  --dry-run            Show planned changes without modifying files
  --settings <path>    Override agent settings file path (for testing/custom setups)`

const claudeHookCommand = "ship resume-emit --from-claude-hook"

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

	if target == "" {
		target = "all"
	}
	if target != "all" && target != "claude" {
		fmt.Fprintf(stderr, "ship hook: unsupported agent %q (supported: claude, all)\n", target)
		return 2
	}

	if settingsPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(stderr, "ship hook: resolve home dir: %v\n", err)
			return 1
		}
		settingsPath = filepath.Join(home, ".claude", "settings.json")
	}

	switch action {
	case "status":
		installed, err := claudeHookInstalled(settingsPath)
		if err != nil {
			fmt.Fprintf(stderr, "ship hook status: %v\n", err)
			return 1
		}
		if opts.wantJSON() {
			return writePrettyJSON(stdout, map[string]any{
				"agent":     "claude",
				"path":      settingsPath,
				"installed": installed,
				"command":   claudeHookCommand,
			})
		}
		stateStr := "not installed"
		if installed {
			stateStr = "installed"
		}
		fmt.Fprintf(stdout, "claude: %s (%s)\n", stateStr, settingsPath)
		return 0

	case "install":
		changed, err := setClaudeHook(settingsPath, true, dryRun)
		if err != nil {
			fmt.Fprintf(stderr, "ship hook install: %v\n", err)
			return 1
		}
		if opts.wantJSON() {
			return writePrettyJSON(stdout, map[string]any{
				"agent":   "claude",
				"path":    settingsPath,
				"changed": changed,
				"dry_run": dryRun,
				"command": claudeHookCommand,
			})
		}
		if !changed {
			fmt.Fprintf(stdout, "claude hook already installed (%s)\n", settingsPath)
		} else if dryRun {
			fmt.Fprintf(stdout, "[dry-run] would install claude SessionStart hook in %s: %s\n", settingsPath, claudeHookCommand)
		} else {
			fmt.Fprintf(stdout, "installed claude SessionStart hook in %s\n", settingsPath)
		}
		return 0

	case "uninstall":
		changed, err := setClaudeHook(settingsPath, false, dryRun)
		if err != nil {
			fmt.Fprintf(stderr, "ship hook uninstall: %v\n", err)
			return 1
		}
		if opts.wantJSON() {
			return writePrettyJSON(stdout, map[string]any{
				"agent":   "claude",
				"path":    settingsPath,
				"changed": changed,
				"dry_run": dryRun,
			})
		}
		if !changed {
			fmt.Fprintf(stdout, "claude hook not present (%s)\n", settingsPath)
		} else if dryRun {
			fmt.Fprintf(stdout, "[dry-run] would remove claude SessionStart hook from %s\n", settingsPath)
		} else {
			fmt.Fprintf(stdout, "removed claude SessionStart hook from %s\n", settingsPath)
		}
		return 0

	default:
		fmt.Fprintf(stderr, "ship hook: unknown action %q (want install, uninstall, or status)\n", action)
		return 2
	}
}

func claudeHookInstalled(path string) (bool, error) {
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
		if entryHasShipHook(rawEntry) {
			return true, nil
		}
	}
	return false, nil
}

func entryHasShipHook(raw any) bool {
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
		if cmd, _ := hm["command"].(string); strings.TrimSpace(cmd) == claudeHookCommand {
			return true
		}
	}
	return false
}

func setClaudeHook(path string, install, dryRun bool) (bool, error) {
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

	hooksMap, _ := root["hooks"].(map[string]any)
	if hooksMap == nil {
		if !install {
			return false, nil
		}
		hooksMap = map[string]any{}
	}
	entries, _ := hooksMap["SessionStart"].([]any)

	if install {
		for _, e := range entries {
			if entryHasShipHook(e) {
				return false, nil
			}
		}
		entries = append(entries, map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": claudeHookCommand,
				},
			},
		})
		hooksMap["SessionStart"] = entries
		root["hooks"] = hooksMap
	} else {
		filtered := make([]any, 0, len(entries))
		removed := false
		for _, e := range entries {
			if entryHasShipHook(e) {
				removed = true
				continue
			}
			filtered = append(filtered, e)
		}
		if !removed {
			return false, nil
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
		return true, nil
	}
	return true, writeJSONObjectAtomic(path, root)
}

func readJSONObject(path string) (map[string]any, bool, error) {
	// #nosec G304 -- reads user agent settings JSON (Claude/Gemini) from known home-dir config path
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
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(obj); err != nil {
		return err
	}
	data := []byte(buf.String())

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
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return err
	}
	return nil
}
