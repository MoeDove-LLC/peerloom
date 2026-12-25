import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useFunctions } from '@/lib/functions'
import type { Port, PortVlan, SessionRouter } from '@/pages/ports/lib'
import { CopyText } from '@/pages/ports/parts'

/** Routers of the exchange with what a member enters in its own. note is what the page has to say about each. */
export function RouterList({ label, list, note }: { label: string; list: SessionRouter[]; note: (r: SessionRouter) => ReactNode }) {
  const { t } = useTranslation()
  const several = new Set(list.map((r) => r.vlanId)).size > 1
  return (
    <ul aria-label={label} className="divide-y divide-line">{list.map((r) => (
      <li key={`${r.vlanId} ${r.kind} ${r.address}`} className="grid items-baseline gap-x-5 gap-y-0.5 py-2 first:pt-0 last:pb-0 sm:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <span className="min-w-0"><span className="font-medium break-words">{r.name}</span> <span className="text-[13px] whitespace-nowrap text-muted">{[t(`routing.kindOf.${r.kind}`), several && r.vlan].filter(Boolean).join(' · ')}</span></span>
        <span className="flex min-w-0 flex-wrap items-center gap-x-3"><span className="font-mono text-[13px]">AS{r.asn}</span><CopyText value={r.address} /></span>
        <span className="min-w-0 text-[13px] text-muted">{note(r)}</span>
      </li>
    ))}</ul>
  )
}

/** The sessions of a port on one VLAN: with whom, and whether the key above is used. */
export function Sessions({ port, vlan: v, operator }: { port: Port; vlan: PortVlan; operator: boolean }) {
  const { t } = useTranslation()
  const has = useFunctions()
  const tested = v.routers.some((r) => r.quarantine)
  const early = v.routers.length > 0 && !port.links.some((l) => l.state === 'connected')
  const none = v.rsClient && !v.routers.some((r) => r.kind === 'server' && !r.quarantine)
  if (v.routers.length === 0 && !none) return null
  const note = (r: SessionRouter) => [r.quarantine && t('ports.sessions.quarantine'), t(r.md5 ? 'ports.sessions.withKey' : 'ports.sessions.withoutKey'), has('rules') && r.kind === 'server' && (r.manual || r.older) && t(r.manual ? 'ports.sessions.byHand' : 'ports.sessions.older'), r.paused ? t('ports.sessions.paused') : !r.manual && !r.updatedAt && t('ports.sessions.notYet')].filter(Boolean).join(' · ')
  return (
    <div className="space-y-2">
      <div><h4 className="font-medium">{t('ports.sessions.title')}</h4>{v.routers.length > 0 && <p className="text-[13px] text-muted">{t(operator ? 'ports.sessions.hintStaff' : 'ports.sessions.hint')}</p>}</div>
      {none && <p className="text-muted">{t('ports.sessions.none')}</p>}
      {v.routers.length > 0 && <div className="rounded-lg border px-4 py-3"><RouterList label={t('ports.sessions.title')} list={v.routers} note={note} /></div>}
      {early && <p className="text-[13px] text-muted">{t(tested ? 'ports.sessions.duringTest' : 'ports.sessions.later')}</p>}
    </div>
  )
}
