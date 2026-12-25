import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { usePageState } from '@/pages/network/hooks'
import { Check, Failure, ListFrame, Loading, Views, shape, useList } from '@/pages/network/kit'
import { LinkState, PortUse, Speed } from '@/pages/network/ports'
import type { Port } from '@/pages/network/switch'
import { FilterBar } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Filters = ListState & { view?: string; type?: string; unused?: boolean }
export function OpticsPage() {
  const { t } = useTranslation()
  const [state, onState] = usePageState<Filters>()
  const speeds = state.view === 'speeds'
  return (
    <Page title={t('network.optics.title')} intro={t('network.optics.intro')}>
      <div className="flex"><Views label={t('network.optics.title')} value={speeds ? 'speeds' : 'optics'} onChange={(v) => onState(v === 'speeds' ? { view: 'speeds' } : {})} options={['optics', 'speeds'].map((v) => ({ value: v, label: t(`network.optics.view.${v}`) }))} /></div>
      {speeds ? <PortList path="/speed-mismatches" state={state} onState={onState} empty={<Empty title={t('network.optics.noMismatch')} hint={t('network.optics.noMismatchHint')} />} />
        : <div className="grid items-start gap-5 lg:grid-cols-[20rem_minmax(0,1fr)]"><Types state={state} onState={onState} /><PortList path="/optics/ports" optic state={state} onState={onState} empty={<Empty title={t(state.unused || state.type ? 'network.optics.noneHere' : 'network.optics.empty')} hint={state.unused || state.type ? undefined : t('network.optics.emptyHint')} />} /></div>}
    </Page>
  )
}
type P = { state: Filters; onState: (s: Filters) => void }

function Types({ state, onState }: P) {
  const { t } = useTranslation()
  const list = useQuery({ queryKey: ['network', 'optics'], queryFn: ({ signal }) => api<{ items: { id: number; type: string; total: number; unused: number }[] }>('/optics', { signal }) })
  const sum = (key: 'total' | 'unused') => list.data!.items.reduce((n, i) => n + i[key], 0)
  const row = (type: string | undefined, total: number, unused: number) => (
    <li key={type ?? ''}>
      <button type="button" aria-pressed={state.type === type} onClick={() => onState({ ...state, type, page: undefined })} className="grid w-full cursor-pointer grid-cols-[1fr_auto] gap-x-3 px-4 py-2.5 text-left hover:bg-raised aria-pressed:bg-brand-soft aria-pressed:font-medium">
        <span className="break-words">{type ?? t('network.optics.allTypes')}</span><span>{total}</span>
        {unused > 0 && <span className="col-span-2 text-[13px] font-normal text-muted">{t('network.optics.unusedCount', { count: unused })}</span>}
      </button>
    </li>
  )
  return (
    <section aria-label={t('network.optics.types')} className="overflow-hidden rounded-xl border bg-surface">
      {list.isError ? <div className="p-4"><Failure error={list.error} retry={() => void list.refetch()} /></div> : !list.data ? <Loading />
        : <ul className="divide-y divide-line">{row(undefined, sum('total'), sum('unused'))}{list.data.items.map((i) => row(i.type, i.total, i.unused))}</ul>}
    </section>
  )
}

function PortList({ path, state, onState, optic, empty }: P & { path: string; optic?: boolean; empty: React.ReactNode }) {
  const { t } = useTranslation()
  const { view: _view, ...wanted } = state
  const list = useList<Port>(path, wanted)
  const columns: Column<Port>[] = [
    { key: 'switch', label: t('network.ports.name'), sortable: true, cell: (p) => <RecordLink kind="switch_port" id={p.id} switchId={p.switchId} slug={p.name} className="whitespace-nowrap font-medium">{p.switch} {p.name}</RecordLink> },
    ...(optic ? [{ key: 'optic', label: t('network.ports.optic'), cell: (p: Port) => <span className="whitespace-nowrap">{p.optic.type}</span> }] : []),
    { key: 'link', label: t('network.ports.link'), cell: (p) => <LinkState p={p} /> },
    { key: 'speed', label: t('network.ports.speed'), sortable: true, numeric: true, cell: (p) => <Speed p={p} /> },
    { key: 'member', label: t('network.member'), sortable: true, cell: (p) => <PortUse p={p} /> },
  ]
  return (
    <div className="min-w-0 space-y-3">
      <FilterBar state={state} onState={onState} keep={[...shape, 'unused']} search={t('network.optics.search')}>
        {optic && <Check label={t('network.optics.unused')} hint={t('network.optics.unusedHint')} checked={Boolean(state.unused)} onChange={(e) => onState({ ...state, unused: e.target.checked || undefined, page: undefined })} />}
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <ListFrame list={list} state={{ ...state, unused: undefined } as Filters} onState={onState} empty={empty}>
          {({ rows, total, busy }) => <Table label={t('network.ports.title')} columns={columns} rows={rows} total={total} busy={busy} state={state} onState={(s) => onState({ ...state, ...s })} keep={optic ? ['link', 'member'] : ['speed', 'member']} />}
        </ListFrame>
      </section>
    </div>
  )
}
