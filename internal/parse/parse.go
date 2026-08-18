// Package parse turns an AI agent's shell command into the set of npm packages
// it would fetch from the registry.
//
// v1 recognizes the npm client only: `npm install|i|add <pkg>` (and npm's
// short aliases) plus the `npx <pkg>` / `npm exec <pkg>` runners. pnpm, yarn,
// bun, and pip are deliberately out of scope for v1 and left as extension
// seams (see parseSegment) — every downstream check operates on the npm
// registry regardless of client, so adding a client is a parser-only change.
//
// It is conservative: unrecognized shapes and non-registry tokens (local
// paths, file:/link:/workspace: specs, git/tarball/HTTP URLs) yield nothing
// rather than a wrong reference.
package parse

import (
	"path"
	"strings"
)

// Spec is one npm package a command would install or run.
type Spec struct {
	Name    string `json:"name"`    // bare npm name, scope preserved: "express", "@scope/pkg"
	Version string `json:"version"` // requested version/range, or "" when unpinned
	Ref     string `json:"ref"`     // pkgxray reference: "npm:<name>" or "npm:<name>@<version>"
	Raw     string `json:"raw"`     // original token, for messages
	Runner  bool   `json:"runner"`  // true for npx / npm exec — runs package code immediately

	// Manifest marks a bare `npm install` / `npm ci`: no package is named on the
	// command line, so the packages come from package.json. It carries no Name;
	// the caller expands it against the manifest (or asks) rather than checking a
	// single package. See internal/manifest and the gate's manifest handling.
	Manifest bool `json:"manifest,omitempty"`
}

// ParseInstalls extracts the npm package specs a shell command would fetch.
func ParseInstalls(command string) []Spec {
	var out []Spec
	for _, seg := range splitSegments(stripHeredocs(command)) {
		out = append(out, parseSegment(seg)...)
	}
	return dedupe(out)
}

// BareName builds a Spec for a package name given directly (no surrounding
// command), used by the `check` CLI so `slopgate check express` works.
func BareName(tok string) (Spec, bool) {
	if !isRegistrySpec(tok) {
		return Spec{}, false
	}
	return makeSpec(tok, false), true
}

// stripHeredocs removes here-document bodies from a command line. A heredoc
// body is data the command receives on stdin, not a command the shell runs, so
// parsing it produces packages that were never going to be fetched: writing a
// README or a test fixture that merely quotes an install command is enough to
// trip the gate on whatever the quoted text happens to contain.
//
// The scan is deliberately literal — it looks for the redirection, takes the
// delimiter word that follows, and drops lines until that word appears alone.
// An unterminated body is dropped to the end of the input, which is what the
// shell does with one too.
func stripHeredocs(command string) string {
	lines := strings.Split(command, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		out = append(out, lines[i])
		delim, ok := heredocDelimiter(lines[i])
		if !ok {
			continue
		}
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != delim {
			i++
		}
		i++ // consume the closing delimiter line as well
	}
	return strings.Join(out, "\n")
}

// heredocDelimiter returns the delimiter word of the last here-document opened
// on a line. Quotes around the word (<<'EOF') and the leading-tab form (<<-EOF)
// are accepted; << followed by anything that is not a word — the << operator
// used arithmetically, or a <<< here-string — is not a heredoc.
func heredocDelimiter(line string) (string, bool) {
	delim, found := "", false
	for i := 0; i+1 < len(line); i++ {
		if line[i] != '<' || line[i+1] != '<' {
			continue
		}
		// Skip the interior of a longer run of <, so the last two characters
		// of a <<< here-string are not mistaken for a heredoc open.
		if i > 0 && line[i-1] == '<' {
			continue
		}
		rest := line[i+2:]
		if strings.HasPrefix(rest, "<") { // <<< here-string: a single line
			continue
		}
		rest = strings.TrimPrefix(rest, "-")
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			continue
		}
		word := rest
		if q := rest[0]; q == '\'' || q == '"' {
			end := strings.IndexByte(rest[1:], q)
			if end < 0 {
				continue
			}
			word = rest[1 : 1+end]
		} else {
			fields := strings.FieldsFunc(rest, func(r rune) bool {
				return r == ' ' || r == '\t' || r == '|' || r == ';' || r == '&' || r == '>' || r == '<'
			})
			if len(fields) == 0 { // << with no word after it: not a heredoc
				continue
			}
			word = fields[0]
		}
		if word != "" {
			delim, found = word, true
		}
	}
	return delim, found
}

// splitSegments breaks a command line into independently-executed pieces on
// newlines and the shell operators && || ; | and a lone & (backgrounding).
//
// The & cases need care, because & also appears inside redirections: `&>file`
// redirects both streams and `2>&1` duplicates a descriptor. Splitting those
// would tear a redirection in half and leave its tail looking like an argument.
func splitSegments(command string) []string {
	var segs []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	rs := []rune(command)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\n' || r == ';':
			flush()
		case r == '|':
			if i+1 < len(rs) && rs[i+1] == '|' {
				i++
			}
			flush()
		case r == '&':
			switch {
			case i+1 < len(rs) && rs[i+1] == '&': // && — a separator
				i++
				flush()
			case i+1 < len(rs) && rs[i+1] == '>': // &>file — a redirection
				cur.WriteRune(r)
			case lastNonSpace(cur.String()) == '>': // 2>&1 — an fd duplication
				cur.WriteRune(r)
			default: // a lone & backgrounds the command before it
				flush()
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return segs
}

// lastNonSpace returns the final non-whitespace rune of s, or 0 if there is
// none.
func lastNonSpace(s string) rune {
	for i := len(s) - 1; i >= 0; i-- {
		if r := rune(s[i]); r != ' ' && r != '\t' {
			return r
		}
	}
	return 0
}

func parseSegment(seg string) []Spec {
	// Strip leading env-var assignments and command wrappers so the real
	// command surfaces: `NODE_ENV=prod npm i x` and `sudo npm i x` are still
	// npm installs, not unrecognized shapes to wave through.
	toks := stripCommandPrefix(stripRedirections(tokenize(seg)))
	if len(toks) == 0 {
		return nil
	}
	switch path.Base(toks[0]) {
	case "npm":
		return parseNpm(toks[1:])
	case "npx":
		return parseRunner(toks[1:])
		// Extension seam: add "pnpm"/"yarn"/"bun" (installers) and their
		// "dlx"/"x"/"pnpx"/"bunx" runners here to widen client coverage in v2.
	}
	return nil
}

// commandWrappers run another command given as their trailing arguments. A
// leading wrapper (and any of its flags) is skipped so the wrapped npm/npx
// command is still recognized. Deliberately conservative: only programs whose
// entire purpose is to exec a following command, so we never misread a real
// argument as the command.
var commandWrappers = map[string]bool{
	"sudo": true, "doas": true, "command": true, "env": true, "exec": true,
	"time": true, "nice": true, "nohup": true, "setsid": true,
	"stdbuf": true, "ionice": true, "proxychains": true, "proxychains4": true,
}

// stripCommandPrefix consumes leading `KEY=VALUE` env-var assignments and known
// command wrappers (with their flags) from the front of a segment's tokens,
// returning the tokens that start the real command. It stops at the first token
// that isn't a prefix element, so `NODE_ENV=prod sudo -E npm i x` resolves to
// `npm i x` while `echo npm i x` is left untouched (echo isn't a wrapper).
//
// A wrapper flag that takes a separate-token value (e.g. `sudo -u root`) is not
// modeled: the value stops the scan, so such a form isn't recognized — the same
// (fail-open) result as before, not a regression.
func stripCommandPrefix(toks []string) []string {
	for len(toks) > 0 {
		switch {
		case isEnvAssignment(toks[0]):
			toks = toks[1:]
		case commandWrappers[path.Base(toks[0])]:
			toks = toks[1:]
			for len(toks) > 0 && isFlag(toks[0]) {
				toks = toks[1:]
			}
		default:
			return toks
		}
	}
	return toks
}

// isEnvAssignment reports whether tok is a shell env-var assignment of the form
// NAME=VALUE, where NAME is a valid shell identifier. This keeps a package spec
// like "express@1=2" or a flag like "-x=y" from being mistaken for one.
func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i, r := range tok[:eq] {
		switch {
		case r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// npm subcommands that add named packages from the registry. Includes npm's
// documented short aliases for `install`.
var installSubcommands = map[string]bool{
	"install": true, "i": true, "add": true,
	"in": true, "ins": true, "inst": true, "instal": true, "isntall": true,
}

// valueFlags take their value as a SEPARATE token, so the token after them is
// a config value and not a package. Without this, `npm i --prefix ~/.local` and
// `npm i --tag latest` read their values as packages ("~/.local" is rejected as
// a path, but "latest" is not), and `npm i -w api express` reports the
// workspace name as a dependency.
//
// The list is deliberate rather than a blanket "skip whatever follows a flag":
// skipping the token after every flag would hide the package in `npm i -g
// express`. A value-taking flag that is missing here keeps the old behavior, so
// add new ones as npm grows them.
var valueFlags = map[string]bool{
	"--prefix": true, "-C": true,
	"--registry": true, "--cache": true,
	"--userconfig": true, "--globalconfig": true,
	"--loglevel": true, "--tag": true,
	"--omit": true, "--include": true,
	"--workspace": true, "-w": true,
	"--before": true, "--script-shell": true, "--shell": true,
	"--install-strategy": true, "--save-prefix": true,
	"--node-options": true, "--auth-type": true,
	"--access": true, "--otp": true, "--depth": true,
	"--user-agent": true, "--fetch-timeout": true,
	"--fetch-retries": true, "--maxsockets": true,
	"--call": true, "-c": true,
}

func parseNpm(args []string) []Spec {
	if len(args) == 0 {
		return nil
	}
	// `npm exec <pkg>` runs a package like npx.
	if args[0] == "exec" {
		return parseRunner(args[1:])
	}
	// `npm ci` installs the whole lockfile; nothing is named on the CLI.
	if args[0] == "ci" {
		return []Spec{manifestSpec("npm ci")}
	}
	if !installSubcommands[args[0]] {
		return nil
	}
	sawPkgToken := false
	var specs []Spec
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if isFlag(tok) {
			if valueFlags[tok] {
				i++ // the next token is this flag's value, not a package
			}
			continue
		}
		sawPkgToken = true // a non-flag argument — a package was named
		if !isRegistrySpec(tok) {
			continue // local path / url / git / workspace spec: out of scope
		}
		specs = append(specs, makeSpec(tok, false))
	}
	// A bare `npm install` / `npm i` (only flags, no package argument) installs
	// the dependencies declared in package.json — which aren't on the command
	// line. Surface it as a manifest install so the gate can read package.json
	// (or ask) instead of silently allowing an agent-edited manifest through.
	if len(specs) == 0 && !sawPkgToken {
		return []Spec{manifestSpec("npm " + args[0])}
	}
	return specs
}

// parseRunner handles `npx <pkg>` / `npm exec <pkg>`. The package is the first
// bare token, or the value of an explicit -p/--package flag.
func parseRunner(args []string) []Spec {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "-p" || tok == "--package" {
			if i+1 < len(args) {
				if !isRegistrySpec(args[i+1]) {
					return nil
				}
				return []Spec{makeSpec(args[i+1], true)}
			}
			continue
		}
		if v, ok := flagValue(tok, "--package"); ok {
			if !isRegistrySpec(v) {
				return nil
			}
			return []Spec{makeSpec(v, true)}
		}
		if isFlag(tok) {
			if valueFlags[tok] {
				i++ // skip this flag's value; the package comes after it
			}
			continue
		}
		if !isRegistrySpec(tok) {
			return nil
		}
		return []Spec{makeSpec(tok, true)}
	}
	return nil
}

func makeSpec(tok string, runner bool) Spec {
	name, version := splitNameVersion(tok)
	ref := "npm:" + name
	if version != "" {
		ref += "@" + version
	}
	return Spec{Name: name, Version: version, Ref: ref, Raw: tok, Runner: runner}
}

// manifestSpec builds the marker for a bare, manifest-driven install. It has no
// Name; Ref/Raw carry the command form ("npm install", "npm ci") for messages
// and dedupe.
func manifestSpec(raw string) Spec {
	return Spec{Ref: raw, Raw: raw, Manifest: true}
}

// splitNameVersion separates "name@version" while preserving a leading scope's
// "@": "@scope/pkg@1.2.3" -> ("@scope/pkg", "1.2.3"); "express@4" ->
// ("express", "4"); "@scope/pkg" -> ("@scope/pkg", "").
func splitNameVersion(tok string) (name, version string) {
	tok = strings.TrimPrefix(tok, "npm:")
	at := strings.LastIndex(tok, "@")
	if at <= 0 { // no version, or a leading-@ scope with no version
		return tok, ""
	}
	return tok[:at], tok[at+1:]
}

// isRegistrySpec rejects tokens that don't name a registry package: local
// paths, file:/link:/workspace: specs, and git/tarball/HTTP URLs. Those are not
// hallucinated registry names, so they're out of scope for the v1 gate.
func isRegistrySpec(tok string) bool {
	if tok == "" || tok == "." || tok == ".." {
		return false
	}
	if strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") ||
		strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "~") {
		return false
	}
	if strings.HasPrefix(tok, "file:") || strings.HasPrefix(tok, "link:") ||
		strings.HasPrefix(tok, "workspace:") {
		return false
	}
	if strings.Contains(tok, "://") || strings.HasPrefix(tok, "git+") ||
		strings.HasPrefix(tok, "git@") {
		return false
	}
	return true
}

func isFlag(tok string) bool { return strings.HasPrefix(tok, "-") }

// flagValue parses --name=value forms; returns (value, true) on a match.
func flagValue(tok, name string) (string, bool) {
	prefix := name + "="
	if strings.HasPrefix(tok, prefix) {
		return strings.TrimPrefix(tok, prefix), true
	}
	return "", false
}

// redirectMarker stands in for a shell redirection operator (> >> < << 2> &>
// >&) in the token stream. A NUL byte cannot appear in a real command-line
// argument, so the marker can never collide with one.
const redirectMarker = "\x00redirect"

// tokenize splits a segment on whitespace, honoring single/double quotes so a
// quoted spec stays intact. Quotes are stripped from the result.
//
// Redirection operators become redirectMarker tokens rather than ordinary
// words, whether or not whitespace separates them from their target. Without
// this, `npm i express > out.txt` reads as three packages — express, ">", and
// "out.txt" — and the last of those is a plausible enough name to look like a
// hallucinated dependency rather than a parser artifact.
func tokenize(seg string) []string {
	var toks []string
	var cur strings.Builder
	var quote rune
	inTok := false
	flush := func() {
		if inTok {
			toks = append(toks, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	rs := []rune(seg)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			inTok = true
		case r == '\'' || r == '"':
			quote = r
			inTok = true
		case r == ' ' || r == '\t':
			flush()
		case r == '>' || r == '<':
			// A bare descriptor number belongs to the operator, not to the word
			// before it: `2>` redirects fd 2, it does not name a package "2".
			if inTok && isAllDigits(cur.String()) {
				cur.Reset()
				inTok = false
			}
			flush()
			// Consume the rest of the operator: >> << >& <&.
			if i+1 < len(rs) && (rs[i+1] == r || rs[i+1] == '&') {
				i++
			}
			toks = append(toks, redirectMarker)
		case r == '&':
			// Only `&>` (and `&>>`) is a redirection here; a lone & has already
			// been consumed as a separator by splitSegments.
			flush()
			if i+1 < len(rs) && rs[i+1] == '>' {
				i++
				if i+1 < len(rs) && rs[i+1] == '>' {
					i++
				}
				toks = append(toks, redirectMarker)
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	flush()
	return toks
}

// stripRedirections drops every redirection operator and the target that
// follows it, leaving only the words that are really arguments to the command.
func stripRedirections(toks []string) []string {
	var out []string
	for i := 0; i < len(toks); i++ {
		if toks[i] == redirectMarker {
			i++ // also skip the redirect target, when one is present
			continue
		}
		out = append(out, toks[i])
	}
	return out
}

// isAllDigits reports whether s is one or more ASCII digits and nothing else.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func dedupe(specs []Spec) []Spec {
	seen := make(map[string]bool, len(specs))
	var out []Spec
	for _, s := range specs {
		if seen[s.Ref] {
			continue
		}
		seen[s.Ref] = true
		out = append(out, s)
	}
	return out
}
