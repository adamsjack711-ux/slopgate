// Package gate is the combiner. For each package spec it runs the checks
// cheapest-first — registry existence, then freshness, then a pkgxray guard —
// short-circuiting where it can, and folds them into ONE verdict using
// pkgxray's three-state scheme (allow / review / block). A non-existent name is
// its own outcome, separate from those three.
package gate

import (
	"context"
	"fmt"
	"time"

	"github.com/adamsjack711-ux/slopgate/internal/config"
	"github.com/adamsjack711-ux/slopgate/internal/parse"
	"github.com/adamsjack711-ux/slopgate/internal/pkgxray"
	"github.com/adamsjack711-ux/slopgate/internal/registry"
	"github.com/adamsjack711-ux/slopgate/internal/typosquat"
)

// Status is the final verdict for one package. allow/review/block are pkgxray's
// scheme; nonexistent is slopgate's own distinct outcome (the package name
// isn't in the registry at all).
type Status string

const (
	StatusAllow       Status = "allow"
	StatusReview      Status = "review"
	StatusBlock       Status = "block"
	StatusNonExistent Status = "nonexistent"
)

// Action is what the hook should tell the agent to do.
type Action string

const (
	ActionAllow Action = "allow"
	ActionAsk   Action = "ask"
	ActionDeny  Action = "deny"
)

// Evaluation is the full, evidence-carrying result for one spec — nothing is a
// bare verdict with no justification.
type Evaluation struct {
	Spec      parse.Spec          `json:"spec"`
	Status    Status              `json:"status"`
	DecidedBy string              `json:"decidedBy"` // "existence" | "freshness" | "typosquat" | "pkgxray"
	Existence *registry.Meta      `json:"existence,omitempty"`
	Freshness *registry.Freshness `json:"freshness,omitempty"`
	Typosquat *typosquat.Result   `json:"typosquat,omitempty"`
	Pkgxray   *pkgxray.Result     `json:"pkgxray,omitempty"`
	Reasons   []string            `json:"reasons,omitempty"`
}

// Gate holds the collaborators and thresholds for evaluation.
type Gate struct {
	Registry     registry.Client
	Guard        pkgxray.Guard
	AgeDays      int
	MinDownloads int
	// SkipPkgxray runs only existence + freshness and never invokes the pkgxray
	// guard subprocess (for when a separate pkgxray gate already runs).
	SkipPkgxray bool
	// TyposquatCheck enables the name-similarity check against popular packages.
	TyposquatCheck bool
	// Now is injected for deterministic tests; defaults to time.Now.
	Now func() time.Time
}

// Evaluate runs the ordered checks for one spec.
func (g Gate) Evaluate(ctx context.Context, spec parse.Spec) Evaluation {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	ev := Evaluation{Spec: spec, Status: StatusAllow, DecidedBy: "pkgxray"}

	// A manifest spec that reached the gate means the caller couldn't enumerate
	// package.json (no cwd, or no/unreadable manifest). The packages a bare
	// `npm install` / `npm ci` would fetch are unknown, so the honest verdict is
	// REVIEW — the policy layer turns that into ask (balanced) or deny (strict),
	// never a silent allow.
	if spec.Manifest {
		ev.Status, ev.DecidedBy = StatusReview, "manifest"
		ev.Reasons = append(ev.Reasons,
			fmt.Sprintf("`%s` installs the dependencies in package.json, which couldn't be read here — the packages can't be vetted individually", spec.Ref))
		return ev
	}

	// 1. Existence — cheapest and definitive.
	meta, err := g.Registry.Lookup(ctx, spec.Name)
	registryErr := err != nil
	if registryErr {
		// Registry unreachable: we can't confirm existence or freshness. Note it
		// and fall through to pkgxray rather than hard-failing every install on a
		// flaky registry; if pkgxray also can't decide, the Unknown->REVIEW mapping
		// keeps us from failing open. In skip mode there is no pkgxray backstop, so
		// the skip branch below fails closed to REVIEW instead of allowing blind.
		ev.Reasons = append(ev.Reasons, "registry lookup failed: "+err.Error())
	} else {
		ev.Existence = &meta
		if !meta.Exists {
			ev.Status = StatusNonExistent
			ev.DecidedBy = "existence"
			ev.Reasons = append(ev.Reasons,
				fmt.Sprintf("package %q does not exist in the npm registry", spec.Name))
			return ev // hard stop — nothing to be fresh about, nothing for pkgxray to fetch
		}
		// 2. Freshness — REVIEW-eligible on its own.
		f := registry.AssessFreshness(meta, g.AgeDays, g.MinDownloads, now())
		ev.Freshness = &f
		// 2b. Typosquat — is the (existing) name a near-miss of a popular one?
		// Also REVIEW-eligible on its own. Name-only, so no extra network cost.
		if g.TyposquatCheck {
			ts := typosquat.Assess(spec.Name, meta.WeeklyDownloads, meta.DownloadsKnown)
			ev.Typosquat = &ts
		}
	}

	// 3. pkgxray guard — unless configured to defer supply-chain analysis to a
	// separate pkgxray gate. In skip mode the verdict rests on slopgate's own
	// signals: nonexistent already returned above, so a freshness/typosquat hit
	// is review, otherwise allow — EXCEPT when the registry lookup errored, where
	// "allow" would fail open (no pkgxray to catch it), so an unconfirmed package
	// is held at REVIEW.
	if g.SkipPkgxray {
		switch {
		case registryErr:
			ev.Status, ev.DecidedBy = StatusReview, "existence"
			ev.Reasons = append(ev.Reasons,
				"could not confirm the package against the npm registry — holding for review (fail-closed)")
		default:
			if elig, by, reasons := ownSignal(ev); elig {
				ev.Status, ev.DecidedBy = StatusReview, by
				ev.Reasons = append(ev.Reasons, reasons...)
			} else {
				ev.Status, ev.DecidedBy = StatusAllow, "checks"
			}
		}
		return ev
	}

	res := g.Guard.Check(ctx, spec.Ref)
	ev.Pkgxray = &res

	// Fold: the worst of freshness and the pkgxray verdict wins.
	ev.Status, ev.DecidedBy = fold(ev, res)
	ev.Reasons = append(ev.Reasons, foldReasons(ev, res)...)
	return ev
}

// ownSignal collapses slopgate's own name/metadata signals (typosquat and
// freshness) into a single REVIEW-eligibility, the decidedBy label to use, and
// the reasons. Typosquat is the more specific signal, so it owns the label when
// both fire; both sets of reasons are returned.
func ownSignal(ev Evaluation) (eligible bool, decidedBy string, reasons []string) {
	if ev.Typosquat != nil && ev.Typosquat.Eligible {
		eligible, decidedBy = true, "typosquat"
		reasons = append(reasons, ev.Typosquat.Reasons...)
	}
	if ev.Freshness != nil && ev.Freshness.Eligible {
		eligible = true
		if decidedBy == "" {
			decidedBy = "freshness"
		}
		reasons = append(reasons, ev.Freshness.Reasons...)
	}
	return eligible, decidedBy, reasons
}

// fold combines slopgate's own signals (typosquat/freshness) with the pkgxray
// verdict into one Status. A pkgxray Unknown (couldn't run/parse) maps to REVIEW
// so we stay inside the allow/review/block scheme and never fail open — the
// policy layer then decides what REVIEW means. Own signals contribute at most
// REVIEW; pkgxray can escalate to BLOCK.
func fold(ev Evaluation, res pkgxray.Result) (Status, string) {
	px := statusFromPkgxray(res.Decision)
	decidedBy := "pkgxray"
	final := px

	if elig, by, _ := ownSignal(ev); elig && rank(StatusReview) > rank(final) {
		final = StatusReview
		decidedBy = by
	}
	return final, decidedBy
}

func foldReasons(ev Evaluation, res pkgxray.Result) []string {
	var out []string
	if _, _, reasons := ownSignal(ev); len(reasons) > 0 {
		out = append(out, reasons...)
	}
	switch res.Decision {
	case pkgxray.Block, pkgxray.Review:
		if res.Summary != "" {
			out = append(out, "pkgxray: "+res.Summary)
		}
		for _, f := range res.Findings {
			line := "[" + f.Category + "] " + f.Rationale
			if f.File != "" {
				line += " (" + f.File + ")"
			}
			out = append(out, line)
		}
	case pkgxray.Unknown:
		msg := "pkgxray could not produce a verdict"
		if res.Err != "" {
			msg += ": " + res.Err
		}
		out = append(out, msg)
	}
	return out
}

func statusFromPkgxray(d pkgxray.Decision) Status {
	switch d {
	case pkgxray.Block:
		return StatusBlock
	case pkgxray.Review, pkgxray.Unknown:
		return StatusReview
	default: // Safe
		return StatusAllow
	}
}

// rank orders statuses so the worst wins in a fold. NonExistent short-circuits
// before a fold, but it ranks alongside Block for multi-package aggregation.
func rank(s Status) int {
	switch s {
	case StatusBlock, StatusNonExistent:
		return 3
	case StatusReview:
		return 2
	default: // Allow
		return 0
	}
}

// Decide maps a verdict to an action under the given policy. BLOCK and
// nonexistent always deny; only the REVIEW tier is loosened by policy.
func Decide(p config.Policy, s Status) Action {
	switch s {
	case StatusBlock, StatusNonExistent:
		return ActionDeny
	case StatusReview:
		switch p {
		case config.Strict:
			return ActionDeny
		case config.Permissive:
			return ActionAllow
		default: // Balanced
			return ActionAsk
		}
	default: // Allow
		return ActionAllow
	}
}

// DecideResult maps one evaluation to an action, then hardens the fail-mode for
// a runner spec (npx / npm exec): those execute package code the instant they
// resolve, with no persistent install to inspect. When such a spec would
// otherwise be allowed on a REVIEW verdict (permissive policy), ask instead —
// never silently run unreviewed code.
func DecideResult(p config.Policy, ev Evaluation) Action {
	base := Decide(p, ev.Status)
	if ev.Spec.Runner && base == ActionAllow && ev.Status == StatusReview {
		return ActionAsk
	}
	return base
}

// WorstStatus returns the highest-severity status across evaluations.
func WorstStatus(evals []Evaluation) Status {
	worst := StatusAllow
	for _, ev := range evals {
		if rank(ev.Status) > rank(worst) {
			worst = ev.Status
		}
	}
	return worst
}

// WorstAction folds per-evaluation actions into one command decision: the
// strongest action wins (deny > ask > allow).
func WorstAction(p config.Policy, evals []Evaluation) Action {
	strongest := ActionAllow
	for _, ev := range evals {
		if actionRank(DecideResult(p, ev)) > actionRank(strongest) {
			strongest = DecideResult(p, ev)
		}
	}
	return strongest
}

func actionRank(a Action) int {
	switch a {
	case ActionDeny:
		return 2
	case ActionAsk:
		return 1
	default:
		return 0
	}
}

// ExitCode maps the worst status to a process exit code matching pkgxray's
// convention: 0 allow, 2 block (and nonexistent), 3 review.
func ExitCode(s Status) int {
	switch s {
	case StatusBlock, StatusNonExistent:
		return 2
	case StatusReview:
		return 3
	default:
		return 0
	}
}
