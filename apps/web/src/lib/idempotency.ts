import { newIdempotencyKey } from './api'

/** Keeps one key for retries of the same confirmed action. */
export function createSubmissionKey(generate: () => string = newIdempotencyKey) {
  let identity: string | null = null
  let key: string | null = null

  return {
    forSubmission(nextIdentity: string): string {
      if (identity !== nextIdentity || key === null) {
        identity = nextIdentity
        key = generate()
      }
      return key
    },
    reset() {
      identity = null
      key = null
    },
  }
}
