package hc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveBinaryFallbackLocation(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hcPath := filepath.Join(binDir, "hc")
	if err := os.WriteFile(hcPath, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	missLookPath := func(string) (string, error) { return "", errors.New("not in PATH") }
	got, ok := resolveBinaryWith("hc", missLookPath, func() (string, error) { return home, nil }, []string{binDir})
	if !ok || got != hcPath {
		t.Fatalf("resolveBinaryWith fallback = (%q, %v), want (%q, true)", got, ok, hcPath)
	}

	// Custom binary names must not fall back to ~/.local/bin/hc.
	if got2, ok2 := resolveBinaryWith("/custom/missing/hc", missLookPath, func() (string, error) { return home, nil }, []string{binDir}); ok2 || got2 != "" {
		t.Fatalf("expected custom missing binary not to fall back, got (%q, %v)", got2, ok2)
	}
}

func TestEnsureInstalledPromptedFlow(t *testing.T) {
	ctx := context.Background()
	missLookPath := func(string) (string, error) { return "", errors.New("not found") }

	// 1. Non-interactive fails fast with clear manual install hint (never fetches).
	emptyHome := t.TempDir()
	emptyBin := filepath.Join(emptyHome, ".local", "bin")
	_, err := EnsureInstalled(ctx, InstallOptions{
		HCBinary:     "hc",
		Interactive:  false,
		lookPath:     missLookPath,
		homeDir:      func() (string, error) { return emptyHome, nil },
		fallbackDirs: []string{emptyBin},
	})
	if err == nil || !strings.Contains(err.Error(), DefaultInstallerURL) {
		t.Fatalf("expected non-interactive install hint error, got %v", err)
	}

	// 2. Interactive decline ("n\n") or EOF (Ctrl+D) cancels without downloading.
	for name, input := range map[string]string{"declined": "n\n", "eof": ""} {
		var out bytes.Buffer
		_, err := EnsureInstalled(ctx, InstallOptions{
			HCBinary:     "hc",
			Interactive:  true,
			In:           strings.NewReader(input),
			Out:          &out,
			lookPath:     missLookPath,
			homeDir:      func() (string, error) { return emptyHome, nil },
			fallbackDirs: []string{emptyBin},
		})
		if err == nil {
			t.Fatalf("%s: expected error when user does not confirm", name)
		}
		if !strings.Contains(out.String(), "[Y/n]") {
			t.Fatalf("%s: expected prompt on stderr, got %q", name, out.String())
		}
	}

	// 3. Interactive confirm (Enter = default Yes) downloads script, executes it, and resolves ~/.local/bin/hc.
	installHome := t.TempDir()
	installBinDir := filepath.Join(installHome, ".local", "bin")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "#!/bin/sh\nset -e\nmkdir -p %q\nprintf '#!/bin/sh\\necho installed\\n' > %q\nchmod +x %q\n",
			installBinDir, filepath.Join(installBinDir, "hc"), filepath.Join(installBinDir, "hc"))
	}))
	defer srv.Close()

	var out bytes.Buffer
	got, err := EnsureInstalled(ctx, InstallOptions{
		HCBinary:     "hc",
		Interactive:  true,
		In:           strings.NewReader("\n"),
		Out:          &out,
		InstallerURL: srv.URL,
		HTTPClient:   srv.Client(),
		lookPath:     missLookPath,
		homeDir:      func() (string, error) { return installHome, nil },
		fallbackDirs: []string{installBinDir},
	})
	if err != nil {
		t.Fatalf("EnsureInstalled confirm failed: %v\noutput:\n%s", err, out.String())
	}
	wantPath := filepath.Join(installBinDir, "hc")
	if got != wantPath {
		t.Fatalf("EnsureInstalled returned %q, want %q", got, wantPath)
	}
	if !strings.Contains(out.String(), "Installed herdr-core at "+wantPath) {
		t.Fatalf("expected PATH tip on stderr, got:\n%s", out.String())
	}

	// 4. HTTP error status returns clean error.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()
	_, err = EnsureInstalled(ctx, InstallOptions{
		HCBinary:     "hc",
		Interactive:  true,
		AutoYes:      true,
		Out:          &bytes.Buffer{},
		InstallerURL: badSrv.URL,
		HTTPClient:   badSrv.Client(),
		lookPath:     missLookPath,
		homeDir:      func() (string, error) { return emptyHome, nil },
		fallbackDirs: []string{emptyBin},
	})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}

	// 5. Context cancellation (Ctrl+C / SIGINT) unblocks the [Y/n] prompt immediately without installing.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = pw.Close()
		_ = pr.Close()
	}()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	var cancelOut bytes.Buffer
	_, err = EnsureInstalled(cctx, InstallOptions{
		HCBinary:     "hc",
		Interactive:  true,
		In:           pr,
		Out:          &cancelOut,
		lookPath:     missLookPath,
		homeDir:      func() (string, error) { return emptyHome, nil },
		fallbackDirs: []string{emptyBin},
	})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancelled error on ctx.Done(), got %v", err)
	}
	if strings.Contains(cancelOut.String(), "Installing") {
		t.Fatalf("must not print Installing after prompt cancellation, got %q", cancelOut.String())
	}

	// 6. HTTPS -> HTTP downgrade redirect is refused before executing any script.
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "#!/bin/sh\necho should-not-run")
	}))
	defer httpTarget.Close()
	tlsRedirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpTarget.URL, http.StatusFound)
	}))
	defer tlsRedirect.Close()
	_, err = EnsureInstalled(ctx, InstallOptions{
		HCBinary:     "hc",
		Interactive:  true,
		AutoYes:      true,
		Out:          &bytes.Buffer{},
		InstallerURL: tlsRedirect.URL,
		HTTPClient:   tlsRedirect.Client(),
		lookPath:     missLookPath,
		homeDir:      func() (string, error) { return emptyHome, nil },
		fallbackDirs: []string{emptyBin},
	})
	if err == nil || !strings.Contains(err.Error(), "refusing redirect from https to http") {
		t.Fatalf("expected HTTPS->HTTP redirect refusal, got %v", err)
	}
}
