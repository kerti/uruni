# Uruni — Decisions Log

*A running record of what we've decided and why. Anything here can still change.*

Last updated: 2026-12-26 (mail is back, for backups only)

## What belongs in this file

This is **not** a journal of every choice made in every PR — that way the file grows without bound and nobody reads it. Three homes, and only one of them is here:

- **Architectural or cross-cutting** → an **[ADR](./ADR/README.md)**, numbered and permanent.
- **The reasoning behind one slice's implementation choices** → **the PR body**, which is durable, searchable (`gh pr view <n>`), and attached to the diff it explains. It does not get copied here.
- **Standing decisions that outlive their PR and that no ADR owns** → **here**, a few lines each, linking to the PR or issue rather than restating it.

Same rule as the board: a doc may *point at* GitHub, never duplicate it.

## Related documents

- [`Positioning.md`](./Positioning.md) — the full product thesis and one-page positioning.
- [`../README.md`](../README.md) — public/contributor-facing framing, principles, non-goals.
- Treasurer interviews (spoken guide + completed interview #1) and the original Product Brief are kept in the **private working vault**, not this repo — the interview contains a real person's answers and must not go in a public, AGPL repo.

---

## Interview #1 findings (2026-08-01)

Respondent: a treasurer of ~2–3 months, looking after a work-unit (office room) fund. Small group: 8 people (was 10, may fall to 6). ~Rp 1–2 million/month. Records in a shared **Google Sheets** everyone can see; laptop-based today but *wants* mobile.

**What overturned our assumptions:**

- **The #1 pain is reconciliation, NOT chasing.** Her most-hated task is making the recorded balance match the real money. Money lives in two places — cash wallet + a **personal bank account** where kas is mixed with her salary/personal spending — and the main kas is mixed with incidental funds. People take cash to shop and forget to record it. Leftover incidental money is confusing to fold back in. This is the real job to be done.
- **Chasing late payers is NOT a pain.** She explicitly says nagging is fine ("enak-enak aja"); small group, everyone pays right after payday, in-person nudge works. → **Drop reminders/WhatsApp-chasing from the core.** (My earlier "chasing is the killer wedge" hypothesis was wrong for this persona.)
- **Transparency is already solved and low-priority for her — but must still exist.** Nobody asks "where's the money" because everyone sees the Sheet. She's never feared suspicion. But she names a **moral burden** ("beban moral") of holding shared money, and insists transparency stay a feature out of responsibility. → Transparency is *table stakes / hygiene*, not the emotional hook.
- **The emotional core was slightly wrong.** Not "fear of being suspected." Her peace of mind comes from **"when the recorded amount matches the actual money."** Reframe the core feeling around *reconciled = calm*, and her wish "tidak usah berpikir" (not having to think).

**What it confirmed:**

- Reluctant, accidental treasurer — exactly the target. ✔
- Small groups first. ✔
- Mobile-first is right *and* is the wedge vs Google Sheets: "memudahkan pencatatan transaksi di manapun" — quick capture from the phone, anywhere. ✔
- Both fund types (routine kas + incidental) are real. ✔
- No privacy concern from her at all (Q32). Handoff = "just hand over the Sheet and the money." Backup = "safe, it's all in Google Sheets."

**New concrete requirements surfaced:**

- **Per-member tiered dues** by rank (pelaksana 50k / fungsional pertama 70k / muda 80k / madya TBD). Amounts vary and change.
- **Two money locations** (cash + bank) that must be tracked and reconciled; real-world problem is kas sitting in a *personal* account mixed with private money.
- **Separate-yet-pooled purposes**: kas utama vs kas insidentil are physically merged, which *causes* the confusion. App should let her tag money to a purpose while it lives in one balance, and cleanly roll incidental leftovers into the main kas.
- **Pass-through**: some collected money is forwarded up to the "kas bidang" (parent org). Model needs "collect → forward."
- **Reimbursements are frequent and receipt-light.** People front small amounts (parkir 2rb, tempe 3rb) and claim back, often with no receipt. → Fast reimbursement entry; **receipts optional, never required.**
- The bar to switch off Google Sheets: it must be **simpler**, not more complex ("kalau malah bikin tambah rumit" = the dealbreaker).

---

## Decisions (updated)

1. **Purpose** — a small tool for the accidental treasurer of a community's shared fund. Not an RT operating system. *(confirmed)*
2. **Primary job to be done** — *keep the recorded balance matching the real money, with the least possible thinking.* Reconciliation + effortless capture is the core, above everything else. *(revised — was "transparency/anti-suspicion")*
3. **Emotional core** — *tenang karena catatan selalu cocok dengan uang yang ada* ("calm because the records always match the money"). Speaks to the moral burden, not a fear of suspicion. *(revised)*
4. **Monetization** — none, ever. Free forever. *(confirmed)*
5. **Data stance** — the project runs no data-harvesting production service. *(confirmed as a principle)*
6. **Architecture — DECIDED (2026-08-01): client-server, self-hostable only.** A mobile app talking to a community's **own always-on Uruni server** (single source of truth in the cloud). Chosen after interview #2 clarified she distrusts sync/offline ("which copy is valid?"), wants a server so a lost/broken phone loses nothing, and — crucially — **no longer needs Google Sheets** (she doesn't use it for herself and members never read it). This kills the Sheets-as-database and all local-first/offline options. Uruni the project **runs no production service and holds no data**; communities self-host. Reliability now depends on the host, so ship easy deploy (Docker/one-click) + backup guidance. *(was open → resolved)*
7. **Visibility** — treasurer's tool; the shared ledger drops to an **optional, on-demand export** (members never read it; kept only for moral-duty transparency). *(refined — demoted)*
8. **Fund model** — unified balance with **taggable purposes** (kas utama, kas insidentil, pass-through to kas bidang) and a clean way to roll incidental leftovers into the main kas. **Per-member tiered dues.** *(expanded)*
9. **Receipts** — optional, never required. Fast reimbursement flow. *(new)*
10. **Scope discipline** — hard "no feature creep" rule. **Drop reminders/chasing from the core** for now (revisit only if a larger-group persona validates it). *(refined)*
11. **License direction** — **AGPL-3.0** (consistent with "Balances"). Now an even better fit: with a self-hosted server, the network clause means anyone who modifies Uruni and offers it over a network must share that source. ~~App-store nuance for the mobile client to resolve at ship time.~~ **Moot as of ADR-008** — the client is a PWA served from the same origin, so there is no app-store distribution and no store-policy/AGPL tension to resolve. Copyright notice lives in `NOTICE`. *(reinforced; app-store caveat retired 2026-08-09)*
12. **Design language** — keep it *simpler than a spreadsheet* and reliable enough to replace it. **Downgrade** the emotional-context UI ("2 birthdays · 1 graduation") from signature to nice-to-have; **elevate** one-tap capture + an always-honest running balance + a reconciliation check as the signature. Plus Jakarta Sans / soft palette still fine, low priority. *(revised)*
14. **Adoption model (new, accepted trade-off)** — self-hosting means the reluctant treasurer needs a technical helper to run her instance. Interview #1's user has one. Uruni targets communities with access to someone technical; it is explicitly **not** a tap-to-install consumer app. Consistent with "don't generalize too hard."
13. **Build plan** — built with Claude Code in a separate repo (folder TBD). *(unchanged)*

---

## Architecture — resolved (was the big open question)

Interview #2 settled it. She distrusts sync/offline (won't reason about "which copy is valid"), wants an always-on server so a lost phone loses nothing, and doesn't need Google Sheets at all (never uses it herself; members never read it). Decision: **client-server, self-hostable only** — see Decision 6. The principle ("hold nothing") wins over the persona's convenience, accepting the adoption trade-off (Decision 14): the treasurer needs a technical helper to host, and interview #1's user has one.

## Open questions — resolved (2026-08-08)

Adit's answers, now reflected in the PRD:

- **Deployment:** prebuilt Docker images + a `docker compose` template (add TLS/reverse-proxy, e.g. Caddy, since the public report link needs HTTPS). Hosts pull, don't compile.
- **Backup:** full-data **JSON export** (canonical, restorable via import); optional **Excel workbook** as a human-readable secondary format.
- **Auth:** **local auth** for the single treasurer in v1 — self-contained, no per-instance external IdP setup. OIDC/OAuth optional later. (Reasoning: OAuth would reintroduce per-host credential friction; the public report page is unauthenticated anyway.)
- **Client platform:** **PWA** — installable, no app store; also dissolves the app-store licensing nuance.
- **Offline:** the app is **deliberately unavailable when disconnected** — no queue, no local store, no "which copy is valid?" ambiguity. Live connection required. (Per user preference over offline capability.)
- **Dedicated (non-personal) kas account:** deferred — "not now, maybe later."
- **Persona coverage:** n=1 accepted; no further interviews required before building.

### New decision — public shareable report (amendment 2026-08-08)

A **public, unauthenticated report page** at a stable, unguessable link. Treasurer shares it once; valid for the life of the app (no rotation). Controls to pick the month and which reports to show. Safeguards: long random slug + `noindex`; treasurer chooses what's shown (aggregate by default, per-member payment status opt-in, since the page is public); optional "regenerate link" as a leak escape hatch. This partially revives transparency (previously demoted) but *without* member accounts — consistent with "no member portal."

## Resolved (2026-08-08, second pass)

- **Public report defaults:** show **everything**, with filters (month, purpose, member, in/out, dues status) so a public viewer can sift easily. Accepted trade-off: names + payment status are publicly visible.
- **Backup cadence:** manual JSON download **plus** optional host-enabled scheduled server-side dumps **plus** optional email delivery of periodic backups (needs SMTP). *Superseded 2026-09-28 - see "Backups are one zip, restored in the app" below.*

No product-level open questions remain.

## Technical design (separate doc — started 2026-08-08)

Implementation choices live as ADRs in [`ADR/`](./ADR/README.md), kept out of the PRD so the product spec stays stable; [`Tech-Design.md`](./Tech-Design.md) holds the framing around them (constraints, stack at a glance, topology, what's still open) and indexes the set. **Stack confirmed 2026-08-08:** **Go** backend (single origin — serves the API, server-renders the public report, and serves the React bundle embedded via `embed.FS`) + **React** SPA (Vite, PWA) — chosen for AI-codegen accuracy and to mirror Balances · **sqlc** over **SQLite** (Postgres/Neon optional) · integer-only (`int64`) money · Go sessions + argon2id auth (OIDC later) · minimal PWA, no offline data · Caddy TLS · single Docker image + GHCR · local-volume receipt photos · JSON/Excel/scheduled/email backups · Indonesian-first i18n · `go test`/Vitest/Playwright with reconciliation math as the priority target. Dev keeps frontend/backend separate (Vite HMR + Go, proxied). Infra: product is provider-agnostic; the maintainer's own hosted instance is a separate reference deployment kept out of the repo (ADR-016).

Design system: [`Design-System.md`](./Design-System.md) created 2026-08-08 — **Tailwind + shadcn/ui + lucide** (own-your-code, CSS-var theming, training-dense), **Plus Jakarta Sans** (self-hosted), **Sage palette** (Forest `#1F5D50` primary, Sage accent, Cream bg (near-grey `#F3F3F2` since 2026-11-03, so Forest stands out), terracotta `#C96C4A` for "selisih", green `#2E7D5B` for reconciled "cocok"), soft rounded, mobile-first, integer money formatted `id-ID`.

Repo guardrail: [`../CLAUDE.md`](../CLAUDE.md) created 2026-08-08 — for Claude Code, encoding the prime directive (stay small), the non-negotiable engineering rules (int64 money, immutable ledger, offline-unavailable, local auth, data minimization, self-host simplicity, Indonesian-first), proposed repo layout, dev workflow, and the supervised vertical-slice build order (scaffold → data model → money/reconciliation+tests → API → auth → UI → public report → backup → deploy). Lives at the repo root.

## Release, CI & versioning (decided 2026-08-08)

GitHub public repo, AGPL-3.0, **GitHub Actions** CI, release by **pushing tags**. See Tech-Design ADR-017 (CI/CD) and ADR-018 (release & versioning), and [`ROADMAP.md`](./ROADMAP.md) for milestones. Summary: GitHub Flow + squash-merge · batched tag-driven SemVer pre-releases · auto-notes from PR labels + a non-technical digest · version = the operator upgrade contract (patch/minor/major/new-repo) · one goose migration file edited in place through `0.x` and frozen at the first production deploy ([ADR-025](./ADR/025-one-migration-file-until-1.0.md), superseding ADR-018's renumber-at-merge) · `0.x` breaking-rides-minor.

## Learnings applied from Balances (the maintainer's prior app)

Read Balances' docs (`docs/adr`, `docs/agents/{sdlc,release}.md`) 2026-08-08. What Uruni **adopts**: its release/SDLC/versioning system (above) almost wholesale; goose renumber-at-merge (since dropped — [ADR-025](./ADR/025-one-migration-file-until-1.0.md)); pinned self-host tag bumped pre-tag; non-technical release digest; secret-scanning/CodeQL/Dependabot on a public repo. What Uruni **deliberately scales down** (prime directive): one deploy target (no preview/demo/production split), no elaborate QA invariant matrix (money/reconciliation still fully tested). What Balances **validates** for Uruni: `int64` (Balances needs decimals only for FX/investments — inapplicable here) and **local-auth-first** (Balances started on Google OAuth then *added* local auth specifically for self-hosters; Uruni is self-host-only, so it skips OAuth entirely). Reference: [[balances-reference]].

## Dev tooling written before the code (decided 2026-08-09)

The `Makefile` was written **before** the scaffold, and the scaffold now follows it rather than the other way round. Rationale: tooling is easier to reason about than the code it drives, and pinning the surface first stops slice 1 from inventing subcommand names ad hoc. Captured as **ADR-019** (CLI surface: `uruni serve | migrate up|down|status | create-user | seed-e2e | version`, env-var config, `/healthz`) and **ADR-020** (one `make setup` entry point; guards committed).

Adapted from Balances, deliberately **not** copied wholesale — dropped `gen-ts-types` (ADR-002 rules out cross-boundary generation in v1), `upgrade-contract` (ADR-017 defers it), the QA invariant matrix, `licenses`, `brand`, and the dev Postgres container (SQLite needs none). Two changes were **fixes**, not preferences, and are worth carrying back upstream if Balances ever gets revisited:

1. **Agent config is committed and portable.** Balances keeps its entire Claude Code setup in a gitignored `.claude/settings.local.json` full of absolute paths, so a clone reproduces none of it. Uruni commits behaviour to `.claude/settings.json` + `.claude/hooks/*.sh` addressed via `${CLAUDE_PROJECT_DIR}`; only personal approvals stay local.
2. **Session start no longer hijacks the branch.** Balances' `SessionStart` hook runs `start-task` on any clean tree, and `start-task` ends in `git checkout main` — so opening a session on a clean feature branch silently moves you off it. Uruni's only fast-forwards when already on `main`.

The **pre-commit PII guard** carries over unchanged in spirit and matters more here: Uruni is developed against a real community's fund, and the repo is public AGPL. The denylist stays local because the terms themselves are the PII.

## Pre-commit vet of the tooling commit (2026-08-09)

The docs/tooling/CI skeleton was reviewed before its first commit. Most of it stood; these are the calls that came out of it and aren't recorded anywhere else.

1. **`README.md` was the pre-pivot draft and has been rewritten.** It still claimed *local-first, records on the treasurer's own device*, advertised reminders/payment-chasing, and said the licence was "to be finalized (MIT or Apache-2.0)" — contradicting Decision 6 (client-server, self-hostable only), Decision 10 (reminders dropped), and Decision 11 (AGPL-3.0) respectively. It was the only public-facing doc still describing the killed architecture. Rewritten against `Positioning.md` + `PRD.md`, and it now names the connection-required rule explicitly rather than leaving "local-first" to imply the opposite.
2. **CI abstains until there is code to check.** `ci.yml`/`codeql.yml` gained a `preflight` job that skips the backend/frontend jobs while `go.mod` and `web/package.json` don't exist. ADR-019 deliberately wrote the tooling first, which otherwise means `main` is red from the tooling commit until M1 lands — and "never tag a red `main`" is worthless if red is the normal state. Inert once M1 lands.
3. **`golangci-lint-action` moved v6 → v8.** `.golangci.yml` is schema v2, which only golangci-lint v2 reads; action v6 drives v1 and would have ignored the config silently. The version is now pinned in both `ci.yml` and the `Makefile`, and `make doctor` compares the local binary — the drift this catches is precisely what `make check` promises not to have.
4. **The release image was unusable as shipped.** Three separate faults: no `VERSION` build-arg, so `uruni version` would report `dev` for every tag and ADR-018's upgrade contract would be unverifiable; `/data`, `/uploads`, `/backups` absent from the image, so Docker would seed each named volume `root:root` and the nonroot binary could not open SQLite for writing; and Go pinned to 1.23 (EOL). Also now builds `linux/arm64` — cross-compiled via `$BUILDPLATFORM` + `GOARCH` rather than QEMU, which `CGO_ENABLED=0` (ADR-004's pure-Go driver) makes free.
5. **`healthcheck` added to the CLI surface** (ADR-019). Distroless has no shell and no curl, so a container `HEALTHCHECK` has nothing to call but the binary itself. Accepted as a real addition to a table that says "and nothing else" — one subcommand, no user-facing surface, and ADR-019 had already committed to `/healthz` being what "any container healthcheck" uses.
6. **`web/dist/.gitkeep` was unaddable.** `.gitignore` used the directory form `web/dist/`, which stops git descending and makes a `!` negation unreachable — while `CONTRIBUTING.md` instructs committing that exact file so `//go:embed web/dist` compiles on a fresh clone. Now `web/dist/*` + `!web/dist/.gitkeep`.
7. **The pii-guard now exempts licensing files.** `make hooks-install` seeds `.pii-patterns` with the maintainer's git identity, and AGPL's applying-notice wants that same name as the copyright holder — so the guard would have blocked the project from stating its own copyright. `LICENSE|NOTICE|COPYRIGHT|THIRD-PARTY-NOTICES|web/licenses/*` join the existing exemption, and the notice lives in a new `NOTICE` file rather than by editing the verbatim licence text.
8. **Two guards were narrower than they read.** The `PreToolUse` push gate only matched commands *starting* with `git push`, so `make check && git push` bypassed it; and `make web-stop` ran a bare `pkill -f 'npm run dev'`, which kills every other project's dev server on the machine (it also didn't match vite's real argv — npm execs the resolved script, not the `.bin/` shim). Both now anchored properly, the latter to `$(CURDIR)`.

### Third-party attribution — open, due at M1 (2026-08-09)

Uruni goes **out** under AGPL-3.0; the question is what comes **in**. Everything the stack calls for is permissive — Go stdlib (BSD-3), `modernc.org/sqlite` (BSD-3), goose (MIT), React / Vite / Tailwind / Radix / shadcn-ui / Phosphor (MIT) — so there is no inbound-vs-outbound licence conflict to resolve, and no copyleft dependency forcing anything. M7 adds `go-pdf/fpdf` (MIT) and a subset of Noto Sans (OFL-1.1) embedded for the report PDF ([#378](https://github.com/kerti/uruni/issues/378)); OFL travels as `internal/report/fonts/OFL.txt` beside the font, inside the binary. **Confirm this at M1 rather than assuming it**, since it is the moment `go.mod` and `package-lock.json` first exist.

What *is* an unmet obligation: MIT and BSD both require their copyright notice to travel with redistributions, and the release artifact is a single binary that **embeds the built SPA** — so shipping the image redistributes bundled MIT-licensed JavaScript with no notice attached. This is unresolved, not decided:

- The Balances-derived `licenses` make target was dropped as scope (see below), yet `.githooks/pre-commit` already exempts `THIRD-PARTY-NOTICES` and `web/licenses/*` from the PII guard. The guard is ready for an artifact nothing currently generates — deliberate, but the two facts read as a contradiction until this is settled.
- **Nothing is due before M9/first release**, since there is no distributed artifact until then. It does not block this commit or M1.
- Cheapest resolution consistent with staying small: a generated `THIRD-PARTY-NOTICES` (e.g. `go-licenses` + `license-checker`) produced at release time, not a hand-maintained file. Decide at M9.

Left open on purpose: **narrowing `Bash(git checkout *)`** in `.claude/settings.json`, which auto-approves `git checkout -- .` and can destroy uncommitted work with no prompt. Wants a human hand on the permissions file. *(applied by the maintainer 2026-08-09.)*

## ADRs are one file each (decided 2026-08-09)

`Tech-Design.md` had grown to 251 lines carrying twenty ADRs inline, and the ADR count only goes up from here — every slice from M2 on adds decisions. Split into [`ADR/`](./ADR/README.md), one file per decision (`NNN-slug.md`), with `Tech-Design.md` kept as the framing and index: constraints, stack at a glance, production topology, open questions, deferred.

Why keep `Tech-Design.md` rather than fold it into `ADR/README.md`: the non-ADR content needs a home, and ~10 files across docs, CI and the Makefile already reference decisions as "Tech-Design ADR-0NN" — that phrasing stays true. ADR bodies moved verbatim; the only edits were the added status line and cross-ADR references turned into links.

**Mutability rule, decided in the same PR.** The first draft of this said simply "supersede, never rewrite" — too rigid for twenty decisions that are still prose with no code behind them, and it would have forced the pending SQLite/Postgres grill to mint a superseding ADR before a single query exists. Split in two instead:

- **Numbers are permanent** — never reused, never renumbered. 73 bare "ADR-0NN" mentions across the repo depend on that.
- **Text is editable while an ADR is tagged `draft`**, meaning no code implements it. The tag comes off in the PR that implements it, and from then on the decision changes only by a superseding ADR. Migrations go the other way (ADR-025: one file edited in place through `0.x`, frozen at the first production deploy).

Enforcement is one line in `CLAUDE.md`'s definition of done: a slice drops the `draft` tag from every ADR it implements. At the split, **six were already implemented** by the tooling that shipped ahead of the code — 009 and 010 (`Caddyfile`, Dockerfile, compose), 016 (provider-agnostic packaging, no `deploy.yml`), 017 and 018 (workflows, release-notes config, branch protection), 020 (`Makefile`, committed guards) — and the other fourteen are `draft`.

## SQLite is the only engine through 0.x (decided 2026-08-09)

The first of three planned ADR grills — the cluster asking whether "keep SQL portable so Postgres is a config swap" ([ADR-004](./ADR/004-database-sqlite-only.md) + [ADR-005](./ADR/005-data-access-sqlc.md)) earns its cost. It does not. **sqlc generates per engine**: placeholders differ (`?` vs `$1`), generated types differ, so query files can't be shared — dual support means two schema dirs, two query dirs, two generated packages and a hand-written interface over them, a second data layer for the trust core. goose migrations don't port either. And `make check` would never have run Postgres, so the promise was unverified — an assertion the repo was nonetheless publishing to operators in four places (`.env.example`, `docker-compose.yml`, `SELF-HOSTING.md`, ADR-019's config table). Run pre-code, so it cost nothing to act on.

Five decisions came out of it:

1. **SQLite only through `0.x`.** `DATABASE_URL` is deleted, not deprecated. Postgres returns only via a superseding ADR with real demand behind it.
2. **Portability moves from the SQL layer to the data layer.** [ADR-012](./ADR/012-backup-and-export.md)'s versioned canonical JSON export + import *is* the engine-migration path, which promotes its import half from disaster-recovery convenience to load-bearing, with a required round-trip test. (Worth remembering when grill A comes for the backup surface — that's one mechanism in M8 that just became non-optional.) The honest cost: no exit ramp exists until M8 ships.
3. **The schema now uses SQLite properly**, not a portable subset — `STRICT` tables above all, since without them SQLite will store `"1000.50"` in an INTEGER column, which ADR-006's int64 rupiah cannot tolerate.
4. **sqlc survives, but its rationale was rebuilt.** Its stated context was dual-engine targeting; that premise died, so it now stands on money-code safety alone — explicit reviewable SQL, generated types, a fakeable `Querier`. Accepted cost: sqlc's SQLite engine is younger than its Postgres one, so a query it can't parse drops to hand-written `database/sql` rather than bending the schema.
5. **A single `*sql.DB` with `SetMaxOpenConns(1)`**, plus WAL / `busy_timeout` / `foreign_keys` / `synchronous=NORMAL`. Serializing everything makes `SQLITE_BUSY` structurally impossible — no retry logic and no intermittent failure in the ledger — at the cost of the public report queueing behind a write. Upgrade path if latency ever proves it matters: split writer(1)/reader(N) pools under WAL.

**Process note.** 004, 005, 012 and 019 are `draft`, so all four were edited in place per the mutability rule above. [ADR-016](./ADR/016-deployment-targets-reference-infra.md) is *implemented* and said the product ships "SQLite or any Postgres" — handled as a dated **erratum** striking three words rather than a superseding ADR, on the grounds that the clause was illustrative evidence for provider-agnosticism, not the decision, and the decision is unchanged. Issue #8's demo environment needs a superseding ADR of its own; it claims a number when that ADR is written, not before.

**Downstream:** issue #8 is unblocked — Fly.io with SQLite on ephemeral disk, no Neon, exactly as it proposed.

## Live state — no HANDOFF file (decided 2026-08-08)

Uruni leans on GitHub issues/PRs from the start, so there is **no standalone `HANDOFF.md`** (Balances' HANDOFF drifted to ~488 lines duplicating PRs/release notes before it was gutted — avoided here by not starting one). The four jobs it did are homed explicitly: **cursor / in-flight** → current GitHub milestone + open issues; **what changed** → issues + PRs + Releases; **standing decisions no issue/ADR owns** → this file; **you-are-here** → a single status line in `ROADMAP.md`. Rule that prevents drift: a doc may *point to* the GitHub board, never *copy* it. Build approach: seed repo with docs, then supervised **vertical slices** (data model → money/reconciliation + tests → API → auth → UI → public report → backup → deploy), reviewing between slices rather than full-auto.

## Language boundary: operator English, treasurer Indonesian (decided 2026-08-10)

The CLI, its errors and the server logs are the **operator's** surface and are **English**, like the self-hosting docs. **Indonesian is the treasurer's surface** — the SPA and the public report ([ADR-014](./ADR/014-localization-indonesian-first.md), still `draft`, now says so). Settled in review on [#14](https://github.com/kerti/uruni/pull/14) after the M1.1 scaffold shipped Indonesian CLI errors; [#11](https://github.com/kerti/uruni/issues/11)'s acceptance criteria were corrected to match.

## Dependency licences stay permissive (checked at M1.1, Go side at M1.3)

Audited on [#14](https://github.com/kerti/uruni/pull/14) and again on [#17](https://github.com/kerti/uruni/pull/17) once Go had dependencies — goose is MIT, `modernc.org/sqlite` and its support modules BSD-3, the rest of the transitive Go set MIT/BSD-3/Apache-2.0; the npm tree is MIT/ISC/Apache-2.0/BSD/0BSD/CC0/BlueOak plus OFL-1.1 (font) and MPL-2.0 (`lightningcss`, a Tailwind build-time dependency, AGPL-compatible and not linked into the binary). **Nothing copyleft-incompatible with AGPL-3.0 may land**; re-check when a dependency is added, not on a schedule.

*The scaffold's own implementation choices — oxlint, the trimmed shadcn install, dark mode off, the self-hosted font, the `all:` embed prefix — live in [#14](https://github.com/kerti/uruni/pull/14)'s body, per the rule at the top of this file.*

## Exactly one variable is a boot gate, and errors never echo a credential (decided 2026-08-10, gate moved 2026-09-02)

Two calls made building the CLI's runtime config ([#11](https://github.com/kerti/uruni/issues/11), [ADR-019](./ADR/019-cli-surface-and-runtime-config.md)):

1. **One required variable is checked in `config.Load()`, so it gates *every* subcommand, not just `serve`** — it is the "did the operator edit `.env` at all?" check, and unset fails the same way the `.env.example` placeholder does. The cost is real and accepted: a bare `go run ./cmd/uruni healthcheck` outside `make` (which exports `.env`) needs the variable. The alternative — a second, laxer config path for the operator tools — buys a debugging convenience by adding a way to run the binary un-configured, which is the thing being prevented. **That variable is `URUNI_BASE_URL` as of [#119](https://github.com/kerti/uruni/issues/119).** It was `URUNI_SESSION_SECRET`, which M5 proved nothing reads — the session cookie is an opaque token with all its state in the `session` table, so there was never anything to key. A wrong base URL fails visibly, as a report link that works nowhere but the operator's own browser; a wrong session secret produced nothing at all.
2. **A config error names the variable but never prints its value, for `SMTP_URL`** (since removed with emailed backups, #327 - the rule stands for any credential-bearing variable added later). It carries a password, and a boot failure is precisely the output an operator pastes into an issue. Everything else (`URUNI_BASE_URL`, `PORT`, the log variables) *does* echo, because seeing what was actually read is the difference between a one-minute fix and a puzzle. Same rule as [ADR-022](./ADR/022-logging-slog.md)'s "log IDs, not names or amounts", applied to errors rather than logs.

Also closed here: the **third** of the three release-image faults recorded above under CI hardening. `VERSION` was wired at that point but `COMMIT` was not, and `.dockerignore` keeps `.git` out of the build context — so Go's own VCS stamping had nothing to read and every tagged image would have reported `commit unknown`. It now has a build-arg of its own, filled from `github.sha`; a local `go build` has the mirror-image situation (no stamp, readable `.git`) and falls back to `debug.ReadBuildInfo`.

## Test data is generic English, and that is not the Bahasa rule bending (decided 2026-08-13)

`CLAUDE.md`'s "Bahasa Indonesia first" rule covers **the treasurer's surface** — the SPA and the public report. It was never about fixtures, and M3's tests had drifted into using Indonesian fund, member, account and purpose names because the domain they model is Indonesian.

Test data is now **generic English**: `Test Fund`, `Jane`, `Cash`, `Bank Account`, `Main`. Two reasons, neither of them style. Person-shaped names in a public AGPL repo are exactly what the pii-guard exists to keep out, and they arrive through the one door it cannot watch — a fixture nobody thinks of as data about anyone. And a Go identifier outlives the string it was named for: `sri := createMember(..., "Jane")` passes every test while reading worse than either name alone, which is how [#50](https://github.com/kerti/uruni/pull/50) found half its work.

The schema has used English identifiers since M2 ([ADR-024](./ADR/024-schema-conventions.md)); this is the same rule reaching the values underneath them. Indonesian stays where it belongs: [ADR-014](./ADR/014-localization-indonesian-first.md)'s UI labels and translation files.

## The one-fund rule is policy, and it needs a lock to be true (decided 2026-08-13)

M4's planning pass had to answer [#61](https://github.com/kerti/uruni/issues/61): who owns first-run setup. The slice-level reasoning lives in [#64](https://github.com/kerti/uruni/issues/64) and its PR; two things outlive it.

**"At most one fund" is an application-level refusal, deliberately not a schema constraint.** PRD §6 keeps multiple funds open at the *model* level, and a `CHECK` would need a migration to lift. The cost is that the refusal has no schema backstop, unlike `ErrOpeningBalanceExists` and `ErrReimbursementAlreadySettled` — whose Go pre-checks sit on a `UNIQUE` index that is the real guarantee. `SetMaxOpenConns(1)` protects one `*sql.DB`, not one database file, and nothing stopped a second `uruni serve` against the same one. So the guard gets a real backstop: a single-instance lock in `serve` ([#62](https://github.com/kerti/uruni/issues/62)), which also makes honest every other "`SetMaxOpenConns(1)` makes this safe" comment already in the tree.

**Receipt photos belong to M6** ([#73](https://github.com/kerti/uruni/issues/73)) — the backend and the optional-photo affordance land together, and [ADR-011](./ADR/011-receipt-photos-local-volume.md)'s `draft` tag drops there. They are explicitly **not** M4: the pre-auth stance that lets M4 ship open reasons about JSON write endpoints, and an unauthenticated multipart file upload is a different risk class. [ADR-012](./ADR/012-backup-and-export.md) already commits M8's export to covering the uploads volume, so this cannot drift further without dragging backup/export with it.

## A reimbursement claim gets an exit, and implemented ADRs get amendments (decided 2026-08-27)

Two decisions came out of [#103](https://github.com/kerti/uruni/issues/103), and only one of them is about reimbursements.

**Settlement was the only exit a claim had.** `waived_on` had been in the schema since M2 ([ADR-024](./ADR/024-schema-conventions.md)) and the ledger refused to settle a waived claim, but nothing could set it: no `UPDATE reimbursement` query existed anywhere. A claim the member forgave, or one the treasurer typed wrong, sat in "what the fund owes" forever. PRD §7.4 gains a waive and a correction, as `PATCH /api/reimbursements/{id}` and `DELETE /api/reimbursements/{id}` — **not** three verbs: waiving sets one column, so pairing it with the ordinary correction is what makes un-waiving free, and a claim someone waived by mistake would otherwise be as stuck as the one that started this. The UI label for waiving is **"Putihkan"**, not the conversational example in the PRD — chosen for the debt/forgiveness register, not as a direct translation of "waive" (M6.18).

**Both stop at settlement.** An unsettled claim is off the ledger, which is why editing it is not a hole in `CLAUDE.md` rule 3 — the schema says the same thing by giving `reimbursement` no immutability trigger. Once settled, the payout copied the claim's amount and purpose onto an immutable transaction, and a later correction would let the two disagree while both look authoritative. After that the only correction is an ordinary adjusting entry.

**Implemented ADRs can now be amended.** The rule was binary — `draft` is editable, implemented changes only by superseding — and it is built for *decisions*. #103 falsified two sentences of fact inside [ADR-027](./ADR/027-ledger-domain-boundary.md) (how many `UPDATE`s the ledger has; whether an FK violation is always a domain bug) without touching a single decision it records. A superseding ADR for that is ceremony, and a silent edit loses the fact that a reader's memory was ever right. So: correct in place, record the old wording in an `## Amendments` section with its date and issue, and never use it for a decision — the test is *would the ADR have been written differently if we had known?* The rule lives in [the ADR index](./ADR/README.md).

Note the inconsistency this leaves: `internal/http/errors.go` corrects a different ADR-027 omission in a code comment, written when editing an implemented ADR was not an option. It qualifies as an amendment under the new rule and was deliberately left alone rather than widen #103.

## One instance, one treasurer, one fund — and the window that closes at 1.0 (decided 2026-08-27)

[ADR-030](./ADR/030-multi-fund-scoping.md) settles [#105](https://github.com/kerti/uruni/issues/105) and carries the architecture. Three things sit above it and outlive the slice.

**Multi-tenancy is a scope call, and it was made against §8, not §4.** A maintainer question during the grill asked for one instance serving two treasurers — a spouse's work unit alongside a community's kas. That is not [#79](https://github.com/kerti/uruni/issues/79)'s one-treasurer-several-funds: #79 needs fund *selection*, this needs fund *authorization* on every read and write, plus everything #79 already lists. Filed as its own post-1.0 issue, [#110](https://github.com/kerti/uruni/issues/110), deliberately not a comment on #79, because merged they would get the wrong one built. Note what forbids it: **not** a `PRD.md` §4 non-goal — that bullet is about *members* not having logins — but §8's "local auth for the single treasurer in v1" and the prime directive. The answer today is a second instance; SQLite and one binary make that nearly free, and a fault in one cannot reach the other community's money.

**The deferral is cheap only until `v1.0.0`.** [ADR-025](./ADR/025-one-migration-file-until-1.0.md)'s edit-in-place migration ends at the tag by definition, so the user↔fund relation ADR-030 declines to build is free to add only while no treasurer has data underneath it. That makes the tag itself a decision point: #110 and #79 get an explicit yes-or-no from what the pilot at `v0.6.x` actually showed **before** `v1.0.0` is pushed. The answer may well still be no — it should be a decision rather than a silence.

**One-shot registration buys the lock and costs recovery.** Registration precedes setup and refuses the moment *any* account exists — the refusal is keyed to the count, not to a duplicate identifier, because a stranger with a different email would otherwise sail past it and `resolveFund` would hand them `funds[0]`. The accepted cost is that a forgotten password has no self-service path (one account, and §8 data minimization means no address to mail). The host resets it at the database or by CLI. A `make` target closes this cheaply whenever it is worth doing — plausibly an **M10**, since `ROADMAP.md`'s M9 is the last milestone listed, not necessarily the last one before `v1.0.0`.

## The gate closes, and a library gets bought rather than written (decided 2026-08-31)

M5's last slice ([#116](https://github.com/kerti/uruni/issues/116)) closed `/api` and dropped the `draft` tags on [ADR-007](./ADR/007-auth-local-email-password.md) and [ADR-030](./ADR/030-multi-fund-scoping.md). Three things outlive the slices.

**A dependency was the cheaper side of rule 7 here, not the expensive one.** ADR-007 had carried an open choice since M1 — scs "or a minimal hand-rolled store given it's effectively one user" — and the parenthetical read as licence to skip the dependency. It is resolved to **scs**, with storage in our own `Store` over sqlc rather than scs's bundled `sqlite3store`, which keeps every query inside [ADR-005](./ADR/005-data-access-sqlc.md)'s reviewed-SQL discipline. "Self-host simplicity wins ties" is about moving parts an operator has to run; a linked MIT library is not one. The risk being hedged — session fixation, non-constant-time token comparison, cookie-flag mistakes — is the class `CLAUDE.md` sends to `builder-deep`, and "effectively one user" reduces none of it.

**No CSRF token, and it is written down so its absence reads as a decision.** Single origin, a JSON API, and `SameSite=Lax` between them mean no cross-site context attaches the session cookie to a state-changing POST. A token would add a round trip and a failure mode to defend a seam already closed. A real cross-origin client reopens this. Lax does not cover a same-site page (a sibling subdomain), so since #481 `/api` also refuses cross-origin writes by `Sec-Fetch-Site`/`Origin` (ADR-007, amended), with still no token.

**ADR-030 said `POST /logout` sits inside the gate. It cannot.** Logout is idempotent by that same paragraph's ruling — 204 whether or not a session was there — and a route behind `sessionRequired` answers 401 to precisely the caller whose request is already satisfied. The two halves of that sentence contradicted each other, and the placement half was wrong; corrected in place while the ADR was still `draft`, in the PR that made it true. Worth recording because it is the failure mode `draft` exists to catch: prose that sounds settled because nothing had yet tried to run it.

## The frontend gets a router, and it is a bought one (decided 2026-09-02)

M6.2 ([#135](https://github.com/kerti/uruni/issues/135)) needed client-side routing, which meant the first new frontend dependency since the M1 scaffold — the case rule 7 asks to be named rather than assumed.

**`react-router-dom`, over a hand-rolled `pushState` switch.** [ADR-003](./ADR/003-frontend-react-spa-backend-go.md) picked this stack on "highest AI-codegen accuracy, proven Balances patterns", and that criterion decides this too: M6 ends with roughly twenty screens across auth, setup, the everyday loop, dues, settings and reimbursements, so the alternative is owning back/forward, scroll restoration and focus management by hand across all of them. "Self-host simplicity wins ties" is about moving parts an operator runs; a bundled MIT library is not one. The lighter option (`wouter`, ~2KB) was considered and declined on the same codegen-fluency ground, plus the nested-layout story M6.6's app shell will want.

**The error envelope became a copy surface, not a display surface.** The API client parses `{"error":{"code","message"}}` into a typed error, but the wire `message` never reaches a screen: it is English by [ADR-014](./ADR/014-localization-indonesian-first.md)'s own "the API is a code surface" reasoning, and rendering it would put English in front of the treasurer against rule 8. `code` maps to Indonesian in `web/src/copy/id.ts` with a warm fallback for a code the map has not learned yet; the raw message goes to `console.error` for the maintainer. Each later M6 slice seeds its own route's codes — the map is deliberately not pre-populated for routes no screen calls.

## Uruni's history starts at adoption (decided 2026-09-03)

[#187](https://github.com/kerti/uruni/issues/187): the treasurer arrives with months of dues history in a spreadsheet, and nothing in the docs answered "do I enter the last six months?" The convention was already implemented — the setup wizard dates every member's `joined_on` to today and the dues rate's `effective_from` to the current month, so a fresh fund generates no backdated obligation — it was simply never written down. `PRD.md` §7.1 now says it.

**Backfilling settled payments is arithmetically impossible, not merely unsupported.** Past dues money is already inside the opening balance (§7.1's line-in-the-sand device: the money as of today, with no claim about where it came from). Posting those payments as transactions puts them in the ledger a second time, and reconciliation would then show a permanent selisih equal to everything backfilled — the one number the product exists to keep honest. There is no version of this that works short of a spreadsheet-import concept [ADR-012](./ADR/012-backup-and-export.md) does not have; its JSON import is restore-a-backup, not migrate-a-history.

**Live arrears are the exception, and they are a different thing.** Dues a member genuinely still owes never arrived, so that money is *not* in the opening balance. Backdating that one member's `joined_on` makes the periods show as outstanding, and the payment is dated the day it actually comes in, so the balance stays correct. Stated explicitly so the rule does not get read as "never backdate anything."

This also matches §9's success condition, which is that she adopts Uruni as her **sole** record — not that Uruni absorbs the spreadsheet.

## The app gets a bottom nav, and the add-FAB goes (decided 2026-09-03)

*The four-slot list below was superseded by [ADR-032](./ADR/032-two-level-navigation.md)'s five: Beranda · Riwayat · Catat · Anggota · Pengaturan. The rest of the entry - Catat is a tab, the FAB is gone - stands.*

M6.15 ([#148](https://github.com/kerti/uruni/issues/148)) added a sixth screen, and the shell's own "not a nav bar" comment — written when there were two — stopped being true. The maintainer's call: a **sticky bottom nav** with four destinations, Beranda · Catat · Iuran · Pengaturan.

**It costs the add-FAB, deliberately.** "Catat" is a tab now, so the circular floating button is gone rather than kept alongside it: a screen with two entry points is the thing the prime directive argues against, and the FAB was the weaker of the two once a bar existed to hold the other. `Design-System.md`'s mobile-interaction section is amended to match — it named the FAB specifically, so leaving it would have made the doc the wrong source of truth.

**Reconcile is not a tab.** M6.10 ruled that the reconciliation banner on home *is* reconcile's affordance, and that still holds: a fifth tab would give one screen two doors and make the other four narrower. The quiet links home carried to dues and settings are gone for the same reason the FAB is.

**Active state comes from the URL, never from what the shell remembers** — `NavLink` with `end` on "/" alone — so a deep link and a back button both land on the right tab, and the current tab is marked by `aria-current` as well as by color.

**One e2e consequence, worth recording because it is not obvious.** `playwright.config.ts` ran `fullyParallel: true` over one shared database, which held only while no spec changed what another spec reads. The settings spec creates a location, and reconcile refuses to submit until every *active* account has been counted — so a location existing for a moment in another file could fail an unrelated run. The suite is `workers: 1` now, and the spec deletes what it creates.

## Labels are correctable, and the select is ours now (decided 2026-09-03)

Four maintainer revisions to M6.15 ([#148](https://github.com/kerti/uruni/issues/148)), and two of them are decisions rather than fixes.

**A label is correctable; a posted fact is not.** The fund's name, a location's `kind` and a pass-through purpose's name all became editable (`PATCH /api/fund`, `kind` on `PATCH /api/accounts/{id}`), on the test the slice already applied to a location's name: does anything posted reference it? For the fund's name, nothing does — it heads every screen and the public report, and the setup wizard already promised it ("bisa diganti nanti kalau perlu"). For `kind`, the check was made against the code rather than assumed: **nothing in `internal/ledger` branches on it**, and the schema's `CHECK (kind IN ('cash','bank'))` is the only rule it carries, so an earlier comment claiming "cash and bank reconcile differently" was describing an intention the code never had. For a pass-through purpose's name, the same holds: a transaction references it by id and nothing in the ledger reads the text. What stays uneditable is `report_slug` — the address she may already have shared, replaced only by the deliberate "Buat tautan baru" of [ADR-035](./ADR/035-public-report.md) — and `currency`, an invariant through `0.x`.

**Renaming a purpose stops at pass-through, and the refusal is a 409.** `main` is the fund's own system row (the one `purpose_single_main` guarantees) and an incidental's name is the *occasion* — what the envelope is, not a label on it, and its lifecycle is M6.19's. `PATCH /api/purposes/{id}` answers `purpose_not_renameable` for both, as 409 rather than 404: the row is there and she may be looking right at it, so "not found" would be wrong twice over. There is still no delete for a purpose anywhere — money that passed through is not unsaid.

**The native `<select>` is gone.** M6.8 chose it deliberately ("the design system has no select component of its own, don't invent one for this"); what changed is that `radix-ui` was already a dependency for `Slot` and `Label`, so a themed select is styling something we already ship, not a new package. `Design-System.md` gains a Controls section saying so.

Two things that cost real debugging and are worth writing down, because both are invisible until they bite:

- **Radix emits `onValueChange('')` for "nothing selected" on mount.** `Number('')` is `0` — an id-shaped value that is not any row — which silently defeated RecordTransaction's default-purpose effect (`purposeId === null` was already false). Every picker now filters the empty string on the way back.
- **`SelectPrimitive.Value` renders the chosen label by portalling it out of the item**, and items live in a popup that does not exist until first opened. A field whose value arrives from a fetch therefore sits *blank* until touched. Our `SelectValue` takes the text from the caller instead.

**And `Input` was `h-8`.** The shadcn default, 32px, under Design-System.md's own 44px minimum and visibly shorter than the select beside it. Now `h-11`, matching the trigger, which is what the maintainer noticed from the mismatch.

## The roster is a screen, not a setting (decided 2026-09-03)

[#149](https://github.com/kerti/uruni/issues/149) and [#150](https://github.com/kerti/uruni/issues/150) both said "a new section on M6.15's settings shell". Built that way, a fund's whole membership would have buried locations and titipan under a scroll of names — so they became **one screen of their own**, `/members`, reached by a fifth tab (Anggota). The maintainer's call, and the right one: a membership is a list, not a setting.

**Roster and tiers belong together, and away from the dues status view.** A member's tier is set *on the member*, so the two are read and edited in one sitting. Dues status (M6.12) is a monthly reading; naming and pricing a tier is rare admin, and the roster is what it acts on.

**Five tabs, and the Beranda tab stays.** The proposal on the table was to free a slot by moving home to a clickable header logo. Declined, and the reasoning is worth keeping: Beranda is the most-visited screen in the app, and a top-corner control is the hardest thing on a phone to reach one-handed — that trades the most-used destination for a less-used one to save a slot we do not need to save. Five is the platform's own cap, not over it. The header's fund name *did* become a link home, as a second way there.

**One a11y trap, found by a test that was right to fail.** Giving that link an `aria-label` ("Kas RT 04 — kembali ke beranda") made it the **heading's** accessible name too, so the `h1` stopped announcing the fund's name. A title link named after the site is the pattern screen readers already know; the label is gone.

No backend work: every route both issues name already existed and is fund-scoped after [#188](https://github.com/kerti/uruni/issues/188). #150 deliberately has no tier delete, and none was added.

## The wire carries a settled flag, and a review earned it (decided 2026-09-09)

M6.18's review ([#207](https://github.com/kerti/uruni/pull/207)) reverse-tested the "the wire deliberately carries no settled flag" stance shipped in the screen, and the stance was wrong. The outstanding tab could label its rows honestly for free — an outstanding list *is* the answer — but the all tab had no way to tell a settled claim from a still-owed one, so it labelled every claim "Dibayar". The flag was kept off the wire to force the receiving end to derive it, and the receiving end had nothing to derive it from.

**Resolution: `settled` rides the wire as a boolean** computed by the list queries themselves — `EXISTS(SELECT 1 FROM "transaction" t WHERE t.reimbursement_id = r.id AND t.kind = 'reimbursement')`. Cast to `INTEGER` so sqlc keeps emitting `int64` and the JSON layer translates it to `bool` once, in the handler: both the "all" list and the "outstanding" list speak one wire shape (the outstanding query answers `0 AS settled` because an outstanding row *is* unsettled by definition). It stays **computed, never stored** — the payout transaction remains the single source of truth ([ADR-027](./ADR/027-ledger-domain-boundary.md)'s fact, not a second copy). The reverse-TDD test is kept: the all-tab badge is asserted against a fixture where the flag says settled for one row and not the other.

The same review killed two other dead ends: un-waive sat behind `tab === 'outstanding' && claim.waived_on`, a pair that can never both be true — the outstanding query filters waived claims out, so waiving was irreversible in the UI. It now renders on `claim.waived_on` alone, which is exactly where a waived row can appear (the all tab), and the write-failure surfaced nothing, so a 409 said "Belum dibayar" forever.

This reverses an earlier stance recorded in three places (a handler comment, the widget's fixture `#166`, and the StatusBadge comment). All three now say what is true instead.

## A closed envelope refuses postings, and reopening is the way back (decided 2026-09-09)

Found on a phone: the record form let a transaction be placed into, or sourced from, an envelope that was already closed. [ADR-027](./ADR/027-ledger-domain-boundary.md) had *documented* that consequence as acceptable — "the purpose it closes stays open to new postings even afterward" — and [#152](https://github.com/kerti/uruni/issues/152) made it reachable in the everyday loop. Filed as [#214](https://github.com/kerti/uruni/issues/214), grilled, and settled in [ADR-031](./ADR/031-posting-to-a-closed-incidental.md).

**It was never double-spending, and the first framing of it here said so wrongly.** Every posting moves real money once; the fund total stays honest. The defect is attribution — a purpose balance left permanently non-zero, in a purpose no screen shows, that reconciliation cannot catch because it compares *accounts* against counted cash.

**The maintainer ruled for flexibility** — a contribution that arrived before the close and was recorded after it is real, and the app's premise is least stress. The grill's finding was that the flexible rule cannot live inside `PostTransaction`: the orchestrator's prior (allow a late `in`, auto-roll it, refuse `out`) would force a second multi-row write shape into a method [ADR-027](./ADR/027-ledger-domain-boundary.md) deliberately keeps narrow, and would have no surface to be triggered from once the picker stops offering closed envelopes — the two halves of #214 contradicted each other. **Refuse symmetrically, and make reopening the deliberate act instead.** Reopening is what ADR-027 left `incidental` mutable for.

**Closing now rolls in whichever direction squares the envelope**, superseding ADR-027's negative-leftover branch. One invariant, testable: a closed envelope's purpose balance is exactly zero, always. Without it, symmetry would leave over-disbursed envelopes permanently negative on M7's report.

**Kas Utama may go negative, and Uruni states it and stops.** It will not guess who fronted the money — `reimbursement.member_id` is `NOT NULL`, so an inferred reimbursement would have to invent which member is owed, and the shortfall could be the treasurer's cash, a member paying a vendor directly, or a contribution arriving next week. She resolves it with a reimbursement she creates naming the actual person, or a transfer. Asserting a liability nobody claimed is the same error as generating a note nobody wrote.

**The open dependency:** no purpose balance is rendered anywhere in the SPA today, so a negative Kas Utama is currently invisible. Where purpose balances belong is the IA question in [#212](https://github.com/kerti/uruni/issues/212).

## Penggantian becomes Talangan (decided 2026-09-11)

When Riwayat grew a fourth tab ([#227](https://github.com/kerti/uruni/issues/227)), "Penggantian" no longer fit a quarter of a phone screen. The maintainer renamed the in-app word to **Talangan**. It is shorter, and it is closer to what a treasurer actually says: a member *menalangi* first, and the fund repays it. The rename covers copy only. Identifiers, routes and the schema stay `reimbursement` ([ADR-014](./ADR/014-localization-indonesian-first.md)), and CONTEXT.md, PRD-ID §7.4 and ADR-032 now use the new word.

## Generated descriptions are labels, not notes (decided 2026-09-15)

A row the app posts on the treasurer's behalf — a dues payment or reversal, an opening balance, a Talangan settlement, a transfer, the incidental roll, a reconciliation adjustment — must never read as unexplained. That is the maintainer's ruling from the M6.13/M6.14 phone review. Until [#257](https://github.com/kerti/uruni/issues/257) it was met by **storing** generated text in `transaction.note`: the server did it for settlements (`settlementNote`), the SPA for three other paths, and nothing did it for the rest.

**Resolution: `note` holds only what she typed, and the description is a label rendered at display** from facts the row already carries — kind, member, period, the transfer's two ends. It shows as a small kind icon and short text, with the kind word kept for screen readers. Stored text froze wording (the Talangan rename left old settlements still saying Penggantian), could not be translated ([ADR-014](./ADR/014-localization-indonesian-first.md)), and once written was indistinguishable from her own words.

The first proposal was server-filled stored notes, argued against a "nothing is generated" line from [#210](https://github.com/kerti/uruni/issues/210) that turned out never to have been a decision. Under this design that line simply stays true. The approved words and icons are on #257.

## An incidental is a purpose, so it is opened in Pengaturan (decided 2026-09-16)

[#265](https://github.com/kerti/uruni/pull/265) made open envelopes entry points in Beranda's purpose breakdown and removed the button that used to reach the incidentals screen — correctly, per [ADR-032](./ADR/032-two-level-navigation.md), which says it "removes a button from Beranda rather than adding one". But the ADR only settled where an envelope is *read*. Nothing then reached the open form, so on the first pilotable build a treasurer could not start a kegiatan insidental at all ([#263](https://github.com/kerti/uruni/issues/263)).

**The ruling: a new envelope is opened from a Pengaturan section, beside Titipan.** The reason is that they are the same object — CONTEXT.md makes incidental and pass-through two kinds of one `purpose`, and the app already adds a pass-through there. One rule instead of two: a purpose is created in Pengaturan, then it shows up in Beranda's breakdown and money moves through Catat. Beranda was rejected on its own merits as well as the ADR's: the breakdown section renders nothing when no envelope is open, which is exactly the state she is in when she wants her first one.

**The `/incidentals` list screen is retired with it** — the Pengaturan card list replaces it, and only the `?purpose=<id>` detail view survives. The section lists closed envelopes too, so reopening keeps a door without waiting on [#262](https://github.com/kerti/uruni/issues/262)'s purpose filter.

**The word in Indonesian is `amplop`** (decided in the same sitting). The app was saying both: every button and message already used the envelope the metaphor is built on - *Buka amplop*, *Tutup amplop*, *Amplop ini sudah ditutup* - while headings said *Kegiatan insidental*, which is the identifier `incidental` translated back into Indonesian rather than a word the treasurer says. PRD-ID section 6 had already written *"amplop ringan"*. CONTEXT.md now pins **amplop** as the label, and the synonym is gone from copy. Identifiers, routes and the schema stay `incidental` ([ADR-014](./ADR/014-localization-indonesian-first.md)) - the same split the Talangan rename used.

Rejected: a "+ buka amplop baru" affordance inside Catat's purpose picker. It is where she usually is when the first contribution arrives, and that ergonomic point is real, but it puts a non-posting dialog inside the one posting route and complicates the money form. If it comes back it needs its own ADR, not a sentence here.

## Riwayat gets one filter, and only as a link (decided 2026-09-17)

[ADR-032](./ADR/032-two-level-navigation.md) said both of these: a closed envelope is reachable "through Riwayat → Transaksi filtered to its purpose", and "filters are held back to M7". The first was the counterweight that let incidentals leave Beranda; the second never carved it out. [#262](https://github.com/kerti/uruni/issues/262) resolves it in favour of the first — a filter the ADR leans on for the only route to a whole class of object cannot also be the filter it defers — and the ADR now says so in the same paragraph.

**The shape is the scope discipline**: `?purpose=<id>` on `/history/transactions` is a **deep link Transaksi renders and can clear, never a chooser it offers**. The link comes from an envelope's detail screen and from nowhere else. Month, member, income/expense and dues status, and any UI for picking a filter, stay M7's.

Rejected: a purpose dropdown on the Transaksi tab. It is more useful standalone, and it is M7's filter set arriving one filter early, which is the creep the prime directive names.

**Delivered at M7 (2026-10-05, [#424](https://github.com/kerti/uruni/issues/424)):** Transaksi takes the report's four filters - `month`, `purpose`, `member`, `dir`, its own params and words - picked in one dialog behind a filter button and shown as chips cleared one at a time; Bulan defaults to all months. Dues status was already the Iuran tab's period and belum-bayar toggle, so it gains nothing; Talangan and Cek kas get no filters.

## Deleting a golongan takes its tarif with it (decided 2026-09-17)

[#232](https://github.com/kerti/uruni/issues/232) moved tiers to Pengaturan and, in its acceptance criteria only, asked that "deleting a tier still in use is refused with copy naming why". There was no tier delete at all — `/api/dues-tiers` had POST, GET and PATCH — so the slice needed an endpoint, not just a UI move.

**The ruling: deleting a golongan deletes its rates with it, in one transaction.** A tier no member has *ever* been in ([ADR-040](./ADR/040-effective-dated-tiers-and-rate-corrections.md)) priced nobody, so its rate rows explain no settled month and are its own children rather than history. A tier a member references is refused by that member's composite foreign key — 409 `referenced_by_other_records`, the same answer a used lokasi or anggota already gives — and the rollback restores the rates the same transaction had already deleted. Since tier history (ADR-040), a superseded `member_tier` row still names its tier, so a golongan someone was put in by a slip, since corrected, is kept; rename it instead.

Rejected: refusing any tier that still has rates, leaving her to delete each one by hand first. It is simpler on the server and reads as busywork for a golongan nobody was ever charged under.

`Ledger.DeleteDuesTier` owns it, which is the one dues-tier write that runs two statements ([ADR-027](./ADR/027-ledger-domain-boundary.md)): the two statements have to share a transaction, and the ledger is what has one. No pre-check for members — the foreign key is the check, and a `COUNT(*)` first would only race it.

## An amplop's name is a label, not the envelope itself (decided 2026-09-17)

`PATCH /api/purposes/{id}` refused everything but a titipan, and the reasoning it carried was that an incidental's occasion "is what the envelope IS rather than a label on it". [#264](https://github.com/kerti/uruni/issues/264) overturns it: her only recourse for a typo was to close the envelope and open a new one, which rewrites the ledger's history to fix a spelling mistake — the opposite of the trade this app makes everywhere else, where money is immutable precisely so everything around it can stay forgiving.

**The ruling: every purpose but the fund's own kas utama is renameable**, through the one route, open or closed. 'main' keeps the 409 and keeps `purpose_not_renameable`; the code is now narrower rather than retired, and its copy no longer claims titipan is the only renameable thing. The occasion is stored twice — `purpose.name` and `incidental.occasion` — so the rename is `Ledger.RenameIncidental`, both updates in one transaction, for the same reason `OpenIncidental` writes the pair together. It posts nothing.

Rejected: a second route, `PATCH /api/incidentals/{purposeID}`. CONTEXT.md makes incidental and pass-through two kinds of one `purpose`, and "fix a mistyped peruntukan" is one concept; the branch belongs server-side, not in the URL.

## A closed envelope's rollover is derived, never stored (decided 2026-09-17)

The rollover lived only in the close response, held in component state, so it was readable for one screen-lifetime and absent on every visit after — [#270](https://github.com/kerti/uruni/issues/270). A treasurer returning to a closed envelope saw Terkumpul Rp10.000 against Terpakai Rp0 on an envelope holding nothing, and no sentence reconciling them.

**The ruling: derive it at display time from the two figures already on the screen.** [ADR-031](./ADR/031-closed-envelope-refuses-postings.md)'s invariant is that closing leaves the purpose balance at exactly zero. That balance is the unfiltered net; `collected_amount` and `disbursed_amount` are the same net with the roll's own leg excluded (`IncidentalActivityTotals`, the seam [#215](https://github.com/kerti/uruni/issues/215) drew). Zero including the roll therefore means the roll equals the net excluding it — so the rollover *is* the gap between Terkumpul and Terpakai, which is the very gap that made the screen unreadable. It re-establishes at each close, so a reopen, a late entry and a second close need no special case, and gating on `closed_on` is what keeps a reopened envelope from claiming to have rolled.

Rejected: carrying `rolled_amount` on the detail response. It is a second source for a fact the response already determines, it needs the reopen path taught separately, and #257's rule is that nothing generated is ever stored. No server change, no schema change, no new copy string — `close.rolledLabel` says which way it went, as it already did.

## Backups are one zip, restored in the app (decided 2026-09-28)

Grill A, pulled into M6. The rulings live in [ADR-012](./ADR/012-backup-and-export.md); this entry records the scope calls against the PRD.

- **The backup is one `.zip`** (`uruni.json` + `receipts/`), because a JSON-only file restores receipt rows pointing at nothing.
- **Restore is in the app**, atomic in one transaction, a safety-net backup first, and proved by recomputed totals. Not CLI-only: recovery should not need SSH. No maintenance mode: the single connection already gives it.
- **Daily server-side dumps are on by default**, change-only, last 7 plus 3 safety nets (plus the last 3 made with *Cadangkan sekarang*, [ADR-056](./ADR/056-one-backup-button-and-a-bucket-that-never-goes-stale.md)), listed and restorable in the app. PRD section 7.10 said "host can enable"; the calm default is on. ~~Off-site copies are an operator recommendation, never an app feature.~~ Reversed 2026-12-13 by [ADR-053](./ADR/053-off-site-backups-to-s3.md) (#940).
- **Email is cut**, backups and reports both. Photos outgrow attachments, members hold no address, and scheduled mail is reminder machinery (PRD section 4). The public report link is the monthly-report channel. *Reversed for backups 2026-12-24 - see "Mail is back, for backups only" below; reports stay cut.*
- **Excel stays, as `.xlsx`, in M8** - CSV breaks on Indonesian-locale Excel.
- **The importer's format upgrade chain gates `v1.0.0`.**

## Dates are picked in the app's own calendar (decided 2026-10-01)

[#197](https://github.com/kerti/uruni/issues/197). The native `<input type="date">` writes its own text, "3 Sep 2026" on iOS, "09/03/2026" on Android and "yyyy-mm-dd" on desktop Firefox, and no CSS reaches it. Every date field is now `DateField` (react-day-picker in a popover, month and year lists in its header) or, for the two month-only fields, `MonthField` (a year with a 4x3 month grid, the shape Balances' `MonthPickerPopover` settled on).

- **react-day-picker is a deliberate new dependency** (about 24 KB gzipped with date-fns). Mocked against three dropdowns and native-plus-text, it won on taps-per-change and on showing the day of the week, which is how a treasurer remembers when something happened.
- **Every picker is bounded**, in `lib/dates`: money dates run from two calendar years back to today; a join date from 2000 to a year ahead; a rate's start month from 2000 to two years ahead; the status period from 2000 to a year ahead. ~~The server still accepts any real date.~~ Superseded 2026-10-19 by the plausible date window below.

## Excel is parked, and M8 becomes audit and e2e coverage (decided 2026-10-07)

The app is treated as feature-complete apart from the Excel workbook. #386 (changing the email and password) is still to come in M9, and its e2e ships with it.

- **Excel is parked, not cut.** [#328](https://github.com/kerti/uruni/issues/328) has no milestone and may never be built. PRD section 7.10 already calls it optional, and `v1.0.0` is gated on the importer's upgrade chain, not on Excel. ADR-012's Excel design stays as written. While Excel is unbuilt, ADR-012 can't be marked fully implemented, so the `v1.0.0` gate either builds Excel or splits it out of that ADR.
- **M8 maps every PRD requirement and treasurer operation to a test layer.** Each operation gets at least one Playwright journey. Edge cases belong to the layer that is fastest and exact for them (Go for money and the ledger, Vitest for client logic), and the map records which layer that is. Every case gets covered, but not every case runs in a browser.
- **The map is one hand-kept file**, `web/e2e/COVERAGE.md`. It has no IDs, no `covers:` annotations and no generated gate. Balances' QA matrix stays on ROADMAP's "not doing" list.
- **E2E joins CI, tiered like Balances.** `@smoke` specs gate each PR and the full suite runs nightly. This retires ADR-015's "a few end-to-end flows", so the slice that wires CI also brings the ADR change.
- **The audit covers four things:** docs-vs-code drift, the security surfaces, dead code and dependencies, and unit-test gaps.
- **The Fly.io demo ([#144](https://github.com/kerti/uruni/issues/144)) moves to M9**, beside the rest of the deploy work. Moved again to Production on 2026-10-19, so M9 could close as `v0.9.0`; nothing in M9's definition of done depends on it.
- **A Cek kas fix must close what it claims to close** ([#498](https://github.com/kerti/uruni/issues/498), 2026-10-12). An *adjusted* line is a plug: its signed amount must equal the difference exactly, or it is refused. An *entry_added* line may close part of the gap, and the remainder (difference minus the signed entry) keeps it open. "Open" means a non-zero remainder on Beranda, in the open lines and on the public report.
- **A login lockout can't be aimed at the treasurer** ([#500](https://github.com/kerti/uruni/issues/500), 2026-10-13). An account-wide ceiling (50 an hour) still bounds a distributed guesser, and a browser that has logged in before carries a device cookie that skips it, so a stranger who knows her email can't keep her out. A network-keyed "known logins" list was rejected: her phone's address changes.

## A plausible window on every date (decided 2026-10-19, built 2026-10-20)

[#632](https://github.com/kerti/uruni/issues/632). A slipped year is a wrong ledger row, not only a slipped thumb, so the server now refuses it too. Floor `2000-01-01` / `2000-01` as schema `CHECK`s on every date column (restore enforces the floor only); ceilings in code, in the fund's zone, inclusive, no grace: money dates today, join and leave dates a year ahead (29 February clamps to 28 February), a rate's start month +24, a tier's start the current month or the join month, a dues period the form's +12. Dates the ledger picks or a correction inherits are not checked. One error, `date_out_of_range`. Every picker stays inside the server's window.

## Epic #523: the schema before v1.0 (decided 2026-10-19 to 2026-10-21)

[#523](https://github.com/kerti/uruni/issues/523). The ADRs hold the reasoning; these are the rulings that outlive them.

- **One backup format bump for the whole epic.** `format_version` 2 ([ADR-040](./ADR/040-effective-dated-tiers-and-rate-corrections.md)); the importer upgrades a v1 file to v2, so this build reads the previous release's backups. The first step of ADR-012's upgrade chain.
- **Each fund keeps its own time zone**, WIB, WITA or WIT, chosen at setup and changeable in Pengaturan. Every "today" and every month, on the server and the phone, is the fund's ([ADR-041](./ADR/041-the-funds-time-zone.md)). Eastern Indonesia is treated as equal to Western Indonesia, not as an edge case.
- **Any ordinary transaction can be reversed**, not only a dues payment. "Ordinary" means a dues payment or a normal entry; openings, transfer legs, talangan payouts, adjustments, cek kas fixes and reversals are not reversible. The reversal is dated the original's day until a cek kas counts the original, and today after. There is one door, the entry detail ([ADR-042](./ADR/042-reversing-any-ordinary-transaction.md)).
- **Eight immutable writes are safe to repeat after a lost answer:** transactions, dues payments, both kinds of transfer, the purpose correction, opening an envelope, cek kas, and creating a location ([ADR-043](./ADR/043-idempotency-keys-on-immutable-writes.md)).
  - Creating a location is keyed because an opening balance moves money and a duplicate can't be deleted.
  - Pass-through purposes stay unkeyed: a duplicate moves no money and can be deleted. That's the accepted risk.
  - The phone forgets a key 15 minutes after the last failed try; the server keeps its answer for 24 hours.
- **A recorded balance carries no ceiling** ([#661](https://github.com/kerti/uruni/pull/661)). A location's ledger sum may pass Rp 999.999.999.999 and must still be countable; what she types still stops at the ceiling.

## Twelve months of dues on the report too (decided 2026-10-23)

[#619](https://github.com/kerti/uruni/issues/619). **The maintainer put the twelve-month dues grid on the public report and its PDF, not only in the app** - every cell is already public month by month, and showing status is not chasing (PRD §4). The line kept: no count, no ranking, no amounts, and no report filter changes it ([ADR-044](./ADR/044-twelve-months-of-dues.md), superseding ADR-035 in part). In the app it is a second view of `/dues`; paying ahead draws as *Lunas*.

## Rupiah is written `Rp1.450.000`, the same on every device (decided 2026-10-29)

[#724](https://github.com/kerti/uruni/issues/724). **The maintainer chose the EYD form: `Rp` against the digits, no space.** Intl's `currency` style printed `Rp 1.450.000` in Chrome and `Rp1.450.000` in Safari, so one app showed two formats. `formatIDR` now builds the figure from the grouping alone and its test pins every character; the report's `money.FormatIDR` matches it.

## Words any group would recognise (decided 2026-10-29)

[#725](https://github.com/kerti/uruni/issues/725). **The maintainer dropped the vocabulary of the fund Uruni grew out of.** A member tier is a **kategori** (*Kategori iuran*, *Tanpa kategori*), its price a **nominal** (*Nominal iuran*): never *golongan*, a pay-grade word, and never plain *iuran*, which is the payment. *Kas bidang* is gone as the titipan example; the demo's titipan is *Titipan Seragam*. Identifiers (`member_tier`, `dues_rate`) are unchanged.

## Phosphor duotone icons, and glass light on the hero and Catat (decided 2026-10-31)

**The maintainer replaced lucide with Phosphor's duotone weight**, compared on a sheet against Phosphor regular, Tabler, Hugeicons and Streamline Flex (balances-landing's set, whose free tier lacks the plus, history, arrows and trash Uruni needs, and needs a credit). Triangles stay over chevrons and the shade stays on light surfaces; it drops only on dark fills and the dialog's round close. **The hero and Catat lost their faux-3D bevel for glass light**: solid Forest kept, an iOS-style rim bright at two opposite corners, and the hero rounded to 24px, the one exception to the cards' 14px.

## Amplop opens from Beranda (decided 2026-11-02)

**Configuration lives in Pengaturan; operations live where the money is** ([ADR-047](./ADR/047-amplop-opens-from-beranda.md), #752). Buka amplop and the closed envelopes moved from Pengaturan to the bottom of Beranda's Saldo per pos, where the open envelopes already were, each row now showing who has given; Titipan, which has no close, stays in Pengaturan.

## Lokasi filter on Riwayat (decided 2026-11-02)

**Riwayat's Transaksi tab filters by location, and Beranda's location rows open it** (#784). A transfer shows once when either leg is on the location, and with a pos filter both must hold on the same leg; the month summary foots for that location, Pindah lokasi counting as Dipindah. Every location is offered, inactive ones too. App only: the public report shows no locations. Beranda's Saldo per lokasi rows become cards, which reverses the 2026-10-03 plain list, kept only while a row had nowhere to send her.

## Nothing chosen for her but the only choice (decided 2026-11-03)

**Every location and pos picker starts blank, unless there is only one choice.** Location: Catat (Masuk, Keluar, Pindah pos, both sides of Pindah lokasi), Catat iuran, Bayar talangan and Tutup amplop, reversing #737's shared last-used default (PRD section 7.2's "remembers last"). Pos: Catat Masuk and Keluar, a Talangan claim, Pindah pos's Dari, and a cek kas fix, dropping the Kas Utama default (Ke already followed the rule). A real treasurer saved a dues payment into the bank as cash because the form opened on the location she had used last, then asked that nothing be pre-chosen. A wrong location is the error cek kas exists to catch: it puts two locations off, and only a reversal undoes it. A blank picker reads *Pilih lokasi* or *Pilih pos*, and Simpan stays disabled until she picks; nothing is stored in the browser any more.

**Kept, on the maintainer's call:** Jenis stays on Keluar (the largest control on the screen, the heading names it, and each kind shows different fields, so a wrong one is hard to miss); dates stay on today (right nearly every time, and a wrong one never puts cek kas off); context she chose a tap earlier stays (an amplop's pos when Catat opens from it, a member and their unpaid months from Status iuran, the remaining sumbangan, *ditalangi* from the Talangan tab); and figures the app computes stay (a dues nominal, a cek kas fix sized to the gap).

## A dues payment is one row (decided 2026-11-04)

**One act, one row** ([ADR-048](./ADR/048-a-dues-payment-is-one-row.md), #758). A `dues_payment` record binds a multi-month payment's rows, so Riwayat, Beranda, the report and the PDF show it once with its months in the detail; *batalkan* reverses the whole payment, and its reversal rows group through the months they undo, with no record of their own. Receipt photos stay on rows (a group shows them all; a new one goes on the earliest month's row). Backup format 3 binds older dues rows on import.

## The hero leads with what the fund can use (decided 2026-11-19)

**While any talangan is owed, Beranda's hero headline is *Dana tersedia*: the balance less what is owed** (#836), with *Saldo kas* and *Talangan* (the owed total) as a subtraction on their own lines beneath; the public report and PDF match. It reverses #406's "never a subtraction": a live treasurer read Rp600.000 when three quarters of it was owed back to her, because the owed row sat below Saldo per pos, out of a glance's reach. Nothing in the ledger changed - the balance is still the cash, Saldo per lokasi and cek kas still count it, and the owed total is the same sum as before. A negative headline keeps the hero's calm style; the lines beneath explain it. The levy case (PRD section 7.6, ADR-024) still has no second figure: a levy is owed to no one until paid, a talangan is a named member's claim.

## Mail is back, for backups only (decided 2026-12-24)

**Uruni sends mail again, and only about backups** ([ADR-058](./ADR/058-backup-alerts-and-backups-by-mail.md), #1002), reversing the 2026-09-28 cut. Off-site storage needs an S3 bucket, which many treasurers cannot set up; a mailbox they already have. Two things go out, both to the treasurer's own login address and only where the operator has set up SMTP: alerts about the backups themselves, and the newest backup, always encrypted under her passphrase. The line that keeps it from growing: **mail never carries a reminder or anything about dues, and never goes to a member**, who has no address here (PRD sections 4 and 6).
