import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowRight, CircleCheck, CircleHelp, CircleX, Eye, Pencil, Plus, Trash2 } from 'lucide-react'
import { type ReactNode, useEffect, useId as useDomId, useRef, useState } from 'react'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useOnce } from '@/lib/once'
import { useSession } from '@/lib/session'
import { flatten, unflatten } from '@/pages/members/text'
import { SiteNotice } from '@/pages/notices/show'
import { PortLatency } from '@/pages/latency/parts'
import { CrossForm } from '@/pages/ports/cross'
import { type LinkValue, LinkExtras, PortStrip, ServiceFields, SpeedSelect, linkBody, linkValue, newService, serviceBody, suggest } from '@/pages/ports/forms'
import { type Holder, type MacStyle, type Options, type Port, type PortLink, type PortVlan, type SflowTarget, type Warning, fieldsOf, macStyles, portName, switchItems, useGo, useId, useMacStyle, useOptions, useSwitchPorts, useWords, vlanItems, writeMac } from '@/pages/ports/lib'
import { Handover } from '@/pages/ports/new'
import { Sessions } from '@/pages/ports/sessions'
import { CopyText, Facts, Holders, Problem, Section, Sheet, StateBadge, Toggle, Waiting, Warnings } from '@/pages/ports/parts'
import { StateCard } from '@/pages/ports/state'
import { PtrMark } from '@/pages/ptr/mark'
import { BgpSessions } from '@/pages/routing/sessions'
import { PortTraffic } from '@/pages/traffic/sections'
import { Button } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Open = { form: 'service'; vlan?: PortVlan } | { form: 'copy'; vlan: PortVlan } | { form: 'link'; link?: PortLink } | { form: 'cross'; link: PortLink } | { form: 'port' } | { form: 'sflow'; target?: SflowTarget } | { form: 'delete'; link?: PortLink }

/** Keeps the port as the server answers a change. */
function useKeep(id: number, done?: () => void) {
  const client = useQueryClient()
  return (port: Port) => {
    client.setQueryData(['ports', id], port)
    for (const key of [['ports', 'list'], ['ports', 'switch-ports'], ['ports', 'options'], ['vlans']]) void client.invalidateQueries({ queryKey: key })
    done?.()
  }
}
type Change = { path: string; method: string; body?: unknown }
/** Sends one change that does not replace anything. saved ends what counts as unsaved and says what was done, before the form goes. */
function useChange(id: number, done?: () => void, saved?: (c: Change) => void) {
  const keep = useKeep(id, done)
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ path, method, body }: Change) => api<Port>(`/ports/${id}${path}`, { method, body }), onSuccess: (port, c) => { saved?.(c); keep(port) },
    // What the page offers was withdrawn while it was open.
    onError: (e) => { if (e instanceof ApiError && e.code === 'macs_off') void client.invalidateQueries({ queryKey: ['ports', id] }) },
  })
}

export function PortPage() {
  const { t } = useWords()
  const { speed } = useFormat()
  const id = useId()
  const operator = useSession()?.role === 'operator'
  const port = useQuery({ queryKey: ['ports', id], queryFn: ({ signal }) => api<Port>(`/ports/${id}`, { signal }) })
  const [open, setOpen] = useState<Open | null>(null)
  const [style, setStyle] = useMacStyle()
  const p = port.data
  const back = { to: '/ports', label: t('ports.title') }
  if (!p) return <Page title={t('ports.one')} back={back}><Waiting of={port} /></Page>
  const names = portName(p)
  const close = () => setOpen(null)
  const edit = operator && !p.coreBundle
  const titles: Record<Open['form'], string> = {
    service: open?.form === 'service' && open.vlan ? open.vlan.vlan : t('ports.addVlan'), copy: t('ports.copyVlan'), link: open?.form === 'link' && open.link ? `${open.link.switch} ${open.link.name}` : t('ports.addLink'),
    cross: t('act.assign'), port: t('ports.portSettings'), sflow: t('ports.sflow.one'), delete: open?.form === 'delete' && open.link ? t('ports.removeLink') : t('ports.deletePort'),
  }
  const macs = p.vlans.some((v) => v.macs.length + v.learnedMacs.length > 0)
  const settle = (w: Warning) => (w.code === 'no_irr' ? { at: operator ? `/route-servers/irr?member=${p.memberId}` : '/route-servers/irr', label: t('ports.toIrr') } : undefined)
  return (
    <Page back={back} title={operator ? p.member : names || t('ports.one')} name={operator && names ? `${p.member}: ${names}` : undefined}
      intro={<span className="flex flex-wrap items-center gap-x-4 gap-y-1">{operator && names && <span className="font-mono text-[13px]">{names}</span>}<span>{speed(p.speedMbps)}</span>{p.description && <span>{p.description}</span>}{operator && p.asn && <span className="font-mono text-[13px]">AS{p.asn}</span>}{operator && <RecordLink kind="member" id={p.memberId} title={p.member}>{t('ports.toMember')}</RecordLink>}</span>}
      actions={edit && <><Button onClick={() => setOpen({ form: 'port' })}><Pencil className="size-4" />{t('ports.portSettings')}</Button><Button kind="danger" onClick={() => setOpen({ form: 'delete' })}><Trash2 className="size-4" />{t('ports.deletePort')}</Button></>}>
      {p.coreBundle && <Notice>{t('ports.isCore')}<Holders list={[p.coreBundle]} /></Notice>}
      <PathLine port={p} operator={operator} edit={edit} onOpen={setOpen} />
      <Warnings list={p.warnings} to={settle} />
      <StateCard port={p} operator={operator} />
      {!p.coreBundle && (
        <Section title={t('ports.services')} action={<span className="flex flex-wrap items-center gap-2">{macs && <MacStylePicker value={style} onChange={setStyle} />}{edit && <Button onClick={() => setOpen({ form: 'service' })}><Plus className="size-4" />{t('ports.addVlan')}</Button>}</span>}>
          {!operator && p.editMacs && p.vlans.length > 0 && <SiteNotice place="macs" className="mb-4" />}
          {p.vlans.length === 0 ? <p className="text-muted">{t('ports.noVlans')}</p> : <div className="divide-y divide-line">{p.vlans.map((v) => <Service key={v.id} port={p} vlan={v} operator={operator} style={style} onOpen={setOpen} />)}</div>}
        </Section>
      )}
      {!p.coreBundle && p.vlans.length > 0 && <BgpSessions member={p.memberId} port={p.id} />}
      <Section title={t('ports.links')} action={edit && <Button onClick={() => setOpen({ form: 'link' })}><Plus className="size-4" />{t('ports.addLink')}</Button>}>
        {p.links.length === 0 ? <p className="text-muted">{t('ports.warning.no_links')}</p> : <div className="divide-y divide-line">{p.links.map((l) => <LinkRow key={l.id} link={l} many={p.links.length > 1} edit={edit} onOpen={setOpen} />)}</div>}
      </Section>
      {!p.coreBundle && p.links.length > 0 && <PortTraffic id={p.id} links={p.links} vlans={p.vlans} />}
      {!p.coreBundle && p.vlans.length > 0 && <PortLatency id={p.id} />}
      <details className="rounded-xl border bg-surface">
        <summary className="cursor-pointer px-5 py-3 text-base font-semibold">{t('ports.advanced')}</summary>
        <div className="space-y-4 border-t px-5 py-4">
          <Facts rows={[
            [t('ports.framing'), p.tagged ? t('ports.tagged') : t('ports.untagged')], [t('ports.lag'), p.lag ? <span className="font-mono text-[13px]">{p.lagName}{p.lagNumber}</span> : t('ports.no')],
            [t('ports.lacpFast'), p.lag && (p.lacpFast ? t('ports.yes') : t('ports.no'))], ['MTU', p.mtu ?? t('ports.mtuDefault')],
          ]} />
          {(operator || p.sflowTargets.length > 0) && (
            <div className="space-y-2">
              <div className="flex items-center justify-between"><div><h3 className="font-medium">{t('ports.sflow.title')}</h3><p className="text-[13px] text-muted">{t('ports.sflow.intro')}</p></div>{edit && <Button onClick={() => setOpen({ form: 'sflow' })}><Plus className="size-4" />{t('ports.sflow.add')}</Button>}</div>
              {p.sflowTargets.map((s) => <p key={s.id} className="flex items-center justify-between gap-2"><CopyText value={s.ip.includes(':') ? `[${s.ip}]:${s.udpPort}` : `${s.ip}:${s.udpPort}`} />{edit && <Button kind="quiet" onClick={() => setOpen({ form: 'sflow', target: s })}>{t('ports.edit')}</Button>}</p>)}
            </div>
          )}
        </div>
      </details>
      <Drawer open={open !== null} onClose={close} title={open ? titles[open.form] : ''}>
        {open?.form === 'service' && <Opened value={p}>{(p) => <ServiceForm port={p} vlan={same(p.vlans, open.vlan)} onClose={close} />}</Opened>}
        {open?.form === 'copy' && <CopyForm port={p} vlan={open.vlan} onClose={close} />}
        {open?.form === 'cross' && <AssignCross port={p} link={open.link} onClose={close} />}
        {open?.form === 'link' && <Opened value={p}>{(p) => <LinkForm port={p} link={same(p.links, open.link)} onClose={close} />}</Opened>}
        {open?.form === 'port' && <Opened value={p}>{(p) => <PortForm port={p} onClose={close} />}</Opened>}
        {open?.form === 'sflow' && <Opened value={p}>{(p) => <SflowForm port={p} target={same(p.sflowTargets, open.target)} onClose={close} />}</Opened>}
        {open?.form === 'delete' && <DeleteForm port={p} link={open.link} onClose={close} />}
      </Drawer>
    </Page>
  )
}

/** A part of the port as this state of it has it. */
const same = <T extends { id: number }>(list: T[], part?: T) => (part && list.find((x) => x.id === part.id)) ?? part

/** Where the port runs, from the patch panel to the addresses. Each box leads to its record; one that is still empty offers to fill it. */
function PathLine({ port, operator, edit, onOpen }: { port: Port; operator: boolean; edit: boolean; onOpen: (o: Open) => void }) {
  const { t } = useWords()
  const { speed } = useFormat()
  const crosses = port.links.filter((l) => l.crossConnect)
  const node = (label: string, content: ReactNode, missing = false) => (
    <li className="flex min-w-0 flex-col gap-2 md:flex-1 md:flex-row md:items-stretch md:gap-3">
      <div className={cn('min-w-0 flex-1 rounded-lg border bg-surface px-3 py-2', missing && 'border-dashed text-muted')}><p className="text-[12px] text-muted">{label}</p><div className="break-words font-mono text-[13px]">{content}</div></div>
      <ArrowRight aria-hidden className="mx-auto size-4 shrink-0 rotate-90 self-center text-muted md:rotate-0" />
    </li>
  )
  const words = (text: string) => <span className="font-sans">{text}</span>
  /** What is missing, or for staff the way to add it. */
  const gap = (text: string, action: string, open: Open) => (edit ? <button type="button" onClick={() => onOpen(open)} className="cursor-pointer text-left font-sans text-brand hover:underline">{action}</button> : words(text))
  const place = (l: PortLink) => <span className="block"><RecordLink kind="switch_port" id={l.switchPortId} switchId={l.switchId ?? undefined} slug={l.name}>{l.switch} {l.name}</RecordLink><LinkUp link={l} /></span>
  const on = port.vlans.flatMap((v) => [v.ipv4, v.ipv6].filter((a) => a.enabled).map((a) => ({ vlan: v.vlanId, address: a.address })))
  const first = port.links[0]
  return (
    <nav aria-label={t('ports.path.title')}>
      <ol className="flex flex-col gap-2 md:flex-row md:gap-3 [&>li:last-child>svg]:hidden">
        {(operator || crosses.length > 0) && !port.coreBundle && node(t('ports.path.cross'), port.links.length === 0 ? words(t('ports.path.noCross')) : port.links.map((l) => (
          <span key={l.id} className="block">{port.links.length > 1 && l.name && <span className="block font-sans text-[12px] text-muted">{l.name}</span>}
            {l.crossConnect ? <><RecordLink kind="cross_connect" id={l.crossConnect.id}>{l.crossConnect.panel} {l.crossConnect.name}</RecordLink><span className="block font-sans text-[12px] text-muted">{t(`patch.state.${l.crossConnect.state}`)}</span></>
              : l.switchPortId ? gap(t('ports.path.noCross'), t('act.assign'), { form: 'cross', link: l }) : words(t('ports.path.noCross'))}</span>
        )), crosses.length === 0)}
        {node(t('ports.path.switch'), first ? port.links.map((l) => (l.name ? <span key={l.id}>{place(l)}</span> : <span key={l.id} className="block">{gap(t('ports.path.noSwitchPort'), t('ports.path.choosePort'), { form: 'link', link: l })}</span>)) : gap(t('ports.path.noSwitchPort'), t('ports.path.choosePort'), { form: 'link' }), port.links.every((l) => !l.name))}
        {node(port.lag ? t('ports.path.lag') : t('ports.speed'), <>{port.lag && <span className="block">{port.lagName}{port.lagNumber}</span>}{speed(port.speedMbps) || (first ? gap('–', t('ports.path.setSpeed'), { form: 'link', link: first }) : '–')}</>, port.speedMbps === 0)}
        {!port.coreBundle && node(t('ports.vlan'), port.vlans.length ? port.vlans.map((v) => <span key={v.id} className="block font-sans"><RecordLink kind="vlan" id={v.vlanId}>{t('ports.vlanName', { name: v.vlan, tag: v.tag })}</RecordLink></span>) : gap(t('ports.path.noVlan'), t('ports.addVlan'), { form: 'service' }), port.vlans.length === 0)}
        {!port.coreBundle && node(t('ports.path.addresses'), on.length > 0 ? on.map((a) => <RecordLink key={a.vlan + a.address} kind="address" id={a.vlan} vlanId={a.vlan} title={a.address} className="block break-all">{a.address}</RecordLink>) : port.vlans[0] ? gap(t('ports.path.noAddress'), t('ports.path.setAddresses'), { form: 'service', vlan: port.vlans[0] }) : words(t('ports.path.noAddress')), on.length === 0)}
      </ol>
    </nav>
  )
}

function LinkUp({ link }: { link: PortLink }) {
  const { t } = useWords()
  const { full } = useFormat()
  if (!link.name) return null
  const [Icon, tone, word] = link.up === null ? [CircleHelp, 'text-muted', t('ports.unknown')] as const : link.up ? [CircleCheck, 'text-good', t('ports.up')] as const : [CircleX, 'text-bad', t('ports.down')] as const
  return <span title={link.polledAt ? t('ports.seenAt', { time: full(link.polledAt) }) : undefined} className="flex items-center gap-1 font-sans text-[12px] text-muted"><Icon aria-hidden className={cn('size-3.5', tone)} />{word}</span>
}

function AssignCross({ port, link, onClose }: { port: Port; link: PortLink; onClose: () => void }) {
  const options = useOptions()
  const place = options.data?.switches.find((s) => s.id === link.switchId)
  return options.data ? <CrossForm port={port} link={link} facilityId={place?.facilityId ?? 0} onClose={onClose} onDone={onClose} /> : <div className="p-6"><Waiting of={options} /></div>
}

/** Equipment differs in how it writes MAC addresses. The label says what is chosen here: it is easily taken for an address of the port. */
export function MacStylePicker({ value, onChange }: { value: MacStyle; onChange: (s: MacStyle) => void }) {
  const { t } = useWords()
  return (
    <label className="flex h-9 min-w-0 items-center gap-1 rounded-lg border bg-surface pl-3"><span className="whitespace-nowrap text-muted">{t('ports.macStyle')}</span>
      <select value={value} onChange={(e) => onChange(e.target.value as MacStyle)} className="h-full min-w-0 cursor-pointer rounded-lg bg-surface px-2 font-mono text-[13px]">{macStyles.map((s) => <option key={s} value={s}>{writeMac('001122aabbcc', s)}</option>)}</select></label>
  )
}

function Service({ port, vlan: v, operator, style, onOpen }: { port: Port; vlan: PortVlan; operator: boolean; style: MacStyle; onOpen: (o: Open) => void }) {
  const { t, error, field } = useWords()
  const { near } = useFormat()
  const [mac, setMac] = useState('')
  const form = useForm({ stays: true }) // the chart below keeps its period in the address
  const change = useChange(port.id, () => setMac(''), (c) => { if (c.method === 'POST') form.saved(writeMac((c.body as { mac: string }).mac.replace(/[^0-9a-f]/gi, '').toLowerCase(), style), 'added') })
  // The button or field just used goes with its line, or when the limit is reached; the keyboard goes on from the heading then.
  const macs = useRef<HTMLHeadingElement>(null)
  useEffect(() => { if (change.isSuccess && document.activeElement === document.body) macs.current?.focus({ preventScroll: true }) }, [v.macs.length, change.isSuccess])
  const code = fieldsOf(change.error).mac
  const note = useDomId()
  const limited = !operator && v.macs.length >= port.maxMacs
  const least = !operator && port.editMacs && v.macs.length > 0 && v.macs.length <= port.minMacs
  const vendor = (name: string) => (name === 'local' ? t('ports.localMac') : name || t('ports.unknownVendor'))
  const strange = v.learnedMacs.filter((m) => !m.configured)
  const side = (name: string, family: 4 | 6, a: PortVlan['ipv4']) => (
    <div className="space-y-1">
      <h4 className="font-medium">{name}</h4>
      {!a.enabled ? <p className="text-muted">{t('ports.off')}</p> : (
        <Facts rows={[
          [t('ports.address'), <CopyText key="a" value={a.address} />], [t('ports.subnet'), a.subnet && <CopyText key="s" value={a.subnet} />], [t('ports.hostname'), a.hostname && <span key="h"><span className="break-all">{a.hostname}</span><PtrMark port={port.id} address={a.address} as={port.version} /></span>],
          [t('ports.md5'), a.hasMd5 ? <Secret key="m" port={port.id} vlan={v.id} family={family} /> : t('ports.md5None')], [t('ports.maxPrefixes'), a.maxPrefixes ?? ''],
        ]} />
      )}
    </div>
  )
  return (
    <article className="space-y-4 py-4 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold"><RecordLink kind="vlan" id={v.vlanId}>{v.vlan}</RecordLink> <span className="font-mono text-[13px] font-normal text-muted">VLAN {v.tag}</span></h3>
        {operator && <span className="flex gap-1"><Button kind="quiet" onClick={() => onOpen({ form: 'service', vlan: v })}><Pencil className="size-4" />{t('ports.edit')}</Button><Button kind="quiet" onClick={() => onOpen({ form: 'copy', vlan: v })}>{t('ports.copyVlan')}</Button></span>}
      </div>
      <div className="grid gap-4 md:grid-cols-2">{side('IPv4', 4, v.ipv4)}{side('IPv6', 6, v.ipv6)}</div>
      <Facts rows={[
        [t('ports.routeServers'), v.rsClient ? (v.irrFilter ? t('ports.rsFiltered') : t('ports.rsUnfiltered')) : t('ports.rsOff')],
        ['AS112', v.as112Client && t('ports.yes')], [t('ports.moreSpecifics'), v.allowMoreSpecifics && t('ports.yes')], [t('ports.multicast'), v.multicast && t('ports.yes')], [t('ports.busyHost'), v.busyHost && t('ports.yes')], [t('ports.staffNotes'), v.notes && <span key="n" className="whitespace-pre-wrap">{v.notes}</span>],
      ]} />
      <Sessions port={port} vlan={v} operator={operator} />
      <div className="space-y-2">
        <h4 ref={macs} tabIndex={-1} className="font-medium outline-none">{t('ports.macs')}</h4>
        {v.macs.length === 0 && <p className="text-muted">{t('ports.noMacs')}</p>}
        <ul className="space-y-1">{v.macs.map((m) => (
          <li key={m.id} className="flex flex-wrap items-center gap-x-3"><CopyText value={writeMac(m.mac, style)} /><span className="text-[13px] text-muted">{vendor(m.vendor)}{t('ports.comma')}{m.seen ? t('ports.macSeen') : t('ports.macUnseen')}</span>
            {port.editMacs && <Button kind="quiet" className="h-7 px-2" disabled={change.isPending || least} aria-describedby={least ? note : undefined} aria-label={t('ports.removeMac', { mac: writeMac(m.mac, style) })} onClick={() => change.mutate({ path: `/vlans/${v.id}/macs/${m.id}`, method: 'DELETE' })}>{t('ports.remove')}</Button>}</li>
        ))}</ul>
        {least && <p id={note} className="text-[13px] text-muted">{t(limited ? 'ports.macFixed' : 'ports.macMinimum', { count: port.minMacs })}</p>}
        {port.editMacs && (limited ? !least && <p className="text-[13px] text-muted">{t('ports.macLimit', { count: port.maxMacs })}</p> : (
          <Form form={form} error={change.error} className="flex items-start gap-2" onSubmit={() => change.mutate({ path: `/vlans/${v.id}/macs`, method: 'POST', body: { mac } })}>
            <Field className="w-64 min-w-0" label={t('ports.newMac')} mono value={mac} onChange={(e) => setMac(e.target.value)} placeholder="00:11:22:aa:bb:cc" error={field(code)} /><Button type="submit" className="mt-7 shrink-0 whitespace-nowrap" disabled={change.isPending}>{t('ports.addMac')}</Button>
          </Form>
        ))}
        {change.isError && (code ? <Problem error={operator ? change.error : null} /> : <Notice tone="bad">{error(change.error)}</Notice>)}
        {strange.length > 0 && (
          <Notice tone="warn"><p>{t('ports.strangeMacs')}</p><ul className="mt-1 space-y-1">{strange.map((m) => (
            <li key={m.mac} className="flex flex-wrap items-center gap-x-3"><CopyText value={writeMac(m.mac, style)} /><span className="text-[13px] text-muted">{vendor(m.vendor)}{t('ports.comma')}{t('ports.lastSeen', { time: near(m.lastSeen) })}</span>
              {port.editMacs && !limited && <Button kind="quiet" className="h-7 px-2" disabled={change.isPending} onClick={() => change.mutate({ path: `/vlans/${v.id}/macs`, method: 'POST', body: { mac: m.mac } })}>{t('ports.acceptMac')}</Button>}</li>
          ))}</ul></Notice>
        )}
      </div>
    </article>
  )
}

/** A stored key. It is fetched on demand, and hidden again after half a minute. */
function Secret({ port, vlan, family }: { port: number; vlan: number; family: 4 | 6 }) {
  const { t, error } = useWords()
  const role = useSession()?.role
  const show = useMutation({ mutationFn: () => api<{ md5: string }>(`/ports/${port}/vlans/${vlan}/reveal`, { body: { family } }), gcTime: 0 })
  const once = useOnce() // each look is written down
  const { reset } = show
  useEffect(() => { if (!show.data) return; const x = setTimeout(reset, 30_000); return () => clearTimeout(x) }, [show.data, reset])
  if (show.data) return <CopyText value={show.data.md5} />
  return <span className="inline-flex flex-wrap items-center gap-2"><span aria-label={t('ports.md5Hidden')}>••••••••</span>{role === 'viewer' ? <span className="text-[13px] text-muted">{t('ports.md5Managers')}</span> : <button type="button" className="inline-flex cursor-pointer items-center gap-1 text-brand hover:underline" disabled={show.isPending} onClick={() => once(() => show.mutate())}><Eye aria-hidden className="size-3.5" />{t('ports.md5Show')}</button>}{show.isError && <span role="alert" className="text-bad">{error(show.error)}</span>}</span>
}

function LinkRow({ link: l, many, edit, onOpen }: { link: PortLink; many: boolean; edit: boolean; onOpen: (o: Open) => void }) {
  const { t } = useWords()
  const { speed } = useFormat()
  return (
    <div className="flex flex-wrap items-start justify-between gap-3 py-3 first:pt-0 last:pb-0">
      <div className="min-w-0 space-y-1">
        <p className="flex flex-wrap items-center gap-x-4 gap-y-1">{l.name ? <RecordLink kind="switch_port" id={l.switchPortId} switchId={l.switchId ?? undefined} slug={l.name} className="font-mono font-medium">{l.switch} {l.name}</RecordLink> : <span className="font-medium">{t('ports.path.noSwitchPort')}</span>}{many && <StateBadge state={l.state} />}<LinkUp link={l} /></p>
        <p className="text-[13px] text-muted">{[l.facility, speed(l.speedMbps), l.rateLimitMbps && t('ports.limitedTo', { speed: speed(l.rateLimitMbps) }), l.duplex === 'half' && t('ports.half'), !l.autoneg && t('ports.noAutoneg')].filter(Boolean).join(t('ports.comma'))}</p>
        {l.fanout && <p className="text-[13px]">{t('ports.handedTo', { place: l.fanout })}</p>}
        {l.fanoutFor && <Holders list={[{ kind: 'port', id: l.fanoutFor, label: t('ports.servesPort') }]} />}
        {l.notes && <p className="whitespace-pre-wrap text-[13px] text-muted">{l.notes}</p>}
      </div>
      {edit && <span className="flex gap-1">{!l.fanoutFor && <Button kind="quiet" onClick={() => onOpen({ form: 'link', link: l })}><Pencil className="size-4" />{t('ports.edit')}</Button>}{many && <Button kind="quiet" onClick={() => onOpen({ form: 'delete', link: l })}>{t('ports.remove')}</Button>}</span>}
    </div>
  )
}

function ServiceForm({ port, vlan, onClose }: { port: Port; vlan?: PortVlan; onClose: () => void }) {
  const { t } = useWords()
  const options = useOptions()
  const [value, setValue] = useState(() => newService(vlan))
  const [sure, setSure] = useState(false)
  const words: Record<string, string> = { allowMoreSpecifics: 'moreSpecifics', as112Client: 'as112', notes: 'staffNotes' }
  const save = useRecordSave<Port>({
    record: vlan ? port : null,
    of: (p) => { const own = p.vlans.find((x) => x.id === vlan?.id); if (!own) return null; const { vlanId: _, ...v } = serviceBody(newService(own), false); return flatten(v) },
    secrets: ['ipv4.md5', 'ipv6.md5'], name: () => options.data?.vlans.find((v) => v.id === value.vlanId)?.name ?? '',
    send: (body) => api<Port>(`/ports/${port.id}/vlans${vlan ? `/${vlan.id}` : ''}`, { method: vlan ? 'PUT' : 'POST', body: vlan ? unflatten(body) : body }),
    onSuccess: useKeep(port.id, onClose),
    label: (name) => {
      const [head, key] = name.split('.')
      const family = head === 'ipv4' ? 'IPv4' : 'IPv6'
      return key === 'enabled' ? family : key ? `${family}${t('ports.comma')}${t(`ports.${key}`)}` : t(`ports.${words[name] ?? name}`)
    },
  })
  const remove = useChange(port.id, onClose, () => { save.form.reset(); say(t('ports.done.vlanOff', { name: vlan?.vlan })) })
  if (!options.data) return <div className="p-6"><Waiting of={options} /></div>
  const { vlanId, ...rest } = serviceBody(value, !vlan)
  return (
    <Sheet form={save.form} error={[save.error, remove.error]} onClose={onClose} submit={t('action.save')} busy={save.isPending} onSubmit={() => save.mutate(vlan ? flatten(rest) : { vlanId, ...rest })}
      extra={vlan && <Button kind="danger" disabled={remove.isPending} onClick={() => (sure ? remove.mutate({ path: `/vlans/${vlan.id}`, method: 'DELETE' }) : setSure(true))}>{sure ? t('ports.confirmTakeOff') : t('ports.takeOff')}</Button>}>
      {save.notice}
      <Problem error={save.error ?? remove.error} />
      {sure && vlan && <Notice tone="warn">{t('ports.takeOffHint', { count: vlan.macs.length })}</Notice>}
      <ServiceFields value={value} onChange={setValue} options={options.data} member={port.memberId} infrastructure={port.links.find((l) => l.infrastructureId)?.infrastructureId ?? undefined} errors={fieldsOf(save.error)} existing={vlan} />
    </Sheet>
  )
}

function CopyForm({ port, vlan, onClose }: { port: Port; vlan: PortVlan; onClose: () => void }) {
  const { t, field } = useWords()
  const options = useOptions()
  const [to, setTo] = useState(0)
  const [move, setMove] = useState(true)
  const [v4, setV4] = useState(vlan.ipv4.address)
  const [v6, setV6] = useState(vlan.ipv6.address)
  const form = useForm()
  const save = useChange(port.id, onClose, () => { form.reset(); say(t(move ? 'ports.done.vlanMoved' : 'ports.done.vlanCopied', { name: vlan.vlan, to: options.data?.vlans.find((o) => o.id === to)?.name })) })
  const errors = fieldsOf(save.error)
  const here = port.links.find((l) => l.infrastructureId)?.infrastructureId
  // Addresses stay when both VLANs share the subnet, as peering and quarantine often do.
  const pick = async (id: number) => {
    setTo(id)
    const x = options.data?.vlans.find((o) => o.id === id)
    if (!x) return
    const same4 = x.ipv4 === vlan.ipv4.subnet
    const same6 = x.ipv6 === vlan.ipv6.subnet
    const found = same4 && same6 ? null : await suggest(id, port.memberId).catch(() => null)
    if (vlan.ipv4.enabled) setV4(same4 ? vlan.ipv4.address : found?.ipv4 ?? '')
    if (vlan.ipv6.enabled) setV6(same6 ? vlan.ipv6.address : found?.ipv6 ?? '')
  }
  return (
    <Sheet form={form} error={save.error} onClose={onClose} submit={move ? t('ports.move') : t('ports.copyButton')} busy={save.isPending} onSubmit={() => save.mutate({ path: `/vlans/${vlan.id}/copy`, method: 'POST', body: { vlanId: to, move, ipv4: v4, ipv6: v6 } })}>
      <Problem error={save.error} />
      <p className="text-muted">{t('ports.copyHint')}</p>
      <Chooser label={t('ports.targetVlan')} required value={to || null} onChange={(id) => void pick(id ?? 0)} error={field(errors.vlanId)} items={vlanItems(options.data?.vlans.filter((x) => x.id !== vlan.vlanId && (!here || x.infrastructureId === here)) ?? [])} />
      {vlan.ipv4.enabled && <Field label="IPv4" mono value={v4} onChange={(e) => setV4(e.target.value)} error={field(errors['ipv4.address'])} />}
      {vlan.ipv6.enabled && <Field label="IPv6" mono value={v6} onChange={(e) => setV6(e.target.value)} error={field(errors['ipv6.address'])} />}
      <Toggle label={t('ports.moveLabel')} hint={t('ports.moveHint', { vlan: vlan.vlan })} checked={move} onChange={setMove} />
    </Sheet>
  )
}

function LinkForm({ port, link, onClose }: { port: Port; link?: PortLink; onClose: () => void }) {
  const options = useOptions()
  if (!options.data) return <div className="p-6"><Waiting of={options} /></div>
  return <LinkEditor {...{ port, link, onClose, options: options.data }} />
}
function LinkEditor({ port, link, onClose, options }: { port: Port; link?: PortLink; onClose: () => void; options: Options }) {
  const { t, field } = useWords()
  const { speed } = useFormat()
  const others = port.links.filter((l) => l.id !== link?.id)
  const [sw, setSwitch] = useState(link?.switchId ?? others[0]?.switchId ?? 0)
  const [moving, setMoving] = useState(!link)
  const [value, setValue] = useState<LinkValue>(() => (link ? linkValue(link) : { ...linkValue(), speedMbps: others[0]?.speedMbps ?? 0 }))
  const near = useSwitchPorts(moving ? sw : 0)
  const save = useRecordSave<Port>({
    record: link ? port : null,
    of: (p) => { const own = p.links.find((l) => l.id === link?.id); return own ? linkBody(linkValue(own)) : null },
    send: (body) => api<Port>(`/ports/${port.id}/links${link ? `/${link.id}` : ''}`, { method: link ? 'PUT' : 'POST', body }),
    onSuccess: useKeep(port.id, onClose),
    name: (p) => { const l = p.links.find((x) => x.switchPortId === value.switchPortId); return l ? `${l.switch} ${l.name}` : '' },
    label: (name) => t(name === 'switchPortId' ? 'ports.strip.one' : name === 'speedMbps' ? 'ports.speed' : name === 'rateLimitMbps' ? 'ports.rateLimit' : name === 'notes' ? 'ports.staffNotes' : name === 'fanoutSwitchPortId' ? 'ports.handover' : `ports.${name}`),
    show: (name, v, now) => {
      const known = [...now.links, ...port.links]
      const place = (l?: PortLink) => l && `${l.switch} ${l.name}`
      if (name === 'switchPortId') return place(known.find((l) => l.switchPortId === v)) ?? near.data?.find((x) => x.id === v)?.name
      if (name === 'fanoutSwitchPortId') return v ? known.find((l) => l.fanoutSwitchPortId === v)?.fanout ?? near.data?.find((x) => x.id === v)?.name : t('ports.handoverNone')
      if (name === 'speedMbps' || name === 'rateLimitMbps') return speed(v as number)
      return name === 'duplex' ? t(`ports.${v as string}`) : undefined
    },
  })
  const errors = fieldsOf(save.error)
  const taken = link?.fanoutSwitchPortId && !value.fanoutSwitchPortId ? link.id : 0 // the reseller loses its side of the handover
  const lost = useQuery({ queryKey: ['ports', port.id, 'removal', taken, 'handover'], queryFn: ({ signal }) => api<Removal>(`/ports/${port.id}/removal?link=${taken}&handover=1`, { signal }), enabled: taken > 0, staleTime: 0, gcTime: 0 })
  return (
    <Sheet form={save.form} error={save.error} changed={value.switchPortId !== (link?.switchPortId ?? 0)} onClose={onClose} submit={t('action.save')} busy={save.isPending || (taken > 0 && lost.isFetching)} onSubmit={() => save.mutate(linkBody(value))}>
      {save.notice}
      <Problem error={save.error} />
      {!link && port.links.length === 1 && !port.lag && <Notice>{t('ports.becomesLag')}</Notice>}
      {link && !moving ? <div className="flex items-center justify-between gap-3"><p className="font-mono">{link.name ? `${link.switch} ${link.name}` : t('ports.path.noSwitchPort')}</p><Button onClick={() => setMoving(true)}>{t('ports.moveLink')}</Button></div> : (
        <>
          {others.some((l) => l.switchId) ? <p className="text-muted">{t('ports.sameSwitch')}</p> : <Chooser label={t('ports.switch')} required items={switchItems(options, t, sw)} value={sw || null} onChange={(id) => { setSwitch(id ?? 0); setValue({ ...value, switchPortId: 0 }) }} error={!sw && errors.switchPortId ? t('ports.new.needsSwitch') : undefined} />}
          <PortStrip single switchId={sw} picked={value.switchPortId ? [value.switchPortId] : []} onPick={(list) => setValue({ ...value, switchPortId: list[0]?.id ?? 0, speedMbps: list[0]?.speedMbps ?? value.speedMbps })} error={errors.switchPortId === 'required' ? t('ports.new.needsPort') : field(errors.switchPortId)} />
        </>
      )}
      <SpeedSelect value={value.speedMbps} detected={link?.detectedMbps} onChange={(speedMbps) => setValue({ ...value, speedMbps })} error={field(errors.speedMbps)} />
      <LinkExtras value={value} onChange={setValue} errors={errors} />
      {(port.resold || value.fanoutSwitchPortId) && <Handover sw={sw} value={value.fanoutSwitchPortId} onChange={(fanoutSwitchPortId) => setValue({ ...value, fanoutSwitchPortId })} error={field(errors.fanoutSwitchPortId)} />}
      {taken > 0 && (lost.data ? <Notice tone="warn"><p className="mb-2 font-medium">{t('ports.gone.handover')}</p><Gone list={lost.data} /></Notice> : <Waiting of={lost} />)}
    </Sheet>
  )
}

function PortForm({ port, onClose }: { port: Port; onClose: () => void }) {
  const { t, field } = useWords()
  const [v, set] = useState({ description: port.description, tagged: port.tagged, mtu: port.mtu ? String(port.mtu) : '', lag: port.lag, lagName: port.lagName, lagNumber: port.lagNumber ? String(port.lagNumber) : '', lacpFast: port.lacpFast })
  const save = useRecordSave<Port>({
    record: port, send: (body) => api<Port>(`/ports/${port.id}`, { method: 'PUT', body }), onSuccess: useKeep(port.id, onClose), name: () => portName(port),
    label: (name) => (name === 'mtu' ? 'MTU' : t(`ports.${name}`)),
  })
  const errors = fieldsOf(save.error)
  const num = (s: string) => (s === '' ? null : Number(s))
  return (
    <Sheet form={save.form} error={save.error} onClose={onClose} submit={t('action.save')} busy={save.isPending} onSubmit={() => save.mutate({ ...v, mtu: num(v.mtu), lagNumber: num(v.lagNumber) })}>
      {save.notice}
      <Problem error={save.error} />
      <Field label={t('ports.description')} value={v.description} onChange={(e) => set({ ...v, description: e.target.value })} error={field(errors.description)} hint={t('ports.descriptionHint')} />
      <Toggle label={t('ports.tagged')} hint={t('ports.taggedHint')} checked={v.tagged} onChange={(tagged) => set({ ...v, tagged })} />
      <Field label="MTU" type="number" min={64} value={v.mtu} onChange={(e) => set({ ...v, mtu: e.target.value })} error={field(errors.mtu)} hint={t('ports.mtuHint')} />
      <Toggle label={t('ports.lag')} hint={t('ports.lagHint')} checked={v.lag} onChange={(lag) => set({ ...v, lag })} />
      {v.lag && <><div className="grid gap-4 sm:grid-cols-2"><Field label={t('ports.lagName')} mono value={v.lagName} onChange={(e) => set({ ...v, lagName: e.target.value })} error={field(errors.lagName)} hint={t('ports.lagNameHint')} /><Field label={t('ports.lagNumber')} type="number" min={1} value={v.lagNumber} onChange={(e) => set({ ...v, lagNumber: e.target.value })} error={field(errors.lagNumber)} hint={t('ports.lagNumberHint')} /></div><Toggle label={t('ports.lacpFast')} hint={t('ports.lacpFastHint')} checked={v.lacpFast} onChange={(lacpFast) => set({ ...v, lacpFast })} /></>}
    </Sheet>
  )
}

function SflowForm({ port, target, onClose }: { port: Port; target?: SflowTarget; onClose: () => void }) {
  const { t, field } = useWords()
  const [ip, setIp] = useState(target?.ip ?? '')
  const [udp, setUdp] = useState(String(target?.udpPort ?? 6343))
  const path = `/sflow-targets${target ? `/${target.id}` : ''}`
  const save = useRecordSave<Port>({
    record: target ? port : null, of: (p) => p.sflowTargets.find((x) => x.id === target?.id) ?? null,
    send: (body) => api<Port>(`/ports/${port.id}${path}`, { method: target ? 'PUT' : 'POST', body }), onSuccess: useKeep(port.id, onClose),
    label: (name) => t(name === 'ip' ? 'ports.sflow.ip' : 'ports.sflow.udp'), name: () => ip,
  })
  const remove = useChange(port.id, onClose, () => save.form.saved(target?.ip, 'deleted'))
  const errors = fieldsOf(save.error)
  return (
    <Sheet form={save.form} error={[save.error, remove.error]} onClose={onClose} submit={t('action.save')} busy={save.isPending} onSubmit={() => save.mutate({ ip, udpPort: Number(udp) })} extra={target && <Button kind="danger" disabled={save.isPending || remove.isPending} onClick={() => remove.mutate({ path, method: 'DELETE' })}>{t('action.delete')}</Button>}>
      {save.notice}
      <Problem error={save.error ?? remove.error} />
      <p className="text-muted">{t('ports.sflow.intro')}</p>
      <Field label={t('ports.sflow.ip')} required mono value={ip} onChange={(e) => setIp(e.target.value)} error={field(errors.ip)} />
      <Field label={t('ports.sflow.udp')} required type="number" min={1} max={65535} value={udp} onChange={(e) => setUdp(e.target.value)} error={field(errors.udpPort)} />
    </Sheet>
  )
}

type Removal = { ports: Holder[]; links: string[]; addresses: string[]; vlans: string[]; macs: number; learnedMacs: number; sflowTargets: number; related: Holder | null }
function Gone({ list: r }: { list: Removal }) {
  const { t } = useWords()
  return (
    <Facts rows={[
      [t('ports.gone.ports'), r.ports.length > 0 && r.ports.map((p) => <span key={p.id} className="block">{p.label}</span>)], [t('ports.gone.links'), r.links.length > 0 && <span key="l" className="font-mono text-[13px]">{r.links.join(', ')}</span>], [t('ports.gone.addresses'), r.addresses.length > 0 && <span key="a" className="break-all font-mono text-[13px]">{r.addresses.join(', ')}</span>],
      [t('ports.vlan'), r.vlans.join(', ')], [t('ports.macs'), r.macs || ''], [t('ports.sflow.title'), r.sflowTargets || ''],
    ]} />
  )
}
function DeleteForm({ port, link, onClose }: { port: Port; link?: PortLink; onClose: () => void }) {
  const { t, error } = useWords()
  const go = useGo()
  const form = useForm()
  const client = useQueryClient()
  const [related, setRelated] = useState(false)
  const plan = useQuery({ queryKey: ['ports', port.id, 'removal', link?.id, related], queryFn: ({ signal }) => api<Removal>(`/ports/${port.id}/removal?link=${link?.id ?? 0}&related=${related ? 1 : 0}`, { signal }), staleTime: 0, gcTime: 0 })
  const remove = useMutation({
    mutationFn: () => api<Port | undefined>(`/ports/${port.id}${link ? `/links/${link.id}` : ''}?related=${related ? 1 : 0}`, { method: 'DELETE' }),
    onSuccess: (left) => {
      form.saved(link ? `${link.switch} ${link.name}`.trim() : [port.member, portName(port)].filter(Boolean).join(': '), 'deleted')
      if (left) { client.setQueryData(['ports', port.id], left); onClose() } else { go('/ports'); client.removeQueries({ queryKey: ['ports', port.id] }) }
      for (const key of [['ports', 'list'], ['ports', 'switch-ports'], ['ports', 'options'], ['vlans']]) void client.invalidateQueries({ queryKey: key })
    },
  })
  const r = plan.data
  return (
    <Sheet form={form} error={remove.error} danger onClose={onClose} submit={link ? t('ports.removeLink') : t('ports.deletePort')} busy={!r || remove.isPending} onSubmit={() => remove.mutate()}>
      {remove.isError && <Problem error={remove.error} />}
      {plan.isError ? <Notice tone="bad">{plan.error instanceof ApiError ? error(plan.error) : t('error.internal')}</Notice> : !r ? <Waiting of={plan} /> : (
        <>
          <p>{t('ports.gone.intro')}</p>
          <Gone list={r} />
          {r.related && <Toggle label={t('ports.gone.related', { name: r.related.label })} hint={t('ports.gone.relatedHint')} checked={related} onChange={setRelated} />}
        </>
      )}
    </Sheet>
  )
}
