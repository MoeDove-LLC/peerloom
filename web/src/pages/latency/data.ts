import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { type View, withView } from '@/pages/traffic/data'

/** unmeasured: nothing within the last quarter of an hour. */
export type State = 'ok' | 'loss' | 'silent' | 'unmeasured'
/** One address of a port, and how it answered last. Times are milliseconds, lost is a share. */
export type Address = {
  id: number; family: 4 | 6; address: string; vlanId: number; vlan: string; portId: number; memberId: number; member: string
  why: '' | 'private' | 'no_ping' | 'not_in_service'; state: State; lastAt: number; lost: number | null; lowest: number | null; median: number | null; highest: number | null; picture: boolean
}
/** End of the period, fastest, median, slowest, share lost. */
export type Point = [number, number | null, number | null, number | null, number]
export type Series = {
  address: Address; period: string; start: number; end: number; step: number; points: Point[]; stats: { lowest: number | null; median: number | null; highest: number | null; lost: number; measured: number } | null
  lastAt: number; stale: boolean; picture: boolean; source: string; now: number
}
export type Probe = { source: string; host: string; username: string; lastAt: number; targets: number; answered: number; elsewhere: number; ignored: number; silent: boolean }

export const pathOf = (a: Pick<Address, 'id' | 'family'>) => `/latency/addresses/${a.id}/ipv${a.family}`
/** The category is about traffic only. */
const time = ({ period, start, end }: View): View => ({ period, start, end })

// New values come every five minutes, see pages/traffic/data.ts.
const refresh = 60_000
export const useAddresses = (port: number) => useQuery({ queryKey: ['latency', 'port', port], queryFn: ({ signal }) => api<{ items: Address[] }>(`/latency/ports/${port}`, { signal }), refetchInterval: refresh, retry: false })
export const useLatency = (a: Address, view: View) => {
  const path = pathOf(a), v = time(view)
  return useQuery({
    queryKey: ['latency', 'series', path, v.period, v.start, v.end], queryFn: ({ signal }) => api<Series>(withView(path, v), { signal }),
    placeholderData: (old, query) => (query?.queryKey[2] === path ? old : undefined), refetchInterval: refresh, retry: false,
  })
}
export const csvOf = (a: Address, view: View) => `/api${withView(pathOf(a), { ...time(view), format: 'csv' })}`

/** How high a chart reaches. One slow answer would press the medians flat, so the band is cut off at four times the highest of them. */
export function ceiling(points: Point[]) {
  const top = (i: 2 | 3) => points.reduce((n, p) => Math.max(n, p[i] ?? 0), 0)
  return Math.min(top(3), 4 * top(2))
}

export function useLatencyFormat() {
  const { language } = useTranslation().i18n
  return useMemo(() => {
    const lang = language === 'zh' ? 'zh-CN' : 'en-GB'
    const digits = new Intl.NumberFormat(lang, { maximumSignificantDigits: 3 })
    const share = new Intl.NumberFormat(lang, { style: 'percent', maximumFractionDigits: 1 })
    return {
      plain: (v: number) => digits.format(v),
      /** Three digits say enough: 0.312 ms, 14.8 ms. */
      ms: (v: number | null | undefined) => (v === null || v === undefined ? '–' : `${digits.format(v)} ms`),
      share: (v: number | null | undefined) => (v === null || v === undefined ? '–' : share.format(v)),
    }
  }, [language])
}
