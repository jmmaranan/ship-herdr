//go:build linux

package vt

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"syscall"
)

var (
	// localShmDir is the Linux POSIX shared-memory mountpoint (overridable in unit tests).
	localShmDir = "/dev/shm"

	errInvalidShm = errors.New("invalid shared memory object")
)

// LocalShmSupported reports whether this OS supports confined local POSIX shared-memory
// Kitty graphics passthrough (t=s).
func LocalShmSupported() bool { return true }

// validateLocalShmName validates a decoded POSIX shared-memory object name, returning its
// clean single-component basename (without leading '/'). Rejects empty names, '.', '..',
// path separators, NULs, and any characters outside [A-Za-z0-9._-].
func validateLocalShmName(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > 250 {
		return "", false
	}
	if raw[0] == '/' {
		raw = raw[1:]
	}
	if len(raw) == 0 || (len(raw) == 1 && raw[0] == '.') || (len(raw) == 2 && raw[0] == '.' && raw[1] == '.') {
		return "", false
	}
	for _, c := range raw {
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' {
			return "", false
		}
	}
	return string(raw), true
}

func decodeShmB64(b64 []byte) ([]byte, bool) {
	if len(b64) == 0 || len(b64) > 512 {
		return nil, false
	}
	var out [512]byte
	var n int
	var err error
	if len(b64)%4 == 0 {
		n, err = base64.StdEncoding.Decode(out[:], b64)
	} else {
		n, err = base64.RawStdEncoding.Decode(out[:], b64)
	}
	if err != nil || n == 0 {
		return nil, false
	}
	return out[:n], true
}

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
	base, ok := validateLocalShmName(decoded)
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
	clean, ok := validateLocalShmName([]byte(base))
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

// CleanupDroppedShm safely unlinks a validated, user-owned regular file inside localShmDir
// when ship intercepts a t=s probe or discards a queued t=s batch before it reaches the host.
func CleanupDroppedShm(base string) {
	if base == "" {
		return
	}
	clean, ok := validateLocalShmName([]byte(base))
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
