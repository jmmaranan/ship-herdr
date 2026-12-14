//go:build unix

package app

import (
	"encoding/base64"
	"math"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

// ProbeHostDisplay briefly queries the outer host terminal (before tcell initializes)
// for its default colors (OSC 10/11/12) and cell pixel dimensions (CSI 16t / TIOCGWINSZ).
// Returns immediately when stdin/stdout are not a TTY.
func ProbeHostDisplay() hc.Display {
	return ProbeHostDisplayInfo().Display
}

// ProbeHostDisplayInfo briefly queries the outer host terminal (before tcell initializes)
// for its default colors (OSC 10/11/12), cell pixel dimensions (CSI 16t / TIOCGWINSZ),
// and Kitty Graphics Protocol support (APC G a=q).
// Returns immediately when stdin/stdout are not a TTY.
func ProbeHostDisplayInfo() HostDisplayInfo {
	inFd := int(os.Stdin.Fd())
	outFd := int(os.Stdout.Fd())
	if !term.IsTerminal(inFd) || !term.IsTerminal(outFd) {
		return HostDisplayInfo{}
	}

	var info HostDisplayInfo
	if ws, err := unix.IoctlGetWinsize(outFd, unix.TIOCGWINSZ); err == nil && ws != nil {
		if ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 && ws.Ypixel > 0 {
			cw := uint32(ws.Xpixel) / uint32(ws.Col)
			ch := uint32(ws.Ypixel) / uint32(ws.Row)
			if cw > 0 && ch > 0 {
				cell := [2]uint32{cw, ch}
				info.Display.Cell = &cell
			}
		}
	}

	oldState, err := term.MakeRaw(inFd)
	if err != nil {
		return info
	}
	defer func() { _ = term.Restore(inFd, oldState) }()

	probeSeq := askDisplaySeq
	if vt.LocalShmSupported() && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == "" {
		if shmPath, _, cleanup, ok := vt.CreateLocalShmProbe(); ok {
			defer cleanup()
			shmB64 := base64.StdEncoding.EncodeToString([]byte(shmPath))
			shmQuery := "\x1b_Gi=31338,s=1,v=1,a=q,t=s,f=32;" + shmB64 + "\x1b\\"
			probeSeq = strings.Replace(askDisplaySeq, "\x1b[>0q\x1b[c", shmQuery+"\x1b[>0q\x1b[c", 1)
		}
	}

	if _, err := os.Stdout.WriteString(probeSeq); err != nil {
		return info
	}

	if inFd < 0 || inFd > math.MaxInt32 {
		return info
	}
	deadline := time.Now().Add(150 * time.Millisecond)
	var carry []byte
	buf := make([]byte, 512)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		waitMs := int(rem.Milliseconds())
		if waitMs > 40 {
			waitMs = 40
		}
		if waitMs < 1 {
			waitMs = 1
		}
		fds := []unix.PollFd{{Fd: int32(inFd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, waitMs)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			continue
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			break
		}
		nr, rerr := unix.Read(inFd, buf)
		if rerr == syscall.EINTR {
			continue
		}
		if nr > 0 {
			carry = append(carry, buf[:nr]...)
			cut := incompleteDisplayTail(carry)
			if cut > 0 {
				done := ParseHostDisplayReplies(carry[:cut], &info)
				carry = append(carry[:0], carry[cut:]...)
				if done {
					break
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if len(carry) > 0 {
		ParseHostDisplayReplies(carry, &info)
	}
	info.KittyGraphics = info.KittyQueryOK && HostSupportsKittyUnicodePlaceholders(
		info.HostVersion,
		os.Getenv("TERM_PROGRAM"),
		os.Getenv("TERM"),
		os.Getenv("KITTY_WINDOW_ID"),
	)
	info.KittyShm = info.KittyGraphics && info.KittyShmOK && vt.LocalShmSupported()
	return info
}
