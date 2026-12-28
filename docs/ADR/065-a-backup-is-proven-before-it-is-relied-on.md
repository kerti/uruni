# ADR-065 - A backup is proven before it is relied on, and a broken settings file is kept

**Status:** Accepted · implemented at M14 ([#1063](https://github.com/kerti/uruni/issues/1063) sections 1 to 4, [#1066](https://github.com/kerti/uruni/issues/1066) section 5) · change only by adding a superseding ADR · decided with the maintainer 2026-12-28, from the backup parity check between Uruni and Afloat (points 1 and 5), the wording checked against Afloat's code · the **reference text** for Uruni, Afloat and Balances, as [ADR-057](./057-one-backup-design-across-sibling-projects.md) is · adds a condition to [ADR-057](./057-one-backup-design-across-sibling-projects.md) section 3: "nothing new", the scheduled window and the reuse of an equal `pre_restore` backup now also need the backup proven sound · [ADR index](./README.md)

## Context

A backup file was trusted by its name. The hash in the newest file's name decided "nothing new". An equal safety copy was reused by name alone. The raw bytes were uploaded, refreshed after 7 days and mailed without being opened. A damaged file could therefore stop fresh backups, stand as the safety net for a restore whose undo cannot work, and, on a refresh, replace the good copy in the bucket.

Separately, an off-site settings file that opens but cannot be used was replaced by the next save. That took the old passphrase with it, and the old passphrase is what opens the copies already in the bucket.

## Decision

1. **Proof.** To prove a backup, the app reads the whole file, so that every checksum its format carries is checked (each zip entry's in Uruni, the gzip stream's in Afloat). It recomputes the backup's hash from what it read and compares the result with the hash in the file's name. An app with several tenants also checks that the file belongs to the tenant its name carries. Anything else, including a file that cannot be read, means the backup is damaged.
2. **When.** A backup is proven every time the app relies on it:
   - as the reason to write nothing: the "nothing new" check of a scheduled pass or of a press of Take a Backup now, and the scheduled window;
   - as a reused safety copy before a restore or undo;
   - right before an upload, a refresh or a mail.
3. **Cost.** Each app remembers, for as long as it runs, which files it has proven sound, keyed by the file's path, size and modification time (not the time in its name), so a file replaced at the same path is proven again. The hourly "nothing new" check reads a file again only when that record does not match. Uploads, refreshes, mails and reused safety copies always read the file in full.
4. **Damaged.** A damaged backup is moved aside at once: renamed to `<name>.damaged`, readable by the owner only (0600), in the same folder, and logged as a warning. No longer named as a backup, it leaves the list, every retention count and every upload, refresh and mail, and stays out after a restart, so it never takes the slot of a sound backup. It is kept for the operator to look at or delete; the self-hosting guide says so. A fresh backup of the current data is written by the same run that found the damage: the scheduled pass, the press or the safety copy. When an upload, refresh or mail finds it, that send is skipped and the next scheduled pass writes the fresh one. In an app with several tenants, only that tenant's; the other tenants' passes go on unchanged.
5. **Settings file.**
   - An app whose settings file holds more than one tenant never replaces a broken file. It refuses the write, and the operator repairs the file.
   - An app with a single tenant may replace a broken file, but first moves the old one aside: one copy, readable by the owner only (0600), in the same folder. The move is logged and described in the self-hosting guide.
   - Uruni has a single tenant. Afloat and Balances have several.

## Consequences

- Uruni only (Afloat has no attachments): a rare race already exists: a receipt photo can be deleted between the hourly check and the copy into the backup. The backup is then missing a file its own hash expects, so the proof says damaged: it is moved aside and the same run writes a fresh one, as the next pass would have anyway.
- Damage that appears after a file was proven, with neither its size nor its time changing, is caught at the next upload, refresh, mail or reuse, not at the hourly check.
- `.damaged` files are never removed by the app. They come only from real damage, so they stay few; the operator removes them.
