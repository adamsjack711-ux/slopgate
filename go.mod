module github.com/adamsjack711-ux/phantompkg

go 1.21

require github.com/CorridorSecurity/hookshot v0.0.0

require mvdan.cc/sh/v3 v3.8.0 // indirect

// The hookshot dependency is imported directly (not shelled out to) so
// phantompkg reuses its cross-agent hook-normalization. The fork at
// adamsjack711-ux/hookshot keeps the upstream module path and is currently
// untagged (and carries fork-only Codex support), so we point at a checkout
// rather than `go get` a released version. The path is RELATIVE: hookshot must
// sit next to phantompkg as a sibling directory (../hookshot) — which is true
// for local dev and is arranged in CI by checking out both repos side by side.
// Repin to a tagged fork release once one exists.
replace github.com/CorridorSecurity/hookshot => ../hookshot
