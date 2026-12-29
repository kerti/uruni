import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import SubsectionLabel from '@/components/SubsectionLabel'
import SectionLabel from '@/components/SectionLabel'
import { ArrowCounterClockwise, Cloud, CloudCheck, DownloadSimple, HardDrives } from '@phosphor-icons/react'
import type { Icon } from '@phosphor-icons/react'

import DetailActions from '@/components/DetailActions'
import RecordSummary from '@/components/RecordSummary'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import { copy } from '@/copy/id'
import { getBackupPassphrase } from '@/lib/backupPassphrase'
import type { BackupPassphrase } from '@/lib/backupPassphrase'
import { downloadBackup, downloadStoredBackup, listStoredBackups, mergeBackups, undoRestore } from '@/lib/backup'
import {
  OFFSITE_POLL_MS,
  formatOffsiteTime,
  getOffsite,
  getOffsiteStatus,
  listCategoryText,
  listOffsiteBackups,
  runCategoryText,
} from '@/lib/offsite'
import type { OffsiteBackup, OffsiteSettings, OffsiteStatus } from '@/lib/offsite'
import { ApiError, toApiError, WRITE_OUTCOME_UNKNOWN } from '@/lib/api'
import { reloadWithNotice } from '@/lib/reloadNotice'
import { useApi } from '@/lib/useApi'
import BackupNow from '@/screens/Settings/BackupNow'
import MailSettings from '@/screens/Settings/MailSettings'
import PassphraseRow from '@/screens/Settings/PassphraseRow'
import PasswordAsk from '@/screens/Settings/PasswordAsk'
import PasswordDialog from '@/screens/Settings/PasswordDialog'
import RestoreDialog from '@/screens/Settings/RestoreDialog'
import type { RestoreDialogHandle } from '@/screens/Settings/RestoreDialog'
import type { BackupKind, BackupRow, StoredBackup, UndoOffer } from '@/lib/backup'
import { tappableCard } from '@/components/cardClasses'

const text = copy.settings.backup

/** The rows of GET /api/backups: the card reads the list; the off-site word the wrapper also carries
 * is read from GET /api/offsite and /api/offsite/status here (the card's redesign is #1001). The undo
 * offer the same answer carries goes to `onUndo`, so the card can show its button. */
async function listStoredItems(
  onUndo: (undo: UndoOffer | null) => void,
  onLast: (lastBackupAt: string | null) => void,
): Promise<StoredBackup[]> {
  const list = await listStoredBackups()
  onUndo(list.undo ?? null)
  onLast(list.last_backup_at ?? null)
  return list.items
}

/**
 * The Cadangan card: download now (ADR-012), back up now (ADR-056) and one list of
 * what the server keeps (ADR-013) and, when off-site backups are set up, what only
 * the bucket holds (#995). Separate actions, so separate pieces - the two buttons
 * first, then the list, its small heading telling it apart.
 *
 * Both downloads ask the current password first (ADR-057 section 7): this one in a small dialog of its own,
 * a stored dump's inside its detail dialog. The backup passphrase has its row under the status lines, and, where the
 * server sends mail, the treasurer's own mail settings follow it (ADR-058).
 */
export default function Backup() {
  const [asking, setAsking] = useState(false)
  // Shared with every row's detail dialog (its Pulihkan): one RestoreDialog
  // instance runs the preview/confirm flow whether it started from a picked
  // file or a stored dump's name (see RestoreDialog.tsx).
  const restoreDialogRef = useRef<RestoreDialogHandle>(null)
  // Bumped when Cadangkan sekarang has been answered or an undo refused: the lists and the off-site line read again.
  const [pressed, setPressed] = useState(0)
  // Read with the list: set while the last restore can still be undone.
  const [undo, setUndo] = useState<UndoOffer | null>(null)
  // The last undo was refused because its offer no longer holds. Kept here: the re-read may take the button away.
  const [undoRefused, setUndoRefused] = useState<ApiError | null>(null)
  // Whether a backup passphrase is set: the Frasa sandi row shows it and the mail settings below it follow it.
  const [passphrase, passphraseRun] = useApi<BackupPassphrase>()
  useEffect(() => {
    void passphraseRun(getBackupPassphrase)
  }, [passphraseRun])

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel level={1}>{text.heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>

      <BackupNow onPressed={() => setPressed((n) => n + 1)} />

      <BackupList
        refreshKey={pressed}
        onUndo={setUndo}
        afterStatus={
          <>
            <PassphraseRow state={passphrase} onChanged={() => void passphraseRun(getBackupPassphrase, { silent: true })} />
            <MailSettings passphraseSet={passphrase.status === 'success' ? passphrase.data?.set : undefined} />
            {undoRefused && <ErrorState error={undoRefused} />}
            {undo && (
              <UndoRestore
                undo={undo}
                onAsk={() => setUndoRefused(null)}
                onRefused={(error) => {
                  setUndoRefused(error)
                  setPressed((n) => n + 1)
                }}
              />
            )}
          </>
        }
        onRestore={(row) =>
          row.location === 'offsite'
            ? restoreDialogRef.current?.openForOffsiteBackup(row.name)
            : restoreDialogRef.current?.openForStoredBackup(row.name)
        }
      />

      <div className="flex flex-col gap-3">
        <Button type="button" variant="outline" size="lg" className="w-full justify-center gap-2" onClick={() => setAsking(true)}>
          <DownloadSimple aria-hidden="true" />
          {text.download}
        </Button>
        <RestoreDialog ref={restoreDialogRef} />
      </div>

      <PasswordDialog
        open={asking}
        title={text.download}
        body={text.downloadAsk}
        confirmLabel={text.detailDownload}
        busyLabel={text.downloading}
        onConfirm={downloadBackup}
        onClose={() => setAsking(false)}
      />
    </section>
  )
}

/**
 * The one list (#995). The server's dumps (ADR-013's scheduler, and the boot-time
 * format-version check, wrote them to URUNI_BACKUP_DIR) plus, once off-site backups
 * are set up, the bucket's objects that no server dump matches. Every row is one
 * tap target; the actions (Pulihkan, Unduh) live in its detail dialog. Above the
 * rows, the off-site status line (when the last dump reached the bucket, or since
 * when it has not) and the bucket-fetch failure line.
 *
 * Hidden unless off-site backups are set up (the status of a fund with nothing set
 * up is the same blank as one that has sent nothing yet, so the settings say which).
 * The status is read again while a run is pending or running, so a press of
 * Cadangkan sekarang shows here too, and both lists once that run has ended (a dump's
 * "di luar" follows the upload); a failed status read hides the line rather than
 * adding an error to a card about something else.
 */
function BackupList({
  onRestore,
  onUndo,
  afterStatus,
  refreshKey,
}: {
  onRestore: (row: BackupRow) => void
  onUndo: (undo: UndoOffer | null) => void
  /** Rendered between the status lines and the list: the passphrase row, the mail settings, then the undo button while it is on offer. */
  afterStatus: ReactNode
  refreshKey: number
}) {
  // When the newest Harian or Manual backup was taken; undefined until the list is read.
  const [lastBackupAt, setLastBackupAt] = useState<string | null | undefined>(undefined)
  const [settingsStatus, setSettingsStatus] = useState<OffsiteSettings['status']>('off')
  const [status, setStatus] = useState<OffsiteStatus | null>(null)
  // A failed read of the off-site settings or status (#1067): said in the status lines' place, never as "off".
  const [offsiteError, setOffsiteError] = useState<ApiError | null>(null)
  const [offsiteRetry, setOffsiteRetry] = useState(0)
  const [localState, localRun] = useApi<StoredBackup[]>()
  const [bucketState, bucketRun] = useApi<OffsiteBackup[]>()
  // Bumped when a run ends: the server rows' locations may have changed with it.
  const [ended, setEnded] = useState(0)
  const [detail, setDetail] = useState<BackupRow | null>(null)
  const handoff = useRef<BackupRow | null>(null)

  useEffect(() => {
    // After a press the list is read again in place, so the rows do not blink to "Memuat".
    void localRun(() => listStoredItems(onUndo, setLastBackupAt), { silent: refreshKey > 0 || ended > 0 })
  }, [localRun, onUndo, refreshKey, ended])

  useEffect(() => {
    let alive = true
    let timer: ReturnType<typeof setTimeout> | undefined
    let polled = false
    let listRead = false
    async function readBucket() {
      await bucketRun(async () => (await listOffsiteBackups()).items, { silent: refreshKey > 0 || polled })
    }
    async function read() {
      try {
        const settings = await getOffsite()
        if (!alive) return
        setOffsiteError(null)
        setSettingsStatus(settings.status)
        if (settings.status !== 'ready') {
          setStatus(null)
          return
        }
        const next = await getOffsiteStatus()
        if (!alive) return
        setOffsiteError(null)
        setStatus(next)
        if (next.pending || next.running) {
          polled = true
          timer = setTimeout(() => void read(), OFFSITE_POLL_MS)
        } else if (!listRead || polled) {
          // First read, or the run just ended: what the bucket holds may have changed.
          const runEnded = polled
          listRead = true
          await readBucket()
          polled = false
          if (runEnded && alive) setEnded((n) => n + 1)
        }
      } catch (err) {
        if (alive) {
          setSettingsStatus('off')
          setStatus(null)
          setOffsiteError(toApiError(err))
        }
      }
    }
    void read()
    return () => {
      alive = false
      clearTimeout(timer)
    }
  }, [bucketRun, refreshKey, offsiteRetry])

  const bucketRows = settingsStatus === 'ready' && bucketState.status === 'success' && bucketState.data ? bucketState.data : []
  const bucketLoading = settingsStatus === 'ready' && (bucketState.status === 'idle' || bucketState.status === 'loading')
  const bucketError = settingsStatus === 'ready' && bucketState.status === 'error' ? bucketState.error : undefined
  const rows = localState.status === 'success' && localState.data ? mergeBackups(localState.data, bucketRows) : []

  return (
    <>
      <div className="flex flex-col gap-1">
        {lastBackupAt !== undefined && (
          <p className="text-sm text-muted-foreground">
            {lastBackupAt ? text.lastBackup(formatOffsiteTime(lastBackupAt)) : text.lastBackupNone}
          </p>
        )}
        {settingsStatus === 'ready' && status && (
          <p className="text-sm text-muted-foreground">
            {status.last_offsite_at ? text.offsiteLast(formatOffsiteTime(status.last_offsite_at)) : text.offsiteLastNone}
          </p>
        )}
        {settingsStatus === 'needs_attention' && <p className="text-sm text-attention-text">{copy.common.errors.offsite_not_configured}</p>}
        {settingsStatus === 'ready' && status?.failure && (
          <p className="text-sm text-attention-text">
            {text.offsiteFailing(formatOffsiteTime(status.failure.since))} {runCategoryText(status.failure.category)}
          </p>
        )}
        {offsiteError && (
          <ErrorState error={offsiteError} sentence={text.offsiteReadFailed} onRetry={() => setOffsiteRetry((n) => n + 1)} />
        )}
        {bucketLoading && <p className="text-sm text-muted-foreground">{text.offsiteListLoading}</p>}
        {bucketError && (
          <p className="text-sm text-attention-text">
            {text.offsiteListFailed} {listCategoryText(bucketError.category)}
          </p>
        )}
      </div>

      {afterStatus}

      <div className="flex flex-col gap-2 border-t border-border pt-3">
        <div className="flex flex-col gap-1">
          <SubsectionLabel>{text.autoHeading}</SubsectionLabel>
          <p className="text-sm text-muted-foreground">{text.autoBody}</p>
        </div>

        {localState.status === 'idle' || localState.status === 'loading' ? (
          <Loading />
        ) : localState.status === 'error' || !localState.data ? (
          localState.error && (
            <ErrorState error={localState.error} onRetry={() => void localRun(() => listStoredItems(onUndo, setLastBackupAt))} />
          )
        ) : rows.length === 0 ? (
          !bucketLoading && <p className="text-muted-foreground">{text.empty}</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {rows.map((row) => (
              <li key={`${row.location === 'offsite' ? 'bucket' : 'server'}:${row.name}`}>
                <button type="button" onClick={() => setDetail(row)} className={`flex items-center justify-between gap-3 ${tappableCard}`}>
                  <span className="flex min-w-0 flex-col gap-0.5">
                    <span className="sr-only">{text.rowVerb}</span> <span>{formatOffsiteTime(row.taken_at)}</span>
                    <span className="text-sm text-muted-foreground">
                      {text.rowMeta([kindLabel(row.kind), text.rowWhere[row.location]])}
                    </span>
                  </span>
                  <LocationIcon location={row.location} />
                </button>
              </li>
            ))}
          </ul>
        )}

        <BackupDetailDialog
          row={detail}
          onClose={() => setDetail(null)}
          onRestore={(row) => {
            handoff.current = row
            setDetail(null)
          }}
          onCloseAutoFocus={(event) => {
            const next = handoff.current
            if (next === null) return
            handoff.current = null
            event.preventDefault()
            onRestore(next)
          }}
        />
      </div>
    </>
  )
}

/**
 * Kembalikan data sebelumnya (ADR-057 section 7): present only while the last restore can still be
 * undone, which the server decides (the fund still equals what that restore loaded). The password
 * is the confirm. Like any restore it keeps this session and ends the others (ADR-059), so on success
 * the page reloads on the new data, as RestoreDialog does. An offer that no longer holds closes the dialog and goes to
 * `onRefused`, so the card can say so and show what holds now (#1025).
 */
function UndoRestore({ undo, onAsk, onRefused }: { undo: UndoOffer; onAsk: () => void; onRefused: (error: ApiError) => void }) {
  const [asking, setAsking] = useState(false)
  // The answer was lost, so the undo may have finished without the app (ADR-061).
  const unsure = useRef(false)
  // As in RestoreDialog: a lost answer after the treasurer left reloads with its notice (#1065).
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  return (
    <>
      <Button
        type="button"
        variant="outline"
        size="lg"
        className="w-full justify-center gap-2"
        onClick={() => {
          onAsk()
          setAsking(true)
        }}
      >
        <ArrowCounterClockwise aria-hidden="true" />
        {text.undoButton}
      </Button>
      <PasswordDialog
        open={asking}
        title={text.undoHeading}
        body={text.undoBody(formatOffsiteTime(undo.restored_at))}
        confirmLabel={text.undoConfirm}
        busyLabel={text.undoConfirming}
        messages={{ [WRITE_OUTCOME_UNKNOWN]: copy.restoreConfirm.outcomeUnknown }}
        onConfirm={async (password) => {
          try {
            await undoRestore(undo.name, password)
          } catch (error) {
            if (error instanceof ApiError && error.code === WRITE_OUTCOME_UNKNOWN) {
              if (!mounted.current) reloadWithNotice('undo_outcome_unknown')
              unsure.current = true
            }
            if (!(error instanceof ApiError) || error.code !== 'restore_undo_unavailable') throw error
            onRefused(error)
            return
          }
          // Still signed in (ADR-059), but everything on screen is from before: reload it all.
          window.location.reload()
        }}
        onClose={() => {
          if (unsure.current) window.location.reload()
          else setAsking(false)
        }}
      />
    </>
  )
}

const locationIcons: Record<BackupRow['location'], Icon> = {
  server: HardDrives,
  server_and_offsite: CloudCheck,
  offsite: Cloud,
}

/** Where the dump lives, at the row's right edge: the IconContext's own weight and size, the
 * muted ink, and no name - the row's words already say it. */
function LocationIcon({ location }: { location: BackupRow['location'] }) {
  const Glyph = locationIcons[location]
  return <Glyph aria-hidden="true" className="shrink-0 text-muted-foreground" />
}

/** "512" -> "512 B", "51200" -> "50 KB", "5242880" -> "5 MB". Whole numbers
 * only - a dump's size is a rough sense of "is this normal", and a decimal
 * place would be false precision. */
function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`
  return `${Math.round(bytes / (1024 * 1024))} MB`
}

function kindLabel(kind: BackupKind): string {
  switch (kind) {
    case 'pre_restore':
      return text.kindPreRestore
    case 'manual':
      return text.kindManual
    default:
      return text.kindScheduled
  }
}

/**
 * One dump read in full, with what she can do with it (#995). Pulihkan follows
 * can_restore (the current format, or one the importer upgrades, ADR-040) and hands
 * off to RestoreDialog: this one closes first and the caller opens that one from
 * onCloseAutoFocus, never a dialog over a dialog (ADR-032). Unduh is only for a dump
 * on this server; the bucket has no download route.
 */
function BackupDetailDialog({
  row,
  onClose,
  onRestore,
  onCloseAutoFocus,
}: {
  row: BackupRow | null
  onClose: () => void
  onRestore: (row: BackupRow) => void
  onCloseAutoFocus: (event: Event) => void
}) {
  // Unduh asks the current password right here, in this dialog (ADR-057 section 7): the actions step
  // aside for the field, and a second dialog never opens over this one (ADR-032).
  const [asking, setAsking] = useState(false)

  return (
    <Dialog
      open={row !== null}
      onOpenChange={(next) => {
        if (!next) {
          setAsking(false)
          onClose()
        }
      }}
    >
      <DialogContent closeLabel={copy.common.close} onCloseAutoFocus={onCloseAutoFocus}>
        <DialogHeader>
          <DialogTitle>{text.detailTitle}</DialogTitle>
        </DialogHeader>
        {row && (
          <div className="flex flex-col gap-4">
            <RecordSummary
              items={[
                { label: text.detailDate, value: formatOffsiteTime(row.taken_at) },
                { label: text.detailKind, value: kindLabel(row.kind) },
                { label: text.detailSize, value: formatBytes(row.size_bytes) },
                { label: text.detailStored, value: text.detailWhere[row.location] },
                ...(row.is_current_format ? [] : [{ label: text.detailVersion, value: text.olderFormat }]),
              ]}
            />
            {asking && row.location !== 'offsite' ? (
              <PasswordAsk
                id="backup-download-password"
                hint={text.downloadAsk}
                confirmLabel={text.detailDownload}
                busyLabel={text.downloading}
                cancelLabel={copy.common.back}
                onSubmit={async (password) => {
                  await downloadStoredBackup(row.name, password)
                  setAsking(false)
                }}
                onCancel={() => setAsking(false)}
              />
            ) : (
              <DetailActions
                actions={[
                  ...(row.can_restore
                    ? [{ key: 'restore', label: text.detailRestore, icon: ArrowCounterClockwise, onClick: () => onRestore(row) }]
                    : []),
                  ...(row.location !== 'offsite'
                    ? [{ key: 'download', label: text.detailDownload, icon: DownloadSimple, onClick: () => setAsking(true) }]
                    : []),
                ]}
              />
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
