# ADR-057 - One backup design across the sibling projects

**Status:** Accepted · implemented at M14 ([#998](https://github.com/kerti/uruni/issues/998) to [#1001](https://github.com/kerti/uruni/issues/1001) and [#1007](https://github.com/kerti/uruni/issues/1007)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-24, in M14 (tech/product alignment), from a side-by-side comparison of Uruni (main 4ce87da), Afloat (main f119f16) and Balances (main c89338d) · this is the **reference text**: Uruni is the reference copy, never the authority, so Afloat and Balances each adopt it in an ADR of their own that names their variant · supersedes in part [ADR-012](./012-backup-and-export.md), [ADR-053](./053-off-site-backups-to-s3.md) and [ADR-056](./056-one-backup-button-and-a-bucket-that-never-goes-stale.md) where they differ from it · superseded in part by [ADR-059](./059-who-stays-signed-in-after-a-restore.md) (section 7: a restore no longer signs the restorer out) and by [ADR-060](./060-what-ends-an-undo-offer.md) (section 7: what ends an undo offer) and by [ADR-062](./062-a-backup-dated-in-the-future-is-never-the-latest.md) (section 3: which backup is the newest) and by [ADR-064](./064-future-dated-backups-have-a-quota-of-their-own.md) (section 2: the quotas, for backups dated in the future) · [ADR index](./README.md)

**Context.** Uruni and Afloat built backups and off-site copies separately. They then converged by copying (Afloat took `internal/offsite` from Uruni, and Uruni took ADR-056's press rule as Afloat had it), but they still differ in names, wire shapes, time encoding, screen order and a few edge rules. Balances has only a manual export so far. Its issue #352 proposes an ops-level `pg_dump`. The maintainer wants one design that Balances can copy without having to reconcile two codebases.

The three apps differ in ways that are real:

| | Uruni | Afloat | Balances |
|---|---|---|---|
| Tenancy | one fund per instance, one user | many Households, many users | many Households, many users |
| Tenant ID | none | `household_id` | `household_id` |
| Attachments | receipt photos | none | none |
| Engine | SQLite | SQLite | Postgres, moving to SQLite (its ADR-0060) |

The design below is written for the **multi-tenant case**. Uruni is the case with one tenant and attachments. Everything not named as a variant is the same in all three.

**Decision.**

### 1. The file
- **One backup holds one tenant:** a logical export, not a database file. It is **gzipped JSON** (`.json.gz`), or a **zip** when the app has attachments (Uruni). The file carries a totals block that restore proves its numbers against before it commits.
- **`format_version`** is one integer. It stays **frozen and is edited in place while no real data exists**. From the first release that holds real data, every change adds an N to N+1 upgrade step with a golden fixture. A file newer than the build is refused. (Uruni is at 3 with a chain; Balances is at 6 with a chain; Afloat is at 1, frozen until v1.0. All three follow this rule.)
- **Name:** `<app>-[<tenant_id>-]<YYYYMMDD>-<HHMMSS>-<kind>-fv<N>-<hash12>.<ext>`, stamped in **UTC**. The tenant segment is left out with one tenant. Old names stay readable. Uruni adds a `utc` zone token after the time, because there a name without a token has always meant WIB (ADR-041).

### 2. Kinds and slots
- `scheduled` keeps 7, `manual` keeps 3, `pre_restore` keeps 3. Each kind is rotated on its own, per tenant.
- On the wire the kind is `scheduled`, `manual` or `pre_restore`. In file names it is `scheduled`, `manual` or `pre-restore` (hyphenated, as Afloat writes it). Uruni's old `daily` names stay readable and count as `scheduled`.
- Separately, a pre-upgrade database copy (`VACUUM INTO`, newest 3, with a boot marker) is not a backup kind and never uploads.

### 3. The scheduler
- **A pass every hour, at a set minute** (Afloat M24, 2026-12-24). `<APP>_SCHEDULE_MINUTE` (0 to 59; a value out of range or that does not parse refuses the boot) names the minute, and passes run at that minute of every hour, aligned to the clock, not to boot. Defaults differ per app so one box with one of each is safe unconfigured: **Uruni :00, Afloat :20, Balances :40**. Several apps or instances rebooted together would otherwise run every pass at once (backups, plus scrypt for uploads and mail, about 162 MiB per app at peak). The self-hosting guide tells anyone running several instances on one box to space them at least 5 minutes apart.
- **Boot waits for the minute.** At boot only the off-site listing runs (no scrypt), so the status is right within seconds. Backups, uploads and mail wait for the set minute, Uruni's format-version backup included: the pre-upgrade database copy is still taken at boot and covers the wait. **The one exception is Uruni's public demo** (ADR-045): it writes one `scheduled` backup at boot, because it resets at most hourly and runs alone, with no off-site and no scrypt, so there is no reboot burst to space out and its backup list would otherwise be empty for up to an hour after each reset. A real instance never writes at boot. Saving off-site settings still starts an upload at once, off the set minute: a save is a person's action, like the press, not the reboot burst this guards against.
- **A 5-minute tolerance on every window.** A pass that reaches a tenant a little sooner than the day before would otherwise slip the daily time an hour later, so each window is its length minus 5 minutes: a `scheduled` backup is due once the newest is at least 23h55m old, a mail at 24h or 7 days minus 5 minutes, and the off-site-failing alert once a failure streak is 24h minus 5 minutes old (ADR-058). One rule for every window the scheduler keeps.
- **Change check.** Nothing is written unless the tenant's hash differs from its newest `scheduled` or `manual` backup. A `pre_restore` backup is never the baseline.
- **A rolling 24h window.** A `scheduled` backup is written only if the newest `scheduled` one is at least 24h old (less the 5-minute tolerance above). The window needs no time zone, and a `manual` backup does not reset it. (This replaces Uruni's "one per calendar day in the fund's zone".)
- **A `pre_restore` backup is reused** when it already equals the live rows, so restore does not write a fresh one.

### 4. The button
`POST /api/backups` writes a `manual` backup when the data changed, and answers with that backup's entry. When nothing changed it answers with the newest one, and in that case it uploads that backup if the destination lacks it. This is [ADR-056](./056-one-backup-button-and-a-bucket-that-never-goes-stale.md)'s rule:
- only the scheduler writes;
- a press joins only a run that has not started;
- one finaliser makes sure `pending` never sticks;
- a press is `uploaded_fresh` if a backup any press wrote is held after the run, including across a re-arm.

How the run is numbered is up to each implementation.

### 5. Off-site (ADR-053 as built, plus these rules)
**What is copied as built:**
- the `internal/offsite` package: SigV4, age with a scrypt work factor of 17, GC on scrypt slot release;
- a settings file outside the DB and the backup directory, `0600` in a `0700` directory, holding one entry per tenant. An unreadable file never fails boot.
- remote names `<backup name without ext>.k<N>.<ext>.age`;
- the app never deletes, and catch-up uploads everything missing, newest first. Only `scheduled` and `manual` upload.

**The rules this ADR adds:**
- **7-day refresh.** Re-put the **newest local backup that is not dated in the future** when its held copy's `LastModified` is more than 7 days old. This is Uruni's choice of target: it protects the newest copy this server can still re-put. `last_offsite_at` is clamped to now as well.
- **Remove.** Remove clears the button result at once, whether pending or answered, so the status goes blank. Remove does **not** start a run.
- **Save to a different destination.** This clears an answered press and answers a pending one `failed`/`other` at once.
- **Save that keeps the destination.** The button result is kept. The destination is the endpoint, bucket, region, path style, access key and key generation, so a new access key counts as a different one, and a new secret key alone does not.
- **Failure.** `failure` is `{category, since, at}` over ADR-053's ten categories.
- **Connection test.** It answers put, get and list each on its own (get is not tried after a put that failed), with a per-tenant probe name.

### 6. The API contract
- `GET /api/backups` returns `{items, offsite_state, last_backup_at?}`. Each item is `{name, kind, taken_at, format_version, size_bytes, location}`, where `location` is `server` or `server_and_offsite`. The app may add fields of its own, such as Uruni's `can_restore`.
- `GET /api/offsite/backups` returns `{items:[{name, kind, taken_at, size_bytes, current_passphrase}]}`, one row per backup at its highest key generation. **`name` is the plain backup name: the server strips `k<N>`, never the client.**
- `GET /api/offsite/status` returns `{running, pending, button?, last_offsite_at?, failure?}`. It is read from memory and is cheap enough to poll.
- **Every timestamp on the wire is UTC** in one fixed form (`...Z`). **On the backup routes it is whole seconds**, `2006-01-02T15:04:05Z` (ruled 2026-12-24): `taken_at`, `last_backup_at` and the off-site status times, whatever precision an app stores. An app's other routes pick their own precision. The client formats it in the viewer's zone: the fund's zone in Uruni, the member's zone in a multi-user app.
- **Environment variables carry the app's prefix**, every shared one included (ruled 2026-12-24): `URUNI_`, `AFLOAT_`, `BALANCES_`. Balances, whose variables have none today, prefixes all of them in one breaking upgrade, `SMTP_*` included; when, and how old names are met, is its own ADR's call.
- **Error codes:** each app keeps its own house style for case. This ADR names the cases, not the spelling:
  - the write failed;
  - the backup is too large;
  - the off-site settings are unreadable;
  - the format is too new;
  - a passphrase is required, or wrong;
  - the backup is in the demo.

### 7. Re-authentication and restore
- **The current password is asked** before a download, a restore and every off-site change, all on one throttle key. A user with no password (for example Balances' Google sign-in) signs in again instead.
- **Restore has two steps:** an inspect step that writes nothing and shows a preview, then a confirm step. The confirm writes the `pre_restore` backup and restores in one transaction, so a restore is never partial. The tenant hash is checked again under `BEGIN IMMEDIATE`, and the transaction has a 60-second limit.
- **The confirm is the password, not a typed word.** The preview names what is erased and what is loaded: the tenant being replaced and the backup's date, with each app's own counts. Then the current password (or a fresh sign-in) confirms. There is no typed *ERASE* or *RESTORE*, and no checkbox for an empty tenant. The password already stops a stray tap and also checks who is asking, so a second gate for the same risk adds friction and no safety. (Balances' typed *ERASE* over a populated household is replaced.)
- **Undo last restore.** After a successful restore, the Cadangan card shows one button, *Kembalikan data sebelumnya*, that restores the `pre_restore` backup that restore wrote or reused, after the same password check and in a small confirm. Reversibility protects better than friction, because it also covers the person who confirmed without reading. This is OpenTodo's pattern (`RestoreSection.tsx`, *Undo last restore*). The offer is server state, a small file in the backup directory outside the database and outside every backup, so it survives the sign-out a restore causes and a restart. It holds only while the tenant still equals what the restore loaded, by hash, so Undo never throws away work done after the restore; a read that finds it no longer holds deletes it. Retention never prunes the dump it names while it holds. After that, the `pre_restore` row in the list is the way back. The list route carries it as `undo: {name, restored_at}`, absent when there is no offer. **The undo names the backup it goes back to:** the request sends that `name` beside the password, and one that is not the current offer is refused as if there were none, with nothing changed. An undo leaves an offer of its own, so without the name a stale screen or a second press would undo the undo while saying the opposite.
- **From the bucket.** The stored passphrase is tried first. A passphrase field appears only after the stored one is refused, for an older key generation.
- **From a file.** The upload accepts a plain backup **or an `.age` file with a typed passphrase**. This is the way back when the server is lost but the bucket survives.
- **From the command line.** `<app> restore <file>` is the operator's door to a server where the app will not start, and it reads `.age` too. Afloat has it. Uruni decides between it and `uruni rebuild` in its Production milestone. In Balances it stays parked until off-site lands.

### 8. The screen (the Cadangan card or its counterpart)
Top to bottom:
1. **Cadangkan sekarang** (primary).
2. Its press line (`role=status`), about the copy to the bucket, when off-site is set up. **A press always gets an answer:** with no off-site storage the app still says that a backup was made or that nothing changed, each app in its own way (Uruni on this line, Afloat in a toast).
3. The status, on **two lines**: *Cadangan terakhir: \<time\>*, then *Di luar server: \<time\>* only when off-site is set up.
4. The failure line, if there is one.
5. **One list** merging local and bucket rows by plain name, newest `taken_at` first, then name descending. Each row is one whole-row button:
   - an icon for where the backup lives: `HardDrives` for this server only, `CloudCheck` for both, `Cloud` for the bucket only (Phosphor duotone);
   - line 1 is the date and time;
   - line 2 is the kind and where the backup lives.

   The accessible name puts a screen-reader-only verb first and has no `aria-label`. The row opens a detail dialog:
   - a record summary (date, kind, where);
   - actions: *Unduh* (hidden for a bucket-only row) and *Pulihkan* with `ArrowCounterClockwise`.

   The restore confirm **replaces** the dialog and never stacks on it.
6. **Pulihkan dari berkas** (outline, last). The label is each app's own word for "a file you upload": Uruni says *Pulihkan dari file*, its copy's word throughout.

**Uruni's extra controls.** *Kembalikan data sebelumnya* (section 7, shown only while the last restore can be undone) sits right under the status and failure lines, above the list. *Unduh cadangan* (a fresh full export) sits at the bottom, just before *Pulihkan dari file*. A backup from an older format says so only in its detail dialog, in a *Versi* row; the list row's second line stays kind and where.

The place a backup lives is never labelled "Lokasi" (in Uruni that word means a money location). The copy has no em dash.

### 9. Multi-user apps only (Afloat, Balances; Uruni has one user)
- **Only members restore.** The person restoring must be a member in the backup.
- **Members are told.** After a restore, every member gets the restore alert of [ADR-058](./058-backup-alerts-and-backups-by-mail.md) whenever mail is set up, whatever their alerts switch. In Uruni that is the treasurer.

### 10. The demo
A press writes a local copy only. The off-site routes answer 403.

**Each app's part.**
- **Uruni.** Make four changes:
  - **Scheduler:** the rolling 24h window; reuse of an equal `pre_restore` backup.
  - **Names:** the `scheduled`/`pre_restore` kind names; UTC names.
  - **API:**
    - wrap `GET /api/backups`;
    - send `taken_at` in UTC and drop `date`;
    - send `location` as `server`/`server_and_offsite`;
    - add `current_passphrase` to the bucket list;
    - strip `k<N>` on the server.
  - **Restore:** ask the password on download; accept an `.age` upload; *Undo last restore*; Remove starts no run; the screen order and the status on two lines.
- **Afloat.** Make three changes:
  - **Screen:** the card order, the status on two lines, the accessible name, the record-summary dialog with the Pulihkan icon, and no "Lokasi".
  - **Multi-user:** any part of section 9 it lacks.
  - **Restore:** the password as the confirm and *Undo last restore* (section 7).
  - **Check:** a press's `uploaded_fresh` survives a re-arm.
- **Balances.** Rescope #352 to "adopt this design". That means:
  - in-app per-household backups, on Postgres now or SQLite later;
  - off-site with `internal/offsite`;
  - this API and screen;
  - a quarterly restore drill as an ops step on top.

  The password confirm and *Undo last restore* replace its typed *ERASE* and its checkbox. Its UTC rule also covers the row timestamps that today carry the server's offset.

**When a variant is needed, copy the app that already has it.** A variant this ADR names as one app's is that app's to show:

| An app later needs | Copy from |
|---|---|
| Attachments (images) in its backups: the zip layout with its files, and restoring them | **Uruni** |
| Sending mail: the transport and templates ([ADR-058](./058-backup-alerts-and-backups-by-mail.md)) | **Balances** |
| More than one tenant per instance: tenant-keyed names, settings, rotation and scheduler | **Afloat** |
| More than one user: the membership gate (section 9) | **Balances** (Afloat for anything Balances lacks) |

The app being copied stays the reference, not the authority (see the status line). The app that copies records what it took in its own ADR.

**Consequences.**
- One description of backups, three implementations. Balances copies this ADR and Afloat's code (the multi-tenant shape), not two codebases.
- Uruni renames kinds and fields that its own ADRs and CONTEXT.md use (`daily`, `at`, `local`/`both`). Old file names stay readable, so nothing on a live server is orphaned.
- Each app's own ADR stays its authority. A later change to the shared design is a new ADR here first, then a follow-up in each app.

## Amendments

An amendment corrects a statement of fact about the code that has since become false. It never changes a decision, a trade-off or an accepted cost; that is still a superseding ADR. See the [ADR index](./README.md) for the rule.

**2026-12-26 ([#1025](https://github.com/kerti/uruni/issues/1025))** - section 7 described *Undo last restore* as asking the password only. The request now also names the backup it goes back to, and a name that is not the current offer's is refused (Uruni: the same `410 restore_undo_unavailable` as no offer). The decision is unchanged: undo still brings back the data from just before the last restore, and this is what makes it do only that. Approved by the maintainer as an amendment, following the ruling for Afloat (U7, kerti/afloat#374).

**2026-12-26 ([#1029](https://github.com/kerti/uruni/issues/1029))** - the parity check between Uruni and Afloat found two statements that neither app's code matched, and the maintainer approved correcting the text. Section 8 said the press line is shown "only when off-site is set up", which left a press without off-site storage unanswered; both apps do answer it. Section 5 gave "a rotated key" as a save that keeps the destination and the button result; in both apps the access key is part of what names the destination, so changing it drops the result, and only a secret key changed alone keeps it. Section 5 also now says what both apps do with the test's get after a failed put. No decision changed.

**2026-12-27 ([#1030](https://github.com/kerti/uruni/issues/1030))** - section 7 gave the restore's transaction a 10-second ceiling, which Uruni never had. Measured before building it, a backup near Uruni's 64 MB data cap (125,000 transactions) takes 10 seconds on an Apple M4, so on a slower server that ceiling would refuse a large fund on every try. The maintainer ruled 60 seconds, for Uruni and for Afloat (kerti/afloat#402), and approved this entry. The limit is there to stop a restore that hangs, not to set a speed.
