import type { APIRequestContext, Locator, Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { formatIDR } from '../src/lib/money'
import { expectAccessible } from './a11y'
import { expect, logIn, test } from './fixtures'
import { chooseMenuItem, chooseOption } from './popper'
import { cardButton } from './card'
import { gotoSettingsPage } from './settingsNav'

// The two ways money sits in the fund without being the fund's own. Talangan -
// a member's money paid for the kas (removing a claim, its receipt photo, what
// Beranda says the fund owes, the full list) - and Titipan, money held for
// someone else (made in Pengaturan, received and forwarded as two ordinary
// records, its own pos on Beranda and on the public report, renamed).
//
// Paging and search on the outstanding list live in browsing.spec.ts; this file adds
// the full list's search, where a settled claim is still found.
//
// Serial, one story on the seeded fixture (Tunai Rp1.000.000, Kas Utama, Warga
// Satu and Warga Dua). Claims are seeded over the API: the record form has its
// own journey in reimbursements.spec.ts.

// The same 8x8 JPEG receipts.spec.ts uploads: written by Go's own encoder, so
// the server's decoder is guaranteed to accept it.
const TINY_JPEG = Buffer.from(
  '/9j/2wCEAAYEBQYFBAYGBQYHBwYIChAKCgkJChQODwwQFxQYGBcUFhYaHSUfGhsjHBYWICwgIyYnKSopGR8tMC0oMCUoKSgBBwcHCggKEwoKEygaFhooKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKP/AABEIAAgACAMBIgACEQEDEQH/xAGiAAABBQEBAQEBAQAAAAAAAAAAAQIDBAUGBwgJCgsQAAIBAwMCBAMFBQQEAAABfQECAwAEEQUSITFBBhNRYQcicRQygZGhCCNCscEVUtHwJDNicoIJChYXGBkaJSYnKCkqNDU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6g4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2drh4uPk5ebn6Onq8fLz9PX29/j5+gEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoLEQACAQIEBAMEBwUEBAABAncAAQIDEQQFITEGEkFRB2FxEyIygQgUQpGhscEJIzNS8BVictEKFiQ04SXxFxgZGiYnKCkqNTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqCg4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2dri4+Tl5ufo6ery8/T19vf4+fr/2gAMAwEAAhEDEQA/APNqKKK1PnT/2Q==',
  'base64',
)

const titipan = 'Seragam Uji'
const titipanRenamed = 'Seragam Tim'

type Named = { id: number; name: string }

function jakartaToday(): string {
  return new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Jakarta' }).format(new Date())
}

async function api<T>(request: APIRequestContext, method: 'GET' | 'POST', path: string, data?: unknown): Promise<T> {
  const response = method === 'GET' ? await request.get(path) : await request.post(path, { data })
  expect(response.ok(), `${method} ${path} answered ${response.status()}: ${await response.text()}`).toBe(true)
  return (await response.json()) as T
}

async function byName(request: APIRequestContext, path: string, key: string, name: string): Promise<number> {
  const body = await api<Named[] | Record<string, Named[]>>(request, 'GET', path)
  const list = Array.isArray(body) ? body : body[key]
  const row = list.find((r) => r.name === name)
  if (!row) throw new Error(`${name} not found in GET ${path}`)
  return row.id
}

// Scoped to main: the footer's five tabs are list items too.
function rows(page: Page) {
  return page.getByRole('main').getByRole('listitem')
}

// A claim's card, by its note (an element of its own in the card).
function claim(page: Page, note: string) {
  return rows(page).filter({ has: page.getByText(note, { exact: true }) })
}

// The report's "Saldo per pos" list (reportText.PurposesLabel).
function reportPos(page: Page) {
  return page.locator('section').filter({ has: page.getByRole('heading', { name: 'Saldo per pos' }) })
}

function berandaRow(page: Page, name: string) {
  return page.getByRole('button', { name: new RegExp(`^${name}`) })
}

async function openTalangan(page: Page) {
  await page.getByRole('link', { name: copy.shell.nav.history }).click()
  await page.getByRole('link', { name: copy.history.tabs.reimbursements }).click()
  await expect(page.getByRole('checkbox', { name: copy.reimbursements.outstandingFilterLabel })).toBeChecked()
}

// A claim's card opens its detail (#768); every action lives there.
async function openClaimDetail(card: Locator, page: Page): Promise<Locator> {
  await card.getByRole('button', { name: /^Lihat rincian talangan/ }).click()
  const detail = page.getByRole('dialog', { name: copy.reimbursements.detail.heading })
  await expect(detail).toBeVisible()
  return detail
}

// The card's detail, then Hapus, which hands off to the delete dialog.
async function chooseHapus(card: Locator, page: Page) {
  const detail = await openClaimDetail(card, page)
  await detail.getByRole('button', { name: copy.reimbursements.actions.delete, exact: true }).click()
}

// The delete dialog (ADR-046), once Hapus has been chosen in the detail.
function deleteDialog(page: Page) {
  return page.getByRole('dialog', { name: copy.reimbursements.delete.dialogTitle })
}

// Hapus from the detail, then the dialog's own "Ya, hapus".
async function removeClaim(card: Locator, page: Page) {
  await chooseHapus(card, page)
  await deleteDialog(page).getByRole('button', { name: copy.reimbursements.delete.confirm, exact: true }).click()
}

// Catat -> Masuk or Keluar -> Pos -> amount -> Simpan; lands on Beranda.
async function recordForPos(page: Page, direction: 'in' | 'out', pos: string, amount: number) {
  await page.getByRole('link', { name: copy.shell.nav.record }).click()
  await expect(page.getByRole('heading', { name: copy.record.headingOut })).toBeVisible()
  await page.getByRole('button', { name: direction === 'in' ? copy.record.directionIn : copy.record.directionOut }).click()
  await chooseOption(page, copy.record.locationLabel, 'Tunai')
  await chooseOption(page, copy.record.purposeLabel, pos)
  await page.getByLabel(copy.record.amountLabel).fill(String(amount))
  await page.getByRole('button', { name: copy.record.submit }).click()
  await expect(page.getByText(direction === 'in' ? copy.record.successIn : copy.record.successOut)).toBeVisible()
}

test.describe('talangan and titipan', () => {
  test.describe.configure({ mode: 'serial' })
  test.beforeAll(({ instance }) => instance.reset())

  const salah = 'Salah catat'
  const terpal = 'Beli terpal'
  const galon = 'Beli galon'

  test('Beranda owes the members exactly what is unpaid, and a tap opens Talangan', async ({ page }) => {
    await logIn(page)
    const request = page.context().request
    const today = jakartaToday()
    const main = await byName(request, '/api/purposes', 'purposes', 'Kas Utama')
    const tunai = await byName(request, '/api/accounts', 'accounts', 'Tunai')
    const wargaSatu = await byName(request, '/api/members', 'members', 'Warga Satu')
    const wargaDua = await byName(request, '/api/members', 'members', 'Warga Dua')

    await api(request, 'POST', '/api/reimbursements', {
      member_id: wargaSatu,
      purpose_id: main,
      amount: 15_000,
      incurred_on: today,
      note: salah,
    })
    await api(request, 'POST', '/api/reimbursements', {
      member_id: wargaDua,
      purpose_id: main,
      amount: 40_000,
      incurred_on: today,
      note: terpal,
    })
    // A settled claim is not owed any more: it must not be in the total.
    const settled = await api<{ id: number }>(request, 'POST', '/api/reimbursements', {
      member_id: wargaSatu,
      purpose_id: main,
      amount: 9_000,
      incurred_on: today,
      note: galon,
    })
    await api(request, 'POST', `/api/reimbursements/${settled.id}/settle`, { account_id: tunai, occurred_on: today })

    await page.goto('/')
    const owed = page
      .getByRole('region', { name: copy.home.usableHeading })
      .getByRole('button', { name: new RegExp('^' + copy.home.owedToMembers) })
    await expect(owed).toBeVisible()
    await expect(owed).toContainText(formatIDR(55_000))

    await owed.click()
    await expect(page).toHaveURL(/\/history\/reimbursements$/)
    await expect(page.getByRole('checkbox', { name: copy.reimbursements.outstandingFilterLabel })).toBeChecked()
    await expect(claim(page, salah)).toBeVisible()
    await expect(claim(page, terpal)).toBeVisible()
    // The settled one is not on Belum dibayar.
    await expect(claim(page, galon)).toHaveCount(0)
    await expectAccessible(page)
  })

  test('the full list searches the whole history, a settled claim included', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await openTalangan(page)
    const search = page.getByRole('searchbox', { name: copy.history.reimbursements.searchLabel })

    // Belum dibayar: the settled claim is not there to be found.
    await search.fill('galon')
    await expect(page.getByText(copy.history.reimbursements.noResults('galon'))).toBeVisible()

    // Unticked: the same search finds it, marked Dibayar. The search survives
    // the filter change (it is in the URL).
    await page.getByRole('checkbox', { name: copy.reimbursements.outstandingFilterLabel }).uncheck()
    await expect(claim(page, galon)).toBeVisible()
    await expect(claim(page, galon).getByText(copy.reimbursements.status.settled)).toBeVisible()
    await expect(claim(page, terpal)).toHaveCount(0)

    // By member, across statuses.
    await search.fill('Warga Dua')
    await expect(claim(page, terpal)).toBeVisible()
    await expect(claim(page, galon)).toHaveCount(0)
  })

  test('a receipt added after the fact is viewed, and Hapus is refused until the photo is deleted', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await openTalangan(page)
    const card = claim(page, salah)

    // Attach: the detail offers to add, and the picker takes the photo there.
    const detail = await openClaimDetail(card, page)
    await detail.locator('input[type="file"]').setInputFiles({ name: 'nota.jpg', mimeType: 'image/jpeg', buffer: TINY_JPEG })
    await expect(detail.getByRole('button', { name: copy.receipts.viewReceipt })).toBeVisible()
    await detail.getByRole('button', { name: copy.common.close }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)

    // View: the detail hands off to the viewer, where the photo is read back
    // from the server and opens full screen.
    const dialog = page.getByRole('dialog', { name: copy.receipts.dialogHeading, exact: true })
    const photo = dialog.getByRole('button', { name: copy.receipts.zoomAria }).locator('img')
    await (await openClaimDetail(card, page)).getByRole('button', { name: copy.receipts.viewReceipt }).click()
    await expect(photo).toHaveCount(1)
    await dialog.getByRole('button', { name: copy.receipts.zoomAria }).click()
    await expect(page.getByRole('button', { name: copy.common.close }).last()).toBeVisible()
    await page.getByRole('button', { name: copy.common.close }).last().click()
    await expect(page.getByRole('dialog')).toHaveCount(1)
    await dialog.getByRole('button', { name: copy.common.close }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)

    // The card now carries the photo, in its accessible name.
    const countName = new RegExp(`1 ${copy.transactionDetail.receiptCountWord}`)
    await expect(card.getByRole('button', { name: countName })).toBeVisible()

    // Hapus while the photo is still on it: refused, with the fix named, and
    // the claim stays.
    await removeClaim(card, page)
    await expect(deleteDialog(page).getByRole('alert')).toContainText(copy.reimbursements.errors.referenced_by_other_records)
    await deleteDialog(page).getByRole('button', { name: copy.common.close, exact: true }).first().click()
    await expect(deleteDialog(page)).toHaveCount(0)
    await expect(card).toBeVisible()

    // Delete the photo behind its own confirm.
    await (await openClaimDetail(card, page)).getByRole('button', { name: copy.receipts.viewReceipt }).click()
    await expect(dialog).toBeVisible()
    await chooseMenuItem(page, dialog.getByRole('button', { name: copy.receipts.photoMenuAria }), copy.receipts.delete)
    await expect(dialog.getByText(copy.receipts.deleteConfirm)).toBeVisible()
    await dialog.getByRole('button', { name: copy.receipts.delete }).click()
    await expect(dialog.getByText(copy.receipts.emptyReimbursement)).toBeVisible()
    await expect(photo).toHaveCount(0)
    await dialog.getByRole('button', { name: copy.common.close }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(card.getByRole('button', { name: countName })).toHaveCount(0)
  })

  test('Hapus removes a claim entered by mistake, and Beranda owes less', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await openTalangan(page)
    const card = claim(page, salah)

    // Cancelled, the claim stays.
    await chooseHapus(card, page)
    await deleteDialog(page).getByRole('button', { name: copy.common.close, exact: true }).first().click()
    await expect(deleteDialog(page)).toHaveCount(0)
    await expect(card).toBeVisible()

    await removeClaim(card, page)
    await expect(page.getByText(copy.reimbursements.delete.success)).toBeVisible()
    await expect(card).toHaveCount(0)
    await expect(claim(page, terpal)).toBeVisible()

    await page.getByRole('link', { name: copy.shell.nav.home }).click()
    const owed = page
      .getByRole('region', { name: copy.home.usableHeading })
      .getByRole('button', { name: new RegExp('^' + copy.home.owedToMembers) })
    await expect(owed).toContainText(formatIDR(40_000))
  })

  // The report is public, so the URL is read from the logged-in Pengaturan card
  // and then navigated like any reader would.
  let reportPath = ''

  test('create a Titipan in Pengaturan; it starts at zero on Beranda', async ({ page }) => {
    await logIn(page)
    await gotoSettingsPage(page, 'pass-through')
    await page.getByRole('button', { name: copy.settings.passThrough.add }).click()
    const dialog = page.getByRole('dialog', { name: copy.settings.passThrough.add })
    await dialog.getByLabel(copy.settings.passThrough.nameLabel).fill(titipan)
    await dialog.getByRole('button', { name: copy.settings.passThrough.add }).click()
    await expect(dialog).toBeHidden()
    await expect(cardButton(page, copy.settings.passThrough.editVerb, titipan)).toBeVisible()

    await gotoSettingsPage(page, 'report')
    const card = page.locator('section').filter({ has: page.getByRole('heading', { name: copy.settings.report.heading }) })
    const href = await card.getByRole('link', { name: copy.settings.report.open }).getAttribute('href')
    expect(href).toMatch(/\/report\/[A-Za-z0-9]{22,}$/)
    reportPath = new URL(href ?? '').pathname

    await page.goto('/')
    await expect(page.getByText(copy.home.purposeBreakdownHeading)).toBeVisible()
    await expect(berandaRow(page, titipan)).toContainText(formatIDR(0))
    await expectAccessible(page)
  })

  test('receive money for it, then forward part of it: its own pos moves, the fund total follows', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await expect(page.getByText(copy.home.balanceHeading)).toBeVisible()
    const fundTotal = async () => (await api<{ fund_total: number }>(page.context().request, 'GET', '/api/balances')).fund_total

    // The kas stands at Rp1.000.000 less the settled Rp9.000 claim.
    // Masuk: held for someone else, but it counts in the kas while it sits there.
    await recordForPos(page, 'in', titipan, 250_000)
    await expect(berandaRow(page, titipan)).toContainText(formatIDR(250_000))
    expect(await fundTotal()).toBe(1_241_000)

    // Keluar: forwarded on.
    await recordForPos(page, 'out', titipan, 100_000)
    await expect(berandaRow(page, titipan)).toContainText(formatIDR(150_000))
    expect(await fundTotal()).toBe(1_141_000)
  })

  test('the public report lists the Titipan as its own pos', async ({ page }) => {
    await page.goto(reportPath)
    const pos = reportPos(page)
    const line = pos.getByRole('listitem').filter({ has: page.getByText(titipan, { exact: true }) })
    await expect(line).toHaveCount(1)
    await expect(line).toContainText(formatIDR(150_000))
  })

  test('rename it: the new name shows in Pengaturan, Beranda and the report, the money stays', async ({ page }) => {
    await logIn(page)
    await gotoSettingsPage(page, 'pass-through')
    await cardButton(page, copy.settings.passThrough.editVerb, titipan).click()
    const dialog = page.getByRole('dialog', { name: copy.settings.passThrough.editTitle })
    await dialog.getByLabel(copy.settings.passThrough.nameLabel).fill(titipanRenamed)
    await dialog.getByRole('button', { name: copy.settings.passThrough.save }).click()
    await expect(dialog).toBeHidden()
    await expect(cardButton(page, copy.settings.passThrough.editVerb, titipanRenamed)).toBeVisible()
    await expect(cardButton(page, copy.settings.passThrough.editVerb, titipan)).toHaveCount(0)

    await page.goto('/')
    await expect(berandaRow(page, titipanRenamed)).toContainText(formatIDR(150_000))
    await expect(berandaRow(page, titipan)).toHaveCount(0)

    await page.goto(reportPath)
    const pos = reportPos(page)
    const line = pos.getByRole('listitem').filter({ has: page.getByText(titipanRenamed, { exact: true }) })
    await expect(line).toContainText(formatIDR(150_000))
    await expect(pos.getByText(titipan, { exact: true })).toHaveCount(0)
  })
})
