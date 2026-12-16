import type { Locator, Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { expect, logIn, seedPassword, test } from './fixtures'
import { startFakeS3, type FakeS3 } from './fake-s3'

// Off-site backups (ADR-053): Pengaturan's "Cadangan di luar server" pointed at a
// fake S3 on loopback (e2e/fake-s3.ts), then Tes koneksi and Cadangkan sekarang.
// What only the real server proves: the settings file is written, the connection
// test round-trips an encrypted probe through the S3 client, and the uploader puts
// an age-locked dump in the bucket. Serial, one story on the seeded fixture.
//
// Whether the press ends as "uploaded_fresh", "uploaded_existing" or "nothing_new"
// depends on whether the save's own catch-up run got there first, so the spec
// accepts any of the three success lines and asserts on the bucket instead.

const text = copy.settings.offsite
const bucket = 'kas-uji'
const successLines = [text.backupNowUploadedFresh, text.backupNowUploadedExisting, text.backupNowNothingNew]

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
  const backupCard = (page: Page): Locator =>
    page.locator('section').filter({ has: page.getByRole('button', { name: copy.settings.backup.download }) })
  const dumps = () => s3.keys().filter((key) => key.endsWith('.zip.age'))

  test('saves the settings and tests the connection', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await page.getByRole('link', { name: copy.shell.nav.settings }).click()
    await expect(page.getByRole('heading', { name: copy.settings.heading })).toBeVisible()

    // Nothing set up: no off-site line on the Cadangan card.
    await expect(backupCard(page).getByText(copy.settings.backup.offsiteLabel)).toHaveCount(0)

    const card = offsiteCard(page)
    await card.getByLabel(text.endpointLabel).fill(s3.endpoint)
    await card.getByLabel(text.bucketLabel).fill(bucket)
    await card.getByLabel(text.regionLabel).fill('us-east-1')
    await card.getByRole('checkbox', { name: text.pathStyleLabel }).check()
    await card.getByLabel(text.accessKeyLabel, { exact: true }).fill('AKIAUJI')
    await card.getByLabel(text.secretKeyLabel, { exact: true }).fill('rahasia-uji-coba')
    await card.getByLabel(text.passphraseLabel, { exact: true }).fill('frasa-sandi-uji-coba')
    await card.getByLabel(text.passphraseRepeatLabel).fill('frasa-sandi-uji-coba')
    await card.getByLabel(text.currentPasswordLabel).fill(seedPassword)
    await card.getByRole('button', { name: text.save, exact: true }).click()
    await expect(card.getByText(text.statusReady)).toBeVisible()

    await card.getByRole('button', { name: text.test, exact: true }).click()
    await expect(card.getByText(text.testOk)).toBeVisible()
    expect(s3.keys()).toContain('uruni-connection-test.age')
  })

  test('Cadangkan sekarang puts a locked dump in the bucket and the Cadangan card says so', async ({ page }) => {
    await logIn(page)
    await page.goto('/')
    await page.getByRole('link', { name: copy.shell.nav.settings }).click()

    const card = offsiteCard(page)
    await card.getByRole('button', { name: text.backupNow, exact: true }).click()

    const line = card
      .getByRole('status')
      .filter({ hasText: new RegExp(successLines.map((l) => l.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')) })
    await expect(line).toBeVisible({ timeout: 30_000 })
    await expect.poll(() => dumps().length).toBeGreaterThan(0)

    await page.reload()
    await expect(backupCard(page).getByText(copy.settings.backup.offsiteLabel)).toBeVisible()
    await expect(backupCard(page).getByText(/^Terakhir terkirim /)).toBeVisible()
  })
})
