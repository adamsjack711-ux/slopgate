package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writePkg(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDepsCollectsRegistryNames(t *testing.T) {
	dir := writePkg(t, `{
	  "name": "app",
	  "dependencies": {
	    "express": "^4.18.0",
	    "left-pad": "1.3.0",
	    "@scope/pkg": "~2.0.0",
	    "latest-thing": "latest",
	    "star-thing": "*",
	    "empty-thing": ""
	  },
	  "devDependencies": {
	    "typescript": "5.4.0",
	    "express": "^4.18.0"
	  },
	  "optionalDependencies": { "fsevents": "^2.3.0" },
	  "peerDependencies": { "react": ">=18" }
	}`)
	got, ok := Deps(dir)
	if !ok {
		t.Fatal("ok = false, want true for a readable manifest")
	}
	want := []string{
		"@scope/pkg", "empty-thing", "express", "fsevents",
		"latest-thing", "left-pad", "react", "star-thing", "typescript",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Deps = %v, want %v", got, want)
	}
}

func TestDepsSkipsNonRegistrySources(t *testing.T) {
	// git / file / link / workspace / url / npm-alias / github-shorthand deps
	// must be skipped: their name key isn't a registry lookup key, so checking
	// them would false-deny a legitimate dependency.
	dir := writePkg(t, `{
	  "dependencies": {
	    "good": "^1.0.0",
	    "from-git": "git+https://github.com/x/y.git",
	    "from-github": "github:org/repo",
	    "from-shorthand": "user/repo",
	    "from-file": "file:../sibling",
	    "from-link": "link:../pkg",
	    "from-workspace": "workspace:*",
	    "from-url": "https://example.com/pkg.tgz",
	    "from-alias": "npm:other-pkg@1.2.3"
	  }
	}`)
	got, ok := Deps(dir)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if !reflect.DeepEqual(got, []string{"good"}) {
		t.Fatalf("Deps = %v, want [good] (all non-registry sources skipped)", got)
	}
}

func TestDepsMissingManifest(t *testing.T) {
	if names, ok := Deps(t.TempDir()); ok || names != nil {
		t.Fatalf("Deps(no package.json) = (%v, %v), want (nil, false)", names, ok)
	}
	if _, ok := Deps(""); ok {
		t.Fatal("Deps(\"\") ok = true, want false")
	}
}

func TestDepsMalformedManifest(t *testing.T) {
	dir := writePkg(t, `{ this is not json `)
	if _, ok := Deps(dir); ok {
		t.Fatal("Deps(malformed) ok = true, want false so the caller can fall back to ask")
	}
}

func TestDepsEmptyIsKnown(t *testing.T) {
	dir := writePkg(t, `{ "name": "app", "version": "1.0.0" }`)
	names, ok := Deps(dir)
	if !ok {
		t.Fatal("ok = false, want true for a valid manifest with no deps")
	}
	if len(names) != 0 {
		t.Fatalf("Deps = %v, want empty (nothing to install)", names)
	}
}
