import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, useSearchParams } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'

import RecordTransaction from '@/screens/RecordTransaction'
import { pickDate } from '@/test/datePicker'
import { chooseOption, selectOptionNames, selectedOptionName } from '@/test/select'
import { copy } from '@/copy/id'
import { formatIDR } from '@/lib/money'
import { formatIsoDate, todayISODate } from '@/lib/dates'
import type { Balances } from '@/lib/balances'
import type { Purpose } from '@/lib/purposes'
import type { ReceiptUploadResult } from '@/lib/receipts'
import type { Reimbursement } from '@/lib/reimbursements'
import type { Account } from '@/lib/accounts'
import type { Member } from '@/lib/members'
import type { Transaction } from '@/lib/transactions'
import type { Transfer } from '@/lib/transfers'

const text = copy.record

afterEach(() => {
  vi.unstubAllGlobals()
  window.localStorage.clear()
})

const accounts = [
  { id: 1, kind: 'cash', name: 'Tunai', inactive_on: null, created_at: 1 },
  { id: 2, kind: 'bank', name: 'Bank lama', inactive_on: '2026-01-01', created_at: 1 },
  { id: 3, kind: 'bank', name: 'Bank Uji Coba', inactive_on: null, created_at: 1 },
] satisfies Account[]

const purposes = [
  { id: 10, kind: 'pass_through', name: 'Seragam', created_at: 1 },
  { id: 11, kind: 'main', name: 'Kas utama', created_at: 1 },
  { id: 12, kind: 'incidental', name: 'Halal bihalal RT', created_at: 1 },
] satisfies Purpose[]

const postedTransaction = {
  id: 1,
  account_id: 1,
  purpose_id: 11,
  direction: 'out',
  amount: 50000,
  occurred_on: '2026-09-02',
  kind: 'normal',
  member_id: null,
  dues_period: null,
  reimbursement_id: null,
  transfer_id: null,
  reverses_transaction_id: null,
  note: null,
  created_at: 1,
} satisfies Transaction

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

/** Routes a stubbed fetch by method + path substring, recording every call
 * so a test can assert on the body a specific route was called with. */
function routedFetch(handlers: { match: (method: string, url: string) => boolean; handle: () => Promise<Response> }[]) {
  return vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = (init?.method ?? 'GET').toUpperCase()
    const handler = handlers.find((h) => h.match(method, url))
    if (handler) return handler.handle()
    // The "Dari siapa?" picker's roster (ADR-034) - fetched with the rest of
    // the form's data on every mount, so a test not about that field gets an
    // empty roster.
    if (method === 'GET' && url.includes('/api/members')) return Promise.resolve(jsonResponse({ members: [], next_cursor: null }))
    return Promise.reject(new Error(`unstubbed fetch: ${method} ${url}`))
  })
}

/** Purpose balances, which the form fetches so the Titipan warning can answer
 * as she types. Seragam holds 30.000 of somebody else's money; an out
 * larger than that is the mis-tag the warning is about. */
function balancesWith(passThroughBalance: number, tunaiBalance = 1_000_000, bankBalance = 250_000): Balances {
  return {
    fund_total: 1_000_000,
    owed_to_members: 0,
    month: { in: 0, out: 0 },
    accounts: [
      { id: 1, kind: 'cash', name: 'Tunai', balance: tunaiBalance },
      { id: 3, kind: 'bank', name: 'Bank Uji Coba', balance: bankBalance },
    ],
    purposes: [
      { id: 10, kind: 'pass_through', name: 'Seragam', balance: passThroughBalance },
      { id: 11, kind: 'main', name: 'Kas utama', balance: 1_000_000 },
      { id: 12, kind: 'incidental', name: 'Halal bihalal RT', balance: 0 },
    ],
  }
}

function stubFormLoad(passThroughBalance = 30_000, fundAccounts: Account[] = accounts, fundPurposes: Purpose[] = purposes) {
  return routedFetch([
    { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(fundAccounts)) },
    {
      match: (m, u) => m === 'GET' && u.includes('/api/balances'),
      handle: () => Promise.resolve(jsonResponse(balancesWith(passThroughBalance))),
    },
    { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(fundPurposes)) },
  ])
}

/** Picks a location, and Kas utama when the form shows a Pos field, once the
 * form has loaded. Both start blank when there is more than one choice
 * (lib/accountDefault.ts), so a test that saves names them, as she has to; a
 * test about a particular pos picks it after this. */
async function pickLocationAndPos(option = 'Tunai', label: string = text.locationLabel) {
  await screen.findByRole('combobox', { name: label })
  await chooseOption(label, option)
  if (screen.queryByRole('combobox', { name: text.purposeLabel })) await chooseOption(text.purposeLabel, 'Kas utama')
}

describe('RecordTransaction', () => {
  // ADR-031: the picker asks for selectable=true so it never offers a closed
  // envelope's purpose - PostTransaction would refuse posting to one anyway.
  it('requests only selectable purposes for the picker', async () => {
    const fetchMock = stubFormLoad()
    vi.stubGlobal('fetch', fetchMock)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await screen.findByRole('combobox', { name: text.purposeLabel })

    const purposeCall = fetchMock.mock.calls.find(([input]) => {
      const url = typeof input === 'string' ? input : input.toString()
      return url.includes('/api/purposes')
    })
    expect(purposeCall?.[0]).toContain('selectable=true')
  })

  // The themed Select shows the chosen item's name, not its id, so these
  // assert on what she sees in the closed field.
  // No guess at the pos either: Kas Utama was the default until a real
  // treasurer asked that nothing be chosen for her but the only choice.
  it('starts the pos blank when the fund has more than one, and picks it when Kas Utama is the only one', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    const { unmount } = render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await screen.findByRole('combobox', { name: text.purposeLabel })
    expect(selectedOptionName(text.purposeLabel)).toBe(copy.common.purposePlaceholder)
    unmount()

    vi.stubGlobal('fetch', stubFormLoad(undefined, accounts, [purposes[1]]))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(selectedOptionName(text.purposeLabel)).toBe('Kas utama'))
  })

  it('seeds the purpose from initialPurposeId, so M6.19 can reuse this form for an envelope', async () => {
    // The incidentals screen navigates here as /record?purpose=12 rather than
    // carrying a second copy of these fields.
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} initialPurposeId={12} />)

    await waitFor(() => expect(selectedOptionName(text.purposeLabel)).toBe('Halal bihalal RT'))
  })

  it('starts the pos blank when initialPurposeId names one the fund no longer has', async () => {
    // A stale link would otherwise leave the picker on an id nothing matches,
    // and the form unsubmittable for no visible reason.
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} initialPurposeId={999} />)

    await screen.findByRole('combobox', { name: text.purposeLabel })
    expect(selectedOptionName(text.purposeLabel)).toBe(copy.common.purposePlaceholder)
  })

  // She names where the money is, each time: a pre-filled last-used location
  // once let a bank deposit be saved as cash (lib/accountDefault.ts).
  it('starts the location blank with two active ones, and offers only the active ones', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await userEvent.type(await screen.findByLabelText(text.amountLabel), '1000')
    expect(screen.getByRole('combobox', { name: text.locationLabel })).toHaveTextContent(copy.common.locationPlaceholder)
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()
    expect(await selectOptionNames(text.locationLabel)).toEqual(['Tunai', 'Bank Uji Coba'])
  })

  it('picks the location by itself when the fund has only one active one', async () => {
    vi.stubGlobal('fetch', stubFormLoad(undefined, [accounts[0], accounts[1]]))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await waitFor(() => expect(selectedOptionName(text.locationLabel)).toBe('Tunai'))
  })

  it('defaults the date to today', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    // DateField shows the date the way the app writes it, not the wire value a
    // native input held.
    expect(await screen.findByLabelText(text.dateLabel)).toHaveTextContent(formatIsoDate(todayISODate()))
  })

  it('posts the plain integer amount typed to the location chosen, and calls onRecorded', async () => {
    const fetchMock = routedFetch([
      { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
      { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
      { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
      {
        match: (m, u) => m === 'POST' && u.includes('/api/transactions'),
        handle: () => Promise.resolve(jsonResponse(postedTransaction, 201)),
      },
    ])
    vi.stubGlobal('fetch', fetchMock)

    const onRecorded = vi.fn()
    render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await pickLocationAndPos()
    await userEvent.type(screen.getByLabelText(text.amountLabel), '50000')
    await userEvent.click(screen.getByRole('button', { name: text.submit }))

    // No photo picked, so photoFailed is false - see the doc comment on
    // onRecorded's second argument.
    await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('out', false))

    const postCall = fetchMock.mock.calls.find(([input]) => (input as string).toString().includes('/api/transactions'))
    expect(postCall).toBeDefined()
    const body = JSON.parse((postCall![1] as RequestInit).body as string) as Record<string, unknown>
    expect(body).toMatchObject({
      account_id: 1,
      purpose_id: 11,
      direction: 'out',
      amount: 50000,
      is_adjustment: false,
    })
    expect(typeof body.amount).toBe('number')
    // Nothing is remembered for the next form.
    expect(window.localStorage.length).toBe(0)
  })

  // Installed to a home screen there is no browser back button (ADR-008's
  // display: standalone), so leaving without recording has to be possible from
  // inside the form.
  it('leaves without posting anything when cancelled', async () => {
    const onCancel = vi.fn()
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={onCancel} onDuesRecorded={vi.fn()} />)

    await userEvent.click(await screen.findByRole('button', { name: copy.common.back }))
    expect(onCancel).toHaveBeenCalledTimes(1)
  })

  // Iuran is the toggle's fourth item - a dues payment moves money, so Catat
  // records it (ADR-032). Choosing it swaps in the dues form under its heading;
  // choosing a direction again brings the transaction form back as she left it.
  it('swaps to the dues payment form under Iuran, and back', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await userEvent.type(await screen.findByLabelText(text.amountLabel), '5000')
    await userEvent.click(screen.getByRole('button', { name: text.directionDues }))
    expect(screen.getByRole('heading', { name: copy.dues.payment.heading })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.directionDues })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByLabelText(text.amountLabel)).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: text.directionOut }))
    expect(screen.getByRole('heading', { name: text.headingOut })).toBeInTheDocument()
    expect(screen.getByLabelText(text.amountLabel)).toHaveValue(formatIDR(5_000))
  })

  // The h1 follows what is being recorded, switching as the kind does.
  it('titles the page for the kind being recorded, switching with it', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const h1 = async (name: string) => expect(await screen.findByRole('heading', { level: 1, name })).toBeInTheDocument()

    await h1(text.headingOut)
    await userEvent.click(screen.getByRole('button', { name: text.directionIn }))
    await h1(text.headingIn)
    await chooseOption(text.purposeLabel, 'Halal bihalal RT')
    await h1(text.headingDonation)
    await userEvent.click(screen.getByRole('button', { name: text.directionTransfer }))
    await h1(text.directionTransfer)
    await userEvent.click(screen.getByRole('button', { name: text.directionPurpose }))
    await h1(text.directionPurpose)
    await userEvent.click(screen.getByRole('button', { name: text.directionDues }))
    await h1(copy.dues.payment.heading)
    await userEvent.click(screen.getByRole('button', { name: text.directionOut }))
    await h1(text.headingOut)
  })

  it('keeps the submit button disabled until an amount is entered', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)

    await pickLocationAndPos()
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()

    await userEvent.type(screen.getByLabelText(text.amountLabel), '1000')
    expect(screen.getByRole('button', { name: text.submit })).not.toBeDisabled()
  })
})

describe('RecordTransaction: the Titipan warning (#266)', () => {
  // Paying the parent body is two different things in one shape (PRD section
  // 7.6). The warning fires on the one that is wrong and stays silent on the
  // right one, which is possible because a genuine forward can never take a
  // titipan below zero - the fund collected the money before forwarding it.
  async function fillOut(amount: string, purposeName: string) {
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(text.amountLabel), amount)
    await chooseOption(text.purposeLabel, purposeName)
    return user
  }

  it('warns when an out tagged to a titipan would take it below zero, naming Kas Utama', async () => {
    vi.stubGlobal('fetch', stubFormLoad(30_000))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    await fillOut('50000', 'Seragam')

    expect(await screen.findByText(text.passThroughNegativeHint('Seragam'))).toBeInTheDocument()
  })

  it('stays silent on a forward the titipan actually holds the money for', async () => {
    vi.stubGlobal('fetch', stubFormLoad(80_000))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    await fillOut('50000', 'Seragam')

    expect(screen.queryByText(text.passThroughNegativeHint('Seragam'))).not.toBeInTheDocument()
  })

  it('stays silent on money coming in, whatever the titipan holds', async () => {
    vi.stubGlobal('fetch', stubFormLoad(0))
    const user = userEvent.setup()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    await user.click(screen.getByRole('button', { name: text.directionIn }))
    await fillOut('50000', 'Seragam')

    expect(screen.queryByText(text.passThroughNegativeHint('Seragam'))).not.toBeInTheDocument()
  })

  it('stays silent for Kas Utama and for an amplop, which may go negative on their own terms', async () => {
    // ADR-031 blessed an incidental's shortfall; nothing here second-guesses
    // the fund's routine money either.
    vi.stubGlobal('fetch', stubFormLoad(0))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    await fillOut('5000000', 'Halal bihalal RT')

    expect(screen.queryByText(text.passThroughNegativeHint('Seragam'))).not.toBeInTheDocument()
    expect(screen.queryByText(text.passThroughNegativeHint('Halal bihalal RT'))).not.toBeInTheDocument()
  })

  it('warns without blocking - she may mean it, and #276 makes it correctable either way', async () => {
    vi.stubGlobal('fetch', stubFormLoad(0))
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await pickLocationAndPos()

    await fillOut('50000', 'Seragam')

    await screen.findByText(text.passThroughNegativeHint('Seragam'))
    expect(screen.getByRole('button', { name: text.submit })).toBeEnabled()
  })
})

describe('RecordTransaction: Pindah lokasi (#235)', () => {
  // A location transfer is how cash deposited at the bank gets recorded;
  // without it the per-location split - the reason balances are tracked per
  // location (PRD section 6) - drifts from reality.
  function stubTransferPost() {
    const posts: unknown[] = []
    vi.stubGlobal(
      'fetch',
      routedFetch([
        { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
        { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
        { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
        {
          match: (m, u) => m === 'POST' && u.includes('/api/transfers'),
          handle: () => Promise.resolve(jsonResponse({ id: 1, kind: 'between_accounts', created_at: 1 } satisfies Transfer, 201)),
        },
      ]),
    )
    return posts
  }

  async function chooseTransfer() {
    const user = userEvent.setup()
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())
    await user.click(screen.getByRole('button', { name: text.directionTransfer }))
    return user
  }

  it('swaps the one location field for from/to and hides the pos', async () => {
    stubTransferPost()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await chooseTransfer()

    expect(screen.getByLabelText(text.fromLocationLabel)).toBeInTheDocument()
    expect(screen.getByLabelText(text.toLocationLabel)).toBeInTheDocument()
    // A transfer has no pos to choose: both legs carry the same one and it nets
    // to zero (ADR-024).
    expect(screen.queryByLabelText(text.purposeLabel)).not.toBeInTheDocument()
  })

  it('refuses the same location on both sides, saying why, and keeps submit disabled', async () => {
    stubTransferPost()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await chooseTransfer()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Tunai')

    expect(await screen.findByText(text.sameLocationHint)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()
  })

  it('posts both legs through /api/transfers, with Kas Utama as the purpose and the note on the pair', async () => {
    const fetchMock = vi.fn()
    const posts: { url: string; body: Record<string, unknown> }[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input)
        const method = (init?.method ?? 'GET').toUpperCase()
        if (method === 'POST' && url.includes('/api/transfers')) {
          posts.push({ url, body: JSON.parse(String(init?.body)) })
          return Promise.resolve(jsonResponse({ id: 1, kind: 'between_accounts', created_at: 1 } satisfies Transfer, 201))
        }
        if (url.includes('/api/accounts')) return Promise.resolve(jsonResponse(accounts))
        if (url.includes('/api/balances')) return Promise.resolve(jsonResponse(balancesWith(30_000)))
        if (url.includes('/api/purposes')) return Promise.resolve(jsonResponse(purposes))
        if (url.includes('/api/members')) return Promise.resolve(jsonResponse({ members: [], next_cursor: null }))
        return Promise.reject(new Error(`unstubbed fetch: ${method} ${url}`))
      }),
    )
    void fetchMock

    const onRecorded = vi.fn()
    render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await chooseTransfer()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')
    await user.type(screen.getByLabelText(text.noteLabel), 'Setor tunai ke bank')
    await user.click(screen.getByRole('button', { name: text.submit }))

    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0].body).toMatchObject({
      from_account_id: 1,
      to_account_id: 3,
      amount: 50_000,
      // Kas Utama, never asked for: both legs carry it, so it nets to zero on
      // every purpose balance.
      purpose_id: 11,
      note: 'Setor tunai ke bank',
    })
    // The caller is told which kind it was, so Beranda shows the confirmation
    // that names the total staying put.
    expect(onRecorded).toHaveBeenCalledWith('transfer')
  })

  it('never posts a transfer to /api/transactions', async () => {
    // A transfer is a different route, not a third kind of transaction
    // (ADR-024, ADR-027). One row would change the fund total; nothing moved, so
    // nothing may.
    stubTransferPost()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await chooseTransfer()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')
    await user.click(screen.getByRole('button', { name: text.submit }))

    const calls = (globalThis.fetch as unknown as { mock: { calls: [RequestInfo | URL, RequestInit?][] } }).mock.calls
    const posted = calls.filter(([, init]) => (init?.method ?? 'GET').toUpperCase() === 'POST').map(([input]) => String(input))
    expect(posted.some((u) => u.includes('/api/transfers'))).toBe(true)
    expect(posted.some((u) => u.includes('/api/transactions'))).toBe(false)
  })

  it('leaves the two ordinary directions alone', async () => {
    stubTransferPost()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    expect(screen.getByLabelText(text.purposeLabel)).toBeInTheDocument()
    expect(screen.queryByLabelText(text.toLocationLabel)).not.toBeInTheDocument()
  })
})

describe('RecordTransaction: moving money, with its balances in view (#235 revision)', () => {
  function stubWith(tunai: number, bank: number) {
    vi.stubGlobal(
      'fetch',
      routedFetch([
        { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
        {
          match: (m, u) => m === 'GET' && u.includes('/api/balances'),
          handle: () => Promise.resolve(jsonResponse(balancesWith(30_000, tunai, bank))),
        },
        { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
        {
          match: (m, u) => m === 'POST' && u.includes('/api/transfers'),
          handle: () => Promise.resolve(jsonResponse({ id: 1, kind: 'between_accounts', created_at: 1 } satisfies Transfer, 201)),
        },
      ]),
    )
  }

  async function startTransfer() {
    const user = userEvent.setup()
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())
    await user.click(screen.getByRole('button', { name: text.directionTransfer }))
    return user
  }

  it('shows what each location holds, so the move can be read against it', async () => {
    stubWith(135_000, 250_000)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await startTransfer()

    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')
    void user

    expect(screen.getByText(text.balance(formatIDR(135_000)))).toBeInTheDocument()
    expect(screen.getByText(text.balance(formatIDR(250_000)))).toBeInTheDocument()
  })

  it('warns when the move would take the SOURCE below zero, without blocking it', async () => {
    stubWith(30_000, 250_000)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await startTransfer()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')

    expect(await screen.findByText(text.locationGoesNegative(formatIDR(20_000)))).toBeInTheDocument()
    // Never blocked: every other posting path allows an out larger than the
    // balance, and a real deposit from a wallet the app believes is empty has
    // to be recordable.
    expect(screen.getByRole('button', { name: text.submit })).toBeEnabled()
  })

  it('never warns about the destination, which receiving money cannot push down', async () => {
    // The destination starts negative and stays negative - but it moves toward
    // zero, not away, so there is nothing to say.
    stubWith(1_000_000, -80_000)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await startTransfer()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')

    expect(screen.getByText(text.balance(formatIDR(-80_000)))).toBeInTheDocument()
    expect(screen.queryByText(text.locationGoesNegative(formatIDR(30_000)))).not.toBeInTheDocument()
  })

  function stubThreeLocations() {
    const three = [...accounts, { id: 4, kind: 'bank', name: 'Bank kedua', inactive_on: null, created_at: 1 }]
    vi.stubGlobal(
      'fetch',
      routedFetch([
        { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(three)) },
        { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
        { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
      ]),
    )
  }

  it('starts both sides blank, then picks Ke lokasi by itself once Dari leaves only one other (#737)', async () => {
    stubWith(135_000, 250_000)
    const { unmount } = render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await startTransfer()
    expect(selectedOptionName(text.fromLocationLabel)).toBe(copy.common.locationPlaceholder)
    expect(selectedOptionName(text.toLocationLabel)).toBe(copy.common.locationPlaceholder)
    await chooseOption(text.fromLocationLabel, 'Tunai')
    expect(selectedOptionName(text.toLocationLabel)).toBe('Bank Uji Coba')
    unmount()

    stubThreeLocations()
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await startTransfer()
    await chooseOption(text.fromLocationLabel, 'Tunai')
    expect(selectedOptionName(text.toLocationLabel)).toBe(copy.common.locationPlaceholder)
  })

  it('swaps the two locations in one tap - the deposit/withdraw pair reversed', async () => {
    stubWith(135_000, 250_000)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = await startTransfer()

    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')
    await user.click(screen.getByRole('button', { name: text.swapLocations }))

    expect(selectedOptionName(text.fromLocationLabel)).toBe('Bank Uji Coba')
    expect(selectedOptionName(text.toLocationLabel)).toBe('Tunai')
  })

  // The optional photo field, posted as a second request once the transaction
  // exists.
  describe('the optional receipt photo', () => {
    const receiptsText = copy.receipts

    function stubWithReceiptRoute(uploadHandler: () => Promise<Response>) {
      return routedFetch([
        { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
        { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
        { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
        {
          match: (m, u) => m === 'POST' && u.includes('/api/transactions') && !u.includes('/receipts'),
          handle: () => Promise.resolve(jsonResponse(postedTransaction, 201)),
        },
        {
          match: (m, u) => m === 'POST' && u.includes(`/api/transactions/${postedTransaction.id}/receipts`),
          handle: uploadHandler,
        },
      ])
    }

    async function fillAndPickPhoto(file: File) {
      await pickLocationAndPos()
      await userEvent.type(screen.getByLabelText(text.amountLabel), '50000')
      await userEvent.upload(screen.getByLabelText(receiptsText.addFromRow, { selector: 'input[type="file"]' }), file)
    }

    it('uploads the picked photo after the transaction posts, and calls onRecorded with photoFailed: false', async () => {
      const fetchMock = stubWithReceiptRoute(() =>
        Promise.resolve(jsonResponse({ id: 5, uploaded_at: 1 } satisfies ReceiptUploadResult, 201)),
      )
      vi.stubGlobal('fetch', fetchMock)

      const onRecorded = vi.fn()
      render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
      const file = new File(['fake-bytes'], 'nota.jpg', { type: 'image/jpeg' })
      await fillAndPickPhoto(file)

      await userEvent.click(screen.getByRole('button', { name: text.submit }))

      await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('out', false))

      const uploadCall = fetchMock.mock.calls.find(([input]) => (input as string).toString().includes('/receipts'))
      expect(uploadCall).toBeDefined()
      const uploadBody = (uploadCall![1] as RequestInit).body as FormData
      expect(uploadBody.get('file')).toBe(file)
    })

    it('still calls onRecorded, with photoFailed: true, when the transaction posts but the photo upload fails', async () => {
      const fetchMock = stubWithReceiptRoute(() =>
        Promise.resolve(new Response(JSON.stringify({ error: { code: 'unsupported_media_type', message: 'nope' } }), { status: 415 })),
      )
      vi.stubGlobal('fetch', fetchMock)

      const onRecorded = vi.fn()
      render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
      await fillAndPickPhoto(new File(['fake-bytes'], 'nota.jpg', { type: 'image/jpeg' }))

      await userEvent.click(screen.getByRole('button', { name: text.submit }))

      await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('out', true))
    })

    it('skipping the photo is the normal path: no receipts request is ever made', async () => {
      const fetchMock = stubWithReceiptRoute(() =>
        Promise.resolve(jsonResponse({ id: 5, uploaded_at: 1 } satisfies ReceiptUploadResult, 201)),
      )
      vi.stubGlobal('fetch', fetchMock)

      const onRecorded = vi.fn()
      render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
      await pickLocationAndPos()
      await userEvent.type(screen.getByLabelText(text.amountLabel), '50000')

      await userEvent.click(screen.getByRole('button', { name: text.submit }))

      await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('out', false))
      expect(fetchMock.mock.calls.some(([input]) => (input as string).toString().includes('/receipts'))).toBe(false)
    })
  })
})

describe('RecordTransaction: "Dari siapa? (opsional)" (ADR-034, #211)', () => {
  const members: Member[] = [
    {
      id: 7,
      name: 'Budi',
      tier_id: null,
      joined_on: '2026-01-01',
      inactive_on: null,
      created_at: 1,
      tier_name: null,
      current_rate: null,
      arrears_months: 0,
    },
  ]

  function stubWithMembers(passThroughBalance = 30_000) {
    return routedFetch([
      { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
      {
        match: (m, u) => m === 'GET' && u.includes('/api/balances'),
        handle: () => Promise.resolve(jsonResponse(balancesWith(passThroughBalance))),
      },
      { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
      {
        match: (m, u) => m === 'GET' && u.includes('/api/members'),
        handle: () => Promise.resolve(jsonResponse({ members, next_cursor: null })),
      },
    ])
  }

  it('shows the field only for money coming in, tagged to an open envelope', async () => {
    vi.stubGlobal('fetch', stubWithMembers())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await screen.findByLabelText(text.locationLabel)

    // Default direction is "out", on Kas utama - no field.
    expect(screen.queryByLabelText(text.contributorLabel)).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: text.directionIn }))
    // Still Kas utama, not an envelope - no field.
    expect(screen.queryByLabelText(text.contributorLabel)).not.toBeInTheDocument()

    await chooseOption(text.purposeLabel, 'Halal bihalal RT')
    expect(await screen.findByLabelText(text.contributorLabel)).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: text.directionOut }))
    expect(screen.queryByLabelText(text.contributorLabel)).not.toBeInTheDocument()
  })

  it('sends the chosen member on the wire, and null when left at "Tidak disebutkan"', async () => {
    const fetchMock = stubWithMembers()
    vi.stubGlobal('fetch', fetchMock)
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await pickLocationAndPos()

    await userEvent.click(screen.getByRole('button', { name: text.directionIn }))
    await chooseOption(text.purposeLabel, 'Halal bihalal RT')
    await chooseOption(text.contributorLabel, 'Budi')
    await userEvent.type(screen.getByLabelText(text.amountLabel), '50000')
    await userEvent.click(screen.getByRole('button', { name: text.submit }))

    await waitFor(() => {
      const post = fetchMock.mock.calls.find(
        ([input, init]) => (init as RequestInit)?.method === 'POST' && String(input).includes('/api/transactions'),
      )
      expect(post).toBeDefined()
      expect(JSON.parse(String((post![1] as RequestInit).body))).toMatchObject({ member_id: 7 })
    })
  })

  it('seeds the field from initialMemberId, honouring only a real active member', async () => {
    // The seed is Incidentals.tsx's row action (/record?purpose=&member=),
    // which always means a contribution - so the form opens on "Uang masuk"
    // with the field showing: nothing for her to switch first.
    vi.stubGlobal('fetch', stubWithMembers())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} initialPurposeId={12} initialMemberId={7} />)
    await screen.findByLabelText(text.locationLabel)

    await waitFor(() => expect(selectedOptionName(text.contributorLabel)).toBe('Budi'))
  })

  it('keeps "Dari siapa?" cleared once she clears the seeded member', async () => {
    vi.stubGlobal('fetch', stubWithMembers())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} initialPurposeId={12} initialMemberId={7} />)
    await screen.findByLabelText(text.locationLabel)
    await waitFor(() => expect(selectedOptionName(text.contributorLabel)).toBe('Budi'))

    await chooseOption(text.contributorLabel, copy.record.contributorNone)

    expect(selectedOptionName(text.contributorLabel)).toBe(copy.record.contributorNone)
  })

  it("opens Jumlah on initialAmount, what the member still owes toward the envelope's minimum (#746)", async () => {
    vi.stubGlobal('fetch', stubWithMembers())
    render(
      <RecordTransaction
        onRecorded={vi.fn()}
        onCancel={vi.fn()}
        onDuesRecorded={vi.fn()}
        initialPurposeId={12}
        initialMemberId={7}
        initialAmount={25_000}
      />,
    )

    expect(await screen.findByLabelText(text.amountLabel)).toHaveValue('Rp25.000')
  })
})

describe('RecordTransaction: the kind selector (#383)', () => {
  it('shows one-word captions and keeps the full names as accessible names', async () => {
    vi.stubGlobal('fetch', stubFormLoad())
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await waitFor(() => expect(screen.getByLabelText(text.locationLabel)).toBeInTheDocument())

    const group = screen.getByRole('group', { name: text.directionLabel })
    const buttons = within(group).getAllByRole('button')
    // Visible text: the five captions, in order. The icon carries the verb.
    expect(buttons.map((b) => b.textContent)).toEqual(['Keluar', 'Masuk', 'Lokasi', 'Pos', 'Iuran'])
    // Accessible names: the full ones every other surface uses; Iuran needs none.
    expect(buttons.map((b) => b.getAttribute('aria-label'))).toEqual(['Uang keluar', 'Uang masuk', 'Pindah lokasi', 'Pindah pos', null])
    for (const name of ['Uang keluar', 'Uang masuk', 'Pindah lokasi', 'Pindah pos', 'Iuran']) {
      expect(within(group).getByRole('button', { name })).toBeInTheDocument()
    }
    // One track, five columns.
    expect(group.className).toContain('grid-cols-5')
  })
})

describe('RecordTransaction: Pindah pos (ADR-036, #383)', () => {
  function stubPurposeMove(kasUtamaBalance = 1_000_000, envelopeBalance = 0, purposeList = purposes) {
    const posts: { url: string; body: Record<string, unknown> }[] = []
    const balances = balancesWith(30_000)
    balances.purposes = balances.purposes.map((p) =>
      p.id === 11 ? { ...p, balance: kasUtamaBalance } : p.id === 12 ? { ...p, balance: envelopeBalance } : p,
    )
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input)
        const method = (init?.method ?? 'GET').toUpperCase()
        if (method === 'POST' && url.includes('/api/purpose-moves')) {
          posts.push({ url, body: JSON.parse(String(init?.body)) })
          return Promise.resolve(jsonResponse({ id: 1, kind: 'reclass_purpose', created_at: 1 } satisfies Transfer, 201))
        }
        if (url.includes('/api/accounts')) return Promise.resolve(jsonResponse(accounts))
        if (url.includes('/api/balances')) return Promise.resolve(jsonResponse(balances))
        if (url.includes('/api/purposes')) return Promise.resolve(jsonResponse(purposeList))
        if (url.includes('/api/members')) return Promise.resolve(jsonResponse({ members: [], next_cursor: null }))
        return Promise.reject(new Error(`unstubbed fetch: ${method} ${url}`))
      }),
    )
    return posts
  }

  // Dari starts blank with more than one movable pos, so the helper picks Kas
  // utama, as she would for the usual move; pickFrom: false leaves it blank.
  async function choosePurposeMove(onRecorded = vi.fn(), pickFrom = true) {
    render(<RecordTransaction onRecorded={onRecorded} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    const user = userEvent.setup()
    await pickLocationAndPos()
    await user.click(screen.getByRole('button', { name: text.directionPurpose }))
    if (pickFrom) await chooseOption(text.fromPurposeLabel, 'Kas utama')
    return { user, onRecorded }
  }

  it('asks Dari, Ke, Jumlah, Tanggal, Lokasi and Catatan - and no receipt, no single pos', async () => {
    stubPurposeMove()
    await choosePurposeMove()

    for (const label of [
      text.fromPurposeLabel,
      text.toPurposeLabel,
      text.amountLabel,
      text.dateLabel,
      text.locationLabel,
      text.noteLabel,
    ]) {
      expect(screen.getByLabelText(label)).toBeInTheDocument()
    }
    expect(screen.queryByLabelText(text.purposeLabel)).not.toBeInTheDocument()
    expect(screen.queryByLabelText(text.fromLocationLabel)).not.toBeInTheDocument()
    // No nota to photograph: money that only changes purpose has none.
    expect(document.getElementById('record-receipt')).toBeNull()
  })

  it('starts Dari blank, fills Ke once Dari leaves only the envelope, and never offers Titipan on either side', async () => {
    stubPurposeMove()
    await choosePurposeMove(vi.fn(), false)
    expect(selectedOptionName(text.fromPurposeLabel)).toBe(copy.common.purposePlaceholder)
    expect(selectedOptionName(text.toPurposeLabel)).toBe(copy.common.purposePlaceholder)

    await chooseOption(text.fromPurposeLabel, 'Kas utama')
    expect(selectedOptionName(text.toPurposeLabel)).toBe('Halal bihalal RT')
    expect(await selectOptionNames(text.fromPurposeLabel)).toEqual(['Kas utama', 'Halal bihalal RT'])
    await userEvent.keyboard('{Escape}')
    expect(await selectOptionNames(text.toPurposeLabel)).toEqual(['Kas utama', 'Halal bihalal RT'])
  })

  it('leaves Ke blank when more than one pos could receive (#737)', async () => {
    stubPurposeMove(1_000_000, 0, [...purposes, { id: 13, kind: 'incidental', name: 'Kerja bakti', created_at: 1 }])
    await choosePurposeMove()

    expect(selectedOptionName(text.fromPurposeLabel)).toBe('Kas utama')
    expect(selectedOptionName(text.toPurposeLabel)).toBe(copy.common.purposePlaceholder)
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()
    expect(screen.getByRole('button', { name: text.swapPurposes })).toBeDisabled()
  })

  it('says there is no open envelope rather than leaving Ke empty', async () => {
    stubPurposeMove(
      1_000_000,
      0,
      purposes.filter((p) => p.kind !== 'incidental'),
    )
    await choosePurposeMove()

    expect(await screen.findByText(text.noOpenEnvelopeHint)).toBeInTheDocument()
  })

  it('offers no such hint while an envelope is open', async () => {
    stubPurposeMove()
    await choosePurposeMove()

    expect(screen.queryByText(text.noOpenEnvelopeHint)).not.toBeInTheDocument()
  })

  it('swaps Dari and Ke in one tap, and shows what each side holds', async () => {
    stubPurposeMove(750_000, 120_000)
    const { user } = await choosePurposeMove()

    expect(await screen.findByText(text.balance(formatIDR(750_000)))).toBeInTheDocument()
    expect(screen.getByText(text.balance(formatIDR(120_000)))).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: text.swapPurposes }))
    expect(selectedOptionName(text.fromPurposeLabel)).toBe('Halal bihalal RT')
    expect(selectedOptionName(text.toPurposeLabel)).toBe('Kas utama')
  })

  it('has nothing to swap with no open envelope', async () => {
    stubPurposeMove(
      1_000_000,
      0,
      purposes.filter((p) => p.kind !== 'incidental'),
    )
    await choosePurposeMove()

    expect(await screen.findByRole('button', { name: text.swapPurposes })).toBeDisabled()
  })

  it('shows what the source holds', async () => {
    stubPurposeMove(750_000)
    await choosePurposeMove()

    expect(await screen.findByText(text.balance(formatIDR(750_000)))).toBeInTheDocument()
  })

  it('refuses the same pos on both sides, saying why, and keeps submit disabled', async () => {
    stubPurposeMove()
    const { user } = await choosePurposeMove()

    await user.type(screen.getByLabelText(text.amountLabel), '50000')
    await chooseOption(text.toPurposeLabel, 'Kas utama')

    expect(await screen.findByText(text.samePurposeHint)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()
  })

  it('blocks an amount above what the source holds, naming the balance', async () => {
    stubPurposeMove(1_000_000, 200_000)
    const { user } = await choosePurposeMove()
    await chooseOption(text.fromPurposeLabel, 'Halal bihalal RT')
    await chooseOption(text.toPurposeLabel, 'Kas utama')

    await user.type(screen.getByLabelText(text.amountLabel), '200001')
    expect(await screen.findByText(text.purposeInsufficientHint(formatIDR(200_000)))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()

    // Exactly the balance is allowed: the ledger's boundary, integer-exact.
    await user.clear(screen.getByLabelText(text.amountLabel))
    await user.type(screen.getByLabelText(text.amountLabel), '200000')
    await waitFor(() => expect(screen.getByRole('button', { name: text.submit })).toBeEnabled())
  })

  it('posts through /api/purpose-moves with the chosen location and the note, never /api/transactions', async () => {
    const posts = stubPurposeMove()
    const { user, onRecorded } = await choosePurposeMove()

    await user.type(screen.getByLabelText(text.amountLabel), '120000')
    await chooseOption(text.locationLabel, 'Bank Uji Coba')
    await user.type(screen.getByLabelText(text.noteLabel), 'Duka cita')
    await user.click(screen.getByRole('button', { name: text.submit }))

    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0].body).toEqual({
      from_purpose_id: 11,
      to_purpose_id: 12,
      account_id: 3,
      amount: 120_000,
      occurred_on: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/),
      note: 'Duka cita',
    })
    // Told which kind it was, so Beranda names the total staying put.
    expect(onRecorded).toHaveBeenCalledWith('purpose')

    const calls = (globalThis.fetch as unknown as { mock: { calls: [RequestInfo | URL, RequestInit?][] } }).mock.calls
    const posted = calls.filter(([, init]) => (init?.method ?? 'GET').toUpperCase() === 'POST').map(([input]) => String(input))
    expect(posted.some((u) => u.includes('/api/transactions'))).toBe(false)
    expect(posted.some((u) => u.includes('/api/transfers'))).toBe(false)
  })
})

describe('RecordTransaction: Pengeluaran ini ditalangi (#368)', () => {
  const claimMembers = [
    {
      id: 1,
      name: 'Jane',
      tier_id: 1,
      joined_on: '2026-01-01',
      inactive_on: null,
      created_at: 1,
      tier_name: null,
      current_rate: null,
      arrears_months: 0,
    },
  ] satisfies Member[]
  // The picker is selectable=true (no closed envelope), for a claim too.
  const selectablePurposes = purposes.filter((p) => p.id !== 12)

  /** App.tsx's wiring in miniature: the tick lives in the URL. */
  function Routed({ onRecorded }: { onRecorded: (r: string, photoFailed?: boolean) => void }) {
    const [params, setParams] = useSearchParams()
    return (
      <>
        <output data-testid="search">{params.toString()}</output>
        <RecordTransaction
          onRecorded={onRecorded}
          onCancel={vi.fn()}
          onDuesRecorded={vi.fn()}
          fronted={params.get('fronted') === '1'}
          onFrontedChange={(next) => setParams(next ? { fronted: '1' } : {}, { replace: true })}
        />
      </>
    )
  }

  function stub(extra: { match: (m: string, u: string) => boolean; handle: () => Promise<Response> }[] = []) {
    const inner = routedFetch([
      {
        match: (m, u) => m === 'POST' && u.endsWith('/api/reimbursements'),
        handle: () =>
          Promise.resolve(
            jsonResponse(
              {
                id: 7,
                member_id: 1,
                purpose_id: 11,
                amount: 25_000,
                incurred_on: '2026-09-02',
                waived_on: null,
                settled: false,
                note: null,
                created_at: 1,
                receipt_ids: [],
              } satisfies Reimbursement,
              201,
            ),
          ),
      },
      ...extra,
      {
        match: (m, u) => m === 'GET' && u.includes('/api/members'),
        handle: () => Promise.resolve(jsonResponse({ members: claimMembers, next_cursor: null })),
      },
      { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accounts)) },
      { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
    ])
    const wrapped = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString()
      if (url.includes('/api/purposes')) {
        return Promise.resolve(jsonResponse(url.includes('selectable=true') ? selectablePurposes : purposes))
      }
      return inner(input, init)
    })
    vi.stubGlobal('fetch', wrapped)
    return wrapped
  }

  function renderRouted(onRecorded = vi.fn(), entry = '/record') {
    render(
      <MemoryRouter initialEntries={[entry]}>
        <Routed onRecorded={onRecorded} />
      </MemoryRouter>,
    )
    return onRecorded
  }

  function postsOf(fetchMock: ReturnType<typeof stub>) {
    return fetchMock.mock.calls
      .filter(([, init]) => (init?.method ?? 'GET').toUpperCase() === 'POST')
      .map(([input, init]) => ({ url: String(input), body: init?.body }))
  }

  it('offers the tick only for Keluar, and ticking it writes ?fronted=1 and swaps the location for the member', async () => {
    stub()
    renderRouted()
    await screen.findByLabelText(text.locationLabel)
    expect(screen.getByLabelText(text.frontedLabel)).not.toBeChecked()

    await userEvent.click(screen.getByLabelText(text.frontedLabel))

    expect(screen.getByTestId('search')).toHaveTextContent('fronted=1')
    expect(screen.getByLabelText(text.frontedLabel)).toBeChecked()
    expect(screen.queryByRole('combobox', { name: text.locationLabel })).not.toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: copy.reimbursements.record.memberLabel })).toBeInTheDocument()
  })

  it('titles a ticked claim Catat talangan', async () => {
    stub()
    renderRouted()
    await screen.findByLabelText(text.locationLabel)
    await userEvent.click(screen.getByLabelText(text.frontedLabel))
    expect(screen.getByRole('heading', { level: 1, name: copy.reimbursements.record.heading })).toBeInTheDocument()
  })

  it('unticking brings the location back and clears the URL', async () => {
    stub()
    renderRouted(vi.fn(), '/record?fronted=1')
    await screen.findByRole('combobox', { name: copy.reimbursements.record.memberLabel })

    await userEvent.click(screen.getByLabelText(text.frontedLabel))

    expect(screen.getByTestId('search')).toHaveTextContent(/^$/)
    expect(screen.getByRole('combobox', { name: text.locationLabel })).toBeInTheDocument()
    expect(screen.queryByRole('combobox', { name: copy.reimbursements.record.memberLabel })).not.toBeInTheDocument()
  })

  it('switching Jenis away from Keluar clears the tick and hides the checkbox', async () => {
    stub()
    renderRouted(vi.fn(), '/record?fronted=1')
    await screen.findByLabelText(text.frontedLabel)

    await userEvent.click(screen.getByRole('button', { name: text.directionIn }))

    expect(screen.getByTestId('search')).toHaveTextContent(/^$/)
    expect(screen.queryByLabelText(text.frontedLabel)).not.toBeInTheDocument()
  })

  it('posts a claim through /api/reimbursements, never /api/transactions', async () => {
    const fetchMock = stub()
    const onRecorded = renderRouted(vi.fn(), '/record?fronted=1')
    await screen.findByRole('combobox', { name: copy.reimbursements.record.memberLabel })

    expect(screen.getByRole('button', { name: text.submit })).toBeDisabled()
    await chooseOption(copy.reimbursements.record.memberLabel, 'Jane')
    await chooseOption(text.purposeLabel, 'Kas utama')
    await userEvent.type(screen.getByLabelText(text.amountLabel), '25000')
    await userEvent.type(screen.getByLabelText(text.noteLabel), 'Parkir')
    await userEvent.click(screen.getByRole('button', { name: text.submit }))

    await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('reimbursement', false))
    const posts = postsOf(fetchMock)
    expect(posts).toHaveLength(1)
    expect(posts[0].url).toContain('/api/reimbursements')
    expect(JSON.parse(String(posts[0].body))).toEqual({
      member_id: 1,
      purpose_id: 11,
      amount: 25_000,
      incurred_on: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/),
      note: 'Parkir',
    })
  })

  it('offers a claim only the selectable pos, like Keluar - settling it would post to a closed envelope', async () => {
    stub()
    renderRouted(vi.fn(), '/record?fronted=1')
    await screen.findByRole('combobox', { name: copy.reimbursements.record.memberLabel })
    expect(await selectOptionNames(text.purposeLabel)).not.toContain('Halal bihalal RT')
  })

  it('does not warn about Titipan for a claim, which touches no balance', async () => {
    stub()
    renderRouted(vi.fn(), '/record?fronted=1')
    await screen.findByRole('combobox', { name: copy.reimbursements.record.memberLabel })
    await chooseOption(text.purposeLabel, 'Seragam')
    await userEvent.type(screen.getByLabelText(text.amountLabel), '90000')
    expect(screen.queryByText(text.passThroughNegativeHint('Seragam'))).not.toBeInTheDocument()
  })

  async function fillClaimWithPhoto() {
    await screen.findByRole('combobox', { name: copy.reimbursements.record.memberLabel })
    await chooseOption(copy.reimbursements.record.memberLabel, 'Jane')
    await chooseOption(text.purposeLabel, 'Kas utama')
    await userEvent.type(screen.getByLabelText(text.amountLabel), '25000')
    await userEvent.upload(
      screen.getByLabelText(copy.receipts.addFromRow, { selector: 'input[type="file"]' }),
      new File(['fake-bytes'], 'nota.jpg', { type: 'image/jpeg' }),
    )
    await userEvent.click(screen.getByRole('button', { name: text.submit }))
  }

  it('uploads the photo to the claim, not to a transaction', async () => {
    const fetchMock = stub([
      {
        match: (m, u) => m === 'POST' && u.includes('/api/reimbursements/7/receipts'),
        handle: () => Promise.resolve(jsonResponse({ id: 9, uploaded_at: 1 } satisfies ReceiptUploadResult, 201)),
      },
    ])
    const onRecorded = renderRouted(vi.fn(), '/record?fronted=1')
    await fillClaimWithPhoto()

    await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('reimbursement', false))
    const urls = postsOf(fetchMock).map((p) => p.url)
    expect(urls.some((u) => u.includes('/api/reimbursements/7/receipts'))).toBe(true)
    expect(urls.some((u) => u.includes('/api/transactions'))).toBe(false)
  })

  it('still records the claim when the photo upload fails, and says so', async () => {
    stub([
      {
        match: (m, u) => m === 'POST' && u.includes('/api/reimbursements/7/receipts'),
        handle: () => Promise.resolve(jsonResponse({ error: { code: 'unsupported_media_type', message: 'nope' } }, 415)),
      },
    ])
    const onRecorded = renderRouted(vi.fn(), '/record?fronted=1')
    await fillClaimWithPhoto()

    await waitFor(() => expect(onRecorded).toHaveBeenCalledWith('reimbursement', true))
  })
})

// #637: a date before the opening entry asks her to look, and never blocks.
describe('RecordTransaction: date before the opening balance', () => {
  const withOpenings = [
    { id: 1, kind: 'cash', name: 'Tunai', inactive_on: null, opening_on: '2026-03-01', created_at: 1 },
    { id: 3, kind: 'bank', name: 'Bank Uji Coba', inactive_on: null, opening_on: '2026-05-10', created_at: 1 },
  ] satisfies Account[]

  function stub(accountRows: Account[]) {
    vi.stubGlobal(
      'fetch',
      routedFetch([
        { match: (m, u) => m === 'GET' && u.includes('/api/accounts'), handle: () => Promise.resolve(jsonResponse(accountRows)) },
        { match: (m, u) => m === 'GET' && u.includes('/api/balances'), handle: () => Promise.resolve(jsonResponse(balancesWith(30_000))) },
        { match: (m, u) => m === 'GET' && u.includes('/api/purposes'), handle: () => Promise.resolve(jsonResponse(purposes)) },
      ]),
    )
  }

  async function open() {
    render(<RecordTransaction onRecorded={vi.fn()} onCancel={vi.fn()} onDuesRecorded={vi.fn()} />)
    await pickLocationAndPos()
  }

  const tunaiWarning = (when: string) => copy.dateField.beforeOpening('Tunai', formatIsoDate(when))

  it('warns before the location opening, naming it, and still lets her save', async () => {
    stub(withOpenings)
    await open()
    await userEvent.type(screen.getByLabelText(text.amountLabel), '50000')
    await pickDate(text.dateLabel, '2026-02-20')

    expect(await screen.findByText(tunaiWarning('2026-03-01'))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.submit })).toBeEnabled()
  })

  it('says nothing on the opening day or after it', async () => {
    stub(withOpenings)
    await open()
    await pickDate(text.dateLabel, '2026-03-01')
    expect(screen.queryByText(tunaiWarning('2026-03-01'))).not.toBeInTheDocument()
    await pickDate(text.dateLabel, '2026-04-01')
    expect(screen.queryByText(tunaiWarning('2026-03-01'))).not.toBeInTheDocument()
  })

  it('falls back to the fund earliest opening for a location with none', async () => {
    stub([{ ...withOpenings[0], opening_on: null }, withOpenings[1]])
    await open()
    await pickDate(text.dateLabel, '2026-05-01')
    expect(await screen.findByText(copy.dateField.beforeOpeningFund(formatIsoDate('2026-05-10')))).toBeInTheDocument()
  })

  it('says nothing when the fund has no opening entry at all', async () => {
    stub(withOpenings.map((a) => ({ ...a, opening_on: null })))
    await open()
    await pickDate(text.dateLabel, '2026-01-05')
    expect(screen.queryByText(/sebelum saldo awal/)).not.toBeInTheDocument()
  })

  it('anchors Pindah lokasi on the later of the two openings, naming it', async () => {
    stub(withOpenings)
    await open()
    await userEvent.click(screen.getByRole('button', { name: text.directionTransfer }))
    await chooseOption(text.fromLocationLabel, 'Tunai')
    await chooseOption(text.toLocationLabel, 'Bank Uji Coba')
    await pickDate(text.dateLabel, '2026-04-01')

    expect(await screen.findByText(copy.dateField.beforeOpening('Bank Uji Coba', formatIsoDate('2026-05-10')))).toBeInTheDocument()
  })

  it('uses the fund earliest opening for Pindah pos, which has no location', async () => {
    stub(withOpenings)
    await open()
    await userEvent.click(screen.getByRole('button', { name: text.directionPurpose }))
    await pickDate(text.dateLabel, '2026-02-01')

    expect(await screen.findByText(copy.dateField.beforeOpeningFund(formatIsoDate('2026-03-01')))).toBeInTheDocument()
  })
})
