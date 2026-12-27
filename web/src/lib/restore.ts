// Typed calls over apiFetch for restoring from a backup (ADR-012):
// POST /api/restore/inspect (multipart; answers with a preview and a
// short-lived token) and POST /api/restore/confirm (the token plus the
// treasurer's current password - the only call that changes anything).
// inspectStoredRestore is the same first step for one of the server's stored
// dumps and answers with the identical RestoreInspectResult, so confirmRestore
// never needs to know which inspect call staged what it confirms.

import { UPLOAD_TIMEOUT_MS, apiFetch, plainConnectionError } from '@/lib/api'

/** A file fund's place in the restore preview - kept (present on both sides),
 * removed (live only) or added (file only). Mirrors internal/backup's
 * FundStatus. */
export type FundRestoreStatus = 'kept' | 'removed' | 'added'

/** One line of the confirm step's per-fund list (internal/backup's
 * FundPreview). transactions_lost and cutoff_date only mean something when
 * status is "kept". */
export interface FundRestorePreview {
  fund_id: number
  name: string
  status: FundRestoreStatus
  transactions_lost: number
  cutoff_date?: string
}

/** POST /api/restore/inspect's preview block (internal/backup's Preview). */
export interface RestorePreview {
  /** When the backup was taken; absent for an uploaded file, which does not record it. */
  taken_at?: string
  date: string
  total: number
  funds: FundRestorePreview[]
}

/** POST /api/restore/inspect's whole body. */
export interface RestoreInspectResult {
  token: string
  preview: RestorePreview
}

/**
 * POST /api/restore/inspect - multipart, one "file" field. Decodes and
 * validates the upload server-side but changes nothing; the token it returns
 * is what confirmRestore sends back, so the (possibly large) file is never
 * uploaded twice.
 */
export function inspectRestoreUpload(file: File, passphrase?: string): Promise<RestoreInspectResult> {
  const form = new FormData()
  // The server reads a multipart body in order and must meet the passphrase
  // before the (possibly large) file, so it goes first (ADR-053).
  if (passphrase !== undefined) form.append('passphrase', passphrase)
  form.append('file', file)
  return apiFetch<RestoreInspectResult>('/api/restore/inspect', {
    method: 'POST',
    body: form,
  }).catch(plainConnectionError)
}

/**
 * POST /api/restore/inspect-stored/{name} - the stored-backup twin of
 * inspectRestoreUpload: name is a StoredBackup's `name` (lib/backup.ts), the
 * server-side identifier GET /api/backups handed the client, never a path.
 * Changes nothing either - an older-format dump is refused here as an
 * older-format upload would be (internal/backup's ParseUpload, the one place
 * that check lives).
 */
export function inspectStoredRestore(name: string): Promise<RestoreInspectResult> {
  return apiFetch<RestoreInspectResult>(`/api/restore/inspect-stored/${encodeURIComponent(name)}`, {
    method: 'POST',
    // The server reads the whole backup and every photo in it before it answers.
    timeoutMs: UPLOAD_TIMEOUT_MS,
  }).catch(plainConnectionError)
}

/**
 * POST /api/restore/inspect-offsite/{name} - the bucket twin: name is an
 * OffsiteBackup's `name`. The server tries the stored passphrase first; a
 * passphrase typed in the dialog is used for this one call only. Fetching and
 * decrypting take real time, so the wait is the upload one.
 */
export function inspectOffsiteRestore(name: string, passphrase?: string): Promise<RestoreInspectResult> {
  return apiFetch<RestoreInspectResult>(`/api/restore/inspect-offsite/${encodeURIComponent(name)}`, {
    method: 'POST',
    ...(passphrase !== undefined && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ passphrase }) }),
    timeoutMs: UPLOAD_TIMEOUT_MS,
  }).catch(plainConnectionError)
}

/**
 * POST /api/restore/confirm - the one call that restores anything. A success
 * means the data was replaced and every other session ended; this one goes on
 * (ADR-059), so the caller reloads the whole app. Giving up on it does not stop the
 * restore (ADR-061), so its outcome is then unknown; the wait is longer than the
 * server's own 60-second limit (#1030).
 */
export function confirmRestore(token: string, password: string): Promise<void> {
  return apiFetch<void>('/api/restore/confirm', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token, current_password: password }),
    timeoutMs: UPLOAD_TIMEOUT_MS,
  })
}
