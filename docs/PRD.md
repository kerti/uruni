# Uruni — Product Requirements Document

**Version 0.1 · 2026-08-08 · Status: draft (pre-code)**

Companion docs: [`Positioning.md`](./Positioning.md) · [`Decisions.md`](./Decisions.md). Grounded in treasurer interview #1 (kept in the private working vault, not this public repo). This PRD turns those into concrete requirements for a first version.

---

## 1. Summary

Uruni is a mobile app, backed by a community's **own self-hosted always-on server**, that lets a reluctant, non-accountant treasurer record every transaction from their phone and always know the recorded balance matches the real money. The first version serves one validated persona and does one job extremely well: **keep a small group's shared fund honest, with the least possible thinking.**

## 2. The problem (validated)

From interview #1 (office-unit treasurer, 8 people, ~Rp1–2M/month):

- Her hardest, most-hated task is **reconciliation** — making the recorded balance match the real money. Money sits in two places (cash wallet + a *personal* bank account mixed with her salary), the routine and incidental funds get lumped together, and people take cash to shop and forget to record it. So the numbers drift and she has to hunt down the gap.
- **Chasing late payers is not a pain** (small group, everyone pays after payday, in-person nudge works).
- **Transparency is not a felt need** — members never read the ledger — though she wants it to *exist* out of moral duty.
- She's on a laptop today (Google Sheets) but **wants to do it all from her phone**.
- The bar to switch: it must be **simpler than a spreadsheet and reliable enough to replace it** — "kalau malah bikin tambah rumit" is the dealbreaker; "tidak usah berpikir" is the dream.

## 3. Target user

**Primary:** the accidental treasurer of a small group (roughly 5–20 people) who manages routine dues plus occasional collections, wants to work from a phone, and has access to a technical helper to run the server (for interview #1's user, that helper is the maintainer).

**Explicitly not (v1):** large groups (RT with dozens of households), treasurers with no technical helper, and anyone needing accounting-grade bookkeeping. Per project principle, we do not generalize hard.

## 4. Goals & non-goals

**Goals**

1. Record any transaction from the phone in a few taps, anywhere.
2. Always show an honest running balance, and make reconciliation (records vs. real cash + bank) trivial.
3. Model the group's real money shape: two locations, tagged purposes, tiered dues, reimbursements.
4. Be reliable enough to be the *sole* record — safe if the phone is lost.
5. Be simpler than the spreadsheet it replaces.

**Non-goals (v1)**

- Payment reminders / automated chasing.
- Member logins or a member portal (there is a public read-only report link instead — no accounts).
- QRIS/payment-gateway integration, bank sync, receipts-required workflows.
- Accounting journals, analytics dashboards, multi-currency.
- Anything on the "RT operating system" list (residents, voting, complaints, inventory).

## 5. Principles (binding)

- Small groups first
- Simpler than a spreadsheet, reliable enough to replace it
- Mobile-first
- The numbers always add up, and Uruni proves it
- Records that can't be lost
- Your data stays yours (self-hosted; the project holds nothing)
- Free forever
- No feature creep

## 6. Core concept & information model

One community server holds one or more **Funds** (for the validated user, a single shared fund is enough; the model allows more without UI complexity).

Key entities:

- **Fund** — the shared kas. Has a name, a currency (IDR) and a time zone: WIB, WITA or WIT.
- **Account/Location** — where money physically sits: a list the treasurer names, each entry either cash or bank. A fund may hold several of either kind, or only one; the display name is whatever she types, and the seeded default is "Tunai". Locations are added and renamed later, and one that has been used is retired rather than deleted - once its money has moved elsewhere, since a retired location is never counted again. The recorded balance is tracked *per location* because that split is the source of her discrepancies. (v1 assumes the bank is possibly a personal account; Uruni tracks only the kas portion the treasurer reports.)
- **Purpose tag** — every transaction is tagged: `Kas Utama` (routine), a named **Incidental** (e.g. "Duka Pak Budi"), or `Pass-through` (e.g. money collected for team uniforms, to be paid to the maker). One pooled real balance, separated *in meaning*, not in separate pots.
- **Member** — name + role/tier, with the tier held month by month: a change takes effect from a month and never reprices the months before it. No email/phone required (minimize data held).
- **Dues rate** — amount per tier (e.g. warga tetap 50k, kontrak 30k, a new tier not yet priced), effective from a month until the next rate. A mistaken rate is corrected by stating its month again: every month it covers is repriced, the earlier row stays behind, and nothing already paid moves.
- **Transaction** — income or expense; amount; date; location; purpose tag; optional member link (for dues/reimbursement); optional link to the transaction it reverses; optional note; optional receipt photo. Immutable once posted (corrections are new adjusting entries) so the ledger stays trustworthy. An amount is at most Rp999.999.999.999 and a date falls from 2000 up to today in the fund's time zone, so a slipped thumb is refused instead of posted. Saving the same entry again right after a lost answer does not record it twice: each submission carries a key, and the server remembers it for a day (outside the backup).
- **Incidental collection** — a lightweight envelope: target/occasion, contributions in, disbursement out, and a **leftover** that rolls into Kas Utama when it closes.
- **Reconciliation snapshot** — a point-in-time record of expected vs. actual balance per location, any difference, and how it was resolved.

## 7. Functional requirements

### 7.1 Setup & access
- The treasurer signs in to *their community's* server (single treasurer role in v1; optional read-only viewer later). No central Uruni accounts.
- First-run setup: name the fund and choose its time zone (WIB, WITA or WIT, pre-selected from the phone), add members with tiers, set dues rates, set an opening balance per location.
- **Uruni's history starts at adoption.** The opening balance carries everything that came before it, so join dates and dues rates default to the moment of setup and no earlier period is generated as owed. Payments already settled are never re-entered: that money is *inside* the opening balance, and recording it a second time would inflate the recorded balance permanently. The exception is **live arrears** — dues a member genuinely still owes never arrived, so backdating that one member's join date (and the rate's effective month) makes those periods show as outstanding, and the payment is dated the day it actually comes in.

### 7.2 Record a transaction (the everyday action)
- A prominent "add" action reachable in one tap from the home screen.
- Minimum fields: amount, in/out (defaults to out), location and purpose, date (defaults to today). Note and photo optional. **Nothing is chosen for her but the only choice:** location and purpose start blank unless the fund has just one, or the form was opened from somewhere that already says (an amplop's own pos, a member's dues). A remembered location once let a bank deposit be saved as cash, and a wrong location is the error cek kas exists to catch.
- Money that only changes place (cash to the bank, "Pindah lokasi") or purpose ("Pindah pos") is recorded as a value-neutral transfer, and a posted row's pos can be corrected after the fact ("Perbaiki pos") - neither moves the fund's balance.
- A transaction recorded in error is reversed by a new entry, never edited away: the reversal is dated the original's date, unless a cek kas has counted the original since, and then today.
- Recording should feel responsive; the server is the single source of truth and confirms the write quickly.
- Connectivity: **the app requires a live connection.** When offline it is deliberately unavailable — a clear "butuh koneksi" state, with no local data and no queue. This is a user-driven choice: she prefers no "which copy is valid?" ambiguity over any offline capability.

### 7.3 Dues
- View members and, for the current period, who has paid / partially paid / paid in advance (some pay several months at once).
- Mark a dues payment (amount auto-filled from the member's tier, editable; location; cash/transfer).
- Undo a dues payment recorded in error (wrong member, entered twice) — the payment is reversed by a new entry, never edited away, and the member reads as unpaid for that period again.
- **Waive** a member's dues for one or more months when the group decides they owe nothing (a fire, a robbery, a death in the family) - the UI word is **"Putihkan"**, as for a talangan. No money moves; a waived month reads *Diputihkan*, never paid, drops out of arrears, and can be undone. Any note stays the treasurer's, never on the public report ([ADR-050](./ADR/050-waiving-a-members-dues.md)).
- A simple "not yet paid" view. **No reminders, no nagging automation.**
- Each member's status across the last twelve months at a glance - status only, no counts or amounts ([ADR-044](./ADR/044-twelve-months-of-dues.md)).

### 7.4 Reimbursements
- Record that a member fronted money → it becomes owed to them.
- Settle the reimbursement when repaid. Receipt optional and never required (parking Rp2.000 needs no nota). The payout's ledger row is described automatically — which member was reimbursed and the claim's own note — so recent activity and the report read the repayment instead of a bare amount. (Added 2026-09-08.)
- **Waive it** when the member forgives the debt — the UI label is **"Putihkan"**. The claim was real and stays in the history; it just stops being owed. Reversible, because a waive can be mis-entered too. (Added 2026-08-27: settlement was the only exit the model had, so a claim nobody would ever repay sat in "what the fund owes" forever.)
- **Correct or remove a claim entered wrongly** — the wrong amount, the wrong member, or one that should never have existed. Only until it is settled: after that the payout is a posted ledger row, and the correction is an ordinary adjusting entry like any other.
- **Spent when fronted, paid when settled.** A settled talangan counts as spending on the day the member fronted it, in its pos - the month's money out, the report's rows, Arus kas - while the cash leaves the kas on the day it is settled, which is what every balance and cek kas show. A month that holds one side and not the other shows the difference in its walk as *Talangan dibayar kemudian* (+) or *Pelunasan talangan sebelumnya* (-). A talangan cannot be settled before the day it was fronted. An amplop cannot be closed while it has a talangan not yet paid or waived. (Added 2026-11-19, [ADR-051](./ADR/051-a-talangan-is-spent-when-it-was-fronted.md): dated by the settle, the spending landed in the wrong month.)

### 7.5 Incidental collections
- Create an incidental for an occasion (sickness, a death, a birth, a wedding).
- Collect one-off contributions and record the disbursement.
- A contribution may name the member who gave it (optional - a guest or an anonymous giver stays unnamed). An envelope may set a **minimum per member** and name the members it is **for**, who are never expected to give.
- Show who has contributed and how much against the members active on the day the envelope opened, on the envelope's screen and on the public report. A simple "not yet contributed" view. **No reminders, no nagging automation.** ([ADR-034](./ADR/034-envelope-participation.md))
- A contribution named against the wrong member is reversed by a new entry and posted again, as a dues payment is (§7.3).
- On close, show the leftover and **roll it into Kas Utama** through one short form: the location the leftover sits in, the date, and an optional note.
- The occasion can be corrected at any time, open or closed - renaming moves no money and posts no entry.

### 7.6 Pass-through (Titipan)
- Record money collected on behalf of someone else (another group, a vendor, a relief drive) and its forwarding, each as an ordinary transaction tagged `Pass-through`, so the report shows plainly what came in for them and what went out to them.
- **The balance does not exclude it.** While the money sits in the wallet it really is in the wallet, so it counts — §6's "one pooled real balance, separated in meaning, not in separate pots" applies here too. Uruni does not track a levy as owed-but-unpaid and has no second "available" figure; a levy is an ordinary expense on the day it is paid. (Revised 2026-08-12: the original wording promised the balance would never be inflated by pass-through money, which required a second balance the treasurer would have to reconcile in her head — and would have been inconsistent anyway, since incidental collections are earmarked just as firmly and were never excluded. See [ADR-024](./ADR/024-schema-conventions.md).)

### 7.7 Balance & home screen
- Home shows: current total balance, a balance for each location, and a **reconciliation status**: "cocok" or "selisih RpX — cek?".
- Optional breakdown by purpose tag.
- **What the fund owes members** who fronted an expense (talangan not yet settled or waived), as one total, only when above zero. That money is still inside the balance, so while it is owed the balance hero leads with **what the fund can use** (*Dana tersedia*: the balance less what is owed, negative if the debt is larger) and shows how it is made beneath: the cash (*Saldo kas*, what a cek kas counts) and the owed total (*Talangan*), which opens the outstanding talangan list. With nothing owed the hero is the balance alone. The public report and its PDF show the same split. This is not the "second available figure" §7.6 declines for a levy: a levy is not yet owed to anyone, a talangan is a debt a named member holds. (Revised 2026-11-19, #836: as a row below the purposes it sat too far from the balance to stop the balance reading as spendable.)
- **Cash flow (Arus kas):** the running month's money in and money out, two figures in their own section above recent activity - no chart, no comparison ([ADR-038](./ADR/038-the-month-as-a-balance-walk.md)).

### 7.8 Reconciliation (the heart of the product)
- A "reconcile" flow the treasurer can run anytime: she enters the *actual* amount held in each active location — the cash she counted, the kas balance the bank shows her — and Uruni compares each to the recorded figure. A retired location is not asked about.
- If they match: a small, satisfying confirmation.
- If they differ: show the gap per location, list recent transactions to help her spot a missing/duplicated entry, and let her either add the missing transaction or post a noted **adjustment** to square it. Every reconciliation is saved as a snapshot.
- (Future consideration, not v1: encouraging a dedicated non-personal kas account to remove the mixing at the source.)

### 7.9 Public shareable report
- The server exposes a **public, read-only report page** at a stable, unguessable link. The treasurer shares the link once; it stays valid for the life of the app (no rotation required).
- Anyone with the link opens it without logging in.
- The page shows **everything by default** and provides **filters** (month, purpose/tag, member, dues status) so a public viewer can sift the data easily. Its transactions are **grouped by kind** - money in, money out, and the rest - each side with its subtotal, or **by month**, on the page and in the PDF alike ([ADR-049](./ADR/049-the-reports-period-and-grouping.md)).
- Safeguards: long random slug + `noindex` so it isn't discoverable via search; an optional **"regenerate link"** escape hatch if it ever leaks (not required in normal use). Trade-off accepted: because everything is shown, the public URL exposes member names and payment status — fine given the treasurer's transparency intent and the low sensitivity of the data.
- This is a shared page, not a member portal — no accounts, no member logins.
- One month at a time, chosen at the top - or a date range, from one day to another, with each figure as of its last day ([ADR-049](./ADR/049-the-reports-period-and-grouping.md)): a header with the balance, the latest cash check, the balance per purpose (never per location) and what is owed to members - in total, and claim by claim (member, date fronted, pos, amount) - each **as of the month's last day** - or today for the running month, marked "bulan berjalan" - then the month as a walk from the balance it started on, through money in, money out and any adjustment, to the balance it ended on ([ADR-038](./ADR/038-the-month-as-a-balance-walk.md)), that month's transactions, its dues status (no arrears count) opened by up to twelve months of each member's status ending at the month ([ADR-044](./ADR/044-twelve-months-of-dues.md)), and its envelopes. Receipts show as a marker only; the photos stay private. The link is shown, copied and replaced from Pengaturan. ([ADR-035](./ADR/035-public-report.md), [ADR-037](./ADR/037-report-shows-the-month-as-it-ended.md))
- A **monthly PDF** of the same report - or of the date range shown - downloadable from the page and from Pengaturan, for printing or posting in the group chat. (Added 2026-10-02.)

### 7.10 Backup / export
- A full-data **backup file** (canonical: the data as JSON plus every receipt photo) that the treasurer can download anytime, and **restore from inside the app** — no server access needed. An **Excel workbook** is offered as an optional, human-readable secondary format (not necessarily re-importable).
- **Automatic daily backups on the server**, kept for the last several changes, listed in the app and restorable from there. A restore first saves the current state, so it can itself be undone.
- **Optional off-site backups, set up inside the app** (reversed 2026-12-13, [ADR-053](./ADR/053-off-site-backups-to-s3.md)): the treasurer can point Uruni at her own S3-compatible bucket in Pengaturan, and every daily dump, and every one she makes with *Cadangkan sekarang* ([ADR-056](./ADR/056-one-backup-button-and-a-bucket-that-never-goes-stale.md)), is then sent there, **encrypted with a passphrase only she holds**, in the open `age` format, so a dead disk or a deleted server no longer takes the backups with it and a copy opens even without Uruni — no cron job or shell work on the host. Uruni retries on its own until the bucket has every one, shows the last successful off-site backup, and can restore from the bucket in the app. It never deletes remote backups (the bucket's own expiry rule prunes them). A lost passphrase cannot be recovered. Nothing is sent until she turns it on.
- **Optional mail about backups, and backups by mail** (reversed 2026-12-24, [ADR-058](./ADR/058-backup-alerts-and-backups-by-mail.md); cut 2026-09-28), only where the server's owner has set up a mail server. The treasurer is told by mail when the data was restored, and when off-site backups have been failing for a day. She can also have the newest backup mailed to her own address, daily, weekly or on the spot, **always encrypted with her passphrase**, and only when something changed. One too large to attach is announced instead. Mail never carries reminders (§4).

## 8. Non-functional requirements

- **Reliability & backup:** the server is the single source of truth; losing the phone loses nothing. Backup is a full-data **JSON export** (canonical, restorable via import), with an optional **Excel workbook** secondary format, plus **automatic daily server-side backups** restorable in the app (see 7.10).
- **Self-hostable:** **prebuilt Docker images + a `docker compose` template** with minimal config; hosts pull images rather than compile. Bundle TLS/reverse-proxy (e.g. Caddy) since the public report link needs HTTPS. This deployment UX is make-or-break for anyone without a technical helper.
- **Authentication:** **local auth** for the single treasurer in v1 — self-contained, no external identity provider to configure per instance. Optional OIDC/OAuth may come later. The public report page (7.9) is unauthenticated by design.
- **Data minimization:** collect only what the job needs (names, amounts, dates, notes). No member contact info required.
- **Client platform: PWA** — installable to the home screen, no app store (which also dissolves the earlier app-store licensing nuance). Requires a live connection to function (see 7.2).
- **License:** AGPL-3.0 (network clause keeps any modified, hosted instance open).
- **Localization:** Bahasa Indonesia first; IDR/Rupiah formatting; warm, human copy per the brand voice.

## 9. Success criteria

- The treasurer adopts Uruni as her **sole** record and stops opening the laptop/spreadsheet.
- Her monthly reconciliation completes quickly and **unexplained discrepancies drop toward zero**.
- Recording a transaction takes only a few seconds, on the phone, in the moment.
- She reports the feeling she asked for: less to think about.

## 10. Open questions

**Resolved 2026-08-08:** deployment = prebuilt Docker images + `docker compose` (with TLS) · backup = manual JSON export (+ optional Excel), plus optional scheduled server-side dumps and optional email delivery (*email cut and dumps made default 2026-09-28, email back 2026-12-24 for backups only, see 7.10*) · auth = local auth (OIDC later) · platform = PWA · offline = app unavailable when disconnected (no queue) · public report = shows everything with filters (accepts exposing names/payment status) · dedicated kas account = deferred · persona coverage = n=1 accepted.

No product-level open questions remain. Implementation-level decisions (stack, database, framework) are tracked separately — see `Tech-Design.md` (to be created).

## 11. Out of scope / possible future

Member-facing app, multiple treasurers/roles, richer reporting, the emotional-context "what the money became" view (nice-to-have, deferred), dedicated-account guidance, additional personas (RT/large groups), reassigning a posted dues payment to a different member in one step (today: reverse it, then post it again against the right member).
