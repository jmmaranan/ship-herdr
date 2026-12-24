package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/resume"
)

const resumeEmitUsage = `usage: ship resume-emit [flags] [-- <argv...>]

Emit a signed OSC 7577 resume report for herdr-core (when $OSC7577_TOKEN is set)
and record ship.resume_* labels on the current hc terminal for Layer 2 fallback.

Flags:
  --pid <n>            Owner process PID (default: parent PID)
  --cwd <dir>          Absolute working directory for resume
  --agent <key>        Canonical agent key (e.g. claude, codex, antigravity, pi)
  --session <id>       Native agent session ID
  --from-claude-hook   Read session_id and cwd from Claude Code SessionStart JSON on stdin
  --from-agy-hook      Read conversationId and cwd from Antigravity hook JSON on stdin (prints {})
  --from-codex-hook    Read session_id and cwd from Codex SessionStart JSON on stdin
  --from-pi-hook       Read session_file/session_id and cwd from Pi extension JSON on stdin
  --clear              Clear the current terminal's resume command
  --tty <path>         Override TTY device path for OSC 7577 output (default: /dev/tty)`

const resumeUsage = `usage: ship resume [terminal]
       ship resume --clear (<terminal> | --all)

Resume interrupted coding agent(s) in a running ship session (Layer 2 fallback),
or clear saved resume metadata and hc ship.resume_* labels with --clear.
Without a terminal argument, resume operates on all safely resumable panes;
--clear requires either a target terminal or --all.`

func runResume(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, resumeUsage)
		return 0
	}
	clearMode := false
	allMode := false
	target := ""
	for _, a := range args {
		switch {
		case a == "--clear":
			clearMode = true
		case a == "--all":
			allMode = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship resume: unknown flag %q\n", a)
			return 2
		case target == "":
			target = a
		default:
			fmt.Fprintf(stderr, "ship resume: unexpected argument %q\n", a)
			return 2
		}
	}
	if allMode && !clearMode {
		fmt.Fprintln(stderr, "ship resume: --all is only valid with --clear")
		return 2
	}
	if clearMode {
		if target != "" && allMode {
			fmt.Fprintln(stderr, "ship resume --clear: cannot combine --all with a terminal argument")
			return 2
		}
		if target == "" && !allMode {
			fmt.Fprintln(stderr, "ship resume --clear: specify a terminal address or pass --all to clear every pane")
			return 2
		}
	}
	cmdArgs := map[string]any{}
	if target != "" {
		cmdArgs["terminal"] = target
	}
	if allMode {
		cmdArgs["all"] = true
	}
	command := "agent.resume"
	if clearMode {
		command = "agent.resume_clear"
	}
	rep, err := sendControl(ctx, opts, control.Request{
		Op:      "do",
		Command: command,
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
	if clearMode {
		var out struct {
			Cleared []string `json:"cleared"`
		}
		_ = json.Unmarshal(rep.Data, &out)
		if len(out.Cleared) == 0 {
			fmt.Fprintln(stdout, "no resume metadata to clear")
			return 0
		}
		fmt.Fprintf(stdout, "cleared resume metadata for %s\n", strings.Join(out.Cleared, ", "))
		return 0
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

	// Pre-scan for --from-agy-hook before flag parsing so every exit path (even malformed flags)
	// honors Antigravity's strict protojson stdout contract (`{}`).
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--from-agy-hook" {
			defer func() {
				_, _ = io.WriteString(stdout, "{}\n")
			}()
			break
		}
	}

	var (
		pid            = 0
		pidExplicit    = false
		cwd            string
		agentKey       string
		sessionID      string
		fromClaudeHook bool
		fromAgyHook    bool
		fromCodexHook  bool
		fromPiHook     bool
		clearMode      bool
		ttyPath        = "/dev/tty"
		ttyExplicit    = false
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
		case "--from-agy-hook":
			fromAgyHook = true
		case "--from-codex-hook":
			fromCodexHook = true
		case "--from-pi-hook":
			fromPiHook = true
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
			ttyExplicit = true
		default:
			fmt.Fprintf(stderr, "ship resume-emit: unknown flag %q (put command args after --)\n", a)
			return 2
		}
	}

	hookModes := 0
	if fromClaudeHook {
		hookModes++
	}
	if fromAgyHook {
		hookModes++
	}
	if fromCodexHook {
		hookModes++
	}
	if fromPiHook {
		hookModes++
	}
	if hookModes > 1 {
		fmt.Fprintln(stderr, "ship resume-emit: specify at most one --from-*-hook flag")
		return 2
	}
	fromHook := hookModes > 0

	if fromClaudeHook {
		raw, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: read stdin: %v\n", err)
			return 1
		}
		var payload struct {
			SessionID     string `json:"session_id"`
			Cwd           string `json:"cwd"`
			HookEventName string `json:"hook_event_name"`
			AgentID       string `json:"agent_id"`
			CursorVersion string `json:"cursor_version"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: parse claude hook JSON: %v\n", err)
			return 1
		}
		// Never clobber the parent Claude session from Cursor-imported hooks, non-SessionStart events, or subagents.
		if os.Getenv("CURSOR_VERSION") != "" || strings.TrimSpace(payload.CursorVersion) != "" || strings.TrimSpace(payload.AgentID) != "" {
			return 0
		}
		if ev := strings.TrimSpace(payload.HookEventName); ev != "" && ev != "SessionStart" {
			return 0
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
			argv = buildHookResumeArgv(opts.ConfigPath, agentKey, sessionID)
		}
	}

	if fromAgyHook {
		raw, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			return 0
		}
		var payload struct {
			ConversationID string   `json:"conversationId"`
			Cwd            string   `json:"cwd"`
			WorkspacePaths []string `json:"workspacePaths"`
			HookEventName  string   `json:"hookEventName"`
			InvocationNum  int      `json:"invocationNum"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return 0
		}
		// PreInvocation fires before every model call within a turn; emit only on the first call (invocationNum == 0)
		// to keep multi-tool turns fast while still re-arming OSC 7577 after --conversation resumes.
		if strings.TrimSpace(payload.HookEventName) == "PreInvocation" && payload.InvocationNum > 0 {
			return 0
		}
		if agentKey == "" {
			agentKey = "antigravity"
		}
		if sessionID == "" {
			sessionID = strings.TrimSpace(payload.ConversationID)
		}
		if cwd == "" {
			if filepath.IsAbs(payload.Cwd) {
				cwd = payload.Cwd
			} else if len(payload.WorkspacePaths) > 0 && filepath.IsAbs(payload.WorkspacePaths[0]) {
				cwd = payload.WorkspacePaths[0]
			}
		}
		if !clearMode && len(argv) == 0 && resume.ValidSessionID(sessionID) {
			argv = buildHookResumeArgv(opts.ConfigPath, agentKey, sessionID)
		}
	}

	if fromCodexHook {
		raw, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: read stdin: %v\n", err)
			return 1
		}
		var payload struct {
			SessionID     string `json:"session_id"`
			Cwd           string `json:"cwd"`
			HookEventName string `json:"hook_event_name"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			fmt.Fprintf(stderr, "ship resume-emit: parse codex hook JSON: %v\n", err)
			return 1
		}
		if ev := strings.TrimSpace(payload.HookEventName); ev != "" && ev != "SessionStart" {
			return 0
		}
		if agentKey == "" {
			agentKey = "codex"
		}
		if sessionID == "" {
			sessionID = strings.TrimSpace(payload.SessionID)
		}
		// Ignore nested sub-agent threads when CODEX_THREAD_ID belongs to a different parent thread.
		if inherited := strings.TrimSpace(os.Getenv("CODEX_THREAD_ID")); inherited != "" && sessionID != "" && inherited != sessionID {
			return 0
		}
		if cwd == "" && filepath.IsAbs(payload.Cwd) {
			cwd = payload.Cwd
		}
		if !clearMode && len(argv) == 0 && resume.ValidSessionID(sessionID) {
			argv = buildHookResumeArgv(opts.ConfigPath, agentKey, sessionID)
		}
	}

	if fromPiHook {
		raw, err := io.ReadAll(io.LimitReader(stdin, (64<<10)+1))
		if err != nil || len(raw) > 64<<10 {
			return 0
		}
		var payload struct {
			HookEventName string  `json:"hook_event_name"`
			Reason        string  `json:"reason"`
			Mode          *string `json:"mode"`
			Persisted     *bool   `json:"persisted"`
			SessionFile   string  `json:"session_file"`
			SessionID     string  `json:"session_id"`
			Cwd           string  `json:"cwd"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return 0
		}
		if payload.Mode != nil && strings.ToLower(strings.TrimSpace(*payload.Mode)) != "tui" {
			return 0
		}
		switch strings.ToLower(strings.TrimSpace(payload.HookEventName)) {
		case "", "session_start", "agent_start":
			// Note: session_shutdown is intentionally ignored (never clears), because Pi
			// emits session_shutdown with reason="quit" on SIGTERM/SIGHUP (reboot/restart).
			if payload.Persisted != nil && !*payload.Persisted {
				return 0
			}
			if agentKey == "" {
				agentKey = "pi"
			}
			if sessionID == "" {
				sf := strings.TrimSpace(payload.SessionFile)
				if filepath.IsAbs(sf) && resume.ValidSessionID(sf) {
					sessionID = sf
				} else if sid := strings.TrimSpace(payload.SessionID); resume.ValidSessionID(sid) {
					sessionID = sid
				}
			}
			if cwd == "" && filepath.IsAbs(payload.Cwd) {
				cwd = payload.Cwd
			}
			if !clearMode && len(argv) == 0 && resume.ValidSessionID(sessionID) {
				argv = buildHookResumeArgv(opts.ConfigPath, agentKey, sessionID)
			}
		default:
			return 0
		}
	}

	if !clearMode && len(argv) == 0 {
		// Nothing to emit (e.g. hook payload had no session_id); exit cleanly without disrupting the agent.
		if fromHook {
			return 0
		}
		fmt.Fprintln(stderr, "ship resume-emit: provide --clear or command args after --")
		return 2
	}

	if !pidExplicit {
		pid = resolveHookOwnerPID(os.Getppid())
		// Defense-in-depth for --from-pi-hook: never allow a headless/ephemeral sub-run
		// (`pi -p`, `--print`, `--no-session`, `--mode json|rpc`) to clobber the parent pane.
		if fromPiHook && isNonInteractivePiArgv(readProcessArgv(pid)) {
			return 0
		}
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
			if fromAgyHook || fromPiHook {
				return 0
			}
			fmt.Fprintf(stderr, "ship resume-emit: %v\n", err)
			return 1
		}
		// Never fall back to stdout in hook modes (agents parse or inject hook stdout).
		var fallback io.Writer = stdout
		if fromHook {
			fallback = nil
		}
		if wrote, err := writeOSC7577(ctx, ttyPath, ttyExplicit, pid, fallback, seq); err != nil {
			if fromAgyHook || fromPiHook {
				return 0
			}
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
			for _, k := range resume.AllLabelKeys {
				labels[k] = ""
			}
		} else {
			if agentKey != "" {
				labels[resume.LabelAgent] = agentKey
			}
			if resume.ValidSessionID(sessionID) {
				labels[resume.LabelID] = sessionID
			}
			if rawArgv, err := json.Marshal(argv); err == nil {
				labels[resume.LabelArgv] = string(rawArgv)
			}
			if pid > 0 {
				labels[resume.LabelOwnerPID] = strconv.Itoa(pid)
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
				if !clearMode {
					if term, gerr := client.GetTerminal(lctx, addr); gerr == nil && term.PID != nil && *term.PID > 0 {
						labels[resume.LabelShellPID] = strconv.FormatUint(uint64(*term.PID), 10)
					}
				}
				if err := client.LabelTerminal(lctx, addr, labels); err == nil {
					labelsUpdated = true
				}
				_ = client.Close()
			}
			cancel()
		}
	}

	if opts.wantJSON() && !fromHook {
		return writePrettyJSON(stdout, map[string]any{
			"osc7577": oscEmitted,
			"labels":  labelsUpdated,
			"clear":   clearMode,
		})
	}
	return 0
}

func buildHookResumeArgv(cfgPath, agentKey, sessionID string) []string {
	info := programs.LookupByName(agentKey)
	run := info.Run
	resumeArgs := info.ResumeArgs
	cfg, _, _ := config.Load(cfgPath)
	overrides := cfg.ProgramOverrides()
	ov, ok := overrides[info.Key]
	if !ok {
		ov, ok = overrides[strings.ToLower(strings.TrimSpace(agentKey))]
	}
	if ok {
		if len(ov.Run) > 0 {
			run = ov.Run
		}
		if len(ov.ResumeArgs) > 0 {
			resumeArgs = ov.ResumeArgs
		}
	}
	if argv := resume.BuildResumeArgv(run, resumeArgs, nil, sessionID, false); len(argv) > 0 {
		return argv
	}
	return nil
}

func openAndWriteTTY(path, seq string) (bool, error) {
	if path == "" || path == "-" {
		return false, nil
	}
	// #nosec G304 -- path is /dev/tty or a verified slave PTY device path resolved from owner PID
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	_, werr := io.WriteString(f, seq)
	cerr := f.Close()
	if werr != nil {
		return false, werr
	}
	return true, cerr
}

func writeOSC7577(ctx context.Context, ttyPath string, ttyExplicit bool, ownerPID int, fallback io.Writer, seq string) (bool, error) {
	return writeOSC7577WithResolver(ctx, ttyPath, ttyExplicit, ownerPID, fallback, seq, resolveProcessTTY)
}

func writeOSC7577WithResolver(
	ctx context.Context,
	ttyPath string,
	ttyExplicit bool,
	ownerPID int,
	fallback io.Writer,
	seq string,
	ttyResolver func(context.Context, int) string,
) (bool, error) {
	if ttyPath != "" && ttyPath != "-" {
		if wrote, err := openAndWriteTTY(ttyPath, seq); err == nil && wrote {
			return true, nil
		}
		// Detached hook runners (e.g. Claude Code spawning hooks with setsid/detached: true)
		// lose their controlling /dev/tty (ENXIO). Fall back to the live owner process's PTY
		// device (e.g. /proc/<ownerPID>/fd/1 -> /dev/pts/N, or `ps -o tty=` on macOS/BSD).
		if !ttyExplicit && ownerPID > 0 && ttyResolver != nil {
			if ownerTTY := ttyResolver(ctx, ownerPID); ownerTTY != "" && ownerTTY != ttyPath {
				if wrote, err := openAndWriteTTY(ownerTTY, seq); err == nil && wrote {
					return true, nil
				}
			}
		}
	}
	if fallback != nil {
		_, err := io.WriteString(fallback, seq)
		return err == nil, err
	}
	return false, nil
}

func isSafeTTYDevicePath(path string) bool {
	if path == "" || path == "/dev/tty" {
		return false
	}
	clean := filepath.Clean(path)
	if clean != path || strings.Contains(clean, "..") {
		return false
	}
	if filepath.Base(clean) == "ptmx" {
		return false
	}
	return strings.HasPrefix(clean, "/dev/pts/") || strings.HasPrefix(clean, "/dev/tty")
}

func isCharDevice(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func parsePSTTYName(raw string) string {
	tty := strings.TrimSpace(raw)
	if tty == "" || tty == "?" || tty == "??" || strings.HasPrefix(tty, "/") || strings.Contains(tty, "..") {
		return ""
	}
	candidate := filepath.Join("/dev", tty)
	if !isSafeTTYDevicePath(candidate) {
		return ""
	}
	return candidate
}

func resolveProcessTTY(ctx context.Context, pid int) string {
	if pid <= 0 {
		return ""
	}
	// Linux fast path: inspect /proc/<pid>/fd/{1,2,0} with zero subprocess overhead.
	for _, fd := range []string{"1", "2", "0"} {
		target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd))
		if err != nil {
			continue
		}
		if isSafeTTYDevicePath(target) && isCharDevice(target) {
			return target
		}
	}
	// Portable fallback for macOS/BSD where /proc is unavailable.
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		pctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		// #nosec G204 -- pid is a positive integer formatted via strconv.Itoa
		out, err := exec.CommandContext(pctx, "ps", "-o", "tty=", "-p", strconv.Itoa(pid)).Output()
		if err == nil {
			if candidate := parsePSTTYName(string(out)); candidate != "" && isCharDevice(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// resolveHookOwnerPID walks up from startPID past short-lived `-c` shell wrappers
// (e.g. `sh -c "ship resume-emit ..."`) so herdr-core tracks the live parent agent PID
// rather than an ephemeral hook subshell that exits immediately.
// Off Linux, inspectShellWrapperProc uses `ps` (bounded to at most 8 hops, ~10ms each).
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

func isShellDashCArgv(parts []string) bool {
	if len(parts) < 2 {
		return false
	}
	base := strings.TrimPrefix(strings.ToLower(filepath.Base(parts[0])), "-")
	switch base {
	case "sh", "bash", "dash", "zsh", "fish", "ksh", "ash":
	default:
		return false
	}
	for _, arg := range parts[1:] {
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg[1:], 'c') {
			return true
		}
	}
	return false
}

// inspectShellWrapperProc checks whether pid is a `-c` shell wrapper (via /proc on Linux,
// or `ps -o ppid=,args=` on macOS/BSD).
func inspectShellWrapperProc(pid int) (ppid int, isShellWrapper bool) {
	if statRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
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
		return parsedPPID, isShellDashCArgv(parts)
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		pctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		// #nosec G204 -- pid is a positive integer formatted via strconv.Itoa
		out, err := exec.CommandContext(pctx, "ps", "-o", "ppid=,args=", "-p", strconv.Itoa(pid)).Output()
		if err == nil {
			fields := strings.Fields(string(out))
			if len(fields) >= 2 {
				parsedPPID, perr := strconv.Atoi(fields[0])
				if perr == nil && parsedPPID > 1 {
					return parsedPPID, isShellDashCArgv(fields[1:])
				}
			}
		}
	}
	return 0, false
}

func readProcessArgv(pid int) []string {
	if pid <= 1 {
		return nil
	}
	if cmdRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && len(cmdRaw) > 0 {
		trimmed := strings.TrimRight(string(cmdRaw), "\x00")
		if trimmed != "" {
			return strings.Split(trimmed, "\x00")
		}
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		pctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		// #nosec G204 -- pid is a positive integer formatted via strconv.Itoa
		out, err := exec.CommandContext(pctx, "ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
		if err == nil {
			return strings.Fields(string(out))
		}
	}
	return nil
}

// isNonInteractivePiArgv reports whether a process argv contains headless or unpersisted
// Pi flags (-p, --print, --no-session, --mode json|rpc) prior to "--".
func isNonInteractivePiArgv(argv []string) bool {
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		if arg == "-p" || arg == "--print" || strings.HasPrefix(arg, "--print=") || arg == "--no-session" {
			return true
		}
		if arg == "--mode" && i+1 < len(argv) {
			m := strings.ToLower(strings.TrimSpace(argv[i+1]))
			if m == "json" || m == "rpc" {
				return true
			}
			i++
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--mode="); ok {
			m := strings.ToLower(strings.TrimSpace(val))
			if m == "json" || m == "rpc" {
				return true
			}
		}
	}
	return false
}
