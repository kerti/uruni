import type { Page } from '@playwright/test'

import { copy } from '../src/copy/id'
import { seedPassword } from './fixtures'

/**
 * The full export from the Cadangan card: Unduh cadangan opens a small dialog that asks the
 * current password (ADR-057 section 7), and the zip is POSTed for with it. Returns the path of
 * the downloaded file. `password` defaults to the seeded one.
 */
export async function downloadFullBackup(page: Page, password: string = seedPassword): Promise<string> {
  const text = copy.settings.backup
  // exact: every server-side row's download control is labelled "Unduh cadangan <kind> <date>", which a
  // substring match also hits.
  await page.getByRole('button', { name: text.download, exact: true }).click()
  const dialog = page.getByRole('dialog', { name: text.download })
  await dialog.getByLabel(text.passwordLabel).fill(password)
  const downloadEvent = page.waitForEvent('download')
  await dialog.getByRole('button', { name: text.detailDownload, exact: true }).click()
  return (await downloadEvent).path()
}
