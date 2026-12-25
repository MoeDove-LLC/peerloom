import { useTranslation } from 'react-i18next'
import { type Fn, useClosedToMembers } from '@/lib/functions'
import { PageLink } from '@/ui/link'

/** Where each function is opened and closed. */
const settings: Record<Fn, string> = {
  rules: '/settings/routing', editRules: '/settings/routing', filteredRoutes: '/settings/routing', lookingGlass: '/settings/routing',
  peeringManager: '/settings?section=peering', peeringMatrix: '/settings?section=peering', documents: '/settings?section=documents', traffic: '/settings?section=traffic',
  appPasswords: '/settings?section=security',
  logos: '/settings?section=members',
  atlas: '/settings?section=atlas',
  map: '/settings?section=traffic', pairs: '/settings?section=traffic',
}

/** Tells operators, who keep every page, that members do not have this one. */
export function ClosedToMembers({ fn }: { fn?: Fn }) {
  const { t } = useTranslation()
  const closed = useClosedToMembers()
  if (!fn || !closed.includes(fn)) return null
  return <p className="mb-4 text-[13px] text-muted">{t(fn === 'rules' ? 'nav.closedRules' : 'nav.closed')} · <PageLink to={settings[fn]}>{t('platform.settings.title')}</PageLink></p>
}
