/**
 * The moments between which the days of a filter lie: from midnight on the
 * first to midnight after the last, where the reader is. A day can have 23 or
 * 25 hours, so the next one is asked for by its number.
 */
export function dayLimits(from?: string, to?: string): { from?: string; to?: string } {
  const start = (day: string, add = 0) => {
    const [y = 0, m = 1, d = 1] = day.split('-').map(Number)
    return new Date(y, m - 1, d + add).toISOString()
  }
  return { from: from && start(from), to: to && start(to, 1) }
}
