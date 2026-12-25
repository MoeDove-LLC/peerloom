import { useParams } from '@tanstack/react-router'
import { type ReactNode, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useSession } from '@/lib/session'
import { cn } from '@/lib/cn'
import { PortLatency } from '@/pages/latency/parts'
import { TopPartners } from '@/pages/flows/sections'
import { MemberFrame } from '@/pages/members/frame'
import { useUrlState } from '@/pages/platform/parts'
import { type PortTraffic, type View, useMemberPorts, useSeries, useTrafficFormat } from '@/pages/traffic/data'
import { Both, Meter, TrafficPanel, TrafficProblem } from '@/pages/traffic/parts'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'

/** Tab of the member page. */
export function MemberTrafficPage() {
  return <MemberFrame>{(m) => <MemberTraffic id={m.id} />}</MemberFrame>
}

/** A member's own traffic. */
export function OwnTrafficPage() {
  const { t } = useTranslation()
  const me = useSession()
  return <Page title={t('traffic.ownTitle')} intro={me?.memberName}>{me && <MemberTraffic id={me.memberId} />}</Page>
}

/** Another member's, where the exchange opens them. */
export function OtherTrafficPage() {
  const { t } = useTranslation()
  const id = Number((useParams({ strict: false }) as { id?: string }).id)
  const series = useSeries(`/traffic/members/${id}`, {})
  return <Page title={series.data?.subject.name ?? t('traffic.nav.members')} intro={series.data?.subject.detail} back={{ to: '/traffic/members', label: t('reports.members.title') }}><MemberTraffic id={id} /></Page>
}

/** The sum of a member, and below it the way down to every link. */
function MemberTraffic({ id }: { id: number }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<View & { of?: string }>()
  const { of, ...view } = state
  const ports = useMemberPorts(id, view)
  const [, asked, ref] = /^(port|link)-(\d+)$/.exec(of ?? '') ?? []
  // Samples tell which port they belong to, not which of its links.
  const sampled = view.protocol !== undefined
  const show = (next?: string) => setState({ ...view, of: next })
  const items = ports.data?.items ?? []
  // The chart above already says when the traffic of the member is closed to the reader.
  const closed = ports.error instanceof ApiError && [401, 403].includes(ports.error.status)
  const port = items.find((p) => (asked === 'port' ? p.id === Number(ref) : asked === 'link' && p.links.some((l) => l.id === Number(ref))))
  // An old address may name a port that is gone or belongs to somebody else.
  const kind = ports.data && !port ? undefined : asked === 'link' && sampled ? 'port' : asked
  const link = kind === 'link' ? port?.links.find((l) => l.id === Number(ref)) : undefined
  // The latency of members can be open while their traffic is not. An old link to it names the port.
  const latencyOf = port?.id ?? (items.length === 1 ? items[0]!.id : closed && asked === 'port' ? Number(ref) : undefined)
  const nameOf = (p: PortTraffic) => {
    const names = p.links.map((l) => `${l.switch} ${l.switchPort}`.trim()).filter(Boolean)
    return names.length > 2 ? t('traffic.moreLinks', { names: names[0], count: names.length - 1 }) : names.join(' + ') || p.name || t('traffic.portNumber', { id: p.id })
  }
  const step = 'cursor-pointer text-brand hover:underline'
  return (
    <div className="space-y-5">
      <TrafficPanel path={kind === 'port' ? `/traffic/ports/${asked === 'link' ? port?.id : ref}` : kind === 'link' ? `/traffic/links/${ref}` : `/traffic/members/${id}`} view={view} onView={(v) => setState({ ...v, of })}
        title={(d) => (
          <nav aria-label={t('traffic.where')}><ol className="flex flex-wrap gap-x-2 font-semibold">
            <li>{kind ? <button type="button" className={step} onClick={() => show()}>{t('traffic.allPorts')}</button> : <span aria-current="page">{t('traffic.allPorts')}{!d.sampled && <span className="ml-3 text-[13px] font-normal text-muted">{t('traffic.linkCount', { count: d.ports })}</span>}</span>}</li>
            {port && <li><span aria-hidden className="mr-2 text-muted">/</span>{link && port.links.length > 1 ? <button type="button" className={step} onClick={() => show(`port-${port.id}`)}>{nameOf(port)}</button> : <span aria-current="page">{nameOf(port)}</span>}</li>}
            {link && port && port.links.length > 1 && <li aria-current="page"><span aria-hidden className="mr-2 text-muted">/</span>{link.switch} {link.switchPort}</li>}
          </ol></nav>
        )} />
      {ports.isError && !ports.data ? !closed && <TrafficProblem error={ports.error} retry={() => void ports.refetch()} /> : items.length > 0 && <Ports items={items} busy={ports.isPlaceholderData} chosen={of} onChoose={show} nameOf={nameOf} category={view.category ?? 'bits'} sampled={sampled} />}
      {latencyOf !== undefined && <PortLatency id={latencyOf} />}
      <TopPartners member={id} view={view} />
    </div>
  )
}

type Line = { id: number; of: string; name: ReactNode; note: string; stats: PortTraffic['stats']; capacity: number; inner: boolean; empty: string }

/** One line for each port, and below a port with several links one for each of them. */
function Ports({ items, busy, chosen, onChoose, nameOf, category, sampled }: { items: PortTraffic[]; busy: boolean; chosen?: string; onChoose: (of: string) => void; nameOf: (p: PortTraffic) => string; category: NonNullable<View['category']>; /** Estimated for one IP version: links have no part in it. */ sampled: boolean }) {
  const { t, i18n } = useTranslation()
  const f = useTrafficFormat()
  const title = useId()
  const rate = (v: number | null) => f.rate(v, category)
  const lines = items.flatMap((p): Line[] => {
    const only = p.links.length === 1 ? p.links[0] : undefined
    const state = (l: PortTraffic['links'][number]) => [l.facility, l.limitMbps > 0 ? t('traffic.limit', { value: f.rate(l.limitMbps * 1e6, 'bits') }) : l.speedMbps > 0 && f.rate(l.speedMbps * 1e6, 'bits'), (l.role === 'reseller' || l.role === 'fanout') && t(`traffic.role.${l.role}`, { name: l.fanoutFor })].filter(Boolean).join(' · ')
    const why = (l: PortTraffic['links'][number]) => (!['connected', 'quarantine'].includes(l.state) && i18n.exists(`ports.state.${l.state}`) ? t(`ports.state.${l.state}`) : t(l.polled ? 'traffic.noValues' : 'traffic.notRead'))
    const head: Line = { id: p.id * 2, of: `port-${p.id}`, name: nameOf(p), note: [p.name !== nameOf(p) && p.name, only ? state(only) : t('traffic.linkCount', { count: p.links.length })].filter(Boolean).join(' · '), stats: p.stats, capacity: p.capacity, inner: false, empty: only && !sampled ? why(only) : t('traffic.noValues') }
    return only || sampled ? [head] : [head, ...p.links.map((l): Line => ({ id: l.id * 2 + 1, of: `link-${l.id}`, name: <span className="font-mono text-[13px]">{`${l.switch} ${l.switchPort}`.trim() || t('traffic.linkNumber', { id: l.id })}</span>, note: state(l), stats: l.stats, capacity: (l.limitMbps || l.speedMbps) * 1e6, inner: true, empty: why(l) }))]
  })
  const columns: Column<Line>[] = [
    { key: 'port', label: t('traffic.port'), cell: (l) => (
      <div className={cn(l.inner && 'pl-5')}>
        <button type="button" aria-current={chosen === l.of || undefined} onClick={() => onChoose(l.of)} className={cn('-mx-1.5 cursor-pointer rounded-md px-1.5 text-left text-brand hover:underline', !l.inner && 'font-medium', chosen === l.of && 'bg-brand-soft')}>{l.name}</button>
        {l.note && <span className="block text-[13px] text-muted">{l.note}</span>}
      </div>
    ) },
    { key: 'average', label: t('traffic.figure.average'), cell: (l) => l.stats && <Both value={l.stats.average} show={rate} /> },
    { key: 'highest', label: t('traffic.figure.highest'), cell: (l) => (l.stats ? <Both value={l.stats.peak} show={rate} /> : <span className="text-muted">{l.empty}</span>) },
    { key: 'percentile', label: t('traffic.figure.percentile'), cell: (l) => l.stats && <Both value={l.stats.percentile95} show={rate} /> },
    ...(category === 'bits' && !sampled ? [{ key: 'use', label: t('traffic.use'), cell: (l: Line) => l.stats && l.capacity > 0 && <Meter percent={Math.round(1000 * Math.max(l.stats.peak.in ?? 0, l.stats.peak.out ?? 0) / l.capacity) / 10} /> }] : []),
  ]
  return (
    <section aria-labelledby={title} className="overflow-hidden rounded-xl border bg-surface">
      <h2 id={title} className="border-b px-4 py-3 font-semibold">{t('traffic.portsAndLinks')}</h2>
      <Table label={t('traffic.portsAndLinks')} columns={columns} rows={lines} size={lines.length} keep={['highest', 'use']} busy={busy} />
    </section>
  )
}
