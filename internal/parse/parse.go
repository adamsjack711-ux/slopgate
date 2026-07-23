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
}

// ParseInstalls extracts the npm package specs a shell command would fetch.
func ParseInstalls(command string) []Spec {
	var out []Spec
	for _, seg := range splitSegments(command) {
		out = append(out, parseSegment(seg)...)
	}
	return dedupe(out)
}

// BareName builds a Spec for a package name given directly (no surrounding
// command), used by the `check` CLI so `phantompkg check express` works.
func BareName(tok string) (Spec, bool) {
	if !isRegistrySpec(tok) {
		return Spec{}, false
	}
	return makeSpec(tok, false), true
}

// splitSegments breaks a command line into independently-executed pieces on
// newlines and the shell operators && || ; and |.
func splitSegments(command string) []string {
	replaced := replaceAll(command, []string{"\n", "&&", "||", ";", "|"}, "\x00")
	var segs []string
	for _, s := range strings.Split(replaced, "\x00") {
		if s = strings.TrimSpace(s); s != "" {
			segs = append(segs, s)
		}
	}
	return segs
}

func replaceAll(s string, olds []string, replacement string) string {
	for _, o := range olds {
		s = strings.ReplaceAll(s, o, replacement)
	}
	return s
}

func parseSegment(seg string) []Spec {
	toks := tokenize(seg)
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

// npm subcommands that add named packages from the registry. Includes npm's
// documented short aliases for `install`.
var installSubcommands = map[string]bool{
	"install": true, "i": true, "add": true,
	"in": true, "ins": true, "inst": true, "instal": true, "isntall": true,
}

func parseNpm(args []string) []Spec {
	if len(args) == 0 {
		return nil
	}
	// `npm exec <pkg>` runs a package like npx.
	if args[0] == "exec" {
		return parseRunner(args[1:])
	}
	if !installSubcommands[args[0]] {
		return nil
	}
	var specs []Spec
	for _, tok := range args[1:] {
		if isFlag(tok) || !isRegistrySpec(tok) {
			continue
		}
		specs = append(specs, makeSpec(tok, false))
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

// tokenize splits a segment on whitespace, honoring single/double quotes so a
// quoted spec stays intact. Quotes are stripped from the result.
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
	for _, r := range seg {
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
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	flush()
	return toks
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
