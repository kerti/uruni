-- A user's mail settings and marks (ADR-058, #1012). The table is the user's own,
-- in no backup and under no hash, and none of these statements touches "user": a
-- write there would be a write to a table the backup holds. A user with no row has
-- the defaults, so the first read of a fresh user finds nothing (sql.ErrNoRows)
-- and the caller reads that as alerts on, backups by mail off, no marks.

-- name: GetUserMailSettings :one
SELECT user_id, backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at
FROM user_mail_settings
WHERE user_id = ?;

-- The one write of the two settings. It leaves the marks alone: a row made here has
-- none, and a row that exists keeps its own.
-- name: UpsertUserMailSettings :one
INSERT INTO user_mail_settings (user_id, backup_alerts, backups_by_mail)
VALUES (?, ?, ?)
ON CONFLICT (user_id) DO UPDATE SET
  backup_alerts   = excluded.backup_alerts,
  backups_by_mail = excluded.backups_by_mail
RETURNING user_id, backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at;

-- A change of the account email forgets what was mailed to the old address and how
-- a send to it failed (L5 on #1012): the new address gets the next due backup at
-- once. No row, nothing to clear. The settings themselves stay.
-- name: ClearUserMailMarks :exec
UPDATE user_mail_settings
SET last_mailed_hash12 = NULL,
    last_mailed_at     = NULL,
    last_failure_code  = NULL,
    last_failure_at    = NULL
WHERE user_id = ?;

-- A change of the backup passphrase clears the last-mailed mark (the hash and the
-- instant) of every user, so the next pass mails each the newest backup under the
-- new passphrase (ADR-058 M16). The failure stays: it says why the last send failed,
-- and a passphrase does not change that.
-- name: ClearAllMailedMarks :exec
UPDATE user_mail_settings
SET last_mailed_hash12 = NULL,
    last_mailed_at     = NULL;

-- Does any user have backups by mail on? Clearing the backup passphrase asks (M17).
-- name: CountUsersWithBackupsByMail :one
SELECT CAST(COUNT(*) AS INTEGER) AS user_count
FROM user_mail_settings
WHERE backups_by_mail <> 'off';

-- Who an alert goes to (ADR-058 section 3): every login with the address it signs
-- in with, and its alerts switch (a login with no row has the default, on). The
-- restore alerts ignore the switch; only the off-site-failing alert and its recovery
-- read it. The password hash is not selected: a mail never needs it.
-- name: ListAlertRecipients :many
SELECT u.id AS user_id, u.email, CAST(COALESCE(m.backup_alerts, 1) AS INTEGER) AS backup_alerts
FROM "user" u
LEFT JOIN user_mail_settings m ON m.user_id = u.id
ORDER BY u.id;

-- Who the send pass looks at: every user with backups by mail on.
-- name: ListBackupByMailUsers :many
SELECT user_id
FROM user_mail_settings
WHERE backups_by_mail <> 'off'
ORDER BY user_id;

-- A backup mail the relay accepted: both marks move and the last failure is
-- cleared. A user with no row gets one with the column defaults. The address the
-- mail went to is checked inside the statement, so an email change (which clears
-- the marks) cannot slip between a check and the write: no row is touched then.
-- name: RecordMailSent :execrows
INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at)
SELECT u.id, CAST(sqlc.arg(hash12) AS TEXT), CAST(sqlc.arg(mailed_at) AS INTEGER)
FROM "user" u
WHERE u.id = sqlc.arg(user_id) AND u.email = sqlc.arg(email)
ON CONFLICT (user_id) DO UPDATE SET
  last_mailed_hash12 = excluded.last_mailed_hash12,
  last_mailed_at     = excluded.last_mailed_at,
  last_failure_code  = NULL,
  last_failure_at    = NULL;

-- A backup mail that failed: the one failure mark, overwritten by each (M11),
-- with the same address check. The last-mailed marks stay.
-- name: RecordMailFailure :execrows
INSERT INTO user_mail_settings (user_id, last_failure_code, last_failure_at)
SELECT u.id, CAST(sqlc.arg(code) AS TEXT), CAST(sqlc.arg(failed_at) AS INTEGER)
FROM "user" u
WHERE u.id = sqlc.arg(user_id) AND u.email = sqlc.arg(email)
ON CONFLICT (user_id) DO UPDATE SET
  last_failure_code = excluded.last_failure_code,
  last_failure_at   = excluded.last_failure_at;
