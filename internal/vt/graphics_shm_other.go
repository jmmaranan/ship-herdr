//go:build !linux

package vt

import "errors"

var errShmUnsupported = errors.New("local shared memory graphics not supported on this OS")

// LocalShmSupported reports whether this OS supports confined local POSIX shared-memory
// Kitty graphics passthrough (t=s).
func LocalShmSupported() bool { return false }

// ValidateLocalShmB64 always returns an unsupported error on non-Linux platforms.
func ValidateLocalShmB64([]byte) (string, error) { return "", errShmUnsupported }

// PeekLocalShmPNGDimensions is a no-op on non-Linux platforms.
func PeekLocalShmPNGDimensions(string, uint32) (uint32, uint32, bool) { return 0, 0, false }

// CleanupDroppedShm is a no-op on non-Linux platforms.
func CleanupDroppedShm(string) {}

// CreateLocalShmProbe is a no-op on non-Linux platforms.
func CreateLocalShmProbe() (string, string, func(), bool) { return "", "", nil, false }
