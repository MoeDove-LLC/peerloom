import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRouter, useRouterState } from '@tanstack/react-router'
import { type FormEvent, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useErrorText } from '@/lib/errors'
import { useOnce } from '@/lib/once'
import { type Principal, afterSignIn, forget, sessionQuery, useSession } from '@/lib/session'
import { SiteFooter, SiteNotice } from '@/pages/notices/show'
import { SignInHelpLinks, WeakPassword, weakPassword } from '@/pages/people/frame'
import { OrPeeringDB, type Outcome, OutcomeNotice } from '@/pages/people/pdb'
import { DoorHead } from '@/ui/brand'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { useShowError } from '@/ui/focus'
import { Notice } from '@/ui/notice'

export function LoginPage({ next, outcome }: { next?: string; outcome?: Outcome }) {
  const { t, i18n } = useTranslation()
  const text = useErrorText()
  const client = useQueryClient()
  const router = useRouter()
  const me = useSession()
  const pending = me?.secondFactorPending ?? false
  const locked = pending && me?.secondFactorLocked // the page may have been loaded again since
  const known = useRouterState({ select: (s) => (s.location.state as { username?: string }).username }) // from the page for a new password
  const [remember, setRemember] = useState(false)
  const submit = useMutation({
    mutationFn: (form: FormData) => pending
      ? api<{ principal: Principal }>('/session/second-factor', { body: { code: form.get('code') } })
      : api<{ principal: Principal }>('/session', { body: { username: form.get('username'), password: form.get('password'), remember, language: i18n.language } }),
    onSuccess: ({ principal }) => {
      forget(client)
      client.setQueryData(sessionQuery.queryKey, principal)
      if (!principal.secondFactorPending) router.history.push(afterSignIn(principal, next))
    },
  })
  // Somebody who has signed in in another tab meanwhile need not do it here as well.
  useEffect(() => { if (me && !pending && submit.isIdle) void router.invalidate() }, [me, pending, submit.isIdle, router])
  const weak = weakPassword(submit.error)
  const once = useOnce()
  const onSubmit = (e: FormEvent<HTMLFormElement>) => { e.preventDefault(); const form = new FormData(e.currentTarget); once(() => submit.mutate(form)) }
  const page = useRef<HTMLElement>(null)
  useShowError(page, submit.error)
  return (
    <main ref={page} className="grid min-h-dvh place-items-center p-6">
      <div className="w-full max-w-sm">
        <DoorHead className="mb-6" />
        <h1 className="mb-6 text-2xl font-semibold tracking-tight">{t(pending ? 'session.codeTitle' : 'session.title')}</h1>
        {/* It never pushes the form out of sight. */}
        {!pending && <SiteNotice place="signIn" className="mb-6 max-h-[min(12rem,30dvh)] overflow-y-auto" />}
        <form key={String(pending)} onSubmit={onSubmit} className="space-y-4">
          {weak ? <WeakPassword next={weak} username={String(submit.variables?.get('username') ?? '').trim()} /> : submit.isError ? <Notice tone="bad">{text(submit.error)}</Notice> : outcome && !pending ? <OutcomeNotice outcome={outcome} /> : locked && <Notice tone="warn">{t('error.second_factor_locked')}</Notice>}
          {pending ? (
            <Field label={t('session.code')} name="code" hint={t('session.codeHint')} inputMode="numeric" autoComplete="one-time-code" autoFocus required mono />
          ) : (
            <>
              <Field label={t('session.username')} name="username" autoComplete="username" autoCapitalize="none" defaultValue={known} autoFocus={!known} required />
              <Field label={t('session.password')} name="password" type="password" autoComplete="current-password" autoFocus={!!known} required />
              <label className="flex items-center gap-2"><input type="checkbox" className="size-4 accent-brand" checked={remember} onChange={(e) => setRemember(e.target.checked)} />{t('session.remember')}</label>
            </>
          )}
          <Button type="submit" kind="primary" className="w-full" disabled={submit.isPending}>{t(pending ? 'session.verify' : 'session.signIn')}</Button>
        </form>
        {!pending && <OrPeeringDB next={next} />}
        <SignInHelpLinks pending={pending} next={next} />
        <SiteFooter className="mt-8" />
      </div>
    </main>
  )
}
