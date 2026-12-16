# ADR-055 - A page for one thing's settings is its own form

**Status:** Accepted · implemented at M13 ([#971](https://github.com/kerti/uruni/issues/971)) · drafted with the maintainer 2026-12-17, grilled once, widened to the whole app the same day · change only by adding a superseding ADR · supersedes in part [ADR-032](./032-two-level-navigation.md) ("every non-posting edit is a dialog", and *rename fund* in its dialog table), [ADR-041](./041-the-funds-time-zone.md) (the zone's card and dialog) and [ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md) ("its edits stay dialogs"), for the pages named below; each clause is named at the foot · [ADR index](./README.md)

**Context.** [ADR-032](./032-two-level-navigation.md) made every non-posting edit a dialog, and gave the reason: "with inline forms gone, Anggota and Pengaturan become card lists, which is what keeps them short enough that sections beat tabs." Pengaturan was then one screen, and an inline form in one section pushed every other section down.

[ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md) took that premise away. Each section now has a page of its own, so no form on one page lengthens another. It kept the edits as dialogs because moving them was not its question. Two pages are left with almost nothing but the way into a dialog:

- **Nama dan zona waktu** is two cards, the fund's name and its time zone, each opening a dialog with one field.
- **Akun bendahara** is two buttons, *Ubah email* and *Ubah kata sandi*, each opening a dialog with two or three fields.

On both, the treasurer opens a page and then a dialog over it to edit the one thing the page exists for. The page adds a step and holds nothing in return. The app already edits on the page where the page is one thing's settings: the golongan screen ([ADR-032](./032-two-level-navigation.md), amended at [#285](https://github.com/kerti/uruni/issues/285)) edits one tier, its name and its rates, inline; *Cadangan di luar server* ([ADR-053](./053-off-site-backups-to-s3.md)) is one form.

The rule below is the app's, not Pengaturan's. Read across every screen, a page is about one of three things, and each has its own right shape for an edit.

**Decision.** **What a page is about decides where its edits live.**

1. **A page whose subject is one thing's settings is a form.** Its fields sit on the page and are saved from it, **one form per write**: the fields one request saves share one form and one button. Today: Nama dan zona waktu, Akun bendahara, Cadangan di luar server, a golongan.
2. **A page whose subject is one thing's activity edits that thing's settings in a dialog.** The page exists for what happens to the thing, its money first; its settings change now and then, and a form for them on the page would push the activity down for an edit she rarely makes. Today: the amplop detail (`/incidentals?purpose=<id>`), whose name, target, minimum and recipients stay in their dialog.
3. **A page whose subject is a list of things edits each of them in a dialog.** The page stays a list of cards she scans, and the open edit is a place in the URL (`?edit=`), so Android's back closes it rather than leaving the page ([ADR-032](./032-two-level-navigation.md)). Today: Anggota, Lokasi penyimpanan, Titipan, Kategori iuran, the amplop list on Beranda. **A list that belongs to the one thing a settings page is about** (a golongan's rates) is not this case: its rows are edited in place, as [#285](https://github.com/kerti/uruni/issues/285) settled, since the page has one back and a row's form has no dialog's second escape to compete with.

**The two pages that change:**

- **Nama dan zona waktu:** one write (`PATCH /api/fund` takes both fields, [ADR-041](./041-the-funds-time-zone.md)), so one form with the name and the time zone, filled with the current values, and one *Simpan*. A save sends only what changed; nothing changed sends nothing. The zone keeps ADR-041's direct save with no confirm.
- **Akun bendahara:** two writes, each checking the current password on its own, so two forms, each a named section (*Ubah email*, *Ubah kata sandi*) with a hairline between ([Design-System](../Design-System.md): a hairline between independent sections). The sections name the forms, so the two *Kata sandi saat ini* fields are told apart by the section they sit in. The buttons stay *Simpan email* and *Simpan kata sandi*, never two *Simpan* on one screen.
  - **The email field starts empty**, labelled *Email baru*: a change signs every other device out, so the current address is shown in the page's sentence, not offered back as a value to save. *Simpan email* is enabled only for an address different from the current one.
  - **After a saved change** every password field on the page empties, both forms', since the other form's current password is now stale. **On `wrong_current_password`** only that field empties and takes focus, so a wrong current password never costs her the new one twice. **Any other refusal** (a malformed email, a short password, the mismatch caught in the browser) keeps every field as typed.

**On every settings page that is a form:**

- **No Batal.** Any way off the page (its back link, the footer, the system back) drops what was typed. No unsaved-changes guard: these are fields she can retype in seconds. With no dialog open, ADR-032's reason for `?edit=` (Android's back closing the dialog) does not apply.
- **A lone *Simpan* sits at the end of its form** (`self-end`, as on the golongan screen), primary on the right ([Design-System](../Design-System.md): action rows).
- **Success is a toast**, and the fields keep the saved values. The Akun bendahara page keeps its two toasts; the fund page's one save gets one toast in place of today's two.
- **Old links keep working.** `?edit=fund:name`, `?edit=fund:time_zone`, `?edit=user:email` and `?edit=user:password` still reach their page (the index's redirect, [ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md)); the page drops the parameter, replacing the history entry.

**Not edits, so outside the rule,** on any kind of page: **a confirm on one record** stays a dialog ([ADR-046](./046-confirms-on-one-record-are-dialogs.md): *Buat tautan baru*, removing the off-site settings, *Tutup amplop*); **restore** stays ADR-032's carve-out; **tools** (the PDF picker, the transaction filter) and **read-only details** (an entry, a claim, a cek kas snapshot) stay dialogs. The add-location opening balance stays ADR-032's named exception.

A future page takes the shape of its subject: settings, activity or list.

**Considered and rejected.**

- **Keep the dialogs.** Consistent with ADR-032's letter, but the consistency is with a premise ADR-054 removed, and it costs a step on every visit to a settings page.
- **Scope it to Pengaturan.** The first draft did. Nothing in the test is about Pengaturan, and a rule that names a place is re-argued at the next screen that resembles it.
- **One thing, one form, whatever the page is for.** It would put the amplop's four settings, a member picker among them, on the page whose job is the envelope's money.
- **One form for email and password.** Two writes, each checking the current password and failing on its own; one button for both would let a wrong password on one block the other.
- **The email field filled with the current address.** Saving it unchanged would sign every other device out for nothing.

**Consequences.**

- Four dialogs go (`EditFundNameDialog`, `EditTimeZoneDialog`, the email and the password dialogs), with their four `?edit=` values, which survive only as redirects. No other screen changes: every other page already has its subject's shape.
- Copy: the fund page's one toast is new, and so is where the zone dialog's sentence (`zone.body`) goes, since the page's own sentence already says most of it. *Ubah email* / *Ubah kata sandi* become section headings, and *Simpan email* / *Simpan kata sandi* exist. Proposed in the implementing issue before it is written.
- Tests that open those dialogs drive the page instead: `web/e2e/user.spec.ts`, `time-zone.spec.ts`, `first-run.spec.ts` (the rename), `web/e2e/COVERAGE.md`, and the Settings unit tests including the index's redirect tests.

**Superseded, by clause.**

- **In ADR-032:** "Every non-posting edit is a dialog" gives way to the three cases above; it still holds for a list page and an activity page, which is every place it was first written for except Pengaturan. *Rename fund* leaves the dialog column of its table. Everything else in the dialog section stands.
- **In ADR-041:** the zone's card and its dialog at `?edit=fund:time_zone` (with its *Batal*) become a field on the fund page, saved by its one *Simpan*. The three zones, `PATCH /api/fund` and the save with no confirm stand.
- **In ADR-054:** "its edits stay dialogs ..., addressed by `?edit=` on the page that owns them" no longer holds for the Nama dan zona waktu and Akun bendahara pages. The index, the routes, the back link and the redirects stand.
