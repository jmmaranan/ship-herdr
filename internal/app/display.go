package app

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

// askDisplaySeq asks the outer host terminal for its default foreground (OSC 10),
// background (OSC 11), cursor color (OSC 12), cell pixel size (CSI 16t), Kitty
// Graphics Protocol capability (APC G a=q), and terminal identity (XTVERSION CSI >0q),
// followed by DA1 (CSI c) as an end-of-reply sentinel. Mirrors hc attach.
const askDisplaySeq = "\x1b]10;?\x1b\\\x1b]11;?\x1b\\\x1b]12;?\x1b\\\x1b[16t\x1b_Gi=31337,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\\x1b[>0q\x1b[c"

// HostDisplayInfo holds outer host terminal facts probed at startup before tcell initializes.
type HostDisplayInfo struct {
	Display       hc.Display
	KittyQueryOK  bool
	KittyShmOK    bool
	HostVersion   string // XTVERSION reply payload (e.g. "ghostty 1.1.3", "kitty(0.40.0)")
	KittyGraphics bool   // true only when KittyQueryOK && host is known to support U=1 placeholders
	KittyShm      bool   // true only when KittyGraphics && host verified local /dev/shm (t=s) access
}

// HostSupportsKittyUnicodePlaceholders reports whether the outer terminal is known to
// support Kitty Graphics Unicode placeholders (U=1). Requires Ghostty or Kitty via
// XTVERSION (works even across SSH) or local environment variables when XTVERSION is absent.
func HostSupportsKittyUnicodePlaceholders(hostVersion, termProgram, term, kittyWindowID string) bool {
	if hv := strings.ToLower(strings.TrimSpace(hostVersion)); hv != "" {
		return strings.Contains(hv, "ghostty") || strings.Contains(hv, "kitty")
	}
	if strings.EqualFold(strings.TrimSpace(termProgram), "ghostty") {
		return true
	}
	if strings.TrimSpace(kittyWindowID) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(term)) {
	case "xterm-ghostty", "xterm-kitty":
		return true
	}
	return false
}

// DisplayFactsForPalette builds the herdr-core Display facts (used by herdr-core to answer
// OSC 10/11/12, CSI ?996n, CSI 16t, and emit DEC mode 2031 CSI ?997;1|2n updates) from the
// active ship palette, falling back to probed outer host terminal colors when using the
// "terminal" theme (ColorDefault).
func DisplayFactsForPalette(pal config.Palette, host hc.Display) hc.Display {
	var out hc.Display
	if host.Cell != nil && host.Cell[0] > 0 && host.Cell[1] > 0 {
		cell := *host.Cell
		out.Cell = &cell
	}

	if pal.Name != "terminal" {
		if fg := colorToHex(pal.Text); fg != "" {
			out.Fg = &fg
		}
		bgCol := pal.SurfaceLowest
		if bgCol == tcell.ColorDefault {
			bgCol = pal.SurfaceDim
		}
		if bgCol == tcell.ColorDefault {
			bgCol = pal.PanelBg
		}
		if bgCol == tcell.ColorDefault {
			bgCol = pal.SidebarBg
		}
		if bg := colorToHex(bgCol); bg != "" {
			out.Bg = &bg
		}
		curCol := pal.Accent
		if curCol == tcell.ColorDefault {
			curCol = pal.Text
		}
		if cur := colorToHex(curCol); cur != "" {
			out.Cursor = &cur
		}
	}

	if out.Fg == nil && host.Fg != nil && *host.Fg != "" {
		v := *host.Fg
		out.Fg = &v
	}
	if out.Bg == nil && host.Bg != nil && *host.Bg != "" {
		v := *host.Bg
		out.Bg = &v
	}
	if out.Cursor == nil && host.Cursor != nil && *host.Cursor != "" {
		v := *host.Cursor
		out.Cursor = &v
	}
	return out
}

func cloneDisplay(d hc.Display) hc.Display {
	var out hc.Display
	if d.Fg != nil {
		v := *d.Fg
		out.Fg = &v
	}
	if d.Bg != nil {
		v := *d.Bg
		out.Bg = &v
	}
	if d.Cursor != nil {
		v := *d.Cursor
		out.Cursor = &v
	}
	if d.Cell != nil {
		c := *d.Cell
		out.Cell = &c
	}
	return out
}

func displayEmpty(d hc.Display) bool {
	return d.Fg == nil && d.Bg == nil && d.Cursor == nil && d.Cell == nil
}

func displayEqual(a, b hc.Display) bool {
	strPtrEq := func(x, y *string) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	cellEq := func(x, y *[2]uint32) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	return strPtrEq(a.Fg, b.Fg) && strPtrEq(a.Bg, b.Bg) && strPtrEq(a.Cursor, b.Cursor) && cellEq(a.Cell, b.Cell)
}

func colorToHex(c tcell.Color) string {
	if c == tcell.ColorDefault || !c.Valid() {
		return ""
	}
	r, g, b := c.RGB()
	if r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x", uint8(r), uint8(g), uint8(b))
}

// ParseDisplayReplies extracts OSC 10/11/12 color replies, CSI 6;H;Wt cell pixel size replies,
// and the DA1 sentinel from raw terminal reply bytes. Returns true once DA1 has been observed.
func ParseDisplayReplies(input []byte, facts *hc.Display) bool {
	if facts == nil {
		var dummy HostDisplayInfo
		return ParseHostDisplayReplies(input, &dummy)
	}
	info := HostDisplayInfo{Display: *facts}
	done := ParseHostDisplayReplies(input, &info)
	*facts = info.Display
	return done
}

// ParseHostDisplayReplies extracts OSC 10/11/12 colors, CSI 6;H;Wt cell pixel size,
// Kitty Graphics a=q capability reply (`\x1b_Gi=31337;OK\x1b\\` or BEL), and the DA1
// sentinel from raw terminal reply bytes. Returns true once DA1 has been observed.
func ParseHostDisplayReplies(input []byte, info *HostDisplayInfo) bool {
	if info == nil {
		return false
	}
	facts := &info.Display
	done := false
	i := 0
	for i < len(input) {
		tail := input[i:]
		oscIdx := -1
		switch {
		case bytes.HasPrefix(tail, []byte("\x1b]10;")):
			oscIdx = 0
		case bytes.HasPrefix(tail, []byte("\x1b]11;")):
			oscIdx = 1
		case bytes.HasPrefix(tail, []byte("\x1b]12;")):
			oscIdx = 2
		}
		if oscIdx >= 0 {
			bodyEnd, seqLen := findOSCEnd(tail)
			if seqLen > 0 {
				if hex := parseX11RGB(tail[5:bodyEnd]); hex != "" {
					switch oscIdx {
					case 0:
						facts.Fg = &hex
					case 1:
						facts.Bg = &hex
					case 2:
						facts.Cursor = &hex
					}
				}
				i += seqLen
				continue
			}
		}
		if bytes.HasPrefix(tail, []byte("\x1b_G")) {
			bodyEnd, seqLen := findOSCEnd(tail)
			if seqLen > 0 {
				body := tail[3:bodyEnd]
				if bytes.Equal(body, []byte("i=31337;OK")) {
					info.KittyQueryOK = true
				} else if bytes.Equal(body, []byte("i=31338;OK")) {
					info.KittyShmOK = true
				}
				i += seqLen
				continue
			}
		}
		if bytes.HasPrefix(tail, []byte("\x1bP>|")) {
			bodyEnd, seqLen := findOSCEnd(tail)
			if seqLen > 0 {
				info.HostVersion = strings.TrimSpace(string(tail[4:bodyEnd]))
				i += seqLen
				continue
			}
		}
		if bytes.HasPrefix(tail, []byte("\x1b[6;")) {
			body := tail[4:]
			if end := bytes.IndexByte(body, 't'); end >= 0 {
				parts := strings.Split(string(body[:end]), ";")
				if len(parts) == 2 {
					h, errH := strconv.ParseUint(parts[0], 10, 32)
					w, errW := strconv.ParseUint(parts[1], 10, 32)
					if errH == nil && errW == nil && w > 0 && h > 0 {
						cell := [2]uint32{uint32(w), uint32(h)}
						facts.Cell = &cell
					}
				}
				i += 4 + end + 1
				continue
			}
		}
		if bytes.HasPrefix(tail, []byte("\x1b[?")) {
			body := tail[3:]
			j := 0
			for j < len(body) && ((body[j] >= '0' && body[j] <= '9') || body[j] == ';') {
				j++
			}
			if j < len(body) && body[j] == 'c' {
				done = true
				i += 3 + j + 1
				continue
			}
		}
		i++
	}
	return done
}

func findOSCEnd(tail []byte) (bodyEnd, seqLen int) {
	stIdx := bytes.Index(tail, []byte("\x1b\\"))
	belIdx := bytes.IndexByte(tail, 0x07)
	if stIdx >= 0 && (belIdx < 0 || stIdx < belIdx) {
		return stIdx, stIdx + 2
	}
	if belIdx >= 0 {
		return belIdx, belIdx + 1
	}
	return -1, 0
}

// parseX11RGB converts an X11 color reply body (`rgb:RRRR/GGGG/BBBB` with 1..4 hex digits per channel)
// into lowercase `#rrggbb`.
func parseX11RGB(body []byte) string {
	s := string(body)
	if !strings.HasPrefix(s, "rgb:") {
		return ""
	}
	parts := strings.Split(s[4:], "/")
	if len(parts) != 3 {
		return ""
	}
	var rgb [3]uint8
	for i, p := range parts {
		if len(p) == 0 || len(p) > 4 {
			return ""
		}
		var hex2 string
		if len(p) == 1 {
			hex2 = p + p
		} else {
			hex2 = p[:2]
		}
		v, err := strconv.ParseUint(hex2, 16, 8)
		if err != nil {
			return ""
		}
		rgb[i] = uint8(v)
	}
	return fmt.Sprintf("#%02x%02x%02x", rgb[0], rgb[1], rgb[2])
}

// incompleteDisplayTail returns the index where a trailing incomplete ESC/CSI/OSC/APC sequence
// begins (or len(buf) if complete) so chunked reads never split a display reply.
func incompleteDisplayTail(buf []byte) int {
	trailingEsc := -1
	for i := len(buf) - 1; i >= 0 && len(buf)-i <= 128; i-- {
		if buf[i] != 0x1b {
			continue
		}
		tail := buf[i:]
		if len(tail) == 1 {
			// A lone trailing ESC may be the first byte of an ST (\x1b\\) closing an earlier
			// OSC or APC sequence — keep scanning backward before settling on i.
			trailingEsc = i
			continue
		}
		switch tail[1] {
		case ']', '_', 'P':
			if _, seqLen := findOSCEnd(tail); seqLen == 0 {
				return i
			}
			if trailingEsc >= 0 {
				return trailingEsc
			}
			return len(buf)
		case '[':
			for j := 2; j < len(tail); j++ {
				if tail[j] >= 0x40 && tail[j] <= 0x7e {
					if trailingEsc >= 0 {
						return trailingEsc
					}
					return len(buf)
				}
			}
			return i
		default:
			if trailingEsc >= 0 {
				return trailingEsc
			}
			return len(buf)
		}
	}
	if trailingEsc >= 0 {
		return trailingEsc
	}
	return len(buf)
}
