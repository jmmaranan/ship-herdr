package diag

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultMaxEntryBytes = 4 * 1024
	DefaultMaxFileBytes  = 256 * 1024
	DefaultMaxCrashBytes = 64 * 1024
	defaultRecentLimit   = 200

	errorsFileName    = "errors.jsonl"
	errorsRotatedName = "errors.jsonl.1"
	lastCrashFileName = "last-crash.md"
)

// BuildMeta captures non-sensitive build and platform metadata attached to
// diagnostic log entries and crash reports.
type BuildMeta struct {
	Version string
	Commit  string
	OS      string
	Arch    string
}

func (m BuildMeta) normalized() BuildMeta {
	if strings.TrimSpace(m.Version) == "" {
		m.Version = "dev"
	}
	if strings.TrimSpace(m.OS) == "" {
		m.OS = runtime.GOOS
	}
	if strings.TrimSpace(m.Arch) == "" {
		m.Arch = runtime.GOARCH
	}
	return m
}

// ErrorEntry is one pre-scrubbed structured record written to errors.jsonl.
// It intentionally excludes PTY output, keystrokes, workspace titles, and raw paths.
type ErrorEntry struct {
	Timestamp string `json:"ts"`
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`
	Component string `json:"component"`
	Message   string `json:"message"`
	Error     string `json:"error,omitempty"`
	Stack     string `json:"stack,omitempty"`
}

// CrashRecord represents an unacknowledged scrubbed crash report loaded from last-crash.md.
type CrashRecord struct {
	Timestamp time.Time
	Body      string
}

// StoreOptions configures a local diagnostics Store.
type StoreOptions struct {
	// Dir overrides the log directory (takes precedence over SHIP_LOG_DIR and XDG_STATE_HOME).
	Dir           string
	MaxFileBytes  int64
	MaxEntryBytes int
	MaxCrashBytes int64
}

// Store persists pre-scrubbed rolling error logs (errors.jsonl + errors.jsonl.1)
// and atomic crash summaries (last-crash.md) in a private 0700 directory.
type Store struct {
	mu            sync.Mutex
	dir           string
	maxFileBytes  int64
	maxEntryBytes int
	maxCrashBytes int64
}

// DefaultLogDir returns the default private diagnostics log directory:
// $SHIP_LOG_DIR, else $XDG_STATE_HOME/ship-herdr/logs, else ~/.local/state/ship-herdr/logs.
func DefaultLogDir() string {
	if v := strings.TrimSpace(os.Getenv("SHIP_LOG_DIR")); v != "" {
		return filepath.Clean(v)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "ship-herdr", "logs")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "ship-herdr", "logs")
}

// NewStore creates a diagnostics Store backed by opts.Dir (or DefaultLogDir()).
// Directory creation is performed lazily on write so read-only / healthy sessions
// incur zero unnecessary disk writes.
func NewStore(opts StoreOptions) *Store {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = DefaultLogDir()
	} else {
		dir = filepath.Clean(dir)
	}
	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = DefaultMaxFileBytes
	}
	maxEntry := opts.MaxEntryBytes
	if maxEntry <= 0 {
		maxEntry = DefaultMaxEntryBytes
	}
	maxCrash := opts.MaxCrashBytes
	if maxCrash <= 0 {
		maxCrash = DefaultMaxCrashBytes
	}
	return &Store{
		dir:           dir,
		maxFileBytes:  maxFile,
		maxEntryBytes: maxEntry,
		maxCrashBytes: maxCrash,
	}
}

// Dir returns the resolved diagnostics log directory path (empty if unavailable).
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// CrashPath returns the path to last-crash.md inside the store directory (empty if unavailable).
func (s *Store) CrashPath() string {
	if s == nil || s.dir == "" {
		return ""
	}
	return filepath.Join(s.dir, lastCrashFileName)
}

func (s *Store) ensureDirLocked() (*os.Root, error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("diagnostics store directory unavailable")
	}
	if fi, err := os.Lstat(s.dir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("diagnostics log directory must not be a symlink")
		}
		if !fi.IsDir() {
			return nil, errors.New("diagnostics log path is not a directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(s.dir, 0o700); mkErr != nil {
			return nil, mkErr
		}
	} else {
		return nil, err
	}
	return os.OpenRoot(s.dir)
}

func (s *Store) openRootIfExistsLocked() (*os.Root, error) {
	if s == nil || s.dir == "" {
		return nil, os.ErrNotExist
	}
	fi, err := os.Lstat(s.dir)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, errors.New("diagnostics log directory invalid")
	}
	return os.OpenRoot(s.dir)
}

// LogError scrubs and appends one structured error entry to errors.jsonl, rotating
// atomically to errors.jsonl.1 when the active file would exceed MaxFileBytes.
// Errors writing to disk are returned but never panic.
func (s *Store) LogError(meta BuildMeta, component, message string, err error, stack []byte) error {
	if s == nil || s.dir == "" {
		return nil
	}
	entry := buildScrubbedEntry(meta, component, message, err, stack)
	line, mErr := marshalBoundedEntry(entry, s.maxEntryBytes)
	if mErr != nil {
		return mErr
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLineLocked(line)
}

func buildScrubbedEntry(meta BuildMeta, component, message string, err error, stack []byte) ErrorEntry {
	meta = meta.normalized()
	errText := ""
	if err != nil {
		errText = Scrub(err.Error())
	}
	stackText := ""
	if len(stack) > 0 {
		stackText = Scrub(string(stack))
	}
	comp := strings.TrimSpace(Scrub(component))
	if comp == "" {
		comp = "app"
	}
	return ErrorEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Version:   Scrub(meta.Version),
		Commit:    Scrub(meta.Commit),
		OS:        Scrub(meta.OS),
		Arch:      Scrub(meta.Arch),
		Component: comp,
		Message:   Scrub(message),
		Error:     errText,
		Stack:     stackText,
	}
}

func marshalBoundedEntry(entry ErrorEntry, maxBytes int) ([]byte, error) {
	if maxBytes < 256 {
		maxBytes = 256
	}
	encode := func(e ErrorEntry) ([]byte, error) {
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		return append(b, '\n'), nil
	}
	line, err := encode(entry)
	if err != nil || len(line) <= maxBytes {
		return line, err
	}

	const truncSuffix = "...[truncated]"
	// Shrink Stack first, then Error, then Message until serialized JSONL fits maxBytes.
	for _, shrink := range []struct {
		field *string
		floor int
	}{
		{&entry.Stack, 0},
		{&entry.Error, 64},
		{&entry.Message, 64},
	} {
		for len(line) > maxBytes && len(*shrink.field) > shrink.floor {
			overflow := len(line) - maxBytes
			cur := *shrink.field
			// Subtract extra margin because JSON escaping can expand characters.
			target := len(cur) - overflow - len(truncSuffix) - 32
			if target < shrink.floor {
				target = shrink.floor
			}
			if target == 0 {
				*shrink.field = ""
			} else {
				*shrink.field = truncateUTF8(cur, target) + truncSuffix
			}
			line, err = encode(entry)
			if err != nil {
				return nil, err
			}
		}
		if len(line) <= maxBytes {
			return line, nil
		}
	}

	// Final hard fallback if metadata alone pushed over a tiny maxBytes.
	minimal := ErrorEntry{
		Timestamp: entry.Timestamp,
		Component: truncateUTF8(entry.Component, 32),
		Message:   truncateUTF8(entry.Message, 64),
	}
	return encode(minimal)
}

func (s *Store) appendLineLocked(line []byte) error {
	root, err := s.ensureDirLocked()
	if err != nil {
		return err
	}
	defer root.Close()

	// Refuse symlinks or non-regular files at errors.jsonl / errors.jsonl.1.
	if fi, statErr := root.Lstat(errorsFileName); statErr == nil {
		if !fi.Mode().IsRegular() {
			return errors.New("errors.jsonl is not a regular file")
		}
		if fi.Size()+int64(len(line)) > s.maxFileBytes {
			if rotFi, rErr := root.Lstat(errorsRotatedName); rErr == nil && !rotFi.Mode().IsRegular() {
				return errors.New("errors.jsonl.1 is not a regular file")
			}
			if renErr := root.Rename(errorsFileName, errorsRotatedName); renErr != nil {
				return renErr
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}

	f, err := root.OpenFile(errorsFileName, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if fi, statErr := f.Stat(); statErr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if statErr != nil {
			return statErr
		}
		return errors.New("errors.jsonl is not a regular file")
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// RecentErrors loads up to limit of the most recent scrubbed error entries
// (oldest-to-newest) across errors.jsonl.1 and errors.jsonl using os.OpenRoot
// and bounded io.LimitReader reads.
func (s *Store) RecentErrors(limit int) ([]ErrorEntry, error) {
	if s == nil || s.dir == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultRecentLimit
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.openRootIfExistsLocked()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()

	maxRead := s.maxFileBytes + int64(s.maxEntryBytes)
	var entries []ErrorEntry
	for _, name := range []string{errorsRotatedName, errorsFileName} {
		data, rErr := readConfinedRegularFile(root, name, maxRead)
		if rErr != nil {
			if errors.Is(rErr, os.ErrNotExist) {
				continue
			}
			return nil, rErr
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		bufCap := max(s.maxEntryBytes*2, 64*1024)
		sc.Buffer(make([]byte, 0, min(bufCap, 16*1024)), bufCap)
		for sc.Scan() {
			raw := bytes.TrimSpace(sc.Bytes())
			if len(raw) == 0 {
				continue
			}
			var e ErrorEntry
			if json.Unmarshal(raw, &e) == nil {
				entries = append(entries, e)
			}
		}
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return entries, nil
}

// WriteCrash atomically writes a scrubbed Markdown crash summary to last-crash.md
// (0600 permissions) and appends a matching summary entry to errors.jsonl.
func (s *Store) WriteCrash(meta BuildMeta, panicVal any, stack []byte) error {
	if s == nil || s.dir == "" {
		return nil
	}
	meta = meta.normalized()
	now := time.Now().UTC()
	panicText := ScrubForMarkdown(fmt.Sprint(panicVal))
	stackText := ScrubForMarkdown(string(stack))
	body := formatCrashMarkdown(meta, now, panicText, stackText, int(s.maxCrashBytes))

	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.ensureDirLocked()
	if err != nil {
		return err
	}
	defer root.Close()

	if fi, statErr := root.Lstat(lastCrashFileName); statErr == nil && !fi.Mode().IsRegular() {
		return errors.New("last-crash.md is not a regular file")
	}

	writeErr := atomicWritePrivateFile(s.dir, root, lastCrashFileName, []byte(body))

	// Always record a matching summary entry in errors.jsonl as well.
	entry := buildScrubbedEntry(meta, "crash", "unhandled panic", fmt.Errorf("panic: %s", fmt.Sprint(panicVal)), stack)
	if line, mErr := marshalBoundedEntry(entry, s.maxEntryBytes); mErr == nil {
		_ = s.appendLineLocked(line)
	}
	return writeErr
}

func formatCrashMarkdown(meta BuildMeta, ts time.Time, panicText, stackText string, maxBytes int) string {
	if maxBytes < 512 {
		maxBytes = 512
	}
	ver := ScrubForMarkdown(meta.Version)
	if c := strings.TrimSpace(ScrubForMarkdown(meta.Commit)); c != "" {
		ver += " (" + c + ")"
	}
	header := fmt.Sprintf("# ship-herdr Crash Report\n\n- **Time (UTC):** %s\n- **Version:** %s\n- **Platform:** %s/%s\n- **Panic:** `%s`\n\n## Stack Trace\n\n```text\n",
		ts.Format(time.RFC3339),
		ver,
		ScrubForMarkdown(meta.OS),
		ScrubForMarkdown(meta.Arch),
		strings.ReplaceAll(strings.ReplaceAll(panicText, "\n", " "), "`", "'"),
	)
	const footer = "\n```\n"
	const truncMarker = "\n...[truncated]"

	stackText = strings.TrimRight(stackText, "\n")
	if len(header)+len(stackText)+len(footer) <= maxBytes {
		return header + stackText + footer
	}
	avail := maxBytes - len(header) - len(footer) - len(truncMarker)
	if avail < 0 {
		// Panic message itself was huge: trim panic header and fall back safely.
		shortPanic := truncateUTF8(strings.ReplaceAll(strings.ReplaceAll(panicText, "\n", " "), "`", "'"), 200)
		header = fmt.Sprintf("# ship-herdr Crash Report\n\n- **Time (UTC):** %s\n- **Version:** %s\n- **Platform:** %s/%s\n- **Panic:** `%s`\n\n## Stack Trace\n\n```text\n",
			ts.Format(time.RFC3339),
			ver,
			ScrubForMarkdown(meta.OS),
			ScrubForMarkdown(meta.Arch),
			shortPanic,
		)
		avail = maxBytes - len(header) - len(footer) - len(truncMarker)
		if avail < 0 {
			avail = 0
		}
	}
	return header + truncateUTF8(stackText, avail) + truncMarker + footer
}

// LoadPendingCrash reads last-crash.md (bounded to MaxCrashBytes) via os.OpenRoot.
// Returns (nil, nil) when no pending crash file exists.
func (s *Store) LoadPendingCrash() (*CrashRecord, error) {
	if s == nil || s.dir == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.openRootIfExistsLocked()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()

	fi, err := root.Lstat(lastCrashFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("last-crash.md is not a regular file")
	}

	data, err := readConfinedRegularFile(root, lastCrashFileName, s.maxCrashBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &CrashRecord{
		Timestamp: fi.ModTime().UTC(),
		Body:      string(data),
	}, nil
}

// ClearPendingCrash removes last-crash.md via os.OpenRoot. Missing files are not an error.
func (s *Store) ClearPendingCrash() error {
	if s == nil || s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	root, err := s.openRootIfExistsLocked()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer root.Close()

	if err := root.Remove(lastCrashFileName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func readConfinedRegularFile(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fdInfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fdInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func atomicWritePrivateFile(dir string, root *os.Root, destName string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+destName+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmpName := filepath.Base(tmpPath)
	cleanup := func() {
		_ = tmp.Close()
		_ = root.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := root.Rename(tmpName, destName); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	return nil
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Back off from maxBytes to a valid UTF-8 rune boundary.
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}
