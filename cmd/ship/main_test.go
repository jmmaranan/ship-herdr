package main

import "testing"

func TestVersionStringFormatting(t *testing.T) {
	origV, origC, origD := version, commit, buildDate
	t.Cleanup(func() {
		version, commit, buildDate = origV, origC, origD
	})

	cases := []struct {
		v, c, d string
		want    string
	}{
		{"0.1.0", "dev", "", "ship-herdr 0.1.0"},
		{"0.2.0", "abc1234", "2026-11-27", "ship-herdr 0.2.0 (abc1234, 2026-11-27)"},
		{"0.2.0", "abc1234", "", "ship-herdr 0.2.0 (abc1234)"},
		{"0.2.0", "dev", "2026-11-27", "ship-herdr 0.2.0 (2026-11-27)"},
	}
	for _, tc := range cases {
		version, commit, buildDate = tc.v, tc.c, tc.d
		if got := versionString(); got != tc.want {
			t.Errorf("versionString(%q, %q, %q) = %q, want %q", tc.v, tc.c, tc.d, got, tc.want)
		}
	}
}
