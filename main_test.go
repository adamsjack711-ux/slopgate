package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/CorridorSecurity/hookshot"
	"github.com/adamsjack711-ux/phantompkg/internal/gate"
	"github.com/adamsjack711-ux/phantompkg/internal/parse"
)

func refs(specs []parse.Spec) []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Ref
	}
	return out
}

func TestExpandManifestsReadsPackageJSON(t *testing.T) {
	dir := t.TempDir()
	pkg := `{
	  "dependencies": { "express": "^4.18.0" },
	  "devDependencies": { "typescript": "5.4.0" }
	}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}

	// A bare install expands to one spec per declared dependency.
	specs := parse.ParseInstalls("npm install")
	got := refs(expandManifests(specs, dir))
	want := []string{"npm:express", "npm:typescript"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expandManifests = %v, want %v", got, want)
	}
}

func TestExpandManifestsKeepsMarkerWhenUnreadable(t *testing.T) {
	// No package.json in the dir → the manifest marker survives so the gate asks.
	specs := parse.ParseInstalls("npm ci")
	got := expandManifests(specs, t.TempDir())
	if len(got) != 1 || !got[0].Manifest {
		t.Fatalf("expandManifests with no manifest = %+v, want the manifest marker preserved", got)
	}
}

func TestExpandManifestsEmptyManifestInstallsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	specs := parse.ParseInstalls("npm install")
	if got := expandManifests(specs, dir); len(got) != 0 {
		t.Fatalf("expandManifests for a dep-less manifest = %+v, want nothing to vet", got)
	}
}

func TestExpandManifestsPassesNamedSpecsThrough(t *testing.T) {
	specs := parse.ParseInstalls("npm i express && npm i express left-pad")
	got := refs(expandManifests(specs, t.TempDir()))
	want := []string{"npm:express", "npm:left-pad"} // deduped by ref
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expandManifests dedupe = %v, want %v", got, want)
	}
}

func TestHookDecisionShape(t *testing.T) {
	// The fail-closed contract: an ask and a deny are BOTH Allow=false, so an
	// agent with no approval prompt treats an ask as a block, never a silent
	// allow. This is what keeps balanced policy safe on Codex/Droid/Cascade.
	deny := hookDecision(gate.ActionDeny, "d", "a", "ok")
	if deny.Allow || deny.Ask {
		t.Fatalf("deny = %+v, want {Allow:false, Ask:false}", deny)
	}
	ask := hookDecision(gate.ActionAsk, "d", "a", "ok")
	if ask.Allow || !ask.Ask {
		t.Fatalf("ask = %+v, want {Allow:false, Ask:true}", ask)
	}
	allow := hookDecision(gate.ActionAllow, "d", "a", "ok")
	if !allow.Allow {
		t.Fatalf("allow = %+v, want Allow:true", allow)
	}
	if deny.Reason != "d" || ask.Reason != "a" || allow.Reason != "ok" {
		t.Fatalf("reasons not carried through: %q %q %q", deny.Reason, ask.Reason, allow.Reason)
	}
}

func TestAskReasonNotesBlockOnPromptlessAgents(t *testing.T) {
	evals := []gate.Evaluation{{
		Spec:      parse.Spec{Ref: "npm:x"},
		Status:    gate.StatusReview,
		DecidedBy: "freshness",
	}}
	// Claude/Cursor prompt natively — no "blocked" note.
	for _, p := range []hookshot.Platform{hookshot.PlatformClaude, hookshot.PlatformCursor} {
		if s := askReason(evals, p); strings.Contains(s, "blocked instead") {
			t.Errorf("%s ask reason should not carry the blocked note: %q", p, s)
		}
	}
	// Codex/Droid/Cascade can't prompt — the ask is enforced as a block, so say so.
	for _, p := range []hookshot.Platform{hookshot.PlatformCodex, hookshot.PlatformDroid, hookshot.PlatformCascade} {
		if s := askReason(evals, p); !strings.Contains(s, "blocked instead") {
			t.Errorf("%s ask reason should note it's blocked: %q", p, s)
		}
	}
}
