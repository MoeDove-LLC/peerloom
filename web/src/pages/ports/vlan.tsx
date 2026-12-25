import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Lock, Minus, Pencil, Plus, Router, UserRound } from 'lucide-react'
import { useState } from 'react'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { type Page, fieldsOf, query, usable, useId, usePageState, useWords } from '@/pages/ports/lib'
import { Closing, CopyText, Facts, NoMatch, Problem, Section, Sheet, Toggle, Waiting, reveal } from '@/pages/ports/parts'
import { EditVlan, type Vlan, useSubnetError, vlanUse } from '@/pages/ports/vlans'
import { PtrMark } from '@/pages/ptr/mark'
import { viewSearch } from '@/pages/traffic/data'
import { VlanTraffic } from '@/pages/traffic/sections'
import { Button } from '@/ui/button'
import { Opened } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Range = { from: string; to: string; count: number; state: string }
type Occupancy = { family: 4 | 6; subnet: string; usable: string; total: number; free: number; assigned: number; reserved: number; routers: number; outside: number; missing: number | null; ranges: Range[] }
type Address = { id: number; address: string; family: 4 | 6; state: string; label: string; portId: number | null; hostname: string; enabled: boolean; outside: boolean }
type State = ListState & { family?: number; state?: string }
type Open = { form: 'edit' } | { form: 'add'; network?: string } | { form: 'remove' } | { form: 'reserve'; from?: string; to?: string; label?: string } | { form: 'address'; address: Address }

const looks: Record<string, [string, typeof Lock | null]> = { assigned: ['bg-brand', UserRound], reserved: ['bg-warn', Lock], router: ['bg-ink', Router], free: ['border bg-surface', null] }
const useRefresh = () => { const client = useQueryClient(); return () => { void client.invalidateQueries({ queryKey: ['vlans'] }); void client.invalidateQueries({ queryKey: ['ports'] }) } }

export function VlanPage() {
  const { t } = useWords()
  const id = useId()
  const [state, onState] = usePageState<State>()
  const [open, setOpen] = useState<Open | null>(null)
  const vlan = useQuery({ queryKey: ['vlans', id], queryFn: ({ signal }) => api<Vlan>(`/vlans/${id}`, { signal }) })
  const usage = useQuery({ queryKey: ['vlans', id, 'occupancy'], queryFn: ({ signal }) => api<Occupancy[]>(`/vlans/${id}/occupancy`, { signal }) })
  // The filters show IPv4 first, or the only family there is.
  const family = state.family ?? usage.data?.[0]?.family ?? 4
  const list = useQuery({ queryKey: ['vlans', id, 'addresses', { ...state, family }], queryFn: ({ signal }) => api<Page<Address>>(`/vlans/${id}/addresses?${query({ ...state, family })}`, { signal }), placeholderData: keepPreviousData })
  const v = vlan.data
  const back = { to: '/network/vlans', label: t('ports.vlans.title') }
  if (!v) return <Frame title="VLAN" back={back}><Waiting of={vlan} /></Frame>
  const stateWord = (a: Address) => { const [, Icon] = looks[a.state] ?? ['', null]; return <span className="inline-flex items-center gap-1.5">{Icon ? <Icon aria-hidden className="size-3.5 text-muted" /> : <span className="size-3.5" />}{t(`ports.pool.${a.state}`)}{a.outside && <span className="text-warn">{t('ports.pool.outsideMark')}</span>}</span> }
  const columns: Column<Address>[] = [
    { key: 'address', label: t('ports.address'), sortable: true, cell: (a) => <span className="font-mono text-[13px]">{a.address}</span> },
    { key: 'state', label: t('ports.stateLabel'), cell: stateWord },
    { key: 'label', label: t('ports.pool.usedBy'), cell: (a) => <RecordLink kind="port" id={a.portId}>{a.label}</RecordLink> },
    { key: 'hostname', label: t('ports.hostname'), cell: (a) => a.hostname && <span><span className="break-all">{a.hostname}</span><PtrMark vlan={id} address={a.address} /></span> },
  ]
  // Which protocol is shown, and the view of the charts below, leave nothing out.
  const kept = ['family', ...Object.keys(viewSearch.shape)]
  const none = usage.data?.length === 0
  const close = () => setOpen(null)
  const title = !open ? '' : open.form === 'edit' ? v.name : open.form === 'address' ? open.address.address : t(`ports.pool.${open.form}Title`)
  return (
    <Frame back={back} title={v.name} intro={<span className="flex flex-wrap gap-x-4"><span className="font-mono text-[13px]">VLAN {v.tag}</span><span>{v.infrastructure}</span><span>{t(`ports.vlans.purpose.${vlanUse(v)}`)}</span>{v.ports > 0 && <PageLink to={`/ports?vlan=${v.id}`}>{t('ports.vlans.portCount', { count: v.ports })}</PageLink>}</span>}
      actions={<Button onClick={() => setOpen({ form: 'edit' })}><Pencil className="size-4" />{t('ports.edit')}</Button>}>
      {!usage.data ? <Waiting of={usage} /> : none ? <section className="rounded-xl border bg-surface"><Empty title={t('ports.pool.noSubnet')} hint={t('ports.pool.noSubnetHint')} action={<Button kind="primary" onClick={() => setOpen({ form: 'edit' })}>{t('ports.pool.addSubnet')}</Button>} /></section>
        : <div className="grid gap-5 lg:grid-cols-2">{usage.data.map((o) => <Usage key={o.family} of={o} onOpen={setOpen} />)}</div>}
      {!none && (
        <>
          <FilterBar state={state} onState={onState} keep={kept} search={t('ports.pool.search')}>
            <div role="group" aria-label={t('ports.pool.family')} className="flex rounded-lg border bg-surface p-0.5">{[4, 6].map((f) => <button key={f} type="button" aria-pressed={family === f} onClick={() => onState({ ...state, family: f, page: undefined })} className={cn('h-7.5 cursor-pointer rounded-md px-3', family === f && 'bg-brand-soft font-medium')}>IPv{f}</button>)}</div>
            <Filter name="state" label={t('ports.stateLabel')} options={Object.keys(looks).map((s) => ({ value: s, label: t(`ports.pool.${s}`) }))} />
            <span className="ml-auto flex flex-wrap gap-2"><Button onClick={() => setOpen({ form: 'reserve' })}><Lock className="size-4" />{t('ports.pool.reserve')}</Button><Button onClick={() => setOpen({ form: 'add' })}><Plus className="size-4" />{t('ports.pool.add')}</Button><Button onClick={() => setOpen({ form: 'remove' })}><Minus className="size-4" />{t('ports.pool.remove')}</Button></span>
          </FilterBar>
          <section className="overflow-hidden rounded-xl border bg-surface">
            {!list.data ? <div className="p-4"><Waiting of={list} /></div>
              : list.data.total > 0 ? <Table label={t('ports.pool.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} onOpen={(address) => setOpen({ form: 'address', address })} keep={['state', 'label']} busy={list.isPlaceholderData} />
              : filtered(state, kept) ? <NoMatch onClear={() => onState(unfiltered(state, kept))} /> : <Empty title={t('ports.pool.empty')} hint={t('ports.pool.emptyHint')} action={<Button onClick={() => setOpen({ form: 'add' })}>{t('ports.pool.add')}</Button>} />}
          </section>
        </>
      )}
      <VlanTraffic id={v.id} />
      <Drawer open={open !== null} onClose={close} title={title}>
        {open?.form === 'edit' && <Opened value={v}>{(v) => <EditVlan vlan={v} onClose={close} />}</Opened>}
        {(open?.form === 'add' || open?.form === 'remove') && <Bulk vlan={v} remove={open.form === 'remove'} network={open.form === 'add' ? open.network : undefined} onClose={close} />}
        {open?.form === 'reserve' && <Reserve vlan={v} from={open.from} to={open.to} onClose={close} />}
        {open?.form === 'address' && <AddressPanel vlan={v} address={open.address} onClose={close} />}
      </Drawer>
    </Frame>
  )
}

function Usage({ of: o, onOpen }: { of: Occupancy; onOpen: (o: Open) => void }) {
  const { t } = useWords()
  const [all, setAll] = useState(false)
  const counts = [['assigned', o.assigned], ['router', o.routers], ['reserved', o.reserved], ['free', o.free]] as const
  const free = o.ranges.filter((r) => r.state === 'free').sort((a, b) => b.count - a.count)
  const shown = all ? free : free.slice(0, 5)
  return (
    <Section title={`IPv${o.family}`} hint={o.subnet ? t('ports.pool.subnetLine', { subnet: o.subnet, usable: usable(o.usable) }) : t('ports.pool.noSubnet')}>
      <div className="space-y-4">
        {o.total === 0 ? <p className="text-muted">{t('ports.pool.empty')}</p> : (
          <>
            <div role="img" aria-label={counts.map(([k, n]) => `${t(`ports.pool.${k}`)} ${n}`).join(', ')} className="flex h-5 overflow-hidden rounded border">{o.ranges.map((r, i) => <span key={i} title={`${r.from} – ${r.to}: ${t(`ports.pool.${r.state}`)}`} style={{ flexGrow: r.count }} className={cn('basis-0', looks[r.state]?.[0], 'border-0')} />)}</div>
            <ul className="flex flex-wrap gap-x-5 gap-y-1">{counts.map(([k, n]) => <li key={k} className="flex items-center gap-1.5"><span aria-hidden className={cn('size-3 rounded-sm', looks[k]?.[0])} />{t(`ports.pool.${k}`)} <span className="font-medium tabular-nums">{n}</span></li>)}</ul>
          </>
        )}
        {free.length > 0 && <div><h3 className="font-medium">{t('ports.pool.freeRanges')}</h3><ul className="mt-1 space-y-0.5">{shown.map((r) => <li key={r.from} className="flex flex-wrap items-center justify-between gap-2"><span className="break-all font-mono text-[13px]">{r.from === r.to ? r.from : `${r.from} – ${r.to}`}</span><span className="text-[13px] text-muted">{t('ports.pool.count', { count: r.count })} <button type="button" className="ml-2 cursor-pointer text-brand hover:underline" aria-label={t('ports.pool.reserveRange', { from: r.from, to: r.to })} onClick={() => onOpen({ form: 'reserve', from: r.from, to: r.to })}>{t('ports.pool.reserve')}</button></span></li>)}</ul>{free.length > 5 && <Button kind="quiet" className="mt-1 h-7 px-2" onClick={() => setAll(!all)}>{all ? t('ports.pool.less') : t('ports.pool.more', { count: free.length - 5 })}</Button>}</div>}
        {o.outside > 0 && <Notice tone="warn">{t('ports.pool.outsideNote', { count: o.outside })}</Notice>}
        {(o.missing ?? 0) > 0 && <Notice><p>{t('ports.pool.missing', { count: o.missing ?? 0 })}</p><Button className="mt-2" onClick={() => onOpen({ form: 'add', network: o.subnet })}>{t('ports.pool.addMissing')}</Button></Notice>}
      </div>
    </Section>
  )
}

type Plan = { preview: boolean; changed: number; skipped: number; sample: string[]; held: string[] }
/** Adds or removes a block. Nothing is stored before the result has been shown. */
function Bulk({ vlan, remove, network: given, onClose }: { vlan: Vlan; remove: boolean; network?: string; onClose: () => void }) {
  const { t } = useWords()
  const refresh = useRefresh()
  const form = useForm()
  const [network, setNetwork] = useState(given ?? '')
  const [decimal, setDecimal] = useState(false)
  const [overflow, setOverflow] = useState(false)
  const [edges, setEdges] = useState(false)
  const [skip, setSkip] = useState(true)
  const v6 = network.includes(':')
  const body = remove ? { network } : { network, mode: v6 && decimal ? 'decimal' : '', overflow: v6 && decimal && overflow, edges, skipExisting: skip }
  const now = JSON.stringify(body)
  const send = useMutation({ mutationFn: (preview: boolean) => api<Plan>(`/vlans/${vlan.id}/addresses/${remove ? 'remove' : 'add'}`, { body: { ...body, preview } }), onSuccess: (r) => { if (r.preview) return setSeen(now); form.reset(); say(t(remove ? 'ports.pool.doneRemoved' : 'ports.pool.doneAdded', { count: r.changed })); refresh(); onClose() } })
  const [seen, setSeen] = useState('')
  const plan = send.data && seen === now ? send.data : null
  const ready = plan && plan.changed > 0 ? plan : null // with nothing to do it stays at the look ahead
  const wrong = useSubnetError(send.error)
  return (
    <Sheet form={form} error={send.error} danger={remove && ready !== null} onClose={onClose} busy={send.isPending} submit={ready ? t(remove ? 'ports.pool.doRemove' : 'ports.pool.doAdd', { count: ready.changed }) : t('ports.pool.preview')} onSubmit={() => send.mutate(ready === null)}>
      <Problem error={send.error} said="host_bits" />
      <p className="text-muted">{t(remove ? 'ports.pool.removeHint' : 'ports.pool.addHint')}</p>
      <Field label={t('ports.pool.block')} required mono autoFocus value={network} onChange={(e) => setNetwork(e.target.value)} error={wrong(fieldsOf(send.error).network, network)} placeholder={vlan.ipv4 || '192.0.2.0/24'} />
      {!remove && <>
        {v6 && <Toggle label={t('ports.pool.decimal')} hint={t('ports.pool.decimalHint')} checked={decimal} onChange={setDecimal} />}
        {v6 && decimal && <Toggle label={t('ports.pool.overflow')} hint={t('ports.pool.overflowHint')} checked={overflow} onChange={setOverflow} />}
        {!v6 && <Toggle label={t('ports.pool.edges')} hint={t('ports.pool.edgesHint')} checked={edges} onChange={setEdges} />}
        <Toggle label={t('ports.pool.skip')} checked={skip} onChange={setSkip} />
      </>}
      {plan && <PlanBox plan={plan} words={remove ? 'removed' : 'added'} />}
    </Sheet>
  )
}
function PlanBox({ plan, words }: { plan: Plan; words: 'added' | 'removed' | 'changed' }) {
  const { t } = useWords()
  const list = (l: string[], total: number) => <span className="break-words font-mono text-[13px]">{l.length < total ? `${l.slice(0, 3).join(', ')} … ${l.slice(3).join(', ')}` : l.join(', ')}</span>
  return <div ref={reveal} role="status" className="space-y-2 rounded-lg border px-4 py-3"><p className="font-medium">{t(`ports.pool.${words}`, { count: plan.changed })}</p>{plan.sample.length > 0 && list(plan.sample, plan.changed)}{plan.skipped > 0 && <><p>{t(words === 'added' ? 'ports.pool.already' : 'ports.pool.kept', { count: plan.skipped })}</p>{list(plan.held, plan.skipped)}</>}</div>
}

function Reserve({ vlan, from: a = '', to: b = '', onClose }: { vlan: Vlan; from?: string; to?: string; onClose: () => void }) {
  const { t, field } = useWords()
  const refresh = useRefresh()
  const form = useForm()
  const [from, setFrom] = useState(a)
  const [to, setTo] = useState(b)
  const [label, setLabel] = useState('')
  const [missing, setMissing] = useState<{ from: boolean; label: boolean } | null>(null)
  const save = useMutation({ mutationFn: () => api<Plan>(`/vlans/${vlan.id}/addresses/reserve`, { body: { from, to, reservedFor: label } }), onSuccess: () => { form.saved(); refresh() } })
  const errors = fieldsOf(save.error)
  if (save.data) return <Closing onClose={onClose}><PlanBox plan={save.data} words="changed" /></Closing>
  return (
    <Sheet form={form} error={[missing, save.error]} onClose={onClose} submit={t('ports.pool.reserve')} busy={save.isPending} onSubmit={() => { const lacks = { from: !from.trim(), label: !label.trim() }; const wrong = lacks.from || lacks.label; setMissing(wrong ? lacks : null); save.reset(); if (!wrong) save.mutate() }}>
      <Problem error={save.error} />
      <p className="text-muted">{t('ports.pool.reserveHint')}</p>
      <Field label={t('ports.pool.from')} required mono value={from} onChange={(e) => setFrom(e.target.value)} error={field(missing?.from ? 'required' : errors.from)} />
      <Field label={t('ports.pool.to')} mono value={to} onChange={(e) => setTo(e.target.value)} error={field(errors.to)} hint={t('ports.pool.toHint')} />
      <Field label={t('ports.vlans.reservedFor')} required value={label} onChange={(e) => setLabel(e.target.value)} error={field(missing?.label ? 'required' : errors.reservedFor)} />
    </Sheet>
  )
}

function AddressPanel({ vlan, address: a, onClose }: { vlan: Vlan; address: Address; onClose: () => void }) {
  const { t, field } = useWords()
  const refresh = useRefresh()
  const form = useForm()
  const [label, setLabel] = useState(a.state === 'reserved' ? a.label : '')
  const done = (how: 'saved' | 'deleted') => ({ onSuccess: () => { form.saved(a.address, how); refresh(); onClose() } })
  const reserve = useMutation({ mutationFn: (reservedFor: string) => api<Plan>(`/vlans/${vlan.id}/addresses/reserve`, { body: { from: a.address, reservedFor } }), ...done('saved') })
  const remove = useMutation({ mutationFn: () => api<Plan>(`/vlans/${vlan.id}/addresses/remove`, { body: { network: `${a.address}/${a.family === 4 ? 32 : 128}` } }), ...done('deleted') })
  const mine = a.state === 'free' || a.state === 'reserved'
  const facts = <Facts rows={[[t('ports.address'), <CopyText key="a" value={a.address} />], [t('ports.stateLabel'), t(`ports.pool.${a.state}`)], [t('ports.pool.usedBy'), a.label && <RecordLink key="p" kind="port" id={a.portId}>{a.label}</RecordLink>], [t('ports.hostname'), a.hostname && <span key="h"><span className="break-all">{a.hostname}</span><PtrMark vlan={vlan.id} address={a.address} /></span>]]} />
  if (!mine) return <Closing onClose={onClose}>{facts}{a.outside && <Notice tone="warn">{t('ports.pool.outsideNote', { count: 1 })}</Notice>}</Closing>
  return (
    <Sheet form={form} error={[reserve.error, remove.error]} onClose={onClose} submit={t('action.save')} busy={reserve.isPending || label.trim() === (a.state === 'reserved' ? a.label : '')} onSubmit={() => reserve.mutate(label)} extra={a.state === 'free' && <Button kind="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>{t('ports.pool.removeOne')}</Button>}>
      <Problem error={reserve.error ?? remove.error} />
      {facts}
      <Field label={t('ports.vlans.reservedFor')} value={label} onChange={(e) => setLabel(e.target.value)} hint={t('ports.pool.releaseHint')} error={field(fieldsOf(reserve.error).reservedFor)} />
    </Sheet>
  )
}
