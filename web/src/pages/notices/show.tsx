import { useRouter } from '@tanstack/react-router'
import { ChevronDown, ExternalLink, Link as LinkIcon, Mail, Megaphone } from 'lucide-react'
import { type ReactNode, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { destination } from '@/lib/markdown'
import { useSite } from '@/lib/site'
import { inLanguage } from '@/pages/content/data'
import { Markdown } from '@/pages/content/markdown'
import { type MenuLink, type Place, useNotices } from '@/pages/notices/data'
import { inOneLine } from '@/pages/notices/line'
import { PageLink } from '@/ui/link'

/** What the exchange has written for a place, or nothing. */
export function SiteNotice({ place, className }: { place: Exclude<Place, 'footer'>; className?: string }) {
  const { t, i18n } = useTranslation()
  const name = useSite()
  const words = useNotices()?.notices[place]
  if (!words) return null
  const { text, lang } = inLanguage(words, i18n.language)
  return (
    <section aria-label={t('notices.from', { name })} className={cn('flex gap-3 rounded-lg border bg-raised px-4 py-3', className)}>
      <Megaphone aria-hidden className="mt-0.5 size-4.5 shrink-0 text-muted" />
      <NoticeBody text={text} lang={lang} />
    </section>
  )
}
/** Smaller than a page of its own, and without pictures. */
export const NoticeBody = ({ text, lang, draft }: { text: string; lang?: string; draft?: boolean }) => <div lang={lang} dir="auto" className="min-w-0 flex-1 *:space-y-2 *:text-sm"><Markdown text={text} at="" files={[]} draft={draft} /></div>

/** The line of the exchange below a page. */
export function SiteFooter({ className }: { className?: string }) {
  const { i18n } = useTranslation()
  const words = useNotices()?.notices.footer
  if (!words) return null
  const { text, lang } = inLanguage(words, i18n.language)
  return <footer className={cn('text-muted *:*:text-[13px]', className)}><NoticeBody text={inOneLine(text)} lang={lang} /></footer>
}

type Shown = { id: number; label: string; lang?: string; href: string; /** A page of this interface. */ page: boolean; icon: typeof LinkIcon; outside: boolean }
/** The links of the exchange that this reader may see. One that leads nowhere is left out. */
export function useMenuLinks(): Shown[] {
  const { i18n } = useTranslation()
  const router = useRouter()
  const links = useNotices()?.links
  return useMemo(() => (links ?? []).flatMap((l: MenuLink) => {
    const to = destination(l.url)
    if (!to) return []
    const { text, lang } = inLanguage(l.label, i18n.language)
    // Only the server knows files and links of the older system. The router sends them to a route that takes any address.
    const [, , route] = to.inside ? router.getMatchedRoutes(to.href.replace(/[?#].*/, '')) : []
    const mail = to.href.startsWith('mailto:')
    return [{ id: l.id, label: text, lang, href: to.href, page: !!route && !route.fullPath.endsWith('$'), outside: !to.inside && !mail, icon: mail ? Mail : to.inside ? LinkIcon : ExternalLink }]
  }), [links, i18n.language, router])
}
function Follow({ link: l, className, children }: { link: Shown; className: string; children: ReactNode }) {
  className = cn('relative', className) // or the words of Name for screen readers make the page behind a long menu longer
  if (l.page) return <PageLink to={l.href} className={className}>{children}</PageLink>
  return <a href={l.href} className={className} title={l.outside ? l.href : undefined} {...(l.outside ? { target: '_blank', rel: 'noreferrer noopener' } : {})}>{children}</a>
}
/** The name cannot turn the text around it, whatever characters it holds. */
const Name = ({ link: l }: { link: Shown }) => {
  const { t } = useTranslation()
  return <><bdi lang={l.lang} className="min-w-0 wrap-anywhere">{l.label}</bdi>{l.outside && <span className="sr-only"> ({t('notices.links.newTab')})</span>}</>
}

/** A group of its own in the menu, so that nobody takes these links for pages of the platform. */
export function MenuLinks() {
  const { t } = useTranslation()
  const links = useMenuLinks()
  if (links.length === 0) return null
  return (
    <details open className="group">
      <summary className="flex cursor-pointer list-none items-center justify-between rounded-lg px-3 py-1.5 text-[13px] text-muted hover:text-ink [&::-webkit-details-marker]:hidden">
        <h2>{t('notices.links.title')}</h2><ChevronDown aria-hidden className="size-4 -rotate-90 transition-transform group-open:rotate-0" />
      </summary>
      <ul>{links.map((l) => <li key={l.id}><Follow link={l} className="flex items-center gap-2.5 rounded-lg px-3 py-1.5 hover:bg-raised"><l.icon className="size-4.5 shrink-0" /><Name link={l} /></Follow></li>)}</ul>
    </details>
  )
}
/** The same for visitors, behind a line at the end of the row at the top. */
export function PublicMenuLinks() {
  const { t } = useTranslation()
  const links = useMenuLinks()
  if (links.length === 0) return null
  return <div role="group" aria-label={t('notices.links.title')} className="ml-1 flex gap-1 border-l pl-2 lg:flex-wrap">{links.map((l) => <Follow key={l.id} link={l} className="flex items-center gap-1.5 rounded-lg px-2.5 py-1.5 whitespace-nowrap hover:bg-raised"><Name link={l} />{l.outside && <ExternalLink aria-hidden className="size-3.5 text-muted" />}</Follow>)}</div>
}
