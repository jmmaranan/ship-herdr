//go:build !unix

package control

import "os"

func ensurePrivateDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

func tryFlockExclusive(lockPath string) (*os.File, bool, error) {
	return nil, true, nil
}

func unlockFile(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}
