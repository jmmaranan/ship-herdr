package resume

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// IDPlaceholder is substituted with the native agent session ID in ResumeArgs templates.
	IDPlaceholder = "{id}"

	maxSessionIDLen = 512
	maxShellArgvLen = 8192
)

// ValidSessionID reports whether id is a safe, non-empty session identifier or path.
func ValidSessionID(id string) bool {
	if id == "" || len(id) > maxSessionIDLen || hasControlChar(id) {
		return false
	}
	if strings.HasPrefix(id, "-") {
		return false
	}
	return strings.TrimSpace(id) == id
}

// ExtractSessionIDFromArgv extracts a session ID from a running command's argv using
// the agent's configured ResumeArgs template (e.g. ["--resume", "{id}"], ["resume", "{id}"],
// or ["--resume={id}"]). Returns "" if no matching session ID is present.
func ExtractSessionIDFromArgv(resumeArgs, argv []string) string {
	if len(resumeArgs) == 0 || len(argv) < 2 {
		return ""
	}
	tmplIdx := -1
	for i, a := range resumeArgs {
		if strings.Contains(a, IDPlaceholder) {
			tmplIdx = i
			break
		}
	}
	if tmplIdx < 0 {
		return ""
	}

	tmpl := resumeArgs[tmplIdx]
	args := argv[1:]

	// Case 1: Inline placeholder like "--resume={id}".
	if tmpl != IDPlaceholder {
		prefix, suffix, ok := strings.Cut(tmpl, IDPlaceholder)
		if !ok {
			return ""
		}
		for _, a := range args {
			if strings.HasPrefix(a, prefix) && strings.HasSuffix(a, suffix) && len(a) > len(prefix)+len(suffix) {
				val := a[len(prefix) : len(a)-len(suffix)]
				if ValidSessionID(val) {
					return val
				}
			}
		}
		return ""
	}

	// Case 2: Separate token placeholder "{id}" preceded by a flag or subcommand (e.g. "--resume", "{id}" or "resume", "{id}").
	if tmplIdx == 0 {
		return ""
	}
	prev := resumeArgs[tmplIdx-1]
	isFlag := strings.HasPrefix(prev, "-")
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == prev && i+1 < len(args) {
			val := args[i+1]
			if ValidSessionID(val) {
				return val
			}
			continue
		}
		if isFlag && strings.HasPrefix(a, prev+"=") {
			val := strings.TrimPrefix(a, prev+"=")
			if ValidSessionID(val) {
				return val
			}
		}
	}
	return ""
}

// BuildResumeArgv constructs the resume command argv from an agent's run command and
// configured resume_args / continue_args templates.
// Returns nil if neither an exact session ID nor an allowed continue fallback is available.
func BuildResumeArgv(runCmd, resumeArgs, continueArgs []string, sessionID string, allowContinue bool) []string {
	if len(runCmd) == 0 || strings.TrimSpace(runCmd[0]) == "" {
		return nil
	}
	exe := strings.TrimSpace(runCmd[0])

	if ValidSessionID(sessionID) && len(resumeArgs) > 0 {
		out := make([]string, 0, 1+len(resumeArgs))
		out = append(out, exe)
		substituted := false
		for _, tmpl := range resumeArgs {
			if strings.Contains(tmpl, IDPlaceholder) {
				substituted = true
				out = append(out, strings.ReplaceAll(tmpl, IDPlaceholder, sessionID))
			} else {
				out = append(out, tmpl)
			}
		}
		if substituted {
			return out
		}
	}

	if allowContinue && len(continueArgs) > 0 {
		out := make([]string, 0, 1+len(continueArgs))
		out = append(out, exe)
		out = append(out, continueArgs...)
		return out
	}

	return nil
}

// ShellCommandFromArgv validates argv and formats it as a POSIX-safe shell command line
// suitable for typing into a restored interactive shell.
func ShellCommandFromArgv(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("resume argv must not be empty")
	}
	if len(argv) > maxArgvCount {
		return "", fmt.Errorf("resume argv has %d elements (max %d)", len(argv), maxArgvCount)
	}
	if !validCommandName(argv[0]) {
		return "", fmt.Errorf("resume argv[0] %q is not a valid command", argv[0])
	}
	totalBytes := 0
	parts := make([]string, len(argv))
	for i, arg := range argv {
		if hasControlChar(arg) {
			return "", fmt.Errorf("resume argv[%d] contains control characters", i)
		}
		totalBytes += len(arg)
		if totalBytes > maxShellArgvLen {
			return "", fmt.Errorf("resume argv exceeds %d bytes", maxShellArgvLen)
		}
		parts[i] = posixQuote(arg)
	}
	return strings.Join(parts, " "), nil
}

func posixQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' || c == '/' || c == ':' || c == '@' || c == '=' || c == '+') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
