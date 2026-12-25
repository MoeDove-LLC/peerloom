import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useFresh } from '@/lib/fresh'
import { useFormat } from '@/lib/format'
import { type Cross, CrossChooser, LetterLink } from '@/pages/ports/cross'
import { type LinkValue, LinkExtras, PortStrip, type Service, ServiceFields, type Side, SpeedSelect, linkBody, linkValue, newService, serviceBody, suggest } from '@/pages/ports/forms'
import { type Effect, type Options, type Port, type PortState, type SwitchPort, fieldsOf, switchItems, useGo, useOptions, usePageState, useSwitchPorts, useWords } from '@/pages/ports/lib'
import { Facts, Problem, Section, Select, StateBadge, Toggle, Waiting, Warnings, reveal } from '@/pages/ports/parts'
import { Effects } from '@/pages/ports/state'
import { Button, buttonClass } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Chooser, memberItems } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Result = { port: Port; effects: Effect[] }
type Start = { member?: number; switch?: number; switchPort?: number }

export function NewPortPage() {
  const { t } = useWords()
  const options = useOptions()
  const [start] = usePageState<Start>()
  const o = useFresh(options)
  // What has to exist first, with the way there.
  const lacks = o && (o.switches.length === 0 ? ['/network/switches/new', 'network.switches.add'] : o.vlans.length === 0 ? ['/network/vlans#new', 'ports.vlans.add'] : o.members.length === 0 ? ['/members/new', 'members.add'] : null)
  return (
    <Page title={t('ports.add')} intro={t('ports.new.intro')} back={{ to: '/ports', label: t('ports.title') }}>
      {!o ? <Waiting of={options} />
        : lacks ? <section className="rounded-xl border bg-surface"><Empty title={t('ports.new.notReady')} hint={t('ports.emptyFirst')} action={<PageLink to={lacks[0]!} className={buttonClass('primary')}>{t(lacks[1]!)}</PageLink>} /></section>
        : <NewPort key={JSON.stringify(start)} options={o} start={start} />}
    </Page>
  )
}

function NewPort({ options, start }: { options: Options; start: Start }) {
  const { t, field } = useWords()
  const { speed } = useFormat()
  const go = useGo()
  const client = useQueryClient()
  const form = useForm()
  const [member, setMember] = useState(start.member ?? 0)
  const active = options.switches.filter((s) => s.active)
  const [sw, setSwitch] = useState(start.switch ?? (active.length === 1 ? active[0]!.id : 0))
  const [links, setLinks] = useState<LinkValue[]>([])
  const [crosses, setCrosses] = useState<Record<number, Cross | null>>({}) // by switch port
  const [services, setServices] = useState<Service[]>([newService()])
  const [tagged, setTagged] = useState(false)
  const [lag, setLag] = useState(true)
  const [lacpFast, setLacpFast] = useState(false)
  const [description, setDescription] = useState('')
  const [chosen, setState] = useState<PortState | null>(null)
  const ports = useSwitchPorts(sw)
  const who = options.members.find((m) => m.id === member)
  const at = options.switches.find((s) => s.id === sw)
  const infrastructure = at?.infrastructureId
  const portOf = (id: number) => ports.data?.find((p) => p.id === id)
  /** A panel port that is wired to the switch port already is taken unless somebody declines. */
  const crossOf = (id: number): Cross | null => { const p = portOf(id); return crosses[id] !== undefined ? crosses[id]! : p?.crossConnectState === 'prewired' && p.crossConnectId ? { patchPortId: p.crossConnectId, partnerId: null } : null }
  const used = services.filter((s) => s.vlanId > 0)
  const vlansUsed = options.vlans.filter((v) => used.some((s) => s.vlanId === v.id))
  const crossed = links.flatMap((l) => { const c = crossOf(l.switchPortId); return c ? [{ for: l.switchPortId, ports: [c.patchPortId, c.partnerId ?? 0] }] : [] })
  /** Whether a cable in use is known to end at the switch port. */
  const recorded = (id: number) => { const p = portOf(id); return !!p?.crossConnect && p.crossConnectState !== 'prewired' }
  const waits = links.some((l) => crossOf(l.switchPortId))
  // The cable comes first. Without one, a port is tested first where a quarantine collector exists.
  const state = chosen ?? (!waits && vlansUsed.some((v) => v.quarantine) ? 'quarantine' : 'awaitingxconnect')
  const body = {
    memberId: member, state, description, tagged, lag: links.length > 1 && lag, lacpFast: links.length > 1 && lag && lacpFast,
    links: links.map((l) => { const cross = crossOf(l.switchPortId); return { ...linkBody(l), ...(cross ? { crossConnect: cross } : {}) } }), vlans: used.map((s) => serviceBody(s, true)),
  }
  const now = JSON.stringify(body)
  // What was free a moment ago may be somebody else's now, and the choices have to show it.
  const onError = () => { for (const queryKey of [['ports', 'switch-ports'], ['patch', 'free']]) void client.invalidateQueries({ queryKey }) }
  const plan = useMutation({ mutationFn: (json: string) => api<Result>('/ports/plan', { body: JSON.parse(json) }), onError })
  const create = useMutation({
    mutationFn: () => api<Result>('/ports', { body }),
    onError,
    onSuccess: ({ port }) => {
      form.saved([port.member, port.links.map((l) => `${l.switch} ${l.name}`).join(', ')].filter(Boolean).join(': '), 'added')
      for (const key of ['ports', 'vlans', 'patch', 'network']) void client.invalidateQueries({ queryKey: [key] })
      go(`/ports/${port.id}`)
    },
  })
  const failure = create.error ?? plan.error
  // Of several VLANs none may stay open: it would be left out without a word.
  const [gap, setGap] = useState<object | null>(null)
  const errors = gap ? { 'vlans.-1.vlanId': 'required' } as Record<string, string> : fieldsOf(failure)
  // The reviewed result holds only for exactly what was reviewed, and not after it was refused.
  const reviewed = plan.data && plan.variables === now && !create.isError ? plan.data : null
  const pick = (list: SwitchPort[]) => setLinks(list.map((p) => links.find((l) => l.switchPortId === p.id) ?? { ...linkValue(), switchPortId: p.id, speedMbps: p.speedMbps ?? links[0]?.speedMbps ?? 0 }))
  const preset = useRef(start.switchPort ?? 0)
  useEffect(() => {
    const p = ports.data?.find((x) => x.id === preset.current && x.available)
    if (p) { preset.current = 0; setLinks([{ ...linkValue(), switchPortId: p.id, speedMbps: p.speedMbps ?? 0 }]) }
  }, [ports.data])
  const strip = errors.links ? t('ports.new.needsPort') : field(Object.entries(errors).find(([k]) => /^links\.\d+\.switchPortId$/.test(k))?.[1])
  // Suggested host names carry the member's name, so they follow it. Names somebody typed stay.
  const latest = useRef(member)
  const named = useRef(member) // whose names are in the form
  const changeMember = async (id: number) => {
    setMember(id)
    latest.current = id
    if (!used[0]) { named.current = id; return }
    const [old, now] = await Promise.all([named.current, id].map((m) => suggest(used[0]!.vlanId, m).catch(() => null)))
    if (!old || !now || latest.current !== id) return
    named.current = id
    const half = (a: Side): Side => (a.hostname === old.hostname ? { ...a, hostname: now.hostname } : a)
    setServices((all) => all.map((s) => (s.vlanId ? { ...s, ipv4: half(s.ipv4), ipv6: half(s.ipv6) } : s)))
  }
  const moveTo = (id: number) => {
    setSwitch(id)
    setLinks([])
    const next = options.switches.find((s) => s.id === id)?.infrastructureId
    if (used.some((s) => options.vlans.find((v) => v.id === s.vlanId)?.infrastructureId !== next)) setServices([newService()])
  }
  return (
    <Form form={form} error={[gap, failure]} changed={links.some((l) => l.switchPortId !== start.switchPort)} onSubmit={() => { const open = used.length < services.length && services.length > 1; setGap(open ? {} : null); create.reset(); if (open) plan.reset(); else if (reviewed) create.mutate(); else plan.mutate(now) }} className="grid grid-cols-[minmax(0,1fr)] items-start gap-5 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div className="space-y-5">
        <Section title={t('ports.new.where')} hint={t('ports.new.whereHint')}>
          <div className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <Chooser label={t('ports.member')} required items={memberItems(options.members)} value={member || null} onChange={(v) => void changeMember(v ?? 0)} error={field(errors.memberId)} />
              <Chooser label={t('ports.switch')} required items={switchItems(options, t, sw)} value={sw || null} onChange={(v) => moveTo(v ?? 0)} error={sw ? undefined : strip && t('ports.new.needsSwitch')} />
            </div>
            <PortStrip switchId={sw} picked={links.map((l) => l.switchPortId)} onPick={pick} error={strip} />
            {links.map((l, i) => {
              const p = portOf(l.switchPortId)
              const change = (v: LinkValue) => setLinks(links.map((x, n) => (n === i ? v : x)))
              return (
                <div key={l.switchPortId} className="rounded-lg border px-4 py-3">
                  <div className="grid items-start gap-4 sm:grid-cols-[1fr_12rem]">
                    <p><span className="font-mono font-medium">{p?.name}</span><span className="block text-[13px] text-muted">{[p?.optic, p?.alias].filter(Boolean).join(t('ports.comma')) || t('ports.new.noDetails')}</span></p>
                    <SpeedSelect value={l.speedMbps} detected={p?.speedMbps} onChange={(speedMbps) => change({ ...l, speedMbps })} error={field(errors[`links.${i}.speedMbps`])} />
                  </div>
                  <details className="mt-2"><summary className="cursor-pointer text-brand">{t('ports.moreOptions')}</summary><div className="mt-3 space-y-4"><LinkExtras value={l} onChange={change} errors={errors} at={`links.${i}.`} />{who?.resold && <Handover sw={sw} value={l.fanoutSwitchPortId} onChange={(id) => change({ ...l, fanoutSwitchPortId: id })} error={field(errors[`links.${i}.fanoutSwitchPortId`])} />}</div></details>
                </div>
              )
            })}
            {links.length > 1 && <div className="space-y-3"><Toggle label={t('ports.lag')} hint={t('ports.lagHint')} checked={lag} onChange={setLag} />{lag && <Toggle label={t('ports.lacpFast')} hint={t('ports.lacpFastHint')} checked={lacpFast} onChange={setLacpFast} />}{errors.lagNumber && <Notice tone="bad">{field(errors.lagNumber)} <PageLink to="/ports/settings" target="_blank">{t('ports.settings.title')}</PageLink></Notice>}</div>}
          </div>
        </Section>
        <Section title={t('ports.new.service')} hint={t('ports.new.serviceHint')}>
          <div className="space-y-5">
            {services.map((s, i) => (
              <div key={i} className="space-y-3">
                {services.length > 1 && <div className="flex items-center justify-between"><h3 className="font-medium">{options.vlans.find((v) => v.id === s.vlanId)?.name ?? t('ports.new.vlanNumber', { count: i + 1 })}</h3><Button kind="quiet" onClick={() => setServices(services.filter((_, n) => n !== i))}><Trash2 className="size-4" />{t('ports.remove')}</Button></div>}
                <ServiceFields value={s} onChange={(change) => setServices((now) => now.map((x, n) => (n === i ? change(x) : x)))} options={options} member={member} infrastructure={infrastructure} errors={errors} at={`vlans.${used.indexOf(s)}.`} optional={services.length === 1} />
              </div>
            ))}
            <div className="flex flex-wrap items-center gap-4"><Button onClick={() => { setServices([...services, newService()]); setTagged(true) }}><Plus className="size-4" />{t('ports.addVlan')}</Button><Toggle label={t('ports.tagged')} hint={t('ports.taggedHint')} checked={tagged} onChange={setTagged} /></div>
          </div>
        </Section>
        <Section title={t('ports.path.cross')} hint={t('ports.new.crossHint')}>
          {links.length === 0 || !at ? <p className="text-muted">{t('ports.new.crossFirst')}</p> : (
            <div className="space-y-5">{links.map((l, i) => {
              const p = portOf(l.switchPortId)
              const wired = p?.crossConnectState === 'prewired'
              return (
                <div key={l.switchPortId} className="space-y-2">
                  {links.length > 1 && <h3 className="font-mono text-[13px] font-medium">{p?.name}</h3>}
                  {!p?.crossConnect ? <CrossChooser facilityId={at.facilityId} facility={at.facility} later={t('ports.cross.later')} value={crossOf(l.switchPortId)} taken={crossed.flatMap((x) => (x.for === l.switchPortId ? [] : x.ports))} onChange={(c) => setCrosses((old) => ({ ...old, [l.switchPortId]: c }))} errors={errors} at={`links.${i}.crossConnect.`} />
                    : wired ? <Toggle label={t('ports.cross.wired', { place: p.crossConnect })} hint={t('ports.cross.wiredHint')} checked={crossOf(l.switchPortId) !== null} onChange={(on) => setCrosses({ ...crosses, [l.switchPortId]: on ? { patchPortId: p.crossConnectId!, partnerId: null } : null })} />
                    : <p>{t('ports.crossAt', { place: p.crossConnect })}{p.crossConnectFor && who && p.crossConnectFor !== who.name && <span className="block text-[13px] text-warn">{t('ports.new.crossOther', { name: p.crossConnectFor })}</span>}</p>}
                  {wired && errors[`links.${i}.crossConnect.patchPortId`] && <p data-invalid tabIndex={-1} className="text-[13px] text-bad">{field(errors[`links.${i}.crossConnect.patchPortId`])}</p>}
                </div>
              )
            })}</div>
          )}
        </Section>
        <Section title={t('ports.new.start')}>
          <div className="space-y-4">
            <Radios label={t('ports.new.startAs')} value={state} onChange={(v) => setState(v as PortState)} options={(['awaitingxconnect', 'quarantine', 'connected', 'notconnected'] as const).map((v) => ({ value: v, label: <StateBadge state={v} wrap />, hint: t(`ports.startHint.${v}`) }))} />
            <Field label={t('ports.description')} value={description} onChange={(e) => setDescription(e.target.value)} error={field(errors.description)} hint={t('ports.descriptionHint')} />
          </div>
        </Section>
      </div>
      {/* The button stays in view, however long the review is. */}
      <aside className="flex flex-col rounded-xl border bg-surface lg:sticky lg:top-6 lg:max-h-[calc(100dvh-3rem)]"><div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
        <h2 className="text-base font-semibold">{t('ports.new.summary')}</h2>
        <Facts rows={[
          [t('ports.member'), who?.name ?? '–'], [t('ports.switchPort'), links.length ? <span className="break-words font-mono text-[13px]">{at?.name} {links.map((l) => portOf(l.switchPortId)?.name).join(', ')}</span> : '–'],
          [t('ports.speed'), speed(links.reduce((n, l) => n + l.speedMbps, 0)) || '–'],
          [t('ports.vlan'), used.length ? used.map((s) => <span key={s.vlanId} className="block">{options.vlans.find((v) => v.id === s.vlanId)?.name}{[s.ipv4, s.ipv6].map((a, i) => a.enabled && a.address && <span key={i} className="block break-all font-mono text-[12px] text-muted">{a.address}</span>)}</span>) : '–'],
          [t('ports.path.cross'), links.length > 0 && t(crossed.length === links.length ? 'ports.new.crossChosen' : links.every((l) => crossOf(l.switchPortId) || recorded(l.switchPortId)) ? 'ports.new.crossThere' : 'ports.new.crossLater')],
          [t('ports.stateLabel'), <StateBadge key="s" state={state} wrap />],
        ]} />
        {!reviewed && who && !who.hasIrr && used.some((s) => s.rsClient && s.irrFilter) && <Notice tone="warn">{t('ports.new.noIrr')} <PageLink to={`/route-servers/irr?member=${member}`} target="_blank">{t('ports.toIrr')}</PageLink></Notice>}
        <Problem error={failure} />
        {reviewed && <div ref={reveal} role="status" className="space-y-3 border-t pt-3"><h3 className="font-medium">{t('ports.new.willHappen')}</h3><Warnings list={reviewed.port.warnings} />{reviewed.port.lag && <p>{t('ports.new.bundle')} <span className="font-mono text-[13px]">{reviewed.port.lagName}{reviewed.port.lagNumber}</span></p>}{reviewed.port.links.some((l) => l.crossConnect?.state === 'awaiting_xconnect') && <p>{t('ports.new.letter', { member: reviewed.port.member })} <LetterLink /></p>}<Effects list={reviewed.effects} /></div>}
      </div>
      <footer className="space-y-2 border-t px-5 py-4">
        <Button type="submit" kind="primary" className="w-full" disabled={plan.isPending || create.isPending}>{reviewed ? t('ports.new.create') : t('ports.new.review')}</Button>
        <p className="text-[13px] text-muted">{reviewed ? t('ports.new.createHint') : t('ports.new.reviewHint')}</p>
      </footer></aside>
    </Form>
  )
}

/** The switch port on which a reseller takes over a resold member's traffic. */
export function Handover({ sw, value, onChange, error }: { sw: number; value: number | null; onChange: (id: number | null) => void; error?: string }) {
  const { t } = useWords()
  const ports = useSwitchPorts(sw, 'fanout')
  return (
    <Select label={t('ports.handover')} hint={t('ports.handoverHint')} value={value ?? ''} onChange={(e) => onChange(Number(e.target.value) || null)} error={error}>
      <option value="">{t('ports.handoverNone')}</option>
      {ports.data?.filter((p) => p.available || p.id === value).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
    </Select>
  )
}
