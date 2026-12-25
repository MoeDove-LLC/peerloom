import { ChartLine, Download, Table2 } from 'lucide-react'
import { type ReactNode, Suspense, lazy, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useSession } from '@/lib/session'
import { type Address, type Series, type State, ceiling, csvOf, pathOf, useAddresses, useLatency, useLatencyFormat } from '@/pages/latency/data'
import { Mark, useProblem, useUrlState } from '@/pages/platform/parts'
import { type View, useTrafficFormat } from '@/pages/traffic/data'
import { ViewControls } from '@/pages/traffic/parts'
import { Button } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'

const Chart = lazy(() => import('@/pages/latency/chart'))
const link = 'inline-flex h-9 cursor-pointer items-center gap-2 whitespace-nowrap rounded-lg px-2.5 text-muted hover:bg-raised hover:text-ink'

const tones = { ok: 'good', loss: 'warn', silent: 'bad', unmeasured: 'muted' } as const
export function StateMark({ state }: { state: State }) {
  const { t } = useTranslation()
  return <Mark tone={tones[state]}>{t(`latency.state.${state}`)}</Mark>
}

/** Latency on the page of a port, for each of its addresses. Not there where the exchange measures none. */
export function PortLatency({ id }: { id: number }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  const [state, setState] = useUrlState<View>()
  const { period, start, end } = state
  const list = useAddresses(id)
  const box = useRef<HTMLElement>(null)
  const items = list.data?.items ?? []
  // An old address leads here, but what it means arrives after the page.
  const there = items.length > 0
  useEffect(() => { if (there && location.hash === '#latency') box.current?.scrollIntoView() }, [there, id])
  if (list.error instanceof ApiError && [401, 403, 404].includes(list.error.status)) return null
  if (list.isError && !list.data) return <section aria-label={t('latency.title')} className="space-y-3"><h2 className="text-base font-semibold">{t('latency.title')}</h2><Notice tone="bad"><p>{text(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></section>
  if (!there) return null
  return (
    <section ref={box} id="latency" aria-label={t('latency.title')} className="scroll-mt-20 space-y-3">
      <div><h2 className="text-base font-semibold">{t('latency.title')}</h2><p className="max-w-3xl text-muted">{t('latency.about')}</p></div>
      <ViewControls view={{ period, start, end }} open={[]} onView={(v) => setState({ ...state, period: v.period, start: v.start, end: v.end })} />
      <div className={cn('grid items-start gap-4', items.length > 1 && 'lg:grid-cols-2')}>{items.map((a) => <AddressPanel key={pathOf(a)} address={a} view={{ period, start, end }} onView={(v) => setState({ ...state, ...v })} />)}</div>
    </section>
  )
}

function AddressPanel({ address: a, view, onView }: { address: Address; view: View; onView: (v: View) => void }) {
  const { t } = useTranslation()
  const { text } = useProblem()
  const f = useTrafficFormat(), l = useLatencyFormat()
  const series = useLatency(a, view)
  const [table, setTable] = useState(false)
  const d = series.data
  const label = t('latency.chartOf', { address: a.address })
  const cut = d ? Math.max(0, ...d.points.map((p) => p[3] ?? 0)) : 0
  return (
    <article aria-label={label} className="min-w-0 overflow-hidden rounded-xl border bg-surface">
      <header className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 border-b px-5 py-3">
        <h3 className="min-w-0"><span className="break-all font-mono font-medium">{a.address}</span> <span className="text-[13px] text-muted">{a.vlan}</span></h3>
        {a.state !== 'unmeasured' && <span className="flex flex-wrap items-baseline gap-x-3">{a.median !== null && <span className="font-medium">{l.ms(a.median)}</span>}<StateMark state={a.state} />{a.state === 'loss' && <span className="text-[13px] text-muted">{l.share(a.lost)}</span>}</span>}
      </header>
      {series.isError && !d ? <div className="p-4"><Notice tone="bad"><p>{text(series.error)}</p><Button className="mt-3" onClick={() => void series.refetch()}>{t('action.retry')}</Button></Notice></div>
        : !d ? <p role="status" className="grid h-60 place-items-center text-muted">{t('list.loading')}</p>
          : d.picture ? <Picture address={a} data={d} view={view} /> : d.points.length === 0 ? <Nothing data={d} /> : (
            <div aria-busy={series.isPlaceholderData} className={cn('transition-opacity', series.isPlaceholderData && 'opacity-60')}>
              <p className="flex flex-wrap gap-x-4 px-5 pt-3 text-[13px]"><span><span aria-hidden className="mr-1.5 inline-block h-[3px] w-3.5 rounded-full bg-flow-in align-middle" />{t('latency.median')}</span><span><span aria-hidden className="mr-1.5 inline-block h-2.5 w-3.5 rounded-sm bg-flow-in/25 align-middle" />{t('latency.band')}</span><span><span aria-hidden className="mr-1.5 inline-block h-2.5 w-1.5 bg-bad align-middle" />{t('latency.lost')}</span></p>
              <div className="px-2 pb-1 sm:px-4"><Suspense fallback={<p role="status" className="grid h-60 place-items-center text-muted">{t('list.loading')}</p>}><Chart data={d} height={190} label={label} onZoom={(start, end) => onView({ period: undefined, start, end })} /></Suspense></div>
              {d.stats && <Figures stats={d.stats} />}
              {(d.stale || a.why !== '' || cut > ceiling(d.points)) && (
                <div className="space-y-1 border-t px-5 py-3 text-[13px]">
                  {a.why !== '' && <p className="font-medium text-warn">{t(`latency.stopped.${a.why}`)}</p>}
                  {d.stale && d.end >= d.lastAt && <p role="status" className="font-medium text-warn">{t('traffic.stale', { time: f.moment(d.lastAt) })}</p>}
                  {cut > ceiling(d.points) && <p className="text-muted">{t('latency.cut', { value: l.ms(cut) })}</p>}
                </div>
              )}
              {table && <Values data={d} label={label} />}
              <footer className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t px-2.5 py-1.5">
                <p className="px-2.5 text-[13px] text-muted">{d.step > 300 ? t('latency.resolution', { step: f.length(d.step) }) : t('latency.oneRound')}</p>
                <span className="flex flex-wrap"><button type="button" aria-expanded={table} onClick={() => setTable(!table)} className={link}>{table ? <ChartLine aria-hidden className="size-4" /> : <Table2 aria-hidden className="size-4" />}{t(table ? 'traffic.hideTable' : 'traffic.showTable')}</button>
                  <a href={csvOf(a, view)} download className={link}><Download aria-hidden className="size-4" />CSV</a></span>
              </footer>
            </div>
          )}
    </article>
  )
}

function Figures({ stats: s }: { stats: NonNullable<Series['stats']> }) {
  const { t } = useTranslation()
  const l = useLatencyFormat()
  const tiles: [string, string, ReactNode][] = [
    ['median', l.ms(s.median), s.measured < 0.95 && t('traffic.measured', { share: l.share(s.measured) })], ['lowest', l.ms(s.lowest), null], ['highest', l.ms(s.highest), null], ['lost', l.share(s.lost), null],
  ]
  return (
    <dl className="grid grid-cols-2 gap-x-6 gap-y-3 border-t px-5 py-3 sm:grid-cols-4">{tiles.map(([key, value, note]) => (
      <div key={key}><dt className="text-[13px] text-muted">{t(`latency.${key}`)}</dt><dd className="font-medium tabular-nums">{value}{note && <span className="block text-[13px] font-normal text-muted">{note}</span>}</dd></div>
    ))}</dl>
  )
}

/** The chart as text, newest first. */
function Values({ data, label }: { data: Series; label: string }) {
  const { t } = useTranslation()
  const f = useTrafficFormat(), l = useLatencyFormat()
  const head = 'px-2 py-2 font-medium last:pr-5'
  const wide = 'max-sm:hidden' // a phone has no room for the fastest answer
  return (
    <div className="max-h-96 overflow-auto border-t" tabIndex={0} role="region" aria-label={label}>
      <table className="w-full text-right text-[13px]">
        <caption className="sr-only">{label}</caption>
        <thead className="sticky top-0 bg-surface text-muted"><tr><th scope="col" className="py-2 pl-5 pr-2 text-left font-medium">{t('traffic.time')}</th>{['median', 'lowest', 'highest', 'lost'].map((k) => <th key={k} scope="col" className={cn(head, k === 'lowest' && wide)}>{t(`latency.${k}`)}</th>)}</tr></thead>
        <tbody className="divide-y divide-line tabular-nums">{data.points.toReversed().map((p) => (
          <tr key={p[0]}><th scope="row" className="py-1.5 pl-5 pr-2 text-left font-normal">{f.span(p[0], data.step)}</th>{[l.ms(p[2]), l.ms(p[1]), l.ms(p[3]), l.share(p[4])].map((v, i) => <td key={i} className={cn('whitespace-nowrap px-2 py-1.5 last:pr-5', i === 1 && wide)}>{v}</td>)}</tr>
        ))}</tbody>
      </table>
    </div>
  )
}

/** Why there is no chart, in the words of the reader. */
function Nothing({ data: d }: { data: Series }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const operator = useSession()?.role === 'operator'
  if (d.lastAt > 0) return <Empty title={t('traffic.empty.period')} hint={t('traffic.empty.last', { time: f.moment(d.lastAt) })} />
  if (d.address.why) return <Empty title={t('latency.none')} hint={t(`latency.why.${d.address.why}`)} />
  return <Empty title={t('traffic.empty.waiting')} hint={t(operator ? 'latency.waitingStaff' : 'latency.waiting')} action={operator && <PageLink to="/traffic/latency">{t('latency.who')}</PageLink>} />
}

/** What Smokeping drew, where nothing was measured here. */
function Picture({ address: a, data: d, view }: { address: Address; data: Series; view: View }) {
  const { t } = useTranslation()
  const [failed, setFailed] = useState('')
  const at = `/api${pathOf(a)}/picture?period=${view.period ?? 'day'}`
  return (
    <div className="space-y-2 px-5 py-4">
      {failed === at ? <Notice tone="warn"><p>{t('latency.noPicture')}</p><Button className="mt-3" onClick={() => setFailed('')}>{t('action.retry')}</Button></Notice>
        : <img src={at} alt={t('latency.chartOf', { address: a.address })} onError={() => setFailed(at)} className="max-w-full rounded-md bg-white" />}
      <p className="text-[13px] text-muted">{failed !== at && t('latency.fromSmokeping')}{view.start !== undefined && ` ${t('latency.noRange')}`}{d.source && <> <a href={d.source} target="_blank" rel="noreferrer" className="text-brand hover:underline">{t('latency.openSmokeping')}</a></>}</p>
    </div>
  )
}
