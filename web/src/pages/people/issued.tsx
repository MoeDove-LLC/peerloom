import { useQuery } from '@tanstack/react-query'
import { type ReactNode, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useSession } from '@/lib/session'
import { Notice } from '@/ui/notice'
import { RoleName, When } from './kit'
import { type Change, lapsing, withdrawing } from './lapsing'
import type { Invitation, Page, User } from './model'

/**
 * For a dialog that takes access away: the open invitations the person sent and
 * can no longer stand behind. All are ticked at first, since one of them may lead
 * to another mailbox of the same person. `list` goes into the dialog, `query` to
 * the address of the request, and the button waits for `ready`.
 */
export function useIssued(user: User, change: Change): { ready: boolean; query: string; list: ReactNode } {
  const [kept, setKept] = useState<ReadonlySet<number>>(new Set())
  const found = useQuery({ queryKey: ['invitations', 'by', user.id], queryFn: ({ signal }) => api<Page<Invitation>>(`/invitations?by=${user.id}&size=200`, { signal }) })
  const mine = lapsing(found.data?.items ?? [], user.memberships, change)
  const keep = (id: number, on: boolean) => setKept((old) => { const next = new Set(old); if (on) next.add(id); else next.delete(id); return next })
  return {
    ready: !found.isPending, query: withdrawing(mine, kept),
    list: <Issued name={user.name || user.username} offers={mine} more={(found.data?.total ?? 0) - (found.data?.items.length ?? 0)} state={found.isPending ? 'pending' : found.isError ? 'failed' : 'found'} kept={kept} onKeep={keep} look={() => { setKept(new Set()); void found.refetch() }} />,
  }
}

function Issued({ name, offers, more, state, kept, onKeep, look }: { name: string; offers: Invitation[]; more: number; state: 'pending' | 'failed' | 'found'; kept: ReadonlySet<number>; onKeep: (id: number, on: boolean) => void; look: () => void }) {
  const { t } = useTranslation()
  const all = useSession()?.role === 'operator'
  // A dialog that opens again starts afresh, and somebody may have sent another one since the account was opened.
  useEffect(look, [])
  if (state === 'pending') return <p role="status">{t('people.issued.checking')}</p>
  if (state === 'failed') return <Notice tone="warn">{t('people.issued.failed')}</Notice>
  if (offers.length === 0) return null
  return (
    <fieldset className="space-y-2 rounded-lg border p-3 text-ink">
      <legend className="px-1 font-medium">{t('people.issued.title', { name })}</legend>
      <ul className="max-h-48 space-y-1.5 overflow-y-auto">{offers.map((o) => (
        <li key={o.id}><label className="flex cursor-pointer items-start gap-2.5">
          <input type="checkbox" className="mt-0.5 size-4 shrink-0 accent-brand" aria-label={t('people.issued.item', { email: o.email })} checked={!kept.has(o.id)} onChange={(e) => onKeep(o.id, !e.target.checked)} />
          <span className="min-w-0"><span className="block break-words">{o.email}</span><span className="flex flex-wrap gap-x-3 text-[13px] text-muted">{all && <span>{o.memberName}</span>}<RoleName role={o.role} /><span>{t('people.invite.until')} <When at={o.expiresAt} /></span></span></span>
        </label></li>
      ))}</ul>
      <p className="text-[13px] text-muted">{t('people.issued.hint')}</p>
      {more > 0 && <p className="text-[13px] text-warn">{t('people.issued.more', { count: more })}</p>}
    </fieldset>
  )
}
