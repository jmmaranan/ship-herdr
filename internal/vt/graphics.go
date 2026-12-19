package vt

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"math"
	"os"
	"strconv"
	"time"

	xvt "charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// cvtApcBufferCap matches charm.land/cvt's internal parser.SetDataSize(4 MiB).
	// A single APC sequence reaching this length was silently truncated by the parser.
	cvtApcBufferCap = 4 << 20

	// maxInFlightImageBytes bounds per-pane staged m=1..m=0 base64 payloads.
	maxInFlightImageBytes = 8 << 20

	// maxRetainedTransmitBytes bounds per-image retained base64 bytes for cloning
	// distinct concurrent a=p placements onto a second 1:1 host image ID.
	maxRetainedTransmitBytes = 512 << 10

	// hostChunkSize is the Kitty-recommended 4096-byte base64 chunk size for host writes.
	hostChunkSize = 4096

	// maxReusableStageCap caps the persistent staging buffer retained across frames
	// so streaming 30fps frames incur zero slice reallocations without pinning huge RAM.
	maxReusableStageCap = 1 << 20

	defaultCellPxW uint32 = 8
	defaultCellPxH uint32 = 16

	// SyntheticAnonymousPlacementID is stamped in Style.UnderlineColor for anonymous
	// direct a=T placements (i==0 && I==0) so they never collide with numbered placements.
	SyntheticAnonymousPlacementID uint32 = 0x00FFFFFE
)

var escApcG = []byte("\x1b_G")

// b64ValidLUT is a 256-byte lookup table for branch-minimal base64 validation:
// 1 = valid base64 data char, 2 = '=' padding, 0 = invalid.
var b64ValidLUT = func() [256]uint8 {
	var t [256]uint8
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = 1
	}
	for c := 'a'; c <= 'z'; c++ {
		t[c] = 1
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = 1
	}
	t['+'] = 1
	t['/'] = 1
	t['='] = 2
	return t
}()

// HostGraphicKind classifies host-bound Kitty graphics batches for queue coalescing and backpressure.
type HostGraphicKind uint8

const (
	HostGraphicTransmit HostGraphicKind = iota
	HostGraphicAnimFrame
	HostGraphicPlacementDelete // ordered lowercase d=i placement-only delete (keeps host image data)
	HostGraphicDelete          // permanent uppercase d=I image free (always emitted after queued batches)
)

// HostGraphicBatch is an atomic, ready-to-write sequence of q=2 APC G commands targeting the outer host TTY.
type HostGraphicBatch struct {
	Kind          HostGraphicKind
	HostID        uint32
	FrameNum      uint32
	RectKey       [4]uint32 // {x, y, s, v} for HostGraphicAnimFrame dirty-rect coalescing
	OpaqueAnim    bool      // true for opaque/replace a=f updates (f=24 or X=1); alpha-blended f=32 (X=0) never coalesces
	ReplacesImage bool      // true for full a=t/a=T uploads that completely replace HostID's image data
	SupersededIDs []uint32  // old host IDs already deleted inside Payload on in-place replacement
	ShmName       string    // validated /dev/shm basename for t=s batches (unlinked if dropped before host write)
	Payload       []byte
}

// GraphicsSink bridges a PaneVT to App's host graphics allocator and bounded TTY queue.
type GraphicsSink interface {
	AllocHostID() uint32
	EnqueueGraphics(batch HostGraphicBatch) bool
}

// GraphicsKey identifies a virtual or direct image placement within a single pane.
type GraphicsKey struct {
	ImageID     uint32
	PlacementID uint32
}

// SyntheticDefaultHostPlacementID is emitted as p= for direct placements that had no
// client p= (p==0 or anonymous i==0) so re-placing after a layout/sidebar shift
// replaces the placement on the host instead of creating ghost copies.
const SyntheticDefaultHostPlacementID uint32 = 0x00FFFFFD

// DirectPlacement describes a direct Kitty placement (a=T/a=p without U=1 using C=1,
// sub-cell X/Y offsets, or z-index layering) rendered directly on the outer host at
// pane screen coordinates with pixel-exact clipping.
type DirectPlacement struct {
	PaneID      uint32
	PlacementID uint32
	HostID      uint32
	Gen         uint64
	AltScreen   bool
	PaneCol     int
	PaneRow     int
	PxW         uint32
	PxH         uint32
	SrcX        uint32
	SrcY        uint32
	SrcW        uint32
	SrcH        uint32
	OffsetX     uint32
	OffsetY     uint32
	Cols        uint32
	Rows        uint32
	HasCols     bool
	HasRows     bool
	Z           int32
	HasZ        bool
}

func useDirectHostPlacement(cmd kittyCmd) bool {
	return cmd.U == 0 && (cmd.C == 1 || cmd.X > 0 || cmd.Y > 0 || cmd.hasZ)
}

// GraphicsSnapshot is an immutable per-pane mapping from pane (ImageID, PlacementID)
// to 24-bit outer host image IDs, safe for lock-free reading during frame rendering.
type GraphicsSnapshot struct {
	placements map[GraphicsKey]uint32
}

// Lookup resolves a pane-local (imageID, placementID) pair to its outer host image ID.
func (s *GraphicsSnapshot) Lookup(imageID, placementID uint32) (uint32, bool) {
	if s == nil || len(s.placements) == 0 {
		return 0, false
	}
	h, ok := s.placements[GraphicsKey{ImageID: imageID, PlacementID: placementID}]
	return h, ok
}

// AppendHostDeleteSeq appends a scoped q=2 Kitty delete command for a single host image ID.
func AppendHostDeleteSeq(dst []byte, hostID uint32) []byte {
	if hostID == 0 {
		return dst
	}
	dst = append(dst, "\x1b_Ga=d,d=I,i="...)
	dst = strconv.AppendUint(dst, uint64(hostID), 10)
	dst = append(dst, ",q=2\x1b\\"...)
	return dst
}

// AppendHostDirectPlacementDeleteSeq appends a q=2 lowercase placement delete targeting
// a specific (hostID, placementID) pair without freeing the host image data.
// Maps placementID==0 to SyntheticDefaultHostPlacementID so it matches AppendHostDirectPutSeq.
func AppendHostDirectPlacementDeleteSeq(dst []byte, hostID, placementID uint32) []byte {
	if hostID == 0 {
		return dst
	}
	hostP := placementID
	if hostP == 0 {
		hostP = SyntheticDefaultHostPlacementID
	}
	dst = append(dst, "\x1b_Ga=d,d=i,i="...)
	dst = strconv.AppendUint(dst, uint64(hostID), 10)
	dst = append(dst, ",p="...)
	dst = strconv.AppendUint(dst, uint64(hostP), 10)
	dst = append(dst, ",q=2\x1b\\"...)
	return dst
}

// AppendHostDirectPutSeq appends a CUP cursor move + q=2 direct Kitty a=p command at
// 0-based outer host cell (screenX, screenY) with C=1, a guaranteed non-zero p=
// (mapping p==0 to SyntheticDefaultHostPlacementID so re-placing replaces in-place
// with zero ghost copies), optional sub-cell offsets (X, Y), source crop (x, y, w, h),
// cell sizing (c, r), and z-index.
func AppendHostDirectPutSeq(dst []byte, screenX, screenY int, hostID, placementID, srcX, srcY, srcW, srcH, offX, offY, cols, rows uint32, hasCols, hasRows bool, z int32, hasZ bool) []byte {
	if hostID == 0 || screenX < 0 || screenY < 0 {
		return dst
	}
	hostP := placementID
	if hostP == 0 {
		hostP = SyntheticDefaultHostPlacementID
	}
	dst = append(dst, "\x1b["...)
	dst = strconv.AppendInt(dst, int64(screenY+1), 10)
	dst = append(dst, ';')
	dst = strconv.AppendInt(dst, int64(screenX+1), 10)
	dst = append(dst, 'H')
	dst = append(dst, "\x1b_Ga=p,i="...)
	dst = strconv.AppendUint(dst, uint64(hostID), 10)
	dst = append(dst, ",p="...)
	dst = strconv.AppendUint(dst, uint64(hostP), 10)
	dst = append(dst, ",C=1"...)
	if offX > 0 {
		dst = append(dst, ",X="...)
		dst = strconv.AppendUint(dst, uint64(offX), 10)
	}
	if offY > 0 {
		dst = append(dst, ",Y="...)
		dst = strconv.AppendUint(dst, uint64(offY), 10)
	}
	if srcX > 0 {
		dst = append(dst, ",x="...)
		dst = strconv.AppendUint(dst, uint64(srcX), 10)
	}
	if srcY > 0 {
		dst = append(dst, ",y="...)
		dst = strconv.AppendUint(dst, uint64(srcY), 10)
	}
	if srcW > 0 {
		dst = append(dst, ",w="...)
		dst = strconv.AppendUint(dst, uint64(srcW), 10)
	}
	if srcH > 0 {
		dst = append(dst, ",h="...)
		dst = strconv.AppendUint(dst, uint64(srcH), 10)
	}
	if hasCols && cols > 0 {
		dst = append(dst, ",c="...)
		dst = strconv.AppendUint(dst, uint64(cols), 10)
	}
	if hasRows && rows > 0 {
		dst = append(dst, ",r="...)
		dst = strconv.AppendUint(dst, uint64(rows), 10)
	}
	if hasZ {
		dst = append(dst, ",z="...)
		dst = strconv.AppendInt(dst, int64(z), 10)
	}
	dst = append(dst, ",q=2\x1b\\"...)
	return dst
}

// BuildHostDeleteSeq returns a scoped q=2 Kitty delete command for a single host image ID.
func BuildHostDeleteSeq(hostID uint32) []byte {
	return AppendHostDeleteSeq(make([]byte, 0, 32), hostID)
}

// AppendHostPlacementDeleteSeq appends a scoped q=2 lowercase d=i delete command that
// removes virtual placements for hostID while preserving its image data on the outer host.
func AppendHostPlacementDeleteSeq(dst []byte, hostID uint32) []byte {
	if hostID == 0 {
		return dst
	}
	dst = append(dst, "\x1b_Ga=d,d=i,i="...)
	dst = strconv.AppendUint(dst, uint64(hostID), 10)
	dst = append(dst, ",q=2\x1b\\"...)
	return dst
}

// BuildHostPlacementDeleteSeq returns a scoped q=2 lowercase d=i placement-only delete command.
func BuildHostPlacementDeleteSeq(hostID uint32) []byte {
	return AppendHostPlacementDeleteSeq(make([]byte, 0, 32), hostID)
}

type kittyCmd struct {
	action    byte
	hasAction bool
	medium    byte // 'd' (default), 'f', 't', 's'
	hasMedium bool
	format    uint32
	hasFormat bool
	compress  byte // 0 or 'z'
	more      uint32
	quiet     uint32
	i         uint32
	I         uint32
	p         uint32
	U         uint32
	C         uint32
	s         uint32
	v         uint32
	x         uint32
	y         uint32
	w         uint32
	h         uint32
	c         uint32
	hasC      bool
	r         uint32
	hasR      bool
	X         uint32
	Y         uint32
	S         uint32
	O         uint32
	z         int32
	hasZ      bool
	d         byte
}

type virtualPutSpec struct {
	cols        int
	rows        int
	includeCols bool
	includeRows bool
	x, y, w, h  uint32
}

type retainedAnonImage struct {
	hostID      uint32
	format      uint32
	compression byte
	pxW, pxH    uint32
	b64         []byte
	put         virtualPutSpec
}

type paneImageRecord struct {
	paneID        uint32
	imgNum        uint32
	primaryHostID uint32
	placedOnHost  bool
	primaryP      uint32
	format        uint32
	compression   byte
	pxW, pxH      uint32
	retainedB64   []byte
	placements    map[uint32]uint32         // placementID -> hostID
	virtualPuts   map[uint32]virtualPutSpec // placementID -> U=1 host put args for $EDITOR resume rehydration
}

type gfxStaging struct {
	cmd     kittyCmd
	buf     []byte
	seenPad bool
}

type pendingDirectPlacement struct {
	paneID       uint32
	placementID  uint32
	directKey    GraphicsKey
	cols         int
	rows         int
	noCursorMove bool
	cursorOnly   bool // when true, scroll/advance cursor without stamping U+10EEEE cells
}

type paneGraphics struct {
	enabled          bool
	shmEnabled       bool
	cellPxW          uint32
	cellPxH          uint32
	sink             GraphicsSink
	images           map[uint32]*paneImageRecord
	placements       map[GraphicsKey]uint32
	directPlacements map[GraphicsKey]DirectPlacement
	anonRetained     map[uint32]retainedAnonImage
	directGen        uint64
	lastByNumber     map[uint32]uint32
	nextAllocID      uint32
	nextSynthID      uint32
	staging          *gfxStaging
	stageBuf         []byte // reusable staging buffer across m=1..m=0 frames (up to maxReusableStageCap)
	abortedMore      bool
	cachedSnap       *GraphicsSnapshot

	// Pending direct placements collected during handleApcLocked and stamped
	// immediately after emu.Write finishes the APC ST (when parser is in GroundState).
	pendingDirect      []pendingDirectPlacement
	unfreezeAfterStamp bool

	// APC boundary tracking in applyToEmuLocked so direct a=T/a=p stamps and advances
	// the cursor synchronously before trailing text in the same Write() chunk.
	inAPCG      bool
	apcStartPos int // 0=none, 1=saw ESC, 2=saw ESC_
	apcEscSeen  bool
}

func newPaneGraphics(cellPxW, cellPxH uint32, sink GraphicsSink) *paneGraphics {
	if cellPxW == 0 {
		cellPxW = defaultCellPxW
	}
	if cellPxH == 0 {
		cellPxH = defaultCellPxH
	}
	return &paneGraphics{
		enabled:          true,
		cellPxW:          cellPxW,
		cellPxH:          cellPxH,
		sink:             sink,
		images:           make(map[uint32]*paneImageRecord),
		placements:       make(map[GraphicsKey]uint32),
		directPlacements: make(map[GraphicsKey]DirectPlacement),
		anonRetained:     make(map[uint32]retainedAnonImage),
		lastByNumber:     make(map[uint32]uint32),
	}
}

// SetGraphicsConfig enables or disables Kitty Graphics Protocol handling on this PaneVT.
// When disabling, all owned host image IDs are unmapped and returned as scoped d=I deletes.
func (p *PaneVT) SetGraphicsConfig(enabled bool, cellPxW, cellPxH uint32, sink GraphicsSink) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if cellPxW == 0 {
		cellPxW = defaultCellPxW
	}
	if cellPxH == 0 {
		cellPxH = defaultCellPxH
	}
	if !enabled {
		if p.gfx != nil {
			p.clearAllGraphicsLocked()
			p.gfx.enabled = false
			p.gfx.shmEnabled = false
			p.gfx.sink = nil
			p.gfx.staging = nil
			p.gfx.stageBuf = nil
			p.gfx.abortedMore = false
			p.gfx.pendingDirect = nil
			p.gfx.unfreezeAfterStamp = false
			p.gfx.inAPCG = false
			p.gfx.apcStartPos = 0
			p.gfx.apcEscSeen = false
		}
		p.gfxActiveAtomic.Store(false)
		p.gfxUploadDeadlineNs.Store(0)
		return
	}
	if p.gfx == nil {
		p.gfx = newPaneGraphics(cellPxW, cellPxH, sink)
	} else {
		p.gfx.enabled = true
		p.gfx.cellPxW = cellPxW
		p.gfx.cellPxH = cellPxH
		if sink != nil {
			p.gfx.sink = sink
		}
	}
}

// SetGraphicsShmEnabled enables or disables confined local POSIX shared-memory (t=s)
// passthrough on this PaneVT (requires local pane + verified host t=s support).
func (p *PaneVT) SetGraphicsShmEnabled(enabled bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.gfx == nil {
		return
	}
	p.gfx.shmEnabled = enabled && p.gfx.enabled && LocalShmSupported()
}

// SetGraphicsReplyHandler installs a dedicated callback for Kitty Graphics (APC G) client
// replies, delivered right after PaneVT.Write releases p.mu (bypassing cvt's drained InputPipe).
func (p *PaneVT) SetGraphicsReplyHandler(fn func([]byte)) {
	p.replyMu.Lock()
	p.onGfxReply = fn
	p.replyMu.Unlock()
}

// SetCellPixels updates the outer terminal cell pixel size used to size direct a=T/a=p placements.
func (p *PaneVT) SetCellPixels(w, h uint32) {
	if w == 0 || h == 0 {
		return
	}
	p.mu.Lock()
	if p.gfx != nil {
		p.gfx.cellPxW = w
		p.gfx.cellPxH = h
	}
	p.mu.Unlock()
}

// HasGraphicsImages reports whether this pane currently owns any active Kitty graphics images (lock-free).
func (p *PaneVT) HasGraphicsImages() bool {
	return p.gfxActiveAtomic.Load()
}

// GraphicsUploadInFlight reports whether this pane is mid-stream in a chunked m=1 upload (lock-free),
// bounded by a short stall ceiling so an aborted upload (e.g. Ctrl-C) never wedges flushing.
func (p *PaneVT) GraphicsUploadInFlight() bool {
	deadline := p.gfxUploadDeadlineNs.Load()
	return deadline > 0 && time.Now().UnixNano() < deadline
}

// DirectPlacementsSnapshot returns a snapshot slice of this pane's active direct host
// placements on the currently active screen (main or alt), returning nil with zero
// allocations when none are active.
func (p *PaneVT) DirectPlacementsSnapshot() []DirectPlacement {
	if !p.gfxActiveAtomic.Load() {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.gfx
	if g == nil || !g.enabled || len(g.directPlacements) == 0 {
		return nil
	}
	alt := p.emu.Emulator.IsAltScreen()
	var out []DirectPlacement
	for _, dp := range g.directPlacements {
		if dp.AltScreen != alt {
			continue
		}
		if out == nil {
			out = make([]DirectPlacement, 0, len(g.directPlacements))
		}
		out = append(out, dp)
	}
	return out
}

// syncAltDirectActiveLocked updates wrapTracker.altDirectActive so alt-screen
// hot paths (CursorPosition, CSI cursor moves, scroll handlers) pay zero overhead
// when no alt-screen direct placements exist.
func (p *PaneVT) syncAltDirectActiveLocked() {
	if p.wt == nil {
		return
	}
	active := false
	if p.gfx != nil && p.gfx.enabled {
		for _, dp := range p.gfx.directPlacements {
			if dp.AltScreen {
				active = true
				break
			}
		}
	}
	p.wt.setAltDirectActive(active)
}

// clearDirectPlacementsForScreenLocked clears direct placements belonging to the given
// screen (main or alt) — called on alt-screen enter/exit (?1049/?1047/?47) and ED 2 (CSI 2 J).
func (p *PaneVT) clearDirectPlacementsForScreenLocked(alt bool) {
	if p.inReplacementPaint {
		return
	}
	g := p.gfx
	if g == nil || len(g.directPlacements) == 0 {
		return
	}
	var freeHostIDs []uint32
	removed := false
	for k, dp := range g.directPlacements {
		if dp.AltScreen != alt {
			continue
		}
		delete(g.directPlacements, k)
		removed = true
		if k.PlacementID == SyntheticAnonymousPlacementID {
			if dp.HostID != 0 {
				freeHostIDs = append(freeHostIDs, dp.HostID)
			}
		} else if rec := g.images[k.ImageID]; rec != nil {
			delete(rec.placements, k.PlacementID)
			if len(rec.placements) == 0 {
				rec.placedOnHost = false
			}
		}
	}
	if !removed {
		return
	}
	if g.sink != nil {
		for _, hid := range freeHostIDs {
			g.sink.EnqueueGraphics(HostGraphicBatch{
				Kind:    HostGraphicDelete,
				HostID:  hid,
				Payload: BuildHostDeleteSeq(hid),
			})
		}
	}
	p.gfxActiveAtomic.Store(len(g.placements) > 0 || len(g.directPlacements) > 0)
	p.syncAltDirectActiveLocked()
}

// shiftDirectPlacementsInRegionLocked shifts direct placements on the given screen inside
// the active scroll region [top, bot) (and [left, right) when narrow DECSLRM margins are set)
// by -delta rows (delta > 0 scrolls up, delta < 0 scrolls down), dropping any placement that
// leaves [top, bot).
func (p *PaneVT) shiftDirectPlacementsInRegionLocked(top, bot, left, right, delta int, alt bool) {
	if p.inReplacementPaint {
		return
	}
	g := p.gfx
	if g == nil || delta == 0 || top >= bot || len(g.directPlacements) == 0 {
		return
	}
	w := p.emu.Emulator.Width()
	narrow := left > 0 || (w > 0 && right < w)
	var freeHostIDs []uint32
	for k, dp := range g.directPlacements {
		if dp.AltScreen != alt {
			continue
		}
		if dp.PaneRow < top || dp.PaneRow >= bot {
			continue
		}
		if narrow && (dp.PaneCol < left || dp.PaneCol >= right) {
			continue
		}
		dp.PaneRow -= delta
		if dp.PaneRow < top || dp.PaneRow >= bot {
			delete(g.directPlacements, k)
			if k.PlacementID == SyntheticAnonymousPlacementID {
				if dp.HostID != 0 {
					freeHostIDs = append(freeHostIDs, dp.HostID)
				}
			} else if rec := g.images[k.ImageID]; rec != nil {
				delete(rec.placements, k.PlacementID)
				if len(rec.placements) == 0 {
					rec.placedOnHost = false
				}
			}
			continue
		}
		g.directGen++
		dp.Gen = g.directGen
		g.directPlacements[k] = dp
	}
	if g.sink != nil {
		for _, hid := range freeHostIDs {
			g.sink.EnqueueGraphics(HostGraphicBatch{
				Kind:    HostGraphicDelete,
				HostID:  hid,
				Payload: BuildHostDeleteSeq(hid),
			})
		}
	}
	p.gfxActiveAtomic.Store(len(g.placements) > 0 || len(g.directPlacements) > 0)
	p.syncAltDirectActiveLocked()
}

// EvictHostGraphicsID removes any pane placement/image referencing hostID (called on LRU eviction)
// and bumps renderGen so PaneRenderCache immediately re-renders evicted cells as blank.
func (p *PaneVT) EvictHostGraphicsID(hostID uint32) bool {
	if hostID == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.gfx
	if g == nil || (len(g.placements) == 0 && len(g.directPlacements) == 0 && len(g.images) == 0) {
		return false
	}
	removed := false
	for k, h := range g.placements {
		if h == hostID {
			delete(g.placements, k)
			if k.PlacementID == SyntheticAnonymousPlacementID {
				delete(g.anonRetained, k.ImageID)
			}
			removed = true
		}
	}
	for k, dp := range g.directPlacements {
		if dp.HostID == hostID {
			delete(g.directPlacements, k)
			removed = true
		}
	}
	for paneID, rec := range g.images {
		for pID, h := range rec.placements {
			if h == hostID {
				delete(rec.placements, pID)
				delete(rec.virtualPuts, pID)
				removed = true
			}
		}
		if rec.primaryHostID == hostID {
			rec.primaryHostID = 0
			rec.placedOnHost = false
			rec.retainedB64 = nil
			removed = true
		}
		if len(rec.placements) == 0 && rec.primaryHostID == 0 {
			delete(g.images, paneID)
			if rec.imgNum > 0 && g.lastByNumber[rec.imgNum] == paneID {
				delete(g.lastByNumber, rec.imgNum)
			}
		}
	}
	if removed {
		p.rebuildGraphicsSnapshotLocked()
		p.renderGen.Add(1)
	}
	return removed
}

func (p *PaneVT) rebuildGraphicsSnapshotLocked() {
	p.syncAltDirectActiveLocked()
	g := p.gfx
	if g == nil {
		p.gfxActiveAtomic.Store(false)
		return
	}
	hasDirect := len(g.directPlacements) > 0
	if len(g.placements) == 0 {
		g.cachedSnap = nil
		p.gfxActiveAtomic.Store(hasDirect)
		return
	}
	cp := make(map[GraphicsKey]uint32, len(g.placements))
	for k, v := range g.placements {
		cp[k] = v
	}
	g.cachedSnap = &GraphicsSnapshot{placements: cp}
	p.gfxActiveAtomic.Store(true)
}

func (g *paneGraphics) clearStaging() {
	if g.staging != nil {
		if cap(g.staging.buf) <= maxReusableStageCap {
			g.stageBuf = g.staging.buf[:0]
		} else {
			g.stageBuf = nil
		}
		g.staging = nil
	}
}

func (g *paneGraphics) acquireStageBuf(initialLen int) []byte {
	if cap(g.stageBuf) >= initialLen && cap(g.stageBuf) <= maxReusableStageCap {
		buf := g.stageBuf[:initialLen]
		g.stageBuf = nil
		return buf
	}
	g.stageBuf = nil
	return make([]byte, initialLen)
}

// RehydrateHostGraphics re-uploads retained inline static images (<=512 KiB) to the outer
// host after an alt-screen suspend/resume (e.g. $EDITOR) cleared the host terminal's image
// store, and cleanly evicts any non-retained images (e.g. t=s or >512 KiB frames) so stale
// U+10EEEE cells degrade to spaces instead of referencing missing host IDs (fixes r65g L1).
// Returns true if any non-retained images were evicted and the pane cache should drop.
func (p *PaneVT) RehydrateHostGraphics() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.gfx
	if g == nil || !g.enabled || g.sink == nil {
		return false
	}
	if len(g.images) == 0 && len(g.placements) == 0 && len(g.directPlacements) == 0 {
		return false
	}
	evicted := false
	reuploaded := make(map[uint32]bool)

	dropRecord := func(paneID uint32, rec *paneImageRecord) {
		for pID := range rec.placements {
			delete(g.placements, GraphicsKey{ImageID: paneID, PlacementID: pID})
			delete(g.directPlacements, GraphicsKey{ImageID: paneID, PlacementID: pID})
		}
		delete(g.images, paneID)
		if rec.imgNum > 0 && g.lastByNumber[rec.imgNum] == paneID {
			delete(g.lastByNumber, rec.imgNum)
		}
		evicted = true
	}

	for paneID, rec := range g.images {
		if len(rec.retainedB64) == 0 || rec.primaryHostID == 0 {
			dropRecord(paneID, rec)
			continue
		}
		// Always ensure primaryHostID is uploaded to the host first so subsequent a=p/a=f
		// and direct placements reference a live host image.
		primarySeq := appendHostTransmitChunks(nil, rec.primaryHostID, rec.format, rec.pxW, rec.pxH, 'd', 0, 0, rec.compression, rec.retainedB64)
		if !g.sink.EnqueueGraphics(HostGraphicBatch{
			Kind:          HostGraphicTransmit,
			HostID:        rec.primaryHostID,
			ReplacesImage: true,
			Payload:       primarySeq,
		}) {
			dropRecord(paneID, rec)
			continue
		}
		reuploaded[rec.primaryHostID] = true

		for pID, hostID := range rec.placements {
			if hostID == 0 {
				continue
			}
			key := GraphicsKey{ImageID: paneID, PlacementID: pID}
			var seq []byte
			needsUpload := !reuploaded[hostID]
			if needsUpload {
				seq = appendHostTransmitChunks(seq, hostID, rec.format, rec.pxW, rec.pxH, 'd', 0, 0, rec.compression, rec.retainedB64)
			}
			if _, isVirt := g.placements[key]; isVirt {
				vp := rec.virtualPuts[pID]
				seq = appendHostVirtualPut(seq, hostID, vp.cols, vp.rows, vp.includeCols, vp.includeRows, vp.x, vp.y, vp.w, vp.h)
			}
			if len(seq) > 0 {
				if !g.sink.EnqueueGraphics(HostGraphicBatch{
					Kind:          HostGraphicTransmit,
					HostID:        hostID,
					ReplacesImage: needsUpload,
					Payload:       seq,
				}) {
					delete(rec.placements, pID)
					delete(rec.virtualPuts, pID)
					delete(g.placements, key)
					delete(g.directPlacements, key)
					evicted = true
					continue
				}
				if needsUpload {
					reuploaded[hostID] = true
				}
			}
			if dp, isDirect := g.directPlacements[key]; isDirect {
				g.directGen++
				dp.Gen = g.directGen
				g.directPlacements[key] = dp
			}
		}
	}

	// Rehydrate retained anonymous U=1/C=0 images; drop non-retained anonymous images.
	for k := range g.placements {
		if k.PlacementID != SyntheticAnonymousPlacementID {
			continue
		}
		anon, ok := g.anonRetained[k.ImageID]
		if !ok || len(anon.b64) == 0 || anon.hostID == 0 {
			delete(g.placements, k)
			delete(g.anonRetained, k.ImageID)
			evicted = true
			continue
		}
		var seq []byte
		seq = appendHostTransmitChunks(seq, anon.hostID, anon.format, anon.pxW, anon.pxH, 'd', 0, 0, anon.compression, anon.b64)
		seq = appendHostVirtualPut(seq, anon.hostID, anon.put.cols, anon.put.rows, anon.put.includeCols, anon.put.includeRows, anon.put.x, anon.put.y, anon.put.w, anon.put.h)
		if !g.sink.EnqueueGraphics(HostGraphicBatch{
			Kind:          HostGraphicTransmit,
			HostID:        anon.hostID,
			ReplacesImage: true,
			Payload:       seq,
		}) {
			delete(g.placements, k)
			delete(g.anonRetained, k.ImageID)
			evicted = true
		}
	}
	for k := range g.directPlacements {
		if k.PlacementID == SyntheticAnonymousPlacementID {
			delete(g.directPlacements, k)
			evicted = true
		}
	}

	p.rebuildGraphicsSnapshotLocked()
	if evicted {
		p.renderGen.Add(1)
	}
	return evicted
}

func (p *PaneVT) clearAllGraphicsLocked() {
	g := p.gfx
	if g == nil {
		return
	}
	g.clearStaging()
	g.stageBuf = nil
	p.gfxUploadDeadlineNs.Store(0)
	g.abortedMore = false
	g.pendingDirect = nil
	g.unfreezeAfterStamp = false

	hostIDs := collectUniqueHostIDs(g)
	clear(g.images)
	clear(g.placements)
	clear(g.directPlacements)
	clear(g.anonRetained)
	clear(g.lastByNumber)
	hadAny := len(hostIDs) > 0 || g.cachedSnap != nil
	g.cachedSnap = nil
	p.gfxActiveAtomic.Store(false)
	p.syncAltDirectActiveLocked()

	if len(hostIDs) > 0 && g.sink != nil {
		for _, hid := range hostIDs {
			g.sink.EnqueueGraphics(HostGraphicBatch{
				Kind:    HostGraphicDelete,
				HostID:  hid,
				Payload: BuildHostDeleteSeq(hid),
			})
		}
	}
	if hadAny {
		p.renderGen.Add(1)
	}
}

func collectUniqueHostIDs(g *paneGraphics) []uint32 {
	if g == nil || (len(g.placements) == 0 && len(g.directPlacements) == 0 && len(g.images) == 0) {
		return nil
	}
	seen := make(map[uint32]struct{}, len(g.placements)+len(g.directPlacements)+len(g.images))
	out := make([]uint32, 0, len(g.placements)+len(g.directPlacements)+len(g.images))
	add := func(h uint32) {
		if h == 0 {
			return
		}
		if _, ok := seen[h]; !ok {
			seen[h] = struct{}{}
			out = append(out, h)
		}
	}
	for _, h := range g.placements {
		add(h)
	}
	for _, dp := range g.directPlacements {
		add(dp.HostID)
	}
	for _, rec := range g.images {
		add(rec.primaryHostID)
		for _, h := range rec.placements {
			add(h)
		}
	}
	return out
}

// handleRisLocked is registered on ESC c (RIS) and clears all pane graphics via scoped d=I deletes.
// Returns false so charm.land/cvt still performs its built-in fullReset().
// Note: replEndCarry is intentionally preserved here because WriteSyncStatus splits off trailing
// win32-toggle prefix bytes before calling feed(); WriteSyncStatus flushes replEndCarry once
// inReplacementPaint drops to false.
func (p *PaneVT) handleRisLocked() bool {
	p.inReplacementPaint = false
	p.replPaintStartAlt = false
	p.replPaintBytes = 0
	p.replStartMatch = 0
	if p.gfx != nil && p.gfx.enabled {
		p.clearAllGraphicsLocked()
	}
	return false
}

// handleApcLocked is invoked by charm.land/cvt under p.mu whenever an APC sequence completes.
func (p *PaneVT) handleApcLocked(data []byte) bool {
	if len(data) == 0 || data[0] != 'G' {
		return false
	}
	g := p.gfx
	if g == nil || !g.enabled {
		// Consume silently when disabled so herdr-core's DA1 fence signals unsupported.
		return true
	}
	// Reconcile any preceding scrollback pushes in-order before recording/mutating placements.
	if p.wt != nil {
		p.wt.syncScrollback()
	}

	// C4 guard: charm.land/cvt caps APC data at 4 MiB and silently drops overflow bytes.
	if len(data) >= cvtApcBufferCap {
		cmd := parseKittyHeader(data)
		g.clearStaging()
		p.gfxUploadDeadlineNs.Store(0)
		if cmd.more == 1 {
			g.abortedMore = true
		} else {
			g.abortedMore = false
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:payload truncated")
		return true
	}

	semi := bytes.IndexByte(data[1:], ';')
	var ctrl, payload []byte
	if semi >= 0 {
		ctrl = data[1 : 1+semi]
		payload = data[1+semi+1:]
	} else {
		ctrl = data[1:]
	}
	cmd := parseKittyControl(ctrl)

	// Drain remaining chunks of an already-aborted m=1 transfer until m=0.
	if g.abortedMore {
		if !cmd.hasAction {
			if cmd.more == 0 {
				g.abortedMore = false
			}
			return true
		}
		// New explicit action supersedes aborted stream.
		g.abortedMore = false
	}

	// Continuation of an active staged m=1 transfer. Per the Kitty spec, continuation
	// chunks carry only m (and optionally q); any new command/image/geometry key drops
	// stale staging (e.g. after Ctrl-C mid-upload) and starts the new command cleanly.
	if g.staging != nil {
		if isKittyContinuationChunk(cmd) {
			p.handleStagedChunkLocked(cmd, payload)
			return true
		}
		g.clearStaging()
		p.gfxUploadDeadlineNs.Store(0)
	}

	action := cmd.action
	if !cmd.hasAction {
		action = 't'
	}

	switch action {
	case 'q':
		p.handleGfxQueryLocked(cmd, payload)
	case 't', 'T':
		p.handleGfxTransmitStartLocked(action, cmd, payload)
	case 'p':
		p.handleGfxPutLocked(cmd)
	case 'f':
		p.handleGfxFrameStartLocked(cmd, payload)
	case 'd':
		p.handleGfxDeleteLocked(cmd)
	default:
		// Animation control (a=a) or unsupported actions: safely ignore in Milestone 1.
	}
	return true
}

func parseKittyHeader(data []byte) kittyCmd {
	if len(data) <= 1 {
		return kittyCmd{}
	}
	limit := len(data)
	if limit > 512 {
		limit = 512
	}
	ctrl := data[1:limit]
	if semi := bytes.IndexByte(ctrl, ';'); semi >= 0 {
		ctrl = ctrl[:semi]
	}
	return parseKittyControl(ctrl)
}

func parseKittyControl(ctrl []byte) kittyCmd {
	var cmd kittyCmd
	cmd.medium = 'd'
	cmd.format = 32
	for len(ctrl) > 0 {
		var tok []byte
		if comma := bytes.IndexByte(ctrl, ','); comma >= 0 {
			tok = ctrl[:comma]
			ctrl = ctrl[comma+1:]
		} else {
			tok = ctrl
			ctrl = nil
		}
		if len(tok) < 3 || tok[1] != '=' {
			continue
		}
		k := tok[0]
		v := tok[2:]
		switch k {
		case 'a':
			cmd.action = v[0]
			cmd.hasAction = true
		case 't':
			cmd.medium = v[0]
			cmd.hasMedium = true
		case 'o':
			cmd.compress = v[0]
		case 'd':
			cmd.d = v[0]
		case 'f':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.format = n
				cmd.hasFormat = true
			}
		case 'm':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.more = n
			}
		case 'q':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.quiet = n
			}
		case 'i':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.i = n
			}
		case 'I':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.I = n
			}
		case 'p':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.p = n
			}
		case 'U':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.U = n
			}
		case 'C':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.C = n
			}
		case 's':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.s = n
			}
		case 'v':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.v = n
			}
		case 'x':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.x = n
			}
		case 'y':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.y = n
			}
		case 'w':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.w = n
			}
		case 'h':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.h = n
			}
		case 'c':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.c = n
				cmd.hasC = true
			}
		case 'r':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.r = n
				cmd.hasR = true
			}
		case 'X':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.X = n
			}
		case 'Y':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.Y = n
			}
		case 'S':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.S = n
			}
		case 'O':
			if n, ok := parseUint32Bytes(v); ok {
				cmd.O = n
			}
		case 'z':
			if n, ok := parseInt32Bytes(v); ok {
				cmd.z = n
				cmd.hasZ = true
			}
		}
	}
	return cmd
}

// isKittyContinuationChunk reports whether cmd is a valid Kitty m=1/m=0 continuation
// chunk (carrying only m and optionally q, with no new command/image/geometry keys).
func isKittyContinuationChunk(cmd kittyCmd) bool {
	return !cmd.hasAction &&
		!cmd.hasMedium &&
		!cmd.hasFormat &&
		cmd.compress == 0 &&
		cmd.i == 0 &&
		cmd.I == 0 &&
		cmd.p == 0 &&
		cmd.s == 0 &&
		cmd.v == 0 &&
		cmd.x == 0 &&
		cmd.y == 0 &&
		cmd.w == 0 &&
		cmd.h == 0 &&
		!cmd.hasC &&
		!cmd.hasR &&
		cmd.U == 0 &&
		cmd.C == 0 &&
		cmd.S == 0 &&
		cmd.O == 0 &&
		cmd.d == 0
}

func parseUint32Bytes(b []byte) (uint32, bool) {
	if len(b) == 0 || len(b) > 10 {
		return 0, false
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
		if n > math.MaxUint32 {
			return 0, false
		}
	}
	return uint32(n), true
}

func parseInt32Bytes(b []byte) (int32, bool) {
	if len(b) == 0 || len(b) > 11 {
		return 0, false
	}
	neg := false
	if b[0] == '-' {
		neg = true
		b = b[1:]
		if len(b) == 0 {
			return 0, false
		}
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
		if neg {
			if n > uint64(math.MaxInt32)+1 {
				return 0, false
			}
		} else if n > math.MaxInt32 {
			return 0, false
		}
	}
	if neg {
		if n == uint64(math.MaxInt32)+1 {
			return math.MinInt32, true
		}
		return -int32(n), true
	}
	return int32(n), true
}

func validateBase64Chunk(b []byte, seenPad bool) (nextSeenPad bool, ok bool) {
	padCount := 0
	for _, c := range b {
		kind := b64ValidLUT[c]
		if kind == 1 {
			if seenPad {
				return true, false
			}
			continue
		}
		if kind == 2 {
			seenPad = true
			padCount++
			if padCount > 2 {
				return true, false
			}
			continue
		}
		return seenPad, false
	}
	return seenPad, true
}

func (p *PaneVT) emitGfxReplyLocked(paneID, imgNum, placementID, q uint32, errMsg string) {
	// Strict Kitty reply rule: never emit any reply when BOTH i == 0 and I == 0.
	if paneID == 0 && imgNum == 0 {
		return
	}
	if errMsg == "" {
		if q >= 1 {
			return
		}
	} else if q >= 2 {
		return
	}

	var buf []byte
	buf = append(buf, "\x1b_G"...)
	wroteKey := false
	if paneID > 0 {
		buf = append(buf, "i="...)
		buf = strconv.AppendUint(buf, uint64(paneID), 10)
		wroteKey = true
	}
	if imgNum > 0 {
		if wroteKey {
			buf = append(buf, ',')
		}
		buf = append(buf, "I="...)
		buf = strconv.AppendUint(buf, uint64(imgNum), 10)
		wroteKey = true
	}
	if placementID > 0 {
		if wroteKey {
			buf = append(buf, ',')
		}
		buf = append(buf, "p="...)
		buf = strconv.AppendUint(buf, uint64(placementID), 10)
	}
	buf = append(buf, ';')
	if errMsg == "" {
		buf = append(buf, "OK"...)
	} else {
		buf = append(buf, errMsg...)
	}
	buf = append(buf, '\x1b', '\\')
	p.pendingGfxReplies = append(p.pendingGfxReplies, buf)
}

func (p *PaneVT) handleGfxQueryLocked(cmd kittyCmd, payload []byte) {
	g := p.gfx
	if cmd.medium == 's' {
		if g == nil || !g.shmEnabled || !LocalShmSupported() {
			p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOTSUP:only direct transmission supported")
			return
		}
		base, err := ValidateLocalShmB64(payload)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOENT:shared memory object not found")
			} else {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid shared memory object")
			}
			return
		}
		// Per Kitty spec, t=s queries open and unlink the probe shared-memory object.
		CleanupDroppedShm(base)
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "")
		return
	}
	if cmd.medium != 'd' {
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOTSUP:only direct transmission supported")
		return
	}
	if _, ok := validateBase64Chunk(payload, false); !ok || len(payload)%4 != 0 {
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid base64 payload")
		return
	}
	p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "")
}

func (p *PaneVT) mediumAllowedLocked(medium byte) bool {
	if medium == 'd' {
		return true
	}
	return medium == 's' && p.gfx != nil && p.gfx.shmEnabled && LocalShmSupported()
}

func (p *PaneVT) handleGfxTransmitStartLocked(action byte, cmd kittyCmd, payload []byte) {
	g := p.gfx
	cmd.action = action
	if !p.mediumAllowedLocked(cmd.medium) {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOTSUP:only direct transmission supported")
		return
	}
	seenPad, ok := validateBase64Chunk(payload, false)
	if !ok {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid base64 payload")
		return
	}
	if len(payload) > maxInFlightImageBytes {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:payload too large")
		return
	}
	if cmd.more == 1 {
		buf := g.acquireStageBuf(len(payload))
		copy(buf, payload)
		g.staging = &gfxStaging{
			cmd:     cmd,
			buf:     buf,
			seenPad: seenPad,
		}
		p.gfxUploadDeadlineNs.Store(time.Now().Add(2 * time.Second).UnixNano())
		// Never reply on intermediate m=1 chunks.
		return
	}
	if cmd.medium == 'd' && len(payload)%4 != 0 {
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid base64 length")
		return
	}
	p.commitTransmitLocked(cmd, payload)
}

func (p *PaneVT) handleGfxFrameStartLocked(cmd kittyCmd, payload []byte) {
	g := p.gfx
	cmd.action = 'f'
	if !p.mediumAllowedLocked(cmd.medium) {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOTSUP:only direct transmission supported")
		return
	}
	seenPad, ok := validateBase64Chunk(payload, false)
	if !ok {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid base64 payload")
		return
	}
	if len(payload) > maxInFlightImageBytes {
		if cmd.more == 1 {
			g.abortedMore = true
		}
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:payload too large")
		return
	}
	if cmd.more == 1 {
		buf := g.acquireStageBuf(len(payload))
		copy(buf, payload)
		g.staging = &gfxStaging{
			cmd:     cmd,
			buf:     buf,
			seenPad: seenPad,
		}
		p.gfxUploadDeadlineNs.Store(time.Now().Add(2 * time.Second).UnixNano())
		return
	}
	if cmd.medium == 'd' && len(payload)%4 != 0 {
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid base64 length")
		return
	}
	p.commitFrameLocked(cmd, payload)
}

func (p *PaneVT) handleStagedChunkLocked(cmd kittyCmd, payload []byte) {
	g := p.gfx
	st := g.staging
	seenPad, ok := validateBase64Chunk(payload, st.seenPad)
	if !ok || len(st.buf)+len(payload) > maxInFlightImageBytes {
		origCmd := st.cmd
		g.clearStaging()
		p.gfxUploadDeadlineNs.Store(0)
		if cmd.more == 1 {
			g.abortedMore = true
		}
		errMsg := "EINVAL:invalid base64 payload"
		if ok {
			errMsg = "EINVAL:payload too large"
		}
		p.emitGfxReplyLocked(origCmd.i, origCmd.I, origCmd.p, origCmd.quiet, errMsg)
		return
	}
	st.seenPad = seenPad
	st.buf = append(st.buf, payload...)
	if cmd.more == 1 {
		p.gfxUploadDeadlineNs.Store(time.Now().Add(2 * time.Second).UnixNano())
		return
	}
	origCmd := st.cmd
	fullPayload := st.buf
	g.staging = nil
	p.gfxUploadDeadlineNs.Store(0)
	defer func() {
		if cap(fullPayload) <= maxReusableStageCap {
			g.stageBuf = fullPayload[:0]
		}
	}()
	if origCmd.medium == 'd' && len(fullPayload)%4 != 0 {
		p.emitGfxReplyLocked(origCmd.i, origCmd.I, origCmd.p, origCmd.quiet, "EINVAL:invalid base64 length")
		return
	}
	if origCmd.action == 'f' {
		p.commitFrameLocked(origCmd, fullPayload)
		return
	}
	p.commitTransmitLocked(origCmd, fullPayload)
}

func (g *paneGraphics) allocPaneID() uint32 {
	for tries := 0; tries < 1<<20; tries++ {
		g.nextAllocID++
		if g.nextAllocID == 0 || g.nextAllocID > 0x00FFFFFF {
			g.nextAllocID = 1
		}
		if _, exists := g.images[g.nextAllocID]; !exists {
			return g.nextAllocID
		}
	}
	g.nextAllocID++
	if g.nextAllocID == 0 {
		g.nextAllocID = 1
	}
	return g.nextAllocID
}

func (g *paneGraphics) allocSynthID() uint32 {
	for tries := 0; tries < 1<<20; tries++ {
		g.nextSynthID++
		if g.nextSynthID == 0 || g.nextSynthID > 0x00FFFFFF {
			g.nextSynthID = 1
		}
		if _, exists := g.placements[GraphicsKey{ImageID: g.nextSynthID, PlacementID: SyntheticAnonymousPlacementID}]; !exists {
			return g.nextSynthID
		}
	}
	g.nextSynthID++
	if g.nextSynthID == 0 || g.nextSynthID > 0x00FFFFFF {
		g.nextSynthID = 1
	}
	return g.nextSynthID
}

func vputFromCmd(cmd kittyCmd, cols, rows int) virtualPutSpec {
	return virtualPutSpec{
		cols:        cols,
		rows:        rows,
		includeCols: cmd.hasC,
		includeRows: cmd.hasR,
		x:           cmd.x,
		y:           cmd.y,
		w:           cmd.w,
		h:           cmd.h,
	}
}

func (p *PaneVT) commitTransmitLocked(cmd kittyCmd, b64 []byte) {
	g := p.gfx
	if g.sink == nil {
		return
	}

	var shmBase string
	if cmd.medium == 's' {
		base, err := ValidateLocalShmB64(b64)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOENT:shared memory object not found")
			} else {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid shared memory object")
			}
			return
		}
		shmBase = base
	}

	anonymous := cmd.i == 0 && cmd.I == 0
	paneID := cmd.i
	placementID := cmd.p
	if anonymous {
		if cmd.action == 't' {
			// Anonymous transmit-only cannot be referenced later; still accept cleanly as no-op.
			CleanupDroppedShm(shmBase)
			return
		}
		paneID = g.allocSynthID()
		placementID = SyntheticAnonymousPlacementID
	} else if paneID == 0 && cmd.I > 0 {
		paneID = g.allocPaneID()
	}

	// When replacing an existing numbered paneID in place, reuse its live primaryHostID so
	// Ghostty/Kitty updates the image atomically in place with zero d=I delete flicker and
	// zero tcell cell-diff churn across U+10EEEE cells. Only delete extra cloned placements.
	var hostID uint32
	var oldHostIDs []uint32
	if !anonymous {
		if prev := g.images[paneID]; prev != nil {
			if prev.primaryHostID != 0 {
				hostID = prev.primaryHostID
			}
			seen := make(map[uint32]struct{}, len(prev.placements)+1)
			if hostID != 0 {
				seen[hostID] = struct{}{}
			}
			for _, h := range prev.placements {
				if h != 0 {
					if _, dup := seen[h]; !dup {
						seen[h] = struct{}{}
						oldHostIDs = append(oldHostIDs, h)
					}
				}
			}
		}
	}
	if hostID == 0 {
		hostID = g.sink.AllocHostID()
		if hostID == 0 {
			CleanupDroppedShm(shmBase)
			p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "ENOMEM:host image ID exhausted")
			return
		}
	}

	pxW, pxH := resolvePixelDims(cmd, b64, 0, 0)
	if shmBase != "" && (pxW == 0 || pxH == 0) && cmd.format == 100 && cmd.compress == 0 {
		if pw, ph, ok := PeekLocalShmPNGDimensions(shmBase, cmd.O); ok {
			pxW, pxH = pw, ph
		}
	}
	format := cmd.format
	if format == 0 {
		format = 32
	}

	// Build atomic host sequence: <=4096-byte q=2 a=t chunks [+ a=p,U=1] [+ superseded d=I deletes].
	estSize := len(b64) + (len(b64)/hostChunkSize+2)*48 + len(oldHostIDs)*32 + 64
	seq := make([]byte, 0, estSize)
	seq = appendHostTransmitChunks(seq, hostID, format, cmd.s, cmd.v, cmd.medium, cmd.S, cmd.O, cmd.compress, b64)

	var directPlacement *pendingDirectPlacement
	var vput virtualPutSpec
	directHost := cmd.action == 'T' && useDirectHostPlacement(cmd)
	if cmd.action == 'T' {
		if cmd.U == 1 {
			vput = vputFromCmd(cmd, int(min(cmd.c, math.MaxInt32)), int(min(cmd.r, math.MaxInt32)))
			seq = appendHostVirtualPut(seq, hostID, vput.cols, vput.rows, vput.includeCols, vput.includeRows, vput.x, vput.y, vput.w, vput.h)
		} else if directHost {
			if cmd.C != 1 {
				cols, rows := computePlacementCells(cmd, pxW, pxH, g.cellPxW, g.cellPxH)
				directPlacement = &pendingDirectPlacement{
					directKey:  GraphicsKey{ImageID: paneID, PlacementID: placementID},
					cols:       cols,
					rows:       rows,
					cursorOnly: true,
				}
			}
		} else {
			cols, rows := computePlacementCells(cmd, pxW, pxH, g.cellPxW, g.cellPxH)
			vput = vputFromCmd(cmd, cols, rows)
			// Crisp 1:1 pixel rule: include c,r on host a=p,U=1 ONLY when client passed c or r.
			seq = appendHostVirtualPut(seq, hostID, vput.cols, vput.rows, vput.includeCols, vput.includeRows, vput.x, vput.y, vput.w, vput.h)
			directPlacement = &pendingDirectPlacement{
				paneID:       paneID,
				placementID:  placementID,
				cols:         cols,
				rows:         rows,
				noCursorMove: cmd.C == 1,
			}
		}
	}

	for _, oldH := range oldHostIDs {
		seq = AppendHostDeleteSeq(seq, oldH)
	}

	// Enqueue atomic batch; if rejected under backpressure, do NOT mutate pane mapping.
	if !g.sink.EnqueueGraphics(HostGraphicBatch{
		Kind:          HostGraphicTransmit,
		HostID:        hostID,
		ReplacesImage: true,
		SupersededIDs: oldHostIDs,
		ShmName:       shmBase,
		Payload:       seq,
	}) {
		CleanupDroppedShm(shmBase)
		p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "ENOMEM:graphics queue full")
		return
	}

	// Commit pane state.
	mappingChanged := true
	if anonymous {
		if directHost {
			pos := p.emu.Emulator.CursorPosition()
			g.directGen++
			g.directPlacements[GraphicsKey{ImageID: paneID, PlacementID: SyntheticAnonymousPlacementID}] = DirectPlacement{
				PaneID:      paneID,
				PlacementID: 0,
				HostID:      hostID,
				Gen:         g.directGen,
				AltScreen:   p.emu.Emulator.IsAltScreen(),
				PaneCol:     max(pos.X, 0),
				PaneRow:     max(pos.Y, 0),
				PxW:         pxW,
				PxH:         pxH,
				SrcX:        cmd.x,
				SrcY:        cmd.y,
				SrcW:        cmd.w,
				SrcH:        cmd.h,
				OffsetX:     cmd.X,
				OffsetY:     cmd.Y,
				Cols:        cmd.c,
				Rows:        cmd.r,
				HasCols:     cmd.hasC,
				HasRows:     cmd.hasR,
				Z:           cmd.z,
				HasZ:        cmd.hasZ,
			}
			p.gfxActiveAtomic.Store(true)
			p.syncAltDirectActiveLocked()
			mappingChanged = false
		} else {
			g.placements[GraphicsKey{ImageID: paneID, PlacementID: SyntheticAnonymousPlacementID}] = hostID
			if cmd.medium == 'd' && len(b64) <= maxRetainedTransmitBytes {
				cp := make([]byte, len(b64))
				copy(cp, b64)
				g.anonRetained[paneID] = retainedAnonImage{
					hostID:      hostID,
					format:      format,
					compression: cmd.compress,
					pxW:         cmd.s,
					pxH:         cmd.v,
					b64:         cp,
					put:         vput,
				}
			}
		}
	} else {
		// Check whether this is a pure in-place hostID reuse on the exact same placement
		// (e.g. 60fps terminal-browser updates on i=1) so PaneRenderCache stays warm!
		prev := g.images[paneID]
		if prev != nil && cmd.action == 'T' && len(oldHostIDs) == 0 && prev.placedOnHost &&
			prev.placements[placementID] == hostID && len(prev.placements) == 1 {
			mappingChanged = false
		}
		// Remove superseded placements for paneID.
		if prev != nil {
			for pID := range prev.placements {
				delete(g.placements, GraphicsKey{ImageID: paneID, PlacementID: pID})
				delete(g.directPlacements, GraphicsKey{ImageID: paneID, PlacementID: pID})
			}
		}
		// Retain inline t=d transmit bytes (<=512 KiB) for explicit a=t, virtual U=1, and
		// static C=0 shell images so multi-placement clones and $EDITOR suspend/resume
		// rehydration work seamlessly; skip the 512 KiB copy on direct C=1 streaming frames,
		// and never retain t=s names (the host unlinks shm on read).
		var retained []byte
		if cmd.medium == 'd' && !directHost && len(b64) <= maxRetainedTransmitBytes {
			retained = make([]byte, len(b64))
			copy(retained, b64)
		}
		rec := &paneImageRecord{
			paneID:        paneID,
			imgNum:        cmd.I,
			primaryHostID: hostID,
			format:        format,
			compression:   cmd.compress,
			pxW:           pxW,
			pxH:           pxH,
			retainedB64:   retained,
			placements:    make(map[uint32]uint32, 2),
			virtualPuts:   make(map[uint32]virtualPutSpec, 2),
		}
		if cmd.action == 'T' {
			rec.placedOnHost = true
			rec.primaryP = placementID
			rec.placements[placementID] = hostID
			if directHost {
				pos := p.emu.Emulator.CursorPosition()
				g.directGen++
				g.directPlacements[GraphicsKey{ImageID: paneID, PlacementID: placementID}] = DirectPlacement{
					PaneID:      paneID,
					PlacementID: placementID,
					HostID:      hostID,
					Gen:         g.directGen,
					AltScreen:   p.emu.Emulator.IsAltScreen(),
					PaneCol:     max(pos.X, 0),
					PaneRow:     max(pos.Y, 0),
					PxW:         pxW,
					PxH:         pxH,
					SrcX:        cmd.x,
					SrcY:        cmd.y,
					SrcW:        cmd.w,
					SrcH:        cmd.h,
					OffsetX:     cmd.X,
					OffsetY:     cmd.Y,
					Cols:        cmd.c,
					Rows:        cmd.r,
					HasCols:     cmd.hasC,
					HasRows:     cmd.hasR,
					Z:           cmd.z,
					HasZ:        cmd.hasZ,
				}
				p.gfxActiveAtomic.Store(true)
				p.syncAltDirectActiveLocked()
				if prev == nil && len(g.placements) == 0 {
					mappingChanged = false
				}
			} else {
				rec.virtualPuts[placementID] = vput
				g.placements[GraphicsKey{ImageID: paneID, PlacementID: placementID}] = hostID
			}
		}
		g.images[paneID] = rec
		if cmd.I > 0 {
			g.lastByNumber[cmd.I] = paneID
		}
	}

	if directPlacement != nil {
		g.pendingDirect = append(g.pendingDirect, *directPlacement)
		if p.freezeActive && !p.syncActive && !p.freezeFromResize {
			g.unfreezeAfterStamp = true
		}
	} else if directHost && p.freezeActive && !p.syncActive && !p.freezeFromResize {
		p.clearFreezeLocked()
	}
	if mappingChanged {
		p.rebuildGraphicsSnapshotLocked()
		if !p.freezeActive {
			p.renderGen.Add(1)
		}
	}

	if !anonymous {
		p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "")
	}
}

func (p *PaneVT) handleGfxPutLocked(cmd kittyCmd) {
	g := p.gfx
	if g.sink == nil {
		return
	}
	paneID := cmd.i
	if paneID == 0 && cmd.I > 0 {
		paneID = g.lastByNumber[cmd.I]
	}
	rec := g.images[paneID]
	if rec == nil || rec.primaryHostID == 0 {
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOENT:image not found")
		return
	}

	placementID := cmd.p
	if useDirectHostPlacement(cmd) {
		hostID := rec.primaryHostID
		pxW, pxH := resolvePixelDims(cmd, nil, rec.pxW, rec.pxH)
		pos := p.emu.Emulator.CursorPosition()
		g.directGen++
		g.directPlacements[GraphicsKey{ImageID: paneID, PlacementID: placementID}] = DirectPlacement{
			PaneID:      paneID,
			PlacementID: placementID,
			HostID:      hostID,
			Gen:         g.directGen,
			AltScreen:   p.emu.Emulator.IsAltScreen(),
			PaneCol:     max(pos.X, 0),
			PaneRow:     max(pos.Y, 0),
			PxW:         pxW,
			PxH:         pxH,
			SrcX:        cmd.x,
			SrcY:        cmd.y,
			SrcW:        cmd.w,
			SrcH:        cmd.h,
			OffsetX:     cmd.X,
			OffsetY:     cmd.Y,
			Cols:        cmd.c,
			Rows:        cmd.r,
			HasCols:     cmd.hasC,
			HasRows:     cmd.hasR,
			Z:           cmd.z,
			HasZ:        cmd.hasZ,
		}
		if !rec.placedOnHost {
			rec.placedOnHost = true
			rec.primaryP = placementID
		}
		rec.placements[placementID] = hostID
		delete(rec.virtualPuts, placementID)
		p.gfxActiveAtomic.Store(true)
		p.syncAltDirectActiveLocked()
		if cmd.C != 1 {
			cols, rows := computePlacementCells(cmd, pxW, pxH, g.cellPxW, g.cellPxH)
			g.pendingDirect = append(g.pendingDirect, pendingDirectPlacement{
				directKey:  GraphicsKey{ImageID: paneID, PlacementID: placementID},
				cols:       cols,
				rows:       rows,
				cursorOnly: true,
			})
		}
		if p.freezeActive && !p.syncActive && !p.freezeFromResize {
			p.clearFreezeLocked()
		}
		p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "")
		return
	}
	var hostID uint32
	var seq []byte
	var isClone bool

	if existing, ok := rec.placements[placementID]; ok && existing != 0 {
		hostID = existing
	} else if !rec.placedOnHost {
		hostID = rec.primaryHostID
	} else if len(rec.retainedB64) > 0 {
		// Second distinct concurrent placement: clone retained image under a fresh 1:1 hostID
		// so both placements coexist with independent geometry/crop and zero SGR 58 underlines.
		cloned := g.sink.AllocHostID()
		if cloned != 0 {
			hostID = cloned
			isClone = true
			seq = appendHostTransmitChunks(seq, hostID, rec.format, rec.pxW, rec.pxH, 'd', 0, 0, rec.compression, rec.retainedB64)
		} else {
			hostID = rec.primaryHostID
		}
	} else {
		hostID = rec.primaryHostID
	}

	var directPlacement *pendingDirectPlacement
	var vput virtualPutSpec
	if cmd.U == 1 {
		vput = vputFromCmd(cmd, int(min(cmd.c, math.MaxInt32)), int(min(cmd.r, math.MaxInt32)))
		seq = appendHostVirtualPut(seq, hostID, vput.cols, vput.rows, vput.includeCols, vput.includeRows, vput.x, vput.y, vput.w, vput.h)
	} else {
		pxW, pxH := resolvePixelDims(cmd, nil, rec.pxW, rec.pxH)
		cols, rows := computePlacementCells(cmd, pxW, pxH, g.cellPxW, g.cellPxH)
		vput = vputFromCmd(cmd, cols, rows)
		seq = appendHostVirtualPut(seq, hostID, vput.cols, vput.rows, vput.includeCols, vput.includeRows, vput.x, vput.y, vput.w, vput.h)
		directPlacement = &pendingDirectPlacement{
			paneID:       paneID,
			placementID:  placementID,
			cols:         cols,
			rows:         rows,
			noCursorMove: cmd.C == 1,
		}
	}

	if !g.sink.EnqueueGraphics(HostGraphicBatch{
		Kind:    HostGraphicTransmit,
		HostID:  hostID,
		Payload: seq,
	}) {
		p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "ENOMEM:graphics queue full")
		return
	}

	if !rec.placedOnHost && !isClone {
		rec.placedOnHost = true
		rec.primaryP = placementID
	}
	rec.placements[placementID] = hostID
	if rec.virtualPuts == nil {
		rec.virtualPuts = make(map[uint32]virtualPutSpec, 2)
	}
	rec.virtualPuts[placementID] = vput
	g.placements[GraphicsKey{ImageID: paneID, PlacementID: placementID}] = hostID

	if directPlacement != nil {
		g.pendingDirect = append(g.pendingDirect, *directPlacement)
		if p.freezeActive && !p.syncActive && !p.freezeFromResize {
			g.unfreezeAfterStamp = true
		}
	}
	p.rebuildGraphicsSnapshotLocked()
	if !p.freezeActive {
		p.renderGen.Add(1)
	}
	p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "")
}

func (p *PaneVT) commitFrameLocked(cmd kittyCmd, b64 []byte) {
	g := p.gfx
	if g.sink == nil {
		return
	}
	var shmBase string
	if cmd.medium == 's' {
		base, err := ValidateLocalShmB64(b64)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOENT:shared memory object not found")
			} else {
				p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "EINVAL:invalid shared memory object")
			}
			return
		}
		shmBase = base
	}
	paneID := cmd.i
	if paneID == 0 && cmd.I > 0 {
		paneID = g.lastByNumber[cmd.I]
	}
	rec := g.images[paneID]
	if rec == nil || rec.primaryHostID == 0 {
		CleanupDroppedShm(shmBase)
		p.emitGfxReplyLocked(cmd.i, cmd.I, cmd.p, cmd.quiet, "ENOENT:image not found")
		return
	}
	hostID := rec.primaryHostID
	seq := appendHostFrameChunks(nil, hostID, cmd, b64)
	if !g.sink.EnqueueGraphics(HostGraphicBatch{
		Kind:       HostGraphicAnimFrame,
		HostID:     hostID,
		FrameNum:   cmd.r,
		RectKey:    [4]uint32{cmd.x, cmd.y, cmd.s, cmd.v},
		OpaqueAnim: cmd.format == 24 || cmd.X == 1,
		ShmName:    shmBase,
		Payload:    seq,
	}) {
		CleanupDroppedShm(shmBase)
		p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "ENOMEM:graphics queue full")
		return
	}
	p.emitGfxReplyLocked(paneID, cmd.I, cmd.p, cmd.quiet, "")
}

func (p *PaneVT) handleGfxDeleteLocked(cmd kittyCmd) {
	g := p.gfx
	if g == nil {
		return
	}
	// Freeze the currently displayed U=1 image + GraphicsSnapshot briefly when a client
	// deletes an active U=1/stamped image outside Mode 2026 so a delete-then-retransmit
	// redraw never flashes a blank frame. Pure direct-host-placed panes (e.g. terminal-browser
	// tiles) reconcile atomically in renderNow without needing a 50ms viewport freeze.
	if len(g.placements) > 0 && !p.syncActive && !p.freezeActive {
		p.freezeViewportLocked(false, false)
	}
	sel := cmd.d
	if sel == 0 {
		sel = 'a'
	}

	var freeHostIDs []uint32    // uppercase d=I (frees image data)
	var unplaceHostIDs []uint32 // lowercase d=i (deletes placements, keeps image data)
	mutated := false

	addFree := func(h uint32) {
		if h == 0 {
			return
		}
		for _, existing := range freeHostIDs {
			if existing == h {
				return
			}
		}
		freeHostIDs = append(freeHostIDs, h)
	}
	addUnplace := func(h uint32) {
		if h == 0 {
			return
		}
		for _, existing := range freeHostIDs {
			if existing == h {
				return
			}
		}
		for _, existing := range unplaceHostIDs {
			if existing == h {
				return
			}
		}
		unplaceHostIDs = append(unplaceHostIDs, h)
	}

	// freeRecord removes a numbered image and frees its host image data (uppercase selectors).
	freeRecord := func(paneID uint32) {
		rec := g.images[paneID]
		if rec == nil {
			return
		}
		mutated = true
		addFree(rec.primaryHostID)
		for pID, h := range rec.placements {
			addFree(h)
			delete(g.placements, GraphicsKey{ImageID: paneID, PlacementID: pID})
			delete(g.directPlacements, GraphicsKey{ImageID: paneID, PlacementID: pID})
		}
		delete(g.images, paneID)
		if rec.imgNum > 0 && g.lastByNumber[rec.imgNum] == paneID {
			delete(g.lastByNumber, rec.imgNum)
		}
	}

	// clearRecordPlacements removes placements of a numbered image while preserving its
	// primaryHostID and retained image data for subsequent a=p re-placement (lowercase selectors).
	clearRecordPlacements := func(paneID uint32) {
		rec := g.images[paneID]
		if rec == nil {
			return
		}
		if len(rec.placements) == 0 && !rec.placedOnHost {
			return
		}
		mutated = true
		for pID, h := range rec.placements {
			delete(g.placements, GraphicsKey{ImageID: paneID, PlacementID: pID})
			delete(g.directPlacements, GraphicsKey{ImageID: paneID, PlacementID: pID})
			if h != 0 && h != rec.primaryHostID {
				// Cloned secondary hostIDs are freed cleanly when their placement is removed.
				addFree(h)
			}
		}
		clear(rec.placements)
		clear(rec.virtualPuts)
		if rec.placedOnHost && rec.primaryHostID != 0 {
			addUnplace(rec.primaryHostID)
		}
		rec.placedOnHost = false
	}

	// removeSinglePlacement removes placement pID of paneID; if freeIfLast is true (uppercase)
	// and no placements remain, frees the entire record. Never frees primaryHostID while
	// another placement still shares it (fixes L4).
	removeSinglePlacement := func(paneID, pID uint32, freeIfLast bool) {
		rec := g.images[paneID]
		if rec == nil {
			return
		}
		h, ok := rec.placements[pID]
		if !ok {
			return
		}
		mutated = true
		delete(rec.placements, pID)
		delete(rec.virtualPuts, pID)
		delete(g.placements, GraphicsKey{ImageID: paneID, PlacementID: pID})
		delete(g.directPlacements, GraphicsKey{ImageID: paneID, PlacementID: pID})

		stillShared := false
		for _, otherH := range rec.placements {
			if otherH == h {
				stillShared = true
				break
			}
		}
		if freeIfLast && len(rec.placements) == 0 {
			freeRecord(paneID)
			return
		}
		if !stillShared {
			if h == rec.primaryHostID {
				rec.placedOnHost = false
				addUnplace(h)
			} else {
				addFree(h)
			}
		}
	}

	// deleteCellAt deletes the placement (lowercase) or image (uppercase) rendered at 0-based (cx, cy).
	deleteCellAt := func(cx, cy int, freeImage bool) {
		// Check direct host placements intersecting (cx, cy).
		if len(g.directPlacements) > 0 {
			var hitKeys []GraphicsKey
			for k, dp := range g.directPlacements {
				cols, rows := computePlacementCells(kittyCmd{c: dp.Cols, hasC: dp.HasCols, r: dp.Rows, hasR: dp.HasRows}, dp.PxW, dp.PxH, g.cellPxW, g.cellPxH)
				if cx >= dp.PaneCol && cx < dp.PaneCol+cols && cy >= dp.PaneRow && cy < dp.PaneRow+rows {
					hitKeys = append(hitKeys, k)
				}
			}
			for _, k := range hitKeys {
				if k.PlacementID == SyntheticAnonymousPlacementID {
					if dp, exists := g.directPlacements[k]; exists {
						mutated = true
						delete(g.directPlacements, k)
						addFree(dp.HostID)
					}
					continue
				}
				if freeImage {
					if k.PlacementID > 0 {
						removeSinglePlacement(k.ImageID, k.PlacementID, true)
					} else {
						freeRecord(k.ImageID)
					}
				} else {
					removeSinglePlacement(k.ImageID, k.PlacementID, false)
				}
			}
		}
		cell := p.emu.Emulator.CellAt(cx, cy)
		if cell == nil || !IsKittyPlaceholder(cell.Content) {
			return
		}
		imgID, ok := decodeCellRGBOrIndex(cell.Style.Fg)
		if !ok {
			return
		}
		pID, _ := decodeCellRGBOrIndex(cell.Style.UnderlineColor)
		if pID == SyntheticAnonymousPlacementID {
			if h, exists := g.placements[GraphicsKey{ImageID: imgID, PlacementID: pID}]; exists {
				mutated = true
				delete(g.placements, GraphicsKey{ImageID: imgID, PlacementID: pID})
				delete(g.anonRetained, imgID)
				addFree(h)
			}
			return
		}
		if freeImage {
			if pID > 0 {
				removeSinglePlacement(imgID, pID, true)
			} else {
				freeRecord(imgID)
			}
			return
		}
		removeSinglePlacement(imgID, pID, false)
	}

	switch sel {
	case 'A':
		p.clearAllGraphicsLocked()
		return
	case 'a':
		// Lowercase d=a deletes all placements in this pane while keeping numbered image data.
		for paneID := range g.images {
			clearRecordPlacements(paneID)
		}
		// Anonymous direct placements have no image record and cannot be re-placed; free them.
		for k, h := range g.placements {
			if k.PlacementID == SyntheticAnonymousPlacementID {
				mutated = true
				delete(g.placements, k)
				delete(g.anonRetained, k.ImageID)
				addFree(h)
			}
		}
		for k, dp := range g.directPlacements {
			if k.PlacementID == SyntheticAnonymousPlacementID {
				mutated = true
				delete(g.directPlacements, k)
				addFree(dp.HostID)
			}
		}
	case 'i':
		if cmd.i > 0 {
			if cmd.p > 0 {
				removeSinglePlacement(cmd.i, cmd.p, false)
			} else {
				clearRecordPlacements(cmd.i)
			}
		}
	case 'I':
		if cmd.i > 0 {
			if cmd.p > 0 {
				removeSinglePlacement(cmd.i, cmd.p, true)
			} else {
				freeRecord(cmd.i)
			}
		}
	case 'n':
		if cmd.I > 0 {
			for paneID, rec := range g.images {
				if rec.imgNum == cmd.I {
					clearRecordPlacements(paneID)
				}
			}
		}
	case 'N':
		if cmd.I > 0 {
			var toDel []uint32
			for paneID, rec := range g.images {
				if rec.imgNum == cmd.I {
					toDel = append(toDel, paneID)
				}
			}
			for _, pid := range toDel {
				freeRecord(pid)
			}
			delete(g.lastByNumber, cmd.I)
		}
	case 'p', 'P':
		// Per Kitty spec, d=p/P deletes placements intersecting 1-based cell (x, y).
		if cmd.x > 0 && cmd.y > 0 {
			deleteCellAt(int(min(cmd.x-1, math.MaxInt32)), int(min(cmd.y-1, math.MaxInt32)), sel == 'P')
		}
	case 'r', 'R':
		if cmd.x > 0 && cmd.y >= cmd.x {
			var toDel []uint32
			for paneID := range g.images {
				if paneID >= cmd.x && paneID <= cmd.y {
					toDel = append(toDel, paneID)
				}
			}
			for _, pid := range toDel {
				if sel == 'R' {
					freeRecord(pid)
				} else {
					clearRecordPlacements(pid)
				}
			}
		}
	case 'c', 'C':
		pos := p.emu.Emulator.CursorPosition()
		deleteCellAt(pos.X, pos.Y, sel == 'C')
	default:
		// Selectors x/X, y/Y, z/Z, q/Q, f/F are not tracked per-coordinate in Milestone 1.
		return
	}

	if g.sink != nil {
		for _, hid := range unplaceHostIDs {
			g.sink.EnqueueGraphics(HostGraphicBatch{
				Kind:    HostGraphicPlacementDelete,
				HostID:  hid,
				Payload: BuildHostPlacementDeleteSeq(hid),
			})
		}
		for _, hid := range freeHostIDs {
			g.sink.EnqueueGraphics(HostGraphicBatch{
				Kind:    HostGraphicDelete,
				HostID:  hid,
				Payload: BuildHostDeleteSeq(hid),
			})
		}
	}
	if mutated {
		p.rebuildGraphicsSnapshotLocked()
		if !p.freezeActive {
			p.renderGen.Add(1)
		}
	}
}

func decodeCellRGBOrIndex(c color.Color) (uint32, bool) {
	if c == nil {
		return 0, false
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return 0, false
	case ansi.RGBColor:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	case color.RGBA:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	case color.NRGBA:
		return uint32(v.R)<<16 | uint32(v.G)<<8 | uint32(v.B), true
	case ansi.IndexedColor:
		return uint32(v), true
	}
	return 0, false
}

func resolvePixelDims(cmd kittyCmd, b64 []byte, fallbackW, fallbackH uint32) (uint32, uint32) {
	if cmd.w > 0 && cmd.h > 0 {
		return cmd.w, cmd.h
	}
	if cmd.s > 0 && cmd.v > 0 {
		return cmd.s, cmd.v
	}
	if cmd.format == 100 && cmd.compress == 0 && len(b64) >= 32 {
		if pw, ph, ok := peekPNGDimensions(b64); ok {
			return pw, ph
		}
	}
	return fallbackW, fallbackH
}

// peekPNGDimensions performs a zero-allocation 32-byte base64 decode of a PNG header
// to read the big-endian width and height from the IHDR chunk.
func peekPNGDimensions(b64 []byte) (uint32, uint32, bool) {
	if len(b64) < 32 {
		return 0, 0, false
	}
	var raw [24]byte
	n, err := base64.StdEncoding.Decode(raw[:], b64[:32])
	if err != nil || n < 24 {
		return 0, 0, false
	}
	if raw[0] != 0x89 || raw[1] != 'P' || raw[2] != 'N' || raw[3] != 'G' ||
		raw[4] != '\r' || raw[5] != '\n' || raw[6] != 0x1a || raw[7] != '\n' ||
		raw[12] != 'I' || raw[13] != 'H' || raw[14] != 'D' || raw[15] != 'R' {
		return 0, 0, false
	}
	w := binary.BigEndian.Uint32(raw[16:20])
	h := binary.BigEndian.Uint32(raw[20:24])
	if w == 0 || h == 0 {
		return 0, 0, false
	}
	return w, h, true
}

func computePlacementCells(cmd kittyCmd, pxW, pxH, cellPxW, cellPxH uint32) (cols, rows int) {
	if cellPxW == 0 {
		cellPxW = defaultCellPxW
	}
	if cellPxH == 0 {
		cellPxH = defaultCellPxH
	}
	switch {
	case cmd.hasC && cmd.c > 0 && cmd.hasR && cmd.r > 0:
		cols = clampDiacriticDim(cmd.c)
		rows = clampDiacriticDim(cmd.r)
	case cmd.hasC && cmd.c > 0:
		cols = clampDiacriticDim(cmd.c)
		if pxW > 0 && pxH > 0 {
			rows = clampDiacriticFloat(float64(cols) * float64(cellPxW) * float64(pxH) / (float64(pxW) * float64(cellPxH)))
		} else {
			rows = 1
		}
	case cmd.hasR && cmd.r > 0:
		rows = clampDiacriticDim(cmd.r)
		if pxW > 0 && pxH > 0 {
			cols = clampDiacriticFloat(float64(rows) * float64(cellPxH) * float64(pxW) / (float64(pxH) * float64(cellPxW)))
		} else {
			cols = 1
		}
	case pxW > 0 && pxH > 0:
		cols = clampDiacriticDim((pxW + cellPxW - 1) / cellPxW)
		rows = clampDiacriticDim((pxH + cellPxH - 1) / cellPxH)
	default:
		cols, rows = 1, 1
	}
	return cols, rows
}

func clampDiacriticFloat(v float64) int {
	if math.IsNaN(v) || v <= 1 {
		return 1
	}
	if v >= float64(len(KittyDiacritics)) {
		return len(KittyDiacritics)
	}
	return int(math.Ceil(v))
}

func clampDiacriticDim(v uint32) int {
	if v == 0 {
		return 1
	}
	if v > uint32(len(KittyDiacritics)) {
		return len(KittyDiacritics)
	}
	return int(v)
}

func appendHostTransmitChunks(dst []byte, hostID, format, s, v uint32, medium byte, sizeBytes, offsetBytes uint32, compress byte, b64 []byte) []byte {
	writeFirst := func(chunk []byte, more bool) {
		dst = append(dst, "\x1b_Ga=t,i="...)
		dst = strconv.AppendUint(dst, uint64(hostID), 10)
		if medium == 's' {
			dst = append(dst, ",t=s"...)
		}
		dst = append(dst, ",f="...)
		dst = strconv.AppendUint(dst, uint64(format), 10)
		if s > 0 {
			dst = append(dst, ",s="...)
			dst = strconv.AppendUint(dst, uint64(s), 10)
		}
		if v > 0 {
			dst = append(dst, ",v="...)
			dst = strconv.AppendUint(dst, uint64(v), 10)
		}
		if sizeBytes > 0 {
			dst = append(dst, ",S="...)
			dst = strconv.AppendUint(dst, uint64(sizeBytes), 10)
		}
		if offsetBytes > 0 {
			dst = append(dst, ",O="...)
			dst = strconv.AppendUint(dst, uint64(offsetBytes), 10)
		}
		if compress != 0 {
			dst = append(dst, ',', 'o', '=', compress)
		}
		if more {
			dst = append(dst, ",m=1"...)
		}
		dst = append(dst, ",q=2;"...)
		dst = append(dst, chunk...)
		dst = append(dst, '\x1b', '\\')
	}

	if len(b64) <= hostChunkSize {
		writeFirst(b64, false)
		return dst
	}
	writeFirst(b64[:hostChunkSize], true)
	rem := b64[hostChunkSize:]
	for len(rem) > hostChunkSize {
		dst = append(dst, "\x1b_Gm=1,q=2;"...)
		dst = append(dst, rem[:hostChunkSize]...)
		dst = append(dst, '\x1b', '\\')
		rem = rem[hostChunkSize:]
	}
	dst = append(dst, "\x1b_Gm=0,q=2;"...)
	dst = append(dst, rem...)
	dst = append(dst, '\x1b', '\\')
	return dst
}

func appendHostVirtualPut(dst []byte, hostID uint32, cols, rows int, includeCols, includeRows bool, x, y, w, h uint32) []byte {
	dst = append(dst, "\x1b_Ga=p,U=1,i="...)
	dst = strconv.AppendUint(dst, uint64(hostID), 10)
	if includeCols && cols > 0 {
		dst = append(dst, ",c="...)
		dst = strconv.AppendInt(dst, int64(cols), 10)
	}
	if includeRows && rows > 0 {
		dst = append(dst, ",r="...)
		dst = strconv.AppendInt(dst, int64(rows), 10)
	}
	if x > 0 {
		dst = append(dst, ",x="...)
		dst = strconv.AppendUint(dst, uint64(x), 10)
	}
	if y > 0 {
		dst = append(dst, ",y="...)
		dst = strconv.AppendUint(dst, uint64(y), 10)
	}
	if w > 0 {
		dst = append(dst, ",w="...)
		dst = strconv.AppendUint(dst, uint64(w), 10)
	}
	if h > 0 {
		dst = append(dst, ",h="...)
		dst = strconv.AppendUint(dst, uint64(h), 10)
	}
	dst = append(dst, ",q=2\x1b\\"...)
	return dst
}

func appendHostFrameChunks(dst []byte, hostID uint32, cmd kittyCmd, b64 []byte) []byte {
	writeFirst := func(chunk []byte, more bool) {
		dst = append(dst, "\x1b_Ga=f,i="...)
		dst = strconv.AppendUint(dst, uint64(hostID), 10)
		if cmd.medium == 's' {
			dst = append(dst, ",t=s"...)
		}
		if cmd.hasFormat {
			dst = append(dst, ",f="...)
			dst = strconv.AppendUint(dst, uint64(cmd.format), 10)
		}
		if cmd.s > 0 {
			dst = append(dst, ",s="...)
			dst = strconv.AppendUint(dst, uint64(cmd.s), 10)
		}
		if cmd.v > 0 {
			dst = append(dst, ",v="...)
			dst = strconv.AppendUint(dst, uint64(cmd.v), 10)
		}
		if cmd.S > 0 {
			dst = append(dst, ",S="...)
			dst = strconv.AppendUint(dst, uint64(cmd.S), 10)
		}
		if cmd.O > 0 {
			dst = append(dst, ",O="...)
			dst = strconv.AppendUint(dst, uint64(cmd.O), 10)
		}
		if cmd.compress != 0 {
			dst = append(dst, ',', 'o', '=', cmd.compress)
		}
		if cmd.x > 0 {
			dst = append(dst, ",x="...)
			dst = strconv.AppendUint(dst, uint64(cmd.x), 10)
		}
		if cmd.y > 0 {
			dst = append(dst, ",y="...)
			dst = strconv.AppendUint(dst, uint64(cmd.y), 10)
		}
		if cmd.hasC && cmd.c > 0 {
			dst = append(dst, ",c="...)
			dst = strconv.AppendUint(dst, uint64(cmd.c), 10)
		}
		if cmd.hasR && cmd.r > 0 {
			dst = append(dst, ",r="...)
			dst = strconv.AppendUint(dst, uint64(cmd.r), 10)
		}
		if cmd.X > 0 {
			dst = append(dst, ",X="...)
			dst = strconv.AppendUint(dst, uint64(cmd.X), 10)
		}
		if cmd.Y > 0 {
			dst = append(dst, ",Y="...)
			dst = strconv.AppendUint(dst, uint64(cmd.Y), 10)
		}
		if cmd.hasZ {
			dst = append(dst, ",z="...)
			dst = strconv.AppendInt(dst, int64(cmd.z), 10)
		}
		if more {
			dst = append(dst, ",m=1"...)
		}
		dst = append(dst, ",q=2;"...)
		dst = append(dst, chunk...)
		dst = append(dst, '\x1b', '\\')
	}

	if len(b64) <= hostChunkSize {
		writeFirst(b64, false)
		return dst
	}
	writeFirst(b64[:hostChunkSize], true)
	rem := b64[hostChunkSize:]
	for len(rem) > hostChunkSize {
		dst = append(dst, "\x1b_Gm=1,q=2;"...)
		dst = append(dst, rem[:hostChunkSize]...)
		dst = append(dst, '\x1b', '\\')
		rem = rem[hostChunkSize:]
	}
	dst = append(dst, "\x1b_Gm=0,q=2;"...)
	dst = append(dst, rem...)
	dst = append(dst, '\x1b', '\\')
	return dst
}

// nextAPCGChunkEnd scans chunk (when graphics is enabled) for an APC G terminator (\x1b\\)
// using SIMD bytes.Index / bytes.IndexByte so multi-hundred-KB base64 payloads never run
// byte-by-byte Go loops.
func (g *paneGraphics) nextAPCGChunkEnd(chunk []byte) int {
	if g == nil || !g.enabled || len(chunk) == 0 {
		return len(chunk)
	}
	i := 0
	for i < len(chunk) {
		if g.inAPCG {
			if g.apcEscSeen {
				g.apcEscSeen = false
				if chunk[i] == '\\' {
					g.inAPCG = false
					return i + 1
				}
				if chunk[i] == 0x1b {
					g.apcEscSeen = true
				}
				i++
				continue
			}
			// Fast SIMD jump directly to the next ESC byte inside base64 payload.
			esc := bytes.IndexByte(chunk[i:], 0x1b)
			if esc < 0 {
				// Also check rare 8-bit ST (0x9c).
				if st8 := bytes.IndexByte(chunk[i:], 0x9c); st8 >= 0 {
					g.inAPCG = false
					return i + st8 + 1
				}
				return len(chunk)
			}
			i += esc
			if i+1 < len(chunk) {
				if chunk[i+1] == '\\' {
					g.inAPCG = false
					return i + 2
				}
				i++
				continue
			}
			g.apcEscSeen = true
			return len(chunk)
		}

		if g.apcStartPos == 0 {
			idx := bytes.Index(chunk[i:], escApcG)
			if idx >= 0 {
				g.inAPCG = true
				g.apcEscSeen = false
				i += idx + len(escApcG)
				continue
			}
			// Track trailing ESC or ESC_ across chunk boundary.
			if len(chunk) >= 2 && chunk[len(chunk)-2] == 0x1b && chunk[len(chunk)-1] == '_' {
				g.apcStartPos = 2
			} else if chunk[len(chunk)-1] == 0x1b {
				g.apcStartPos = 1
			}
			return len(chunk)
		}

		// Finish 1-2 byte ESC / ESC_ boundary from previous chunk.
		b := chunk[i]
		i++
		switch g.apcStartPos {
		case 1:
			if b == '_' {
				g.apcStartPos = 2
			} else if b == 0x1b {
				g.apcStartPos = 1
			} else {
				g.apcStartPos = 0
			}
		case 2:
			if b == 'G' {
				g.inAPCG = true
				g.apcEscSeen = false
				g.apcStartPos = 0
			} else if b == 0x1b {
				g.apcStartPos = 1
			} else {
				g.apcStartPos = 0
			}
		}
	}
	return len(chunk)
}

// flushPendingDirectPlacementsLocked stamps queued direct a=T/a=p placements into emu
// immediately after emu.Write finishes the APC ST (when emu's parser is back in GroundState).
// Returns the number of scrollback lines pushed during bottom-edge scrolling.
func (p *PaneVT) flushPendingDirectPlacementsLocked(emu *xvt.Emulator) int {
	g := p.gfx
	if g == nil || len(g.pendingDirect) == 0 {
		return 0
	}
	W, H := emu.Width(), emu.Height()
	if W <= 0 || H <= 0 {
		g.pendingDirect = g.pendingDirect[:0]
		return 0
	}
	pushed := 0
	drainScroll := func() int {
		if p.wt != nil {
			p.wt.syncScrollback()
		}
		if n := emu.ScrollbackLen(); n > 0 {
			p.sb.PushUVLines(emu.Scrollback().Lines())
			clearEmuScrollback(emu)
			if p.wt != nil {
				p.wt.resetSeenSBLen()
			}
			pushed += n
			return n
		}
		return 0
	}
	top, bot, left, _ := 0, H, 0, W
	originMode := false
	if p.wt != nil {
		top, bot, left, _ = p.wt.effectiveScrollBounds(W, H)
		originMode = p.wt.originMode
	}
	for _, dp := range g.pendingDirect {
		pos := emu.CursorPosition()
		startX, startY := pos.X, pos.Y
		if startX < 0 {
			startX = 0
		}
		if startY < 0 {
			startY = 0
		}
		inRegion := startY >= top && startY < bot
		regionTop, regionBot := 0, H
		if inRegion {
			regionTop, regionBot = top, bot
		}
		if !dp.noCursorMove && inRegion && startY+dp.rows > bot {
			scroll := startY + dp.rows - bot
			if maxScroll := startY - top; scroll > maxScroll {
				scroll = maxScroll
			}
			if scroll > 0 {
				// SU shifts both text and all tracked direct placements in [top, bot)
				// via wrapTracker's 'S' handler (including dp itself, which stays >= top).
				_, _ = emu.Write([]byte(fmt.Sprintf("\x1b[%dS", scroll)))
				startY -= scroll
				drainScroll()
			}
		}
		if dp.cursorOnly {
			if cur, ok := g.directPlacements[dp.directKey]; ok && cur.PaneRow != startY {
				g.directGen++
				cur.PaneRow = startY
				cur.Gen = g.directGen
				g.directPlacements[dp.directKey] = cur
			}
		}

		if !dp.cursorOnly {
			fg := ansi.RGBColor{
				R: uint8((dp.paneID >> 16) & 0xff),
				G: uint8((dp.paneID >> 8) & 0xff),
				B: uint8(dp.paneID & 0xff),
			}
			var ulColor ansi.RGBColor
			hasUL := dp.placementID > 0
			if hasUL {
				ulColor = ansi.RGBColor{
					R: uint8((dp.placementID >> 16) & 0xff),
					G: uint8((dp.placementID >> 8) & 0xff),
					B: uint8(dp.placementID & 0xff),
				}
			}
			var thirdRune rune
			if msb := int((dp.paneID >> 24) & 0xff); msb > 0 && msb < len(KittyDiacritics) {
				thirdRune = KittyDiacritics[msb]
			}

			var cellBuf [16]byte
			var cell uv.Cell
			cell.Width = 1
			cell.Style.Fg = fg
			if hasUL {
				cell.Style.UnderlineColor = ulColor
			}
			cellsModified := false

			for r := 0; r < dp.rows; r++ {
				ty := startY + r
				if ty < regionTop || ty >= regionBot {
					continue
				}
				for c := 0; c < dp.cols; c++ {
					tx := startX + c
					if tx < 0 || tx >= W {
						continue
					}
					n := encodeKittyPlaceholderCell(&cellBuf, r, c, thirdRune)
					if n == 0 {
						continue
					}
					// Fast zero-alloc equality check: skip emu.SetCell (and keep PaneRenderCache warm!)
					// when an in-place frame update stamps the exact same placeholder cell.
					if existing := emu.CellAt(tx, ty); existing != nil &&
						existing.Width == 1 &&
						existing.Style.Fg == cell.Style.Fg &&
						existing.Style.UnderlineColor == cell.Style.UnderlineColor &&
						existing.Style.Bg == nil &&
						existing.Style.Attrs == 0 &&
						existing.Style.Underline == 0 &&
						len(existing.Content) == n && existing.Content == string(cellBuf[:n]) {
						continue
					}
					cell.Content = string(cellBuf[:n])
					emu.SetCell(tx, ty, &cell)
					cellsModified = true
				}
			}
			if cellsModified && !p.freezeActive {
				p.renderGen.Add(1)
			}
		}

		if !dp.noCursorMove {
			endRow := startY + dp.rows - 1
			endCol := startX + dp.cols
			if endCol >= W {
				endCol = 0
				endRow++
				if inRegion && endRow >= bot {
					_, _ = emu.Write([]byte("\x1b[1S"))
					endRow = bot - 1
					drainScroll()
				}
			}
			if endRow < regionTop {
				endRow = regionTop
			}
			if endRow >= regionBot {
				endRow = regionBot - 1
			}
			if endCol < 0 {
				endCol = 0
			}
			if endCol >= W {
				endCol = W - 1
			}
			cupRow, cupCol := endRow+1, endCol+1
			if originMode {
				cupRow = max(1, endRow-top+1)
				cupCol = max(1, endCol-left+1)
			}
			_, _ = emu.Write([]byte(fmt.Sprintf("\x1b[%d;%dH", cupRow, cupCol)))
		}
	}
	g.pendingDirect = g.pendingDirect[:0]
	if g.unfreezeAfterStamp {
		g.unfreezeAfterStamp = false
		if p.freezeActive && !p.syncActive && !p.freezeFromResize {
			p.clearFreezeLocked()
			p.renderGen.Add(1)
		}
	}
	return pushed
}
