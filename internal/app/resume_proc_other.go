//go:build !unix

package app

// inspectLocalProcess is unavailable on non-Unix targets; ownerPIDMatchesForeground
// still accepts exact ownerPID == fgPID matches without needing OS process walks.
func inspectLocalProcess(uint32) (uint32, []string, bool) {
	return 0, nil, false
}
