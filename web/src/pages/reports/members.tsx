import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ArrowLeftRight } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFunctions } from '@/lib/functions'
import { fits } from '@/lib/match'
import { settled, useSession } from '@/lib/session'
import { queryString, useUrlState } from '@/pages/platform/parts'
import Chart from '@/pages/traffic/chart'
import { type Pair, type Point, type Protocol, type Scope, type Series, type View, categories, periods, protocols, useTrafficFormat } from '@/pages/traffic/data'
import { Choice, Key, TrafficProblem } from '@/pages/traffic/parts'
import { Button } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { SearchBox } from '@/ui/table'

/** One series. in and out have a value for each of the moments. id is a port when a part of the exchange is chosen, otherwise the member. */
type Card = { id: number; memberId: number; name: string; asn: number; detail: string; vlans: number; now: Pair; highest: Pair; total: Pair; in: (number | null)[]; out: (number | null)[] }
type Answer = { items: Card[]; total: number; moments: number[]; start: number; end: number; step: number; infrastructures: Scope[]; vlans: Scope[]; protocols: Protocol[]; pairs: boolean; atLeast: boolean; unread: number }
type State = Pick<View, 'period' | 'category' | 'protocol'> & { q?: string; sort?: string; infrastructure?: number; vlan?: number }

const most = (p: Pair) => (p.in === null && p.out === null ? null : Math.max(p.in ?? 0, p.out ?? 0))
const both = (p: Pair) => (p.in === null && p.out === null ? null : (p.in ?? 0) + (p.out ?? 0))
const orders: Record<string, (c: Card) => number | null> = { now: (c) => most(c.now), highest: (c) => most(c.highest), total: (c) => both(c.total) }
const box = 'h-9 max-w-full cursor-pointer rounded-lg border bg-surface px-2.5'
const height = 72

/** The traffic of all members as small charts, from one request. */
export function AllMembersPage() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const [state, setState] = useUrlState<State>()
  const { q, sort, period = 'day', category = 'bits', protocol, infrastructure, vlan } = state
  const list = useQuery({
    queryKey: ['traffic', 'all-members', { period, category, protocol, infrastructure, vlan }], placeholderData: keepPreviousData, refetchInterval: 300_000, retry: false,
    queryFn: ({ signal }) => api<Answer>(`/traffic/members${queryString({ period, category, protocol, infrastructure, vlan })}`, { signal }),
  })
  const d = list.data
  const search = useCallback((text: string) => setState({ ...state, q: text || undefined }), [state, setState])
  const order = orders[sort ?? '']
  const shown = useMemo(() => {
    const found = (d?.items ?? []).filter((c) => !q || fits(q, `${c.name} as${c.asn} ${c.detail}`) !== null)
    return order ? found.toSorted((a, b) => (order(b) ?? -1) - (order(a) ?? -1)) : found
  }, [d, q, order])
  const where = infrastructure ? `infrastructure-${infrastructure}` : vlan ? `vlan-${vlan}` : ''
  const pick = (to: string) => { const [kind, id] = to.split('-'); setState({ ...state, infrastructure: kind === 'infrastructure' ? Number(id) : undefined, vlan: kind === 'vlan' ? Number(id) : undefined }) }
  return (
    <Page title={t('reports.members.title')} intro={t('reports.members.intro')}>
      <div className="flex flex-wrap items-center gap-2">
        <Choice label={t('traffic.period.label')} value={period} options={periods.map((p) => ({ value: p, label: t(`traffic.period.${p}`) }))} onChange={(p) => setState({ ...state, period: p === 'day' ? undefined : p })} />
        <select aria-label={t('traffic.scope.label')} value={where} onChange={(e) => pick(e.target.value)} className={cn(box, 'sm:max-w-64')}>
          <option value="">{t('traffic.scope.exchange')}</option>
          {where && !d && <option value={where}>…</option>}
          {d && d.infrastructures.length > 0 && <optgroup label={t('traffic.scope.infrastructures')}>{d.infrastructures.map((x) => <option key={x.id} value={`infrastructure-${x.id}`}>{x.name}</option>)}</optgroup>}
          {d && d.vlans.length > 0 && <optgroup label={t('traffic.scope.vlans')}>{d.vlans.map((x) => <option key={x.id} value={`vlan-${x.id}`}>{`${x.name} (${x.detail})`}</option>)}</optgroup>}
        </select>
        <select aria-label={t('traffic.category.label')} value={category} onChange={(e) => setState({ ...state, category: e.target.value === 'bits' ? undefined : e.target.value as View['category'] })} className={box}>{categories.filter((c) => !protocol || c === 'bits' || c === 'packets' || c === category).map((c) => <option key={c} value={c}>{t(`traffic.category.${c}`)}</option>)}</select>
        {(protocol || (d && d.protocols.length > 0)) && (
          <select aria-label={t('flows.protocol.label')} value={protocol ?? ''} className={box}
            // Samples know bits and packets only.
            onChange={(e) => setState({ ...state, protocol: (e.target.value || undefined) as Protocol | undefined, category: e.target.value && category !== 'packets' ? undefined : state.category })}>
            <option value="">{t('flows.protocol.all')}</option>{protocols.map((p) => <option key={p} value={p}>{t(`flows.protocol.${p}`)}</option>)}
          </select>
        )}
        <SearchBox value={q ?? ''} onChange={search} label={t('traffic.findMember')} />
        <label className="flex h-9 items-center gap-1 rounded-lg border bg-surface pl-3"><span className="whitespace-nowrap text-muted">{t('list.sortBy')}</span>
          <select value={order ? sort : ''} onChange={(e) => setState({ ...state, sort: e.target.value || undefined })} className="h-full cursor-pointer rounded-lg bg-surface px-2 font-medium focus-visible:outline-offset-0">
            <option value="">{t('reports.members.byName')}</option>{(['now', 'highest', 'total'] as const).map((k) => <option key={k} value={k}>{t(`traffic.figure.${k === 'now' ? 'current' : k}`)}</option>)}
          </select></label>
      </div>
      {d && d.unread > 0 && <Notice tone="warn"><p>{t('traffic.unread', { count: d.unread })} <PageLink to="/traffic/collection">{t('traffic.unreadMore')}</PageLink></p></Notice>}
      {list.isError && !d ? <section className="rounded-xl border bg-surface"><TrafficProblem error={list.error} retry={() => void list.refetch()} /></section>
        : !d ? <p role="status" className="rounded-xl border bg-surface px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : shown.length > 0 ? (
            <section aria-label={t('reports.members.title')} aria-busy={list.isPlaceholderData} className={cn('space-y-3 transition-opacity', list.isPlaceholderData && 'opacity-60')}>
              <p className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px] text-muted"><span role="status">{t(where ? 'reports.members.ports' : 'reports.members.count', { count: shown.length })}</span>{(['in', 'out'] as const).map((way) => <span key={way} title={t(`traffic.${way}Hint`)}><Key way={way} />{t(`traffic.${way}`)}</span>)}</p>
              <ul className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3 2xl:grid-cols-4">{shown.map((c) => <MemberCard key={c.id} card={c} of={d} view={{ period: state.period, category: state.category, protocol }} port={!!where} vlan={vlan} f={f} />)}</ul>
              <p className="text-[13px] text-muted">{protocol && `${t('reports.members.sampled')} `}{t('reports.members.note')}{d.atLeast && ` ${t('flows.atLeast')}`}</p>
            </section>
          ) : (
            <section className="rounded-xl border bg-surface">{q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState({ ...state, q: undefined })}>{t('traffic.clearSearch')}</Button>} />
              : <Empty title={t(where ? 'reports.members.noneHere' : 'reports.members.none')} hint={t('reports.members.noneHint')} action={where ? <Button onClick={() => pick('')}>{t('reports.members.showAll')}</Button> : undefined} />}</section>
          )}
    </Page>
  )
}

/** Whether something has come near the part of the page in view, and not only in passing. It stays so. */
function useNear() {
  const ref = useRef<HTMLDivElement>(null)
  const [near, setNear] = useState(false)
  useEffect(() => {
    if (near || !ref.current) return
    let wait = 0
    const watch = new IntersectionObserver((all) => {
      clearTimeout(wait)
      if (all.at(-1)!.isIntersecting) wait = window.setTimeout(() => setNear(true), 100)
    }, { rootMargin: '400px' })
    watch.observe(ref.current)
    return () => { clearTimeout(wait); watch.disconnect() }
  }, [near])
  return [ref, near] as const
}

/** f comes from the page: making one for each of hundreds of cards takes longer than everything else. */
function MemberCard({ card: c, of, view, port, vlan, f }: { card: Card; of: Answer; view: View; port: boolean; vlan?: number; f: ReturnType<typeof useTrafficFormat> }) {
  const { t } = useTranslation()
  const me = useSession(), operator = me?.role === 'operator'
  const has = useFunctions()
  const [ref, near] = useNear()
  const category = view.category ?? 'bits'
  // Only what a small chart draws.
  const data = useMemo(() => near && ({
    category, start: of.start, end: of.end, step: of.step, capacity: 0, stats: null,
    points: of.moments.flatMap((at, i): Point[] => (c.in[i] === null && c.out[i] === null ? [] : [[at, c.in[i]!, c.out[i]!, null, null, 1]])),
  } as Pick<Series, 'category' | 'points'> as Series), [near, c, of, category])
  const to = port && operator ? `/ports/${c.id}${queryString(view)}` : `${operator ? `/members/${c.memberId}/traffic` : `/traffic/members/${c.memberId}`}${queryString({ ...view, of: port ? `port-${c.id}` : undefined })}`
  const pairs = category === 'bits' || category === 'packets' ? { period: view.period, category: view.category, vlan } : { period: view.period, vlan }
  const empty = c.in.every((v, i) => v === null && c.out[i] === null)
  // Samples arrived, but none of them belongs to this: a flat line would look like an exact zero.
  const unseen = view.protocol !== undefined && c.in.every((v, i) => !v && !c.out[i])
  return (
    <li className="flex min-w-0 flex-col rounded-xl border bg-surface [contain-intrinsic-height:auto_190px] [content-visibility:auto]">
      <header className="px-4 pt-3">
        <div className="flex items-start gap-2"><h2 className="min-w-0 flex-1 truncate font-semibold" title={c.name}><PageLink to={to}>{c.name}</PageLink></h2>
          {(of.pairs || (has('pairs') && settled(me) && c.memberId === me?.memberId)) && <PageLink to={`/traffic/partners/${c.memberId}${queryString(pairs)}`} title={t('flows.nav')} aria-label={t('flows.title', { name: c.name })} className="-my-0.5 -mr-1.5 rounded-md p-1 text-muted hover:bg-raised hover:text-ink"><ArrowLeftRight aria-hidden className="size-4" /></PageLink>}</div>
        <p className="truncate text-[13px] text-muted" title={c.detail || undefined}>{c.detail ? <span className="font-mono">{c.detail}</span> : c.asn > 0 ? <span className="font-mono">AS{c.asn}</span> : ' '}</p>
        {c.vlans > 1 && <p className="text-[13px] text-muted">{t('reports.members.vlans', { count: c.vlans })}</p>}
        <p className="flex flex-wrap gap-x-3 pt-1 font-medium tabular-nums">{(['in', 'out'] as const).map((way) => <span key={way} className="whitespace-nowrap"><Key way={way} /><span className="sr-only">{t(`traffic.${way}`)} </span>{f.rate(c.now[way], category)}</span>)}</p>
      </header>
      <div ref={ref} className="px-2" style={{ height }}>
        {empty || unseen ? <p className="grid h-full place-items-center text-center text-[13px] text-muted">{t(empty ? 'traffic.empty.period' : 'flows.empty.none')}</p>
          : data && <Chart small data={data} height={height} label={t('traffic.glance', { name: c.name, in: f.rate(c.highest.in, category), out: f.rate(c.highest.out, category) })} />}
      </div>
      <dl className="mt-auto flex flex-wrap justify-between gap-x-3 px-4 pb-3 pt-1 text-[13px] tabular-nums">
        <div className="flex gap-1.5"><dt className="text-muted">{t('traffic.figure.highest')}</dt><dd>{f.rate(most(c.highest), category)}</dd></div>
        <div className="flex gap-1.5"><dt className="text-muted">{t('traffic.figure.total')}</dt><dd>{f.total(both(c.total), category)}</dd></div>
      </dl>
    </li>
  )
}
