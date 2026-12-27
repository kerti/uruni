# ADR-059 - Who stays signed in after a restore

**Status:** Accepted · implemented at M14 ([#1038](https://github.com/kerti/uruni/issues/1038)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-27, from the backup parity check between Uruni and Afloat · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is; each app adopts it in an ADR of its own · supersedes in part ADR-057 (section 7, where it takes the sign-out a restore causes as given) · superseded in part by [ADR-061](./061-a-confirmed-restore-runs-to-its-end.md) (point 1, when the client has left) · [ADR index](./README.md)

**Context.** ADR-057 has no rule on sessions after a restore, and the three apps do three things. Uruni signed everyone out, the restorer included ([ADR-012](./012-backup-and-export.md)). Afloat signs no one out. Balances gives the restorer a new session and ends the rest of the household's.

**Decision.** After a restore made in the app:

1. **The restorer stays signed in, on a new session.** The old token stops working.
2. **Every other session of the tenant ends:** the other members' and the restorer's own on other devices. They end in the restore's own transaction, so a restore that fails signs no one out.
3. **Undo last restore follows the same rule.** It is a restore.
4. **Bookkeeping never fails the restore.** If the new session cannot be made after the commit, the restore stands and is reported as done; the restorer may have to sign in again.
5. **The restorer's app reloads everything**, so nothing from before the restore stays on screen.

A restore from the server's command line has no restorer's session to keep, so it leaves no session of the tenant valid (Uruni's `rebuild`, Afloat's `restore <file>`).

**Why.**
- The restorer has just proved who they are: ADR-057 section 7 asks for the current password, or a fresh sign-in for a user without one, to confirm a restore. Asking again proves nothing new, and it hides *Undo last restore* behind a login screen just when a mistake is noticed. (Balances confirms with a tick box or a typed word until it adopts that section. The other two reasons hold for it today.)
- A screen open on another device still shows the replaced data. Where record ids can be used again after a restore, as in Uruni, it could save against the wrong record. Ending its session makes it start afresh.
- It is what a password change already does in Uruni: this device stays, the others stop.

**Rejected.**
- *Sign everyone out* (Uruni until now). It protects nothing the confirm of ADR-057 section 7 has not just protected.
- *Sign no one out* (Afloat until now). Logins are untouched, so the sessions are honest, but the old screens stay open over replaced data.

**Accepted cost.** A member who did nothing is signed out. Where mail is set up, the restore alert (ADR-058 section 3) tells them why.

**Each app's part.**
- **Uruni:** the restore's transaction ends every session but the restorer's, whose token is renewed after the commit. The restore dialog's warning says that other devices are signed out. ADR-012 is edited to match.
- **Afloat:** end the household's other sessions and give the restorer a new one. This replaces its ruling D3.
- **Balances:** already does this (confirmed by its session, 2026-12-27, from reading its code). It has no *Undo last restore* and no command-line restore yet; both follow this rule when built. It states the rule when it adopts the shared design.
