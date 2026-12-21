package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

const (
	maxQueuedPerTerminal    = 32
	maxQueuedMessageBytes   = 64 * 1024 // 64 KiB
	maxDraftLinePrefixBytes = 64
	focusedHumanQuietWindow = 15 * time.Second
	defaultHumanDraftTTL    = 60 * time.Second // matches hc draft_wait default
	lateStartResolveWindow  = 15 * time.Second // max age after Started==false to treat working/turn as a late start
	sendDeliveryTimeout     = 75 * time.Second // >= hc draft_wait (60s) + quiet + start detection
)

// QueuedMessage represents one inbound peer/CLI message held in a terminal's FIFO send queue.
type QueuedMessage struct {
	ID               string    `json:"id"`
	Target           string    `json:"target"`
	Sender           string    `json:"sender,omitempty"`
	Text             string    `json:"text"`
	Force            bool      `json:"force,omitempty"`
	QueuedAt         time.Time `json:"queued_at"`
	Attempts         int       `json:"attempts"`
	HoldReason       string    `json:"hold_reason,omitempty"`
	NeedsManualAdmit bool      `json:"needs_manual_admit,omitempty"`
	SlashEscalated   bool      `json:"-"` // true iff NeedsManualAdmit came from slash-hold TTL (0 bytes typed; auto-deescalates once slash hold clears)
	AttemptTurn      uint64    `json:"-"` // terminal turn observed when Started==false occurred
	AttemptAt        time.Time `json:"-"` // wall clock when Started==false occurred (for late-start auto-resolve)
}

// sendAttemptOutcome summarizes the result of a single immediate delivery attempt for agent.send / agent.inbox callers.
type sendAttemptOutcome struct {
	OK         bool
	Error      string
	Delivered  bool
	Queued     bool
	ID         string
	Target     string
	QueueLen   int
	HoldReason string
	Turn       uint64
	Started    *bool
}

type paneHumanState struct {
	lastKeyAt          time.Time
	hasUnsentDraft     bool
	draftLinePrefix    string
	slashMenuSuspected bool
	slashSubmittedAt   time.Time
	slashBaseTurn      uint64
}

type vtSlashProbe struct {
	vt               *vt.PaneVT
	renderGen        uint64
	holdReason       string
	cleanEmptyPrompt bool
}

type sendQueueManager struct {
	queues       map[string][]*QueuedMessage
	inFlight     map[string]string // target addr -> QueuedMessage.ID currently being sent
	admitAll     map[string]bool   // target addr -> bypass human shield until queue empties or Started==false
	human        map[string]*paneHumanState
	vtCache      map[string]vtSlashProbe // cached VT slash/clean-prompt probe keyed by (vt, renderGen)
	nextSeq      uint64
	timer        *time.Timer
	timerDue     time.Time
	timerGen     uint64
	quietWindow  time.Duration
	slashMenuTTL time.Duration
	draftTTL     time.Duration
	nowFn        func() time.Time
	sendFn       func(ctx context.Context, params hc.SendParams) (hc.SendResult, error)
}

func (a *App) ensureSendQueue() *sendQueueManager {
	if a.sendQ == nil {
		a.sendQ = &sendQueueManager{
			queues:   make(map[string][]*QueuedMessage),
			inFlight: make(map[string]string),
			admitAll: make(map[string]bool),
			human:    make(map[string]*paneHumanState),
			vtCache:  make(map[string]vtSlashProbe),
		}
	}
	if a.sendQ.vtCache == nil {
		a.sendQ.vtCache = make(map[string]vtSlashProbe)
	}
	return a.sendQ
}

func (q *sendQueueManager) now() time.Time {
	if q != nil && q.nowFn != nil {
		return q.nowFn()
	}
	return time.Now()
}

func (q *sendQueueManager) effectiveQuietWindow() time.Duration {
	if q != nil && q.quietWindow > 0 {
		return q.quietWindow
	}
	return focusedHumanQuietWindow
}

func (q *sendQueueManager) effectiveSlashMenuTTL() time.Duration {
	if q != nil && q.slashMenuTTL > 0 {
		return q.slashMenuTTL
	}
	return 2 * q.effectiveQuietWindow()
}

func (q *sendQueueManager) effectiveDraftTTL() time.Duration {
	if q != nil && q.draftTTL > 0 {
		return q.draftTTL
	}
	return defaultHumanDraftTTL
}

// isSlashCommandPrefix reports whether s begins with a coding-agent slash command
// (bare "/" or "/<cmd>" with no second "/" in the command token, distinguishing
// "/model" or "/add-dir /tmp" from filesystem paths like "/usr/bin/true" or comments "//").
func isSlashCommandPrefix(s string) bool {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "/") {
		return false
	}
	tok := s
	if idx := strings.IndexFunc(s, unicode.IsSpace); idx >= 0 {
		tok = s[:idx]
	}
	if tok == "/" {
		return true
	}
	if len(tok) >= 2 && (tok[1] == '/' || tok[1] == '*') {
		return false
	}
	if strings.ContainsRune(tok[1:], '/') {
		return false
	}
	r, _ := utf8.DecodeRuneInString(tok[1:])
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

func (hs *paneHumanState) isSlashDraft() bool {
	return hs != nil && hs.hasUnsentDraft && isSlashCommandPrefix(hs.draftLinePrefix)
}

func (hs *paneHumanState) hasSlashHold() bool {
	return hs != nil && (hs.slashMenuSuspected || hs.isSlashDraft())
}

func slashHoldSince(hs *paneHumanState, head *QueuedMessage) time.Time {
	if hs != nil && hs.hasSlashHold() && !hs.lastKeyAt.IsZero() {
		return hs.lastKeyAt
	}
	if head != nil && !head.QueuedAt.IsZero() {
		return head.QueuedAt
	}
	return time.Time{}
}

// reconcileHumanState expires stale non-slash draft holds while keeping slash-command and
// slash-menu holds active across pane/window unfocus and timer expiry. When an attached live
// PaneVT shows positive clean empty prompt evidence (no slash draft, picker, or autocomplete)
// after quietWindow has elapsed since the last human key, keystroke-only slashMenuSuspected is
// resolved (e.g. turnless /clear, /help, /cost, or /model after picking); detached panes without
// a live PaneVT retain the strict keystroke hold.
func (a *App) reconcileHumanState(addr string) {
	if a.sendQ == nil || addr == "" {
		return
	}
	hs := a.sendQ.human[addr]
	if hs == nil {
		return
	}
	now := a.sendQ.now()
	if hs.slashMenuSuspected && !hs.isSlashDraft() {
		if !hs.lastKeyAt.IsZero() && now.Sub(hs.lastKeyAt) >= a.sendQ.effectiveQuietWindow() {
			if probe := a.probeLiveVTSlash(addr); probe.vt != nil && probe.holdReason == "" && probe.cleanEmptyPrompt {
				hs.slashMenuSuspected = false
			}
		}
	}
	if hs.hasUnsentDraft && !hs.isSlashDraft() {
		if !hs.lastKeyAt.IsZero() && now.Sub(hs.lastKeyAt) >= a.sendQ.effectiveDraftTTL() {
			hs.hasUnsentDraft = false
			hs.draftLinePrefix = ""
		}
	}
}

func (a *App) sendQueueCount(addr string) int {
	if a.sendQ == nil || addr == "" {
		return 0
	}
	return len(a.sendQ.queues[addr])
}

func (a *App) totalSendQueueCount() int {
	if a.sendQ == nil {
		return 0
	}
	total := 0
	for _, list := range a.sendQ.queues {
		total += len(list)
	}
	return total
}

func (a *App) stopSendQueueTimer() {
	if a.sendQ == nil {
		return
	}
	if a.sendQ.timer != nil {
		a.sendQ.timer.Stop()
		a.sendQ.timer = nil
	}
	a.sendQ.timerDue = time.Time{}
	a.sendQ.timerGen++
}

// isHumanFocusedTerminal reports whether addr is the terminal pane currently receiving direct
// human keyboard input inside the focused ship window.
func (a *App) isHumanFocusedTerminal(addr string) bool {
	if addr == "" || !a.windowFocused || a.state.Mode != state.ModeNormal || a.state.FocusedDockPane != 0 {
		return false
	}
	if a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone {
		return false
	}
	if a.geom.MobileInboxOpen || a.state.EffectivePanelZoom() != "" || (a.geom.DrawerOpen && a.geom.DrawerDock == ui.DockNone) {
		return false
	}
	_, _, fp := a.state.FocusedPane()
	return fp != nil && fp.TerminalAddr == addr
}

func (a *App) humanStateFor(addr string) *paneHumanState {
	q := a.ensureSendQueue()
	hs := q.human[addr]
	if hs == nil {
		hs = &paneHumanState{}
		q.human[addr] = hs
	}
	return hs
}

// recordHumanPaneMouse notes a forwarded human mouse interaction on a terminal pane.
func (a *App) recordHumanPaneMouse(addr string) {
	if addr == "" {
		return
	}
	q := a.ensureSendQueue()
	hs := a.humanStateFor(addr)
	hs.lastKeyAt = q.now()
	if len(q.queues[addr]) > 0 {
		a.scheduleSendQueueWake()
	}
}

var (
	bracketedPasteStart = []byte("\x1b[200~")
	bracketedPasteEnd   = []byte("\x1b[201~")
)

// recordHumanPaneInput updates per-terminal human typing, draft, and slash-command menu heuristics
// from raw bytes forwarded to a pane PTY.
func (a *App) recordHumanPaneInput(addr string, data []byte) {
	if addr == "" || len(data) == 0 {
		return
	}
	q := a.ensureSendQueue()
	hs := a.humanStateFor(addr)
	now := q.now()
	hs.lastKeyAt = now

	curTurn := uint64(0)
	if t := a.state.Terminals[addr]; t != nil {
		curTurn = t.Turn
	}

	// Bracketed paste: record as an unsent human draft (capturing first-line prefix) without submitting.
	if bytes.HasPrefix(data, bracketedPasteStart) {
		body := bytes.TrimPrefix(data, bracketedPasteStart)
		body = bytes.TrimSuffix(body, bracketedPasteEnd)
		if len(bytes.TrimSpace(body)) > 0 {
			hs.hasUnsentDraft = true
			if hs.draftLinePrefix == "" {
				firstLine := body
				if idx := bytes.IndexAny(firstLine, "\r\n"); idx >= 0 {
					firstLine = firstLine[:idx]
				}
				for len(firstLine) > 0 && len(hs.draftLinePrefix) < maxDraftLinePrefixBytes {
					r, sz := utf8.DecodeRune(firstLine)
					firstLine = firstLine[sz:]
					if r >= 0x20 && r != 0x7f {
						hs.draftLinePrefix += string(r)
					}
				}
			}
		}
		if len(q.queues[addr]) > 0 {
			a.scheduleSendQueueWake()
		}
		return
	}

	onEnter := func() {
		if isSlashCommandPrefix(hs.draftLinePrefix) {
			hs.slashMenuSuspected = true
			hs.slashSubmittedAt = now
			hs.slashBaseTurn = curTurn
		}
		hs.hasUnsentDraft = false
		hs.draftLinePrefix = ""
	}
	onClear := func() {
		hs.hasUnsentDraft = false
		hs.draftLinePrefix = ""
		hs.slashMenuSuspected = false
	}
	onEscape := func() {
		// Standalone Esc dismisses slash menus/pickers only when no unsent "/" draft remains
		// on the prompt; in Claude Code / Codex / agy it does not clear an unsent prompt draft.
		if !hs.isSlashDraft() {
			hs.slashMenuSuspected = false
		}
	}
	onBackspace := func() {
		if hs.draftLinePrefix != "" {
			_, sz := utf8.DecodeLastRuneInString(hs.draftLinePrefix)
			if sz > 0 && sz <= len(hs.draftLinePrefix) {
				hs.draftLinePrefix = hs.draftLinePrefix[:len(hs.draftLinePrefix)-sz]
			}
		}
		if hs.draftLinePrefix == "" {
			hs.hasUnsentDraft = false
		}
	}
	onDeleteWord := func() {
		s := strings.TrimRightFunc(hs.draftLinePrefix, unicode.IsSpace)
		s = strings.TrimRightFunc(s, func(r rune) bool { return !unicode.IsSpace(r) })
		hs.draftLinePrefix = s
		if hs.draftLinePrefix == "" {
			hs.hasUnsentDraft = false
		}
	}
	onPrintable := func(r rune) {
		hs.hasUnsentDraft = true
		if len(hs.draftLinePrefix)+utf8.RuneLen(r) <= maxDraftLinePrefixBytes {
			hs.draftLinePrefix += string(r)
		}
	}

	for i := 0; i < len(data); {
		b := data[i]
		switch b {
		case 0x03, 0x15: // Ctrl+C, Ctrl+U
			onClear()
			i++
		case 0x17: // Ctrl+W (backward kill word)
			onDeleteWord()
			i++
		case '\r', '\n':
			onEnter()
			i++
		case 0x7f, 0x08: // Backspace / DEL
			onBackspace()
			i++
		case 0x1b:
			// Standalone Escape dismisses suspected slash menu / picker without erasing prompt draft.
			if i+1 >= len(data) {
				onEscape()
				i++
				continue
			}
			next := data[i+1]
			switch next {
			case 0x7f, 0x08: // Alt+Backspace (backward kill word)
				onDeleteWord()
				i += 2
			case '[':
				// Scan CSI sequence to final byte (0x40..0x7e).
				end := i + 2
				for end < len(data) && (data[end] < 0x40 || data[end] > 0x7e) {
					end++
				}
				if end >= len(data) {
					i = len(data)
					continue
				}
				final := data[end]
				params := string(data[i+2 : end])
				i = end + 1
				handleCSIHumKey(params, final, onEnter, onClear, onEscape, onBackspace, onDeleteWord, onPrintable)
			case 'O':
				// SS3 sequence (e.g. \x1bOP): consume 3 bytes.
				if i+2 < len(data) {
					i += 3
				} else {
					i = len(data)
				}
			case ']':
				// OSC sequence: consume until BEL or ST.
				end := i + 2
				for end < len(data) {
					if data[end] == 0x07 {
						end++
						break
					}
					if data[end] == 0x1b && end+1 < len(data) && data[end+1] == '\\' {
						end += 2
						break
					}
					end++
				}
				i = end
			default:
				// Alt+key sequence: consume 2 bytes without polluting draftLinePrefix.
				i += 2
			}
		default:
			if b < 0x20 {
				i++
				continue
			}
			r, sz := utf8.DecodeRune(data[i:])
			if sz <= 0 {
				i++
				continue
			}
			if r != utf8.RuneError && r >= 0x20 && r != 0x7f {
				onPrintable(r)
			}
			i += sz
		}
	}

	if len(q.queues[addr]) > 0 {
		a.scheduleSendQueueWake()
	}
}

// handleCSIHumKey decodes Kitty CSI-u (\x1b[<cp>;<mod>u) and modifyOtherKeys (\x1b[27;<mod>;<cp>~)
// keystrokes relevant to Enter, Escape, Backspace, Ctrl+C/Ctrl+U/Ctrl+W/Alt+BS, and printable characters.
func handleCSIHumKey(params string, final byte, onEnter, onClear, onEscape, onBackspace, onDeleteWord func(), onPrintable func(rune)) {
	var cp rune
	var mod int
	switch final {
	case 'u':
		parts := strings.Split(params, ";")
		cpStr := parts[0]
		if colon := strings.IndexByte(cpStr, ':'); colon >= 0 {
			cpStr = cpStr[:colon]
		}
		v, err := strconv.ParseInt(cpStr, 10, 32)
		if err != nil {
			return
		}
		cp = rune(v)
		mod = 1
		if len(parts) >= 2 {
			modStr := parts[1]
			if colon := strings.IndexByte(modStr, ':'); colon >= 0 {
				modStr = modStr[:colon]
			}
			if mv, err := strconv.Atoi(modStr); err == nil && mv >= 1 {
				mod = mv
			}
		}
	case '~':
		parts := strings.Split(params, ";")
		if len(parts) != 3 || parts[0] != "27" {
			return
		}
		mv, err1 := strconv.Atoi(parts[1])
		cv, err2 := strconv.ParseInt(parts[2], 10, 32)
		if err1 != nil || err2 != nil {
			return
		}
		mod = mv
		cp = rune(cv)
	default:
		return
	}

	modBits := 0
	if mod > 1 {
		modBits = mod - 1
	}
	hasCtrl := modBits&4 != 0
	hasAlt := modBits&2 != 0
	hasShift := modBits&1 != 0

	switch {
	case cp == 27 && !hasCtrl && !hasAlt:
		onEscape()
	case cp == 13 && !hasCtrl && !hasAlt && !hasShift:
		onEnter()
	case (cp == 127 || cp == 8) && !hasCtrl && hasAlt:
		onDeleteWord()
	case (cp == 127 || cp == 8) && !hasCtrl && !hasAlt:
		onBackspace()
	case hasCtrl && !hasAlt && (cp == 'w' || cp == 'W'):
		onDeleteWord()
	case hasCtrl && !hasAlt && (cp == 'c' || cp == 'C' || cp == 'u' || cp == 'U'):
		onClear()
	case !hasCtrl && !hasAlt && cp >= 0x20 && cp != 0x7f && utf8.ValidRune(cp):
		onPrintable(cp)
	}
}

// findLivePaneVT returns the attached live PaneVT for addr (preferring focused, then most recently viewed).
func (a *App) findLivePaneVT(addr string) *vt.PaneVT {
	if addr == "" {
		return nil
	}
	a.runtimesMu.RLock()
	defer a.runtimesMu.RUnlock()
	var best *vt.PaneVT
	var bestTime time.Time
	var bestID layout.PaneID
	for _, rt := range a.runtimes {
		if rt == nil || rt.addr != addr || rt.vt == nil {
			continue
		}
		if rt.focused {
			return rt.vt
		}
		if best == nil || rt.lastViewedAt.After(bestTime) || (rt.lastViewedAt.Equal(bestTime) && rt.paneID < bestID) {
			best = rt.vt
			bestTime = rt.lastViewedAt
			bestID = rt.paneID
		}
	}
	return best
}

// probeLiveVTSlash inspects an attached terminal's live PaneVT screen (cached per PaneVT +
// RenderGen while unfrozen) for either an active slash/picker hold or positive clean empty
// prompt evidence.
func (a *App) probeLiveVTSlash(addr string) vtSlashProbe {
	p := a.findLivePaneVT(addr)
	if p == nil {
		if a.sendQ != nil {
			delete(a.sendQ.vtCache, addr)
		}
		return vtSlashProbe{}
	}
	q := a.ensureSendQueue()
	frozen := p.IsFrozen()
	genBefore := p.RenderGen()
	if !frozen {
		if cached, ok := q.vtCache[addr]; ok && cached.vt == p && cached.renderGen == genBefore {
			return cached
		}
	}
	lines, cx, cy, vis, _ := p.LiveScreenSnapshot()
	var holdReason string
	var cleanEmpty bool
	if len(lines) > 0 {
		holdReason, cleanEmpty = inspectVTScreen(lines, cx, cy, vis)
	}
	res := vtSlashProbe{
		vt:               p,
		renderGen:        genBefore,
		holdReason:       holdReason,
		cleanEmptyPrompt: cleanEmpty,
	}
	if !frozen && !p.IsFrozen() && p.RenderGen() == genBefore {
		q.vtCache[addr] = res
	}
	return res
}

// vtActiveSlashHold returns a non-empty hold reason when addr's attached PaneVT currently shows
// an unsent slash command on the prompt row or an active interactive picker/autocomplete overlay.
func (a *App) vtActiveSlashHold(addr string) string {
	return a.probeLiveVTSlash(addr).holdReason
}

func stripVTBoxBorders(line string) (stripped string, boxed bool) {
	s := strings.TrimSpace(line)
	if s == "" {
		return "", false
	}
	if r, sz := utf8.DecodeRuneInString(s); r == '│' || r == '┃' || r == '║' {
		boxed = true
		s = strings.TrimSpace(s[sz:])
	}
	if r, sz := utf8.DecodeLastRuneInString(s); r == '│' || r == '┃' || r == '║' {
		boxed = true
		s = strings.TrimSpace(s[:len(s)-sz])
	}
	return s, boxed
}

func isPureDecorationLine(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '─', '━', '═', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘',
			'├', '┤', '┬', '┴', '┼', '│', '┃', '║', '-', '=', '_',
			'·', '•', '╌', '╍', '┄', '┅', '┈', '┉':
			continue
		default:
			return false
		}
	}
	return true
}

func trimTrailingSoftwareCursor(s string) string {
	return strings.TrimSpace(strings.TrimRight(s, "█▏▎▍▌▋▊▉▯ "))
}

// extractPromptPayload inspects a single live screen row for an agent or shell prompt prefix.
// When allowShellPrefix is true (used for the hardware cursor row), shell prefixes ending in
// " $ ", " % ", " ❯ ", " › ", or " ➜ " are also recognized.
func extractPromptPayload(line string, allowShellPrefix bool) (payload string, isPrompt bool) {
	s, _ := stripVTBoxBorders(line)
	if s == "" {
		return "", false
	}
	r, sz := utf8.DecodeRuneInString(s)
	switch r {
	case '❯', '›', '>', '»', '➜':
		rest := s[sz:]
		if rest == "" {
			return "", true
		}
		next, _ := utf8.DecodeRuneInString(rest)
		if unicode.IsSpace(next) || next == '/' || strings.ContainsRune("█▏▎▍▌▋▊▉▯", next) {
			return strings.TrimSpace(rest), true
		}
	}
	if allowShellPrefix {
		// Recognize shell prompts like "user@host ~/repo $ /model" or "~/repo ❯ /model" on the cursor row.
		for _, sep := range []string{" ❯ ", " › ", " ➜ ", " $ ", " % "} {
			if idx := strings.LastIndex(s, sep); idx >= 0 {
				return strings.TrimSpace(s[idx+len(sep):]), true
			}
		}
		for _, suf := range []string{" ❯", " ›", " ➜", " $", " %"} {
			if strings.HasSuffix(s, suf) {
				return "", true
			}
		}
		if s == "$" || s == "%" {
			return "", true
		}
		if (strings.HasPrefix(s, "$ ") || strings.HasPrefix(s, "% ")) && len(s) >= 2 {
			return strings.TrimSpace(s[2:]), true
		}
	}
	return "", false
}

func isPromptSlashLine(line string, allowShellPrefix bool) (isPrompt bool, isSlash bool) {
	payload, ok := extractPromptPayload(line, allowShellPrefix)
	if !ok {
		return false, false
	}
	return true, isSlashCommandPrefix(trimTrailingSoftwareCursor(payload))
}

func isCleanEmptyPromptLine(line string) bool {
	payload, ok := extractPromptPayload(line, true)
	if !ok {
		return false
	}
	return trimTrailingSoftwareCursor(payload) == ""
}

func looksLikeCodeOrQuotedText(s string) bool {
	if strings.ContainsAny(s, "\"'`") {
		return true
	}
	for _, pref := range []string{"+", "-", "//", "/*", "* "} {
		if strings.HasPrefix(s, pref) {
			return true
		}
	}
	for _, tok := range []string{":=", "==", "!=", "&&", "||", "func ", "return ", "strings."} {
		if strings.Contains(s, tok) {
			return true
		}
	}
	return false
}

func normalizeSpacesLower(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

var vtPickerFooterPhrases = []string{
	"esc to cancel",
	"esc to exit",
	"esc to close",
	"esc to dismiss",
	"esc to go back",
	"esc to return",
	"escape to cancel",
	"escape to exit",
	"escape to close",
	"esc cancel",
	"esc close",
	"esc exit",
	"esc dismiss",
	"esc back",
	"enter to confirm",
	"enter to select",
	"enter to choose",
	"enter to apply",
	"press enter to select",
	"press enter to confirm",
	"enter select",
	"enter confirm",
	"↑/↓ to navigate",
	"↑↓ to navigate",
	"↑/↓ navigate",
	"↑↓ navigate",
	"↑/↓ to move",
	"↑/↓ to select",
	"up/down to navigate",
	"arrow keys to navigate",
}

func isPickerFooterLine(stripped string) bool {
	if len(stripped) < 8 || len(stripped) > 110 || looksLikeCodeOrQuotedText(stripped) {
		return false
	}
	low := normalizeSpacesLower(stripped)
	for _, phrase := range vtPickerFooterPhrases {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	return false
}

var vtPickerHeaderPrefixes = []string{
	"select model",
	"select a model",
	"choose model",
	"choose a model",
	"switch model",
	"change model",
	"pick a model",
	"available models",
	"select model and effort",
	"select reasoning effort",
	"model selection",
	"select theme",
	"slash commands",
}

func isPickerHeaderLine(stripped string) bool {
	if len(stripped) < 6 || len(stripped) > 64 || looksLikeCodeOrQuotedText(stripped) {
		return false
	}
	low := strings.TrimRight(normalizeSpacesLower(stripped), " :")
	for _, h := range vtPickerHeaderPrefixes {
		if low == h || strings.HasPrefix(low, h+" ") || strings.HasPrefix(low, h+"(") {
			return true
		}
	}
	return false
}

func isPickerOptionLine(stripped string) bool {
	if stripped == "" {
		return false
	}
	r, sz := utf8.DecodeRuneInString(stripped)
	switch r {
	case '❯', '›', '●', '○', '◉', '◯', '▸', '►', '▶', '•', '✓', '✔':
		rest := stripped[sz:]
		if rest != "" {
			next, _ := utf8.DecodeRuneInString(rest)
			if unicode.IsSpace(next) && strings.TrimSpace(rest) != "" {
				return true
			}
		}
	}
	// Numbered picker item like "1. Default (recommended)" or "2. Opus".
	i := 0
	for i < len(stripped) && stripped[i] >= '0' && stripped[i] <= '9' {
		i++
	}
	return i > 0 && i+2 < len(stripped) && stripped[i] == '.' && stripped[i+1] == ' '
}

func isSlashAutocompleteRow(stripped string) bool {
	if stripped == "" || looksLikeCodeOrQuotedText(stripped) || !strings.HasPrefix(stripped, "/") {
		return false
	}
	idx := strings.Index(stripped, "  ")
	if idx < 2 {
		return false
	}
	cmd := stripped[:idx]
	desc := strings.TrimSpace(stripped[idx:])
	if desc == "" || strings.ContainsAny(cmd, " \t") {
		return false
	}
	return isSlashCommandPrefix(cmd)
}

// detectVTSlashOrPicker inspects live emulator screen rows and cursor position for either:
//  1. an active unsent slash command on the active prompt row (e.g. "> /model", "❯ /mod"),
//  2. an active interactive model/slash picker overlay (footer hints or header+options), or
//  3. an active slash autocomplete suggestion list near the bottom of the screen.
func detectVTSlashOrPicker(lines []string, cursorX, cursorY int, cursorVisible bool) string {
	reason, _ := inspectVTScreen(lines, cursorX, cursorY, cursorVisible)
	return reason
}

// inspectVTScreen returns (holdReason, cleanEmptyPrompt) for a live emulator screen snapshot.
// cleanEmptyPrompt is true ONLY when holdReason == "" and there is positive evidence of a clean
// empty prompt row (cursor on a clean empty prompt, or in hidden-cursor Ink/React TUIs the
// bottom-most active prompt row is a clean empty prompt).
func inspectVTScreen(lines []string, cursorX, cursorY int, cursorVisible bool) (holdReason string, cleanEmptyPrompt bool) {
	_ = cursorX
	if len(lines) == 0 {
		return "", false
	}

	// 1. Direct hardware cursor row check (highest-signal active input line).
	cursorOnCleanPrompt := false
	cursorOnCleanEmptyPrompt := false
	cursorRowNonEmptyNonPrompt := false
	if cursorVisible && cursorY >= 0 && cursorY < len(lines) {
		isPrompt, isSlash := isPromptSlashLine(lines[cursorY], true)
		if isSlash {
			return "unsent slash command on prompt", false
		}
		if stripped, boxed := stripVTBoxBorders(lines[cursorY]); boxed && !strings.ContainsAny(stripped, "│┃║") {
			if isSlashCommandPrefix(trimTrailingSoftwareCursor(stripped)) && len(strings.Fields(stripped)) <= 2 {
				return "unsent slash command on prompt", false
			}
		}
		if isPrompt {
			cursorOnCleanPrompt = true
			cursorOnCleanEmptyPrompt = isCleanEmptyPromptLine(lines[cursorY])
		} else if stripped, _ := stripVTBoxBorders(lines[cursorY]); !isPureDecorationLine(stripped) {
			cursorRowNonEmptyNonPrompt = true
		}
	}

	type vtRow struct {
		raw      string
		stripped string
		boxed    bool
	}
	nonEmpty := make([]vtRow, 0, len(lines))
	for _, raw := range lines {
		stripped, boxed := stripVTBoxBorders(raw)
		if isPureDecorationLine(stripped) {
			continue
		}
		nonEmpty = append(nonEmpty, vtRow{raw: raw, stripped: stripped, boxed: boxed})
	}
	if len(nonEmpty) == 0 {
		return "", false
	}

	// 2. Bottom-up scan for the bottom-most active prompt line (handles Ink/React TUIs that hide
	// the hardware cursor via ?25l). Stops at the first prompt row so earlier output like a
	// markdown "> /model" blockquote above an empty "❯" prompt never false-positives.
	bottomPromptCleanEmpty := false
	if !cursorOnCleanPrompt {
		limit := len(nonEmpty) - 14
		if limit < 0 {
			limit = 0
		}
		for i := len(nonEmpty) - 1; i >= limit; i-- {
			isPrompt, isSlash := isPromptSlashLine(nonEmpty[i].raw, false)
			if isPrompt {
				if isSlash {
					return "unsent slash command on prompt", false
				}
				bottomPromptCleanEmpty = isCleanEmptyPromptLine(nonEmpty[i].raw)
				break
			}
			if nonEmpty[i].boxed && !strings.ContainsAny(nonEmpty[i].stripped, "│┃║") {
				if isSlashCommandPrefix(trimTrailingSoftwareCursor(nonEmpty[i].stripped)) && len(strings.Fields(nonEmpty[i].stripped)) <= 2 {
					return "unsent slash command on prompt", false
				}
			}
		}
	}

	// 3. Inspect bottom viewport window for interactive picker overlays or slash autocomplete lists.
	start := len(nonEmpty) - 18
	if start < 0 {
		start = 0
	}
	tail := nonEmpty[start:]

	lastCleanPrompt := -1
	for i := len(tail) - 1; i >= 0; i-- {
		if isCleanEmptyPromptLine(tail[i].raw) {
			lastCleanPrompt = i
			break
		}
	}

	// 3a. Picker footer hints (e.g. "Enter to confirm · Esc to exit", "↑/↓ to navigate · Esc to cancel").
	for i := len(tail) - 1; i >= 0; i-- {
		if !tail[i].boxed && i <= lastCleanPrompt {
			continue
		}
		if isPickerFooterLine(tail[i].stripped) {
			return "active interactive picker overlay", false
		}
	}

	// 3b. Picker header + option list (handles minimal pickers without a footer line).
	for i := 0; i < len(tail); i++ {
		if !isPickerHeaderLine(tail[i].stripped) {
			continue
		}
		maxOpt := i + 6
		if maxOpt >= len(tail) {
			maxOpt = len(tail) - 1
		}
		for j := i + 1; j <= maxOpt; j++ {
			if !tail[i].boxed && !tail[j].boxed && j <= lastCleanPrompt {
				continue
			}
			if isPickerOptionLine(tail[j].stripped) {
				return "active interactive picker overlay", false
			}
		}
	}

	// 3c. Adjacent slash autocomplete rows near the bottom (e.g. "/model  Select model").
	autoStart := len(tail) - 8
	if autoStart < 0 {
		autoStart = 0
	}
	autoCount := 0
	for i := autoStart; i < len(tail); i++ {
		if !tail[i].boxed && i <= lastCleanPrompt {
			continue
		}
		if isSlashAutocompleteRow(tail[i].stripped) {
			autoCount++
			if autoCount >= 2 {
				return "slash command menu open", false
			}
		}
	}

	// Positive clean empty prompt evidence:
	//  - Visible cursor sitting directly on a clean empty prompt row, OR
	//  - Hidden cursor (or cursor parked on a blank/border row) with the bottom-most active
	//    prompt row being a clean empty prompt (not a picker option or typed draft).
	if cursorOnCleanEmptyPrompt {
		return "", true
	}
	if !cursorOnCleanPrompt && !cursorRowNonEmptyNonPrompt && bottomPromptCleanEmpty {
		return "", true
	}
	return "", false
}

// activeSlashHoldReason returns a non-empty reason when addr currently has an active slash command
// or picker hold from either live PaneVT inspection or human keystroke state.
func (a *App) activeSlashHoldReason(addr string) string {
	if vtReason := a.vtActiveSlashHold(addr); vtReason != "" {
		return vtReason
	}
	if a.sendQ != nil {
		if hs := a.sendQ.human[addr]; hs != nil {
			if hs.isSlashDraft() {
				return "unsent slash command on prompt"
			}
			if hs.slashMenuSuspected {
				return "slash menu suspected"
			}
		}
	}
	return ""
}

// maybeEscalateSlashHold transitions the head queued message to NeedsManualAdmit=true once the
// safety TTL elapses while a slash command or picker hold is still unresolved, preventing blind
// auto-pasting onto an active slash prompt/menu.
func (a *App) maybeEscalateSlashHold(addr string) bool {
	if a.sendQ == nil || addr == "" {
		return false
	}
	q := a.sendQ
	list := q.queues[addr]
	if len(list) == 0 || q.inFlight[addr] != "" {
		return false
	}
	head := list[0]
	if head.NeedsManualAdmit || head.Force || q.admitAll[addr] {
		return false
	}
	t := a.state.Terminals[addr]
	if t == nil || !t.IsLive() {
		return false
	}
	st, _, _, _ := a.state.TerminalStatus(addr)
	if st == "working" || st == "blocked" {
		return false
	}
	slashReason := a.activeSlashHoldReason(addr)
	if slashReason == "" {
		return false
	}
	since := slashHoldSince(q.human[addr], head)
	if since.IsZero() || q.now().Sub(since) < q.effectiveSlashMenuTTL() {
		return false
	}
	head.NeedsManualAdmit = true
	head.SlashEscalated = true
	head.HoldReason = slashReason + " — manual admit required"
	head.AttemptAt = time.Time{}
	head.AttemptTurn = 0
	delete(q.admitAll, addr)
	a.state.SetToast(
		fmt.Sprintf("Held message from %s for %s (%s) — %s",
			sendSenderLabel(a.state, head.Sender), a.terminalDisplayLabel(addr), slashReason, a.inboxAdmitHint(addr)),
		true,
		5*time.Second,
	)
	a.syncQueuedState()
	return true
}

// maybeDeescalateSlashHold returns a slash-escalated head message (which never typed any bytes
// into the PTY) back to normal auto-delivery once the slash hold has cleared. Real manual-admit
// holds (Started==false, timeout, RPC error) stay sticky.
func (a *App) maybeDeescalateSlashHold(addr string) bool {
	if a.sendQ == nil || addr == "" {
		return false
	}
	list := a.sendQ.queues[addr]
	if len(list) == 0 || a.sendQ.inFlight[addr] != "" {
		return false
	}
	head := list[0]
	if !head.NeedsManualAdmit || !head.SlashEscalated {
		return false
	}
	a.reconcileHumanState(addr)
	if a.activeSlashHoldReason(addr) != "" {
		return false
	}
	head.NeedsManualAdmit = false
	head.SlashEscalated = false
	head.HoldReason = ""
	a.syncQueuedState()
	return true
}

// holdReasonForTarget evaluates whether addr can receive an automated peer message right now.
// When bypassHumanShield is true (e.g. explicit manual admit or --immediate), human quiet/draft/slash-menu
// checks are bypassed while target liveness and non-forced working/blocked status are still respected.
func (a *App) holdReasonForTarget(addr string, force, bypassHumanShield bool) (bool, string) {
	t := a.state.Terminals[addr]
	if t == nil || !t.IsLive() {
		return false, "target is not live"
	}
	st, _, _, _ := a.state.TerminalStatus(addr)
	if !force {
		switch st {
		case "working":
			return false, "target is working"
		case "blocked":
			return false, "target is blocked"
		}
	}
	if bypassHumanShield || force {
		return true, ""
	}

	q := a.ensureSendQueue()
	a.reconcileHumanState(addr)
	if list := q.queues[addr]; len(list) > 0 && list[0].NeedsManualAdmit {
		if list[0].HoldReason != "" {
			return false, list[0].HoldReason
		}
		return false, "awaiting manual admit"
	}
	if slashReason := a.activeSlashHoldReason(addr); slashReason != "" {
		return false, slashReason
	}
	if hs := q.human[addr]; hs != nil {
		if hs.hasUnsentDraft {
			return false, "unsent human draft"
		}
		if a.isHumanFocusedTerminal(addr) && !hs.lastKeyAt.IsZero() {
			quiet := q.effectiveQuietWindow()
			elapsed := q.now().Sub(hs.lastKeyAt)
			if elapsed < quiet {
				rem := int(math.Ceil((quiet - elapsed).Seconds()))
				if rem < 1 {
					rem = 1
				}
				return false, fmt.Sprintf("focused pane active (%ds quiet left)", rem)
			}
		}
	}
	return true, ""
}

// enqueueSendMessage validates and queues a peer/CLI message for target.
// If the message is dispatched immediately, doneCh receives its delivery outcome asynchronously
// (allowing off-loop callers like handleControlRequest to wait without blocking App.Run).
func (a *App) enqueueSendMessage(
	ctx context.Context,
	target, text, caller string,
	force, immediate bool,
) (resp sendAttemptOutcome, doneCh <-chan sendAttemptOutcome) {
	target = strings.TrimSpace(target)
	if target == "" {
		return sendAttemptOutcome{OK: false, Error: "agent.send requires --terminal"}, nil
	}
	if text == "" {
		return sendAttemptOutcome{OK: false, Error: "agent.send requires non-empty --text"}, nil
	}
	if len(text) > maxQueuedMessageBytes {
		return sendAttemptOutcome{
			OK:    false,
			Error: fmt.Sprintf("message exceeds %d KiB limit (%d bytes)", maxQueuedMessageBytes/1024, len(text)),
		}, nil
	}

	addr, ok := a.state.ResolveTerminalAddress(target)
	if !ok {
		return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("terminal %q not found", target)}, nil
	}
	t := a.state.Terminals[addr]
	if t == nil || !t.IsLive() {
		return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("terminal %q is not live", addr)}, nil
	}

	q := a.ensureSendQueue()
	if len(q.queues[addr]) >= maxQueuedPerTerminal {
		return sendAttemptOutcome{
			OK:    false,
			Error: fmt.Sprintf("send queue for %s is full (max %d messages)", addr, maxQueuedPerTerminal),
		}, nil
	}

	q.nextSeq++
	msg := &QueuedMessage{
		ID:       fmt.Sprintf("q%d", q.nextSeq),
		Target:   addr,
		Sender:   strings.TrimSpace(caller),
		Text:     text,
		Force:    force,
		QueuedAt: q.now(),
	}

	// If an earlier slash-escalated head is now clear, try draining it first to preserve FIFO order.
	if len(q.queues[addr]) > 0 && q.inFlight[addr] == "" && a.maybeDeescalateSlashHold(addr) {
		a.tryDrainSendQueue(ctx, addr)
	}

	// Determine whether we can dispatch immediately without violating FIFO order.
	ready, reason := a.holdReasonForTarget(addr, force, immediate)
	canDispatchNow := ready && q.inFlight[addr] == "" && len(q.queues[addr]) == 0
	if !canDispatchNow {
		if len(q.queues[addr]) > 0 || q.inFlight[addr] != "" {
			if reason == "" {
				reason = "queued behind earlier message"
			}
		}
		msg.HoldReason = reason
		q.queues[addr] = append(q.queues[addr], msg)
		escalated := false
		if len(q.queues[addr]) == 1 && !force && !immediate {
			escalated = a.maybeEscalateSlashHold(addr)
		}
		a.syncQueuedState()
		a.scheduleSendQueueWake()
		if !escalated && (a.isHumanFocusedTerminal(addr) || a.activeSlashHoldReason(addr) != "" || (q.human[addr] != nil && q.human[addr].hasUnsentDraft)) {
			a.state.SetToast(
				fmt.Sprintf("Queued message from %s for %s (%s)", sendSenderLabel(a.state, msg.Sender), a.terminalDisplayLabel(addr), msg.HoldReason),
				false,
				2500*time.Millisecond,
			)
		}
		return sendAttemptOutcome{
			OK:         true,
			Delivered:  false,
			Queued:     true,
			ID:         msg.ID,
			Target:     addr,
			QueueLen:   len(q.queues[addr]),
			HoldReason: msg.HoldReason,
		}, nil
	}

	q.queues[addr] = append(q.queues[addr], msg)
	a.syncQueuedState()
	ch := make(chan sendAttemptOutcome, 1)
	a.dispatchHeadSend(ctx, addr, immediate, ch)
	return sendAttemptOutcome{
		OK:       true,
		Queued:   true,
		ID:       msg.ID,
		Target:   addr,
		QueueLen: len(q.queues[addr]),
	}, ch
}

// dispatchHeadSend launches the single serialized delivery goroutine for queues[addr][0].
func (a *App) dispatchHeadSend(ctx context.Context, addr string, bypassHumanShield bool, notifyCh chan sendAttemptOutcome) {
	q := a.ensureSendQueue()
	list := q.queues[addr]
	if len(list) == 0 || q.inFlight[addr] != "" {
		return
	}
	msg := list[0]
	client := a.currentClient()
	sendFn := q.sendFn
	if sendFn == nil {
		if client == nil {
			msg.NeedsManualAdmit = true
			msg.HoldReason = "not connected to herdr-core"
			if notifyCh != nil {
				notifyCh <- sendAttemptOutcome{
					OK:         false,
					Error:      "not connected to herdr-core",
					Target:     addr,
					ID:         msg.ID,
					Queued:     true,
					QueueLen:   len(list),
					HoldReason: msg.HoldReason,
				}
			}
			return
		}
		sendFn = client.SendTerminalWithParams
	}

	rawState := ""
	if t := a.state.Terminals[addr]; t != nil && t.Status != nil {
		rawState = t.Status.State
	}
	params := hc.SendParams{
		Terminal: addr,
		Text:     msg.Text,
		Force:    msg.Force,
		Caller:   msg.Sender,
	}
	if !msg.Force && !bypassHumanShield && rawState == "idle" {
		params.If = "idle"
	}

	msgID := msg.ID
	q.inFlight[addr] = msgID
	a.syncQueuedState()
	parentCtx := a.bgCtx()
	if parentCtx == nil && ctx != nil {
		parentCtx = ctx
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	a.safeGo("send-queue", func() {
		callCtx, cancel := context.WithTimeout(parentCtx, sendDeliveryTimeout)
		res, err := sendFn(callCtx, params)
		cancel()
		a.post(func() {
			a.onSendAttemptFinished(parentCtx, addr, msgID, res, err, notifyCh)
			a.markDirty()
		})
	})
}

func (a *App) onSendAttemptFinished(
	ctx context.Context,
	addr, msgID string,
	res hc.SendResult,
	err error,
	notifyCh chan sendAttemptOutcome,
) {
	q := a.ensureSendQueue()
	if q.inFlight[addr] == msgID {
		delete(q.inFlight, addr)
	}

	list := q.queues[addr]
	if len(list) == 0 || list[0].ID != msgID {
		// Item was discarded or queue was cleared while in-flight.
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:       true,
				Target:   addr,
				ID:       msgID,
				QueueLen: len(list),
			}
		}
		a.tryDrainSendQueue(ctx, addr)
		a.scheduleSendQueueWake()
		return
	}

	msg := list[0]

	// Case 1: Delivered and target started (or non-agent shell with Started == nil).
	if err == nil && (res.Started == nil || *res.Started) {
		q.queues[addr] = list[1:]
		if len(q.queues[addr]) == 0 {
			delete(q.queues, addr)
			delete(q.admitAll, addr)
		}
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:        true,
				Delivered: true,
				Queued:    false,
				ID:        msg.ID,
				Target:    addr,
				QueueLen:  len(q.queues[addr]),
				Turn:      res.Turn,
				Started:   res.Started,
			}
		}
		// If herdr-core already observed the target transition into working/blocked from this send,
		// wait for the subsequent core_events idle/done transition before draining the next FIFO item.
		if res.Status != nil && (*res.Status == "working" || *res.Status == "blocked") {
			if next := q.queues[addr]; len(next) > 0 && !next[0].Force && !q.admitAll[addr] {
				next[0].HoldReason = "target is " + *res.Status
				a.scheduleSendQueueWake()
				return
			}
		}
		a.tryDrainSendQueue(ctx, addr)
		a.scheduleSendQueueWake()
		return
	}

	// Case 2: hc refused before typing (0 bytes written) because target is blocked or status changed.
	if hc.IsRPCErrorKind(err, "blocked") || hc.IsRPCErrorKind(err, "status_mismatch") {
		msg.Attempts++
		msg.NeedsManualAdmit = false
		msg.HoldReason = "target busy/blocked"
		delete(q.admitAll, addr)
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:         true,
				Delivered:  false,
				Queued:     true,
				ID:         msg.ID,
				Target:     addr,
				QueueLen:   len(q.queues[addr]),
				HoldReason: msg.HoldReason,
			}
		}
		a.scheduleSendQueueWake()
		return
	}

	// Case 3: Target exited or disappeared — drop queue cleanly.
	if hc.IsRPCErrorKind(err, "finished") || hc.IsRPCErrorKind(err, "not_found") {
		a.onTerminalGone(addr)
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:     false,
				Error:  err.Error(),
				Target: addr,
				ID:     msg.ID,
			}
		}
		return
	}

	// Case 4: Started == false ("did not start working", e.g. /model picker ate input).
	// Retain at head with NeedsManualAdmit=true so we neither lose the message nor spam the picker.
	if err == nil && res.Started != nil && !*res.Started {
		msg.Attempts++
		msg.NeedsManualAdmit = true
		msg.SlashEscalated = false
		msg.HoldReason = "target did not start a turn (menu or prompt busy)"
		msg.AttemptTurn = res.Turn
		msg.AttemptAt = q.now()
		delete(q.admitAll, addr)
		a.state.SetToast(
			fmt.Sprintf("Held message from %s (%s did not start working) — %s",
				sendSenderLabel(a.state, msg.Sender), a.terminalDisplayLabel(addr), a.inboxAdmitHint(addr)),
			true,
			5*time.Second,
		)
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:         true,
				Delivered:  false,
				Queued:     true,
				ID:         msg.ID,
				Target:     addr,
				QueueLen:   len(q.queues[addr]),
				HoldReason: msg.HoldReason,
				Turn:       res.Turn,
				Started:    res.Started,
			}
		}
		a.scheduleSendQueueWake()
		return
	}

	// Case 5: Delivery timed out (herdr-core has no RPC cancel, so delivery outcome is unknown).
	// Hold at head without auto-retrying or claiming hard failure so the human can verify first.
	if errors.Is(err, context.DeadlineExceeded) {
		msg.Attempts++
		msg.NeedsManualAdmit = true
		msg.SlashEscalated = false
		msg.HoldReason = "delivery outcome unknown (timed out); verify target before re-delivering"
		msg.AttemptAt = time.Time{}
		msg.AttemptTurn = 0
		delete(q.admitAll, addr)
		a.state.SetToast(
			fmt.Sprintf("Send to %s timed out (outcome unknown) — verify target before running: ship send --admit %s",
				a.terminalDisplayLabel(addr), addr),
			false,
			5*time.Second,
		)
		if notifyCh != nil {
			notifyCh <- sendAttemptOutcome{
				OK:         false,
				Error:      msg.HoldReason,
				Delivered:  false,
				Queued:     true,
				ID:         msg.ID,
				Target:     addr,
				QueueLen:   len(q.queues[addr]),
				HoldReason: msg.HoldReason,
			}
		}
		a.scheduleSendQueueWake()
		return
	}

	// Case 6: Other RPC failure (e.g. socket hiccup) — retain at head awaiting manual admit.
	msg.Attempts++
	msg.NeedsManualAdmit = true
	msg.SlashEscalated = false
	msg.HoldReason = "delivery failed: " + diag.Scrub(err.Error())
	msg.AttemptAt = time.Time{}
	msg.AttemptTurn = 0
	delete(q.admitAll, addr)
	a.reportRuntimeError("send-queue", fmt.Sprintf("Deliver to %s failed: %v", a.terminalDisplayLabel(addr), err), err, 4*time.Second)
	if notifyCh != nil {
		notifyCh <- sendAttemptOutcome{
			OK:         false,
			Error:      err.Error(),
			Delivered:  false,
			Queued:     true,
			ID:         msg.ID,
			Target:     addr,
			QueueLen:   len(q.queues[addr]),
			HoldReason: msg.HoldReason,
		}
	}
	a.scheduleSendQueueWake()
}

// tryDrainSendQueue attempts to deliver the head queued message for addr if ready.
func (a *App) tryDrainSendQueue(ctx context.Context, addr string) {
	if a.sendQ == nil || addr == "" {
		return
	}
	q := a.sendQ
	list := q.queues[addr]
	if len(list) == 0 || q.inFlight[addr] != "" {
		return
	}
	a.maybeDeescalateSlashHold(addr)
	head := list[0]
	bypass := q.admitAll[addr]
	ready, reason := a.holdReasonForTarget(addr, head.Force, bypass)
	if !ready {
		if !head.NeedsManualAdmit {
			if reason != "" {
				head.HoldReason = reason
			}
			a.maybeEscalateSlashHold(addr)
		}
		return
	}
	a.dispatchHeadSend(ctx, addr, bypass, nil)
}

// tryDrainAllSendQueues reconciles human state on all tracked terminals, attempts to drain every
// terminal with queued messages, and refreshes the zero-idle-CPU wake timer.
func (a *App) tryDrainAllSendQueues(ctx context.Context) {
	if a.sendQ == nil {
		return
	}
	for addr := range a.sendQ.human {
		a.reconcileHumanState(addr)
	}
	if len(a.sendQ.queues) == 0 {
		a.stopSendQueueTimer()
		return
	}
	addrs := make([]string, 0, len(a.sendQ.queues))
	for addr, list := range a.sendQ.queues {
		if len(list) > 0 {
			addrs = append(addrs, addr)
		}
	}
	for _, addr := range addrs {
		a.tryDrainSendQueue(ctx, addr)
	}
	a.scheduleSendQueueWake()
}

// scheduleSendQueueWake arms a single zero-idle-CPU timer ONLY for the earliest expiry among
// terminals waiting on a timed human hold (focused quiet window, slash-menu TTL, or draft TTL).
// When no such hold is active, any existing timer is stopped.
func (a *App) scheduleSendQueueWake() {
	a.syncQueuedState()
	if a.sendQ == nil || len(a.sendQ.queues) == 0 {
		a.stopSendQueueTimer()
		return
	}
	q := a.sendQ
	now := q.now()
	quiet := q.effectiveQuietWindow()
	slashTTL := q.effectiveSlashMenuTTL()
	draftTTL := q.effectiveDraftTTL()
	var earliestDue time.Time

	for addr, list := range q.queues {
		if len(list) == 0 || q.inFlight[addr] != "" {
			continue
		}
		head := list[0]
		if head.Force {
			continue
		}
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			continue
		}
		st, _, _, _ := a.state.TerminalStatus(addr)
		if st == "working" || st == "blocked" {
			continue
		}
		if head.HoldReason == "target busy/blocked" || head.HoldReason == "target is working" || head.HoldReason == "target is blocked" {
			continue
		}
		a.maybeDeescalateSlashHold(addr)
		a.reconcileHumanState(addr)
		hs := q.human[addr]
		probe := a.probeLiveVTSlash(addr)
		var holdExp time.Time
		switch {
		case head.NeedsManualAdmit:
			// Sticky manual admits (Started==false, timeout, RPC error) never arm timers.
			// For SlashEscalated heads, arm a single quiet-window wake ONLY when the human just
			// pressed a key (e.g. Esc/Enter to close /model) so we re-check after PTY redraw.
			if head.SlashEscalated && hs != nil && !hs.lastKeyAt.IsZero() && now.Sub(hs.lastKeyAt) < quiet {
				holdExp = hs.lastKeyAt.Add(quiet)
			} else {
				continue
			}
		case hs.hasSlashHold() || probe.holdReason != "":
			if hs != nil && hs.slashMenuSuspected && !hs.isSlashDraft() &&
				!hs.lastKeyAt.IsZero() && probe.vt != nil && probe.holdReason == "" && probe.cleanEmptyPrompt {
				// Option (b): live VT already shows a clean empty prompt; wake once quietWindow elapses.
				holdExp = hs.lastKeyAt.Add(quiet)
			} else {
				since := slashHoldSince(hs, head)
				if since.IsZero() {
					since = now
				}
				holdExp = since.Add(slashTTL)
			}
		case hs != nil && hs.hasUnsentDraft && !hs.lastKeyAt.IsZero():
			holdExp = hs.lastKeyAt.Add(draftTTL)
		case hs != nil && a.isHumanFocusedTerminal(addr) && !hs.lastKeyAt.IsZero():
			if exp := hs.lastKeyAt.Add(quiet); exp.After(now) {
				holdExp = exp
			} else {
				continue
			}
		default:
			continue
		}
		if !holdExp.After(now) {
			holdExp = now.Add(20 * time.Millisecond)
		}
		due := holdExp.Add(20 * time.Millisecond)
		if earliestDue.IsZero() || due.Before(earliestDue) {
			earliestDue = due
		}
	}

	if earliestDue.IsZero() {
		a.stopSendQueueTimer()
		return
	}
	if q.timer != nil && !q.timerDue.IsZero() {
		diff := earliestDue.Sub(q.timerDue)
		if diff < 0 {
			diff = -diff
		}
		if diff < 50*time.Millisecond {
			return
		}
	}

	a.stopSendQueueTimer()
	delay := earliestDue.Sub(now)
	if delay < 20*time.Millisecond {
		delay = 20 * time.Millisecond
	}
	q.timerDue = earliestDue
	gen := q.timerGen
	q.timer = time.AfterFunc(delay, func() {
		a.post(func() {
			if a.sendQ == nil || a.sendQ.timerGen != gen {
				return
			}
			a.sendQ.timer = nil
			a.sendQ.timerDue = time.Time{}
			a.tryDrainAllSendQueues(a.bgCtx())
			a.markDirty()
		})
	})
}

// resolveLateStartIfApplicable pops a head message held for Started==false when the target
// starts working or advances its turn shortly afterward (<= lateStartResolveWindow) with no
// intervening human input. Unrelated later turns beyond the window never pop held messages.
func (a *App) resolveLateStartIfApplicable(addr string, startedWorking bool, newTurn uint64) {
	if a.sendQ == nil || addr == "" {
		return
	}
	list := a.sendQ.queues[addr]
	if len(list) == 0 || a.sendQ.inFlight[addr] != "" {
		return
	}
	head := list[0]
	if !head.NeedsManualAdmit || head.AttemptAt.IsZero() {
		return
	}
	elapsed := a.sendQ.now().Sub(head.AttemptAt)
	if elapsed < 0 || elapsed > lateStartResolveWindow {
		return
	}
	if hs := a.sendQ.human[addr]; hs != nil && hs.lastKeyAt.After(head.AttemptAt) {
		return
	}
	if !startedWorking && newTurn <= head.AttemptTurn {
		return
	}
	a.sendQ.queues[addr] = list[1:]
	if len(a.sendQ.queues[addr]) == 0 {
		delete(a.sendQ.queues, addr)
		delete(a.sendQ.admitAll, addr)
	}
	a.syncQueuedState()
	a.logDiagError("send-queue", fmt.Sprintf("assumed late start delivered %s to %s", head.ID, addr), nil)
	a.state.SetToast(
		fmt.Sprintf("Delivered %s to %s (late turn start)", head.ID, a.terminalDisplayLabel(addr)),
		false,
		2500*time.Millisecond,
	)
}

// onTerminalStatusChanged updates slash-menu/draft heuristics and drains ready queued messages on status changes.
func (a *App) onTerminalStatusChanged(ctx context.Context, addr, prevState, newState string) {
	if a.sendQ == nil || addr == "" {
		return
	}
	if newState == "working" {
		if prevState != "working" {
			a.resolveLateStartIfApplicable(addr, true, 0)
		}
		if hs := a.sendQ.human[addr]; hs != nil {
			hs.slashMenuSuspected = false
			if prevState != "working" {
				hs.hasUnsentDraft = false
				hs.draftLinePrefix = ""
			}
		}
	}
	if newState != "working" && newState != "blocked" {
		a.tryDrainSendQueue(ctx, addr)
		a.scheduleSendQueueWake()
	}
}

// onTerminalTurnAdvanced clears suspected slash menus and triggers queue drain when a turn finishes.
func (a *App) onTerminalTurnAdvanced(ctx context.Context, addr string, newTurn uint64) {
	if a.sendQ == nil || addr == "" {
		return
	}
	a.resolveLateStartIfApplicable(addr, false, newTurn)
	if hs := a.sendQ.human[addr]; hs != nil {
		if !hs.slashMenuSuspected || newTurn > hs.slashBaseTurn {
			hs.slashMenuSuspected = false
		}
		if !hs.isSlashDraft() {
			hs.hasUnsentDraft = false
			hs.draftLinePrefix = ""
		}
	}
	a.tryDrainSendQueue(ctx, addr)
	a.scheduleSendQueueWake()
}

// onTerminalGone drops queued messages and human state when a terminal finishes or is removed.
func (a *App) onTerminalGone(addr string) {
	if a.sendQ == nil || addr == "" {
		return
	}
	if dropped := len(a.sendQ.queues[addr]); dropped > 0 {
		a.logDiagError("send-queue", fmt.Sprintf("dropped %d queued message(s) for exited terminal %s", dropped, addr), nil)
	}
	delete(a.sendQ.queues, addr)
	delete(a.sendQ.admitAll, addr)
	delete(a.sendQ.human, addr)
	delete(a.sendQ.vtCache, addr)
	a.scheduleSendQueueWake()
}

// pruneDeadSendQueues removes queues belonging to terminals that are no longer live after reconnect/missed events.
func (a *App) pruneDeadSendQueues() {
	if a.sendQ == nil {
		return
	}
	for addr := range a.sendQ.queues {
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			a.onTerminalGone(addr)
		}
	}
}

// listQueuedMessages returns a sorted snapshot of queued messages (all terminals or a specific terminal).
func (a *App) listQueuedMessages(terminalFilter string) ([]QueuedMessage, error) {
	if a.sendQ == nil {
		return nil, nil
	}
	filterAddr := ""
	if strings.TrimSpace(terminalFilter) != "" {
		addr, ok := a.state.ResolveTerminalAddress(terminalFilter)
		if !ok {
			return nil, fmt.Errorf("terminal %q not found", terminalFilter)
		}
		filterAddr = addr
	}

	var out []QueuedMessage
	for addr, list := range a.sendQ.queues {
		if filterAddr != "" && addr != filterAddr {
			continue
		}
		for _, m := range list {
			out = append(out, *m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].QueuedAt.Equal(out[j].QueuedAt) {
			return out[i].QueuedAt.Before(out[j].QueuedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// admitQueuedMessages manually clears human/slash-menu/NeedsManualAdmit holds on target and dispatches delivery.
// When deliverAll is false, delivers id (or head if id == ""); when deliverAll is true, delivers the entire queue.
func (a *App) admitQueuedMessages(
	ctx context.Context,
	target, id string,
	deliverAll bool,
) (sendAttemptOutcome, <-chan sendAttemptOutcome) {
	target = strings.TrimSpace(target)
	if target == "" {
		return sendAttemptOutcome{OK: false, Error: "agent.inbox deliver requires --terminal"}, nil
	}
	addr, ok := a.state.ResolveTerminalAddress(target)
	if !ok {
		return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("terminal %q not found", target)}, nil
	}
	q := a.ensureSendQueue()
	list := q.queues[addr]
	if len(list) == 0 {
		return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("no queued messages for %s", addr)}, nil
	}
	if q.inFlight[addr] != "" {
		return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("delivery already in flight for %s", addr)}, nil
	}

	if hs := q.human[addr]; hs != nil {
		hs.slashMenuSuspected = false
		hs.hasUnsentDraft = false
		hs.draftLinePrefix = ""
	}

	if deliverAll {
		for _, m := range list {
			m.NeedsManualAdmit = false
			m.SlashEscalated = false
			m.HoldReason = ""
		}
		q.admitAll[addr] = true
	} else {
		idx := 0
		if strings.TrimSpace(id) != "" {
			idx = -1
			for i, m := range list {
				if m.ID == strings.TrimSpace(id) {
					idx = i
					break
				}
			}
			if idx < 0 {
				return sendAttemptOutcome{OK: false, Error: fmt.Sprintf("queued message %q not found for %s", id, addr)}, nil
			}
		}
		if idx > 0 {
			chosen := list[idx]
			copy(list[1:idx+1], list[0:idx])
			list[0] = chosen
			q.queues[addr] = list
		}
		list[0].NeedsManualAdmit = false
		list[0].SlashEscalated = false
		list[0].HoldReason = ""
	}

	ch := make(chan sendAttemptOutcome, 1)
	a.dispatchHeadSend(ctx, addr, true, ch)
	return sendAttemptOutcome{
		OK:       true,
		Queued:   true,
		ID:       q.queues[addr][0].ID,
		Target:   addr,
		QueueLen: len(q.queues[addr]),
	}, ch
}

// discardQueuedMessage removes a single queued message by ID from target's queue.
func (a *App) discardQueuedMessage(target, id string) (int, error) {
	target = strings.TrimSpace(target)
	id = strings.TrimSpace(id)
	if target == "" || id == "" {
		return 0, fmt.Errorf("agent.inbox discard requires --terminal and --id")
	}
	addr, ok := a.state.ResolveTerminalAddress(target)
	if !ok {
		return 0, fmt.Errorf("terminal %q not found", target)
	}
	if a.sendQ == nil {
		return 0, fmt.Errorf("queued message %q not found for %s", id, addr)
	}
	list := a.sendQ.queues[addr]
	idx := -1
	for i, m := range list {
		if m.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return len(list), fmt.Errorf("queued message %q not found for %s", id, addr)
	}
	if a.sendQ.inFlight[addr] == id {
		return len(list), fmt.Errorf("queued message %q for %s is currently being delivered", id, addr)
	}
	list = append(list[:idx], list[idx+1:]...)
	if len(list) == 0 {
		delete(a.sendQ.queues, addr)
		delete(a.sendQ.admitAll, addr)
	} else {
		a.sendQ.queues[addr] = list
	}
	a.syncQueuedState()
	a.scheduleSendQueueWake()
	return len(list), nil
}

// clearQueuedMessages removes all queued messages for target (or every terminal when clearAll is true).
func (a *App) clearQueuedMessages(target string, clearAll bool) (int, error) {
	if a.sendQ == nil {
		return 0, nil
	}
	if clearAll {
		cleared := a.totalSendQueueCount()
		a.sendQ.queues = make(map[string][]*QueuedMessage)
		a.sendQ.admitAll = make(map[string]bool)
		a.syncQueuedState()
		a.stopSendQueueTimer()
		return cleared, nil
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return 0, fmt.Errorf("agent.inbox clear requires --terminal or --all true")
	}
	addr, ok := a.state.ResolveTerminalAddress(target)
	if !ok {
		return 0, fmt.Errorf("terminal %q not found", target)
	}
	cleared := len(a.sendQ.queues[addr])
	delete(a.sendQ.queues, addr)
	delete(a.sendQ.admitAll, addr)
	a.syncQueuedState()
	a.scheduleSendQueueWake()
	return cleared, nil
}

func sendSenderLabel(st *state.AppState, sender string) string {
	sender = strings.TrimSpace(sender)
	if sender == "" {
		return "peer"
	}
	if st != nil {
		if t := st.Terminals[sender]; t != nil {
			if dn := strings.TrimSpace(t.DisplayName()); dn != "" && dn != sender {
				return dn + " (" + sender + ")"
			}
		}
	}
	return sender
}

func (a *App) terminalDisplayLabel(addr string) string {
	if t := a.state.Terminals[addr]; t != nil {
		if dn := strings.TrimSpace(t.DisplayName()); dn != "" {
			return dn
		}
	}
	return addr
}

func (a *App) buildLSSnapshot() control.LSSnapshot {
	snap := a.state.BuildLSSnapshot(true)
	if a.sendQ == nil || len(a.sendQ.queues) == 0 {
		return snap
	}
	for wi := range snap.Workspaces {
		for ti := range snap.Workspaces[wi].Tabs {
			for pi := range snap.Workspaces[wi].Tabs[ti].Panes {
				addr := snap.Workspaces[wi].Tabs[ti].Panes[pi].Terminal
				if n := a.sendQueueCount(addr); n > 0 {
					snap.Workspaces[wi].Tabs[ti].Panes[pi].QueuedMessages = n
				}
			}
		}
	}
	return snap
}

func outcomeToControlResponse(out sendAttemptOutcome) control.Response {
	data := map[string]any{
		"delivered": out.Delivered,
		"queued":    out.Queued,
		"queue_len": out.QueueLen,
	}
	if out.ID != "" {
		data["id"] = out.ID
	}
	if out.Target != "" {
		data["target"] = out.Target
	}
	if out.HoldReason != "" {
		data["hold_reason"] = out.HoldReason
	}
	if out.Turn > 0 {
		data["turn"] = out.Turn
	}
	if out.Started != nil {
		data["started"] = *out.Started
	}
	if !out.OK {
		return control.Response{OK: false, Error: out.Error, Data: data}
	}
	return control.Response{OK: true, Data: data}
}

func (a *App) handleAgentSendSync(ctx context.Context, req control.Request) (sendAttemptOutcome, <-chan sendAttemptOutcome) {
	args := req.Args
	target := strings.TrimSpace(argString(args, "terminal"))
	if target == "" {
		target = strings.TrimSpace(argString(args, "target"))
	}
	text := argString(args, "text")
	caller := strings.TrimSpace(argString(args, "caller"))
	if caller == "" {
		caller = strings.TrimSpace(req.CallerTerminal)
	}
	force := argBool(args, "force", false)
	immediate := argBool(args, "immediate", false)
	return a.enqueueSendMessage(ctx, target, text, caller, force, immediate)
}

func (a *App) handleAgentInboxSync(ctx context.Context, req control.Request) (control.Response, <-chan sendAttemptOutcome) {
	args := req.Args
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "" {
		action = "list"
	}
	target := strings.TrimSpace(argString(args, "terminal"))
	if target == "" {
		target = strings.TrimSpace(argString(args, "target"))
	}
	id := strings.TrimSpace(argString(args, "id"))
	all := argBool(args, "all", false)

	switch action {
	case "list":
		items, err := a.listQueuedMessages(target)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}, nil
		}
		if items == nil {
			items = []QueuedMessage{}
		}
		return control.Response{OK: true, Data: map[string]any{"items": items, "total": len(items)}}, nil
	case "deliver":
		out, ch := a.admitQueuedMessages(ctx, target, id, false)
		return outcomeToControlResponse(out), ch
	case "deliver_all":
		out, ch := a.admitQueuedMessages(ctx, target, "", true)
		return outcomeToControlResponse(out), ch
	case "discard":
		rem, err := a.discardQueuedMessage(target, id)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}, nil
		}
		return control.Response{OK: true, Data: map[string]any{"discarded": true, "id": id, "queue_len": rem}}, nil
	case "clear":
		if target != "" && all {
			return control.Response{OK: false, Error: "agent.inbox clear: cannot combine terminal with all=true"}, nil
		}
		cleared, err := a.clearQueuedMessages(target, all)
		if err != nil {
			return control.Response{OK: false, Error: err.Error()}, nil
		}
		return control.Response{OK: true, Data: map[string]any{"cleared": cleared, "queue_len": 0}}, nil
	default:
		return control.Response{OK: false, Error: fmt.Sprintf("invalid agent.inbox action %q (want list|deliver|deliver_all|discard|clear)", action)}, nil
	}
}

// handleSendControlRequest runs off the main UI event loop so immediate agent.send / agent.inbox deliver
// calls can wait for herdr-core's terminal.send response without blocking App.Run.
func (a *App) handleSendControlRequest(appCtx, reqCtx context.Context, req control.Request) control.Response {
	type initResult struct {
		resp   control.Response
		doneCh <-chan sendAttemptOutcome
	}
	initCh := make(chan initResult, 1)
	a.post(func() {
		if a.quit {
			initCh <- initResult{resp: control.Response{OK: false, Error: "ship is shutting down"}}
			return
		}
		var res initResult
		if req.Command == "agent.send" {
			out, ch := a.handleAgentSendSync(appCtx, req)
			res = initResult{resp: outcomeToControlResponse(out), doneCh: ch}
		} else {
			r, ch := a.handleAgentInboxSync(appCtx, req)
			res = initResult{resp: r, doneCh: ch}
		}
		a.markDirty()
		initCh <- res
	})

	var init initResult
	select {
	case init = <-initCh:
	case <-reqCtx.Done():
		return control.Response{OK: false, Error: "control request timed out"}
	case <-appCtx.Done():
		return control.Response{OK: false, Error: "ship stopped"}
	}

	if init.doneCh == nil {
		return init.resp
	}

	select {
	case outcome := <-init.doneCh:
		return outcomeToControlResponse(outcome)
	case <-reqCtx.Done():
		// Delivery continues asynchronously inside ship; report queued status rather than losing it.
		return init.resp
	case <-appCtx.Done():
		return control.Response{OK: false, Error: "ship stopped"}
	}
}

// --- ModalInbox (Milestone 2: TUI Queued Messages Inbox & Badges) ---

// inboxAdmitHint builds a live toast hint using the active open_inbox binding (if bound) plus the CLI fallback.
func (a *App) inboxAdmitHint(addr string) string {
	if a.keymap != nil {
		if specs := a.keymap.ByAction[config.ActionOpenInbox]; len(specs) > 0 && strings.TrimSpace(specs[0]) != "" {
			return fmt.Sprintf("press %s or run: ship send --admit %s", strings.TrimSpace(specs[0]), addr)
		}
	}
	return fmt.Sprintf("run: ship send --admit %s", addr)
}

// syncQueuedState projects sendQueueManager counts onto AppState.QueuedCounts for pure UI badge
// rendering and live-refreshes ModalInbox whenever it is open.
func (a *App) syncQueuedState() {
	if a.state == nil {
		return
	}
	if a.sendQ == nil || len(a.sendQ.queues) == 0 {
		a.state.QueuedCounts = nil
	} else {
		counts := make(map[string]int, len(a.sendQ.queues))
		for addr, list := range a.sendQ.queues {
			if len(list) > 0 {
				counts[addr] = len(list)
			}
		}
		if len(counts) == 0 {
			a.state.QueuedCounts = nil
		} else {
			a.state.QueuedCounts = counts
		}
	}
	if a.state.Modal != nil && a.state.Modal.Kind == state.ModalInbox {
		a.refreshInboxModal()
	}
}

func (a *App) buildInboxModalItems(filterTarget string) []state.QueuedInboxItem {
	if a.sendQ == nil || len(a.sendQ.queues) == 0 {
		return nil
	}
	var addrs []string
	if filterTarget != "" {
		if len(a.sendQ.queues[filterTarget]) > 0 {
			addrs = []string{filterTarget}
		}
	} else {
		addrs = make([]string, 0, len(a.sendQ.queues))
		for addr, list := range a.sendQ.queues {
			if len(list) > 0 {
				addrs = append(addrs, addr)
			}
		}
		sort.Strings(addrs)
	}
	var out []state.QueuedInboxItem
	for _, addr := range addrs {
		targetLabel := a.terminalDisplayLabel(addr)
		inFlightID := a.sendQ.inFlight[addr]
		for _, m := range a.sendQ.queues[addr] {
			out = append(out, state.QueuedInboxItem{
				ID:               m.ID,
				Target:           m.Target,
				TargetLabel:      targetLabel,
				Sender:           m.Sender,
				SenderLabel:      sendSenderLabel(a.state, m.Sender),
				Text:             m.Text,
				QueuedAt:         m.QueuedAt,
				Attempts:         m.Attempts,
				HoldReason:       m.HoldReason,
				NeedsManualAdmit: m.NeedsManualAdmit,
				SlashEscalated:   m.SlashEscalated,
				InFlight:         inFlightID != "" && inFlightID == m.ID,
			})
		}
	}
	return out
}

func (a *App) openInboxModal(filterTarget string, toggleIfSame bool) {
	filterTarget = strings.TrimSpace(filterTarget)
	if filterTarget != "" {
		if resolved, ok := a.state.ResolveTerminalAddress(filterTarget); ok {
			filterTarget = resolved
		}
	}
	if toggleIfSame && a.state.Modal != nil && a.state.Modal.Kind == state.ModalInbox &&
		a.state.Modal.Inbox != nil && a.state.Modal.Inbox.FilterTarget == filterTarget {
		a.state.Modal = nil
		return
	}
	items := a.buildInboxModalItems(filterTarget)
	if filterTarget != "" && len(items) == 0 && a.totalSendQueueCount() > 0 {
		filterTarget = ""
		items = a.buildInboxModalItems("")
	}
	a.state.Modal = &state.ModalState{
		Kind:  state.ModalInbox,
		Title: "Queued Messages",
		Inbox: &state.InboxModalState{
			FilterTarget: filterTarget,
			Items:        items,
		},
	}
}

func (a *App) refreshInboxModal() {
	if a.state == nil || a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		return
	}
	inbox := a.state.Modal.Inbox
	if inbox == nil {
		inbox = &state.InboxModalState{}
		a.state.Modal.Inbox = inbox
	}
	prevID := ""
	if inbox.Selected >= 0 && inbox.Selected < len(inbox.Items) {
		prevID = inbox.Items[inbox.Selected].ID
	}
	items := a.buildInboxModalItems(inbox.FilterTarget)
	inbox.Items = items
	if len(items) == 0 {
		inbox.Selected = 0
		inbox.ListScroll = 0
		inbox.PreviewScroll = 0
		return
	}
	if prevID != "" {
		for i, it := range items {
			if it.ID == prevID {
				inbox.Selected = i
				return
			}
		}
	}
	if inbox.Selected >= len(items) {
		inbox.Selected = len(items) - 1
	}
	if inbox.Selected < 0 {
		inbox.Selected = 0
	}
	inbox.PreviewScroll = 0
}

func (a *App) scrollInboxModal(m *state.ModalState, delta int) {
	if m == nil || m.Inbox == nil || len(m.Inbox.Items) == 0 || delta == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	inbox := m.Inbox
	next := inbox.Selected + step
	if next < 0 {
		next = 0
	}
	if next >= len(inbox.Items) {
		next = len(inbox.Items) - 1
	}
	if next != inbox.Selected {
		inbox.Selected = next
		inbox.PreviewScroll = 0
	}
}

func (a *App) handleInboxModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	if m == nil || m.Inbox == nil {
		a.state.Modal = nil
		return
	}
	inbox := m.Inbox
	n := len(inbox.Items)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if n > 0 {
			inbox.Selected = (inbox.Selected - 1 + n) % n
			inbox.PreviewScroll = 0
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if n > 0 {
			inbox.Selected = (inbox.Selected + 1) % n
			inbox.PreviewScroll = 0
		}
	case tcell.KeyPgUp:
		inbox.PreviewScroll -= 4
		if inbox.PreviewScroll < 0 {
			inbox.PreviewScroll = 0
		}
	case tcell.KeyPgDn:
		inbox.PreviewScroll += 4
	case tcell.KeyEnter:
		a.handleInboxModalAction(ctx, m, "inbox:deliver")
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'k':
			if n > 0 {
				inbox.Selected = (inbox.Selected - 1 + n) % n
				inbox.PreviewScroll = 0
			}
		case 'j':
			if n > 0 {
				inbox.Selected = (inbox.Selected + 1) % n
				inbox.PreviewScroll = 0
			}
		case 'd':
			a.handleInboxModalAction(ctx, m, "inbox:deliver")
		case 'D':
			a.handleInboxModalAction(ctx, m, "inbox:force_deliver")
		case 'a':
			a.handleInboxModalAction(ctx, m, "inbox:deliver_all")
		case 'A':
			a.handleInboxModalAction(ctx, m, "inbox:force_deliver_all")
		case 'c':
			a.handleInboxModalAction(ctx, m, "inbox:copy")
		case 'x':
			a.handleInboxModalAction(ctx, m, "inbox:discard")
		case 'f':
			a.handleInboxModalAction(ctx, m, "inbox:show_all")
		}
	}
}

// inboxTargetHasActiveSlashPrompt reports whether addr still has a live unsent slash command
// or picker overlay on its PaneVT (or an unsent "/" draft when detached without a live PaneVT).
func (a *App) inboxTargetHasActiveSlashPrompt(addr string) bool {
	if a.vtActiveSlashHold(addr) != "" {
		return true
	}
	if a.findLivePaneVT(addr) == nil && a.sendQ != nil {
		if hs := a.sendQ.human[addr]; hs != nil && hs.isSlashDraft() {
			return true
		}
	}
	return false
}

func (a *App) handleInboxModalAction(ctx context.Context, m *state.ModalState, action string) {
	if m == nil || m.Inbox == nil {
		a.state.Modal = nil
		return
	}
	inbox := m.Inbox
	switch action {
	case "inbox:close", "close":
		a.state.Modal = nil
		return
	case "inbox:show_all":
		if inbox.FilterTarget != "" {
			inbox.FilterTarget = ""
			a.refreshInboxModal()
		} else if inbox.Selected >= 0 && inbox.Selected < len(inbox.Items) {
			inbox.FilterTarget = inbox.Items[inbox.Selected].Target
			a.refreshInboxModal()
		}
		return
	}

	if len(inbox.Items) == 0 {
		return
	}
	if inbox.Selected < 0 || inbox.Selected >= len(inbox.Items) {
		inbox.Selected = 0
	}
	item := inbox.Items[inbox.Selected]
	_, _, fp := a.state.FocusedPane()
	isFocused := fp != nil && fp.TerminalAddr == item.Target

	switch action {
	case "inbox:deliver", "inbox:force_deliver":
		if action == "inbox:deliver" && a.inboxTargetHasActiveSlashPrompt(item.Target) {
			a.state.SetToast(
				fmt.Sprintf("Active slash command/picker open in %s — dismiss it first, or press D to force deliver",
					a.terminalDisplayLabel(item.Target)),
				true,
				4*time.Second,
			)
			return
		}
		out, _ := a.admitQueuedMessages(ctx, item.Target, item.ID, false)
		if !out.OK {
			a.state.SetToast(out.Error, true, 3*time.Second)
			return
		}
		if isFocused {
			a.state.Modal = nil
		} else {
			a.refreshInboxModal()
		}
	case "inbox:deliver_all", "inbox:force_deliver_all":
		if action == "inbox:deliver_all" && a.inboxTargetHasActiveSlashPrompt(item.Target) {
			a.state.SetToast(
				fmt.Sprintf("Active slash command/picker open in %s — dismiss it first, or press A to force deliver all",
					a.terminalDisplayLabel(item.Target)),
				true,
				4*time.Second,
			)
			return
		}
		out, _ := a.admitQueuedMessages(ctx, item.Target, "", true)
		if !out.OK {
			a.state.SetToast(out.Error, true, 3*time.Second)
			return
		}
		if isFocused {
			a.state.Modal = nil
		} else {
			a.refreshInboxModal()
		}
	case "inbox:copy":
		if err := a.copyReportText(item.Text); err != nil {
			a.reportRuntimeError("clipboard", "Clipboard copy failed: "+err.Error(), err, 4*time.Second)
			return
		}
		a.state.SetToast("Copied queued message to clipboard", false, 2*time.Second)
	case "inbox:discard":
		if _, err := a.discardQueuedMessage(item.Target, item.ID); err != nil {
			a.state.SetToast(err.Error(), true, 3*time.Second)
			return
		}
		a.state.SetToast("Discarded queued message "+item.ID, false, 2*time.Second)
		a.refreshInboxModal()
	}
}
