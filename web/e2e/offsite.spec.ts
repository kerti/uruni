import type { Locator, Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { expect, logIn, seedPassword, test } from './fixtures'
import { startFakeS3, type FakeS3 } from './fake-s3'
import { cardButton } from './card'
import { openSettingsPage } from './settingsNav'

// Off-site backups (ADR-053): Pengaturan's "Cadangan di luar server" pointed at a
// fake S3 on loopback (e2e/fake-s3.ts), then Tes koneksi there and Cadangkan sekarang
// on the Cadangan card (ADR-056 moved the button off the off-site card).
// The passphrase is its own setting (ADR-058): it is set in its dialog, here the one the
// off-site form opens in place while none is set, and changed from the Cadangan card's row.
// What only the real server proves: the settings file is written, the connection
// test round-trips an encrypted probe through the S3 client, and the uploader puts
// an age-locked dump in the bucket. Serial, one story on the seeded fixture.
//
// Whether the press ends as "uploaded_fresh", "uploaded_existing" or "nothing_new"
// depends on whether the save's own catch-up run got there first, so the spec
// accepts any of the three success lines and asserts on the bucket instead.

const text = copy.settings.offsite
const passText = copy.settings.backup.passphrase
const bucket = 'kas-uji'
const firstPassphrase = 'frasa-sandi-uji-coba'
const secondPassphrase = 'frasa-sandi-pengganti'
const backups = copy.settings.backup
const successLines = [backups.backupNowUploadedFresh, backups.backupNowUploadedExisting, backups.backupNowNothingNew]

test.describe('off-site backups', () => {
  test.describe.configure({ mode: 'serial' })
  test.beforeAll(({ instance }) => instance.reset())

  let s3: FakeS3
  test.beforeAll(async () => {
    s3 = await startFakeS3(bucket)
  })
  test.afterAll(async () => {
    await s3.close()
  })

  const offsiteCard = (page: Page): Locator => page.locator('section').filter({ has: page.getByLabel(text.endpointLabel) })
  const backupCard = (page: Page): Locator => page.locator('section').filter({ has: page.getByRole('button', { name: backups.download }) })
  const dumps = () => s3.keys().filter((key) => key.endsWith('.zip.age'))

  /** Fills the passphrase dialog (set or change) and saves it. */
  async function savePassphrase(page: Page, title: string, passphrase: string) {
    const dialog = page.getByRole('dialog', { name: title })
    await dialog.getByLabel(passText.label, { exact: true }).fill(passphrase)
    await dialog.getByLabel(passText.repeatLabel, { exact: true }).fill(passphrase)
    await dialog.getByLabel(backups.passwordLabel, { exact: true }).fill(seedPassword)
    await dialog.getByRole('button', { name: passText.save, exact: true }).click()
    await expect(dialog).toBeHidden()
  }

  test('saves the settings and tests the connection', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await openSettingsPage(page, 'backup')

    // Nothing set up: no off-site line on the Cadangan card.
    await expect(backupCard(page).getByText(/^Di luar server: /)).toHaveCount(0)
    // ...and the button is there anyway: without off-site storage its answer is the POST's own.
    await backupCard(page).getByRole('button', { name: backups.backupNow, exact: true }).click()
    await expect(
      backupCard(page)
        .getByText(backups.backupNowCreated, { exact: true })
        .or(backupCard(page).getByText(backups.backupNowUnchanged, { exact: true })),
    ).toBeVisible()
    // The row says none is set, and the off-site card asks for it before anything else.
    await expect(
      backupCard(page).getByRole('button', { name: `${passText.setVerb} ${passText.rowLabel} ${passText.rowNotSet}` }),
    ).toBeVisible()
    await openSettingsPage(page, 'offsite')
    await expect(page.getByText(text.passphraseNeeded)).toBeVisible()
    await expect(page.getByLabel(text.endpointLabel)).toHaveCount(0)
    await page.getByRole('button', { name: text.setPassphrase, exact: true }).click()
    await savePassphrase(page, passText.setTitle, firstPassphrase)
    await expect(page.getByText(text.passphraseNeeded)).toHaveCount(0)

    const card = offsiteCard(page)
    await card.getByLabel(text.endpointLabel).fill(s3.endpoint)
    await card.getByLabel(text.bucketLabel).fill(bucket)
    await card.getByLabel(text.regionLabel).fill('us-east-1')
    await card.getByRole('checkbox', { name: text.pathStyleLabel }).check()
    await card.getByLabel(text.accessKeyLabel, { exact: true }).fill('AKIAUJI')
    await card.getByLabel(text.secretKeyLabel, { exact: true }).fill('rahasia-uji-coba')
    await card.getByLabel(text.currentPasswordLabel).fill(seedPassword)
    await card.getByRole('button', { name: text.save, exact: true }).click()
    await expect(card.getByText(text.statusReady)).toBeVisible()

    await card.getByRole('button', { name: text.test, exact: true }).click()
    await expect(card.getByText(text.testOk)).toBeVisible()
    expect(s3.keys()).toContain('uruni-connection-test.age')
  })

  test('Cadangkan sekarang on the Cadangan card puts a locked dump in the bucket and says so', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await openSettingsPage(page, 'backup')

    const card = backupCard(page)
    await card.getByRole('button', { name: backups.backupNow, exact: true }).click()

    const line = card
      .getByRole('status')
      .filter({ hasText: new RegExp(successLines.map((l) => l.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')) })
    await expect(line).toBeVisible({ timeout: 30_000 })
    await expect.poll(() => dumps().length).toBeGreaterThan(0)

    await expect(card.getByText(/^Cadangan terakhir: /)).toBeVisible()
    await expect(card.getByText(/^Di luar server: \d/)).toBeVisible()
  })

  test('restores a bucket backup that the stored passphrase no longer opens, asking for the old one', async ({ page }) => {
    // Hold the bucket at what it has: the catch-up that follows a new passphrase would otherwise
    // re-upload every dump under the new generation, which the stored passphrase opens.
    s3.refusePuts(/\.k2\./)
    // A dump only the bucket holds: the list shows a bucket object only when no dump on the server
    // has its name, so a copy of a real one under another hash is the row to restore from.
    // The scheduled one (the seeded scheduled dump), whose row the click below looks for by its kind.
    const scheduled = dumps().find((key) => key.includes('-scheduled-'))!
    s3.copy(scheduled, scheduled.replace(/-[0-9a-f]{12}\.k1\.zip\.age$/, '-ffffffffffff.k1.zip.age'))

    await logIn(page)
    await page.goto('/')
    await openSettingsPage(page, 'backup')

    // Changing the passphrase is the Cadangan card's row: the same dialog, now titled Ganti.
    await backupCard(page)
      .getByRole('button', { name: `${passText.changeVerb} ${passText.rowLabel} ${passText.rowSet}` })
      .click()
    await savePassphrase(page, passText.changeTitle, secondPassphrase)
    expect(dumps().every((key) => key.includes('.k1.'))).toBe(true)

    const backups = copy.settings.backup
    await cardButton(page, backups.rowVerb, backups.rowMeta([backups.kindScheduled, backups.rowWhere.offsite])).click()
    await page.getByRole('dialog', { name: backups.detailTitle }).getByRole('button', { name: backups.detailRestore, exact: true }).click()

    const dialog = page.getByRole('dialog', { name: copy.restoreConfirm.heading })
    await expect(dialog.getByText(backups.passphraseHintBucket)).toBeVisible()
    await expect(dialog.getByLabel(backups.passphraseLabel)).toBeFocused()

    // A wrong one first: the field keeps what was typed.
    await dialog.getByLabel(backups.passphraseLabel).fill('bukan-frasa-yang-benar')
    await dialog.getByRole('button', { name: backups.passphraseOpen, exact: true }).click()
    await expect(dialog.getByText(copy.common.errors.restore_wrong_passphrase)).toBeVisible()

    await dialog.getByLabel(backups.passphraseLabel).fill(firstPassphrase)
    await dialog.getByRole('button', { name: backups.passphraseOpen, exact: true }).click()
    await expect(dialog.getByText(copy.restoreConfirm.fundKeptSafe('Kas RT Uji Coba'))).toBeVisible()

    await dialog.getByLabel(copy.restoreConfirm.passwordLabel).fill(seedPassword)
    await dialog.getByRole('button', { name: copy.restoreConfirm.confirm, exact: true }).click()
    // The restorer stays signed in (ADR-059): the page reloads on the card, which now offers the undo.
    await expect(page.getByRole('button', { name: backups.undoButton, exact: true })).toBeVisible()

    // The restore wrote its safety net first, and the instance still works.
    await expect(
      cardButton(page, backups.rowVerb, backups.rowMeta([backups.kindPreRestore, backups.rowWhere.server])).first(),
    ).toBeVisible()
  })
})
