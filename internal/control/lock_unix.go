//go:build unix

package control

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func ensurePrivateDir(dir string) error {
	cleanDir := filepath.Clean(dir)
	fi, err := os.Lstat(cleanDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if err := os.MkdirAll(cleanDir, 0o700); err != nil {
			return err
		}
		fi, err = os.Lstat(cleanDir)
		if err != nil {
			return err
		}
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("control socket dir %s is not a real directory", cleanDir)
	}
	// Never chmod shared sticky directories (e.g. /tmp, /var/tmp) when explicitly
	// chosen via --control-socket; the sticky bit plus 0600 temp-socket bind
	// protects our socket without mutating system directory modes.
	if fi.Mode()&os.ModeSticky != 0 {
		return nil
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("control socket dir %s is owned by uid %d, want %d", cleanDir, st.Uid, os.Getuid())
	}
	// Never silently chmod $HOME or / to 0700 when a user passes an override directly inside them.
	if cleanDir == string(os.PathSeparator) {
		return nil
	}
	if home, herr := os.UserHomeDir(); herr == nil && home != "" && cleanDir == filepath.Clean(home) {
		return nil
	}
	// #nosec G302 -- private owner-only control socket directory requires 0700 traverse bit
	return os.Chmod(cleanDir, 0o700)
}

func tryFlockExclusive(lockPath string) (*os.File, bool, error) {
	// #nosec G304 -- lockPath is derived from session control socket path and opened with O_NOFOLLOW + uid/regular-file checks
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, false, fmt.Errorf("control lock %s is not a regular file", lockPath)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		_ = f.Close()
		return nil, false, fmt.Errorf("control lock %s is owned by uid %d, want %d", lockPath, st.Uid, os.Getuid())
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

func unlockFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
