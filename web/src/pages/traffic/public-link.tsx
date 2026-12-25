import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { useScopes } from '@/pages/traffic/data'

/** For visitors: a link to the traffic page when the exchange shows any. */
export function PublicTrafficLink() {
  const { t } = useTranslation()
  const { data: s } = useScopes()
  if (!s) return null
  const totals = s.exchange || [s.infrastructures, s.facilities, s.vlans, s.switches, s.coreLinks].some((l) => l.length > 0)
  if (!totals && !s.ranking) return null
  return <Link to={(totals ? '/traffic' : '/traffic/members') as '/'} activeOptions={{ exact: true, includeSearch: false }} className="rounded-lg px-2.5 py-1.5 whitespace-nowrap hover:bg-raised" activeProps={{ className: 'bg-brand-soft font-medium' }}>{t('traffic.title')}</Link>
}
