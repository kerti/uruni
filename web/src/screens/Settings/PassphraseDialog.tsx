import { useState, type FormEvent } from 'react'
import { WarningCircle } from '@phosphor-icons/react'

import PasswordInput from '@/components/PasswordInput'
import ErrorState from '@/components/states/ErrorState'
import { useToast } from '@/components/toast/useToast'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { copy } from '@/copy/id'
import type { ApiError } from '@/lib/api'
import { clearBackupPassphrase, saveBackupPassphrase } from '@/lib/backupPassphrase'
import type { BackupPassphrase } from '@/lib/backupPassphrase'
import { useDemoMode } from '@/lib/demoMode'
import type { ErrorMessages } from '@/lib/errorCopy'
import { useWrite } from '@/lib/useApi'
import Field from '@/screens/Settings/Field'
import PasswordAsk from '@/screens/Settings/PasswordAsk'

const text = copy.settings.backup.passphrase

/** Words for a failed save: a 400 on the passphrase field says what the rule is. */
function saveMessages(error: ApiError): ErrorMessages {
  return error.code === 'invalid_argument' && error.field === 'passphrase' ? { invalid_argument: text.fieldError } : {}
}

/**
 * The backup passphrase's one dialog (ADR-058, #1011): set it, change it, or clear it. It is
 * opened from the Cadangan card's row and, in place, from the off-site form while none is set,
 * so both ask the same thing in the same words. Clearing is a step inside it, never a second
 * dialog over it (ADR-032): the dialog's title and body change and the password is asked with
 * the same field the downloads use (PasswordAsk).
 *
 * `onChanged` is told once a save or a clear has gone through, so the caller reads the state
 * again; the dialog then closes itself with `onClose`. The passphrase and the password are only ever
 * held here and are never shown again; the form mounts only while the dialog is open, so every
 * opening starts empty.
 */
export default function PassphraseDialog({
  open,
  isSet,
  onClose,
  onChanged,
}: {
  open: boolean
  isSet: boolean
  onClose: () => void
  onChanged: () => void
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent closeLabel={copy.common.close}>
        {open && <Steps isSet={isSet} onClose={onClose} onChanged={onChanged} />}
      </DialogContent>
    </Dialog>
  )
}

function Steps({ isSet, onClose, onChanged }: { isSet: boolean; onClose: () => void; onChanged: () => void }) {
  const [clearing, setClearing] = useState(false)
  const toast = useToast()

  return (
    <>
      <DialogHeader>
        <DialogTitle>{clearing ? text.clearTitle : isSet ? text.changeTitle : text.setTitle}</DialogTitle>
      </DialogHeader>
      {clearing ? (
        <PasswordAsk
          id="passphrase-clear-password"
          hint={text.clearBody}
          confirmLabel={text.clearConfirm}
          busyLabel={text.clearing}
          cancelLabel={copy.common.back}
          onSubmit={async (password) => {
            await clearBackupPassphrase(password)
            toast.success(text.cleared)
            onChanged()
            onClose()
          }}
          onCancel={() => setClearing(false)}
        />
      ) : (
        <EditForm
          isSet={isSet}
          onClear={() => setClearing(true)}
          onSaved={() => {
            toast.success(text.saved)
            onChanged()
            onClose()
          }}
        />
      )}
    </>
  )
}

function EditForm({ isSet, onClear, onSaved }: { isSet: boolean; onClear: () => void; onSaved: () => void }) {
  const [state, run] = useWrite<BackupPassphrase>(null)
  const [passphrase, setPassphrase] = useState('')
  const [repeat, setRepeat] = useState('')
  const [current, setCurrent] = useState('')
  const [mismatch, setMismatch] = useState(false)
  const demo = useDemoMode()

  const busy = state.status === 'loading'
  const ready = passphrase !== '' && current !== ''

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (demo || busy || !ready) return
    if (passphrase !== repeat) {
      setMismatch(true)
      return
    }
    setMismatch(false)
    void run(async () => {
      const next = await saveBackupPassphrase(passphrase, current)
      onSaved()
      return next
    })
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      <p className="text-sm text-muted-foreground">{text.body}</p>
      {isSet && <p className="text-sm text-muted-foreground">{text.changeNote}</p>}
      <Field id="passphrase-new" label={text.label} hint={text.hint}>
        <PasswordInput
          id="passphrase-new"
          autoComplete="new-password"
          autoCapitalize="none"
          spellCheck={false}
          value={passphrase}
          onChange={(event) => {
            setPassphrase(event.target.value)
            setMismatch(false)
          }}
          disabled={busy}
        />
      </Field>
      <Field id="passphrase-repeat" label={text.repeatLabel}>
        <PasswordInput
          id="passphrase-repeat"
          autoComplete="new-password"
          autoCapitalize="none"
          spellCheck={false}
          value={repeat}
          onChange={(event) => {
            setRepeat(event.target.value)
            setMismatch(false)
          }}
          disabled={busy}
        />
      </Field>
      <Field id="passphrase-current" label={copy.settings.backup.passwordLabel}>
        <PasswordInput
          id="passphrase-current"
          autoComplete="current-password"
          required
          value={current}
          onChange={(event) => setCurrent(event.target.value)}
          disabled={busy}
        />
      </Field>

      {mismatch && (
        <p role="alert" className="flex items-center gap-2 text-attention-text">
          <WarningCircle aria-hidden="true" />
          {text.mismatch}
        </p>
      )}
      {demo && <p className="text-sm text-attention-text">{copy.common.errors.demo_offsite_locked}</p>}
      {state.status === 'error' && state.error && <ErrorState error={state.error} messages={saveMessages(state.error)} />}

      <DialogFooter className="mt-1">
        {isSet && (
          <Button type="button" variant="outline" size="lg" disabled={demo || busy} onClick={onClear}>
            {text.clear}
          </Button>
        )}
        <Button type="submit" size="lg" disabled={demo || busy || !ready}>
          {busy ? text.saving : text.save}
        </Button>
      </DialogFooter>
    </form>
  )
}
