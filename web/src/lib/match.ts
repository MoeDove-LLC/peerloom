// How typed text finds an entry of a list, for choosers and the command palette.

/** One spelling for capitals, accents and full-width letters. */
export const fold = (s: string) => s.normalize('NFKD').replace(/\p{M}/gu, '').toLowerCase()
const split = (s: string) => fold(s).split(/\s+/).filter(Boolean)

/** How well the text fits: 0 when a word of it is what was typed, 1 when one begins that way, 2 when it is somewhere inside, and null when a typed word is missing. */
export function fits(typed: string, text: string): 0 | 1 | 2 | null {
  const words = split(typed)
  const all = fold(text)
  if (words.length === 0) return 2
  if (!words.every((w) => all.includes(w))) return null
  // "64500" and "as 64500" mean AS64500 before AS645001.
  const whole = words.join('').replace(/^as(?=\d)/, '')
  const parts = all.split(/[^\p{L}\p{N}:.]+/u).map((p) => p.replace(/^as(?=\d)/, ''))
  if (all === words.join(' ') || parts.includes(whole)) return 0
  return parts.some((p) => p.startsWith(whole)) || all.startsWith(words.join(' ')) ? 1 : 2
}

/** The entries that fit, best first. Equally good ones keep their order. */
export function search<T>(typed: string, items: T[], text: (v: T) => string): T[] {
  if (typed.trim() === '') return items
  return items.map((v) => [v, fits(typed, text(v))] as const).filter(([, n]) => n !== null).sort((a, b) => a[1]! - b[1]!).map(([v]) => v)
}

const small = new Set(['a', 'an', 'the', 'for', 'to', 'of', 'on', '一个', '给', '为', '的'])
/**
 * What is left of the typed text without the words that name an action: "" when
 * all of it did, null when none of it did. "offboard heanet" leaves "heanet".
 * Chinese has no spaces, so its words may also stand side by side. exact takes
 * only complete words, not their beginnings.
 */
export function without(typed: string, names: string, exact = false): string | null {
  const words = split(names).sort((a, b) => b.length - a.length)
  let used = false
  const rest = split(typed).filter((w) => {
    if (!words.some((x) => (exact || w.length < 2 ? x === w : x.startsWith(w)))) return true
    used = true
    return false
  }).map((w) => {
    if (!/\p{Script=Han}/u.test(w)) return w
    let left = w
    for (const x of words) if (/\p{Script=Han}/u.test(x) && left.includes(x)) { left = left.replace(x, ''); used = true }
    return !exact && left !== '' && words.some((x) => x.startsWith(left)) ? '' : left
  }).filter((w) => w !== '' && !small.has(w))
  return used ? rest.join(' ') : null
}
