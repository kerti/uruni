# ADR-056 - One backup button, and a bucket that never goes stale

**Status:** Accepted · implemented at M14 ([#992](https://github.com/kerti/uruni/issues/992)) - decided with the maintainer 2026-12-23, alongside Afloat's convergence on Uruni's off-site design (kerti/afloat#363) · change only by adding a superseding ADR · supersedes in part [ADR-053](./053-off-site-backups-to-s3.md) (*Cadangkan sekarang*, *What uploads*, *Catch-up*, *Remote retention* and the rejected `manual` kind) and [ADR-045](./045-a-public-demo-on-fly.md) (its 2026-12-16 amendment, the demo's refusal of the button); each clause is named at the foot · [ADR index](./README.md)

**Context.** [ADR-053](./053-off-site-backups-to-s3.md) put *Cadangkan sekarang* on the off-site card. A press asks the scheduler for a tick and answers `requested`, `already_pending` or `not_set_up`. So a treasurer without a bucket has no button at all, and the button sits on a different card from the list of backups it adds to. Afloat, which shares Uruni's backup design wherever it can, has one button on the page that lists local and off-site backups together. Its button works with or without off-site storage and keeps its own retention quota. The maintainer wants the generic machinery (backups, off-site, auth, logging) to be the same across the sibling projects, with Uruni as the reference.

Two gaps came up while looking at this:

- **Local history can be pushed out.** If the button works without off-site, ADR-053's accepted cost stops being harmless. Button dumps are kind `daily`, and retention keeps the last seven *versions*, so an afternoon of presses can push the week's scheduled history off the server. ADR-053 accepted this because the bucket still held what was evicted locally. Without a bucket, nothing does.
- **The bucket can go stale.** Uruni never deletes; the bucket's lifecycle rule expires objects after N days. With a fund that does not change, nothing new is uploaded, and catch-up uploads a dump again only once the rule has expired it. So the newest off-site copy can be anywhere from 0 to N-1 days old. If the server is lost near the end of that window, the operator has about a day before the last off-site copy is gone too. Off-site storage exists for exactly that case.

**Decision.**

**1. One button, on the Cadangan card, with or without off-site.** *Cadangkan sekarang* leaves the off-site card (Cadangan di luar server keeps *Tes koneksi*) and joins the Cadangan card, which already lists the local dumps and the bucket's together. It is `POST /api/backups`, beside the existing `GET /api/backups`. It takes no body and no password, and it is under the backup transfer deadlines, since it waits while a zip is written.

- **201** with the new dump's entry (name, kind, instant) when the fund changed since the newest `daily` or `manual` dump and a `manual` dump was written.
- **200** with the newest dump's entry when nothing changed. Nothing is written.
- A dump that could not be written answers an error with its own code (`backup_write_failed`) and is logged as a tick failure is. It never feeds the off-site failure line.

The answer is the same with or without off-site. `POST /api/offsite/backup-now` and its three states are removed. The SPA is its only caller, and this is still `0.x`.

**2. The handler still never writes a dump.** ADR-053's one-writer rule stands: only the scheduler's goroutine writes dumps. The handler sends on `RunNow` with a reply slot and **waits for how that tick ended**. Two presses that arrive before that tick starts share it and get the same answer; a press that arrives once it has started gets a tick of its own (4). If the client goes away, the tick still finishes, and so does the upload after it. The hourly tick is unchanged.

**3. Button dumps are their own kind, `manual`.** This reverses ADR-053's rejection of a separate kind, because the reason it was rejected (off-site only) no longer holds.

- **Retention** is three separate quotas: the newest 7 `daily`, the newest 3 `manual` and the newest 3 `pre-restore`. A `manual` dump never pushes out a `daily` one.
- **The change check** compares against the newest `daily` or `manual` dump, so an unchanged fund is never dumped twice. A scheduled tick after a press finds no change and writes nothing.
- **The daily window** ("today already has its dump") counts `daily` dumps only. A press does not stand in for the day's scheduled dump.
- **The name** carries `manual` where it carries `daily` today. `ListDumps`, the restore list and the uploader all learn the kind. The restore list labels it; the copy goes through the terminology sweep.
- **Off-site:** `manual` dumps are uploaded like `daily` ones. A backup that silently stays local gives a false sense of safety. `pre-restore` dumps and pre-upgrade snapshots still never leave the server.

**4. With off-site set, the press result is unchanged.** A press sets `pending`, and `GET /api/offsite/status`'s `button` carries (a) `nothing_new`, (b) `uploaded_existing`, (c) `uploaded_fresh` or `failed` with its category, decided as ADR-053 decides it. The Cadangan card shows the result now. With off-site not set up, a press records no `pending` and no `button`; the POST's 201 or 200 is the whole answer. Settled with Afloat so both projects behave the same:

- **A press clears the previous `button`** before it answers, so the card waits for `pending` to clear and reads `button`. It no longer compares `button.at` against a baseline.
- **Only an upload run that starts after the press's own tick has ended answers it.** A run already in flight may have listed the bucket before the new dump existed, so it cannot say (a) or (c) truthfully.
- **A second press joins or re-arms.** While the first press's tick is still waiting to start, a second press joins it (2). Once that tick has started, it may already have checked for changes before the newest entry, so a second press re-arms: a new tick after it, `button` cleared again, answered by a run that starts after that tick.
- **One finaliser keeps `pending` from sticking.** Unreadable settings, a Save or Remove mid-run, or a recovered panic answers `failed`, category `other`.
- **A name dated later than the app's clock is ignored for `last_offsite_at`.** That covers clock trouble or an object someone put in the bucket. The dump is still listed and restorable; it just cannot make the status claim a backup newer than now.

- **A re-arm keeps what the earlier presses did.** A dump an earlier press's tick wrote still makes the answer (c), and uploads count from the first press still pending. An upload made by a run already in flight at the press counts as sent since the press, as ADR-053 has it, so the answer can be (b) even though that run did not answer.
- **A destination that changes under a pending press.** A Save that replaces it answers the press `failed`, category `other`. A Remove drops the press: there is nothing set up any more, so the status is blank, with no `pending` and no `button`. Any change of destination also drops a button left over from the old one, so setting off-site up again never opens on a stale answer.
- **The refresh targets the newest held dump by the same clamped rule as `last_offsite_at`:** a name dated in the future is neither counted nor refreshed, and a zero `LastModified` is unknown and never refreshed. The threshold is strictly more than 7 days (7 days exactly does not refresh).

`GET /api/offsite/status` reads memory only and is never refused, the demo included: with off-site not set up (always, in the demo) it is the blank 200.

**5. Keep the bucket's newest copy fresh.** Each catch-up run already lists the bucket, and the listing carries each object's `LastModified`. After its uploads, the run looks at the newest local dump (`daily` or `manual`). If that dump's object under the current key generation was last modified more than **7 days** ago, by the server's clock, the run uploads it again **under the same name**. The content is the same; the age ciphertext is fresh, since age encrypts with a new file key every time.

- The newest off-site copy is then never more than about 7 days old. A lost server leaves at least N-7 days to act.
- Nothing changes locally: no extra dump, and no retention slot taken.
- It needs no new permission. It is the `PutObject` the uploader already holds, and `DeleteObject` is still never called. On a versioned bucket it adds one version a week, which noncurrent-version expiry ages out. Under Object Lock it is a new version, which the lock allows.
- **A refresh is not an upload for the button's result.** A press answered by a run that only refreshed is still (a). `last_offsite_at` keeps its meaning, the instant of the newest dump the bucket holds, read from the dump's name and never from `LastModified`.
- A failed refresh is a failed run, with the same categories and the same failure line. The next tick retries.
- Clock skew between the server and the provider is irrelevant at a threshold of days.

**6. The operator's side, in `SELF-HOSTING.md`.** The lifecycle rule must expire objects after **at least 30 days** (90 recommended), so the 7-day refresh leaves a margin. The guide also states what to do when the server is lost: **suspend the lifecycle rule, or copy the newest object out of the bucket, before anything else**, then restore on a fresh host.

**7. The demo allows the press.** A demo cannot have off-site storage set (ADR-045's refusal of the settings stands), so its press only ever writes a local `manual` dump, and only when something changed. Three slots bound it. The refusal of *Cadangkan sekarang* added by ADR-045's 2026-12-16 amendment goes; `demo_offsite_locked` still covers the settings and `.age` uploads.

**Not changed:** `format_version` and `uruni.json`; the schema; the off-site settings file; the key generation in remote names; the ten failure categories; restore from the bucket; ADR-013's single in-process ticker; ADR-004's single connection.

**Rejected.**

- **A heartbeat dump** written at least weekly even when nothing changed. It protects the bucket as well as the refresh does, but it bends ADR-012's "only if it changed" and takes a local retention slot each week, for no gain.
- **Writing the dump in the request handler,** as Afloat does. It would give the same answer with less machinery, but it gives up ADR-053's one-writer rule, and a press racing the hourly tick could write two dumps. Waiting on the tick gives Afloat's answer without that.
- **Keeping `requested` / `already_pending` / `not_set_up`.** They only existed because the button was an off-site action. A treasurer without a bucket deserves a plain answer.
- **Keeping button dumps `daily`** and accepting the eviction. That holds only while a bucket keeps what is evicted locally, which is no longer the only case.
- **Replacing the day's previous button dump instead of adding one.** It bounds the churn, but it deletes a dump the treasurer asked for, and the rule is harder to explain than a quota.
- **Reading the bucket's lifecycle rule to pick the threshold.** `GetBucketLifecycleConfiguration` is a new permission and is not implemented the same way everywhere. A fixed 7 days plus a documented minimum is simpler and enough.

**Consequences.**

- One slice: the scheduler's reply slot and the `manual` kind (`internal/backup`), the uploader's refresh, the route (`internal/http`), the button's move (`web/src`), and the docs. ADR-012's list of kinds and quotas and `SELF-HOSTING.md` change in the same PR, since both already have code behind them.
- Afloat lands on the same shape: one `POST /api/backups` (201/200), a separate `manual` kind (3 slots, uploaded), the press result in the off-site status only when off-site is set, and the 7-day refresh. The one difference that remains is internal: Afloat writes in the handler, Uruni waits on the tick.
- A busy afternoon of presses churns three slots, never the week.

**Superseded clauses.**

- [ADR-053](./053-off-site-backups-to-s3.md), *Cadangkan sekarang asks the scheduler's own goroutine for a tick*: the route, its states and the card it sits on are replaced by 1, 2 and 4. The (a) to (c) logic stands.
- ADR-053, *How the second dump on one day fits ADR-012*: button dumps are `manual` (3), not `daily`, and the accepted cost goes away.
- ADR-053, *What uploads*: `manual` dumps upload too.
- ADR-053, *Catch-up*: the run also refreshes the newest copy (5).
- ADR-053, *Remote retention*: the lifecycle minimum and the lost-server step (6).
- ADR-053, *Rejected*: "A separate `manual` dump kind for the button" is reversed.
- [ADR-045](./045-a-public-demo-on-fly.md), amendment 2026-12-16: the demo no longer refuses the button (7).
