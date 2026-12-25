import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { api } from '@/lib/api'
import { type Page, type Warning, fieldsOf, holdersOf, query, usable, useGo, useOptions, usePageState, useWords } from '@/pages/ports/lib'
import { Area, Closing, Facts, NoMatch, Problem, Select, Sheet, Toggle, Waiting, Warnings, reveal } from '@/pages/ports/parts'
import { Button, buttonClass } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, type ListState, Table } from '@/ui/table'

export type Vlan = {
  id: number; infrastructureId: number; infrastructure: string; name: string; tag: number; configName: string; private: boolean; inMatrix: boolean; inPeeringTool: boolean; exportIxf: boolean; notes: string; ipv4: string; ipv6: string; smokepingUrl: string
  ports: number; routers: number; pool4: { total: number; free: number }; pool6: { total: number; free: number }
}
type PoolPlan = { prefix: string; usable: string; first: string; last: string; network: string; broadcast: string; addresses: number; reserved: number; poolFirst: string; poolLast: string }
type Result = { vlan: Vlan; warnings: Warning[]; ipv4: PoolPlan | null; ipv6: PoolPlan | null }
type State = ListState & { infrastructure?: number; use?: string }
export type VlanUse = 'peering' | 'hidden' | 'private'
const uses: VlanUse[] = ['peering', 'hidden', 'private']
/** What a VLAN is for, from its switches: the words of the form, wherever the VLAN is named. */
export const vlanUse = (v: Pick<Vlan, 'private' | 'inMatrix' | 'inPeeringTool' | 'exportIxf'>): VlanUse => (v.private ? 'private' : v.inMatrix || v.inPeeringTool || v.exportIxf ? 'peering' : 'hidden')

export function VlansPage() {
  const { t } = useWords()
  const [state, onState] = usePageState<State>()
  const go = useGo()
  const options = useOptions()
  const [adding, setAdding] = useState(false)
  const list = useQuery({ queryKey: ['vlans', state], queryFn: ({ signal }) => api<Page<Vlan>>(`/vlans?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  useNew(() => setAdding(true))
  const free = (p: Vlan['pool4']) => (p.total > 0 ? t('ports.vlans.freeOf', { free: p.free, total: p.total }) : '')
  const subnet = (text: string, pool: Vlan['pool4']) => (text || pool.total > 0 ? <><span className="block font-mono text-[13px]">{text || t('ports.vlans.noSubnet')}</span><span className="block text-[12px] text-muted">{free(pool)}</span></> : '–')
  const columns: Column<Vlan>[] = [
    { key: 'name', label: t('ports.vlans.name'), sortable: true, cell: (v) => v.name },
    { key: 'tag', label: t('ports.vlans.tag'), sortable: true, numeric: true, cell: (v) => v.tag },
    { key: 'infrastructure', label: t('ports.vlans.infrastructure'), cell: (v) => v.infrastructure },
    { key: 'ipv4', label: 'IPv4', cell: (v) => subnet(v.ipv4, v.pool4) },
    { key: 'ipv6', label: 'IPv6', cell: (v) => subnet(v.ipv6, v.pool6) },
    { key: 'ports', label: t('ports.title'), sortable: true, numeric: true, cell: (v) => (v.ports > 0 ? <PageLink to={`/ports?vlan=${v.id}`}>{v.ports}</PageLink> : v.ports) },
    { key: 'private', label: t('ports.vlans.use'), cell: (v) => t(`ports.vlans.purpose.${vlanUse(v)}`) },
  ]
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t('ports.vlans.add')}</Button>
  return (
    <Frame title={t('ports.vlans.title')} intro={t('ports.vlans.intro')} actions={add}>
      <FilterBar state={state} onState={onState} search={t('ports.vlans.search')}>
        <Filter name="infrastructure" label={t('ports.vlans.infrastructure')} options={(options.data?.infrastructures ?? []).map((i) => ({ value: i.id, label: i.label }))} />
        <Filter name="use" label={t('ports.vlans.use')} options={uses.map((u) => ({ value: u, label: t(`ports.vlans.purpose.${u}`) }))} />
      </FilterBar>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {!list.data ? <div className="p-4"><Waiting of={list} /></div>
          : list.data.total > 0 ? <Table label={t('ports.vlans.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={(s) => onState({ ...state, ...s })} rowHref={(v) => `/network/vlans/${v.id}`} keep={['tag', 'ipv4', 'ports']} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} /> : <Empty title={t('ports.vlans.empty')} hint={t('ports.vlans.emptyHint')} action={add} />}
      </section>
      <Drawer open={adding} onClose={() => setAdding(false)} title={t('ports.vlans.add')}>{adding && <NewVlan onClose={() => setAdding(false)} onDone={(id) => go(`/network/vlans/${id}`)} />}</Drawer>
    </Frame>
  )
}

/** What is wrong with a subnet. For one with host bits the server names the prefix that was probably meant. */
export function useSubnetError(error: unknown) {
  const { t, field } = useWords()
  return (code: string | undefined, typed: string) => (code === 'host_bits' ? t('ports.vlans.hostBits', { prefix: holdersOf(error).find((h) => h.kind === 'subnet' && h.label.includes(':') === typed.includes(':'))?.label ?? '' }) : field(code))
}

type Values = Pick<Vlan, 'infrastructureId' | 'name' | 'tag' | 'configName' | 'private' | 'inMatrix' | 'inPeeringTool' | 'exportIxf' | 'notes' | 'ipv4' | 'ipv6'>
/** A name the switch configuration accepts, made from what was typed. */
const slug = (s: string) => s.normalize('NFKD').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32)

function NewVlan({ onClose, onDone }: { onClose: () => void; onDone: (id: number) => void }) {
  const { t, field } = useWords()
  const client = useQueryClient()
  const options = useOptions()
  const form = useForm()
  const [typed, setTyped] = useState(false)
  const [v, set] = useState<Values>({ infrastructureId: 0, name: '', tag: 0, configName: '', private: false, inMatrix: true, inPeeringTool: true, exportIxf: true, notes: '', ipv4: '', ipv6: '' })
  const [pool, setPool] = useState({ ipv4: true, ipv6: 'mirror', count: '100', reserve: '10', label: t('ports.vlans.reservedDefault') })
  const infrastructures = options.data?.infrastructures ?? []
  const both = v.ipv4 !== '' && v.ipv6 !== ''
  const v6mode = v.ipv6 === '' ? 'none' : pool.ipv6 === 'mirror' && !both ? 'count' : pool.ipv6
  const reserve = Number(pool.reserve) || 0
  const body = { ...v, infrastructureId: v.infrastructureId || infrastructures[0]?.id || 0, pool: { ipv4: pool.ipv4 && v.ipv4 !== '', ipv6: v6mode, ipv6Count: Number(pool.count) || 0, reserveFirst: reserve, reservedFor: reserve > 0 ? pool.label : '' } }
  const now = JSON.stringify(body)
  const plan = useMutation({ mutationFn: (json: string) => api<Result>('/vlans/plan', { body: JSON.parse(json) }) })
  const save = useMutation({ mutationFn: () => api<Result>('/vlans', { body }), onSuccess: ({ vlan }) => { form.saved(vlan.name, 'added'); void client.invalidateQueries({ queryKey: ['vlans'] }); void client.invalidateQueries({ queryKey: ['ports', 'options'] }); onDone(vlan.id) } })
  const failure = save.error ?? plan.error
  const errors = fieldsOf(failure)
  const wrong = useSubnetError(failure)
  const reviewed = plan.data && plan.variables === now ? plan.data : null
  const use = (p: string) => { const shared = p === 'peering'; set({ ...v, private: p === 'private', inMatrix: shared, inPeeringTool: shared, exportIxf: shared }) }
  const line = (name: string, p: PoolPlan | null): [string, React.ReactNode] => [name, p && <span key={name} className="block">{t('ports.vlans.planLine', { usable: usable(p.usable), first: p.first, last: p.last })}<span className="block text-[13px] text-muted">{p.addresses ? t('ports.vlans.planPool', { count: p.addresses, first: p.poolFirst, last: p.poolLast, reserved: p.reserved }) : t('ports.vlans.planNoPool')}</span></span>]

  if (options.data && infrastructures.length === 0) return <Closing onClose={onClose}><Empty title={t('ports.vlans.needsInfrastructure')} action={<PageLink to="/network/infrastructures#new" className={buttonClass('primary')}>{t('network.infrastructures.add')}</PageLink>} /></Closing>
  return (
    <Sheet form={form} error={failure} onClose={onClose} submit={reviewed ? t('ports.vlans.create') : t('ports.vlans.check')} busy={plan.isPending || save.isPending} onSubmit={() => { save.reset(); if (reviewed) save.mutate(); else plan.mutate(now) }}>
      <Problem error={failure} said="host_bits" />
      <Field label={t('ports.vlans.name')} required autoFocus value={v.name} onChange={(e) => set({ ...v, name: e.target.value, configName: typed ? v.configName : slug(e.target.value) })} error={field(errors.name)} />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('ports.vlans.tag')} required type="number" min={1} max={4094} value={v.tag || ''} onChange={(e) => set({ ...v, tag: Number(e.target.value) })} error={field(errors.tag)} hint="1–4094" />
        <Select label={t('ports.vlans.infrastructure')} required value={body.infrastructureId} onChange={(e) => set({ ...v, infrastructureId: Number(e.target.value) })} error={field(errors.infrastructureId)}>{infrastructures.map((i) => <option key={i.id} value={i.id}>{i.label}</option>)}</Select>
      </div>
      <Field label={t('ports.vlans.configName')} required mono value={v.configName} onChange={(e) => { setTyped(true); set({ ...v, configName: e.target.value }) }} error={field(errors.configName)} hint={t('ports.vlans.configNameHint')} />
      <Radios label={t('ports.vlans.use')} value={vlanUse(v)} onChange={use} options={uses.map((p) => ({ value: p, label: t(`ports.vlans.purpose.${p}`), hint: t(`ports.vlans.purpose.${p}Hint`) }))} />
      <div className="grid gap-4 sm:grid-cols-2"><Field label={t('ports.vlans.subnet4')} mono placeholder="192.0.2.0/24" value={v.ipv4} onChange={(e) => set({ ...v, ipv4: e.target.value })} error={wrong(errors.ipv4, v.ipv4)} /><Field label={t('ports.vlans.subnet6')} mono placeholder="2001:db8::/64" value={v.ipv6} onChange={(e) => set({ ...v, ipv6: e.target.value })} error={wrong(errors.ipv6, v.ipv6)} /></div>
      {(v.ipv4 || v.ipv6) && (
        <fieldset className="space-y-4 rounded-lg border px-4 py-3"><legend className="px-1 font-medium">{t('ports.vlans.pool')}</legend>
          {v.ipv4 && <Toggle label={t('ports.vlans.pool4')} checked={pool.ipv4} onChange={(ipv4) => setPool({ ...pool, ipv4 })} />}
          {v.ipv6 && <Select label={t('ports.vlans.pool6')} value={v6mode} onChange={(e) => setPool({ ...pool, ipv6: e.target.value })} error={field(errors['pool.ipv6'])}>{both && <option value="mirror">{t('ports.vlans.mirror')}</option>}<option value="count">{t('ports.vlans.count')}</option><option value="none">{t('ports.vlans.none')}</option></Select>}
          {v6mode === 'count' && <Field label={t('ports.vlans.howMany')} type="number" min={1} value={pool.count} onChange={(e) => setPool({ ...pool, count: e.target.value })} error={field(errors['pool.ipv6Count'])} />}
          <div className="grid gap-4 sm:grid-cols-2"><Field label={t('ports.vlans.reserveFirst')} type="number" min={0} value={pool.reserve} onChange={(e) => setPool({ ...pool, reserve: e.target.value })} error={field(errors['pool.reserveFirst'])} />{reserve > 0 && <Field label={t('ports.vlans.reservedFor')} value={pool.label} onChange={(e) => setPool({ ...pool, label: e.target.value })} error={field(errors['pool.reservedFor'])} />}</div>
        </fieldset>
      )}
      {reviewed && <div ref={reveal} role="status" className="space-y-3 rounded-lg border px-4 py-3"><h3 className="font-medium">{t('ports.vlans.result')}</h3><Facts rows={[line('IPv4', reviewed.ipv4), line('IPv6', reviewed.ipv6)]} />{!reviewed.ipv4 && !reviewed.ipv6 && <p className="text-muted">{t('ports.vlans.noSubnets')}</p>}<Warnings list={reviewed.warnings} /></div>}
    </Sheet>
  )
}

export function EditVlan({ vlan, onClose }: { vlan: Vlan; onClose: () => void }) {
  const { t, field } = useWords()
  const client = useQueryClient()
  const options = useOptions()
  const go = useGo()
  const [v, set] = useState<Values & Pick<Vlan, 'smokepingUrl'>>(() => { const { infrastructureId, name, tag, configName, inMatrix, inPeeringTool, exportIxf, notes, ipv4, ipv6, smokepingUrl } = vlan; return { infrastructureId, name, tag, configName, private: vlan.private, inMatrix, inPeeringTool, exportIxf, notes, ipv4, ipv6, smokepingUrl } })
  const [saved, setSaved] = useState<Warning[] | null>(null)
  const [typedName, setTypedName] = useState<string | null>(null)
  const refresh = () => { void client.invalidateQueries({ queryKey: ['vlans'] }); void client.invalidateQueries({ queryKey: ['ports'] }) }
  const save = useRecordSave<Vlan, Result>({
    record: vlan, name: (r) => r.vlan.name, send: (body) => api<Result>(`/vlans/${vlan.id}`, { method: 'PUT', body }), onSuccess: (r) => { refresh(); if (r.warnings.length > 0) setSaved(r.warnings); else onClose() },
    label: (name) => t(name === 'infrastructureId' ? 'ports.vlans.infrastructure' : name === 'ipv4' ? 'ports.vlans.subnet4' : name === 'ipv6' ? 'ports.vlans.subnet6' : name === 'notes' ? 'ports.staffNotes' : `ports.vlans.${name}`),
    show: (name, id) => (name === 'infrastructureId' ? options.data?.infrastructures.find((i) => i.id === id)?.label : undefined),
  })
  const removing = useForm()
  const removal = useQuery({ queryKey: ['vlans', vlan.id, 'removal'], queryFn: () => api<{ addresses: number; reserved: number; routeServerRules: number; learnedMacs: number }>(`/vlans/${vlan.id}/removal`), enabled: typedName !== null, retry: false, staleTime: 0, gcTime: 0 })
  const remove = useMutation({ mutationFn: () => api<void>(`/vlans/${vlan.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.reset(); removing.saved(vlan.name, 'deleted'); go('/network/vlans'); refresh() } })
  const errors = fieldsOf(save.error)
  const wrong = useSubnetError(save.error)
  if (typedName !== null) return (
    <Sheet form={removing} error={[remove.error, removal.error]} danger onClose={() => setTypedName(null)} submit={t('ports.vlans.delete')} busy={!removal.data || typedName !== vlan.name || remove.isPending} onSubmit={() => remove.mutate()}>
      <Problem error={remove.error ?? removal.error} />
      {removal.data && <><p>{t('ports.vlans.deleteHint', { count: removal.data.addresses, reserved: removal.data.reserved, rules: removal.data.routeServerRules })}</p><div data-instant><Field label={t('ports.vlans.typeName', { name: vlan.name })} autoFocus autoComplete="off" value={typedName} onChange={(e) => setTypedName(e.target.value)} /></div></>}
      {!removal.data && !removal.isError && <Waiting of={removal} />}
      {holdersOf(removal.error).length > 0 && <p className="text-muted">{t('ports.vlans.moveFirst')}</p>}
    </Sheet>
  )
  if (saved) return <Closing onClose={onClose}><Warnings list={saved} /></Closing>
  return (
    <Sheet form={save.form} error={save.error} onClose={onClose} submit={t('action.save')} busy={save.isPending} onSubmit={() => save.mutate({ ...v })} extra={<Button kind="danger" onClick={() => setTypedName('')}>{t('ports.vlans.delete')}</Button>}>
      {save.notice}
      <Problem error={save.error} said="host_bits" />
      <Field label={t('ports.vlans.name')} required value={v.name} onChange={(e) => set({ ...v, name: e.target.value })} error={field(errors.name)} />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('ports.vlans.tag')} required type="number" min={1} max={4094} value={v.tag || ''} onChange={(e) => set({ ...v, tag: Number(e.target.value) })} error={field(errors.tag)} />
        <Select label={t('ports.vlans.infrastructure')} disabled={vlan.ports + vlan.routers > 0} value={v.infrastructureId} onChange={(e) => set({ ...v, infrastructureId: Number(e.target.value) })} error={field(errors.infrastructureId)} hint={vlan.ports + vlan.routers > 0 ? t('ports.vlans.locked') : undefined}>{(options.data?.infrastructures ?? [{ id: vlan.infrastructureId, label: vlan.infrastructure }]).map((i) => <option key={i.id} value={i.id}>{i.label}</option>)}</Select>
      </div>
      <Field label={t('ports.vlans.configName')} required mono value={v.configName} onChange={(e) => set({ ...v, configName: e.target.value })} error={field(errors.configName)} hint={t('ports.vlans.configNameHint')} />
      <div className="grid gap-4 sm:grid-cols-2"><Field label={t('ports.vlans.subnet4')} mono value={v.ipv4} onChange={(e) => set({ ...v, ipv4: e.target.value })} error={wrong(errors.ipv4, v.ipv4)} /><Field label={t('ports.vlans.subnet6')} mono value={v.ipv6} onChange={(e) => set({ ...v, ipv6: e.target.value })} error={wrong(errors.ipv6, v.ipv6)} /></div>
      <Toggle label={t('ports.vlans.private')} hint={t('ports.vlans.purpose.privateHint')} checked={v.private} onChange={(on) => set({ ...v, private: on, exportIxf: v.exportIxf && !on })} />
      <Toggle label={t('ports.vlans.inMatrix')} checked={v.inMatrix} onChange={(inMatrix) => set({ ...v, inMatrix })} />
      <Toggle label={t('ports.vlans.inPeeringTool')} checked={v.inPeeringTool} onChange={(inPeeringTool) => set({ ...v, inPeeringTool })} />
      <Toggle label={t('ports.vlans.exportIxf')} hint={v.private ? t('ports.vlans.exportPrivate') : undefined} disabled={v.private} checked={v.exportIxf} onChange={(exportIxf) => set({ ...v, exportIxf })} />
      <Field label={t('ports.vlans.smokepingUrl')} type="url" value={v.smokepingUrl} onChange={(e) => set({ ...v, smokepingUrl: e.target.value })} error={field(errors.smokepingUrl)} hint={t('ports.vlans.smokepingHint')} />
      <Area label={t('ports.staffNotes')} value={v.notes} onChange={(e) => set({ ...v, notes: e.target.value })} error={field(errors.notes)} />
    </Sheet>
  )
}
