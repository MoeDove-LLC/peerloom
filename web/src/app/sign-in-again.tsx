import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { AlertDialog } from 'radix-ui'
import { type FormEvent, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { sessionBack, useErrorText } from '@/lib/errors'
import { useOnce } from '@/lib/once'
import { type Principal, sessionQuery, settled } from '@/lib/session'
import { WeakPassword, accountQuery, weakPassword } from '@/pages/people/frame'
import { Failure } from '@/pages/people/kit'
import { OrPeeringDB } from '@/pages/people/pdb'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { useReturnToForm } from '@/ui/focus'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { askBeforeLeaving } from '@/ui/unsaved'

let open: (me: Principal) => void = () => undefined
let left = false // the reader chose to look at the page without a session
/** Lets somebody whose session has ended sign in on top of the page, so that what they typed stays. pressed: they have just asked for something, rather than the page by itself. */
export const askToSignInAgain = (me: Principal, pressed: boolean) => { if (pressed || !left) open(me) }

type Answer = { principal: Principal }
/** Mounted once, around every page. */
export function SignInAgain() {
  const { t } = useTranslation()
  const text = useErrorText()
  const client = useQueryClient()
  const router = useRouter()
  const [me, setMe] = useState<Principal | null>(null) // who was signed in
  const [code, setCode] = useState(false) // the password was right, the code is missing
  useEffect(() => { open = (p) => setMe((old) => old ?? p); return () => { open = () => undefined } }, [])
  const close = useReturnToForm(me !== null)
  const done = async (principal: Principal) => {
    // The session starts with the member on the screen, unless the person may no longer act for it. Then this fails and says so.
    if (principal.memberId !== me!.memberId) await api('/session/member', { method: 'PUT', body: { memberId: me!.memberId } })
    client.setQueryData(sessionQuery.queryKey, { ...principal, ...(principal.memberId === me!.memberId ? {} : { memberId: me!.memberId, memberName: me!.memberName, role: me!.role }) })
    setMe(null)
    setCode(false)
    depart.reset()
    sessionBack()
    say(t('again.done'))
    void client.invalidateQueries()
  }
  // Somebody who signed in in another tab meanwhile, or came back from PeeringDB there, need not do it here as well.
  useEffect(() => {
    if (!me) return
    const look = () => void api<{ principal: Principal | null }>('/session').then(({ principal: p }) => { if (p && settled(p) && p.userId === me.userId && p.memberId === me.memberId && p.actorId === me.actorId) return done(p) }).catch(() => undefined)
    window.addEventListener('focus', look)
    return () => window.removeEventListener('focus', look)
  })
  const submit = useMutation({
    mutationFn: async (form: FormData) => {
      const { principal } = code ? await api<Answer>('/session/second-factor', { body: { code: form.get('code') } }) : await api<Answer>('/session', { body: { username: me!.username, password: form.get('password'), remember: false, memberId: me!.memberId } })
      if (principal.secondFactorPending) setCode(true)
      else await done(principal)
    },
  })
  // PeeringDB opens in a tab of its own, so that this page stays. The browser lets a page open one only at the moment of a press, before the server has said where it leads.
  const depart = useMutation({
    mutationFn: (_: Window | null) => api<{ url: string }>('/session/peeringdb', { body: { userId: me!.userId, memberId: me!.memberId }, free: true }),
    onSuccess: ({ url }, tab) => (tab ?? window).location.assign(url),
    onError: (_, tab) => tab?.close(),
  })
  const toPeeringDB = () => { const tab = window.open('', '_blank'); if (tab) tab.opener = null; submit.reset(); depart.mutate(tab) }
  const once = useOnce()
  const weak = weakPassword(submit.error)
  const leave = () => askBeforeLeaving(() => { setMe(null); setCode(false); submit.reset(); depart.reset(); client.setQueryData(sessionQuery.queryKey, null); void router.invalidate() })
  if (!me) return null
  // Somebody else's account is taken up by a step of its own, so signing in does not lead back to it.
  const acting = !!me.actorId
  // The sidebar has loaded the account. Nobody can type a password they do not have.
  const free = client.getQueryData(accountQuery.queryKey)?.hasPassword === false
  const pdb = <OrPeeringDB only={free} onNewTab={toPeeringDB} />
  return (
    <AlertDialog.Root open>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-[70] bg-black/40" />
        <AlertDialog.Content onEscapeKeyDown={(e) => e.preventDefault()} onCloseAutoFocus={close} onOpenAutoFocus={(e) => (e.currentTarget as HTMLElement).querySelector<HTMLElement>('input:not([readonly]), button')?.focus()} className="fixed left-1/2 top-1/4 z-[70] w-[calc(100%-2rem)] max-w-md -translate-x-1/2 rounded-xl border bg-surface p-6 shadow-2xl">
          <AlertDialog.Title className="text-lg font-semibold">{t('again.title')}</AlertDialog.Title>
          <AlertDialog.Description className="mt-1 text-muted">{t(acting ? 'again.acting' : 'again.text', { name: me.name || me.username })}</AlertDialog.Description>
          {acting ? (
            <div className="mt-5 flex flex-wrap justify-end gap-2"><Button onClick={leave}>{t('again.leave')}</Button><Button kind="primary" onClick={() => { left = true; setMe(null) }}>{t('again.look')}</Button></div>
          ) : (
            <form key={String(code)} noValidate className="mt-4 space-y-4" onSubmit={(e: FormEvent<HTMLFormElement>) => { e.preventDefault(); const form = new FormData(e.currentTarget); once(() => submit.mutate(form)) }}>
              {weak ? <WeakPassword next={weak} username={me.username} /> : submit.isError && <Notice tone="bad">{text(submit.error)}</Notice>}
              <Failure error={depart.error} />
              {free ? pdb : code
                ? <Field label={t('session.code')} name="code" hint={t('session.codeHint')} inputMode="numeric" autoComplete="one-time-code" autoFocus required mono />
                : <><Field label={t('session.username')} name="username" autoComplete="username" value={me.username} readOnly tabIndex={-1} /><Field label={t('session.password')} name="password" type="password" autoComplete="current-password" autoFocus required /></>}
              <div className="flex flex-wrap justify-end gap-2"><Button onClick={leave}>{t('again.leave')}</Button>{!free && <Button type="submit" kind="primary" disabled={submit.isPending}>{t(code ? 'session.verify' : 'session.signIn')}</Button>}</div>
              {!free && !code && pdb}
            </form>
          )}
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
