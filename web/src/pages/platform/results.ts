/** What a run of a background job says about itself: internal/jobs/result.go. */
export type Result = { code: string; counts?: { name: string; n: number }[]; detail?: string }
type Texts = { t: (key: string, values: Record<string, unknown>) => string; exists: (key: string, values?: { count: number }) => boolean }

/**
 * A result as short statements, such as "5 switches read" and "1 did not
 * answer". The first number is always told, the others only when there is
 * something to tell. null for a code this version has no words for.
 */
export function statements({ code, counts = [] }: Result, { t, exists }: Texts): string[] | null {
  const key = `platform.jobs.result.${code}`
  const values = Object.fromEntries(counts.map((c) => [c.name, c.n]))
  const told = counts.filter((c, i) => (i === 0 || c.n !== 0) && exists(`${key}.${c.name}`, { count: c.n })).map((c) => t(`${key}.${c.name}`, { ...values, count: c.n }))
  // The key of a group of texts exists as well, but is no text.
  if (told.length > 0) return told
  return counts.every((c) => !exists(`${key}.${c.name}`, { count: c.n })) && exists(key) ? [t(key, values)] : null
}
