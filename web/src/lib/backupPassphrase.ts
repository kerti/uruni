import { UPLOAD_TIMEOUT_MS, apiFetch } from '@/lib/api'

/** GET /api/backups/passphrase (ADR-058, #1011): whether a backup passphrase is set. The
 * passphrase itself never comes back. `key_generation` is the N in a locked backup's name
 * and is not shown to the treasurer. */
export interface BackupPassphrase {
  set: boolean
  key_generation: number
}

const json = { 'Content-Type': 'application/json' }

export function getBackupPassphrase(): Promise<BackupPassphrase> {
  return apiFetch<BackupPassphrase>('/api/backups/passphrase')
}

/** Sets the passphrase or changes it. The same value again is a no-op on the server. */
export function saveBackupPassphrase(passphrase: string, currentPassword: string): Promise<BackupPassphrase> {
  return apiFetch<BackupPassphrase>('/api/backups/passphrase', {
    method: 'PUT',
    headers: json,
    body: JSON.stringify({ passphrase, current_password: currentPassword }),
    timeoutMs: UPLOAD_TIMEOUT_MS, // it may list a slow bucket first, or wait behind a save that does
  })
}

/** Clears it: 204, and 204 again when none is set. Refused with a 409 while off-site storage
 * or backups by mail still use it. */
export async function clearBackupPassphrase(currentPassword: string): Promise<void> {
  await apiFetch<void>('/api/backups/passphrase/clear', {
    method: 'POST',
    headers: json,
    body: JSON.stringify({ current_password: currentPassword }),
  })
}
