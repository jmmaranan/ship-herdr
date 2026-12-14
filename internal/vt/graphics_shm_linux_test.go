//go:build linux

package vt

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withTestShmDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := localShmDir
	localShmDir = dir
	t.Cleanup(func() { localShmDir = prev })
	return dir
}

func TestKittyGraphicsLocalShmProbeConfinementAndTransport(t *testing.T) {
	shmDir := withTestShmDir(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) { replies = append(replies, string(b)) })
	p.SetGraphicsConfig(true, 10, 20, sink)

	// 1. With shmEnabled=false, a=q,t=s returns ENOTSUP and leaves the file untouched.
	probePath := filepath.Join(shmDir, "probe1")
	if err := os.WriteFile(probePath, []byte{1, 2, 3, 4}, 0o600); err != nil {
		t.Fatal(err)
	}
	probeB64 := base64.StdEncoding.EncodeToString([]byte("/probe1"))
	p.Write([]byte("\x1b_Gi=299,a=q,t=s,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOTSUP") {
		t.Fatalf("disabled shm a=q,t=s = %v, want ENOTSUP", replies)
	}
	if _, err := os.Stat(probePath); err != nil {
		t.Fatalf("disabled shm must not unlink probe file: %v", err)
	}
	replies = nil

	// 2. Enable local shm: valid a=q,t=s replies OK and unlinks the probe object.
	p.SetGraphicsShmEnabled(true)
	p.Write([]byte("\x1b_Gi=299,a=q,t=s,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=299;OK\x1b\\" {
		t.Fatalf("enabled shm a=q,t=s = %v, want OK", replies)
	}
	if _, err := os.Stat(probePath); !os.IsNotExist(err) {
		t.Fatalf("a=q,t=s must unlink verified probe object, stat err=%v", err)
	}
	replies = nil

	// 3. Missing shm object replies ENOENT.
	p.Write([]byte("\x1b_Gi=299,a=q,t=s,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOENT") {
		t.Fatalf("missing shm a=q,t=s = %v, want ENOENT", replies)
	}
	replies = nil

	// 4. Security confinement: symlinks, directories, traversal, and bad characters are rejected
	//    with EINVAL and NEVER unlinked.
	symPath := filepath.Join(shmDir, "escape-sym")
	if err := os.Symlink(outsideFile, symPath); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(shmDir, "subdir")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	badNames := []string{
		"/escape-sym",
		"/subdir",
		"/../secret",
		"/a/b",
		"..",
		".",
		"/etc/passwd",
		"/bad name",
		"/bad;name",
	}
	for _, name := range badNames {
		b64 := base64.StdEncoding.EncodeToString([]byte(name))
		p.Write([]byte("\x1b_Gi=301,a=q,t=s,f=32,s=1,v=1;" + b64 + "\x1b\\"))
		if len(replies) != 1 || !strings.Contains(replies[0], "EINVAL") {
			t.Fatalf("bad shm name %q -> replies=%v, want EINVAL", name, replies)
		}
		replies = nil
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("symlink target outside shmDir was damaged: %v", err)
	}
	if _, err := os.Lstat(symPath); err != nil {
		t.Fatalf("symlink inside shmDir should not be unlinked on rejection: %v", err)
	}

	// 5. File (t=f) and temp-file (t=t) remain ENOTSUP even when t=s is enabled.
	p.Write([]byte("\x1b_Gi=300,a=q,t=f,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	p.Write([]byte("\x1b_Gi=302,a=q,t=t,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	if len(replies) != 2 || !strings.Contains(replies[0], "ENOTSUP") || !strings.Contains(replies[1], "ENOTSUP") {
		t.Fatalf("t=f/t=t must remain ENOTSUP, got %v", replies)
	}
	replies = nil

	// 6. Direct a=T,t=s forwards t=s + S + O + q=2, sets ShmName, leaves file for host, and stamps placeholders.
	framePath := filepath.Join(shmDir, "pixel-frame-1")
	if err := os.WriteFile(framePath, make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	frameB64 := base64.StdEncoding.EncodeToString([]byte("/pixel-frame-1"))
	p.Write([]byte("\x1b_Ga=T,t=s,f=32,s=40,v=40,S=6400,O=16,C=1,i=1;" + frameB64 + "\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=1;OK\x1b\\" {
		t.Fatalf("a=T,t=s replies = %v, want OK", replies)
	}
	batches := sink.drain()
	if len(batches) != 1 {
		t.Fatalf("expected 1 batch, got %d", len(batches))
	}
	gotSeq := string(batches[0].Payload)
	if !strings.Contains(gotSeq, ",t=s,f=32,s=40,v=40,S=6400,O=16,q=2;"+frameB64+"\x1b\\") {
		t.Fatalf("unexpected host t=s transmit sequence: %q", gotSeq)
	}
	if batches[0].ShmName != "pixel-frame-1" {
		t.Fatalf("ShmName = %q, want pixel-frame-1", batches[0].ShmName)
	}
	if _, err := os.Stat(framePath); err != nil {
		t.Fatalf("accepted t=s file must remain for host terminal to mmap/unlink: %v", err)
	}
	replies = nil

	// 7. Dirty-rect a=f,t=s forwards t=s + S + O + X + r + x/y/s/v and sets RectKey + ShmName.
	patchPath := filepath.Join(shmDir, "pixel-patch-2")
	if err := os.WriteFile(patchPath, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	patchB64 := base64.StdEncoding.EncodeToString([]byte("/pixel-patch-2"))
	p.Write([]byte("\x1b_Ga=f,t=s,f=32,i=1,r=1,X=1,x=10,y=20,s=40,v=30,S=4800,O=8;" + patchB64 + "\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=1;OK\x1b\\" {
		t.Fatalf("a=f,t=s replies = %v, want OK", replies)
	}
	batches = sink.drain()
	if len(batches) != 1 {
		t.Fatalf("expected 1 a=f batch, got %d", len(batches))
	}
	if batches[0].RectKey != [4]uint32{10, 20, 40, 30} || batches[0].ShmName != "pixel-patch-2" {
		t.Fatalf("unexpected a=f batch metadata: rect=%v shm=%q", batches[0].RectKey, batches[0].ShmName)
	}
	if got := string(batches[0].Payload); !strings.Contains(got, ",t=s,f=32,s=40,v=30,S=4800,O=8,x=10,y=20,r=1,X=1,q=2;"+patchB64+"\x1b\\") {
		t.Fatalf("unexpected host a=f,t=s sequence: %q", got)
	}
	replies = nil

	// 8. Backpressure rejection on a=T,t=s or a=f,t=s unlinks the shm file so /dev/shm never leaks.
	sink.reject = true
	dropPath := filepath.Join(shmDir, "pixel-drop-3")
	if err := os.WriteFile(dropPath, make([]byte, 16), 0o600); err != nil {
		t.Fatal(err)
	}
	dropB64 := base64.StdEncoding.EncodeToString([]byte("/pixel-drop-3"))
	p.Write([]byte("\x1b_Ga=T,t=s,f=32,s=10,v=10,i=2;" + dropB64 + "\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOMEM") {
		t.Fatalf("rejected a=T,t=s replies = %v, want ENOMEM", replies)
	}
	if _, err := os.Stat(dropPath); !os.IsNotExist(err) {
		t.Fatalf("rejected a=T,t=s must unlink shm object to avoid leak, err=%v", err)
	}
	sink.reject = false
	replies = nil

	// 9. PNG in shm without explicit s/v peeks IHDR dimensions cleanly.
	var pngHdr [24]byte
	copy(pngHdr[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(pngHdr[8:12], 13)
	copy(pngHdr[12:16], []byte("IHDR"))
	binary.BigEndian.PutUint32(pngHdr[16:20], 30) // 3 cols at cellPxW=10
	binary.BigEndian.PutUint32(pngHdr[20:24], 40) // 2 rows at cellPxH=20
	pngPath := filepath.Join(shmDir, "pixel-png-4")
	if err := os.WriteFile(pngPath, pngHdr[:], 0o600); err != nil {
		t.Fatal(err)
	}
	pngB64 := base64.StdEncoding.EncodeToString([]byte("/pixel-png-4"))
	p.Write([]byte("\x1b[H\x1b_Ga=T,t=s,f=100,C=1,i=9;" + pngB64 + "\x1b\\"))
	if pw, ph, ok := PeekLocalShmPNGDimensions("pixel-png-4", 0); !ok || pw != 30 || ph != 40 {
		t.Fatalf("PeekLocalShmPNGDimensions = (%d,%d,%v), want (30,40,true)", pw, ph, ok)
	}

	// 10. CreateLocalShmProbe creates a 0600 4-byte file and cleanup removes it cleanly.
	shmPath, base, cleanup, ok := CreateLocalShmProbe()
	if !ok || !strings.HasPrefix(shmPath, "/") || base == "" {
		t.Fatalf("CreateLocalShmProbe failed: path=%q base=%q ok=%v", shmPath, base, ok)
	}
	info, err := os.Stat(filepath.Join(shmDir, base))
	if err != nil || info.Size() != 4 || info.Mode().Perm() != 0o600 {
		t.Fatalf("probe file stat unexpected: info=%v err=%v", info, err)
	}
	cleanup()
	if _, err := os.Stat(filepath.Join(shmDir, base)); !os.IsNotExist(err) {
		t.Fatalf("probe cleanup must remove file, err=%v", err)
	}
}
