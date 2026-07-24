// Package manifest reads the direct dependency names a bare `npm install` /
// `npm ci` would fetch, so those manifest-driven installs can be gated by name
// instead of waved through.
//
// It reads only package.json — the direct dependencies an agent could have
// hallucinated into the manifest — not the lockfile's full transitive closure.
// A hallucinated package is something the agent writes as a direct dependency;
// transitive deps aren't under its control, so scanning them would add cost and
// noise without adding protection.
package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Deps returns the registry dependency names declared in <dir>/package.json,
// across dependencies, devDependencies, optionalDependencies, and
// peerDependencies.
//
// ok is false when the manifest can't be read or parsed, so the caller can fall
// back to asking rather than assume "no dependencies". ok is true with an empty
// slice when the manifest exists but declares no registry dependencies — a real
// "nothing to vet" that should allow.
//
// Non-registry dependencies (git / file / link / workspace / url / npm-alias
// specs) are skipped: their name key isn't necessarily a registry name, so
// checking it for existence would false-deny a legitimate non-registry
// dependency (e.g. a `github:org/repo` or `file:../pkg` entry).
func Deps(dir string) (names []string, ok bool) {
	if dir == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil, false
	}
	var pkg struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, false
	}

	seen := make(map[string]bool)
	for _, group := range []map[string]string{
		pkg.Dependencies, pkg.DevDependencies,
		pkg.OptionalDependencies, pkg.PeerDependencies,
	} {
		for name, version := range group {
			if name == "" || seen[name] || !isRegistryDepValue(version) {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names) // deterministic order for stable evidence and tests
	return names, true
}

// isRegistryDepValue reports whether a package.json version value denotes a
// package fetched from the npm registry (a semver range or dist-tag), as
// opposed to a git / file / link / workspace / url / alias source, whose name
// key is not a registry lookup key.
func isRegistryDepValue(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return true // an empty value behaves like "*": latest from the registry
	}
	// URLs, "user/repo" github shorthand, and file paths all contain a slash;
	// a plain semver range or dist-tag never does.
	if strings.Contains(v, "://") || strings.Contains(v, "/") {
		return false
	}
	for _, p := range []string{
		"file:", "link:", "workspace:", "portal:",
		"git:", "git+", "github:", "gitlab:", "bitbucket:", "npm:",
	} {
		if strings.HasPrefix(v, p) {
			return false
		}
	}
	return true
}
