// Command gen-notices deterministically generates or drift-checks THIRD_PARTY_NOTICES
// from the Go standard library (GOROOT) and all third-party Go modules bundled into
// ./cmd/ship across Linux, macOS, and Windows release targets.
//
// Usage:
//
//	go run ./tools/gen-notices           # regenerate THIRD_PARTY_NOTICES
//	go run ./tools/gen-notices -check    # verify THIRD_PARTY_NOTICES has no drift
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	defaultOutPath     = "THIRD_PARTY_NOTICES"
	maxNoticeFileBytes = 2 * 1024 * 1024 // 2 MiB per notice/license file
	maxCheckFileBytes  = 16 * 1024 * 1024
	sectionBanner      = "================================================================================"
	headerPreamble     = `THIRD-PARTY SOFTWARE NOTICES AND INFORMATION

ship-herdr is licensed under the MIT License (see LICENSE).
Compiled release binaries of ship-herdr statically incorporate the Go standard
library and the third-party Go modules listed below. Their respective copyright
notices, license texts, and NOTICE files are reproduced verbatim below.`
)

type targetPlatform struct {
	goos   string
	goarch string
}

// targetPlatforms covers every OS/arch built by release, CI, and cross-compile checks.
var targetPlatforms = []targetPlatform{
	{goos: "linux", goarch: "amd64"},
	{goos: "linux", goarch: "arm64"},
	{goos: "darwin", goarch: "amd64"},
	{goos: "darwin", goarch: "arm64"},
	{goos: "windows", goarch: "amd64"},
	{goos: "windows", goarch: "arm64"},
}

type moduleInfo struct {
	Path    string
	Version string
	Dir     string
}

type noticeFile struct {
	Name    string
	Content string
}

type noticeSection struct {
	Title string
	Files []noticeFile
}

type goListPkg struct {
	Standard bool         `json:"Standard"`
	Module   *goListMod   `json:"Module"`
	Error    *goListError `json:"Error"`
}

type goListError struct {
	Err string `json:"Err"`
}

type goListMod struct {
	Path    string     `json:"Path"`
	Version string     `json:"Version"`
	Dir     string     `json:"Dir"`
	Main    bool       `json:"Main"`
	Replace *goListMod `json:"Replace"`
}

func main() {
	check := flag.Bool("check", false, "verify output file matches generated notices without modifying it")
	outPath := flag.String("out", defaultOutPath, "path to THIRD_PARTY_NOTICES file")
	flag.Parse()

	if err := run(*outPath, *check, "."); err != nil {
		fmt.Fprintf(os.Stderr, "gen-notices: %v\n", err)
		os.Exit(1)
	}
}

func run(outPath string, check bool, workDir string) error {
	generated, err := generateAllNotices(workDir)
	if err != nil {
		return err
	}
	if check {
		return checkNoticesFile(outPath, generated)
	}
	return writeFileAtomic(outPath, generated)
}

func generateAllNotices(workDir string) ([]byte, error) {
	goroot, err := goEnvGOROOT(workDir)
	if err != nil {
		return nil, err
	}
	stdFiles, err := discoverNoticeFiles(goroot)
	if err != nil {
		return nil, fmt.Errorf("Go standard library (%s): %w (distro Go packages often strip GOROOT/LICENSE; regenerate with an official toolchain, e.g. GOTOOLCHAIN=go1.27.5 go run ./tools/gen-notices)", goroot, err)
	}

	mods, err := collectModules(workDir, targetPlatforms)
	if err != nil {
		return nil, err
	}

	sections := make([]noticeSection, 0, 1+len(mods))
	sections = append(sections, noticeSection{
		Title: "Go Standard Library (https://go.dev)",
		Files: stdFiles,
	})
	for _, m := range mods {
		files, err := discoverNoticeFiles(m.Dir)
		if err != nil {
			return nil, fmt.Errorf("module %s (%s) in %s: %w", m.Path, m.Version, m.Dir, err)
		}
		sections = append(sections, noticeSection{
			Title: fmt.Sprintf("%s (%s)", m.Path, m.Version),
			Files: files,
		})
	}
	return renderNotices(sections), nil
}

func goEnvGOROOT(workDir string) (string, error) {
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Dir = workDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env GOROOT: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	goroot := strings.TrimSpace(string(out))
	if goroot == "" {
		return "", errors.New("go env GOROOT returned empty path")
	}
	return goroot, nil
}

func collectModules(workDir string, targets []targetPlatform) ([]moduleInfo, error) {
	byPath := make(map[string]moduleInfo)
	baseEnv := filterEnv(os.Environ(), "GOOS", "GOARCH", "CGO_ENABLED")

	for _, t := range targets {
		cmd := exec.Command("go", "list", "-deps", "-json", "./cmd/ship")
		cmd.Dir = workDir
		cmd.Env = append(slices.Clone(baseEnv),
			"CGO_ENABLED=0",
			"GOOS="+t.goos,
			"GOARCH="+t.goarch,
		)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list (%s/%s): %w: %s", t.goos, t.goarch, err, strings.TrimSpace(stderr.String()))
		}
		if err := parseGoListModules(bytes.NewReader(out), byPath); err != nil {
			return nil, fmt.Errorf("parse go list (%s/%s): %w", t.goos, t.goarch, err)
		}
	}

	mods := make([]moduleInfo, 0, len(byPath))
	for _, m := range byPath {
		mods = append(mods, m)
	}
	slices.SortFunc(mods, func(a, b moduleInfo) int {
		return strings.Compare(a.Path, b.Path)
	})
	return mods, nil
}

func parseGoListModules(r io.Reader, out map[string]moduleInfo) error {
	dec := json.NewDecoder(r)
	for {
		var pkg goListPkg
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if pkg.Error != nil && pkg.Error.Err != "" {
			return errors.New(pkg.Error.Err)
		}
		if pkg.Standard || pkg.Module == nil || pkg.Module.Main {
			continue
		}
		m := pkg.Module
		path := m.Path
		version := m.Version
		dir := m.Dir
		if m.Replace != nil {
			if m.Replace.Dir != "" {
				dir = m.Replace.Dir
			}
			if m.Replace.Version != "" {
				version = m.Replace.Version
			}
		}
		if dir == "" {
			return fmt.Errorf("module %s (%s) has empty Dir (run 'go mod download')", path, version)
		}
		if version == "" {
			version = "local"
		}
		info := moduleInfo{Path: path, Version: version, Dir: dir}
		if prev, exists := out[path]; exists {
			if prev.Version != info.Version || prev.Dir != info.Dir {
				return fmt.Errorf("inconsistent module %s across targets: %+v vs %+v", path, prev, info)
			}
			continue
		}
		out[path] = info
	}
	return nil
}

func filterEnv(env []string, dropKeys ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if slices.Contains(dropKeys, key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func isDocNoticeExt(ext string) bool {
	switch ext {
	case ".TXT", ".MD", ".RST", ".ADOC", ".HTML":
		return true
	}
	return false
}

func isLicenseQualifierExt(ext string) bool {
	switch ext {
	case ".MIT", ".APACHE", ".APACHE2", ".BSD", ".ISC", ".GPL", ".LGPL", ".MPL", ".MPL2",
		".CC0", ".0BSD", ".UNLICENSE", ".LESSER", ".LIB":
		return true
	}
	if len(ext) <= 1 || ext[0] != '.' {
		return false
	}
	v := ext[1:]
	if isAllDigits(v) {
		return true
	}
	return len(v) > 1 && v[0] == 'V' && isAllDigits(v[1:])
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// isVersionedQualifier reports whether s (uppercase qualifier after stripping the
// notice stem/separator and any trailing doc ext) ends in a dotted numeric version
// such as "2.0", "2.0.1", "V2.0", "APACHE-2.0", "GPL-V3.0", or "CC-BY-4.0".
// It splits on '.', requires all segments after the first dot to be digits (rejecting
// code extensions like "2.0.GO"), peels the major-version digits off parts[0], and
// checks that any remaining prefix is empty, "V", or "<[A-Z0-9_-]+>[-_][V]".
func isVersionedQualifier(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts[1:] {
		if !isAllDigits(p) {
			return false
		}
	}
	head := parts[0]
	if head == "" || head[len(head)-1] < '0' || head[len(head)-1] > '9' {
		return false
	}
	i := len(head) - 1
	for i >= 0 && head[i] >= '0' && head[i] <= '9' {
		i--
	}
	prefix := head[:i+1]
	if prefix == "" || prefix == "V" {
		return true
	}
	if prefix[len(prefix)-1] == 'V' && len(prefix) >= 2 && (prefix[len(prefix)-2] == '-' || prefix[len(prefix)-2] == '_') {
		prefix = prefix[:len(prefix)-1]
	}
	if len(prefix) < 2 {
		return false
	}
	if prefix[len(prefix)-1] != '-' && prefix[len(prefix)-1] != '_' {
		return false
	}
	if prefix[0] == '-' || prefix[0] == '_' {
		return false
	}
	for j := 0; j < len(prefix)-1; j++ {
		c := prefix[j]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func matchNoticeStem(upper string) (rest string, prio int, ok bool) {
	stems := []struct {
		name string
		prio int
	}{
		{"NOTICES", 0},
		{"NOTICE", 0},
		{"UNLICENSE", 1},
		{"LICENSE", 1},
		{"LICENCE", 1},
		{"COPYING", 2},
		{"PATENTS", 3},
	}
	for _, st := range stems {
		if upper == st.name {
			return "", st.prio, true
		}
		if strings.HasPrefix(upper, st.name) {
			sep := upper[len(st.name)]
			if sep == '.' || sep == '-' || sep == '_' {
				return upper[len(st.name):], st.prio, true
			}
		}
	}
	return "", 0, false
}

func noticePriority(name string) (int, bool) {
	upper := strings.ToUpper(name)
	rest, prio, ok := matchNoticeStem(upper)
	if !ok {
		return 0, false
	}
	if rest == "" {
		return prio, true
	}

	// Strip one optional trailing documentation extension (e.g. .TXT, .MD).
	rem := rest
	if ext := filepath.Ext(rem); isDocNoticeExt(ext) {
		rem = strings.TrimSuffix(rem, ext)
	}
	if rem == "" {
		return prio, true
	}
	if len(rem) < 2 {
		return 0, false
	}

	switch rem[0] {
	case '-', '_':
		if !strings.ContainsRune(rem, '.') {
			return prio, true
		}
		if isVersionedQualifier(rem[1:]) {
			return prio, true
		}
		return 0, false
	case '.':
		if !strings.ContainsRune(rem[1:], '.') {
			if isLicenseQualifierExt(rem) {
				return prio, true
			}
			return 0, false
		}
		if isVersionedQualifier(rem[1:]) {
			return prio, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func discoverNoticeFiles(dir string) ([]noticeFile, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open root: %w", err)
	}
	defer func() { _ = root.Close() }()

	d, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open dir: %w", err)
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return nil, fmt.Errorf("read dir: %w", err)
	}

	type candidate struct {
		name     string
		priority int
	}
	var cands []candidate
	for _, e := range entries {
		name := e.Name()
		prio, ok := noticePriority(name)
		if !ok {
			continue
		}
		cands = append(cands, candidate{name: name, priority: prio})
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		if a.priority != b.priority {
			return a.priority - b.priority
		}
		return strings.Compare(a.name, b.name)
	})

	var files []noticeFile
	for _, c := range cands {
		f, err := root.Open(c.name)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", c.name, err)
		}
		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("stat %s: %w", c.name, statErr)
		}
		if !info.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, maxNoticeFileBytes+1))
		_ = f.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", c.name, readErr)
		}
		if len(raw) > maxNoticeFileBytes {
			return nil, fmt.Errorf("%s exceeds %d-byte limit", c.name, maxNoticeFileBytes)
		}
		normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
		normalized = strings.TrimRight(normalized, "\n")
		files = append(files, noticeFile{
			Name:    c.name,
			Content: normalized,
		})
	}
	if len(files) == 0 {
		return nil, errors.New("no LICENSE, NOTICE, COPYING, or PATENTS files found")
	}
	return files, nil
}

func renderNotices(sections []noticeSection) []byte {
	var buf bytes.Buffer
	buf.WriteString(headerPreamble)
	buf.WriteString("\n\n")
	for si, sec := range sections {
		if si > 0 {
			buf.WriteString("\n\n")
		}
		buf.WriteString(sectionBanner)
		buf.WriteByte('\n')
		buf.WriteString(sec.Title)
		buf.WriteByte('\n')
		buf.WriteString(sectionBanner)
		buf.WriteString("\n\n")
		for fi, f := range sec.Files {
			if fi > 0 {
				buf.WriteString("\n\n")
			}
			buf.WriteString("--- ")
			buf.WriteString(f.Name)
			buf.WriteString(" ---\n")
			buf.WriteString(f.Content)
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes()
}

func checkNoticesFile(outPath string, generated []byte) error {
	existing, err := readConfinedFile(outPath, maxCheckFileBytes)
	if err != nil {
		return fmt.Errorf("read %s: %w (run: go run ./tools/gen-notices)", outPath, err)
	}
	if bytes.Equal(existing, generated) {
		return nil
	}
	lineNo, gotLine, wantLine := firstDiffLine(existing, generated)
	return fmt.Errorf("%s is out of date (first diff at line %d: got %q, want %q; run: go run ./tools/gen-notices)",
		outPath, lineNo, gotLine, wantLine)
}

func readConfinedFile(path string, maxBytes int64) ([]byte, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(base)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", maxBytes)
	}
	return raw, nil
}

func firstDiffLine(a, b []byte) (lineNo int, aLine, bLine string) {
	al := strings.Split(string(a), "\n")
	bl := strings.Split(string(b), "\n")
	n := max(len(al), len(bl))
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(al) {
			sa = al[i]
		}
		if i < len(bl) {
			sb = bl[i]
		}
		if sa != sb {
			return i + 1, sa, sb
		}
	}
	return 1, "", ""
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".gen-notices-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	// #nosec G302 -- THIRD_PARTY_NOTICES is a public repository license file (0644)
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
