package vt

import (
	"bytes"
	"strconv"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	repMaxRepeatCap    = 65535
	repMaxOutRetainCap = 16 * 1024
)

const (
	repGround uint8 = iota
	repEsc
	repEscInter
	repCsi
	repOsc
	repString
)

const (
	repNone uint8 = iota
	repASCII
	repUTF8
)

// repFilter works around charm.land/cvt v1.0.0's REP (CSI Pn b) bug where
// handleGrapheme checks len(content) == 1 (UTF-8 byte length) instead of rune
// count, causing multi-byte UTF-8 single-rune glyphs like '─' (U+2500) followed
// by CSI N b to repeat the stale prior ASCII character.
//
// It tracks the last printable graphic character across writes/escape sequences
// with zero allocations on the common non-REP path, expands CSI Pn b for
// multi-byte UTF-8 single-rune glyphs, strips CSI Pn b after resets (RIS/DECSTR)
// or multi-rune grapheme clusters so stale ASCII never leaks, and clamps
// excessive Pn counts to the screen cell count (capped at 65535).
type repFilter struct {
	state uint8

	lastKind    uint8
	lastByte    byte
	lastUTF8    [utf8.UTFMax]byte
	lastUTF8Len int

	// State for ESC transitions from strings/consecutive ESCs and CSI sequences
	// split across chunks (e.g. after a forced Mode 2026 FlushSync).
	escStart         int
	escFromString    bool
	csiSpanningChunk bool
	csiCount         int
	csiHasDigit      bool
	csiFirstDone     bool
	csiNotRep        bool
	csiParamBytes    uint8
	csiFirstParam    byte

	// Reusable output scratch buffer (only used when a chunk requires rewriting).
	out []byte
}

func (f *repFilter) reset() {
	*f = repFilter{}
}

func (f *repFilter) setLastUTF8(b []byte) {
	f.lastKind = repUTF8
	f.lastUTF8Len = copy(f.lastUTF8[:], b)
}

func (f *repFilter) resetSplitCSI() {
	f.csiCount = 0
	f.csiHasDigit = false
	f.csiFirstDone = false
	f.csiNotRep = false
	f.csiParamBytes = 0
	f.csiFirstParam = 0
}

func (f *repFilter) feedSplitCSIParam(c byte) {
	if f.csiParamBytes < 2 {
		if f.csiParamBytes == 0 {
			f.csiFirstParam = c
		}
		f.csiParamBytes++
	}
	if c >= '0' && c <= '9' {
		if !f.csiFirstDone {
			f.csiHasDigit = true
			if f.csiCount <= repMaxRepeatCap {
				f.csiCount = f.csiCount*10 + int(c-'0')
				if f.csiCount > repMaxRepeatCap+1 {
					f.csiCount = repMaxRepeatCap + 1
				}
			}
		}
		return
	}
	if c == ';' || c == ':' {
		f.csiFirstDone = true
		return
	}
	f.csiNotRep = true
}

func (f *repFilter) splitCSIRepParams() (count int, rawZero bool, valid bool) {
	if f.csiNotRep {
		return 0, false, false
	}
	if !f.csiHasDigit {
		return 1, false, true
	}
	if f.csiCount == 0 {
		return 1, true, true
	}
	return f.csiCount, false, true
}

func repMaxRepeat(cols, rows int) int {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	// Avoid overflow on huge dimensions while bounding to one full screen of cells.
	if cols >= repMaxRepeatCap || rows >= repMaxRepeatCap {
		return repMaxRepeatCap
	}
	n := cols * rows
	if n > repMaxRepeatCap {
		return repMaxRepeatCap
	}
	return n
}

// isIsolatedRepRune mirrors charm.land/cvt's isolatedRune table: codepoints that
// are guaranteed single-rune grapheme clusters when adjacent to ASCII or another
// isolated rune (Box Drawing, Block Elements, Braille, CJK Ideographs, Hangul).
func isIsolatedRepRune(r rune) bool {
	switch {
	case r >= 0x2500 && r <= 0x259F: // Box Drawing, Block Elements
		return true
	case r >= 0x2800 && r <= 0x28FF: // Braille Patterns
		return true
	case r >= 0x4E00 && r <= 0x9FFF: // CJK Unified Ideographs
		return true
	case r >= 0xAC00 && r <= 0xD7A3: // Hangul Syllables (LV and LVT)
		return true
	}
	return false
}

// updateLastFromGround updates lastKind/lastByte/lastUTF8 from the trailing
// graphic cluster in a ground-state byte slice seg. Pure C0/DEL runs leave the
// previously remembered graphic character unchanged.
func (f *repFilter) updateLastFromGround(seg []byte) {
	end := len(seg)
	for end > 0 {
		b := seg[end-1]
		if b < 0x20 || b == 0x7f {
			end--
			continue
		}
		if b < 0x80 {
			// Printable ASCII cannot extend any preceding grapheme cluster.
			f.lastKind = repASCII
			f.lastByte = b
			return
		}
		r, sz := utf8.DecodeLastRune(seg[:end])
		if r == utf8.RuneError && sz == 1 {
			// Invalid standalone high byte (ignored by cvt in ground state).
			end--
			continue
		}
		if isIsolatedRepRune(r) {
			prevEnd := end - sz
			if prevEnd == 0 || seg[prevEnd-1] < 0x80 {
				f.setLastUTF8(seg[prevEnd:end])
				return
			}
			if pr, psz := utf8.DecodeLastRune(seg[:prevEnd]); psz > 1 && isIsolatedRepRune(pr) {
				f.setLastUTF8(seg[prevEnd:end])
				return
			}
		}

		// General non-ASCII path: walk back to the start of the trailing non-ASCII
		// run (plus 1 preceding printable ASCII byte for base+combining/keycap).
		start := end - sz
		for start > 0 && seg[start-1] >= 0x80 {
			start--
		}
		if start > 0 && seg[start-1] >= 0x20 && seg[start-1] < 0x7f {
			start--
		}

		var lastCluster []byte
		var lastWidth int
		rem := seg[start:end]
		for len(rem) > 0 {
			cl, w := ansi.FirstGraphemeCluster(rem, ansi.GraphemeWidth)
			if len(cl) == 0 {
				break
			}
			lastCluster = cl
			lastWidth = w
			rem = rem[len(cl):]
		}
		if len(lastCluster) == 0 {
			return
		}
		if cr, cn := utf8.DecodeRune(lastCluster); cn == len(lastCluster) && !(cr == utf8.RuneError && cn == 1) && lastWidth > 0 {
			if cn == 1 && lastCluster[0] >= 0x20 && lastCluster[0] < 0x7f {
				f.lastKind = repASCII
				f.lastByte = lastCluster[0]
				return
			}
			if cn > 1 && cn <= len(f.lastUTF8) {
				f.setLastUTF8(lastCluster)
				return
			}
		}
		// Multi-rune grapheme cluster (combining mark, ZWJ emoji, flag, keycap) or
		// zero-width rune: clear remembered character so REP never repeats stale ASCII.
		f.lastKind = repNone
		return
	}
}

// parseRepParams validates a bare CSI ... b parameter slice (ignoring embedded
// C0/DEL bytes and rejecting private prefixes <=>? or intermediates 0x20..0x2f)
// and parses the first parameter Pn. Per ECMA-48, omitted or 0 Pn defaults to 1.
func parseRepParams(params []byte, maxRep int) (count int, rawZero bool, valid bool) {
	firstDone := false
	hasDigit := false
	n := 0
	for _, b := range params {
		if b < 0x20 || b == 0x7f {
			continue
		}
		if b >= '0' && b <= '9' {
			if !firstDone {
				hasDigit = true
				if n <= maxRep {
					n = n*10 + int(b-'0')
					if n > maxRep+1 {
						n = maxRep + 1
					}
				}
			}
			continue
		}
		if b == ';' || b == ':' {
			firstDone = true
			continue
		}
		// Private prefix (<=>?) or intermediate byte (0x20..0x2f): not ECMA-48 REP.
		return 0, false, false
	}
	if !hasDigit {
		return 1, false, true
	}
	if n == 0 {
		return 1, true, true
	}
	return n, false, true
}

func isDecstrParams(params []byte) bool {
	seenBang := false
	for _, b := range params {
		if b < 0x20 || b == 0x7f {
			continue
		}
		if b == '!' && !seenBang {
			seenBang = true
			continue
		}
		return false
	}
	return seenBang
}

// process scans data in-order, updating parser and last-character state, and
// rewrites CSI Pn b (REP) sequences when needed. When no rewrite is needed it
// returns data unmodified with zero allocations.
func (f *repFilter) process(data []byte, cols, rows int) []byte {
	if len(data) == 0 {
		return data
	}
	if cap(f.out) > repMaxOutRetainCap {
		f.out = nil
	}
	maxRep := repMaxRepeat(cols, rows)
	if f.state == repEsc {
		// ESC arrived in an earlier chunk; keep it and cancel with CAN if rewritten.
		f.escStart = -1
	}

	rewrote := false
	copyFrom := 0

	emitRewrite := func(seqStart, seqEnd int, spanCancel bool, embeddedC0 []byte, repl []byte, repeatCount int) {
		if !rewrote {
			f.out = append(f.out[:0], data[:seqStart]...)
			rewrote = true
		} else if seqStart > copyFrom {
			f.out = append(f.out, data[copyFrom:seqStart]...)
		}
		if spanCancel {
			// Cancel an open ESC/CSI already sent to emu in an earlier chunk or string terminator.
			f.out = append(f.out, 0x18)
		}
		for _, b := range embeddedC0 {
			if b < 0x20 && b != 0x18 && b != 0x1a && b != 0x1b {
				f.out = append(f.out, b)
			}
		}
		if repeatCount > 0 && len(repl) > 0 {
			for range repeatCount {
				f.out = append(f.out, repl...)
			}
		} else if len(repl) > 0 {
			f.out = append(f.out, repl...)
		}
		copyFrom = seqEnd
	}

	applyRep := func(seqStart, seqEnd int, n int, rawZero bool, spanCancel bool, embeddedC0 []byte) {
		clamped := min(n, maxRep)
		switch f.lastKind {
		case repNone:
			// Strip CSI Pn b so cvt cannot repeat a stale prior ASCII character.
			emitRewrite(seqStart, seqEnd, spanCancel, embeddedC0, nil, 0)
		case repUTF8:
			emitRewrite(seqStart, seqEnd, spanCancel, embeddedC0, f.lastUTF8[:f.lastUTF8Len], clamped)
		case repASCII:
			if !spanCancel && !rawZero && n <= maxRep {
				// Let cvt handle normal ASCII REP natively (preserves DEC Special Graphics).
				return
			}
			var seq [16]byte
			b := append(seq[:0], '\x1b', '[')
			b = strconv.AppendInt(b, int64(clamped), 10)
			b = append(b, 'b')
			emitRewrite(seqStart, seqEnd, spanCancel, embeddedC0, b, 0)
		}
	}

	i := 0
	for i < len(data) {
		switch f.state {
		case repGround:
			esc := bytes.IndexByte(data[i:], 0x1b)
			if esc < 0 {
				f.updateLastFromGround(data[i:])
				i = len(data)
				break
			}
			if esc > 0 {
				f.updateLastFromGround(data[i : i+esc])
			}
			f.state = repEsc
			f.escStart = i + esc
			f.escFromString = false
			f.csiSpanningChunk = false
			i += esc + 1

		case repEsc:
			b := data[i]
			switch {
			case b == '[':
				// Fast inline CSI scan when ESC [ appears in this chunk (or ESC spanned from previous chunk).
				seqStart := i - 1
				spanCancel := false
				if f.escFromString || f.escStart != i-1 {
					// Preserve prior ESC (from an earlier chunk, string terminator, or
					// consecutive/C0-separated ESC) and cancel EscapeState with CAN if rewritten.
					seqStart = i
					spanCancel = true
				}
				paramStart := i + 1
				j := paramStart
				hasC0 := false
				for j < len(data) {
					c := data[j]
					if c >= 0x20 && c <= 0x3f {
						j++
						continue
					}
					if c >= 0x40 && c <= 0x7e {
						break
					}
					if c < 0x20 && c != 0x18 && c != 0x1a && c != 0x1b {
						hasC0 = true
						j++
						continue
					}
					if c == 0x7f {
						j++
						continue
					}
					break
				}
				if j >= len(data) {
					// Incomplete CSI at chunk end: save streaming parameter state for next chunk.
					f.state = repCsi
					f.csiSpanningChunk = true
					f.resetSplitCSI()
					for k := paramStart; k < len(data); k++ {
						c := data[k]
						if c >= 0x20 && c <= 0x3f {
							f.feedSplitCSIParam(c)
						}
					}
					i = len(data)
					break
				}
				c := data[j]
				if c >= 0x40 && c <= 0x7e {
					f.state = repGround
					if c == 'p' {
						if isDecstrParams(data[paramStart:j]) {
							f.lastKind = repNone
						}
					} else if c == 'b' {
						if n, rawZero, valid := parseRepParams(data[paramStart:j], maxRep); valid {
							var embeddedC0 []byte
							if hasC0 {
								embeddedC0 = data[paramStart:j]
							}
							applyRep(seqStart, j+1, n, rawZero, spanCancel, embeddedC0)
						}
					}
					i = j + 1
				} else if c == 0x1b {
					f.state = repEsc
					f.escStart = -1
					f.escFromString = false
					f.csiSpanningChunk = false
					i = j + 1
				} else if c == 0x18 || c == 0x1a {
					f.state = repGround
					i = j + 1
				} else {
					// High byte (>= 0x80) exits CSI to ground/UTF-8; re-process at j.
					f.state = repGround
					i = j
				}
			case b == ']':
				f.state = repOsc
				i++
			case b == 'P' || b == '_' || b == '^' || b == 'X':
				f.state = repString
				i++
			case b == 'c':
				// RIS (ESC c) resets last printed character.
				f.lastKind = repNone
				f.state = repGround
				i++
			case b >= 0x20 && b <= 0x2f:
				f.state = repEscInter
				i++
			case b == 0x1b:
				f.escStart = -1
				f.escFromString = false
				i++
			case b == 0x18 || b == 0x1a:
				f.state = repGround
				i++
			case b < 0x20 || b == 0x7f:
				i++
			case b >= 0x30 && b <= 0x7e:
				f.state = repGround
				i++
			default:
				// High byte (>= 0x80) exits ESC to ground/UTF-8; re-process at i.
				f.state = repGround
			}

		case repEscInter:
			b := data[i]
			switch {
			case b >= 0x20 && b <= 0x2f:
				i++
			case b >= 0x30 && b <= 0x7e:
				f.state = repGround
				i++
			case b == 0x1b:
				f.state = repEsc
				f.escStart = -1
				f.escFromString = false
				f.csiSpanningChunk = false
				i++
			case b == 0x18 || b == 0x1a:
				f.state = repGround
				i++
			case b < 0x20 || b == 0x7f:
				i++
			default:
				f.state = repGround
			}

		case repCsi:
			// Continuation of a CSI that started in an earlier chunk.
			startIdx := i
			hasC0 := false
			for i < len(data) {
				b := data[i]
				if b >= 0x20 && b <= 0x3f {
					f.feedSplitCSIParam(b)
					i++
					continue
				}
				if b >= 0x40 && b <= 0x7e {
					f.state = repGround
					if b == 'p' {
						if f.csiParamBytes == 1 && f.csiFirstParam == '!' {
							f.lastKind = repNone
						}
					} else if b == 'b' {
						if n, rawZero, valid := f.splitCSIRepParams(); valid {
							var embeddedC0 []byte
							if hasC0 {
								embeddedC0 = data[startIdx:i]
							}
							applyRep(startIdx, i+1, n, rawZero, f.csiSpanningChunk, embeddedC0)
						}
					}
					f.csiSpanningChunk = false
					i++
					break
				}
				if b == 0x1b {
					f.state = repEsc
					f.escStart = -1
					f.escFromString = false
					f.csiSpanningChunk = false
					i++
					break
				}
				if b == 0x18 || b == 0x1a {
					f.state = repGround
					f.csiSpanningChunk = false
					i++
					break
				}
				if b < 0x20 {
					hasC0 = true
					i++
					continue
				}
				if b == 0x7f {
					i++
					continue
				}
				// High byte (>= 0x80) exits CSI to ground/UTF-8; re-process at i.
				f.state = repGround
				f.csiSpanningChunk = false
				break
			}

		case repOsc:
			sub := data[i:]
			term := len(sub)
			if idx := bytes.IndexByte(sub, 0x1b); idx >= 0 && idx < term {
				term = idx
			}
			if idx := bytes.IndexByte(sub[:term], 0x07); idx >= 0 {
				term = idx
			}
			if idx := bytes.IndexByte(sub[:term], 0x18); idx >= 0 {
				term = idx
			}
			if idx := bytes.IndexByte(sub[:term], 0x1a); idx >= 0 {
				term = idx
			}
			if term == len(sub) {
				i = len(data)
				break
			}
			tb := sub[term]
			i += term + 1
			if tb == 0x1b {
				f.state = repEsc
				f.escStart = -1
				f.escFromString = true
				f.csiSpanningChunk = false
			} else {
				f.state = repGround
			}

		case repString:
			sub := data[i:]
			term := len(sub)
			if idx := bytes.IndexByte(sub, 0x1b); idx >= 0 && idx < term {
				term = idx
			}
			if idx := bytes.IndexByte(sub[:term], 0x18); idx >= 0 {
				term = idx
			}
			if idx := bytes.IndexByte(sub[:term], 0x1a); idx >= 0 {
				term = idx
			}
			if term == len(sub) {
				i = len(data)
				break
			}
			tb := sub[term]
			i += term + 1
			if tb == 0x1b {
				f.state = repEsc
				f.escStart = -1
				f.escFromString = true
				f.csiSpanningChunk = false
			} else {
				f.state = repGround
			}
		}
	}

	if !rewrote {
		return data
	}
	if copyFrom < len(data) {
		f.out = append(f.out, data[copyFrom:]...)
	}
	return f.out
}
