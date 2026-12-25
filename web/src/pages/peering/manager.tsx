import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { FileText, NotebookPen } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useSession } from '@/lib/session'
import { WeekTraffic } from '@/pages/flows/sections'
import { MemberFrame } from '@/pages/members/frame'
import { Ago, CellMark, Loaded, PageLink, Panel, type Row, type Source, SourceNotice, Status, type Vlan, query, useFormat, usePageState } from '@/pages/peering/kit'
import { PartnerDrawer } from '@/pages/peering/partner'
import { TemplateDrawer } from '@/pages/peering/templates'
import { Button } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type State = ListState & { status?: string; policy?: string; vlan?: number; family?: number; contacted?: string; partner?: number }
type List = { items: Row[]; total: number; unable: string; vlans: Vlan[]; counts: Record<string, number>; sessions: Source; canAct: boolean; sampled: boolean }

const order = ['possible', 'unknown', 'route_server', 'route_server_idle', 'partial', 'peered', 'declined', 'avoid', 'apart']

export function PeeringPage() {
  const { t } = useTranslation()
  const me = useSession()
  if (me?.role === 'operator') {
    return (
      <Page title={t('peering.manager.title')} intro={t('peering.manager.intro')}>
        <Panel><Empty title={t('peering.manager.staff')} hint={t('peering.manager.staffHint')} action={<PageLink to="/members">{t('peering.manager.toMembers')}</PageLink>} /></Panel>
      </Page>
    )
  }
  return me ? <Partners key={me.memberId} member={me.memberId} /> : null
}
export function MemberPeeringPage() {
  return <MemberFrame>{(m) => <Partners key={m.id} member={m.id} staff />}</MemberFrame>
}

function Partners({ member, staff }: { member: number; staff?: boolean }) {
  const { t } = useTranslation()
  const f = useFormat()
  const [state, setState] = usePageState<State>()
  const [writing, setWriting] = useState(false)
  const { partner, ...asked } = state
  const list = useQuery({ queryKey: ['peering', member, 'list', asked], queryFn: ({ signal }) => api<List>(`/members/${member}/peering?${query(asked)}`, { signal }), placeholderData: keepPreviousData })
  const filter = (change: Partial<State>) => setState({ ...state, page: undefined, ...change })
  const actions = <Button onClick={() => setWriting(true)}><FileText className="size-4" />{t('peering.template.title')}</Button>
  const content = (
    <>
      <Loaded query={list}>{(d) => {
        if (d.unable) return <Panel><Empty title={t(`peering.unable.${d.unable}.title`)} hint={t(`peering.unable.${d.unable}.hint`)} /></Panel>
        const several = d.vlans.length > 1
        const name = (id: number) => d.vlans.find((v) => v.id === id)?.name ?? String(id)
        const all = Object.values(d.counts).reduce((a, b) => a + b, 0)
        const columns: Column<Row>[] = [
          { key: 'name', label: t('peering.column.name'), sortable: true, cell: (p) => p.name },
          { key: 'asn', label: t('peering.column.asn'), sortable: true, cell: (p) => <span className="font-mono text-[13px]">AS{p.asn}</span> },
          { key: 'status', label: t('peering.column.status'), sortable: true, cell: (p) => <Status status={p.status} /> },
          { key: 'networks', label: t('peering.column.networks'), cell: (p) => (
            <ul className="space-y-1">{p.networks.map((n) => (
              <li key={n.vlanId} className="flex flex-wrap items-center gap-1.5">{several && <span className="mr-1 text-[13px] text-muted">{name(n.vlanId)}</span>}
                {n.ipv4 && <CellMark family={4} cell={n.ipv4} blind={d.sessions.state === 'none'} />}{n.ipv6 && <CellMark family={6} cell={n.ipv6} blind={d.sessions.state === 'none'} />}</li>
            ))}{p.networks.length > 0 && !p.connected && <li className="text-[13px] text-muted">{t('peering.notConnected')}</li>}</ul>
          ) },
          ...(d.sampled ? [{ key: 'traffic', label: t('flows.weekBoth'), sortable: true, cell: (p: Row) => <WeekTraffic value={p.traffic} /> }] : []),
          { key: 'policy', label: t('peering.column.policy'), sortable: true, className: 'whitespace-nowrap', cell: (p) => p.policy && t(`peering.policy.${p.policy}`) },
          { key: 'request', label: t('peering.column.request'), sortable: true, className: 'whitespace-nowrap', cell: (p) => <span className="inline-flex items-center gap-2">{p.lastRequest && <Ago at={p.lastRequest} />}{p.hasNotes && <span title={t('peering.hasNotes')}><NotebookPen aria-hidden className="size-4 text-muted" /><span className="sr-only">{t('peering.hasNotes')}</span></span>}</span> },
        ]
        const chip = (value: string | undefined, label: string, count: number) => (
          <button key={label} type="button" aria-pressed={state.status === value} onClick={() => filter({ status: value })} className={cn('inline-flex h-8 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full border px-3 hover:bg-raised', state.status === value && 'border-brand bg-brand-soft font-medium hover:bg-brand-soft')}>
            {label}<span className="text-[13px] text-muted">{f.number(count)}</span>
          </button>
        )
        return (
          <div className="space-y-4">
            {staff && d.canAct && <div className="flex justify-end">{actions}</div>}
            <SourceNotice source={d.sessions} staff={staff} />
            <div role="group" aria-label={t('peering.column.status')} className="flex flex-wrap gap-2">
              {chip(undefined, t('peering.all'), all)}
              {order.filter((s) => d.counts[s] || state.status === s).map((s) => chip(s, t(`peering.status.${s}`), d.counts[s] ?? 0))}
            </div>
            <Panel flush>
              <div className="border-b px-4 py-3"><FilterBar state={state} onState={setState} keep={['partner']} search={t('peering.search')}>
                <Filter name="policy" label={t('peering.column.policy')} options={['open', 'selective', 'mandatory', 'closed'].map((value) => ({ value, label: t(`peering.policy.${value}`) }))} />
                {several && <Filter name="vlan" label={t('peering.vlan')} options={d.vlans.map((v) => ({ value: v.id, label: v.name }))} />}
                <Filter name="family" label={t('peering.family')} options={[4, 6].map((n) => ({ value: n, label: `IPv${n}` }))} />
                <Filter name="contacted" label={t('peering.column.request')} options={[{ value: 'no', label: t('peering.contactedNo') }, { value: 'yes', label: t('peering.contactedYes') }]} />
              </FilterBar></div>
              {d.total > 0 ? <Table label={t('peering.manager.title')} columns={columns} rows={d.items} total={d.total} state={state} onState={(s) => setState({ ...state, ...s })} onOpen={(p) => setState({ ...state, partner: p.id })} keep={['status', 'networks', 'asn']} busy={list.isPlaceholderData} />
                : filtered(state, ['partner']) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state, ['partner']))}>{t('list.clear')}</Button>} />
                  : <Empty title={t('peering.manager.empty')} hint={t('peering.manager.emptyHint')} />}
            </Panel>
          </div>
        )
      }}</Loaded>
      <PartnerDrawer member={member} partner={partner} staff={staff} onClose={() => setState({ ...state, partner: undefined })} />
      <TemplateDrawer member={member} open={writing} onClose={() => setWriting(false)} />
    </>
  )
  return staff ? content : <Page title={t('peering.manager.title')} intro={t('peering.manager.intro')} actions={list.data?.canAct && !list.data.unable && actions}>{content}</Page>
}
