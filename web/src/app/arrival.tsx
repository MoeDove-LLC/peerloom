import { useRouterState } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { pages } from '@/app/pages'
import { useNamed } from '@/lib/named'
import { remember } from '@/lib/recent'
import { useSite } from '@/lib/site'
import { recordPath, sectionOf, titleOf } from '@/lib/title'
import { announce } from '@/ui/messages'

/** Gives every page its browser title, and tells people who do not see the screen that they have arrived. */
export function Arrival() {
  const { t } = useTranslation()
  const named = useNamed()
  const { path, pathname, missing } = useRouterState({
    select: (s) => { const m = s.matches.at(-1); return { path: m?.fullPath as string | undefined, pathname: m?.pathname ?? '', missing: s.matches.some((x) => x.status === 'notFound' || (x as { globalNotFound?: boolean }).globalNotFound === true) } },
    structuralSharing: true,
  })
  // A page above the reader's role looks like one that does not exist, here as well.
  const page = missing ? undefined : pages.find((p) => p.path === path)
  const section = page && sectionOf(page.path, pages)
  const own = page ? page.title ?? page.nav?.label : path === '/login' ? 'session.title' : 'page.missing'
  const title = titleOf({ object: missing ? undefined : named, own: own && t(own), section: section && t(section.nav!.label), site: useSite() })
  const now = useRef(title)
  useEffect(() => { document.title = now.current = title }, [title])

  const record = page && recordPath(page.path, pathname, pages)
  useEffect(() => { if (record && named && section) remember({ href: record, title: named, section: section.path }) }, [record, named, section])

  const before = useRef<{ pathname: string; heading?: string }>({ pathname })
  useEffect(() => {
    const old = before.current
    if (old.pathname === pathname) return
    before.current = { pathname }
    const started = Date.now()
    let timer: ReturnType<typeof setTimeout>
    const arrive = () => {
      const main = document.getElementById('main') ?? document.querySelector('main')
      const heading = main?.querySelector<HTMLElement>('h1')
      const at = document.activeElement
      // Records are loaded first, and their name is the heading.
      if (!heading && Date.now() - started < 3000) { timer = setTimeout(arrive, 100); return }
      before.current.heading = heading?.textContent ?? undefined
      if (at?.closest('[role=dialog], [role=alertdialog]')) return
      // A field that wants the cursor keeps it, and so does a tab that was just chosen.
      if (at && at !== document.body && main?.contains(at) && at !== main) { announce(now.current); return }
      if (heading) heading.tabIndex = -1
      ;(heading ?? main)?.focus({ preventScroll: true })
      if (!heading || heading.textContent === old.heading) announce(now.current)
      if (heading) stay(heading)
    }
    // The heading may be drawn once more when the record is there, and the focus would go with the old one.
    const stay = (heading: HTMLElement) => {
      if (Date.now() - started > 3000) return
      timer = setTimeout(() => (heading.isConnected ? stay(heading) : document.activeElement === document.body && arrive()), 100)
    }
    timer = setTimeout(arrive, 0)
    return () => clearTimeout(timer)
  }, [pathname])
  return null
}
