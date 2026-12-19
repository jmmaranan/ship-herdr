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
	mustWrite("LICENSE-2.0.txt", "license 2.0\n")
	mustWrite("LICENSE.Apache-2.0", "license apache 2.0\n")
	mustWrite("LICENSE-MIT", "license mit\n")
	mustWrite("LICENSE", "license primary\n")
	mustWrite("UNLICENSE", "unlicense body\n")
	mustWrite("COPYING.LIB", "copying lib\n")
	mustWrite("COPYING.LESSER", "copying lesser\n")
	mustWrite("COPYING", "copying body\n")
	mustWrite("NOTICES", "notices body\n")
	mustWrite("NOTICE.md", "notice md\n")
	mustWrite("NOTICE", "notice body\r\n\r\n")
	mustWrite("README.md", "ignore me\n")
	mustWrite("LICENSED_HELPER.go", "ignore unrelated prefix\n")
	mustWrite("license.go", "package foo\n")
	mustWrite("license.gen.go", "package foo\n")
	mustWrite("license.2.0.go", "package foo\n")
	mustWrite("LICENSE.foo.txt", "ignore unknown qualifier\n")
	mustWrite("LICENSE.txt.txt", "ignore double doc ext\n")
	mustWrite("LICENSE-.txt", "ignore dangling sep\n")
	mustWrite("LICENSES", "ignore plural licenses\n")
	mustWrite("notice_test.go", "package foo\n")
	mustWrite("copying.sh", "#!/bin/sh\n")
	if err := os.Mkdir(filepath.Join(dir, "LICENSE.d"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	files, err := discoverNoticeFiles(dir)
	if err != nil {
		t.Fatalf("discoverNoticeFiles: %v", err)
	}
	wantOrder := []string{
		"NOTICE",
		"NOTICE.md",
		"NOTICES",
		"LICENSE",
		"LICENSE-2.0.txt",
		"LICENSE-MIT",
		"LICENSE.Apache-2.0",
		"LICENSE.txt",
		"UNLICENSE",
		"COPYING",
		"COPYING.LESSER",
		"COPYING.LIB",
		"PATENTS",
	}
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

func TestNoticePriority(t *testing.T) {
	tests := []struct {
		name string
		prio int
		ok   bool
	}{
		// Accepted: NOTICE / NOTICES
		{name: "NOTICE", prio: 0, ok: true},
		{name: "NOTICE.txt", prio: 0, ok: true},
		{name: "NOTICE.md", prio: 0, ok: true},
		{name: "NOTICES", prio: 0, ok: true},
		{name: "NOTICES.txt", prio: 0, ok: true},
		{name: "NOTICES.md", prio: 0, ok: true},

		// Accepted: LICENSE / LICENCE / UNLICENSE
		{name: "LICENSE", prio: 1, ok: true},
		{name: "license", prio: 1, ok: true},
		{name: "LICENCE", prio: 1, ok: true},
		{name: "LICENSE.txt", prio: 1, ok: true},
		{name: "LICENSE.md", prio: 1, ok: true},
		{name: "LICENSE.MIT", prio: 1, ok: true},
		{name: "LICENSE.APACHE2", prio: 1, ok: true},
		{name: "LICENSE.2", prio: 1, ok: true},
		{name: "LICENSE.v2", prio: 1, ok: true},
		{name: "LICENSE.2.0", prio: 1, ok: true},
		{name: "LICENSE.v2.0.md", prio: 1, ok: true},
		{name: "LICENSE-MIT", prio: 1, ok: true},
		{name: "LICENSE-MIT.txt", prio: 1, ok: true},
		{name: "LICENSE_APACHE", prio: 1, ok: true},
		{name: "LICENSE-2.0", prio: 1, ok: true},
		{name: "LICENSE-2.0.txt", prio: 1, ok: true},
		{name: "LICENSE-APACHE-2.0", prio: 1, ok: true},
		{name: "LICENSE-APACHE-2.0.txt", prio: 1, ok: true},
		{name: "LICENSE.Apache-2.0", prio: 1, ok: true},
		{name: "LICENSE.Apache-2.0.txt", prio: 1, ok: true},
		{name: "LICENSE.GPL-v3.0.md", prio: 1, ok: true},
		{name: "LICENSE.CC-BY-4.0", prio: 1, ok: true},
		{name: "UNLICENSE", prio: 1, ok: true},
		{name: "UNLICENSE.txt", prio: 1, ok: true},
		{name: "UNLICENSE.md", prio: 1, ok: true},

		// Accepted: COPYING / PATENTS
		{name: "COPYING", prio: 2, ok: true},
		{name: "COPYING.LESSER", prio: 2, ok: true},
		{name: "COPYING.LESSER.txt", prio: 2, ok: true},
		{name: "COPYING.LIB", prio: 2, ok: true},
		{name: "COPYING.LIB.md", prio: 2, ok: true},
		{name: "COPYING.v3", prio: 2, ok: true},
		{name: "COPYING.LGPL-2.1", prio: 2, ok: true},
		{name: "PATENTS", prio: 3, ok: true},
		{name: "PATENTS.txt", prio: 3, ok: true},

		// Rejected: code, unrelated stems, unknown multi-dot or dangling separators
		{name: "README.md", ok: false},
		{name: "LICENSES", ok: false},
		{name: "LICENSED", ok: false},
		{name: "UNLICENSED", ok: false},
		{name: "NOTICEABLE", ok: false},
		{name: "license.go", ok: false},
		{name: "license.gen.go", ok: false},
		{name: "license.2.0.go", ok: false},
		{name: "LICENSE-2.0.go", ok: false},
		{name: "LICENSE.Apache-2.0.go", ok: false},
		{name: "LICENSE.foo", ok: false},
		{name: "LICENSE.foo.txt", ok: false},
		{name: "LICENSE.txt.txt", ok: false},
		{name: "LICENSE-2.0.txt.txt", ok: false},
		{name: "LICENSE-", ok: false},
		{name: "LICENSE_", ok: false},
		{name: "LICENSE.", ok: false},
		{name: "LICENSE-.txt", ok: false},
		{name: "LICENSE_.txt", ok: false},
		{name: "LICENSE..txt", ok: false},
		{name: "LICENSE..2.0", ok: false},
		{name: "LICENSE.2..0", ok: false},
		{name: "LICENSE.2.0.", ok: false},
		{name: "LICENSE.-2.0", ok: false},
		{name: "LICENSE.-v2.0", ok: false},
		{name: "LICENSE.foo2.0", ok: false},
		{name: "notice_test.go", ok: false},
		{name: "copying.sh", ok: false},
		{name: "PATENTS.json", ok: false},
	}

	for _, tc := range tests {
		prio, ok := noticePriority(tc.name)
		if ok != tc.ok || (tc.ok && prio != tc.prio) {
			t.Errorf("noticePriority(%q) = (%d, %v), want (%d, %v)", tc.name, prio, ok, tc.prio, tc.ok)
		}
	}
}
