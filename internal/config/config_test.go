package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingPathIsDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if cfg != Default() {
		t.Fatalf("empty path should yield defaults, got %+v", cfg)
	}

	cfg, err = Load(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err != nil {
		t.Fatalf("a missing file must not be an error: %v", err)
	}
	if cfg != Default() {
		t.Fatalf("missing file should yield defaults, got %+v", cfg)
	}
}

func TestLoadOverlaysOntoDefaults(t *testing.T) {
	// Only one field set; the rest must keep their defaults.
	path := writeTemp(t, `{"minWeeklyDownloads": 500}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if cfg.MinWeeklyDownloads != 500 {
		t.Fatalf("minWeeklyDownloads = %d, want 500", cfg.MinWeeklyDownloads)
	}
	if cfg.FreshnessAgeDays != DefaultFreshnessAgeDays || cfg.Policy != DefaultPolicy || cfg.PkgxrayBin != DefaultPkgxrayBin {
		t.Fatalf("omitted fields lost their defaults: %+v", cfg)
	}
}

func TestLoadFullConfig(t *testing.T) {
	path := writeTemp(t, `{"freshnessAgeDays":14,"minWeeklyDownloads":50,"policy":"strict","pkgxrayBin":"/opt/pkgxray"}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	// typosquatCheck is omitted → keeps its default (true).
	want := Config{FreshnessAgeDays: 14, MinWeeklyDownloads: 50, Policy: Strict, PkgxrayBin: "/opt/pkgxray", TyposquatCheck: true}
	if cfg != want {
		t.Fatalf("cfg = %+v, want %+v", cfg, want)
	}
}

func TestTyposquatCheckDefaultsOnAndCanDisable(t *testing.T) {
	if !Default().TyposquatCheck {
		t.Fatal("typosquatCheck should default on")
	}
	// Omitted → default true.
	if cfg, _ := Load(writeTemp(t, `{}`)); !cfg.TyposquatCheck {
		t.Fatal("omitted typosquatCheck should stay true")
	}
	// Explicit false → disabled.
	if cfg, _ := Load(writeTemp(t, `{"typosquatCheck": false}`)); cfg.TyposquatCheck {
		t.Fatal("typosquatCheck:false should disable it")
	}
}

func TestUnknownPolicyDefaultsToBalanced(t *testing.T) {
	path := writeTemp(t, `{"policy":"YOLO"}`)
	cfg, _ := Load(path)
	if cfg.Policy != Balanced {
		t.Fatalf("unknown policy should normalize to balanced, got %q", cfg.Policy)
	}
}

func TestMalformedConfigIsError(t *testing.T) {
	path := writeTemp(t, `{not json`)
	if _, err := Load(path); err == nil {
		t.Fatal("malformed config should be an error")
	}
	// Unknown keys are rejected so a typo'd threshold is caught.
	path = writeTemp(t, `{"minWeeklyDownload": 10}`)
	if _, err := Load(path); err == nil {
		t.Fatal("unknown key should be rejected")
	}
}

func TestZeroAndNegativeThresholds(t *testing.T) {
	// 0 is preserved (disables that half of freshness).
	cfg, _ := Load(writeTemp(t, `{"freshnessAgeDays":0}`))
	if cfg.FreshnessAgeDays != 0 {
		t.Fatalf("explicit 0 should be preserved, got %d", cfg.FreshnessAgeDays)
	}
	// Negative is repaired to the default.
	cfg, _ = Load(writeTemp(t, `{"minWeeklyDownloads":-5}`))
	if cfg.MinWeeklyDownloads != DefaultMinWeeklyDownloads {
		t.Fatalf("negative threshold should repair to default, got %d", cfg.MinWeeklyDownloads)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
