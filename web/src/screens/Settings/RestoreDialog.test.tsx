import { createRef } from 'react'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RestoreDialog from '@/screens/Settings/RestoreDialog'
import { copy } from '@/copy/id'
import { formatIsoDate } from '@/lib/dates'
import { formatOffsiteTime } from '@/lib/offsite'
import type { RestoreDialogHandle } from '@/screens/Settings/RestoreDialog'
import type { RestoreInspectResult } from '@/lib/restore'

const text = copy.settings.backup
const confirmText = copy.restoreConfirm
const common = copy.common

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function requestURL(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input
  if (input instanceof URL) return input.toString()
  return input.url
}

const stagedPreview = {
  token: 'a-fresh-token',
  preview: {
    date: '2026-09-28',
    total: 1_585_000,
    funds: [
      { fund_id: 1, name: 'Kas RT 05', status: 'kept', transactions_lost: 12, cutoff_date: '2026-09-26' },
      { fund_id: 2, name: 'Kas Lama', status: 'removed', transactions_lost: 0 },
      { fund_id: 3, name: 'Kas Baru', status: 'added', transactions_lost: 0 },
    ],
  },
} satisfies RestoreInspectResult

function stubFetch(overrides: { inspect?: () => Response; inspectStored?: () => Response; confirm?: () => Response | Promise<Response> }) {
  const fetchMock = vi.fn((input: RequestInfo | URL) => {
    const url = requestURL(input)
    if (url === '/api/restore/inspect') return Promise.resolve((overrides.inspect ?? (() => jsonResponse(stagedPreview)))())
    if (url.startsWith('/api/restore/inspect-stored/'))
      return Promise.resolve((overrides.inspectStored ?? (() => jsonResponse(stagedPreview)))())
    if (url === '/api/restore/confirm') return Promise.resolve((overrides.confirm ?? (() => jsonResponse({})))())
    throw new Error(`stubFetch: unexpected fetch to ${url}`)
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

let reloadMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  reloadMock = vi.fn()
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: { ...window.location, reload: reloadMock },
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function chooseFile(fetchMock: ReturnType<typeof vi.fn>) {
  const file = new File(['stub zip bytes'], 'uruni-2026-09-28.zip', { type: 'application/zip' })
  const input = screen.getByLabelText(text.restoreLabel, { selector: 'input[type="file"]' })
  return userEvent.upload(input, file).then(() => fetchMock)
}

describe('RestoreDialog', () => {
  it('opens the confirm dialog with the preview once a file is picked', async () => {
    const fetchMock = stubFetch({})
    render(<RestoreDialog />)

    await chooseFile(fetchMock)

    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/restore/inspect', expect.objectContaining({ method: 'POST' })))
    expect(await screen.findByText(formatIsoDate('2026-09-28'))).toBeInTheDocument()
    expect(screen.getByText(confirmText.fundKeptWithCutoff('Kas RT 05', 12, formatIsoDate('2026-09-26')))).toBeInTheDocument()
    expect(screen.getByText(confirmText.fundRemoved('Kas Lama'))).toBeInTheDocument()
    expect(screen.getByText(confirmText.fundAdded('Kas Baru'))).toBeInTheDocument()
  })

  it('confirms with the token and password, then reloads the page', async () => {
    const fetchMock = stubFetch({})
    const user = userEvent.setup()
    render(<RestoreDialog />)

    await chooseFile(fetchMock)
    await screen.findByLabelText(confirmText.passwordLabel)

    await user.type(screen.getByLabelText(confirmText.passwordLabel), 'correct-horse-battery')
    await user.click(screen.getByRole('button', { name: confirmText.confirm }))

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/restore/confirm',
        expect.objectContaining({
          method: 'POST',
          body: JSON.stringify({ token: 'a-fresh-token', current_password: 'correct-horse-battery' }),
        }),
      ),
    )
    await waitFor(() => expect(reloadMock).toHaveBeenCalled())
  })

  it('shows the shared wrong_current_password copy on a wrong password, without reloading', async () => {
    const fetchMock = stubFetch({
      confirm: () => jsonResponse({ error: { code: 'wrong_current_password', message: 'The current password is incorrect.' } }, 403),
    })
    const user = userEvent.setup()
    render(<RestoreDialog />)

    await chooseFile(fetchMock)
    await screen.findByLabelText(confirmText.passwordLabel)
    await user.type(screen.getByLabelText(confirmText.passwordLabel), 'wrong-password')
    await user.click(screen.getByRole('button', { name: confirmText.confirm }))

    expect(await screen.findByText(common.errors.wrong_current_password)).toBeInTheDocument()
    expect(reloadMock).not.toHaveBeenCalled()
  })

  it('says the outcome is not known when the answer is lost, and reloads on closing', async () => {
    const fetchMock = stubFetch({
      confirm: () => {
        throw new TypeError('connection lost')
      },
    })
    const user = userEvent.setup()
    render(<RestoreDialog />)

    await chooseFile(fetchMock)
    await user.type(await screen.findByLabelText(confirmText.passwordLabel), 'correct-horse-battery')
    await user.click(screen.getByRole('button', { name: confirmText.confirm }))

    expect(await screen.findByText(confirmText.outcomeUnknown)).toBeInTheDocument()
    expect(reloadMock).not.toHaveBeenCalled()
    await user.click(screen.getAllByRole('button', { name: common.close })[0])
    expect(reloadMock).toHaveBeenCalled()
  })

  // #1065: the treasurer left the dialog before the answer was lost. Nothing on screen can say it,
  // so the page reloads at once and the notice rides over the reload.
  it('reloads with a notice when the answer is lost after the dialog has gone', async () => {
    let lose: () => void = () => {}
    const fetchMock = stubFetch({
      confirm: () =>
        new Promise<Response>((_, reject) => {
          lose = () => reject(new TypeError('connection lost'))
        }),
    })
    window.sessionStorage.clear()
    const user = userEvent.setup()
    const { unmount } = render(<RestoreDialog />)

    await chooseFile(fetchMock)
    await user.type(await screen.findByLabelText(confirmText.passwordLabel), 'correct-horse-battery')
    await user.click(screen.getByRole('button', { name: confirmText.confirm }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/restore/confirm', expect.anything()))
    unmount()
    lose()

    await waitFor(() => expect(reloadMock).toHaveBeenCalled())
    expect(window.sessionStorage.getItem('uruni.reloadNotice')).toBe('restore_outcome_unknown')
  })

  it('cancelling closes the dialog without confirming anything', async () => {
    const fetchMock = stubFetch({})
    const user = userEvent.setup()
    render(<RestoreDialog />)

    await chooseFile(fetchMock)
    await screen.findByLabelText(confirmText.passwordLabel)
    await user.click(screen.getAllByRole('button', { name: copy.common.close })[0])

    await waitFor(() => expect(screen.queryByLabelText(confirmText.passwordLabel)).not.toBeInTheDocument())
    expect(fetchMock).not.toHaveBeenCalledWith('/api/restore/confirm', expect.anything())
  })

  // The Cadangan card's per-row "pulihkan" control skips the file picker and
  // reaches this dialog through its ref handle - everything past the inspect
  // call is the markup the file-picked cases cover, so this proves only that
  // the entry point reaches the right server route.
  it('opens the confirm dialog with the preview when started from a stored backup, via the ref handle', async () => {
    const fetchMock = stubFetch({
      inspectStored: () => jsonResponse({ ...stagedPreview, preview: { ...stagedPreview.preview, taken_at: '2026-09-30T01:00:00Z' } }),
    })
    const ref = createRef<RestoreDialogHandle>()
    render(<RestoreDialog ref={ref} />)

    ref.current?.openForStoredBackup('uruni-20260930-010000-daily-fv1-aaaaaaaaaaaa.zip')

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/restore/inspect-stored/uruni-20260930-010000-daily-fv1-aaaaaaaaaaaa.zip',
        expect.objectContaining({ method: 'POST' }),
      ),
    )
    // When it was taken, not the day of its newest record.
    expect(await screen.findByText(confirmText.dateLabel)).toBeInTheDocument()
    expect(screen.getByText(formatOffsiteTime('2026-09-30T01:00:00Z'))).toBeInTheDocument()
    expect(screen.queryByText(formatIsoDate('2026-09-28'))).not.toBeInTheDocument()
  })

  it('dates an uploaded file by its newest record, and says so', async () => {
    const fetchMock = stubFetch({})
    render(<RestoreDialog />)
    await chooseFile(fetchMock)
    expect(await screen.findByText(confirmText.newestLabel)).toBeInTheDocument()
    expect(screen.getByText(formatIsoDate('2026-09-28'))).toBeInTheDocument()
    expect(screen.queryByText(confirmText.dateLabel)).not.toBeInTheDocument()
  })

  // A stored backup can be pruned by retention between the list loading and
  // the tap: the failure has to show inside the dialog, not behind its overlay.
  it('shows an inspect failure inside the open dialog', async () => {
    stubFetch({ inspectStored: () => jsonResponse({ error: { code: 'not_found', message: 'Not found.' } }, 404) })
    const ref = createRef<RestoreDialogHandle>()
    render(<RestoreDialog ref={ref} />)

    act(() => ref.current?.openForStoredBackup('uruni-20260930-010000-daily-fv1-aaaaaaaaaaaa.zip'))

    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(common.errors.not_found)).toBeInTheDocument()
    expect(within(dialog).queryByLabelText(confirmText.passwordLabel)).not.toBeInTheDocument()
  })

  it("does not carry a cancelled attempt's wrong-password error into the next restore", async () => {
    const fetchMock = stubFetch({
      confirm: () => jsonResponse({ error: { code: 'wrong_current_password', message: 'The current password is incorrect.' } }, 403),
    })
    const user = userEvent.setup()
    const ref = createRef<RestoreDialogHandle>()
    render(<RestoreDialog ref={ref} />)

    await chooseFile(fetchMock)
    await user.type(await screen.findByLabelText(confirmText.passwordLabel), 'wrong-password')
    await user.click(screen.getByRole('button', { name: confirmText.confirm }))
    await screen.findByText(common.errors.wrong_current_password)
    await user.click(screen.getAllByRole('button', { name: copy.common.close })[0])
    await waitFor(() => expect(screen.queryByLabelText(confirmText.passwordLabel)).not.toBeInTheDocument())

    act(() => ref.current?.openForStoredBackup('uruni-20260930-010000-daily-fv1-aaaaaaaaaaaa.zip'))

    await screen.findByLabelText(confirmText.passwordLabel)
    expect(screen.queryByText(common.errors.wrong_current_password)).not.toBeInTheDocument()
  })
})

describe('RestoreDialog - a hand-uploaded .age', () => {
  const ageFile = () => new File(['age-encryption.org/v1'], 'uruni-2026-09-28.zip.age', { type: 'application/octet-stream' })
  const upload = () => userEvent.upload(screen.getByLabelText(text.restoreLabel, { selector: 'input[type="file"]' }), ageFile())

  it('asks for the passphrase, keeps the file, and resends with the passphrase part before the file', async () => {
    const bodies: FormData[] = []
    let calls = 0
    const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = requestURL(input)
      if (url !== '/api/restore/inspect') throw new Error(`unexpected ${url}`)
      bodies.push(init?.body as FormData)
      calls++
      return Promise.resolve(
        calls === 1 ? jsonResponse({ error: { code: 'restore_passphrase_required', message: 'x' } }, 422) : jsonResponse(stagedPreview),
      )
    })
    vi.stubGlobal('fetch', fetchMock)
    const user = userEvent.setup()
    render(<RestoreDialog />)

    await upload()
    const field = await screen.findByLabelText(text.passphraseLabel)
    expect(screen.getByText(text.passphraseHintUpload)).toBeInTheDocument()
    await waitFor(() => expect(field).toHaveFocus())
    expect([...bodies[0].keys()]).toEqual(['file'])

    await user.type(field, 'frasa-sandi')
    await user.click(screen.getByRole('button', { name: text.passphraseOpen }))

    expect(await screen.findByText(formatIsoDate('2026-09-28'))).toBeInTheDocument()
    expect([...bodies[1].keys()]).toEqual(['passphrase', 'file'])
    expect(bodies[1].get('passphrase')).toBe('frasa-sandi')
    expect((bodies[1].get('file') as File).name).toBe('uruni-2026-09-28.zip.age')
  })

  it('shows the demo refusal', async () => {
    stubFetch({ inspect: () => jsonResponse({ error: { code: 'demo_offsite_locked', message: 'x' } }, 403) })
    render(<RestoreDialog />)
    await upload()
    expect(await screen.findByText(common.errors.demo_offsite_locked)).toBeInTheDocument()
  })
})
