import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'

import { ToastProvider } from '@/components/toast/ToastProvider'
import { copy } from '@/copy/id'
import { takeReloadNotice, useReloadNotice } from '@/lib/reloadNotice'

function Shows() {
  useReloadNotice()
  return null
}

describe('reload notice (#1065)', () => {
  beforeEach(() => window.sessionStorage.clear())

  it('is read once', () => {
    window.sessionStorage.setItem('uruni.reloadNotice', 'undo_outcome_unknown')
    expect(takeReloadNotice()).toBe('undo_outcome_unknown')
    expect(takeReloadNotice()).toBeNull()
  })

  it('ignores a value this build does not know, and removes it', () => {
    window.sessionStorage.setItem('uruni.reloadNotice', '<b>anything</b>')
    expect(takeReloadNotice()).toBeNull()
    expect(window.sessionStorage.getItem('uruni.reloadNotice')).toBeNull()
  })

  it('shows the notice as a toast after the reload', async () => {
    window.sessionStorage.setItem('uruni.reloadNotice', 'restore_outcome_unknown')
    render(
      <ToastProvider>
        <Shows />
      </ToastProvider>,
    )
    expect(await screen.findByText(copy.restoreConfirm.outcomeUnknownLeft)).toBeInTheDocument()
  })
})
