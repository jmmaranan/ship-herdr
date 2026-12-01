package hc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultInstallerURL is the official herdr-core installer script URL for Linux and macOS.
const DefaultInstallerURL = "https://releases.herdr.dev/core/install.sh"

const maxInstallerBytes = 1 << 20 // 1 MiB safety limit

// InstallOptions controls how EnsureInstalled locates or installs herdr-core (hc).
type InstallOptions struct {
	HCBinary     string
	Interactive  bool
	AutoYes      bool
	In           io.Reader
	Out          io.Writer
	InstallerURL string
	HTTPClient   *http.Client

	// Test hooks (nil in production).
	lookPath     func(string) (string, error)
	homeDir      func() (string, error)
	fallbackDirs []string
	extraEnv     []string
}

// ResolveBinary finds the herdr-core executable. When bin is "" or "hc", it checks PATH first
// and then falls back to common user/system install locations (~/.local/bin/hc,
// /opt/homebrew/bin/hc, /usr/local/bin/hc) so ship works immediately after installation even
// before a shell reloads PATH.
func ResolveBinary(bin string) (string, bool) {
	return resolveBinaryWith(bin, exec.LookPath, os.UserHomeDir, nil)
}

func resolveBinaryWith(
	bin string,
	lookPath func(string) (string, error),
	homeDir func() (string, error),
	fallbackDirs []string,
) (string, bool) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = "hc"
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if p, err := lookPath(bin); err == nil && p != "" {
		return p, true
	}
	if bin != "hc" {
		return "", false
	}
	dirs := fallbackDirs
	if dirs == nil {
		if homeDir == nil {
			homeDir = os.UserHomeDir
		}
		if home, err := homeDir(); err == nil && home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	for _, dir := range dirs {
		cand := filepath.Join(dir, "hc")
		if isExecutableFile(cand) {
			return cand, true
		}
	}
	return "", false
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	return fi.Mode()&0o111 != 0
}

// EnsureInstalled returns a usable path to the herdr-core (hc) binary. If default "hc" is not
// found and opts.Interactive is true, it prompts the user (unless opts.AutoYes is set), downloads
// the official installer over HTTPS, executes it with sh, and resolves the newly installed binary.
func EnsureInstalled(ctx context.Context, opts InstallOptions) (string, error) {
	bin := strings.TrimSpace(opts.HCBinary)
	if bin == "" {
		bin = "hc"
	}
	lookPath := opts.lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	homeDir := opts.homeDir
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	if resolved, ok := resolveBinaryWith(bin, lookPath, homeDir, opts.fallbackDirs); ok {
		return resolved, nil
	}
	if bin != "hc" {
		return "", fmt.Errorf("herdr-core executable %q not found", bin)
	}

	installerURL := strings.TrimSpace(opts.InstallerURL)
	if installerURL == "" {
		installerURL = DefaultInstallerURL
	}
	if !opts.Interactive {
		return "", fmt.Errorf("herdr-core (hc) not found on PATH; install it with:\n  curl -fsSL %s | sh", installerURL)
	}

	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stderr
	}

	if !opts.AutoYes {
		fmt.Fprintf(out, "ship-herdr requires herdr-core (hc), which was not found on your PATH.\n")
		fmt.Fprintf(out, "Install herdr-core now from %s? [Y/n] ", installerURL)
		type readRes struct {
			line string
			err  error
		}
		ch := make(chan readRes, 1)
		go func() {
			line, err := bufio.NewReader(in).ReadString('\n')
			ch <- readRes{line: line, err: err}
		}()
		var res readRes
		select {
		case <-ctx.Done():
			fmt.Fprintln(out)
			return "", fmt.Errorf("herdr-core installation cancelled; install manually with:\n  curl -fsSL %s | sh", installerURL)
		case res = <-ch:
		}
		answer := strings.ToLower(strings.TrimSpace(res.line))
		// Treat EOF with no input (e.g. Ctrl+D) as cancel so we never install unexpectedly.
		if res.err != nil && answer == "" && !strings.Contains(res.line, "\n") {
			fmt.Fprintln(out)
			return "", fmt.Errorf("herdr-core installation cancelled; install manually with:\n  curl -fsSL %s | sh", installerURL)
		}
		if answer != "" && answer != "y" && answer != "yes" {
			return "", fmt.Errorf("herdr-core installation declined; install manually with:\n  curl -fsSL %s | sh", installerURL)
		}
	}

	fmt.Fprintf(out, "Installing herdr-core from %s...\n", installerURL)
	var client *http.Client
	if opts.HTTPClient == nil {
		client = &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: noHTTPSDowngradeCheckRedirect,
		}
	} else {
		cp := *opts.HTTPClient
		if cp.CheckRedirect == nil {
			cp.CheckRedirect = noHTTPSDowngradeCheckRedirect
		}
		client = &cp
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, installerURL, nil)
	if err != nil {
		return "", fmt.Errorf("prepare herdr-core installer request: %w", err)
	}
	req.Header.Set("User-Agent", "ship-herdr")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download herdr-core installer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download herdr-core installer: unexpected HTTP status %s", resp.Status)
	}
	script, err := io.ReadAll(io.LimitReader(resp.Body, maxInstallerBytes+1))
	if err != nil {
		return "", fmt.Errorf("read herdr-core installer: %w", err)
	}
	if len(script) == 0 {
		return "", errors.New("herdr-core installer script was empty")
	}
	if len(script) > maxInstallerBytes {
		return "", fmt.Errorf("herdr-core installer script exceeded %d bytes", maxInstallerBytes)
	}

	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = bytes.NewReader(script)
	cmd.Stdout = out
	cmd.Stderr = out
	if len(opts.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), opts.extraEnv...)
	}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("run herdr-core installer: %w", err)
	}

	resolved, ok := resolveBinaryWith("hc", lookPath, homeDir, opts.fallbackDirs)
	if !ok {
		return "", errors.New("herdr-core installer finished, but `hc` was not found on PATH or in ~/.local/bin/hc")
	}
	if _, err := lookPath("hc"); err != nil {
		fmt.Fprintf(out, "Installed herdr-core at %s (tip: add %s to your PATH to run `hc` directly).\n", resolved, filepath.Dir(resolved))
	}
	return resolved, nil
}

func noHTTPSDowngradeCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("refusing redirect from https to %s", req.URL.Scheme)
	}
	return nil
}
