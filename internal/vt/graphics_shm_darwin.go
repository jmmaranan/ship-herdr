//go:build darwin && (arm64 || amd64)

package vt

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS XNU enforces PSHMNAMLEN = 31 bytes including the leading '/' (30 basename chars).
const darwinMaxShmBaseLen = 30

// Implemented in Go's runtime (runtime/sys_darwin.go), matching golang.org/x/sys/unix.
//
//go:linkname darwinSyscall syscall.syscall
func darwinSyscall(fn, a1, a2, a3 uintptr) (r1, r2 uintptr, err syscall.Errno)

var libc_shm_open_trampoline_addr uintptr
var libc_shm_unlink_trampoline_addr uintptr

//go:cgo_import_dynamic libc_shm_open shm_open "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_shm_unlink shm_unlink "/usr/lib/libSystem.B.dylib"

func darwinShmOpen(name string, oflag int, perm uint32) (int, error) {
	p0, err := unix.BytePtrFromString(name)
	if err != nil {
		return -1, err
	}
	// #nosec G103 -- passes NUL-terminated validated POSIX shm name pointer to libSystem shm_open
	r0, _, e1 := darwinSyscall(libc_shm_open_trampoline_addr, uintptr(unsafe.Pointer(p0)), uintptr(oflag), uintptr(perm))
	runtime.KeepAlive(p0)
	if e1 != 0 {
		return -1, e1
	}
	if r0 > math.MaxInt {
		return -1, errInvalidShm
	}
	return int(r0), nil
}

func darwinShmUnlink(name string) error {
	p0, err := unix.BytePtrFromString(name)
	if err != nil {
		return err
	}
	// #nosec G103 -- passes NUL-terminated validated POSIX shm name pointer to libSystem shm_unlink
	_, _, e1 := darwinSyscall(libc_shm_unlink_trampoline_addr, uintptr(unsafe.Pointer(p0)), 0, 0)
	runtime.KeepAlive(p0)
	if e1 != 0 {
		return e1
	}
	return nil
}

// LocalShmSupported reports whether this OS supports confined local POSIX shared-memory
// Kitty graphics passthrough (t=s).
func LocalShmSupported() bool { return true }

func verifyOwnedDarwinShmFD(fd int) (unix.Stat_t, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return st, errInvalidShm
	}
	// XNU pshm_stat populates permission bits in st.Mode and leaves S_IFMT either 0 or S_IFREG.
	ft := st.Mode & unix.S_IFMT
	if ft != 0 && ft != unix.S_IFREG {
		return st, errInvalidShm
	}
	uid := os.Getuid()
	if uid < 0 || uid > math.MaxUint32 || st.Uid != uint32(uid) {
		return st, errInvalidShm
	}
	return st, nil
}

// ValidateLocalShmB64 decodes and validates a base64-encoded POSIX shared-memory name
// via libSystem shm_open(O_RDONLY) + fstat, verifying the object exists and is owned by
// the current UID (never following filesystem paths or symlinks).
func ValidateLocalShmB64(b64 []byte) (string, error) {
	decoded, ok := decodeShmB64(b64)
	if !ok {
		return "", errInvalidShm
	}
	base, ok := validateLocalShmName(decoded, darwinMaxShmBaseLen)
	if !ok {
		return "", errInvalidShm
	}
	fd, err := darwinShmOpen("/"+base, unix.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return "", os.ErrNotExist
		}
		return "", errInvalidShm
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err := verifyOwnedDarwinShmFD(fd); err != nil {
		return "", errInvalidShm
	}
	return base, nil
}

// PeekLocalShmPNGDimensions reads a 24-byte PNG IHDR header from a validated local POSIX
// shared-memory object via read-only mmap (XNU does not support read()/pread() on shm fds).
func PeekLocalShmPNGDimensions(base string, offset uint32) (uint32, uint32, bool) {
	clean, ok := validateLocalShmName([]byte(base), darwinMaxShmBaseLen)
	if !ok {
		return 0, 0, false
	}
	fd, err := darwinShmOpen("/"+clean, unix.O_RDONLY, 0)
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = unix.Close(fd) }()
	st, err := verifyOwnedDarwinShmFD(fd)
	if err != nil {
		return 0, 0, false
	}
	off := int64(offset)
	if st.Size < off+24 {
		return 0, 0, false
	}
	pageSize := int64(os.Getpagesize())
	if pageSize <= 0 {
		pageSize = 4096
	}
	alignedOff := (off / pageSize) * pageSize
	delta := off - alignedOff
	mapLen64 := delta + 24
	if delta < 0 || mapLen64 <= 0 || mapLen64 > math.MaxInt {
		return 0, 0, false
	}
	data, err := unix.Mmap(fd, alignedOff, int(mapLen64), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = unix.Munmap(data) }()
	if int64(len(data)) < delta+24 {
		return 0, 0, false
	}
	var raw [24]byte
	copy(raw[:], data[delta:delta+24])
	return parsePNGIHDRHeader(raw)
}

// CleanupDroppedShm safely unlinks a validated, user-owned POSIX shared-memory object
// when ship intercepts a t=s probe or discards a queued t=s batch before it reaches the host.
func CleanupDroppedShm(base string) {
	if base == "" {
		return
	}
	clean, ok := validateLocalShmName([]byte(base), darwinMaxShmBaseLen)
	if !ok {
		return
	}
	shmName := "/" + clean
	fd, err := darwinShmOpen(shmName, unix.O_RDONLY, 0)
	if err != nil {
		return
	}
	_, verr := verifyOwnedDarwinShmFD(fd)
	_ = unix.Close(fd)
	if verr != nil {
		return
	}
	_ = darwinShmUnlink(shmName)
}

// CreateLocalShmProbe creates a private 4-byte (1x1 RGBA) POSIX shared-memory object for
// the startup host capability probe (a=q,t=s), keeping the name well within macOS's 31-byte
// PSHMNAMLEN limit and sizing via ftruncate (XNU does not support write() on shm fds).
func CreateLocalShmProbe() (shmPath string, base string, cleanup func(), ok bool) {
	var rnd [5]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", "", nil, false
	}
	base = fmt.Sprintf("sp-%x-%s", os.Getpid()&0xffff, hex.EncodeToString(rnd[:]))
	shmName := "/" + base
	fd, err := darwinShmOpen(shmName, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return "", "", nil, false
	}
	terr := unix.Ftruncate(fd, 4)
	cerr := unix.Close(fd)
	if terr != nil || cerr != nil {
		_ = darwinShmUnlink(shmName)
		return "", "", nil, false
	}
	return shmName, base, func() { CleanupDroppedShm(base) }, true
}
