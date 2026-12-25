import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { BellRing, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useLocked } from '@/pages/people/account'
import { Block, Failure, Wait } from '@/pages/people/kit'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { PageLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'

type Wish = 'all' | 'watched' | 'none'
type Watched = { id: number; name: string; memberId: number; member: string }
type Notices = { noteMail: Wish; members: Watched[]; notes: Watched[]; off: '' | 'kind' | 'mail' | 'addresses' }
const noticesQuery = queryOptions({ queryKey: ['account', 'notices'], queryFn: ({ signal }) => api<Notices>('/account/notices', { signal }) })

/** Account page of an operator: which notes come by mail. */
export function NoteMail() {
  const { t } = useTranslation()
  const notices = useQuery(noticesQuery)
  return <Block title={t('post.notices.title')} intro={t('post.notices.intro')}><Wait query={notices}>{(n) => <Wishes value={n} />}</Wait></Block>
}

function Wishes({ value: n }: { value: Notices }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const client = useQueryClient()
  const save = useMutation({ mutationFn: (noteMail: Wish) => api<Notices>('/account/notices', { method: 'PUT', body: { noteMail } }), onSuccess: (r) => { client.setQueryData(noticesQuery.queryKey, r); say(t('post.notices.saved')) } })
  const wish = save.isPending ? save.variables : n.noteMail
  return (
    <div className="space-y-4">
      {n.off && <Notice tone="warn">{t(`post.notices.off.${n.off}`)}</Notice>}
      <Failure error={save.error} />
      <div data-instant><Radios label={t('post.notices.which')} name="noteMail" value={wish} onChange={(v) => save.mutate(v as Wish)} options={(['all', 'watched', 'none'] as const).map((v) => ({ value: v, label: t(`post.notices.${v}`), hint: t(`post.notices.${v}Hint`), disabled: locked || save.isPending }))} /></div>
      {wish === 'watched' && <List value={n} />}
    </div>
  )
}

function List({ value: n }: { value: Notices }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const watch = useWatch()
  const rows = [
    ...n.members.map((w) => ({ ...w, path: `/members/${w.id}/watch`, text: t('post.notices.every', { member: w.member }) })),
    ...n.notes.map((w) => ({ ...w, path: `/member-notes/${w.id}/watch`, text: t('post.notices.one', { title: w.name, member: w.member }) })),
  ]
  return (
    <div className="border-t pt-4"><h3 className="font-medium">{t('post.notices.list')}</h3>
      <Failure error={watch.error} />
      {rows.length === 0 ? <p className="text-muted">{t('post.notices.nothing')}</p> : (
        <ul className="divide-y divide-line">{rows.map((w) => (
          <li key={w.path} className="flex items-center justify-between gap-3 py-1.5"><PageLink to={`/members/${w.memberId}/notes`} className="min-w-0 break-words text-brand hover:underline">{w.text}</PageLink>
            <Button kind="quiet" disabled={locked || watch.isPending} aria-label={t('post.notices.stopLabel', { what: w.text })} onClick={() => watch.mutate({ path: w.path, watching: false })}><X className="size-4" />{t('post.notices.stop')}</Button></li>
        ))}</ul>
      )}
    </div>
  )
}

function useWatch() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ path, watching }: { path: string; watching: boolean }) => api<void>(path, { method: 'PUT', body: { watching } }),
    onSettled: () => Promise.all([client.invalidateQueries({ queryKey: noticesQuery.queryKey }), client.invalidateQueries({ queryKey: ['watching'] })]),
  })
}

/** Above the notes of a member: says what the reader gets by mail, and lets them choose the whole member. */
export function WatchMember({ member }: { member: number }) {
  const { t } = useTranslation()
  const { mode, off, watching } = useWatching(member)
  if (mode === undefined) return null
  return (
    <div className="mr-auto flex flex-wrap items-center gap-x-3 gap-y-1">
      <p className="text-muted">{t(`post.watch.${off || mode}`)} {off !== 'kind' && off !== 'mail' && <PageLink to="/account">{t('post.watch.change')}</PageLink>}</p>
      {mode === 'watched' && !off && watching && <Toggle path={`/members/${member}/watch`} on={watching.member} label={t('post.watch.member')} />}
    </div>
  )
}

/** On one note. Not needed when all notes of the member are watched. */
export function WatchNote({ member, id, title }: { member: number; id: number; title: string }) {
  const { t } = useTranslation()
  const { mode, off, watching } = useWatching(member)
  if (mode !== 'watched' || off || !watching || watching.member) return null
  return <Toggle path={`/member-notes/${id}/watch`} on={watching.notes.includes(id)} label={t('post.watch.note', { title })} short />
}

function useWatching(member: number) {
  const notices = useQuery(noticesQuery)
  const mode = notices.data?.noteMail
  const watching = useQuery({ queryKey: ['watching', member], enabled: mode === 'watched', queryFn: ({ signal }) => api<{ member: boolean; notes: number[] }>(`/members/${member}/watch`, { signal }) })
  return { mode, off: notices.data?.off ?? '', watching: watching.data }
}

function Toggle({ path, on, label, short }: { path: string; on: boolean; label: string; short?: boolean }) {
  const { t } = useTranslation()
  const locked = useLocked()
  const watch = useWatch()
  return (
    <button type="button" aria-pressed={on} aria-label={label} disabled={locked || watch.isPending} title={label} onClick={() => watch.mutate({ path, watching: !on })}
      className={`inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-lg px-2.5 disabled:opacity-50 ${on ? 'bg-brand-soft font-medium' : 'text-muted hover:bg-raised hover:text-ink'}`}>
      <BellRing aria-hidden className="size-4" />{on ? t('post.watch.on') : short ? t('post.watch.off') : label}
    </button>
  )
}
