//go:build unix

package diag

import (
	"os"
	"syscall"
)

func isOwnedByCurrentUser(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return false
	}
	uid := os.Getuid()
	if uid < 0 {
		return false
	}
	return int64(st.Uid) == int64(uid)
}
