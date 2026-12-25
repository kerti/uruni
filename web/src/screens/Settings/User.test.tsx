import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import User from '@/screens/Settings/User'
import { copy } from '@/copy/id'
import { DemoMode } from '@/lib/demoMode'
import type { CurrentUser } from '@/lib/auth'

const text = copy.settings.user

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const user = { id: 1, email: 'bendahara@example.org', created_at: 1, mail_enabled: false } satisfies CurrentUser

/** GET /api/user answers the signed-in login; each POST is recorded and
 * answered by `reply` (a success by default). */
function stubUser(reply?: (path: string) => Response) {
  const posts: { path: string; body: unknown }[] = []
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = init?.method ?? 'GET'
    if (url === '/api/user' && method === 'GET') return Promise.resolve(jsonResponse(user))
    if (method === 'POST') {
      posts.push({ path: url, body: JSON.parse(String(init?.body)) })
      if (reply) return Promise.resolve(reply(url))
      if (url === '/api/user/email') return Promise.resolve(jsonResponse({ ...user, email: 'baru@example.org' }))
      if (url === '/api/user/password') return Promise.resolve(new Response(null, { status: 204 }))
    }
    return Promise.reject(new Error(`unstubbed fetch: ${method} ${url}`))
  })
  return { fetchMock, posts }
}

function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location-search">{location.search}</output>
}

function renderAt(entry = '/settings', demo = false) {
  return render(
    <DemoMode.Provider value={demo}>
      <MemoryRouter initialEntries={[entry]}>
        <ToastProvider>
          <Routes>
            <Route
              path="/settings"
              element={
                <>
                  <User />
                  <LocationProbe />
                </>
              }
            />
          </Routes>
        </ToastProvider>
      </MemoryRouter>
    </DemoMode.Provider>,
  )
}

function currentSearch() {
  return screen.getByTestId('location-search').textContent
}

/** The two named sections: the two "Kata sandi saat ini" fields are told apart by the section they sit in. */
function emailSection() {
  return within(screen.getByRole('region', { name: text.email.title }))
}
function passwordSection() {
  return within(screen.getByRole('region', { name: text.password.title }))
}

async function ready() {
  await screen.findByText(text.body('bendahara@example.org'))
}

async function fillEmail(address = 'baru@example.org', current = 'kata-sandi-lama') {
  await userEvent.type(emailSection().getByLabelText(text.email.newLabel), address)
  await userEvent.type(emailSection().getByLabelText(text.email.currentLabel), current)
}

async function fillPassword(current = 'kata-sandi-lama', next = 'kata-sandi-baru', repeat = next) {
  await userEvent.type(passwordSection().getByLabelText(text.password.currentLabel), current)
  await userEvent.type(passwordSection().getByLabelText(text.password.newLabel), next)
  await userEvent.type(passwordSection().getByLabelText(text.password.repeatLabel), repeat)
}

describe('Settings user in the public demo (ADR-045)', () => {
  it('shows the usual email form with its save disabled under the demo line', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings', true)
    await ready()

    await fillEmail('baru@example.org', 'coba-uruni')

    expect(emailSection().getByText(text.email.demoLocked)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.email.save })).toBeDisabled()
    expect(posts).toHaveLength(0)
  })

  it('shows the usual password form with its save disabled under the demo line', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings', true)
    await ready()

    await fillPassword('coba-uruni', 'kata-sandi-baru')

    expect(passwordSection().getByText(text.password.demoLocked)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.password.save })).toBeDisabled()
    expect(posts).toHaveLength(0)
  })

  it('says the same sentence for the server refusing, if a request ever gets through', () => {
    expect(copy.common.errors.demo_login_locked).toBe(text.email.demoLocked)
    expect(copy.common.errors.demo_login_locked).toBe(text.password.demoLocked)
    expect(text.email.demoLocked).toBe('Di demo, email dan kata sandi tidak bisa diubah supaya pengunjung lain tetap bisa masuk.')
  })

  it('leaves the forms enabled outside the demo', async () => {
    const { fetchMock } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillEmail()

    expect(screen.queryByText(text.email.demoLocked)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: text.email.save })).toBeEnabled()
  })
})

describe('Settings user', () => {
  it('says who is signed in and shows both forms in named sections, hairline between, with no dialog', async () => {
    const { fetchMock } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    expect(screen.getByRole('heading', { level: 1, name: text.heading })).toBeInTheDocument()
    const email = screen.getByRole('region', { name: text.email.title })
    const password = screen.getByRole('region', { name: text.password.title })
    // Ubah email first, then the hairline, then Ubah kata sandi.
    expect(email.compareDocumentPosition(screen.getByRole('separator')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('separator').compareDocumentPosition(password) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(within(email).getByRole('heading', { name: text.email.title })).toBeInTheDocument()
    expect(within(password).getByRole('heading', { name: text.password.title })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Batal' })).not.toBeInTheDocument()
    expect(screen.getByText(text.email.note)).toBeInTheDocument()
    expect(screen.getByText(text.password.note)).toBeInTheDocument()
  })

  it('starts the email field empty, and enables Simpan email only for a different address', async () => {
    const { fetchMock } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    const field = emailSection().getByLabelText(text.email.newLabel)
    expect(field).toHaveValue('')
    await userEvent.type(emailSection().getByLabelText(text.email.currentLabel), 'kata-sandi-lama')
    expect(screen.getByRole('button', { name: text.email.save })).toBeDisabled()

    // The same address, in another case and with spaces: not a change.
    await userEvent.type(field, '  Bendahara@Example.org ')
    expect(screen.getByRole('button', { name: text.email.save })).toBeDisabled()

    await userEvent.clear(field)
    await userEvent.type(field, 'baru@example.org')
    expect(screen.getByRole('button', { name: text.email.save })).toBeEnabled()
  })

  it('changes the email with the current password, shows the new address, says so and empties every password field', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('tengah-ketik', 'setengah-jadi')
    await fillEmail()
    await userEvent.click(screen.getByRole('button', { name: text.email.save }))

    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]).toEqual({ path: '/api/user/email', body: { email: 'baru@example.org', current_password: 'kata-sandi-lama' } })
    expect(await screen.findByText(text.body('baru@example.org'))).toBeInTheDocument()
    expect(screen.getByText(text.email.success).closest('[role="status"]')).not.toBeNull()
    expect(emailSection().getByLabelText(text.email.currentLabel)).toHaveValue('')
    expect(passwordSection().getByLabelText(text.password.currentLabel)).toHaveValue('')
    expect(passwordSection().getByLabelText(text.password.newLabel)).toHaveValue('')
    expect(passwordSection().getByLabelText(text.password.repeatLabel)).toHaveValue('')
  })

  it("on a wrong current password empties and focuses only that form's field, keeping the rest", async () => {
    const { fetchMock } = stubUser(() => jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('tengah-ketik', 'setengah-jadi')
    await fillEmail('baru@example.org', 'salah')
    await userEvent.click(screen.getByRole('button', { name: text.email.save }))

    expect(await screen.findByText(copy.common.errors.wrong_current_password)).toBeInTheDocument()
    const current = emailSection().getByLabelText(text.email.currentLabel)
    expect(current).toHaveValue('')
    expect(current).toHaveFocus()
    expect(emailSection().getByLabelText(text.email.newLabel)).toHaveValue('baru@example.org')
    // The other form is untouched.
    expect(passwordSection().getByLabelText(text.password.currentLabel)).toHaveValue('tengah-ketik')
    expect(passwordSection().getByLabelText(text.password.newLabel)).toHaveValue('setengah-jadi')
    expect(screen.queryByText(text.email.success)).not.toBeInTheDocument()
  })

  it('on a wrong current password in the password form empties and focuses only its current field', async () => {
    const { fetchMock } = stubUser(() => jsonResponse({ error: { code: 'wrong_current_password', message: 'no' } }, 403))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('salah', 'kata-sandi-baru')
    await userEvent.click(screen.getByRole('button', { name: text.password.save }))

    expect(await screen.findByText(copy.common.errors.wrong_current_password)).toBeInTheDocument()
    const current = passwordSection().getByLabelText(text.password.currentLabel)
    expect(current).toHaveValue('')
    expect(current).toHaveFocus()
    expect(passwordSection().getByLabelText(text.password.newLabel)).toHaveValue('kata-sandi-baru')
    expect(passwordSection().getByLabelText(text.password.repeatLabel)).toHaveValue('kata-sandi-baru')
  })

  it('keeps every field as typed on any other refusal', async () => {
    const { fetchMock } = stubUser(() => jsonResponse({ error: { code: 'password_too_common', message: 'no' } }, 400))
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('kata-sandi-lama', 'password')
    await userEvent.click(screen.getByRole('button', { name: text.password.save }))

    expect(await screen.findByText(copy.common.errors.password_too_common)).toBeInTheDocument()
    expect(passwordSection().getByLabelText(text.password.currentLabel)).toHaveValue('kata-sandi-lama')
    expect(passwordSection().getByLabelText(text.password.newLabel)).toHaveValue('password')
    expect(passwordSection().getByLabelText(text.password.repeatLabel)).toHaveValue('password')
  })

  it('will not submit an email form with an empty field', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await userEvent.type(emailSection().getByLabelText(text.email.newLabel), 'baru@example.org')
    expect(screen.getByRole('button', { name: text.email.save })).toBeDisabled()
    expect(posts).toHaveLength(0)
  })

  it('changes the password, says so and empties every password field', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await userEvent.type(emailSection().getByLabelText(text.email.currentLabel), 'tengah-ketik')
    await fillPassword()
    await userEvent.click(screen.getByRole('button', { name: text.password.save }))

    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]).toEqual({
      path: '/api/user/password',
      body: { new_password: 'kata-sandi-baru', current_password: 'kata-sandi-lama' },
    })
    expect(await screen.findByText(text.password.success)).toBeInTheDocument()
    expect(screen.getByText(text.password.success).closest('[role="status"]')).not.toBeNull()
    expect(passwordSection().getByLabelText(text.password.currentLabel)).toHaveValue('')
    expect(passwordSection().getByLabelText(text.password.newLabel)).toHaveValue('')
    expect(passwordSection().getByLabelText(text.password.repeatLabel)).toHaveValue('')
    expect(emailSection().getByLabelText(text.email.currentLabel)).toHaveValue('')
  })

  // Checked in the browser: a typo in the new password must not cost an attempt
  // at the rate-limited current one.
  it('refuses mismatched new passwords without sending anything, and keeps the fields', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('kata-sandi-lama', 'kata-sandi-baru', 'kata-sandi-beda')
    await userEvent.click(screen.getByRole('button', { name: text.password.save }))

    expect(await screen.findByText(text.password.mismatch)).toBeInTheDocument()
    expect(posts).toHaveLength(0)
    expect(passwordSection().getByLabelText(text.password.currentLabel)).toHaveValue('kata-sandi-lama')

    // Typing again clears the message.
    await userEvent.type(passwordSection().getByLabelText(text.password.repeatLabel), 'x')
    expect(screen.queryByText(text.password.mismatch)).not.toBeInTheDocument()
  })

  it('refuses a new password under eight characters without sending anything', async () => {
    const { fetchMock, posts } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt()
    await ready()

    await fillPassword('kata-sandi-lama', 'pendek')
    await userEvent.click(screen.getByRole('button', { name: text.password.save }))

    expect(await screen.findByText(copy.auth.register.passwordTooShort)).toBeInTheDocument()
    expect(posts).toHaveLength(0)
  })

  // The dialogs are gone (ADR-055): an old link lands on the page and sheds its parameter.
  it.each(['user:email', 'user:password', 'user:nonsense'])('drops ?edit=%s and opens no dialog', async (value) => {
    const { fetchMock } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt(`/settings?edit=${value}`)
    await ready()

    await waitFor(() => expect(currentSearch()).toBe(''))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it("leaves a sibling section's ?edit= alone", async () => {
    const { fetchMock } = stubUser()
    vi.stubGlobal('fetch', fetchMock)
    renderAt('/settings?edit=location:3')
    await ready()

    expect(currentSearch()).toBe('?edit=location:3')
  })
})
