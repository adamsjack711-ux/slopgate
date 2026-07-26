package main

// `slopgate init` wires the slopgate hook into an AI coding agent's settings
// file. It resolves slopgate's OWN absolute path (os.Executable) so the hook
// keeps working regardless of where the binary lives — no hand-pasted path to
// go stale. The merge is idempotent (re-running updates the path in place
// rather than duplicating), preserves every other key in the settings file,
// backs the original up to <file>.slopgate.bak, and writes atomically.
//
//	slopgate init                 wire Claude Code (~/.claude/settings.json)
//	slopgate init --agent codex   wire OpenAI Codex instead
//	slopgate init --agent all     wire every supported agent
//	slopgate init --print         print the paste-ready snippet; write nothing

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// shape is the settings-file layout an agent uses. Claude, Codex, and Droid
// share the "matcher + typed hooks[]" layout; Cursor and Cascade use a flat
// "{command}" entry keyed directly by event name.
type shape int

const (
	shapeClaude shape = iota // hooks.<Event>[].{matcher, hooks:[{type,command}]}
	shapeCursor              // hooks.<event>[].{command} (Cursor adds "version":1)
)

// agentSpec describes how to wire one agent. hookCmd is the canonical hookshot
// command name (verified against hookshot's OnBeforeExecution registrations),
// which is also how a prior slopgate entry is recognized on re-run.
type agentSpec struct {
	name        string // CLI key: "claude"
	label       string // human label: "Claude Code"
	hookCmd     string // "claude-pre-tool-use"
	settingsRel string // "~/.claude/settings.json"
	shape       shape
	event       string // "PreToolUse" | "beforeShellExecution" | "pre_run_command"
	matcher     string // claude-shape only; the tool matcher (e.g. "Bash")
	version     int    // cursor-shape: root "version" to set (0 = omit)
	note        string // printed after wiring; a caveat the settings file alone can't satisfy
}

// codexNote flags that writing hooks.json only takes effect while Codex's `hooks`
// feature is on — the one enablement step outside the file slopgate writes.
const codexNote = "Codex runs hooks only while its `hooks` feature is enabled (on by default). " +
	"If yours are off, set `[features].hooks = true` in ~/.codex/config.toml."

// initAgents is the wiring table. Order is the order `--agent all` writes in.
var initAgents = []agentSpec{
	{"claude", "Claude Code", "claude-pre-tool-use", "~/.claude/settings.json", shapeClaude, "PreToolUse", "Bash", 0, ""},
	{"codex", "OpenAI Codex", "codex-pre-tool-use", "~/.codex/hooks.json", shapeClaude, "PreToolUse", "Bash|apply_patch|mcp__.*", 0, codexNote},
	{"cursor", "Cursor", "cursor-before-shell", "~/.cursor/hooks.json", shapeCursor, "beforeShellExecution", "", 1, ""},
	{"droid", "Factory Droid", "droid-pre-tool-use", "~/.factory/settings.json", shapeClaude, "PreToolUse", "*", 0, ""},
	{"cascade", "Windsurf Cascade", "cascade-pre-run-command", "~/.codeium/windsurf/hooks.json", shapeCursor, "pre_run_command", "", 0, ""},
}

func agentByName(name string) (agentSpec, bool) {
	for _, a := range initAgents {
		if a.name == name {
			return a, true
		}
	}
	return agentSpec{}, false
}

// runInit parses `init` flags, resolves slopgate's own path, and wires (or
// prints the wiring for) the selected agent(s). Returns a process exit code.
func runInit(args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	agentFlag := fs.String("agent", "claude", "agent to wire: claude|codex|cursor|droid|cascade|all")
	printOnly := fs.Bool("print", false, "print the paste-ready snippet and target path; write nothing")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: slopgate init [--agent claude|codex|cursor|droid|cascade|all] [--print]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		// `-h`/`--help` is an explicit request, not a usage error: flag has
		// already printed the usage, so exit 0 rather than the error code 2.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	targets, err := selectAgents(*agentFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "slopgate init: "+err.Error())
		return 2
	}

	self, err := resolveSelf()
	if err != nil {
		fmt.Fprintln(os.Stderr, "slopgate init: cannot resolve slopgate's own path: "+err.Error())
		return 1
	}

	rc := 0
	for _, a := range targets {
		command := hookCommandString(self, a.hookCmd)
		path, err := expandHome(a.settingsRel)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %v\n", a.label, err)
			rc = 1
			continue
		}
		if *printOnly {
			fmt.Printf("# %s — merge into %s\n%s\n", a.label, path, renderSnippet(a, command))
			if a.note != "" {
				fmt.Printf("# note: %s\n", a.note)
			}
			fmt.Println()
			continue
		}
		status, err := wireFile(path, a, command)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s → %s: %v\n", a.label, path, err)
			rc = 1
			continue
		}
		fmt.Printf("✓ %s → %s (%s)\n", a.label, path, status)
		if a.note != "" {
			fmt.Printf("  note: %s\n", a.note)
		}
	}
	if !*printOnly && rc == 0 {
		fmt.Println("\nRun `slopgate preflight` to confirm the gate is ready.")
	}
	return rc
}

// selectAgents resolves the --agent value to the agents to wire. "all" expands
// to the full table in declaration order.
func selectAgents(name string) ([]agentSpec, error) {
	if name == "all" {
		return initAgents, nil
	}
	a, ok := agentByName(name)
	if !ok {
		return nil, fmt.Errorf("unknown agent %q (want: claude, codex, cursor, droid, cascade, or all)", name)
	}
	return []agentSpec{a}, nil
}

// resolveSelf returns the absolute, symlink-resolved path to the running
// slopgate binary, so the wired command survives the binary being invoked via
// a symlink (e.g. an npm shim or ~/.local/bin).
func resolveSelf() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

// expandHome replaces a leading "~" with the user's home directory. If the home
// directory can't be resolved (e.g. $HOME unset under cron / `env -i`) it
// returns an error rather than the literal "~/..." path — otherwise the caller
// would create a bogus "~" directory under the CWD and report success while the
// hook was never actually wired.
func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot resolve home directory for %q: %w", p, err)
		}
		return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/")), nil
	}
	return p, nil
}

// managedMarker is a trailing shell comment slopgate appends to every command
// it writes. When the hook runs it is inert — a comment under the shell the
// agents use to execute hook commands, and an unused trailing argument to
// hookshot/main otherwise (both read only os.Args[1]). Its job is IDENTITY: a
// later `init` recognizes its own entry by this marker instead of by the binary
// path, so an install whose path moved, was renamed, or resolves through
// EvalSymlinks to a content-addressed store blob (pnpm, Nix) still updates in
// place rather than appending a duplicate.
const managedMarker = "# slopgate-managed"

// hookCommandString builds the settings "command" value: the resolved binary
// path (quoted if it contains whitespace, so a "~/My Apps/slopgate" still runs)
// followed by the agent's hook command name and the managed marker.
func hookCommandString(self, hookCmd string) string {
	if strings.ContainsAny(self, " \t") {
		self = strconv.Quote(self)
	}
	return self + " " + hookCmd + " " + managedMarker
}

// wireFile reads the agent's settings file (empty if absent), merges the
// slopgate hook idempotently, and writes it back atomically with a backup. It
// returns "added", "updated" (path changed), or "unchanged" (already wired).
func wireFile(path string, a agentSpec, command string) (string, error) {
	root, existed, err := loadSettings(path)
	if err != nil {
		return "", err
	}
	result := mergeInto(root, a, command)
	if result == "unchanged" {
		return "unchanged", nil
	}
	if err := writeSettings(path, root, existed); err != nil {
		return "", err
	}
	return result, nil
}

// loadSettings reads a JSON settings file into a generic tree. A missing file
// yields an empty object (not an error) so init can create it. A present but
// malformed file IS an error — init refuses to overwrite settings it can't
// safely round-trip.
func loadSettings(path string) (root map[string]any, existed bool, err error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return map[string]any{}, true, nil
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, true, fmt.Errorf("existing settings file is not valid JSON (%w); left untouched", err)
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, true, nil
}

// mergeInto adds or updates slopgate's hook in the settings tree and reports
// what it did: "added", "updated", or "unchanged".
func mergeInto(root map[string]any, a agentSpec, command string) string {
	switch a.shape {
	case shapeCursor:
		return mergeCursor(root, a, command)
	default:
		return mergeClaude(root, a, command)
	}
}

// mergeClaude handles the matcher + typed-hooks layout (Claude/Codex/Droid). It
// scans every existing block under the event for a slopgate-owned hook entry;
// if found it reconciles both that entry's command AND its enclosing block's
// matcher to the current spec (in place, by map reference), otherwise it appends
// a fresh matcher block.
//
// The matcher is reconciled, not left as-found: an entry wired by an older
// slopgate (or hand-narrowed) could carry a matcher that no longer covers the
// tools an install can arrive through — e.g. a stale "Bash" on Codex misses
// apply_patch / mcp__* — silently shrinking the gate. slopgate owns its matcher.
func mergeClaude(root map[string]any, a agentSpec, command string) string {
	hooks := ensureMap(root, "hooks")
	arr := asArray(hooks[a.event])
	for _, blk := range arr {
		block, ok := blk.(map[string]any)
		if !ok {
			continue
		}
		for _, h := range asArray(block["hooks"]) {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			if cmd, _ := hm["command"].(string); isSlopgateCmd(cmd, a.hookCmd) {
				changed := false
				if cmd != command {
					hm["command"] = command
					changed = true
				}
				if block["matcher"] != a.matcher {
					block["matcher"] = a.matcher
					changed = true
				}
				if changed {
					return "updated"
				}
				return "unchanged"
			}
		}
	}
	block := map[string]any{
		"matcher": a.matcher,
		"hooks":   []any{map[string]any{"type": "command", "command": command}},
	}
	hooks[a.event] = append(arr, block)
	return "added"
}

// mergeCursor handles the flat "{command}" layout (Cursor/Cascade), setting the
// root "version" field where the agent requires one.
func mergeCursor(root map[string]any, a agentSpec, command string) string {
	if a.version != 0 {
		if _, ok := root["version"]; !ok {
			root["version"] = a.version
		}
	}
	hooks := ensureMap(root, "hooks")
	arr := asArray(hooks[a.event])
	for _, e := range arr {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if cmd, _ := em["command"].(string); isSlopgateCmd(cmd, a.hookCmd) {
			if cmd == command {
				return "unchanged"
			}
			em["command"] = command
			return "updated"
		}
	}
	hooks[a.event] = append(arr, map[string]any{"command": command})
	return "added"
}

// isSlopgateCmd reports whether an existing settings command string is a prior
// slopgate wiring for this agent. Two forms are recognized:
//
//   - New form: the command carries our managed marker (see managedMarker). This
//     is PATH-INDEPENDENT, so an entry whose binary later moved, was renamed, or
//     resolves to a content-addressed store path (pnpm/Nix) is still recognized
//     and updated in place — never duplicated. A foreign hook can't have our
//     marker, so it's never clobbered.
//   - Legacy form: entries written before the marker existed. Identified by the
//     program's BASENAME being "slopgate", so an upgrade re-run updates the old
//     entry in place (rewriting it WITH the marker) instead of duplicating. A
//     legacy entry whose basename isn't "slopgate" (a rename, or a resolved
//     blob path) can't be told apart from a third-party tool, so it's treated as
//     foreign — the safe failure (append, never rewrite someone else's hook).
//
// In both forms the last field of the actual command (the shell comment
// stripped) must be exactly the agent's hook command name.
func isSlopgateCmd(cmd, hookCmd string) bool {
	// Split off a trailing shell comment (where the managed marker lives) before
	// inspecting the executable fields.
	code := cmd
	marked := false
	if i := strings.IndexByte(cmd, '#'); i >= 0 {
		marked = strings.Contains(cmd[i:], "slopgate-managed")
		code = cmd[:i]
	}
	code = strings.TrimSpace(code)
	fields := strings.Fields(code)
	if len(fields) < 2 || fields[len(fields)-1] != hookCmd {
		return false
	}
	if marked {
		return true // explicit slopgate marker — path-independent
	}
	// Legacy: identify by the program's basename. hookCommandString double-quotes
	// a program path containing whitespace; undo that so Base sees the real path.
	prog := strings.TrimSpace(strings.TrimSuffix(code, hookCmd))
	if unq, err := strconv.Unquote(prog); err == nil {
		prog = unq
	}
	base := filepath.Base(prog)
	return base == "slopgate" || base == "slopgate.exe"
}

// ensureMap returns parent[key] as a map, creating and storing an empty one if
// absent or the wrong type. The returned map is the one stored in parent, so
// callers mutate it by reference.
func ensureMap(parent map[string]any, key string) map[string]any {
	if m, ok := parent[key].(map[string]any); ok {
		return m
	}
	m := map[string]any{}
	parent[key] = m
	return m
}

// asArray coerces a value to []any, returning an empty slice for nil or a
// non-array (which the caller then overwrites by reassigning into its parent).
func asArray(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{}
}

// renderSnippet returns the minimal paste-ready settings document for an agent,
// built by the same merge path so it always matches what wireFile writes.
func renderSnippet(a agentSpec, command string) string {
	root := map[string]any{}
	mergeInto(root, a, command)
	out, _ := json.MarshalIndent(root, "", "  ")
	return string(out)
}

// writeSettings backs up an existing file to <path>.slopgate.bak, then writes
// the tree atomically (temp file in the same directory, fsync-free rename).
func writeSettings(path string, root map[string]any, existed bool) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')

	if existed {
		if orig, err := os.ReadFile(path); err == nil {
			if err := os.WriteFile(path+".slopgate.bak", orig, 0o644); err != nil {
				return fmt.Errorf("could not write backup: %w", err)
			}
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".slopgate-init-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
