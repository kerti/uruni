import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import { copy } from '@/copy/id'
import { formatMailTime } from '@/lib/mail'
import type { MailSettings as MailSettingsWire } from '@/lib/mail'
import Backup from '@/screens/Settings/Backup'
import { chooseOption, openSelect } from '@/test/select'

// ADR-058, #1012: the treasurer's mail settings on the Cadangan card, after the passphrase row, only
// where the server sends mail. The card is rendered whole, because the section follows what the
// passphrase dialog above it does.

const text = copy.settings.backup.mail
const pass = copy.settings.backup.passphrase
const common = copy.common

afterEach(() => {
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const defaults: MailSettingsWire = { backup_alerts: true, backups_by_mail: 'off' }

interface Call {
  method: string
  path: string
  body: Record<string, unknown> | null
}

/**
 * A server in miniature: whether it sends mail, whether a passphrase is set, and the user's mail
 * settings as GET answers them and a PUT changes them. `putMail` may answer a PUT its own way.
 */
function stubServer(options: {
  mail?: boolean
  passphraseSet?: boolean
  settings?: MailSettingsWire
  putMail?: (body: Record<string, unknown>) => Response | undefined
  sendNow?: (body: Record<string, unknown>) => Response | Promise<Response>
  /** What GET answers after a send that was tried: the marks the server moved. */
  afterSend?: MailSettingsWire
}) {
  const calls: Call[] = []
  let settings = options.settings ?? defaults
  let passphraseSet = options.passphraseSet ?? true
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const path = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
    const method = init?.method ?? 'GET'
    const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : null
    calls.push({ method, path, body })
    if (path === '/api/user') {
      return Promise.resolve(jsonResponse({ id: 1, email: 'bendahara@example.org', created_at: 1, mail_enabled: options.mail ?? true }))
    }
    if (path === '/api/user/mail') {
      if (method === 'GET') return Promise.resolve(jsonResponse(settings))
      const own = options.putMail?.(body ?? {})
      if (own) return Promise.resolve(own)
      settings = {
        ...settings,
        backup_alerts: body?.backup_alerts as boolean,
        backups_by_mail: body?.backups_by_mail as MailSettingsWire['backups_by_mail'],
      }
      return Promise.resolve(jsonResponse(settings))
    }
    if (path === '/api/user/mail/send-now') {
      if (options.afterSend) settings = options.afterSend
      return Promise.resolve(options.sendNow?.(body ?? {}) ?? jsonResponse({ ...settings, attached: true }))
    }
    if (path === '/api/backups/passphrase') {
      if (method === 'GET') return Promise.resolve(jsonResponse({ set: passphraseSet, key_generation: passphraseSet ? 1 : 0 }))
      passphraseSet = true
      return Promise.resolve(jsonResponse({ set: true, key_generation: 1 }))
    }
    if (path === '/api/backups') return Promise.resolve(jsonResponse({ items: [], offsite_state: 'not_set' }))
    if (path === '/api/offsite') return Promise.resolve(jsonResponse({ status: 'off' }))
    if (path === '/api/offsite/status') {
      return Promise.resolve(jsonResponse({ running: false, pending: false }))
    }
    throw new Error(`unexpected fetch to ${method} ${path}`)
  })
  vi.stubGlobal('fetch', fetchMock)
  return {
    calls,
    mailWrites: () => calls.filter((c) => c.path === '/api/user/mail' && c.method === 'PUT'),
    sends: () => calls.filter((c) => c.path === '/api/user/mail/send-now'),
  }
}

function renderCard() {
  return render(
    <ToastProvider>
      <Backup />
    </ToastProvider>,
  )
}

const modeSelect = () => screen.findByRole('combobox', { name: text.modeLabel })
const alertsBox = () => screen.findByRole('checkbox', { name: text.alertsLabel })

describe('the mail settings on the Cadangan card', () => {
  it('shows nothing where the server sends no mail', async () => {
    const { calls } = stubServer({ mail: false })
    renderCard()
    await screen.findByText(copy.settings.backup.lastBackupNone)
    await waitFor(() => expect(calls.some((c) => c.path === '/api/user')).toBe(true))
    expect(screen.queryByText(text.heading)).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
    // Never asks for settings the server would refuse (409 mail_not_enabled).
    expect(calls.some((c) => c.path === '/api/user/mail')).toBe(false)
  })

  // #1067: a failed read must not look like a server that sends no mail.
  it('says it when who is signed in cannot be read, and Coba lagi reads it again', async () => {
    let fail = true
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL) => {
        const path = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
        if (path === '/api/user')
          return Promise.resolve(
            fail
              ? jsonResponse({ error: { code: 'internal_error', message: 'x' } }, 500)
              : jsonResponse({ id: 1, email: 'bendahara@example.org', created_at: 1, mail_enabled: false }),
          )
        if (path === '/api/backups') return Promise.resolve(jsonResponse({ items: [], offsite_state: 'not_set' }))
        if (path === '/api/backups/passphrase') return Promise.resolve(jsonResponse({ set: true, key_generation: 1 }))
        if (path === '/api/offsite') return Promise.resolve(jsonResponse({ status: 'off' }))
        return Promise.resolve(jsonResponse({}))
      }),
    )
    const user = userEvent.setup()
    renderCard()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(text.readFailed)
    expect(screen.queryByText(text.heading)).toBeNull()

    fail = false
    await user.click(within(alert).getByRole('button', { name: copy.common.retry }))
    await waitFor(() => expect(screen.queryByText(text.readFailed)).toBeNull())
    expect(screen.queryByText(text.heading)).toBeNull()
  })

  it('has its heading and words, after the Frasa sandi row and before the list', async () => {
    stubServer({})
    renderCard()
    expect(await screen.findByText(text.heading)).toBeInTheDocument()
    expect(screen.getByText(text.body)).toBeInTheDocument()
    expect(screen.getByText(text.alertsHint)).toBeInTheDocument()
    expect(screen.getByText(text.modeHint)).toBeInTheDocument()
    expect(await alertsBox()).toBeChecked()
    expect(await modeSelect()).toHaveTextContent(text.modeOff)

    const row = await screen.findByRole('button', { name: `${pass.changeVerb} ${pass.rowLabel} ${pass.rowSet}` })
    const heading = screen.getByText(text.heading)
    const listHeading = screen.getByText(copy.settings.backup.autoHeading)
    expect(row.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(heading.compareDocumentPosition(listHeading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('offers Tidak, Setiap hari and Setiap minggu', async () => {
    stubServer({})
    renderCard()
    await modeSelect()
    const listbox = await openSelect(text.modeLabel)
    expect(
      within(listbox)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual([text.modeOff, text.modeDaily, text.modeWeekly])
  })

  it('says it was never mailed, and shows no failure line, with no marks', async () => {
    stubServer({})
    renderCard()
    expect(await screen.findByText(text.lastMailedNone)).toBeInTheDocument()
    expect(screen.queryByText(/^Gagal dikirim/)).toBeNull()
  })

  it('shows the last mailed time and the last failure in the fund zone', async () => {
    const mailedAt = '2026-12-20T03:04:05Z'
    const failedAt = '2026-12-21T06:07:08Z'
    stubServer({
      settings: { backup_alerts: true, backups_by_mail: 'daily', last_mailed_at: mailedAt, last_failure: { code: 'dial', at: failedAt } },
    })
    renderCard()
    expect(await screen.findByText(text.lastMailed(formatMailTime(mailedAt)))).toBeInTheDocument()
    expect(screen.getByText(text.lastFailure(formatMailTime(failedAt), text.reasons.cannotConnect))).toBeInTheDocument()
    expect(screen.queryByText(text.lastMailedNone)).toBeNull()
    expect(await modeSelect()).toHaveTextContent(text.modeDaily)
  })

  it('disables the select, with the reason, while no passphrase is set', async () => {
    stubServer({ passphraseSet: false })
    renderCard()
    expect(await modeSelect()).toBeDisabled()
    expect(await screen.findByText(text.needsPassphrase)).toBeInTheDocument()
    // The alerts switch has no such need.
    expect(await alertsBox()).toBeEnabled()
  })

  it('turns the select on, in place, when the passphrase is set from the dialog above', async () => {
    const { mailWrites } = stubServer({ passphraseSet: false })
    const user = userEvent.setup()
    renderCard()
    expect(await modeSelect()).toBeDisabled()

    await user.click(await screen.findByRole('button', { name: `${pass.setVerb} ${pass.rowLabel} ${pass.rowNotSet}` }))
    const dialog = await screen.findByRole('dialog', { name: pass.setTitle })
    await user.type(within(dialog).getByLabelText(pass.label), 'frasa-yang-panjang')
    await user.type(within(dialog).getByLabelText(pass.repeatLabel), 'frasa-yang-panjang')
    await user.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: pass.save }))

    await waitFor(() => expect(screen.getByRole('combobox', { name: text.modeLabel })).toBeEnabled())
    expect(screen.queryByText(text.needsPassphrase)).toBeNull()
    expect(mailWrites()).toHaveLength(0)
  })

  it('saves the alerts switch as soon as it is flipped, with no password', async () => {
    const { mailWrites } = stubServer({})
    const user = userEvent.setup()
    renderCard()
    await user.click(await alertsBox())

    await waitFor(() => expect(mailWrites()).toHaveLength(1))
    expect(mailWrites()[0].body).toEqual({ backup_alerts: false, backups_by_mail: 'off' })
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('checkbox', { name: text.alertsLabel })).not.toBeChecked())
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('asks the password to turn backups by mail on, and sends it with the choice', async () => {
    const { mailWrites } = stubServer({})
    const user = userEvent.setup()
    renderCard()
    await modeSelect()
    await chooseOption(text.modeLabel, text.modeDaily)

    const dialog = await screen.findByRole('dialog', { name: text.askTitle })
    expect(within(dialog).getByText(text.askBody)).toBeInTheDocument()
    // Nothing is sent before the password is typed.
    expect(mailWrites()).toHaveLength(0)
    expect(within(dialog).getByRole('button', { name: text.askConfirm })).toBeDisabled()

    await user.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: text.askConfirm }))

    await waitFor(() => expect(mailWrites()).toHaveLength(1))
    expect(mailWrites()[0].body).toEqual({ backup_alerts: true, backups_by_mail: 'daily', current_password: 'kata-sandi-saya' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByText(text.saved)).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: text.modeLabel })).toHaveTextContent(text.modeDaily)
  })

  it('keeps the dialog and the typed password, with the words, when the password is wrong', async () => {
    const wrong = jsonResponse({ error: { code: 'wrong_current_password', message: 'x' } }, 403)
    const { mailWrites } = stubServer({ putMail: () => wrong })
    const user = userEvent.setup()
    renderCard()
    await modeSelect()
    await chooseOption(text.modeLabel, text.modeWeekly)

    const dialog = await screen.findByRole('dialog', { name: text.askTitle })
    await user.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), 'salah')
    await user.click(within(dialog).getByRole('button', { name: text.askConfirm }))

    expect(await within(dialog).findByText(common.errors.wrong_current_password)).toBeInTheDocument()
    expect(within(dialog).getByLabelText(copy.settings.backup.passwordLabel)).toHaveValue('salah')
    expect(mailWrites()).toHaveLength(1)
    // The page behind the dialog is hidden from the tree, so it is looked up as such.
    expect(screen.getByRole('combobox', { name: text.modeLabel, hidden: true })).toHaveTextContent(text.modeOff)
  })

  it('asks no password to switch between cadences or to turn it off', async () => {
    const { mailWrites } = stubServer({ settings: { backup_alerts: true, backups_by_mail: 'daily' } })
    renderCard()
    await modeSelect()

    await chooseOption(text.modeLabel, text.modeWeekly)
    await waitFor(() => expect(mailWrites()).toHaveLength(1))
    expect(mailWrites()[0].body).toEqual({ backup_alerts: true, backups_by_mail: 'weekly' })
    expect(screen.queryByRole('dialog')).toBeNull()

    await chooseOption(text.modeLabel, text.modeOff)
    await waitFor(() => expect(mailWrites()).toHaveLength(2))
    expect(mailWrites()[1].body).toEqual({ backup_alerts: true, backups_by_mail: 'off' })
    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => expect(screen.getByRole('combobox', { name: text.modeLabel })).toHaveTextContent(text.modeOff))
  })

  it('words a refused save and leaves the choice where it was', async () => {
    const refused = jsonResponse({ error: { code: 'backups_by_mail_needs_passphrase', message: 'x' } }, 409)
    stubServer({ settings: { backup_alerts: true, backups_by_mail: 'daily' }, putMail: () => refused })
    renderCard()
    await modeSelect()
    await chooseOption(text.modeLabel, text.modeWeekly)

    expect(await screen.findByText(common.errors.backups_by_mail_needs_passphrase)).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: text.modeLabel })).toHaveTextContent(text.modeDaily)
  })

  it('lets a stranded mode be turned off even with no passphrase set', async () => {
    stubServer({ passphraseSet: false, settings: { backup_alerts: true, backups_by_mail: 'weekly' } })
    renderCard()
    expect(await modeSelect()).toBeEnabled()
  })
})

const sendButton = () => screen.findByRole('button', { name: text.sendNow })

/** Opens the send-now dialog, types the password and confirms. */
async function sendWith(password: string) {
  const user = userEvent.setup()
  await user.click(await sendButton())
  const dialog = await screen.findByRole('dialog', { name: text.sendNowTitle })
  await user.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), password)
  await user.click(within(dialog).getByRole('button', { name: text.sendNowConfirm }))
  return { user, dialog }
}

describe('send a backup now', () => {
  it.each(['off', 'daily', 'weekly'] as const)('has its button whatever the cadence: %s', async (mode) => {
    stubServer({ settings: { backup_alerts: true, backups_by_mail: mode } })
    renderCard()
    expect(await sendButton()).toBeEnabled()
  })

  it('disables the button while no passphrase is set, a stranded cadence included', async () => {
    stubServer({ passphraseSet: false, settings: { backup_alerts: true, backups_by_mail: 'daily' } })
    renderCard()
    expect(await sendButton()).toBeDisabled()
    expect(await screen.findByText(text.needsPassphrase)).toBeInTheDocument()
  })

  it('is not there where the server sends no mail', async () => {
    stubServer({ mail: false })
    renderCard()
    await screen.findByText(copy.settings.backup.lastBackupNone)
    expect(screen.queryByRole('button', { name: text.sendNow })).toBeNull()
  })

  it.each([
    [true, text.sent],
    [false, text.sentTooBig],
  ])('sends the password, and says what went (attached %s)', async (attached, toast) => {
    const mailedAt = '2026-12-22T01:02:03Z'
    const { sends } = stubServer({
      sendNow: () => jsonResponse({ backup_alerts: true, backups_by_mail: 'off', last_mailed_at: mailedAt, attached }),
    })
    renderCard()
    const user = userEvent.setup()
    await user.click(await sendButton())
    const dialog = await screen.findByRole('dialog', { name: text.sendNowTitle })
    expect(within(dialog).getByText(text.sendNowBody)).toBeInTheDocument()
    expect(sends()).toHaveLength(0)
    expect(within(dialog).getByRole('button', { name: text.sendNowConfirm })).toBeDisabled()

    await user.type(within(dialog).getByLabelText(copy.settings.backup.passwordLabel), 'kata-sandi-saya')
    await user.click(within(dialog).getByRole('button', { name: text.sendNowConfirm }))

    expect(await screen.findByText(toast)).toBeInTheDocument()
    expect(sends().map((c) => c.body)).toEqual([{ current_password: 'kata-sandi-saya' }])
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    // The card follows the answer.
    expect(screen.getByText(text.lastMailed(formatMailTime(mailedAt)))).toBeInTheDocument()
  })

  it('says it is sending while the server has not answered', async () => {
    let answer: (res: Response) => void = () => {}
    stubServer({ sendNow: () => new Promise<Response>((resolve) => (answer = resolve)) })
    renderCard()
    const { dialog } = await sendWith('kata-sandi-saya')
    expect(within(dialog).getByRole('button', { name: text.sendingNow })).toBeDisabled()
    answer(jsonResponse({ backup_alerts: true, backups_by_mail: 'off', attached: true }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it.each([
    ['wrong_current_password', 403],
    ['too_many_requests', 429],
    ['mail_not_enabled', 409],
    ['send_now_needs_passphrase', 409],
    ['send_now_no_backup', 409],
    ['send_now_in_progress', 409],
    ['send_now_too_soon', 429],
  ] as const)('words the refusal %s in the dialog', async (code, status) => {
    stubServer({ sendNow: () => jsonResponse({ error: { code, message: 'x' } }, status) })
    renderCard()
    const { dialog } = await sendWith('kata-sandi-saya')
    expect(await within(dialog).findByText(common.errors[code])).toBeInTheDocument()
    expect(within(dialog).getByLabelText(copy.settings.backup.passwordLabel)).toHaveValue('kata-sandi-saya')
  })

  it.each([
    ['dial', text.reasons.cannotConnect],
    ['timeout', text.reasons.cannotConnect],
    ['greeting', text.reasons.cannotConnect],
    ['starttls', text.reasons.serverSettings],
    ['auth_unsupported', text.reasons.serverSettings],
    ['auth', text.reasons.serverSettings],
    ['mail_from', text.reasons.serverSettings],
    ['rcpt', text.reasons.recipient],
    ['data', text.reasons.message],
    ['no_passphrase', text.reasons.noPassphrase],
    ['settings_unreadable', text.reasons.settingsUnreadable],
    ['backup_unprepared', text.reasons.backupUnprepared],
    ['unknown', text.reasons.other],
    ['canceled', text.reasons.other],
    ['invalid_message', text.reasons.other],
    ['a_code_from_later', text.reasons.other],
    ['constructor', text.reasons.other],
  ])('says why a send failed (%s), in the dialog and then on the card', async (code, sentence) => {
    const failedAt = '2026-12-21T06:07:08Z'
    stubServer({
      sendNow: () => jsonResponse({ error: { code: 'send_now_failed', message: 'x', category: code } }, 502),
      afterSend: { backup_alerts: true, backups_by_mail: 'off', last_failure: { code, at: failedAt } },
    })
    renderCard()
    const { dialog } = await sendWith('kata-sandi-saya')
    expect(await within(dialog).findByText(sentence)).toBeInTheDocument()
    expect(await screen.findByText(text.lastFailure(formatMailTime(failedAt), sentence))).toBeInTheDocument()
  })

  it('says the outcome is not known when the answer is lost, and reads the marks again', async () => {
    const mailedAt = '2026-12-22T01:02:03Z'
    stubServer({
      sendNow: () => Promise.reject(new TypeError('Failed to fetch')),
      afterSend: { backup_alerts: true, backups_by_mail: 'off', last_mailed_at: mailedAt },
    })
    renderCard()
    const { dialog } = await sendWith('kata-sandi-saya')
    expect(await within(dialog).findByText(common.errors.write_outcome_unknown)).toBeInTheDocument()
    expect(await screen.findByText(text.lastMailed(formatMailTime(mailedAt)))).toBeInTheDocument()
  })
})

describe('the mail error copy', () => {
  it('has words for the three codes this slice adds', () => {
    expect(common.errors.mail_not_enabled).toBe('Server ini belum diatur untuk mengirim email.')
    expect(common.errors.backups_by_mail_needs_passphrase).toBe('Atur frasa sandi dulu, lalu nyalakan cadangan lewat email.')
    expect(common.errors.send_now_needs_passphrase).toBe('Atur frasa sandi dulu, lalu kirim cadangan.')
  })
})
