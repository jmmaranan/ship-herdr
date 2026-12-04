package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRecipeNormalizeValidateAndLookup(t *testing.T) {
	raw := RecipeConfig{
		Name:        "  Fullstack  ",
		Description: "  Agent + tests + logs  ",
		Cwd:         " /srv/app ",
		Machine:     " dev-box ",
		Tabs: []RecipeTabConfig{
			{
				Name: " Code ",
				Panes: []RecipePaneConfig{
					{Name: " Agent ", Agent: " claude ", Command: " fix tests "},
					{Name: " Tests ", Command: " go test ./... ", Split: "right", Ratio: 0.95, Target: 99},
					{Name: " Logs ", Command: " tail -f app.log ", Split: "H", Ratio: 0.02, Target: 1},
					{Name: " Shell ", Split: "", Ratio: 0.3333, Target: -5},
				},
			},
		},
	}

	norm := raw.Normalize()
	if err := norm.Validate(); err != nil {
		t.Fatalf("normalized recipe should validate: %v", err)
	}
	if norm.Name != "Fullstack" || norm.Description != "Agent + tests + logs" || norm.Cwd != "/srv/app" || norm.Machine != "dev-box" {
		t.Fatalf("trimmed metadata mismatch: %+v", norm)
	}
	p := norm.Tabs[0].Panes
	if p[1].Split != "vertical" || p[1].Ratio != 0.90 || p[1].Target != 0 {
		t.Fatalf("pane[1] normalize mismatch: %+v", p[1])
	}
	if p[2].Split != "horizontal" || p[2].Ratio != 0.10 || p[2].Target != 1 {
		t.Fatalf("pane[2] normalize mismatch: %+v", p[2])
	}
	if p[3].Split != "vertical" || p[3].Ratio != 0.33 || p[3].Target != 2 {
		t.Fatalf("pane[3] normalize mismatch: %+v", p[3])
	}

	// Validation error cases.
	invalidCases := []struct {
		desc string
		r    RecipeConfig
	}{
		{"empty name", RecipeConfig{Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}}}}}},
		{"empty tabs", RecipeConfig{Name: "x"}},
		{"empty panes", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Name: "t1"}}}},
		{"invalid split", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "diagonal"}}}}}},
		{"ratio too low", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "vertical", Ratio: 0.05}}}}}},
		{"ratio too high", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "vertical", Ratio: 0.95}}}}}},
		{"ratio NaN", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "vertical", Ratio: math.NaN()}}}}}},
		{"negative target", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "vertical", Target: -1}}}}}},
		{"target out of range", RecipeConfig{Name: "x", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{}, {Split: "vertical", Target: 1}}}}}},
	}
	for _, tc := range invalidCases {
		if err := tc.r.Validate(); err == nil {
			t.Errorf("expected Validate error for %s, got nil", tc.desc)
		}
	}

	// UpsertRecipe and case-insensitive FindRecipe.
	cfg := Default()
	if err := cfg.UpsertRecipe(norm); err != nil {
		t.Fatalf("UpsertRecipe insert: %v", err)
	}
	found, ok := cfg.FindRecipe("FULLSTACK")
	if !ok || found.Name != "Fullstack" || len(found.Tabs[0].Panes) != 4 {
		t.Fatalf("FindRecipe mismatch: ok=%v found=%+v", ok, found)
	}
	updated := norm
	updated.Name = "fullstack"
	updated.Description = "Updated desc"
	if err := cfg.UpsertRecipe(updated); err != nil {
		t.Fatalf("UpsertRecipe update: %v", err)
	}
	if len(cfg.Recipes) != 1 || cfg.Recipes[0].Description != "Updated desc" || cfg.Recipes[0].Name != "fullstack" {
		t.Fatalf("UpsertRecipe should replace case-insensitively, got %+v", cfg.Recipes)
	}
	if _, ok := cfg.FindRecipe("nonexistent"); ok {
		t.Fatalf("FindRecipe should return false for unknown recipe")
	}
}

func TestRecipeSaveLoadRoundTripAndMalformedDiagnostics(t *testing.T) {
	cfg := Default()
	rec := RecipeConfig{
		Name:        "backend-dev",
		Description: "Claude + test watcher + shell",
		Cwd:         "/srv/backend",
		Machine:     "prod-box",
		Tabs: []RecipeTabConfig{
			{
				Name: "Work",
				Panes: []RecipePaneConfig{
					{Name: "Lead", Agent: "claude", Model: "opus", Args: []string{"--verbose"}, Task: "Review {{task}}"},
					{Name: "Tests", Command: "go test ./...", Split: "vertical", Ratio: 0.65, Target: 0},
					{Name: "Logs", Cwd: "logs", Command: "tail -f dev.log", Split: "horizontal", Ratio: 0.40, Target: 1},
				},
			},
			{
				Name: "Shell",
				Panes: []RecipePaneConfig{
					{Name: "Ops"},
				},
			},
		},
	}
	if err := cfg.UpsertRecipe(rec); err != nil {
		t.Fatalf("UpsertRecipe: %v", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile saved config.toml: %v", err)
	}
	for _, line := range strings.Split(string(rawBytes), "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			t.Fatalf("expected unindented config.toml, found indented line: %q", line)
		}
	}

	loaded, _, diags := Load(cfgPath)
	if len(diags) != 0 {
		t.Fatalf("unexpected load diagnostics: %v", diags)
	}
	if len(loaded.Recipes) != 1 {
		t.Fatalf("expected 1 loaded recipe, got %d", len(loaded.Recipes))
	}
	p0 := loaded.Recipes[0].Tabs[0].Panes[0]
	if p0.Model != "opus" || len(p0.Args) != 1 || p0.Args[0] != "--verbose" || p0.Task != "Review {{task}}" {
		t.Fatalf("recipe pane model/args/task round-trip mismatch: %+v", p0)
	}

	// Verify [agent_models] normalization & ConfiguredModelsForAgent lookup.
	cfg.AgentModels = map[string][]string{
		"antigravity": {" gemini-3.1-pro ", "claude-opus-4-6", "gemini-3.1-pro"},
	}
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save with agent_models: %v", err)
	}
	loaded2, _, diags2 := Load(cfgPath)
	if len(diags2) != 0 {
		t.Fatalf("unexpected load2 diagnostics: %v", diags2)
	}
	models := loaded2.ConfiguredModelsForAgent("antigravity", "agy")
	if len(models) != 2 || models[0] != "gemini-3.1-pro" || models[1] != "claude-opus-4-6" {
		t.Fatalf("ConfiguredModelsForAgent mismatch: %v", models)
	}
	if !reflect.DeepEqual(loaded.Recipes[0], rec.Normalize()) {
		t.Fatalf("recipe TOML round-trip mismatch:\ngot:  %+v\nwant: %+v", loaded.Recipes[0], rec.Normalize())
	}

	// Malformed [[recipe]] yields non-fatal diagnostic while valid recipes still load.
	badTOML := `
theme = "catppuccin"

[[recipe]]
name = "broken"

[[recipe]]
name = "valid-one"
description = "Still loads"

  [[recipe.tabs]]
  name = "Main"
  [[recipe.tabs.panes]]
  name = "Shell"
`
	badPath := filepath.Join(t.TempDir(), "bad.toml")
	if err := os.WriteFile(badPath, []byte(badTOML), 0o600); err != nil {
		t.Fatalf("write bad.toml: %v", err)
	}
	loadedBad, _, badDiags := Load(badPath)
	if len(badDiags) == 0 || !strings.Contains(strings.Join(badDiags, "\n"), "broken") {
		t.Fatalf("expected non-fatal diagnostic mentioning broken recipe, got %v", badDiags)
	}
	if _, ok := loadedBad.FindRecipe("valid-one"); !ok {
		t.Fatalf("expected valid recipe to survive malformed sibling, got %+v", loadedBad.Recipes)
	}
}
