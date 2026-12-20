package app

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

const (
	maxOpenerStderrBytes = 4096
	maxOpenerToastRunes  = 160
)

var (
	openerStderrGrace   = 250 * time.Millisecond
	openerFailureWindow = 10 * time.Second
)

// limitedBuffer captures at most limit bytes while always reporting full writes so a noisy
// child process never blocks on stderr or allocates unbounded memory.
type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func formatOpenerFailure(waitErr error, stderr string) string {
	msg := strings.Join(strings.Fields(stderr), " ")
	if msg == "" && waitErr != nil {
		msg = waitErr.Error()
	}
	if runes := []rune(msg); len(runes) > maxOpenerToastRunes {
		msg = string(runes[:maxOpenerToastRunes-3]) + "..."
	}
	return msg
}

// startOpenerCommand starts cmd with a real stderr pipe (*os.File) drained until EOF so
// background apps spawned by the opener never receive SIGPIPE when writing late warnings,
// while cmd.Wait() returns as soon as the opener process itself exits. Non-zero opener exits
// within openerFailureWindow invoke onFail asynchronously with a bounded stderr snippet.
func startOpenerCommand(cmd *exec.Cmd, onFail func(detail string)) error {
	if cmd == nil {
		return fmt.Errorf("opener command is nil")
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = pw
	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}
	_ = pw.Close()

	stderrBuf := &limitedBuffer{limit: maxOpenerStderrBytes}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		defer func() { _ = pr.Close() }()
		tmp := make([]byte, 4096)
		for {
			n, rerr := pr.Read(tmp)
			if n > 0 {
				_, _ = stderrBuf.Write(tmp[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	grace := openerStderrGrace
	failWindow := openerFailureWindow
	go func() {
		err := cmd.Wait()
		if err == nil {
			return
		}
		if failWindow > 0 && time.Since(startedAt) > failWindow {
			return
		}
		if grace > 0 {
			timer := time.NewTimer(grace)
			select {
			case <-stderrDone:
				timer.Stop()
			case <-timer.C:
			}
		} else {
			select {
			case <-stderrDone:
			default:
			}
		}
		if onFail != nil {
			onFail(formatOpenerFailure(err, stderrBuf.String()))
		}
	}()
	return nil
}

func validateOpenURL(rawURL string) (string, error) {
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

func buildOpenURLCommand(rawURL string) (*exec.Cmd, error) {
	cleanURL, err := validateOpenURL(rawURL)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		// #nosec G204 -- cleanURL validated by validateOpenURL (http/https/mailto, no leading -)
		cmd = exec.Command("open", "--", cleanURL)
	case "windows":
		// #nosec G204 -- cleanURL validated by validateOpenURL (http/https/mailto, no leading -)
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", cleanURL)
	default:
		opener := "xdg-open"
		if _, err := exec.LookPath("xdg-open"); err != nil {
			if _, err2 := exec.LookPath("gio"); err2 == nil {
				// #nosec G204 -- cleanURL validated by validateOpenURL with -- option terminator
				cmd = exec.Command("gio", "open", "--", cleanURL)
			}
		}
		if cmd == nil {
			// #nosec G204 -- fixed xdg-open opener with cleanURL validated by validateOpenURL
			cmd = exec.Command(opener, cleanURL)
		}
	}
	return cmd, nil
}

func defaultOpenURL(rawURL string) error {
	cmd, err := buildOpenURLCommand(rawURL)
	if err != nil {
		return err
	}
	return startOpenerCommand(cmd, nil)
}

func buildOpenPathCommand(absPath string) (*exec.Cmd, error) {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || !filepath.IsAbs(clean) || strings.HasPrefix(clean, "-") {
		return nil, fmt.Errorf("invalid local path %q", absPath)
	}
	if _, err := os.Stat(clean); err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		// #nosec G204 -- clean is an existing absolute path with no leading - and -- terminator
		cmd = exec.Command("open", "--", clean)
	case "windows":
		// #nosec G204 -- clean is an existing absolute path with no leading -
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", clean)
	default:
		if _, err := exec.LookPath("xdg-open"); err == nil {
			// #nosec G204 -- clean is an existing absolute path with no leading -
			cmd = exec.Command("xdg-open", clean)
		} else if _, err2 := exec.LookPath("gio"); err2 == nil {
			// #nosec G204 -- clean is an existing absolute path with -- option terminator
			cmd = exec.Command("gio", "open", "--", clean)
		} else {
			// #nosec G204 -- clean is an existing absolute path with no leading -
			cmd = exec.Command("xdg-open", clean)
		}
	}
	return cmd, nil
}

func defaultOpenPath(absPath string) error {
	cmd, err := buildOpenPathCommand(absPath)
	if err != nil {
		return err
	}
	return startOpenerCommand(cmd, nil)
}

func (a *App) launchOpenerCommand(cmd *exec.Cmd, errPrefix string) error {
	return startOpenerCommand(cmd, func(detail string) {
		a.post(func() {
			if a.state != nil {
				a.state.SetToast(errPrefix+": "+detail, true, 4*time.Second)
			}
			a.markDirty()
		})
	})
}

func (a *App) openExternalURL(rawURL, errPrefix string) error {
	if a.openURLFn != nil {
		return a.openURLFn(rawURL)
	}
	builder := buildOpenURLCommand
	if a.openURLCmdFn != nil {
		builder = a.openURLCmdFn
	}
	cmd, err := builder(rawURL)
	if err != nil {
		return err
	}
	return a.launchOpenerCommand(cmd, errPrefix)
}

func (a *App) openExternalPath(absPath, errPrefix string) error {
	if a.openPathFn != nil {
		return a.openPathFn(absPath)
	}
	builder := buildOpenPathCommand
	if a.openPathCmdFn != nil {
		builder = a.openPathCmdFn
	}
	cmd, err := builder(absPath)
	if err != nil {
		return err
	}
	return a.launchOpenerCommand(cmd, errPrefix)
}

func (a *App) openDetectedLink(ctx context.Context, paneID layout.PaneID, link vt.DetectedLink, preferEditor bool) {
	switch link.Kind {
	case vt.LinkFileLine:
		a.openFileLinkAtLine(ctx, paneID, link.Path, link.Line, preferEditor)
	case vt.LinkOSC8, vt.LinkURL:
		target := strings.TrimSpace(link.Target)
		if target == "" {
			return
		}
		lower := strings.ToLower(target)
		if strings.HasPrefix(lower, "file://") {
			u, err := url.Parse(target)
			if err == nil && u.Path != "" {
				a.openFileLinkAtLine(ctx, paneID, u.Path, 0, preferEditor)
				return
			}
		}
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "mailto:") {
			a.state.SetToast("Unsupported link scheme: "+target, true, 2500*time.Millisecond)
			return
		}
		if err := a.openExternalURL(target, "Open link failed"); err != nil {
			a.state.SetToast("Open link failed: "+err.Error(), true, 3*time.Second)
			return
		}
		shown := target
		if len(shown) > 48 {
			shown = shown[:45] + "..."
		}
		a.state.SetToast("Opened "+shown, false, 2*time.Second)
	}
}

func (a *App) resolvePaneFileLink(paneID layout.PaneID, rawPath string) (rootDir, relPath, machine string, ok bool) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return "", "", "", false
	}

	var candidates []string
	addCand := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		for _, ex := range candidates {
			if ex == dir {
				return
			}
		}
		candidates = append(candidates, dir)
	}

	ws, tab, fp := a.state.FocusedPane()
	if tab != nil && paneID != 0 {
		if p := tab.Panes[paneID]; p != nil {
			fp = p
		}
	}
	if ws != nil {
		machine = ws.Machine
	}
	if fp != nil {
		if t := a.state.Terminals[fp.TerminalAddr]; t != nil {
			addCand(t.EffectiveCwd())
		}
		addCand(fp.LastKnownCwd)
	}
	if a.state.Drawer.Repo.Root != "" && a.state.Drawer.Machine == machine {
		addCand(a.state.Drawer.Repo.Root)
	}
	if a.state.Drawer.RootDir != "" && a.state.Drawer.Machine == machine {
		addCand(a.state.Drawer.RootDir)
	}
	if ws != nil {
		addCand(ws.Cwd)
	}
	if machine == "" {
		addCand(a.opts.InitialCwd)
	}

	expandHome := func(p string) string {
		if machine != "" || !strings.HasPrefix(p, "~/") {
			return p
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
		return p
	}

	for i := range candidates {
		candidates[i] = expandHome(candidates[i])
	}

	expanded := expandHome(rawPath)

	// Remote machine: cannot os.Stat locally; resolve cleanly against pane/workspace root.
	if machine != "" {
		baseRoot := "."
		if len(candidates) > 0 {
			baseRoot = candidates[0]
		}
		if strings.HasPrefix(expanded, "/") {
			cleanAbs := path.Clean(expanded)
			if strings.HasPrefix(baseRoot, "/") {
				prefix := strings.TrimSuffix(path.Clean(baseRoot), "/") + "/"
				if strings.HasPrefix(cleanAbs, prefix) {
					return path.Clean(baseRoot), strings.TrimPrefix(cleanAbs, prefix), machine, true
				}
			}
			return path.Dir(cleanAbs), path.Base(cleanAbs), machine, true
		}
		cleanRel := strings.TrimPrefix(path.Clean(expanded), "./")
		if cleanRel == "" || cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, "../") {
			return "", "", "", false
		}
		return baseRoot, cleanRel, machine, true
	}

	// Local machine: verify file existence against absolute path or candidate workspace roots.
	if filepath.IsAbs(expanded) {
		cleanAbs := filepath.Clean(expanded)
		fi, err := os.Stat(cleanAbs)
		if err != nil || fi.IsDir() {
			return "", "", "", false
		}
		for _, root := range candidates {
			cleanRoot := filepath.Clean(root)
			if rel, rerr := filepath.Rel(cleanRoot, cleanAbs); rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return cleanRoot, filepath.ToSlash(rel), "", true
			}
		}
		return filepath.Dir(cleanAbs), filepath.Base(cleanAbs), "", true
	}

	cleanRel := filepath.Clean(filepath.FromSlash(expanded))
	for _, root := range candidates {
		cleanRoot := filepath.Clean(root)
		joined := filepath.Join(cleanRoot, cleanRel)
		fi, err := os.Stat(joined)
		if err == nil && !fi.IsDir() {
			if rel, rerr := filepath.Rel(cleanRoot, joined); rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return cleanRoot, filepath.ToSlash(rel), "", true
			}
			return filepath.Dir(joined), filepath.Base(joined), "", true
		}
	}
	return "", "", "", false
}

func (a *App) openFileLinkAtLine(ctx context.Context, paneID layout.PaneID, rawPath string, line int, preferEditor bool) {
	rootDir, relPath, machine, ok := a.resolvePaneFileLink(paneID, rawPath)
	if !ok {
		a.state.SetToast("File not found: "+rawPath, true, 2500*time.Millisecond)
		return
	}
	if preferEditor {
		a.openPathInEditorTab(ctx, rootDir, relPath, machine, line)
		return
	}
	a.openDrawerFileAtLine(ctx, rootDir, relPath, machine, line)
}
