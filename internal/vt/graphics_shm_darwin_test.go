//go:build darwin && (arm64 || amd64)

package vt

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func createTestDarwinShm(t *testing.T, base string, data []byte) string {
	t.Helper()
	shmName := "/" + base
	_ = darwinShmUnlink(shmName)
	fd, err := darwinShmOpen(shmName, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		t.Fatalf("darwinShmOpen(%q): %v", shmName, err)
	}
	if err := unix.Ftruncate(fd, int64(len(data))); err != nil {
		_ = unix.Close(fd)
		_ = darwinShmUnlink(shmName)
		t.Fatalf("Ftruncate(%q): %v", shmName, err)
	}
	if len(data) > 0 {
		mapped, err := unix.Mmap(fd, 0, len(data), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			_ = unix.Close(fd)
			_ = darwinShmUnlink(shmName)
			t.Fatalf("Mmap(%q): %v", shmName, err)
		}
		copy(mapped, data)
		_ = unix.Munmap(mapped)
	}
	if err := unix.Close(fd); err != nil {
		_ = darwinShmUnlink(shmName)
		t.Fatalf("Close(%q): %v", shmName, err)
	}
	t.Cleanup(func() { _ = darwinShmUnlink(shmName) })
	return shmName
}

func TestDarwinLocalShmProbeValidationPeekAndTransport(t *testing.T) {
	if !LocalShmSupported() {
		t.Fatal("LocalShmSupported() = false on darwin, want true")
	}

	// 1. CreateLocalShmProbe creates a short (<=31 byte) 4-byte shm object and cleanup removes it.
	shmPath, base, cleanup, ok := CreateLocalShmProbe()
	if !ok || !strings.HasPrefix(shmPath, "/") || len(shmPath) > 31 || base == "" {
		t.Fatalf("CreateLocalShmProbe = (%q,%q,%v), want valid <=31-byte name", shmPath, base, ok)
	}
	gotBase, err := ValidateLocalShmB64([]byte(base64.StdEncoding.EncodeToString([]byte(shmPath))))
	if err != nil || gotBase != base {
		t.Fatalf("ValidateLocalShmB64(probe) = (%q,%v), want (%q,nil)", gotBase, err, base)
	}
	cleanup()
	if _, err := ValidateLocalShmB64([]byte(base64.StdEncoding.EncodeToString([]byte(shmPath)))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after cleanup ValidateLocalShmB64 err = %v, want os.ErrNotExist", err)
	}

	// 2. Reject invalid names (including >30-char macOS PSHMNAMLEN overflow).
	badNames := []string{
		"",
		"/",
		".",
		"..",
		"/../secret",
		"/a/b",
		"/bad name",
		"/" + strings.Repeat("a", 31),
	}
	for _, name := range badNames {
		b64 := base64.StdEncoding.EncodeToString([]byte(name))
		if _, err := ValidateLocalShmB64([]byte(b64)); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("bad name %q -> err=%v, want invalid shm error", name, err)
		}
	}

	// 3. PNG IHDR mmap peek works at offset 0 and non-zero offset.
	var pngHdr [24]byte
	copy(pngHdr[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(pngHdr[8:12], 13)
	copy(pngHdr[12:16], []byte("IHDR"))
	binary.BigEndian.PutUint32(pngHdr[16:20], 64)
	binary.BigEndian.PutUint32(pngHdr[20:24], 48)
	buf := make([]byte, 32+24)
	copy(buf[32:], pngHdr[:])
	pngBase := "sp-test-png-hdr"
	createTestDarwinShm(t, pngBase, buf)
	if pw, ph, ok := PeekLocalShmPNGDimensions(pngBase, 32); !ok || pw != 64 || ph != 48 {
		t.Fatalf("PeekLocalShmPNGDimensions = (%d,%d,%v), want (64,48,true)", pw, ph, ok)
	}

	// 4. End-to-end PaneVT a=q, a=T, and rejected backpressure unlink on darwin.
	p := NewPaneVT(80, 24, 100)
	defer p.Close()
	sink := &testGraphicsSink{}
	var replies []string
	p.SetGraphicsReplyHandler(func(b []byte) { replies = append(replies, string(b)) })
	p.SetGraphicsConfig(true, 10, 20, sink)
	p.SetGraphicsShmEnabled(true)

	probeName := createTestDarwinShm(t, "sp-test-q", []byte{1, 2, 3, 4})
	probeB64 := base64.StdEncoding.EncodeToString([]byte(probeName))
	p.Write([]byte("\x1b_Gi=11,a=q,t=s,f=32,s=1,v=1;" + probeB64 + "\x1b\\"))
	if len(replies) != 1 || replies[0] != "\x1b_Gi=11;OK\x1b\\" {
		t.Fatalf("darwin a=q,t=s replies = %v, want OK", replies)
	}
	if _, err := ValidateLocalShmB64([]byte(probeB64)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("darwin a=q,t=s must unlink probe object, err=%v", err)
	}
	replies = nil

	sink.reject = true
	dropName := createTestDarwinShm(t, "sp-test-drop", []byte{1, 2, 3, 4})
	dropB64 := base64.StdEncoding.EncodeToString([]byte(dropName))
	p.Write([]byte("\x1b_Ga=T,t=s,f=32,s=1,v=1,i=12;" + dropB64 + "\x1b\\"))
	if len(replies) != 1 || !strings.Contains(replies[0], "ENOMEM") {
		t.Fatalf("rejected darwin a=T,t=s replies = %v, want ENOMEM", replies)
	}
	if _, err := ValidateLocalShmB64([]byte(dropB64)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected darwin a=T,t=s must unlink shm object, err=%v", err)
	}
}
