package app

import (
	"crypto/rand"
	"io"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

const (
	maxQueuedBytesPerPane       = 8 << 20
	maxQueuedBatchesPerPane     = 512
	maxPaneImages               = 256
	maxGlobalImages             = 512
	maxProtectedGraphicsBgPanes = 4
	maxHostImageID              = 0x00FFFFFF
)

type hostDirectKey struct {
	paneID      layout.PaneID
	hostID      uint32
	placementID uint32
}

type placedDirectState struct {
	gen     uint64
	screenX int
	screenY int
	srcX    uint32
	srcY    uint32
	srcW    uint32
	srcH    uint32
	offX    uint32
	offY    uint32
	cols    uint32
	rows    uint32
	hasCols bool
	hasRows bool
	z       int32
	hasZ    bool
}

type residentHostImage struct {
	hostID  uint32
	paneID  layout.PaneID
	lastSeq uint64
}

type gfxEviction struct {
	paneID layout.PaneID
	hostID uint32
}

type paneGraphicQueue struct {
	batches          []vt.HostGraphicBatch
	queuedBytes      int
	pendingDeletes   []uint32
	pendingDeleteSet map[uint32]struct{}
}

// hostGraphicsManager coordinates unique 24-bit host image IDs, bounded per-pane TTY
// queues with a=f coalescing, and resident 64-per-pane / 256-global LRU eviction.
type hostGraphicsManager struct {
	mu               sync.Mutex
	nextID           uint32
	lruSeq           uint64
	resident         map[uint32]*residentHostImage
	paneQueues       map[layout.PaneID]*paneGraphicQueue
	paneOrder        []layout.PaneID
	pendingDeletes   []uint32
	pendingDeleteSet map[uint32]struct{}
	pendingEvictions []gfxEviction
	onDirty          func()
	canFlush         func(layout.PaneID) bool
}

func newHostGraphicsManager(onDirty func(), canFlush func(layout.PaneID) bool) *hostGraphicsManager {
	return &hostGraphicsManager{
		nextID:           randomHostIDSeed(),
		resident:         make(map[uint32]*residentHostImage),
		paneQueues:       make(map[layout.PaneID]*paneGraphicQueue),
		pendingDeleteSet: make(map[uint32]struct{}),
		onDirty:          onDirty,
		canFlush:         canFlush,
	}
}

func randomHostIDSeed() uint32 {
	var b [3]byte
	if _, err := rand.Read(b[:]); err == nil {
		seed := (uint32(b[0]) << 16) | (uint32(b[1]) << 8) | uint32(b[2])
		if seed >= 1 && seed <= maxHostImageID {
			return seed
		}
	}
	return 1
}

// AllocHostID allocates a 24-bit host image ID (1..0x00FFFFFF), wrapping while skipping active IDs.
func (m *hostGraphicsManager) AllocHostID() uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for tries := 0; tries < maxHostImageID; tries++ {
		m.nextID++
		if m.nextID == 0 || m.nextID > maxHostImageID {
			m.nextID = 1
		}
		if _, inUse := m.resident[m.nextID]; !inUse {
			if !m.isPendingDeleteLocked(m.nextID) {
				return m.nextID
			}
		}
	}
	return 0
}

func (m *hostGraphicsManager) isPendingDeleteLocked(hostID uint32) bool {
	if _, ok := m.pendingDeleteSet[hostID]; ok {
		return true
	}
	for _, pq := range m.paneQueues {
		if pq != nil && pq.pendingDeleteSet != nil {
			if _, ok := pq.pendingDeleteSet[hostID]; ok {
				return true
			}
		}
	}
	return false
}

func (m *hostGraphicsManager) addPendingDeleteLocked(hostID uint32) {
	if hostID == 0 {
		return
	}
	if _, exists := m.pendingDeleteSet[hostID]; exists {
		return
	}
	m.pendingDeleteSet[hostID] = struct{}{}
	m.pendingDeletes = append(m.pendingDeletes, hostID)
}

func (m *hostGraphicsManager) addPaneDeleteLocked(paneID layout.PaneID, hostID uint32) {
	if hostID == 0 {
		return
	}
	pq := m.ensurePaneQueueLocked(paneID)
	if pq.pendingDeleteSet == nil {
		pq.pendingDeleteSet = make(map[uint32]struct{}, 4)
	}
	if _, exists := pq.pendingDeleteSet[hostID]; exists {
		return
	}
	pq.pendingDeleteSet[hostID] = struct{}{}
	pq.pendingDeletes = append(pq.pendingDeletes, hostID)
}

func (m *hostGraphicsManager) ensurePaneQueueLocked(paneID layout.PaneID) *paneGraphicQueue {
	pq := m.paneQueues[paneID]
	if pq == nil {
		pq = &paneGraphicQueue{}
		m.paneQueues[paneID] = pq
		m.paneOrder = append(m.paneOrder, paneID)
	}
	return pq
}

func cleanupDroppedShmList(names []string) {
	for _, name := range names {
		if name != "" {
			vt.CleanupDroppedShm(name)
		}
	}
}

func dropOldestAnimFrame(pq *paneGraphicQueue, droppedShm *[]string) bool {
	for i, b := range pq.batches {
		if b.Kind == vt.HostGraphicAnimFrame {
			if b.ShmName != "" && droppedShm != nil {
				*droppedShm = append(*droppedShm, b.ShmName)
			}
			pq.queuedBytes -= len(b.Payload)
			if pq.queuedBytes < 0 {
				pq.queuedBytes = 0
			}
			copy(pq.batches[i:], pq.batches[i+1:])
			pq.batches[len(pq.batches)-1] = vt.HostGraphicBatch{}
			pq.batches = pq.batches[:len(pq.batches)-1]
			return true
		}
	}
	return false
}

// Enqueue adds an atomic host graphics batch for paneID under bounded backpressure and LRU caps.
func (m *hostGraphicsManager) Enqueue(paneID layout.PaneID, batch vt.HostGraphicBatch) bool {
	m.mu.Lock()
	notify := false
	var droppedShm []string

	switch batch.Kind {
	case vt.HostGraphicPlacementDelete:
		// Ordered lowercase placement-only delete: stays in FIFO order inside pq.batches
		// (so a subsequent a=p/a=T in the same frame runs after it), never dropped, and
		// keeps HostID resident on the host.
		pq := m.ensurePaneQueueLocked(paneID)
		pq.batches = append(pq.batches, batch)
		pq.queuedBytes += len(batch.Payload)
		notify = true

	case vt.HostGraphicDelete:
		delete(m.resident, batch.HostID)
		m.addPaneDeleteLocked(paneID, batch.HostID)
		// Drop any superseded queued animation frames for the deleted host image.
		if pq := m.paneQueues[paneID]; pq != nil {
			dst := pq.batches[:0]
			for _, b := range pq.batches {
				if b.Kind == vt.HostGraphicAnimFrame && b.HostID == batch.HostID {
					if b.ShmName != "" {
						droppedShm = append(droppedShm, b.ShmName)
					}
					pq.queuedBytes -= len(b.Payload)
					continue
				}
				dst = append(dst, b)
			}
			for i := len(dst); i < len(pq.batches); i++ {
				pq.batches[i] = vt.HostGraphicBatch{}
			}
			pq.batches = dst
			if pq.queuedBytes < 0 {
				pq.queuedBytes = 0
			}
		}
		notify = true

	case vt.HostGraphicAnimFrame:
		pq := m.ensurePaneQueueLocked(paneID)
		// Coalesce superseded opaque/replace animation/dirty-rect frame updates by
		// (HostID, FrameNum, RectKey) after the last transmit for HostID. Drop the older
		// entry and APPEND the newer one at the end so overlapping dirty rects preserve
		// exact paint order (fixes M1); skip coalescing for alpha-blended f=32 (X=0) patches.
		coalesced := false
		if batch.OpaqueAnim {
			for i := len(pq.batches) - 1; i >= 0; i-- {
				b := pq.batches[i]
				if b.Kind == vt.HostGraphicTransmit && b.HostID == batch.HostID {
					break
				}
				if b.Kind == vt.HostGraphicAnimFrame &&
					b.HostID == batch.HostID &&
					b.FrameNum == batch.FrameNum &&
					b.RectKey == batch.RectKey {
					delta := len(batch.Payload) - len(b.Payload)
					if pq.queuedBytes+delta <= maxQueuedBytesPerPane {
						if b.ShmName != "" {
							droppedShm = append(droppedShm, b.ShmName)
						}
						copy(pq.batches[i:], pq.batches[i+1:])
						pq.batches[len(pq.batches)-1] = batch
						pq.queuedBytes += delta
						coalesced = true
						notify = true
						break
					}
				}
			}
		}
		if !coalesced {
			for (len(pq.batches) >= maxQueuedBatchesPerPane || pq.queuedBytes+len(batch.Payload) > maxQueuedBytesPerPane) && dropOldestAnimFrame(pq, &droppedShm) {
			}
			if len(pq.batches) < maxQueuedBatchesPerPane && pq.queuedBytes+len(batch.Payload) <= maxQueuedBytesPerPane {
				pq.batches = append(pq.batches, batch)
				pq.queuedBytes += len(batch.Payload)
				notify = true
			} else {
				m.mu.Unlock()
				cleanupDroppedShmList(droppedShm)
				return false
			}
		}
		if res := m.resident[batch.HostID]; res != nil {
			m.lruSeq++
			res.lastSeq = m.lruSeq
		}

	default: // HostGraphicTransmit
		pq := m.ensurePaneQueueLocked(paneID)
		coalesced := false
		if batch.ReplacesImage && batch.HostID != 0 && len(batch.SupersededIDs) == 0 {
			// A full image upload (a=t/a=T) replaces HostID's image data completely.
			// Drop any earlier queued uploads/placements/anim-frames for the same HostID
			// after the last ordering barrier so 60fps streams don't backlog stale frames.
			barrier := 0
			for i := len(pq.batches) - 1; i >= 0; i-- {
				b := pq.batches[i]
				if (b.Kind == vt.HostGraphicPlacementDelete && (b.HostID == 0 || b.HostID == batch.HostID)) ||
					(b.Kind == vt.HostGraphicTransmit && b.HostID == batch.HostID && len(b.SupersededIDs) > 0) {
					barrier = i + 1
					break
				}
			}
			supersededCount := 0
			supersededBytes := 0
			for i := barrier; i < len(pq.batches); i++ {
				b := pq.batches[i]
				if b.HostID == batch.HostID && (b.Kind == vt.HostGraphicTransmit || b.Kind == vt.HostGraphicAnimFrame) {
					supersededCount++
					supersededBytes += len(b.Payload)
				}
			}
			if supersededCount > 0 &&
				len(pq.batches)-supersededCount < maxQueuedBatchesPerPane &&
				pq.queuedBytes-supersededBytes+len(batch.Payload) <= maxQueuedBytesPerPane {
				dst := pq.batches[:barrier]
				for i := barrier; i < len(pq.batches); i++ {
					b := pq.batches[i]
					if b.HostID == batch.HostID && (b.Kind == vt.HostGraphicTransmit || b.Kind == vt.HostGraphicAnimFrame) {
						if b.ShmName != "" {
							droppedShm = append(droppedShm, b.ShmName)
						}
						pq.queuedBytes -= len(b.Payload)
						continue
					}
					dst = append(dst, b)
				}
				for i := len(dst); i < len(pq.batches); i++ {
					pq.batches[i] = vt.HostGraphicBatch{}
				}
				pq.batches = append(dst, batch)
				pq.queuedBytes += len(batch.Payload)
				if pq.queuedBytes < 0 {
					pq.queuedBytes = 0
				}
				coalesced = true
			}
		}
		if !coalesced {
			for (len(pq.batches) >= maxQueuedBatchesPerPane || pq.queuedBytes+len(batch.Payload) > maxQueuedBytesPerPane) && dropOldestAnimFrame(pq, &droppedShm) {
			}
			if len(pq.batches) >= maxQueuedBatchesPerPane || pq.queuedBytes+len(batch.Payload) > maxQueuedBytesPerPane {
				m.mu.Unlock()
				cleanupDroppedShmList(droppedShm)
				return false
			}
			pq.batches = append(pq.batches, batch)
			pq.queuedBytes += len(batch.Payload)
		}

		// Remove any superseded old IDs whose d=I deletes are embedded at the end of batch.Payload.
		for _, oldID := range batch.SupersededIDs {
			delete(m.resident, oldID)
		}
		if batch.HostID != 0 {
			// L5 fix: if a pane reused an ID that was just LRU-evicted before renderNow
			// applied EvictHostGraphicsID, cancel the pending delete & eviction so the
			// freshly re-uploaded image is neither deleted nor unmapped.
			m.cancelPendingDeleteAndEvictionLocked(batch.HostID)
			m.lruSeq++
			m.resident[batch.HostID] = &residentHostImage{
				hostID:  batch.HostID,
				paneID:  paneID,
				lastSeq: m.lruSeq,
			}
			m.enforceLRULocked(paneID, batch.HostID)
		}
		notify = true
	}

	onDirty := m.onDirty
	canFlush := m.canFlush
	m.mu.Unlock()

	cleanupDroppedShmList(droppedShm)

	if notify && onDirty != nil && (canFlush == nil || canFlush(paneID)) {
		onDirty()
	}
	return true
}

func (m *hostGraphicsManager) cancelPendingDeleteAndEvictionLocked(hostID uint32) {
	if _, ok := m.pendingDeleteSet[hostID]; ok {
		delete(m.pendingDeleteSet, hostID)
		dst := m.pendingDeletes[:0]
		for _, h := range m.pendingDeletes {
			if h != hostID {
				dst = append(dst, h)
			}
		}
		m.pendingDeletes = dst
	}
	for _, pq := range m.paneQueues {
		if pq == nil || pq.pendingDeleteSet == nil {
			continue
		}
		if _, ok := pq.pendingDeleteSet[hostID]; ok {
			delete(pq.pendingDeleteSet, hostID)
			dst := pq.pendingDeletes[:0]
			for _, h := range pq.pendingDeletes {
				if h != hostID {
					dst = append(dst, h)
				}
			}
			pq.pendingDeletes = dst
		}
	}
	if len(m.pendingEvictions) > 0 {
		dst := m.pendingEvictions[:0]
		for _, ev := range m.pendingEvictions {
			if ev.hostID != hostID {
				dst = append(dst, ev)
			}
		}
		m.pendingEvictions = dst
	}
}

func (m *hostGraphicsManager) enforceLRULocked(paneID layout.PaneID, keepHostID uint32) {
	// 1. Enforce per-pane cap (maxPaneImages = 64).
	for {
		paneCount := 0
		var oldest *residentHostImage
		for _, r := range m.resident {
			if r.paneID != paneID {
				continue
			}
			paneCount++
			if r.hostID == keepHostID {
				continue
			}
			if oldest == nil || r.lastSeq < oldest.lastSeq || (r.lastSeq == oldest.lastSeq && r.hostID < oldest.hostID) {
				oldest = r
			}
		}
		if paneCount <= maxPaneImages || oldest == nil {
			break
		}
		delete(m.resident, oldest.hostID)
		// H1b fix: attach LRU eviction delete to the owning pane's queue so it always
		// trails that pane's queued uploads even when the pane is held (Mode 2026 / frozen).
		m.addPaneDeleteLocked(oldest.paneID, oldest.hostID)
		m.pendingEvictions = append(m.pendingEvictions, gfxEviction{
			paneID: oldest.paneID,
			hostID: oldest.hostID,
		})
	}

	// 2. Enforce global cap (maxGlobalImages = 256).
	for len(m.resident) > maxGlobalImages {
		var oldest *residentHostImage
		for _, r := range m.resident {
			if r.hostID == keepHostID {
				continue
			}
			if oldest == nil || r.lastSeq < oldest.lastSeq || (r.lastSeq == oldest.lastSeq && r.hostID < oldest.hostID) {
				oldest = r
			}
		}
		if oldest == nil {
			break
		}
		delete(m.resident, oldest.hostID)
		m.addPaneDeleteLocked(oldest.paneID, oldest.hostID)
		m.pendingEvictions = append(m.pendingEvictions, gfxEviction{
			paneID: oldest.paneID,
			hostID: oldest.hostID,
		})
	}
}

// Touch refreshes the LRU recency of a rendered host image ID.
func (m *hostGraphicsManager) Touch(hostID uint32) {
	if hostID == 0 {
		return
	}
	m.mu.Lock()
	if r := m.resident[hostID]; r != nil {
		m.lruSeq++
		r.lastSeq = m.lruSeq
	}
	m.mu.Unlock()
}

// DrainEvictions returns and clears pending LRU evictions to be unmapped on their PaneVTs.
func (m *hostGraphicsManager) DrainEvictions() []gfxEviction {
	m.mu.Lock()
	if len(m.pendingEvictions) == 0 {
		m.mu.Unlock()
		return nil
	}
	out := m.pendingEvictions
	m.pendingEvictions = nil
	m.mu.Unlock()
	return out
}

// DrainForRender drains global deletes and all flush-ready per-pane queues in atomic
// non-interleaving order. Panes currently frozen (Mode 2026 / post-clear / post-a=d) or
// mid-m=1 upload stay buffered until ready so the outer terminal never flashes blank frames.
func (m *hostGraphicsManager) DrainForRender() []byte {
	m.mu.Lock()
	canFlush := m.canFlush
	var candidatePanes []layout.PaneID
	if len(m.paneOrder) > 0 {
		candidatePanes = append(candidatePanes, m.paneOrder...)
	}
	m.mu.Unlock()

	// Evaluate canFlush outside m.mu so it can safely inspect App.runtimesMu / PaneVT atomics.
	ready := make(map[layout.PaneID]bool, len(candidatePanes))
	for _, pid := range candidatePanes {
		if canFlush == nil || canFlush(pid) {
			ready[pid] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.pendingDeletes) == 0 && len(m.paneOrder) == 0 {
		return nil
	}

	totalBytes := len(m.pendingDeletes) * 32
	for _, pid := range m.paneOrder {
		if !ready[pid] {
			continue
		}
		if pq := m.paneQueues[pid]; pq != nil {
			totalBytes += pq.queuedBytes + len(pq.pendingDeletes)*32
		}
	}
	if totalBytes == 0 {
		return nil
	}

	out := make([]byte, 0, totalBytes)
	// H1 fix: emit each ready pane's queued batches (uploads, placements, frames, ordered
	// placement deletes) FIRST, and permanent d=I frees (per-pane & global/LRU evictions)
	// AFTER so a same-frame upload+delete or LRU eviction never re-uploads a deleted ID.
	// AllocHostID skips pendingDeleteSet and deleteRecord removes freed pane records, so
	// trailing d=I deletes never collide with a newer upload in the same frame.
	var trailingDeletes []uint32
	remaining := m.paneOrder[:0]
	for _, pid := range m.paneOrder {
		pq := m.paneQueues[pid]
		if pq == nil {
			continue
		}
		if !ready[pid] {
			remaining = append(remaining, pid)
			continue
		}
		for _, b := range pq.batches {
			out = append(out, b.Payload...)
		}
		trailingDeletes = append(trailingDeletes, pq.pendingDeletes...)
		delete(m.paneQueues, pid)
	}
	m.paneOrder = remaining

	for _, hid := range trailingDeletes {
		out = vt.AppendHostDeleteSeq(out, hid)
	}
	for _, hid := range m.pendingDeletes {
		out = vt.AppendHostDeleteSeq(out, hid)
	}
	m.pendingDeletes = m.pendingDeletes[:0]
	clear(m.pendingDeleteSet)
	return out
}

// QueueDeletesForAllResident clears all queued transmits and stages scoped d=I deletes
// for every ship-owned resident host image (used when toggling graphics to "off").
func (m *hostGraphicsManager) QueueDeletesForAllResident() {
	m.mu.Lock()
	var droppedShm []string
	for _, pq := range m.paneQueues {
		if pq == nil {
			continue
		}
		for _, b := range pq.batches {
			if b.ShmName != "" {
				droppedShm = append(droppedShm, b.ShmName)
			}
		}
		for _, hid := range pq.pendingDeletes {
			m.addPendingDeleteLocked(hid)
		}
	}
	ids := make([]uint32, 0, len(m.resident))
	for hid := range m.resident {
		ids = append(ids, hid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, hid := range ids {
		m.addPendingDeleteLocked(hid)
	}
	clear(m.resident)
	clear(m.paneQueues)
	m.paneOrder = m.paneOrder[:0]
	m.pendingEvictions = nil
	onDirty := m.onDirty
	m.mu.Unlock()

	cleanupDroppedShmList(droppedShm)

	if onDirty != nil {
		onDirty()
	}
}

// DrainAllShutdownDeletes returns batched scoped d=I deletes for every remaining ship-owned host image.
func (m *hostGraphicsManager) DrainAllShutdownDeletes() []byte {
	m.mu.Lock()
	var droppedShm []string
	for _, pq := range m.paneQueues {
		if pq == nil {
			continue
		}
		for _, b := range pq.batches {
			if b.ShmName != "" {
				droppedShm = append(droppedShm, b.ShmName)
			}
		}
		for _, hid := range pq.pendingDeletes {
			m.addPendingDeleteLocked(hid)
		}
	}
	ids := make([]uint32, 0, len(m.resident))
	for hid := range m.resident {
		ids = append(ids, hid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, hid := range ids {
		m.addPendingDeleteLocked(hid)
	}
	clear(m.resident)
	clear(m.paneQueues)
	m.paneOrder = m.paneOrder[:0]
	m.pendingEvictions = nil

	var out []byte
	if len(m.pendingDeletes) > 0 {
		out = make([]byte, 0, len(m.pendingDeletes)*32)
		for _, hid := range m.pendingDeletes {
			out = vt.AppendHostDeleteSeq(out, hid)
		}
		m.pendingDeletes = m.pendingDeletes[:0]
		clear(m.pendingDeleteSet)
	}
	m.mu.Unlock()

	cleanupDroppedShmList(droppedShm)
	return out
}

// ResetAfterHostAltScreenClear drops all tracked host resident/queued state after an
// external screen.Suspend/Resume round-trip (e.g. $EDITOR) cleared the host terminal's
// alternate-screen image store, without emitting redundant deletes for already-gone IDs.
// Any undrained t=s shm objects are unlinked outside m.mu to prevent /dev/shm leaks.
func (m *hostGraphicsManager) ResetAfterHostAltScreenClear() {
	m.mu.Lock()
	var droppedShm []string
	for _, pq := range m.paneQueues {
		if pq == nil {
			continue
		}
		for _, b := range pq.batches {
			if b.ShmName != "" {
				droppedShm = append(droppedShm, b.ShmName)
			}
		}
	}
	clear(m.resident)
	clear(m.paneQueues)
	m.paneOrder = m.paneOrder[:0]
	m.pendingDeletes = m.pendingDeletes[:0]
	clear(m.pendingDeleteSet)
	m.pendingEvictions = nil
	m.mu.Unlock()

	cleanupDroppedShmList(droppedShm)
}

func (m *hostGraphicsManager) ResidentCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.resident)
}

type paneGraphicsSink struct {
	paneID layout.PaneID
	mgr    *hostGraphicsManager
}

func (s paneGraphicsSink) AllocHostID() uint32 {
	if s.mgr == nil {
		return 0
	}
	return s.mgr.AllocHostID()
}

func (s paneGraphicsSink) EnqueueGraphics(batch vt.HostGraphicBatch) bool {
	if s.mgr == nil {
		return false
	}
	return s.mgr.Enqueue(s.paneID, batch)
}

func isRemotePaneAddr(addr string) bool {
	return strings.IndexByte(addr, '/') > 0
}

func (a *App) hostSupportsTrueColor() bool {
	if a.screen == nil {
		return false
	}
	if _, isSim := a.screen.(tcell.SimulationScreen); isSim {
		return true
	}
	return a.screen.Colors() >= (1 << 24)
}

func (a *App) graphicsEnabledForAddr(addr string) bool {
	if !a.opts.HostKittyGraphics || !a.hostSupportsTrueColor() {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(a.cfg.Graphics))
	if mode == "off" {
		return false
	}
	if mode == "all" {
		return true
	}
	return !isRemotePaneAddr(addr)
}

func (a *App) hostCellPixels() (uint32, uint32) {
	if a.hostDisplay.Cell != nil && a.hostDisplay.Cell[0] > 0 && a.hostDisplay.Cell[1] > 0 {
		return a.hostDisplay.Cell[0], a.hostDisplay.Cell[1]
	}
	return 8, 16
}

func (a *App) canFlushPaneGraphics(pid layout.PaneID) bool {
	a.runtimesMu.RLock()
	rt := a.runtimes[pid]
	a.runtimesMu.RUnlock()
	if rt == nil || rt.vt == nil {
		return true
	}
	return !rt.vt.SyncActive() && !rt.vt.IsFrozen() && !rt.vt.GraphicsUploadInFlight()
}

func (a *App) graphicsShmEnabledForAddr(addr string) bool {
	if isRemotePaneAddr(addr) {
		return false
	}
	return a.graphicsEnabledForAddr(addr) && a.opts.HostKittyShm && vt.LocalShmSupported()
}

func (a *App) configurePaneGraphics(paneID layout.PaneID, addr string, pvt *vt.PaneVT) {
	if pvt == nil {
		return
	}
	if a.gfxMgr == nil {
		a.gfxMgr = newHostGraphicsManager(a.markDirty, a.canFlushPaneGraphics)
	}
	cw, ch := a.hostCellPixels()
	if a.graphicsEnabledForAddr(addr) {
		pvt.SetGraphicsConfig(true, cw, ch, paneGraphicsSink{paneID: paneID, mgr: a.gfxMgr})
		pvt.SetGraphicsShmEnabled(a.graphicsShmEnabledForAddr(addr))
	} else {
		pvt.SetGraphicsConfig(false, cw, ch, nil)
	}
}

func (a *App) applyGraphicsConfigChange() {
	if a.gfxMgr == nil {
		a.gfxMgr = newHostGraphicsManager(a.markDirty, a.canFlushPaneGraphics)
	}
	cw, ch := a.hostCellPixels()
	enabledGlobal := a.opts.HostKittyGraphics && a.hostSupportsTrueColor() && !strings.EqualFold(strings.TrimSpace(a.cfg.Graphics), "off")

	a.runtimesMu.RLock()
	type target struct {
		paneID layout.PaneID
		addr   string
		pvt    *vt.PaneVT
	}
	targets := make([]target, 0, len(a.runtimes))
	for pid, rt := range a.runtimes {
		if rt != nil && rt.vt != nil {
			targets = append(targets, target{paneID: pid, addr: rt.addr, pvt: rt.vt})
		}
	}
	a.runtimesMu.RUnlock()

	for _, tg := range targets {
		if a.graphicsEnabledForAddr(tg.addr) {
			tg.pvt.SetGraphicsConfig(true, cw, ch, paneGraphicsSink{paneID: tg.paneID, mgr: a.gfxMgr})
			tg.pvt.SetGraphicsShmEnabled(a.graphicsShmEnabledForAddr(tg.addr))
		} else {
			tg.pvt.SetGraphicsConfig(false, cw, ch, nil)
		}
	}
	if !enabledGlobal {
		clear(a.directPlaced)
		a.gfxMgr.QueueDeletesForAllResident()
	}
	a.paneCache.Clear()
	a.markDirty()
}

// rehydrateGraphicsAfterResume restores static retained images (<=512 KiB inline t=d)
// and cleanly evicts non-retained images after a screen.Suspend/Resume round-trip (e.g.
// launching $EDITOR), because leaving and re-entering the host terminal's alternate screen
// clears the host's image store (fixes r65g L1).
func (a *App) rehydrateGraphicsAfterResume() {
	clear(a.directPlaced)
	if a.gfxMgr == nil {
		return
	}
	a.gfxMgr.ResetAfterHostAltScreenClear()

	a.runtimesMu.RLock()
	type target struct {
		paneID layout.PaneID
		pvt    *vt.PaneVT
	}
	targets := make([]target, 0, len(a.runtimes))
	for pid, rt := range a.runtimes {
		if rt != nil && rt.vt != nil {
			targets = append(targets, target{paneID: pid, pvt: rt.vt})
		}
	}
	a.runtimesMu.RUnlock()

	for _, tg := range targets {
		if tg.pvt.RehydrateHostGraphics() {
			a.paneCache.Drop(tg.paneID)
		}
	}
}

func (a *App) applyPendingGraphicsEvictions() {
	if a.gfxMgr == nil {
		return
	}
	evictions := a.gfxMgr.DrainEvictions()
	if len(evictions) == 0 {
		return
	}
	for _, ev := range evictions {
		a.runtimesMu.RLock()
		rt := a.runtimes[ev.paneID]
		a.runtimesMu.RUnlock()
		if rt != nil && rt.vt != nil {
			if rt.vt.EvictHostGraphicsID(ev.hostID) {
				a.paneCache.Drop(ev.paneID)
			}
		}
	}
}

// TouchHostGraphicsID implements ui.HostGraphicsTracker.
func (a *App) TouchHostGraphicsID(hostID uint32) {
	if a.gfxMgr != nil {
		a.gfxMgr.Touch(hostID)
	}
}

// DrainHostGraphics implements ui.HostGraphicsTracker.
func (a *App) DrainHostGraphics() []byte {
	if a.gfxMgr == nil {
		return nil
	}
	return a.gfxMgr.DrainForRender()
}

func rectsIntersect(a, b layout.Rect) bool {
	if a.Empty() || b.Empty() {
		return false
	}
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

func ceilDivCells(px uint64, cellPx uint32, maxCells int) int {
	if cellPx == 0 || maxCells <= 0 {
		return maxCells
	}
	if maxCells > math.MaxInt32 {
		maxCells = math.MaxInt32
	}
	c := (px + uint64(cellPx) - 1) / uint64(cellPx)
	if c < 1 {
		return 1
	}
	if c >= uint64(maxCells) || c > math.MaxInt32 {
		return maxCells
	}
	return int(c)
}

// directPlacementCellSize estimates the rendered cell footprint (cols, rows) of a
// pane-clamped direct placement, bounded to [1..remCols] x [1..remRows].
func directPlacementCellSize(
	dp vt.DirectPlacement,
	cols, rows uint32,
	effW, effH uint64,
	clipW, clipH uint32,
	offX, offY uint32,
	cw, ch uint32,
	remCols, remRows int,
) (int, int) {
	visW := effW
	if clipW > 0 && (visW == 0 || uint64(clipW) < visW) {
		visW = uint64(clipW)
	}
	visH := effH
	if clipH > 0 && (visH == 0 || uint64(clipH) < visH) {
		visH = uint64(clipH)
	}
	if remCols > math.MaxInt32 {
		remCols = math.MaxInt32
	}
	if remRows > math.MaxInt32 {
		remRows = math.MaxInt32
	}
	maxColsU := uint32(remCols)
	maxRowsU := uint32(remRows)

	var placeCols, placeRows int
	switch {
	case dp.HasCols && cols > 0 && dp.HasRows && rows > 0:
		placeCols = int(min(cols, maxColsU))
		placeRows = int(min(rows, maxRowsU))
	case dp.HasCols && cols > 0:
		c := min(cols, maxColsU)
		placeCols = int(c)
		if visW > 0 && visH > 0 && cw > 0 && ch > 0 {
			scaledPxH := (visH*uint64(c)*uint64(cw) + visW - 1) / visW
			placeRows = ceilDivCells(scaledPxH+uint64(offY), ch, remRows)
		} else {
			placeRows = remRows
		}
	case dp.HasRows && rows > 0:
		r := min(rows, maxRowsU)
		placeRows = int(r)
		if visW > 0 && visH > 0 && cw > 0 && ch > 0 {
			scaledPxW := (visW*uint64(r)*uint64(ch) + visH - 1) / visH
			placeCols = ceilDivCells(scaledPxW+uint64(offX), cw, remCols)
		} else {
			placeCols = remCols
		}
	default:
		if visW > 0 && cw > 0 {
			placeCols = ceilDivCells(visW+uint64(offX), cw, remCols)
		} else {
			placeCols = remCols
		}
		if visH > 0 && ch > 0 {
			placeRows = ceilDivCells(visH+uint64(offY), ch, remRows)
		} else {
			placeRows = remRows
		}
	}
	if placeCols < 1 {
		placeCols = 1
	} else if placeCols > remCols {
		placeCols = remCols
	}
	if placeRows < 1 {
		placeRows = 1
	} else if placeRows > remRows {
		placeRows = remRows
	}
	return placeCols, placeRows
}

// ReconcileDirectGraphics implements ui.HostGraphicsTracker. It diffs currently visible,
// uncovered direct Kitty placements (C=1, X/Y sub-cell offsets, z-index tiles) against
// what is currently placed on the outer host, emitting placement-only deletes (preDeletes)
// for hidden/removed/modal-covered placements and pixel-clipped a=p commands (postPlaces)
// for new, updated, or moved placements.
func (a *App) ReconcileDirectGraphics(geom ui.ViewGeometry) (preDeletes []byte, postPlaces []byte) {
	if a.gfxMgr == nil {
		return nil, nil
	}
	// Fast zero-allocation exit for normal non-direct-graphics sessions.
	anyActive := len(a.directPlaced) > 0
	if !anyActive {
		for _, pr := range geom.Panes {
			if pvt := a.PaneVT(pr.ID); pvt != nil && pvt.HasGraphicsImages() {
				anyActive = true
				break
			}
		}
		if !anyActive {
			return nil, nil
		}
	}

	modalActive := a.state.Modal != nil && a.state.Modal.Kind != state.ModalNone
	overlayBlocked := modalActive || geom.MobileInboxOpen || geom.PanelZoom != "" || (geom.DrawerOpen && geom.DrawerDock == ui.DockNone)
	graphicsEnabled := a.opts.HostKittyGraphics && a.hostSupportsTrueColor() && !strings.EqualFold(strings.TrimSpace(a.cfg.Graphics), "off")

	cw, ch := a.hostCellPixels()
	var heldPanes map[layout.PaneID]bool
	desired := make(map[hostDirectKey]placedDirectState)

	if graphicsEnabled && !overlayBlocked {
		for _, pr := range geom.Panes {
			if !a.canFlushPaneGraphics(pr.ID) {
				if heldPanes == nil {
					heldPanes = make(map[layout.PaneID]bool, 2)
				}
				heldPanes[pr.ID] = true
				continue
			}
			pvt := a.PaneVT(pr.ID)
			if pvt == nil || pvt.IsScrolled() || !pvt.HasGraphicsImages() {
				continue
			}
			dps := pvt.DirectPlacementsSnapshot()
			for _, dp := range dps {
				a.gfxMgr.Touch(dp.HostID)
				if dp.PaneCol < 0 || dp.PaneRow < 0 || dp.PaneCol >= pr.Inner.W || dp.PaneRow >= pr.Inner.H {
					continue
				}
				remCols := pr.Inner.W - dp.PaneCol
				remRows := pr.Inner.H - dp.PaneRow
				if remCols <= 0 || remRows <= 0 || remCols > math.MaxInt32 || remRows > math.MaxInt32 {
					continue
				}
				offX := dp.OffsetX
				if cw > 0 && offX >= cw {
					offX = cw - 1
				}
				offY := dp.OffsetY
				if ch > 0 && offY >= ch {
					offY = ch - 1
				}
				availW := uint64(uint32(remCols)) * uint64(cw)
				availH := uint64(uint32(remRows)) * uint64(ch)
				if uint64(offX) >= availW || uint64(offY) >= availH {
					continue
				}
				availW -= uint64(offX)
				availH -= uint64(offY)

				// Clip against the pane's inner bounds:
				// - Scaled (c=/r=): preserve full source when the cell box fits; when clamped,
				//   proportionally crop source pixels by min(cols, remCols)/cols (fixes M4).
				// - Unscaled 1:1 (terminal-browser tiles): clip source pixels directly to availW/availH.
				clipW := dp.SrcW
				effW := uint64(dp.SrcW)
				if effW == 0 && dp.PxW > dp.SrcX {
					effW = uint64(dp.PxW - dp.SrcX)
				}
				cols := dp.Cols
				if dp.HasCols && cols > 0 {
					if cols > uint32(remCols) {
						if effW > 0 {
							scaled := effW * uint64(uint32(remCols)) / uint64(cols)
							if scaled < 1 {
								scaled = 1
							}
							if scaled > math.MaxUint32 {
								clipW = math.MaxUint32
							} else {
								clipW = uint32(scaled)
							}
						}
						cols = uint32(remCols)
					}
				} else if effW > availW {
					if availW > math.MaxUint32 {
						clipW = math.MaxUint32
					} else {
						clipW = uint32(availW)
					}
				}

				clipH := dp.SrcH
				effH := uint64(dp.SrcH)
				if effH == 0 && dp.PxH > dp.SrcY {
					effH = uint64(dp.PxH - dp.SrcY)
				}
				rows := dp.Rows
				if dp.HasRows && rows > 0 {
					if rows > uint32(remRows) {
						if effH > 0 {
							scaled := effH * uint64(uint32(remRows)) / uint64(rows)
							if scaled < 1 {
								scaled = 1
							}
							if scaled > math.MaxUint32 {
								clipH = math.MaxUint32
							} else {
								clipH = uint32(scaled)
							}
						}
						rows = uint32(remRows)
					}
				} else if effH > availH {
					if availH > math.MaxUint32 {
						clipH = math.MaxUint32
					} else {
						clipH = uint32(availH)
					}
				}

				// Prevent direct placements that render above non-default cell backgrounds
				// (per Kitty spec: z >= INT32_MIN/2 = -1073741824) from painting over
				// floating toast or config-diagnostic banners. Only z < -1073741824 draws
				// underneath non-default cell backgrounds. When an overlay sits strictly
				// below the image's top row and exact vertical cropping is supported, crop
				// above the overlay; otherwise hide the placement while the overlay is up.
				const kittyZBelowNonDefaultBg int32 = math.MinInt32 / 2
				if dp.Z >= kittyZBelowNonDefaultBg && (!geom.ToastRect.Empty() || !geom.DiagnosticRect.Empty()) {
					screenX := pr.Inner.X + dp.PaneCol
					screenY := pr.Inner.Y + dp.PaneRow
					placeCols, placeRows := directPlacementCellSize(
						dp, cols, rows, effW, effH, clipW, clipH, offX, offY, cw, ch, remCols, remRows,
					)
					placeRect := layout.Rect{X: screenX, Y: screenY, W: placeCols, H: placeRows}
					cropRows := remRows
					hide := false
					for _, ov := range [2]layout.Rect{geom.ToastRect, geom.DiagnosticRect} {
						if !rectsIntersect(placeRect, ov) {
							continue
						}
						maxRows := ov.Y - screenY
						canCropVert := maxRows > 0 && maxRows <= remRows &&
							(!dp.HasCols || dp.HasRows) &&
							effH > 0 &&
							uint64(offY) < uint64(maxRows)*uint64(ch)
						if !canCropVert {
							hide = true
							break
						}
						if maxRows < cropRows {
							cropRows = maxRows
						}
					}
					if hide {
						continue
					}
					if cropRows < remRows {
						remRows = cropRows
						availH = uint64(uint32(remRows))*uint64(ch) - uint64(offY)
						clipH = dp.SrcH
						rows = dp.Rows
						if dp.HasRows && rows > 0 {
							if rows > uint32(remRows) {
								scaled := effH * uint64(uint32(remRows)) / uint64(rows)
								if scaled < 1 {
									scaled = 1
								}
								if scaled > math.MaxUint32 {
									clipH = math.MaxUint32
								} else {
									clipH = uint32(scaled)
								}
								rows = uint32(remRows)
							}
						} else if effH > availH {
							if availH > math.MaxUint32 {
								clipH = math.MaxUint32
							} else {
								clipH = uint32(availH)
							}
						}
					}
				}

				k := hostDirectKey{
					paneID:      pr.ID,
					hostID:      dp.HostID,
					placementID: dp.PlacementID,
				}
				desired[k] = placedDirectState{
					gen:     dp.Gen,
					screenX: pr.Inner.X + dp.PaneCol,
					screenY: pr.Inner.Y + dp.PaneRow,
					srcX:    dp.SrcX,
					srcY:    dp.SrcY,
					srcW:    clipW,
					srcH:    clipH,
					offX:    offX,
					offY:    offY,
					cols:    cols,
					rows:    rows,
					hasCols: dp.HasCols,
					hasRows: dp.HasRows,
					z:       dp.Z,
					hasZ:    dp.HasZ,
				}
			}
		}
	}

	if a.directPlaced == nil && len(desired) > 0 {
		a.directPlaced = make(map[hostDirectKey]placedDirectState, len(desired))
	}

	// 1. Delete placements that disappeared, scrolled off, switched tabs, or were covered by a modal.
	var toDelete []hostDirectKey
	for k := range a.directPlaced {
		if heldPanes[k.paneID] {
			continue
		}
		if _, ok := desired[k]; !ok {
			toDelete = append(toDelete, k)
		}
	}
	if len(toDelete) > 0 {
		sort.Slice(toDelete, func(i, j int) bool {
			if toDelete[i].hostID != toDelete[j].hostID {
				return toDelete[i].hostID < toDelete[j].hostID
			}
			return toDelete[i].placementID < toDelete[j].placementID
		})
		for _, k := range toDelete {
			preDeletes = vt.AppendHostDirectPlacementDeleteSeq(preDeletes, k.hostID, k.placementID)
			delete(a.directPlaced, k)
		}
	}

	// 2. Place new, updated (gen changed), or moved placements deterministically by z-index.
	type placeItem struct {
		k hostDirectKey
		s placedDirectState
	}
	var toPlace []placeItem
	for k, want := range desired {
		if prev, ok := a.directPlaced[k]; !ok || prev != want {
			toPlace = append(toPlace, placeItem{k: k, s: want})
		}
	}
	if len(toPlace) > 0 {
		sort.Slice(toPlace, func(i, j int) bool {
			if toPlace[i].s.z != toPlace[j].s.z {
				return toPlace[i].s.z < toPlace[j].s.z
			}
			if toPlace[i].k.hostID != toPlace[j].k.hostID {
				return toPlace[i].k.hostID < toPlace[j].k.hostID
			}
			return toPlace[i].k.placementID < toPlace[j].k.placementID
		})
		for _, it := range toPlace {
			s := it.s
			postPlaces = vt.AppendHostDirectPutSeq(
				postPlaces,
				s.screenX, s.screenY,
				it.k.hostID, it.k.placementID,
				s.srcX, s.srcY, s.srcW, s.srcH,
				s.offX, s.offY,
				s.cols, s.rows, s.hasCols, s.hasRows,
				s.z, s.hasZ,
			)
			a.directPlaced[it.k] = s
		}
	}

	return preDeletes, postPlaces
}

// HostGraphicsTestSink implements ui.HostGraphicsTracker.
func (a *App) HostGraphicsTestSink() io.Writer {
	return a.gfxTestSink
}
