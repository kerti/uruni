# ADR-064 - Future-dated backups have a quota of their own

**Status:** Accepted · implemented at M14 ([#1060](https://github.com/kerti/uruni/issues/1060)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is · supersedes in part [ADR-062](./062-a-backup-dated-in-the-future-is-never-the-latest.md) (that a future-dated backup counts in its kind's quota, and the accepted cost) and ADR-057 (section 2, the quotas) · [ADR index](./README.md)

**Context.** ADR-062 let a backup dated later than now count in its kind's quota, and accepted that the kind then keeps fewer present ones. It is worse than that. Such backups sort as the newest, so once they fill a quota only the backup just written survives beside them, and the next write deletes it. In a test, a restore's safety backup deleted the manual backup made just before it. Of the 11 files left, 1 was dated by now.

**Decision.** Each kind keeps its quota of backups dated by now and, counted separately, its quota of those dated later. Neither pushes the other out.

- When the clock catches up with a future-dated backup, it counts as an ordinary one from then on.
- The pre-upgrade database copies follow the same rule with their own quota.
- What a prune never deletes stays as it was: the file just written, and the backup an undo offer names.

**Rejected.**
- *Always spare the newest real backup of each kind.* It keeps one version where the quota promises seven or three.
- *Do not count future-dated backups at all.* Nothing would then limit them while the clock is still ahead of them.
- *Delete them.* They may hold the only copy of something (ADR-062).

**Accepted cost.** Up to twice the files of a kind until the clock catches up.

**Each app's part.**
- **Uruni:** as above.
- **Afloat:** follows this (kerti/afloat#411; its session found the case).
- **Balances:** follows this when it adopts the shared design.
