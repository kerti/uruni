import type { Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { expect } from './fixtures'

/** The sub-pages of Pengaturan (ADR-054), by the path segment that names them. */
export type SettingsSection = 'fund' | 'locations' | 'pass-through' | 'dues-tiers' | 'report' | 'account' | 'backup' | 'offsite'

/**
 * Pengaturan is an index of rows, one per section: from wherever she is, go to
 * the index through the footer and open the row for `section`. The row is found by
 * its address, not its name, because a row's name carries its state and
 * "Cadangan" is the front of "Cadangan di luar server".
 */
export async function openSettingsPage(page: Page, section: SettingsSection): Promise<void> {
  await page.getByRole('link', { name: copy.shell.nav.settings }).click()
  await expect(page.getByRole('heading', { name: copy.settings.heading })).toBeVisible()
  await page.locator(`a[href="/settings/${section}"]`).click()
  await expect(page).toHaveURL(new RegExp(`/settings/${section}$`))
}

/** The same, for a test that starts from a cold URL rather than the footer. */
export async function gotoSettingsPage(page: Page, section: SettingsSection): Promise<void> {
  await page.goto(`/settings/${section}`)
  await expect(page.getByRole('button', { name: copy.settings.index.back })).toBeVisible()
}
