# ADR-058 - Backup alerts and backups by mail

**Status:** Accepted · implemented at M14 ([#1002](https://github.com/kerti/uruni/issues/1002): [#1010](https://github.com/kerti/uruni/issues/1010) to [#1014](https://github.com/kerti/uruni/issues/1014), and [#1018](https://github.com/kerti/uruni/issues/1018)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-24, in M14 (tech/product alignment), as the shared mail design for Uruni, Afloat and Balances beside [ADR-057](./057-one-backup-design-across-sibling-projects.md) · the **reference text**, adopted by each app in an ADR of its own · reverses, for Uruni, PRD section 7.10's cut of email delivery (2026-09-28) and [ADR-012](./012-backup-and-export.md)'s line on it · [ADR index](./README.md)

**Context.** Uruni cut email in 2026-09 for two reasons. A backup with photos is too large to attach. And scheduled mail is the machinery that reminders are built from, which PRD section 4 rules out. Afloat has never sent mail. Balances sends mail already.

Off-site storage ([ADR-053](./053-off-site-backups-to-s3.md)) needs an S3 bucket, which many treasurers and households cannot set up. The maintainer reversed the cut: **mail is backup redundancy, not reminders**. It carries two things only:
- **alerts** about the backups themselves;
- **the backups**, encrypted.

It never carries reminders or nudges about the data, the dues, or anything else.

**Decision.**

### 1. The operator turns mail on
- **The server's owner sets up SMTP once**, by environment variable, using Balances' set of names under the app's own prefix: `<APP>_SMTP_HOST`, `<APP>_SMTP_PORT`, `<APP>_SMTP_USERNAME`, `<APP>_SMTP_PASSWORD`, `<APP>_EMAIL_FROM_ADDRESS`.
  - **Mail is off when the host is unset.** The app boots, sends nothing and shows no mail option.
  - Mail is on once the host is set. Then a missing port or from address fails startup, as it does in Balances. (Balances keeps its `EMAIL_ENABLED` switch as its own variant; its SMTP and mail variables take the `BALANCES_` prefix like every shared one, ADR-057 section 6.)
- **The demo never sends mail.**
- **How mail is sent is copied from Balances** (its ADR-0020, 0035, 0037):
  - a `Mailer{Send(ctx, Message)}` interface over stdlib `net/smtp` (STARTTLS when offered, PLAIN auth only with a username, a 30s timeout), with a `NoopMailer` when mail is off;
  - every mail is multipart, an HTML part plus a plain-text part, inside one shared layout with values HTML-escaped;
  - copy comes from per-mail localized catalogs in each app's copy surface, rendered in the recipient's language and time zone (the fund's zone in Uruni).
  - **No user-typed value goes into a header.** Subjects come from fixed copy; names, notes and any other typed text appear only in the body, escaped. A display name can hold CR or LF, which in a header would let it add headers of its own.
  - Balances' `Message` has no attachments yet. Adding a multipart/mixed attachment to it is the one new piece, built once and copied by the others.

### 2. Each user chooses for their own mailbox
- Mail goes to the user's **account email**. There is no second address to collect.
- Each person chooses for their own mailbox only. Nobody can subscribe someone else. In Uruni the user is the treasurer.
- Per-user settings:
  - **Backup alerts**: on or off (on by default once mail is set up).
  - **Backups by mail**: off (the default), *daily* or *weekly*.
  - **Send a backup now**: always there while mail is set up, whatever the setting above.
- **Mail state stays out of the backup.** The per-user settings and each user's "last mailed" mark live in a table of their own. That table is not in the backup file and not in the change hash, and writing it touches no row the hash reads (for example a user's `updated_at`). Otherwise every mailed backup would change the data, so the next one would always be due, and switching alerts would count as a change to the fund. After a restore, everyone's mail choices and marks are kept, not rolled back. In Uruni, `uruni rebuild` (the 0.x schema upgrade, which fills a fresh database from a backup) carries the login's row over from the file it replaces, so an upgrade never resets them. A command-line restore onto an instance that never held the tenant starts every member at the defaults (alerts on, backups by mail off), because there are no rows to keep.

### 3. Alerts
Short text mails with no attachment. Each is sent once per event, in the user's language:
- **A restore was done:** by whom, from which backup (date and kind), and when. **It is sent to every member whenever mail is set up, whatever their alerts switch.** A restore replaces the whole tenant, so this is a tamper tripwire, not a preference (Balances' ADR-0036 notice). It is also how [ADR-057](./057-one-backup-design-across-sibling-projects.md) section 9's "members are told" is met. In Uruni it reaches the treasurer, who may learn of a restore someone else did with her credentials. Uruni sends it to the logins as they stood just before the restore as well as to those after it (each address once). An in-app restore keeps the live login (ADR-012), so today the two lists are the same; reading both keeps the tripwire on the people who held the account should a restore path ever replace logins. It goes from a goroutine of its own: the restore has committed, and a slow relay holds only the mail, never the answer. Shutdown waits for it inside the scheduler's bound.
- **A restore was undone** (*Undo last restore*). This alert is also always sent, like the one above.
- **Command-line restores alert too.** A restore run with `<app> restore <file>` sends the same restore alert when mail is set up, best effort. It names the restorer with a fixed catalog phrase in the recipient's language (M18; for example "the server's operator, at the command line"), never the OS user, the host name or a typed name, and the command gains no flag for one. The tripwire has no back door. The CLI never refuses because of mail (M10): with mail off or half set up it restores, then prints one line saying no one was told and why, and a failed send never changes its exit code.
- The alerts switch covers only the one below and its recovery mail.
- **Off-site has been failing for 24h:** once per failure streak, naming its category. A second mail says when it recovers. **The streak is kept on disk**, next to the off-site settings and never in the DB: when it started, and whether its alert went out. A restart then neither hides a streak nor alerts twice, and the recovery mail clears it. The saved start is also the status route's `failure.since`, so that too survives a restart (M4). The "alert went out" mark survives a change of destination, key or passphrase, and the first fully successful run after it sends the recovery mail; *Remove* ends the streak with no mail (M2). A streak counts as alerted once at least one recipient's send was accepted; if none was, the next pass tries again, and a recipient who failed while others succeeded is logged, not retried (M3). The recovery mail is retried the same way (the maintainer, on #1013): the streak's file stays, marked recovered, until a send is accepted or no one has alerts on, and the mail names the first good run; a failure meanwhile continues the same streak: it counts from that failure, keeps its "alert went out" mark, and so sends no second alert, and the recovery mail goes once off-site works. The alert is due once the streak is 24h minus the 5-minute tolerance old (ADR-057 section 3). With mail off the streak is still kept and never counts as alerted, so a streak that crossed the line while mail was off alerts at the first failing run after mail is turned on, if it is still failing. A run of the boot listing alone (it uploads nothing) never ends a streak.
- **A backup was too big to attach** (section 4). This one is part of backups by mail, not an alert: it goes to everyone who has backups by mail on, whatever their alerts switch, because it stands in for a backup they asked for.

### 4. Backups by mail
- **Always encrypted with age**, under the tenant's **backup passphrase**, exactly as an off-site copy is (`.age`, `k<N>`).
  - The passphrase stops being part of the S3 setup only: it becomes a backup setting of its own, which a tenant must have before anyone turns on backups by mail. Without one, turning backups by mail on and *Send a backup now* are each refused with their own error code, and the screen shows the option disabled with a word why (M6).
  - With S3 set up, it is the same passphrase.
  - **It is never stored in the database.** It lives in the settings file outside the DB and the backup directory ([ADR-053](./053-off-site-backups-to-s3.md)), so it never ends up inside the backups it protects.
  - **Removing off-site storage keeps the passphrase.** *Remove* clears the bucket only (endpoint, bucket name, region, keys). The passphrase and its `k<N>` stay in the same settings file, so backups by mail keep working.
  - **The passphrase gets its own place in the settings**, where it can be set, changed or cleared. Changing it raises `k<N>`; clearing it is refused while anyone has backups by mail on, and, with its own error code, while off-site storage is set up (M17): the user removes off-site storage first, and the screen says why. Clearing the passphrase and removing the destination are never one action, and no settings entry ever holds a destination without a passphrase, since encryption is required. Mailed files carry `k<N>` in their names, as bucket copies do.
  - **The key generation means "which passphrase"** (M15). A save that keeps the passphrase sets `N = max(stored N, highest N found at the destination + 1)`; one with a new passphrase sets `N = max(stored N + 1, highest found + 1)`. N rises only for a new passphrase or a destination already holding files at N or above. Removing off-site storage and adding a destination under the same passphrase keeps N. Files under another passphrase are never taken as already uploaded.
    - **A ceiling on what a bucket can cause** (K1, 2026-12-26, [#1018](https://github.com/kerti/uruni/issues/1018)). A real N never comes near 1,000,000, so a save whose destination would push N above it is refused with its own error code (`409 offsite_generation_too_high` in Uruni) and nothing is stored. Which names parse is unchanged.
    - **A passphrase change lists the destination, best effort** (K2, same date). With a destination set, it is listed with a 10-second limit to find the highest N. If the listing fails, or finds an N that would pass the ceiling, N is the stored N + 1. An outage or a hostile bucket never blocks replacing a leaked passphrase; the cost is that files already there at that N, under another passphrase, may then be taken as uploaded.
  - The mail says how to restore: *Pulihkan dari file* accepts the `.age` file and asks for the passphrase (ADR-057 section 7).
- **Cadence:**
  - *daily* and *weekly* send the tenant's newest `scheduled` or `manual` backup, and only when it differs from the last one mailed to this user. Unchanged data sends nothing.
  - *daily* means at most one in any 24h and *weekly* at most one in any 7 days, both measured from the user's "last mailed" instant. A mail goes out only when that window has passed **and** the backup's hash differs from the last one mailed.
  - *Send a backup now* sends the newest one whether it changed or not, and moves both marks (the instant and the hash), so a daily mail does not follow right behind it.
  - *Send a backup now* sends the newest existing backup and never takes one itself (M19). With no backup at all it is refused with its own error code and the screen offers *Cadangkan sekarang*; with only an old one it sends that, and the mail says when it was taken.
  - *Send a backup now* keeps a minimum gap per user since that user's "last mailed" instant, a scheduled mail included (M21): refused with its own error code while too soon. The default is 10 minutes, set by `<APP>_MAIL_SEND_NOW_GAP_MINUTES` in whole minutes. A change of email or passphrase clears the stored mark but not the gap (P8): the last accepted mail is also remembered in memory, and the gap counts from the later of the two. **0 turns the limit off**, so anyone with the password can send as often as they ask, and the env table and the self-hosting guide say so plainly. A negative value, or one that does not parse, refuses the boot.
  - Changing the user's email address clears both marks: the new address gets the next due backup at once.
  - **Changing the backup passphrase clears every user's marks** (M16), both the hash and the instant, so the next pass mails the newest backup under the new passphrase to everyone with backups by mail on, changed or not. A passphrase is changed because it was lost, shared or may be exposed; copies under the new one are the point of the change.
- **Too big to attach.** An encrypted file over `<APP>_MAIL_MAX_ATTACHMENT_MB` (default 20) is not attached (MB here is 1,048,576 bytes, M9). The mail still goes out, says the backup is too big to attach, gives its size, and points to *Unduh* and off-site storage. Delivered, it counts as sent: it moves both marks, or it would go out again at every pass. There is no version without photos and no split into parts. A restore that silently lacks the receipts is worse than an honest "too big".
- **Nothing is locked while a mail is sending** (P1, 2026-12-26). A slow relay would otherwise block the tenant's passphrase, mail and off-site settings. After the send the settings lock is taken, and the marks are written only if the passphrase and the user's email are the ones the mail was made with; the worst case is one extra mail. A guard per user keeps two sends to the same user from overlapping. The address, and for a scheduled mail whether it is still wanted, are read again after encrypting, just before sending.
- **Send a backup now answers once the relay has** (P2): the mail settings, plus whether the file was attached (false: too big, and the mail says so). The password is checked first, then another mail to the same user still going out after a short wait (its own code, P6), no passphrase, no backup, too soon (with the time left to wait), and a send that failed, with its reason. A client that hangs up does not cancel a send in progress. The button sits under the frequency and is disabled while there is no passphrase (P4).
- **A relay is given time for a large file, but not without end.** Progress earns more time, a stalled relay fails in 30 seconds, and one mail may take 5 minutes at most (P5).
- **The gate:**
  - Turning backups by mail on, and every *Send a backup now*, ask for the current password (a fresh sign-in for users without one), on the same throttle key as download and restore (ADR-057 section 7).
  - Turning it off and the alert setting need no password.

### 5. Failures
- **Alerts are best effort**, as all of Balances' mail is: a failed send is logged and never fails the action that caused it.
- **A mailed backup is retried by the cadence itself.** The "last mailed" mark moves only when a send succeeds, so the next tick tries again with no queue. A failed scheduled send is tried at every hourly pass until it succeeds (M22): no back-off and no third mark, and "next due" means the next pass at which the user is due. A failure that keeps going shows in the failure line below and in the log, by its code.
- **The user sees the last failure.** The user's mail settings show the last failure and when it happened, in plain words: one mark (its code and instant) that each failure overwrites and the next success clears (M11). *Send a backup now* answers its failure directly.
- **What counts as the last failure** (P3, 2026-12-26): a scheduled send that failed, and a *Send a backup now* that failed at the mail server or while the backup was being prepared. Not its refusals, and not a send cut off by the server's own shutdown, which is only logged. Besides the mailer's own codes there are three: no passphrase, a settings file that cannot be read, and a backup that could not be prepared. A user whose backups by mail are still on with no passphrase (it can be cleared while the operator has mail off) is never sent an unencrypted one: the pass records *no passphrase* (L6).
- **The user sees the last success too** (M20): one plain line, *last mailed to you: <time>*, from the existing "last mailed" instant, beside the failure line. No new state. The wording and its place are proposed with each app's copy.
- Mail failures never feed the off-site failure line.

### 6. What mail never does
- It carries no reminders and no scheduled messages about anything but backups (PRD section 4 stands).
- It does no tracking pixels, and carries no link that signs the user in and no token of any kind.
- It carries no plain backup, ever.
- **Links** (M13). A plain link to a page of the app is allowed, built only from the configured public URL (`URUNI_BASE_URL` in Uruni), never from a request (no `Host` or `Origin` header): scheduled sends have no request, and a header is the user's to forge. An app without a public-URL setting sends no link (Afloat until its #382). Mail whose job is to deliver a one-time link (an invitation, a password reset) is outside this ADR and gets its own when built.
- **What an alert carries** (M13): a member's display name (in Uruni the user's name, if any), a backup's date, kind and size, an instant, and an off-site failure category. Nothing else of the user's data: no amounts, no descriptions, no records.

**Each app's part.**
- **Uruni:**
  - the SMTP env vars (replacing `TestLoadIgnoresSMTPURL`) and the Mailer copied from Balances;
  - a backup passphrase that no longer depends on S3;
  - the per-user settings, the alerts, backups by mail and the gate.
  - PRD section 7.10, PRD-ID, ADR-012 and Decisions.md record the reversal in the slice that builds it.
- **Afloat:** the same, with per-member settings and a passphrase per Household. kerti/afloat#375 becomes this.
- **Balances:** adds attachments to its `Message`, then the backup alerts and backups by mail on top of its existing mailer. Its restore emails become the section 3 alert.

**Consequences.**
- Treasurers and households without S3 get an off-server copy with no setup beyond their own email, once the operator has set up SMTP.
- One more moving part: an SMTP relay. It is optional and the operator's; with none set, nothing changes.
- The passphrase is now a backup setting, not an off-site setting. Losing it locks both the bucket's copies and the mailed ones.

## Amendments

An amendment corrects a statement of fact about the code that has since become false. It never changes a decision, a trade-off or an accepted cost; that is still a superseding ADR. See the [ADR index](./README.md) for the rule.

**2026-12-27 ([#1033](https://github.com/kerti/uruni/issues/1033))** - section 3 said a failure while the recovery mail is still owed starts a new streak and drops that mail. If the second failure ended within a day, the treasurer was told that off-site was failing and never that it worked again. The maintainer ruled that it is the same streak, first for Afloat (kerti/afloat#379) and then for Uruni, and approved recording it here. The accepted cost: a second failure that lasts sends no new alert, since the last mail anyone got already says it is failing; the status line still shows it.
