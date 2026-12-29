import { useEffect } from 'react'

import { useToast } from '@/components/toast/useToast'
import { copy } from '@/copy/id'

/**
 * A message that has to outlive a full page reload (#1065). A restore or an undo whose
 * answer was lost after the treasurer left its dialog may have replaced every record on
 * screen (ADR-061), and this app has no shared cache to drop, so the honest refresh is a
 * reload. A toast shown before it would vanish with the page, so the kind of notice
 * rides over the reload in sessionStorage and is shown, once, when the app comes back.
 *
 * Only the kind is stored, never text: what is shown always comes from the copy file.
 */
export type ReloadNotice = 'restore_outcome_unknown' | 'undo_outcome_unknown'

const storageKey = 'uruni.reloadNotice'

const noticeText: Record<ReloadNotice, string> = {
  restore_outcome_unknown: copy.restoreConfirm.outcomeUnknownLeft,
  undo_outcome_unknown: copy.restoreConfirm.undoOutcomeUnknownLeft,
}

/** Leaves notice for the next page load and reloads. A browser that refuses storage still reloads. */
export function reloadWithNotice(notice: ReloadNotice): void {
  try {
    window.sessionStorage.setItem(storageKey, notice)
  } catch {
    // Private mode or a full quota: the data reloads anyway, without the sentence.
  }
  window.location.reload()
}

/** Reads and removes the waiting notice, if it is one this build knows. */
export function takeReloadNotice(): ReloadNotice | null {
  try {
    const stored = window.sessionStorage.getItem(storageKey)
    if (stored === null) return null
    window.sessionStorage.removeItem(storageKey)
    return stored in noticeText ? (stored as ReloadNotice) : null
  } catch {
    return null
  }
}

/** Shows a notice left by reloadWithNotice as an attention toast (it stays until dismissed). */
export function useReloadNotice(): void {
  const toast = useToast()
  useEffect(() => {
    const notice = takeReloadNotice()
    if (notice) toast.attention(noticeText[notice])
  }, [toast])
}
