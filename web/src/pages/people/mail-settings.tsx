import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { Raw } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { Block, Choice, Failure, Wait, useCodes } from './kit'

type Settings = { version: number; host: string; port: number; security: string; username: string; hasPassword: boolean; fromName: string; fromAddress: string }
type Reply = { configured: boolean; settings: Settings; passwordLost?: boolean }

/** The server that carries every message the platform sends. */
export function MailSettingsPage() {
  const { t } = useTranslation()
  const current = useQuery({ queryKey: ['mail-settings'], queryFn: ({ signal }) => api<Reply>('/mail-settings', { signal }) })
  return (
    <Page title={t('people.smtp.title')} intro={<>{t('people.smtp.intro')} · <PageLink to="/settings/mail-queue">{t('post.title')}</PageLink></>} narrow>
      <Wait query={current}>{(r) => <>{!r.configured && <Notice tone="warn">{t('people.smtp.off')}</Notice>}{r.passwordLost && <Notice tone="warn">{t('people.smtp.passwordLost')}</Notice>}<Opened value={r.settings}>{(value) => <Server value={value} hasPassword={r.settings.hasPassword} />}</Opened>{r.configured && <Test />}</>}</Wait>
    </Page>
  )
}

const usual: Record<string, string> = { starttls: '587', tls: '465', none: '25' }
function Server({ value, hasPassword }: { value: Settings; hasPassword: boolean }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [security, setSecurity] = useState(value.security)
  const [port, setPort] = useState(String(value.port))
  const save = useRecordSave<Settings, Reply>({
    record: value, name: () => t('people.smtp.title'), secrets: ['password'], send: (body) => api<Reply>('/mail-settings', { method: 'PUT', body }), onSuccess: (r) => { client.setQueryData(['mail-settings'], r); save.settle(r.settings); void client.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'mail-settings' }) },
    label: (name) => (name === 'port' || name === 'security' ? t(`people.smtp.${name}`) : undefined), show: (name, v) => (name === 'security' ? t(`people.smtp.${v as string}`) : undefined),
  })
  const code = useCodes(save.error)
  const change = (v: string) => { if (port === usual[security]) setPort(usual[v]!); setSecurity(v) }
  return (
    <Block title={t('people.smtp.server')}>
      <Form form={save.form} error={save.error} className="space-y-4" onSubmit={({ password, ...v }) => save.mutate({ ...v, security, port: Number(port) || 0, ...(password ? { password } : {}) })}>
        {save.notice}
        <Failure error={save.error} />
        <div className="grid gap-4 sm:grid-cols-[1fr_8rem]">
          <Field label={t('people.smtp.host')} name="host" mono defaultValue={value.host} required autoComplete="off" placeholder="smtp.example.net" error={code('host')} />
          <Field label={t('people.smtp.port')} type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} required error={code('port')} />
        </div>
        <Choice label={t('people.smtp.security')} value={security} onChange={change} error={code('security')} options={['starttls', 'tls', 'none'].map((v) => ({ value: v, label: t(`people.smtp.${v}`), hint: t(`people.smtp.${v}Hint`) }))} />
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('people.username')} name="username" defaultValue={value.username} autoComplete="off" error={code('username')} hint={t('people.smtp.usernameHint')} />
          <Field label={t('people.smtp.password')} name="password" type="password" autoComplete="new-password" error={code('password')} hint={hasPassword ? t('people.smtp.passwordKept') : undefined} />
          <Field label={t('people.smtp.fromName')} name="fromName" defaultValue={value.fromName} error={code('fromName')} />
          <Field label={t('people.smtp.fromAddress')} name="fromAddress" type="email" defaultValue={value.fromAddress} required error={code('fromAddress')} />
        </div>
        <Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button>
      </Form>
    </Block>
  )
}

function Test() {
  const { t } = useTranslation()
  const form = useForm()
  const send = useMutation({ mutationFn: (v: Record<string, string>) => api<void>('/mail-settings/test', { body: v }), onSuccess: () => form.reset() }) // the result stands above the field
  const code = useCodes(send.error)
  const reason = send.error instanceof ApiError && typeof send.error.details === 'string' ? send.error.details : null
  return (
    <Block title={t('people.smtp.test')} intro={t('people.smtp.testIntro')}>
      <Form form={form} error={send.error} className="space-y-4" onSubmit={(v) => send.mutate(v)}>
        <Failure error={send.error} />
        {reason && <Raw text={reason} />}
        {send.isSuccess && <Notice>{t('people.mail.sent', { to: send.variables.to })}</Notice>}
        <Field className="max-w-sm" label={t('people.smtp.to')} name="to" type="email" required error={code('to')} />
        <Button type="submit" disabled={send.isPending}>{t(send.isPending ? 'people.smtp.sending' : 'people.smtp.send')}</Button>
      </Form>
    </Block>
  )
}
