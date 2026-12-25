import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Loader2, RefreshCw, ScanSearch } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Await, Raw, queryString, useUrlState } from '@/pages/platform/parts'
import { CopyText, NoMatch, Section } from '@/pages/ports/parts'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'
import { Time } from '@/ui/time'
import { type Line, type Overview, type Subnet, states } from './data'
import { SettingsForm, SwitchOff, SwitchOn } from './forms'
import { StateMark, useReason } from './mark'
import { Sure, Trouble, Zones, useTrouble } from './parts'

type State = ListState & { state?: string; subnet?: number }
type Open = { form: 'settings' } | { form: 'on' | 'off'; subnet: Subnet }

export function ReverseDnsPage() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { of } = useTrouble()
  const [open, setOpen] = useState<Open | null>(null)
  const page = useQuery({ queryKey: ['ptr'], queryFn: ({ signal }) => api<Overview>('/ptr', { signal }), refetchInterval: (q) => (q.state.data?.running || q.state.data?.requested ? 2_000 : 60_000) })
  /** Every action answers with the page as it is afterwards. */
  const keep = (p: Overview) => { client.setQueryData(['ptr'], p); void client.invalidateQueries({ queryKey: ['ptr', 'records'] }); void client.invalidateQueries({ queryKey: ['ptr', 'marks'] }) }
  const compare = useMutation({ mutationFn: () => api<Overview>('/ptr/compare', { method: 'POST' }), onSuccess: (p) => { keep(p); say(t('ptr.compared')) }, onError: () => void page.refetch() })
  const sync = useMutation({ mutationFn: () => api<Overview>('/ptr/sync', { method: 'POST' }), onSuccess: keep })
  // Before anything is on there is nothing to compare, but a zone that was added at Cloudflare a moment ago has to be found.
  const look = useMutation({ mutationFn: () => api<Overview>('/ptr/test', { method: 'POST' }), onSuccess: keep, onError: () => void page.refetch() })
  // An answer is good for as many records as the question named.
  const answer = useMutation({ mutationFn: ({ of: s, records }: { of: Subnet; records: 'stay' | 'go' }) => api<Overview>(`/ptr/subnets/${s.id}/deletions`, { body: { records, count: s.held } }), onSuccess: keep, onError: () => void page.refetch() })
  const p = page.data
  const last = compare.error ?? sync.error ?? look.error ?? answer.error
  // A failure at Cloudflare is over once a later run went well.
  const atCloudflare = last instanceof ApiError && last.code === 'ptr_cloudflare'
  const failed = atCloudflare && !p?.problem ? null : last
  const busy = !!p && (p.running || p.requested)
  const kept = p?.subnets.filter((s) => s.id) ?? []
  const ready = p?.settings.hasToken && !p.tokenLost
  const close = () => setOpen(null)
  const token = <Button kind={ready ? 'plain' : 'primary'} onClick={() => setOpen({ form: 'settings' })}><KeyRound className="size-4" />{t(ready ? 'ptr.access' : 'ptr.enterToken')}</Button>
  // What a run changed shows in the list below without another look.
  const was = useRef(busy)
  useEffect(() => {
    if (was.current && !busy) for (const k of ['records', 'marks']) void client.invalidateQueries({ queryKey: ['ptr', k] })
    was.current = busy
  }, [busy, client])
  return (
    <Page title={t('ptr.title')} intro={t('ptr.intro')} actions={ready && <>
      {token}
      {kept.length === 0 && <Button disabled={look.isPending} onClick={() => look.mutate()}><ScanSearch className="size-4" />{t(look.isPending ? 'ptr.testing' : 'ptr.look')}</Button>}
      {kept.length > 0 && <Button disabled={busy || compare.isPending} onClick={() => compare.mutate()}><ScanSearch className="size-4" />{t(compare.isPending ? 'ptr.comparing' : 'ptr.compare')}</Button>}
      {kept.length > 0 && <Button kind="primary" disabled={busy || compare.isPending || sync.isPending} onClick={() => sync.mutate()}>{busy ? <Loader2 className="size-4 animate-spin" /> : <RefreshCw className="size-4" />}{t(busy ? 'ptr.syncing' : 'ptr.sync')}</Button>}
    </>}>
      {!p ? <section className="rounded-xl border bg-surface"><Await of={page}>{() => null}</Await></section> : <>
        {p.tokenLost ? <Notice tone="bad"><p>{t('ptr.error.ptr_token_lost')}</p><div className="mt-3">{token}</div></Notice>
          : p.problem && !atCloudflare && <Notice tone={p.problem === 'spent' ? 'info' : 'bad'}><p>{of(p.problem).said}</p><p className="text-[13px] text-muted"><Time at={p.askedAt} /></p><Raw text={p.detail} /></Notice>}
        <Expiry on={p.expiresOn} />
        <Trouble error={failed} />
        {kept.filter((s) => s.held > 0).map((s) => (
          <Notice key={s.id} tone="warn">
            <p className="font-medium">{t('ptr.held', { count: s.held, subnet: s.prefix, vlan: s.vlan })}</p>
            <p>{t('ptr.heldHint')}</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <Sure kind="danger" busy={answer.isPending} ask={t('ptr.heldGoSure', { count: s.held })} onClick={() => answer.mutate({ of: s, records: 'go' })}>{t('ptr.heldGo')}</Sure>
              <Button disabled={answer.isPending} onClick={() => answer.mutate({ of: s, records: 'stay' })}>{t('ptr.heldStay')}</Button>
              <PageLink to={`/settings/reverse-dns?subnet=${s.id}&state=waiting`}>{t('ptr.heldShow')}</PageLink>
            </div>
          </Notice>
        ))}
        {!ready && !p.tokenLost ? <Begin action={token} zones={[...new Set(p.subnets.flatMap((s) => s.zones.map((z) => z.name)))]} /> : <Subnets page={p} onOpen={(form, subnet) => setOpen({ form, subnet })} />}
        {ready && kept.length > 0 && <Records page={p} />}
      </>}
      <Drawer open={open !== null} onClose={close} title={!open ? '' : open.form === 'settings' ? t('ptr.access') : t(open.form === 'on' ? 'ptr.on.title' : 'ptr.off.title', { subnet: open.subnet.prefix })}>
        {open?.form === 'settings' && p && <SettingsForm value={p.settings} on={kept.length > 0} onPage={keep} onClose={close} />}
        {open?.form === 'on' && <SwitchOn subnet={open.subnet} onPage={keep} onClose={close} />}
        {open?.form === 'off' && <SwitchOff subnet={open.subnet} onPage={keep} onClose={close} />}
      </Drawer>
    </Page>
  )
}

/** A token that runs out stops everything, so it says so in time. */
function Expiry({ on }: { on: string }) {
  const { t } = useTranslation()
  const { time } = useFormat()
  const days = on ? (Date.parse(on) - Date.now()) / 86_400_000 : Infinity
  return days < 14 && days > 0 ? <Notice tone="warn">{t('ptr.expires', { date: time(on) })}</Notice> : null
}

/** What has to be there before anything can be switched on. zones are those that the subnets need. */
function Begin({ action, zones }: { action: ReactNode; zones: string[] }) {
  const { t } = useTranslation()
  return (
    <Section title={t('ptr.begin.title')} hint={t('ptr.begin.hint')}>
      <ol className="list-decimal space-y-3 pl-5">{(['zone', 'token', 'subnet'] as const).map((k) => <li key={k}><p className="font-medium">{t(`ptr.begin.${k}`)}</p><p className="text-muted">{t(`ptr.begin.${k}Hint`)}</p>
        {k === 'zone' && zones.length > 0 && <div className="mt-2 space-y-1"><p>{t('ptr.begin.needed')}</p><ul className="font-mono text-[13px]">{zones.map((z) => <li key={z} className="break-all"><CopyText value={z} /></li>)}</ul></div>}</li>)}</ol>
      <div className="mt-5">{action}</div>
      <p className="mt-5 border-t pt-4 text-[13px] text-muted">{t('ptr.begin.bind')} <code className="break-all font-mono">/admin/api/v4/dns/arpa/&lt;VLAN&gt;/4/bind</code></p>
    </Section>
  )
}

function Subnets({ page, onOpen }: { page: Overview; onOpen: (form: 'on' | 'off', s: Subnet) => void }) {
  const { t } = useTranslation()
  const columns: Column<{ id: number; of: Subnet }>[] = [
    { key: 'prefix', label: t('ptr.subnet'), cell: ({ of: s }) => <span className="font-mono text-[13px]">{s.prefix}</span> },
    { key: 'vlan', label: 'VLAN', cell: ({ of: s }) => (s.vlanId ? <RecordLink kind="vlan" id={s.vlanId}>{s.vlan}</RecordLink> : s.vlan) },
    { key: 'state', label: t('ptr.stateLabel'), cell: ({ of: s }) => <SubnetState of={s} /> },
    { key: 'zones', label: t('ptr.zone.title'), cell: ({ of: s }) => s.zones.length > 0 && <Zones of={s} small /> },
    { key: 'names', label: t('ptr.names'), numeric: true, cell: ({ of: s }) => s.names },
    { key: 'action', label: t('ptr.action'), className: 'text-right', cell: ({ of: s }) => (s.id ? <Button onClick={() => onOpen('off', s)}>{t(s.ending ? 'ptr.off.rest' : 'ptr.off.button')}</Button> : <Button onClick={() => onOpen('on', s)}>{t('ptr.on.button')}</Button>) },
  ]
  return (
    <Section title={t('ptr.subnets')} hint={<>{t('ptr.subnetsHint')}{page.askedAt && <> · {t('ptr.asked')} <Time at={page.askedAt} /></>}{page.ranAt && <> · {t('ptr.ran')} <Time at={page.ranAt} /></>}</>}>
      <div className="-mx-5 -my-4">
        {page.subnets.length === 0 ? <Empty title={t('ptr.noSubnets')} hint={t('ptr.noSubnetsHint')} action={<PageLink to="/network/vlans">{t('ptr.toVlans')}</PageLink>} />
          : <Table label={t('ptr.subnets')} columns={columns} rows={page.subnets.map((of, i) => ({ id: i + 1, of }))} keep={['state', 'action', 'zones', 'vlan']} />}
        {page.subnets.length > 0 && page.subnets.every((s) => s.names === 0) && <p className="border-t px-5 py-3 text-muted">{t('ptr.namesWhere')} <PageLink to="/ports">{t('ports.title')}</PageLink></p>}
      </div>
    </Section>
  )
}

/** The numbers lead to the records they count. */
function SubnetState({ of: s }: { of: Subnet }) {
  const { t } = useTranslation()
  if (!s.id) return <span className="text-muted">{t('ptr.notOn')}</span>
  const counts = states.filter((k) => s.counts[k])
  return (
    <div className="space-y-0.5">
      {s.ending && <p className="text-muted">{t('ptr.ending')}</p>}
      {s.gone && !s.ending && <p className="text-warn">{t('ptr.gone')}</p>}
      {s.problem && <p className={s.problem === 'pending' ? 'text-warn' : 'text-bad'}>{t(`ptr.problem.${s.problem}`, { detail: s.detail })}</p>}
      {counts.length > 0 ? <ul className="flex flex-wrap gap-x-4 gap-y-0.5">{counts.map((k) => <li key={k}><PageLink to={`/settings/reverse-dns?subnet=${s.id}&state=${k}`} className="hover:underline"><StateMark state={k}>{`${t(`ptr.state.${k}`)} ${s.counts[k]}`}</StateMark></PageLink></li>)}</ul>
        : !s.ending && !s.gone && <span className="text-muted">{t('ptr.noNames')}</span>}
    </div>
  )
}

function Records({ page }: { page: Overview }) {
  const { t } = useTranslation()
  const reason = useReason()
  const client = useQueryClient()
  const [state, onState] = useUrlState<State>()
  const list = useQuery({ queryKey: ['ptr', 'records', state, page.askedAt], queryFn: ({ signal }) => api<{ items: Line[]; total: number }>(`/ptr/records${queryString(state)}`, { signal }), placeholderData: keepPreviousData })
  const choose = useMutation({
    mutationFn: ({ choice, lines }: { choice: 'take' | 'leave' | 'ask' | 'forget'; lines: Line[] }) => api<{ changed: number }>('/ptr/choices', { body: { choice, records: lines.map((l) => ({ subnetId: l.subnetId, address: l.address, there: l.there })) } }),
    onSuccess: ({ changed }, { choice }) => { if (changed) say(t(`ptr.choice.${choice}Done`, { count: changed })); void client.invalidateQueries({ queryKey: ['ptr'] }) },
  })
  const busy = choose.isPending
  // A decision holds for the names that were on the screen.
  const missed = choose.data ? choose.variables.lines.length - choose.data.changed : 0
  const lines = list.data?.items ?? []
  const clash = lines.filter((l) => l.state === 'conflict')
  const kept = page.subnets.filter((s) => s.id)
  const names = (all: string[], of: Line) => all.map((n) => <span key={n} className="block min-w-44 break-all">{n}</span>).concat(all.length === 0 && of.state === 'ok' && of.here ? [<span key="same" className="text-muted">{t('ptr.same')}</span>] : [])
  const columns: Column<Line>[] = [
    { key: 'address', label: t('ptr.address'), cell: (l) => <span className={cn('font-mono text-[13px]', l.address.includes(':') ? 'inline-block min-w-44 break-all' : 'whitespace-nowrap')}>{l.address}</span> },
    { key: 'state', label: t('ptr.stateLabel'), cell: (l) => <div className="max-w-xs"><StateMark state={l.state} />{reason(l) && <p className="text-[13px] text-muted">{reason(l)}</p>}{l.reason === 'refused' && <Raw text={l.detail} />}</div> },
    { key: 'here', label: t('ptr.here'), cell: (l) => l.here && <span className="inline-block min-w-44 break-all">{l.here}</span> },
    { key: 'there', label: t('ptr.there'), cell: (l) => names(l.there, l) },
    { key: 'member', label: t('ptr.usedBy'), cell: (l) => <RecordLink kind="port" id={l.portId}>{l.member}</RecordLink> },
    { key: 'action', label: t('ptr.action'), className: 'text-right', cell: (l) => (l.state === 'conflict' ? <span className="inline-flex flex-wrap gap-2 [td_&]:justify-end"><Sure busy={busy} ask={t('ptr.choice.takeSure')} onClick={() => choose.mutate({ choice: 'take', lines: [l] })}>{t('ptr.choice.take')}</Sure><Button disabled={busy} onClick={() => choose.mutate({ choice: 'leave', lines: [l] })}>{t('ptr.choice.leave')}</Button></span>
      : l.state === 'left' ? <Button disabled={busy} onClick={() => choose.mutate({ choice: 'ask', lines: [l] })}>{t('ptr.choice.ask')}</Button>
      : l.reason === 'zone_gone' ? <Button disabled={busy} onClick={() => choose.mutate({ choice: 'forget', lines: [l] })}>{t('ptr.choice.forget')}</Button> : null) },
  ]
  return (
    <section className="space-y-4" aria-label={t('ptr.records')}>
      <h2 className="text-lg font-semibold">{t('ptr.records')}</h2>
      <FilterBar state={state} onState={onState} search={t('ptr.search')}>
        <Filter name="state" label={t('ptr.stateLabel')} options={states.map((s) => ({ value: s, label: t(`ptr.state.${s}`) }))} />
        {(kept.length > 1 || state.subnet !== undefined) && <Filter name="subnet" label={t('ptr.subnet')} options={kept.map((s) => ({ value: s.id, label: `${s.vlan} ${s.prefix}` }))} />}
      </FilterBar>
      <Trouble error={choose.error} />
      {missed > 0 && <Notice tone="warn">{t('ptr.choice.missed', { count: missed })}</Notice>}
      {clash.length > 0 && (
        <Notice tone="warn">
          <p className="font-medium">{t('ptr.clash')}</p><p>{t('ptr.clashHint')}</p>
          {clash.length > 1 && <div className="mt-3 flex flex-wrap gap-2"><Sure busy={busy} ask={t('ptr.choice.takeAllSure', { count: clash.length })} onClick={() => choose.mutate({ choice: 'take', lines: clash })}>{t('ptr.choice.takeAll', { count: clash.length })}</Sure><Button disabled={busy} onClick={() => choose.mutate({ choice: 'leave', lines: clash })}>{t('ptr.choice.leaveAll', { count: clash.length })}</Button></div>}
        </Notice>
      )}
      <div className="overflow-hidden rounded-xl border bg-surface">
        <Await of={list}>{(l) => l.total > 0 ? <Table label={t('ptr.records')} columns={columns} rows={l.items} total={l.total} state={state} onState={(s) => onState({ ...state, ...s })} keep={['state', 'here', 'there', 'action']} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} /> : <Empty title={t('ptr.noRecords')} hint={t('ptr.noRecordsHint')} />}</Await>
      </div>
    </section>
  )
}
