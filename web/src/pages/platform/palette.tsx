import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { Command } from 'cmdk'
import {
  AtSign, Cable, CircleUser, Contact, EthernetPort, File, FileText, Globe, History, Languages, LogOut, type LucideIcon, Mail, MapPin, Moon, Network, Plug, Router, ScanSearch, Search, Server, Tag, Users,
} from 'lucide-react'
import { Dialog } from 'radix-ui'
import { type ComponentType, type KeyboardEvent, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { actionsFor } from '@/app/actions'
import { pages as registered } from '@/app/pages'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { fits, without } from '@/lib/match'
import { useFunctions } from '@/lib/functions'
import { recent, remember } from '@/lib/recent'
import { sectionOf } from '@/lib/title'
import { useSession, useSignOut } from '@/lib/session'
import { setTheme } from '@/lib/theme'
import { useMenuLinks } from '@/pages/notices/show'
import { type Target, usePlaces } from '@/pages/platform/links'
import { Ago, useProblem } from '@/pages/platform/parts'
import { useReturnFocus } from '@/ui/focus'
import { addressOf } from '@/ui/link'
import { askBeforeLeaving } from '@/ui/unsaved'

type Hit = { type: string; id: number; title: string; titleZh?: string; detail: string[]; state?: string; seen?: string; slug?: string; memberId?: number; portId?: number; switchId?: number; vlanId?: number }
type Result = { query: string; groups: { type: string; items: Hit[] }[] }
export type PalettePage = { to: string; label: string; title?: string; /** Where it stands in the menu. */ group?: string; words?: string; icon: ComponentType<{ className?: string }> }
type Entry = { key: string; title: string; detail?: string[]; state?: string; seen?: string; icon: ComponentType<{ className?: string }>; mono?: boolean; target?: Target; run?: () => void; /** Leaves the palette open. */ stays?: boolean }

const icons: Record<string, LucideIcon> = {
  address: Network, subnet: Network, mac: Tag, cross_connect: Cable, member: Users, port: EthernetPort, switch_port: EthernetPort, switch: Server, router: Router, vlan: Globe,
  user: CircleUser, contact: Contact, facility: MapPin, rack: Server, panel: Cable, document: File, mail: Mail, page: FileText,
}
const technical = new Set(['address', 'subnet', 'mac', 'cross_connect', 'switch_port'])
/** What the lookup page can answer: an AS number, a whole address or a prefix. */
const routable = /^(as ?)?\d{1,10}$|^\d{1,3}(\.\d{1,3}){3}(\/\d{1,2})?$|^[\da-f]{1,4}(:[\da-f]{0,4}){2,7}(\/\d{1,3})?$/i
const OPEN = 'peerloom:palette'
export const openPalette = () => window.dispatchEvent(new Event(OPEN))
/** Words in front of or behind a search that say what is meant: "vlan 100". */
const kinds: [string, string[]][] = [
  ['member customer 会员 客户', ['member']], ['port ports interface 端口 接口', ['port', 'switch_port']], ['vlan vlans', ['vlan']], ['switch switches 交换机', ['switch', 'switch_port']],
  ['router routers 路由器', ['router']], ['cross-connect xconnect xc cable 跳线 线缆', ['cross_connect']], ['user person people 用户', ['user']], ['contact 联系人', ['contact']],
  ['facility site 机房', ['facility']], ['rack cabinet 机柜', ['rack']], ['panel 配线架', ['panel']], ['document file 文档 文件', ['document']], ['page 页面', ['page']], ['mac', ['mac']], ['ip address 地址', ['address', 'subnet']],
]

const mac = /Mac|iPhone|iPad/.test(navigator.platform)

/** Looks like a search field, opens the palette. */
export function PaletteButton({ className }: { className?: string }) {
  const { t } = useTranslation()
  return (
    <button type="button" aria-haspopup="dialog" aria-keyshortcuts="Control+K Meta+K" onClick={openPalette} className={cn('flex h-9 w-full cursor-pointer items-center gap-2 rounded-lg border bg-canvas px-3 text-muted hover:bg-raised', className)}>
      <Search aria-hidden className="size-4" /><span className="truncate">{t('platform.palette.button')}</span>
      <kbd aria-hidden className="ml-auto font-mono text-[12px]">{mac ? '⌘K' : 'Ctrl K'}</kbd>
    </button>
  )
}

const typing = (e: Event) => e.target instanceof HTMLElement && (e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName))

/** Mount once, next to the page. pages are the entries the reader may open. */
export function CommandPalette({ pages }: { pages: PalettePage[] }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const back = useReturnFocus(open)
  useEffect(() => {
    const show = () => setOpen(true)
    const key = (e: globalThis.KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setOpen((o) => !o)
      } else if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey && !typing(e) && !document.querySelector('[role=dialog]')) {
        e.preventDefault()
        setOpen(true)
      }
    }
    window.addEventListener(OPEN, show)
    window.addEventListener('keydown', key)
    return () => { window.removeEventListener(OPEN, show); window.removeEventListener('keydown', key) }
  }, [])
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/40" />
        <Dialog.Content aria-describedby={undefined} onCloseAutoFocus={back} className="fixed inset-x-0 top-0 z-50 mx-auto flex max-h-dvh w-full max-w-2xl flex-col overflow-hidden border bg-surface shadow-2xl sm:top-[12vh] sm:max-h-[70vh] sm:w-[calc(100%-2rem)] sm:rounded-xl">
          <Dialog.Title className="sr-only">{t('platform.palette.title')}</Dialog.Title>
          <Finder pages={pages} close={() => setOpen(false)} />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function Finder({ pages, close }: { pages: PalettePage[]; close: () => void }) {
  const { t, i18n } = useTranslation()
  const { text: problem } = useProblem()
  const router = useRouter()
  const place = usePlaces()
  const signOut = useSignOut()
  const role = useSession()?.role
  const operator = role === 'operator'
  const [text, setText] = useState('')
  const [query, setQuery] = useState('')
  const [chosen, setChosen] = useState('')
  const eager = useRef(false) // Enter was pressed before the answer arrived
  const typed = text.trim().replace(/\s+/g, ' ')
  useEffect(() => { const timer = setTimeout(() => setQuery(typed), 150); return () => clearTimeout(timer) }, [typed])
  const search = useQuery({
    queryKey: ['search', query], queryFn: ({ signal }) => api<Result>(`/search?q=${encodeURIComponent(query)}`, { signal }),
    enabled: query !== '', placeholderData: keepPreviousData, staleTime: 10_000,
  })
  const settled = typed === query && !search.isPlaceholderData && !search.isFetching

  const target = (h: Hit): Target | undefined => {
    if (h.type === 'document') return { to: '/documents', params: {}, search: { q: h.title, ...(h.memberId ? { member: h.memberId } : {}) } }
    if ((h.type === 'address' || h.type === 'mac' || h.type === 'switch_port') && h.portId) return place('port', { id: h.portId, title: h.title })
    if (h.type === 'subnet' || h.state === 'not_listed') return place('vlan', { id: h.vlanId ?? h.id })
    return place(h.type, h)
  }
  const has = useFunctions()
  const known = useMemo(() => (role ? actionsFor(role, has) : []), [role, has])
  // "offboard heanet": the words of an action, and a member to take it for.
  const per = known.filter((a) => a.per).map((action) => ({ action, rest: typed === '' ? null : without(typed, action.words) }))
  const kind = kinds.map(([words, types]) => ({ types, rest: without(typed, words) })).find((k) => k.rest)
  const rest = per.find((x) => x.rest)?.rest ?? kind?.rest ?? ''
  const part = useQuery({
    queryKey: ['search', rest], queryFn: ({ signal }) => api<Result>(`/search?q=${encodeURIComponent(rest)}`, { signal }), enabled: rest !== '' && typed === query, staleTime: 10_000,
  })
  const about = (rest !== '' && part.data?.groups) || []

  const wanted = typed.toLowerCase()
  const matching = (list: (Entry & { words?: string })[]) => list.filter((e) => wanted === '' || e.title.toLowerCase().includes(wanted) || fits(typed, e.title) !== null || (e.words !== undefined && without(typed, e.words) === ''))
  const go = (label: string, to: string, icon: Entry['icon'], detail?: string[]): Entry => ({ key: `do:${label}:${to}`, title: label, detail, icon, target: addressOf(to) as unknown as Target })
  const hits = (g: Result['groups'][number]): { label: string; items: Entry[] } => ({
    label: t(`platform.type.${g.type}`),
    // A page of the exchange that is in the menu stands among the pages already.
    items: g.items.filter((h) => h.type !== 'page' || !places.some((p) => p.key === `page:/pages/${h.slug}`)).map((h, i) => ({ key: `${h.type}:${h.id}:${h.portId ?? ''}:${h.title}:${i}`, title: (i18n.language === 'zh' && h.titleZh) || h.title, detail: h.detail, state: h.state, seen: h.seen, icon: icons[h.type] ?? Search, mono: technical.has(h.type), target: target(h) })),
  })
  const found = typed === '' ? [] : (search.data?.groups ?? [])
  // Where the whole text finds nothing, what is left without the word for its kind may.
  const groups = found.length > 0 || !settled ? found : about.filter((g) => kind?.types.includes(g.type))

  // "New run" and "Add lines" say of what only together with their page. The six that stand first in the whole list need no such help.
  const sectionFor = (to: string) => { const page = sectionOf(to.replace(/[?#].*/, ''), registered); return page?.nav && t(page.nav.label) }
  const actions = matching(known.filter((a) => !a.per).map((a, i) => { const section = typed === '' && i < 6 ? undefined : sectionFor(a.to); return { ...go(t(a.label), a.to, a.icon, section ? [section] : undefined), words: a.words } }))
  const forOne: Entry[] = per.filter((x) => x.rest !== null).flatMap(({ action: a, rest }): Entry[] => {
    // Setting up a port has an entry of its own that does not ask for a member.
    if (rest === '') return known.some((x) => !x.per && x.label === a.label) ? [] : [{ key: `ask:${a.to}`, title: `${t(a.label)}…`, detail: [t('act.thenMember')], icon: a.icon, stays: true, run: () => setText(`${typed} `) }]
    return about.filter((g) => g.type === 'member').flatMap((g) => g.items.slice(0, 3)).map((m) => go(t('act.for', { action: t(a.label), name: m.title }), a.to.replace('$id', String(m.id)), a.icon, m.detail))
  })
  const setUp = known.find((a) => a.to === '/ports/new')
  const member = found[0]?.type === 'member' ? found[0].items[0] : undefined
  const free = found.find((g) => g.type === 'switch_port')?.items.find((h) => h.state === 'unused' && h.switchId)
  if (setUp && member) forOne.push(go(t('act.for', { action: t(setUp.label), name: member.title }), `/ports/new?member=${member.id}`, setUp.icon))
  if (setUp && free) forOne.push(go(t('act.for', { action: t(setUp.label), name: free.title }), `/ports/new?switch=${free.switchId}&switchPort=${free.id}`, Plug))
  const usual = matching([
    { key: 'theme', title: t('theme.toggle'), icon: Moon, words: 'dark light mode theme colour color 深色 浅色 暗色 主题 夜间', run: () => setTheme(document.documentElement.classList.contains('dark') ? 'light' : 'dark') },
    { key: 'language', title: i18n.language === 'zh' ? 'Switch to English' : '切换为中文', icon: Languages, words: 'language english chinese switch to 语言 英文 中文 英语 切换', run: () => void i18n.changeLanguage(i18n.language === 'zh' ? 'en' : 'zh') },
    { key: 'sign-out', title: t('session.signOut'), icon: LogOut, words: 'sign out signout log out logout exit 退出 登出 注销', run: () => askBeforeLeaving(() => signOut.mutate()) },
  ])
  // "Reports" alone does not say about what, so the group of the menu stands below. "traffic", "traffic reports" and the older name of a page find it as well.
  const inMenu = pages.map((p) => ({ key: `page:${p.to}`, title: p.title ?? t(p.label), detail: typed && p.group ? [t(p.group)] : undefined, other: p.words, icon: p.icon, target: { to: p.to, params: {}, search: {} } }))
  const named = matching(inMenu)
  const places = [...named, ...inMenu.filter((e) => typed && !named.includes(e) && (e.detail?.[0]!.toLowerCase() === wanted || (typed.includes(' ') && fits(typed, `${e.detail?.[0]} ${e.title}`) !== null) || (e.other && without(typed, e.other, true) === '')))]
  const seen: Entry[] = recent().flatMap((r) => {
    const page = registered.find((p) => p.path === r.section)
    return !has(page?.needs) ? [] : { key: `recent:${r.href}`, title: r.title, detail: page?.nav && [t(page.nav.label)], icon: page?.nav?.icon ?? History, target: addressOf(r.href) as unknown as Target }
  })
  const sites = matching(useMenuLinks().map((l) => ({ key: `site-link:${l.id}`, title: l.label, detail: l.outside ? [l.href] : undefined, icon: l.icon, ...(l.page ? { target: addressOf(l.href) as unknown as Target } : { run: () => { if (l.outside) window.open(l.href, '_blank', 'noopener'); else location.assign(l.href) } }) })))
  // Half a word is rather the beginning of a name: those come first then.
  const meant = actions.some((e) => without(typed, known.find((a) => e.key.endsWith(`:${a.to}`))?.words ?? '', true) === '') || forOne.length > 0
  const doing = { label: t('platform.palette.actions'), items: [...actions, ...forOne.filter((e, i) => forOne.findIndex((x) => x.key === e.key) === i)] }
  const sections: { label: string; items: Entry[] }[] = [
    ...(typed === '' ? [{ label: t('platform.palette.recent'), items: seen }, { label: t('platform.palette.actions'), items: actions.slice(0, 6) }, { label: t('platform.palette.pages'), items: places }, { label: t('notices.links.title'), items: sites }, { label: t('act.more'), items: [...actions.slice(6), ...usual] }]
      : [{ label: t('platform.palette.pages'), items: places }, ...(meant && !member && !free ? [doing] : []), ...groups.map(hits), ...(meant && !member && !free ? [] : [doing]), { label: t('notices.links.title'), items: sites }]),
    ...(routable.test(typed) ? [{ label: t('peering.lookup.title'), items: [{ key: 'lookup', title: typed, detail: [t('peering.lookup.intro')], icon: ScanSearch, mono: true, target: place('lookup', { id: 0, title: typed }) }] }] : []),
    ...(typed === '' ? [] : [{ label: t('act.more'), items: usual }]),
  ].filter((s) => s.items.length > 0)
  const entries = sections.flatMap((s) => s.items)

  const act = (e: Entry | undefined, newTab: boolean) => {
    if (!e || (!e.target && !e.run)) return
    const href = e.target && router.buildLocation(e.target as never).href
    if (e.target && href && /^[a-z_]+:\d/.test(e.key)) remember({ href, title: e.title, section: e.target.to.replace(/\/\$.*/, '') })
    if (href && newTab) {
      window.open(href, '_blank', 'noopener')
      return
    }
    if (e.stays) { e.run?.(); return }
    close()
    if (e.target) void router.navigate(e.target as never)
    else e.run?.()
  }
  const first = groups[0] && entries.find((e) => e.key.startsWith(`${groups[0]!.type}:`))
  useEffect(() => {
    if (eager.current && settled) {
      eager.current = false
      if (first) act(first, false)
    }
  })
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
    if (typed !== '' && !settled && places.length + actions.length + sites.length + usual.length === 0 && !search.isError) {
      e.preventDefault() // what is on screen answers an earlier question
      eager.current = true
    } else if (e.ctrlKey || e.metaKey) {
      e.preventDefault()
      act(entries.find((x) => x.key === chosen), true)
    }
  }
  const nothing = entries.length === 0 && !part.isFetching
  return (
    <Command shouldFilter={false} loop label={t('platform.palette.title')} value={chosen} onValueChange={setChosen} onKeyDown={onKeyDown} className="flex min-h-0 flex-col">
      <div className="flex items-center gap-3 border-b px-4">
        <Search aria-hidden className="size-5 shrink-0 text-muted" />
        <Command.Input autoFocus value={text} maxLength={200} onValueChange={(v) => { eager.current = false; setText(v) }} placeholder={t(operator ? 'platform.palette.placeholder' : 'platform.palette.placeholderMember')} className="h-13 min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-muted" />
        <Dialog.Close className="cursor-pointer rounded-lg px-2 py-1 text-muted hover:bg-raised">{t('action.close')}</Dialog.Close>
      </div>
      <p role="status" className="sr-only">{typed === '' ? '' : settled ? t('platform.palette.count', { count: entries.length }) : t('list.loading')}</p>
      <Command.List className="min-h-0 flex-1 overflow-y-auto p-2" aria-busy={!settled}>
        {typed !== '' && search.isError && <p role="alert" className="px-3 py-6 text-center text-bad">{problem(search.error)}</p>}
        {typed !== '' && !search.isError && settled && nothing && (
          <div className="px-3 py-6 text-center"><p className="font-medium">{t('platform.palette.none')}</p><p className="mx-auto max-w-md text-muted">{t(operator ? 'platform.palette.noneHint' : 'platform.palette.noneHintMember')}</p></div>
        )}
        {sections.map((s) => (
          <Command.Group key={s.label} heading={s.label} className={cn('[&_[cmdk-group-heading]]:px-3 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:pt-3 [&_[cmdk-group-heading]]:text-[13px] [&_[cmdk-group-heading]]:text-muted', !settled && typed !== '' && 'opacity-60')}>
            {s.items.map((e) => (
              <Command.Item key={e.key} value={e.key} onSelect={() => act(e, false)} onClick={(c) => { if (c.ctrlKey || c.metaKey) { c.stopPropagation(); act(e, true) } }}
                className="flex cursor-pointer items-center gap-3 rounded-lg px-3 py-2 data-[selected=true]:bg-brand-soft">
                <e.icon className="size-4.5 shrink-0 text-muted" />
                <span className="min-w-0 flex-1">
                  <span className={cn('block truncate font-medium', e.mono && 'font-mono text-[13px]')}>{e.title}</span>
                  {e.detail && e.detail.length > 0 && <span className="block truncate text-[13px] text-muted">{e.detail.join(' · ')}</span>}
                </span>
                {e.state && <span className="shrink-0 text-right text-[13px] text-muted">{t(`platform.state.${e.state}`, { defaultValue: e.state })}{e.seen && <span className="block"><Ago at={e.seen} /></span>}</span>}
                {!e.target && !e.run && <span className="sr-only">{t('platform.palette.noPage')}</span>}
              </Command.Item>
            ))}
          </Command.Group>
        ))}
        {typed === '' && operator && (
          <div className="px-3 pb-2 pt-4 text-[13px] text-muted">
            <p className="flex items-center gap-1.5"><AtSign aria-hidden className="size-3.5" />{t('platform.palette.examples')}</p>
            <p className="mt-1 flex flex-wrap gap-1.5">{['AS64500', '192.0.2.', '2001:db8::1', '00:1c:73', 'PPP-00042', 'sw1 eth12', '@anna', 'xc:', 'AS-SET'].map((x) => (
              <button key={x} type="button" className="cursor-pointer rounded-md border px-1.5 py-0.5 font-mono text-[12px] hover:bg-raised" onClick={() => setText(x)}>{x}</button>
            ))}</p>
          </div>
        )}
      </Command.List>
      <footer className="hidden items-center gap-4 border-t px-4 py-2 text-[13px] text-muted sm:flex">
        <span><kbd className="font-mono">↑↓</kbd> {t('platform.palette.move')}</span><span><kbd className="font-mono">↵</kbd> {t('platform.palette.open')}</span><span><kbd className="font-mono">{mac ? '⌘↵' : 'Ctrl ↵'}</kbd> {t('platform.palette.newTab')}</span>
        {typed === '' && seen.length > 0 && <span className="ml-auto flex items-center gap-1"><History aria-hidden className="size-3.5" />{t('platform.palette.recentNote')}</span>}
      </footer>
    </Command>
  )
}
