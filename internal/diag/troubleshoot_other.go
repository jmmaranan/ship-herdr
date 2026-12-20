//go:build !unix

package diag

import "os"

func isOwnedByCurrentUser(fi os.FileInfo) bool {
	return fi != nil
}
