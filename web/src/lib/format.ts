import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

const MINUTE = 60, HOUR = 3600, DAY = 86_400
type At = string | number | Date | null | undefined
const units = [[1_000_000, 'Tbit/s'], [1000, 'Gbit/s'], [1, 'Mbit/s']] as const

/** How this interface writes numbers, speeds and times. zone is only for tests: people see their own time zone. */
export function formats(language: string, zone?: string) {
  const lang = language === 'zh' ? 'zh-CN' : 'en-GB'
  const number = new Intl.NumberFormat(lang, { maximumFractionDigits: 2 })
  const minutes = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short', timeZone: zone })
  const clock = new Intl.DateTimeFormat(lang, { timeStyle: 'short', timeZone: zone })
  const seconds = new Intl.DateTimeFormat(lang, { dateStyle: 'long', timeStyle: 'long', timeZone: zone })
  const zones = new Intl.DateTimeFormat(lang, { hour: 'numeric', timeZone: zone, timeZoneName: 'short' })
  const date = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeZone: zone })
  const calendar = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeZone: 'UTC' })
  const near = new Intl.RelativeTimeFormat(lang, { numeric: 'always' })
  const now = new Intl.RelativeTimeFormat(lang, { numeric: 'auto' }).format(0, 'second')
  const read = (at: At) => { const d = at === null || at === undefined || at === '' ? null : new Date(at); return d && !Number.isNaN(d.getTime()) ? d : null }
  const known = (f: (d: Date) => string) => (at: At) => { const d = read(at); return d ? f(d) : '' }
  const ago = (at: At, from = Date.now()) => {
    const d = read(at)
    if (!d) return ''
    const s = (d.getTime() - from) / 1000
    const [unit, size] = Math.abs(s) >= DAY ? ['day', DAY] as const : Math.abs(s) >= HOUR ? ['hour', HOUR] as const : ['minute', MINUTE] as const
    return Math.abs(s) < MINUTE ? now : near.format(Math.trunc(s / size), unit)
  }
  return {
    number: (n: number) => number.format(n),
    /** A speed in Mbit/s, as "10 Gbit/s". Nothing for an unknown one. */
    speed: (mbps: number | null | undefined) => {
      const [size, unit] = units.find(([n]) => (mbps ?? 0) >= n) ?? units[2]!
      return mbps ? `${number.format(mbps / size)} ${unit}` : ''
    },
    bytes: (n: number) => {
      const unit = Math.min(4, n < 1 ? 0 : Math.floor(Math.log2(n) / 10))
      return `${number.format(Math.round((n / 1024 ** unit) * 10) / 10)} ${['B', 'KB', 'MB', 'GB', 'TB'][unit]}`
    },
    /** A calendar day such as "2026-12-24": the day at the exchange, whatever the reader's time zone is. */
    day: (day: string | null | undefined) => { const d = read(day?.slice(0, 10)); return d ? calendar.format(d) : '' },
    /** "24 Dec 2026, 14:05" */
    time: known((d) => minutes.format(d)),
    /** "14:05", for what ends within the hour. Rounded up, so that it is over by then. */
    clock: known((d) => clock.format(new Date(Math.ceil(d.getTime() / 60_000) * 60_000))),
    /** The same with the time zone, for times that people in other places plan by. */
    zoned: known((d) => `${minutes.format(d)} ${zones.formatToParts(d).find((p) => p.type === 'timeZoneName')?.value ?? ''}`.trim()),
    /** To the second and with the time zone, for tooltips. */
    full: known((d) => seconds.format(d)),
    /** "3 hours ago", "in 2 days" */
    ago,
    /** For lists: how long ago within a week, the date after that. */
    near: (at: At, from = Date.now()) => { const d = read(at); return d ? (Math.abs(d.getTime() - from) < 7 * DAY * 1000 ? ago(d, from) : date.format(d)) : '' },
  }
}

export function useFormat() {
  const { language } = useTranslation().i18n
  return useMemo(() => formats(language), [language])
}
