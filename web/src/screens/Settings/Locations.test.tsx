import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import Locations from '@/screens/Settings/Locations'
import { copy } from '@/copy/id'
import { chooseOption } from '@/test/select'
import type { Account } from '@/lib/accounts'
import { cardName } from '@/test/card'

const text = copy.settings.locations

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function account(id: number, name: string, kind: Account['kind'] = 'cash', inactiveOn: string | null = null): Account {
  return { id, kind, name, inactive_on: inactiveOn, created_at: 1 }
}

/** One stub for the section: GET answers the current list, and every write is
 * recorded so a test can assert the request the row made (method, path, body)
 * rather than only what re-rendered. */
function stubAccounts(initial: Account[], writeResponse?: () => Response) {
  const calls: { method: string; url: string; body: unknown }[] = []
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    if (url.includes('/api/accounts')) {
      if (method === 'GET') return Promise.resolve(jsonResponse(initial))
      calls.push({ method, url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      return Promise.resolve(writeResponse ? writeResponse() : jsonResponse(account(9, 'Baru')))
    }
    return Promise.reject(new Error(`unstubbed fetch: ${url}`))
  })
  return { fetchMock, calls }
}

/** Exposes the router's search string, so a test can assert on `?edit=` as it
 * asserts on what re-rendered - the URL is these dialogs' state. */
function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location-search">{location.search}</output>
}

function renderAt(entry = '/settings') {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <ToastProvider>
        <Routes>
          <Route
            path="/settings"
            element={
              <>
                <Locations />
                <LocationProbe />
              </>
            }
          />
        </Routes>
      </ToastProvider>
    </MemoryRouter>,
  )
}

function currentSearch() {
  return screen.getByTestId('location-search').textContent
}

describe('Settings locations', () => {
  it('lists every location, retired ones included, with its kind', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas'), account(2, 'Bank Jago', 'bank', '2026-08-01')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    expect(await screen.findByRole('list')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') })).toBeInTheDocument()
    const bankCard = screen.getByRole('button', { name: cardName(text.editVerb, 'Bank Jago') })
    expect(within(bankCard).getByText(text.kindBank)).toBeInTheDocument()
    // The retired one is listed and labelled, not hidden: it may still hold a
    // balance, and this screen is where it gets reinstated.
    expect(within(bankCard).getByText(text.inactiveBadge)).toBeInTheDocument()
  })

  // WCAG 2.5.3 (Label in Name): a card's accessible name must hold every word
  // it shows, which an aria-label that replaces the text does not guarantee.
  // The name is built from the content: a hidden verb, then the visible text.
  it('names a card from its content, so the name holds every visible word', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Bank Jago', 'bank', '2026-08-01')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    const card = await screen.findByRole('button', { name: cardName(text.editVerb, 'Bank Jago') })

    expect(card).not.toHaveAttribute('aria-label')
    expect(card).toHaveAccessibleName(new RegExp(`^${text.editVerb} `))
    for (const visible of ['Bank Jago', text.kindBank, text.inactiveBadge]) {
      expect(card).toHaveAccessibleName(expect.stringContaining(visible))
    }
  })

  it('opens the edit dialog from the card, with ?edit=location:<id> and the name shown', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))

    expect(currentSearch()).toBe('?edit=location%3A1')
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    const name = within(dialog).getByLabelText(text.nameLabel)
    expect(name).toHaveValue('Kotak kas')
    // Opening to edit neither focuses nor selects the name: most visits are
    // to deactivate or delete, and a stray keystroke would replace it.
    await waitFor(() => expect(dialog).toHaveFocus())
    expect(name).not.toHaveFocus()
  })

  it('adds a location via ?edit=location:new, sending the chosen kind', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: text.add }))
    expect(currentSearch()).toBe('?edit=location%3Anew')

    const dialog = screen.getByRole('dialog', { name: text.add })
    await chooseOption(text.kindLabel, text.kindBank, within(dialog))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Bank Jago')
    await userEvent.click(within(dialog).getByRole('button', { name: text.add }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'POST', body: { kind: 'bank', name: 'Bank Jago' } })
    expect(calls[0].body).not.toHaveProperty('opening_balance')
    // A successful add closes the dialog and drops the param.
    await waitFor(() => expect(currentSearch()).toBe(''))
  })

  it('adds a location with an opening balance, posted in the same request', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: text.add }))
    const dialog = screen.getByRole('dialog', { name: text.add })
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Bank Jago')
    await userEvent.type(within(dialog).getByLabelText(text.openingBalanceLabel), '50000')
    await userEvent.click(within(dialog).getByRole('button', { name: text.add }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('POST')
    const body = calls[0].body as { opening_balance?: { amount: number; occurred_on: string; note?: string | null } }
    expect(body.opening_balance?.amount).toBe(50000)
    expect(body.opening_balance?.occurred_on).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    // No note is typed here and nothing is generated onto the wire - the row
    // explains itself through TransactionList's display label.
    expect(body.opening_balance?.note ?? null).toBeNull()
  })

  it('adding with the balance field left empty sends no opening_balance key', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: text.add }))
    const dialog = screen.getByRole('dialog', { name: text.add })
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Bank Jago')
    await userEvent.click(within(dialog).getByRole('button', { name: text.add }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).not.toHaveProperty('opening_balance')
  })

  it('a failed add keeps the dialog open with the error shown and ?edit=location:new in the URL', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')], () =>
      jsonResponse({ error: { code: 'invalid_argument', message: 'bad' } }, 400),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: text.add }))
    const dialog = screen.getByRole('dialog', { name: text.add })
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Bank Jago')
    await userEvent.click(within(dialog).getByRole('button', { name: text.add }))

    expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
    expect(currentSearch()).toBe('?edit=location%3Anew')
    expect(screen.getByRole('dialog', { name: text.add })).toBeInTheDocument()
  })

  it('the edit dialog has no opening-balance field', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    expect(within(dialog).queryByLabelText(text.openingBalanceLabel)).not.toBeInTheDocument()
  })

  it('seeds fresh values on every open: an unsaved edit does not survive close and reopen', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Tunia')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')
    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Tunia') }))

    let dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Diubah')
    await userEvent.click(within(dialog).getByRole('button', { name: copy.common.close }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Tunia') }))
    dialog = screen.getByRole('dialog', { name: text.editTitle })
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Tunia')
  })

  it('keeps an unsaved edit when the list is re-read with a fresh copy of the same location', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Tunia')], () => {
      throw new TypeError('Failed to fetch')
    })
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')
    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Tunia') }))

    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.clear(within(dialog).getByLabelText(text.nameLabel))
    await userEvent.type(within(dialog).getByLabelText(text.nameLabel), 'Diubah')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    // The settle re-read hands back a new object for the same record.
    expect(await within(dialog).findByText(copy.common.errors.write_outcome_unknown)).toBeInTheDocument()
    await waitFor(() => expect(fetchMock.mock.calls.filter(([, init]) => (init?.method ?? 'GET') === 'GET')).toHaveLength(2))
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Diubah')
  })

  it('renames a location, sending only the field that changed', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Tunia')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Tunia') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    const input = within(dialog).getByLabelText(text.nameLabel)
    await userEvent.clear(input)
    await userEvent.type(input, 'Tunai')
    await userEvent.click(within(dialog).getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', url: expect.stringContaining('/api/accounts/1'), body: { name: 'Tunai' } })
    expect(calls[0].body).not.toHaveProperty('kind')
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
  })

  it('deactivates only after the inline confirm, showing the consequence copy first', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })

    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))
    // No request yet - tapping the button swaps the footer to the inline
    // confirm; it never posts by itself.
    expect(calls).toHaveLength(0)
    expect(within(dialog).getByText(text.deactivateConfirm)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivateConfirmAction }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('PATCH')
    // A local YYYY-MM-DD, never toISOString() - which is UTC and can read a
    // day early in WIB.
    expect((calls[0].body as { inactive_on: string }).inactive_on).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(await screen.findByText(text.deactivated)).toBeInTheDocument()
  })

  it('backs out of the inline confirm with Kembali, to the edit form, posting nothing', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))

    // Not "Tutup": it returns to the form, it does not close the dialog.
    await userEvent.click(within(dialog).getByRole('button', { name: copy.common.back }))
    expect(screen.getByRole('dialog', { name: text.editTitle })).toBeInTheDocument()
    expect(within(dialog).queryByText(text.deactivateConfirm)).not.toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: text.save })).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('reinstates a retired location immediately, no confirm needed', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Kotak kas', 'cash', '2026-08-01')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.reinstate }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PATCH', body: { inactive_on: null } })
  })

  it('deletes only after the inline confirm', async () => {
    const { fetchMock, calls } = stubAccounts([account(1, 'Duplikat')], () => new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Duplikat') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })

    await userEvent.click(within(dialog).getByRole('button', { name: text.delete }))
    expect(calls).toHaveLength(0)
    expect(within(dialog).getByText(text.deleteConfirm)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: text.deleteConfirmAction }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'DELETE', url: expect.stringContaining('/api/accounts/1') })
  })

  it('renders the 409 on a used location inside the dialog, pointing at deactivate', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')], () =>
      jsonResponse({ error: { code: 'referenced_by_other_records', message: 'referenced' } }, 409),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.delete }))
    await userEvent.click(within(dialog).getByRole('button', { name: text.deleteConfirmAction }))

    // The specific sentence, not the shared error copy: a refusal that tells
    // her what to do instead is the point - and it stays inside the dialog that
    // raised it.
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent(text.deleteRefused)
    // A refusal is not a success: the dialog stays open. Asserted on the URL,
    // because jsdom never finishes Radix's exit animation and a closing dialog
    // would still be in the DOM for the alert query above.
    expect(currentSearch()).toContain('edit=location')
  })

  it('renders the 409 on retiring a location that holds money, pointing at Pindah lokasi', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')], () =>
      jsonResponse({ error: { code: 'account_holds_money', message: 'holds money' } }, 409),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))
    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivateConfirmAction }))

    // The money has to leave first - the sentence says how, and the dialog
    // stays open on it.
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent(copy.common.errors.account_holds_money)
    expect(currentSearch()).toContain('edit=location')
  })

  it('renders the 409 on retiring a location below zero, pointing at Cek kas', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')], () =>
      jsonResponse({ error: { code: 'account_balance_negative', message: 'negative' } }, 409),
    )
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivate }))
    await userEvent.click(within(dialog).getByRole('button', { name: text.deactivateConfirmAction }))

    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent(copy.common.errors.account_balance_negative)
    expect(currentSearch()).toContain('edit=location')
  })

  it('opens a dialog directly from a deep link to ?edit=location:<id>', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings?edit=location:1')

    const dialog = await screen.findByRole('dialog', { name: text.editTitle })
    expect(within(dialog).getByLabelText(text.nameLabel)).toHaveValue('Kotak kas')
  })

  it('strips an unknown id from ?edit= once the list has loaded, without flashing a dialog', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings?edit=location:999')
    await screen.findByRole('list')

    await waitFor(() => expect(currentSearch()).toBe(''))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('closing the dialog removes ?edit= from the URL', async () => {
    const { fetchMock } = stubAccounts([account(1, 'Kotak kas')])
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await screen.findByRole('list')

    await userEvent.click(screen.getByRole('button', { name: cardName(text.editVerb, 'Kotak kas') }))
    expect(currentSearch()).toBe('?edit=location%3A1')

    const dialog = screen.getByRole('dialog', { name: text.editTitle })
    await userEvent.click(within(dialog).getByRole('button', { name: copy.common.close }))

    await waitFor(() => expect(currentSearch()).toBe(''))
  })
})
