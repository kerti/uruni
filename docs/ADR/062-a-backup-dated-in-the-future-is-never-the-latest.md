# ADR-062 - A backup dated in the future is never the latest

**Status:** Accepted · implemented at M14 ([#1048](https://github.com/kerti/uruni/issues/1048)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is · supersedes in part ADR-057 (section 3, wherever it says *newest*) · superseded in part by [ADR-064](./064-future-dated-backups-have-a-quota-of-their-own.md) (such a backup has a quota of its own) · [ADR index](./README.md)

**Context.** A server whose clock was ahead for a while leaves backups with names dated later than now. Once the clock is right again, the newest name is not the newest backup. Some rules already allowed for this (the 24-hour window, the 7-day refresh, the off-site status, backups by mail). Others did not: every press, and after an upgrade every hourly pass, wrote a backup of unchanged data, which pushed older good ones out of their quota.

**Decision.** A backup dated later than now is never taken for the latest one. Whatever asks for the newest backup asks among those dated by now:

- the 24-hour window and the change check;
- the check that a backup in this build's format exists;
- the reuse of an equal `pre_restore` backup;
- the 7-day refresh, the off-site status and backups by mail;
- what is shown as the latest, on the screen and in the health endpoint.

It is otherwise a backup like any other: listed, restorable, uploaded, and counted in its quota.

**Rejected.** *Delete or rename such a backup.* It may hold the only copy of something, and its content is as good as any other's.

**Accepted cost.** While future-dated backups fill a quota, that kind keeps fewer present ones until the clock catches up. The one just written is never removed.

**Each app's part.**
- **Uruni:** as above.
- **Afloat:** does this for the 24-hour window (kerti/afloat#396); it checks its other uses.
- **Balances:** follows this when it adopts the shared design.
