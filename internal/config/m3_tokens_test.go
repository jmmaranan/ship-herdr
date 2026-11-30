package config

import (
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestM3TonalTokensAllBuiltinThemes(t *testing.T) {
	for _, name := range BuiltinThemes {
		pal := PaletteByName(name)
		if name == "terminal" {
			if pal.PrimaryContainer == tcell.ColorDefault || pal.InverseSurface == tcell.ColorDefault {
				t.Errorf("terminal theme missing fallback M3 container roles: %+v", pal)
			}
			continue
		}
		roles := map[string]tcell.Color{
			"SurfaceLowest":        pal.SurfaceLowest,
			"SurfaceLow":           pal.SurfaceLow,
			"Surface":              pal.Surface,
			"SurfaceHigh":          pal.SurfaceHigh,
			"SurfaceHighest":       pal.SurfaceHighest,
			"PrimaryContainer":     pal.PrimaryContainer,
			"OnPrimaryContainer":   pal.OnPrimaryContainer,
			"SecondaryContainer":   pal.SecondaryContainer,
			"OnSecondaryContainer": pal.OnSecondaryContainer,
			"TertiaryContainer":    pal.TertiaryContainer,
			"OnTertiaryContainer":  pal.OnTertiaryContainer,
			"ErrorContainer":       pal.ErrorContainer,
			"OnErrorContainer":     pal.OnErrorContainer,
			"OutlineVariant":       pal.OutlineVariant,
			"InverseSurface":       pal.InverseSurface,
			"InverseOnSurface":     pal.InverseOnSurface,
			"InversePrimary":       pal.InversePrimary,
		}
		for role, col := range roles {
			if col == tcell.ColorDefault {
				t.Errorf("theme %q: M3 role %s is unset (ColorDefault)", name, role)
			}
		}

		// Verify monotonic tonal progression across the 5 surface container levels.
		l0 := colorLuminance(pal.SurfaceLowest)
		l1 := colorLuminance(pal.SurfaceLow)
		l2 := colorLuminance(pal.Surface)
		l3 := colorLuminance(pal.SurfaceHigh)
		l4 := colorLuminance(pal.SurfaceHighest)
		if pal.IsLight {
			if !(l0 >= l1 && l1 >= l2 && l2 >= l3 && l3 >= l4) {
				t.Errorf("light theme %q: expected descending surface luminance Lowest->Highest, got %.1f %.1f %.1f %.1f %.1f",
					name, l0, l1, l2, l3, l4)
			}
		} else {
			if !(l0 <= l1 && l1 < l2 && l2 < l3 && l3 < l4) {
				t.Errorf("dark theme %q: expected ascending surface luminance Lowest->Highest, got %.1f %.1f %.1f %.1f %.1f",
					name, l0, l1, l2, l3, l4)
			}
		}
	}
}
