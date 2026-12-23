package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestStackNavDefaultsUnbindAndConflictSafety(t *testing.T) {
	// 1. Default bindings match spec and have zero conflicts.
	def := DefaultKeyBindings()
	if !reflect.DeepEqual(def.StackNext, []string{"prefix+]", "prefix+}"}) {
		t.Fatalf("default StackNext = %v, want [prefix+] prefix+}]", def.StackNext)
	}
	if !reflect.DeepEqual(def.StackPrev, []string{"prefix+{"}) {
		t.Fatalf("default StackPrev = %v, want [prefix+{]", def.StackPrev)
	}
	km, diags := BuildKeymap(def)
	if len(diags) != 0 {
		t.Fatalf("BuildKeymap(default) diags = %v", diags)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ']', tcell.ModNone)); !ok || b.Action != ActionStackNext {
		t.Fatalf("expected prefix+] -> ActionStackNext, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '}', tcell.ModNone)); !ok || b.Action != ActionStackNext {
		t.Fatalf("expected prefix+} -> ActionStackNext, got %+v ok=%v", b, ok)
	}
	if b, ok := km.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '{', tcell.ModNone)); !ok || b.Action != ActionStackPrev {
		t.Fatalf("expected prefix+{ -> ActionStackPrev, got %+v ok=%v", b, ok)
	}

	dir := t.TempDir()

	// 2. Explicit unbind stays empty.
	unbindPath := filepath.Join(dir, "unbind.toml")
	if err := os.WriteFile(unbindPath, []byte("[keys]\nstack_next = []\nstack_prev = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unbindCfg, unbindKM, unbindDiags := Load(unbindPath)
	if len(unbindDiags) != 0 || len(unbindCfg.Keys.StackNext) != 0 || len(unbindCfg.Keys.StackPrev) != 0 {
		t.Fatalf("explicit unbind failed: next=%v prev=%v diags=%v", unbindCfg.Keys.StackNext, unbindCfg.Keys.StackPrev, unbindDiags)
	}
	if _, ok := unbindKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ']', tcell.ModNone)); ok {
		t.Fatalf("expected prefix+] unbound when stack_next = []")
	}

	// 3. Per-spec conflict dropping: user binds prefix+] on zoom -> stack_next keeps prefix+}.
	conflictZoomPath := filepath.Join(dir, "conflict_zoom.toml")
	if err := os.WriteFile(conflictZoomPath, []byte("[keys]\nzoom = [\"prefix+]\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	czCfg, czKM, czDiags := Load(conflictZoomPath)
	if len(czDiags) != 0 {
		t.Fatalf("conflict_zoom diags = %v", czDiags)
	}
	if !reflect.DeepEqual(czCfg.Keys.StackNext, []string{"prefix+}"}) {
		t.Fatalf("expected StackNext to drop conflicting prefix+] and keep prefix+}, got %v", czCfg.Keys.StackNext)
	}
	if b, ok := czKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, ']', tcell.ModNone)); !ok || b.Action != ActionZoom {
		t.Fatalf("expected user zoom=[prefix+]] to win, got %+v ok=%v", b, ok)
	}
	if b, ok := czKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '}', tcell.ModNone)); !ok || b.Action != ActionStackNext {
		t.Fatalf("expected surviving prefix+} -> ActionStackNext, got %+v ok=%v", b, ok)
	}

	// 4. Custom command claiming prefix+{ drops default stack_prev cleanly.
	cmdPath := filepath.Join(dir, "conflict_cmd.toml")
	if err := os.WriteFile(cmdPath, []byte("[[keys.command]]\nkey = [\"prefix+{\"]\ncommand = \"echo prev\"\ntype = \"shell\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdCfg, cmdKM, cmdDiags := Load(cmdPath)
	if len(cmdDiags) != 0 {
		t.Fatalf("conflict_cmd diags = %v", cmdDiags)
	}
	if len(cmdCfg.Keys.StackPrev) != 0 {
		t.Fatalf("expected default StackPrev dropped when [[keys.command]] claims prefix+{, got %v", cmdCfg.Keys.StackPrev)
	}
	if b, ok := cmdKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '{', tcell.ModNone)); !ok || b.Custom == nil || b.Custom.Command != "echo prev" {
		t.Fatalf("expected custom command to own prefix+{, got %+v ok=%v", b, ok)
	}

	// 5. TOML Save -> Load round-trip preserves "}" and "{" verbatim.
	rtPath := filepath.Join(dir, "roundtrip.toml")
	rtCfg := Default()
	if err := Save(rtPath, rtCfg); err != nil {
		t.Fatalf("Save roundtrip: %v", err)
	}
	reloaded, reloadedKM, reloadedDiags := Load(rtPath)
	if len(reloadedDiags) != 0 {
		t.Fatalf("roundtrip Load diags = %v", reloadedDiags)
	}
	if !reflect.DeepEqual(reloaded.Keys.StackNext, []string{"prefix+]", "prefix+}"}) {
		t.Fatalf("roundtrip StackNext = %v", reloaded.Keys.StackNext)
	}
	if !reflect.DeepEqual(reloaded.Keys.StackPrev, []string{"prefix+{"}) {
		t.Fatalf("roundtrip StackPrev = %v", reloaded.Keys.StackPrev)
	}
	if b, ok := reloadedKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '}', tcell.ModNone)); !ok || b.Action != ActionStackNext {
		t.Fatalf("roundtrip prefix+} mismatch: %+v ok=%v", b, ok)
	}
	if b, ok := reloadedKM.MatchPrefix(tcell.NewEventKey(tcell.KeyRune, '{', tcell.ModNone)); !ok || b.Action != ActionStackPrev {
		t.Fatalf("roundtrip prefix+{ mismatch: %+v ok=%v", b, ok)
	}
}
