// The Cadangan card's calls (ADR-012/013): GET /api/backup (an on-demand zip,
// built fresh every call), GET /api/backups (the server-side dumps ADR-013's
// scheduler wrote) and GET /api/backups/{name} (downloading one). The two zip
// downloads answer with a zip, not JSON, so they go through fetchBlob
// (lib/api.ts), which throws the same ApiError apiFetch does. The list call
// is plain JSON, so a plain apiFetch.

import { UPLOAD_TIMEOUT_MS, apiFetch, apiFetchWithStatus, fetchBlob, plainConnectionError, saveBlob } from '@/lib/api'
import { todayISODate } from '@/lib/dates'
import type { OffsiteBackup } from '@/lib/offsite'

/** A dump's kind on the wire (ADR-057 section 2). */
export type BackupKind = 'scheduled' | 'manual' | 'pre_restore'

/** One dump GET /api/backups lists (backupListItem) - taken_at and format_version
 * are the server's read of the dump's filename (ADR-057); the card never parses a name itself. */
export interface StoredBackup {
  name: string
  /** The name's instant, UTC, whole seconds, `2026-12-24T01:23:45Z`: the card formats it in the fund's zone. */
  taken_at: string
  kind: BackupKind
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

/** GET /api/backups (ADR-057 section 6): the rows, the one word about the off-site destination,
 * and when the newest scheduled or manual dump was taken (absent when there is none). */
export interface StoredBackupList {
  items: StoredBackup[]
  offsite_state: 'not_set' | 'set' | 'failing' | 'needs_attention'
  last_backup_at?: string
}

/** One row of Cadangan's merged list: a dump on this server, or one only the bucket holds. */
export interface BackupRow {
  /** The name the restore and, for a server row, the download route is asked for: the dump's
   * plain file name, the same for a bucket-only row (the server finds the object). */
  name: string
  taken_at: string
  kind: BackupKind
  is_current_format: boolean
  can_restore: boolean
  size_bytes: number
  location: 'server' | 'server_and_offsite' | 'offsite'
}

/**
 * The one list: every server dump, plus each bucket dump whose plain name matches none of them,
 * newest first. The server sends a bucket dump once, at its highest key generation, under its plain
 * name (ADR-057), so a name appears once. Equal instants go by the dump's name, descending. A
 * `taken_at` is one fixed UTC form, so plain string comparison orders it.
 */
export function mergeBackups(local: StoredBackup[], bucket: OffsiteBackup[]): BackupRow[] {
  const have = new Set(local.map((item) => item.name))
  const rows: BackupRow[] = local.map((item) => ({ ...item }))
  for (const item of bucket) {
    if (have.has(item.name)) continue
    have.add(item.name)
    rows.push({ ...item, location: 'offsite' })
  }
  return rows.sort((a, b) => {
    if (a.taken_at !== b.taken_at) return a.taken_at < b.taken_at ? 1 : -1
    return a.name < b.name ? 1 : a.name > b.name ? -1 : 0
  })
}

/** GET /api/backups - every server-side dump, newest first, with the off-site state. */
export function listStoredBackups(): Promise<StoredBackupList> {
  return apiFetch<StoredBackupList>('/api/backups')
}

/**
 * POST /api/backups, "Cadangkan sekarang" (ADR-056): the server's scheduler writes a
 * manual dump when the fund changed since the newest scheduled or manual one. `created` is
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
