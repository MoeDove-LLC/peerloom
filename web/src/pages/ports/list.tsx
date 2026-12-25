import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Plus, Settings2 } from 'lucide-react'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { type Page, type PortState, portStates, query, speeds, useOptions, usePageState, useWords, vlanItems } from '@/pages/ports/lib'
import { DownBadge, NoMatch, StateBadge, Waiting } from '@/pages/ports/parts'
import { buttonClass } from '@/ui/button'
import { memberItems } from '@/ui/chooser'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Row = {
  id: number; memberId: number; member: string; asn: number | null; state: PortState | 'mixed' | ''; connected: number; down: number; speedMbps: number; limited: boolean; lag: string; links: string[]; switchId: number; facilities: string[]; macs: number
  vlans: { id: number; name: string; tag: number; ipv4: string; ipv6: string; rs: number; irr: number }[]
}
type State = ListState & { state?: string; switch?: number; facility?: number; infrastructure?: number; speed?: number; vlan?: number; member?: number; view?: string }

export function PortsPage() {
  const { t } = useWords()
  const { speed } = useFormat()
  const [state, onState] = usePageState<State>()
  const operator = useSession()?.role === 'operator'
  const options = useOptions(operator)
  const list = useQuery({ queryKey: ['ports', 'list', state], queryFn: ({ signal }) => api<Page<Row>>(`/ports?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const columns: Column<Row>[] = [
    { key: 'port', label: t('ports.switchPort'), sortable: true, cell: (r) => (r.links.length > 0 ? <span className="font-mono text-[13px]">{r.links.map((l) => <span key={l} className="block whitespace-nowrap">{l}</span>)}</span> : t('ports.path.noSwitchPort')) },
    // A member sees nothing but its own ports.
    ...(operator ? [{ key: 'member', label: t('ports.member'), sortable: true, className: 'xl:min-w-36', cell: (r: Row) => <><RecordLink kind="member" id={r.memberId}>{r.member}</RecordLink>{r.asn && <span className="block font-mono text-[12px] text-muted">AS{r.asn}</span>}</> }] : []),
    { key: 'state', label: t('ports.stateLabel'), cell: (r) => <span className="flex flex-col items-start"><StateBadge state={r.state} dim={r.down > 0} detail={r.state === 'mixed' ? t('ports.state.mixedOf', { count: r.connected, total: r.links.length }) : undefined} /><DownBadge down={r.down} total={r.links.length} /></span> },
    { key: 'facility', label: t('ports.facility'), className: 'min-w-28', cell: (r) => r.facilities.join(', ') },
    { key: 'speed', label: t('ports.speed'), sortable: true, numeric: true, className: 'whitespace-nowrap', cell: (r) => <>{speed(r.speedMbps) || '–'}{r.limited && <span className="block text-[12px] text-muted">{t('ports.limited')}</span>}</> },
    { key: 'vlans', label: t('ports.vlan'), cell: (r) => r.vlans.map((v, i) => <RecordLink key={i} kind="vlan" id={v.id} className="block whitespace-nowrap">{v.name}</RecordLink>) },
    { key: 'addresses', label: t('ports.path.addresses'), cell: (r) => <span className="font-mono text-[13px]">{r.vlans.flatMap((v) => [v.ipv4, v.ipv6]).filter(Boolean).map((a) => <span key={a} className="block whitespace-nowrap">{a}</span>)}</span> },
    { key: 'rs', label: t('ports.routeServers'), cell: (r) => (!r.vlans.some((v) => v.rs) ? t('ports.no') : operator && r.vlans.some((v) => v.rs && !v.irr) ? t('ports.rsOpen') : t('ports.yes')) },
  ]
  const o = options.data
  const add = <PageLink to={state.member ? `/ports/new?member=${state.member}` : '/ports/new'} className={buttonClass('primary')}><Plus className="size-4" />{t('ports.add')}</PageLink>
  const views = ['members', 'down', 'incomplete', 'unfiltered', 'orphaned', 'core'].map((v) => ({ value: v, label: t(`ports.view.${v}`) }))
  return (
    <Frame title={t('ports.title')} intro={operator ? t('ports.intro') : t('ports.introMember')} actions={operator && <><PageLink to="/ports/settings" className={buttonClass()}><Settings2 className="size-4" />{t('ports.settings.title')}</PageLink>{add}</>}>
      <FilterBar state={state} onState={onState} search={operator ? t('ports.search') : t('ports.searchOwn')}>
        <Filter name="state" label={t('ports.stateLabel')} options={portStates.map((v) => ({ value: v, label: t(`ports.state.${v}`) }))} />
        {operator && o && <>
          <Filter name="member" label={t('ports.member')} options={memberItems(o.members)} />
          <Filter name="switch" label={t('ports.switch')} options={o.switches.map((s) => ({ value: s.id, label: s.name }))} />
          <Filter name="facility" label={t('ports.facility')} options={[...new Map(o.switches.map((s) => [s.facilityId, s.facility]))].map(([value, label]) => ({ value, label }))} />
          {/* The page of figures leads here with these two. By themselves they would only fill the row. */}
          {state.infrastructure && <Filter name="infrastructure" label={t('members.at.infrastructure')} options={o.infrastructures.map((i) => ({ value: i.id, label: i.label }))} />}
          {state.speed && <Filter name="speed" label={t('ports.speed')} options={[...new Set([...speeds, state.speed])].sort((a, b) => a - b).map((value) => ({ value, label: speed(value) }))} />}
          <Filter name="vlan" label={t('ports.vlan')} options={vlanItems(o.vlans)} />
          <Filter name="view" label={t('ports.view.label')} options={views} />
        </>}
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {list.isError || !list.data ? <div className="p-4"><Waiting of={list} /></div>
          : list.data.total > 0 ? <Table label={t('ports.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} keep={operator ? ['state', 'member', 'speed'] : ['state', 'addresses']} rowHref={(r) => `/ports/${r.id}`} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} />
          : !operator ? <Empty title={t('ports.emptyMember')} hint={t('ports.emptyMemberHint')} />
          : o && (o.switches.length === 0 || o.vlans.length === 0) ? <Empty title={t('ports.empty')} hint={t('ports.emptyFirst')} action={<PageLink to={o.switches.length === 0 ? '/network/switches/new' : '/network/vlans#new'} className={buttonClass('primary')}>{t(o.switches.length === 0 ? 'network.switches.add' : 'ports.vlans.add')}</PageLink>} />
          : <Empty title={t('ports.empty')} hint={t('ports.emptyHint')} action={add} />}
      </section>
    </Frame>
  )
}
