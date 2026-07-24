package typosquat

import "testing"

func TestFlagsClassicTyposquats(t *testing.T) {
	// name, expected nearest popular package. All are low/unknown download.
	cases := []struct {
		name, nearest string
	}{
		{"lodahs", "lodash"},          // transposition
		{"reactt", "react"},           // doubled char
		{"expres", "express"},         // omission
		{"axioss", "axios"},           // insertion
		{"chakl", "chalk"},            // transposition
		{"typescriptt", "typescript"}, // long name, doubled char (distance 1)
	}
	for _, tc := range cases {
		r := Assess(tc.name, 0, false)
		if !r.Eligible {
			t.Errorf("Assess(%q) not flagged, want typosquat of %q", tc.name, tc.nearest)
			continue
		}
		if r.Nearest != tc.nearest {
			t.Errorf("Assess(%q) nearest = %q, want %q (dist %d)", tc.name, r.Nearest, tc.nearest, r.Distance)
		}
	}
}

func TestLegitNamesNotFlagged(t *testing.T) {
	// Popular packages themselves, and names not near any popular one.
	for _, n := range []string{"lodash", "react", "express", "typescript", "webpack"} {
		if Assess(n, 0, false).Eligible {
			t.Errorf("Assess(%q) flagged, but it IS a popular package", n)
		}
	}
	for _, n := range []string{"zzqxjunkwidget", "my-internal-thing-9f3", "acme-corp-billing"} {
		if r := Assess(n, 0, false); r.Eligible {
			t.Errorf("Assess(%q) flagged as typosquat of %q, want clean", n, r.Nearest)
		}
	}
}

func TestShortAndScopedSkipped(t *testing.T) {
	for _, n := range []string{"ab", "fs", "msx", "rx"} {
		if Assess(n, 0, false).Eligible {
			t.Errorf("Assess(%q) flagged, but short names are out of scope", n)
		}
	}
	// A scoped name is never flagged (you can't squat inside someone's scope).
	if Assess("@types/reactt", 0, false).Eligible {
		t.Error("scoped name should not be flagged")
	}
}

func TestEstablishedPackageNotFlagged(t *testing.T) {
	// One edit from "express" but with real traction => not a squat.
	if Assess("expres", 100000, true).Eligible {
		t.Error("an established (high-download) package must not be flagged as a typosquat")
	}
	// Same name, but low-traffic and known => flagged.
	if !Assess("expres", 5, true).Eligible {
		t.Error("a low-download near-miss of a popular package should be flagged")
	}
	// Unknown downloads (brand new) => flagged (can't rule it out).
	if !Assess("expres", 0, false).Eligible {
		t.Error("a brand-new near-miss should be flagged")
	}
}

func TestBoundedOSA(t *testing.T) {
	cases := []struct {
		a, b string
		max  int
		want int
	}{
		{"lodash", "lodahs", 2, 1},  // transposition
		{"react", "reactt", 2, 1},   // insertion
		{"express", "expres", 2, 1}, // deletion
		{"abc", "xyz", 2, 3},        // exceeds cap → max+1
		{"same", "same", 1, 0},
	}
	for _, tc := range cases {
		if got := boundedOSA(tc.a, tc.b, tc.max); got != tc.want {
			t.Errorf("boundedOSA(%q,%q,%d) = %d, want %d", tc.a, tc.b, tc.max, got, tc.want)
		}
	}
}

func TestCorpusLoaded(t *testing.T) {
	if len(popularList) < 1000 {
		t.Fatalf("corpus only %d names — embed missing?", len(popularList))
	}
	for _, n := range []string{"lodash", "react", "express", "axios", "chalk"} {
		if _, ok := popular[n]; !ok {
			t.Errorf("corpus missing prime typosquat target %q", n)
		}
	}
}
