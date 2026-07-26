// Command slopgate is a hookshot hook binary that gates an AI coding agent's
// npm install/run commands, stopping slopsquatted or hallucinated packages
// before they install.
//
// For each package a command would fetch it runs three checks, cheapest first:
//
//  1. Existence — is the name in the npm registry at all? If not, hard stop.
//  2. Freshness — suspiciously new AND low-download? REVIEW-eligible on its own.
//  3. pkgxray guard — the full supply-chain verdict (subprocess, not vendored).
//
// The results fold into one verdict (allow / review / block; non-existent is
// its own outcome) and the policy maps that to a hook action.
//
// Hook usage (Claude Code settings.json; the same binary also serves Codex,
// Cursor, Droid, and Cascade via hookshot's unified handler):
//
//	"PreToolUse": [{ "matcher": "Bash",
//	  "hooks": [{ "type": "command",
//	    "command": "/abs/path/to/slopgate claude-pre-tool-use" }] }]
//
// Out-of-band subcommands (not hook events):
//
//	slopgate version                print the build version
//	slopgate init [--agent <a>]     wire the hook into an agent's settings file
//	                                  (--agent all, or --print for a dry-run snippet)
//	slopgate preflight              report whether pkgxray is resolvable
//	slopgate check <cmd | name…>    evaluate a command or bare names, print
//	                                  full JSON evidence, exit 0=allow 2=block 3=review
//
// Configuration:
//
//	SLOPGATE_CONFIG   path to the JSON config (else ~/.config/slopgate/config.json)
//	SLOPGATE_DISABLE  set to "1" to bypass all checks (operator kill switch)
//	SLOPGATE_LOG      evidence log sink: "stderr" or a file path (default: off)
//
// The config's skipPkgxray flag runs existence/freshness only (no pkgxray
// subprocess, no pkgxray preflight) — for when a separate pkgxray gate already
// runs, so npm installs aren't guarded twice.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/CorridorSecurity/hookshot"
	"github.com/adamsjack711-ux/slopgate/internal/config"
	"github.com/adamsjack711-ux/slopgate/internal/gate"
	"github.com/adamsjack711-ux/slopgate/internal/manifest"
	"github.com/adamsjack711-ux/slopgate/internal/parse"
	"github.com/adamsjack711-ux/slopgate/internal/pkgxray"
	"github.com/adamsjack711-ux/slopgate/internal/registry"
)

// version is stamped at release time via -ldflags "-X main.version=<tag>".
var version = "dev"

// appConfig is the loaded config plus process-level runtime flags.
type appConfig struct {
	config.Config
	disabled bool
	logDest  string // SLOPGATE_LOG: "" = off, "stderr"/"-" = stderr, else a file path
}

func main() {
	// Out-of-band subcommands are matched before hookshot's event dispatch.
	// hookshot.RunCommand() reads os.Args[1] as the hook name (e.g.
	// "claude-pre-tool-use"), so only our own reserved words are intercepted.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println("slopgate " + version)
			os.Exit(0)
		case "init":
			// Wiring the hook needs no config or pkgxray — it only touches
			// settings files, so it runs before loadConfig.
			os.Exit(runInit(os.Args[2:]))
		case "preflight":
			os.Exit(runPreflight(loadConfig()))
		case "check":
			os.Exit(runCheck(loadConfig(), os.Args[2:]))
		}
	}

	app := loadConfig()

	hookshot.OnBeforeExecution(func(ctx hookshot.ExecutionContext) hookshot.ExecutionDecision {
		if app.disabled || ctx.Type != hookshot.ExecutionShell {
			return hookshot.AllowExecution()
		}
		specs := parse.ParseInstalls(ctx.Command)
		if len(specs) == 0 {
			return hookshot.AllowExecution()
		}
		// A bare `npm install` / `npm ci` names no packages; expand it against
		// package.json in the agent's working directory so each declared
		// dependency is gated by name. When the manifest can't be read (cwd
		// absent on some agents, or no package.json), the marker survives and the
		// gate holds it for review.
		specs = expandManifests(specs, ctx.Cwd)
		if len(specs) == 0 {
			return hookshot.AllowExecution() // manifest declared nothing to install
		}
		// Preflight, scoped to the moment we actually need pkgxray: fail LOUDLY
		// and closed with install instructions rather than let a missing
		// dependency surface as a cryptic subprocess error mid-install. Skipped
		// when SkipPkgxray is set (existence/freshness-only mode needs no pkgxray).
		if !app.SkipPkgxray && !pkgxray.Available(app.PkgxrayBin) {
			return hookshot.DenyExecution(missingPkgxrayMessage(app.PkgxrayBin))
		}
		return decideHook(app, ctx.Platform, specs)
	})

	hookshot.RunCommand()
}

// decideHook evaluates every spec, logs the full JSON evidence (opt-in), and
// returns the folded hook decision.
func decideHook(app appConfig, platform hookshot.Platform, specs []parse.Spec) hookshot.ExecutionDecision {
	evals := evaluate(app, specs)
	action := gate.WorstAction(app.Policy, evals)

	// Hooks are quiet by default: the agent sees only the decision reason.
	// Evidence is logged only when SLOPGATE_LOG is set — never to the raw
	// stderr that Droid/Cascade surface to the agent on a deny.
	logEvidence(app.logDest, buildReport("", evals, app.Policy))

	return hookDecision(action,
		denyReason(evals),
		askReason(evals, platform),
		allowReason(app, specs))
}

// hookDecision maps a gate action to hookshot's unified decision. It is kept
// separate and total so the FAIL-CLOSED contract is unit-tested: an ask and a
// deny are BOTH Allow=false (an ask only adds the confirm flag), so an agent
// with no approval prompt (Codex/Droid/Cascade) treats an ask as a block, never
// a silent allow. Verified end-to-end against hookshot's per-agent handling in
// OnBeforeExecution; see TestHookDecisionShape.
func hookDecision(action gate.Action, denyMsg, askMsg, allowMsg string) hookshot.ExecutionDecision {
	switch action {
	case gate.ActionDeny:
		return hookshot.DenyExecution(denyMsg)
	case gate.ActionAsk:
		return hookshot.AskExecution(askMsg)
	default:
		return hookshot.AllowExecutionWithReason(allowMsg)
	}
}

// platformPromptsOnAsk reports whether an agent surfaces an ask as an approval
// prompt. Claude and Cursor do; Codex, Droid, and Cascade have no enforced ask
// path in hookshot, so an ask is enforced there as a block (fail-closed).
func platformPromptsOnAsk(p hookshot.Platform) bool {
	switch p {
	case hookshot.PlatformClaude, hookshot.PlatformCursor:
		return true
	default:
		return false
	}
}

// allowReason describes what slopgate actually checked, so the reason doesn't
// claim a supply-chain verdict it never produced in existence/freshness-only mode.
func allowReason(app appConfig, specs []parse.Spec) string {
	if app.SkipPkgxray {
		return "slopgate: " + joinRefs(specs) + " exists and isn't suspiciously new (pkgxray gate deferred)"
	}
	return "slopgate: no supply-chain concern in " + joinRefs(specs)
}

// maxParallelEvals bounds concurrent per-package evaluation. Each eval is one
// or two registry round-trips (skip mode) or a pkgxray subprocess; a manifest
// install can fan out to dozens of packages, so they run in parallel with a cap
// that keeps the registry politely used and pkgxray subprocesses bounded.
const maxParallelEvals = 8

// evaluate runs the gate over every spec, concurrently but order-preserving.
func evaluate(app appConfig, specs []parse.Spec) []gate.Evaluation {
	g := gate.Gate{
		Registry:       registry.New(),
		Guard:          pkgxray.Guard{Bin: app.PkgxrayBin, Timeout: 60 * time.Second},
		AgeDays:        app.FreshnessAgeDays,
		MinDownloads:   app.MinWeeklyDownloads,
		SkipPkgxray:    app.SkipPkgxray,
		TyposquatCheck: app.TyposquatCheck,
	}
	ctx := context.Background()
	evals := make([]gate.Evaluation, len(specs))
	sem := make(chan struct{}, maxParallelEvals)
	var wg sync.WaitGroup
	for i, s := range specs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, s parse.Spec) {
			defer wg.Done()
			defer func() { <-sem }()
			evals[i] = g.Evaluate(ctx, s)
		}(i, s)
	}
	wg.Wait()
	return evals
}

// expandManifests replaces each manifest-driven install spec (bare
// `npm install` / `npm ci`) with a spec per declared package.json dependency,
// so the packages are gated by name. When the manifest can't be read the marker
// is kept so the gate holds it for review. Results are de-duplicated by ref.
func expandManifests(specs []parse.Spec, cwd string) []parse.Spec {
	out := make([]parse.Spec, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	add := func(s parse.Spec) {
		if s.Ref != "" && seen[s.Ref] {
			return
		}
		seen[s.Ref] = true
		out = append(out, s)
	}
	for _, s := range specs {
		if !s.Manifest {
			add(s)
			continue
		}
		names, ok := manifest.Deps(cwd)
		if !ok {
			add(s) // manifest unreadable → keep marker; the gate asks
			continue
		}
		for _, n := range names {
			if dep, ok := parse.BareName(n); ok {
				add(dep)
			}
		}
		// ok with no names: package.json declares nothing to install → drop the
		// marker (evaluate sees one fewer spec; nothing to vet).
	}
	return out
}

// --- out-of-band subcommands -------------------------------------------------

func runPreflight(app appConfig) int {
	if app.SkipPkgxray {
		fmt.Println("slopgate preflight OK: skipPkgxray=true — existence/freshness-only mode, pkgxray not required")
		return 0
	}
	if pkgxray.Available(app.PkgxrayBin) {
		fmt.Printf("slopgate preflight OK: %q is on PATH\n", app.PkgxrayBin)
		return 0
	}
	fmt.Fprintln(os.Stderr, missingPkgxrayMessage(app.PkgxrayBin))
	return 1
}

// runCheck evaluates either a shell command or a list of bare package names and
// prints the full JSON evidence report to stdout, exiting with pkgxray's code
// convention (0 allow, 2 block/nonexistent, 3 review).
func runCheck(app appConfig, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: slopgate check <shell-command | package-name…>")
		return 2
	}
	if !app.SkipPkgxray && !pkgxray.Available(app.PkgxrayBin) {
		fmt.Fprintln(os.Stderr, missingPkgxrayMessage(app.PkgxrayBin))
		return 2
	}

	command := strings.Join(args, " ")
	specs := parse.ParseInstalls(command)
	if len(specs) == 0 {
		// Not a recognized install command — treat each non-flag arg as a bare
		// package name so `slopgate check express left-pad` works.
		command = ""
		for _, a := range args {
			if s, ok := parse.BareName(a); ok {
				specs = append(specs, s)
			}
		}
	}
	// Expand a bare `npm install` / `npm ci` against package.json in the current
	// directory so `slopgate check 'npm install'` vets the declared deps.
	specs = expandManifests(specs, ".")
	if len(specs) == 0 {
		fmt.Fprintln(os.Stderr, "slopgate: no npm package to check in the given input")
		return 0
	}

	evals := evaluate(app, specs)
	report := buildReport(command, evals, app.Policy)
	writeEvidence(os.Stdout, report, true)
	return gate.ExitCode(report.Status)
}

// --- reporting ---------------------------------------------------------------

// Report is the top-level JSON evidence document.
type Report struct {
	Command     string            `json:"command,omitempty"`
	Policy      config.Policy     `json:"policy"`
	Status      gate.Status       `json:"status"`
	Action      gate.Action       `json:"action"`
	Evaluations []gate.Evaluation `json:"evaluations"`
}

func buildReport(command string, evals []gate.Evaluation, policy config.Policy) Report {
	return Report{
		Command:     command,
		Policy:      policy,
		Status:      gate.WorstStatus(evals),
		Action:      gate.WorstAction(policy, evals),
		Evaluations: evals,
	}
}

func writeEvidence(w *os.File, report Report, indent bool) {
	enc := json.NewEncoder(w)
	if indent {
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(report)
}

// logEvidence writes the evidence report to the configured destination:
// "stderr"/"-" for stderr (indented), any other value for a file path the
// report is appended to as one compact JSON object per line. Empty = no-op.
func logEvidence(dest string, report Report) {
	switch dest {
	case "":
		return
	case "stderr", "-":
		writeEvidence(os.Stderr, report, true)
	default:
		f, err := os.OpenFile(dest, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer f.Close()
		writeEvidence(f, report, false)
	}
}

// denyReason is the message carried back to the agent when an install is
// blocked. The machine-readable evidence goes to the log sink / check report.
func denyReason(evals []gate.Evaluation) string {
	var b strings.Builder
	b.WriteString("slopgate stopped this install:")
	writeEvalBullets(&b, evals)
	b.WriteString("\nRun `slopgate check <name>` for the full evidence report.")
	return b.String()
}

// askReason is the message for a review-tier install (balanced policy). On
// Claude/Cursor this surfaces as an approval prompt; on agents that can't prompt
// (Codex/Droid/Cascade) hookshot enforces the ask as a block, so the message
// says so rather than implying an approval that will never appear.
func askReason(evals []gate.Evaluation, platform hookshot.Platform) string {
	var b strings.Builder
	b.WriteString("slopgate needs you to confirm this install:")
	writeEvalBullets(&b, evals)
	if !platformPromptsOnAsk(platform) {
		b.WriteString("\n(Your agent can't show an approval prompt, so this is blocked instead of asked — review the package(s) and re-run, or set policy=permissive to allow review-tier installs.)")
	}
	b.WriteString("\nRun `slopgate check <name>` for the full evidence report.")
	return b.String()
}

// writeEvalBullets appends one bullet per non-allowed evaluation, with its
// verdict, the check that decided it, and the cited reasons.
func writeEvalBullets(b *strings.Builder, evals []gate.Evaluation) {
	for _, ev := range evals {
		if ev.Status == gate.StatusAllow {
			continue
		}
		b.WriteString("\n  • ")
		b.WriteString(ev.Spec.Ref)
		b.WriteString(" → ")
		b.WriteString(string(ev.Status))
		b.WriteString(" (via ")
		b.WriteString(ev.DecidedBy)
		b.WriteString(")")
		for _, r := range ev.Reasons {
			b.WriteString("\n      - ")
			b.WriteString(r)
		}
	}
}

func joinRefs(specs []parse.Spec) string {
	refs := make([]string, len(specs))
	for i, s := range specs {
		refs[i] = s.Ref
	}
	return strings.Join(refs, ", ")
}

func missingPkgxrayMessage(bin string) string {
	return "slopgate: required dependency `" + bin + "` is not on PATH — cannot vet this install.\n" +
		"Install it with `npm i -g pkgxray` (or set PkgxrayBin / SLOPGATE_CONFIG to its path), then retry.\n" +
		"This install is denied rather than allowed unchecked. Set SLOPGATE_DISABLE=1 to bypass slopgate entirely."
}

// --- config loading ----------------------------------------------------------

func loadConfig() appConfig {
	path := os.Getenv("SLOPGATE_CONFIG")
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			candidate := filepath.Join(home, ".config", "slopgate", "config.json")
			if _, err := os.Stat(candidate); err == nil {
				path = candidate
			}
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		// A malformed config is loud, but must never fail OPEN: warn and fall
		// back to the strict defaults so the gate keeps protecting.
		fmt.Fprintf(os.Stderr, "slopgate: ignoring invalid config %q: %v\n", path, err)
		cfg = config.Default()
	}
	return appConfig{
		Config:   cfg,
		disabled: os.Getenv("SLOPGATE_DISABLE") == "1",
		logDest:  os.Getenv("SLOPGATE_LOG"),
	}
}
