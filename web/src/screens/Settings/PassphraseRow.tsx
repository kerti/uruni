import { useState } from 'react'

import { tappableCard } from '@/components/cardClasses'
import ErrorState from '@/components/states/ErrorState'
import { copy } from '@/copy/id'
import type { BackupPassphrase } from '@/lib/backupPassphrase'
import type { ApiState } from '@/lib/useApi'
import PassphraseDialog from '@/screens/Settings/PassphraseDialog'

const text = copy.settings.backup.passphrase

/**
 * The backup passphrase on the Cadangan card (ADR-058, #1011): one row, its name and whether it
 * is set, that opens the one dialog to set, change or clear it. The row's visible words are its
 * accessible name, after a verb only screen readers hear (the card-button pattern). A read that fails says so in the
 * row's place, with a retry (#1067): it must not look like "Belum diatur".
 *
 * The card reads the passphrase once (`state`) and tells this row and the mail settings below it, so both follow a
 * set or a clear made in the dialog; `onChanged` asks it to read again.
 */
export default function PassphraseRow({ state, onChanged }: { state: ApiState<BackupPassphrase>; onChanged: () => void }) {
  const [open, setOpen] = useState(false)

  if (state.status === 'error' && state.error) return <ErrorState error={state.error} sentence={text.readFailed} onRetry={onChanged} />
  if (state.status !== 'success' || !state.data) return null
  const isSet = state.data.set

  return (
    <>
      <button type="button" onClick={() => setOpen(true)} className={`flex items-center justify-between gap-3 ${tappableCard}`}>
        <span>
          <span className="sr-only">{isSet ? text.changeVerb : text.setVerb}</span> {text.rowLabel}
        </span>{' '}
        <span className="text-sm text-muted-foreground">{isSet ? text.rowSet : text.rowNotSet}</span>
      </button>
      <PassphraseDialog open={open} isSet={isSet} onClose={() => setOpen(false)} onChanged={onChanged} />
    </>
  )
}
