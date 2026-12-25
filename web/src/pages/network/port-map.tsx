import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { type Option, useFormat, usePageState } from '@/pages/network/hooks'
import { ListFrame, choices, useList } from '@/pages/network/kit'
import { Filter, FilterBar } from '@/ui/filters'
import { RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Row = {
  id: number; memberId: number; member: string; memberShort: string; portId: number; asn: number | null; infrastructure: string; facility: string; switchId: number; switch: string; switchPorts: string[]; speedMbps: number; rateLimitMbps: number | null
  state: string; vlanId: number; vlan: string; routeServer: boolean; ipv4: string; ipv6: string
}
type Filters = ListState & { infrastructure?: number; facility?: number; switch?: number; vlan?: number; speed?: number; rs?: boolean; ipv6?: boolean }

/** Who is connected where. Members see their own ports in full and what others publish. */
export function PortMapPage() {
  const { t } = useTranslation()
  const f = useFormat()
  const me = useSession()
  const [state, onState] = usePageState<Filters>()
  const list = useList<Row, { ownOnly: boolean }>('/port-map', state)
  const options = useQuery({ queryKey: ['network', 'port-map', 'options'], queryFn: ({ signal }) => api<Record<'infrastructures' | 'facilities' | 'switches' | 'vlans' | 'speeds', Option[]>>('/port-map/options', { signal }) }).data
  const alone = list.data?.ownOnly
  const yes = [{ value: 'true', label: t('network.yes') }]
  const columns: Column<Row>[] = [
    { key: 'member', label: t('network.member'), sortable: true, cell: (r) => <><RecordLink kind="member" id={r.memberId} slug={r.memberShort} className="font-medium">{r.member}</RecordLink>{r.memberId === me?.memberId && <span className="ml-2 rounded border px-1.5 text-[13px]">{t('network.map.you')}</span>}{r.asn && <span className="block whitespace-nowrap text-[13px] text-muted">AS{r.asn}</span>}</> },
    { key: 'switch', label: t('network.map.where'), sortable: true, cell: (r) => <><RecordLink kind="switch" id={r.switchId}>{r.switch}</RecordLink>{r.switchPorts.length > 0 && <> <RecordLink kind="port" id={r.portId}>{r.switchPorts.join(', ')}</RecordLink></>}<span className="block text-[13px] text-muted">{[r.facility, r.infrastructure].filter(Boolean).join(', ')}</span></> },
    { key: 'speed', label: t('network.ports.speed'), sortable: true, numeric: true, cell: (r) => <><span className="whitespace-nowrap">{f.speed(r.speedMbps)}</span>{r.rateLimitMbps && <span className="block whitespace-nowrap text-[13px] text-muted">{t('network.map.limit', { speed: f.speed(r.rateLimitMbps) })}</span>}</> },
    { key: 'vlan', label: 'VLAN', cell: (r) => <><RecordLink kind="vlan" id={r.vlanId}>{r.vlan}</RecordLink>{r.state && r.state !== 'connected' && <span className="block text-[13px] text-muted">{t(`ports.state.${r.state}`)}</span>}</> },
    { key: 'addresses', label: t('network.map.addresses'), cell: (r) => <span className="font-mono text-[13px]">{r.ipv4 && <span className="block whitespace-nowrap">{r.ipv4}</span>}{r.ipv6 && <span className="block break-all">{r.ipv6}</span>}</span> },
    { key: 'rs', label: t('network.map.rs'), cell: (r) => (r.routeServer ? t('network.yes') : t('network.no')) },
  ]
  return (
    <Page title={t('network.map.title')} intro={t(alone ? 'network.map.introOwn' : 'network.map.intro')}>
      <FilterBar state={state} onState={onState} search={t('network.map.search')}>
        {options && options.infrastructures.length > 1 && <Filter name="infrastructure" label={t('network.infrastructure')} options={choices(options.infrastructures)} />}
        <Filter name="facility" label={t('network.facility')} options={choices(options?.facilities)} />
        <Filter name="switch" label={t('network.kind.switch')} options={choices(options?.switches)} />
        <Filter name="vlan" label="VLAN" options={choices(options?.vlans)} all={me?.role === 'operator' ? t('network.map.allPublic') : undefined} />
        <Filter name="speed" label={t('network.ports.speed')} options={(options?.speeds ?? []).map((o) => ({ value: o.id, label: f.speed(o.id) }))} />
        <Filter name="rs" label={t('network.map.rs')} options={yes} />
        <Filter name="ipv6" label="IPv6" options={yes} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <ListFrame list={list} state={state} onState={onState} empty={<Empty title={t(alone ? 'network.map.emptyOwn' : 'network.map.empty')} hint={t(alone ? 'platform.member.noPortsHint' : 'network.map.emptyHint')} />}>
          {({ rows, total, busy }) => <Table label={t('network.map.title')} columns={columns} rows={rows} total={total} busy={busy} state={state} onState={(s) => onState({ ...state, ...s })} keep={['switch', 'speed', 'addresses']} />}
        </ListFrame>
      </section>
    </Page>
  )
}
