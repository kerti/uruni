import { copy } from '@/copy/id'
import { UPLOAD_TIMEOUT_MS, apiFetch, plainConnectionError } from '@/lib/api'
import { formatUnixSecondsWithTime } from '@/lib/dates'

/** The off-site backup settings as GET /api/offsite answers them (ADR-053).
 * The API never returns a secret: only whether each is set. The passphrase is not here:
 * it is a backup setting of its own (lib/backupPassphrase.ts, ADR-058). */
export interface OffsiteSettings {
  status: 'off' | 'ready' | 'needs_attention'
  endpoint: string
  bucket: string
  region: string
  path_style: boolean
  access_key_set: boolean
  secret_key_set: boolean
}

/** PUT /api/offsite's body. A blank access key or secret key keeps the stored one; the
 * current password goes with every change. The server answers 409
 * `backup_passphrase_not_set` while no passphrase is set. */
export interface OffsiteInput {
  endpoint: string
  bucket: string
  region: string
  path_style: boolean
  access_key: string
  secret_key: string
  current_password?: string
}

export type OffsiteTestResult = { ok: true } | OffsiteTestFailure

/** A failed test: how each step went, or, when it could not run at all, why (`category`). */
export type OffsiteTestFailure =
  { ok: false; category: string; steps?: undefined } | { ok: false; category?: undefined; steps: OffsiteTestSteps }

/** The three permissions the keys need, each tried on its own (ADR-057 section 5). */
export type OffsiteTestSteps = Record<'put' | 'list' | 'get', OffsiteTestStep>

export interface OffsiteTestStep {
  /** `not_tried` is only ever the get, after a put that failed. */
  status: 'ok' | 'failed' | 'not_tried'
  category?: string
}

/** How the upload run a "Cadangkan sekarang" press started ended (POST /api/backups, ADR-056).
 * `category` comes only with `failed`. */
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

/** How often the status is read while a press waits for its result, or a run is going. */
export const OFFSITE_POLL_MS = 1000

const json = { 'Content-Type': 'application/json' }

export function getOffsite(): Promise<OffsiteSettings> {
  return apiFetch<OffsiteSettings>('/api/offsite')
}

export function saveOffsite(input: OffsiteInput): Promise<OffsiteSettings> {
  return apiFetch<OffsiteSettings>('/api/offsite', {
    method: 'PUT',
    headers: json,
    body: JSON.stringify(input),
    timeoutMs: UPLOAD_TIMEOUT_MS, // it may list a slow bucket first, for up to 90 seconds
  })
}

/** Tests the SAVED settings; a failed test is a successful answer with a category. */
export function testOffsite(): Promise<OffsiteTestResult> {
  // Several calls to a bucket that may answer none of them: the server allows itself 90 seconds.
  return apiFetch<OffsiteTestResult>('/api/offsite/test', { method: 'POST', timeoutMs: UPLOAD_TIMEOUT_MS }).catch(plainConnectionError)
}

export function getOffsiteStatus(): Promise<OffsiteStatus> {
  return apiFetch<OffsiteStatus>('/api/offsite/status')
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

/** One dump in the bucket, as GET /api/offsite/backups lists it (ADR-057 section 6). `name` is the
 * dump's plain file name (the server strips the key generation and picks the highest), and
 * `current_passphrase` is true when the stored passphrase opens it. is_current_format and
 * can_restore are Uruni's own: a bucket-only row has no local file to read them from. */
export interface OffsiteBackup {
  name: string
  kind: 'scheduled' | 'manual' | 'pre_restore'
  taken_at: string
  size_bytes: number
  current_passphrase: boolean
  is_current_format: boolean
  can_restore: boolean
}

/** GET /api/offsite/backups: newest first, and empty unless the status is `ready`. A bucket that
 * cannot be reached is a 502 `offsite_bucket_unreachable` with a `category`. */
export function listOffsiteBackups(): Promise<{ items: OffsiteBackup[] }> {
  return apiFetch('/api/offsite/backups')
}

/** The sentence a category adds to a failed list; `other` and anything unknown add none. */
export function listCategoryText(category: string | undefined): string {
  const { categories } = copy.settings.offsite
  return category !== undefined && category !== 'other' && category in categories ? categories[category] : ''
}
