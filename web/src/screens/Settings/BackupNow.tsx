import { useEffect, useRef, useState } from 'react'
import { FloppyDisk, WarningCircle } from '@phosphor-icons/react'

import ErrorState from '@/components/states/ErrorState'
import { Button } from '@/components/ui/button'
import { copy } from '@/copy/id'
import { createBackup } from '@/lib/backup'
import { OFFSITE_POLL_MS, getOffsiteStatus, runCategoryText } from '@/lib/offsite'
import type { OffsiteButtonResult } from '@/lib/offsite'
import { useApi } from '@/lib/useApi'

const text = copy.settings.backup

/** What the line under the button says about the press. */
type Line = { kind: 'created' } | { kind: 'unchanged' } | { kind: 'running' } | { kind: 'result'; result: OffsiteButtonResult }

/** A press waits at most this many polls for the upload run: past it the card says what the
 * press itself did and leaves the rest to the off-site line, which keeps polling on its own. */
const MAX_POLLS = 300

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

/**
 * Cadangkan sekarang (ADR-056), the Cadangan card's one button for "back up now",
 * with or without off-site storage. The POST answers once the scheduler's tick has
 * ended: 201 when a manual dump was written, 200 when nothing had changed since the
 * newest one. Without off-site storage that answer is the whole result.
 *
 * With it, the press has also marked itself pending on the server and cleared the last
 * result, so the card reads the status until pending clears and then reads `button`: no
 * baseline to compare against. A status that is blank straight after the answer (not
 * pending, no result) is off-site storage not being set up, which is how the card knows.
 * A status read that fails here is not worth an error on a card about something else:
 * the press's own answer is shown instead.
 */
export default function BackupNow({ onPressed }: { onPressed: () => void }) {
  const [state, run] = useApi<void>()
  const [line, setLine] = useState<Line | null>(null)
  const mounted = useRef(true)

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  async function press() {
    setLine(null)
    const { created } = await createBackup()
    if (!mounted.current) return
    onPressed()
    const own: Line = { kind: created ? 'created' : 'unchanged' }

    let status = await getOffsiteStatus().catch(() => null)
    if (!status || (!status.pending && !status.button)) {
      setLine(own)
      return
    }
    for (let polls = 0; status?.pending && polls < MAX_POLLS; polls++) {
      setLine({ kind: 'running' })
      await sleep(OFFSITE_POLL_MS)
      if (!mounted.current) return
      status = await getOffsiteStatus().catch(() => null)
    }
    setLine(status && !status.pending && status.button ? { kind: 'result', result: status.button } : own)
  }

  return (
    <>
      <Button
        type="button"
        size="lg"
        className="w-full justify-center gap-2"
        disabled={state.status === 'loading'}
        onClick={() => void run(press)}
      >
        <FloppyDisk aria-hidden="true" />
        {text.backupNow}
      </Button>
      {state.status === 'error' && state.error && <ErrorState error={state.error} onRetry={() => void run(press)} />}
      {line && <LineView line={line} />}
    </>
  )
}

function LineView({ line }: { line: Line }) {
  if (line.kind === 'running' || line.kind === 'unchanged') {
    return (
      <p role="status" className="text-sm text-muted-foreground">
        {line.kind === 'running' ? text.backupNowRunning : text.backupNowUnchanged}
      </p>
    )
  }
  if (line.kind === 'created') {
    return (
      <p role="status" className="text-sm text-success-text">
        {text.backupNowCreated}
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
