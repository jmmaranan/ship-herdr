package vt

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// LinkKind classifies a clickable link detected on a terminal row.
type LinkKind int

const (
	LinkOSC8 LinkKind = iota
	LinkURL
	LinkFileLine
)

func (k LinkKind) String() string {
	switch k {
	case LinkOSC8:
		return "osc8"
	case LinkURL:
		return "url"
	case LinkFileLine:
		return "file_line"
	default:
		return "unknown"
	}
}

// DetectedLink represents an OSC 8 hyperlink, plain-text URL, or file:line[:col] reference
// mapped to inclusive terminal cell columns on a row.
type DetectedLink struct {
	Kind     LinkKind
	Target   string // full URL or normalized path:line[:col]
	Path     string // normalized file path for LinkFileLine
	Line     int    // 1-based line number for LinkFileLine (>0)
	Col      int    // optional 1-based column number for LinkFileLine (>=0)
	AbsRow   int
	StartCol int // inclusive cell column
	EndCol   int // inclusive cell column
}

// SearchMatch represents a single case-insensitive match span in Copy Mode.
type SearchMatch struct {
	AbsRow   int
	StartCol int // inclusive cell column
	EndCol   int // inclusive cell column
}

type cellSpan struct {
	byteStart int
	byteEnd   int // exclusive
	startCol  int
	endCol    int // inclusive
	content   string
	linkURL   string
}

func (p *PaneVT) totalLinesLocked() int {
	emu := p.emu.Emulator
	if emu.IsAltScreen() {
		return emu.Height()
	}
	return p.sb.Len() + emu.Height()
}

func (p *PaneVT) rowSpansLocked(absRow int) (string, []cellSpan) {
	w := p.emu.Emulator.Width()
	if w <= 0 {
		return "", nil
	}
	var sb strings.Builder
	sb.Grow(w)
	spans := make([]cellSpan, 0, w)
	var scratch uv.Cell

	for x := 0; x < w; x++ {
		c := p.absCellIntoLocked(absRow, x, &scratch)
		if c != nil && c.Width == 0 {
			// Continuation cell of a preceding wide glyph; skip unless orphaned at column 0.
			if x == 0 {
				bStart := sb.Len()
				sb.WriteByte(' ')
				spans = append(spans, cellSpan{
					byteStart: bStart,
					byteEnd:   sb.Len(),
					startCol:  0,
					endCol:    0,
					content:   " ",
					linkURL:   c.Link.URL,
				})
			}
			continue
		}

		text := " "
		cellW := 1
		linkURL := ""
		if c != nil {
			linkURL = c.Link.URL
			if c.Content != "" {
				text = c.Content
			}
			if c.Width > 1 {
				cellW = c.Width
			}
		}
		endCol := x + cellW - 1
		if endCol >= w {
			endCol = w - 1
		}
		bStart := sb.Len()
		sb.WriteString(text)
		spans = append(spans, cellSpan{
			byteStart: bStart,
			byteEnd:   sb.Len(),
			startCol:  x,
			endCol:    endCol,
			content:   text,
			linkURL:   linkURL,
		})
	}
	return sb.String(), spans
}

func stringToSpans(line string) []cellSpan {
	if line == "" {
		return nil
	}
	spans := make([]cellSpan, 0, len(line))
	col := 0
	rest := line
	state := -1
	byteOff := 0
	for len(rest) > 0 {
		var g string
		g, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		rw := runewidth.StringWidth(g)
		if rw <= 0 {
			if len(spans) > 0 {
				spans[len(spans)-1].byteEnd = byteOff + len(g)
				spans[len(spans)-1].content += g
			}
			byteOff += len(g)
			continue
		}
		spans = append(spans, cellSpan{
			byteStart: byteOff,
			byteEnd:   byteOff + len(g),
			startCol:  col,
			endCol:    col + rw - 1,
			content:   g,
		})
		col += rw
		byteOff += len(g)
	}
	return spans
}

func byteRangeToCols(spans []cellSpan, bStart, bEnd int) (startCol, endCol int, ok bool) {
	if len(spans) == 0 || bStart >= bEnd {
		return 0, 0, false
	}
	// Binary search for first span with byteEnd > bStart.
	lo := sort.Search(len(spans), func(i int) bool {
		return spans[i].byteEnd > bStart
	})
	if lo >= len(spans) || spans[lo].byteStart >= bEnd {
		return 0, 0, false
	}
	// Binary search for first span with byteStart >= bEnd; previous span is the last overlapping one.
	hi := sort.Search(len(spans), func(i int) bool {
		return spans[i].byteStart >= bEnd
	})
	last := hi - 1
	if last < lo {
		return 0, 0, false
	}
	return spans[lo].startCol, spans[last].endCol, true
}

// LinksOnRow returns all OSC 8 hyperlinks, URLs, and file:line[:col] links detected on absRow,
// sorted by StartCol. OSC 8 links take priority over overlapping plain-text links.
func (p *PaneVT) LinksOnRow(absRow int) []DetectedLink {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if absRow < 0 || absRow >= p.totalLinesLocked() {
		return nil
	}
	text, spans := p.rowSpansLocked(absRow)
	if len(spans) == 0 {
		return nil
	}

	// 1. Collect merged OSC 8 hyperlink spans (highest priority).
	var oscLinks []DetectedLink
	for i := 0; i < len(spans); {
		if spans[i].linkURL == "" {
			i++
			continue
		}
		url := spans[i].linkURL
		startCol := spans[i].startCol
		endCol := spans[i].endCol
		j := i + 1
		for j < len(spans) && spans[j].linkURL == url && spans[j].startCol == endCol+1 {
			endCol = spans[j].endCol
			j++
		}
		oscLinks = append(oscLinks, DetectedLink{
			Kind:     LinkOSC8,
			Target:   url,
			AbsRow:   absRow,
			StartCol: startCol,
			EndCol:   endCol,
		})
		i = j
	}

	// 2. Scan plain-text URLs and file:line[:col] references, excluding overlaps with OSC 8.
	textLinks := scanLineLinksWithSpans(text, spans, absRow)
	out := make([]DetectedLink, 0, len(oscLinks)+len(textLinks))
	out = append(out, oscLinks...)
	for _, tl := range textLinks {
		if overlapsAnyLink(tl.StartCol, tl.EndCol, oscLinks) {
			continue
		}
		out = append(out, tl)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].StartCol != out[j].StartCol {
			return out[i].StartCol < out[j].StartCol
		}
		return out[i].EndCol < out[j].EndCol
	})
	return out
}

// LinkAt returns the detected link covering (absRow, col), if any.
func (p *PaneVT) LinkAt(absRow, col int) (DetectedLink, bool) {
	if col < 0 {
		return DetectedLink{}, false
	}
	for _, link := range p.LinksOnRow(absRow) {
		if col >= link.StartCol && col <= link.EndCol {
			return link, true
		}
	}
	return DetectedLink{}, false
}

// ScanLineLinks scans a plain text line for URLs and file:line[:col] references,
// returning DetectedLink spans with inclusive cell-column StartCol and EndCol measured via grapheme-aware runewidth.
func ScanLineLinks(line string) []DetectedLink {
	if line == "" {
		return nil
	}
	spans := stringToSpans(line)
	return scanLineLinksWithSpans(line, spans, 0)
}

var (
	urlRe = regexp.MustCompile(`(?i)\b(?:https?|file)://[^\s<>"'` + "`" + `\x00-\x1f]+`)
	// Matches candidate file:line or file:line:col tokens (validated further by isLikelyFilePath).
	fileLineRe = regexp.MustCompile(`([A-Za-z0-9_@.+~/-]+):([1-9][0-9]*)(?::([1-9][0-9]*))?`)
)

func scanLineLinksWithSpans(line string, spans []cellSpan, absRow int) []DetectedLink {
	if line == "" || len(spans) == 0 {
		return nil
	}

	var links []DetectedLink

	// 1. Scan http://, https://, file:// URLs.
	for _, loc := range urlRe.FindAllStringIndex(line, -1) {
		raw := line[loc[0]:loc[1]]
		trimmed := trimURLTrailing(raw)
		if trimmed == "" {
			continue
		}
		// Require non-empty authority/path after "://".
		schemeIdx := strings.Index(trimmed, "://")
		if schemeIdx < 0 || schemeIdx+3 >= len(trimmed) {
			continue
		}
		bEnd := loc[0] + len(trimmed)
		sc, ec, ok := byteRangeToCols(spans, loc[0], bEnd)
		if !ok {
			continue
		}
		links = append(links, DetectedLink{
			Kind:     LinkURL,
			Target:   trimmed,
			AbsRow:   absRow,
			StartCol: sc,
			EndCol:   ec,
		})
	}

	// 2. Scan file:line and file:line:col references (skipping any overlap with URLs).
	for _, sub := range fileLineRe.FindAllStringSubmatchIndex(line, -1) {
		mStart, mEnd := sub[0], sub[1]
		pathStart, pathEnd := sub[2], sub[3]
		lineStart, lineEnd := sub[4], sub[5]
		colStart, colEnd := sub[6], sub[7]

		// Strip leading '@' (e.g. @internal/app/input.go:42) so the highlight and path stay clean.
		for pathStart < pathEnd && line[pathStart] == '@' {
			pathStart++
			mStart = pathStart
		}
		if pathStart >= pathEnd {
			continue
		}

		// Boundary check before match: must be start-of-line or clean non-word delimiter.
		if mStart > 0 && !isFileBoundaryBefore(line[mStart-1]) {
			continue
		}
		// Boundary check after match: do not match prefix of a longer word/number/path.
		if mEnd < len(line) && !isFileBoundaryAfter(line[mEnd]) {
			continue
		}

		candPath := line[pathStart:pathEnd]
		if !isLikelyFilePath(candPath) {
			continue
		}

		lineNum, err := strconv.Atoi(line[lineStart:lineEnd])
		if err != nil || lineNum <= 0 {
			continue
		}
		colNum := 0
		if colStart >= 0 && colEnd > colStart {
			cNum, cerr := strconv.Atoi(line[colStart:colEnd])
			if cerr != nil || cNum <= 0 {
				continue
			}
			colNum = cNum
		}

		sc, ec, ok := byteRangeToCols(spans, mStart, mEnd)
		if !ok {
			continue
		}
		if overlapsAnyLink(sc, ec, links) {
			continue
		}

		normPath := normalizeFileLinkPath(candPath)
		target := fmt.Sprintf("%s:%d", normPath, lineNum)
		if colNum > 0 {
			target = fmt.Sprintf("%s:%d:%d", normPath, lineNum, colNum)
		}

		links = append(links, DetectedLink{
			Kind:     LinkFileLine,
			Target:   target,
			Path:     normPath,
			Line:     lineNum,
			Col:      colNum,
			AbsRow:   absRow,
			StartCol: sc,
			EndCol:   ec,
		})
	}

	sort.Slice(links, func(i, j int) bool {
		if links[i].StartCol != links[j].StartCol {
			return links[i].StartCol < links[j].StartCol
		}
		return links[i].EndCol < links[j].EndCol
	})
	return links
}

func trimURLTrailing(u string) string {
	for len(u) > 0 {
		last := u[len(u)-1]
		switch last {
		case '.', ',', ';', ':', '!', '"', '\'', '>':
			u = u[:len(u)-1]
		case ')':
			if strings.Count(u, ")") > strings.Count(u, "(") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		case ']':
			if strings.Count(u, "]") > strings.Count(u, "[") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		case '}':
			if strings.Count(u, "}") > strings.Count(u, "{") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		default:
			return u
		}
	}
	return u
}

func isFileBoundaryBefore(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '(', '[', '{', '<', '"', '\'', '`', ',', ';', '=', '@', ':':
		return true
	default:
		return false
	}
}

func isFileBoundaryAfter(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '/' {
		return false
	}
	return true
}

func normalizeFileLinkPath(raw string) string {
	if strings.HasPrefix(raw, "~/") {
		cleaned := path.Clean(raw[2:])
		if cleaned == "." {
			return "~"
		}
		return "~/" + cleaned
	}
	return path.Clean(raw)
}

var knownFileExts = map[string]struct{}{
	"go": {}, "rs": {}, "ts": {}, "tsx": {}, "js": {}, "jsx": {}, "mjs": {}, "cjs": {},
	"py": {}, "rb": {}, "java": {}, "kt": {}, "kts": {}, "c": {}, "cc": {}, "cpp": {},
	"cxx": {}, "h": {}, "hh": {}, "hpp": {}, "cs": {}, "php": {}, "swift": {}, "zig": {},
	"lua": {}, "sh": {}, "bash": {}, "zsh": {}, "fish": {}, "ps1": {}, "sql": {},
	"html": {}, "htm": {}, "css": {}, "scss": {}, "sass": {}, "less": {}, "vue": {}, "svelte": {},
	"json": {}, "jsonc": {}, "toml": {}, "yaml": {}, "yml": {}, "xml": {}, "ini": {},
	"cfg": {}, "conf": {}, "env": {}, "md": {}, "markdown": {}, "txt": {}, "rst": {},
	"tex": {}, "proto": {}, "graphql": {}, "gql": {}, "tf": {}, "tfvars": {}, "hcl": {},
	"nix": {}, "ex": {}, "exs": {}, "erl": {}, "hrl": {}, "hs": {}, "ml": {}, "mli": {},
	"clj": {}, "cljs": {}, "scala": {}, "vim": {}, "el": {}, "cmake": {}, "mk": {},
	"dockerfile": {}, "lock": {}, "log": {}, "csv": {}, "diff": {}, "patch": {}, "mod": {}, "sum": {},
	"s": {}, "asm": {}, "pl": {}, "pm": {}, "r": {}, "dart": {}, "groovy": {}, "gradle": {},
}

var knownExtensionlessFiles = map[string]struct{}{
	"Makefile": {}, "Dockerfile": {}, "Containerfile": {}, "Justfile": {},
	"Procfile": {}, "Gemfile": {}, "Rakefile": {}, "Vagrantfile": {}, "Taskfile": {},
}

func isLikelyFilePath(p string) bool {
	if p == "" || p == "." || p == ".." || p == "/" {
		return false
	}
	if strings.HasPrefix(p, "//") || strings.HasSuffix(p, "/") {
		return false
	}
	hasLetter := false
	for i := 0; i < len(p); i++ {
		if (p[i] >= 'a' && p[i] <= 'z') || (p[i] >= 'A' && p[i] <= 'Z') {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		return false
	}

	if strings.ContainsRune(p, '/') {
		base := path.Base(p)
		if base == "" || base == "." || base == ".." || base == "/" {
			return false
		}
		return true
	}

	// Bare filename (no slash): require known extension or well-known extensionless filename
	// so host:port (localhost:8080, example.com:443) and key:num (error:12) are never misclassified.
	if _, ok := knownExtensionlessFiles[p]; ok {
		return true
	}
	dot := strings.LastIndexByte(p, '.')
	if dot <= 0 || dot >= len(p)-1 {
		return false
	}
	ext := strings.ToLower(p[dot+1:])
	_, ok := knownFileExts[ext]
	return ok
}

func overlapsAnyLink(startCol, endCol int, existing []DetectedLink) bool {
	for _, e := range existing {
		if startCol <= e.EndCol && e.StartCol <= endCol {
			return true
		}
	}
	return false
}

// --- Double/Triple-Click Selection Boundaries ---

type tokenClass int

const (
	tokenSpace tokenClass = iota
	tokenWord
	tokenPunct
)

func classifySpanContent(s string) tokenClass {
	if s == "" {
		return tokenSpace
	}
	allSpace := true
	for _, r := range s {
		if !unicode.IsSpace(r) {
			allSpace = false
			break
		}
	}
	if allSpace {
		return tokenSpace
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return tokenWord
		}
	}
	return tokenPunct
}

// WordBoundsAt returns the inclusive cell-column bounds of the word, whitespace run,
// or punctuation run at (absRow, col).
func (p *PaneVT) WordBoundsAt(absRow, col int) (startCol, endCol int, ok bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	w := p.emu.Width()
	if absRow < 0 || absRow >= p.totalLinesLocked() || col < 0 || col >= w {
		return 0, 0, false
	}
	_, spans := p.rowSpansLocked(absRow)
	if len(spans) == 0 {
		return 0, 0, false
	}

	idx := -1
	for i, sp := range spans {
		if col >= sp.startCol && col <= sp.endCol {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, 0, false
	}

	cls := classifySpanContent(spans[idx].content)
	left := idx
	for left > 0 && classifySpanContent(spans[left-1].content) == cls {
		left--
	}
	right := idx
	for right+1 < len(spans) && classifySpanContent(spans[right+1].content) == cls {
		right++
	}
	return spans[left].startCol, spans[right].endCol, true
}

// LineBoundsAt returns (0, lastNonSpaceCol, true) for non-empty rows, (0, width-1, true)
// for blank in-range rows, and (0, 0, false) for out-of-range rows.
func (p *PaneVT) LineBoundsAt(absRow int) (startCol, endCol int, ok bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	w := p.emu.Width()
	if absRow < 0 || absRow >= p.totalLinesLocked() || w <= 0 {
		return 0, 0, false
	}
	_, spans := p.rowSpansLocked(absRow)
	for i := len(spans) - 1; i >= 0; i-- {
		if classifySpanContent(spans[i].content) != tokenSpace {
			return 0, spans[i].endCol, true
		}
	}
	return 0, w - 1, true
}

// --- Copy Mode Search Match Highlights ---

// FindRowMatches returns all non-overlapping case-insensitive cell-column matches of query on absRow.
func (p *PaneVT) FindRowMatches(absRow int, query string) []SearchMatch {
	if query == "" {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.findRowMatchesLocked(absRow, strings.ToLower(query))
}

func (p *PaneVT) findRowMatchesLocked(absRow int, lowerQuery string) []SearchMatch {
	if lowerQuery == "" || absRow < 0 || absRow >= p.totalLinesLocked() {
		return nil
	}
	_, spans := p.rowSpansLocked(absRow)
	if len(spans) == 0 {
		return nil
	}

	// Build lowercased row string while preserving exact byte->cell-column mapping per span.
	var sb strings.Builder
	lowerSpans := make([]cellSpan, 0, len(spans))
	for _, sp := range spans {
		low := strings.ToLower(sp.content)
		bStart := sb.Len()
		sb.WriteString(low)
		lowerSpans = append(lowerSpans, cellSpan{
			byteStart: bStart,
			byteEnd:   sb.Len(),
			startCol:  sp.startCol,
			endCol:    sp.endCol,
		})
	}
	lowerLine := sb.String()

	var matches []SearchMatch
	pos := 0
	qLen := len(lowerQuery)
	for pos < len(lowerLine) {
		idx := strings.Index(lowerLine[pos:], lowerQuery)
		if idx < 0 {
			break
		}
		mStart := pos + idx
		mEnd := mStart + qLen
		if sc, ec, ok := byteRangeToCols(lowerSpans, mStart, mEnd); ok {
			matches = append(matches, SearchMatch{
				AbsRow:   absRow,
				StartCol: sc,
				EndCol:   ec,
			})
		}
		pos = mEnd
	}
	return matches
}

// CountMatches counts case-insensitive non-overlapping matches of query across scrollback
// and active screen, stopping early at limit if limit > 0.
func (p *PaneVT) CountMatches(query string, limit int) int {
	_, total := p.SearchMatchIndex(query, -1, -1, limit)
	return total
}

// SearchMatchIndex counts case-insensitive matches of query across scrollback and active screen
// (stopping early at limit if limit > 0) and returns the 1-based index of the match covering
// (cursorRow, cursorCol) (or 0 if the cursor is not currently on a match).
// Results are cached per (contentGen, lowerQuery, limit) so Copy-Mode renders avoid rescanning
// the entire scrollback buffer on every cursor move.
func (p *PaneVT) SearchMatchIndex(query string, cursorRow, cursorCol, limit int) (curIdx, total int) {
	if query == "" {
		return 0, 0
	}
	lowerQuery := strings.ToLower(query)

	matchCursor := func(hits []SearchMatch) (int, int) {
		for i, m := range hits {
			if m.AbsRow == cursorRow && cursorCol >= m.StartCol && cursorCol <= m.EndCol {
				return i + 1, len(hits)
			}
			if m.AbsRow > cursorRow {
				break
			}
		}
		return 0, len(hits)
	}

	p.mu.RLock()
	if p.searchCacheGen == p.contentGen && p.searchCacheQuery == lowerQuery && p.searchCacheLimit == limit {
		idx, tot := matchCursor(p.searchCacheHits)
		p.mu.RUnlock()
		return idx, tot
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.searchCacheGen == p.contentGen && p.searchCacheQuery == lowerQuery && p.searchCacheLimit == limit {
		return matchCursor(p.searchCacheHits)
	}

	lines := p.totalLinesLocked()
	var hits []SearchMatch
	for r := 0; r < lines; r++ {
		for _, m := range p.findRowMatchesLocked(r, lowerQuery) {
			hits = append(hits, m)
			if limit > 0 && len(hits) >= limit {
				break
			}
		}
		if limit > 0 && len(hits) >= limit {
			break
		}
	}
	p.searchCacheGen = p.contentGen
	p.searchCacheQuery = lowerQuery
	p.searchCacheLimit = limit
	p.searchCacheHits = hits
	return matchCursor(hits)
}

// SearchFrom finds the next case-insensitive match of query starting from (startRow, startCol)
// in exact cell-column coordinates (safe with wide/CJK runes), wrapping across scrollback and screen.
// When inclusive is true, a match starting at (startRow, startCol) itself is eligible.
func (p *PaneVT) SearchFrom(query string, startRow, startCol int, forward, inclusive bool) (row, col int, ok bool) {
	if query == "" {
		return 0, 0, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	total := p.totalLinesLocked()
	if total <= 0 {
		return 0, 0, false
	}
	if startRow < 0 {
		startRow = 0
	}
	if startRow >= total {
		startRow = total - 1
	}
	lowerQuery := strings.ToLower(query)

	if forward {
		// 1. Remainder of startRow after (or at) startCol.
		for _, m := range p.findRowMatchesLocked(startRow, lowerQuery) {
			if (inclusive && m.StartCol >= startCol) || (!inclusive && m.StartCol > startCol) {
				return m.AbsRow, m.StartCol, true
			}
		}
		// 2. Subsequent rows wrapping around to startRow-1.
		for offset := 1; offset < total; offset++ {
			r := (startRow + offset) % total
			if ms := p.findRowMatchesLocked(r, lowerQuery); len(ms) > 0 {
				return ms[0].AbsRow, ms[0].StartCol, true
			}
		}
		// 3. Wrap back onto the earlier portion of startRow.
		for _, m := range p.findRowMatchesLocked(startRow, lowerQuery) {
			if (inclusive && m.StartCol < startCol) || (!inclusive && m.StartCol <= startCol) {
				return m.AbsRow, m.StartCol, true
			}
		}
		return 0, 0, false
	}

	// Backward search.
	// 1. Earlier portion of startRow before (or at) startCol.
	if ms := p.findRowMatchesLocked(startRow, lowerQuery); len(ms) > 0 {
		for i := len(ms) - 1; i >= 0; i-- {
			m := ms[i]
			if (inclusive && m.StartCol <= startCol) || (!inclusive && m.StartCol < startCol) {
				return m.AbsRow, m.StartCol, true
			}
		}
	}
	// 2. Preceding rows wrapping around to startRow+1.
	for offset := 1; offset < total; offset++ {
		r := (startRow - offset + total) % total
		if ms := p.findRowMatchesLocked(r, lowerQuery); len(ms) > 0 {
			last := ms[len(ms)-1]
			return last.AbsRow, last.StartCol, true
		}
	}
	// 3. Wrap back onto the later portion of startRow.
	if ms := p.findRowMatchesLocked(startRow, lowerQuery); len(ms) > 0 {
		for i := len(ms) - 1; i >= 0; i-- {
			m := ms[i]
			if (inclusive && m.StartCol > startCol) || (!inclusive && m.StartCol >= startCol) {
				return m.AbsRow, m.StartCol, true
			}
		}
	}
	return 0, 0, false
}
