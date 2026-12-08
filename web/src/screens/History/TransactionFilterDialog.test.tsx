import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import TransactionFilterDialog from '@/screens/History/TransactionFilterDialog'
import { copy } from '@/copy/id'
import { chooseOption, selectedOptionName } from '@/test/select'
import { noFilters, type TransactionFilters } from '@/lib/transactionFilters'

const label = copy.record.directionLabel

function dialog(open: boolean, filters: TransactionFilters) {
  return (
    <TransactionFilterDialog open={open} filters={filters} purposes={[]} accounts={[]} members={[]} onApply={vi.fn()} onClose={vi.fn()} />
  )
}

describe('TransactionFilterDialog', () => {
  it('seeds the draft from the applied filters on every open, dropping an unapplied pick', async () => {
    const { rerender } = render(dialog(true, noFilters))
    await chooseOption(label, copy.record.directionIn)
    expect(selectedOptionName(label)).toBe(copy.record.directionIn)

    rerender(dialog(false, noFilters))
    rerender(dialog(true, { ...noFilters, direction: 'out' }))

    expect(await screen.findByRole('combobox', { name: label })).toBeInTheDocument()
    expect(selectedOptionName(label)).toBe(copy.record.directionOut)
  })

  it('keeps what she is picking when the parent hands a fresh filters object while open', async () => {
    const { rerender } = render(dialog(true, noFilters))
    await chooseOption(label, copy.record.directionIn)

    rerender(dialog(true, { ...noFilters }))

    expect(selectedOptionName(label)).toBe(copy.record.directionIn)
  })
})
