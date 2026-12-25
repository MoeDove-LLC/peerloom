import type { TFunction } from 'i18next'
import type { Tone } from '@/pages/routing/kit'

// Meaning of the communities that the route servers set and accept. The
// numbers are a contract with members' routers; the words are in the locale files.
const reasons = new Set([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15])
const notes: Record<string, Tone> = { '1000:1': 'good', '1000:2': 'quiet', '1000:3': 'warn', '1001:0': 'quiet', '1001:1': 'good', '1001:2': 'warn', '1001:3': 'quiet', '1001:1000': 'quiet', '1001:1001': 'quiet', '1001:1002': 'warn', '1001:1100': 'quiet', '1001:1200': 'quiet' }
const wellKnown: Record<string, Tone> = { '65535:0': 'warn', '65535:1': 'quiet', '65535:9': 'quiet', '65535:666': 'warn', '65535:65281': 'quiet', '65535:65282': 'quiet', '65535:65283': 'quiet', '65535:65284': 'quiet' }

export type Label = { text: string; tone: Tone } | null

export function labelCommunity(t: TFunction, router: number, c: number[]): Label {
  const [a = 0, b = 0, x = 0] = c
  if (c.length === 2) {
    const key = `${a}:${b}`
    if (wellKnown[key]) return { text: t(`routing.wellKnown.${key.replace(':', '_')}`), tone: wellKnown[key] }
    if (a === 0 && b === router) return { text: t('routing.ask.nobody'), tone: 'quiet' }
    if (a === 0) return { text: t('routing.ask.notTo', { asn: b }), tone: 'quiet' }
    if (a === router && b !== router) return { text: t('routing.ask.to', { asn: b }), tone: 'quiet' }
    return null
  }
  if (a !== router) return null
  if (b === 1101 && reasons.has(x)) return { text: t(`routing.reason.${x}.title`), tone: 'bad' }
  if (notes[`${b}:${x}`]) return { text: t(`routing.note.${b}_${x}`), tone: notes[`${b}:${x}`]! }
  if (b === 0) return { text: x === 0 ? t('routing.ask.nobody') : t('routing.ask.notTo', { asn: x }), tone: 'quiet' }
  if (b === 1) return { text: x === 0 ? t('routing.ask.everybody') : t('routing.ask.to', { asn: x }), tone: 'quiet' }
  if (b >= 101 && b <= 103) return { text: x === 0 ? t('routing.ask.prependAll', { n: b - 100 }) : t('routing.ask.prepend', { n: b - 100, asn: x }), tone: 'quiet' }
  return null
}
export const isBlocked = (router: number, large: number[][]) => large.some((c) => c[0] === router && c[1] === 1101)
export const knownReason = (n: number) => reasons.has(n)
