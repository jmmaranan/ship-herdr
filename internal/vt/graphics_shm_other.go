//go:build !linux && !(darwin && (arm64 || amd64))

package vt

import "errors"

var errShmUnsupported = errors.New("local shared memory graphics not supported on this OS")

// LocalShmSupported reports whether this OS supports confined local POSIX shared-memory
// Kitty graphics passthrough (t=s).
func LocalShmSupported() bool { return false }

// ValidateLocalShmB64 always returns an unsupported error on platforms without local shm support.
func ValidateLocalShmB64([]byte) (string, error) { return "", errShmUnsupported }

// PeekLocalShmPNGDimensions is a no-op on platforms without local shm support.
func PeekLocalShmPNGDimensions(string, uint32) (uint32, uint32, bool) { return 0, 0, false }

// CleanupDroppedShm is a no-op on platforms without local shm support.
func CleanupDroppedShm(string) {}

// CreateLocalShmProbe is a no-op on platforms without local shm support.
func CreateLocalShmProbe() (string, string, func(), bool) { return "", "", nil, false }
