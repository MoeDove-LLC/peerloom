import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFunctions } from '@/lib/functions'
import { settled, useSession } from '@/lib/session'
import { cn } from '@/lib/cn'
import { usePartners } from '@/pages/flows/data'
import type { Samples } from '@/pages/flows/samples'
import { Ago, Mark } from '@/pages/platform/parts'
import { type View, colourOf, useTrafficFormat } from '@/pages/traffic/data'
import { Key, TrafficProblem } from '@/pages/traffic/parts'
import { buttonClass } from '@/ui/button'
import { PageLink } from '@/ui/link'

/** The five members that a member exchanges most traffic with. Missing where nothing is sampled or the reader may not see it. */
export function TopPartners({ member, view }: { member: number; /** The time a chart beside it shows; a day otherwise. */ view?: View }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const me = useSession(), has = useFunctions()('pairs')
  const { period, start, end, category, protocol } = view ?? {}
  const time = { period, start, end, category: category === 'packets' ? category : undefined }
  const top = usePartners(member, { ...time, size: 5, sort: protocol && `-${protocol}` }, has)
  const d = top.data
  const hidden = top.error instanceof ApiError && [401, 403].includes(top.error.status)
  // Beside a chart of one IP version stand the amounts of that one.
  const items = d?.items.map((p) => { const x = protocol ? p[protocol] : p; return { ...p, in: x.in ?? 0, out: x.out ?? 0, sum: (x.in ?? 0) + (x.out ?? 0) } }).filter((p) => p.sum > 0)
  if (!has || (!d && !top.isError) || hidden || items?.length === 0) return null
  const own = settled(me) && me?.role !== 'operator' && me?.memberId === member
  const search = (view: object) => { const q = new URLSearchParams(Object.entries(view).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)])).toString(); return q && `?${q}` }
  const largest = items?.[0]?.sum ?? 0
  const total = (v: number) => f.total(v, time.category ?? 'bits')
  return (
    <section aria-label={t('flows.top')} className="overflow-hidden rounded-xl border bg-surface">
      <header className="flex flex-wrap items-baseline justify-between gap-x-4 border-b px-5 py-3"><h2 className="font-semibold">{t(view ? 'flows.top' : 'flows.topDay')}{protocol && <span className="ml-3 text-[13px] font-normal text-muted">{t(`flows.protocol.${protocol}`)}</span>}</h2>{d && <PageLink to={`${own ? '/traffic/partners' : `/traffic/partners/${member}`}${search({ ...time, sort: protocol && `-${protocol}` })}`} className="text-[13px] text-brand hover:underline">{t('flows.allPartners', { count: d.total })}</PageLink>}</header>
      {!items ? <TrafficProblem error={top.error} retry={() => void top.refetch()} /> : (
        <ul className="divide-y divide-line">{items.map((p) => (
          <li key={p.memberId} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-6 px-5 py-2.5">
            <span className="min-w-0 space-y-1.5"><span className="block break-words">{p.name ? <PageLink to={`/traffic/partners/${member}/${p.memberId}${search({ ...time, protocol })}`} className="font-medium text-brand hover:underline">{p.name}</PageLink> : t('flows.former')}{p.asn > 0 && <span className="ml-2 font-mono text-[13px] text-muted">AS{p.asn}</span>}</span>
              <span aria-hidden className="block h-1.5 max-w-sm"><span className="block h-full min-w-0.5 rounded-r-full bg-brand" style={{ width: `${largest > 0 ? (100 * p.sum) / largest : 0}%` }} /></span></span>
            <span className="whitespace-nowrap text-right tabular-nums"><span className="font-medium">{total(p.sum)}</span><span className="flex flex-wrap justify-end gap-x-3 text-[13px] text-muted max-sm:flex-col">{(['in', 'out'] as const).map((way) => <span key={way}><Key way={colourOf('flows.way', way)} />{t(`flows.way.${way}`)} {total(p[way])}</span>)}</span></span>
          </li>
        ))}</ul>
      )}
    </section>
  )
}

/** What went between a member and a partner in the last seven days. */
export function WeekTraffic({ value, words }: { value: { in: number; out: number } | null; words?: boolean }) {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  if (!value) return null
  if (value.in + value.out === 0) return <span className="text-muted">{t(words ? 'flows.weekNone' : 'flows.noneShort')}</span>
  return <span className={cn('tabular-nums', words && 'flex flex-wrap gap-x-4')}>{(['in', 'out'] as const).map((way) => <span key={way} className="block whitespace-nowrap"><Key way={colourOf('flows.way', way)} /><span className={words ? 'text-muted' : 'sr-only'}>{t(`flows.way.${way}`)} </span>{f.total(value[way], 'bits')}</span>)}</span>
}

/** On the page of the collection: whether samples arrive, and the way to what is wrong with them. */
export function SampleState() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const state = useQuery({ queryKey: ['traffic', 'samples'], queryFn: ({ signal }) => api<Samples>('/traffic/samples', { signal }), refetchInterval: 60_000 })
  const d = state.data
  if (!d) return state.isError ? <section className="overflow-hidden rounded-xl border bg-surface"><TrafficProblem error={state.error} retry={() => void state.refetch()} /></section> : null
  const quiet = d.since === 0
  return (
    <section aria-labelledby="samples" className="flex flex-wrap items-center justify-between gap-4 rounded-xl border bg-surface px-5 py-4">
      <div className="min-w-0 max-w-3xl space-y-0.5">
        <h2 id="samples" className="font-semibold">{t('flows.samples.title')}</h2>
        <p className="text-muted">{t(quiet ? 'flows.samples.off' : 'flows.samples.intro')}</p>
        {!quiet && <p className="flex flex-wrap gap-x-4">{<Mark tone={d.stale ? 'bad' : 'good'}>{t(d.stale ? 'flows.samples.stale' : 'flows.samples.current')} <Ago at={new Date(d.lastAt * 1000).toISOString()} /></Mark>}{d.placed !== null && <span className={cn(d.placed < 0.8 && 'font-medium text-warn')}>{t('flows.samples.placedOf', { share: f.percent(d.placed) })}</span>}</p>}
      </div>
      <PageLink to="/traffic/collection/samples" className={buttonClass()}>{t(quiet ? 'flows.samples.setUp' : 'flows.samples.details')}</PageLink>
    </section>
  )
}
