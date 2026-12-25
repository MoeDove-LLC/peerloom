import { Wand2 } from 'lucide-react'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { type Options, type PortAddress, type PortLink, type PortVlan, type SwitchPort, speeds, useSwitchPorts, useWords, vlanItems } from '@/pages/ports/lib'
import { Area, Select, Toggle, Waiting } from '@/pages/ports/parts'
import { Button } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { PageLink } from '@/ui/link'

export type Side = { enabled: boolean; address: string; hostname: string; md5?: string; maxPrefixes: string; ping: boolean; monitorBgp: boolean }
export type Service = {
  vlanId: number; ipv4: Side; ipv6: Side; rsClient: boolean; irrFilter: boolean; allowMoreSpecifics: boolean; as112Client: boolean; multicast: boolean; busyHost: boolean; notes: string; macs: string
}
const side = (a?: PortAddress): Side => ({ enabled: a?.enabled ?? false, address: a?.address ?? '', hostname: a?.hostname ?? '', maxPrefixes: a?.maxPrefixes ? String(a.maxPrefixes) : '', ping: a?.ping ?? true, monitorBgp: a?.monitorBgp ?? true })
export const newService = (v?: PortVlan): Service => ({
  vlanId: v?.vlanId ?? 0, ipv4: side(v?.ipv4), ipv6: side(v?.ipv6), rsClient: v?.rsClient ?? false, irrFilter: v?.irrFilter ?? true, allowMoreSpecifics: v?.allowMoreSpecifics ?? false,
  as112Client: v?.as112Client ?? false, multicast: v?.multicast ?? false, busyHost: v?.busyHost ?? false, notes: v?.notes ?? '', macs: '',
})
/** What the server expects. MAC addresses of an existing VLAN have their own requests. */
export function serviceBody({ macs, ...s }: Service, withMacs: boolean) {
  const half = ({ maxPrefixes, ...a }: Side) => ({ ...a, maxPrefixes: maxPrefixes === '' ? null : Number(maxPrefixes) })
  return { ...s, ipv4: half(s.ipv4), ipv6: half(s.ipv6), ...(withMacs ? { macs: macs.split(/[\s,;]+/).filter(Boolean) } : {}) }
}

type Suggestion = { ipv4: string; ipv6: string; matching: boolean; hostname: string }
export const suggest = (vlan: number, member: number) => api<Suggestion>(`/ports/suggest?vlan=${vlan}&member=${member}`)

/** Fills in the next free addresses, matching ones first. */
export function fillService(s: Service, v: Options['vlans'][number], found: Suggestion): Service {
  return {
    ...s, vlanId: v.id, rsClient: v.routeServer, as112Client: v.as112,
    ipv4: { ...s.ipv4, enabled: !v.private && v.ipv4 !== '' && found.ipv4 !== '', address: v.private ? '' : found.ipv4, hostname: found.hostname },
    ipv6: { ...s.ipv6, enabled: !v.private && v.ipv6 !== '' && found.ipv6 !== '', address: v.private ? '' : found.ipv6, hostname: found.hostname },
  }
}

export function ServiceFields({ value, onChange, options, member, infrastructure, errors, at = '', existing, optional }: {
  value: Service; onChange: (change: (now: Service) => Service) => void; options: Options; member: number; infrastructure?: number; errors: Record<string, string>; at?: string; existing?: PortVlan
  /** The port can do without this VLAN for now. */
  optional?: boolean
}) {
  const { t, field } = useWords()
  const [note, setNote] = useState<{ text: string; lacks?: string } | null>(null)
  const vlans = options.vlans.filter((v) => !infrastructure || v.infrastructureId === infrastructure)
  const vlan = options.vlans.find((v) => v.id === value.vlanId)
  const err = (name: string) => field(errors[at + name])
  const set = (part: Partial<Service>) => onChange((now) => ({ ...now, ...part }))
  const latest = useRef(0)
  const pick = async (id: number) => {
    const v = options.vlans.find((x) => x.id === id)
    latest.current = id
    setNote(null)
    set({ vlanId: v ? id : 0 })
    if (!v) return
    const found = await suggest(id, member).catch(() => null)
    if (latest.current !== id) return // another VLAN was chosen in the meantime
    if (!found) return setNote({ text: t('ports.suggest.failed') })
    onChange((now) => fillService(now, v, found))
    if (v.private) return setNote(null)
    const lacks = [v.ipv4 && !found.ipv4 && 'IPv4', v.ipv6 && !found.ipv6 && 'IPv6'].filter(Boolean).join(', ')
    setNote({ text: lacks ? t('ports.suggest.none', { family: lacks }) : t(found.matching ? 'ports.suggest.matching' : 'ports.suggest.apart'), lacks })
  }
  // There is often one VLAN only. Whoever empties the field again is not overruled, nor what somebody typed.
  const only = optional && !existing && vlans.length === 1 ? vlans[0]!.id : 0
  const offer = useRef(pick)
  offer.current = pick
  useEffect(() => { if (only && !value.vlanId) void offer.current(only) }, [only]) // once for each infrastructure
  // The server names a wrong MAC address by its place in the list; people look for the address itself.
  const typed = value.macs.split(/[\s,;]+/).filter(Boolean)
  const macError = Object.entries(errors).filter(([k]) => k.startsWith(`${at}macs.`)).map(([k, code]) => `${typed[Number(k.slice(at.length + 5))] ?? ''}${t('ports.colon')}${field(code)}`).join(t('ports.comma'))
  const half = (key: 'ipv4' | 'ipv6', name: string) => {
    const s = value[key]
    const up = (part: Partial<Side>) => set({ [key]: { ...s, ...part } } as Partial<Service>)
    return (
      <fieldset className="space-y-3 rounded-lg border px-4 py-3">
        <legend className="px-1"><label className="flex items-center gap-2 font-medium"><input type="checkbox" className="size-4 accent-brand" checked={s.enabled} onChange={(e) => up({ enabled: e.target.checked })} />{name}</label></legend>
        <Field label={t('ports.address')} mono value={s.address} onChange={(e) => up({ address: e.target.value })} error={err(`${key}.address`)} hint={vlan?.[key] ? t('ports.inSubnet', { subnet: vlan[key] }) : undefined} required={s.enabled} />
        <Field label={t('ports.hostname')} value={s.hostname} onChange={(e) => up({ hostname: e.target.value })} error={err(`${key}.hostname`)} />
        <details open={Boolean(errors[`${at}${key}.md5`] || errors[`${at}${key}.maxPrefixes`]) || undefined}>
          <summary className="cursor-pointer text-brand">{t('ports.sessionOptions')}</summary>
          <div className="mt-3 space-y-3">
            <Field label={t('ports.maxPrefixes')} type="number" min={1} value={s.maxPrefixes} onChange={(e) => up({ maxPrefixes: e.target.value })} error={err(`${key}.maxPrefixes`)} hint={t('ports.maxPrefixesHint')} />
            <Field label={t('ports.md5')} mono autoComplete="off" value={s.md5 ?? ''} placeholder={existing?.[key].hasMd5 && s.md5 === undefined ? t('ports.md5Kept') : ''} onChange={(e) => up({ md5: e.target.value })} error={err(`${key}.md5`)} hint={<><button type="button" className="cursor-pointer text-brand hover:underline" onClick={() => up({ md5: randomKey() })}>{t('ports.generate')}</button>{existing?.[key].hasMd5 && <span className="block">{t('ports.md5EditHint')}</span>}</>} />
            {existing?.[key].hasMd5 && <Toggle label={t('ports.md5Remove')} checked={s.md5 === ''} onChange={(on) => up({ md5: on ? '' : undefined })} />}
            <Toggle label={t('ports.ping')} checked={s.ping} onChange={(ping) => up({ ping })} />
            <Toggle label={t('ports.monitorBgp')} checked={s.monitorBgp} onChange={(monitorBgp) => up({ monitorBgp })} />
          </div>
        </details>
      </fieldset>
    )
  }
  return (
    <div className="space-y-4">
      {!existing && (
        <div className="flex flex-wrap items-start gap-2">
          <Chooser className="min-w-48 flex-1" label={t('ports.vlan')} required={!optional} items={vlanItems(vlans)} value={value.vlanId || null} onChange={(id) => void pick(id ?? 0)} error={err('vlanId')} />
          {vlan && !vlan.private && <Button className="mt-7" onClick={() => void pick(value.vlanId)}><Wand2 className="size-4" />{t('ports.suggest.again')}</Button>}
        </div>
      )}
      {note && <p role="status" className={cn('text-[13px]', note.lacks ? 'text-warn' : 'text-muted')}>{note.text}{note.lacks && <> <PageLink to={`/network/vlans/${value.vlanId}`} target="_blank">{t('ports.suggest.toPool')}</PageLink></>}</p>}
      {vlan && (
        <>
          <div className="grid gap-4 md:grid-cols-2">{half('ipv4', 'IPv4')}{half('ipv6', 'IPv6')}</div>
          {!existing && <Area label={t('ports.macs')} rows={2} mono value={value.macs} onChange={(e) => set({ macs: e.target.value })} hint={t('ports.macsHint')} error={macError || undefined} />}
          <div className="grid gap-3 sm:grid-cols-2">
            {(vlan.routeServer || value.rsClient) && <Toggle label={t('ports.rsClient')} hint={t('ports.rsClientHint')} checked={value.rsClient} onChange={(rsClient) => set({ rsClient })} />}
            {value.rsClient && <Toggle label={t('ports.irrFilter')} hint={t('ports.irrFilterHint')} checked={value.irrFilter} onChange={(irrFilter) => set({ irrFilter, allowMoreSpecifics: irrFilter && value.allowMoreSpecifics })} />}
            {value.rsClient && value.irrFilter && <Toggle label={t('ports.moreSpecifics')} hint={t('ports.moreSpecificsHint')} checked={value.allowMoreSpecifics} onChange={(allowMoreSpecifics) => set({ allowMoreSpecifics })} />}
            {(vlan.as112 || value.as112Client) && <Toggle label={t('ports.as112')} hint={t('ports.as112Hint')} checked={value.as112Client} onChange={(as112Client) => set({ as112Client })} />}
            <Toggle label={t('ports.multicast')} checked={value.multicast} onChange={(multicast) => set({ multicast })} />
            <Toggle label={t('ports.busyHost')} hint={t('ports.busyHostHint')} checked={value.busyHost} onChange={(busyHost) => set({ busyHost })} />
          </div>
          <Area label={t('ports.staffNotes')} rows={2} value={value.notes} onChange={(e) => set({ notes: e.target.value })} error={err('notes')} />
        </>
      )}
    </div>
  )
}

function randomKey() {
  const letters = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789'
  // 256 is not a multiple of the alphabet; larger bytes are thrown away.
  const limit = 256 - (256 % letters.length)
  let out = ''
  while (out.length < 24) for (const b of crypto.getRandomValues(new Uint8Array(32))) if (b < limit && out.length < 24) out += letters[b % letters.length]
  return out
}

/** The switch as a row of ports. Taken ones stay visible and say who has them. */
export function PortStrip({ switchId, use, picked, onPick, single, error }: { switchId: number; use?: string; picked: number[]; onPick: (ports: SwitchPort[]) => void; single?: boolean; error?: ReactNode }) {
  const { t } = useWords()
  const { speed } = useFormat()
  const note = useId()
  const ports = useSwitchPorts(switchId, use)
  if (!switchId) return null
  if (!ports.data) return <Waiting of={ports}><p role="status" className="text-muted">{t('list.loading')}</p></Waiting>
  const full = !ports.data.some((p) => p.available || picked.includes(p.id)) && <p className="text-muted">{t(ports.data.length === 0 ? 'ports.strip.none' : 'ports.strip.full')} <PageLink to={`/network/switches/${switchId}`}>{t('ports.strip.toSwitch')}</PageLink></p>
  if (ports.data.length === 0) return full
  const toggle = (p: SwitchPort) => {
    const on = picked.includes(p.id)
    onPick(ports.data.filter((x) => (x.id === p.id ? !on : !single && picked.includes(x.id))))
  }
  return (
    <fieldset data-invalid={error ? true : undefined} tabIndex={-1} aria-describedby={error ? note : undefined}>
      <legend className="mb-1.5 font-medium">{single ? t('ports.strip.one') : t('ports.strip.many')}</legend>
      <div className="flex flex-wrap gap-1.5">
        {ports.data.map((p) => {
          const on = picked.includes(p.id)
          const why = p.holder ? t('ports.strip.heldBy', { name: p.holder }) : t(`ports.role.${p.role}`)
          const about = [p.alias, speed(p.speedMbps), p.up === null ? '' : p.up ? t('ports.up') : t('ports.down'), p.optic, p.crossConnect && `${p.crossConnect} ${p.crossConnectFor}`.trim()].filter(Boolean).join(', ')
          return (
            <button key={p.id} type="button" aria-pressed={on} disabled={!p.available && !on} onClick={() => toggle(p)} title={[p.available ? t('ports.strip.free') : why, about].filter(Boolean).join('. ')}
              className={cn('min-w-16 cursor-pointer rounded-md border px-2 py-1 text-left font-mono text-[12px] leading-tight hover:border-brand disabled:cursor-not-allowed disabled:border-dashed disabled:bg-raised disabled:text-muted', on && 'border-brand bg-brand text-brand-ink')}>
              <span className="block">{p.name}</span>
              <span className="block max-w-28 truncate font-sans text-[11px] opacity-80">{on ? t('ports.strip.picked') : p.available ? speed(p.speedMbps) || t('ports.strip.free') : why}</span>
            </button>
          )
        })}
      </div>
      {error && <p id={note} className="mt-1.5 text-[13px] text-bad">{error}</p>}
      {full && <div className="mt-2">{full}</div>}
    </fieldset>
  )
}

export function SpeedSelect({ value, onChange, detected, error, label }: { value: number; onChange: (v: number) => void; detected?: number | null; error?: string; label?: string }) {
  const { t } = useWords()
  const { speed } = useFormat()
  const all = [...new Set([...speeds, ...(value ? [value] : []), ...(detected ? [detected] : [])])].sort((a, b) => a - b)
  return <Select label={label ?? t('ports.speed')} required value={value || ''} onChange={(e) => onChange(Number(e.target.value))} error={error} hint={detected && detected !== value ? t('ports.detected', { speed: speed(detected) }) : undefined}><option value="">{t('ports.choose')}</option>{all.map((s) => <option key={s} value={s}>{speed(s)}</option>)}</Select>
}

export type LinkValue = { switchPortId: number; speedMbps: number; rateLimitMbps: string; duplex: string; autoneg: boolean; notes: string; fanoutSwitchPortId: number | null }
export const linkValue = (l?: PortLink): LinkValue => ({ switchPortId: l?.switchPortId ?? 0, speedMbps: l?.speedMbps ?? 0, rateLimitMbps: l?.rateLimitMbps ? String(l.rateLimitMbps) : '', duplex: l?.duplex ?? 'full', autoneg: l?.autoneg ?? true, notes: l?.notes ?? '', fanoutSwitchPortId: l?.fanoutSwitchPortId ?? null })
export const linkBody = (l: LinkValue) => ({ ...l, rateLimitMbps: l.rateLimitMbps === '' ? null : Number(l.rateLimitMbps) })

/** Settings of one link that hardly ever differ from the default. */
export function LinkExtras({ value, onChange, errors, at = '' }: { value: LinkValue; onChange: (l: LinkValue) => void; errors: Record<string, string>; at?: string }) {
  const { t, field } = useWords()
  const set = (part: Partial<LinkValue>) => onChange({ ...value, ...part })
  return (
    <div className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('ports.rateLimit')} type="number" min={1} value={value.rateLimitMbps} onChange={(e) => set({ rateLimitMbps: e.target.value })} error={field(errors[`${at}rateLimitMbps`])} hint={t('ports.rateLimitHint')} />
        <Select label={t('ports.duplex')} value={value.duplex} onChange={(e) => set({ duplex: e.target.value })}><option value="full">{t('ports.full')}</option><option value="half">{t('ports.half')}</option></Select>
      </div>
      <Toggle label={t('ports.autoneg')} checked={value.autoneg} onChange={(autoneg) => set({ autoneg })} />
      <Area label={t('ports.staffNotes')} rows={2} value={value.notes} onChange={(e) => set({ notes: e.target.value })} error={field(errors[`${at}notes`])} />
    </div>
  )
}
