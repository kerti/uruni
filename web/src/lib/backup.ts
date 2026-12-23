// The Cadangan card's calls (ADR-012/013): GET /api/backup (an on-demand zip,
// built fresh every call), GET /api/backups (the server-side dumps ADR-013's
// scheduler wrote) and GET /api/backups/{name} (downloading one). The two zip
// downloads answer with a zip, not JSON, so they go through fetchBlob
// (lib/api.ts), which throws the same ApiError apiFetch does. The list call
// is plain JSON, so a plain apiFetch.

import { UPLOAD_TIMEOUT_MS, apiFetch, apiFetchWithStatus, fetchBlob, plainConnectionError, saveBlob } from '@/lib/api'
import { todayISODate } from '@/lib/dates'
import { plainDumpName } from '@/lib/offsite'
import type { OffsiteBackup } from '@/lib/offsite'

/** One dump GET /api/backups lists (backupListItem) - date and format_version
 * are the server's read of the dump's filename, stamped in the fund's zone (ADR-041); the card
 * never parses a name itself. */
export interface StoredBackup {
  name: string
  date: string // YYYY-MM-DD, in the zone the dump's name is stamped in
  /** The name's instant, RFC 3339 (#995): the row and its detail show the time too. */
  at: string
  kind: 'daily' | 'manual' | 'pre-restore'
  format_version: number
  /** Written in the format this build writes. An older one is labelled. */
  is_current_format: boolean
  /** The importer can read it - the current format, or an older one it upgrades
   * (ADR-040) - so the restore control follows this, not is_current_format. */
  can_restore: boolean
  size_bytes: number
  /** Where else it lives: "server_and_offsite" when the uploader knows the bucket holds it under
   * the current key generation, else "server" (#995). */
  location: 'server' | 'server_and_offsite'
}

/** One row of Cadangan's merged list: a dump on this server, or one only the bucket holds. */
export interface BackupRow {
  /** The name the restore, and for a server row the download, route is asked for: the dump's
   * file name, or for a bucket-only row the object's key. */
  name: string
  date: string
  at: string
  kind: StoredBackup['kind']
  is_current_format: boolean
  can_restore: boolean
  size_bytes: number
  location: 'server' | 'server_and_offsite' | 'offsite'
}

/**
 * The one list: every server dump, plus each bucket object whose plain dump name (the key without
 * its `.k<N>.zip.age`) matches none of them, newest first. A dump held under two key generations
 * is one object name in the bucket's own list already (the server keeps the latest), so a name
 * appears once. Ties on the day go by the dump's name, which carries the time.
 */
export function mergeBackups(local: StoredBackup[], bucket: OffsiteBackup[]): BackupRow[] {
  const have = new Set(local.map((item) => item.name))
  const rows: { row: BackupRow; plain: string }[] = local.map((item) => ({
    row: { ...item, location: item.location },
    plain: item.name,
  }))
  for (const item of bucket) {
    const plain = plainDumpName(item.name)
    if (have.has(plain)) continue
    have.add(plain)
    rows.push({ row: { ...item, location: 'offsite' }, plain })
  }
  rows.sort((a, b) => {
    const byTime = Date.parse(b.row.at) - Date.parse(a.row.at)
    return byTime !== 0 ? byTime : b.plain.localeCompare(a.plain)
  })
  return rows.map((entry) => entry.row)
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
