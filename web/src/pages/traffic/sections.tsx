import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { useUrlState } from '@/pages/platform/parts'
import { Go } from '@/pages/ports/lib'
import type { View } from '@/pages/traffic/data'
import { Choice, Glance, TrafficPanel } from '@/pages/traffic/parts'

/** Search parameters of a page that shows traffic among other things. */
type Mixed = View & { side?: 'a' | 'b'; port?: number }
const viewOf = ({ period, start, end, category, protocol }: Mixed): View => ({ period, start, end, category, protocol })

function Heading({ children }: { children: string }) {
  return <h2 className="text-base font-semibold">{children}</h2>
}

/** Traffic on the page of one port, with its links when there are several. */
export function PortTraffic({ id, links, vlans }: { id: number; links: { id: number; switch: string; name: string }[]; vlans: { vlanId: number; vlan: string }[] }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<Mixed>()
  const view = viewOf(state)
  return (
    <section aria-label={t('traffic.title')} className="space-y-3">
      <Heading>{t('traffic.title')}</Heading>
      <TrafficPanel path={`/traffic/ports/${id}`} view={view} onView={(v) => setState({ ...state, ...v })} />
      {/* Samples say which VLAN of the port they belong to, counters which link. */}
      {view.protocol ? vlans.length > 1 && <div className="grid gap-4 md:grid-cols-2">{vlans.map((v) => <Glance key={v.vlanId} path={`/traffic/ports/${id}?vlan=${v.vlanId}`} view={view} title={v.vlan} />)}</div>
        : links.length > 1 && <div className="grid gap-4 md:grid-cols-2">{links.map((l) => <Glance key={l.id} path={`/traffic/links/${l.id}`} view={view} title={`${l.switch} ${l.name}`.trim() || t('traffic.linkNumber', { id: l.id })} />)}</div>}
    </section>
  )
}

/** Both ends of a core link, and each of its links. */
export function CoreTraffic({ id, a, b, links }: { id: number; a: string; b: string; links: { id: number; nameA: string; nameB: string }[] }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<Mixed>()
  const view = viewOf(state), side = state.side ?? 'a'
  const other = a === b ? [t('traffic.sideA'), t('traffic.sideB')] : [a, b]
  return (
    <section aria-label={t('traffic.title')} className="space-y-3">
      <Heading>{t('traffic.title')}</Heading>
      <p className="text-muted">{t('traffic.coreHint', { name: side === 'a' ? other[0] : other[1] })}</p>
      <TrafficPanel path={`/traffic/core-links/${id}?side=${side}`} view={view} onView={(v) => setState({ ...state, ...v })}>
        <Choice label={t('traffic.side')} value={side} options={[{ value: 'a', label: other[0]! }, { value: 'b', label: other[1]! }]} onChange={(s) => setState({ ...state, side: s === 'a' ? undefined : s })} />
      </TrafficPanel>
      {links.length > 1 && <div className="grid gap-4 md:grid-cols-2">{links.map((l) => <Glance key={l.id} path={`/traffic/core-links/${id}?side=${side}&link=${l.id}`} view={view} title={`${l.nameA} – ${l.nameB}`} />)}</div>}
    </section>
  )
}

/** Everything a switch carries, or one of its ports. */
export function SwitchTraffic({ id }: { id: number }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<Mixed>()
  const view = viewOf(state)
  const ports = useQuery({ queryKey: ['ports', 'switch-ports', id, ''], queryFn: ({ signal }) => api<{ id: number; name: string; holder: string }[]>(`/ports/switch-ports?switch=${id}&use=`, { signal }) })
  return (
    <section aria-label={t('traffic.title')} className="space-y-3">
      <Heading>{t('traffic.title')}</Heading>
      <TrafficPanel path={state.port ? `/traffic/switch-ports/${state.port}` : `/traffic/switches/${id}`} view={view} onView={(v) => setState({ ...state, ...v })}>
        <select aria-label={t('traffic.port')} value={state.port ?? ''} onChange={(e) => setState({ ...state, port: Number(e.target.value) || undefined })} className="h-9 max-w-full cursor-pointer rounded-lg border bg-surface px-2.5 sm:max-w-72">
          <option value="">{t('traffic.wholeSwitch')}</option>{ports.data?.map((p) => <option key={p.id} value={p.id}>{p.holder ? `${p.name} (${p.holder})` : p.name}</option>)}
        </select>
      </TrafficPanel>
    </section>
  )
}

export function VlanTraffic({ id }: { id: number }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<Mixed>()
  return <section aria-label={t('traffic.title')} className="space-y-3"><Heading>{t('traffic.title')}</Heading><TrafficPanel path={`/traffic/vlans/${id}`} view={viewOf(state)} onView={(v) => setState({ ...state, ...v })} /></section>
}

/** Small chart on the first page: the exchange for its staff, the own ports for a member. */
export function HomeTraffic() {
  const { t } = useTranslation()
  const me = useSession()
  const operator = me?.role === 'operator'
  if (!me) return null
  return <Glance hideEmpty height={110} path={operator ? '/traffic/exchange' : `/traffic/members/${me.memberId}`} title={t(operator ? 'traffic.homeExchange' : 'traffic.homeOwn')} aside={<Go to={operator ? '/traffic' : '/traffic/own'}>{t('traffic.open')}</Go>} note={operator ? undefined : t('traffic.homeOwnWays')} />
}
