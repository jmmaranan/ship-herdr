package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/control"
)

const skillMarker = "source: ship-herdr"

const skillFrontmatter = `---
name: ship-herdr
description: >-
  Drive a running ship-herdr (ship) TUI session to inspect or arrange
  workspaces, tabs, split panes, git worktrees, recipes, focus, panels,
  notifications, interactive prompts, and visible multi-agent delegation
  alongside herdr-core (hc).
metadata:
  source: ship-herdr
---

`

func parsePromptTimeout(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 5 * time.Minute, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("invalid --timeout %q: %w", raw, err)
	}
	if d < time.Second {
		d = time.Second
	}
	if d > 15*time.Minute {
		d = 15 * time.Minute
	}
	return d, nil
}

func runPrompt(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship prompt [--title TITLE] [--default VALUE] [--timeout 5m] [--json] [prompt text...]")
		return 0
	}
	var title, defVal, timeoutStr string
	var promptParts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--title":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship prompt: --title requires a value")
				return 2
			}
			i++
			title = args[i]
		case "--default":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship prompt: --default requires a value")
				return 2
			}
			i++
			defVal = args[i]
		case "--timeout":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship prompt: --timeout requires a duration (e.g. 60s, 5m)")
				return 2
			}
			i++
			timeoutStr = args[i]
		case "--":
			promptParts = append(promptParts, args[i+1:]...)
			i = len(args)
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(stderr, "ship prompt: unknown flag %q\n", args[i])
				return 2
			}
			promptParts = append(promptParts, args[i])
		}
	}
	timeout, err := parsePromptTimeout(timeoutStr)
	if err != nil {
		fmt.Fprintf(stderr, "ship prompt: %v\n", err)
		return 2
	}

	reqArgs := map[string]any{
		"timeout_ms": int(timeout / time.Millisecond),
	}
	if title != "" {
		reqArgs["title"] = title
	}
	if p := strings.TrimSpace(strings.Join(promptParts, " ")); p != "" {
		reqArgs["prompt"] = p
	}
	if defVal != "" {
		reqArgs["default"] = defVal
	}

	rctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	rep, err := control.Send(rctx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "ui.prompt",
		Args:           reqArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	if err != nil {
		fmt.Fprintf(stderr, "ship prompt: %v\n", err)
		return 1
	}
	if !rep.OK {
		exitCode := 1
		if rep.Error == "cancelled" {
			exitCode = 130
		}
		if opts.JSON {
			_ = writePrettyJSON(stdout, map[string]any{"ok": false, "error": rep.Error, "cancelled": rep.Error == "cancelled"})
			return exitCode
		}
		fmt.Fprintf(stderr, "ship prompt: %s\n", rep.Error)
		return exitCode
	}
	if opts.JSON {
		return writeRawJSON(stdout, rep.Data)
	}
	var out struct {
		Value string `json:"value"`
	}
	_ = json.Unmarshal(rep.Data, &out)
	fmt.Fprintln(stdout, out.Value)
	return 0
}

func runPick(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship pick [--title TITLE] [--prompt HINT] [--timeout 5m] [--json] [choice1 choice2 ...]")
		fmt.Fprintln(stdout, "       (reads newline-delimited choices from stdin when no positional choices are provided)")
		return 0
	}
	var title, prompt, timeoutStr string
	var choices []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--title":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship pick: --title requires a value")
				return 2
			}
			i++
			title = args[i]
		case "--prompt":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship pick: --prompt requires a value")
				return 2
			}
			i++
			prompt = args[i]
		case "--timeout":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship pick: --timeout requires a duration (e.g. 60s, 5m)")
				return 2
			}
			i++
			timeoutStr = args[i]
		case "--":
			choices = append(choices, args[i+1:]...)
			i = len(args)
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(stderr, "ship pick: unknown flag %q\n", args[i])
				return 2
			}
			choices = append(choices, args[i])
		}
	}
	if len(choices) == 0 {
		var r io.Reader = opts.Stdin
		if r == nil {
			if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
				r = os.Stdin
			}
		}
		if r != nil {
			sc := bufio.NewScanner(io.LimitReader(r, 256<<10))
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line != "" {
					choices = append(choices, line)
				}
			}
		}
	}
	if len(choices) == 0 {
		fmt.Fprintln(stderr, "ship pick: provide at least one choice as arguments or via stdin")
		return 2
	}
	timeout, err := parsePromptTimeout(timeoutStr)
	if err != nil {
		fmt.Fprintf(stderr, "ship pick: %v\n", err)
		return 2
	}

	reqArgs := map[string]any{
		"choices":    choices,
		"timeout_ms": int(timeout / time.Millisecond),
	}
	if title != "" {
		reqArgs["title"] = title
	}
	if prompt != "" {
		reqArgs["prompt"] = prompt
	}

	rctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	rep, err := control.Send(rctx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "ui.pick",
		Args:           reqArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	if err != nil {
		fmt.Fprintf(stderr, "ship pick: %v\n", err)
		return 1
	}
	if !rep.OK {
		exitCode := 1
		if rep.Error == "cancelled" {
			exitCode = 130
		}
		if opts.JSON {
			_ = writePrettyJSON(stdout, map[string]any{"ok": false, "error": rep.Error, "cancelled": rep.Error == "cancelled"})
			return exitCode
		}
		fmt.Fprintf(stderr, "ship pick: %s\n", rep.Error)
		return exitCode
	}
	if opts.JSON {
		return writeRawJSON(stdout, rep.Data)
	}
	var out struct {
		Value string `json:"value"`
	}
	_ = json.Unmarshal(rep.Data, &out)
	fmt.Fprintln(stdout, out.Value)
	return 0
}

func runSkill(args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if len(args) == 0 || hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship skill <install|print|path> [flags]")
		fmt.Fprintln(stdout, "  ship skill install [--target claude|codex|gemini|agy|agents|all] [--dir DIR] [--force] [--dry-run] [--json]")
		fmt.Fprintln(stdout, "  ship skill print")
		fmt.Fprintln(stdout, "  ship skill path [--target ...]")
		return 0
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "print":
		fmt.Fprint(stdout, SkillText())
		return 0
	case "path":
		return runSkillInstall(rest, opts, true, true, stdout, stderr)
	case "install":
		return runSkillInstall(rest, opts, false, false, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ship skill: unknown subcommand %q (expected install, print, or path)\n", sub)
		return 2
	}
}

func resolveSkillInstallTargets(target, dir string) ([]string, error) {
	if strings.TrimSpace(dir) != "" {
		p := strings.TrimSpace(dir)
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				p = filepath.Join(home, p[2:])
			}
		}
		if strings.HasSuffix(strings.ToLower(p), ".md") {
			return []string{p}, nil
		}
		return []string{filepath.Join(p, "SKILL.md")}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, fmt.Errorf("cannot determine home directory: %w", err)
	}
	allTargets := map[string]struct {
		root string
		dest string
	}{
		"claude": {filepath.Join(home, ".claude"), filepath.Join(home, ".claude", "skills", "ship-herdr", "SKILL.md")},
		"agents": {filepath.Join(home, ".agents"), filepath.Join(home, ".agents", "skills", "ship-herdr", "SKILL.md")},
		"codex":  {filepath.Join(home, ".codex"), filepath.Join(home, ".agents", "skills", "ship-herdr", "SKILL.md")},
		"gemini": {filepath.Join(home, ".gemini"), filepath.Join(home, ".gemini", "skills", "ship-herdr", "SKILL.md")},
		"agy":    {filepath.Join(home, ".gemini", "config"), filepath.Join(home, ".gemini", "config", "skills", "ship-herdr", "SKILL.md")},
	}
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "all" {
		// Claude reads ~/.claude/skills; Codex and Gemini both discover ~/.agents/skills.
		return []string{
			allTargets["claude"].dest,
			allTargets["agents"].dest,
		}, nil
	}
	if t != "" {
		spec, ok := allTargets[t]
		if !ok {
			return nil, fmt.Errorf("unknown --target %q (expected claude, codex, gemini, agy, agents, or all)", target)
		}
		return []string{spec.dest}, nil
	}
	// Auto-detect existing agent config roots without creating duplicate installs.
	var paths []string
	seen := map[string]bool{}
	addIfDir := func(root, dest string) {
		if st, err := os.Stat(root); err == nil && st.IsDir() && !seen[dest] {
			seen[dest] = true
			paths = append(paths, dest)
		}
	}
	addIfDir(allTargets["claude"].root, allTargets["claude"].dest)
	addIfDir(allTargets["agents"].root, allTargets["agents"].dest)
	addIfDir(allTargets["codex"].root, allTargets["agents"].dest)
	addIfDir(allTargets["agy"].root, allTargets["agy"].dest)
	if len(paths) == 0 {
		paths = []string{allTargets["agents"].dest}
	}
	return paths, nil
}

func runSkillInstall(args []string, opts GlobalOptions, dryRun, pathOnly bool, stdout, stderr io.Writer) int {
	var target, dir string
	force := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--target":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship skill install: --target requires a value")
				return 2
			}
			i++
			target = args[i]
		case "--dir":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship skill install: --dir requires a path")
				return 2
			}
			i++
			dir = args[i]
		case "--dry-run":
			dryRun = true
		case "--force", "-f":
			force = true
		default:
			fmt.Fprintf(stderr, "ship skill install: unknown flag %q\n", args[i])
			return 2
		}
	}
	paths, err := resolveSkillInstallTargets(target, dir)
	if err != nil {
		fmt.Fprintf(stderr, "ship skill install: %v\n", err)
		return 2
	}
	content := SkillText()
	if !strings.HasPrefix(content, "---\n") {
		content = skillFrontmatter + content
	}
	if !dryRun {
		for _, dest := range paths {
			if !force {
				// #nosec G304 -- dest is a user-chosen skill install target path under ~/.config or --dir
				if existing, err := os.ReadFile(dest); err == nil {
					if !strings.Contains(string(existing), skillMarker) {
						fmt.Fprintf(stderr, "ship skill install: refusing to overwrite non-ship-herdr file %s (pass --force to overwrite)\n", dest)
						return 1
					}
				}
			}
			if err := writePrivateFileAtomic(dest, []byte(content)); err != nil {
				fmt.Fprintf(stderr, "ship skill install: write %s: %v\n", dest, err)
				return 1
			}
		}
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, map[string]any{
			"paths":   paths,
			"dry_run": dryRun,
		})
	}
	for _, p := range paths {
		if pathOnly {
			fmt.Fprintln(stdout, p)
		} else if dryRun {
			fmt.Fprintf(stdout, "would install %s\n", p)
		} else {
			fmt.Fprintf(stdout, "installed %s\n", p)
		}
	}
	return 0
}

func writePrivateFileAtomic(dest string, data []byte) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".SKILL-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}
