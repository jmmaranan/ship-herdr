package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/control"
)

func TestSkillInstallTargetsAndDryRun(t *testing.T) {
	// 1. --dir writes SKILL.md with 0600 permissions and YAML frontmatter.
	destDir := filepath.Join(t.TempDir(), "custom-skill")
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"skill", "install", "--dir", destDir}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("skill install --dir exit=%d stderr=%q", code, errBuf.String())
	}
	skillPath := filepath.Join(destDir, "SKILL.md")
	data, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read installed SKILL.md: %v", err)
	}
	if !strings.HasPrefix(string(data), "---\nname: ship-herdr\n") {
		t.Fatalf("expected YAML frontmatter with name: ship-herdr in SKILL.md, got:\n%s", string(data[:min(120, len(data))]))
	}
	if !strings.Contains(string(data), "source: ship-herdr") {
		t.Fatalf("expected ownership marker source: ship-herdr in SKILL.md")
	}
	if !strings.Contains(string(data), "ship ls") {
		t.Fatalf("expected embedded skill content in SKILL.md")
	}

	// 1b. Refuses to overwrite a non-ship-herdr SKILL.md unless --force is passed.
	foreignDir := filepath.Join(t.TempDir(), "foreign-skill")
	if err := os.MkdirAll(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignFile := filepath.Join(foreignDir, "SKILL.md")
	if err := os.WriteFile(foreignFile, []byte("# user custom skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"skill", "install", "--dir", foreignDir}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "refusing to overwrite") {
		t.Fatalf("expected refusal on non-ship-herdr SKILL.md, exit=%d stderr=%q", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"skill", "install", "--dir", foreignDir, "--force"}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected --force to overwrite foreign SKILL.md, exit=%d stderr=%q", code, errBuf.String())
	}

	// 2. --dry-run does not write any file.
	dryDir := filepath.Join(t.TempDir(), "dry-skill")
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"skill", "install", "--dir", dryDir, "--dry-run"}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("skill install --dry-run exit=%d stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(dryDir, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("expected --dry-run not to create SKILL.md")
	}

	// 3. --target all installs deduplicated {claude, agents} paths under HOME.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"skill", "install", "--target", "all", "--json"}, GlobalOptions{}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("skill install --target all exit=%d stderr=%q", code, errBuf.String())
	}
	var payload struct {
		Paths  []string `json:"paths"`
		DryRun bool     `json:"dry_run"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal skill install JSON: %v (raw=%q)", err, out.String())
	}
	if len(payload.Paths) != 2 || payload.DryRun {
		t.Fatalf("unexpected skill install --target all payload (expected 2 deduplicated paths): %+v", payload)
	}
	for _, p := range payload.Paths {
		if !strings.Contains(p, filepath.Join("skills", "ship-herdr", "SKILL.md")) {
			t.Errorf("expected ship-herdr skill dir, got %s", p)
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected installed skill at %s: %v", p, err)
		}
	}
	// Explicit --target gemini uses ~/.gemini/skills/ship-herdr/SKILL.md; --target agy uses ~/.gemini/config/skills/ship-herdr/SKILL.md.
	gemPaths, err := resolveSkillInstallTargets("gemini", "")
	if err != nil || len(gemPaths) != 1 || gemPaths[0] != filepath.Join(fakeHome, ".gemini", "skills", "ship-herdr", "SKILL.md") {
		t.Fatalf("unexpected gemini target: %v (err=%v)", gemPaths, err)
	}
	agyPaths, err := resolveSkillInstallTargets("agy", "")
	if err != nil || len(agyPaths) != 1 || agyPaths[0] != filepath.Join(fakeHome, ".gemini", "config", "skills", "ship-herdr", "SKILL.md") {
		t.Fatalf("unexpected agy target: %v (err=%v)", agyPaths, err)
	}
}

func TestCLIPromptAndPickPlainAndJSON(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "sh-pk-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "c.sock")
	srv, err := control.Listen(sock, func(ctx context.Context, req control.Request) control.Response {
		switch req.Command {
		case "ui.prompt":
			if req.Args["prompt"] == "cancel-me" {
				return control.Response{OK: false, Error: "cancelled"}
			}
			return control.Response{OK: true, Data: map[string]any{"value": "hello-world"}}
		case "ui.pick":
			choices, _ := req.Args["choices"].([]any)
			if len(choices) < 2 {
				return control.Response{OK: false, Error: "expected >= 2 choices"}
			}
			return control.Response{OK: true, Data: map[string]any{"value": choices[1], "index": 1}}
		default:
			return control.Response{OK: false, Error: "unexpected command " + req.Command}
		}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer srv.Close()

	// 1. ship prompt outputs plain text even when piped (StdoutIsTTY=false).
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"prompt", "--title", "Ask", "Your", "name?"}, GlobalOptions{ControlSocket: sock}, &out, &errBuf)
	if code != 0 || strings.TrimSpace(out.String()) != "hello-world" {
		t.Fatalf("ship prompt exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 2. ship prompt --json outputs JSON.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"prompt", "--json", "Your name?"}, GlobalOptions{ControlSocket: sock}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"value": "hello-world"`) {
		t.Fatalf("ship prompt --json exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 3. ship prompt cancel exits 130.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"prompt", "cancel-me"}, GlobalOptions{ControlSocket: sock}, &out, &errBuf)
	if code != 130 {
		t.Fatalf("expected cancelled prompt exit=130, got %d", code)
	}

	// 4. ship pick reads newline-delimited choices from stdin and outputs plain text by default.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"pick", "--title", "Branch"}, GlobalOptions{
		ControlSocket: sock,
		Stdin:         strings.NewReader("main\nfeat/auth\nfix/ui\n"),
	}, &out, &errBuf)
	if code != 0 || strings.TrimSpace(out.String()) != "feat/auth" {
		t.Fatalf("ship pick stdin exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 5. ship pick --json returns value + index.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"pick", "--json", "dev", "staging", "prod"}, GlobalOptions{ControlSocket: sock}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"value": "staging"`) || !strings.Contains(out.String(), `"index": 1`) {
		t.Fatalf("ship pick --json exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}
