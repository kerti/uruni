import { useEffect, useState, type FormEvent } from 'react'
import SectionLabel from '@/components/SectionLabel'
import SectionDivider from '@/components/SectionDivider'
import { WarningCircle } from '@phosphor-icons/react'

import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import PasswordInput from '@/components/PasswordInput'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useToast } from '@/components/toast/useToast'
import { copy } from '@/copy/id'
import { changeEmail, changePassword, getUser } from '@/lib/auth'
import { useDemoMode } from '@/lib/demoMode'
import { parseDialogTarget } from '@/lib/dialogTarget'
import { hasCode } from '@/lib/errorCopy'
import { useApi, useWrite } from '@/lib/useApi'
import { useDialogParam } from '@/lib/useDialogParam'
import type { CurrentUser } from '@/lib/auth'

const text = copy.settings.user

// The floor internal/auth/auth.go's MinPasswordLength enforces, as Register.tsx
// names it: the server is the real guard, this only saves a round trip.
const MIN_PASSWORD_LENGTH = 8

/** Puts the cursor back in a field by id: the one place a refusal sends her. */
function focusField(id: string) {
  document.getElementById(id)?.focus()
}

/**
 * The Akun bendahara page (#386): who is signed in, and the two edits to that
 * one login, each its own form in a named section with a hairline between
 * (ADR-055): Ubah email, then Ubah kata sandi. The instance still has a single
 * account (ADR-030); this changes it and adds no second one.
 *
 * Each form asks for the current password on its own: a borrowed, unlocked
 * phone should not be able to take the account over. Either one signs every
 * other device out and keeps this one. The email field starts empty, since a
 * change signs the other devices out and offering the current address back
 * would make an unchanged save look harmless.
 *
 * The password fields live here, above both forms, because a saved change of
 * either empties all of them (the other form's current password is now stale),
 * while `wrong_current_password` empties only that form's current password and
 * focuses it. Any other refusal keeps everything as typed.
 *
 * Old links at `?edit=user:email` / `?edit=user:password` still land here (the
 * index redirects them); there is no dialog to open, so the parameter is
 * dropped, replacing the history entry.
 */
export default function User() {
  const [loadState, loadRun] = useApi<CurrentUser>()
  const toast = useToast()
  const { value, clear } = useDialogParam()

  useEffect(() => {
    void loadRun(getUser)
  }, [loadRun])

  const user = loadState.data ?? null

  // 'user' is this section's prefix (dialogTarget.ts). Any `user:` value is a
  // dead link now: strip it once; a sibling's is never touched.
  const isOwn = parseDialogTarget('user', value).kind !== 'foreign'
  useEffect(() => {
    if (isOwn) clear()
  }, [value, isOwn, clear])

  const [emailCurrent, setEmailCurrent] = useState('')
  const [passwordCurrent, setPasswordCurrent] = useState('')
  const [passwordNew, setPasswordNew] = useState('')
  const [passwordRepeat, setPasswordRepeat] = useState('')

  function emptyPasswords() {
    setEmailCurrent('')
    setPasswordCurrent('')
    setPasswordNew('')
    setPasswordRepeat('')
  }

  return (
    // Independent sections a hairline apart, spaced as the golongan screen's (#319).
    <section className="flex flex-col gap-6">
      <div className="flex flex-col gap-1">
        <SectionLabel level={1}>{text.heading}</SectionLabel>
        {user && <p className="text-sm break-all text-muted-foreground">{text.body(user.email)}</p>}
      </div>

      {loadState.status === 'idle' || loadState.status === 'loading' ? (
        <Loading />
      ) : loadState.status === 'error' || user === null ? (
        loadState.error && <ErrorState error={loadState.error} onRetry={() => void loadRun(getUser)} />
      ) : (
        <>
          <section aria-label={text.email.title} className="flex flex-col gap-3">
            <SectionLabel>{text.email.title}</SectionLabel>
            <EmailForm
              currentEmail={user.email}
              current={emailCurrent}
              setCurrent={setEmailCurrent}
              onChanged={(updated) => {
                void loadRun(() => Promise.resolve(updated), { silent: true })
                emptyPasswords()
                toast.success(text.email.success)
              }}
            />
          </section>

          <SectionDivider />

          <section aria-label={text.password.title} className="flex flex-col gap-3">
            <SectionLabel>{text.password.title}</SectionLabel>
            <PasswordForm
              current={passwordCurrent}
              setCurrent={setPasswordCurrent}
              next={passwordNew}
              setNext={setPasswordNew}
              repeat={passwordRepeat}
              setRepeat={setPasswordRepeat}
              onChanged={() => {
                emptyPasswords()
                toast.success(text.password.success)
              }}
            />
          </section>
        </>
      )}
    </section>
  )
}

function EmailForm({
  currentEmail,
  current,
  setCurrent,
  onChanged,
}: {
  currentEmail: string
  current: string
  setCurrent: (value: string) => void
  onChanged: (user: CurrentUser) => void
}) {
  // changeEmail answers a lost response with a plain connection error
  // (lib/auth.ts, plainConnectionError), never write_outcome_unknown, so
  // there is no unknown outcome to re-read for.
  const [state, run] = useWrite<CurrentUser>(null)
  const [email, setEmail] = useState('')
  const demo = useDemoMode()

  const busy = state.status === 'loading'
  const trimmed = email.trim()
  // The server stores the address lowercased; an address that differs only in
  // case is the same one, and saving it would sign the other devices out for nothing.
  const same = trimmed.toLowerCase() === currentEmail.toLowerCase()
  const ready = !demo && !busy && trimmed !== '' && !same && current !== ''

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!ready) return
    void run(async () => {
      try {
        const updated = await changeEmail(email, current)
        setEmail('')
        onChanged(updated)
        return updated
      } catch (err) {
        if (hasCode(err, 'wrong_current_password')) {
          setCurrent('')
          focusField('user-email-current')
        }
        throw err
      }
    })
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="user-email-new">{text.email.newLabel}</Label>
        <Input
          id="user-email-new"
          type="email"
          autoComplete="email"
          required
          value={email}
          onChange={(event) => setEmail(event.target.value)}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="user-email-current">{text.email.currentLabel}</Label>
        <PasswordInput
          id="user-email-current"
          autoComplete="current-password"
          required
          value={current}
          onChange={(event) => setCurrent(event.target.value)}
        />
      </div>
      <p className="text-sm text-muted-foreground">{text.email.note}</p>
      {demo && <p className="text-sm text-attention-text">{text.email.demoLocked}</p>}
      {state.status === 'error' && state.error && <ErrorState error={state.error} />}
      <Button type="submit" size="lg" className="self-end" disabled={!ready}>
        {busy ? text.email.saving : text.email.save}
      </Button>
    </form>
  )
}

function PasswordForm({
  current,
  setCurrent,
  next,
  setNext,
  repeat,
  setRepeat,
  onChanged,
}: {
  current: string
  setCurrent: (value: string) => void
  next: string
  setNext: (value: string) => void
  repeat: string
  setRepeat: (value: string) => void
  onChanged: () => void
}) {
  // Nothing on the page shows the password, so there is nothing to re-read.
  const [state, run] = useWrite<void>(null)
  const [localError, setLocalError] = useState<'short' | 'mismatch' | null>(null)
  const demo = useDemoMode()

  const busy = state.status === 'loading'

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (demo || current === '' || next === '' || repeat === '') return

    // Checked before the request leaves the browser: neither needs the server,
    // and a wrong guess at the current password is rate limited, so a typo in
    // the new one should not cost an attempt. The server enforces the length
    // itself; it never sees the repeat.
    if (next.length < MIN_PASSWORD_LENGTH) {
      setLocalError('short')
      return
    }
    if (next !== repeat) {
      setLocalError('mismatch')
      return
    }
    setLocalError(null)

    void run(async () => {
      try {
        await changePassword(next, current)
      } catch (err) {
        if (hasCode(err, 'wrong_current_password')) {
          setCurrent('')
          focusField('user-password-current')
        }
        throw err
      }
      onChanged()
    })
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="user-password-current">{text.password.currentLabel}</Label>
        <PasswordInput
          id="user-password-current"
          autoComplete="current-password"
          required
          value={current}
          onChange={(event) => setCurrent(event.target.value)}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="user-password-new">{text.password.newLabel}</Label>
        <PasswordInput
          id="user-password-new"
          autoComplete="new-password"
          required
          value={next}
          onChange={(event) => {
            setNext(event.target.value)
            setLocalError(null)
          }}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="user-password-repeat">{text.password.repeatLabel}</Label>
        <PasswordInput
          id="user-password-repeat"
          autoComplete="new-password"
          required
          value={repeat}
          onChange={(event) => {
            setRepeat(event.target.value)
            setLocalError(null)
          }}
        />
      </div>
      <p className="text-sm text-muted-foreground">{text.password.note}</p>
      {demo && <p className="text-sm text-attention-text">{text.password.demoLocked}</p>}
      {localError && (
        <p role="alert" className="flex items-center gap-2 text-attention-text">
          <WarningCircle aria-hidden="true" />
          {localError === 'short' ? copy.auth.register.passwordTooShort : text.password.mismatch}
        </p>
      )}
      {state.status === 'error' && state.error && <ErrorState error={state.error} />}
      <Button type="submit" size="lg" className="self-end" disabled={demo || busy || current === '' || next === '' || repeat === ''}>
        {busy ? text.password.saving : text.password.save}
      </Button>
    </form>
  )
}
