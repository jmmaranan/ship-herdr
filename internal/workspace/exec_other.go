//go:build !unix

package workspace

import (
	"os/exec"
	"time"
)

func configureLocalCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = 500 * time.Millisecond
}
