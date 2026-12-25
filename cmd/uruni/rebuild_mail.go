package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// oldMailSettings is the one login's row of user_mail_settings (ADR-058 section
// 2), read from the database a rebuild replaces. The table is in no backup on
// purpose, so without this a schema upgrade would quietly put the treasurer
// back on the defaults (alerts on, backups by mail off): rebuild carries the
// row over instead, as an in-app restore keeps it.
type oldMailSettings struct {
	backupAlerts    int64
	backupsByMail   string
	lastMailedHash  sql.NullString
	lastMailedAt    sql.NullInt64
	lastFailureCode sql.NullString
	lastFailureAt   sql.NullInt64
}

// readOldMailSettings reads the mail row of the login whose email the backup
// carries, from the old database's read-only handle. No table (a database from
// before #1012) and no row both mean "nothing to carry": the new database then
// starts at the defaults, as a fresh login does. The query is hand-written, not
// sqlc's, because the old file's schema is by definition not this binary's.
func readOldMailSettings(ctx context.Context, sqlDB *sql.DB, email string) (*oldMailSettings, error) {
	tables, err := tableNames(ctx, sqlDB)
	if err != nil {
		return nil, err
	}
	if !tables["user_mail_settings"] {
		return nil, nil
	}
	var m oldMailSettings
	err = sqlDB.QueryRowContext(ctx,
		`SELECT m.backup_alerts, m.backups_by_mail, m.last_mailed_hash12, m.last_mailed_at, m.last_failure_code, m.last_failure_at
		 FROM user_mail_settings m JOIN "user" u ON u.id = m.user_id
		 WHERE u.email = ?`, email).
		Scan(&m.backupAlerts, &m.backupsByMail, &m.lastMailedHash, &m.lastMailedAt, &m.lastFailureCode, &m.lastFailureAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// writeMailSettings puts the carried row into the rebuilt database for the
// login RestoreForRebuild created. The table's CHECKs judge the values, so a
// row the new schema would refuse fails the rebuild before anything is swapped.
func writeMailSettings(ctx context.Context, sqlDB *sql.DB, userID int64, m *oldMailSettings) error {
	if m == nil {
		return nil
	}
	_, err := sqlDB.ExecContext(ctx,
		`INSERT INTO user_mail_settings (user_id, backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, m.backupAlerts, m.backupsByMail, m.lastMailedHash, m.lastMailedAt, m.lastFailureCode, m.lastFailureAt)
	if err != nil {
		return fmt.Errorf("carrying the mail settings over: %w", err)
	}
	return nil
}
