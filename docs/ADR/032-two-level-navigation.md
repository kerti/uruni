# ADR-032 — Two-level navigation: five noun slots, one privileged verb

**Status:** Accepted · implemented at M7 ([#368](https://github.com/kerti/uruni/issues/368)) · superseded in part by [ADR-038](./038-the-month-as-a-balance-walk.md) · superseded in part by [ADR-046](./046-confirms-on-one-record-are-dialogs.md) · superseded in part by [ADR-047](./047-amplop-opens-from-beranda.md) · superseded in part by [ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md) (Pengaturan's sections become sub-pages) · superseded in part by [ADR-055](./055-a-settings-page-is-its-own-form.md) ("every non-posting edit is a dialog" holds for list and activity pages; a settings page is a form) · change only by adding a superseding ADR · [ADR index](./README.md)

**Context.** [#212](https://github.com/kerti/uruni/issues/212) was filed because home had become the place new features land: reimbursements ([#151](https://github.com/kerti/uruni/issues/151)) and incidentals ([#152](https://github.com/kerti/uruni/issues/152)) each arrived as another button under the balance hero, and receipts ([#153](https://github.com/kerti/uruni/issues/153)/[#154](https://github.com/kerti/uruni/issues/154)) plus M7's report were queued to arrive the same way. The issue names the symptom. Grilled 2026-09-10, the cause turned out to be larger than the symptom, in two ways.

**First, the footer bar is incoherent.** M6.15 gave the app five destinations — Beranda, Catat, Iuran, Anggota, Pengaturan — and four of them are nouns while one is a verb. That mix is why a new feature has no obvious slot: a receipt is a noun, exporting is a verb, and neither has a home. The issue's own proposal doubled down, mirroring four domains as history tabs under Beranda *and* as input tabs under Catat — eight destinations for four concepts, and no rule the treasurer could learn for which held what.

**Second, and worse: four features required by the PRD have no entry point anywhere in the SPA**, and two more (M7, M8) are queued behind the same gap.

| PRD | Missing surface | Server side |
|---|---|---|
| §6 Account/Location | transfer between locations | `POST /api/transfers` exists ([#213](https://github.com/kerti/uruni/issues/213)) |
| §7.1 | opening balance for a location added after setup | `POST /api/accounts` accepts an optional `opening_balance`, posted inside the same transaction as the account ([#230](https://github.com/kerti/uruni/issues/230)) |
| §7.7 | breakdown by purpose tag | `GET /api/balances` already returns `purposes[]`; `Home.tsx` uses it only as a name lookup |
| §7.8 | reconciliation snapshot history | `GET /api/reconciliations`, `/{id}` exist; no client function at all |
| §7.3 | dues payment history | **nothing** — only `/api/dues-status` |
| §7.9, §7.10 | report link, export | M7 and M8 |

So this is not a tidying pass on one screen. It is the information architecture the rest of `0.x` hangs off, and [ADR-031](./031-posting-to-a-closed-incidental.md) already deferred to it in writing: a purpose that goes negative *"depends on the negative balance being visible, and today it is not... Where they belong is the information-architecture question in #212."*

## Decision

**Five footer slots hold nouns, with exactly one privileged verb. Tabs exist in exactly one place. Every non-posting edit is a dialog.**

### The bar

`Beranda · Riwayat · Catat · Anggota · Pengaturan`

**Catat is the only verb, and it earns that** from PRD §7.2, which requires *"a prominent add action reachable in one tap."* Every other create or edit is reached from the noun it belongs to. One rule, and it is short enough to be learned by accident: **Catat records money moving; everything else is edited where it lives.**

**Iuran loses its slot** and becomes a tab under Riwayat. The tab is the dues payment history, a list like its three siblings; the status matrix is its own screen at `/dues`, opened from a row at the top of the tab. This is the cost of coherence and it was taken deliberately: dues status is one reading of one month, and it was occupying a fifth of the app's navigation. An earlier draft put the matrix at the top of the tab itself; #228 showed a monthly reading stacked over an unbounded list reads as clutter, and it was the one panel breaking this ADR's own rule that tabs hold lists.

**Catat renders as a raised centre action** — a Forest circle jutting above the bar and carrying the icon, its label kept below on the same baseline as the other four. This does not revive the add-FAB that M6.15 removed: that FAB was removed because *"a screen may not have two entry points"*, and a loud tab is still one door. Forest rather than the Sage accent, because Design-System.md makes Forest the action colour and white on Sage does not clear AA; it shares a hue with the balance hero, which `Home.tsx` already accepts and separates by shape and elevation.

**One consequence must be paid in the same PR.** The footer's active state is currently Forest-versus-muted, so a permanently-Forest Catat would read as "you are here" on every screen. So the active marker is a line above the current slot, not colour alone and the same for all five: the circle never changes with the route.

**Slot order is convention, not reach.** A right-handed thumb reaches the right of the bar most easily, which argues for putting Anggota and Pengaturan — opened monthly — on the left and Riwayat on the right. Rejected: Beranda not being first is more confusing than a marginal reach win is worth, and `Shell.tsx` already argues the header's fund-name link is not a substitute for a reachable Beranda tab. The raised centre Catat takes the single best spot for the action she performs most, which is where the reach budget is actually spent.

### The second level

**Tabs when every panel is an unbounded list. Sections when the panels are short and read together.** Applied, that puts tabs in exactly one place:

- **Riwayat** — tabs: `Transaksi · Iuran · Talangan · Cek kas`. Four unbounded lists, one visible at a time, each paged and searchable on its own.
- **Beranda** — no second level. It is the calm screen; it gets nothing to choose.
- **Anggota** — no second level. The roster only.
- **Pengaturan** — sections, as today.

**Tabs are routes, never component state.** `/history/dues` through an `<Outlet/>` — the path is English like every route, and only the tab's label reads *Iuran*. `Shell.tsx` already states the reason for the footer and it holds one level down: *"a deep link and a back button must both land on the right tab."* This is also why shadcn's `tabs` component is not adopted — it would invite `useState` and quietly break both.

**Cek kas is read-only, and must stay so.** It lists past snapshots and opens them. It carries no "start a reconciliation" control: M6.10's ruling is that the banner on Beranda *is* that flow's affordance, and a button here would be the second door that ruling refused. Listing snapshots is a different verb against a different object, which is why the tab itself is not a violation.

### Where the homeless features land

**Incidentals are not history — they are a live balance, so they go on Beranda.** PRD §7.7's unbuilt *"optional breakdown by purpose tag"* becomes the entry point: each open incidental and each pass-through purpose (**Titipan**, the label `copy` already uses) renders as a row with its balance. Tapping an incidental opens its envelope; a pass-through has no envelope to open, so tapping a Titipan row - or Kas Utama's, which heads the list (#387) - opens Riwayat → Transaksi filtered to that purpose (2026-10-03). This builds §7.7, gives incidentals a home matching what they are, satisfies ADR-031's deferred requirement in the same stroke, and removes a button from Beranda rather than adding one. A **closed** envelope drops off Beranda and is reachable through Riwayat → Transaksi filtered to its purpose — the right asymmetry: open envelopes are current business, closed ones are the record.

~~Beranda's order becomes: hero, per-location rows, reconciliation banner, **purpose breakdown**, recent five.~~ **Superseded by [ADR-038](./038-the-month-as-a-balance-walk.md)**: an **Arus kas** section (the running month's money in and out) sits below the divider, ahead of the recent five.

**Superseded by [ADR-047](./047-amplop-opens-from-beranda.md)**, which moves Buka amplop and the closed list to Beranda and removes Pengaturan's section; the two paragraphs below are the record of the earlier placement. **Opening a *new* envelope is Pengaturan's, not Beranda's** (amended 2026-09-16, [#263](https://github.com/kerti/uruni/issues/263)). The paragraph above settled where an envelope is *read* and left where one is *created* unstated, and the gap was real: with the button gone from Beranda, nothing in the app reached the open form at all. It cannot go back on Beranda, and not only because of the rule above — the purpose breakdown renders nothing at all when no envelope is open and no Titipan exists, which is exactly the state a treasurer is in the moment she wants her first envelope. An affordance inside that section would be invisible precisely when it is needed.

It belongs with Titipan instead, because they are the same object. [`CONTEXT.md`](../../CONTEXT.md) makes **incidental** and **pass-through** two kinds of one `purpose`, and adding a pass-through is already a Pengaturan section. So the app teaches one rule rather than two: **a purpose is created in Pengaturan, then it appears in Beranda's breakdown and money flows through Catat.** An incidental is that, with a lifecycle attached — and the lifecycle acts (contribute, disburse, close, reopen) stay where they already are, on the envelope itself.

**The `/incidentals` list screen is retired by the same stroke.** Its card list *is* the Pengaturan section, so keeping both would be the duplication this ADR exists to remove; and its open/all tabs were component state, which the tabs-are-routes rule above does not allow anyway. What survives is the detail view at `/incidentals?purpose=<id>`, reached from a Beranda row and from a Pengaturan card. The section lists the open envelopes, and gathers the closed ones behind one row — *Amplop yang sudah ditutup (N)* — into `/incidentals/closed`, a single list most recently closed first ([#319](https://github.com/kerti/uruni/issues/319)): closed envelopes accumulate over a fund's lifetime, and listing them all turned Pengaturan into a wall of them. That screen is not the retired list come back — it holds only what Pengaturan no longer shows, so nothing is listed twice, and it has no tabs. Closed envelopes are never hidden, only one tap further, and that door is still what gives reopening ([ADR-031](./031-posting-to-a-closed-incidental.md)) a way in that does not wait on [#262](https://github.com/kerti/uruni/issues/262).

**Beranda keeps the recent-five peek**, with a link into Riwayat → Transaksi. Not duplication: it is the evidence for the post-record confirmation. `App.tsx`'s `handleRecorded` navigates to `/` and Home refetches precisely so *"a new entry is visible in recent activity without a manual refresh"*, and moving the list wholesale would end every recording on a screen that cannot show it worked.

**Transfer between locations becomes a third direction in the record form** — `Uang masuk` / `Uang keluar` / **`Pindah lokasi`**. Choosing it swaps the single location field for from/to and hides purpose, which a transfer does not have. The label is new copy: "Uang pindah" reads broken beside the two that exist, and "Transfer" is the English identifier [`CONTEXT.md`](../../CONTEXT.md) reserves for the row pair, not a label. `Pindah lokasi` names what is actually different — the money is neither entering nor leaving, it is changing place. Rejected: a separate route off Catat, which turns Catat into a menu and forfeits §7.2's one tap; and a dialog from Beranda's location rows, which posts to the ledger and so breaks this ADR's own dialog rule.

**Dues payment is the record form's fourth *Jenis*: `Iuran`** ([#315](https://github.com/kerti/uruni/issues/315)). A dues payment moves money, so by this ADR's own rule it belongs under Catat; until #315 it was reachable only through Riwayat → Iuran → the status matrix. It follows the transfer precedent above rather than becoming a route off Catat: choosing `Iuran` swaps the form's fields for the dues form's (member, periods, amount) and the heading for *Catat pembayaran iuran*, and Catat still opens straight into a form, one tap from the footer. The toggle is the sub-menu — four stacked icon-over-caption segments fit 375px, and it is the same word as Riwayat's `Iuran` tab, where the payment then appears. Rejected: a link above the form, tried on-device and read as out of place on the app's most-used screen. The status matrix keeps its own **Catat pembayaran** button, since paying often starts from "who hasn't paid yet"; it opens `/record?type=dues` (the old `/dues/payment` redirects there), and saving or *Batal* return through whichever door she came in by.

**Tier management leaves Anggota for Pengaturan.** This supersedes the placement in M6.16/M6.17, whose stated reason was that *"a member's tier is set on the member, so the two are read and edited in one sitting."* That premise stops holding here, because the roster row now **displays** the tier's effect (below) — the two are read together on the roster itself and written together only rarely. (Shipped in that order and not the other: [#232](https://github.com/kerti/uruni/issues/232) moved the section in M6.31, [#233](https://github.com/kerti/uruni/issues/233) adds the display in M6.32. Between the two, Anggota shows the tier name it always did — the move costs the roster nothing it had.) Anggota gets its full height for one long, searchable, paged list; Pengaturan gains a genuinely settings-shaped thing; and the app keeps exactly one screen where tabs mean anything.

### The roster row, and a word that does not exist yet

The member row carries **name, tier name, current rate, and an arrears badge**. The first three are period-independent and come free from calls Anggota already makes.

The badge is new, and its definition is the load-bearing part. It reports arrears **strictly before the current period**:

| Arrears | Row reads |
|---|---|
| none owed before this period — including paid-ahead, and a member who joined this period | **no badge**, a quiet row |
| any period before this one not fully paid | **`Tunggakan N bulan`**, N counted in whole periods |

A part-paid earlier period counts as one month of tunggakan, the same as an unpaid one. The badge is a triage signal, and the detail lives where she acts on it: Catat's `Iuran` form lists every period a chosen member still owes, a part-paid one by what remains (`Sisa`). A second state to distinguish them would add a word to say something already said one step away.

**Two rejected alternatives, both of which were proposed and both of which fail.**

*Current-period dues status on the row* — rejected. `getDuesStatus` is period-scoped, so this drags a period selector into Anggota, at which point Anggota contains the Iuran matrix and the treasurer has no rule for which screen answers "sudah bayar belum?" — the duplication this whole ADR exists to remove.

*A tri-state including the current period* ("paid everything up to and including now") — rejected for a sharper reason. On the first of every month the entire roster would flip to unpaid at once, and for the first weeks of every month the badge could not distinguish a member who simply has not paid yet — normal, benign, expected — from one six periods behind, which is the only thing the badge is worth having for. The signal drowns in noise every month, worst exactly when she is chasing collections. It also has no room for PRD §7.3's *"paid in advance."*

**The word is `tunggakan`, and it is not a new one.** PRD-ID §7.1 already says *"**tunggakan** yang masih nyata"* and `copy.dues` already says *"iuran tertunggak"*; this ADR adopts that word rather than coining one, per [`CONTEXT.md`](../../CONTEXT.md)'s standing rule that a concept gets one word and no synonyms.

**What it must not reuse is the period vocabulary**, and an earlier draft of this ADR did. `copy.dues.status` ships `Belum bayar` / `Bayar sebagian` / `Lunas` / `Lunas — sudah bayar di muka` for **the current period**, and PRD §7.3 defines exactly those three states. Spending `Lunas` again on a cumulative meaning would put two disagreeing readings of the same word on screen at once — the Anggota badge and the Iuran matrix — and a treasurer who catches them disagreeing trusts neither. Hence a badge that is either absent or a count: it borrows no word the period states have claimed.

**One source of truth for what is owed.** The list field computes through the same ledger function `GET /api/members/{id}/outstanding-dues` uses, never a second SQL expression. Two implementations of a member's debt will eventually disagree, and this is trust-core territory (`CLAUDE.md` rule 2). Reuse also inherits PRD §7.1 for free: history starts at adoption, no pre-adoption period is generated as owed, backdating a join date is the only way one appears, and a new member therefore carries no badge on day one.

### Editing surfaces

**A dialog edits one row and posts no ledger entry. Anything that moves money is a route.**

| Dialog | Route |
|---|---|
| rename fund · add/rename/retire location · add/edit pass-through purpose · add/edit member · add a tier · open an incidental · rename an incidental · **correct a peruntukan** | record transaction · transfer · dues payment · reimbursement claim · reconcile count |

Every dialog in that column is hosted by the noun it belongs to, which for **open an incidental** is the Pengaturan section added in [#263](https://github.com/kerti/uruni/issues/263) — see "Where the homeless features land" above for why an incidental is a purpose and so lands beside Titipan rather than on Beranda.

**A golongan is edited on its own screen, not in a dialog** (amended, [#285](https://github.com/kerti/uruni/issues/285)). This table first listed *add/edit tier* and *add/edit rate* as dialogs, and [#232](https://github.com/kerti/uruni/issues/232) built them that way: one dialog holding a rename form, a correction form per rate and an add-tarif card. It was the wrong shape twice over. A golongan's rate history is an unbounded list, which this ADR's own line puts on a screen; and correcting a row inside the dialog gave her two backs, a Batal that returned to the list and an Esc or backdrop tap that discarded everything, with nothing saying which was coming. That is the ambiguity *no nested dialogs* exists to prevent, reached without nesting anything. So Pengaturan's Golongan section keeps one dialog, *add a golongan* (`?edit=tier:new`), and a card opens `/dues-tiers?tier=<id>`: the same shape as the envelope detail view above, with one way in, a redirect to Pengaturan when the parameter names nothing, and one way back. Renaming a golongan, adding, correcting or removing a tarif, and deleting the golongan all happen there as ordinary inline forms. The dialog rule is untouched, since none of it posts a ledger entry.

**Rename an incidental** ([#264](https://github.com/kerti/uruni/issues/264)) passes the same test as every row above it - it edits one row and posts no ledger entry - but it is hosted on the envelope's own detail screen rather than the Pengaturan card list it shares a table row with. The "hosted by the noun it belongs to" rule holds; it is the noun that moved. That card already navigates to the detail screen, and a second affordance on it would crowd a list built card-shaped to stay short.

A **closed** envelope gets the button too, alone in this column in editing something already done. The typo in an occasion is usually caught only once the occasion is over and someone reads the report, and reopening an envelope to fix a spelling mistake is the same rewrite-history-for-a-typo that #264 exists to remove. The objection #264 raises itself is that the occasion appears on the public report, so a rename does change what a past reader saw. The answer is the precedent the fund's own name already sets - it heads that same report and is renameable (`updateFund`) - because the ledger is untouched either way: a label reads differently after a correction, the money it labels does not.

**The rule is narrower than "posts no ledger entry", and this is the wording** (revised 2026-09-18, [#276](https://github.com/kerti/uruni/issues/276)): **a dialog may post only when the posting is value-neutral and carries a single field.** Correcting a peruntukan ([ADR-033](./033-correcting-a-posted-purpose.md)) posts two legs, so the original phrasing would have made it a route - but the pair cannot move a balance in any month, and the body carries one field, the target tag. The fear this rule was written about is named below: "a posting dismissible by a stray backdrop tap is the wrong shape for the one thing this app must not get wrong." A correction dismissed by a stray tap does nothing at all. It does not reach the opening-balance exception stated further down: that posting moves value and shares its dialog with a location's name and kind, so it stays a named exception. The rule still refuses every money form.

**The control is the peruntukan itself, not the row** ([#276](https://github.com/kerti/uruni/issues/276)). Transaction rows are interactive for the first time here, and the affordance is deliberately the smallest one that works: eligibility varies row by row, so a tappable row would be a dead tap on a dues row and a live one on the expense beneath it with nothing to tell them apart, while a button of its own would either break the amount column's right alignment - the column she scans - or add 44px to every eligible row on the app's densest unbounded list. A second action on a row becomes a second control; a third earns a `(...)` menu, since a menu holding one item is an extra tap and a hidden label for no gain. [#212](https://github.com/kerti/uruni/issues/212) inherits that, rather than meeting it cold.

**Since [#359](https://github.com/kerti/uruni/issues/359) the whole card is a button too** - a full-card button *underneath* the row's own controls, opening the entry in full in a read-only dialog addressed as `?entry=<id>`. It edits nothing, so the dialog rule is not touched, and the correction stays on the peruntukan: eligibility still varies per row. What no longer holds is the premise above that a tappable row would be a dead tap on some rows, since every row now opens something.

Money forms stay screens because they carry five or more fields, a photo picker ([#154](https://github.com/kerti/uruni/issues/154)), smart defaults and a success handoff — and because a posting dismissible by a stray backdrop tap is the wrong shape for the one thing this app must not get wrong. The effect on the admin screens is the point: with inline forms gone, Anggota and Pengaturan become card lists, which is what keeps them short enough that sections beat tabs.

**An open dialog is a search parameter** — `/settings?edit=location:3` (English path and key; Bahasa lives only in copy). Android's back gesture then closes the dialog instead of leaving the screen, the state is deep-linkable, and no component holds modal state. Same argument as tabs-are-routes, one level further down.

**A section clears only the values it owns** (added 2026-09-16, after [#263](https://github.com/kerti/uruni/issues/263) broke this in e2e). Pengaturan renders every section against one URL, so once more than one of them owns an `?edit=` dialog they all read the same param. A section that strips whatever it cannot parse will therefore strip the value its neighbour's open dialog is living on and close it mid-edit - racily, depending on whose list resolves first. So "not mine" and "mine but malformed" are different answers: a foreign prefix is left untouched, and only a value carrying this section's own prefix is ever cleared. Section-level tests cannot see this - a section mounted alone has nobody to collide with - so the guard is a test that mounts Pengaturan whole (`screens/Settings/index.test.tsx`).

**Centred modal, the same shape as Balances' dialog** (revised 2026-09-10 after an iPhone review of the first build, which shipped a bottom sheet that read wrong beside the rest of the app): inset 1rem from each side, `max-h-[90dvh]`, scrolling inside its own padding so a focused field's ring is never clipped, and a footer strip holding the decision's two buttons side by side, half the row each, primary on the right — one departure from Balances, which stacks them full-width on a phone. The objection that first chose the sheet — the keyboard covers whatever sits low — turned out to apply to both shapes: iOS slides the keyboard over the layout viewport instead of shrinking it, and the sheet's buttons went under it too. It is answered by measuring `visualViewport` and centring the dialog in what is still visible, not by the shape.

**No new dependency.** Radix's dialog, already installed through the `radix-ui` package, is worth it for focus trap, focus restore and background inerting, all easy to get subtly wrong by hand. `vaul` and `tw-animate-css` are **not** added; the enter and exit motion is two keyframes. Rule 7, fewest moving parts.

**No nested dialogs, ever.** Deleting a member from inside an edit dialog confirms inline within that dialog; a second layer over the first is unescapable on a phone. Never `window.confirm()`. Destructive copy names the consequence, in terracotta and never alarm-red — a retired location and a deleted one are different things (PRD §6). Every card's edit affordance clears 44px; the `sm` button variant does not.

**Attachment and restore flows are carved out** (added 2026-10-01, [#155](https://github.com/kerti/uruni/issues/155)). `ReceiptDialog`, `RestoreDialog` and `ReceiptViewer` ([#154](https://github.com/kerti/uruni/issues/154), [#325](https://github.com/kerti/uruni/issues/325), [#326](https://github.com/kerti/uruni/issues/326)) hold their open state in the component, and the viewer opens over the receipt dialog. They are tools over one entry or one file, not places in the app: nothing deep-links to a photo picker or a restore in progress, and the viewer is a full-screen image, not a second decision. The search-parameter and no-nesting rules above govern the dialogs a treasurer navigates between; these three sit outside them.

**One named exception, stated rather than hidden.** The add-location dialog carries an **optional opening balance**, which is a ledger posting inside a dialog. PRD §7.1 gives every location an opening balance but the setup wizard only reaches the ones existing at setup, so a bank account added in March currently has no way to state what is in it. An opening balance is a property of a location's birth, not a transaction she would ever go looking for; it happens once per location and never again, and the field is hidden entirely when editing an existing location. The alternative — a `Saldo awal` route visited once and never found again — is worse.

A location and its opening balance are saved in the same database transaction — a refused balance leaves no location behind, and there is no longer any way to add one afterward for a location that was created without it. Setup does the same for every account it starts a fund with: a bad amount or date anywhere in the batch aborts the whole setup call rather than one account. This is #230's uniform rule, not a dialog-specific one ([#230](https://github.com/kerti/uruni/issues/230)).

### Lists: paging and search

**Load more, keyset cursor, 25 a page, newest first.**

- **Load-more over infinite scroll.** With a fixed footer, infinite scroll puts the bar over the thing being reached for, loses scroll position on back-navigation, and has no bottom — the treasurer scanning for one entry never learns whether she has seen everything. A button is a touch target under our control.
- **Keyset over `LIMIT`/`OFFSET`.** Dates are backdatable (§7.2 defaults to today, editable), so a row can land in the middle of a newest-first list between two fetches; offset then silently skips or duplicates. `(occurred_on DESC, id DESC)` cannot. Equal difficulty in SQLite, and rule 7 asks for the best SQLite SQL rather than the portable subset.
- **Newest-first is a change.** `GET /api/transactions` answers oldest-first today and `Home.tsx` compensates with `.slice(-5).reverse()`; server-side ordering retires that.

**Search is a server parameter, a case-insensitive substring match, no FTS5.** Written as `INSTR(LOWER(col), LOWER(q)) > 0` rather than `LIKE ... ESCAPE`: sqlc 1.31.1 silently drops every repeated `sqlc.narg` inside a `COLLATE NOCASE LIKE ... ESCAPE` clause (no error, the query ships wrong), and `INSTR` has no wildcards to escape. `LOWER`, like `NOCASE`, folds ASCII only.

**Client-side filtering of a paged list is prohibited outright.** Filtering the 25 rows that happen to be loaded looks like it works and quietly lies: she searches "Budi", sees two rows, and concludes there are two. If a list is paged, its search goes to the server.

FTS5 is rejected for scale, not ignorance: a virtual table, sync triggers and a second copy of the text, to beat `LIKE` across a few thousand rows. An RT of 50 members generates roughly 600 dues rows and a few hundred transactions a year.

| List | Search over |
|---|---|
| Anggota | member name |
| Transaksi | note, purpose name, member name, and exact amount when the input is all digits |
| Iuran | member name |
| Talangan | member name, note |
| Cek kas | none — a handful of dated snapshots a year |

`?q=` lives in the URL for the same reason tabs do. Input is debounced, and a keystroke without signal shows the offline state honestly rather than reading as "no results" — §7.2, connection required.

**Filters are held back to M7, with one carve-out.** PRD §7.9 specifies month, purpose, member, income/expense and dues status **for the public report**. Riwayat gets search, nothing more. (This paragraph first promised a period filter as well; none was built, nothing in the PRD asks for one outside the public report, and so it is struck rather than left standing as a promise.) Porting the full filter set into the private app builds M7's screen twice, which is exactly the creep `CLAUDE.md`'s prime directive names.

The carve-out is **purpose**, and it is this ADR paying its own debt rather than an exception granted on the side: the incidentals decision above drops a closed envelope off Beranda and names *"Riwayat → Transaksi filtered to its purpose"* as the record that replaces it. A filter this ADR relies on for the only route to a whole class of object cannot also be the filter it defers. [#262](https://github.com/kerti/uruni/issues/262) builds it, and the shape is what keeps it from becoming M7 early: **a deep link Transaksi renders and can clear, never a chooser it offers**. `?purpose=<id>` on `/history/transactions`, set by a link from an envelope's detail screen and from Beranda's Kas Utama and Titipan rows, and by nothing else, named on screen with the word the record form already uses, and composing with `?q=` and the keyset cursor rather than replacing either. The remaining four filters, and any UI for choosing one, stay M7's. *(2026-10-05: M7 delivered them on Transaksi - month, pos, member and direction behind one filter dialog, under the report's own params - in [#424](https://github.com/kerti/uruni/issues/424); dues status is the Iuran tab's period and belum-bayar toggle, which already existed.)*

## Consequences

**Every PRD feature now has exactly one address**, including the six that had none. Transfer and opening balance reach the ledger through Catat and the location dialog; the purpose breakdown and reconciliation history become Beranda and Riwayat; dues payment history gets the endpoint it never had; M7's report link and M8's export are Pengaturan sections, decided before either is built rather than after.

**Three server-side additions**, none of them in the ledger's arithmetic: keyset paging plus search on four list endpoints, a `GET /api/dues-payments` that does not exist, and an arrears field on the member list computed through the existing outstanding-dues path. `GET /api/transactions` changing to newest-first is a breaking change to an endpoint only this SPA consumes.

**One documented placement is superseded** — M6.16/M6.17 putting tiers with the roster — and its reasoning is answered above rather than dropped. M6.10's single-door ruling and M6.15's footer both survive intact.

**The bar is now full.** Five slots, and the rule that fills them is a rule about nouns, so the next feature does not get a slot: it gets an address inside one. That is the whole point, and it will feel like a constraint the first time something does not obviously fit. It should.

**Tabs exist in one place, which is what makes them mean something.** The risk is the opposite of the one this ADR started from: a future screen wanting "just two tabs" because tabs now exist in the codebase. The rule — unbounded lists only — is the defence, and Anggota is the worked example of refusing them.

**This is more than one slice**, and must not be built as one PR.
