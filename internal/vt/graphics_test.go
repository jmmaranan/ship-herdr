package vt

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v2"
)

type testGraphicsSink struct {
	mu      sync.Mutex
	nextID  uint32
	batches []HostGraphicBatch
	reject  bool
}

func (s *testGraphicsSink) AllocHostID() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	return s.nextID
}

func (s *testGraphicsSink) EnqueueGraphics(batch HostGraphicBatch) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reject && (batch.Kind == HostGraphicTransmit || batch.Kind == HostGraphicAnimFrame) {
		return false
	}
	s.batches = append(s.batches, batch)
	return true
}

func (s *testGraphicsSink) drain() []HostGraphicBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]HostGraphicBatch(nil), s.batches...)
	s.batches = nil
	return out
}

func makeTestPNGBase64(w, h uint32) string {
	var hdr [24]byte
	copy(hdr[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(hdr[8:12], 13)
	copy(hdr[12:16], []byte("IHDR"))
	binary.BigEndian.PutUint32(hdr[16:20], w)
	binary.BigEndian.PutUint32(hdr[20:24], h)
	return base64.StdEncoding.EncodeToString(hdr[:])
}

func TestKittyDiacriticsTableSortedAndSearchable(t *testing.T) {
	if len(KittyDiacritics) != 297 {
		t.Fatalf("len(KittyDiacritics) = %d, want 297", len(KittyDiacritics))
	}
	for i := 1; i < len(KittyDiacritics); i++ {
		if KittyDiacritics[i] <= KittyDiacritics[i-1] {
			t.Fatalf("KittyDiacritics not strictly ascending at %d: %U <= %U", i, KittyDiacritics[i], KittyDiacritics[i-1])
		}
	}
	for i, r := range KittyDiacritics {
		got, ok := KittyDiacriticIndex(r)
		if !ok || got != i {
			t.Fatalf("KittyDiacriticIndex(%U) = (%d, %v), want (%d, true)", r, got, ok, i)
		}
	}
	if _, ok := KittyDiacriticIndex('A'); ok {
		t.Fatalf("expected non-diacritic 'A' to miss KittyDiacriticIndex")
	}
}

func TestKittyGraphicsQueryAndReplyRules(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}

	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) {
		replies = append(replies, string(b))
	})

	// 1. Disabled by default: a=q must stay completely silent.
	p.Write([]byte("\x1b_Gi=42,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	if len(replies) != 0 {
		t.Fatalf("disabled PaneVT emitted replies: %v", replies)
	}

	// 2. Enabled: a=q with t=d replies OK, never enqueues anything to host sink.
	p.SetGraphicsConfig(true, 10, 20, sink)
	p.Write([]byte("\x1b_Gi=42,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=42;OK\x1b\\" {
		t.Fatalf("a=q replies = %v, want [\\x1b_Gi=42;OK\\x1b\\\\]", replies)
	}
	if len(sink.drain()) != 0 {
		t.Fatalf("a=q must not enqueue host graphics batches")
	}

	// 3. Anonymous i==0 && I==0 must NEVER emit any reply (prevents prompt garbage after chafa/timg).
	replies = nil
	p.Write([]byte("\x1b_Ga=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Ga=q,t=f,f=24;AAAA\x1b\\"))
	if len(replies) != 0 {
		t.Fatalf("anonymous i==0 && I==0 must emit zero replies, got %v", replies)
	}

	// 4. Reject t=f, t=t, t=s with ENOTSUP on a=q and a=t/a=T/a=f.
	replies = nil
	p.Write([]byte("\x1b_Gi=299,a=q,t=s;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gi=300,a=q,t=f;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gi=301,a=T,t=t;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gi=302,a=f,t=s;AAAA\x1b\\"))
	if len(replies) != 4 {
		t.Fatalf("expected 4 ENOTSUP replies, got %v", replies)
	}
	for _, rep := range replies {
		if !strings.Contains(rep, "ENOTSUP") {
			t.Errorf("expected ENOTSUP in %q", rep)
		}
	}
	if len(sink.drain()) != 0 {
		t.Fatalf("rejected t=f/t=t/t=s must never enqueue host batches")
	}

	// 5. Quiet flags: q=1 suppresses OK but keeps errors; q=2 suppresses all.
	replies = nil
	p.Write([]byte("\x1b_Gi=10,a=q,q=1,t=d;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gi=11,a=q,q=1,t=s;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gi=12,a=q,q=2,t=s;AAAA\x1b\\"))
	if len(replies) != 1 || !strings.HasPrefix(replies[0], "\x1b_Gi=11;ENOTSUP") {
		t.Fatalf("quiet flag replies = %v, want only i=11 ENOTSUP", replies)
	}
}

func TestKittyGraphicsChunkedStagingDoubleBufferAndGuards(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) {
		replies = append(replies, string(b))
	})

	// 1. Multi-chunk upload with non-4-byte-aligned intermediate chunks (len 5 + 3 = 8, >4096 total on second test).
	p.Write([]byte("\x1b_Ga=T,U=1,i=7,p=1,f=24,s=2,v=1,c=2,r=1,m=1;AAAAA\x1b\\"))
	if len(replies) != 0 || len(sink.drain()) != 0 {
		t.Fatalf("intermediate m=1 chunk must neither reply nor flush host bytes early")
	}
	p.Write([]byte("\x1b_Gm=0;AAA\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=7,p=1;OK\x1b\\" {
		t.Fatalf("m=0 reply = %v, want i=7,p=1;OK", replies)
	}
	batches := sink.drain()
	if len(batches) != 1 || batches[0].Kind != HostGraphicTransmit || batches[0].HostID != 1 {
		t.Fatalf("unexpected batches after m=0: %+v", batches)
	}
	payloadStr := string(batches[0].Payload)
	if !strings.Contains(payloadStr, "a=t,i=1,f=24,s=2,v=1,q=2;AAAAAAAA\x1b\\") ||
		!strings.Contains(payloadStr, "a=p,U=1,i=1,c=2,r=1,q=2\x1b\\") {
		t.Fatalf("unexpected host payload: %q", payloadStr)
	}

	// 2. Large >4096-byte in-place replacement of i=7: double-buffered until m=0, reuses hostID=1
	//    in place (zero d=I flicker, zero tcell cell-diff churn), and splits into <=4096 host chunks!
	replies = nil
	bigB64 := strings.Repeat("AAAA", 1500) // 6000 bytes
	p.Write([]byte("\x1b_Ga=T,U=1,i=7,p=1,f=32,s=4,v=4,m=1;" + bigB64[:3001] + "\x1b\\"))
	// While m=1 is in flight, GraphicsUploadInFlight() is true and old mapping (7,1)->1 is intact!
	if !p.GraphicsUploadInFlight() {
		t.Fatalf("expected GraphicsUploadInFlight() == true during m=1 staging")
	}
	p.WithViewportRead(func(v *ViewportView) {
		if h, ok := v.GraphicsSnapshot.Lookup(7, 1); !ok || h != 1 {
			t.Fatalf("old mapping dropped mid-upload: got (%d, %v), want (1, true)", h, ok)
		}
	})
	p.Write([]byte("\x1b_Gm=0;" + bigB64[3001:] + "\x1b\\"))
	if p.GraphicsUploadInFlight() {
		t.Fatalf("expected GraphicsUploadInFlight() == false after m=0")
	}
	batches = sink.drain()
	if len(batches) != 1 || batches[0].HostID != 1 || len(batches[0].SupersededIDs) != 0 {
		t.Fatalf("expected in-place hostID=1 reuse (no d=I delete), got %+v", batches)
	}
	pStr := string(batches[0].Payload)
	if !strings.Contains(pStr, "m=1,q=2;") || !strings.Contains(pStr, "\x1b_Gm=0,q=2;") || strings.Contains(pStr, "a=d,d=I,i=1") {
		t.Fatalf("expected <=4096 chunking with in-place reuse and no self-delete, got len=%d tail=%q", len(pStr), pStr[max(0, len(pStr)-80):])
	}
	p.WithViewportRead(func(v *ViewportView) {
		if h, ok := v.GraphicsSnapshot.Lookup(7, 1); !ok || h != 1 {
			t.Fatalf("mapping after replacement = (%d, %v), want (1, true)", h, ok)
		}
	})

	// 3. Invalid base64 rejects with EINVAL and drains remaining m=1..m=0 chunks cleanly.
	replies = nil
	p.Write([]byte("\x1b_Ga=T,i=9,f=24,m=1;!!!bad!!!\x1b\\"))
	p.Write([]byte("\x1b_Gm=1;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Gm=0;AAAA\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "EINVAL") {
		t.Fatalf("invalid base64 replies = %v, want single EINVAL", replies)
	}
	if len(sink.drain()) != 0 {
		t.Fatalf("invalid base64 must emit zero host batches")
	}

	// 4. 4 MiB parser truncation cap triggers EINVAL without forwarding corrupt payload.
	replies = nil
	oversizedSingle := "\x1b_Ga=t,i=10,f=24;" + strings.Repeat("A", cvtApcBufferCap) + "\x1b\\"
	p.Write([]byte(oversizedSingle))
	if len(replies) != 1 || !strings.Contains(replies[0], "EINVAL") {
		t.Fatalf("4 MiB cap replies = %v, want EINVAL", replies)
	}
	if len(sink.drain()) != 0 {
		t.Fatalf("4 MiB truncated APC must emit zero host batches")
	}

	// 5. >8 MiB multi-chunk cap aborts staging with EINVAL and zero host emissions.
	replies = nil
	chunk3M := strings.Repeat("A", 3<<20)
	p.Write([]byte("\x1b_Ga=t,i=11,f=24,m=1;" + chunk3M + "\x1b\\"))
	p.Write([]byte("\x1b_Gm=1;" + chunk3M + "\x1b\\"))
	p.Write([]byte("\x1b_Gm=0;" + chunk3M + "\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "EINVAL") {
		t.Fatalf(">8 MiB multi-chunk replies = %v, want EINVAL", replies)
	}
	if len(sink.drain()) != 0 {
		t.Fatalf(">8 MiB multi-chunk must emit zero host batches")
	}
}

func TestKittyGraphicsDirectPlacementSizingScrollAndCursor(t *testing.T) {
	p := NewPaneVT(20, 6, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	// 1. Direct a=T with PNG IHDR peek (30x40 px -> 3 cols x 2 rows at 10x20 cell px),
	//    anonymous i==0, omitted c/r so host a=p,U=1 omits c,r for crisp 1:1 pixels,
	//    and trailing text "AFTER" in the SAME Write() lands right after the image!
	pngB64 := makeTestPNGBase64(30, 40)
	p.Write([]byte("\x1b_Ga=T,f=100;" + pngB64 + "\x1b\\AFTER"))

	batches := sink.drain()
	if len(batches) != 1 {
		t.Fatalf("expected 1 host batch, got %d", len(batches))
	}
	hostStr := string(batches[0].Payload)
	if !strings.Contains(hostStr, "a=p,U=1,i=1,q=2\x1b\\") {
		t.Fatalf("expected host a=p,U=1 to omit c,r for 1:1 natural pixels, got %q", hostStr)
	}

	// Check stamped U+10EEEE + diacritics at (0..2, 0..1) and "AFTER" starting at (3, 1)!
	p.WithViewportRead(func(v *ViewportView) {
		for r := 0; r < 2; r++ {
			for c := 0; c < 3; c++ {
				cell := v.CellAt(c, r)
				want := FormatKittyPlaceholderCell(r, c)
				if cell == nil || cell.Content != want {
					t.Fatalf("cell(%d,%d) = %+v, want %q", c, r, cell, want)
				}
				if ul, ok := cell.Style.UnderlineColor.(ansi.RGBColor); !ok ||
					(uint32(ul.R)<<16|uint32(ul.G)<<8|uint32(ul.B)) != SyntheticAnonymousPlacementID {
					t.Fatalf("anonymous cell(%d,%d) missing synthetic placement sentinel: %+v", c, r, cell.Style.UnderlineColor)
				}
			}
		}
		if cell := v.CellAt(3, 1); cell == nil || cell.Content != "A" {
			t.Fatalf("expected trailing text 'A' at (3,1) after 3x2 direct image, got %+v", cell)
		}
	})

	// 2. Direct a=T with C=1 leaves cursor untouched and records a DirectPlacement
	//    (rendered directly on the host with exact X/Y/z/c/r rather than U=1 cell stamping).
	p.Write([]byte("\x1b[3;2H")) // 1-based (row 3, col 2) -> 0-based (x=1, y=2)
	p.Write([]byte("\x1b_Ga=T,i=5,f=24,s=20,v=20,c=2,r=1,C=1;AAAA\x1b\\"))
	cx, cy, _, _ := p.Cursor()
	if cx != 1 || cy != 2 {
		t.Fatalf("C=1 moved cursor to (%d,%d), want (1,2)", cx, cy)
	}
	batches = sink.drain()
	if len(batches) != 1 || !strings.Contains(string(batches[0].Payload), "a=t,i=2,f=24,s=20,v=20,q=2;AAAA\x1b\\") {
		t.Fatalf("expected C=1 a=T to emit host a=t upload, got %+v", batches)
	}
	dps := p.DirectPlacementsSnapshot()
	if len(dps) != 1 || dps[0].PaneCol != 1 || dps[0].PaneRow != 2 || !dps[0].HasCols || dps[0].Cols != 2 || !dps[0].HasRows || dps[0].Rows != 1 {
		t.Fatalf("expected DirectPlacement at (1,2) c=2 r=1, got %+v", dps)
	}

	// 2b. Direct a=T with C=0 and explicit c=2,r=1 forwards c=2,r=1 on host a=p,U=1.
	p.Write([]byte("\x1b[3;2H\x1b_Ga=T,i=7,f=24,s=20,v=20,c=2,r=1;AAAA\x1b\\"))
	batches = sink.drain()
	if len(batches) != 1 || !strings.Contains(string(batches[0].Payload), "a=p,U=1,i=3,c=2,r=1,q=2\x1b\\") {
		t.Fatalf("expected explicit c=2,r=1 forwarded to host a=p,U=1, got %+v", batches)
	}

	// 3. Direct a=T near bottom row with C=0 scrolls existing lines into scrollback!
	p.Write([]byte("\x1b[1;1HTOP_LINE\x1b[6;1H"))              // row 6 (y=5, bottom row of 6-row pane)
	p.Write([]byte("\x1b_Ga=T,i=6,f=24,s=20,v=60;AAAA\x1b\\")) // 2 cols x 3 rows -> scrolls 2 lines up
	if p.ScrollbackLen() < 2 {
		t.Fatalf("expected bottom direct image to scroll >=2 lines into scrollback, got %d", p.ScrollbackLen())
	}
	if got := p.LineText(0); got != "TOP_LINE" {
		t.Fatalf("expected TOP_LINE preserved in scrollback row 0, got %q", got)
	}

	// 4. Multi-placement a=p cloning: second distinct p=2 allocates a fresh 1:1 hostID cleanly.
	_ = sink.drain()
	p.Write([]byte("\x1b_Ga=t,i=20,f=24,s=10,v=20;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Ga=p,U=1,i=20,p=1,c=1,r=1\x1b\\"))
	p.Write([]byte("\x1b_Ga=p,U=1,i=20,p=2,c=2,r=2\x1b\\"))
	p.WithViewportRead(func(v *ViewportView) {
		h1, ok1 := v.GraphicsSnapshot.Lookup(20, 1)
		h2, ok2 := v.GraphicsSnapshot.Lookup(20, 2)
		if !ok1 || !ok2 || h1 == 0 || h2 == 0 || h1 == h2 {
			t.Fatalf("expected distinct 1:1 hostIDs for p=1 and p=2, got h1=(%d,%v) h2=(%d,%v)", h1, ok1, h2, ok2)
		}
	})
}

func TestKittyGraphicsAnimDeletesRISCloseAndPlainTextSanitization(t *testing.T) {
	p := NewPaneVT(40, 10, 100)
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	// Transmit image via I=55 (image number) and numbered image i=2, plus direct placement on row 0.
	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) { replies = append(replies, string(b)) })
	p.Write([]byte("LEFT"))
	p.Write([]byte("\x1b_Ga=T,I=55,f=24,s=20,v=20;AAAA\x1b\\"))
	p.Write([]byte("RIGHT"))
	if len(replies) != 1 || !strings.Contains(replies[0], ",I=55;OK") {
		t.Fatalf("expected I=55 allocation reply, got %v", replies)
	}
	p.Write([]byte("\x1b_Ga=T,U=1,i=2,p=3,f=24,s=10,v=20;AAAA\x1b\\"))
	_ = sink.drain()

	// Plain-text sanitization: U+10EEEE cells between LEFT and RIGHT become spaces!
	if got := p.LineText(0); got != "LEFT  RIGHT" {
		t.Fatalf("LineText sanitized = %q, want %q", got, "LEFT  RIGHT")
	}
	if tail := p.TailLines(5); len(tail) == 0 || tail[0] != "LEFT  RIGHT" {
		t.Fatalf("TailLines leaked placeholder: %q", tail)
	}
	if dump := p.DumpPlainText(); strings.ContainsRune(dump, KittyPlaceholderRune) {
		t.Fatalf("DumpPlainText leaked U+10EEEE: %q", dump)
	}
	if sel := p.ExtractSelection(0, 0, 0, 12, false); sel != "LEFT  RIGHT" {
		t.Fatalf("ExtractSelection = %q, want %q", sel, "LEFT  RIGHT")
	}

	// a=f animation frame edit emits HostGraphicAnimFrame with rewritten hostID + q=2.
	p.Write([]byte("\x1b_Ga=f,i=2,r=2,x=1,y=1,s=4,v=4,f=32,o=z;AAAA\x1b\\"))
	fBatches := sink.drain()
	if len(fBatches) != 1 || fBatches[0].Kind != HostGraphicAnimFrame || fBatches[0].FrameNum != 2 {
		t.Fatalf("unexpected a=f batch: %+v", fBatches)
	}
	if !strings.Contains(string(fBatches[0].Payload), "a=f,i=2,") || !strings.Contains(string(fBatches[0].Payload), ",q=2;") {
		t.Fatalf("unexpected a=f host payload: %q", string(fBatches[0].Payload))
	}

	// ED 3 (CSI 3 J) must leave images intact to match Kitty semantics.
	p.Write([]byte("\x1b[3J"))
	if !p.HasGraphicsImages() || len(sink.drain()) != 0 {
		t.Fatalf("ED 3 must not delete Kitty graphics images")
	}

	// a=d,d=N (uppercase) frees image data by image number I=55 using scoped d=I (never global d=a/d=A).
	p.Write([]byte("\x1b_Ga=d,d=N,I=55\x1b\\"))
	delBatches := sink.drain()
	if len(delBatches) != 1 || delBatches[0].Kind != HostGraphicDelete || string(delBatches[0].Payload) != "\x1b_Ga=d,d=I,i=1,q=2\x1b\\" {
		t.Fatalf("d=N delete batches = %+v", delBatches)
	}

	// RIS (ESC c) emits scoped d=I for remaining image i=2 (hostID=2) and clears table.
	p.Write([]byte("\x1bc"))
	risBatches := sink.drain()
	if len(risBatches) != 1 || string(risBatches[0].Payload) != "\x1b_Ga=d,d=I,i=2,q=2\x1b\\" {
		t.Fatalf("RIS delete batches = %+v", risBatches)
	}
	if p.HasGraphicsImages() {
		t.Fatalf("expected HasGraphicsImages() == false after RIS")
	}

	// PaneVT.Close() emits scoped d=I for any images still owned at close time.
	p.Write([]byte("\x1b_Ga=T,U=1,i=9,f=24,s=10,v=20;AAAA\x1b\\"))
	_ = sink.drain()
	_ = p.Close()
	closeBatches := sink.drain()
	if len(closeBatches) != 1 || closeBatches[0].Kind != HostGraphicDelete || !bytes.Contains(closeBatches[0].Payload, []byte("d=I,i=")) {
		t.Fatalf("Close() delete batches = %+v", closeBatches)
	}
}

func TestKittyGraphicsLowercaseDeletesKeepImageDataAndFrameBackpressure(t *testing.T) {
	p := NewPaneVT(40, 10, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) { replies = append(replies, string(b)) })

	// P3 regression (M1): a=t,i=7 -> a=p,i=7,p=1,U=1 -> a=d,d=i,i=7 (lowercase!) -> a=p,i=7,p=2,U=1 must succeed with OK!
	p.Write([]byte("\x1b_Ga=t,i=7,f=24,s=10,v=20;AAAA\x1b\\"))
	p.Write([]byte("\x1b_Ga=p,i=7,p=1,U=1,c=1,r=1\x1b\\"))
	_ = sink.drain()
	replies = nil

	p.Write([]byte("\x1b_Ga=d,d=i,i=7\x1b\\"))
	delBatches := sink.drain()
	if len(delBatches) != 1 || delBatches[0].Kind != HostGraphicPlacementDelete || string(delBatches[0].Payload) != "\x1b_Ga=d,d=i,i=1,q=2\x1b\\" {
		t.Fatalf("lowercase d=i should emit placement-only HostGraphicPlacementDelete (d=i), got %+v", delBatches)
	}

	p.Write([]byte("\x1b_Ga=p,i=7,p=2,U=1,c=2,r=2\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=7,p=2;OK\x1b\\" {
		t.Fatalf("P3 regression: re-placing after lowercase d=i failed: replies=%v", replies)
	}
	p.WithViewportRead(func(v *ViewportView) {
		if h, ok := v.GraphicsSnapshot.Lookup(7, 2); !ok || h != 1 {
			t.Fatalf("expected (7,2) mapped to reused primaryHostID=1, got (%d,%v)", h, ok)
		}
	})

	// Lowercase d=a also keeps numbered image data for subsequent a=p!
	replies = nil
	p.Write([]byte("\x1b_Ga=d,d=a\x1b\\"))
	p.UnfreezeViewport()
	_ = sink.drain()
	p.Write([]byte("\x1b_Ga=p,i=7,p=3,U=1,c=1,r=1\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=7,p=3;OK\x1b\\" {
		t.Fatalf("re-placing after lowercase d=a failed: replies=%v", replies)
	}

	// L3 regression: a=f rejected by sink replies ENOMEM (not OK).
	replies = nil
	sink.reject = true
	p.Write([]byte("\x1b_Ga=f,i=7,r=2,f=24,s=1,v=1;AAAA\x1b\\"))
	sink.reject = false
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOMEM") {
		t.Fatalf("L3 regression: rejected a=f should reply ENOMEM, got %v", replies)
	}

	// Uppercase d=I frees image data so subsequent a=p gets ENOENT.
	replies = nil
	p.Write([]byte("\x1b_Ga=d,d=I,i=7\x1b\\"))
	p.UnfreezeViewport()
	p.Write([]byte("\x1b_Ga=p,i=7,p=4,U=1,c=1,r=1\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOENT") {
		t.Fatalf("expected ENOENT after uppercase d=I free, got %v", replies)
	}

	// P5 regression (M3): interrupted a=T,i=1,m=1 (e.g. Ctrl-C during icat), followed by plain text,
	// followed by a new a=T,i=2 MUST drop stale i=1 staging and process i=2 cleanly (not glue onto i=1).
	replies = nil
	_ = sink.drain()
	p.Write([]byte("\x1b_Ga=T,U=1,i=1,f=24,s=1,v=1,c=1,r=1,m=1;AAAA\x1b\\"))
	if !p.GraphicsUploadInFlight() {
		t.Fatalf("expected GraphicsUploadInFlight() == true during m=1")
	}
	p.Write([]byte("^C\r\n$ "))
	p.Write([]byte("\x1b_Ga=T,U=1,i=2,f=24,s=1,v=1,c=1,r=1;BBBB\x1b\\"))
	if p.GraphicsUploadInFlight() {
		t.Fatalf("expected GraphicsUploadInFlight() == false after new a=T,i=2")
	}
	if len(replies) != 1 || replies[0] != "\x1b_Gi=2;OK\x1b\\" {
		t.Fatalf("P5 regression: expected i=2;OK reply after interrupted i=1, got %v", replies)
	}
	p.WithViewportRead(func(v *ViewportView) {
		if _, ok1 := v.GraphicsSnapshot.Lookup(1, 0); ok1 {
			t.Fatalf("P5 regression: interrupted i=1 should not have committed")
		}
		if h2, ok2 := v.GraphicsSnapshot.Lookup(2, 0); !ok2 || h2 == 0 {
			t.Fatalf("P5 regression: new i=2 should be mapped, got (%d,%v)", h2, ok2)
		}
	})
	p5Batches := sink.drain()
	if len(p5Batches) != 1 || bytes.Contains(p5Batches[0].Payload, []byte("AAAA")) || !bytes.Contains(p5Batches[0].Payload, []byte("BBBB")) {
		t.Fatalf("P5 regression: i=2 payload glued onto stale i=1: %+v", p5Batches)
	}
}

func BenchmarkPaneVTWriteNonGraphics(b *testing.B) {
	p := NewPaneVT(120, 40, 2000)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	payload := []byte("\x1b[38;2;192;202;245mBuilding package github.com/jmmaranan/ship-herdr/internal/vt... done in 42ms\x1b[0m\r\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Write(payload)
	}
}

func BenchmarkPaneVTWriteAltScreenRedraw(b *testing.B) {
	p := NewPaneVT(160, 50, 2000)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)
	p.Write([]byte("\x1b[?1049h"))

	var frame bytes.Buffer
	line := strings.Repeat("abcdefghij", 14) // 140 cols
	for row := 1; row <= 50; row++ {
		fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[38;2;192;202;245m%s\x1b[0m", row, line)
	}
	payload := frame.Bytes()

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Write(payload)
	}
}

func TestPaneVTMouseModeTrackingAndEncoding(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()

	// 1. Disabled by default.
	if p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("expected mouse tracking disabled by default")
	}
	if got := p.EncodeMouseEvent(0, false, false, tcell.ModNone, 5, 3, 10, 20); got != nil {
		t.Fatalf("expected nil mouse encoding when disabled, got %q", got)
	}

	// 2. SGR cell mode (1000 + 1006): press, release, no drag/hover.
	p.Write([]byte("\x1b[?1000;1006h"))
	if !p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("expected 1000 enabled, 1003 disabled")
	}
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<0;5;3M" {
		t.Fatalf("SGR press = %q, want \\x1b[<0;5;3M", got)
	}
	if got := string(p.EncodeMouseEvent(0, true, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<0;5;3m" {
		t.Fatalf("SGR release = %q, want \\x1b[<0;5;3m", got)
	}
	if got := p.EncodeMouseEvent(0, false, true, tcell.ModNone, 4, 2, 10, 20); got != nil {
		t.Fatalf("1000 mode should not emit drag motion, got %q", got)
	}

	// 3. SGR-Pixels (1016) + any-event motion (1003): center-of-cell pixel coords + hover + drag.
	p.Write([]byte("\x1b[?1003;1016h"))
	if !p.MouseAnyMotionEnabled() {
		t.Fatalf("expected 1003 hover motion enabled")
	}
	// col=4, row=2 at 10x20 cell -> center px=(45, 50)
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<0;45;50M" {
		t.Fatalf("SGR-Pixels press = %q, want \\x1b[<0;45;50M", got)
	}
	if got := string(p.EncodeMouseEvent(3, false, true, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<35;45;50M" {
		t.Fatalf("SGR-Pixels hover = %q, want \\x1b[<35;45;50M", got)
	}
	if got := string(p.EncodeMouseEvent(2, false, false, tcell.ModCtrl, 0, 0, 10, 20)); got != "\x1b[<18;5;10M" {
		t.Fatalf("SGR-Pixels Ctrl+RightClick = %q, want \\x1b[<18;5;10M", got)
	}

	// 4. RIS (ESC c) resets mouse modes cleanly, and mode enables after RIS in the SAME write survive.
	p.Write([]byte("\x1bc"))
	if p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("expected RIS to clear mouse tracking modes")
	}
	p.Write([]byte("\x1bc\x1b[?1000h\x1b[?1006h"))
	if !p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("L1 regression: RIS followed by ?1000h;?1006h in one write must enable mouse tracking")
	}
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<0;5;3M" {
		t.Fatalf("post-RIS SGR press = %q, want \\x1b[<0;5;3M", got)
	}

	// 5. xterm mutual-exclusion & reset semantics (#40):
	//    Enabling 1002 then 1003 replaces 1002 with 1003; resetting 1003 turns tracking fully OFF.
	p.Write([]byte("\x1b[?1002h\x1b[?1003h"))
	if !p.MouseAnyMotionEnabled() {
		t.Fatalf("expected 1003 hover enabled after ?1002h ?1003h")
	}
	p.Write([]byte("\x1b[?1003l"))
	if p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("expected ?1003l to disable tracking completely (xterm mutual exclusion), got tracking=%v any=%v", p.MouseTrackingEnabled(), p.MouseAnyMotionEnabled())
	}
	// Enabling 1003 then 1000 downgrades from hover/drag to press+release only.
	p.Write([]byte("\x1b[?1003h\x1b[?1000h"))
	if !p.MouseTrackingEnabled() || p.MouseAnyMotionEnabled() {
		t.Fatalf("expected ?1000h to replace ?1003h")
	}
	if got := p.EncodeMouseEvent(0, false, true, tcell.ModNone, 2, 2, 10, 20); got != nil {
		t.Fatalf("expected drag suppressed after ?1000h replaced ?1003h, got %q", got)
	}
	// Resetting any tracking mode (e.g. ?1002l while ?1000h active) disables tracking.
	p.Write([]byte("\x1b[?1002l"))
	if p.MouseTrackingEnabled() {
		t.Fatalf("expected ?1002l to disable active ?1000h tracking per xterm")
	}

	// 6. Mode 9 (X10 press-only, no release/motion/wheel/modifiers).
	p.Write([]byte("\x1b[?1006l\x1b[?9h"))
	if !p.MouseTrackingEnabled() {
		t.Fatalf("expected ?9h to enable mouse tracking")
	}
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModCtrl|tcell.ModShift, 4, 2, 10, 20)); got != "\x1b[M %#" {
		t.Fatalf("X10 mode 9 press = %q, want \\x1b[M %%#", got)
	}
	if got := p.EncodeMouseEvent(0, true, false, tcell.ModNone, 4, 2, 10, 20); got != nil {
		t.Fatalf("X10 mode 9 must not report release, got %q", got)
	}
	if got := p.EncodeMouseEvent(0, false, true, tcell.ModNone, 4, 2, 10, 20); got != nil {
		t.Fatalf("X10 mode 9 must not report motion, got %q", got)
	}
	if got := p.EncodeMouseEvent(64, false, false, tcell.ModNone, 4, 2, 10, 20); got != nil {
		t.Fatalf("X10 mode 9 must not report wheel, got %q", got)
	}

	// 7. URXVT (1015) and UTF-8 (1005) encodings.
	p.Write([]byte("\x1b[?1000;1015h"))
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 10, 5, 10, 20)); got != "\x1b[32;11;6M" {
		t.Fatalf("URXVT 1015 press = %q, want \\x1b[32;11;6M", got)
	}
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModCtrl, 10, 5, 10, 20)); got != "\x1b[48;11;6M" {
		t.Fatalf("URXVT 1015 Ctrl+press = %q, want \\x1b[48;11;6M", got)
	}
	if got := string(p.EncodeMouseEvent(0, true, false, tcell.ModNone, 10, 5, 10, 20)); got != "\x1b[35;11;6M" {
		t.Fatalf("URXVT 1015 release = %q, want \\x1b[35;11;6M", got)
	}

	p.Write([]byte("\x1b[?1005h"))
	// col=100 -> 33+100=133 (U+0085 -> UTF-8 0xC2 0x85); row=2 -> 33+2=35 ('#').
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 100, 2, 10, 20)); got != "\x1b[M \xc2\x85#" {
		t.Fatalf("UTF-8 1005 press = %q, want \\x1b[M \\xc2\\x85#", got)
	}
	// L1 boundary: 0-based 2014 -> U+07FF (0xDF 0xBF, max 2-byte UTF-8); 2015 -> U+0800 (invalid).
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 2014, 2, 10, 20)); got != "\x1b[M \xdf\xbf#" {
		t.Fatalf("UTF-8 1005 col=2014 = %q, want \\x1b[M \\xdf\\xbf#", got)
	}
	if got := p.EncodeMouseEvent(0, false, false, tcell.ModNone, 2015, 2, 10, 20); got != nil {
		t.Fatalf("UTF-8 1005 col=2015 should return nil, got %q", got)
	}

	// 8. L2 xterm encoding reset semantics: resetting an unrelated encoding preserves the active one.
	p.Write([]byte("\x1b[?1000;1006h\x1b[?1015l"))
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[<0;5;3M" {
		t.Fatalf("unrelated ?1015l must preserve active ?1006h SGR, got %q", got)
	}
	p.Write([]byte("\x1b[?1006l"))
	if got := string(p.EncodeMouseEvent(0, false, false, tcell.ModNone, 4, 2, 10, 20)); got != "\x1b[M %#" {
		t.Fatalf("matching ?1006l must reset encoding to X10, got %q", got)
	}
}

func TestDirectPlacementScrollAltScreenAndED2Lifecycle(t *testing.T) {
	p := NewPaneVT(40, 10, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	// D1 (M2): C=0 with X=2, 2-row image at bottom row (row 9 of 10-row screen) scrolls 1 line
	// and updates the placement's PaneRow from 9 -> 8.
	p.Write([]byte("\x1b[10;1H\x1b_Ga=T,i=1,f=24,s=20,v=40,X=2;AAAA\x1b\\"))
	dps := p.DirectPlacementsSnapshot()
	if len(dps) != 1 || dps[0].PaneRow != 8 {
		t.Fatalf("D1 regression: bottom-row 2-row C=0 direct placement should scroll to PaneRow=8, got %+v", dps)
	}

	// D2 (M2): scrolling text shifts PaneRow up and drops placements that scroll past row 0.
	p.Write([]byte("\x1b[5;1H\x1b_Ga=T,i=2,f=24,s=10,v=20,C=1;AAAA\x1b\\"))
	p.Write([]byte("\x1b[10;1H\n\n")) // push 2 lines into scrollback -> i=2 moves 4->2, i=1 moves 8->6
	dps = p.DirectPlacementsSnapshot()
	rowByID := make(map[uint32]int, len(dps))
	for _, dp := range dps {
		rowByID[dp.PaneID] = dp.PaneRow
	}
	if rowByID[2] != 2 || rowByID[1] != 6 {
		t.Fatalf("D2 regression: expected rows {1:6, 2:2} after 2-line scroll, got %v", rowByID)
	}
	p.Write([]byte(strings.Repeat("\n", 15)))
	if len(p.DirectPlacementsSnapshot()) != 0 {
		t.Fatalf("D2 regression: placements scrolled off top must be dropped, got %+v", p.DirectPlacementsSnapshot())
	}

	// D3b (M3): main-screen placement is hidden while on alt screen (?1049h) and restored on ?1049l;
	// D3 (M3): alt-screen placement is cleared on ?1049l exit (never leaks onto main shell).
	p.Write([]byte("\x1b[2;1H\x1b_Ga=T,i=3,f=24,s=10,v=20,C=1;AAAA\x1b\\"))
	p.Write([]byte("\x1b[?1049h"))
	if len(p.DirectPlacementsSnapshot()) != 0 {
		t.Fatalf("D3b regression: main-screen direct placement leaked onto alt screen: %+v", p.DirectPlacementsSnapshot())
	}
	p.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=4,f=24,s=10,v=20,C=1;AAAA\x1b\\"))
	if dps := p.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 4 {
		t.Fatalf("expected alt-screen placement i=4 active, got %+v", dps)
	}
	p.Write([]byte("\x1b[?1049l"))
	if dps := p.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 3 {
		t.Fatalf("D3/D3b regression: expected only main-screen i=3 after ?1049l, got %+v", dps)
	}

	// D4 (M3): CSI 2J (ED 2) clears current screen's direct placements.
	p.Write([]byte("\x1b[2J"))
	if len(p.DirectPlacementsSnapshot()) != 0 {
		t.Fatalf("D4 regression: CSI 2J must clear direct placements on current screen, got %+v", p.DirectPlacementsSnapshot())
	}

	// D6 (M1): scrolling lines BEFORE an image in the SAME Write must not over-shift the new placement.
	p2 := NewPaneVT(40, 24, 100)
	defer p2.Close()
	p2.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	sameWrite := strings.Repeat("scroll line\r\n", 30) + "\x1b[20;1H\x1b_Ga=T,i=10,f=24,s=10,v=20,C=1;AAAA\x1b\\"
	p2.Write([]byte(sameWrite))
	if dps := p2.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneRow != 19 {
		t.Fatalf("D6 regression: same-write pre-scroll must not shift new placement (want row 19), got %+v", dps)
	}

	// D7 (H1): herdr-core alt-screen replacement paint (\x18\x1b[!p ... \x1b[?9001l)
	// must preserve active alt-screen direct placements; D7b: main paint preserves main placements.
	p2.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jreplayed primary\r\n\x1b[?9001l"))
	if dps := p2.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 10 {
		t.Fatalf("D7b regression: main-screen herdr-core replacement paint must preserve main placements, got %+v", dps)
	}
	p2.Write([]byte("\x1b[?1049h\x1b[1;1H\x1b_Ga=T,i=11,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p2.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jreplayed primary\r\n\x1b[?1049h\x1b[!palt frame\x1b[?9001l"))
	if dps := p2.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 11 {
		t.Fatalf("D7 regression: alt-screen herdr-core replacement paint must preserve alt placements, got %+v", dps)
	}

	// D7bs (r65i L1): main-screen direct placement + open Mode 2026 + main replacement paint
	// must keep the main placement across writeWithSyncLocked's DECSTR segment split.
	p3 := NewPaneVT(80, 24, 100)
	defer p3.Close()
	sink3 := &testGraphicsSink{}
	p3.SetGraphicsConfig(true, 10, 20, sink3)
	p3.Write([]byte("\x1b[5;5H\x1b_Ga=T,i=20,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p3.Write([]byte("\x1b[?2026h"))
	p3.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jreplayed main under sync\x1b[?9001l"))
	if dps := p3.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 20 {
		t.Fatalf("D7bs regression: main-screen paint while Mode 2026 open lost placements: %+v", dps)
	}

	// D7f (r65i L2): app's own CSI 2 J coalesced BEFORE a herdr-core paint in one write
	// must clear the stale direct placement (suppression activates at \x18\x1b[!p, not whole batch).
	p3.Write([]byte("\x1b[2J\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jpost-clear paint\x1b[?9001l"))
	if dps := p3.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("D7f regression: app ED2 before herdr-core paint in same write must clear placement, got %+v", dps)
	}

	// r66 M1 probes: multi-frame split paints, trailing app clear, and bare app DECSTR.
	// S1: alt-screen paint split mid-primary across two writes -> placement survives.
	p4 := NewPaneVT(80, 24, 100)
	defer p4.Close()
	p4.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	p4.Write([]byte("\x1b[?1049h\x1b[1;1H\x1b_Ga=T,i=30,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p4.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jprimary part 1"))
	p4.Write([]byte(" primary part 2\r\n\x1b[?1049h\x1b[!palt frame\x1b[?9001l"))
	if dps := p4.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 30 {
		t.Fatalf("S1 regression: split alt-screen paint lost placement: %+v", dps)
	}

	// S4: realistic ~160 KB alt-screen paint fed in 16 KiB FrameData chunks -> placement survives.
	bigPrimary := strings.Repeat("\x1b[38;2;120;180;240mX", 8000) // ~160 KB
	fullPaint := []byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2J" + bigPrimary + "\x1b[?1049h\x1b[!palt body\x1b[?9001h")
	for off := 0; off < len(fullPaint); off += 16 * 1024 {
		end := min(off+16*1024, len(fullPaint))
		p4.Write(fullPaint[off:end])
	}
	if dps := p4.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 30 {
		t.Fatalf("S4 regression: 160KB chunked recovery paint lost placement: %+v", dps)
	}

	// T1: paint + ?9001l + trailing app CSI 2 J in ONE write -> trailing app clear takes effect.
	p4.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[H\x1b[2Jpri\x1b[?1049h\x1b[!palt\x1b[?9001l\x1b[2J"))
	if dps := p4.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("T1 regression: app ED2 after ?9001l in same write must clear placement, got %+v", dps)
	}

	// S3: main-screen paint split right after leading \x18\x1b[!p (and split ?9001l across frames).
	p5 := NewPaneVT(80, 24, 100)
	defer p5.Close()
	p5.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	p5.Write([]byte("\x1b[3;3H\x1b_Ga=T,i=40,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p5.Write([]byte("\x18\x1b"))
	p5.Write([]byte("[!p"))
	p5.Write([]byte("\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jmain replay\x1b[?900"))
	p5.Write([]byte("1l"))
	if dps := p5.DirectPlacementsSnapshot(); len(dps) != 1 || dps[0].PaneID != 40 {
		t.Fatalf("S3 regression: split start/end main paint lost placement: %+v", dps)
	}

	// S5: bare app DECSTR + ED2 (without leading CAN 0x18, e.g. tput init) must NOT suppress clear.
	p5.Write([]byte("\x1b[!p\x1b[2J"))
	if dps := p5.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("S5 regression: bare app DECSTR+ED2 must clear placement, got %+v", dps)
	}

	// D7c: alt-screen program exited during dropped backlog; split recovery paint lands on main -> alt placements cleared.
	p5.Write([]byte("\x1b[?1049h\x1b[1;1H\x1b_Ga=T,i=41,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p5.Write([]byte("\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2Jshell prompt "))
	p5.Write([]byte("ready\x1b[?9001l"))
	p5.Write([]byte("\x1b[?1049h"))
	if dps := p5.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("D7c regression: alt placement must not resurrect after paint landed on main, got %+v", dps)
	}
}

func TestKittyRehydrateHostGraphicsStaticAndEvictsNonRetained(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) { replies = append(replies, string(b)) })
	p.SetGraphicsConfig(true, 10, 20, sink)

	// 1. Transmit-only retained image (a=t, i=1).
	p.Write([]byte("\x1b_Ga=t,i=1,f=24,s=1,v=1;AAAA\x1b\\"))
	// 2. Virtual U=1 retained image (a=T, U=1, i=2).
	p.Write([]byte("\x1b_Ga=T,U=1,i=2,p=7,f=24,s=1,v=1,c=2,r=1;BBBB\x1b\\"))
	// 3. Static C=0 inline numbered image (i=3) and anonymous C=0 inline image.
	p.Write([]byte("\x1b[3;1H\x1b_Ga=T,i=3,f=24,s=10,v=20;CCCC\x1b\\"))
	p.Write([]byte("\x1b[5;1H\x1b_Ga=T,f=24,s=10,v=20;DDDD\x1b\\"))
	// 4. Direct C=1 streaming image (i=4) — NOT retained, must evict cleanly on rehydration.
	p.Write([]byte("\x1b[7;1H\x1b_Ga=T,i=4,f=24,s=10,v=20,C=1;EEEE\x1b\\"))
	_ = sink.drain()
	replies = nil

	evicted := p.RehydrateHostGraphics()
	if !evicted {
		t.Fatalf("expected evicted=true because non-retained direct C=1 image i=4 was evicted")
	}

	batches := sink.drain()
	var combined strings.Builder
	for _, b := range batches {
		combined.Write(b.Payload)
	}
	wire := combined.String()
	for _, want := range []string{";AAAA\x1b\\", ";BBBB\x1b\\", ";CCCC\x1b\\", ";DDDD\x1b\\"} {
		if !strings.Contains(wire, want) {
			t.Fatalf("rehydration missing retained payload %q in %q", want, wire)
		}
	}
	if strings.Contains(wire, ";EEEE\x1b\\") {
		t.Fatalf("non-retained direct C=1 image must not be re-uploaded, got %q", wire)
	}
	if dps := p.DirectPlacementsSnapshot(); len(dps) != 0 {
		t.Fatalf("non-retained direct C=1 placement must be evicted, got %+v", dps)
	}

	// Transmit-only image i=1 must still be placeable after rehydration; evicted i=4 must ENOENT.
	p.Write([]byte("\x1b_Ga=p,i=1,p=9,U=1,c=1,r=1\x1b\\"))
	p.Write([]byte("\x1b_Ga=p,i=4,p=1,U=1,c=1,r=1\x1b\\"))
	if len(replies) != 2 || replies[0] != "\x1b_Gi=1,p=9;OK\x1b\\" || !strings.Contains(replies[1], "ENOENT") {
		t.Fatalf("post-rehydrate a=p replies = %v, want [OK, ENOENT]", replies)
	}
}

func directPlacementRowByID(dps []DirectPlacement) map[uint32]int {
	m := make(map[uint32]int, len(dps))
	for _, dp := range dps {
		m[dp.PaneID] = dp.PaneRow
	}
	return m
}

func TestKittyDirectPlacementDECSTBMScrollRegions(t *testing.T) {
	// Part 1: Alt-screen DECSTBM [2, 10) (CSI 3;10r) across LF, IND, SD, RI, IL, DL, SU, and auto-wrap.
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	p.SetGraphicsConfig(true, 10, 20, sink)

	p.Write([]byte("\x1b[?1049h\x1b[3;10r"))
	// Place header (row 0), body (rows 3 and 7), footer (row 12), plus anonymous at row 2.
	p.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[4;1H\x1b_Ga=T,i=2,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[8;1H\x1b_Ga=T,i=3,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[13;1H\x1b_Ga=T,i=4,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[3;5H\x1b_Ga=T,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	_ = sink.drain()

	// LF at bottom margin (row 9 = 1-based 10): anonymous at row 2 drops (d=I emitted),
	// i=2 shifts 3->2, i=3 shifts 7->6, header i=1 (0) and footer i=4 (12) stay untouched.
	p.Write([]byte("\x1b[10;1H\n"))
	rows := directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 4 || rows[1] != 0 || rows[2] != 2 || rows[3] != 6 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM LF: rows = %v, want {1:0 2:2 3:6 4:12}", rows)
	}
	var sawAnonDel bool
	for _, b := range sink.drain() {
		if b.Kind == HostGraphicDelete {
			sawAnonDel = true
		}
	}
	if !sawAnonDel {
		t.Fatalf("expected anonymous direct placement dropped by DECSTBM LF to enqueue HostGraphicDelete")
	}

	// IND (ESC D) at bottom margin: i=2 (2->1 < 2) drops, i=3 shifts 6->5, header/footer untouched.
	p.Write([]byte("\x1b[10;1H\x1bD"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[3] != 5 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM IND: rows = %v, want {1:0 3:5 4:12}", rows)
	}

	// SD 2 (CSI 2 T): i=3 shifts 5->7, header/footer untouched.
	p.Write([]byte("\x1b[2T"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[3] != 7 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM SD 2: rows = %v, want {1:0 3:7 4:12}", rows)
	}

	// RI (ESC M) at top margin (row 2 = 1-based 3): i=3 shifts 7->8.
	p.Write([]byte("\x1b[3;1H\x1bM"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[3] != 8 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM RI: rows = %v, want {1:0 3:8 4:12}", rows)
	}

	// IL (CSI L) at row 6 (1-based 7): i=5 at row 4 stays untouched, i=3 shifts 8->9, then next IL drops i=3.
	p.Write([]byte("\x1b[5;1H\x1b_Ga=T,i=5,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[7;1H\x1b[1L"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 4 || rows[1] != 0 || rows[5] != 4 || rows[3] != 9 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM IL 1: rows = %v, want {1:0 3:9 4:12 5:4}", rows)
	}
	p.Write([]byte("\x1b[7;1H\x1b[1L"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[5] != 4 || rows[4] != 12 {
		t.Fatalf("after second alt DECSTBM IL 1: rows = %v, want {1:0 4:12 5:4}", rows)
	}

	// DL 2 (CSI 2 M) at row 3 (1-based 4): i=6 at row 2 stays untouched, i=5 at row 4 drops (4-2=2<3), i=8 at row 7 shifts 7->5.
	p.Write([]byte("\x1b[3;1H\x1b_Ga=T,i=6,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[8;1H\x1b_Ga=T,i=8,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p.Write([]byte("\x1b[4;1H\x1b[2M"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 4 || rows[1] != 0 || rows[6] != 2 || rows[8] != 5 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM DL 2: rows = %v, want {1:0 4:12 6:2 8:5}", rows)
	}

	// SU 2 (CSI 2 S): i=6 drops (2-2=0<2), i=8 shifts 5->3.
	p.Write([]byte("\x1b[2S"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[8] != 3 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM SU 2: rows = %v, want {1:0 4:12 8:3}", rows)
	}

	// Auto-wrap at bottom-right of alt-screen DECSTBM (row 9, col 79 + 2 chars): i=8 shifts 3->2.
	p.Write([]byte("\x1b[10;80HXY"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[1] != 0 || rows[8] != 2 || rows[4] != 12 {
		t.Fatalf("after alt DECSTBM bottom-right auto-wrap: rows = %v, want {1:0 4:12 8:2}", rows)
	}

	// Regression E1: no-op DECSC/DECRC (ESC 7 / ESC 8) or SCOSC/SCORC (CSI s / CSI u) at
	// bottom-right must NOT leave suppressAltWrap stale and swallow the next auto-wrap scroll.
	pE1 := NewPaneVT(20, 10, 100)
	defer pE1.Close()
	pE1.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	pE1.Write([]byte("\x1b[?1049h\x1b[5;1H\x1b_Ga=T,i=9,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	pE1.Write([]byte("\x1b[10;20Hx\x1b7\x1b8z"))
	rows = directPlacementRowByID(pE1.DirectPlacementsSnapshot())
	if rows[9] != 3 {
		t.Fatalf("E1 regression: no-op ESC7/ESC8 before wrap swallowed scroll, rows = %v, want {9:3}", rows)
	}
	pE1.Write([]byte("\x1b[10;20Hx\x1b[s\x1b[uz"))
	rows = directPlacementRowByID(pE1.DirectPlacementsSnapshot())
	if rows[9] != 2 {
		t.Fatalf("E1 regression: no-op CSI s/u before wrap swallowed scroll, rows = %v, want {9:2}", rows)
	}

	// Part 2: Main-screen DECSTBM [2, 10) must NOT double-shift with scrollback pushes.
	p2 := NewPaneVT(80, 24, 100)
	defer p2.Close()
	p2.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	p2.Write([]byte("\x1b[3;10r"))
	p2.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=10,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p2.Write([]byte("\x1b[6;1H\x1b_Ga=T,i=11,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))
	p2.Write([]byte("\x1b[13;1H\x1b_Ga=T,i=12,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))

	// Single write: 2 LFs at bottom margin + SU 1 (3 total scroll-up lines, all push scrollback).
	p2.Write([]byte("\x1b[10;1H\n\n\x1b[1S"))
	rows = directPlacementRowByID(p2.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[10] != 0 || rows[11] != 2 || rows[12] != 12 {
		t.Fatalf("main DECSTBM 2xLF+SU1 (must not double-shift): rows = %v, want {10:0 11:2 12:12}", rows)
	}

	// SD 2 (2->4), RI at top (4->5), IL 1 at row 5 (5->6), DL 1 at row 4 (6->5).
	p2.Write([]byte("\x1b[2T\x1b[3;1H\x1bM\x1b[6;1H\x1b[1L\x1b[5;1H\x1b[1M"))
	rows = directPlacementRowByID(p2.DirectPlacementsSnapshot())
	if len(rows) != 3 || rows[10] != 0 || rows[11] != 5 || rows[12] != 12 {
		t.Fatalf("main DECSTBM SD+RI+IL+DL: rows = %v, want {10:0 11:5 12:12}", rows)
	}

	// Part 3: Narrow DECSLRM (?69h + CSI 10;30s): placement outside [9, 30) stays untouched.
	p3 := NewPaneVT(80, 24, 100)
	defer p3.Close()
	p3.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
	p3.Write([]byte("\x1b[?69h\x1b[3;10r\x1b[10;30s"))
	p3.Write([]byte("\x1b[6;3H\x1b_Ga=T,i=20,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))  // col 2 (outside)
	p3.Write([]byte("\x1b[6;16H\x1b_Ga=T,i=21,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\")) // col 15 (inside)
	p3.Write([]byte("\x1b[10;16H\n\x1b[1S"))
	rows = directPlacementRowByID(p3.DirectPlacementsSnapshot())
	if len(rows) != 2 || rows[20] != 5 || rows[21] != 3 {
		t.Fatalf("DECSLRM narrow scroll: rows = %v, want {20:5 21:3}", rows)
	}
}

func TestReplacementPaintRISPreservesCarriedBytes(t *testing.T) {
	// gh#51 (a): RIS (ESC c) inside a CAN+header paint envelope must not drop
	// carried trailing win32-prefix bytes across split writes.
	header := "\x18\x1b[!p\x1b[?1049l\x1b[?1047l\x1b[?47l\x1b[H\x1b[2J"
	part1 := header + "x\x1bcABC\x1b[?"
	part2 := "25lDEF\x1b[?9001l"

	run := func(chunks ...string) (line string, cx, cy int, vis bool, carryLen int, inPaint bool) {
		p := NewPaneVT(80, 24, 100)
		defer p.Close()
		p.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})
		for _, c := range chunks {
			p.Write([]byte(c))
		}
		cx, cy, vis, _ = p.Cursor()
		p.mu.Lock()
		carryLen = len(p.replEndCarry)
		inPaint = p.inReplacementPaint
		p.mu.Unlock()
		return strings.TrimRight(p.LineText(0), " "), cx, cy, vis, carryLen, inPaint
	}

	wantLine, wantX, wantY, wantVis, _, _ := run(part1 + part2)
	if wantLine != "ABCDEF" || wantX != 6 || wantY != 0 || wantVis {
		t.Fatalf("unsplit baseline = (%q, %d,%d, vis=%v), want (ABCDEF, 6,0, vis=false)", wantLine, wantX, wantY, wantVis)
	}

	gotLine, gotX, gotY, gotVis, carryLen, inPaint := run(part1, part2)
	if gotLine != wantLine || gotX != wantX || gotY != wantY || gotVis != wantVis || carryLen != 0 || inPaint {
		t.Fatalf("split RIS paint = (%q, %d,%d, vis=%v, carry=%d, inPaint=%v), want (%q, %d,%d, vis=%v, carry=0, inPaint=false)",
			gotLine, gotX, gotY, gotVis, carryLen, inPaint, wantLine, wantX, wantY, wantVis)
	}

	// Exhaustive 2-way split check across the compact envelope as well.
	compact := "\x18\x1b[!px\x1bcABC\x1b[?25lDEF\x1b[?9001l"
	for split := 1; split < len(compact); split++ {
		l, x, y, v, cl, ip := run(compact[:split], compact[split:])
		if l != wantLine || x != wantX || y != wantY || v != wantVis || cl != 0 || ip {
			t.Fatalf("split=%d (%q | %q): got (%q, %d,%d, vis=%v, carry=%d, inPaint=%v), want (%q, %d,%d, vis=%v, carry=0, inPaint=false)",
				split, compact[:split], compact[split:], l, x, y, v, cl, ip, wantLine, wantX, wantY, wantVis)
		}
	}

	// Carried ESC[? after RIS must also reach keyboard/mouse mode scanning on the next write.
	pMouse := NewPaneVT(80, 24, 100)
	defer pMouse.Close()
	pMouse.Write([]byte(header + "x\x1bcABC\x1b[?"))
	pMouse.Write([]byte("1000h\x1b[?1006hDEF\x1b[?9001l"))
	if got := strings.TrimRight(pMouse.LineText(0), " "); got != "ABCDEF" {
		t.Fatalf("split RIS + mouse mode line = %q, want ABCDEF", got)
	}
	if !pMouse.MouseTrackingEnabled() {
		t.Fatal("expected split ESC[? + 1000h after RIS inside paint to enable mouse tracking")
	}
}

func TestKittyDirectPlacementMidChunkDECSLRM(t *testing.T) {
	// gh#51 (b): When DECLRMM (?69h) was enabled in an earlier chunk (full-width margins),
	// a later chunk setting narrow DECSLRM (CSI Pl;Pr s — no ESC[?) and line-feeding at the
	// bottom margin must not stay on the full-width fast path.
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	p.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})

	// Chunk 1: enable DECLRMM (margins remain full-width 0..80) and place images.
	p.Write([]byte("\x1b[?69h"))
	p.Write([]byte("\x1b[6;3H\x1b_Ga=T,i=30,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))  // col 2 (outside [9, 30))
	p.Write([]byte("\x1b[6;16H\x1b_Ga=T,i=31,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\")) // col 15 (inside [9, 30))

	// Chunk 2 (no ESC[?): narrow DECSLRM to cols 10..30 and emit 2 LFs at bottom row 24 inside margin.
	p.Write([]byte("\x1b[10;30s\x1b[24;16H\n\n"))
	rows := directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 2 || rows[30] != 5 || rows[31] != 3 {
		t.Fatalf("mid-chunk narrow DECSLRM 2xLF: rows = %v, want {30:5 31:3}", rows)
	}

	// Chunk 3 (no ESC[?): reset to full-width, re-narrow + 1 LF, then widen + 1 full-width LF.
	// Narrow LF shifts only i=31 (3->2); full-width LF shifts both via scrollback (30: 5->4, 31: 2->1) without double-shift.
	p.Write([]byte("\x1b[1;80s"))
	p.Write([]byte("\x1b[10;30s\x1b[24;16H\n\x1b[1;80s\x1b[24;1H\n"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 2 || rows[30] != 4 || rows[31] != 1 {
		t.Fatalf("mid-chunk narrow+widen DECSLRM (no double-shift): rows = %v, want {30:4 31:1}", rows)
	}
}

func TestKittyFlushPendingDirectPlacementsRespectsDECSTBM(t *testing.T) {
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	p.SetGraphicsConfig(true, 10, 20, &testGraphicsSink{})

	// Alt screen with DECSTBM [2, 10) (1-based 3..10).
	p.Write([]byte("\x1b[?1049h\x1b[3;10r"))
	p.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))  // header row 0
	p.Write([]byte("\x1b[6;1H\x1b_Ga=T,i=2,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\"))  // body row 5
	p.Write([]byte("\x1b[13;1H\x1b_Ga=T,i=3,f=24,s=10,v=20,C=1,z=0;AAAA\x1b\\")) // footer row 12

	// Place a 3-row C=0 direct image at bottom of scroll region (row 9 = 1-based 10).
	// Must scroll [2, 10) up by 2 (NOT full screen), moving i=2 (5->3) and i=4 (9->7),
	// leaving header i=1 (0) and footer i=3 (12) untouched, and placing cursor at (10, 9).
	p.Write([]byte("\x1b[10;1H\x1b_Ga=T,i=4,f=24,s=100,v=60,c=10,r=3,z=0;AAAA\x1b\\"))
	rows := directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 4 || rows[1] != 0 || rows[2] != 3 || rows[4] != 7 || rows[3] != 12 {
		t.Fatalf("after C=0 3-row at DECSTBM bottom: rows = %v, want {1:0 2:3 3:12 4:7}", rows)
	}
	cx, cy, _, _ := p.Cursor()
	if cx != 10 || cy != 9 {
		t.Fatalf("cursor after C=0 3-row at DECSTBM bottom = (%d,%d), want (10,9)", cx, cy)
	}

	// Full-width C=0 1-row placement at bottom margin wraps endCol>=80 -> scrolls [2, 10) by 1.
	p.Write([]byte("\x1b[10;1H\x1b_Ga=T,i=5,f=24,s=800,v=20,c=80,r=1,z=0;AAAA\x1b\\"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if len(rows) != 5 || rows[1] != 0 || rows[2] != 2 || rows[4] != 6 || rows[5] != 8 || rows[3] != 12 {
		t.Fatalf("after full-width C=0 wrap at DECSTBM bottom: rows = %v, want {1:0 2:2 3:12 4:6 5:8}", rows)
	}
	cx, cy, _, _ = p.Cursor()
	if cx != 0 || cy != 9 {
		t.Fatalf("cursor after full-width C=0 wrap at DECSTBM bottom = (%d,%d), want (0,9)", cx, cy)
	}

	// DECOM (?6h) origin mode: CUP emitted by flushPendingDirectPlacementsLocked must be margin-relative.
	p.Write([]byte("\x1b[?6h\x1b[2;1H\x1b_Ga=T,i=6,f=24,s=50,v=40,c=5,r=2,z=0;AAAA\x1b\\"))
	cx, cy, _, _ = p.Cursor()
	if cx != 5 || cy != 4 {
		t.Fatalf("cursor under DECOM after C=0 placement = (%d,%d), want (5,4)", cx, cy)
	}

	// Cursor outside scroll region (footer row 14) with tall C=0 placement must NOT scroll [2, 10).
	p.Write([]byte("\x1b[?6l\x1b[15;1H\x1b_Ga=T,i=7,f=24,s=50,v=240,c=5,r=12,z=0;AAAA\x1b\\"))
	rows = directPlacementRowByID(p.DirectPlacementsSnapshot())
	if rows[4] != 6 || rows[5] != 8 || rows[7] != 14 {
		t.Fatalf("C=0 placement outside DECSTBM must not scroll [2,10): rows = %v", rows)
	}
	cx, cy, _, _ = p.Cursor()
	if cx != 5 || cy != 23 {
		t.Fatalf("cursor after tall C=0 placement in footer = (%d,%d), want (5,23)", cx, cy)
	}
}

func BenchmarkPaneVTWriteKittyDirectInPlace(b *testing.B) {
	p := NewPaneVT(80, 30, 100)
	defer p.Close()
	sink := &discardGraphicsSink{nextID: 1}
	p.SetGraphicsConfig(true, 10, 20, sink)

	// Build a realistic ~128 KiB chunked (32 x 4096B) direct a=T frame payload (like terminal-browser).
	chunk := bytes.Repeat([]byte("QUFB"), 1024) // 4096 valid base64 bytes
	var frame bytes.Buffer
	frame.WriteString("\x1b[H")
	for i := 0; i < 32; i++ {
		switch i {
		case 0:
			frame.WriteString("\x1b_Ga=T,i=1,f=100,o=z,s=800,v=600,c=80,r=30,C=1,q=2,m=1;")
		case 31:
			frame.WriteString("\x1b_Gm=0;")
		default:
			frame.WriteString("\x1b_Gm=1;")
		}
		frame.Write(chunk)
		frame.WriteString("\x1b\\")
	}
	payload := frame.Bytes()

	// Warm up initial image creation & placeholder stamp.
	p.Write(payload)

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Write(payload)
	}
}

type discardGraphicsSink struct {
	nextID uint32
}

func (s *discardGraphicsSink) AllocHostID() uint32 {
	id := s.nextID
	s.nextID++
	return id
}

func (s *discardGraphicsSink) EnqueueGraphics(HostGraphicBatch) bool { return true }
