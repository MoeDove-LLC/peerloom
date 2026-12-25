import { queryOptions, useMutation, useQuery } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { type Principal, startOver, useSession } from '@/lib/session'
import { Button } from '@/ui/button'
import { Notice } from '@/ui/notice'
import { askBeforeLeaving } from '@/ui/unsaved'
import { useText } from './kit'
import type { Account } from './model'

// What the sidebar and the sign-in page show from this module. It is loaded
// with every page, so it stays apart from the account pages.
export const accountQuery = queryOptions({ queryKey: ['account'], queryFn: ({ signal }) => api<Account>('/account', { signal }) })
export const useAccount = () => useQuery(accountQuery)

/** Compact switcher for the sidebar. Shows nothing to people with one member. */
export function MemberSwitch() {
  const { t } = useTranslation()
  const me = useSession()
  const account = useAccount()
  const go = useMutation({ mutationFn: (memberId: number) => api<void>('/session/member', { method: 'PUT', body: { memberId } }), onSuccess: () => startOver('/') })
  const members = account.data?.members.filter((m) => m.usable) ?? []
  if (!me || members.length < 2) return null
  return (
    <select aria-label={t('people.members.act')} value={go.isPending ? go.variables : me.memberId} disabled={go.isPending} onChange={(e) => { const id = Number(e.target.value); askBeforeLeaving(() => go.mutate(id)) }} className="h-9 w-full cursor-pointer rounded-lg border bg-surface px-2.5">
      {members.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
    </select>
  )
}

/** Stays on every page while an operator uses someone else's account. */
export function ActingBanner({ me }: { me: Principal }) {
  const { t } = useTranslation()
  const text = useText()
  const stop = useMutation({ mutationFn: () => api<void>('/session/acting', { method: 'DELETE' }), onSuccess: () => startOver('/people') })
  if (!me.actorId) return null
  return (
    <div role="status" className="flex flex-wrap items-center justify-between gap-3 border-b border-warn/40 bg-warn/10 px-4 py-2.5 sm:px-8">
      <p>{stop.isError ? text(stop.error) : t('people.act.banner', { name: me.name || me.username, member: me.memberName })}</p>
      <Button disabled={stop.isPending} onClick={() => askBeforeLeaving(() => stop.mutate())}>{t('people.act.stop')}</Button>
    </div>
  )
}

type Contact = { supportEmail: string; supportPhone: string }
/** Whom to ask, as links where the reader's device can use them. */
export function SupportContact({ contact: c }: { contact: Contact }) {
  const line = 'font-medium text-brand underline-offset-4 hover:underline'
  if (!c.supportEmail && !c.supportPhone) return null
  return <p className="flex flex-wrap gap-x-4 gap-y-1">{c.supportEmail && <a className={line} href={`mailto:${c.supportEmail}`}>{c.supportEmail}</a>}{c.supportPhone && <a className={line} href={`tel:${c.supportPhone.replace(/[^+\d]/g, '')}`}>{c.supportPhone}</a>}</p>
}

type Weak = Contact & { mail: boolean; staff: boolean }
/** How to go on when a password from the earlier platform is right but breaks the rules here. */
export const weakPassword = (e: unknown) => (e instanceof ApiError && e.code === 'weak_password' ? (e.details as Weak) : null)
export function WeakPassword({ next, username }: { next: Weak; username: string }) {
  const { t } = useTranslation()
  return (
    <Notice tone="warn">
      <div className="space-y-2">
        <p className="font-medium">{t('people.weak.title')}</p>
        <p>{t('people.weak.intro')}</p>
        {next.mail && <p>{t('people.weak.mailed')}</p>}
        <p>{t(`people.weak.${next.staff ? (next.mail ? 'staffMail' : 'staffNoMail') : next.mail ? 'late' : 'noMail'}`)}</p>
        {next.staff ? <output aria-label={t('people.weak.command')} className="block select-all [overflow-wrap:anywhere] rounded-lg border bg-surface px-3 py-2 font-mono text-[13px]">sudo peerloom-run user set-password {/[^\w.@+-]/.test(username) ? `'${username.replaceAll("'", "'\\''")}'` : username}</output> : <SupportContact contact={next} />}
      </div>
    </Notice>
  )
}

/** Goes below the sign-in form: the way out for each of its two steps. */
export function SignInHelpLinks({ pending, next }: { pending: boolean; next?: string }) {
  const { t } = useTranslation()
  const router = useRouter()
  const to = pending ? `/login/recovery-code${next ? `?next=${encodeURIComponent(next)}` : ''}` : '/password/forgot'
  return <p className="mt-5"><a href={to} className="text-brand underline-offset-4 hover:underline" onClick={(e) => { e.preventDefault(); router.history.push(to) }}>{t(pending ? 'people.recovery.offer' : 'people.forgot.offer')}</a></p>
}
