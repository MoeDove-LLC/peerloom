import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { api } from '@/lib/api'

export const periods = ['day', 'week', 'month', 'year'] as const
export type Period = (typeof periods)[number]
export const categories = ['bits', 'packets', 'broadcasts', 'errors', 'discards'] as const
export type Category = (typeof categories)[number]
/** One IP version, estimated from samples. Without it, both as switches count them. */
export const protocols = ['ipv4', 'ipv6'] as const
export type Protocol = (typeof protocols)[number]

const second = z.number().int().min(1).optional().catch(undefined)
/** What a chart shows, kept in the address. start and end replace the period. */
export const viewSearch = z.object({ period: z.enum(periods).optional().catch(undefined), start: second, end: second, category: z.enum(categories).optional().catch(undefined), protocol: z.enum(protocols).optional().catch(undefined) })
export type View = z.infer<typeof viewSearch>

export type Pair = { in: number | null; out: number | null }
export type Stats = { current: Pair; average: Pair; peak: Pair; peakInAt: number; peakOutAt: number; percentile95: Pair; percentileStep: number; total: Pair; measured: number }
/** End of the period, in, out, highest in, highest out, share of the ports measured. */
export type Point = [number, number | null, number | null, number | null, number | null, number]
export type Series = {
  subject: { kind: string; id: number; name: string; detail: string; memberId: number; portId: number }
  category: Category; categories: Category[]; period: Period | ''; start: number; end: number; step: number; points: Point[]; stats: Stats | null
  /** Up to then the values come from the older system, 0 when none does. */
  older: number
  ports: number; capacity: number; leftOut: number; lastAt: number; stale: boolean; empty: '' | 'waiting' | 'nothing'; now: number
  protocol: Protocol | 'all'; protocols: Protocol[]; sampled: boolean; samples: number; error: number | null; atLeast: boolean; vlans?: Scope[]
}
export type Scope = { id: number; name: string; detail: string }
export type Scopes = { exchange: boolean; infrastructures: Scope[]; facilities: Scope[]; switches: Scope[]; vlans: Scope[]; coreLinks: Scope[]; ranking: boolean; memberId: number; unread: number; pairs: boolean }
export type PortTraffic = {
  id: number; name: string; lag: boolean; ports: number; capacity: number; stats: Stats | null
  links: { id: number; switch: string; switchPort: string; facility: string; state: string; role: string; fanoutFor: string; speedMbps: number; limitMbps: number; polled: boolean; stats: Stats | null }[]
}

/** Address with the parts of a view that are set. */
export const withView = (path: string, view: View & { format?: 'csv' }) => {
  const p = new URLSearchParams(Object.entries(view).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)]))
  return p.size ? `${path}${path.includes('?') ? '&' : '?'}${p}` : path
}

// New values come every five minutes. A chart that is open asks a little more
// often, so that it is never far behind.
const refresh = 60_000

export const useSeries = (path: string, view: View) => useQuery({
  queryKey: ['traffic', 'series', path, view.period, view.start, view.end, view.category, view.protocol],
  queryFn: ({ signal }) => api<Series>(withView(path, view), { signal }),
  // Changing the period keeps the old chart until the new one is there, but
  // never the chart of something else.
  placeholderData: (old, query) => (query?.queryKey[2] === path ? old : undefined),
  refetchInterval: refresh, retry: false,
})
export const useMemberPorts = (id: number, view: View) => useQuery({
  queryKey: ['traffic', 'member-ports', id, view.period, view.start, view.end, view.category, view.protocol],
  queryFn: ({ signal }) => api<{ items: PortTraffic[] }>(withView(`/traffic/members/${id}/ports`, view), { signal }),
  placeholderData: (old, query) => (query?.queryKey[2] === id ? old : undefined), refetchInterval: refresh, retry: false,
})
export const useScopes = () => useQuery({ queryKey: ['traffic', 'scopes'], queryFn: ({ signal }) => api<Scopes>('/traffic/scopes', { signal }), staleTime: refresh })

/** Where the words for the two directions are. Between two members they are seen from one of them, otherwise from the exchange. */
export const waysOf = (d: Pick<Series, 'subject'>) => (d.subject.kind === 'pair' ? 'flows.way' : 'traffic')
/** Both stand on one page, so a colour means one way through the exchange: what a member received is what the exchange sent out. */
export const colourOf = (words: string, way: 'in' | 'out') => (words === 'flows.way' ? (way === 'in' ? 'out' : 'in') : way)

const prefixes = ['', 'k', 'M', 'G', 'T', 'P', 'E']
/** Splits a number into three digits and the prefix that fits it. */
export function scaled(v: number, scale = v): [number, string] {
  let n = Math.abs(scale), i = 0
  // 999.6 would be rounded to 1000.
  while (n >= 999.5 && i < prefixes.length - 1) { n /= 1000; i++ }
  return [v / 1000 ** i, prefixes[i]!]
}

export function useTrafficFormat() {
  const { t, i18n } = useTranslation()
  const lang = i18n.language === 'zh' ? 'zh-CN' : 'en-GB'
  return useMemo(() => {
    const digits = new Intl.NumberFormat(lang, { maximumSignificantDigits: 3 })
    const percent = new Intl.NumberFormat(lang, { style: 'percent', maximumFractionDigits: 1 })
    const clock = new Intl.DateTimeFormat(lang, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    const recent = new Intl.DateTimeFormat(lang, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    const older = new Intl.DateTimeFormat(lang, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    const moment = { format: (d: Date) => (d.getFullYear() === new Date().getFullYear() ? recent : older).format(d) }
    const day = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeZone: 'UTC' })
    const axis = (timeZone?: string) => ({ day: new Intl.DateTimeFormat(lang, { day: 'numeric', month: 'short', timeZone }), month: new Intl.DateTimeFormat(lang, { month: 'short', year: '2-digit', timeZone }) })
    const here = axis(), utc = axis('UTC')
    const unit = (c: Category) => (c === 'bits' ? 'bit/s' : c === 'errors' || c === 'discards' ? t('traffic.unit.frames') : t('traffic.unit.packets'))
    const amount = (v: number | null | undefined, u: string, scale?: number) => {
      if (v === null || v === undefined) return '–'
      const [n, prefix] = scaled(v, scale ?? v)
      return `${digits.format(n)} ${prefix}${u}`
    }
    const at = (seconds: number) => new Date(seconds * 1000)
    const length = (seconds: number) => {
      const [key, size] = seconds >= 86400 ? ['days', 86400] as const : seconds >= 3600 ? ['hours', 3600] as const : ['minutes', 60] as const
      return t(`traffic.length.${key}`, { count: Math.round(seconds / size * 10) / 10 })
    }
    return {
      unit, amount,
      /** How long a step is, in the unit that fits. */
      length,
      /** A rate with its unit, like 1.23 Gbit/s. */
      rate: (v: number | null | undefined, c: Category) => amount(v, unit(c)),
      /** What went through altogether. Bits add up to bytes. */
      total: (v: number | null | undefined, c: Category) => (c === 'bits' ? amount(v, 'B') : amount(v, '').trim()),
      percent: (v: number) => percent.format(v),
      /** The same for a part of something that is there, however small it is. */
      part: (v: number) => (v < 0.0005 ? `<${percent.format(0.001)}` : percent.format(v)),
      clock: (s: number) => clock.format(at(s)),
      /** A mark on the axis of a chart, whose marks are that far apart. Charts of whole days go by UTC. */
      mark: (s: number, apart: number, step: number) => {
        const d = at(s), f = step >= 86400 ? utc : here
        return apart >= 28 * 86400 ? f.month.format(d) : apart >= 86400 || (d.getHours() === 0 && d.getMinutes() === 0) ? f.day.format(d) : clock.format(d)
      },
      moment: (s: number) => moment.format(at(s)),
      /** Period that ends at s. Whole days are UTC days. */
      span: (s: number, step: number) => {
        // The period that is going on ends early, but it began at a round time.
        const start = at((Math.ceil(s / step) - 1) * step)
        if (step >= 86400) return day.format(start)
        const from = moment.format(start), to = start.toDateString() === at(s).toDateString() ? clock.format(at(s)) : moment.format(at(s))
        return `${from} – ${to}`
      },
    }
  }, [t, lang])
}
