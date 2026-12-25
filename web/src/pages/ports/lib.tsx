import { useQuery } from '@tanstack/react-query'
import { Link, type LinkProps, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { type ReactNode, useCallback, useState } from 'react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import type { Item } from '@/ui/chooser'

export type PortState = 'connected' | 'disabled' | 'notconnected' | 'awaitingxconnect' | 'quarantine'
export const portStates: PortState[] = ['connected', 'quarantine', 'awaitingxconnect', 'notconnected', 'disabled']
export type Holder = { kind: string; id: number; label: string; /** The code of the error it explains. */ why?: string }
export type Warning = { code: string; params?: Record<string, string> }
export type PortLink = {
  id: number; switchPortId: number | null; switchId: number | null; switch: string; infrastructureId: number | null; name: string; facility: string; state: PortState; previousState: string; stateSince: string | null
  speedMbps: number | null; rateLimitMbps: number | null; duplex: string; autoneg: boolean; notes?: string; up: boolean | null; detectedMbps: number | null; polledAt: string | null
  crossConnect: { id: number; panel: string; number: number; name: string; state: string } | null; fanoutSwitchPortId: number | null; fanout: string; fanoutFor: number | null
}
export type PortAddress = { enabled: boolean; address: string; subnet: string; hostname: string; hasMd5: boolean; maxPrefixes: number | null; ping: boolean; monitorBgp: boolean }
/** A router of the exchange with which a member sets up a session. */
export type SessionRouter = { vlanId: number; vlan: string; name: string; kind: 'server' | 'collector' | 'as112'; asn: number; family: 4 | 6; address: string; md5: boolean; quarantine: boolean; paused: boolean; manual: boolean; older: boolean; updatedAt: string }
export type PortVlan = {
  id: number; vlanId: number; vlan: string; tag: number; private: boolean; ipv4: PortAddress; ipv6: PortAddress; rsClient: boolean; irrFilter: boolean; allowMoreSpecifics: boolean; as112Client: boolean; multicast: boolean; busyHost: boolean; notes?: string
  macs: { id: number; mac: string; vendor: string; seen: boolean }[]; learnedMacs: { mac: string; vendor: string; firstSeen: string; lastSeen: string; configured: boolean }[]
  routers: SessionRouter[]
}
export type SflowTarget = { id: number; portId: number; member: string; ip: string; udpPort: number }
export type Port = {
  id: number; version: number; memberId: number; member: string; memberShort: string; asn: number | null; description: string; tagged: boolean; mtu: number | null; lag: boolean; lagName: string; lagNumber: number | null; lacpFast: boolean
  state: PortState | 'mixed' | ''; nextState: PortState | ''; speedMbps: number; links: PortLink[]; vlans: PortVlan[]; sflowTargets: SflowTarget[]; coreBundle: Holder | null; createdAt: string; warnings: Warning[]
  editMacs: boolean; minMacs: number; maxMacs: number; resold: boolean
}
export type Effect = { kind: string; subject: string; family?: number; before: boolean; after: boolean; elsewhere?: boolean }
export type Settings = { version: number; memberMacs: 'off' | 'managers' | 'everyone'; minMacs: number; maxMacs: number; lagFirst: number; lagLast: number; hostnameRequired: boolean; hostnameDomain: string; learnedMacDays: number; vendorDownload: boolean }
export type Options = {
  members: { id: number; name: string; short: string; asn: number | null; internal: boolean; resold: boolean; maxPrefixes4: number | null; maxPrefixes6: number | null; ports: number; hasIrr: boolean }[]
  switches: { id: number; name: string; facility: string; facilityId: number; infrastructureId: number; active: boolean; free: number; lagPrefix: string }[]
  vlans: { id: number; name: string; tag: number; infrastructureId: number; private: boolean; ipv4: string; ipv6: string; routeServer: boolean; quarantine: boolean; as112: boolean }[]
  infrastructures: Holder[]; settings: Settings
}
export type SwitchPort = { id: number; name: string; alias: string; role: string; speedMbps: number | null; up: boolean | null; optic: string; holder: string; portId: number | null; state: string; crossConnect: string; crossConnectFor: string; crossConnectId: number | null; crossConnectState: string; available: boolean }
export type Page<T> = { items: T[]; total: number }
/** Whether the switch reports no link where there should be one. */
export const isDown = (l: Pick<PortLink, 'state' | 'up'>) => l.up === false && (l.state === 'connected' || l.state === 'quarantine')
/** What a port is called: where it is. */
export const portName = (p: Port) => p.links.filter((l) => l.name).map((l) => `${l.switch} ${l.name}`).join(', ')

// Members and switches are added on other pages, often just before a port is set up, so a form never trusts what was loaded earlier.
export const useOptions = (enabled = true) => useQuery({ queryKey: ['ports', 'options'], queryFn: ({ signal }) => api<Options>('/ports/options', { signal }), enabled, staleTime: 0 })
export const useSwitchPorts = (id: number, use = '') => useQuery({ queryKey: ['ports', 'switch-ports', id, use], queryFn: ({ signal }) => api<SwitchPort[]>(`/ports/switch-ports?switch=${id}&use=${use}`, { signal }), enabled: id > 0, staleTime: 0 })

/** For Chooser: switches under their facility, with the number of free ports. Those out of use are left out, unless keep names one. */
export const switchItems = (o: Options, t: TFunction, keep = 0): Item<number>[] =>
  o.switches.filter((s) => s.active || s.id === keep).map((s) => ({ value: s.id, label: s.name, detail: t('ports.freePorts', { count: s.free }), group: s.facility }))
export const vlanItems = (list: Options['vlans']): Item<number>[] => list.map((v) => ({ value: v.id, label: v.name, detail: `VLAN ${v.tag}` }))

/** The server writes sizes past 2^32 as a power of two. */
export const usable = (s: string) => s.replace(/\^(\d+)/, (_, n: string) => [...n].map((c) => '⁰¹²³⁴⁵⁶⁷⁸⁹'[Number(c)]).join(''))

/** Query string from the parts that hold a value. */
export const query = (o: object) => new URLSearchParams(Object.entries(o).filter(([, v]) => v !== undefined && v !== '' && v !== 0).map(([k, v]) => [k, String(v)])).toString()

/** Links of the traffic pages. New ones use PageLink of ui/link.tsx. */
export function Go({ to, search = {}, ...p }: { to: string; search?: object; className?: string; children: ReactNode }) {
  return <Link {...({ to, search, className: 'text-brand hover:underline', ...p } as unknown as LinkProps)} />
}
export function useGo() {
  const navigate = useNavigate()
  return useCallback((to: string, search: object = {}) => void navigate({ to, search } as never), [navigate])
}
/** Search, sorting, page and filters, kept in the URL. */
export function usePageState<T extends object>() {
  const navigate = useNavigate()
  const state = useSearch({ strict: false } as never) as T
  return [state, useCallback((search: T) => void navigate({ to: '.', search, replace: true } as never), [navigate])] as const
}
export const useId = () => Number((useParams({ strict: false }) as { id?: string }).id)

/** Texts for codes the server sends. This module's own come first, then the shared ones and those of the patch panels, which answer when a port takes a cross-connect. */
export function useWords() {
  const { t, i18n } = useTranslation()
  const pick = (keys: string[], fallback: string, params?: object) => { const k = keys.find((x) => i18n.exists(x)); return k ? String(t(k, params as never)) : fallback }
  return {
    t, lang: i18n.language,
    error: (e: unknown) => (e instanceof ApiError ? pick([`ports.error.${e.code}`, `error.${e.code}`, `patch.error.${e.code}`], e.message) : t('error.internal')),
    field: (code?: string) => (code ? pick([`ports.field.${code}`, `field.${code}`, `patch.field.${code}`], code) : undefined),
    warning: (w: Warning) => pick([`ports.warning.${w.code}`], w.code, w.params),
    kind: (k: string) => pick([`ports.kind.${k}`, `kind.${k}`], k),
  }
}
export const fieldsOf = (e: unknown) => (e instanceof ApiError ? e.fields : {})
export const holdersOf = (e: unknown): Holder[] => (e instanceof ApiError && Array.isArray(e.details) ? (e.details as Holder[]).filter((h) => typeof h?.label === 'string') : [])

export const speeds = [100, 1000, 10_000, 25_000, 40_000, 50_000, 100_000, 200_000, 400_000, 800_000]

export const macStyles = ['colon', 'dot', 'dash', 'plain'] as const
export type MacStyle = (typeof macStyles)[number]
export function writeMac(mac: string, style: MacStyle) {
  if (style === 'plain') return mac
  return (mac.match(style === 'dot' ? /.{1,4}/g : /.{1,2}/g) ?? []).join({ colon: ':', dot: '.', dash: '-' }[style])
}
const MAC_KEY = 'peerloom.mac'
/** Equipment differs in how it writes MAC addresses, so the reader chooses. */
export function useMacStyle() {
  const [style, set] = useState<MacStyle>(() => macStyles.find((s) => s === localStorage.getItem(MAC_KEY)) ?? 'colon')
  return [style, (s: MacStyle) => { localStorage.setItem(MAC_KEY, s); set(s) }] as const
}
