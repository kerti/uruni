import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import { PaperPlaneTilt } from '@phosphor-icons/react'

import SubsectionLabel from '@/components/SubsectionLabel'
import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import { useToast } from '@/components/toast/useToast'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { copy } from '@/copy/id'
import { getUser } from '@/lib/auth'
import type { CurrentUser } from '@/lib/auth'
import { ApiError, WRITE_OUTCOME_UNKNOWN } from '@/lib/api'
import { formatMailTime, getMailSettings, mailFailureText, saveMailSettings, sendBackupNow } from '@/lib/mail'
import type { BackupsByMail, MailInput, MailSettings as MailSettingsWire } from '@/lib/mail'
import { useApi, useWrite } from '@/lib/useApi'
import PasswordDialog from '@/screens/Settings/PasswordDialog'

const text = copy.settings.backup.mail

const modes: { value: BackupsByMail; label: string }[] = [
  { value: 'off', label: text.modeOff },
  { value: 'daily', label: text.modeDaily },
  { value: 'weekly', label: text.modeWeekly },
]

/**
 * The treasurer's own mail settings on the Cadangan card (ADR-058, #1012), after the passphrase row:
 * whether she is told when a backup has trouble, whether the newest backup is mailed to her
 * daily or weekly, and a button that mails it now (#1014). Rendered only where the server sends mail (GET /api/user's `mail_enabled`),
 * so a server with none shows nothing here at all, and so does one whose answer could not be read.
 *
 * Two choices, each saved as soon as it is made: there is no free text and nothing to review, and a
 * Simpan button would only put the password ask a step further from the choice that needs it. Turning
 * backups by mail on from off asks the current password in a small dialog (PasswordDialog, the one the
 * downloads use) before anything is sent; every other change asks none, as the server does.
 *
 * `passphraseSet` is the card's own read of the backup passphrase (undefined until it is known). The
 * select is off while none is set, with the line that says why, so a set made in the dialog above
 * turns it on in place. It stays on if the mode is not off, so a stranded setting can still be turned off.
 * The send-now button is off while none is set, whatever the mode.
 */
export default function MailSettings({ passphraseSet }: { passphraseSet: boolean | undefined }) {
  const [userState, userRun] = useApi<CurrentUser>()

  useEffect(() => {
    void userRun(getUser)
  }, [userRun])

  // A failed read says so in the block's place, with a retry (#1067): it must not look like an instance
  // that sends no mail. A pending one shows nothing yet.
  if (userState.status === 'error' && userState.error) {
    return (
      <div className="border-t border-border pt-3">
        <ErrorState error={userState.error} sentence={text.readFailed} onRetry={() => void userRun(getUser)} />
      </div>
    )
  }
  if (userState.status !== 'success' || !userState.data?.mail_enabled) return null
  return <MailBody passphraseSet={passphraseSet} />
}

function MailBody({ passphraseSet }: { passphraseSet: boolean | undefined }) {
  const [state, run] = useApi<MailSettingsWire>()
  const toast = useToast()
  // What the server holds now: the last read, or the answer of the last save, whichever is newer.
  const [current, setCurrent] = useState<MailSettingsWire | null>(null)
  // The turn-on waiting for the password: the cadence she picked.
  const [asking, setAsking] = useState<'daily' | 'weekly' | null>(null)
  // The send-now dialog, and the words for why the last try in it failed.
  const [sending, setSending] = useState(false)
  const [sendFailure, setSendFailure] = useState('')

  const read = async () => {
    const settings = await getMailSettings()
    setCurrent(settings)
    return settings
  }

  useEffect(() => {
    void run(async () => {
      const settings = await getMailSettings()
      setCurrent(settings)
      return settings
    })
  }, [run])

  // After a write whose answer was lost, read again in place.
  const [write, runWrite] = useWrite<MailSettingsWire>(() => run(read, { silent: true }))

  if (state.status === 'idle' || state.status === 'loading') return <Loading />
  if (state.status === 'error' || !current) {
    return <Block>{state.error && <ErrorState error={state.error} onRetry={() => void run(read)} />}</Block>
  }

  const saving = write.status === 'loading'
  const modeLocked = passphraseSet === false && current.backups_by_mail === 'off'

  async function sendNow(password: string) {
    try {
      const { attached, ...next } = await sendBackupNow(password)
      setCurrent(next)
      toast.success(attached ? text.sent : text.sentTooBig)
    } catch (err) {
      if (err instanceof ApiError && (err.code === 'send_now_failed' || err.code === WRITE_OUTCOME_UNKNOWN)) {
        if (err.code === 'send_now_failed') setSendFailure(mailFailureText(err.category))
        // The server recorded the failure, or may have sent: read the marks again. A
        // read that fails too leaves the card as it was; the send's own error is shown.
        await read().catch((readErr) => console.warn('reload after a send failed', readErr))
      }
      throw err
    }
  }

  function save(input: MailInput) {
    void runWrite(async () => {
      const next = await saveMailSettings(input)
      setCurrent(next)
      toast.success(text.saved)
      return next
    })
  }

  return (
    <Block>
      <div className="flex flex-col gap-1">
        <label className="flex items-center gap-2 font-medium">
          <input
            type="checkbox"
            className="size-4 rounded border-input accent-primary"
            checked={current.backup_alerts}
            disabled={saving}
            onChange={(event) => save({ backup_alerts: event.target.checked, backups_by_mail: current.backups_by_mail })}
          />
          {text.alertsLabel}
        </label>
        <p className="text-sm text-muted-foreground">{text.alertsHint}</p>
      </div>

      <div className="flex flex-col gap-1.5">
        <Label htmlFor="mail-backups-by-mail">{text.modeLabel}</Label>
        <Select
          value={current.backups_by_mail}
          disabled={saving || modeLocked}
          onValueChange={(value) => {
            const next = value as BackupsByMail
            if (next === current.backups_by_mail) return
            // Off to a cadence is the one change that asks the password.
            if (current.backups_by_mail === 'off' && next !== 'off') setAsking(next)
            else save({ backup_alerts: current.backup_alerts, backups_by_mail: next })
          }}
        >
          <SelectTrigger id="mail-backups-by-mail">
            <SelectValue>{modes.find((m) => m.value === current.backups_by_mail)?.label}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {modes.map((m) => (
              <SelectItem key={m.value} value={m.value}>
                {m.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p className="text-sm text-muted-foreground">{text.modeHint}</p>
        {passphraseSet === false && <p className="text-sm text-muted-foreground">{text.needsPassphrase}</p>}
      </div>

      <Button
        type="button"
        variant="outline"
        size="lg"
        className="w-full justify-center gap-2"
        disabled={passphraseSet === false}
        onClick={() => setSending(true)}
      >
        <PaperPlaneTilt aria-hidden="true" />
        {text.sendNow}
      </Button>

      <div className="flex flex-col gap-1">
        <p className="text-sm text-muted-foreground">
          {current.last_mailed_at ? text.lastMailed(formatMailTime(current.last_mailed_at)) : text.lastMailedNone}
        </p>
        {current.last_failure && (
          <p className="text-sm text-attention-text">
            {text.lastFailure(formatMailTime(current.last_failure.at), mailFailureText(current.last_failure.code))}
          </p>
        )}
      </div>

      {write.status === 'error' && write.error && <ErrorState error={write.error} />}

      <PasswordDialog
        open={asking !== null}
        title={text.askTitle}
        body={text.askBody}
        confirmLabel={text.askConfirm}
        busyLabel={text.asking}
        onConfirm={async (password) => {
          if (asking === null) return
          const next = await saveMailSettings({ backup_alerts: current.backup_alerts, backups_by_mail: asking, current_password: password })
          setCurrent(next)
          toast.success(text.saved)
        }}
        onClose={() => setAsking(null)}
      />

      <PasswordDialog
        open={sending}
        title={text.sendNowTitle}
        body={text.sendNowBody}
        confirmLabel={text.sendNowConfirm}
        busyLabel={text.sendingNow}
        messages={{ send_now_failed: sendFailure }}
        onConfirm={sendNow}
        onClose={() => setSending(false)}
      />
    </Block>
  )
}

/** The section's frame: a hairline above, its small heading and what it is about, as the list below it has. */
function Block({ children }: { children: ReactNode }) {
  return (
    <div className="flex flex-col gap-3 border-t border-border pt-3">
      <div className="flex flex-col gap-1">
        <SubsectionLabel>{text.heading}</SubsectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>
      {children}
    </div>
  )
}
