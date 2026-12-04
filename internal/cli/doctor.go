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
	"sort"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

const doctorUsage = `usage: ship doctor [--report] [--json] [--text]

Check ship-herdr health: herdr-core (hc) daemon, control socket, config & keybinds,
terminal/clipboard capabilities, and detected coding agent CLIs.

Flags:
  --report   Print a sanitized Markdown bundle ready to paste into a GitHub bug report
  --json     Output structured JSON diagnostics
  --text     Force human-readable output even when piped`

// DoctorCheck is a single health check item in DoctorReport.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "error"
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// DoctorTerminalRow is a sanitized summary of a live hc terminal (no secrets or status messages).
type DoctorTerminalRow struct {
	Address    string `json:"address"`
	State      string `json:"state"`
	Status     string `json:"status,omitempty"`
	Reported   bool   `json:"reported"`
	Turn       uint64 `json:"turn"`
	Foreground string `json:"foreground,omitempty"`
	Program    string `json:"program,omitempty"`
}

// DoctorReport holds structured output from `ship doctor`.
type DoctorReport struct {
	ShipVersion    string              `json:"ship_version"`
	OS             string              `json:"os"`
	Arch           string              `json:"arch"`
	Term           string              `json:"term,omitempty"`
	ColorTerm      string              `json:"colorterm,omitempty"`
	TermProgram    string              `json:"term_program,omitempty"`
	TrueColor      bool                `json:"truecolor"`
	ClipboardTools []string            `json:"clipboard_tools,omitempty"`
	HCBinary       string              `json:"hc_binary,omitempty"`
	HCVersion      string              `json:"hc_version,omitempty"`
	HCLive         bool                `json:"hc_live"`
	HCLinger       *bool               `json:"hc_keeps_running_after_logout,omitempty"`
	LiveTUI        bool                `json:"live_tui"`
	ControlSocket  string              `json:"control_socket,omitempty"`
	ConfigPath     string              `json:"config_path"`
	ConfigDiags    []string            `json:"config_diags,omitempty"`
	KeyConflicts   []string            `json:"key_conflicts,omitempty"`
	InstalledAgent []string            `json:"installed_agents,omitempty"`
	Checks         []DoctorCheck       `json:"checks"`
	Terminals      []DoctorTerminalRow `json:"terminals,omitempty"`
}

func runDoctor(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, doctorUsage)
		return 0
	}
	reportMode := false
	for _, a := range args {
		switch a {
		case "--report":
			reportMode = true
		default:
			fmt.Fprintf(stderr, "ship doctor: unknown argument %q (run `ship doctor --help`)\n", a)
			return 2
		}
	}

	rep := CollectDoctorReport(ctx, opts)
	if reportMode {
		formatDoctorMarkdown(stdout, rep)
		return doctorExitCode(rep)
	}
	if opts.wantJSON() {
		return writePrettyJSON(stdout, rep)
	}
	formatDoctorText(stdout, rep)
	return doctorExitCode(rep)
}

func doctorExitCode(rep DoctorReport) int {
	for _, c := range rep.Checks {
		if c.Status == "error" {
			return 1
		}
	}
	return 0
}

// CollectDoctorReport gathers read-only environment, hc, control-socket, config, and agent diagnostics.
func CollectDoctorReport(ctx context.Context, opts GlobalOptions) DoctorReport {
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		cfgPath = config.DefaultConfigPath()
	}

	termEnv := os.Getenv("TERM")
	colorTerm := os.Getenv("COLORTERM")
	termProg := os.Getenv("TERM_PROGRAM")
	trueColor := strings.EqualFold(colorTerm, "truecolor") ||
		strings.EqualFold(colorTerm, "24bit") ||
		strings.Contains(strings.ToLower(termEnv), "direct")

	rep := DoctorReport{
		ShipVersion:    ver,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		Term:           termEnv,
		ColorTerm:      colorTerm,
		TermProgram:    termProg,
		TrueColor:      trueColor,
		ClipboardTools: detectClipboardTools(),
		ControlSocket:  sanitizeDoctorText(opts.controlSocketPath()),
		ConfigPath:     sanitizeDoctorText(cfgPath),
	}

	// 1. Terminal & clipboard capabilities.
	termDetail := fmt.Sprintf("TERM=%q COLORTERM=%q truecolor=%v", termEnv, colorTerm, trueColor)
	if termProg != "" {
		termDetail += fmt.Sprintf(" TERM_PROGRAM=%q", termProg)
	}
	termStatus := "ok"
	termHint := ""
	if termEnv == "" || termEnv == "dumb" {
		termStatus = "warn"
		termHint = "Set TERM=xterm-256color (or your terminal's terminfo) for full TUI rendering"
	}
	rep.Checks = append(rep.Checks, DoctorCheck{
		Name:   "terminal",
		Status: termStatus,
		Detail: termDetail,
		Hint:   termHint,
	})

	clipDetail := "OSC 52 only (no native clipboard CLI found)"
	if len(rep.ClipboardTools) > 0 {
		clipDetail = strings.Join(rep.ClipboardTools, ", ") + " + OSC 52"
	}
	rep.Checks = append(rep.Checks, DoctorCheck{
		Name:   "clipboard",
		Status: "ok",
		Detail: clipDetail,
	})

	// 2. Config & keybindings.
	cfg, _, diags := config.Load(cfgPath)
	programs.ApplyOverrides(cfg.ProgramOverrides())
	rep.ConfigDiags = redactSlicePaths(diags)
	conflicts := findAllKeybindConflicts(cfg.Keys)
	rep.KeyConflicts = conflicts
	cfgStatus := "ok"
	cfgDetail := fmt.Sprintf("theme=%s layout=%s recipes=%d agents=%d", cfg.Theme, cfg.LayoutMode, len(cfg.Recipes), len(cfg.Agents))
	cfgHint := ""
	if len(diags) > 0 || len(conflicts) > 0 {
		cfgStatus = "warn"
		cfgDetail += fmt.Sprintf(" (%d diagnostic(s), %d key conflict(s))", len(diags), len(conflicts))
		cfgHint = "Review config.toml or press prefix+? in ship to resolve keybind conflicts"
	}
	rep.Checks = append(rep.Checks, DoctorCheck{
		Name:   "config",
		Status: cfgStatus,
		Detail: cfgDetail,
		Hint:   cfgHint,
	})

	// 3. herdr-core (hc) binary & live daemon check (read-only; never auto-starts hc).
	hcBin := strings.TrimSpace(opts.HCBinary)
	if hcBin == "" {
		hcBin = "hc"
	}
	resolvedHC, lookErr := exec.LookPath(hcBin)
	if lookErr != nil {
		rep.Checks = append(rep.Checks, DoctorCheck{
			Name:   "herdr-core",
			Status: "error",
			Detail: fmt.Sprintf("%q not found on PATH", hcBin),
			Hint:   "Install herdr-core (hc) or pass --hc /path/to/hc",
		})
	} else {
		rep.HCBinary = sanitizeDoctorText(resolvedHC)
		session := strings.TrimSpace(opts.Session)
		if session == "" {
			session = strings.TrimSpace(os.Getenv("HC_SESSION"))
		}
		if session == "" {
			session = "default"
		}
		sockPath := strings.TrimSpace(opts.Socket)
		if sockPath == "" {
			if liveSock, ok := findLiveHerdrCoreSessionSocket(session); ok {
				sockPath = liveSock
			}
		}
		if sockPath == "" {
			rep.Checks = append(rep.Checks, DoctorCheck{
				Name:   "herdr-core",
				Status: "warn",
				Detail: fmt.Sprintf("hc installed, no live daemon socket found for session %q", session),
				Hint:   "Run `hc server status` or launch `ship` to start herdr-core",
			})
		} else {
			hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			client, cerr := hc.Connect(hctx, hc.ConnectOptions{
				Socket:   sockPath,
				Session:  session,
				HCBinary: resolvedHC,
			})
			if cerr != nil {
				cancel()
				rep.Checks = append(rep.Checks, DoctorCheck{
					Name:   "herdr-core",
					Status: "error",
					Detail: "failed to connect to live hc socket: " + sanitizeDoctorText(cerr.Error()),
					Hint:   "Run `hc server status` or `hc server restart`",
				})
			} else {
				rep.HCLive = true
				st, serr := client.ServerStatus(hctx)
				if serr == nil {
					rep.HCVersion = st.Version
					rep.HCLinger = st.KeepsRunningAfterLogout
					hcStatus := "ok"
					hcHint := ""
					detail := fmt.Sprintf("hc %s (pid %d, live=%d, finished=%d, holders=%d)",
						st.Version, st.PID, st.Live, st.Finished, len(st.Holders))
					if st.KeepsRunningAfterLogout != nil && !*st.KeepsRunningAfterLogout {
						hcStatus = "warn"
						detail += ", linger=off"
						if st.LogoutLingerUser != nil && *st.LogoutLingerUser != "" {
							hcHint = "Run `sudo loginctl enable-linger " + *st.LogoutLingerUser + "` so terminals survive logout"
						} else {
							hcHint = "Enable systemd linger so terminals survive logout"
						}
					}
					rep.Checks = append(rep.Checks, DoctorCheck{
						Name:   "herdr-core",
						Status: hcStatus,
						Detail: sanitizeDoctorText(detail),
						Hint:   sanitizeDoctorText(hcHint),
					})
				} else {
					rep.Checks = append(rep.Checks, DoctorCheck{
						Name:   "herdr-core",
						Status: "warn",
						Detail: "connected to hc, server.status failed: " + sanitizeDoctorText(serr.Error()),
					})
				}

				if lr, lerr := client.ListTerminals(hctx, hc.ListParams{All: false}); lerr == nil {
					for _, t := range lr.Terminals {
						tCopy := t
						row := DoctorTerminalRow{
							Address:  sanitizeDoctorText(t.Address),
							State:    t.State,
							Reported: t.Reported,
							Turn:     t.Turn,
							Program:  programs.Resolve(&tCopy).Key,
						}
						if t.Status != nil {
							row.Status = t.Status.State
						}
						if t.Foreground != nil {
							row.Foreground = sanitizeDoctorText(t.Foreground.Name)
						}
						rep.Terminals = append(rep.Terminals, row)
					}
				}
				_ = client.Close()
				cancel()
			}
		}
	}

	// 4. Live ship control socket check.
	ctrlPath := opts.controlSocketPath()
	if _, statErr := os.Stat(ctrlPath); statErr != nil {
		rep.Checks = append(rep.Checks, DoctorCheck{
			Name:   "control-socket",
			Status: "ok",
			Detail: "no live ship TUI attached (headless CLI mode)",
		})
	} else {
		pctx, cancel := context.WithTimeout(ctx, 1*time.Second)
		reply, err := control.Send(pctx, ctrlPath, control.Request{
			Op:             "status",
			CallerTerminal: opts.callerTerminal(),
		})
		cancel()
		if err != nil {
			rep.Checks = append(rep.Checks, DoctorCheck{
				Name:   "control-socket",
				Status: "warn",
				Detail: "socket exists but did not answer: " + sanitizeDoctorText(err.Error()),
				Hint:   "A stale socket may remain after a crash; launch `ship --takeover` to reclaim it",
			})
		} else if !reply.OK {
			detail := "control socket returned error"
			if reply.Error != "" {
				detail += ": " + sanitizeDoctorText(reply.Error)
			}
			rep.Checks = append(rep.Checks, DoctorCheck{
				Name:   "control-socket",
				Status: "warn",
				Detail: detail,
			})
		} else {
			rep.LiveTUI = true
			var snap control.StatusSnapshot
			detail := "connected to live ship TUI"
			if json.Unmarshal(reply.Data, &snap) == nil {
				detail = fmt.Sprintf("live ship TUI (mode=%s, workspaces=%d, core_connected=%v)",
					snap.Mode, snap.WorkspaceCount, snap.CoreConnected)
			}
			rep.Checks = append(rep.Checks, DoctorCheck{
				Name:   "control-socket",
				Status: "ok",
				Detail: detail,
			})
		}
	}

	// 5. Detected coding agents on $PATH.
	startable := programs.StartableAgents()
	installedMap := programs.DetectLocalInstalled(startable)
	var installed []string
	for _, ag := range startable {
		if installedMap[ag.Key] {
			tag := ag.Key
			if ag.ModelFlag != "" {
				tag += " (--model)"
			}
			installed = append(installed, tag)
		}
	}
	rep.InstalledAgent = installed
	agDetail := "none detected on PATH"
	if len(installed) > 0 {
		agDetail = strings.Join(installed, ", ")
	}
	rep.Checks = append(rep.Checks, DoctorCheck{
		Name:   "agents",
		Status: "ok",
		Detail: agDetail,
	})

	return rep
}

func detectClipboardTools() []string {
	candidates := []string{"wl-copy", "xclip", "xsel", "pbcopy"}
	var found []string
	for _, bin := range candidates {
		if _, err := exec.LookPath(bin); err == nil {
			found = append(found, bin)
		}
	}
	return found
}

func findAllKeybindConflicts(keys config.KeysConfig) []string {
	seen := make(map[string]bool)
	var out []string
	for _, meta := range config.ActionCatalog() {
		if meta.IsPrefix || meta.Indexed {
			continue
		}
		for _, spec := range config.GetActionSpecs(keys, meta.Field) {
			for _, c := range config.FindKeyConflicts(keys, meta.Field, spec) {
				pair := []string{meta.Field, c.Field}
				sort.Strings(pair)
				key := pair[0] + "|" + pair[1] + "|" + strings.ToLower(strings.TrimSpace(spec))
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, fmt.Sprintf("%s: %s conflicts with %s", spec, meta.Field, c.Field))
			}
		}
	}
	sort.Strings(out)
	return out
}

func sanitizeDoctorText(s string) string {
	if s == "" {
		return ""
	}
	var homes []string
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		homes = append(homes, h, filepath.Clean(h))
	}
	if h := os.Getenv("HOME"); h != "" {
		homes = append(homes, h, filepath.Clean(h))
	}
	seen := make(map[string]bool, len(homes))
	for _, h := range homes {
		if h == "" || h == "/" || seen[h] {
			continue
		}
		seen[h] = true
		s = strings.ReplaceAll(s, h, "~")
	}
	return state.MaskTargetIP(s)
}

func redactSlicePaths(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = sanitizeDoctorText(s)
	}
	return out
}

func maskRemoteMachinePrefix(addr string, aliases map[string]string) string {
	idx := strings.IndexByte(addr, '/')
	if idx <= 0 {
		return addr
	}
	machine := addr[:idx]
	rest := addr[idx+1:]
	alias, ok := aliases[machine]
	if !ok {
		alias = fmt.Sprintf("remote-%d", len(aliases)+1)
		aliases[machine] = alias
	}
	return alias + "/" + rest
}

func formatDoctorText(w io.Writer, rep DoctorReport) {
	fmt.Fprintf(w, "ship-herdr doctor (%s · %s/%s)\n\n", rep.ShipVersion, rep.OS, rep.Arch)
	for _, c := range rep.Checks {
		glyph := "✓"
		switch c.Status {
		case "warn":
			glyph = "!"
		case "error":
			glyph = "×"
		}
		fmt.Fprintf(w, "  %s %-15s %s\n", glyph, c.Name, c.Detail)
		if c.Hint != "" {
			fmt.Fprintf(w, "    hint: %s\n", c.Hint)
		}
	}
	if len(rep.ConfigDiags) > 0 {
		fmt.Fprintln(w, "\nConfig diagnostics:")
		for _, d := range rep.ConfigDiags {
			fmt.Fprintf(w, "  - %s\n", d)
		}
	}
	if len(rep.KeyConflicts) > 0 {
		fmt.Fprintln(w, "\nKeybind conflicts:")
		for _, k := range rep.KeyConflicts {
			fmt.Fprintf(w, "  - %s\n", k)
		}
	}
}

func formatDoctorMarkdown(w io.Writer, rep DoctorReport) {
	fmt.Fprintln(w, "### Diagnostics (`ship doctor --report`)")
	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "- **ship-herdr:** `%s` (%s/%s)\n", rep.ShipVersion, rep.OS, rep.Arch)
	if rep.HCVersion != "" {
		fmt.Fprintf(w, "- **herdr-core:** `%s` (live=%v)\n", rep.HCVersion, rep.HCLive)
	} else {
		fmt.Fprintf(w, "- **herdr-core:** live=%v\n", rep.HCLive)
	}
	fmt.Fprintf(w, "- **Terminal:** `TERM=%s` `COLORTERM=%s` `TERM_PROGRAM=%s` (truecolor=%v)\n",
		rep.Term, rep.ColorTerm, rep.TermProgram, rep.TrueColor)
	fmt.Fprintf(w, "- **Live TUI:** %v (`%s`)\n", rep.LiveTUI, rep.ControlSocket)
	fmt.Fprintf(w, "- **Config:** `%s`\n", rep.ConfigPath)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "| Check | Status | Detail |")
	fmt.Fprintln(w, "| --- | --- | --- |")
	for _, c := range rep.Checks {
		fmt.Fprintf(w, "| %s | %s | %s |\n", c.Name, c.Status, strings.ReplaceAll(c.Detail, "|", "\\|"))
	}
	if len(rep.Terminals) > 0 {
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, "<details><summary>Live hc terminals ("+fmt.Sprintf("%d", len(rep.Terminals))+")</summary>")
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, "| Addr | State | Status | Reported | Turn | Program | Foreground |")
		fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- | --- |")
		machineAliases := make(map[string]string)
		for _, t := range rep.Terminals {
			maskedAddr := maskRemoteMachinePrefix(sanitizeDoctorText(t.Address), machineAliases)
			fmt.Fprintf(w, "| `%s` | %s | %s | %v | %d | %s | %s |\n",
				maskedAddr, t.State, t.Status, t.Reported, t.Turn, t.Program, sanitizeDoctorText(t.Foreground))
		}
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, "</details>")
	}
	if len(rep.ConfigDiags) > 0 || len(rep.KeyConflicts) > 0 {
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, "**Config / Keybind warnings:**")
		for _, d := range rep.ConfigDiags {
			fmt.Fprintf(w, "- %s\n", sanitizeDoctorText(d))
		}
		for _, k := range rep.KeyConflicts {
			fmt.Fprintf(w, "- %s\n", sanitizeDoctorText(k))
		}
	}
}
