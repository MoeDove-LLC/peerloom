import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { useMapLinks } from '@/pages/maps/data'
import { useScopes } from '@/pages/traffic/data'

/** For visitors: the map of the exchange when it is open to them, and the other maps. */
export function PublicMapLinks() {
  const { t } = useTranslation()
  const open = (useScopes().data?.coreLinks.length ?? 0) > 0
  const others = useMapLinks()
  return [...(open ? [{ to: '/traffic/map', title: t('maps.network.title') }] : []), ...others].map((m) => (
    <Link key={m.to} to={m.to as '/'} title={m.title} className="max-w-56 shrink-0 truncate rounded-lg px-2.5 py-1.5 hover:bg-raised" activeProps={{ className: 'bg-brand-soft font-medium' }}>{m.title}</Link>
  ))
}
