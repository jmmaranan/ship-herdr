package cli

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/update"
)

//go:embed skill.md
var skillDoc string

// SkillText returns the embedded agent skill manual for `ship --skill`.
func SkillText() string {
	return skillDoc
}

// GlobalOptions carries session/socket targeting and output preferences from main or tests.
type GlobalOptions struct {
	Version             string
	Commit              string
	Session             string
	Socket              string
	ControlSocket       string
	HCBinary            string
	ConfigPath          string
	DiagDir             string
	ExtraEnv            []string
	JSON                bool
	ForceText           bool
	CallerTerminal      string
	StdoutIsTTY         bool
	Stdin               io.Reader
	UpdateCheckOpts     *update.CheckOptions
	RunUpdateCmd        func(ctx context.Context, cmd string, stdout, stderr io.Writer) error
	GHSubmitOpts        *diag.GHSubmitOptions
	OpenURLFn           func(string) error
	CopyClipboardFn     func(string) error
	RunEditorCmd        func(path string) error
	TroubleshootBaseDir string
	DetectAgentsFn      func() []programs.Info
	RunTroubleshootCmd  func(ctx context.Context, dir string, argv []string) error
	HeadlessSendFn      func(ctx context.Context, params hc.SendParams) (hc.SendResult, error)
}

// IsSubcommand reports whether arg is a recognized ship CLI subcommand.
func IsSubcommand(arg string) bool {
	switch arg {
	case "ls", "status", "tab", "split", "pane", "ws", "workspace", "wt", "worktree",
		"focus", "rename", "close", "zoom", "broadcast", "sidebar", "layout",
		"files", "changes", "diff", "history", "drawer", "panels", "recipe",
		"send", "toast", "pin", "unread", "prompt", "pick", "skill", "hook", "resume", "resume-emit", "do", "commands", "completion", "doctor", "report", "update", "help":
		return true
	default:
		return false
	}
}

func (o GlobalOptions) callerTerminal() string {
	if strings.TrimSpace(o.CallerTerminal) != "" {
		return strings.TrimSpace(o.CallerTerminal)
	}
	return strings.TrimSpace(os.Getenv("HC_TERMINAL_ID"))
}

func (o GlobalOptions) wantJSON() bool {
	if o.JSON {
		return true
	}
	if o.ForceText {
		return false
	}
	return !o.StdoutIsTTY
}

func (o GlobalOptions) controlSocketPath() string {
	return control.SocketPath(o.Session, o.Socket, o.ControlSocket)
}

// CheckNested checks whether the current $HC_TERMINAL_ID is already mounted in a live ship TUI
// serving the target session socket, preventing accidental recursive TUI launches.
func CheckNested(ctx context.Context, opts GlobalOptions) (bool, string) {
	caller := opts.callerTerminal()
	if caller == "" {
		return false, ""
	}
	pctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	rep, err := control.Send(pctx, opts.controlSocketPath(), control.Request{
		Op:             "ping",
		CallerTerminal: caller,
	})
	if err != nil || !rep.OK {
		return false, ""
	}
	var pr control.PingResult
	if err := json.Unmarshal(rep.Data, &pr); err != nil {
		return false, ""
	}
	return pr.HasTerminal, caller
}

// Run executes a ship CLI subcommand and returns its process exit code.
func Run(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printHelp(stderr)
		return 2
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "help", "-h", "--help":
		printHelp(stdout)
		return 0
	case "commands":
		rest, opts = extractCommonFlags(rest, opts)
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship commands [--json]")
			return 0
		}
		cmds := control.BuiltinCommands()
		if opts.wantJSON() {
			return writePrettyJSON(stdout, cmds)
		}
		formatCommands(stdout, cmds)
		return 0
	case "completion":
		return runCompletion(rest, opts, stdout, stderr)
	case "doctor":
		return runDoctor(ctx, rest, opts, stdout, stderr)
	case "report":
		return runReport(ctx, rest, opts, stdout, stderr)
	case "prompt":
		return runPrompt(ctx, rest, opts, stdout, stderr)
	case "pick":
		return runPick(ctx, rest, opts, stdout, stderr)
	case "skill":
		return runSkill(rest, opts, stdout, stderr)
	case "hook":
		return runHook(rest, opts, stdout, stderr)
	case "resume":
		return runResume(ctx, rest, opts, stdout, stderr)
	case "resume-emit":
		return runResumeEmit(ctx, rest, opts, stdout, stderr)
	case "update":
		return runUpdate(ctx, rest, opts, stdout, stderr)
	case "ls":
		return runLS(ctx, rest, opts, stdout, stderr)
	case "status":
		return runStatus(ctx, rest, opts, stdout, stderr)
	case "tab":
		return runTab(ctx, rest, opts, stdout, stderr)
	case "split":
		return runSplit(ctx, rest, opts, stdout, stderr)
	case "pane":
		return runPane(ctx, rest, opts, stdout, stderr)
	case "ws", "workspace":
		return runWorkspace(ctx, rest, opts, stdout, stderr)
	case "wt", "worktree":
		return runWorktree(ctx, rest, opts, stdout, stderr)
	case "focus":
		return runFocus(ctx, rest, opts, stdout, stderr)
	case "rename":
		return runRename(ctx, rest, opts, stdout, stderr)
	case "close":
		return runClose(ctx, rest, opts, stdout, stderr)
	case "zoom":
		return runZoom(ctx, rest, opts, stdout, stderr)
	case "broadcast":
		return runBroadcast(ctx, rest, opts, stdout, stderr)
	case "sidebar":
		return runSidebar(ctx, rest, opts, stdout, stderr)
	case "layout":
		return runLayout(ctx, rest, opts, stdout, stderr)
	case "files":
		return runDrawer(ctx, "files", rest, opts, stdout, stderr)
	case "changes", "diff":
		return runDrawer(ctx, "changes", rest, opts, stdout, stderr)
	case "history":
		return runDrawer(ctx, "history", rest, opts, stdout, stderr)
	case "drawer":
		return runDrawer(ctx, "", rest, opts, stdout, stderr)
	case "panels":
		return runPanels(ctx, rest, opts, stdout, stderr)
	case "recipe":
		return runRecipe(ctx, rest, opts, stdout, stderr)
	case "send":
		return runSend(ctx, rest, opts, stdout, stderr)
	case "toast":
		return runToast(ctx, rest, opts, stdout, stderr)
	case "pin":
		return runPin(ctx, rest, opts, stdout, stderr)
	case "unread":
		return runUnread(ctx, rest, opts, stdout, stderr)
	case "do":
		return runDo(ctx, rest, opts, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ship: unknown subcommand %q (run `ship help`)\n", sub)
		return 2
	}
}

func runLS(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship ls [--json]")
		return 0
	}
	if len(args) > 0 {
		fmt.Fprintf(stderr, "ship ls: unexpected argument %q\n", args[0])
		return 2
	}

	// Primary path: query running ship TUI over its control socket.
	rep, err := control.Send(ctx, opts.controlSocketPath(), control.Request{
		Op:             "ls",
		CallerTerminal: opts.callerTerminal(),
	})
	var snap control.LSSnapshot
	if err == nil && rep.OK {
		if uerr := json.Unmarshal(rep.Data, &snap); uerr != nil {
			fmt.Fprintf(stderr, "ship ls: decode response: %v\n", uerr)
			return 1
		}
	} else {
		// Headless fallback: read persisted layout + live terminals directly from herdr-core.
		hs, herr := headlessLS(ctx, opts)
		if herr != nil {
			fmt.Fprintf(stderr, "ship ls: no running ship TUI (%v) and hc fallback failed: %v\n", err, herr)
			return 1
		}
		snap = hs
	}

	if opts.wantJSON() {
		return writePrettyJSON(stdout, snap)
	}
	formatLS(stdout, snap)
	return 0
}

// findLiveHerdrCoreSessionSocket checks standard herdr-core Unix socket paths for a live
// listening named session so headless CLI lookups never trigger `hc connect` to auto-start an
// orphan daemon for a typo'd `--session`, while still allowing legitimately running empty cores.
func findLiveHerdrCoreSessionSocket(session string) (string, bool) {
	if session == "" || session == "." || session == ".." || strings.ContainsAny(session, "/\\") {
		return "", false
	}
	var dirs []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "herdr-core"))
	}
	if stateHome := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); stateHome != "" {
		dirs = append(dirs, filepath.Join(stateHome, "herdr-core"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "state", "herdr-core"),
			filepath.Join(home, "Library", "Application Support", "herdr-core"),
			filepath.Join(home, "Library", "Caches", "herdr-core"),
		)
	}
	tmp := os.TempDir()
	dirs = append(dirs,
		filepath.Join(tmp, fmt.Sprintf("herdr-core-%d", os.Getuid())),
		filepath.Join(tmp, "herdr-core"),
	)
	names := []string{session + ".sock"}
	if session == "default" {
		names = append(names, "core.sock")
	}
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		for _, name := range names {
			cand := filepath.Join(dir, name)
			// #nosec G704 -- probes local Unix domain socket only; session name rejects path separators
			conn, err := net.DialTimeout("unix", cand, 250*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				return cand, true
			}
		}
	}
	return "", false
}

func headlessLS(ctx context.Context, opts GlobalOptions) (control.LSSnapshot, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connectSocket := opts.Socket
	if opts.Session != "" && connectSocket == "" && os.Getenv("HC_SOCKET") == "" && (opts.HCBinary == "" || opts.HCBinary == "hc") {
		sockPath, ok := findLiveHerdrCoreSessionSocket(opts.Session)
		if !ok {
			return control.LSSnapshot{}, fmt.Errorf("session %q not found (no running ship TUI or herdr-core session)", opts.Session)
		}
		connectSocket = sockPath
	}
	client, err := hc.Connect(cctx, hc.ConnectOptions{
		Socket:   connectSocket,
		Session:  opts.Session,
		HCBinary: opts.HCBinary,
		ExtraEnv: opts.ExtraEnv,
	})
	if err != nil {
		return control.LSSnapshot{}, err
	}
	defer client.Close()

	st := state.NewAppState()
	h := client.Hello()
	st.CoreInfo = h.Core
	st.CoreVersion = h.Version
	st.CoreConnected = true

	listRes, err := client.ListTerminals(cctx, hc.ListParams{})
	if err != nil {
		return control.LSSnapshot{}, err
	}
	docRes, _ := client.DocGet(cctx, state.EffectiveDocName(), "")
	machines, _ := client.ListMachines(cctx)
	haDocs := make(map[string]json.RawMessage)
	if ha, err := client.DocGet(cctx, state.HerdrAppDocName, ""); err == nil && len(ha.Value) > 0 && string(ha.Value) != "null" {
		haDocs[""] = ha.Value
	}
	for _, mc := range machines {
		if mc.Name == "" {
			continue
		}
		if ha, err := client.DocGet(cctx, state.HerdrAppDocName, mc.Name); err == nil && len(ha.Value) > 0 && string(ha.Value) != "null" {
			haDocs[mc.Name] = ha.Value
		}
	}
	st.RestoreAndReconcileWithHerdrApp(docRes.Value, haDocs, listRes.Terminals)
	return st.BuildLSSnapshot(false), nil
}

func runStatus(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship status [--json]")
		return 0
	}
	rep, err := sendControl(ctx, opts, control.Request{Op: "status", CallerTerminal: opts.callerTerminal()})
	if err != nil {
		fmt.Fprintf(stderr, "ship status: %v\n", err)
		return 1
	}
	if opts.wantJSON() {
		return writeRawJSON(stdout, rep.Data)
	}
	var st control.StatusSnapshot
	if err := json.Unmarshal(rep.Data, &st); err != nil {
		return writeRawJSON(stdout, rep.Data)
	}
	formatStatus(stdout, st)
	return 0
}

func runTab(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship tab [new] [--name NAME] [--ws WS] [--cwd DIR] [--widget WIDGET] [--task PROMPT] [--raw] [--no-focus] [--json] [agent|template|cmd ...]")
		return 0
	}
	if len(args) > 0 && args[0] == "new" {
		args = args[1:]
	}
	var (
		name, ws, cwd, model, task, widget string
		rawFlag                            bool
		focus                              = true
		pos                                []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(pos) > 0 {
			pos = append(pos, a)
			continue
		}
		switch {
		case a == "--name" || a == "-n":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship tab: %s requires a value\n", a)
				return 2
			}
			name, i = val, next
		case strings.HasPrefix(a, "--name="):
			name = strings.TrimPrefix(a, "--name=")
		case a == "--ws" || a == "--space":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship tab: %s requires a value\n", a)
				return 2
			}
			ws, i = val, next
		case strings.HasPrefix(a, "--ws="):
			ws = strings.TrimPrefix(a, "--ws=")
		case strings.HasPrefix(a, "--space="):
			ws = strings.TrimPrefix(a, "--space=")
		case a == "--cwd" || a == "--folder":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship tab: %s requires a value\n", a)
				return 2
			}
			cwd, i = val, next
		case strings.HasPrefix(a, "--cwd="):
			cwd = strings.TrimPrefix(a, "--cwd=")
		case strings.HasPrefix(a, "--folder="):
			cwd = strings.TrimPrefix(a, "--folder=")
		case a == "--model":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship tab: --model requires a value")
				return 2
			}
			model, i = val, next
		case strings.HasPrefix(a, "--model="):
			model = strings.TrimPrefix(a, "--model=")
		case a == "--widget":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship tab: --widget requires a value")
				return 2
			}
			widget, i = val, next
		case strings.HasPrefix(a, "--widget="):
			widget = strings.TrimPrefix(a, "--widget=")
		case a == "--task":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship tab: --task requires a value\n")
				return 2
			}
			task, i = val, next
		case strings.HasPrefix(a, "--task="):
			task = strings.TrimPrefix(a, "--task=")
		case a == "--raw":
			rawFlag = true
		case a == "--no-focus":
			focus = false
		case a == "--focus":
			focus = true
		case strings.HasPrefix(a, "--focus="):
			if b, err := strconv.ParseBool(strings.TrimPrefix(a, "--focus=")); err == nil {
				focus = b
			}
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship tab: unknown flag %q\n", a)
			return 2
		default:
			pos = append(pos, a)
		}
	}

	if widget != "" {
		if len(pos) > 0 || model != "" || task != "" || rawFlag {
			fmt.Fprintln(stderr, "ship tab: --widget cannot be combined with command, agent, --model, --task, or --raw")
			return 2
		}
		normWidget, ok := config.NormalizeWidgetKind(widget)
		if !ok {
			fmt.Fprintf(stderr, "ship tab: invalid widget %q (want %s)\n", widget, strings.Join(config.ValidWidgetKinds(), "|"))
			return 2
		}
		cmdArgs := map[string]any{"focus": focus, "widget": normWidget}
		if name != "" {
			cmdArgs["name"] = name
		}
		if ws != "" {
			cmdArgs["space"] = ws
		}
		if cwd != "" {
			cmdArgs["folder"] = absIfLocal(cwd)
		}
		return execDo(ctx, "tab.new", cmdArgs, opts, stdout, stderr)
	}
	argv, resolvedTask, wrapAgent := resolveLaunchArgv(pos, task, rawFlag)
	cmdArgs := map[string]any{"focus": focus}
	if name != "" {
		cmdArgs["name"] = name
	}
	if ws != "" {
		cmdArgs["space"] = ws
	}
	if cwd != "" {
		cmdArgs["folder"] = absIfLocal(cwd)
	}
	if len(argv) > 0 {
		cmdArgs["argv"] = argv
	}
	if model != "" {
		cmdArgs["model"] = model
	}
	if resolvedTask != "" {
		cmdArgs["task"] = resolvedTask
	}
	if wrapAgent {
		cmdArgs["wrap_agent"] = true
	}
	return execDo(ctx, "tab.new", cmdArgs, opts, stdout, stderr)
}

func runSplit(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasLongHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship split [-v|-h|--stack|--right|--down] [--pane P] [--cwd DIR] [--widget WIDGET] [--model MODEL] [--task PROMPT] [--raw] [--no-focus] [--json] [agent|template|cmd ...]")
		return 0
	}
	var (
		dir                            = "vertical"
		pane, cwd, model, task, widget string
		stackFlag, rawFlag             bool
		focus                          = true
		pos                            []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(pos) > 0 {
			pos = append(pos, a)
			continue
		}
		switch {
		case a == "-v" || a == "--vertical" || a == "--right":
			dir = "vertical"
		case a == "-h" || a == "--horizontal" || a == "--down":
			dir = "horizontal"
		case a == "--stack":
			stackFlag = true
		case a == "--pane" || a == "-p":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship split: %s requires a value\n", a)
				return 2
			}
			pane, i = val, next
		case strings.HasPrefix(a, "--pane="):
			pane = strings.TrimPrefix(a, "--pane=")
		case a == "--cwd" || a == "--folder":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship split: %s requires a value\n", a)
				return 2
			}
			cwd, i = val, next
		case strings.HasPrefix(a, "--cwd="):
			cwd = strings.TrimPrefix(a, "--cwd=")
		case strings.HasPrefix(a, "--folder="):
			cwd = strings.TrimPrefix(a, "--folder=")
		case a == "--model":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship split: --model requires a value")
				return 2
			}
			model, i = val, next
		case strings.HasPrefix(a, "--model="):
			model = strings.TrimPrefix(a, "--model=")
		case a == "--widget":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship split: --widget requires a value")
				return 2
			}
			widget, i = val, next
		case strings.HasPrefix(a, "--widget="):
			widget = strings.TrimPrefix(a, "--widget=")
		case a == "--task":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship split: --task requires a value")
				return 2
			}
			task, i = val, next
		case strings.HasPrefix(a, "--task="):
			task = strings.TrimPrefix(a, "--task=")
		case a == "--raw":
			rawFlag = true
		case a == "--no-focus":
			focus = false
		case a == "--focus":
			focus = true
		case strings.HasPrefix(a, "--focus="):
			if b, err := strconv.ParseBool(strings.TrimPrefix(a, "--focus=")); err == nil {
				focus = b
			}
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship split: unknown flag %q\n", a)
			return 2
		default:
			pos = append(pos, a)
		}
	}

	if widget != "" {
		if len(pos) > 0 || model != "" || task != "" || rawFlag {
			fmt.Fprintln(stderr, "ship split: --widget cannot be combined with command, agent, --model, --task, or --raw")
			return 2
		}
		normWidget, ok := config.NormalizeWidgetKind(widget)
		if !ok {
			fmt.Fprintf(stderr, "ship split: invalid widget %q (want %s)\n", widget, strings.Join(config.ValidWidgetKinds(), "|"))
			return 2
		}
		cmdArgs := map[string]any{"direction": dir, "focus": focus, "widget": normWidget}
		if stackFlag {
			cmdArgs["stack"] = true
		}
		if pane != "" {
			cmdArgs["pane"] = pane
		}
		if cwd != "" {
			cmdArgs["folder"] = absIfLocal(cwd)
		}
		return execDo(ctx, "pane.split", cmdArgs, opts, stdout, stderr)
	}
	argv, resolvedTask, wrapAgent := resolveLaunchArgv(pos, task, rawFlag)
	cmdArgs := map[string]any{"direction": dir, "focus": focus}
	if stackFlag {
		cmdArgs["stack"] = true
	}
	if pane != "" {
		cmdArgs["pane"] = pane
	}
	if cwd != "" {
		cmdArgs["folder"] = absIfLocal(cwd)
	}
	if len(argv) > 0 {
		cmdArgs["argv"] = argv
	}
	if model != "" {
		cmdArgs["model"] = model
	}
	if resolvedTask != "" {
		cmdArgs["task"] = resolvedTask
	}
	if wrapAgent {
		cmdArgs["wrap_agent"] = true
	}
	return execDo(ctx, "pane.split", cmdArgs, opts, stdout, stderr)
}

func runWorkspace(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if len(args) == 0 || hasHelpFlag(args[:1]) {
		fmt.Fprintln(stdout, "usage: ship ws <new|select|rename|pin|close> [args...]")
		return 0
	}
	action := args[0]
	rest := args[1:]
	switch action {
	case "new":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship ws new [folder] [--name NAME] [--on MACHINE] [--tab TAB] [--cwd DIR] [--model MODEL] [--task PROMPT] [--raw] [--no-focus] [agent|cmd ...]")
			return 0
		}
		var (
			name, machine, tabName, model, task, folder string
			rawFlag                                     bool
			focus                                       = true
			pos                                         []string
		)
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if a == "--" {
				pos = append(pos, rest[i+1:]...)
				break
			}
			if len(pos) > 0 {
				pos = append(pos, a)
				continue
			}
			switch {
			case a == "--name" || a == "-n":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship ws new: %s requires a value\n", a)
					return 2
				}
				name, i = val, next
			case strings.HasPrefix(a, "--name="):
				name = strings.TrimPrefix(a, "--name=")
			case a == "--on" || a == "--machine":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship ws new: %s requires a value\n", a)
					return 2
				}
				machine, i = val, next
			case strings.HasPrefix(a, "--on="):
				machine = strings.TrimPrefix(a, "--on=")
			case strings.HasPrefix(a, "--machine="):
				machine = strings.TrimPrefix(a, "--machine=")
			case a == "--tab":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship ws new: --tab requires a value")
					return 2
				}
				tabName, i = val, next
			case strings.HasPrefix(a, "--tab="):
				tabName = strings.TrimPrefix(a, "--tab=")
			case a == "--cwd" || a == "--folder":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship ws new: %s requires a value\n", a)
					return 2
				}
				folder, i = val, next
			case strings.HasPrefix(a, "--cwd="):
				folder = strings.TrimPrefix(a, "--cwd=")
			case strings.HasPrefix(a, "--folder="):
				folder = strings.TrimPrefix(a, "--folder=")
			case a == "--model":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship ws new: --model requires a value")
					return 2
				}
				model, i = val, next
			case strings.HasPrefix(a, "--model="):
				model = strings.TrimPrefix(a, "--model=")
			case a == "--task":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship ws new: --task requires a value")
					return 2
				}
				task, i = val, next
			case strings.HasPrefix(a, "--task="):
				task = strings.TrimPrefix(a, "--task=")
			case a == "--raw":
				rawFlag = true
			case a == "--no-focus":
				focus = false
			case a == "--focus":
				focus = true
			case strings.HasPrefix(a, "--focus="):
				if b, err := strconv.ParseBool(strings.TrimPrefix(a, "--focus=")); err == nil {
					focus = b
				}
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship ws new: unknown flag %q\n", a)
				return 2
			default:
				if folder == "" {
					folder = a
				} else {
					pos = append(pos, a)
				}
			}
		}
		argv, resolvedTask, wrapAgent := resolveLaunchArgv(pos, task, rawFlag)
		cmdArgs := map[string]any{"focus": focus}
		if name != "" {
			cmdArgs["name"] = name
		}
		if folder != "" {
			if machine == "" {
				folder = absIfLocal(folder)
			}
			cmdArgs["folder"] = folder
		}
		if machine != "" {
			cmdArgs["machine"] = machine
		}
		if tabName != "" {
			cmdArgs["tab"] = tabName
		}
		if len(argv) > 0 {
			cmdArgs["argv"] = argv
		}
		if model != "" {
			cmdArgs["model"] = model
		}
		if resolvedTask != "" {
			cmdArgs["task"] = resolvedTask
		}
		if wrapAgent {
			cmdArgs["wrap_agent"] = true
		}
		return execDo(ctx, "space.new", cmdArgs, opts, stdout, stderr)

	case "select":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship ws select <name|index|id>")
			return 0
		}
		if len(rest) != 1 {
			fmt.Fprintln(stderr, "usage: ship ws select <name|index|id>")
			return 2
		}
		return execDo(ctx, "space.select", map[string]any{"id": rest[0]}, opts, stdout, stderr)

	case "rename":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship ws rename [target] <name>")
			return 0
		}
		if len(rest) == 1 {
			return execDo(ctx, "space.rename", map[string]any{"name": rest[0]}, opts, stdout, stderr)
		}
		if len(rest) == 2 {
			return execDo(ctx, "space.rename", map[string]any{"id": rest[0], "name": rest[1]}, opts, stdout, stderr)
		}
		fmt.Fprintln(stderr, "usage: ship ws rename [target] <name>")
		return 2

	case "pin":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship ws pin [target] [--off|--unpin]")
			return 0
		}
		pinned := true
		var target string
		for _, a := range rest {
			if a == "--off" || a == "--unpin" {
				pinned = false
			} else if strings.HasPrefix(a, "-") {
				fmt.Fprintf(stderr, "ship ws pin: unknown flag %q\n", a)
				return 2
			} else if target == "" {
				target = a
			}
		}
		cmdArgs := map[string]any{"pinned": pinned}
		if target != "" {
			cmdArgs["id"] = target
		}
		return execDo(ctx, "space.pin", cmdArgs, opts, stdout, stderr)

	case "close":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship ws close [target] [--keep]")
			return 0
		}
		keep := false
		var target string
		for _, a := range rest {
			if a == "--keep" {
				keep = true
			} else if target == "" {
				target = a
			}
		}
		cmdArgs := map[string]any{"keep": keep}
		if target != "" {
			cmdArgs["id"] = target
		}
		return execDo(ctx, "space.close", cmdArgs, opts, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "ship ws: unknown subcommand %q (want new|select|rename|pin|close)\n", action)
		return 2
	}
}

func runFocus(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship focus <addr|name|p<id>|ws:<x>|tab:<x>|next|prev|alert>")
		return 0
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: ship focus <addr|name|p<id>|ws:<x>|tab:<x>|next|prev|alert>")
		return 2
	}
	return execDo(ctx, "pane.focus", map[string]any{"target": args[0]}, opts, stdout, stderr)
}

func runRename(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship rename <ws|tab|pane|agent> [target] <name>")
		return 0
	}
	if len(args) < 2 {
		fmt.Fprintln(stderr, "usage: ship rename <ws|tab|pane|agent> [target] <name>")
		return 2
	}
	kind := strings.ToLower(args[0])
	switch kind {
	case "ws", "workspace", "space":
		if len(args) == 2 {
			return execDo(ctx, "space.rename", map[string]any{"name": args[1]}, opts, stdout, stderr)
		}
		return execDo(ctx, "space.rename", map[string]any{"id": args[1], "name": args[2]}, opts, stdout, stderr)
	case "tab":
		if len(args) == 2 {
			return execDo(ctx, "tab.rename", map[string]any{"name": args[1]}, opts, stdout, stderr)
		}
		return execDo(ctx, "tab.rename", map[string]any{"id": args[1], "name": args[2]}, opts, stdout, stderr)
	case "pane":
		if len(args) == 2 {
			return execDo(ctx, "pane.rename", map[string]any{"name": args[1]}, opts, stdout, stderr)
		}
		return execDo(ctx, "pane.rename", map[string]any{"pane": args[1], "name": args[2]}, opts, stdout, stderr)
	case "agent", "term", "terminal":
		if len(args) == 2 {
			return execDo(ctx, "agent.rename", map[string]any{"name": args[1]}, opts, stdout, stderr)
		}
		return execDo(ctx, "agent.rename", map[string]any{"terminal": args[1], "name": args[2]}, opts, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ship rename: unknown kind %q (want ws|tab|pane|agent)\n", kind)
		return 2
	}
}

func runClose(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship close [pane|tab|ws] [target] [--keep]")
		return 0
	}
	keep := false
	var pos []string
	for _, a := range args {
		if a == "--keep" {
			keep = true
		} else if strings.HasPrefix(a, "-") {
			fmt.Fprintf(stderr, "ship close: unknown flag %q\n", a)
			return 2
		} else {
			pos = append(pos, a)
		}
	}
	kind := "pane"
	target := ""
	if len(pos) >= 1 {
		switch strings.ToLower(pos[0]) {
		case "pane", "tab", "ws", "workspace", "space":
			kind = strings.ToLower(pos[0])
			if len(pos) >= 2 {
				target = pos[1]
			}
		default:
			target = pos[0]
		}
	}
	cmdArgs := map[string]any{"keep": keep}
	switch kind {
	case "ws", "workspace", "space":
		if target != "" {
			cmdArgs["id"] = target
		}
		return execDo(ctx, "space.close", cmdArgs, opts, stdout, stderr)
	case "tab":
		if target != "" {
			cmdArgs["id"] = target
		}
		return execDo(ctx, "tab.close", cmdArgs, opts, stdout, stderr)
	default:
		if target != "" {
			cmdArgs["pane"] = target
		}
		return execDo(ctx, "pane.close", cmdArgs, opts, stdout, stderr)
	}
}

func runZoom(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship zoom [--target pane|sidebar|drawer] [on|off|toggle]")
		return 0
	}
	target := ""
	mode := "toggle"
	hasMode := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--target" && i+1 < len(args):
			i++
			target = args[i]
		case strings.HasPrefix(a, "--target="):
			target = strings.TrimPrefix(a, "--target=")
		case a == "--target":
			fmt.Fprintln(stderr, "ship zoom: --target requires a value (pane|sidebar|drawer)")
			return 2
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship zoom: unknown flag %q\n", a)
			return 2
		case !hasMode:
			mode = a
			hasMode = true
		default:
			fmt.Fprintf(stderr, "ship zoom: unexpected argument %q\n", a)
			return 2
		}
	}
	cmdArgs := map[string]any{"mode": mode}
	if target != "" {
		cmdArgs["target"] = target
	}
	return execDo(ctx, "pane.zoom", cmdArgs, opts, stdout, stderr)
}

func runBroadcast(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship broadcast [on|off|toggle]")
		return 0
	}
	mode := "toggle"
	if len(args) > 0 {
		mode = args[0]
	}
	return execDo(ctx, "tab.broadcast", map[string]any{"mode": mode}, opts, stdout, stderr)
}

func runSidebar(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship sidebar [show|hide|toggle] [--group type|agent|none] [--sort attention|updated|name] [--dir asc|desc] [--attention-only[=true|false]]")
		return 0
	}
	cmdArgs := map[string]any{}
	mode := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--group":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship sidebar: --group requires a value")
				return 2
			}
			cmdArgs["group"], i = val, next
		case strings.HasPrefix(a, "--group="):
			cmdArgs["group"] = strings.TrimPrefix(a, "--group=")
		case a == "--sort":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship sidebar: --sort requires a value")
				return 2
			}
			cmdArgs["sort"], i = val, next
		case strings.HasPrefix(a, "--sort="):
			cmdArgs["sort"] = strings.TrimPrefix(a, "--sort=")
		case a == "--dir":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship sidebar: --dir requires a value")
				return 2
			}
			cmdArgs["dir"], i = val, next
		case strings.HasPrefix(a, "--dir="):
			cmdArgs["dir"] = strings.TrimPrefix(a, "--dir=")
		case a == "--attention-only" || a == "--attention_only":
			cmdArgs["attention_only"] = true
		case strings.HasPrefix(a, "--attention-only="):
			b, err := strconv.ParseBool(strings.TrimPrefix(a, "--attention-only="))
			if err != nil {
				fmt.Fprintf(stderr, "ship sidebar: invalid boolean %q\n", a)
				return 2
			}
			cmdArgs["attention_only"] = b
		case strings.HasPrefix(a, "--attention_only="):
			b, err := strconv.ParseBool(strings.TrimPrefix(a, "--attention_only="))
			if err != nil {
				fmt.Fprintf(stderr, "ship sidebar: invalid boolean %q\n", a)
				return 2
			}
			cmdArgs["attention_only"] = b
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship sidebar: unknown flag %q\n", a)
			return 2
		default:
			if mode == "" {
				mode = a
			}
		}
	}
	if mode != "" {
		cmdArgs["mode"] = mode
	} else if len(cmdArgs) == 0 {
		cmdArgs["mode"] = "toggle"
	}
	return execDo(ctx, "ui.sidebar", cmdArgs, opts, stdout, stderr)
}

func runLayout(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship layout [auto|desktop|mobile]")
		return 0
	}
	cmdArgs := map[string]any{}
	if len(args) > 0 {
		cmdArgs["mode"] = args[0]
	}
	return execDo(ctx, "ui.layout", cmdArgs, opts, stdout, stderr)
}

func runDrawer(ctx context.Context, defaultTab string, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		switch defaultTab {
		case "files":
			fmt.Fprintln(stdout, "usage: ship files [open|close|toggle] [--refresh] [--width N]")
		case "changes":
			fmt.Fprintln(stdout, "usage: ship changes [open|close|toggle] [--history] [--refresh] [--width N]")
		case "history":
			fmt.Fprintln(stdout, "usage: ship history [open|close|toggle] [--refresh] [--width N]")
		default:
			fmt.Fprintln(stdout, "usage: ship drawer [files|changes|history] [open|close|toggle] [--history] [--refresh] [--width N]")
		}
		return 0
	}
	cmdArgs := map[string]any{}
	if defaultTab != "" {
		if defaultTab == "history" {
			cmdArgs["tab"] = "changes"
			cmdArgs["history"] = true
		} else {
			cmdArgs["tab"] = defaultTab
		}
	}
	mode := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--refresh" || a == "-r":
			cmdArgs["refresh"] = true
		case a == "--history":
			cmdArgs["tab"] = "changes"
			cmdArgs["history"] = true
		case a == "--close":
			mode = "close"
		case a == "--open":
			mode = "open"
		case a == "--toggle":
			mode = "toggle"
		case a == "--width" || a == "-w":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship drawer: %s requires a value\n", a)
				return 2
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 28 || n > 120 {
				fmt.Fprintf(stderr, "ship drawer: invalid width %q (want 28..120)\n", val)
				return 2
			}
			cmdArgs["width"] = n
			i = next
		case strings.HasPrefix(a, "--width="):
			val := strings.TrimPrefix(a, "--width=")
			n, err := strconv.Atoi(val)
			if err != nil || n < 28 || n > 120 {
				fmt.Fprintf(stderr, "ship drawer: invalid width %q (want 28..120)\n", val)
				return 2
			}
			cmdArgs["width"] = n
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship drawer: unknown flag %q\n", a)
			return 2
		default:
			low := strings.ToLower(a)
			switch low {
			case "files", "file", "changes", "change", "diff", "git":
				cmdArgs["tab"] = low
			case "history", "hist", "log":
				cmdArgs["tab"] = "changes"
				cmdArgs["history"] = true
			case "open", "show", "on", "close", "hide", "off", "toggle":
				mode = low
			default:
				fmt.Fprintf(stderr, "ship drawer: unknown argument %q\n", a)
				return 2
			}
		}
	}
	if mode != "" {
		cmdArgs["mode"] = mode
	} else if _, hasRefresh := cmdArgs["refresh"]; !hasRefresh {
		if _, hasHistory := cmdArgs["history"]; hasHistory {
			cmdArgs["mode"] = "open"
		} else if defaultTab != "" {
			cmdArgs["mode"] = "toggle"
		} else if _, hasTab := cmdArgs["tab"]; !hasTab {
			cmdArgs["mode"] = "toggle"
		}
	}
	return execDo(ctx, "ui.drawer", cmdArgs, opts, stdout, stderr)
}

func runPanels(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship panels [--rotate | --orientation auto|horizontal|vertical] [--swap] [--sidebar-mode split|tabbed|toggle] [--drawer-mode split|tabbed|toggle]")
		return 0
	}
	cmdArgs := map[string]any{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--rotate" || a == "-r":
			cmdArgs["orientation"] = "cycle"
		case a == "--orientation" || a == "-o":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintf(stderr, "ship panels: %s requires a value\n", a)
				return 2
			}
			cmdArgs["orientation"] = val
			i = next
		case strings.HasPrefix(a, "--orientation="):
			cmdArgs["orientation"] = strings.TrimPrefix(a, "--orientation=")
		case a == "--swap" || a == "-s":
			cmdArgs["swap"] = "toggle"
		case strings.HasPrefix(a, "--swap="):
			cmdArgs["swap"] = strings.TrimPrefix(a, "--swap=")
		case a == "--sidebar-mode":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship panels: --sidebar-mode requires a value")
				return 2
			}
			cmdArgs["sidebar_mode"] = val
			i = next
		case strings.HasPrefix(a, "--sidebar-mode="):
			cmdArgs["sidebar_mode"] = strings.TrimPrefix(a, "--sidebar-mode=")
		case a == "--drawer-mode":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship panels: --drawer-mode requires a value")
				return 2
			}
			cmdArgs["drawer_mode"] = val
			i = next
		case strings.HasPrefix(a, "--drawer-mode="):
			cmdArgs["drawer_mode"] = strings.TrimPrefix(a, "--drawer-mode=")
		case a == "swap":
			cmdArgs["swap"] = "toggle"
		case a == "rotate":
			cmdArgs["orientation"] = "cycle"
		case a == "horizontal" || a == "vertical" || a == "auto":
			cmdArgs["orientation"] = a
		default:
			fmt.Fprintf(stderr, "ship panels: unknown argument %q\n", a)
			return 2
		}
	}
	return execDo(ctx, "ui.panels", cmdArgs, opts, stdout, stderr)
}

func runRecipe(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	// Also accept trailing --config PATH / --config=PATH on `ship recipe ...` without stealing
	// --config flags from child commands launched by `ship tab` / `ship split` / `ship space`.
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--config" && i+1 < len(args):
			opts.ConfigPath = args[i+1]
			i++
		case strings.HasPrefix(a, "--config="):
			opts.ConfigPath = strings.TrimPrefix(a, "--config=")
		default:
			filtered = append(filtered, a)
		}
	}
	args = filtered
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship recipe [list [--config FILE] | run <name> [--cwd DIR] [--machine M] [--task PROMPT] [--here] | save <name> [--desc TEXT]]")
		return 0
	}
	action := "list"
	rest := args
	if len(args) > 0 {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch action {
	case "list", "ls":
		if len(rest) > 0 {
			fmt.Fprintf(stderr, "ship recipe list: unexpected argument %q\n", rest[0])
			return 2
		}
		if opts.ConfigPath == "" {
			rep, err := control.Send(ctx, opts.controlSocketPath(), control.Request{
				Op:             "do",
				Command:        "ui.recipe",
				Args:           map[string]any{"action": "list"},
				CallerTerminal: opts.callerTerminal(),
			})
			if err == nil && rep.OK {
				if opts.wantJSON() {
					return writeRawJSON(stdout, rep.Data)
				}
				formatDoResult(stdout, "ui.recipe", rep.Data)
				return 0
			}
		}
		// Offline fallback (or explicit --config): read recipes directly from config.toml.
		cfg, _, _ := config.Load(opts.ConfigPath)
		recipes := cfg.Recipes
		if recipes == nil {
			recipes = []config.RecipeConfig{}
		}
		payload := map[string]any{"action": "list", "recipes": recipes}
		if opts.wantJSON() {
			return writePrettyJSON(stdout, payload)
		}
		raw, _ := json.Marshal(payload)
		formatDoResult(stdout, "ui.recipe", raw)
		return 0

	case "run", "launch":
		var (
			name, cwd, machine, task string
			here                     bool
		)
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--cwd" || a == "--folder":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship recipe run: %s requires a value\n", a)
					return 2
				}
				cwd, i = val, next
			case strings.HasPrefix(a, "--cwd="):
				cwd = strings.TrimPrefix(a, "--cwd=")
			case strings.HasPrefix(a, "--folder="):
				cwd = strings.TrimPrefix(a, "--folder=")
			case a == "--machine" || a == "--on":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship recipe run: %s requires a value\n", a)
					return 2
				}
				machine, i = val, next
			case strings.HasPrefix(a, "--machine="):
				machine = strings.TrimPrefix(a, "--machine=")
			case strings.HasPrefix(a, "--on="):
				machine = strings.TrimPrefix(a, "--on=")
			case a == "--task" || a == "-t":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship recipe run: %s requires a value\n", a)
					return 2
				}
				task, i = val, next
			case strings.HasPrefix(a, "--task="):
				task = strings.TrimPrefix(a, "--task=")
			case a == "--here":
				here = true
			case strings.HasPrefix(a, "--here="):
				b, err := strconv.ParseBool(strings.TrimPrefix(a, "--here="))
				if err != nil {
					fmt.Fprintf(stderr, "ship recipe run: invalid boolean %q\n", a)
					return 2
				}
				here = b
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship recipe run: unknown flag %q\n", a)
				return 2
			default:
				if name == "" {
					name = a
				} else {
					fmt.Fprintf(stderr, "ship recipe run: unexpected argument %q\n", a)
					return 2
				}
			}
		}
		if name == "" {
			fmt.Fprintln(stderr, "usage: ship recipe run <name> [--cwd DIR] [--machine M] [--task PROMPT] [--here]")
			return 2
		}
		cmdArgs := map[string]any{"action": "run", "name": name, "here": here}
		if cwd != "" {
			if machine == "" {
				cwd = absIfLocal(cwd)
			}
			cmdArgs["cwd"] = cwd
		}
		if machine != "" {
			cmdArgs["machine"] = machine
		}
		if task != "" {
			cmdArgs["task"] = task
		}
		return execDo(ctx, "ui.recipe", cmdArgs, opts, stdout, stderr)

	case "save", "capture":
		var name, desc string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--desc" || a == "--description" || a == "-d":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship recipe save: %s requires a value\n", a)
					return 2
				}
				desc, i = val, next
			case strings.HasPrefix(a, "--desc="):
				desc = strings.TrimPrefix(a, "--desc=")
			case strings.HasPrefix(a, "--description="):
				desc = strings.TrimPrefix(a, "--description=")
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship recipe save: unknown flag %q\n", a)
				return 2
			default:
				if name == "" {
					name = a
				} else {
					fmt.Fprintf(stderr, "ship recipe save: unexpected argument %q\n", a)
					return 2
				}
			}
		}
		if name == "" {
			fmt.Fprintln(stderr, "usage: ship recipe save <name> [--desc TEXT]")
			return 2
		}
		cmdArgs := map[string]any{"action": "save", "name": name}
		if desc != "" {
			cmdArgs["desc"] = desc
		}
		return execDo(ctx, "ui.recipe", cmdArgs, opts, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "ship recipe: unknown subcommand %q (want list|run|save)\n", action)
		return 2
	}
}

func runToast(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship toast <message> [--error] [--ms N]")
		return 0
	}
	var (
		isErr bool
		ms    int
		parts []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--error" || a == "-e":
			isErr = true
		case a == "--ms":
			val, next, ok := takeVal(args, i)
			if !ok {
				fmt.Fprintln(stderr, "ship toast: --ms requires a value")
				return 2
			}
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				fmt.Fprintf(stderr, "ship toast: invalid --ms %q\n", val)
				return 2
			}
			ms, i = n, next
		case strings.HasPrefix(a, "--ms="):
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--ms="))
			if err != nil || n <= 0 {
				fmt.Fprintf(stderr, "ship toast: invalid --ms %q\n", a)
				return 2
			}
			ms = n
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "ship toast: unknown flag %q\n", a)
			return 2
		default:
			parts = append(parts, a)
		}
	}
	msg := strings.TrimSpace(strings.Join(parts, " "))
	if msg == "" {
		fmt.Fprintln(stderr, "usage: ship toast <message> [--error] [--ms N]")
		return 2
	}
	cmdArgs := map[string]any{"message": msg, "error": isErr}
	if ms > 0 {
		cmdArgs["ms"] = ms
	}
	return execDo(ctx, "ui.toast", cmdArgs, opts, stdout, stderr)
}

func runPin(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship pin [ws <target>|<terminal>] [--off]")
		return 0
	}
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch strings.ToLower(a) {
		case "ws", "workspace", "space":
			rest := make([]string, 0, len(args))
			rest = append(rest, "pin")
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+1:]...)
			return runWorkspace(ctx, rest, opts, stdout, stderr)
		}
		break
	}
	pinned := true
	var target string
	for _, a := range args {
		if a == "--off" || a == "--unpin" {
			pinned = false
		} else if strings.HasPrefix(a, "-") {
			fmt.Fprintf(stderr, "ship pin: unknown flag %q\n", a)
			return 2
		} else if target == "" {
			target = a
		}
	}
	cmdArgs := map[string]any{"pinned": pinned}
	if target != "" {
		cmdArgs["terminal"] = target
	}
	return execDo(ctx, "agent.pin", cmdArgs, opts, stdout, stderr)
}

func runPane(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if len(args) == 0 || hasLongHelpFlag(args[:1]) || (len(args) == 1 && args[0] == "-h") {
		fmt.Fprint(stdout, `usage:
  ship pane break [target] [--pane ID] [--terminal ADDR] [--focus|--no-focus]
  ship pane move [target] --to <tab|ws> [--pane ID] [--terminal ADDR] [--space <ws>] [--tab <tab>] [-v|-h|--new-tab] [--focus|--no-focus]
  ship pane join <source> [-v|-h]
  ship pane stack [--pane ID] [--target ID]
  ship pane unstack [--pane ID] [-v|-h]
  ship pane layout [equalize|even-h|even-v|main-left|main-top|tiled|rotate|cycle]
`)
		return 0
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	switch sub {
	case "break":
		if hasHelpFlag(rest) {
			fmt.Fprint(stdout, `usage: ship pane break [target] [--pane ID] [--terminal ADDR] [--focus|--no-focus] [--json|--text]

Break a split pane out into its own new tab in the same workspace.
Defaults to --no-focus when breaking a background (unfocused) pane.
`)
			return 0
		}
		cmdArgs := map[string]any{}
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--no-focus":
				cmdArgs["focus"] = false
			case a == "--focus":
				cmdArgs["focus"] = true
			case a == "--pane":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane break: --pane requires a value")
					return 2
				}
				cmdArgs["pane"], i = val, next
			case strings.HasPrefix(a, "--pane="):
				cmdArgs["pane"] = strings.TrimPrefix(a, "--pane=")
			case a == "--terminal":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane break: --terminal requires a value")
					return 2
				}
				cmdArgs["terminal"], i = val, next
			case strings.HasPrefix(a, "--terminal="):
				cmdArgs["terminal"] = strings.TrimPrefix(a, "--terminal=")
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship pane break: unknown flag %q\n", a)
				return 2
			default:
				if _, hasPane := cmdArgs["pane"]; hasPane || cmdArgs["terminal"] != nil {
					fmt.Fprintf(stderr, "ship pane break: unexpected argument %q\n", a)
					return 2
				}
				cmdArgs["pane"] = a
			}
		}
		return execDo(ctx, "pane.break", cmdArgs, opts, stdout, stderr)

	case "move":
		if hasLongHelpFlag(rest) {
			fmt.Fprint(stdout, `usage: ship pane move [target] --to <tab|ws> [--pane ID] [--terminal ADDR] [--space <ws>] [--tab <tab>] [-v|-h|--new-tab] [--focus|--no-focus] [--json|--text]

Move a pane to another tab (as a split) or another workspace (as a new tab).
Defaults to --no-focus when moving a background (unfocused) pane.
`)
			return 0
		}
		cmdArgs := map[string]any{}
		var source string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "-v" || a == "--vertical" || a == "--right":
				cmdArgs["direction"] = "vertical"
			case a == "-h" || a == "--horizontal" || a == "--down":
				cmdArgs["direction"] = "horizontal"
			case a == "--new-tab":
				cmdArgs["new_tab"] = true
			case a == "--no-focus":
				cmdArgs["focus"] = false
			case a == "--focus":
				cmdArgs["focus"] = true
			case a == "--pane":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane move: --pane requires a value")
					return 2
				}
				cmdArgs["pane"], i = val, next
			case strings.HasPrefix(a, "--pane="):
				cmdArgs["pane"] = strings.TrimPrefix(a, "--pane=")
			case a == "--terminal":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane move: --terminal requires a value")
					return 2
				}
				cmdArgs["terminal"], i = val, next
			case strings.HasPrefix(a, "--terminal="):
				cmdArgs["terminal"] = strings.TrimPrefix(a, "--terminal=")
			case a == "--to":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane move: --to requires a value")
					return 2
				}
				cmdArgs["to"], i = val, next
			case strings.HasPrefix(a, "--to="):
				cmdArgs["to"] = strings.TrimPrefix(a, "--to=")
			case a == "--space" || a == "--ws":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintf(stderr, "ship pane move: %s requires a value\n", a)
					return 2
				}
				cmdArgs["space"], i = val, next
			case strings.HasPrefix(a, "--space="):
				cmdArgs["space"] = strings.TrimPrefix(a, "--space=")
			case strings.HasPrefix(a, "--ws="):
				cmdArgs["space"] = strings.TrimPrefix(a, "--ws=")
			case a == "--tab":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane move: --tab requires a value")
					return 2
				}
				cmdArgs["tab"], i = val, next
			case strings.HasPrefix(a, "--tab="):
				cmdArgs["tab"] = strings.TrimPrefix(a, "--tab=")
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship pane move: unknown flag %q\n", a)
				return 2
			default:
				if source == "" && cmdArgs["pane"] == nil && cmdArgs["terminal"] == nil {
					source = a
				} else if _, hasTo := cmdArgs["to"]; !hasTo {
					cmdArgs["to"] = a
				} else {
					fmt.Fprintf(stderr, "ship pane move: unexpected argument %q\n", a)
					return 2
				}
			}
		}
		if source != "" {
			if _, hasTo := cmdArgs["to"]; !hasTo && cmdArgs["space"] == nil && cmdArgs["tab"] == nil {
				cmdArgs["to"] = source
			} else {
				cmdArgs["pane"] = source
			}
		}
		if cmdArgs["to"] == nil && cmdArgs["space"] == nil && cmdArgs["tab"] == nil {
			fmt.Fprintln(stderr, "usage: ship pane move [target] --to <tab|ws> [--pane ID] [--terminal ADDR] [--space <ws>] [--tab <tab>] [-v|-h|--new-tab] [--focus|--no-focus]")
			return 2
		}
		return execDo(ctx, "pane.move", cmdArgs, opts, stdout, stderr)

	case "join":
		if hasLongHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship pane join <source> [-v|-h]")
			return 0
		}
		cmdArgs := map[string]any{}
		var src string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "-v" || a == "--vertical" || a == "--right":
				cmdArgs["direction"] = "vertical"
			case a == "-h" || a == "--horizontal" || a == "--down":
				cmdArgs["direction"] = "horizontal"
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship pane join: unknown flag %q\n", a)
				return 2
			default:
				if src == "" {
					src = a
				} else {
					fmt.Fprintf(stderr, "ship pane join: unexpected argument %q\n", a)
					return 2
				}
			}
		}
		if src == "" {
			fmt.Fprintln(stderr, "usage: ship pane join <source> [-v|-h]")
			return 2
		}
		cmdArgs["source"] = src
		return execDo(ctx, "pane.join", cmdArgs, opts, stdout, stderr)

	case "layout":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship pane layout [equalize|even-h|even-v|main-left|main-top|tiled|rotate|cycle]")
			return 0
		}
		preset := "cycle"
		if len(rest) > 1 {
			fmt.Fprintf(stderr, "ship pane layout: unexpected argument %q\n", rest[1])
			return 2
		}
		if len(rest) == 1 {
			if strings.HasPrefix(rest[0], "-") {
				fmt.Fprintf(stderr, "ship pane layout: unknown flag %q\n", rest[0])
				return 2
			}
			preset = rest[0]
		}
		return execDo(ctx, "pane.layout", map[string]any{"preset": preset}, opts, stdout, stderr)

	case "stack":
		if hasHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship pane stack [pane] [--pane ID] [--target ID] [--focus|--no-focus] [--json|--text]")
			return 0
		}
		cmdArgs := map[string]any{}
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--focus":
				cmdArgs["focus"] = true
			case a == "--no-focus":
				cmdArgs["focus"] = false
			case a == "--pane":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane stack: --pane requires a value")
					return 2
				}
				cmdArgs["pane"], i = val, next
			case strings.HasPrefix(a, "--pane="):
				cmdArgs["pane"] = strings.TrimPrefix(a, "--pane=")
			case a == "--target":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane stack: --target requires a value")
					return 2
				}
				cmdArgs["target"], i = val, next
			case strings.HasPrefix(a, "--target="):
				cmdArgs["target"] = strings.TrimPrefix(a, "--target=")
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship pane stack: unknown flag %q\n", a)
				return 2
			default:
				if _, ok := cmdArgs["pane"]; ok {
					fmt.Fprintf(stderr, "ship pane stack: unexpected argument %q\n", a)
					return 2
				}
				cmdArgs["pane"] = a
			}
		}
		return execDo(ctx, "pane.stack", cmdArgs, opts, stdout, stderr)

	case "unstack":
		if hasLongHelpFlag(rest) {
			fmt.Fprintln(stdout, "usage: ship pane unstack [pane] [--pane ID] [-v|-h] [--focus|--no-focus] [--json|--text]")
			return 0
		}
		cmdArgs := map[string]any{}
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--focus":
				cmdArgs["focus"] = true
			case a == "--no-focus":
				cmdArgs["focus"] = false
			case a == "-v" || a == "--vertical" || a == "--right":
				cmdArgs["direction"] = "vertical"
			case a == "-h" || a == "--horizontal" || a == "--down":
				cmdArgs["direction"] = "horizontal"
			case a == "--pane":
				val, next, ok := takeVal(rest, i)
				if !ok {
					fmt.Fprintln(stderr, "ship pane unstack: --pane requires a value")
					return 2
				}
				cmdArgs["pane"], i = val, next
			case strings.HasPrefix(a, "--pane="):
				cmdArgs["pane"] = strings.TrimPrefix(a, "--pane=")
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(stderr, "ship pane unstack: unknown flag %q\n", a)
				return 2
			default:
				if _, ok := cmdArgs["pane"]; ok {
					fmt.Fprintf(stderr, "ship pane unstack: unexpected argument %q\n", a)
					return 2
				}
				cmdArgs["pane"] = a
			}
		}
		return execDo(ctx, "pane.unstack", cmdArgs, opts, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "ship pane: unknown subcommand %q (want break|move|join|stack|unstack|layout)\n", sub)
		return 2
	}
}

func runUnread(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, "usage: ship unread [target] [--off|--read|--toggle]")
		return 0
	}
	mode := "unread"
	var target string
	for _, a := range args {
		switch a {
		case "--off", "--read":
			mode = "read"
		case "--toggle", "-t":
			mode = "toggle"
		case "--on", "--unread":
			mode = "unread"
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(stderr, "ship unread: unknown flag %q\n", a)
				return 2
			}
			if target == "" {
				target = a
			} else {
				fmt.Fprintf(stderr, "ship unread: unexpected argument %q\n", a)
				return 2
			}
		}
	}
	cmdArgs := map[string]any{"mode": mode}
	if target != "" {
		cmdArgs["terminal"] = target
	}
	return execDo(ctx, "agent.unread", cmdArgs, opts, stdout, stderr)
}

func runDo(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args[:1]) {
		fmt.Fprintln(stdout, "usage: ship do <command> [--arg value ... | '{json}']")
		return 0
	}
	cmdName := args[0]
	rest, opts := extractCommonFlags(args[1:], opts)
	if hasHelpFlag(rest) {
		for _, spec := range control.BuiltinCommands() {
			if spec.Name == cmdName {
				formatCommands(stdout, []control.CommandSpec{spec})
				return 0
			}
		}
		fmt.Fprintf(stdout, "usage: ship do %s [--arg value ... | '{json}']\n", cmdName)
		return 0
	}
	parsed, err := control.ParseDoArgs(rest)
	if err != nil {
		fmt.Fprintf(stderr, "ship do %s: %v\n", cmdName, err)
		return 2
	}
	return execDo(ctx, cmdName, parsed, opts, stdout, stderr)
}

func execDo(ctx context.Context, command string, args map[string]any, opts GlobalOptions, stdout, stderr io.Writer) int {
	if command == "ui.prompt" || command == "ui.pick" {
		timeout := 5 * time.Minute
		if raw, ok := args["timeout_ms"]; ok {
			var ms int64
			switch v := raw.(type) {
			case float64:
				ms = int64(v)
			case int:
				ms = int64(v)
			case int64:
				ms = v
			}
			if ms > 0 {
				if ms < 1000 {
					ms = 1000
				}
				if ms > 15*60*1000 {
					ms = 15 * 60 * 1000
				}
				timeout = time.Duration(ms) * time.Millisecond
			}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout+2*time.Second)
		defer cancel()
	} else if command == "agent.send" || command == "agent.inbox" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 85*time.Second)
		defer cancel()
	}
	rep, err := sendControl(ctx, opts, control.Request{
		Op:             "do",
		Command:        command,
		Args:           args,
		CallerTerminal: opts.callerTerminal(),
	})
	if err != nil {
		fmt.Fprintf(stderr, "ship %s: %v\n", command, err)
		return 1
	}
	if opts.wantJSON() {
		return writeRawJSON(stdout, rep.Data)
	}
	formatDoResult(stdout, command, rep.Data)
	return 0
}

func sendControl(ctx context.Context, opts GlobalOptions, req control.Request) (control.Reply, error) {
	sock := opts.controlSocketPath()
	rep, err := control.Send(ctx, sock, req)
	if err != nil {
		return control.Reply{}, fmt.Errorf("no running ship TUI at %s (%w); start ship or use `hc` for headless terminals", sock, err)
	}
	if !rep.OK {
		msg := rep.Error
		if msg == "" {
			msg = "command failed"
		}
		return rep, errors.New(msg)
	}
	return rep, nil
}

// resolveLaunchArgv inspects positional command args for `ship tab` / `ship split` / `ship ws new`:
// if the first arg matches a known startable agent (e.g. "claude", "codex", "gemini", "agy") and
// --raw is false, it returns the agent's canonical Run command with wrapAgent=true.
func resolveLaunchArgv(pos []string, taskFlag string, rawFlag bool) (argv []string, task string, wrapAgent bool) {
	if len(pos) == 0 {
		return nil, "", false
	}
	if rawFlag {
		return append([]string(nil), pos...), strings.TrimSpace(taskFlag), false
	}
	first := strings.ToLower(strings.TrimSpace(pos[0]))
	for _, ag := range programs.StartableAgents() {
		if len(ag.Run) == 0 {
			continue
		}
		if strings.EqualFold(ag.Key, first) || strings.EqualFold(ag.Run[0], first) {
			run := append([]string(nil), ag.Run...)
			if len(pos) == 1 {
				return run, strings.TrimSpace(taskFlag), true
			}
			if len(pos) == 2 && strings.TrimSpace(taskFlag) == "" && !strings.HasPrefix(pos[1], "-") {
				return run, strings.TrimSpace(pos[1]), true
			}
			return append(run, pos[1:]...), strings.TrimSpace(taskFlag), true
		}
	}
	return append([]string(nil), pos...), strings.TrimSpace(taskFlag), false
}

func extractCommonFlags(args []string, opts GlobalOptions) ([]string, GlobalOptions) {
	out := make([]string, 0, len(args))
	passthrough := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			passthrough = true
			out = append(out, a)
			continue
		}
		if passthrough {
			out = append(out, a)
			continue
		}
		switch {
		case a == "--json":
			opts.JSON = true
		case a == "--text":
			opts.ForceText = true
		case a == "--session" && i+1 < len(args):
			opts.Session = args[i+1]
			i++
		case strings.HasPrefix(a, "--session="):
			opts.Session = strings.TrimPrefix(a, "--session=")
		case a == "--socket" && i+1 < len(args):
			opts.Socket = args[i+1]
			i++
		case strings.HasPrefix(a, "--socket="):
			opts.Socket = strings.TrimPrefix(a, "--socket=")
		case a == "--control-socket" && i+1 < len(args):
			opts.ControlSocket = args[i+1]
			i++
		case strings.HasPrefix(a, "--control-socket="):
			opts.ControlSocket = strings.TrimPrefix(a, "--control-socket=")
		default:
			out = append(out, a)
		}
	}
	return out, opts
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

func hasLongHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--help" {
			return true
		}
	}
	return false
}

func takeVal(args []string, i int) (string, int, bool) {
	if i+1 >= len(args) {
		return "", i, false
	}
	return args[i+1], i + 1, true
}

func absIfLocal(p string) string {
	if p == "" || strings.HasPrefix(p, "~/") || filepath.IsAbs(p) {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func writePrettyJSON(w io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return 1
	}
	_, _ = w.Write(append(b, '\n'))
	return 0
}

func writeRawJSON(w io.Writer, raw json.RawMessage) int {
	if len(raw) == 0 {
		_, _ = fmt.Fprintln(w, "{}")
		return 0
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		_, _ = w.Write(append(raw, '\n'))
		return 0
	}
	return writePrettyJSON(w, v)
}

func formatLS(w io.Writer, snap control.LSSnapshot) {
	mode := "live"
	if !snap.LiveTUI {
		mode = "headless"
	}
	if snap.CoreVersion != "" {
		fmt.Fprintf(w, "ship (%s · hc %s)\n", mode, snap.CoreVersion)
	} else {
		fmt.Fprintf(w, "ship (%s)\n", mode)
	}
	if len(snap.Workspaces) == 0 {
		fmt.Fprintln(w, "  (no workspaces)")
		if len(snap.Unmounted) == 0 {
			return
		}
	}
	for _, ws := range snap.Workspaces {
		mark := " "
		if ws.Active {
			mark = "▸"
		}
		pinMark := ""
		if ws.Pinned {
			pinMark = "★ "
		}
		loc := ws.Cwd
		if ws.Machine != "" {
			if loc != "" {
				loc = "@" + ws.Machine + ":" + loc
			} else {
				loc = "@" + ws.Machine
			}
		}
		if loc != "" {
			fmt.Fprintf(w, "%s [%d] %s%s  (%s)\n", mark, ws.Index, pinMark, ws.Name, loc)
		} else {
			fmt.Fprintf(w, "%s [%d] %s%s\n", mark, ws.Index, pinMark, ws.Name)
		}
		for _, tab := range ws.Tabs {
			tMark := " "
			if ws.Active && tab.Active {
				tMark = "*"
			}
			extra := ""
			if tab.Zoomed {
				extra = " [zoom]"
			}
			fmt.Fprintf(w, "    %s %d: %s%s\n", tMark, tab.Index, tab.Name, extra)
			for _, p := range tab.Panes {
				pMark := " "
				if ws.Active && tab.Active && p.Focused {
					pMark = "›"
				}
				label := p.Program
				if p.Name != "" {
					label = p.Name
				} else if p.TermName != "" {
					label = p.TermName
				}
				if label == "" {
					label = p.Terminal
				}
				status := p.Status
				if p.Unseen && status == "done" {
					status = "done!"
				}
				if p.StatusMsg != "" && status != "" {
					status += " — " + p.StatusMsg
				}
				if p.PendingResume != nil {
					rTag := "↻ resume " + p.PendingResume.AgentName
					if p.PendingResume.NeedsPick {
						rTag += " (pick)"
					}
					if status != "" {
						status += " · " + rTag
					} else {
						status = rTag
					}
				}
				if p.QueuedMessages > 0 {
					qTag := fmt.Sprintf("✉ %d queued", p.QueuedMessages)
					if status != "" {
						status += " · " + qTag
					} else {
						status = qTag
					}
				}
				pin := ""
				if p.Pinned {
					pin = " ★"
				}
				if status != "" {
					fmt.Fprintf(w, "      %s %-4s %-8s %-18s %s%s\n", pMark, p.PaneID, p.Terminal, label, status, pin)
				} else {
					fmt.Fprintf(w, "      %s %-4s %-8s %s%s\n", pMark, p.PaneID, p.Terminal, label, pin)
				}
				for _, sub := range p.SubAgents {
					sLabel := sub.Name
					if sLabel == "" {
						sLabel = sub.Program
					}
					if sLabel == "" {
						sLabel = sub.Terminal
					}
					sPin := ""
					if sub.Pinned {
						sPin = " ★"
					}
					if sub.Status != "" {
						fmt.Fprintf(w, "          └ %-8s %-18s %s%s\n", sub.Terminal, sLabel, sub.Status, sPin)
					} else {
						fmt.Fprintf(w, "          └ %-8s %s%s\n", sub.Terminal, sLabel, sPin)
					}
				}
			}
		}
	}
	if len(snap.Unmounted) > 0 {
		fmt.Fprintf(w, "\n  Unmounted (%d):\n", len(snap.Unmounted))
		for _, u := range snap.Unmounted {
			label := u.Name
			if label == "" {
				label = u.Program
			}
			if label == "" {
				label = u.Terminal
			}
			status := u.Status
			if u.StatusMsg != "" && status != "" {
				status += " — " + u.StatusMsg
			}
			pin := ""
			if u.Pinned {
				pin = " ★"
			}
			if status != "" {
				fmt.Fprintf(w, "      %-8s %-18s %s%s\n", u.Terminal, label, status, pin)
			} else {
				fmt.Fprintf(w, "      %-8s %s%s\n", u.Terminal, label, pin)
			}
		}
	}
}

func formatStatus(w io.Writer, st control.StatusSnapshot) {
	conn := "connected"
	if st.Reconnecting {
		conn = "reconnecting"
	} else if !st.CoreConnected {
		conn = "disconnected"
	}
	if st.Version != "" {
		fmt.Fprintf(w, "ship %s pid %d · hc %s (%s)\n", st.Version, st.PID, st.CoreVersion, conn)
	} else {
		fmt.Fprintf(w, "ship pid %d · hc %s (%s)\n", st.PID, st.CoreVersion, conn)
	}
	wsDesc := st.ActiveWorkspace
	if st.ActiveWorkspaceIndex > 0 && st.ActiveWorkspaceID != "" {
		wsDesc = fmt.Sprintf("#%d %s (%s)", st.ActiveWorkspaceIndex, st.ActiveWorkspace, st.ActiveWorkspaceID)
	} else if st.ActiveWorkspaceIndex > 0 {
		wsDesc = fmt.Sprintf("#%d %s", st.ActiveWorkspaceIndex, st.ActiveWorkspace)
	} else if st.ActiveWorkspaceID != "" {
		wsDesc = fmt.Sprintf("%s (%s)", st.ActiveWorkspace, st.ActiveWorkspaceID)
	}
	fmt.Fprintf(w, "  workspace: %s (%d total)\n", wsDesc, st.WorkspaceCount)
	zoom := ""
	if st.Zoomed {
		zoom = " [zoomed]"
	}
	if st.Broadcast {
		zoom += " [SYNC]"
	}
	fmt.Fprintf(w, "  tab:       %d: %s%s\n", st.ActiveTabIndex, st.ActiveTab, zoom)
	focusDesc := fmt.Sprintf("%s (%s)", st.FocusedPane, st.FocusedTerminal)
	if st.FocusedProgram != "" {
		focusDesc += " · " + st.FocusedProgram
	}
	if st.FocusedStatus != "" {
		focusDesc += " [" + st.FocusedStatus + "]"
	}
	fmt.Fprintf(w, "  pane:      %s\n", focusDesc)
	panelZoomDesc := ""
	if st.PanelZoom != "" {
		panelZoomDesc = " panel_zoom=" + st.PanelZoom
	}
	queuedDesc := ""
	if st.QueuedMessages > 0 {
		queuedDesc = fmt.Sprintf(" queued=%d", st.QueuedMessages)
	}
	fmt.Fprintf(w, "  ui:        mode=%s layout=%s(mobile=%v) sidebar=%v(%d) drawer=%v(%s)%s window_focused=%v alerts=%d%s\n",
		st.Mode, st.LayoutMode, st.MobileActive, st.SidebarVisible, st.SidebarWidth, st.DrawerOpen, st.DrawerTab, panelZoomDesc, st.WindowFocused, st.Notifications, queuedDesc)
	if st.Modal != "" {
		fmt.Fprintf(w, "  modal:     %s\n", st.Modal)
	}
	if st.ControlSocket != "" {
		fmt.Fprintf(w, "  socket:    %s\n", st.ControlSocket)
	}
}

func formatCommands(w io.Writer, cmds []control.CommandSpec) {
	for _, c := range cmds {
		fmt.Fprintf(w, "%-16s %s\n", c.Name, c.Description)
		for _, a := range c.Args {
			req := ""
			if a.Required {
				req = " (required)"
			}
			fmt.Fprintf(w, "                   --%-12s %-10s %s%s\n", a.Name, a.Type, a.Description, req)
		}
	}
}

func formatDoResult(w io.Writer, command string, raw json.RawMessage) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		fmt.Fprintf(w, "ok: %s\n", command)
		return
	}
	switch command {
	case "space.new":
		fmt.Fprintf(w, "workspace %v (%v, %v, %v)\n", m["name"], m["workspace"], m["pane"], m["terminal"])
	case "tab.new":
		fmt.Fprintf(w, "tab %v (%v, %v)\n", m["tab"], m["pane"], m["terminal"])
	case "pane.split":
		fmt.Fprintf(w, "split %v -> %v (%v)\n", m["direction"], m["pane"], m["terminal"])
	case "pane.focus", "agent.focus", "agent.next", "agent.prev", "agent.alert", "pane.go", "pane.swap", "tab.next", "tab.prev":
		fmt.Fprintf(w, "focused %v (%v · %v / %v)\n", m["focused_terminal"], m["focused_pane"], m["active_workspace"], m["active_tab"])
	case "pane.zoom":
		if pz, _ := m["panel_zoom"].(string); pz != "" {
			fmt.Fprintf(w, "zoomed: %v (panel_zoom=%s)\n", m["zoomed"], pz)
		} else {
			fmt.Fprintf(w, "zoomed: %v\n", m["zoomed"])
		}
	case "pane.break":
		fmt.Fprintf(w, "broke %v (%v) -> %v / %v\n", m["pane"], m["terminal"], m["workspace"], m["tab"])
	case "pane.move":
		fmt.Fprintf(w, "moved %v (%v) -> %v / %v\n", m["pane"], m["terminal"], m["workspace"], m["tab"])
	case "pane.join":
		fmt.Fprintf(w, "joined %v (%v) -> %v / %v\n", m["pane"], m["terminal"], m["workspace"], m["tab"])
	case "pane.layout":
		fmt.Fprintf(w, "pane layout: %v\n", m["preset"])
	case "ui.sidebar":
		fmt.Fprintf(w, "sidebar: visible=%v group=%v sort=%v(%v) attention_only=%v\n",
			m["sidebar_visible"], m["group"], m["sort"], m["dir"], m["attention_only"])
	case "ui.layout":
		fmt.Fprintf(w, "layout: mode=%v mobile_active=%v\n", m["layout_mode"], m["mobile_active"])
	case "ui.drawer":
		fmt.Fprintf(w, "drawer: open=%v tab=%v history=%v mode=%v width=%v\n", m["drawer_open"], m["drawer_tab"], m["history_mode"], m["panel_mode"], m["width"])
	case "ui.panels":
		fmt.Fprintf(w, "panels: orientation=%v(vertical=%v) swapped=%v spaces/herd=%v files/changes=%v\n",
			m["panel_orientation"], m["panel_vertical"], m["panel_swapped"], m["sidebar_panel_mode"], m["drawer_panel_mode"])
	case "ui.recipe":
		formatRecipeResult(w, raw)
	case "worktree.list":
		formatWorktreeListResult(w, raw)
	case "worktree.new":
		formatWorktreeNewResult(w, raw)
	case "worktree.remove":
		formatWorktreeRemoveResult(w, raw)
	case "worktree.prune":
		formatWorktreePruneResult(w, raw)
	case "agent.send":
		formatSendResult(w, raw)
	case "agent.inbox":
		formatInboxResult(w, raw)
	case "ui.toast":
		fmt.Fprintf(w, "toast: %v\n", m["message"])
	case "agent.pin":
		fmt.Fprintf(w, "%v pinned=%v\n", m["terminal"], m["pinned"])
	case "agent.rename":
		if name, _ := m["name"].(string); name == "" {
			fmt.Fprintf(w, "%v name cleared\n", m["terminal"])
		} else {
			fmt.Fprintf(w, "%v renamed to %s\n", m["terminal"], name)
		}
	case "space.select":
		fmt.Fprintf(w, "workspace #%v: %v (%v)\n", m["index"], m["name"], m["workspace"])
	case "space.rename":
		fmt.Fprintf(w, "workspace %v renamed to %v\n", m["workspace"], m["name"])
	case "space.pin":
		if p, ok := m["pinned"].(bool); ok && !p {
			fmt.Fprintf(w, "workspace %v (%v) unpinned\n", m["workspace"], m["name"])
		} else {
			fmt.Fprintf(w, "workspace %v (%v) pinned\n", m["workspace"], m["name"])
		}
	case "space.close":
		fmt.Fprintf(w, "closed workspace %v (killed_terminals=%v)\n", m["closed"], m["killed_terminals"])
	case "tab.select":
		fmt.Fprintf(w, "tab #%v: %v (%v)\n", m["index"], m["name"], m["tab"])
	case "tab.rename":
		fmt.Fprintf(w, "tab %v renamed to %v\n", m["tab"], m["name"])
	case "tab.close":
		fmt.Fprintf(w, "closed tab %v (killed_terminals=%v)\n", m["closed"], m["killed_terminals"])
	case "tab.move":
		fmt.Fprintf(w, "tab moved=%v\n", m["moved"])
	case "tab.broadcast":
		fmt.Fprintf(w, "broadcast=%v (panes=%v)\n", m["broadcast"], m["panes"])
	case "pane.rename":
		fmt.Fprintf(w, "pane %v (%v) renamed to %v\n", m["pane"], m["terminal"], m["name"])
	case "pane.close":
		fmt.Fprintf(w, "closed pane %v (%v, killed_terminal=%v)\n", m["closed"], m["terminal"], m["killed_terminal"])
	case "agent.unread":
		if u, ok := m["unread"].(bool); ok && !u {
			fmt.Fprintf(w, "%v marked read\n", m["terminal"])
		} else {
			fmt.Fprintf(w, "%v marked unread\n", m["terminal"])
		}
	default:
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, m[k]))
		}
		fmt.Fprintf(w, "%s: %s\n", command, strings.Join(parts, " "))
	}
}

func formatRecipeResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		Action    string                `json:"action"`
		Recipe    json.RawMessage       `json:"recipe"`
		Recipes   []config.RecipeConfig `json:"recipes"`
		Workspace string                `json:"workspace"`
		Name      string                `json:"name"`
		Tabs      int                   `json:"tabs"`
		Here      bool                  `json:"here"`
		Saved     bool                  `json:"saved"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	switch res.Action {
	case "list":
		if len(res.Recipes) == 0 {
			fmt.Fprintln(w, "no recipes configured (use `ship recipe save <name>` or add [[recipe]] entries to config.toml)")
			return
		}
		for _, r := range res.Recipes {
			panes := 0
			for _, t := range r.Tabs {
				panes += len(t.Panes)
			}
			extra := fmt.Sprintf("(%d tabs, %d panes)", len(r.Tabs), panes)
			if r.Machine != "" {
				extra += " @" + r.Machine
			}
			if r.Description != "" {
				fmt.Fprintf(w, "%-18s %s  %s\n", r.Name, r.Description, extra)
			} else {
				fmt.Fprintf(w, "%-18s %s\n", r.Name, extra)
			}
		}
	case "run":
		var rName string
		_ = json.Unmarshal(res.Recipe, &rName)
		if res.Here {
			fmt.Fprintf(w, "recipe %s added %d tab(s) to %s (%s)\n", rName, res.Tabs, res.Name, res.Workspace)
		} else {
			fmt.Fprintf(w, "recipe %s launched workspace %s (%s, %d tab(s))\n", rName, res.Name, res.Workspace, res.Tabs)
		}
	case "save":
		var rec config.RecipeConfig
		_ = json.Unmarshal(res.Recipe, &rec)
		fmt.Fprintf(w, "saved recipe %s (%d tab(s))\n", rec.Name, len(rec.Tabs))
	default:
		writeRawJSON(w, raw)
	}
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, `ship — Go TUI workspace manager & CLI powered by herdr-core (hc)

Usage:
  ship [flags]                                 Launch the interactive TUI
  ship ls [--json]                             List workspaces, tabs, panes & agents
  ship status [--json]                         Show live TUI focus, mode & connection status
  ship tab [flags] [agent|template|cmd ...]    Open a new tab (--name, --ws, --cwd, --task, --raw, --no-focus)
  ship split [flags] [agent|template|cmd ...]  Split a pane (-v|-h, --pane, --cwd, --task, --raw, --no-focus)
  ship pane <break|move|join|layout> [args...] Break, move, join panes or apply BSP layout presets
  ship ws <new|select|rename|pin|close> [args...]  Manage workspaces
  ship wt <ls|new|rm|prune> [args...]          Manage git worktrees (alias: ship worktree)
  ship focus <target>                          Focus addr, name, p<id>, ws:<x>, tab:<x>, next, prev, or alert
  ship rename <ws|tab|pane|agent> [target] <name> Rename workspace, tab, pane, or agent
  ship close [pane|tab|ws] [target] [--keep]   Close pane, tab, or workspace
  ship zoom [--target pane|sidebar|drawer] [on|off|toggle] Zoom active pane or panel group
  ship broadcast [on|off|toggle]               Sync keystrokes across visible splits in active tab
  ship sidebar [show|hide|toggle] [flags]      Control sidebar visibility, grouping, sorting & filter
  ship layout [auto|desktop|mobile]            Set or cycle responsive layout mode
  ship files [open|close|toggle] [--refresh]   Toggle or refresh the Files & Changes panel
  ship changes [open|close|toggle] [--history] [--refresh] Open/focus Changes or Git History
  ship history [open|close|toggle] [--refresh] Open/focus Git History in the panel
  ship panels [rotate|swap|--orientation ...]  Rotate (horiz/vert), swap sides, or split/tab panels
  ship recipe [list|run|save] [args...]        List, launch, or capture workspace layout recipes
  ship send [flags] <terminal> [text]          Send via managed FIFO queue & human shield (--list, --admit, --discard, --force, --immediate)
  ship toast <message> [--error] [--ms N]      Show a floating toast banner in the TUI
  ship pin [ws <target>|<terminal>] [--off]    Pin/unpin a workspace or agent
  ship unread [target] [--off|--read|--toggle] Mark an agent unread, read, or toggle (herdr.seen)
  ship do <command> [--arg val ... | '{json}'] Run any ship control command
  ship commands [--json]                       List all 'ship do' commands (works offline)
  ship completion <bash|zsh|fish>              Generate shell completion scripts
  ship doctor [--report|--json|--text]         Check hc daemon, socket, config, terminal & agent health
  ship report [--crash|--logs|--preview|--copy|--browser|--gh|--edit|--tui|--troubleshoot]  Build, inspect logs, troubleshoot, or submit a sanitized bug/crash report
  ship prompt [--title T] [--default V] [msg]  Prompt the user for text input via TUI modal
  ship pick [--title T] [choice1 choice2 ...]  Present a filterable picker modal (or read choices from stdin)
  ship skill install [--target T] [--dir DIR]  Install/update the ship runtime agent skill (SKILL.md)
  ship hook <install|uninstall|status> [agent] Manage agent session-resume hooks (OSC 7577 + fallback)
  ship resume [terminal] / --clear (<t>|--all) Resume interrupted coding agent(s) or clear resume metadata
  ship resume-emit [flags] [-- <argv...>]      Emit OSC 7577 resume report + ship.resume_* labels
  ship update [--check|--dry-run|--version vX] Check for or install ship updates
  ship --skill                                 Print the agent skill guide (ship + hc)
  ship --version                               Print version

Global Flags:
  --session <name>          Target HC_SESSION
  --socket <path>           Direct path to herdr-core Unix socket
  --control-socket <path>   Override ship live control Unix socket (or SHIP_CONTROL_SOCKET)
  --hc <path>               Path to hc executable
  --config <path>           Path to config.toml
  --theme <name>            Override UI theme
  --layout <mode>           Override responsive layout mode (auto, desktop, mobile)
  --json                    Force JSON output on TTY (piped output is JSON automatically)
  --nested                  Allow launching TUI inside an existing ship pane
  --takeover                Claim the session control socket from an existing ship TUI
  --no-install-hc           Do not offer to auto-install herdr-core (hc) when missing
`)
}
