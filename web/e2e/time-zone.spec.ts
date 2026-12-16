import type { Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { expect, test } from './fixtures'
import { chooseOption } from './popper'
import { openSettingsPage } from './settingsNav'

// The fund's time zone (ADR-041), end to end: chosen in Setup's first step,
// shown in Pengaturan's "Kas ini" section, changed there, and still the server's
// after a reload. What a zone does to a day or a month is exact in Go
// (ledger/time_zone_test.go, http/time_zone_test.go, backup/time_zone_test.go)
// and Vitest (lib/dates.test.ts, App.test.tsx); this walks only what needs a
// real browser against the real server: the themed Select, the form on the
// page (ADR-055), and the round trip through POST /api/setup and PATCH /api/fund.

const email = 'bendahara-zona@e2e.uruni.test'
const password = 'kata-sandi-zona'
const fundName = 'Kas RT Zona Waktu'

const zones = copy.timeZone

/** Opens the zone field and taps one option, by the start of its label (an
 * option's accessible name carries its example line too). */
async function chooseZone(page: Page, zone: keyof typeof zones.options) {
  await chooseOption(page, zones.label, new RegExp(`^${zones.options[zone].label}`))
}

test.describe("the fund's time zone", () => {
  test.describe.configure({ mode: 'serial' })
  test.beforeAll(({ instance }) => instance.reset({ seed: false }))

  test('is chosen in Setup and shown in Pengaturan', async ({ page }) => {
    await page.goto('/')
    await page.getByLabel(copy.auth.register.emailLabel).fill(email)
    await page.getByLabel(copy.auth.register.passwordLabel, { exact: true }).fill(password)
    await page.getByRole('button', { name: copy.auth.register.submit }).click()

    await expect(page.getByText(copy.setup.stepLabel(1))).toBeVisible()
    await page.getByLabel(copy.setup.fund.nameLabel).fill(fundName)
    await expect(page.getByText(zones.setupHint)).toBeVisible()
    await chooseZone(page, 'Asia/Makassar')
    await expect(page.getByRole('combobox', { name: zones.label })).toHaveText(zones.options['Asia/Makassar'].label)
    await page.getByRole('button', { name: copy.setup.next }).click()

    await expect(page.getByText(copy.setup.stepLabel(2))).toBeVisible()
    await page.getByRole('button', { name: copy.setup.next }).click()
    await expect(page.getByText(copy.setup.stepLabel(3))).toBeVisible()
    await page.getByRole('button', { name: copy.setup.next }).click()
    await expect(page.getByText(copy.setup.stepLabel(4))).toBeVisible()
    await page.getByRole('button', { name: copy.setup.roster.skip }).click()
    await expect(page.getByRole('heading', { level: 1, name: fundName })).toBeVisible()

    await openSettingsPage(page, 'fund')
    await expect(page.getByRole('heading', { name: copy.settings.fund.heading })).toBeVisible()
    await expect(page.getByLabel(copy.settings.fund.nameLabel)).toHaveValue(fundName)
    await expect(page.getByRole('combobox', { name: zones.label })).toHaveText(zones.options['Asia/Makassar'].label)
  })

  test('is changed from Pengaturan, with no confirm step, and survives a reload', async ({ page }) => {
    await page.goto('/')
    await page.getByLabel(copy.auth.login.emailLabel).fill(email)
    await page.getByLabel(copy.auth.login.passwordLabel, { exact: true }).fill(password)
    await page.getByRole('button', { name: copy.auth.login.submit }).click()
    await expect(page.getByRole('heading', { level: 1, name: fundName })).toBeVisible()

    await openSettingsPage(page, 'fund')
    // A field of the page's one form (ADR-055), with its hint and no dialog.
    await expect(page.getByText(copy.settings.fund.zone.hint)).toBeVisible()
    const save = page.getByRole('button', { name: copy.settings.fund.save })
    await expect(save).toBeDisabled()
    await chooseZone(page, 'Asia/Jayapura')
    await save.click()
    await expect(page.getByText(copy.settings.fund.zone.saved)).toBeVisible()

    const zoneField = page.getByRole('combobox', { name: zones.label })
    await expect(zoneField).toHaveText(zones.options['Asia/Jayapura'].label)

    // The server's zone, not only the screen's: a fresh load says it too, and
    // setting the old one back is the same two taps.
    await page.reload()
    await expect(zoneField).toHaveText(zones.options['Asia/Jayapura'].label)
    await chooseZone(page, 'Asia/Makassar')
    await save.click()
    await expect(zoneField).toHaveText(zones.options['Asia/Makassar'].label)
  })
})
