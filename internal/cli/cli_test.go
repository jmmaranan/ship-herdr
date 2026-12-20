package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
)

func TestMain(m *testing.M) {
	// Scrub inherited live herdr-core / ship environment variables so running
	// `go test ./internal/cli` inside an active ship/hc terminal can never
	// connect to or mutate the developer's live session (Fixes #36).
	for _, key := range []string{
		"HC_TERMINAL_ID",
		"HC_TERMINAL_SOCKET",
		"HC_SOCKET",
		"HC_SESSION",
		"HC_SCOPE",
		"SHIP_CONTROL_SOCKET",
	} {
		_ = os.Unsetenv(key)
	}
	os.Exit(m.Run())
}

func TestResolveLaunchArgvSmartAgentWrapping(t *testing.T) {
	// Known coding agent with task prompt -> wrapped cleanly.
	argv, task, wrap := resolveLaunchArgv([]string{"claude", "fix login race"}, "", false)
	if !wrap || len(argv) != 1 || argv[0] != "claude" || task != "fix login race" {
		t.Fatalf("claude + task: got argv=%#v task=%q wrap=%v", argv, task, wrap)
	}

	// Known coding agent with extra flags -> keep flags, still wrap.
	argv, task, wrap = resolveLaunchArgv([]string{"codex", "--model", "o3"}, "audit", false)
	if !wrap || len(argv) != 4 || argv[0] != "codex" || argv[1] != "--no-daemon" || task != "audit" {
		t.Fatalf("codex + flags: got argv=%#v task=%q wrap=%v", argv, task, wrap)
	}

	// --raw disables agent wrapping.
	argv, task, wrap = resolveLaunchArgv([]string{"claude", "--version"}, "", true)
	if wrap || len(argv) != 2 || argv[0] != "claude" || argv[1] != "--version" {
		t.Fatalf("raw claude: got argv=%#v task=%q wrap=%v", argv, task, wrap)
	}

	// Plain command (not a startable agent) stays unwrapped.
	argv, task, wrap = resolveLaunchArgv([]string{"htop"}, "", false)
	if wrap || len(argv) != 1 || argv[0] != "htop" || task != "" {
		t.Fatalf("plain htop: got argv=%#v task=%q wrap=%v", argv, task, wrap)
	}
}

func TestOfflineCommandsAndSkillOutput(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"commands"}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("commands text exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "pane.split") || !strings.Contains(out.String(), "ui.toast") {
		t.Fatalf("commands text missing expected entries:\n%s", out.String())
	}

	out.Reset()
	code = Run(context.Background(), []string{"commands", "--json"}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("commands json exit %d", code)
	}
	var specs []control.CommandSpec
	if err := json.Unmarshal(out.Bytes(), &specs); err != nil || len(specs) < 15 {
		t.Fatalf("commands json decode failed (%v), len=%d", err, len(specs))
	}

	skill := SkillText()
	if !strings.Contains(skill, "$HC_TERMINAL_ID") || !strings.Contains(skill, "ship split") {
		t.Fatalf("embedded skill.md missing expected guidance")
	}
}

func TestCLISubcommandDispatchAgainstMockControlServer(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sh-cli-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")

	var lastReq control.Request
	srv, err := control.Listen(sock, func(_ context.Context, req control.Request) control.Response {
		lastReq = req
		switch req.Op {
		case "ping":
			return control.Response{OK: true, Data: control.PingResult{PID: 99, HasTerminal: req.CallerTerminal == "t7"}}
		case "ls":
			return control.Response{OK: true, Data: control.LSSnapshot{
				LiveTUI:       true,
				CoreVersion:   "0.1.22",
				CoreConnected: true,
				Workspaces: []control.WorkspaceView{{
					Index: 1, Name: "api", Cwd: "/srv/api", Active: true,
					Tabs: []control.TabView{{
						Index: 1, Name: "Claude Code", Active: true,
						Panes: []control.PaneView{{
							PaneID: "p1", Terminal: "t7", Program: "Claude Code", Status: "working", Pinned: true, Focused: true,
						}},
					}},
				}},
			}}
		case "do":
			return control.Response{OK: true, Data: map[string]any{
				"command":   req.Command,
				"pane":      "p2",
				"terminal":  "t8",
				"direction": req.Args["direction"],
			}}
		default:
			return control.Response{OK: false, Error: "unexpected op"}
		}
	})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()

	baseOpts := GlobalOptions{ControlSocket: sock, CallerTerminal: "t7"}

	// CheckNested detects t7 mounted in live server.
	if nested, who := CheckNested(context.Background(), baseOpts); !nested || who != "t7" {
		t.Fatalf("CheckNested = (%v, %q), want (true, t7)", nested, who)
	}

	// `ship ls` on TTY prints human tree; piped (StdoutIsTTY=false) prints JSON automatically.
	var out, errBuf bytes.Buffer
	ttyOpts := baseOpts
	ttyOpts.StdoutIsTTY = true
	if code := Run(context.Background(), []string{"ls"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ls tty failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Claude Code") || !strings.Contains(out.String(), "★") {
		t.Fatalf("ls tty missing expected fields:\n%s", out.String())
	}

	out.Reset()
	if code := Run(context.Background(), []string{"ls"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ls piped failed (%d): %s", code, errBuf.String())
	}
	var snap control.LSSnapshot
	if err := json.Unmarshal(out.Bytes(), &snap); err != nil || len(snap.Workspaces) != 1 {
		t.Fatalf("ls piped should output JSON, got (%v):\n%s", err, out.String())
	}

	// `ship split -h --no-focus claude "audit"` forwards direction=horizontal, focus=false, wrap_agent=true, caller=t7.
	out.Reset()
	if code := Run(context.Background(), []string{"split", "-h", "--no-focus", "claude", "audit"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("split failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "pane.split" || lastReq.CallerTerminal != "t7" ||
		lastReq.Args["direction"] != "horizontal" || lastReq.Args["focus"] != false ||
		lastReq.Args["wrap_agent"] != true || lastReq.Args["task"] != "audit" {
		t.Fatalf("unexpected split request: %+v", lastReq)
	}

	// `ship toast "All green" --ms 1500`
	out.Reset()
	if code := Run(context.Background(), []string{"toast", "All green", "--ms", "1500"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("toast failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.toast" || lastReq.Args["message"] != "All green" || lastReq.Args["ms"] != float64(1500) {
		t.Fatalf("unexpected toast request: %+v", lastReq)
	}

	// `ship sidebar --group agent --sort updated --dir asc --attention-only` omits mode so visibility is preserved.
	out.Reset()
	if code := Run(context.Background(), []string{"sidebar", "--group", "agent", "--sort", "updated", "--dir", "asc", "--attention-only"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("sidebar view flags failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.sidebar" || lastReq.Args["group"] != "agent" || lastReq.Args["sort"] != "updated" ||
		lastReq.Args["dir"] != "asc" || lastReq.Args["attention_only"] != true {
		t.Fatalf("unexpected sidebar request: %+v", lastReq)
	}
	if _, hasMode := lastReq.Args["mode"]; hasMode {
		t.Fatalf("sidebar view flags should not send mode toggle, got %+v", lastReq.Args)
	}

	// `ship layout mobile` dispatches ui.layout with mode=mobile.
	out.Reset()
	if code := Run(context.Background(), []string{"layout", "mobile"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("layout mobile failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.layout" || lastReq.Args["mode"] != "mobile" {
		t.Fatalf("unexpected layout request: %+v", lastReq)
	}

	// `ship files` and `ship changes --refresh --width 60` dispatch ui.drawer.
	out.Reset()
	if code := Run(context.Background(), []string{"files"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("files failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.drawer" || lastReq.Args["tab"] != "files" || lastReq.Args["mode"] != "toggle" {
		t.Fatalf("unexpected files request: %+v", lastReq)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"changes", "--refresh", "--width", "60"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("changes failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.drawer" || lastReq.Args["tab"] != "changes" ||
		lastReq.Args["refresh"] != true || lastReq.Args["width"] != float64(60) {
		t.Fatalf("unexpected changes request: %+v", lastReq)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"changes", "--history"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("changes --history failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.drawer" || lastReq.Args["tab"] != "changes" || lastReq.Args["history"] != true || lastReq.Args["mode"] != "open" {
		t.Fatalf("unexpected changes --history request: %+v", lastReq)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"history"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("history failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.drawer" || lastReq.Args["tab"] != "changes" || lastReq.Args["history"] != true || lastReq.Args["mode"] != "open" {
		t.Fatalf("unexpected history request: %+v", lastReq)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"panels", "--rotate", "--swap", "--sidebar-mode", "tabbed", "--drawer-mode", "split"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("panels failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.panels" || lastReq.Args["orientation"] != "cycle" ||
		lastReq.Args["swap"] != "toggle" || lastReq.Args["sidebar_mode"] != "tabbed" || lastReq.Args["drawer_mode"] != "split" {
		t.Fatalf("unexpected panels request: %+v", lastReq)
	}

	// `ship zoom --target sidebar on` and `--target=drawer off` dispatch pane.zoom with target + mode.
	out.Reset()
	if code := Run(context.Background(), []string{"zoom", "--target", "sidebar", "on"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("zoom --target sidebar on failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "pane.zoom" || lastReq.Args["target"] != "sidebar" || lastReq.Args["mode"] != "on" {
		t.Fatalf("unexpected zoom sidebar request: %+v", lastReq)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"zoom", "--target=drawer", "off"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("zoom --target=drawer off failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "pane.zoom" || lastReq.Args["target"] != "drawer" || lastReq.Args["mode"] != "off" {
		t.Fatalf("unexpected zoom drawer request: %+v", lastReq)
	}

	// Missing --target value or unknown flag exits 2 before dialing.
	errBuf.Reset()
	if code := Run(context.Background(), []string{"zoom", "--target"}, baseOpts, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 for missing --target value, got %d", code)
	}
	errBuf.Reset()
	if code := Run(context.Background(), []string{"zoom", "--bogus"}, baseOpts, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 for unknown zoom flag, got %d", code)
	}
}

func TestCLIRecipeSubcommandsLiveAndOffline(t *testing.T) {
	if !IsSubcommand("recipe") {
		t.Fatalf("expected IsSubcommand(\"recipe\") == true")
	}
	foundBuiltin := false
	for _, spec := range control.BuiltinCommands() {
		if spec.Name == "ui.recipe" {
			foundBuiltin = true
			break
		}
	}
	if !foundBuiltin {
		t.Fatalf("control.BuiltinCommands() missing ui.recipe")
	}

	dir, err := os.MkdirTemp("/tmp", "sh-cli-rec-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")

	sampleRecipe := config.RecipeConfig{
		Name:        "fullstack",
		Description: "Claude + test watcher",
		Cwd:         "/srv/app",
		Machine:     "dev-box",
		Tabs: []config.RecipeTabConfig{
			{Name: "Code", Panes: []config.RecipePaneConfig{{Agent: "claude"}, {Command: "go test ./...", Split: "vertical"}}},
		},
	}

	var lastReq control.Request
	srv, err := control.Listen(sock, func(_ context.Context, req control.Request) control.Response {
		lastReq = req
		if req.Op == "do" && req.Command == "ui.recipe" {
			switch req.Args["action"] {
			case "list":
				return control.Response{OK: true, Data: map[string]any{
					"action":  "list",
					"recipes": []config.RecipeConfig{sampleRecipe},
				}}
			case "run":
				return control.Response{OK: true, Data: map[string]any{
					"action":    "run",
					"recipe":    req.Args["name"],
					"workspace": "ws-2",
					"name":      "fullstack",
					"tabs":      1,
					"here":      req.Args["here"],
				}}
			case "save":
				return control.Response{OK: true, Data: map[string]any{
					"action": "save",
					"recipe": config.RecipeConfig{
						Name:        req.Args["name"].(string),
						Description: "Saved layout",
						Tabs:        sampleRecipe.Tabs,
					},
				}}
			}
		}
		return control.Response{OK: false, Error: "unexpected request"}
	})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()

	baseOpts := GlobalOptions{ControlSocket: sock, CallerTerminal: "t7"}
	ttyOpts := baseOpts
	ttyOpts.StdoutIsTTY = true

	// 1. `ship recipe` (defaults to list) on TTY prints readable table; piped outputs JSON.
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"recipe"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("recipe list tty failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.recipe" || lastReq.Args["action"] != "list" {
		t.Fatalf("unexpected recipe list req: %+v", lastReq)
	}
	for _, want := range []string{"fullstack", "(1 tabs, 2 panes)", "@dev-box", "Claude + test watcher"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("recipe list tty output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if code := Run(context.Background(), []string{"recipe", "list"}, baseOpts, &out, &errBuf); code != 0 {
		t.Fatalf("recipe list piped failed (%d): %s", code, errBuf.String())
	}
	var listPayload struct {
		Action  string                `json:"action"`
		Recipes []config.RecipeConfig `json:"recipes"`
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil || len(listPayload.Recipes) != 1 || listPayload.Recipes[0].Name != "fullstack" {
		t.Fatalf("unexpected recipe list JSON (%v): %s", err, out.String())
	}

	// 2. `ship recipe run fullstack --cwd /srv/override --machine prod --here`
	out.Reset()
	if code := Run(context.Background(), []string{"recipe", "run", "fullstack", "--cwd", "/srv/override", "--machine", "prod", "--here"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("recipe run failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.recipe" || lastReq.Args["action"] != "run" || lastReq.Args["name"] != "fullstack" ||
		lastReq.Args["cwd"] != "/srv/override" || lastReq.Args["machine"] != "prod" || lastReq.Args["here"] != true {
		t.Fatalf("unexpected recipe run req: %+v", lastReq)
	}
	if !strings.Contains(out.String(), "recipe fullstack added 1 tab(s) to fullstack (ws-2)") {
		t.Errorf("unexpected recipe run tty output: %q", out.String())
	}

	// 3. `ship recipe save my-setup --desc "Two panes"`
	out.Reset()
	if code := Run(context.Background(), []string{"recipe", "save", "my-setup", "--desc", "Two panes"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("recipe save failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "ui.recipe" || lastReq.Args["action"] != "save" || lastReq.Args["name"] != "my-setup" || lastReq.Args["desc"] != "Two panes" {
		t.Fatalf("unexpected recipe save req: %+v", lastReq)
	}
	if !strings.Contains(out.String(), "saved recipe my-setup") {
		t.Errorf("unexpected recipe save tty output: %q", out.String())
	}

	// 4. Usage error cases exit 2.
	for _, bad := range [][]string{
		{"recipe", "run"},
		{"recipe", "save"},
		{"recipe", "bogus"},
	} {
		out.Reset()
		errBuf.Reset()
		if code := Run(context.Background(), bad, baseOpts, &out, &errBuf); code != 2 {
			t.Errorf("args %v: got exit %d, want 2 (stderr=%q)", bad, code, errBuf.String())
		}
	}

	// 5. Offline fallback: when no control socket answers, `ship recipe list` reads local config.toml.
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	cfg := config.Default()
	if err := cfg.UpsertRecipe(sampleRecipe); err != nil {
		t.Fatalf("UpsertRecipe: %v", err)
	}
	if err := config.Save("", cfg); err != nil {
		t.Fatalf("Save offline config: %v", err)
	}
	offlineOpts := GlobalOptions{ControlSocket: filepath.Join(dir, "missing.sock"), StdoutIsTTY: true}
	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"recipe", "list"}, offlineOpts, &out, &errBuf); code != 0 {
		t.Fatalf("offline recipe list failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "fullstack") || !strings.Contains(out.String(), "(1 tabs, 2 panes)") {
		t.Fatalf("offline recipe list missing saved recipe:\n%s", out.String())
	}
}

func TestOfflineRecipeListHonorsConfigFlag(t *testing.T) {
	dir := t.TempDir()
	// Point XDG_CONFIG_HOME to an empty dir so the default config has zero recipes.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "empty-xdg"))

	altCfgPath := filepath.Join(dir, "alt-config.toml")
	cfg := config.Default()
	if err := cfg.UpsertRecipe(config.RecipeConfig{
		Name:        "alt-stack",
		Description: "alternate config recipe",
		Tabs: []config.RecipeTabConfig{{
			Name:  "dev",
			Panes: []config.RecipePaneConfig{{Command: "zsh"}},
		}},
	}); err != nil {
		t.Fatalf("UpsertRecipe: %v", err)
	}
	if err := config.Save(altCfgPath, cfg); err != nil {
		t.Fatalf("Save alt config: %v", err)
	}

	var out, errBuf bytes.Buffer
	// Passing via GlobalOptions.ConfigPath (from main.go --config before subcommand).
	opts := GlobalOptions{ControlSocket: filepath.Join(dir, "missing.sock"), ConfigPath: altCfgPath, StdoutIsTTY: false}
	if code := Run(context.Background(), []string{"recipe", "list"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("offline recipe list with ConfigPath failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"alt-stack"`) {
		t.Fatalf("offline recipe list ignored GlobalOptions.ConfigPath:\n%s", out.String())
	}

	// Passing --config after the subcommand via extractCommonFlags.
	out.Reset()
	errBuf.Reset()
	opts2 := GlobalOptions{ControlSocket: filepath.Join(dir, "missing.sock"), StdoutIsTTY: false}
	if code := Run(context.Background(), []string{"recipe", "list", "--config", altCfgPath}, opts2, &out, &errBuf); code != 0 {
		t.Fatalf("offline recipe list with trailing --config failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"alt-stack"`) {
		t.Fatalf("offline recipe list ignored trailing --config:\n%s", out.String())
	}
}

func TestFormatDoResultTextAndPaneFlags(t *testing.T) {
	// I4: `ship do ... --text` produces readable text, never raw JSON.
	cases := []struct {
		cmd  string
		data map[string]any
		want string
	}{
		{"space.select", map[string]any{"workspace": "ws-2", "name": "backend", "index": 2}, "workspace #2: backend (ws-2)"},
		{"tab.select", map[string]any{"tab": "tab-2", "name": "api", "index": 2}, "tab #2: api (tab-2)"},
		{"tab.close", map[string]any{"closed": "tab-2", "killed_terminals": false}, "closed tab tab-2 (killed_terminals=false)"},
		{"pane.rename", map[string]any{"pane": "p2", "terminal": "t2", "name": "worker"}, "pane p2 (t2) renamed to worker"},
		{"custom.action", map[string]any{"alpha": "1", "beta": "two"}, "alpha=1 beta=two"},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.data)
		if err != nil {
			t.Fatalf("marshal %s: %v", tc.cmd, err)
		}
		var buf bytes.Buffer
		formatDoResult(&buf, tc.cmd, raw)
		got := buf.String()
		if strings.HasPrefix(strings.TrimSpace(got), "{") || !strings.Contains(got, tc.want) {
			t.Fatalf("formatDoResult(%q) = %q, want substring %q (non-JSON)", tc.cmd, got, tc.want)
		}
	}

	// I5/D2: pane break / move wire --no-focus, --focus, and --terminal through to control server.
	dir, err := os.MkdirTemp("/tmp", "sh-cli-pane-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	var lastReq control.Request
	srv, err := control.Listen(sock, func(_ context.Context, req control.Request) control.Response {
		lastReq = req
		return control.Response{OK: true, Data: map[string]any{
			"workspace": "demo", "tab": "t2", "tab_id": "tab-2", "tab_index": 2, "pane": "p2", "terminal": "t2", "focused": false,
		}}
	})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ControlSocket: sock, StdoutIsTTY: true}
	if code := Run(context.Background(), []string{"pane", "break", "--terminal", "t2", "--no-focus"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("pane break --terminal t2 --no-focus failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "pane.break" || lastReq.Args["terminal"] != "t2" || lastReq.Args["focus"] != false {
		t.Fatalf("unexpected pane.break request: %+v", lastReq)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"pane", "move", "--terminal", "t2", "--to", "tab-1", "--focus"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("pane move --terminal t2 --to tab-1 --focus failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "pane.move" || lastReq.Args["terminal"] != "t2" || lastReq.Args["to"] != "tab-1" || lastReq.Args["focus"] != true {
		t.Fatalf("unexpected pane.move request: %+v", lastReq)
	}

	// D4: formatLS renders Unmounted section when present.
	var lsBuf bytes.Buffer
	formatLS(&lsBuf, control.LSSnapshot{
		Unmounted: []control.UnmountedTerminalView{
			{Terminal: "t9", Name: "bash", Cwd: "/tmp/orphan", Status: "idle"},
		},
	})
	if !strings.Contains(lsBuf.String(), "Unmounted (1):") || !strings.Contains(lsBuf.String(), "t9") {
		t.Fatalf("formatLS missing unmounted section:\n%s", lsBuf.String())
	}

	// t4n #1: `ship tab --raw tool --config qa.toml` must NOT swallow child --config args!
	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"tab", "--raw", "tool", "--config", "qa.toml"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("tab --raw tool --config qa.toml failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "tab.new" {
		t.Fatalf("expected tab.new, got %+v", lastReq)
	}
	gotArgv, _ := lastReq.Args["argv"].([]any)
	wantArgv := []string{"tool", "--config", "qa.toml"}
	if len(gotArgv) != len(wantArgv) {
		t.Fatalf("child argv was altered: got %#v, want %#v", gotArgv, wantArgv)
	}
	for i, w := range wantArgv {
		if gotArgv[i] != w {
			t.Fatalf("child argv[%d] = %#v, want %q", i, gotArgv[i], w)
		}
	}

	// t4d #4a & M1: formatStatus includes Version when present and omits empty parens when ActiveWorkspaceID is empty.
	var stBuf bytes.Buffer
	formatStatus(&stBuf, control.StatusSnapshot{
		PID:                  123,
		Version:              "0.1.10",
		CoreConnected:        true,
		ActiveWorkspace:      "demo",
		ActiveWorkspaceIndex: 1,
		WorkspaceCount:       1,
	})
	if !strings.Contains(stBuf.String(), "ship 0.1.10 pid 123") || !strings.Contains(stBuf.String(), "workspace: #1 demo (1 total)") {
		t.Fatalf("formatStatus unexpected output:\n%s", stBuf.String())
	}
}

func TestHeadlessLSNamedSessionPrecheck(t *testing.T) {
	// Point all standard herdr-core runtime dirs to a fresh empty temp dir.
	tmp := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", tmp)
	t.Setenv("XDG_STATE_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("HC_SOCKET", "")

	// Missing named session fails immediately without invoking hc or spawning an orphan core,
	// including when HCBinary is defaulted to "hc" (matching cmd/ship/main.go).
	for _, hcBin := range []string{"", "hc"} {
		var out, errBuf bytes.Buffer
		opts := GlobalOptions{Session: "nosuchsession99", HCBinary: hcBin, StdoutIsTTY: false}
		if code := Run(context.Background(), []string{"ls"}, opts, &out, &errBuf); code == 0 {
			t.Fatalf("HCBinary=%q: expected non-zero exit for missing --session, got 0 (stdout=%s)", hcBin, out.String())
		}
		if !strings.Contains(errBuf.String(), `session "nosuchsession99" not found`) {
			t.Fatalf("HCBinary=%q: unexpected stderr for missing session: %s", hcBin, errBuf.String())
		}
	}
}
