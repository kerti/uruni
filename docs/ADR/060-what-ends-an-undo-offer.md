# ADR-060 - What ends an undo offer

**Status:** Accepted · implemented at M14 ([#1040](https://github.com/kerti/uruni/issues/1040)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is · supersedes in part ADR-057 (section 7, *Undo last restore*: the offer holds while the tenant still equals what the restore loaded) · [ADR index](./README.md)

**Context.** ADR-057 ends the undo offer as soon as the tenant's hash changes. In Uruni that hash covers the login, because a backup holds it. So a password change after a restore removed the undo button. The restore alert ([ADR-058](./058-backup-alerts-and-backups-by-mail.md) section 3) tells the treasurer to change the password first, and then says the data can still be put back while it has not changed. Following the first half broke the second.

**Decision.** An undo offer ends when something changes that a restore writes, and by nothing else in the data.

- A login is not such a thing. Changing a password or an email address does not end the offer.
- The undo leaves the login as it is now, as every in-app restore does.
- The change check for backups keeps its own hash. In Uruni a login change still leads to a new backup, since a backup holds the login.

The other ways an offer ends stand as ADR-057 has them: its backup is gone, or its record cannot be used.

**Why.** An undo never touches the login, so a login change cannot conflict with it. The offer matters most when someone else restored the data, which is exactly when the password is changed.

**Rejected.** *Change the alert's advice instead* (undo first, then the password). Whoever restored the data may still be signed in, so the password has to come first.

**Each app's part.**
- **Uruni:** the offer compares the records without the login.
- **Afloat:** already does this: its hash holds no Users (confirmed by its session, 2026-12-27, from reading its code).
- **Balances:** has no undo yet; it follows this when it builds one.
