import { describe, expect, it } from 'vitest'

import { mergeBackups } from '@/lib/backup'
import type { StoredBackup } from '@/lib/backup'
import type { OffsiteBackup } from '@/lib/offsite'

const stored = (name: string, taken_at: string, over: Partial<StoredBackup> = {}): StoredBackup => ({
  name,
  taken_at,
  kind: 'scheduled',
  format_version: 3,
  is_current_format: true,
  can_restore: true,
  size_bytes: 10,
  location: 'server',
  ...over,
})

const bucket = (name: string, taken_at: string): OffsiteBackup => ({
  name,
  taken_at,
  kind: 'scheduled',
  size_bytes: 12,
  current_passphrase: true,
  is_current_format: true,
  can_restore: true,
})

describe('mergeBackups', () => {
  it('sorts by taken_at descending, then by name descending', () => {
    const rows = mergeBackups(
      [
        stored('uruni-20261001-000000-utc-scheduled-fv3-aaaaaaaaaaaa.zip', '2026-10-01T00:00:00Z'),
        stored('uruni-20261003-000000-utc-scheduled-fv3-cccccccccccc.zip', '2026-10-03T00:00:00Z'),
      ],
      [
        bucket('uruni-20261002-000000-utc-scheduled-fv3-bbbbbbbbbbbb.zip', '2026-10-02T00:00:00Z'),
        // The same second as the first row: the name's text decides, descending.
        bucket('uruni-20261001-070000-daily-fv3-zzzzzzzzzzzz.zip', '2026-10-01T00:00:00Z'),
      ],
    )
    expect(rows.map((r) => r.name)).toEqual([
      'uruni-20261003-000000-utc-scheduled-fv3-cccccccccccc.zip',
      'uruni-20261002-000000-utc-scheduled-fv3-bbbbbbbbbbbb.zip',
      'uruni-20261001-070000-daily-fv3-zzzzzzzzzzzz.zip',
      'uruni-20261001-000000-utc-scheduled-fv3-aaaaaaaaaaaa.zip',
    ])
  })

  it('shows a dump on both sides once, as the server row, and a bucket-only one as offsite', () => {
    const both = 'uruni-20261001-000000-utc-scheduled-fv3-aaaaaaaaaaaa.zip'
    const only = 'uruni-20260901-000000-utc-manual-fv3-bbbbbbbbbbbb.zip'
    const rows = mergeBackups(
      [stored(both, '2026-10-01T00:00:00Z', { location: 'server_and_offsite' })],
      [bucket(both, '2026-10-01T00:00:00Z'), bucket(only, '2026-09-01T00:00:00Z')],
    )
    expect(rows.map((r) => [r.name, r.location])).toEqual([
      [both, 'server_and_offsite'],
      [only, 'offsite'],
    ])
  })
})
