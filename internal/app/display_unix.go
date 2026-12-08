//go:build unix

package app

import (
	"math"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

// ProbeHostDisplay briefly queries the outer host terminal (before tcell initializes)
// for its default colors (OSC 10/11/12) and cell pixel dimensions (CSI 16t / TIOCGWINSZ).
// Returns immediately when stdin/stdout are not a TTY.
func ProbeHostDisplay() hc.Display {
	inFd := int(os.Stdin.Fd())
	outFd := int(os.Stdout.Fd())
	if !term.IsTerminal(inFd) || !term.IsTerminal(outFd) {
		return hc.Display{}
	}

	var facts hc.Display
	if ws, err := unix.IoctlGetWinsize(outFd, unix.TIOCGWINSZ); err == nil && ws != nil {
		if ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 && ws.Ypixel > 0 {
			cw := uint32(ws.Xpixel) / uint32(ws.Col)
			ch := uint32(ws.Ypixel) / uint32(ws.Row)
			if cw > 0 && ch > 0 {
				cell := [2]uint32{cw, ch}
				facts.Cell = &cell
			}
		}
	}

	oldState, err := term.MakeRaw(inFd)
	if err != nil {
		return facts
	}
	defer func() { _ = term.Restore(inFd, oldState) }()

	if _, err := os.Stdout.WriteString(askDisplaySeq); err != nil {
		return facts
	}

	if inFd < 0 || inFd > math.MaxInt32 {
		return facts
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
				done := ParseDisplayReplies(carry[:cut], &facts)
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
		ParseDisplayReplies(carry, &facts)
	}
	return facts
}
