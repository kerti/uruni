import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { ToastProvider } from '@/components/toast/ToastProvider'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import FundName from '@/screens/Settings/FundName'
import { chooseZoneOption } from '@/test/timeZone'
import { copy } from '@/copy/id'
import { getFundTimeZone, resetFundTimeZone } from '@/lib/dates'
import type { Fund } from '@/lib/fund'

const text = copy.settings.fund
const zones = copy.timeZone

afterEach(() => {
  vi.unstubAllGlobals()
  resetFundTimeZone()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const fund: Fund = {
  id: 1,
  name: 'Kas Ruang 3A',
  currency: 'IDR',
  time_zone: 'Asia/Jakarta',
  report_slug: 'abcdefghijklmnopqrstuv',
  report_url: '/report/abcdefghijklmnopqrstuv',
  created_at: 1,
}

function stubFund() {
  const calls: { method: string; body: unknown }[] = []
  // The server's fund: a PATCH changes it and answers with the result, as the
  // real one does. No GET: the section reads the fund it is handed.
  let current = fund
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    if (url.includes('/api/fund') && method === 'PATCH') {
      const body = init?.body ? (JSON.parse(String(init.body)) as { name?: string; time_zone?: string }) : undefined
      calls.push({ method, body })
      current = { ...current, name: body?.name ?? current.name, time_zone: body?.time_zone ?? current.time_zone }
      return Promise.resolve(jsonResponse(current))
    }
    return Promise.reject(new Error(`unstubbed fetch: ${url}`))
  })
  return { fetchMock, calls }
}

/** Exposes the router's search string: an old `?edit=` link must be
 * dropped from it (ADR-055). */
function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location-search">{location.search}</output>
}

/** Holds the fund the way App.tsx does: the section reads it from here, and a
 * saved fund handed back through `onChanged` is what the section shows next. */
function AppFund({ onChanged }: { onChanged: (fund: Fund) => void }) {
  const [current, setCurrent] = useState(fund)
  return (
    <FundName
      fund={current}
      onChanged={(updated) => {
        setCurrent(updated)
        onChanged(updated)
      }}
      refresh={() => Promise.resolve()}
    />
  )
}

function renderAt(entry = '/settings', onRenamed: (fund: Fund) => void = vi.fn()) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          path="/settings"
          element={
            <ToastProvider>
              <AppFund onChanged={onRenamed} />
              <LocationProbe />
            </ToastProvider>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
}

function currentSearch() {
  return screen.getByTestId('location-search').textContent
}

describe('Settings fund (Nama dan zona waktu)', () => {
  it('is one form, filled with the current name and zone, with one Simpan', async () => {
    const { fetchMock } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    expect(screen.getByRole('heading', { level: 1, name: text.heading })).toBeInTheDocument()
    expect(screen.getByText(text.body)).toBeInTheDocument()
    expect(screen.getByLabelText(text.nameLabel)).toHaveValue('Kas Ruang 3A')
    expect(screen.getByRole('combobox', { name: zones.label })).toHaveTextContent(zones.options['Asia/Jakarta'].label)
    expect(screen.getByText(text.zone.hint)).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: text.save })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Batal' })).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    // The app already holds the fund: no request of its own.
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('will not submit while nothing changed, or with an empty name, and sends nothing', async () => {
    const { fetchMock, calls } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    expect(screen.getByRole('button', { name: text.save })).toBeDisabled()
    await userEvent.clear(screen.getByLabelText(text.nameLabel))
    expect(screen.getByRole('button', { name: text.save })).toBeDisabled()
    expect(calls).toHaveLength(0)
  })

  it('renames the fund: sends only the name, hands the fund back, toasts and keeps the saved value', async () => {
    const { fetchMock, calls } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    const onChanged = vi.fn()
    renderAt('/settings', onChanged)

    const input = screen.getByLabelText(text.nameLabel)
    await userEvent.clear(input)
    await userEvent.type(input, 'Kas Ruang 3B')
    await userEvent.click(screen.getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'PATCH', body: { name: 'Kas Ruang 3B' } })
    await waitFor(() => expect(onChanged).toHaveBeenCalledWith(expect.objectContaining({ name: 'Kas Ruang 3B' })))
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
    expect(screen.getByLabelText(text.nameLabel)).toHaveValue('Kas Ruang 3B')
    expect(screen.getByRole('button', { name: text.save })).toBeDisabled()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('changes the zone: sends only the zone, adopts it at once and toasts the zone sentence', async () => {
    const { fetchMock, calls } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    const onChanged = vi.fn()
    renderAt('/settings', onChanged)

    await chooseZoneOption('Asia/Jayapura')
    await userEvent.click(screen.getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'PATCH', body: { time_zone: 'Asia/Jayapura' } })
    await waitFor(() =>
      expect(onChanged).toHaveBeenCalledWith(expect.objectContaining({ time_zone: 'Asia/Jayapura', name: 'Kas Ruang 3A' })),
    )
    expect(await screen.findByText(text.zone.saved)).toBeInTheDocument()
    expect(getFundTimeZone()).toBe('Asia/Jayapura')
  })

  it('changes both in one request and says so in one toast', async () => {
    const { fetchMock, calls } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    const input = screen.getByLabelText(text.nameLabel)
    await userEvent.clear(input)
    await userEvent.type(input, 'Kas Ruang 3B')
    await chooseZoneOption('Asia/Makassar')
    await userEvent.click(screen.getByRole('button', { name: text.save }))

    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'PATCH', body: { name: 'Kas Ruang 3B', time_zone: 'Asia/Makassar' } })
    expect(await screen.findByText(text.savedBoth)).toBeInTheDocument()
    expect(screen.queryByText(text.saved)).not.toBeInTheDocument()
    expect(screen.queryByText(text.zone.saved)).not.toBeInTheDocument()
  })

  it('shows the refusal and keeps what she typed', async () => {
    const fetchMock = vi.fn(() => Promise.resolve(jsonResponse({ error: { code: 'unique_violation', message: 'no' } }, 409)))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()

    const input = screen.getByLabelText(text.nameLabel)
    await userEvent.clear(input)
    await userEvent.type(input, 'Kas Ruang 3B')
    await userEvent.click(screen.getByRole('button', { name: text.save }))

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(input).toHaveValue('Kas Ruang 3B')
  })

  // The dialogs are gone (ADR-055); an old link lands on the page and sheds its parameter.
  it.each(['fund:name', 'fund:time_zone', 'fund:nonsense'])('drops ?edit=%s and opens no dialog', async (value) => {
    const { fetchMock } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    renderAt(`/settings?edit=${value}`)

    await waitFor(() => expect(currentSearch()).toBe(''))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.getByLabelText(text.nameLabel)).toBeInTheDocument()
  })

  // What keeps sibling sections from clearing each other's params.
  it("leaves another section's ?edit= alone", async () => {
    const { fetchMock } = stubFund()
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings?edit=location:3')

    expect(screen.getByLabelText(text.nameLabel)).toBeInTheDocument()
    expect(currentSearch()).toBe('?edit=location:3')
  })
})
