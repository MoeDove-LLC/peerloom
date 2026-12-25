import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useOptions } from '@/pages/ports/lib'
import { Button, buttonClass } from '@/ui/button'
import { type Item, memberItems } from '@/ui/chooser'
import { Filter, FilterBar, filtered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { type Panel, placesQuery, type Port, states, useMessages } from './data'
import { usePageState } from './nav'
import { StateBadge } from './parts'
import { PortDrawer } from './port'

export type PortsState = ListState & { view?: 'attention' | 'now' | 'soon'; facility?: number; panel?: number; member?: number; state?: string; port?: number }

/** Every cross-connect of the exchange, with the ones that need work first at hand. */
export function CrossConnectsPage() {
  const [state, onState] = usePageState<PortsState>()
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const places = useQuery(placesQuery)
  const members = useOptions().data?.members
  const { port, view, ...rest } = state
  const query = { ...rest, attention: view === 'attention' ? 1 : undefined, free: view === 'now' || view === 'soon' ? view : undefined, sort: rest.sort ?? (view === 'attention' ? 'stateChangedOn' : undefined) }
  const params = new URLSearchParams(Object.entries(query).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)]))
  const list = useQuery({ queryKey: ['patch', 'ports', query], queryFn: ({ signal }) => api<{ items: Port[]; total: number }>(`/patch/ports?${params}`, { signal }), placeholderData: keepPreviousData })
  const panel = useQuery({ queryKey: ['patch', 'panel', state.panel], queryFn: ({ signal }) => api<Panel>(`/patch/panels/${state.panel}`, { signal }), enabled: !!state.panel })
  const set = (s: Partial<PortsState>) => onState({ ...state, ...s, page: undefined })
  // A member that has left is not among the choices, but links still lead to it.
  const who: Item[] = memberItems(members ?? [])
  if (state.member && !who.some((m) => m.value === state.member)) who.push({ value: state.member, label: list.data?.items[0]?.member ?? '…' })
  const columns: Column<Port>[] = [
    { key: 'panel', label: t('patch.position'), sortable: true, cell: (p) => <>{p.panel} · <span className="font-mono text-[13px]">{p.name}</span></> },
    { key: 'state', label: t('patch.stateLabel'), sortable: true, cell: (p) => <><StateBadge state={p.state} />{p.attention.filter((a) => a !== 'waiting_connect' && a !== 'waiting_cease').map((a) => <span key={a} className="block text-[13px] text-warn">{t(`patch.attention.${a}`)}</span>)}</> },
    { key: 'member', label: t('patch.member'), sortable: true, cell: (p) => (p.member ? <RecordLink kind="member" id={p.memberId}>{p.member}</RecordLink> : p.internalUse && <span className="text-muted">{t('patch.internal')}</span>) },
    { key: 'switchPort', label: t('patch.switchPort'), cell: (p) => p.switchPortId && <RecordLink kind="switch_port" id={p.switchPortId} switchId={p.switchId ?? undefined} slug={p.switchPort} className="whitespace-nowrap font-mono text-[13px]">{p.switch} {p.switchPort}</RecordLink> },
    { key: 'stateChangedOn', label: t('patch.since'), sortable: true, cell: (p) => p.stateChangedOn && <span className="whitespace-nowrap">{day(p.stateChangedOn)}</span> },
    { key: 'facility', label: t('patch.facility'), sortable: true, cell: (p) => p.facility },
    { key: 'reference', label: t('patch.reference'), sortable: true, cell: (p) => <span className="whitespace-nowrap font-mono text-[13px]">{p.reference}</span> },
    { key: 'coloCircuitRef', label: t('patch.coloCircuitRef'), sortable: true, cell: (p) => p.coloCircuitRef && <span className="font-mono text-[13px]">{p.coloCircuitRef}</span> },
  ]
  const views = [[undefined, t('patch.view.all')], ['attention', t('patch.view.attention')], ['now', t('patch.view.now')], ['soon', t('patch.view.soon')]] as const
  return (
    <Page title={t('patch.ports.title')} intro={t('patch.ports.intro')}>
      <div role="group" aria-label={t('patch.view.label')} className="flex flex-wrap gap-1 rounded-lg border bg-surface p-1 sm:w-fit">
        {views.map(([key, label]) => <button key={label} type="button" aria-pressed={view === key} onClick={() => set({ view: key, state: undefined, sort: undefined })} className={cn('cursor-pointer rounded-md px-3 py-1.5', view === key ? 'bg-brand-soft font-medium' : 'text-muted hover:text-ink')}>{label}</button>)}
      </div>
      <FilterBar state={state} onState={onState} keep={['port', 'view']} search={t('patch.ports.search')}>
        {!view && <Filter name="state" label={t('patch.stateLabel')} options={states.map((s) => ({ value: s, label: t(`patch.state.${s}`) }))} />}
        {view !== 'now' && <Filter name="member" label={t('patch.member')} options={who} />}
        <Filter name="facility" label={t('patch.facility')} options={(places.data?.facilities ?? []).map((f) => ({ value: f.id, label: f.name }))} />
        {state.panel && <Filter name="panel" label={t('patch.panel.one')} options={[{ value: state.panel, label: panel.data?.name ?? '…' }]} />}
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError ? <div className="p-4"><Notice tone="bad"><p>{say.error(list.error)}</p><Button className="mt-3" onClick={() => void list.refetch()}>{t('action.retry')}</Button></Notice></div>
          : !list.data ? <p role="status" className="px-6 py-16 text-center text-muted">{t('list.loading')}</p>
          : list.data.total === 0 ? (view === 'attention' && !filtered(state, ['port', 'view']) ? <Empty title={t('patch.ports.calm')} hint={t('patch.ports.calmHint')} />
            : filtered(state, ['port']) ? <Empty title={t('list.noMatch')} hint={t('patch.clearHint')} action={<Button onClick={() => onState({})}>{t('list.clear')}</Button>} />
            : <Empty title={t('patch.ports.empty')} hint={t('patch.ports.emptyHint')} action={<PageLink to="/network/panels#new" className={buttonClass('primary')}>{t('patch.panel.add')}</PageLink>} />)
          : <Table label={t('patch.ports.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} onOpen={(p) => onState({ ...state, port: p.id })} keep={['state', 'member', 'switchPort']} busy={list.isPlaceholderData} />}
      </section>
      <PortDrawer id={port} onClose={() => onState({ ...state, port: undefined })} onOpen={(id) => onState({ ...state, port: id })} />
    </Page>
  )
}
