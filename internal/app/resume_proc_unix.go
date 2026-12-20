//go:build unix

package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// inspectLocalProcess returns the parent PID and argv of a live local process.
// On Linux it reads /proc/<pid>/{stat,cmdline} via os.OpenRoot("/proc") with zero subprocess
// overhead; on macOS/BSD it falls back to a bounded `ps -o ppid=,args= -p <pid>` call.
func inspectLocalProcess(pid uint32) (ppid uint32, argv []string, ok bool) {
	if pid == 0 {
		return 0, nil, false
	}
	if runtime.GOOS == "linux" {
		return inspectProcFSProcess(pid)
	}
	return inspectPSProcess(pid)
}

func inspectProcFSProcess(pid uint32) (ppid uint32, argv []string, ok bool) {
	root, err := os.OpenRoot("/proc")
	if err != nil {
		return 0, nil, false
	}
	defer func() { _ = root.Close() }()

	statFile, err := root.Open(fmt.Sprintf("%d/stat", pid))
	if err != nil {
		return 0, nil, false
	}
	statRaw, rerr := io.ReadAll(io.LimitReader(statFile, 4096))
	_ = statFile.Close()
	if rerr != nil {
		return 0, nil, false
	}

	statStr := string(statRaw)
	closeParen := strings.LastIndex(statStr, ")")
	if closeParen < 0 || closeParen+2 >= len(statStr) {
		return 0, nil, false
	}
	fields := strings.Fields(statStr[closeParen+2:])
	if len(fields) < 2 {
		return 0, nil, false
	}
	parsedPPID, err := strconv.ParseUint(fields[1], 10, 32)
	if err != nil {
		return 0, nil, false
	}

	if cmdFile, cerr := root.Open(fmt.Sprintf("%d/cmdline", pid)); cerr == nil {
		cmdRaw, crerr := io.ReadAll(io.LimitReader(cmdFile, 16<<10))
		_ = cmdFile.Close()
		if crerr == nil && len(cmdRaw) > 0 {
			trimmed := strings.TrimRight(string(cmdRaw), "\x00")
			if trimmed != "" {
				argv = strings.Split(trimmed, "\x00")
			}
		}
	}
	return uint32(parsedPPID), argv, true
}

func inspectPSProcess(pid uint32) (ppid uint32, argv []string, ok bool) {
	pctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// #nosec G204 -- pid is a positive uint32 formatted via strconv.FormatUint
	out, err := exec.CommandContext(pctx, "ps", "-o", "ppid=,args=", "-p", strconv.FormatUint(uint64(pid), 10)).Output()
	if err != nil {
		return 0, nil, false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 1 {
		return 0, nil, false
	}
	parsedPPID, err := strconv.ParseUint(fields[0], 10, 32)
	if err != nil {
		return 0, nil, false
	}
	if len(fields) > 1 {
		argv = fields[1:]
	}
	return uint32(parsedPPID), argv, true
}
