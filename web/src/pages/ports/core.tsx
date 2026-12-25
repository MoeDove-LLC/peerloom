import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleSlash, CircleX, Plus, Trash2, TriangleAlert } from 'lucide-react'
import { useState } from 'react'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { type Options, type Page, fieldsOf, query, switchItems, useGo, useId, useOptions, usePageState, useSwitchPorts, useWords } from '@/pages/ports/lib'
import { PortStrip, SpeedSelect } from '@/pages/ports/forms'
import { CopyText, Facts, NoMatch, Problem, Section, Select, Sheet, Toggle, Waiting } from '@/pages/ports/parts'
import { CoreTraffic } from '@/pages/traffic/sections'
import { Button, buttonClass } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Chooser } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { sayDone } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page as Frame } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

type Side = { portId: number; switchId: number; switch: string; lagName: string; lagNumber: number | null; mtu: number | null }
type CoreLink = { id: number; portA: number; portB: number; nameA: string; nameB: string; upA: boolean | null; upB: boolean | null; enabled: boolean; bfd: boolean; subnet: string; addressA: string; addressB: string }
type Bundle = {
  id: number; version: number; kind: Kind; description: string; graphTitle: string; enabled: boolean; bfd: boolean; stp: boolean; cost: number | null; preference: number | null; subnet: string; memberId: number; a: Side; b: Side
  speedMbps: number; duplex: string; autoneg: boolean; links: CoreLink[]; active: number; up: number
}
type Kind = 'ecmp' | 'l2-lag' | 'l3-lag'
const kinds: Kind[] = ['ecmp', 'l2-lag', 'l3-lag']
const num = (s: string) => (s === '' ? null : Number(s))

function Health({ of: b }: { of: Bundle }) {
  const { t } = useWords()
  const [Icon, tone] = !b.enabled ? [CircleSlash, 'text-muted'] as const : b.up === b.active && b.active > 0 ? [CircleCheck, 'text-good'] as const : b.up > 0 ? [TriangleAlert, 'text-warn'] as const : [CircleX, 'text-bad'] as const
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap font-medium"><Icon aria-hidden className={`size-4 ${tone}`} />{b.enabled ? t('ports.core.upOf', { up: b.up, total: b.active }) : t('ports.core.off')}</span>
}

export function CoreLinksPage() {
  const { t } = useWords()
  const { speed } = useFormat()
  const [state, onState] = usePageState<ListState>()
  const list = useQuery({ queryKey: ['core', state], queryFn: ({ signal }) => api<Page<Bundle>>(`/core-bundles?${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const end = (s: Side) => (s.switch ? <RecordLink kind="switch" id={s.switchId}>{s.switch}</RecordLink> : '–')
  const columns: Column<Bundle>[] = [
    { key: 'description', label: t('ports.description'), sortable: true, cell: (b) => b.description },
    { key: 'ends', label: t('ports.core.ends'), cell: (b) => <span className="font-mono text-[13px]">{end(b.a)} – {end(b.b)}</span> },
    { key: 'kind', label: t('ports.core.kind'), sortable: true, cell: (b) => t(`ports.core.${b.kind}`) },
    { key: 'speed', label: t('ports.core.capacity'), numeric: true, className: 'whitespace-nowrap', cell: (b) => speed(b.speedMbps * b.active) || '–' },
    { key: 'health', label: t('ports.links'), cell: (b) => <Health of={b} /> },
  ]
  const add = <PageLink to="/network/core-links/new" className={buttonClass('primary')}><Plus className="size-4" />{t('ports.core.add')}</PageLink>
  return (
    <Frame title={t('ports.core.title')} intro={t('ports.core.intro')} actions={add}>
      <FilterBar state={state} onState={onState} search={t('ports.core.search')} />
      <section className="overflow-hidden rounded-xl border bg-surface">
        {!list.data ? <div className="p-4"><Waiting of={list} /></div>
          : list.data.total > 0 ? <Table label={t('ports.core.title')} columns={columns} rows={list.data.items} total={list.data.total} state={state} onState={onState} rowHref={(b) => `/network/core-links/${b.id}`} keep={['health', 'ends']} busy={list.isPlaceholderData} />
          : filtered(state) ? <NoMatch onClear={() => onState(unfiltered(state))} /> : <Empty title={t('ports.core.empty')} hint={t('ports.core.emptyHint')} action={add} />}
      </section>
    </Frame>
  )
}

type Row = { portA: number; portB: number; enabled: boolean; bfd: boolean; subnet: string }
const row: Row = { portA: 0, portB: 0, enabled: true, bfd: false, subnet: '' }

export function NewCoreLinkPage() {
  const { t } = useWords()
  const options = useOptions()
  return (
    <Frame title={t('ports.core.add')} intro={t('ports.core.newIntro')} back={{ to: '/network/core-links', label: t('ports.core.title') }}>
      {!options.data ? <Waiting of={options} />
        : options.data.switches.length < 2 ? <section className="rounded-xl border bg-surface"><Empty title={t('ports.core.notReady')} hint={t('ports.core.notReadyHint')} action={<PageLink to="/network/switches/new" className={buttonClass('primary')}>{t('network.switches.add')}</PageLink>} /></section>
        : <NewCoreLink options={options.data} />}
    </Frame>
  )
}
function NewCoreLink({ options }: { options: Options }) {
  const { t, field } = useWords()
  const go = useGo()
  const client = useQueryClient()
  const form = useForm()
  const internal = options.members.filter((m) => m.internal)
  const [v, set] = useState({ kind: 'ecmp' as Kind, memberId: internal[0]?.id ?? 0, description: '', enabled: true, bfd: false, stp: false, cost: '', preference: '', subnet: '', mtu: '9000', tagged: false, lacpFast: false, lagNameA: '', lagNameB: '', speedMbps: 0 })
  const [a, setA] = useState(0)
  const [b, setB] = useState(0)
  const [picked, setPicked] = useState<{ a: number[]; b: number[] }>({ a: [], b: [] })
  const [rows, setRows] = useState<Record<number, Row>>({})
  const portsA = useSwitchPorts(a, 'core')
  const portsB = useSwitchPorts(b, 'core')
  // Ports are joined in the order they were chosen: first with first.
  const links = Array.from({ length: Math.max(picked.a.length, picked.b.length) }, (_, i) => ({ ...row, ...rows[i], portA: picked.a[i] ?? 0, portB: picked.b[i] ?? 0 }))
  const save = useMutation({
    mutationFn: () => api<Bundle>('/core-bundles', { body: { ...v, cost: num(v.cost), preference: num(v.preference), mtu: num(v.mtu), links } }),
    onSuccess: (x) => { form.saved(x.description, 'added'); void client.invalidateQueries({ queryKey: ['core'] }); void client.invalidateQueries({ queryKey: ['ports'] }); go(`/network/core-links/${x.id}`) },
  })
  const errors = fieldsOf(save.error)
  const strip = (end: 'A' | 'B') => (errors.links === 'required' && picked[end === 'A' ? 'a' : 'b'].length === 0 ? t('ports.new.needsPort') : field(Object.entries(errors).find(([k]) => k.endsWith(`port${end}`))?.[1]))
  const chooseSwitch = (end: 'a' | 'b', id: number, set: (id: number) => void) => (
    <Chooser label={t('ports.switch')} required items={switchItems(options, t)} value={id || null} onChange={(v) => { set(v ?? 0); setPicked({ ...picked, [end]: [] }) }} error={!id && strip(end === 'a' ? 'A' : 'B') ? t('ports.new.needsSwitch') : undefined} />
  )
  // Keeps the order of choosing, which the strip does not know.
  const pick = (end: 'a' | 'b') => (list: { id: number; speedMbps: number | null }[]) => {
    const ids = list.map((p) => p.id)
    setPicked({ ...picked, [end]: [...picked[end].filter((id) => ids.includes(id)), ...ids.filter((id) => !picked[end].includes(id))] })
    if (!v.speedMbps && list[0]?.speedMbps) set({ ...v, speedMbps: list[0].speedMbps })
  }
  const prefix = (sw: number) => options.switches.find((s) => s.id === sw)?.lagPrefix ?? ''
  const name = (list: typeof portsA, id: number) => list.data?.find((p) => p.id === id)?.name ?? t('ports.core.pickPort')
  return (
    <Form form={form} error={save.error} changed={picked.a.length + picked.b.length > 0} onSubmit={() => save.mutate()} className="space-y-5">
      <Problem error={save.error} />
      <Section title={t('ports.core.about')}>
        <div className="space-y-4">
          <Field label={t('ports.description')} required value={v.description} onChange={(e) => set({ ...v, description: e.target.value })} error={field(errors.description)} />
          <Radios label={t('ports.core.kind')} value={v.kind} onChange={(kind) => set({ ...v, kind: kind as Kind })} options={kinds.map((k) => ({ value: k, label: t(`ports.core.${k}`), hint: t(`ports.core.${k}Hint`) }))} />
          {internal.length > 1 && <Select label={t('ports.member')} value={v.memberId} onChange={(e) => set({ ...v, memberId: Number(e.target.value) })} error={field(errors.memberId)}>{internal.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}</Select>}
        </div>
      </Section>
      <div className="grid gap-5 lg:grid-cols-2">
        <Section title={t('ports.core.sideA')}><div className="space-y-4">{chooseSwitch('a', a, setA)}<PortStrip switchId={a} use="core" picked={picked.a} onPick={pick('a')} error={strip('A')} />{v.kind !== 'ecmp' && a > 0 && !prefix(a) && <Field label={t('ports.lagName')} required mono value={v.lagNameA} onChange={(e) => set({ ...v, lagNameA: e.target.value })} error={field(errors.lagNameA)} hint={t('ports.core.lagNameHint')} />}</div></Section>
        <Section title={t('ports.core.sideB')}><div className="space-y-4">{chooseSwitch('b', b, setB)}<PortStrip switchId={b} use="core" picked={picked.b} onPick={pick('b')} error={strip('B')} />{v.kind !== 'ecmp' && b > 0 && !prefix(b) && <Field label={t('ports.lagName')} required mono value={v.lagNameB} onChange={(e) => set({ ...v, lagNameB: e.target.value })} error={field(errors.lagNameB)} hint={t('ports.core.lagNameHint')} />}</div></Section>
      </div>
      <Section title={t('ports.links')} hint={t('ports.core.orderHint')}>
        <div className="space-y-4">
          {errors.links && errors.links !== 'required' && <Notice tone="bad">{field(errors.links)}</Notice>}
          {links.length === 0 && <p className="text-muted">{t('ports.core.noneYet')}</p>}
          {links.map((l, i) => {
            const change = (part: Partial<Row>) => setRows({ ...rows, [i]: { ...row, ...rows[i], ...part } })
            return (
              <div key={i} className="flex flex-wrap items-start gap-4 rounded-lg border px-4 py-3">
                <p className="min-w-40 flex-1 font-mono text-[13px]">{name(portsA, l.portA)} – {name(portsB, l.portB)}</p>
                {v.kind === 'ecmp' && <Field className="w-48" label={t('ports.subnet')} required mono placeholder="10.0.0.0/31" value={l.subnet} onChange={(e) => change({ subnet: e.target.value })} error={field(errors[`links.${i}.subnet`])} />}
                {v.kind === 'ecmp' && <Toggle label="BFD" checked={l.bfd} onChange={(bfd) => change({ bfd })} />}
                <Toggle label={t('ports.core.on')} checked={l.enabled} onChange={(enabled) => change({ enabled })} />
              </div>
            )
          })}
          <div className="grid gap-4 sm:grid-cols-3">
            <SpeedSelect label={t('ports.core.linkSpeed')} value={v.speedMbps} onChange={(speedMbps) => set({ ...v, speedMbps })} error={field(errors.speedMbps)} />
            {v.kind === 'l3-lag' && <Field label={t('ports.subnet')} required mono placeholder="10.0.0.0/31" value={v.subnet} onChange={(e) => set({ ...v, subnet: e.target.value })} error={field(errors.subnet)} />}
            <Field label="MTU" type="number" value={v.mtu} onChange={(e) => set({ ...v, mtu: e.target.value })} error={field(errors.mtu)} />
            <Field label={t('ports.core.cost')} type="number" min={0} value={v.cost} onChange={(e) => set({ ...v, cost: e.target.value })} error={field(errors.cost)} />
            <Field label={t('ports.core.preference')} type="number" min={0} value={v.preference} onChange={(e) => set({ ...v, preference: e.target.value })} error={field(errors.preference)} />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            {v.kind === 'l3-lag' && <Toggle label="BFD" checked={v.bfd} onChange={(bfd) => set({ ...v, bfd })} />}
            {v.kind === 'l2-lag' && <Toggle label={t('ports.core.stp')} checked={v.stp} onChange={(stp) => set({ ...v, stp })} />}
            {v.kind !== 'ecmp' && <Toggle label={t('ports.lacpFast')} checked={v.lacpFast} onChange={(lacpFast) => set({ ...v, lacpFast })} />}
            <Toggle label={t('ports.tagged')} checked={v.tagged} onChange={(tagged) => set({ ...v, tagged })} />
            <Toggle label={t('ports.core.enabled')} hint={t('ports.core.enabledHint')} checked={v.enabled} onChange={(enabled) => set({ ...v, enabled })} />
          </div>
        </div>
      </Section>
      <div className="flex justify-end gap-2"><Cancel onClick={() => go('/network/core-links')} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('ports.core.create')}</Button></div>
    </Form>
  )
}

export function CoreLinkPage() {
  const { t, error } = useWords()
  const { speed } = useFormat()
  const id = useId()
  const go = useGo()
  const client = useQueryClient()
  const [open, setOpen] = useState<'edit' | 'add' | 'delete' | null>(null)
  const core = useQuery({ queryKey: ['core', id], queryFn: ({ signal }) => api<Bundle>(`/core-bundles/${id}`, { signal }) })
  const done = (b?: Bundle) => { if (b) client.setQueryData(['core', id], b); void client.invalidateQueries({ queryKey: ['core'] }); void client.invalidateQueries({ queryKey: ['ports'] }); setOpen(null) }
  const drop = useMutation({ mutationFn: (link: number) => api<Bundle>(`/core-bundles/${id}/links/${link}`, { method: 'DELETE' }), onSuccess: (b) => { sayDone('', 'deleted'); done(b) } })
  const removal = useForm()
  const remove = useMutation({ mutationFn: () => api<void>(`/core-bundles/${id}`, { method: 'DELETE' }), onSuccess: () => { removal.saved(core.data?.description, 'deleted'); go('/network/core-links'); void client.invalidateQueries({ queryKey: ['core'], refetchType: 'none' }); void client.invalidateQueries({ queryKey: ['ports'] }) } })
  const [sure, setSure] = useState(0)
  const b = core.data
  const back = { to: '/network/core-links', label: t('ports.core.title') }
  if (!b) return <Frame title={t('ports.kind.core_bundle')} back={back}><Waiting of={core} /></Frame>
  const upWord = (up: boolean | null) => (up === null ? t('ports.unknown') : up ? t('ports.up') : t('ports.down'))
  const lag = (s: Side) => (s.lagName ? <span className="font-mono text-[13px]">{s.lagName}{s.lagNumber}</span> : '')
  const point = b.links.find((l) => l.addressA)
  const name = (s: Side) => <RecordLink kind="switch" id={s.switchId}>{s.switch}</RecordLink>
  const place = (s: Side, label: string) => <RecordLink kind="switch_port" id={s.switchId} switchId={s.switchId} slug={label} className="font-mono text-[13px]">{label}</RecordLink>
  const columns: Column<CoreLink>[] = [
    { key: 'a', label: b.a.switch, cell: (l) => <><span className="sm:hidden">{b.a.switch} </span>{place(b.a, l.nameA)} <span className="text-[13px] text-muted">{upWord(l.upA)}</span></> },
    { key: 'b', label: b.b.switch, cell: (l) => <>{place(b.b, l.nameB)} <span className="text-[13px] text-muted">{upWord(l.upB)}</span></> },
    ...(point ? [{ key: 'addresses', label: t('ports.path.addresses'), cell: (l: CoreLink) => l.addressA && <span className="font-mono text-[13px]">{l.addressA} – {l.addressB}</span> }] : []),
    { key: 'state', label: t('ports.stateLabel'), cell: (l) => <>{l.enabled ? t('ports.core.on') : t('ports.core.off')}{l.bfd && `${t('ports.comma')}BFD`}</> },
    ...(b.links.length > 1 ? [{ key: 'drop', label: t('ports.actions'), cell: (l: CoreLink) => <Button kind={sure === l.id ? 'danger' : 'quiet'} disabled={drop.isPending} onBlur={() => setSure(0)} onClick={() => (sure === l.id ? drop.mutate(l.id) : setSure(l.id))}>{sure === l.id ? t('ports.core.confirmDrop') : t('ports.remove')}</Button> }] : []),
  ]
  return (
    <Frame back={back} title={b.description} badge={<Health of={b} />} intro={<span className="flex flex-wrap gap-x-4"><span className="font-mono text-[13px]">{name(b.a)} – {name(b.b)}</span><span>{t(`ports.core.${b.kind}`)}</span></span>}
      actions={<><Button onClick={() => setOpen('edit')}>{t('ports.edit')}</Button><Button kind="danger" onClick={() => setOpen('delete')}><Trash2 className="size-4" />{t('action.delete')}</Button></>}>
      <Section title={t('ports.core.about')}><Facts rows={[
        [t('ports.core.capacity'), `${speed(b.speedMbps * b.active) || '–'} (${b.active} × ${speed(b.speedMbps)})`], [t('ports.lag'), b.a.lagName ? <span key="l">{b.a.switch} {lag(b.a)}, {b.b.switch} {lag(b.b)}</span> : ''], [t('ports.subnet'), b.subnet && <CopyText key="s" value={b.subnet} />],
        ['BFD', b.kind === 'l3-lag' && (b.bfd ? t('ports.yes') : t('ports.no'))], [t('ports.core.stp'), b.kind === 'l2-lag' && (b.stp ? t('ports.yes') : t('ports.no'))], [t('ports.core.cost'), b.cost], [t('ports.core.preference'), b.preference], ['MTU', b.a.mtu],
      ]} /></Section>
      <Section title={t('ports.links')} action={<Button onClick={() => setOpen('add')}><Plus className="size-4" />{t('ports.addLink')}</Button>}>
        {drop.isError && <p role="alert" className="mb-3 text-bad">{error(drop.error)}</p>}
        <div className="-mx-5 -my-4"><Table label={t('ports.links')} columns={columns} rows={b.links} keep={['b', 'state', 'drop']} /></div>
      </Section>
      {b.links.length > 0 && <CoreTraffic id={b.id} a={b.a.switch} b={b.b.switch} links={b.links} />}
      {b.a.portId > 0 && <p className="text-muted"><PageLink to="/ports?view=core">{t('ports.core.seePorts')}</PageLink></p>}
      <Drawer open={open !== null} onClose={() => setOpen(null)} title={open === 'add' ? t('ports.addLink') : open === 'delete' ? t('ports.core.deleteTitle') : b.description}>
        {open === 'edit' && <Opened value={b}>{(b) => <EditCore value={b} onClose={() => setOpen(null)} onDone={done} />}</Opened>}
        {open === 'add' && <AddCore value={b} onClose={() => setOpen(null)} onDone={done} />}
        {open === 'delete' && <Sheet form={removal} error={remove.error} danger onClose={() => setOpen(null)} submit={t('action.confirmDelete')} busy={remove.isPending} onSubmit={() => remove.mutate()}><Problem error={remove.error} /><p>{t('ports.core.deleteHint', { count: b.links.length })}</p><p className="font-mono text-[13px]">{b.links.map((l) => `${b.a.switch} ${l.nameA}, ${b.b.switch} ${l.nameB}`).join('; ')}</p></Sheet>}
      </Drawer>
    </Frame>
  )
}

type Values = Pick<CoreLink, 'id' | 'enabled' | 'bfd' | 'subnet'>
const coreSettings = ({ id, enabled, bfd, subnet }: CoreLink): Values => ({ id, enabled, bfd, subnet })
function EditCore({ value: b, onClose, onDone }: { value: Bundle; onClose: () => void; onDone: (b: Bundle) => void }) {
  const { t, field } = useWords()
  const { speed } = useFormat()
  const [v, set] = useState({ description: b.description, graphTitle: b.graphTitle, enabled: b.enabled, bfd: b.bfd, stp: b.stp, cost: b.cost === null ? '' : String(b.cost), preference: b.preference === null ? '' : String(b.preference), subnet: b.subnet, speedMbps: b.speedMbps, duplex: b.duplex, autoneg: b.autoneg })
  const [links, setLinks] = useState(() => b.links.map(coreSettings))
  // Every link counts as a field of its own, named after its id.
  const each = (list: Values[]) => Object.fromEntries(list.map((l) => [`link.${l.id}`, l]))
  const save = useRecordSave<Bundle>({
    record: b, onSuccess: onDone, name: (x) => x.description, of: ({ links, ...rest }) => ({ ...rest, ...each(links.map(coreSettings)) }),
    send: (body, now) => api<Bundle>(`/core-bundles/${b.id}`, { method: 'PUT', body: { ...Object.fromEntries(Object.entries(body).filter(([k]) => !k.startsWith('link.'))), links: now!.links.map((l) => body[`link.${l.id}`] ?? coreSettings(l)) } }),
    label: (name) => {
      const l = b.links.find((x) => name === `link.${x.id}`)
      return l ? `${l.nameA} – ${l.nameB}` : name === 'bfd' ? 'BFD' : t(name === 'subnet' ? 'ports.subnet' : name === 'speedMbps' ? 'ports.core.linkSpeed' : ['description', 'duplex', 'autoneg'].includes(name) ? `ports.${name}` : `ports.core.${name}`)
    },
    show: (name, x) => {
      if (name === 'speedMbps') return speed(x as number)
      if (name === 'duplex') return t(`ports.${x as string}`)
      if (!name.startsWith('link.')) return undefined
      if (!x) return t('ports.core.linkGone')
      const l = x as Values
      return [t(l.enabled ? 'ports.core.on' : 'ports.core.off'), l.bfd && 'BFD', l.subnet].filter(Boolean).join(t('ports.comma'))
    },
  })
  const errors = fieldsOf(save.error)
  return (
    <Sheet form={save.form} error={save.error} onClose={onClose} submit={t('action.save')} busy={save.isPending} onSubmit={() => save.mutate({ ...v, kind: b.kind, cost: num(v.cost), preference: num(v.preference), ...each(links) })}>
      {save.notice}
      <Problem error={save.error} />
      <Field label={t('ports.description')} required value={v.description} onChange={(e) => set({ ...v, description: e.target.value })} error={field(errors.description)} />
      <Field label={t('ports.core.graphTitle')} value={v.graphTitle} onChange={(e) => set({ ...v, graphTitle: e.target.value })} error={field(errors.graphTitle)} />
      <Toggle label={t('ports.core.enabled')} hint={t('ports.core.enabledHint')} checked={v.enabled} onChange={(enabled) => set({ ...v, enabled })} />
      <SpeedSelect label={t('ports.core.linkSpeed')} value={v.speedMbps} onChange={(speedMbps) => set({ ...v, speedMbps })} error={field(errors.speedMbps)} />
      <div className="grid gap-4 sm:grid-cols-2"><Field label={t('ports.core.cost')} type="number" min={0} value={v.cost} onChange={(e) => set({ ...v, cost: e.target.value })} error={field(errors.cost)} /><Field label={t('ports.core.preference')} type="number" min={0} value={v.preference} onChange={(e) => set({ ...v, preference: e.target.value })} error={field(errors.preference)} /></div>
      <Toggle label={t('ports.autoneg')} checked={v.autoneg} onChange={(autoneg) => set({ ...v, autoneg })} />
      {b.kind === 'l3-lag' && <><Field label={t('ports.subnet')} required mono value={v.subnet} onChange={(e) => set({ ...v, subnet: e.target.value })} error={field(errors.subnet)} /><Toggle label="BFD" checked={v.bfd} onChange={(bfd) => set({ ...v, bfd })} /></>}
      {b.kind === 'l2-lag' && <Toggle label={t('ports.core.stp')} checked={v.stp} onChange={(stp) => set({ ...v, stp })} />}
      {links.map((l, i) => {
        const change = (part: Partial<typeof l>) => setLinks(links.map((x, n) => (n === i ? { ...x, ...part } : x)))
        return <fieldset key={l.id} className="space-y-3 rounded-lg border px-4 py-3"><legend className="px-1 font-mono text-[13px]">{b.links[i]?.nameA} – {b.links[i]?.nameB}</legend><Toggle label={t('ports.core.on')} checked={l.enabled} onChange={(enabled) => change({ enabled })} />{b.kind === 'ecmp' && <><Field label={t('ports.subnet')} required mono value={l.subnet} onChange={(e) => change({ subnet: e.target.value })} error={field(errors[`links.${i}.subnet`])} /><Toggle label="BFD" checked={l.bfd} onChange={(bfd) => change({ bfd })} /></>}</fieldset>
      })}
    </Sheet>
  )
}

function AddCore({ value: b, onClose, onDone }: { value: Bundle; onClose: () => void; onDone: (b: Bundle) => void }) {
  const { t, field } = useWords()
  const { speed } = useFormat()
  const form = useForm()
  const [l, set] = useState<Row>(row)
  const save = useMutation({ mutationFn: () => api<Bundle>(`/core-bundles/${b.id}/links`, { body: l }), onSuccess: (x) => { form.saved(b.description); onDone(x) } })
  const errors = fieldsOf(save.error)
  return (
    <Sheet form={form} error={save.error} changed={l.portA + l.portB > 0} onClose={onClose} submit={t('ports.addLink')} busy={save.isPending} onSubmit={() => save.mutate()}>
      <Problem error={save.error} />
      <div><h3 className="font-medium">{b.a.switch}</h3><PortStrip single use="core" switchId={b.a.switchId} picked={l.portA ? [l.portA] : []} onPick={(p) => set({ ...l, portA: p[0]?.id ?? 0 })} error={field(errors.portA)} /></div>
      <div><h3 className="font-medium">{b.b.switch}</h3><PortStrip single use="core" switchId={b.b.switchId} picked={l.portB ? [l.portB] : []} onPick={(p) => set({ ...l, portB: p[0]?.id ?? 0 })} error={field(errors.portB)} /></div>
      {b.kind === 'ecmp' && <><Field label={t('ports.subnet')} required mono placeholder="10.0.0.0/31" value={l.subnet} onChange={(e) => set({ ...l, subnet: e.target.value })} error={field(errors.subnet)} /><Toggle label="BFD" checked={l.bfd} onChange={(bfd) => set({ ...l, bfd })} /></>}
      <Toggle label={t('ports.core.on')} checked={l.enabled} onChange={(enabled) => set({ ...l, enabled })} />
      <p className="text-muted">{t('ports.core.addHint', { speed: speed(b.speedMbps) })}</p>
    </Sheet>
  )
}
