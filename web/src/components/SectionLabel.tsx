import type { ReactNode } from 'react'

import { Button } from '@/components/ui/button'

/**
 * The label that opens every section, on every screen - Beranda's balances
 * and activity, an amplop's, each of Pengaturan's settings, a dues tier's,
 * Anggota's roster, Riwayat's dues payments: led by the Sage dot of the logo's
 * vessel, in Forest, as the landing page opens its sections. One look for every
 * section, so a reader learns it once. A stretch inside a section takes
 * SubsectionLabel; a list's month divider and a disclosure's label are neither.
 *
 * `level` is 2 under a screen's own h1. A Pengaturan sub-page (ADR-054) is a
 * screen of one section, so there its label is the page's h1 and looks like
 * every other sub-screen's title (the golongan, an amplop): text-xl, no dot.
 *
 * `action` is the one link a section may carry at the label's right end
 * ("Lihat semua"), built here so it looks the same wherever it appears. It
 * gets its 44px from `touch-target` rather than its own height, so the label
 * row stays as tall as the label (#319) instead of min-h-11 pushing it 12px
 * further from what is above.
 */
export default function SectionLabel({
  children,
  action,
  level = 2,
}: {
  children: ReactNode
  action?: { label: string; onClick: () => void }
  level?: 1 | 2
}) {
  const Heading = level === 1 ? 'h1' : 'h2'
  const label = (
    <Heading
      className={
        level === 1
          ? 'text-xl font-semibold'
          : "flex items-center gap-2 text-base font-semibold text-primary before:size-2 before:shrink-0 before:rounded-full before:bg-accent before:content-['']"
      }
    >
      {children}
    </Heading>
  )
  if (!action) return label
  return (
    <div className="flex items-center justify-between gap-3">
      {label}
      <Button type="button" variant="link" className="touch-target h-auto p-0" onClick={action.onClick}>
        {action.label}
      </Button>
    </div>
  )
}
