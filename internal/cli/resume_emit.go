package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/resume"
)

const resumeEmitUsage = `usage: ship resume-emit [flags] [-- <argv...>]

Emit a signed OSC 7577 resume report for herdr-core (when $OSC7577_TOKEN is set)
and record ship.resume_* labels on the current hc terminal for Layer 2 fallback.

Flags:
  --pid <n>            Owner process PID (default: parent PID)
  --cwd <dir>          Absolute working directory for resume
  --agent <key>        Canonical agent key (e.g. claude, codex, antigravity)
  --session <id>       Native agent session ID
  --from-claude-hook   Read session_id and cwd from Claude Code SessionStart JSON on stdin
  --clear              Clear the current terminal's resume command
  --tty <path>         Override TTY device path for OSC 7577 output (default: /dev/tty)`

const resumeUsage = `usage: ship resume [terminal]

Resume interrupted coding agent(s) in a running ship session (Layer 2 fallback).
Without arguments, resumes all safely resumable interrupted panes.`

func runResume(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, resumeUsage)
		return 0
	}
	cmdArgs := map[string]any{}
	if len(args) > 1 {
		fmt.Fprintf(stderr, "ship resume: unexpected argument %q\n", args[1])
		return 2
	}
	if len(args) == 1 {
		cmdArgs["terminal"] = args[0]
	}
	rep, err := sendControl(ctx, opts, control.Request{
		Op:      "do",
		Command: "agent.resume",
		Args:    cmdArgs,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ship resume: %v\n", err)
		return 1
	}
	if !rep.OK {
		fmt.Fprintf(stderr, "ship resume: %s\n", rep.Error)
		return 1
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, rep.Data)
	}
	var out struct {
		Resumed []string `json:"resumed"`
		Skipped int      `json:"skipped"`
	}
	_ = json.Unmarshal(rep.Data, &out)
	if len(out.Resumed) == 0 {
		if out.Skipped > 0 {
			fmt.Fprintf(stdout, "skipped %d ambiguous pane(s) sharing a folder without session IDs\n", out.Skipped)
		} else {
			fmt.Fprintln(stdout, "no interrupted agents to resume")
		}
		return 0
	}
	fmt.Fprintf(stdout, "resuming %s", strings.Join(out.Resumed, ", "))
	if out.Skipped > 0 {
		fmt.Fprintf(stdout, " (%d ambiguous skipped)", out.Skipped)
	}
	fmt.Fprintln(stdout)
	return 0
}

func runResumeEmit(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	return runResumeEmitWithIO(ctx, args, opts, os.Stdin, stdout, stderr)
}

func runResumeEmitWithIO(ctx context.Context, args []string, opts GlobalOptions, stdin io.Reader, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, resumeEmitUsage)
		return 0
	}

	var (
		pid            = 0
		pidExplicit    = false
		cwd            string
		agentKey       string
		sessionID      string
		fromClaudeHook bool
		clearMode      bool
		ttyPath        = "/dev/tty"
		argv           []string
	)

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			argv = append([]string(nil), args[i+1:]...)
			break
		}
		switch a {
		case "--clear":
			clearMode = true
		case "--from-claude-hook":
			fromClaudeHook = true
		case "--pid":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship resume-emit: --pid requires a value")
				return 2
			}
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v <= 0 {
				fmt.Fprintf(stderr, "ship resume-emit: invalid --pid %q\n", args[i])
				return 2
			}
			pid = v
			pidExplicit = true
		case "--cwd":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship resume-emit: --cwd requires a value")
				return 2
			}
			i++
			cwd = args[i]
		case "--agent":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship resume-emit: --agent requires a value")
				return 2
			}
			i++
			agentKey = strings.ToLower(strings.TrimSpace(args[i]))
		case "--session":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship resume-emit: --session requires a value")
				return 2
			}
			i++
			sessionID = strings.TrimSpace(args[i])
		case "--tty":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship resume-emit: --tty requires a value")
				return 2
			}
			i++
			ttyPath = args[i]
		default:
			fmt.Fprintf(stderr, "ship resume-emit: unknown flag %q (put command args after --)\n", a)
			return 2
		}
	}

	if fromClaudeHook {
		raw, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: read stdin: %v\n", err)
			return 1
		}
		var payload struct {
			SessionID string `json:"session_id"`
			Cwd       string `json:"cwd"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: parse claude hook JSON: %v\n", err)
			return 1
		}
		if agentKey == "" {
			agentKey = "claude"
		}
		if sessionID == "" {
			sessionID = strings.TrimSpace(payload.SessionID)
		}
		if cwd == "" && filepath.IsAbs(payload.Cwd) {
			cwd = payload.Cwd
		}
		if !clearMode && len(argv) == 0 && resume.ValidSessionID(sessionID) {
			argv = []string{"claude", "--resume", sessionID}
		}
	}

	if !clearMode && len(argv) == 0 {
		// Nothing to emit (e.g. hook payload had no session_id); exit cleanly without disrupting the agent.
		if fromClaudeHook {
			return 0
		}
		fmt.Fprintln(stderr, "ship resume-emit: provide --clear or command args after --")
		return 2
	}

	if !pidExplicit {
		pid = resolveHookOwnerPID(os.Getppid())
	}

	// Layer 1: Emit signed OSC 7577 sequence when $OSC7577_TOKEN is present.
	oscEmitted := false
	if token := os.Getenv(resume.TokenEnv); token != "" {
		var seq string
		var err error
		if clearMode {
			seq, err = resume.FormatClear(pid, time.Now(), token)
		} else {
			seq, err = resume.FormatSet(pid, time.Now(), argv, cwd, token)
		}
		if err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: %v\n", err)
			return 1
		}
		// Never fall back to stdout in --from-claude-hook mode (Claude injects hook stdout into context).
		var fallback io.Writer = stdout
		if fromClaudeHook {
			fallback = nil
		}
		if wrote, err := writeOSC7577(ttyPath, fallback, seq); err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: write osc7577: %v\n", err)
			return 1
		} else {
			oscEmitted = wrote
		}
	}

	// Layer 2: Tag hc terminal labels when running inside an hc terminal.
	labelsUpdated := false
	if addr := opts.callerTerminal(); addr != "" {
		labels := map[string]string{}
		if clearMode {
			labels["ship.resume_agent"] = ""
			labels["ship.resume_id"] = ""
			labels["ship.resume_argv"] = ""
		} else {
			if agentKey != "" {
				labels["ship.resume_agent"] = agentKey
			}
			if resume.ValidSessionID(sessionID) {
				labels["ship.resume_id"] = sessionID
			}
			if rawArgv, err := json.Marshal(argv); err == nil {
				labels["ship.resume_argv"] = string(rawArgv)
			}
		}
		if len(labels) > 0 {
			lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			client, err := hc.Connect(lctx, hc.ConnectOptions{
				Socket:   opts.Socket,
				Session:  opts.Session,
				HCBinary: opts.HCBinary,
			})
			if err == nil {
				if err := client.LabelTerminal(lctx, addr, labels); err == nil {
					labelsUpdated = true
				}
				_ = client.Close()
			}
			cancel()
		}
	}

	if opts.wantJSON() && !fromClaudeHook {
		return writePrettyJSON(stdout, map[string]any{
			"osc7577": oscEmitted,
			"labels":  labelsUpdated,
			"clear":   clearMode,
		})
	}
	return 0
}

func writeOSC7577(ttyPath string, fallback io.Writer, seq string) (bool, error) {
	if ttyPath != "" && ttyPath != "-" {
		f, err := os.OpenFile(ttyPath, os.O_WRONLY, 0)
		if err == nil {
			_, werr := io.WriteString(f, seq)
			cerr := f.Close()
			if werr != nil {
				return false, werr
			}
			return true, cerr
		}
	}
	if fallback != nil {
		_, err := io.WriteString(fallback, seq)
		return err == nil, err
	}
	return false, nil
}

// resolveHookOwnerPID walks up from startPID past short-lived `-c` shell wrappers
// (e.g. `sh -c "ship resume-emit ..."`) so herdr-core tracks the live parent agent PID
// rather than an ephemeral hook subshell that exits immediately.
func resolveHookOwnerPID(startPID int) int {
	cur := startPID
	for hop := 0; hop < 8 && cur > 1; hop++ {
		ppid, isWrapper := inspectShellWrapperProc(cur)
		if !isWrapper || ppid <= 1 || ppid == cur {
			break
		}
		cur = ppid
	}
	return cur
}

// inspectShellWrapperProc checks whether pid is a `-c` shell wrapper on Linux via /proc.
// On non-Linux systems (no /proc), it returns (0, false) so resolveHookOwnerPID falls back to PPID.
func inspectShellWrapperProc(pid int) (ppid int, isShellWrapper bool) {
	statRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	statStr := string(statRaw)
	closeParen := strings.LastIndex(statStr, ")")
	if closeParen < 0 || closeParen+2 >= len(statStr) {
		return 0, false
	}
	fields := strings.Fields(statStr[closeParen+2:])
	if len(fields) < 2 {
		return 0, false
	}
	parsedPPID, err := strconv.Atoi(fields[1])
	if err != nil || parsedPPID <= 1 {
		return 0, false
	}
	cmdRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(cmdRaw) == 0 {
		return parsedPPID, false
	}
	parts := strings.Split(strings.TrimRight(string(cmdRaw), "\x00"), "\x00")
	if len(parts) < 2 {
		return parsedPPID, false
	}
	base := strings.TrimPrefix(strings.ToLower(filepath.Base(parts[0])), "-")
	switch base {
	case "sh", "bash", "dash", "zsh", "fish", "ksh", "ash":
	default:
		return parsedPPID, false
	}
	for _, arg := range parts[1:] {
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg[1:], 'c') {
			return parsedPPID, true
		}
	}
	return parsedPPID, false
}
