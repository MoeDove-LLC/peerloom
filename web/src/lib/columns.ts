/**
 * Which columns of a table fit side by side. The first column always counts as
 * important, then those of keep in their order, then the others. null when not
 * even the first and the two best of keep fit: the rows are shown as cards then.
 */
export function fitting(columns: string[], widths: number[], room: number, keep: string[], button = 48): string[] | null {
  const width = (key: string) => widths[columns.indexOf(key)] ?? 0
  if (columns.reduce((n, key) => n + width(key), 0) <= room) return columns
  const must = [...new Set([columns[0]!, ...keep.filter((k) => columns.includes(k))])]
  let left = room - button
  const shown = new Set<string>()
  for (const key of [...must, ...columns.filter((k) => !must.includes(k))]) {
    left -= width(key)
    if (left >= 0) shown.add(key)
    else if (must.includes(key) && shown.size < 3) return null
    else break
  }
  return columns.filter((k) => shown.has(k))
}
