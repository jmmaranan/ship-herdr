package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

const (
	// DefaultMaxListEntries is the default entry limit for ListFiles.
	DefaultMaxListEntries = 5000
	// DefaultPreviewMaxBytes is the default byte limit for ReadFilePreview.
	DefaultPreviewMaxBytes = 128 * 1024
	// DefaultPreviewMaxLines is the default line limit for ReadFilePreview.
	DefaultPreviewMaxLines = 2000

	maxImagePreviewDim = 65536
)

// ListOptions controls file discovery in ListFiles.
type ListOptions struct {
	MaxEntries    int
	IncludeHidden bool
}

// ListFiles lists relative slash-separated file paths under rootDir.
// Inside a git repository it respects .gitignore via `git ls-files --cached --others --exclude-standard -z`.
// Outside a git repository it falls back to a local os.ReadDir walk or remote POSIX `find`,
// skipping .git and node_modules. When machine != "", every operation runs via exec.Exec.
func ListFiles(ctx context.Context, exec Executor, machine, rootDir string, opts ListOptions) ([]string, bool, error) {
	if rootDir == "" {
		return nil, false, errors.New("rootDir must not be empty")
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return nil, false, err
	}

	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxListEntries
	}

	// 1. Prefer git ls-files so .gitignore rules are honored accurately.
	gitRes, gitErr := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--no-optional-locks", "ls-files", "--cached", "--others", "--exclude-standard", "-z"},
		On:   machine,
		Cwd:  rootDir,
	})
	if gitErr == nil && gitRes.Code != nil && *gitRes.Code == 0 {
		raw, derr := decodeExecOutput(gitRes.Stdout)
		if derr != nil {
			return nil, false, derr
		}
		paths, truncated := collectNULPaths(raw, maxEntries, opts.IncludeHidden)
		return paths, truncated || gitRes.Truncated, nil
	}

	// 2. Fallback when not in a git repo (or git is unavailable).
	if machine == "" {
		return walkLocalFiles(ctx, rootDir, maxEntries, opts.IncludeHidden)
	}
	return listRemoteFindFiles(ctx, ex, machine, rootDir, maxEntries, opts.IncludeHidden)
}

func collectNULPaths(raw []byte, maxEntries int, includeHidden bool) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	parts := bytes.Split(raw, []byte{0})
	seen := make(map[string]struct{}, min(len(parts), maxEntries))
	paths := make([]string, 0, min(len(parts), maxEntries))
	truncated := false

	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		clean, err := validateRelPath(string(part))
		if err != nil {
			continue
		}
		if hasSkippedDir(clean) {
			continue
		}
		if !includeHidden && isHiddenRelPath(clean) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		if len(paths) >= maxEntries {
			truncated = true
			break
		}
		seen[clean] = struct{}{}
		paths = append(paths, clean)
	}
	return paths, truncated
}

func walkLocalFiles(ctx context.Context, rootDir string, maxEntries int, includeHidden bool) ([]string, bool, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("%q is not a directory", rootDir)
	}

	var paths []string
	truncated := false
	errStop := errors.New("stop walk")

	var walk func(absDir, relPrefix string) error
	walk = func(absDir, relPrefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			// Permission errors on nested directories shouldn't abort the entire walk;
			// propagate only for the root directory itself.
			if relPrefix == "" {
				return err
			}
			return nil
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".git" || name == "node_modules" {
				continue
			}
			if !includeHidden && strings.HasPrefix(name, ".") {
				continue
			}
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			if entry.IsDir() {
				if err := walk(filepath.Join(absDir, name), rel); err != nil {
					return err
				}
				continue
			}
			if len(paths) >= maxEntries {
				truncated = true
				return errStop
			}
			paths = append(paths, rel)
		}
		return nil
	}

	if err := walk(rootDir, ""); err != nil && !errors.Is(err, errStop) {
		return nil, false, err
	}
	return paths, truncated, nil
}

func listRemoteFindFiles(ctx context.Context, ex Executor, machine, rootDir string, maxEntries int, includeHidden bool) ([]string, bool, error) {
	var argv []string
	if includeHidden {
		argv = []string{
			"find", ".",
			"(", "-name", ".git", "-o", "-name", "node_modules", ")", "-prune",
			"-o", "-type", "f", "-print",
		}
	} else {
		argv = []string{
			"find", ".",
			"(", "-name", ".git", "-o", "-name", "node_modules", "-o", "(", "-name", ".*", "!", "-name", ".", ")", ")", "-prune",
			"-o", "-type", "f", "-print",
		}
	}

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  rootDir,
	})
	if err != nil {
		return nil, false, err
	}
	raw, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return nil, false, err
	}

	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	seen := make(map[string]struct{}, min(len(lines), maxEntries))
	paths := make([]string, 0, min(len(lines), maxEntries))
	truncated := res.Truncated

	for _, line := range lines {
		if line == "" {
			continue
		}
		line = strings.TrimPrefix(line, "./")
		clean, verr := validateRelPath(line)
		if verr != nil {
			continue
		}
		if hasSkippedDir(clean) || (!includeHidden && isHiddenRelPath(clean)) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		if len(paths) >= maxEntries {
			truncated = true
			break
		}
		seen[clean] = struct{}{}
		paths = append(paths, clean)
	}

	if len(paths) == 0 && res.Code != nil && *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		return nil, false, fmt.Errorf("remote find failed (exit %d): %s", *res.Code, strings.TrimSpace(string(stderrBytes)))
	}
	return paths, truncated, nil
}

func hasSkippedDir(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".git" || seg == "node_modules" {
			return true
		}
	}
	return false
}

func isHiddenRelPath(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// BuildTree builds a deterministically sorted directory/file tree from relative paths
// and propagates dirty git statuses up to ancestor directories.
func BuildTree(paths []string, gitStatus map[string]string) *FileNode {
	root := &FileNode{IsDir: true}

	normStatus := make(map[string]string, len(gitStatus))
	for k, v := range gitStatus {
		if v == "" {
			continue
		}
		cleanKey, err := validateRelPath(strings.TrimSuffix(k, "/"))
		if err != nil {
			continue
		}
		normStatus[cleanKey] = pickHigherPriorityStatus(normStatus[cleanKey], v)
	}

	childMaps := make(map[*FileNode]map[string]*FileNode)
	getChildMap := func(n *FileNode) map[string]*FileNode {
		m := childMaps[n]
		if m == nil {
			m = make(map[string]*FileNode)
			childMaps[n] = m
		}
		return m
	}

	for _, rawPath := range paths {
		clean, err := validateRelPath(rawPath)
		if err != nil {
			continue
		}
		parts := strings.Split(clean, "/")
		curr := root
		prefix := ""
		for i, seg := range parts {
			if prefix == "" {
				prefix = seg
			} else {
				prefix += "/" + seg
			}
			isLast := i == len(parts)-1
			children := getChildMap(curr)
			if existing, ok := children[seg]; ok {
				if !isLast {
					existing.IsDir = true
				} else if st := normStatus[clean]; st != "" {
					existing.GitStatus = pickHigherPriorityStatus(existing.GitStatus, st)
				}
				curr = existing
				continue
			}

			node := &FileNode{
				Name:    seg,
				RelPath: prefix,
				IsDir:   !isLast,
			}
			if isLast {
				node.GitStatus = normStatus[clean]
			} else {
				node.GitStatus = normStatus[prefix]
			}
			children[seg] = node
			curr.Children = append(curr.Children, node)
			curr = node
		}
	}

	sortAndPropagate(root)
	return root
}

func sortAndPropagate(node *FileNode) string {
	if node == nil {
		return ""
	}
	if !node.IsDir {
		return node.GitStatus
	}

	sort.Slice(node.Children, func(i, j int) bool {
		a, b := node.Children[i], node.Children[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		return a.Name < b.Name
	})

	status := node.GitStatus
	for _, ch := range node.Children {
		chStatus := sortAndPropagate(ch)
		status = pickHigherPriorityStatus(status, chStatus)
	}
	node.GitStatus = status
	return status
}

func statusPriority(st string) int {
	switch st {
	case "U":
		return 60
	case "M":
		return 50
	case "D":
		return 40
	case "R":
		return 30
	case "A":
		return 20
	case "?":
		return 10
	case "":
		return 0
	default:
		return 5
	}
}

func pickHigherPriorityStatus(a, b string) string {
	if statusPriority(b) > statusPriority(a) {
		return b
	}
	return a
}

// FlattenTree converts a FileNode tree into a flat slice of TreeEntry rows.
// When filter == "", directory expansion follows the expanded map.
// When filter != "", case-insensitive multi-token substring/fuzzy matching is applied
// over RelPath and ancestor directories of matching entries are auto-expanded.
func FlattenTree(root *FileNode, expanded map[string]bool, filter string) []TreeEntry {
	if root == nil {
		return nil
	}
	trimmed := strings.TrimSpace(filter)
	if trimmed == "" {
		var out []TreeEntry
		var walk func(children []*FileNode, depth int)
		walk = func(children []*FileNode, depth int) {
			for _, n := range children {
				isExp := n.IsDir && expanded != nil && expanded[n.RelPath]
				out = append(out, TreeEntry{
					Name:      n.Name,
					RelPath:   n.RelPath,
					Depth:     depth,
					IsDir:     n.IsDir,
					Expanded:  isExp,
					GitStatus: n.GitStatus,
				})
				if isExp {
					walk(n.Children, depth+1)
				}
			}
		}
		walk(root.Children, 0)
		return out
	}

	tokens := strings.Fields(strings.ToLower(trimmed))
	var out []TreeEntry
	var walkFiltered func(children []*FileNode, depth int) bool
	walkFiltered = func(children []*FileNode, depth int) bool {
		anyMatched := false
		for _, n := range children {
			if !n.IsDir {
				if matchesFilterTokens(n.RelPath, tokens) {
					out = append(out, TreeEntry{
						Name:      n.Name,
						RelPath:   n.RelPath,
						Depth:     depth,
						IsDir:     false,
						Expanded:  false,
						GitStatus: n.GitStatus,
					})
					anyMatched = true
				}
				continue
			}

			// Reserve a slot for the directory; pop it back if neither it nor any child matches.
			idx := len(out)
			out = append(out, TreeEntry{
				Name:      n.Name,
				RelPath:   n.RelPath,
				Depth:     depth,
				IsDir:     true,
				Expanded:  false,
				GitStatus: n.GitStatus,
			})
			childMatched := walkFiltered(n.Children, depth+1)
			selfMatched := matchesFilterTokens(n.RelPath, tokens)
			if childMatched {
				out[idx].Expanded = true
				anyMatched = true
			} else if selfMatched {
				anyMatched = true
			} else {
				out = out[:idx]
			}
		}
		return anyMatched
	}
	walkFiltered(root.Children, 0)
	return out
}

func matchesFilterTokens(relPath string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	lower := strings.ToLower(relPath)
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			continue
		}
		if !isFuzzySubsequence(lower, tok) {
			return false
		}
	}
	return true
}

func isFuzzySubsequence(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	hRunes := []rune(haystack)
	hi := 0
	for _, nr := range needle {
		found := false
		for hi < len(hRunes) {
			if hRunes[hi] == nr {
				hi++
				found = true
				break
			}
			hi++
		}
		if !found {
			return false
		}
	}
	return true
}

// ReadFilePreview reads a bounded preview of relPath under rootDir, rejecting absolute
// paths and any ".." path traversal. Detects binary files (NUL byte or invalid UTF-8)
// and normalizes CRLF line endings cleanly.
func ReadFilePreview(ctx context.Context, exec Executor, machine, rootDir, relPath string, maxBytes int, maxLines int) (FilePreview, error) {
	if rootDir == "" {
		return FilePreview{}, errors.New("rootDir must not be empty")
	}
	cleanRel, err := validateRelPath(relPath)
	if err != nil {
		return FilePreview{}, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultPreviewMaxBytes
	}
	if maxLines <= 0 {
		maxLines = DefaultPreviewMaxLines
	}

	var raw []byte
	var sizeBytes int64
	var truncatedByBytes bool

	if machine == "" {
		raw, sizeBytes, truncatedByBytes, err = readLocalBounded(rootDir, cleanRel, maxBytes)
		if err != nil {
			return FilePreview{}, err
		}
	} else {
		ex, rerr := resolveExecutor(exec, machine)
		if rerr != nil {
			return FilePreview{}, rerr
		}
		if !isSupportedImageExt(cleanRel) {
			if fr, ok := ex.(FileReader); ok {
				if preview, handled, ferr := readRemoteViaFileRead(ctx, ex, fr, machine, rootDir, cleanRel, maxBytes, maxLines); handled {
					return preview, ferr
				}
			}
		}
		raw, sizeBytes, truncatedByBytes, err = readRemoteBounded(ctx, ex, machine, rootDir, cleanRel, maxBytes)
		if err != nil {
			return FilePreview{}, err
		}
	}

	if isSupportedImageExt(cleanRel) {
		if imgMeta := decodeImageMetadata(raw); imgMeta != nil {
			return FilePreview{
				RelPath:   cleanRel,
				Binary:    true,
				Truncated: truncatedByBytes,
				SizeBytes: sizeBytes,
				Image:     imgMeta,
			}, nil
		}
	}

	return buildFilePreview(cleanRel, raw, sizeBytes, truncatedByBytes, maxLines), nil
}

func isSupportedImageExt(relPath string) bool {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	default:
		return false
	}
}

// decodeImageMetadata reads only the image header (format + pixel dimensions) via image.DecodeConfig,
// so even huge PNG/JPEG/GIF files work instantaneously within the standard bounded preview read.
func decodeImageMetadata(raw []byte) *ImagePreview {
	if len(raw) == 0 {
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil
	}
	if cfg.Width > maxImagePreviewDim || cfg.Height > maxImagePreviewDim {
		return nil
	}
	return &ImagePreview{
		Format: strings.ToLower(format),
		Width:  cfg.Width,
		Height: cfg.Height,
	}
}

func readLocalBounded(rootDir, cleanRel string, maxBytes int) ([]byte, int64, bool, error) {
	cleanRoot := filepath.Clean(rootDir)
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return nil, 0, false, err
	}
	defer root.Close()

	relOS := filepath.FromSlash(cleanRel)
	f, err := root.Open(relOS)
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, 0, false, err
	}
	if fi.IsDir() {
		return nil, 0, false, fmt.Errorf("path %q is a directory", cleanRel)
	}

	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, 0, false, err
	}

	truncated := fi.Size() > int64(maxBytes)
	if len(data) > maxBytes {
		data = data[:maxBytes]
		truncated = true
	}
	return data, fi.Size(), truncated, nil
}

func readRemoteBounded(ctx context.Context, ex Executor, machine, rootDir, cleanRel string, maxBytes int) ([]byte, int64, bool, error) {
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"head", "-c", strconv.Itoa(maxBytes + 1), "--", cleanRel},
		On:   machine,
		Cwd:  rootDir,
	})
	if err != nil {
		return nil, 0, false, err
	}
	if res.Code != nil && *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		return nil, 0, false, fmt.Errorf("remote read %q failed (exit %d): %s", cleanRel, *res.Code, strings.TrimSpace(string(stderrBytes)))
	}
	data, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return nil, 0, false, err
	}

	truncated := res.Truncated
	sizeBytes := int64(len(data))
	if len(data) > maxBytes {
		data = data[:maxBytes]
		truncated = true
		sizeBytes = lookupRemoteFileSize(ctx, ex, machine, rootDir, cleanRel, sizeBytes)
	}
	return data, sizeBytes, truncated, nil
}

// lookupRemoteFileSize runs a best-effort `wc -c` on remote files when a preview is truncated,
// returning fallback if the command fails or is unavailable.
func lookupRemoteFileSize(ctx context.Context, ex Executor, machine, rootDir, cleanRel string, fallback int64) int64 {
	wcRes, wcErr := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"wc", "-c", "--", cleanRel},
		On:   machine,
		Cwd:  rootDir,
	})
	if wcErr == nil && wcRes.Code != nil && *wcRes.Code == 0 {
		if wcOut, derr := decodeExecOutput(wcRes.Stdout); derr == nil {
			if fields := strings.Fields(string(wcOut)); len(fields) > 0 {
				if n, perr := strconv.ParseInt(fields[0], 10, 64); perr == nil && n >= fallback {
					return n
				}
			}
		}
	}
	return fallback
}

const fileReadProbeLines = 64

// readRemoteViaFileRead reads a remote text file using herdr-core's native file.read RPC.
// Returns handled=false for binary files (not_text) or when the daemon/remote does not support
// file.read so callers fall back to readRemoteBounded (machine.exec head/wc).
func readRemoteViaFileRead(ctx context.Context, ex Executor, fr FileReader, machine, rootDir, cleanRel string, maxBytes, maxLines int) (FilePreview, bool, error) {
	// file.read has no max_bytes parameter yet, so probe with a small first chunk when
	// maxLines > fileReadProbeLines: if 64 lines already meet maxBytes (e.g. wide logs/JSONL),
	// we avoid pulling up to 8 MB over SSH.
	firstLimit := maxLines
	if firstLimit > fileReadProbeLines {
		firstLimit = fileReadProbeLines
	}
	res, err := fr.FileRead(ctx, hc.FileReadParams{
		Path:  cleanRel,
		Cwd:   rootDir,
		On:    machine,
		Limit: &firstLimit,
	})
	if err != nil {
		var rpcErr *hc.RPCError
		if errors.As(err, &rpcErr) {
			switch rpcErr.Data.Kind {
			case "not_found":
				return FilePreview{}, true, err
			case "not_text", "needs_update", "invalid_params":
				// not_text falls back to head/wc so binary files still report accurate SizeBytes.
				return FilePreview{}, false, nil
			}
			// Method not found (-32601) on older hc daemons -> fall back cleanly.
			if rpcErr.Code == -32601 {
				return FilePreview{}, false, nil
			}
			return FilePreview{}, true, err
		}
		return FilePreview{}, true, err
	}

	text := res.Text
	if maxLines > firstLimit && res.Lines > uint64(firstLimit) && len(text) < maxBytes {
		offset := firstLimit + 1
		remLimit := maxLines - firstLimit
		if res2, err2 := fr.FileRead(ctx, hc.FileReadParams{
			Path:   cleanRel,
			Cwd:    rootDir,
			On:     machine,
			Offset: &offset,
			Limit:  &remLimit,
		}); err2 == nil {
			text += res2.Text
			if res2.Lines > res.Lines {
				res.Lines = res2.Lines
			}
		}
	}

	raw := []byte(text)
	sizeBytes := int64(len(raw))
	truncatedByBytes := false
	if len(raw) > maxBytes {
		raw = raw[:maxBytes]
		truncatedByBytes = true
	}
	preview := buildFilePreview(cleanRel, raw, sizeBytes, truncatedByBytes, maxLines)
	if res.Lines > uint64(len(preview.Lines)) {
		preview.Truncated = true
		lines := res.Lines
		if lines > uint64(math.MaxInt) {
			lines = uint64(math.MaxInt)
		}
		preview.TotalLines = int(lines)
	}
	if preview.Truncated {
		preview.SizeBytes = lookupRemoteFileSize(ctx, ex, machine, rootDir, cleanRel, preview.SizeBytes)
	}
	return preview, true, nil
}

func buildFilePreview(relPath string, raw []byte, sizeBytes int64, truncatedByBytes bool, maxLines int) FilePreview {
	checkBuf := raw
	if truncatedByBytes {
		checkBuf = trimIncompleteTrailingUTF8(raw)
	}
	if isBinaryData(checkBuf) {
		return FilePreview{
			RelPath:   relPath,
			Binary:    true,
			Truncated: truncatedByBytes,
			SizeBytes: sizeBytes,
		}
	}

	text := strings.ReplaceAll(string(checkBuf), "\r\n", "\n")
	if text == "" {
		return FilePreview{
			RelPath:    relPath,
			Lines:      nil,
			Binary:     false,
			Truncated:  truncatedByBytes,
			SizeBytes:  sizeBytes,
			TotalLines: 0,
		}
	}

	trimmed := strings.TrimSuffix(text, "\n")
	lines := strings.Split(trimmed, "\n")
	totalLines := len(lines)
	truncated := truncatedByBytes
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}

	return FilePreview{
		RelPath:    relPath,
		Lines:      lines,
		Binary:     false,
		Truncated:  truncated,
		SizeBytes:  sizeBytes,
		TotalLines: totalLines,
	}
}

func isBinaryData(b []byte) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return true
	}
	return !utf8.Valid(b)
}

// trimIncompleteTrailingUTF8 strips up to 3 trailing bytes of a multi-byte UTF-8 sequence
// cut off by a byte-limit read, avoiding false binary detection on truncated UTF-8 text.
func trimIncompleteTrailingUTF8(b []byte) []byte {
	n := len(b)
	for cut := 1; cut <= 3 && cut <= n; cut++ {
		start := n - cut
		if utf8.RuneStart(b[start]) {
			if !utf8.FullRune(b[start:]) {
				return b[:start]
			}
			return b
		}
	}
	return b
}

// FormatAgentRef formats a file or line-range reference for coding agents:
// "@path", "@path:42", or "@path:42-58" (clean slash paths; quoted only if whitespace).
func FormatAgentRef(relPath string, startLine, endLine int) string {
	clean := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	clean = path.Clean(clean)
	clean = strings.TrimPrefix(clean, "./")
	if clean == "." {
		clean = ""
	}

	pathPart := clean
	if containsWhitespace(pathPart) {
		pathPart = strconv.Quote(pathPart)
	}

	if startLine <= 0 {
		return "@" + pathPart
	}
	if endLine <= 0 || endLine == startLine {
		return fmt.Sprintf("@%s:%d", pathPart, startLine)
	}
	if endLine < startLine {
		startLine, endLine = endLine, startLine
	}
	return fmt.Sprintf("@%s:%d-%d", pathPart, startLine, endLine)
}

func containsWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// validateRelPath rejects absolute paths, Windows drive prefixes, NUL bytes,
// and any ".." path traversal segment, returning a clean slash-separated relative path.
func validateRelPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("path must not be empty")
	}
	if strings.IndexByte(p, 0) >= 0 {
		return "", errors.New("path must not contain NUL byte")
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return "", fmt.Errorf("absolute path %q is not allowed", p)
	}
	// Reject Windows drive-letter prefixes such as "C:foo" or "C:/foo".
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return "", fmt.Errorf("absolute drive path %q is not allowed", p)
	}

	slashed := strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal %q is not allowed", p)
		}
	}

	clean := path.Clean(slashed)
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("invalid relative path %q", p)
	}
	return clean, nil
}
