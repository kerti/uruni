import { useEffect, useState } from 'react'

import { tappableCard } from '@/components/cardClasses'
import { copy } from '@/copy/id'
import { getBackupPassphrase } from '@/lib/backupPassphrase'
import type { BackupPassphrase } from '@/lib/backupPassphrase'
import { useApi } from '@/lib/useApi'
import PassphraseDialog from '@/screens/Settings/PassphraseDialog'

const text = copy.settings.backup.passphrase

/**
 * The backup passphrase on the Cadangan card (ADR-058, #1011): one row, its name and whether it
 * is set, that opens the one dialog to set, change or clear it. The row's visible words are its
 * accessible name, after a verb only screen readers hear (the card-button pattern). A read that fails leaves the row
 * out: this card is about something else, and the dialog's own save names a real error.
 */
export default function PassphraseRow() {
  const [state, run] = useApi<BackupPassphrase>()
  const [open, setOpen] = useState(false)

  useEffect(() => {
    void run(getBackupPassphrase)
  }, [run])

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
      <PassphraseDialog
        open={open}
        isSet={isSet}
        onClose={() => setOpen(false)}
        onChanged={() => void run(getBackupPassphrase, { silent: true })}
      />
    </>
  )
}
