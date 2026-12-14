//go:build !unix

package app

import "github.com/jmmaranan/ship-herdr/internal/hc"

// ProbeHostDisplay is a no-op on non-Unix platforms.
func ProbeHostDisplay() hc.Display {
	return hc.Display{}
}

// ProbeHostDisplayInfo is a no-op on non-Unix platforms.
func ProbeHostDisplayInfo() HostDisplayInfo {
	return HostDisplayInfo{}
}
