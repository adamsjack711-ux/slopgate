package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// mustAgent fetches a wiring spec by name or fails the test.
func mustAgent(t *testing.T, name string) agentSpec {
	t.Helper()
	a, ok := agentByName(name)
	if !ok {
		t.Fatalf("no agent %q in table", name)
	}
	return a
}

// claudeHookCommands returns every command string under the claude-shape event
// for the given agent, flattened across all matcher blocks.
func claudeHookCommands(root map[string]any, event string) []string {
	var cmds []string
	hooks, _ := root["hooks"].(map[string]any)
	for _, blk := range asArray(hooks[event]) {
		block, _ := blk.(map[string]any)
		for _, h := range asArray(block["hooks"]) {
			hm, _ := h.(map[string]any)
			if c, ok := hm["command"].(string); ok {
				cmds = append(cmds, c)
			}
		}
	}
	return cmds
}

func TestMergeClaudeIntoEmpty(t *testing.T) {
	a := mustAgent(t, "claude")
	root := map[string]any{}
	if got := mergeInto(root, a, "/bin/slopgate claude-pre-tool-use"); got != "added" {
		t.Fatalf("first merge = %q, want added", got)
	}
	cmds := claudeHookCommands(root, a.event)
	if !reflect.DeepEqual(cmds, []string{"/bin/slopgate claude-pre-tool-use"}) {
		t.Fatalf("commands = %v", cmds)
	}
	// The appended block carries the agent's matcher.
	hooks := root["hooks"].(map[string]any)
	block := asArray(hooks[a.event])[0].(map[string]any)
	if block["matcher"] != "Bash" {
		t.Fatalf("matcher = %v, want Bash", block["matcher"])
	}
}

func TestMergeClaudePreservesForeignKeysAndHooks(t *testing.T) {
	a := mustAgent(t, "claude")
	root := map[string]any{
		"model": "opus",
		"hooks": map[string]any{
			"PreToolUse": []any{
				map[string]any{"matcher": "Write", "hooks": []any{
					map[string]any{"type": "command", "command": "/other/hook"},
				}},
			},
			"Stop": []any{
				map[string]any{"hooks": []any{
					map[string]any{"type": "command", "command": "/stop/hook"},
				}},
			},
		},
	}
	mergeInto(root, a, "/bin/slopgate claude-pre-tool-use")

	if root["model"] != "opus" {
		t.Fatal("top-level foreign key dropped")
	}
	if _, ok := root["hooks"].(map[string]any)["Stop"]; !ok {
		t.Fatal("Stop event dropped")
	}
	cmds := claudeHookCommands(root, a.event)
	// Foreign PreToolUse hook survives; slopgate appended.
	if len(cmds) != 2 || cmds[0] != "/other/hook" || !strings.HasSuffix(cmds[1], "claude-pre-tool-use") {
		t.Fatalf("PreToolUse commands = %v", cmds)
	}
}

func TestMergeClaudeIdempotentAndUpdate(t *testing.T) {
	a := mustAgent(t, "claude")
	root := map[string]any{}
	mergeInto(root, a, "/bin/slopgate claude-pre-tool-use")

	// Same command again → unchanged, still exactly one entry.
	if got := mergeInto(root, a, "/bin/slopgate claude-pre-tool-use"); got != "unchanged" {
		t.Fatalf("re-merge = %q, want unchanged", got)
	}
	if cmds := claudeHookCommands(root, a.event); len(cmds) != 1 {
		t.Fatalf("idempotent merge duplicated: %v", cmds)
	}

	// A new path → updated in place, not appended.
	if got := mergeInto(root, a, "/new/slopgate claude-pre-tool-use"); got != "updated" {
		t.Fatalf("path change = %q, want updated", got)
	}
	cmds := claudeHookCommands(root, a.event)
	if !reflect.DeepEqual(cmds, []string{"/new/slopgate claude-pre-tool-use"}) {
		t.Fatalf("update should replace in place, got %v", cmds)
	}
}

func TestMergeDoesNotClobberForeignHookOnSameEvent(t *testing.T) {
	a := mustAgent(t, "claude")
	// A different hookshot-based tool that also registers claude-pre-tool-use
	// but is NOT slopgate must be left untouched.
	root := map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []any{
				map[string]any{"matcher": "Bash", "hooks": []any{
					map[string]any{"type": "command", "command": "/opt/pkgxray-guard claude-pre-tool-use"},
				}},
			},
		},
	}
	if got := mergeInto(root, a, "/bin/slopgate claude-pre-tool-use"); got != "added" {
		t.Fatalf("merge = %q, want added (foreign hook is not ours)", got)
	}
	cmds := claudeHookCommands(root, a.event)
	if len(cmds) != 2 {
		t.Fatalf("foreign hook was clobbered: %v", cmds)
	}
}

func TestMergeCursorShape(t *testing.T) {
	a := mustAgent(t, "cursor")
	root := map[string]any{}
	if got := mergeInto(root, a, "/bin/slopgate cursor-before-shell"); got != "added" {
		t.Fatalf("merge = %q, want added", got)
	}
	if root["version"] != 1 {
		t.Fatalf("version = %v, want 1", root["version"])
	}
	hooks := root["hooks"].(map[string]any)
	arr := asArray(hooks["beforeShellExecution"])
	if len(arr) != 1 {
		t.Fatalf("entries = %d, want 1", len(arr))
	}
	entry := arr[0].(map[string]any)
	if entry["command"] != "/bin/slopgate cursor-before-shell" {
		t.Fatalf("command = %v", entry["command"])
	}
	// Flat shape carries no "type" field.
	if _, ok := entry["type"]; ok {
		t.Fatal("cursor entry should not have a type field")
	}

	// Idempotent, and update-in-place on a new path.
	if got := mergeInto(root, a, "/bin/slopgate cursor-before-shell"); got != "unchanged" {
		t.Fatalf("re-merge = %q, want unchanged", got)
	}
	if got := mergeInto(root, a, "/new/slopgate cursor-before-shell"); got != "updated" {
		t.Fatalf("path change = %q, want updated", got)
	}
	if arr := asArray(root["hooks"].(map[string]any)["beforeShellExecution"]); len(arr) != 1 {
		t.Fatalf("cursor update duplicated: %d entries", len(arr))
	}
}

func TestCascadeHasNoVersionField(t *testing.T) {
	a := mustAgent(t, "cascade")
	root := map[string]any{}
	mergeInto(root, a, "/bin/slopgate cascade-pre-run-command")
	if _, ok := root["version"]; ok {
		t.Fatal("cascade must not set a version field")
	}
}

func TestWireFileCreatesUpdatesAndBacksUp(t *testing.T) {
	a := mustAgent(t, "claude")
	path := filepath.Join(t.TempDir(), "nested", "settings.json") // parent dirs missing
	cmd := "/bin/slopgate claude-pre-tool-use"

	// First write creates the file (and its parent) — no backup, nothing existed.
	if status, err := wireFile(path, a, cmd); err != nil || status != "added" {
		t.Fatalf("first wire = %q, %v; want added", status, err)
	}
	if _, err := os.Stat(path + ".slopgate.bak"); !os.IsNotExist(err) {
		t.Fatal("no backup should exist when the file was created fresh")
	}

	// Re-wire with a new path → updated + a backup of the prior file.
	if status, err := wireFile(path, a, "/new/slopgate claude-pre-tool-use"); err != nil || status != "updated" {
		t.Fatalf("second wire = %q, %v; want updated", status, err)
	}
	if _, err := os.Stat(path + ".slopgate.bak"); err != nil {
		t.Fatalf("backup missing after overwrite: %v", err)
	}

	// The written file is valid JSON with exactly our entry.
	data, _ := os.ReadFile(path)
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("written file is not valid JSON: %v", err)
	}
	if cmds := claudeHookCommands(root, a.event); !reflect.DeepEqual(cmds, []string{"/new/slopgate claude-pre-tool-use"}) {
		t.Fatalf("written commands = %v", cmds)
	}

	// Third wire, same path → unchanged, no write needed.
	if status, err := wireFile(path, a, "/new/slopgate claude-pre-tool-use"); err != nil || status != "unchanged" {
		t.Fatalf("third wire = %q, %v; want unchanged", status, err)
	}
}

func TestWireFileRejectsMalformedJSON(t *testing.T) {
	a := mustAgent(t, "claude")
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wireFile(path, a, "/bin/slopgate claude-pre-tool-use"); err == nil {
		t.Fatal("malformed existing settings must be an error, not a clobber")
	}
	// The bad file is left exactly as it was.
	if data, _ := os.ReadFile(path); string(data) != "{not json" {
		t.Fatalf("malformed file was modified: %q", data)
	}
}

func TestRenderSnippetMatchesMerge(t *testing.T) {
	for _, name := range []string{"claude", "codex", "cursor", "droid", "cascade"} {
		a := mustAgent(t, name)
		cmd := "/bin/slopgate " + a.hookCmd
		snippet := renderSnippet(a, cmd)

		var got map[string]any
		if err := json.Unmarshal([]byte(snippet), &got); err != nil {
			t.Fatalf("%s snippet is not valid JSON: %v", name, err)
		}
		want := map[string]any{}
		mergeInto(want, a, cmd)
		// Round-trip want through JSON so number types match the unmarshaled snippet.
		var wantJSON map[string]any
		b, _ := json.Marshal(want)
		json.Unmarshal(b, &wantJSON)
		if !reflect.DeepEqual(got, wantJSON) {
			t.Fatalf("%s snippet != merge output\n got: %v\nwant: %v", name, got, wantJSON)
		}
	}
}

func TestIsSlopgateCmd(t *testing.T) {
	cases := []struct {
		name         string
		cmd, hookCmd string
		want         bool
	}{
		// New marked form is PATH-INDEPENDENT: moved, renamed, or a pnpm/Nix
		// content-addressed blob all still recognized as ours.
		{"marked plain", "/bin/slopgate claude-pre-tool-use # slopgate-managed", "claude-pre-tool-use", true},
		{"marked pnpm blob", "/Users/x/Library/pnpm/store/v3/files/00/deadbeef claude-pre-tool-use # slopgate-managed", "claude-pre-tool-use", true},
		{"marked renamed", "/usr/local/bin/pkg-gate claude-pre-tool-use # slopgate-managed", "claude-pre-tool-use", true},
		{"marked quoted-space path", `"/My Apps/slopgate" claude-pre-tool-use # slopgate-managed`, "claude-pre-tool-use", true},
		// Legacy unmarked form — identified by the program basename.
		{"legacy basename", "/bin/slopgate claude-pre-tool-use", "claude-pre-tool-use", true},
		{"legacy quoted basename", `"/My Apps/slopgate" claude-pre-tool-use`, "claude-pre-tool-use", true},
		// Foreign hooks — never ours.
		{"foreign pkgxray", "/opt/pkgxray-guard claude-pre-tool-use", "claude-pre-tool-use", false},
		{"foreign under slopgate dir", "/opt/slopgate-tools/scanner claude-pre-tool-use", "claude-pre-tool-use", false}, // substring, not basename
		{"wrong hook name", "/bin/slopgate cursor-before-shell", "claude-pre-tool-use", false},
		{"empty", "", "claude-pre-tool-use", false},
		{"no hook arg", "/bin/slopgate", "claude-pre-tool-use", false},
		// Legacy renamed (no marker) is indistinguishable from a third-party tool
		// → treated as foreign (safe: appends, never rewrites someone else's hook).
		{"legacy renamed unmarked", "/usr/local/bin/pkg-gate claude-pre-tool-use", "claude-pre-tool-use", false},
	}
	for _, c := range cases {
		if got := isSlopgateCmd(c.cmd, c.hookCmd); got != c.want {
			t.Errorf("%s: isSlopgateCmd(%q, %q) = %v, want %v", c.name, c.cmd, c.hookCmd, got, c.want)
		}
	}
}

func TestMergeIdempotentAcrossBinaryMove(t *testing.T) {
	a := mustAgent(t, "claude")
	root := map[string]any{}
	// Wired the normal way (command carries the managed marker).
	mergeInto(root, a, hookCommandString("/old/prefix/slopgate", a.hookCmd))

	// The binary now resolves to a content-addressed path with no "slopgate" in
	// it — the case that defeats any path-substring/basename identity. Re-wiring
	// must UPDATE the existing entry, not append a second one.
	moved := hookCommandString("/Users/x/Library/pnpm/store/v3/files/00/deadbeef", a.hookCmd)
	if got := mergeInto(root, a, moved); got != "updated" {
		t.Fatalf("moved-binary re-wire = %q, want updated (marker must match across paths)", got)
	}
	if cmds := claudeHookCommands(root, a.event); len(cmds) != 1 || cmds[0] != moved {
		t.Fatalf("expected a single updated entry, got %v", cmds)
	}
}

func TestFreshCommandIsSelfRecognizedRegardlessOfPath(t *testing.T) {
	// A command built for an arbitrary (non-"slopgate") path must be recognized
	// as ours on the next run — the core idempotency guarantee.
	for _, hookCmd := range []string{"claude-pre-tool-use", "cursor-before-shell", "cascade-pre-run-command"} {
		cmd := hookCommandString("/nix/store/abcd-generic-name", hookCmd)
		if !isSlopgateCmd(cmd, hookCmd) {
			t.Errorf("freshly built %q not recognized as slopgate's: %q", hookCmd, cmd)
		}
	}
}

func TestSelectAgents(t *testing.T) {
	all, err := selectAgents("all")
	if err != nil || len(all) != len(initAgents) {
		t.Fatalf("selectAgents(all) = %d, %v", len(all), err)
	}
	one, err := selectAgents("droid")
	if err != nil || len(one) != 1 || one[0].name != "droid" {
		t.Fatalf("selectAgents(droid) = %v, %v", one, err)
	}
	if _, err := selectAgents("emacs"); err == nil {
		t.Fatal("unknown agent should error")
	}
}

func TestMergeReconcilesStaleMatcher(t *testing.T) {
	a := mustAgent(t, "codex") // current spec matcher: Bash|apply_patch|mcp__.*
	// A prior slopgate entry wired under a stale, too-narrow matcher.
	staleCmd := hookCommandString("/bin/slopgate", a.hookCmd)
	root := map[string]any{
		"hooks": map[string]any{
			a.event: []any{
				map[string]any{"matcher": "Bash", "hooks": []any{
					map[string]any{"type": "command", "command": staleCmd},
				}},
			},
		},
	}
	// The command is unchanged but the matcher is stale → reconciled → "updated".
	if got := mergeInto(root, a, staleCmd); got != "updated" {
		t.Fatalf("stale-matcher merge = %q, want updated", got)
	}
	block := asArray(root["hooks"].(map[string]any)[a.event])[0].(map[string]any)
	if block["matcher"] != a.matcher {
		t.Fatalf("matcher = %v, want %q (should widen to current spec)", block["matcher"], a.matcher)
	}
	// Now fully in sync → a re-run is a no-op.
	if got := mergeInto(root, a, staleCmd); got != "unchanged" {
		t.Fatalf("re-merge = %q, want unchanged", got)
	}
}

func TestExpandHome(t *testing.T) {
	// A non-tilde path passes through unchanged.
	if got, err := expandHome("/etc/x/settings.json"); err != nil || got != "/etc/x/settings.json" {
		t.Fatalf("absolute path: got %q, %v", got, err)
	}
	// With HOME set, "~" expands.
	t.Setenv("HOME", "/home/tester")
	got, err := expandHome("~/.claude/settings.json")
	if err != nil || got != filepath.Join("/home/tester", ".claude/settings.json") {
		t.Fatalf("expansion: got %q, %v", got, err)
	}
	// With HOME unset it errors, rather than returning a literal "~/..." path
	// that would be created under the CWD.
	t.Setenv("HOME", "")
	if _, err := expandHome("~/.claude/settings.json"); err == nil {
		t.Fatal("HOME unset must error, not return a literal ~ path")
	}
}

func TestCodexHasEnablementNote(t *testing.T) {
	codex := mustAgent(t, "codex")
	if !strings.Contains(codex.note, "features].hooks") {
		t.Fatalf("codex note should mention the hooks feature flag: %q", codex.note)
	}
	// Only Codex needs an out-of-file enablement step; the others carry no note.
	for _, a := range initAgents {
		if a.name != "codex" && a.note != "" {
			t.Errorf("%s unexpectedly has a note: %q", a.name, a.note)
		}
	}
}

func TestInitHelpExitsZeroBadFlagExitsTwo(t *testing.T) {
	// runInit builds a FlagSet with SetOutput(os.Stderr) and prints usage on
	// -h and on a bad flag; silence that so the test output stays clean. Both
	// paths return before resolveSelf/any filesystem touch, so this is hermetic.
	orig := os.Stderr
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = devnull
	defer func() { os.Stderr = orig; devnull.Close() }()

	for _, arg := range []string{"-h", "--help"} {
		if code := runInit([]string{arg}); code != 0 {
			t.Errorf("runInit(%q) = %d, want 0 (help is not an error)", arg, code)
		}
	}
	if code := runInit([]string{"--nonesuch"}); code != 2 {
		t.Errorf("runInit(--nonesuch) = %d, want 2 (bad flag is a usage error)", code)
	}
}

func TestHookCommandStringQuotesSpaces(t *testing.T) {
	if got := hookCommandString("/bin/slopgate", "claude-pre-tool-use"); got != "/bin/slopgate claude-pre-tool-use "+managedMarker {
		t.Fatalf("got %q", got)
	}
	got := hookCommandString("/My Apps/slopgate", "claude-pre-tool-use")
	if !strings.HasPrefix(got, `"/My Apps/slopgate" claude-pre-tool-use`) || !strings.HasSuffix(got, managedMarker) {
		t.Fatalf("space path not quoted or marker missing: %q", got)
	}
}
