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

// A shell redirection is not an argument. Before these were understood, the
// redirect and its target were read as package names, so an ordinary
// `npm install ./pkg.tgz 2>&1` was blocked as the nonexistent package "2>&1".
func TestRedirectionsAreNotPackages(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		// The two forms that blocked a real install.
		{"npm install -g ./unstupid-0.1.0.tgz 2>&1", nil},
		{"npm install -g ./unstupid-0.1.0.tgz 2>/dev/null", nil},
		// A redirect after a named package leaves only the package. The spaced
		// form is the dangerous one: "out.txt" looks like a real name.
		{"npm i express > out.txt", []string{"npm:express"}},
		{"npm i express >out.txt", []string{"npm:express"}},
		{"npm i express >> log.txt", []string{"npm:express"}},
		{"npm i express 2> err.log", []string{"npm:express"}},
		{"npm i express &> all.log", []string{"npm:express"}},
		{"npm i express 1>&2", []string{"npm:express"}},
		{"npm i express < input.txt", []string{"npm:express"}},
		// A trailing & backgrounds the command; it is not a package.
		{"npm i express &", []string{"npm:express"}},
		// A redirect must not turn a bare (manifest) install into a named one.
		{"npm install > out.txt", []string{"npm install"}},
		{"npm ci 2>&1", []string{"npm ci"}},
		// Redirects survive chaining, on both sides of the operator.
		{"npm i express 2>&1 && npm i lodash > /dev/null", []string{"npm:express", "npm:lodash"}},
		// Backgrounding separates commands the same way ; does.
		{"npm i express & npm i lodash", []string{"npm:express", "npm:lodash"}},
		// A quoted spec containing > is still one token, not a redirect.
		{`npm i "lodash@>=4"`, []string{"npm:lodash@>=4"}},
		// Runners get the same treatment.
		{"npx cowsay hi 2>/dev/null", []string{"npm:cowsay"}},
	}
	for _, tc := range cases {
		got := refs(ParseInstalls(tc.command))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseInstalls(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// Flags whose value is a separate token must not have that value read as a
// package — in either direction: a config value is not a dependency, and a
// real package named after such a flag must still be caught.
func TestSeparateFlagValuesAreNotPackages(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		{"npm i --tag latest express", []string{"npm:express"}},
		{"npm i -w api express", []string{"npm:express"}},
		{"npm i --workspace api express", []string{"npm:express"}},
		{"npm i --registry https://r.example.com express", []string{"npm:express"}},
		{"npm i --omit dev express", []string{"npm:express"}},
		{"npm install --prefix ~/.local ./x.tgz", nil},
		// A flag value must not suppress the manifest marker either: this is a
		// bare install with a config flag, so package.json still governs it.
		{"npm i --prefix /tmp/foo", []string{"npm i"}}, // raw records the subcommand as typed
		{"npm i --tag latest", []string{"npm i"}},
		// --flag=value keeps working; only the separate-token form is new.
		{"npm i --tag=latest express", []string{"npm:express"}},
		// A value-taking flag never hides the package in a runner.
		{"npx --registry https://r.example.com cowsay", []string{"npm:cowsay"}},
		// Boolean flags must NOT swallow the token after them.
		{"npm i -g express", []string{"npm:express"}},
		{"npm i --save-dev typescript", []string{"npm:typescript"}},
	}
	for _, tc := range cases {
		got := refs(ParseInstalls(tc.command))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseInstalls(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// Here-document bodies are data the command reads on stdin, not commands the
// shell runs. Parsing them blocked writing this very file: a Go test whose
// fixtures quote install commands was read as if those installs were real.
func TestHeredocBodiesAreNotCommands(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    []string
	}{
		{
			"quoted delimiter",
			"cat > doc.md <<'EOF'\nnpm install some-hallucinated-pkg\nEOF",
			nil,
		},
		{
			"bare delimiter",
			"cat > doc.md <<EOF\nnpm i another-fake-pkg\nEOF",
			nil,
		},
		{
			"leading-tab form",
			"cat > doc.md <<-EOF\n\tnpm i indented-fake\n\tEOF",
			nil,
		},
		{
			"a real install after the body still counts",
			"cat > doc.md <<'EOF'\nnpm i fake-in-docs\nEOF\nnpm i express",
			[]string{"npm:express"},
		},
		{
			"a real install before the body still counts",
			"npm i express\ncat > doc.md <<'EOF'\nnpm i fake-in-docs\nEOF",
			[]string{"npm:express"},
		},
		{
			"unterminated body runs to the end, as the shell does",
			"cat <<EOF\nnpm i fake-in-docs",
			nil,
		},
		{
			"a here-string is one line, not a body",
			"cat <<< hello\nnpm i express",
			[]string{"npm:express"},
		},
	}
	for _, tc := range cases {
		got := refs(ParseInstalls(tc.command))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ParseInstalls(%q) = %v, want %v", tc.name, tc.command, got, tc.want)
		}
	}
}

// heredocDelimiter must not panic or claim a delimiter on malformed input.
func TestHeredocDelimiterEdgeCases(t *testing.T) {
	for _, line := range []string{"cat <<", "cat << |", "cat <<<", "x=$((1 << 2))", "cat <<'unterminated"} {
		if d, ok := heredocDelimiter(line); ok && d == "" {
			t.Errorf("heredocDelimiter(%q) reported an empty delimiter", line)
		}
	}
	if d, ok := heredocDelimiter("cat <<'EOF'"); !ok || d != "EOF" {
		t.Errorf(`heredocDelimiter("cat <<'EOF'") = (%q,%v), want ("EOF",true)`, d, ok)
	}
	// The last heredoc opened on a line is the one whose body follows first.
	if d, ok := heredocDelimiter("cmd <<A <<B"); !ok || d != "B" {
		t.Errorf(`heredocDelimiter("cmd <<A <<B") = (%q,%v), want ("B",true)`, d, ok)
	}
}
