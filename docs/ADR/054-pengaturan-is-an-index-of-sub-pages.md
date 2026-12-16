# ADR-054 - Pengaturan is an index of sub-pages

**Status:** Accepted · implemented at M13 ([#957](https://github.com/kerti/uruni/issues/957)) · decided with the maintainer 2026-12-16 · change only by adding a superseding ADR · amended 2026-12-17 (group order) · supersedes in part [ADR-032](./032-two-level-navigation.md) (Pengaturan as one screen of stacked sections, and its "no back control") · superseded in part by [ADR-055](./055-a-settings-page-is-its-own-form.md) (the fund and account pages are forms, not dialogs) · [ADR index](./README.md)

**Context.** [ADR-032](./032-two-level-navigation.md) kept Pengaturan as one screen of sections: "sections when the panels are short and read together". That held while each section was a card list and its edits were dialogs. [ADR-053](./053-off-site-backups-to-s3.md) added *Cadangan di luar server*: seven fields with hints and two warnings, shown inline because a form for where every backup goes is not a one-row dialog. At 390 px the screen is now eight sections long, the Cadangan card's off-site line sits right above the off-site section with the same heading, and the treasurer scrolls past everything she did not come for. Shorter copy is not the answer: full sentences and hints are what make a rarely visited screen usable.

**Decision.** `/settings` becomes an **index**, and each section gets **its own route and page**.

- **The index** lists the sections as rows in four groups, each group with a heading and one sentence: **Akun** (*Akun bendahara*), **Kas ini** (*Nama dan zona waktu*, *Lokasi penyimpanan*, *Titipan*, *Kategori iuran*), **Laporan** (*Laporan publik*), **Cadangan** (*Cadangan*, *Cadangan di luar server*). A row shows the section's name and, where one helps, a short state on the right (the fund's name, a count, the login email, the newest backup's date, *Sudah diatur* / *Belum diatur* / *Perlu perhatian*). The whole row opens the page.
- **Each section is a page** at `/settings/<section>`: `fund`, `locations`, `pass-through`, `dues-tiers`, `report`, `account`, `backup`, `offsite`. Its content moves as it is, full sentences and hints included; its edits stay dialogs ([ADR-032](./032-two-level-navigation.md)'s "every non-posting edit is a dialog" is untouched), addressed by `?edit=` on the page that owns them.
- **A sub-page has a back link to the index** (`BackLink`, *Kembali ke pengaturan*), as the golongan screen already has. This reverses ADR-032's "no back control" for Pengaturan only: a page one level below a footer destination needs a way up that is not the footer, and the footer tab stays highlighted on every sub-page.
- **Old links keep working.** `/settings?edit=<prefix>:...` redirects, with the parameter kept, to the sub-page that owns the prefix; the golongan screen's back target is `/settings/dues-tiers`.

**Considered and rejected.**

- **Tabs.** ADR-032 refused tabs here for a reason that still holds: tabs hide the other panels on a screen she visits rarely, with no muscle memory for what is behind them. An index shows every section's name and state at once.
- **Collapsible sections on one screen.** Same length when open, state hidden when closed, and an extra control per section.
- **Shorter copy.** The hints are what stop a rare visit from being a guess.

**Consequences.**

- Eight routes and one index screen replace one screen. No new setting, no new concept, no API change.
- The doubled "Cadangan di luar server" heading goes: the Cadangan page keeps the one-line off-site status, the off-site page holds the settings.
- The index reads a little of several sections to show their state; each page still owns its own data and its writes.

## Amendments

An amendment corrects a statement of fact about the code that has since become false. It never changes a decision, a trade-off or an accepted cost; that is still a superseding ADR. See the [ADR index](./README.md) for the rule.

**2026-12-17 ([#968](https://github.com/kerti/uruni/issues/968))**: the index's groups now run Akun, Kas ini, Laporan, Cadangan. It read: "four groups, each group with a heading and one sentence: **Kas ini** (*Nama dan zona waktu*, *Lokasi penyimpanan*, *Titipan*, *Kategori iuran*), **Laporan** (*Laporan publik*), **Akun** (*Akun bendahara*), **Cadangan** (*Cadangan*, *Cadangan di luar server*)". The groups, their rows and the decision are unchanged.
