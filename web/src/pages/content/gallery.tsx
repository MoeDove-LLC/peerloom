import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useClosedToMembers } from '@/lib/functions'
import type { Logo } from '@/lib/site'
import { ClosedLogos } from '@/pages/content/logo'
import type { MembersSearch } from '@/pages/members/list'
import { Await, Card } from '@/pages/members/parts'
import { query } from '@/pages/members/text'
import { Button } from '@/ui/button'
import { filtered, unfiltered } from '@/ui/filters'
import { PageLink } from '@/ui/link'
import { LogoImage } from '@/ui/logo'
import { Empty } from '@/ui/notice'

const SIZE = 60
type Reply = { items: { id: number; name: string; logo: Logo }[]; total: number; without: number }

/** The member list as a wall of logos, to see which of them do not work on a light or on a dark page. */
export function LogoGallery({ state, onState }: { state: MembersSearch; onState: (s: MembersSearch) => void }) {
  const { t } = useTranslation()
  const { view: _, bg, ...rest } = state
  const asked = query({ ...rest, size: SIZE })
  const list = useQuery({ queryKey: ['members', 'logos', asked], queryFn: ({ signal }) => api<Reply>(`/members/logos${asked}`, { signal }), placeholderData: keepPreviousData })
  const closed = useClosedToMembers().includes('logos')
  const dark = bg === 'dark'
  const page = state.page ?? 1
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <div role="group" aria-label={t('content.gallery.ground')} className="flex gap-1">
          {([undefined, 'dark'] as const).map((v) => <Button key={v ?? 'light'} kind={bg === v ? 'plain' : 'quiet'} aria-pressed={bg === v} onClick={() => onState({ ...state, bg: v })}>{t(v ? 'content.gallery.dark' : 'content.gallery.light')}</Button>)}
        </div>
        {list.data && list.data.total > 0 && <p className="text-muted">{t('content.gallery.count', { count: list.data.total })}{list.data.without > 0 && ` · ${t('content.gallery.without', { count: list.data.without })}`}</p>}
      </div>
      {list.data && list.data.total > 0 && <p className="text-[13px] text-muted">{t('content.gallery.about')}</p>}
      {closed && <ClosedLogos />}
      <Await of={list}>{({ items, total }) => (total > 0 ? (
        <>
          <ul aria-label={t('content.gallery.title')} aria-busy={list.isPlaceholderData} className={cn('grid gap-4 min-[440px]:grid-cols-2 md:grid-cols-3 xl:grid-cols-4', list.isPlaceholderData && 'opacity-60')}>{items.map((m) => (
            <li key={m.id} className="min-w-0"><PageLink to={`/members/${m.id}`} className="flex h-full flex-col overflow-hidden rounded-xl border bg-surface hover:border-brand">
              <span className={cn('flex h-28 items-center justify-center p-4', dark ? 'bg-[#1b2b2c] text-white' : 'bg-white text-black')}><LogoImage bare logo={m.logo} alt="" className="max-h-20 max-w-full" otherwise={<span className="text-[13px]">{t('content.logo.lost')}</span>} /></span>
              <span className="border-t px-4 py-2.5 font-medium wrap-anywhere">{m.name}</span>
            </PageLink></li>
          ))}</ul>
          {total > SIZE && (
            <nav aria-label={t('list.pages')} className="flex flex-wrap items-center justify-between gap-2 text-muted">
              <span>{t('list.range', { from: (page - 1) * SIZE + 1, to: Math.min(page * SIZE, total), total })}</span>
              <span className="flex gap-2"><Button disabled={page <= 1} onClick={() => onState({ ...state, page: page - 1 })}>{t('list.previous')}</Button><Button disabled={page * SIZE >= total} onClick={() => onState({ ...state, page: page + 1 })}>{t('list.next')}</Button></span>
            </nav>
          )}
        </>
      ) : (
        <Card>{filtered(state, ['view', 'bg'])
          ? <Empty title={t('content.gallery.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => onState(unfiltered(state, ['view', 'bg']))}>{t('list.clear')}</Button>} />
          : <Empty title={t('content.gallery.empty')} hint={t('content.gallery.emptyHint')} />}</Card>
      ))}</Await>
    </>
  )
}
