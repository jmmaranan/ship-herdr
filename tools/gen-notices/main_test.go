package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverNoticeFilesOrderingAndConfinement(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustWrite("PATENTS", "patents body\r\n")
	mustWrite("LICENSE.txt", "license txt\n\n")
	mustWrite("LICENSE-MIT", "license mit\n")
	mustWrite("LICENSE", "license primary\n")
	mustWrite("COPYING", "copying body\n")
	mustWrite("NOTICE.md", "notice md\n")
	mustWrite("NOTICE", "notice body\r\n\r\n")
	mustWrite("README.md", "ignore me\n")
	mustWrite("LICENSED_HELPER.go", "ignore unrelated prefix\n")
	mustWrite("license.go", "package foo\n")
	mustWrite("notice_test.go", "package foo\n")
	mustWrite("copying.sh", "#!/bin/sh\n")
	if err := os.Mkdir(filepath.Join(dir, "LICENSE.d"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	files, err := discoverNoticeFiles(dir)
	if err != nil {
		t.Fatalf("discoverNoticeFiles: %v", err)
	}
	wantOrder := []string{"NOTICE", "NOTICE.md", "LICENSE", "LICENSE-MIT", "LICENSE.txt", "COPYING", "PATENTS"}
	if len(files) != len(wantOrder) {
		t.Fatalf("got %d files (%+v), want %v", len(files), files, wantOrder)
	}
	for i, name := range wantOrder {
		if files[i].Name != name {
			t.Errorf("files[%d].Name = %q, want %q", i, files[i].Name, name)
		}
		if strings.Contains(files[i].Content, "\r") || strings.HasSuffix(files[i].Content, "\n") {
			t.Errorf("files[%d] (%s) not normalized: %q", i, name, files[i].Content)
		}
	}

	// Missing license directory must fail explicitly.
	emptyDir := t.TempDir()
	if _, err := discoverNoticeFiles(emptyDir); err == nil {
		t.Fatal("expected error for directory with no license/notice files")
	}

	// Symlink escaping the module root must be refused by os.OpenRoot.
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	escapeDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(escapeDir, "LICENSE")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := discoverNoticeFiles(escapeDir); err == nil {
		t.Fatal("expected os.OpenRoot to reject escaping LICENSE symlink")
	}
}

func TestParseGoListModulesAndReplace(t *testing.T) {
	stream := strings.Join([]string{
		`{"Standard":true}`,
		`{"Module":{"Path":"github.com/jmmaranan/ship-herdr","Main":true,"Dir":"/repo"}}`,
		`{"Module":{"Path":"example.com/a","Version":"v1.2.3","Dir":"/cache/a"}}`,
		`{"Module":{"Path":"example.com/b","Version":"v0.1.0","Dir":"/cache/b","Replace":{"Path":"example.com/b","Version":"v0.2.0","Dir":"/cache/b2"}}}`,
		`{"Module":{"Path":"example.com/a","Version":"v1.2.3","Dir":"/cache/a"}}`,
	}, "\n")

	out := make(map[string]moduleInfo)
	if err := parseGoListModules(strings.NewReader(stream), out); err != nil {
		t.Fatalf("parseGoListModules: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("got %d modules, want 2: %+v", len(out), out)
	}
	if got := out["example.com/b"]; got.Version != "v0.2.0" || got.Dir != "/cache/b2" {
		t.Fatalf("replaced module = %+v, want v0.2.0 /cache/b2", got)
	}

	// Version mismatch across targets must fail.
	conflict := `{"Module":{"Path":"example.com/a","Version":"v9.9.9","Dir":"/cache/a9"}}`
	if err := parseGoListModules(strings.NewReader(conflict), out); err == nil {
		t.Fatal("expected error on conflicting module versions across targets")
	}
}

func TestRenderNoticesAndCheckDrift(t *testing.T) {
	sections := []noticeSection{
		{
			Title: "Go Standard Library (https://go.dev)",
			Files: []noticeFile{
				{Name: "LICENSE", Content: "go license"},
				{Name: "PATENTS", Content: "go patents"},
			},
		},
		{
			Title: "example.com/mod (v1.0.0)",
			Files: []noticeFile{
				{Name: "NOTICE", Content: "mod notice"},
				{Name: "LICENSE", Content: "mod license"},
			},
		},
	}

	first := renderNotices(sections)
	second := renderNotices(sections)
	if !bytes.Equal(first, second) {
		t.Fatal("renderNotices is not deterministic")
	}
	if !strings.HasSuffix(string(first), "mod license\n") || strings.HasSuffix(string(first), "\n\n") {
		t.Fatalf("unexpected EOF newline formatting: %q", string(first[len(first)-20:]))
	}

	outFile := filepath.Join(t.TempDir(), "THIRD_PARTY_NOTICES")
	if err := writeFileAtomic(outFile, first); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	if err := checkNoticesFile(outFile, first); err != nil {
		t.Fatalf("checkNoticesFile on matching file failed: %v", err)
	}

	drifted := bytes.Replace(first, []byte("v1.0.0"), []byte("v1.0.1"), 1)
	err := checkNoticesFile(outFile, drifted)
	if err == nil || !strings.Contains(err.Error(), "out of date") || !strings.Contains(err.Error(), "go run ./tools/gen-notices") {
		t.Fatalf("expected drift error with regeneration hint, got %v", err)
	}
}
