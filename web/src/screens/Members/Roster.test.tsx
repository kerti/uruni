import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import Roster from '@/screens/Members/Roster'
import { copy } from '@/copy/id'
import { chooseOption } from '@/test/select'
import type { DuesTierWithRates } from '@/lib/duesTiers'
import type { Member } from '@/lib/members'
import { cardName } from '@/test/card'
import { pickDate } from '@/test/datePicker'

const text = copy.members.roster

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function member(id: number, name: string, overrides: Partial<Member> = {}): Member {
  return {
    id,
    name,
    tier_id: 1,
    joined_on: '2026-01-05',
    inactive_on: null,
    created_at: 1,
    tier_name: 'Reguler',
    current_rate: 50_000,
    arrears_months: 0,
    ...overrides,
  }
}

const tiers = [
  { id: 1, name: 'Reguler', created_at: 1, rates: [] },
  { id: 2, name: 'Fungsional', created_at: 1, rates: [] },
] satisfies DuesTierWithRates[]

/** One stub for the screen: GET /api/members answers the paged envelope
 * ({members, next_cursor}), GET /api/dues-tiers answers the picker's list, and
 * every write is recorded so a test can assert the exact body - which matters
 * here more than anywhere, because PATCH /api/members/{id} reads an absent key
 * and an explicit null as two different instructions.
 *
 * `pages` lets a paging test hand back more than one page keyed by the cursor
 * requested; a plain array behaves as a single, unpaged page. */
function stubRoster(
  membersOrPages: Member[] | Record<string, { members: Member[]; next_cursor: string | null }>,
  writeResponse?: () => Response,
) {
  const calls: { method: string; url: string; body: Record<string, unknown> | undefined }[] = []
  const getCalls: string[] = []
  const paged = !Array.isArray(membersOrPages)

  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    if (url.includes('/api/dues-tiers')) return Promise.resolve(jsonResponse(tiers))
    if (url.includes('/api/members')) {
      if (method === 'GET') {
        getCalls.push(url)
        if (paged) {
          const parsed = new URL(url, 'http://localhost')
          const cursor = parsed.searchParams.get('cursor') ?? 'first'
          const page = membersOrPages[cursor] ?? { members: [], next_cursor: null }
          return Promise.resolve(jsonResponse(page))
        }
        return Promise.resolve(jsonResponse({ members: membersOrPages, next_cursor: null }))
      }
      calls.push({ method, url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      return Promise.resolve(writeResponse ? writeResponse() : jsonResponse(member(9, 'Baru')))
    }
    return Promise.reject(new Error(`unstubbed fetch: ${url}`))
  })
  return { fetchMock, calls, getCalls }
}

/** Exposes the router's search string, as Locations.test.tsx's probe does -
 * the URL is the state of this screen's dialogs and search. */
function SearchProbe() {
  const location = useLocation()
  return <output data-testid="roster-search">{location.search}</output>
}

function renderAt(entry = '/members') {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          path="/members"
          element={
            <>
              <Roster />
              <SearchProbe />
            </>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
}

function currentSearch() {
  return screen.getByTestId('roster-search').textContent
}

describe('Roster', () => {
  it('lists every member with their tier and current rate, retired ones included', async () => {
    const { fetchMock } = stubRoster([
      member(1, 'Warga Satu'),
      member(2, 'Warga Dua', { tier_id: null, tier_name: null, current_rate: null, inactive_on: '2026-08-01' }),
    ])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    const cardOne = await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })
    expect(within(cardOne).getByText(text.tierRateLine('Reguler', 'Rp50.000'))).toBeInTheDocument()

    const cardTwo = screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Dua') })
    // A member with no tier owes no dues - a real state, shown as such rather
    // than as a blank, and with no rate appended.
    expect(within(cardTwo).getByText(text.tierNone)).toBeInTheDocument()
    expect(within(cardTwo).getByText(text.inactiveBadge)).toBeInTheDocument()
  })

  it('shows the "nominal belum ditentukan" line for a tier with no rate effective yet', async () => {
    const { fetchMock } = stubRoster([member(1, 'Warga Satu', { current_rate: null })])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    const card = await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })
    expect(within(card).getByText(text.tierRateLine('Reguler', text.noRateYet))).toBeInTheDocument()
  })

  it('shows the Tunggakan badge only on a member with arrears', async () => {
    const { fetchMock } = stubRoster([member(1, 'Ada Tunggakan', { arrears_months: 2 }), member(2, 'Lunas Semua', { arrears_months: 0 })])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    const withArrears = await screen.findByRole('button', { name: cardName(text.editVerb, 'Ada Tunggakan') })
    expect(within(withArrears).getByText(text.arrearsBadge(2))).toBeInTheDocument()

    const withoutArrears = screen.getByRole('button', { name: cardName(text.editVerb, 'Lunas Semua') })
    expect(within(withoutArrears).queryByText(/Tunggakan/)).not.toBeInTheDocument()

    // The badge never borrows the current period's vocabulary - a row with no
    // arrears is quiet, never labelled "Lunas" here.
    expect(within(withoutArrears).queryByText(copy.dues.statuses.paid)).not.toBeInTheDocument()
  })

  it('searches on the server, not by filtering the loaded rows', async () => {
    const { fetchMock, getCalls } = stubRoster({
      first: { members: [member(1, 'Budi')], next_cursor: null },
    })
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Budi') })

    await userEvent.type(screen.getByLabelText(text.searchLabel), 'Bud')

    await waitFor(() => expect(getCalls.some((url) => url.includes('q=Bud'))).toBe(true))
    await waitFor(() => expect(currentSearch()).toBe('?q=Bud'))
  })

  it('appends the next page on "muat lebih banyak" without a client-side filter', async () => {
    const { fetchMock } = stubRoster({
      first: { members: [member(1, 'Ana')], next_cursor: 'cursor-2' },
      'cursor-2': { members: [member(2, 'Budi')], next_cursor: null },
    })
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Ana') })
    expect(screen.queryByRole('button', { name: cardName(text.editVerb, 'Budi') })).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: copy.common.loadMore }))

    expect(await screen.findByRole('button', { name: cardName(text.editVerb, 'Budi') })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: cardName(text.editVerb, 'Ana') })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: copy.common.loadMore })).not.toBeInTheDocument()
  })

  it('starts the list over when a save reloads it, rather than gluing the old later pages on', async () => {
    const { fetchMock, getCalls } = stubRoster(
      {
        first: { members: [member(1, 'Ana')], next_cursor: 'cursor-2' },
        'cursor-2': { members: [member(2, 'Budi')], next_cursor: null },
      },
      () => jsonResponse(member(2, 'Budi Baru')),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Ana') })
    await userEvent.click(screen.getByRole('button', { name: copy.common.loadMore }))
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Budi') }))

    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Budi Baru')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    // The reload re-reads the first page alone; page two is one tap away again.
    await waitFor(() => expect(getCalls.filter((url) => !url.includes('cursor='))).toHaveLength(2))
    expect(await screen.findByRole('button', { name: copy.common.loadMore })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: cardName(text.editVerb, 'Budi') })).not.toBeInTheDocument()
  })

  it("keeps a later page's member open through the re-read after a save of unknown outcome", async () => {
    const { fetchMock, getCalls } = stubRoster(
      {
        first: { members: [member(1, 'Ana')], next_cursor: 'cursor-2' },
        'cursor-2': { members: [member(2, 'Budi')], next_cursor: null },
      },
      () => {
        throw new TypeError('Failed to fetch')
      },
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Ana') })
    await userEvent.click(screen.getByRole('button', { name: copy.common.loadMore }))
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Budi') }))

    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Budi Baru')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    // The settle re-read ran and dropped page two; the dialog and its warning stay.
    await waitFor(() => expect(getCalls.filter((url) => !url.includes('cursor='))).toHaveLength(2))
    expect(await within(dialog).findByText(copy.common.errors.write_outcome_unknown)).toBeInTheDocument()
    expect(screen.getByRole('dialog', { name: text.editTitle })).toBeInTheDocument()
    expect(currentSearch()).toBe('?edit=member%3A2')
  })

  it('seeds fresh values on every open: an unsaved edit does not survive close and reopen', async () => {
    const { fetchMock } = stubRoster([member(1, 'Warga Satu')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))

    let dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Diubah')
    await userEvent.click(within(dialog).getByRole('button', { name: copy.common.close }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    dialog = screen.getByRole('dialog', { name: text.editTitle })
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Warga Satu')
  })

  it('keeps an unsaved edit when the list is re-read with a fresh copy of the same member', async () => {
    const { fetchMock, getCalls } = stubRoster([member(1, 'Warga Satu')], () => {
      throw new TypeError('Failed to fetch')
    })
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))

    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Diubah')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    // The settle re-read hands back a new object for the same record.
    await waitFor(() => expect(getCalls.filter((url) => !url.includes('cursor='))).toHaveLength(2))
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Diubah')
  })

  it('opens the edit dialog from the card, addressed by ?edit=member:<id>', async () => {
    const { fetchMock } = stubRoster([member(1, 'Warga Satu')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))

    expect(currentSearch()).toBe('?edit=member%3A1')
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Warga Satu')
  })

  it('adds a member via ?edit=member:new with a tier and a joined-on date', async () => {
    const { fetchMock, calls } = stubRoster([])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByText(text.empty)

    await userEvent.click(screen.getByRole('button', { name: text.add }))
    expect(currentSearch()).toBe('?edit=member%3Anew')

    const dialog = screen.getByRole('dialog', { name: text.add })
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Warga Baru')
    await chooseOption(text.tierLabel, 'Fungsional', within(dialog))
    await userEvent.click(within(dialog).getByRole('button', { name: text.add }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'POST', body: { name: 'Warga Baru', tier_id: 2 } })
    // joined_on defaults to today (a fund's history starts at adoption, so a
    // new member owes from now, not from the past).
    expect(calls[0].body?.joined_on).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    await waitFor(() => expect(currentSearch()).toBe(''))
  })

  it('sends only the fields that changed when editing', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    const input = within(dialog).getByLabelText(text.nameLabel)
    await userEvent.clear(input)
    await userEvent.type(input, 'Warga Pertama')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', body: { name: 'Warga Pertama' } })
    // Untouched fields are absent, not null - null would clear them.
    expect(calls[0].body).not.toHaveProperty('tier_id')
    expect(calls[0].body).not.toHaveProperty('joined_on')
  })

  it('clears the tier with an explicit null when "tanpa kategori" is chosen', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await chooseOption(text.tierLabel, text.tierNone, within(dialog))
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    // Explicitly null, not absent: this is "drop the dues obligation".
    expect(calls[0].body).toHaveProperty('tier_id', null)
  })

  it('deactivates only after the inline confirm, showing the consequence copy first', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })

    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))
    expect(calls).toHaveLength(0)
    expect(within(dialog).getByText(text.deactivateConfirm)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivateConfirmAction }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('PATCH')
    expect((calls[0].body as { inactive_on: string }).inactive_on).toMatch(/^\d{4}-\d{2}-\d{2}$/)
  })

  it('asks the day she left on the deactivate confirm and names the last month owed (#803)', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu', { joined_on: '2026-01-15' })])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    // An active member's form has no leaving day until she says Nonaktifkan.
    expect(within(dialog).queryByLabelText(text.inactiveOnLabel)).not.toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))
    await pickDate(text.inactiveOnLabel, '2026-01-31')
    const confirm = screen.getByRole('dialog', { name: text.editTitle })
    expect(within(confirm).getByText(text.owedThrough('Januari 2026'))).toBeInTheDocument()

    await userEvent.click(within(confirm).getByRole('button', { name: text.deactivateConfirmAction }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', body: { inactive_on: '2026-01-31' } })
  })

  it("fixes a retired member's leaving day in place, sending only that", async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu', { joined_on: '2026-01-15', inactive_on: '2026-03-04' })])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await userEvent.click(await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))

    await pickDate(text.inactiveOnLabel, '2026-02-28')
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', body: { inactive_on: '2026-02-28' } })
    expect(Object.keys(calls[0].body as object)).toEqual(['inactive_on'])
  })

  it('reinstates a retired member immediately, no confirm needed', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu', { inactive_on: '2026-08-01' })])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.reinstate }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', body: { inactive_on: null } })
  })

  it('deletes only after the inline confirm', async () => {
    const { fetchMock, calls } = stubRoster([member(1, 'Duplikat')], () => new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Duplikat') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Duplikat') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })

    await userEvent.click(within(dialog).getByRole('button', { name: text.delete }))
    expect(calls).toHaveLength(0)
    expect(within(dialog).getByText(text.deleteConfirm)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: text.deleteConfirmAction }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'DELETE', url: expect.stringContaining('/api/members/1') })
  })

  it('renders the 409 on a member with history as a message pointing at deactivate', async () => {
    const { fetchMock } = stubRoster([member(1, 'Warga Satu')], () =>
      jsonResponse({ error: { code: 'referenced_by_other_records', message: 'referenced' } }, 409),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('button', { name: cardName(text.editVerb, 'Warga Satu') })

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Warga Satu') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.delete }))
    await userEvent.click(within(dialog).getByRole('button', { name: text.deleteConfirmAction }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(text.deleteRefused)
  })

  // ADR-040: a tier change is stated "from a month".
  describe('the tier start month, for a tier change', () => {
    beforeEach(() => {
      // Only Date is faked; the bounds read the fund's clock (WIB by default).
      vi.useFakeTimers({ toFake: ['Date'] })
      vi.setSystemTime(new Date('2026-10-20T09:00:00+07:00'))
    })
    afterEach(() => {
      vi.useRealTimers()
    })

    async function openEdit(name: string) {
      await screen.findByRole('button', { name: cardName(text.editVerb, name) })
      await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, name) }))
      return screen.getByRole('dialog', { name: text.editTitle })
    }

    it('is absent until the tier changes, and a plain edit sends no start month', async () => {
      const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      expect(within(dialog).queryByLabelText(text.tierFromLabel)).not.toBeInTheDocument()
      await userEvent.type(within(dialog).getByLabelText(text.nameLabel), ' B')
      await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

      await waitFor(() => expect(calls).toHaveLength(1))
      expect(calls[0].body).not.toHaveProperty('tier_id')
      expect(calls[0].body).not.toHaveProperty('tier_effective_from')
    })

    it('defaults to the current month and sends it with the new tier', async () => {
      const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      await chooseOption(text.tierLabel, 'Fungsional', within(dialog))
      expect(within(dialog).getByLabelText(text.tierFromLabel)).toHaveTextContent('Oktober 2026')
      await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

      await waitFor(() => expect(calls).toHaveLength(1))
      expect(calls[0].body).toMatchObject({ tier_id: 2, tier_effective_from: '2026-10' })
    })

    it('sends a past month picked from the join month on', async () => {
      const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      await chooseOption(text.tierLabel, 'Fungsional', within(dialog))
      // The month grid opens over the edit dialog, so it is the last dialog.
      await userEvent.click(within(dialog).getByLabelText(text.tierFromLabel))
      const picker = (await screen.findAllByRole('dialog')).at(-1) as HTMLElement
      await userEvent.click(within(picker).getByRole('button', { name: 'Juni 2026' }))
      await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

      await waitFor(() => expect(calls).toHaveLength(1))
      expect(calls[0].body).toMatchObject({ tier_id: 2, tier_effective_from: '2026-06' })
    })

    it('offers no month before the join month or after the current one', async () => {
      const { fetchMock } = stubRoster([member(1, 'Warga Satu', { joined_on: '2026-03-05' })])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      await chooseOption(text.tierLabel, 'Fungsional', within(dialog))
      await userEvent.click(within(dialog).getByLabelText(text.tierFromLabel))
      const picker = (await screen.findAllByRole('dialog')).at(-1) as HTMLElement
      expect(within(picker).getByRole('button', { name: 'Februari 2026' })).toBeDisabled()
      expect(within(picker).getByRole('button', { name: 'Maret 2026' })).toBeEnabled()
      expect(within(picker).getByRole('button', { name: 'Oktober 2026' })).toBeEnabled()
      expect(within(picker).getByRole('button', { name: copy.dateField.nextYear })).toBeDisabled()
    })

    it('defaults to the join month when it is later than the current month', async () => {
      const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu', { joined_on: '2026-12-05' })])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      await chooseOption(text.tierLabel, 'Fungsional', within(dialog))
      expect(within(dialog).getByLabelText(text.tierFromLabel)).toHaveTextContent('Desember 2026')
      await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

      await waitFor(() => expect(calls).toHaveLength(1))
      expect(calls[0].body).toMatchObject({ tier_id: 2, tier_effective_from: '2026-12' })
    })

    it('sends the start month for "tanpa kategori" too', async () => {
      const { fetchMock, calls } = stubRoster([member(1, 'Warga Satu')])
      vi.stubGlobal('fetch', fetchMock)
      renderAt()
      const dialog = await openEdit('Warga Satu')

      await chooseOption(text.tierLabel, text.tierNone, within(dialog))
      await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

      await waitFor(() => expect(calls).toHaveLength(1))
      expect(calls[0].body).toMatchObject({ tier_id: null, tier_effective_from: '2026-10' })
    })
  })
})
