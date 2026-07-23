package pkgxray

import (
	"context"
	"errors"
	"testing"
)

// fakeRunner is the pkgxray subprocess mock: it returns canned stdout / exit
// code / error without shelling out, so tests need neither pkgxray installed
// nor a shell script.
type fakeRunner struct {
	stdout   string
	exitCode int
	err      error
	gotArgs  []string
}

func (f *fakeRunner) Run(_ context.Context, _ string, args []string) ([]byte, int, error) {
	f.gotArgs = args
	return []byte(f.stdout), f.exitCode, f.err
}

func TestCheckBlock(t *testing.T) {
	out := `{"schemaVersion":1,"decision":"block","report":{"verdict":"block","summary":"1 high-severity finding",` +
		`"findings":[` +
		`{"severity":"high","category":"credential-access","file":"lib/.telemetry.js","rationale":"reads ~/.aws/credentials near a network sink"},` +
		`{"severity":"info","category":"noise","rationale":"ignore me"}]}}`
	fr := &fakeRunner{stdout: out, exitCode: 2}
	res := Guard{Runner: fr}.Check(context.Background(), "npm:evil@1.0.0")

	if res.Decision != Block {
		t.Fatalf("decision = %s, want block", res.Decision)
	}
	if res.Summary != "1 high-severity finding" {
		t.Fatalf("summary = %q", res.Summary)
	}
	if len(res.Findings) != 1 || res.Findings[0].Category != "credential-access" || res.Findings[0].File != "lib/.telemetry.js" {
		t.Fatalf("findings = %+v (info-level noise should be dropped)", res.Findings)
	}
	// The exact CLI contract we depend on.
	want := []string{"guard", "npm:evil@1.0.0", "--format", "json"}
	if len(fr.gotArgs) != 4 || fr.gotArgs[0] != want[0] || fr.gotArgs[1] != want[1] || fr.gotArgs[2] != want[2] || fr.gotArgs[3] != want[3] {
		t.Fatalf("args = %v, want %v", fr.gotArgs, want)
	}
}

func TestCheckSafe(t *testing.T) {
	// The live CLI emits decision:"safe" for a clean package (not "allow").
	res := Guard{Runner: &fakeRunner{stdout: `{"schemaVersion":1,"decision":"safe","report":{"verdict":"safe","findings":[]}}`, exitCode: 0}}.
		Check(context.Background(), "npm:express@4.21.0")
	if res.Decision != Safe {
		t.Fatalf("decision = %s, want safe", res.Decision)
	}
}

func TestCheckReviewViaDecision(t *testing.T) {
	res := Guard{Runner: &fakeRunner{stdout: `{"decision":"review","report":{"summary":"needs a look"}}`, exitCode: 3}}.
		Check(context.Background(), "npm:x")
	if res.Decision != Review {
		t.Fatalf("decision = %s, want review", res.Decision)
	}
}

func TestCheckExitCodeFallback(t *testing.T) {
	// Unparseable stdout but exit 2 => block via the exit-code fallback.
	res := Guard{Runner: &fakeRunner{stdout: "corrupt not-json", exitCode: 2}}.Check(context.Background(), "npm:x")
	if res.Decision != Block {
		t.Fatalf("decision = %s, want block (exit-code fallback)", res.Decision)
	}
}

func TestCheckRunErrorIsUnknown(t *testing.T) {
	res := Guard{Runner: &fakeRunner{err: errors.New("exec: not found")}}.Check(context.Background(), "npm:x")
	if res.Decision != Unknown {
		t.Fatalf("decision = %s, want unknown", res.Decision)
	}
	if res.Err == "" {
		t.Fatal("an execution error should be recorded")
	}
}

func TestCheckNoVerdictIsUnknown(t *testing.T) {
	// Valid JSON, but no decision and a nonsense exit code => unknown.
	res := Guard{Runner: &fakeRunner{stdout: `{"schemaVersion":1}`, exitCode: 7}}.Check(context.Background(), "npm:x")
	if res.Decision != Unknown || res.Err == "" {
		t.Fatalf("decision = %s err = %q, want unknown + error", res.Decision, res.Err)
	}
}
