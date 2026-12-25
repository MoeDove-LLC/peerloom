import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { queryString, useUrlState } from '@/pages/platform/parts'
import { type Pair, type View, periods, useTrafficFormat } from '@/pages/traffic/data'
import { Both, Choice, Meter, TrafficProblem } from '@/pages/traffic/parts'
import { Button } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

export type Use = { kind: 'port' | 'core'; id: number; side: string; memberId: number; name: string; links: string[]; facility: string; capacity: number; peak: Pair; percent: number | null; averageUse: number | null; busiest: string; busiestUse: number | null }
type State = ListState & View & { kind?: string; least?: number }

type Row = Use & { key: number }
/** The table of ports and core links, for this page and the report about full ones. A port and a core link may have the same number, which key keeps. */
export const rowOf = (x: Use): Row => ({ ...x, key: x.id, id: x.id * 3 + ['', 'a', 'b'].indexOf(x.side) })
export const pageOf = (r: Row) => (r.kind === 'core' ? `/network/core-links/${r.key}${r.side === 'b' ? '?side=b' : ''}` : `/ports/${r.key}`)
export function useUseColumns(): Column<Row>[] {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const rate = (v: number | null) => f.rate(v, 'bits')
  // A single full link drops frames even when the others of its port are idle.
  const worst = (r: Use) => (r.percent === null ? null : Math.max(r.percent, r.busiestUse ?? 0))
  return [
    { key: 'name', label: t('traffic.port'), sortable: true, cell: (r) => r.name },
    { key: 'busiest', label: t('traffic.fullest'), sortable: true, cell: (r) => <><Meter percent={worst(r)} />{r.busiest && r.percent !== null && (r.busiestUse ?? 0) > r.percent && <span className="block text-[13px] text-muted">{t('traffic.busiest', { name: r.busiest, share: f.percent(r.percent / 100) })}</span>}</> },
    { key: 'links', label: t('traffic.links'), cell: (r) => <><span className="font-mono text-[13px]">{(r.links.length > 3 ? [r.links[0], t('traffic.moreLinks', { names: r.links[1], count: r.links.length - 2 })] : r.links).map((l) => <span key={l} className="block whitespace-nowrap">{l}</span>)}</span>{r.facility && <span className="block text-[13px] text-muted">{r.facility}</span>}</> },
    { key: 'average', label: t('traffic.averageUse'), sortable: true, cell: (r) => (r.averageUse === null ? '–' : f.percent(r.averageUse / 100)) },
    { key: 'capacity', label: t('traffic.capacity'), sortable: true, cell: (r) => <span className="whitespace-nowrap">{r.capacity > 0 ? rate(r.capacity) : t('traffic.unknown')}</span> },
    { key: 'peak', label: t('traffic.figure.highest'), sortable: true, cell: (r) => <Both value={r.peak} show={rate} /> },
  ]
}

/** Ports and core links by how full they get. */
export function UtilisationPage() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  const [state, setState] = useUrlState<State>()
  const { q, sort, page, kind, least, period = 'month' } = state
  const list = useQuery({
    queryKey: ['traffic', 'utilisation', { q, sort, page, kind, least, period }], placeholderData: keepPreviousData, refetchInterval: 60_000,
    queryFn: ({ signal }) => api<{ items: Use[]; total: number }>(`/traffic/utilisation${queryString({ q, sort, page, kind, least, period })}`, { signal }),
  })
  const d = list.data
  const kept = ['period', 'start', 'end', 'category']
  const columns = useUseColumns()
  return (
    <Page title={t('traffic.nav.utilisation')} intro={t('traffic.useIntro')}>
      <FilterBar state={state} onState={setState} keep={kept} search={t('traffic.findPort')}>
        <Choice label={t('traffic.period.label')} value={period} options={periods.map((p) => ({ value: p, label: t(`traffic.period.${p}`) }))} onChange={(p) => setState({ ...state, period: p === 'month' ? undefined : p, page: undefined })} />
        <Filter name="kind" label={t('traffic.kind.label')} options={[{ value: 'port', label: t('traffic.kind.port') }, { value: 'core', label: t('traffic.kind.core') }]} />
        <Filter name="least" label={t('traffic.least')} options={[50, 70, 80, 90].map((n) => ({ value: n, label: t('traffic.atLeast', { share: f.percent(n / 100) }) }))} />
      </FilterBar>
      <section aria-label={t('traffic.nav.utilisation')} className="overflow-hidden rounded-xl border bg-surface">
        {list.isError && !d ? <TrafficProblem error={list.error} retry={() => void list.refetch()} /> : !d ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : d.items.length > 0 ? <Table label={t('traffic.nav.utilisation')} columns={columns} rows={d.items.map(rowOf)} total={d.total} state={{ q, sort: sort ?? '-busiest', page }} onState={(s) => setState({ ...state, ...s })} rowHref={pageOf} keep={['busiest', 'capacity']} busy={list.isPlaceholderData} />
            : filtered(state, kept) ? <Empty title={t(least && !q ? 'traffic.noneFull' : 'list.noMatch')} hint={least && !q ? undefined : t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, kept))}>{t('list.clear')}</Button>} /> : <Empty title={t('traffic.empty.waiting')} hint={t('traffic.empty.waitingHint')} />}
      </section>
      <p className="text-[13px] text-muted">{t('traffic.useNote')}</p>
    </Page>
  )
}
