import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import SettingsPage from '@/screens/Settings/Pages'
import Settings from '@/screens/Settings/index'
import { copy } from '@/copy/id'
import type { Account } from '@/lib/accounts'
import type { AuthUser } from '@/lib/auth'
import type { StoredBackupList } from '@/lib/backup'
import type { Fund } from '@/lib/fund'
import type { Purpose } from '@/lib/purposes'

// Pengaturan as a whole (ADR-054): the index, its rows, and the redirects that
// keep old `?edit=` links working. Each section's own behaviour is tested in its
// own file against the component directly.

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const offsiteBody = (status: 'off' | 'ready' | 'needs_attention') => ({
  status,
  endpoint: '',
  bucket: '',
  region: '',
  path_style: false,
  access_key_set: false,
  secret_key_set: false,
  passphrase_set: false,
})

/** Every GET the index and the pages make. `failing` makes the matching URLs answer 500. */
function stubSettings({
  offsite = 'off',
  failing = [] as string[],
}: { offsite?: 'off' | 'ready' | 'needs_attention'; failing?: string[] } = {}) {
  return vi.fn((input: RequestInfo | URL) => {
    const url = typeof input === 'string' ? input : input.toString()
    if (failing.some((f) => url.includes(f))) return Promise.resolve(jsonResponse({ error: { code: 'internal' } }, 500))
    if (url.includes('/api/accounts')) {
      return Promise.resolve(
        jsonResponse([
          { id: 1, name: 'Dompet Bendahara', kind: 'cash', inactive_on: null, created_at: 1 },
          { id: 2, name: 'Rekening lama', kind: 'bank', inactive_on: '2026-01-01', created_at: 1 },
        ] satisfies Account[]),
      )
    }
    if (url.includes('/api/purposes')) {
      return Promise.resolve(
        jsonResponse([
          { id: 2, kind: 'pass_through', name: 'Seragam', created_at: 1 },
          { id: 3, kind: 'incidental', name: 'Lain', created_at: 1 },
        ] satisfies Purpose[]),
      )
    }
    if (url.includes('/api/dues-tiers')) return Promise.resolve(jsonResponse([]))
    if (url.includes('/api/backups')) {
      return Promise.resolve(
        jsonResponse({
          items: [
            {
              name: 'a.zip',
              kind: 'scheduled',
              taken_at: '2026-09-29T18:00:00Z',
              format_version: 1,
              size_bytes: 10,
              location: 'server',
              is_current_format: true,
              can_restore: true,
            },
          ],
          offsite_state: 'not_set',
          last_backup_at: '2026-09-29T18:00:00Z',
        } satisfies StoredBackupList),
      )
    }
    if (url.includes('/api/offsite')) return Promise.resolve(jsonResponse(offsiteBody(offsite)))
    if (url.includes('/api/user')) {
      return Promise.resolve(jsonResponse({ id: 1, email: 'bendahara@example.org', created_at: 1 } satisfies AuthUser))
    }
    return Promise.reject(new Error(`unstubbed fetch: ${url}`))
  })
}

const fund: Fund = {
  id: 1,
  name: 'Kas RT 05',
  currency: 'IDR',
  time_zone: 'Asia/Jakarta',
  report_slug: 'abc',
  report_url: 'https://kas.example.org/report/abc',
  created_at: 1,
}

function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location-probe">{location.pathname + location.search}</output>
}

function renderAt(entry: string) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          path="/settings"
          element={
            <>
              <Settings fund={fund} />
              <LocationProbe />
            </>
          }
        />
        <Route
          path="/settings/:section"
          element={
            <>
              <SettingsPage fund={fund} onFundChanged={vi.fn()} refreshFund={() => Promise.resolve()} />
              <LocationProbe />
            </>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
}

function where() {
  return screen.getByTestId('location-probe').textContent
}

const idx = copy.settings.index

describe('Pengaturan index', () => {
  it('lists the four groups in order, each with its sentence', async () => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings')

    expect(await screen.findByRole('heading', { level: 1, name: copy.settings.heading })).toBeInTheDocument()
    const headings = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    expect(headings).toEqual([idx.groups.account.heading, idx.groups.fund.heading, idx.groups.report.heading, idx.groups.backup.heading])
    expect(screen.getByText(idx.groups.fund.body)).toBeInTheDocument()
  })

  it('shows each row with its state', async () => {
    vi.stubGlobal('fetch', stubSettings({ offsite: 'ready' }))
    renderAt('/settings')

    expect(await screen.findByRole('link', { name: `${copy.settings.fund.heading} Kas RT 05` })).toHaveAttribute('href', '/settings/fund')
    expect(await screen.findByRole('link', { name: `${copy.settings.locations.heading} ${idx.locationsCount(1)}` })).toHaveAttribute(
      'href',
      '/settings/locations',
    )
    expect(await screen.findByRole('link', { name: `${copy.settings.passThrough.heading} ${idx.passThroughCount(1)}` })).toHaveAttribute(
      'href',
      '/settings/pass-through',
    )
    expect(await screen.findByRole('link', { name: `${copy.settings.tiers.heading} ${idx.tiersCount(0)}` })).toHaveAttribute(
      'href',
      '/settings/dues-tiers',
    )
    expect(screen.getByRole('link', { name: copy.settings.report.heading })).toHaveAttribute('href', '/settings/report')
    expect(await screen.findByRole('link', { name: `${copy.settings.user.heading} bendahara@example.org` })).toHaveAttribute(
      'href',
      '/settings/account',
    )
    expect(await screen.findByRole('link', { name: `${copy.settings.backup.heading} 30 September 2026` })).toHaveAttribute(
      'href',
      '/settings/backup',
    )
    expect(await screen.findByRole('link', { name: `${copy.settings.offsite.heading} ${idx.offsiteReady}` })).toHaveAttribute(
      'href',
      '/settings/offsite',
    )
  })

  it('words the off-site states, the last in the attention colour', async () => {
    vi.stubGlobal('fetch', stubSettings({ offsite: 'needs_attention' }))
    renderAt('/settings')
    expect(await screen.findByText(idx.offsiteNeedsAttention)).toHaveClass('text-attention-text')
  })

  it('shows a row without its state when that read fails, and omits an empty Titipan count', async () => {
    vi.stubGlobal('fetch', stubSettings({ failing: ['/api/accounts', '/api/user', '/api/offsite', '/api/backups'] }))
    renderAt('/settings')

    expect(await screen.findByRole('link', { name: copy.settings.locations.heading })).toBeInTheDocument()
    await screen.findByRole('link', { name: `${copy.settings.tiers.heading} ${idx.tiersCount(0)}` })
    expect(screen.getByRole('link', { name: copy.settings.user.heading })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: copy.settings.backup.heading })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: copy.settings.offsite.heading })).toBeInTheDocument()
  })

  it('omits the Titipan state when there is none', async () => {
    const fetchStub = stubSettings()
    vi.stubGlobal('fetch', (input: RequestInfo | URL) =>
      String(input).includes('/api/purposes') ? Promise.resolve(jsonResponse([])) : fetchStub(input),
    )
    renderAt('/settings')
    await screen.findByRole('link', { name: `${copy.settings.tiers.heading} ${idx.tiersCount(0)}` })
    expect(screen.getByRole('link', { name: copy.settings.passThrough.heading })).toBeInTheDocument()
  })

  it.each([
    [copy.settings.fund.heading, 'Kas RT 05', '/settings/fund'],
    [copy.settings.locations.heading, '', '/settings/locations'],
    [copy.settings.passThrough.heading, '', '/settings/pass-through'],
    [copy.settings.tiers.heading, '', '/settings/dues-tiers'],
    [copy.settings.report.heading, '', '/settings/report'],
    [copy.settings.user.heading, '', '/settings/account'],
    [copy.settings.backup.heading, '', '/settings/backup'],
    [copy.settings.offsite.heading, '', '/settings/offsite'],
  ])('opens %s as its own page', async (label, _state, path) => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings')
    await screen.findByRole('heading', { level: 1, name: copy.settings.heading })
    await userEvent.click(screen.getAllByRole('link').find((a) => a.getAttribute('href') === path)!)
    await waitFor(() => expect(where()).toBe(path))
    // The page's one h1 is the section's own heading.
    expect(await screen.findByRole('heading', { level: 1, name: label })).toBeInTheDocument()
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  })
})

describe('a Pengaturan sub-page', () => {
  it('has a back link to the index', async () => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings/locations')
    await screen.findByRole('heading', { level: 1, name: copy.settings.locations.heading })
    await userEvent.click(screen.getByRole('button', { name: copy.settings.index.back }))
    await waitFor(() => expect(where()).toBe('/settings'))
  })

  it('sends an unknown section back to the index', async () => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings/nonsense')
    await screen.findByRole('heading', { level: 1, name: copy.settings.heading })
    expect(where()).toBe('/settings')
  })

  it('keeps the Cadangan page and the off-site page apart', async () => {
    vi.stubGlobal('fetch', stubSettings({ offsite: 'ready' }))
    renderAt('/settings/backup')
    await screen.findByRole('heading', { level: 1, name: copy.settings.backup.heading })
    expect(screen.queryByRole('heading', { level: 1, name: copy.settings.offsite.heading })).not.toBeInTheDocument()
  })
})

describe('old ?edit= links', () => {
  it.each([
    ['location:new', '/settings/locations'],
    ['location:1', '/settings/locations'],
    ['pass-through:new', '/settings/pass-through'],
    ['tier:new', '/settings/dues-tiers'],
    ['report:pdf', '/settings/report'],
  ])('sends ?edit=%s to %s, parameter kept', async (value, path) => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt(`/settings?edit=${value}`)
    await waitFor(() => expect(where()).toBe(`${path}?edit=${value}`))
  })

  // Fund and account are forms now (ADR-055): the redirect lands on the page,
  // which drops the parameter, so no dialog opens and the address is clean.
  it.each([
    ['fund:name', '/settings/fund'],
    ['fund:time_zone', '/settings/fund'],
    ['user:email', '/settings/account'],
    ['user:password', '/settings/account'],
  ])('sends ?edit=%s to %s and the page drops the parameter', async (value, path) => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt(`/settings?edit=${value}`)
    await waitFor(() => expect(where()).toBe(path))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('leaves a value no section owns on the index', async () => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings?edit=incidental:new')
    await screen.findByRole('heading', { level: 1, name: copy.settings.heading })
    expect(where()).toBe('/settings?edit=incidental:new')
  })

  it("keeps Titipan's dialog open once the page has loaded", async () => {
    vi.stubGlobal('fetch', stubSettings())
    renderAt('/settings/pass-through?edit=pass-through:new')
    expect(await screen.findByRole('dialog', { name: copy.settings.passThrough.add })).toBeInTheDocument()
    expect(where()).toBe('/settings/pass-through?edit=pass-through:new')
  })
})
