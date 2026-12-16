import { useEffect, useState, type FormEvent } from 'react'
import SectionLabel from '@/components/SectionLabel'

import { Button } from '@/components/ui/button'
import { useToast } from '@/components/toast/useToast'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import ErrorState from '@/components/states/ErrorState'
import TimeZoneField from '@/components/TimeZoneField'
import { copy } from '@/copy/id'
import { parseDialogTarget } from '@/lib/dialogTarget'
import { type Fund, updateFund } from '@/lib/fund'
import { useWrite } from '@/lib/useApi'
import { isTimeZone, DEFAULT_TIME_ZONE } from '@/lib/timeZones'
import { useDialogParam } from '@/lib/useDialogParam'
import { useResetWhen } from '@/lib/useResetWhen'

const text = copy.settings.fund

/**
 * The kas's own settings, "Nama dan zona waktu": one form on the page with the
 * name and the time zone, filled with the current values, and one Simpan
 * (ADR-055; the setup wizard promises both - "bisa diganti nanti kalau perlu").
 * `PATCH /api/fund` takes both fields, so one form is one write, and it sends
 * only what changed; nothing changed sends nothing.
 *
 * The name is a display label: it heads every screen and the public report,
 * and nothing posted references it, so a rename rewrites no history. It does
 * not touch the report's slug, the address she may have shared; replacing that
 * is its own decision (Laporan publik's "Buat tautan baru"), not a side effect
 * of fixing a typo.
 *
 * A zone change rewrites nothing either (ADR-041): every day and month is read
 * from it, so setting the old zone back restores every earlier reading, and
 * there is no confirm step.
 *
 * The fund is App.tsx's, read once at boot and passed down rather than fetched
 * again here. `onChanged` hands a saved fund back to it, which updates Shell's
 * header and this form together; `refresh` re-reads it after a write whose
 * outcome is unknown.
 *
 * Old links at `?edit=fund:name` / `?edit=fund:time_zone` still land here (the
 * index redirects them); there is no dialog to open any more, so the parameter
 * is dropped, replacing the history entry.
 */
export default function FundName({
  fund,
  onChanged,
  refresh,
}: {
  fund: Fund
  onChanged: (fund: Fund) => void
  refresh: () => Promise<void>
}) {
  const { value, clear } = useDialogParam()
  const toast = useToast()
  const [state, run] = useWrite<Fund>(refresh)

  const savedZone = isTimeZone(fund.time_zone) ? fund.time_zone : DEFAULT_TIME_ZONE
  const [name, setName] = useState(fund.name)
  const [zone, setZone] = useState<string>(savedZone)
  // Follow the saved fund (the save's own answer, or a re-read) during render,
  // never in an effect that could land after her next keystroke.
  useResetWhen(fund.name, () => setName(fund.name))
  useResetWhen(savedZone, () => setZone(savedZone))

  // Any `fund:` value is a dead link now: strip it once. A `foreign` value
  // belongs to a sibling section and is never touched.
  const isOwn = parseDialogTarget('fund', value).kind !== 'foreign'
  useEffect(() => {
    if (isOwn) clear()
  }, [value, isOwn, clear])

  const busy = state.status === 'loading'
  const trimmed = name.trim()
  const nameChanged = trimmed !== fund.name
  const zoneChanged = zone !== savedZone

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (trimmed === '' || (!nameChanged && !zoneChanged)) return
    void run(async () => {
      const updated = await updateFund({
        ...(nameChanged ? { name: trimmed } : {}),
        ...(zoneChanged ? { timeZone: zone } : {}),
      })
      onChanged(updated)
      toast.success(nameChanged && zoneChanged ? text.savedBoth : nameChanged ? text.saved : text.zone.saved)
      return updated
    })
  }

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel level={1}>{text.heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>

      <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="fund-name">{text.nameLabel}</Label>
          <Input id="fund-name" type="text" value={name} onChange={(event) => setName(event.target.value)} disabled={busy} />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="fund-time-zone">{copy.timeZone.label}</Label>
          <TimeZoneField id="fund-time-zone" value={zone} onChange={setZone} disabled={busy} />
          <p className="text-sm text-muted-foreground">{text.zone.hint}</p>
        </div>
        {state.status === 'error' && state.error && <ErrorState error={state.error} />}
        <Button type="submit" size="lg" className="self-end" disabled={busy || trimmed === '' || (!nameChanged && !zoneChanged)}>
          {busy ? text.saving : text.save}
        </Button>
      </form>
    </section>
  )
}
