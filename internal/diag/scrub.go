package diag

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jmmaranan/ship-herdr/internal/state"
)

var (
	reHTMLComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	rePEMPrivateKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rePEMPrivateOpen = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[^\n]*`)
	reAuthHeader     = regexp.MustCompile(`(?im)\b((?:proxy-)?authorization\s*:\s*)(?:(?:bearer|basic|token|digest|ntlm|aws4-hmac-sha256)\s+)?[^\s,;'"<>)\]}]+`)
	reBearerToken    = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reGitHubToken    = regexp.MustCompile(`\b(?:(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,})\b`)
	reGitLabToken    = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}\b`)
	reAWSKeyID       = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reSlackToken     = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	reJWTToken       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reGoogleAPIKey   = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)
	reNpmToken       = regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}\b`)
	reAnthropic      = regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`)
	reOpenAIKey      = regexp.MustCompile(`\bsk-(?:proj-|live-|test-)?[A-Za-z0-9_-]{20,}\b`)
	reURLCreds       = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@:]+):([^/\s@]+)@`)
	reKVSecret       = regexp.MustCompile(`(?i)\b((?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|token|secret|password|passwd)"?\s*[:=]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s&;,)'"\]}]+)`)
	reRemoteAlias    = regexp.MustCompile(`^remote-[0-9]+$`)
)

// commonUserWords lists short/dictionary words that frequently appear in Unix paths,
// Go packages, or ship-herdr diagnostics (e.g. "/dev/pts/3", "ship-herdr", "root").
// When $USER matches one of these words, only explicit user/account contexts
// (home paths, user@host, enable-linger <user>, user=<user>) are redacted.
var commonUserWords = map[string]bool{
	"admin": true, "api": true, "app": true, "bin": true, "build": true,
	"cli": true, "cmd": true, "code": true, "com": true, "core": true,
	"dev": true, "doc": true, "etc": true, "git": true, "guest": true,
	"home": true, "lib": true, "local": true, "log": true, "main": true,
	"net": true, "node": true, "opt": true, "org": true, "pkg": true,
	"pts": true, "root": true, "run": true, "ship": true, "src": true,
	"ssh": true, "sys": true, "term": true, "test": true, "tmp": true,
	"tty": true, "user": true, "usr": true, "var": true, "web": true,
	"work": true,
}

// ScrubLocal performs local-safe sanitization for local CLI output (such as
// `ship doctor` text and --json): strips terminal escapes/controls, redacts
// secrets/credentials, replaces HOME with ~, and masks IPv4/IPv6 addresses, while
// preserving addressable remote machine prefixes and local account hints.
func ScrubLocal(text string) string {
	if text == "" {
		return ""
	}
	s := stripANSIAndControls(text)
	s = redactSecrets(s)
	s = redactHomePaths(s)
	s = maskIPv6Addresses(s)
	s = state.MaskTargetIP(s)
	return s
}

// Scrub removes terminal escapes, non-printable control characters, HTML comments,
// credentials/tokens, home paths, usernames, IPv4/IPv6 addresses, and remote host
// prefixes from text so diagnostic logs and shareable output are safe to store or share.
func Scrub(text string) string {
	return ScrubWithAliases(text, nil)
}

// ScrubWithAliases behaves like Scrub while sharing a remote-machine alias table
// across multiple strings (so the same remote host consistently maps to remote-1,
// remote-2, etc. across a full report).
func ScrubWithAliases(text string, aliases map[string]string) string {
	if text == "" {
		return ""
	}
	s := stripANSIAndControls(text)
	s = stripHTMLComments(s)
	s = redactSecrets(s)
	s = redactHomePaths(s)
	s = redactUsernames(s)
	s = maskIPv6Addresses(s)
	s = state.MaskTargetIP(s)
	s = aliasInlineRemoteAddrs(s, aliases)
	return s
}

// ScrubForMarkdown applies Scrub and additionally neutralizes Markdown fenced code
// block delimiters (triple backticks and tildes) so untrusted strings cannot break
// out of code blocks in crash logs or GitHub issues.
func ScrubForMarkdown(text string) string {
	return ScrubForMarkdownWithAliases(text, nil)
}

// ScrubForMarkdownWithAliases behaves like ScrubForMarkdown with a shared remote-host
// alias map.
func ScrubForMarkdownWithAliases(text string, aliases map[string]string) string {
	s := ScrubWithAliases(text, aliases)
	return neutralizeMarkdownFences(s)
}

// AliasRemotePrefix replaces the "<machine>/" prefix of a known herdr-core terminal
// address (e.g. "client-prod/t12") with a stable alias ("remote-1/t12") recorded in
// aliases. Local addresses (no "/") and already-aliased "remote-N/" prefixes are
// returned unchanged.
func AliasRemotePrefix(addr string, aliases map[string]string) string {
	idx := strings.IndexByte(addr, '/')
	if idx <= 0 {
		return addr
	}
	machine := addr[:idx]
	rest := addr[idx+1:]
	if reRemoteAlias.MatchString(machine) {
		return addr
	}
	if aliases == nil {
		aliases = make(map[string]string)
	}
	alias, ok := aliases[machine]
	if !ok {
		alias = fmt.Sprintf("remote-%d", len(aliases)+1)
		aliases[machine] = alias
	}
	return alias + "/" + rest
}

// stripANSIAndControls removes 7-bit ANSI escape sequences (CSI, OSC, APC, DCS,
// PM, SOS, and ESC intermediates), C0/C1 control characters (preserving '\n' and '\t',
// normalizing "\r\n" to '\n'), DEL, and Unicode BiDi override characters.
func stripANSIAndControls(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == 0x1b {
			i = skipEscapeSeq(s, i)
			continue
		}
		if c == '\r' {
			if i+1 < n && s[i+1] == '\n' {
				b.WriteByte('\n')
				i += 2
				continue
			}
			i++
			continue
		}
		if c == '\n' || c == '\t' {
			b.WriteByte(c)
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			i++
			continue
		}
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && sz == 1 {
			i++
			continue
		}
		if isDisallowedControlRune(r) {
			i += sz
			continue
		}
		b.WriteString(s[i : i+sz])
		i += sz
	}
	return b.String()
}

func skipEscapeSeq(s string, start int) int {
	n := len(s)
	i := start + 1
	if i >= n {
		return n
	}
	switch s[i] {
	case '[': // CSI: ESC [ params intermediates final (0x40..0x7E)
		i++
		for i < n {
			b := s[i]
			if b >= 0x40 && b <= 0x7e {
				return i + 1
			}
			if b == 0x1b || b == 0x18 || b == 0x1a {
				return i
			}
			i++
		}
		return n
	case ']': // OSC: ESC ] ... (BEL | ST)
		i++
		for i < n {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
				return i + 2
			}
			if s[i] == 0x18 || s[i] == 0x1a {
				return i + 1
			}
			i++
		}
		return n
	case '_', 'P', '^', 'X': // APC / DCS / PM / SOS: ESC X ... ST
		i++
		for i < n {
			if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
				return i + 2
			}
			if s[i] == 0x18 || s[i] == 0x1a {
				return i + 1
			}
			i++
		}
		return n
	default:
		// ESC intermediate bytes (0x20..0x2F) followed by final (0x30..0x7E).
		for i < n && s[i] >= 0x20 && s[i] <= 0x2f {
			i++
		}
		if i < n && s[i] >= 0x30 && s[i] <= 0x7e {
			return i + 1
		}
		return i
	}
}

func isDisallowedControlRune(r rune) bool {
	// C1 controls (U+0080..U+009F) and Unicode BiDi override/isolate controls.
	if r >= 0x0080 && r <= 0x009f {
		return true
	}
	switch {
	case r == 0x200e || r == 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

func stripHTMLComments(s string) string {
	if !strings.Contains(s, "<!--") {
		return s
	}
	s = reHTMLComment.ReplaceAllString(s, "")
	// Neutralize any dangling unclosed comment opener.
	if strings.Contains(s, "<!--") {
		s = strings.ReplaceAll(s, "<!--", "")
	}
	return s
}

func redactSecrets(s string) string {
	s = rePEMPrivateKey.ReplaceAllString(s, "<redacted-private-key>")
	s = rePEMPrivateOpen.ReplaceAllString(s, "<redacted-private-key>")
	s = reAuthHeader.ReplaceAllString(s, "${1}<redacted>")
	s = reBearerToken.ReplaceAllString(s, "${1}<redacted>")
	s = reGitHubToken.ReplaceAllString(s, "<redacted-token>")
	s = reGitLabToken.ReplaceAllString(s, "<redacted-token>")
	s = reAWSKeyID.ReplaceAllString(s, "<redacted-token>")
	s = reSlackToken.ReplaceAllString(s, "<redacted-token>")
	s = reJWTToken.ReplaceAllString(s, "<redacted-token>")
	s = reGoogleAPIKey.ReplaceAllString(s, "<redacted-token>")
	s = reNpmToken.ReplaceAllString(s, "<redacted-token>")
	s = reAnthropic.ReplaceAllString(s, "<redacted-token>")
	s = reOpenAIKey.ReplaceAllString(s, "<redacted-token>")
	s = reURLCreds.ReplaceAllString(s, "${1}<redacted>@")
	s = reKVSecret.ReplaceAllString(s, "${1}<redacted>")
	return s
}

func isPathNameByte(b byte) bool {
	return isIdentByte(b) || b == '-' || b == '.'
}

// replacePathPrefixBoundary replaces home prefixes with "~" only when bounded on
// the right by end-of-string, '/', '\', or non-path-name punctuation/whitespace so
// HOME=/home/jm never turns "/home/jmx/proj" into "~x/proj".
func replacePathPrefixBoundary(s, prefix, repl string) string {
	if prefix == "" || !strings.Contains(s, prefix) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	plen := len(prefix)
	i := 0
	for i < n {
		idx := strings.Index(s[i:], prefix)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		pos := i + idx
		end := pos + plen
		leftOK := pos == 0 || !isPathNameByte(s[pos-1])
		rightOK := end == n || s[end] == '/' || s[end] == '\\' || !isPathNameByte(s[end])
		if leftOK && rightOK {
			b.WriteString(s[i:pos])
			b.WriteString(repl)
			i = end
		} else {
			b.WriteString(s[i : pos+1])
			i = pos + 1
		}
	}
	return b.String()
}

func redactHomePaths(s string) string {
	var rawHomes []string
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		rawHomes = append(rawHomes, h, filepath.Clean(h))
		if slash := filepath.ToSlash(filepath.Clean(h)); slash != "" {
			rawHomes = append(rawHomes, slash)
		}
	}
	if h := os.Getenv("HOME"); h != "" {
		rawHomes = append(rawHomes, h, filepath.Clean(h))
	}
	if h := os.Getenv("USERPROFILE"); h != "" {
		rawHomes = append(rawHomes, h, filepath.Clean(h), filepath.ToSlash(filepath.Clean(h)))
	}

	seen := make(map[string]bool, len(rawHomes))
	homes := make([]string, 0, len(rawHomes))
	for _, h := range rawHomes {
		if h == "" || h == "/" || h == `\` || seen[h] {
			continue
		}
		seen[h] = true
		homes = append(homes, h)
	}
	// Replace longest prefixes first so nested paths are never partially matched.
	sort.Slice(homes, func(i, j int) bool {
		if len(homes[i]) != len(homes[j]) {
			return len(homes[i]) > len(homes[j])
		}
		return homes[i] < homes[j]
	})
	for _, h := range homes {
		s = replacePathPrefixBoundary(s, h, "~")
	}
	return s
}

func redactUsernames(s string) string {
	var rawUsers []string
	if u := strings.TrimSpace(os.Getenv("USER")); len(u) >= 2 {
		rawUsers = append(rawUsers, u)
	}
	if u := strings.TrimSpace(os.Getenv("USERNAME")); len(u) >= 2 {
		rawUsers = append(rawUsers, u)
	}
	if cur, err := user.Current(); err == nil && cur != nil {
		if u := strings.TrimSpace(cur.Username); len(u) >= 2 {
			rawUsers = append(rawUsers, u)
			if idx := strings.LastIndexByte(u, '\\'); idx >= 0 {
				if tail := strings.TrimSpace(u[idx+1:]); len(tail) >= 2 {
					rawUsers = append(rawUsers, tail)
				}
			}
		}
	}

	seen := make(map[string]bool, len(rawUsers))
	users := make([]string, 0, len(rawUsers))
	for _, u := range rawUsers {
		if len(u) < 2 || seen[u] {
			continue
		}
		seen[u] = true
		users = append(users, u)
	}
	sort.Slice(users, func(i, j int) bool {
		if len(users[i]) != len(users[j]) {
			return len(users[i]) > len(users[j])
		}
		return users[i] < users[j]
	})
	for _, u := range users {
		// Always redact explicit user/account contexts (even for common words like "dev" or "ship").
		s = replaceUsernameInContexts(s, u, "<user>")
		// Broad boundary-safe replacement only for non-dictionary usernames of length >= 3.
		if len(u) >= 3 && !commonUserWords[strings.ToLower(u)] {
			s = replaceBoundarySafe(s, u, "<user>")
		}
	}
	return s
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func hasFoldSuffix(s, suffix string) bool {
	if len(s) < len(suffix) {
		return false
	}
	return strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

func isExplicitUserContext(s string, pos, end int) bool {
	if end < len(s) && s[end] == '@' {
		return true
	}
	before := s[:pos]
	for _, pfx := range []string{
		"/home/", "/Users/", `\Users\`, "/var/mail/",
		"enable-linger ", "user=", "user:", "username=", "username:",
	} {
		if hasFoldSuffix(before, pfx) {
			return true
		}
	}
	return false
}

func replaceUsernameInContexts(s, target, repl string) string {
	if target == "" || !strings.Contains(s, target) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	tlen := len(target)
	i := 0
	for i < n {
		idx := strings.Index(s[i:], target)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		pos := i + idx
		end := pos + tlen
		leftOK := pos == 0 || !isIdentByte(s[pos-1])
		rightOK := end == n || !isIdentByte(s[end])
		if leftOK && rightOK && isExplicitUserContext(s, pos, end) {
			b.WriteString(s[i:pos])
			b.WriteString(repl)
			i = end
		} else {
			b.WriteString(s[i : pos+1])
			i = pos + 1
		}
	}
	return b.String()
}

func replaceBoundarySafe(s, target, repl string) string {
	if target == "" || !strings.Contains(s, target) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	tlen := len(target)
	i := 0
	for i < n {
		idx := strings.Index(s[i:], target)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		pos := i + idx
		end := pos + tlen
		leftOK := pos == 0 || !isIdentByte(s[pos-1])
		rightOK := end == n || !isIdentByte(s[end])
		if leftOK && rightOK {
			b.WriteString(s[i:pos])
			b.WriteString(repl)
			i = end
		} else {
			b.WriteString(s[i : pos+1])
			i = pos + 1
		}
	}
	return b.String()
}

func isIPv6TokenByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') || b == ':' || b == '.'
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isZoneByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '.'
}

func maskIPv6Addresses(s string) string {
	if !strings.Contains(s, ":") {
		return s
	}
	var b strings.Builder
	n := len(s)
	wrote := false
	last := 0
	i := 0
	for i < n {
		if !isIPv6TokenByte(s[i]) {
			i++
			continue
		}
		// Must start at a non-alphanumeric boundary so words like "foo::1" don't match mid-word.
		if i > 0 && isIdentByte(s[i-1]) {
			i++
			continue
		}
		j := i
		for j < n && isIPv6TokenByte(s[j]) {
			j++
		}
		// Optional scope zone (%eth0) immediately following an IPv6 address.
		zoneEnd := j
		if j < n && s[j] == '%' {
			k := j + 1
			for k < n && isZoneByte(s[k]) {
				k++
			}
			if k > j+1 {
				zoneEnd = k
			}
		}
		if zoneEnd < n && isIdentByte(s[zoneEnd]) {
			i = zoneEnd
			continue
		}
		ipPart := s[i:j]
		// Trim trailing '.' (e.g. end-of-sentence period) and trailing single ':' (e.g. "2001:db8::1: error").
		trimmed := strings.TrimRight(ipPart, ".")
		if strings.HasSuffix(trimmed, ":") && !strings.HasSuffix(trimmed, "::") {
			trimmed = strings.TrimRight(trimmed, ":")
		}
		endPos := i + len(trimmed)
		if zoneEnd > j && len(trimmed) == len(ipPart) {
			endPos = zoneEnd
		}
		if masked, ok := tryMaskIPv6(trimmed); ok {
			if !wrote {
				b.Grow(len(s))
				wrote = true
			}
			b.WriteString(s[last:i])
			b.WriteString(masked)
			last = endPos
			i = endPos
			continue
		}
		i = zoneEnd
	}
	if !wrote {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func tryMaskIPv6(cand string) (string, bool) {
	if len(cand) < 3 {
		return "", false
	}
	hasDoubleColon := strings.Contains(cand, "::")
	if !hasDoubleColon && strings.Count(cand, ":") < 7 {
		return "", false
	}
	hasHex := false
	for i := 0; i < len(cand); i++ {
		if isHexByte(cand[i]) {
			hasHex = true
			break
		}
	}
	if !hasHex {
		return "", false
	}
	parsed := net.ParseIP(cand)
	if parsed == nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(parsed.String()))
	return fmt.Sprintf("ip6-%02x%02x", sum[0], sum[1]), true
}

func isMachineChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '.' || b == '-' || b == '_'
}

func isBase36Lower(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// aliasInlineRemoteAddrs aliases remote herdr-core terminal addresses embedded in
// free-text logs (e.g. "attach client-prod/t12 failed" -> "attach remote-1/t12 failed")
// while avoiding false positives on filesystem/import paths like "internal/test" or
// "/usr/local/t1".
func aliasInlineRemoteAddrs(s string, aliases map[string]string) string {
	if !strings.Contains(s, "/t") {
		return s
	}
	var b strings.Builder
	n := len(s)
	wrote := false
	last := 0
	i := 0
	for i < n {
		slash := strings.Index(s[i:], "/t")
		if slash < 0 {
			break
		}
		slashPos := i + slash
		// Scan backwards for machine name.
		mStart := slashPos
		for mStart > 0 && isMachineChar(s[mStart-1]) {
			mStart--
		}
		if mStart == slashPos || !isIdentByte(s[mStart]) {
			i = slashPos + 2
			continue
		}
		// Reject filesystem/URL paths preceded by '/', '~', or '://'.
		if mStart > 0 && (s[mStart-1] == '/' || s[mStart-1] == '~') {
			i = slashPos + 2
			continue
		}
		// Scan forward for base-36 terminal ID "t<id>" containing at least one digit.
		idStart := slashPos + 1
		idEnd := idStart + 1
		hasDigit := false
		for idEnd < n && isBase36Lower(s[idEnd]) {
			if s[idEnd] >= '0' && s[idEnd] <= '9' {
				hasDigit = true
			}
			idEnd++
		}
		idLen := idEnd - idStart
		// Terminal ID must be t + 1..8 base36 chars with at least one digit, and not followed by '/' or ident char.
		if !hasDigit || idLen < 2 || idLen > 9 || (idEnd < n && (s[idEnd] == '/' || isIdentByte(s[idEnd]))) {
			i = slashPos + 2
			continue
		}
		machine := s[mStart:slashPos]
		if reRemoteAlias.MatchString(machine) {
			i = idEnd
			continue
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliased := AliasRemotePrefix(s[mStart:idEnd], aliases)
		if !wrote {
			b.Grow(len(s))
			wrote = true
		}
		b.WriteString(s[last:mStart])
		b.WriteString(aliased)
		last = idEnd
		i = idEnd
	}
	if !wrote {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func neutralizeMarkdownFences(s string) string {
	s = neutralizeFenceRun(s, '`')
	s = neutralizeFenceRun(s, '~')
	return s
}

func neutralizeFenceRun(s string, ch byte) string {
	needle := string([]byte{ch, ch, ch})
	if !strings.Contains(s, needle) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	n := len(s)
	for i := 0; i < n; {
		if s[i] == ch {
			j := i
			for j < n && s[j] == ch {
				j++
			}
			if j-i >= 3 {
				for k := i; k < j; k++ {
					if k > i {
						b.WriteByte(' ')
					}
					b.WriteByte(ch)
				}
			} else {
				b.WriteString(s[i:j])
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
