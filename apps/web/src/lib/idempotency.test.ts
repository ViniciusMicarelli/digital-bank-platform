import { describe, expect, it, vi } from 'vitest'
import { createSubmissionKey } from './idempotency'

describe('submission idempotency keys', () => {
  it('reuses a key for retries and creates a new one for a new submission', () => {
    const makeKey = vi.fn().mockReturnValueOnce('key-one').mockReturnValueOnce('key-two')
    const submission = createSubmissionKey(makeKey)

    expect(submission.forSubmission('payment:10.00')).toBe('key-one')
    expect(submission.forSubmission('payment:10.00')).toBe('key-one')
    expect(submission.forSubmission('payment:20.00')).toBe('key-two')
    expect(makeKey).toHaveBeenCalledTimes(2)
  })

  it('creates a fresh key after the previous action succeeds', () => {
    const makeKey = vi.fn().mockReturnValueOnce('key-one').mockReturnValueOnce('key-two')
    const submission = createSubmissionKey(makeKey)

    expect(submission.forSubmission('payment:10.00')).toBe('key-one')
    submission.reset()
    expect(submission.forSubmission('payment:10.00')).toBe('key-two')
  })
})
