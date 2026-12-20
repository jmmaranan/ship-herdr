package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func runSend(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprint(stdout, `usage:
  ship send [--force] [--immediate] [--json] [--] <terminal> <text>
  ship send --list [terminal] [--json]
  ship send --admit <terminal> [--id <id> | --all] [--json]
  ship send --discard <id|--all> <terminal> [--json]
  ship send --discard --all [--json]
`)
		return 0
	}

	var (
		force      bool
		immediate  bool
		listMode   bool
		admitMode  bool
		discardSet bool
		discardVal string
		allFlag    bool
		idFlag     string
		pos        []string
	)

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		switch {
		case a == "--force", a == "-f":
			force = true
		case a == "--immediate":
			immediate = true
		case a == "--list", a == "-l":
			listMode = true
		case a == "--admit":
			admitMode = true
		case a == "--all":
			allFlag = true
		case a == "--id" && i+1 < len(args):
			i++
			idFlag = args[i]
		case strings.HasPrefix(a, "--id="):
			idFlag = strings.TrimPrefix(a, "--id=")
		case a == "--id":
			fmt.Fprintln(stderr, "ship send: --id requires a value")
			return 2
		case a == "--discard":
			discardSet = true
			if i+1 < len(args) {
				next := args[i+1]
				if next == "--all" {
					i++
					allFlag = true
				} else if !strings.HasPrefix(next, "-") {
					i++
					discardVal = next
				}
			}
		case strings.HasPrefix(a, "--discard="):
			discardSet = true
			discardVal = strings.TrimPrefix(a, "--discard=")
		case strings.HasPrefix(a, "-"):
			// Once the target terminal positional arg has been parsed in normal send mode,
			// treat non-matching leading-dash arguments (e.g. "- fixed nil check", "--- notes ---") as message text.
			if len(pos) >= 1 && !listMode && !admitMode && !discardSet {
				pos = append(pos, a)
				continue
			}
			fmt.Fprintf(stderr, "ship send: unknown flag %q\n", a)
			return 2
		default:
			pos = append(pos, a)
		}
	}

	// Validate mutually exclusive modes.
	modeCount := 0
	if listMode {
		modeCount++
	}
	if admitMode {
		modeCount++
	}
	if discardSet {
		modeCount++
	}
	if modeCount > 1 {
		fmt.Fprintln(stderr, "ship send: --list, --admit, and --discard are mutually exclusive")
		return 2
	}

	// 1. --list [terminal]
	if listMode {
		if force || immediate || allFlag || idFlag != "" || len(pos) > 1 {
			fmt.Fprintln(stderr, "usage: ship send --list [terminal] [--json]")
			return 2
		}
		cmdArgs := map[string]any{"action": "list"}
		if len(pos) == 1 {
			cmdArgs["terminal"] = pos[0]
		}
		return execDo(ctx, "agent.inbox", cmdArgs, opts, stdout, stderr)
	}

	// 2. --admit <terminal> [--id <id> | --all]
	if admitMode {
		if force || immediate || len(pos) != 1 || (allFlag && idFlag != "") {
			fmt.Fprintln(stderr, "usage: ship send --admit <terminal> [--id <id> | --all] [--json]")
			return 2
		}
		action := "deliver"
		if allFlag {
			action = "deliver_all"
		}
		cmdArgs := map[string]any{
			"action":   action,
			"terminal": pos[0],
		}
		if idFlag != "" {
			cmdArgs["id"] = idFlag
		}
		return execDo(ctx, "agent.inbox", cmdArgs, opts, stdout, stderr)
	}

	// 3. --discard <id|--all> <terminal> / --discard --all
	if discardSet {
		if force || immediate || idFlag != "" {
			fmt.Fprintln(stderr, "usage: ship send --discard <id|--all> <terminal> [--json]")
			return 2
		}
		if strings.EqualFold(discardVal, "all") || discardVal == "--all" {
			allFlag = true
			discardVal = ""
		}
		if allFlag {
			if discardVal != "" || len(pos) > 1 {
				fmt.Fprintln(stderr, "usage: ship send --discard --all [terminal] [--json]")
				return 2
			}
			cmdArgs := map[string]any{"action": "clear"}
			if len(pos) == 1 {
				cmdArgs["terminal"] = pos[0]
			} else {
				cmdArgs["all"] = true
			}
			return execDo(ctx, "agent.inbox", cmdArgs, opts, stdout, stderr)
		}
		if discardVal == "" || len(pos) != 1 {
			fmt.Fprintln(stderr, "usage: ship send --discard <id|--all> <terminal> [--json]")
			return 2
		}
		return execDo(ctx, "agent.inbox", map[string]any{
			"action":   "discard",
			"terminal": pos[0],
			"id":       discardVal,
		}, opts, stdout, stderr)
	}

	// 4. Default mode: ship send [--force] [--immediate] <terminal> <text>
	if allFlag || idFlag != "" || len(pos) < 2 {
		fmt.Fprintln(stderr, "usage: ship send [--force] [--immediate] [--json] <terminal> <text>")
		return 2
	}
	target := strings.TrimSpace(pos[0])
	text := strings.Join(pos[1:], " ")
	if target == "" || text == "" {
		fmt.Fprintln(stderr, "ship send: terminal and non-empty text are required")
		return 2
	}

	caller := opts.callerTerminal()
	cmdArgs := map[string]any{
		"terminal": target,
		"text":     text,
	}
	if caller != "" {
		cmdArgs["caller"] = caller
	}
	if force {
		cmdArgs["force"] = true
	}
	if immediate {
		cmdArgs["immediate"] = true
	}

	cctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	rep, err := control.Send(cctx, opts.controlSocketPath(), control.Request{
		Op:             "do",
		Command:        "agent.send",
		Args:           cmdArgs,
		CallerTerminal: caller,
	})
	if err == nil {
		if !rep.OK {
			fmt.Fprintf(stderr, "ship send: %s\n", rep.Error)
			return 1
		}
		if opts.wantJSON() {
			return writeRawJSON(stdout, rep.Data)
		}
		formatSendResult(stdout, rep.Data)
		return 0
	}

	// Only fall back headlessly when no live ship TUI socket is listening.
	if !errors.Is(err, control.ErrDialFailed) {
		fmt.Fprintf(stderr, "ship send: %v\n", err)
		return 1
	}

	return runHeadlessSend(ctx, opts, hc.SendParams{
		Terminal: target,
		Text:     text,
		Force:    force,
		Caller:   caller,
	}, stdout, stderr)
}

func runHeadlessSend(ctx context.Context, opts GlobalOptions, params hc.SendParams, stdout, stderr io.Writer) int {
	cctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()

	var (
		res hc.SendResult
		err error
	)
	if opts.HeadlessSendFn != nil {
		res, err = opts.HeadlessSendFn(cctx, params)
	} else {
		connectSocket := opts.Socket
		if opts.Session != "" && connectSocket == "" && os.Getenv("HC_SOCKET") == "" && (opts.HCBinary == "" || opts.HCBinary == "hc") {
			sockPath, ok := findLiveHerdrCoreSessionSocket(opts.Session)
			if !ok {
				fmt.Fprintf(stderr, "ship send: session %q not found (no running ship TUI or herdr-core session)\n", opts.Session)
				return 1
			}
			connectSocket = sockPath
		}
		client, cerr := hc.Connect(cctx, hc.ConnectOptions{
			Socket:   connectSocket,
			Session:  opts.Session,
			HCBinary: opts.HCBinary,
			ExtraEnv: opts.ExtraEnv,
		})
		if cerr != nil {
			fmt.Fprintf(stderr, "ship send (headless): %v\n", cerr)
			return 1
		}
		defer client.Close()
		res, err = client.SendTerminalWithParams(cctx, params)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ship send (headless): %v\n", err)
		return 1
	}

	startedFalse := res.Started != nil && !*res.Started
	payload := map[string]any{
		"delivered": !startedFalse,
		"queued":    false,
		"headless":  true,
		"target":    params.Terminal,
		"turn":      res.Turn,
	}
	if res.Started != nil {
		payload["started"] = *res.Started
	}
	if res.Status != nil {
		payload["status"] = *res.Status
	}
	if startedFalse {
		const warn = "target did not start working (possible open menu or busy prompt; no live ship TUI to hold message in inbox)"
		payload["warning"] = warn
		if opts.wantJSON() {
			_ = writePrettyJSON(stdout, payload)
		}
		fmt.Fprintf(stderr, "ship send (headless): warning: %s (target=%s turn=%d)\n", warn, params.Terminal, res.Turn)
		return 1
	}

	if opts.wantJSON() {
		return writePrettyJSON(stdout, payload)
	}
	fmt.Fprintf(stdout, "delivered to %s (headless, turn %d)\n", params.Terminal, res.Turn)
	return 0
}

func formatSendResult(w io.Writer, raw json.RawMessage) {
	var res struct {
		Delivered  bool   `json:"delivered"`
		Queued     bool   `json:"queued"`
		ID         string `json:"id"`
		Target     string `json:"target"`
		QueueLen   int    `json:"queue_len"`
		HoldReason string `json:"hold_reason"`
		Turn       uint64 `json:"turn"`
		Started    *bool  `json:"started"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeRawJSON(w, raw)
		return
	}
	if res.Delivered {
		if res.Turn > 0 {
			fmt.Fprintf(w, "delivered to %s (turn %d)\n", res.Target, res.Turn)
		} else {
			fmt.Fprintf(w, "delivered to %s\n", res.Target)
		}
		return
	}
	if res.Queued {
		if res.HoldReason != "" {
			fmt.Fprintf(w, "queued %s for %s (queue=%d; %s)\n", res.ID, res.Target, res.QueueLen, res.HoldReason)
		} else {
			fmt.Fprintf(w, "queued %s for %s (queue=%d)\n", res.ID, res.Target, res.QueueLen)
		}
		return
	}
	writeRawJSON(w, raw)
}

func formatInboxResult(w io.Writer, raw json.RawMessage) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		writeRawJSON(w, raw)
		return
	}
	if _, hasItems := m["items"]; hasItems {
		var listRes struct {
			Items []struct {
				ID               string `json:"id"`
				Target           string `json:"target"`
				Sender           string `json:"sender"`
				Text             string `json:"text"`
				HoldReason       string `json:"hold_reason"`
				NeedsManualAdmit bool   `json:"needs_manual_admit"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(raw, &listRes); err == nil {
			if len(listRes.Items) == 0 {
				fmt.Fprintln(w, "inbox empty (0 queued messages)")
				return
			}
			fmt.Fprintf(w, "queued messages (%d):\n", len(listRes.Items))
			for _, it := range listRes.Items {
				preview := strings.ReplaceAll(strings.TrimSpace(it.Text), "\n", " ")
				if len(preview) > 72 {
					preview = preview[:69] + "..."
				}
				admit := ""
				if it.NeedsManualAdmit {
					admit = " [manual admit]"
				}
				from := it.Sender
				if from == "" {
					from = "peer"
				}
				reason := it.HoldReason
				if reason != "" {
					reason = " — " + reason
				}
				fmt.Fprintf(w, "  %s  %s -> %s%s%s: %q\n", it.ID, from, it.Target, admit, reason, preview)
			}
			return
		}
	}
	if _, hasDelivered := m["delivered"]; hasDelivered {
		formatSendResult(w, raw)
		return
	}
	if d, ok := m["discarded"].(bool); ok && d {
		fmt.Fprintf(w, "discarded %v (remaining=%v)\n", m["id"], m["queue_len"])
		return
	}
	if cleared, ok := m["cleared"]; ok {
		fmt.Fprintf(w, "cleared %v queued message(s)\n", cleared)
		return
	}
	writeRawJSON(w, raw)
}
