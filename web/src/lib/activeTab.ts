/**
 * Which footer tab a URL belongs to (Shell.tsx). Kept out of the component
 * file so Shell exports only its component (fast refresh).
 */

/**
 * Screens outside the five tabs' own paths, each lit as the tab it belongs to:
 * the one its back link or Done returns to. Without this the golongan screen
 * (one level under Pengaturan, ADR-054) lit nothing (#972). Redirect-only
 * paths (`/reimbursements/settle`, `/dues/payment`, ...) land on a tab route
 * and need no entry.
 */
const ownedBy: ReadonlyArray<readonly [path: string, tab: string]> = [
  ['/dues-tiers', '/settings'], // back to Kategori iuran
  ['/dues', '/history'], // the status matrix, back to Riwayat -> Iuran
  ['/reimbursements', '/history'], // the correction screen, back to Riwayat -> Talangan
  ['/incidentals', '/'], // amplop detail and the closed list open from Beranda (ADR-047)
  ['/reconcile', '/'], // cek kas starts from Beranda's banner and returns there
]

/** `path` itself or anything under it, by whole segment (`/dues` never claims `/dues-tiers`). */
function within(pathname: string, path: string) {
  return path === '/' ? pathname === '/' : pathname === path || pathname.startsWith(`${path}/`)
}

/** The tab the URL belongs to: a tab's own tree first, then `ownedBy`. Read
 * from the URL alone, so a deep link and a back button land on the right tab. */
export function activeTab(pathname: string, tabs: readonly string[]): string | null {
  const own = tabs.find((tab) => within(pathname, tab))
  if (own !== undefined) return own
  return ownedBy.find(([path]) => within(pathname, path))?.[1] ?? null
}
