import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { useFormat } from '@/lib/format'
import { queryString, useUrlState } from '@/pages/platform/parts'
import { type Pair, type View, categories, periods, useTrafficFormat } from '@/pages/traffic/data'
import { Both, Choice, TrafficProblem } from '@/pages/traffic/parts'
import { Button } from '@/ui/button'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, SearchBox, Table } from '@/ui/table'

type Rank = { rank: number; memberId: number; name: string; asn: number; total: Pair; sum: number | null; before: number | null; average: Pair; peak: Pair; share: number | null; measured: number }
type Answer = { items: Rank[]; total: number; days: string[]; day: string; first: string; sum: Pair; twice: boolean }
type State = ListState & View & { day?: string }
type Row = Rank & { id: number }

/** Members by the traffic of whole days. */
export function RankingPage() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const dates = useFormat()
  const operator = useSession()?.role === 'operator'
  const [state, setState] = useUrlState<State>()
  const { q, sort, page, day, period = 'day', category = 'bits' } = state
  const list = useQuery({
    queryKey: ['traffic', 'ranking', { q, sort, page, day, period, category }], placeholderData: keepPreviousData, retry: false,
    queryFn: ({ signal }) => api<Answer>(`/traffic/ranking${queryString({ q, sort, page, day, period, category })}`, { signal }),
  })
  const d = list.data
  const search = useCallback((text: string) => setState({ ...state, q: text || undefined, page: undefined }), [state, setState])
  const largest = Math.max(0, ...(d?.items.map((x) => x.share ?? 0) ?? []))
  const rate = (v: number | null) => f.rate(v, category)
  const change = (r: Rank) => {
    if (!r.before || r.sum === null) return <span className="text-muted">–</span>
    const by = r.sum / r.before - 1
    return <span className="whitespace-nowrap">{Math.abs(by) < 0.005 ? t('traffic.same') : `${by > 0 ? '▲' : '▼'} ${f.percent(Math.abs(by))}`}</span>
  }
  const columns: Column<Row>[] = [
    { key: 'member', label: t('traffic.member'), sortable: true, cell: (r) => <span className="flex items-baseline gap-2.5"><span className="min-w-5 text-right font-normal text-muted">{r.rank}</span><span>{r.name}{r.asn > 0 && <span className="block font-mono text-[13px] font-normal text-muted">AS{r.asn}</span>}</span></span> },
    {
      key: 'sum', label: t('traffic.figure.total'), sortable: true, cell: (r) => (
        <span className="flex items-center gap-2.5"><span aria-hidden className="h-2 w-28 shrink-0"><span className="block h-full min-w-0.5 rounded-r-full bg-brand" style={{ width: `${largest > 0 ? 100 * (r.share ?? 0) / largest : 0}%` }} /></span>
          <span className="whitespace-nowrap"><span className="font-medium">{f.total(r.sum, category)}</span> {r.share !== null && <span className="text-[13px] text-muted">{f.percent(r.share)}</span>}</span></span>
      ),
    },
    { key: 'change', label: t(`traffic.change.${period}`), cell: change },
    { key: 'split', label: t('traffic.inAndOut'), cell: (r) => <Both value={r.total} show={(v) => f.total(v, category)} /> },
    { key: 'average', label: t('traffic.figure.average'), sortable: true, cell: (r) => <><Both value={r.average} show={rate} />{r.measured < 0.95 && <span className="block whitespace-nowrap text-[13px] text-muted">{t('traffic.measured', { share: f.percent(r.measured) })}</span>}</> },
    { key: 'peak', label: t('traffic.figure.highest'), sortable: true, cell: (r) => <Both value={r.peak} show={rate} /> },
  ]
  return (
    <Page title={t('traffic.nav.ranking')} intro={t('traffic.rankingIntro')}>
      <div className="flex flex-wrap items-center gap-2">
        <Choice label={t('traffic.period.label')} value={period} options={periods.map((p) => ({ value: p, label: t(`traffic.span.${p}`) }))} onChange={(p) => setState({ ...state, period: p === 'day' ? undefined : p, page: undefined })} />
        {d && d.days.length > 0 && <label className="inline-flex items-center gap-2"><span className="text-muted">{t(period === 'day' ? 'traffic.onDay' : 'traffic.upToDay')}</span><input type="date" min={d.days.at(-1)} max={d.days[0]} value={d.day} onChange={(e) => e.target.value && setState({ ...state, day: e.target.value === d.days[0] ? undefined : e.target.value, page: undefined })} className="h-9 cursor-pointer rounded-lg border bg-surface px-2.5" /></label>}
        <select aria-label={t('traffic.category.label')} value={category} onChange={(e) => setState({ ...state, category: e.target.value === 'bits' ? undefined : e.target.value as View['category'], page: undefined })} className="h-9 cursor-pointer rounded-lg border bg-surface px-2.5">{categories.map((c) => <option key={c} value={c}>{t(`traffic.category.${c}`)}</option>)}</select>
        <SearchBox value={q ?? ''} onChange={search} label={t('traffic.findMember')} />
      </div>
      <section aria-label={t('traffic.nav.ranking')} className="overflow-hidden rounded-xl border bg-surface">
        {list.isError && !d ? <TrafficProblem error={list.error} retry={() => void list.refetch()} /> : !d ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : d.items.length > 0 ? <Table label={t('traffic.nav.ranking')} columns={columns} rows={d.items.map((x) => ({ ...x, id: x.memberId }))} total={d.total} state={{ q, sort: sort ?? '-sum', page }} onState={(s) => setState({ ...state, ...s })} rowHref={(r) => (operator ? `/members/${r.memberId}/traffic` : `/traffic/members/${r.memberId}`)} keep={['sum', 'change']} busy={list.isPlaceholderData} />
            : q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState({ ...state, q: undefined, page: undefined })}>{t('traffic.clearSearch')}</Button>} /> : <Empty title={t('traffic.empty.ranking')} hint={t('traffic.empty.rankingHint')} />}
      </section>
      {d && d.items.length > 0 && <p className="text-[13px] text-muted">{t('traffic.rankingSum', { days: d.first === d.day ? dates.day(d.day) : `${dates.day(d.first)} – ${dates.day(d.day)}`, in: f.total(d.sum.in, category), out: f.total(d.sum.out, category) })} {t('traffic.rankingNote')}{d.twice && ` ${t('traffic.rankingTwice')}`}</p>}
    </Page>
  )
}
