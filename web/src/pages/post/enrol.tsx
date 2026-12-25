import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Navigate, useRouter } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { sessionQuery, settled, useSession, useSignOut } from '@/lib/session'
import { Door, ToSignIn } from '@/pages/people/door'
import { Failure, useCodes, usePageState } from '@/pages/people/kit'
import { CodeForm, RecoveryCodes, ScanSteps, type Setup } from '@/pages/people/security'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'

/** The only page for people whose role asks for two-step sign-in while theirs is off. */
export function EnrolPage() {
  const { t } = useTranslation()
  const [{ next }] = usePageState<{ next?: string }>()
  const me = useSession()
  const client = useQueryClient()
  const router = useRouter()
  const form = useForm()
  const [setup, setSetup] = useState<Setup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const begin = useMutation({ mutationFn: (v: Record<string, string>) => api<Setup>('/account/second-factor', { body: v }), onSuccess: (s) => { form.reset(); setSetup(s) } })
  const enable = useMutation({ mutationFn: (v: Record<string, string>) => api<{ codes: string[] }>('/account/second-factor', { method: 'PUT', body: v }), onSuccess: (r) => { form.saved(t('people.twoStep.title')); setCodes(r.codes) } })
  const leave = useMutation({ mutationFn: () => client.fetchQuery({ ...sessionQuery, staleTime: 0 }), onSuccess: () => router.history.push(next ?? '/') })
  const code = useCodes(begin.error)

  if (codes) return (
    <Door wide title={t('post.enrol.done')} intro={<><p>{t('post.enrol.stepOf', { n: 3 })}</p><p>{t('post.enrol.doneText')}</p></>}>
      <Failure error={leave.error} />
      <RecoveryCodes codes={codes} onDone={() => leave.mutate()} />
    </Door>
  )
  if (!me || me.secondFactorPending) return <Door title={t('post.enrol.title')} intro={t('post.enrol.notNow')}><ToSignIn /></Door>
  // Nothing to do here; people who want to can turn it on in their account.
  if (settled(me)) return <Navigate to={'/account/security' as '/'} replace />
  const over = enable.error instanceof ApiError && enable.error.code === 'setup_restart'
  return (
    <Door wide title={t('post.enrol.title')} intro={<><p>{t('post.enrol.stepOf', { n: setup ? 2 : 1 })}</p><p>{t('post.enrol.intro')}</p></>}>
      {setup ? <>
        <CodeForm form={form} mutation={enable} verb={t('post.enrol.enable')} code><ScanSteps setup={setup} /></CodeForm>
        {over && <Button onClick={() => { enable.reset(); begin.reset(); setSetup(null) }}>{t('post.enrol.restart')}</Button>}
      </> : (
        <Form form={form} error={begin.error} className="space-y-4" onSubmit={(v) => begin.mutate(v)}>
          <Failure error={begin.error} />
          <input type="text" name="username" autoComplete="username" value={me.username} readOnly hidden disabled />
          <Field label={t('post.enrol.password')} name="password" type="password" autoComplete="current-password" autoFocus required hint={t('post.enrol.passwordHint')} error={code('password')} />
          <Button type="submit" kind="primary" className="w-full" disabled={begin.isPending}>{t('post.enrol.begin')}</Button>
        </Form>
      )}
      <Foot name={me.name || me.username} />
    </Door>
  )
}

function Foot({ name }: { name: string }) {
  const { t } = useTranslation()
  const signOut = useSignOut()
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
      <span className="min-w-0 truncate text-muted">{name}</span>
      <Button kind="quiet" disabled={signOut.isPending} onClick={() => signOut.mutate()}>{t('session.signOut')}</Button>
    </div>
  )
}
