import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { UPLOAD_TIMEOUT_MS } from '@/lib/api'
import { saveBackupPassphrase } from '@/lib/backupPassphrase'
import { saveOffsite } from '@/lib/offsite'

// What the server allows a save that lists the bucket (offsiteCallTimeout).
const SERVER_LISTING_LIMIT_MS = 90_000

describe('how long the app waits for a save that may list the bucket', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_path: string, init: RequestInit) =>
          new Promise((_resolve, reject) => init.signal!.addEventListener('abort', () => reject(new Error('aborted')))),
      ),
    )
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it.each([
    [
      'the off-site settings',
      () =>
        saveOffsite({ endpoint: 'https://s3.example.com', bucket: 'b', region: 'auto', path_style: false, access_key: '', secret_key: '' }),
    ],
    ['the passphrase', () => saveBackupPassphrase('a long enough passphrase', 'password')],
  ])('%s outlasts the server limit, and still ends', async (_name, call) => {
    const settled = vi.fn()
    void call().catch(settled)
    await vi.advanceTimersByTimeAsync(SERVER_LISTING_LIMIT_MS + 1)
    expect(settled).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(UPLOAD_TIMEOUT_MS)
    expect(settled).toHaveBeenCalledOnce()
  })
})
