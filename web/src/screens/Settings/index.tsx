import { useEffect } from 'react'
import { Link, Navigate, useLocation, useSearchParams } from 'react-router'

import RowChevron from '@/components/RowChevron'
import SectionLabel from '@/components/SectionLabel'
import { cardSurface } from '@/components/cardClasses'
import { copy } from '@/copy/id'
import { listAccounts } from '@/lib/accounts'
import { getUser } from '@/lib/auth'
import { listStoredBackups } from '@/lib/backup'
import { formatUnixSeconds } from '@/lib/dates'
import { listDuesTiers } from '@/lib/duesTiers'
import { getOffsite } from '@/lib/offsite'
import { listPurposes } from '@/lib/purposes'
import { useApi } from '@/lib/useApi'
import type { Fund } from '@/lib/fund'

const text = copy.settings.index

/**
 * The page each section's `?edit=` prefix belongs to. Old links, and any
 * address written before the sub-pages existed, arrive as
 * `/settings?edit=<prefix>:...`; the index sends them, parameter kept, to the
 * page that owns the dialog (ADR-054).
 */
const editPrefixPage: Record<string, string> = {
  fund: 'fund',
  location: 'locations',
  'pass-through': 'pass-through',
  tier: 'dues-tiers',
  report: 'report',
  user: 'account',
}

/** One row: the section's name, an optional state, and the chevron. The state
 * is part of the link's accessible name (it is visible text). Rows sit in their
 * group's one card, so the row carries the padding and the tap answer, and the
 * card's corners clip its hover fill. */
function IndexRow({ to, label, state, attention }: { to: string; label: string; state?: string; attention?: boolean }) {
  return (
    <li>
      <Link
        to={to}
        className="flex min-h-11 w-full items-center justify-between gap-3 px-4 py-3 text-left outline-none select-none transition-colors hover:bg-muted/40 focus-visible:bg-muted/40 focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:ring-inset active:bg-muted/40"
      >
        <span className="min-w-0 shrink-0">{label}</span>{' '}
        <span className="flex min-w-0 items-center gap-2">
          {state && (
            <span className={`min-w-0 truncate text-sm ${attention ? 'text-attention-text' : 'text-muted-foreground'}`}>{state}</span>
          )}
          <RowChevron />
        </span>
      </Link>
    </li>
  )
}

function Group({ heading, body, children }: { heading: string; body: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel>{heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{body}</p>
      </div>
      <ul className={`flex flex-col divide-y divide-foreground/10 overflow-hidden ${cardSurface}`}>{children}</ul>
    </section>
  )
}

/**
 * Pengaturan: an index of sub-pages (ADR-054, superseding the one stacked screen
 * of ADR-032). Four groups - Akun, Kas ini, Laporan, Cadangan - each a heading,
 * one sentence and one card of joined rows; a row is the section's name with a short state on the
 * right and opens the section's own page at `/settings/<section>`
 * (Settings/Pages.tsx). The footer's Pengaturan tab stays lit on every one.
 *
 * The index reads a little of each section to show its state, and a failed read
 * only leaves that row without one: this screen never shows an error about
 * something it merely summarises. Each page owns its data and its writes.
 *
 * `/settings?edit=<prefix>:...` redirects, replacing the entry, to the page that
 * owns the prefix; any other value stays here.
 */
export default function Settings({ fund }: { fund: Fund }) {
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const [accounts, runAccounts] = useApi<Awaited<ReturnType<typeof listAccounts>>>()
  const [purposes, runPurposes] = useApi<Awaited<ReturnType<typeof listPurposes>>>()
  const [tiers, runTiers] = useApi<Awaited<ReturnType<typeof listDuesTiers>>>()
  const [user, runUser] = useApi<Awaited<ReturnType<typeof getUser>>>()
  const [dumps, runDumps] = useApi<Awaited<ReturnType<typeof listStoredBackups>>>()
  const [offsite, runOffsite] = useApi<Awaited<ReturnType<typeof getOffsite>>>()

  useEffect(() => {
    void runAccounts(listAccounts)
    void runPurposes(() => listPurposes())
    void runTiers(listDuesTiers)
    void runUser(getUser)
    void runDumps(listStoredBackups)
    void runOffsite(getOffsite)
  }, [runAccounts, runPurposes, runTiers, runUser, runDumps, runOffsite])

  const edit = searchParams.get('edit')
  const prefix = edit === null ? '' : edit.slice(0, Math.max(edit.indexOf(':'), 0))
  const owner = Object.hasOwn(editPrefixPage, prefix) ? editPrefixPage[prefix] : undefined
  if (owner !== undefined) return <Navigate to={`/settings/${owner}${location.search}`} replace />

  const activeLocations = accounts.data?.filter((a) => a.inactive_on === null).length
  const passThrough = purposes.data?.filter((p) => p.kind === 'pass_through').length
  const newestDump = dumps.data?.items[0]
  const offsiteStatus = offsite.data?.status

  return (
    <div className="flex flex-col gap-6">
      <h1 className="text-xl font-semibold">{copy.settings.heading}</h1>

      <Group heading={text.groups.account.heading} body={text.groups.account.body}>
        <IndexRow to="/settings/account" label={copy.settings.user.heading} state={user.data?.email} />
      </Group>

      <Group heading={text.groups.fund.heading} body={text.groups.fund.body}>
        <IndexRow to="/settings/fund" label={copy.settings.fund.heading} state={fund.name} />
        <IndexRow
          to="/settings/locations"
          label={copy.settings.locations.heading}
          state={activeLocations === undefined ? undefined : text.locationsCount(activeLocations)}
        />
        <IndexRow
          to="/settings/pass-through"
          label={copy.settings.passThrough.heading}
          state={passThrough ? text.passThroughCount(passThrough) : undefined}
        />
        <IndexRow
          to="/settings/dues-tiers"
          label={copy.settings.tiers.heading}
          state={tiers.data === undefined ? undefined : text.tiersCount(tiers.data.length)}
        />
      </Group>

      <Group heading={text.groups.report.heading} body={text.groups.report.body}>
        <IndexRow to="/settings/report" label={copy.settings.report.heading} />
      </Group>

      <Group heading={text.groups.backup.heading} body={text.groups.backup.body}>
        <IndexRow
          to="/settings/backup"
          label={copy.settings.backup.heading}
          state={newestDump ? formatUnixSeconds(Date.parse(newestDump.taken_at) / 1000) : undefined}
        />
        <IndexRow
          to="/settings/offsite"
          label={copy.settings.offsite.heading}
          state={
            offsiteStatus === 'ready'
              ? text.offsiteReady
              : offsiteStatus === 'off'
                ? text.offsiteOff
                : offsiteStatus === 'needs_attention'
                  ? text.offsiteNeedsAttention
                  : undefined
          }
          attention={offsiteStatus === 'needs_attention'}
        />
      </Group>
    </div>
  )
}
