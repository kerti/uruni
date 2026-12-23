// The Cadangan card's calls (ADR-012/013): GET /api/backup (an on-demand zip,
// built fresh every call), GET /api/backups (the server-side dumps ADR-013's
// scheduler wrote) and GET /api/backups/{name} (downloading one). The two zip
// downloads answer with a zip, not JSON, so they go through fetchBlob
// (lib/api.ts), which throws the same ApiError apiFetch does. The list call
// is plain JSON, so a plain apiFetch.

import { UPLOAD_TIMEOUT_MS, apiFetch, apiFetchWithStatus, fetchBlob, plainConnectionError, saveBlob } from '@/lib/api'
import { todayISODate } from '@/lib/dates'

/** One dump GET /api/backups lists (backupListItem) - date and format_version
 * are the server's read of the dump's filename, stamped in the fund's zone (ADR-041); the card
 * never parses a name itself. */
export interface StoredBackup {
  name: string
  date: string // YYYY-MM-DD, in the zone the dump's name is stamped in
  kind: 'daily' | 'manual' | 'pre-restore'
  format_version: number
  /** Written in the format this build writes. An older one is labelled. */
  is_current_format: boolean
  /** The importer can read it - the current format, or an older one it upgrades
   * (ADR-040) - so the restore control follows this, not is_current_format. */
  can_restore: boolean
  size_bytes: number
}

/** GET /api/backups - every server-side dump, newest first. */
export function listStoredBackups(): Promise<StoredBackup[]> {
  return apiFetch<StoredBackup[]>('/api/backups')
}

/**
 * POST /api/backups, "Cadangkan sekarang" (ADR-056): the server's scheduler writes a
 * manual dump when the fund changed since the newest daily or manual one. `created` is
 * true for the 201 (a dump was written) and false for the 200 (nothing had changed, so
 * `backup` is the newest dump). The same with or without off-site storage. It waits
 * while a zip is written, so it gets the long write timeout a file upload does.
 */
export async function createBackup(): Promise<{ created: boolean; backup: StoredBackup }> {
  // A press that loses its answer is a connection error, not an uncertain save: the next
  // press asks the scheduler again and the change check decides whether anything is written.
  const { status, body } = await apiFetchWithStatus<StoredBackup>('/api/backups', { method: 'POST', timeoutMs: UPLOAD_TIMEOUT_MS }).catch(
    plainConnectionError,
  )
  return { created: status === 201, backup: body }
}

/**
 * Downloads the backup zip and hands it to the browser to save as
 * `uruni-{today}.zip`, dated with the fund's day (ADR-041) so a second download
 * never lands as "uruni(1).zip". Named here, not from Content-Disposition: the
 * server's clock may run in UTC, a day
 * behind WIB before 07:00.
 */
export async function downloadBackup(): Promise<void> {
  const { blob } = await fetchBlob('/api/backup')
  saveBlob(blob, `uruni-${todayISODate()}.zip`)
}

/**
 * Downloads one already-written server-side dump (a StoredBackup's `name`)
 * and saves it under that exact name: it already carries the fund's date (and a zone
 * token outside WIB, internal/backup/dumps.go), and a different name than
 * the card shows would confuse.
 */
export async function downloadStoredBackup(name: string): Promise<void> {
  const { blob } = await fetchBlob(`/api/backups/${encodeURIComponent(name)}`)
  saveBlob(blob, name)
}
