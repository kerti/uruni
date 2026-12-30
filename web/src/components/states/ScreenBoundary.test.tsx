import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router'

import Shell from '@/components/Shell'
import ScreenBoundary from '@/components/states/ScreenBoundary'
import StatusBanners, { BannerSlotProvider } from '@/components/states/StatusBanners'
import { UpdateProvider } from '@/components/states/UpdateBanner'
import { copy } from '@/copy/id'

const needRefresh = vi.fn(() => false)
const updateServiceWorker = vi.fn(async (_reloadPage?: boolean) => {})
const reload = vi.fn()

vi.mock('virtual:pwa-register/react', () => ({
  useRegisterSW: () => ({
    needRefresh: [needRefresh(), () => {}],
    offlineReady: [false, () => {}],
    updateServiceWorker,
  }),
}))

beforeEach(() => {
  needRefresh.mockReturnValue(false)
  updateServiceWorker.mockClear()
  reload.mockClear()
  vi.stubGlobal('location', { ...window.location, reload })
  // React reports the error it caught; expected here.
  vi.spyOn(console, 'error').mockImplementation(() => {})
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

/** What the old app did with the new server's answer: a list became an object. */
function Broken(): React.ReactNode {
  const rows = { backups: [] } as unknown as string[]
  return rows.map((row) => <p key={row}>{row}</p>)
}

function renderApp() {
  return render(
    <MemoryRouter initialEntries={['/settings']}>
      <UpdateProvider>
        <BannerSlotProvider>
          <StatusBanners />
          <Routes>
            {['/settings', '/members'].map((path) => (
              <Route
                key={path}
                path={path}
                element={
                  <Shell title="Kas RT 04" onLoggedOut={() => {}}>
                    {path === '/settings' ? <Broken /> : <p>daftar anggota</p>}
                  </Shell>
                }
              />
            ))}
          </Routes>
        </BannerSlotProvider>
      </UpdateProvider>
    </MemoryRouter>,
  )
}

describe('ScreenBoundary', () => {
  it('replaces only the screen: the header and the footer stay', () => {
    renderApp()
    expect(screen.getByRole('main')).toHaveTextContent(copy.common.screenFailed)
    expect(screen.getByRole('heading', { name: 'Kas RT 04' })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: copy.shell.nav.label })).toBeInTheDocument()
  })

  it('clears when she goes to another screen, and comes back for the broken one', async () => {
    renderApp()
    await userEvent.click(screen.getByRole('link', { name: copy.shell.nav.members }))
    expect(screen.getByText('daftar anggota')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('link', { name: copy.shell.nav.settings }))
    expect(screen.getByRole('alert')).toHaveTextContent(copy.common.screenFailed)
  })

  it('reloads the app when no new build is waiting', async () => {
    renderApp()
    await userEvent.click(screen.getByRole('button', { name: copy.common.updateReload }))
    expect(reload).toHaveBeenCalledOnce()
    expect(updateServiceWorker).not.toHaveBeenCalled()
  })

  it('takes the waiting build when there is one, and keeps the banner', async () => {
    needRefresh.mockReturnValue(true)
    renderApp()
    expect(screen.getByText(copy.common.updateAvailable)).toBeInTheDocument()
    const [, inScreen] = screen.getAllByRole('button', { name: copy.common.updateReload })
    expect(screen.getByRole('main')).toContainElement(inScreen)
    await userEvent.click(inScreen)
    expect(updateServiceWorker).toHaveBeenCalledWith(true)
    expect(reload).not.toHaveBeenCalled()
  })

  it('covers a screen without Shell', () => {
    render(
      <MemoryRouter>
        <ScreenBoundary page>
          <Broken />
        </ScreenBoundary>
      </MemoryRouter>,
    )
    expect(screen.getByRole('main')).toHaveTextContent(copy.common.screenFailed)
  })
})
