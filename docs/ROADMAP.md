# Uruni — Roadmap

**Living document · first written 2026-08-08**

How Uruni gets built and released. Milestones map 1:1 to the supervised build slices in [`../CLAUDE.md`](../CLAUDE.md); the release mechanics come from [`Tech-Design.md`](./Tech-Design.md) ADR-017/018 (adapted from the Balances project's proven scheme).

## How we version & release

- **SemVer pre-releases, tag-driven.** `main` is always releasable. Branch → PR → squash-merge; several PRs batch up, then one `vX.Y.Z-alpha.N` tag cuts a release (pushing the tag builds the image to GHCR).
- **Milestone = minor**, by convention. Within a milestone the `alpha.N` counter advances per batch; the batch that meets the milestone's definition of done is tagged `vX.Y.0` **final** rather than another alpha (`v0.3.0-alpha.1` → `v0.3.0` → `v0.4.0-alpha.1`). The `Version` column below is that final.
- **`0.x` is honestly unstable.** Breaking changes ride minor bumps during the ramp, and **the schema is one file edited in place** the whole way ([ADR-025](./ADR/025-one-migration-file-until-1.0.md)) — so upgrading a `0.x` instance can mean starting the data over. The first real deployment to a live treasurer's instance is the **production** moment — that's when that file freezes, migrations become immutable, and major-vs-minor discipline turns on (likely `v1.0.0`, but the number isn't reserved).
- **The version is the operator's upgrade contract**, not a brand: patch = drop-in, minor = additive migration drop-in, major = breaking-but-survivable (read the notes), new repo = data can't forward-migrate.

## Cadence — when we cut

Cut an **`alpha.N`** whenever a slice (or a coherent batch within one) lands green on `main` and is worth looking at. When a batch *also* meets the milestone's definition of done, tag it `vX.Y.0` final instead of another alpha — so **decide DoD before tagging the last batch**, or you pay a duplicate tag and a second multi-arch build on the same commit (`release.yml` rebuilds per tag; nothing promotes an existing image). No calendar dates — the rhythm is *slice → review → tag*, sized to a solo, AI-assisted, part-time pace.

## Milestones

| Milestone | Version | Slice | Outcome |
|---|---|---|---|
| **M1 Scaffold** | `v0.1.0` | 1 | Go module, Vite/React, Tailwind + shadcn, `embed.FS` pipeline, Docker skeleton, `/docs` in place, CI green. |
| **M2 Data model** | `v0.2.0` | 2 | Migrations for PRD §6 entities (Fund, Account/Location, Purpose tag, Member, Dues rate, Transaction, Incidental, Reconciliation snapshot). **Deletes M1.3's no-op baseline migration** — the real schema becomes `00001`. |
| **M3 Money & reconciliation** | `v0.3.0` | 3 | The `money` (int64) package + ledger/reconciliation logic, **heavily tested**. The trust core. Review hardest. |
| **M4 Core API** | `v0.4.0` | 4 | Transactions, dues, incidental, pass-through, reconcile, balances over the model. |
| **M5 Auth** | `v0.5.0` | 5 | Local email/password + sessions. |
| **M6 Everyday UI** ★ | `v0.6.0` | 6 | The treasurer's whole app on a phone, and the **first pilotable build** — deployable for her to actually try: record → home (balance hero + reconciliation status) → **Cek kas** (the reconcile flow), an installable PWA, first-run setup. Around the loop: dues (status, payments including months ahead, reversal, tiers and rates, a roster with the arrears badge), reimbursements (**Talangan**), incidental envelopes (**amplop**) with who-gave-what ([ADR-034](./ADR/034-envelope-participation.md)) and pass-through (**Titipan**), and optional receipt photos. It grew past the loop twice: [ADR-032](./ADR/032-two-level-navigation.md) made it the whole information architecture (five footer slots, Riwayat's tabs, dialogs for edits, paged and searchable lists), and backups ([ADR-012](./ADR/012-backup-and-export.md): zip download, daily dumps, in-app restore) moved in from M8. |
| **M7 Public report** | `v0.7.0` | 7 | The public report a neighbour opens from one unguessable link: a server-rendered page and a monthly PDF, each month shown as it ended and the running month as it stands ([ADR-035](./ADR/035-public-report.md), [ADR-037](./ADR/037-report-shows-the-month-as-it-ended.md)) - balance, cek kas, per-pos balances and what is owed to members, then the month's transactions (filterable), dues and envelopes; `noindex`, a link the treasurer can replace. Around it: Pindah pos ([ADR-036](./ADR/036-moving-money-between-purposes.md)), the move of Talangan and Iuran onto [ADR-032](./ADR/032-two-level-navigation.md)'s screens, Riwayat's filters, and one app column for phones and tablets. |
| **M8 Audit & e2e coverage** | `v0.8.0` | 8 | Every PRD requirement and treasurer operation mapped to the layer that tests it (Go, Vitest, Playwright) in a hand-kept `web/e2e/COVERAGE.md`, and the gaps closed: each operation gets at least one Playwright journey, while edge cases stay in the faster layers. E2E joins CI the way Balances does it, with an `@smoke` tier gating each PR and the full suite run nightly. Alongside it, an audit of docs-vs-code drift, the security surfaces (auth, the public report, uploads, restore), dead code and dependencies. The Excel workbook ([ADR-012](./ADR/012-backup-and-export.md), [#328](https://github.com/kerti/uruni/issues/328)) was **parked** on 2026-10-07: optional per the PRD, unscheduled, and possibly never built. |
| **M9 Self-host & deploy** | `v0.9.0` | 9 | Dockerfile, compose, Caddy, `SELF-HOSTING.md`, pinned `URUNI_TAG`. Hardening for a real operator. |
| **M10 Production readiness** | `v0.10.0` | — | Everything a real treasurer's instance needs before `v1.0.0`: code health (strict decoding, bounded uploads, streaming backups, a wire contract), an attested release build with SBOM and provenance, the 12-month dues grid ([ADR-044](./ADR/044-twelve-months-of-dues.md)), the public demo on Fly ([ADR-045](./ADR/045-a-public-demo-on-fly.md)), and words any group would recognise. |
| **M11 One way to do each thing** | `v0.11.0` | — | The alpha.6 UX sweep: one row per movement, dues status you can act on, one confirm, cancel, toast and back pattern, and a reconciliation status scoped to the count it came from. |
| **M12 Cross-project conventions** | `v0.12.0` | — | Uruni as the canonical example its sibling projects copy: one port grid across all of them ([ADR-052](./ADR/052-one-port-grid-across-sibling-projects.md)), `react-router` 8, one `make gen`, a `make preview` of the release build, and the same runtime image. |
| **M13 Off-site backups** | `v0.13.0` | — | The daily dumps leave the host from inside the app: age-encrypted client-side and uploaded to the treasurer's own S3-compatible bucket, caught up after any outage, restorable from the bucket, with no cron job or shell work on the host ([ADR-053](./ADR/053-off-site-backups-to-s3.md)). |
| **M14 Tech/product alignment** | `v0.14.0` | — | Balances, Uruni and Afloat behave the same wherever the job is generic (backups, off-site, auth, logging), with Uruni as the reference. First: one backup button that works with or without off-site storage, and a bucket that never goes stale ([ADR-056](./ADR/056-one-backup-button-and-a-bucket-that-never-goes-stale.md)). |
| **Production** | `v1.0.0` | — | First real, maintained deployment for a live treasurer. Migration immutability begins; upgrade contract goes live. **Gate:** the backup importer's format upgrade chain ships in or before this release ([ADR-012](./ADR/012-backup-and-export.md)). |

★ **M6 is the real milestone to aim for** — everything before it is scaffolding toward the moment the treasurer can record → see balance → reconcile on her phone. The private pilot started at `v0.6.0` and has run on real data since.

## Definition of done (per milestone)

Builds clean · tests pass (money/reconciliation especially) · matches PRD + design tokens · Indonesian, sentence-case copy · no scope creep · `Decisions.md` updated if anything was actually decided · a tag cut with auto-generated notes + a short non-technical digest.

## Release hygiene (learned from Balances)

- **Label each PR at creation** (`enhancement`/`bug`/`documentation`/`dependencies`) **and assign its milestone** — unlabeled PRs fall through the auto-notes.
- **One migration file until `v1.0.0`** — `00001_schema.sql`, edited in place, never a second file (ADR-025). Nothing to renumber; `make db-reset` after pulling a schema change.
- **Bump the pinned `URUNI_TAG` before tagging**, not after — the tagged tree must recommend itself. The `# Uruni vX.Y.Z` comment heading `docker-compose.yml` moves with it (a test fails if they differ).
- **Pushing the tag drafts the release** with `docker-compose.yml`, `Caddyfile` and `env.example` (the repo's `.env.example`; GitHub refuses a leading dot) attached (`release.yml`, after the image). Finish it by hand: `gh release edit <tag> --title "vX.Y.Z - <name>" --notes-file <digest> --draft=false`.
- **Release notes are a non-technical digest** (Added / Fixed / Behind the scenes) with the raw changelog folded beneath — written for a treasurer, not a developer.
- **Never tag a red `main`.**

## Public-repo hardening

The repo is **already public**, so this stopped being a pre-flight checklist and became a status. What is still open is tracked as an **issue** — nothing below is a to-do that lives only in this file.

**Done**, and verifiable where it lives rather than listed here: branch protection, Private Vulnerability Reporting and the release labels are the repo's GitHub settings; the `NOTICE`, the pii-guard's licensing exemptions, `web/dist/.gitkeep`, the image owner, the pure-Go SQLite driver and the SHA-pinned Actions are in the tree.

**Nothing open.** Anything found later is an issue, not a line here.

**Coverage needs a token after all.** Codecov rejects tokenless uploads even from a public repo (`Token required - not valid tokenless upload`), and the action defaults to not failing the build — so uploads died silently through M1.1–M1.2 with no report, no PR comment and no hint in a green CI. `CODECOV_TOKEN` is now a repo secret and `ci.yml` passes it as an input (2026-08-10).

**Standing, not a task.** *"Scrub for real names, figures and local paths"* is never closed — the pii-guard enforces it on every commit ([ADR-020](./ADR/020-dev-environment.md)).

## Deliberately NOT doing (staying small)

Balances is a bigger app and carries machinery Uruni should *not* copy wholesale:

- **One environment**, not preview/demo/production — the maintainer's instance is the only deploy target, plus the public demo that follows each release ([ADR-045](./ADR/045-a-public-demo-on-fly.md)).
- **No elaborate QA invariant matrix**: no IDs, `covers:` annotations or generated coverage gate. M8's coverage map is one hand-kept table, and the money/reconciliation core still gets real, non-negotiable test coverage.
- **No multi-currency/decimal** — Uruni is IDR-only, so `int64` is correct and simpler (Balances needs decimals for FX/investments; that complexity doesn't apply here).
- **No OAuth/central accounts** — Balances added local auth *for* self-hosters after starting on Google OAuth; Uruni is self-host-only, so it starts and stays on local auth.

## Live state — where we are

There is **no `HANDOFF.md`** and no standalone status doc. The live board is **GitHub**; docs may point to it, never copy it. Homes for each kind of state:

- **What's in flight / the cursor** → the current **GitHub milestone** and its open issues (`gh issue list --milestone <current>`).
- **What changed** → issues + PRs + GitHub Releases.
- **What's next / the sequence** → this roadmap + open issues.
- **Standing decisions no issue or ADR owns** → [`Decisions.md`](./Decisions.md).
- **You-are-here** → the one status line below (changes ~once per milestone; never holds shipped detail).

**Status:** M13 (off-site backups) is done (`v0.13.0`); **M14 (tech/product alignment)** is in progress, then **Production**. What is in flight lives on the board, not in this line.
