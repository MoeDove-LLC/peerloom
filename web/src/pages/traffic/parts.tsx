import { type ReactNode, Suspense, lazy, useId, useState } from 'react'
import { ChartLine, Download, Table2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { cn } from '@/lib/cn'
import { Ago, useProblem } from '@/pages/platform/parts'
import { SampleNotes } from '@/pages/flows/notes'
import { type Pair, type Protocol, type Series, type Stats, type View, categories, colourOf, periods, useSeries, useTrafficFormat, waysOf, withView } from '@/pages/traffic/data'
import { Button } from '@/ui/button'
import { Empty, Notice } from '@/ui/notice'

const Chart = lazy(() => import('@/pages/traffic/chart'))
const link = 'inline-flex h-9 cursor-pointer items-center gap-2 whitespace-nowrap rounded-lg px-2.5 text-muted hover:bg-raised hover:text-ink'

/** Short line in the colour of a direction. The word always stands beside it. */
export const Key = ({ way, className }: { way: 'in' | 'out'; className?: string }) => <span aria-hidden className={cn('mr-1.5 inline-block h-[3px] w-3.5 shrink-0 rounded-full align-middle', way === 'in' ? 'bg-flow-in' : 'bg-flow-out', className)} />

/** One choice of a few, side by side. */
export function Choice<T extends string>({ label, value, options, onChange }: { label: string; value: T | ''; options: readonly { value: T; label: string }[]; onChange: (v: T) => void }) {
  const name = useId()
  return (
    <fieldset className="inline-flex min-w-0 max-w-full overflow-x-auto rounded-lg border bg-surface p-0.5">
      <legend className="sr-only">{label}</legend>
      {options.map((o) => (
        <label key={o.value} className="cursor-pointer whitespace-nowrap rounded-md px-2.5 py-1 has-checked:bg-brand-soft has-checked:font-medium has-focus-visible:outline-2 has-focus-visible:-outline-offset-1 has-focus-visible:outline-brand">
          <input type="radio" name={name} value={o.value} checked={value === o.value} onChange={() => onChange(o.value)} className="sr-only" />{o.label}
        </label>
      ))}
    </fieldset>
  )
}

const box = 'h-9 cursor-pointer rounded-lg border bg-surface px-2.5'
const day = 86400
const dateOf = (s: number) => new Date(s * 1000).toISOString().slice(0, 10)

/** Period, free range and what is counted, unless open is empty. One row for everything below it. */
export function ViewControls({ view, onView, open = categories, protocols = [], children, range = true }: { view: View; onView: (v: View) => void; open?: readonly View['category'][]; /** IP versions to choose from, where samples tell them apart. */ protocols?: readonly Protocol[]; children?: ReactNode; range?: boolean }) {
  const { t } = useTranslation()
  const free = view.start !== undefined
  const [custom, setCustom] = useState(false)
  const now = Math.floor(Date.now() / 1000)
  const from = view.start ? dateOf(view.start) : '', to = view.start ? dateOf((view.end ?? now) - 1) : ''
  // Whole UTC days, as the daily values are stored.
  const pick = (a: string, b: string) => {
    const x = Date.parse(a) / 1000, y = Date.parse(b) / 1000
    if (!(x > 0 && y > 0) || x > now) return
    const start = Math.min(x, y), end = Math.max(x, y) + day
    onView({ ...view, period: undefined, start, end: end < now ? end : undefined })
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      {children}
      <Choice label={t('traffic.period.label')} value={free || custom ? 'free' : view.period ?? 'day'} options={[...periods.map((p) => ({ value: p, label: t(`traffic.period.${p}`) })), ...(range ? [{ value: 'free' as const, label: t('traffic.period.free') }] : [])]}
        onChange={(p) => { if (p === 'free') return setCustom(true); setCustom(false); onView({ ...view, start: undefined, end: undefined, period: p === 'day' ? undefined : p }) }} />
      {(free || custom) && (
        <span className="inline-flex flex-wrap items-center gap-2">
          <input type="date" aria-label={t('traffic.period.from')} max={dateOf(now)} value={from} onChange={(e) => pick(e.target.value, to || e.target.value)} className={box} />
          <span aria-hidden className="text-muted">–</span>
          <input type="date" aria-label={t('traffic.period.to')} max={dateOf(now)} value={to} onChange={(e) => pick(from || e.target.value, e.target.value)} className={box} />
        </span>
      )}
      {open.length > 0 && <select aria-label={t('traffic.category.label')} value={view.category ?? 'bits'} onChange={(e) => onView({ ...view, category: e.target.value === 'bits' ? undefined : e.target.value as View['category'] })} className={box}>
        {categories.filter((c) => open.includes(c) || c === view.category).map((c) => <option key={c} value={c}>{t(`traffic.category.${c}`)}</option>)}
      </select>}
      {(protocols.length > 0 || view.protocol) && (
        <select aria-label={t('flows.protocol.label')} value={view.protocol ?? ''} className={box}
          // Samples know bits and packets only.
          onChange={(e) => onView({ ...view, protocol: (e.target.value || undefined) as Protocol | undefined, category: e.target.value && view.category !== 'packets' ? undefined : view.category })}>
          <option value="">{t('flows.protocol.all')}</option>
          {(['ipv4', 'ipv6'] as const).map((p) => <option key={p} value={p}>{t(`flows.protocol.${p}`)}</option>)}
        </select>
      )}
    </div>
  )
}

/** Both directions of one figure. */
export function Both({ value, show, words = 'traffic' }: { value: Pair; show: (v: number | null) => string; words?: string }) {
  const { t } = useTranslation()
  return <>{(['in', 'out'] as const).map((way) => <span key={way} className="relative block whitespace-nowrap"><Key way={colourOf(words, way)} /><span className="sr-only">{t(`${words}.${way}`)} </span>{show(value[way])}</span>)}</>
}

function Figures({ data, stats: s }: { data: Series; stats: Stats }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const rate = (v: number | null) => f.rate(v, data.category)
  const most = Math.max(s.peak.in ?? 0, s.peak.out ?? 0)
  const now = data.end >= data.lastAt // a range that ended earlier has a last value of its own
  const tiles: [string, Pair, (v: number | null) => string, ReactNode][] = [
    [now ? 'current' : 'last', s.current, rate, now && data.lastAt > 0 && <Ago at={new Date(data.lastAt * 1000).toISOString()} />],
    ['average', s.average, rate, s.measured < 0.95 && t('traffic.measured', { share: f.percent(s.measured) })],
    ['highest', s.peak, rate, data.category === 'bits' && data.capacity > 0 ? t('traffic.ofCapacity', { share: f.percent(most / data.capacity), value: f.rate(data.capacity, 'bits') }) : data.atLeast && t('flows.orHigher')],
    ['percentile', s.percentile95, rate, s.percentileStep > 300 && t('traffic.percentileOf', { step: f.length(s.percentileStep) })],
    ['total', s.total, (v) => f.total(v, data.category), null],
  ]
  return (
    <dl className="grid grid-cols-2 gap-x-6 gap-y-4 border-t px-5 py-4 sm:grid-cols-3 lg:grid-cols-5">
      {tiles.map(([key, value, show, note]) => (
        <div key={key}><dt className="text-[13px] text-muted">{t(`traffic.figure.${key}`)}</dt><dd className="font-medium tabular-nums"><Both value={value} show={show} words={waysOf(data)} />{note && <span className="block text-[13px] font-normal text-muted">{note}</span>}</dd></div>
      ))}
    </dl>
  )
}

/** The chart as text, newest first. */
function Values({ data, label }: { data: Series; label: string }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const top = data.step > 300, words = waysOf(data)
  return (
    <div className="max-h-96 overflow-auto border-t" tabIndex={0} role="region" aria-label={label}>
      <table className="w-full text-right">
        <caption className="sr-only">{label}</caption>
        <thead className="sticky top-0 bg-surface text-[13px] text-muted"><tr>
          <th scope="col" className="px-5 py-2 text-left font-medium">{t('traffic.time')}</th><th scope="col" className="px-3 py-2 font-medium">{t(`${words}.in`)}</th><th scope="col" className="px-3 py-2 font-medium last:pr-5">{t(`${words}.out`)}</th>
          {top && <><th scope="col" className="px-3 py-2 font-medium">{t(`${words}.highestIn`)}</th><th scope="col" className="px-5 py-2 font-medium">{t(`${words}.highestOut`)}</th></>}
        </tr></thead>
        <tbody className="divide-y divide-line">{data.points.toReversed().map((p) => (
          <tr key={p[0]}><th scope="row" className="whitespace-nowrap px-5 py-1.5 text-left font-normal">{f.span(p[0], data.step)}</th>{p.slice(1, top ? 5 : 3).map((v, i) => <td key={i} className="whitespace-nowrap px-3 py-1.5 last:pr-5">{f.rate(v, data.category)}</td>)}</tr>
        ))}</tbody>
      </table>
    </div>
  )
}

/** Devices without a usable counter give periods that hold nothing. */
const known = (d: Series) => d.points.some((p) => p[1] !== null || p[2] !== null) && !unseen(d)
/** Samples arrived, but none of them belongs to this. A flat line would look like an exact zero. */
const unseen = (d: Series) => d.sampled && d.points.length > 0 && d.points.every((p) => !p[1] && !p[2])

const Loading = ({ height }: { height: number }) => { const { t } = useTranslation(); return <p role="status" className="grid place-items-center text-muted" style={{ height }}>{t('list.loading')}</p> }

/** Why there is no chart, in the words of the reader. */
function Nothing({ data }: { data: Series }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  return data.sampled ? <Empty title={t(unseen(data) ? 'flows.empty.none' : data.lastAt ? 'traffic.empty.period' : 'flows.empty.never')} hint={unseen(data) ? t('flows.empty.noneHint') : data.lastAt ? t('traffic.empty.last', { time: f.moment(data.lastAt) }) : t('flows.empty.neverHint')} />
    : data.empty === 'nothing' ? <Empty title={t('traffic.empty.nothing')} hint={t(`traffic.empty.nothingHint.${data.subject.kind === 'vlan' && data.leftOut > 0 ? 'vlan' : 'any'}`)} />
    : data.points.length > 0 ? <Empty title={t('traffic.empty.uncounted')} hint={t('traffic.empty.uncountedHint')} />
    : data.empty === 'waiting' ? <Empty title={t('traffic.empty.waiting')} hint={t('traffic.empty.waitingHint')} />
      : <Empty title={t('traffic.empty.period')} hint={data.lastAt ? t('traffic.empty.last', { time: f.moment(data.lastAt) }) : undefined} />
}

export function TrafficProblem({ error, retry }: { error: unknown; retry: () => void }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  const closed = error instanceof ApiError && [401, 403].includes(error.status)
  return <div className="p-4"><Notice tone={closed ? 'info' : 'bad'}><p>{closed ? t(error.status === 401 ? 'traffic.closedVisitor' : 'traffic.closed') : text(error)}</p>{!closed && <Button className="mt-3" onClick={retry}>{t('action.retry')}</Button>}</Notice></div>
}

/** A chart with its figures, a table of the same values and a download. */
export function TrafficPanel({ path, view, onView, title, controls = true, open, children }: { path: string; view: View; onView: (v: View) => void; title?: (s: Series) => ReactNode; /** false when the page already has the controls. */ controls?: boolean; /** What can be counted, until the answer says so. */ open?: readonly View['category'][]; children?: ReactNode }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const series = useSeries(path, view)
  const [table, setTable] = useState(false)
  const [highest, setHighest] = useState(true)
  const d = series.data
  const label = d ? t('traffic.chartOf', { name: d.subject.name || t('traffic.scope.exchange'), category: t(`traffic.category.${d.category}`) }) : ''
  const stale = d?.stale && d.end >= d.lastAt
  const partial = d?.points.filter((p) => p[5] < 0.999).length ?? 0
  return (
    <div className="space-y-4">
      {controls && <ViewControls view={view} onView={onView} open={d?.categories ?? open} protocols={d?.protocols}>{children}</ViewControls>}
      <section aria-label={label || t('traffic.title')} className="overflow-hidden rounded-xl border bg-surface">
        {d && title && <header className="border-b px-5 py-3">{title(d)}</header>}
        {series.isError && !d ? <TrafficProblem error={series.error} retry={() => void series.refetch()} /> : !d ? <Loading height={300} /> : !known(d) ? <Nothing data={d} /> : (
          <div aria-busy={series.isPlaceholderData} className={cn('transition-opacity', series.isPlaceholderData && 'opacity-60')}>
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-5 pt-3">
              <p className="flex flex-wrap gap-x-4">{(['in', 'out'] as const).map((way) => <span key={way} title={t(`${waysOf(d)}.${way}Hint`, { of: d.subject.detail, with: d.subject.name })}><Key way={colourOf(waysOf(d), way)} />{t(`${waysOf(d)}.${way}`)}</span>)}</p>
              {d.step > 300 && <label className="flex cursor-pointer items-center gap-2 text-[13px] text-muted"><input type="checkbox" checked={highest} onChange={(e) => setHighest(e.target.checked)} className="size-4 accent-brand" />{t('traffic.showHighest')}</label>}
            </div>
            <div className="px-2 pb-1 sm:px-4"><Suspense fallback={<Loading height={280} />}><Chart data={d} height={280} highest={highest && d.step > 300} label={label} onZoom={(start, end) => onView({ ...view, period: undefined, start, end })} /></Suspense></div>
            {d.stats && <Figures data={d} stats={d.stats} />}
            {d.sampled && <SampleNotes data={d} partial={partial} />}
            {(stale || (partial > 0 && !d.sampled) || d.leftOut > 0) && (
              <div className="space-y-1 border-t px-5 py-3 text-[13px]">
                {stale && <p role="status" className="font-medium text-warn">{t('traffic.stale', { time: f.moment(d.lastAt) })}</p>}
                {partial > 0 && !d.sampled && <p className="text-muted">{t('traffic.partial', { count: partial, total: d.points.length })}</p>}
                {d.leftOut > 0 && <p className="text-muted">{t('traffic.leftOut', { count: d.leftOut })}</p>}
              </div>
            )}
            {d.older > 0 && <p className="border-t px-5 py-3 text-[13px] text-muted">{t('traffic.older', { time: f.moment(d.older) })}</p>}
            {table && <Values data={d} label={label} />}
            <footer className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t px-2.5 py-1.5">
              <p className="px-2.5 text-[13px] text-muted">{t('traffic.resolution', { step: f.length(d.step) })} {!d.subject.kind.startsWith('core') && d.subject.kind !== 'pair' && t(d.subject.kind.startsWith('switch') ? 'traffic.directionsSwitch' : 'traffic.directions')}</p>
              <span className="flex flex-wrap"><button type="button" aria-expanded={table} onClick={() => setTable(!table)} className={link}>{table ? <ChartLine aria-hidden className="size-4" /> : <Table2 aria-hidden className="size-4" />}{t(table ? 'traffic.hideTable' : 'traffic.showTable')}</button>
                <a href={`/api${withView(path, { ...view, format: 'csv' })}`} download className={link}><Download aria-hidden className="size-4" />CSV</a></span>
            </footer>
          </div>
        )}
      </section>
    </div>
  )
}

/** A chart among others: a name, the latest values and the shape of the day. */
export function Glance({ path, view = {}, title, aside, note, hideEmpty, height = 90 }: { path: string; view?: View; title: ReactNode; aside?: ReactNode; note?: string; /** Leaves the whole card out while nothing is measured. */ hideEmpty?: boolean; height?: number }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const series = useSeries(path, view)
  const d = series.data
  const stale = d?.stale && d.end >= d.lastAt // a range that ended earlier is no news
  if (hideEmpty && (d?.empty === 'nothing' || (series.isError && !d))) return null
  return (
    <section className="overflow-hidden rounded-xl border bg-surface">
      <header className="flex flex-wrap items-baseline justify-between gap-x-4 px-5 pt-3"><h2 className="font-semibold">{title}</h2>{aside && <span className="text-[13px]">{aside}</span>}</header>
      {series.isError && !d ? <TrafficProblem error={series.error} retry={() => void series.refetch()} /> : !d ? <Loading height={height + 40} />
        : !known(d) ? <p className="px-5 pb-4 pt-1 text-muted">{t(d.sampled ? (unseen(d) ? 'flows.empty.none' : 'traffic.empty.period') : d.points.length > 0 ? 'traffic.empty.uncounted' : d.empty === 'waiting' ? 'traffic.empty.waitingHint' : d.empty === 'nothing' ? 'traffic.empty.nothing' : 'traffic.empty.period')}</p> : (
          <>
            <p className={cn('flex flex-wrap gap-x-4 px-5 tabular-nums', stale && 'text-muted')}>{(['in', 'out'] as const).map((way) => <span key={way}><Key way={colourOf(waysOf(d), way)} /><span className="text-[13px] text-muted">{t(`${waysOf(d)}.${way}`)}</span> {f.rate(d.stats?.current[way], d.category)}</span>)}</p>
            {stale && <p className="px-5 text-[13px] text-warn">{t('traffic.stale', { time: f.moment(d.lastAt) })}</p>}
            <div className="px-3 pb-2"><Suspense fallback={<div style={{ height }} />}><Chart small data={d} height={height} label={t(d.subject.kind === 'pair' ? 'flows.glance' : 'traffic.glance', { name: typeof title === 'string' ? title : d.subject.name, in: f.rate(d.stats?.peak.in, d.category), out: f.rate(d.stats?.peak.out, d.category) })} /></Suspense></div>
            {note && <p className="px-5 pb-3 text-[13px] text-muted">{note}</p>}
          </>
        )}
    </section>
  )
}

/** Share of what a link can carry. The words say the same as the colour. */
export function Meter({ percent }: { percent: number | null }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  if (percent === null) return <span className="text-muted">–</span>
  const tone = percent >= 95 ? 'bad' : percent >= 80 ? 'warn' : ''
  return (
    <span className="flex items-center gap-2.5">
      <span aria-hidden className="h-2 w-24 shrink-0 overflow-hidden rounded-full bg-raised"><span className={cn('block h-full rounded-full', tone === 'bad' ? 'bg-bad' : tone === 'warn' ? 'bg-warn' : 'bg-brand')} style={{ width: `${Math.min(100, percent)}%` }} /></span>
      <span className="min-w-12 whitespace-nowrap text-right font-medium">{f.percent(percent / 100)}</span>
      {tone && <span className={cn('whitespace-nowrap text-[13px] font-medium', tone === 'bad' ? 'text-bad' : 'text-warn')}>{t(tone === 'bad' ? 'traffic.full' : 'traffic.nearlyFull')}</span>}
    </span>
  )
}
