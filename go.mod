module github.com/adamsjack711-ux/phantompkg

go 1.21

require github.com/CorridorSecurity/hookshot v0.0.0

require mvdan.cc/sh/v3 v3.8.0 // indirect

// The hookshot dependency is imported directly (not shelled out to) so
// phantompkg reuses its cross-agent hook-normalization. The fork at
// adamsjack711-ux/hookshot keeps the upstream module path and is currently
// untagged, and it carries fork-only Codex support, so we point at the local
// clone rather than `go get` a released version. Repin to a tagged fork
// release once one exists.
replace github.com/CorridorSecurity/hookshot => /Users/jackadams-lovell/Documents/GitHub/hookshot
