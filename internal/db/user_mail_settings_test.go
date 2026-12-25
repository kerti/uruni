package db

import "testing"

// user_mail_settings (ADR-058, #1012): the defaults of a row made by the first write,
// the CHECKs that stand behind the handler's validation, and the cascade from the
// login it belongs to.

func TestUserMailSettingsChecks(t *testing.T) {
	t.Parallel()
	hash := "0123456789ab"
	tests := []struct {
		name    string
		stmt    string
		args    []any
		wantErr bool
	}{
		{"a row of only the user has the defaults", `INSERT INTO user_mail_settings (user_id) VALUES (1)`, nil, false},
		{"a mode of daily", `INSERT INTO user_mail_settings (user_id, backups_by_mail) VALUES (1, 'daily')`, nil, false},
		{"a mode of weekly", `INSERT INTO user_mail_settings (user_id, backups_by_mail) VALUES (1, 'weekly')`, nil, false},
		{"a mode that is no mode", `INSERT INTO user_mail_settings (user_id, backups_by_mail) VALUES (1, 'hourly')`, nil, true},
		{"alerts must be 0 or 1", `INSERT INTO user_mail_settings (user_id, backup_alerts) VALUES (1, 2)`, nil, true},
		{"a user that does not exist", `INSERT INTO user_mail_settings (user_id) VALUES (99)`, nil, true},
		{"both marks", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at) VALUES (1, ?, 5)`, []any{hash}, false},
		{"a hash with no instant", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12) VALUES (1, ?)`, []any{hash}, true},
		{"an instant with no hash", `INSERT INTO user_mail_settings (user_id, last_mailed_at) VALUES (1, 5)`, nil, true},
		{"a hash one short", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at) VALUES (1, ?, 5)`, []any{hash[:11]}, true},
		{"a hash one long", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at) VALUES (1, ?, 5)`, []any{hash + "0"}, true},
		{"a hash that is not hex", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at) VALUES (1, ?, 5)`, []any{"0123456789xz"}, true},
		{"an upper-case hash", `INSERT INTO user_mail_settings (user_id, last_mailed_hash12, last_mailed_at) VALUES (1, ?, 5)`, []any{"0123456789AB"}, true},
		{"a failure, both parts", `INSERT INTO user_mail_settings (user_id, last_failure_code, last_failure_at) VALUES (1, 'dial', 5)`, nil, false},
		{"a failure code with no instant", `INSERT INTO user_mail_settings (user_id, last_failure_code) VALUES (1, 'dial')`, nil, true},
		{"a failure instant with no code", `INSERT INTO user_mail_settings (user_id, last_failure_at) VALUES (1, 5)`, nil, true},
		{"a blank failure code", `INSERT INTO user_mail_settings (user_id, last_failure_code, last_failure_at) VALUES (1, '  ', 5)`, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := migratedDB(t)
			mustExec(t, sqlDB, `INSERT INTO "user" (id, email, password_hash, created_at) VALUES (1, 'a@example.org', 'h', 1)`)
			_, err := sqlDB.Exec(tt.stmt, tt.args...)
			if (err != nil) != tt.wantErr {
				t.Errorf("%s = %v, wantErr %v", tt.stmt, err, tt.wantErr)
			}
		})
	}
}

func TestUserMailSettingsDefaultValuesAndCascade(t *testing.T) {
	t.Parallel()
	sqlDB := migratedDB(t)
	mustExec(t, sqlDB, `INSERT INTO "user" (id, email, password_hash, created_at) VALUES (1, 'a@example.org', 'h', 1)`)
	mustExec(t, sqlDB, `INSERT INTO user_mail_settings (user_id) VALUES (1)`)

	var alerts, marks int
	var mode string
	if err := sqlDB.QueryRow(`SELECT backup_alerts, backups_by_mail, (last_mailed_hash12 IS NOT NULL) + (last_mailed_at IS NOT NULL) + (last_failure_code IS NOT NULL) + (last_failure_at IS NOT NULL) FROM user_mail_settings WHERE user_id = 1`).Scan(&alerts, &mode, &marks); err != nil {
		t.Fatal(err)
	}
	if alerts != 1 || mode != "off" || marks != 0 {
		t.Errorf("defaults = alerts %d, mode %q, marks %d; want 1, off, 0", alerts, mode, marks)
	}

	mustExec(t, sqlDB, `DELETE FROM "user" WHERE id = 1`)
	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM user_mail_settings`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("rows after the user was deleted = %d, want 0 (ON DELETE CASCADE)", n)
	}
}
