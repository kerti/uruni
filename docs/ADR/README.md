# Uruni — Architecture Decision Records

One file per decision. Each ADR is a single call with its context, the decision, and its consequences. The overview that frames them — the constraints, the stack at a glance, the production topology, and what is deliberately *not* decided yet — lives in [`../Tech-Design.md`](../Tech-Design.md).

## How an ADR changes

**Numbers are permanent** — never reused, never renumbered. Prose across the repo refers to decisions as "ADR-0NN", so a number has to mean one thing forever.

**Text depends on the tag:**

- **`draft`** — the decision is still editable in place. **Edit it in place.** Grilling a draft, changing your mind, tightening the wording: all fine, no ceremony.
- **no tag (implemented)** — a slice has shipped code behind this decision. **Change it only by adding a superseding ADR** and marking this one superseded.

**An implemented ADR may be *amended*, and only for this:** to correct a statement of fact about the code that has since become false. The correction is made in place, so a first-time reader never reads a lie, and the old wording is recorded in an `## Amendments` section at the foot of the ADR with its date and the issue that caused it — history the doc itself carries, not only git. **An amendment never changes a decision, a trade-off, or an accepted cost; that is still a superseding ADR.** The test is one question: *would this ADR have been written differently if we had known?* No — amendment. Yes — supersede. Like an edit to a `draft`, an amendment ships in the same PR as the code that makes it true. (First used by [ADR-027](./027-ledger-domain-boundary.md), [#103](https://github.com/kerti/uruni/issues/103).)

**The tag comes off when the decision is fully implemented — which is the last slice of the milestone that implements it, not the first.** For an ADR one PR implements end to end, those are the same PR and nothing changes. For one that several slices build out, holding the tag to the milestone's close is deliberate: an ADR frozen after slice one turns everything slices two through nine *learn* into a superseding ADR against a decision no shipped code had tested yet, which is the ceremony `draft` exists to avoid.

**One rule comes with holding it.** Once any code exists behind a `draft` ADR, the tag no longer means "free to edit" — it means "editable, but something depends on this now", and that difference is invisible in the tag itself. So from the first slice on, **an edit to that ADR ships in the same PR as the code that makes it true.** Prose drifting ahead of the implementation is the failure mode, not the editing.

The milestone's final PR then does a real reconciliation pass — read each ADR against what actually shipped, fix what drifted, drop the tags — rather than a checkbox on every slice. Dropping a tag stays the orchestrator's and the maintainer's call, never an agent's (see [`../../CLAUDE.md`](../../CLAUDE.md)). Migrations run the other way round: **looser** than an ADR through `0.x` — one file, edited in place ([ADR-025](./025-one-migration-file-until-1.0.md)) — then stricter than one from the first production deploy, when that file freezes for good.

Standing decisions that no ADR owns go in [`../Decisions.md`](../Decisions.md).

## The decisions

| # | Decision | Stage |
|---|---|---|
| [001](./001-one-go-binary-single-origin.md) | Overall shape: one Go binary, single origin | implemented |
| [002](./002-languages-go-and-react.md) | Languages: Go (server) + TypeScript/React (client) | implemented |
| [003](./003-frontend-react-spa-backend-go.md) | Frontend: React SPA (Vite) + backend: Go | implemented |
| [004](./004-database-sqlite-only.md) | Database: SQLite only through 0.x | implemented |
| [005](./005-data-access-sqlc.md) | Data access: sqlc | implemented |
| [006](./006-money-integer-minor-units.md) | Money is integer minor units (never floats) | implemented |
| [007](./007-auth-local-email-password.md) | Auth: local email/password now, OIDC later | implemented |
| [008](./008-pwa-no-offline-data.md) | PWA: installable shell, no offline data | implemented |
| [009](./009-reverse-proxy-caddy.md) | Reverse proxy & TLS: Caddy | implemented |
| [010](./010-packaging-and-deployment.md) | Packaging & deployment | implemented |
| [011](./011-receipt-photos-local-volume.md) | Receipt photos: local volume | implemented |
| [012](./012-backup-and-export.md) | Backup & export implementation | `draft` |
| [013](./013-scheduling-in-process.md) | Scheduling: in-process | implemented |
| [014](./014-localization-indonesian-first.md) | Localization: Indonesian-first, strings centralized | implemented |
| [015](./015-testing-money-math.md) | Testing: prioritize the money math | superseded by 039 |
| [016](./016-deployment-targets-reference-infra.md) | Deployment targets & reference infra | implemented |
| [017](./017-cicd-github-actions.md) | CI/CD: GitHub Actions | implemented |
| [018](./018-release-and-versioning.md) | Release & versioning: tag-driven SemVer, operator upgrade contract | implemented |
| [019](./019-cli-surface-and-runtime-config.md) | CLI surface & runtime config (the scaffold's contract) | implemented |
| [020](./020-dev-environment.md) | Dev environment: one entry point, guards committed | implemented |
| [021](./021-http-routing-chi.md) | HTTP routing: chi, adopted at M4 | implemented |
| [022](./022-logging-slog.md) | Logging: stdlib `log/slog`, adopted at M1.2 | implemented |
| [023](./023-agent-operating-model.md) | Agent operating model: one orchestrator, pinned role agents | implemented |
| [024](./024-schema-conventions.md) | Schema conventions: STRICT SQLite, integer ids, two time types | implemented |
| [025](./025-one-migration-file-until-1.0.md) | One migration file, edited in place, until v1.0.0 | implemented |
| [026](./026-money-package.md) | Money package: overflow-checked `Amount`, arithmetic only | implemented |
| [027](./027-ledger-domain-boundary.md) | Ledger domain boundary: one package, transactional writes | implemented |
| [028](./028-testing-the-trust-core.md) | Testing the trust core: `internal/money` and `internal/ledger` | implemented |
| [029](./029-reversing-a-dues-payment.md) | Reversing a dues payment: linked adjustment row, not netting | implemented |
| [030](./030-multi-fund-scoping.md) | Multi-fund scoping: implicit fund resolution, single-account auth | implemented |
| [031](./031-posting-to-a-closed-incidental.md) | A closed envelope refuses postings, and reopening is the way back | implemented |
| [032](./032-two-level-navigation.md) | Two-level navigation: five noun slots, one privileged verb | implemented |
| [033](./033-correcting-a-posted-purpose.md) | A posted row's peruntukan can be corrected | implemented |
| [034](./034-envelope-participation.md) | Envelope participation: named contributions, derived from the ledger | implemented |
| [035](./035-public-report.md) | Public report: one month, server-rendered, nothing the treasurer didn't mean to publish | implemented |
| [036](./036-moving-money-between-purposes.md) | Moving money between purposes, and saying why it moved | implemented |
| [037](./037-report-shows-the-month-as-it-ended.md) | The report shows each month as it ended | implemented |
| [038](./038-the-month-as-a-balance-walk.md) | The month as a balance walk: start, in, out, adjustments, end | implemented |
| [039](./039-e2e-every-operation-gated-in-ci.md) | Testing: every operation has a journey, and CI runs them | implemented |
| [040](./040-effective-dated-tiers-and-rate-corrections.md) | Effective-dated tiers, and rate corrections that leave a trail | implemented |
| [041](./041-the-funds-time-zone.md) | The fund's time zone: WIB, WITA or WIT | implemented |
| [042](./042-reversing-any-ordinary-transaction.md) | Reversing any ordinary transaction | implemented |
| [043](./043-idempotency-keys-on-immutable-writes.md) | Idempotency keys on immutable writes | implemented |
| [044](./044-twelve-months-of-dues.md) | Twelve months of dues, in the app and on the report | implemented |
| [045](./045-a-public-demo-on-fly.md) | A public demo on Fly.io: the shipped image plus `URUNI_DEMO`, reset on every start | implemented |
| [046](./046-confirms-on-one-record-are-dialogs.md) | A confirm on one record is a dialog, even when it posts | implemented |
| [047](./047-amplop-opens-from-beranda.md) | Amplop opens from Beranda | implemented |
| [048](./048-a-dues-payment-is-one-row.md) | A dues payment is one row | implemented |
| [049](./049-the-reports-period-and-grouping.md) | The report's period and grouping | implemented |
| [050](./050-waiving-a-members-dues.md) | Waiving a member's dues | implemented |
| [051](./051-a-talangan-is-spent-when-it-was-fronted.md) | A talangan is spent when it was fronted | implemented |
| [052](./052-one-port-grid-across-sibling-projects.md) | One port grid across the sibling projects: `167` + project + role | implemented |
| [053](./053-off-site-backups-to-s3.md) | Off-site backups: encrypted uploads to S3-compatible storage | implemented |
| [054](./054-pengaturan-is-an-index-of-sub-pages.md) | Pengaturan is an index of sub-pages | implemented |
| [055](./055-a-settings-page-is-its-own-form.md) | A page for one thing's settings is its own form | implemented |
| [056](./056-one-backup-button-and-a-bucket-that-never-goes-stale.md) | One backup button, and a bucket that never goes stale | implemented |
| [057](./057-one-backup-design-across-sibling-projects.md) | One backup design across the sibling projects | implemented |
| [058](./058-backup-alerts-and-backups-by-mail.md) | Backup alerts and backups by mail | implemented |
| [059](./059-who-stays-signed-in-after-a-restore.md) | Who stays signed in after a restore | implemented |
| [060](./060-what-ends-an-undo-offer.md) | What ends an undo offer | implemented |
| [061](./061-a-confirmed-restore-runs-to-its-end.md) | A confirmed restore runs to its end | implemented |
| [062](./062-a-backup-dated-in-the-future-is-never-the-latest.md) | A backup dated in the future is never the latest | implemented |
| [063](./063-a-restore-needs-the-session-that-asked-for-it.md) | A restore needs the session that asked for it | implemented |
| [064](./064-future-dated-backups-have-a-quota-of-their-own.md) | Future-dated backups have a quota of their own | implemented |
| [065](./065-a-backup-is-proven-before-it-is-relied-on.md) | A backup is proven before it is relied on, and a broken settings file is kept | implemented |
| [066](./066-a-wrong-current-password-costs-a-wait.md) | A wrong current password costs a wait, never a lockout | implemented |

The **Stage** column is the record, and it is all this index says about implementation: `draft` means editable in place, `implemented` means superseding-ADR-only. *Which* slice put code behind a given ADR belongs in that ADR and in the PR that dropped its tag — restated here, this index becomes a changelog.

**A number is claimed when its ADR is written**, first come. No issue or plan reserves one in advance — a reservation would either block the next decision that needs a number or dictate the order decisions get made in.
