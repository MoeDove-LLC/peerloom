import { Archive, CircleAlert, CircleCheck, CircleDashed, CircleSlash, Plus, RotateCcw, Shuffle, TriangleAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useFormat, useNetworkOptions, usePageState } from '@/pages/network/hooks'
import { ListFrame, State, Views, choices, shape, useList } from '@/pages/network/kit'
import type { Issue, Switch } from '@/pages/network/switch'
import { Button, buttonClass } from '@/ui/button'
import { Filter, FilterBar } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'

const issueLook: Record<Issue, readonly [typeof Shuffle, 'warn' | 'bad']> = {
  renumbered: [Shuffle, 'bad'], poll_failed: [CircleAlert, 'bad'], no_community: [CircleSlash, 'warn'], never_polled: [CircleDashed, 'warn'], stale: [TriangleAlert, 'warn'], rebooted: [RotateCcw, 'warn'],
}
/** The most important thing about a switch right now, as icon and words. */
export function SwitchState({ s }: { s: Switch }) {
  const { t } = useTranslation()
  if (!s.active) return <State icon={Archive} tone="muted">{t('network.inactive')}</State>
  const first = s.status.issues[0]
  if (first) { const [icon, tone] = issueLook[first]; return <State icon={icon} tone={tone}>{t(`network.issue.${first}`)}</State> }
  return s.poll ? <State icon={CircleCheck} tone="good">{t('network.switches.answering')}</State> : <State icon={CircleDashed} tone="muted">{t('network.switches.notPolled')}</State>
}

type Filters = ListState & { infrastructure?: number; facility?: number; vendor?: number; state?: string; view?: string }
export function SwitchesPage() {
  const { t } = useTranslation()
  const f = useFormat()
  const [state, onState] = usePageState<Filters>()
  const options = useNetworkOptions().data
  const { view = 'status', ...wanted } = state
  const list = useList<Switch, { attention: number }>('/switches', wanted)

  const mono = (v: unknown) => <span className="font-mono text-[13px]">{v as string}</span>
  const columns: Record<string, Column<Switch>[]> = {
    status: [
      { key: 'state', label: t('network.state'), cell: (s) => <SwitchState s={s} /> },
      { key: 'place', label: t('network.place'), sortable: true, cell: (s) => <><RecordLink kind="facility" id={s.facilityId}>{s.facility}</RecordLink>, <RecordLink kind="rack" id={s.rackId}>{s.rack}</RecordLink></> },
      { key: 'model', label: t('network.switches.model'), sortable: true, cell: (s) => [s.vendor, s.model].filter(Boolean).join(' ') },
      { key: 'ports', label: t('network.switches.portsUsed'), sortable: true, numeric: true, cell: (s) => t('network.ofTotal', { count: s.status.portsUsed, total: s.status.ports }) },
      { key: 'polled', label: t('network.switches.polledAt'), sortable: true, cell: (s) => <Time at={s.status.polledAt} never={t('network.never')} /> },
    ],
    software: [
      { key: 'model', label: t('network.switches.model'), sortable: true, cell: (s) => [s.vendor, s.model].filter(Boolean).join(' ') },
      { key: 'os', label: t('network.switches.os'), cell: (s) => [s.status.os, s.status.osVersion].filter(Boolean).join(' ') },
      { key: 'osDate', label: t('network.switches.osDate'), cell: (s) => f.day(s.status.osDate) },
      { key: 'serial', label: t('network.switches.serial'), cell: (s) => mono(s.status.serial) },
      { key: 'uptime', label: t('network.switches.uptime'), cell: (s) => (s.status.uptimeSeconds !== null ? f.duration(s.status.uptimeSeconds) : '') },
    ],
    routing: [
      { key: 'hostname', label: t('network.switches.hostname'), cell: (s) => mono(s.hostname) },
      { key: 'ipv4', label: t('network.switches.ipv4'), cell: (s) => mono(s.ipv4) },
      { key: 'ipv6', label: t('network.switches.ipv6'), cell: (s) => mono(s.ipv6) },
      { key: 'asn', label: t('network.switches.asn'), numeric: true, cell: (s) => s.asn ?? '' },
      { key: 'loopbackIp', label: t('network.switches.loopbackIp'), cell: (s) => mono(s.loopbackIp) },
    ],
  }
  const add = <PageLink to="/network/switches/new" className={buttonClass('primary')}><Plus className="size-4" />{t('network.switches.add')}</PageLink>
  const attention = list.data?.attention ?? 0
  const states = ['active', 'attention', 'inactive'].map((v) => ({ value: v, label: t(`network.switches.filter.${v}`) }))
  return (
    <Page title={t('network.switches.title')} intro={t('network.switches.intro')} actions={add}>
      {attention > 0 && state.state !== 'attention' && (
        <Notice tone="warn"><div className="flex flex-wrap items-center justify-between gap-2"><span>{t('network.switches.attention', { count: attention })}</span><Button onClick={() => onState({ ...state, state: 'attention', page: undefined })}>{t('network.switches.showThem')}</Button></div></Notice>
      )}
      <FilterBar state={state} onState={onState} keep={shape} search={t('network.switches.search')}>
        <Filter name="state" label={t('network.state')} options={states} />
        <Filter name="infrastructure" label={t('network.infrastructure')} options={choices(options?.infrastructures)} />
        <Filter name="facility" label={t('network.facility')} options={choices(options?.facilities)} />
        <Filter name="vendor" label={t('network.vendor')} options={choices(options?.vendors)} />
        <div className="ml-auto"><Views label={t('network.columns')} value={columns[view] ? view : 'status'} onChange={(v) => onState({ ...state, view: v === 'status' ? undefined : v } as Filters)} options={Object.keys(columns).map((v) => ({ value: v, label: t(`network.switches.view.${v}`) }))} /></div>
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <ListFrame list={list} state={state} onState={onState} empty={<Empty title={t('network.switches.empty')} hint={t('network.switches.emptyHint')} action={add} />}>
          {({ rows, total, busy }) => (
            <Table
              label={t('network.switches.title')} rows={rows} total={total} busy={busy} state={state} onState={(s) => onState({ ...state, ...s })} rowHref={(s) => `/network/switches/${s.id}`}
              columns={[{ key: 'name', label: t('network.switches.name'), sortable: true, cell: (s) => s.name }, ...(columns[view] ?? columns.status!)]} keep={['state', 'place', 'os', 'ipv4', 'hostname']}
            />
          )}
        </ListFrame>
      </section>
    </Page>
  )
}
