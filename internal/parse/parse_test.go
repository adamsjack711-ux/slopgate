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
		// Bare `npm install` / `npm ci` are manifest-driven — surfaced as a
		// marker so the gate reads package.json (or asks), not silently allowed.
		{"npm install", []string{"npm install"}},
		{"npm ci", []string{"npm ci"}},
		// Local path / URL / workspace specs are skipped — and, crucially, a
		// named-but-non-registry install is NOT treated as a manifest install.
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

func TestCommandPrefixStripping(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		// Inline env-var assignments before the command.
		{"NODE_ENV=production npm i express", []string{"npm:express"}},
		{"FOO=bar BAZ=qux npm install left-pad", []string{"npm:left-pad"}},
		// Wrapper programs.
		{"sudo npm i -g pkgxray", []string{"npm:pkgxray"}},
		{"command npm i express", []string{"npm:express"}},
		{"time npm install express", []string{"npm:express"}},
		{"env NODE_ENV=prod npm i express", []string{"npm:express"}},
		{"sudo -E npm i express", []string{"npm:express"}}, // valueless wrapper flag
		// Env prefix + wrapper together, then a runner.
		{"CI=1 sudo npx create-react-app app", []string{"npm:create-react-app"}},
		// A non-wrapper first token is left alone (no false recognition).
		{"echo npm install express", nil},
		{"python3 npm install express", nil},
		// Documented limitation: a wrapper flag that takes a SEPARATE-token value
		// (`nice -n 10 …`) isn't modeled — the value stops the scan. This is the
		// same fail-open result as before the stripping existed, not a regression.
		{"nice -n 10 npm i express", nil},
	}
	for _, tc := range cases {
		got := refs(ParseInstalls(tc.command))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseInstalls(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

func TestManifestSpecFlag(t *testing.T) {
	for _, cmd := range []string{"npm install", "npm i", "npm ci", "npm install --no-save", "NODE_ENV=prod npm ci"} {
		specs := ParseInstalls(cmd)
		if len(specs) != 1 {
			t.Fatalf("ParseInstalls(%q) = %d specs, want 1 manifest spec", cmd, len(specs))
		}
		s := specs[0]
		if !s.Manifest {
			t.Errorf("ParseInstalls(%q)[0].Manifest = false, want true", cmd)
		}
		if s.Name != "" {
			t.Errorf("ParseInstalls(%q)[0].Name = %q, want empty", cmd, s.Name)
		}
	}
	// A manifest install with only flags is still a manifest install.
	if got := ParseInstalls("npm install express")[0]; got.Manifest {
		t.Errorf("a named install must not be a manifest spec: %+v", got)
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
