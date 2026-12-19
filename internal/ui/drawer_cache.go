package ui

import (
	"sort"

	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// DrawerDetailCacheStats tracks cache-miss rebuild counts for testing and benchmarks.
type DrawerDetailCacheStats struct {
	PreviewWrapBuilds  uint64
	PreviewNoWrapScans uint64
	DiffWrapBuilds     uint64
	DiffNoWrapScans    uint64
}

type previewContentKey struct {
	preview    *workspace.FilePreview
	linesPtr   *string
	linesLen   int
	totalLines int
	rev        uint64
}

type previewDetailCacheEntry struct {
	valid      bool
	key        previewContentKey
	wrap       bool
	detailW    int
	bodyH      int
	hasVScroll bool
	gutterW    int
	textAvail  int
	maxLineW   int
	vis        []previewVisualLine
}

type diffContentKey struct {
	diff     *workspace.FileDiff
	linesPtr *workspace.DiffLine
	linesLen int
	rev      uint64
}

type diffDetailCacheEntry struct {
	valid        bool
	key          diffContentKey
	wrap         bool
	detailW      int
	bodyH        int
	hasVScroll   bool
	gutterW      int
	codeAvail    int
	hdrAvail     int
	maxCodeLineW int
	maxHdrLineW  int
	vis          []previewVisualLine
}

// DrawerDetailCache caches wrapped visual lines and no-wrap line width measurements
// for the Code drawer's active file preview and unified diff.
//
// Concurrency: owned exclusively by the single-writer TUI event loop (stored on
// state.AppState.Drawer.DetailCache). FilePreview.Lines and FileDiff.Lines are
// treated as immutable snapshots once stored; callers that replace or reload
// content allocate a new snapshot, bump PreviewGen/DiffGen, or call Invalidate*.
type DrawerDetailCache struct {
	preview previewDetailCacheEntry
	diff    diffDetailCacheEntry
	stats   DrawerDetailCacheStats
}

// DrawerDetailCacheFor returns the event-loop-owned DrawerDetailCache stored on d,
// lazily initializing it if absent. Returns nil when d is nil.
func DrawerDetailCacheFor(d *state.DrawerState) *DrawerDetailCache {
	if d == nil {
		return nil
	}
	if c, ok := d.DetailCache.(*DrawerDetailCache); ok && c != nil {
		return c
	}
	c := &DrawerDetailCache{}
	d.DetailCache = c
	return c
}

// Stats returns cumulative cache-miss build and scan counts.
func (c *DrawerDetailCache) Stats() DrawerDetailCacheStats {
	if c == nil {
		return DrawerDetailCacheStats{}
	}
	return c.stats
}

// InvalidatePreview drops any cached preview layout and releases its wrapped visual lines.
func (c *DrawerDetailCache) InvalidatePreview() {
	if c == nil {
		return
	}
	c.preview = previewDetailCacheEntry{}
}

// InvalidateDiff drops any cached diff layout and releases its wrapped visual lines.
func (c *DrawerDetailCache) InvalidateDiff() {
	if c == nil {
		return
	}
	c.diff = diffDetailCacheEntry{}
}

// InvalidateAll drops both cached preview and diff layouts.
func (c *DrawerDetailCache) InvalidateAll() {
	if c == nil {
		return
	}
	c.preview = previewDetailCacheEntry{}
	c.diff = diffDetailCacheEntry{}
}

func makePreviewContentKey(prev *workspace.FilePreview, lines []string, totalLines int, rev uint64) previewContentKey {
	var ptr *string
	if len(lines) > 0 {
		ptr = &lines[0]
	}
	return previewContentKey{
		preview:    prev,
		linesPtr:   ptr,
		linesLen:   len(lines),
		totalLines: totalLines,
		rev:        rev,
	}
}

func makeDiffContentKey(diff *workspace.FileDiff, lines []workspace.DiffLine, rev uint64) diffContentKey {
	var ptr *workspace.DiffLine
	if len(lines) > 0 {
		ptr = &lines[0]
	}
	return diffContentKey{
		diff:     diff,
		linesPtr: ptr,
		linesLen: len(lines),
		rev:      rev,
	}
}

func computePreviewMaxLineWidth(lines []string) int {
	maxLineW := 0
	for _, raw := range lines {
		if w := runewidth.StringWidth(expandTabs(raw, 4)); w > maxLineW {
			maxLineW = w
		}
	}
	return maxLineW
}

func computeDiffNoWrapMetrics(lines []workspace.DiffLine) (gutterW, maxCodeLineW, maxHdrLineW int) {
	maxLine := 0
	for _, dl := range lines {
		if dl.OldLine > maxLine {
			maxLine = dl.OldLine
		}
		if dl.NewLine > maxLine {
			maxLine = dl.NewLine
		}
		w := runewidth.StringWidth(expandTabs(dl.Text, 4))
		if dl.Kind == workspace.DiffMeta || dl.Kind == workspace.DiffHunkHeader {
			if w > maxHdrLineW {
				maxHdrLineW = w
			}
		} else if w > maxCodeLineW {
			maxCodeLineW = w
		}
	}
	gutterW = digitWidth(maxLine)
	if gutterW < 3 {
		gutterW = 3
	}
	return gutterW, maxCodeLineW, maxHdrLineW
}

func diffMaxOverflowFromMaxWidths(maxCodeLineW, maxHdrLineW, detailW, gutterW int, hasVScroll bool) (maxOverflow, codeAvail int) {
	codeAvail = diffTextAvailWidth(detailW, gutterW, hasVScroll, false)
	hdrAvail := diffTextAvailWidth(detailW, gutterW, hasVScroll, true)
	if ov := maxCodeLineW - codeAvail; ov > maxOverflow {
		maxOverflow = ov
	}
	if ov := maxHdrLineW - hdrAvail; ov > maxOverflow {
		maxOverflow = ov
	}
	return maxOverflow, codeAvail
}

func (c *DrawerDetailCache) previewWrapLayout(prev *workspace.FilePreview, lines []string, totalLines int, rev uint64, detailW, bodyH int) (vis []previewVisualLine, textAvail, gutterW int) {
	gutterW = previewGutterWidth(len(lines), totalLines)
	if len(lines) == 0 {
		return nil, previewTextAvailWidth(detailW, gutterW, false), gutterW
	}
	key := makePreviewContentKey(prev, lines, totalLines, rev)
	if c != nil && c.preview.valid && c.preview.wrap && c.preview.key == key && c.preview.detailW == detailW {
		if c.preview.bodyH == bodyH ||
			(c.preview.hasVScroll && len(lines) > bodyH && detailW >= 4) ||
			(!c.preview.hasVScroll && len(c.preview.vis) <= bodyH) {
			c.preview.bodyH = bodyH
			return c.preview.vis, c.preview.textAvail, c.preview.gutterW
		}
	}

	// Every input line produces >= 1 visual segment, so len(lines) > bodyH guarantees a vertical
	// scrollbar and avoids a wasted first-pass wrap without scrollbar reservation.
	hasVScroll := len(lines) > bodyH && detailW >= 4
	textAvail = previewTextAvailWidth(detailW, gutterW, hasVScroll)
	vis = buildPreviewVisualLines(lines, textAvail)
	builds := uint64(1)
	if !hasVScroll && len(vis) > bodyH && detailW >= 4 {
		nextAvail := previewTextAvailWidth(detailW, gutterW, true)
		hasVScroll = true
		if nextAvail != textAvail {
			textAvail = nextAvail
			vis = buildPreviewVisualLines(lines, textAvail)
			builds++
		}
	}
	if c != nil {
		c.preview = previewDetailCacheEntry{
			valid:      true,
			key:        key,
			wrap:       true,
			detailW:    detailW,
			bodyH:      bodyH,
			hasVScroll: hasVScroll,
			gutterW:    gutterW,
			textAvail:  textAvail,
			vis:        vis,
		}
		c.stats.PreviewWrapBuilds += builds
	}
	return vis, textAvail, gutterW
}

func (c *DrawerDetailCache) previewNoWrapMaxWidth(prev *workspace.FilePreview, lines []string, totalLines int, rev uint64) (maxLineW, gutterW int) {
	gutterW = previewGutterWidth(len(lines), totalLines)
	if len(lines) == 0 {
		return 0, gutterW
	}
	key := makePreviewContentKey(prev, lines, totalLines, rev)
	if c != nil && c.preview.valid && !c.preview.wrap && c.preview.key == key {
		return c.preview.maxLineW, c.preview.gutterW
	}
	maxLineW = computePreviewMaxLineWidth(lines)
	if c != nil {
		c.preview = previewDetailCacheEntry{
			valid:    true,
			key:      key,
			wrap:     false,
			gutterW:  gutterW,
			maxLineW: maxLineW,
		}
		c.stats.PreviewNoWrapScans++
	}
	return maxLineW, gutterW
}

func (c *DrawerDetailCache) diffWrapLayout(diff *workspace.FileDiff, lines []workspace.DiffLine, rev uint64, detailW, bodyH int) (vis []previewVisualLine, codeAvail, gutterW int) {
	if len(lines) == 0 {
		gutterW = diffGutterWidth(lines)
		return nil, diffTextAvailWidth(detailW, gutterW, false, false), gutterW
	}
	key := makeDiffContentKey(diff, lines, rev)
	if c != nil && c.diff.valid && c.diff.wrap && c.diff.key == key && c.diff.detailW == detailW {
		if c.diff.bodyH == bodyH ||
			(c.diff.hasVScroll && len(lines) > bodyH && detailW >= 4) ||
			(!c.diff.hasVScroll && len(c.diff.vis) <= bodyH) {
			c.diff.bodyH = bodyH
			return c.diff.vis, c.diff.codeAvail, c.diff.gutterW
		}
	}

	gutterW = diffGutterWidth(lines)
	hasVScroll := len(lines) > bodyH && detailW >= 4
	codeAvail = diffTextAvailWidth(detailW, gutterW, hasVScroll, false)
	hdrAvail := diffTextAvailWidth(detailW, gutterW, hasVScroll, true)
	vis = buildDiffVisualLines(lines, codeAvail, hdrAvail)
	builds := uint64(1)
	if !hasVScroll && len(vis) > bodyH && detailW >= 4 {
		nextCode := diffTextAvailWidth(detailW, gutterW, true, false)
		nextHdr := diffTextAvailWidth(detailW, gutterW, true, true)
		hasVScroll = true
		if nextCode != codeAvail || nextHdr != hdrAvail {
			codeAvail, hdrAvail = nextCode, nextHdr
			vis = buildDiffVisualLines(lines, codeAvail, hdrAvail)
			builds++
		}
	}
	if c != nil {
		c.diff = diffDetailCacheEntry{
			valid:      true,
			key:        key,
			wrap:       true,
			detailW:    detailW,
			bodyH:      bodyH,
			hasVScroll: hasVScroll,
			gutterW:    gutterW,
			codeAvail:  codeAvail,
			hdrAvail:   hdrAvail,
			vis:        vis,
		}
		c.stats.DiffWrapBuilds += builds
	}
	return vis, codeAvail, gutterW
}

func (c *DrawerDetailCache) diffNoWrapMetrics(diff *workspace.FileDiff, lines []workspace.DiffLine, rev uint64) (gutterW, maxCodeLineW, maxHdrLineW int) {
	if len(lines) == 0 {
		return diffGutterWidth(lines), 0, 0
	}
	key := makeDiffContentKey(diff, lines, rev)
	if c != nil && c.diff.valid && !c.diff.wrap && c.diff.key == key {
		return c.diff.gutterW, c.diff.maxCodeLineW, c.diff.maxHdrLineW
	}
	gutterW, maxCodeLineW, maxHdrLineW = computeDiffNoWrapMetrics(lines)
	if c != nil {
		c.diff = diffDetailCacheEntry{
			valid:        true,
			key:          key,
			wrap:         false,
			gutterW:      gutterW,
			maxCodeLineW: maxCodeLineW,
			maxHdrLineW:  maxHdrLineW,
		}
		c.stats.DiffNoWrapScans++
	}
	return gutterW, maxCodeLineW, maxHdrLineW
}

func findFirstVisualRow(vis []previewVisualLine, targetIdx int) int {
	idx := sort.Search(len(vis), func(i int) bool {
		return vis[i].lineIdx >= targetIdx
	})
	if idx < len(vis) && vis[idx].lineIdx == targetIdx {
		return idx
	}
	return 0
}

// PreviewCursorMetrics computes the visual row index for cursorLine (1-based), total visual rows,
// usable body rows (excluding any bottom horizontal scrollbar), and max horizontal scroll offset,
// reusing cached wrapped lines or no-wrap max line widths when unchanged.
func (c *DrawerDetailCache) PreviewCursorMetrics(prev *workspace.FilePreview, rev uint64, detailW, bodyH, cursorLine int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	if prev == nil || prev.Binary || prev.Image != nil {
		c.InvalidatePreview()
		return 0, 0, maxInt(0, bodyH), 0
	}
	return previewCursorMetricsWithCache(c, prev, prev.Lines, prev.TotalLines, rev, detailW, bodyH, cursorLine, wrap)
}

func previewCursorMetricsWithCache(c *DrawerDetailCache, prev *workspace.FilePreview, lines []string, totalLines int, rev uint64, detailW, bodyH, cursorLine int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	if bodyH <= 0 || len(lines) == 0 {
		return 0, 0, maxInt(0, bodyH), 0
	}
	if wrap {
		vis, _, _ := c.previewWrapLayout(prev, lines, totalLines, rev, detailW, bodyH)
		totalRows = len(vis)
		bodyRows = bodyH
		targetIdx := cursorLine - 1
		if targetIdx < 0 {
			targetIdx = 0
		}
		if targetIdx >= len(lines) {
			targetIdx = len(lines) - 1
		}
		cursorVisRow = findFirstVisualRow(vis, targetIdx)
		return cursorVisRow, totalRows, bodyRows, 0
	}

	maxLineW, gutterW := c.previewNoWrapMaxWidth(prev, lines, totalLines, rev)
	hasV := len(lines) > bodyH
	textAvail := previewTextAvailWidth(detailW, gutterW, hasV)
	bodyRows = bodyH
	if maxLineW > textAvail && bodyH >= 2 {
		bodyRows = bodyH - 1
		hasV = len(lines) > bodyRows
		textAvail = previewTextAvailWidth(detailW, gutterW, hasV)
		if maxLineW > textAvail {
			maxColScroll = maxLineW - textAvail
		}
	}
	totalRows = len(lines)
	cursorVisRow = cursorLine - 1
	if cursorVisRow < 0 {
		cursorVisRow = 0
	}
	if cursorVisRow >= totalRows {
		cursorVisRow = totalRows - 1
	}
	return cursorVisRow, totalRows, bodyRows, maxColScroll
}

// DiffCursorMetrics computes the visual row index for cursorIdx (0-based), total visual rows,
// usable body rows (excluding any bottom horizontal scrollbar), and max horizontal scroll offset,
// reusing cached wrapped lines or no-wrap max line widths when unchanged.
func (c *DrawerDetailCache) DiffCursorMetrics(diff *workspace.FileDiff, rev uint64, detailW, bodyH, cursorIdx int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	if diff == nil || diff.Binary {
		c.InvalidateDiff()
		return 0, 0, maxInt(0, bodyH), 0
	}
	return diffCursorMetricsWithCache(c, diff, diff.Lines, rev, detailW, bodyH, cursorIdx, wrap)
}

func diffCursorMetricsWithCache(c *DrawerDetailCache, diff *workspace.FileDiff, lines []workspace.DiffLine, rev uint64, detailW, bodyH, cursorIdx int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	if bodyH <= 0 || len(lines) == 0 {
		return 0, 0, maxInt(0, bodyH), 0
	}
	targetIdx := cursorIdx
	if targetIdx < 0 {
		targetIdx = 0
	}
	if targetIdx >= len(lines) {
		targetIdx = len(lines) - 1
	}
	if wrap {
		vis, _, _ := c.diffWrapLayout(diff, lines, rev, detailW, bodyH)
		totalRows = len(vis)
		bodyRows = bodyH
		cursorVisRow = findFirstVisualRow(vis, targetIdx)
		return cursorVisRow, totalRows, bodyRows, 0
	}

	gutterW, maxCodeLineW, maxHdrLineW := c.diffNoWrapMetrics(diff, lines, rev)
	count := len(lines)
	hasV := count > bodyH
	maxOv, _ := diffMaxOverflowFromMaxWidths(maxCodeLineW, maxHdrLineW, detailW, gutterW, hasV)
	bodyRows = bodyH
	if maxOv > 0 && bodyH >= 2 {
		bodyRows = bodyH - 1
		hasV = count > bodyRows
		maxOv, _ = diffMaxOverflowFromMaxWidths(maxCodeLineW, maxHdrLineW, detailW, gutterW, hasV)
		if maxOv > 0 {
			maxColScroll = maxOv
		}
	}
	return targetIdx, count, bodyRows, maxColScroll
}
