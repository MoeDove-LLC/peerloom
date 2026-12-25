import { useTranslation } from 'react-i18next'
import { settled, useSession } from '@/lib/session'
import { Await, useUrlState } from '@/pages/platform/parts'
import { Go } from '@/pages/ports/lib'
import { type Scope, type Scopes, type View, useScopes } from '@/pages/traffic/data'
import { Glance, TrafficPanel } from '@/pages/traffic/parts'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

const kinds = [['infrastructures', 'infrastructure'], ['facilities', 'facility'], ['vlans', 'vlan'], ['switches', 'switch'], ['coreLinks', 'core']] as const
const addresses: Record<string, string> = { infrastructure: 'infrastructures', facility: 'facilities', vlan: 'vlans', switch: 'switches', core: 'core-links' }
/** Where an operator finds more about the thing a chart is of. */
const pages: Record<string, string> = { switch: '/network/switches', vlan: '/network/vlans', core: '/network/core-links' }

/** Traffic of the exchange and its parts, as far as the reader may see them. */
export function TrafficPage() {
  const { t } = useTranslation()
  const scopes = useScopes()
  const me = useSession(), operator = me?.role === 'operator'
  return (
    <Page title={t('traffic.title')} intro={t('traffic.intro')} actions={!operator && <>{scopes.data?.ranking && <><Go to="/traffic/members">{t('reports.members.title')}</Go><Go to="/traffic/ranking">{t('traffic.nav.ranking')}</Go></>}{scopes.data?.pairs && <Go to="/traffic/partners" search={{ all: true }}>{t('flows.nav')}</Go>}</>}>
      <Await of={scopes}>{(s) => {
        const first = s.exchange ? 'exchange' : kinds.flatMap(([list, kind]) => s[list].map((x) => `${kind}-${x.id}`))[0]
        return (
          <>
            {operator && s.unread > 0 && <Notice tone="warn"><p>{t('traffic.unread', { count: s.unread })} <Go to="/traffic/collection">{t('traffic.unreadMore')}</Go></p></Notice>}
            {first ? <Overview scopes={s} first={first} operator={operator} /> : <section className="rounded-xl border bg-surface"><Empty title={t('traffic.nothingOpen')} hint={t(s.memberId ? 'traffic.nothingOpenMember' : settled(me) ? 'traffic.nothingOpenNoPorts' : 'traffic.nothingOpenVisitor')} action={s.memberId ? <Go to="/traffic/own">{t('traffic.nav.own')}</Go> : undefined} /></section>}
          </>
        )
      }}</Await>
    </Page>
  )
}

function Overview({ scopes, first, operator }: { scopes: Scopes; first: string; operator: boolean }) {
  const { t } = useTranslation()
  const [state, setState] = useUrlState<View & { of?: string }>()
  const { of, ...view } = state
  const chosen = of ?? first
  const [, kind = '', id = ''] = /^(\w+)-(\d+)$/.exec(chosen) ?? []
  const path = kind in addresses ? `/traffic/${addresses[kind]}/${id}` : '/traffic/exchange'
  const groups = kinds.filter(([list]) => scopes[list].length > 0)
  const name = (x: Scope) => (x.detail ? `${x.name} (${x.detail})` : x.name)
  // Below the whole exchange: how its parts share the traffic.
  const parts = kind ? [] : (['infrastructures', 'facilities'] as const).filter((list) => scopes[list].length > 1)
  return (
    <>
      <TrafficPanel path={path} view={view} onView={(v) => setState({ ...v, of })}
        title={(d) => <h2 className="font-semibold">{kind && operator && pages[kind] ? <Go to={`${pages[kind]}/${id}`}>{d.subject.name}</Go> : d.subject.name || t('traffic.scope.exchange')}{!d.sampled && <span className="ml-3 text-[13px] font-normal text-muted">{t('traffic.portCount', { count: d.ports })}</span>}</h2>}>
        {(groups.length > 0) && (
          <select aria-label={t('traffic.scope.label')} value={chosen} onChange={(e) => setState({ ...view, category: undefined, protocol: undefined, of: e.target.value === first ? undefined : e.target.value })} className="h-9 max-w-full cursor-pointer rounded-lg border bg-surface px-2.5 font-medium sm:max-w-72">
            {/* An old address may name something that is not in the list. */}
            {!(kind ? kinds.some(([list, k]) => k === kind && scopes[list].some((x) => String(x.id) === id)) : scopes.exchange) && <option value={chosen}>–</option>}
            {scopes.exchange && <option value="exchange">{t('traffic.scope.exchange')}</option>}
            {groups.map(([list, k]) => <optgroup key={k} label={t(`traffic.scope.${list}`)}>{scopes[list].map((x) => <option key={x.id} value={`${k}-${x.id}`}>{name(x)}</option>)}</optgroup>)}
          </select>
        )}
      </TrafficPanel>
      {parts.map((list) => (
        <section key={list} aria-labelledby={`parts-${list}`} className="space-y-3">
          <h2 id={`parts-${list}`} className="font-semibold">{t(`traffic.scope.${list}`)}</h2>
          <div className="grid gap-4 md:grid-cols-2">{scopes[list].map((x) => {
            const key = `${list === 'facilities' ? 'facility' : 'infrastructure'}-${x.id}`
            return <Glance key={key} path={`/traffic/${list}/${x.id}`} view={view} title={x.name} aside={<Go to="/traffic" search={{ ...view, of: key }}>{t('traffic.open')}</Go>} />
          })}</div>
        </section>
      ))}
    </>
  )
}
