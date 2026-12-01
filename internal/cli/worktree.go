package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

const worktreeUsage = `usage: ship worktree <ls|new|rm|prune> [args...]  (alias: ship wt)

Subcommands:
  ls [--dir PATH] [--on MACHINE] [--no-status] [--json]
      List git worktrees alongside linked ship workspaces and git status.
  new <branch> [--layout sibling|dedicated] [--path DIR] [--base REF]
      [--name NAME] [--recipe NAME] [--copy FILE ...] [--no-setup] [--trust-hooks]
      [--no-focus] [--raw] [--task PROMPT] [--dir PATH] [--on MACHINE] [agent|cmd ...]
      Create a git worktree and open a ship workspace pointed at it.
  rm <branch|path> [--delete-branch] [--force] [--keep] [--dir PATH] [--on MACHINE]
      Close any linked ship workspace and remove the git worktree.
  prune [--dry-run] [--close-orphans] [--dir PATH] [--on MACHINE]
      Prune stale git worktree refs and optionally close orphaned workspaces.`

func runWorktree(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if len(args) > 0 && hasHelpFlag(args[:1]) {
		fmt.Fprintln(stdout, worktreeUsage)
		return 0
	}
	action := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch action {
	case "ls", "list":
		return runWorktreeList(ctx, rest, opts, stdout, stderr)
	case "new", "add", "create":
		return runWorktreeNew(ctx, rest, opts, stdout, stderr)
	case "rm", "remove", "delete":
		return runWorktreeRemove(ctx, rest, opts, stdout, stderr)
	case "prune":
		return runWorktreePrune(ctx, rest, opts, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ship worktree: unknown action %q (want ls|new|rm|prune)\n", action)
		return 2
	}
}

func runWorktreeList(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship wt ls [--dir PATH] [--on MACHINE] [--no-status] [--json]")
		return 0
	}
	var dir, machine string
	withStatus := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dir" || a == "--folder" || a == "--cwd" || a == "-C":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt ls: %s requires a value\n", a)
				return 2
			}
			dir, i = val, next
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--folder="):
			dir = strings.TrimPrefix(a, "--folder=")
		case strings.HasPrefix(a, "--cwd="):
			dir = strings.TrimPrefix(a, "--cwd=")
		case a == "--on" || a == "--machine":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt ls: %s requires a value\n", a)
				return 2
			}
			machine, i = val, next
		case strings.HasPrefix(a, "--on="):
			machine = strings.TrimPrefix(a, "--on=")
		case strings.HasPrefix(a, "--machine="):
			machine = strings.TrimPrefix(a, "--machine=")
		case a == "--no-status":
			withStatus = false
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship wt ls: unknown flag %q\n", a)
			return 2
		default:
			if dir == "" {
				dir = a
			} else {
				fmt.Fprintf(stderr, "ship wt ls: unexpected argument %q\n", a)
				return 2
			}
		}
	}

	cmdArgs := map[string]any{"status": withStatus}
	if dir != "" {
		cmdArgs["folder"] = dir
	}
	if machine != "" {
		cmdArgs["machine"] = machine
	}

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rep, err := control.Send(reqCtx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "worktree.list",
		Args:           cmdArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	cancel()
	if err == nil {
		if !rep.OK {
			fmt.Fprintf(stderr, "ship wt ls: %s\n", rep.Error)
			return 1
		}
		if opts.wantJSON() {
			return writeRawJSON(stdout, rep.Data)
		}
		formatWorktreeListResult(stdout, rep.Data)
		return 0
	}
	if !errors.Is(err, control.ErrDialFailed) {
		fmt.Fprintf(stderr, "ship wt ls: %v\n", err)
		return 1
	}

	// Headless fallback for local repositories when no ship TUI is attached.
	if machine != "" {
		fmt.Fprintf(stderr, "ship wt ls: remote machine %q requires a running ship TUI (%v)\n", state.MaskTargetIP(machine), err)
		return 1
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	meta, wts, lerr := workspace.ListWorktrees(ctx, workspace.LocalExecutor{}, "", dir, withStatus)
	if lerr != nil {
		fmt.Fprintf(stderr, "ship wt ls: %v\n", lerr)
		return 1
	}
	payload := map[string]any{
		"repo":      meta,
		"machine":   "",
		"worktrees": wts,
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, payload)
	}
	raw, _ := json.Marshal(payload)
	formatWorktreeListResult(stdout, raw)
	return 0
}

func runWorktreeNew(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship wt new <branch> [--layout sibling|dedicated] [--path DIR] [--base REF] [--name NAME] [--recipe NAME] [--copy FILE ...] [--no-setup] [--trust-hooks] [--no-focus] [--raw] [--task PROMPT] [--dir PATH] [--on MACHINE] [agent|cmd ...]")
		return 0
	}
	var (
		branch, base, dir, machine, wtLayout, explicitPath, name, recipe, task string
		copyFiles                                                              []string
		noSetup, trustHooks, rawFlag                                           bool
		focus                                                                  = true
		pos                                                                    []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if branch != "" && len(pos) > 0 {
			pos = append(pos, a)
			continue
		}
		switch {
		case a == "--layout" || a == "-l":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value (sibling|dedicated)\n", a)
				return 2
			}
			wtLayout, i = val, next
		case strings.HasPrefix(a, "--layout="):
			wtLayout = strings.TrimPrefix(a, "--layout=")
		case a == "--path" || a == "-p":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value\n", a)
				return 2
			}
			explicitPath, i = val, next
		case strings.HasPrefix(a, "--path="):
			explicitPath = strings.TrimPrefix(a, "--path=")
		case a == "--base" || a == "-b":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value\n", a)
				return 2
			}
			base, i = val, next
		case strings.HasPrefix(a, "--base="):
			base = strings.TrimPrefix(a, "--base=")
		case a == "--name" || a == "-n":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value\n", a)
				return 2
			}
			name, i = val, next
		case strings.HasPrefix(a, "--name="):
			name = strings.TrimPrefix(a, "--name=")
		case a == "--recipe":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship wt new: --recipe requires a value")
				return 2
			}
			recipe, i = val, next
		case strings.HasPrefix(a, "--recipe="):
			recipe = strings.TrimPrefix(a, "--recipe=")
		case a == "--copy":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship wt new: --copy requires a value")
				return 2
			}
			copyFiles = append(copyFiles, val)
			i = next
		case strings.HasPrefix(a, "--copy="):
			copyFiles = append(copyFiles, strings.TrimPrefix(a, "--copy="))
		case a == "--task":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship wt new: --task requires a value")
				return 2
			}
			task, i = val, next
		case strings.HasPrefix(a, "--task="):
			task = strings.TrimPrefix(a, "--task=")
		case a == "--dir" || a == "--folder" || a == "--cwd" || a == "-C":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value\n", a)
				return 2
			}
			dir, i = val, next
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--folder="):
			dir = strings.TrimPrefix(a, "--folder=")
		case strings.HasPrefix(a, "--cwd="):
			dir = strings.TrimPrefix(a, "--cwd=")
		case a == "--on" || a == "--machine":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt new: %s requires a value\n", a)
				return 2
			}
			machine, i = val, next
		case strings.HasPrefix(a, "--on="):
			machine = strings.TrimPrefix(a, "--on=")
		case strings.HasPrefix(a, "--machine="):
			machine = strings.TrimPrefix(a, "--machine=")
		case a == "--no-setup":
			noSetup = true
		case a == "--trust-hooks":
			trustHooks = true
		case a == "--no-focus":
			focus = false
		case a == "--focus":
			focus = true
		case a == "--raw":
			rawFlag = true
		case strings.HasPrefix(a, "-"):
			if branch == "" {
				fmt.Fprintf(stderr, "ship wt new: unknown flag %q\n", a)
				return 2
			}
			pos = append(pos, a)
		default:
			if branch == "" {
				branch = a
			} else {
				pos = append(pos, a)
			}
		}
	}

	if branch == "" {
		fmt.Fprintln(stderr, "ship wt new: missing <branch> (usage: ship wt new <branch> [flags] [agent|cmd ...])")
		return 2
	}
	if wtLayout != "" {
		if norm, ok := config.NormalizeWorktreeLayout(wtLayout); !ok {
			fmt.Fprintf(stderr, "ship wt new: invalid --layout %q (want sibling|dedicated)\n", wtLayout)
			return 2
		} else {
			wtLayout = norm
		}
	}

	cmdArgs := map[string]any{
		"branch": branch,
		"focus":  focus,
	}
	if base != "" {
		cmdArgs["base"] = base
	}
	if dir != "" {
		cmdArgs["folder"] = dir
	}
	if machine != "" {
		cmdArgs["machine"] = machine
	}
	if wtLayout != "" {
		cmdArgs["layout"] = wtLayout
	}
	if explicitPath != "" {
		cmdArgs["path"] = explicitPath
	}
	if name != "" {
		cmdArgs["name"] = name
	}
	if recipe != "" {
		cmdArgs["recipe"] = recipe
	}
	if len(copyFiles) > 0 {
		cmdArgs["copy"] = copyFiles
	}
	if noSetup {
		cmdArgs["no_setup"] = true
	}
	if trustHooks {
		cmdArgs["trust_hooks"] = true
	}
	if argv, resolvedTask, wrapAgent := resolveLaunchArgv(pos, task, rawFlag); len(argv) > 0 {
		cmdArgs["argv"] = argv
		cmdArgs["wrap_agent"] = wrapAgent
		if resolvedTask != "" {
			cmdArgs["task"] = resolvedTask
		}
	} else if task != "" {
		cmdArgs["task"] = task
	}

	reqCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	rep, err := control.Send(reqCtx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "worktree.new",
		Args:           cmdArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	cancel()
	if err == nil {
		if !rep.OK {
			fmt.Fprintf(stderr, "ship wt new: %s\n", rep.Error)
			return 1
		}
		if opts.wantJSON() {
			return writeRawJSON(stdout, rep.Data)
		}
		formatWorktreeNewResult(stdout, rep.Data)
		return 0
	}
	if !errors.Is(err, control.ErrDialFailed) {
		fmt.Fprintf(stderr, "ship wt new: %v\n", err)
		return 1
	}

	// Headless local fallback when no running ship TUI is attached.
	if machine != "" {
		fmt.Fprintf(stderr, "ship wt new: remote machine %q requires a running ship TUI (%v)\n", state.MaskTargetIP(machine), err)
		return 1
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	cfg, _, _ := config.Load(opts.ConfigPath)
	meta, _, ierr := workspace.InspectWorktreeRepo(ctx, workspace.LocalExecutor{}, "", dir)
	if ierr != nil {
		fmt.Fprintf(stderr, "ship wt new: %v\n", ierr)
		return 1
	}
	projCfg, _, projErr := workspace.LoadRepoShipConfig(ctx, workspace.LocalExecutor{}, "", meta.MainRoot)
	merged := config.MergeWorktreeConfig(cfg.Worktree, projCfg.Worktree, config.WorktreeConfig{
		Layout:     wtLayout,
		BaseBranch: base,
		CopyFiles:  copyFiles,
		Recipe:     recipe,
	})
	var extraWarnings []string
	if projErr != nil {
		extraWarnings = append(extraWarnings, projErr.Error())
	}
	if merged.InvalidProjectLayout != "" {
		extraWarnings = append(extraWarnings, fmt.Sprintf("invalid .ship.toml worktree.layout %q; falling back to XDG dedicated path", merged.InvalidProjectLayout))
	}
	setupCmd := merged.Config.SetupCmd
	setupSkippedUntrusted := false
	if noSetup {
		setupCmd = ""
	} else if merged.SetupFromProject && setupCmd != "" {
		canonMain := filepath.Clean(meta.MainRoot)
		if resolved, rerr := filepath.EvalSymlinks(canonMain); rerr == nil {
			canonMain = resolved
		}
		repoKey := config.HookRepoKey("", canonMain)
		if trustHooks {
			if terr := config.TrustWorktreeHook("", repoKey, setupCmd); terr != nil {
				extraWarnings = append(extraWarnings, "could not persist trusted hook: "+terr.Error())
			}
		} else if !config.IsWorktreeHookTrusted("", repoKey, setupCmd) {
			setupCmd = ""
			setupSkippedUntrusted = true
			extraWarnings = append(extraWarnings, "skipped untrusted .ship.toml setup_cmd (re-run with --trust-hooks to allow)")
		}
	}

	wtRes, cerr := workspace.CreateWorktree(ctx, workspace.LocalExecutor{}, workspace.CreateWorktreeParams{
		Dir:                meta.MainRoot,
		Branch:             branch,
		Base:               merged.Config.BaseBranch,
		Layout:             merged.Config.Layout,
		BaseDir:            merged.Config.BaseDir,
		BaseDirFromProject: merged.BaseDirFromProject,
		ExplicitPath:       explicitPath,
		CopyFiles:          merged.Config.CopyFiles,
		SetupCmd:           setupCmd,
	})
	if cerr != nil {
		fmt.Fprintf(stderr, "ship wt new: %v\n", cerr)
		return 1
	}
	wtRes.Warnings = append(extraWarnings, wtRes.Warnings...)
	wtRes.Warnings = append(wtRes.Warnings, "no running ship TUI attached; created git worktree only")

	payload := map[string]any{
		"path":                    wtRes.Path,
		"branch":                  wtRes.Branch,
		"layout":                  wtRes.Layout,
		"repo":                    wtRes.Repo,
		"copied_files":            wtRes.CopiedFiles,
		"warnings":                wtRes.Warnings,
		"setup_ran":               wtRes.SetupRan,
		"setup_skipped_untrusted": setupSkippedUntrusted,
		"setup_error":             wtRes.SetupError,
		"headless":                true,
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, payload)
	}
	raw, _ := json.Marshal(payload)
	formatWorktreeNewResult(stdout, raw)
	return 0
}

func runWorktreeRemove(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship wt rm <branch|path> [--delete-branch] [--force] [--keep] [--dir PATH] [--on MACHINE] [--json]")
		return 0
	}
	var target, dir, machine string
	var force, deleteBranch, deleteBranchSet, keepTerminals bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--force" || a == "-f":
			force = true
		case a == "--delete-branch" || a == "-D":
			deleteBranch = true
			deleteBranchSet = true
		case a == "--keep-branch":
			deleteBranch = false
			deleteBranchSet = true
		case a == "--keep":
			keepTerminals = true
		case a == "--dir" || a == "--folder" || a == "--cwd" || a == "-C":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt rm: %s requires a value\n", a)
				return 2
			}
			dir, i = val, next
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--folder="):
			dir = strings.TrimPrefix(a, "--folder=")
		case strings.HasPrefix(a, "--cwd="):
			dir = strings.TrimPrefix(a, "--cwd=")
		case a == "--on" || a == "--machine":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt rm: %s requires a value\n", a)
				return 2
			}
			machine, i = val, next
		case strings.HasPrefix(a, "--on="):
			machine = strings.TrimPrefix(a, "--on=")
		case strings.HasPrefix(a, "--machine="):
			machine = strings.TrimPrefix(a, "--machine=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship wt rm: unknown flag %q\n", a)
			return 2
		default:
			if target == "" {
				target = a
			} else {
				fmt.Fprintf(stderr, "ship wt rm: unexpected argument %q\n", a)
				return 2
			}
		}
	}
	if target == "" {
		fmt.Fprintln(stderr, "ship wt rm: missing <branch|path>")
		return 2
	}

	cmdArgs := map[string]any{
		"target":         target,
		"force":          force,
		"keep_terminals": keepTerminals,
	}
	if deleteBranchSet {
		cmdArgs["delete_branch"] = deleteBranch
	}
	if dir != "" {
		cmdArgs["folder"] = dir
	}
	if machine != "" {
		cmdArgs["machine"] = machine
	}

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rep, err := control.Send(reqCtx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "worktree.remove",
		Args:           cmdArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	cancel()
	if err == nil {
		if !rep.OK {
			fmt.Fprintf(stderr, "ship wt rm: %s\n", rep.Error)
			return 1
		}
		if opts.wantJSON() {
			return writeRawJSON(stdout, rep.Data)
		}
		formatWorktreeRemoveResult(stdout, rep.Data)
		return 0
	}
	if !errors.Is(err, control.ErrDialFailed) {
		fmt.Fprintf(stderr, "ship wt rm: %v\n", err)
		return 1
	}

	// Headless local fallback.
	if machine != "" {
		fmt.Fprintf(stderr, "ship wt rm: remote machine %q requires a running ship TUI (%v)\n", state.MaskTargetIP(machine), err)
		return 1
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	cfg, _, _ := config.Load(opts.ConfigPath)
	if !deleteBranchSet {
		deleteBranch = cfg.Worktree.DeleteBranchDefault
	}
	meta, wts, lerr := workspace.ListWorktrees(ctx, workspace.LocalExecutor{}, "", dir, true)
	if lerr != nil {
		fmt.Fprintf(stderr, "ship wt rm: %v\n", lerr)
		return 1
	}
	var chosen *workspace.WorktreeInfo
	cleanT := filepath.Clean(target)
	for i := range wts {
		if wts[i].Branch == target || wts[i].Path == target || filepath.Clean(wts[i].Path) == cleanT {
			chosen = &wts[i]
			break
		}
	}
	if chosen == nil {
		fmt.Fprintf(stderr, "ship wt rm: worktree %q not found\n", target)
		return 1
	}
	if chosen.Main {
		fmt.Fprintln(stderr, "ship wt rm: cannot remove the main worktree")
		return 1
	}
	if chosen.DirtyCount > 0 && !force {
		fmt.Fprintf(stderr, "ship wt rm: worktree %q has %d uncommitted change(s); pass --force to remove anyway\n", chosen.Branch, chosen.DirtyCount)
		return 1
	}
	rmRes, rerr := workspace.RemoveWorktree(ctx, workspace.LocalExecutor{}, "", meta.MainRoot, chosen.Path, chosen.Branch, force, deleteBranch)
	if rerr != nil {
		fmt.Fprintf(stderr, "ship wt rm: %v\n", rerr)
		return 1
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, rmRes)
	}
	raw, _ := json.Marshal(rmRes)
	formatWorktreeRemoveResult(stdout, raw)
	return 0
}

func runWorktreePrune(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship wt prune [--dry-run] [--close-orphans] [--dir PATH] [--on MACHINE] [--json]")
		return 0
	}
	var dir, machine string
	var dryRun, closeOrphans bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dry-run" || a == "-n":
			dryRun = true
		case a == "--close-orphans":
			closeOrphans = true
		case a == "--dir" || a == "--folder" || a == "--cwd" || a == "-C":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt prune: %s requires a value\n", a)
				return 2
			}
			dir, i = val, next
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--folder="):
			dir = strings.TrimPrefix(a, "--folder=")
		case strings.HasPrefix(a, "--cwd="):
			dir = strings.TrimPrefix(a, "--cwd=")
		case a == "--on" || a == "--machine":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship wt prune: %s requires a value\n", a)
				return 2
			}
			machine, i = val, next
		case strings.HasPrefix(a, "--on="):
			machine = strings.TrimPrefix(a, "--on=")
		case strings.HasPrefix(a, "--machine="):
			machine = strings.TrimPrefix(a, "--machine=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship wt prune: unknown flag %q\n", a)
			return 2
		default:
			if dir == "" {
				dir = a
			} else {
				fmt.Fprintf(stderr, "ship wt prune: unexpected argument %q\n", a)
				return 2
			}
		}
	}

	cmdArgs := map[string]any{
		"dry_run":       dryRun,
		"close_orphans": closeOrphans,
	}
	if dir != "" {
		cmdArgs["folder"] = dir
	}
	if machine != "" {
		cmdArgs["machine"] = machine
	}

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rep, err := control.Send(reqCtx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "worktree.prune",
		Args:           cmdArgs,
		CallerTerminal: opts.callerTerminal(),
	})
	cancel()
	if err == nil {
		if !rep.OK {
			fmt.Fprintf(stderr, "ship wt prune: %s\n", rep.Error)
			return 1
		}
		if opts.wantJSON() {
			return writeRawJSON(stdout, rep.Data)
		}
		formatWorktreePruneResult(stdout, rep.Data)
		return 0
	}
	if !errors.Is(err, control.ErrDialFailed) {
		fmt.Fprintf(stderr, "ship wt prune: %v\n", err)
		return 1
	}

	// Headless local fallback.
	if machine != "" {
		fmt.Fprintf(stderr, "ship wt prune: remote machine %q requires a running ship TUI (%v)\n", state.MaskTargetIP(machine), err)
		return 1
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	meta, _, ierr := workspace.InspectWorktreeRepo(ctx, workspace.LocalExecutor{}, "", dir)
	if ierr != nil {
		fmt.Fprintf(stderr, "ship wt prune: %v\n", ierr)
		return 1
	}
	prRes, perr := workspace.PruneWorktrees(ctx, workspace.LocalExecutor{}, "", meta.MainRoot, dryRun)
	if perr != nil {
		fmt.Fprintf(stderr, "ship wt prune: %v\n", perr)
		return 1
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, prRes)
	}
	raw, _ := json.Marshal(prRes)
	formatWorktreePruneResult(stdout, raw)
	return 0
}

func formatWorktreeListResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		Repo struct {
			RepoName string `json:"repo_name"`
			MainRoot string `json:"main_root"`
		} `json:"repo"`
		Machine   string `json:"machine"`
		Worktrees []struct {
			Path           string `json:"path"`
			Branch         string `json:"branch"`
			Detached       bool   `json:"detached"`
			HeadOID        string `json:"head_oid"`
			Main           bool   `json:"main"`
			Bare           bool   `json:"bare"`
			Locked         bool   `json:"locked"`
			Prunable       bool   `json:"prunable"`
			DirtyCount     int    `json:"dirty_count"`
			Ahead          int    `json:"ahead"`
			Behind         int    `json:"behind"`
			WorkspaceIndex int    `json:"workspace_index"`
			WorkspaceName  string `json:"workspace_name"`
			AgentCount     int    `json:"agent_count"`
		} `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	if len(res.Worktrees) == 0 {
		fmt.Fprintln(w, "no worktrees found")
		return
	}
	for _, wt := range res.Worktrees {
		mark := "○"
		if wt.WorkspaceIndex > 0 {
			mark = "●"
		}
		kind := "⎇"
		if wt.Main {
			kind = "main"
		}
		br := wt.Branch
		if br == "" {
			if wt.Bare {
				br = "(bare)"
			} else if wt.Detached && len(wt.HeadOID) >= 7 {
				br = "detached@" + wt.HeadOID[:7]
			} else {
				br = filepath.Base(wt.Path)
			}
		}
		var flags []string
		if wt.DirtyCount > 0 {
			flags = append(flags, fmt.Sprintf("±%d", wt.DirtyCount))
		}
		if wt.Ahead > 0 {
			flags = append(flags, fmt.Sprintf("↑%d", wt.Ahead))
		}
		if wt.Behind > 0 {
			flags = append(flags, fmt.Sprintf("↓%d", wt.Behind))
		}
		if wt.Locked {
			flags = append(flags, "locked")
		}
		if wt.Prunable {
			flags = append(flags, "prunable")
		}
		wsTag := ""
		if wt.WorkspaceIndex > 0 {
			wsTag = fmt.Sprintf("[ws%d %s]", wt.WorkspaceIndex, state.MaskTargetIP(wt.WorkspaceName))
		}
		status := strings.Join(flags, " ")
		fmt.Fprintf(w, "%s %-4s %-24s %-12s %-20s %s\n", mark, kind, br, status, wsTag, state.MaskTargetIP(wt.Path))
	}
}

func formatWorktreeNewResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		Path        string   `json:"path"`
		Branch      string   `json:"branch"`
		Layout      string   `json:"layout"`
		Workspace   string   `json:"workspace"`
		Name        string   `json:"name"`
		Terminal    string   `json:"terminal"`
		CopiedFiles []string `json:"copied_files"`
		Warnings    []string `json:"warnings"`
		SetupRan    bool     `json:"setup_ran"`
		SetupError  string   `json:"setup_error"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	if res.Workspace != "" {
		fmt.Fprintf(w, "created worktree %s (%s) -> %s  [workspace %s %q", res.Branch, res.Layout, state.MaskTargetIP(res.Path), res.Workspace, state.MaskTargetIP(res.Name))
		if res.Terminal != "" {
			fmt.Fprintf(w, ", %s", state.MaskTargetIP(res.Terminal))
		}
		fmt.Fprintln(w, "]")
	} else {
		fmt.Fprintf(w, "created worktree %s (%s) -> %s\n", res.Branch, res.Layout, state.MaskTargetIP(res.Path))
	}
	if len(res.CopiedFiles) > 0 {
		fmt.Fprintf(w, "  copied: %s\n", strings.Join(res.CopiedFiles, ", "))
	}
	if res.SetupError != "" {
		fmt.Fprintf(w, "  setup_cmd error: %s\n", state.MaskTargetIP(res.SetupError))
	} else if res.SetupRan {
		fmt.Fprintln(w, "  setup_cmd: ok")
	}
	for _, warn := range res.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", state.MaskTargetIP(warn))
	}
}

func formatWorktreeRemoveResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		Path            string `json:"path"`
		Branch          string `json:"branch"`
		BranchDeleted   bool   `json:"branch_deleted"`
		BranchError     string `json:"branch_error"`
		ClosedWorkspace string `json:"closed_workspace"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	fmt.Fprintf(w, "removed worktree %s (%s)\n", res.Branch, state.MaskTargetIP(res.Path))
	if res.ClosedWorkspace != "" {
		fmt.Fprintf(w, "  closed workspace: %s\n", state.MaskTargetIP(res.ClosedWorkspace))
	}
	if res.BranchDeleted {
		fmt.Fprintf(w, "  deleted branch: %s\n", res.Branch)
	} else if res.BranchError != "" {
		fmt.Fprintf(w, "  branch delete failed: %s\n", res.BranchError)
	}
}

func formatWorktreePruneResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		DryRun           bool     `json:"dry_run"`
		Pruned           []string `json:"pruned"`
		ClosedWorkspaces []string `json:"closed_workspaces"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	if len(res.Pruned) == 0 {
		fmt.Fprintln(w, "no stale worktrees to prune")
		return
	}
	verb := "pruned"
	if res.DryRun {
		verb = "would prune"
	}
	fmt.Fprintf(w, "%s %d worktree entry(s):\n", verb, len(res.Pruned))
	for _, ln := range res.Pruned {
		fmt.Fprintf(w, "  %s\n", state.MaskTargetIP(ln))
	}
	if len(res.ClosedWorkspaces) > 0 {
		fmt.Fprintf(w, "  closed orphan workspaces: %s\n", strings.Join(res.ClosedWorkspaces, ", "))
	}
}
