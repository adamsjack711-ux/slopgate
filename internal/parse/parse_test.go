package parse

import (
	"reflect"
	"testing"
)

func TestParseNpmInstallForms(t *testing.T) {
	cases := []struct {
		command string
		want    []string // expected refs
	}{
		{"npm install express", []string{"npm:express"}},
		{"npm i express@4.21.0", []string{"npm:express@4.21.0"}},
		{"npm add left-pad", []string{"npm:left-pad"}},
		{"npm install --save-dev typescript eslint", []string{"npm:typescript", "npm:eslint"}},
		{"npm install -g pkgxray", []string{"npm:pkgxray"}},
		{"npm install @scope/pkg", []string{"npm:@scope/pkg"}},
		{"npm i @babel/core@7.24.0", []string{"npm:@babel/core@7.24.0"}},
		// Bare `npm install` (from package.json) installs nothing named.
		{"npm install", nil},
		// npm ci is not an add.
		{"npm ci", nil},
		// Local path / URL / workspace specs are skipped.
		{"npm install ./local-tarball.tgz", nil},
		{"npm install file:../sibling", nil},
		{"npm install git+https://github.com/x/y.git", nil},
	}
	for _, tc := range cases {
		got := refs(ParseInstalls(tc.command))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseInstalls(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

func TestParseRunners(t *testing.T) {
	cases := []struct {
		command    string
		wantRef    string
		wantRunner bool
	}{
		{"npx create-react-app my-app", "npm:create-react-app", true},
		{"npx --yes cowsay hello", "npm:cowsay", true},
		{"npx -p typescript tsc", "npm:typescript", true},
		{"npx --package=eslint eslint .", "npm:eslint", true},
		{"npm exec cowsay", "npm:cowsay", true},
	}
	for _, tc := range cases {
		specs := ParseInstalls(tc.command)
		if len(specs) != 1 {
			t.Fatalf("ParseInstalls(%q) = %d specs, want 1", tc.command, len(specs))
		}
		if specs[0].Ref != tc.wantRef || specs[0].Runner != tc.wantRunner {
			t.Errorf("ParseInstalls(%q) = %+v, want ref %q runner %v", tc.command, specs[0], tc.wantRef, tc.wantRunner)
		}
	}
}

func TestSplitNameVersion(t *testing.T) {
	cases := []struct {
		tok, name, version string
	}{
		{"express", "express", ""},
		{"express@4.21.0", "express", "4.21.0"},
		{"@scope/pkg", "@scope/pkg", ""},
		{"@scope/pkg@1.2.3", "@scope/pkg", "1.2.3"},
		{"npm:left-pad@1.3.0", "left-pad", "1.3.0"},
		{"lodash@^4", "lodash", "^4"},
	}
	for _, tc := range cases {
		n, v := splitNameVersion(tc.tok)
		if n != tc.name || v != tc.version {
			t.Errorf("splitNameVersion(%q) = (%q,%q), want (%q,%q)", tc.tok, n, v, tc.name, tc.version)
		}
	}
}

func TestMultiSegmentAndDedupe(t *testing.T) {
	// Chained segments are each parsed; duplicate refs collapse.
	got := refs(ParseInstalls("npm i express && npx cowsay hi ; npm install express"))
	want := []string{"npm:express", "npm:cowsay"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestNonInstallCommandsYieldNothing(t *testing.T) {
	for _, cmd := range []string{"ls -la", "git status", "python3 -m pip install requests", "echo npm install express"} {
		// Note: the echo case DOES contain "npm install express" as an argument
		// to echo; the parser keys on the first token of each segment, so `echo`
		// is not a recognized binary and nothing is parsed.
		if got := ParseInstalls(cmd); len(got) != 0 {
			t.Errorf("ParseInstalls(%q) = %v, want none", cmd, got)
		}
	}
}

func refs(specs []Spec) []string {
	if len(specs) == 0 {
		return nil
	}
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Ref
	}
	return out
}
