package config

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ValidWidgetKinds returns the canonical built-in widget kinds allowed in PaneWidget leaves,
// recipes, and `ship tab --widget` / `ship split --widget`.
func ValidWidgetKinds() []string {
	return []string{"spaces", "herd", "files", "changes", "board"}
}

// NormalizeWidgetKind validates and normalizes a widget kind string.
func NormalizeWidgetKind(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "spaces":
		return "spaces", true
	case "herd":
		return "herd", true
	case "files":
		return "files", true
	case "changes":
		return "changes", true
	case "board":
		return "board", true
	default:
		return "", false
	}
}

// RecipePaneConfig describes one pane inside a workspace layout recipe tab.
// Pane 0 creates the tab; subsequent panes split Target (0-based index of an
// earlier pane in the same tab, defaulting to 0) along Split ("vertical"|"horizontal").
// Widget ("spaces"|"herd"|"files"|"changes"|"board") creates a native PaneWidget leaf
// and is mutually exclusive with Command/Agent/Model/Args/Task.
type RecipePaneConfig struct {
	Name    string   `toml:"name,omitempty" json:"name,omitempty"`
	Widget  string   `toml:"widget,omitempty" json:"widget,omitempty"`
	Command string   `toml:"command,omitempty" json:"command,omitempty"`
	Agent   string   `toml:"agent,omitempty" json:"agent,omitempty"`
	Model   string   `toml:"model,omitempty" json:"model,omitempty"`
	Args    []string `toml:"args,omitempty" json:"args,omitempty"`
	Task    string   `toml:"task,omitempty" json:"task,omitempty"`
	Cwd     string   `toml:"cwd,omitempty" json:"cwd,omitempty"`
	Split   string   `toml:"split,omitempty" json:"split,omitempty"`
	Ratio   float64  `toml:"ratio,omitempty" json:"ratio,omitempty"`
	Target  int      `toml:"target,omitempty" json:"target,omitempty"`
}

// RecipeTabConfig describes one tab and its ordered pane layout inside a RecipeConfig.
type RecipeTabConfig struct {
	Name  string             `toml:"name,omitempty" json:"name,omitempty"`
	Panes []RecipePaneConfig `toml:"panes,omitempty" json:"panes,omitempty"`
}

// RecipeConfig defines a reusable workspace layout template stored as [[recipe]] in config.toml.
type RecipeConfig struct {
	Name        string            `toml:"name" json:"name"`
	Description string            `toml:"description,omitempty" json:"description,omitempty"`
	Cwd         string            `toml:"cwd,omitempty" json:"cwd,omitempty"`
	Machine     string            `toml:"machine,omitempty" json:"machine,omitempty"`
	Tabs        []RecipeTabConfig `toml:"tabs,omitempty" json:"tabs,omitempty"`
}

// Normalize returns a cleaned copy of r with trimmed strings, normalized split directions,
// clamped ratios, and valid target indices.
func (r RecipeConfig) Normalize() RecipeConfig {
	out := RecipeConfig{
		Name:        strings.TrimSpace(r.Name),
		Description: strings.TrimSpace(r.Description),
		Cwd:         strings.TrimSpace(r.Cwd),
		Machine:     strings.TrimSpace(r.Machine),
	}
	if len(r.Tabs) == 0 {
		return out
	}
	out.Tabs = make([]RecipeTabConfig, len(r.Tabs))
	for ti, tab := range r.Tabs {
		nt := RecipeTabConfig{
			Name: strings.TrimSpace(tab.Name),
		}
		if len(tab.Panes) > 0 {
			nt.Panes = make([]RecipePaneConfig, len(tab.Panes))
			for pi, pane := range tab.Panes {
				np := RecipePaneConfig{
					Name:    strings.TrimSpace(pane.Name),
					Widget:  strings.ToLower(strings.TrimSpace(pane.Widget)),
					Command: strings.TrimSpace(pane.Command),
					Agent:   strings.TrimSpace(pane.Agent),
					Model:   strings.TrimSpace(pane.Model),
					Task:    strings.TrimSpace(pane.Task),
					Cwd:     strings.TrimSpace(pane.Cwd),
				}
				if len(pane.Args) > 0 {
					for _, a := range pane.Args {
						if t := strings.TrimSpace(a); t != "" {
							np.Args = append(np.Args, t)
						}
					}
				}
				if pi > 0 {
					np.Split = normalizeRecipeSplit(pane.Split)
					if np.Split == "" {
						np.Split = "vertical"
					}
					if !math.IsNaN(pane.Ratio) && !math.IsInf(pane.Ratio, 0) && pane.Ratio > 0 {
						ratio := pane.Ratio
						if ratio < 0.10 {
							ratio = 0.10
						}
						if ratio > 0.90 {
							ratio = 0.90
						}
						np.Ratio = math.Round(ratio*100) / 100
					}
					target := pane.Target
					if target < 0 || target >= pi {
						target = pi - 1
					}
					np.Target = target
				}
				nt.Panes[pi] = np
			}
		}
		out.Tabs[ti] = nt
	}
	return out
}

func normalizeRecipeSplit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "v", "vert", "vertical", "right":
		return "vertical"
	case "h", "horiz", "horizontal", "down":
		return "horizontal"
	case "s", "stack", "tab":
		return "stack"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// Validate verifies that r has a non-empty name, at least one tab with at least one pane,
// valid split directions, finite in-range ratios, and valid target pane indices.
func (r RecipeConfig) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("recipe name must not be empty")
	}
	if len(r.Tabs) == 0 {
		return fmt.Errorf("recipe %q must define at least one tab", r.Name)
	}
	for ti, tab := range r.Tabs {
		if len(tab.Panes) == 0 {
			return fmt.Errorf("recipe %q tab %d must define at least one pane", r.Name, ti+1)
		}
		for pi, pane := range tab.Panes {
			if w := strings.TrimSpace(pane.Widget); w != "" {
				if _, ok := NormalizeWidgetKind(w); !ok {
					return fmt.Errorf("recipe %q tab %d pane %d has invalid widget %q (want %s)", r.Name, ti+1, pi+1, pane.Widget, strings.Join(ValidWidgetKinds(), "|"))
				}
				if strings.TrimSpace(pane.Agent) != "" || strings.TrimSpace(pane.Command) != "" || strings.TrimSpace(pane.Model) != "" || strings.TrimSpace(pane.Task) != "" || len(pane.Args) > 0 {
					return fmt.Errorf("recipe %q tab %d pane %d cannot combine widget %q with agent, command, model, args, or task", r.Name, ti+1, pi+1, pane.Widget)
				}
			}
			if pi == 0 {
				continue
			}
			sp := normalizeRecipeSplit(pane.Split)
			if sp != "" && sp != "vertical" && sp != "horizontal" && sp != "stack" {
				return fmt.Errorf("recipe %q tab %d pane %d has invalid split %q (want vertical, horizontal, or stack)", r.Name, ti+1, pi+1, pane.Split)
			}
			if math.IsNaN(pane.Ratio) || math.IsInf(pane.Ratio, 0) {
				return fmt.Errorf("recipe %q tab %d pane %d has invalid ratio", r.Name, ti+1, pi+1)
			}
			if pane.Ratio != 0 && (pane.Ratio < 0.10 || pane.Ratio > 0.90) {
				return fmt.Errorf("recipe %q tab %d pane %d ratio %.2f out of range [0.10, 0.90]", r.Name, ti+1, pi+1, pane.Ratio)
			}
			if pane.Target < 0 || pane.Target >= pi {
				return fmt.Errorf("recipe %q tab %d pane %d target %d out of range [0, %d]", r.Name, ti+1, pi+1, pane.Target, pi-1)
			}
		}
	}
	return nil
}

// FindRecipe locates a configured recipe by case-insensitive name.
func (c Config) FindRecipe(name string) (RecipeConfig, bool) {
	q := strings.TrimSpace(name)
	if q == "" {
		return RecipeConfig{}, false
	}
	for _, r := range c.Recipes {
		if strings.EqualFold(strings.TrimSpace(r.Name), q) {
			return r.Normalize(), true
		}
	}
	return RecipeConfig{}, false
}

// UpsertRecipe validates, normalizes, and inserts or replaces a recipe by case-insensitive name.
func (c *Config) UpsertRecipe(r RecipeConfig) error {
	norm := r.Normalize()
	if err := norm.Validate(); err != nil {
		return err
	}
	for i := range c.Recipes {
		if strings.EqualFold(strings.TrimSpace(c.Recipes[i].Name), norm.Name) {
			c.Recipes[i] = norm
			return nil
		}
	}
	c.Recipes = append(c.Recipes, norm)
	return nil
}
