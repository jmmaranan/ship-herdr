package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRepo     = "jmmaranan/ship-herdr"
	DefaultCacheTTL = 1 * time.Hour
	checkTimeout    = 5 * time.Second
)

// Method identifies how the running `ship` binary was installed.
type Method string

const (
	MethodInstallScript Method = "script"
	MethodHomebrew      Method = "homebrew"
	MethodPacman        Method = "pacman"
	MethodApt           Method = "apt"
	MethodRpm           Method = "rpm"
	MethodGoInstall     Method = "go"
	MethodSource        Method = "source"
)

// InstallInfo describes how the binary was installed and the recommended upgrade command.
type InstallInfo struct {
	Method      Method
	Label       string
	ExecPath    string
	Command     string
	CanRunInTab bool
}

// Result holds the outcome of checking GitHub Releases for a newer version of ship.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	LatestTag      string
	ReleaseURL     string
	HasUpdate      bool
	Skipped        bool
	Install        InstallInfo
	CheckedAt      time.Time
}

// CheckOptions configures an update check (injectable hooks keep tests fast and offline).
type CheckOptions struct {
	CurrentVersion string
	Repo           string
	CachePath      string
	CacheTTL       time.Duration
	Force          bool
	ExecPath       string
	HTTPClient     *http.Client
	LatestBaseURL  string // overrides https://github.com/<repo>/releases/latest for tests
	APIBaseURL     string // overrides https://api.github.com/repos/<repo>/releases/latest for tests
	Env            *DetectEnv
}

// DetectEnv provides injectable environment/system probes for deterministic testing.
type DetectEnv struct {
	GOOS      string
	GOARCH    string
	HomeDir   string
	GOBIN     string
	GOPATH    string
	XDGBin    string
	RunCmd    func(name string, args ...string) (string, error)
	Stat      func(path string) (os.FileInfo, error)
	ReadFile  func(path string) ([]byte, error)
	EvalLinks func(path string) (string, error)
}

type cacheRecord struct {
	CheckedAt          time.Time `json:"checked_at"`
	LatestTag          string    `json:"latest_tag"`
	LatestVersion      string    `json:"latest_version"`
	ReleaseURL         string    `json:"release_url"`
	LastCurrentVersion string    `json:"last_current_version,omitempty"`
	DismissedVersion   string    `json:"dismissed_version,omitempty"`
}

// DefaultCachePath resolves ${XDG_CACHE_HOME:-~/.cache}/ship-herdr/update-check.json.
func DefaultCachePath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(xdg, "ship-herdr", "update-check.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("ship-herdr-%d", os.Getuid()), "update-check.json")
	}
	return filepath.Join(home, ".cache", "ship-herdr", "update-check.json")
}

// NormalizeVersion strips a leading "v" and surrounding whitespace.
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

// IsValidReleaseTag enforces a strict SemVer tag allowlist (no shell metacharacters,
// path separators, or whitespace) so tags from remote HTTP responses are safe to embed in commands.
func IsValidReleaseTag(tag string) bool {
	if len(tag) == 0 || len(tag) > 64 || tag != strings.TrimSpace(tag) {
		return false
	}
	s := strings.TrimPrefix(tag, "v")
	if len(s) == 0 || strings.Contains(s, "..") {
		return false
	}
	if _, ok := parseSemver(s); !ok {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '.' || c == '-' || c == '+'
		if !ok {
			return false
		}
	}
	return true
}

func isValidRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, p := range parts {
		for i := 0; i < len(p); i++ {
			c := p[i]
			ok := (c >= '0' && c <= '9') ||
				(c >= 'a' && c <= 'z') ||
				(c >= 'A' && c <= 'Z') ||
				c == '.' || c == '-' || c == '_'
			if !ok {
				return false
			}
		}
	}
	return true
}

// shellSingleQuote returns a POSIX single-quoted literal immune to $, backticks, and globbing.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type semver struct {
	major int
	minor int
	patch int
	pre   string
}

func parseSemver(raw string) (semver, bool) {
	s := NormalizeVersion(raw)
	if s == "" || s == "dev" {
		return semver{}, false
	}
	// Strip build metadata (+...).
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	pre := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat := 0
	var err3 error
	if len(parts) == 3 {
		pat, err3 = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return semver{}, false
	}
	return semver{major: maj, minor: min, patch: pat, pre: pre}, true
}

// IsNewer reports whether latest is strictly newer than current using semver comparison.
func IsNewer(current, latest string) bool {
	c, okC := parseSemver(current)
	l, okL := parseSemver(latest)
	if !okC || !okL {
		return false
	}
	if l.major != c.major {
		return l.major > c.major
	}
	if l.minor != c.minor {
		return l.minor > c.minor
	}
	if l.patch != c.patch {
		return l.patch > c.patch
	}
	// Final release > pre-release on same major.minor.patch.
	if c.pre != "" && l.pre == "" {
		return true
	}
	if c.pre == "" && l.pre != "" {
		return false
	}
	return comparePrerelease(l.pre, c.pre) > 0
}

// comparePrerelease compares two SemVer 2.0 pre-release strings (§11.4).
func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		ap, bp := aParts[i], bParts[i]
		if ap == bp {
			continue
		}
		aNum := isASCIIDigits(ap)
		bNum := isASCIIDigits(bp)
		switch {
		case aNum && bNum:
			if cmp := compareNumericStrings(ap, bp); cmp != 0 {
				return cmp
			}
		case aNum && !bNum:
			// SemVer 2.0 §11.4.3: numeric identifiers always have lower precedence than non-numeric.
			return -1
		case !aNum && bNum:
			return 1
		default:
			if ap < bp {
				return -1
			}
			return 1
		}
	}
	if len(aParts) < len(bParts) {
		return -1
	}
	if len(aParts) > len(bParts) {
		return 1
	}
	return 0
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareNumericStrings(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func defaultDetectEnv() DetectEnv {
	home, _ := os.UserHomeDir()
	return DetectEnv{
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		HomeDir:   home,
		GOBIN:     os.Getenv("GOBIN"),
		GOPATH:    os.Getenv("GOPATH"),
		XDGBin:    os.Getenv("XDG_BIN_HOME"),
		Stat:      os.Stat,
		ReadFile:  os.ReadFile,
		EvalLinks: filepath.EvalSymlinks,
		RunCmd: func(name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			// #nosec G204 -- package-manager detection runs fixed read-only probe commands (pacman/brew)
			out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
			return string(out), err
		},
	}
}

func normalizeEnv(e *DetectEnv) DetectEnv {
	def := defaultDetectEnv()
	if e == nil {
		return def
	}
	out := *e
	if out.GOOS == "" {
		out.GOOS = def.GOOS
	}
	if out.GOARCH == "" {
		out.GOARCH = def.GOARCH
	}
	if out.Stat == nil {
		out.Stat = def.Stat
	}
	if out.ReadFile == nil {
		out.ReadFile = def.ReadFile
	}
	if out.EvalLinks == nil {
		out.EvalLinks = def.EvalLinks
	}
	if out.RunCmd == nil {
		out.RunCmd = def.RunCmd
	}
	return out
}

func isPathWithin(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	cp := filepath.Clean(path)
	cd := filepath.Clean(dir)
	if cp == cd {
		return true
	}
	return strings.HasPrefix(cp, cd+string(filepath.Separator))
}

func findSourceRepoRoot(execPath string, env DetectEnv) string {
	dir := filepath.Dir(execPath)
	for i := 0; i < 4; i++ {
		if dir == "" || dir == "." || dir == string(filepath.Separator) {
			break
		}
		if _, err := env.Stat(filepath.Join(dir, ".git")); err == nil {
			if mod, err := env.ReadFile(filepath.Join(dir, "go.mod")); err == nil && strings.Contains(string(mod), "ship-herdr") {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// DetectInstallMethod inspects execPath (and package managers when applicable) and returns
// how ship was installed along with the exact command to upgrade to latestTag.
func DetectInstallMethod(execPath, latestTag, repo string, envPtr *DetectEnv) InstallInfo {
	env := normalizeEnv(envPtr)
	if repo == "" || !isValidRepo(repo) {
		repo = DefaultRepo
	}
	if execPath == "" {
		execPath, _ = os.Executable()
	}
	resolved := execPath
	if resolved != "" {
		if r, err := env.EvalLinks(resolved); err == nil && r != "" {
			resolved = r
		}
	}
	if latestTag == "" || (latestTag != "latest" && !IsValidReleaseTag(latestTag)) {
		latestTag = "latest"
	}
	ver := NormalizeVersion(latestTag)
	if ver == "" {
		ver = "latest"
	}
	arch := env.GOARCH
	if arch != "arm64" {
		arch = "amd64"
	}
	slashResolved := filepath.ToSlash(resolved)
	slashExec := filepath.ToSlash(execPath)

	// 1. Homebrew (macOS Apple Silicon, Intel, or Linuxbrew).
	if strings.Contains(slashResolved, "/Cellar/ship-herdr/") ||
		strings.Contains(slashResolved, "/opt/homebrew/") ||
		strings.Contains(slashResolved, "/linuxbrew/") ||
		strings.Contains(slashExec, "/opt/homebrew/") ||
		strings.Contains(slashExec, "/linuxbrew/") ||
		strings.Contains(slashResolved, "/homebrew/") {
		return InstallInfo{
			Method:      MethodHomebrew,
			Label:       "Homebrew",
			ExecPath:    execPath,
			Command:     "brew upgrade ship-herdr",
			CanRunInTab: true,
		}
	}

	// 2. System package managers (only probe when binary sits in standard system paths).
	if env.GOOS == "linux" && (isPathWithin(resolved, "/usr/bin") || isPathWithin(resolved, "/usr/local/bin") || isPathWithin(execPath, "/usr/bin")) {
		if out, err := env.RunCmd("pacman", "-Qo", resolved); err == nil && strings.Contains(out, "ship-herdr") {
			pkg := fmt.Sprintf("ship-herdr_%s_linux_%s.pkg.tar.zst", ver, arch)
			url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, latestTag, pkg)
			return InstallInfo{
				Method:      MethodPacman,
				Label:       "Arch Linux (pacman)",
				ExecPath:    execPath,
				Command:     fmt.Sprintf("curl -fsSLO %s && sudo pacman -U %s", url, pkg),
				CanRunInTab: true,
			}
		}
		if out, err := env.RunCmd("dpkg", "-S", resolved); err == nil && strings.Contains(out, "ship-herdr") {
			pkg := fmt.Sprintf("ship-herdr_%s_linux_%s.deb", ver, arch)
			url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, latestTag, pkg)
			return InstallInfo{
				Method:      MethodApt,
				Label:       "Debian / Ubuntu (dpkg)",
				ExecPath:    execPath,
				Command:     fmt.Sprintf("curl -fsSLO %s && sudo dpkg -i %s", url, pkg),
				CanRunInTab: true,
			}
		}
		if out, err := env.RunCmd("rpm", "-qf", resolved); err == nil && strings.Contains(out, "ship-herdr") {
			pkg := fmt.Sprintf("ship-herdr_%s_linux_%s.rpm", ver, arch)
			url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, latestTag, pkg)
			return InstallInfo{
				Method:      MethodRpm,
				Label:       "RPM (rpm)",
				ExecPath:    execPath,
				Command:     fmt.Sprintf("curl -fsSLO %s && sudo rpm -Uvh %s", url, pkg),
				CanRunInTab: true,
			}
		}
	}

	// 3. `go install` ($GOBIN, $GOPATH/bin, or ~/go/bin).
	goBinDirs := []string{}
	if env.GOBIN != "" {
		goBinDirs = append(goBinDirs, env.GOBIN)
	}
	if env.GOPATH != "" {
		for _, gp := range filepath.SplitList(env.GOPATH) {
			if gp != "" {
				goBinDirs = append(goBinDirs, filepath.Join(gp, "bin"))
			}
		}
	}
	if env.HomeDir != "" {
		goBinDirs = append(goBinDirs, filepath.Join(env.HomeDir, "go", "bin"))
	}
	for _, gdir := range goBinDirs {
		if isPathWithin(resolved, gdir) || isPathWithin(execPath, gdir) {
			return InstallInfo{
				Method:      MethodGoInstall,
				Label:       "Go (go install)",
				ExecPath:    execPath,
				Command:     fmt.Sprintf("go install github.com/%s/cmd/ship@%s", repo, latestTag),
				CanRunInTab: true,
			}
		}
	}

	// 4. Local source checkout (built with `go build -o ship ./cmd/ship`).
	if root := findSourceRepoRoot(resolved, env); root != "" {
		return InstallInfo{
			Method:      MethodSource,
			Label:       "Source build (" + shortenHomeDir(root, env.HomeDir) + ")",
			ExecPath:    execPath,
			Command:     "git pull && go build -o ship ./cmd/ship",
			CanRunInTab: false,
		}
	}

	// 5. Quick install script (~/.local/bin, $XDG_BIN_HOME, or custom dir).
	dir := filepath.Dir(execPath)
	defaultLocal := ""
	if env.XDGBin != "" {
		defaultLocal = filepath.Clean(env.XDGBin)
	} else if env.HomeDir != "" {
		defaultLocal = filepath.Join(env.HomeDir, ".local", "bin")
	}
	label := "Install script"
	if dir != "" && dir != "." {
		label = fmt.Sprintf("Install script (%s)", shortenHomeDir(dir, env.HomeDir))
	}
	cmd := fmt.Sprintf("curl -fsSL https://raw.githubusercontent.com/%s/main/install.sh | sh", repo)
	if dir != "" && dir != "." && defaultLocal != "" && filepath.Clean(dir) != defaultLocal && filepath.Clean(dir) != "/usr/local/bin" {
		cmd = fmt.Sprintf("curl -fsSL https://raw.githubusercontent.com/%s/main/install.sh | SHIP_INSTALL_DIR=%s sh", repo, shellSingleQuote(dir))
	}
	return InstallInfo{
		Method:      MethodInstallScript,
		Label:       label,
		ExecPath:    execPath,
		Command:     cmd,
		CanRunInTab: true,
	}
}

// WithPinnedTag returns a copy of info whose upgrade command pins tag when the
// install method supports an explicit release version (such as install.sh).
func WithPinnedTag(info InstallInfo, tag string) InstallInfo {
	if !IsValidReleaseTag(tag) {
		return info
	}
	if info.Method == MethodInstallScript {
		const pipeSh = " | sh"
		const pipeDir = " | SHIP_INSTALL_DIR="
		switch {
		case strings.Contains(info.Command, pipeDir):
			info.Command = strings.Replace(info.Command, pipeDir, " | SHIP_VERSION="+shellSingleQuote(tag)+" SHIP_INSTALL_DIR=", 1)
		case strings.HasSuffix(info.Command, pipeSh):
			info.Command = strings.TrimSuffix(info.Command, pipeSh) + " | SHIP_VERSION=" + shellSingleQuote(tag) + " sh"
		}
	}
	return info
}

func shortenHomeDir(p, home string) string {
	if p == "" || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func readCache(path string) (cacheRecord, bool) {
	if path == "" {
		return cacheRecord{}, false
	}
	// #nosec G304 -- reads ship's own update-check cache file from CachePath()
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheRecord{}, false
	}
	var rec cacheRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return cacheRecord{}, false
	}
	return rec, true
}

func writeCache(path string, rec cacheRecord) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".update-cache-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// SaveSkippedVersion persists the user's choice to skip reminders for version until a newer release ships.
func SaveSkippedVersion(cachePath, version string) error {
	if cachePath == "" {
		cachePath = DefaultCachePath()
	}
	rec, _ := readCache(cachePath)
	rec.DismissedVersion = NormalizeVersion(version)
	return writeCache(cachePath, rec)
}

func cacheIsFresh(cached cacheRecord, curVer string, ttl time.Duration, now time.Time) bool {
	if cached.LatestTag == "" || !IsValidReleaseTag(cached.LatestTag) || cached.CheckedAt.IsZero() {
		return false
	}
	if cached.CheckedAt.After(now.Add(5 * time.Minute)) {
		return false
	}
	if now.Sub(cached.CheckedAt) >= ttl {
		return false
	}
	if curVer != "" {
		// Invalidate cached check when the user upgraded/switched the running ship binary.
		if cached.LastCurrentVersion != "" && NormalizeVersion(cached.LastCurrentVersion) != curVer {
			return false
		}
		// Also invalidate legacy cache files whose cached latest release is older than the running binary.
		cachedLatest := NormalizeVersion(cached.LatestVersion)
		if cachedLatest == "" {
			cachedLatest = NormalizeVersion(cached.LatestTag)
		}
		if IsNewer(cachedLatest, curVer) {
			return false
		}
	}
	return true
}

// Check queries GitHub Releases (with local caching) and resolves the install-method-specific upgrade command.
func Check(ctx context.Context, opts CheckOptions) (*Result, error) {
	repo := opts.Repo
	if repo == "" || !isValidRepo(repo) {
		repo = DefaultRepo
	}
	cachePath := opts.CachePath
	if cachePath == "" {
		cachePath = DefaultCachePath()
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	curVer := NormalizeVersion(opts.CurrentVersion)

	cached, hasCache := readCache(cachePath)
	if !opts.Force && hasCache && cacheIsFresh(cached, curVer, ttl, time.Now().UTC()) {
		return buildResult(curVer, cached, opts.ExecPath, repo, opts.Env), nil
	}

	latestTag, releaseURL, err := fetchLatestRelease(ctx, repo, opts.HTTPClient, opts.LatestBaseURL, opts.APIBaseURL)
	if err != nil {
		// Fall back to stale cache silently only if the cached tag is valid; otherwise return error.
		if hasCache && IsValidReleaseTag(cached.LatestTag) {
			return buildResult(curVer, cached, opts.ExecPath, repo, opts.Env), nil
		}
		return nil, err
	}

	rec := cacheRecord{
		CheckedAt:          time.Now().UTC(),
		LatestTag:          latestTag,
		LatestVersion:      NormalizeVersion(latestTag),
		ReleaseURL:         releaseURL,
		LastCurrentVersion: curVer,
		DismissedVersion:   cached.DismissedVersion,
	}
	_ = writeCache(cachePath, rec)
	return buildResult(curVer, rec, opts.ExecPath, repo, opts.Env), nil
}

func buildResult(curVer string, rec cacheRecord, execPath, repo string, env *DetectEnv) *Result {
	if repo == "" || !isValidRepo(repo) {
		repo = DefaultRepo
	}
	latestVer := NormalizeVersion(rec.LatestVersion)
	if latestVer == "" {
		latestVer = NormalizeVersion(rec.LatestTag)
	}
	hasUpdate := IsNewer(curVer, latestVer)
	skipped := hasUpdate && rec.DismissedVersion != "" && NormalizeVersion(rec.DismissedVersion) == latestVer
	relURL := ""
	if IsValidReleaseTag(rec.LatestTag) {
		relURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, rec.LatestTag)
	}
	return &Result{
		CurrentVersion: curVer,
		LatestVersion:  latestVer,
		LatestTag:      rec.LatestTag,
		ReleaseURL:     relURL,
		HasUpdate:      hasUpdate,
		Skipped:        skipped,
		Install:        DetectInstallMethod(execPath, rec.LatestTag, repo, env),
		CheckedAt:      rec.CheckedAt,
	}
}

func fetchLatestRelease(ctx context.Context, repo string, client *http.Client, latestURL, apiURL string) (tag, releaseURL string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	if latestURL == "" {
		latestURL = fmt.Sprintf("https://github.com/%s/releases/latest", repo)
	}
	if apiURL == "" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	}

	// 1. Prefer redirect inspection on /releases/latest (avoids GitHub API rate limits).
	noFollow := &http.Client{
		Timeout: checkTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if client != nil && client.Transport != nil {
		noFollow.Transport = client.Transport
	}
	if req, rerr := http.NewRequestWithContext(cctx, http.MethodHead, latestURL, nil); rerr == nil {
		req.Header.Set("User-Agent", "ship-herdr")
		if resp, derr := noFollow.Do(req); derr == nil {
			_ = resp.Body.Close()
			if loc := resp.Header.Get("Location"); loc != "" {
				if idx := strings.Index(loc, "/releases/tag/"); idx >= 0 {
					t := strings.TrimSpace(loc[idx+len("/releases/tag/"):])
					if cut := strings.IndexAny(t, "?#"); cut >= 0 {
						t = t[:cut]
					}
					if IsValidReleaseTag(t) {
						return t, fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, t), nil
					}
				}
			}
		}
	}

	// 2. Fallback to GitHub Releases API.
	hcClient := client
	if hcClient == nil {
		hcClient = &http.Client{Timeout: checkTimeout}
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "ship-herdr")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := hcClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("release check returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", err
	}
	t := strings.TrimSpace(payload.TagName)
	if !IsValidReleaseTag(t) {
		return "", "", fmt.Errorf("release check returned invalid tag_name %q", t)
	}
	u := fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, t)
	return t, u, nil
}
