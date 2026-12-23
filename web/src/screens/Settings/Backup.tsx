import { useEffect, useRef, useState } from 'react'
import SubsectionLabel from '@/components/SubsectionLabel'
import SectionLabel from '@/components/SectionLabel'
import { ArrowCounterClockwise, DownloadSimple } from '@phosphor-icons/react'

import { Button } from '@/components/ui/button'
import ErrorState from '@/components/states/ErrorState'
import Loading from '@/components/states/Loading'
import { copy } from '@/copy/id'
import { ApiError, toApiError } from '@/lib/api'
import { downloadBackup, downloadStoredBackup, listStoredBackups } from '@/lib/backup'
import { formatIsoDate } from '@/lib/dates'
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
import { useApi } from '@/lib/useApi'
import BackupNow from '@/screens/Settings/BackupNow'
import RestoreDialog from '@/screens/Settings/RestoreDialog'
import type { RestoreDialogHandle } from '@/screens/Settings/RestoreDialog'
import type { StoredBackup } from '@/lib/backup'
import { card } from '@/components/cardClasses'

const text = copy.settings.backup

/**
 * The Cadangan card: download now (ADR-012), back up now (ADR-056) and the list of
 * what the server keeps (ADR-013), with the bucket's below it when off-site backups
 * are set up. Separate actions, so separate pieces - the two buttons first, then the
 * lists, their small headings telling them apart.
 *
 * useApi<void>() gives the top button the idle/loading/error shape every
 * other write action on this screen uses, though the call is a GET - it still
 * needs to disable itself while the zip is built and show the ErrorState a
 * failed save would.
 */
export default function Backup() {
  const [state, run] = useApi<void>()
  const busy = state.status === 'loading'
  // Shared with AutoBackupList's per-row "pulihkan" control: one RestoreDialog
  // instance runs the preview/confirm flow whether it started from a picked
  // file or a stored dump's name (see RestoreDialog.tsx).
  const restoreDialogRef = useRef<RestoreDialogHandle>(null)
  // Bumped when Cadangkan sekarang has been answered: the lists and the off-site line read again.
  const [pressed, setPressed] = useState(0)

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionLabel level={1}>{text.heading}</SectionLabel>
        <p className="text-sm text-muted-foreground">{text.body}</p>
      </div>

      <Button
        type="button"
        variant="outline"
        size="lg"
        className="w-full justify-center gap-2"
        disabled={busy}
        onClick={() => void run(downloadBackup)}
      >
        <DownloadSimple aria-hidden="true" />
        {busy ? text.downloading : text.download}
      </Button>

      {state.status === 'error' && state.error && <ErrorState error={state.error} onRetry={() => void run(downloadBackup)} />}

      <BackupNow onPressed={() => setPressed((n) => n + 1)} />

      <RestoreDialog ref={restoreDialogRef} />

      <AutoBackupList refreshKey={pressed} onRestore={(name) => restoreDialogRef.current?.openForStoredBackup(name)} />

      <OffsiteSection refreshKey={pressed} onRestore={(name) => restoreDialogRef.current?.openForOffsiteBackup(name)} />
    </section>
  )
}

/**
 * The off-site subsection (ADR-053), below the auto-backup list: the status line
 * (when the last dump reached the bucket, or since when it has not), then what the
 * bucket holds, with a restore control per row. Hidden unless off-site backups are
 * set up (the status of a fund with nothing set up is the same blank as one that has
 * sent nothing yet, so the settings say which). The status is read again while a run
 * is pending or running, so a press of Cadangkan sekarang shows here too, and the
 * list once that run has ended; a failed status read hides the line rather than
 * adding an error to a card about something else. The bucket has no download
 * control: the server has no route for one.
 */
function OffsiteSection({ onRestore, refreshKey }: { onRestore: (name: string) => void; refreshKey: number }) {
  const [settingsStatus, setSettingsStatus] = useState<OffsiteSettings['status']>('off')
  const [status, setStatus] = useState<OffsiteStatus | null>(null)
  const [listState, listRun] = useApi<OffsiteBackup[]>()

  useEffect(() => {
    let alive = true
    let timer: ReturnType<typeof setTimeout> | undefined
    let polled = false
    let listRead = false
    async function readList() {
      // After a press the list is read again in place: the rows stay while it is.
      await listRun(async () => (await listOffsiteBackups()).items, { silent: refreshKey > 0 })
    }
    async function read() {
      try {
        const settings = await getOffsite()
        if (!alive) return
        setSettingsStatus(settings.status)
        if (settings.status !== 'ready') {
          setStatus(null)
          return
        }
        const next = await getOffsiteStatus()
        if (!alive) return
        setStatus(next)
        if (next.pending || next.running) {
          polled = true
          timer = setTimeout(() => void read(), OFFSITE_POLL_MS)
        } else if (!listRead || polled) {
          // First read, or the run just ended: what the bucket holds may have changed.
          listRead = true
          polled = false
          await readList()
        }
      } catch {
        if (alive) {
          setSettingsStatus('off')
          setStatus(null)
        }
      }
    }
    void read()
    return () => {
      alive = false
      clearTimeout(timer)
    }
  }, [listRun, refreshKey])

  if (settingsStatus === 'off') return null

  const listError = listState.status === 'error' ? listState.error : undefined
  return (
    <div className="flex flex-col gap-2 border-t border-border pt-3">
      <div className="flex flex-col gap-1">
        <SubsectionLabel>{text.offsiteLabel}</SubsectionLabel>
        {settingsStatus === 'needs_attention' ? (
          <p className="text-sm text-attention-text">{copy.common.errors.offsite_not_configured}</p>
        ) : (
          status &&
          (status.failure ? (
            <p className="text-sm text-attention-text">
              {text.offsiteFailing(formatOffsiteTime(status.failure.since))} {runCategoryText(status.failure.category)}
            </p>
          ) : (
            <p className="text-sm text-muted-foreground">
              {status.last_offsite_at ? text.offsiteSent(formatOffsiteTime(status.last_offsite_at)) : text.offsiteNone}
            </p>
          ))
        )}
      </div>

      {settingsStatus === 'ready' &&
        (listState.status === 'idle' || listState.status === 'loading' ? (
          <p className="text-sm text-muted-foreground">{text.offsiteListLoading}</p>
        ) : listError ? (
          <p className="text-sm text-attention-text">
            {text.offsiteListFailed} {listCategoryText(listError.category)}
          </p>
        ) : !listState.data || listState.data.length === 0 ? (
          <p className="text-muted-foreground">{text.offsiteListEmpty}</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {listState.data.map((item) => (
              <li key={item.name} className={`flex items-center justify-between gap-3 ${card}`}>
                <BackupRowText item={item} />
                <div className="flex shrink-0 items-center">
                  {item.can_restore && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="text-muted-foreground"
                      aria-label={text.offsiteRestoreRowAria(formatIsoDate(item.date))}
                      onClick={() => onRestore(item.name)}
                    >
                      <ArrowCounterClockwise aria-hidden="true" />
                    </Button>
                  )}
                </div>
              </li>
            ))}
          </ul>
        ))}
    </div>
  )
}

/** "512" -> "512 B", "51200" -> "50 KB", "5242880" -> "5 MB". Whole numbers
 * only - a dump's size is a rough sense of "is this normal", and a decimal
 * place would be false precision. */
function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`
  return `${Math.round(bytes / (1024 * 1024))} MB`
}

function kindLabel(kind: StoredBackup['kind']): string {
  switch (kind) {
    case 'pre-restore':
      return text.kindPreRestore
    case 'manual':
      return text.kindManual
    default:
      return text.kindDaily
  }
}

/** The left half of a backup row, the same for a local dump and a bucket one: date, kind, size,
 * and the older-format label. */
function BackupRowText({ item }: { item: Pick<StoredBackup, 'date' | 'kind' | 'size_bytes' | 'is_current_format'> }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className="flex flex-wrap items-baseline gap-x-2">
        <span>{formatIsoDate(item.date)}</span>
        <span className="text-sm text-muted-foreground">{kindLabel(item.kind)}</span>
      </span>
      <span className="text-sm text-muted-foreground">
        {formatBytes(item.size_bytes)}
        {/* A hyphen, not a middle dot - CLAUDE.md rule 10: source
            files are ASCII outside copy/id.ts. */}
        {!item.is_current_format && ` - ${text.olderFormat}`}
      </span>
    </div>
  )
}

/**
 * The list of server-side dumps ADR-013's scheduler (and the boot-time
 * format-version check) wrote to URUNI_BACKUP_DIR - dense rows, no dialog,
 * nothing to edit: every row is history (restoring is a separate dialog,
 * RestoreDialog, which this list only starts). Each row's download and
 * restore controls are plain ink beside the row's text (no big outlined button
 * per row), each a 44px target.
 *
 * An older-format row (is_current_format false) gets the "older version" label.
 * The restore control follows can_restore: a row the importer can upgrade (the
 * previous format, ADR-040) has both; one it cannot read is listed and
 * downloadable, never offered for restore.
 */
function AutoBackupList({ onRestore, refreshKey }: { onRestore: (name: string) => void; refreshKey: number }) {
  const [listState, listRun] = useApi<StoredBackup[]>()
  const [downloadError, setDownloadError] = useState<ApiError | undefined>(undefined)
  const [downloadingName, setDownloadingName] = useState<string | null>(null)

  useEffect(() => {
    // After a press the list is read again in place, so the rows do not blink to "Memuat".
    void listRun(listStoredBackups, { silent: refreshKey > 0 })
  }, [listRun, refreshKey])

  async function handleDownload(name: string) {
    setDownloadError(undefined)
    setDownloadingName(name)
    try {
      await downloadStoredBackup(name)
    } catch (err) {
      setDownloadError(toApiError(err))
    } finally {
      setDownloadingName(null)
    }
  }

  return (
    <div className="flex flex-col gap-2 border-t border-border pt-3">
      <div className="flex flex-col gap-1">
        <SubsectionLabel>{text.autoHeading}</SubsectionLabel>
        <p className="text-sm text-muted-foreground">{text.autoBody}</p>
      </div>

      {listState.status === 'idle' || listState.status === 'loading' ? (
        <Loading />
      ) : listState.status === 'error' || !listState.data ? (
        listState.error && <ErrorState error={listState.error} onRetry={() => void listRun(listStoredBackups)} />
      ) : listState.data.length === 0 ? (
        <p className="text-muted-foreground">{text.empty}</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {listState.data.map((item) => (
            <li key={item.name} className={`flex items-center justify-between gap-3 ${card}`}>
              <BackupRowText item={item} />
              <div className="flex shrink-0 items-center">
                {item.can_restore && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="text-muted-foreground"
                    aria-label={text.restoreRowAria(kindLabel(item.kind), formatIsoDate(item.date))}
                    onClick={() => onRestore(item.name)}
                  >
                    <ArrowCounterClockwise aria-hidden="true" />
                  </Button>
                )}
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="text-muted-foreground"
                  aria-label={text.downloadRowAria(kindLabel(item.kind), formatIsoDate(item.date))}
                  disabled={downloadingName === item.name}
                  onClick={() => void handleDownload(item.name)}
                >
                  <DownloadSimple aria-hidden="true" />
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}

      {downloadError && <ErrorState error={downloadError} />}
    </div>
  )
}
