# phantompkg

[![CI](https://github.com/adamsjack711-ux/phantompkg/actions/workflows/ci.yml/badge.svg)](https://github.com/adamsjack711-ux/phantompkg/actions/workflows/ci.yml)

A hook that sits in front of an AI coding agent's npm install/run commands and
stops **slopsquatted or hallucinated packages** before they install.

phantompkg does exactly one thing that [pkgxray](https://www.npmjs.com/package/pkgxray)
doesn't: **npm registry existence + freshness checking** — is this package name
real, and if so, is it suspiciously new / low-download in a way consistent with
a hallucinated name that was just squatted. For everything else (OSV, static
heuristics, prompt-injection detection) it calls the `pkgxray` CLI as a
subprocess and folds its verdict in. It never reimplements that analysis.

It reuses [hookshot](https://github.com/CorridorSecurity/hookshot) (imported as
a Go library) so one binary hooks Claude Code, Codex, Cursor, Windsurf Cascade,
and Factory Droid from a single unified handler.

## What counts as an install

Before judging anything, phantompkg has to find the packages a command would
fetch. It recognizes `npm install|i|add`, `npm ci`, `npm exec`, and `npx`, and:

- **Strips leading env-var assignments and command wrappers**, so
  `NODE_ENV=production npm i x`, `sudo npm i x`, and `env FOO=bar npm i x` are
  still seen as npm installs rather than waved through as unrecognized shapes.
  (A wrapper flag that takes a *separate-token* value — `nice -n 10 …` — isn't
  modeled; that stays a no-op, as before.)
- **Expands a bare `npm install` / `npm ci`** — which names no packages — by
  reading the direct dependencies from `package.json` in the agent's working
  directory and gating each by name. This catches the common path where an agent
  writes a hallucinated dependency into the manifest and then runs a plain
  `npm install`. When the manifest can't be read (working directory unavailable
  on some agents, or no `package.json`), the install is held for **review**
  instead of allowed. Only direct deps are read — not the lockfile's transitive
  closure — and non-registry deps (`git:`/`file:`/`workspace:`/url/alias) are
  skipped so a legitimate non-registry dependency isn't false-denied.

Packages are evaluated concurrently (bounded), so a manifest that fans out to
many dependencies doesn't stall the install serially.

## How a command is judged

For each npm package a command would fetch, three checks run cheapest-first,
short-circuiting where they can:

1. **Existence** — `GET registry.npmjs.org/<name>`. A 404 is a hard stop: the
   package doesn't exist. This is its own outcome (`nonexistent`), distinct from
   a verdict, and it always denies.
2. **Freshness** — package first-published < `freshnessAgeDays` **and** weekly
   downloads < `minWeeklyDownloads`. Eligible on its own → at least `review`.
3. **pkgxray guard** — `pkgxray guard npm:<name>@<version> --format json`, parsed
   for its `decision` and cited `report.findings`.

The results fold into one verdict using pkgxray's scheme — `allow` / `review` /
`block` — worst wins. The **policy** then maps that to a hook action.

| verdict | strict | balanced (default) | permissive |
|---|---|---|---|
| `allow` | allow | allow | allow |
| `review` | deny | ask | allow (warn) |
| `block` | deny | deny | deny |
| `nonexistent` | deny | deny | deny |

(`npx` / `npm exec` runners execute package code immediately, so a `review` that
would be *allowed* under permissive is hardened to *ask*.)

If `pkgxray` isn't on `PATH`, phantompkg **fails loudly and closed** with install
instructions — never a cryptic subprocess error mid-install.

## Install

```bash
go build -o phantompkg .
```

Wire it into Claude Code (see `configs/claude-settings.json`):

```json
"PreToolUse": [{ "matcher": "Bash",
  "hooks": [{ "type": "command",
    "command": "/abs/path/to/phantompkg claude-pre-tool-use" }] }]
```

The same binary serves the other agents via their own hook command names
(`codex-pre-tool-use`, `cursor-before-shell`, `droid-pre-tool-use`,
`cascade-pre-run-command`).

## CLI (out-of-band, for testing / CI)

```bash
phantompkg preflight              # is pkgxray resolvable?
phantompkg check express          # evaluate a name or command, print JSON evidence
phantompkg check 'npm i left-pad@1.3.0'
```

`check` prints the full evidence report to stdout and exits with pkgxray's
convention: **0** allow · **2** block/nonexistent · **3** review.

## Configuration

A single JSON file (`~/.config/phantompkg/config.json`, or point at one with
`PHANTOMPKG_CONFIG`). Omitted fields keep their defaults; unknown keys are
rejected so a typo is caught. See `config.example.json`.

| field | default | meaning |
|---|---|---|
| `freshnessAgeDays` | `30` | flag packages first-published younger than this (0 disables) |
| `minWeeklyDownloads` | `100` | flag packages below this weekly-download count (0 disables) |
| `policy` | `balanced` | `strict` \| `balanced` \| `permissive` (how `review` maps to an action) |
| `pkgxrayBin` | `pkgxray` | path/name of the pkgxray executable |
| `skipPkgxray` | `false` | run existence + freshness only; skip the pkgxray subprocess (and its preflight) |

`skipPkgxray: true` turns phantompkg into a pure existence/freshness pre-check —
use it when a separate pkgxray gate (e.g. the `pkgxray-guard` hook) already runs,
so npm installs aren't guarded twice.

Environment:
- `PHANTOMPKG_DISABLE=1` — bypass phantompkg entirely (operator kill switch)
- `PHANTOMPKG_LOG` — evidence log sink: `stderr`, or a file path (default: off).
  Hooks are quiet by default; the agent sees only the decision reason.

## Agents

One binary, one `OnBeforeExecution` handler, five agents — each with its own hook
command name. All verified against a hallucinated install:

| Agent | Hook command | `block` / `deny` surfaces as | `review` (ask) surfaces as |
|---|---|---|---|
| Claude Code | `claude-pre-tool-use` | `permissionDecision: deny` (stdout JSON) | approval prompt |
| OpenAI Codex | `codex-pre-tool-use` | `permissionDecision: deny` | **blocked** (Codex doesn't enforce `ask`) |
| Cursor | `cursor-before-shell` | `permission: deny` (stdout JSON) | approval prompt |
| Factory Droid | `droid-pre-tool-use` | exit 2 + stderr reason | **blocked** (no `ask` path) |
| Windsurf Cascade | `cascade-pre-run-command` | exit 2 + stderr reason | **blocked** (`ask` not wired) |

**An `ask` never fails open.** On agents without an approval prompt
(Codex/Droid/Cascade), hookshot enforces a review-tier `ask` as a hard block —
so under `balanced` policy those agents behave like `strict` for the review tier
(safe, just no prompt). phantompkg's deny/ask/allow → hook-decision mapping is
pinned by a test so a review can never silently become an allow.

## Scope

v1 is the **hallucination gate** for **npm/npx only**. Deliberately out of scope
(clean extension seams left where natural): PyPI/pip, pnpm/yarn/bun clients,
cross-registry confusion checks, fuzzy typosquat name-similarity, and any review
of agent-written code.
