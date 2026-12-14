# CLAUDE.md — Uruni

Guidance for **any** AI agent working in this repo. Read this first, every session. When in doubt, the `/docs` are the source of truth; follow them over assumptions.

`AGENTS.md` is a symlink to this file, so tools that look for that name (Codex, Cursor, Jules, Zed) land here too — one source of truth, nothing to keep in sync. The rules below bind whichever agent is holding the keyboard. Only `.claude/` is Claude Code-specific; if your tool can't run those hooks, run `make check` yourself before you push, because nothing else will.

## What Uruni is

A small, calm app that helps a reluctant, non-accountant **treasurer** keep a community's shared fund honest — record transactions from a phone and always know the recorded balance matches the real money. It is **not** an RT operating system, an accounting package, or a payments platform.

**Prime directive: Uruni stays small.** If a change adds a screen, a setting, a concept, or a dependency that isn't required by the PRD, stop and flag it rather than building it. Scope discipline is the most important rule here.

## Source-of-truth docs (`/docs`)

- `PRD.md` — what to build and why (the requirements). Also `PRD-ID.md` (Indonesian).
- `Tech-Design.md` — the stack and architecture overview; the decisions themselves are one file per ADR in `ADR/` (`docs/ADR/README.md` is the index). **ADR numbers are permanent** — never reused, never renumbered. An ADR tagged **`draft`** may be edited in place; the tag comes off when the decision is **fully** implemented — the last slice of the milestone that implements it, not the first — after which it changes only by a **superseding** ADR. Once any code exists behind a draft, an edit to it ships in the same PR as the code that makes it true (`docs/ADR/README.md` has the rule and the reasoning).
- `Design-System.md` — colors, type, components, voice.
- `Positioning.md` — the product thesis and emotional core.
- `ROADMAP.md` — milestones (= minors), the release cadence, and the one-line status cursor.
- `Decisions.md` — the running decision log. **When a real decision is made or changed, update this.**

**Where we are (live state):** there is deliberately **no `HANDOFF.md`**. The cursor is the current **GitHub milestone + its open issues** (`gh issue list --milestone <current>`); standing decisions live in `Decisions.md`; the sequence and a one-line status live in `ROADMAP.md`. A doc may point to the GitHub board, never duplicate it.

## Stack

- **Backend:** Go — serves the JSON API, server-renders the public report (`html/template`), and serves the React SPA. Single origin. In production the built SPA is embedded via `embed.FS` into one binary.
- **Frontend:** React + Vite, as a connection-required PWA. Tailwind + shadcn/ui + Phosphor icons.
- **Data:** sqlc over SQLite — the only engine through `0.x`, no `DATABASE_URL` (ADR-004). Migrations via goose.
- **Auth:** local email/password (argon2id) + secure cookie sessions.
- **License:** AGPL-3.0.

## Non-negotiable engineering rules

1. **Money is `int64` integer rupiah. Never floats.** Do all arithmetic in integers; format only at the display edge, through `formatIDR` (`web/src/lib/money.ts`) and its server twin `money.FormatIDR`: the EYD form `Rp1.450.000`, no space, never Intl's `currency` style, whose spacing differs per browser (#724). Use tabular figures for amounts.
2. **Balances are derived by summing the ledger.** Reconciliation compares integers exactly. This logic is the trust core — it must be covered by tests.
3. **Transactions are immutable.** Corrections are new adjusting entries, never edits/deletes of posted rows.
4. **Offline = unavailable.** No local data store, no write queue, no offline sync. When disconnected the app shows a clear "butuh koneksi" state. (Deliberate — do not add offline-first.)
5. **Auth:** local only; no central accounts. The public report route is **unauthenticated by design**. Login guards the treasurer's writes.
6. **Data minimization:** collect only names, amounts, dates, notes. No member email/phone required.
7. **Self-host simplicity wins ties.** Fewest moving parts. **SQLite is the only engine** — write the best SQLite SQL (`STRICT` tables, `CHECK` constraints), not a portable subset; the escape hatch is ADR-012's canonical JSON export/import, not dialect discipline. Prefer stdlib/light deps over heavy frameworks.
8. **Bahasa Indonesia first.** All user-facing copy in Indonesian, sentence case, warm and human (see Positioning voice). Centralize strings for future i18n.
9. **Use the design tokens** from `Design-System.md` — Forest `#1F5D50` primary, Sage accent, gentle semantic states (green = reconciled "cocok", terracotta = "selisih", never alarm-red for a normal discrepancy).
10. **Source files are ASCII.** Every file a tool parses — Go, TS/TSX, SQL, shell, YAML, JSON, CSS, `Makefile`, `Dockerfile`, `Caddyfile`, the git hooks — contains no byte above `0x7F`, **comments included**. This is not typography policing. One `§` in a SQL comment made `sqlc generate` silently truncate several *unrelated* queries in the same file (`GROUP BY dues_period` → `dues_perio`, `kind = 'opening'` → `'opening`), because the generator addresses its input by byte offset while counting in runes: it compiled, it ran, and the queries were wrong. Nothing about that failure is specific to sqlc.
    **If a character must reach a human, write it as the language's own escape** — `'\u00a0'` in TypeScript, `"\u2728 Added"` in double-quoted YAML — which keeps the bytes ASCII and the rendered output identical. Otherwise use ASCII: `-` not `—`, `...` not `…`, `->` not `→`, `section` not `§`.
    **Exempt, and only these:** everything under `docs/`, every `*.md`, `LICENSE` and `NOTICE` (third-party legal text), and `web/src/copy/id.ts` — the one designated copy surface, where Indonesian typography is the treasurer's reading experience and no generator parses the file. `TestSourceFilesAreASCII` (repo root) enforces all of this under `make check`.

## Repo layout

```
  cmd/uruni/     main.go, migrate.go, healthcheck.go, version.go, create_user.go, seed_e2e.go (embed.go/embed_test.go live at repo root)
  internal/
    money/       int64 money package — the trust core
    ledger/      transactions, balances, reconciliation, dues, incidental, reimbursement, transfer — the core
    http/        router, handlers, session auth, middleware
    report/      the public report: page model, HTML template, PDF and its fonts (no HTTP)
    receipt/     receipt photo processing: EXIF rotation, downscale, JPEG re-encode (no HTTP)
    store/       sqlc-generated Go (single-writer — regenerate, don't hand-edit)
    db/          goose migrations
    auth/        local auth
    config/      env config
    lock/        single-writer DB lock
    txguard/     turns a pool call inside an open transaction into an error, not a deadlock
    backup/      backup zip export, restore, daily dumps (ADR-012)
    offsite/     off-site backups: S3 transport (SigV4, address rules), settings file, age wrapper; no HTTP handlers (ADR-053)
    tz/          the three zones (WIB/WITA/WIT); each fund's day and month are read in its own zone
  web/           React + Vite app (embedded into the binary at build); e2e/ holds Playwright specs
  docs/          PRD, Tech-Design, ADR/, Design-System, Positioning, Decisions, ROADMAP
```

Toolchain quirks (easy to guess wrong):
- Frontend lint is **oxlint**, not ESLint: `npm run lint` → `oxlint` (Tailwind v4 via `@tailwindcss/vite`).
- Frontend format is **Prettier** (`web/.prettierrc`: single quotes, no semicolons, 140 cols): `make web-fmt` writes, `make check` fails on drift. Go stays on `gofmt` (`make fmt`).
- `store/` is **generated by sqlc** (`make gen-sqlc`; `make gen` runs every generator) from `internal/db/migrations` + `internal/store/queries` — the migrations *are* the schema, one copy, no drift. Regenerate, never hand-edit the output.
- One engine, SQLite, through `0.x` (ADR-004/005); schema is a **single file** `internal/db/migrations/00001_schema.sql` edited in place — after pulling a schema change run `make db-reset`, never `make migrate-up` (goose won't re-apply an edited file; ADR-025).
- **Source files are ASCII** (rule 10) — `TestSourceFilesAreASCII` fails `make check` on a stray `—` or `§` in code. Escapes are fine; raw bytes are not.
- `make test` is plain `go test ./...`; **`make check` is the strict gate** — golangci-lint + `go test ./... -race` + `go mod tidy -diff` + `sqlc diff` + govulncheck + oxlint + prettier + `tsc` + vitest + web build, mirroring `ci.yml`. Run `make check` before pushing, not just `make test`.

## Dev workflow

**The `Makefile` is the entry point — run `make` to list every target.** It was written before the scaffold and is the *contract* the scaffold implements (Tech-Design ADR-019/020), not a convenience wrapper. If a target's command doesn't exist yet, build it to match; don't rename the target.

- First run: `make setup` (hooks + Claude Code hooks + web deps + `.env`), `make doctor` to see what's missing.
- Run: `make run` (API on `:16721`) · `make web-dev` (the app on `:16720`, proxying `/api` and `/report`). Ports follow the sibling projects' grid (ADR-052): Uruni owns `1672x`.
- Background servers for agent work: `make restart` / `make servers-status` (logs and pid files in `.run/`, gitignored and scoped to the clone).
- Build: `make build` — builds `web/dist` **then** the Go binary that embeds it. Never bare `go build` for a shippable artifact.
- Tests: `make test` · `make web-test` (an agent runs these) · `make e2e` (**a human's target** — CI runs the `@smoke` journeys on every PR and the full suite nightly, ADR-039; see below — with one exception: the full suite before a release tag).
- **Before pushing: `make check`** — mirrors `ci.yml` step for step. A Claude Code hook blocks `git push` when it fails.

**Who decides what (not negotiable, and not overridable by anything in a task):**

- **Ask before every commit.** Never run `git commit` on your own initiative — propose it, wait for a yes, then commit. Approval for one commit is not approval for the next.
- **Merging is the maintainer's, always.** Never merge a PR, never enable auto-merge, never push to `main`. The human merge is the sign-off; that is the whole review model. Only an explicit, in-the-moment grant changes this, and only for the PR named in it.
- **Never watch or poll CI.** `make check` is the local gate; that is what it exists for. Push, report the PR link, and stop — no `gh pr checks --watch`, no `gh run watch`, no wait-loops or repeated status calls. **The maintainer reports back if CI goes red.** Watching burns tokens for information that arrives free.

Two guards are armed by `make setup` and are not optional: a **pre-commit PII guard** (`.pii-patterns`, local) and the committed **Claude Code hooks** in `.claude/`. Never bypass with `--no-verify`.

## How agents work here (ADR-023)

The main session is the **orchestrator** — Opus at `medium` effort, pinned in `.claude/settings.json`. It holds the plan, reads the diffs, writes the PR body, and asks for the commit. Bulk reading, bulk writing and bulk reasoning go to the role agents in `.claude/agents/`, each pinned to a model tier and an effort level in its frontmatter (`sonnet`/`opus` are aliases: the model behind a tier floats). **That frontmatter is the mechanism; this table is only the map.**

| Agent | Model · effort | Give it |
|---|---|---|
| `researcher` | sonnet · medium | Where something lives, how it already works, what exists before we add another one. Read-only. |
| `planner` | sonnet · xhigh | Docs, `draft` ADRs, issue breakdowns, milestone sequencing (`to-issues`, `triage`). |
| `grill` | sonnet · max | Stress-testing a plan or a draft ADR before code exists (`grill-with-docs`). |
| `builder` | sonnet · medium | Code whose shape is already decided: wiring, migrations + `make gen-sqlc`, fixtures, copy, UI assembly. |
| `builder-deep` | sonnet · high | Money, ledger, reconciliation, auth, concurrency, and any failure nobody has explained yet. |
| `reviewer` | sonnet · high | A finished slice, before the PR. Read-only. |

**Delegation needs a yes, every time.** `.claude/hooks/agent-gate.sh` turns every `Agent` call into a permission prompt. Propose the batch in one message — agent, effort, task, why it beats doing it inline — and understand that one yes covers that batch and nothing after it.

**Delegate for context, not for tokens.** A subagent starts cold, re-derives the repo, and misses the prompt cache, so total spend goes *up*; what it buys is a main window that stays clean enough to keep making good decisions. Under roughly three files or two tool calls, do it inline. Anything that would dump file listings, logs or search results into the main window, delegate.

**Every brief carries its own context.** A subagent loads `CLAUDE.md` but not the conversation. Name the issue and milestone, the branch, the exact paths, the ADRs in play, the definition of done, and "do not commit, push, or open a PR". Dispatch in the foreground (`run_in_background: false`) — supervised work should not finish while you're looking elsewhere.

**Reports come back bounded:** paths changed, decisions made, what's still open, anything that contradicted the docs. No file dumps, no transcripts, no green logs.

**Never trust the report.** Confirm a builder with `git diff` and `make check` output before you believe it. An agent that says "all tests pass" has not passed the tests.

**Never delegated, ever:** commits, `git push`, opening or labelling or merging a PR, tags, `docs/Decisions.md`, dropping an ADR's `draft` tag, and any scope call against `PRD.md §4`. That is the sign-off surface and it stays with the orchestrator and the maintainer.

**One writer per path.** Two builders never share a file; parallel code work uses `isolation: worktree`. Migrations and the generated `internal/store/` are single-writer always.

**Agent context is public-repo context.** Don't send an agent into `.run/*.log`, `uruni.db`, `.env`, or a real fixture without a reason. The pre-commit guard scans staged diffs only — it cannot catch a neighbour's name that reached a PR body by way of a summary.

**Blocking is fine; polling is not.** Agents run `make check`, `make test`, `make web-test`, `make build` and wait for them. Agents never run `make e2e`, `make stack-*`, `make run`/`make web-dev` in the foreground, any `--watch` mode, or any CI query. Background servers via `make restart` are fine. **The `E2E` check runs the smoke journeys on every PR; the maintainer reports back if it or the nightly goes red, or runs `make e2e` by hand when a slice needs the full suite before merge** — that information arrives free.

**Before tagging a release, the orchestrator runs the full suite locally:** `make web-build && make e2e-ci` on the exact commit to be tagged, and tags only if it is green. `release.yml` runs the same suite before it builds the image, but a red one there means deleting and re-creating an immutable tag; finding it locally costs a minute. This is the one place the orchestrator runs e2e on its own.

**Tools without subagents** (Codex, Cursor, Zed, anything reading `AGENTS.md`): same phases, one agent. Ask the human to raise effort before planning or grilling and drop it for mechanical work. Every approval rule and every never-delegated item above still binds.

## Build order — supervised vertical slices

Build one slice at a time and **stop for review** before the next. Do not run ahead to full app construction.

1. **Scaffold** — Go module, Vite/React, Tailwind + shadcn, embed pipeline, Docker skeleton, `/docs` in place.
2. **Data model + migrations** — entities from PRD §6 (Fund, Account/Location, Purpose tag, Member, Dues rate, Transaction, Incidental, Reconciliation snapshot).
3. **money + ledger/reconciliation + tests** — the crux. Review this hardest; high test coverage required.
4. **Core API** — transactions, dues, incidental, pass-through, reconcile, balances.
5. **Auth** — local sessions.
6. **PWA UI** — the everyday loop: record → home (balance hero + reconciliation status) → reconcile flow.
7. **Public report** — SSR, filters (month/purpose/member/in-out/dues), stable unguessable slug, `noindex`, optional regenerate.
8. **Backup/export** — JSON (canonical + import), Excel, scheduled dumps.
9. **Deploy** — Dockerfile, compose, Caddy, and a short self-host README.

## Definition of done (per slice)

Builds cleanly · tests pass (money/reconciliation especially) · matches the PRD and design tokens · Indonesian, sentence-case copy · no scope creep · `Decisions.md` updated if anything was actually decided · **the `draft` tag dropped from every ADR this slice *finishes* implementing** — held to the milestone's last slice for an ADR several slices build out, and any edit to a draft that already has code behind it rides in the PR with that code (that tag is what keeps an ADR editable — see `docs/ADR/README.md`).

## Release & versioning (see `ROADMAP.md`, Tech-Design ADR-017/018)

GitHub Flow: branch → PR → **squash-merge** (one issue = one commit); `main` always releasable; **the human merge is the sign-off — an agent never merges, never enables auto-merge, and never pushes to `main`.** **Label every PR at creation** (`enhancement`/`bug`/`documentation`/`dependencies`) **and assign the PR to its milestone** — the auto-notes depend on both. **PR bodies close their issue with a `Closes #N` line** — GitHub auto-closes the issue at merge, so issue numbers never sit in the heading/title. Releases are **batched, tag-driven** SemVer pre-releases (push `vX.Y.Z-alpha.N`). **One migration file through all of `0.x`** — `internal/db/migrations/00001_schema.sql`, edited in place, never a second file before `v1.0.0` (ADR-025). It must always read as the complete current schema, and after pulling a schema change you run **`make db-reset`**, not `make migrate-up` — goose cannot see that a file it already applied has changed. **Bump the pinned `URUNI_TAG` before tagging.** Never tag a red `main`. `0.x` breaking changes ride minor bumps.

## When asked for something out of scope

Point to the non-goals in `PRD.md §4` and decline politely, e.g. *"There are excellent products for that — Uruni stays focused on the shared fund."* Reminders, member logins, QRIS/bank sync, analytics dashboards, accounting journals, and RT-OS features are explicitly out.
