import { useEffect, useRef, useState, type FormEvent } from 'react'
import { WarningCircle } from '@phosphor-icons/react'

import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import PasswordInput from '@/components/PasswordInput'
import SectionLabel from '@/components/SectionLabel'
import { useToast } from '@/components/toast/useToast'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { copy } from '@/copy/id'
import type { ApiError } from '@/lib/api'
import { useDemoMode } from '@/lib/demoMode'
import { errorText, hasCode, type ErrorMessages } from '@/lib/errorCopy'
import {
  OFFSITE_POLL_MS,
  backupNowOffsite,
  categoryText,
  runCategoryText,
  getOffsite,
  getOffsiteStatus,
  removeOffsite,
  saveOffsite,
  testOffsite,
} from '@/lib/offsite'
import type { OffsiteButtonResult, OffsiteSettings, OffsiteTestResult } from '@/lib/offsite'
import { useApi, useWrite } from '@/lib/useApi'

const text = copy.settings.offsite

/** What the line under the buttons says about Cadangkan sekarang. */
type NowLine = { kind: 'running' } | { kind: 'already_pending' } | { kind: 'not_set_up' } | { kind: 'result'; result: OffsiteButtonResult }

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

/** Words for a failed save: a 400 names its field; an unreachable bucket says so, then why. */
function saveMessages(error: ApiError): ErrorMessages {
  if (error.code === 'invalid_argument' && error.field) {
    const own = text.fieldErrors[error.field]
    return own ? { invalid_argument: own } : {}
  }
  if (error.code === 'offsite_unreachable') {
    return { offsite_unreachable: `${errorText(error)} ${categoryText(error.category)}` }
  }
  return {}
}

/**
 * The Cadangan di luar server card (ADR-053, #948): where the daily dumps go
 * and the passphrase they are locked with. Never shows or prefills a secret;
 * a blank secret field keeps the stored one. The server is the authority on
 * the shape and on when the current password is needed; this mirrors that rule
 * only so the field is there before she presses save.
 */
/**
 * `onStatusChanged` tells Settings the off-site status may have moved (a press of
 * Cadangkan sekarang was taken or has ended, or the settings were saved or
 * removed), so the Cadangan card's line above reads it again instead of going
 * stale on the same screen.
 */
export default function Offsite({ onStatusChanged }: { onStatusChanged?: () => void } = {}) {
  const [loadState, loadRun] = useApi<OffsiteSettings>()
  const [formKey, setFormKey] = useState(0)
  const [testResult, setTestResult] = useState<OffsiteTestResult | null>(null)
  const [testState, testRun] = useWrite<OffsiteTestResult>(null)
  const [removing, setRemoving] = useState(false)
  const [nowLine, setNowLine] = useState<NowLine | null>(null)
  const [nowState, nowRun] = useWrite<null>(null)
  const mounted = useRef(true)
  const demo = useDemoMode()
  const toast = useToast()

  useEffect(() => {
    void loadRun(getOffsite)
  }, [loadRun])

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  /**
   * Cadangkan sekarang: ask, then read the status until the run has ended. A
   * button result is this press's only if it differs from the one on file before
   * the press (its `at` is the server's clock, so no comparison with ours); with
   * nothing pending or running and nothing new three reads in a row, stop quietly.
   */
  async function backupNow() {
    setNowLine(null)
    const baseline = (await getOffsiteStatus()).button?.at ?? null
    const { state } = await backupNowOffsite()
    if (state === 'not_set_up') {
      setNowLine({ kind: 'not_set_up' })
      return
    }
    setNowLine({ kind: state === 'already_pending' ? 'already_pending' : 'running' })
    onStatusChanged?.()
    let idle = 0
    while (mounted.current) {
      await sleep(OFFSITE_POLL_MS)
      if (!mounted.current) return
      const st = await getOffsiteStatus()
      if (st.pending || st.running) {
        idle = 0
        continue
      }
      if (st.button && st.button.at !== baseline) {
        setNowLine({ kind: 'result', result: st.button })
        onStatusChanged?.()
        return
      }
      if (++idle >= 3) {
        setNowLine(null)
        return
      }
    }
  }

  const settings = loadState.data ?? null

  function adopt(next: OffsiteSettings) {
    void loadRun(() => Promise.resolve(next), { silent: true })
    setTestResult(null)
    setFormKey((k) => k + 1)
    onStatusChanged?.()
  }

  const testing = testState.status === 'loading'
  const sending = nowState.status === 'loading'

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel>{text.heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>

      {loadState.status === 'idle' || loadState.status === 'loading' ? (
        <Loading />
      ) : loadState.status === 'error' || settings === null ? (
        loadState.error && <ErrorState error={loadState.error} onRetry={() => void loadRun(getOffsite)} />
      ) : (
        <>
          {settings.status === 'needs_attention' ? (
            <p role="status" className="flex items-start gap-2 text-sm text-attention-text">
              <WarningCircle aria-hidden="true" className="mt-0.5 shrink-0" />
              {text.statusNeedsAttention}
            </p>
          ) : (
            <p className="text-sm text-muted-foreground">{settings.status === 'ready' ? text.statusReady : text.statusOff}</p>
          )}

          <SettingsForm key={formKey} settings={settings} onSaved={adopt} onSaveStart={() => setTestResult(null)} />

          {demo && <p className="text-sm text-attention-text">{copy.common.errors.demo_offsite_locked}</p>}

          <div className="flex gap-3">
            <Button
              type="button"
              variant="outline"
              size="lg"
              className="flex-1 justify-center"
              disabled={demo || testing || settings.status === 'off'}
              onClick={() => {
                setTestResult(null)
                void testRun(async () => {
                  const result = await testOffsite()
                  setTestResult(result)
                  return result
                })
              }}
            >
              {testing ? text.testing : text.test}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="lg"
              className="flex-1 justify-center"
              disabled={demo || sending || settings.status === 'off'}
              onClick={() =>
                void nowRun(async () => {
                  await backupNow()
                  return null
                })
              }
            >
              {text.backupNow}
            </Button>
          </div>
          {settings.status !== 'off' && (
            <Button
              type="button"
              variant="outline"
              size="lg"
              className="w-full justify-center"
              disabled={demo}
              onClick={() => setRemoving(true)}
            >
              {text.remove}
            </Button>
          )}

          {testResult?.ok === true && (
            <p role="status" className="text-sm text-success-text">
              {text.testOk}
            </p>
          )}
          {testResult?.ok === false && (
            <p role="alert" className="flex items-start gap-2 text-sm text-attention-text">
              <WarningCircle aria-hidden="true" className="mt-0.5 shrink-0" />
              {categoryText(testResult.category)}
            </p>
          )}
          {testState.status === 'error' && testState.error && <ErrorState error={testState.error} />}
          {nowLine && <NowLineView line={nowLine} />}
          {nowState.status === 'error' && nowState.error && <ErrorState error={nowState.error} />}
        </>
      )}

      <Dialog open={removing} onOpenChange={setRemoving}>
        <DialogContent closeLabel={copy.common.close}>
          <DialogHeader>
            <DialogTitle>{text.removeTitle}</DialogTitle>
          </DialogHeader>
          <RemoveForm
            onRemoved={(next) => {
              adopt(next)
              toast.success(text.removed)
              setRemoving(false)
            }}
          />
        </DialogContent>
      </Dialog>
    </section>
  )
}

function NowLineView({ line }: { line: NowLine }) {
  if (line.kind === 'running' || line.kind === 'already_pending') {
    return (
      <p role="status" className="text-sm text-muted-foreground">
        {line.kind === 'running' ? text.backupNowRunning : text.backupNowAlreadyPending}
      </p>
    )
  }
  if (line.kind === 'not_set_up') {
    return (
      <p role="status" className="text-sm text-muted-foreground">
        {categoryText('not_configured')}
      </p>
    )
  }
  const { result, category } = line.result
  if (result === 'failed') {
    return (
      <p role="alert" className="flex items-start gap-2 text-sm text-attention-text">
        <WarningCircle aria-hidden="true" className="mt-0.5 shrink-0" />
        <span>
          {text.backupNowFailed} {runCategoryText(category)} {text.backupNowRetry}
        </span>
      </p>
    )
  }
  const words = {
    nothing_new: text.backupNowNothingNew,
    uploaded_existing: text.backupNowUploadedExisting,
    uploaded_fresh: text.backupNowUploadedFresh,
  }[result]
  return (
    <p role="status" className="text-sm text-success-text">
      {words}
    </p>
  )
}

function SettingsForm({
  settings,
  onSaved,
  onSaveStart,
}: {
  settings: OffsiteSettings
  onSaved: (next: OffsiteSettings) => void
  onSaveStart: () => void
}) {
  const [state, run] = useWrite<OffsiteSettings>(null)
  const [endpoint, setEndpoint] = useState(settings.endpoint)
  const [bucket, setBucket] = useState(settings.bucket)
  const [region, setRegion] = useState(settings.region)
  const [pathStyle, setPathStyle] = useState(settings.path_style)
  const [accessKey, setAccessKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [repeat, setRepeat] = useState('')
  const [current, setCurrent] = useState('')
  const [serverAsked, setServerAsked] = useState(false)
  const [mismatch, setMismatch] = useState(false)
  const demo = useDemoMode()
  const toast = useToast()

  const busy = state.status === 'loading'
  // The server's rule, mirrored: bucket, region and path-style hand nothing over.
  const needsPassword = endpoint.trim() !== settings.endpoint || accessKey !== '' || secretKey !== '' || passphrase !== ''
  const showPassword = needsPassword || serverAsked
  const dirty = needsPassword || bucket.trim() !== settings.bucket || region.trim() !== settings.region || pathStyle !== settings.path_style

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (demo || !dirty || (showPassword && current === '')) return
    if (passphrase !== repeat) {
      setMismatch(true)
      return
    }
    setMismatch(false)
    onSaveStart()
    void run(async () => {
      try {
        const next = await saveOffsite({
          endpoint,
          bucket,
          region,
          path_style: pathStyle,
          access_key: accessKey,
          secret_key: secretKey,
          passphrase,
          ...(showPassword ? { current_password: current } : {}),
        })
        toast.success(text.saved)
        onSaved(next)
        return next
      } catch (err) {
        // The server judged otherwise than this mirror did: ask for the password.
        if (hasCode(err, 'wrong_current_password') && !showPassword) setServerAsked(true)
        throw err
      }
    })
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      <Field id="offsite-endpoint" label={text.endpointLabel} hint={text.endpointHint}>
        <Input
          id="offsite-endpoint"
          type="url"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={endpoint}
          onChange={(event) => setEndpoint(event.target.value)}
        />
      </Field>
      <Field id="offsite-bucket" label={text.bucketLabel} hint={text.bucketHint}>
        <Input
          id="offsite-bucket"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={bucket}
          onChange={(event) => setBucket(event.target.value)}
        />
      </Field>
      <Field id="offsite-region" label={text.regionLabel} hint={text.regionHint}>
        <Input
          id="offsite-region"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={region}
          onChange={(event) => setRegion(event.target.value)}
        />
      </Field>
      <div className="flex flex-col gap-1">
        <label className="flex items-center gap-2 font-medium">
          <input
            type="checkbox"
            className="size-4 rounded border-input accent-primary"
            checked={pathStyle}
            onChange={(event) => setPathStyle(event.target.checked)}
          />
          {text.pathStyleLabel}
        </label>
        <p className="text-sm text-muted-foreground">{text.pathStyleHint}</p>
      </div>
      <Field
        id="offsite-access-key"
        label={text.accessKeyLabel}
        hint={text.accessKeyHint + (settings.access_key_set ? text.keptHintSuffix : '')}
      >
        <PasswordInput
          id="offsite-access-key"
          autoComplete="off"
          placeholder={settings.access_key_set ? text.keptPlaceholder : undefined}
          value={accessKey}
          onChange={(event) => setAccessKey(event.target.value)}
        />
      </Field>
      <Field
        id="offsite-secret-key"
        label={text.secretKeyLabel}
        hint={text.secretKeyHint + (settings.secret_key_set ? text.keptHintSuffix : '')}
      >
        <PasswordInput
          id="offsite-secret-key"
          autoComplete="off"
          placeholder={settings.secret_key_set ? text.keptPlaceholder : undefined}
          value={secretKey}
          onChange={(event) => setSecretKey(event.target.value)}
        />
      </Field>
      <Field
        id="offsite-passphrase"
        label={text.passphraseLabel}
        hint={text.passphraseHint + (settings.passphrase_set ? text.keptHintSuffix : '')}
      >
        <PasswordInput
          id="offsite-passphrase"
          autoComplete="new-password"
          placeholder={settings.passphrase_set ? text.keptPlaceholder : undefined}
          value={passphrase}
          onChange={(event) => {
            setPassphrase(event.target.value)
            setMismatch(false)
          }}
        />
      </Field>
      {passphrase !== '' && (
        <Field id="offsite-passphrase-repeat" label={text.passphraseRepeatLabel}>
          <PasswordInput
            id="offsite-passphrase-repeat"
            autoComplete="new-password"
            value={repeat}
            onChange={(event) => {
              setRepeat(event.target.value)
              setMismatch(false)
            }}
          />
        </Field>
      )}
      <p className="text-sm text-muted-foreground">{text.passphraseWarning}</p>
      {settings.passphrase_set && passphrase !== '' && <p className="text-sm text-muted-foreground">{text.passphraseChangeNote}</p>}

      {showPassword && (
        <Field id="offsite-current" label={text.currentPasswordLabel}>
          <PasswordInput
            id="offsite-current"
            autoComplete="current-password"
            required
            value={current}
            onChange={(event) => setCurrent(event.target.value)}
          />
        </Field>
      )}

      {mismatch && (
        <p role="alert" className="flex items-center gap-2 text-attention-text">
          <WarningCircle aria-hidden="true" />
          {text.mismatch}
        </p>
      )}
      {state.status === 'error' && state.error && <ErrorState error={state.error} messages={saveMessages(state.error)} />}

      <Button type="submit" size="lg" disabled={demo || busy || !dirty || (showPassword && current === '')}>
        {busy ? text.saving : text.save}
      </Button>
    </form>
  )
}

function Field({ id, label, hint, children }: { id: string; label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint && <p className="text-sm text-muted-foreground">{hint}</p>}
    </div>
  )
}

// Mounted only while the dialog is open, so every opening starts empty.
function RemoveForm({ onRemoved }: { onRemoved: (next: OffsiteSettings) => void }) {
  const [state, run] = useWrite<OffsiteSettings>(null)
  const [current, setCurrent] = useState('')
  const demo = useDemoMode()
  const busy = state.status === 'loading'

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (demo || current === '') return
    void run(async () => {
      const next = await removeOffsite(current)
      onRemoved(next)
      return next
    })
  }

  return (
    <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
      <p className="text-sm text-attention-text">{text.removeBody}</p>
      <Field id="offsite-remove-current" label={text.currentPasswordLabel}>
        <PasswordInput
          id="offsite-remove-current"
          autoComplete="current-password"
          required
          value={current}
          onChange={(event) => setCurrent(event.target.value)}
        />
      </Field>
      {demo && <p className="text-sm text-attention-text">{copy.common.errors.demo_offsite_locked}</p>}
      {state.status === 'error' && state.error && <ErrorState error={state.error} />}
      <DialogFooter className="mt-1">
        <Button type="submit" size="lg" disabled={demo || busy || current === ''}>
          {busy ? text.removing : text.removeConfirmAction}
        </Button>
      </DialogFooter>
    </form>
  )
}
