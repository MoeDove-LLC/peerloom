import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { search } from '@/lib/match'
import { useSession } from '@/lib/session'
import { crosses, kinds, type Member, type One, pairOf } from '@/pages/atlas/data'
import { Direction, PairWords, pairWords, PathDrawer } from '@/pages/atlas/parts'
import { Await, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Filter, FilterBar, unfiltered } from '@/ui/filters'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Partner = { partner: Member; runId: number; vlan: string; family: 4 | 6; out: One | null; back: One | null; at: string }
type Row = Partner & { id: number }
type Search = ListState & { result?: string; path?: number }

/** For a member: the latest paths to and from everyone it was measured with. */
export function OwnPathsPage() {
  const { t } = useTranslation()
  const member = useSession()?.memberId
  const [state, setState] = useUrlState<Search>()
  const list = useQuery({ queryKey: ['atlas', 'own', member], queryFn: ({ signal }) => api<{ items: Partner[] }>(`/members/${member}/atlas-paths`, { signal }), enabled: !!member })
  const columns: Column<Row>[] = [
    { key: 'partner', label: t('atlas.own.partner'), cell: (p) => p.partner.name },
    { key: 'result', label: t('atlas.result'), cell: (p) => <PairWords kind={pairOf(p.out, p.back)} there={crosses(p.out)} /> },
    { key: 'out', label: t('atlas.own.out'), cell: (p) => <Direction one={p.out} /> },
    { key: 'back', label: t('atlas.own.back'), cell: (p) => <Direction one={p.back} /> },
    { key: 'vlan', label: t('atlas.vlan'), cell: (p) => `${p.vlan}, IPv${p.family}` },
    { key: 'at', label: t('atlas.path.measured'), className: 'whitespace-nowrap', cell: (p) => <Time at={p.at} /> },
  ]
  return (
    <Page title={t('atlas.own.title')} intro={t('atlas.own.intro')}>
      <Await of={list}>{({ items }) => {
        if (items.length === 0) return <section className="rounded-xl border bg-surface"><Empty title={t('atlas.own.empty')} hint={t('atlas.own.emptyHint')} /></section>
        const all: Row[] = items.map((p) => ({ ...p, id: (p.out ?? p.back)!.id })).sort((a, b) => kinds.indexOf(pairOf(a.out, a.back)) - kinds.indexOf(pairOf(b.out, b.back)))
        const rows = search(state.q ?? '', all, (p) => `${p.partner.name} ${p.partner.shortName} AS${p.partner.asn} ${p.vlan}`).filter((p) => !state.result || pairOf(p.out, p.back) === state.result)
        return <>
          <FilterBar state={state} onState={setState} keep={['path']} search={t('atlas.searchMember')}><ResultFilter /></FilterBar>
          <section className="overflow-hidden rounded-xl border bg-surface">
            {rows.length === 0 ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, ['path']))}>{t('list.clear')}</Button>} />
              : <Table label={t('atlas.own.title')} columns={columns} rows={rows} size={rows.length} onOpen={(p) => setState({ ...state, path: p.id })} keep={['result', 'vlan']} />}
          </section>
        </>
      }}</Await>
      <PathDrawer id={state.path} onClose={() => setState({ ...state, path: undefined })} />
    </Page>
  )
}

export function ResultFilter() {
  const { t } = useTranslation()
  return <Filter name="result" label={t('atlas.result')} options={kinds.map((k) => ({ value: k, label: t(pairWords(k)) }))} />
}
