# ADR-066 - A wrong current password costs a wait, never a lockout

**Status:** Accepted · implemented at M14 ([#1068](https://github.com/kerti/uruni/issues/1068)) · change only by adding a superseding ADR · decided with the maintainer 2026-12-28, from the backup parity check between Uruni and Afloat · replaces the limits [ADR-007](./007-auth-local-email-password.md)'s 2026-10-14 amendment (#386) records for the current password; the login's own limits stay · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is · [ADR index](./README.md)

**Context.** Sensitive actions ask a signed-in person for the current password again: a backup download, a restore, an undo, off-site and passphrase changes, backups by mail, and a new email or password. Wrong tries were counted per network (10 in 5 minutes, then locked for 5 minutes, 15 minutes, 1 hour) and per user (50 an hour). Whoever guesses here already holds a session, so the network says nothing about them. A copied session could guess from many networks, about 1,200 times a day. A guesser on the treasurer's own network could lock her out for an hour.

**Decision.**

1. Wrong tries are counted per user only, from any network or device.
2. Each wrong try starts a wait: 1 second, then double each time, at most 5 minutes. A try during the wait is refused without checking the password, and does not lengthen the wait.
3. There is no lockout. After the wait, the next try is always checked.
4. The right password clears the count. So does a day without a wrong try.
5. All these actions share one count.
6. Tries are checked one at a time per user, so sending many at once gains nothing.
7. The refusal says how long to wait.

**Why.** At the longest wait a guesser gets about 12 tries an hour, from any number of networks. The count has to outlast a pause: if 10 quiet minutes cleared it, a guesser who stops in time would get about 800 tries a day instead of about 290. A person who mistypes twice waits 3 seconds in all.

**What this does not change.** The login's limits (ADR-007). So whoever holds a copied session can read the email in the app and guess at the login instead, where one email gets at most 50 tries an hour from all networks together, about 1,200 a day. That limit stays as it is: a stricter one per email would let anyone who knows the address lock the treasurer out.

A request that fails for another reason than a wrong password is not counted.

**Accepted cost.** Someone with a copied session can still make the treasurer wait, up to 5 minutes at a time. The count is kept in memory, so a restart clears it; a guesser cannot cause a restart.

**Each app's part.**
- **Uruni:** as above.
- **Afloat:** already waits per user, with the count in its database. Two things differ, and kerti/afloat#448 changes both: it forgets after 10 quiet minutes, and it can check a few tries sent at the same moment before the first failure is recorded.
- **Balances:** follows this when it adopts the shared design.

## Amendments

**2026-12-30** - two corrections of fact, approved by the maintainer; the decision is unchanged. *Each app's part* said that Afloat "already works this way" except for the 10 quiet minutes, which was not true of point 6: a review of kerti/afloat#448 found that up to four tries sent at once were checked before the first failure was recorded. *What this does not change* named the login's limits without saying what they leave open; it now does.
