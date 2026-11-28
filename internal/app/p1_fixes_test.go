package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func newOfflineApp(t *testing.T, initialCwd string) *App {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatalf("init sim screen: %v", err)
	}
	scr.SetSize(120, 36)
	t.Cleanup(scr.Fini)
	return New(scr, nil, Options{
		InitialCwd: initialCwd,
		ConfigPath: filepath.Join(t.TempDir(), "missing.toml"),
	})
}

func TestPostFIFOOrderingAndShutdownDrop(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())

	const total = 600
	var got []int
	for i := 0; i < total; i++ {
		idx := i
		a.post(func() {
			got = append(got, idx)
		})
	}
	for {
		fn, ok := a.popAction()
		if !ok {
			break
		}
		fn()
	}
	if len(got) != total {
		t.Fatalf("executed %d actions, want %d", len(got), total)
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("out-of-order action at index %d: got %d", i, v)
		}
	}

	// After shutdown, post must safely drop callbacks without panicking or queuing.
	a.shutdown()
	ran := false
	a.post(func() { ran = true })
	if fn, ok := a.popAction(); ok || fn != nil || ran {
		t.Fatalf("expected post after shutdown to drop callbacks cleanly")
	}
}

func TestPaneRuntimeEnqueueStreamOpStrictFIFO(t *testing.T) {
	rt := &paneRuntime{}
	const total = 50
	var mu sync.Mutex
	var order []int
	done := make(chan struct{})
	for i := 0; i < total; i++ {
		idx := i
		rt.enqueueStreamOp(func() {
			mu.Lock()
			order = append(order, idx)
			if len(order) == total {
				close(done)
			}
			mu.Unlock()
		})
	}
	<-done
	for i, v := range order {
		if v != i {
			t.Fatalf("stream op out of order at %d: got %d", i, v)
		}
	}
}

func TestValidateOpenURLRejectsUnsafeSchemesAndLeadingDash(t *testing.T) {
	good := []string{
		"https://github.com/jmmaranan/ship-herdr/releases/tag/v0.1.5",
		"http://localhost:8080/docs",
		"mailto:dev@example.com",
	}
	for _, u := range good {
		if _, err := validateOpenURL(u); err != nil {
			t.Errorf("validateOpenURL(%q) unexpected error: %v", u, err)
		}
	}
	bad := []string{
		"",
		"   ",
		"-evil",
		"--option=https://example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"https://",
		"mailto:",
	}
	for _, u := range bad {
		if _, err := validateOpenURL(u); err == nil {
			t.Errorf("validateOpenURL(%q) = nil, want error", u)
		}
	}
}

func TestSplitEditorCommandAndSafeFileArg(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{"vi"}},
		{"   \t  ", []string{"vi"}},
		{"nvim -u NONE", []string{"nvim", "-u", "NONE"}},
		{`"/Applications/Visual Studio Code.app/Contents/MacOS/Electron" --wait`, []string{"/Applications/Visual Studio Code.app/Contents/MacOS/Electron", "--wait"}},
		{`'/opt/my editor/bin' -f "arg with space"`, []string{"/opt/my editor/bin", "-f", "arg with space"}},
		{`my\ editor --flag`, []string{"my editor", "--flag"}},
	}
	for _, tc := range cases {
		got := splitEditorCommand(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("splitEditorCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
	if got := safeEditorFileArg("-weird.txt"); got != "./-weird.txt" {
		t.Fatalf("safeEditorFileArg(-weird.txt) = %q, want ./-weird.txt", got)
	}
	if got := safeEditorFileArg("src/main.go"); got != "src/main.go" {
		t.Fatalf("safeEditorFileArg(src/main.go) = %q, want src/main.go", got)
	}
}

func TestHandleCoreEventMalformedJSONDoesNotCorruptTerminal(t *testing.T) {
	a := newOfflineApp(t, t.TempDir())
	fg := &hc.Foreground{Name: "claude", Cwd: "/repo"}
	a.state.Terminals["t1"] = &hc.Terminal{
		Address:    "t1",
		State:      "running",
		Title:      "keep-title",
		Turn:       7,
		Keep:       true,
		Cols:       120,
		Rows:       40,
		Labels:     map[string]string{"herdr.pinned": "1"},
		Foreground: fg,
	}

	ctx := context.Background()
	bad := json.RawMessage(`{not-valid-json`)
	for _, typ := range []string{"lost", "keep", "finished", "turn", "title", "labels", "size", "foreground"} {
		a.applyCoreEvent(ctx, hc.EventNotification{
			Method:   "event",
			Type:     typ,
			Terminal: "t1",
			Data:     bad,
		})
	}

	got := a.state.Terminals["t1"]
	if got.State != "running" || got.Title != "keep-title" || got.Turn != 7 || !got.Keep || got.Cols != 120 || got.Rows != 40 || got.Labels["herdr.pinned"] != "1" || got.Foreground == nil {
		t.Fatalf("malformed JSON corrupted terminal state: %+v", got)
	}
}

func TestOpenDrawerFileAtLineCrossDirNotClobbered(t *testing.T) {
	wsDir := t.TempDir()
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "note.txt"), []byte("line1\nline2\nline3\n"), 0o600); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}

	a := newOfflineApp(t, wsDir)
	a.state.AddWorkspace("ws", wsDir, "", "t1")
	a.state.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "running", Cwd: wsDir}

	ctx := context.Background()
	a.openDrawerFileAtLine(ctx, otherDir, "note.txt", "", 2)

	if a.state.Drawer.RootDir != otherDir {
		t.Fatalf("Drawer.RootDir was clobbered: got %q, want %q", a.state.Drawer.RootDir, otherDir)
	}
	if !a.state.Drawer.ShowDetail {
		t.Fatalf("expected Drawer.ShowDetail to remain true after openDrawerFileAtLine")
	}
	if a.state.Drawer.LastTargetRoot != wsDir {
		t.Fatalf("LastTargetRoot = %q, want %q", a.state.Drawer.LastTargetRoot, wsDir)
	}
}
