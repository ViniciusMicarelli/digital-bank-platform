/** Keep a mutation's feedback on screen long enough (1.5–2.5 s) for the user to notice it. */
export async function withMinDuration<T>(
  operation: Promise<T>,
  minMs = 1500 + Math.round(Math.random() * 1000),
): Promise<T> {
  const delay = new Promise<void>((resolve) => setTimeout(resolve, minMs))
  const [result] = await Promise.allSettled([operation, delay])
  if (result.status === 'rejected') throw result.reason
  return result.value as T
}
