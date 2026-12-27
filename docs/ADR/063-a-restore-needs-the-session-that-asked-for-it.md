# ADR-063 - A restore needs the session that asked for it

**Status:** Accepted · implemented at M14 ([#1056](https://github.com/kerti/uruni/issues/1056)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is, on a point [ADR-059](./059-who-stays-signed-in-after-a-restore.md) leaves open · [ADR index](./README.md)

**Context.** The sign-in is checked when a request arrives. A restore can then wait: for another restore, or for the database. Meanwhile another device's restore or a password change can end its session. It still ran. Of two restores confirmed almost together, the second replaced the first one's result, signed the first device out, and left its own, already ended, device signed in.

**Decision.** A restore or an undo is refused, and changes nothing, when the session that asked for it no longer exists.

1. The restore's own transaction asks this, before it replaces anything. Nothing can end the session between that check and the commit.
2. The answer is the ordinary one for someone who is signed out.
3. A restore with no session behind it, from the server's command line, is not affected.

**Why.** Ending a session has to mean that it can do nothing more, and a restore is the largest thing it could do. Whoever changes the password because someone else is signed in must not be overtaken by that person's restore.

**What this does not change.** A client that has only lost its connection still has its session, so its restore runs to its end ([ADR-061](./061-a-confirmed-restore-runs-to-its-end.md)).

**Accepted cost.** Signing out while one's own restore is still waiting stops that restore.

**Each app's part.**
- **Uruni:** as above. It also asks before it writes the safety-net backup, so that a refused restore normally leaves none. If the session ends between the two checks, that backup stays.
- **Afloat:** follows this (its session found the case).
- **Balances:** follows this when it adopts the shared design.
