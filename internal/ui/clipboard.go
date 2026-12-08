package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// MaxClipboardImageBytes caps clipboard image payloads to 10 MiB.
const MaxClipboardImageBytes = 10 << 20

// ClipboardImage holds raw validated image bytes read from the OS clipboard.
type ClipboardImage struct {
	Bytes []byte
	Ext   string // "png", "jpg", "gif", "webp", "bmp"
}

// CopyToClipboard copies text using a bounded system clipboard helper (so a hung
// wl-copy/xclip process can never block the TUI) and also emits an OSC 52 sequence
// when stdout is a terminal.
func CopyToClipboard(text string) error {
	if text == "" {
		return nil
	}
	// Best-effort OSC 52 for SSH / tmux / modern terminals.
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if len(encoded) <= 100000 {
		_ = writeTTYSequence([]byte("\x1b]52;c;" + encoded + "\x07"))
	}

	candidates := clipboardCommands()
	var lastErr error
	for _, args := range candidates {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		// #nosec G204 -- invokes fixed allowlisted clipboard binary resolved via exec.LookPath
		cmd := exec.CommandContext(ctx, path, args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func clipboardCommands() [][]string {
	switch runtime.GOOS {
	case "darwin":
		return [][]string{{"pbcopy"}}
	case "windows":
		return [][]string{{"clip"}}
	default:
		var cmds [][]string
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			cmds = append(cmds, []string{"wl-copy"})
		}
		cmds = append(cmds,
			[]string{"xclip", "-selection", "clipboard"},
			[]string{"xsel", "--clipboard", "--input"},
		)
		return cmds
	}
}

// ReadClipboardImage reads an image from the local system clipboard (Wayland wl-paste,
// X11 xclip, or macOS pngpaste/osascript) with magic-byte validation and a bounded timeout.
func ReadClipboardImage(ctx context.Context) (*ClipboardImage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	if runtime.GOOS == "darwin" {
		if path, err := exec.LookPath("pngpaste"); err == nil {
			if data, ok := readLimitedCmd(tctx, path, "-"); ok && MatchesImageMagic("png", data) {
				return &ClipboardImage{Bytes: data, Ext: "png"}, nil
			}
		}
		if path, err := exec.LookPath("osascript"); err == nil {
			tmp, err := os.CreateTemp("", "ship-clip-*.png")
			if err == nil {
				tmpPath := tmp.Name()
				_ = tmp.Close()
				defer os.Remove(tmpPath)
				// #nosec G204 -- invokes system osascript with static script and argv-passed private temp file
				cmd := exec.CommandContext(tctx, path,
					"-e", "on run argv",
					"-e", "try",
					"-e", "set d to the clipboard as «class PNGf»",
					"-e", "set f to open for access POSIX file (item 1 of argv) with write permission",
					"-e", "write d to f",
					"-e", "close access f",
					"-e", "end try",
					"-e", "end run",
					"--", tmpPath,
				)
				if cmd.Run() == nil {
					// #nosec G304 -- reads our own private 0600 temp file created above via os.CreateTemp
					if data, rerr := os.ReadFile(tmpPath); rerr == nil && len(data) <= MaxClipboardImageBytes && MatchesImageMagic("png", data) {
						return &ClipboardImage{Bytes: data, Ext: "png"}, nil
					}
				}
			}
		}
		return nil, errors.New("no image in clipboard")
	}

	mimes := []struct {
		mime string
		ext  string
	}{
		{"image/png", "png"},
		{"image/jpeg", "jpg"},
		{"image/webp", "webp"},
		{"image/gif", "gif"},
		{"image/bmp", "bmp"},
	}

	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if wlPaste, err := exec.LookPath("wl-paste"); err == nil {
			for _, m := range mimes {
				if data, ok := readLimitedCmd(tctx, wlPaste, "--type", m.mime); ok && MatchesImageMagic(m.ext, data) {
					return &ClipboardImage{Bytes: data, Ext: m.ext}, nil
				}
			}
		}
	}
	if os.Getenv("DISPLAY") != "" {
		if xclip, err := exec.LookPath("xclip"); err == nil {
			for _, m := range mimes {
				if data, ok := readLimitedCmd(tctx, xclip, "-selection", "clipboard", "-t", m.mime, "-o"); ok && MatchesImageMagic(m.ext, data) {
					return &ClipboardImage{Bytes: data, Ext: m.ext}, nil
				}
			}
		}
	}
	return nil, errors.New("no image in clipboard")
}

func readLimitedCmd(ctx context.Context, bin string, args ...string) ([]byte, bool) {
	// #nosec G204 -- callers pass fixed allowlisted clipboard helper binaries and static flags
	cmd := exec.CommandContext(ctx, bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	data, rerr := io.ReadAll(io.LimitReader(stdout, MaxClipboardImageBytes+1))
	werr := cmd.Wait()
	if rerr != nil || werr != nil || len(data) == 0 || len(data) > MaxClipboardImageBytes {
		return nil, false
	}
	return data, true
}

// MatchesImageMagic validates standard image file headers before writing clipboard payloads.
func MatchesImageMagic(ext string, b []byte) bool {
	switch ext {
	case "png":
		return len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	case "jpg", "jpeg":
		return len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff
	case "gif":
		return len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a")))
	case "webp":
		return len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP"))
	case "bmp":
		return len(b) >= 2 && b[0] == 'B' && b[1] == 'M'
	default:
		return false
	}
}

// SaveClipboardImage writes img to a private UID-scoped temp directory (`0700` dir, `0600` file)
// and prunes files older than 24h.
func SaveClipboardImage(img *ClipboardImage) (string, error) {
	return SaveClipboardImageInDir(filepath.Join(os.TempDir(), fmt.Sprintf("ship-herdr-images-%d", os.Getuid())), img, time.Now())
}

// SaveClipboardImageInDir writes img into dir (`0700` dir, `0600` file) and prunes stale files >24h old.
func SaveClipboardImageInDir(dir string, img *ClipboardImage, now time.Time) (string, error) {
	if img == nil || len(img.Bytes) == 0 {
		return "", errors.New("empty clipboard image")
	}
	ext := img.Ext
	if ext == "" {
		ext = "png"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// #nosec G302 -- private owner-only clipboard temp directory requires 0700 traverse bit
	_ = os.Chmod(dir, 0o700)
	// Best-effort prune of old temp screenshots (>24h).
	if entries, err := os.ReadDir(dir); err == nil {
		cutoff := now.Add(-24 * time.Hour)
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "clip-") {
				continue
			}
			if info, ierr := e.Info(); ierr == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("clip-%s-%s.%s", now.Format("20060102-150405"), hex.EncodeToString(rnd[:]), ext)
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, img.Bytes, 0o600); err != nil {
		return "", err
	}
	return full, nil
}
