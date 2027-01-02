import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import Offsite from '@/screens/Settings/Offsite'
import { copy } from '@/copy/id'
import { DemoMode } from '@/lib/demoMode'
import { categoryText, type OffsiteSettings, type OffsiteStatus } from '@/lib/offsite'

const text = copy.settings.offsite
const passText = copy.settings.backup.passphrase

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
}

const ready: OffsiteSettings = {
  status: 'ready',
  endpoint: 'https://s3.example.com',
  bucket: 'kas-rt',
  region: 'ap-southeast-1',
  path_style: false,
  access_key_set: true,
  secret_key_set: true,
}

const blank: OffsiteStatus = { running: false, pending: false }

interface Call {
  method: string
  path: string
  body: Record<string, unknown> | null
}

/** GET /api/offsite answers `initial`; every other call is recorded and answered by `reply`.
 * The passphrase is set unless `passphraseSet` says otherwise: GET /api/backups/passphrase
 * answers that, and a PUT to it flips it, as the server's would. */
function stub(
  initial: OffsiteSettings,
  reply: (call: Call) => Response = () => jsonResponse(ready),
  statuses: OffsiteStatus[] = [],
  passphraseSet = true,
) {
  const calls: Call[] = []
  const queue = [...statuses]
  let passphrase = passphraseSet
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const path = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    // The status reads, one scripted answer each; the last one repeats.
    if (path === '/api/offsite/status') return Promise.resolve(jsonResponse(queue.length > 1 ? queue.shift() : (queue[0] ?? blank)))
    if (path === '/api/backups/passphrase') {
      if (method !== 'GET') {
        calls.push({ method, path, body: init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : null })
        passphrase = method === 'PUT'
      }
      return Promise.resolve(jsonResponse({ set: passphrase, key_generation: passphrase ? 1 : 0 }))
    }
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
}

describe('Offsite states', () => {
  it('off: empty form, test disabled, no remove, no passphrase field of its own', async () => {
    stub(off)
    await renderCard()
    expect(screen.getByText(text.statusOff)).toBeInTheDocument()
    expect(button(text.test)).toBeDisabled()
    expect(screen.queryByRole('button', { name: text.remove })).toBeNull()
    expect(screen.queryByLabelText(passText.label)).toBeNull()
    expect(screen.queryByLabelText(passText.repeatLabel)).toBeNull()
    expect(screen.queryByText(passText.changeNote)).toBeNull()
    expect(screen.queryByText(text.passphraseNeeded)).toBeNull()
    expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
    expect(screen.getByText(text.accessKeyHint)).toBeInTheDocument()
  })

  it('ready: shows non-secrets and never prefills a secret', async () => {
    stub(ready)
    await renderCard()
    expect(screen.getByText(text.statusReady)).toBeInTheDocument()
    expect(field(text.endpointLabel)).toHaveValue('https://s3.example.com')
    for (const label of [text.accessKeyLabel, text.secretKeyLabel]) {
      expect(field(label)).toHaveValue('')
      expect(field(label)).toHaveAttribute('placeholder', text.keptPlaceholder)
    }
    expect(screen.getByText(text.accessKeyHint + text.keptHintSuffix)).toBeInTheDocument()
    expect(screen.getByText(text.secretKeyHint + text.keptHintSuffix)).toBeInTheDocument()
    expect(button(text.test)).toBeEnabled()
    expect(button(text.remove)).toBeEnabled()
  })

  it('needs_attention: shows the notice', async () => {
    stub({ ...off, status: 'needs_attention' })
    await renderCard()
    expect(screen.getByText(text.statusNeedsAttention)).toBeInTheDocument()
  })

  it('demo: the passphrase button is disabled too, with the locked line', async () => {
    stub(off, undefined, [], false)
    render(
      <DemoMode.Provider value={true}>
        <ToastProvider>
          <Offsite />
        </ToastProvider>
      </DemoMode.Provider>,
    )
    expect(await screen.findByRole('button', { name: text.setPassphrase })).toBeDisabled()
    expect(screen.getByText(copy.common.errors.demo_offsite_locked)).toBeInTheDocument()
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
      current_password: 'kata-sandi-saya',
    })
    // The passphrase is not this route's: it is never in the body.
    expect(calls[0].body).not.toHaveProperty('passphrase')
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
    expect(field(text.secretKeyLabel)).toHaveValue('')
  })

  it('sends a bucket and path-style change with the password', async () => {
    const calls = stub(ready)
    await renderCard()
    await userEvent.clear(field(text.bucketLabel))
    await userEvent.type(field(text.bucketLabel), 'kas-baru')
    await userEvent.click(screen.getByRole('checkbox', { name: text.pathStyleLabel }))
    expect(button(text.save)).toBeDisabled()
    await userEvent.type(field(text.currentPasswordLabel), 'pw')
    await userEvent.click(button(text.save))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toMatchObject({ bucket: 'kas-baru', path_style: true, access_key: '', secret_key: '', current_password: 'pw' })
  })

  it.each([text.endpointLabel, text.bucketLabel, text.regionLabel, text.accessKeyLabel, text.secretKeyLabel])(
    'asks for the password when %s changes',
    async (label) => {
      stub(ready)
      await renderCard()
      expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
      await userEvent.type(field(label), 'x')
      expect(screen.getByLabelText(text.currentPasswordLabel)).toBeInTheDocument()
    },
  )

  it('asks for the password when path-style changes, and not once it is changed back', async () => {
    stub(ready)
    await renderCard()
    const pathStyle = screen.getByRole('checkbox', { name: text.pathStyleLabel })
    await userEvent.click(pathStyle)
    expect(screen.getByLabelText(text.currentPasswordLabel)).toBeInTheDocument()
    await userEvent.click(pathStyle)
    expect(screen.queryByLabelText(text.currentPasswordLabel)).toBeNull()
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

describe('Offsite without a passphrase', () => {
  it('asks for the passphrase first: the notice and the button stand where the form would be', async () => {
    stub(off, undefined, [], false)
    render(
      <ToastProvider>
        <Offsite />
      </ToastProvider>,
    )
    expect(await screen.findByText(text.passphraseNeeded)).toBeInTheDocument()
    expect(button(text.setPassphrase)).toBeEnabled()
    expect(screen.queryByLabelText(text.endpointLabel)).toBeNull()
    expect(screen.queryByRole('button', { name: text.save })).toBeNull()
  })

  it('the button opens the same dialog in place, and the form proceeds once it is saved', async () => {
    const calls = stub(off, undefined, [], false)
    render(
      <ToastProvider>
        <Offsite />
      </ToastProvider>,
    )
    await userEvent.click(await screen.findByRole('button', { name: text.setPassphrase }))
    const dialog = await screen.findByRole('dialog', { name: passText.setTitle })
    expect(within(dialog).getByText(passText.body)).toBeInTheDocument()
    // Nothing is set, so there is no change note and no way to clear.
    expect(within(dialog).queryByText(passText.changeNote)).toBeNull()
    expect(within(dialog).queryByRole('button', { name: passText.clear })).toBeNull()
    await userEvent.type(within(dialog).getByLabelText(passText.label), 'frasa-yang-panjang')
    await userEvent.type(within(dialog).getByLabelText(passText.repeatLabel), 'frasa-yang-panjang')
    await userEvent.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), 'kata-sandi-saya')
    await userEvent.click(within(dialog).getByRole('button', { name: passText.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({
      method: 'PUT',
      path: '/api/backups/passphrase',
      body: { passphrase: 'frasa-yang-panjang', current_password: 'kata-sandi-saya' },
    })
    expect(await screen.findByLabelText(text.endpointLabel)).toBeInTheDocument()
    expect(screen.queryByText(text.passphraseNeeded)).toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(await screen.findByText(passText.saved)).toBeInTheDocument()
  })

  it('needs_attention with no passphrase asks for it too', async () => {
    stub({ ...off, status: 'needs_attention' }, undefined, [], false)
    render(
      <ToastProvider>
        <Offsite />
      </ToastProvider>,
    )
    expect(await screen.findByText(text.passphraseNeeded)).toBeInTheDocument()
    expect(screen.getByText(text.statusNeedsAttention)).toBeInTheDocument()
  })

  it('a refused save that still reached the server shows its own sentence', async () => {
    stub(off, () => errorResponse(409, { code: 'backup_passphrase_not_set' }))
    await renderCard()
    await fillFirstTime()
    await userEvent.type(field(text.currentPasswordLabel), 'pw')
    await userEvent.click(button(text.save))
    expect(await screen.findByText(copy.common.errors.backup_passphrase_not_set)).toBeInTheDocument()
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

  it('shows how each step went, then each reason once', async () => {
    const steps = {
      put: { status: 'failed', category: 'cannot_connect' },
      list: { status: 'failed', category: 'cannot_connect' },
      get: { status: 'not_tried' },
    }
    stub(ready, () => jsonResponse({ ok: false, steps }))
    await renderCard()
    await userEvent.click(button(text.test))
    const alert = await screen.findByRole('alert')
    expect(
      within(alert)
        .getAllByRole('listitem')
        .map((item) => item.textContent),
    ).toEqual(['Mengirim file: Gagal', 'Melihat daftar file: Gagal', 'Mengambil file: Belum dicoba'])
    expect(within(alert).getAllByText(text.categories.cannot_connect)).toHaveLength(1)
  })

  it('shows every reason when the steps failed for different ones', async () => {
    const steps = {
      put: { status: 'ok' },
      list: { status: 'failed', category: 'access_denied' },
      get: { status: 'failed', category: 'not_found' },
    }
    stub(ready, () => jsonResponse({ ok: false, steps }))
    await renderCard()
    await userEvent.click(button(text.test))
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText('Mengirim file: Berhasil')).toBeInTheDocument()
    expect(within(alert).getByText(text.categories.access_denied)).toBeInTheDocument()
    expect(within(alert).getByText(text.categories.not_found)).toBeInTheDocument()
  })

  it('shows only the reason when the test could not run, and `other` for an unknown one', async () => {
    stub(ready, () => jsonResponse({ ok: false, category: 'bucket_missing' }))
    await renderCard()
    await userEvent.click(button(text.test))
    expect(await screen.findByText(text.categories.bucket_missing)).toBeInTheDocument()

    expect(categoryText('something_new')).toBe(text.categories.other)
    expect(categoryText(undefined)).toBe(text.categories.other)
    for (const [key, sentence] of Object.entries(text.categories)) expect(categoryText(key)).toBe(sentence)
  })

  it('a test refused because another is running shows its own sentence', async () => {
    stub(ready, () => errorResponse(409, { code: 'offsite_test_in_progress' }))
    await renderCard()
    await userEvent.click(button(text.test))
    expect(await screen.findByText(copy.common.errors.offsite_test_in_progress)).toBeInTheDocument()
    expect(button(text.test)).toBeEnabled()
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
  it('is not on this card any more: it moved to the Cadangan card (ADR-056)', async () => {
    stub(ready)
    await renderCard()
    expect(screen.queryByRole('button', { name: copy.settings.backup.backupNow })).toBeNull()
    expect(button(text.test)).toBeEnabled()
  })
})
