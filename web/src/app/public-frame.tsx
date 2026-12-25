import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { Moon, Sun } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Shell } from '@/app/shell'
import { useFunctions } from '@/lib/functions'
import { settled, useSession } from '@/lib/session'
import { setTheme } from '@/lib/theme'
import { useOwnPages } from '@/pages/content/data'
import { useMapLinks } from '@/pages/maps/data'
import { PublicMapLinks } from '@/pages/maps/public-links'
import { useCurrentTab } from '@/pages/members/nav'
import { PublicMenuLinks, SiteFooter } from '@/pages/notices/show'
import { PublicDocumentsLink } from '@/pages/platform/public-link'
import { PublicTrafficLink } from '@/pages/traffic/public-link'
import { LanguageButton, SiteBrand } from '@/ui/brand'

/** Frame of the pages open to everyone: the usual one for people who are signed in, a plain header for visitors. */
export function PublicFrame() {
  const { t } = useTranslation()
  const me = useSession()
  const has = useFunctions()
  const own = useOwnPages()
  const maps = useMapLinks()
  // On a small screen the menu is one line that can be wider than the page. On a large one it takes several lines, between the logo and the way to sign in.
  const path = useRouterState({ select: (s) => s.location.pathname })
  const row = useCurrentTab<HTMLElement>(`${path} ${own.length} ${maps.length}`)
  if (settled(me)) return <Shell />
  const quiet = 'cursor-pointer rounded-lg px-2 py-1.5 text-muted hover:bg-raised hover:text-ink'
  return (
    <div className="flex min-h-dvh flex-col">
      <a href="#main" className="sr-only z-50 rounded-lg bg-brand px-4 py-2 text-brand-ink focus:not-sr-only focus:fixed focus:left-3 focus:top-3">{t('nav.skip')}</a>
      <header className="flex min-h-14 flex-wrap items-center gap-x-4 gap-y-1 border-b bg-surface px-4 py-2 sm:px-8">
        <SiteBrand className="max-w-[45%] sm:max-w-60" size="max-h-10 max-w-[45%] sm:max-w-60" />
        <nav ref={row} aria-label={t('nav.main')} className="order-last flex w-full gap-1 overflow-x-auto lg:order-none lg:w-auto lg:grow lg:basis-0 lg:flex-wrap">
          {([['/directory', 'members.directory.title'], ['/peering-matrix', 'peering.matrix.title', 'peeringMatrix'], ['/looking-glass', 'routing.glass.title', 'lookingGlass']] as const).filter(([, , fn]) => has(fn)).map(([to, label]) => (
            <Link key={to} to={to as '/'} className="rounded-lg px-2.5 py-1.5 whitespace-nowrap hover:bg-raised" activeProps={{ className: 'bg-brand-soft font-medium' }}>{t(label)}</Link>
          ))}
          <PublicTrafficLink />
          <PublicMapLinks />
          <PublicDocumentsLink />
          {own.map((p) => <Link key={p.to} to={p.to as '/'} className="rounded-lg px-2.5 py-1.5 whitespace-nowrap hover:bg-raised" activeProps={{ className: 'bg-brand-soft font-medium' }}>{p.title}</Link>)}
          <PublicMenuLinks />
        </nav>
        <span className="ml-auto flex items-center gap-1">
          <button type="button" aria-label={t('theme.toggle')} className={quiet} onClick={() => setTheme(document.documentElement.classList.contains('dark') ? 'light' : 'dark')}><Sun className="size-5 dark:hidden" /><Moon className="hidden size-5 dark:block" /></button>
          <LanguageButton />
          <a href={`/login?next=${encodeURIComponent(location.pathname + location.search)}`} className="rounded-lg px-2.5 py-1.5 font-medium text-brand hover:bg-raised">{t('session.signIn')}</a>
        </span>
      </header>
      <main id="main" tabIndex={-1} className="p-4 outline-none sm:p-8"><Outlet /></main>
      <SiteFooter className="mt-auto px-4 pb-6 sm:px-8" />
    </div>
  )
}
