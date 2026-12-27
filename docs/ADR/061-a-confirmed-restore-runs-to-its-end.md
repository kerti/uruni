# ADR-061 - A confirmed restore runs to its end

**Status:** Accepted · implemented at M14 ([#1045](https://github.com/kerti/uruni/issues/1045)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is, on a point ADR-057 leaves open · supersedes in part [ADR-059](./059-who-stays-signed-in-after-a-restore.md) (point 1, when the client has left) · [ADR index](./README.md)

**Context.** A phone that locks or loses its signal drops its connection. In Uruni that cancelled a restore still running. Just after the commit it was worse: the restore stood, but no undo offer was written, so the way back was missing.

**Decision.** Once the password is accepted, a restore or an undo no longer depends on the client.

1. It ends in one of two ways: all of it is done, the undo offer included, or it failed and nothing changed.
2. The 60-second limit (ADR-057 section 7) and a server shutdown still stop it, with nothing changed.
3. If the client is already gone when the restore finishes, its session keeps its old token, so the person is still signed in when they come back. This is the one exception to [ADR-059](./059-who-stays-signed-in-after-a-restore.md)'s new session: a token nobody received helps no one. If only the answer is lost, they may have to sign in again.
4. An app that never got the answer says that the outcome is not known, and then loads the data afresh.

**Why.** The person asked for the restore and confirmed it, so what happens should not turn on the moment the signal dropped. *Cadangkan sekarang* already works this way.

**Rejected.** *Keep cancelling before the commit.* It leaves nothing half done either, but whether a restore happened then depends on timing the person cannot see.

**Accepted cost.** Closing the app does not stop a restore. It was never a cancel button, and undo is the way back.

**Each app's part.**
- **Uruni:** as above.
- **Afloat:** already writes the undo offer whatever the client does; it stops cancelling before the commit.
- **Balances:** follows this when it adopts the shared design.
