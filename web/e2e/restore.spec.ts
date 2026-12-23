import type { Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { expect, logIn, seedPassword, test } from './fixtures'
import { expectAccessible } from './a11y'
import { cardButton } from './card'
import { openSettingsPage } from './settingsNav'

// Restore (ADR-012), driven through a real browser. vitest covers
// RestoreDialog's states against stubbed fetches; this proves what only the
// real server can - a zip downloaded from the Cadangan card goes back up
// through the hidden file input, the preview comes from the live database, the
// password is checked, every session is dropped, and the server-side list then
// offers the safety net the restore just wrote.
//
// Both restores are round trips: the first restores a backup of the state the
// instance is already in, the second restores the safety net that first
// restore wrote - the same state again, which the preview asserts. The login
// survives both - a restore never touches the live user row (ADR-012) - but
// every session does not, so each test signs in again afterwards.
//
// The server writes its dumps to its instance's backup directory
// (e2e/fixtures.ts), never the dev server's ./backups, so the list holds only
// this file's dumps.
test.describe('restore', () => {
  test.describe.configure({ mode: 'serial' })
  test.beforeAll(({ instance }) => instance.reset())

  const seedFundName = 'Kas RT Uji Coba'

  const backupText = copy.settings.backup
  const confirmText = copy.restoreConfirm

  async function openSettings(page: Page) {
    await openSettingsPage(page, 'backup')
  }

  // The preview is read off the live database, so a round trip names the
  // seeded fund as kept with nothing lost. Confirming drops every session and
  // reloads, which lands on the login screen.
  async function confirmRoundTrip(page: Page) {
    const dialog = page.getByRole('dialog', { name: confirmText.heading })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(confirmText.fundKeptSafe(seedFundName))).toBeVisible()

    await dialog.getByLabel(confirmText.passwordLabel).fill(seedPassword)
    await dialog.getByRole('button', { name: confirmText.confirm, exact: true }).click()

    await expect(page.getByRole('button', { name: copy.auth.login.submit })).toBeVisible()
  }

  test('restores an uploaded backup, then logs everyone out', { tag: '@smoke' }, async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await expect(page.getByText(copy.home.balanceHeading)).toBeVisible()
    await openSettings(page)
    await expectAccessible(page)

    // exact: every server-side row's download control is labelled "Unduh
    // cadangan <kind> <date>", which a substring match also hits.
    const downloadEvent = page.waitForEvent('download')
    await page.getByRole('button', { name: backupText.download, exact: true }).click()
    const zipPath = await (await downloadEvent).path()

    // The visible button only clicks this hidden input; Playwright sets the file
    // on the input, as receipts.spec.ts does for photos.
    await page.getByLabel(backupText.restoreLabel).and(page.locator('input[type="file"]')).setInputFiles(zipPath)
    await confirmRoundTrip(page)
  })

  test('restores the safety net the previous restore wrote, from the server-side list', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await expect(page.getByText(copy.home.balanceHeading)).toBeVisible()
    await openSettings(page)

    // The first test's restore wrote a pre-restore dump. The list is newest
    // first, so .first() is that one.
    await cardButton(page, backupText.rowVerb, backupText.rowMeta([backupText.kindPreRestore, backupText.rowWhere.server]))
      .first()
      .click()
    await page
      .getByRole('dialog', { name: backupText.detailTitle })
      .getByRole('button', { name: backupText.detailRestore, exact: true })
      .click()
    await confirmRoundTrip(page)

    // Still the same instance afterwards: the login works and home renders.
    // The restore dropped every session, so this is a fresh sign-in.
    await logIn(page)
    await page.goto('/')
    await expect(page.getByText(copy.home.balanceHeading)).toBeVisible()
  })
})
