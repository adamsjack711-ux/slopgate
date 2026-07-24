package gate

import (
	"context"
	"testing"
	"time"

	"github.com/adamsjack711-ux/slopgate/internal/config"
	"github.com/adamsjack711-ux/slopgate/internal/parse"
	"github.com/adamsjack711-ux/slopgate/internal/pkgxray"
	"github.com/adamsjack711-ux/slopgate/internal/registry"
)

// fakeClient is a registry.Client stub.
type fakeClient struct {
	meta registry.Meta
	err  error
	hits int
}

func (f *fakeClient) Lookup(_ context.Context, name string) (registry.Meta, error) {
	f.hits++
	m := f.meta
	m.Name = name
	return m, f.err
}

// fakeRunner stubs the pkgxray subprocess for the guard the gate holds.
type fakeRunner struct {
	stdout   string
	exitCode int
	calls    int
}

func (f *fakeRunner) Run(_ context.Context, _ string, _ []string) ([]byte, int, error) {
	f.calls++
	return []byte(f.stdout), f.exitCode, nil
}

func newGate(client registry.Client, runner pkgxray.Runner) Gate {
	return Gate{
		Registry:     client,
		Guard:        pkgxray.Guard{Runner: runner},
		AgeDays:      30,
		MinDownloads: 100,
		Now:          func() time.Time { return time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC) },
	}
}

const safeJSON = `{"decision":"safe","report":{"verdict":"safe"}}`
const blockJSON = `{"decision":"block","report":{"verdict":"block","summary":"malware"}}`

func TestNonExistentShortCircuits(t *testing.T) {
	client := &fakeClient{meta: registry.Meta{Exists: false}}
	runner := &fakeRunner{stdout: safeJSON, exitCode: 0}
	ev := newGate(client, runner).Evaluate(context.Background(), spec("ghost-pkg", false))

	if ev.Status != StatusNonExistent {
		t.Fatalf("status = %s, want nonexistent", ev.Status)
	}
	if ev.DecidedBy != "existence" {
		t.Fatalf("decidedBy = %s", ev.DecidedBy)
	}
	if runner.calls != 0 {
		t.Fatal("pkgxray must not run for a non-existent package")
	}
	if Decide(config.Balanced, ev.Status) != ActionDeny {
		t.Fatal("nonexistent must deny under every policy")
	}
	if Decide(config.Permissive, ev.Status) != ActionDeny {
		t.Fatal("nonexistent must deny even under permissive")
	}
}

func TestFreshnessAloneMakesReview(t *testing.T) {
	// Exists, brand new, no downloads, but pkgxray says safe -> freshness lifts
	// the fold to review.
	client := &fakeClient{meta: registry.Meta{
		Exists:    true,
		CreatedAt: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC), // 3 days old
	}}
	ev := newGate(client, &fakeRunner{stdout: safeJSON, exitCode: 0}).
		Evaluate(context.Background(), spec("fresh-suspicious", false))

	if ev.Status != StatusReview {
		t.Fatalf("status = %s, want review", ev.Status)
	}
	if ev.DecidedBy != "freshness" {
		t.Fatalf("decidedBy = %s, want freshness", ev.DecidedBy)
	}
}

func TestPkgxrayBlockWins(t *testing.T) {
	// Old, popular package (no freshness flag) but pkgxray blocks it.
	client := &fakeClient{meta: registry.Meta{
		Exists:          true,
		CreatedAt:       time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC),
		WeeklyDownloads: 1_000_000,
		DownloadsKnown:  true,
	}}
	ev := newGate(client, &fakeRunner{stdout: blockJSON, exitCode: 2}).
		Evaluate(context.Background(), spec("trojaned", false))

	if ev.Status != StatusBlock || ev.DecidedBy != "pkgxray" {
		t.Fatalf("status = %s via %s, want block via pkgxray", ev.Status, ev.DecidedBy)
	}
}

func TestSafeEstablishedPackageAllows(t *testing.T) {
	client := &fakeClient{meta: registry.Meta{
		Exists:          true,
		CreatedAt:       time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC),
		WeeklyDownloads: 5_000_000,
		DownloadsKnown:  true,
	}}
	ev := newGate(client, &fakeRunner{stdout: safeJSON, exitCode: 0}).
		Evaluate(context.Background(), spec("express", false))
	if ev.Status != StatusAllow {
		t.Fatalf("status = %s, want allow", ev.Status)
	}
}

func TestRegistryErrorFallsThroughToPkgxray(t *testing.T) {
	client := &fakeClient{err: context.DeadlineExceeded}
	ev := newGate(client, &fakeRunner{stdout: blockJSON, exitCode: 2}).
		Evaluate(context.Background(), spec("x", false))
	if ev.Status != StatusBlock {
		t.Fatalf("a registry error must still let pkgxray decide; status = %s", ev.Status)
	}
	if ev.Existence != nil {
		t.Fatal("no existence evidence when the lookup errored")
	}
}

func TestRunnerReviewHardenedToAsk(t *testing.T) {
	// A runner (npx) spec that resolves to review would be allowed under
	// permissive; the immediate-exec hardening bumps it to ask.
	client := &fakeClient{meta: registry.Meta{Exists: true, CreatedAt: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)}}
	ev := newGate(client, &fakeRunner{stdout: safeJSON, exitCode: 0}).
		Evaluate(context.Background(), spec("npx-thing", true))
	if ev.Status != StatusReview {
		t.Fatalf("status = %s, want review", ev.Status)
	}
	if got := DecideResult(config.Permissive, ev); got != ActionAsk {
		t.Fatalf("permissive runner review = %s, want ask (hardened)", got)
	}
	// A persistent install would be allowed under permissive.
	ev.Spec.Runner = false
	if got := DecideResult(config.Permissive, ev); got != ActionAllow {
		t.Fatalf("permissive persistent review = %s, want allow", got)
	}
}

func TestDecidePolicyMatrix(t *testing.T) {
	cases := []struct {
		policy config.Policy
		status Status
		want   Action
	}{
		{config.Strict, StatusReview, ActionDeny},
		{config.Balanced, StatusReview, ActionAsk},
		{config.Permissive, StatusReview, ActionAllow},
		{config.Strict, StatusBlock, ActionDeny},
		{config.Permissive, StatusBlock, ActionDeny},
		{config.Balanced, StatusNonExistent, ActionDeny},
		{config.Balanced, StatusAllow, ActionAllow},
	}
	for _, tc := range cases {
		if got := Decide(tc.policy, tc.status); got != tc.want {
			t.Errorf("Decide(%s,%s) = %s, want %s", tc.policy, tc.status, got, tc.want)
		}
	}
}

func TestWorstStatusAndAction(t *testing.T) {
	evals := []Evaluation{
		{Spec: spec("a", false), Status: StatusAllow},
		{Spec: spec("b", false), Status: StatusReview},
		{Spec: spec("c", false), Status: StatusBlock},
	}
	if WorstStatus(evals) != StatusBlock {
		t.Fatal("worst status should be block")
	}
	if WorstAction(config.Balanced, evals) != ActionDeny {
		t.Fatal("worst action should be deny")
	}
	if ExitCode(WorstStatus(evals)) != 2 {
		t.Fatal("block exit code should be 2")
	}
}

func TestSkipPkgxrayMode(t *testing.T) {
	// A guard whose runner would blow up if called — it must never be invoked.
	panicRunner := &fakeRunner{stdout: blockJSON, exitCode: 2}

	// Established, safe-looking package: existence ok, not fresh, pkgxray skipped -> allow.
	established := &fakeClient{meta: registry.Meta{
		Exists: true, CreatedAt: time.Date(2012, 1, 1, 0, 0, 0, 0, time.UTC),
		WeeklyDownloads: 1_000_000, DownloadsKnown: true,
	}}
	g := newGate(established, panicRunner)
	g.SkipPkgxray = true
	ev := g.Evaluate(context.Background(), spec("express", false))
	if ev.Status != StatusAllow {
		t.Fatalf("skip mode established pkg = %s, want allow", ev.Status)
	}
	if ev.Pkgxray != nil {
		t.Fatal("pkgxray must not run in skip mode")
	}
	if panicRunner.calls != 0 {
		t.Fatal("guard runner must never be called in skip mode")
	}

	// Fresh + low-download: existence ok, freshness eligible -> review even with pkgxray skipped.
	fresh := &fakeClient{meta: registry.Meta{Exists: true, CreatedAt: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)}}
	g2 := newGate(fresh, panicRunner)
	g2.SkipPkgxray = true
	ev2 := g2.Evaluate(context.Background(), spec("fresh-thing", false))
	if ev2.Status != StatusReview || ev2.DecidedBy != "freshness" {
		t.Fatalf("skip mode fresh pkg = %s via %s, want review via freshness", ev2.Status, ev2.DecidedBy)
	}

	// Nonexistent still short-circuits to deny in skip mode.
	ghost := &fakeClient{meta: registry.Meta{Exists: false}}
	g3 := newGate(ghost, panicRunner)
	g3.SkipPkgxray = true
	ev3 := g3.Evaluate(context.Background(), spec("ghost", false))
	if ev3.Status != StatusNonExistent {
		t.Fatalf("skip mode nonexistent = %s, want nonexistent", ev3.Status)
	}
}

func TestManifestSpecReviews(t *testing.T) {
	// A manifest spec that reaches the gate (couldn't enumerate package.json)
	// must resolve to review without touching the registry or pkgxray.
	client := &fakeClient{meta: registry.Meta{Exists: true}}
	runner := &fakeRunner{stdout: safeJSON, exitCode: 0}
	g := newGate(client, runner)
	g.SkipPkgxray = true
	ev := g.Evaluate(context.Background(), parse.Spec{Ref: "npm install", Raw: "npm install", Manifest: true})

	if ev.Status != StatusReview || ev.DecidedBy != "manifest" {
		t.Fatalf("manifest spec = %s via %s, want review via manifest", ev.Status, ev.DecidedBy)
	}
	if client.hits != 0 {
		t.Fatal("a manifest spec must not hit the registry (nothing to look up)")
	}
	if runner.calls != 0 {
		t.Fatal("a manifest spec must not run pkgxray")
	}
	if Decide(config.Balanced, ev.Status) != ActionAsk {
		t.Fatal("manifest review should ask under balanced")
	}
	if Decide(config.Strict, ev.Status) != ActionDeny {
		t.Fatal("manifest review should deny under strict")
	}
}

func TestSkipModeRegistryErrorHoldsForReview(t *testing.T) {
	// In skip mode there is no pkgxray backstop, so a registry lookup error must
	// NOT fail open to allow — it holds the package for review.
	client := &fakeClient{err: context.DeadlineExceeded}
	runner := &fakeRunner{stdout: safeJSON, exitCode: 0}
	g := newGate(client, runner)
	g.SkipPkgxray = true
	ev := g.Evaluate(context.Background(), spec("unconfirmable", false))

	if ev.Status != StatusReview {
		t.Fatalf("skip-mode registry error = %s, want review (fail-closed, not allow)", ev.Status)
	}
	if runner.calls != 0 {
		t.Fatal("pkgxray must not run in skip mode")
	}
	if Decide(config.Balanced, ev.Status) != ActionAsk {
		t.Fatal("skip-mode registry error should ask under balanced, not allow")
	}
}

func TestTyposquatMakesReview(t *testing.T) {
	// "lodahs" exists, is old (freshness not eligible) and low-download, so the
	// typosquat signal is what lifts it to review — in isolation.
	oldLowDl := registry.Meta{
		Exists:    true,
		CreatedAt: time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC),
		// old, but few downloads → typosquat's own download filter doesn't clear it
		WeeklyDownloads: 3, DownloadsKnown: true,
	}

	// pkgxray mode: pkgxray says safe, typosquat lifts it to review.
	g := newGate(&fakeClient{meta: oldLowDl}, &fakeRunner{stdout: safeJSON, exitCode: 0})
	g.TyposquatCheck = true
	ev := g.Evaluate(context.Background(), spec("lodahs", false))
	if ev.Status != StatusReview || ev.DecidedBy != "typosquat" {
		t.Fatalf("typosquat = %s via %s, want review via typosquat", ev.Status, ev.DecidedBy)
	}
	if ev.Typosquat == nil || ev.Typosquat.Nearest != "lodash" {
		t.Fatalf("typosquat evidence = %+v, want nearest lodash", ev.Typosquat)
	}

	// skip mode: same verdict, without pkgxray.
	g2 := newGate(&fakeClient{meta: oldLowDl}, &fakeRunner{stdout: safeJSON, exitCode: 0})
	g2.TyposquatCheck = true
	g2.SkipPkgxray = true
	ev2 := g2.Evaluate(context.Background(), spec("lodahs", false))
	if ev2.Status != StatusReview || ev2.DecidedBy != "typosquat" {
		t.Fatalf("skip-mode typosquat = %s via %s, want review via typosquat", ev2.Status, ev2.DecidedBy)
	}
}

func TestTyposquatDisabledIsInert(t *testing.T) {
	// With the check off (the newGate default), a near-miss name isn't flagged.
	client := &fakeClient{meta: registry.Meta{
		Exists: true, CreatedAt: time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC),
		WeeklyDownloads: 3, DownloadsKnown: true,
	}}
	ev := newGate(client, &fakeRunner{stdout: safeJSON, exitCode: 0}).
		Evaluate(context.Background(), spec("lodahs", false))
	if ev.Status != StatusAllow {
		t.Fatalf("typosquat disabled → %s, want allow", ev.Status)
	}
	if ev.Typosquat != nil {
		t.Fatal("no typosquat evidence should be produced when the check is off")
	}
}

func spec(name string, runner bool) parse.Spec {
	return parse.Spec{Name: name, Ref: "npm:" + name, Raw: name, Runner: runner}
}
