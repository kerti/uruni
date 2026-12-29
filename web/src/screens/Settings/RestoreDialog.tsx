import { UploadSimple } from '@phosphor-icons/react'
import { forwardRef, useEffect, useImperativeHandle, useRef, useState, type FormEvent } from 'react'

import RecordSummary from '@/components/RecordSummary'
import ErrorState from '@/components/states/ErrorState'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import PasswordInput from '@/components/PasswordInput'
import { Label } from '@/components/ui/label'
import { copy } from '@/copy/id'
import { formatIsoDate } from '@/lib/dates'
import { formatIDR } from '@/lib/money'
import { formatOffsiteTime } from '@/lib/offsite'
import { ApiError, WRITE_OUTCOME_UNKNOWN, toApiError } from '@/lib/api'
import { reloadWithNotice } from '@/lib/reloadNotice'
import { confirmRestore, inspectOffsiteRestore, inspectRestoreUpload, inspectStoredRestore } from '@/lib/restore'
import { useWrite } from '@/lib/useApi'
import type { FundRestorePreview, RestorePreview } from '@/lib/restore'

const text = copy.settings.backup
const confirmText = copy.restoreConfirm

/** RestoreDialog's imperative surface: the Cadangan card's per-row "pulihkan"
 * control has no file to pick, so it reaches past the file-picker trigger and
 * starts the identical inspect-then-confirm flow directly, against a stored
 * backup's server-side name instead of an uploaded file. */
export interface RestoreDialogHandle {
  openForStoredBackup: (name: string) => void
  openForOffsiteBackup: (name: string) => void
}

/** What the inspect step reads from, kept so the passphrase step can run it again. */
type Source = { kind: 'stored'; name: string } | { kind: 'offsite'; name: string } | { kind: 'upload'; file: File }

/** An encrypted backup (ADR-053): the server needs, or did not accept, a passphrase. */
const passphraseCodes = ['restore_passphrase_required', 'restore_wrong_passphrase']

/**
 * The whole upload-then-restore flow (ADR-012), as one component the Cadangan
 * card mounts always-present: a hidden file input, an inspect step that runs
 * the instant a file is picked, and - once the server answers with a preview -
 * the confirm dialog (date, funds, total, password). Two server calls
 * (inspectRestoreUpload, confirmRestore), never the raw zip sent twice - see
 * lib/restore.ts.
 *
 * The auto-backup list's "pulihkan" row action, one per current-format stored
 * dump, calls openForStoredBackup (exposed via ref) instead of picking a file;
 * the preview/confirm step is the same one, so there is no second restore
 * implementation.
 *
 * open/preview/token live here rather than in Backup.tsx: the card needs only
 * the trigger button, so this component's surface is the button plus the
 * dialog it owns (and the ref handle above).
 */
const RestoreDialog = forwardRef<RestoreDialogHandle>(function RestoreDialog(_props, ref) {
  const fileInputRef = useRef<HTMLInputElement>(null)
  const [inspectState, runInspect] = useWrite<{ token: string; preview: RestorePreview }>(null)
  const [confirmState, runConfirm] = useWrite<void>(null)
  const [password, setPassword] = useState('')
  const [open, setOpen] = useState(false)
  // The passphrase step (ADR-053): opens on the server's "needs one", stays through a wrong one.
  const [source, setSource] = useState<Source | null>(null)
  const [needsPassphrase, setNeedsPassphrase] = useState(false)
  const [passphrase, setPassphrase] = useState('')
  // useWrite has no reset, and this dialog instance outlives every restore it
  // runs: without this flag a wrong-password error from a cancelled attempt
  // would sit under the next preview's password field.
  const [confirmAttempted, setConfirmAttempted] = useState(false)
  // The answer to a confirm was lost, so the restore may have finished without the app (ADR-061).
  const unsure = useRef(false)
  // Whether the dialog is still on screen when an answer comes back. A lost answer after the
  // treasurer left reloads at once, carrying its notice over the reload (#1065).
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const inspecting = inspectState.status === 'loading'
  const confirming = confirmState.status === 'loading'
  const staged = inspectState.status === 'success' ? inspectState.data : undefined

  function inspect(next: Source, typed?: string) {
    setSource(next)
    void runInspect(async () => {
      try {
        const result =
          next.kind === 'stored'
            ? await inspectStoredRestore(next.name)
            : next.kind === 'offsite'
              ? await inspectOffsiteRestore(next.name, typed)
              : await inspectRestoreUpload(next.file, typed)
        return { token: result.token, preview: result.preview }
      } catch (err) {
        if (err instanceof ApiError && passphraseCodes.includes(err.code)) setNeedsPassphrase(true)
        throw err
      }
    })
  }

  function begin(first: Source) {
    setPassword('')
    setPassphrase('')
    setNeedsPassphrase(false)
    setConfirmAttempted(false)
    setOpen(true)
    inspect(first)
  }

  useImperativeHandle(ref, () => ({
    openForStoredBackup: (name: string) => begin({ kind: 'stored', name }),
    openForOffsiteBackup: (name: string) => begin({ kind: 'offsite', name }),
  }))

  function handleFileChosen(event: React.ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0]
    // The input is reset regardless, so picking the same file twice in a row
    // (after cancelling) still fires a change event.
    event.target.value = ''
    if (!file) return
    begin({ kind: 'upload', file })
  }

  function handlePassphraseSubmit(event: FormEvent) {
    event.preventDefault()
    if (!source || passphrase === '' || inspecting) return
    inspect(source, passphrase)
  }

  function handleClose() {
    if (confirming) return
    if (unsure.current) {
      window.location.reload()
      return
    }
    setOpen(false)
    setPassword('')
    setPassphrase('')
    setNeedsPassphrase(false)
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!staged || password === '') return
    setConfirmAttempted(true)
    void runConfirm(async () => {
      await confirmRestore(staged.token, password).catch((error: unknown) => {
        if (error instanceof ApiError && error.code === WRITE_OUTCOME_UNKNOWN) {
          if (!mounted.current) reloadWithNotice('restore_outcome_unknown')
          unsure.current = true
        }
        throw error
      })
      // This session goes on (ADR-059), but every record this SPA holds is from
      // before the restore: a full reload drops it all and comes back to this
      // page, where the undo button now is.
      window.location.reload()
    })
  }

  return (
    <>
      <input
        ref={fileInputRef}
        type="file"
        accept=".zip,.age"
        // The button below is the visible control; this input only carries the
        // name for assistive tech and tests (as ReceiptPicker.tsx) and stays out
        // of the tab order so keyboard users meet one control, not two.
        aria-label={text.restoreLabel}
        tabIndex={-1}
        className="sr-only"
        onChange={handleFileChosen}
      />
      <Button
        type="button"
        variant="outline"
        size="lg"
        className="w-full justify-center gap-2"
        disabled={inspecting}
        onClick={() => fileInputRef.current?.click()}
      >
        <UploadSimple aria-hidden="true" />
        {inspecting ? text.inspecting : text.restoreLabel}
      </Button>

      <Dialog open={open} onOpenChange={(next) => !next && handleClose()}>
        <DialogContent closeLabel={copy.common.close}>
          <DialogHeader>
            <DialogTitle>{confirmText.heading}</DialogTitle>
          </DialogHeader>

          {/* Inspect runs with the dialog already open (either entry point),
              so its progress and its failure - e.g. a stored backup pruned
              by retention since the list loaded - belong in here, not
              behind the overlay. */}
          {inspecting && !needsPassphrase && <p className="text-sm text-muted-foreground">{text.inspecting}</p>}
          {inspectState.status === 'error' && inspectState.error && !needsPassphrase && <ErrorState error={inspectState.error} />}

          {needsPassphrase && !staged && (
            <form className="flex flex-col gap-3" onSubmit={handlePassphraseSubmit} noValidate>
              <p className="text-sm text-muted-foreground">
                {source?.kind === 'offsite' ? text.passphraseHintBucket : text.passphraseHintUpload}
              </p>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="restore-passphrase">{text.passphraseLabel}</Label>
                <PasswordInput
                  id="restore-passphrase"
                  autoComplete="off"
                  // The step opens on purpose, so the field takes the keyboard at once.
                  autoFocus
                  value={passphrase}
                  onChange={(event) => setPassphrase(event.target.value)}
                  disabled={inspecting}
                />
              </div>
              {inspectState.status === 'error' && inspectState.error && inspectState.error.code !== 'restore_passphrase_required' && (
                <ErrorState error={toApiError(inspectState.error)} />
              )}
              <DialogFooter className="mt-1">
                <Button type="button" variant="outline" size="lg" disabled={inspecting} onClick={handleClose}>
                  {copy.common.close}
                </Button>
                <Button type="submit" size="lg" disabled={inspecting || passphrase === ''}>
                  {inspecting ? text.passphraseOpening : text.passphraseOpen}
                </Button>
              </DialogFooter>
            </form>
          )}

          {staged && (
            <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
              <RecordSummary
                items={[
                  staged.preview.taken_at
                    ? { label: confirmText.dateLabel, value: formatOffsiteTime(staged.preview.taken_at) }
                    : { label: confirmText.newestLabel, value: formatIsoDate(staged.preview.date) },
                  {
                    label: confirmText.totalLabel,
                    value: <span className="tabular font-medium whitespace-nowrap">{formatIDR(staged.preview.total)}</span>,
                  },
                ]}
              />

              <ul className="flex flex-col gap-1">
                {staged.preview.funds.map((fund) => (
                  <li key={fund.fund_id} className="text-sm text-muted-foreground">
                    {fundLine(fund)}
                  </li>
                ))}
              </ul>

              <p className="text-sm text-attention-text">{confirmText.warning}</p>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="restore-password">{confirmText.passwordLabel}</Label>
                <PasswordInput
                  id="restore-password"
                  autoComplete="current-password"
                  required
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                  disabled={confirming}
                />
              </div>

              {confirmAttempted && confirmState.status === 'error' && confirmState.error && (
                <ErrorState error={confirmState.error} messages={{ [WRITE_OUTCOME_UNKNOWN]: confirmText.outcomeUnknown }} />
              )}

              <DialogFooter className="mt-1">
                <Button type="button" variant="outline" size="lg" disabled={confirming} onClick={handleClose}>
                  {copy.common.close}
                </Button>
                <Button type="submit" size="lg" disabled={confirming || password === ''}>
                  {confirming ? confirmText.confirming : confirmText.confirm}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </>
  )
})

export default RestoreDialog

/** One preview line's wording, chosen by status and - for a kept fund - whether
 * the file carries a cutoff date for it (fundLine's three "kept" branches
 * mirror the three copy strings restoreConfirm offers for that split). */
function fundLine(fund: FundRestorePreview): string {
  if (fund.status === 'removed') return confirmText.fundRemoved(fund.name)
  if (fund.status === 'added') return confirmText.fundAdded(fund.name)
  if (fund.transactions_lost === 0) return confirmText.fundKeptSafe(fund.name)
  if (fund.cutoff_date) return confirmText.fundKeptWithCutoff(fund.name, fund.transactions_lost, formatIsoDate(fund.cutoff_date))
  return confirmText.fundKeptNoCutoffDate(fund.name, fund.transactions_lost)
}
