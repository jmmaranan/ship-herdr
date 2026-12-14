//go:build linux

package vt

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"syscall"
)

const linuxMaxShmBaseLen = 250

// localShmDir is the Linux POSIX shared-memory mountpoint (overridable in unit tests).
var localShmDir = "/dev/shm"

// LocalShmSupported reports whether this OS supports confined local POSIX shared-memory
// Kitty graphics passthrough (t=s).
func LocalShmSupported() bool { return true }

func verifyOwnedRegularInfo(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return errInvalidShm
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	uid := os.Getuid()
	if !ok || uid < 0 || uid > math.MaxUint32 || st.Uid != uint32(uid) {
		return errInvalidShm
	}
	return nil
}

func verifyOwnedRegularShm(root *os.Root, base string) error {
	info, err := root.Lstat(base)
	if err != nil {
		return err
	}
	return verifyOwnedRegularInfo(info)
}

// ValidateLocalShmB64 decodes and validates a base64-encoded POSIX shared-memory name
// against localShmDir via os.OpenRoot, verifying it exists as a regular file (never a
// symlink, directory, FIFO, or device) owned by the current UID.
func ValidateLocalShmB64(b64 []byte) (string, error) {
	decoded, ok := decodeShmB64(b64)
	if !ok {
		return "", errInvalidShm
	}
	base, ok := validateLocalShmName(decoded, linuxMaxShmBaseLen)
	if !ok {
		return "", errInvalidShm
	}
	root, err := os.OpenRoot(localShmDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	if err := verifyOwnedRegularShm(root, base); err != nil {
		return "", err
	}
	return base, nil
}

// PeekLocalShmPNGDimensions reads a 24-byte PNG IHDR header from a validated local shm
// object at the given byte offset (used when f=100,t=s omits explicit s/v/c/r).
func PeekLocalShmPNGDimensions(base string, offset uint32) (uint32, uint32, bool) {
	clean, ok := validateLocalShmName([]byte(base), linuxMaxShmBaseLen)
	if !ok {
		return 0, 0, false
	}
	root, err := os.OpenRoot(localShmDir)
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = root.Close() }()
	// Open non-blocking without following symlinks, then verify the opened fd via Stat()
	// to avoid any Lstat-to-Open TOCTOU against a racing FIFO or symlink swap.
	f, err := root.OpenFile(clean, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || verifyOwnedRegularInfo(info) != nil {
		return 0, 0, false
	}
	var raw [24]byte
	n, err := f.ReadAt(raw[:], int64(offset))
	if n < 24 || (err != nil && !errors.Is(err, io.EOF)) {
		return 0, 0, false
	}
	return parsePNGIHDRHeader(raw)
}

// CleanupDroppedShm safely unlinks a validated, user-owned regular file inside localShmDir
// when ship intercepts a t=s probe or discards a queued t=s batch before it reaches the host.
func CleanupDroppedShm(base string) {
	if base == "" {
		return
	}
	clean, ok := validateLocalShmName([]byte(base), linuxMaxShmBaseLen)
	if !ok {
		return
	}
	root, err := os.OpenRoot(localShmDir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	if err := verifyOwnedRegularShm(root, clean); err != nil {
		return
	}
	_ = root.Remove(clean)
}

// CreateLocalShmProbe creates a private 4-byte (1x1 RGBA) POSIX shared-memory object in
// localShmDir for the startup host capability probe (a=q,t=s). The returned cleanup func
// removes the object if the outer host terminal did not already unlink it.
func CreateLocalShmProbe() (shmPath string, base string, cleanup func(), ok bool) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", "", nil, false
	}
	base = fmt.Sprintf("ship-probe-%d-%s", os.Getpid(), hex.EncodeToString(rnd[:]))
	root, err := os.OpenRoot(localShmDir)
	if err != nil {
		return "", "", nil, false
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(base, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", nil, false
	}
	var pixel [4]byte
	_, werr := f.Write(pixel[:])
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = root.Remove(base)
		return "", "", nil, false
	}
	return "/" + base, base, func() { CleanupDroppedShm(base) }, true
}
