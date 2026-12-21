package config

import (
	"strings"
	"testing"
)

func TestRecipePaneWidgetValidationAndNormalization(t *testing.T) {
	r := RecipeConfig{
		Name: "ide",
		Tabs: []RecipeTabConfig{
			{
				Name: "dev",
				Panes: []RecipePaneConfig{
					{Widget: "  FILES "},
					{Command: "zsh", Split: "vertical", Target: 0, Ratio: 0.25},
					{Widget: "Changes", Split: "horizontal", Target: 1, Ratio: 0.6},
				},
			},
		},
	}
	norm := r.Normalize()
	if err := norm.Validate(); err != nil {
		t.Fatalf("expected valid widget recipe, got %v", err)
	}
	if norm.Tabs[0].Panes[0].Widget != "files" || norm.Tabs[0].Panes[2].Widget != "changes" {
		t.Fatalf("expected normalized widget names, got %+v", norm.Tabs[0].Panes)
	}

	badKind := RecipeConfig{
		Name: "bad",
		Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{{Widget: "calendar"}}}},
	}
	if err := badKind.Validate(); err == nil || !strings.Contains(err.Error(), "invalid widget") {
		t.Fatalf("expected invalid widget error, got %v", err)
	}

	conflicts := []RecipePaneConfig{
		{Widget: "files", Agent: "claude"},
		{Widget: "files", Command: "nvim"},
		{Widget: "files", Model: "opus"},
		{Widget: "files", Task: "do stuff"},
		{Widget: "files", Args: []string{"-a"}},
	}
	for _, p := range conflicts {
		rc := RecipeConfig{Name: "conflict", Tabs: []RecipeTabConfig{{Panes: []RecipePaneConfig{p}}}}
		if err := rc.Validate(); err == nil || !strings.Contains(err.Error(), "cannot combine widget") {
			t.Fatalf("expected mutual-exclusion error for %+v, got %v", p, err)
		}
	}
}
