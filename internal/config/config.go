// Package config loads slopgate's JSON configuration: the freshness/download
// thresholds owned by slopgate, and the policy that maps a REVIEW verdict to
// a hook action. Zero config (no file) means the strictest useful defaults.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// Policy decides how a REVIEW verdict maps to a hook action. A BLOCK verdict
// always denies, and a non-existent package always denies, regardless of
// policy — policy only ever loosens the REVIEW tier.
type Policy string

const (
	// Strict denies REVIEW as well as BLOCK (fail-closed on any doubt).
	Strict Policy = "strict"
	// Balanced asks the user to confirm on REVIEW and denies BLOCK. Default.
	Balanced Policy = "balanced"
	// Permissive allows REVIEW through with a warning and denies only BLOCK.
	Permissive Policy = "permissive"
)

// Built-in defaults, applied for any field omitted from the config file (or
// when no file is present at all).
const (
	DefaultFreshnessAgeDays   = 30
	DefaultMinWeeklyDownloads = 100
	DefaultPolicy             = Balanced
	DefaultPkgxrayBin         = "pkgxray"
	DefaultTyposquatCheck     = true
)

// Config is the parsed slopgate configuration.
type Config struct {
	// FreshnessAgeDays: a package whose earliest publish (npm time.created) is
	// younger than this many days is freshness-eligible. Set to 0 to disable
	// the age half of the freshness check.
	FreshnessAgeDays int `json:"freshnessAgeDays"`

	// MinWeeklyDownloads: a package below this last-week download count is
	// freshness-eligible. Freshness triggers only when BOTH the age and the
	// download conditions hold, so setting either threshold to 0 disables the
	// freshness signal. Set to 0 to disable the download half.
	MinWeeklyDownloads int `json:"minWeeklyDownloads"`

	// Policy maps a REVIEW verdict to an action (see Policy).
	Policy Policy `json:"policy"`

	// PkgxrayBin is the pkgxray executable name or path (default "pkgxray").
	PkgxrayBin string `json:"pkgxrayBin"`

	// SkipPkgxray, when true, makes slopgate run ONLY its own existence +
	// freshness checks and skip the `pkgxray guard` subprocess entirely (and the
	// pkgxray preflight with it). Use this when a separate pkgxray gate — e.g.
	// the pkgxray-guard hook — already runs, so npm installs aren't guarded
	// twice. Default false (slopgate runs the full gate, including pkgxray).
	SkipPkgxray bool `json:"skipPkgxray"`

	// TyposquatCheck enables the name-similarity check: an existing package whose
	// name is a near-miss of a popular one (lodahs → lodash) is REVIEW-eligible.
	// Name-only, no extra network cost. Default true. Set false to disable if the
	// review prompts are noisy for your workflow.
	TyposquatCheck bool `json:"typosquatCheck"`
}

// Default returns a Config populated entirely from the built-in defaults.
func Default() Config {
	return Config{
		FreshnessAgeDays:   DefaultFreshnessAgeDays,
		MinWeeklyDownloads: DefaultMinWeeklyDownloads,
		Policy:             DefaultPolicy,
		PkgxrayBin:         DefaultPkgxrayBin,
		TyposquatCheck:     DefaultTyposquatCheck,
	}
}

// Load reads a config file, overlaying it onto the defaults so any omitted
// field keeps its default. A missing path is NOT an error — it yields the full
// defaults. A present-but-malformed file IS an error (returned alongside the
// safe defaults), so a typo never silently and quietly changes behavior.
func Load(path string) (Config, error) {
	if path == "" {
		return Default(), nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Default(), err
	}
	return parse(data)
}

// parse decodes config JSON over the defaults and normalizes the result.
// Unknown keys are rejected so a misspelled threshold is caught, not silently
// ignored (which would leave the operator on a default they thought they'd
// overridden).
func parse(data []byte) (Config, error) {
	cfg := Default()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Default(), err
	}
	return normalize(cfg), nil
}

// normalize coerces the policy to a known value (defaulting to Balanced),
// repairs negative thresholds, and fills an empty binary name. A threshold of
// exactly 0 is preserved — it's the documented way to disable that half of the
// freshness check.
func normalize(c Config) Config {
	switch Policy(strings.ToLower(strings.TrimSpace(string(c.Policy)))) {
	case Strict:
		c.Policy = Strict
	case Permissive:
		c.Policy = Permissive
	default:
		c.Policy = Balanced
	}
	if c.FreshnessAgeDays < 0 {
		c.FreshnessAgeDays = DefaultFreshnessAgeDays
	}
	if c.MinWeeklyDownloads < 0 {
		c.MinWeeklyDownloads = DefaultMinWeeklyDownloads
	}
	if strings.TrimSpace(c.PkgxrayBin) == "" {
		c.PkgxrayBin = DefaultPkgxrayBin
	}
	return c
}
