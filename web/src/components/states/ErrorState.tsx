import { useEffect } from 'react'

import ErrorNotice from '@/components/states/ErrorNotice'
import { copy } from '@/copy/id'
import type { ApiError } from '@/lib/api'
import { errorText, type ErrorMessages } from '@/lib/errorCopy'

/**
 * Renders an ApiError as warm Indonesian copy.
 *
 * Never renders the wire `message` - it is English by design (ADR-014: the
 * API is a code surface) and showing it breaks CLAUDE.md rule 8. The raw
 * message goes to console.error for the maintainer only. `messages` are a
 * screen's own words for some codes, checked before the shared map; an
 * unmapped code falls back to a warm generic sentence (lib/errorCopy.ts).
 *
 * Terracotta --attention, not --destructive: Design-System.md reserves
 * --destructive for destructive actions (delete), and a failed request is not
 * one. Same as OfflineBanner - no alarm over an ordinary failure.
 *
 * `sentence` is a read's own words for any failure of it (#1067): what could not be read, said
 * the same whatever the code, so a failed read never looks like "not set up".
 */
export default function ErrorState({
  error,
  onRetry,
  messages,
  sentence,
}: {
  error: ApiError
  onRetry?: () => void
  messages?: ErrorMessages
  sentence?: string
}) {
  useEffect(() => {
    console.error('API error', error.code, error.message)
  }, [error])

  const text = sentence ?? errorText(error, messages)

  return <ErrorNotice action={onRetry && { label: copy.common.retry, onClick: onRetry }}>{text}</ErrorNotice>
}
