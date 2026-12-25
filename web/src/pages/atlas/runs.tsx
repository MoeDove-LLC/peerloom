import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import type { Run } from '@/pages/atlas/data'
import { Frame, NoKey, NoProbes, RunState, SetUp, useAtlas } from '@/pages/atlas/parts'
import { Await, queryString, useUrlState } from '@/pages/platform/parts'
import { buttonClass } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

export function RunsPage() {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<ListState>()
  const atlas = useAtlas()
  const list = useQuery({
    queryKey: ['atlas', 'runs', state], queryFn: ({ signal }) => api<{ items: Run[]; total: number }>(`/atlas/runs${queryString(state)}`, { signal }), placeholderData: keepPreviousData,
    refetchInterval: (q) => (q.state.data?.items.some((r) => !r.finishedAt) ? 15_000 : false),
  })
  const columns: Column<Run>[] = [
    { key: 'vlan', label: t('atlas.vlan'), sortable: true, className: 'sm:whitespace-nowrap', cell: (r) => `${r.vlan}, IPv${r.family}` },
    { key: 'state', label: t('atlas.runs.state'), cell: (r) => <RunState run={r} /> },
    { key: 'result', label: t('atlas.result'), className: 'min-w-48', cell: (r) => <Sums run={r} /> },
    { key: 'members', label: t('atlas.members'), sortable: true, numeric: true, cell: (r) => r.members },
    { key: 'total', label: t('atlas.measurements'), sortable: true, numeric: true, cell: (r) => (r.over === r.total ? r.total : t('atlas.of', { n: r.over, total: r.total })) },
    { key: 'when', label: t('atlas.runs.when'), sortable: true, className: 'whitespace-nowrap', cell: (r) => <Time at={r.scheduledAt} /> },
  ]
  const add = <PageLink to="/atlas/new" className={buttonClass('primary')}><Plus className="size-4" />{t('atlas.new.title')}</PageLink>
  return (
    <Frame actions={add}>
      <Await of={atlas}>{(a) => <>
        {!a.ready && list.data?.total !== 0 && <NoKey />}
        <section className="overflow-hidden rounded-xl border bg-surface">
          <Await of={list}>{(l) => l.total > 0 ? <Table label={t('atlas.runs.title')} columns={columns} rows={l.items} total={l.total} state={state} onState={(s) => setState({ ...state, ...s })} rowHref={(r) => `/atlas/runs/${r.id}`} keep={['state', 'result', 'when']} busy={list.isPlaceholderData} />
            : !a.ready ? <SetUp />
            : a.probes === 0 ? <NoProbes state={a} />
            : <Empty title={t('atlas.runs.empty')} hint={t('atlas.runs.emptyHint')} action={add} />}</Await>
        </section>
      </>}</Await>
    </Frame>
  )
}

/** Pairs by what both directions say, the ones to look at first. */
export function Sums({ run: r }: { run: Run }) {
  const { t } = useTranslation()
  const said = (['oneWay', 'outside', 'both', 'unknown'] as const).filter((k) => r[k] > 0 && (k !== 'unknown' || r.finishedAt))
  return <span>{said.map((k, i) => <span key={k} className={k === 'oneWay' ? 'font-medium' : undefined}>{i > 0 && ' · '}{t(`atlas.sum.${k}`, { count: r[k] })}</span>)}</span>
}
