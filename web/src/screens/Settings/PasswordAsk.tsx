import { useState, type FormEvent } from 'react'

import PasswordInput from '@/components/PasswordInput'
import ErrorState from '@/components/states/ErrorState'
import { Button } from '@/components/ui/button'
import { DialogFooter } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { copy } from '@/copy/id'
import type { ErrorMessages } from '@/lib/errorCopy'
import { useWrite } from '@/lib/useApi'

/**
 * The current-password ask the Cadangan card makes before a download or an undo (ADR-057
 * section 7): one field and its decision, as the form inside a dialog - either a dialog of
 * its own (PasswordDialog) or the body of the backup's detail dialog, never a dialog opened
 * over another (ADR-032). The password is only ever held here, and a refused try leaves it
 * typed so a slip is one fix away. `onSubmit` resolves when the work is done; a rejection is
 * shown under the field.
 */
export default function PasswordAsk({
  id,
  hint,
  confirmLabel,
  busyLabel,
  cancelLabel,
  messages,
  onSubmit,
  onCancel,
}: {
  id: string
  hint?: string
  confirmLabel: string
  busyLabel: string
  /** Tutup in a dialog of its own; Kembali where the form stands in for a dialog's actions. */
  cancelLabel: string
  /** This ask's own words for some error codes, ahead of the shared ones. */
  messages?: ErrorMessages
  onSubmit: (password: string) => Promise<void>
  onCancel: () => void
}) {
  const [password, setPassword] = useState('')
  // A download or an undo is its own answer: nothing on screen goes stale, so nothing to re-read.
  const [state, run] = useWrite<void>(null)
  const busy = state.status === 'loading'

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (password === '' || busy) return
    void run(() => onSubmit(password))
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      {hint && <p className="text-sm text-muted-foreground">{hint}</p>}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={id}>{copy.settings.backup.passwordLabel}</Label>
        <PasswordInput
          id={id}
          autoComplete="current-password"
          // The step opens on purpose, so the field takes the keyboard at once.
          autoFocus
          required
          value={password}
          onChange={(event) => setPassword(event.target.value)}
          disabled={busy}
        />
      </div>
      {state.status === 'error' && state.error && <ErrorState error={state.error} messages={messages} />}
      <DialogFooter className="mt-1">
        <Button type="button" variant="outline" size="lg" disabled={busy} onClick={onCancel}>
          {cancelLabel}
        </Button>
        <Button type="submit" size="lg" disabled={busy || password === ''}>
          {busy ? busyLabel : confirmLabel}
        </Button>
      </DialogFooter>
    </form>
  )
}
