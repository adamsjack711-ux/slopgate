// Package pkgxray wraps the external `pkgxray` CLI as a subprocess. phantompkg
// deliberately does NOT reimplement OSV checks, static heuristics, or
// prompt-injection detection — that logic lives in pkgxray and stays there.
// This package only shells out to `pkgxray guard <ref> --format json` and parses
// its stable schemaVersion-1 contract.
package pkgxray

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// Decision is pkgxray's install decision for one package.
type Decision string

const (
	Safe    Decision = "safe"    // pkgxray "safe"/"allow", exit 0
	Review  Decision = "review"  // exit 3 — a human should look
	Block   Decision = "block"   // exit 2 — high-severity supply-chain risk
	Unknown Decision = "unknown" // pkgxray could not run or produced no verdict
)

// Finding is one high/medium pkgxray finding, surfaced as evidence.
type Finding struct {
	Severity  string `json:"severity"`
	Category  string `json:"category"`
	File      string `json:"file,omitempty"`
	Rationale string `json:"rationale,omitempty"`
}

// Result is the parsed outcome of one `pkgxray guard` invocation.
type Result struct {
	Ref      string    `json:"ref"`
	Decision Decision  `json:"decision"`
	Summary  string    `json:"summary,omitempty"`
	Findings []Finding `json:"findings,omitempty"`
	ExitCode int       `json:"exitCode"`
	Err      string    `json:"error,omitempty"`
}

// Runner executes the pkgxray CLI. The default (execRunner) shells out; tests
// inject a fake so they need neither pkgxray installed nor a shell script.
type Runner interface {
	// Run executes bin with args. A non-zero process exit is a verdict, not an
	// execution error, so it is returned via exitCode with err == nil. err is
	// non-nil only when the process could not run at all (missing binary,
	// timeout, …).
	Run(ctx context.Context, bin string, args []string) (stdout []byte, exitCode int, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, bin string, args []string) ([]byte, int, error) {
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, ee.ExitCode(), nil
	}
	if err != nil {
		return out, 0, err
	}
	return out, 0, nil
}

// Guard runs the pkgxray CLI to triage a package reference.
type Guard struct {
	Bin     string        // pkgxray executable (default "pkgxray")
	Timeout time.Duration // per-package timeout (default 60s)
	Runner  Runner        // default: shell out via os/exec
}

// guardJSON is the subset of `pkgxray guard <ref> --format json` this wrapper
// consumes — the CLI contract it depends on, confirmed against pkgxray's
// docs/json-schema.md and a live run:
//
//   - top-level `decision`: "allow" | "review" | "block" (in practice also
//     "safe" — the guard emits "safe" for a clean package)
//   - findings under `report.findings[].{severity,category,file,rationale}`
//   - process exit code 0=safe/allow, 2=block, 3=review — the fallback when the
//     JSON can't be parsed
//
// Stable as of schemaVersion 1. New fields may appear and are ignored. If
// `decision` is absent the wrapper falls back to the exit code, so an older or
// erroring pkgxray degrades toward Unknown (which the gate treats as REVIEW),
// never a false Safe.
type guardJSON struct {
	SchemaVersion int    `json:"schemaVersion"`
	Decision      string `json:"decision"`
	Report        struct {
		Verdict  string `json:"verdict"`
		Summary  string `json:"summary"`
		Findings []struct {
			Severity  string `json:"severity"`
			Category  string `json:"category"`
			File      string `json:"file"`
			Rationale string `json:"rationale"`
		} `json:"findings"`
	} `json:"report"`
}

// Check runs `pkgxray guard <ref> --format json` and parses the verdict,
// falling back to the exit code so a truncated payload still fails in the right
// direction. An execution error yields Decision=Unknown with Err set, leaving
// the fail-open/closed choice to the policy layer above.
func (g Guard) Check(ctx context.Context, ref string) Result {
	bin := g.Bin
	if bin == "" {
		bin = "pkgxray"
	}
	timeout := g.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	runner := g.Runner
	if runner == nil {
		runner = execRunner{}
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout, exitCode, err := runner.Run(cctx, bin, []string{"guard", ref, "--format", "json"})
	res := Result{Ref: ref, ExitCode: exitCode}
	if err != nil {
		res.Decision = Unknown
		res.Err = err.Error()
		return res
	}

	var parsed guardJSON
	if jerr := json.Unmarshal(stdout, &parsed); jerr == nil {
		res.Decision = decisionFromString(parsed.Decision)
		res.Summary = strings.TrimSpace(parsed.Report.Summary)
		res.Findings = topFindings(parsed)
	}
	if res.Decision == "" || res.Decision == Unknown {
		res.Decision = decisionFromExit(exitCode)
	}
	if res.Decision == Unknown && res.Err == "" {
		res.Err = "pkgxray produced no parseable verdict"
	}
	return res
}

// Available reports whether the pkgxray binary is resolvable on PATH. Used for
// the startup preflight so a missing dependency fails loudly with install
// instructions instead of surfacing as a cryptic subprocess error mid-install.
func Available(bin string) bool {
	if bin == "" {
		bin = "pkgxray"
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

func decisionFromString(s string) Decision {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "block":
		return Block
	case "review":
		return Review
	case "allow", "safe":
		return Safe
	default:
		return Unknown
	}
}

func decisionFromExit(code int) Decision {
	switch code {
	case 0:
		return Safe
	case 2:
		return Block
	case 3:
		return Review
	default:
		return Unknown
	}
}

// topFindings keeps the high/medium findings (capped at 3) as evidence; info/
// low noise is dropped.
func topFindings(p guardJSON) []Finding {
	var out []Finding
	for _, f := range p.Report.Findings {
		sev := strings.ToLower(f.Severity)
		if sev != "high" && sev != "medium" {
			continue
		}
		out = append(out, Finding{
			Severity:  sev,
			Category:  f.Category,
			File:      f.File,
			Rationale: strings.TrimSpace(strings.ReplaceAll(f.Rationale, "\n", " ")),
		})
		if len(out) == 3 {
			break
		}
	}
	return out
}
