package config

import (
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// SplitEditorCommand splits a configured editor / $VISUAL / $EDITOR string into
// argv tokens using POSIX-like single/double quote and backslash rules without
// invoking a shell. Falls back to ["vi"] when empty.
func SplitEditorCommand(raw string) []string {
	var args []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			hasToken = true
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			hasToken = true
			continue
		}
		if inDouble {
			switch c {
			case '"':
				inDouble = false
			case '\\':
				if i+1 < len(raw) && (raw[i+1] == '"' || raw[i+1] == '\\' || raw[i+1] == '$' || raw[i+1] == '`') {
					escaped = true
				} else {
					cur.WriteByte(c)
				}
			default:
				cur.WriteByte(c)
			}
			hasToken = true
			continue
		}
		switch c {
		case ' ', '\t', '\n', '\r':
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case '\\':
			escaped = true
			hasToken = true
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if escaped {
		cur.WriteByte('\\')
	}
	if hasToken {
		args = append(args, cur.String())
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return []string{"vi"}
	}
	return args
}

// SafeEditorFileArg prefixes paths starting with '-' or '+' with "./" so editors
// never interpret a filename as a flag or +line command.
func SafeEditorFileArg(path string) string {
	if strings.HasPrefix(path, "-") || strings.HasPrefix(path, "+") {
		return "./" + path
	}
	return path
}

// BuildEditorArgv builds the argv to open filePath (optionally at 1-based line) using an
// editor / $VISUAL / $EDITOR command split into parts. It avoids injecting "--" or "+line"
// into wrapper scripts (such as omarchy-launch-editor --inline, which injects its own "--")
// where extra option markers become literal blank filenames in the underlying editor.
func BuildEditorArgv(parts []string, filePath string, line int) []string {
	if len(parts) == 0 {
		parts = []string{"vi"}
	}
	argv := make([]string, 0, len(parts)+2)
	argv = append(argv, parts...)
	safePath := SafeEditorFileArg(filePath)
	if line <= 0 || parts[len(parts)-1] == "--" {
		return append(argv, safePath)
	}
	base := strings.ToLower(filepath.Base(parts[0]))
	switch base {
	case "code", "cursor", "codium":
		return append(argv, "--goto", fmt.Sprintf("%s:%d", safePath, line))
	case "zed", "subl", "hx", "helix":
		return append(argv, fmt.Sprintf("%s:%d", safePath, line))
	case "nvim", "vim", "vi", "view", "nano", "micro", "emacs", "emacsclient", "kak", "less":
		return append(argv, fmt.Sprintf("+%d", line), safePath)
	default:
		// Wrapper scripts (e.g. omarchy-launch-editor, sensible-editor) often forward
		// arguments after their own "--", so pass only the file path to avoid opening
		// a blank buffer named "+N" or "--".
		return append(argv, safePath)
	}
}

// ValidateOpenURL checks that rawURL is a safe http, https, or mailto URL with no leading '-'.
func ValidateOpenURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("invalid URL %q", rawURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return "", fmt.Errorf("URL missing host: %q", rawURL)
		}
	case "mailto":
		if u.Opaque == "" && u.Path == "" {
			return "", fmt.Errorf("mailto URL missing address: %q", rawURL)
		}
	default:
		return "", fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	return trimmed, nil
}

// BuildOpenURLCommand returns the OS-appropriate external URL opener command for a validated URL.
func BuildOpenURLCommand(rawURL string) (*exec.Cmd, error) {
	cleanURL, err := ValidateOpenURL(rawURL)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		// #nosec G204 -- cleanURL validated by ValidateOpenURL (http/https/mailto, no leading -)
		cmd = exec.Command("open", "--", cleanURL)
	case "windows":
		// #nosec G204 -- cleanURL validated by ValidateOpenURL (http/https/mailto, no leading -)
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", cleanURL)
	default:
		opener := "xdg-open"
		if _, err := exec.LookPath("xdg-open"); err != nil {
			if _, err2 := exec.LookPath("gio"); err2 == nil {
				// #nosec G204 -- cleanURL validated by ValidateOpenURL with -- option terminator
				cmd = exec.Command("gio", "open", "--", cleanURL)
			}
		}
		if cmd == nil {
			// #nosec G204 -- fixed xdg-open opener with cleanURL validated by ValidateOpenURL
			cmd = exec.Command(opener, cleanURL)
		}
	}
	return cmd, nil
}
