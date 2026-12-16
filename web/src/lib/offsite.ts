import { copy } from '@/copy/id'
import { apiFetch, plainConnectionError } from '@/lib/api'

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
