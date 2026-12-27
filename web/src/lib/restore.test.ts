import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { UPLOAD_TIMEOUT_MS, WRITE_OUTCOME_UNKNOWN, WRITE_TIMEOUT_MS } from '@/lib/api'
import { undoRestore } from '@/lib/backup'
import { confirmRestore, inspectStoredRestore } from '@/lib/restore'

// Giving up on a restore cancels it on the server, whose own limit is 60 seconds (#1030).
const SERVER_RESTORE_LIMIT_MS = 60_000

describe('how long the app waits for a restore', () => {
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
    ['a confirm', () => confirmRestore('token', 'password')],
    ['an undo', () => undoRestore('backup.zip', 'password')],
    ['a preview of a stored backup', () => inspectStoredRestore('backup.zip')],
  ])('%s outlasts the server limit, and still ends', async (_name, call) => {
    const settled = vi.fn()
    void call().catch(settled)
    await vi.advanceTimersByTimeAsync(Math.max(SERVER_RESTORE_LIMIT_MS, WRITE_TIMEOUT_MS) + 1)
    expect(settled).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(UPLOAD_TIMEOUT_MS)
    expect(settled).toHaveBeenCalledOnce()
  })

  it('reports a confirm it gave up on as uncertain', async () => {
    const failed = expect(confirmRestore('token', 'password')).rejects.toMatchObject({ code: WRITE_OUTCOME_UNKNOWN })
    await vi.advanceTimersByTimeAsync(UPLOAD_TIMEOUT_MS)
    await failed
  })
})
