import { Link, Outlet, useRouter, useRouterState } from '@tanstack/react-router'
import { ChevronDown, LogOut, Menu, Moon, Search, Sun, X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ClosedToMembers } from '@/app/closed'
import { type Group, account, navigationFor } from '@/app/navigation'
import { cn } from '@/lib/cn'
import { useFunctions } from '@/lib/functions'
import { useSession, useSignOut } from '@/lib/session'
import { setTheme } from '@/lib/theme'
import { useOwnPages } from '@/pages/content/data'
import { useMapLinks } from '@/pages/maps/data'
import { useUnread } from '@/pages/members/data'
import { MenuLinks, SiteFooter } from '@/pages/notices/show'
import { ActingBanner, MemberSwitch } from '@/pages/people/frame'
import { useNextStep } from '@/pages/platform/next-step'
import { CommandPalette, PaletteButton, openPalette } from '@/pages/platform/palette'
import { Brand } from '@/ui/brand'
import { askBeforeLeaving, unsaved } from '@/ui/unsaved'

/** The entry that stands for a page: the longest address the page lies below. */
const currentIn = (groups: Group[], path: string) =>
  groups.flatMap((g) => g.items.map((i) => i.to)).filter((to) => path === to || (to !== '/' && path.startsWith(`${to}/`))).sort((a, b) => b.length - a.length)[0]

export function Shell() {
  const { t, i18n } = useTranslation()
  const me = useSession()
  const signOut = useSignOut()
  const [open, setOpen] = useState(false)
  const path = useRouterState({ select: (s) => s.location.pathname })
  useEffect(() => setOpen(false), [path])
  const role = me?.role
  const has = useFunctions()
  const own = useOwnPages()
  const maps = useMapLinks()
  const groups = useMemo(() => (role ? navigationFor(role, has, own, maps) : []), [role, has, own, maps])
  const pages = useMemo(() => [...groups.flatMap((g) => g.items.map((i) => ({ ...i, group: g.label }))), account], [groups])
  const current = currentIn(groups, path)
  useNextStep(role === 'operator')
  const unread = useUnread(!!role && role !== 'operator', path)
  // The menu can be longer than the screen: keep the entry of this page in sight,
  // also when the list of members below takes some of its room. On a phone it is
  // part of the page, which must not move when the menu opens or a group folds.
  useEffect(() => {
    const nav = document.querySelector('#nav nav')
    const see = new ResizeObserver(() => { if (nav && nav.scrollHeight > nav.clientHeight) nav.querySelector('[aria-current=page]')?.scrollIntoView({ block: 'nearest' }) })
    if (nav) see.observe(nav)
    return () => see.disconnect()
  }, [current, groups]) // entries that the exchange has added come a moment later
  // Somebody else can change a role at any moment. Pages above the new one go away, unless something is typed there.
  const router = useRouter()
  const had = useRef(role)
  useEffect(() => { if (had.current !== role && !unsaved()) void router.invalidate(); had.current = role }, [role, router])
  if (!me) return null
  const iconButton = 'cursor-pointer rounded-lg p-2 text-muted hover:bg-raised hover:text-ink'
  return (
    <div className="lg:grid lg:min-h-dvh lg:grid-cols-[15rem_1fr]">
      <a href="#main" className="sr-only z-50 rounded-lg bg-brand px-4 py-2 text-brand-ink focus:not-sr-only focus:fixed focus:left-3 focus:top-3">{t('nav.skip')}</a>
      <header className="flex min-h-14 items-center border-b bg-surface px-4 py-1 lg:hidden">
        <Brand />
        <button type="button" aria-label={t('platform.palette.title')} aria-haspopup="dialog" className={cn(iconButton, 'ml-auto')} onClick={openPalette}><Search /></button>
        <button type="button" aria-expanded={open} aria-controls="nav" aria-label={t('nav.menu')} className={iconButton} onClick={() => setOpen(!open)}>{open ? <X /> : <Menu />}</button>
      </header>
      <aside id="nav" className={cn('flex-col border-r bg-surface lg:sticky lg:top-0 lg:flex lg:h-dvh', open ? 'flex' : 'hidden')}>
        <div className="hidden px-5 py-5 lg:block"><Brand /></div>
        <div className="hidden px-3 pb-3 lg:block"><PaletteButton /></div>
        {/* relative: words for screen readers lie outside the flow, and would make the page as long as the menu. */}
        <nav aria-label={t('nav.main')} className="relative flex-1 scroll-py-4 space-y-3 overflow-y-auto px-3 pb-4 max-lg:pt-4">
          {groups.map((g) => (
            <details key={g.label} open={!g.quiet || g.items.some((i) => i.to === current)} className="group">
              <summary className="flex cursor-pointer list-none items-center justify-between rounded-lg px-3 py-1.5 text-[13px] text-muted hover:text-ink [&::-webkit-details-marker]:hidden">
                <h2>{t(g.label)}</h2><ChevronDown aria-hidden className="size-4 -rotate-90 transition-transform group-open:rotate-0" />
              </summary>
              <ul>{g.items.map(({ to, label, title, icon: Icon, apart }) => (
                <li key={to} className={cn(apart && 'mt-1.5 border-t pt-1.5')}><Link to={to as '/'} aria-current={to === current ? 'page' : undefined} activeOptions={{ exact: true, includeSearch: false }} className={cn('flex items-center gap-2.5 rounded-lg px-3 py-1.5 hover:bg-raised', to === current && 'bg-brand-soft font-medium')}><Icon className="size-4.5 shrink-0" />{title ?? t(label)}{to === '/portal/notes' && unread > 0 && <span className="ml-auto rounded-md bg-brand px-1.5 text-[13px] font-medium text-brand-ink">{t('members.note.unread', { count: unread })}</span>}</Link></li>
              ))}</ul>
            </details>
          ))}
          <MenuLinks />
        </nav>
        <div className="border-t p-3">
          <Link to={account.to as '/'} aria-label={`${t(account.label)}: ${me.name || me.username}`} className="mb-2 block rounded-lg px-3 py-1.5 hover:bg-raised"><span className="block truncate font-medium">{me.name || me.username}</span><span className="block truncate text-[13px] text-muted">{me.memberName}</span></Link>
          <div className="pb-2 empty:hidden"><MemberSwitch /></div>
          <div className="flex items-center gap-1">
            <button type="button" aria-label={t('theme.toggle')} className={iconButton} onClick={() => setTheme(document.documentElement.classList.contains('dark') ? 'light' : 'dark')}><Sun className="size-5 dark:hidden" /><Moon className="hidden size-5 dark:block" /></button>
            <button type="button" className={iconButton} lang={i18n.language === 'zh' ? 'en' : 'zh-CN'} onClick={() => void i18n.changeLanguage(i18n.language === 'zh' ? 'en' : 'zh')}>{i18n.language === 'zh' ? 'English' : '中文'}</button>
            <button type="button" aria-label={t('session.signOut')} className={cn(iconButton, 'ml-auto')} disabled={signOut.isPending} onClick={() => askBeforeLeaving(() => signOut.mutate())}><LogOut className="size-5" /></button>
          </div>
        </div>
      </aside>
      <div className="flex min-w-0 flex-col">
        <ActingBanner me={me} />
        <main id="main" tabIndex={-1} className="p-4 outline-none sm:p-8"><ClosedToMembers fn={pages.find((p) => p.to === current)?.needs} /><Outlet /></main>
        <SiteFooter className="mt-auto px-4 pb-6 sm:px-8" />
      </div>
      <CommandPalette pages={pages} />
    </div>
  )
}
