import { useEffect, useState, type FormEvent } from 'react'
import { WarningCircle } from '@phosphor-icons/react'

import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import PasswordInput from '@/components/PasswordInput'
import SectionLabel from '@/components/SectionLabel'
import { useToast } from '@/components/toast/useToast'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { copy } from '@/copy/id'
import type { ApiError } from '@/lib/api'
import { useDemoMode } from '@/lib/demoMode'
import { errorText, type ErrorMessages } from '@/lib/errorCopy'
import { getBackupPassphrase } from '@/lib/backupPassphrase'
import type { BackupPassphrase } from '@/lib/backupPassphrase'
import { categoryText, getOffsite, removeOffsite, saveOffsite, testOffsite } from '@/lib/offsite'
import type { OffsiteSettings, OffsiteTestFailure, OffsiteTestResult } from '@/lib/offsite'
import { useApi, useWrite } from '@/lib/useApi'
import Field from '@/screens/Settings/Field'
import PassphraseDialog from '@/screens/Settings/PassphraseDialog'

const text = copy.settings.offsite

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
 * The Cadangan di luar server card (ADR-053, #948): where the daily dumps go.
 * What locks them, the backup passphrase, is a setting of its own on the
 * Cadangan card (ADR-058, #1011); while none is set this card asks for it first,
 * in the same dialog, and the form appears once it is saved. Never shows or
 * prefills a secret; a blank secret field keeps the stored one. The server is the
 * authority on the shape and on when the current password is needed; this mirrors
 * that rule only so the field is there before she presses save.
 */
export default function Offsite() {
  const [loadState, loadRun] = useApi<OffsiteSettings>()
  const [passState, passRun] = useApi<BackupPassphrase>()
  const [formKey, setFormKey] = useState(0)
  const [testResult, setTestResult] = useState<OffsiteTestResult | null>(null)
  const [testState, testRun] = useWrite<OffsiteTestResult>(null)
  const [removing, setRemoving] = useState(false)
  const [settingPassphrase, setSettingPassphrase] = useState(false)
  const demo = useDemoMode()
  const toast = useToast()

  useEffect(() => {
    void loadRun(getOffsite)
    void passRun(getBackupPassphrase)
  }, [loadRun, passRun])

  const settings = loadState.data ?? null
  const passphraseSet = passState.data?.set === true
  const loading = [loadState.status, passState.status].some((status) => status === 'idle' || status === 'loading')
  const failure = loadState.error ?? passState.error

  function adopt(next: OffsiteSettings) {
    void loadRun(() => Promise.resolve(next), { silent: true })
    setTestResult(null)
    setFormKey((k) => k + 1)
  }

  const testing = testState.status === 'loading'

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel level={1}>{text.heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>

      {loading ? (
        <Loading />
      ) : failure || settings === null ? (
        failure && (
          <ErrorState
            error={failure}
            onRetry={() => {
              void loadRun(getOffsite)
              void passRun(getBackupPassphrase)
            }}
          />
        )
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

          {passphraseSet ? (
            <SettingsForm key={formKey} settings={settings} onSaved={adopt} onSaveStart={() => setTestResult(null)} />
          ) : (
            <>
              <p className="text-sm text-muted-foreground">{text.passphraseNeeded}</p>
              <Button
                type="button"
                variant="outline"
                size="lg"
                className="w-full justify-center"
                disabled={demo}
                onClick={() => setSettingPassphrase(true)}
              >
                {text.setPassphrase}
              </Button>
            </>
          )}

          {demo && <p className="text-sm text-attention-text">{copy.common.errors.demo_offsite_locked}</p>}

          <Button
            type="button"
            variant="outline"
            size="lg"
            className="w-full justify-center"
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
          {testResult?.ok === false && <TestFailure result={testResult} />}
          {testState.status === 'error' && testState.error && <ErrorState error={testState.error} />}
        </>
      )}

      <PassphraseDialog
        open={settingPassphrase}
        isSet={passphraseSet}
        onClose={() => setSettingPassphrase(false)}
        onChanged={() => void passRun(getBackupPassphrase, { silent: true })}
      />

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

/** How each step of a failed test went, then why, each reason once. A test that could not run has only the reason. */
function TestFailure({ result }: { result: OffsiteTestFailure }) {
  const steps = result.steps
    ? (['put', 'list', 'get'] as const).map((name) => ({ name, status: result.steps[name].status, category: result.steps[name].category }))
    : []
  const reasons = result.steps
    ? steps.filter((step) => step.status === 'failed').map((step) => categoryText(step.category))
    : [categoryText(result.category)]
  return (
    <div role="alert" className="flex items-start gap-2 text-sm text-attention-text">
      <WarningCircle aria-hidden="true" className="mt-0.5 shrink-0" />
      <div className="flex flex-col gap-2">
        {steps.length > 0 && (
          <ul>
            {steps.map((step) => (
              <li key={step.name}>{text.testLine(text.testSteps[step.name], text.testStatus[step.status])}</li>
            ))}
          </ul>
        )}
        {[...new Set(reasons)].map((reason) => (
          <p key={reason}>{reason}</p>
        ))}
      </div>
    </div>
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
  const [current, setCurrent] = useState('')
  const demo = useDemoMode()
  const toast = useToast()

  const busy = state.status === 'loading'
  // The server's rule, mirrored: every change asks the current password (ADR-057 section 7).
  const dirty =
    endpoint.trim() !== settings.endpoint ||
    bucket.trim() !== settings.bucket ||
    region.trim() !== settings.region ||
    pathStyle !== settings.path_style ||
    accessKey !== '' ||
    secretKey !== ''

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (demo || !dirty || current === '') return
    onSaveStart()
    void run(async () => {
      const next = await saveOffsite({
        endpoint,
        bucket,
        region,
        path_style: pathStyle,
        access_key: accessKey,
        secret_key: secretKey,
        current_password: current,
      })
      toast.success(text.saved)
      onSaved(next)
      return next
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
      {dirty && (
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

      {state.status === 'error' && state.error && <ErrorState error={state.error} messages={saveMessages(state.error)} />}

      <Button type="submit" size="lg" disabled={demo || busy || !dirty || current === ''}>
        {busy ? text.saving : text.save}
      </Button>
    </form>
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
