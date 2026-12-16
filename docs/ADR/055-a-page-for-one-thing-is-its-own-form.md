# ADR-055 - A Pengaturan page for one thing is its own form

**Status:** Proposed · `draft` · drafted with the maintainer 2026-12-17, grilled once · supersedes in part, when implemented, [ADR-032](./032-two-level-navigation.md) ("every non-posting edit is a dialog", and *rename fund* in its dialog table), [ADR-041](./041-the-funds-time-zone.md) (the zone's card and dialog) and [ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md) ("its edits stay dialogs"), for the pages named below; each clause is named at the foot · [ADR index](./README.md)

**Context.** [ADR-032](./032-two-level-navigation.md) made every non-posting edit a dialog, and gave the reason: "with inline forms gone, Anggota and Pengaturan become card lists, which is what keeps them short enough that sections beat tabs." Pengaturan was then one screen, and an inline form in one section pushed every other section down.

[ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md) took that premise away. Each section now has a page of its own, so no form on one page lengthens another. It kept the edits as dialogs because moving them was not its question. Two pages are left with almost nothing but the way into a dialog:

- **Nama dan zona waktu** is two cards, the fund's name and its time zone, each opening a dialog with one field.
- **Akun bendahara** is two buttons, *Ubah email* and *Ubah kata sandi*, each opening a dialog with two or three fields.

On both, the treasurer opens a page and then a dialog over it to edit the one thing the page exists for. The page adds a step and holds nothing in return. The app already edits on the page where the page is about one thing: the golongan screen ([ADR-032](./032-two-level-navigation.md), amended at [#285](https://github.com/kerti/uruni/issues/285)) edits one tier, its name and its rates, inline; *Cadangan di luar server* ([ADR-053](./053-off-site-backups-to-s3.md)) is one form.

**Decision.** **A Pengaturan page whose subject is one thing is a form; a page whose subject is a list of things edits each of them in a dialog.** On a page for one thing, the fields sit on the page and are saved from it, **one form per write**: the fields one request saves share one form and one button.

- **Nama dan zona waktu:** one write (`PATCH /api/fund` takes both fields, [ADR-041](./041-the-funds-time-zone.md)), so one form with the name and the time zone, filled with the current values, and one *Simpan*. A save sends only what changed; nothing changed sends nothing. The zone keeps ADR-041's direct save with no confirm.
- **Akun bendahara:** two writes, each checking the current password on its own, so two forms, each a named section (*Ubah email*, *Ubah kata sandi*) with a hairline between ([Design-System](../Design-System.md): a hairline between independent sections). The sections name the forms, so the two *Kata sandi saat ini* fields are told apart by the section they sit in. The buttons stay *Simpan email* and *Simpan kata sandi*, never two *Simpan* on one screen.
  - **The email field starts empty**, labelled *Email baru*: a change signs every other device out, so the current address is shown in the page's sentence, not offered back as a value to save. *Simpan email* is enabled only for an address different from the current one.
  - **After a saved change** every password field on the page empties, both forms', since the other form's current password is now stale. **On `wrong_current_password`** only that field empties and takes focus, so a wrong current password never costs her the new one twice. **Any other refusal** (a malformed email, a short password, the mismatch caught in the browser) keeps every field as typed.
- **No Batal.** Any way off the page (its back link, the footer, the system back) drops what was typed. No unsaved-changes guard: these are fields she can retype in seconds. With no dialog open, ADR-032's reason for `?edit=` on these pages (Android's back closing the dialog) no longer applies.
- **A lone *Simpan* sits at the end of its form** (`self-end`, as on the golongan screen), primary on the right ([Design-System](../Design-System.md): action rows).
- **Success is a toast**, and the fields keep the saved values. The Akun bendahara page keeps its two toasts; the fund page's one save gets one toast in place of today's two.
- **Old links keep working.** `?edit=fund:name`, `?edit=fund:time_zone`, `?edit=user:email` and `?edit=user:password` still reach their page (the index's redirect, [ADR-054](./054-pengaturan-is-an-index-of-sub-pages.md)); the page drops the parameter, replacing the history entry.

**What stays a dialog,** each for a reason that does not depend on Pengaturan's length:

- **A thing in a list** (Lokasi penyimpanan, Titipan, Kategori iuran): adding one, editing one. A list that grows cannot also be an editor without giving every row a second mode, which is what the dialog avoids. The add-location opening balance stays [ADR-032](./032-two-level-navigation.md)'s named exception.
- **A confirm on one record** ([ADR-046](./046-confirms-on-one-record-are-dialogs.md)): *Buat tautan baru* on Laporan publik, removing the off-site settings.
- **Restore** (ADR-032's carve-out) and **the PDF picker** on Laporan publik: tools over one file, not edits.

A future page about one thing follows the rule; a future page that is a list does not.

**Considered and rejected.**

- **Keep the dialogs.** Consistent with the rest of Pengaturan, but the consistency is with a premise ADR-054 removed, and it costs a step on every visit.
- **One form for email and password.** Two writes, each checking the current password and failing on its own; one button for both would let a wrong password on one block the other.
- **The email field filled with the current address.** Saving it unchanged would sign every other device out for nothing.
- **Inline editing of list rows.** Rejected above: a second mode per row.

**Consequences.**

- Four dialogs go (`EditFundNameDialog`, `EditTimeZoneDialog`, the email and the password dialogs), with their four `?edit=` values, which survive only as redirects.
- Copy: the fund page's one toast is new, and so is where the zone dialog's sentence (`zone.body`) goes, since the page's own sentence already says most of it. *Ubah email* / *Ubah kata sandi* become section headings, and *Simpan email* / *Simpan kata sandi* exist. Proposed in the implementing issue before it is written.
- Tests that open those dialogs drive the page instead: `web/e2e/user.spec.ts`, `time-zone.spec.ts`, `first-run.spec.ts` (the rename), `web/e2e/COVERAGE.md`, and the Settings unit tests including the index's redirect tests.

**Superseded, by clause (when implemented).**

- **In ADR-032:** "Every non-posting edit is a dialog" gives way to this rule for a Pengaturan page about one thing, and *rename fund* leaves the dialog column of its table. The reason it gave ("with inline forms gone, ... Pengaturan become[s] card lists") no longer holds for Pengaturan after ADR-054. Everything else in the dialog section stands.
- **In ADR-041:** the zone's card and its dialog at `?edit=fund:time_zone` (with its *Batal*) become a field on the fund page, saved by its one *Simpan*. The three zones, `PATCH /api/fund` and the save with no confirm stand.
- **In ADR-054:** "its edits stay dialogs ..., addressed by `?edit=` on the page that owns them" no longer holds for the Nama dan zona waktu and Akun bendahara pages. The index, the routes, the back link and the redirects stand.
