package vt

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
)

var errInvalidShm = errors.New("invalid shared memory object")

// validateLocalShmName validates a decoded POSIX shared-memory object name, returning its
// clean single-component basename (without leading '/'). Rejects empty names, names whose
// basename exceeds maxBaseLen, '.', '..', path separators, NULs, and any characters outside
// [A-Za-z0-9._-].
func validateLocalShmName(raw []byte, maxBaseLen int) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	if raw[0] == '/' {
		raw = raw[1:]
	}
	if len(raw) == 0 || len(raw) > maxBaseLen {
		return "", false
	}
	if (len(raw) == 1 && raw[0] == '.') || (len(raw) == 2 && raw[0] == '.' && raw[1] == '.') {
		return "", false
	}
	for _, c := range raw {
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' {
			return "", false
		}
	}
	return string(raw), true
}

func decodeShmB64(b64 []byte) ([]byte, bool) {
	if len(b64) == 0 || len(b64) > 512 {
		return nil, false
	}
	var out [512]byte
	var n int
	var err error
	if len(b64)%4 == 0 {
		n, err = base64.StdEncoding.Decode(out[:], b64)
	} else {
		n, err = base64.RawStdEncoding.Decode(out[:], b64)
	}
	if err != nil || n == 0 {
		return nil, false
	}
	return out[:n], true
}

func parsePNGIHDRHeader(raw [24]byte) (uint32, uint32, bool) {
	if raw[0] != 0x89 || raw[1] != 'P' || raw[2] != 'N' || raw[3] != 'G' ||
		raw[4] != '\r' || raw[5] != '\n' || raw[6] != 0x1a || raw[7] != '\n' ||
		raw[12] != 'I' || raw[13] != 'H' || raw[14] != 'D' || raw[15] != 'R' {
		return 0, 0, false
	}
	w := binary.BigEndian.Uint32(raw[16:20])
	h := binary.BigEndian.Uint32(raw[20:24])
	if w == 0 || h == 0 {
		return 0, 0, false
	}
	return w, h, true
}
