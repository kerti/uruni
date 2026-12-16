import { copy } from '@/copy/id'
import { apiFetch, plainConnectionError } from '@/lib/api'
import { formatUnixSecondsWithTime } from '@/lib/dates'

/** The off-site backup settings as GET /api/offsite answers them (ADR-053).
 * The API never returns a secret: only whether each is set. */
export interface OffsiteSettings {
  status: 'off' | 'ready' | 'needs_attention'
  endpoint: string
  bucket: string
  region: string
  path_style: boolean
  access_key_set: boolean
  secret_key_set: boolean
  passphrase_set: boolean
}

/** PUT /api/offsite's body. A blank access key, secret key or passphrase keeps
 * the stored one; the current password is sent only when the change needs it. */
export interface OffsiteInput {
  endpoint: string
  bucket: string
  region: string
  path_style: boolean
  access_key: string
  secret_key: string
  passphrase: string
  current_password?: string
}

export type OffsiteTestResult = { ok: true } | { ok: false; category: string }

/** How POST /api/offsite/backup-now answered (200 in every case): the run was asked
 * for, an earlier press is still going, or there is nothing set up to send to. */
export type BackupNowState = 'requested' | 'already_pending' | 'not_set_up'

/** How a "Cadangkan sekarang" run ended. `category` comes only with `failed`. */
export interface OffsiteButtonResult {
  result: 'nothing_new' | 'uploaded_existing' | 'uploaded_fresh' | 'failed'
  category?: string
  at: string
}

/** GET /api/offsite/status. With nothing set up it is the blank state (all false
 * and null), which a set-up fund that has sent nothing yet also is: the caller
 * knows which one it is from GET /api/offsite. */
export interface OffsiteStatus {
  running: boolean
  pending: boolean
  button: OffsiteButtonResult | null
  last_offsite_at: string | null
  failure: { category: string; since: string; at: string } | null
}

/** How often the status is read while a run is pending or running. */
export const OFFSITE_POLL_MS = 1000

const json = { 'Content-Type': 'application/json' }

export function getOffsite(): Promise<OffsiteSettings> {
  return apiFetch<OffsiteSettings>('/api/offsite')
}

export function saveOffsite(input: OffsiteInput): Promise<OffsiteSettings> {
  return apiFetch<OffsiteSettings>('/api/offsite', { method: 'PUT', headers: json, body: JSON.stringify(input) })
}

/** Tests the SAVED settings; a failed test is a successful answer with a category. */
export function testOffsite(): Promise<OffsiteTestResult> {
  return apiFetch<OffsiteTestResult>('/api/offsite/test', { method: 'POST' }).catch(plainConnectionError)
}

export function getOffsiteStatus(): Promise<OffsiteStatus> {
  return apiFetch<OffsiteStatus>('/api/offsite/status')
}

/** Asks for a run and returns at once; the outcome is read from the status. */
export function backupNowOffsite(): Promise<{ state: BackupNowState }> {
  return apiFetch<{ state: BackupNowState }>('/api/offsite/backup-now', { method: 'POST' }).catch(plainConnectionError)
}

/** An RFC 3339 instant as the fund's day and time of day ("1 Oktober 2026 pukul 13.42 WIB"). */
export function formatOffsiteTime(iso: string): string {
  return formatUnixSecondsWithTime(Date.parse(iso) / 1000)
}

export function removeOffsite(currentPassword: string): Promise<OffsiteSettings> {
  return apiFetch<OffsiteSettings>('/api/offsite/remove', {
    method: 'POST',
    headers: json,
    body: JSON.stringify({ current_password: currentPassword }),
  })
}

/** The sentence for a failure category; one the app does not know reads as `other`. */
export function categoryText(category: string | undefined): string {
  return (category !== undefined ? copy.settings.offsite.categories[category] : undefined) ?? copy.settings.offsite.categories.other
}

/** The sentence for why a backup run failed: the run's own wording where a test's
 * would mislead ("Berkas uji..."), the test's otherwise; unknown reads as `other`. */
export function runCategoryText(category: string | undefined): string {
  const { categories, runCategories } = copy.settings.offsite
  const known = category !== undefined && category in categories
  return (known ? (runCategories[category] ?? categories[category]) : undefined) ?? runCategories.other
}

/** One dump in the bucket, as GET /api/offsite/backups lists it (ADR-053). Same shape as a
 * stored one, plus the key generation it is locked under. */
export interface OffsiteBackup {
  name: string
  date: string
  kind: 'daily' | 'pre-restore'
  format_version: number
  is_current_format: boolean
  can_restore: boolean
  size_bytes: number
  key_generation: number
}

/** GET /api/offsite/backups: newest first, and empty unless the status is `ready`. A bucket that
 * cannot be reached is a 502 `offsite_bucket_unreachable` with a `category`. */
export function listOffsiteBackups(): Promise<{ status: OffsiteSettings['status']; items: OffsiteBackup[] }> {
  return apiFetch('/api/offsite/backups')
}

/** The sentence a category adds to a failed list; `other` and anything unknown add none. */
export function listCategoryText(category: string | undefined): string {
  const { categories } = copy.settings.offsite
  return category !== undefined && category !== 'other' && category in categories ? categories[category] : ''
}
