# STATUS — slopgate

Session deliverable snapshot. **Done vs stubbed**, honestly.

## Done (working + tested)

| Piece | Where | Notes |
|---|---|---|
| Project skeleton | `go.mod`, `internal/`, `main.go` | Module `github.com/adamsjack711-ux/slopgate`, go 1.21. Imports hookshot via a local `replace` (fork is untagged + carries fork-only Codex support). `go build ./...` green. |
| **Registry existence + freshness checker** (slopgate's own layer) | `internal/registry/` | Real npm client (packument 404 = existence; `time.created` = age; downloads point API). Freshness = new **AND** low-download, both required. `Client` interface → tested with `httptest` (no network). Freshness thresholds tested incl. the 0-disables case. |
| **pkgxray subprocess wrapper** | `internal/pkgxray/` | Shells `pkgxray guard <ref> --format json`; parses the **real** contract (top-level `decision`, `report.findings[]`, exit-code fallback). `Runner` seam → pure-Go fake in tests (no pkgxray, no shell script). **Also verified against the real local pkgxray** (`express` → safe). |
| npm command parser (npm/npx only) | `internal/parse/` | `npm install\|i\|add`, `npm exec`, `npx` incl. `-p/--package`; scoped names, `@version`, multi-package, quoting, `&&/\|\|/;/\|` segments; skips paths/URLs/workspace specs. Tested. |
| The combiner | `internal/gate/` | Existence → freshness → pkgxray, cheapest-first + short-circuit (pkgxray does **not** run for a non-existent name — verified). Worst-wins fold into `allow/review/block`; `nonexistent` is its own outcome. Policy matrix + `npx` review→ask hardening tested. |
| Config (JSON file) | `internal/config/` | `freshnessAgeDays`, `minWeeklyDownloads`, `policy` (strict/balanced/permissive), `pkgxrayBin`. Overlays on defaults; unknown keys rejected; malformed → loud warn + safe defaults (never fail-open). Tested. |
| **hookshot PreToolUse wiring — Claude Code** | `main.go`, `configs/claude-settings.json` | `hookshot.OnBeforeExecution`. Verified end-to-end with real Claude PreToolUse JSON on stdin: safe install → `allow`; hallucinated install → `deny` with cited reason; non-install → silent allow. |
| Preflight | `main.go` | `pkgxray` missing → **deny + loud install message** (fail-closed), scoped to when an install is actually seen. Verified. |
| JSON evidence output + exit codes | `main.go` (`check`) | Full evidence report; exit 0/2/3 matching pkgxray. In hook mode the evidence is written to stderr (stdout is the hook protocol channel). |
| Docs | `README.md`, `config.example.json`, `STATUS.md` | |

Tests: `go test ./...` — all packages green; `go vet ./...` clean.

## All five agents verified

The same `OnBeforeExecution` handler serves every agent; each has its own hook
command name. All verified against a hallucinated install (deny) and a safe one
(allow): **Claude Code** (`claude-pre-tool-use`), **Codex** (`codex-pre-tool-use`,
ask→deny fail-closed), **Cursor** (`cursor-before-shell`), **Droid**
(`droid-pre-tool-use`, exit 2 + stderr), **Cascade** (`cascade-pre-run-command`,
exit 2 + stderr).

## Later additions (post initial commit)

- **`skipPkgxray` config flag** — existence/freshness-only mode (skips the pkgxray
  subprocess *and* its preflight). For running alongside a separate pkgxray gate
  without double-guarding installs. Tested.
- **`SLOPGATE_LOG`** — opt-in evidence log (`stderr` or a file path). Hooks are
  quiet by default so the JSON evidence never collides with the stderr reason
  Droid/Cascade surface to the agent on a deny.
- **Live wiring** — installed at `~/.local/bin/slopgate` and added to
  `~/.claude/settings.json` as a 2nd `PreToolUse` Bash hook alongside `pkgxray-guard`.

## Hardening added post-review (2026-07-23)

Closing the highest-value gaps found in a critical self-review:

- **Command recognition no longer fails open on common shapes.**
  `parse.stripCommandPrefix` strips leading env-var assignments
  (`NODE_ENV=prod npm i x`) and command wrappers (`sudo`/`command`/`env`/`time`/
  `nice`/`nohup`/… `npm i x`) so those are gated instead of silently allowed.
  Separate-token flag values (`nice -n 10`) remain unmodeled (documented no-op).
- **Bare `npm install` / `npm ci` are gated via the manifest.**
  `internal/manifest.Deps` reads direct deps from `package.json` (in the agent's
  cwd, available on Claude Code/Cursor/Cascade); `expandManifests` turns the bare
  install into a spec per dependency. Catches the agent-edits-manifest-then-runs-
  `npm install` path. Non-registry deps skipped; unreadable manifest → held for
  **review** (never silent allow). Cwd-less agents (Codex/Droid) fall back to
  review.
- **Skip-mode no longer fails open on a registry error.** With `skipPkgxray`
  there's no pkgxray backstop, so a registry lookup error now resolves to
  **review** (was: allow). See `gate.Evaluate`.
- **Bounded concurrency** — `evaluate` fans specs out (cap 8), order-preserving;
  a manifest that expands to many deps no longer runs serially.

## Second-tier review items (2026-07-23)

- **`ask` degradation verified fail-closed (#6).** Traced hookshot's per-agent
  handling: Claude/Cursor surface a native approval prompt; Codex/Droid/Cascade
  have no enforced `ask` path, so a review-tier `ask` is enforced as a **block**
  (Codex explicitly denies; Droid/Cascade treat any non-allow as exit 2). No
  agent fails open. slopgate's action→decision mapping is now a separate,
  tested function (`hookDecision`, `TestHookDecisionShape`) so a future refactor
  can't turn an ask into a silent allow; the `ask` message is platform-aware
  (tells prompt-less agents the ask is enforced as a block). *Note:* Cascade has
  a native `AskCommand` helper hookshot doesn't wire through — a fail-closed
  miss, upstream in the hookshot fork (left alone; changing the fork needs a
  sign-off).
- **Reproducible build — hookshot pinned (#7).** CI + release checked out the
  fork with no ref (moving default-branch HEAD). Both now pin
  `ref: 2cc378e…` (fork `main`; core lib identical to the local
  `replace => ../hookshot`, which is 7 commits ahead only under
  `examples/pkgxray-guard/**`, none of which slopgate imports). Bump the SHA
  deliberately to move hookshot versions.

## Stubbed / deliberately deferred (clean seams left)

- **Session memoization** — no cross-invocation verdict cache yet; each hook
  process is one-shot. A per-process memo helps only for repeated specs in one
  command.
- **Other clients** — pnpm/yarn/bun recognized nowhere; seam is a one-line
  addition in `parse.parseSegment`. **PyPI/pip** entirely out of scope for v1.
- **Manifest reading is direct-deps only** — the lockfile's transitive closure
  isn't scanned (a hallucinated package is a *direct* dep the agent controls).
- **Explicitly out of scope (per spec):** cross-registry confusion, review of
  agent-written code.

## v0.3.0 — typosquat name-similarity check

- `internal/typosquat` — flags an EXISTING package whose name is a near-miss of
  a popular one (optimal-string-alignment / Damerau edit distance incl.
  transpositions), against an **embedded rank-ordered corpus** of the top 2000
  unscoped npm packages (from npm-high-impact; regenerate `popular.txt` to
  refresh). Review-tier, folded like freshness. Offline — no extra network.
- Precision guards: a package that IS popular is never flagged; one with real
  download traffic (≥5000/wk known) is treated as established; short (<4) and
  scoped names skipped; distance ≤1 (≤2 for names ≥8 chars).
- Config `typosquatCheck` (default **true**). Verified live: `reactt`→review
  (~react d=1), `lodahs`/`momnet`/`axioss`/`requst` caught; `express` and
  established near-misses (`expres`, 6135 dl/wk) correctly NOT flagged.

## Decisions worth knowing

- **pkgxray "verdict" is really `decision`.** The prompt said the guard JSON
  carries `verdict, findings[]`; the live CLI + `docs/json-schema.md` show
  top-level **`decision`** (allow/review/block, and in practice `safe`) with
  findings under **`report.findings[]`**. The wrapper matches reality.
- **pkgxray Unknown → REVIEW.** When pkgxray can't produce a verdict (error /
  unparseable), the gate maps it to `review` to stay inside the allow/review/block
  scheme and never fail open; policy then decides.
- **Registry lookup error is non-fatal.** If npm is unreachable we can't confirm
  existence/freshness; we note it and let pkgxray decide rather than hard-failing
  every install on a flaky registry.
- **Freshness keys on package age (`time.created`),** per your choice — the
  sharpest just-squatted signal. Unknown download stats (very new package) count
  as "low", which only matters when the age half also trips.
