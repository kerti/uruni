import { describe, expect, it } from 'vitest'

import { copy } from '@/copy/id'
import { ApiError } from '@/lib/api'
import { errorText, hasCode, nullIfNotFound } from '@/lib/errorCopy'

describe('errorText', () => {
  it("prefers the screen's own words for its code", () => {
    const err = new ApiError('not_found', 'not found')
    expect(errorText(err, { not_found: 'Talangan ini sudah tidak ada.' })).toBe('Talangan ini sudah tidak ada.')
  })

  it('falls back to the shared map', () => {
    const err = new ApiError('not_found', 'not found')
    expect(errorText(err, { other_code: 'x' })).toBe(copy.common.errors.not_found)
    expect(errorText(err)).toBe(copy.common.errors.not_found)
  })

  it('falls back to the generic sentence, never the English wire message', () => {
    const err = new ApiError('something_new', 'An English message')
    expect(errorText(err)).toBe(copy.common.unknownError)
  })
})

describe('errorText for too many tries', () => {
  const after = (retryAfterSeconds?: number) => new ApiError('too_many_requests', '', false, { retryAfterSeconds })

  it.each([
    [1, 'Terlalu banyak percobaan. Coba lagi dalam 1 detik, ya.'],
    [32, 'Terlalu banyak percobaan. Coba lagi dalam 32 detik, ya.'],
    [60, 'Terlalu banyak percobaan. Coba lagi dalam 1 menit, ya.'],
    [64, 'Terlalu banyak percobaan. Coba lagi dalam 2 menit, ya.'],
    [300, 'Terlalu banyak percobaan. Coba lagi dalam 5 menit, ya.'],
  ])('says how long a wait of %i seconds is', (seconds, sentence) => {
    expect(errorText(after(seconds))).toBe(sentence)
  })

  it('keeps the general sentence when no wait is known, and a screen its own words', () => {
    expect(errorText(after())).toBe(copy.common.errors.too_many_requests)
    expect(errorText(after(32), { too_many_requests: 'x' })).toBe('x')
  })
})

describe('hasCode', () => {
  it('matches an ApiError by code only', () => {
    expect(hasCode(new ApiError('not_found', ''), 'not_found')).toBe(true)
    expect(hasCode(new ApiError('invalid_argument', ''), 'not_found')).toBe(false)
    expect(hasCode(new Error('not_found'), 'not_found')).toBe(false)
    expect(hasCode(undefined, 'not_found')).toBe(false)
  })
})

describe('nullIfNotFound', () => {
  it('answers null for not_found and rethrows anything else', () => {
    expect(nullIfNotFound(new ApiError('not_found', ''))).toBeNull()
    const other = new ApiError('network_error', '', true)
    expect(() => nullIfNotFound(other)).toThrow(other)
  })
})
