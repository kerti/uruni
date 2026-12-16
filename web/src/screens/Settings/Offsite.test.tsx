import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import Offsite from '@/screens/Settings/Offsite'
import { copy } from '@/copy/id'
import { DemoMode } from '@/lib/demoMode'
import { categoryText, type OffsiteSettings, type OffsiteStatus } from '@/lib/offsite'

const text = copy.settings.offsite

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function errorResponse(status: number, error: Record<string, string>) {
  return jsonResponse({ error: { message: 'x', ...error } }, status)
}

const off: OffsiteSettings = {
  status: 'off',
  endpoint: '',
  bucket: '',
  region: '',
  path_style: false,
  access_key_set: false,
  secret_key_set: false,
  passphrase_set: false,
}

const ready: OffsiteSettings = {
  status: 'ready',
  endpoint: 'https://s3.example.com',
  bucket: 'kas-rt',
  region: 'ap-southeast-1',
  path_style: false,
  access_key_set: true,
  secret_key_set: true,
  passphrase_set: true,
}

const blank: OffsiteStatus = { running: false, pending: false, button: null, last_offsite_at: null, failure: null }

interface Call {
  method: string
  path: string
  body: Record<string, unknown> | null
}

/** GET answers `initial`; every other call is recorded and answered by `reply`. */
function stub(initial: OffsiteSettings, reply: (call: Call) => Response = () => jsonResponse(ready), statuses: OffsiteStatus[] = []) {
  const calls: Call[] = []
  const queue = [...statuses]
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const path = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    // The status reads, one scripted answer each; the last one repeats.
    if (path === '/api/offsite/status') return Promise.resolve(jsonResponse(queue.length > 1 ? queue.shift() : (queue[0] ?? blank)))
    if (method === 'GET') return Promise.resolve(jsonResponse(initial))
    const call = { method, path, body: init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : null }
    calls.push(call)
    return Promise.resolve(reply(call))
  })
  vi.stubGlobal('fetch', fetchMock)
  return calls
}

async function renderCard(demo = false) {
  render(
    <DemoMode.Provider value={demo}>
      <ToastProvider>
        <Offsite />
      </ToastProvider>
    </DemoMode.Provider>,
  )
  await screen.findByLabelText(text.endpointLabel)
}

const field = (label: string) => screen.getByLabelText(label)
const button = (name: string) => screen.getByRole('button', { name })

async function fillFirstTime() {
  await userEvent.type(field(text.endpointLabel), 'https://s3.example.com')
  await userEvent.type(field(text.bucketLabel), 'kas-rt')
  await userEvent.type(field(text.regionLabel), 'ap-southeast-1')
  await userEvent.type(field(text.accessKeyLabel), 'AKIA123')
  await userEvent.type(field(text.secretKeyLabel), 'rahasia')
  await userEvent.type(field(text.passphraseLabel), 'frasa-yang-panjang')
  await userEvent.type(field(text.passphraseRepeatLabel), 'frasa-yang-panjang')
}

describe('Offsite states', () => {
  it('off: empty form, test disabled, no remove, warning visible, no change note', async () => {
    stub(off)
    await renderCard()
    expect(screen.getByText(text.statusOff)).toBeInTheDocument()
    expect(button(text.test)).toBeDisabled()
    expect(screen.queryByRole('button', { name: text.remove })).toBeNull()
    expect(screen.getByText(text.passphraseWarning)).toBeInTheDocument()
    expect(screen.queryByText(text.passphraseChangeNote)).toBeNull()
    expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
    expect(screen.queryByLabelText(text.passphraseRepeatLabel)).toBeNull()
    expect(screen.getByText(text.accessKeyHint)).toBeInTheDocument()
    expect(screen.getByText(text.passphraseHint)).toBeInTheDocument()
  })

  it('ready: repeat field and change note appear only while the passphrase is typed', async () => {
    stub(ready)
    await renderCard()
    await userEvent.type(field(text.passphraseLabel), 'x')
    expect(screen.getByLabelText(text.passphraseRepeatLabel)).toBeInTheDocument()
    expect(screen.getByText(text.passphraseChangeNote)).toBeInTheDocument()
    await userEvent.clear(field(text.passphraseLabel))
    expect(screen.queryByLabelText(text.passphraseRepeatLabel)).toBeNull()
    expect(screen.queryByText(text.passphraseChangeNote)).toBeNull()
  })

  it('ready: shows non-secrets, never prefills a secret, hides repeat and change note until typed', async () => {
    stub(ready)
    await renderCard()
    expect(screen.getByText(text.statusReady)).toBeInTheDocument()
    expect(field(text.endpointLabel)).toHaveValue('https://s3.example.com')
    for (const label of [text.accessKeyLabel, text.secretKeyLabel, text.passphraseLabel]) {
      expect(field(label)).toHaveValue('')
      expect(field(label)).toHaveAttribute('placeholder', text.keptPlaceholder)
    }
    expect(screen.queryByText(text.passphraseChangeNote)).toBeNull()
    expect(screen.queryByLabelText(text.passphraseRepeatLabel)).toBeNull()
    expect(screen.getByText(text.passphraseWarning)).toBeInTheDocument()
    expect(screen.getByText(text.accessKeyHint + text.keptHintSuffix)).toBeInTheDocument()
    expect(screen.getByText(text.secretKeyHint + text.keptHintSuffix)).toBeInTheDocument()
    expect(screen.getByText(text.passphraseHint + text.keptHintSuffix)).toBeInTheDocument()
    expect(button(text.test)).toBeEnabled()
    expect(button(text.remove)).toBeEnabled()
  })

  it('needs_attention: shows the notice', async () => {
    stub({ ...off, status: 'needs_attention' })
    await renderCard()
    expect(screen.getByText(text.statusNeedsAttention)).toBeInTheDocument()
  })

  it('demo: shows the locked line and disables save, test and remove', async () => {
    stub(ready)
    await renderCard(true)
    await userEvent.type(field(text.bucketLabel), '2')
    expect(screen.getByText(copy.common.errors.demo_offsite_locked)).toBeInTheDocument()
    expect(button(text.save)).toBeDisabled()
    expect(button(text.test)).toBeDisabled()
    expect(button(text.remove)).toBeDisabled()
  })
})

describe('Offsite save', () => {
  it('asks for the password on a first set and sends it with the secrets', async () => {
    const calls = stub(off)
    await renderCard()
    await fillFirstTime()
    expect(button(text.save)).toBeDisabled()
    await userEvent.type(field(text.currentPasswordLabel), 'kata-sandi-saya')
    await userEvent.click(button(text.save))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('PUT')
    expect(calls[0].body).toMatchObject({
      endpoint: 'https://s3.example.com',
      bucket: 'kas-rt',
      access_key: 'AKIA123',
      secret_key: 'rahasia',
      passphrase: 'frasa-yang-panjang',
      current_password: 'kata-sandi-saya',
    })
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
    expect(field(text.secretKeyLabel)).toHaveValue('')
  })

  it('does not ask for the password when only bucket, region or path-style change', async () => {
    const calls = stub(ready)
    await renderCard()
    await userEvent.clear(field(text.bucketLabel))
    await userEvent.type(field(text.bucketLabel), 'kas-baru')
    await userEvent.click(field(text.regionLabel))
    await userEvent.click(screen.getByRole('checkbox', { name: text.pathStyleLabel }))
    expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
    await userEvent.click(button(text.save))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toMatchObject({ bucket: 'kas-baru', path_style: true, access_key: '', secret_key: '', passphrase: '' })
    expect(calls[0].body).not.toHaveProperty('current_password')
  })

  it.each([
    [text.endpointLabel, 'x'],
    [text.accessKeyLabel, 'x'],
    [text.secretKeyLabel, 'x'],
    [text.passphraseLabel, 'x'],
  ])('asks for the password when %s changes', async (label, typed) => {
    stub(ready)
    await renderCard()
    expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
    await userEvent.type(field(label), typed)
    expect(screen.getByLabelText(text.currentPasswordLabel)).toBeInTheDocument()
  })

  it('prompts for the password when the server asks for one that was not sent', async () => {
    const calls = stub(ready, () => errorResponse(403, { code: 'wrong_current_password' }))
    await renderCard()
    await userEvent.type(field(text.bucketLabel), 'x')
    await userEvent.click(button(text.save))
    expect(await screen.findByLabelText(text.currentPasswordLabel)).toBeInTheDocument()
    expect(calls).toHaveLength(1)
  })

  it('blocks submit when the passphrases differ', async () => {
    const calls = stub(off)
    await renderCard()
    await fillFirstTime()
    await userEvent.clear(field(text.passphraseRepeatLabel))
    await userEvent.type(field(text.passphraseRepeatLabel), 'lain')
    await userEvent.type(field(text.currentPasswordLabel), 'pw')
    await userEvent.click(button(text.save))
    expect(await screen.findByText(text.mismatch)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('words an invalid_argument by its field', async () => {
    stub(off, () => errorResponse(400, { code: 'invalid_argument', field: 'bucket' }))
    await renderCard()
    await fillFirstTime()
    await userEvent.type(field(text.currentPasswordLabel), 'pw')
    await userEvent.click(button(text.save))
    expect(await screen.findByText(text.fieldErrors.bucket)).toBeInTheDocument()
  })

  it('shows offsite_unreachable then its category sentence', async () => {
    stub(off, () => errorResponse(502, { code: 'offsite_unreachable', category: 'access_denied' }))
    await renderCard()
    await fillFirstTime()
    await userEvent.type(field(text.currentPasswordLabel), 'pw')
    await userEvent.click(button(text.save))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(`${copy.common.errors.offsite_unreachable} ${text.categories.access_denied}`)
  })
})

describe('Offsite test and remove', () => {
  it('shows success inline', async () => {
    const calls = stub(ready, () => jsonResponse({ ok: true }))
    await renderCard()
    await userEvent.click(button(text.test))
    expect(await screen.findByText(text.testOk)).toBeInTheDocument()
    expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/offsite/test' })
  })

  it('shows a failure category inline, and `other` for an unknown one', async () => {
    stub(ready, () => jsonResponse({ ok: false, category: 'bucket_missing' }))
    await renderCard()
    await userEvent.click(button(text.test))
    expect(await screen.findByText(text.categories.bucket_missing)).toBeInTheDocument()

    expect(categoryText('something_new')).toBe(text.categories.other)
    expect(categoryText(undefined)).toBe(text.categories.other)
    for (const [key, sentence] of Object.entries(text.categories)) expect(categoryText(key)).toBe(sentence)
  })

  it('remove always asks for the password', async () => {
    const calls = stub(ready, () => jsonResponse(off))
    await renderCard()
    await userEvent.click(button(text.remove))
    const confirm = screen.getByRole('button', { name: text.removeConfirmAction })
    expect(confirm).toBeDisabled()
    await userEvent.type(screen.getByLabelText(text.currentPasswordLabel), 'pw')
    await userEvent.click(confirm)
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/offsite/remove', body: { current_password: 'pw' } })
    expect(await screen.findByText(text.statusOff)).toBeInTheDocument()
  })
})

describe('Cadangkan sekarang', () => {
  const before = { ...blank, button: { result: 'nothing_new', at: '2026-12-01T01:00:00Z' } } as OffsiteStatus
  const ended = (button: OffsiteStatus['button']): OffsiteStatus => ({ ...blank, button })
  const asks = (state: string) => (call: Call) => (call.path === '/api/offsite/backup-now' ? jsonResponse({ state }) : jsonResponse(ready))

  it('is disabled while nothing is set up and in the demo', async () => {
    stub(off)
    await renderCard()
    expect(button(text.backupNow)).toBeDisabled()
  })

  it('is disabled in the demo', async () => {
    stub(ready)
    await renderCard(true)
    expect(button(text.backupNow)).toBeDisabled()
  })

  it.each([
    ['uploaded_fresh', text.backupNowUploadedFresh],
    ['uploaded_existing', text.backupNowUploadedExisting],
    ['nothing_new', text.backupNowNothingNew],
  ] as const)('shows the line for %s once the run has ended, after a running line', async (result, words) => {
    const calls = stub(ready, asks('requested'), [
      before,
      { ...blank, pending: true },
      { ...blank, running: true },
      ended({ result, at: '2026-12-01T02:00:00Z' }),
    ])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    expect(await screen.findByText(text.backupNowRunning)).toBeInTheDocument()
    expect(button(text.backupNow)).toBeDisabled()
    expect(await screen.findByText(words, undefined, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.queryByText(text.backupNowRunning)).toBeNull()
    expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/offsite/backup-now' })
    expect(button(text.backupNow)).toBeEnabled()
  })

  it('does not take the result on file before the press for its own', async () => {
    stub(ready, asks('requested'), [
      before,
      { ...blank, pending: true },
      before,
      ended({ result: 'uploaded_fresh', at: '2026-12-01T02:00:00Z' }),
    ])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    await screen.findByText(text.backupNowRunning)
    expect(await screen.findByText(text.backupNowUploadedFresh, undefined, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.queryByText(text.backupNowNothingNew)).toBeNull()
  })

  it('says an earlier press is still going, then shows how it ended', async () => {
    stub(ready, asks('already_pending'), [
      before,
      { ...blank, running: true },
      ended({ result: 'uploaded_fresh', at: '2026-12-01T02:00:00Z' }),
    ])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    expect(await screen.findByText(text.backupNowAlreadyPending)).toBeInTheDocument()
    expect(await screen.findByText(text.backupNowUploadedFresh, undefined, { timeout: 4000 })).toBeInTheDocument()
  })

  it('a failed run says so, names the category and promises a retry', async () => {
    stub(ready, asks('requested'), [blank, ended({ result: 'failed', category: 'access_denied', at: '2026-12-01T02:00:00Z' })])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    const alert = await screen.findByRole('alert', undefined, { timeout: 4000 })
    expect(alert).toHaveTextContent(`${text.backupNowFailed} ${text.categories.access_denied} ${text.backupNowRetry}`)
  })

  it('a failed run uses its own wording where the test sentence would mislead', async () => {
    stub(ready, asks('requested'), [blank, ended({ result: 'failed', category: 'not_found', at: '2026-12-01T02:00:00Z' })])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    const alert = await screen.findByRole('alert', undefined, { timeout: 4000 })
    expect(alert).toHaveTextContent(`${text.backupNowFailed} ${text.runCategories.not_found} ${text.backupNowRetry}`)
    expect(alert).not.toHaveTextContent(text.categories.not_found)
  })

  it('an unknown category on a failed run reads as the run sentence for other', async () => {
    stub(ready, asks('requested'), [blank, ended({ result: 'failed', category: 'brand_new', at: '2026-12-01T02:00:00Z' })])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    const alert = await screen.findByRole('alert', undefined, { timeout: 4000 })
    expect(alert).toHaveTextContent(`${text.backupNowFailed} ${text.runCategories.other} ${text.backupNowRetry}`)
  })

  it('not_set_up reuses the not_configured sentence and polls nothing', async () => {
    const calls = stub(ready, asks('not_set_up'))
    await renderCard()
    await userEvent.click(button(text.backupNow))
    expect(await screen.findByText(text.categories.not_configured)).toBeInTheDocument()
    expect(calls).toHaveLength(1)
  })

  it('stops reading the status after three idle reads with nothing new', async () => {
    const calls = stub(ready, asks('requested'), [before])
    await renderCard()
    await userEvent.click(button(text.backupNow))
    await waitFor(() => expect(screen.queryByText(text.backupNowRunning)).toBeNull(), { timeout: 5000 })
    expect(button(text.backupNow)).toBeEnabled()
    expect(calls).toHaveLength(1)
  })
})
