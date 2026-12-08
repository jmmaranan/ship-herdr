package resume

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// TokenEnv is the environment variable herdr-core injects into kept PTYs for OSC 7577.
	TokenEnv = "OSC7577_TOKEN" // #nosec G101 -- env var name, not a hardcoded credential

	osc7577Open  = "\x1b]7577;"
	osc7577Close = "\x07"
	maxFrameLen  = 8192
	maxArgvCount = 64
)

// FormatSet builds a signed OSC 7577 set-resume escape sequence compatible with herdr-core.
// When cwd is empty, the cwd field is omitted (herdr-core falls back to the owner process's cwd).
func FormatSet(pid int, now time.Time, argv []string, cwd string, token string) (string, error) {
	if pid <= 0 {
		return "", errors.New("osc7577: pid must be positive")
	}
	unix := now.Unix()
	if unix <= 0 {
		return "", errors.New("osc7577: timestamp must be positive")
	}
	if token == "" {
		return "", errors.New("osc7577: token must not be empty")
	}
	if len(argv) == 0 {
		return "", errors.New("osc7577: argv must not be empty")
	}
	if len(argv) > maxArgvCount {
		return "", fmt.Errorf("osc7577: argv has %d elements (max %d)", len(argv), maxArgvCount)
	}
	if !validCommandName(argv[0]) {
		return "", fmt.Errorf("osc7577: invalid command %q (must be bare command name or absolute path)", argv[0])
	}
	encodedArgs := make([]string, len(argv))
	for i, arg := range argv {
		if hasControlChar(arg) {
			return "", fmt.Errorf("osc7577: argv[%d] contains control characters", i)
		}
		encodedArgs[i] = base64.StdEncoding.EncodeToString([]byte(arg))
	}

	var b strings.Builder
	b.WriteString("pid=")
	b.WriteString(strconv.Itoa(pid))
	b.WriteString(":time=")
	b.WriteString(strconv.FormatInt(unix, 10))
	b.WriteString(":argv=")
	b.WriteString(strings.Join(encodedArgs, ","))

	if cwd != "" {
		if hasControlChar(cwd) {
			return "", errors.New("osc7577: cwd contains control characters")
		}
		if !filepath.IsAbs(cwd) {
			return "", fmt.Errorf("osc7577: cwd %q must be an absolute path", cwd)
		}
		b.WriteString(":cwd=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(cwd)))
	}

	return frameBody(b.String(), token)
}

// FormatClear builds a signed OSC 7577 clear-resume escape sequence compatible with herdr-core.
func FormatClear(pid int, now time.Time, token string) (string, error) {
	if pid <= 0 {
		return "", errors.New("osc7577: pid must be positive")
	}
	unix := now.Unix()
	if unix <= 0 {
		return "", errors.New("osc7577: timestamp must be positive")
	}
	if token == "" {
		return "", errors.New("osc7577: token must not be empty")
	}
	body := "pid=" + strconv.Itoa(pid) + ":time=" + strconv.FormatInt(unix, 10) + ":clear=1"
	return frameBody(body, token)
}

func frameBody(body, token string) (string, error) {
	mac := computeMAC(body, token)
	frame := osc7577Open + body + ":mac=" + mac + osc7577Close
	if len(frame) > maxFrameLen {
		return "", fmt.Errorf("osc7577: frame length %d exceeds max %d bytes", len(frame), maxFrameLen)
	}
	return frame, nil
}

// computeMAC matches herdr-core/crates/herdr-core/src/resume/protocol.rs:
// SHA-256(body + ":" + token) as lowercase 64-character hex.
func computeMAC(body, token string) string {
	h := sha256.New()
	h.Write([]byte(body))
	h.Write([]byte(":"))
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validCommandName(cmd string) bool {
	if cmd == "" || hasControlChar(cmd) {
		return false
	}
	if filepath.IsAbs(cmd) {
		return true
	}
	if strings.HasPrefix(cmd, "-") {
		return false
	}
	if strings.ContainsAny(cmd, `/\`) {
		return false
	}
	return cmd != "." && cmd != ".."
}
