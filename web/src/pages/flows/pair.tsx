import { useParams } from '@tanstack/react-router'
import { ArrowLeftRight, Handshake } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useFunctions } from '@/lib/functions'
import { settled, useSession } from '@/lib/session'
import { useUrlState } from '@/pages/platform/parts'
import { type View, useScopes, useSeries } from '@/pages/traffic/data'
import { Glance, TrafficPanel } from '@/pages/traffic/parts'
import { buttonClass } from '@/ui/button'
import { PageLink, RecordLink } from '@/ui/link'
import { Page } from '@/ui/page'

const kinds = ['bits', 'packets'] as const
const query = (view: object) => { const p = new URLSearchParams(Object.entries(view).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)])); return p.size ? `?${p}` : '' }

/** What two members exchange over time, seen from the first one. */
export function PairPage() {
  const { t } = useTranslation()
  const me = useSession(), has = useFunctions()
  const { id: from, partner: to } = useParams({ strict: false }) as { id?: string; partner?: string }
  const id = Number(from), partner = Number(to)
  const [state, setState] = useUrlState<View & { vlan?: number }>()
  const { vlan, ...view } = state
  const base = `/traffic/members/${id}/partners/${partner}`
  const path = vlan ? `${base}?vlan=${vlan}` : base
  const d = useSeries(path, view).data
  const open = useScopes().data?.pairs
  const operator = me?.role === 'operator', mine = settled(me) ? me?.memberId : undefined, own = mine === id
  const alone = !operator && (own || !open) // sees no member but its own
  const vlans = d?.vlans ?? []
  const time = { period: view.period, start: view.start, end: view.end }
  const names = d && { of: d.subject.detail, with: d.subject.name }
  return (
    <Page title={names ? t(own && !operator ? 'flows.withOne' : 'flows.between', names) : t('flows.pageTitle')} back={{ to: `/traffic/partners${alone ? '' : `/${id}`}${query(time)}`, label: alone ? t('flows.ownTitle') : names ? t('flows.title', { name: names.of }) : t('flows.nav') }}
      intro={names && <span className="flex flex-wrap gap-x-4">{operator && <><RecordLink kind="member" id={id}>{names.of}</RecordLink><RecordLink kind="member" id={partner}>{names.with}</RecordLink></>}<span>{t('flows.seenFrom', names)}</span></span>}
      actions={<>
        {(operator || open || mine === partner) && <PageLink to={`/traffic/partners/${partner}/${id}${query(state)}`} className={buttonClass('plain', 'max-w-full')}><ArrowLeftRight className="size-4 shrink-0" /><span className="truncate">{t(names ? 'flows.swap' : 'flows.swapSides', { name: names?.with })}</span></PageLink>}
        {(operator || (own && has('peeringManager'))) && <PageLink to={operator ? `/members/${id}/peering?partner=${partner}` : `/peering-manager?partner=${partner}`} className={buttonClass()}><Handshake className="size-4" />{t('flows.toPeering')}</PageLink>}
      </>}>
      <TrafficPanel path={path} view={view} onView={(v) => setState({ ...v, vlan })} open={kinds}>
        {(vlans.length > 1 || vlan) && (
          <select aria-label="VLAN" value={vlan ?? ''} onChange={(e) => setState({ ...view, vlan: Number(e.target.value) || undefined })} className="h-9 max-w-full cursor-pointer rounded-lg border bg-surface px-2.5 sm:max-w-64">
            <option value="">{t('flows.allVlans')}</option>{vlans.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
          </select>
        )}
      </TrafficPanel>
      {d && d.samples !== 0 && (
        <div className="grid gap-4 md:grid-cols-2">
          {!view.protocol && (['ipv4', 'ipv6'] as const).map((p) => <Glance key={p} path={path} view={{ ...view, protocol: p }} title={p === 'ipv4' ? 'IPv4' : 'IPv6'} />)}
          {!vlan && vlans.length > 1 && vlans.map((v) => <Glance key={v.id} path={`${base}?vlan=${v.id}`} view={view} title={v.name} />)}
        </div>
      )}
    </Page>
  )
}
