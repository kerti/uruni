import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import { DemoMode } from '@/lib/demoMode'

import Backup from '@/screens/Settings/Backup'
import { copy } from '@/copy/id'
import { cardName } from '@/test/card'
import { formatIsoDate, resetFundTimeZone, setFundTimeZone } from '@/lib/dates'
import { formatOffsiteTime } from '@/lib/offsite'
import { todayISODate } from '@/lib/dates'
import type { StoredBackup, StoredBackupList, UndoOffer } from '@/lib/backup'
import type { OffsiteBackup } from '@/lib/offsite'
import type { OffsiteStatus } from '@/lib/offsite'
import type { RestoreInspectResult } from '@/lib/restore'

const text = copy.settings.backup
const common = copy.common

/** The row's whole-row button, found by its sr-only verb and its date. */
// A fixture's instant, and how a row and its detail show it: the date and the time (#995).
const atOf = (date: string) => `${date}T01:00:00Z`
const shown = (date: string) => formatOffsiteTime(atOf(date))
const rowButton = (date: string) => screen.findByRole('button', { name: cardName(text.rowVerb, shown(date)) })
const detailDialog = () => screen.findByRole('dialog', { name: text.detailTitle })

const stagedPreview = {
  token: 'a-fresh-token',
  preview: { date: '2026-09-30', total: 1_000_000, funds: [{ fund_id: 1, name: 'Kas RT 05', status: 'kept', transactions_lost: 0 }] },
} satisfies RestoreInspectResult

let reloadMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  reloadMock = vi.fn()
  Object.defineProperty(window, 'location', { configurable: true, value: { ...window.location, reload: reloadMock } })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

/** The body a download is sent with (ADR-057 section 7). */
const passwordBody = (password: string) => JSON.stringify({ current_password: password })
const typedInto = (dialog: HTMLElement) => within(dialog).getByLabelText(text.passwordLabel)

function zipResponse(filename = 'uruni.zip') {
  // A string body, not a jsdom Blob: Node 22's Response cannot read a jsdom
  // Blob back out (res.blob() throws), so a Blob body passed under Node 24 and
  // failed under 22 - the stub has to work on either.
  return new Response('stub zip bytes', {
    status: 200,
    headers: { 'Content-Type': 'application/zip', 'Content-Disposition': `attachment; filename="${filename}"` },
  })
}

function errorResponse() {
  return new Response(JSON.stringify({ error: { code: 'internal_error', message: 'Something went wrong.' } }), {
    status: 500,
    headers: { 'Content-Type': 'application/json' },
  })
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const blankStatus: OffsiteStatus = { running: false, pending: false }

/** GET /api/backups' wrapper (ADR-057): the rows, and the off-site word the card does not read. */
const listBody = (items: StoredBackup[], undo?: UndoOffer): StoredBackupList => ({
  items,
  offsite_state: 'not_set',
  ...(undo && { undo }),
})

function emptyListResponse() {
  return jsonResponse(listBody([]))
}

function requestURL(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input
  if (input instanceof URL) return input.toString()
  return input.url
}

/**
 * Every test needs GET /api/backups to answer with *something* - the
 * auto-list fetches it on mount regardless - so this is the one fetch stub
 * every case builds on: route by URL, default the list to empty unless a test
 * asks otherwise, and fail loudly on an unexpected path rather than returning
 * undefined (a confusing "res.ok of undefined").
 */
function stubFetch(overrides: {
  download?: () => Response
  list?: () => Response
  restoreInspectStored?: () => Response
  offsite?: () => Response
  offsiteStatus?: () => Response
  offsiteBackups?: () => Response
  createBackup?: () => Response
  restoreInspectOffsite?: (init: RequestInit | undefined) => Response
  undo?: () => Response | Promise<Response>
  /** Every call to /api/backups/passphrase; the default is "not set" for a read and a failure for a write. */
  passphrase?: (method: string, body: Record<string, unknown> | null) => Response
}) {
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = requestURL(input)
    if (url === '/api/backup') return Promise.resolve((overrides.download ?? zipResponse)())
    // Off-site backups are not set up unless a test says so: the card hides its line.
    // The treasurer's login, for the mail settings: this server sends none, so the card shows none.
    if (url === '/api/user')
      return Promise.resolve(jsonResponse({ id: 1, email: 'bendahara@example.org', created_at: 1, mail_enabled: false }))
    if (url === '/api/restore/undo') return Promise.resolve((overrides.undo ?? (() => jsonResponse({})))())
    if (url === '/api/backups/passphrase' || url === '/api/backups/passphrase/clear') {
      const method = init?.method ?? 'GET'
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : null
      if (overrides.passphrase) return Promise.resolve(overrides.passphrase(method, body))
      if (method === 'GET') return Promise.resolve(jsonResponse({ set: false, key_generation: 0 }))
      throw new Error(`stubFetch: unexpected ${method} ${url} - pass it its own response`)
    }
    if (url === '/api/offsite') return Promise.resolve((overrides.offsite ?? (() => jsonResponse({ status: 'off' })))())
    if (url === '/api/offsite/status') return Promise.resolve((overrides.offsiteStatus ?? (() => jsonResponse(blankStatus)))())
    if (url === '/api/offsite/backups')
      return Promise.resolve((overrides.offsiteBackups ?? (() => jsonResponse({ status: 'ready', items: [] })))())
    if (url.startsWith('/api/restore/inspect-offsite/'))
      return Promise.resolve((overrides.restoreInspectOffsite ?? (() => jsonResponse(stagedPreview)))(init))
    if (url === '/api/backups' && init?.method === 'POST') {
      if (!overrides.createBackup) throw new Error('stubFetch: unexpected POST /api/backups - pass it its own response')
      return Promise.resolve(overrides.createBackup())
    }
    if (url === '/api/backups') return Promise.resolve((overrides.list ?? emptyListResponse)())
    if (url.startsWith('/api/restore/inspect-stored/')) {
      return Promise.resolve((overrides.restoreInspectStored ?? (() => jsonResponse(stagedPreview)))())
    }
    if (url.startsWith('/api/backups/')) {
      // The row-download route: not used unless a test names one.
      throw new Error(`stubFetch: unexpected download of ${url} - pass it its own response`)
    }
    throw new Error(`stubFetch: unexpected fetch to ${url}`)
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

describe('Settings backup card', () => {
  it('shows the heading and the keep-it-safe line', () => {
    stubFetch({})
    render(<Backup />)
    expect(screen.getByText(text.heading)).toBeInTheDocument()
    expect(screen.getByText(text.body)).toBeInTheDocument()
  })

  it('asks the password in a dialog, then downloads the zip with it in a POST body', async () => {
    const fetchMock = stubFetch({})
    // jsdom has no object URL support - stubbed so saveBlob's calls don't
    // throw; this test is about the request and the dialog, not the
    // browser's save mechanics.
    vi.stubGlobal('URL', { ...URL, createObjectURL: vi.fn(() => 'blob:stub'), revokeObjectURL: vi.fn() })

    const user = userEvent.setup()
    render(<Backup />)

    await user.click(screen.getByRole('button', { name: text.download }))
    const dialog = await screen.findByRole('dialog', { name: text.download })
    // Nothing is sent before the password is typed.
    expect(fetchMock).not.toHaveBeenCalledWith('/api/backup', expect.anything())
    expect(within(dialog).getByText(text.downloadAsk)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: text.detailDownload })).toBeDisabled()

    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/backup',
        expect.objectContaining({ method: 'POST', body: passwordBody('correct-horse-battery') }),
      ),
    )
    await waitFor(() => expect(screen.queryByRole('dialog', { name: text.download })).toBeNull())
  })

  it('saves the file under her own local date, never the undated uruni.zip', async () => {
    stubFetch({})
    vi.stubGlobal('URL', { ...URL, createObjectURL: vi.fn(() => 'blob:stub'), revokeObjectURL: vi.fn() })
    const clicked: string[] = []
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push(this.download)
    })

    const user = userEvent.setup()
    render(<Backup />)
    await user.click(screen.getByRole('button', { name: text.download }))
    const dialog = await screen.findByRole('dialog', { name: text.download })
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    await waitFor(() => expect(clicked).toEqual([`uruni-${todayISODate()}.zip`]))
    click.mockRestore()
  })

  it('keeps the dialog and the typed password on a wrong one, says so, and downloads on the next try', async () => {
    let answers = 0
    const fetchMock = stubFetch({
      download: () => (answers++ === 0 ? jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403) : zipResponse()),
    })
    vi.stubGlobal('URL', { ...URL, createObjectURL: vi.fn(() => 'blob:stub'), revokeObjectURL: vi.fn() })

    const user = userEvent.setup()
    render(<Backup />)
    await user.click(screen.getByRole('button', { name: text.download }))
    const dialog = await screen.findByRole('dialog', { name: text.download })
    await user.type(typedInto(dialog), 'typo')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(common.errors.wrong_current_password)
    expect(typedInto(dialog)).toHaveValue('typo')

    await user.clear(typedInto(dialog))
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    await waitFor(() => expect(screen.queryByRole('dialog', { name: text.download })).toBeNull())
    const posts = fetchMock.mock.calls.filter((c) => requestURL(c[0] as RequestInfo | URL) === '/api/backup')
    expect(posts).toHaveLength(2)
  })

  it('has a touch target at least 44px tall', () => {
    stubFetch({})
    render(<Backup />)
    const button = screen.getByRole('button', { name: text.download })
    // h-11 is Tailwind's 44px (2.75rem @ 16px root), the class every other
    // primary action on this screen uses.
    expect(button.className).toContain('h-11')
  })
})

describe('Settings backup card - the one list', () => {
  const dailyName = 'uruni-20260930-010000-utc-scheduled-fv1-aaaaaaaaaaaa.zip'
  // `date` is a fixture shorthand for the instant (taken_at), not a field of the wire.
  const local = ({ date = '2026-09-30', ...over }: Partial<StoredBackup> & { date?: string } = {}): StoredBackup => ({
    name: dailyName,
    taken_at: atOf(date),
    kind: 'scheduled',
    format_version: 1,
    is_current_format: true,
    can_restore: true,
    size_bytes: 51200,
    location: 'server',
    ...over,
  })
  const listOf = (items: StoredBackup[]) => () => jsonResponse(listBody(items))

  it('shows the empty state when the server has no dumps yet', async () => {
    stubFetch({ list: emptyListResponse })
    render(<Backup />)

    expect(await screen.findByText(text.empty)).toBeInTheDocument()
    expect(screen.getByText(text.autoHeading)).toBeInTheDocument()
  })

  it('lists dumps newest first: the date, then "<kind> - <where>", with no inline action buttons', async () => {
    stubFetch({
      list: listOf([
        local({ name: 'uruni-20260929-010000-utc-pre-restore-fv1-bbbbbbbbbbbb.zip', date: '2026-09-29', kind: 'pre_restore' }),
        local(),
      ]),
    })
    render(<Backup />)

    const rows = await screen.findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    // The server's order is not trusted: the newest day leads.
    expect(within(rows[0]).getByText(shown('2026-09-30'))).toBeInTheDocument()
    expect(within(rows[0]).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.server]))).toBeInTheDocument()
    expect(within(rows[1]).getByText(shown('2026-09-29'))).toBeInTheDocument()
    expect(within(rows[1]).getByText(text.rowMeta([text.kindPreRestore, text.rowWhere.server]))).toBeInTheDocument()
    // One button per row, the whole row: no restore or download icons beside it.
    expect(within(rows[0]).getAllByRole('button')).toHaveLength(1)
    expect(within(rows[0]).queryByRole('button', { name: /pulih|unduh/i })).toBeNull()
  })

  it('gives each row one accessible name: the verb first, then every visible word, and no aria-label', async () => {
    stubFetch({ list: listOf([local()]) })
    render(<Backup />)

    const button = await rowButton('2026-09-30')
    expect(button).not.toHaveAttribute('aria-label')
    // The verb leads, then the date and the second line (jsdom has no layout, so no space is
    // inserted between blocks: the pieces are checked, not their joint).
    const name = button.textContent ?? ''
    expect(name).toBe(`${text.rowVerb} ${shown('2026-09-30')}${text.rowMeta([text.kindScheduled, text.rowWhere.server])}`)
    expect(button).toHaveAccessibleName(new RegExp(`^${text.rowVerb} ${shown('2026-09-30')}`))
    expect(button.className).toContain('min-h-11')
  })

  it('draws the location icon per row, hidden from the accessibility tree', async () => {
    const bucketName = 'uruni-20260928-010000-utc-scheduled-fv1-cccccccccccc.zip'
    stubFetch({
      offsite: () => jsonResponse({ status: 'ready' }),
      list: listOf([
        local({ location: 'server_and_offsite' }),
        local({ name: 'uruni-20260929-010000-utc-manual-fv1-bbbbbbbbbbbb.zip', date: '2026-09-29', kind: 'manual' }),
      ]),
      offsiteBackups: () =>
        jsonResponse({
          status: 'ready',
          items: [
            {
              name: bucketName,
              taken_at: atOf('2026-09-28'),
              kind: 'scheduled',
              size_bytes: 9,
              current_passphrase: true,
              is_current_format: true,
              can_restore: true,
            },
          ],
        }),
    })
    render(<Backup />)

    const both = await rowButton('2026-09-30')
    const server = await rowButton('2026-09-29')
    const bucket = await rowButton('2026-09-28')
    // No weight or size prop: the IconContext's own apply.
    for (const [button, glyph] of [
      [both, 'CloudCheck'],
      [server, 'HardDrives'],
      [bucket, 'Cloud'],
    ] as const) {
      const svg = button.querySelector('svg')!
      expect(svg).toHaveAttribute('data-icon', glyph)
      expect(svg).toHaveAttribute('aria-hidden', 'true')
      expect(svg).toHaveClass('text-muted-foreground')
      expect(svg.getAttribute('weight')).toBeNull()
    }
    expect(within(both).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.server_and_offsite]))).toBeInTheDocument()
    expect(within(bucket).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.offsite]))).toBeInTheDocument()
  })

  it('shows a row and its detail in the fund zone, whatever zone the server stamped the name in', async () => {
    setFundTimeZone('Asia/Jayapura')
    try {
      // 01:00 UTC is 10.00 WIT; the wire carries no offset and no zone name.
      stubFetch({ list: listOf([local({ taken_at: '2026-09-30T01:00:00Z' })]) })
      const user = userEvent.setup()
      render(<Backup />)

      const row = await screen.findByRole('button', { name: new RegExp(`^${text.rowVerb} 30 September 2026 pukul 10\\.00 WIT`) })
      await user.click(row)
      const dialog = await detailDialog()
      expect(within(dialog).getByText(text.detailDate).nextSibling).toHaveTextContent('30 September 2026 pukul 10.00 WIT')
    } finally {
      resetFundTimeZone()
    }
  })

  it('shows the icon even when off-site is not set up', async () => {
    stubFetch({ list: listOf([local()]) })
    render(<Backup />)
    const svg = (await rowButton('2026-09-30')).querySelector('svg')
    expect(svg).not.toBeNull()
    expect(svg).toHaveAttribute('data-icon', 'HardDrives')
  })

  it('opens the detail dialog on a tap: the record, Pulihkan and Unduh', async () => {
    stubFetch({ list: listOf([local()]) })
    const user = userEvent.setup()
    render(<Backup />)

    await user.click(await rowButton('2026-09-30'))

    const dialog = await detailDialog()
    expect(within(dialog).getByText(text.detailDate).nextSibling).toHaveTextContent(shown('2026-09-30'))
    expect(within(dialog).getByText(text.detailKind).nextSibling).toHaveTextContent(text.kindScheduled)
    expect(within(dialog).getByText(text.detailSize).nextSibling).toHaveTextContent('50 KB')
    expect(within(dialog).getByText(text.detailStored).nextSibling).toHaveTextContent(text.detailWhere.server)
    expect(within(dialog).queryByText(text.detailVersion)).toBeNull()
    expect(within(dialog).getByRole('button', { name: text.detailRestore })).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: text.detailDownload })).toBeInTheDocument()
  })

  it('labels an older-format dump and offers it no Pulihkan, only Unduh', async () => {
    stubFetch({ list: listOf([local({ date: '2026-01-01', format_version: 0, is_current_format: false, can_restore: false })]) })
    const user = userEvent.setup()
    render(<Backup />)

    const row = await rowButton('2026-01-01')
    expect(within(row).queryByText(new RegExp(text.olderFormat))).toBeNull()
    await user.click(row)
    const dialog = await detailDialog()
    expect(within(dialog).getByText(text.detailVersion).nextSibling).toHaveTextContent(text.olderFormat)
    // An older-format row is never offered for restore (ADR-012), but stays downloadable.
    expect(within(dialog).queryByRole('button', { name: text.detailRestore })).toBeNull()
    expect(within(dialog).getByRole('button', { name: text.detailDownload })).toBeInTheDocument()
  })

  it('offers Pulihkan on an older-format row the importer can upgrade, and still labels it', async () => {
    stubFetch({ list: listOf([local({ is_current_format: false })]) })
    const user = userEvent.setup()
    render(<Backup />)

    const row = await rowButton('2026-09-30')
    expect(within(row).queryByText(new RegExp(text.olderFormat))).toBeNull()
    await user.click(row)
    expect(within(await detailDialog()).getByRole('button', { name: text.detailRestore })).toBeInTheDocument()
  })

  it('asks the password inside the detail dialog, then downloads a listed dump under its own name', async () => {
    const fetchMock = stubFetch({ list: listOf([local()]) })
    const base = fetchMock.getMockImplementation()!
    fetchMock.mockImplementation((input, init) =>
      requestURL(input) === `/api/backups/${dailyName}` ? Promise.resolve(zipResponse(dailyName)) : base(input, init),
    )
    vi.stubGlobal('URL', { ...URL, createObjectURL: vi.fn(() => 'blob:stub'), revokeObjectURL: vi.fn() })
    const clicked: string[] = []
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push(this.download)
    })

    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await rowButton('2026-09-30'))
    const dialog = await detailDialog()
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    // The password field replaces the actions in this same dialog: no second dialog, nothing sent yet.
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(fetchMock).not.toHaveBeenCalledWith(`/api/backups/${dailyName}`, expect.anything())
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    await waitFor(() => expect(clicked).toEqual([dailyName]))
    expect(fetchMock).toHaveBeenCalledWith(
      `/api/backups/${dailyName}`,
      expect.objectContaining({ method: 'POST', body: passwordBody('correct-horse-battery') }),
    )
    click.mockRestore()
  })

  it('says a wrong password inside the detail dialog and gives the actions back on Kembali', async () => {
    stubFetch({ list: listOf([local()]) })
    const fetchMock = vi.mocked(fetch)
    const base = fetchMock.getMockImplementation()!
    fetchMock.mockImplementation((input, init) =>
      requestURL(input) === `/api/backups/${dailyName}`
        ? Promise.resolve(jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403))
        : base(input, init),
    )

    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await rowButton('2026-09-30'))
    const dialog = await detailDialog()
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))
    await user.type(typedInto(dialog), 'typo')
    await user.click(within(dialog).getByRole('button', { name: text.detailDownload }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(common.errors.wrong_current_password)
    await user.click(within(dialog).getByRole('button', { name: common.back }))
    expect(within(dialog).getByRole('button', { name: text.detailRestore })).toBeInTheDocument()
  })

  it('renders the shared error state when the list fails to load, with a working retry', async () => {
    const fetchMock = stubFetch({ list: errorResponse })
    render(<Backup />)

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    const callsToList = () => fetchMock.mock.calls.filter((c) => requestURL(c[0] as RequestInfo | URL) === '/api/backups')
    expect(callsToList()).toHaveLength(1)

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: common.retry }))
    await waitFor(() => expect(callsToList()).toHaveLength(2))
  })

  it('hands Pulihkan off to the restore flow: the detail closes first, then the restore dialog opens', async () => {
    const fetchMock = stubFetch({ list: listOf([local()]) })

    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await rowButton('2026-09-30'))
    await user.click(within(await detailDialog()).getByRole('button', { name: text.detailRestore }))

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(`/api/restore/inspect-stored/${dailyName}`, expect.objectContaining({ method: 'POST' })),
    )
    // Past this point it is the identical confirm dialog RestoreDialog.test.tsx covers in depth.
    expect(
      within(await screen.findByRole('dialog', { name: copy.restoreConfirm.heading })).getByText(formatIsoDate('2026-09-30')),
    ).toBeInTheDocument()
    // Never a dialog over a dialog (ADR-032): the detail is gone.
    expect(screen.queryByRole('dialog', { name: text.detailTitle })).toBeNull()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })
})

describe('Settings backup card - order and status', () => {
  it('stacks Cadangkan sekarang, the status, the undo, the list, then Unduh cadangan and Pulihkan dari file', async () => {
    stubFetch({
      list: () =>
        jsonResponse({ ...listBody([], { name: 'x.zip', restored_at: '2026-12-01T06:42:00Z' }), last_backup_at: '2026-12-24T10:59:00Z' }),
    })
    render(<Backup />)
    const now = await screen.findByRole('button', { name: text.backupNow })
    const last = await screen.findByText(text.lastBackup(formatOffsiteTime('2026-12-24T10:59:00Z')))
    const undo = await screen.findByRole('button', { name: text.undoButton })
    const list = screen.getByText(text.autoHeading)
    const download = screen.getByRole('button', { name: text.download })
    const restore = screen.getByRole('button', { name: text.restoreLabel })
    const nodes = [now, last, undo, list, download, restore]
    nodes.slice(1).forEach((node, i) => expect(nodes[i].compareDocumentPosition(node) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy())
    expect(now).toHaveClass('bg-primary')
  })

  it('says there is no backup yet, and no off-site line without off-site storage', async () => {
    stubFetch({})
    render(<Backup />)
    expect(await screen.findByText(text.lastBackupNone)).toBeInTheDocument()
    expect(screen.queryByText(/^Di luar server: /)).toBeNull()
  })

  it('names the newest backup in the fund zone, and the off-site line beneath it', async () => {
    stubFetch({
      list: () => jsonResponse({ ...listBody([]), last_backup_at: '2026-12-24T10:59:00Z', offsite_state: 'set' }),
      offsite: () => jsonResponse({ status: 'ready' }),
      offsiteStatus: () => jsonResponse({ ...blankStatus, last_offsite_at: '2026-12-24T11:00:00Z' }),
    })
    render(<Backup />)
    const first = await screen.findByText('Cadangan terakhir: 24 Desember 2026 pukul 17.59 WIB')
    const second = await screen.findByText('Di luar server: 24 Desember 2026 pukul 18.00 WIB')
    expect(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })
})

describe('Settings backup card - off-site line', () => {
  const ready = () => jsonResponse({ status: 'ready' })
  const status = (over: Partial<OffsiteStatus>) => () => jsonResponse({ ...blankStatus, ...over })

  it('is hidden while off-site backups are not set up', async () => {
    const fetchMock = stubFetch({})
    render(<Backup />)
    await screen.findByText(text.empty)
    expect(screen.queryByText(/^Di luar server: /)).toBeNull()
    expect(fetchMock).not.toHaveBeenCalledWith('/api/offsite/status', undefined)
  })

  it('says nothing has been sent yet', async () => {
    stubFetch({ offsite: ready })
    render(<Backup />)
    expect(await screen.findByText(text.offsiteLastNone)).toBeInTheDocument()
  })

  it('names when the last one arrived, in the fund time zone', async () => {
    stubFetch({ offsite: ready, offsiteStatus: status({ last_offsite_at: '2026-12-01T06:42:00Z' }) })
    render(<Backup />)
    expect(await screen.findByText(text.offsiteLast(formatOffsiteTime('2026-12-01T06:42:00Z')))).toBeInTheDocument()
    expect(screen.getByText('Di luar server: 1 Desember 2026 pukul 13.42 WIB')).toBeInTheDocument()
  })

  it('names since when it has failed, with the category sentence, in the attention tone', async () => {
    stubFetch({
      offsite: ready,
      offsiteStatus: status({
        last_offsite_at: '2026-11-01T06:42:00Z',
        failure: { category: 'access_denied', since: '2026-12-01T06:42:00Z', at: '2026-12-02T06:42:00Z' },
      }),
    })
    render(<Backup />)
    const line = await screen.findByText(
      new RegExp(`^${text.offsiteFailing(formatOffsiteTime('2026-12-01T06:42:00Z')).replace('.', '\\.')}`),
    )
    expect(line).toHaveTextContent(copy.settings.offsite.categories.access_denied)
    expect(line).toHaveClass('text-attention-text')
    expect(screen.getByText(/^Di luar server: 1 November 2026/)).toBeInTheDocument()
  })

  it('reads the status again while a run is pending, and stops once it is not', async () => {
    let reads = 0
    stubFetch({
      offsite: ready,
      offsiteStatus: () => {
        reads++
        return jsonResponse(reads === 1 ? { ...blankStatus, pending: true } : { ...blankStatus, last_offsite_at: '2026-12-01T06:42:00Z' })
      },
    })
    render(<Backup />)
    expect(await screen.findByText(text.offsiteLastNone)).toBeInTheDocument()
    expect(await screen.findByText(/^Di luar server: 1 Desember/, undefined, { timeout: 3000 })).toBeInTheDocument()
    await new Promise((resolve) => setTimeout(resolve, 1300))
    expect(reads).toBe(2)
  })

  it('words a failed run as a run, not as a connection test', async () => {
    stubFetch({
      offsite: ready,
      offsiteStatus: status({ failure: { category: 'other', since: '2026-12-01T06:42:00Z', at: '2026-12-02T06:42:00Z' } }),
    })
    render(<Backup />)
    const line = await screen.findByText(/^Belum berhasil terkirim sejak/)
    expect(line).toHaveTextContent(copy.settings.offsite.runCategories.other)
    expect(line).not.toHaveTextContent(/Tes koneksi/)
  })
})

describe('Settings backup card - the bucket list', () => {
  const ready = () => jsonResponse({ status: 'ready' })
  // The server sends the plain dump name, once, at the highest key generation (ADR-057).
  const name = 'uruni-20260930-010000-utc-scheduled-fv1-aaaaaaaaaaaa.zip'
  // `date` is a fixture shorthand for the instant (taken_at), not a field of the wire.
  const item = ({ date = '2026-09-30', ...over }: Partial<OffsiteBackup> & { date?: string } = {}): OffsiteBackup => ({
    name,
    taken_at: atOf(date),
    kind: 'scheduled',
    size_bytes: 2048,
    current_passphrase: true,
    is_current_format: true,
    can_restore: true,
    ...over,
  })
  const list = (items: OffsiteBackup[]) => () => jsonResponse({ status: 'ready', items })
  const failure = (category?: string) => () =>
    jsonResponse({ error: { code: 'offsite_bucket_unreachable', message: 'x', ...(category && { category }) } }, 502)

  it('is hidden while off-site backups are not set up, and asks nothing of the bucket', async () => {
    const fetchMock = stubFetch({})
    render(<Backup />)
    await screen.findByText(text.empty)
    expect(screen.queryByText(text.offsiteListLoading)).toBeNull()
    expect(fetchMock).not.toHaveBeenCalledWith('/api/offsite/backups', undefined)
  })

  it('says it is loading, then that nothing is saved', async () => {
    const fetchMock = stubFetch({ offsite: ready })
    const real = fetchMock.getMockImplementation()!
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => (release = resolve))
    fetchMock.mockImplementation(async (input, init) => {
      if (requestURL(input) === '/api/offsite/backups') await held
      return real(input, init)
    })
    render(<Backup />)
    expect(await screen.findByText(text.offsiteListLoading)).toBeInTheDocument()
    release()
    expect(await screen.findByText(text.empty)).toBeInTheDocument()
    expect(screen.queryByText(text.offsiteListLoading)).toBeNull()
  })

  it('puts the status line above the one list, under one label', async () => {
    stubFetch({ offsite: ready, offsiteBackups: list([item()]) })
    render(<Backup />)
    const line = await screen.findByText(text.offsiteLastNone)
    expect(screen.getAllByText(text.offsiteLastNone)).toHaveLength(1)
    const card = (await screen.findByText(text.autoHeading)).closest('div.border-t') as HTMLElement
    expect(line.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(await within(card).findByText(shown('2026-09-30'))).toBeInTheDocument()
  })

  it('merges: a bucket object whose plain name matches a server dump adds no row, the others are "di luar server", newest first', async () => {
    const onServer = 'uruni-20260930-010000-utc-scheduled-fv1-aaaaaaaaaaaa.zip'
    stubFetch({
      offsite: ready,
      list: () =>
        jsonResponse(
          listBody([
            {
              name: onServer,
              taken_at: atOf('2026-09-30'),
              kind: 'scheduled',
              format_version: 1,
              is_current_format: true,
              can_restore: true,
              size_bytes: 1024,
              location: 'server_and_offsite',
            },
            {
              name: 'uruni-20260920-010000-utc-scheduled-fv1-eeeeeeeeeeee.zip',
              taken_at: atOf('2026-09-20'),
              kind: 'scheduled',
              format_version: 1,
              is_current_format: true,
              can_restore: true,
              size_bytes: 1024,
              location: 'server',
            },
          ]),
        ),
      offsiteBackups: list([
        item({ name: onServer }), // the same dump as onServer: one row, the server's
        item({
          name: 'uruni-20261001-010000-utc-manual-fv1-ffffffffffff.zip',
          date: '2026-10-01',
          kind: 'manual',
          current_passphrase: false,
        }),
        item({ name: 'uruni-20260925-010000-utc-scheduled-fv1-gggggggggggg.zip', date: '2026-09-25' }),
      ]),
    })
    render(<Backup />)

    await rowButton('2026-09-25')
    const rows = await screen.findAllByRole('listitem')
    expect(rows.map((r) => within(r).getByText(/^\d+ \w+ \d{4} pukul /).textContent)).toEqual(
      ['2026-10-01', '2026-09-30', '2026-09-25', '2026-09-20'].map(shown),
    )
    expect(within(rows[0]).getByText(text.rowMeta([text.kindManual, text.rowWhere.offsite]))).toBeInTheDocument()
    expect(within(rows[1]).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.server_and_offsite]))).toBeInTheDocument()
    expect(within(rows[2]).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.offsite]))).toBeInTheDocument()
    expect(within(rows[3]).getByText(text.rowMeta([text.kindScheduled, text.rowWhere.server]))).toBeInTheDocument()
  })

  it('opens a bucket-only row with Pulihkan where can_restore and no Unduh, and labels an older format', async () => {
    stubFetch({
      offsite: ready,
      offsiteBackups: list([
        item(),
        item({
          name: 'uruni-20260929-010000-utc-scheduled-fv0-hhhhhhhhhhhh.zip',
          date: '2026-09-29',
          can_restore: false,
          is_current_format: false,
        }),
      ]),
    })
    const user = userEvent.setup()
    render(<Backup />)

    await user.click(await rowButton('2026-09-30'))
    let dialog = await detailDialog()
    expect(within(dialog).getByText(text.detailStored).nextSibling).toHaveTextContent(text.detailWhere.offsite)
    expect(within(dialog).getByRole('button', { name: text.detailRestore })).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: text.detailDownload })).toBeNull()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const old = await rowButton('2026-09-29')
    expect(within(old).queryByText(new RegExp(text.olderFormat))).toBeNull()
    await user.click(old)
    dialog = await detailDialog()
    expect(within(dialog).getByText(text.detailVersion).nextSibling).toHaveTextContent(text.olderFormat)
    expect(within(dialog).queryByRole('button', { name: text.detailRestore })).toBeNull()
  })

  it('names why the list failed, and adds nothing for category other or an unknown one', async () => {
    stubFetch({ offsite: ready, offsiteBackups: failure('access_denied') })
    const { unmount } = render(<Backup />)
    const line = await screen.findByText(new RegExp(text.offsiteListFailed))
    expect(line).toHaveTextContent(`${text.offsiteListFailed} ${copy.settings.offsite.categories.access_denied}`)
    unmount()

    for (const category of ['other', 'tidak_dikenal', undefined]) {
      stubFetch({ offsite: ready, offsiteBackups: failure(category) })
      const view = render(<Backup />)
      const bare = await screen.findByText(new RegExp(text.offsiteListFailed))
      expect(bare.textContent?.trim()).toBe(text.offsiteListFailed)
      view.unmount()
    }
  })

  it('says the settings need attention, without asking the bucket', async () => {
    const fetchMock = stubFetch({ offsite: () => jsonResponse({ status: 'needs_attention' }) })
    render(<Backup />)
    expect(await screen.findByText(copy.common.errors.offsite_not_configured)).toBeInTheDocument()
    expect(fetchMock).not.toHaveBeenCalledWith('/api/offsite/backups', undefined)
  })

  it('restores from the bucket: passphrase step, a wrong one, the right one, then the preview', async () => {
    let calls = 0
    const bodies: (BodyInit | null | undefined)[] = []
    const fetchMock = stubFetch({
      offsite: ready,
      offsiteBackups: list([item()]),
      restoreInspectOffsite: (init) => {
        bodies.push(init?.body)
        calls++
        if (calls === 1) return jsonResponse({ error: { code: 'restore_passphrase_required', message: 'x' } }, 422)
        if (calls === 2) return jsonResponse({ error: { code: 'restore_wrong_passphrase', message: 'x' } }, 422)
        return jsonResponse(stagedPreview)
      },
    })
    const user = userEvent.setup()
    render(<Backup />)

    await user.click(await rowButton('2026-09-30'))
    await user.click(within(await detailDialog()).getByRole('button', { name: text.detailRestore }))
    expect(fetchMock).toHaveBeenCalledWith(
      `/api/restore/inspect-offsite/${encodeURIComponent(name)}`,
      expect.objectContaining({ method: 'POST' }),
    )
    expect(bodies[0]).toBeUndefined()

    const dialog = await screen.findByRole('dialog', { name: copy.restoreConfirm.heading })
    expect(within(dialog).getByText(text.passphraseHintBucket)).toBeInTheDocument()
    const field = within(dialog).getByLabelText(text.passphraseLabel)
    await waitFor(() => expect(field).toHaveFocus())

    await user.type(field, 'frasa-lama')
    await user.click(within(dialog).getByRole('button', { name: text.passphraseOpen }))
    expect(await within(dialog).findByText(copy.common.errors.restore_wrong_passphrase)).toBeInTheDocument()
    expect(within(dialog).getByLabelText(text.passphraseLabel)).toHaveValue('frasa-lama')
    expect(bodies[1]).toBe(JSON.stringify({ passphrase: 'frasa-lama' }))

    await user.click(within(dialog).getByRole('button', { name: text.passphraseOpen }))
    expect(await within(dialog).findByText(formatIsoDate('2026-09-30'))).toBeInTheDocument()
    expect(within(dialog).getByLabelText(copy.restoreConfirm.passwordLabel)).toBeInTheDocument()
    expect(within(dialog).queryByLabelText(text.passphraseLabel)).toBeNull()
  })
})

describe('Settings backup card - Cadangkan sekarang', () => {
  const ready = () => jsonResponse({ status: 'ready' })
  const manualName = 'uruni-20261001-120000-utc-manual-fv1-dddddddddddd.zip'
  const manualEntry = {
    name: manualName,
    taken_at: atOf('2026-10-01'),
    kind: 'manual',
    format_version: 1,
    is_current_format: true,
    can_restore: true,
    size_bytes: 4096,
    location: 'server',
  } satisfies StoredBackup
  const dailyEntry = {
    ...manualEntry,
    name: 'uruni-20261001-030000-utc-scheduled-fv1-eeeeeeeeeeee.zip',
    kind: 'scheduled',
  } satisfies StoredBackup
  const press = async () => userEvent.click(await screen.findByRole('button', { name: text.backupNow }))
  const calls = (fetchMock: ReturnType<typeof stubFetch>, path: string, method = 'GET') =>
    fetchMock.mock.calls.filter(([input, init]) => requestURL(input) === path && (init?.method ?? 'GET') === method)

  it('sits on the Cadangan card, beside the download, whether or not off-site is set up', async () => {
    stubFetch({})
    render(<Backup />)
    expect(await screen.findByRole('button', { name: text.backupNow })).toBeEnabled()
    expect(screen.getByRole('button', { name: text.download })).toBeInTheDocument()
  })

  it('without off-site, a 201 says a new backup was made, and lists it with the manual label', async () => {
    let made = false
    const fetchMock = stubFetch({
      createBackup: () => {
        made = true
        return jsonResponse(manualEntry, 201)
      },
      list: () => jsonResponse(listBody(made ? [manualEntry, dailyEntry] : [dailyEntry])),
    })
    render(<Backup />)
    await screen.findByText(new RegExp(text.kindScheduled))

    await press()

    expect(await screen.findByText(text.backupNowCreated)).toBeInTheDocument()
    expect(calls(fetchMock, '/api/backups', 'POST')).toHaveLength(1)
    const rows = await screen.findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText(new RegExp(text.kindManual))).toBeInTheDocument()
    // With no off-site, no result is waited for and the line is the POST's own answer.
    expect(screen.queryByText(text.backupNowRunning)).toBeNull()
  })

  it('without off-site, a 200 says nothing changed', async () => {
    stubFetch({ createBackup: () => jsonResponse(dailyEntry, 200), list: () => jsonResponse(listBody([dailyEntry])) })
    render(<Backup />)
    await press()
    expect(await screen.findByText(text.backupNowUnchanged)).toBeInTheDocument()
    expect(screen.queryByText(text.backupNowCreated)).toBeNull()
    expect(screen.getByRole('button', { name: text.backupNow })).toBeEnabled()
  })

  it('disables the button while the press waits for the scheduler', async () => {
    let answer: (r: Response) => void = () => {}
    const pending = new Promise<Response>((resolve) => (answer = resolve))
    const fetchMock = stubFetch({})
    const base = fetchMock.getMockImplementation()!
    fetchMock.mockImplementation((input, init) =>
      requestURL(input) === '/api/backups' && init?.method === 'POST' ? pending : base(input, init),
    )
    render(<Backup />)
    await press()
    expect(screen.getByRole('button', { name: text.backupNow })).toBeDisabled()
    answer(jsonResponse(dailyEntry, 200))
    expect(await screen.findByText(text.backupNowUnchanged)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.backupNow })).toBeEnabled()
  })

  it('is open in the demo: the press is allowed there', async () => {
    stubFetch({ createBackup: () => jsonResponse(manualEntry, 201), list: () => jsonResponse(listBody([manualEntry])) })
    render(
      <DemoMode.Provider value={true}>
        <Backup />
      </DemoMode.Provider>,
    )
    expect(await screen.findByRole('button', { name: text.backupNow })).toBeEnabled()
    await press()
    expect(await screen.findByText(text.backupNowCreated)).toBeInTheDocument()
  })

  it('a dump that could not be written shows the shared error state with the code copy, and a retry', async () => {
    let attempts = 0
    stubFetch({
      createBackup: () => {
        attempts++
        return attempts === 1 ? jsonResponse({ error: { code: 'backup_write_failed', message: 'x' } }, 500) : jsonResponse(manualEntry, 201)
      },
    })
    render(<Backup />)
    await press()
    expect(await screen.findByText(common.errors.backup_write_failed)).toBeInTheDocument()
    expect(screen.queryByText(text.backupNowCreated)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: common.retry }))
    expect(await screen.findByText(text.backupNowCreated)).toBeInTheDocument()
  })

  describe('with off-site storage set up', () => {
    /** The status as the press leaves it: pending for `pendingReads` reads, then `after`. */
    function scripted(pendingReads: number, after: Partial<OffsiteStatus>) {
      const state = { pressed: false, reads: 0 }
      return {
        state,
        status: () => {
          if (!state.pressed) return jsonResponse(blankStatus)
          state.reads++
          return jsonResponse(state.reads <= pendingReads ? { ...blankStatus, pending: true } : { ...blankStatus, ...after })
        },
      }
    }

    it.each([
      ['uploaded_fresh', text.backupNowUploadedFresh],
      ['uploaded_existing', text.backupNowUploadedExisting],
      ['nothing_new', text.backupNowNothingNew],
    ] as const)(
      'waits for pending to clear, then shows %s from the status',
      async (result, words) => {
        const s = scripted(2, { button: { result, at: '2026-12-01T02:00:00Z' } })
        const fetchMock = stubFetch({
          offsite: ready,
          offsiteStatus: s.status,
          createBackup: () => {
            s.state.pressed = true
            return jsonResponse(manualEntry, 201)
          },
        })
        render(<Backup />)
        await press()

        expect(await screen.findByText(text.backupNowRunning)).toBeInTheDocument()
        expect(screen.getByRole('button', { name: text.backupNow })).toBeDisabled()
        expect(await screen.findByText(words, undefined, { timeout: 6000 })).toBeInTheDocument()
        expect(screen.queryByText(text.backupNowRunning)).toBeNull()
        // The POST's own answer is not shown in its place, and no status was read before it
        // as a baseline: the first status read of the press is after the POST.
        expect(screen.queryByText(text.backupNowCreated)).toBeNull()
        const order = fetchMock.mock.calls.map(([input, init]) => `${init?.method ?? 'GET'} ${requestURL(input)}`)
        expect(order.indexOf('POST /api/backups')).toBeGreaterThan(-1)
        expect(screen.getByRole('button', { name: text.backupNow })).toBeEnabled()
      },
      15000,
    )

    it('a result that is already there when the press is answered is shown at once', async () => {
      const s = scripted(0, { button: { result: 'uploaded_fresh', at: '2026-12-01T02:00:00Z' } })
      stubFetch({
        offsite: ready,
        offsiteStatus: s.status,
        createBackup: () => {
          s.state.pressed = true
          return jsonResponse(manualEntry, 201)
        },
      })
      render(<Backup />)
      await press()
      expect(await screen.findByText(text.backupNowUploadedFresh)).toBeInTheDocument()
      expect(screen.queryByText(text.backupNowRunning)).toBeNull()
    })

    it('a failed run says so, names the category and promises a retry', async () => {
      const s = scripted(1, { button: { result: 'failed', category: 'access_denied', at: '2026-12-01T02:00:00Z' } })
      stubFetch({
        offsite: ready,
        offsiteStatus: s.status,
        createBackup: () => {
          s.state.pressed = true
          return jsonResponse(manualEntry, 201)
        },
      })
      render(<Backup />)
      await press()
      const alert = await screen.findByRole('alert', undefined, { timeout: 5000 })
      expect(alert).toHaveTextContent(`${text.backupNowFailed} ${copy.settings.offsite.categories.access_denied} ${text.backupNowRetry}`)
    }, 15000)

    it('a failed run uses its own wording where the test sentence would mislead', async () => {
      const s = scripted(0, { button: { result: 'failed', category: 'not_found', at: '2026-12-01T02:00:00Z' } })
      stubFetch({
        offsite: ready,
        offsiteStatus: s.status,
        createBackup: () => {
          s.state.pressed = true
          return jsonResponse(manualEntry, 201)
        },
      })
      render(<Backup />)
      await press()
      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent(copy.settings.offsite.runCategories.not_found)
    })

    // The press's own line falls back to its answer; the off-site lines, which also read the status,
    // say the read failed rather than vanish (#1067).
    it('falls back to the press answer when the status cannot be read, the press itself raising no error', async () => {
      const fetchMock = stubFetch({
        offsite: ready,
        createBackup: () => jsonResponse(manualEntry, 201),
      })
      const base = fetchMock.getMockImplementation()!
      let pressed = false
      fetchMock.mockImplementation((input, init) => {
        if (init?.method === 'POST') pressed = true
        if (pressed && requestURL(input) === '/api/offsite/status') return Promise.reject(new TypeError('network down'))
        return base(input, init)
      })
      render(<Backup />)
      await press()
      expect(await screen.findByText(text.backupNowCreated)).toBeInTheDocument()
      const alerts = await screen.findAllByRole('alert')
      expect(alerts).toHaveLength(1)
      expect(alerts[0]).toHaveTextContent(text.offsiteReadFailed)
    })
  })
})

describe('Settings backup card - the manual kind in the bucket list', () => {
  it('labels a manual dump in the bucket as manual', async () => {
    stubFetch({
      offsite: () => jsonResponse({ status: 'ready' }),
      offsiteBackups: () =>
        jsonResponse({
          status: 'ready',
          items: [
            {
              name: 'uruni-20261001-120000-utc-manual-fv1-dddddddddddd.zip',
              taken_at: atOf('2026-10-01'),
              kind: 'manual',
              size_bytes: 2048,
              current_passphrase: true,
              is_current_format: true,
              can_restore: true,
            },
          ] satisfies OffsiteBackup[],
        }),
    })
    render(<Backup />)
    expect(await screen.findByText(new RegExp(text.kindManual))).toBeInTheDocument()
  })
})

describe('Settings backup card - Kembalikan data sebelumnya', () => {
  const undo: UndoOffer = { name: 'uruni-20261224-010203-utc-pre-restore-fv1-bbbbbbbbbbbb.zip', restored_at: '2026-12-24T01:02:03Z' }
  const withUndo = () => jsonResponse(listBody([], undo))

  it('shows no button when the server offers no undo', async () => {
    stubFetch({ list: emptyListResponse })
    render(<Backup />)
    await screen.findByText(text.empty)
    expect(screen.queryByRole('button', { name: text.undoButton })).toBeNull()
  })

  it('shows one button while an undo is offered, and never the word batalkan', async () => {
    stubFetch({ list: withUndo })
    render(<Backup />)
    expect(await screen.findByRole('button', { name: text.undoButton })).toBeInTheDocument()
    expect(text.undoButton.toLowerCase()).not.toContain('batalkan')
    expect(text.undoHeading.toLowerCase()).not.toContain('batalkan')
  })

  it('opens a small confirm naming the restore day, and sends nothing until the password is typed', async () => {
    const fetchMock = stubFetch({ list: withUndo })
    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))

    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    expect(within(dialog).getByText(text.undoBody(formatOffsiteTime(undo.restored_at)))).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: text.undoConfirm })).toBeDisabled()
    expect(fetchMock).not.toHaveBeenCalledWith('/api/restore/undo', expect.anything())
  })

  it('restores with the password, then reloads like any restore', async () => {
    const fetchMock = stubFetch({ list: withUndo })
    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/restore/undo',
        expect.objectContaining({ method: 'POST', body: JSON.stringify({ name: undo.name, current_password: 'correct-horse-battery' }) }),
      ),
    )
    await waitFor(() => expect(reloadMock).toHaveBeenCalled())
  })

  it('says the outcome is not known when the answer is lost, and reloads on closing', async () => {
    stubFetch({
      list: withUndo,
      undo: () => {
        throw new TypeError('connection lost')
      },
    })
    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))

    expect(await within(dialog).findByText(copy.restoreConfirm.outcomeUnknown)).toBeInTheDocument()
    expect(reloadMock).not.toHaveBeenCalled()
    await user.click(within(dialog).getAllByRole('button', { name: common.close })[0])
    expect(reloadMock).toHaveBeenCalled()
  })

  // #1065: the page was left before the undo's answer was lost.
  it('reloads with a notice when the undo answer is lost after the card has gone', async () => {
    let lose: () => void = () => {}
    const fetchMock = stubFetch({
      list: withUndo,
      undo: () =>
        new Promise<Response>((_, reject) => {
          lose = () => reject(new TypeError('connection lost'))
        }),
    })
    window.sessionStorage.clear()
    const user = userEvent.setup()
    const { unmount } = render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/restore/undo', expect.anything()))
    unmount()
    lose()

    await waitFor(() => expect(reloadMock).toHaveBeenCalled())
    expect(window.sessionStorage.getItem('uruni.reloadNotice')).toBe('undo_outcome_unknown')
  })

  it('says a wrong password in the dialog without reloading', async () => {
    stubFetch({
      list: withUndo,
      undo: () => jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403),
    })
    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    await user.type(typedInto(dialog), 'typo')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(common.errors.wrong_current_password)
    expect(reloadMock).not.toHaveBeenCalled()
  })

  /** Presses the undo of `undo`, which the server refuses, while the list then answers `after`. */
  async function refusedUndo(after: () => Response) {
    let refused = false
    const fetchMock = stubFetch({
      list: () => (refused ? after() : withUndo()),
      undo: () => {
        refused = true
        return jsonResponse({ error: { code: 'restore_undo_unavailable', message: 'gone' } }, 410)
      },
    })
    const user = userEvent.setup()
    render(<Backup />)
    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByRole('alert')).toHaveTextContent(common.errors.restore_undo_unavailable)
    expect(reloadMock).not.toHaveBeenCalled()
    return { fetchMock, user }
  }

  it('closes the dialog, says why and drops the button when no offer holds any more', async () => {
    await refusedUndo(emptyListResponse)
    await waitFor(() => expect(screen.queryByRole('button', { name: text.undoButton })).toBeNull())
    expect(screen.getByRole('alert')).toHaveTextContent(common.errors.restore_undo_unavailable)
  })

  it('shows the offer that holds now after a refusal, and undoes that one by its name', async () => {
    const newer: UndoOffer = { name: 'uruni-20261225-010203-utc-pre-restore-fv1-cccccccccccc.zip', restored_at: '2026-12-25T01:02:03Z' }
    const { fetchMock, user } = await refusedUndo(() => jsonResponse(listBody([], newer)))

    await user.click(await screen.findByRole('button', { name: text.undoButton }))
    const dialog = await screen.findByRole('dialog', { name: text.undoHeading })
    expect(await within(dialog).findByText(text.undoBody(formatOffsiteTime(newer.restored_at)))).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
    await user.type(typedInto(dialog), 'correct-horse-battery')
    await user.click(within(dialog).getByRole('button', { name: text.undoConfirm }))
    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/restore/undo',
        expect.objectContaining({ body: JSON.stringify({ name: newer.name, current_password: 'correct-horse-battery' }) }),
      ),
    )
  })
})

describe('Settings backup card: the backup passphrase', () => {
  const pass = copy.settings.backup.passphrase
  const rowButton = () => screen.findByRole('button', { name: `${pass.setVerb} ${pass.rowLabel} ${pass.rowNotSet}` })

  /** A server in miniature: one passphrase, set or not, as GET answers it and a PUT or a clear changes it. */
  function server(initial: boolean, onWrite?: (method: string, body: Record<string, unknown> | null) => Response | undefined) {
    let isSet = initial
    const calls: { method: string; body: Record<string, unknown> | null }[] = []
    const passphrase = (method: string, body: Record<string, unknown> | null) => {
      if (method === 'GET') return jsonResponse({ set: isSet, key_generation: isSet ? 1 : 0 })
      calls.push({ method, body })
      const answer = onWrite?.(method, body)
      if (answer) return answer
      isSet = method === 'PUT'
      return method === 'PUT' ? jsonResponse({ set: true, key_generation: 1 }) : new Response(null, { status: 204 })
    }
    return { passphrase, calls }
  }

  function renderCard(demo = false) {
    return render(
      <DemoMode.Provider value={demo}>
        <ToastProvider>
          <Backup />
        </ToastProvider>
      </DemoMode.Provider>,
    )
  }

  async function fillAndSave(user: ReturnType<typeof userEvent.setup>, dialog: HTMLElement, repeat = 'frasa-yang-panjang') {
    await user.type(within(dialog).getByLabelText(pass.label), 'frasa-yang-panjang')
    await user.type(within(dialog).getByLabelText(pass.repeatLabel), repeat)
    await user.type(within(dialog).getByLabelText(text.passwordLabel), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: pass.save }))
  }

  it('has a row after the status lines, before the list, saying whether one is set', async () => {
    const { passphrase } = server(false)
    stubFetch({ passphrase })
    renderCard()
    const row = await rowButton()
    const lastLine = await screen.findByText(text.lastBackupNone)
    const listHeading = screen.getByText(text.autoHeading)
    expect(lastLine.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(row.compareDocumentPosition(listHeading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('says Sudah diatur when one is set', async () => {
    stubFetch({ passphrase: server(true).passphrase })
    renderCard()
    expect(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` })).toBeInTheDocument()
  })

  // #1067: a failed read never looks like "Belum diatur".
  it("says the read failed in the row's place, and Coba lagi reads it again", async () => {
    let fail = true
    stubFetch({ passphrase: (method) => (fail || method !== 'GET' ? errorResponse() : jsonResponse({ set: true, key_generation: 1 })) })
    const user = userEvent.setup()
    renderCard()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(pass.readFailed)
    expect(screen.queryByText(pass.rowNotSet)).toBeNull()

    fail = false
    await user.click(within(alert).getByRole('button', { name: copy.common.retry }))
    expect(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` })).toBeInTheDocument()
    expect(screen.queryByText(pass.readFailed)).toBeNull()
  })

  it('sets one: the dialog, the mismatch check, the save and the row after', async () => {
    const { passphrase, calls } = server(false)
    stubFetch({ passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await rowButton())

    const dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    expect(within(dialog).getByText(pass.body)).toBeInTheDocument()
    expect(within(dialog).getByText(pass.hint)).toBeInTheDocument()
    expect(within(dialog).queryByText(pass.changeNote)).toBeNull()
    expect(within(dialog).queryByRole('button', { name: pass.clear })).toBeNull()
    expect(within(dialog).getByRole('button', { name: pass.save })).toBeDisabled()

    // Two different phrases are refused before anything is sent.
    await fillAndSave(user, dialog, 'lain')
    expect(await within(dialog).findByText(pass.mismatch)).toBeInTheDocument()
    expect(calls).toHaveLength(0)

    await user.clear(within(dialog).getByLabelText(pass.repeatLabel))
    await user.type(within(dialog).getByLabelText(pass.repeatLabel), 'frasa-yang-panjang')
    await user.click(within(dialog).getByRole('button', { name: pass.save }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'PUT', body: { passphrase: 'frasa-yang-panjang', current_password: 'kata-sandi-saya' } })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByText(pass.saved)).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` })).toBeInTheDocument()
  })

  it('changes it: another title, the change note, and a way to clear', async () => {
    stubFetch({ passphrase: server(true).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` }))
    const dialog = await screen.findByRole('dialog', { name: pass.changeTitle })
    expect(within(dialog).getByText(pass.body)).toBeInTheDocument()
    expect(within(dialog).getByText(pass.changeNote)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: pass.clear })).toBeEnabled()
  })

  it('words a refused passphrase by the rule and keeps what was typed', async () => {
    const invalid = jsonResponse({ error: { code: 'invalid_argument', field: 'passphrase', message: 'x' } }, 400)
    stubFetch({ passphrase: server(false, () => invalid).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await rowButton())
    const dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    await fillAndSave(user, dialog)
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(pass.fieldError)
    expect(within(dialog).getByLabelText(pass.label)).toHaveValue('frasa-yang-panjang')
  })

  it('says a wrong password in the dialog', async () => {
    const wrong = jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403)
    stubFetch({ passphrase: server(false, () => wrong).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await rowButton())
    const dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    await fillAndSave(user, dialog)
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(common.errors.wrong_current_password)
  })

  it('clears it in a step of the same dialog, asking the password, and the row follows', async () => {
    const { passphrase, calls } = server(true)
    stubFetch({ passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` }))
    await user.click(await screen.findByRole('button', { name: pass.clear }))

    // The same dialog, not a second one over it.
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    const dialog = await screen.findByRole('dialog', { name: pass.clearTitle })
    expect(within(dialog).getByText(pass.clearBody)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: pass.clearConfirm })).toBeDisabled()
    expect(calls).toHaveLength(0)

    await user.type(typedInto(dialog), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: pass.clearConfirm }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('POST')
    expect(calls[0].body).toEqual({ current_password: 'kata-sandi-saya' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByText(pass.cleared)).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: `${pass.setVerb} ${pass.rowLabel} ${pass.rowNotSet}` })).toBeInTheDocument()
  })

  it('goes back from the clear step to the form', async () => {
    stubFetch({ passphrase: server(true).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` }))
    await user.click(await screen.findByRole('button', { name: pass.clear }))
    await user.click(await screen.findByRole('button', { name: common.back }))
    expect(await screen.findByRole('dialog', { name: pass.changeTitle })).toBeInTheDocument()
  })

  it.each([
    ['backup_passphrase_used_by_offsite', common.errors.backup_passphrase_used_by_offsite],
    ['backup_passphrase_used_by_mail', common.errors.backup_passphrase_used_by_mail],
  ])('says why a clear is refused with %s, and stays', async (code, sentence) => {
    const refused = jsonResponse({ error: { code, message: 'no' } }, 409)
    stubFetch({ passphrase: server(true, () => refused).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` }))
    await user.click(await screen.findByRole('button', { name: pass.clear }))
    const dialog = await screen.findByRole('dialog', { name: pass.clearTitle })
    await user.type(typedInto(dialog), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: pass.clearConfirm }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(sentence)
    expect(screen.getByRole('dialog', { name: pass.clearTitle })).toBeInTheDocument()
  })

  it('in the demo the dialog says it is locked and cannot save or clear', async () => {
    stubFetch({ passphrase: server(true).passphrase })
    const user = userEvent.setup()
    renderCard(true)
    await user.click(await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` }))
    const dialog = await screen.findByRole('dialog', { name: pass.changeTitle })
    expect(within(dialog).getByText(common.errors.demo_offsite_locked)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: pass.save })).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: pass.clear })).toBeDisabled()
  })

  it('starts each opening empty', async () => {
    stubFetch({ passphrase: server(false).passphrase })
    const user = userEvent.setup()
    renderCard()
    await user.click(await rowButton())
    let dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    await user.type(within(dialog).getByLabelText(pass.label), 'frasa-yang-panjang')
    await user.click(within(dialog).getByRole('button', { name: common.close }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await user.click(await rowButton())
    dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    expect(within(dialog).getByLabelText(pass.label)).toHaveValue('')
  })
})

// #1067: a failed read of the off-site settings never looks like "not set up".
describe('Settings backup card - a failed off-site read', () => {
  it("says it in the status lines' place, and Coba lagi reads it again", async () => {
    let fail = true
    stubFetch({
      offsite: () => (fail ? errorResponse() : jsonResponse({ status: 'ready' })),
      offsiteStatus: () => jsonResponse({ running: false, pending: false, last_offsite_at: '2026-12-28T01:00:00Z' }),
    })
    const user = userEvent.setup()
    render(<Backup />)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(text.offsiteReadFailed)

    fail = false
    await user.click(within(alert).getByRole('button', { name: copy.common.retry }))
    expect(await screen.findByText(/^Di luar server: \d/)).toBeInTheDocument()
    expect(screen.queryByText(text.offsiteReadFailed)).toBeNull()
  })

  it('says it too when the status read fails after the settings were read', async () => {
    stubFetch({ offsite: () => jsonResponse({ status: 'ready' }), offsiteStatus: () => errorResponse() })
    render(<Backup />)
    expect(await screen.findByRole('alert')).toHaveTextContent(text.offsiteReadFailed)
  })
})
