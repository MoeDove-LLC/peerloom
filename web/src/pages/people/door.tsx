import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRouter, useRouterState } from '@tanstack/react-router'
import { type ReactNode, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useOnce } from '@/lib/once'
import { type Principal, type Role, afterSignIn, sessionQuery, settled, startOver, useSession } from '@/lib/session'
import { DoorHead } from '@/ui/brand'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { useKeepFocus, useShowError } from '@/ui/focus'
import { Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { SiteFooter } from '@/pages/notices/show'
import { SupportContact } from './frame'
import { Failure, Go, Wait, useCodes, usePageState, values } from './kit'

/** Pages people reach before they are signed in, most of them from a message. Their steps replace each other, so the title of the next one takes the focus. */
export function Door({ title, intro, wide, children }: { title: string; intro?: ReactNode; wide?: boolean; children: ReactNode }) {
  const head = useRef<HTMLHeadingElement>(null)
  useKeepFocus(head, title)
  return (
    <main className="grid min-h-dvh place-items-center p-6">
      <div className={cn('w-full space-y-5', wide ? 'max-w-md' : 'max-w-sm')}>
        <DoorHead />
        <header className="space-y-1"><h1 ref={head} tabIndex={-1} className="text-2xl font-semibold tracking-tight outline-none">{title}</h1>{intro && <div className="text-muted">{intro}</div>}</header>
        {children}
        <SiteFooter className="pt-3" />
      </div>
    </main>
  )
}
export const link = 'text-brand underline-offset-4 hover:underline'
export function ToSignIn({ username }: { username?: string }) {
  const { t } = useTranslation()
  return <p><Go to="/login" state={{ username }} className={link}>{t('people.door.toSignIn')}</Go></p>
}
/**
 * A form with one field, such as a username. It looks like the others and shows
 * what was refused, but leaving it needs no question.
 */
function Short({ error, onSubmit, children }: { error: unknown; onSubmit: (v: Record<string, string>) => void; children: ReactNode }) {
  const el = useRef<HTMLFormElement>(null)
  const once = useOnce()
  useShowError(el, error)
  return <form ref={el} noValidate className="space-y-4" onSubmit={(e) => { e.preventDefault(); const v = values(e.currentTarget); once(() => onSubmit(v)) }}>{children}</form>
}
/** The secret part of a link. Browsers never send what follows "#". */
const useToken = () => useRouterState({ select: (s) => s.location.hash })

export function ForgotPage() {
  const { t } = useTranslation()
  const send = useMutation({ mutationFn: (v: Record<string, string>) => api<void>('/password/forgot', { body: v }) })
  const code = useCodes(send.error)
  // The same for every name, so it says nothing about accounts.
  if (send.error instanceof ApiError && send.error.code === 'mail_off') return <Door title={t('people.forgot.offTitle')} intro={t('people.forgot.off')}><SupportContact contact={send.error.details as Parameters<typeof SupportContact>[0]['contact']} /><ToSignIn /></Door>
  if (send.isSuccess) return <Door title={t('people.forgot.sentTitle')} intro={t('people.forgot.sent')}><Button onClick={() => send.reset()}>{t('people.forgot.again')}</Button><ToSignIn /></Door>
  return (
    <Door title={t('people.forgot.title')} intro={t('people.forgot.intro')}>
      <Short error={send.error} onSubmit={(v) => send.mutate(v)}>
        <Failure error={send.error} />
        <Field label={t('people.forgot.login')} name="login" autoComplete="username" autoCapitalize="none" autoFocus required error={code('login')} />
        <Button type="submit" kind="primary" className="w-full" disabled={send.isPending}>{t('people.forgot.submit')}</Button>
      </Short>
      <ToSignIn />
    </Door>
  )
}

/** Two equal entries before anything is sent; the server checks the rest. */
function useNewPassword(send: (v: Record<string, string>) => void) {
  const { t } = useTranslation()
  const [clash, setClash] = useState(false)
  return {
    clash,
    submit: (v: Record<string, string>) => { const { repeat, ...rest } = v; const differs = repeat !== v.password; setClash(differs); if (!differs) send(rest) },
    fields: (error?: string) => (
      <>
        <Field label={t('people.password.next')} name="password" type="password" autoComplete="new-password" required hint={t('people.password.rule')} error={error} />
        <Field label={t('people.password.repeat')} name="repeat" type="password" autoComplete="new-password" required error={clash ? t('people.field.repeat') : undefined} />
      </>
    ),
  }
}

export function ResetPage() {
  const { t } = useTranslation()
  const token = useToken()
  const form = useForm()
  const check = useQuery({ queryKey: ['reset', token], queryFn: () => api<{ username: string; first: boolean }>('/password/reset/check', { body: { token } }), staleTime: Infinity, retry: false })
  const save = useMutation({ mutationFn: (v: Record<string, string>) => api<{ username: string }>('/password/reset', { body: { token, password: v.password } }), onSuccess: () => form.reset() }) // the page says it
  const next = useNewPassword(save.mutate)
  const code = useCodes(save.error)
  if (save.isSuccess) return <Door title={t('people.reset.doneTitle')} intro={t(check.data?.first ? 'people.reset.doneFirst' : 'people.reset.done')}><ToSignIn username={save.data.username} /></Door>
  if (check.isError) return <Door title={t('people.reset.title')}><Failure error={check.error} /><p><Go to="/password/forgot" className={link}>{t('people.reset.another')}</Go></p></Door>
  return (
    <Door title={t('people.reset.title')} intro={check.data && t('people.reset.intro', { username: check.data.username })}>
      <Wait query={check}>{(who) => (
        <Form form={form} error={[save.error, next.clash]} className="space-y-4" onSubmit={next.submit}>
          <Failure error={save.error} />
          <input type="text" name="username" autoComplete="username" value={who.username} readOnly hidden disabled />
          {next.fields(code('password'))}
          <Button type="submit" kind="primary" className="w-full" disabled={save.isPending}>{t('people.reset.submit')}</Button>
        </Form>
      )}</Wait>
    </Door>
  )
}

export function ConfirmEmailPage() {
  const { t } = useTranslation()
  const token = useToken()
  const client = useQueryClient()
  // A click, not the visit, confirms: mail scanners open links too.
  const confirm = useMutation({ mutationFn: () => api<{ username: string; email: string }>('/account/email/confirm', { body: { token } }), onSuccess: () => void client.invalidateQueries({ queryKey: ['account'] }) })
  if (confirm.data) return <Door title={t('people.confirm.doneTitle')} intro={t('people.confirm.done', confirm.data)}><p><Go to="/account" className={link}>{t('people.confirm.toAccount')}</Go></p></Door>
  return (
    <Door title={t('people.confirm.title')} intro={t('people.confirm.intro')}>
      <Failure error={confirm.error} />
      <Button kind="primary" className="w-full" disabled={confirm.isPending} onClick={() => confirm.mutate()}>{t('people.confirm.submit')}</Button>
    </Door>
  )
}

type Offer = { memberName: string; role: Role; email: string; name: string; invitedBy: string; hasAccount: boolean }
export function InvitationPage() {
  const { t } = useTranslation()
  const token = useToken()
  const me = useSession()
  const offer = useQuery({ queryKey: ['offer', token], queryFn: () => api<Offer>('/invitations/lookup', { body: { token } }), staleTime: Infinity, retry: false })
  const [fresh, setFresh] = useState(false)
  if (!offer.data) return (
    <Door title={t('people.offer.title')}>
      <Wait query={offer}>{() => null}</Wait>
      {offer.isError && <><p className="text-muted">{t('people.offer.askAgain')}</p>{me && settled(me) ? <p><Go to="/" className={link}>{t('people.offer.toHome')}</Go></p> : <ToSignIn />}</>}
    </Door>
  )
  const o = offer.data
  return (
    <Door title={t('people.offer.join', { member: o.memberName })} intro={<><p>{t(o.invitedBy ? 'people.offer.from' : 'people.offer.fromExchange', { name: o.invitedBy, role: t(`people.role.${o.role}`) })}</p><p>{t(`people.roleHint.${o.role}`)}</p></>}>
      {me && settled(me) ? <JoinAs token={token} me={me} />
        : fresh || !o.hasAccount ? <JoinNew token={token} offer={o} />
        : <div className="space-y-3"><p>{t('people.offer.known', { email: o.email })}</p><SignInThenBack token={token} /><Button className="w-full" onClick={() => setFresh(true)}>{t('people.offer.createOther')}</Button></div>}
      {!me && !o.hasAccount && !fresh && <p className="text-muted">{t('people.offer.haveOther')} <SignInLink token={token} /></p>}
    </Door>
  )
}
const back = (token: string) => `/login?next=${encodeURIComponent(`/invitation#${token}`)}`
/** A full page load, so the sign-in page reads the address it must return to. */
function SignInThenBack({ token }: { token: string }) {
  const { t } = useTranslation()
  return <Button kind="primary" className="w-full" onClick={() => location.assign(back(token))}>{t('people.offer.signIn')}</Button>
}
function SignInLink({ token }: { token: string }) {
  const { t } = useTranslation()
  return <a href={back(token)} className={link}>{t('people.offer.signIn')}</a>
}

function JoinAs({ token, me }: { token: string; me: Principal }) {
  const { t } = useTranslation()
  const join = useMutation({
    mutationFn: async () => {
      const { memberId } = await api<{ memberId: number }>('/invitations/accept', { body: { token } })
      await api<void>('/session/member', { method: 'PUT', body: { memberId } })
    },
    onSuccess: () => startOver('/'),
  })
  return (
    <div className="space-y-3">
      <p>{t('people.offer.signedInAs', { name: me.name || me.username })}</p>
      <Failure error={join.error} />
      <Button kind="primary" className="w-full" disabled={join.isPending} onClick={() => join.mutate()}>{t('people.offer.accept')}</Button>
    </div>
  )
}

function JoinNew({ token, offer }: { token: string; offer: Offer }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const router = useRouter()
  const form = useForm()
  const join = useMutation({
    mutationFn: async (v: Record<string, string>) => {
      await api<unknown>('/invitations/accept', { body: { token, ...v, language: i18n.language } })
      // The account exists from here on, so a failed sign-in must not look like a failed form.
      return api<{ principal: Principal }>('/session', { body: { username: v.username, password: v.password } }).catch(() => null)
    },
    onSuccess: (r) => { form.saved(t('people.account'), 'added'); if (r) client.setQueryData(sessionQuery.queryKey, r.principal); router.history.push(r ? afterSignIn(r.principal) : '/login') },
  })
  const next = useNewPassword(join.mutate)
  const code = useCodes(join.error)
  return (
    <Form form={form} error={[join.error, next.clash]} className="space-y-4" onSubmit={next.submit}>
      <Notice>{t('people.offer.newAccount', { email: offer.email })}</Notice>
      <Failure error={join.error} />
      <Field label={t('people.name')} name="name" defaultValue={offer.name} autoComplete="name" required error={code('name')} />
      <Field label={t('people.username')} name="username" mono autoComplete="username" autoCapitalize="none" spellCheck={false} required hint={t('people.usernameHint')} error={code('username')} />
      {next.fields(code('password'))}
      <Button type="submit" kind="primary" className="w-full" disabled={join.isPending}>{t('people.offer.create')}</Button>
    </Form>
  )
}

/** Second step of sign-in for people without their authenticator. */
export function RecoveryCodePage() {
  const [{ next }] = usePageState<{ next?: string }>()
  const { t } = useTranslation()
  const client = useQueryClient()
  const router = useRouter()
  const me = useSession()
  const [left, setLeft] = useState<number | null>(null)
  const send = useMutation({
    mutationFn: (v: Record<string, string>) => api<{ principal: Principal; recoveryLeft?: number }>('/session/recovery-code', { body: v }),
    onSuccess: (r) => { setLeft(r.recoveryLeft ?? null); client.setQueryData(sessionQuery.queryKey, r.principal) },
  })
  if (send.isSuccess) {
    return (
      <Door title={t('people.recovery.doneTitle')}>
        {left !== null && <Notice tone={left < 3 ? 'warn' : 'info'}>{t('people.recovery.left', { count: left })} <Go to="/account/security" className={link}>{t('people.recovery.renew')}</Go></Notice>}
        <Button kind="primary" className="w-full" autoFocus onClick={() => router.history.push(next ?? '/')}>{t('people.recovery.continue')}</Button>
      </Door>
    )
  }
  const wrong = send.error instanceof ApiError && send.error.code === 'bad_code'
  if (!me?.secondFactorPending) return <Door title={t('people.recovery.title')} intro={t('people.recovery.passwordFirst')}><ToSignIn /></Door>
  return (
    <Door title={t('people.recovery.title')} intro={t('people.recovery.intro')}>
      <Short error={send.error} onSubmit={(v) => send.mutate(v)}>
        <Failure error={wrong ? null : send.error} />
        <Field label={t('people.recovery.code')} name="code" error={wrong ? t('people.recovery.wrong') : undefined} mono autoComplete="off" autoCapitalize="none" spellCheck={false} autoFocus required placeholder="xxxx-xxxx-xxxx-xxxx" />
        <Button type="submit" kind="primary" className="w-full" disabled={send.isPending}>{t('session.verify')}</Button>
      </Short>
      <p><Go to="/login" className={link}>{t('people.recovery.useApp')}</Go></p>
    </Door>
  )
}
