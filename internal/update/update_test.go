package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsNewer(t *testing.T) {
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"0.1.2", "0.1.3", true},
		{"v0.1.2", "v0.2.0", true},
		{"0.1.2", "1.0.0", true},
		{"0.1.2", "0.1.2", false},
		{"0.1.3", "0.1.2", false},
		{"0.1.3-rc1", "0.1.3", true},
		{"0.1.3", "0.1.3-rc1", false},
		{"0.1.3-rc.2", "0.1.3-rc.10", true},
		{"0.1.3-rc.10", "0.1.3-rc.2", false},
		{"1.0.0-alpha", "1.0.0-alpha.1", true},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", true},
		{"1.0.0-1", "1.0.0-alpha", true},
		{"1.0.0-alpha", "1.0.0-1", false},
		{"dev", "0.1.3", false},
		{"", "0.1.3", false},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.cur, tc.lat); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestDetectInstallMethod(t *testing.T) {
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	noRead := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	idLink := func(p string) (string, error) { return p, nil }
	failCmd := func(string, ...string) (string, error) { return "", errors.New("not owned") }

	// 1. Homebrew (macOS / Linuxbrew)
	hb := DetectInstallMethod("/opt/homebrew/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "darwin", GOARCH: "arm64", HomeDir: "/Users/dev",
		Stat: noStat, ReadFile: noRead, RunCmd: failCmd,
		EvalLinks: func(string) (string, error) { return "/opt/homebrew/Cellar/ship-herdr/0.1.2/bin/ship", nil },
	})
	if hb.Method != MethodHomebrew || hb.Command != "brew upgrade ship-herdr" || !hb.CanRunInTab {
		t.Fatalf("unexpected Homebrew detect: %+v", hb)
	}

	// 2. Arch Linux (pacman)
	arch := DetectInstallMethod("/usr/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink,
		RunCmd: func(name string, args ...string) (string, error) {
			if name == "pacman" {
				return "/usr/bin/ship is owned by ship-herdr 0.1.2-1", nil
			}
			return "", errors.New("nope")
		},
	})
	if arch.Method != MethodPacman || !strings.Contains(arch.Command, "ship-herdr_0.1.3_linux_amd64.pkg.tar.zst") || !strings.Contains(arch.Command, "sudo pacman -U") {
		t.Fatalf("unexpected Pacman detect: %+v", arch)
	}

	// 3. Debian / Ubuntu (dpkg)
	deb := DetectInstallMethod("/usr/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "arm64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink,
		RunCmd: func(name string, args ...string) (string, error) {
			if name == "dpkg" {
				return "ship-herdr: /usr/bin/ship", nil
			}
			return "", errors.New("nope")
		},
	})
	if deb.Method != MethodApt || !strings.Contains(deb.Command, "ship-herdr_0.1.3_linux_arm64.deb") || !strings.Contains(deb.Command, "sudo dpkg -i") {
		t.Fatalf("unexpected dpkg detect: %+v", deb)
	}

	// 4. RPM
	rpm := DetectInstallMethod("/usr/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink,
		RunCmd: func(name string, args ...string) (string, error) {
			if name == "rpm" {
				return "ship-herdr-0.1.2-1.x86_64", nil
			}
			return "", errors.New("nope")
		},
	})
	if rpm.Method != MethodRpm || !strings.Contains(rpm.Command, "ship-herdr_0.1.3_linux_amd64.rpm") || !strings.Contains(rpm.Command, "sudo rpm -Uvh") {
		t.Fatalf("unexpected rpm detect: %+v", rpm)
	}

	// 5. go install (~/go/bin)
	goInst := DetectInstallMethod("/home/dev/go/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink, RunCmd: failCmd,
	})
	if goInst.Method != MethodGoInstall || goInst.Command != "go install github.com/jmmaranan/ship-herdr/cmd/ship@v0.1.3" {
		t.Fatalf("unexpected go install detect: %+v", goInst)
	}

	// 6. Source checkout
	src := DetectInstallMethod("/home/dev/code/ship-herdr/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		EvalLinks: idLink, RunCmd: failCmd,
		Stat: func(p string) (os.FileInfo, error) {
			if p == "/home/dev/code/ship-herdr/.git" {
				return nil, nil
			}
			return nil, os.ErrNotExist
		},
		ReadFile: func(p string) ([]byte, error) {
			if p == "/home/dev/code/ship-herdr/go.mod" {
				return []byte("module github.com/jmmaranan/ship-herdr\n"), nil
			}
			return nil, os.ErrNotExist
		},
	})
	if src.Method != MethodSource || src.CanRunInTab || !strings.Contains(src.Command, "go build") {
		t.Fatalf("unexpected source build detect: %+v", src)
	}

	// 7. Quick install script (~/.local/bin)
	script := DetectInstallMethod("/home/dev/.local/bin/ship", "v0.1.3", DefaultRepo, &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink, RunCmd: failCmd,
	})
	if script.Method != MethodInstallScript || !strings.Contains(script.Command, "install.sh | sh") || !script.CanRunInTab {
		t.Fatalf("unexpected install script detect: %+v", script)
	}
}

func TestCheckRedirectCacheAndSkip(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/releases/latest" {
			w.Header().Set("Location", "https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.3")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "update-check.json")
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	noRead := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	env := &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead,
		EvalLinks: func(p string) (string, error) { return p, nil },
		RunCmd:    func(string, ...string) (string, error) { return "", errors.New("none") },
	}

	// 1. Fresh check hits redirect endpoint and writes cache.
	res, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.2",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "0.1.3" || res.Skipped || hits != 1 {
		t.Fatalf("unexpected Check result: %+v (hits=%d)", res, hits)
	}

	// 2. Subsequent check within TTL serves from cache with zero network hits.
	res2, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.2",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil || hits != 1 || !res2.HasUpdate {
		t.Fatalf("expected cached check with 0 extra hits, got res=%+v err=%v hits=%d", res2, err, hits)
	}

	// 3. Skipping 0.1.3 persists across checks.
	if err := SaveSkippedVersion(cachePath, "v0.1.3"); err != nil {
		t.Fatalf("SaveSkippedVersion: %v", err)
	}
	res3, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.2",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil || !res3.Skipped {
		t.Fatalf("expected Skipped=true after SaveSkippedVersion, got %+v err=%v", res3, err)
	}
}

func TestCheckInvalidatesCacheOnVersionChangeOrNewerCurrent(t *testing.T) {
	latestTag := "v0.1.2"
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/releases/latest" {
			w.Header().Set("Location", "https://github.com/jmmaranan/ship-herdr/releases/tag/"+latestTag)
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "update-check.json")
	env := &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat:      func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		ReadFile:  func(string) ([]byte, error) { return nil, os.ErrNotExist },
		EvalLinks: func(p string) (string, error) { return p, nil },
		RunCmd:    func(string, ...string) (string, error) { return "", errors.New("none") },
	}

	// 1. Legacy cache file written without last_current_version (e.g. from ship 0.1.2)
	// says latest is 0.1.2, checked 1 minute ago.
	legacyJSON := `{"checked_at":"` + time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano) + `","latest_tag":"v0.1.2","latest_version":"0.1.2","release_url":"https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.2"}`
	if err := os.WriteFile(cachePath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Running 0.1.3 must recognize 0.1.3 > cached 0.1.2 and fetch live v0.1.4 immediately.
	latestTag = "v0.1.4"
	res, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.3",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil {
		t.Fatalf("Check after upgrade from legacy cache: %v", err)
	}
	if hits != 1 || !res.HasUpdate || res.LatestVersion != "0.1.4" {
		t.Fatalf("expected live refresh to v0.1.4, got res=%+v hits=%d", res, hits)
	}

	// 2. Repeating check on same version 0.1.3 within TTL hits cache (still 1 hit).
	res2, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.3",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil || hits != 1 || res2.LatestVersion != "0.1.4" {
		t.Fatalf("expected cached check for unchanged 0.1.3, got res=%+v err=%v hits=%d", res2, err, hits)
	}

	// 3. Upgrading to 0.1.4 changes LastCurrentVersion -> invalidates cache and checks live.
	latestTag = "v0.1.5"
	res3, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.4",
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err != nil {
		t.Fatalf("Check after upgrade to 0.1.4: %v", err)
	}
	if hits != 2 || !res3.HasUpdate || res3.LatestVersion != "0.1.5" {
		t.Fatalf("expected cache invalidation on version change 0.1.3->0.1.4, got res=%+v hits=%d", res3, hits)
	}
}

func TestReleaseTagValidationAndShellQuoting(t *testing.T) {
	valid := []string{"v0.1.5", "0.1.5", "v1.2.3-rc.1", "2.0.0-beta1"}
	for _, tag := range valid {
		if !IsValidReleaseTag(tag) {
			t.Errorf("IsValidReleaseTag(%q) = false, want true", tag)
		}
	}
	invalid := []string{
		"",
		"v0.1.5';id;#",
		"v0.1.5$(whoami)",
		"v0.1.5`id`",
		"v0.1.5\necho pwn",
		"v0.1.5\n",
		"../v0.1.5",
		"v0.1.5..evil",
	}
	for _, tag := range invalid {
		if IsValidReleaseTag(tag) {
			t.Errorf("IsValidReleaseTag(%q) = true, want false", tag)
		}
	}

	// Custom install dir must pass SHIP_INSTALL_DIR to `sh`, safely single-quoted.
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	noRead := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	idLink := func(p string) (string, error) { return p, nil }
	failCmd := func(string, ...string) (string, error) { return "", errors.New("nope") }
	env := &DetectEnv{
		GOOS: "linux", GOARCH: "amd64", HomeDir: "/home/dev",
		Stat: noStat, ReadFile: noRead, EvalLinks: idLink, RunCmd: failCmd,
	}
	custom := DetectInstallMethod("/tmp/my dir/it's/ship", "v0.1.5", DefaultRepo, env)
	wantSub := `| SHIP_INSTALL_DIR='/tmp/my dir/it'\''s' sh`
	if custom.Method != MethodInstallScript || !strings.Contains(custom.Command, wantSub) {
		t.Fatalf("custom install dir command = %q, want substring %q", custom.Command, wantSub)
	}

	// Malicious tag passed to DetectInstallMethod must be sanitized to @latest (never interpolated raw).
	bad := DetectInstallMethod("/home/dev/go/bin/ship", "v0.1.5';id;#", DefaultRepo, env)
	if bad.Command != "go install github.com/jmmaranan/ship-herdr/cmd/ship@latest" {
		t.Fatalf("expected invalid tag to sanitize to @latest, got %+v", bad)
	}

	// Malicious server redirect / API tag must fail Check with an error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			w.Header().Set("Location", "https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.5';id;#")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.1.5$(whoami)","html_url":"https://example.com"}`))
	}))
	defer srv.Close()

	_, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "0.1.4",
		CachePath:      filepath.Join(t.TempDir(), "cache.json"),
		ExecPath:       "/home/dev/.local/bin/ship",
		LatestBaseURL:  srv.URL + "/releases/latest",
		APIBaseURL:     srv.URL + "/api/latest",
		Env:            env,
	})
	if err == nil {
		t.Fatalf("expected Check to reject malicious release tags from server")
	}
}
